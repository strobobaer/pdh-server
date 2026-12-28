package web

// Schnittstelle domainctl ↔ PDH: die Seite unter Verwaltung (Schalter, Schlüssel, Kopien), „Freischalten“
// einer Kopie, „Sperre aufheben“ und das Widget. Recht: system.directory_sync; Freischalten: Benutzer verwalten;
// Sperre aufheben und Verknüpfung eines geschützten Kontos lösen: beides.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/integrations/nextcloud"
)

const permDirectorySync = "system.directory_sync"

type directoryPerson struct {
	ID, Name, Username string
}

// directoryLocked: eine über die Schnittstelle gesperrte Person. May = die angemeldete Person darf die Sperre
// aufheben; AdminOnly = geschütztes Konto, das nur ein Administrator entsperrt.
type directoryLocked struct {
	ID, Name, Username, Role string
	WasCopy, May, AdminOnly  bool
	CanKeep                  bool // darf „Dauerhaft sperren“ (deaktivieren wie in der Benutzerverwaltung)
}

// DirectoryAdminData: Seite „Abgleich mit domainctl“.
type DirectoryAdminData struct {
	BaseData
	On, HasKey, Mirror   bool
	NewKey               string // nur in der Antwort auf „Schlüssel erzeugen“
	KeyCreated, Msg, Err string
	Linked               int
	Copies               []directoryPerson
	Locked               []directoryLocked
	Protected            []directoryLocked // verknüpft und geschützt: nur das PDH kann die Verknüpfung lösen
	CanActivate          bool
	Pair                 DirectoryPairData // Kopplung und Lebenszeichen (directory_couple_admin.go)
}

func (h *Handler) mayDirectoryAdmin(w http.ResponseWriter, r *http.Request) bool {
	if h.rbac == nil || h.db == nil || !h.hasPermEverywhere(r, permDirectorySync) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}

func (h *Handler) directoryPeople(ctx context.Context, where string) []directoryPerson {
	rows, err := h.db.Query(ctx, `SELECT id::text, trim(first_name || ' ' || last_name), username FROM users
		WHERE `+where+` ORDER BY lower(last_name), lower(first_name), lower(username) LIMIT 500`)
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("liste")
		return nil
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[directoryPerson])
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("liste")
	}
	return list
}

func (h *Handler) directoryAdminData(r *http.Request) DirectoryAdminData {
	ctx := r.Context()
	d := DirectoryAdminData{
		BaseData: h.baseData(r, "directory-sync", "Abgleich mit domainctl", "domainctl"),
		On:       h.directoryOn(ctx), HasKey: h.getUpdateSetting(ctx, keyDirectoryKey, "") != "", Mirror: h.Mirror().On,
		Copies:      h.directoryPeople(ctx, "directory_copy"),
		Locked:      h.directoryLockedList(r),
		Protected:   h.directoryProtectedLinks(r),
		CanActivate: h.hasPermEverywhere(r, permManageUsers),
		Pair:        h.directoryPairData(r),
	}
	if at, err := time.Parse(time.RFC3339, h.getUpdateSetting(ctx, keyDirectoryKeyAt, "")); err == nil && d.HasKey {
		d.KeyCreated = at.Local().Format("02.01.2006 15:04")
	}
	if err := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM directory_links`).Scan(&d.Linked); err != nil {
		componentLog("domainctl").Error().Err(err).Msg("verknüpfungen zählen")
	}
	return d
}

// deactivateTarget: das Konto zum Deaktivieren. Wie userByID, dazu die aus domainctl gesperrten (inaktiven)
// Konten: Die Deaktivierung im PDH hat Vorrang und muss sie erreichen. locked = ein solches Konto.
func (h *Handler) deactivateTarget(ctx context.Context, id string) (u *users.User, locked bool, err error) {
	u, err = h.userByID(ctx, id)
	if !errors.Is(err, pgx.ErrNoRows) || h.db == nil || !bareUUIDRe.MatchString(id) {
		return u, false, err
	}
	found := &users.User{}
	if e := h.db.QueryRow(ctx, `SELECT id::text, role::text, is_system_user FROM users WHERE id = $1::uuid AND directory_lock <> ''`, id).
		Scan(&found.ID, &found.Role, &found.IsSystemUser); e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			return u, false, err
		}
		return nil, false, e
	}
	return found, true, nil
}

// directoryMayUnlock: „Benutzer verwalten“ und das Recht der Seite, beide überall, dazu der Rang wie beim
// Freischalten. Geschützte Konten (domainctl darf sie nicht anfassen) entsperrt nur ein Administrator.
func (h *Handler) directoryMayUnlock(r *http.Request, role string, protected bool) bool {
	return h.rbac != nil && h.hasPermEverywhere(r, permManageUsers) && h.hasPermEverywhere(r, permDirectorySync) &&
		h.directoryMayGiveRole(r, role) && (!protected || h.actorIsAdmin(r))
}

// directoryUnprotected: welche der Personen (id = "" für alle) sind nicht geschützt? Gleiche Regel wie in der
// Schnittstelle. Was sie gar nicht führt (System, Bot, extern), fehlt hier und gilt damit als geschützt.
func (h *Handler) directoryUnprotected(ctx context.Context, q dirQuerier, id string) (map[string]bool, error) {
	list, err := h.directoryUsers(ctx, q, id)
	out := map[string]bool{}
	for _, u := range list {
		out[u.ID] = !u.Geschuetzt
	}
	return out, err
}

func (h *Handler) directoryLockedList(r *http.Request) []directoryLocked {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT id::text, trim(first_name || ' ' || last_name), username, role::text, directory_lock = 'kopie'
		FROM users WHERE directory_lock <> '' ORDER BY lower(last_name), lower(first_name), lower(username) LIMIT 500`)
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("gesperrte lesen")
		return nil
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p directoryLocked, err error) {
		err = row.Scan(&p.ID, &p.Name, &p.Username, &p.Role, &p.WasCopy)
		return p, err
	})
	if err != nil || len(list) == 0 {
		if err != nil {
			componentLog("domainctl").Error().Err(err).Msg("gesperrte lesen")
		}
		return nil
	}
	free, err := h.directoryUnprotected(ctx, h.db, "")
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("schutz prüfen") // dann gilt jedes Konto als geschützt
	}
	for i := range list {
		p := &list[i]
		p.May = h.directoryMayUnlock(r, p.Role, !free[p.ID])
		p.AdminOnly = !free[p.ID] && !h.actorIsAdmin(r)
		p.CanKeep = h.rbac != nil && h.canManageUsers(r) && h.outranksRole(r, p.Role)
	}
	return list
}

// directoryProtectedLinks: verknüpfte Konten, die die Schnittstelle nicht (mehr) anfassen darf.
func (h *Handler) directoryProtectedLinks(r *http.Request) []directoryLocked {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT u.id::text, trim(u.first_name || ' ' || u.last_name), u.username, u.role::text
		FROM directory_links l JOIN users u ON u.id = l.user_id ORDER BY lower(u.last_name), lower(u.first_name), lower(u.username)`)
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("verknüpfte lesen")
		return nil
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p directoryLocked, err error) {
		err = row.Scan(&p.ID, &p.Name, &p.Username, &p.Role)
		return p, err
	})
	if err != nil || len(list) == 0 {
		if err != nil {
			componentLog("domainctl").Error().Err(err).Msg("verknüpfte lesen")
		}
		return nil
	}
	free, err := h.directoryUnprotected(ctx, h.db, "")
	if err != nil {
		componentLog("domainctl").Error().Err(err).Msg("schutz prüfen") // dann gilt jedes Konto als geschützt
	}
	list = slices.DeleteFunc(list, func(p directoryLocked) bool { return free[p.ID] })
	for i := range list {
		list[i].May = h.directoryMayUnlock(r, list[i].Role, true)
		list[i].AdminOnly = !h.actorIsAdmin(r)
	}
	return list
}

// DirectoryAdminPage: GET /admin/domainctl
func (h *Handler) DirectoryAdminPage(w http.ResponseWriter, r *http.Request) {
	if !h.mayDirectoryAdmin(w, r) {
		return
	}
	d := h.directoryAdminData(r)
	d.Msg = directoryNotes[r.URL.Query().Get("note")]
	d.Err = directoryErrs[r.URL.Query().Get("err")]
	h.render(w, "directory_sync", d)
}

var directoryNotes = map[string]string{
	"frei-aktiv":  "Sperre aufgehoben. Das Konto ist wieder aktiv.",
	"frei-kopie":  "Sperre aufgehoben. Das Konto ist wieder eine Kopie.",
	"nichts":      "Dieses Konto ist nicht über domainctl gesperrt. Nichts geändert.",
	"geloest":     "Verknüpfung gelöst. Das Konto selbst ist unverändert.",
	"unberuehrt":  "Nichts geändert: Dieses Konto ist nicht verknüpft oder nicht geschützt.",
	"dauerhaft":   "Konto dauerhaft im PDH gesperrt. domainctl kann die Sperre nicht mehr aufheben.",
	"ein":         "Abgleich eingeschaltet.",
	"fenster":     "Koppeln aktiviert. Gib den Code jetzt in domainctl ein.",
	"abgebrochen": "Abgebrochen. Nichts geändert.",
	"loesen":      "Bestätigt. Bestätige das Lösen jetzt auch in domainctl.",
	"geloescht":   "Kopplung gelöscht. Benutzer und Verknüpfungen sind unverändert.",
	"zeiten":      "Zeiten gespeichert.",
	"aus":         "Abgleich ausgeschaltet. Die Schnittstelle antwortet nicht mehr; Verknüpfungen und Konten bleiben.",
}

// DirectoryAdminSave: POST /admin/domainctl (action=on|off|key und die Knöpfe der Kopplung, directory_couple_admin.go)
func (h *Handler) DirectoryAdminSave(w http.ResponseWriter, r *http.Request) {
	if !h.mayDirectoryAdmin(w, r) {
		return
	}
	if h.Mirror().On {
		http.Error(w, "Am Spiegel wird nichts geändert", http.StatusConflict)
		return
	}
	ctx := r.Context()
	log := componentLog("domainctl")
	action := r.PostFormValue("action")
	if h.directoryPairAction(w, r, action) {
		return
	}
	switch action {
	case "on", "off":
		value, note := "1", "ein"
		if action == "off" {
			value, note = "0", "aus"
		}
		if err := h.setUpdateSetting(ctx, keyDirectoryOn, value); err != nil {
			log.Error().Err(err).Msg("schalter")
			http.Error(w, "Das Speichern hat nicht geklappt", http.StatusInternalServerError)
			return
		}
		log.Info().Str("von", getUser(r).ID).Str("schalter", note).Msg("abgleich umgeschaltet")
		http.Redirect(w, r, "/admin/domainctl?note="+note, http.StatusSeeOther)
	case "key":
		key, err := h.directoryNewKey(ctx)
		if errors.Is(err, errDirectoryCoupled) {
			http.Redirect(w, r, "/admin/domainctl?err=gekoppelt", http.StatusSeeOther)
			return
		}
		if err != nil {
			log.Error().Err(err).Msg("schlüssel erzeugen")
			http.Error(w, "Der Schlüssel ließ sich nicht erzeugen", http.StatusInternalServerError)
			return
		}
		log.Info().Str("von", getUser(r).ID).Msg("neuer schlüssel erzeugt")
		d := h.directoryAdminData(r) // ohne Umleitung: der Schlüssel steht nur in dieser Antwort
		d.NewKey = key
		h.render(w, "directory_sync", d)
	default:
		http.Error(w, "unbekannte Aktion", http.StatusBadRequest)
	}
}

// ---- Freischalten ----

// DirectoryActivateData: „Freischalten“ einer Kopie.
type DirectoryActivateData struct {
	BaseData
	ID, Name, Username, Email, Role, Error string
	Roles                                  []dirRoleOption
	AskNextcloud                           bool
}

type dirRoleOption struct{ Key, Label string }

// directoryCopy: die Kopie mit dieser ID (ok = es ist eine).
func (h *Handler) directoryCopyOf(ctx context.Context, id string) (d DirectoryActivateData, ncID string, ok bool) {
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		return d, "", false
	}
	err := h.db.QueryRow(ctx, `SELECT id::text, trim(first_name || ' ' || last_name), username, COALESCE(email, ''), role::text,
			COALESCE(nextcloud_user_id, '') FROM users WHERE id = $1::uuid AND directory_copy AND NOT is_bot AND NOT is_system_user`, id).
		Scan(&d.ID, &d.Name, &d.Username, &d.Email, &d.Role, &ncID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("domainctl").Error().Err(err).Msg("kopie lesen")
	}
	return d, ncID, err == nil
}

// directoryMayGiveRole: Rang wie bei den Benutzerkonten; Administrator nur durch Administratoren.
func (h *Handler) directoryMayGiveRole(r *http.Request, role string) bool {
	return h.outranksRole(r, role) && (role != string(users.RoleAdmin) || h.actorIsAdmin(r))
}

// DirectoryActivatePage: GET /users/{id}/freischalten
func (h *Handler) DirectoryActivatePage(w http.ResponseWriter, r *http.Request) {
	h.directoryActivatePage(w, r, "")
}

func (h *Handler) directoryActivatePage(w http.ResponseWriter, r *http.Request, problem string) {
	ctx := r.Context()
	d, ncID, ok := h.directoryCopyOf(ctx, chi.URLParam(r, "id"))
	if !ok {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	if h.rbac == nil || !h.hasPermEverywhere(r, permManageUsers) || !h.directoryMayGiveRole(r, d.Role) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d.Error = problem
	d.AskNextcloud = ncID == "" && (h.ncSyncOn(ctx) || nextcloud.UserClientFromEnv().Enabled())
	for key, label := range h.roleLabelMap(ctx) {
		if h.directoryMayGiveRole(r, key) {
			d.Roles = append(d.Roles, dirRoleOption{key, label})
		}
	}
	slices.SortFunc(d.Roles, func(a, b dirRoleOption) int { return strings.Compare(a.Label, b.Label) })
	d.BaseData = h.baseData(r, "users", d.Name, "Team")
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "directory_activate", d)
}

// DirectoryActivateWeb: POST /users/{id}/freischalten – Rolle wählen, dann ist das Konto aktiv.
func (h *Handler) DirectoryActivateWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d, ncID, ok := h.directoryCopyOf(ctx, chi.URLParam(r, "id"))
	if h.rbac == nil || !h.hasPermEverywhere(r, permManageUsers) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !ok {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	role := r.FormValue("role")
	if _, known := h.roleLabelMap(ctx)[role]; !known {
		http.Error(w, "unbekannte Rolle", http.StatusBadRequest)
		return
	}
	if !h.directoryMayGiveRole(r, d.Role) || !h.directoryMayGiveRole(r, role) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	account := ""
	if ncID == "" {
		switch r.FormValue("nextcloud") {
		case "bestehend":
			account = strings.TrimSpace(r.FormValue("nextcloud_id"))
			if account == "" || len(account) > 64 {
				h.directoryActivatePage(w, r, "Bitte die Benutzer-ID des bestehenden Nextcloud-Kontos eintragen.")
				return
			}
			var taken bool
			if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE lower(nextcloud_user_id) = lower($1))`, account).Scan(&taken); err != nil || taken {
				h.directoryActivatePage(w, r, "Dieses Nextcloud-Konto ist schon bei jemand anderem eingetragen.")
				return
			}
		case "neu":
		default:
			if h.ncSyncOn(ctx) {
				h.directoryActivatePage(w, r, "Bitte wählen: bestehendes Nextcloud-Konto eintragen oder ein neues anlegen.")
				return
			}
		}
	}
	err := h.directoryTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('pdh.directory_release', 'on', true)`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET active = true, role = $2, updated_at = NOW(),
				password_hash = CASE WHEN password_hash LIKE '!directory:%' THEN '' ELSE password_hash END,
				nextcloud_user_id = COALESCE(NULLIF($3, ''), nextcloud_user_id)
			WHERE id = $1::uuid AND directory_copy`, d.ID, role, account)
		if err != nil || tag.RowsAffected() == 0 {
			return errors.Join(err, errors.New("keine kopie mehr"))
		}
		_, err = tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ('user', $1::uuid, 'update', 'active', 'kopie', 'aktiv', $2, $3::uuid)`,
			d.ID, "Kopie freigeschaltet (Rolle "+role+")", getUser(r).ID)
		return err
	})
	if err != nil {
		componentLog("domainctl").Error().Err(err).Str("user", d.ID).Msg("freischalten")
		h.directoryActivatePage(w, r, "Das Freischalten hat nicht geklappt. Bitte noch einmal versuchen.")
		return
	}
	componentLog("domainctl").Info().Str("user", d.ID).Str("von", getUser(r).ID).Msg("kopie freigeschaltet")
	h.directoryChanged(ctx, d.ID)
	msg := tr(h.requestLang(r), "Konto freigeschaltet. Bitte jetzt ein Passwort oder eine Karte vergeben.")
	http.Redirect(w, r, "/users/"+d.ID+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// ---- Sperre aufheben ----

var errDirectoryForbidden = errors.New("keine berechtigung")

// DirectoryUnlockWeb: POST /users/{id}/sperre-aufheben – löst eine Sperre aus domainctl ohne domainctl. Wirkt
// genau wie „gesperrt: false“ über die Schnittstelle (directorySetLock); Urheber ist die angemeldete Person.
func (h *Handler) DirectoryUnlockWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if h.rbac == nil || h.db == nil || !h.hasPermEverywhere(r, permManageUsers) || !h.hasPermEverywhere(r, permDirectorySync) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.directoryWritable() {
		http.Error(w, "Dieser Server nimmt gerade keine Änderungen an (Spiegel oder Wartung)", http.StatusConflict)
		return
	}
	id, note := chi.URLParam(r, "id"), "nichts"
	err := h.directoryTx(ctx, func(tx pgx.Tx) error {
		if !bareUUIDRe.MatchString(id) {
			return nil
		}
		var role, lock string
		err := tx.QueryRow(ctx, `SELECT role::text, directory_lock FROM users WHERE id = $1::uuid FOR UPDATE`, id).Scan(&role, &lock)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && lock == "") {
			return nil
		} else if err != nil {
			return err
		}
		free, err := h.directoryUnprotected(ctx, tx, id)
		if err != nil {
			return err
		}
		if !h.directoryMayUnlock(r, role, !free[strings.ToLower(id)]) {
			return errDirectoryForbidden
		}
		state, err := directorySetLock(ctx, tx, id, false)
		if err != nil {
			return err
		}
		note = "frei-" + state
		_, err = tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ('user', $1::uuid, 'update', 'active', 'gesperrt', $2, $3, $4::uuid)`,
			id, state, "Sperre aus domainctl im PDH aufgehoben: „gesperrt“ → „"+state+"“", getUser(r).ID)
		return err
	})
	switch {
	case errors.Is(err, errDirectoryForbidden):
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	case err != nil:
		componentLog("domainctl").Error().Err(err).Str("user", id).Msg("sperre aufheben")
		http.Error(w, "Die Sperre ließ sich nicht aufheben", http.StatusInternalServerError)
		return
	}
	if note != "nichts" {
		componentLog("domainctl").Info().Str("user", id).Str("von", getUser(r).ID).Msg("sperre aufgehoben")
		h.directoryChanged(ctx, id)
	}
	http.Redirect(w, r, "/admin/domainctl?note="+note, http.StatusSeeOther)
}

// DirectoryUnlinkWeb: POST /users/{id}/domainctl-verknuepfung-loesen – nur für geschützte Konten, bei denen die
// Schnittstelle auch DELETE ablehnt. Wirkt wie DELETE …/verknuepfung; Urheber ist die angemeldete Person.
func (h *Handler) DirectoryUnlinkWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if h.rbac == nil || h.db == nil || !h.hasPermEverywhere(r, permManageUsers) || !h.hasPermEverywhere(r, permDirectorySync) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !h.directoryWritable() {
		http.Error(w, "Dieser Server nimmt gerade keine Änderungen an (Spiegel oder Wartung)", http.StatusConflict)
		return
	}
	id, note := chi.URLParam(r, "id"), "unberuehrt"
	err := h.directoryTx(ctx, func(tx pgx.Tx) error {
		if !bareUUIDRe.MatchString(id) {
			return nil
		}
		var role, kennung string
		err := tx.QueryRow(ctx, `SELECT u.role::text, l.kennung FROM users u JOIN directory_links l ON l.user_id = u.id
			WHERE u.id = $1::uuid FOR UPDATE`, id).Scan(&role, &kennung)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		free, err := h.directoryUnprotected(ctx, tx, id)
		if err != nil || free[strings.ToLower(id)] {
			return err
		}
		if !h.directoryMayUnlock(r, role, true) {
			return errDirectoryForbidden
		}
		note = "geloest"
		return directoryDropLink(ctx, tx, id, kennung, getUser(r).ID, "Im PDH: ")
	})
	switch {
	case errors.Is(err, errDirectoryForbidden):
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	case err != nil:
		componentLog("domainctl").Error().Err(err).Str("user", id).Msg("verknüpfung lösen")
		http.Error(w, "Die Verknüpfung ließ sich nicht lösen", http.StatusInternalServerError)
		return
	}
	if note == "geloest" {
		componentLog("domainctl").Info().Str("user", id).Str("von", getUser(r).ID).Msg("verknüpfung gelöst")
	}
	http.Redirect(w, r, "/admin/domainctl?note="+note, http.StatusSeeOther)
}

// ---- Widget ----

func loadStatDirectory(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	role, err := h.roleOf(ctx, uid)
	if err != nil {
		return nil, err
	}
	if h.rbac == nil {
		return statData{Value: "–"}, nil
	}
	if all, _ := h.rbac.Scope(uid, role, permDirectorySync); !all { // wie die Seite: nur mit dem Recht überall
		return statData{Value: "–"}, nil
	}
	var copies, linked, locked int
	if err := h.db.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM users WHERE directory_copy), (SELECT COUNT(*) FROM directory_links),
		(SELECT COUNT(*) FROM users WHERE directory_lock <> '')`).Scan(&copies, &linked, &locked); err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	sub, alert := tr(lang, "Kopien · %d verknüpft", linked), false
	st, err := h.directoryCoupling(ctx, h.db)
	if err != nil {
		return nil, err
	}
	if !h.directoryOn(ctx) {
		sub = tr(lang, "Abgleich ausgeschaltet")
	} else if st.Coupled() {
		devs, err := h.directoryDeviceRows(ctx, h.db)
		if err != nil {
			return nil, err
		}
		switch {
		case st.WarnedAt != nil:
			sub, alert = tr(lang, "domainctl antwortet nicht"), true
		case directoryMainMissing(devs):
			sub, alert = tr(lang, "Hauptgerät antwortet nicht"), true
		default:
			sub += " · " + tr(lang, "gekoppelt")
		}
	}
	if locked > 0 {
		sub += " · " + tr(lang, "%d gesperrt", locked)
	}
	return statData{Value: fmt.Sprint(copies), Sub: sub, Color: "blue", URL: "/admin/domainctl", Alert: alert}, nil
}

// directoryKeptHistory: Eine Deaktivierung im PDH hat die Sperre aus domainctl übernommen. Nur wenn das auch
// gelungen ist (Sperre leer, Konto inaktiv) – bei der Schnittstelle wird nach dem Schreiben geprüft.
func (h *Handler) directoryKeptHistory(ctx context.Context, id, by string) {
	if h.db != nil {
		var done bool
		if err := h.db.QueryRow(ctx, `SELECT NOT active AND directory_lock = '' FROM users WHERE id = $1::uuid`, id).Scan(&done); err != nil || !done {
			return
		}
	}
	h.addHistory(ctx, "user", id, "update", "active", "gesperrt", "gesperrt",
		"Sperre aus domainctl im PDH übernommen: domainctl kann sie nicht mehr aufheben", by)
	ncSyncSoon()
}

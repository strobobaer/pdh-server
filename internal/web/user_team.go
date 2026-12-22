package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/pkg/database"
)

// Vorgesetzte und die Konten ihrer direkten und indirekten Mitarbeitenden (users.manager_id). Ohne
// Verwaltungsrecht an diesem Konto (mayManageAccount) ändern sie nur Vor- und Nachname, Telefon,
// Abteilung, Vorgesetzten und die Dienst-Kennzeichen. Alles andere bleibt auf dem gespeicherten Stand –
// vor allem, womit man sich als die Person anmelden oder ihre Rechte ändern könnte. Beide Speicherwege
// (UserSaveWeb, UserMasterSaveWeb) gehen durch saveTeamProfile, das nur die erlaubten Spalten schreibt.

// teamLockedField: Formularfeld, das für Vorgesetzte gesperrt ist.
type teamLockedField struct {
	key, label, stored string
	marker             string // nur Kästchen: dieses Feld ist immer dabei – fehlt dann key, ist der Haken weg
	box                bool
	secret             bool // jeder nicht leere Wert wird abgelehnt, auch der gespeicherte: sonst ließe er sich erraten
}

func boxValue(on bool) string {
	if on {
		return "on"
	}
	return ""
}

// teamLockedFields: alle gesperrten Felder mit ihrem gespeicherten Wert. Neue Felder im Reiter
// Stammdaten gehören hierher, außer Vorgesetzte sollen sie ausdrücklich ändern.
func teamLockedFields(u *users.User, m userMaster, nextcloudAdmin bool) []teamLockedField {
	return []teamLockedField{
		{key: "username", label: "Benutzername", stored: u.Username},
		{key: "email", label: "E-Mail", stored: u.Email},
		{key: "password", label: "Passwort", secret: true}, // leer = unverändert
		{key: "role", label: "Rolle", stored: string(u.Role)},
		{key: "nextcloud_user_id", label: "Nextcloud-Benutzer", stored: u.NextcloudUserID, secret: true},
		{key: "nextcloud_admin", label: "Administrator in Nextcloud", stored: boxValue(nextcloudAdmin), box: true, marker: "nextcloud_admin_shown"},
		{key: "is_system_user", label: "Systemnutzer", stored: boxValue(u.IsSystemUser), box: true},
		{key: "personnel_no", label: "Personalnummer", stored: m.PersonnelNo},
		{key: "job_title", label: "Funktion / Stelle", stored: m.JobTitle},
		{key: "cost_center_id", label: "Kostenstelle", stored: m.CostCenterID},
		{key: "work_location", label: "Arbeitsort / Standort", stored: m.WorkLocation},
		{key: "entry_date", label: "Eintritt", stored: m.EntryDate},
		{key: "exit_date", label: "Austritt", stored: m.ExitDate},
		{key: "language", label: "Sprache", stored: m.Language},
		{key: "live_translate", label: "Live-Übersetzung", stored: boxValue(m.LiveTranslate), box: true, marker: "lt_submitted"},
		{key: "translate_lang", label: "Live-Übersetzung", stored: m.TranslateLang},
		{key: "notes", label: "Notizen (dienstlich)", stored: m.Notes},
		{key: "broker_tickets", label: "Broker für Tickets", stored: boxValue(m.BrokerTickets), box: true},
		{key: "broker_faults", label: "Broker für Störungen", stored: boxValue(m.BrokerFaults), box: true},
		{key: "broker_tasks", label: "Broker für Aufgaben", stored: boxValue(m.BrokerTasks), box: true},
		{key: "broker_maintenance", label: "Broker für Wartungen", stored: boxValue(m.BrokerMaintenance), box: true},
		{key: "broker_mail", label: "Broker für E-Mail-Eingang", stored: boxValue(m.BrokerMail), box: true},
	}
}

// teamDenied: Beschriftung des ersten gesperrten Feldes, das die Anfrage ändern will ("" = keines).
// Ein fehlendes Feld ändert nichts, der gespeicherte Wert darf mitkommen (außer bei secret).
func teamDenied(form url.Values, fields []teamLockedField) string {
	norm := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	for _, f := range fields {
		sent := form[f.key]
		if _, ok := form[f.marker]; f.marker != "" && ok && len(sent) == 0 {
			sent = []string{""}
		}
		for _, v := range sent {
			if f.box && v != "on" {
				v = ""
			}
			if f.secret && v != "" || norm(v) != norm(f.stored) {
				return f.label
			}
		}
	}
	// Terminal des Systembenutzers (Anmeldeart, freier Benutzer, Auswahl …): kein Feld davon
	for k := range form {
		if strings.HasPrefix(k, "terminal_") {
			return "Terminal"
		}
	}
	if _, ok := form["leitstand_id"]; ok {
		return "Leitstand"
	}
	return ""
}

// teamError: Ablehnung mit dem Text für die Anzeige und der Antwort des Servers.
type teamError struct {
	status int
	msg    string
	note   string // Kennzeichen aus userNotes: Person nicht mehr unterstellt oder Konto weg, der Reiter Stammdaten ist kein Ziel mehr
}

// Feste Meldungen für Rücksprünge auf die Benutzerseiten (?note=…). Ein unbekanntes Kennzeichen zeigt nichts an –
// so bringt ein präparierter Link keinen freien Text ins PDH.
const (
	noteNoMaster    = "no_master"
	noteTeamMoved   = "team_moved"
	noteAccountGone = "account_gone"
)

var userNotes = map[string]string{
	noteNoMaster:    "Die Stammdaten dieser Person darfst du nicht ändern, etwa weil sie dir nicht mehr unterstellt ist. Es wurde nichts gespeichert.",
	noteTeamMoved:   "Diese Person ist dir nicht mehr unterstellt. Es wurde nichts gespeichert.",
	noteAccountGone: "Das Konto gibt es nicht mehr. Es wurde nichts gespeichert.",
}

// userNote: übersetzte Meldung zu einem Kennzeichen, "" für unbekannte.
func userNote(lang, key string) string {
	if s, ok := userNotes[key]; ok {
		return tr(lang, s)
	}
	return ""
}

func (e *teamError) Error() string { return e.msg }

// canonicalID: Kennung in Standardform (wie gespeichert); keine gültige Kennung bleibt, wie sie ist.
func canonicalID(v string) string {
	if p, err := uuid.Parse(strings.TrimSpace(v)); err == nil {
		return p.String()
	}
	return v
}

// teamNote: Kennzeichen, wenn die Person nicht mehr erreichbar ist (nicht mehr unterstellt, Konto weg), sonst "".
func teamNote(err error) string {
	var e *teamError
	if errors.As(err, &e) {
		return e.note
	}
	return ""
}

// teamStatus: HTTP-Status zu einem Fehler aus saveTeamProfile.
func teamStatus(err error) int {
	var e *teamError
	if errors.As(err, &e) {
		return e.status
	}
	return http.StatusBadRequest
}

// teamDeptPerms: Rechte, mit denen man sich als eine Person anmelden oder ihr Konto ändern kann und die an
// der Abteilung der Person hängen. Heute nur die Freigabe von App-Geräten (app_admin.go): Wer sie in einer
// Abteilung hat, gibt dort ein Handy für jede Person mit niedrigerem Rang frei. Alle anderen solchen Rechte
// (Benutzer verwalten, Einzelrechte, Terminals, PIN, Zertifikate) fragen nicht nach der Abteilung der Person.
var teamDeptPerms = []string{permAppAdmin}

// teamMoveGivesAccess: bekäme die handelnde Person durch den Wechsel der Abteilung eines dieser Rechte an
// der Person, das sie an ihr bisher nicht hat? Ohne Abteilung zählt nur ein Recht, das überall gilt.
func (h *Handler) teamMoveGivesAccess(r *http.Request, from, to string) bool {
	if to == "" || h.rbac == nil {
		return false
	}
	for _, perm := range teamDeptPerms {
		if h.mayGrantIn(r, perm, to) && !h.mayGrantIn(r, perm, from) {
			return true
		}
	}
	return false
}

// teamFieldsOK prüft das Formular eines Vorgesetzten, bevor etwas gespeichert wird: Ein gesperrtes Feld mit
// anderem Wert wird mit seinem Namen abgelehnt.
func (h *Handler) teamFieldsOK(r *http.Request, u *users.User) error {
	m, err := h.loadUserMasterErr(r.Context(), u.ID)
	if err != nil {
		return &teamError{http.StatusInternalServerError, database.UserError(err).Error(), ""}
	}
	label := teamDenied(r.Form, teamLockedFields(u, m, h.userNextcloudAdmin(r.Context(), u.ID)))
	if label == "" {
		return nil
	}
	h.logTeamDenied(r, u.ID, label)
	lang := h.requestLang(r)
	return &teamError{http.StatusForbidden, tr(lang, "„%s“ ändert bei dieser Person nur die Benutzerverwaltung. Es wurde nichts gespeichert.", tr(lang, label)), ""}
}

// userFieldsViewable: darf der Reiter „Feldsätze“ der Personenseite die Zusatzfelder abrufen? Gleiche Prüfung
// wie der Abruf selbst (canViewRecord); Vorgesetzte ohne Ansichtsrecht für Benutzer bekommen sonst 403.
func (h *Handler) userFieldsViewable(r *http.Request, id string) bool {
	m, ok := fieldModuleByKey("user")
	return ok && h.canViewRecord(r, m, id)
}

func (h *Handler) logTeamDenied(r *http.Request, id, what string) {
	componentLog("rechte").Info().Str("user", getUser(r).ID).Str("konto", id).Str("feld", what).Msg("vorgesetzter: änderung abgelehnt")
}

// saveTeamProfile speichert, was Vorgesetzte ändern dürfen: nur gesendete Felder, alles oder nichts. Die
// Person ist dabei gesperrt, und die Unterstellung wird noch einmal geprüft. Die Kästchen zählen nur mit
// duties_submitted als Ganzes; ohne das Kennzeichen kommt höchstens ein Haken hinzu.
func (h *Handler) saveTeamProfile(r *http.Request, u *users.User) error {
	if err := h.teamFieldsOK(r, u); err != nil {
		return err
	}
	ctx, lang := r.Context(), h.requestLang(r)
	internal := func(err error) error {
		return &teamError{http.StatusInternalServerError, database.UserError(err).Error(), ""}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return internal(err)
	}
	defer tx.Rollback(ctx)
	var dept, deptID, managerID string
	err = tx.QueryRow(ctx, `SELECT COALESCE(department, ''), COALESCE(department_id::text, ''), COALESCE(manager_id::text, '')
		FROM users WHERE id = $1::uuid AND active FOR UPDATE`, u.ID).Scan(&dept, &deptID, &managerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return &teamError{http.StatusNotFound, tr(lang, "Das Konto gibt es nicht mehr. Es wurde nichts gespeichert."), noteAccountGone}
	}
	if err != nil {
		return internal(err)
	}
	if sub, err := users.IsSubordinate(ctx, tx, getUser(r).ID, u.ID); err != nil {
		return internal(err)
	} else if !sub {
		return &teamError{http.StatusForbidden, tr(lang, "Diese Person ist dir nicht mehr unterstellt. Es wurde nichts gespeichert."), noteTeamMoved}
	}

	var cols []string
	args := []any{u.ID}
	set := func(col, cast string, v any) { // col nur aus den festen Listen unten
		args = append(args, v)
		cols = append(cols, fmt.Sprintf("%s = $%d%s", col, len(args), cast))
	}
	sent := func(k string) (string, bool) {
		_, ok := r.Form[k]
		return strings.TrimSpace(r.FormValue(k)), ok
	}
	for _, k := range []string{"first_name", "last_name", "phone", "phone_internal", "phone_mobile"} {
		v, ok := sent(k)
		if !ok {
			continue
		}
		if v == "" && strings.HasSuffix(k, "_name") {
			return &teamError{http.StatusBadRequest, tr(lang, "Vorname und Nachname sind Pflichtfelder"), ""}
		}
		set(k, "", v)
	}
	// Mit duties_submitted gilt der Satz als Ganzes (fehlt = kein Haken). Ohne das Kennzeichen setzt nur „on“
	// (der Wert der Vorlage) einen Haken; jeder andere oder leere Wert ändert nichts.
	_, all := r.Form["duties_submitted"]
	for _, k := range []string{"on_call_duty", "shift_locksmith_1", "shift_locksmith_2", "sharpening", "heating_fill", "shift_leader"} {
		v, _ := sent(k)
		if all || v == "on" {
			set(k, "", v == "on")
		}
	}
	// Abteilung: unverändert oder eine vorhandene aktive; leer („keine Abteilung“) nur über die Benutzerverwaltung,
	// hier abgelehnt (die Eingabe ist getrimmt, Leerzeichen zählen als leer). Geschrieben wird die Kennung – der Name würde
	// am Datenbank-Auslöser (Migration 084) eine neue Abteilung anlegen.
	if name, ok := sent("department"); ok && !strings.EqualFold(name, strings.TrimSpace(dept)) {
		if u.Role == users.RoleAdmin && strings.TrimSpace(dept) != "" && h.adminHomeMode(ctx) == "on" {
			// Stammabteilung eines Administrators: nur die Benutzerverwaltung mit Kennwort-Bestätigung (admin_home_gate.go)
			h.logTeamDenied(r, u.ID, "Stammabteilung")
			return &teamError{http.StatusForbidden, tr(lang, msgAdminHomeChange), ""}
		}
		to := ""
		if name == "" { // „keine Abteilung“ setzt nur die Benutzerverwaltung (Entscheidung 05.12.2026)
			h.logTeamDenied(r, u.ID, "Abteilung leeren")
			return &teamError{http.StatusForbidden, tr(lang, "„Keine Abteilung“ setzt bei dieser Person nur die Benutzerverwaltung. Bitte eine Abteilung wählen. Es wurde nichts gespeichert."), ""}
		}
		err := tx.QueryRow(ctx, `SELECT id::text FROM departments WHERE active AND lower(name) = lower($1)`, name).Scan(&to)
		if errors.Is(err, pgx.ErrNoRows) {
			return &teamError{http.StatusBadRequest, tr(lang, "Die Abteilung „%s“ gibt es nicht. Bitte eine vorhandene wählen. Es wurde nichts gespeichert.", name), ""}
		}
		if err != nil {
			return internal(err)
		}
		if h.teamMoveGivesAccess(r, deptID, to) {
			h.logTeamDenied(r, u.ID, "Abteilung")
			return &teamError{http.StatusForbidden, tr(lang, "In die Abteilung „%s“ versetzt diese Person nur die Benutzerverwaltung, weil du dort App-Geräte freigibst. Es wurde nichts gespeichert.", name), ""}
		}
		set("department_id", "::uuid", optionalID(to))
	}
	if v, ok := sent("manager_id"); ok && canonicalID(v) != managerID {
		to, err := validManagerID(u.ID, v, func(managerID, targetID string) (bool, error) {
			return users.IsSubordinate(ctx, tx, managerID, targetID)
		})
		if err != nil {
			return &teamError{http.StatusBadRequest, err.Error(), ""}
		}
		set("manager_id", "::uuid", to)
	}
	if len(cols) == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE users SET `+strings.Join(cols, ", ")+`, updated_at = NOW() WHERE id = $1::uuid AND active`, args...)
	if err == nil && tag.RowsAffected() != 1 {
		err = fmt.Errorf("konto %s nicht gespeichert", u.ID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return &teamError{http.StatusBadRequest, database.UserError(err).Error(), ""}
	}
	return nil
}

// accountIDFields: Felder der Personen-Historie mit Kennungen, die zur Anmeldung gehören.
var accountIDFields = map[string]bool{"nextcloud_user_id": true}

// seesAccountIDs: Kennungen in der Historie einer Person sehen sie selbst und wer ihr Konto verwalten darf.
func (h *Handler) seesAccountIDs(r *http.Request, id string) bool {
	if getUser(r).ID == id {
		return true
	}
	var role string
	if err := h.db.QueryRow(r.Context(), `SELECT role::text FROM users WHERE id = $1::uuid`, id).Scan(&role); err != nil {
		return false
	}
	return h.mayManageAccount(r, id, role)
}

// hideAccountIDs: der Eintrag bleibt, Werte und Meldung (sie nennt die Kennung) nicht.
func hideAccountIDs(rows []HistoryView) {
	for i := range rows {
		if accountIDFields[rows[i].FieldName] {
			rows[i].OldValue, rows[i].NewValue, rows[i].Message = "", "", ""
		}
	}
}

package web

// Schnittstelle domainctl ↔ PDH: Lesen und Schreiben in der Datenbank. Jeder Schreibweg läuft in einer
// Transaktion, prüft zuerst „geschützt“ und schreibt den Änderungsverlauf mit altem und neuem Wert.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/rbac"
)

type dirUser struct {
	ID         string   `json:"id"`
	Stand      string   `json:"stand"`
	Konto      string   `json:"konto"`
	Vorname    string   `json:"vorname"`
	Nachname   string   `json:"nachname"`
	Mail       string   `json:"mail"`
	Zustand    string   `json:"zustand"` // aktiv, gesperrt, kopie
	Rolle      string   `json:"rolle"`
	Gruppen    []string `json:"gruppen"`
	Geschuetzt bool     `json:"geschuetzt"`
	Kennung    string   `json:"kennung"`
	Nextcloud  string   `json:"nextcloud"`
}

type dirRole struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Geschuetzt bool   `json:"geschuetzt"`
}

type dirGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type dirCreate struct {
	Kennung  string `json:"kennung"`
	Konto    string `json:"konto"`
	Vorname  string `json:"vorname"`
	Nachname string `json:"nachname"`
	Mail     string `json:"mail"`
}

// dirPatch: nur gesendete Felder ändern sich.
type dirPatch struct {
	Vorname  *string   `json:"vorname"`
	Nachname *string   `json:"nachname"`
	Mail     *string   `json:"mail"`
	Gesperrt *bool     `json:"gesperrt"`
	Rolle    *string   `json:"rolle"`
	Gruppen  *[]string `json:"gruppen"`
}

type dirError struct {
	status     int
	msg, field string
}

func (e *dirError) Error() string { return e.msg }

func dirErr(status int, field, msg string) error {
	return &dirError{status: status, msg: msg, field: field}
}

var directoryKennungRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// directorySafePerms: die Positivliste als Feld für SQL.
func (h *Handler) directorySafePerms(ctx context.Context, q dirQuerier) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT key FROM permissions`)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	safe := []string{}
	for _, k := range keys {
		if rbac.DirectorySafe(k) {
			safe = append(safe, k)
		}
	}
	return safe, nil
}

type dirQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// dirRoleRights: Hat die Rolle ein Recht außerhalb der täglichen Arbeit ($1)? Dahinter folgt der Rollenschlüssel.
const dirRoleRights = `EXISTS (SELECT 1 FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
		JOIN permissions p ON p.id = rp.permission_id WHERE p.key <> ALL($1) AND r.key = `

// directoryUsers: alle Personen (id = "") oder eine. Systemkonten, Bots, Terminals und Externe fehlen.
func (h *Handler) directoryUsers(ctx context.Context, q dirQuerier, id string) ([]dirUser, error) {
	safe, err := h.directorySafePerms(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		SELECT u.id::text, u.username, u.first_name, u.last_name, COALESCE(u.email, ''), u.role::text, u.active, u.directory_copy,
		       COALESCE(u.nextcloud_user_id, ''), COALESCE(l.kennung, ''),
		       COALESCE((SELECT string_agg(g.id::text, ',' ORDER BY g.id::text) FROM user_group_members m
		                   JOIN user_groups g ON g.id = m.group_id AND g.active WHERE m.user_id = u.id), ''),
		       (u.role::text = 'admin' OR u.extra_role IS NOT NULL OR u.sso_password_exempt OR u.nextcloud_admin
		        OR `+dirRoleRights+`u.role::text)
		        OR EXISTS (SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		                    WHERE up.user_id = u.id AND up.granted AND p.key <> ALL($1)))
		  FROM users u
		  LEFT JOIN directory_links l ON l.user_id = u.id
		 WHERE NOT u.is_system_user AND NOT u.is_bot AND NOT u.is_external AND ($2 = '' OR u.id = NULLIF($2, '')::uuid)
		 ORDER BY lower(u.username), u.id`, safe, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dirUser{}
	for rows.Next() {
		var u dirUser
		var active, isCopy bool
		var groups string
		if err := rows.Scan(&u.ID, &u.Konto, &u.Vorname, &u.Nachname, &u.Mail, &u.Rolle, &active, &isCopy,
			&u.Nextcloud, &u.Kennung, &groups, &u.Geschuetzt); err != nil {
			return nil, err
		}
		switch {
		case active:
			u.Zustand = "aktiv"
		case isCopy:
			u.Zustand = "kopie"
		default:
			u.Zustand = "gesperrt"
		}
		u.Gruppen = []string{}
		if groups != "" {
			u.Gruppen = strings.Split(groups, ",")
		}
		raw, err := json.Marshal(u)
		if err != nil {
			return nil, err
		}
		u.Stand = directoryKeyHash(string(raw))[:32]
		out = append(out, u)
	}
	return out, rows.Err()
}

func (h *Handler) directoryRoles(ctx context.Context, q dirQuerier) ([]dirRole, error) {
	safe, err := h.directorySafePerms(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT o.key, o.label, (o.key = 'admin' OR `+dirRoleRights+`o.key))
		FROM roles o ORDER BY o.level, o.key`, safe)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[dirRole])
}

func (h *Handler) directoryGroups(ctx context.Context, q dirQuerier) ([]dirGroup, error) {
	rows, err := q.Query(ctx, `SELECT id::text, name FROM user_groups WHERE active ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[dirGroup])
}

// directoryTx: Schreibwege der Schnittstelle laufen nacheinander.
func (h *Handler) directoryTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh.directory'))`); err != nil {
		return err
	}
	// Rechte bleiben bis zum Ende stehen, damit die Schutzprüfung auch beim Schreiben noch gilt.
	if _, err := tx.Exec(ctx, `LOCK TABLE role_permissions, user_permissions IN SHARE MODE`); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// directoryTarget sperrt die Zeile der Person und lehnt geschützte Konten ab.
func (h *Handler) directoryTarget(ctx context.Context, tx pgx.Tx, id string) (dirUser, error) {
	missing := dirErr(http.StatusNotFound, "", "Diesen Benutzer gibt es nicht.")
	if !bareUUIDRe.MatchString(id) {
		return dirUser{}, missing
	}
	var found string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id = $1::uuid FOR UPDATE`, id).Scan(&found); errors.Is(err, pgx.ErrNoRows) {
		return dirUser{}, missing
	} else if err != nil {
		return dirUser{}, err
	}
	list, err := h.directoryUsers(ctx, tx, found)
	if err != nil {
		return dirUser{}, err
	}
	if len(list) == 0 {
		return dirUser{}, missing
	}
	if list[0].Geschuetzt {
		return dirUser{}, dirErr(http.StatusForbidden, "", "Dieses Konto ist geschützt und wird nur im PDH selbst geändert.")
	}
	return list[0], nil
}

// directoryHistory: ein Eintrag im Verlauf der Person, Urheber „domainctl“.
func directoryHistory(ctx context.Context, tx pgx.Tx, id, action, field, oldValue, newValue, what string) error {
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('user', $1::uuid, $2, $3, $4, $5, $6, $7::uuid)`,
		id, action, field, oldValue, newValue, "domainctl: "+what, directoryUserID)
	return err
}

// ---- Prüfungen ----

func directoryName(v, field, what string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || utf8.RuneCountInString(v) > 100 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return "", dirErr(http.StatusUnprocessableEntity, field, what+" fehlt oder ist ungültig (höchstens 100 Zeichen).")
	}
	return v, nil
}

func directoryMail(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	a, err := mail.ParseAddress(v)
	if err != nil || a.Address != v || utf8.RuneCountInString(v) > 255 {
		return "", dirErr(http.StatusUnprocessableEntity, "mail", "Die E-Mail-Adresse ist ungültig.")
	}
	return v, nil
}

// directoryTaken: Gibt es den Wert schon als Benutzername oder E-Mail einer anderen Person? Beides dient
// zur Anmeldung, darum zählt es über Kreuz.
func directoryTaken(ctx context.Context, tx pgx.Tx, value, field, except string) error {
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE (lower(username) = lower($1) OR lower(COALESCE(email, '')) = lower($1))
		AND ($2 = '' OR id <> NULLIF($2, '')::uuid))`, value, except).Scan(&taken); err != nil {
		return err
	}
	if !taken {
		return nil
	}
	if field == "mail" {
		return dirErr(http.StatusConflict, field, "Diese E-Mail-Adresse gibt es im PDH schon.")
	}
	return dirErr(http.StatusConflict, field, "Diesen Kontonamen gibt es im PDH schon.")
}

func directoryKennung(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if !directoryKennungRe.MatchString(v) {
		return "", dirErr(http.StatusUnprocessableEntity, "kennung", "Die Kennung ist keine objectGUID.")
	}
	return v, nil
}

// ---- Schreibwege ----

// directoryCreateUser legt eine Kopie an; gibt es die Kennung schon, kommt der vorhandene Stand (created = false).
func (h *Handler) directoryCreateUser(ctx context.Context, in dirCreate) (dirUser, bool, error) {
	var out dirUser
	created := false
	kennung, err := directoryKennung(in.Kennung)
	if err != nil {
		return out, false, err
	}
	err = h.directoryTx(ctx, func(tx pgx.Tx) error {
		var have string
		err := tx.QueryRow(ctx, `SELECT user_id::text FROM directory_links WHERE kennung = $1`, kennung).Scan(&have)
		if err == nil {
			list, err := h.directoryUsers(ctx, tx, have)
			if err != nil || len(list) == 0 {
				return errors.Join(err, dirErr(http.StatusConflict, "kennung", "Diese Kennung gehört zu einem Konto, das die Schnittstelle nicht führt."))
			}
			out = list[0]
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		konto := in.Konto
		if konto == "" || utf8.RuneCountInString(konto) > 50 || strings.IndexFunc(konto, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return dirErr(http.StatusUnprocessableEntity, "konto", "Der Kontoname fehlt oder ist ungültig (höchstens 50 Zeichen, ohne Leerzeichen).")
		}
		first, err := directoryName(in.Vorname, "vorname", "Der Vorname")
		if err != nil {
			return err
		}
		last, err := directoryName(in.Nachname, "nachname", "Der Nachname")
		if err != nil {
			return err
		}
		addr, err := directoryMail(in.Mail)
		if err != nil {
			return err
		}
		if err := directoryTaken(ctx, tx, konto, "konto", ""); err != nil {
			return err
		}
		if addr != "" {
			if err := directoryTaken(ctx, tx, addr, "mail", ""); err != nil {
				return err
			}
		}
		// die niedrigste Rolle, die nicht geschützt ist („viewer“ zuerst)
		roles, err := h.directoryRoles(ctx, tx)
		if err != nil {
			return err
		}
		role := ""
		for _, r := range roles {
			if !r.Geschuetzt && (role == "" || r.Key == "viewer") {
				role = r.Key
			}
		}
		if role == "" {
			return dirErr(http.StatusConflict, "rolle", "Im PDH gibt es keine Rolle ohne Verwaltungsrechte.")
		}
		unusable := make([]byte, 32) // kein Passwort passt je dazu; erst „Freischalten“ macht den Weg zum Setzen frei
		if _, err := rand.Read(unusable); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone, active, directory_copy)
			VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, '', '', false, true) RETURNING id::text`,
			konto, addr, "!directory:"+hex.EncodeToString(unusable), first, last, role).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO directory_links (user_id, kennung) VALUES ($1::uuid, $2)`, id, kennung); err != nil {
			return err
		}
		if err := directoryHistory(ctx, tx, id, "create", "directory_copy", "", konto, "als Kopie angelegt (Konto „"+konto+"“, Rolle "+role+")"); err != nil {
			return err
		}
		list, err := h.directoryUsers(ctx, tx, id)
		if err != nil || len(list) == 0 {
			return errors.Join(err, errors.New("angelegtes konto nicht lesbar"))
		}
		out, created = list[0], true
		return nil
	})
	if err == nil && created {
		componentLog("domainctl").Info().Str("user", out.ID).Msg("kopie angelegt")
	}
	return out, created, err
}

// directoryPatchUser ändert die gesendeten Felder – alle oder keines.
func (h *Handler) directoryPatchUser(ctx context.Context, id, stand string, in dirPatch) (dirUser, error) {
	var out dirUser
	var changed []string
	var locked bool
	var vpn bool
	var devices []string
	err := h.directoryTx(ctx, func(tx pgx.Tx) error {
		changed, locked = nil, false
		u, err := h.directoryTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if u.Kennung == "" {
			return dirErr(http.StatusForbidden, "", "Dieses Konto ist nicht mit der Domäne verknüpft.")
		}
		if stand == "" || stand != u.Stand {
			return dirErr(http.StatusPreconditionFailed, "", "Der Stand ist veraltet. Bitte neu lesen.")
		}
		id = u.ID
		history := func(field, oldValue, newValue, what string) error {
			changed = append(changed, field)
			return directoryHistory(ctx, tx, id, "update", field, oldValue, newValue, what+": „"+oldValue+"“ → „"+newValue+"“")
		}
		text := func(column, field, what, oldValue string, v *string) error {
			if v == nil {
				return nil
			}
			n, err := directoryName(*v, field, what)
			if err != nil || n == oldValue {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET `+column+` = $2, updated_at = NOW() WHERE id = $1::uuid`, id, n); err != nil {
				return err
			}
			return history(column, oldValue, n, what)
		}
		if err := text("first_name", "vorname", "Vorname", u.Vorname, in.Vorname); err != nil {
			return err
		}
		if err := text("last_name", "nachname", "Nachname", u.Nachname, in.Nachname); err != nil {
			return err
		}
		if in.Mail != nil {
			addr, err := directoryMail(*in.Mail)
			if err != nil {
				return err
			}
			if addr != u.Mail {
				if addr != "" {
					if err := directoryTaken(ctx, tx, addr, "mail", id); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(ctx, `UPDATE users SET email = NULLIF($2, ''), updated_at = NOW() WHERE id = $1::uuid`, id, addr); err != nil {
					return err
				}
				// offene Links zum Zurücksetzen gingen an die alte Adresse
				if _, err := tx.Exec(ctx, `DELETE FROM password_resets WHERE user_id = $1::uuid`, id); err != nil {
					return err
				}
				if err := history("email", u.Mail, addr, "E-Mail"); err != nil {
					return err
				}
			}
		}
		if in.Rolle != nil && *in.Rolle != u.Rolle {
			roles, err := h.directoryRoles(ctx, tx)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(roles, func(r dirRole) bool { return r.Key == *in.Rolle })
			if i < 0 {
				return dirErr(http.StatusUnprocessableEntity, "rolle", "Diese Rolle gibt es nicht.")
			}
			if roles[i].Geschuetzt {
				return dirErr(http.StatusForbidden, "rolle", "Diese Rolle ist geschützt und wird nur im PDH vergeben.")
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET role = $2, updated_at = NOW() WHERE id = $1::uuid`, id, *in.Rolle); err != nil {
				return err
			}
			if err := history("role", u.Rolle, *in.Rolle, "Rolle"); err != nil {
				return err
			}
		}
		if in.Gruppen != nil {
			groups, err := h.directoryGroups(ctx, tx)
			if err != nil {
				return err
			}
			names := map[string]string{}
			for _, g := range groups {
				names[g.ID] = g.Name
			}
			want := []string{}
			for _, g := range *in.Gruppen {
				g = strings.ToLower(g)
				if _, ok := names[g]; !ok {
					return dirErr(http.StatusUnprocessableEntity, "gruppen", "Diese Gruppe gibt es nicht.")
				}
				want = append(want, g)
			}
			slices.Sort(want)
			want = slices.Compact(want)
			if !slices.Equal(want, u.Gruppen) {
				if _, err := tx.Exec(ctx, `DELETE FROM user_group_members m USING user_groups g
					WHERE g.id = m.group_id AND g.active AND m.user_id = $1::uuid AND NOT (m.group_id::text = ANY($2))`, id, want); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO user_group_members (group_id, user_id) SELECT g, $1::uuid FROM unnest($2::uuid[]) g
					ON CONFLICT DO NOTHING`, id, want); err != nil {
					return err
				}
				label := func(ids []string) string {
					out := make([]string, len(ids))
					for i, g := range ids {
						out[i] = names[g]
					}
					return strings.Join(out, ", ")
				}
				if err := history("groups", label(u.Gruppen), label(want), "Gruppen"); err != nil {
					return err
				}
			}
		}
		if in.Gesperrt != nil {
			state, err := directorySetLock(ctx, tx, id, *in.Gesperrt)
			if err != nil {
				return err
			}
			if state != "" {
				after := "gesperrt"
				if !*in.Gesperrt {
					after = state
				}
				if err := history("active", u.Zustand, after, "Zustand"); err != nil {
					return err
				}
			}
			if *in.Gesperrt {
				locked = true
				if _, devices, err = directoryEndAccess(ctx, tx, id); err != nil {
					return err
				}
				// Auch schon abgeschaltete Zugänge zählen: Schlug das Anwenden beim letzten Mal fehl,
				// holt erneutes Sperren es nach.
				if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_peers WHERE user_id = $1::uuid)`, id).Scan(&vpn); err != nil {
					return err
				}
			}
		}
		list, err := h.directoryUsers(ctx, tx, id)
		if err != nil || len(list) == 0 {
			return errors.Join(err, errors.New("geändertes konto nicht lesbar"))
		}
		out = list[0]
		return nil
	})
	if err != nil {
		return dirUser{}, err
	}
	if locked {
		for _, d := range devices {
			appDeviceCache.forget(d)
		}
		adminHomeRevoke(out.ID, "")
		if vpn {
			if err := h.vpnApply(context.WithoutCancel(ctx)); err != nil {
				componentLog("domainctl").Error().Err(err).Str("user", out.ID).Msg("vpn nach dem sperren nicht angewendet")
				note := context.WithoutCancel(ctx)
				_ = h.directoryTx(note, func(tx pgx.Tx) error {
					return directoryHistory(note, tx, out.ID, "update", "vpn", "", "", "VPN-Sperre noch nicht angewendet – bitte unter VPN prüfen")
				})
			}
		}
	}
	componentLog("domainctl").Info().Str("user", out.ID).Strs("felder", changed).Msg("konto geändert")
	return out, nil
}

// directorySetLock sperrt bzw. hebt die Sperre auf, die über die Schnittstelle kam. Rückgabe: der neue
// Zustand, "" wenn sich nichts geändert hat.
func directorySetLock(ctx context.Context, tx pgx.Tx, id string, lock bool) (string, error) {
	var active, isCopy bool
	var was string
	if err := tx.QueryRow(ctx, `SELECT active, directory_copy, directory_lock FROM users WHERE id = $1::uuid`, id).Scan(&active, &isCopy, &was); err != nil {
		return "", err
	}
	exec := func(q string) error {
		_, err := tx.Exec(ctx, q, id)
		return err
	}
	switch {
	case lock && active:
		return "gesperrt", exec(`UPDATE users SET active = false, directory_lock = 'aktiv', updated_at = NOW() WHERE id = $1::uuid`)
	case lock && isCopy:
		return "gesperrt", exec(`UPDATE users SET directory_copy = false, directory_lock = 'kopie', directory_nc_release = false, updated_at = NOW() WHERE id = $1::uuid`)
	case lock: // schon gesperrt
		return "", nil
	case was == "kopie": // wieder Kopie, nie aktiv; der Abgleich gibt das Nextcloud-Konto einmal frei
		return "kopie", exec(`UPDATE users SET directory_copy = true, directory_lock = '', directory_nc_release = true, updated_at = NOW() WHERE id = $1::uuid`)
	case was == "aktiv":
		if _, err := tx.Exec(ctx, `SELECT set_config('pdh.directory_release', 'on', true)`); err != nil {
			return "", err
		}
		return "aktiv", exec(`UPDATE users SET active = true, updated_at = NOW() WHERE id = $1::uuid`)
	case active || isCopy: // nichts aufzuheben
		return "", nil
	}
	return "", dirErr(http.StatusForbidden, "gesperrt", "Diese Sperre wurde im PDH gesetzt und wird nur dort aufgehoben.")
}

// directoryEndAccess beendet alle Sitzungen, Schlüssel und App-Zugänge einer gesperrten Person. Sie leben
// auch nach dem Aufheben nicht wieder auf (Ausnahme VPN: abgeschaltet, im PDH wieder einschaltbar).
func directoryEndAccess(ctx context.Context, tx pgx.Tx, id string) (vpn int64, devices []string, err error) {
	rows, err := tx.Query(ctx, `UPDATE app_devices SET revoked_at = now() WHERE user_id = $1::uuid AND revoked_at IS NULL RETURNING id::text`, id)
	if err != nil {
		return 0, nil, err
	}
	if devices, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return 0, nil, err
	}
	for _, q := range []string{
		`UPDATE users SET tokens_valid_after = date_trunc('second', now()) WHERE id = $1::uuid`,
		`DELETE FROM mcp_oauth_pairs WHERE token_id IN (SELECT id FROM mcp_tokens WHERE user_id = $1::uuid)`,
		`UPDATE mcp_tokens SET revoked_at = now() WHERE user_id = $1::uuid AND revoked_at IS NULL`,
		`DELETE FROM login_devices WHERE user_id = $1::uuid`,
		`DELETE FROM push_subscriptions WHERE user_id = $1::uuid`,
		`DELETE FROM password_resets WHERE user_id = $1::uuid`,
		`DELETE FROM terminal_card_sessions WHERE person_id = $1::uuid`,
		`UPDATE terminal_pdh_sessions SET revoked_at = now() WHERE person_id = $1::uuid AND revoked_at IS NULL`,
		`DELETE FROM messenger_links WHERE user_id = $1::uuid`,
	} {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return 0, nil, err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE vpn_peers SET disabled_at = now() WHERE user_id = $1::uuid AND disabled_at IS NULL AND revoked_at IS NULL`, id)
	if err != nil {
		return 0, nil, err
	}
	return tag.RowsAffected(), devices, nil
}

func (h *Handler) directoryLinkUser(ctx context.Context, id, raw string) (dirUser, error) {
	var out dirUser
	kennung, err := directoryKennung(raw)
	if err != nil {
		return out, err
	}
	err = h.directoryTx(ctx, func(tx pgx.Tx) error {
		u, err := h.directoryTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if u.Kennung == kennung {
			out = u
			return nil
		}
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM directory_links WHERE kennung = $1)`, kennung).Scan(&used); err != nil {
			return err
		}
		if u.Kennung != "" {
			return dirErr(http.StatusConflict, "", "Dieses Konto ist schon anders verknüpft.")
		}
		if used {
			return dirErr(http.StatusConflict, "kennung", "Diese Kennung ist schon mit einem anderen Konto verknüpft.")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO directory_links (user_id, kennung) VALUES ($1::uuid, $2)`, u.ID, kennung); err != nil {
			return err
		}
		if err := directoryHistory(ctx, tx, u.ID, "update", "directory_link", "", kennung, "mit dem Domänen-Konto "+kennung+" verknüpft"); err != nil {
			return err
		}
		return h.directoryReload(ctx, tx, u.ID, &out)
	})
	return out, err
}

func (h *Handler) directoryUnlinkUser(ctx context.Context, id string) (dirUser, error) {
	var out dirUser
	err := h.directoryTx(ctx, func(tx pgx.Tx) error {
		u, err := h.directoryTarget(ctx, tx, id)
		if err != nil {
			return err
		}
		if u.Kennung == "" {
			out = u
			return nil
		}
		if err := directoryDropLink(ctx, tx, u.ID, u.Kennung, directoryUserID, "domainctl: "); err != nil {
			return err
		}
		return h.directoryReload(ctx, tx, u.ID, &out)
	})
	return out, err
}

// directoryDropLink löst die Verknüpfung und vermerkt es im Verlauf (Schnittstelle und Verwaltungsseite).
// Das Konto selbst bleibt, wie es ist.
func directoryDropLink(ctx context.Context, tx pgx.Tx, id, kennung, by, who string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM directory_links WHERE user_id = $1::uuid`, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('user', $1::uuid, 'update', 'directory_link', $2, '', $3, $4::uuid)`,
		id, kennung, who+"Verknüpfung mit dem Domänen-Konto "+kennung+" gelöst", by)
	return err
}

func (h *Handler) directoryReload(ctx context.Context, tx pgx.Tx, id string, out *dirUser) error {
	list, err := h.directoryUsers(ctx, tx, id)
	if err != nil || len(list) == 0 {
		return errors.Join(err, errors.New("konto nicht lesbar"))
	}
	*out = list[0]
	return nil
}

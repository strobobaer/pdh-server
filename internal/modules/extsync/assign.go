package extsync

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Zuständigkeit nach Kategorie (0.82.101, Entwurf Abschnitt 4, Festlegung 10).
// Reihenfolge je Feld: Eintrag der Zuordnungsliste „Kategorie“ → Angaben der
// Kategorie → (nur Verantwortliche) Anlagenverantwortlicher über den Auslöser
// pdh_infra_responsible_default → Broker der Art (nur ohne Zuweisung). Gefüllt
// werden nur leere Felder; ausdrücklich gesetzte bleiben. Nur aktive Gruppen und
// Personen zählen (wie im Auslöser pdh_category_assign, Migration 245).

// actionAssign: Verlaufseintrag „Zuständigkeit aus Kategorie“.
const actionAssign = "assign"

// Interne Schlüssel in den Werten für Create (keine Felder des Katalogs): die
// Zuständigkeit aus der Zuordnungsliste. Create ergänzt die Kategorie.
const (
	valAssignGroup       = "assign_group"
	valAssignUser        = "assign_user"
	valAssignResponsible = "assign_responsible"
)

// setAssignValues legt die Zuständigkeit des Listeneintrags in die Werte.
func setAssignValues(vals map[string]string, t MapTarget) {
	for k, p := range map[string]*string{valAssignGroup: t.GroupID, valAssignUser: t.UserID, valAssignResponsible: t.ResponsibleID} {
		if p != nil && strings.TrimSpace(*p) != "" {
			vals[k] = strings.TrimSpace(*p)
		}
	}
}

// withAssign: Kopie der Werte mit der errechneten Zuständigkeit (für Create).
func withAssign(values map[string]string, a assignment) map[string]string {
	out := make(map[string]string, len(values)+3)
	for k, v := range values {
		out[k] = v
	}
	out[valAssignGroup], out[valAssignUser], out[valAssignResponsible] = a.Group, a.User, a.Responsible
	return out
}

// assignPtrs: Gruppe, Person und Verantwortliche aus den Werten (nil = leer).
func assignPtrs(v map[string]string) (group, user, responsible *string) {
	p := func(k string) *string {
		if s := strings.TrimSpace(v[k]); s != "" {
			return &s
		}
		return nil
	}
	return p(valAssignGroup), p(valAssignUser), p(valAssignResponsible)
}

// assignment: errechnete Zuständigkeit ("" = keine Angabe).
type assignment struct {
	Group, User, Responsible string
	Category                 string // Name der Kategorie (für den Verlauf)
	FromList                 bool   // mindestens ein Feld kam aus der Zuordnungsliste
}

func (a assignment) empty() bool { return a.Group == "" && a.User == "" && a.Responsible == "" }

// message: Verlaufstext.
func (a assignment) message() string {
	if a.FromList {
		return "Zuständigkeit aus der Zuordnungsliste „Kategorie“ des Abgleichs (Kategorie „" + a.Category + "“)"
	}
	return "Zuständigkeit aus Kategorie „" + a.Category + "“"
}

// resolveAssign rechnet die Zuständigkeit aus dem Listeneintrag (listGroup …,
// "" = keine Angabe) und der Kategorie categoryID ("" = keine): je Feld die
// Liste vor der Kategorie. Inaktive oder gelöschte Gruppen und Personen entfallen.
func resolveAssign(ctx context.Context, q rowQuerier, categoryID, listGroup, listUser, listResp string) (assignment, error) {
	var a assignment
	var lg, lu, lr, cg, cu, cr string
	err := q.QueryRow(ctx, `
		SELECT COALESCE(c.name, ''),
			COALESCE((SELECT g.id::text FROM user_groups g WHERE g.id = NULLIF($2, '')::uuid AND g.active), ''),
			COALESCE((SELECT u.id::text FROM users u WHERE u.id = NULLIF($3, '')::uuid AND u.active), ''),
			COALESCE((SELECT u.id::text FROM users u WHERE u.id = NULLIF($4, '')::uuid AND u.active), ''),
			COALESCE((SELECT g.id::text FROM user_groups g WHERE g.id = c.assign_group_id AND g.active), ''),
			COALESCE((SELECT u.id::text FROM users u WHERE u.id = c.assign_user_id AND u.active), ''),
			COALESCE((SELECT u.id::text FROM users u WHERE u.id = c.responsible_user_id AND u.active), '')
		FROM (SELECT 1) one LEFT JOIN categories c ON c.id = NULLIF($1, '')::uuid`,
		strings.TrimSpace(categoryID), listGroup, listUser, listResp).Scan(&a.Category, &lg, &lu, &lr, &cg, &cu, &cr)
	if err != nil {
		return assignment{}, fmt.Errorf("abgleich: zuständigkeit lesen: %w", err)
	}
	a.FromList = lg != "" || lu != "" || lr != ""
	a.Group, a.User, a.Responsible = firstNonEmpty(lg, cg), firstNonEmpty(lu, cu), firstNonEmpty(lr, cr)
	return a, nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// assignTables: Tabelle je Art mit den Feldern der Zuständigkeit.
var assignTables = map[string]string{RefTicket: "tickets", RefFault: "faults"}

// fillAssignTx füllt die leeren Felder des Vorgangs (kind ticket/fault) mit a
// und schreibt bei einer Änderung den Verlaufseintrag. changed: mindestens ein
// Feld wurde gefüllt. pdh.sync_origin (und bei Stille pdh.sync_silent) setzt
// der Aufrufer in tx.
func fillAssignTx(ctx context.Context, tx pgx.Tx, kind, id string, a assignment, user string) (bool, error) {
	table, ok := assignTables[kind]
	if !ok || a.empty() {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE `+table+` SET
			assigned_group_id = COALESCE(assigned_group_id, NULLIF($2, '')::uuid),
			assigned_to = COALESCE(assigned_to, NULLIF($3, '')::uuid),
			responsible_to = COALESCE(responsible_to, NULLIF($4, '')::uuid),
			updated_at = now()
		WHERE id = $1::uuid
		  AND ((assigned_group_id IS NULL AND $2 <> '') OR (assigned_to IS NULL AND $3 <> '')
		    OR (responsible_to IS NULL AND $4 <> ''))`, id, a.Group, a.User, a.Responsible)
	if err != nil {
		return false, fmt.Errorf("abgleich: zuständigkeit setzen: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, noteSQL, kind, id, actionAssign, "category", "", "", a.message(), nilIfEmpty(user)); err != nil {
		return false, fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return true, nil
}

// retroAssign (rückwirkend anwenden): füllt die leeren Felder eines bestehenden
// Tickets bzw. einer Störmeldung wie beim Anlegen – Kategorie der Zeile, sonst
// die am Vorgang; mit tx die Transaktion des Umwandelns, sonst eine eigene, die
// in der Vorschau zurückgerollt wird. Vorschau und Ausführung zählen so mit
// demselben Code.
func (r *inboundRun) retroAssign(ctx context.Context, tx pgx.Tx, kind, id string, c candidate) (bool, error) {
	if _, ok := assignTables[kind]; !ok || len(c.errs) > 0 {
		return false, nil
	}
	if none, err := r.assignNone(ctx); err != nil || none {
		return false, err
	}
	own := tx == nil
	if own {
		var err error
		if tx, err = r.in.Store.db.Begin(ctx); err != nil {
			return false, err
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`); err != nil {
			return false, err
		}
	}
	cat := strings.TrimSpace(c.mapped["category_id"])
	if cat == "" {
		if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT category_id::text FROM record_categories
			WHERE module = $1 AND record_id = $2::uuid ORDER BY category_id LIMIT 1), '')`, kind, id).Scan(&cat); err != nil {
			return false, fmt.Errorf("abgleich: kategorie lesen: %w", err)
		}
	}
	var lg, lu, lr string
	if cat == c.assign.ID {
		lg, lu, lr = deref(c.assign.GroupID), deref(c.assign.UserID), deref(c.assign.ResponsibleID)
	}
	a, err := resolveAssign(ctx, tx, cat, lg, lu, lr)
	if err != nil {
		return false, err
	}
	changed, err := fillAssignTx(ctx, tx, kind, id, a, r.in.SystemUser)
	if err != nil || !changed {
		return changed, err
	}
	if own && !r.opt.Dry {
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
	}
	return true, nil
}

// assignNone: gibt es in diesem Lauf gar keine Zuständigkeit (keine Kategorie
// und kein Eintrag der Liste „Kategorie“ mit Angaben)? Dann spart das
// rückwirkende Anwenden die Abfragen je Zeile.
func (r *inboundRun) assignNone(ctx context.Context) (bool, error) {
	rs := r.retro
	if rs != nil && rs.assignNone != nil {
		return *rs.assignNone, nil
	}
	none := true
	for _, t := range r.mapTargets[KindCategory] {
		if t.HasAssign() {
			none = false
			break
		}
	}
	if none {
		var some bool
		if err := r.in.Store.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM categories
			WHERE assign_group_id IS NOT NULL OR assign_user_id IS NOT NULL OR responsible_user_id IS NOT NULL)`).Scan(&some); err != nil {
			return false, fmt.Errorf("abgleich: zuständigkeit lesen: %w", err)
		}
		none = !some
	}
	if rs != nil {
		rs.assignNone = &none
	}
	return none, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// Package assignees ist die einzige Schreibstelle für die Zuständigen eines Vorgangs
// (Tabelle record_assignees, Entwurf docs/superpowers/specs/2026-12-16-zustaendige-design.md).
//
// Mehrere Personen, die erste ist der Hauptzuständige (position 1). Die Spalte assigned_to
// des Vorgangs ist immer der Hauptzuständige; zwei Auslöser der Migration 349 halten Spalte
// und Tabelle gleich, auch wenn ein älterer Weg nur die Spalte schreibt. Wer mehrere
// Zuständige setzt, geht ausschließlich über Set. Paket 1: Aufgaben, Tickets, Störungen;
// Paket 2 (Migration 544): Wartungsaufträge und -pläne, Rüstzeiten, Projekte, IT-Geräte;
// Paket 3 (Migration 547): geplante Wartungstermine; betriebliche Pflichten des Rechtskatasters (Migration 562).
package assignees

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// Max: so viele Zuständige hat ein Vorgang höchstens (Hinweise und Anzeige bleiben lesbar).
const Max = 10

// Vorgangsarten dieses Pakets (ref_type wie bei den Verweisen im Programm).
const (
	Ticket = "ticket"
	Fault  = "fault"
	Task   = "task"

	Maintenance = "maintenance_task"  // im Board und in Listen auch kurz „maintenance“ (Ref)
	MaintPlan   = "maintenance_plan"  // Vorgabe für die Aufträge des Plans
	Visit       = "maintenance_visit" // geplanter Termin aus dem Jahresplan, noch kein Auftrag
	Setup       = "setup"
	Project     = "project" // Mitglied des Projekts ist nicht Zuständiger
	ITAsset     = "it_asset"
	LegalDuty   = "legal_duty" // betriebliche Pflicht im Rechtskataster (legal_duties, scope company)
)

var (
	ErrUnknownRef  = errors.New("unbekannte Vorgangsart")
	ErrNotFound    = errors.New("Vorgang nicht gefunden")
	ErrTooMany     = fmt.Errorf("Höchstens %d Zuständige je Vorgang.", Max)
	ErrUnknownUser = errors.New("Eine gewählte Person gibt es nicht oder sie ist nicht aktiv.")
)

var tables = map[string]string{
	Ticket: "tickets", Fault: "faults", Task: "tasks",
	Maintenance: "maintenance_tasks", MaintPlan: "maintenance_plans", Visit: "maintenance_visits", Setup: "setup_times",
	Project: "projects", ITAsset: "it_assets", LegalDuty: "legal_duties",
}

// preset: Vorgabe für künftige Aufträge, selbst kein Vorgang – kein eigener Verlauf (den führt der
// Wartungsplan) und keine Hinweise (die kommen vom Auftrag).
func preset(refType string) bool { return refType == MaintPlan || refType == Visit }

// Ref: die Art, unter der die Liste gespeichert ist (Board und Listen nennen den
// Wartungsauftrag kurz „maintenance“). Wer refType in SQL einsetzt, nimmt immer Ref.
func Ref(refType string) string {
	if refType == "maintenance" {
		return Maintenance
	}
	return refType
}

// Supported: gehört die Art zu diesem Paket?
func Supported(refType string) bool { _, ok := tables[Ref(refType)]; return ok }

// Person: ein Zuständiger mit Namen.
type Person struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// IDs: Zuständige in einer Eingabe der Schnittstelle; nimmt Kennungen und die beim Lesen
// gelieferte Form {"id": …} an (wer einen Datensatz liest und zurückschickt, scheitert nicht).
// nil = nicht geschickt.
type IDs []string

func (l *IDs) UnmarshalJSON(b []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if raw == nil {
		*l = nil
		return nil
	}
	out := make(IDs, 0, len(raw))
	for _, r := range raw {
		var s string
		if json.Unmarshal(r, &s) != nil {
			var p Person
			if err := json.Unmarshal(r, &p); err != nil {
				return err
			}
			s = p.ID
		}
		out = append(out, s)
	}
	*l = out
	return nil
}

// Main: Hauptperson einer Eingabe – die erste der Liste, ohne Liste die Einzelangabe.
func Main(list IDs, single *string) *string {
	if list == nil {
		return single
	}
	if ids := Normalize(list); len(ids) > 0 {
		return &ids[0]
	}
	return nil
}

// Reconcile führt Liste und Einzelangabe einer Eingabe zusammen (stored = gespeicherte Liste, leer bei
// einem neuen Vorgang). Weicht die Einzelangabe von der gespeicherten Hauptperson ab, ist sie die neue
// Hauptperson und ersetzt die bisherige an der Spitze der Liste, die übrigen der Liste bleiben: So
// verliert ein Programm, das einen Datensatz liest, nur assigned_to ändert und alles zurückschickt,
// weder seine Änderung noch die weiteren Personen. Sonst gilt die Liste. nil = keine Liste geschickt.
func Reconcile(stored []string, list IDs, single *string) IDs {
	if list == nil {
		return nil
	}
	first := func(l []string) string {
		if len(l) == 0 {
			return ""
		}
		return l[0]
	}
	ids, was := Normalize(list), first(Normalize(stored))
	if single == nil {
		return ids
	}
	main := strings.ToLower(strings.TrimSpace(*single))
	if main == was || main == first(ids) {
		return ids
	}
	out := make([]string, 0, len(ids)+1)
	if main != "" {
		out = append(out, main)
	}
	for i, id := range ids {
		if id != main && !(i == 0 && id == was) {
			out = append(out, id)
		}
	}
	return out
}

// SetInput: Set mit Liste und Einzelangabe einer Eingabe (Reconcile), verglichen mit dem Stand unter
// der Zeilensperre.
func SetInput(ctx context.Context, tx pgx.Tx, refType, id string, list IDs, single *string, actor string) (Change, error) {
	stored, err := lockedList(ctx, tx, refType, id)
	if err != nil {
		return Change{}, err
	}
	return Set(ctx, tx, refType, id, Reconcile(stored, list, single), actor)
}

// Change: was Set geändert hat (für Historie und Benachrichtigung).
type Change struct {
	Before, After []string
	Added         []string
	Removed       []string
}

// Changed: hat sich die Liste oder ihre Reihenfolge geändert?
func (c Change) Changed() bool { return strings.Join(c.Before, ",") != strings.Join(c.After, ",") }

// Normalize: Leerwerte und Doppelte entfernen, Reihenfolge behalten.
func Normalize(ids []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// IsInput: Fehler der Eingabe (HTTP 400), Text für Anwender.
func IsInput(err error) bool { return errors.Is(err, ErrTooMany) || errors.Is(err, ErrUnknownUser) }

// Q: pgx.Tx oder Pool.
type Q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// List: die Zuständigen in Reihenfolge (Hauptzuständiger zuerst).
func List(ctx context.Context, q Q, refType, id string) ([]string, error) {
	if !Supported(refType) {
		return nil, ErrUnknownRef
	}
	refType = Ref(refType)
	rows, err := q.Query(ctx, `SELECT user_id::text FROM record_assignees
		WHERE ref_type = $1 AND ref_id = $2::uuid ORDER BY position, created_at, user_id`, refType, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Load: die Zuständigen mehrerer Vorgänge mit Namen auf einmal (Listen und Kacheln).
func Load(ctx context.Context, q Q, refType string, ids []string) (map[string][]Person, error) {
	out := map[string][]Person{}
	if !Supported(refType) {
		return out, ErrUnknownRef
	}
	if len(ids) == 0 {
		return out, nil
	}
	refType = Ref(refType)
	rows, err := q.Query(ctx, `SELECT ra.ref_id::text, u.id::text, trim(u.first_name || ' ' || u.last_name)
		FROM record_assignees ra JOIN users u ON u.id = ra.user_id
		WHERE ra.ref_type = $1 AND ra.ref_id = ANY($2::uuid[])
		ORDER BY ra.ref_id, ra.position, ra.created_at, ra.user_id`, refType, ids)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var rid string
		var p Person
		if err := rows.Scan(&rid, &p.ID, &p.Name); err != nil {
			return out, err
		}
		out[rid] = append(out[rid], p)
	}
	return out, rows.Err()
}

// Active: die Zuständigen, die noch angemeldet werden können – Empfänger von Hinweisen, in Reihenfolge.
func Active(ctx context.Context, q Q, refType, id string) ([]string, error) {
	if !Supported(refType) {
		return nil, ErrUnknownRef
	}
	rows, err := q.Query(ctx, `SELECT u.id::text FROM record_assignees ra JOIN users u ON u.id = ra.user_id
		WHERE ra.ref_type = $1 AND ra.ref_id = $2::uuid AND u.active AND NOT u.is_bot ORDER BY ra.position, ra.created_at, ra.user_id`, Ref(refType), id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// GoneNames: SQL-Ausdruck mit den Namen der gesperrten Zuständigen des Vorgangs <alias> („“ = keine).
func GoneNames(refType, alias string) string {
	if !Supported(refType) {
		panic("assignees.GoneNames: unbekannte Art " + refType)
	}
	return `COALESCE((SELECT string_agg(trim(u.first_name || ' ' || u.last_name), ', ' ORDER BY ra.position, ra.created_at, ra.user_id)
		FROM record_assignees ra JOIN users u ON u.id = ra.user_id
		WHERE ra.ref_type = '` + Ref(refType) + `' AND ra.ref_id = ` + alias + `.id AND NOT u.active), '')`
}

// JSON: SQL-Ausdruck mit den Zuständigen des Vorgangs <alias> als Liste [{"id","name"}] in Reihenfolge –
// für Abfragen, die Zeile und Liste in einem Stand lesen (Ziel: []Person).
func JSON(refType, alias string) string {
	if !Supported(refType) {
		panic("assignees.JSON: unbekannte Art " + refType)
	}
	return `COALESCE((SELECT json_agg(json_build_object('id', ju.id, 'name', trim(ju.first_name || ' ' || ju.last_name)) ORDER BY jr.position, jr.created_at, jr.user_id)
		FROM record_assignees jr JOIN users ju ON ju.id = jr.user_id WHERE jr.ref_type = '` + Ref(refType) + `' AND jr.ref_id = ` + alias + `.id), '[]'::json)`
}

// Set ersetzt die Zuständigen des Vorgangs (Reihenfolge = Rang, die erste Person ist der
// Hauptzuständige). Läuft in der Transaktion des Aufrufers: sperrt die Zeile des Vorgangs,
// prüft neu hinzukommende Personen (aktiv; wer schon zuständig war, bleibt auch als
// inzwischen Inaktiver), schreibt und liefert den Unterschied. Rechte prüft der Aufrufer.
func Set(ctx context.Context, tx pgx.Tx, refType, id string, ids []string, actor string) (Change, error) {
	return set(ctx, tx, refType, id, ids, actor, false)
}

// Follow setzt die Liste des Ziels auf die der Quelle (geänderter Wartungsplan → offener
// Auftrag). Inzwischen Inaktive kommen nicht neu dazu, die Hauptperson der Quelle gilt immer.
func Follow(ctx context.Context, tx pgx.Tx, fromType, fromID, toType, toID, actor string) (Change, error) {
	rows, err := tx.Query(ctx, `SELECT ra.user_id::text FROM record_assignees ra JOIN users u ON u.id = ra.user_id
		WHERE ra.ref_type = $1 AND ra.ref_id = $2::uuid
		  AND (u.active OR ra.position = (SELECT min(position) FROM record_assignees WHERE ref_type = $1 AND ref_id = $2::uuid)
		       OR EXISTS (SELECT 1 FROM record_assignees x WHERE x.ref_type = $3 AND x.ref_id = $4::uuid AND x.user_id = ra.user_id))
		ORDER BY ra.position, ra.created_at, ra.user_id`, Ref(fromType), fromID, Ref(toType), toID)
	if err != nil {
		return Change{}, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return Change{}, err
	}
	return set(ctx, tx, toType, toID, ids, actor, true)
}

// set: trusted = Liste kommt aus dem Bestand, neue Personen und Anzahl sind schon geprüft.
func set(ctx context.Context, tx pgx.Tx, refType, id string, ids []string, actor string, trusted bool) (Change, error) {
	var ch Change
	refType = Ref(refType)
	table, ok := tables[refType]
	if !ok {
		return ch, ErrUnknownRef
	}
	ids = Normalize(ids)
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM `+table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ch, ErrNotFound
		}
		return ch, err
	}
	before, err := List(ctx, tx, refType, id)
	if err != nil {
		return ch, err
	}
	ch.Before = append([]string{}, before...)
	was := map[string]bool{}
	for _, b := range before {
		was[b] = true
	}
	var fresh []string
	for _, n := range ids {
		if !was[n] {
			fresh = append(fresh, n)
		}
	}
	// Höchstzahl nur, wenn jemand neu dazukommt: eine längere Liste aus dem Bestand darf
	// umsortiert, gekürzt und unverändert gespeichert werden.
	if !trusted && len(ids) > Max && len(fresh) > 0 {
		return ch, ErrTooMany
	}
	if !trusted && len(fresh) > 0 {
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE id = ANY($1::uuid[]) AND active`, fresh).Scan(&active); err != nil {
			return ch, err
		}
		if active != len(fresh) {
			return ch, ErrUnknownUser
		}
	}
	pos := make([]int32, len(ids))
	for i := range ids {
		pos[i] = int32(i + 1)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM record_assignees WHERE ref_type = $1 AND ref_id = $2::uuid AND NOT (user_id = ANY($3::uuid[]))`,
		refType, id, ids); err != nil {
		return ch, err
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position, created_by)
			SELECT $1, $2::uuid, v.uid, v.pos, NULLIF($5, '')::uuid FROM unnest($3::uuid[], $4::int[]) AS v(uid, pos)
			ON CONFLICT (ref_type, ref_id, user_id) DO UPDATE SET position = EXCLUDED.position`,
			refType, id, ids, pos, actor); err != nil {
			return ch, err
		}
	}
	after, err := List(ctx, tx, refType, id)
	if err != nil {
		return ch, err
	}
	ch.After = append([]string{}, after...)
	now := map[string]bool{}
	for _, a := range after {
		now[a] = true
		if !was[a] {
			ch.Added = append(ch.Added, a)
		}
	}
	for _, b := range before {
		if !now[b] {
			ch.Removed = append(ch.Removed, b)
		}
	}
	if ch.Changed() && !preset(refType) {
		if err := writeHistory(ctx, tx, refType, id, ch, actor); err != nil {
			return ch, err
		}
	}
	return ch, nil
}

// Add nimmt Personen zusätzlich auf: die bisherige Liste und der Hauptzuständige bleiben,
// neue kommen in der angegebenen Reihenfolge ans Ende.
func Add(ctx context.Context, tx pgx.Tx, refType, id string, users []string, actor string) (Change, error) {
	before, err := lockedList(ctx, tx, refType, id)
	if err != nil {
		return Change{}, err
	}
	return Set(ctx, tx, refType, id, append(before, users...), actor)
}

// Remove nimmt eine Person heraus; war sie hauptzuständig, rückt die nächste nach.
func Remove(ctx context.Context, tx pgx.Tx, refType, id, user, actor string) (Change, error) {
	before, err := lockedList(ctx, tx, refType, id)
	if err != nil {
		return Change{}, err
	}
	user = strings.ToLower(strings.TrimSpace(user))
	rest := make([]string, 0, len(before))
	for _, b := range before {
		if b != user {
			rest = append(rest, b)
		}
	}
	if len(rest) == len(before) {
		return Change{Before: before, After: before}, nil
	}
	return Set(ctx, tx, refType, id, rest, actor)
}

// SetMain ersetzt nur die Hauptperson („Besetzen“ im Planer, Zuweisen an eine Person): die bisherige
// macht user Platz, die weiteren Zuständigen bleiben in ihrer Reihenfolge. War user schon weiterer
// Zuständiger, rückt die Person an die Spitze. user "" entfernt ausdrücklich alle.
func SetMain(ctx context.Context, tx pgx.Tx, refType, id, user, actor string) (Change, error) {
	before, err := lockedList(ctx, tx, refType, id)
	if err != nil {
		return Change{}, err
	}
	user = strings.ToLower(strings.TrimSpace(user))
	if user == "" {
		return Set(ctx, tx, refType, id, nil, actor)
	}
	if len(before) > 0 && before[0] == user {
		return Change{Before: before, After: before}, nil
	}
	next := []string{user}
	if len(before) > 0 {
		next = append(next, before[1:]...)
	}
	return Set(ctx, tx, refType, id, next, actor)
}

// VisitsFollowPlan: die geplanten, nicht von Hand besetzten Termine des Plans bekommen dessen Liste
// (Regel wie Follow, in einem Schritt für alle Termine).
func VisitsFollowPlan(ctx context.Context, tx pgx.Tx, planID string) error {
	const visits = `v.plan_id = $1::uuid AND v.state = 'planned' AND NOT v.staff_manual`
	if _, err := tx.Exec(ctx, `DELETE FROM record_assignees ra USING maintenance_visits v
		WHERE ra.ref_type = '`+Visit+`' AND ra.ref_id = v.id AND `+visits+`
		  AND NOT EXISTS (SELECT 1 FROM record_assignees p WHERE p.ref_type = '`+MaintPlan+`' AND p.ref_id = v.plan_id AND p.user_id = ra.user_id)`, planID); err != nil {
		return fmt.Errorf("zuständige der termine: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position, created_by)
		SELECT '`+Visit+`', v.id, p.user_id, p.rang, p.created_by
		  FROM maintenance_visits v,
		       (SELECT ra.user_id, ra.created_by, u.active, row_number() OVER (ORDER BY ra.position, ra.created_at, ra.user_id) AS rang
		          FROM record_assignees ra JOIN users u ON u.id = ra.user_id
		         WHERE ra.ref_type = '`+MaintPlan+`' AND ra.ref_id = $1::uuid) p
		 WHERE `+visits+` AND (p.active OR p.rang = 1
		       OR EXISTS (SELECT 1 FROM record_assignees x WHERE x.ref_type = '`+Visit+`' AND x.ref_id = v.id AND x.user_id = p.user_id))
		ON CONFLICT (ref_type, ref_id, user_id) DO UPDATE SET position = EXCLUDED.position
		 WHERE record_assignees.position <> EXCLUDED.position`, planID); err != nil {
		return fmt.Errorf("zuständige der termine: %w", err)
	}
	return nil
}

// Promote macht eine Person zur hauptzuständigen („Annehmen“): alle anderen rücken nach
// hinten. Ist die Liste schon voll und die Person neu, fällt die bisherige Hauptperson und
// was über die Höchstzahl hinausgeht heraus (steht dann in Change.Removed).
func Promote(ctx context.Context, tx pgx.Tx, refType, id, user, actor string) (Change, error) {
	before, err := lockedList(ctx, tx, refType, id)
	if err != nil {
		return Change{}, err
	}
	user = strings.ToLower(strings.TrimSpace(user))
	rest := make([]string, 0, len(before))
	for _, b := range before {
		if b != user {
			rest = append(rest, b)
		}
	}
	if len(rest) == len(before) && len(before) >= Max {
		rest = rest[1:Max]
	}
	return Set(ctx, tx, refType, id, append([]string{user}, rest...), actor)
}

// lockedList sperrt die Zeile des Vorgangs und liest die Liste darunter.
func lockedList(ctx context.Context, tx pgx.Tx, refType, id string) ([]string, error) {
	table, ok := tables[Ref(refType)]
	if !ok {
		return nil, ErrUnknownRef
	}
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM `+table+` WHERE id = $1::uuid FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return List(ctx, tx, refType, id)
}

// Pool: Datenbank, die eine Transaktion beginnen kann.
type Pool interface {
	Q
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Check prüft eine Eingabe vor dem Anlegen eines Vorgangs (Anzahl, aktive Personen) und
// liefert die bereinigte Liste.
func Check(ctx context.Context, q Q, ids []string) ([]string, error) {
	ids = Normalize(ids)
	if len(ids) > Max {
		return nil, ErrTooMany
	}
	if len(ids) == 0 {
		return ids, nil
	}
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM users WHERE id::text = ANY($1::text[]) AND active`, ids).Scan(&n); err != nil {
		return nil, err
	}
	if n != len(ids) {
		return nil, ErrUnknownUser
	}
	return ids, nil
}

// Save: Set in eigener Transaktion.
func Save(ctx context.Context, db Pool, refType, id string, ids []string, actor string) (Change, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return Change{}, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	ch, err := Set(ctx, tx, refType, id, ids, actor)
	if err != nil {
		return ch, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ch, err
	}
	Notify(ctx, refType, id, ch, actor)
	return ch, nil
}

// removedHook: Hinweis „nicht mehr zuständig“; die Oberfläche meldet ihn an (SetRemovedHook).
var removedHook atomic.Pointer[RemovedFunc]

// RemovedFunc bekommt die Personen, die nach dem Speichern nicht mehr zuständig sind.
type RemovedFunc func(ctx context.Context, refType, id string, removed []string, actor string)

// SetRemovedHook meldet den Hinweis für entfernte Personen an.
func SetRemovedHook(fn RemovedFunc) { removedHook.Store(&fn) }

// Notify: nach dem Commit aufrufen, wenn mit Set in eigener Transaktion gespeichert wurde.
func Notify(ctx context.Context, refType, id string, ch Change, actor string) {
	refType = Ref(refType)
	if preset(refType) {
		return
	}
	if fn := addedHook.Load(); fn != nil {
		if added := others(ch.Added, actor); len(added) > 0 {
			(*fn)(ctx, refType, id, added, actor)
		}
	}
	fn := removedHook.Load()
	if fn == nil {
		return
	}
	if removed := others(ch.Removed, actor); len(removed) > 0 {
		(*fn)(ctx, refType, id, removed, actor)
	}
}

// others: ohne die Person, die selbst geändert hat.
func others(ids []string, actor string) []string {
	out := make([]string, 0, len(ids))
	for _, u := range ids {
		if u != actor {
			out = append(out, u)
		}
	}
	return out
}

// addedHook: Hinweis „jetzt zuständig“ für Arten ohne Änderungshinweis (Rüstzeit, IT-Gerät).
var addedHook atomic.Pointer[RemovedFunc]

// SetAddedHook meldet den Hinweis für neu Zuständige an; er kommt für jede Art außer dem Plan.
func SetAddedHook(fn RemovedFunc) { addedHook.Store(&fn) }

// writeHistory: ein Eintrag je Änderung mit Namen („Zuständige: + Anna, − Bernd“).
func writeHistory(ctx context.Context, tx pgx.Tx, refType, id string, ch Change, actor string) error {
	_, err := tx.Exec(ctx, `
		WITH n AS (SELECT u.id::text AS id, trim(u.first_name || ' ' || u.last_name) AS name FROM users u
		            WHERE u.id::text = ANY($3::text[] || $4::text[]))
		INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		SELECT $1, $2::uuid, 'people', 'assignees',
		       COALESCE((SELECT string_agg(n.name, ', ' ORDER BY x.o) FROM unnest($3::text[]) WITH ORDINALITY x(id, o) JOIN n ON n.id = x.id), ''),
		       COALESCE((SELECT string_agg(n.name, ', ' ORDER BY x.o) FROM unnest($4::text[]) WITH ORDINALITY x(id, o) JOIN n ON n.id = x.id), ''),
		       'Zuständige geändert', NULLIF($5, '')::uuid`,
		refType, id, ch.Before, ch.After, actor)
	return err
}

// Copy: Zuständige beim Umwandeln eines Vorgangs mitnehmen (den Hauptzuständigen hat schon
// die Spalte assigned_to des neuen Datensatzes angelegt).
func Copy(ctx context.Context, tx pgx.Tx, fromType, fromID, toType, toID string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position, created_by, created_at)
		SELECT $3, $4::uuid, user_id, position, created_by, created_at FROM record_assignees WHERE ref_type = $1 AND ref_id = $2::uuid
		ON CONFLICT (ref_type, ref_id, user_id) DO UPDATE SET position = EXCLUDED.position`, Ref(fromType), fromID, Ref(toType), toID); err != nil {
		return fmt.Errorf("zuständige übernehmen: %w", err)
	}
	return nil
}

// CopyOthers: die weiteren Zuständigen (ohne die Hauptperson der Quelle, nur aktive) hinter
// die des Ziels setzen – neuer Wartungsauftrag aus dem Plan, neuer Plan aus einem Plan. Die
// Hauptperson des Ziels steht schon in dessen Spalte und bleibt; höchstens Max Personen.
func CopyOthers(ctx context.Context, tx pgx.Tx, fromType, fromID, toType, toID string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position, created_by)
		SELECT $3, $4::uuid, s.user_id, d.top + s.n, s.created_by
		  FROM (SELECT ra.user_id, ra.created_by, row_number() OVER (ORDER BY ra.position, ra.created_at, ra.user_id) AS n
		          FROM (SELECT *, row_number() OVER (ORDER BY position, created_at, user_id) AS rang
		                  FROM record_assignees WHERE ref_type = $1 AND ref_id = $2::uuid) ra
		          JOIN users u ON u.id = ra.user_id AND u.active
		         WHERE ra.rang > 1
		           AND NOT EXISTS (SELECT 1 FROM record_assignees x WHERE x.ref_type = $3 AND x.ref_id = $4::uuid AND x.user_id = ra.user_id)) s,
		       (SELECT COALESCE(max(position), 0) AS top, count(*) AS have FROM record_assignees WHERE ref_type = $3 AND ref_id = $4::uuid) d
		 WHERE d.have + s.n <= $5
		ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING`, Ref(fromType), fromID, Ref(toType), toID, Max); err != nil {
		return fmt.Errorf("weitere zuständige übernehmen: %w", err)
	}
	return nil
}

// RestoreLegacy: Wiederherstellen einer Sicherung von vor Migration 349. record_assignees gibt
// es darin nicht: die heutige Liste wird geleert (die Migration übernimmt danach assigned_to
// wieder) und die Zuständigen der Aufgaben kommen aus der alten Tabelle task_assignees
// (CSV mit Kopfzeile; taskCSV = nil, wenn die Sicherung keine hat).
func RestoreLegacy(ctx context.Context, tx pgx.Tx, columns []string, taskCSV io.Reader) error {
	if _, err := tx.Exec(ctx, `TRUNCATE record_assignees`); err != nil {
		return err
	}
	if taskCSV == nil || len(columns) == 0 {
		return nil
	}
	cols := make([]string, 0, len(columns))
	for _, c := range columns {
		cols = append(cols, pgx.Identifier{c}.Sanitize())
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE pdh_old_task_assignees (task_id uuid, user_id uuid, created_at timestamptz DEFAULT now()) ON COMMIT DROP`); err != nil {
		return err
	}
	if _, err := tx.Conn().PgConn().CopyFrom(ctx, taskCSV,
		`COPY pdh_old_task_assignees (`+strings.Join(cols, ", ")+`) FROM STDIN WITH (FORMAT csv, HEADER true)`); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position, created_at)
		SELECT 'task', task_id, user_id, row_number() OVER (PARTITION BY task_id ORDER BY created_at, user_id), created_at
		  FROM pdh_old_task_assignees
		ON CONFLICT (ref_type, ref_id, user_id) DO NOTHING`)
	return err
}

// Cond: SQL-Bedingung „Person <param> ist Zuständige(r) des Vorgangs <alias>“ (param z. B. „$1::uuid“).
// Eine Stelle für alle Beteiligungs- und „Meine“-Abfragen; refType muss zu diesem Paket gehören.
func Cond(refType, alias, param string) string {
	if !Supported(refType) {
		panic("assignees.Cond: unbekannte Art " + refType)
	}
	return `EXISTS (SELECT 1 FROM record_assignees ra WHERE ra.ref_type = '` + Ref(refType) + `' AND ra.ref_id = ` + alias + `.id AND ra.user_id = ` + param + `)`
}

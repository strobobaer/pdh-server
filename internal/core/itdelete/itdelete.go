// Package itdelete löst die Vorgänge eines IT-Assets auf, bevor das Gerät endgültig gelöscht wird (Entwurf
// 2026-12-29-it-assets-loeschen-design.md). Es ist der einzige Weg, auf dem ein Vorgang mit gebuchter Zeit verschwindet: Die Zeit
// bleibt, mit Vermerk (timecheck.MarkGone). Je Vorgang eine Transaktion – das Löschen sperrt die Buchungstabellen ganz, eine
// große Transaktion hielte jede Buchung im Betrieb an.
//
// Rechte, Kennwort, Protokoll und das Gerät selbst gehören dem Aufrufer (internal/web/it_deletion*.go).
package itdelete

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/recmove"
	"pdh/internal/core/timecheck"
	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/extsync"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tasks"
	"pdh/pkg/database"
)

// Ergebnis je Vorgang (auch im Protokoll gespeichert).
const (
	Delete  = "geloescht"  // gelöscht, Zeiten bleiben mit Vermerk
	Archive = "archiviert" // Lagerbuchung oder Nachweis: abgeschlossen, archiviert, vom Gerät gelöst
	Keep    = "behalten"   // gehört auch woanders hin: nur vom Gerät gelöst
	Blocked = "gesperrt"   // Arbeit läuft: das Gerät bleibt ganz stehen
)

// Gründe (Schlüssel; Text über ReasonText).
const (
	WhyRunning  = "laufend"
	WhyPlant    = "anlage"
	WhyDowntime = "stillstand"
	WhyProject  = "projekt"
	WhyPlan     = "plan"
	WhyModule   = "modul"
	WhyStock    = "lager"
	WhyForm     = "formular"
	WhyProtocol = "protokoll"
)

var reasonText = map[string]string{
	WhyRunning:  "Arbeit läuft oder ist als vergessen offen – erst beenden oder nachtragen",
	WhyPlant:    "gehört zu einer anderen Anlage",
	WhyDowntime: "zählt als Stillstand oder Rüstzeit der Anlage",
	WhyProject:  "gehört zu einem Projekt",
	WhyPlan:     "stammt aus einem Wartungsplan oder einer Prüfpflicht",
	WhyModule:   "wird an anderer Stelle gebraucht (z. B. Prüfmittel, Labor, Werkzeug, App-Anfrage)",
	WhyStock:    "hat Lagerbuchungen",
	WhyForm:     "hat ein abgegebenes Formular",
	WhyProtocol: "steht in einem Protokoll",
}

// ReasonText: Grund für die Anzeige ("" = keiner).
func ReasonText(why string) string { return reasonText[why] }

// Reasons: alle Gründe (für die Übersetzungsprüfung).
func Reasons() map[string]string { return reasonText }

// Asset: das Gerät, soweit das Einordnen es braucht.
type Asset struct{ ID, Name, InfraID string }

// Record: ein Vorgang am Gerät und was mit ihm geschieht.
type Record struct {
	Kind          string // ticket, fault, task, maintenance_task (Art wie in recordScopeIn)
	ID            string
	Number, Title string
	Outcome, Why  string
	Times         int // Zeitbuchungen
	Minutes       int
	Files         int
	Linked        bool // mit einem Fremdsystem verknüpft
}

// kind: eine Vorgangsart. ref = Art in time_entries und work_sessions.
type kind struct {
	name, table, ref, stockCol, pending, pendingCol string
	art                                             vorgnr.Art
	open                                            string // Bedingung „noch nicht abgeschlossen“ am Status
	closed                                          string // Status nach dem Abschließen
	doneCol                                         string // Zeitpunkt des Abschlusses ("" = verworfen, keiner)
}

var kinds = []kind{
	{"ticket", "tickets", "ticket", "ticket_id", "ticket_pending_parts", "ticket_id", vorgnr.Ticket, "NOT IN ('resolved','closed')", "closed", "resolved_at"},
	{"fault", "faults", "fault", "fault_id", "fault_pending_parts", "fault_id", vorgnr.Stoerung, "NOT IN ('resolved','closed')", "closed", "resolved_at"},
	{"task", "tasks", "task", "task_id", "task_pending_parts", "task_id", vorgnr.Aufgabe, "NOT IN ('resolved','closed')", "closed", "resolved_at"},
	{"maintenance_task", "maintenance_tasks", "maintenance", "maintenance_task_id", "maintenance_task_pending_parts", "task_id", vorgnr.Wartung, "NOT IN ('done','skipped')", "skipped", ""},
}

// Tables: Tabellen der Vorgangsarten, die an einem Gerät hängen können (für Wächtertests).
func Tables() []string {
	out := make([]string, len(kinds))
	for i, k := range kinds {
		out[i] = k.table
	}
	return out
}

func kindOf(name string) (kind, bool) {
	for _, k := range kinds {
		if k.name == name {
			return k, true
		}
	}
	return kind{}, false
}

// ownRefs: Bezüge auf einen Vorgang, die ihn hier nicht festhalten: Zeit und Arbeit bleiben mit Vermerk, der Alarmstand des
// Netz-Wächters gehört zum Gerät. Protokolleinträge sind ein Nachweis (WhyProtocol), kein fremdes Modul.
var ownRefs = map[string]bool{
	"time_entries.ref_id": true, "work_sessions.ref_id": true, "it_net_alarm_state.ticket_id": true, "protocol_entries.ref_id": true,
}

// keepRows: bleibt stehen, damit der nächste Kalenderlauf den Termin in Microsoft entfernt.
var keepRows = map[string]bool{"microsoft_calendar_links": true}

func exists(table, cond string) string {
	return "EXISTS (SELECT 1 FROM " + table + " z WHERE " + cond + ")"
}

// elsewhere: Fälle (Grund, Bedingung auf r), in denen der Vorgang auch woanders hingehört. $2 = Anlage des Geräts.
func (k kind) elsewhere() [][2]string {
	out := [][2]string{{WhyPlant, "r.infrastructure_id IS NOT NULL AND r.infrastructure_id IS DISTINCT FROM NULLIF($2::text, '')::uuid"}}
	switch k.name {
	case "ticket":
		out = append(out, [2]string{WhyDowntime, "r.plant_stopped"})
	case "fault":
		out = append(out, [2]string{WhyDowntime, "(r.plant_stopped OR " + exists("downtimes", "z.fault_id = r.id") + " OR " + exists("setup_times", "z.fault_id = r.id") + ")"},
			[2]string{WhyModule, exists("tooling_uses", "z.fault_id = r.id")})
	case "task":
		out = append(out, [2]string{WhyProject, "(r.project_id IS NOT NULL OR " + exists("project_milestone_tasks", "z.task_id = r.id") + ")"},
			[2]string{WhyModule, "(" + exists("gauges", "z.calib_task_id = r.id") + " OR " + exists("gauge_calibrations", "z.task_id = r.id") + " OR " + exists("tooling_uses", "z.change_task_id = r.id") + ")"})
	case "maintenance_task":
		out = append(out, [2]string{WhyProject, exists("projects", "z.overhaul_task_id = r.id")},
			[2]string{WhyPlan, "(r.plan_id IS NOT NULL OR r.obligation_id IS NOT NULL OR " + exists("maintenance_visits", "z.task_id = r.id") + " OR " + exists("infra_obligation_log", "z.task_id = r.id") + ")"})
	}
	if k.name == "ticket" || k.name == "fault" {
		var or []string
		for _, ref := range recmove.BlockRefs() {
			table, col, _ := strings.Cut(ref, ".")
			if !ownRefs[ref] && recmove.BlocksKind(k.name, col) {
				or = append(or, exists(table, "z."+col+" = r.id"))
			}
		}
		if k.name == "ticket" {
			or = append(or, exists("asset_reading_tickets", "z.ticket_id = r.id"))
		}
		if len(or) > 0 {
			out = append(out, [2]string{WhyModule, "(" + strings.Join(or, " OR ") + ")"})
		}
	}
	return out
}

// proof: Nachweise, die nicht verschwinden dürfen.
func (k kind) proof() [][2]string {
	out := [][2]string{
		{WhyStock, exists("stock_movements", "z."+k.stockCol+" = r.id")},
		{WhyForm, exists("form_instances", "z.ref_id = r.id AND z.state <> 'draft'")},
	}
	proto := exists("protocol_entries", "z.ref_id = r.id")
	if k.name == "maintenance_task" {
		proto = "(" + proto + " OR " + exists("protocols", "z.task_id = r.id AND z.state <> 'draft'") + ")"
	}
	return append(out, [2]string{WhyProtocol, proto})
}

func (k kind) query() string {
	running := exists("time_entries", "z.ref_type::text = '"+k.ref+"' AND z.ref_id = r.id AND z.ended_at IS NULL") + " OR " +
		exists("work_sessions", "z.ref_type = '"+k.ref+"' AND z.ref_id = r.id AND z.time_entry_id IS NULL")
	cases := func(list [][2]string) string {
		var b strings.Builder
		b.WriteString("CASE")
		for _, c := range list {
			b.WriteString(" WHEN " + c[1] + " THEN '" + c[0] + "'")
		}
		return b.String() + " ELSE '' END"
	}
	files := "(SELECT count(*) FROM attachments z WHERE z.ref_id = r.id)"
	if k.name == "maintenance_task" {
		files = "(SELECT count(*) FROM attachments z WHERE z.ref_id = r.id OR (z.ref_type = '" + maintenance.RefChecklistResultImage +
			"' AND z.ref_id IN (SELECT st.id FROM maintenance_task_steps st WHERE st.task_id = r.id)))"
	}
	return `SELECT r.id::text, ` + vorgnr.SQL(k.art, "r") + `, r.title,
		(` + running + `), ` + cases(k.elsewhere()) + `, ` + cases(k.proof()) + `,
		(SELECT count(*) FROM time_entries z WHERE z.ref_type::text = '` + k.ref + `' AND z.ref_id = r.id),
		(SELECT COALESCE(sum(z.duration_min), 0)::int FROM time_entries z WHERE z.ref_type::text = '` + k.ref + `' AND z.ref_id = r.id AND NOT z.pending),
		` + files + `, ` + exists("sync_links", "z.ref_id = r.id") + `
		FROM ` + k.table + ` r WHERE r.it_asset_id = $1::uuid`
}

// Querier: Pool oder Transaktion.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (k kind) read(ctx context.Context, q Querier, a Asset, only string) ([]Record, error) {
	sql, args := k.query(), []any{a.ID, a.InfraID}
	if only != "" {
		sql, args = sql+" AND r.id = $3::uuid", append(args, only)
	}
	rows, err := q.Query(ctx, sql+" ORDER BY r.created_at, r.id", args...)
	if err != nil {
		return nil, fmt.Errorf("it-asset löschen: %s: %w", k.table, err)
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		r := Record{Kind: k.name}
		var running bool
		var other, proof string
		if err := rows.Scan(&r.ID, &r.Number, &r.Title, &running, &other, &proof, &r.Times, &r.Minutes, &r.Files, &r.Linked); err != nil {
			return nil, err
		}
		switch { // die erste zutreffende Zeile gilt
		case running:
			r.Outcome, r.Why = Blocked, WhyRunning
		case other != "":
			r.Outcome, r.Why = Keep, other
		case proof != "":
			r.Outcome, r.Why = Archive, proof
		default:
			r.Outcome = Delete
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Records: alle Vorgänge am Gerät samt Ergebnis. Liest nur.
func Records(ctx context.Context, q Querier, a Asset) ([]Record, error) {
	var out []Record
	for _, k := range kinds {
		list, err := k.read(ctx, q, a, "")
		if err != nil {
			return nil, err
		}
		out = append(out, list...)
	}
	return out, nil
}

// Stay: Das Gerät bleibt stehen (Text für die Person). Later = vorübergehend, ein späterer Versuch kann gelingen.
type Stay struct {
	Msg   string
	Later bool
}

func (e *Stay) Error() string { return e.Msg }

const (
	msgBusy    = "Gerade wird gebucht – später noch einmal versuchen."
	msgChanged = "Ein Vorgang wurde seit der Übersicht geändert – bitte neu prüfen."
)

// DB: Pool (Begin für die Transaktion je Vorgang).
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Verify prüft unter den Sperren, ob das vorher geprüfte Recht noch zum Stand passt (über tx, nie über eine zweite Verbindung).
type Verify func(ctx context.Context, tx pgx.Tx, r Record) error

// Hook für Tests: unter allen Sperren, kurz vor dem Schreiben.
var beforeWrite func(Record)

// SetBeforeWrite setzt den Hook (nur Tests) und liefert die Rücknahme.
func SetBeforeWrite(f func(Record)) func() {
	old := beforeWrite
	beforeWrite = f
	return func() { beforeWrite = old }
}

const attempts = 3

// Resolve löst einen Vorgang wie in der Übersicht (want) auf: löschen, archivieren oder vom Gerät lösen. Gibt es ihn am Gerät
// nicht mehr, ist done false. *Stay = nichts geändert, das Gerät bleibt. Die Dateien in removed räumt der Aufrufer weg
// (attachments.RemoveFiles).
func Resolve(ctx context.Context, db DB, a Asset, want Record, actorID string, verify Verify) (done bool, removed attachments.Removed, err error) {
	for i := 1; ; i++ {
		done, removed, err = resolveOnce(ctx, db, a, want, actorID, verify)
		if err == nil || i == attempts || !(errors.Is(err, errPeople) || timecheck.DeleteBusy(err) || errors.Is(err, maintenance.ErrDeleteBusy)) {
			break
		}
		select {
		case <-ctx.Done():
			return false, nil, ctx.Err()
		case <-time.After(time.Duration(i) * 200 * time.Millisecond):
		}
	}
	return done, removed, stay(err)
}

// stay macht aus Ablehnungen der Datenbank und der Module einen Grund; andere Fehler bleiben.
func stay(err error) error {
	var s *Stay
	var pg *pgconn.PgError
	switch {
	case err == nil || errors.As(err, &s):
		return err
	case errors.Is(err, errPeople), timecheck.DeleteBusy(err), errors.Is(err, maintenance.ErrDeleteBusy):
		return &Stay{Msg: msgBusy, Later: true}
	case errors.Is(err, tasks.ErrWorkOpen), errors.Is(err, maintenance.ErrWorkOpen):
		return &Stay{Msg: ReasonText(WhyRunning), Later: true}
	case errors.As(err, &pg) && pg.Code == "23503", errors.Is(err, recmove.ErrLinkedDelete), errors.Is(err, recmove.ErrNeverDelete):
		return &Stay{Msg: msgChanged}
	case database.IsRefusal(err): // z. B. laufende Inventur am Lagerort
		return &Stay{Msg: database.UserError(err).Error(), Later: true}
	}
	return err
}

var errPeople = errors.New("inzwischen hat eine weitere Person gebucht")

func resolveOnce(ctx context.Context, db DB, a Asset, want Record, actorID string, verify Verify) (bool, attachments.Removed, error) {
	k, ok := kindOf(want.Kind)
	if !ok {
		return false, nil, fmt.Errorf("it-asset löschen: unbekannte Art %q", want.Kind)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // nach Commit ohne Wirkung
	// Still: Im Fremdsystem wird nichts gelöscht oder geschlossen, niemand bekommt je Vorgang einen Hinweis.
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_origin', '1', true), set_config('pdh.sync_silent', '1', true),
		set_config('pdh.user_id', $1, true), set_config('lock_timeout', '3s', true)`, actorID); err != nil {
		return false, nil, err
	}
	if k.name == "maintenance_task" {
		if err := maintenance.LockRow(ctx, tx, want.ID); err != nil {
			return false, nil, err
		}
	}
	var at bool
	err = tx.QueryRow(ctx, `SELECT it_asset_id IS NOT DISTINCT FROM $2::uuid FROM `+k.table+` WHERE id = $1::uuid FOR UPDATE`, want.ID, a.ID).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !at) {
		return false, nil, nil // gelöscht oder an ein anderes Gerät gehängt: gehört nicht mehr dazu
	}
	if err != nil {
		return false, nil, err
	}
	if err := LockBookings(ctx, tx, `ref_id = $1::uuid`, want.ID); err != nil {
		return false, nil, err
	}
	if verify != nil {
		if err := verify(ctx, tx, want); err != nil {
			return false, nil, err
		}
	}
	now, err := k.read(ctx, tx, a, want.ID)
	if err != nil {
		return false, nil, err
	}
	switch {
	case len(now) != 1:
		return false, nil, nil
	case now[0].Outcome == Blocked:
		return false, nil, &Stay{Msg: ReasonText(WhyRunning), Later: true}
	case now[0].Outcome != want.Outcome:
		return false, nil, &Stay{Msg: msgChanged}
	}
	if beforeWrite != nil {
		beforeWrite(want)
	}
	var removed attachments.Removed
	switch want.Outcome {
	case Delete:
		removed, err = k.remove(ctx, tx, a, now[0], actorID)
	case Archive:
		if err = k.archive(ctx, tx, want.ID, actorID); err == nil {
			err = k.detach(ctx, tx, a, now[0], actorID)
		}
	default:
		err = k.detach(ctx, tx, a, now[0], actorID)
	}
	if err != nil {
		return false, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, nil, err
	}
	return true, removed, nil
}

// LockBookings sperrt die Personen der Buchungen und Arbeiten zu cond ($1 = id), aufsteigend, danach die Buchungstabellen und
// die Anhänge. Hat inzwischen eine weitere Person gebucht, beginnt der Aufrufer von vorn (errPeople): Ihre Sperre dürfte er
// jetzt nicht mehr nehmen, ohne sich mit einer Buchung zu verklemmen.
func LockBookings(ctx context.Context, tx pgx.Tx, cond, id string) error {
	people := func() ([]string, error) {
		rows, err := tx.Query(ctx, `SELECT DISTINCT user_id::text FROM (SELECT user_id FROM time_entries WHERE `+cond+`
			UNION ALL SELECT user_id FROM work_sessions WHERE `+cond+`) p`, id)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, pgx.RowTo[string])
		slices.Sort(list) // Byte-Reihenfolge wie timeLockPeople
		return list, err
	}
	before, err := people()
	if err != nil {
		return err
	}
	for _, p := range before {
		if err := timecheck.Lock(ctx, tx, p); err != nil {
			return err
		}
	}
	if err := timecheck.LockForDelete(ctx, tx, "time_entries, work_sessions, attachments"); err != nil {
		return err
	}
	after, err := people()
	if err != nil {
		return err
	}
	for _, p := range after {
		if !slices.Contains(before, p) {
			return errPeople
		}
	}
	return nil
}

// Retry: lohnt ein neuer Versuch der ganzen Transaktion?
func Retry(err error) bool { return errors.Is(err, errPeople) || timecheck.DeleteBusy(err) }

// StayOf: err als Grund, warum das Gerät stehen bleibt (*Stay), sonst unverändert.
func StayOf(err error) error { return stay(err) }

func history(ctx context.Context, tx pgx.Tx, ref, id, field, old, msg, actorID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ($1, $2::uuid, 'update', $3, $4, '', $5, NULLIF($6::text, '')::uuid)`, ref, id, field, old, msg, actorID)
	return err
}

// detach löst den Vorgang vom Gerät; der Verlauf hält Gerät und Person fest.
func (k kind) detach(ctx context.Context, tx pgx.Tx, a Asset, r Record, actorID string) error {
	if _, err := tx.Exec(ctx, `UPDATE `+k.table+` SET it_asset_id = NULL, updated_at = now() WHERE id = $1::uuid`, r.ID); err != nil {
		return err
	}
	msg := "IT-Asset „" + a.Name + "“ gelöscht"
	if r.Outcome == Archive {
		msg += " – Vorgang abgeschlossen und archiviert, weil er " + ReasonText(r.Why)
	} else {
		msg += " – der Vorgang bleibt"
	}
	return history(ctx, tx, k.name, r.ID, "it_asset_id", a.Name, msg, actorID)
}

// archive schließt den Vorgang ab und archiviert ihn; Reservierungen gehen zurück ins Lager (Auslöser).
func (k kind) archive(ctx context.Context, tx pgx.Tx, id, actorID string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM `+k.pending+` WHERE `+k.pendingCol+` = $1::uuid`, id); err != nil {
		return err
	}
	open, done := "status::text "+k.open, ""
	if k.doneCol != "" {
		done = k.doneCol + " = CASE WHEN " + open + " THEN COALESCE(" + k.doneCol + ", now()) ELSE " + k.doneCol + " END, "
	}
	_, err := tx.Exec(ctx, `UPDATE `+k.table+` SET `+done+`status = CASE WHEN `+open+` THEN '`+k.closed+`' ELSE status END,
		archived_at = COALESCE(archived_at, now()), archived_by = COALESCE(archived_by, NULLIF($2::text, '')::uuid), updated_at = now()
		WHERE id = $1::uuid`, id, actorID)
	return err
}

// partners: Vorgänge, die auf diesen verweisen oder auf die er verweist (Ticket ↔ Störung ↔ Aufgabe).
const partnersSQL = `SELECT DISTINCT kind, id::text FROM (
	SELECT 'ticket' AS kind, id FROM tickets WHERE $1::uuid IN (linked_fault_id, linked_task_id)
	UNION ALL SELECT 'fault', id FROM faults WHERE $1::uuid IN (linked_ticket_id, linked_task_id)
	UNION ALL SELECT 'task', id FROM tasks WHERE $1::uuid IN (linked_ticket_id, linked_fault_id)
	UNION ALL SELECT 'fault', linked_fault_id FROM tickets WHERE id = $1::uuid
	UNION ALL SELECT 'task', linked_task_id FROM tickets WHERE id = $1::uuid
	UNION ALL SELECT 'ticket', linked_ticket_id FROM faults WHERE id = $1::uuid
	UNION ALL SELECT 'task', linked_task_id FROM faults WHERE id = $1::uuid
	UNION ALL SELECT 'ticket', linked_ticket_id FROM tasks WHERE id = $1::uuid
	UNION ALL SELECT 'fault', linked_fault_id FROM tasks WHERE id = $1::uuid) p WHERE id IS NOT NULL`

func (k kind) remove(ctx context.Context, tx pgx.Tx, a Asset, r Record, actorID string) (attachments.Removed, error) {
	rows, err := tx.Query(ctx, partnersSQL, r.ID)
	if err != nil {
		return nil, err
	}
	partners, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p [2]string, err error) {
		err = row.Scan(&p[0], &p[1])
		return p, err
	})
	if err != nil {
		return nil, err
	}
	for _, p := range partners { // nur die Nummer: den Titel sieht am Partner vielleicht nicht jeder
		if err := history(ctx, tx, p[0], p[1], "linked", r.Number, "Verknüpfter Vorgang "+r.Number+" mit dem IT-Asset „"+a.Name+"“ gelöscht", actorID); err != nil {
			return nil, err
		}
	}
	if _, err := timecheck.MarkGone(ctx, tx, k.ref, r.ID, a.Name); err != nil {
		return nil, err
	}
	// Abgleich: nichts mehr senden, die Meldung nicht neu einlesen – für jedes Profil.
	if _, err := tx.Exec(ctx, `UPDATE sync_outbox o SET done_at = now(), last_error = $2
		FROM sync_links l WHERE l.id = o.link_id AND l.ref_id = $1::uuid AND o.done_at IS NULL`, r.ID, extsync.OutboxDoneNote); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_links SET last_error = $2, updated_at = now() WHERE ref_id = $1::uuid`, r.ID, extsync.LinkErrPurged); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM form_instances WHERE ref_id = $1::uuid AND state = 'draft'`, r.ID); err != nil {
		return nil, err
	}
	switch k.name {
	case "task", "maintenance_task":
		if err := recmove.DropRows(ctx, tx, r.ID, keepRows); err != nil {
			return nil, err
		}
		if k.name == "task" {
			return tasks.RemoveKeepTimes(ctx, tx, r.ID)
		}
		return maintenance.RemoveKeepTimes(ctx, tx, r.ID)
	}
	removed, err := attachments.DeleteRecordRows(ctx, tx, k.name, r.ID)
	if err != nil {
		return nil, err
	}
	_, err = recmove.DeleteRecordWith(ctx, tx, k.name, r.ID, recmove.DeleteOptions{Ignore: ownRefs, Keep: keepRows})
	return removed, err
}

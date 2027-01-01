package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/readings"
)

// Labor: Auslöser der Prüfpläne. Ein Lauf je Minute legt Aufträge an, sobald ein Zeitpunkt des Intervalls erreicht ist oder an
// der Anlage des Plans (samt Unteranlagen) ein Rüstvorgang, eine Wartung, eine Störung oder ein Stillstand endet. Ein
// automatischer Auftrag fordert die Probe gleich an. Wartet von demselben Plan an derselben Anlage noch eine Probe, entsteht
// kein zweiter Auftrag; der weitere Anlass steht dann im Verlauf des wartenden. Nach einem Ausfall wird ein Intervall einmal nachgeholt,
// nicht für jeden verpassten Zeitpunkt. Ein Vorgang löst je Ende einmal aus: Wird nur die Zeit berichtigt, bleibt es dabei; erst
// ein Wiederöffnen gibt ihn für das nächste Ende frei (reopened_at, gesetzt von der Datenbank, Migration 741).

const (
	labTriggerEvery = time.Minute
	labEventMaxAge  = 7 * 24 * time.Hour // ältere Ereignisse (Nachträge, langer Ausfall) lösen nichts mehr aus
	labDefaultAt    = "06:00"
)

// labPlanFlow: Auslöser, Anforderung der Probe und Folgen eines Plans.
type labPlanFlow struct {
	Manual, Request                           bool
	Interval                                  string // "", daily, shift, weekly, monthly, days
	EveryDays                                 int
	At, From                                  string // HH:MM, JJJJ-MM-TT
	EvSetup, EvMaint, EvFault, EvStart        bool
	Pieces                                    int
	NokTicket, NokWarn, NokRecheck, NokNotify bool
	LabGroup                                  string
	Sample                                    labTarget
}

// Auto: legt der Plan von selbst Aufträge an?
func (f labPlanFlow) Auto() bool {
	return f.Interval != "" || f.EvSetup || f.EvMaint || f.EvFault || f.EvStart
}

var labIntervalLabels = map[string]string{"": "kein Intervall", "daily": "täglich", "shift": "zu jedem Schichtbeginn", "weekly": "wöchentlich", "monthly": "monatlich", "days": "alle N Tage"}

// IntervalText: das Intervall in Worten.
func (f labPlanFlow) IntervalText(lang string) string {
	switch f.Interval {
	case "":
		return ""
	case "shift":
		return tr(lang, labIntervalLabels["shift"])
	case "days":
		return fmt.Sprintf(tr(lang, "alle %d Tage um %s"), f.EveryDays, f.At)
	}
	return fmt.Sprintf(tr(lang, "%s um %s"), tr(lang, labIntervalLabels[f.Interval]), f.At)
}

// labPlanFlowFrom liest den Abschnitt „Auslöser, Probe und Folgen“ des Formulars.
func labPlanFlowFrom(r *http.Request) (labPlanFlow, string) {
	on := func(k string) bool { return r.FormValue(k) != "" }
	f := labPlanFlow{Manual: on("trig_manual"), Request: on("trig_request"), Interval: strings.TrimSpace(r.FormValue("trig_interval")), EveryDays: 1, Pieces: 1,
		At: strings.TrimSpace(r.FormValue("trig_at")), From: strings.TrimSpace(r.FormValue("trig_from")),
		EvSetup: on("trig_ev_setup"), EvMaint: on("trig_ev_maint"), EvFault: on("trig_ev_fault"), EvStart: on("trig_ev_start"),
		NokTicket: on("on_nok_ticket"), NokWarn: on("on_nok_warn"), NokRecheck: on("on_nok_recheck"), NokNotify: on("on_nok_notify"),
		LabGroup: strings.TrimSpace(r.FormValue("lab_group_id"))}
	if _, ok := labIntervalLabels[f.Interval]; !ok {
		return f, "Intervall: Die Auswahl ist ungültig"
	}
	num := func(key, label string, max int, to *int) string {
		v := strings.TrimSpace(r.FormValue(key))
		if v == "" {
			return ""
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > max {
			return fmt.Sprintf("%s: Bitte eine Zahl zwischen 1 und %d eintragen", label, max)
		}
		*to = n
		return ""
	}
	if msg := num("trig_every_days", "Alle N Tage", 365, &f.EveryDays); msg != "" {
		return f, msg
	}
	if msg := num("auto_pieces", "Stücke je automatischem Auftrag", 100, &f.Pieces); msg != "" {
		return f, msg
	}
	if f.At == "" {
		f.At = labDefaultAt
	}
	if at, err := time.Parse("15:04", f.At); err != nil {
		return f, "Uhrzeit: Bitte im Format HH:MM eintragen"
	} else {
		f.At = at.Format("15:04")
	}
	if f.From != "" {
		if _, err := time.Parse(dayISO, f.From); err != nil {
			return f, "Erster Tag: Das Datum ist ungültig"
		}
	} else if f.Interval != "" {
		f.From = gaugeToday().Format(dayISO)
	}
	if f.LabGroup != "" && !isUUIDString(f.LabGroup) {
		return f, "Laborgruppe: Die Auswahl ist ungültig"
	}
	t, ok := labTargetFrom(r.FormValue("sample"))
	if !ok {
		return f, "Probe anfordern bei: Die Auswahl ist ungültig"
	}
	f.Sample = t
	return f, ""
}

// labPlanFlowSave schreibt den Abschnitt. Ändert sich ein Auslöser, zählen Anlässe erst ab jetzt (trig_since).
func labPlanFlowSave(ctx context.Context, tx pgx.Tx, id string, f labPlanFlow) error {
	_, err := tx.Exec(ctx, `UPDATE lab_plans SET
			trig_since = CASE WHEN trig_since IS NULL OR (trig_interval, trig_every_days, trig_at, trig_from, trig_ev_setup, trig_ev_maint, trig_ev_fault, trig_ev_start)
				IS DISTINCT FROM ($2::text, $3::int, $4::time, NULLIF($5,'')::date, $6::bool, $7::bool, $8::bool, $9::bool) THEN NOW() ELSE trig_since END,
			trig_slot = CASE WHEN (trig_interval, trig_every_days, trig_at, trig_from) IS DISTINCT FROM ($2::text, $3::int, $4::time, NULLIF($5,'')::date) THEN NULL ELSE trig_slot END,
			trig_interval = $2::text, trig_every_days = $3::int, trig_at = $4::time, trig_from = NULLIF($5,'')::date,
			trig_ev_setup = $6::bool, trig_ev_maint = $7::bool, trig_ev_fault = $8::bool, trig_ev_start = $9::bool,
			trig_manual = $10, trig_request = $11, auto_pieces = $12, on_nok_ticket = $13, on_nok_warn = $14, on_nok_recheck = $15, on_nok_notify = $16,
			lab_group_id = NULLIF($17,'')::uuid, sample_group_id = NULLIF($18,'')::uuid, sample_department_id = NULLIF($19,'')::uuid
		WHERE id = $1::uuid`, id, f.Interval, f.EveryDays, f.At, f.From, f.EvSetup, f.EvMaint, f.EvFault, f.EvStart,
		f.Manual, f.Request, f.Pieces, f.NokTicket, f.NokWarn, f.NokRecheck, f.NokNotify, f.LabGroup, f.Sample.Group, f.Sample.Dept)
	return err
}

func loadLabPlanFlow(ctx context.Context, q rowQuerier, id string) (labPlanFlow, error) {
	var f labPlanFlow
	err := q.QueryRow(ctx, `SELECT trig_manual, trig_request, trig_interval, trig_every_days, COALESCE(to_char(trig_at, 'HH24:MI'), ''), COALESCE(to_char(trig_from, 'YYYY-MM-DD'), ''),
			trig_ev_setup, trig_ev_maint, trig_ev_fault, trig_ev_start, auto_pieces, on_nok_ticket, on_nok_warn, on_nok_recheck, on_nok_notify,
			COALESCE(lab_group_id::text, ''), COALESCE(sample_group_id::text, ''), COALESCE(sample_department_id::text, '')
		FROM lab_plans WHERE id = $1::uuid`, id).Scan(&f.Manual, &f.Request, &f.Interval, &f.EveryDays, &f.At, &f.From,
		&f.EvSetup, &f.EvMaint, &f.EvFault, &f.EvStart, &f.Pieces, &f.NokTicket, &f.NokWarn, &f.NokRecheck, &f.NokNotify,
		&f.LabGroup, &f.Sample.Group, &f.Sample.Dept)
	if f.At == "" {
		f.At = labDefaultAt
	}
	return f, err
}

// labPlanFlowView: Angaben der Planseite im neuen Rahmen.
func (h *Handler) labPlanFlowView(r *http.Request, d *LabPlanData) {
	ctx := r.Context()
	d.Flow = labPlanFlow{Manual: true, Request: true, EveryDays: 1, At: labDefaultAt, Pieces: 1, NokTicket: true, NokWarn: true, NokRecheck: true, NokNotify: true}
	if !d.New {
		f, err := loadLabPlanFlow(ctx, h.db, d.P.ID)
		if err != nil {
			componentLog("labor").Error().Err(err).Msg("auslöser laden")
			d.Err = "Die Auslöser des Prüfplans konnten nicht geladen werden."
			d.Editing = false // sonst überschriebe das Formular sie mit den Vorgaben
			return
		}
		d.Flow = f
	}
	d.SampleName, d.GroupName = h.labTargetName(ctx, d.Lang, d.Flow.Sample), h.labTargetName(ctx, d.Lang, labTarget{Group: d.Flow.LabGroup})
	if !d.CanEdit || !(d.New || d.Editing) {
		return
	}
	d.Targets = h.labTargetOptions(ctx, d.Lang)
	d.LabGroups = h.simpleOptions(ctx, `SELECT id::text, name FROM user_groups WHERE active ORDER BY lower(name), id`)
	if d.P.InfraID == "" {
		return
	}
	list, err := h.sourceMappings(r, d.P.InfraID)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("quellen laden")
	}
	known := map[string]bool{}
	for _, o := range list {
		d.Sources, known[o.ID] = append(d.Sources, partnerOption{Value: o.ID, Label: o.Label}), true
	}
	for _, row := range d.Rows { // eingetragene Quelle, die die Person nicht lesen darf: bleibt wählbar, ohne Namen
		if row.Source != "" && !known[row.Source] {
			d.Sources, known[row.Source] = append(d.Sources, partnerOption{Value: row.Source, Label: tr(d.Lang, "eingetragene Quelle (kein Zugang)")}), true
		}
	}
}

// ── Zeitpunkte ───────────────────────────────────────────

// labSlot: der letzte Zeitpunkt des Intervalls bis now, frühestens am Tag from. at und starts sind Minuten seit Mitternacht
// (starts: Schichtbeginne, nur bei „shift“). Gerechnet wird in Ortszeit, auch über die Zeitumstellung.
func labSlot(kind string, every, at int, starts []int, from, now time.Time) (time.Time, bool) {
	loc := now.Location()
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC) }
	first, today := day(from), day(now)
	times := []int{at}
	if kind == "shift" {
		times = slices.Clone(starts)
		slices.Sort(times)
		slices.Reverse(times)
	}
	for d := today; !d.Before(first) && today.Sub(d) <= 366*24*time.Hour; d = d.AddDate(0, 0, -1) {
		n := int(d.Sub(first).Hours() / 24)
		switch kind {
		case "daily", "shift":
		case "weekly":
			if n%7 != 0 {
				continue
			}
		case "days":
			if every < 1 || n%every != 0 {
				continue
			}
		case "monthly": // derselbe Tag im Monat, in kürzeren Monaten der letzte
			last := time.Date(d.Year(), d.Month()+1, 0, 12, 0, 0, 0, time.UTC).Day()
			if d.Day() != min(first.Day(), last) {
				continue
			}
		default:
			return time.Time{}, false
		}
		for _, m := range times {
			if t := time.Date(d.Year(), d.Month(), d.Day(), m/60, m%60, 0, 0, loc); !t.After(now) {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// ── Lauf ────────────────────────────────────────────────

// StartLabTriggers: Lauf je Minute, nicht am Spiegel und nicht in der Wartung (maintSkip).
func (h *Handler) StartLabTriggers(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		timer := time.NewTimer(2 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if !h.maintSkip("labor") {
					runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
					if err := h.runLabTriggers(runCtx, time.Now()); err != nil {
						componentLog("labor").Error().Err(err).Msg("auslöser der prüfpläne")
					}
					cancel()
				}
				timer.Reset(labTriggerEvery)
			}
		}
	}()
}

// labCause: ein Anlass für einen automatischen Auftrag.
type labCause struct {
	Plan, Kind, Infra, Reason string
	Slot                      time.Time // Intervall
	Source                    string    // Ereignis
	Finished                  time.Time
}

func (h *Handler) runLabTriggers(ctx context.Context, now time.Time) error {
	h.labSendNotices("") // Nachrichten, deren Versand abgebrochen ist
	slots, err := labDueSlots(ctx, h.db, now, "")
	events, evErr := h.labEventCauses(ctx, now)
	for _, c := range append(slots, events...) {
		if err := h.labFire(ctx, c, now); err != nil {
			componentLog("labor").Error().Err(err).Str("plan", c.Plan).Str("anlass", c.Kind).Msg("prüfauftrag auslösen")
		}
	}
	return errors.Join(err, evErr)
}

// labShiftStarts: die Schichtbeginne je Anlage (Minuten seit Mitternacht). Es gilt das Schichtmodell der Abteilung der Anlage
// (Anwender 01.01.2027), ohne eigenes das der übergeordneten Abteilung; ist keines eingetragen oder hat es keine aktive
// Schicht, zählen wie bisher alle aktiven Schichten.
func labShiftStarts(ctx context.Context, q labQuerier, infras []string) (map[string][]int, error) {
	rows, err := q.Query(ctx, `WITH RECURSIVE asset AS (SELECT DISTINCT unnest($1::text[])::uuid AS id),
		act AS (SELECT s.model_id, (EXTRACT(HOUR FROM s.start_time) * 60 + EXTRACT(MINUTE FROM s.start_time))::int AS m
			FROM shift_definitions s JOIN shift_models x ON x.id = s.model_id WHERE s.active AND x.active),
		up AS (
			SELECT a.id AS asset, d.parent_id, d.shift_model_id, 0 AS depth
				FROM asset a JOIN infrastructure_department i ON i.infrastructure_id = a.id JOIN departments d ON d.id = i.department_id
			UNION ALL SELECT up.asset, d.parent_id, d.shift_model_id, up.depth + 1 FROM up JOIN departments d ON d.id = up.parent_id WHERE up.depth < 50),
		pick AS (SELECT DISTINCT ON (asset) asset, shift_model_id FROM up WHERE shift_model_id IN (SELECT model_id FROM act) ORDER BY asset, depth)
		SELECT DISTINCT a.id::text, act.m FROM asset a LEFT JOIN pick p ON p.asset = a.id JOIN act ON p.asset IS NULL OR act.model_id = p.shift_model_id`, infras)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]int{}
	for rows.Next() {
		var id string
		var m int
		if err := rows.Scan(&id, &m); err != nil {
			return nil, err
		}
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}

// labDueSlots: erreichte Zeitpunkte, die noch keinen Auftrag haben. plan: nur dieser Plan (leer = alle); so prüft labFire
// einen Zeitpunkt unter der Sperre noch einmal mit der jetzigen Einstellung.
func labDueSlots(ctx context.Context, q labQuerier, now time.Time, plan string) ([]labCause, error) {
	rows, err := q.Query(ctx, `SELECT p.id::text, p.infrastructure_id::text, p.trig_interval, p.trig_every_days,
			COALESCE((EXTRACT(HOUR FROM p.trig_at) * 60 + EXTRACT(MINUTE FROM p.trig_at))::int, 360), COALESCE(p.trig_from, p.trig_since::date), GREATEST(p.trig_slot, p.trig_since)
		FROM lab_plans p WHERE p.active AND p.trig_interval <> '' AND p.infrastructure_id IS NOT NULL AND p.trig_since IS NOT NULL
			AND ($1::text = '' OR p.id::text = $1::text) AND NOT `+readings.SourceRestingSQL("p.infrastructure_id"), plan)
	if err != nil {
		return nil, err
	}
	type due struct {
		id, infra, kind string
		every, at       int
		from, done      time.Time
	}
	plans, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (p due, err error) {
		return p, x.Scan(&p.id, &p.infra, &p.kind, &p.every, &p.at, &p.from, &p.done)
	})
	if err != nil || len(plans) == 0 {
		return nil, err
	}
	var infras []string
	for _, p := range plans {
		if p.kind == "shift" {
			infras = append(infras, p.infra)
		}
	}
	starts, err := labShiftStarts(ctx, q, infras)
	if err != nil {
		return nil, err
	}
	var out []labCause
	for _, p := range plans {
		slot, ok := labSlot(p.kind, p.every, p.at, starts[p.infra], p.from, now.In(workLocation))
		if !ok || !slot.After(p.done) {
			continue
		}
		out = append(out, labCause{Plan: p.id, Kind: "interval", Infra: p.infra, Slot: slot, Reason: "Intervall: " + labIntervalLabels[p.kind] + ", " + fmtStamp(&slot)})
	}
	return out, nil
}

func (h *Handler) labEventCauses(ctx context.Context, now time.Time) ([]labCause, error) {
	return labEventsOpen(ctx, h.db, now, "", "")
}

// labEventsOpen: beendete Vorgänge an den Anlagen der Pläne, die noch nicht verarbeitet sind. plan, source: nur dieser Plan
// und Vorgang (leer = alle); so prüft labFire einen Anlass unter der Sperre noch einmal mit denselben Regeln.
func labEventsOpen(ctx context.Context, q labQuerier, now time.Time, plan, source string) ([]labCause, error) {
	rows, err := q.Query(ctx, `WITH RECURSIVE sub AS (
			SELECT p.id AS plan_id, p.infrastructure_id AS id FROM lab_plans p
				WHERE p.active AND p.infrastructure_id IS NOT NULL AND p.trig_since IS NOT NULL AND ($3::text = '' OR p.id::text = $3::text) AND (p.trig_ev_setup OR p.trig_ev_maint OR p.trig_ev_fault OR p.trig_ev_start)
			UNION SELECT s.plan_id, i.id FROM sub s JOIN infrastructure i ON i.parent_id = s.id WHERE i.active),
		ev AS (
			SELECT 'setup' AS kind, x.id, x.infrastructure_id, x.ended_at AS done, x.number FROM setup_times x
				WHERE x.status = 'done' AND x.kind = 'setup' AND x.archived_at IS NULL AND x.ended_at > $1
			UNION ALL SELECT 'maint', x.id, x.infrastructure_id, x.completed_at, x.number FROM maintenance_tasks x
				WHERE x.status::text = 'done' AND x.archived_at IS NULL AND x.completed_at > $1
			UNION ALL SELECT 'fault', x.id, x.infrastructure_id, COALESCE(x.resolved_at, x.closed_seen_at), x.number FROM faults x
				WHERE x.status::text IN ('resolved', 'closed') AND x.archived_at IS NULL AND COALESCE(x.resolved_at, x.closed_seen_at) > $1
			UNION ALL SELECT 'start', x.id, x.infrastructure_id, x.ended_at, 0 FROM downtimes x
				WHERE x.archived_at IS NULL AND x.ended_at > $1)
		SELECT s.plan_id::text, ev.kind, ev.infrastructure_id::text, ev.id::text, ev.done, ev.number
		FROM ev JOIN sub s ON s.id = ev.infrastructure_id JOIN lab_plans p ON p.id = s.plan_id
		WHERE ev.done > p.trig_since AND ev.done <= $2 AND ($4::text = '' OR ev.id::text = $4::text)
			AND CASE ev.kind WHEN 'setup' THEN p.trig_ev_setup WHEN 'maint' THEN p.trig_ev_maint WHEN 'fault' THEN p.trig_ev_fault ELSE p.trig_ev_start END
			AND NOT EXISTS (SELECT 1 FROM lab_trigger_runs g WHERE g.plan_id = p.id AND g.source_kind = ev.kind AND g.source_id = ev.id AND g.reopened_at IS NULL)
			AND NOT `+readings.SourceRestingSQL("ev.infrastructure_id")+`
		ORDER BY ev.done, ev.id LIMIT 500`, now.Add(-labEventMaxAge), now, plan, source)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(x pgx.CollectableRow) (c labCause, err error) {
		var number int
		if err = x.Scan(&c.Plan, &c.Kind, &c.Infra, &c.Source, &c.Finished, &number); err != nil {
			return c, err
		}
		switch c.Kind { // ohne den Namen der Anlage: der Grund steht im Auftrag und in Nachrichten
		case "setup":
			c.Reason = fmt.Sprintf("Nach Rüsten (Rüstzeit Nr. %d)", number)
		case "maint":
			c.Reason = "Nach Wartung " + vorgNr("maintenance", number)
		case "fault":
			c.Reason = "Nach Störung " + vorgNr("fault", number)
		default:
			c.Reason = "Nach Stillstand (Anlauf " + fmtStamp(&c.Finished) + ")"
		}
		return c, nil
	})
}

// labEventLocks: sperrt den Vorgang, damit er zwischen Prüfung und Auftrag weder geändert noch wieder geöffnet wird.
var labEventLocks = map[string]string{
	"setup": `SELECT 1 FROM setup_times WHERE id = $1::uuid FOR SHARE SKIP LOCKED`,
	"maint": `SELECT 1 FROM maintenance_tasks WHERE id = $1::uuid FOR SHARE SKIP LOCKED`,
	"fault": `SELECT 1 FROM faults WHERE id = $1::uuid FOR SHARE SKIP LOCKED`,
	"start": `SELECT 1 FROM downtimes WHERE id = $1::uuid FOR SHARE SKIP LOCKED`,
}

// labCauseHolds: zählt der Anlass noch? Der Aufrufer hält den Plan gesperrt: Anlage, Auslöser und Beginn (trig_since)
// können sich nicht mehr ändern. Nein heißt: Der nächste Lauf sieht nach.
func labCauseHolds(ctx context.Context, tx pgx.Tx, c labCause, now time.Time) (bool, error) {
	if c.Kind == "interval" {
		list, err := labDueSlots(ctx, tx, now, c.Plan)
		return err == nil && slices.ContainsFunc(list, func(x labCause) bool { return x.Infra == c.Infra && x.Slot.Equal(c.Slot) }), err
	}
	var one int
	if err := tx.QueryRow(ctx, labEventLocks[c.Kind], c.Source).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	list, err := labEventsOpen(ctx, tx, now, c.Plan, c.Source)
	for _, x := range list {
		if x.Kind == c.Kind && x.Infra == c.Infra && x.Finished.Equal(c.Finished) {
			return true, err
		}
	}
	return false, err
}

// labFire legt zu einem Anlass den Auftrag an. Sperren: Plan, Vorgang, wartender Auftrag.
func (h *Handler) labFire(ctx context.Context, c labCause, now time.Time) error {
	created, number := "", ""
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		var pieces int
		err := tx.QueryRow(ctx, `SELECT auto_pieces FROM lab_plans WHERE id = $1::uuid FOR UPDATE SKIP LOCKED`, c.Plan).Scan(&pieces)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // gelöscht oder gerade gesperrt: der nächste Lauf sieht nach
		}
		if err != nil {
			return err
		}
		if ok, err := labCauseHolds(ctx, tx, c, now); err != nil || !ok {
			return err
		}
		if c.Kind == "interval" {
			_, err = tx.Exec(ctx, `UPDATE lab_plans SET trig_slot = $2 WHERE id = $1::uuid`, c.Plan, c.Slot)
		} else { // dasselbe Ende nach einem Wiederöffnen: der alte Vermerk gilt wieder
			_, err = tx.Exec(ctx, `INSERT INTO lab_trigger_runs (plan_id, source_kind, source_id, finished_at) VALUES ($1::uuid, $2, $3::uuid, $4)
				ON CONFLICT (plan_id, source_kind, source_id, finished_at) DO UPDATE SET reopened_at = NULL, order_id = NULL, created_at = NOW()`,
				c.Plan, c.Kind, c.Source, c.Finished)
		}
		if err != nil {
			return err
		}
		// Es wartet noch eine Probe: kein zweiter Auftrag, der Anlass steht im Verlauf. Gesperrt, damit der Auftrag nicht
		// gleichzeitig abgelehnt oder geliefert wird; war das schneller, entsteht ein neuer.
		var waiting string
		err = tx.QueryRow(ctx, `SELECT id::text FROM lab_orders WHERE plan_id = $1::uuid AND infrastructure_id = $2::uuid AND status = 'requested'
			AND trig IN ('interval', 'setup', 'maint', 'fault', 'start') ORDER BY created_at LIMIT 1 FOR UPDATE`, c.Plan, c.Infra).Scan(&waiting)
		if err == nil {
			if err = writeHistory(ctx, tx, labOrderRef, waiting, "trigger", "", "", "", "Weiterer Anlass: "+c.Reason+" – kein neuer Auftrag, die Probe steht noch aus", ""); err != nil {
				return err
			}
			return labRunOrder(ctx, tx, c, waiting)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		due := duedate.Day(now.In(workLocation))
		created, number, err = labInsertOrder(ctx, tx, labNew{PlanID: c.Plan, Infra: c.Infra, Pieces: pieces, Due: &due, Status: "requested", Trig: c.Kind, Reason: c.Reason})
		if err != nil {
			return err
		}
		duedate.Apply(ctx, tx, duedate.LabOrder, created, true)
		if err = labRunOrder(ctx, tx, c, created); err != nil {
			return err
		}
		if err = labNoticeAdd(ctx, tx, created, "ask", ""); err != nil {
			return err
		}
		return writeHistory(ctx, tx, labOrderRef, created, "created", "", "", "", "Prüfauftrag "+number+" automatisch angelegt: "+c.Reason, "")
	})
	if errors.Is(err, errLabNoFeatures) { // Plan ohne Merkmale: nichts anzulegen, kein Dauerfehler
		return nil
	}
	if err != nil || created == "" {
		return err
	}
	h.labSendNotices(created)
	return nil
}

// labRunOrder vermerkt am Ereignis, welcher Auftrag daraus wurde.
func labRunOrder(ctx context.Context, tx pgx.Tx, c labCause, order string) error {
	if c.Kind == "interval" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE lab_trigger_runs SET order_id = $5::uuid WHERE plan_id = $1::uuid AND source_kind = $2 AND source_id = $3::uuid AND finished_at = $4`,
		c.Plan, c.Kind, c.Source, c.Finished, order)
	return err
}

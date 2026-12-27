package web

// Hintergrundlauf der Protokollierung: Zeitplan-Regeln und Trigger. Läuft nicht am
// Spiegel und nicht in der Wartung; nichts entsteht oder geht doppelt raus
// (Zeilensperre je Regel, ein Lauf je Ereignis und Trigger).

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/docdelivery"
	"pdh/internal/modules/protocol"
)

var (
	protoJobMu      sync.Mutex  // ein Lauf der Trigger zur Zeit
	protoBackground atomic.Bool // gesetzt, sobald der Hintergrundlauf läuft
)

const (
	protoRetryAfter  = 10 * time.Minute
	protoMaxAttempts = 12
	protoStaleRun    = 30 * time.Minute
)

// StartProtocolJobs startet den minütlichen Lauf (main.go, nicht am Spiegel).
func (h *Handler) StartProtocolJobs(ctx context.Context) {
	protoBackground.Store(true)
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.protoTick(ctx)
			}
		}
	}()
}

// protoPaused: am Spiegel und in der Wartung entsteht und geht nichts von selbst.
// Vor jedem Schritt neu geprüft, auch mitten in einem Lauf.
func (h *Handler) protoPaused() bool { return h.Mirror().On || h.MaintLocked() }

func (h *Handler) protoTick(ctx context.Context) {
	if h.db == nil || h.Mirror().On || h.maintSkip("protokolle") {
		return
	}
	h.runProtocolSchedules(ctx, time.Now())
	h.runProtocolEvents(ctx)
	h.remindMilestones(ctx, time.Now())
}

// protoKick: Trigger gleich nach einem Ereignis ausführen (sonst im nächsten Lauf).
func (h *Handler) protoKick() {
	if !protoBackground.Load() || h.protoPaused() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		h.runProtocolEvents(ctx)
	}()
}

// ── Zeitplan ─────────────────────────────────────────────────

func (h *Handler) runProtocolSchedules(ctx context.Context, now time.Time) {
	rows, err := h.db.Query(ctx, `SELECT id::text FROM doc_schedules WHERE active ORDER BY created_at`)
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("zeitplan nicht ladbar")
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("zeitplan nicht ladbar")
		return
	}
	for _, id := range ids {
		if h.protoPaused() {
			return
		}
		if err := h.runProtocolSchedule(ctx, id, now); err != nil {
			componentLog("protokolle").Warn().Err(err).Str("regel", id).Msg("zeitplan-regel gescheitert")
			var refusal protoRefusal
			msg := plainErr(err)
			if errors.As(err, &refusal) {
				msg = string(refusal)
			}
			if _, e := h.db.Exec(ctx, `UPDATE doc_schedules SET last_error = $2, last_run_at = now() WHERE id = $1::uuid`, id, msg); e != nil {
				componentLog("protokolle").Warn().Err(e).Msg("fehler der regel nicht gespeichert")
			}
		}
	}
}

// runProtocolSchedule führt eine Regel aus, wenn ein neuer Termin erreicht ist. Die
// Zeile bleibt bis zum Ende gesperrt: Protokoll und erledigter Termin in einem Schritt.
func (h *Handler) runProtocolSchedule(ctx context.Context, id string, now time.Time) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var freq, clock, period, subjectType, subjectID, owner, lastError, kindText string
	var recordTypes []string
	var weekday, monthday int
	var validFrom, validTo *time.Time
	var wdays []int32
	var lastSlot time.Time
	var lastRun *time.Time
	err = tx.QueryRow(ctx, `SELECT frequency, weekday, monthday, at_time, period, subject_type, COALESCE(subject_id::text, ''),
			COALESCE(created_by::text, ''), last_slot, last_run_at, last_error, valid_from, valid_to, weekdays, kind, record_types
		FROM doc_schedules WHERE id = $1::uuid AND active FOR UPDATE SKIP LOCKED`, id).
		Scan(&freq, &weekday, &monthday, &clock, &period, &subjectType, &subjectID, &owner, &lastSlot, &lastRun, &lastError,
			&validFrom, &validTo, &wdays, &kindText, &recordTypes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	slot := protocol.DueSlot(freq, weekday, monthday, clock, now.In(listToday().Location()))
	if !slot.After(lastSlot) || (lastError != "" && lastRun != nil && now.Sub(*lastRun) < protoRetryAfter) {
		return nil
	}
	done := func(note string) error {
		if h.protoPaused() {
			return nil // nichts festschreiben, der Termin bleibt offen
		}
		if _, err := tx.Exec(ctx, `UPDATE doc_schedules SET last_slot = $2, last_run_at = now(), last_result = $3, last_error = ''
			WHERE id = $1::uuid`, id, slot, note); err != nil {
			return err
		}
		if h.protoPaused() {
			return nil // inzwischen umgeschaltet: nichts festschreiben
		}
		return tx.Commit(ctx)
	}
	win := docdelivery.Window{From: validFrom, To: validTo}
	for _, d := range wdays {
		win.Weekdays = append(win.Weekdays, int(d))
	}
	if !win.Allows(slot) {
		return done("Außerhalb des Zeitfensters – übersprungen.")
	}
	r, ok := h.userRequest(ctx, owner)
	if !ok {
		return protoRefusal("Die Person, die die Regel angelegt hat, ist deaktiviert oder gelöscht. Die Regel ruht.")
	}
	if !h.hasPerm(r, permFormsCreate) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf keine Protokolle mehr erstellen. Die Regel ruht.")
	}
	depts, err := h.protoSubjectDepts(ctx, subjectType, subjectID)
	if err != nil {
		return err
	}
	if !h.hasPerm(r, permFormsAdmin) || !h.mayRuleDepts(r, depts) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf sie nicht mehr verwalten. Die Regel ruht.")
	}
	kind := protocol.Kind(kindText)
	if !kind.Report() && kind != protocol.KindProject {
		kind = protocol.KindTime
	}
	if !h.scheduleSubjectSeen(r, subjectType, subjectID) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf die Anlage nicht sehen. Die Regel ruht.")
	}
	from, to := protocol.Period(period, slot)
	// z. B. täglich „Vormonat“: je Zeitraum nur ein Protokoll
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM protocols WHERE rule_id = $1::uuid AND subject_type = $2
			AND subject_id IS NOT DISTINCT FROM NULLIF($3, '')::uuid AND period_from = $4::date AND period_to = $5::date AND kind = $6)`,
		id, subjectType, subjectID, from.Format("2006-01-02"), to.Format("2006-01-02"), string(kind)).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return done("Für diesen Zeitraum gibt es schon ein Protokoll.")
	}
	var p *protocol.Protocol
	switch {
	case kind == protocol.KindProject:
		p, err = h.projectDraft(r, projectSel{ID: subjectID, From: from, To: to, Types: recordTypes})
	case kind.Report():
		p, err = h.reportDraft(r, reportSel{Kind: kind, Scope: subjectType, ID: subjectID, From: from, To: to, Types: recordTypes})
	default:
		p, err = h.timeDraft(r, timeSel{Subject: subjectType, ID: subjectID, From: from, To: to})
	}
	if errors.Is(err, errProtoEmpty) {
		return done("Keine Buchungen – kein Protokoll.")
	}
	if errors.Is(err, errProtoHidden) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf diese Zeiten nicht sehen. Die Regel ruht.")
	}
	if err != nil {
		return err
	}
	if !h.protoHasPerm(r, p, permFormsCreate) && !protoOwnOnly(p, owner) {
		if kind.Report() || kind == protocol.KindProject {
			return protoRefusal("Die Person, die die Regel angelegt hat, darf diesen Bericht nicht erstellen. Die Regel ruht.")
		}
		return protoRefusal("Die Person, die die Regel angelegt hat, darf diese Zeiten nicht protokollieren. Die Regel ruht.")
	}
	tpl, docID, docRev, baseRev, err := h.protoTemplate(ctx, p.Kind, protoScope(p))
	if err != nil {
		return err
	}
	p.Template, p.DocumentID, p.DocumentRevision, p.DocumentBaseRevision = tpl, docID, docRev, baseRev
	p.CreatedBy, p.Origin, p.RuleID = owner, "schedule", id
	if h.protoPaused() {
		return nil
	}
	if err := h.protoStore().Create(ctx, tx, p, now.In(listToday().Location()).Year()); err != nil {
		return err
	}
	return done("Protokoll " + p.Number + " angelegt.")
}

// ── Trigger ──────────────────────────────────────────────────

type protoTrigger struct {
	ID, Name, Event, Action, Kind, InfraID, DeptID, CreatedBy string
	RecipientUsers, RecipientEmails                           []string
	Targets                                                   string // JSON, siehe docdelivery.Target
	ValidFrom, ValidTo                                        *time.Time
	Weekdays                                                  []int32
	DocID                                                     string // nur Formularregeln: bestimmte Vorlage ("" = alle)
}

// window: Gültigkeitsfenster der Regel (leer = immer).
func (t protoTrigger) window() docdelivery.Window {
	w := docdelivery.Window{From: t.ValidFrom, To: t.ValidTo}
	for _, d := range t.Weekdays {
		w.Weekdays = append(w.Weekdays, int(d))
	}
	return w
}

type protoEvent struct {
	ID, Event, ProtocolID, TaskID string
	CreatedAt                     time.Time
	FormID                        string // abgegebenes Ausfüllformular (Ereignis form_submitted)
}

func (h *Handler) runProtocolEvents(ctx context.Context) {
	protoJobMu.Lock()
	defer protoJobMu.Unlock()
	if h.protoPaused() {
		return
	}
	log := componentLog("protokolle")
	rows, err := h.db.Query(ctx, `SELECT id::text, event, COALESCE(protocol_id::text, ''), COALESCE(task_id::text, ''), created_at,
			COALESCE(form_instance_id::text, '')
		FROM doc_events WHERE done_at IS NULL AND (retry_at IS NULL OR retry_at <= now()) ORDER BY created_at LIMIT 100`)
	if err != nil {
		log.Warn().Err(err).Msg("ereignisse nicht ladbar")
		return
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[protoEvent])
	if err != nil {
		log.Warn().Err(err).Msg("ereignisse nicht ladbar")
		return
	}
	for _, ev := range events {
		if h.protoPaused() {
			return
		}
		if err := h.runProtocolEvent(ctx, ev); err != nil {
			log.Warn().Err(err).Str("ereignis", ev.ID).Msg("trigger gescheitert")
		}
	}
}

func (h *Handler) runProtocolEvent(ctx context.Context, ev protoEvent) error {
	rows, err := h.db.Query(ctx, `SELECT id::text, name, event, action, kind, COALESCE(infrastructure_id::text, ''),
			COALESCE(department_id::text, ''), COALESCE(created_by::text, ''), recipient_users::text[], recipient_emails,
			targets::text, valid_from, valid_to, weekdays, COALESCE(document_id::text, '')
		FROM doc_triggers WHERE active AND event = $1 AND created_at <= $2 ORDER BY created_at`, ev.Event, ev.CreatedAt)
	if err != nil {
		return err
	}
	triggers, err := pgx.CollectRows(rows, pgx.RowToStructByPos[protoTrigger])
	if err != nil {
		return err
	}
	var p *protocol.Protocol
	if ev.ProtocolID != "" {
		if p, err = h.protoStore().Get(ctx, ev.ProtocolID); err != nil {
			return err
		}
	}
	var fi *formInst
	if ev.FormID != "" {
		if fi, err = formInstLoad(ctx, h.db, ev.FormID, false); errors.Is(err, pgx.ErrNoRows) {
			fi, err = nil, nil
		}
		if err != nil {
			return err
		}
	}
	open, legacyOpen := false, false
	for _, t := range triggers {
		if ev.Event == eventFormSubmitted {
			if fi == nil {
				continue
			}
			match, err := h.formTriggerMatches(ctx, t, ev, fi)
			if err != nil {
				return err
			}
			if !match {
				continue
			}
			finished, err := h.runFormDeliveries(ctx, t, fi)
			if err != nil {
				return err
			}
			open = open || !finished
			continue
		}
		match, err := h.protoTriggerMatches(ctx, t, ev, p)
		if err != nil {
			return err
		}
		if !match {
			continue
		}
		var finished bool
		if t.Action == actionDeliver {
			finished, err = h.runDeliveries(ctx, t, p)
		} else {
			finished, err = h.runProtocolAction(ctx, ev, t, p)
			legacyOpen = legacyOpen || !finished
		}
		if err != nil {
			return err
		}
		open = open || !finished
	}
	if open {
		// Wartet das Ereignis nur auf die Wiederholung eines Fehlers, wird es erst zum nächsten
		// fälligen Versuch wieder aufgegriffen und hält so neue Ereignisse nicht auf. Ist aus
		// einem anderen Grund etwas offen (Spiegel/Wartung, laufender Versand, alte Regel), bleibt
		// es bei der Wiederaufnahme im nächsten Takt.
		reportKind, reportID := "protocol", ev.ProtocolID
		if reportID == "" {
			reportKind, reportID = formDocKind, ev.FormID
		}
		if legacyOpen || reportID == "" || h.protoPaused() {
			return nil
		}
		_, err = h.db.Exec(context.WithoutCancel(ctx), `UPDATE doc_events SET retry_at = CASE
				WHEN EXISTS (SELECT 1 FROM report_deliveries WHERE report_kind = $3 AND report_id = $2::uuid AND state = 'sending') THEN NULL
				ELSE (SELECT min(next_try_at) FROM report_deliveries
					WHERE report_kind = $3 AND report_id = $2::uuid AND state = 'error' AND next_try_at IS NOT NULL
					AND EXISTS (SELECT 1 FROM doc_triggers t WHERE t.id = rule_id AND t.active)) END
			WHERE id = $1::uuid`, ev.ID, reportID, reportKind)
		return err
	}
	_, err = h.db.Exec(ctx, `UPDATE doc_events SET done_at = now() WHERE id = $1::uuid`, ev.ID)
	return err
}

// protoTriggerMatches: Einschränkung auf Art, Anlage (mit Unteranlagen) und Abteilung.
func (h *Handler) protoTriggerMatches(ctx context.Context, t protoTrigger, ev protoEvent, p *protocol.Protocol) (bool, error) {
	kind, infra := string(protocol.KindMaintenance), ""
	if p != nil {
		kind, infra = string(p.Kind), p.InfraID
	} else if ev.TaskID != "" {
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM maintenance_tasks WHERE id = $1::uuid`, ev.TaskID).Scan(&infra); err != nil {
			return false, err
		}
	}
	// Zeitfenster: gilt nach dem Tag, an dem das Ereignis eintrat
	if !t.window().Allows(ev.CreatedAt.In(listToday().Location())) {
		return false, nil
	}
	if t.Kind != "" && t.Kind != kind {
		return false, nil
	}
	if t.InfraID != "" {
		var under bool
		if err := h.db.QueryRow(ctx, `WITH RECURSIVE t AS (SELECT id FROM infrastructure WHERE id = $1::uuid
				UNION ALL SELECT i.id FROM infrastructure i JOIN t ON i.parent_id = t.id)
			SELECT EXISTS (SELECT 1 FROM t WHERE id::text = $2)`, t.InfraID, infra).Scan(&under); err != nil || !under {
			return false, err
		}
	}
	if t.DeptID == "" {
		return true, nil
	}
	sub, err := h.deptSubtree(ctx, []string{t.DeptID})
	if err != nil {
		return false, err
	}
	var depts []string
	// Berichte: nur, wenn ihr Bereich ganz in der Abteilung liegt – sonst bekäme sie
	// Vorgänge anderer Abteilungen. Das ganze Unternehmen nie.
	if p != nil && p.Kind.Report() {
		if depts, err = h.reportScopeDepts(ctx, p.SubjectType, p.SubjectID); err != nil {
			return false, err
		}
		return len(depts) > 0 && !slices.ContainsFunc(depts, func(d string) bool { return !slices.Contains(sub, d) }), nil
	}
	// Projektprotokoll: jede enthaltene Abteilungsgruppe muss die Abteilung berühren
	if p != nil && p.Kind == protocol.KindProject {
		touches := func(g []string) bool {
			return slices.ContainsFunc(g, func(d string) bool { return slices.Contains(sub, d) })
		}
		if len(p.DeptGroups) == 0 || slices.ContainsFunc(p.DeptGroups, func(g []string) bool { return !touches(g) }) {
			return false, nil
		}
		// Vorgänge ohne Anlage (oder Abteilung) stehen in keiner Gruppe: dann geht nichts an die Abteilung.
		// Dasselbe gilt für das Projekt selbst (seine Meilensteine).
		own, err := h.reportScopeDepts(ctx, p.SubjectType, p.SubjectID)
		if err != nil || !touches(own) {
			return false, err
		}
		for _, x := range p.Records {
			if x.InfraID == "" {
				return false, nil
			}
			of, err := h.recordDepartmentsErr(ctx, "infrastructure", x.InfraID)
			if err != nil || !touches(of) {
				return false, err
			}
		}
		return true, nil
	}
	switch {
	case p != nil && p.Kind == protocol.KindTime:
		for _, g := range p.DeptGroups {
			depts = append(depts, g...)
		}
	case infra != "":
		if depts, err = h.recordDepartmentsErr(ctx, "infrastructure", infra); err != nil {
			return false, err
		}
	}
	return slices.ContainsFunc(depts, func(d string) bool { return slices.Contains(sub, d) }), nil
}

// runProtocolAction führt einen Trigger für ein Ereignis höchstens einmal aus.
// finished = für dieses Ereignis ist nichts mehr zu tun.
func (h *Handler) runProtocolAction(ctx context.Context, ev protoEvent, t protoTrigger, p *protocol.Protocol) (bool, error) {
	if h.protoPaused() {
		return false, nil
	}
	var attempts int
	err := h.db.QueryRow(ctx, `INSERT INTO doc_event_runs (event_id, trigger_id, state) VALUES ($1::uuid, $2::uuid, 'running')
		ON CONFLICT (event_id, trigger_id) DO UPDATE SET state = 'running', attempts = doc_event_runs.attempts + 1, updated_at = now()
		WHERE doc_event_runs.state = 'error' AND doc_event_runs.attempts < $3 AND doc_event_runs.updated_at < $4
		RETURNING attempts`, ev.ID, t.ID, protoMaxAttempts, time.Now().Add(-protoRetryAfter)).Scan(&attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		// schon erledigt, gerade in Arbeit, wartet auf den nächsten Versuch – oder abgebrochen
		var state string
		var tries int
		var at time.Time
		if err := h.db.QueryRow(ctx, `SELECT state, attempts, updated_at FROM doc_event_runs WHERE event_id = $1::uuid AND trigger_id = $2::uuid`,
			ev.ID, t.ID).Scan(&state, &tries, &at); err != nil {
			return false, err
		}
		if state == "running" && time.Since(at) > protoStaleRun {
			// unklar, ob die Mail raus ist: nie von selbst wiederholen
			_, err := h.db.Exec(ctx, `WITH x AS (UPDATE doc_event_runs SET state = 'unclear', updated_at = now()
					WHERE event_id = $1::uuid AND trigger_id = $2::uuid)
				UPDATE doc_triggers SET last_error = 'Versand unklar: Der Lauf wurde unterbrochen.' WHERE id = $2::uuid`, ev.ID, t.ID)
			return err == nil, err
		}
		return state == "done" || state == "unclear" || (state == "error" && tries >= protoMaxAttempts), nil
	}
	if err != nil {
		return false, err
	}
	actErr := h.protoAct(ctx, ev, t, p)
	if errors.Is(actErr, errProtoPaused) { // unterwegs umgeschaltet: später von vorn
		_, err := h.db.Exec(context.WithoutCancel(ctx), `DELETE FROM doc_event_runs WHERE event_id = $1::uuid AND trigger_id = $2::uuid`, ev.ID, t.ID)
		return false, err
	}
	state, msg := "done", ""
	if actErr != nil {
		state = "error"
		if errors.Is(actErr, errProtoUnclear) {
			state = "unclear" // nie von selbst wiederholen
		}
		var refusal protoRefusal
		if errors.As(actErr, &refusal) {
			msg = string(refusal)
		} else {
			msg = plainErr(actErr)
		}
		componentLog("protokolle").Warn().Err(actErr).Str("trigger", t.Name).Msg("trigger gescheitert")
	}
	ctx = context.WithoutCancel(ctx)
	if _, err := h.db.Exec(ctx, `WITH x AS (UPDATE doc_event_runs SET state = $3, error = $4, updated_at = now()
			WHERE event_id = $1::uuid AND trigger_id = $2::uuid)
		UPDATE doc_triggers SET last_run_at = now(), last_error = $4 WHERE id = $2::uuid`, ev.ID, t.ID, state, msg); err != nil {
		return false, err
	}
	return state == "done" || state == "unclear" || attempts >= protoMaxAttempts, nil
}

const (
	actionNotify = "notify_releasers"
	actionSend   = "send"
)

func (h *Handler) protoAct(ctx context.Context, ev protoEvent, t protoTrigger, p *protocol.Protocol) error {
	owner, ok := h.userRequest(ctx, t.CreatedBy)
	if !ok {
		return protoRefusal("Die Person, die die Regel angelegt hat, ist deaktiviert oder gelöscht. Die Regel ruht.")
	}
	// Geltungsbereich der Regel selbst, nicht nur der Anlass
	if !h.mayTriggerBoth(owner, t.DeptID, t.InfraID) {
		return protoRefusal("Die Person, die die Regel angelegt hat, darf sie nicht mehr verwalten. Die Regel ruht.")
	}
	switch {
	case t.Action == actionNotify && t.Event == eventMaintDone:
		probe, err := h.protoTaskProbe(ctx, ev.TaskID)
		if err != nil {
			return err
		}
		// nur zu Aufträgen, die die Regel-Person verwalten und sehen darf
		if !h.protoHasPerm(owner, probe, permFormsAdmin) || !h.protoSight(owner, probe) {
			return nil
		}
		return h.protoNotifyReleasers(ctx, ev, p)
	case t.Action == actionSend && t.Event == eventReleased && p != nil:
		// nur, was die Regel-Person selbst verwalten, sehen und von Hand senden dürfte
		if !h.hasPerm(owner, "forms.create") {
			return errProtoRuleSend
		}
		if !h.protoHasPerm(owner, p, permFormsAdmin) || !h.protoCanView(owner, p) {
			return nil
		}
		if !h.protoHasPerm(owner, p, "forms.create") {
			return errProtoRuleSend
		}
		if len(t.RecipientEmails) > 0 && !h.protoHasPerm(owner, p, permFormsRelease) {
			return protoRefusal("Die Person, die die Regel angelegt hat, darf nicht an Adressen außerhalb der Benutzerliste senden („Formulare freigeben“). Die Regel ruht.")
		}
		to, err := h.protoRecipients(ctx, t.RecipientUsers, t.RecipientEmails)
		if err != nil {
			return err
		}
		return h.sendProtocol(ctx, p, to, "", "Trigger „"+t.Name+"“", "trigger")
	}
	return nil
}

const errProtoRuleSend = protoRefusal("Die Person, die die Regel angelegt hat, darf nicht versenden. Die Regel ruht.")

// protoTaskProbe: Stellvertreter für Rechte und Sicht am Wartungsauftrag.
func (h *Handler) protoTaskProbe(ctx context.Context, taskID string) (*protocol.Protocol, error) {
	p := &protocol.Protocol{Kind: protocol.KindMaintenance, TaskID: taskID}
	err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM maintenance_tasks WHERE id = $1::uuid`, taskID).Scan(&p.InfraID)
	return p, err
}

// protoReleasers: wer dieses Ereignis freigeben darf – Recht für den Auftrag oder
// als verantwortliche Person eingetragen, und nur, wer den Auftrag sehen darf.
func (h *Handler) protoReleasers(ctx context.Context, taskID string) ([]string, error) {
	if h.users == nil || h.rbac == nil {
		return nil, nil
	}
	list, err := h.users.List(ctx)
	if err != nil {
		return nil, err
	}
	probe := &protocol.Protocol{Kind: protocol.KindMaintenance, TaskID: taskID}
	var out []string
	for _, u := range list {
		if !u.Active || u.IsSystemUser {
			continue
		}
		responsible := h.protoResponsible(ctx, probe, u.ID)
		if all, deps := h.rbac.Scope(u.ID, string(u.Role), permFormsRelease); !responsible && !all && len(deps) == 0 {
			continue
		}
		uu := *u
		r := h.asUser(ctx, &uu)
		if (responsible || h.hasPermRec(r, permFormsRelease, "maintenance_task", taskID)) && h.protoSight(r, probe) {
			out = append(out, u.ID)
		}
	}
	return out, nil
}

func (h *Handler) asUser(ctx context.Context, u *users.User) *http.Request {
	r, _ := http.NewRequestWithContext(context.WithValue(ctx, "user", u), http.MethodGet, "/", nil)
	return r
}

func (h *Handler) protoNotifyReleasers(ctx context.Context, ev protoEvent, p *protocol.Protocol) error {
	to, err := h.protoReleasers(ctx, ev.TaskID)
	if err != nil {
		return err
	}
	if to = h.constructionRecipients(ctx, "maintenance_task", ev.TaskID, to); len(to) == 0 {
		return nil
	}
	var title string
	if err := h.db.QueryRow(ctx, `SELECT title FROM maintenance_tasks WHERE id = $1::uuid`, ev.TaskID).Scan(&title); err != nil {
		return err
	}
	var b strings.Builder
	if p != nil && p.State == protocol.StateDraft {
		b.WriteString("🧾 Wartungsprotokoll " + p.Number + " wartet auf Freigabe: „" + title + "“\n/protocols/" + p.ID)
	} else {
		b.WriteString("🧾 Wartung abgeschlossen: „" + title + "“\nAuftrag: /maintenance/tasks/" + ev.TaskID)
	}
	h.systemNotify(ctx, to, b.String())
	return nil
}

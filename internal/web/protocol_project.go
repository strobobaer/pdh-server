package web

// Projektprotokoll und Meilensteinprotokoll (Entwurf 2026-12-15, „Projektprotokoll mit
// Meilensteinfestsetzung“). Projektkopf, Meilensteine, erledigte und offene Aufgaben und
// Vorgänge, Zeiten als Summe, Teilnehmende und Beschlüsse. Sicht wie beim Wochenbericht:
// nur, was die erstellende Person sehen darf (sonst „Auszug“), und beim Öffnen dieselbe
// Prüfung für alle enthaltenen Vorgänge. Die Freigabe setzt die Termine fest.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/protocol"
)

const (
	scopeProject = "project" // protocols.subject_type

	secMilestones = "milestones"
	secTasks      = "tasks"
	secTime       = "time"

	projectTextMax = 4000

	msgMilestonesChanged = protoRefusal("Die Meilensteine haben sich geändert. Bitte den Entwurf neu erzeugen.")
	msgPickProject       = protoRefusal("Bitte ein Projekt wählen, das du sehen darfst.")
)

var projectSections = []reportType{{secMilestones, "Meilensteine", "Meilenstein"},
	{secTasks, "Aufgaben und Vorgänge", "Aufgabe"}, {secTime, "Zeiten (Summe)", "Zeit"}}

// pickSections: die gewählten Abschnitte in fester Reihenfolge; ohne gültige Wahl alle.
func pickSections(want []string) []string {
	var out []string
	for _, s := range projectSections {
		if slices.Contains(want, s.Key) {
			out = append(out, s.Key)
		}
	}
	if len(out) == 0 {
		return typeKeys(projectSections)
	}
	return out
}

// projectSel: Auswahl eines Projektprotokolls. From und To sind Tage in Firmenzeit;
// leer = seit Projektbeginn bzw. bis heute.
type projectSel struct {
	ID                      string
	From, To                time.Time
	Types                   []string
	Participants, Decisions string
}

var projectStatusNames = map[string]string{"planning": "In Planung", "active": "Aktiv", "paused": "Pausiert", "completed": "Abgeschlossen"}

// msSnap: ein Meilenstein, wie er im Entwurf steht. Weicht der Stand bei der Freigabe ab,
// wird nicht festgesetzt.
type msSnap struct {
	ID, Name, Status, Effective, Baseline, Reason string
}

type msQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// msSnapshot: die Meilensteine eines Projekts ohne die entfallenen; lock sperrt die Zeilen.
func msSnapshot(ctx context.Context, q msQuerier, projectID string, lock bool) ([]msSnap, error) {
	sql := `SELECT id::text, name, status, to_char(COALESCE(forecast_date, planned_date), 'YYYY-MM-DD'),
			COALESCE(to_char(baseline_date, 'YYYY-MM-DD'), ''), shift_reason
		FROM project_milestones WHERE project_id = $1::uuid AND status <> 'dropped' ORDER BY id`
	if lock {
		sql += " FOR UPDATE"
	}
	rows, err := q.Query(ctx, sql, projectID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[msSnap])
}

// msSnapshotOf: derselbe Stand wie msSnapshot, aus bereits gelesenen Meilensteinen.
func msSnapshotOf(list []milestoneView) []msSnap {
	out := []msSnap{}
	for _, m := range list {
		if m.Stored != msDropped {
			out = append(out, msSnap{m.ID, m.Name, m.Stored, m.EffectiveISO, m.BaselineISO, m.ShiftReason})
		}
	}
	slices.SortFunc(out, func(a, b msSnap) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func msSnapshotText(list []msSnap) string {
	if len(list) == 0 {
		return "[]"
	}
	b, err := json.Marshal(list)
	if err != nil {
		return ""
	}
	return string(b)
}

// projectDraft: Projektprotokoll im Namen der Person der Anfrage.
func (h *Handler) projectDraft(r *http.Request, sel projectSel) (*protocol.Protocol, error) {
	ctx := r.Context()
	if !isUUIDString(sel.ID) || !h.canViewRec(r, "project", sel.ID) {
		return nil, msgPickProject
	}
	sel.Participants, sel.Decisions = strings.TrimSpace(sel.Participants), strings.TrimSpace(sel.Decisions)
	if len([]rune(sel.Participants)) > projectTextMax || len([]rune(sel.Decisions)) > projectTextMax {
		return nil, protoRefusal("Teilnehmende oder Beschlüsse sind zu lang (höchstens 4000 Zeichen).")
	}
	var name, goal, lead, status, infra, overhaul string
	var start, end *time.Time
	var createdAt time.Time
	err := h.db.QueryRow(ctx, `SELECT p.name, COALESCE(p.description, ''), COALESCE(btrim(u.first_name || ' ' || u.last_name), ''),
			p.status::text, COALESCE(p.infrastructure_id::text, ''), COALESCE(p.overhaul_task_id::text, ''), p.start_date, p.end_date, p.created_at
		FROM projects p LEFT JOIN users u ON u.id = p.responsible_to WHERE p.id = $1::uuid`, sel.ID).
		Scan(&name, &goal, &lead, &status, &infra, &overhaul, &start, &end, &createdAt)
	if err == pgx.ErrNoRows {
		return nil, msgPickProject
	}
	if err != nil {
		return nil, err
	}

	loc := listToday().Location()
	localDay := func(t time.Time) time.Time { y, m, d := t.Date(); return time.Date(y, m, d, 0, 0, 0, 0, loc) }
	from, to := sel.From, sel.To
	if to.IsZero() {
		to = listToday()
	}
	if from.IsZero() {
		from = localDay(createdAt.In(loc))
		if start != nil && localDay(*start).Before(from) {
			from = localDay(*start)
		}
		if from.After(to) {
			from = to
		}
	}
	if to.Before(from) {
		return nil, protoRefusal("Der Zeitraum ist nicht gültig.")
	}
	until := to.AddDate(0, 0, 1)

	sections := pickSections(sel.Types)
	p := &protocol.Protocol{Kind: protocol.KindProject, SubjectType: scopeProject, SubjectID: sel.ID, InfraID: infra}
	if infra != "" && h.constructionSight(r).Locked(infra) {
		p.InfraID = ""
	}
	d := protocol.Data{Fields: map[string]string{}, Tables: map[string]protocol.Table{}}

	// Aufgaben und Vorgänge: auch für die Zeitsumme nötig
	var items []reportItem
	if slices.Contains(sections, secTasks) || slices.Contains(sections, secTime) {
		cond := `r.created_at < $2 AND (r.status::text IN ('open', 'in_progress', 'pending') OR COALESCE(r.resolved_at, r.updated_at) >= $3)`
		list, err := h.workItems(ctx, reportSel{}, "task", ` AND r.project_id = $1::uuid AND `+cond, []any{sel.ID, until, sel.From})
		if err != nil {
			return nil, err
		}
		items = list
		if overhaul != "" {
			list, err = h.workItems(ctx, reportSel{}, "maintenance", ` AND r.id = $1::uuid`, []any{overhaul})
			if err != nil {
				return nil, err
			}
			items = append(items, list...)
		}
		if len(items) > protoMaxRecords {
			return nil, msgReportTooBig
		}
	}
	recs := make([]protocol.Record, len(items))
	for i, it := range items {
		recs[i] = it.rec
	}
	seen, err := h.recordsVisible(r, recs)
	if err != nil {
		return nil, err
	}
	var visible []reportItem
	for i, it := range items {
		if !seen[i] {
			p.Partial = true
			continue
		}
		visible = append(visible, it)
		p.Records = append(p.Records, it.rec)
	}
	if err := h.reportDepts(ctx, p); err != nil {
		return nil, err
	}

	if slices.Contains(sections, secMilestones) {
		if err := h.projectMilestoneData(r, &d, sel.ID); err != nil {
			return nil, err
		}
	}
	if slices.Contains(sections, secTasks) {
		projectWorkData(&d, visible, sel.From, until)
	}
	if slices.Contains(sections, secTime) {
		if err := h.projectTimeData(ctx, &d, sel.ID, visible, sel.From, until); err != nil {
			return nil, err
		}
	}

	runtime := ""
	switch {
	case start != nil && end != nil:
		runtime = start.Format("02.01.2006") + " – " + end.Format("02.01.2006")
	case start != nil:
		runtime = "ab " + start.Format("02.01.2006")
	case end != nil:
		runtime = "bis " + end.Format("02.01.2006")
	}
	state := projectStatusNames[status]
	if state == "" {
		state = status
	}
	title := "Projektprotokoll " + name
	if len(sections) == 1 && sections[0] == secMilestones {
		title = "Meilensteinprotokoll " + name
	}
	p.Title = title + " · " + to.Format("02.01.2006")
	day := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format("2006-01-02")
	}
	maps := map[string]string{
		"title": p.Title, "project": name, "goal": goal, "lead": lead, "runtime": runtime, "state": state,
		"period": from.Format("02.01.2006") + " – " + to.Format("02.01.2006"), "types": strings.Join(sections, ","),
		"von": day(sel.From), "bis": day(sel.To), "participants": sel.Participants, "decisions": sel.Decisions,
		"creator": userFullName(r), "date": time.Now().Format("02.01.2006"),
	}
	for k, v := range maps {
		d.Fields[k] = v
	}
	u := getUser(r)
	h.protoLetterhead(ctx, &d, u.ID, d.Fields["date"])
	p.Data = d
	p.OwnWork = []string{u.ID}
	fy, fm, fd := from.Date()
	ty, tm, td := to.Date()
	pf, pt := time.Date(fy, fm, fd, 0, 0, 0, 0, time.UTC), time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC)
	p.PeriodFrom, p.PeriodTo = &pf, &pt
	return p, nil
}

// projectMilestoneData: Tabelle mit festgesetztem und aktuellem Termin; merkt sich den Stand
// für die Festsetzung bei der Freigabe.
func (h *Handler) projectMilestoneData(r *http.Request, d *protocol.Data, projectID string) error {
	ctx := r.Context()
	list, err := h.milestonesOf(ctx, h.constructionSight(r), projectID)
	if err != nil {
		return err
	}
	d.Fields["has_milestones"] = "1"
	// Prüfstand aus demselben Lesen wie die Tabelle
	d.Fields["ms_snapshot"] = msSnapshotText(msSnapshotOf(list))
	table := protocol.Table{Empty: "Keine Meilensteine."}
	phase := ""
	for _, m := range list {
		if m.Phase != phase {
			phase = m.Phase
			table.Rows = append(table.Rows, protocol.Row{Group: dashIfEmpty(phase)})
		}
		current := m.EffectiveISO
		if m.State == msReached && m.ReachedISO != "" {
			current = m.ReachedISO
		}
		baseline, delta := "–", "–"
		if m.BaselineISO != "" {
			baseline, delta = isoToDE(m.BaselineISO), "0 Tage"
			if n := msDayDiff(m.BaselineISO, current); n != 0 {
				delta = msDelta(n, "de")
			}
		}
		row := protocol.Row{Muted: m.State == msDropped, Cells: map[string]string{"name": m.Name, "baseline": baseline,
			"current": isoToDE(current), "delta": delta, "status": m.StateLabel, "who": m.ResponsibleName}}
		if m.State == msMissed {
			row.Tone = "bad"
		}
		if m.ShiftReason != "" {
			row.Sub = "Grund der Verschiebung: " + m.ShiftReason
		}
		table.Rows = append(table.Rows, row)
	}
	d.Tables["milestones"] = table
	return nil
}

// projectWorkData: erledigt im Zeitraum (from leer = seit Beginn) und am Ende noch offen.
func projectWorkData(d *protocol.Data, items []reportItem, from, until time.Time) {
	done := protocol.Table{Empty: "Nichts erledigt in diesem Zeitraum."}
	open := protocol.Table{Empty: "Nichts offen."}
	for _, it := range items {
		row := protocol.Row{Cells: map[string]string{"number": it.number, "title": it.title, "status": reportStatus(it.status), "who": it.who}}
		if it.done == nil || !it.done.Before(until) {
			open.Rows = append(open.Rows, row)
		} else if from.IsZero() || !it.done.Before(from) {
			done.Rows = append(done.Rows, row)
		}
	}
	d.Fields["has_tasks"] = "1"
	d.Tables["done"], d.Tables["open"] = done, open
}

// projectTimeData: beendete, bestätigte Buchungen auf das Projekt und die enthaltenen
// Vorgänge, als Summe je Ziel – ohne Personen.
func (h *Handler) projectTimeData(ctx context.Context, d *protocol.Data, projectID string, items []reportItem, from, until time.Time) error {
	var t budgetTargets
	t.add(projectID, "project", projectID, "")
	for _, it := range items {
		switch it.typ {
		case "task":
			t.add(projectID, "task", it.rec.ID, "")
		case "maintenance":
			t.add(projectID, "maintenance", it.rec.ID, "")
		}
	}
	if from.IsZero() {
		from = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	rows, err := h.db.Query(ctx, `SELECT te.ref_type::text, COALESCE(sum(te.duration_min), 0)::int `+budgetTimeFrom()+`
			AND te.started_at >= $5 AND te.started_at < $6 GROUP BY te.ref_type::text`,
		t.projects, t.kinds, t.refs, workLocation.String(), from, until)
	if err != nil {
		return err
	}
	sums := map[string]int{}
	var kind string
	var minutes int
	if _, err := pgx.ForEachRow(rows, []any{&kind, &minutes}, func() error {
		sums[kind] = minutes
		return nil
	}); err != nil {
		return err
	}
	table := protocol.Table{Empty: "Keine Zeiten gebucht."}
	total := 0
	for _, k := range [][2]string{{"project", "Projekt direkt"}, {"task", "Aufgaben"}, {"maintenance", "Wartung"}} {
		if n := sums[k[0]]; n > 0 {
			total += n
			table.Rows = append(table.Rows, protocol.Row{Cells: map[string]string{"what": k[1], "duration": durationText(n)}})
		}
	}
	if total > 0 {
		table.Rows = append(table.Rows, protocol.Row{Sum: true, Cells: map[string]string{"what": "Summe", "duration": durationText(total)}})
	}
	d.Fields["has_time"] = "1"
	d.Tables["times"] = table
	return nil
}

// projectSelOf: Auswahl eines vorhandenen Protokolls (neu erzeugen, neue Fassung).
func projectSelOf(p *protocol.Protocol) projectSel {
	loc := listToday().Location()
	day := func(s string) time.Time {
		t, _ := time.ParseInLocation("2006-01-02", s, loc)
		return t
	}
	f := p.Data.Fields
	return projectSel{ID: p.SubjectID, From: day(f["von"]), To: day(f["bis"]), Types: strings.Split(f["types"], ","),
		Participants: f["participants"], Decisions: f["decisions"]}
}

// projectExists: gibt es das Projekt des Protokolls noch? Bei einem Fehler verweigert der
// Aufrufer – „unbekannt“ ist nicht „gelöscht“.
func (h *Handler) projectExists(ctx context.Context, id string) (bool, error) {
	var ok bool
	if !isUUIDString(id) || h.db == nil {
		return false, nil
	}
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`, id).Scan(&ok); err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("projekt prüfen")
		return false, err
	}
	return ok, nil
}

// msFix setzt in der Freigabe-Transaktion die Termine fest und liefert die neu
// festgesetzten Meilensteine für die Historie.
func msFix(ctx context.Context, tx pgx.Tx, p *protocol.Protocol, number string) ([]msSnap, error) {
	want, has := p.Data.Fields["ms_snapshot"]
	if p.Kind != protocol.KindProject || !has {
		return nil, nil
	}
	now, err := msSnapshot(ctx, tx, p.SubjectID, true)
	if err != nil {
		return nil, err
	}
	if msSnapshotText(now) != want {
		return nil, msgMilestonesChanged
	}
	// nur die geprüften: ein eben angelegter Meilenstein steht nicht im Protokoll
	ids := make([]string, len(now))
	for i, m := range now {
		ids[i] = m.ID
	}
	if _, err := tx.Exec(ctx, `UPDATE project_milestones SET baseline_date = COALESCE(forecast_date, planned_date),
			baseline_protocol = $2, shift_reason = '', updated_at = now()
		WHERE project_id = $1::uuid AND id = ANY($3::uuid[])`, p.SubjectID, number, ids); err != nil {
		return nil, err
	}
	var changed []msSnap
	for _, m := range now {
		if m.Baseline != m.Effective {
			changed = append(changed, m)
		}
	}
	return changed, nil
}

func (h *Handler) msFixHistory(ctx context.Context, projectID, number, actor string, changed []msSnap) {
	for _, m := range changed {
		if err := msHistory(ctx, h.db, projectID, m.ID, fmt.Sprintf("„%s“: Termin %s festgesetzt (%s)", m.Name, isoToDE(m.Effective), number),
			"baseline", m.Baseline, m.Effective, actor); err != nil {
			componentLog("projekte").Error().Err(err).Str("projekt", projectID).Msg("verlauf: termin festgesetzt")
		}
	}
}

// ProtocolTexts: POST /protocols/{id}/texts – Teilnehmende und Beschlüsse eines Entwurfs.
func (h *Handler) ProtocolTexts(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if h.mirrorGate(w, r) {
		return
	}
	err := h.saveProtocolTexts(r, id, r.PostFormValue("participants"), r.PostFormValue("decisions"))
	if err != nil {
		h.protocolDetail(w, r, id, h.protoMessage(r, err))
		return
	}
	http.Redirect(w, r, "/protocols/"+id+"?ok=saved#proto-texts", http.StatusSeeOther)
}

func (h *Handler) saveProtocolTexts(r *http.Request, id, participants, decisions string) error {
	ctx := r.Context()
	p, err := h.protoLoad(r, id)
	if err != nil {
		return err
	}
	if p.Kind != protocol.KindProject || p.State != protocol.StateDraft {
		return protoRefusal("Teilnehmende und Beschlüsse lassen sich nur beim Entwurf eines Projektprotokolls ändern.")
	}
	if !h.protoCanCreate(r, p) {
		return protoRefusal("Dir fehlt das Recht, dieses Protokoll zu ändern.")
	}
	participants = strings.TrimSpace(strings.ReplaceAll(participants, "\r\n", "\n"))
	decisions = strings.TrimSpace(strings.ReplaceAll(decisions, "\r\n", "\n"))
	if len([]rune(participants)) > projectTextMax || len([]rune(decisions)) > projectTextMax {
		return protoRefusal("Teilnehmende oder Beschlüsse sind zu lang (höchstens 4000 Zeichen).")
	}
	p.Data.Fields["participants"], p.Data.Fields["decisions"] = participants, decisions
	data, err := json.Marshal(p.Data)
	if err != nil {
		return err
	}
	// generated_at ändert sich mit: eine Freigabe nach altem Stand wird abgewiesen
	tag, err := h.db.Exec(ctx, `UPDATE protocols SET data = $3::jsonb, generated_at = now(), updated_at = now()
		WHERE id = $1::uuid AND state = 'draft' AND generated_at = $2`, p.ID, p.GeneratedAt, string(data))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return protoRefusal("Das Protokoll wurde inzwischen geändert. Bitte neu laden.")
	}
	return nil
}

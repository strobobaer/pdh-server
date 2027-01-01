package web

// Datensammeln für die Protokolle: aus Auftrag bzw. Zeitbuchungen entsteht ein
// protocol.Protocol mit Daten für die Vorlage.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// protoRefusal: Ablehnung mit Text für die Anwender.
type protoRefusal string

func (e protoRefusal) Error() string { return string(e) }

const msgExecutorUnknown = "Ausführende Person nicht erfasst"

// protoLetterhead: Firmenkopf und Fuß, wie im Wartungsprotokoll.
func (h *Handler) protoLetterhead(ctx context.Context, d *protocol.Data, contactUser, dateText string) {
	company, address, legal := h.branding().AppName, "", ""
	if cp := h.company(ctx); cp.Name != "" {
		company, address, legal = cp.Name, companyAddressLine(cp), companyLegalLine(cp)
	}
	l1, l2 := maintFooterLines(&maintProtocol{Company: company, Legal: legal, Contact: contactLine(h.contactPersonFor(ctx, contactUser))}, time.Now())
	d.Fields["company_line"] = joinDot(company, dateText)
	d.Fields["company_address"] = address
	d.Fields["created_line"], d.Fields["legal_line"] = l1, l2
	if logo := h.exportLogoFile(); logo != "" {
		d.Images = map[string]string{"logo": logo}
	}
}

// maintOwnWork: wer an diesem Auftrag gearbeitet hat – abgeschlossen, Zeit gebucht,
// Checklistenpunkte abgehakt oder Maßnahmen geschrieben.
func (h *Handler) maintOwnWork(ctx context.Context, taskID string) (completedBy string, ids []string, err error) {
	rows, err := h.db.Query(ctx, `
		SELECT 'done', completed_by::text FROM maintenance_tasks WHERE id = $1::uuid AND completed_by IS NOT NULL
		UNION SELECT 'work', user_id::text FROM time_entries WHERE ref_type = 'maintenance' AND ref_id = $1::uuid
		UNION SELECT 'work', checked_by::text FROM maintenance_task_steps WHERE task_id = $1::uuid AND checked_by IS NOT NULL
		UNION SELECT 'work', created_by::text FROM maintenance_task_actions WHERE task_id = $1::uuid AND created_by IS NOT NULL`, taskID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, id string
		if err := rows.Scan(&kind, &id); err != nil {
			return "", nil, err
		}
		if kind == "done" {
			completedBy = id
		}
		if !slices.Contains(ids, id) && id != pdhSystemUserID {
			ids = append(ids, id)
		}
	}
	return completedBy, ids, rows.Err()
}

// maintDraft: Daten eines Wartungsprotokolls zum abgeschlossenen Auftrag.
func (h *Handler) maintDraft(ctx context.Context, taskID string) (*protocol.Protocol, *maintProtocol, error) {
	var done bool
	if err := h.db.QueryRow(ctx, `SELECT status::text = 'done' AND completed_at IS NOT NULL FROM maintenance_tasks WHERE id = $1::uuid`, taskID).Scan(&done); err != nil {
		return nil, nil, err
	}
	if !done {
		return nil, nil, protoRefusal("Der Wartungsauftrag ist noch nicht abgeschlossen.")
	}
	completedBy, own, err := h.maintOwnWork(ctx, taskID)
	if err != nil {
		return nil, nil, err
	}
	m, err := h.loadMaintProtocol(ctx, taskID, completedBy)
	if err != nil {
		return nil, nil, err
	}
	executor, participants := m.Executor, m.Participants
	if executor == "" {
		// früher abgeschlossen: wer nachweislich daran gearbeitet hat
		var names []string
		if len(own) > 0 {
			_ = h.db.QueryRow(ctx, `SELECT array_agg(TRIM(first_name || ' ' || last_name) ORDER BY last_name, first_name)
				FROM users WHERE id = ANY($1::uuid[]) AND NOT is_system_user`, own).Scan(&names)
		}
		executor, participants = strings.Join(names, ", "), nil
		if executor == "" {
			executor = msgExecutorUnknown
		}
	}
	sessions, err := h.maintSessionsTable(ctx, taskID)
	if err != nil {
		return nil, nil, err
	}
	d := protocol.Data{Fields: map[string]string{
		"title": m.Title, "number": h.recordNumber(ctx, "maintenance_task", taskID), "infra": m.InfraPath, "plan": m.PlanName, "type": m.TypeLabel,
		"due": m.DueDate.Format("02.01.2006"), "completed": m.CompletedAt.Format("02.01.2006, 15:04 Uhr"),
		"executor": executor, "participants": strings.Join(participants, ", "), "notes": strings.TrimSpace(m.Notes),
		"date": m.CompletedAt.Format("02.01.2006"),
	}, Tables: map[string]protocol.Table{
		"checklist": maintChecklistTable(m),
		"actions":   maintActionTable(m),
		"parts":     maintPartsTable(m),
	}}
	if len(sessions.Rows) > 0 {
		d.Tables[document.SessionsSource] = sessions
	}
	if m.DurationMin > 0 {
		d.Fields["duration"] = fmt.Sprintf("%d:%02d h", m.DurationMin/60, m.DurationMin%60)
	}
	h.protoLetterhead(ctx, &d, completedBy, d.Fields["date"])
	y, mo, day := m.CompletedAt.Date()
	date := time.Date(y, mo, day, 0, 0, 0, 0, time.UTC)
	return &protocol.Protocol{Kind: protocol.KindMaintenance, Title: m.Title, TaskID: taskID, InfraID: m.InfraID,
		PeriodFrom: &date, PeriodTo: &date, Data: d, OwnWork: own, Persons: own}, m, nil
}

func maintChecklistTable(m *maintProtocol) protocol.Table {
	t := protocol.Table{Empty: "Für diesen Auftrag wurden keine Checklistenpunkte erfasst."}
	lists := map[string]bool{}
	for _, it := range m.Checklist {
		lists[it.GroupName()] = true
	}
	prev := ""
	for n, it := range m.Checklist {
		if (len(lists) > 1 || it.StationName != "") && it.GroupName() != prev {
			prev = it.GroupName()
			t.Rows = append(t.Rows, protocol.Row{Group: prev})
		}
		result, rating, tone := "", "", ""
		var spec []string
		switch it.ItemType {
		case "checkbox":
			result, rating, tone = "nicht erledigt", "offen", "bad"
			if it.Done {
				result, rating, tone = "erledigt", "i. O.", "ok"
			}
		case "number":
			result = strings.TrimSpace(it.Value + " " + it.Unit)
			if it.Value == "" {
				result = "–"
			}
			if it.InRange != nil {
				rating, tone = "außerhalb", "bad"
				if *it.InRange {
					rating, tone = "im Bereich", "ok"
				}
			}
			if it.TargetValue != nil {
				spec = append(spec, "Soll "+fmtMeasure(*it.TargetValue))
			}
			if it.MinValue != nil || it.MaxValue != nil {
				lo, hi := "…", "…"
				if it.MinValue != nil {
					lo = fmtMeasure(*it.MinValue)
				}
				if it.MaxValue != nil {
					hi = fmtMeasure(*it.MaxValue)
				}
				spec = append(spec, lo+" – "+hi+" "+it.Unit)
			}
		default:
			result = it.Value
			if result == "" {
				result = "–"
			}
		}
		label := it.Label
		if it.CheckedBy != "" && it.CheckedAt != nil {
			label += "\n" + it.CheckedBy + ", " + it.CheckedAt.Local().Format("02.01. 15:04")
		}
		row := protocol.Row{Tone: tone, Cells: map[string]string{"nr": strconv.Itoa(n + 1), "label": label,
			"result": result, "spec": strings.Join(spec, "\n"), "rating": rating}}
		for _, img := range it.DocImages {
			if p := uploadPath(img.URL); p != "" {
				row.Photos = append(row.Photos, p)
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func maintActionTable(m *maintProtocol) protocol.Table {
	var t protocol.Table
	for _, a := range m.Actions {
		t.Rows = append(t.Rows, protocol.Row{Cells: map[string]string{"text": "• " + a.Text}, Sub: a.Meta})
	}
	return t
}

func maintPartsTable(m *maintProtocol) protocol.Table {
	t := protocol.Table{Empty: "Keine Ersatzteile verwendet."}
	for _, l := range m.Parts {
		t.Rows = append(t.Rows, protocol.Row{Cells: map[string]string{"name": l.Text,
			"qty": strings.TrimRight(strings.TrimRight(l.Meta, "0"), ".") + " Stk."}})
	}
	return t
}

// ── Zeitprotokoll ────────────────────────────────────────────

// timeSel: Auswahl eines Zeitprotokolls. From und To sind Tage in Firmenzeit.
type timeSel struct {
	Subject string // person, group, department
	ID      string
	From    time.Time
	To      time.Time
}

const protoMaxEntries = 3000

var timeSubjects = map[string]string{
	"person":     `SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid`,
	"group":      `SELECT name FROM user_groups WHERE id = $1::uuid`,
	"department": `SELECT name FROM departments WHERE id = $1::uuid`,
}

// timeDraft: Zeitprotokoll im Namen der Person der Anfrage – nur Zeiten, die sie
// sehen darf. Ohne Buchungen gibt es kein Protokoll (errProtoEmpty).
func (h *Handler) timeDraft(r *http.Request, sel timeSel) (*protocol.Protocol, error) {
	ctx := r.Context()
	nameSQL, ok := timeSubjects[sel.Subject]
	if !ok || !isUUIDString(sel.ID) {
		return nil, protoRefusal("Bitte Person, Gruppe oder Abteilung wählen.")
	}
	if sel.From.IsZero() || sel.To.Before(sel.From) || sel.To.Sub(sel.From) > timeMaxDays*24*time.Hour {
		return nil, protoRefusal("Bitte einen Zeitraum von höchstens einem Jahr wählen.")
	}
	var subject string
	if err := h.db.QueryRow(ctx, nameSQL, sel.ID).Scan(&subject); err != nil {
		if err == pgx.ErrNoRows {
			return nil, protoRefusal("Bitte Person, Gruppe oder Abteilung wählen.")
		}
		return nil, err
	}
	f := timeFilter{from: sel.From, to: sel.To}
	switch sel.Subject {
	case "person":
		f.person = sel.ID
	case "group":
		f.team = sel.ID
	case "department":
		f.dept = sel.ID
	}
	if err := h.timeScope(r, &f); err != nil {
		return nil, err
	}
	list, err := h.loadTimeList(ctx, f, protoMaxEntries+1)
	if err != nil {
		return nil, err
	}
	if len(list) > protoMaxEntries {
		return nil, protoRefusal("Zu viele Buchungen. Bitte einen kürzeren Zeitraum oder eine kleinere Auswahl wählen.")
	}
	// Gibt es im Zeitraum Buchungen, die diese Person nicht sieht? Dann „Auszug“.
	// (Ohne sichtbare: entweder gibt es keine, oder sie darf sie nicht sehen.)
	all := f
	all.viewAll, all.sight = true, nil
	args := []any{all.from, all.to.AddDate(0, 0, 1)}
	where := all.listWhere(&args)
	var total int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM time_entries te JOIN users u ON u.id = te.user_id WHERE `+
		strings.Join(where, " AND "), args...).Scan(&total); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		if total > 0 {
			return nil, errProtoHidden
		}
		return nil, errProtoEmpty
	}

	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i].e, list[j].e
		if a.UserName != b.UserName {
			return strings.ToLower(a.UserName) < strings.ToLower(b.UserName)
		}
		if a.UserID != b.UserID {
			return a.UserID < b.UserID
		}
		return a.StartedAt.Before(b.StartedAt)
	})
	paths := infraPathByID(h.infraTreeFor(r))
	p := &protocol.Protocol{Kind: protocol.KindTime, SubjectType: sel.Subject, SubjectID: sel.ID, Partial: total > len(list)}
	table := protocol.Table{Empty: "Keine Buchungen."}
	depts := map[string][]string{}
	seenGroups := map[string]bool{}
	sum, daySum, userSum := 0, 0, 0
	running, pending := false, false
	for i, row := range list {
		e := row.e
		start := e.StartedAt.In(time.Local)
		day := start.Format("02.01.2006")
		if i == 0 || list[i-1].e.UserID != e.UserID {
			table.Rows = append(table.Rows, protocol.Row{Group: e.UserName})
			p.Persons = append(p.Persons, e.UserID)
		}
		infra := ""
		if e.InfrastructureID != nil {
			infra = *e.InfrastructureID
		}
		p.Entries = append(p.Entries, protocol.Entry{ID: e.ID, UserID: e.UserID, InfraID: infra, RefType: string(e.RefType), RefID: e.RefID})

		key := "u:" + e.UserID
		if infra != "" {
			key = "i:" + infra
		}
		group, known := depts[key]
		if !known {
			g, ok := h.timeEntryDepts(ctx, timeEntryCur{UserID: e.UserID, InfraID: infra})
			if !ok {
				return nil, fmt.Errorf("abteilung der buchung %s nicht ladbar", e.ID)
			}
			sort.Strings(g)
			group, depts[key] = g, g
		}
		if len(group) > 0 && !seenGroups[strings.Join(group, ",")] {
			seenGroups[strings.Join(group, ",")] = true
			p.DeptGroups = append(p.DeptGroups, group)
		}

		end, duration, ref := "läuft", "", e.DisplayTitle()
		minutes := 0
		if e.EndedAt == nil {
			running = true
		} else {
			t := e.EndedAt.In(time.Local)
			end = t.Format("15:04")
			if t.Format("02.01.2006") != day {
				end = t.Format("15:04 (02.01.)")
			}
			if e.DurationMin != nil {
				minutes = *e.DurationMin
				duration = durationText(minutes)
			}
		}
		if e.Pending {
			pending = true
			ref = "unbestätigt · " + ref
			minutes = 0
		}
		path := paths[infra]
		if path == "" {
			path = e.InfraName
		}
		table.Rows = append(table.Rows, protocol.Row{Muted: e.Pending, Cells: map[string]string{
			"date": start.Format("02.01."), "start": start.Format("15:04"), "end": end, "duration": duration,
			"type": timeEntryTypeLabel(e), "ref": ref, "infra": path}})
		daySum += minutes
		userSum += minutes
		sum += minutes

		last := i == len(list)-1 || list[i+1].e.UserID != e.UserID
		if last || list[i+1].e.StartedAt.In(time.Local).Format("02.01.2006") != day {
			table.Rows = append(table.Rows, protocol.Row{Sum: true, Cells: map[string]string{"duration": durationText(daySum), "ref": "Summe " + day}})
			daySum = 0
		}
		if last {
			table.Rows = append(table.Rows, protocol.Row{Sum: true, Cells: map[string]string{"duration": durationText(userSum), "ref": "Summe " + e.UserName}})
			userSum = 0
		}
	}
	period := sel.From.Format("02.01.2006")
	if !sel.To.Equal(sel.From) {
		period += " – " + sel.To.Format("02.01.2006")
	}
	u := getUser(r)
	p.Title = "Zeiten " + subject + " · " + period
	d := protocol.Data{Fields: map[string]string{
		"title": p.Title, "period": period, "subject": subject, "total": durationText(sum),
		"creator": strings.TrimSpace(u.FirstName + " " + u.LastName), "date": time.Now().Format("02.01.2006"),
	}, Tables: map[string]protocol.Table{"times": table}}
	if pending {
		d.Fields["unconfirmed_note"] = "Unbestätigte Buchungen sind gekennzeichnet und zählen nicht in die Summen."
	}
	if running {
		d.Fields["running"] = "1"
	}
	h.protoLetterhead(ctx, &d, u.ID, d.Fields["date"])
	p.Data = d
	p.OwnWork = p.Persons
	fy, fm, fd := sel.From.Date()
	ty, tm, td := sel.To.Date()
	from, to := time.Date(fy, fm, fd, 0, 0, 0, 0, time.UTC), time.Date(ty, tm, td, 0, 0, 0, 0, time.UTC)
	p.PeriodFrom, p.PeriodTo = &from, &to
	return p, nil
}

const (
	errProtoEmpty  = protoRefusal("Im Zeitraum gibt es keine Buchungen.")
	errProtoHidden = protoRefusal("Im Zeitraum gibt es nur Buchungen, die nicht gesehen werden dürfen.")
)

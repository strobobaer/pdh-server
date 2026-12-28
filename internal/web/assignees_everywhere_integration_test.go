//go:build integration

// Zuständige Paket 3: Leitstand, Teams, Outlook, Kalender-Kachel, Antworten per E-Mail und
// Vorgangsplanung meinen jede zuständige Person, nicht nur die Hauptperson.
package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/assignees"
	"pdh/internal/modules/protocol"
)

func TestBoardEveryAssignee(t *testing.T) {
	e := newAsgMore(t)
	home := e.dept("AsgL ")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, e.bert, home)
	e.exec(`UPDATE users SET department_id = NULL WHERE id IN ($1::uuid, $2::uuid)`, e.anna, e.clara)
	group := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "AsgL "+e.sfx)
	e.exec(`INSERT INTO user_group_members (group_id, user_id) VALUES ($1::uuid, $2::uuid)`, group, e.bert)

	ticket := e.ticket("", "", "")
	fault := e.id(`INSERT INTO faults (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Zuständige "+e.sfx, e.other)
	task := e.id(`INSERT INTO tasks (title, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "Zuständige "+e.sfx, e.other)
	refs := map[string][2]string{"ticket": {assignees.Ticket, ticket}, "fault": {assignees.Fault, fault}, "task": {assignees.Task, task},
		"maintenance": {assignees.Maintenance, e.task}, "project": {assignees.Project, e.project}}
	boards := map[string]*leitstand{"Abteilung": {Slug: "a", DepartmentID: home}, "Gruppe": {Slug: "g", GroupID: group}}
	for _, r := range refs {
		e.set(r[0], r[1], e.anna, e.clara)
	}
	for name, b := range boards {
		got := e.h.boardAllowedIDs(e.ctx, b)
		for kind, r := range refs {
			if got[kind][r[1]] {
				t.Errorf("%s: %s ohne Person des Bereichs sichtbar", name, kind)
			}
		}
	}
	for _, r := range refs {
		e.set(r[0], r[1], e.anna, e.bert)
	}
	for name, b := range boards {
		got := e.h.boardAllowedIDs(e.ctx, b)
		for kind, r := range refs {
			if !got[kind][r[1]] {
				t.Errorf("%s: %s fehlt, obwohl eine weitere zuständige Person dazugehört", name, kind)
			}
		}
	}

	// Teams-Hinweis an alle, die Hauptperson zuerst
	for kind, r := range refs {
		ids, err := e.h.globalBoardAssignees(e.ctx, kind, r[1])
		if err != nil || strings.Join(ids, ",") != e.anna+","+e.bert {
			t.Errorf("Teams %s: %v %v", kind, ids, err)
		}
	}
	if _, err := e.h.globalBoardAssignees(e.ctx, "nix", ticket); err == nil {
		t.Error("unbekannte Art ohne Fehler")
	}

	// Antwort per E-Mail: alle außer dem Verfasser
	e.h.mailinNotifyReply(e.ctx, "ticket", ticket, e.anna)
	if !strings.Contains(e.chat(e.bert), "Antwort per E-Mail") || strings.Contains(e.chat(e.anna), "Antwort per E-Mail") {
		t.Errorf("Antwort per E-Mail: Bert %q, Anna %q", e.chat(e.bert), e.chat(e.anna))
	}
}

func TestVisitsForEveryAssignee(t *testing.T) {
	f := newCVFx(t)
	ctx := context.Background()
	zwei := f.second("Bea")
	plan := f.mk("JV", f.infraA, time.Now().AddDate(0, 0, 25), &f.person, nil, nil)
	v := f.visits(plan)[0]
	f.exec(`UPDATE maintenance_visits SET day = CURRENT_DATE + 3 WHERE id = $1::uuid`, v.ID)
	f.people(assignees.Visit, v.ID, f.person, zwei)

	sources, err := f.h.microsoftCalendarSources(ctx, zwei, microsoftCalendarPreferences{Maintenance: true})
	f.must(err)
	n := 0
	for _, s := range sources {
		if s.ID == v.ID {
			n++
		}
	}
	if n != 1 {
		t.Errorf("Outlook der weiteren Person: Termin %d-mal", n)
	}

	data, err := loadMyCalendar(f.h, ctx, zwei, WidgetInstance{}, func(p string) bool { return p == "maintenance.view" })
	f.must(err)
	n = 0
	for _, d := range data.([]calWidgetDay) {
		for _, it := range d.Items {
			if strings.Contains(it.Title, "JV "+f.sfx) {
				n++
			}
		}
	}
	if n != 1 {
		t.Errorf("Kachel „Mein Kalender“ der weiteren Person: Termin %d-mal", n)
	}

	// Vorgangsplanung: Termin und Auftrag nennen „+1“ und zählen bei beiden Personen
	day := time.Now().AddDate(0, 0, 3)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	f.taskOf("JA", day.Add(10*time.Hour), f.person, zwei)
	items, err := f.h.planItems(ctx, reportSel{Kind: protocol.KindPlanning, Scope: scopeInfra, ID: f.infraA, From: day, To: day},
		pickTypes(protocol.KindPlanning, []string{"maintenance"}))
	f.must(err)
	var mine []reportItem
	for _, it := range items {
		if strings.Contains(it.title, f.sfx) {
			mine = append(mine, it)
			if len(it.people) != 2 || it.people[1].ID != zwei || !strings.HasSuffix(it.who, " +1") || !it.assigned {
				t.Errorf("Zuständige in der Planung: %+v", it)
			}
		}
	}
	if len(mine) != 2 {
		t.Fatalf("Planung: %d Einträge, erwartet Termin und Auftrag", len(mine))
	}
	d := protocol.Data{Fields: map[string]string{"period": day.Format("02.01.2006") + " – " + day.Format("02.01.2006")}, Tables: map[string]protocol.Table{}}
	planData(&d, mine, map[string]string{}, time.Now())
	rows := d.Tables["persons"].Rows
	if len(rows) != 2 || rows[0].Cells["count"] != "2" || rows[1].Cells["count"] != "2" {
		t.Errorf("Stunden je Person: %+v", rows)
	}
}

// Ohne Anlage zählt für den Bericht einer Abteilung jede zuständige Person.
func TestReportScopeEveryAssignee(t *testing.T) {
	e := newAsgMore(t)
	home := e.dept("AsgB ")
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, e.bert, home)
	ticket := e.ticket("", "", "")
	find := func() bool {
		items, err := e.h.workItems(e.ctx, reportSel{Kind: protocol.KindWeek, Scope: scopeDepartment, ID: home}, "ticket", "", nil)
		e.must(err)
		for _, it := range items {
			if it.rec.ID == ticket {
				return true
			}
		}
		return false
	}
	e.set(assignees.Ticket, ticket, e.anna)
	if find() {
		t.Error("Ticket ohne Person der Abteilung im Bericht")
	}
	e.set(assignees.Ticket, ticket, e.anna, e.bert)
	if !find() {
		t.Error("Ticket fehlt, obwohl eine weitere zuständige Person zur Abteilung gehört")
	}
}

package web

import (
	"context"
	"os"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// 0.82.174: „Erledigt“ und „Archiv“ sehen aus wie die offene Liste, gerade gelöste
// Tickets und Störungen bleiben 24 Stunden in der offenen Liste und im Baum, und
// Erledigtes ist grün hinterlegt (Klasse is-done, Farbton --done-tint).

func (f *chipFx) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.h.db.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *chipFx) render(name string, data any) string {
	f.t.Helper()
	tmpl, err := f.h.tmpl.Clone()
	if err != nil {
		f.t.Fatal(err)
	}
	var b strings.Builder
	if err := tmpl.ExecuteTemplate(&b, name, data); err != nil {
		f.t.Fatal(err)
	}
	return b.String()
}

func itemByID(cards []workCard, id string) *workCard {
	for i := range cards {
		if cards[i].ID == id {
			return &cards[i]
		}
	}
	return nil
}

func treeLeafByID(n *treeNode, id string) treeLeaf {
	for _, l := range n.Leaves {
		if l.ID == id {
			return l
		}
	}
	return treeLeaf{}
}

func TestRecentlySolvedStaysInOpenList(t *testing.T) {
	f := newChipFx(t)
	f.exec(`UPDATE tickets SET resolved_at = now() - interval '23 hours' WHERE id = $1::uuid`, f.done)
	for _, newFrame := range []bool{false, true} {
		a := f.area("open", newFrame)
		c := itemByID(a.Items, f.done)
		if c == nil || !c.Done || c.StatusLabel != "Gelöst" || c.Overdue || c.New {
			t.Fatalf("neuer Rahmen %v: gelöst fehlt in der offenen Liste: %+v", newFrame, c)
		}
		if itemByID(a.Items, f.archived) != nil {
			t.Error("Archiviertes gehört nicht in die offene Liste")
		}
		if a.OpenCount != 1 || a.OverdueCount != 0 {
			t.Errorf("Zähler: offen %d, überfällig %d", a.OpenCount, a.OverdueCount)
		}
		for _, chip := range a.Chips {
			if chip.Key == "open" && chip.Count != 1 {
				t.Errorf("Chip „Alle offenen“: %d", chip.Count)
			}
		}
		for _, row := range a.InfraTree {
			if row.ID == f.infra && row.Subtree != 1 {
				t.Errorf("Anlagenbaum der klassischen Liste zählt %d", row.Subtree)
			}
		}
		row := f.render("wa-row", map[string]any{"C": *c, "K": a.Kind, "T": newFrame})
		if !strings.Contains(row, "is-done") || !strings.Contains(row, "Gelöst") {
			t.Errorf("Zeile nicht als gelöst gekennzeichnet:\n%s", row)
		}
		for _, not := range []string{"data-rx-done", "rx-more"} {
			if strings.Contains(row, not) {
				t.Errorf("gelöste Zeile mit %q", not)
			}
		}
	}
	// Nur „Alle offenen“ und „Meine“, nicht die Status-Chips.
	if itemByID(f.area("s:open", false).Items, f.done) != nil {
		t.Error("Chip „Offen“ zeigt Gelöstes")
	}
	// Prioritätsfilter gilt auch für die gelösten.
	req := f.req("open")
	q := req.URL.Query()
	q.Set("prio", "high")
	req.URL.RawQuery = q.Encode()
	if a := f.h.buildWorkAreaFrame(req, workKinds["ticket"], "", false); itemByID(a.Items, f.done) != nil {
		t.Error("Filter „hoch“ zeigt ein mittleres gelöstes Ticket")
	}

	// Im Baum unter der Anlage, grün, ohne mitzuzählen.
	a := f.area("open", true)
	b := BaseData{NewFrame: true}
	v := f.h.workTreeFor(f.req("open"), &b, workKinds["ticket"], workSel{}, workSel{}, &a)
	n := findLeaf(v.Nodes, f.done)
	if n == nil || n.ID != f.infra {
		t.Fatalf("gelöster Vorgang fehlt im Baum: %+v", v.Nodes)
	}
	if n.Count != 1 || v.Total != 1 {
		t.Errorf("Baum zählt Gelöstes mit: Knoten %d, gesamt %d", n.Count, v.Total)
	}
	leaf := treeLeafByID(n, f.done)
	if !leaf.Done || leaf.StatusLabel != "Gelöst" || strings.Contains(leaf.Note, "fällig") {
		t.Errorf("Blatt: %+v", leaf)
	}
	if html := f.render("work-tree-leaf", leaf); !strings.Contains(html, "is-done") {
		t.Errorf("Blatt ohne is-done: %s", html)
	}

	// Eine Anlage, an der nur noch Gelöstes hängt, bleibt im Baum (Zahl 0).
	f.exec(`UPDATE tickets SET status = 'resolved', resolved_at = now() - interval '1 hour' WHERE id = $1::uuid`, f.open)
	a = f.area("open", true)
	v = f.h.workTreeFor(f.req("open"), &b, workKinds["ticket"], workSel{}, workSel{}, &a)
	if n := findLeaf(v.Nodes, f.open); n == nil || n.Count != 0 || v.Total != 0 || a.OpenCount != 0 {
		t.Errorf("nur Gelöstes: %+v, gesamt %d, offen %d", n, v.Total, a.OpenCount)
	}

	// Nach 24 Stunden verschwindet es.
	f.exec(`UPDATE tickets SET resolved_at = now() - interval '25 hours' WHERE id = ANY($1::uuid[])`, []string{f.open, f.done})
	if a := f.area("open", false); itemByID(a.Items, f.done) != nil || itemByID(a.Items, f.open) != nil {
		t.Error("nach 24 Stunden noch in der offenen Liste")
	}
}

func TestRecentlySolvedFaultStays(t *testing.T) {
	f := newChipFx(t)
	var id string
	if err := f.h.db.QueryRow(f.ctx, `INSERT INTO faults (title, severity, status, created_by, infrastructure_id, resolved_at)
		VALUES ('Gelöste Störung '||$1::text, 'high', 'resolved', $2::uuid, $3::uuid, now() - interval '1 hour') RETURNING id::text`,
		f.sfx, f.uid, f.infra).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.exec(`DELETE FROM faults WHERE id = $1::uuid`, id) })
	req := f.req("open")
	q := req.URL.Query()
	q.Del("tag")
	q.Set("infra", f.infra)
	req.URL.RawQuery = q.Encode()
	a := f.h.buildWorkAreaFrame(req, workKinds["fault"], "", true)
	if c := itemByID(a.Items, id); c == nil || !c.Done {
		t.Fatalf("gelöste Störung fehlt: %+v", a.Items)
	}
}

func TestClosedListLooksLikeOpenList(t *testing.T) {
	f := newChipFx(t)
	f.exec(`UPDATE tickets SET resolution = 'Sensor getauscht', root_cause = 'Kabelbruch', description = 'Band steht' WHERE id = ANY($1::uuid[])`, []string{f.done, f.archived})
	f.exec(`INSERT INTO ticket_actions (ticket_id, created_by, description) VALUES ($1::uuid, $2::uuid, 'Lager getauscht')`, f.done, f.uid)
	f.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, f.uid) // ohne Abteilungsbeschränkung
	for _, newFrame := range []bool{false, true} {
		for chip, id := range map[string]string{"done": f.done, "archive": f.archived} {
			req := f.req(chip) // angemeldet: Gäste sehen keine Einträge
			req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: f.uid, Role: "admin"}))
			a := f.h.buildWorkAreaFrame(req, workKinds["ticket"], "", newFrame)
			a.TreeMode = newFrame
			html := f.render("wa-pane", a)
			want := []string{`class="wa-table"`, "Zuständig", "Status", "Priorität", "Gelöst am", `class="is-done`,
				"wa-row-infra", "Sensor getauscht", "Kabelbruch", `class="mt-filter"`, `name="q"`, `name="from"`, `name="to"`, `name="prio"`,
				`value="` + chip + `"`, `href="/tickets/` + id + `"`}
			if chip == "done" {
				want = append(want, "Lager getauscht")
			}
			if newFrame {
				want = append(want, `data-wa-brief="/work/ticket/`+id+`/brief"`, `data-col="closed"`)
			} else {
				want = append(want, `data-rx-view="/tickets/`+id+`"`)
			}
			for _, w := range want {
				if !strings.Contains(html, w) {
					t.Errorf("%s, neuer Rahmen %v: %q fehlt\n%s", chip, newFrame, w, html)
					return
				}
			}
			for _, not := range []string{"mt-done", "data-rx-done", "rx-more"} {
				if strings.Contains(html, not) {
					t.Errorf("%s, neuer Rahmen %v: noch %q", chip, newFrame, not)
				}
			}
		}
	}
	// Prioritätsfilter und Gruppieren nach Infrastruktur auch hier.
	req := f.req("done")
	q := req.URL.Query()
	q.Set("prio", "high")
	req.URL.RawQuery = q.Encode()
	if a := f.h.buildWorkAreaFrame(req, workKinds["ticket"], "", false); len(a.Archive.Rows) != 0 || a.Archive.Total != 0 || !a.Archive.Filtered {
		t.Errorf("Filter „hoch“: %+v", a.Archive)
	}
	q.Set("prio", "medium")
	q.Set("group", "infra")
	req.URL.RawQuery = q.Encode()
	a := f.h.buildWorkAreaFrame(req, workKinds["ticket"], "", false)
	if len(a.Archive.Groups) != 1 || a.Archive.Groups[0].Key != f.infra {
		t.Fatalf("Gruppen: %+v", a.Archive.Groups)
	}
	for _, w := range []string{"wa-grp-set", "wa-grp-switch", `name="group"`} {
		if html := f.render("wa-pane", a); !strings.Contains(html, w) {
			t.Errorf("gruppiert ohne %q", w)
		}
	}
	// Baum: abgeschlossene Blätter grün, gezählt wie bisher.
	a = f.area("done", true)
	b := BaseData{NewFrame: true}
	v := f.h.workTreeFor(f.req("done"), &b, workKinds["ticket"], workSel{}, workSel{}, &a)
	n := findLeaf(v.Nodes, f.done)
	if n == nil || n.Count != 1 || !treeLeafByID(n, f.done).Done {
		t.Errorf("Baum Erledigt: %+v", n)
	}
}

func sourceText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Board-Spalte „Erledigt“ und Wartungsliste sind grün, der Farbton bleibt einstellbar.
func TestDoneTintEverywhere(t *testing.T) {
	f := newChipFx(t)
	a := f.h.buildWorkAreaFrame(f.req("open"), workKinds["ticket"], "board", false)
	a.RecentDone = []workCard{{ID: "d1", Title: "Fertig"}}
	if html := f.render("wa-board", a); !strings.Contains(html, "kvp-card is-done") {
		t.Errorf("Board „Erledigt“ ohne is-done:\n%s", html)
	}
	css := sourceText(t, "../../web/static/ui/pdh.css")
	// Gleichlautend mit feature/stillstand-liste (Ton --done-tint setzt dort die Einstellung).
	const tint = "var(--done-tint,var(--ok-soft,color-mix(in srgb,var(--green) 14%,transparent)))"
	if !strings.Contains(css, tint) || !strings.Contains(css, ".is-done") {
		t.Errorf("pdh.css: Klasse .is-done mit %s fehlt", tint)
	}
	for _, file := range []string{"../../web/static/ui/pdh.css", "../../web/static/ui/tokens.css"} {
		if strings.Contains(sourceText(t, file), "--done-tint:") {
			t.Errorf("%s definiert --done-tint (kommt aus den Einstellungen)", file)
		}
	}
	if src := sourceText(t, "../../web/templates/maintenance.gohtml"); !strings.Contains(src, `mt-done mt-arch{{if ne .Task.Status "skipped"}} is-done{{end}}`) {
		t.Error("Wartung Erledigt/Archiv ohne is-done")
	}
	// Reiter „Vorgänge“ der Anlage und Aufgaben im Projekt
	rows := f.render("infra-records-more", map[string]any{"Rows": []map[string]any{
		{"ID": "a", "State": "erledigt", "Sym": map[string]any{}, "Kind": "task"}, {"ID": "b", "State": "offen", "Sym": map[string]any{}, "Kind": "task"}},
		"Symbols": false, "MoreURL": ""})
	if strings.Count(rows, `class="is-done"`) != 1 {
		t.Errorf("Reiter Vorgänge: %s", rows)
	}
	if !strings.Contains(sourceText(t, "../../web/templates/project_detail.gohtml"), `mt-card{{if not .CanResolve}} is-done{{end}}`) {
		t.Error("Projekt: erledigte Aufgaben ohne is-done")
	}
}

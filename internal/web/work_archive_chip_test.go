package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
)

// Tests zu 0.82.102 „Erledigt und Archiv getrennt, Archiv im Baum“: Der Chip
// „Erledigt“ zeigt erledigte, noch nicht archivierte Vorgänge, der Chip „Archiv“
// nur archivierte; der Baum zeigt im Archiv die archivierten unter ihrer Anlage.
// Alle Abfragen laufen über eine eigene Kategorie (?tag=), damit fremde Daten der
// Labor-Datenbank die Zahlen nicht stören.

type chipFx struct {
	t                    *testing.T
	ctx                  context.Context
	h                    *Handler
	sfx                  string
	infra, uid, tag      string
	open, done, archived string // Tickets
}

func newChipFx(t *testing.T) *chipFx {
	t.Helper()
	pool := workTestPool(t)
	f := &chipFx{t: t, ctx: context.Background(), sfx: strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")}
	f.h = &Handler{db: pool, jwtSecret: "t", tmpl: loadTestTemplates(t), hasPermHook: func(*http.Request, string) bool { return true },
		infra: infrastructure.NewService(infrastructure.NewRepository(pool))}
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(f.ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	f.uid = id(`INSERT INTO users (username, email, password_hash, first_name, last_name, phone)
		VALUES ('chip'||$1::text, 'chip'||$1::text||'@example.invalid', 'x', 'Chris', 'Chip', '') RETURNING id::text`, f.sfx)
	f.infra = id(`INSERT INTO infrastructure (name, type) VALUES ('Chip-Presse '||$1::text, 'device') RETURNING id::text`, f.sfx)
	f.tag = id(`INSERT INTO categories (name) VALUES ('Chip'||$1::text) RETURNING id::text`, f.sfx)
	ticket := func(title, status, archived string) string {
		t.Helper()
		resolved := "NULL"
		if status == "resolved" || status == "closed" {
			resolved = "now() - interval '2 days'" // älter als 24 h: nicht mehr in der offenen Liste
		}
		tid := id(`INSERT INTO tickets (title, priority, status, created_by, infrastructure_id, resolved_at, archived_at)
			VALUES ($1 || ' ' || $2::text, 'medium', $3, $4::uuid, $5::uuid, `+resolved+`, `+archived+`) RETURNING id::text`,
			title, f.sfx, status, f.uid, f.infra)
		if _, err := pool.Exec(f.ctx, `INSERT INTO record_categories (module, record_id, category_id) VALUES ('ticket', $1::uuid, $2::uuid)`, tid, f.tag); err != nil {
			t.Fatal(err)
		}
		return tid
	}
	f.open = ticket("Offen", "open", "NULL")
	f.done = ticket("Erledigt", "resolved", "NULL")
	f.archived = ticket("Archiviert", "closed", "now()")
	t.Cleanup(func() {
		c := context.Background()
		pool.Exec(c, `DELETE FROM record_categories WHERE category_id = $1::uuid`, f.tag)
		pool.Exec(c, `DELETE FROM record_history WHERE ref_id IN (SELECT id FROM tickets WHERE created_by = $1::uuid)`, f.uid)
		pool.Exec(c, `DELETE FROM tickets WHERE created_by = $1::uuid`, f.uid)
		pool.Exec(c, `DELETE FROM categories WHERE id = $1::uuid`, f.tag)
		pool.Exec(c, `DELETE FROM infrastructure WHERE id = $1::uuid`, f.infra)
		pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, f.uid)
	})
	return f
}

func (f *chipFx) req(chip string) *http.Request {
	return httptest.NewRequest("GET", "/tickets?tab=items&chip="+chip+"&tag="+f.tag, nil)
}

func (f *chipFx) area(chip string, newFrame bool) workArea {
	return f.h.buildWorkAreaFrame(f.req(chip), workKinds["ticket"], "", newFrame)
}

func archiveRowIDs(a workArea) map[string]bool {
	out := map[string]bool{}
	for _, r := range a.Archive.Rows {
		out[r.ID] = true
	}
	return out
}

func TestChipDoneShowsResolvedNotArchived(t *testing.T) {
	f := newChipFx(t)
	for _, nf := range []bool{false, true} {
		a := f.area("done", nf)
		if a.Chip != "done" {
			t.Fatalf("Chip %q", a.Chip)
		}
		got := archiveRowIDs(a)
		if !got[f.done] || got[f.archived] || got[f.open] || a.Archive.Total != 1 {
			t.Errorf("neuer Rahmen %v: Erledigt zeigt %v (Summe %d) – erwartet nur %s", nf, got, a.Archive.Total, f.done)
		}
	}
	// Die offene Liste zeigt nur offene, nichts Erledigtes.
	a := f.area("open", false)
	for _, c := range a.Items {
		if c.ID == f.done || c.ID == f.archived {
			t.Errorf("offene Liste zeigt Abgeschlossenes %s", c.ID)
		}
	}
	// alte Adresse ?view=done führt in den Chip „Erledigt“
	r := httptest.NewRequest("GET", "/tickets?view=done", nil)
	if _, chip := workRoute(r.URL.Query()); chip != "done" {
		t.Errorf("view=done → %q, erwartet done", chip)
	}
}

func TestChipArchiveOnlyArchived(t *testing.T) {
	f := newChipFx(t)
	for _, nf := range []bool{false, true} {
		a := f.area("archive", nf)
		got := archiveRowIDs(a)
		if !got[f.archived] || got[f.done] || got[f.open] || a.Archive.Total != 1 {
			t.Errorf("neuer Rahmen %v: Archiv zeigt %v (Summe %d) – erwartet nur %s", nf, got, a.Archive.Total, f.archived)
		}
		if a.Archive.NextURL != "" || a.Archive.PrevURL != "" {
			t.Errorf("eine Seite erwartet: %q %q", a.Archive.PrevURL, a.Archive.NextURL)
		}
	}
	// Seiten-Adressen behalten den Chip
	area := workArea{Kind: workKinds["ticket"], Chip: "done"}
	f.h.workArchiveRows(f.req("done"), &area, false)
	if !archiveRowIDs(area)[f.done] {
		t.Errorf("workArchiveRows(done): %+v", area.Archive.Rows)
	}
}

func TestChipCounts(t *testing.T) {
	f := newChipFx(t)
	a := f.area("open", false)
	got := map[string]int{}
	for _, c := range a.Chips {
		got[c.Key] = c.Count
	}
	for key, want := range map[string]int{"open": 1, "done": 1, "archive": 1} {
		if got[key] != want {
			t.Errorf("Chip %s: %d, erwartet %d (%v)", key, got[key], want, got)
		}
	}
	// Reihenfolge: Erledigt vor Archiv, beide am Ende; ohne Filter in der Adresse
	n := len(a.Chips)
	if n < 2 || a.Chips[n-2].Key != "done" || a.Chips[n-1].Key != "archive" {
		t.Fatalf("Chips: %+v", a.Chips)
	}
	if a.Chips[n-2].Icon != "ti-circle-check" || a.Chips[n-2].Label != "Erledigt" ||
		a.Chips[n-2].URL != "/tickets?chip=done&tab=items" {
		t.Errorf("Chip Erledigt: %+v", a.Chips[n-2])
	}
	// Baum im neuen Rahmen (auch Detailseite ohne Liste): Zahlen, nie -1
	b := BaseData{}
	v := f.h.workTreeFor(f.req("archive"), &b, workKinds["ticket"], workSel{ID: f.archived, InfraID: f.infra}, workSel{}, nil)
	for _, c := range v.Chips {
		if c.Count < 0 {
			t.Errorf("Baum-Chip %s ohne Zahl", c.Key)
		}
	}
}

// findLeaf: Knoten, unter dem das Blatt id hängt (nil = nicht im Baum).
func findLeaf(nodes []treeNode, id string) *treeNode {
	for i := range nodes {
		for _, l := range nodes[i].Leaves {
			if l.ID == id {
				return &nodes[i]
			}
		}
		if n := findLeaf(nodes[i].Children, id); n != nil {
			return n
		}
	}
	return nil
}

func leafURL(n *treeNode, id string) string {
	for _, l := range n.Leaves {
		if l.ID == id {
			return l.URL
		}
	}
	return ""
}

func TestArchiveTreeShowsArchivedUnderAsset(t *testing.T) {
	f := newChipFx(t)
	k := workKinds["ticket"]
	for _, c := range []struct {
		chip, want string
		not        []string
	}{
		{"archive", f.archived, []string{f.open, f.done}},
		{"done", f.done, []string{f.open, f.archived}},
		{"open", f.open, []string{f.done, f.archived}},
	} {
		a := f.area(c.chip, true)
		b := BaseData{NewFrame: true}
		v := f.h.workTreeFor(f.req(c.chip), &b, k, workSel{}, workSel{}, &a)
		n := findLeaf(v.Nodes, c.want)
		if n == nil || n.ID != f.infra {
			t.Fatalf("%s: Vorgang %s nicht unter der Anlage %s im Baum", c.chip, c.want, f.infra)
		}
		for _, id := range c.not {
			if findLeaf(v.Nodes, id) != nil {
				t.Errorf("%s: Vorgang %s gehört nicht in den Baum", c.chip, id)
			}
		}
		u := leafURL(n, c.want)
		if c.chip == "open" {
			if !strings.Contains(u, "open="+c.want) {
				t.Errorf("open: Blatt öffnet die Liste: %q", u)
			}
			continue
		}
		// abgeschlossene Blätter öffnen die Detailseite (nur lesen) und behalten den Chip
		if u != k.Detail+c.want+"?chip="+c.chip {
			t.Errorf("%s: Blatt-Adresse %q", c.chip, u)
		}
		if !strings.Contains(v.Summary, "1") || strings.Contains(v.Summary, "offen") {
			t.Errorf("%s: Zusammenfassung %q", c.chip, v.Summary)
		}
		// Knoten filtern das Archiv (Chip bleibt)
		if !strings.Contains(n.URL, "chip="+c.chip) {
			t.Errorf("%s: Knoten-Adresse %q", c.chip, n.URL)
		}
	}
}

// TestWorkDoneCardLinks: die Karte eines abgeschlossenen Vorgangs verweist auf
// „Erledigt“ (?view=done), solange er nicht archiviert ist, sonst auf „Archiv“.
func TestWorkDoneCardLinks(t *testing.T) {
	tmpl := loadTestTemplates(t)
	for _, base := range []string{"/faults", "/tickets", "/tasks"} {
		for _, archived := range []bool{false, true} {
			var buf strings.Builder
			if err := tmpl.ExecuteTemplate(&buf, "work-do", map[string]any{"Kind": "ticket", "ID": "x1", "Open": false,
				"DoneTitle": "Gelöst", "Base": base, "Archived": archived}); err != nil {
				t.Fatal(err)
			}
			out := buf.String()
			want, label, not := base+"?view=done", "Erledigt", base+"?view=archive"
			if archived {
				want, label, not = base+"?view=archive", "Archiv", base+"?view=done"
			}
			if !strings.Contains(out, `href="`+want+`"`) || !strings.Contains(out, "</i> "+label+"</a>") || strings.Contains(out, not) {
				t.Errorf("%s archiviert=%v: %s", base, archived, out)
			}
		}
	}
	// die drei Detailseiten geben Base und Archived weiter
	for _, page := range []string{"fault_detail", "ticket_detail", "task_detail"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", page+".gohtml"))
		if err != nil {
			t.Fatal(err)
		}
		if s := string(b); !strings.Contains(s, `"Archived" .RecArchived`) || strings.Contains(s, "ArchiveURL") {
			t.Errorf("%s: work-do ohne Archived bzw. mit fester ArchiveURL", page)
		}
	}
}

// TestWorkClosedWhereMaintenance: im Wartungs-Archiv zählen nur erledigte und
// übersprungene – wie die Archivliste (maintenance.ArchiveTasks).
func TestWorkClosedWhereMaintenance(t *testing.T) {
	for _, archived := range []bool{false, true} {
		if w := workClosedWhere(workKinds["maintenance"], archived); !strings.Contains(w, "'done','skipped'") {
			t.Errorf("Wartung archiviert=%v: %s", archived, w)
		}
	}
	if w := workClosedWhere(workKinds["ticket"], true); w != "r.archived_at IS NOT NULL" {
		t.Errorf("Ticket Archiv: %s", w)
	}
}

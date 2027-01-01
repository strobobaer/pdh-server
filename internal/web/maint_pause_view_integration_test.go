//go:build integration

package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"pdh/internal/modules/faults"
	"pdh/internal/modules/tasks"
	"pdh/internal/modules/tickets"
)

// Schild, Kasten und Karte „Abschnitte“: neuer Rahmen mit, klassischer ohne; Leitstand ohne Namen und Notiz;
// gebuchte Zeit anderer nur mit dem Recht für fremde Buchungen.
func TestPausedShown(t *testing.T) {
	e := newPauseEnv(t)
	e.inRepoRoot()
	e.h.faults, e.h.tickets = faults.NewService(faults.NewRepository(e.pool), nil), tickets.NewService(tickets.NewRepository(e.pool))
	e.h.tasks = tasks.NewService(tasks.NewRepository(e.pool))
	page := func(uid, url, pattern string, fn http.HandlerFunc) string {
		t.Helper()
		w := e.serve(pattern, fn, e.req("GET", url, uid, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", url, w.Code)
		}
		return w.Body.String()
	}
	detail := func(uid string) string {
		return page(uid, "/maintenance/tasks/"+e.task, "/maintenance/tasks/{id}", e.h.MaintenanceTaskDetail)
	}
	rounds := func(uid string) string {
		return page(uid, "/maintenance?view=rounds", "/maintenance", e.h.MaintenancePage)
	}
	list := func(uid string) string { return page(uid, "/maintenance", "/maintenance", e.h.MaintenancePage) }
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = ANY($1::uuid[])`, []string{e.max, e.eva})
	old := e.person("pzold", "maintenance.view")
	e.exec(`UPDATE users SET ui_frame = 'classic' WHERE id = $1::uuid`, old)
	e.warm()

	if s := detail(e.max); !strings.Contains(s, "noch nichts erfasst") || strings.Contains(s, "md-sessions") {
		t.Fatal("frisch: Taste grau, keine Karte")
	}
	e.step(e.max, 0)
	if s := detail(e.max); !strings.Contains(s, "arbeitet gerade") || strings.Contains(s, "noch nichts erfasst") || strings.Contains(s, `class="card md-pause"`) {
		t.Fatal("offener Abschnitt")
	}
	if code, out := e.pause(e.max, map[string]any{"minutes": 25, "start": time.Now().Add(-25 * time.Minute).Format("2006-01-02T15:04"), "note": "Kran gesperrt"}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	wait := func(uid string) string {
		return page(uid, "/work/maintenance/"+e.task+"/wait", "/work/{kind}/{id}/wait", e.h.WorkWaitBox)
	}
	if s := wait(e.max); !strings.Contains(s, "Unterbrochen") || strings.Contains(s, "ohne Wiedervorlage") {
		t.Errorf("Warten-Kasten am unterbrochenen Auftrag: %s", s)
	}
	s := detail(e.max)
	for _, want := range []string{"unterbrochen · Station 1/2", "Kran gesperrt", `class="card md-pause"`, "gebucht 25min"} {
		if !strings.Contains(s, want) {
			t.Errorf("Auftrag ohne %q", want)
		}
	}
	if s := detail(e.eva); !strings.Contains(s, "Max Muster") || strings.Contains(s, "gebucht 25min") {
		t.Error("Eva sieht den Abschnitt, aber nicht die gebuchte Zeit von Max")
	}
	for name, s := range map[string]string{"Rundgänge": rounds(e.eva), "Liste": list(e.eva)} {
		if !strings.Contains(s, "unterbrochen · Station 1/2") {
			t.Errorf("%s ohne Schild", name)
		}
	}
	for name, s := range map[string]string{"Auftrag": detail(old), "Rundgänge": rounds(old), "Liste": list(old)} {
		if strings.Contains(s, "unterbrochen · ") || strings.Contains(s, `id="md-sessions"`) {
			t.Errorf("klassischer Rahmen verändert: %s", name)
		}
	}

	// Widget: gleiche Sicht wie die Liste
	r := e.req("GET", "/", e.eva, nil)
	got, err := loadListMaintPaused(e.h, r.Context(), e.eva, WidgetInstance{}, nil)
	e.must(err)
	if l := got.([]listItem); len(l) != 1 || l[0].id != e.task || !strings.HasPrefix(l[0].Nr, "WA-") || !strings.Contains(l[0].Sub, "Station 1/2") || !strings.Contains(l[0].Sub, "Max Muster") {
		t.Errorf("Widget: %+v", l)
	}
	none := e.person("pznone", "faults.view")
	e.warm()
	r = e.req("GET", "/", none, nil)
	if got, _ := loadListMaintPaused(e.h, r.Context(), none, WidgetInstance{}, nil); len(got.([]listItem)) != 0 {
		t.Error("Widget ohne Leserecht")
	}

	// Leitstand
	board := e.req("GET", "/data", e.eva, nil)
	board.RemoteAddr = "10.10.20.5:4000" // Firmennetz: nur dort sieht ein Gast die Tafel
	w := e.serve("/data", e.h.GlobalDashboardData, board)
	var d GlobalDashboardData
	e.must(json.Unmarshal(w.Body.Bytes(), &d))
	seen := false
	for _, it := range d.Items {
		if it.ID == e.task {
			seen = true
			if !it.Paused || it.Progress != "Station 1/2" || it.Wait != "unterbrochen · Station 1/2" {
				t.Errorf("Leitstand: %+v", it)
			}
			b, _ := json.Marshal(it)
			if strings.Contains(string(b), "Kran gesperrt") || strings.Contains(string(b), "Max Muster") {
				t.Errorf("Leitstand nennt Person oder Notiz: %s", b)
			}
		}
	}
	if !seen {
		t.Error("Auftrag fehlt im Leitstand")
	}
}

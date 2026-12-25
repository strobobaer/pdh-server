package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/pkg/logger"
)

func logErrUser(ctx context.Context, role users.Role) context.Context {
	return context.WithValue(ctx, "user", &users.User{ID: "u1", Role: role})
}

func logErrTestStore(t *testing.T) {
	t.Helper()
	s := logger.Store()
	old := s.Dir()
	s.Configure(t.TempDir(), 14)
	t.Cleanup(func() { s.Close(); s.Configure(old, 14) })
}

func loadLogErrorsFor(t *testing.T, h *Handler, ctx context.Context) logErrorsData {
	t.Helper()
	d, ok := widgetDef("list_log_errors")
	if !ok || d.load == nil {
		t.Fatal("Widget fehlt")
	}
	data, err := d.load(h, ctx, "u1", WidgetInstance{}, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	out, _ := data.(logErrorsData)
	return out
}

// Sehen und hinzufügen nur wie die Protokollseite: Administrator mit „system.logs“.
func TestLogErrorsWidgetRight(t *testing.T) {
	d, ok := widgetDef("list_log_errors")
	if !ok || d.Perm != permSystemLogs {
		t.Fatalf("Katalog: %v %q", ok, d.Perm)
	}
	has := true
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return has }}
	for _, c := range []struct {
		role       users.Role
		perm, want bool
	}{{users.RoleAdmin, true, true}, {users.RoleAdmin, false, false}, {users.Role("worker"), true, false}} {
		has = c.perm
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r = r.WithContext(logErrUser(r.Context(), c.role))
		if got := h.canFn(r)(d.Perm); got != c.want {
			t.Errorf("%s/%v: %v", c.role, c.perm, got)
		}
		if got := loadLogErrorsFor(t, h, r.Context()).URL != ""; got != c.want {
			t.Errorf("Lader %s/%v liefert %v", c.role, c.perm, got)
		}
	}
}

func TestLogErrorsWidgetCountsNewestAndCaches(t *testing.T) {
	logErrTestStore(t)
	now := time.Now()
	logger.Store().Write([]byte(`{"level":"error","time":"` + now.Add(-2*time.Minute).Format(time.RFC3339Nano) + `","message":"Mail-Versand kaputt","bereich":"mail"}` + "\n"))
	logger.Store().Write([]byte(`{"level":"info","time":"` + now.Format(time.RFC3339Nano) + `","message":"alles gut"}` + "\n"))
	var calls atomic.Int32
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("level") != "error" {
			t.Errorf("Abfrage ohne Stufe: %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("source") == "nginx" {
			w.Write([]byte(`{"ok":true,"entries":[{"t":"` + now.Add(-time.Minute).Format(time.RFC3339Nano) + `","level":"error","msg":"502 upstream"}]}`))
			return
		}
		w.Write([]byte(`{"ok":true,"entries":[]}`))
	}))
	defer agent.Close()
	h := &Handler{updateAgentURL: agent.URL, updateAgentToken: "x", hasPermHook: func(*http.Request, string) bool { return true }}
	ctx := logErrUser(context.Background(), users.RoleAdmin)

	d := loadLogErrorsFor(t, h, ctx)
	if len(d.Rows) != 2 || d.Rows[0].Title != "502 upstream" || d.Rows[1].Title != "Mail-Versand kaputt" || d.Count != 2 || d.More || len(d.Missing) != 0 {
		t.Fatalf("%+v", d)
	}
	if !strings.Contains(d.URL, "level=error") || !strings.Contains(d.URL, "range=24h") || !strings.Contains(d.URL, "src=nginx") || !strings.Contains(d.URL, "src=pdh") {
		t.Errorf("Link: %s", d.URL)
	}
	if !strings.HasSuffix(d.Rows[0].URL, "&src=nginx") || !strings.HasSuffix(d.Rows[1].URL, "&src=pdh") {
		t.Errorf("Zeilen-Links: %s %s", d.Rows[0].URL, d.Rows[1].URL)
	}
	n := calls.Load()
	loadLogErrorsFor(t, h, ctx)
	if calls.Load() != n {
		t.Errorf("zweiter Aufruf fragt den Agenten erneut (%d → %d)", n, calls.Load())
	}
	def, _ := widgetDef("list_log_errors")
	out := renderWidgetBody(t, widgetBody{Def: def, Data: d})
	for _, want := range []string{"502 upstream", "2 Fehler in den letzten 24 Stunden", `class="dw-more"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Kachel ohne %q: %s", want, out)
		}
	}
}

// Fehlschlag: klarer Hinweis, nie „keine Fehler“; die Zeitgrenze hält die Kachel kurz.
func TestLogErrorsWidgetAgentSlow(t *testing.T) {
	logErrTestStore(t)
	old := logErrorsTimeout
	logErrorsTimeout = 100 * time.Millisecond
	defer func() { logErrorsTimeout = old }()
	release := make(chan struct{})
	agent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer agent.Close()
	defer close(release)
	h := &Handler{updateAgentURL: agent.URL, updateAgentToken: "x", hasPermHook: func(*http.Request, string) bool { return true }}
	start := time.Now()
	d := loadLogErrorsFor(t, h, logErrUser(context.Background(), users.RoleAdmin))
	if time.Since(start) > 5*time.Second || len(d.Missing) == 0 {
		t.Fatalf("%v %+v", time.Since(start), d)
	}
	def, _ := widgetDef("list_log_errors")
	out := renderWidgetBody(t, widgetBody{Def: def, Data: d})
	if !strings.Contains(out, "Nicht gelesen") || strings.Contains(out, "Keine Fehler") {
		t.Errorf("Hinweis: %s", out)
	}
	leer := renderWidgetBody(t, widgetBody{Def: def, Data: logErrorsData{URL: "/x"}})
	if !strings.Contains(leer, "Keine Fehler in den letzten 24 Stunden") {
		t.Errorf("leer: %s", leer)
	}
}

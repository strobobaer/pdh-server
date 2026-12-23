package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDataNetServerDeletable(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		self  bool
		addrs []string
		seen  time.Time
		want  bool
	}{
		{"eigener Server nie", true, nil, time.Time{}, false},
		{"eigener Server mit alter Meldung nie", true, []string{"100.64.0.1"}, now.Add(-90 * 24 * time.Hour), false},
		{"ohne Adresse", false, nil, now.Add(-time.Hour), true},
		{"ohne Meldung", false, []string{"100.64.0.2"}, time.Time{}, true},
		{"seit Tagen still", false, []string{"100.64.0.2"}, now.Add(-4 * 24 * time.Hour), true},
		{"frisch gemeldet", false, []string{"100.64.0.2"}, now.Add(-time.Hour), false},
	}
	for _, c := range cases {
		if got := dataNetServerDeletable(c.self, c.addrs, c.seen, now); got != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
}

func TestDataNetServerDeleteIntegration(t *testing.T) {
	h := dnPageHandler(t)
	ctx := context.Background()
	old := "zz-alt-" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	fresh := old + "-neu"
	t.Cleanup(func() {
		h.db.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE '%'||$1||'%'`, old)
		h.db.Exec(context.Background(), `DELETE FROM datanet_events WHERE action = 'server_delete' AND note LIKE '%'||$1||'%'`, old)
	})
	oldNode, _ := json_(map[string]any{"addrs": []string{"100.64.0.9"}, "seen": time.Now().Add(-5 * 24 * time.Hour).UTC().Format(time.RFC3339)})
	freshNode, _ := json_(map[string]any{"addrs": []string{"100.64.0.10"}, "seen": time.Now().UTC().Format(time.RFC3339)})
	for k, v := range map[string]string{dataNetKeyNode + old: oldNode, dataNetKeyNode + fresh: freshNode, dataNetKeyAuth + old: "x"} {
		if err := h.dataNetPut(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	call := func(name string) string {
		w := dnDo(h.DataNetServerDelete, "POST", "/datanet/servers/"+name+"/delete", map[string]string{"name": name}, url.Values{})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("%s: Status %d", name, w.Code)
		}
		return w.Header().Get("Location")
	}
	// verbunden: bleibt
	if loc := call(fresh); !strings.Contains(loc, "e=online") {
		t.Errorf("verbunden: %s", loc)
	}
	if h.dataNetSetting(ctx, dataNetKeyNode+fresh) == "" {
		t.Error("verbundener Server wurde entfernt")
	}
	// dieser Server: bleibt
	if loc := call(h.dataNetServerName()); !strings.Contains(loc, "e=self") {
		t.Errorf("eigener: %s", loc)
	}
	// unbekannt
	if loc := call("zz-gibt-es-nicht"); !strings.Contains(loc, "e=notfound") {
		t.Errorf("unbekannt: %s", loc)
	}
	// nicht verbunden: weg, samt Einmal-Schlüssel
	if loc := call(old); !strings.Contains(loc, "n=serverdeleted") {
		t.Errorf("alt: %s", loc)
	}
	if h.dataNetSetting(ctx, dataNetKeyNode+old) != "" || h.dataNetSetting(ctx, dataNetKeyAuth+old) != "" {
		t.Error("Eintrag nach dem Löschen noch da")
	}
	var n int
	h.db.QueryRow(ctx, `SELECT count(*) FROM datanet_events WHERE action = 'server_delete' AND note LIKE '%'||$1||'%'`, old).Scan(&n)
	if n != 1 {
		t.Errorf("Ereignisse: %d", n)
	}
	// ungültiger Name
	if w := dnDo(h.DataNetServerDelete, "POST", "/datanet/servers/X_Y/delete", map[string]string{"name": "X_Y"}, url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("ungültiger Name: %d", w.Code)
	}
	// Wiedermelden legt den Eintrag neu an (kein Sperren)
	if err := h.dataNetPut(ctx, dataNetKeyNode+old, freshNode); err != nil {
		t.Fatal(err)
	}
	if h.dataNetSetting(ctx, dataNetKeyNode+old) == "" {
		t.Error("Neuanlage nach Löschen nicht möglich")
	}
}

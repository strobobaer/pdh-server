package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminHomeNextSafe(t *testing.T) {
	for in, want := range map[string]string{
		"/faults/abc?x=1":  "/faults/abc?x=1",
		"//evil.example":   "/",
		"https://evil":     "/",
		"/a\\b":            "/",
		"":                 "/",
		"/x\r\ny":          "/",
		"/\t/x":            "/",
		"/%09/x":           "/",
		"/%0d%0a/x":        "/",
		"/%5Cx":            "/",
		"/%2F/x":           "/",
		"/ x":              "/",
		"/a?next=http://x": "/",
	} {
		if got := adminHomeNextSafe(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

func TestAdminHomeGrants(t *testing.T) {
	adminHomeGrant("u1", "fp1", "d1")
	if g := adminHomeGranted("u1", "fp1"); len(g) != 1 || g[0] != "d1" {
		t.Fatalf("Freigabe fehlt: %v", g)
	}
	if g := adminHomeGranted("u1", "fp2"); len(g) != 0 {
		t.Errorf("andere Sitzung darf nichts sehen: %v", g)
	}
	if g := adminHomeGranted("u2", "fp1"); len(g) != 0 {
		t.Errorf("andere Person darf nichts sehen: %v", g)
	}
}

func TestAdminHomeRecordRe(t *testing.T) {
	id := "01a1f566-b4d2-783f-b0f7-e6e42ee3deae"
	for p, ok := range map[string]bool{
		"/faults/" + id:                 true,
		"/maintenance/tasks/" + id:      true,
		"/tickets/" + id + "/print":     true,
		"/faults":                       false,
		"/core/settings":                false,
		"/users/" + id:                  false,
		"/abteilung/freigeben":          false,
		"/faults/new":                   false,
		"/infrastructure/" + id + "/x/": true,
	} {
		if adminHomeRecordRe.MatchString(p) != ok {
			t.Errorf("%s: erwartet %v", p, ok)
		}
	}
}

// Der Schalter der Abteilungsgrenze hat sein eigenes Recht (nur überall) im Rechte-Tor.
func TestAdminHomeSwitchGateRule(t *testing.T) {
	_, perm, refType, _, ok := matchGate("POST", "/admin/security/admin-home")
	if !ok || perm != permAdminHomeSwitch || refType != gateEverywhere {
		t.Fatalf("Regel fehlt oder falsch: ok=%v perm=%q ref=%q", ok, perm, refType)
	}
	if _, p, _, _, ok := matchGate("POST", "/admin/security"); !ok || p != permSecurity {
		t.Fatal("Regel der Security-Seite darf sich nicht ändern")
	}
}

// Zugangsweg im Protokoll des Probelaufs: ohne Sitzung Bearer, mit Cookie-Sitzung Cookie, ausdrücklich gesetzte Wege bleiben.
func TestAdminActorWay(t *testing.T) {
	if a, _ := adminActorOf(withAdminActor(context.Background(), "u", "")); a.way != adminWayBearer {
		t.Errorf("ohne Fingerabdruck: %q", a.way)
	}
	if a, _ := adminActorOf(withAdminActor(context.Background(), "u", "fp")); a.way != adminWayCookie {
		t.Errorf("mit Fingerabdruck: %q", a.way)
	}
	if a, _ := adminActorOf(withAdminActorWay(context.Background(), "u", "", adminWayMCP, "/mcp")); a.way != adminWayMCP || a.path != "/mcp" {
		t.Errorf("gesetzter Weg: %+v", a)
	}
	for path, want := range map[string]string{"/copilot/x": adminWayCopilot, "/api/app/x": adminWayApp, "/api/v1/faults": adminWayBearer} {
		if got := adminWayOf(httptest.NewRequest("GET", path, nil)); got != want {
			t.Errorf("%s: %q, erwartet %q", path, got, want)
		}
	}
	r := httptest.NewRequest("GET", "/faults", nil)
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "a.b.c"})
	if adminWayOf(r) != adminWayCookie {
		t.Error("Cookie-Anfrage")
	}
}

// Das Protokoll fasst Adressen mit Kennungen zusammen und meldet je Person, Adresse und Weg einmal.
func TestAdminHomeLogDedupe(t *testing.T) {
	adminHomeReported.Lock()
	adminHomeReported.m = map[string]bool{}
	adminHomeReported.Unlock()
	before := adminHomeReports.Load()
	id1, id2 := "01a1f566-b4d2-783f-b0f7-e6e42ee3deae", "11a1f566-b4d2-783f-b0f7-e6e42ee3deae"
	adminHomeLogWay("p", "/faults/"+id1, adminWayCookie, adminHomeMsgAsk)
	adminHomeLogWay("p", "/faults/"+id2, adminWayCookie, adminHomeMsgAsk) // gleiche Art der Adresse
	adminHomeLogWay("p", "/faults/"+id2, adminWayApp, adminHomeMsgAsk)    // anderer Weg
	if got := adminHomeReports.Load() - before; got != 2 {
		t.Fatalf("erwartet 2 Meldungen, gezählt %d", got)
	}
}

// Keine Kennungen, Zahlen und Dateinamen im Protokoll des Probelaufs.
func TestAdminHomeCleanPath(t *testing.T) {
	for in, want := range map[string]string{
		"/faults/01a1f566-b4d2-783f-b0f7-e6e42ee3deae":     "/faults/{id}",
		"Sicht /uploads/faults/2026/geheim-rechnung.pdf":   "Sicht /uploads/{datei}",
		"Datensatz /api/v1/parts/42/stock":                 "Datensatz /api/v1/parts/{id}/stock",
		"/a/1/2/3":                                         "/a/{id}/{id}/{id}",
		"Sicht (Liste, Auswahl oder Live-Verbindung)":      "Sicht (Liste, Auswahl oder Live-Verbindung)",
		"/api/v1/faults":                                   "/api/v1/faults",
	} {
		if got := adminHomeCleanPath(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

func TestSessionFingerprintOnlyWithCookie(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if sessionFingerprint(withSessionFingerprint(r).Context()) != "" {
		t.Error("ohne Cookie kein Fingerabdruck")
	}
	r.AddCookie(&http.Cookie{Name: "pdh_token", Value: "a.b.c"})
	if sessionFingerprint(withSessionFingerprint(r).Context()) == "" {
		t.Error("mit Cookie ein Fingerabdruck")
	}
}

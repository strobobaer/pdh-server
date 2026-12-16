package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Dienste im Mittelrahmen (0.82.90).

func TestServiceURL(t *testing.T) {
	ok := []string{"https://grafana.example.org/d/x", "/grafana", "/pgadmin/", "/code/", "/n8n/", "/n8n/workflow/1?x=1", "/grafana/d/abc?x=1", "http://10.0.0.5:3000/",
		"/grafana/d/x?from=a/.b", "https://xn--ber-goa.example/", "http://[2001:db8::1]:3000/"}
	bad := []string{"", "javascript:alert(1)", "//evil.example", "ftp://x", "https://user:pw@host/", "/a" + string(rune(92)) + "b", "https://",
		"/admin/users", "/grafanax", "/codex", "/n8nx/", "/pgadmin4", "/code/../admin", "/" + string(rune(9)) + "/evil.example", "https://ex ample.org",
		"/grafana/../admin", "/grafana/%2e%2e/admin", "/grafana/x%2Fy", "https://a" + string(rune(0x2028)) + "b.org",
		"https://" + string(rune(0xfc)) + "ber.example/", "http://0x0a.0.0.15/", "http://167772175/", "https://a..b/",
		"https://" + string(rune(0x212a)) + "pdh.example/", "http://a.0xf/", "http://a.0x/"}
	for _, u := range ok {
		if _, good := serviceURL(u); !good {
			t.Errorf("abgelehnt: %q", u)
		}
	}
	for _, u := range bad {
		if _, good := serviceURL(u); good {
			t.Errorf("angenommen: %q", u)
		}
	}
}

func TestServiceSameHost(t *testing.T) {
	for _, c := range []struct {
		u, host string
		want    bool
	}{{"https://PDH.example./x", "pdh.example:8090", true}, {"http://[2001:db8::1]:3000/", "[2001:db8::1]:8090", true},
		{"http://[2001:db8:0:0:0:0:0:1]/", "[2001:db8::1]:8090", true},
		{"https://other.example/", "pdh.example", false}, {"/grafana", "pdh.example", false}} {
		if got := sameHost(c.u, c.host); got != c.want {
			t.Errorf("sameHost(%q, %q) = %v", c.u, c.host, got)
		}
	}
}

func TestServiceVisible(t *testing.T) {
	if !serviceVisible(uiService{}, "worker") {
		t.Error("ohne Rollen sehen alle mit Recht")
	}
	s := uiService{Roles: []string{"technician"}}
	if serviceVisible(s, "worker") || !serviceVisible(s, "technician") {
		t.Error("Rollenauswahl")
	}
}

func TestServicesRights(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	for _, c := range []struct {
		fn   http.HandlerFunc
		meth string
	}{{h.ServicesPage, "GET"}, {h.ServicesAdminPage, "GET"}, {h.ServicesSaveWeb, "POST"}} {
		req := withTestUser(httptest.NewRequest(c.meth, "/x", nil))
		rec := httptest.NewRecorder()
		c.fn(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("ohne Recht: %d", rec.Code)
		}
	}
}

func TestServicesTemplates(t *testing.T) {
	tmpl := loadTestTemplates(t)
	base := frameTestData(true).BaseData
	out := renderPage(t, tmpl, "services", ServicesData{BaseData: base, CanAdmin: true, Services: []uiService{
		{ID: "11111111-1111-4111-8111-111111111111", Name: "Grafana", URL: "/grafana", Icon: "ti-chart-line", Embed: true},
		{ID: "22222222-2222-4222-8222-222222222222", Name: "Shop", URL: "https://shop.example", Icon: "ti-apps"}}})
	for _, want := range []string{`href="/dienste/11111111-1111-4111-8111-111111111111"`, `href="https://shop.example" target="_blank"`, `href="/admin/dienste"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Übersicht ohne %q", want)
		}
	}
	svc := &uiService{ID: "x", Name: "Grafana", URL: "/grafana", Icon: "ti-chart-line", Embed: true}
	out = renderPage(t, tmpl, "services", ServicesData{BaseData: base, Service: svc})
	if !strings.Contains(out, `<iframe id="svc-frame" class="svc-frame" src="/grafana" data-url="/grafana"`) {
		t.Error("Dienst ohne Rahmen")
	}
	out = renderPage(t, tmpl, "services_admin", ServicesData{BaseData: base, CanAdmin: true, Roles: []roleDashRow{{Key: "viewer", Label: "Betrachter"}},
		Edit: &uiService{ID: "x", Name: "Grafana", URL: "/grafana", Roles: []string{"viewer"}}})
	if !strings.Contains(out, `name="roles" value="viewer" checked`) || !strings.Contains(out, `name="id" value="x"`) {
		t.Error("Verwaltung: Bearbeiten ohne Werte")
	}
	// Menüband: Neu laden und In neuem Fenster öffnen auf der Seite eines Dienstes.
	base.Page = "service"
	pa := pageActions(&base)
	if len(pa.Band) == 0 || len(pa.Band[0].Items) != 2 {
		t.Errorf("Band Dienst: %+v", pa.Band)
	}
	// Auch auf der eingebetteten Dienstseite stehen die Dienst-Bänder samt Updates im Menüband.
	base.ServiceList = []uiService{{ID: "11111111-1111-4111-8111-111111111111", Name: "Grafana", URL: "/grafana", Embed: true}}
	base.reqPath = "/dienste/11111111-1111-4111-8111-111111111111"
	rb := ribbonFor(&base)
	var gotSvc bool
	for _, tab := range rb {
		if tab.Key == "svc-11111111-1111-4111-8111-111111111111" {
			gotSvc = true
		}
	}
	if !gotSvc {
		t.Error("Dienstseite: Band je Dienst fehlt im Menüband")
	}
}

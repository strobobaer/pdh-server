package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestDirectLinksNeedsRight(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	rec := httptest.NewRecorder()
	h.DirectLinksPage(rec, httptest.NewRequest("GET", "/admin/direktlinks", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: HTTP %d", rec.Code)
	}
	d, ok := navDefByKey("direktlinks")
	if !ok || !d.show(&BaseData{navCan: func(p string) bool { return p == permUIDefaults }}) || d.show(&BaseData{navCan: func(string) bool { return false }}) {
		t.Error("Menüeintrag Direktlinks hängt nicht am Recht system.ui_defaults")
	}
}

func TestDirectLinkBase(t *testing.T) {
	req := func(host string, secure bool) *http.Request {
		r := httptest.NewRequest("GET", "/admin/direktlinks", nil)
		r.Host = host
		if secure {
			r.TLS = &tls.ConnectionState{}
		}
		return r
	}
	if b, from := directLinkBaseFrom("", req("pdh.example:8090", false)); b != "http://pdh.example:8090" || !from {
		t.Errorf("Host mit Port: %q %v", b, from)
	}
	if b, _ := directLinkBaseFrom("", req("pdh.example", true)); b != "https://pdh.example" {
		t.Errorf("https über Verbindung: %q", b)
	}
	if b, from := directLinkBaseFrom("https://pdh.firma.example/", req("intern:8090", false)); b != "https://pdh.firma.example" || from {
		t.Errorf("Einstellung geht vor: %q %v", b, from)
	}
	r := req("pdh.example:8090", false)
	r.Header.Set("X-Forwarded-Host", "boese.example")
	r.Header.Set("X-Forwarded-Proto", "https")
	if b, _ := directLinkBaseFrom("", r); b != "http://pdh.example:8090" {
		t.Errorf("X-Forwarded-* darf nicht gelten: %q", b)
	}
	if b, _ := directLinkBaseFrom("javascript:alert(1)", req("pdh.example", false)); b != "http://pdh.example" {
		t.Errorf("ungültige Einstellung: %q", b)
	}
	for _, bad := range []string{"a.example/x", "a@b.example", "a b"} {
		if b, _ := directLinkBaseFrom("", req(bad, false)); b != "" {
			t.Errorf("Host %q übernommen: %q", bad, b)
		}
	}
}

func TestDirectLinkCards(t *testing.T) {
	none := func(string) bool { return false }
	boards := []*leitstand{{Slug: "standard", Name: "Standard", IsDefault: true, Active: true},
		{Slug: "halle-2", Name: "Halle 2", Active: true}, {Slug: "aus", Name: "Aus", Active: false}, {Slug: "../x", Name: "Böse", Active: true}}
	var urls []string
	for _, c := range directLinkCards("https://p.example", none, boards) {
		urls = append(urls, c.URL)
		if strings.Contains(c.URL, "token") || strings.Contains(c.URL, "password") {
			t.Errorf("Geheimnis im Link: %s", c.URL)
		}
	}
	joined := strings.Join(urls, " ")
	for _, want := range []string{"https://p.example/global/?vollbild=1", "https://p.example/global/b/halle-2?vollbild=1", "https://p.example/terminal", "https://p.example/inventory/book", "https://p.example/inventory/stocktake"} {
		if !strings.Contains(joined, want) {
			t.Errorf("Adresse fehlt: %s", want)
		}
	}
	for _, not := range []string{"/bm", "/b/aus", "..", "/b/standard"} {
		if strings.Contains(joined, not) {
			t.Errorf("unerwartet: %s", not)
		}
	}
	if !strings.Contains(strings.Join(func() []string {
		var o []string
		for _, c := range directLinkCards("https://p.example", func(r string) bool { return r == "/bm" }, nil) {
			o = append(o, c.URL)
		}
		return o
	}(), " "), "https://p.example/bm") {
		t.Error("/bm fehlt, obwohl die Route da ist")
	}
}

// directLinkPresent liest den Router der Anfrage.
func TestDirectLinkPresent(t *testing.T) {
	r := chi.NewRouter()
	var got [2]bool
	r.Get("/bm", func(w http.ResponseWriter, req *http.Request) {
		got[0] = directLinkPresent(req, "/bm")
		got[1] = directLinkPresent(req, "/gibtsnicht")
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/bm", nil))
	if !got[0] || got[1] {
		t.Errorf("Routenprüfung: %v", got)
	}
	if directLinkPresent(httptest.NewRequest("GET", "/", nil), "/bm") {
		t.Error("ohne Router muss die Route als fehlend gelten")
	}
}

// Jede nicht optionale Adresse im Register ist als Route registriert.
func TestDirectLinksRoutesRegistered(t *testing.T) {
	src := allRouteSource(t)
	for _, d := range directLinkDefs {
		route := d.Route
		if route == "" {
			route = strings.SplitN(d.Path, "?", 2)[0]
		}
		if d.Optional {
			if !strings.Contains(src, `Get("`+route+`"`) {
				t.Logf("optionale Seite %s noch nicht im Programm – übersprungen", route)
			}
			continue
		}
		if route == "/global/" { // Unterrouter unter /global
			main, err := os.ReadFile(filepath.Join("..", "..", "cmd", "server", "main.go"))
			if err != nil || !strings.Contains(string(main), `Mount("/global"`) || !strings.Contains(src, `r.Get("/", h.GlobalDashboard)`) {
				t.Error("Leitstand-Route /global/ fehlt")
			}
			continue
		}
		if !strings.Contains(src, `Get("`+route+`"`) {
			t.Errorf("%s: keine Route GET %s", d.Key, route)
		}
	}
	if !strings.Contains(src, `r.Get("/b/{slug}", h.GlobalDashboardBoard)`) {
		t.Error("Leitstand-Tafel-Route /global/b/{slug} fehlt")
	}
}

func TestDirectLinksRenderBothFrames(t *testing.T) {
	for _, newFrame := range []bool{false, true} {
		b := BaseData{Lang: "de", Page: "direktlinks", NewFrame: newFrame}
		b.Title = "Direktlinks"
		b.Look = b.Brand.DefaultLook()
		cards := directLinkCards("https://p.example", func(string) bool { return true }, nil)
		for i := range cards {
			cards[i].QR, _ = qrSVG(cards[i].URL)
		}
		d := DirectLinksData{BaseData: b, Cards: cards, Base: "https://p.example", FromHost: true, KioskLine: "msedge --kiosk " + cards[0].URL + " --edge-kiosk-type=fullscreen"}
		out := renderFrameForTest(t, "direktlinks", d)
		for _, want := range []string{"Direktlinks", "https://p.example/bm", "data-dl-copy", "<svg", "So als Startseite einrichten", "--edge-kiosk-type=fullscreen", "PDH_PUBLIC_URL"} {
			if !strings.Contains(out, want) {
				t.Errorf("Rahmen neu=%v: %q fehlt", newFrame, want)
			}
		}
	}
}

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
	bases := func(pub, cf string, r *http.Request) (out []string, known bool) {
		a, k := directLinkAddrs(pub, cf, r)
		for _, x := range a {
			out = append(out, x.Base)
		}
		return out, k
	}
	if b, k := bases("", "", req("pdh-server:8090", false)); len(b) != 1 || b[0] != "http://pdh-server:8090" || k {
		t.Errorf("Host mit Port: %v %v", b, k)
	}
	if b, _ := bases("", "", req("pdh-server", true)); len(b) != 1 || b[0] != "https://pdh-server" {
		t.Errorf("https über Verbindung: %v", b)
	}
	// feste Reihenfolge: Einstellung, Cloudflare, Aufruf; gleiche nur einmal
	b, k := bases("https://pdh.firma.example/", "PDH.firma.example", req("10.0.0.5:8090", false))
	if !k || len(b) != 2 || b[0] != "https://pdh.firma.example" || b[1] != "http://10.0.0.5:8090" {
		t.Errorf("Einstellung zuerst: %v %v", b, k)
	}
	b, k = bases("", "pdh.firma.example", req("intern:8090", false))
	if !k || len(b) != 2 || b[0] != "https://pdh.firma.example" || b[1] != "http://intern:8090" {
		t.Errorf("Cloudflare-Name: %v %v", b, k)
	}
	b, _ = bases("https://pdh.firma.example", "pdh.firma.example", req("pdh.firma.example", true))
	if len(b) != 1 {
		t.Errorf("gleiche Adressen doppelt: %v", b)
	}
	r := req("pdh-server:8090", false)
	r.Header.Set("X-Forwarded-Host", "boese.example")
	r.Header.Set("X-Forwarded-Proto", "https")
	if b, _ := bases("", "", r); len(b) != 1 || b[0] != "http://pdh-server:8090" {
		t.Errorf("X-Forwarded-* darf nicht gelten: %v", b)
	}
	if b, k := bases("javascript:alert(1)", "bad host/x", req("pdh-server", false)); len(b) != 1 || b[0] != "http://pdh-server" || k {
		t.Errorf("ungültige Einstellungen: %v %v", b, k)
	}
	// ein fremder Name im Aufruf (nicht eigener Name im Haus) wird nie zur Adresse
	if b, _ := bases("", "", req("boese.example", false)); len(b) != 0 {
		t.Errorf("fremder Name: %v", b)
	}
	for _, bad := range []string{"a.example/x", "a@b.example", "a b"} {
		if b, _ := bases("", "", req(bad, false)); len(b) != 0 {
			t.Errorf("Host %q übernommen: %v", bad, b)
		}
	}
	// Auswahl
	a, _ := directLinkAddrs("https://p.example", "x.example.com", req("i:1", false))
	base, a := directLinkPick(a, "cloudflare")
	if base != "https://x.example.com" || !a[1].Selected || a[0].Selected || a[1].Href != "/admin/direktlinks?adresse=cloudflare" {
		t.Errorf("Auswahl: %s %+v", base, a)
	}
	if base, _ = directLinkPick(a, "unbekannt"); base != "https://p.example" {
		t.Errorf("unbekannte Auswahl fällt auf die erste: %s", base)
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
		d := DirectLinksData{BaseData: b, Cards: cards, Base: "https://p.example", Known: false, Addrs: []directLinkAddr{{Key: "public", Label: "Öffentliche Adresse (Server-Einstellungen)", Base: "https://p.example", Selected: true}, {Key: "request", Label: "Aufruf dieser Seite", Base: "http://x:1", Href: "/admin/direktlinks?adresse=request"}}, KioskLine: "msedge --kiosk " + cards[0].URL + " --edge-kiosk-type=fullscreen"}
		out := renderFrameForTest(t, "direktlinks", d)
		for _, want := range []string{"Direktlinks", "https://p.example/bm", "data-dl-copy", "<svg", "So als Startseite einrichten", "--edge-kiosk-type=fullscreen", "PDH_PUBLIC_URL", "Adresse wählen", "/admin/server-config"} {
			if !strings.Contains(out, want) {
				t.Errorf("Rahmen neu=%v: %q fehlt", newFrame, want)
			}
		}
	}
}

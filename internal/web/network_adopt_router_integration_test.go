//go:build integration

package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/users"
)

// Übernehmen aus dem Controller und der Schalter „Eigenes Netz automatisch als innen zählen“ über die echte
// Kette wie im Programm (Sicherheits-Schicht mit Herkunftsprüfung, Rechte-Sperre, Routen, Anmeldung per Cookie):
// eine fremde Seite wird abgewiesen und ändert nichts; eine erlaubte Übernahme steht mit Benutzer und
// Haken im Server-Protokoll; ohne Recht geht nichts.
func TestNetworkAdoptAndAutoSwitchThroughRouter(t *testing.T) {
	for _, src := range []string{netSrcUnifi, netSrcOmada} { // UniFi und Omada gleich behandelt
		t.Run(src, func(t *testing.T) { adoptThroughRouter(t, src) })
	}
}

func adoptThroughRouter(t *testing.T, source string) {
	e := newSREnv(t)
	h := e.h
	h.users, h.jwtSecret = users.NewService(users.NewRepository(e.pool), matSecret, 1), matSecret
	ext := "zz-r-" + e.sfx
	netName := "ZZ Router " + e.sfx
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM net_segments WHERE ext_id = $1`, ext)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, keyAuthAutoNets)
		h.forgetAuthNets()
	})
	h.netCtlFetchHook = func(context.Context) []netCtlResult {
		return []netCtlResult{{Source: source, Label: source,
			Nets: []netCtlNet{{ExtID: ext, Name: netName, VLAN: 3999, Subnet: "10.96.1.0/24"}}}}
	}
	adm := e.user("nadm", "admin", false)
	e.grant(adm, permNetwork, "", true)
	e.grant(adm, "system.server_config", "", true)
	plain := e.user("nplain", "worker", false)
	e.warm()

	root := chi.NewRouter()
	root.Use(h.SecurityMiddleware)
	root.Use(h.PermissionGateMiddleware)
	root.Mount("/", h.Routes())

	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf).Level(zerolog.DebugLevel)
	t.Cleanup(func() { log.Logger = old })

	send := func(uid, path string, form url.Values, hdr map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: matSign(t, matSecret, jwt.MapClaims{"sub": uid})})
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		root.ServeHTTP(w, r)
		return w
	}
	segCount := func() int {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM net_segments WHERE ext_id = $1`, ext).Scan(&n))
		return n
	}
	rows, key := h.netSuggRows(e.ctx, source)
	if key != "" || len(rows) != 1 {
		t.Fatalf("Vorschlag: %q %d", key, len(rows))
	}
	form := func() url.Values {
		return url.Values{"source": {source}, "kind": {netKindSegment}, "ext": {ext}, "fp": {rows[0].Fingerprint},
			"state": {rows[0].State}, "pdh": {rows[0].PDHID}, "inside": {"1"}}
	}
	same := map[string]string{"Sec-Fetch-Site": "same-origin"}

	// fremde Seiten: abgewiesen, nichts übernommen, nichts protokolliert
	for name, hdr := range map[string]map[string]string{
		"cross-site":    {"Sec-Fetch-Site": "cross-site"},
		"same-site":     {"Sec-Fetch-Site": "same-site"},
		"fremde Origin": {"Origin": "https://boese.example"},
		"nur Referer":   {"Referer": "https://boese.example/seite"},
	} {
		if w := send(adm, "/admin/network/suggestions/adopt", form(), hdr); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d statt 403", name, w.Code)
		}
	}
	if n := segCount(); n != 0 {
		t.Fatalf("fremde Anfrage hat ein Netz übernommen: %d", n)
	}
	if strings.Contains(buf.String(), "vom controller übernommen") {
		t.Error("fremde Anfrage ist im Protokoll als Übernahme verbucht")
	}
	// ohne Recht (kein Netzwerk-Recht): nichts
	if w := send(plain, "/admin/network/suggestions/adopt", form(), same); w.Code != http.StatusForbidden || segCount() != 0 {
		t.Errorf("ohne Recht: %d, Netze %d", w.Code, segCount())
	}

	// Administrator ohne das Recht „Server-Einstellungen“ und Person mit dem Recht ohne Administratorrolle:
	// weder der Schalter noch Haken bei der Übernahme gehen; die Übernahme ohne Haken ginge, ändert aber nichts an Haken
	admNo := e.user("nadmno", "admin", false)
	e.grant(admNo, permNetwork, "", true)
	e.grant(admNo, "system.server_config", "", false)
	wkSC := e.user("nwksc", "worker", false)
	e.grant(wkSC, permNetwork, "", true)
	e.grant(wkSC, "system.server_config", "", true)
	e.warm()
	for name, uid := range map[string]string{"Administrator ohne Recht": admNo, "Recht ohne Administratorrolle": wkSC} {
		if w := send(uid, "/admin/network/auto-nets", url.Values{"on": {"0"}}, same); w.Code != http.StatusForbidden {
			t.Errorf("%s: Schalter %d statt 403", name, w.Code)
		}
		w := send(uid, "/admin/network/suggestions/adopt", form(), same)
		if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || !strings.Contains(loc, "e=auth-perm") || segCount() != 0 {
			t.Errorf("%s: Übernahme mit Haken: %d %q, Netze %d", name, w.Code, loc, segCount())
		}
	}
	if v := func() string {
		var v string
		_ = e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, keyAuthAutoNets).Scan(&v)
		return v
	}(); v != "" {
		t.Errorf("Schalter verändert: %q", v)
	}

	// echte Erkennung mit gefälschter Quelle (nicht autoNetsFn): Routen, Karte und Quelladresse
	h.autoNetsSrcFn = func() autoNetsSource {
		return src(route4Lines(def4("eth0", "0003", "100")), "", map[string][]string{"eth0": {"192.168.1.10/24"}}, ethSys(), "192.168.1.10", "")
	}
	h.forgetAutoNets()

	// eigene Seite, mit Recht: übernommen, mit Haken „innerhalb“, Eintrag mit Benutzer und Haken im Protokoll
	w := send(adm, "/admin/network/suggestions/adopt", form(), same)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "n=sugg-adopted") {
		t.Fatalf("eigene Seite: %d %q", w.Code, w.Header().Get("Location"))
	}
	var in, cards bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT counts_inside, cards_allowed FROM net_segments WHERE ext_id = $1`, ext).Scan(&in, &cards))
	if !in || cards {
		t.Errorf("Haken: innerhalb=%v karten=%v", in, cards)
	}
	line := ""
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "vom controller übernommen") {
			line = l
		}
	}
	for _, want := range []string{`"benutzer":"` + adm + `"`, `"quelle":"` + source + `"`, `"haken_innerhalb":true`, `"haken_karten":false`, `"netze":1`, `:innerhalb=true,karten=false"`} {
		if !strings.Contains(line, want) {
			t.Errorf("Protokoll ohne %s: %s", want, line)
		}
	}

	// Schalter: fremde Seite und fehlendes Recht ändern nichts; eigene Seite schaltet und protokolliert
	val := func() string {
		var v string
		_ = e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, keyAuthAutoNets).Scan(&v)
		return v
	}
	if w := send(adm, "/admin/network/auto-nets", url.Values{"on": {"0"}}, map[string]string{"Sec-Fetch-Site": "cross-site"}); w.Code != http.StatusForbidden || val() != "" {
		t.Errorf("Schalter fremde Seite: %d %q", w.Code, val())
	}
	if w := send(plain, "/admin/network/auto-nets", url.Values{"on": {"0"}}, same); w.Code != http.StatusForbidden || val() != "" {
		t.Errorf("Schalter ohne Recht: %d %q", w.Code, val())
	}
	if w := send(adm, "/admin/network/auto-nets", url.Values{"on": {"vielleicht"}}, same); w.Code != http.StatusBadRequest || val() != "" {
		t.Errorf("Schalter ungültig: %d %q", w.Code, val())
	}
	if w := send(adm, "/admin/network/auto-nets", url.Values{"on": {"0"}}, same); w.Code != http.StatusSeeOther || val() != "0" {
		t.Fatalf("Schalter aus: %d %q", w.Code, val())
	}
	if cfg := h.authNets(e.ctx); !cfg.AutoOff || len(cfg.Auto) != 0 {
		t.Errorf("ausgeschaltet, aber Auto=%v aus=%v", cfg.Auto, cfg.AutoOff)
	}
	if !strings.Contains(buf.String(), `"automatisch":false`) || !strings.Contains(buf.String(), `"benutzer":"`+adm+`"`) {
		t.Errorf("Schalter nicht protokolliert: %s", buf.String())
	}
	// Wieder an: sofort wirksam (Erkennungsstand wurde beim Umschalten verworfen), Meldung nennt den Fall
	if w := send(adm, "/admin/network/auto-nets", url.Values{"on": {"1"}}, same); w.Code != http.StatusSeeOther || val() != "1" {
		t.Fatalf("Schalter an: %d %q", w.Code, val())
	}
	if cfg := h.authNets(e.ctx); cfg.AutoOff || len(cfg.Auto) != 1 || cfg.Auto[0].P != netip.MustParsePrefix("192.168.1.0/24") {
		t.Errorf("eingeschaltet, aber Auto=%v aus=%v", cfg.Auto, cfg.AutoOff)
	}
	// Einschalten bei leerer Erkennung: die Meldung verspricht nichts
	h.autoNetsSrcFn = func() autoNetsSource {
		return src(route4Lines(def4("tailscale0", "0001", "10")), "", nil, ethSys(), "", "")
	}
	send(adm, "/admin/network/auto-nets", url.Values{"on": {"0"}}, same)
	if w := send(adm, "/admin/network/auto-nets", url.Values{"on": {"1"}}, same); !strings.Contains(w.Header().Get("Location"), "n=auto-on-none") {
		t.Errorf("Einschalten bei leerer Erkennung: %q", w.Header().Get("Location"))
	}
}

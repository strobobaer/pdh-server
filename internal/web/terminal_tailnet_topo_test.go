package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// tailnetFakeHA: Handler, dessen pdh-ha-Status (Kennung „pdh-a“, Partner „pdh-b“) gespielt wird.
func tailnetFakeHA(selfRole, peerRole string, mirror bool) *Handler {
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		return haStatus{Configured: true,
			Self: haNode{ID: "PDH-A", Kind: "node", Role: selfRole},
			Peers: []haNode{
				{ID: "pdh-b", Kind: "node", Role: peerRole},
				{ID: "zeuge1", Kind: "witness", Role: "zeuge"},
			}}, nil
	}
	h.SetMirror(MirrorInfo{On: mirror})
	return h
}

// T4: Eigener Server und Partner tragen dieselbe Kennung wie in pdh-ha (nicht der Rechnername).
func TestTailnetServerNamesFromHA(t *testing.T) {
	h := tailnetFakeHA("aktiv", "passiv", false)
	ctx := context.Background()
	views, _ := h.tailnetCard(ctx)
	if len(views) != 2 || views[0].Name != "pdh-a" || !views[0].Self || views[1].Name != "pdh-b" || views[1].Self {
		t.Fatalf("Zeilen: %+v", views)
	}
	form := url.Values{"tailnet.pdh-a": {"https://a.t-1.ts.net"}, "tailnet.pdh-b": {"https://b.t-1.ts.net"}}
	if err := h.saveTailnetValues(ctx, form, h.tailnetTopologyOf(ctx)); err != nil {
		t.Fatal(err)
	}
	if got := h.terminalTailnetURL(ctx); got != "https://a.t-1.ts.net" {
		t.Errorf("eigener Name unter der pdh-ha-Kennung: %q", got)
	}
	// Ein Feld ohne bekannten Server wird nicht still verworfen.
	err := h.saveTailnetValues(ctx, url.Values{"tailnet.nirgendwo": {"https://x.t-1.ts.net"}}, h.tailnetTopologyOf(ctx))
	if err == nil || !strings.Contains(err.Error(), "nirgendwo") {
		t.Errorf("unbekannter Server: %v", err)
	}
}

// T1: Ein Terminal bekommt den Namen des Servers, der gerade aktiv ist – auch vom Spiegel aus.
func TestTailnetURLIsOfActiveServer(t *testing.T) {
	ctx := context.Background()
	set := func(h *Handler) {
		h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+"pdh-a", "https://a.t-1.ts.net")
		h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+"pdh-b", "https://b.t-1.ts.net")
	}
	cases := []struct {
		name     string
		selfRole string
		peerRole string
		mirror   bool
		want     string
	}{
		{"aktiv", "aktiv", "passiv", false, "https://a.t-1.ts.net"},
		{"Spiegel liefert den Namen des aktiven Partners", "passiv", "aktiv", true, "https://b.t-1.ts.net"},
		{"Rolle sagt passiv, Spiegelschalter fehlt", "passiv", "aktiv", false, "https://b.t-1.ts.net"},
		{"Spiegel, kein aktiver Partner bekannt", "passiv", "passiv", true, ""},
		{"Spiegel, Partnerrolle unbekannt", "passiv", "", true, ""},
	}
	for _, c := range cases {
		h := tailnetFakeHA(c.selfRole, c.peerRole, c.mirror)
		set(h)
		if got := h.terminalTailnetURL(ctx); got != c.want {
			t.Errorf("%s: %q, erwartet %q", c.name, got, c.want)
		}
	}
	// aktiver Partner ohne eingetragenen Namen: kein Feld, nie der eigene Name
	h := tailnetFakeHA("passiv", "aktiv", true)
	h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+"pdh-a", "https://a.t-1.ts.net")
	if got := h.terminalTailnetURL(ctx); got != "" {
		t.Errorf("Partner ohne Namen: %q", got)
	}
	// pdh-ha eingerichtet, aber nicht erreichbar: kein Feld, nie der Rechnername (R2)
	for _, mirror := range []bool{true, false} {
		h := &Handler{}
		h.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, errors.New("weg") }
		h.SetMirror(MirrorInfo{On: mirror})
		h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+h.dataNetServerName(), "https://self.t-1.ts.net")
		if got := h.terminalTailnetURL(ctx); got != "" {
			t.Errorf("pdh-ha weg, Spiegel=%v: %q", mirror, got)
		}
	}
}

// R2: Ist pdh-ha eingerichtet, aber nicht lesbar (oder die eigene Rolle leer), gibt es kein tailnet_url und
// das Speichern lehnt ab, statt auf den Rechnernamen auszuweichen.
func TestTailnetUnknownClusterState(t *testing.T) {
	ctx := context.Background()
	for name, fetch := range map[string]func(context.Context) (haStatus, error){
		"Abfrage scheitert": func(context.Context) (haStatus, error) { return haStatus{}, errors.New("weg") },
		"Rolle leer": func(context.Context) (haStatus, error) {
			return haStatus{Configured: true, Self: haNode{ID: "pdh-a"}, Peers: []haNode{{ID: "pdh-b", Role: "aktiv"}}}, nil
		},
	} {
		h := &Handler{}
		h.mirrorPeerFetch = fetch
		h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+h.dataNetServerName(), "https://self.t-1.ts.net")
		h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+"pdh-a", "https://a.t-1.ts.net")
		if got := h.terminalTailnetURL(ctx); got != "" {
			t.Errorf("%s: tailnet_url %q", name, got)
		}
		err := h.saveTailnetValues(ctx, url.Values{"tailnet." + h.dataNetServerName(): {"https://neu.t-1.ts.net"}}, h.tailnetTopologyOf(ctx))
		if err == nil || !strings.Contains(err.Error(), "Verbundstatus nicht lesbar") {
			t.Errorf("%s: Speichern: %v", name, err)
		}
		if got := h.getUpdateSetting(ctx, keyTerminalTailnetPrefix+h.dataNetServerName(), ""); got != "https://self.t-1.ts.net" {
			t.Errorf("%s: umgeschlüsselt: %q", name, got)
		}
	}
	// pdh-ha nicht eingerichtet (kein Hilfsprogramm): Einzelserver mit dem eigenen Namen
	h := &Handler{}
	h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+h.dataNetServerName(), "https://self.t-1.ts.net")
	if got := h.terminalTailnetURL(ctx); got != "https://self.t-1.ts.net" {
		t.Errorf("Einzelserver: %q", got)
	}
}

// Q2: Verbund eingerichtet, aber kein aktiver Server ermittelt, und der Einzelserverzweig bei eingeschaltetem
// Spiegel gelten als unbekannt (kein Name, Speichern meldet).
func TestTailnetUnknownWithoutActiveServer(t *testing.T) {
	ctx := context.Background()
	cases := map[string]*Handler{
		"passiv ohne aktiven Partner":  tailnetFakeHA("passiv", "passiv", false),
		"Spiegel ohne aktiven Partner": tailnetFakeHA("passiv", "", true),
		"Einzelserver mit Spiegel": func() *Handler {
			h := &Handler{}
			h.SetMirror(MirrorInfo{On: true})
			return h
		}(),
		"nicht eingerichteter Verbund mit Spiegel": func() *Handler {
			h := &Handler{}
			h.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, nil }
			h.SetMirror(MirrorInfo{On: true})
			return h
		}(),
	}
	for name, h := range cases {
		topo := h.tailnetTopologyOf(ctx)
		if !topo.Unknown {
			t.Errorf("%s: nicht unbekannt: %+v", name, topo)
		}
		if got := h.terminalTailnetURL(ctx); got != "" {
			t.Errorf("%s: tailnet_url %q", name, got)
		}
		want := "Verbundstatus nicht lesbar"
		if topo.Contradiction { // derselbe Hinweis wie die Karte
			want = "Der Server meldet sich als Spiegel, ist aber nicht im Verbund eingerichtet – bitte pdh-ha prüfen."
		}
		if err := h.saveTailnetValues(ctx, url.Values{}, topo); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Speichern: %v, erwartet %q", name, err, want)
		}
	}
}

// P1: Kein Zwischenspeicher – ein Rollenwechsel zwischen zwei Anfragen zeigt sofort den neuen Namen.
func TestTailnetNoCacheRoleSwapImmediate(t *testing.T) {
	ctx := context.Background()
	role := map[string]string{"self": "aktiv", "peer": "passiv"}
	calls := 0
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		calls++
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: role["self"]}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: role["peer"]}}}, nil
	}
	h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+"pdh-a", "https://a.t-1.ts.net")
	h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+"pdh-b", "https://b.t-1.ts.net")
	if got := h.terminalTailnetURL(ctx); got != "https://a.t-1.ts.net" {
		t.Fatalf("aktiv: %q", got)
	}
	role["self"], role["peer"] = "passiv", "aktiv"
	if got := h.terminalTailnetURL(ctx); got != "https://b.t-1.ts.net" {
		t.Errorf("zweite Anfrage nach Rollenwechsel: %q", got)
	}
	if calls != 2 {
		t.Errorf("Abfragen: %d, erwartet 2 (eine je Anfrage)", calls)
	}
}

// P1: Eine hängende Abfrage endet nach der kurzen Frist, ohne tailnet_url.
func TestTailnetHangingFetchTimesOut(t *testing.T) {
	ctx := context.Background()
	h := &Handler{}
	h.mirrorPeerFetch = func(c context.Context) (haStatus, error) {
		<-c.Done()
		return haStatus{}, c.Err()
	}
	h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+h.dataNetServerName(), "https://self.t-1.ts.net")
	start := time.Now()
	got := h.terminalTailnetURL(ctx)
	if d := time.Since(start); got != "" || d > 2500*time.Millisecond {
		t.Errorf("hängende Abfrage: %q nach %v", got, d)
	}
	// die Anfrage selbst abgebrochen: sofort fertig
	cc, cancel := context.WithCancel(ctx)
	cancel()
	start = time.Now()
	if got := h.terminalTailnetURL(cc); got != "" || time.Since(start) > time.Second {
		t.Errorf("abgebrochene Anfrage: %q nach %v", got, time.Since(start))
	}
}

// P2: Karte und Hinweis aus einer Abfrage; der Hinweis unterscheidet nicht lesbar und widersprüchlichen Einzelserver.
func TestTailnetCardFromOneFetch(t *testing.T) {
	ctx := context.Background()
	calls := 0
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) { calls++; return haStatus{}, errors.New("weg") }
	if v, hint := h.tailnetCard(ctx); v != nil || hint != tailnetHintUnreadable || calls != 1 {
		t.Errorf("nicht lesbar: %v %v, Abfragen %d", v, hint, calls)
	}
	h = &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) { calls++; return haStatus{}, nil } // nicht eingerichtet
	h.SetMirror(MirrorInfo{On: true})
	if v, hint := h.tailnetCard(ctx); v != nil || hint != tailnetHintContradiction {
		t.Errorf("Spiegel ohne Verbund: %v %v", v, hint)
	}
	h = tailnetFakeHA("aktiv", "passiv", false)
	if v, hint := h.tailnetCard(ctx); len(v) != 2 || hint != tailnetHintNone {
		t.Errorf("gesund: %v %v", v, hint)
	}
}

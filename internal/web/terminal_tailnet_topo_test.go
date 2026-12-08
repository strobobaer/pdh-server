package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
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
	views := h.tailnetServerViews(ctx)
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

// R1: Fehler werden nie zwischengespeichert, der Eintrag gilt nur kurz und nicht über einen Wechsel des Spiegelschalters.
func TestTailnetTopologyCache(t *testing.T) {
	ctx := context.Background()
	calls, fail := 0, false
	role := map[string]string{"self": "aktiv", "peer": "passiv"}
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		calls++
		if fail {
			return haStatus{}, errors.New("weg")
		}
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: role["self"]}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: role["peer"]}}}, nil
	}
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-a" {
		t.Fatalf("aktiv: %q", got)
	}
	h.tailnetTopologyOf(ctx)
	if calls != 1 {
		t.Errorf("zweiter Aufruf fragte neu: %d", calls)
	}
	// Rollentausch: nach Ablauf der Haltezeit gilt der neue Stand
	role["self"], role["peer"] = "passiv", "aktiv"
	h.tailnetTopoC.at = time.Now().Add(-tailnetTopoTTL - time.Second)
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-b" {
		t.Errorf("nach Rollentausch: %q", got)
	}
	// Wechsel des Spiegelschalters verwirft den Eintrag sofort
	h.SetMirror(MirrorInfo{On: true})
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-b" {
		t.Errorf("Spiegel an: %q", got)
	}
	role["self"], role["peer"] = "aktiv", "passiv"
	h.SetMirror(MirrorInfo{On: false})
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-a" {
		t.Errorf("nach Spiegelwechsel: %q", got)
	}
	// Fehler wird nicht gespeichert: nächster Aufruf fragt wieder
	h.tailnetTopoC.at = time.Time{}
	fail = true
	before := calls
	if !h.tailnetTopologyOf(ctx).Unknown {
		t.Error("Fehler ergab keinen unbekannten Zustand")
	}
	fail = false
	h.tailnetTopoC.errAt = time.Now().Add(-2 * tailnetErrTTL) // die 1-s-Merkzeit ist um
	if got := h.tailnetTopologyOf(ctx); got.Unknown || got.Active != "pdh-a" || calls != before+2 {
		t.Errorf("nach dem Fehler: %+v (Aufrufe %d)", got, calls-before)
	}
	if tailnetTopoTTL > 10*time.Second {
		t.Errorf("Haltezeit zu lang: %v", tailnetTopoTTL)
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

// Q1: aktiv -> Spiegel (Fehler) -> aktiv: der alte Eintrag aus der Zeit davor darf nicht wieder gelten.
func TestTailnetCacheNoStaleAfterMirrorError(t *testing.T) {
	ctx := context.Background()
	fail := false
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		if fail {
			return haStatus{}, errors.New("weg")
		}
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: "aktiv"}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: "passiv"}}}, nil
	}
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-a" {
		t.Fatalf("aktiv: %q", got)
	}
	h.SetMirror(MirrorInfo{On: true})
	fail = true
	if !h.tailnetTopologyOf(ctx).Unknown {
		t.Fatal("Spiegelphase mit Fehler: nicht unbekannt")
	}
	h.SetMirror(MirrorInfo{On: false})
	if got := h.tailnetTopologyOf(ctx); !got.Unknown || got.Active != "" {
		t.Errorf("zurück auf aktiv, Fehler besteht: alter Eintrag kam zurück: %+v", got)
	}
}

// Q1: Eine langsame ältere Abfrage überschreibt keinen neueren Eintrag.
func TestTailnetCacheSlowFetchDiscarded(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	var mu sync.Mutex
	n := 0
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first { // alter Stand: dieser Server aktiv, kommt erst spät zurück
			started <- struct{}{}
			<-release
			return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: "aktiv"}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: "passiv"}}}, nil
		}
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: "passiv"}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: "aktiv"}}}, nil
	}
	done := make(chan tailnetTopology)
	go func() { done <- h.tailnetTopologyOf(ctx) }()
	<-started
	h.SetMirror(MirrorInfo{On: true}) // Rollentausch, neuerer Stand
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-b" {
		t.Fatalf("neuer Stand: %q", got)
	}
	close(release)
	<-done
	if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-b" {
		t.Errorf("langsame alte Abfrage hat den neueren Eintrag überschrieben: %q", got)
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
		if err := h.saveTailnetValues(ctx, url.Values{}, topo); err == nil || !strings.Contains(err.Error(), "Verbundstatus nicht lesbar") {
			t.Errorf("%s: Speichern: %v", name, err)
		}
	}
}

// Q6: Gleichzeitige Abrufe teilen sich eine Abfrage; ein Fehler wird 1 s gemerkt (nicht länger).
func TestTailnetCacheSingleFlightAndErrorMemo(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	var mu sync.Mutex
	calls, fail := 0, false
	h := &Handler{}
	h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		mu.Lock()
		calls++
		f := fail
		mu.Unlock()
		<-release
		if f {
			return haStatus{}, errors.New("weg")
		}
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: "aktiv"}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: "passiv"}}}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := h.tailnetTopologyOf(ctx).Active; got != "pdh-a" {
				t.Errorf("Abruf: %q", got)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	mu.Lock()
	if calls != 1 {
		t.Errorf("gleichzeitige Abrufe fragten %d-mal", calls)
	}
	fail = true
	mu.Unlock()

	// Fehler: innerhalb 1 s kein neuer Abruf, danach wieder
	h.tailnetTopoC.at = time.Time{}
	h.tailnetTopoC.has = false
	if !h.tailnetTopologyOf(ctx).Unknown {
		t.Fatal("Fehler nicht unbekannt")
	}
	before := calls
	if !h.tailnetTopologyOf(ctx).Unknown || calls != before {
		t.Errorf("Fehler nicht kurz gemerkt (Abrufe %d)", calls-before)
	}
	h.tailnetTopoC.errAt = time.Now().Add(-2 * time.Second)
	h.tailnetTopologyOf(ctx)
	if calls != before+1 {
		t.Errorf("nach Ablauf kein neuer Abruf (%d)", calls-before)
	}
}

package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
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
	if err := h.saveTailnetValues(ctx, form, h.tailnetTopologyOf(ctx).Servers); err != nil {
		t.Fatal(err)
	}
	if got := h.terminalTailnetURL(ctx); got != "https://a.t-1.ts.net" {
		t.Errorf("eigener Name unter der pdh-ha-Kennung: %q", got)
	}
	// Ein Feld ohne bekannten Server wird nicht still verworfen.
	err := h.saveTailnetValues(ctx, url.Values{"tailnet.nirgendwo": {"https://x.t-1.ts.net"}}, h.tailnetTopologyOf(ctx).Servers)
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
	// pdh-ha nicht erreichbar: Spiegel unbekannt → kein Feld; aktiver Server nimmt seinen eigenen Namen
	for _, mirror := range []bool{true, false} {
		h := &Handler{}
		h.mirrorPeerFetch = func(context.Context) (haStatus, error) { return haStatus{}, errors.New("weg") }
		h.SetMirror(MirrorInfo{On: mirror})
		h.setUpdateSetting(ctx, keyTerminalTailnetPrefix+h.dataNetServerName(), "https://self.t-1.ts.net")
		want := "https://self.t-1.ts.net"
		if mirror {
			want = ""
		}
		if got := h.terminalTailnetURL(ctx); got != want {
			t.Errorf("pdh-ha weg, Spiegel=%v: %q, erwartet %q", mirror, got, want)
		}
	}
}

//go:build integration

package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Netz aus UniFi übernehmen mit den Wahlmöglichkeiten „als innerhalb“ und „Karten erlaubt“:
// Vorgabe aus (nichts ohne Klick), nur mit dem Recht für die Server-Einstellungen, nur private Bereiche.
func TestNetworkAdoptWithFlagsIntegration(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	keepCardNetsExplicit(t, h, pool)
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	name := "ZZ-Flags " + sfx
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM net_segments WHERE name LIKE $1`, "ZZ-Flags "+sfx+"%")
		h.forgetAuthNets()
	})
	row := func(n, sub, ext string) netSuggRow {
		return netSuggRow{Kind: netKindSegment, State: netStateNew, Source: "unifi", ExtID: ext,
			net: &netCtlNet{Name: n, Subnet: sub, ExtID: ext}}
	}
	flags := func(n string) (in, cards bool, found bool) {
		err := pool.QueryRow(ctx, `SELECT counts_inside, cards_allowed FROM net_segments WHERE name = $1`, n).Scan(&in, &cards)
		return in, cards, err == nil
	}

	// ohne Wahl: übernommen, aber keine Haken
	if err := h.netAdopt(ctx, []netSuggRow{row(name+" a", "10.97.1.0/24", "zz-a-"+sfx)}, true, netAdoptFlags{}); err != nil {
		t.Fatal(err)
	}
	if in, ca, ok := flags(name + " a"); !ok || in || ca {
		t.Errorf("ohne Wahl: found=%v inside=%v cards=%v", ok, in, ca)
	}
	// mit „innerhalb“
	if err := h.netAdopt(ctx, []netSuggRow{row(name+" b", "10.97.2.0/24", "zz-b-"+sfx)}, true, netAdoptFlags{Inside: true}); err != nil {
		t.Fatal(err)
	}
	if in, ca, _ := flags(name + " b"); !in || ca {
		t.Errorf("innerhalb: inside=%v cards=%v", in, ca)
	}
	if !func() bool {
		for _, p := range h.authNets(ctx).Inside {
			if p.Name == name+" b" {
				return true
			}
		}
		return false
	}() {
		t.Error("Zwischenspeicher nach dem Übernehmen nicht verworfen")
	}
	// mit „Karten erlaubt“ (und innerhalb)
	if err := h.netAdopt(ctx, []netSuggRow{row(name+" c", "10.97.3.0/24", "zz-c-"+sfx)}, true, netAdoptFlags{Inside: true, Cards: true}); err != nil {
		t.Fatal(err)
	}
	if in, ca, _ := flags(name + " c"); !in || !ca {
		t.Errorf("Karten: inside=%v cards=%v", in, ca)
	}
	// ohne das Recht für die Server-Einstellungen: abgelehnt, nichts übernommen (alles oder nichts)
	err := h.netAdopt(ctx, []netSuggRow{row(name+" d", "10.97.4.0/24", "zz-d-"+sfx)}, false, netAdoptFlags{Inside: true})
	if netAdoptKey(err, "") != "auth-perm" {
		t.Errorf("ohne Recht: %v", err)
	}
	if _, _, ok := flags(name + " d"); ok {
		t.Error("ohne Recht: Netz trotzdem angelegt")
	}
	// ohne Recht, aber ohne Wahl: wie bisher möglich
	if err := h.netAdopt(ctx, []netSuggRow{row(name+" e", "10.97.5.0/24", "zz-e-"+sfx)}, false, netAdoptFlags{}); err != nil {
		t.Fatal(err)
	}
	// nicht privater Bereich (öffentliche Adresse): Haken abgelehnt, nichts übernommen
	err = h.netAdopt(ctx, []netSuggRow{row(name+" f", "203.0.113.0/24", "zz-f-"+sfx)}, true, netAdoptFlags{Inside: true})
	if k := netAdoptKey(err, ""); !strings.HasPrefix(k, "auth-range:") {
		t.Errorf("öffentlicher Bereich: %v", err)
	}
	if _, _, ok := flags(name + " f"); ok {
		t.Error("öffentlicher Bereich: Netz trotzdem angelegt")
	}
	// ohne Bereich: Haken nicht möglich
	err = h.netAdopt(ctx, []netSuggRow{row(name+" g", "", "zz-g-"+sfx)}, true, netAdoptFlags{Inside: true})
	if k := netAdoptKey(err, ""); !strings.HasPrefix(k, "auth-range:") {
		t.Errorf("ohne Bereich: %v", err)
	}
	// Angleichen eines vorhandenen Netzes mit anderem Bereich: Haken neu gesetzt statt entfernt
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM net_segments WHERE name = $1`, name+" a").Scan(&id); err != nil {
		t.Fatal(err)
	}
	diff := netSuggRow{Kind: netKindSegment, State: netStateDiff, Source: "unifi", PDHID: id, ExtID: "zz-a-" + sfx,
		net: &netCtlNet{Name: name + " a", Subnet: "10.97.9.0/24", ExtID: "zz-a-" + sfx}}
	if err := h.netAdopt(ctx, []netSuggRow{diff}, true, netAdoptFlags{Inside: true}); err != nil {
		t.Fatal(err)
	}
	if in, _, _ := flags(name + " a"); !in {
		t.Error("Angleichen mit Wahl: kein Haken")
	}
	_ = http.StatusOK
}

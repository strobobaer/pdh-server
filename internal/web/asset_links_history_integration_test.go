//go:build integration

package web

import (
	"strings"
	"testing"
)

func TestAssetLinksHistoryMaskedIntegration(t *testing.T) {
	e := newAssetLinkEnv(t)
	dA, dB := e.dept("ALA "), e.dept("ALB ")
	stapler := e.asset("AL Stapler ", "vehicle", dB, "")
	hA := e.asset("AL Halle A ", "building", dA, "")
	adm := e.alActor("adm", "")
	if _, err := e.h.saveAssetLinks(adm, stapler, assetLinkInput{LocatedAt: hA}); err != nil {
		t.Fatal(err)
	}
	ra := e.alActor("ala", dA)

	view := func(actorIsAdmin bool) string {
		req := ra
		if actorIsAdmin {
			req = adm
		}
		rows, _ := e.h.recordHistoryAll(e.ctx, "infrastructure", hA)
		e.h.maskAssetLinkHistory(req, rows)
		var sb strings.Builder
		for _, r := range rows {
			sb.WriteString(r.Message + "|" + r.OldValue + "|" + r.NewValue + "\n")
		}
		return sb.String()
	}
	fremd := view(false)
	if !strings.Contains(fremd, assetLinkForeign+" steht jetzt hier") {
		t.Errorf("Person in A: %q", fremd)
	}
	if strings.Contains(fremd, "Stapler") || strings.Contains(fremd, stapler) {
		t.Errorf("Person in A sieht Namen oder Kennung: %q", fremd)
	}
	if got := view(true); !strings.Contains(got, "AL Stapler") || !strings.Contains(got, "steht jetzt hier") {
		t.Errorf("Administrator: %q", got)
	}

	// Reiter „Verknüpfungen“ an Halle A: eingehende Zeile ohne Namen für die Person in A
	groups := e.h.linkAssetGroups(ra, hA)
	if len(groups) != 1 || groups[0].Title != "Zugeordnete Betriebsmittel" || len(groups[0].Items) != 1 {
		t.Fatalf("Gruppen: %+v", groups)
	}
	it := groups[0].Items[0]
	if it.Label != assetLinkForeign || it.URL != "" || strings.Contains(it.Label+it.Sub, "Stapler") || strings.Contains(it.Label+it.Sub+it.URL, stapler) {
		t.Errorf("Zeile ohne Sicht: %+v", it)
	}
	if g := e.h.linkAssetGroups(adm, hA); len(g) != 1 || !strings.HasPrefix(g[0].Items[0].Label, "AL Stapler") || g[0].Items[0].URL != "/infrastructure/"+stapler {
		t.Errorf("Administrator-Gruppen: %+v", g)
	}

	// Stapler endgültig löschen: Auslöser schreibt „gelöschte Anlage steht nicht mehr hier“
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM infrastructure WHERE id = $1::uuid`, stapler); err != nil {
		t.Fatal(err)
	}
	after := view(false)
	if !strings.Contains(after, "gelöschte Anlage steht nicht mehr hier") {
		t.Errorf("nach dem Löschen: %q", after)
	}
	if strings.Contains(after, stapler) {
		t.Errorf("Kennung nach dem Löschen sichtbar: %q", after)
	}
}

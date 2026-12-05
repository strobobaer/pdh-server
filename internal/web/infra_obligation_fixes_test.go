package web

import (
	"strings"
	"testing"
)

// F8 und F9 (Anzeige): Neue Fassung nur, wenn der Server sie annähme; ersetzte Fassungen ohne „fällig“ und Warnsymbol;
// Überschrift des Überblicks.
func TestObligationFixTemplates(t *testing.T) {
	tmpl := loadTestTemplates(t)
	spec := obligationView{ID: "o3", InfraID: "n1", Kind: "specification", KindLabel: "Pflichtenheft", Title: "Pflichtenheft Presse", State: "none", StateLabel: "ohne Termin", StateClass: "b-gray",
		Status: "draft", StatusLabel: "Entwurf", Version: "1.0", Details: map[string]string{"doc_type": "pflichtenheft"}}
	mk := func(rt func(string) obligationRights, items ...obligationView) InfraDetailData {
		kinds := buildObligationKinds(items, rt)
		return InfraDetailData{Node: InfraNodeView{ID: "n1", Name: "Presse 3"}, Types: infraTypes, ObKinds: kinds, ObEditKinds: obligationEditKinds(kinds), Today: "2026-10-08"}
	}
	editOnly := func(string) obligationRights { return obligationRights{View: true, Edit: true} }
	editRelease := func(string) obligationRights { return obligationRights{View: true, Edit: true, Release: true} }
	for _, st := range []string{"released", "accepted"} {
		s := spec
		s.Status, s.StatusLabel = st, obligationStatusLabels[st]
		if out := renderPage(t, tmpl, "infra_detail", mk(editOnly, s)); strings.Contains(out, "/obligations/o3/new-version") {
			t.Errorf("%s: ohne Freigabe-Recht wird „Neue Fassung“ angeboten", st)
		}
		if out := renderPage(t, tmpl, "infra_detail", mk(editRelease, s)); !strings.Contains(out, "/obligations/o3/new-version") {
			t.Errorf("%s: mit Freigabe-Recht fehlt „Neue Fassung“", st)
		}
	}
	if out := renderPage(t, tmpl, "infra_detail", mk(editOnly, spec)); !strings.Contains(out, "/obligations/o3/new-version") {
		t.Error("Entwurf: Bearbeiten genügt für „Neue Fassung“")
	}

	// ersetzte Fassung: weder „fällig …“ noch Warnsymbol noch Zustandsfarbe
	old := spec
	old.ID, old.Status, old.StatusLabel, old.Version = "o5", "superseded", "Ersetzt", "0.9"
	old.State, old.StateLabel, old.StateClass, old.NextDue = "overdue", "seit 3 Tagen überfällig", "b-red", "01.01.2026"
	all := func(string) obligationRights { return obligationRights{View: true, Edit: true, Release: true, Delete: true} }
	out := renderPage(t, tmpl, "infra_detail", mk(all, spec, old))
	i := strings.Index(out, `<details class="ob-older">`)
	if i < 0 {
		t.Fatal("Frühere Fassungen fehlen")
	}
	older := out[i:]
	if j := strings.Index(older, "</details>"); j > 0 {
		older = older[:j]
	}
	if strings.Contains(older, "fällig 01.01.2026") || strings.Contains(older, "ti-alert-octagon") || strings.Contains(older, "ob-overdue") || strings.Contains(older, "überfällig") || strings.Contains(older, "b-red") { // auch das Abzeichen
		t.Errorf("ersetzte Fassung zeigt Fälligkeit oder Warnsymbol")
	}
	// eine offene Fassung mit Termin zeigt beides weiter
	cur := spec
	cur.State, cur.StateLabel, cur.StateClass, cur.NextDue = "overdue", "seit 3 Tagen überfällig", "b-red", "01.01.2026"
	out = renderPage(t, tmpl, "infra_detail", mk(all, cur))
	if !strings.Contains(out, "fällig 01.01.2026") || !strings.Contains(out, "ti-alert-octagon") {
		t.Errorf("offene Fassung ohne Fälligkeit oder Warnsymbol")
	}

	// Überblick: Nachweise statt GBU
	list := renderPage(t, tmpl, "infrastructure", InfraPageData{DueObligations: []obligationView{{ID: "o1", InfraID: "n1", Kind: "inspection", KindLabel: "Prüfpflicht", Title: "DGUV V3", State: "soon", StateLabel: "in 3 Tagen fällig", StateClass: "b-amber"}}})
	if !strings.Contains(list, "Fällige Prüfungen &amp; Nachweise") || strings.Contains(list, "GBU") {
		t.Error("Überschrift des Überblicks")
	}
}

package web

import (
	"strings"
	"testing"
)

// Die Liste zeigt links den Anlagenbaum, und mit ?group=infra die Gruppen in
// Baum-Reihenfolge mit Anzahl (Entwurf 5.3).
func TestWorkItemsRendersTreeAndGroups(t *testing.T) {
	a := workArea{
		Kind: workKinds["ticket"], Tab: "items", Chip: "open", Group: "infra",
		Items: cardsFor("1@p1", "2@p1", "3"),
	}
	a.InfraTree = infraTreeRows(testInfraTree(), infraCounts(a.Items), "")
	a.groupItems(testInfraTree())

	html := renderFragment(t, loadTestTemplates(t), "wa-items", a)
	for _, want := range []string{
		`class="wa-tree"`,            // Baum links
		`Alle Anlagen`,               // oberste Zeile
		`wa-tree-row`,                // Anlagenzeilen
		`wa-grp-switch`,              // Umschalter Liste/Infrastruktur
		`group=infra`,                // Adresse der Gruppenansicht
		`class="wa-grp"`,             // Gruppenkopf
		`Halle A › Linie 1 › Presse`, // Pfad im Gruppenkopf
		`Ohne Anlage`,                // letzte Gruppe
		`Vorgang 1`,                  // Zeile der Gruppe
		`data-rx-view="/tickets/1"`,  // Zeile bleibt anklickbar
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der Liste", want)
		}
	}
}

// Ohne Gruppierung bleibt die flache Tabelle – kein Gruppenkopf, aber der Baum.
func TestWorkItemsFlatWithoutGroups(t *testing.T) {
	a := workArea{Kind: workKinds["ticket"], Tab: "items", Chip: "open", Items: cardsFor("1@p1")}
	a.InfraTree = infraTreeRows(testInfraTree(), infraCounts(a.Items), "")
	html := renderFragment(t, loadTestTemplates(t), "wa-items", a)
	if strings.Contains(html, `class="wa-grp"`) {
		t.Error("ohne ?group=infra darf kein Gruppenkopf erscheinen")
	}
	if !strings.Contains(html, "Vorgang 1") {
		t.Error("die Zeile fehlt in der flachen Liste")
	}
	if !strings.Contains(html, `class="wa-tree"`) {
		t.Error("der Anlagenbaum fehlt")
	}
}

// Ohne Anlagen im Filter bleibt die Liste ohne Baum, aber vollständig.
func TestWorkItemsWithoutTree(t *testing.T) {
	a := workArea{Kind: workKinds["ticket"], Tab: "items", Chip: "open", Items: cardsFor("1")}
	html := renderFragment(t, loadTestTemplates(t), "wa-items", a)
	if strings.Contains(html, `class="wa-tree"`) {
		t.Error("ohne Anlagen darf kein leerer Baum erscheinen")
	}
	if !strings.Contains(html, "Vorgang 1") {
		t.Error("die Zeile fehlt")
	}
	// Ohne Baum darf die Liste nicht in der 230 px breiten Baumspalte landen.
	if !strings.Contains(html, `class="wa-split wa-notree"`) {
		t.Error("ohne Baum fehlt wa-notree an .wa-split")
	}
	css := renderFragment(t, loadTestTemplates(t), "work-style", a)
	for _, want := range []string{
		`.wa-split.wa-notree{grid-template-columns:minmax(0,1fr)}`,
		// mit und ohne Baum: die Vorschau (im HTML vor der Liste) steht rechts, nicht in der breiten Mitte
		`.wa-split>.wa-peek{order:2}.wa-split.wa-notree{grid-template-columns:minmax(0,1fr) 340px}`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("Regel fehlt: %s", want)
		}
	}
}

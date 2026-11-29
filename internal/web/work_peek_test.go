package web

import (
	"strings"
	"testing"
)

// Die Vorschau rechts (Entwurf 5.3): Kopf, Schilder, Eckdaten, Weg zur
// Detailseite. Geladen wird sie von /work/{kind}/{id}/peek in #wa-peek.
func TestWorkPeekRendersHeadAndFacts(t *testing.T) {
	a := workPeekData{
		Kind: workKinds["ticket"], ID: "t1", Title: "Pumpe leckt",
		Status: "open", StatusLabel: "Offen", StatusClass: "b-blue",
		Priority: "high", PriorityLabel: "hoch", PriorityClass: "b-amber",
		InfraName: "Presse", Who: "Anna Muster", Created: "vor 3 Tagen",
		Due: "02.12.2026", Overdue: true, HasPrio: true, HasDue: true,
		URL: "/tickets/t1",
	}
	html := renderFragment(t, loadTestTemplates(t), "wa-peek", a)
	for _, want := range []string{
		`class="wa-peek-title"`, // Titel
		`class="wa-peek-kind"`,  // Art des Vorgangs
		`Pumpe leckt`,
		`Offen`,              // Status
		`hoch`,               // Priorität
		`überfällig`,         // Schild
		`Presse`,             // Anlage
		`Anna Muster`,        // Zuständig
		`vor 3 Tagen`,        // Gemeldet
		`02.12.2026`,         // Termin
		`href="/tickets/t1"`, // Weg zur Detailseite
		`Öffnen`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der Vorschau", want)
		}
	}
}

// Rüstzeiten haben weder Priorität noch Termin – die Zeilen entfallen.
func TestWorkPeekHidesPriorityAndDue(t *testing.T) {
	a := workPeekData{
		Kind: workKinds["setup"], ID: "s1", Title: "RZ-0007 · Umrüsten",
		Status: "running", StatusLabel: "Rüsten", StatusClass: "b-blue",
		InfraName: "Presse", Who: "Bernd", Created: "vor 5 Minuten",
		HasPrio: false, HasDue: false, URL: "/setup/s1",
	}
	html := renderFragment(t, loadTestTemplates(t), "wa-peek", a)
	if strings.Contains(html, "Priorität") {
		t.Error("ohne Priorität darf kein Prioritäts-Schild erscheinen")
	}
	if strings.Contains(html, "<dt>Termin</dt>") {
		t.Error("ohne Termin darf keine Termin-Zeile erscheinen")
	}
	for _, want := range []string{"RZ-0007 · Umrüsten", "Rüsten", "Bernd", `href="/setup/s1"`} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der Vorschau", want)
		}
	}
}

// Die Liste bringt das Ziel und den Verweis, der die Vorschau füllt.
func TestWorkItemsLinksPeek(t *testing.T) {
	a := workArea{Kind: workKinds["ticket"], Tab: "items", Chip: "open", Items: cardsFor("1@p1")}
	html := renderFragment(t, loadTestTemplates(t), "wa-items", a)
	for _, want := range []string{
		`id="wa-peek"`,                 // rechte Spalte
		`hx-target="#wa-peek"`,         // Ausgabeziel
		`hx-get="/work/ticket/1/peek"`, // Adresse der Vorschau
		`href="/tickets/1"`,            // ohne Skript bleibt der Link
		`class="wa-title-link"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("%q fehlt in der Liste", want)
		}
	}
}

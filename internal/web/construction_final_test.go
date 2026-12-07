package web

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// W13: Locked kennt jede Schreibweise einer Kennung, die PostgreSQL als uuid annimmt – eine
// Anfrage mit Großbuchstaben, Klammern oder ohne Bindestriche umgeht die Sperre nicht.
func TestConstructionFinalLockedSpellings(t *testing.T) {
	const id = "0a1b2c3d-4e5f-6789-abcd-ef0123456789"
	cs := constructionSight{Blocked: map[string]bool{id: true}}
	for _, in := range []string{
		id,
		strings.ToUpper(id),
		"{" + id + "}",
		strings.ReplaceAll(id, "-", ""),
		"urn:uuid:" + strings.ToUpper(id),
		"  " + id + " ",
	} {
		if !cs.Locked(in) {
			t.Errorf("Locked(%q) = false, erwartet true", in)
		}
	}
	if cs.Locked("") || cs.Locked("0a1b2c3d-4e5f-6789-abcd-ef0123456780") || cs.Locked("kein-uuid") {
		t.Error("Locked: Leere, fremde oder ungültige Kennung darf nicht gesperrt sein")
	}
	if !(constructionSight{Broken: true}).Locked("kein-uuid") {
		t.Error("Locked: bei Ladefehler ist jede Anlage gesperrt")
	}
}

// W14: ein verminderter Stand (Ladefehler, früherer Stand dient weiter) gibt weder Mitgliedschaft
// noch Sonderrecht frei – auch dann nicht, wenn die Rechteprüfung „ja“ sagt.
func TestConstructionFinalDegradedSnapshot(t *testing.T) {
	snap := testConstructionSnap()
	snap.Degraded = true
	yes := func(string, string) bool { return true }
	s := constructionSightFrom(snap, "mitglied", yes)
	if s.Broken {
		t.Error("ein verminderter Stand ist nicht Broken (Sperre je Anlage bleibt)")
	}
	for id, in := range snap.Infra {
		if !s.Locked(id) || s.Member[id] || s.Open[id] {
			t.Errorf("%s: gesperrt=%v mitglied=%v offen=%v, erwartet gesperrt ohne Freigaben", id, s.Locked(id), s.Member[id], s.Open[id])
		}
		if constructionSees(snap, in, "mitglied", yes) {
			t.Errorf("%s: constructionSees gibt bei verminderter Stand frei", id)
		}
	}
}

// W15: „Investitionen“ (Open) hebt nur die Abteilungsgrenze der üblichen Bearbeiten-Rechte auf – das
// Sonderrecht, „Investitionen“ selbst und die Bereichsadministration (Entwurf 4.2) bleiben an die
// Abteilung der Anlage gebunden, auch für ein Mitglied mit „Investitionen“.
func TestConstructionFinalOpenScope(t *testing.T) {
	cs := constructionSight{
		Blocked: map[string]bool{},
		Open:    map[string]bool{"anlage": true},
	}
	// die Rolle hat das Recht nur in einer fremden Abteilung: „irgendwo“ (nil) ja, in der Abteilung der Anlage nein
	has := func(depts []string) bool { return len(depts) == 0 }
	for perm, want := range map[string]bool{
		"faults.edit":          true,
		"infrastructure.edit":  true,
		permConstruction:       false,
		permInvest:             false,
		"infrastructure.admin": false,
		"faults.admin":         false,
	} {
		got := recordPermDecideFor(cs, "anlage", "fault", perm, []string{"abt-a"}, nil, has)
		if got != want {
			t.Errorf("%s: mit „Investitionen“ %v, erwartet %v", perm, got, want)
		}
	}
	// ohne „Investitionen“ gilt für jedes Recht die Abteilung
	if recordPermDecideFor(constructionSight{}, "anlage", "fault", "faults.edit", []string{"abt-a"}, nil, has) {
		t.Error("ohne „Investitionen“ darf die Abteilungsgrenze nicht fallen")
	}
}

// Klein: die Ablehnung einer Anlage im Bau erscheint in der Sprache der Person.
func TestConstructionFinalGateDenyTranslated(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	r := httptest.NewRequest("GET", "/infrastructure/x", nil)
	r.Header.Set("Accept-Language", "en")
	w := httptest.NewRecorder()
	gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
	if got := w.Body.String(); !strings.Contains(got, "under construction") || strings.Contains(got, "ist im Bau") {
		t.Errorf("Ablehnung nicht übersetzt: %q", got)
	}
	r = httptest.NewRequest("GET", "/infrastructure/x", nil)
	w = httptest.NewRecorder()
	gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
	if !strings.Contains(w.Body.String(), "ist im Bau") {
		t.Errorf("deutsch ist der Rückfall: %q", w.Body.String())
	}
}

package web

import (
	"context"
	"testing"
)

// Nach der Anmeldung: Startseite, auf Wunsch der Leitstand; ein aufgerufenes Ziel
// bleibt. Die Wahl übersteht das Speichern der anderen Oberflächen-Einstellungen.
func TestAfterLoginStartPage(t *testing.T) {
	if got := sanitizeAreaPrefs(uiAreaPrefs{Start: startPageLeitstand}).Start; got != startPageLeitstand {
		t.Fatalf("Wahl geht beim Prüfen verloren: %q", got)
	}
	if got := sanitizeAreaPrefs(uiAreaPrefs{Start: "https://example.org"}).Start; got != "" {
		t.Errorf("unbekannter Wert bleibt: %q", got)
	}
	h := &Handler{}
	ctx := context.Background()
	if got := h.afterLogin(ctx, "u1", "/"); got != "/" {
		t.Errorf("ohne Wahl: %q", got)
	}
	if got := h.afterLogin(ctx, "u1", "/faults"); got != "/faults" {
		t.Errorf("aufgerufene Seite bleibt: %q", got)
	}
}

// Prüfung der eigenen Wahl: Start nur Dashboard/Leitstand, Rücksprung zusätzlich „aus“.
func TestSanitizeStartIdle(t *testing.T) {
	p := sanitizeAreaPrefs(uiAreaPrefs{Start: startPageDashboard, Idle: idleChoiceOff})
	if p.Start != startPageDashboard || p.Idle != idleChoiceOff {
		t.Errorf("gültige Wahl verloren: %+v", p)
	}
	p = sanitizeAreaPrefs(uiAreaPrefs{Start: "off", Idle: "//evil"})
	if p.Start != "" || p.Idle != "" {
		t.Errorf("ungültige Wahl bleibt: %+v", p)
	}
}

// Vorrang: eigene Wahl (nur mit Recht) > Abteilung > bisheriges Verhalten (leer).
func TestEffectiveChoicesPriority(t *testing.T) {
	cases := []struct {
		name         string
		own          uiAreaPrefs
		may          bool
		dStart, dIdl string
		wantS, wantI string
	}{
		{"nichts eingestellt", uiAreaPrefs{}, false, "", "", "", ""},
		{"nur Abteilung", uiAreaPrefs{}, true, "dashboard", "leitstand", "dashboard", "leitstand"},
		{"eigene Wahl mit Recht schlägt Abteilung", uiAreaPrefs{Start: "leitstand", Idle: "dashboard"}, true, "dashboard", "leitstand", "leitstand", "dashboard"},
		{"Recht entzogen: Abteilung gilt", uiAreaPrefs{Start: "leitstand", Idle: "dashboard"}, false, "dashboard", "leitstand", "dashboard", "leitstand"},
		{"Recht entzogen, Abteilung ohne Angabe: bisheriges Verhalten", uiAreaPrefs{Start: "leitstand", Idle: "leitstand"}, false, "", "", "", ""},
		{"eigene Wahl aus: kein Rücksprung trotz Abteilung", uiAreaPrefs{Idle: "off"}, true, "", "leitstand", "", ""},
		{"Abteilung aus: kein Rücksprung", uiAreaPrefs{}, false, "", "off", "", ""},
		{"eigene Wahl leer: Abteilung gilt je Feld", uiAreaPrefs{Start: "leitstand"}, true, "dashboard", "leitstand", "leitstand", "leitstand"},
		{"unbekannter Abteilungswert fällt zurück", uiAreaPrefs{}, false, "bogus", "bogus", "", ""},
	}
	for _, c := range cases {
		got := effectiveChoices(c.own, c.may, c.dStart, c.dIdl)
		if got.Start != c.wantS || got.Idle != c.wantI {
			t.Errorf("%s: Start %q / Rücksprung %q, want %q / %q", c.name, got.Start, got.Idle, c.wantS, c.wantI)
		}
	}
}

// Ziele: Dashboard „/“, Leitstand „/leitstand“, sonst keines.
func TestChoiceTarget(t *testing.T) {
	for in, want := range map[string]string{"dashboard": "/", "leitstand": "/leitstand", "": "", "off": "", "x": ""} {
		if got := choiceTarget(in); got != want {
			t.Errorf("choiceTarget(%q) = %q, want %q", in, got, want)
		}
	}
}

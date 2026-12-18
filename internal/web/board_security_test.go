package web

import (
	"context"
	"testing"
)

// Am Leitstand gilt „privat = Kartennetz“ nicht mehr von selbst (Sicherheitspaket 2).
func TestBoardPlaceRule(t *testing.T) {
	priv := requestOrigin{Inside: true, CardNet: true}
	out := requestOrigin{}
	explicit := authNetConfig{CardsExplicit: true, CardsBad: true}
	cases := []struct {
		name   string
		cfg    authNetConfig
		o      requestOrigin
		paired bool
		legacy bool
		want   bool
		text   string
	}{
		{"privat ohne ausdrückliche Kartennetze", authNetConfig{}, priv, false, false, false, msgBoardNoCardNets},
		{"privat mit Rückfall", authNetConfig{}, priv, false, true, true, ""},
		{"privat mit ausdrücklichem Kartennetz", explicit, priv, false, false, true, ""},
		{"gekoppeltes Terminal", authNetConfig{}, out, true, false, true, ""},
		{"von außen nie", explicit, out, false, true, false, msgCardPlace},
		{"gestörte Einstellung", authNetConfig{Broken: true}, priv, true, true, false, msgCardBroken},
	}
	for _, c := range cases {
		got, why := boardPlaceRule(c.cfg, c.o, c.paired, c.legacy)
		if got != c.want || why != c.text {
			t.Errorf("%s: %v %q, erwartet %v %q", c.name, got, why, c.want, c.text)
		}
	}
}

func TestBoardPickWithoutCardDefaultOff(t *testing.T) {
	h := &Handler{}
	if h.boardPickWithoutCardAllowed(context.Background()) {
		t.Fatal("ohne Datenbank muss die Auswahl aus sein")
	}
	h.boardPickFn = func(context.Context) bool { return true }
	if !h.boardPickWithoutCardAllowed(context.Background()) {
		t.Fatal("Hook wird nicht beachtet")
	}
}

func TestBoardMayActFailsClosed(t *testing.T) {
	h := &Handler{}
	if h.boardMayAct(context.Background(), nil, "fault", "x", "accept") {
		t.Fatal("ohne Handelnde darf nichts gehen")
	}
}

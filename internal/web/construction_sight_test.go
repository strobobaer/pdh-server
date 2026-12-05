package web

import (
	"context"
	"errors"
	"testing"
	"time"
)

func testConstructionSnap() *constructionSnapshot {
	return &constructionSnapshot{
		Infra: map[string]constructionInfo{
			"Linie":  {ProjectID: "P", RootID: "Linie", DeptID: "D1"},
			"Presse": {ProjectID: "P", RootID: "Linie", DeptID: "D1"},
		},
		People: map[string]map[string]bool{"P": {"mitglied": true}},
		Lead:   map[string]string{"P": "leiter"},
		Name:   map[string]string{"P": "Neue Linie"},
	}
}

func TestConstructionSightFrom(t *testing.T) {
	// has: Recht -> Abteilungen ("*" = überall)
	mayOf := func(has map[string][]string) func(perm, dept string) bool {
		return func(perm, dept string) bool {
			ds, ok := has[perm]
			if !ok {
				return false
			}
			for _, d := range ds {
				if d == "*" || dept == "" || d == dept {
					return true
				}
			}
			return false
		}
	}
	cases := []struct {
		name                 string
		uid                  string
		has                  map[string][]string
		blocked, member, opn bool
	}{
		{"Nicht-Mitglied ohne Rechte", "fremd", nil, true, false, false},
		{"Nicht-Mitglied mit Fachrechten überall", "fremd", map[string][]string{"faults.view": {"*"}}, true, false, false},
		{"Mitglied", "mitglied", nil, false, true, false},
		{"Mitglied mit Investitionen in der Abteilung", "mitglied", map[string][]string{permInvest: {"D1"}}, false, true, true},
		{"Mitglied mit Investitionen überall", "mitglied", map[string][]string{permInvest: {"*"}}, false, true, true},
		{"Mitglied mit Investitionen nur in anderer Abteilung", "mitglied", map[string][]string{permInvest: {"D2"}}, false, true, false},
		{"Sonderrecht in der Abteilung der Anlage", "fremd", map[string][]string{permConstruction: {"D1"}}, false, false, false},
		{"Sonderrecht überall", "fremd", map[string][]string{permConstruction: {"*"}}, false, false, false},
		{"Sonderrecht in anderer Abteilung", "fremd", map[string][]string{permConstruction: {"D2"}}, true, false, false},
		{"ohne Person", "", map[string][]string{permInvest: {"*"}}, true, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := constructionSightFrom(testConstructionSnap(), c.uid, mayOf(c.has))
			for _, id := range []string{"Linie", "Presse"} {
				if s.Blocked[id] != c.blocked || s.Member[id] != c.member || s.Open[id] != c.opn {
					t.Errorf("%s: gesperrt=%v mitglied=%v offen=%v, erwartet %v %v %v",
						id, s.Blocked[id], s.Member[id], s.Open[id], c.blocked, c.member, c.opn)
				}
				if s.Locked(id) != c.blocked {
					t.Errorf("%s: Locked=%v, erwartet %v", id, s.Locked(id), c.blocked)
				}
			}
			if s.Locked("") || s.Locked("andere-anlage") {
				t.Error("Anlage ohne Bau darf nie gesperrt sein")
			}
			if s.Active() != c.blocked {
				t.Errorf("Active=%v, erwartet %v", s.Active(), c.blocked)
			}
			if s.Broken {
				t.Error("Broken ohne Fehler")
			}
			if s.Root["Presse"] != "Linie" || s.Root["Linie"] != "Linie" {
				t.Errorf("Root = %v", s.Root)
			}
		})
	}
	if s := constructionSightFrom(nil, "x", func(string, string) bool { return true }); !s.Broken || !s.Locked("x") {
		t.Error("ohne Stand muss alles gesperrt sein")
	}
}

func newTestConstructionHandler(load func(context.Context) (*constructionSnapshot, error)) (*Handler, *time.Time) {
	clock := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	h := &Handler{construction: &constructionCache{load: load}}
	h.construction.now = func() time.Time { return clock }
	return h, &clock
}

func TestConstructionFailsClosed(t *testing.T) {
	calls := 0
	failing := true
	h, clock := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) {
		calls++
		if failing {
			return nil, errors.New("Datenbank weg")
		}
		return testConstructionSnap(), nil
	})
	ctx := context.Background()

	// kein früherer Stand: gesperrt
	s := h.constructionSightFor(ctx, "mitglied", "admin")
	if !s.Broken || !s.Locked("x") || s.Locked("") || !s.Active() {
		t.Fatalf("ohne Stand: Broken=%v Locked(x)=%v Locked(\"\")=%v", s.Broken, s.Locked("x"), s.Locked(""))
	}

	// Stand geladen
	failing = false
	h.forgetConstruction()
	s = h.constructionSightFor(ctx, "mitglied", "admin")
	if s.Broken || !s.Member["Presse"] {
		t.Fatalf("Stand nicht geladen: %+v", s)
	}
	n := calls

	// Ladefehler mit früherem Stand: der frühere Stand gilt
	failing = true
	*clock = clock.Add(constructionTTL + time.Second)
	s = h.constructionSightFor(ctx, "mitglied", "admin")
	if calls != n+1 {
		t.Fatalf("Ablauf sollte neu laden: %d -> %d", n, calls)
	}
	if s.Broken || !s.Member["Presse"] {
		t.Fatalf("früherer Stand gilt nicht: %+v", s)
	}
	// nicht bei jedem Aufruf neu hämmern
	h.constructionSightFor(ctx, "mitglied", "admin")
	if calls != n+1 {
		t.Fatalf("nach Fehler sofort wieder geladen: %d", calls)
	}

	// forgetConstruction: wird neu geladen
	failing = false
	h.forgetConstruction()
	h.constructionSightFor(ctx, "mitglied", "admin")
	if calls != n+2 {
		t.Fatalf("nach forget nicht neu geladen: %d", calls)
	}

	// ohne Zwischenspeicher: gesperrt
	if s := (&Handler{}).constructionSightFor(ctx, "mitglied", "admin"); !s.Broken {
		t.Error("ohne Zwischenspeicher muss gesperrt sein")
	}
}

func TestConstructionSnapCache(t *testing.T) {
	calls := 0
	h, clock := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) {
		calls++
		return testConstructionSnap(), nil
	})
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := h.constructionSnap(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("innerhalb 30 s %d Ladevorgänge", calls)
	}
	*clock = clock.Add(constructionTTL - time.Second)
	_, _ = h.constructionSnap(ctx)
	if calls != 1 {
		t.Fatalf("vor Ablauf neu geladen: %d", calls)
	}
	*clock = clock.Add(2 * time.Second)
	_, _ = h.constructionSnap(ctx)
	if calls != 2 {
		t.Fatalf("nach Ablauf nicht neu geladen: %d", calls)
	}
}

func TestConstructionExemptTypes(t *testing.T) {
	want := map[string]bool{"project": true, "it_asset": true, "meter": true}
	if len(constructionExempt) != len(want) {
		t.Fatalf("constructionExempt = %v", constructionExempt)
	}
	for k, why := range constructionExempt {
		if !want[k] {
			t.Errorf("unerwarteter Schlüssel %q", k)
		}
		if why == "" {
			t.Errorf("%q ohne Grund", k)
		}
		if _, ok := scopeTables[k]; !ok {
			t.Errorf("%q steht nicht in scopeTables", k)
		}
	}
	if _, ok := constructionExempt[esppdhRef]; ok {
		t.Error("ESPPDH-Geräte müssen gesperrt bleiben (Festlegung 14)")
	}
	if esppdhRef != "esppdh_device" {
		t.Errorf("esppdhRef = %q", esppdhRef)
	}
}

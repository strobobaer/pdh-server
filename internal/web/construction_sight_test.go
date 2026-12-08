package web

import (
	"context"
	"errors"
	"net/http"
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

	// Ladefehler mit früherem Stand: der frühere Stand dient weiter, aber ohne Freigaben –
	// Mitgliedschaft und Sonderrecht gelten nicht mehr, die Sperre bleibt (W14)
	failing = true
	*clock = clock.Add(constructionTTL + time.Second)
	s = h.constructionSightFor(ctx, "mitglied", "admin")
	if calls != n+1 {
		t.Fatalf("Ablauf sollte neu laden: %d -> %d", n, calls)
	}
	if s.Broken || s.Member["Presse"] || s.Open["Presse"] || !s.Locked("Presse") || !s.Locked("Linie") {
		t.Fatalf("früherer Stand ohne Freigaben erwartet (Sperre bleibt, kein Mitglied): %+v", s)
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

// Ladefehler: verworfener Stand nie als Rückfall, früherer Stand höchstens constructionMaxStale.
func TestConstructionFallbackLimits(t *testing.T) {
	ctx := context.Background()
	failing := false
	calls := 0
	h, clock := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) {
		calls++
		if failing {
			return nil, errors.New("Datenbank weg")
		}
		return testConstructionSnap(), nil
	})
	sight := func() constructionSight { return h.constructionSightFor(ctx, "mitglied", "admin") }
	advance := func(d time.Duration) { *clock = clock.Add(d) }

	// (a) Ladefehler nach forget: Broken, kein Rückfall auf den verworfenen Stand
	if s := sight(); s.Broken {
		t.Fatal("erstes Laden sollte gehen")
	}
	h.forgetConstruction()
	failing = true
	if s := sight(); !s.Broken || !s.Locked("Presse") {
		t.Fatalf("nach forget und Ladefehler muss gesperrt sein: %+v", s)
	}
	// ... und auch in der Pause bleibt es gesperrt, ohne neu zu laden
	n := calls
	advance(time.Second)
	if s := sight(); !s.Broken || calls != n {
		t.Fatalf("Pause: Broken=%v, Ladevorgänge %d -> %d", s.Broken, n, calls)
	}
	// erst ein erfolgreiches Laden hebt es auf
	failing = false
	advance(constructionRetry)
	if s := sight(); s.Broken || !s.Member["Presse"] {
		t.Fatalf("nach erfolgreichem Laden: %+v", s)
	}

	// (b) ohne forget: innerhalb von 2 min alter Stand, danach Broken – auch mit Neuversuchen alle 5 s
	failing = true
	advance(constructionTTL + time.Second)
	if s := sight(); s.Broken {
		t.Fatal("innerhalb der Höchstdauer gilt der frühere Stand")
	}
	for elapsed := constructionTTL + time.Second; elapsed < constructionMaxStale-constructionRetry; elapsed += constructionRetry {
		advance(constructionRetry)
		if s := sight(); s.Broken {
			t.Fatalf("nach %v noch der frühere Stand erwartet", elapsed)
		}
	}
	for i := 0; i < 4; i++ {
		advance(constructionRetry)
	}
	if s := sight(); !s.Broken || !s.Locked("Presse") {
		t.Fatalf("nach %v Dauerfehler muss gesperrt sein: %+v", constructionMaxStale, s)
	}
	// danach wieder normal
	failing = false
	advance(constructionRetry)
	if s := sight(); s.Broken || !s.Member["Presse"] {
		t.Fatalf("nach erfolgreichem Lauf wieder normal erwartet: %+v", s)
	}
}

// Ohne früheren Stand: nach einem Fehler erst nach der Pause neu versuchen.
func TestConstructionRetryPauseWithoutSnapshot(t *testing.T) {
	calls := 0
	h, clock := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) {
		calls++
		return nil, errors.New("Datenbank weg")
	})
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if s := h.constructionSightFor(ctx, "u", "admin"); !s.Broken {
			t.Fatal("ohne Stand muss alles gesperrt sein")
		}
	}
	if calls != 1 {
		t.Fatalf("%d Ladeversuche in der Pause", calls)
	}
	*clock = clock.Add(constructionRetry + time.Second)
	h.constructionSightFor(ctx, "u", "admin")
	if calls != 2 {
		t.Fatalf("nach der Pause nicht neu versucht: %d", calls)
	}
}

// Der Lader bekommt einen nicht abgebrochenen Kontext mit Frist, auch bei abgebrochenem Aufruf.
func TestConstructionLoadContext(t *testing.T) {
	var gotErr error
	var hasDeadline bool
	h, _ := newTestConstructionHandler(func(ctx context.Context) (*constructionSnapshot, error) {
		gotErr = ctx.Err()
		_, hasDeadline = ctx.Deadline()
		return testConstructionSnap(), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := h.constructionSightFor(ctx, "mitglied", "admin")
	if s.Broken || !s.Member["Presse"] {
		t.Fatalf("abgebrochener Aufruf darf das Laden nicht scheitern lassen: %+v", s)
	}
	if gotErr != nil || !hasDeadline {
		t.Fatalf("Lader-Kontext: Fehler=%v Frist=%v", gotErr, hasDeadline)
	}
}

// Gast (ohne Person) und fehlende Rechteprüfung: kein Recht, auch wenn die Prüfung alles erlaubte.
func TestConstructionGuestAndNoRbac(t *testing.T) {
	allow := func(string, []string) bool { return true }
	if constructionMayFor("", allow)(permConstruction, "D1") || constructionMayFor("", allow)(permInvest, "") {
		t.Error("ohne Person darf nie ein Recht gelten")
	}
	if constructionMayFor("u", nil)(permConstruction, "D1") {
		t.Error("ohne Rechteprüfung darf kein Recht gelten")
	}
	if !constructionMayFor("u", allow)(permConstruction, "D1") {
		t.Error("mit Person und Prüfung muss das Recht gelten")
	}
	// Gast sieht mit Sonderrecht-Prüfung „erlaubt“ trotzdem nichts
	s := constructionSightFrom(testConstructionSnap(), "", constructionMayFor("", allow))
	if !s.Blocked["Linie"] || !s.Blocked["Presse"] {
		t.Errorf("Gast: %+v", s)
	}
	// Handler ohne rbac: Mitglied bleibt Mitglied, Nicht-Mitglied gesperrt
	h, _ := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) { return testConstructionSnap(), nil })
	if s := h.constructionSightFor(context.Background(), "fremd", "admin"); !s.Blocked["Presse"] {
		t.Errorf("ohne rbac muss gesperrt sein: %+v", s)
	}
	r, _ := http.NewRequest("GET", "/", nil)
	if s := h.constructionSight(r); !s.Blocked["Presse"] || s.Member["Presse"] {
		t.Errorf("Anfrage ohne Person: %+v", s)
	}
}

// Ein langsames, gescheitertes Laden (Uhr läuft während des Ladens) verlangt trotzdem die Pause:
// die wartenden Anfragen laden nicht der Reihe nach erneut.
func TestConstructionRetryPauseAfterSlowLoad(t *testing.T) {
	calls := 0
	var clock *time.Time
	h, c := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) {
		calls++
		*clock = clock.Add(constructionLoadTimeout) // das Laden dauert bis zur Frist
		return nil, errors.New("Datenbank hängt")
	})
	clock = c
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		if s := h.constructionSightFor(ctx, "u", "admin"); !s.Broken {
			t.Fatal("ohne Stand muss alles gesperrt sein")
		}
	}
	if calls != 1 {
		t.Fatalf("%d Ladeversuche nach einem langsamen Fehler, erwartet 1", calls)
	}
}

// Die Altersgrenze zählt ab dem Ende des letzten erfolgreichen Ladens.
func TestConstructionMaxStaleFromEndOfLoad(t *testing.T) {
	slow := false
	failing := false
	var clock *time.Time
	h, c := newTestConstructionHandler(func(context.Context) (*constructionSnapshot, error) {
		if slow {
			*clock = clock.Add(constructionLoadTimeout / 2)
		}
		if failing {
			return nil, errors.New("weg")
		}
		return testConstructionSnap(), nil
	})
	clock = c
	ctx := context.Background()
	slow = true
	h.constructionSightFor(ctx, "mitglied", "admin") // Laden endet 2,5 s später
	slow, failing = false, true
	*clock = clock.Add(constructionMaxStale - time.Second) // 1 s vor der Grenze, vom Ende des Ladens an gerechnet
	if s := h.constructionSightFor(ctx, "mitglied", "admin"); s.Broken {
		t.Fatal("kurz vor der Altersgrenze gilt der frühere Stand noch")
	}
	*clock = clock.Add(2 * time.Second)
	if s := h.constructionSightFor(ctx, "mitglied", "admin"); !s.Broken {
		t.Fatal("nach der Altersgrenze muss gesperrt sein")
	}
}

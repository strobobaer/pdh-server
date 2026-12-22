package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Korrekturrunde 2 der Schlussprüfung (0.82.112): je Punkt G1–G10 die Tests.

// ---- G1: öffentliche IPv6 von außen zweistufig (je Adresse und je /64) ----

func TestSenderKeysIPv6TwoLevels(t *testing.T) {
	out := func(s string) requestOrigin { return classifyOrigin(mustAddr(s), viaProxy, authNetConfig{}) }
	o := out("2001:db8:1:2::5")
	if got := senderKey(o); got != "absender:2001:db8:1:2::5" {
		t.Fatalf("je Adresse: %q", got)
	}
	keys := senderKeys(o)
	if len(keys) != 2 || keys[0] != "absender:2001:db8:1:2::5" || keys[1] != "absender-netz:2001:db8:1:2::/64" {
		t.Fatalf("zweistufig: %q", keys)
	}
	if k := senderKeys(out("2001:db8:1:2:ffff::9")); k[1] != keys[1] || k[0] == keys[0] {
		t.Errorf("gleiches /64, andere Adresse: %q", k)
	}
	// IPv4, Firmennetz, Tailnet, Link-Local: nur die volle Adresse
	for _, o := range []requestOrigin{out("203.0.113.7"), classifyOrigin(mustAddr("fd00:20::5"), viaDirect, authNetConfig{}),
		classifyOrigin(mustAddr("fd7a:115c:a1e0:ab12::5"), viaDirect, authNetConfig{}), classifyOrigin(mustAddr("fe80::1"), viaDirect, authNetConfig{})} {
		if k := senderKeys(o); len(k) != 1 || k[0] != senderKey(o) {
			t.Errorf("%v: %q", o.Addr, k)
		}
	}
}

// Ein einzelnes Gerät mit altem Passwort sperrt nur sich selbst, nicht das ganze /64. Wer dagegen je
// Versuch eine neue Adresse nimmt, läuft in die höhere Grenze des /64.
func TestCheckPasswordIPv6NetLimit(t *testing.T) {
	h, _, _ := authTestHandler(t)
	for i := 0; i < senderMaxFails; i++ {
		h.checkPassword(outsideReq("2001:db8:7:7::1"), fmt.Sprintf("zz-alt-%d", i), "falsch", "passwort")
	}
	if out := h.checkPassword(outsideReq("2001:db8:7:7::1"), "zz-brems", "richtig", "passwort"); !out.Blocked() {
		t.Fatalf("das Gerät selbst ist gesperrt: %+v", out)
	}
	if out := h.checkPassword(outsideReq("2001:db8:7:7::2"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("Kollege im selben /64 bleibt frei: %+v", out)
	}
	// wechselnde Adressen: höchstens senderNetMaxFails Fehlversuche im /64
	h2, _, _ := authTestHandler(t)
	for i := 0; i < senderNetMaxFails; i++ {
		ip := fmt.Sprintf("2001:db8:8:8:%x::1", i+1)
		if out := h2.checkPassword(outsideReq(ip), fmt.Sprintf("zz-rot-%d", i), "falsch", "passwort"); out.Blocked() {
			t.Fatalf("Versuch %d schon gebremst", i+1)
		}
	}
	if out := h2.checkPassword(outsideReq("2001:db8:8:8:abcd::9"), "zz-brems", "richtig", "passwort"); out.OK || !out.Blocked() {
		t.Fatalf("neue Adresse im selben /64 nach %d Fehlversuchen: %+v", senderNetMaxFails, out)
	}
	if out := h2.checkPassword(outsideReq("2001:db8:8:9::1"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("anderes /64 bleibt frei: %+v", out)
	}
}

// ---- G2: der Speicher am Spiegel verdrängt nie eine laufende Sperre ----

func TestMemThrottleKeepsRunningBlocks(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := &memThrottle{max: 3}
	block := func(k string) {
		for i := 0; i < throttleFreeFails; i++ {
			if _, err := m.FailAccount(ctx, k, now); err != nil {
				t.Fatalf("%s: %v", k, err)
			}
		}
	}
	blocked := func(k string) bool { u, _ := m.Blocked(ctx, k, now); return !u.IsZero() }
	block("a")
	block("b")
	if _, err := m.FailAccount(ctx, "c", now); err != nil {
		t.Fatal(err)
	}
	// voll: verdrängt wird nur der Eintrag ohne Sperre
	if _, err := m.FailAccount(ctx, "d", now); err != nil {
		t.Fatalf("Platz durch einen Eintrag ohne Sperre: %v", err)
	}
	if !blocked("a") || !blocked("b") || m.size() != 3 {
		t.Fatalf("Sperren verdrängt: a=%v b=%v, %d Einträge", blocked("a"), blocked("b"), m.size())
	}
	block("d")
	// nur noch laufende Sperren: neue Schlüssel werden vorübergehend abgewiesen
	if _, err := m.FailAccount(ctx, "e", now); !errors.Is(err, errThrottleFull) {
		t.Fatalf("voller Speicher: %v", err)
	}
	if _, _, err := m.FailBoth(ctx, "f", []string{"g"}, now); !errors.Is(err, errThrottleFull) {
		t.Fatalf("voller Speicher (beide): %v", err)
	}
	if !blocked("a") || !blocked("b") || !blocked("d") || m.size() != 3 {
		t.Fatal("eine Sperre ging verloren")
	}
	// ein vorhandener Schlüssel zählt weiter
	if _, err := m.FailAccount(ctx, "a", now); err != nil {
		t.Errorf("vorhandener Schlüssel: %v", err)
	}
	// abgelaufene Sperren dürfen wieder weichen
	later := now.Add(throttleMaxWait + time.Minute)
	if _, err := m.FailAccount(ctx, "e", later); err != nil {
		t.Errorf("nach Ablauf: %v", err)
	}

	// an der Anmeldung: Text wie bei voller Warteschlange, ohne Vergleich zu verraten
	h, _, hnow := authTestHandler(t)
	full := &memThrottle{max: 2}
	for _, k := range []string{"x", "y"} {
		for i := 0; i < throttleFreeFails; i++ {
			full.FailAccount(ctx, k, *hnow)
		}
	}
	h.throttleFn = func() throttleStore { return full }
	out := h.checkPassword(outsideReq("203.0.113.7"), "zz-neu", "falsch", "passwort")
	if out.OK || !out.Blocked() || out.Reason != authReasonQueue || out.Text("de") != msgAuthBusy {
		t.Fatalf("voller Speicher an der Anmeldung: %+v", out)
	}
}

// ---- G3: am Spiegel läuft die Rechteabfrage unabhängig vom Passwort ----

func TestMirrorAcceptIndependentOfPassword(t *testing.T) {
	h := mirrorLoginHandler(false)
	calls := 0
	h.mirrorAdminFn = func(*http.Request) bool { calls++; return false }
	req := func() *http.Request { return insideReq("10.20.30.5") }
	for _, pw := range []string{"geheim", "falsch"} {
		calls = 0
		out := h.checkPasswordAt(req(), "max", pw, "passwort", h.mirrorLoginAccept(req()))
		if out.OK || out.Kind != authBad {
			t.Fatalf("%s: %+v", pw, out)
		}
		if calls != 1 {
			t.Errorf("Passwort %q: Rechteabfragen %d, erwartet 1", pw, calls)
		}
	}
	// Karte: auch eine gefundene, aber inaktive Karte fragt die Rechte ab
	inactive := &users.User{ID: "u2", Role: users.RoleTechnician, Active: false}
	h.cardLookupFn = func(_ context.Context, uid string) (*users.User, error) { return inactive, nil }
	calls = 0
	if out := h.checkCardAt(req(), "AB13", "rfid", h.mirrorLoginAccept(req())); out.OK || calls != 1 {
		t.Errorf("inaktive Karte: %+v, Rechteabfragen %d", out, calls)
	}
}

// ---- G4: Schreibbudget erst nach dem Vergleich, Aufräumen mit eigener Frist ----

type deadlineThrottle struct {
	*countingThrottle
	left *time.Duration
}

func (d deadlineThrottle) FailBoth(ctx context.Context, akey string, skeys []string, now time.Time) (throttleState, throttleState, error) {
	if dl, ok := ctx.Deadline(); ok {
		*d.left = time.Until(dl)
	}
	return d.countingThrottle.FailBoth(ctx, akey, skeys, now)
}

func TestCountBudgetStartsAfterVerify(t *testing.T) {
	h, ct, _ := authTestHandler(t)
	var left time.Duration
	h.throttleFn = func() throttleStore { return deadlineThrottle{ct, &left} }
	h.verifyFn = func(string, string) bool { time.Sleep(500 * time.Millisecond); return false }
	h.checkPassword(outsideReq("203.0.113.7"), "zz-brems", "falsch", "passwort")
	if left < authCountTimeout-250*time.Millisecond {
		t.Errorf("Restzeit beim Zählen %v – das Budget lief schon während des Vergleichs", left)
	}
}

func TestThrottleCleanupCtx(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	ctx, done := throttleCleanupCtx(parent)
	defer done()
	if ctx.Err() != nil {
		t.Fatal("Aufräumen darf nicht am Abbruch der Anfrage hängen")
	}
	dl, ok := ctx.Deadline()
	if !ok || time.Until(dl) > throttleCleanupTimeout || throttleCleanupTimeout > 2*time.Second {
		t.Errorf("Frist fehlt oder zu lang: %v %v", ok, time.Until(dl))
	}
}

// ---- G5: Bestand – Kartennetze ohne gespeicherten Stand gelten als ausdrücklich gewählt ----

func TestCardNetsExplicitDerived(t *testing.T) {
	one, zero := "1", "0"
	withNets := authNetConfig{Cards: []namedPrefix{{Name: "Halle"}}}
	for _, c := range []struct {
		setting *string
		cfg     authNetConfig
		want    bool
	}{
		{nil, authNetConfig{}, false},
		{nil, withNets, true},
		{nil, authNetConfig{CardsBad: true}, true},
		{&one, authNetConfig{}, true},
		{&zero, withNets, false},
	} {
		if got := cardNetsExplicit(c.setting, c.cfg); got != c.want {
			t.Errorf("Stand %v, %+v: %v", c.setting, c.cfg, got)
		}
	}
}

// ---- G6: Nachricht nach der Übernahme nennt, was wirklich gilt ----

func TestAdoptCardsNote(t *testing.T) {
	if got := adoptCardsNote(true, authNetConfig{}); got != "" {
		t.Errorf("noch Kartennetze: %q", got)
	}
	if got := adoptCardsNote(false, authNetConfig{CardsExplicit: true}); !strings.Contains(got, "nur noch an gekoppelten Terminals") {
		t.Errorf("ausdrücklich gewählt: %q", got)
	}
	if got := adoptCardsNote(false, authNetConfig{}); !strings.Contains(got, "jede private Adresse") || strings.Contains(got, "gekoppelten") {
		t.Errorf("nie gewählt: %q", got)
	}
}

// ---- G7: Warteschlange und Störung an Terminal, Override und Leitstand ----

func TestTerminalBlockedText(t *testing.T) {
	q := authOutcome{Kind: authWait, Reason: authReasonQueue}
	if got := terminalBlockedText(q, msgCardTooMany); got != msgAuthBusy {
		t.Errorf("Warteschlange: %q", got)
	}
	if got := terminalBlockedText(authOutcome{Kind: authWait, Reason: "absender gesperrt"}, msgLoginTooMany); got != msgLoginTooMany {
		t.Errorf("Sperre: %q", got)
	}
	if got := overrideBlockedCode(q); got != "warteschlange" {
		t.Errorf("Override Warteschlange: %q", got)
	}
	if got := overrideBlockedCode(authOutcome{Kind: authWait}); got != "gebremst" {
		t.Errorf("Override Sperre: %q", got)
	}
	if got := boardPlaceText(msgCardBroken); got != msgCardBroken {
		t.Errorf("Leitstand gestört: %q", got)
	}
	if got := boardPlaceText(msgCardPlace); got != msgBoardPlace {
		t.Errorf("Leitstand Ort: %q", got)
	}
	// Leitstand: Auswahl bei gestörter Netz-Einstellung nennt die Störung
	h := &Handler{users: users.NewService(nil, "test-geheim", 24)}
	h.authNetsFn = func(context.Context) authNetConfig { return authNetConfig{Broken: true} }
	r := httptest.NewRequest(http.MethodPost, "/global/action", nil)
	r.RemoteAddr = "10.20.30.5:5000"
	if _, _, err := h.boardActor(r, "a1b2c3d4-0000-0000-0000-000000000001", ""); err == nil || err.Error() != msgCardBroken {
		t.Errorf("Leitstand gestört: %v", err)
	}
}

// ---- G8: Grenzen wie die Spalten, in Zeichen ----

func TestAuthLimitsMatchColumns(t *testing.T) {
	if authIdentMax != 255 || authCardMax != 100 {
		t.Fatalf("Grenzen %d/%d – Spalten users.email VARCHAR(255), Karten-ID höchstens 100 Zeichen", authIdentMax, authCardMax)
	}
	h, ct, _ := authTestHandler(t)
	// 255 Zeichen mit Umlauten (mehr als 255 Byte) gehen normal weiter
	name := strings.Repeat("ä", authIdentMax)
	if out := h.checkPassword(outsideReq("203.0.113.7"), name, "x", "passwort"); out.Kind != authBad || ct.failAccount != 1 {
		t.Errorf("255 Zeichen: %+v, Konto gezählt %d", out, ct.failAccount)
	}
	// Protokoll: „…“ nur, wenn wirklich gekürzt
	if got := authLogLogin(name); got != name {
		t.Errorf("nicht gekürzt, aber verändert: %d Zeichen", len([]rune(got)))
	}
	if got := authLogLogin(name + "ö"); !strings.HasSuffix(got, "…") || len([]rune(got)) != authIdentMax+1 {
		t.Errorf("gekürzt: %d Zeichen", len([]rune(got)))
	}
	hc, cc, lookups := cardTestHandler(t)
	if out := hc.checkCard(cardReq("10.20.30.5"), strings.Repeat("Ä", authCardMax), "rfid"); out.Kind != authBad || *lookups != 1 {
		t.Errorf("Karte mit 100 Zeichen: %+v, Nachschlagen %d", out, *lookups)
	}
	_ = cc
}

// ---- G10: Schnittstelle am Spiegel antwortet auf richtiges und falsches Passwort gleich ----

func TestAPILoginMirrorSameAnswer(t *testing.T) {
	call := func(h *Handler, body string) (int, string) {
		uh := users.NewHandler(h.users, nil)
		uh.LoginCheck = h.apiLoginCheck
		uh.LoginLog = h.apiLoginLog
		r := httptest.NewRequest(http.MethodPost, "/api/v1/users/login", strings.NewReader(body))
		r.RemoteAddr = "10.20.30.5:5000"
		rec := httptest.NewRecorder()
		uh.Login(rec, r)
		return rec.Code, rec.Body.String()
	}
	h := mirrorLoginHandler(false)
	ct := &countingThrottle{throttleStore: &memThrottle{}}
	h.throttleFn = func() throttleStore { return ct }
	rc, rb := call(h, `{"email":"max","password":"geheim"}`)
	wc, wb := call(h, `{"email":"max","password":"falsch"}`)
	if rc != http.StatusUnauthorized || rc != wc || rb != wb {
		t.Fatalf("richtig %d %q, falsch %d %q", rc, rb, wc, wb)
	}
	if ct.failBoth != 2 || ct.resets != 0 {
		t.Errorf("Zählung: %d, Rücksetzen %d", ct.failBoth, ct.resets)
	}
	// Administratoren wie bisher: Token
	ha := mirrorLoginHandler(true)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/users/login", nil)
	r.RemoteAddr = "10.20.30.5:5000"
	if tok, u, code, msg := ha.apiLoginCheck(r, "max", "geheim"); tok == "" || u == nil || code != 0 {
		t.Errorf("Administrator: %d %s", code, msg)
	}
}

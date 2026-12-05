package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Korrekturrunde 3 der Schlussprüfung (0.82.112): je Punkt H1–H5 die Tests.

// blockSender sperrt einen Absender-Schlüssel im Speicher (so viele Fehlversuche wie die Grenze).
func blockSender(t *testing.T, m *memThrottle, key string, now time.Time) {
	t.Helper()
	for i := 0; i < senderLimit(key); i++ {
		if _, err := m.FailSender(context.Background(), key, now); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
}

// ---- H1: voller Speicher am Spiegel ist kein Passwort-Orakel ----

// Schlüssel echter Konten bekommen immer Platz – die Konto-Bremse greift auch bei vollem Speicher.
func TestMemThrottleRealAccountAlwaysRoom(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := &memThrottle{max: 2}
	blockSender(t, m, "absender:198.51.100.1", now)
	blockSender(t, m, "absender:198.51.100.2", now)
	real := accountKey("innen", "u-max", "")
	for i := 0; i < throttleFreeFails; i++ {
		if _, err := m.FailAccount(ctx, real, now); err != nil {
			t.Fatalf("echtes Konto bei vollem Speicher: %v", err)
		}
	}
	if until, _ := m.Blocked(ctx, real, now); until.IsZero() {
		t.Error("echtes Konto nach 5 Fehlversuchen nicht gesperrt")
	}
	if _, err := m.FailAccount(ctx, accountKey("innen", "", "gibtsnicht"), now); !errors.Is(err, errThrottleFull) {
		t.Errorf("unbekannter Name bei vollem Speicher: %v", err)
	}
}

// Voller Speicher: richtiges und falsches Passwort (bzw. gültige und unbekannte Karte) bekommen
// dieselbe Abweisung – ohne Vergleich und ohne Nachschlagen.
func TestMirrorFullMemoryNoOracle(t *testing.T) {
	h := mirrorLoginHandler(true) // Administrator: ein richtiges Passwort würde anmelden
	now := time.Now()
	full := &memThrottle{max: 2}
	blockSender(t, full, "absender:198.51.100.1", now)
	blockSender(t, full, "absender:198.51.100.2", now)
	h.throttleFn = func() throttleStore { return full }
	var verifies, lookups int32
	h.verifyFn = func(hash, pw string) bool { atomic.AddInt32(&verifies, 1); return users.VerifyPassword(hash, pw) }
	cards := h.cardLookupFn
	h.cardLookupFn = func(ctx context.Context, uid string) (*users.User, error) {
		atomic.AddInt32(&lookups, 1)
		return cards(ctx, uid)
	}
	var outs []authOutcome
	for _, pw := range []string{"geheim", "falsch"} {
		out := h.checkPasswordAt(insideReq("10.20.30.5"), "max", pw, "passwort", h.mirrorLoginAccept(insideReq("10.20.30.5")))
		outs = append(outs, out)
	}
	for _, uid := range []string{"AB12", "ZZ99"} {
		outs = append(outs, h.checkCardAt(insideReq("10.20.30.6"), uid, "rfid", h.mirrorLoginAccept(insideReq("10.20.30.6"))))
	}
	for i, out := range outs {
		if out.OK || !out.Blocked() || out.Reason != authReasonQueue || out.Text("de") != msgAuthBusy {
			t.Errorf("Fall %d: %+v", i, out)
		}
	}
	if verifies != 0 || lookups != 0 {
		t.Errorf("bei vollem Speicher verglichen %d, nachgeschlagen %d", verifies, lookups)
	}
	if full.size() != 2 {
		t.Errorf("Speicher hat %d Einträge, erwartet 2 – eine Reservierung blieb liegen", full.size())
	}
}

// ---- H3: reserve verdrängt nur, wenn danach der ganze Aufruf Platz hat ----

func TestMemThrottleReserveAllOrNothing(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := &memThrottle{max: 3}
	if _, err := m.FailSender(ctx, "absender:198.51.100.9", now); err != nil {
		t.Fatal(err)
	}
	blockSender(t, m, "absender:198.51.100.1", now)
	blockSender(t, m, "absender:198.51.100.2", now)
	if n := m.openLen(); n != 1 {
		t.Errorf("verdrängbare Einträge %d, erwartet 1 (gesperrte getrennt geführt)", n)
	}
	// zwei neue Schlüssel, nur ein verdrängbarer Eintrag: nichts verdrängen, abweisen
	if _, _, err := m.FailBoth(ctx, accountKey("aussen", "", "neu"), []string{"absender:198.51.100.20"}, now); !errors.Is(err, errThrottleFull) {
		t.Fatalf("zu wenig Platz: %v", err)
	}
	if st, _ := m.FailSender(ctx, "absender:198.51.100.9", now); st.Fails != 2 {
		t.Errorf("vorhandener Zähler verloren: %+v", st)
	}
	// ein neuer Schlüssel: der verdrängbare Eintrag weicht
	if _, _, err := m.FailBoth(ctx, "", []string{"absender:198.51.100.21"}, now); err != nil {
		t.Fatalf("genug Platz: %v", err)
	}
	if m.size() != 3 {
		t.Errorf("Einträge %d", m.size())
	}
}

// ---- H2: je /64 höchstens authNetSlots Vergleiche gleichzeitig; Sperren nach dem Warten neu prüfen ----

func TestCheckPasswordIPv6NetSlots(t *testing.T) {
	h, _, _ := authTestHandler(t)
	mem := &memThrottle{}
	h.throttleFn = func() throttleStore { return mem }
	var cur, peak int32
	h.verifyFn = func(string, string) bool {
		n := atomic.AddInt32(&cur, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		return false
	}
	var wg sync.WaitGroup
	for i := 0; i < authNetSlots+authNetQueueMax; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h.checkPassword(outsideReq(fmt.Sprintf("2001:db8:5:5:%x::1", i+1)), fmt.Sprintf("zz-p-%d", i), "falsch", "passwort")
		}(i)
	}
	wg.Wait()
	if peak > authNetSlots || peak < 2 {
		t.Errorf("gleichzeitige Vergleiche im /64: höchstens %d, erwartet 2..%d", peak, authNetSlots)
	}
	// IPv4 und andere /64 sind davon nicht betroffen: eigene Plätze
	if k := authNetSlotKey(h.requestOrigin(outsideReq("203.0.113.7"))); k != "" {
		t.Errorf("IPv4 mit Netzplatz %q", k)
	}
}

func TestSenderRecheckAfterAccountWait(t *testing.T) {
	h, _, hnow := authTestHandler(t)
	mem := &memThrottle{}
	h.throttleFn = func() throttleStore { return mem }
	entered, gate := make(chan struct{}), make(chan struct{})
	var calls int32
	h.verifyFn = func(hash, pw string) bool {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(entered)
			<-gate
		}
		return users.VerifyPassword(hash, pw)
	}
	done := make(chan authOutcome, 2)
	go func() { done <- h.checkPassword(outsideReq("2001:db8:6:6::1"), "zz-brems", "falsch", "passwort") }()
	<-entered
	go func() { done <- h.checkPassword(outsideReq("2001:db8:6:6::2"), "zz-brems", "richtig", "passwort") }()
	akey := accountKey("aussen", "u-max", "")
	for deadline := time.Now().Add(2 * time.Second); h.authLock.waiting(akey) < 2; {
		if time.Now().After(deadline) {
			t.Fatal("zweite Anfrage wartet nicht am Konto")
		}
		time.Sleep(time.Millisecond)
	}
	blockSender(t, mem, "absender-netz:2001:db8:6:6::/64", *hnow) // das /64 wird gesperrt, während B wartet
	close(gate)
	var b authOutcome
	for i := 0; i < 2; i++ {
		if o := <-done; o.Reason != "falsches passwort" {
			b = o
		}
	}
	if b.OK || !b.Blocked() || b.Reason != "absender-netz gesperrt" {
		t.Errorf("nach dem Warten: %+v", b)
	}
	if calls != 1 {
		t.Errorf("Vergleiche %d, erwartet 1", calls)
	}
}

// ---- H4: Nachricht nach der Übernahme mit „Karten nur über das Tailnet“ ----

func TestAdoptCardsNoteTailnetOnly(t *testing.T) {
	for _, cfg := range []authNetConfig{{TailnetOnly: true}, {TailnetOnly: true, CardsExplicit: true}} {
		got := adoptCardsNote(false, cfg)
		if !strings.Contains(got, "Tailnet") || strings.Contains(got, "jede private Adresse") {
			t.Errorf("%+v: %q", cfg, got)
		}
	}
}

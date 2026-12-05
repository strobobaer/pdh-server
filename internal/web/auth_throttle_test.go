package web

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestAccountWait(t *testing.T) {
	want := map[int]time.Duration{0: 0, 4: 0, 5: 30 * time.Second, 6: time.Minute, 7: 2 * time.Minute,
		8: 4 * time.Minute, 9: 8 * time.Minute, 10: 15 * time.Minute, 40: 15 * time.Minute}
	for n, w := range want {
		if got := accountWait(n); got != w {
			t.Errorf("accountWait(%d) = %v, erwartet %v", n, got, w)
		}
	}
}

func TestAccountKeyNormalizes(t *testing.T) {
	if accountKey("aussen", "", " Erika@Firma.DE ") != accountKey("aussen", "", "erika@firma.de") {
		t.Error("Schreibweise darf den Schlüssel nicht ändern")
	}
	if accountKey("innen", "u1", "x") == accountKey("aussen", "u1", "x") {
		t.Error("innen und außen müssen getrennt zählen")
	}
	if got := accountKey("innen", "u1", "x"); got != "konto:innen:u1" {
		t.Errorf("Schlüssel mit Konto: %q", got)
	}
	// ohne Konto: Hash des Namens (feste Länge, TestAccountKeyUnknownIsHashed)
	if got := accountKey("aussen", "", " X "); got != accountKey("aussen", "", "x") || !strings.HasPrefix(got, "konto:aussen:n:") {
		t.Errorf("Schlüssel ohne Konto: %q", got)
	}
}

func TestMemThrottle(t *testing.T) {
	ctx := context.Background()
	m := &memThrottle{}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 4; i++ {
		st, err := m.FailAccount(ctx, "k", now)
		if err != nil || st.Fails != i || !st.BlockedUntil.IsZero() || st.Notify {
			t.Fatalf("Fehlversuch %d: %+v %v", i, st, err)
		}
	}
	st, _ := m.FailAccount(ctx, "k", now)
	if st.Fails != 5 || !st.BlockedUntil.Equal(now.Add(30*time.Second)) || !st.Notify {
		t.Fatalf("5.: %+v", st)
	}
	st, _ = m.FailAccount(ctx, "k", now)
	if st.Fails != 6 || st.Notify {
		t.Fatalf("6. sofort danach: %+v", st)
	}
	if until, _ := m.Blocked(ctx, "k", now.Add(29*time.Second)); until.IsZero() {
		t.Error("nach 29 s noch gesperrt erwartet")
	}
	if until, _ := m.Blocked(ctx, "k", now.Add(61*time.Second)); !until.IsZero() {
		t.Error("nach 61 s frei erwartet (6. Versuch = 1 min)")
	}
	st, _ = m.FailAccount(ctx, "k", now.Add(25*time.Hour))
	if st.Fails != 1 || !st.BlockedUntil.IsZero() {
		t.Fatalf("nach 25 h: %+v", st)
	}
	// Meldung wieder nach einer Stunde
	m2 := &memThrottle{}
	for i := 0; i < 5; i++ {
		m2.FailAccount(ctx, "n", now)
	}
	st, _ = m2.FailAccount(ctx, "n", now.Add(61*time.Minute))
	if !st.Notify {
		t.Errorf("nach 1 h erneut melden: %+v", st)
	}
	if err := m.Reset(ctx, "k"); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 19; i++ {
		st, _ := m.FailSender(ctx, "absender:x", now)
		if !st.BlockedUntil.IsZero() {
			t.Fatalf("Absender %d gesperrt", i)
		}
	}
	st, _ = m.FailSender(ctx, "absender:x", now)
	if st.Fails != 20 || !st.BlockedUntil.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("20.: %+v", st)
	}
	st, _ = m.FailSender(ctx, "absender:x", now.Add(11*time.Minute))
	if st.Fails != 1 || !st.BlockedUntil.IsZero() {
		t.Fatalf("neues Fenster: %+v", st)
	}
}

func TestThrottleChoosesStore(t *testing.T) {
	h := &Handler{}
	if _, ok := h.throttle().(*memThrottle); !ok {
		t.Fatal("ohne Datenbank: Speicher")
	}
	if h.throttle() != h.throttle() {
		t.Error("gemeinsamer Speicher je Handler")
	}
	h = &Handler{mirror: MirrorInfo{On: true}}
	st, err := h.throttle().FailAccount(context.Background(), "k", time.Now())
	if err != nil || st.Fails != 1 {
		t.Fatalf("Spiegel: %+v %v", st, err)
	}
}

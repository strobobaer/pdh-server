//go:build integration

package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"testing"
	"time"
)

func TestDBThrottleSharedAcrossServers(t *testing.T) {
	e := newATEnv(t)
	ctx := context.Background()
	a := &Handler{db: e.pool}
	b := &Handler{db: e.pool}
	key := "konto:aussen:n:zz-" + e.sfx
	skey := "absender:zz-" + e.sfx
	clean := func() {
		_, _ = e.pool.Exec(ctx, `DELETE FROM auth_throttle WHERE key LIKE '%zz-'||$1`, e.sfx)
	}
	clean()
	t.Cleanup(clean)

	now := time.Now()
	notified := 0
	var last throttleState
	tick := 0
	for i := 0; i < 3; i++ {
		for _, h := range []*Handler{a, b} {
			tick++
			st, err := h.throttle().FailAccount(ctx, key, now.Add(time.Duration(tick)*time.Microsecond))
			if err != nil {
				t.Fatal(err)
			}
			if st.Notify {
				notified++
			}
			last = st
		}
	}
	if last.Fails != 6 || last.BlockedUntil.IsZero() {
		t.Fatalf("erwartet 6 Fehlversuche und Sperre: %+v", last)
	}
	if notified != 1 {
		t.Errorf("Meldung %d-mal, erwartet genau einmal", notified)
	}
	if until, err := b.throttle().Blocked(ctx, key, now.Add(time.Second)); err != nil || until.IsZero() {
		t.Errorf("zweiter Server sieht die Sperre nicht: %v %v", until, err)
	}
	if err := a.throttle().Reset(ctx, key); err != nil {
		t.Fatal(err)
	}
	if until, _ := b.throttle().Blocked(ctx, key, now.Add(time.Second)); !until.IsZero() {
		t.Error("nach Reset frei erwartet")
	}

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h := a
			if i%2 == 1 {
				h = b
			}
			if _, err := h.throttle().FailSender(ctx, skey, now); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	st, err := a.throttle().FailSender(ctx, skey, now)
	if err != nil || st.Fails != 51 {
		t.Fatalf("50 parallele + 1: %+v %v", st, err)
	}
	if st.BlockedUntil.IsZero() {
		t.Error("Absender müsste gesperrt sein")
	}
}

// Am Spiegel (nur lesen) darf die Bremse nie in die Datenbank schreiben.
func TestThrottleOnMirrorUsesMemory(t *testing.T) {
	e := newATEnv(t)
	ctx := context.Background()
	h := &Handler{db: e.pool, mirror: MirrorInfo{On: true}}
	if _, ok := h.throttle().(*memThrottle); !ok {
		t.Fatal("am Spiegel muss der Speicher gewählt werden")
	}
	key := "konto:aussen:n:zz-m" + e.sfx
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM auth_throttle WHERE key = $1`, key) })
	st, err := h.throttle().FailAccount(ctx, key, time.Now())
	if err != nil || st.Fails != 1 {
		t.Fatalf("%+v %v", st, err)
	}
	var n int
	_ = e.pool.QueryRow(ctx, `SELECT count(*) FROM auth_throttle WHERE key = $1`, key).Scan(&n)
	if n != 0 {
		t.Errorf("Spiegel hat %d Zeilen in die Datenbank geschrieben", n)
	}
}

// FailBoth zählt Konto und Absender in einer Transaktion: scheitert der Absender (hier ein Schlüssel,
// der nicht in den Index passt), bleibt auch das Konto ungezählt.
func TestDBThrottleFailBothAtomic(t *testing.T) {
	e := newATEnv(t)
	ctx := context.Background()
	d := &dbThrottle{db: e.pool}
	akey := "konto:aussen:n:zz-fb" + e.sfx
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM auth_throttle WHERE key = $1`, akey) })
	raw := make([]byte, 6000)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	bad := "absender:zz-" + hex.EncodeToString(raw) // nicht komprimierbar, größer als ein Indexeintrag
	if _, _, err := d.FailBoth(ctx, akey, []string{bad}, time.Now()); err == nil {
		_, _ = e.pool.Exec(ctx, `DELETE FROM auth_throttle WHERE key = $1`, bad)
		t.Fatal("überlanger Absender: kein Fehler")
	}
	var n int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM auth_throttle WHERE key = $1`, akey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("Konto trotz gescheitertem Absender gezählt")
	}
	// ohne Fehler: beide gezählt
	skey := "absender:zz-fb" + e.sfx
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM auth_throttle WHERE key = $1`, skey) })
	acc, snd, err := d.FailBoth(ctx, akey, []string{skey}, time.Now())
	if err != nil || acc.Fails != 1 || snd.Fails != 1 {
		t.Fatalf("beide: %+v %+v %v", acc, snd, err)
	}
}

// G1: Die zweite Stufe (/64) zählt in der Datenbank mit ihrer höheren Grenze; ohne Konto zählt nur
// der Absender.
func TestDBThrottleSenderNetLimit(t *testing.T) {
	e := newATEnv(t)
	ctx := context.Background()
	d := &dbThrottle{db: e.pool}
	addr := "absender:2001:db8:zz::" + e.sfx[len(e.sfx)-4:]
	nkey := senderNetPrefix + "2001:db8:zz" + e.sfx + "::/64"
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM auth_throttle WHERE key = ANY($1)`, []string{addr, nkey}) })
	now := time.Now()
	var snd throttleState
	for i := 0; i < senderMaxFails; i++ {
		var err error
		if _, snd, err = d.FailBoth(ctx, "", []string{addr, nkey}, now.Add(time.Duration(i)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if snd.Fails != senderMaxFails || snd.BlockedUntil.IsZero() {
		t.Fatalf("Adresse nach %d: %+v", senderMaxFails, snd)
	}
	if until, _ := d.Blocked(ctx, nkey, now.Add(time.Second)); !until.IsZero() {
		t.Error("das /64 ist nach 20 Fehlversuchen noch nicht gesperrt")
	}
	for i := senderMaxFails; i < senderNetMaxFails; i++ {
		if _, err := d.FailSender(ctx, nkey, now.Add(time.Duration(i)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if until, _ := d.Blocked(ctx, nkey, now.Add(time.Second)); until.IsZero() {
		t.Errorf("das /64 nach %d Fehlversuchen nicht gesperrt", senderNetMaxFails)
	}
}

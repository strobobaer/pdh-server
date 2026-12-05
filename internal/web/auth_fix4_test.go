package web

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Korrekturrunde 4 der Schlussprüfung (0.82.112): je Punkt I1–I5 die Tests.

// fullMem: Spiegelspeicher, der mit laufenden Sperren voll ist (Platz für max Einträge, alle gesperrt).
func fullMem(t *testing.T, now time.Time) *memThrottle {
	t.Helper()
	m := &memThrottle{max: 2}
	blockSender(t, m, "absender:198.51.100.1", now)
	blockSender(t, m, "absender:198.51.100.2", now)
	return m
}

// counted: Einträge außer echten Konten (Grenze max).
func (m *memThrottle) countedLen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.counted
}

func (m *memThrottle) has(key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[key] != nil
}

// ---- I1: voller Speicher sperrt echte Konten nicht aus ----

// Administrator am Spiegel bei vollem Speicher: richtiges Passwort meldet an (neuer und bekannter
// Absender), falsches wird abgelehnt und am Konto gezählt, nach 5 Fehlversuchen gebremst.
func TestMirrorFullMemoryRealAccountLogsIn(t *testing.T) {
	h := mirrorLoginHandler(true)
	now := time.Now()
	full := fullMem(t, now)
	h.throttleFn = func() throttleStore { return full }
	accept := h.mirrorLoginAccept(insideReq("10.20.30.5"))

	// neuer Absender, richtiges Passwort
	if out := h.checkPasswordAt(insideReq("10.20.30.5"), "max", "geheim", "passwort", accept); !out.OK {
		t.Fatalf("Administrator, richtiges Passwort, neuer Absender: %+v", out)
	}
	// neuer Absender, falsches Passwort: abgelehnt, am Konto gezählt
	akey := accountKey("innen", "u1", "")
	out := h.checkPasswordAt(insideReq("10.20.30.5"), "max", "falsch", "passwort", accept)
	if out.OK || out.Kind != authBad || out.Reason == authReasonQueue {
		t.Fatalf("falsches Passwort: %+v", out)
	}
	if !full.has(akey) {
		t.Fatal("Fehlversuch nicht am Konto gezählt")
	}
	if n := full.countedLen(); n != 2 {
		t.Errorf("gezählte Einträge %d, erwartet 2 – der neue Absender hat keinen Platz", n)
	}
	// weitere 4 Fehlversuche: danach gebremst, auch mit richtigem Passwort
	for i := 0; i < throttleFreeFails-1; i++ {
		if o := h.checkPasswordAt(insideReq("10.20.30.5"), "max", "falsch", "passwort", accept); o.OK || o.Reason == authReasonQueue {
			t.Fatalf("Fehlversuch %d: %+v", i+2, o)
		}
	}
	if o := h.checkPasswordAt(insideReq("10.20.30.5"), "max", "geheim", "passwort", accept); o.OK || !o.Blocked() || o.Reason != "konto gesperrt" {
		t.Fatalf("nach 5 Fehlversuchen: %+v", o)
	}
	// ein anderes Konto ist davon nicht betroffen; Absender ohne Platz wurden nicht gezählt
	if full.has("absender:10.20.30.5") {
		t.Error("Absender ohne Platz trotzdem gezählt")
	}
}

// Bekannter Absender bei vollem Speicher: sein Zähler bleibt und zählt weiter; das echte Konto meldet
// sich an, ein unbekannter Name wird ohne Vergleich abgewiesen (der Absender wird dafür nicht verdrängt).
func TestMirrorFullMemoryKnownSender(t *testing.T) {
	h := mirrorLoginHandler(true)
	now := time.Now()
	m := &memThrottle{max: 3}
	known := "absender:10.20.30.7"
	if _, err := m.FailSender(context.Background(), known, now); err != nil {
		t.Fatal(err)
	}
	blockSender(t, m, "absender:198.51.100.1", now)
	blockSender(t, m, "absender:198.51.100.2", now)
	h.throttleFn = func() throttleStore { return m }
	var verifies int32
	h.verifyFn = func(hash, pw string) bool { atomic.AddInt32(&verifies, 1); return users.VerifyPassword(hash, pw) }
	accept := h.mirrorLoginAccept(insideReq("10.20.30.7"))

	if out := h.checkPasswordAt(insideReq("10.20.30.7"), "gibtsnicht", "geheim", "passwort", accept); out.OK || out.Reason != authReasonQueue || out.Text("de") != msgAuthBusy {
		t.Fatalf("unbekannter Name: %+v", out)
	}
	if verifies != 0 {
		t.Errorf("unbekannter Name verglichen: %d", verifies)
	}
	if !m.has(known) {
		t.Fatal("bekannter Absender für einen unbekannten Namen verdrängt")
	}
	if out := h.checkPasswordAt(insideReq("10.20.30.7"), "max", "geheim", "passwort", accept); !out.OK {
		t.Fatalf("richtiges Passwort, bekannter Absender: %+v", out)
	}
	if out := h.checkPasswordAt(insideReq("10.20.30.7"), "max", "falsch", "passwort", accept); out.OK || out.Kind != authBad {
		t.Fatalf("falsches Passwort, bekannter Absender: %+v", out)
	}
	if st, _ := m.FailSender(context.Background(), known, now); st.Fails != 3 {
		t.Errorf("bekannter Absender: %d Fehlversuche, erwartet 3 (1 + falsches Passwort + dieser)", st.Fails)
	}
}

// Auch ohne Spiegel-Zulassung (normaler Speicher, Konto zz-brems von außen) gilt dasselbe.
func TestFullMemoryRealAccountOutside(t *testing.T) {
	h, _, hnow := authTestHandler(t)
	full := fullMem(t, *hnow)
	h.throttleFn = func() throttleStore { return full }
	if out := h.checkPassword(outsideReq("203.0.113.40"), "zz-brems", "richtig", "passwort"); !out.OK {
		t.Fatalf("richtiges Passwort: %+v", out)
	}
	for i := 0; i < throttleFreeFails; i++ {
		if out := h.checkPassword(outsideReq("203.0.113.40"), "zz-brems", "falsch", "passwort"); out.OK || out.Reason == authReasonQueue {
			t.Fatalf("Fehlversuch %d: %+v", i+1, out)
		}
	}
	if out := h.checkPassword(outsideReq("203.0.113.40"), "zz-brems", "richtig", "passwort"); out.OK || out.Reason != "konto gesperrt" {
		t.Fatalf("nach 5 Fehlversuchen: %+v", out)
	}
}

// Kartenweg: gültige Karte meldet an, unbekannte wird abgewiesen wie bei voller Warteschlange.
func TestMirrorFullMemoryCard(t *testing.T) {
	h := mirrorLoginHandler(true)
	now := time.Now()
	full := fullMem(t, now)
	h.throttleFn = func() throttleStore { return full }
	accept := h.mirrorLoginAccept(insideReq("10.20.30.6"))
	if out := h.checkCardAt(insideReq("10.20.30.6"), "AB12", "rfid", accept); !out.OK {
		t.Fatalf("gültige Karte: %+v", out)
	}
	if out := h.checkCardAt(insideReq("10.20.30.6"), "ZZ99", "rfid", accept); out.OK || out.Reason != authReasonQueue || out.Text("de") != msgAuthBusy {
		t.Fatalf("unbekannte Karte: %+v", out)
	}
	if n := full.countedLen(); n != 2 {
		t.Errorf("gezählte Einträge %d, erwartet 2", n)
	}
}

// ---- I2: vorgehaltene Einträge stehen nicht in der Liste der verdrängbaren ----

func TestMemThrottleHoldLeavesOpenList(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := &memThrottle{max: 10}
	for _, k := range []string{"absender:198.51.100.1", "absender:198.51.100.2"} {
		if _, err := m.FailSender(ctx, k, now); err != nil {
			t.Fatal(err)
		}
	}
	held, release, err := m.Hold(ctx, nil, []string{"absender:198.51.100.1", "absender:198.51.100.3"}, now)
	if err != nil || len(held) != 2 {
		t.Fatalf("Hold: %v %v", held, err)
	}
	if n := m.openLen(); n != 1 {
		t.Errorf("verdrängbar während des Vorhaltens: %d, erwartet 1", n)
	}
	release()
	if n := m.openLen(); n != 2 {
		t.Errorf("verdrängbar danach: %d, erwartet 2 (neuer Schlüssel ohne Fehlversuch fällt weg)", n)
	}
	if m.size() != 2 {
		t.Errorf("Einträge %d, erwartet 2", m.size())
	}
}

// Ohne Platz für die Pflicht-Schlüssel bleibt nichts vorgehalten.
func TestMemThrottleHoldMustFull(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := fullMem(t, now)
	_, _, err := m.Hold(ctx, []string{accountKey("innen", "", "neu")}, []string{"absender:198.51.100.1"}, now)
	if err == nil {
		t.Fatal("Pflicht-Schlüssel ohne Platz vorgehalten")
	}
	m.mu.Lock()
	pins := m.m["absender:198.51.100.1"].pins
	m.mu.Unlock()
	if pins != 0 {
		t.Errorf("Vorhaltung blieb liegen: %d", pins)
	}
}

// ---- I5: abgelaufene Sperren werden zuerst verdrängt ----

func TestMemThrottleExpiredEvictedFirst(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := &memThrottle{max: 2}
	blockSender(t, m, "absender:198.51.100.1", now) // gesperrt bis +15 min
	later := now.Add(10 * time.Minute)
	if _, err := m.FailSender(ctx, "absender:198.51.100.2", later); err != nil {
		t.Fatal(err)
	}
	after := now.Add(16 * time.Minute) // die Sperre ist abgelaufen
	if _, err := m.FailSender(ctx, "absender:198.51.100.3", after); err != nil {
		t.Fatal(err)
	}
	if m.has("absender:198.51.100.1") || !m.has("absender:198.51.100.2") {
		t.Error("abgelaufene Sperre gilt als frisch: der zuletzt berührte Eintrag wurde verdrängt")
	}
}

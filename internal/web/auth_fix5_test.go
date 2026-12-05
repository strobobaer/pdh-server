package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Korrekturrunde 5 der Schlussprüfung (0.82.112): je Punkt J1–J3 die Tests.

func (m *memThrottle) fails(key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.m[key]; e != nil {
		return e.row.Fails
	}
	return 0
}

// ---- J1: Karten am vollen Spiegelspeicher ----

// Neue Adresse ohne Platz: gültige und unbekannte Karte bekommen dieselbe Abweisung, ohne
// Nachschlagen – sonst ließen sich Kartennummern von immer neuen Adressen ungezählt raten.
func TestMirrorFullMemoryCardNewSender(t *testing.T) {
	h := mirrorLoginHandler(true)
	now := time.Now()
	full := fullMem(t, now)
	h.throttleFn = func() throttleStore { return full }
	var lookups int32
	cards := h.cardLookupFn
	h.cardLookupFn = func(ctx context.Context, uid string) (*users.User, error) {
		atomic.AddInt32(&lookups, 1)
		return cards(ctx, uid)
	}
	accept := h.mirrorLoginAccept(insideReq("10.20.30.6"))
	for _, uid := range []string{"AB12", "ZZ99"} {
		out := h.checkCardAt(insideReq("10.20.30.6"), uid, "rfid", accept)
		if out.OK || !out.Blocked() || out.Reason != authReasonQueue || out.Text("de") != msgAuthBusy {
			t.Errorf("%s: %+v", uid, out)
		}
	}
	if lookups != 0 {
		t.Errorf("nachgeschlagen: %d", lookups)
	}
	if n := full.countedLen(); n != 2 || full.has("absender:10.20.30.6") {
		t.Errorf("gezählte Einträge %d – eine Vorhaltung blieb liegen", n)
	}
}

// Bekannte Adresse bei vollem Speicher: Die unbekannte Karte wird gezählt (und nach 20 gesperrt), die
// gültige meldet an.
func TestMirrorFullMemoryCardKnownSender(t *testing.T) {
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
	accept := h.mirrorLoginAccept(insideReq("10.20.30.7"))
	out := h.checkCardAt(insideReq("10.20.30.7"), "ZZ99", "rfid", accept)
	if out.OK || out.Kind != authBad || out.Msg != msgCardUnknown {
		t.Fatalf("unbekannte Karte: %+v", out)
	}
	if n := m.fails(known); n != 2 {
		t.Errorf("bekannte Adresse: %d Fehlversuche, erwartet 2", n)
	}
	if out := h.checkCardAt(insideReq("10.20.30.7"), "AB12", "rfid", accept); !out.OK {
		t.Fatalf("gültige Karte: %+v", out)
	}
	for i := 2; i < senderMaxFails; i++ {
		h.checkCardAt(insideReq("10.20.30.7"), fmt.Sprintf("ZZ%02d", i), "rfid", accept)
	}
	if out := h.checkCardAt(insideReq("10.20.30.7"), "AB12", "rfid", accept); out.OK || out.Reason != "absender gesperrt" {
		t.Fatalf("nach %d unbekannten Karten: %+v", senderMaxFails, out)
	}
}

// ---- J2: unpin ordnet mit der Zeit der Freigabe ein ----

func TestMemThrottleUnpinNow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := &memThrottle{max: 10}
	key := "absender:198.51.100.5"
	blockSender(t, m, key, now) // gesperrt bis +15 min
	_, release, err := m.Hold(ctx, nil, []string{key}, now)
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(16 * time.Minute) // die Sperre läuft während der Vorhaltung ab
	if _, err := m.FailSender(ctx, "absender:198.51.100.6", later); err != nil {
		t.Fatal(err)
	}
	release(later)
	m.mu.Lock()
	heapLen := m.blocked.Len()
	m.mu.Unlock()
	if heapLen != 0 || m.openLen() != 2 {
		t.Errorf("nach der Freigabe: gesperrt %d, verdrängbar %d – abgelaufene Sperre falsch eingeordnet", heapLen, m.openLen())
	}
}

// ---- J3: Spiegel ohne Administratorrecht bei vollem Speicher ----

// Richtiges und falsches Passwort einer Person ohne Administratorrecht: gleiche Antwort (Status, Text,
// Kopfzeilen, Cookies), beide am Konto gezählt.
func TestMirrorFullMemoryNonAdminSameAnswer(t *testing.T) {
	h := mirrorLoginHandler(false)
	full := fullMem(t, time.Now())
	h.throttleFn = func() throttleStore { return full }
	type resp struct {
		code   int
		hdr    string
		body   string
		cookie int
	}
	call := func(body string) resp {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "10.20.30.5:4000"
		rec := httptest.NewRecorder()
		h.LoginPost(rec, req)
		return resp{rec.Code, fmt.Sprint(rec.Header()), rec.Body.String(), len(rec.Result().Cookies())}
	}
	akey := accountKey("innen", "u1", "")
	right := call("email=max&password=geheim&next=%2Ftickets")
	if n := full.fails(akey); n != 1 {
		t.Errorf("richtiges Passwort: Konto %d Fehlversuche, erwartet 1", n)
	}
	wrong := call("email=max&password=falsch&next=%2Ftickets")
	if n := full.fails(akey); n != 2 {
		t.Errorf("falsches Passwort: Konto %d Fehlversuche, erwartet 2", n)
	}
	if right != wrong {
		t.Errorf("Antworten unterscheiden sich:\n%+v\n%+v", right, wrong)
	}
	if right.code != http.StatusFound || !strings.Contains(right.hdr, mirrorLoginURL) || right.cookie != 0 {
		t.Errorf("Spiegel-Antwort: %+v", right)
	}
}

//go:build integration

// Befunde der Prüfung zur Kopplung mit domainctl (0.82.472).
package web

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const pairCode = "ACDEFHJKMNPQRTUV"

func (e *dirEnv) certUnreadable() {
	e.h.dir.certFn = func(context.Context, int, string) (string, error) { return "", errors.New("zu") }
}

func (e *dirEnv) devices(names ...string) string {
	var list []string
	for i, n := range names {
		list = append(list, `{"name":"`+n+`","adresse":"https://10.20.30.`+string(rune('5'+i))+`:8080/pdh/lebt","abdruck":"`+pairPrint+`"}`)
	}
	return `{"schluessel":"dclb_x","geraete":[` + strings.Join(list, ",") + `]}`
}

func (e *dirEnv) putDevices(names ...string) {
	e.t.Helper()
	if c, out := e.call("PUT", "/geraete", e.devices(names...), ""); c != 204 {
		e.t.Fatalf("Geräte: %d %v", c, out)
	}
}

func (e *dirEnv) coupled() bool {
	e.t.Helper()
	st, err := e.h.directoryCoupling(e.ctx, e.pool)
	e.must(err)
	return st.Coupled()
}

// Bestätigt gilt nur der Abdruck, der in diesem Fenster angezeigt wurde.
func TestDirectoryPairConfirmsShownPrint(t *testing.T) {
	other := strings.Repeat("b", 64)
	t.Run("anderer Abdruck", func(t *testing.T) {
		for _, confirmed := range []bool{true, false} {
			e := newPairEnv(t)
			e.certUnreadable()
			e.h.dir.open(pairCode, time.Now())
			if c, out := e.proved("/kopplung", pairCode, pairBody(pairPrint, false)); c != 200 || out["unklar"] != true {
				t.Fatalf("unklar: %d %v", c, out)
			}
			c, out := e.proved("/kopplung", pairCode, pairBody(other, confirmed))
			e.want("anderer Abdruck", c, out, 409, "abdruck")
			c, out = e.proved("/kopplung", pairCode, pairBody(pairPrint, true))
			e.want("Fenster danach", c, out, 404, "")
			if e.coupled() {
				t.Error("gekoppelt")
			}
		}
	})
	t.Run("noch nichts angezeigt", func(t *testing.T) {
		e := newPairEnv(t)
		e.certUnreadable()
		e.h.dir.open(pairCode, time.Now())
		if c, out := e.proved("/kopplung", pairCode, pairBody(pairPrint, true)); c != 200 || out["unklar"] != true || out["schluessel"] != nil {
			t.Fatalf("bestätigt ohne Anzeige: %d %v", c, out)
		}
		if e.h.dir.seen != pairPrint || e.coupled() {
			t.Fatalf("angezeigt %q, gekoppelt %v", e.h.dir.seen, e.coupled())
		}
		if c, out := e.proved("/kopplung", pairCode, pairBody(pairPrint, true)); c != 200 || out["schluessel"] == nil {
			t.Fatalf("danach bestätigt: %d %v", c, out)
		}
	})
	t.Run("neuer Code", func(t *testing.T) {
		e := newPairEnv(t)
		e.certUnreadable()
		e.h.dir.open(pairCode, time.Now())
		e.proved("/kopplung", pairCode, pairBody(pairPrint, false))
		const next = "TUVWXY3479ACDEFH"
		e.h.dir.open(next, time.Now())
		if e.h.dir.seen != "" {
			t.Error("Abdruck des alten Fensters noch da")
		}
		if c, out := e.proved("/kopplung", next, pairBody(pairPrint, true)); c != 200 || out["unklar"] != true || out["schluessel"] != nil {
			t.Errorf("Bestätigung gilt über den Code hinaus: %d %v", c, out)
		}
	})
}

// Dauert der Zertifikatsabruf über das Ende des Fensters hinaus, bleibt der Code abgelaufen.
func TestDirectoryPairExpiresDuringCert(t *testing.T) {
	e := newPairEnv(t)
	e.h.dir.certFn = func(context.Context, int, string) (string, error) {
		e.h.dir.mu.Lock()
		e.h.dir.until = time.Now().Add(-time.Millisecond)
		e.h.dir.mu.Unlock()
		return "", errors.New("zu")
	}
	e.h.dir.open(pairCode, time.Now())
	c, out := e.proved("/kopplung", pairCode, pairBody(pairPrint, false))
	e.want("abgelaufen", c, out, 404, "")
	if code, _ := e.h.dir.window(time.Now()); code != "" {
		t.Error("abgelaufener Code gilt wieder")
	}
}

func TestDirectoryPairResetsAlive(t *testing.T) {
	e := newPairEnv(t)
	e.h.dir.alive.Store(true) // Anfrage mit einem Schlüssel von Hand vor dem Koppeln
	e.pair()
	st, err := e.h.directoryCoupling(e.ctx, e.pool)
	e.must(err)
	if alive, err := e.h.directoryAnswersNow(e.ctx, st); err != nil || alive {
		t.Errorf("Lebenszeichen von vor dem Koppeln zählt: %v %v", alive, err)
	}
}

func TestDirectorySilenceKeepsFractions(t *testing.T) {
	e := newPairEnv(t)
	e.pair()
	now := time.Now()
	e.must(e.h.directoryWatchOnce(e.ctx, now))
	e.exec(`UPDATE directory_coupling SET silent_seconds = 0`)
	for range 100 {
		now = now.Add(time.Minute - 300*time.Microsecond)
		e.must(e.h.directoryWatchOnce(e.ctx, now))
	}
	if s := e.id(`SELECT silent_seconds::text FROM directory_coupling`); s != "6000" {
		t.Errorf("100 Läufe mit 59,9997 s: %s s", s)
	}
}

func TestDirectoryMainMoves(t *testing.T) {
	e := newPairEnv(t)
	e.pair()
	e.putDevices("geraet-a", "geraet-b")
	up := "geraet-a"
	e.h.dir.probeFn = func(_ context.Context, d dirDevice, _ string) dirProbeResult {
		if d.Name == up {
			return dirProbeResult{State: dirOK, Main: true}
		}
		return dirProbeResult{State: dirGone}
	}
	mains := func() string {
		e.must(e.h.directoryWatchOnce(e.ctx, time.Now()))
		return e.id(`SELECT COALESCE(string_agg(name, ',' ORDER BY name), '') FROM directory_devices WHERE is_main`)
	}
	if m := mains(); m != "geraet-a" {
		t.Fatalf("Hauptgerät %q", m)
	}
	up = "geraet-b"
	if m := mains(); m != "geraet-b" {
		t.Errorf("nach dem Wechsel: %q", m)
	}
	up = "" // antwortet keines, bleibt das letzte bekannte
	if m := mains(); m != "geraet-b" {
		t.Errorf("beide weg: %q", m)
	}
}

// Scheitert der Kommentar am Ticket, endet der Ausfall trotzdem.
func TestDirectoryBackWithoutComment(t *testing.T) {
	e := newPairEnv(t)
	var notes []string
	e.h.dir.noteFn = func(s string) { notes = append(notes, s) }
	e.pair()
	now := time.Now()
	e.must(e.h.directoryWatchOnce(e.ctx, now))
	e.exec(`UPDATE directory_coupling SET silent_seconds = $1`, 24*60*60)
	now = now.Add(time.Minute)
	e.must(e.h.directoryWatchOnce(e.ctx, now))
	if n := e.id(`SELECT count(ticket_id)::text FROM directory_coupling`); n != "1" {
		t.Fatal("kein Ticket zum Ausfall")
	}
	drop := func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS zz_dir_note ON ticket_comments; DROP FUNCTION IF EXISTS zz_dir_note()`)
	}
	drop()
	t.Cleanup(drop)
	e.exec(`CREATE FUNCTION zz_dir_note() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF to_jsonb(NEW)::text LIKE '%domainctl ist seit%' THEN RAISE EXCEPTION 'zz kommentar gesperrt'; END IF; RETURN NEW; END $$`)
	e.exec(`CREATE TRIGGER zz_dir_note BEFORE INSERT ON ticket_comments FOR EACH ROW EXECUTE FUNCTION zz_dir_note()`)
	e.h.dir.alive.Store(true)
	notes = nil
	e.must(e.h.directoryWatchOnce(e.ctx, now.Add(time.Minute)))
	if s := e.id(`SELECT silent_seconds::text || ' ' || (warned_at IS NULL)::text || ' ' || (ticket_id IS NULL)::text FROM directory_coupling`); s != "0 true true" {
		t.Errorf("Ausfall nicht zurückgesetzt: %s", s)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "wieder da") {
		t.Errorf("Hinweise: %v", notes)
	}
}

// Ein Lebenszeichen, das während der Geräteabfragen eintrifft, zählt für diesen Lauf.
func TestDirectoryAliveDuringProbe(t *testing.T) {
	e := newPairEnv(t)
	var notes []string
	e.h.dir.noteFn = func(s string) { notes = append(notes, s) }
	e.pair()
	e.putDevices("geraet-a")
	e.h.dir.alive.Store(false)
	e.h.dir.probeFn = func(context.Context, dirDevice, string) dirProbeResult {
		if c, _ := e.call("GET", "/stand", "", ""); c != 200 {
			t.Errorf("stand: %d", c)
		}
		return dirProbeResult{State: dirGone}
	}
	now := time.Now()
	e.h.dir.lastTick = now.Add(-time.Minute)
	e.exec(`UPDATE directory_coupling SET silent_seconds = $1`, int(directoryEndAfter/time.Second)-60)
	e.must(e.h.directoryWatchOnce(e.ctx, now))
	if !e.coupled() || len(notes) != 0 {
		t.Errorf("gekoppelt %v, Hinweise %v", e.coupled(), notes)
	}
	if n := e.id(`SELECT count(*)::text FROM tickets WHERE tags @> '["domainctl-ausfall"]'`); n != "0" {
		t.Errorf("%s Tickets", n)
	}
	if s := e.id(`SELECT silent_seconds::text FROM directory_coupling`); s != "0" {
		t.Errorf("Stille %s", s)
	}
}

// hookReader ruft fn vor dem ersten Lesen – also nach der Anmeldung der Anfrage.
type hookReader struct {
	io.Reader
	fn func()
}

func (r *hookReader) Read(p []byte) (int, error) {
	if r.fn != nil {
		r.fn()
		r.fn = nil
	}
	return r.Reader.Read(p)
}

// Eine Geräteliste mit dem alten Schlüssel überschreibt die der neuen Kopplung nicht.
func TestDirectoryDevicesOldKey(t *testing.T) {
	e := newPairEnv(t)
	old := e.pair()
	body := &hookReader{Reader: strings.NewReader(e.devices("alt")), fn: func() {
		e.must(e.h.directoryUncouple(e.ctx, true, ""))
		e.pair()
		e.putDevices("neu")
	}}
	r := httptest.NewRequest("PUT", "/api/directory/v1/geraete", body)
	r.RemoteAddr, r.TLS = e.ip+":40000", &tls.ConnectionState{}
	r.Header.Set("Authorization", "Bearer "+old)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("alter Schlüssel: %d %s", w.Code, w.Body.String())
	}
	if n := e.id(`SELECT COALESCE(string_agg(name, ','), '') FROM directory_devices`); n != "neu" {
		t.Errorf("Geräteliste: %q", n)
	}
}

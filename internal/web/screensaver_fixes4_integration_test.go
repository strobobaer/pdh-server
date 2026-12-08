//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// saverWaitBlocked wartet, bis n Anfragen am Schreiben in session_revocations auf eine Sperre warten.
func (e *atEnv) saverWaitBlocked(n int) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var got int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND query LIKE '%INSERT INTO session_revocations%saver_device%'`).Scan(&got))
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("nur %d von %d Starts warten am Schreiben", got, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// clearsSession: Die Antwort löscht (oder setzt) ein Sitzungs-Cookie.
func clearsSession(w *httptest.ResponseRecorder) bool {
	for _, c := range w.Result().Cookies() {
		if c.Name == "pdh_token" || c.Name == "pdh_user_id" || c.Name == "pdh_return_token" {
			return true
		}
	}
	return false
}

// L1 (Codex W1): Zwei Starts derselben Sitzung, die beide die Sitzungsprüfung passiert haben, bevor einer den Rückzug
// gespeichert hat, löschen das Sitzungs-Cookie nur einmal. Der Wettlauf wird hergestellt: Eine offene Transaktion des
// Tests hält den Schlüssel des Tokens in session_revocations (nicht festgeschrieben, für die Sitzungsprüfung
// unsichtbar), beide Starts warten gleichzeitig am Schreiben; erst dann wird die Transaktion zurückgenommen.
func TestSaverStartConcurrentClearsSessionOnce(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	uid := e.user("ssRace", "viewer", false)
	tok := e.saverLogin(h, uid)
	fp := tokenFingerprint(tok)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM session_revocations WHERE token_hash = $1`, fp)
	})
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(e.ctx, `INSERT INTO session_revocations (token_hash, expires_at) VALUES ($1, now() + interval '1 hour')`, fp)
	e.must(err)

	bodies := []string{`{"gesperrt":true}`, `{"gesperrt":false}`}
	res := make([]*httptest.ResponseRecorder, len(bodies))
	var wg sync.WaitGroup
	for i, b := range bodies {
		wg.Add(1)
		go func(i int, b string) {
			defer wg.Done()
			w := httptest.NewRecorder()
			h.SaverStart(w, saverHTTP("POST", "/schoner/start", b, &http.Cookie{Name: "pdh_token", Value: tok}))
			res[i] = w
		}(i, b)
	}
	e.saverWaitBlocked(2) // beide haben sessionUser passiert und warten am Schreiben
	e.must(tx.Rollback(e.ctx))
	wg.Wait()

	cleared := 0
	var pass string
	for i, w := range res {
		if w.Code != http.StatusOK {
			t.Fatalf("Start %d: %d %s", i, w.Code, w.Body)
		}
		if clearsSession(w) {
			cleared++
		}
		c := cookieOf(w, "pdh_saver")
		if c == nil {
			t.Fatalf("Start %d ohne Ausweis", i)
		}
		if pass != "" && c.Value != pass {
			t.Error("die beiden Starts liefern verschiedene Ausweise")
		}
		pass = c.Value
	}
	if cleared != 1 {
		t.Fatalf("%d Antworten löschen das Sitzungs-Cookie, want genau 1", cleared)
	}
}

// saverDBLock: Sperre der Sitzungszeile in der Datenbank (nil = keine).
func (e *atEnv) saverDBLock(fp string) *time.Time {
	e.t.Helper()
	var lk *time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT saver_lock_until FROM session_revocations WHERE token_hash = $1`, fp).Scan(&lk))
	return lk
}

// L2 (Codex W2, Claude K1): Nach dem Entsperren sperrt eine verspätete Wiederholung mit dem alten Token nicht wieder –
// 401 ohne jede Set-Cookie-Zeile, die Sperre bleibt aufgehoben, eine neue Sitzung übernimmt keine Sperre.
// L4: Entsperren hebt die Sperre in der Datenbank auf.
func TestSaverStartLateRepeatAfterUnlock(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	uid := e.saverPerson("ssLate", "Richtig-123")
	tok, pass := e.saverLocked(h, uid)
	fp := tokenFingerprint(tok)
	if lk := e.saverDBLock(fp); lk == nil {
		t.Fatal("Sperre nicht in der Datenbank")
	}
	if w := saverUnlockFrom(h, a.inR(1), `{"art":"passwort","kennwort":"Richtig-123"}`, pass); w.Code != http.StatusOK {
		t.Fatalf("Entsperren: %d %s", w.Code, w.Body)
	}
	if lk := e.saverDBLock(fp); lk != nil {
		t.Fatalf("Sperre nach dem Entsperren noch in der Datenbank: %v", lk)
	}
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, tokCookie(tok), pass))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("verspätete Wiederholung: %d %s, want 401", w.Code, w.Body)
	}
	if n := len(w.Result().Cookies()); n != 0 {
		t.Errorf("verspätete Wiederholung setzt %d Cookies, want keine", n)
	}
	if lk := e.saverDBLock(fp); lk != nil {
		t.Fatalf("verspätete Wiederholung sperrt wieder: %v", lk)
	}
	// eine neue Sitzung mit dem alten Ausweis im Browser übernimmt keine Sperre
	w2 := httptest.NewRecorder()
	h.SaverStart(w2, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, tokCookie(e.saverLogin(h, uid)), pass))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"gesperrt":false`) {
		t.Errorf("neue Sitzung nach dem Entsperren: %d %s, want ohne Sperre", w2.Code, w2.Body)
	}
}

// L3 (Claude K2): Ein Datenbankfehler ist nicht „kein Ausweis“. Der Ausweis einer gesperrten Sitzung wird nicht
// verworfen (Entsperren 503), die Seite bleibt gesperrt, Folien 503, die Übernahme der Sperre beim Start scheitert mit
// 503 statt still. Der Fehler kommt von einem geschlossenen Verbindungspool (die Personen lesen weiter).
func TestSaverDBErrorIsNotNotFound(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	uid := e.saverPerson("ssDBErr", "Richtig-123")
	_, pass := e.saverLocked(h, uid)
	bad, err := pgxpool.New(e.ctx, os.Getenv("PDH_TEST_DSN"))
	e.must(err)
	bad.Close()
	hb := e.saverH()
	hb.db = bad
	hb.authNetsFn = h.authNetsFn
	s := h.currentSaverSettings(e.ctx)
	hb.saverReadFn = func(context.Context) (saverSettings, error) { return s, nil }

	if _, ok, err := hb.saverPassFrom(saverHTTP("GET", "/schoner", "", pass)); ok || err == nil {
		t.Errorf("saverPassFrom bei Datenbankfehler: ok=%v err=%v, want Fehler", ok, err)
	}
	if w := saverUnlockFrom(hb, a.inR(1), `{"art":"passwort","kennwort":"Richtig-123"}`, pass); w.Code != http.StatusServiceUnavailable || len(w.Result().Cookies()) != 0 {
		t.Errorf("Entsperren bei Datenbankfehler: %d %s, %d Cookies, want 503 ohne Cookies", w.Code, w.Body, len(w.Result().Cookies()))
	}
	pw := httptest.NewRecorder()
	hb.SaverPage(pw, saverHTTP("GET", "/schoner", "", pass))
	if b := bootOf(t, pw.Body.String()); b["locked"] != true {
		t.Errorf("Seite bei Datenbankfehler nicht gesperrt: %v", b)
	}
	sw := httptest.NewRecorder()
	hb.SaverSlidesJSON(sw, saverHTTP("GET", "/schoner/slides.json", "", pass))
	if sw.Code != http.StatusServiceUnavailable {
		t.Errorf("Folien bei Datenbankfehler: %d, want 503", sw.Code)
	}
	st := httptest.NewRecorder()
	hb.SaverStart(st, saverHTTP("POST", "/schoner/start", `{"gesperrt":false}`, tokCookie(e.saverLogin(h, uid)), pass))
	if st.Code != http.StatusServiceUnavailable || len(st.Result().Cookies()) != 0 {
		t.Errorf("Übernahme bei Datenbankfehler: %d %s, %d Cookies, want 503 ohne Cookies", st.Code, st.Body, len(st.Result().Cookies()))
	}
}

// L4 (Claude Vorgaben-K1): Ein Ausweis einer Sitzung (sfp), zu dem keine Zeile in session_revocations steht, gilt nicht
// (fail closed) – kein Ausweis, Entsperren verwirft ihn, Folien 401. (Entsperren hebt die Sperre in der Datenbank auf:
// TestSaverStartLateRepeatAfterUnlock.)
func TestSaverSessionPassWithoutRowRefused(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	fp := tokenFingerprint(e.saverLogin(h, e.saverPerson("ssNoRow", "Richtig-123")))
	now := time.Now()
	raw, err := h.issueSaverSessionPass(fp, "", now, now.Add(time.Hour))
	e.must(err)
	pass := &http.Cookie{Name: saverPassCookie, Value: raw}
	if p, ok, err := h.saverPassFrom(saverHTTP("GET", "/schoner", "", pass)); ok || err != nil {
		t.Errorf("Ausweis ohne Zeile: ok=%v err=%v %+v, want abgelehnt", ok, err, p)
	}
	if w := saverUnlockFrom(h, a.inR(1), `{"art":"passwort","kennwort":"Richtig-123"}`, pass); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"verwerfen":true`) {
		t.Errorf("Entsperren mit Ausweis ohne Zeile: %d %s, want 409 verwerfen", w.Code, w.Body)
	}
	sw := httptest.NewRecorder()
	h.SaverSlidesJSON(sw, saverHTTP("GET", "/schoner/slides.json", "", pass))
	if sw.Code != http.StatusUnauthorized {
		t.Errorf("Folien mit Ausweis ohne Zeile: %d, want 401", sw.Code)
	}
}

// L2, Wettlauf: Ein Start, den der Server vor dem Entsperren als gültige Sitzung angenommen hat (hier am anderen Server
// des Verbunds, dessen Zwischenspeicher das Token noch für gültig hält), schreibt erst nach dem Entsperren. Er stuft die
// Sperre nicht wieder hoch und setzt kein Cookie.
func TestSaverStartAcceptedBeforeUnlockWritesAfter(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	other := e.saverH() // anderer Server, eigener Zwischenspeicher
	e.setting("screensaver.on", "true")
	uid := e.saverPerson("ssBefore", "Richtig-123")
	tok := e.saverLogin(h, uid)
	fp := tokenFingerprint(tok)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM session_revocations WHERE token_hash = $1`, fp)
	})
	// der andere Server nimmt die Sitzung an (vor dem Sperren)
	if u := other.sessionUser(saverHTTP("GET", "/", "", tokCookie(tok))); u == nil {
		t.Fatal("Sitzung am anderen Server nicht angenommen")
	}
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, tokCookie(tok)))
	pass := cookieOf(w, "pdh_saver")
	if w.Code != http.StatusOK || pass == nil {
		t.Fatalf("sperren: %d %s", w.Code, w.Body)
	}
	if w := saverUnlockFrom(h, a.inR(1), `{"art":"passwort","kennwort":"Richtig-123"}`, pass); w.Code != http.StatusOK {
		t.Fatalf("Entsperren: %d %s", w.Code, w.Body)
	}
	late := httptest.NewRecorder()
	other.SaverStart(late, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, tokCookie(tok)))
	if lk := e.saverDBLock(fp); lk != nil {
		t.Fatalf("Start nach dem Entsperren sperrt wieder: %v", lk)
	}
	if late.Code != http.StatusUnauthorized || len(late.Result().Cookies()) != 0 {
		t.Errorf("Start nach dem Entsperren: %d, %d Cookies, want 401 ohne Cookies", late.Code, len(late.Result().Cookies()))
	}
}

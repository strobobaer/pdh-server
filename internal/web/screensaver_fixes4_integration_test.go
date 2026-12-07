//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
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

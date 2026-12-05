//go:build integration

package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func onceTestKey(e *atEnv, n string) string {
	s := sha256.Sum256([]byte(e.sfx + n))
	return hex.EncodeToString(s[:16])
}

func TestTerminalOnceStates(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-a", "viewer", true)
	uid2 := e.user("once-b", "viewer", true)
	key := onceTestKey(e, "1")
	path := "/terminal/assistent/stoerung"
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token IN ($1::uuid, $2::uuid)`,
			pageOnceToken("terminal", uid, key), pageOnceToken("terminal", uid2, key))
	})
	ctx := context.Background()
	claim := func(u string) terminalOnceState {
		t.Helper()
		st, err := h.terminalOnceClaim(ctx, u, path, key)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := claim(uid); st != onceNew {
		t.Fatalf("neu: %s", st)
	}
	h.terminalOnceSettle(ctx, uid, path, key, true)
	if st := claim(uid); st != onceDone {
		t.Fatalf("nach ok: %s", st)
	}
	// anderer Benutzer, gleiche Kennung
	if st := claim(uid2); st != onceNew {
		t.Fatalf("anderer Benutzer: %s", st)
	}
	h.terminalOnceSettle(ctx, uid2, path, key, false)
	if st := claim(uid2); st != onceNew {
		t.Fatalf("nach Fehlschlag: %s", st)
	}
	// offen gelassen -> busy
	old := terminalOnceWait
	terminalOnceWait = 300 * time.Millisecond
	t.Cleanup(func() { terminalOnceWait = old })
	if st := claim(uid2); st != onceBusy {
		t.Fatalf("offen: %s", st)
	}
	// älter als 2 min -> unklar
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '3 minutes' WHERE token = $1::uuid`, pageOnceToken("terminal", uid2, key))
	if st := claim(uid2); st != onceUnclear {
		t.Fatalf("alt: %s", st)
	}
}

// Antworten von terminalWizOnce für done, fremde Route, busy, unklar.
func TestTerminalWizOnceReplies(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-r", "viewer", true)
	key := onceTestKey(e, "4")
	key2 := onceTestKey(e, "5")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token IN ($1::uuid, $2::uuid)`,
			pageOnceToken("terminal", uid, key), pageOnceToken("terminal", uid, key2))
	})
	old := terminalOnceWait
	terminalOnceWait = 300 * time.Millisecond
	t.Cleanup(func() { terminalOnceWait = old })
	call := func(path, k string, do func() (int, terminalWizReply)) (int, terminalWizReply) {
		w := httptest.NewRecorder()
		h.terminalWizOnce(w, onceReq(path, url.Values{"once": {k}}), uid, "schon da", do)
		var rep terminalWizReply
		_ = json.Unmarshal(w.Body.Bytes(), &rep)
		return w.Code, rep
	}
	path := "/terminal/assistent/stoerung"
	ok := func() (int, terminalWizReply) { return 200, terminalWizReply{OK: true} }
	if c, r := call(path, key, ok); c != 200 || !r.OK || r.Again {
		t.Fatalf("erst: %d %+v", c, r)
	}
	if c, r := call(path, key, ok); c != 200 || !r.OK || !r.Again || r.Message != "schon da" {
		t.Fatalf("done: %d %+v", c, r)
	}
	if c, r := call("/terminal/assistent/ticket", key, ok); c != 409 || r.OK || r.Step != "pruefen" || r.Error == "" {
		t.Fatalf("fremd: %d %+v", c, r)
	}
	e.exec(`INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, pageOnceToken("terminal", uid, key2), uid, path)
	if c, r := call(path, key2, ok); c != 409 || !r.Busy || r.Step != "pruefen" {
		t.Fatalf("busy: %d %+v", c, r)
	}
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '3 minutes' WHERE token = $1::uuid`, pageOnceToken("terminal", uid, key2))
	if c, r := call(path, key2, ok); c != 200 || !r.OK || !r.Again || !r.Unclear {
		t.Fatalf("unklar: %d %+v", c, r)
	}
}

func TestTerminalWizOncePanic(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-x", "viewer", true)
	key := onceTestKey(e, "6")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token = $1::uuid`, pageOnceToken("terminal", uid, key))
	})
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Panik wurde verschluckt")
			}
		}()
		h.terminalWizOnce(httptest.NewRecorder(), onceReq("/terminal/assistent/stoerung", url.Values{"once": {key}}), uid, "x",
			func() (int, terminalWizReply) { panic("boom") })
	}()
	// Eintrag bleibt offen: derselbe Schlüssel ist busy, nach der Frist unklar, do läuft nicht erneut
	old := terminalOnceWait
	terminalOnceWait = 300 * time.Millisecond
	t.Cleanup(func() { terminalOnceWait = old })
	again := 0
	run := func() (int, terminalWizReply) {
		w := httptest.NewRecorder()
		h.terminalWizOnce(w, onceReq("/terminal/assistent/stoerung", url.Values{"once": {key}}), uid, "x",
			func() (int, terminalWizReply) { again++; return 200, terminalWizReply{OK: true} })
		var rep terminalWizReply
		_ = json.Unmarshal(w.Body.Bytes(), &rep)
		return w.Code, rep
	}
	if c, r := run(); c != 409 || !r.Busy {
		t.Fatalf("nach Panik: %d %+v", c, r)
	}
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '3 minutes' WHERE token = $1::uuid`, pageOnceToken("terminal", uid, key))
	if c, r := run(); c != 200 || !r.Unclear {
		t.Fatalf("nach Frist: %d %+v", c, r)
	}
	if again != 0 {
		t.Fatalf("do lief nach der Panik erneut: %d", again)
	}
}

func TestTerminalWizOnceParallel(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-p", "viewer", true)
	key := onceTestKey(e, "2")
	key2 := onceTestKey(e, "3")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token IN ($1::uuid, $2::uuid)`,
			pageOnceToken("terminal", uid, key), pageOnceToken("terminal", uid, key2))
	})
	path := "/terminal/assistent/stoerung"
	var mu sync.Mutex
	calls := 0
	run := func(key string, ok bool) terminalWizReply {
		w := httptest.NewRecorder()
		r := onceReq(path, url.Values{"once": {key}})
		h.terminalWizOnce(w, r, uid, "schon da", func() (int, terminalWizReply) {
			time.Sleep(200 * time.Millisecond)
			mu.Lock()
			calls++
			mu.Unlock()
			return http.StatusOK, terminalWizReply{OK: ok}
		})
		var rep terminalWizReply
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Errorf("Antwort %s: %v", w.Body.String(), err)
		}
		return rep
	}
	var wg sync.WaitGroup
	reps := make([]terminalWizReply, 2)
	for i := range reps {
		wg.Add(1)
		go func(i int) { defer wg.Done(); reps[i] = run(key, true) }(i)
	}
	wg.Wait()
	if calls != 1 {
		t.Fatalf("do lief %d-mal", calls)
	}
	again := 0
	for _, r := range reps {
		if !r.OK {
			t.Fatalf("Antwort nicht ok: %+v", r)
		}
		if r.Again {
			again++
		}
	}
	if again != 1 {
		t.Fatalf("again bei %d Antworten", again)
	}
	// Misserfolg: danach läuft ein zweiter Aufruf wieder
	calls = 0
	if r := run(key2, false); r.OK {
		t.Fatal("sollte nicht ok sein")
	}
	run(key2, false)
	if calls != 2 {
		t.Fatalf("nach Misserfolg: do lief %d-mal", calls)
	}
}

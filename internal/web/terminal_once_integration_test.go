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
	claim := func(u string) (terminalOnceState, time.Time) {
		t.Helper()
		st, at, err := h.terminalOnceClaim(ctx, u, path, key)
		if err != nil {
			t.Fatal(err)
		}
		return st, at
	}
	st, at := claim(uid)
	if st != onceNew || at.IsZero() {
		t.Fatalf("neu: %s %v", st, at)
	}
	h.terminalOnceSettle(ctx, uid, path, key, at, true)
	if st, _ := claim(uid); st != onceDone {
		t.Fatalf("nach ok: %s", st)
	}
	// anderer Benutzer, gleiche Kennung
	st, at = claim(uid2)
	if st != onceNew {
		t.Fatalf("anderer Benutzer: %s", st)
	}
	h.terminalOnceSettle(ctx, uid2, path, key, at, false)
	if st, _ := claim(uid2); st != onceNew {
		t.Fatalf("nach Fehlschlag: %s", st)
	}
	// offen gelassen -> busy
	old := terminalOnceWait
	terminalOnceWait = 300 * time.Millisecond
	t.Cleanup(func() { terminalOnceWait = old })
	if st, _ := claim(uid2); st != onceBusy {
		t.Fatalf("offen: %s", st)
	}
	// älter als 2 min -> unklar
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '3 minutes' WHERE token = $1::uuid`, pageOnceToken("terminal", uid2, key))
	if st, _ := claim(uid2); st != onceUnclear {
		t.Fatalf("alt: %s", st)
	}
}

// P2: Festhalten trifft nur den eigenen Anspruch. Ein wiederholtes Löschen (oder ein verspätetes Markieren) des ersten
// Versuchs lässt den Anspruch eines Nachfolgers mit derselben Kennung stehen.
func TestTerminalOnceSettleOwnClaim(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-own", "viewer", true)
	key := onceTestKey(e, "own")
	path := terminalOnceSlot("/terminal/assistent/stoerung", "a")
	token := pageOnceToken("terminal", uid, key)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token = $1::uuid`, token)
	})
	ctx := context.Background()
	st, first, err := h.terminalOnceClaim(ctx, uid, path, key)
	if err != nil || st != onceNew {
		t.Fatalf("erster Anspruch: %s %v", st, err)
	}
	h.terminalOnceSettle(ctx, uid, path, key, first, false) // erster Versuch gescheitert: gelöscht
	st, second, err := h.terminalOnceClaim(ctx, uid, path, key)
	if err != nil || st != onceNew || second.Equal(first) {
		t.Fatalf("Nachfolger: %s %v (%v / %v)", st, err, first, second)
	}
	h.terminalOnceSettle(ctx, uid, path, key, first, false) // das wiederholte Löschen des ersten Versuchs
	h.terminalOnceSettle(ctx, uid, path, key, first, true)  // ein verspätetes Markieren des ersten Versuchs
	var got string
	if err := e.pool.QueryRow(ctx, `SELECT path FROM request_once WHERE token = $1::uuid`, token).Scan(&got); err != nil || got != path {
		t.Fatalf("Anspruch des Nachfolgers: %q (%v), erwartet %q offen", got, err, path)
	}
	h.terminalOnceSettle(ctx, uid, path, key, second, true)
	if err := e.pool.QueryRow(ctx, `SELECT path FROM request_once WHERE token = $1::uuid`, token).Scan(&got); err != nil || got != path+terminalOnceOK {
		t.Fatalf("Erfolg des Nachfolgers: %q (%v)", got, err)
	}
}

// F9: Ein blockierter Datenbankaufruf hält weder die Wartephase noch das Festhalten unbegrenzt auf.
func TestTerminalOnceDBTimeBounded(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-db", "viewer", true)
	path := terminalOnceSlot("/terminal/assistent/stoerung", "a")
	oldW, oldD := terminalOnceWait, terminalOnceDBTime
	terminalOnceWait, terminalOnceDBTime = 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { terminalOnceWait, terminalOnceDBTime = oldW, oldD })
	ctx := context.Background()
	hold := 4 * time.Second

	// Wartephase: eine andere Transaktion hat dieselbe Kennung eingetragen, aber noch nicht abgeschlossen – das INSERT wartet
	key := onceTestKey(e, "db1")
	token := pageOnceToken("terminal", uid, key)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token = $1::uuid`, token)
	})
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, token, uid, path); err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(hold); _ = tx.Rollback(context.Background()) }()
	t0 := time.Now()
	_, _, err = h.terminalOnceClaim(ctx, uid, path, key)
	if d := time.Since(t0); d > 2*time.Second || err == nil {
		t.Fatalf("Wartephase: %v nach %v, erwartet Fehler nach höchstens ~0,6 s", err, d)
	}
	time.Sleep(hold) // die andere Transaktion ist beendet

	// Festhalten: der Eintrag ist von einer anderen Transaktion gesperrt
	key2 := onceTestKey(e, "db2")
	token2 := pageOnceToken("terminal", uid, key2)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token = $1::uuid`, token2)
	})
	st, at, err := h.terminalOnceClaim(ctx, uid, path, key2)
	if err != nil || st != onceNew {
		t.Fatalf("Anspruch: %s %v", st, err)
	}
	tx2, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(ctx, `SELECT 1 FROM request_once WHERE token = $1::uuid FOR UPDATE`, token2); err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(hold); _ = tx2.Rollback(context.Background()) }()
	t0 = time.Now()
	h.terminalOnceSettle(ctx, uid, path, key2, at, true)
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("Festhalten dauerte %v, erwartet höchstens ~0,6 s (zwei begrenzte Versuche bzw. einer)", d)
	}
	time.Sleep(hold)
}

// Antworten von terminalWizOnce für done, fremde Route, fremde Anlage, busy, unklar.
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
	ran := 0
	call := func(path, infra, k string) (int, terminalWizReply) {
		w := httptest.NewRecorder()
		h.terminalWizOnce(w, onceReq(path, url.Values{"once": {k}}), uid, infra, "schon da", func(*terminalOnceRun) (int, terminalWizReply) {
			ran++
			return 200, terminalWizReply{OK: true}
		})
		var rep terminalWizReply
		_ = json.Unmarshal(w.Body.Bytes(), &rep)
		return w.Code, rep
	}
	path := "/terminal/assistent/stoerung"
	if c, r := call(path, "anlage-a", key); c != 200 || !r.OK || r.Again {
		t.Fatalf("erst: %d %+v", c, r)
	}
	if c, r := call(path, "anlage-a", key); c != 200 || !r.OK || !r.Again || r.Message != "schon da" {
		t.Fatalf("done: %d %+v", c, r)
	}
	if c, r := call("/terminal/assistent/ticket", "anlage-a", key); c != 409 || r.OK || r.Step != "pruefen" || r.Error == "" {
		t.Fatalf("fremde Route: %d %+v", c, r)
	}
	// F3: dieselbe Kennung an einer anderen Anlage ist fremd, nie „schon da“
	if c, r := call(path, "anlage-b", key); c != 409 || r.OK || r.Again || r.Step != "pruefen" {
		t.Fatalf("fremde Anlage: %d %+v", c, r)
	}
	if ran != 1 {
		t.Fatalf("do lief %d-mal", ran)
	}
	slot := terminalOnceSlot(path, "anlage-a")
	e.exec(`INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, pageOnceToken("terminal", uid, key2), uid, slot)
	if c, r := call(path, "anlage-a", key2); c != 409 || !r.Busy || r.Step != "pruefen" {
		t.Fatalf("busy: %d %+v", c, r)
	}
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '3 minutes' WHERE token = $1::uuid`, pageOnceToken("terminal", uid, key2))
	if c, r := call(path, "anlage-a", key2); c != 200 || !r.OK || !r.Again || !r.Unclear {
		t.Fatalf("unklar: %d %+v", c, r)
	}
}

// P3: Eine Panik vor dem Speichern gibt die Kennung frei („Nochmal“ legt an); eine Panik beim Speichern lässt sie offen
// (busy, nach der Frist unklar, do läuft nicht erneut).
func TestTerminalWizOncePanic(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	uid := e.user("once-x", "viewer", true)
	keyBefore, keyWriting := onceTestKey(e, "6"), onceTestKey(e, "7")
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE token IN ($1::uuid, $2::uuid)`,
			pageOnceToken("terminal", uid, keyBefore), pageOnceToken("terminal", uid, keyWriting))
	})
	old := terminalOnceWait
	terminalOnceWait = 300 * time.Millisecond
	t.Cleanup(func() { terminalOnceWait = old })
	panicking := func(key string, writing bool) {
		defer func() {
			if recover() == nil {
				t.Error("Panik wurde verschluckt")
			}
		}()
		h.terminalWizOnce(httptest.NewRecorder(), onceReq("/terminal/assistent/stoerung", url.Values{"once": {key}}), uid, "a", "x",
			func(run *terminalOnceRun) (int, terminalWizReply) { run.writing = writing; panic("boom") })
	}
	again := 0
	run := func(key string) (int, terminalWizReply) {
		w := httptest.NewRecorder()
		h.terminalWizOnce(w, onceReq("/terminal/assistent/stoerung", url.Values{"once": {key}}), uid, "a", "x",
			func(*terminalOnceRun) (int, terminalWizReply) { again++; return 200, terminalWizReply{OK: true} })
		var rep terminalWizReply
		_ = json.Unmarshal(w.Body.Bytes(), &rep)
		return w.Code, rep
	}

	// vor dem Speichern: frei, der nächste Aufruf führt aus
	panicking(keyBefore, false)
	if c, r := run(keyBefore); c != 200 || !r.OK || r.Again || again != 1 {
		t.Fatalf("nach Panik vor dem Speichern: %d %+v, do lief %d-mal", c, r, again)
	}

	// beim Speichern: offen
	again = 0
	panicking(keyWriting, true)
	if c, r := run(keyWriting); c != 409 || !r.Busy {
		t.Fatalf("nach Panik beim Speichern: %d %+v", c, r)
	}
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '3 minutes' WHERE token = $1::uuid`, pageOnceToken("terminal", uid, keyWriting))
	if c, r := run(keyWriting); c != 200 || !r.Unclear {
		t.Fatalf("nach Frist: %d %+v", c, r)
	}
	if again != 0 {
		t.Fatalf("do lief nach der Panik beim Speichern erneut: %d", again)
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
		h.terminalWizOnce(w, r, uid, "a", "schon da", func(*terminalOnceRun) (int, terminalWizReply) {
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

//go:build integration

// „Neue Buchung beginnen“ nach einem unklaren Ausgang (POST /inventory/book/once/close): Die alte
// Einmal-Kennung wird verbindlich verworfen – eine noch laufende Buchung wird abgewartet, eine später
// ankommende bucht nie mehr. Material buchen und Umbuchen, Rechte, fremde Person, Zeitgrenze.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BookOnceClose ./internal/web/
package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type onceAnswer struct {
	code  int
	state string
	once  string
}

func (e *srEnv) closeOnce(uid, once, art string) onceAnswer {
	f := url.Values{"once": {once}}
	if art != "" {
		f.Set("art", art)
	}
	w := e.serve("/inventory/book/once/close", e.h.MaterialBookOnceCloseWeb, e.req("POST", "/inventory/book/once/close", uid, f))
	var got struct{ State, Once string }
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	return onceAnswer{w.Code, got.State, got.Once}
}

func (e *srEnv) onceState(uid, query string) string {
	w := e.serve("/inventory/book/once", e.h.MaterialBookOnceWeb, e.req("GET", "/inventory/book/once?"+query, uid, nil))
	var got struct{ State string }
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	return got.State
}

func (e *srEnv) bookIn(uid, once, part, node, qty string) string {
	e.t.Helper()
	w := e.serve("/inventory/book", e.h.MaterialBookWeb, e.req("POST", "/inventory/book", uid, pos(url.Values{"art": {"in"}, "once": {once}}, part, node, qty)))
	_, er := redirectMsg(e.t, w)
	return er
}

func TestBookOnceCloseBook(t *testing.T) {
	e := newSREnv(t)
	n1 := e.node("OC-1 ", "regal", "", "")
	p := e.part("OC-T ", "")
	e.stock(p, n1, 5)
	uid := e.person("ocbo", "inventory.book")
	other := e.person("ocb2", "inventory.book")
	corr := e.person("occo", "inventory.correct")
	view := e.person("ocvi", "inventory.view")
	e.warm()
	e.cleanOnce(uid, other, corr)

	// (a) verworfen, bevor die Buchung ankommt: „closed“ mit neuer Kennung; die alte bucht nie mehr
	a := e.closeOnce(uid, "oc1-"+e.sfx, "")
	if a.code != http.StatusOK || a.state != "closed" || a.once == "" || a.once == "oc1-"+e.sfx {
		t.Fatalf("verwerfen ohne Buchung: %+v", a)
	}
	if er := e.bookIn(uid, "oc1-"+e.sfx, p, n1, "2"); er != errBookClosed.Error() || e.stockAt(p, n1) != 5 {
		t.Errorf("Buchung nach dem Verwerfen: %q, Bestand %v", er, e.stockAt(p, n1))
	}
	if s := e.onceState(uid, "once=oc1-"+e.sfx); s != "closed" {
		t.Errorf("Stand nach dem Verwerfen: %q", s)
	}
	if b := e.closeOnce(uid, "oc1-"+e.sfx, ""); b.state != "closed" || b.once == "" || b.once == a.once {
		t.Errorf("zweites Verwerfen: %+v", b)
	}
	// mit der neuen Kennung wird gebucht
	if er := e.bookIn(uid, a.once, p, n1, "2"); er != "" || e.stockAt(p, n1) != 7 {
		t.Errorf("neue Kennung: %q, Bestand %v", er, e.stockAt(p, n1))
	}

	// (b) erst gebucht, dann verworfen: „done“, keine neue Kennung
	if er := e.bookIn(uid, "oc2-"+e.sfx, p, n1, "1"); er != "" {
		t.Fatalf("Buchung: %q", er)
	}
	if b := e.closeOnce(uid, "oc2-"+e.sfx, ""); b.code != http.StatusOK || b.state != "done" || b.once != "" {
		t.Errorf("verwerfen nach der Buchung: %+v", b)
	}
	if s := e.onceState(uid, "once=oc2-"+e.sfx); s != "done" {
		t.Errorf("Stand nach der Buchung: %q", s)
	}
	if er := e.bookIn(uid, "oc2-"+e.sfx, p, n1, "1"); er != errBookDone.Error() || e.stockAt(p, n1) != 8 {
		t.Errorf("doppelt: %q, Bestand %v", er, e.stockAt(p, n1))
	}

	// (d) Rechte: ohne Buchungsrecht 403; das Korrektur-Recht genügt für Material buchen, nicht fürs Umbuchen
	for _, c := range []struct {
		who, art string
		code     int
	}{{view, "", 403}, {view, "transfer", 403}, {corr, "", 200}, {corr, "transfer", 403}} {
		if got := e.closeOnce(c.who, "oc3-"+e.sfx, c.art); got.code != c.code {
			t.Errorf("Recht %s/%q: HTTP %d, erwartet %d", c.who, c.art, got.code, c.code)
		}
	}
	if got := e.closeOnce(uid, "", ""); got.code != http.StatusBadRequest {
		t.Errorf("ohne Kennung: HTTP %d", got.code)
	}
	// eine fremde Person verwirft nur ihre eigene Kennung (der Schlüssel enthält die Person)
	if got := e.closeOnce(other, "oc4-"+e.sfx, ""); got.state != "closed" {
		t.Fatalf("fremde Person: %+v", got)
	}
	if er := e.bookIn(uid, "oc4-"+e.sfx, p, n1, "1"); er != "" || e.stockAt(p, n1) != 9 {
		t.Errorf("Kennung einer anderen Person verworfen: %q, Bestand %v", er, e.stockAt(p, n1))
	}
	if s := e.onceState(uid, "once=oc4-"+e.sfx); s != "done" {
		t.Errorf("eigener Stand: %q", s)
	}
}

// (c) Läuft die Buchung noch (Kennung in ihrer offenen Transaktion eingetragen), wartet das Verwerfen:
// Schreibt sie fest, heißt es „done“; rollt sie zurück, „closed“. Nach der Zeitgrenze „unknown“.
func TestBookOnceCloseWaitsForRunningBooking(t *testing.T) {
	e := newSREnv(t)
	uid := e.person("ocwa", "inventory.book")
	e.warm()
	e.cleanOnce(uid)

	for _, commit := range []bool{true, false} {
		once := "ocw-" + map[bool]string{true: "c", false: "r"}[commit] + "-" + e.sfx
		tx, err := e.pool.Begin(e.ctx)
		e.must(err)
		e.must(pageOnceClaimTx("book", "/inventory/book", uid, once)(e.ctx, tx))
		res := make(chan onceAnswer, 1)
		go func() { res <- e.closeOnce(uid, once, "") }()
		select {
		case got := <-res:
			t.Fatalf("commit=%v: Verwerfen wartet nicht auf die laufende Buchung: %+v", commit, got)
		case <-time.After(700 * time.Millisecond):
		}
		if commit {
			e.must(tx.Commit(e.ctx))
		} else {
			e.must(tx.Rollback(e.ctx))
		}
		want := map[bool]string{true: "done", false: "closed"}[commit]
		select {
		case got := <-res:
			if got.state != want || (got.once != "") != !commit {
				t.Errorf("commit=%v: %+v, erwartet %q", commit, got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("commit=%v: keine Antwort", commit)
		}
	}
	// nach dem Zurückrollen ist die Kennung verworfen: eine späte Buchung scheitert in ihrer Transaktion
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	if err := pageOnceClaimTx("book", "/inventory/book", uid, "ocw-r-"+e.sfx)(e.ctx, tx); err != errBookClosed {
		t.Errorf("späte Buchung: %v", err)
	}
	_ = tx.Rollback(e.ctx)

	// Zeitgrenze: Entscheidet sich die laufende Buchung nicht, heißt es „unknown“ – nichts wird freigegeben
	old := onceCloseWait
	onceCloseWait = 300 * time.Millisecond
	t.Cleanup(func() { onceCloseWait = old })
	tx, err = e.pool.Begin(e.ctx)
	e.must(err)
	e.must(pageOnceClaimTx("book", "/inventory/book", uid, "ocw-t-"+e.sfx)(e.ctx, tx))
	if got := e.closeOnce(uid, "ocw-t-"+e.sfx, ""); got.code != http.StatusOK || got.state != "unknown" || got.once != "" {
		t.Errorf("Zeitgrenze: %+v", got)
	}
	e.must(tx.Rollback(e.ctx))
	if s := e.onceState(uid, "once=ocw-t-"+e.sfx); s != "open" {
		t.Errorf("nach der Zeitgrenze: %q", s)
	}
}

// Nach „Neue Buchung beginnen“ trägt das Formular eine frische `_once`-Kennung der allgemeinen Doppel-Absende-Sperre
// (pdh-book.js, restart): Mit der alten `_once` würde die neue Buchung von RequestOnceMiddleware nur weitergeleitet
// und nicht ausgeführt, mit einer frischen wird sie gebucht. Vollständige Kette: Middleware, Handler, Datenbank.
func TestBookOnceCloseFreshFormToken(t *testing.T) {
	e := newSREnv(t)
	n1 := e.node("OCF-1 ", "regal", "", "")
	p := e.part("OCF-T ", "")
	e.stock(p, n1, 5)
	uid := e.person("ocfr", "inventory.book")
	e.warm()
	e.cleanOnce(uid)
	tokA, tokB := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() { e.exec(`DELETE FROM request_once WHERE token IN ($1::uuid, $2::uuid)`, tokA, tokB) })
	post := func(formTok, once, qty string) string {
		h := e.h.RequestOnceMiddleware(http.HandlerFunc(e.h.MaterialBookWeb))
		w := e.serve("/inventory/book", h.ServeHTTP,
			e.req("POST", "/inventory/book?_once="+formTok, uid, pos(url.Values{"art": {"in"}, "once": {once}}, p, n1, qty)))
		_, er := redirectMsg(t, w)
		return er
	}

	x := "ocf-x-" + e.sfx
	y := e.closeOnce(uid, x, "").once // die erste Buchung ist verworfen, neue Buchungs-Kennung
	if y == "" {
		t.Fatal("keine neue Kennung")
	}
	// erster Versuch mit _once=A und der verworfenen Kennung: abgelehnt, A bleibt verbraucht (Status < 400)
	if er := post(tokA, x, "2"); er != errBookClosed.Error() || e.stockAt(p, n1) != 5 {
		t.Fatalf("erster Versuch: %q, Bestand %v", er, e.stockAt(p, n1))
	}
	// neue Buchung mit frischer _once=B: wird gebucht
	if er := post(tokB, y, "2"); er != "" || e.stockAt(p, n1) != 7 {
		t.Errorf("neue Buchung mit frischer _once: %q, Bestand %v", er, e.stockAt(p, n1))
	}
}

// (e) Umbuchen: dieselbe Regel mit art=transfer; die Kennung gilt je Seite für sich.
func TestBookOnceCloseTransfer(t *testing.T) {
	e := newSREnv(t)
	n1, n2 := e.node("OCU-1 ", "regal", "", ""), e.node("OCU-2 ", "regal", "", "")
	p := e.part("OCU-T ", "")
	e.stock(p, n1, 5)
	uid := e.person("ocut", "inventory.book")
	e.warm()
	e.cleanOnce(uid)

	if a := e.closeOnce(uid, "ocu1-"+e.sfx, "transfer"); a.state != "closed" || a.once == "" {
		t.Fatalf("verwerfen: %+v", a)
	}
	w := e.postTransfer(uid, transferForm("ocu1-"+e.sfx, n1, n2, p, "2"))
	if _, er := redirectMsg(t, w); er != errBookClosed.Error() || e.stockAt(p, n1) != 5 || e.stockAt(p, n2) != 0 {
		t.Errorf("Umbuchung nach dem Verwerfen: %q, Bestand %v/%v", er, e.stockAt(p, n1), e.stockAt(p, n2))
	}
	if strings.Contains(w.Header().Get("Location"), "ok=1") { // nicht gebucht: die Positionen kommen zurück
		t.Errorf("Weiterleitung: %s", w.Header().Get("Location"))
	}
	if s := e.onceState(uid, "art=transfer&once=ocu1-"+e.sfx); s != "closed" {
		t.Errorf("Stand Umbuchen: %q", s)
	}
	// dieselbe Kennung auf „Material buchen“ ist nicht verworfen
	if s := e.onceState(uid, "once=ocu1-"+e.sfx); s != "open" {
		t.Errorf("Stand Material buchen: %q", s)
	}
	if _, er := redirectMsg(t, e.postTransfer(uid, transferForm("ocu2-"+e.sfx, n1, n2, p, "2"))); er != "" {
		t.Fatalf("Umbuchung: %q", er)
	}
	if b := e.closeOnce(uid, "ocu2-"+e.sfx, "transfer"); b.state != "done" || b.once != "" {
		t.Errorf("verwerfen nach der Umbuchung: %+v", b)
	}
	if e.stockAt(p, n2) != 2 {
		t.Errorf("Bestand am Ziel: %v", e.stockAt(p, n2))
	}
}

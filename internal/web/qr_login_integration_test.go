//go:build integration

// Anmeldung per QR-Code: Handy verknüpfen, am PC scannen lassen, bestätigen, abschließen – und alles, was nicht gehen darf.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run QRLogin ./internal/web/
package web

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const qrTestUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140 Safari/537.36 Edg/140"

type qrEnv struct {
	*pkEnv
	uid, login string
	secret     []byte
	backup     []string
	tok        *http.Cookie // Sitzung am Handy
	key        *softKey
	rt         *chi.Mux
}

var qrPWA = &http.Cookie{Name: pwaCookie, Value: "1"}

func newQREnv(t *testing.T) *qrEnv {
	f := &qrEnv{pkEnv: newPKEnv(t)}
	old := f.id(`SELECT COALESCE((SELECT value FROM app_settings WHERE key = $1), 'off')`, qrLoginSetting)
	t.Cleanup(func() { f.exec(`UPDATE app_settings SET value = $1 WHERE key = $2`, old, qrLoginSetting) })
	f.setting(qrLoginSetting, "on")
	f.uid, f.login = authAccount(f.atEnv, "zz-qr", "admin", "richtig", false)
	f.secret, f.backup = f.enrol(f.uid)
	f.warm()
	f.tok = f.session(f.login, f.secret)
	f.key = f.passkey(f.tok, f.secret)
	f.rt = chi.NewRouter()
	f.rt.Post("/login/qr/start", f.h.LoginQRStart)
	f.rt.Get("/login/qr/status", f.h.LoginQRStatus)
	f.rt.Post("/login/qr", f.h.LoginQRPost)
	return f
}

// phone ruft einen Handler als angemeldete Person am Handy auf (installierte Webseite).
func (f *qrEnv) phone(fn http.HandlerFunc, path string, vals url.Values, tok *http.Cookie, extra ...*http.Cookie) *httptest.ResponseRecorder {
	return f.asUser(func(w http.ResponseWriter, r *http.Request) {
		for _, c := range append(extra, qrPWA) {
			r.AddCookie(c)
		}
		fn(w, r)
	}, pkHost+path, vals, tok)
}

// question: Frage an das Handy und Stand aus der Seite.
func qrQuestion(t *testing.T, body string) (challenge, stand string) {
	t.Helper()
	_, form, ok := strings.Cut(body, `id="pk-confirm"`)
	if !ok {
		t.Fatalf("keine Frage an das Handy in der Seite")
	}
	_, st, _ := strings.Cut(form, `name="stand"`)
	var o struct{ Challenge string }
	if err := json.Unmarshal([]byte(attr(form, "data-ask")), &o); err != nil {
		t.Fatal(err)
	}
	return o.Challenge, attr(st, "value")
}

func (f *qrEnv) link() {
	f.t.Helper()
	ch, stand := qrQuestion(f.t, f.phone(f.h.TwoFactorPage, "/zwei-faktor", nil, f.tok).Body.String())
	rec := f.phone(f.h.QRPhoneLink, "/zwei-faktor/handy/verknuepfen", url.Values{"stand": {stand}, "antwort": {f.key.sign(ch)}}, f.tok)
	if to := rec.Header().Get("Location"); !strings.HasSuffix(to, "msg=qr-handy") || setCookieValue(rec, qrPhoneCookie) == nil {
		f.t.Fatalf("nicht verknüpft: %s", to)
	}
	f.noted(f.uid, "kann jetzt Anmeldungen am PC bestätigen")
}

// pending: Kennwort am PC eingegeben, Cookie der halben Anmeldung.
func (f *qrEnv) pending() *http.Cookie {
	f.t.Helper()
	p := setCookieValue(f.serve(f.h.LoginPost, http.MethodPost, "/login", url.Values{"email": {f.login}, "password": {"richtig"}}), twoFACookie)
	if p == nil {
		f.t.Fatal("keine halbe Anmeldung")
	}
	return p
}

type qrShown struct {
	State, ID, QR string
	Number        int
}

func (f *qrEnv) pc(method, path string, vals url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return f.serve(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("User-Agent", qrTestUA)
		f.rt.ServeHTTP(w, r)
	}, method, path, vals, cookies...)
}

// show: neuer QR-Code. Den Code selbst nennt die Antwort nur im Bild; hier kommt er aus qrStart.
func (f *qrEnv) show(p *http.Cookie) (code, number, id string) {
	f.t.Helper()
	var a qrAsk
	f.serve(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("User-Agent", qrTestUA)
		pl := f.h.secondStepUser(r)
		if pl == nil || !f.h.qrOffered(r, pl) {
			f.t.Fatal("kein QR-Code angeboten")
		}
		var err error
		a, err = f.h.qrStart(r, pl)
		f.must(err)
	}, http.MethodPost, "/login/qr/start", nil, p)
	return a.Code, fmt.Sprint(a.Number), a.ID
}

func (f *qrEnv) state(p *http.Cookie, id string) string {
	var m map[string]string
	_ = json.Unmarshal(f.pc(http.MethodGet, "/login/qr/status?id="+id, nil, p).Body.Bytes(), &m)
	return m["state"]
}

func (f *qrEnv) finish(p *http.Cookie, id string) *httptest.ResponseRecorder {
	return f.pc(http.MethodPost, "/login/qr", url.Values{"id": {id}}, p)
}

// approve: am Handy öffnen und mit der Zahl bestätigen; liefert das Ende der Adresse.
func (f *qrEnv) approve(code, number string) string {
	f.t.Helper()
	page := f.phone(f.h.QRApproveScan, qrPhonePath, url.Values{"code": {code}}, f.tok).Body.String()
	ch, stand := qrQuestion(f.t, page)
	return f.answer(code, number, stand, f.key.sign(ch))
}

func (f *qrEnv) answer(code, number, stand, ans string) string {
	rec := f.phone(f.h.QRApproveConfirm, qrPhonePath+"/bestaetigen", url.Values{"code": {code}, "number": {number}, "stand": {stand}, "antwort": {ans}}, f.tok)
	return f.outcome(rec)
}

// outcome: Ende der Adresse; eine Kennung wird zu dem, was die Seite dafür anzeigt („msg=approved“, „msg=rejected“).
func (f *qrEnv) outcome(rec *httptest.ResponseRecorder) string {
	_, q, _ := strings.Cut(rec.Header().Get("Location"), "?")
	if strings.HasPrefix(q, "vorgang=") {
		body := f.phone(f.h.QRApprovePage, qrPhonePath+"?"+q, nil, f.tok).Body.String()
		for _, s := range []string{qrOK, qrRejected} {
			if strings.Contains(body, qrPhoneTexts[s]) {
				return "msg=" + s
			}
		}
	}
	return q
}

func (f *qrEnv) reject(code string) string {
	return f.outcome(f.phone(f.h.QRApproveReject, qrPhonePath+"/ablehnen", url.Values{"code": {code}}, f.tok))
}

func (f *qrEnv) denied(what string, p *http.Cookie, id string) {
	f.t.Helper()
	if setCookieValue(f.finish(p, id), "pdh_token") != nil {
		f.t.Errorf("%s: Sitzung trotzdem ausgestellt", what)
	}
}

func TestQRLoginFlow(t *testing.T) {
	f := newQREnv(t)
	p := f.pending()
	if rec := f.pc(http.MethodPost, "/login/qr/start", nil, p); rec.Code != http.StatusNotFound {
		t.Errorf("ohne verknüpftes Handy: %d %s", rec.Code, rec.Body.String())
	}
	f.link()

	rec := f.pc(http.MethodPost, "/login/qr/start", nil, p)
	var d qrShown
	f.must(json.Unmarshal(rec.Body.Bytes(), &d))
	if d.State != qrOpen || !strings.HasPrefix(d.QR, "data:image/png") || d.Number < 10 || d.Number > 99 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Start: %s %v", rec.Body.String(), rec.Header())
	}
	if strings.Contains(rec.Body.String(), qrLoginPrefix) {
		t.Error("die Antwort nennt den Code im Klartext")
	}

	code, number, id := f.show(p)
	if s := f.state(p, d.ID); s != qrExpired {
		t.Errorf("ersetzter QR-Code: %s", s)
	}
	if s := f.state(p, id); s != qrOpen {
		t.Errorf("neu: %s", s)
	}
	f.denied("noch nicht bestätigt", p, id)
	page := f.phone(f.h.QRApproveScan, qrPhonePath, url.Values{"code": {code}}, f.tok).Body.String()
	for _, w := range []string{"Edge · Windows", `action="/am-pc-anmelden/ablehnen"`} {
		if !strings.Contains(page, w) {
			t.Errorf("Angaben am Handy ohne %q", w)
		}
	}
	if s := f.state(p, id); s != qrScanned {
		t.Errorf("nach dem Scannen: %s", s)
	}
	if q := f.approve(code, number); q != "msg=approved" {
		t.Fatalf("bestätigen: %s", q)
	}
	if s := f.state(p, id); s != qrOK {
		t.Errorf("bestätigt: %s", s)
	}
	tok := setCookieValue(f.finish(p, id), "pdh_token")
	f.valid("PC", tok, true)
	if s := f.h.parseSessionToken(tok.Value); !s.mfa {
		t.Error("Sitzung zählt nicht als mit Zwei-Faktor")
	}
	f.denied("zweites Mal", p, id)
	if f.id(`SELECT (last_used_at IS NOT NULL)::text FROM login_qr_phones WHERE user_id = $1::uuid`, f.uid) != "true" {
		t.Error("letzte Benutzung fehlt")
	}
}

// Ohne halbe Anmeldung sieht jede Antwort gleich aus und verrät nichts.
func TestQRLoginAnonymous(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	_, _, id := f.show(p)
	var seen []string
	for _, x := range []string{id, uuid.NewString(), "quatsch"} {
		rec := f.pc(http.MethodGet, "/login/qr/status?id="+x, nil)
		seen = append(seen, fmt.Sprint(rec.Code, rec.Body.String()))
	}
	if seen[0] != seen[1] || seen[1] != seen[2] || !strings.Contains(seen[0], "401") {
		t.Errorf("Antworten verschieden: %q", seen)
	}
	if rec := f.pc(http.MethodPost, "/login/qr/start", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("Start: %d", rec.Code)
	}
	if rec := f.finish(nilCookie, id); setCookieValue(rec, "pdh_token") != nil {
		t.Error("Abschluss ohne halbe Anmeldung")
	}
}

var nilCookie = &http.Cookie{Name: "nichts", Value: "x"}

// Bestätigt wird genau der Browser, der den Code gezeigt hat – auch bei zwei Anmeldungen in derselben Sekunde.
func TestQRLoginBoundToBrowser(t *testing.T) {
	f := newQREnv(t)
	f.link()
	earlySecond()
	mine, other := f.pending(), f.pending()
	if mine.Value == other.Value {
		t.Fatal("zwei halbe Anmeldungen haben denselben Ausweis")
	}
	code, number, id := f.show(mine)
	if q := f.approve(code, number); q != "msg=approved" {
		t.Fatal(q)
	}
	if s := f.state(other, id); s != qrExpired {
		t.Errorf("fremder Browser sieht den Stand: %s", s)
	}
	f.denied("fremder Browser", other, id)
	f.valid("eigener Browser", setCookieValue(f.finish(mine, id), "pdh_token"), true)
}

func TestQRLoginOtherPerson(t *testing.T) {
	f := newQREnv(t)
	f.link()
	code, number, id := f.show(f.pending())
	uid2, login2 := authAccount(f.atEnv, "zz-qr2", "admin", "richtig", false)
	secret2, _ := f.enrol(uid2)
	f.warm()
	g := *f
	g.uid, g.login, g.secret = uid2, login2, secret2
	g.tok = g.session(login2, secret2)
	g.key = g.passkey(g.tok, secret2)
	g.link()
	for _, c := range []string{code, qrLoginPrefix + strings.Repeat("A", 43), "http://x"} {
		body := g.phone(g.h.QRApproveScan, qrPhonePath, url.Values{"code": {c}}, g.tok).Body.String()
		if !strings.Contains(body, qrPhoneTexts[qrUnknown]) || strings.Contains(body, "pk-confirm") {
			t.Errorf("fremder Code %q wird gezeigt", c)
		}
	}
	// Die Frage gehört zum eigenen Code: auf einen anderen angewendet gilt sie nicht.
	own, _, _ := g.show(g.pending())
	ch, stand := qrQuestion(t, g.phone(g.h.QRApproveScan, qrPhonePath, url.Values{"code": {own}}, g.tok).Body.String())
	if q := g.answer(code, number, stand, g.key.sign(ch)); q != "" {
		t.Errorf("Frage für anderen Code angenommen: %s", q)
	}
	if st, _, err := f.h.qrApprove(f.ctx, uid2, code, number, qrPhone{Phone: g.phoneID()}); err != nil || st != qrUnknown {
		t.Errorf("fremd bestätigen: %s %v", st, err)
	}
	if v, err := f.h.qrReject(f.ctx, uid2, code, ""); err != nil || v.State != qrUnknown {
		t.Errorf("fremd ablehnen: %+v %v", v, err)
	}
	// der Passkey der anderen Person bestätigt auch in der eigenen Sitzung nichts
	ch, stand = qrQuestion(t, f.phone(f.h.QRApproveScan, qrPhonePath, url.Values{"code": {code}}, f.tok).Body.String())
	if q := f.answer(code, number, stand, g.key.sign(ch)); q != "" {
		t.Errorf("fremder Passkey: %s", q)
	}
	if f.id(`SELECT status FROM login_qr_requests WHERE id = $1::uuid`, id) != "open" {
		t.Error("Anfrage wurde von einer fremden Person verändert")
	}
}

func (f *qrEnv) phoneID() string {
	return f.id(`SELECT id::text FROM login_qr_phones WHERE user_id = $1::uuid`, f.uid)
}

func TestQRLoginWrongNumberRejectExpired(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()

	code, number, id := f.show(p)
	if q := f.approve(code, "00"); q != "err=wrong" {
		t.Errorf("falsche Zahl: %s", q)
	}
	if s := f.state(p, id); s != qrWrong {
		t.Errorf("Stand: %s", s)
	}
	if st, _, _ := f.h.qrApprove(f.ctx, f.uid, code, number, qrPhone{Phone: f.phoneID()}); st != qrWrong {
		t.Errorf("zweiter Versuch mit richtiger Zahl: %s", st)
	}
	rec := f.finish(p, id)
	if setCookieValue(rec, "pdh_token") != nil || !strings.Contains(rec.Body.String(), msgQRWrong) || !strings.Contains(rec.Body.String(), msgQRNext) {
		t.Error("Grund oder anderer Weg fehlt")
	}

	code, number, id = f.show(p)
	if q := f.approve(code, number); q != "msg=approved" {
		t.Fatal(q)
	}
	if q := f.reject(code); q != "msg=rejected" {
		t.Errorf("ablehnen: %s", q)
	}
	f.denied("nach dem Bestätigen abgelehnt", p, id)
	if s := f.state(p, id); s != qrRejected {
		t.Errorf("Stand: %s", s)
	}

	code, number, id = f.show(p)
	f.exec(`UPDATE login_qr_requests SET expires_at = now() - interval '1 second' WHERE id = $1::uuid`, id)
	if st, _, _ := f.h.qrApprove(f.ctx, f.uid, code, number, qrPhone{Phone: f.phoneID()}); st != qrExpired {
		t.Errorf("abgelaufen bestätigt: %s", st)
	}
	f.exec(`UPDATE login_qr_requests SET status = 'approved', phone_id = $2::uuid WHERE id = $1::uuid`, id, f.phoneID())
	f.denied("bestätigt, aber zu spät abgeschlossen", p, id)
	if s := f.state(p, id); s != qrExpired {
		t.Errorf("Stand: %s", s)
	}
}

// Wettläufe: Aus einer Anfrage entsteht höchstens eine Sitzung; zwei Handys bestätigen nicht beide.
func TestQRLoginRaces(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	code, number, id := f.show(p)
	by := qrPhone{Phone: f.phoneID()}
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string]int{}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, _, err := f.h.qrApprove(f.ctx, f.uid, code, number, by)
			mu.Lock()
			defer mu.Unlock()
			got[st]++
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got[qrOK] != 8 {
		t.Errorf("dieselbe Bestätigung mehrfach: %v", got)
	}
	var pl *pendingLogin
	f.serve(func(_ http.ResponseWriter, r *http.Request) { pl = f.h.secondStepUser(r) }, http.MethodGet, "/", nil, p)
	done := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := f.h.qrFinish(f.ctx, pl, id)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			if ok {
				done++
			}
		}()
	}
	wg.Wait()
	if done != 1 {
		t.Errorf("%d Abschlüsse statt einem", done)
	}
	// gleichzeitig neue QR-Codes: höchstens einer gilt
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); f.pc(http.MethodPost, "/login/qr/start", nil, p) }()
	}
	wg.Wait()
	if n := f.id(`SELECT count(*)::text FROM login_qr_requests WHERE user_id = $1::uuid AND status IN ('open', 'approved')`, f.uid); n != "1" {
		t.Errorf("gültige Anfragen: %s", n)
	}
}

// Zwischen Bestätigen und Abschließen ändert sich etwas: Es entsteht keine Sitzung.
func TestQRLoginChangedMeanwhile(t *testing.T) {
	for name, change := range map[string]func(*qrEnv){
		"passwort geändert": func(f *qrEnv) {
			f.exec(`UPDATE users SET tokens_valid_after = now() + interval '5 seconds' WHERE id = $1::uuid`, f.uid)
		},
		"konto gesperrt":   func(f *qrEnv) { f.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, f.uid) },
		"handy entfernt":   func(f *qrEnv) { f.exec(`DELETE FROM login_qr_phones WHERE user_id = $1::uuid`, f.uid) },
		"passkey entfernt": func(f *qrEnv) { f.exec(`DELETE FROM user_passkeys WHERE user_id = $1::uuid`, f.uid) },
		"schalter aus":     func(f *qrEnv) { f.setting(qrLoginSetting, "off") },
		"2fa zurück":       func(f *qrEnv) { f.must(ResetTwoFactor(f.ctx, f.pool, f.uid)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newQREnv(t)
			f.link()
			p := f.pending()
			code, number, id := f.show(p)
			if q := f.approve(code, number); q != "msg=approved" {
				t.Fatal(q)
			}
			var pl *pendingLogin
			f.serve(func(_ http.ResponseWriter, r *http.Request) { pl = f.h.secondStepUser(r) }, http.MethodGet, "/", nil, p)
			change(f)
			f.denied(name, p, id)
			if name != "schalter aus" { // dieselbe Prüfung noch einmal im Speicher, ohne den Umweg über die Seite
				if _, ok, err := f.h.qrFinish(f.ctx, pl, id); ok || err != nil {
					t.Errorf("qrFinish: %v %v", ok, err)
				}
			}
		})
	}
}

// Ersatzcode und Zurücksetzen nehmen das verknüpfte Handy mit.
func TestQRLoginBackupCodeUnlinks(t *testing.T) {
	f := newQREnv(t)
	f.link()
	dev, _, _ := f.device(true, false)
	f.exec(`UPDATE app_devices SET qr_login_at = now() WHERE id = $1::uuid`, dev)
	if f.backupLogin(f.login, f.backup[0]) == nil {
		t.Fatal("Ersatzcode")
	}
	if f.h.qrHasPhone(f.ctx, f.uid) {
		t.Error("nach dem Ersatzcode ist noch ein Handy verknüpft")
	}
	if n := f.id(`SELECT count(*)::text FROM app_devices WHERE id = $1::uuid AND qr_login_at IS NOT NULL AND mfa AND revoked_at IS NULL`, dev); n != "0" {
		t.Error("App-Gerät bestätigt noch")
	}
}

func TestQRLoginNotOffered(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	offered := func(ua string, extra ...*http.Cookie) (ok bool) {
		f.serve(func(_ http.ResponseWriter, r *http.Request) {
			r.Header.Set("User-Agent", ua)
			ok = f.h.qrOffered(r, f.h.secondStepUser(r))
		}, http.MethodGet, "/login/2fa", nil, append(extra, p)...)
		return ok
	}
	if !offered(qrTestUA) {
		t.Fatal("am PC nicht angeboten")
	}
	if offered("Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) Safari") {
		t.Error("am Handy angeboten")
	}
	u, err := f.h.loadAccount(f.ctx, f.uid)
	f.must(err)
	term, err := f.h.users.IssueToken(u, time.Hour, map[string]interface{}{"device": "x"})
	f.must(err)
	if offered(qrTestUA, &http.Cookie{Name: "pdh_token", Value: term}) {
		t.Error("am Terminal angeboten")
	}
	f.h.mirror.On = true
	if offered(qrTestUA) {
		t.Error("am Spiegel angeboten")
	}
	f.h.mirror.On = false
	f.serve(func(_ http.ResponseWriter, r *http.Request) {
		pl := f.h.secondStepUser(r)
		pl.Enrol = "x"
		if f.h.qrOffered(r, pl) {
			t.Error("beim Pflicht-Einrichten angeboten")
		}
	}, http.MethodGet, "/login/2fa", nil, p)
	f.setting(qrLoginSetting, "off")
	if offered(qrTestUA) {
		t.Error("trotz Schalter aus angeboten")
	}
}

// Der Server räumt selbst auf und begrenzt die Zahl der QR-Codes.
func TestQRLoginLimitAndCleanup(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	for i := 0; i < qrLoginMax; i++ {
		if rec := f.pc(http.MethodPost, "/login/qr/start", nil, p); rec.Code != http.StatusOK {
			t.Fatalf("%d: %d", i, rec.Code)
		}
	}
	if rec := f.pc(http.MethodPost, "/login/qr/start", nil, p); rec.Code != http.StatusTooManyRequests {
		t.Errorf("keine Grenze: %d", rec.Code)
	}
	f.exec(`UPDATE login_qr_requests SET expires_at = now() - interval '11 minutes' WHERE user_id = $1::uuid`, f.uid)
	if rec := f.pc(http.MethodPost, "/login/qr/start", nil, p); rec.Code != http.StatusOK {
		t.Errorf("nach dem Aufräumen: %d", rec.Code)
	}
	if n := f.id(`SELECT count(*)::text FROM login_qr_requests WHERE user_id = $1::uuid`, f.uid); n != "1" {
		t.Errorf("nicht aufgeräumt: %s", n)
	}
	// auch ohne neuen QR-Code: der stündliche Lauf (StartExternalExpiry)
	f.exec(`UPDATE login_qr_requests SET expires_at = now() - interval '11 minutes' WHERE user_id = $1::uuid`, f.uid)
	f.h.mlock.locked = true // auch während der Wartungssperre
	f.h.accountsHourly(f.ctx)
	f.h.mlock.locked = false
	if n := f.id(`SELECT count(*)::text FROM login_qr_requests WHERE user_id = $1::uuid`, f.uid); n != "0" {
		t.Errorf("Lauf räumt nicht auf: %s", n)
	}
}

// Falsche Zahlen zählen als Fehlversuche: Die Bremse hält dann auch die richtige Bestätigung und den Abschluss auf.
func TestQRLoginBrake(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	code, _, _ := f.show(p)
	if q := f.approve(code, "00"); q != "err=wrong" {
		t.Fatal(q)
	}
	blocked := false
	for i := 0; i < 500 && !blocked; i++ { // weitere Fehlversuche desselben Absenders
		f.serve(func(_ http.ResponseWriter, r *http.Request) {
			res, err := f.h.factorBrake(r, func(context.Context) (totpResult, error) { return totpResult{}, nil })
			f.must(err)
			blocked = res.Wait > 0
		}, http.MethodPost, "/", nil)
	}
	if !blocked {
		t.Fatal("Bremse greift nicht")
	}
	code, number, id := f.show(p)
	if q := f.approve(code, number); q == "msg=approved" {
		t.Error("trotz Bremse bestätigt")
	}
	f.exec(`UPDATE login_qr_requests SET status = 'approved', phone_id = $2::uuid WHERE id = $1::uuid`, id, f.phoneID())
	f.denied("gebremster Absender", p, id)
}

func TestQRLoginSwitchAndRemove(t *testing.T) {
	f := newQREnv(t)
	f.link()
	f.setting(qrLoginSetting, "off")
	sw := func(v url.Values) string {
		_, q, _ := strings.Cut(f.phone(f.h.QRSwitchSave, "/zwei-faktor/qr-schalter", v, f.tok).Header().Get("Location"), "?")
		return q
	}
	if q := sw(url.Values{"on": {"1"}}); q != "err=nachweis" || f.h.qrLoginOn(f.ctx) {
		t.Errorf("ohne Nachweis: %s", q)
	}
	if q := sw(url.Values{"on": {"1"}, "proof": {"richtig"}}); q != "msg=qr-an" || !f.h.qrLoginOn(f.ctx) {
		t.Errorf("einschalten: %s", q)
	}
	f.show(f.pending())
	if q := sw(url.Values{"on": {"0"}}); q != "msg=qr-ab" || f.h.qrLoginOn(f.ctx) {
		t.Errorf("ausschalten: %s", q)
	}
	if n := f.id(`SELECT count(*)::text FROM login_qr_requests WHERE user_id = $1::uuid`, f.uid); n != "0" {
		t.Error("offene Anfragen überleben das Ausschalten")
	}
	f.setting(qrLoginSetting, "on")

	// ohne Recht und ohne zweiten Faktor
	_, plain := authAccount(f.atEnv, "zz-qr3", "user", "richtig", false)
	f.warm()
	rec := f.asUser(f.h.QRSwitchSave, pkHost+"/zwei-faktor/qr-schalter", url.Values{"on": {"0"}}, f.session(plain, nil))
	if !strings.HasSuffix(rec.Header().Get("Location"), "err=recht") || !f.h.qrLoginOn(f.ctx) {
		t.Errorf("ohne Recht: %s", rec.Header().Get("Location"))
	}

	rm := chi.NewRouter()
	rm.Post("/zwei-faktor/handy/{art}/{id}/entfernen", f.h.QRPhoneRemove)
	path := "/zwei-faktor/handy/web/" + f.phoneID() + "/entfernen"
	if to := f.phone(rm.ServeHTTP, path, nil, f.tok).Header().Get("Location"); !strings.HasSuffix(to, "err=nachweis") {
		t.Errorf("entfernen ohne Nachweis: %s", to)
	}
	if to := f.phone(rm.ServeHTTP, path, url.Values{"proof": {"richtig"}}, f.tok).Header().Get("Location"); !strings.HasSuffix(to, "msg=qr-weg") {
		t.Errorf("entfernen: %s", to)
	}
	f.noted(f.uid, "bestätigt keine Anmeldungen am PC mehr")
	if f.h.qrHasPhone(f.ctx, f.uid) || f.count(f.uid) != "1" {
		t.Error("Handy noch da oder Passkey mit entfernt")
	}
}

// Kachel „Meine verknüpften Handys“: nur die eigenen; ohne Handy der Link zum Einrichten, ausgeschaltet nichts.
func TestQRLoginPhonesWidget(t *testing.T) {
	f := newQREnv(t)
	d, ok := widgetDef("list_qr_phones")
	if !ok || d.Category != catPersonal {
		t.Fatalf("Kachel fehlt: %+v", d)
	}
	load := func(uid string) []listItem {
		t.Helper()
		v, err := d.load(f.h, f.ctx, uid, WidgetInstance{}, func(string) bool { return true })
		f.must(err)
		return v.([]listItem)
	}
	if l := load(f.uid); len(l) != 1 || l[0].URL != "/zwei-faktor#handy" || l[0].Title != "Noch kein Handy verknüpft" {
		t.Errorf("ohne Handy: %+v", l)
	}
	f.link()
	if l := load(f.uid); len(l) != 1 || l[0].Title == "Noch kein Handy verknüpft" || !strings.Contains(l[0].Sub, "Verknüpft: ") {
		t.Errorf("mit Handy: %+v", l)
	}
	other, _ := authAccount(f.atEnv, "zz-qr4", "admin", "richtig", false)
	if l := load(other); len(l) != 1 || l[0].URL != "/zwei-faktor" || l[0].Title != "Noch kein Handy verknüpft" {
		t.Errorf("andere Person ohne zweiten Faktor: %+v", l)
	}
	f.setting(qrLoginSetting, "off")
	if l := load(f.uid); len(l) != 0 {
		t.Errorf("ausgeschaltet: %+v", l)
	}
}

// Ablehnen nach dem Ende: Ist der PC schon angemeldet, sagt es die Seite deutlich; Abgelaufenes und Ersetztes bleibt es.
func TestQRLoginRejectTooLate(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	code, number, id := f.show(p)
	if q := f.approve(code, number); q != "msg=approved" {
		t.Fatal(q)
	}
	f.valid("PC", setCookieValue(f.finish(p, id), "pdh_token"), true)
	if b := f.phone(f.h.QRApprovePage, qrPhonePath+"?vorgang="+id, nil, f.tok).Body.String(); !strings.Contains(b, qrPhoneTexts[qrOK]) {
		t.Error("„Bestätigt“ verschwindet, sobald der PC eingelöst hat")
	}
	if q := f.reject(code); q != "err=used" {
		t.Errorf("schon angemeldet: %s", q)
	}
	if body := f.phone(f.h.QRApprovePage, qrPhonePath+"?err=used", nil, f.tok).Body.String(); !strings.Contains(body, "Der PC ist bereits angemeldet") {
		t.Error("Warnung fehlt auf der Seite")
	}
	p = f.pending()
	old, _, _ := f.show(p)
	code, _, id = f.show(p) // ersetzt old
	if q := f.reject(old); q != "err=expired" {
		t.Errorf("ersetzt: %s", q)
	}
	if v, err := f.h.qrReject(f.ctx, f.uid, old, ""); err != nil || !strings.Contains(v.rejectNote(), "replaced") || !strings.Contains(v.rejectNote(), "Edge") {
		t.Errorf("Protokoll: %q %v", v.rejectNote(), err)
	}
	f.exec(`UPDATE login_qr_requests SET expires_at = now() - interval '1 second' WHERE id = $1::uuid`, id)
	if q := f.reject(code); q != "err=expired" {
		t.Errorf("abgelaufen: %s", q)
	}
	if s := f.id(`SELECT status FROM login_qr_requests WHERE id = $1::uuid`, id); s != qrOpen {
		t.Errorf("abgelaufene Anfrage verändert: %s", s)
	}
}

// Die Seite zeigt „bestätigt“ nur, wenn es so ist, und nimmt keinen Code aus der Adresse oder von fremden Seiten.
func TestQRLoginPageProofAndOrigin(t *testing.T) {
	f := newQREnv(t)
	f.link()
	code, number, id := f.show(f.pending())
	page := func(q string) string {
		return f.phone(f.h.QRApprovePage, qrPhonePath+"?"+q, nil, f.tok).Body.String()
	}
	for _, q := range []string{"msg=approved", "err=approved", "msg=rejected", "err=rejected", "vorgang=" + id, "vorgang=" + uuid.NewString(), "vorgang=x"} {
		if b := page(q); strings.Contains(b, qrPhoneTexts[qrOK]) || strings.Contains(b, qrPhoneTexts[qrRejected]) {
			t.Errorf("?%s zeigt ein Ergebnis ohne Beleg", q)
		}
	}
	scanner := func(what, body string) {
		t.Helper()
		if strings.Contains(body, "pk-confirm") || !strings.Contains(body, "data-scan-only") {
			t.Errorf("%s: nicht nur der Scanner", what)
		}
	}
	scanner("Code in der Adresse", page("code="+url.QueryEscape(code)))
	scanner("fremde Seite", f.phone(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		f.h.QRApproveScan(w, r)
	}, qrPhonePath, url.Values{"code": {code}}, f.tok).Body.String())
	rec := f.phone(f.h.ScanWeb, "/scan?code="+url.QueryEscape(code), nil, f.tok)
	if to := rec.Header().Get("Location"); to != qrPhonePath {
		t.Errorf("/scan leitet den Code weiter: %s", to)
	}
	if f.id(`SELECT (scanned_at IS NULL)::text FROM login_qr_requests WHERE id = $1::uuid`, id) != "true" {
		t.Error("als gescannt markiert")
	}
	if q := f.approve(code, number); q != "msg=approved" {
		t.Errorf("belegt: %s", q)
	}
}

// Die Frist zählt, wenn die Sperren da sind, nicht beim Beginn der Transaktion.
func TestQRLoginExpiresWhileWaiting(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	by := qrPhone{Phone: f.phoneID()}
	var pl *pendingLogin
	f.serve(func(_ http.ResponseWriter, r *http.Request) { pl = f.h.secondStepUser(r) }, http.MethodGet, "/", nil, p)
	// held: fn wartet auf die Sperre lock, während die Anfrage abläuft
	held := func(id, lock, arg string, fn func()) {
		t.Helper()
		f.exec(`UPDATE login_qr_requests SET expires_at = clock_timestamp() + interval '1 second' WHERE id = $1::uuid`, id)
		tx, err := f.pool.Begin(f.ctx)
		f.must(err)
		defer tx.Rollback(f.ctx)
		_, err = tx.Exec(f.ctx, lock, arg)
		f.must(err)
		done := make(chan struct{})
		go func() { defer close(done); fn() }()
		select {
		case <-done:
			t.Error("hat nicht auf die Sperre gewartet")
		case <-time.After(1500 * time.Millisecond):
		}
		f.must(tx.Commit(f.ctx))
		<-done
	}
	locks := map[string]func(id string) (string, string){
		"Handy": func(string) (string, string) {
			return `SELECT 1 FROM login_qr_phones WHERE id = $1::uuid FOR UPDATE`, by.Phone
		},
		"Anfrage": func(id string) (string, string) {
			return `SELECT 1 FROM login_qr_requests WHERE id = $1::uuid FOR UPDATE`, id
		},
	}
	for name, lock := range locks {
		code, number, id := f.show(p)
		q, arg := lock(id)
		held(id, q, arg, func() {
			if st, _, err := f.h.qrApprove(f.ctx, f.uid, code, number, by); st != qrExpired || err != nil {
				t.Errorf("%s: bestätigen %s %v", name, st, err)
			}
		})
		if name == "Anfrage" {
			code, _, id = f.show(p)
			q, arg = lock(id)
			held(id, q, arg, func() {
				if v, err := f.h.qrLookup(f.ctx, f.uid, code, requestOrigin{}, ""); v.State != qrExpired || err != nil {
					t.Errorf("lesen: %s %v", v.State, err)
				}
			})
		}
		_, _, id = f.show(p)
		f.exec(`UPDATE login_qr_requests SET status = 'approved', phone_id = $2::uuid WHERE id = $1::uuid`, id, by.Phone)
		q, arg = lock(id)
		held(id, q, arg, func() {
			if _, ok, err := f.h.qrFinish(f.ctx, pl, id); ok || err != nil {
				t.Errorf("%s: einlösen %v %v", name, ok, err)
			}
		})
	}
}

// Wird ein App-Gerät gerade entknüpft, liest, markiert und lehnt es nichts mehr ab – auch wenn der Aufruf schon läuft.
func TestQRLoginUnlinkWhileReading(t *testing.T) {
	f := newQREnv(t)
	f.link()
	dev, _, _ := f.device(true, false)
	code, _, id := f.show(f.pending())
	for name, fn := range map[string]func() (qrView, error){
		"lesen":    func() (qrView, error) { return f.h.qrLookup(f.ctx, f.uid, code, requestOrigin{}, dev) },
		"ablehnen": func() (qrView, error) { return f.h.qrReject(f.ctx, f.uid, code, dev) },
	} {
		f.exec(`UPDATE app_devices SET qr_login_at = now() WHERE id = $1::uuid`, dev)
		tx, err := f.pool.Begin(f.ctx)
		f.must(err)
		defer tx.Rollback(f.ctx)
		_, err = tx.Exec(f.ctx, `UPDATE app_devices SET qr_login_at = NULL WHERE id = $1::uuid`, dev)
		f.must(err)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if v, err := fn(); err != nil || v.State != qrNoPhone || v.IP != "" {
				t.Errorf("%s: %+v %v", name, v, err)
			}
		}()
		select {
		case <-done:
			t.Errorf("%s: hat nicht gewartet", name)
		case <-time.After(300 * time.Millisecond):
		}
		f.must(tx.Commit(f.ctx))
		<-done
	}
	if f.id(`SELECT (status = 'open' AND scanned_at IS NULL)::text FROM login_qr_requests WHERE id = $1::uuid`, id) != "true" {
		t.Error("Anfrage verändert")
	}
}

// Entfernen macht offene und bestätigte Anfragen ungültig; neu verknüpfen belebt sie nicht.
func TestQRLoginUnlinkDropsRequests(t *testing.T) {
	f := newQREnv(t)
	f.link()
	p := f.pending()
	f.grant(f.uid, permAppUse, "", true)
	f.warm()
	dev, tok, key := f.device(true, false)
	f.appLink(key, tok)
	again := func() { f.exec(`UPDATE app_devices SET qr_login_at = now() WHERE id = $1::uuid`, dev) }

	code, number, id := f.show(p)
	if c, m := f.app("POST", "/approve", fmt.Sprintf(`{"code":%q,"number":%q}`, code, number), key, tok); c != 200 {
		t.Fatalf("bestätigen: %d %v", c, m)
	}
	if c, m := f.app("POST", "/link", `{"on":false}`, key, tok); c != 200 || m["linked"] != false { // ohne Code
		t.Fatalf("ausschalten: %d %v", c, m)
	}
	again()
	f.denied("App: alte Bestätigung", p, id)
	code, number, _ = f.show(p)
	if _, err := f.h.qrAppLink(f.ctx, f.uid, dev, false); err != nil {
		t.Fatal(err)
	}
	again()
	if st, _, err := f.h.qrApprove(f.ctx, f.uid, code, number, qrPhone{App: dev}); st != qrExpired || err != nil {
		t.Errorf("App: offene Anfrage nach neuem Verknüpfen: %s %v", st, err)
	}

	code, number, id = f.show(p)
	if q := f.approve(code, number); q != "msg=approved" {
		t.Fatal(q)
	}
	rm := chi.NewRouter()
	rm.Post("/zwei-faktor/handy/{art}/{id}/entfernen", f.h.QRPhoneRemove)
	open, _, _ := f.show(f.pending()) // zweiter Browser, noch offen
	f.phone(rm.ServeHTTP, "/zwei-faktor/handy/web/"+f.phoneID()+"/entfernen", url.Values{"proof": {"richtig"}}, f.tok)
	f.mu.Lock()
	f.notes = nil
	f.mu.Unlock()
	f.link()
	f.denied("Web: alte Bestätigung", p, id)
	if v, err := f.h.qrLookup(f.ctx, f.uid, open, requestOrigin{}, ""); err != nil || v.State != qrExpired {
		t.Errorf("Web: offene Anfrage gilt weiter: %s %v", v.State, err)
	}
}

// ── PDH-App ──────────────────────────────────────────────────

func (f *qrEnv) device(mfa, team bool) (id, token string, key *ecdsa.PrivateKey) {
	f.t.Helper()
	k, pub := appTestKey(f.t)
	tok, err := newAppToken()
	f.must(err)
	id = f.id(`INSERT INTO app_devices (user_id, public_key, key_fingerprint, token_sha256, platform, app_version, label, mfa, team)
		VALUES ($1::uuid, $2, $3, $4, 'android', '9.0.0', $5, $6, $7) RETURNING id::text`, f.uid, pub, appKeyFingerprint(pub), hashAppToken(tok), "qr "+f.sfx, mfa, team)
	f.t.Cleanup(func() {
		appDeviceCache.forget(id)
		_, _ = f.pool.Exec(f.ctx, `DELETE FROM app_devices WHERE id = $1::uuid`, id)
	})
	return id, tok, k
}

func (f *qrEnv) app(method, path, body string, key *ecdsa.PrivateKey, tok string) (int, map[string]any) {
	f.t.Helper()
	rt := chi.NewRouter()
	rt.With(f.h.AppAuth).Get("/api/app/v1/login-qr", f.h.AppQRStateAPI)
	rt.With(f.h.AppAuth).Get("/api/app/v1/login-qr/request", f.h.AppQRRequestAPI)
	rt.With(f.h.AppAuth, f.h.AppWrite).Post("/api/app/v1/login-qr/link", f.h.AppQRLinkAPI)
	rt.With(f.h.AppAuth, f.h.AppWrite).Post("/api/app/v1/login-qr/approve", f.h.AppQRApproveAPI)
	rt.With(f.h.AppAuth, f.h.AppWrite).Post("/api/app/v1/login-qr/reject", f.h.AppQRRejectAPI)
	var b []byte
	if body != "" {
		b = []byte(body)
	}
	r := appSignedRequest(f.t, key, method, "/api/app/v1/login-qr"+path, b, time.Now(), strings.ReplaceAll(uuid.NewString(), "-", ""))
	if b != nil {
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	}
	r.Header.Set("Authorization", "PDHApp "+tok)
	r.Header.Set("X-PDH-App-Version", "9.0.0")
	r.Header.Set("X-PDH-Once", uuid.NewString())
	r.RemoteAddr = f.a.inR(3)
	rec := httptest.NewRecorder()
	f.h.TwoFactorMiddleware(rt).ServeHTTP(rec, r)
	return rec.Code, appJSON(f.t, rec)
}

// appLink schaltet die QR-Anmeldung am Gerät mit einem frischen Code der Person ein.
func (f *qrEnv) appLink(key *ecdsa.PrivateKey, tok string) {
	f.t.Helper()
	f.now = f.now.Add(time.Minute) // jeder Code gilt einmal
	if c, m := f.app("POST", "/link", fmt.Sprintf(`{"on":true,"totp":%q}`, f.code(f.secret)), key, tok); c != 200 || m["linked"] != true {
		f.t.Fatalf("einschalten: %d %v", c, m)
	}
	f.noted(f.uid, "kann jetzt Anmeldungen am PC bestätigen")
}

// Ein Gerät, das jemand anderes für die Person freigegeben hat, wird ohne ihren Authenticator nicht zum zweiten Faktor.
func TestQRLoginAppLinkNeedsCode(t *testing.T) {
	f := newQREnv(t)
	f.grant(f.uid, permAppUse, "", true)
	f.warm()
	_, tok, key := f.device(true, false)
	f.now = f.now.Add(time.Minute)
	good := f.code(f.secret)
	wrong := "000000"
	if wrong == good {
		wrong = "000001"
	}
	for name, body := range map[string]string{"ohne": `{"on":true}`, "falsch": fmt.Sprintf(`{"on":true,"totp":%q}`, wrong),
		"Ersatzcode": fmt.Sprintf(`{"on":true,"totp":%q}`, f.backup[0]), "Kennwort": `{"on":true,"totp":"richtig"}`} {
		if c, m := f.app("POST", "/link", body, key, tok); c != 422 || m["code"] != "app_qr_totp" {
			t.Errorf("%s: %d %v", name, c, m)
		}
	}
	if f.h.qrHasPhone(f.ctx, f.uid) {
		t.Fatal("trotzdem verknüpft")
	}
	if n := f.id(`SELECT count(*)::text FROM user_totp_backup WHERE user_id = $1::uuid AND used_at IS NOT NULL`, f.uid); n != "0" {
		t.Error("Ersatzcode verbraucht")
	}
	if n := f.id(`SELECT fails::text FROM user_totp WHERE user_id = $1::uuid`, f.uid); n != "1" {
		t.Errorf("falscher Code zählt nicht genau einmal als Fehlversuch: %s", n)
	}
	body := fmt.Sprintf(`{"on":true,"totp":%q}`, good)
	if c, m := f.app("POST", "/link", body, key, tok); c != 200 {
		t.Fatalf("richtig: %d %v", c, m)
	}
	_, tok2, key2 := f.device(true, false)
	if c, _ := f.app("POST", "/link", body, key2, tok2); c != 422 {
		t.Errorf("derselbe Code noch einmal: %d", c)
	}
}

func TestQRLoginApp(t *testing.T) {
	f := newQREnv(t)
	f.grant(f.uid, permAppUse, "", true)
	f.warm()
	dev, tok, key := f.device(true, false)
	if c, m := f.app("GET", "", "", key, tok); c != 200 || m["enabled"] != true || m["possible"] != true || m["linked"] != false {
		t.Fatalf("Stand: %d %v", c, m)
	}
	if f.h.qrHasPhone(f.ctx, f.uid) {
		t.Error("die App zählt schon ohne Einschalten")
	}
	f.appLink(key, tok)
	p := f.pending()
	code, number, id := f.show(p)
	c, m := f.app("GET", "/request?code="+url.QueryEscape(code), "", key, tok)
	if c != 200 || m["browser"] != "Edge" || m["os"] != "Windows" || m["same_network"] != true {
		t.Errorf("Angaben: %d %v", c, m)
	}
	if _, has := m["number"]; has {
		t.Error("die Angaben nennen die Zahl")
	}
	body := func(n string) string { return fmt.Sprintf(`{"code":%q,"number":%q}`, code, n) }
	for i := 0; i < 2; i++ { // auch die Wiederholung antwortet „approved“
		if c, m := f.app("POST", "/approve", body(number), key, tok); c != 200 || m["state"] != qrOK {
			t.Fatalf("bestätigen: %d %v", c, m)
		}
	}
	f.valid("PC", setCookieValue(f.finish(p, id), "pdh_token"), true)

	code, _, _ = f.show(p)
	if c, m := f.app("POST", "/approve", body("00"), key, tok); c != 422 || m["code"] != "app_qr_number" {
		t.Errorf("falsche Zahl: %d %v", c, m)
	}
	code, _, id = f.show(p)
	if c, m := f.app("POST", "/reject", body(""), key, tok); c != 200 || m["state"] != qrRejected {
		t.Errorf("ablehnen: %d %v", c, m)
	}
	f.denied("abgelehnt", p, id)
	code, number, id = f.show(p)
	if c, _ := f.app("POST", "/approve", body(number), key, tok); c != 200 || setCookieValue(f.finish(p, id), "pdh_token") == nil {
		t.Fatal("anmelden")
	}
	if c, m := f.app("POST", "/reject", body(""), key, tok); c != 409 || m["code"] != "app_qr_used" {
		t.Errorf("zu spät abgelehnt: %d %v", c, m)
	}
	if c, m := f.app("GET", "/request?code=pdh-login:x", "", key, tok); c != 404 || m["code"] != "app_qr_unknown" {
		t.Errorf("unbekannt: %d %v", c, m)
	}

	// gesperrtes Gerät nach dem Bestätigen
	code, number, id = f.show(p)
	if c, _ := f.app("POST", "/approve", body(number), key, tok); c != 200 {
		t.Fatal(c)
	}
	f.exec(`UPDATE app_devices SET revoked_at = now() WHERE id = $1::uuid`, dev)
	f.denied("Gerät gesperrt", p, id)

	// Team-Gerät und Gerät ohne zweiten Faktor
	f.link() // damit weiter ein QR-Code angeboten wird
	code, number, _ = f.show(p)
	for name, d := range map[string][2]bool{"ohne Zwei-Faktor": {false, false}, "Team": {true, true}} {
		_, tok, key := f.device(d[0], d[1])
		if c, m := f.app("POST", "/link", `{"on":true}`, key, tok); c != 403 {
			t.Errorf("%s einschalten: %d %v", name, c, m)
		}
		if c, m := f.app("POST", "/approve", body(number), key, tok); c != 403 {
			t.Errorf("%s bestätigen: %d %v", name, c, m)
		}
	}
	// geeignet, aber nicht eingeschaltet: erfährt nichts und verändert nichts
	_, tok, key = f.device(true, false)
	code, number, id = f.show(p)
	if c, m := f.app("GET", "/request?code="+url.QueryEscape(code), "", key, tok); c != 403 || m["code"] != "app_qr_not_linked" || m["ip"] != nil {
		t.Errorf("nicht eingeschaltet lesen: %d %v", c, m)
	}
	if c, m := f.app("POST", "/reject", body(""), key, tok); c != 403 || m["code"] != "app_qr_not_linked" {
		t.Errorf("nicht eingeschaltet ablehnen: %d %v", c, m)
	}
	if f.id(`SELECT (status = 'open' AND scanned_at IS NULL)::text FROM login_qr_requests WHERE id = $1::uuid`, id) != "true" {
		t.Error("Anfrage von einem nicht eingeschalteten Gerät verändert")
	}
	if c, m := f.app("POST", "/approve", body(number), key, tok); c != 403 || m["code"] != "app_qr_not_linked" {
		t.Errorf("nicht eingeschaltet: %d %v", c, m)
	}
	f.setting(qrLoginSetting, "off")
	if c, m := f.app("POST", "/approve", body(number), key, tok); c != 409 || m["code"] != "app_qr_off" {
		t.Errorf("Schalter aus: %d %v", c, m)
	}
}

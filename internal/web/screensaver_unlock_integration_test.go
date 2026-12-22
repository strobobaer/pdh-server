//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"pdh/internal/core/users"
)

// saverUnlockH: Handler für die Entsperr-Tests. Netze wie ohne Einstellung (privat = innen und Kartennetz);
// Absender nur dieses Laufs (runAddrs) – ihre Zähler der Bremse werden vorher und danach gelöscht.
func (e *atEnv) saverUnlockH() (*Handler, runAddr) {
	e.t.Helper()
	h := e.saverH()
	h.authNetsFn = func(context.Context) authNetConfig { return authNetConfig{} }
	a := runAddrs(e)
	keys := a.keys()
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle WHERE key = ANY($1)`, keys)
	}
	clean()
	e.t.Cleanup(clean)
	return h, a
}

// saverPerson: Person (keine Systembenutzerin) mit Kennwort pw ("" = ohne Kennwort); die Zähler ihres Kontos
// in der Bremse werden mit aufgeräumt. Anmeldename: name + e.sfx.
func (e *atEnv) saverPerson(name, pw string) string {
	e.t.Helper()
	uid := e.user(name, "viewer", false)
	hash := ""
	if pw != "" {
		b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
		e.must(err)
		hash = string(b)
	}
	e.exec(`UPDATE users SET password_hash = $2 WHERE id = $1::uuid`, uid, hash)
	clean := func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM auth_throttle WHERE key LIKE 'konto:%:'||$1`, uid)
	}
	clean()
	e.t.Cleanup(clean)
	return uid
}

// saverLocked: Person angemeldet, Schoner mit Sperre gestartet – Token beim Sperren und Ausweis.
func (e *atEnv) saverLocked(h *Handler, uid string) (tok string, pass *http.Cookie) {
	e.t.Helper()
	tok = e.saverLogin(h, uid)
	w := httptest.NewRecorder()
	h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, &http.Cookie{Name: "pdh_token", Value: tok}))
	pass = cookieOf(w, "pdh_saver")
	if w.Code != http.StatusOK || pass == nil {
		e.t.Fatalf("sperren: %d %s", w.Code, w.Body)
	}
	fp := tokenFingerprint(tok)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM session_revocations WHERE token_hash = $1`, fp)
	})
	return tok, pass
}

// saverLockedLost: ein am Spiegel (ohne Datenbank) gesperrter Ausweis – die Sperre steht im Ausweis, der Rückzug des
// Tokens ist nirgends gespeichert (er kam nie in der Datenbank an).
func (e *atEnv) saverLockedLost(h *Handler, uid string) (tok string, pass *http.Cookie) {
	e.t.Helper()
	tok = e.saverLogin(h, uid)
	now := time.Now()
	raw, err := h.issueSaverPass(saverPass{Exp: now.Add(12 * time.Hour), LockUser: uid, LockFP: tokenFingerprint(tok), LockUntil: now.Add(time.Hour)})
	e.must(err)
	return tok, &http.Cookie{Name: saverPassCookie, Value: raw}
}

// saverUnlockFrom: POST /schoner/entsperren von der Adresse addr (mit eckigen Klammern bei IPv6).
func saverUnlockFrom(h *Handler, addr, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := saverHTTP("POST", "/schoner/entsperren", body, cookies...)
	r.RemoteAddr = addr + ":5000"
	w := httptest.NewRecorder()
	h.SaverUnlock(w, r)
	return w
}

func tokCookie(tok string) *http.Cookie { return &http.Cookie{Name: "pdh_token", Value: tok} }

func TestSaverUnlockSamePerson(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	uid := e.saverPerson("suSame", "Richtig-123")
	tok, pass := e.saverLocked(h, uid)
	before, ok := h.parseSaverPass(pass.Value)
	if !ok {
		t.Fatal("Ausweis beim Sperren ungültig")
	}
	unlock := func(body string, cs ...*http.Cookie) *httptest.ResponseRecorder {
		return saverUnlockFrom(h, a.inR(1), body, cs...)
	}
	if w := unlock(`{"art":"passwort","kennwort":"falsch"}`, pass); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Fatalf("falsches Kennwort: %d, %d Cookies", w.Code, len(w.Result().Cookies()))
	}
	w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, pass)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("Entsperren: %d %s", w.Code, w.Body)
	}
	nt := cookieOf(w, "pdh_token")
	if nt == nil || nt.Value == "" || nt.Path != "/" {
		t.Fatal("keine neue Sitzung")
	}
	if c := cookieOf(w, "pdh_user_id"); c == nil || c.Value != uid {
		t.Error("pdh_user_id fehlt")
	}
	if u := h.sessionUser(saverHTTP("GET", "/", "", nt)); u == nil || u.ID != uid {
		t.Fatal("neue Sitzung gehört nicht der gesperrten Person")
	}
	np := cookieOf(w, "pdh_saver")
	if np == nil {
		t.Fatal("kein Ausweis nach dem Entsperren")
	}
	p, ok := h.parseSaverPass(np.Value)
	if !ok || p.LockUser != "" || p.LockFP != "" || p.Locked(time.Now()) {
		t.Fatalf("Ausweis nach dem Entsperren noch gesperrt: %+v", p)
	}
	if p.Device != before.Device || !p.Exp.Equal(before.Exp) {
		t.Errorf("Ausweis nach dem Entsperren: Gerät %q Ablauf %v, want %q %v (nie länger)", p.Device, p.Exp, before.Device, before.Exp)
	}
	// Das Token beim Sperren bleibt ungültig
	if h.sessionUser(saverHTTP("GET", "/tickets", "", tokCookie(tok))) != nil {
		t.Fatal("Token beim Sperren gilt nach dem Entsperren wieder")
	}
	// Derselbe Sperr-Ausweis ein zweites Mal: jetzt gibt es eine gültige Sitzung → verwerfen
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, pass, nt); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"verwerfen":true`) || len(w.Result().Cookies()) != 0 {
		t.Fatalf("zweites Entsperren mit Sitzung: %d %s", w.Code, w.Body)
	}
	// Ohne Sperre (abgemeldet) → verwerfen
	raw, err := h.issueSaverPass(saverPass{Exp: time.Now().Add(time.Hour)})
	e.must(err)
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, &http.Cookie{Name: "pdh_saver", Value: raw}); w.Code != http.StatusConflict {
		t.Fatalf("ohne Sperre: %d", w.Code)
	}
	// Sperrfrist abgelaufen → verwerfen
	old, err := h.issueSaverPass(saverPass{LockUser: uid, LockFP: strings.Repeat("a", 64), LockUntil: time.Now().Add(-time.Second), Exp: time.Now().Add(time.Hour)})
	e.must(err)
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, &http.Cookie{Name: "pdh_saver", Value: old}); w.Code != http.StatusConflict {
		t.Fatalf("Sperrfrist vorbei: %d", w.Code)
	}
	// Person inzwischen deaktiviert → verwerfen, keine Sitzung
	_, pass2 := e.saverLocked(h, uid)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, uid)
	if w := unlock(`{"art":"passwort","kennwort":"Richtig-123"}`, pass2); w.Code != http.StatusConflict || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("deaktiviert: %d", w.Code)
	}
}

func TestSaverUnlockNoPasswordAccount(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	uid := e.saverPerson("suNoPw", "")
	_, pass := e.saverLocked(h, uid)
	for i, body := range []string{`{"art":"passwort","kennwort":""}`, `{"art":"passwort","kennwort":"egal"}`} {
		w := saverUnlockFrom(h, a.inR(i+1), body, pass)
		if w.Code == http.StatusOK || cookieOf(w, "pdh_token") != nil {
			t.Fatalf("Konto ohne Kennwort entsperrt mit %s: %d", body, w.Code)
		}
	}
}

func TestSaverUnlockCardOtherPerson(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	locked := e.saverPerson("suCardA", "")
	other := e.saverPerson("suCardB", "")
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('KARTE-A-`+e.sfx+`'))`, locked)
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('KARTE-B-`+e.sfx+`'))`, other)
	_, pass := e.saverLocked(h, locked)
	w := saverUnlockFrom(h, a.inR(1), `{"art":"karte","karte":"KARTE-B-`+e.sfx+`"}`, pass)
	if w.Code == http.StatusOK || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("fremde Karte entsperrt: %d", w.Code)
	}
	// die eigene Karte entsperrt
	w = saverUnlockFrom(h, a.inR(2), `{"art":"karte","karte":"KARTE-A-`+e.sfx+`"}`, pass)
	nt := cookieOf(w, "pdh_token")
	if w.Code != http.StatusOK || nt == nil {
		t.Fatalf("eigene Karte: %d %s", w.Code, w.Body)
	}
	if u := h.sessionUser(saverHTTP("GET", "/", "", nt)); u == nil || u.ID != locked {
		t.Fatal("Sitzung nach der Karte gehört nicht der gesperrten Person")
	}
	// Karte außerhalb eines Kartennetzes: nicht entsperrt
	_, pass2 := e.saverLocked(h, locked)
	if w := saverUnlockFrom(h, a.outR(1), `{"art":"karte","karte":"KARTE-A-`+e.sfx+`"}`, pass2); w.Code == http.StatusOK || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("Karte von außen: %d", w.Code)
	}
}

// (d) Keine Auskunft: falsches Kennwort, Konto ohne Kennwort, fremde und unbekannte Karte – dieselbe Antwort
// (Status, Inhalt, Kopfzeilen, kein Cookie).
func TestSaverUnlockRefusalsLookAlike(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	withPw := e.saverPerson("suLaPw", "Richtig-123")
	noPw := e.saverPerson("suLaNo", "")
	carded := e.saverPerson("suLaCa", "")
	stranger := e.saverPerson("suLaFr", "")
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('LA-EIGEN-`+e.sfx+`'))`, carded)
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('LA-FREMD-`+e.sfx+`'))`, stranger)
	type answer struct {
		code       int
		body, ct   string
		retry      string
		cookies    int
		errHeadSet bool
	}
	got := map[string]answer{}
	try := func(name, uid, body string, n int) {
		_, pass := e.saverLocked(h, uid)
		w := saverUnlockFrom(h, a.inR(n), body, pass)
		got[name] = answer{w.Code, w.Body.String(), w.Header().Get("Content-Type"), w.Header().Get("Retry-After"),
			len(w.Result().Cookies()), w.Header().Get("X-PDH-Error") != ""}
	}
	try("falsches Kennwort", withPw, `{"art":"passwort","kennwort":"falsch"}`, 1)
	try("Konto ohne Kennwort (leer)", noPw, `{"art":"passwort","kennwort":""}`, 2)
	try("Konto ohne Kennwort", noPw, `{"art":"passwort","kennwort":"egal"}`, 3)
	try("fremde Karte", carded, `{"art":"karte","karte":"LA-FREMD-`+e.sfx+`"}`, 4)
	try("unbekannte Karte", carded, `{"art":"karte","karte":"LA-GIBTSNICHT-`+e.sfx+`"}`, 5)
	ref := got["falsches Kennwort"]
	if ref.code != http.StatusUnauthorized || ref.cookies != 0 || !strings.Contains(ref.body, `"msg"`) {
		t.Fatalf("falsches Kennwort: %+v", ref)
	}
	for name, g := range got {
		if g != ref {
			t.Errorf("%s: %+v, want wie falsches Kennwort %+v", name, g, ref)
		}
	}
}

// (a) Das Token, das beim Sperren galt, ist nach dem Entsperren überall ungültig – auch wenn sein Rückzug beim
// Sperren nicht in der Datenbank ankam (z. B. am Spiegel gesperrt): Entsperren zieht es noch einmal zurück.
func TestSaverUnlockKeepsLockTokenRevoked(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	uid := e.saverPerson("suRev", "Richtig-123")
	tok, pass := e.saverLockedLost(h, uid) // Rückzug „verloren“
	fp := tokenFingerprint(tok)
	if e.saverH().sessionUser(saverHTTP("GET", "/tickets", "", tokCookie(tok))) == nil {
		t.Fatal("Ausgangslage: ohne den Eintrag gilt das alte Token am anderen Server")
	}
	w := saverUnlockFrom(h, a.inR(1), `{"art":"passwort","kennwort":"Richtig-123"}`, pass)
	if w.Code != http.StatusOK {
		t.Fatalf("Entsperren: %d %s", w.Code, w.Body)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM session_revocations WHERE token_hash = $1 AND expires_at > now() + interval '1 hour'`, fp).Scan(&n))
	if n != 1 {
		t.Fatalf("Token beim Sperren nicht (lange genug) zurückgezogen: %d Einträge", n)
	}
	for name, srv := range map[string]*Handler{"dieser Server": h, "anderer Server": e.saverH()} {
		if srv.sessionUser(saverHTTP("GET", "/tickets", "", tokCookie(tok))) != nil {
			t.Errorf("%s: Token beim Sperren gilt nach dem Entsperren", name)
		}
	}
	if u := h.sessionUser(saverHTTP("GET", "/", "", cookieOf(w, "pdh_token"))); u == nil || u.ID != uid {
		t.Fatal("neue Sitzung ungültig")
	}
}

// (c) Eine Bremse je Person: Fehlversuche beim Entsperren sperren die Anmeldeseite für diese Person und
// umgekehrt – auch von wechselnden Adressen (die Absender-Bremse greift dabei nicht).
func TestSaverUnlockSharesLoginBrake(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	t.Chdir("../..") // render liest web/templates relativ zum Arbeitsordner
	login := func(name, pw string, n int) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/login", strings.NewReader(url.Values{"email": {name + e.sfx}, "password": {pw}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = a.inR(n) + ":5000"
		w := httptest.NewRecorder()
		h.LoginPost(w, r)
		return w
	}

	// Entsperren → Anmeldeseite
	uid := e.saverPerson("suBrA", "Richtig-123")
	_, pass := e.saverLocked(h, uid)
	for i := 1; i <= throttleFreeFails; i++ {
		if w := saverUnlockFrom(h, a.inR(i), `{"art":"passwort","kennwort":"falsch"}`, pass); w.Code != http.StatusUnauthorized {
			t.Fatalf("Fehlversuch %d: %d", i, w.Code)
		}
	}
	if w := saverUnlockFrom(h, a.inR(6), `{"art":"passwort","kennwort":"Richtig-123"}`, pass); w.Code != http.StatusTooManyRequests ||
		cookieOf(w, "pdh_token") != nil || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "Fehlversuche") {
		t.Fatalf("Entsperren nach %d Fehlversuchen: %d %s", throttleFreeFails, w.Code, w.Body)
	}
	if w := login("suBrA", "Richtig-123", 7); w.Code == http.StatusFound || cookieOf(w, "pdh_token") != nil || !strings.Contains(w.Body.String(), "Fehlversuche") {
		t.Fatalf("Anmeldeseite nach Fehlversuchen beim Entsperren: %d", w.Code)
	}

	// Anmeldeseite → Entsperren
	uid2 := e.saverPerson("suBrB", "Richtig-123")
	_, pass2 := e.saverLocked(h, uid2)
	for i := 1; i <= throttleFreeFails; i++ {
		if w := login("suBrB", "falsch", 7+i); cookieOf(w, "pdh_token") != nil {
			t.Fatalf("Anmeldung %d mit falschem Kennwort", i)
		}
	}
	if w := saverUnlockFrom(h, a.inR(13), `{"art":"passwort","kennwort":"Richtig-123"}`, pass2); w.Code != http.StatusTooManyRequests || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("Entsperren nach Fehlversuchen auf der Anmeldeseite: %d %s", w.Code, w.Body)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM auth_throttle WHERE key = $1`, accountKey("innen", uid2, "")).Scan(&n))
	if n != 1 {
		t.Errorf("Zähler der Person: %d Zeilen", n)
	}
}

// (b) Abmelden und jede neue Anmeldung löschen den Ausweis: Eine Sperre für Person A überdauert keine Anmeldung
// von Person B am selben Browser.
func TestSaverPassClearedOnLoginAndLogout(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	pa := e.saverPerson("suClA", "Richtig-123")
	pb := e.saverPerson("suClB", "Anders-456")
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('CL-B-`+e.sfx+`'))`, pb)
	_, pass := e.saverLocked(h, pa)
	cleared := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		c := cookieOf(w, "pdh_saver")
		if c == nil || c.MaxAge >= 0 || c.Value != "" || c.Path != saverPassPath {
			t.Errorf("%s: Ausweis nicht gelöscht (%+v)", name, c)
		}
	}
	form := func(path string, v url.Values, n int, cookies ...*http.Cookie) *http.Request {
		r := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = a.inR(n) + ":5000"
		for _, c := range cookies {
			r.AddCookie(c)
		}
		return r
	}
	// B meldet sich über die Anmeldeseite an
	w := httptest.NewRecorder()
	h.LoginPost(w, form("/login", url.Values{"email": {"suClB" + e.sfx}, "password": {"Anders-456"}}, 1, pass))
	bt := cookieOf(w, "pdh_token")
	if w.Code != http.StatusFound || bt == nil {
		t.Fatalf("Anmeldung B: %d", w.Code)
	}
	cleared("Anmeldung mit Kennwort", w)
	// B meldet sich ab
	r := httptest.NewRequest("GET", "/logout", nil)
	r.AddCookie(bt)
	r.AddCookie(pass)
	w = httptest.NewRecorder()
	h.Logout(w, r)
	cleared("Abmelden", w)
	// B meldet sich mit Karte an
	w = httptest.NewRecorder()
	h.LoginRFIDWeb(w, form("/login/rfid", url.Values{"uid": {"CL-B-" + e.sfx}}, 2, pass))
	if w.Code != http.StatusFound || cookieOf(w, "pdh_token") == nil {
		t.Fatalf("Anmeldung B mit Karte: %d", w.Code)
	}
	cleared("Anmeldung mit Karte", w)
	// Abmelden ohne Sitzung löscht ihn ebenso
	w = httptest.NewRecorder()
	h.Logout(w, httptest.NewRequest("GET", "/logout", nil))
	cleared("Abmelden ohne Sitzung", w)
}

// (e)/(g) Kurzsitzungen und Terminal-Anmeldungen starten keinen Schoner – 403, keine Cookies, die Sitzung bleibt:
// Kurzsitzung am Claim override ohne Rückkehr-Cookie, Gerätesitzung eines gekoppelten Anlagenterminals,
// PDH-Sitzung am Terminal (tsess).
func TestSaverStartRefusesTerminalSessions(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	e.setting("screensaver.on", "true")
	person := e.saverPerson("ssTsP", "")
	term := e.user("ssTsT", "terminal", true)
	secret, err := newDeviceSecret()
	e.must(err)
	dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'ZZ-Schoner', $2) RETURNING id::text`, term, hashDeviceSecret(secret))
	terminalDevices.forget(dev)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_pdh_sessions WHERE device_id = $1::uuid`, dev)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, dev)
		terminalDevices.forget(dev)
	})
	sign := func(c jwt.MapClaims) string {
		c["iat"], c["exp"] = time.Now().Unix(), time.Now().Add(time.Hour).Unix()
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(h.jwtSecret))
		e.must(err)
		return s
	}
	devTok := sign(jwt.MapClaims{"sub": term, "device": dev})
	tsess := e.id(`INSERT INTO terminal_pdh_sessions (terminal_user_id, person_id, device_id, ticket_sha256, ticket_expires_at, redeemed_at, expires_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, now() + interval '1 minute', now(), now() + interval '15 minutes') RETURNING id::text`,
		term, person, dev, "zz-schoner-"+e.sfx)
	pu, err := h.users.GetByID(e.ctx, person)
	e.must(err)
	ovTok, err := h.issueSessionWith(pu, time.Hour, "pwd", requestOrigin{}, map[string]interface{}{"override": true})
	e.must(err)
	for name, cookies := range map[string][]*http.Cookie{
		"Kurzsitzung ohne Rückkehr-Cookie": {tokCookie(ovTok)},
		"Gerätesitzung":                    {tokCookie(devTok)},
		"PDH-Sitzung am Terminal": {tokCookie(sign(jwt.MapClaims{"sub": person, "override": true, "tsess": tsess, "tdev": dev})),
			{Name: "pdh_return_token", Value: devTok}},
	} {
		if h.sessionUser(saverHTTP("GET", "/tickets", "", cookies...)) == nil {
			t.Fatalf("%s: Ausgangslage – keine gültige Sitzung", name)
		}
		w := httptest.NewRecorder()
		h.SaverStart(w, saverHTTP("POST", "/schoner/start", `{"gesperrt":true}`, cookies...))
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Errorf("%s: %d, %d Cookies, want 403 ohne Cookies", name, w.Code, len(w.Result().Cookies()))
		}
		if h.sessionUser(saverHTTP("GET", "/tickets", "", cookies...)) == nil {
			t.Errorf("%s: Sitzung zurückgezogen", name)
		}
	}
}

// (h) Spiegel: Entsperren folgt mirrorLoginAccept wie die Anmeldung (richtiges Kennwort einer Person ohne
// Spiegel-Recht wie ein falsches), zählt nur im Speicher und schreibt den Rückzug nicht in die Datenbank.
func TestSaverUnlockMirror(t *testing.T) {
	e := newATEnv(t)
	h, a := e.saverUnlockH()
	e.setting("screensaver.on", "true")
	plain := e.saverPerson("suMiP", "Richtig-123")
	admin := e.saverPerson("suMiA", "Richtig-123")
	_, plainPass := e.saverLocked(h, plain)
	adminTok, adminPass := e.saverLockedLost(h, admin)
	fp := tokenFingerprint(adminTok)

	m := e.saverH() // Spiegel, der nur Administratoren anlässt
	m.authNetsFn = h.authNetsFn
	m.mirror = MirrorInfo{On: true, Restricted: true}
	m.mirrorAdminFn = func(r *http.Request) bool {
		u, _ := r.Context().Value("user").(*users.User)
		return u != nil && u.ID == admin
	}
	wrong := saverUnlockFrom(m, a.inR(1), `{"art":"passwort","kennwort":"falsch"}`, plainPass)
	right := saverUnlockFrom(m, a.inR(2), `{"art":"passwort","kennwort":"Richtig-123"}`, plainPass)
	if wrong.Code != http.StatusUnauthorized || right.Code != wrong.Code || right.Body.String() != wrong.Body.String() || len(right.Result().Cookies()) != 0 {
		t.Fatalf("Spiegel, Person ohne Recht: falsch %d %s, richtig %d %s", wrong.Code, wrong.Body, right.Code, right.Body)
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM auth_throttle WHERE key LIKE 'konto:%:'||$1`, plain).Scan(&n))
	if n != 0 {
		t.Errorf("Spiegel hat die Bremse in die Datenbank geschrieben (%d Zeilen)", n)
	}
	w := saverUnlockFrom(m, a.inR(3), `{"art":"passwort","kennwort":"Richtig-123"}`, adminPass)
	if w.Code != http.StatusOK || cookieOf(w, "pdh_token") == nil {
		t.Fatalf("Spiegel, Administrator: %d %s", w.Code, w.Body)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM session_revocations WHERE token_hash = $1`, fp).Scan(&n))
	if n != 0 {
		t.Error("Spiegel hat den Rückzug in die Datenbank geschrieben")
	}
	if m.sessionUser(saverHTTP("GET", "/tickets", "", tokCookie(adminTok))) != nil {
		t.Error("Spiegel: Token beim Sperren gilt nach dem Entsperren")
	}
}

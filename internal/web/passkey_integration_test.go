//go:build integration

// Passkeys mit einem nachgebauten Gerät (softKey): einrichten, anmelden, abweisen, zurücksetzen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Passkey ./internal/web/
package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/google/uuid"
)

const pkHost, pkRP = "https://pdh.example", "pdh.example"

// softKey: ein Passkey samt Gerät.
type softKey struct {
	id, user   []byte
	key        *ecdsa.PrivateKey
	rp, origin string
	count      uint32 // 0 wie bei Apple
	noUV       bool   // nur berührt, Person nicht geprüft
}

var pkB64 = base64.RawURLEncoding

func (k *softKey) client(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return b
}

func (k *softKey) authData(flags byte) []byte {
	sum := sha256.Sum256([]byte(k.rp))
	flags |= 0x01 | 0x08 | 0x10 // berührt, synchronisiert
	if !k.noUV {
		flags |= 0x04
	}
	return binary.BigEndian.AppendUint32(append(sum[:], flags), k.count)
}

// create beantwortet die Frage beim Einrichten.
func (k *softKey) create(t *testing.T, ask string) string {
	t.Helper()
	var o struct {
		Challenge string
		User      struct{ ID string }
		RP        struct{ ID string }
	}
	if err := json.Unmarshal([]byte(ask), &o); err != nil {
		t.Fatalf("Frage unlesbar: %v %s", err, ask)
	}
	k.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	k.id = make([]byte, 20)
	_, _ = rand.Read(k.id)
	k.user, _ = pkB64.DecodeString(o.User.ID)
	if k.rp == "" {
		k.rp = o.RP.ID
	}
	if k.origin == "" {
		k.origin = pkHost
	}
	pub := webauthncose.EC2PublicKeyData{PublicKeyData: webauthncose.PublicKeyData{KeyType: 2, Algorithm: -7}, Curve: 1,
		XCoord: k.key.X.FillBytes(make([]byte, 32)), YCoord: k.key.Y.FillBytes(make([]byte, 32))}
	cose, err := webauthncbor.Marshal(pub)
	if err != nil {
		t.Fatal(err)
	}
	ad := append(k.authData(0x40), make([]byte, 16)...)
	ad = append(binary.BigEndian.AppendUint16(ad, uint16(len(k.id))), k.id...)
	obj, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": append(ad, cose...)})
	if err != nil {
		t.Fatal(err)
	}
	return k.answer(map[string]any{"clientDataJSON": pkB64.EncodeToString(k.client("webauthn.create", o.Challenge)),
		"attestationObject": pkB64.EncodeToString(obj), "transports": []string{"internal", "hybrid"}})
}

// sign beantwortet die Frage beim Anmelden.
func (k *softKey) sign(challenge string) string {
	cd, ad := k.client("webauthn.get", challenge), k.authData(0)
	h := sha256.Sum256(cd)
	sum := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, _ := ecdsa.SignASN1(rand.Reader, k.key, sum[:])
	return k.answer(map[string]any{"clientDataJSON": pkB64.EncodeToString(cd), "authenticatorData": pkB64.EncodeToString(ad),
		"signature": pkB64.EncodeToString(sig), "userHandle": pkB64.EncodeToString(k.user)})
}

func (k *softKey) answer(resp map[string]any) string {
	b, _ := json.Marshal(map[string]any{"id": pkB64.EncodeToString(k.id), "rawId": pkB64.EncodeToString(k.id), "type": "public-key",
		"clientExtensionResults": map[string]any{}, "response": resp})
	return string(b)
}

type pkEnv struct {
	*tfaEnv
	mu    sync.Mutex
	notes []string
}

func newPKEnv(t *testing.T) *pkEnv {
	f := &pkEnv{tfaEnv: newTFAEnv(t)}
	f.h.mailCfg.PublicURL = pkHost
	f.h.ssoPersonNoticeFn = func(uid, body string) { f.mu.Lock(); f.notes = append(f.notes, uid+" "+body); f.mu.Unlock() }
	return f
}

// noted: genau eine Nachricht an die Person mit diesem Wort.
func (f *pkEnv) noted(uid, word string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.notes) != 1 || !strings.HasPrefix(f.notes[0], uid) || !strings.Contains(f.notes[0], word) {
		f.t.Errorf("Nachricht „%s“ fehlt: %q", word, f.notes)
	}
	f.notes = nil
}

func (f *pkEnv) count(uid string) string {
	return f.id(`SELECT count(*)::text FROM user_passkeys WHERE user_id::text = $1`, uid)
}

func attr(body, name string) string {
	_, rest, _ := strings.Cut(body, name+`="`)
	v, _, _ := strings.Cut(rest, `"`)
	return html.UnescapeString(v)
}

// setup: erster Schritt des Einrichtens; Frage und Stand aus der Seite.
func (f *pkEnv) setup(tok *http.Cookie, secret []byte) (ask, state string, rec *httptest.ResponseRecorder) {
	rec = f.asUser(f.h.PasskeySetup, pkHost+"/zwei-faktor/passkey/einrichten", url.Values{"password": {"richtig"}, "code": {f.code(secret)}}, tok)
	f.now = f.now.Add(time.Minute)
	_, form, _ := strings.Cut(rec.Body.String(), `id="pk-new"`)
	_, st, _ := strings.Cut(form, `name="stand"`)
	return attr(form, "data-ask"), attr(st, "value"), rec
}

func (f *pkEnv) confirm(tok *http.Cookie, state, answer string) string {
	rec := f.asUser(f.h.PasskeyConfirm, pkHost+"/zwei-faktor/passkey/bestaetigen", url.Values{"stand": {state}, "antwort": {answer}, "name": {"Mein Telefon"}}, tok)
	return rec.Header().Get("Location")
}

// passkey richtet einen Passkey vollständig ein.
func (f *pkEnv) passkey(tok *http.Cookie, secret []byte) *softKey {
	f.t.Helper()
	ask, state, rec := f.setup(tok, secret)
	if ask == "" {
		f.t.Fatalf("keine Frage: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	k := &softKey{}
	if to := f.confirm(tok, state, k.create(f.t, ask)); !strings.HasSuffix(to, "msg=pk-an") {
		f.t.Fatalf("nicht eingerichtet: %s", to)
	}
	f.mu.Lock()
	f.notes = nil
	f.mu.Unlock()
	return k
}

type pkAsk struct {
	challenge, state string
	cookie           *http.Cookie
}

func (f *pkEnv) start() pkAsk {
	f.t.Helper()
	rec := f.serve(f.h.LoginPasskeyStart, http.MethodPost, pkHost+"/login/passkey/start", nil)
	var o struct {
		PublicKey struct {
			Challenge, RpID, UserVerification string
			AllowCredentials                  []any
		}
		Stand string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
		f.t.Fatalf("Start: %d %v", rec.Code, err)
	}
	if o.PublicKey.UserVerification != "required" || len(o.PublicKey.AllowCredentials) != 0 || o.PublicKey.RpID != pkRP ||
		rec.Header().Get("Cache-Control") != "no-store" {
		f.t.Errorf("Frage: %s %v", rec.Body.String(), rec.Header())
	}
	return pkAsk{o.PublicKey.Challenge, o.Stand, setCookieValue(rec, passkeyCookie)}
}

func (f *pkEnv) send(a pkAsk, answer string, extra url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	v := url.Values{"stand": {a.state}, "antwort": {answer}}
	for k, x := range extra {
		v[k] = x
	}
	if a.cookie != nil {
		cookies = append(cookies, a.cookie)
	}
	return f.serve(f.h.LoginPasskeyPost, http.MethodPost, pkHost+"/login/passkey", v, cookies...)
}

func (f *pkEnv) use(k *softKey) *httptest.ResponseRecorder {
	a := f.start()
	return f.send(a, k.sign(a.challenge), nil)
}

func (f *pkEnv) refused(what string, rec *httptest.ResponseRecorder) {
	f.t.Helper()
	if setCookieValue(rec, "pdh_token") != nil || setCookieValue(rec, "pdh_user_id") != nil {
		f.t.Errorf("%s: Sitzung trotzdem ausgestellt", what)
	}
}

func TestPasskeySetupAndLogin(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pk", "admin", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	tok := f.session(login, secret)

	// ohne richtigen Code oder ohne Kennwort keine Frage
	for name, v := range map[string]url.Values{
		"code":     {"password": {"richtig"}, "code": {"000000"}},
		"kennwort": {"code": {f.code(secret)}},
	} {
		rec := f.asUser(f.h.PasskeySetup, pkHost+"/zwei-faktor/passkey/einrichten", v, tok)
		if !strings.HasSuffix(rec.Header().Get("Location"), "err="+name) {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Header().Get("Location"))
		}
	}
	// die Anmeldeseite bleibt, wie sie war, solange es keinen Passkey gibt
	page := func(host string) string {
		return f.serve(f.h.LoginPage, http.MethodGet, host+"/login", nil).Body.String()
	}
	if f.id(`SELECT count(*)::text FROM user_passkeys`) == "0" && strings.Contains(strings.ToLower(page(pkHost)), "passkey") {
		t.Error("Anmeldeseite zeigt Passkeys, obwohl es keine gibt")
	}

	ask, state, _ := f.setup(tok, secret)
	k := &softKey{}
	ans := k.create(t, ask)
	if string(k.user) != string(func() []byte { u := uuid.MustParse(uid); return u[:] }()) || strings.Contains(ask, "allowCredentials") {
		t.Errorf("Frage: %s", ask)
	}
	other := f.session(login, secret) // andere Anmeldung derselben Person
	if to := f.confirm(other, state, ans); !strings.HasSuffix(to, "err=pk-alt") {
		t.Errorf("Frage einer anderen Sitzung: %s", to)
	}
	if to := f.confirm(tok, state, ans); !strings.HasSuffix(to, "msg=pk-an") {
		t.Fatalf("bestätigen: %s", to)
	}
	f.noted(uid, "Mein Telefon")
	if to := f.confirm(tok, state, ans); !strings.HasSuffix(to, "err=pk-alt") || f.count(uid) != "1" {
		t.Errorf("dieselbe Frage noch einmal: %s", to)
	}
	if b := page(pkHost); !strings.Contains(b, `id="pk-login"`) || !strings.Contains(b, "username webauthn") {
		t.Error("Anmeldeseite ohne Knopf")
	}
	if b := page("http://10.10.0.15:8090"); strings.Contains(b, `id="pk-login"`) || !strings.Contains(b, "öffentliche Adresse") || strings.Contains(b, pkRP) {
		t.Error("andere Adresse: Knopf sichtbar, Hinweis fehlt oder nennt die Adresse")
	}

	// Anmelden: dieselben Merkmale wie nach dem Code
	a := f.start()
	rec := f.send(a, k.sign(a.challenge), url.Values{"next": {"/time"}})
	pk := setCookieValue(rec, "pdh_token")
	if pk == nil {
		t.Fatalf("Anmelden: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Location") != "/time" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Antwort: %v", rec.Header())
	}
	f.setSwitch("on")
	if in, all, _ := f.rights(pk, "system.manage_users"); !in || !all {
		t.Errorf("Rechte: %v %v", in, all)
	}
	f.setSwitch("off")
	x, y := f.h.parseSessionToken(tok.Value), f.h.parseSessionToken(pk.Value)
	if x.mfa != y.mfa || x.amr != y.amr || x.exp-x.iat != y.exp-y.iat || !y.mfa {
		t.Errorf("Merkmale: %+v %+v", x, y)
	}
	if f.id(`SELECT (last_used_at IS NOT NULL)::text FROM user_passkeys WHERE user_id::text = $1`, uid) != "true" {
		t.Error("zuletzt benutzt fehlt")
	}
	// Anmeldung fällig: installierte Website mit bekanntem Passkey zur Anmeldeseite, alle anderen wie bisher
	known := setCookieValue(rec, passkeyKnown)
	app := &http.Cookie{Name: pwaCookie, Value: "1"}
	if known == nil {
		t.Fatal("Gerät nicht gemerkt")
	}
	open := func(host, dest string, cookies ...*http.Cookie) string {
		r := httptest.NewRequest(http.MethodGet, host+"/tickets?x=1", nil)
		r.Header.Set("Sec-Fetch-Dest", dest)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		f.h.authMiddleware(http.NotFoundHandler()).ServeHTTP(w, r)
		return w.Header().Get("Location")
	}
	if to := open(pkHost, "document", app, known); to != "/login?next=%2Ftickets%3Fx%3D1" {
		t.Errorf("fällige Anmeldung: %q", to)
	}
	for name, to := range map[string]string{"Browser": open(pkHost, "document", known), "ohne Passkey": open(pkHost, "document", app),
		"Hintergrund": open(pkHost, "empty", app, known), "andere Adresse": open("http://10.10.0.15:8090", "document", app, known)} {
		if to != "/global/" {
			t.Errorf("%s: %q", name, to)
		}
	}
	// installierte Website: gleitende Frist wie sonst
	a = f.start()
	rec = f.send(a, k.sign(a.challenge), nil, &http.Cookie{Name: pwaCookie, Value: "1"})
	if s := f.h.parseSessionToken(setCookieValue(rec, "pdh_token").Value); !s.pwa || !s.mfa {
		t.Errorf("installierte Website: %+v", s)
	}
	// die Liste
	list := f.asUser(f.h.TwoFactorPage, pkHost+"/zwei-faktor", nil, tok).Body.String()
	if !strings.Contains(list, "Mein Telefon") {
		t.Error("Passkey fehlt in der Liste")
	}
	if b := f.asUser(f.h.TwoFactorPage, "http://10.10.0.15:8090/zwei-faktor", nil, tok).Body.String(); !strings.Contains(b, pkHost) || strings.Contains(b, "/zwei-faktor/passkey/einrichten") {
		t.Error("andere Adresse: Hinweis mit Adresse fehlt")
	}
}

func TestPasskeyRefused(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pk2", "user", "richtig", false)
	oid, ologin := authAccount(f.atEnv, "zz-pk3", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	osecret, _ := f.enrol(oid)
	f.warm()
	k := f.passkey(f.session(login, secret), secret)
	ok := f.passkey(f.session(ologin, osecret), osecret)
	clear := func() { // Bremse des Absenders zwischen den Fällen lösen
		f.now = f.now.Add(2 * time.Hour)
	}

	a := f.start()
	rec := f.send(a, k.sign(a.challenge), nil)
	if setCookieValue(rec, "pdh_token") == nil {
		t.Fatalf("Grundfall: %d %s", rec.Code, rec.Body.String())
	}
	f.refused("wiederverwendete Herausforderung", f.send(a, k.sign(a.challenge), nil))

	bad := *k
	bad.origin = "https://boese.example"
	f.refused("falsche Herkunft", f.use(&bad))
	bad = *k
	bad.rp = "boese.example"
	f.refused("falscher Name", f.use(&bad))
	bad = *k
	bad.noUV = true
	f.refused("Person nicht geprüft", f.use(&bad))
	clear()
	bad = *k
	bad.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f.refused("falscher Schlüssel", f.use(&bad))
	bad = *k
	bad.user = ok.user
	f.refused("fremder Passkey", f.use(&bad))
	a = f.start()
	f.refused("andere Herausforderung", f.send(a, k.sign(pkB64.EncodeToString(make([]byte, 32))), nil))
	clear()
	a = f.start()
	a.cookie = f.start().cookie
	f.refused("anderer Browser", f.send(a, k.sign(a.challenge), nil))
	a = f.start()
	f.refused("unlesbar", f.send(a, `{"id":`, nil))
	if rec := f.serve(f.h.LoginPasskeyStart, http.MethodPost, "https://boese.example/login/passkey/start", nil); rec.Code != http.StatusNotFound {
		t.Errorf("fremder Host: %d", rec.Code)
	}

	// jeder Fehlschlag liest sich gleich, auch bei unbekanntem Passkey
	clear()
	bad = *k
	bad.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	one := f.use(&bad).Body.String()
	bad.id = []byte("gibt-es-nicht-123456")
	bad.user = make([]byte, 16)
	if two := f.use(&bad).Body.String(); one != two || !strings.Contains(one, "nicht angenommen") {
		t.Error("Antworten unterscheiden sich")
	}

	// Bremse je Absender
	clear()
	var last string
	for i := 0; i < 40 && !strings.Contains(last, "Zu viele"); i++ {
		last = f.use(&bad).Body.String()
	}
	if !strings.Contains(last, "Zu viele") {
		t.Error("keine Bremse")
	}
	f.refused("gebremst", f.use(k))
	clear()

	// Konto: inaktiv, abgelaufene Zeitarbeitskraft, nur Karte, Systembenutzer
	for name, q := range map[string][2]string{
		"gesperrt":       {`UPDATE users SET active = false WHERE id = $1::uuid`, `UPDATE users SET active = true WHERE id = $1::uuid`},
		"abgelaufen":     {`UPDATE users SET is_external = true, valid_until = CURRENT_DATE - 1 WHERE id = $1::uuid`, `UPDATE users SET is_external = false, valid_until = NULL WHERE id = $1::uuid`},
		"Systembenutzer": {`UPDATE users SET is_system_user = true WHERE id = $1::uuid`, `UPDATE users SET is_system_user = false WHERE id = $1::uuid`},
	} {
		f.exec(q[0], uid)
		f.refused(name, f.use(k))
		f.exec(q[1], uid)
	}
	// Nur SSO: gilt wie das Kennwort nur für Ausnahmen
	f.setting(ssoSettingOnly, "1")
	f.refused("Nur SSO", f.use(k))
	f.exec(`UPDATE users SET sso_password_exempt = true WHERE id = $1::uuid`, uid)
	if setCookieValue(f.use(k), "pdh_token") == nil {
		t.Error("Nur SSO: Ausnahme abgewiesen")
	}
	f.setting(ssoSettingOnly, "0")
	if setCookieValue(f.use(k), "pdh_token") == nil {
		t.Error("am Ende geht der Passkey nicht mehr")
	}
}

func TestPasskeySecondStep(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pk4", "user", "richtig", false)
	oid, ologin := authAccount(f.atEnv, "zz-pk5", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	osecret, _ := f.enrol(oid)
	f.warm()
	k := f.passkey(f.session(login, secret), secret)
	other := f.passkey(f.session(ologin, osecret), osecret)

	pending := setCookieValue(f.login(login), twoFACookie)
	if b := f.serve(f.h.LoginTwoFactorPage, http.MethodGet, pkHost+"/login/2fa", nil, pending).Body.String(); !strings.Contains(b, `name="schritt" value="2"`) {
		t.Error("zweiter Schritt ohne Knopf")
	}
	step := url.Values{"schritt": {"2"}}
	a := f.start()
	f.refused("Passkey einer anderen Person", f.send(a, other.sign(a.challenge), step, pending))
	a = f.start()
	f.refused("ohne ersten Schritt", f.send(a, k.sign(a.challenge), step))
	a = f.start()
	if setCookieValue(f.send(a, k.sign(a.challenge), step, pending), "pdh_token") == nil {
		t.Error("eigener Passkey abgewiesen")
	}
	// Pflichtwechsel des Kennworts wie nach dem Code: erst das neue Kennwort, dann die Sitzung
	f.exec(`UPDATE users SET must_change_password = true WHERE id = $1::uuid`, uid)
	rec := f.use(k)
	f.refused("Pflichtwechsel", rec)
	if !strings.HasPrefix(rec.Header().Get("Location"), "/login/change") {
		t.Errorf("Pflichtwechsel: %q", rec.Header().Get("Location"))
	}
}

func TestPasskeyCounter(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pk6", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	f.warm()
	k := f.passkey(f.session(login, secret), secret)
	for i := 0; i < 2; i++ { // Apple: immer 0
		if setCookieValue(f.use(k), "pdh_token") == nil {
			t.Fatal("Zähler 0 abgewiesen")
		}
	}
	k.count = 5
	if setCookieValue(f.use(k), "pdh_token") == nil {
		t.Fatal("steigender Zähler abgewiesen")
	}
	k.count = 4
	f.refused("Zähler rückwärts", f.use(k))
	f.noted(uid, "Kopie")
	k.count = 6
	if setCookieValue(f.use(k), "pdh_token") == nil {
		t.Error("das echte Gerät ist danach ausgesperrt")
	}
}

func TestPasskeyRemoveAndReset(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pk7", "user", "richtig", false)
	oid, ologin := authAccount(f.atEnv, "zz-pk8", "user", "richtig", false)
	secret, backup := f.enrol(uid)
	osecret, _ := f.enrol(oid)
	f.warm()
	tok := f.session(login, secret)
	k := f.passkey(tok, secret)
	k2 := f.passkey(tok, secret)
	id := f.id(`SELECT id::text FROM user_passkeys WHERE credential_id = $1`, k.id)
	remove := func(tok *http.Cookie, vals url.Values) (string, *http.Cookie) {
		rt := chi.NewRouter()
		rt.Post("/zwei-faktor/passkey/{id}/entfernen", f.h.PasskeyRemove)
		rec := f.asUser(rt.ServeHTTP, pkHost+"/zwei-faktor/passkey/"+id+"/entfernen", vals, tok)
		return rec.Header().Get("Location"), setCookieValue(rec, "pdh_token")
	}
	if to, _ := remove(tok, nil); !strings.HasSuffix(to, "err=nachweis") || f.count(uid) != "2" {
		t.Errorf("ohne Nachweis: %s", to)
	}
	if remove(f.session(ologin, osecret), url.Values{"proof": {"richtig"}}); f.count(uid) != "2" {
		t.Error("andere Person entfernt den Passkey")
	}
	phone := setCookieValue(f.use(k), "pdh_token")
	time.Sleep(1100 * time.Millisecond) // die Grenze der Anmeldungen rechnet in Sekunden
	to, mine := remove(tok, url.Values{"proof": {"richtig"}})
	if !strings.HasSuffix(to, "msg=pk-weg") || f.count(uid) != "1" || mine == nil {
		t.Fatalf("entfernen: %s", to)
	}
	f.noted(uid, "entfernt")
	if in, _, _ := f.rights(phone, "tickets.view"); in {
		t.Error("das verlorene Gerät ist noch angemeldet")
	}
	if in, _, _ := f.rights(mine, "tickets.view"); !in {
		t.Error("die eigene Anmeldung ist beendet")
	}
	f.refused("entfernter Passkey", f.use(k))

	// ein benutzter Ersatzcode nimmt die Passkeys mit, neue Ersatzcodes nicht
	if rec := f.asUser(f.h.TwoFactorCodes, "/zwei-faktor/codes", url.Values{"password": {"richtig"}, "code": {f.code(secret)}}, mine); rec.Code != 200 || f.count(uid) != "1" {
		t.Errorf("neue Ersatzcodes: %d, Passkeys %s", rec.Code, f.count(uid))
	} else {
		_, l, _ := strings.Cut(rec.Body.String(), "<li><code>")
		backup[0], _, _ = strings.Cut(l, "</code>")
	}
	f.now = f.now.Add(time.Minute)
	pending := setCookieValue(f.login(login), twoFACookie)
	if setCookieValue(f.serve(f.h.LoginTwoFactorPost, http.MethodPost, "/login/2fa", url.Values{"code": {backup[0]}}, pending), "pdh_token") == nil {
		t.Fatal("Ersatzcode abgewiesen")
	}
	if f.count(uid) != "0" {
		t.Error("Ersatzcode: Passkeys bleiben")
	}
	f.noted(uid, "Ersatzcode")
	f.refused("nach dem Ersatzcode", f.use(k2))

	// Zurücksetzen (Administrator und Serverbefehl nehmen denselben Weg)
	f.now = f.now.Add(time.Minute)
	k3 := f.passkey(f.session(login, secret), secret)
	f.must(ResetTwoFactor(f.ctx, f.pool, uid))
	if f.count(uid) != "0" {
		t.Error("Zurücksetzen: Passkeys bleiben")
	}
	f.refused("nach dem Zurücksetzen", f.use(k3))
}

func TestPasskeyNeedsCodeAndLimit(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pk9", "user", "richtig", false)
	f.warm()
	tok := f.session(login, nil)
	if rec := f.asUser(f.h.PasskeySetup, pkHost+"/zwei-faktor/passkey/einrichten", url.Values{"password": {"richtig"}, "code": {"123456"}}, tok); !strings.HasSuffix(rec.Header().Get("Location"), "err=pk-erst") {
		t.Errorf("ohne Code eingerichtet: %q", rec.Header().Get("Location"))
	}
	secret, _ := f.enrol(uid)
	tok = f.session(login, secret)
	f.exec(`INSERT INTO user_passkeys (user_id, rp_id, credential_id, public_key, name)
		SELECT $1::text::uuid, 'pdh.example', convert_to($1::text || n::text, 'UTF8'), '\x00', 'n' FROM generate_series(1, 10) n`, uid)
	ask, state, _ := f.setup(tok, secret)
	k := &softKey{}
	if to := f.confirm(tok, state, k.create(t, ask)); !strings.HasSuffix(to, "err=pk-voll") || f.count(uid) != "10" {
		t.Errorf("elfter Passkey: %s", to)
	}
	// falsche Herkunft und ungeprüfte Person beim Einrichten
	f.exec(`DELETE FROM user_passkeys WHERE user_id = $1::uuid`, uid)
	for _, bad := range []*softKey{{origin: "https://boese.example"}, {rp: "boese.example"}, {noUV: true}} {
		ask, state, _ = f.setup(tok, secret)
		if to := f.confirm(tok, state, bad.create(t, ask)); !strings.HasSuffix(to, "err=pk-fehler") || f.count(uid) != "0" {
			t.Errorf("%+v angenommen: %s", bad.origin+bad.rp, to)
		}
	}
}

func TestPasskeyMirror(t *testing.T) {
	f := newPKEnv(t)
	uid, login := authAccount(f.atEnv, "zz-pka", "admin", "richtig", false)
	oid, ologin := authAccount(f.atEnv, "zz-pkb", "user", "richtig", false)
	secret, _ := f.enrol(uid)
	osecret, _ := f.enrol(oid)
	f.warm()
	tok := f.session(login, secret)
	k := f.passkey(tok, secret)
	ok := f.passkey(f.session(ologin, osecret), osecret)
	f.h.SetMirror(MirrorInfo{On: true})
	defer f.h.SetMirror(MirrorInfo{})

	a := f.start()
	if setCookieValue(f.send(a, k.sign(a.challenge), nil), "pdh_token") == nil {
		t.Error("Administrator am Spiegel abgewiesen")
	}
	f.refused("am Spiegel zweimal", f.send(a, k.sign(a.challenge), nil))
	if f.id(`SELECT (last_used_at IS NULL)::text FROM user_passkeys WHERE user_id::text = $1`, uid) != "true" {
		t.Error("am Spiegel geschrieben")
	}
	rec := f.use(ok)
	f.refused("kein Administrator am Spiegel", rec)
	if rec := f.asUser(f.h.PasskeySetup, pkHost+"/zwei-faktor/passkey/einrichten", url.Values{"password": {"richtig"}, "code": {f.code(secret)}}, tok); !strings.HasSuffix(rec.Header().Get("Location"), "err=sitzung") {
		t.Errorf("einrichten am Spiegel: %q", rec.Header().Get("Location"))
	}
}

// Der Host-Kopf wählt nur unter den eingetragenen Adressen aus.
func TestPasskeyHostOnlySelects(t *testing.T) {
	f := newPKEnv(t)
	for host, want := range map[string]bool{"pdh.example": true, "PDH.example": true, "boese.example": false, "10.10.0.15:8090": false} {
		r := httptest.NewRequest("GET", "/login", nil)
		r.Host = host
		if _, ok := f.h.passkeyRPFor(r); ok != want {
			t.Errorf("Host %s: %v", host, ok)
		}
	}
}

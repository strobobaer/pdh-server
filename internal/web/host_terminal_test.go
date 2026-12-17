package web

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"

	"pdh/internal/core/users"
)

const htSecret = "ht-geheim"

// htToken: Sitzungs-Token wie nach einer Anmeldung mit Kennwort vor age.
func htToken(t *testing.T, uid string, age time.Duration, extra map[string]any) string {
	t.Helper()
	now := time.Now()
	c := jwt.MapClaims{"sub": uid, "role": "admin", "iat": now.Add(-age).Unix(), "exp": now.Add(time.Hour).Unix(), "jti": uid + age.String(), "amr": "pwd"}
	for k, v := range extra {
		c[k] = v
	}
	return reauthToken(t, htSecret, c)
}

func htHandler(allowed bool) *Handler {
	return &Handler{jwtSecret: htSecret, hasPermHook: func(_ *http.Request, p string) bool { return allowed && p == permHostTerminal }}
}

// htReq: Anfrage aus dem Firmennetz mit Benutzer im Kontext und Sitzungs-Cookie.
func htReq(method, target string, u *users.User, tok string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = "10.1.2.3:5000"
	if tok != "" {
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	}
	return r.WithContext(context.WithValue(r.Context(), "user", u))
}

func htResetState() {
	hostTermState.mu.Lock()
	hostTermState.confirmed = map[string]time.Time{}
	hostTermState.tickets = map[string]hostTermTicket{}
	hostTermState.mu.Unlock()
}

// Wer, wo und wie: nur eine eigene, volle Anmeldung mit dem Recht überall, nicht am Spiegel, nicht in der
// Wartung, nur im Firmennetz oder über https.
func TestHostTermDenied(t *testing.T) {
	u := &users.User{ID: "u-1", Role: "admin", Active: true}
	ok := htToken(t, "u-1", time.Minute, nil)
	if code, why := htHandler(true).hostTermDenied(htReq("GET", "/services/terminal", u, ok)); why != "" {
		t.Fatalf("Administrator im Firmennetz: %d %s", code, why)
	}
	cases := map[string]struct {
		h   *Handler
		req *http.Request
	}{
		"ohne Recht":     {htHandler(false), htReq("GET", "/", u, ok)},
		"ohne Sitzung":   {htHandler(true), htReq("GET", "/", u, "")},
		"Systembenutzer": {htHandler(true), htReq("GET", "/", &users.User{ID: "u-1", IsSystemUser: true}, ok)},
		"Gerätesitzung":  {htHandler(true), htReq("GET", "/", u, htToken(t, "u-1", time.Minute, map[string]any{"device": "d-1"}))},
		"Terminal-PDH":   {htHandler(true), htReq("GET", "/", u, htToken(t, "u-1", time.Minute, map[string]any{"tsess": "s-1"}))},
		"Override":       {htHandler(true), htReq("GET", "/", u, htToken(t, "u-1", time.Minute, map[string]any{"override": true}))},
		"Leitstand":      {htHandler(true), htReq("GET", "/", u, htToken(t, "u-1", time.Minute, map[string]any{"board_visit": true}))},
		"fremdes Konto":  {htHandler(true), htReq("GET", "/", u, htToken(t, "u-2", time.Minute, nil))},
		"fremd signiert": {htHandler(true), htReq("GET", "/", u, reauthToken(t, "anders", jwt.MapClaims{"sub": "u-1", "exp": time.Now().Add(time.Hour).Unix()}))},
		"aus dem Netz":   {htHandler(true), func() *http.Request { r := htReq("GET", "/", u, ok); r.RemoteAddr = "203.0.113.9:1"; return r }()},
		"Spiegel":        {func() *Handler { h := htHandler(true); h.SetMirror(MirrorInfo{On: true}); return h }(), htReq("GET", "/", u, ok)},
		"Wartungssperre": {func() *Handler { h := htHandler(true); h.mlock.locked = true; return h }(), htReq("GET", "/", u, ok)},
		"über Systemnutz": {htHandler(true), func() *http.Request {
			r := htReq("GET", "/", u, ok)
			r.AddCookie(&http.Cookie{Name: "pdh_return_token", Value: "x"})
			return r
		}()},
	}
	for name, c := range cases {
		if _, why := c.h.hostTermDenied(c.req); why == "" {
			t.Errorf("%s: muss abgelehnt werden", name)
		}
	}
	// von außen über https geht
	r := htReq("GET", "/", u, ok)
	r.RemoteAddr, r.TLS = "203.0.113.9:1", &tls.ConnectionState{}
	if _, why := htHandler(true).hostTermDenied(r); why != "" {
		t.Errorf("über https: %s", why)
	}
}

func htOpen(h *Handler, u *users.User, tok, password string) *httptest.ResponseRecorder {
	r := htReq("POST", "/services/terminal/open", u, tok)
	if password != "" {
		r = htReq("POST", "/services/terminal/open", u, tok)
		r.Body = http.NoBody
		r.Form = url.Values{"reauth_password": {password}}
	}
	r.Header.Set("X-PDH-Hostterm", "1")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Origin", "http://example.com") // Host der Testanfrage
	w := httptest.NewRecorder()
	h.HostTerminalOpen(w, r)
	return w
}

// htFakePassword: Kennwortprüfung ohne Datenbank – „richtig“ ist richtig.
func htFakePassword(t *testing.T) *int {
	t.Helper()
	calls := 0
	old := hostTermPasswordOK
	hostTermPasswordOK = func(_ *Handler, _ *http.Request, u *users.User, pw string) authOutcome {
		calls++
		if pw == "richtig" {
			return authOutcome{OK: true, User: u}
		}
		return authOutcome{Kind: authBad}
	}
	t.Cleanup(func() { hostTermPasswordOK = old })
	return &calls
}

// htTicket: Ticket aus der Antwort.
func htTicket(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var out map[string]string
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out["ticket"]) < 40 {
		t.Fatalf("kein Ticket: %d %s", w.Code, w.Body.String())
	}
	return out["ticket"]
}

// Kennwort-Bestätigung bei JEDEM Öffnen (W1): auch eine eben erfolgte Anmeldung genügt nicht; eine
// SSO-Neuanmeldung gilt genau einmal; Anfragen fremder Seiten nie.
func TestHostTermOpenConfirmAndTicket(t *testing.T) {
	htResetState()
	calls := htFakePassword(t)
	h := htHandler(true)
	u := &users.User{ID: "u-1", Role: "admin", Active: true}
	old := htToken(t, "u-1", 30*time.Minute, nil)
	fresh := htToken(t, "u-1", 5*time.Second, nil)
	for name, tok := range map[string]string{"alte Sitzung": old, "eben angemeldet": fresh} {
		w := htOpen(h, u, tok, "")
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "need_password") {
			t.Fatalf("%s ohne Kennwort: %d %s", name, w.Code, w.Body.String())
		}
	}
	if w := htOpen(h, u, fresh, "falsch"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "wrong_password") {
		t.Fatalf("falsches Kennwort: %d %s", w.Code, w.Body.String())
	}
	ticket := htTicket(t, htOpen(h, u, fresh, "richtig"))
	// Ticket genau einmal, nur für dieselbe Person mit derselben Sitzung
	fp := hostTermFP(fresh)
	if hostTermTakeTicket(ticket, "u-2", fp, time.Now()) {
		t.Fatal("Ticket für eine andere Person eingelöst")
	}
	ticket = htTicket(t, htOpen(h, u, fresh, "richtig"))
	if hostTermTakeTicket(ticket, "u-1", hostTermFP(old), time.Now()) {
		t.Fatal("Ticket mit einer anderen Sitzung eingelöst")
	}
	ticket = htTicket(t, htOpen(h, u, fresh, "richtig"))
	if !hostTermTakeTicket(ticket, "u-1", fp, time.Now()) || hostTermTakeTicket(ticket, "u-1", fp, time.Now()) {
		t.Fatal("Ticket muss genau einmal gelten")
	}
	ticket = htTicket(t, htOpen(h, u, fresh, "richtig"))
	if hostTermTakeTicket(ticket, "u-1", fp, time.Now().Add(2*hostTermTicketTTL)) {
		t.Fatal("abgelaufenes Ticket eingelöst")
	}
	// Das zweite Öffnen fragt wieder nach dem Kennwort (keine 10-Minuten-Abkürzung mehr).
	if w := htOpen(h, u, fresh, ""); !strings.Contains(w.Body.String(), "need_password") {
		t.Fatalf("nach einem Öffnen ohne Kennwort: %d %s", w.Code, w.Body.String())
	}
	// SSO-Neuanmeldung: gilt genau einmal und nur für diese Sitzung
	hostTermState.mu.Lock()
	hostTermState.confirmed[fp] = time.Now().Add(hostTermSSOFor)
	hostTermState.mu.Unlock()
	if w := htOpen(h, u, old, ""); w.Code == http.StatusOK {
		t.Fatal("SSO-Bestätigung galt für eine andere Sitzung")
	}
	_ = htTicket(t, htOpen(h, u, fresh, ""))
	if w := htOpen(h, u, fresh, ""); w.Code == http.StatusOK {
		t.Fatal("SSO-Bestätigung galt zweimal")
	}
	hostTermState.mu.Lock()
	hostTermState.confirmed[fp] = time.Now().Add(-time.Second)
	hostTermState.mu.Unlock()
	if w := htOpen(h, u, fresh, ""); w.Code == http.StatusOK {
		t.Fatal("abgelaufene SSO-Bestätigung galt")
	}
	// fremde Seite und fehlende Kopfzeile – das Kennwort wird dann gar nicht erst geprüft
	before := *calls
	r := htReq("POST", "/services/terminal/open", u, fresh)
	r.Form = url.Values{"reauth_password": {"richtig"}}
	r.Header.Set("X-PDH-Hostterm", "1")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	r.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	h.HostTerminalOpen(w, r)
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "ticket") {
		t.Fatalf("fremde Seite: %d %s", w.Code, w.Body.String())
	}
	r = htReq("POST", "/services/terminal/open", u, fresh)
	r.Form = url.Values{"reauth_password": {"richtig"}}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Origin", "http://example.com")
	w = httptest.NewRecorder()
	h.HostTerminalOpen(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("ohne eigene Kopfzeile: %d", w.Code)
	}
	if *calls != before {
		t.Fatal("Kennwort bei fremder Anfrage geprüft")
	}
	// ohne Recht kein Ticket, auch mit Kennwort
	if w := htOpen(htHandler(false), u, fresh, "richtig"); w.Code == http.StatusOK {
		t.Fatal("ohne Recht ein Ticket bekommen")
	}
}

// Strenger Origin-Vergleich (K10): nur genau dieser Host (oder der erste X-Forwarded-Host bzw. die öffentliche
// Adresse), kein Durchlass für Loopback, kein Rückfall auf Referer.
func TestHostTermOriginStrict(t *testing.T) {
	h := htHandler(true)
	mk := func(host, origin, site string, hdr map[string]string) *http.Request {
		r := httptest.NewRequest("POST", "/services/terminal/open", nil)
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return r
	}
	ok := map[string]*http.Request{
		"gleicher Host":    mk("pdh.example", "https://pdh.example", "same-origin", nil),
		"mit Port":         mk("pdh.example:8090", "http://pdh.example:8090", "", nil),
		"X-Forwarded-Host": mk("127.0.0.1:8090", "https://pdh.example", "same-origin", map[string]string{"X-Forwarded-Host": "pdh.example, evil.example"}),
		"Groß/klein":       mk("PDH.example", "https://pdh.EXAMPLE", "", nil),
	}
	for name, r := range ok {
		if !h.hostTermOriginStrict(r) {
			t.Errorf("%s: muss gelten", name)
		}
	}
	bad := map[string]*http.Request{
		"ohne Origin":            mk("pdh.example", "", "same-origin", map[string]string{"Referer": "https://pdh.example/services/terminal"}),
		"fremde Seite":           mk("pdh.example", "https://evil.example", "", nil),
		"Loopback fremd":         mk("127.0.0.1:8090", "http://evil.example", "", nil),
		"Loopback mit Loopback":  mk("127.0.0.1:8090", "http://localhost:8090", "", nil),
		"null":                   mk("pdh.example", "null", "", nil),
		"mit Pfad":               mk("pdh.example", "https://pdh.example/x", "", nil),
		"mit Benutzer":           mk("pdh.example", "https://a@pdh.example", "", nil),
		"anderes Schema":         mk("pdh.example", "ftp://pdh.example", "", nil),
		"Sec-Fetch-Site fremd":   mk("pdh.example", "https://pdh.example", "same-site", nil),
		"zweiter Forwarded-Host": mk("127.0.0.1:8090", "https://evil.example", "", map[string]string{"X-Forwarded-Host": "pdh.example, evil.example"}),
	}
	for name, r := range bad {
		if h.hostTermOriginStrict(r) {
			t.Errorf("%s: muss abgelehnt werden", name)
		}
	}
	// öffentliche Adresse (PDH_PUBLIC_URL): Host und Schema müssen passen
	h.mailCfg.PublicURL = "https://pdh.example"
	if !h.hostTermOriginStrict(mk("127.0.0.1:8090", "https://pdh.example", "", nil)) {
		t.Error("öffentliche Adresse: muss gelten")
	}
	if h.hostTermOriginStrict(mk("127.0.0.1:8090", "http://pdh.example", "", nil)) {
		t.Error("öffentliche Adresse mit anderem Schema: muss abgelehnt werden")
	}
}

// Seite und Datenstrom prüfen das Recht selbst (K2): das Gate lässt GET durch.
func TestHostTermGetRoutesWithoutRight(t *testing.T) {
	htResetState()
	h := htHandler(false)
	u := &users.User{ID: "u-1", Role: "admin", Active: true}
	tok := htToken(t, "u-1", time.Minute, nil)
	r := htReq("GET", "/services/terminal", u, tok)
	w := httptest.NewRecorder()
	h.HostTerminalPage(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("Seite ohne Recht: %d", w.Code)
	}
	r = htReq("GET", "/services/terminal/ws?ticket=x", u, tok)
	r.Host = "pdh.example"
	r.Header.Set("Origin", "https://pdh.example")
	w = httptest.NewRecorder()
	h.HostTerminalWS(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("Datenstrom ohne Recht: %d", w.Code)
	}
	r = htReq("GET", "/services/terminal/cmd?svc=n8n&step=0", u, tok)
	w = httptest.NewRecorder()
	h.HostTerminalCmd(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("Befehl ohne Recht: %d", w.Code)
	}
	r = htReq("GET", "/services/terminal/sso?p=x", u, tok)
	w = httptest.NewRecorder()
	h.HostTerminalSSO(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("SSO ohne Recht: %d", w.Code)
	}
	// Das Gate kennt für die GET-Wege keine Regel mehr (sie wäre wirkungslos) – nur noch für POST /open.
	for _, g := range gateRules {
		if g.perm == permHostTerminal && strings.Contains(g.methods, "GET") {
			t.Errorf("tote GET-Regel für das Terminal im Gate: %s", g.re)
		}
	}
}

// SSO-Neuanmeldung (W1): auth_time Pflicht, höchstens hostTermSSOMaxAge alt, nicht in der Zukunft.
func TestHostTermSSOFresh(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		at   int64
		want bool
	}{
		"jetzt": {now.Unix(), true}, "vor 4 min": {now.Add(-4 * time.Minute).Unix(), true},
		"fehlt": {0, false}, "zu alt": {now.Add(-hostTermSSOMaxAge - time.Minute).Unix(), false},
		"Zukunft": {now.Add(time.Hour).Unix(), false},
	} {
		if got := hostTermSSOFresh(c.at, now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if ssoBackURL(ssoModeHostTerm, "fehler") != "/services/terminal?sso=fehler" {
		t.Error("Rücksprung der Neuanmeldung")
	}
}

// Am Spiegel endet die laufende Sitzung mit eigenem Grund (K1).
func TestHostTermStillAllowedMirror(t *testing.T) {
	h := htHandler(true)
	h.SetMirror(MirrorInfo{On: true})
	u := &users.User{ID: "u-1", Role: "admin", Active: true}
	tok := htToken(t, "u-1", time.Minute, nil)
	reason := h.hostTermStillAllowed(htReq("GET", "/services/terminal/ws", u, tok), tok)
	if reason != "mirror" {
		t.Fatalf("Grund am Spiegel: %q", reason)
	}
	if txt := hostTermReasonText("de", reason); !strings.Contains(txt, "Spiegel") {
		t.Fatalf("Text: %q", txt)
	}
}

// Der WebSocket verlangt Origin dieser Seite und ein Ticket.
func TestHostTermWSOriginAndTicket(t *testing.T) {
	htResetState()
	h := htHandler(true)
	u := &users.User{ID: "u-1", Role: "admin", Active: true}
	tok := htToken(t, "u-1", time.Minute, nil)
	for name, origin := range map[string]string{"ohne Origin": "", "fremde Seite": "https://evil.example"} {
		r := htReq("GET", "/services/terminal/ws?ticket=x", u, tok)
		r.Host = "pdh.example"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.HostTerminalWS(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	r := htReq("GET", "/services/terminal/ws?ticket=unbekannt", u, tok)
	r.Host = "pdh.example"
	r.Header.Set("Origin", "https://pdh.example")
	w := httptest.NewRecorder()
	h.HostTerminalWS(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("ohne gültiges Ticket: %d", w.Code)
	}
}

// fakeTermAgent: Update-Agent mit Terminal-Wegen; der Datenstrom gibt Eingaben zurück.
type fakeTermAgent struct {
	srv                 *httptest.Server
	mu                  sync.Mutex
	openCode            int
	openBody            string
	person              string
	resizes, closes     []string
	text                []string
	streamOrigin, token string
}

func newFakeTermAgent(t *testing.T) *fakeTermAgent {
	a := &fakeTermAgent{openCode: http.StatusCreated, openBody: `{"id":"0123456789abcdef0123456789abcdef","user":"michael"}`}
	up := websocket.Upgrader{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/terminal/open", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Person, Name string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		a.mu.Lock()
		a.person, a.token = in.Person+"|"+in.Name, r.Header.Get("Authorization")
		code, body := a.openCode, a.openBody
		a.mu.Unlock()
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})
	mux.HandleFunc("POST /v1/terminal/close", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ ID string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		a.mu.Lock()
		a.closes = append(a.closes, in.ID)
		a.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/terminal/stream", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.streamOrigin = r.Header.Get("Origin") + "|" + r.Header.Get("Authorization")
		a.mu.Unlock()
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for {
			mt, p, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.TextMessage {
				a.mu.Lock()
				a.resizes = append(a.resizes, string(p))
				a.mu.Unlock()
				continue
			}
			if string(p) == "exit" {
				_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4000, "exit"), time.Now().Add(time.Second))
				return
			}
			_ = ws.WriteMessage(websocket.BinaryMessage, append([]byte("echo:"), p...))
		}
	})
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

func (a *fakeTermAgent) snapshot() (string, []string, []string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.person, append([]string(nil), a.resizes...), append([]string(nil), a.closes...), a.streamOrigin
}

// htServe: das PDH mit Benutzer im Kontext; liefert Ticket und Adresse des WebSockets.
func htServe(t *testing.T, h *Handler, u *users.User, tok string) (*httptest.Server, string) {
	t.Helper()
	mux := http.NewServeMux()
	wrap := func(f http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f(w, r.WithContext(context.WithValue(r.Context(), "user", u)))
		}
	}
	mux.HandleFunc("POST /services/terminal/open", wrap(h.HostTerminalOpen))
	mux.HandleFunc("GET /services/terminal/ws", wrap(h.HostTerminalWS))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	htFakePassword(t)
	req, _ := http.NewRequest("POST", srv.URL+"/services/terminal/open", strings.NewReader("reauth_password=richtig"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
	req.Header.Set("X-PDH-Hostterm", "1")
	req.Header.Set("Origin", srv.URL)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]string
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&out) != nil {
		t.Fatalf("Ticket: HTTP %d", res.StatusCode)
	}
	return srv, out["ticket"]
}

func htDial(t *testing.T, srv *httptest.Server, ticket, tok string) *websocket.Conn {
	t.Helper()
	hdr := http.Header{"Origin": {srv.URL}, "Cookie": {"pdh_token=" + tok}}
	ws, res, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/services/terminal/ws?ticket="+ticket+"&cols=120&rows=40", hdr)
	if err != nil {
		code := 0
		if res != nil {
			code = res.StatusCode
		}
		t.Fatalf("Verbinden: %v (HTTP %d)", err, code)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

func htCloseText(t *testing.T, ws *websocket.Conn) string {
	t.Helper()
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, _, err := ws.ReadMessage()
		if err == nil {
			continue
		}
		if ce, ok := err.(*websocket.CloseError); ok {
			return ce.Text
		}
		t.Fatalf("kein Close-Frame: %v", err)
	}
}

// Brücke: Eingabe und Ausgabe unverändert, Steuerung nur als geprüfte Größenänderung; Rückzug der Sitzung beendet.
func TestHostTermBridgeAndRevoke(t *testing.T) {
	htResetState()
	agent := newFakeTermAgent(t)
	h := htHandler(true)
	h.updateAgentURL, h.updateAgentToken = agent.srv.URL, "agent-geheim"
	u := &users.User{ID: "u-1", Role: "admin", Active: true, FirstName: "Ada"}
	tok := htToken(t, "u-1", time.Minute, nil)
	oldEvery, oldPing := hostTermCheckEvery, hostTermPingEvery
	hostTermCheckEvery, hostTermPingEvery = 20*time.Millisecond, 30*time.Millisecond
	t.Cleanup(func() { hostTermPingEvery = oldPing })
	var revoked sync.Mutex
	gone := false
	hostTermCheckHook = func(*http.Request, string) string {
		revoked.Lock()
		defer revoked.Unlock()
		if gone {
			return "revoked"
		}
		return ""
	}
	t.Cleanup(func() { hostTermCheckEvery, hostTermCheckHook = oldEvery, nil })

	srv, ticket := htServe(t, h, u, tok)
	ws := htDial(t, srv, ticket, tok)
	pinged := make(chan struct{}, 1)
	ws.SetPingHandler(func(string) error {
		select {
		case pinged <- struct{}{}:
		default:
		}
		return nil
	})
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("ls -l\r"))
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, p, err := ws.ReadMessage()
	if err != nil || string(p) != "echo:ls -l\r" {
		t.Fatalf("Ausgabe: %q %v", p, err)
	}
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":100,"rows":30,"x":"y"}`))
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"exec","cmd":"rm"}`))
	_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":100000,"rows":30}`))
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("x"))
	_, _, _ = ws.ReadMessage() // „echo:x“ – danach sind die Steuerungen sicher angekommen
	person, resizes, _, streamHdr := agent.snapshot()
	if person != "u-1|Ada" { // Kennung und Name fürs Journal des Agenten (W3)
		t.Fatalf("Person beim Agenten: %q", person)
	}
	if len(resizes) != 1 || resizes[0] != `{"cols":100,"rows":30,"type":"resize"}` {
		t.Fatalf("Steuerung beim Agenten: %q", resizes)
	}
	if streamHdr != "|Bearer agent-geheim" {
		t.Fatalf("Datenstrom: Origin/Anmeldung %q", streamHdr)
	}
	// Ping hält die Verbindung über Proxys offen (der Ping-Handler läuft beim Lesen)
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("p"))
	_, _, _ = ws.ReadMessage()
	time.Sleep(60 * time.Millisecond)
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("q"))
	_, _, _ = ws.ReadMessage()
	select {
	case <-pinged:
	default:
		t.Fatal("kein Ping an den Browser")
	}
	revoked.Lock()
	gone = true
	revoked.Unlock()
	if txt := htCloseText(t, ws); !strings.Contains(txt, "abgemeldet") {
		t.Fatalf("Grund beim Rückzug: %q", txt)
	}
	time.Sleep(50 * time.Millisecond)
	if _, _, closes, _ := agent.snapshot(); len(closes) == 0 {
		t.Fatal("Agent nicht zum Schließen aufgefordert")
	}
	// Ticket ist verbraucht
	hdr := http.Header{"Origin": {srv.URL}, "Cookie": {"pdh_token=" + tok}}
	if _, res, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/services/terminal/ws?ticket="+ticket, hdr); err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatal("Ticket zweimal eingelöst")
	}
}

// Ende der Shell und Fehler des Agenten kommen als Satz im Fenster an.
func TestHostTermAgentRefusals(t *testing.T) {
	u := &users.User{ID: "u-1", Role: "admin", Active: true}
	tok := htToken(t, "u-1", time.Minute, nil)
	for _, c := range []struct {
		code       int
		body, want string
	}{
		{http.StatusConflict, `{"error":"person"}`, "schon ein Terminal offen"},
		{http.StatusConflict, `{"error":"full"}`, "schon 4 Terminals"},
		{http.StatusNotFound, `404 page not found`, "kennt das Terminal noch nicht"},
		{http.StatusServiceUnavailable, `{"error":"unavailable","reason":"Das Terminal läuft nie als root."}`, "nie als root"},
	} {
		htResetState()
		agent := newFakeTermAgent(t)
		agent.openCode, agent.openBody = c.code, c.body
		h := htHandler(true)
		h.updateAgentURL, h.updateAgentToken = agent.srv.URL, "agent-geheim"
		srv, ticket := htServe(t, h, u, tok)
		if txt := htCloseText(t, htDial(t, srv, ticket, tok)); !strings.Contains(txt, c.want) {
			t.Errorf("HTTP %d: Grund %q, erwartet %q", c.code, txt, c.want)
		}
	}
	// Shell beendet: Grund des Agenten in Worten
	htResetState()
	agent := newFakeTermAgent(t)
	h := htHandler(true)
	h.updateAgentURL, h.updateAgentToken = agent.srv.URL, "agent-geheim"
	srv, ticket := htServe(t, h, u, tok)
	ws := htDial(t, srv, ticket, tok)
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("exit"))
	if txt := htCloseText(t, ws); !strings.Contains(txt, "Shell wurde beendet") {
		t.Errorf("Ende der Shell: %q", txt)
	}
}

// Die mitgelieferten Dateien von xterm.js sind genau die geprüften (sha256 wie aus dem npm-Paket).
func TestHostTermVendorPinned(t *testing.T) {
	for f, want := range map[string]string{
		"xterm.js":     "14903579ff54664cd72f8e8699e6961a6272c21863ec1c3b118cdc8af5d4a972",
		"xterm.css":    "854a7c0fb70e8b1a083c16797ab827299fb18744f5ad34f227b48337e33293c6",
		"addon-fit.js": "ba3ea256ce0620a0992a197d6c9baea64823fc93d8da07a9e366ca9943c18527",
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "vendor", "xterm", f))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: sha256 %s, erwartet %s", f, got, want)
		}
	}
}

// Die Seite lädt xterm.js nur aus /vendor/ und hat keine Texte nur im Skript.
func TestHostTermTemplateUsesVendor(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "host_terminal.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`vendorURL "xterm/xterm.js"`, `vendorURL "xterm/addon-fit.js"`, `vendorURL "xterm/xterm.css"`, `uiURL "pdh-hostterm.js"`} {
		if !strings.Contains(s, want) {
			t.Errorf("Vorlage ohne %s", want)
		}
	}
	if strings.Contains(s, "http://") || strings.Contains(s, "https://") {
		t.Error("Vorlage lädt etwas aus dem Internet")
	}
}

// TestHostTermServiceCardButton: Die Karte „Zusatzdienste und Updates“ bietet „Im Terminal öffnen“ nur mit dem Recht
// (überall) und nur an Schritten mit Befehl; das Skript legt den Befehl ab und führt ihn nie aus (kein Enter).
func TestHostTermServiceCardButton(t *testing.T) {
	h, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuNewItem()))
	out := svuRender(t, h)
	if n := strings.Count(out, "data-svu-term data-svu-svc"); n != 3 {
		t.Errorf("mit Recht: %d Knöpfe „Im Terminal öffnen“, erwartet 3 (je Schritt mit Befehl)", n)
	}
	cfdHas(t, "mit Recht", out, "Im Terminal öffnen", `data-svu-svc="pdh-admin-n8n" data-svu-step="0"`, `data-svu-step="3"`)

	h2, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuNewItem()), permHostTerminal)
	cfdHasNot(t, "ohne Recht", svuRender(t, h2), "data-svu-term ", "Im Terminal öffnen")

	js, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-svu.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(js)
	for _, want := range []string{"data-svu-term", "pdh.hostterm.cmd", "/services/terminal"} {
		if !strings.Contains(s, want) {
			t.Errorf("pdh-svu.js: %q fehlt", want)
		}
	}
	if strings.Contains(s, `\r`) || strings.Contains(s, `\n'`) {
		t.Error("pdh-svu.js darf dem Befehl kein Enter anhängen")
	}
	// K3: zwischen den Tabs wandert nur die Kennung, nie der Befehlstext
	for _, bad := range []string{"cmd: cmd", "pre.textContent)", "toTerminal(t.closest('[data-svu-card]'), pre"} {
		if strings.Contains(s, bad) {
			t.Errorf("pdh-svu.js gibt den Befehlstext weiter: %q", bad)
		}
	}
	term, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-hostterm.js"))
	if err != nil {
		t.Fatal(err)
	}
	ts := string(term)
	for _, want := range []string{"/services/terminal/cmd?svc=", "term.paste(pending)", "'noopener,noreferrer'", "u.protocol !== 'http:' && u.protocol !== 'https:'", "allowNonHttpProtocols: false"} {
		if !strings.Contains(ts, want) {
			t.Errorf("pdh-hostterm.js: %q fehlt", want)
		}
	}
	// kein automatisches Öffnen und kein Senden eines Befehls ohne Knopfdruck
	for _, bad := range []string{"open('');\n})", "if (prefill", "send(enc.encode(c))", "clean(m.cmd)"} {
		if strings.Contains(ts, bad) {
			t.Errorf("pdh-hostterm.js: %q darf nicht vorkommen", bad)
		}
	}
}

// HostTerminalCmd (K3): Den Befehlstext liefert der Server – nur mit Recht für Terminal und Karte, nur für Schritte
// mit Befehl.
func TestHostTermCmdRoute(t *testing.T) {
	get := func(h *Handler, q string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/services/terminal/cmd?"+q, nil)
		r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "a1", Role: users.RoleAdmin}))
		w := httptest.NewRecorder()
		h.HostTerminalCmd(w, r)
		return w
	}
	h, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuNewItem()))
	w := get(h, "svc=pdh-admin-n8n&step=3")
	var out map[string]string
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out["cmd"] != "docker compose pull 'n8n' && docker compose up -d 'n8n'" {
		t.Fatalf("Schritt 3: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("Befehl darf nicht zwischengespeichert werden")
	}
	for q, code := range map[string]int{"svc=pdh-admin-n8n&step=2": 404, "svc=pdh-admin-n8n&step=9": 404, "svc=anders&step=0": 404,
		"svc=pdh-admin-n8n&step=-1": 400, "svc=pdh-admin-n8n&step=x": 400, "step=0": 400} {
		if w := get(h, q); w.Code != code {
			t.Errorf("%s: %d, erwartet %d", q, w.Code, code)
		}
	}
	h2, _ := svuTestHandler(t, svuStatus(map[string]any{"newer": 1}, svuNewItem()), permHostTerminal)
	if w := get(h2, "svc=pdh-admin-n8n&step=0"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "/opt/pdh") {
		t.Errorf("ohne Recht: %d %s", w.Code, w.Body.String())
	}
}

// TestHostTermTicketRedacted (K4): Das Einmal-Ticket steht nie lesbar im Anfrage-Protokoll – weder als „ticket“ noch
// als alter Name „t“; andere kurze Namen mit „t“ bleiben lesbar.
func TestHostTermTicketRedacted(t *testing.T) {
	out := redactQuery(url.Values{"ticket": {"geheim1"}, "t": {"geheim2"}, "cols": {"80"}, "tab": {"items"}})
	if strings.Contains(out, "geheim") {
		t.Fatalf("Ticket im Protokoll: %s", out)
	}
	if !strings.Contains(out, "cols=80") || !strings.Contains(out, "tab=items") {
		t.Fatalf("zu viel maskiert: %s", out)
	}
}

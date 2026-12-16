package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"html"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/users"
)

// Testansicht eines Terminals (Terminal-Testzugriff): Wer den Direktlink eines Terminals mit eingeschaltetem
// Schalter öffnet, sieht und bedient dessen Bildschirm in der eigenen Anmeldung – ohne Wandgerät. Gehandelt wird
// als angemeldete Person wie mit Karte am Terminal; die Kartensitzung des Wandgeräts wird nie angefasst.
// Ein signiertes Cookie nennt Person und Terminal; Sitzung, Recht und Schalter werden bei jeder Anfrage geprüft.

const (
	testViewCookie   = "pdh_term_test"
	testViewTTL      = 8 * time.Hour
	permTerminalTest = "terminal.test"
)

type testView struct {
	TermID, TermName string
	Person           *users.User
}

// testViewPath: Seiten, die zum Terminal gehören. Überall sonst wirkt das Cookie nicht.
func testViewPath(p string) bool {
	for _, base := range []string{"/terminal", "/inventory/book", "/bm"} {
		if p == base || strings.HasPrefix(p, base+"/") {
			return true
		}
	}
	return strings.HasPrefix(p, "/complete/")
}

// testViewKey: eigener Schlüssel – das Cookie ist nie als Sitzung verwendbar und umgekehrt.
func (h *Handler) testViewKey() []byte {
	m := hmac.New(sha256.New, []byte(h.jwtSecret))
	m.Write([]byte("pdh-terminal-test"))
	return m.Sum(nil)
}

func (h *Handler) testViewSigned(person, term string, ttl time.Duration) (string, error) {
	now := time.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": person, "term": term, "iat": now.Unix(), "exp": now.Add(ttl).Unix(),
	}).SignedString(h.testViewKey())
}

// testViewClaims: Person und Terminal aus dem Cookie (Unterschrift und Ablauf geprüft).
func (h *Handler) testViewClaims(r *http.Request) (person, term string, ok bool) {
	c, err := r.Cookie(testViewCookie)
	if err != nil || c.Value == "" || h.jwtSecret == "" {
		return "", "", false
	}
	token, err := jwt.Parse(c.Value, func(*jwt.Token) (interface{}, error) { return h.testViewKey(), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil || !token.Valid {
		return "", "", false
	}
	claims, _ := token.Claims.(jwt.MapClaims)
	person, _ = claims["sub"].(string)
	term, _ = claims["term"].(string)
	return person, term, person != "" && term != ""
}

// testViewAllowed: darf die Sitzung dieser Anfrage das Terminal jetzt testen? Nur eine persönliche Anmeldung –
// kein Systembenutzer, keine Gerätesitzung, keine PDH-Sitzung oder Kurzanmeldung an einem Terminal.
func (h *Handler) testViewAllowed(r *http.Request, termID string) (*testView, bool) {
	if h.db == nil || h.rbac == nil || !slideUUIDRe.MatchString(termID) {
		return nil, false
	}
	if c, err := r.Cookie("pdh_return_token"); err == nil && c.Value != "" {
		return nil, false
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil, false
	}
	if s := h.parseSessionToken(c.Value); s.problem != "" || s.device != "" || s.tsess != "" {
		return nil, false
	}
	u := h.sessionUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser {
		return nil, false
	}
	if !h.hasPermEverywhere(r.WithContext(context.WithValue(r.Context(), "user", u)), permTerminalTest) {
		return nil, false
	}
	var first, last, uname string
	err = h.db.QueryRow(r.Context(), `SELECT u.first_name, u.last_name, u.username FROM users u
		JOIN terminal_settings s ON s.user_id = u.id
		WHERE u.id = $1::uuid AND u.is_system_user AND u.active AND s.test_link`, termID).Scan(&first, &last, &uname)
	if err != nil {
		return nil, false
	}
	return &testView{TermID: strings.ToLower(termID), TermName: displayUserName(first, last, uname), Person: u}, true
}

type testViewMemoKey struct{}

// testViewMemo: die Entscheidung einer Anfrage, ob sie eine Testansicht ist.
type testViewMemo struct {
	once sync.Once
	v    *testView
}

// testView: die Testansicht dieser Anfrage oder nil. Entschieden wird je Anfrage genau einmal: Wird Recht oder
// Schalter währenddessen entzogen, antwortet jede spätere Prüfung derselben Anfrage trotzdem gleich. r wird dafür
// an Ort und Stelle ersetzt (wie terminalFreeMemoAttach).
func (h *Handler) testView(r *http.Request) *testView {
	if !testViewPath(r.URL.Path) {
		return nil
	}
	m, ok := r.Context().Value(testViewMemoKey{}).(*testViewMemo)
	if !ok {
		m = &testViewMemo{}
		*r = *r.WithContext(context.WithValue(r.Context(), testViewMemoKey{}, m))
	}
	m.once.Do(func() { m.v = h.testViewDecide(r) })
	return m.v
}

func (h *Handler) testViewDecide(r *http.Request) *testView {
	person, term, ok := h.testViewClaims(r)
	if !ok {
		return nil
	}
	v, ok := h.testViewAllowed(r, term)
	if !ok || v.Person.ID != person {
		return nil
	}
	return v
}

// testViewName: Name des Terminals der Testansicht (für die Hinweisleiste), sonst "".
func (h *Handler) testViewName(r *http.Request) string {
	if v := h.testView(r); v != nil {
		return v.TermName
	}
	return ""
}

// terminalScreen: zeigt diese Anfrage den Bildschirm eines Terminals (Gerätesitzung oder Testansicht)? Zahnrad,
// Kartenleser, Einstellungsstrom und PDH-Übergabe bleiben an terminalDeviceSession.
func (h *Handler) terminalScreen(r *http.Request) bool {
	return h.terminalDeviceSession(r) || h.testView(r) != nil
}

// screenPerson: die Person am Terminalbildschirm – in der Testansicht die angemeldete, sonst die der Kartensitzung.
func (h *Handler) screenPerson(r *http.Request, termID string) (*users.User, error) {
	if v := h.testView(r); v != nil {
		if v.TermID != termID {
			return nil, nil
		}
		return v.Person, nil
	}
	return h.cardSessionPerson(r.Context(), termID)
}

// saveTerminalTestLink: Schalter „Per Direktlink ausprobieren“.
func (h *Handler) saveTerminalTestLink(ctx context.Context, uid string, on bool) error {
	if _, err := h.db.Exec(ctx, `INSERT INTO terminal_settings (user_id) SELECT id FROM users WHERE id = $1::uuid AND is_system_user
		ON CONFLICT (user_id) DO NOTHING`, uid); err != nil {
		return err
	}
	_, err := h.db.Exec(ctx, `UPDATE terminal_settings SET test_link = $2, updated_at = NOW() WHERE user_id = $1::uuid`, uid, on)
	return err
}

// terminalTestCard: Karte „Testzugriff“ auf der Seite des Terminal-Benutzers (Schalter, Link, QR-Code).
func (h *Handler) terminalTestCard(r *http.Request, d *UserDetailData, id string) {
	err := h.db.QueryRow(r.Context(), `SELECT test_link FROM terminal_settings WHERE user_id = $1::uuid`, id).Scan(&d.TestLink)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		componentLog("terminal").Error().Err(err).Str("user", id).Msg("testzugriff laden")
	}
	if !d.TestLink {
		return
	}
	d.TestURL = h.publicBaseURL(r) + "/terminal/test/" + id
	if svg, err := qrSVG(d.TestURL); err == nil {
		d.TestQR = svg
	}
}

// TerminalTestSwitchWeb: POST /users/{id}/terminal-test (on=1) – ändern darf, wer dort Geräte koppeln darf.
func (h *Handler) TerminalTestSwitchWeb(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	u, err := h.users.GetByID(ctx, id)
	if err != nil || u == nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return
	}
	if !h.canManageUsers(r) || !h.outranksRole(r, string(u.Role)) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !u.IsSystemUser {
		http.Error(w, "Nur für Terminal-Benutzer", http.StatusUnprocessableEntity)
		return
	}
	on := r.FormValue("on") == "1"
	if err := h.saveTerminalTestLink(ctx, id, on); err != nil {
		componentLog("terminal").Error().Err(err).Str("user", id).Msg("testzugriff speichern")
		userRedirect(w, r, id, "", "", errors.New("Der Testzugriff konnte nicht gespeichert werden"))
		return
	}
	msg := "Testzugriff per Direktlink ausgeschaltet"
	if on {
		msg = "Testzugriff per Direktlink eingeschaltet"
	}
	h.addHistory(ctx, "user", id, "update", "Testzugriff", "", "", msg, getUser(r).ID)
	userRedirect(w, r, id, "", msg, nil)
}

func setTestViewCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: testViewCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: saverPassSecure(r)})
}

// testViewDenied: ein Text für alle Fälle – unbekannte Kennung und ausgeschalteter Schalter sehen gleich aus.
const testViewDenied = "Dieses Terminal kann nicht zum Testen geöffnet werden. Der Zugang muss am Terminal eingeschaltet sein, und du brauchst das Recht „Terminal zum Testen öffnen“."

// TerminalTestOpen: GET /terminal/test/{id} – der Direktlink. Kommt der Aufruf von einer fremden Seite, setzt erst
// ein Knopf auf der eigenen Seite das Cookie (sonst könnte jede Seite jemanden unbemerkt in die Testansicht schicken).
// QR-Code, Lesezeichen und Rücksprung nach der Anmeldung öffnen direkt.
func (h *Handler) TerminalTestOpen(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v, ok := h.testViewAllowed(r, chi.URLParam(r, "id"))
	if !ok {
		http.Error(w, testViewDenied, http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet && foreignSite(r) {
		lang := h.requestLang(r)
		w.Header().Set("X-Frame-Options", "DENY")
		testViewPlainPage(w, http.StatusOK, lang, v.TermName, tr(lang, "Du kommst von einer anderen Seite. Die Testansicht öffnet erst, wenn du es hier bestätigst."),
			testViewButton("/terminal/test/"+v.TermID, tr(lang, "Testansicht öffnen")))
		return
	}
	token, err := h.testViewSigned(v.Person.ID, v.TermID, testViewTTL)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("testansicht öffnen")
		http.Error(w, "Die Testansicht konnte nicht geöffnet werden.", http.StatusInternalServerError)
		return
	}
	setTestViewCookie(w, r, token, int(testViewTTL/time.Second))
	componentLog("terminal").Info().Str("terminal", v.TermID).Str("von", v.Person.ID).Msg("testansicht geöffnet")
	http.Redirect(w, r, "/terminal", http.StatusSeeOther)
}

// TerminalTestConfirm: POST /terminal/test/{id} – der Knopf der Zwischenseite.
func (h *Handler) TerminalTestConfirm(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	h.TerminalTestOpen(w, r)
}

// TerminalTestEnd: POST /terminal/test/beenden
func (h *Handler) TerminalTestEnd(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	setTestViewCookie(w, r, "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// testViewButton: Formular mit einem Knopf für testViewPlainPage.
func testViewButton(action, label string) string {
	return `<form method="post" action="` + html.EscapeString(action) + `"><button type="submit">` + html.EscapeString(label) + `</button></form>`
}

// testViewPlainPage: kleine eigenständige Seite (Zwischenseite des Direktlinks, Ablehnungen in der Testansicht).
func testViewPlainPage(w http.ResponseWriter, status int, lang, title, text, actions string) {
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!DOCTYPE html><html lang="` + html.EscapeString(lang) + `"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">` +
		`<title>` + html.EscapeString(title) + `</title><style>:root{color-scheme:light dark}body{font-family:system-ui,sans-serif;max-width:32em;margin:3em auto;padding:0 1em;line-height:1.4}` +
		`form{margin:1em 0}button{min-height:44px;padding:0 1.2em;font:inherit;font-weight:700;cursor:pointer}</style></head><body>` +
		`<h1>` + html.EscapeString(title) + `</h1><p>` + html.EscapeString(text) + `</p>` + actions + `</body></html>`))
}

// testViewExit: Jede Ablehnung (403/404) unter „Material buchen“ und Betriebsmittel bietet in der Testansicht
// „Testansicht beenden“ an – dort gelten die Einschränkungen des Terminals, und die Leiste fehlt auf Fehlerseiten.
// Liegt außen um die Rechte-Sperre (PermissionGateMiddleware); hier wird auch die Testansicht der Anfrage entschieden.
func (h *Handler) testViewExit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(testViewCookie); err != nil || c.Value == "" || h.testView(r) == nil ||
			strings.HasPrefix(r.URL.Path, "/terminal") || strings.HasPrefix(r.URL.Path, "/complete/") {
			next.ServeHTTP(w, r)
			return
		}
		x := &testExitWriter{ResponseWriter: w, document: r.Header.Get("Sec-Fetch-Dest") == "document"}
		next.ServeHTTP(x, r)
		if x.held == 0 {
			return
		}
		lang := h.requestLang(r)
		testViewPlainPage(w, x.held, lang, tr(lang, "Testansicht"), strings.TrimSpace(x.body.String()),
			testViewButton("/terminal/test/beenden", tr(lang, "Testansicht beenden"))+
				`<p><a href="/terminal/neu">`+html.EscapeString(tr(lang, "Zum Terminal"))+`</a></p>`)
	})
}

// testExitWriter hält eine 403/404-Antwort zurück. Abfragen der Seite (JSON) gehen unverändert durch – dort steht
// die Hinweisleiste schon auf der Seite.
type testExitWriter struct {
	http.ResponseWriter
	document, wrote bool
	held            int
	body            bytes.Buffer
}

func (x *testExitWriter) WriteHeader(code int) {
	if x.wrote {
		return
	}
	x.wrote = true
	if (code == http.StatusForbidden || code == http.StatusNotFound) &&
		(x.document || !strings.Contains(x.Header().Get("Content-Type"), "json")) {
		x.held = code
		return
	}
	x.ResponseWriter.WriteHeader(code)
}

func (x *testExitWriter) Write(b []byte) (int, error) {
	if !x.wrote {
		x.WriteHeader(http.StatusOK)
	}
	if x.held != 0 {
		return x.body.Write(b)
	}
	return x.ResponseWriter.Write(b)
}

func (x *testExitWriter) Unwrap() http.ResponseWriter { return x.ResponseWriter }

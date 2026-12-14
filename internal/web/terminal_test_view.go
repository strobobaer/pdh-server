package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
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

// testView: die Testansicht dieser Anfrage oder nil.
func (h *Handler) testView(r *http.Request) *testView {
	if !testViewPath(r.URL.Path) {
		return nil
	}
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

// TerminalTestOpen: GET /terminal/test/{id} – der Direktlink.
func (h *Handler) TerminalTestOpen(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v, ok := h.testViewAllowed(r, chi.URLParam(r, "id"))
	if !ok {
		http.Error(w, testViewDenied, http.StatusForbidden)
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

// TerminalTestEnd: POST /terminal/test/beenden
func (h *Handler) TerminalTestEnd(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	setTestViewCookie(w, r, "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

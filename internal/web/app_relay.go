package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Etliche Wege der App rufen denselben Handler wie die Weboberfläche: gleiche Prüfungen, gleiche Texte. Hier steht, wie
// dessen Antwort aufgefangen und in die Form der App übersetzt wird.

// appCapture fängt die Antwort eines Web-Handlers auf.
type appCapture struct {
	head http.Header
	code int
	body bytes.Buffer
}

func (c *appCapture) Header() http.Header { return c.head }
func (c *appCapture) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
}
func (c *appCapture) Write(b []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	return c.body.Write(b)
}

// ok: der Handler hat ausgeführt, was er sollte.
func (c *appCapture) ok() bool { return c.code < 400 }

// text: Meldung des Handlers, aus JSON {"error"} oder als einfacher Text.
func (c *appCapture) text() string {
	var j struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(c.body.Bytes(), &j) == nil && j.Error != "" {
		return j.Error
	}
	s := strings.TrimSpace(c.body.String())
	if strings.HasPrefix(s, "<") || strings.HasPrefix(s, "{") {
		return ""
	}
	return s
}

// notice: Hinweis zu einer gelungenen Aktion (setNoticeHead).
func (c *appCapture) notice() string {
	s, err := url.PathUnescape(c.head.Get("X-PDH-Notice"))
	if err != nil {
		return ""
	}
	return s
}

func appRun(next http.HandlerFunc, r *http.Request) *appCapture {
	c := &appCapture{head: http.Header{}}
	next(c, r)
	if c.code == 0 {
		c.code = http.StatusOK
	}
	return c
}

// appRelayErr übersetzt eine Ablehnung des Web-Handlers.
func appRelayErr(w http.ResponseWriter, c *appCapture) {
	msg := c.text()
	status, code := http.StatusServiceUnavailable, "app_unavailable"
	switch c.code {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		status, code = http.StatusUnprocessableEntity, "app_invalid_input"
	case http.StatusUnauthorized, http.StatusForbidden:
		status, code = http.StatusForbidden, "app_no_permission"
	case http.StatusNotFound:
		status, code = http.StatusNotFound, "app_not_found"
	case http.StatusConflict:
		status, code = http.StatusConflict, "app_conflict"
	case http.StatusLocked:
		status, code = http.StatusLocked, "app_archived"
	case http.StatusRequestEntityTooLarge:
		status, code = http.StatusRequestEntityTooLarge, "app_too_large"
	default:
		componentLog("app").Error().Int("status", c.code).Str("meldung", msg).Msg("app: weitergereichter weg gescheitert")
	}
	if msg == "" {
		msg = code
	}
	appJSONErr(w, status, code, msg)
}

// appRelay ruft next und reicht dessen JSON-Antwort unverändert weiter.
func appRelay(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	c := appRun(next, r)
	if !c.ok() {
		appRelayErr(w, c)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(c.code)
	_, _ = w.Write(c.body.Bytes())
}

// appSubRequest: Anfrage an einen Web-Handler mit neuem Körper. Person, Gerät und Sprache bleiben. Was begonnen ist, läuft
// zu Ende, auch wenn das Telefon die Verbindung verliert (höchstens eine Minute). done nach dem Aufruf rufen.
func appSubRequest(r *http.Request, contentType string, body []byte) (sub *http.Request, done func()) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	sub = r.Clone(ctx)
	sub.Body, sub.ContentLength = &appBody{Reader: bytes.NewReader(body), data: body}, int64(len(body))
	sub.Header.Set("Content-Type", contentType)
	sub.Form, sub.PostForm, sub.MultipartForm = nil, nil, nil
	return sub, cancel
}

func appValuesRequest(r *http.Request, v url.Values) (*http.Request, func()) {
	return appSubRequest(r, "application/x-www-form-urlencoded", []byte(v.Encode()))
}

// appSetParam setzt einen Teil der Adresse, z. B. die aufgelöste Kennung eines Vorgangs.
func appSetParam(r *http.Request, key, val string) {
	if c := chi.RouteContext(r.Context()); c != nil {
		c.URLParams.Add(key, val)
	}
}

// appFeatures: Bereiche der App, die es erst ab diesem Server gibt (GET /me, „features“).
func (h *Handler) appFeatures(r *http.Request) map[string]bool {
	u := getUser(r)
	person := u != nil && u.ID != "" && !u.IsSystemUser
	return map[string]bool{
		"cockpit":  true, // Startbildschirm und alle offenen Vorgänge einer Art (app_cockpit.go)
		"complete": true, // Abschluss-Assistent (app_complete.go)
		"time":     person,
		"shifts":   h.canPlannerView(r),
		"chat":     person && h.rbac != nil && h.canChat(r),
		"qr_login": h.qrLoginOn(r.Context()) && qrAppFits(r), // Anmeldung am PC bestätigen (qr_login_app.go)
	}
}

func (h *Handler) appIsPerson(r *http.Request) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && !u.IsSystemUser
}

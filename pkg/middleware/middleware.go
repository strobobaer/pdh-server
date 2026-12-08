package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog/log"
	"pdh/pkg/response"
)

type contextKey string

const UserIDKey contextKey = "userID"
const RoleKey contextKey = "role"

// terminalSessionCheck prüft Tokens der PDH-Sitzung am Anlagenterminal (Claim "tsess"):
// widerrufen, abgelaufen oder nicht von diesem Gerät gelten sie nicht. Ohne gesetzte
// Prüfung werden solche Tokens abgewiesen (fail closed). Gesetzt von internal/web.
var terminalSessionCheck atomic.Pointer[func(r *http.Request, sub, tsess, tdev string) bool]

// SetTerminalSessionCheck setzt die Prüfung für Terminal-PDH-Sitzungen.
func SetTerminalSessionCheck(f func(r *http.Request, sub, tsess, tdev string) bool) {
	terminalSessionCheck.Store(&f)
}

// terminalTokenCheck prueft Abschluss-Token, die ein Terminal ausstellt (Claim "tv"): Geraetesitzung des
// Terminals, Kartenperson, Einmal-Kennung. Ohne gesetzte Pruefung werden sie abgewiesen (fail closed).
var terminalTokenCheck atomic.Pointer[func(r *http.Request, claims map[string]interface{}) bool]

// SetTerminalTokenCheck setzt die Pruefung fuer Terminal-Abschluss-Token.
func SetTerminalTokenCheck(f func(r *http.Request, claims map[string]interface{}) bool) {
	terminalTokenCheck.Store(&f)
}

// sessionRevokedCheck: wurde dieses Token beim Abmelden zurückgezogen (0.82.66)? Die
// Schnittstelle nimmt dasselbe Token an wie die Web-Oberfläche (Bearer oder Cookie
// pdh_token) – ohne diese Prüfung gälte ein kopiertes Token hier nach dem Abmelden weiter.
// Gesetzt von internal/web; ohne gesetzte Prüfung gibt es keine zurückgezogenen Tokens.
var sessionRevokedCheck atomic.Pointer[func(r *http.Request, raw string) bool]

// SetSessionRevokedCheck setzt die Prüfung auf beim Abmelden zurückgezogene Tokens; nil entfernt sie (Tests).
func SetSessionRevokedCheck(f func(r *http.Request, raw string) bool) {
	if f == nil {
		sessionRevokedCheck.Store(nil)
		return
	}
	sessionRevokedCheck.Store(&f)
}

// accountCheck: Konto hinter einem Token (Claim sub). status 0 = aktiv, role ist dann die jetzige Rolle
// ("" = Rolle aus dem Token behalten); 401 = unbekannt oder deaktiviert, 503 = nicht prüfbar. Ohne sie
// gälte ein Token bis zum Ablauf weiter (Systembenutzer: 10 Jahre), auch mit einer entzogenen Rolle.
// Gesetzt von internal/web (mit Zwischenspeicher); ohne gesetzte Prüfung gilt das Token wie ausgestellt.
var accountCheck atomic.Pointer[func(r *http.Request, sub string) (role string, status int)]

// SetAccountCheck setzt die Prüfung des Kontos hinter einem Token; nil entfernt sie (Tests).
func SetAccountCheck(f func(r *http.Request, sub string) (role string, status int)) {
	if f == nil {
		accountCheck.Store(nil)
		return
	}
	accountCheck.Store(&f)
}

// statusRecorder merkt sich den geschriebenen HTTP-Statuscode, damit
// Logger() ihn mitloggen kann - net/http gibt ihn sonst nicht her.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (rec *statusRecorder) WriteHeader(status int) {
	rec.status = status
	rec.ResponseWriter.WriteHeader(status)
}

// Flush reicht an http.Flusher des eingebetteten ResponseWriter durch -
// eingebettete Interfaces geben nur ihre eigenen Methoden (Write,
// WriteHeader, Header) weiter, nicht zusaetzliche Fähigkeiten wie Flush,
// die der zugrunde liegende Writer eigentlich hat. Ohne das schlagen alle
// Server-Sent-Events-Endpunkte (Type-Assertion auf http.Flusher) hinter
// diesem Middleware fehl, obwohl der echte ResponseWriter Flush kann.
func (rec *statusRecorder) Flush() {
	if flusher, ok := rec.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Logger - loggt jeden Request
func Logger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Info().
			Str("method", r.Method).
			Str("path", r.URL.Path).
			Str("ip", r.RemoteAddr).
			Int("status", rec.status).
			Dur("dauer", time.Since(start)).
			Msg("request")
	})
}

// CORS - für Frontend-Zugriff
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Auth - JWT-Token prüfen.
// Unterstützt API-Clients mit Authorization: Bearer ... und die Web-/SSO-Session
// über den Cookie pdh_token. Dadurch können HTMX/Fetch-Aufrufe aus der Web-UI
// dieselben API-Routen nutzen wie externe API-Clients.
func Auth(jwtSecret string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenStr := bearerToken(r)
			if tokenStr == "" {
				if cookie, err := r.Cookie("pdh_token"); err == nil {
					tokenStr = strings.TrimSpace(cookie.Value)
				}
			}
			if tokenStr == "" {
				response.Error(w, http.StatusUnauthorized, "kein token")
				return
			}

			token, err := jwt.Parse(tokenStr, func(t *jwt.Token) (interface{}, error) {
				// FIX: Signaturmethode explizit prüfen (Algorithm-Confusion-Schutz)
				if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, fmt.Errorf("unerwartete signing method: %v", t.Header["alg"])
				}
				return []byte(jwtSecret), nil
			})

			if err != nil || !token.Valid {
				response.Error(w, http.StatusUnauthorized, "ungültiger token")
				return
			}

			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				response.Error(w, http.StatusUnauthorized, "ungültige claims")
				return
			}

			// Ohne Person (Claim sub) ist ein Token keine Anmeldung – auch nicht mit Zweck. So gilt
			// z. B. der Ausweis des Bildschirmschoners (scope "schoner", ohne sub; internal/web/
			// screensaver_pass.go) hier nie, und nichts reicht eine leere Kennung weiter.
			if sub, _ := claims["sub"].(string); strings.TrimSpace(sub) == "" {
				response.Error(w, http.StatusUnauthorized, "ungültiger token")
				return
			}

			// Gerätesitzungen (Anlagenterminal, Claim device) gelten nur für die Web-Seiten
			// des Terminals; ihre Sperre wird dort geprüft (terminal_devices.go). Die API
			// weist sie ab, sonst bliebe ein gesperrtes Gerät (Token 10 Jahre) hier zugelassen.
			if dev, _ := claims["device"].(string); dev != "" {
				response.Error(w, http.StatusUnauthorized, "ungültiger token")
				return
			}

			// PDH-Sitzung am Anlagenterminal: serverseitig widerrufbar, an das Gerät gebunden
			if ts, _ := claims["tsess"].(string); ts != "" {
				sub, _ := claims["sub"].(string)
				tdev, _ := claims["tdev"].(string)
				chk := terminalSessionCheck.Load()
				if chk == nil || !(*chk)(r, sub, ts, tdev) {
					response.Error(w, http.StatusUnauthorized, "ungültiger token")
					return
				}
			}

			if scope, _ := claims["scope"].(string); scope != "" {
				ref, _ := claims["ref"].(string)
				if !ScopedTokenAllows(scope, ref, r.Method, r.URL.Path) {
					response.Error(w, http.StatusForbidden, "token nur für einen bestimmten vorgang gültig")
					return
				}
				if tv, _ := claims["tv"].(string); tv != "" {
					chk := terminalTokenCheck.Load()
					if chk == nil || !(*chk)(r, claims) {
						response.Error(w, http.StatusUnauthorized, "ungültiger token")
						return
					}
				}
			}

			// Beim Abmelden zurückgezogen: gilt auch an der Schnittstelle nicht mehr. Zuletzt
			// geprüft – was ohnehin abgewiesen wird, kostet keine Abfrage.
			if chk := sessionRevokedCheck.Load(); chk != nil && (*chk)(r, tokenStr) {
				response.Error(w, http.StatusUnauthorized, "ungültiger token")
				return
			}

			role := claims["role"]
			if chk := accountCheck.Load(); chk != nil {
				sub, _ := claims["sub"].(string)
				cur, status := (*chk)(r, sub)
				switch {
				case status == http.StatusServiceUnavailable:
					response.Error(w, status, "anmeldung gerade nicht prüfbar – bitte erneut versuchen")
					return
				case status != 0:
					response.Error(w, http.StatusUnauthorized, "ungültiger token")
					return
				case cur != "":
					role = cur
				}
			}

			ctx := context.WithValue(r.Context(), UserIDKey, claims["sub"])
			ctx = context.WithValue(ctx, RoleKey, role)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ScopedTokenAllows: zweckgebundene Tokens (Claim "scope") duerfen nur
// bestimmte API-Pfade nutzen. "board-complete" (Fertigmeldung im Leitstand,
// ref = "<typ>:<id>"): Material genau dieses Vorgangs samt seiner Auswahl
// (/api/v1/material/<typ>/<id>). Unbekannte Zwecke duerfen nichts.
func ScopedTokenAllows(scope, ref, method, path string) bool {
	if scope != "board-complete" {
		return false
	}
	typ, id, ok := strings.Cut(ref, ":")
	if !ok || id == "" || strings.ContainsAny(id, "/?#") {
		return false
	}
	base := map[string]string{"ticket": "/api/v1/tickets/", "fault": "/api/v1/faults/", "task": "/api/v1/tasks/", "maintenance": "/api/v1/maintenance/tasks/"}[typ]
	if base == "" {
		return false
	}
	if method == http.MethodGet && path == "/api/v1/material/"+typ+"/"+id {
		return true
	}
	p := base + id + "/pending-parts"
	switch method {
	case http.MethodGet, http.MethodPost:
		return path == p
	case http.MethodDelete:
		rest, found := strings.CutPrefix(path, p+"/")
		return found && rest != "" && !strings.Contains(rest, "/")
	}
	return false
}

func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" || !strings.HasPrefix(header, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
}

// RequireRole - Rollenprüfung
func RequireRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userRole, ok := r.Context().Value(RoleKey).(string)
			if !ok {
				response.Error(w, http.StatusForbidden, "keine rolle")
				return
			}
			for _, role := range roles {
				if userRole == role {
					next.ServeHTTP(w, r)
					return
				}
			}
			response.Error(w, http.StatusForbidden, "keine berechtigung")
		})
	}
}

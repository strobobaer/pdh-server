package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/rs/zerolog/log"
)

// Angemeldet bleiben (0.82.168, Migration 280): Wer es bei der Anmeldung mit Passwort ankreuzt, bekommt das Cookie
// pdh_remember (90 Tage ab der letzten Nutzung). Fehlt später die Sitzung, entsteht beim Aufruf einer Seite von selbst
// eine neue. In der Datenbank steht nur der Fingerabdruck. Nie für Systembenutzer (Terminals, Wandbildschirme), nie am
// Spiegel, nie solange der Bildschirmschoner läuft. Abmelden vergisst das Gerät, ein neues Passwort oder ein gesperrtes
// Konto vergisst alle (Auslöser in der Datenbank).

const (
	rememberCookie = "pdh_remember"
	rememberLife   = 90 * 24 * time.Hour
)

// rememberHash: Fingerabdruck des Cookie-Werts.
func rememberHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// rememberValue liest das Cookie der Anfrage; "" = keines.
func rememberValue(r *http.Request) string {
	c, err := r.Cookie(rememberCookie)
	if err != nil || len(c.Value) > 200 {
		return ""
	}
	return c.Value
}

func setRememberCookie(w http.ResponseWriter, r *http.Request, value string) {
	http.SetCookie(w, &http.Cookie{Name: rememberCookie, Value: value, Path: "/", MaxAge: int(rememberLife / time.Second),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: saverPassSecure(r)})
}

func clearRememberCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: rememberCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: saverPassSecure(r)})
}

// dropForeignRemember: Meldet sich an diesem Browser jemand anderes an, verschwindet das gemerkte Cookie – sonst
// käme nach dessen Sitzung der frühere Benutzer von selbst zurück. Der Wert beginnt mit der Benutzerkennung;
// token ist das gerade ausgestellte Sitzungs-Token.
func dropForeignRemember(w http.ResponseWriter, r *http.Request, token string) {
	v := rememberValue(r)
	if v == "" {
		return
	}
	owner, _, _ := strings.Cut(v, ".")
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err == nil {
		if sub, _ := claims["sub"].(string); sub == owner {
			return
		}
	}
	clearRememberCookie(w, r)
}

// rememberDevice merkt dieses Gerät für uid. Fehler stehen nur im Protokoll – die Anmeldung selbst ist gelungen.
func (h *Handler) rememberDevice(w http.ResponseWriter, r *http.Request, uid string) {
	if h.db == nil || h.Mirror().On {
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gerät merken: kein zufall")
		return
	}
	v := uid + "." + base64.RawURLEncoding.EncodeToString(b)
	if _, err := h.db.Exec(r.Context(), `INSERT INTO login_devices (user_id, token_hash, label, expires_at)
		VALUES ($1::uuid, $2, $3, $4)`, uid, rememberHash(v), deviceLabel(r.UserAgent()), time.Now().Add(rememberLife)); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gerät merken: nicht gespeichert")
		return
	}
	_, _ = h.db.Exec(r.Context(), `DELETE FROM login_devices WHERE expires_at < now()`)
	setRememberCookie(w, r, v)
}

// forgetDevice: das Gerät dieser Anfrage vergessen (Abmelden, Anmeldung ohne Haken).
func (h *Handler) forgetDevice(w http.ResponseWriter, r *http.Request) {
	v := rememberValue(r)
	if v == "" {
		return
	}
	if h.db != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		if _, err := h.db.Exec(ctx, `DELETE FROM login_devices WHERE token_hash = $1`, rememberHash(v)); err != nil {
			log.Warn().Err(err).Str("bereich", "auth").Msg("gerät vergessen: nicht gelöscht")
		}
	}
	clearRememberCookie(w, r)
}

// deviceRemembered: ist dieses Gerät für uid gemerkt? Datenbank nur, wenn das Cookie zu uid passt.
func (h *Handler) deviceRemembered(r *http.Request, uid string) bool {
	v := rememberValue(r)
	if owner, _, _ := strings.Cut(v, "."); v == "" || owner != uid || h.db == nil {
		return false
	}
	var ok bool
	err := h.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM login_devices WHERE token_hash = $1 AND user_id = $2::uuid AND expires_at > now())`,
		rememberHash(v), uid).Scan(&ok)
	return err == nil && ok
}

// resumeOwnDevice: nach einer neuen echten Anmeldung (Karte, Nextcloud) meldet das eigene gemerkte Gerät wieder an.
func (h *Handler) resumeOwnDevice(r *http.Request, uid string) {
	if owner, _, _ := strings.Cut(rememberValue(r), "."); owner != uid {
		return
	}
	if err := h.pauseDevice(r, false); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gerät: bleibt angehalten")
	}
}

// pauseDevice: solange der Bildschirmschoner läuft, meldet das gemerkte Gerät niemanden von selbst an.
func (h *Handler) pauseDevice(r *http.Request, paused bool) error {
	v := rememberValue(r)
	if v == "" || h.db == nil || h.Mirror().On {
		return nil
	}
	_, err := h.db.Exec(r.Context(), `UPDATE login_devices SET paused = $2 WHERE token_hash = $1`, rememberHash(v), paused)
	return err
}

// restoreRemembered: neue Sitzung aus dem gemerkten Gerät beim Aufruf einer Seite. true = Antwort ist geschrieben
// (Weiterleitung auf target(Benutzer), jetzt mit Sitzung).
func (h *Handler) restoreRemembered(w http.ResponseWriter, r *http.Request, target func(uid string) string) bool {
	v := rememberValue(r)
	if v == "" || h.db == nil || h.Mirror().On || r.Method != http.MethodGet ||
		r.Header.Get("HX-Request") != "" || !strings.Contains(r.Header.Get("Accept"), "text/html") ||
		pwaClient(r) { // installierte Web-App: nach 24 Stunden ohne Benutzung neu anmelden
		return false
	}
	// Schleifenschutz: eben erst ausgestellt und trotzdem nicht angemeldet – dann hilft ein neues Token nicht.
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		if s := h.parseSessionToken(c.Value); s.problem == "" && time.Now().Unix()-s.iat < 30 && !h.sessionTokenRevoked(r.Context(), c.Value) {
			return false
		}
	}
	var uid string
	err := h.db.QueryRow(r.Context(), `SELECT user_id::text FROM login_devices
		WHERE token_hash = $1 AND expires_at > now() AND NOT paused`, rememberHash(v)).Scan(&uid)
	if err != nil {
		return false
	}
	tfaLimit(r.Context(), uid) // gemerktes Gerät: nie mit zweitem Faktor
	user, err := h.userByID(r.Context(), uid)
	if err != nil || user == nil || user.IsSystemUser {
		return false
	}
	if ok, _ := externalAllows(user, false); !ok {
		return false // Zeitarbeitskraft: Anmeldeart „nur Karte“ und Einsatzende gelten auch für gemerkte Geräte
	}
	if h.ssoPasswordDenied(r.Context(), user, "passwort") {
		return false // „Nur SSO“: ein gemerktes Gerät stammt aus einer Kennwort-Anmeldung – ohne Ausnahme nicht mehr
	}
	if due, _ := h.passwordChangeDue(r, user); due {
		return false // erst das neue Passwort, über die Anmeldeseite
	}
	if has, err := h.totpActive(r.Context(), user.ID); err != nil || has {
		return false // Konto mit zweitem Faktor: Code bei jeder Anmeldung
	}
	token, err := h.issueSession(user, "remember", h.requestOrigin(r))
	if err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gerät: token nicht ausgestellt")
		return false
	}
	if _, err := h.db.Exec(r.Context(), `UPDATE login_devices SET last_used_at = now(), expires_at = $2 WHERE token_hash = $1`,
		rememberHash(v), time.Now().Add(rememberLife)); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gerät: nutzung nicht vermerkt")
	}
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: user.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	setRememberCookie(w, r, v)
	authLog(r, true, "gerät", user.Username, user.ID, strings.TrimSpace(user.FirstName+" "+user.LastName), "")
	w.Header().Set("Cache-Control", "no-store")
	dest := target(user.ID)
	h.scanJumpMark(w, r, user.ID, dest) // Sprung vom QR-Code (scan_jump.go)
	http.Redirect(w, r, dest, http.StatusFound)
	return true
}

// deviceLabel: lesbarer Name aus der Browserkennung, z. B. „iPhone · Safari“.
func deviceLabel(ua string) string {
	pick := func(pairs [][2]string) string {
		for _, p := range pairs {
			if strings.Contains(ua, p[0]) {
				return p[1]
			}
		}
		return ""
	}
	system := pick([][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Windows", "Windows"}, {"Macintosh", "Mac"}, {"Linux", "Linux"}})
	browser := pick([][2]string{{"Edg", "Edge"}, {"Firefox", "Firefox"}, {"FxiOS", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}})
	return strings.Trim(system+" · "+browser, " ·")
}

// loginDeviceView: eine Zeile in „Mein Konto“.
type loginDeviceView struct {
	ID, Label, Created, Used string
	Current                  bool
}

func (h *Handler) loginDevices(r *http.Request, uid string) []loginDeviceView {
	if h.db == nil {
		return nil
	}
	cur := ""
	if v := rememberValue(r); v != "" {
		cur = rememberHash(v)
	}
	rows, err := h.db.Query(r.Context(), `SELECT id::text, label, to_char(created_at, 'DD.MM.YYYY'), to_char(last_used_at, 'DD.MM.YYYY HH24:MI'), token_hash = $2
		FROM login_devices WHERE user_id = $1::uuid AND expires_at > now() ORDER BY last_used_at DESC`, uid, cur)
	if err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gemerkte geräte: nicht lesbar")
		return nil
	}
	defer rows.Close()
	var out []loginDeviceView
	for rows.Next() {
		var d loginDeviceView
		if rows.Scan(&d.ID, &d.Label, &d.Created, &d.Used, &d.Current) == nil {
			out = append(out, d)
		}
	}
	return out
}

// AccountDevicesForgetWeb: POST /account/devices/forget – ein eigenes Gerät (id) oder alle (alle=1) vergessen.
func (h *Handler) AccountDevicesForgetWeb(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	id, all := r.FormValue("id"), r.FormValue("alle") == "1"
	if !all && !slideUUIDRe.MatchString(id) {
		http.Redirect(w, r, "/account#account-devices", http.StatusSeeOther)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM login_devices WHERE user_id = $1::uuid AND ($2 OR id::text = $3)`, u.ID, all, id); err != nil {
		log.Warn().Err(err).Str("bereich", "auth").Msg("gemerkte geräte: nicht gelöscht")
		http.Redirect(w, r, "/account?notice=Ger%C3%A4t+konnte+nicht+entfernt+werden#account-devices", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/account#account-devices", http.StatusSeeOther)
}

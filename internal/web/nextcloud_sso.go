package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// NextcloudSSO nimmt einen kurzlebigen, HMAC-signierten Start aus der PDH-App in Nextcloud an und meldet an
// (seit 0.82.143 mit Anmeldeprotokoll, Bremse und über den gemeinsamen Abschluss ssoFinish).
//
// Abfrage-Parameter:
//
//	user: Nextcloud-Benutzerkennung
//	ts:   Unix-Zeit
//	sig:  hex hmac_sha256(secret, user + "|" + ts)
//	next: optional, lokaler PDH-Pfad (Standard /)
//
// Jeder Link gilt genau einmal. Zugeordnet wird nur über die eingetragene Nextcloud-Kennung
// (users.nextcloud_user_id) – nicht mehr über den Benutzernamen. Systembenutzer sind ausgeschlossen. Bei
// „Nur SSO“ geht der Start nur mit dem Schalter „Start aus Nextcloud bei Nur SSO erlauben“ oder für
// Personen mit Ausnahme.
func (h *Handler) NextcloudSSO(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("PDH_NEXTCLOUD_SSO_SECRET")
	if strings.TrimSpace(secret) == "" {
		http.Error(w, "nextcloud sso not configured", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	user, tsRaw, sig := strings.TrimSpace(q.Get("user")), strings.TrimSpace(q.Get("ts")), strings.TrimSpace(q.Get("sig"))
	if user == "" || tsRaw == "" || sig == "" || len(user) > 255 || len(sig) > 128 {
		http.Error(w, "missing sso parameters", http.StatusBadRequest)
		return
	}
	if h.ssoSenderBlocked(r) {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	deny := func(status int, msg, reason string, uid string) {
		h.ssoCountFail(r)
		authLog(r, false, "nextcloud", authLogLogin(user), uid, "", reason)
		http.Error(w, msg, status)
	}
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		deny(http.StatusBadRequest, "invalid timestamp", "zeitstempel ungültig", "")
		return
	}
	// Der Link kommt als Weiterleitung aus Nextcloud (anderer Ursprung): er lässt sich nicht an den
	// anfordernden Browser binden. Deshalb nur einmal gültig und sehr kurz (höchstens 60 s alt).
	if age := time.Since(time.Unix(ts, 0)); age < -30*time.Second || age > 60*time.Second {
		deny(http.StatusUnauthorized, "sso request expired", "link abgelaufen", "")
		return
	}
	if subtle.ConstantTimeCompare([]byte(signNextcloudSSO(secret, user, tsRaw)), []byte(sig)) != 1 {
		deny(http.StatusUnauthorized, "invalid sso signature", "signatur falsch", "")
		return
	}
	if h.Mirror().On {
		http.Error(w, "nextcloud sso not available on the mirror server", http.StatusServiceUnavailable)
		return
	}
	// Einmalig: die Signatur wird verbraucht, bis der Link ohnehin abgelaufen wäre.
	_, _ = h.db.Exec(ctx, `DELETE FROM sso_nextcloud_used WHERE expires_at < now()`)
	tag, err := h.db.Exec(ctx, `INSERT INTO sso_nextcloud_used (sig, expires_at) VALUES ($1, now() + interval '5 minutes') ON CONFLICT DO NOTHING`, strings.ToLower(sig))
	if err != nil {
		http.Error(w, "sso not available", http.StatusServiceUnavailable)
		return
	}
	if tag.RowsAffected() == 0 {
		deny(http.StatusUnauthorized, "sso link already used", "link schon verwendet", "")
		return
	}
	// Genau ein Konto: gibt es zwei mit derselben Kennung (auch inaktive oder Systembenutzer), wird abgelehnt.
	var uid string
	var n int
	err = h.db.QueryRow(ctx, `SELECT count(*), coalesce(min(id::text) FILTER (WHERE active AND NOT is_system_user), '')
		FROM users WHERE nextcloud_user_id = $1`, user).Scan(&n, &uid)
	if err != nil || n != 1 || uid == "" {
		reason := "kein konto mit dieser nextcloud-kennung"
		if n > 1 {
			reason = "nextcloud-kennung mehrdeutig"
		}
		deny(http.StatusForbidden, "pdh user not found or inactive", reason, "")
		return
	}
	pdhUser, err := h.loadAccount(ctx, uid)
	if err != nil || pdhUser == nil || !pdhUser.Active || pdhUser.IsSystemUser {
		deny(http.StatusForbidden, "pdh user not found or inactive", "konto inaktiv", uid)
		return
	}
	if h.ssoNextcloudDenied(ctx, uid) {
		authLog(r, false, "nextcloud", authLogLogin(user), uid, "", "nur sso: start aus nextcloud nicht erlaubt")
		http.Error(w, "sso only", http.StatusForbidden)
		return
	}
	if h.mirrorLoginRefused(w, r, pdhUser, "nextcloud", user) {
		return
	}
	// Der Start aus Nextcloud zählt nicht als zweiter Faktor: Konten mit Zwei-Faktor geben den Code ein, alle anderen
	// arbeiten bei eingeschalteter Regel in ihrer Stammabteilung.
	active, err := h.totpActive(ctx, uid)
	if err != nil {
		componentLog("auth").Error().Err(err).Msg("zwei-faktor: konto prüfen")
		deny(http.StatusServiceUnavailable, "login not available", "zwei-faktor nicht prüfbar", uid)
		return
	}
	if active {
		authLog(r, true, "nextcloud", authLogLogin(user), uid, strings.TrimSpace(pdhUser.FirstName+" "+pdhUser.LastName), "zweiter faktor steht aus")
		h.startSecondStep(w, r, pdhUser, loginNext(q.Get("next")), false, viaNextcloud)
		return
	}
	h.ssoFinish(w, r, pdhUser, "nextcloud", authLogLogin(user), map[string]interface{}{"sso": "nextcloud"}, q.Get("next"), false)
}

// ssoNextcloudDenied: „Nur SSO“ ist an und lässt den Start aus Nextcloud für diese Person nicht zu.
func (h *Handler) ssoNextcloudDenied(ctx context.Context, uid string) bool {
	return h.ssoOnly(ctx) && h.appSetting(ctx, ssoSettingNCOK, "0") != "1" && !h.ssoExempt(ctx, uid)
}

func signNextcloudSSO(secret, user, ts string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(fmt.Sprintf("%s|%s", user, ts)))
	return hex.EncodeToString(mac.Sum(nil))
}

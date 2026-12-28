package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// Entsperren des Bildschirmschoners (Weg 1): Aus dem Ausweis (pdh_saver, screensaver_pass.go) wird nach
// Kennwort oder Karte eine NEUE Anmeldung – nur für dieselbe Person, die gesperrt hat. Der Ausweis selbst ist nie
// eine Anmeldung; das Token, das beim Sperren galt (LockFP), bleibt zurückgezogen.
//
// Reihenfolge der Prüfungen (Teil der Sicherheit):
//  1. JSON, sonst 415. Ausweis gültig und gesperrt, sonst 409 {"verwerfen":true}.
//  2. Schon angemeldet (gültige Sitzung) → 409 verwerfen: Der Schoner gehört dann nicht mehr zu diesem Browser.
//  3. Gesperrte Person laden; unbekannt, inaktiv oder Systembenutzer → 409 verwerfen.
//  4. Kennwort (checkPersonPassword: dieselbe Bremse je Person wie /login; Konto ohne Kennwort wie falsch) oder
//     Karte (checkCardAt; die Karte einer anderen Person gilt wie eine unbekannte). Spiegel über
//     mirrorLoginAccept – richtige Zugangsdaten einer Person ohne Spiegel-Recht gelten wie falsche.
//  5. Gebremst → 429; sonst abgelehnt → 401 {"msg"} – für alle Gründe dieselbe Antwort.
//  6. Kennwortwechsel fällig → 409 {"msg"}: Der Wechsel geht nur über die Anmeldeseite.
//  7. Token beim Sperren noch einmal zurückziehen, neue Sitzung ausstellen, Cookies wie LoginPost, neuer Ausweis
//     ohne Sperre (gleiches Gerät, gleicher Ablauf – nie länger).

const (
	saverUnlockMethod = "schoner-entsperren" // Verfahren im Anmeldeprotokoll
	saverUnlockMaxLen = 1 << 10
)

type saverUnlockBody struct {
	Art      string `json:"art"`      // "passwort" oder "karte"
	Kennwort string `json:"kennwort"` // bei art=passwort
	Karte    string `json:"karte"`    // bei art=karte (Kartennummer, wie das Lesegerät sie tippt)
	Code     string `json:"code"`     // bei art=passwort und Zwei-Faktor
}

// saverDiscard: Der Ausweis taugt nicht (mehr) zum Entsperren – die Seite verwirft ihn und geht zur Anmeldung.
func saverDiscard(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]bool{"verwerfen": true})
}

// SaverUnlock: POST /schoner/entsperren – siehe oben.
func (h *Handler) SaverUnlock(w http.ResponseWriter, r *http.Request) {
	if !saverJSONRequest(r) {
		saverFail(w, http.StatusUnsupportedMediaType, "Erwartet wird JSON.")
		return
	}
	ctx := r.Context()
	lang := h.requestLang(r)
	p, ok, perr := h.saverPassFrom(r)
	if perr != nil {
		// Datenbankfehler (L3): der Ausweis bleibt, die Seite versucht es später erneut
		componentLog("schoner").Error().Err(perr).Msg("entsperren: ausweis nicht prüfbar")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"msg": tr(lang, msgAuthDown)})
		return
	}
	if !ok || !p.Locked(time.Now()) || !slideUUIDRe.MatchString(p.LockUser) {
		saverDiscard(w)
		return
	}
	if h.sessionUser(r) != nil {
		saverDiscard(w)
		return
	}
	u, err := h.userByID(ctx, p.LockUser)
	if err != nil && !isNoRows(err) {
		componentLog("schoner").Error().Err(err).Msg("entsperren: person laden")
		writeJSON(w, http.StatusInternalServerError, map[string]string{"msg": tr(lang, msgAuthDown)})
		return
	}
	if err != nil || u == nil || !u.Active || u.IsSystemUser {
		saverDiscard(w)
		return
	}

	var body saverUnlockBody
	if err := json.NewDecoder(io.LimitReader(r.Body, saverUnlockMaxLen)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"msg": "Die Anfrage konnte nicht gelesen werden."})
		return
	}
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	var out authOutcome
	var amr, login string
	switch body.Art {
	case "passwort":
		amr = "pwd"
		out = h.checkPersonPassword(r, u, body.Kennwort, saverUnlockMethod, h.mirrorLoginAccept(r))
	case "karte":
		card := strings.TrimSpace(body.Karte)
		if card == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"msg": "Keine Karte erkannt."})
			return
		}
		amr, login = "card", "Karte "+maskUID(card)
		mirror := h.mirrorLoginAccept(r)
		out = h.checkCardAt(r, card, saverUnlockMethod, func(c *users.User) (bool, string) {
			// erst die Person, dann der Spiegel: Eine fremde Karte gilt wie eine unbekannte (gleiche Antwort, gleiches Zählen).
			if c == nil || c.ID != u.ID {
				return false, "andere person"
			}
			if mirror != nil {
				return mirror(c)
			}
			return true, ""
		})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"msg": "Die Anfrage konnte nicht gelesen werden."})
		return
	}
	if out.Blocked() {
		secs := int((out.Wait + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"msg": out.Text(lang)})
		return
	}
	if !out.OK || out.User == nil || out.User.ID != u.ID {
		// eine Antwort für falsches Kennwort, Konto ohne Kennwort, fremde und unbekannte Karte (das Protokoll hat die Prüfung geschrieben)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"msg": out.Text(lang)})
		return
	}
	// Spiegel: Hat sich die Lage seit der Prüfung geändert, gilt es wie ein Fehlversuch (wie mirrorLoginRefused).
	if h.Mirror().On && h.mirrorDenied(r.WithContext(context.WithValue(ctx, "user", out.User))) {
		authLog(r, false, saverUnlockMethod, login, u.ID, name, "spiegel: regel C")
		writeJSON(w, http.StatusUnauthorized, map[string]string{"msg": tr(lang, msgAuthBad)})
		return
	}
	if amr == "pwd" {
		if due, why := h.passwordChangeDue(r, out.User); due {
			authLog(r, false, saverUnlockMethod, login, u.ID, name, "passwortwechsel fällig")
			writeJSON(w, http.StatusConflict, map[string]string{"msg": tr(lang, why)})
			return
		}
	}
	if err := h.saverRevokeLock(ctx, p); err != nil {
		componentLog("schoner").Error().Err(err).Msg("entsperren: token beim sperren nicht zurückgezogen")
		authLog(r, false, saverUnlockMethod, login, u.ID, name, "rückzug des alten tokens gescheitert")
		writeJSON(w, http.StatusInternalServerError, map[string]string{"msg": tr(lang, msgAuthDown)})
		return
	}
	mfa := false
	if amr == "pwd" {
		user, msg := h.confirmSecondFactor(r, out.User, body.Code)
		if msg != "" {
			authLog(r, false, saverUnlockMethod, login, u.ID, name, "zweiter faktor")
			writeJSON(w, http.StatusUnauthorized, map[string]any{"msg": msg, "code": true})
			return
		}
		out.User, mfa = user, tfaIsFull(r.Context(), user.ID)
	}
	token, err := h.issueBrowserSession(r, out.User, amr, out.Origin, mfa)
	if err != nil {
		authLog(r, false, saverUnlockMethod, login, u.ID, name, "token: "+err.Error())
		writeJSON(w, http.StatusInternalServerError, map[string]string{"msg": tr(lang, msgAuthDown)})
		return
	}
	// der Ausweis bleibt hier: gleich danach kommt der neue ohne Sperre (session_cookie.go)
	setSessionCookieKeepSaver(w, r, &http.Cookie{Value: token, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	dropForeignRemember(w, r, token)
	if err := h.pauseDevice(r, false); err != nil {
		componentLog("schoner").Warn().Err(err).Msg("entsperren: gemerktes gerät bleibt angehalten")
	}
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: out.User.ID, Path: "/", MaxAge: 86400, SameSite: http.SameSiteLaxMode})
	// Ausweis ohne Sperre: gleiches Gerät, gleicher Ablauf – der Schoner läuft weiter, wird aber nie länger.
	if raw, err := h.issueSaverPass(saverPass{Device: p.Device, Exp: p.Exp}); err == nil {
		setSaverPassCookie(w, r, raw, p.Exp)
	} else {
		componentLog("schoner").Warn().Err(err).Msg("entsperren: ausweis ohne sperre nicht ausgestellt")
		clearSaverPassCookie(w, r)
	}
	authLog(r, true, saverUnlockMethod, login, u.ID, name, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// saverRevokeLock zieht das Token, das beim Sperren galt (Fingerabdruck im Ausweis), noch einmal zurück – bis
// zum spätesten Ablauf, den es haben kann. Beim Sperren ist das schon geschehen (SaverStart); kam der Rückzug
// damals nicht in der Datenbank an (Spiegel, Datenbankfehler), wäre das alte Token am anderen Server nach dem
// Entsperren sonst eine zweite gültige Sitzung. Am Spiegel (nur lesen) und ohne Datenbank nur im Speicher.
func (h *Handler) saverRevokeLock(ctx context.Context, p saverPass) error {
	ttl := 24 * time.Hour
	if h.users != nil {
		ttl = max(ttl, h.users.TokenTTL())
	}
	exp := time.Now().Add(ttl)
	if h.db == nil || h.Mirror().On {
		h.sessRev.set(p.LockFP, true, exp, time.Now())
		return nil
	}
	if err := h.revokeSessionFP(ctx, p.LockFP, p.LockUser, exp); err != nil {
		return err
	}
	// die Sperre dieser Sitzung steht in der Datenbank (beide Server): mit dem Entsperren ist sie aufgehoben, und
	// saver_unlocked_at verhindert, dass ein verspäteter Start sie wieder setzt (L2)
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := h.db.Exec(cctx, `UPDATE session_revocations SET saver_lock_until = NULL, saver_unlocked_at = COALESCE(saver_unlocked_at, now())
		WHERE token_hash = $1`, p.LockFP)
	return err
}

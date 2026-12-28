package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"pdh/internal/core/users"
)

// Anmeldung am Terminal ohne Kartenleser: Karte + PIN, nur Karte oder Benutzer
// und Passwort. Wie /terminal/card nur aus Gerätesitzungen, nur JSON; die
// Fehlschläge zählen in dieselbe Bremse (cardFailLimit) wie unbekannte Karten.

const (
	msgLoginFailed  = "Anmeldung fehlgeschlagen"
	msgLoginTooMany = "Bitte kurz warten"
	loginMaxPIN     = 8   // Zeichen
	loginMaxCred    = 200 // Zeichen für Benutzer und Passwort
)

// loginKindAllowed: darf die Eingabeart am Terminal mit diesen Einstellungen genutzt werden?
// "none" sperrt alles; "password" ist zusätzlich über den Knopf erreichbar.
func loginKindAllowed(s terminalLoginSettings, kind string) bool {
	if s.ManualLogin == loginNone {
		return false
	}
	switch kind {
	case loginPassword:
		return s.PasswordButton || s.ManualLogin == loginPassword
	case loginCardPIN, loginCardOnly:
		return s.ManualLogin == kind
	}
	return false
}

func loginFieldLen(s string) int { return utf8.RuneCountInString(s) }

// TerminalLogin: POST /terminal/login
// {"kind":"card_pin","card":"…","pin":"…"} | {"kind":"card_only","card":"…"} |
// {"kind":"password","user":"…","password":"…"}
func (h *Handler) TerminalLogin(w http.ResponseWriter, r *http.Request) {
	term, ok := h.cardTerminalLocked(w, r)
	if !ok {
		return
	}
	if ct := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])); ct != "application/json" {
		cardFail(w, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, cardMaxBody)
	var in struct {
		Kind     string `json:"kind"`
		Card     string `json:"card"`
		PIN      string `json:"pin"`
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		cardFail(w, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}
	card := strings.TrimSpace(in.Card)
	user := strings.TrimSpace(in.User)
	valid := false
	switch in.Kind {
	case loginCardPIN:
		valid = loginFieldLen(card) >= 1 && loginFieldLen(card) <= cardMaxUID && in.PIN != "" && loginFieldLen(in.PIN) <= loginMaxPIN
	case loginCardOnly:
		valid = loginFieldLen(card) >= 1 && loginFieldLen(card) <= cardMaxUID
	case loginPassword:
		valid = loginFieldLen(user) >= 1 && loginFieldLen(user) <= loginMaxCred && in.Password != "" && loginFieldLen(in.Password) <= loginMaxCred
	}
	if !valid {
		cardFail(w, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}

	settings, err := h.terminalLoginSettings(r.Context(), term)
	if err != nil {
		componentLog("terminal").Error().Err(err).Msg("anmeldeeinstellungen laden")
		cardFail(w, http.StatusInternalServerError, "Daten nicht verfügbar")
		return
	}
	if !loginKindAllowed(settings, in.Kind) {
		http.Error(w, "Diese Anmeldeart ist an diesem Terminal nicht erlaubt.", http.StatusForbidden)
		return
	}
	key := "card:" + term
	if cardFailLimit.blocked(key, time.Now()) {
		cardFail(w, http.StatusTooManyRequests, msgLoginTooMany)
		return
	}

	var p *users.User
	login := ""
	if in.Kind == loginPassword {
		login = "Benutzer " + user
		// Dieselbe Prüfung mit Bremse wie überall (auth_check.go) – zusätzlich zur Grenze je Terminal.
		// Konto ohne Passwort und unbekannter Benutzer: nie, gleiche Dauer; die Antwort bleibt
		// in jedem Fall „Anmeldung fehlgeschlagen“. checkPassword hat Fehlversuche schon protokolliert.
		out := h.checkPassword(r, user, in.Password, "terminal-"+in.Kind)
		switch {
		case out.Blocked():
			cardFail(w, http.StatusTooManyRequests, terminalBlockedText(out, msgLoginTooMany))
			return
		case out.Down():
			cardFail(w, http.StatusInternalServerError, "Daten nicht verfügbar")
			return
		case !out.OK:
			cardFailLimit.fail(key, time.Now())
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": msgLoginFailed})
			return
		}
		p = out.User
		// Ein Kennwort allein reicht bei Konten mit zweitem Faktor nie: am Terminal mit Karte anmelden.
		if has, err := h.totpActive(r.Context(), p.ID); err != nil || has {
			authLog(r, false, "terminal-"+in.Kind, login, p.ID, "", "konto mit zwei-faktor: nur mit karte")
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": "Dieses Konto nutzt Zwei-Faktor. Bitte mit der Karte anmelden."})
			return
		}
	} else {
		login = "Karte " + maskUID(card)
		// Ort, Bremse je Absender und Nachschlagen in einer Prüfung (auth_check.go) – wie /terminal/card.
		// Unbekannt, inaktiv und Systembenutzer gelten gleich; checkCard hat Fehlschläge schon protokolliert.
		out := h.checkCard(r, card, "terminal-"+in.Kind)
		switch {
		case out.Place():
			cardFail(w, http.StatusForbidden, out.Msg) // msgCardPlace oder msgCardBroken
			return
		case out.Blocked():
			cardFail(w, http.StatusTooManyRequests, terminalBlockedText(out, msgLoginTooMany))
			return
		case out.Down():
			cardFail(w, http.StatusInternalServerError, "Daten nicht verfügbar")
			return
		case !out.OK:
			cardFailLimit.fail(key, time.Now())
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": msgLoginFailed})
			return
		}
		p = out.User
	}
	// Unbekannt, inaktiv und Systembenutzer gelten gleich.
	good := p != nil && p.Active && !p.IsSystemUser
	if good && in.Kind == loginCardPIN {
		good, err = h.checkTerminalPIN(r.Context(), p.ID, in.PIN, time.Now())
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("terminal-pin prüfen")
			cardFail(w, http.StatusInternalServerError, "Daten nicht verfügbar")
			return
		}
	}
	if !good {
		cardFailLimit.fail(key, time.Now())
		authLog(r, false, "terminal-"+in.Kind, login, "", "", "anmeldung fehlgeschlagen")
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": msgLoginFailed})
		return
	}
	if err := h.cardSessionStartVia(r.Context(), term, p.ID, in.Kind == loginPassword); err != nil {
		componentLog("terminal").Error().Err(err).Msg("kartensitzung starten")
		cardFail(w, http.StatusInternalServerError, "Daten nicht verfügbar")
		return
	}
	name := strings.TrimSpace(p.FirstName + " " + p.LastName)
	authLog(r, true, "terminal-"+in.Kind, login, p.ID, name, "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name})
}

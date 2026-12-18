package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Oeffnen aus dem Leitstand (/global) ohne bestehende Anmeldung.
//
// Wer am Leitstand einen Vorgang oder eine Anlage oeffnen will, scannt seine
// RFID-Karte. Der Server stellt dafuer eine KURZE Sitzung aus – keine
// dauerhafte Anmeldung:
//   - das Token laeuft nach der Override-Zeit ab (Rollen & Berechtigungen),
//   - die Cookies sind Browser-Sitzungs-Cookies (kein MaxAge),
//   - Inaktivitaet, „Zurück zum Leitstand“ oder ein erneuter Aufruf des
//     Leitstands beenden sie (Cookie pdh_board_visit markiert die Sitzung).
// Die Person arbeitet in dieser Zeit mit ihren eigenen Rechten.

const (
	boardVisitCookie     = "pdh_board_visit"
	boardVisitDefaultTTL = 15 * time.Minute
)

// boardVisitTTL: Dauer der Kurzsitzung = Override-Zeit, sonst 15 Minuten.
func (h *Handler) boardVisitTTL() time.Duration {
	if m := h.rbac.OverrideTimeoutMinutes(); m > 0 {
		return time.Duration(m) * time.Minute
	}
	return boardVisitDefaultTTL
}

// isBoardVisit: laeuft gerade eine Kurzsitzung aus dem Leitstand?
func isBoardVisit(r *http.Request) bool {
	c, err := r.Cookie(boardVisitCookie)
	return err == nil && c.Value != ""
}

// endBoardVisit loescht die Kurzsitzung samt Markierung (und den Ausweis des Bildschirmschoners, session_cookie.go).
func endBoardVisit(w http.ResponseWriter, r *http.Request) {
	endSessionCookies(w, r)
	http.SetCookie(w, &http.Cookie{Name: boardVisitCookie, Value: "", Path: "/", MaxAge: -1})
}

// GlobalDashboardOpen: POST /global/open {rfid_uid, next} → {url, name}
func (h *Handler) GlobalDashboardOpen(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignOrigin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var in struct {
		RFIDUID string `json:"rfid_uid"`
		Next    string `json:"next"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeGlobalBoardError(w, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}
	in.RFIDUID = strings.TrimSpace(in.RFIDUID)
	if in.RFIDUID == "" {
		writeGlobalBoardError(w, http.StatusUnauthorized, "Bitte RFID-Karte scannen")
		return
	}
	// Am Leitstand gilt „privat = Kartennetz“ nicht von selbst (board_security.go): erst die Ortsregel
	// des Leitstands, dann Ort, Bremse je Absender und Nachschlagen in einer Prüfung (auth_check.go);
	// Fehlschläge hat checkCard schon protokolliert.
	if ok, why := h.boardPlaceOK(r); !ok && why == msgBoardNoCardNets {
		writeGlobalBoardError(w, http.StatusUnauthorized, tr(h.requestLang(r), boardPlaceText(why)))
		return
	}
	out := h.checkCard(r, in.RFIDUID, "rfid-leitstand-oeffnen")
	switch {
	case out.Place():
		writeGlobalBoardError(w, http.StatusUnauthorized, out.Text(h.requestLang(r)))
		return
	case out.Blocked():
		writeGlobalBoardError(w, http.StatusTooManyRequests, out.Text(h.requestLang(r)))
		return
	case out.Down():
		writeGlobalBoardError(w, http.StatusServiceUnavailable, out.Text(h.requestLang(r)))
		return
	case !out.OK:
		writeGlobalBoardError(w, http.StatusUnauthorized, "RFID-Karte gehört keinem aktiven Mitarbeiter")
		return
	}
	actor := out.User
	token, err := h.issueSessionWith(actor, h.boardVisitTTL(), "card", out.Origin, map[string]interface{}{"board_visit": true})
	if err != nil {
		writeGlobalBoardError(w, http.StatusInternalServerError, "Öffnen fehlgeschlagen")
		return
	}
	// Sitzungs-Cookies ohne MaxAge: enden spaetestens mit dem Browser, das Token vorher
	setSessionCookie(w, r, &http.Cookie{Value: token, Path: "/", SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: "pdh_user_id", Value: actor.ID, Path: "/", SameSite: http.SameSiteLaxMode})
	http.SetCookie(w, &http.Cookie{Name: boardVisitCookie, Value: "1", Path: "/", SameSite: http.SameSiteLaxMode, HttpOnly: true})
	http.SetCookie(w, &http.Cookie{Name: "pdh_return_token", Value: "", Path: "/", MaxAge: -1})
	name := strings.TrimSpace(actor.FirstName + " " + actor.LastName)
	authLog(r, true, "rfid-leitstand-oeffnen", "Karte "+maskUID(in.RFIDUID), actor.ID, name, "")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": loginNext(in.Next), "name": name})
}

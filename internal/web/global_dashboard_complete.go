package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	coreusers "pdh/internal/core/users"
	"pdh/pkg/database"
)

// Fertigmeldung aus dem Leitstand (/global) ueber den Abschluss-Assistenten.
//
// Der Leitstand ist ohne Anmeldung offen; wer dort "Fertig" tippt, scannt
// zuerst seine RFID-Karte. Der Server prueft die Person wie bei den anderen
// Leitstand-Aktionen und stellt ein kurzlebiges Token aus, das NUR fuer
// diesen einen Vorgang gilt:
//   - /complete/{type}/{id} (Assistent: Daten laden, abschliessen),
//   - Material dieses Vorgangs (/api/v1/…/{id}/pending-parts) und dessen Auswahl
//     (/api/v1/material/{type}/{id}, record_material.go) – nicht die Listen der Teile und Lagerorte.
// Damit laeuft der normale Assistent im Namen und mit den Rechten der Person
// mit der Karte – sonst nichts. Das Token liegt nur im Speicher der Seite.

const (
	boardCompleteScope = "board-complete"
	boardCompleteTTL   = 20 * time.Minute
)

type boardCompleteKey struct{}

// boardCompleteFrom: Fertigmeldung ueber den Leitstand (Token statt Sitzung)?
func boardCompleteFrom(ctx context.Context) bool {
	v, _ := ctx.Value(boardCompleteKey{}).(bool)
	return v
}

// GlobalDashboardCompleteStart: POST /global/complete-start {type, id, user_id | rfid_uid}
func (h *Handler) GlobalDashboardCompleteStart(w http.ResponseWriter, r *http.Request) {
	if h.refuseForeignOrigin(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	var in struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		RFIDUID string `json:"rfid_uid"`
		UserID  string `json:"user_id"` // Auswahl statt Karte (global_dashboard_actor.go)
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeGlobalBoardError(w, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}
	in.ID, in.RFIDUID = strings.TrimSpace(in.ID), strings.TrimSpace(in.RFIDUID)
	if _, ok := completionKinds[in.Type]; !ok || !globalBoardTypeAllowed(in.Type) || !uuidInPathRe.MatchString(in.ID) || len(in.ID) != 36 {
		writeGlobalBoardError(w, http.StatusBadRequest, "Unbekannter Vorgang")
		return
	}
	actor, how, err := h.boardActor(r, in.UserID, in.RFIDUID)
	if err != nil {
		// Karte unbekannt, gesperrt oder nicht berechtigt: boardActor/checkCard haben protokolliert.
		writeGlobalBoardError(w, http.StatusUnauthorized, database.UserError(err).Error())
		return
	}
	if !h.globalBoardRecordActive(r, in.Type, in.ID) {
		writeGlobalBoardError(w, http.StatusConflict, "Der Vorgang ist nicht mehr offen")
		return
	}
	if !h.boardMayAct(r.Context(), actor, in.Type, in.ID, "complete") {
		authLog(r, false, "leitstand-fertig", in.Type, actor.ID, strings.TrimSpace(actor.FirstName+" "+actor.LastName), "kein recht am vorgang")
		writeGlobalBoardError(w, http.StatusForbidden, tr(h.requestLang(r), msgBoardNoRight))
		return
	}
	token, err := h.users.IssueToken(actor, boardCompleteTTL, map[string]interface{}{"scope": boardCompleteScope, "ref": in.Type + ":" + in.ID,
		"picked": how == "Auswahl"}) // nur gewählt: eigene Zeiten bleiben verborgen (completionTimeDay)
	if err != nil {
		writeGlobalBoardError(w, http.StatusInternalServerError, "Fertigmeldung konnte nicht gestartet werden")
		return
	}
	name := strings.TrimSpace(actor.FirstName + " " + actor.LastName)
	switch how {
	case "Karte":
		authLog(r, true, "rfid-leitstand-fertig", "Karte "+maskUID(in.RFIDUID), actor.ID, name, "")
	case "Anmeldung":
		authLog(r, true, "anmeldung-leitstand-fertig", "Angemeldet am Leitstand", actor.ID, name, "")
	default:
		authLog(r, true, "auswahl-leitstand-fertig", "Auswahl am Leitstand", actor.ID, name, "")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]string{"token": token, "name": name})
}

// boardCompleteSub: Benutzer-ID eines gueltigen Leitstand-Tokens, sofern die Anfrage genau den
// freigegebenen Vorgang betrifft (/complete/{type}/{id}); "" sonst. Nur das Token, ohne den
// Benutzer zu laden (auch fuer requestActor).
func (h *Handler) boardCompleteSub(r *http.Request) string {
	claims := h.boardCompleteClaims(r)
	if claims == nil {
		return ""
	}
	sub, _ := claims["sub"].(string)
	return sub
}

// boardCompleteClaims: Claims eines gueltigen Leitstand-Tokens (auch das Terminal stellt solche aus,
// terminal_vorgaenge.go), sofern die Anfrage genau den freigegebenen Vorgang betrifft; sonst nil.
func (h *Handler) boardCompleteClaims(r *http.Request) jwt.MapClaims {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return nil
	}
	token, err := jwt.Parse(strings.TrimPrefix(auth, "Bearer "), func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unerwartete signaturmethode")
		}
		return []byte(h.jwtSecret), nil
	})
	if err != nil || !token.Valid {
		return nil
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || claims["scope"] != boardCompleteScope {
		return nil
	}
	ref, _ := claims["ref"].(string)
	typ, id, ok := strings.Cut(ref, ":")
	// der Vorgang selbst und seine Unterpfade (Checklistenpunkte, Fotos, Unterbrechen)
	base := "/complete/" + typ + "/" + id
	// dazu die Meldungen dieses Vorgangs (Lesebereich: lesen, ergänzen, weitere laden)
	feed := "/work/" + typ + "/" + id + "/feed"
	if only, _ := claims["only"].(string); only != "" && r.URL.Path != base+"/"+only { // nur „Unterbrechen“ (terminal_rundgang.go)
		return nil
	}
	day := r.Method == http.MethodGet && r.URL.Path == base+"/time-day" // Vorschau zu Überschneidungen (CompletionTimeDayWeb)
	if !ok || (r.URL.Path != base && !strings.HasPrefix(r.URL.Path, base+"/steps/") && r.URL.Path != feed && !day && r.URL.Path != base+"/pause") {
		return nil
	}
	// Token eines Terminals (Vorgaenge): nur an dessen Geraetesitzung (und Kartenperson), einmalig
	if tv, _ := claims["tv"].(string); tv != "" && !h.terminalTokenValid(r, claims) {
		return nil
	}
	return claims
}

// boardTokenEnded: Die Anfrage des Assistenten trägt ein echtes Token für eine Fertigmeldung, das nicht (mehr) gilt –
// abgelaufen, verbraucht oder die Karte ist abgemeldet. Sie läuft dann nie unter der Sitzung des Geräts weiter,
// sondern bekommt 401; der Assistent holt am Terminal ein neues Token und behält die Eingaben.
func (h *Handler) boardTokenEnded(r *http.Request) bool {
	raw, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if !ok || !strings.HasPrefix(r.URL.Path, "/complete/") {
		return false
	}
	token, err := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}), jwt.WithoutClaimsValidation()).Parse(raw,
		func(*jwt.Token) (interface{}, error) { return []byte(h.jwtSecret), nil })
	if err != nil || !token.Valid {
		return false
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	return ok && claims["scope"] == boardCompleteScope
}

// boardCompleteUser: Person hinter einem gueltigen Leitstand-Token, sofern
// die Anfrage genau den freigegebenen Vorgang betrifft (/complete/{type}/{id}).
func (h *Handler) boardCompleteUser(r *http.Request) *coreusers.User {
	sub := h.boardCompleteSub(r)
	if sub == "" {
		return nil
	}
	tfaLimit(r.Context(), sub) // Karte am Leitstand (twofa.go)
	u, err := h.userByID(r.Context(), sub)
	if err != nil || u == nil || !u.Active {
		return nil
	}
	if u.TokenStale(h.boardCompleteIAT(r)) { // Kennwort, Rolle oder Sperre nach der Ausstellung geändert (Migration 404)
		return nil
	}
	return u
}

// boardCompleteIAT: Ausstellungszeit (Unix-Sekunden) des Leitstand-Tokens der Anfrage; 0 = keins oder ohne Angabe.
func (h *Handler) boardCompleteIAT(r *http.Request) int64 {
	claims := h.boardCompleteClaims(r)
	if claims == nil {
		return 0
	}
	iat, _ := claims["iat"].(float64)
	return int64(iat)
}

// logBoardCompletion: abgeschlossene Fertigmeldung wie die anderen
// Leitstand-Aktionen protokollieren und (falls eingerichtet) nach Teams melden.
func (h *Handler) logBoardCompletion(ctx context.Context, refType, id, comment, actorID string) {
	if len([]rune(comment)) > 1000 {
		comment = string([]rune(comment)[:1000])
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO global_dashboard_actions (ref_type, ref_id, action, comment, action_user_id)
		VALUES ($1, $2::uuid, 'done', $3, $4::uuid)`, refType, id, comment, actorID); err != nil {
		componentLog("leitstand").Warn().Err(err).Str("ref", refType+":"+id).Msg("fertigmeldung nicht protokolliert")
	}
	go h.notifyMicrosoftTeamsBoardAction(GlobalBoardActionInput{Type: refType, ID: id, Action: "done", Comment: comment}, nil)
}

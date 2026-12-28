package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	coreusers "pdh/internal/core/users"
	"pdh/pkg/appsettings"
	"pdh/pkg/database"
)

// Wer am Leitstand handelt (Annehmen, Verwerfen, Fertigmeldung starten):
// eine Person aus Instandhaltung oder IT – aus der Liste gewaehlt oder per
// RFID-Karte. Die Auswahl ist ohne Nachweis; mit KeyBoardPickTerminalOnly
// zeigt nur ein angemeldetes Terminal (Systembenutzer) die Liste, an allen
// anderen Geraeten bleibt die Karte Pflicht.

// KeyBoardPickTerminalOnly: 1 = Personenauswahl nur am Terminal, 0 = ueberall (Standard).
const KeyBoardPickTerminalOnly = "global_board_pick_terminal_only"

func (h *Handler) boardPickTerminalOnly(ctx context.Context) bool {
	return h.db != nil && appsettings.GetInt(ctx, h.db, KeyBoardPickTerminalOnly, 0) == 1
}

// boardPickAllowed: darf an diesem Geraet aus der Liste gewaehlt werden? Nur mit der Firmeneinstellung
// security.board_pick_without_card (Vorgabe aus, board_security.go) und nur an den Stellen, an denen auch
// Karten erlaubt sind (cardPlaceOK): von ausserhalb kein Nachweis, also auch keine Liste.
func (h *Handler) boardPickAllowed(r *http.Request) bool {
	if !h.boardPickWithoutCardAllowed(r.Context()) {
		return false
	}
	if ok, _ := h.cardPlaceOK(r); !ok {
		return false
	}
	if !h.boardPickTerminalOnly(r.Context()) {
		return true
	}
	u := h.sessionUser(r)
	return u != nil && u.IsSystemUser
}

// boardActorEligible: aktive Person aus Instandhaltung/IT, kein Systemkonto, kein Betrachter.
func boardActorEligible(u *coreusers.User) bool {
	return u != nil && u.Active && !u.IsSystemUser && u.Role.Base() != coreusers.RoleViewer && isGlobalBoardDepartment(u.Department)
}

// boardActors: Auswahlliste (Instandhaltung und IT).
func (h *Handler) boardActors(ctx context.Context) []UserOption {
	out := make([]UserOption, 0)
	rows, err := h.db.Query(ctx, `SELECT id::text, first_name, last_name, COALESCE(department, '') FROM users
		WHERE active = true AND is_system_user = false AND role::text <> $1 ORDER BY last_name, first_name`, string(coreusers.RoleViewer))
	if err != nil {
		componentLog("leitstand").Warn().Err(err).Msg("instandhaltung laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, first, last, dept string
		if rows.Scan(&id, &first, &last, &dept) == nil && isGlobalBoardDepartment(dept) {
			out = append(out, UserOption{ID: id, Name: strings.TrimSpace(first + " " + last)})
		}
	}
	return out
}

// boardSelf: Von dieser Stelle sind Karte und Auswahl nicht erlaubt (cardPlaceOK). Handeln darf
// dann nur die angemeldete Person selbst, wenn sie zu Instandhaltung oder IT gehört.
func (h *Handler) boardSelf(r *http.Request) *coreusers.User {
	if u := h.sessionUser(r); boardActorEligible(u) {
		return u
	}
	return nil
}

// boardActor ermittelt die handelnde Person; how = "Auswahl", "Karte" oder "Anmeldung" (Protokoll).
// Nur an erlaubten Stellen gelten Auswahl und Karte; sonst handelt die angemeldete Person selbst.
func (h *Handler) boardActor(r *http.Request, userID, rfidUID string) (actor *coreusers.User, how string, err error) {
	userID, rfidUID = strings.TrimSpace(userID), strings.TrimSpace(rfidUID)
	lang := h.requestLang(r)
	self := h.boardSelf(r) // angemeldet oder Kurzsitzung: die Person im Token
	if ok, why := h.boardPlaceOK(r); !ok {
		if self != nil {
			return self, "Anmeldung", nil
		}
		return nil, "", errors.New(tr(lang, boardPlaceText(why)))
	}
	// Reihenfolge der Nachweise: Karte, dann (nur mit Rückfall-Einstellung) Auswahl, dann die Sitzung.
	if rfidUID != "" {
		userID = ""
	} else if userID != "" && self != nil && !h.boardPickAllowed(r) {
		userID = "" // Auswahl nicht erlaubt, aber angemeldet: die Person handelt selbst
	}
	if userID == "" && rfidUID == "" && self != nil {
		return self, "Anmeldung", nil
	}
	switch {
	case userID != "":
		if !h.boardPickAllowed(r) {
			return nil, "", errors.New(tr(lang, "Die Personenauswahl ist ausgeschaltet – bitte RFID-Karte scannen oder anmelden"))
		}
		tfaLimit(r.Context(), userID) // nur gewählt, nicht angemeldet (twofa.go)
		u, e := h.userByID(r.Context(), userID)
		if e != nil && !isNoRows(e) {
			// Fehler der Datenbank: allgemeiner Satz für die Person, Ursache ins Protokoll.
			componentLog("leitstand").Error().Err(e).Msg("person nachschlagen")
			return nil, "", errors.New(tr(lang, database.GeneralText))
		}
		if e != nil || !boardActorEligible(u) {
			return nil, "", errors.New(tr(lang, "Bitte eine Person aus Instandhaltung oder IT auswählen"))
		}
		return u, "Auswahl", nil
	case rfidUID != "":
		// Ort, Bremse und Nachschlagen in einer Prüfung (auth_check.go); Fehlschläge dort protokolliert.
		out := h.checkCard(r, rfidUID, "rfid-leitstand")
		if out.Place() || out.Blocked() || out.Down() {
			return nil, "", errors.New(out.Text(lang))
		}
		if !out.OK || !boardActorEligible(out.User) {
			if out.OK { // gültige Karte, aber nicht Instandhaltung/IT
				authLog(r, false, "rfid-leitstand", "Karte "+maskUID(rfidUID), out.User.ID, strings.TrimSpace(out.User.FirstName+" "+out.User.LastName), "karte nicht berechtigt")
			}
			return nil, "", errors.New(tr(lang, "RFID-Karte gehört keinem aktiven Mitarbeiter aus Instandhaltung oder IT"))
		}
		return out.User, "Karte", nil
	}
	if h.boardPickAllowed(r) {
		return nil, "", errors.New(tr(lang, "Bitte auswählen, wer die Aktion ausführt"))
	}
	return nil, "", errors.New(tr(lang, "Bitte RFID-Karte zur Bestätigung scannen"))
}

// BoardPickSettingsWeb: POST /core/settings/board-pick (terminal_only=on) – Core-Einstellungen.
func (h *Handler) BoardPickSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permManageRoles) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	v, msg := "0", "Leitstand: Personenauswahl an allen Geräten ohne Karte"
	if r.FormValue("terminal_only") == "on" {
		v, msg = "1", "Leitstand: Personenauswahl nur am Terminal – sonst RFID-Karte"
	}
	if err := h.setUpdateSetting(r.Context(), KeyBoardPickTerminalOnly, v); err != nil {
		http.Error(w, "Einstellung konnte nicht gespeichert werden", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=leitstand&notice="+url.QueryEscape(msg)), http.StatusSeeOther)
}

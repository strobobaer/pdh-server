package web

import (
	"context"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// Sicherheitspaket 2 (Leitstand): Aktionen und Anlegen brauchen einen Nachweis der Person
// (Sitzung, Kurzsitzung oder Karte), jede Aktion prüft Recht, Abteilung, Bau-Sperre und Sicht am
// Vorgang; die öffentliche Tafel zeigt Gästen nur das Nötigste und von außen gar nichts.
//
// Einstellungen (app_settings, firmenweit, Vorgabe sicher). Eine Oberfläche dafür folgt unter
// Verwaltung → Server → Security; bis dahin nur per Datenbank.
const (
	// KeyBoardPickWithoutCard: 1 = die alte Personenauswahl ohne Karte am Leitstand und „privat =
	// Kartennetz“ gelten wieder (Rückfall für bestehende Wandbildschirme). Wirkt nie von außen.
	KeyBoardPickWithoutCard = "security.board_pick_without_card"
	// KeyBoardPublic: 0 = auch im Firmennetz sieht ein Gast die Tafel nicht. Vorgabe 1.
	KeyBoardPublic = "security.board_public"
	// KeyBoardPublicOutside: 1 = auch von außen sieht ein Gast die gekürzte Tafel. Vorgabe 0.
	KeyBoardPublicOutside = "security.board_public_outside"
)

const (
	// msgBoardNoCardNets: am Leitstand gilt „privat = Kartennetz“ nicht mehr von selbst.
	msgBoardNoCardNets = "Am Leitstand ist die Karte nur in freigegebenen Kartennetzen oder an gekoppelten Terminals möglich – bitte anmelden."
	// msgBoardLogin: die Tafel ist für Gäste von hier nicht sichtbar.
	msgBoardLogin = "Die Tafel ist ohne Anmeldung von hier nicht sichtbar – bitte anmelden."
	// msgBoardNoRight: die Person darf diese Aktion an diesem Vorgang nicht ausführen.
	msgBoardNoRight = "Dafür fehlt das Recht an diesem Vorgang."
)

// boardPickWithoutCardAllowed: ist die alte Auswahl ohne Karte per Firmeneinstellung wieder erlaubt?
// Ohne Datenbank oder Einstellung: nein (sicher).
func (h *Handler) boardPickWithoutCardAllowed(ctx context.Context) bool {
	if h.boardPickFn != nil { // nur Tests
		return h.boardPickFn(ctx)
	}
	return h.boardSwitch(ctx, KeyBoardPickWithoutCard, false)
}

// boardSwitch liest einen Schalter aus app_settings: "on"/"1" = an, "off"/"0" = aus (die Seite
// Verwaltung → Server → Security schreibt on/off), fehlt der Wert oder ist er unlesbar, gilt def.
func (h *Handler) boardSwitch(ctx context.Context, key string, def bool) bool {
	if h.db == nil {
		return def
	}
	var v string
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&v); err != nil {
		return def
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "1", "true":
		return true
	case "off", "0", "false":
		return false
	}
	return def
}

// boardPlaceRule: darf am Leitstand mit Karte gehandelt werden? Wie cardPlaceRule, aber ohne
// ausdrücklich gewählte Kartennetze gilt „privat“ nicht mehr als Kartennetz – außer an einem
// gekoppelten Terminal oder mit dem Rückfall (legacy).
func boardPlaceRule(cfg authNetConfig, o requestOrigin, paired, legacy bool) (bool, string) {
	ok, why := cardPlaceRule(cfg, o, paired)
	if !ok || legacy || paired || cfg.AnyCards() {
		return ok, why
	}
	return false, msgBoardNoCardNets
}

// boardPlaceOK: Ort für Karte und Auswahl am Leitstand (Text im Fehlerfall).
func (h *Handler) boardPlaceOK(r *http.Request) (bool, string) {
	return boardPlaceRule(h.authNets(r.Context()), h.requestOrigin(r), h.pairedTerminal(r), h.boardPickWithoutCardAllowed(r.Context()))
}

// boardGuestMode: was sieht eine Anfrage ohne Anmeldung auf der Tafel? "full" gibt es hier nicht –
// Angemeldete werden vorher abgefangen. "guest" = gekürzt, "none" = nichts.
func (h *Handler) boardGuestMode(r *http.Request) string {
	if h.db == nil {
		return "guest"
	}
	ctx := r.Context()
	o := h.requestOrigin(r)
	switch {
	case o.Inside:
		if h.boardSwitch(ctx, KeyBoardPublic, true) {
			return "guest"
		}
	default:
		if h.boardSwitch(ctx, KeyBoardPublicOutside, false) {
			return "guest"
		}
	}
	return "none"
}

// boardGuestGate: Zwischenschicht für die öffentlichen Lesewege der Tafel (Kalender, Schichtplan,
// „Neu“): ohne Anmeldung nur dort, wo die Tafel für Gäste sichtbar ist.
func (h *Handler) boardGuestGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.sessionUser(r) == nil && h.boardGuestMode(r) == "none" {
			http.Error(w, tr(h.requestLang(r), msgBoardLogin), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// boardMayAct: darf die Person diese Aktion an diesem Vorgang ausführen? Sicht (Abteilung und
// Bau-Sperre) und Recht am einzelnen Vorgang; Beteiligte dürfen annehmen, warten und fertigmelden
// auch ohne das Recht (wie im Abschluss-Assistenten). Verwerfen braucht zusätzlich „Leitstand
// verwalten“ (wie der Knopf). Jeder Fehler heißt nein.
func (h *Handler) boardMayAct(ctx context.Context, actor *users.User, kind, id, action string) bool {
	if h.db == nil || h.rbac == nil || actor == nil || actor.ID == "" {
		return false
	}
	module := refAlias(kind)
	perms, ok := recordPerms[module]
	if !ok {
		return false
	}
	// Die Person (Karte, Auswahl oder Anmeldung) handelt selbst: die Stammabteilung eines Administrators gilt, nie mit
	// Freigabe – auch nicht, wenn gleichzeitig eine Cookie-Sitzung derselben Person besteht (Freigaben gibt es nur in der
	// Oberfläche, nicht am Leitstand).
	ctx = withAdminActorWay(ctx, actor.ID, "", adminWayCard, "")
	uid, role := actor.ID, string(actor.Role)
	if !h.boardSees(ctx, uid, role, module, id) {
		return false
	}
	if action == "complete" {
		// Fertigmeldung starten: Sicht, Abteilung und Bau-Sperre gelten. Das Recht selbst wird erst im
		// Abschluss-Assistenten geprüft (bewusste Ausnahme: Beteiligte und Instandhaltung/IT melden dort
		// auch ohne das Recht fertig).
		return true
	}
	check, _, err := h.recordPermCheck(ctx, uid, role, module, id)
	if err != nil {
		return false
	}
	involved := h.recordInvolved(ctx, uid, module, id)
	if involved && h.gateSubject(uid, role) && h.adminHomeRecordBlocked(ctx, uid, role, module, id) {
		involved = false // Beteiligt-Sein gilt erst innerhalb der Abteilungsgrenze
	}
	switch action {
	case "accept", "wait", "start":
		return check(perms[0]) || involved
	case "done":
		return check(perms[1]) || involved
	case "discard":
		return check(perms[0]) && h.rbac.HasPermissionForUser(uid, role, "leitstand.manage")
	}
	return false
}

// boardSees: sieht die Person den Vorgang (Abteilungsgrenze der Rolle und Bau-Sperre)? Ohne das
// Ansichtsrecht (view_scope.go): Der Leitstand bleibt, wie er ist (Ansichtsrechte-Entwurf,
// Nicht-Ziel); ob die Person handeln darf, entscheidet ihr Recht bzw. ihre Beteiligung.
func (h *Handler) boardSees(ctx context.Context, uid, role, module, id string) bool {
	if h.recordLocked(ctx, uid, role, module, id) {
		return false
	}
	sc, err := h.roleScopeForErr(ctx, uid, role)
	if err != nil {
		return false // im Zweifel nein
	}
	if sc != nil && !h.allowedIDsFor(ctx, sc, module).OK(id) {
		return false
	}
	return true
}

// boardAssigneeOK: darf der Vorgang an diese Person gehen? Aktives Konto (kein Systemkonto), das den
// Vorgang selbst sehen darf – also gleiche Abteilung wie die Regeln der Art.
func (h *Handler) boardAssigneeOK(ctx context.Context, targetID, kind, id string) bool {
	u, err := h.userByID(ctx, strings.TrimSpace(targetID))
	if err != nil || u == nil || !u.Active || u.IsSystemUser {
		return false
	}
	return h.boardSees(ctx, u.ID, string(u.Role), refAlias(kind), id)
}

// boardCreator: wer legt am Leitstand an? Immer eine Person mit Nachweis: die Karte (an erlaubten
// Orten), sonst die Person im Token (Sitzung, Kurzsitzung), sonst – nur mit der Rückfall-Einstellung –
// die Auswahl. Gibt bei einem Fehler Status und Text zurück.
func (h *Handler) boardCreator(r *http.Request, rfidUID, pickID string) (*users.User, int, string) {
	lang := h.requestLang(r)
	rfidUID, pickID = strings.TrimSpace(rfidUID), strings.TrimSpace(pickID)
	placeOK, why := h.boardPlaceOK(r)
	if placeOK && rfidUID != "" {
		out := h.checkCard(r, rfidUID, "rfid-leitstand-melden")
		switch {
		case out.Place() || out.Down():
			return nil, http.StatusUnauthorized, out.Text(lang)
		case out.Blocked():
			return nil, http.StatusTooManyRequests, out.Text(lang)
		case !out.OK || out.User == nil || !out.User.Active || out.User.IsSystemUser:
			return nil, http.StatusUnauthorized, tr(lang, "RFID-Karte gehört keinem aktiven Mitarbeiter")
		}
		return out.User, 0, ""
	}
	if u := h.sessionUser(r); u != nil && u.Active && !u.IsSystemUser {
		return u, 0, ""
	}
	if pickID != "" && h.boardPickAllowed(r) {
		tfaLimit(r.Context(), pickID) // nur gewählt, nicht angemeldet (twofa.go)
		if u, err := h.userByID(r.Context(), pickID); err == nil && u != nil && u.Active && !u.IsSystemUser {
			return u, 0, ""
		}
		return nil, http.StatusBadRequest, tr(lang, "Unbekannte/r Ersteller/in")
	}
	if !placeOK {
		return nil, http.StatusUnauthorized, tr(lang, boardPlaceText(why))
	}
	return nil, http.StatusUnauthorized, tr(lang, "Bitte RFID-Karte zur Bestätigung scannen")
}

// Grenzen für das Anlegen am Leitstand (wie beim Gast-Feed, feed_guest.go).
var (
	boardCreateMinute = newFeedLimiter(10, time.Minute) // je Absender
	boardCreateHourly = newFeedLimiter(30, time.Hour)   // je meldende Person (Benutzer-ID)
	boardCreateAll    = newFeedLimiter(100, time.Hour)  // alle zusammen, nur für Wege ohne Sitzung/Karte
)

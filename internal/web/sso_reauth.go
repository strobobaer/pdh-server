package web

// Bestätigung für Änderungen an der eigenen Anmeldung (Sicherheitsprüfung Punkt 1): Konto mit einem SSO-Anbieter
// verbinden oder die Verbindung lösen, eine Kennung vormerken und ein erstes Kennwort festlegen gehen nur
//   - aus einer frischen Sitzung: höchstens ssoFreshWindow alt und mit Kennwort oder per SSO angemeldet, oder
//   - nach erneuter Eingabe des Kennworts.
// Nie aus einer Kurzsitzung (Leitstand, Override, PDH am Terminal), einer Gerätesitzung, einer Kartenanmeldung,
// einem gemerkten Gerät („Angemeldet bleiben“), dem Start aus Nextcloud oder über einem Systembenutzer.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/users"
)

// ssoFreshWindow: so lange nach der Anmeldung gilt eine Sitzung als frisch.
const ssoFreshWindow = 10 * time.Minute

// ssoExpectedTTLSQL: so lange gilt eine Vormerkung (sso_expected), danach wird sie nicht mehr verbraucht.
const ssoExpectedTTLSQL = "30 days"

// ssoReauthMethod: Verfahren im Anmeldeprotokoll für die Bestätigung mit Kennwort.
const ssoReauthMethod = "sso-bestaetigen"

// msgFreshLogin: ein erstes Kennwort nur aus einer frischen Sitzung.
const msgFreshLogin = "Bitte melde dich zuerst neu an (mit Kennwort oder per SSO) und lege das Kennwort innerhalb von 10 Minuten fest."

// freshLogin: Ist die Sitzung der Anfrage eine frische, volle Sitzung der Person u, angemeldet mit Kennwort oder per SSO?
func (h *Handler) freshLogin(r *http.Request, u *users.User) bool {
	if u == nil || u.ID == "" || u.IsSystemUser || h.jwtSecret == "" {
		return false
	}
	if c, err := r.Cookie("pdh_return_token"); err == nil && c.Value != "" {
		return false // Person über einem Systembenutzer (Override am Terminal oder Leitstand)
	}
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return false
	}
	s := h.parseSessionToken(c.Value)
	if s.problem != "" || s.sub != u.ID || s.device != "" || s.tsess != "" || s.override || s.boardVisit {
		return false
	}
	switch {
	case s.amr == "pwd":
	case s.amr == "sso" && s.sso != "" && s.sso != "nextcloud":
	default:
		return false // Karte, gemerktes Gerät, Start aus Nextcloud, ältere Tokens ohne Angabe
	}
	if h.sessionTokenRevoked(r.Context(), c.Value) {
		return false
	}
	now := h.authNow()
	// Maßgeblich ist die ursprüngliche Anmeldung (auth_at), nicht die Ausstellung eines Ersatztokens
	// (keepOwnSession): so macht „Alle Anmeldungen beenden“ aus einer alten Sitzung keine frische.
	at := s.iat
	if s.authAt > 0 {
		at = s.authAt
	}
	iat := time.Unix(at, 0)
	return at > 0 && !iat.After(now.Add(time.Minute)) && now.Sub(iat) <= ssoFreshWindow
}

// ssoReauth: frische Sitzung oder richtiges Kennwort im Formularfeld „reauth_password“. Das Kennwort geht durch
// dieselbe Prüfung wie die Anmeldung (Bremse, „Nur SSO“: ohne Ausnahme zählt es nicht).
func (h *Handler) ssoReauth(r *http.Request, u *users.User) bool {
	if h.freshLogin(r, u) {
		return true
	}
	pw := r.FormValue("reauth_password")
	if pw == "" || u == nil {
		return false
	}
	out := h.checkPersonPassword(r, u, pw, "sso-bestaetigen", nil) // = ssoReauthMethod (Wächter liest die Zeichenkette)
	if out.OK {
		authLog(r, true, ssoReauthMethod, "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
	}
	return out.OK
}

// ssoNotifyPerson: Hinweis an die Person über eine Änderung ihrer Anmeldung (Direktnachricht und E-Mail).
func (h *Handler) ssoNotifyPerson(ctx context.Context, uid, body string) {
	if h.ssoPersonNoticeFn != nil {
		h.ssoPersonNoticeFn(uid, body)
		return
	}
	if h.db == nil || uid == "" {
		return
	}
	go func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		h.systemNotify(c, []string{uid}, body)
	}()
}

// ssoActorName: Name der handelnden Person für Hinweise.
func ssoActorName(u *users.User) string {
	if u == nil {
		return "unbekannt"
	}
	return firstNonEmpty(strings.TrimSpace(u.FirstName+" "+u.LastName), u.Username)
}

// ssoNoticeBound / ssoNoticeUnbound: Texte der Hinweise.
func ssoNoticeBound(label string) string {
	return fmt.Sprintf("Dein PDH-Konto wurde mit der Anmeldung per „%s“ verbunden (%s). Warst du das nicht, melde dich bitte sofort bei der IT.",
		label, time.Now().Format("02.01.2006 15:04"))
}

func ssoNoticeUnbound(label, by string) string {
	return fmt.Sprintf("Die Anmeldung per „%s“ wurde von deinem PDH-Konto gelöst (durch %s, %s). Warst du das nicht, melde dich bitte sofort bei der IT.",
		label, by, time.Now().Format("02.01.2006 15:04"))
}

// ssoExpectedCreatorProblem: Darf die Person, die eine Kennung vorgemerkt hat, das beim Verbrauch noch? Sie muss aktiv
// sein, „Anmeldung per SSO einrichten“ überall haben und im Rang über dem Konto stehen (das eigene Konto ausgenommen).
// "" = in Ordnung, sonst der Grund fürs Protokoll. Im Zweifel (Lesefehler) gilt die Vormerkung nicht.
func (h *Handler) ssoExpectedCreatorProblem(ctx context.Context, creatorID, targetID string) string {
	if creatorID == "" {
		return "ersteller unbekannt"
	}
	if h.rbac == nil || h.users == nil {
		return "rechte nicht prüfbar"
	}
	creator, err := h.users.GetByID(ctx, creatorID)
	if err != nil || creator == nil {
		return "ersteller nicht lesbar"
	}
	if !creator.Active || creator.IsSystemUser {
		return "ersteller inaktiv"
	}
	if all, _ := h.rbac.Scope(creator.ID, string(creator.Role), permSSO); !all {
		return "ersteller ohne recht system.sso"
	}
	if creatorID == targetID {
		return ""
	}
	target, err := h.users.GetByID(ctx, targetID)
	if err != nil || target == nil {
		return "konto nicht lesbar"
	}
	if !h.rbac.Outranks(string(creator.Role), string(target.Role)) {
		return "ersteller ohne höheren rang"
	}
	return ""
}

// ssoMayActOn: Rangprüfung wie mayManageAccount für Ausnahmen und fremde Bindungen – das eigene Konto oder ein
// Konto mit niedrigerem Rang.
func (h *Handler) ssoMayActOn(r *http.Request, target *users.User) bool {
	if target == nil {
		return false
	}
	if getUser(r).ID == target.ID {
		return true
	}
	return h.rbac != nil && h.outranksRole(r, string(target.Role))
}

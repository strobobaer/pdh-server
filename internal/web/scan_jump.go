package web

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Fertigmelden mit Anmeldesprung (Entwurf 2026-12-21-anlagen-scan-design, Teil B, 0.82.308).
//
//	Easy-Seite /e/<anlage>, Knopf „Fertigmelden“ → /login?next=/a/<anlage>?fertig=<art>:<vorgang>
//	→ nach der Anmeldung öffnet /a/<anlage> den Abschluss-Assistenten für genau diesen Vorgang (Kommentarentwurf
//	  aus dem Browser, nie vom Server gespeichert)
//	→ Nach dem Fertigmelden: Knopf „Abmelden“ und automatische Abmeldung nach X Minuten (Einstellung).
//
// Zwei Merker in Cookies (nur diese Sitzung, nie ein Recht): pdh_jump = die Sitzung wurde über diesen Sprung
// begonnen, pdh_jump_until = Zeitpunkt (Unix-Sekunden) der Abmeldung, gesetzt nach dem Fertigmelden. Wer sie
// löscht, schadet nur sich selbst: sie schränken ein, sie erweitern nichts. Auf Sitzungen mit pdh_jump gilt
// beim Fertigmelden die strengere Regel (scanMayFinish).

const (
	scanJumpCookie      = "pdh_jump"
	scanJumpUntilCookie = "pdh_jump_until"

	// KeyScanJumpLogoutMin: Minuten nach dem Fertigmelden bis zur automatischen Abmeldung (Vorgabe 2).
	KeyScanJumpLogoutMin  = "scan.jump_logout_min"
	scanJumpLogoutDefault = 2
	scanJumpLogoutMax     = 60

	msgScanFinishDenied = "Fertigmelden über den QR-Code dürfen nur Instandhaltung und Anlagenverantwortliche mit dem Recht zum Abschließen."
)

var scanJumpNextRe = regexp.MustCompile(`(?i)^/a/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\?fertig=(fault|ticket):([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// scanJumpNext zerlegt das Ziel nach der Anmeldung: Anlage, Art (fault | ticket) und Vorgang.
func scanJumpNext(next string) (asset, kind, id string, ok bool) {
	m := scanJumpNextRe.FindStringSubmatch(next)
	if m == nil {
		return "", "", "", false
	}
	return strings.ToLower(m[1]), strings.ToLower(m[2]), strings.ToLower(m[3]), true
}

// scanJumpMinutes: Minuten bis zur automatischen Abmeldung (1 bis 60, Vorgabe 2).
func (h *Handler) scanJumpMinutes(ctx context.Context) int {
	n, err := strconv.Atoi(strings.TrimSpace(h.getUpdateSetting(ctx, KeyScanJumpLogoutMin, "")))
	if err != nil || n < 1 || n > scanJumpLogoutMax {
		return scanJumpLogoutDefault
	}
	return n
}

// scanJumpMark: nach erfolgreicher Anmeldung – war das Ziel der Sprung vom QR-Code, die Sitzung merken, sonst
// einen alten Merker entfernen (eine andere Anmeldung im selben Browser ist keine Sprung-Sitzung).
func (h *Handler) scanJumpMark(w http.ResponseWriter, r *http.Request, next string) {
	scanJumpClear(w)
	if _, _, _, ok := scanJumpNext(next); !ok {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: scanJumpCookie, Value: "1", Path: "/", MaxAge: 86400,
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
}

// scanJumpClear entfernt beide Merker (Abmelden, Aufräumen einer ungültigen Sitzung, neue Anmeldung).
func scanJumpClear(w http.ResponseWriter) {
	for _, n := range []string{scanJumpCookie, scanJumpUntilCookie} {
		http.SetCookie(w, &http.Cookie{Name: n, Value: "", Path: "/", MaxAge: -1})
	}
}

// scanStrict: gilt für diese Anfrage die strengere Regel? Ja bei einer Sitzung über den QR-Sprung.
func scanStrict(r *http.Request) bool {
	c, err := r.Cookie(scanJumpCookie)
	return err == nil && c.Value == "1"
}

// scanJumpDue: ist die Zeit nach dem Fertigmelden einer Sprung-Sitzung abgelaufen?
func scanJumpDue(r *http.Request) bool {
	if !scanStrict(r) {
		return false
	}
	c, err := r.Cookie(scanJumpUntilCookie)
	if err != nil {
		return false
	}
	until, err := strconv.ParseInt(c.Value, 10, 64)
	return err == nil && time.Now().Unix() >= until
}

// scanJumpStart: nach einem erfolgreichen Fertigmelden die Abmeldezeit der Sprung-Sitzung setzen. Rückgabe:
// Minuten (0 = keine Sprung-Sitzung, nichts gesetzt). Muss vor dem Schreiben der Antwort laufen.
func (h *Handler) scanJumpStart(w http.ResponseWriter, r *http.Request) int {
	if !scanStrict(r) {
		return 0
	}
	min := h.scanJumpMinutes(r.Context())
	until := time.Now().Add(time.Duration(min) * time.Minute).Unix()
	http.SetCookie(w, &http.Cookie{Name: scanJumpUntilCookie, Value: strconv.FormatInt(until, 10), Path: "/", MaxAge: 86400,
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
	return min
}

// scanMayFinish: darf die Person den Vorgang über den QR-Sprung fertigmelden? Nur mit dem Recht zum
// Abschließen am Vorgang (mit Abteilungsregel) UND als Instandhalter (Abteilung nach completion.departments) oder
// als Anlagenverantwortlicher (einschließlich Übernahme vom übergeordneten Element). Die Regel „Vorgang ohne
// Zuständige darf jede angemeldete Person“ gilt hier nicht.
func (h *Handler) scanMayFinish(r *http.Request, k completionKind, id string) bool {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || u.IsSystemUser || u.Role == "viewer" {
		return false
	}
	ctx := r.Context()
	if !h.hasPermRec(r, k.DonePerm, k.RefType, id) || h.recordLocked(ctx, u.ID, string(u.Role), refAlias(k.RefType), id) {
		return false
	}
	if members, err := h.teamMembers(ctx, h.completionDepartments(ctx)); err == nil && members[u.ID] {
		return true
	}
	var ok bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+k.Table+` x
		JOIN infrastructure_responsible ir ON ir.infrastructure_id = x.infrastructure_id
		WHERE x.id = $1::uuid AND ir.responsible_to = $2::uuid)`, id, u.ID).Scan(&ok); err != nil {
		return false
	}
	return ok
}

// scanFinishView: was die Infoseite nach dem Sprung zeigt – den Assistenten für genau einen Vorgang oder den Hinweis,
// dass die Person ihn so nicht fertigmelden darf.
type scanFinishView struct {
	Kind, ID string // gesetzt: Assistent öffnen
	Denied   bool   // Hinweis statt Assistent
	Minutes  int    // Abmeldung nach dem Fertigmelden (nur Sprung-Sitzung), sonst 0
}

// scanFinishFor prüft ?fertig=<art>:<vorgang> an der Anlage assetID: Art Störung oder Ticket, der Vorgang liegt an
// der Anlage oder einer Unteranlage, ist offen und nicht archiviert, und die Person darf ihn über diesen Weg
// fertigmelden (scanMayFinish). Alles andere zeigt keinen Assistenten.
func (h *Handler) scanFinishFor(r *http.Request, assetID, q string) scanFinishView {
	var v scanFinishView
	kind, id, ok := strings.Cut(q, ":")
	if !ok || (kind != "fault" && kind != "ticket") || !bareUUIDRe.MatchString(id) || h.db == nil {
		return v
	}
	id = strings.ToLower(id)
	ctx := r.Context()
	k := completionKinds[kind]
	wk := workKinds[kind]
	var infra, status string
	var archived bool
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, ''), status::text, archived_at IS NOT NULL FROM `+k.Table+` WHERE id = $1::uuid`, id).
		Scan(&infra, &status, &archived); err != nil || archived || infra == "" || !workStatusOpen(wk, status) {
		return v
	}
	inTree := false
	for _, x := range h.infraSubtreeIDs(ctx, assetID) {
		if strings.EqualFold(x, infra) {
			inTree = true
			break
		}
	}
	if !inTree {
		return v
	}
	if !h.scanMayFinish(r, k, id) {
		v.Denied = true
		return v
	}
	v.Kind, v.ID = kind, id
	if scanStrict(r) {
		v.Minutes = h.scanJumpMinutes(ctx)
	}
	return v
}
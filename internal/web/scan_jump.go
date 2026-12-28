package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// Fertigmelden mit Anmeldesprung (Entwurf 2026-12-21-anlagen-scan-design, Teil B, 0.82.308).
//
//	Easy-Seite /e/<anlage>, Knopf „Fertigmelden“ → /login?next=/a/<anlage>?fertig=<art>:<vorgang>
//	→ nach der Anmeldung öffnet /a/<anlage> den Abschluss-Assistenten für genau diesen Vorgang (Kommentarentwurf
//	  aus dem Browser, nie vom Server gespeichert)
//	→ Nach dem Fertigmelden: Knopf „Abmelden“ und automatische Abmeldung nach X Minuten (Einstellung).
//
// Ein Merker im Cookie pdh_jump (nur diese Sitzung, nie ein Recht): „<bis>.<Signatur>“. Die Signatur (HMAC mit dem
// Sitzungsgeheimnis) bindet den Zeitpunkt „bis“ (Unix-Sekunden) an die angemeldete Person; ein gefälschter oder
// verlängerter Wert gilt nicht. Auf Sitzungen mit gültigem Merker gilt beim Fertigmelden die strengere Regel
// (scanMayFinish), und der Server meldet die Sitzung ab, sobald „bis“ erreicht ist (authMiddleware): höchstens
// scanJumpOpenMin Minuten nach der Anmeldung, nach dem Fertigmelden schon nach X Minuten (Einstellung).
// Wer den Merker löscht, schadet nur sich selbst: er schränkt ein, er erweitert nichts.

const (
	scanJumpCookie = "pdh_jump"

	// KeyScanJumpLogoutMin: Minuten nach dem Fertigmelden bis zur automatischen Abmeldung (Vorgabe 2).
	KeyScanJumpLogoutMin  = "scan.jump_logout_min"
	scanJumpLogoutDefault = 2
	scanJumpLogoutMax     = 60

	// scanJumpOpenMin: so lange bleibt eine Sprung-Sitzung höchstens offen, auch wenn nichts fertiggemeldet wird.
	scanJumpOpenMin = 30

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

// scanJumpSign: Signatur des Merkers für die Person uid und den Zeitpunkt until.
func (h *Handler) scanJumpSign(uid string, until int64) string {
	m := hmac.New(sha256.New, []byte(h.jwtSecret))
	fmt.Fprintf(m, "scanjump|%s|%d", uid, until)
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// scanJumpSet setzt den Merker mit Ablaufzeitpunkt until.
func (h *Handler) scanJumpSet(w http.ResponseWriter, r *http.Request, uid string, until int64) {
	http.SetCookie(w, &http.Cookie{Name: scanJumpCookie, Value: strconv.FormatInt(until, 10) + "." + h.scanJumpSign(uid, until),
		Path: "/", MaxAge: 86400, HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteLaxMode})
}

// scanJumpMark: nach erfolgreicher Anmeldung der Person uid – war das Ziel der Sprung vom QR-Code, die Sitzung
// merken (höchstens scanJumpOpenMin Minuten), sonst einen alten Merker entfernen (eine andere Anmeldung im selben
// Browser ist keine Sprung-Sitzung). Alle Anmeldewege rufen es auf (Kennwort, Karte, SSO, Kennwortwechsel,
// gemerktes Gerät); Override-Anmeldungen und die Anmeldung nach einer Wartung löschen nur (scanJumpClear).
func (h *Handler) scanJumpMark(w http.ResponseWriter, r *http.Request, uid, next string) {
	scanJumpClear(w)
	if _, _, _, ok := scanJumpNext(next); !ok || uid == "" {
		return
	}
	h.scanJumpSet(w, r, uid, time.Now().Add(scanJumpOpenMin*time.Minute).Unix())
}

// scanJumpClear entfernt den Merker (Abmelden, Aufräumen einer ungültigen Sitzung, neue Anmeldung).
func scanJumpClear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: scanJumpCookie, Value: "", Path: "/", MaxAge: -1})
	http.SetCookie(w, &http.Cookie{Name: "pdh_jump_until", Value: "", Path: "/", MaxAge: -1}) // Merker bis 0.82.308-Entwurf
}

// scanJumpState: gültiger Merker dieser Anfrage? Liefert den Ablaufzeitpunkt (Unix-Sekunden). Ungültig sind: kein
// Merker, falsche Signatur, Merker einer anderen Person als der Sitzung.
func (h *Handler) scanJumpState(r *http.Request) (bool, int64) {
	c, err := r.Cookie(scanJumpCookie)
	if err != nil {
		return false, 0
	}
	us, sig, ok := strings.Cut(c.Value, ".")
	until, perr := strconv.ParseInt(us, 10, 64)
	if !ok || perr != nil {
		return false, 0
	}
	tc, err := r.Cookie(sessionCookieName)
	if err != nil || tc.Value == "" {
		return false, 0
	}
	s := h.parseSessionToken(tc.Value)
	if s.problem != "" || s.sub == "" || !hmac.Equal([]byte(sig), []byte(h.scanJumpSign(s.sub, until))) {
		return false, 0
	}
	return true, until
}

// scanStrict: gilt für diese Anfrage die strengere Regel? Ja bei einer Sitzung über den QR-Sprung.
func (h *Handler) scanStrict(r *http.Request) bool {
	ok, _ := h.scanJumpState(r)
	return ok
}

// scanJumpDue: ist die Zeit einer Sprung-Sitzung abgelaufen?
func (h *Handler) scanJumpDue(r *http.Request) bool {
	ok, until := h.scanJumpState(r)
	return ok && time.Now().Unix() >= until
}

// scanJumpStart: nach einem erfolgreichen Fertigmelden die Abmeldezeit der Sprung-Sitzung setzen (nie später als
// bisher). Rückgabe: Minuten (0 = keine Sprung-Sitzung, nichts gesetzt). Muss vor dem Schreiben der Antwort laufen.
func (h *Handler) scanJumpStart(w http.ResponseWriter, r *http.Request) int {
	ok, old := h.scanJumpState(r)
	u := getUser(r)
	if !ok || u == nil || u.ID == "" {
		return 0
	}
	min := h.scanJumpMinutes(r.Context())
	until := time.Now().Add(time.Duration(min) * time.Minute).Unix()
	if old < until {
		until = old
	}
	h.scanJumpSet(w, r, u.ID, until)
	return min
}

// scanMayFinish: darf die Person den Vorgang über den QR-Sprung fertigmelden? Nur mit dem Recht zum
// Abschließen am Vorgang (mit Abteilungsregel) UND als Instandhalter (Abteilung nach completion.departments) oder
// als Anlagenverantwortlicher (einschließlich Übernahme vom übergeordneten Element). Die Regel „Vorgang ohne
// Zuständige darf jede angemeldete Person“ gilt hier nicht.
func (h *Handler) scanMayFinish(r *http.Request, k completionKind, id string) bool {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || u.IsSystemUser || u.Role.Base() == "viewer" {
		return false
	}
	ctx := r.Context()
	if !h.hasPermRec(r, k.DonePerm, k.RefType, id) || h.recordLocked(ctx, u.ID, string(u.Role), refAlias(k.RefType), id) {
		return false
	}
	if members, err := h.scanTeam(ctx); err == nil && members[u.ID] {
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
	Strict   bool   // Sprung-Sitzung: Abmelden-Knopf und Zeitgeber ab Anmeldung
	OpenMin  int    // Höchstdauer der Sprung-Sitzung ohne Fertigmelden (Minuten)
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
	if h.scanStrict(r) {
		v.Minutes, v.Strict, v.OpenMin = h.scanJumpMinutes(ctx), true, scanJumpOpenMin
	}
	return v
}

var scanFinishAPIRe = regexp.MustCompile(`(?i)^/api/v1/(faults|tickets)/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/(?:resolve|status)/?$`)

// scanFinishAPIRoute: Weg der Schnittstelle, der eine Störung oder ein Ticket löst oder ihren Status ändert
// (art fault | ticket, Vorgang). Die Oberflächenwege sichert scanFinishGate (handler.go), die Tafel workMoveOne.
func scanFinishAPIRoute(path string) (kind, id string, ok bool) {
	m := scanFinishAPIRe.FindStringSubmatch(path)
	if m == nil {
		return "", "", false
	}
	return map[string]string{"faults": "fault", "tickets": "ticket"}[strings.ToLower(m[1])], strings.ToLower(m[2]), true
}

// scanFinishGate: Sperre vor den übrigen Wegen, einen Störungs- oder Ticketstatus zu ändern oder zu lösen. In einer
// Sprung-Sitzung gilt dieselbe strenge Regel wie im Abschluss-Assistenten (scanMayFinish); andere Sitzungen laufen
// unverändert durch.
func (h *Handler) scanFinishGate(kind string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h.scanStrict(r) && !h.scanMayFinish(r, completionKinds[kind], chi.URLParam(r, "id")) {
				http.Error(w, tr(h.requestLang(r), msgScanFinishDenied), http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// scanTeam: Personen der Instandhaltung für die strenge Regel – nur über die Abteilungskennung und nur bei genau
// passendem Abteilungsnamen (oder einer Unterabteilung davon), nie als Teilstring; mit kurzem Zwischenspeicher, damit nicht jeder Abschluss die Abteilungs- und
// Benutzerliste neu liest. Die Abteilungen kommen aus der Einstellung completion.departments.
func (h *Handler) scanTeam(ctx context.Context) (map[string]bool, error) {
	wanted := h.completionDepartments(ctx)
	key := strings.Join(wanted, "|")
	scanTeamCache.mu.Lock()
	if scanTeamCache.key == key && time.Since(scanTeamCache.at) < 20*time.Second && scanTeamCache.set != nil {
		set := scanTeamCache.set
		scanTeamCache.mu.Unlock()
		return set, nil
	}
	scanTeamCache.mu.Unlock()
	set, err := h.teamMembersBy(ctx, wanted, true)
	if err != nil {
		return nil, err
	}
	scanTeamCache.mu.Lock()
	scanTeamCache.key, scanTeamCache.set, scanTeamCache.at = key, set, time.Now()
	scanTeamCache.mu.Unlock()
	return set, nil
}

var scanTeamCache struct {
	mu  sync.Mutex
	key string
	set map[string]bool
	at  time.Time
}

// scanTeamForget leert den Zwischenspeicher (Tests).
func scanTeamForget() {
	scanTeamCache.mu.Lock()
	scanTeamCache.set = nil
	scanTeamCache.mu.Unlock()
}

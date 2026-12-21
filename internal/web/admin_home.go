package web

// Administrator mit Stammabteilung (Entwurf Rechte-Hierarchie 6a, 0.82.280).
//
// Hat ein Administrator (Rolle „admin“) eine Stammabteilung (users.department_id), sieht er in einer
// angemeldeten Sitzung standardmäßig nur diese Abteilung samt Unterabteilungen. Für eine andere Abteilung
// fragt das PDH beim Öffnen eines Datensatzes erneut nach dem Kennwort (Karte, PIN und SSO ersetzen es nicht);
// danach gilt die Freigabe 15 Minuten für diese Abteilung in dieser Sitzung. Seiten ohne Abteilung (Einstellungen,
// Rechte, Benutzer, Netz) fragen nie. Ohne Stammabteilung ändert sich nichts.
//
// Schalter app_settings „rights.admin_home“: "off" (Ersteinstellung bei neuen Installationen), "report" (nichts ändert
// sich, das PDH protokolliert nur, wo es fragen würde – auch bei gefilterten Listen und Live-Verbindungen, mit
// Zugangsweg), "on" (scharf). Umschalten in der Oberfläche (Verwaltung → Security, Karte „Abteilungsgrenze“, Recht
// system.admin_home_switch, Kennwortbestätigung) oder – Notbremse – in der Datenbank. Die Freigaben liegen im Speicher je Server (keine
// Migration): nach einem Neustart oder Rollentausch fragt das PDH einmal neu.

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"pdh/internal/core/rbac"
)

const (
	adminHomeSetting = "rights.admin_home"
	adminHomeTTL     = 15 * time.Minute
	adminHomeMethod  = "abteilung-freigeben" // Verfahren im Anmeldeprotokoll; in ssoPasswordRules ausgenommen (nur Bestätigung der eigenen Sitzung, nie Anmeldung)
)

type adminSessKey struct{}

// adminActorKey: die Person, in deren Namen diese Anfrage läuft (volle Sitzung, Bearer-Token, KI-Zugang) – nur
// für sie gilt die Abteilungsgrenze (Hintergrundläufe, Benachrichtigungen und Empfängerlisten ohne diese
// Marke bleiben unverändert). fp = Fingerabdruck der Cookie-Sitzung; leer bei Bearer-Token, KI-Zugang und Copilot:
// dort gilt nur die Stammabteilung, Freigaben fremder Abteilungen gibt es nur in der Oberfläche.
type adminActorKey struct{}

// way: Zugangsweg der Anfrage (nur fürs Protokoll des Probelaufs); path: Adresse der Anfrage (ebenso, darf leer sein).
type adminActor struct{ uid, fp, way, path string }

// Zugangswege im Protokoll des Probelaufs (Modus „report“).
const (
	adminWayCookie  = "Cookie"
	adminWayBearer  = "Bearer"
	adminWayApp     = "App"
	adminWayMCP     = "KI-Zugang"
	adminWayCard    = "Karte"
	adminWayCopilot = "Copilot"
)

// withAdminActor hängt die handelnde Person an den Kontext. Der Zugangsweg folgt dem Fingerabdruck: mit Sitzung
// „Cookie“, ohne „Bearer“; wer es genauer weiß, nimmt withAdminActorWay.
func withAdminActor(ctx context.Context, uid, fp string) context.Context {
	way := adminWayBearer
	if fp != "" {
		way = adminWayCookie
	}
	return withAdminActorWay(ctx, uid, fp, way, "")
}

// withAdminActorWay: wie withAdminActor, dazu Zugangsweg und Adresse der Anfrage (für das Protokoll des Probelaufs).
func withAdminActorWay(ctx context.Context, uid, fp, way, path string) context.Context {
	return context.WithValue(ctx, adminActorKey{}, adminActor{uid: uid, fp: fp, way: way, path: path})
}

func adminActorOf(ctx context.Context) (adminActor, bool) {
	a, ok := ctx.Value(adminActorKey{}).(adminActor)
	return a, ok && a.uid != ""
}

// adminHomeBearerOnly: Anfrage ohne Cookie-Sitzung (Bearer-Token, KI-Zugang, Copilot): nie Freigaben.
func adminHomeBearerOnly(ctx context.Context) bool {
	a, ok := adminActorOf(ctx)
	return ok && a.fp == ""
}

var adminHomeGrants = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

var adminHomeModeCache = struct {
	sync.Mutex
	val string
	at  time.Time
}{}

var adminHomeReported = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// adminHomeMode: "off" (Ersteinstellung: fehlt die Zeile, gilt „aus“), "report" oder "on"; zehn Sekunden zwischengespeichert.
// Bestehende Installationen behalten ihren bisherigen Stand: Migration 428 legt die Zeile mit „report“ an, wo sie fehlte.
func (h *Handler) adminHomeMode(ctx context.Context) string {
	adminHomeModeCache.Lock()
	defer adminHomeModeCache.Unlock()
	if adminHomeModeCache.val != "" && time.Since(adminHomeModeCache.at) < 10*time.Second {
		return adminHomeModeCache.val
	}
	v := "off"
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, adminHomeSetting).Scan(&v); err != nil && !isNoRows(err) {
		// Lesefehler: nie „report“ oder „off“ daraus ableiten (0.82.284, Fail-closed). Ohne gültigen Zwischenspeicher gilt
		// „on“ (nur Administratoren mit Stammabteilung werden dadurch eingeschränkt); der Fehler wird nicht zwischengespeichert.
		componentLog("rechte").Error().Err(err).Msg("Schalter rights.admin_home nicht lesbar – im Zweifel „on“")
		return "on"
	}
	v = strings.ToLower(strings.TrimSpace(v))
	if v != "on" && v != "report" {
		v = "off" // fehlt, leer oder unbekannt: wie „aus“ (die Ersteinstellung)
	}
	adminHomeModeCache.val, adminHomeModeCache.at = v, time.Now()
	return v
}

func adminHomeGrantKey(uid, fp, dept string) string { return uid + "|" + fp + "|" + dept }

// adminHomeGranted: Abteilungen, die diese Sitzung gerade freigegeben hat.
func adminHomeGranted(uid, fp string) []string {
	out, _ := adminHomeGrantedUntil(uid, fp)
	return out
}

// adminHomeGrantedUntil: wie adminHomeGranted, dazu der früheste Ablauf der benutzten Freigaben (Null = keine).
func adminHomeGrantedUntil(uid, fp string) ([]string, time.Time) {
	adminHomeGrants.Lock()
	defer adminHomeGrants.Unlock()
	now := time.Now()
	var out []string
	var until time.Time
	prefix := uid + "|" + fp + "|"
	for k, exp := range adminHomeGrants.m {
		if !exp.After(now) {
			delete(adminHomeGrants.m, k)
			continue
		}
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
			if until.IsZero() || exp.Before(until) {
				until = exp
			}
		}
	}
	return out, until
}

func adminHomeGrant(uid, fp, dept string) {
	adminHomeGrants.Lock()
	adminHomeGrants.m[adminHomeGrantKey(uid, fp, dept)] = time.Now().Add(adminHomeTTL)
	adminHomeGrants.Unlock()
	// Der Zusatz-Administrator hat die erlaubten Rechte nur in Stammabteilung und kurz freigegebenen Abteilungen (rbac/extra.go).
	rbac.ExtraGrantDept(uid, dept, time.Now().Add(adminHomeTTL))
	adminHomeCacheClear()
}

// adminHomeRevoke: zieht Freigaben zurück – einer Person (fp leer: alle ihre Sitzungen) oder einer Sitzung. Beim Abmelden
// und bei Kennwort- oder Rollenwechsel (die Tokens enden dann ohnehin; das hier hält den Speicher sauber und lässt
// nichts stehen).
func adminHomeRevoke(uid, fp string) {
	if uid == "" {
		return
	}
	prefix := uid + "|"
	if fp != "" {
		prefix += fp + "|"
	}
	adminHomeGrants.Lock()
	for k := range adminHomeGrants.m {
		if strings.HasPrefix(k, prefix) {
			delete(adminHomeGrants.m, k)
		}
	}
	adminHomeGrants.Unlock()
	if fp == "" {
		rbac.ExtraRevokeGrants(uid)
	}
	adminHomeCacheClear()
}

// sessionFingerprint: Fingerabdruck der Sitzung dieser Anfrage ("" ohne volle Sitzung).
func sessionFingerprint(ctx context.Context) string {
	fp, _ := ctx.Value(adminSessKey{}).(string)
	return fp
}

// withSessionFingerprint hängt den Fingerabdruck des Sitzungs-Tokens an die Anfrage (authMiddleware) und, wenn
// die Person schon im Kontext steht, die handelnde Person (adminActorKey).
func withSessionFingerprint(r *http.Request) *http.Request {
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return r
	}
	fp := tokenFingerprint(c.Value)
	ctx := context.WithValue(r.Context(), adminSessKey{}, fp)
	if u := getUser(r); u != nil && u.ID != "" {
		if strings.HasPrefix(r.URL.Path, "/copilot/") { // Copilot: wie der KI-Zugang nur die Stammabteilung, keine Freigaben
			ctx = context.WithValue(ctx, adminSessKey{}, "")
			ctx = withAdminActorWay(ctx, u.ID, "", adminWayCopilot, r.URL.Path)
		} else {
			ctx = withAdminActorWay(ctx, u.ID, fp, adminWayCookie, r.URL.Path)
		}
	}
	return r.WithContext(ctx)
}

// adminHomeSubtree: die Abteilungen samt aller aktiven Unterabteilungen.
func (h *Handler) adminHomeSubtree(ctx context.Context, roots []string) ([]string, error) {
	if h.db == nil || len(roots) == 0 {
		return nil, nil
	}
	var out []string
	err := h.db.QueryRow(ctx, `
		WITH RECURSIVE d(id, depth) AS (
			SELECT id, 0 FROM departments WHERE id::text = ANY($1) AND active
			UNION
			SELECT c.id, d.depth + 1 FROM departments c JOIN d ON c.parent_id = d.id WHERE c.active AND d.depth < 50
		) SELECT COALESCE(array_agg(DISTINCT id::text), '{}') FROM d`, roots).Scan(&out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// adminHomeDepts: Abteilungen, auf die sich ein Administrator in dieser Sitzung beschränkt (Stammabteilung samt
// Unterabteilungen plus 15 Minuten freigegebene). nil = keine Beschränkung (Schalter nicht „on“, nicht admin,
// keine Stammabteilung, keine Sitzung der Anfrage, Lesefehler).
func (h *Handler) adminHomeDepts(ctx context.Context, userID, roleKey string) []string {
	deps, mode := h.adminHomeDeptsMode(ctx, userID, roleKey)
	if mode != "on" {
		if mode == "report" && len(deps) > 0 {
			// Probelauf: gefilterte Listen, Auswahlen und Live-Verbindungen gehen hier durch. Nichts ändert sich, aber das
			// Protokoll nennt, wo die Sicht im Modus „on“ auf die Stammabteilung enger würde.
			h.adminHomeLogView(ctx, userID, deps)
		}
		return nil
	}
	return deps
}

// adminHomeViewLabel: Bezeichnung der gefilterten Sicht im Protokoll des Probelaufs („Sicht <Adresse>“).
func adminHomeViewLabel(ctx context.Context) string {
	if a, ok := adminActorOf(ctx); ok && a.path != "" {
		return "Sicht " + a.path
	}
	return "Sicht (Liste, Auswahl oder Live-Verbindung)"
}

// adminHomeDeptsMode: wie adminHomeDepts, aber auch im Modus „report“ berechnet (für den vollständigen Probelauf:
// dieselbe Entscheidung, nur die Ablehnung entfällt) und mit dem Modus. Modus „off“ und keine handelnde Person: nil.
func (h *Handler) adminHomeDeptsMode(ctx context.Context, userID, roleKey string) ([]string, string) {
	if h.db == nil || userID == "" || !h.gateSubject(userID, roleKey) {
		return nil, ""
	}
	act, ok := adminActorOf(ctx)
	if !ok || act.uid != userID {
		return nil, "" // nur die handelnde Person dieser Anfrage; nie Empfänger, Hintergrundläufe oder andere Personen
	}
	mode := h.adminHomeModeFor(ctx, userID) // Zusatz-Administrator: immer „on“, unabhängig vom Schalter (extra_role.go)
	if mode == "off" {
		return nil, mode
	}
	return h.adminHomeDeptsFor(ctx, act, userID), mode
}

func (h *Handler) adminHomeDeptsFor(ctx context.Context, act adminActor, userID string) []string {
	fp := act.fp
	ck := userID + "|" + fp
	if c, ok := adminHomeCacheGet(ck); ok {
		return c
	}
	gen := adminHomeCacheGen() // vor dem Lesen: eine Änderung währenddessen verwirft das Ergebnis (adminHomeCachePut)
	deps, until, err := h.adminHomeAllowedUntil(ctx, userID, fp)
	if err == nil {
		adminHomeCachePut(ck, deps, until, gen)
	}
	if err != nil {
		// Fail-closed: Lässt sich die Stammabteilung nicht lesen, sieht der Administrator nichts (nie „alles“).
		componentLog("rechte").Error().Err(err).Str("person", userID).Msg("Stammabteilung nicht lesbar – Sicht gesperrt")
		return []string{adminHomeNoDept}
	}
	return deps
}

// adminHomeNoDept: Kennung, die keine Abteilung ist – eine leere Sicht (Fail-closed bei Lesefehlern).
const adminHomeNoDept = "00000000-0000-0000-0000-000000000000"

// adminHomeAllowed: Stammabteilung und Freigaben samt Unterabteilungen; nil ohne Stammabteilung, Fehler bei
// Lesefehlern (der Aufrufer sperrt dann).
func (h *Handler) adminHomeAllowed(ctx context.Context, userID, fp string) ([]string, error) {
	deps, _, err := h.adminHomeAllowedUntil(ctx, userID, fp)
	return deps, err
}

// adminHomeAllowedUntil: wie adminHomeAllowed, dazu der Ablaufzeitpunkt der benutzten Freigaben (Null = keine Freigabe
// beteiligt): der Zwischenspeicher gilt nie über ihn hinaus.
func (h *Handler) adminHomeAllowedUntil(ctx context.Context, userID, fp string) ([]string, time.Time, error) {
	var home *string
	var role string
	if err := h.db.QueryRow(ctx, `SELECT department_id::text, role::text FROM users WHERE id = $1::uuid`, userID).Scan(&home, &role); err != nil {
		return nil, time.Time{}, err
	}
	if role != "admin" && h.gateSubject(userID, role) && (home == nil || *home == "") {
		// Zusatz-Administrator ohne Stammabteilung (gelöscht, Zwischenspeicher noch nicht neu): keine Rechte, nie „überall“
		return []string{adminHomeNoDept}, time.Time{}, nil
	}
	if !h.gateSubject(userID, role) || home == nil || *home == "" { // die Grenze gilt nur für die Rolle „admin“ und die Zusatzrolle „Administrator“ (das Token kann veraltet sein)
		return nil, time.Time{}, nil
	}
	granted, until := adminHomeGrantedUntil(userID, fp)
	deps, err := h.adminHomeSubtree(ctx, append([]string{*home}, granted...))
	if err != nil {
		return nil, time.Time{}, err
	}
	// Fail-closed (0.82.284): Eine stillgelegte Stammabteilung ergibt eine leere Menge – das heißt „nichts sehen“,
	// nie „keine Beschränkung“. (Eine gelöschte Abteilung setzt users.department_id auf NULL und ist nicht mehr
	// erkennbar; deshalb verlangt das Löschen die Kennwort-Bestätigung, siehe adminHomeDeptTreeGuard.)
	if len(deps) == 0 {
		return []string{adminHomeNoDept}, until, nil
	}
	return deps, until, nil
}

// adminHomeNextSafe: nur Adressen dieses Servers (ein Schrägstrich am Anfang, kein „//“, kein Schrägstrich-Rückwärts).
func adminHomeNextSafe(next string) string {
	bad := func(s string) bool {
		if strings.Contains(s, "\\") || strings.Contains(s, "://") {
			return true
		}
		for _, c := range s {
			if c <= 0x20 || c == 0x7f || unicode.IsSpace(c) || unicode.IsControl(c) {
				return true // Tabulator, Zeilenumbruch, Leerzeichen: der Browser entfernt sie und macht aus „/<Tab>/x“ „//x“
			}
		}
		return false
	}
	if next == "" || next[0] != '/' || strings.HasPrefix(next, "//") || bad(next) || feedBackSafe(next) == "" {
		return "/"
	}
	// Auch die entschlüsselte Form darf nichts davon enthalten („/%09/x“, „/%5Cx“, „/%2F/x“).
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || strings.HasPrefix(u.Path, "//") || bad(u.Path) {
		return "/"
	}
	return next
}

// AdminHomeData: Daten der Seite „Abteilung freigeben“.
type AdminHomeData struct {
	BaseData
	Dept     string
	DeptName string
	Next     string
	Err      string
	Popup    *extraPopup // Zusatz-Administrator: Kennwortabfrage als Popup über dieser Seite (extra_role_popup.go)
}

var adminHomeDeptRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// AdminHomeUnlock: GET zeigt die Kennwortabfrage, POST prüft das Kennwort und gibt die Abteilung 15 Minuten frei.
func (h *Handler) AdminHomeUnlock(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	fp := sessionFingerprint(r.Context())
	uid := ""
	if u != nil {
		uid = u.ID
	}
	if h.db == nil || h.adminHomeModeFor(r.Context(), uid) != "on" {
		http.NotFound(w, r) // außerhalb des Modus „on“ gibt es die Seite nicht
		return
	}
	if u == nil || !h.gateSubject(u.ID, string(u.Role)) || fp == "" {
		http.Error(w, "Nicht verfügbar", http.StatusForbidden)
		return
	}
	if r.FormValue("popup") == "1" { // Kennwortabfrage als Popup (pdh-unlock.js, extra_role_popup.go): Antwort als JSON
		h.adminHomeUnlockPopup(w, r, u, fp)
		return
	}
	dept := r.FormValue("dept")
	if !adminHomeDeptRe.MatchString(dept) {
		http.Error(w, "Abteilung unbekannt", http.StatusBadRequest)
		return
	}
	next := adminHomeNextSafe(r.FormValue("next"))
	d := AdminHomeData{BaseData: h.baseData(r, "dept-unlock", "Abteilung freigeben", "Abteilung freigeben"), Dept: dept, Next: next}
	if h.db.QueryRow(r.Context(), `SELECT name FROM departments WHERE id = $1::uuid`, dept).Scan(&d.DeptName) != nil {
		http.Error(w, "Abteilung unbekannt", http.StatusNotFound)
		return
	}
	if r.Method == http.MethodPost {
		pw := r.FormValue("password")
		out := h.checkPersonPassword(r, u, pw, "abteilung-freigeben", nil)
		if pw != "" && out.OK {
			authLog(r, true, adminHomeMethod, "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
			adminHomeGrant(u.ID, fp, dept)
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		d.Err = firstNonEmpty(out.Msg, "Das Kennwort stimmt nicht.")
		w.WriteHeader(http.StatusForbidden)
	}
	h.render(w, "abteilung_freigeben", d)
}

package web

// Administrator mit Stammabteilung (Entwurf Rechte-Hierarchie 6a, 0.82.280).
//
// Hat ein Administrator (Rolle „admin“) eine Stammabteilung (users.department_id), sieht er in einer
// angemeldeten Sitzung standardmäßig nur diese Abteilung samt Unterabteilungen. Für eine andere Abteilung
// fragt das PDH beim Öffnen eines Datensatzes erneut nach dem Kennwort (Karte, PIN und SSO ersetzen es nicht);
// danach gilt die Freigabe 15 Minuten für diese Abteilung in dieser Sitzung. Seiten ohne Abteilung (Einstellungen,
// Rechte, Benutzer, Netz) fragen nie. Ohne Stammabteilung ändert sich nichts.
//
// Schalter app_settings „rights.admin_home“: "report" (Vorgabe: nichts ändert sich, das PDH protokolliert nur,
// wo es fragen würde), "on" (scharf), "off" (aus). Die Freigaben liegen im Speicher je Server (keine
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

	"pdh/internal/core/users"
)

const (
	adminHomeSetting = "rights.admin_home"
	adminHomeTTL     = 15 * time.Minute
	adminHomeMethod  = "abteilung-freigeben" // Verfahren im Anmeldeprotokoll; in ssoPasswordRules ausgenommen (nur Bestätigung der eigenen Sitzung, nie Anmeldung)
)

type adminSessKey struct{}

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

// adminHomeMode: "report" (Vorgabe), "on" oder "off"; zehn Sekunden zwischengespeichert.
func (h *Handler) adminHomeMode(ctx context.Context) string {
	adminHomeModeCache.Lock()
	defer adminHomeModeCache.Unlock()
	if adminHomeModeCache.val != "" && time.Since(adminHomeModeCache.at) < 10*time.Second {
		return adminHomeModeCache.val
	}
	v := "report"
	if err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, adminHomeSetting).Scan(&v); err != nil && !isNoRows(err) {
		// Lesefehler: den zuletzt gelesenen Wert behalten und den Fehler nicht zwischenspeichern.
		componentLog("rechte").Error().Err(err).Msg("Schalter rights.admin_home nicht lesbar – letzter Wert bleibt")
		if adminHomeModeCache.val != "" {
			return adminHomeModeCache.val
		}
		return "report"
	}
	v = strings.ToLower(strings.TrimSpace(v))
	if v != "on" && v != "off" {
		v = "report"
	}
	adminHomeModeCache.val, adminHomeModeCache.at = v, time.Now()
	return v
}

func adminHomeGrantKey(uid, fp, dept string) string { return uid + "|" + fp + "|" + dept }

// adminHomeGranted: Abteilungen, die diese Sitzung gerade freigegeben hat.
func adminHomeGranted(uid, fp string) []string {
	adminHomeGrants.Lock()
	defer adminHomeGrants.Unlock()
	now := time.Now()
	var out []string
	prefix := uid + "|" + fp + "|"
	for k, exp := range adminHomeGrants.m {
		if !exp.After(now) {
			delete(adminHomeGrants.m, k)
			continue
		}
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out
}

func adminHomeGrant(uid, fp, dept string) {
	adminHomeGrants.Lock()
	adminHomeGrants.m[adminHomeGrantKey(uid, fp, dept)] = time.Now().Add(adminHomeTTL)
	adminHomeGrants.Unlock()
}

// sessionFingerprint: Fingerabdruck der Sitzung dieser Anfrage ("" ohne volle Sitzung).
func sessionFingerprint(ctx context.Context) string {
	fp, _ := ctx.Value(adminSessKey{}).(string)
	return fp
}

// withSessionFingerprint hängt den Fingerabdruck des Sitzungs-Tokens an die Anfrage (authMiddleware).
func withSessionFingerprint(r *http.Request) *http.Request {
	c, err := r.Cookie("pdh_token")
	if err != nil || c.Value == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), adminSessKey{}, tokenFingerprint(c.Value)))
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
	if h.db == nil || userID == "" || roleKey != "admin" {
		return nil
	}
	fp := sessionFingerprint(ctx)
	if fp == "" || h.adminHomeMode(ctx) != "on" {
		return nil
	}
	deps, err := h.adminHomeAllowed(ctx, userID, fp)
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
	var home *string
	if err := h.db.QueryRow(ctx, `SELECT department_id::text FROM users WHERE id = $1::uuid`, userID).Scan(&home); err != nil {
		return nil, err
	}
	if home == nil || *home == "" {
		return nil, nil
	}
	// Eine stillgelegte Stammabteilung ergibt eine leere Menge: dann gilt keine Beschränkung (wie ohne Stammabteilung).
	return h.adminHomeSubtree(ctx, append([]string{*home}, adminHomeGranted(userID, fp)...))
}

// adminHomeRecordRe: Detailseiten von Datensätzen, die zu einer Abteilung gehören.
var adminHomeRecordRe = regexp.MustCompile(`^/(faults|tickets|tasks|projects|infrastructure|kvp|it|maintenance/tasks|maintenance/plans)/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:/.*)?$`)

var adminHomeRefType = map[string]string{
	"faults": "fault", "tickets": "ticket", "tasks": "task", "projects": "project", "kvp": "kvp",
	"it": "it_asset", "maintenance/tasks": "maintenance_task", "maintenance/plans": "maintenance_plan",
}

// adminHomeRecordDepts: Abteilungen des Datensatzes hinter der Adresse (leer = keine oder nicht ermittelbar).
func (h *Handler) adminHomeRecordDepts(ctx context.Context, path string) ([]string, error) {
	m := adminHomeRecordRe.FindStringSubmatch(path)
	if m == nil {
		return nil, nil
	}
	if m[1] == "infrastructure" {
		var deps []string
		if err := h.db.QueryRow(ctx, `SELECT COALESCE(array_agg(DISTINCT department_id::text), '{}') FROM infrastructure_department WHERE infrastructure_id = $1::uuid AND department_id IS NOT NULL`, m[2]).Scan(&deps); err != nil {
			return nil, err
		}
		return deps, nil
	}
	return h.recordDepartmentsErr(ctx, adminHomeRefType[m[1]], m[2])
}

// adminHomeGate: Nachfrage nach dem Kennwort, wenn ein Administrator mit Stammabteilung einen Datensatz einer
// fremden Abteilung öffnet. true = Antwort ist schon gesendet. Im Modus „report“ wird nur protokolliert.
func (h *Handler) adminHomeGate(w http.ResponseWriter, r *http.Request, u *users.User) bool {
	if u == nil || r.Method != http.MethodGet || string(u.Role) != "admin" || h.db == nil {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/abteilung/") || !adminHomeRecordRe.MatchString(r.URL.Path) {
		return false
	}
	mode := h.adminHomeMode(r.Context())
	fp := sessionFingerprint(r.Context())
	if mode == "off" || fp == "" {
		return false
	}
	allowed, err := h.adminHomeAllowed(r.Context(), u.ID, fp)
	if err != nil {
		if mode == "on" { // Fail-closed: lieber nicht öffnen als ohne Prüfung
			http.Error(w, "Die Stammabteilung lässt sich gerade nicht lesen. Bitte später noch einmal versuchen.", http.StatusServiceUnavailable)
			return true
		}
		componentLog("rechte").Error().Err(err).Str("person", u.ID).Msg("Stammabteilung nicht lesbar")
		return false
	}
	if len(allowed) == 0 {
		return false // keine Stammabteilung: wie bisher
	}
	recs, err := h.adminHomeRecordDepts(r.Context(), r.URL.Path)
	if err != nil {
		if mode == "on" {
			http.Error(w, "Die Abteilung dieses Eintrags lässt sich gerade nicht lesen. Bitte später noch einmal versuchen.", http.StatusServiceUnavailable)
			return true
		}
		componentLog("rechte").Error().Err(err).Str("seite", r.URL.Path).Msg("Abteilung des Eintrags nicht lesbar")
		return false
	}
	if len(recs) == 0 {
		return false // Datensatz ohne Abteilung: keine Nachfrage
	}
	in := map[string]bool{}
	for _, d := range allowed {
		in[d] = true
	}
	missing := ""
	for _, d := range recs {
		if in[d] {
			return false // mindestens eine Abteilung des Datensatzes ist freigegeben
		}
		if missing == "" {
			missing = d
		}
	}
	if mode != "on" {
		key := u.ID + "|" + r.URL.Path
		adminHomeReported.Lock()
		seen := adminHomeReported.m[key]
		if len(adminHomeReported.m) > 2000 {
			adminHomeReported.m = map[string]bool{}
		}
		adminHomeReported.m[key] = true
		adminHomeReported.Unlock()
		if !seen {
			componentLog("rechte").Info().Str("person", u.ID).Str("seite", r.URL.Path).Msg("Stammabteilung: würde nach dem Kennwort fragen")
		}
		return false
	}
	http.Redirect(w, r, "/abteilung/freigeben?dept="+url.QueryEscape(missing)+"&next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
	return true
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
}

var adminHomeDeptRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// AdminHomeUnlock: GET zeigt die Kennwortabfrage, POST prüft das Kennwort und gibt die Abteilung 15 Minuten frei.
func (h *Handler) AdminHomeUnlock(w http.ResponseWriter, r *http.Request) {
	u := getUser(r)
	fp := sessionFingerprint(r.Context())
	if h.db == nil || h.adminHomeMode(r.Context()) != "on" {
		http.NotFound(w, r) // außerhalb des Modus „on“ gibt es die Seite nicht
		return
	}
	if u == nil || string(u.Role) != "admin" || fp == "" {
		http.Error(w, "Nicht verfügbar", http.StatusForbidden)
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

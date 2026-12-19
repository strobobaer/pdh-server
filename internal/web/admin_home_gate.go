package web

// Abteilungsgrenze für Administratoren mit Stammabteilung (Entwurf Rechte-Hierarchie 6b, 0.82.284).
//
// Im Modus „on“ von rights.admin_home ist die Stammabteilung eine echte Sicherheitsgrenze, nicht nur eine Sichthilfe:
//   - Oberfläche (Cookie-Sitzung): Detailseiten, Schreibwege (POST/PUT/PATCH/DELETE) und Listenfilter auf eine
//     fremde Abteilung verlangen die Freigabe mit dem Kennwort (/abteilung/freigeben, 15 Minuten je Abteilung);
//     Schreibwege antworten ohne Freigabe 403 mit Hinweis, Seiten leiten zur Kennwortabfrage.
//   - Schnittstelle /api/v1: dieselbe Regel (admin_home_gate.go, APIDepartmentScope). Ein Cookie kann freigeben
//     (dieselbe Sitzung), ein Bearer-Token nie: es gilt nur für die Stammabteilung.
//   - KI-Zugang (/mcp) und Copilot: nur die Stammabteilung, nie eine Freigabe.
//   - Das Rechte-Tor (PermissionGateMiddleware, Schreibwege) kennt die handelnde Person selbst (adminActorCtx), weil es vor
//     der Anmeldung der Route läuft; Anlagen im Inhalt einer Schreibanfrage prüft adminHomeBodyGuard (im Bau-Tor).
//   - Alle Prüfungen am einzelnen Datensatz (hasPermRec, recordPermFor) und die Sicht im Lager, bei den Messmitteln,
//     Zeitbuchungen und Ansichtsrechten (permScopeOf, movesScope, timeScope, viewMode, scopeHome) folgen derselben Regel.
//   - Die PDH-App und die Karte am Leitstand handeln mit der Person, aber nie mit einer Freigabe (fp leer).
//   - Abteilungsbaum: Umhängen, Wiederbeleben und Löschen im Bereich einer Stammabteilung nur mit Kennwort (W1).
// Ohne Stammabteilung, für andere Rollen, in Hintergrundläufen und in Benachrichtigungen (keine handelnde Person
// im Kontext) ändert sich nichts; im Modus „report“ nur das Protokoll.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/users"
)

// adminHomeRecordRe: Adressen von Datensätzen, die zu einer Abteilung gehören (Oberfläche und Schnittstelle).
var adminHomeRecordRe = regexp.MustCompile(`(?i)^/(faults|tickets|tasks|projects|infrastructure|kvp|it|maintenance/tasks|maintenance/plans|storage|inventory|gauges)/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:/.*)?$`)

var adminHomeRefType = map[string]string{
	"faults": "fault", "tickets": "ticket", "tasks": "task", "projects": "project", "kvp": "kvp",
	"it": "it_asset", "maintenance/tasks": "maintenance_task", "maintenance/plans": "maintenance_plan",
	"infrastructure": "infrastructure", "storage": "storage", "inventory": "part", "gauges": gaugeRef,
}

// adminHomeFilterKeys: Listenfilter, die auf eine Anlage (Abteilung über die Anlage) zeigen.
var adminHomeFilterKeys = []string{"infra", "anlage", "infrastructure_id"}

// adminHomeDeptKeys: Listenfilter, die direkt eine Abteilung nennen – nicht auf Seiten ohne Abteilung
// (Benutzer, Einstellungen, Rechte, Dokumente).
var adminHomeDeptKeys = []string{"abteilung", "dept"}

var adminHomeNoDeptPaths = []string{"/users", "/admin", "/core", "/roles", "/documents", "/org", "/departments", "/account"}

var adminHomeUUIDRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const (
	msgAdminHomeNeed    = "Freigabe nötig: Dieser Eintrag gehört nicht zu deiner Stammabteilung. Bitte die Abteilung mit deinem Kennwort freigeben."
	msgAdminHomeBearer  = "Dieses Zugangs-Token gilt nur für die Stammabteilung der Person. Eine Freigabe fremder Abteilungen gibt es nur in der Oberfläche."
	msgAdminHomeUnread  = "Die Stammabteilung lässt sich gerade nicht lesen. Bitte später noch einmal versuchen."
	msgAdminHomeDeptErr = "Die Abteilung dieses Eintrags lässt sich gerade nicht lesen. Bitte später noch einmal versuchen."
)

// adminHomeCache: kurz zwischengespeicherte Abteilungsliste je Person und Sitzung (viele Prüfungen je Seite).
var adminHomeCache = struct {
	sync.Mutex
	m map[string]adminHomeCached
}{m: map[string]adminHomeCached{}}

// adminHomeCacheTTL: so lange gilt eine gelesene Abteilungsliste (die Tests setzen 0).
var adminHomeCacheTTL = 3 * time.Second

type adminHomeCached struct {
	deps []string
	at   time.Time
}

func adminHomeCacheGet(key string) ([]string, bool) {
	adminHomeCache.Lock()
	defer adminHomeCache.Unlock()
	c, ok := adminHomeCache.m[key]
	if !ok || time.Since(c.at) >= adminHomeCacheTTL {
		return nil, false
	}
	return c.deps, true
}

func adminHomeCachePut(key string, deps []string) {
	adminHomeCache.Lock()
	defer adminHomeCache.Unlock()
	if len(adminHomeCache.m) > 500 {
		adminHomeCache.m = map[string]adminHomeCached{}
	}
	adminHomeCache.m[key] = adminHomeCached{deps: deps, at: time.Now()}
}

func adminHomeCacheClear() {
	adminHomeCache.Lock()
	adminHomeCache.m = map[string]adminHomeCached{}
	adminHomeCache.Unlock()
}

// adminHomeRecordCheck: die Abteilungen des Datensatzes gegen die erlaubten. missing != "" = gesperrt
// (die erste nicht freigegebene Abteilung des Datensatzes). Datensatz ohne Abteilung und Person ohne
// Stammabteilung: nie gesperrt.
func (h *Handler) adminHomeRecordCheck(ctx context.Context, uid, fp, refType, id string) (missing string, err error) {
	allowed, err := h.adminHomeAllowed(ctx, uid, fp)
	if err != nil {
		return "", err
	}
	if len(allowed) == 0 {
		return "", nil
	}
	recs, err := h.recordDepartmentsErr(ctx, refType, id)
	if err != nil {
		return "", err
	}
	return adminHomeMissing(allowed, recs), nil
}

// adminHomeMissing: "" wenn der Datensatz ohne Abteilung ist oder eine seiner Abteilungen erlaubt ist, sonst die erste.
func adminHomeMissing(allowed, recs []string) string {
	if len(recs) == 0 {
		return ""
	}
	in := map[string]bool{}
	for _, d := range allowed {
		in[d] = true
	}
	for _, d := range recs {
		if in[d] {
			return ""
		}
	}
	return recs[0]
}

// adminHomeBlocksDepts: sperrt die Abteilungsgrenze der handelnden Person einen Datensatz mit diesen Abteilungen?
// Die zentrale Regel für hasPermRec und Co.; false ohne Grenze (Modus nicht „on“, nicht admin, keine
// Stammabteilung, keine handelnde Person im Kontext). Ein Lesefehler sperrt (Fail-closed, nur im Modus „on“).
func (h *Handler) adminHomeBlocksDepts(ctx context.Context, uid, role string, depts []string) bool {
	if len(depts) == 0 {
		return false
	}
	allowed := h.adminHomeDepts(ctx, uid, role)
	if len(allowed) == 0 {
		return false
	}
	return adminHomeMissing(allowed, depts) != ""
}

// adminHomeRestricted: gilt für die handelnde Person der Anfrage die Abteilungsgrenze?
func (h *Handler) adminHomeRestricted(r *http.Request) bool {
	u := getUser(r)
	if u == nil || u.Role != users.RoleAdmin {
		return false
	}
	return len(h.adminHomeDepts(r.Context(), u.ID, string(u.Role))) > 0
}

// adminHomeLog: im Modus „report“ nur protokollieren (einmal je Person und Adresse).
func adminHomeLog(uid, path string) {
	key := uid + "|" + path
	adminHomeReported.Lock()
	seen := adminHomeReported.m[key]
	if len(adminHomeReported.m) > 2000 {
		adminHomeReported.m = map[string]bool{}
	}
	adminHomeReported.m[key] = true
	adminHomeReported.Unlock()
	if !seen {
		componentLog("rechte").Info().Str("person", uid).Str("seite", path).Msg("Stammabteilung: würde nach dem Kennwort fragen")
	}
}

// adminHomeGateTargets: was an dieser Anfrage zu einer Abteilung gehört – der Datensatz hinter der Adresse und
// (nur beim Lesen) die Anlage oder Abteilung eines Listenfilters.
type adminHomeTarget struct{ refType, id, dept string }

func adminHomeGateTargets(r *http.Request) []adminHomeTarget {
	var out []adminHomeTarget
	if m := adminHomeRecordRe.FindStringSubmatch(r.URL.Path); m != nil {
		out = append(out, adminHomeTarget{refType: adminHomeRefType[strings.ToLower(m[1])], id: m[2]})
	}
	if r.Method != http.MethodGet {
		return out
	}
	q := r.URL.Query()
	for _, k := range adminHomeFilterKeys {
		for _, v := range q[k] {
			if adminHomeUUIDRe.MatchString(v) {
				out = append(out, adminHomeTarget{refType: "infrastructure", id: v})
			}
		}
	}
	for _, p := range adminHomeNoDeptPaths {
		if r.URL.Path == p || strings.HasPrefix(r.URL.Path, p+"/") {
			return out
		}
	}
	for _, k := range adminHomeDeptKeys {
		for _, v := range q[k] {
			if adminHomeUUIDRe.MatchString(v) {
				out = append(out, adminHomeTarget{dept: strings.ToLower(v)})
			}
		}
	}
	return out
}

// adminHomeGate: Nachfrage nach dem Kennwort, wenn ein Administrator mit Stammabteilung einen Datensatz einer
// fremden Abteilung öffnet, ändert oder danach filtert. true = Antwort ist schon gesendet. Im Modus „report“ wird
// nur protokolliert. Lesende Aufrufe leiten zur Kennwortabfrage, schreibende (und Teilabrufe von htmx) antworten
// 403 mit Hinweis.
func (h *Handler) adminHomeGate(w http.ResponseWriter, r *http.Request, u *users.User) bool {
	if u == nil || string(u.Role) != "admin" || h.db == nil || strings.HasPrefix(r.URL.Path, "/abteilung/") {
		return false
	}
	targets := adminHomeGateTargets(r)
	if len(targets) == 0 {
		return false
	}
	mode := h.adminHomeMode(r.Context())
	fp := sessionFingerprint(r.Context())
	if mode == "off" { // ohne Cookie (Karte am Leitstand, Bearer): nur die Stammabteilung, keine Freigabe möglich
		return false
	}
	allowed, err := h.adminHomeAllowed(r.Context(), u.ID, fp)
	if err != nil {
		if mode == "on" { // Fail-closed: lieber nicht öffnen als ohne Prüfung
			h.adminHomeRefuse(w, r, http.StatusServiceUnavailable, msgAdminHomeUnread)
			return true
		}
		componentLog("rechte").Error().Err(err).Str("person", u.ID).Msg("Stammabteilung nicht lesbar")
		return false
	}
	if len(allowed) == 0 {
		return false // keine Stammabteilung: wie bisher
	}
	missing := ""
	for _, t := range targets {
		var recs []string
		if t.dept != "" {
			recs = []string{t.dept}
		} else if recs, err = h.recordDepartmentsErr(r.Context(), t.refType, t.id); err != nil {
			if mode == "on" {
				h.adminHomeRefuse(w, r, http.StatusServiceUnavailable, msgAdminHomeDeptErr)
				return true
			}
			componentLog("rechte").Error().Err(err).Str("seite", r.URL.Path).Msg("Abteilung des Eintrags nicht lesbar")
			return false
		}
		if missing = adminHomeMissing(allowed, recs); missing != "" {
			break
		}
	}
	if missing == "" {
		return false
	}
	if mode != "on" {
		adminHomeLog(u.ID, r.URL.Path)
		return false
	}
	if fp == "" { // ohne Cookie keine Freigabe möglich
			h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeBearer)
			return true
		}
		if r.Method == http.MethodGet && r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, adminHomeUnlockURL(missing, r.URL.RequestURI()), http.StatusFound)
		return true
	}
	h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeNeed)
	return true
}

// adminHomeUnlockURL: Adresse der Kennwortabfrage für die Abteilung.
func adminHomeUnlockURL(dept, next string) string {
	return "/abteilung/freigeben?dept=" + url.QueryEscape(dept) + "&next=" + url.QueryEscape(next)
}

// adminHomeRefuse: Ablehnung der Oberfläche – Text, und in der Kopfzeile X-PDH-Error für die Statusleiste.
func (h *Handler) adminHomeRefuse(w http.ResponseWriter, r *http.Request, status int, msg string) {
	msg = tr(h.requestLang(r), msg)
	setErrHead(w, msg)
	http.Error(w, msg, status)
}

// ── Schnittstelle ──

// withAPIAdminActor: die handelnde Person einer Schnittstellen-Anfrage, wenn das Token einer Administratorperson
// gehört. Bearer-Token: nur die Stammabteilung (fp leer); Cookie-Sitzung: mit dem Fingerabdruck, damit die
// Freigabe der Oberfläche auch hier gilt.
func (h *Handler) withAPIAdminActor(r *http.Request) *http.Request {
	claims, _, ok := h.apiTokenClaims(r)
	if !ok {
		return r
	}
	sub, _ := claims["sub"].(string)
	if role, _ := claims["role"].(string); sub == "" || role != "admin" {
		return r
	}
	fp := ""
	if hd := strings.TrimSpace(r.Header.Get("Authorization")); !strings.HasPrefix(hd, "Bearer ") {
		if c, err := r.Cookie("pdh_token"); err == nil && strings.TrimSpace(c.Value) != "" {
			fp = tokenFingerprint(strings.TrimSpace(c.Value))
		}
	}
	return r.WithContext(withAdminActor(r.Context(), sub, fp))
}

// adminHomeAPIGate: Datensatzwege der Schnittstelle (alle Methoden) gegen die Abteilungsgrenze. true = beantwortet.
func (h *Handler) adminHomeAPIGate(w http.ResponseWriter, r *http.Request, path string) bool {
	act, ok := adminActorOf(r.Context())
	if !ok || h.db == nil {
		return false
	}
	m := adminHomeRecordRe.FindStringSubmatch(path)
	if m == nil || h.adminHomeMode(r.Context()) != "on" {
		return false
	}
	missing, err := h.adminHomeRecordCheck(r.Context(), act.uid, act.fp, adminHomeRefType[strings.ToLower(m[1])], m[2])
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("person", act.uid).Str("pfad", path).Msg("Stammabteilung: Abteilungsgrenze nicht lesbar")
		apiAdminHomeJSON(w, http.StatusServiceUnavailable, msgAdminHomeUnread, "")
		return true
	}
	if missing == "" {
		return false
	}
	if act.fp == "" {
		apiAdminHomeJSON(w, http.StatusForbidden, msgAdminHomeBearer, "")
		return true
	}
	apiAdminHomeJSON(w, http.StatusForbidden, msgAdminHomeNeed, adminHomeUnlockURL(missing, "/"))
	return true
}

func apiAdminHomeJSON(w http.ResponseWriter, status int, msg, unlock string) {
	out := map[string]any{"success": false, "error": msg, "needs_unlock": unlock != ""}
	if unlock != "" {
		out["unlock_url"] = unlock
	}
	b, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// ── Schutz der eigenen Stammabteilung ──

const msgAdminHomeChange = "Die Stammabteilung eines Administrators ändert nur die Benutzerverwaltung mit frischer Kennwort-Bestätigung (Kennwort im Feld „Kennwort zur Bestätigung“ eingeben oder neu anmelden). Es wurde nichts gespeichert."

// adminHomeDeptChangeGuard: Ändern oder Leeren der Abteilung einer Person mit Rolle „admin“, die schon eine hat
// (auch die eigene), geht im Modus „on“ nur mit dem Recht „Benutzer verwalten“ (der Aufrufer prüft es) und frischer
// Kennwort-Bestätigung der handelnden Person – kein stilles Aufheben der Grenze über die Benutzerverwaltung. ok =
// speichern darf weiter; sonst msg. Die Änderung steht im Anmeldeprotokoll (authLog, Verfahren „stammabteilung“).
func (h *Handler) adminHomeDeptChangeGuard(r *http.Request, target *users.User, newDept string) (ok bool, msg string) {
	if target == nil || target.Role != users.RoleAdmin || strings.TrimSpace(target.Department) == "" ||
		strings.EqualFold(strings.TrimSpace(target.Department), strings.TrimSpace(newDept)) {
		return true, ""
	}
	if h.adminHomeMode(r.Context()) != "on" {
		return true, ""
	}
	actor := getUser(r)
	if actor == nil || !h.canManageUsers(r) || !h.ssoReauth(r, actor) {
		return false, tr(h.requestLang(r), msgAdminHomeChange)
	}
	authLog(r, true, "stammabteilung", target.Username, target.ID, "", "Stammabteilung geändert von „"+strings.TrimSpace(target.Department)+"“ auf „"+strings.TrimSpace(newDept)+"“")
	adminHomeCacheClear()
	return true, ""
}

// ── Schutz des Abteilungsbaums (W1) ──

const msgAdminHomeTree = "Diese Abteilung gehört zum Bereich eines Administrators mit Stammabteilung. Umhängen, Wiederbeleben und Löschen geht nur mit frischer Kennwort-Bestätigung (Kennwort im Feld „Kennwort zur Bestätigung“ eingeben oder neu anmelden). Es wurde nichts geändert."

// adminHomeDeptTreeTouched: Liegt eine der Abteilungen (oder die alte und die neue Kette) im Bereich der Stammabteilung
// eines Administrators? Betroffen sind Abteilungen, die selbst Stammabteilung sind, ihre Vorfahren und Nachfahren.
// oldIDs: Abteilungen, deren Teilbaum und Vorfahren betroffen sind; chainIDs: nur deren Vorfahren (neue Ziele).
func (h *Handler) adminHomeDeptTreeTouched(ctx context.Context, oldIDs, chainIDs []string) (bool, error) {
	if h.db == nil || len(oldIDs)+len(chainIDs) == 0 {
		return false, nil
	}
	var hit bool
	err := h.db.QueryRow(ctx, `
		WITH RECURSIVE ups(id, parent_id, depth) AS (
			SELECT id, parent_id, 0 FROM departments WHERE id::text = ANY($1)
			UNION ALL SELECT d.id, d.parent_id, ups.depth + 1 FROM departments d JOIN ups ON d.id = ups.parent_id WHERE ups.depth < 50
		), downs(id, depth) AS (
			SELECT id, 0 FROM departments WHERE id::text = ANY($2)
			UNION ALL SELECT c.id, downs.depth + 1 FROM departments c JOIN downs ON c.parent_id = downs.id WHERE downs.depth < 50
		)
		SELECT EXISTS (SELECT 1 FROM users u WHERE u.role = 'admin' AND u.department_id IS NOT NULL
		               AND (u.department_id IN (SELECT id FROM ups) OR u.department_id IN (SELECT id FROM downs)))`,
		append(append([]string{}, oldIDs...), chainIDs...), oldIDs).Scan(&hit)
	return hit, err
}

// adminHomeDeptTreeGuard: im Modus „on“ verlangen Umhängen, Wiederbeleben und Löschen einer Abteilung im Bereich der
// Stammabteilung eines Administrators die frische Kennwort-Bestätigung der handelnden Person. ok=false → msg ist
// die Ablehnung (Lesefehler sperren ebenfalls).
func (h *Handler) adminHomeDeptTreeGuard(r *http.Request, oldIDs, chainIDs []string) (ok bool, msg string) {
	if h.adminHomeMode(r.Context()) != "on" {
		return true, ""
	}
	hit, err := h.adminHomeDeptTreeTouched(r.Context(), oldIDs, chainIDs)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("Stammabteilung: Abteilungsbaum nicht lesbar")
		return false, tr(h.requestLang(r), msgAdminHomeDeptErr)
	}
	if !hit {
		return true, ""
	}
	actor := getUser(r)
	if actor == nil || !h.ssoReauth(r, actor) {
		return false, tr(h.requestLang(r), msgAdminHomeTree)
	}
	authLog(r, true, "stammabteilung", "", actor.ID, "", "Abteilungsbaum geändert (Bereich einer Stammabteilung)")
	adminHomeCacheClear()
	return true, ""
}

// adminHomeLimit: die Abteilungen (Stammabteilung samt Unterabteilungen plus Freigaben), auf die sich der handelnde
// Administrator dieser Anfrage beschränkt. nil = keine Beschränkung. Für die Abkürzungen „Administrator sieht alles“.
func (h *Handler) adminHomeLimit(r *http.Request) []string {
	u := getUser(r)
	if u == nil || u.Role != users.RoleAdmin {
		return nil
	}
	return h.adminHomeDepts(r.Context(), u.ID, string(u.Role))
}

// adminFPOf: Fingerabdruck der Sitzung, die freigeben darf – nur ein Cookie der Oberfläche. Bearer-Token (Schnittstelle,
// App, KI-Zugang) und der Copilot kennen keine Freigabe ("" = nur die Stammabteilung).
func adminFPOf(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/copilot/") || strings.HasPrefix(r.URL.Path, "/api/app/") {
		return ""
	}
	if hd := strings.TrimSpace(r.Header.Get("Authorization")); hd != "" {
		return ""
	}
	if c, err := r.Cookie("pdh_token"); err == nil && strings.TrimSpace(c.Value) != "" {
		return tokenFingerprint(strings.TrimSpace(c.Value))
	}
	return ""
}

// adminActorCtx: Kontext der Anfrage mit der handelnden Person u (für Prüfungen vor der Anmeldung der Route, etwa das
// Rechte-Tor; dort steht noch kein Akteur im Kontext).
func adminActorCtx(r *http.Request, u *users.User) context.Context {
	if u == nil || u.ID == "" {
		return r.Context()
	}
	return withAdminActor(r.Context(), u.ID, adminFPOf(r))
}

// adminHomeBodyGuard: schreibende Anfrage mit einer Anlage im Inhalt (Anlegen über die Schnittstelle, Formulare): liegt
// die Anlage außerhalb der Stammabteilung des Administrators (und ohne Freigabe), wird abgewiesen. true = beantwortet.
func (h *Handler) adminHomeBodyGuard(w http.ResponseWriter, r *http.Request) bool {
	if h.db == nil || h.users == nil || h.adminHomeMode(r.Context()) != "on" {
		return false
	}
	uid, _ := h.requestCredentials(r)
	if uid == "" {
		return false
	}
	u, err := h.users.GetByID(r.Context(), uid)
	if err != nil || u == nil || u.Role != users.RoleAdmin {
		return false
	}
	ctx := adminActorCtx(r, u)
	if len(h.adminHomeDepts(ctx, u.ID, string(u.Role))) == 0 {
		return false
	}
	in, ok := constructionRequestValues(r, constructionFieldsFor(r.URL.Path), "")
	if !ok || len(in.ids) == 0 {
		return false
	}
	fp := adminFPOf(r)
	for _, id := range in.ids {
		missing, err := h.adminHomeRecordCheck(ctx, u.ID, fp, "infrastructure", id)
		if err != nil {
			gateDeny(w, r, msgAdminHomeDeptErr, msgAdminHomeDeptErr)
			return true
		}
		if missing != "" {
			msg := msgAdminHomeNeed
			if fp == "" {
				msg = msgAdminHomeBearer
			}
			gateDeny(w, r, msg, msg)
			return true
		}
	}
	return false
}

// scopeHome: wie rbac.Scope für die handelnde Person der Anfrage, aber mit der Stammabteilung eines Administrators
// (Modus „on“): statt „überall“ nur Stammabteilung samt Unterabteilungen plus Freigaben.
func (h *Handler) scopeHome(r *http.Request, perm string) (all bool, roots []string) {
	u := getUser(r)
	if u == nil || h.rbac == nil {
		return false, nil
	}
	all, roots = h.rbac.Scope(u.ID, string(u.Role), perm)
	if lim := h.adminHomeLimit(r); all && len(lim) > 0 {
		return false, lim
	}
	return all, roots
}

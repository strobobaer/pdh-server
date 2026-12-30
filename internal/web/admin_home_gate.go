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
	"sync/atomic"
	"time"

	"pdh/internal/core/users"

	"github.com/jackc/pgx/v5"
)

// adminHomeRecordRe: Adressen von Datensätzen, die zu einer Abteilung gehören (Oberfläche und Schnittstelle).
var adminHomeRecordRe = regexp.MustCompile(`(?i)^/(faults|tickets|tasks|projects|milestones|infrastructure|kvp|it|maintenance/tasks|maintenance/plans|storage|inventory/boms|inventory|gauges|werkzeuge/kleinteile|werkzeuge|rechtsquellen/betrieb|dashboards|a|design/d|(?:work|complete)/(?:fault|ticket|task|maintenance))/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:/.*)?$`)

var adminHomeRefType = map[string]string{
	"faults": "fault", "tickets": "ticket", "tasks": "task", "projects": "project", "milestones": "milestone", "kvp": "kvp",
	"it": "it_asset", "maintenance/tasks": "maintenance_task", "maintenance/plans": "maintenance_plan",
	"infrastructure": "infrastructure", "storage": "storage", "inventory": "part", "inventory/boms": partBomRef, "gauges": gaugeRef, "werkzeuge": toolingRef, "werkzeuge/kleinteile": "part", "rechtsquellen/betrieb": companyRef, "dashboards": deptDashRef,
	// QR-Infoseite, Lesebereich und Abschluss-Assistent (0.82.308): /a/ ist eine Anlage, /work und /complete der Vorgang
	"a": "infrastructure", "design/d": docRef, // Bild-Assets eines Dokuments (design_assets.go)
	"work/fault": "fault", "work/ticket": "ticket", "work/task": "task", "work/maintenance": "maintenance_task",
	"complete/fault": "fault", "complete/ticket": "ticket", "complete/task": "task", "complete/maintenance": "maintenance_task",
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
	m   map[string]adminHomeCached
	gen uint64 // zählt jede Änderung (Freigabe, Baum, Stammabteilung): ältere Leseergebnisse werden verworfen
}{m: map[string]adminHomeCached{}}

// adminHomeCacheTTL: so lange gilt eine gelesene Abteilungsliste (die Tests setzen 0).
var adminHomeCacheTTL = 3 * time.Second

type adminHomeCached struct {
	deps  []string
	at    time.Time
	until time.Time // Ablauf der frühesten benutzten Freigabe (Null = keine)
}

func adminHomeCacheGet(key string) ([]string, bool) {
	adminHomeCache.Lock()
	defer adminHomeCache.Unlock()
	c, ok := adminHomeCache.m[key]
	if !ok || time.Since(c.at) >= adminHomeCacheTTL {
		return nil, false
	}
	if !c.until.IsZero() && !time.Now().Before(c.until) { // eine Freigabe endet nie später als ihr echter Ablauf
		delete(adminHomeCache.m, key)
		return nil, false
	}
	return c.deps, true
}

// adminHomeCacheGen: Stand des Änderungszählers – vor dem Lesen zu merken und an adminHomeCachePut zu geben.
func adminHomeCacheGen() uint64 {
	adminHomeCache.Lock()
	defer adminHomeCache.Unlock()
	return adminHomeCache.gen
}

// adminHomeCachePut: speichert nur, wenn sich seit dem Lesen (gen) nichts geändert hat (ein verspätetes Ergebnis mit
// altem Stand darf den Zwischenspeicher nicht wieder füllen).
func adminHomeCachePut(key string, deps []string, until time.Time, gen uint64) {
	adminHomeCache.Lock()
	defer adminHomeCache.Unlock()
	if gen != adminHomeCache.gen {
		return
	}
	if len(adminHomeCache.m) > 500 {
		adminHomeCache.m = map[string]adminHomeCached{}
	}
	adminHomeCache.m[key] = adminHomeCached{deps: deps, at: time.Now(), until: until}
}

// adminHomeCacheClear: verwirft den Zwischenspeicher und alle gerade laufenden Lesevorgänge. Wird nach einer
// erfolgreichen Änderung (Commit) aufgerufen, nie davor.
func adminHomeCacheClear() {
	adminHomeCache.Lock()
	adminHomeCache.m = map[string]adminHomeCached{}
	adminHomeCache.gen++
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
	return h.adminHomeBlocksResolved(ctx, uid, role, depts, nil)
}

// adminHomeBlocksResolved: wie adminHomeBlocksDepts, aber mit dem Ergebnis der Auflösung der Abteilungen. Eine
// fehlgeschlagene Auflösung (resolveErr) ist nie „abteilungslos“: für eine Person mit Grenze sperrt sie (Fail-closed).
// Im Modus „report“ wird dieselbe Entscheidung getroffen, aber nur protokolliert (vollständiger Probelauf).
func (h *Handler) adminHomeBlocksResolved(ctx context.Context, uid, role string, depts []string, resolveErr error) bool {
	allowed, mode := h.adminHomeDeptsMode(ctx, uid, role)
	if len(allowed) == 0 {
		return false
	}
	if resolveErr == nil && (len(depts) == 0 || adminHomeMissing(allowed, depts) == "") {
		return false
	}
	if mode != "on" {
		adminHomeLogCtx(ctx, uid, adminHomeRecLabel(ctx))
		return false
	}
	return true
}

// adminHomeRecordBlocked: sperrt die Abteilungsgrenze der handelnden Person diesen Datensatz? Löst sich die Abteilung
// nicht auf, sperrt es (Fail-closed). Für Ausnahmen wie „beteiligt“, die nie an der Grenze vorbei erlauben dürfen.
func (h *Handler) adminHomeRecordBlocked(ctx context.Context, uid, role, refType, id string) bool {
	d, err := h.recordDepartmentsErr(ctx, refType, id)
	return h.adminHomeBlocksResolved(ctx, uid, role, d, err)
}

// adminHomeBatchBlocks: die Entscheidung von adminHomeBlocksResolved für viele Datensätze eines Typs (Grenze einmal
// gelesen). Die Abfrage selbst meldet Fehler über ok=false, dann wird je Datensatz geprüft. Eine Kennung ohne
// Eintrag in der Sammelabfrage gilt als ungeklärt und sperrt.
func (h *Handler) adminHomeBatchBlocks(ctx context.Context, uid, role string) func(depts []string, found bool) bool {
	allowed, mode := h.adminHomeDeptsMode(ctx, uid, role)
	return func(depts []string, found bool) bool {
		// found = false: die Sammelabfrage kennt die Kennung nicht (fehlend oder unvollständig) – das ist nie
		// „abteilungslos“, sondern ungeklärt und sperrt (im Modus „report“ nur protokolliert).
		if len(allowed) == 0 {
			return false
		}
		if found && (len(depts) == 0 || adminHomeMissing(allowed, depts) == "") {
			return false
		}
		if mode != "on" {
			adminHomeLogCtx(ctx, uid, adminHomeRecLabel(ctx))
			return false
		}
		return true
	}
}

// adminHomeRestricted: gilt für die handelnde Person der Anfrage die Abteilungsgrenze?
func (h *Handler) adminHomeRestricted(r *http.Request) bool {
	u := getUser(r)
	if u == nil || !h.gateSubject(u.ID, string(u.Role)) {
		return false
	}
	return len(h.adminHomeDepts(r.Context(), u.ID, string(u.Role))) > 0
}

// adminHomeRecLabel: Bezeichnung einer Datensatz-Entscheidung im Protokoll („Datensatz <Adresse>“).
func adminHomeRecLabel(ctx context.Context) string {
	if a, ok := adminActorOf(ctx); ok && a.path != "" {
		return "Datensatz " + a.path
	}
	return "Datensatz (ohne Adresse)"
}

// adminHomeReports: Zahl der Meldungen des Probelaufs seit dem Start dieses Servers (Karte „Abteilungsgrenze“).
var adminHomeReports atomic.Int64

var adminHomeIDInPath = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// adminHomeLog: im Modus „report“ nur protokollieren (einmal je Person, Adresse und Zugangsweg), ohne Zugangsweg.
func adminHomeLog(uid, path string) { adminHomeLogWay(uid, path, "", adminHomeMsgAsk) }

// adminHomeLogCtx: wie adminHomeLog, mit dem Zugangsweg der handelnden Person aus dem Kontext (Cookie, Bearer, App,
// KI-Zugang, Karte, Copilot).
func adminHomeLogCtx(ctx context.Context, uid, path string) {
	way := ""
	if a, ok := adminActorOf(ctx); ok && a.uid == uid {
		way = a.way
	}
	adminHomeLogWay(uid, path, way, adminHomeMsgAsk)
}

// Meldetexte des Probelaufs: „fragen“ nur bei echter Ablehnung im Modus „an“, „Sicht“ bei einer gefilterten Sicht,
// die tatsächlich Abteilungen wegnähme.
const (
	adminHomeMsgAsk  = "Stammabteilung: würde nach dem Kennwort fragen"
	adminHomeMsgView = "Stammabteilung: Sicht würde eingeschränkt"
)

var (
	adminHomeNumInPath  = regexp.MustCompile(`/[0-9]+(/|$)`)
	adminHomeFileInPath = regexp.MustCompile(`^(/uploads/).+$`)
)

// adminHomeCleanPath: die Adresse fürs Protokoll – Kennungen, Zahlen und Dateinamen unter /uploads werden zu
// Platzhaltern (je Art der Adresse, nicht je Datensatz; keine Dateinamen im Protokoll).
func adminHomeCleanPath(p string) string {
	label, rest := "", p
	for _, pre := range []string{"Sicht ", "Datensatz "} {
		if strings.HasPrefix(p, pre) {
			label, rest = pre, strings.TrimPrefix(p, pre)
		}
	}
	rest = adminHomeFileInPath.ReplaceAllString(rest, "${1}{datei}")
	rest = adminHomeIDInPath.ReplaceAllString(rest, "{id}")
	for i := 0; i < 3; i++ { // überlappende Treffer („/1/2“) in mehreren Durchgängen
		rest = adminHomeNumInPath.ReplaceAllString(rest, "/{id}$1")
	}
	return label + rest
}

func adminHomeLogWay(uid, path, way, msg string) {
	path = adminHomeCleanPath(path)
	key := uid + "|" + path + "|" + way
	adminHomeReported.Lock()
	seen := adminHomeReported.m[key]
	if len(adminHomeReported.m) > 2000 {
		adminHomeReported.m = map[string]bool{}
	}
	adminHomeReported.m[key] = true
	adminHomeReported.Unlock()
	if !seen {
		adminHomeReports.Add(1)
		ev := componentLog("rechte").Info().Str("person", uid).Str("seite", path)
		if way != "" {
			ev = ev.Str("weg", way)
		}
		ev.Msg(msg)
	}
}

var adminHomeViewChecked = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

// adminHomeLogView: Probelauf einer gefilterten Sicht (Liste, Auswahl, Live-Verbindung). Gemeldet wird nur, wenn der Filter
// tatsächlich etwas wegnähme: mindestens eine aktive Abteilung liegt außerhalb der erlaubten. Die Prüfung läuft je Person,
// Adresse und Weg höchstens einmal je Minute.
func (h *Handler) adminHomeLogView(ctx context.Context, uid string, allowed []string) {
	label := adminHomeCleanPath(adminHomeViewLabel(ctx))
	way := ""
	if a, ok := adminActorOf(ctx); ok && a.uid == uid {
		way = a.way
	}
	key := uid + "|" + label + "|" + way
	adminHomeReported.Lock()
	seen := adminHomeReported.m[key]
	adminHomeReported.Unlock()
	if seen || h.db == nil {
		return
	}
	adminHomeViewChecked.Lock()
	if t, ok := adminHomeViewChecked.m[key]; ok && time.Since(t) < time.Minute {
		adminHomeViewChecked.Unlock()
		return
	}
	if len(adminHomeViewChecked.m) > 2000 {
		adminHomeViewChecked.m = map[string]time.Time{}
	}
	adminHomeViewChecked.m[key] = time.Now()
	adminHomeViewChecked.Unlock()
	var foreign bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM departments WHERE active AND id::text <> ALL($1::text[]))`, allowed).Scan(&foreign); err != nil {
		componentLog("rechte").Error().Err(err).Msg("Stammabteilung: Probelauf der Sicht nicht lesbar")
		return
	}
	if foreign {
		adminHomeLogWay(uid, label, way, adminHomeMsgView)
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
	if r.Method != http.MethodGet && !isPrintConfirm(r.Method, r.URL.Path) {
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
	if u == nil || !h.gateSubject(u.ID, string(u.Role)) || h.db == nil || strings.HasPrefix(r.URL.Path, "/abteilung/") {
		return false
	}
	// Zusatz-Administrator: Personen ändert er nur im eigenen Abteilungsbaum (extra_role_guard.go), immer – auch bei
	// Schalter „aus“ – und auf den Seiten ohne Abteilungsbezug, die sonst unbeschränkt sind.
	if u.Role != users.RoleAdmin && h.rbac != nil && h.rbac.IsExtraAdmin(u.ID) && h.extraUserRouteGuard(w, r) {
		return true
	}
	targets := adminHomeGateTargets(r)
	if len(targets) == 0 {
		return false
	}
	mode := h.adminHomeModeFor(r.Context(), u.ID)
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
		adminHomeLogCtx(r.Context(), u.ID, r.URL.Path)
		return false
	}
	if fp == "" { // ohne Cookie keine Freigabe möglich
		h.adminHomeRefuse(w, r, http.StatusForbidden, msgAdminHomeBearer)
		return true
	}
	if h.rbac != nil && h.rbac.IsExtraAdmin(u.ID) { // Zusatz-Administrator: Kennwortabfrage als Popup, die Aktion läuft danach weiter
		h.extraUnlockPopup(w, r, missing)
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
	if role, _ := claims["role"].(string); sub == "" || !h.gateSubject(sub, role) {
		return r
	}
	fp := ""
	if hd := strings.TrimSpace(r.Header.Get("Authorization")); !strings.HasPrefix(hd, "Bearer ") {
		if c, err := r.Cookie("pdh_token"); err == nil && strings.TrimSpace(c.Value) != "" {
			fp = tokenFingerprint(strings.TrimSpace(c.Value))
		}
	}
	way := adminWayBearer
	if fp != "" {
		way = adminWayCookie
	}
	return r.WithContext(withAdminActorWay(r.Context(), sub, fp, way, r.URL.Path))
}

// adminHomeAPIGate: Datensatzwege der Schnittstelle (alle Methoden) gegen die Abteilungsgrenze. true = beantwortet.
func (h *Handler) adminHomeAPIGate(w http.ResponseWriter, r *http.Request, path string) bool {
	act, ok := adminActorOf(r.Context())
	if !ok || h.db == nil {
		return false
	}
	m := adminHomeRecordRe.FindStringSubmatch(path)
	mode := h.adminHomeModeFor(r.Context(), act.uid)
	if m == nil || mode == "off" {
		return false
	}
	missing, err := h.adminHomeRecordCheck(r.Context(), act.uid, act.fp, adminHomeRefType[strings.ToLower(m[1])], m[2])
	if err != nil {
		componentLog("rechte").Error().Err(err).Str("person", act.uid).Str("pfad", path).Msg("Stammabteilung: Abteilungsgrenze nicht lesbar")
		if mode != "on" {
			return false
		}
		apiAdminHomeJSON(w, http.StatusServiceUnavailable, msgAdminHomeUnread, "")
		return true
	}
	if missing == "" {
		return false
	}
	if mode != "on" { // Probelauf: dieselbe Entscheidung, nur protokolliert
		adminHomeLogCtx(r.Context(), act.uid, path)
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

// ── Schutz der Stammabteilung und des Abteilungsbaums (W1) ──

// adminHomeQ: Abfrage in einer Transaktion oder auf dem Pool.
type adminHomeQ interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// adminHomeLockKey: Schlüssel der Sperre, die alle Änderungen am Abteilungsbaum und an Stammabteilungen ordnet
// („Prüfen und Schreiben“ geschieht unter ihr, sonst überholt eine parallele Änderung die Entscheidung).
const adminHomeLockKey int64 = 0x7064686164686d // "pdhadhm"

// adminHomeLockTx: nimmt die Sperre bis zum Ende der Transaktion; als Erstes in der Transaktion aufrufen.
func adminHomeLockTx(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, adminHomeLockKey)
	return err
}

// adminHomeLockConn: dieselbe Sperre für Schreibwege ohne eigene Transaktion (Benutzerverwaltung): hält eine eigene
// Verbindung bis release.
func (h *Handler) adminHomeLockConn(ctx context.Context) (release func(), err error) {
	c, err := h.db.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := c.Exec(ctx, `SELECT pg_advisory_lock($1)`, adminHomeLockKey); err != nil {
		c.Release()
		return nil, err
	}
	return func() {
		_, _ = c.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, adminHomeLockKey)
		c.Release()
	}, nil
}

const (
	msgAdminHomeTree = "Diese Abteilung gehört zum Bereich eines Administrators mit Stammabteilung. Umhängen, Wiederbeleben und Löschen geht nur mit frischer Kennwort-Bestätigung (Kennwort im Feld „Kennwort zur Bestätigung“ eingeben oder neu anmelden). Es wurde nichts geändert."
	// msgAdminHomeSelf: die Grenze der handelnden Person löst sich nie durch ihre eigene Freigabe auf.
	msgAdminHomeSelf = "Die eigene Stammabteilung und ihre übergeordneten Abteilungen kann ein Administrator nicht selbst umhängen oder löschen – auch nicht mit Kennwort. Das macht ein Administrator ohne Stammabteilung. Es wurde nichts geändert."
	// msgAdminHomeChange: Stammabteilung eines Administrators ändern.
	msgAdminHomeChange = "Die Stammabteilung eines Administrators ändert nur die Benutzerverwaltung mit frischer Kennwort-Bestätigung (Kennwort im Feld „Kennwort zur Bestätigung“ eingeben oder neu anmelden). Es wurde nichts gespeichert."
	// msgAdminHomeChangeSelf: die eigene Stammabteilung ändert oder leert man nicht selbst.
	msgAdminHomeChangeSelf = "Die eigene Stammabteilung kann ein Administrator nicht selbst ändern oder leeren – auch nicht mit Kennwort. Das macht ein Administrator ohne Stammabteilung. Es wurde nichts gespeichert."
	// msgAdminHomeChangeFar: ein Administrator mit Stammabteilung ändert nur Stammabteilungen innerhalb seiner Grenze.
	msgAdminHomeChangeFar = "Als Administrator mit Stammabteilung kannst du Stammabteilungen nur innerhalb deiner eigenen Abteilung (samt Freigaben) ändern – sowohl die bisherige als auch die neue Abteilung müssen dazugehören. Es wurde nichts gespeichert."
)

// msgAdminHomeHomes: die Abteilung ist Stammabteilung von Administratoren – erst umsetzen.
func msgAdminHomeHomes(names string) string {
	return "Diese Abteilung ist Stammabteilung von: " + names + ". Bitte zuerst diese Administratoren einer anderen Abteilung zuordnen (Benutzerverwaltung). Es wurde nichts gelöscht."
}

// adminHomeDeptTreeTouched: Liegt eine der Abteilungen (oder die alte und die neue Kette) im Bereich der Stammabteilung
// eines Administrators? Betroffen sind Abteilungen, die selbst Stammabteilung sind, ihre Vorfahren und Nachfahren.
// oldIDs: Abteilungen, deren Teilbaum und Vorfahren betroffen sind; chainIDs: nur deren Vorfahren (neue Ziele).
func (h *Handler) adminHomeDeptTreeTouched(ctx context.Context, q adminHomeQ, oldIDs, chainIDs []string) (bool, error) {
	if len(oldIDs)+len(chainIDs) == 0 {
		return false, nil
	}
	var hit bool
	err := q.QueryRow(ctx, `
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

// adminHomeTreeOp: eine Änderung am Abteilungsbaum. kind: "move" (Umhängen), "revive" (Wiederbeleben), "delete".
type adminHomeTreeOp struct {
	kind      string
	target    string
	newParent string
}

// adminHomeTreeDecide: die Entscheidung zu einer Änderung am Abteilungsbaum, nur aus dem Stand der Datenbank (q: in der
// Transaktion unter der Sperre). msg != "" = abzulehnen (nie mit Kennwort), needReauth = nur mit frischer Bestätigung.
func (h *Handler) adminHomeTreeDecide(ctx context.Context, q adminHomeQ, actorID string, op adminHomeTreeOp) (msg string, needReauth bool, err error) {
	var chain []string
	if op.newParent != "" {
		chain = []string{op.newParent}
	}
	hit, err := h.adminHomeDeptTreeTouched(ctx, q, []string{op.target}, chain)
	if err != nil || !hit {
		return "", false, err
	}
	// 1. Die Grenze der handelnden Person löst sich nie durch ihre eigene Freigabe auf.
	if actorID != "" {
		var self bool
		if err = q.QueryRow(ctx, `
			WITH RECURSIVE up(id, parent_id, depth) AS (
				SELECT d.id, d.parent_id, 0 FROM users u JOIN departments d ON d.id = u.department_id WHERE u.id = $1::uuid AND u.role = 'admin'
				UNION ALL SELECT p.id, p.parent_id, up.depth + 1 FROM departments p JOIN up ON p.id = up.parent_id WHERE up.depth < 50)
			SELECT EXISTS (SELECT 1 FROM up WHERE id = $2::uuid)`, actorID, op.target).Scan(&self); err != nil {
			return "", false, err
		}
		if self {
			return msgAdminHomeSelf, false, nil
		}
	}
	// 2. Eine Abteilung, die Stammabteilung eines Administrators ist, wird erst gelöscht, wenn diese umgesetzt sind.
	if op.kind == "delete" {
		var names *string
		if err = q.QueryRow(ctx, `SELECT string_agg(COALESCE(NULLIF(trim(first_name || ' ' || last_name), ''), username), ', ' ORDER BY username)
			FROM users WHERE role = 'admin' AND department_id = $1::uuid`, op.target).Scan(&names); err != nil {
			return "", false, err
		}
		if names != nil && *names != "" {
			return msgAdminHomeHomes(*names), false, nil
		}
	}
	return "", true, nil
}

// adminHomeDeptTreeGuard: im Modus „on“ verlangen Umhängen, Wiederbeleben und Löschen einer Abteilung im Bereich der
// Stammabteilung eines Administrators die frische Kennwort-Bestätigung der handelnden Person; die eigene Grenze löst
// sich nie auf, und eine Stammabteilung wird nicht gelöscht, solange Administratoren daran hängen. Aufruf in der
// Transaktion nach adminHomeLockTx (q = tx). ok=false → msg ist die Ablehnung (Lesefehler sperren ebenfalls). Im Modus
// „report“ dieselbe Entscheidung, nur protokolliert. Der Aufrufer ruft nach dem Commit adminHomeCacheClear.
func (h *Handler) adminHomeDeptTreeGuard(r *http.Request, q adminHomeQ, op adminHomeTreeOp) (ok bool, msg string) {
	actor := getUser(r)
	actorID := ""
	if actor != nil {
		actorID = actor.ID
	}
	mode := h.adminHomeModeFor(r.Context(), actorID) // Zusatz-Administrator: immer „on“
	if mode == "off" {
		return true, ""
	}
	dmsg, need, err := h.adminHomeTreeDecide(r.Context(), q, actorID, op)
	if err != nil {
		componentLog("rechte").Error().Err(err).Msg("Stammabteilung: Abteilungsbaum nicht lesbar")
		if mode != "on" {
			return true, ""
		}
		return false, tr(h.requestLang(r), msgAdminHomeDeptErr)
	}
	if dmsg != "" {
		if mode != "on" {
			adminHomeLogCtx(r.Context(), actorID, r.URL.Path+" (Abteilungsbaum)")
			return true, ""
		}
		return false, tr(h.requestLang(r), dmsg)
	}
	if !need {
		return true, ""
	}
	if mode != "on" {
		adminHomeLogCtx(r.Context(), actorID, r.URL.Path+" (Abteilungsbaum)")
		return true, ""
	}
	if actor == nil || !h.ssoReauth(r, actor) {
		return false, tr(h.requestLang(r), msgAdminHomeTree)
	}
	authLog(r, true, "stammabteilung", "", actor.ID, "", "Abteilungsbaum geändert (Bereich einer Stammabteilung)")
	return true, ""
}

// adminHomeDeptChangeGuard: Ändern oder Leeren der Abteilung einer Person mit Rolle „admin“, die schon eine hat. Der
// Aufrufer hält die Sperre (adminHomeLockConn oder adminHomeLockTx); der aktuelle Stand wird hier unter ihr neu gelesen.
// Im Modus „on“:
//   - nur mit dem Recht „Benutzer verwalten“ (canManageUsers) und frischer Kennwort-Bestätigung der handelnden Person;
//   - die eigene Stammabteilung ändert oder leert die Person nie selbst (auch nicht mit Kennwort);
//   - ein Administrator mit Stammabteilung ändert die eines anderen nur, wenn die bisherige und die neue Abteilung in
//     seiner eigenen Grenze (samt Freigaben) liegen.
//
// ok = speichern darf weiter; sonst msg. Die Änderung steht im Anmeldeprotokoll (authLog, Verfahren „stammabteilung“).
// Im Modus „report“ dieselbe Entscheidung, nur protokolliert. Nach dem Speichern ruft der Aufrufer adminHomeCacheClear.
func (h *Handler) adminHomeDeptChangeGuard(r *http.Request, q adminHomeQ, targetID, newDept, newRole string) (ok bool, msg string) {
	ctx := r.Context()
	mode := h.adminHomeMode(ctx)
	if mode == "off" || targetID == "" {
		return true, ""
	}
	var role string
	var oldHome *string
	if err := q.QueryRow(ctx, `SELECT role::text, department_id::text FROM users WHERE id = $1::uuid`, targetID).Scan(&role, &oldHome); err != nil {
		if isNoRows(err) {
			return true, ""
		}
		componentLog("rechte").Error().Err(err).Msg("Stammabteilung: Person nicht lesbar")
		return mode != "on", tr(h.requestLang(r), msgAdminHomeDeptErr)
	}
	// Die Rolle zählt unter der Sperre: Administrator ist die Person jetzt oder wird es mit diesem Speichern.
	isAdmin, becomes := role == "admin", newRole == "admin" && role != "admin"
	if !isAdmin && !becomes {
		return true, ""
	}
	oldID := oldHome
	if oldID != nil && *oldID == "" {
		oldID = nil
	}
	// die neue Abteilung (Name wie im Formular) als Kennung
	newID := ""
	if n := strings.TrimSpace(newDept); n != "" {
		if err := q.QueryRow(ctx, `SELECT id::text FROM departments WHERE active AND lower(name) = lower($1)`, n).Scan(&newID); err != nil && !isNoRows(err) {
			componentLog("rechte").Error().Err(err).Msg("Stammabteilung: neue Abteilung nicht lesbar")
			return mode != "on", tr(h.requestLang(r), msgAdminHomeDeptErr)
		}
	}
	if isAdmin && oldID == nil && newID == "" {
		return true, "" // weiterhin ohne Stammabteilung
	}
	if isAdmin && oldID != nil && newID != "" && strings.EqualFold(newID, *oldID) {
		return true, "" // unverändert
	}
	deny := func(m string) (bool, string) {
		if mode != "on" {
			adminHomeLogCtx(ctx, targetID, r.URL.Path+" (Stammabteilung)")
			return true, ""
		}
		return false, tr(h.requestLang(r), m)
	}
	actor := getUser(r)
	if actor == nil {
		return deny(msgAdminHomeChange)
	}
	if lim, _ := h.adminHomeDeptsMode(ctx, actor.ID, string(actor.Role)); len(lim) > 0 {
		if strings.EqualFold(actor.ID, targetID) {
			return deny(msgAdminHomeChangeSelf)
		}
		// Beide Seiten muessen in der eigenen Grenze liegen: die bisherige (wenn es eine gibt) und eine
		// konkrete neue - Leeren oder eine unbekannte Abteilung entlaesst aus der Grenze.
		if oldID != nil && adminHomeMissing(lim, []string{strings.ToLower(*oldID)}) != "" || newID == "" ||
			adminHomeMissing(lim, []string{strings.ToLower(newID)}) != "" {
			return deny(msgAdminHomeChangeFar)
		}
	}
	if becomes || oldID == nil {
		return true, "" // wer noch keine Stammabteilung hat oder erst Administrator wird, bekommt sie ohne Huerde (das verengt nur)
	}
	if !h.canManageUsers(r) || !h.ssoReauth(r, actor) {
		return deny(msgAdminHomeChange)
	}
	if mode == "on" {
		authLog(r, true, "stammabteilung", "", targetID, "", "Stammabteilung geändert auf „"+strings.TrimSpace(newDept)+"“")
	}
	return true, ""
}

// adminHomeLimit: die Abteilungen (Stammabteilung samt Unterabteilungen plus Freigaben), auf die sich der handelnde
// Administrator dieser Anfrage beschränkt. nil = keine Beschränkung. Für die Abkürzungen „Administrator sieht alles“.
func (h *Handler) adminHomeLimit(r *http.Request) []string {
	u := getUser(r)
	if u == nil || !h.gateSubject(u.ID, string(u.Role)) {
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
	return withAdminActorWay(r.Context(), u.ID, adminFPOf(r), adminWayOf(r), r.URL.Path)
}

// adminWayOf: Zugangsweg einer Anfrage fürs Protokoll des Probelaufs.
func adminWayOf(r *http.Request) string {
	switch {
	case adminFPOf(r) != "":
		return adminWayCookie
	case strings.HasPrefix(r.URL.Path, "/copilot/"):
		return adminWayCopilot
	case strings.HasPrefix(r.URL.Path, "/api/app/"):
		return adminWayApp
	}
	return adminWayBearer
}

// adminHomeBodyDeptFields: Felder einer Schreibanfrage, die unmittelbar eine Abteilung nennen.
var adminHomeBodyDeptFields = []string{"department_id", "abteilung_id", "department", "abteilung", "dept", "dept_id", "owner_department_id", "target_department_id"}

// adminHomeBodyGuard: schreibende Anfrage mit einer Anlage oder Abteilung im Inhalt (Anlegen über die Schnittstelle,
// Formulare): liegt das Ziel außerhalb der Stammabteilung des Administrators (und ohne Freigabe), wird abgewiesen.
// Fail-closed für Administratoren mit Stammabteilung: nicht ladbare Person, unlesbarer, zu großer oder zu tief
// verschachtelter Inhalt und nicht prüfbare Ziele werden abgewiesen; schon erkannte fremde Ziele zählen auch dann.
// Im Modus „report“ derselbe Ablauf, nur protokolliert. true = beantwortet.
func (h *Handler) adminHomeBodyGuard(w http.ResponseWriter, r *http.Request) bool {
	if h.db == nil || h.users == nil {
		return false
	}
	uid, _ := h.requestCredentials(r)
	if uid == "" {
		return false // ohne Anmeldedaten lehnt die Route selbst ab
	}
	mode := h.adminHomeModeFor(r.Context(), uid)
	if mode == "off" {
		return false
	}
	deny := func(msg string) bool {
		if mode != "on" {
			adminHomeLogCtx(r.Context(), uid, r.URL.Path+" (Inhalt)")
			return false
		}
		gateDeny(w, r, msg, msg)
		return true
	}
	u, err := h.loadPerson(r.Context(), uid)
	if err != nil || u == nil {
		componentLog("rechte").Error().Err(err).Str("person", uid).Msg("Stammabteilung: Person der Schreibanfrage nicht ladbar")
		return deny(msgAdminHomeUnread)
	}
	if !h.gateSubject(u.ID, string(u.Role)) {
		return false
	}
	ctx := adminActorCtx(r, u)
	allowed, _ := h.adminHomeDeptsMode(ctx, u.ID, string(u.Role))
	if len(allowed) == 0 {
		return false
	}
	fp := adminFPOf(r)
	need := msgAdminHomeNeed
	if fp == "" {
		need = msgAdminHomeBearer
	}
	in, ok := constructionRequestValues(r, constructionFieldsFor(r.URL.Path), "")
	for _, id := range in.ids {
		missing, err := h.adminHomeRecordCheck(ctx, u.ID, fp, "infrastructure", id)
		if err != nil {
			return deny(msgAdminHomeDeptErr)
		}
		if missing != "" {
			return deny(need)
		}
	}
	if !ok { // Inhalt nicht lesbar (zu groß, zu tief, Lesefehler): ein Ziel darin ließe sich nicht prüfen
		if in.tooDeep {
			return deny(msgConstructionTooDeep)
		}
		return deny(msgConstructionBodyTooLarge)
	}
	// Abteilungen im Inhalt (nicht auf Seiten ohne Abteilung: Benutzer, Einstellungen, Rechte, Abteilungsbaum)
	for _, p := range adminHomeNoDeptPaths {
		if r.URL.Path == p || strings.HasPrefix(r.URL.Path, p+"/") || strings.HasPrefix(r.URL.Path, "/admin/") || strings.HasPrefix(r.URL.Path, "/api/v1"+p) {
			return false
		}
	}
	din, _ := constructionRequestValues(r, adminHomeBodyDeptFields, "")
	for _, d := range din.ids {
		if adminHomeMissing(allowed, []string{strings.ToLower(d)}) != "" {
			return deny(need)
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
	return h.adminHomeCut(r, perm, all, roots)
}

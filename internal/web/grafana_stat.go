package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

// Bereichs-Dashboards (Paket G1, 0.82.373): Die mitgelieferten Dashboards lesen nur noch geprüfte Sichten (Schema stat,
// Migration 453). Wer die Statistik sehen darf, sieht alles darin (keine Abteilungsgrenze, Entscheidung des Anwenders
// 22.12.2026). Personenbezogene Auswertungen liegen in einer eigenen Datenquelle („PDH Personen“, Schema stat_person) und
// brauchen das Recht statistics.persons; Wandbildschirme (Terminal-Sitzung mit dem Recht statistics.wall) sehen nur die
// ausdrücklich freigegebenen Dashboards (Tabelle statistics_wall). Die Grenze steht serverseitig im Durchreicher
// (grafana_proxy.go → grafanaGuard) – nicht in Grafana-Variablen oder ausgeblendeten Panels.

const (
	permStatPersons = "statistics.persons"
	permStatWall    = "statistics.wall"
	permStatEdit    = "statistics.edit" // Dashboards in Grafana bearbeiten (Editor)

	grafanaStatDS   = "pdh-stat"        // geprüfte Sichten (Schema stat)
	grafanaPersonDS = "pdh-stat-person" // personenbezogene Sichten (Schema stat_person)
	grafanaExprDS   = "__expr__"        // Grafanas Rechenausdrücke über die Ergebnisse anderer Abfragen
	// Anzeigename der personenbezogenen Datenquelle (Abfragen können sie auch über den Namen nennen)
	grafanaPersonDSName = "PDH Personen"
	// Serverauslastung (Stufe 3): eigene Datenquelle, die das PDH selbst in Grafana anlegt (grafana_load.go)
	grafanaLoadDS     = "pdh-server-load"
	grafanaLoadDSName = "PDH Serverauslastung"
	grafanaLoadUID    = "pdh-serverauslastung"
)

// grafanaLoadDashboards: nur mit system.load_view; nie am Wandbildschirm.
var grafanaLoadDashboards = map[string]bool{grafanaLoadUID: true}

// grafanaPersonDashboards: Dashboards mit Personenbezug (Ordner „PDH Personen“, grafana/provisioning/dashboards-personen).
// TestGrafanaStatDashboards hält die Liste und die Dateien gleich.
var grafanaPersonDashboards = map[string]bool{"pdh-personen-zeit": true}

// grafanaAccess: was die Person in Grafana darf (jede Anfrage neu aus den Rechten berechnet, nie gemerkt).
type grafanaAccess struct {
	View    bool // Statistik ansehen (überall)
	Persons bool // dazu personenbezogene Auswertungen
	Wall    bool // nur freigegebene Dashboards (Wandbildschirm), ohne die Statistik zu sehen
	Edit    bool // bearbeiten (Grafana Editor/Admin); nur damit ist die Datenquelle „PDH“ offen
	Load    bool // Serverauslastung ansehen (system.load_view), Dashboard und Datenquelle
	// Restricted: sieht nur die eigene Abteilung (Statistik ohne Bearbeitungsrecht), siehe grafana_dept.go
	Restricted bool
	// Area: Rechte der Fachbereiche Lager, Bestellungen, Messmittel, Werkzeugkosten; dept: Abteilung der Person dafür (grafana_area.go)
	Area grafanaAreaRights
	dept string
}

func (h *Handler) grafanaAccessFor(r *http.Request) grafanaAccess {
	a := grafanaAccess{View: h.canStatistics(r)}
	a.Wall = !a.View && h.hasPermEverywhere(r, permStatWall)
	a.Edit = a.View && h.grafanaRole(r) != "Viewer"
	a.Restricted = a.View && !a.Edit
	// personenbezogene Auswertungen gibt es nicht je Abteilung: nur mit Sicht auf alles
	a.Persons = a.Edit && h.hasPermEverywhere(r, permStatPersons)
	a.Load = a.View && h.canViewLoad(r)                                          // wie die Seite: überall, nie in der Kurzsitzung am Leitstand
	if !strings.HasPrefix(path.Clean(r.URL.Path), grafanaProxyPath+"/public/") { // Programmdateien von Grafana brauchen sie nicht
		h.grafanaAreaAccess(r, &a)
	}
	return a
}

// statisticsWallUIDs: die für Wandbildschirme freigegebenen Dashboards (nie ein personenbezogenes).
func (h *Handler) statisticsWallUIDs(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT uid FROM statistics_wall`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var uid string
		if rows.Scan(&uid) == nil && !grafanaPersonDashboards[uid] && !grafanaLoadDashboards[uid] && !grafanaAreaDash(uid) {
			out[uid] = true
		}
	}
	return out
}

// grafanaDsQueryMax: größte Abfrage, die der Durchreicher an /api/ds/query prüft.
const grafanaDsQueryMax = 1 << 20

// grafanaIsDsQuery: der Aufruf, dessen Inhalt geprüft wird (Datenabfrage der Panels).
func grafanaIsDsQuery(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.TrimPrefix(path.Clean(r.URL.Path), grafanaProxyPath) == "/api/ds/query"
}

// grafanaReadBody liest die Abfrage (begrenzt) und legt sie für die Weiterleitung zurück.
func grafanaReadBody(r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r.Body, grafanaDsQueryMax+1))
	_ = r.Body.Close()
	if err != nil || len(b) > grafanaDsQueryMax {
		return nil, false
	}
	b = grafanaDropDsIDs(b)
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	return b, true
}

// grafanaDropDsIDs: Grafana 13 schickt neben datasource.uid noch die laufende Nummer (datasourceId). Nummern sind nicht
// prüfbar; wo die Kennung dabeisteht, fällt die Nummer weg. Abfragen nur mit Nummer bleiben unverändert (abgelehnt).
func grafanaDropDsIDs(body []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v map[string]any
	if dec.Decode(&v) != nil || dec.More() {
		return body
	}
	queries, _ := v["queries"].([]any)
	changed := false
	for _, q := range queries {
		m, _ := q.(map[string]any)
		ds, _ := m["datasource"].(map[string]any)
		if uid, _ := ds["uid"].(string); uid == "" {
			continue
		}
		for k := range m {
			if strings.EqualFold(k, "datasourceId") {
				delete(m, k)
				changed = true
			}
		}
	}
	if !changed {
		return body
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return body
	}
	return out.Bytes()
}

// grafanaPathOf: bereinigter Pfad ohne „/grafana“ und seine Teile; beim Bild einer Seite (/render/…) der Pfad dieser Seite.
func grafanaPathOf(rawPath string) (string, []string) {
	p := path.Clean("/" + strings.TrimPrefix(strings.TrimPrefix(rawPath, grafanaProxyPath), "/"))
	seg := strings.Split(strings.Trim(p, "/"), "/")
	if grafanaIsRender(rawPath) {
		seg = seg[1:]
		p = "/" + strings.Join(seg, "/")
	}
	return p, seg
}

// grafanaIsRender: Bild einer Seite. Grafana ruft sie dafür selbst auf, am Durchreicher vorbei (grafanaRenderDenied).
func grafanaIsRender(rawPath string) bool {
	p := path.Clean("/" + strings.TrimPrefix(strings.TrimPrefix(rawPath, grafanaProxyPath), "/"))
	return strings.HasPrefix(strings.ToLower(p), "/render/")
}

// grafanaGuard entscheidet am Aufruf allein, ob er durchgereicht wird; was nur Grafana weiß (Inhalt von Momentaufnahmen und
// öffentlichen Dashboards, laufende Nummern), prüft danach grafanaContentCheck.
// body: Inhalt bei Abfragen und ändernden Aufrufen. wall: die freigegebenen Dashboards (nur für Wandbildschirme gebraucht).
func grafanaGuard(method, rawPath string, body []byte, a grafanaAccess, wall map[string]bool) (bool, string) {
	p, seg := grafanaPathOf(rawPath)
	// Dashboard-Kennung aus dem Pfad: /d/<uid>, /d-solo/<uid>, /api/dashboards/uid/<uid>[/…]
	uid := ""
	switch {
	case len(seg) >= 2 && (seg[0] == "d" || seg[0] == "d-solo"):
		uid = seg[1]
	case len(seg) >= 4 && seg[0] == "api" && seg[1] == "dashboards" && seg[2] == "uid":
		uid = seg[3]
	}
	// Grafana 13: /apis/dashboard.grafana.app/<Fassung>/…/dashboards[/<uid>[/dto]]
	if len(seg) >= 3 && seg[0] == "apis" && seg[1] == "dashboard.grafana.app" {
		if i := slices.Index(seg, "dashboards"); i >= 0 && i+1 < len(seg) {
			uid = seg[i+1]
		} else if i >= 0 && !a.Persons && strings.EqualFold(method, http.MethodGet) {
			return false, "Liste aller Dashboards samt Inhalt"
		} else if i >= 0 && !a.Load && slices.Contains(seg[:i], "watch") {
			return false, "laufende Beobachtung aller Dashboards samt Inhalt" // die Liste selbst: grafanaListWithoutLoad
		}
	}
	if uid != "" && grafanaPersonDashboards[strings.ToLower(uid)] && !a.Persons {
		return false, "personenbezogenes Dashboard"
	}
	if uid != "" && grafanaLoadDashboards[strings.ToLower(uid)] && !a.Load {
		return false, "Serverauslastung"
	}
	if !a.mayDash(uid) {
		return false, "Dashboard braucht das Recht des Fachbereichs"
	}
	lp := strings.ToLower(p)
	named := strings.ReplaceAll(lp, "%20", " ")
	if grafanaIsHidden(named) {
		return false, grafanaWhyHidden
	}
	if !a.Persons {
		// Wege, die ein personenbezogenes Dashboard oder dessen Datenquelle über Namen oder Nummer erreichen
		for _, pre := range []string{"/api/dashboards/db/", "/dashboard/db/", "/api/dashboards/id/", "/api/datasources/proxy/", "/api/datasources/name/", "/api/datasources/id/"} {
			if strings.HasPrefix(lp, pre) {
				return false, "Datenquelle oder Dashboard über Namen/Nummer"
			}
		}
		if strings.Contains(lp, grafanaPersonDS) || strings.Contains(named, strings.ToLower(grafanaPersonDSName)) {
			return false, "personenbezogene Datenquelle"
		}
		if len(seg) >= 3 && seg[0] == "api" && seg[1] == "datasources" && isAllDigits(seg[2]) {
			return false, "Datenquelle über Nummer"
		}
	}
	if !a.Load && (strings.Contains(lp, grafanaLoadDS) || strings.Contains(named, strings.ToLower(grafanaLoadDSName)) ||
		strings.HasPrefix(lp, "/api/dashboards/db/serverauslastung") || strings.HasPrefix(lp, "/dashboard/db/serverauslastung")) {
		return false, "Datenquelle der Serverauslastung"
	}
	// Grafana fragt seine Schalter per POST ab; gelesen wird dabei nur
	if strings.EqualFold(method, http.MethodPost) && len(seg) >= 2 && seg[0] == "apis" && seg[1] == "features.grafana.app" &&
		strings.HasSuffix(p, "/ofrep/v1/evaluate/flags") {
		return true, ""
	}
	if a.Wall {
		return grafanaWallAllowed(method, p, seg, uid, body, wall)
	}
	if !a.Edit {
		if ok, why := grafanaViewerAllowed(method, p, seg, body, a); !ok {
			return false, why
		}
	}
	if grafanaQueryPath(method, p) {
		refs, ok := grafanaDsRefs(body)
		if !ok {
			return false, "Abfrage nicht lesbar"
		}
		if why := refs.areaDenied(a); why != "" {
			return false, why
		}
		if !a.Persons && refs.person {
			return false, "personenbezogene Datenquelle"
		}
		if !a.Load && refs.load {
			return false, "Datenquelle der Serverauslastung"
		}
		if !a.Persons && refs.byID { // mit Personenrecht klärt grafanaContentCheck die Nummer
			return false, "Datenquelle über Nummer"
		}
		return true, ""
	}
	return grafanaWriteAllowed(method, lp, body, a)
}

// grafanaQueryPath: die Datenabfragen – der bisherige Weg und die neue Abfrage-API.
func grafanaQueryPath(method, p string) bool {
	return strings.EqualFold(method, http.MethodPost) && (p == "/api/ds/query" || strings.HasPrefix(p, "/apis/query.grafana.app/"))
}

// grafanaWrites: Aufrufe, die etwas ändern oder anstoßen.
func grafanaWrites(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// grafanaWriteAllowed: auch Speichern, Alarmregeln und Alarmproben dürfen keine gesperrte Datenquelle nennen. Das gilt auch mit
// allen Rechten: Was gespeichert ist, fragt Grafana später ohne das PDH ab (öffentliche Dashboards, Alarme).
// Alarme auf der Serverauslastung gibt es gar nicht: Ihr Stand trüge die Werte zu allen (das PDH warnt selbst).
func grafanaWriteAllowed(method, lp string, body []byte, a grafanaAccess) (bool, string) {
	dashboards := strings.HasPrefix(lp, "/api/dashboards/") || strings.HasPrefix(lp, "/apis/dashboard.grafana.app/")
	alert := !dashboards && grafanaAlertPath(lp)
	if !grafanaWrites(method) || len(body) == 0 || grafanaIsUpload(lp) { // Dateien: grafanaUploadDenied
		return true, ""
	}
	refs, ok := grafanaWriteRefs(method, lp, body)
	switch {
	case !ok && a.All() && strings.HasPrefix(lp, "/api/datasources/") && (strings.Contains(lp, "/resources/") || strings.Contains(lp, "/proxy/")):
		return true, "" // Abfrage an eine eigene Quelle, z. B. als Formular: gespeichert wird dabei nichts
	case !ok:
		return false, "Inhalt nicht vollständig lesbar"
	case refs.hidden:
		return false, grafanaWhyHidden
	case refs.load && (!a.Load || alert):
		return false, "Datenquelle der Serverauslastung"
	case refs.person && !a.Persons:
		return false, "personenbezogene Datenquelle"
	}
	return true, ""
}

// grafanaAlertPath: Wege der Alarmregeln (alte und neue Schnittstelle, Bereitstellung, Umwandlung aus Prometheus).
func grafanaAlertPath(lp string) bool {
	return strings.Contains(lp, "ruler") || strings.Contains(lp, "provisioning") || strings.Contains(lp, "alert") ||
		strings.Contains(lp, "/convert/") || strings.HasPrefix(lp, "/api/v1/") // auch Proben (eval, rule/test)
}

// grafanaViewerAllowed: ohne Bearbeitungsrecht nur die geprüften Statistik-Datenquellen; schreibend nur, was Grafana
// zum Anzeigen braucht. Die Datenquelle „PDH“ (Rohtabellen) erreicht so niemand über Abfragen oder Nebenwege.
func grafanaViewerAllowed(method, p string, seg []string, body []byte, a grafanaAccess) (bool, string) {
	allowed := func(uid string) bool {
		for i, def := range grafanaAreas {
			if uid == def.ds {
				return a.Area[i].May
			}
		}
		return uid == grafanaStatDS || uid == grafanaPersonDS || uid == grafanaExprDS || (a.Load && uid == grafanaLoadDS)
	}
	if len(seg) >= 3 && seg[0] == "api" && seg[1] == "datasources" {
		if seg[2] != "uid" || len(seg) != 4 || !allowed(seg[3]) {
			return false, "nur die Statistik-Datenquellen"
		}
	}
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true, ""
	}
	switch {
	case p == "/api/ds/query" && strings.EqualFold(method, http.MethodPost):
		return grafanaViewerQuery(body, allowed)
	case p == "/api/frontend-metrics", p == "/api/user/preferences", p == "/api/short-urls",
		strings.HasPrefix(p, "/api/user/stars/"), strings.HasPrefix(p, "/api/live/"):
		return true, ""
	}
	return false, "zum Ändern fehlt das Bearbeitungsrecht"
}

// grafanaViewerQuery: jede Abfrage nennt selbst eine erlaubte Datenquelle (sonst gälte die Vorgabe „PDH“), und
// nirgends im Aufruf steht eine andere.
func grafanaViewerQuery(body []byte, allowed func(string) bool) (bool, string) {
	const why = "nur die Statistik-Datenquellen"
	var q struct {
		Queries []map[string]json.RawMessage `json:"queries"`
	}
	refs, ok := grafanaDsRefs(body)
	if !ok || refs.byID || json.Unmarshal(body, &q) != nil || len(q.Queries) == 0 {
		return false, why
	}
	for _, one := range q.Queries {
		var ds struct {
			UID string `json:"uid"`
		}
		if json.Unmarshal(one["datasource"], &ds) != nil || !allowed(ds.UID) {
			return false, why
		}
	}
	for _, uid := range refs.uids {
		if !allowed(uid) && uid != grafanaPersonDSName {
			return false, why
		}
	}
	return true, ""
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// grafanaWallAllowed: Wandbildschirm – nur die freigegebenen Dashboards und was Grafana zum Anzeigen braucht.
func grafanaWallAllowed(method, p string, seg []string, uid string, body []byte, wall map[string]bool) (bool, string) {
	get := method == http.MethodGet || method == http.MethodHead
	switch {
	case uid != "":
		if !get || !wall[uid] {
			return false, "Dashboard nicht für Wandbildschirme freigegeben"
		}
		return true, ""
	case p == "/api/ds/query" && method == http.MethodPost:
		refs, ok := grafanaDsRefs(body)
		if !ok || refs.person || refs.byID || len(refs.uids) == 0 {
			return false, "Abfrage nicht erlaubt"
		}
		for _, u := range refs.uids {
			if u != grafanaStatDS {
				return false, "nur die Statistik-Datenquelle"
			}
		}
		return true, ""
	case !get:
		return false, "nur lesen"
	case strings.HasPrefix(p, "/public/"), strings.HasPrefix(p, "/avatar/"), p == "/api/health", p == "/api/frontend/settings",
		p == "/api/user", p == "/api/org", p == "/api/user/preferences", p == "/api/user/orgs", p == "/api/user/auth-tokens",
		strings.HasPrefix(p, "/api/access-control/"), strings.HasPrefix(p, "/api/plugins/"), strings.HasPrefix(p, "/api/live/"),
		p == "/api/annotations", p == "/api/prometheus/grafana/api/v1/rules", p == "/logout",
		p == "/apis/dashboard.grafana.app": // Wegweiser zu den Fassungen
		return true, ""
	}
	return false, "für Wandbildschirme nicht vorgesehen"
}

// grafanaEmbedPath: Pfad eines Dashboards aus seiner Adresse (/d/<uid>/…), "" wenn keine Kennung erkennbar ist.
func grafanaUIDFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	seg := strings.Split(strings.Trim(strings.TrimPrefix(path.Clean("/"+u.Path), grafanaProxyPath), "/"), "/")
	if len(seg) >= 2 && (seg[0] == "d" || seg[0] == "d-solo") {
		return seg[1]
	}
	return ""
}

// statisticsPersonsForUID: „Personenbezogene Statistik“ überall – für eine Person ohne Anfrage (Widgets).
func (h *Handler) statisticsPersonsForUID(ctx context.Context, uid string) bool {
	if h.rbac == nil || uid == "" || h.db == nil {
		return false
	}
	var role string
	if h.db.QueryRow(ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid AND active`, uid).Scan(&role) != nil {
		return false
	}
	role = h.limitRole(ctx, uid, role)
	if !h.rbac.HasPermissionForUser(uid, role, permStatPersons) || !h.statisticsAllForUID(ctx, uid) {
		return false
	}
	all, _ := h.rbac.Scope(uid, role, permStatPersons)
	if !all && role != "admin" {
		return false
	}
	// wie in grafanaAccessFor: nur mit Sicht auf alle Abteilungen (Bearbeitungsrecht)
	edit, _ := h.rbac.Scope(uid, role, permStatEdit)
	return role == "admin" || (edit && h.rbac.HasPermissionForUser(uid, role, permStatEdit))
}

// statisticsWallForUID: Recht „Wandbildschirm“ überall – für eine Person ohne Anfrage (Terminal-Sitzung, Leitstand).
func (h *Handler) statisticsWallForUID(ctx context.Context, uid string) bool {
	if h.rbac == nil || uid == "" || h.db == nil {
		return false
	}
	var role string
	if h.db.QueryRow(ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid AND active`, uid).Scan(&role) != nil {
		return false
	}
	role = h.limitRole(ctx, uid, role)
	if !h.rbac.HasPermissionForUser(uid, role, permStatWall) {
		return false
	}
	all, _ := h.rbac.Scope(uid, role, permStatWall)
	return all || role == "admin"
}

// serverLoadForUID: „Serverauslastung ansehen“ überall – für eine Person ohne Anfrage (Widgets).
func (h *Handler) serverLoadForUID(ctx context.Context, uid string) bool {
	if h.rbac == nil || uid == "" || h.db == nil {
		return false
	}
	var role string
	if h.db.QueryRow(ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid AND active`, uid).Scan(&role) != nil {
		return false
	}
	role = h.limitRole(ctx, uid, role)
	if !h.rbac.HasPermissionForUser(uid, role, permLoadView) {
		return false
	}
	all, _ := h.rbac.Scope(uid, role, permLoadView)
	return all || role == "admin"
}

// grafanaMayShow: darf die Person dieses Dashboard (Kennung dash) in einem Widget, einer Folie oder am Wandbildschirm
// sehen? Statistik überall: ja, personenbezogene nur mit statistics.persons. Sonst nur ein freigegebenes Dashboard mit dem
// Recht für Wandbildschirme. Die Anmeldung an Grafana selbst prüft der Durchreicher (grafanaGuard) noch einmal.
func (h *Handler) grafanaMayShow(ctx context.Context, userID, dash string) bool {
	if h.statisticsAllForUID(ctx, userID) {
		if grafanaPersonDashboards[strings.ToLower(dash)] {
			return h.statisticsPersonsForUID(ctx, userID)
		}
		if grafanaLoadDashboards[strings.ToLower(dash)] {
			return h.serverLoadForUID(ctx, userID)
		}
		if i, ok := grafanaAreaDashboards[strings.ToLower(dash)]; ok {
			return h.grafanaAreaForUID(ctx, userID, i)
		}
		return true
	}
	return dash != "" && h.statisticsWallForUID(ctx, userID) && h.statisticsWallUIDs(ctx)[dash]
}

// grafanaSlidesAllOnWall: zeigen alle Grafana-Folien der Liste ein für Wandbildschirme freigegebenes Dashboard?
func (h *Handler) grafanaSlidesAllOnWall(ctx context.Context, list []terminalSlide) bool {
	wall := h.statisticsWallUIDs(ctx)
	n := 0
	for _, s := range list {
		if s.Kind != slideKindGrafana {
			continue
		}
		n++
		if uid := grafanaUIDFromURL(s.URL); uid == "" || !wall[uid] {
			return false
		}
	}
	return n > 0
}

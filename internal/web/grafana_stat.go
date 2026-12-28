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
}

func (h *Handler) grafanaAccessFor(r *http.Request) grafanaAccess {
	a := grafanaAccess{View: h.canStatistics(r)}
	a.Wall = !a.View && h.hasPermEverywhere(r, permStatWall)
	a.Edit = a.View && h.grafanaRole(r) != "Viewer"
	a.Restricted = a.View && !a.Edit
	// personenbezogene Auswertungen gibt es nicht je Abteilung: nur mit Sicht auf alles
	a.Persons = a.Edit && h.hasPermEverywhere(r, permStatPersons)
	a.Load = a.View && h.canViewLoad(r) // wie die Seite: überall, nie in der Kurzsitzung am Leitstand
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
		if rows.Scan(&uid) == nil && !grafanaPersonDashboards[uid] && !grafanaLoadDashboards[uid] {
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

// grafanaGuard entscheidet, ob ein Aufruf an Grafana durchgereicht wird. p ist der Pfad ohne Anfangsteil „/grafana“.
// body nur bei /api/ds/query. wall: die freigegebenen Dashboards (nur für Wandbildschirme gebraucht).
func grafanaGuard(method, rawPath string, body []byte, a grafanaAccess, wall map[string]bool) (bool, string) {
	p := path.Clean("/" + strings.TrimPrefix(strings.TrimPrefix(rawPath, grafanaProxyPath), "/"))
	seg := strings.Split(strings.Trim(p, "/"), "/")
	if len(seg) > 1 && seg[0] == "render" { // Bild eines Dashboards
		seg = seg[1:]
	}
	full := a.Persons && a.Load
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
		}
	}
	if uid != "" && grafanaPersonDashboards[strings.ToLower(uid)] && !a.Persons {
		return false, "personenbezogenes Dashboard"
	}
	if uid != "" && grafanaLoadDashboards[strings.ToLower(uid)] && !a.Load {
		return false, "Serverauslastung"
	}
	lp := strings.ToLower(p)
	named := strings.ReplaceAll(lp, "%20", " ")
	if !full {
		// Momentaufnahmen und öffentliche Dashboards tragen Werte ohne Datenquelle
		for _, pre := range []string{"/api/snapshots", "/api/dashboard/snapshots", "/dashboard/snapshot", "/apis/dashboardsnapshot.grafana.app",
			"/api/public/", "/public-dashboards"} {
			if strings.HasPrefix(lp, pre) {
				return false, "Momentaufnahme oder öffentliches Dashboard"
			}
		}
		// Wege, die ein gesperrtes Dashboard oder dessen Datenquelle über Namen oder Nummer erreichen
		for _, pre := range []string{"/api/dashboards/db/", "/dashboard/db/", "/api/dashboards/id/", "/api/datasources/proxy/", "/api/datasources/name/", "/api/datasources/id/"} {
			if strings.HasPrefix(lp, pre) {
				return false, "Datenquelle oder Dashboard über Namen/Nummer"
			}
		}
		if !a.Persons && (strings.Contains(lp, grafanaPersonDS) || strings.Contains(named, strings.ToLower(grafanaPersonDSName))) {
			return false, "personenbezogene Datenquelle"
		}
		if !a.Load && (strings.Contains(lp, grafanaLoadDS) || strings.Contains(named, strings.ToLower(grafanaLoadDSName))) {
			return false, "Datenquelle der Serverauslastung"
		}
		if len(seg) >= 3 && seg[0] == "api" && seg[1] == "datasources" && isAllDigits(seg[2]) {
			return false, "Datenquelle über Nummer"
		}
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
		if ok, why := grafanaViewerAllowed(method, p, seg, body, a.Load); !ok {
			return false, why
		}
	}
	if grafanaQueryPath(method, p) {
		refs, ok := grafanaDsRefs(body)
		if !ok {
			return false, "Abfrage nicht lesbar"
		}
		if !a.Persons && refs.person {
			return false, "personenbezogene Datenquelle"
		}
		if !a.Load && refs.load {
			return false, "Datenquelle der Serverauslastung"
		}
		if !full && refs.byID {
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

// grafanaWriteAllowed: auch Speichern, Alarmregeln und Alarmproben dürfen keine gesperrte Datenquelle nennen.
// Alarme auf der Serverauslastung gibt es gar nicht: Ihr Stand trüge die Werte zu allen (das PDH warnt selbst).
func grafanaWriteAllowed(method, lp string, body []byte, a grafanaAccess) (bool, string) {
	alert := strings.Contains(lp, "ruler") || strings.Contains(lp, "provisioning") || strings.Contains(lp, "alert") || strings.Contains(lp, "/convert/")
	if !grafanaWrites(method) || len(body) == 0 || (a.Persons && a.Load && !alert) {
		return true, ""
	}
	refs, ok := grafanaDsRefs(body)
	switch {
	case !ok:
		if a.Persons && a.Load {
			return true, ""
		}
		return false, "Inhalt nicht prüfbar"
	case refs.load && (!a.Load || alert):
		return false, "Datenquelle der Serverauslastung"
	case refs.person && !a.Persons:
		return false, "personenbezogene Datenquelle"
	}
	return true, ""
}

// grafanaViewerAllowed: ohne Bearbeitungsrecht nur die geprüften Statistik-Datenquellen; schreibend nur, was Grafana
// zum Anzeigen braucht. Die Datenquelle „PDH“ (Rohtabellen) erreicht so niemand über Abfragen oder Nebenwege.
func grafanaViewerAllowed(method, p string, seg []string, body []byte, load bool) (bool, string) {
	allowed := func(uid string) bool {
		return uid == grafanaStatDS || uid == grafanaPersonDS || uid == grafanaExprDS || (load && uid == grafanaLoadDS)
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

// grafanaDsRefs: welche Datenquellen eine Abfrage nennt (nur Kennungen, Namen und Nummern).
type grafanaDsRef struct {
	uids   []string
	person bool // die personenbezogene Datenquelle (Kennung oder Name) kommt vor
	load   bool // die Datenquelle der Serverauslastung kommt vor
	byID   bool // Datenquelle über eine Nummer (datasourceId) – nicht prüfbar
}

func grafanaDsRefs(body []byte) (grafanaDsRef, bool) {
	var out grafanaDsRef
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return out, false
	}
	var walk func(x any)
	walk = func(x any) {
		// ohne Tiefengrenze: die JSON-Bibliothek begrenzt die Schachtelung selbst
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if strings.EqualFold(k, "datasourceId") {
					out.byID = true
				}
				if strings.EqualFold(k, "datasource") {
					switch d := val.(type) {
					case map[string]any:
						if u, ok := d["uid"].(string); ok {
							out.uids = append(out.uids, u)
						}
					case string:
						out.uids = append(out.uids, d)
					}
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		case string:
			if strings.EqualFold(t, grafanaPersonDS) || strings.EqualFold(t, grafanaPersonDSName) {
				out.person = true
			}
			if strings.EqualFold(t, grafanaLoadDS) || strings.EqualFold(t, grafanaLoadDSName) {
				out.load = true
			}
		}
	}
	walk(v)
	for _, u := range out.uids {
		if strings.EqualFold(u, grafanaPersonDS) || strings.EqualFold(u, grafanaPersonDSName) {
			out.person = true
		}
	}
	return out, true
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

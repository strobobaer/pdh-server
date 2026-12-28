package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Widget „Grafana“ (Type grafana): ein ganzes Grafana-Dashboard oder ein einzelnes Panel in der Kachel
// der Startseite, des Cockpits, der Bereichsübersichten und als Baustein im Leitstand. Es gibt
// keine freie Adresse: Die Adresse baut allein der Server aus der eingetragenen Grafana-Basis
// (Core → Grafana, sonst der Weg durch das PDH unter /grafana) und den geprüften Angaben der
// Einstellung – Dashboard-Kennung (uid), Panel-Nummer, Zeitraum, Aktualisierung und eine Variable.
// Gezeigt wird nur Personen mit dem Recht „Statistik ansehen“ (überall, weil Grafana die ganze
// Datenbank liest und keine Abteilungen kennt). Das Widget trägt nie Zugangsdaten: Die Anmeldung
// an Grafana übernimmt der PDH-Proxy (grafana_proxy.go). Ohne eingerichtetes Grafana zeigt es einen
// Hinweis statt eines leeren Rahmens; das PDH läuft ohne Grafana wie bisher.

const permGrafanaWidget = "statistics.view"

var (
	grafanaPanelRe   = regexp.MustCompile(`^[0-9]{1,5}$`)
	grafanaVarNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,30}$`)
	grafanaVarValRe  = regexp.MustCompile(`^[\p{L}\p{N} _.:\-]{1,60}$`)
)

// grafanaRange: wählbarer Zeitraum (Schlüssel in der Einstellung → „from“ von Grafana).
type grafanaRange struct{ Key, From, Label string }

var grafanaRanges = []grafanaRange{
	{"today", "now/d", "Heute"},
	{"6h", "now-6h", "Letzte 6 Stunden"},
	{"24h", "now-24h", "Letzte 24 Stunden"},
	{"week", "now/w", "Diese Woche"},
	{"7d", "now-7d", "Letzte 7 Tage"},
	{"month", "now/M", "Dieser Monat"},
	{"30d", "now-30d", "Letzte 30 Tage"},
	{"90d", "now-90d", "Letzte 90 Tage"},
	{"1y", "now-1y", "Letztes Jahr"},
}

// grafanaRefreshes: wählbare Aktualisierung (Werte, die Grafana versteht).
var grafanaRefreshes = []string{"30s", "1m", "5m", "15m", "1h"}

func grafanaRangeFrom(key string) string {
	for _, r := range grafanaRanges {
		if r.Key == key {
			return r.From
		}
	}
	return ""
}

func grafanaRefreshOK(v string) bool {
	for _, r := range grafanaRefreshes {
		if r == v {
			return true
		}
	}
	return false
}

// grafanaRangeList / grafanaRefreshList: Auswahl im Einstellungsbereich (Vorlagenfunktionen).
func grafanaRangeList() []grafanaRange { return grafanaRanges }
func grafanaRefreshList() []string     { return grafanaRefreshes }

// grafanaCleanConfig übernimmt aus in nur geprüfte Werte nach out. Ungültiges entfällt still.
func grafanaCleanConfig(in, out map[string]string) {
	if d := strings.TrimSpace(in["dash"]); grafanaUIDRe.MatchString(d) {
		out["dash"] = d
		if p := strings.TrimSpace(in["panel"]); grafanaPanelRe.MatchString(p) {
			if n, _ := strconv.Atoi(p); n > 0 {
				out["panel"] = strconv.Itoa(n)
			}
		}
	}
	if grafanaRangeFrom(in["range"]) != "" {
		out["range"] = in["range"]
	}
	if grafanaRefreshOK(in["refresh"]) {
		out["refresh"] = in["refresh"]
	}
	if n, v := strings.TrimSpace(in["vname"]), strings.TrimSpace(in["vval"]); grafanaVarNameRe.MatchString(n) && grafanaVarValRe.MatchString(v) {
		out["vname"], out["vval"] = n, v
	}
}

// grafanaBaseOK: Grafana-Basis als Pfad im PDH („/grafana“) oder http(s)-Adresse ohne Parameter.
func grafanaBaseOK(base string) bool {
	if strings.HasPrefix(base, "/") {
		return !strings.HasPrefix(base, "//") && !strings.ContainsAny(base, "?#\\ \t\r\n")
	}
	u, err := url.Parse(base)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.RawQuery == "" && u.Fragment == "" && u.User == nil
}

// grafanaEmbedURL: die Adresse für den Rahmen; "" ohne gültige Basis oder Dashboard-Kennung.
// Mit Panel-Nummer das einzelne Panel (d-solo), sonst das ganze Dashboard ohne Rahmen von Grafana (kiosk).
func grafanaEmbedURL(base string, cfg map[string]string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	uid := cfg["dash"]
	if !grafanaBaseOK(base) || !grafanaUIDRe.MatchString(uid) {
		return ""
	}
	q := url.Values{}
	q.Set("orgId", "1")
	panel := grafanaPanelRe.MatchString(cfg["panel"]) && cfg["panel"] != "0"
	if panel {
		q.Set("panelId", cfg["panel"])
	}
	if from := grafanaRangeFrom(cfg["range"]); from != "" {
		q.Set("from", from)
		q.Set("to", "now")
	}
	if grafanaRefreshOK(cfg["refresh"]) {
		q.Set("refresh", cfg["refresh"])
	}
	if n, v := cfg["vname"], cfg["vval"]; grafanaVarNameRe.MatchString(n) && grafanaVarValRe.MatchString(v) {
		q.Set("var-"+n, v)
	}
	if panel {
		return base + "/d-solo/" + uid + "/pdh?" + q.Encode()
	}
	return base + "/d/" + uid + "/pdh?" + q.Encode() + "&kiosk"
}

// grafanaBaseCtx: eingetragene Grafana-Basis, sonst der Weg durch das PDH; ok = Grafana ist eingerichtet.
// Anders als grafanaBase (Statistik) wird nie eine Adresse geraten.
func (h *Handler) grafanaBaseCtx(ctx context.Context) (string, bool) {
	if b := strings.TrimRight(strings.TrimSpace(h.getUpdateSetting(ctx, keyGrafanaBase, "")), "/"); b != "" {
		return b, grafanaBaseOK(b)
	}
	if grafanaProxyEnabled() {
		return grafanaProxyPath, true
	}
	return "", false
}

// statisticsAllForUID: „Statistik ansehen“ überall (wie canStatistics) für eine Person ohne Anfrage.
func (h *Handler) statisticsAllForUID(ctx context.Context, uid string) bool {
	if h.rbac == nil || uid == "" || h.db == nil {
		return false
	}
	var role string
	if h.db.QueryRow(ctx, `SELECT COALESCE(role::text, '') FROM users WHERE id = $1::uuid AND active`, uid).Scan(&role) != nil {
		return false
	}
	role = h.limitRole(ctx, uid, role)
	if !h.rbac.HasPermissionForUser(uid, role, permGrafanaWidget) {
		return false
	}
	all, _ := h.rbac.Scope(uid, role, permGrafanaWidget)
	return all || role == "admin"
}

// Zustände des Widgets.
const (
	grafanaOK       = "ok"       // Rahmen zeigen
	grafanaUnset    = "unset"    // Grafana nicht eingerichtet
	grafanaNoAccess = "noaccess" // Person darf Statistik nicht (überall) ansehen
	grafanaNoDash   = "nodash"   // noch kein Dashboard gewählt
)

type grafanaWidgetData struct {
	State string
	Src   string
	Panel bool
}

// grafanaState: Zustand und Adresse aus Einstellung und Person (allowed: Person darf Grafana sehen).
func (h *Handler) grafanaState(ctx context.Context, cfg map[string]string, allowed bool) grafanaWidgetData {
	base, ok := h.grafanaBaseCtx(ctx)
	if !ok {
		return grafanaWidgetData{State: grafanaUnset}
	}
	if !allowed {
		return grafanaWidgetData{State: grafanaNoAccess}
	}
	clean := map[string]string{}
	grafanaCleanConfig(cfg, clean)
	src := grafanaEmbedURL(base, clean)
	if src == "" {
		return grafanaWidgetData{State: grafanaNoDash}
	}
	return grafanaWidgetData{State: grafanaOK, Src: src, Panel: clean["panel"] != ""}
}

func loadGrafanaWidget(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error) {
	allowed := (can == nil || can(permGrafanaWidget) || can(permStatWall)) && h.grafanaMayShow(ctx, uid, strings.TrimSpace(inst.Config["dash"]))
	return h.grafanaState(ctx, inst.Config, allowed), nil
}

// ── Auswahllisten für die Einstellung (Dashboards und Panels aus Grafana) ──

// grafanaInternalGet: lesender Aufruf der Grafana-Schnittstelle durch das PDH mit der Anmeldung der
// Person (wie grafanaDiscover). Nur über den PDH-Weg; eine fremde Adresse ruft das PDH nie selbst ab.
func (h *Handler) grafanaInternalGet(r *http.Request, apiPath string) ([]byte, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(grafanaInternalURL(), "/")+grafanaProxyPath+apiPath, nil)
	if err != nil {
		return nil, err
	}
	u := getUser(r)
	req.Header.Set("X-WEBAUTH-USER", u.Username)
	req.Header.Set("X-WEBAUTH-NAME", strings.TrimSpace(u.FirstName+" "+u.LastName))
	req.Header.Set("X-WEBAUTH-ROLE", h.grafanaRole(r))
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, io.ErrUnexpectedEOF
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

type grafanaPick struct {
	UID    string `json:"uid,omitempty"`
	ID     int    `json:"id,omitempty"`
	Title  string `json:"title"`
	Folder string `json:"folder,omitempty"`
	Type   string `json:"type,omitempty"`
}

// grafanaPanelsOf: die Panels eines Dashboards (Reihen werden aufgelöst, Reihen selbst entfallen).
func grafanaPanelsOf(raw []byte) []grafanaPick {
	var doc struct {
		Dashboard struct {
			Panels []grafanaPanelNode `json:"panels"`
		} `json:"dashboard"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []grafanaPick
	var walk func(ns []grafanaPanelNode, depth int)
	walk = func(ns []grafanaPanelNode, depth int) {
		for _, n := range ns {
			if n.Type != "row" && n.ID > 0 && n.ID < 100000 && len(out) < 200 {
				t := strings.TrimSpace(n.Title)
				if t == "" {
					t = "Panel " + strconv.Itoa(n.ID)
				}
				out = append(out, grafanaPick{ID: n.ID, Title: t, Type: n.Type})
			}
			if depth < 3 {
				walk(n.Panels, depth+1)
			}
		}
	}
	walk(doc.Dashboard.Panels, 0)
	return out
}

type grafanaPanelNode struct {
	ID     int                `json:"id"`
	Type   string             `json:"type"`
	Title  string             `json:"title"`
	Panels []grafanaPanelNode `json:"panels"`
}

// GrafanaPickDashboards: GET /dashboard/grafana/dashboards – Auswahl für die Einstellung des Widgets.
// manual = die Liste lässt sich nicht holen (fremde Adresse, Grafana nicht erreichbar): Kennung von Hand eintragen.
func (h *Handler) GrafanaPickDashboards(w http.ResponseWriter, r *http.Request) {
	if !h.canStatistics(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "keine berechtigung"})
		return
	}
	out := map[string]any{"manual": true, "dashboards": []grafanaPick{}}
	if _, ok := h.grafanaBaseCtx(r.Context()); ok && grafanaProxyEnabled() && strings.TrimSpace(h.getUpdateSetting(r.Context(), keyGrafanaBase, "")) == "" {
		if raw, err := h.grafanaInternalGet(r, "/api/search?type=dash-db&limit=500"); err == nil {
			var hits []struct{ UID, Title, FolderTitle string }
			if json.Unmarshal(raw, &hits) == nil {
				list := []grafanaPick{}
				for _, x := range hits {
					if grafanaUIDRe.MatchString(x.UID) {
						list = append(list, grafanaPick{UID: x.UID, Title: x.Title, Folder: x.FolderTitle})
					}
				}
				out["dashboards"], out["manual"] = list, false
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// GrafanaPickPanels: GET /dashboard/grafana/panels?uid=… – Panels eines Dashboards.
func (h *Handler) GrafanaPickPanels(w http.ResponseWriter, r *http.Request) {
	if !h.canStatistics(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "keine berechtigung"})
		return
	}
	uid := strings.TrimSpace(r.URL.Query().Get("uid"))
	out := map[string]any{"panels": []grafanaPick{}}
	if grafanaUIDRe.MatchString(uid) && grafanaProxyEnabled() && strings.TrimSpace(h.getUpdateSetting(r.Context(), keyGrafanaBase, "")) == "" {
		if raw, err := h.grafanaInternalGet(r, "/api/dashboards/uid/"+url.PathEscape(uid)); err == nil {
			if p := grafanaPanelsOf(raw); p != nil {
				out["panels"] = p
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

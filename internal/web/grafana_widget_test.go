package web

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrafanaCleanConfig(t *testing.T) {
	out := map[string]string{}
	grafanaCleanConfig(map[string]string{"dash": "pdh-overview", "panel": "0007", "range": "7d", "refresh": "1m", "vname": "anlage", "vval": "Presse 2", "x": "y"}, out)
	want := map[string]string{"dash": "pdh-overview", "panel": "7", "range": "7d", "refresh": "1m", "vname": "anlage", "vval": "Presse 2"}
	if len(out) != len(want) {
		t.Fatalf("%v", out)
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("%s: %q statt %q", k, out[k], v)
		}
	}
	// Ungültiges entfällt: Kennung mit Pfad/Parameter, Panel ohne Zahl, fremder Zeitraum, Variable mit Sonderzeichen
	bad := map[string]string{"dash": "../x?y=1", "panel": "1;2", "range": "now-1000d", "refresh": "0s", "vname": "a b", "vval": "x&y=1"}
	out = map[string]string{}
	grafanaCleanConfig(bad, out)
	if len(out) != 0 {
		t.Errorf("ungültige Werte übernommen: %v", out)
	}
	// Panel gilt nur mit Dashboard
	out = map[string]string{}
	grafanaCleanConfig(map[string]string{"panel": "3"}, out)
	if len(out) != 0 {
		t.Errorf("Panel ohne Dashboard: %v", out)
	}
	for _, v := range []string{"a&b", "a=b", "a#b", "a<b", "a\"b", "a%26b"} {
		out = map[string]string{}
		grafanaCleanConfig(map[string]string{"dash": "ok", "vname": "x", "vval": v}, out)
		if out["vval"] != "" {
			t.Errorf("Wert %q übernommen", v)
		}
	}
}

func TestGrafanaEmbedURL(t *testing.T) {
	cases := []struct {
		name, base string
		cfg        map[string]string
		want       string
	}{
		{"Dashboard", "/grafana", map[string]string{"dash": "pdh-overview"}, "/grafana/d/pdh-overview/pdh?orgId=1&kiosk"},
		{"Panel", "/grafana/", map[string]string{"dash": "pdh-overview", "panel": "5"}, "/grafana/d-solo/pdh-overview/pdh?orgId=1&panelId=5"},
		{"Zeitraum", "/grafana", map[string]string{"dash": "u1", "panel": "2", "range": "today", "refresh": "5m"}, "/grafana/d-solo/u1/pdh?from=now%2Fd&orgId=1&panelId=2&refresh=5m&to=now"},
		{"Variable", "https://g.firma.de", map[string]string{"dash": "u1", "vname": "anlage", "vval": "Presse 2"}, "https://g.firma.de/d/u1/pdh?orgId=1&var-anlage=Presse+2&kiosk"},
		{"ohne Dashboard", "/grafana", map[string]string{}, ""},
		{"Kennung ungültig", "/grafana", map[string]string{"dash": "a/b"}, ""},
		{"fremdes Schema", "javascript:alert(1)", map[string]string{"dash": "u1"}, ""},
		{"Protokoll-relativ", "//evil.example/x", map[string]string{"dash": "u1"}, ""},
		{"Basis mit Parameter", "https://g.firma.de/?x=1", map[string]string{"dash": "u1"}, ""},
		{"Basis mit Kennwort", "https://u:p@g.firma.de", map[string]string{"dash": "u1"}, ""},
		{"Basis leer", "", map[string]string{"dash": "u1"}, ""},
		{"Basis mit Leerzeichen", "/gra fana", map[string]string{"dash": "u1"}, ""},
	}
	for _, c := range cases {
		if got := grafanaEmbedURL(c.base, c.cfg); got != c.want {
			t.Errorf("%s: %q statt %q", c.name, got, c.want)
		}
	}
}

func TestSanitizeGrafanaWidget(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "grafana", Size: 2, Config: map[string]string{"dash": "pdh-overview", "panel": "5", "range": "30d", "url": "https://evil.example", "src": "/x", "title": "Meine Zeit"}},
		{ID: "b", Type: "grafana", Size: 2, Config: map[string]string{"dash": "x y", "panel": "abc"}},
		{ID: "c", Type: "list_maintenance", Size: 2, Config: map[string]string{"dash": "pdh-overview"}},
	}
	out, err := sanitizeWidgets(in)
	if err != nil || len(out) != 3 {
		t.Fatalf("%v %v", out, err)
	}
	if out[0].Config["dash"] != "pdh-overview" || out[0].Config["panel"] != "5" || out[0].Config["range"] != "30d" || out[0].Config["title"] != "Meine Zeit" {
		t.Errorf("gültige Werte gingen verloren: %v", out[0].Config)
	}
	if out[0].Config["url"] != "" || out[0].Config["src"] != "" {
		t.Errorf("freie Adresse übernommen: %v", out[0].Config)
	}
	if len(out[1].Config) != 0 {
		t.Errorf("ungültig: %v", out[1].Config)
	}
	if len(out[2].Config) != 0 {
		t.Errorf("fremdes Widget behält Grafana-Werte: %v", out[2].Config)
	}
}

func TestGrafanaStates(t *testing.T) {
	h := &Handler{}
	ctx := context.Background()
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", "")
	cfg := map[string]string{"dash": "pdh-overview", "panel": "1"}

	// nicht eingerichtet: kein Rahmen, auch nicht für Berechtigte
	if d := h.grafanaState(ctx, cfg, true); d.State != grafanaUnset || d.Src != "" {
		t.Errorf("ohne Grafana: %+v", d)
	}
	// eingerichtet über den PDH-Weg
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", "http://127.0.0.1:3000")
	if d := h.grafanaState(ctx, cfg, true); d.State != grafanaOK || !d.Panel || !strings.HasPrefix(d.Src, "/grafana/d-solo/pdh-overview/") {
		t.Errorf("mit Grafana: %+v", d)
	}
	// ohne Recht: nie ein Rahmen
	if d := h.grafanaState(ctx, cfg, false); d.State != grafanaNoAccess || d.Src != "" {
		t.Errorf("ohne Recht: %+v", d)
	}
	// kein Dashboard gewählt / ungültige Kennung
	if d := h.grafanaState(ctx, map[string]string{"dash": "../etc"}, true); d.State != grafanaNoDash || d.Src != "" {
		t.Errorf("ungültig: %+v", d)
	}
	// eigene Adresse: nur http(s); ein fremdes Schema gilt als nicht eingerichtet
	t.Setenv("PDH_GRAFANA_INTERNAL_URL", "")
	if err := h.setUpdateSetting(ctx, keyGrafanaBase, "javascript:alert(1)"); err != nil {
		t.Fatal(err)
	}
	if d := h.grafanaState(ctx, cfg, true); d.State != grafanaUnset {
		t.Errorf("fremdes Schema: %+v", d)
	}
	if err := h.setUpdateSetting(ctx, keyGrafanaBase, "https://grafana.firma.de/"); err != nil {
		t.Fatal(err)
	}
	if d := h.grafanaState(ctx, cfg, true); d.State != grafanaOK || !strings.HasPrefix(d.Src, "https://grafana.firma.de/d-solo/") {
		t.Errorf("eigene Adresse: %+v", d)
	}
	// Ohne Rechtesystem darf niemand: kein Konto, kein Rahmen
	if h.statisticsAllForUID(ctx, "00000000-0000-0000-0000-000000000001") {
		t.Error("ohne Datenbank und Rechte nie erlaubt")
	}
	data, err := loadGrafanaWidget(h, ctx, "u", WidgetInstance{Config: cfg}, func(string) bool { return true })
	if err != nil || data.(grafanaWidgetData).State != grafanaNoAccess {
		t.Errorf("Ladefunktion: %+v %v", data, err)
	}
}

func TestGrafanaWidgetCatalogRights(t *testing.T) {
	d, ok := widgetDef("grafana")
	if !ok || d.Perm != "statistics.view" || d.Config != "grafana" {
		t.Fatalf("Katalogeintrag: %+v", d)
	}
	b, ok := boardBlockDefFor("grafana")
	if !ok || b.Config != "grafana" {
		t.Fatalf("Leitstand-Baustein: %+v", b)
	}
	// Leitstand: gleiche Prüfung der Einstellungen, Höhe in Pixeln begrenzt
	out := sanitizeBoardBlocks([]BoardBlock{{ID: "g1", Type: "grafana", Size: 2, Config: map[string]string{"dash": "pdh-overview", "panel": "2", "height": "99999", "url": "https://evil.example"}}})
	if len(out) != 1 || out[0].Config["dash"] != "pdh-overview" || out[0].Config["height"] != "2000" || out[0].Config["url"] != "" {
		t.Errorf("Leitstand-Baustein: %+v", out)
	}
	out = sanitizeBoardBlocks([]BoardBlock{{ID: "g2", Type: "grafana", Size: 2, Config: map[string]string{"dash": "a b"}}})
	if len(out) != 1 || len(out[0].Config) != 0 {
		t.Errorf("ungültige Kennung im Leitstand: %+v", out)
	}
}

func TestGrafanaPanelsOf(t *testing.T) {
	raw := []byte(`{"dashboard":{"panels":[{"id":1,"type":"stat","title":"A"},{"id":2,"type":"row","title":"Reihe","panels":[{"id":3,"type":"timeseries","title":""}]},{"id":0,"type":"text","title":"x"}]}}`)
	got := grafanaPanelsOf(raw)
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 3 || got[1].Title != "Panel 3" {
		t.Errorf("%+v", got)
	}
	if grafanaPanelsOf([]byte("kein json")) != nil {
		t.Error("Fehler muss leer sein")
	}
}

// shippedGrafanaDashboards: die mitgelieferten Dashboards (Kennung → Panel-Nummern) aus grafana/provisioning.
func shippedGrafanaDashboards(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for _, dir := range []string{"dashboards", "dashboards-personen"} {
		files, _ := filepath.Glob(filepath.Join("..", "..", "grafana", "provisioning", dir, "*.json"))
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var dash struct {
				UID    string `json:"uid"`
				Panels []struct {
					ID int `json:"id"`
				} `json:"panels"`
			}
			if err := json.Unmarshal(raw, &dash); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			have := map[string]bool{}
			for _, p := range dash.Panels {
				have[itoa(p.ID)] = true
			}
			out[dash.UID] = have
		}
	}
	return out
}

// TestGrafanaTemplatesMatchProvisioning: die Grafana-Vorlagen zeigen nur Panels mitgelieferter Dashboards; von „PDH Übersicht“
// hat jedes Panel genau eine Vorlage.
func TestGrafanaTemplatesMatchProvisioning(t *testing.T) {
	dashes := shippedGrafanaDashboards(t)
	have := dashes[grafanaOverviewUID]
	if have == nil {
		t.Fatalf("Dashboard %q fehlt", grafanaOverviewUID)
	}
	seen := map[string]bool{}
	for _, tpl := range widgetTemplates {
		if seen[tpl.Key] {
			t.Errorf("Vorlage %s doppelt", tpl.Key)
		}
		seen[tpl.Key] = true
		if tpl.Type != "grafana" {
			continue
		}
		panels, ok := dashes[tpl.Config["dash"]]
		if !ok {
			t.Errorf("Vorlage %s: Dashboard %q gibt es nicht", tpl.Key, tpl.Config["dash"])
			continue
		}
		if p := tpl.Config["panel"]; p != "" && !panels[p] {
			t.Errorf("Vorlage %s: Panel %s fehlt im Dashboard %s", tpl.Key, p, tpl.Config["dash"])
		}
		if tpl.Persons != grafanaPersonDashboards[strings.ToLower(tpl.Config["dash"])] {
			t.Errorf("Vorlage %s: Kennzeichen „personenbezogen“ passt nicht zum Dashboard %s", tpl.Key, tpl.Config["dash"])
		}
	}
	// jedes Panel von „PDH Übersicht“ hat eine Vorlage (damit nichts Mitgeliefertes fehlt)
	for id := range have {
		found := false
		for _, tpl := range widgetTemplates {
			if tpl.Type == "grafana" && tpl.Config["dash"] == grafanaOverviewUID && tpl.Config["panel"] == id {
				found = true
			}
		}
		if !found {
			t.Errorf("Panel %s hat keine Vorlage", id)
		}
	}
	// jedes mitgelieferte Dashboard hat eine Vorlage „ganzes Dashboard“
	for uid := range dashes {
		if grafanaLoadDashboards[uid] { // dafür gibt es das Widget „Serverauslastung“ des PDH
			continue
		}
		whole := false
		for _, tpl := range widgetTemplates {
			if tpl.Type == "grafana" && tpl.Config["dash"] == uid && tpl.Config["panel"] == "" {
				whole = true
			}
		}
		if !whole {
			t.Errorf("Dashboard %s: keine Vorlage für das ganze Dashboard", uid)
		}
	}
}
// TestWidgetTemplatesSane: Vorlagen passen zu ihren Widgets, ihre Einstellungen überstehen die Prüfung unverändert
// und fremde Typen oder Schlüssel werden nie eingefügt.
func TestWidgetTemplatesSane(t *testing.T) {
	for _, tpl := range widgetTemplates {
		d, ok := widgetDef(tpl.Type)
		if !ok {
			t.Errorf("%s: Widget %q gibt es nicht", tpl.Key, tpl.Type)
			continue
		}
		if tpl.Name == "" || tpl.Desc == "" || tpl.Span < 1 || tpl.Span > 12 || tpl.Height < 1 || tpl.Height > 6 {
			t.Errorf("%s: Angaben unvollständig", tpl.Key)
		}
		if _, ok := overviewBoardDef(tpl.Type); !ok && tpl.Type != "vg_table" {
			t.Errorf("%s: Widget fehlt in den Bereichsübersichten", tpl.Key)
		}
		out, err := sanitizeWidgets([]WidgetInstance{{ID: "t1", Type: tpl.Type, Size: d.Size, Config: tpl.Config}})
		if err != nil || len(out) != 1 {
			t.Errorf("%s: %v", tpl.Key, err)
			continue
		}
		for k, v := range tpl.Config {
			if out[0].Config[k] != v {
				t.Errorf("%s: Einstellung %s=%q geht bei der Prüfung verloren (%q)", tpl.Key, k, v, out[0].Config[k])
			}
		}
	}
	inst := &WidgetInstance{ID: "new", Type: "list_faults"}
	applyWidgetTemplate(inst, "gf-overview") // Vorlage eines anderen Widgets: ignoriert
	if len(inst.Config) != 0 {
		t.Errorf("fremde Vorlage angewandt: %v", inst.Config)
	}
	applyWidgetTemplate(inst, "pdh-tickets")
	if inst.Config["art"] != "ticket" {
		t.Errorf("Vorlage nicht angewandt: %v", inst.Config)
	}
	inst2 := &WidgetInstance{ID: "new", Type: "grafana"}
	applyWidgetTemplate(inst2, "nicht-vorhanden")
	if len(inst2.Config) != 0 {
		t.Error("unbekannte Vorlage")
	}
}

func TestWidgetTemplatesVisibility(t *testing.T) {
	defs := func(t string) (WidgetDef, bool) { return widgetDef(t) }
	all := func(string) bool { return true }
	none := func(p string) bool { return p == "" }
	if n := len(widgetTemplatesFor("de", defs, none, true)); n == 0 {
		t.Error("Widgets ohne Recht müssen als Vorlage sichtbar bleiben")
	}
	for _, v := range widgetTemplatesFor("de", defs, none, true) {
		if d, _ := widgetDef(v.Type); d.Perm != "" {
			t.Errorf("%s ohne Recht sichtbar", v.Key)
		}
	}
	for _, v := range widgetTemplatesFor("de", defs, all, false) {
		if v.Type == "grafana" {
			t.Errorf("%s: Grafana-Vorlage ohne eingerichtetes Grafana", v.Key)
		}
	}
	if len(widgetTemplatesFor("de", func(string) (WidgetDef, bool) { return WidgetDef{}, false }, all, true)) != 0 {
		t.Error("Widgets, die das Board nicht kennt, dürfen keine Vorlage haben")
	}
	for _, v := range widgetTemplatesFor("de", defs, all, true) {
		var m map[string]string
		if err := json.Unmarshal([]byte(v.CfgJSON), &m); err != nil {
			t.Errorf("%s: %v", v.Key, err)
		}
	}
}

// overviewBoardDef: Widget im Katalog der Bereichsübersichten (nur für den Test).
func overviewBoardDef(t string) (WidgetDef, bool) {
	for _, d := range overviewDefs {
		if d.Type == t {
			return d, true
		}
	}
	return WidgetDef{}, false
}

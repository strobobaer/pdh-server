package web

import (
	"bytes"
	"strings"
	"testing"
)

func TestWidgetCatalogConsistent(t *testing.T) {
	seen := map[string]bool{}
	cats := map[string]bool{}
	for _, c := range widgetCategories {
		cats[c] = true
	}
	for _, d := range widgetDefs {
		if seen[d.Type] {
			t.Errorf("doppelt: %s", d.Type)
		}
		seen[d.Type] = true
		if !cats[d.Category] || d.Size < 1 || d.Size > 4 || d.load == nil || !strings.HasPrefix(d.Icon(), "ti-") || d.Desc == "" {
			t.Errorf("unvollständig: %+v", d)
		}
	}
	for _, w := range defaultWidgets() {
		if _, ok := widgetDef(w.Type); !ok {
			t.Errorf("Standard-Widget unbekannt: %s", w.Type)
		}
	}
}

func TestSanitizeWidgets(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "note", Size: 9, Config: map[string]string{"note": "Hallo", "evil": "x", "title": "  Mein Zettel  "}},
		{ID: "a", Type: "quick_links", Size: 2, Config: map[string]string{"links": "Intern | /tickets\nBöse | javascript:alert(1)\nProto | //evil.example\nExtern | https://example.com\n/inventory"}},
		{ID: "b", Type: "gibtsnicht"},
		{ID: "c", Type: "stat_tickets", Size: 1, Config: map[string]string{"note": "x"}},
	}
	out, err := sanitizeWidgets(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 {
		t.Fatalf("erwartet 3, bekommen %d: %+v", len(out), out)
	}
	if out[0].Size != 1 || out[0].Config["note"] != "Hallo" || out[0].Config["evil"] != "" || out[0].Config["title"] != "Mein Zettel" {
		t.Errorf("Notiz: %+v", out[0])
	}
	if out[1].ID == "a" {
		t.Error("doppelte ID nicht ersetzt")
	}
	links := parseLinks(out[1].Config["links"])
	if len(links) != 3 || links[0].URL != "/tickets" || links[1].URL != "https://example.com" || links[2].Name != "/inventory" {
		t.Errorf("Links: %+v", links)
	}
	if out[2].Config != nil {
		t.Errorf("Kennzahl darf keine Einstellungen haben: %+v", out[2].Config)
	}
	many := make([]WidgetInstance, maxWidgets+1)
	if _, err := sanitizeWidgets(many); err == nil {
		t.Error("zu viele Widgets akzeptiert")
	}
}

func renderWidgetBody(t *testing.T, b widgetBody) string {
	t.Helper()
	tmpl := loadTestTemplates(t)
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "dw-body", b); err != nil {
		t.Fatalf("%s: %v", b.Def.Type, err)
	}
	return buf.String()
}

func TestWidgetBodies(t *testing.T) {
	def := func(tp string) WidgetDef { d, _ := widgetDef(tp); return d }
	cases := []struct {
		b    widgetBody
		want []string
	}{
		{widgetBody{Def: def("stat_faults"), Data: statData{Value: "7", Sub: "2 neu gemeldet", Color: "red", URL: "/faults", Alert: true}}, []string{`class="dw-stat c-red" href="/faults"`, ">7<", "s alert"}},
		{widgetBody{Def: def("list_mine"), Data: []listItem{{Icon: "ti-ticket", Title: "Presse prüfen", Sub: "Ticket · Offen", URL: "/tickets/1", Badge: "überfällig", BadgeClass: "b-red"}}}, []string{`href="/tickets/1"`, "Presse prüfen", "badge b-red"}},
		{widgetBody{Def: def("list_faults"), Data: []listItem(nil)}, []string{"Nichts offen"}},
		{widgetBody{Def: def("quick_actions"), Data: []quickAction{{"Zeit erfassen", "ti-clock-play", "/time", "green", ""}, {"Störung melden", "ti-alert-triangle", "/faults?create=fault", "red", "fault"}}}, []string{`class="q-green" href="/time">`, `href="/faults?create=fault" data-create="fault"`}},
		{widgetBody{Def: def("quick_links"), Data: []widgetLink{{"Intern", "/tickets"}, {"Extern", "https://example.com"}}}, []string{`href="/tickets"><i class="ti ti-arrow-right">`, `href="https://example.com" target="_blank" rel="noopener"`}},
		{widgetBody{Def: def("note"), Data: "<b>Hallo</b>"}, []string{"&lt;b&gt;Hallo&lt;/b&gt;"}},
		{widgetBody{Def: def("chart_trend"), Data: trendData{ShowTickets: true, Days: []trendDay{{Label: "Mo 05.", Tickets: 3, HT: 100}}, SumTickets: 3}}, []string{"height:100%", "Tickets (3)"}},
		{widgetBody{Def: def("my_shifts"), Data: []shiftDayView{{Day: "Mo", Date: "05.10.", Short: "F", Time: "06:00–14:00", Color: "#3b82f6", Today: true}}}, []string{"d today", "color:#3b82f6", "06:00–14:00"}},
		{widgetBody{Err: "Keine Berechtigung."}, []string{"Keine Berechtigung."}},
	}
	for _, c := range cases {
		out := renderWidgetBody(t, c.b)
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: %q fehlt in\n%s", c.b.Def.Type, w, out)
			}
		}
	}
}

// Die Widgets dürfen beim Seitenaufbau nicht vor htmx selbst verarbeitet
// werden: sonst lädt htmx sie bei DOMContentLoaded ein zweites Mal, und die
// zweite Antwort ersetzt die erste, bevor deren <script> lief
// (Konsole: „Cannot read properties of null (reading 'insertBefore')“).
func TestDashboardWidgetsLoadOnce(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d, _ := widgetDef("stat_tickets")
	out := renderPage(t, tmpl, "dashboard", DashboardData{Widgets: []DashboardWidgetView{{WidgetInstance: WidgetInstance{ID: "d1", Type: "stat_tickets", Size: 1}, Def: d, Title: d.Name}}})
	start := strings.Index(out, `id="dw-tpl"`)
	if start < 0 {
		t.Fatal("Widget-Skript nicht gefunden")
	}
	script := out[start:]
	if end := strings.Index(script, "window.dwReset"); end >= 0 {
		if c := strings.Index(script[end:], "</script>"); c >= 0 {
			script = script[:end+c] // nur das Widget-Skript, nicht base.gohtml
		}
	}
	n := 0
	for _, line := range strings.Split(script, "\n") {
		if !strings.Contains(line, "htmx.process(") {
			continue
		}
		n++
		if !strings.Contains(line, "document.readyState !== 'loading'") {
			t.Errorf("htmx.process ohne Schutz vor dem Seitenaufbau: %s", strings.TrimSpace(line))
		}
	}
	if n == 0 {
		t.Error("Widget-Skript ruft htmx.process nicht mehr auf – Test anpassen")
	}
}

func TestDashboardWithWidgets(t *testing.T) {
	tmpl := loadTestTemplates(t)
	var views []DashboardWidgetView
	for _, w := range []WidgetInstance{{ID: "d1", Type: "stat_tickets", Size: 1}, {ID: "n1", Type: "note", Size: 2, Config: map[string]string{"note": "Öl nachfüllen", "title": "Schicht"}}} {
		d, _ := widgetDef(w.Type)
		title := d.Name
		if w.Config["title"] != "" {
			title = w.Config["title"]
		}
		views = append(views, DashboardWidgetView{WidgetInstance: w, Def: d, Title: title})
	}
	tickets, _ := widgetDef("stat_tickets")
	cat := []WidgetCatalogGroup{{Name: catStats, Items: []WidgetDef{tickets}}}
	out := renderPage(t, tmpl, "dashboard", DashboardData{Widgets: views, WidgetCatalog: cat})
	for _, want := range []string{`id="dw-grid"`, `data-id="d1" data-type="stat_tickets" data-size="1" data-refresh="60"`, `data-type="note" data-size="2"`, ">Schicht<",
		"Öl nachfüllen", "Dashboard anpassen", `data-dw-catalog`, `data-type="stat_tickets" data-name="Offene Tickets"`, "sortablejs", `id="dw-tpl"`,
		"window.pdhDashMount", "pdh_dash_table_filter", "pdh_dash_gantt_filter"} {
		if !strings.Contains(out, want) {
			t.Errorf("Dashboard enthält %q nicht", want)
		}
	}
	// Tabelle und Zeitstrahl sind Widgets: keine festen Karten und kein Schalter mehr
	for _, gone := range []string{`id="dash-timeline-toggle"`, `id="dash-timeline-card"`, `id="dash-table-card"`, "Schichtplan KW"} {
		if strings.Contains(out, gone) {
			t.Errorf("Dashboard enthält noch die feste Stelle %q", gone)
		}
	}
	// Gerüst der beiden Widgets (per htmx nachgeladen)
	for typ, want := range map[string][]string{
		"vg_table":    {`id="dash-table-filter"`, `id="dash-table-body"`, `data-dw-run="pdhDashMount"`},
		"vg_timeline": {`id="dash-gantt-filter"`, `id="dash-gantt-target"`, `class="tl-legend"`, `data-dw-run="pdhDashMount"`},
	} {
		d, _ := widgetDef(typ)
		if !d.Single {
			t.Errorf("%s muss einmalig sein", typ)
		}
		var buf bytes.Buffer
		c, err := tmpl.Clone()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.ExecuteTemplate(&buf, "dw-body", widgetBody{Def: d, Inst: WidgetInstance{ID: "x", Type: typ}}); err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(buf.String(), w) {
				t.Errorf("Widget %s enthält %q nicht", typ, w)
			}
		}
	}
	// höchstens einmal je Dashboard
	if l, _ := sanitizeWidgets([]WidgetInstance{{ID: "a", Type: "vg_table"}, {ID: "b", Type: "vg_table"}, {ID: "c", Type: "note"}}); len(l) != 2 {
		t.Errorf("doppelte Tabelle nicht entfernt: %+v", l)
	}
	if strings.Contains(out, `<div class="stats">`) {
		t.Error("alte feste Kennzahlenzeile noch vorhanden")
	}
	if out := renderPage(t, tmpl, "dashboard", DashboardData{}); !strings.Contains(out, `id="dw-empty"`) {
		t.Error("leeres Dashboard ohne Hinweis")
	}
}

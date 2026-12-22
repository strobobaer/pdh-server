package web

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Vorlagen für Widgets („Vorlage wählen“ im Widget-Katalog der Startseite und der Bereichsübersichten,
// bei den Grafana-Bausteinen auch im Leitstand): fertige Einstellungen eines Widgets mit Name, Beschreibung,
// Vorschau und einem Klick zum Einfügen. Eine Vorlage ist nur ein Satz Einstellungen für ein vorhandenes
// Widget – es gibt keinen eigenen Speicher und kein eigenes Recht: Sichtbar ist sie nur, wenn die Person das
// Widget sehen darf, und eingefügt gelten wieder die geprüften Einstellungen des Widgets (sanitizeWidgetsFor).
// Die Grafana-Vorlagen zeigen die Panels des mitgelieferten Dashboards „PDH Übersicht“
// (grafana/provisioning/dashboards/pdh-overview.json); TestGrafanaTemplatesMatchProvisioning hält beides gleich.

const (
	tplGroupPDH     = "PDH-Widgets"
	tplGroupGrafana = "Grafana"
	tplCategory     = "Vorlagen"

	// grafanaOverviewUID: Kennung des mitgelieferten Dashboards.
	grafanaOverviewUID = "pdh-overview"
)

type widgetTemplate struct {
	Key, Name, Desc, Icon, Type, Group string
	Span, Height                       int // Lage im Raster (Breite in Spalten, Höhe in Zeilen); 0 = Vorgabe des Widgets
	Config                             map[string]string
}

// widgetTemplates: alle Vorlagen in der Reihenfolge der Anzeige.
var widgetTemplates = []widgetTemplate{
	{Key: "pdh-faults", Name: "Aktuelle Störungen", Desc: "Die neuesten offenen Störungen mit Anlage und Zähler – als Liste, Kacheln oder Board", Type: "list_faults", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil}, // Störung ist die Vorgabe der Art
	{Key: "pdh-maintenance-week", Name: "Wartungen diese Woche", Desc: "Offene Wartungen, die in den nächsten 7 Tagen fällig sind", Type: "list_faults", Group: tplGroupPDH, Span: 6, Height: 3, Config: map[string]string{"art": "maintenance", "tage": "7"}},
	{Key: "pdh-tickets", Name: "Offene Tickets", Desc: "Offene Tickets als Liste, Kacheln oder Board", Type: "list_faults", Group: tplGroupPDH, Span: 6, Height: 3, Config: map[string]string{"art": "ticket"}},
	{Key: "pdh-tasks-week", Name: "Aufgaben der Woche", Desc: "Offene Aufgaben, die in den nächsten 7 Tagen fällig sind", Type: "list_faults", Group: tplGroupPDH, Span: 6, Height: 3, Config: map[string]string{"art": "task", "tage": "7"}},
	{Key: "pdh-mine", Name: "Mir zugewiesen", Desc: "Deine offenen Tickets, Störungen, Aufgaben und Wartungen – das Dringendste zuerst", Type: "list_mine", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil},
	{Key: "pdh-count-faults", Name: "Zähler Störungen", Desc: "Anzahl aktiver Störungen, davon neu gemeldet", Type: "stat_faults", Group: tplGroupPDH, Span: 3, Height: 2, Config: nil},
	{Key: "pdh-count-tickets", Name: "Zähler Tickets", Desc: "Anzahl offener Tickets, davon kritisch", Type: "stat_tickets", Group: tplGroupPDH, Span: 3, Height: 2, Config: nil},
	{Key: "pdh-count-maintenance", Name: "Zähler Wartung fällig", Desc: "Bis heute fällige Wartungen, davon überfällig", Type: "stat_maintenance", Group: tplGroupPDH, Span: 3, Height: 2, Config: nil},
	{Key: "pdh-downtimes", Name: "Laufende Stillstände", Desc: "Anlagen, die gerade stillstehen, der längste zuerst", Type: "list_downtimes", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil},
	{Key: "pdh-calendar", Name: "Mein Kalender", Desc: "Deine nächsten 7 Tage: Schicht, Urlaub, fällige Vorgänge und Prüfpflichten", Type: "my_calendar", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil},
	{Key: "pdh-trend", Name: "Verlauf 14 Tage", Desc: "Neue Tickets und Störungen pro Tag der letzten zwei Wochen", Type: "chart_trend", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil},
	{Key: "pdh-stock", Name: "Bestellliste", Desc: "Ersatzteile unter Mindestbestand mit Bestand und Lagerort", Type: "list_stock", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil},

	{Key: "gf-overview", Name: "PDH Übersicht (ganzes Dashboard)", Desc: "Das mitgelieferte Grafana-Dashboard mit allen Kennzahlen und Diagrammen", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfTpl(0, "")},
	{Key: "gf-open-faults", Name: "Offene Störungen (Grafana)", Desc: "Kennzahl: wie viele Störungen offen sind", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfTpl(1, "Offene Störungen")},
	{Key: "gf-open-tickets", Name: "Offene Tickets (Grafana)", Desc: "Kennzahl: wie viele Tickets offen sind", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfTpl(2, "Offene Tickets")},
	{Key: "gf-new-faults", Name: "Neue Störungen im Zeitraum", Desc: "Kennzahl: neu gemeldete Störungen in den letzten 7 Tagen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfTplRange(3, "Neue Störungen (7 Tage)", "7d")},
	{Key: "gf-hours", Name: "Gebuchte Stunden im Zeitraum", Desc: "Kennzahl: gebuchte Stunden in den letzten 7 Tagen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfTplRange(4, "Gebuchte Stunden (7 Tage)", "7d")},
	{Key: "gf-weekly", Name: "Störungen und Tickets je Woche", Desc: "Verlauf als Diagramm, über die letzten 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 4, Config: gfTplRange(5, "Störungen und Tickets je Woche", "90d")},
	{Key: "gf-cost-centers", Name: "Stunden je Kostenstelle", Desc: "Balken: wohin die gebuchte Zeit des Monats geht", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfTplRange(6, "Stunden je Kostenstelle", "month")},
	{Key: "gf-faults-per-asset", Name: "Störungen je Anlage (Top 15)", Desc: "Balken: an welchen Anlagen die meisten Störungen auftraten", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfTplRange(7, "Störungen je Anlage", "90d")},
	{Key: "gf-hours-activity", Name: "Stunden je Tätigkeit", Desc: "Balken: gebuchte Zeit nach Tätigkeit", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfTplRange(8, "Stunden je Tätigkeit", "month")},
	{Key: "gf-time-kind", Name: "Zeit nach Art", Desc: "Kreis: wie sich die gebuchte Zeit auf die Arten verteilt", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfTplRange(9, "Zeit nach Art", "month")},
}

// gfTpl / gfTplRange: Einstellungen einer Grafana-Vorlage (Panel 0 = ganzes Dashboard).
func gfTpl(panel int, title string) map[string]string { return gfTplRange2(panel, title, "") }

func gfTplRange(panel int, title, rng string) map[string]string {
	return gfTplRange2(panel, title, rng)
}

func gfTplRange2(panel int, title, rng string) map[string]string {
	c := map[string]string{"dash": grafanaOverviewUID}
	if panel > 0 {
		c["panel"] = itoa(panel)
	}
	if title != "" {
		c["title"] = title
	}
	if rng != "" {
		c["range"] = rng
	}
	return c
}

func widgetTemplateByKey(key string) (widgetTemplate, bool) {
	for _, t := range widgetTemplates {
		if t.Key == key {
			return t, true
		}
	}
	return widgetTemplate{}, false
}

// widgetTemplateView: eine Vorlage für den Katalog (Name und Beschreibung übersetzt, Einstellungen als JSON).
type widgetTemplateView struct {
	widgetTemplate
	CfgJSON string
	Refresh int
	Size    int    // alte Breitenangabe 1–4
	CfgKind string // Art der Einstellungen des Widgets (WidgetDef.Config)
}

// widgetTemplatesFor: die Vorlagen, die ein Board anbieten kann – das Widget muss im Katalog des Boards stehen,
// die Person muss es sehen dürfen, und die Grafana-Vorlagen erscheinen nur, wenn Grafana eingerichtet ist.
func widgetTemplatesFor(lang string, defs func(string) (WidgetDef, bool), can func(string) bool, grafanaReady bool) []widgetTemplateView {
	var out []widgetTemplateView
	for _, t := range widgetTemplates {
		d, ok := defs(t.Type)
		if !ok || !can(d.Perm) || (t.Type == "grafana" && !grafanaReady) {
			continue
		}
		v := widgetTemplateView{widgetTemplate: t, Refresh: d.Refresh, CfgKind: d.Config, Size: min(4, max(1, (t.Span+2)/3))}
		v.Icon = d.Icon() // Symbol des Widgets (Vorgangsarten aus dem Register)
		v.Name, v.Desc = tr(lang, t.Name), tr(lang, t.Desc)
		if c, ok := v.Config["title"]; ok {
			cfg := map[string]string{}
			for k, x := range v.Config {
				cfg[k] = x
			}
			cfg["title"] = tr(lang, c)
			v.Config = cfg
		}
		b, _ := json.Marshal(v.Config)
		v.CfgJSON = string(b)
		if len(v.Config) == 0 {
			v.CfgJSON = "{}"
		}
		out = append(out, v)
	}
	return out
}

// leitstandGrafanaTemplates: die Grafana-Vorlagen für den Raster-Editor des Leitstands (ohne Vorschau).
func leitstandGrafanaTemplates(lang string) []widgetTemplateView {
	return widgetTemplatesFor(lang, func(t string) (WidgetDef, bool) { return WidgetDef{Type: t, icon: "ti-chart-line"}, t == "grafana" },
		func(string) bool { return true }, true)
}

// tplCatalogGroup: die Gruppe „Vorlagen“ am Ende des Katalogs (leer = keine Gruppe).
func (h *Handler) tplCatalogGroup(r *http.Request, defs func(string) (WidgetDef, bool), can func(string) bool) *WidgetCatalogGroup {
	lang := h.requestLang(r)
	_, ready := h.grafanaBaseCtx(r.Context())
	list := widgetTemplatesFor(lang, defs, can, ready)
	if len(list) == 0 {
		return nil
	}
	return &WidgetCatalogGroup{Name: tr(lang, tplCategory), Templates: list}
}

// applyWidgetTemplate: Einstellungen der Vorlage in eine neue Kachel (Vorschau und Einfügen); nur wenn die Vorlage
// zum Widget-Typ passt. Die Einstellungen sind Festwerte des Programms.
func applyWidgetTemplate(inst *WidgetInstance, key string) {
	t, ok := widgetTemplateByKey(strings.TrimSpace(key))
	if !ok || t.Type != inst.Type {
		return
	}
	if len(t.Config) == 0 {
		return
	}
	cfg := map[string]string{}
	for k, v := range t.Config {
		cfg[k] = v
	}
	inst.Config = cfg
}

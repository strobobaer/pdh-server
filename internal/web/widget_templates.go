package web

import (
	"encoding/json"
	"net/http"
	"slices"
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

	// Bereichs-Dashboards (Paket G1): Kennungen der mitgelieferten Dashboards unter grafana/provisioning.
	grafanaVorgaengeUID = "pdh-vorgaenge"
	grafanaAnlagenUID   = "pdh-anlagen-energie"
	grafanaBetriebUID   = "pdh-betrieb"
	grafanaPersonenUID  = "pdh-personen-zeit"

	// Störungen, Wartung und Material (Migration 800).
	grafanaStoerungenUID = "pdh-stoerungen-stillstand"
	grafanaWartungUID    = "pdh-wartung-termine"
	grafanaMaterialUID   = "pdh-material-lager"
)

type widgetTemplate struct {
	Perms                              []string // Rechte der Fachbereiche, die die Zahlen zusätzlich brauchen (grafana_area.go)
	Key, Name, Desc, Icon, Type, Group string
	Span, Height                       int // Lage im Raster (Breite in Spalten, Höhe in Zeilen); 0 = Vorgabe des Widgets
	Config                             map[string]string
	Persons                            bool // personenbezogen: nur mit dem Recht statistics.persons (grafana_stat.go)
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
	{Key: "pdh-planned-stops", Name: "Geplante Stillstände", Desc: "Laufende und kommende Stillstände aus Wartungen und Aufgaben, laufende zuerst, dann der nächste", Type: "list_planned_stops", Group: tplGroupPDH, Span: 6, Height: 3, Config: nil},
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
	{Key: "gfv-all", Name: "Vorgänge (ganzes Dashboard)", Desc: "Störungen, Tickets, Aufgaben und Wartung: offen, überfällig, Durchlaufzeit", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaVorgaengeUID, 0, "", "")},
	{Key: "gfv-faults", Name: "Offene Störungen (Statistik)", Desc: "Kennzahl: offene Störungen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaVorgaengeUID, 1, "Offene Störungen", "")},
	{Key: "gfv-tickets", Name: "Offene Tickets (Statistik)", Desc: "Kennzahl: offene Tickets", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaVorgaengeUID, 2, "Offene Tickets", "")},
	{Key: "gfv-tasks", Name: "Offene Aufgaben (Statistik)", Desc: "Kennzahl: offene Aufgaben", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaVorgaengeUID, 3, "Offene Aufgaben", "")},
	{Key: "gfv-maint", Name: "Offene Wartungsaufträge (Statistik)", Desc: "Kennzahl: offene Wartungsaufträge", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaVorgaengeUID, 4, "Offene Wartungsaufträge", "")},
	{Key: "gfv-overdue", Name: "Überfällige Vorgänge", Desc: "Kennzahl: wie viele offene Vorgänge ihren Termin überschritten haben", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaVorgaengeUID, 5, "Überfällig", "")},
	{Key: "gfv-lead", Name: "Durchlaufzeit Störungen", Desc: "Kennzahl: durchschnittliche Stunden bis zur Lösung, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaVorgaengeUID, 6, "Ø Durchlaufzeit Störungen", "30d")},
	{Key: "gfv-severity", Name: "Offene Störungen nach Schweregrad", Desc: "Kreis: wie sich die offenen Störungen verteilen", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaVorgaengeUID, 7, "Störungen nach Schweregrad", "")},
	{Key: "gfv-age", Name: "Alter offener Vorgänge", Desc: "Balken: wie lange die offenen Vorgänge schon liegen", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaVorgaengeUID, 9, "Alter offener Vorgänge", "")},
	{Key: "gfv-due", Name: "Fälligkeit offener Vorgänge", Desc: "Tabelle: offen, überfällig und fällig in 7 Tagen je Art", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaVorgaengeUID, 10, "Fälligkeit offener Vorgänge", "")},

	{Key: "gfa-all", Name: "Anlagen & Energie (ganzes Dashboard)", Desc: "Stillstände, Störungen je Anlage und Energieverbrauch", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaAnlagenUID, 0, "", "")},
	{Key: "gfa-running", Name: "Laufende Stillstände", Desc: "Kennzahl: Anlagen, die gerade stillstehen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaAnlagenUID, 1, "Laufende Stillstände", "")},
	{Key: "gfa-downtime", Name: "Stillstand der letzten 30 Tage", Desc: "Kennzahl: Stunden Stillstand in den letzten 30 Tagen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaAnlagenUID, 2, "Stillstand (30 Tage)", "30d")},
	{Key: "gfa-reasons", Name: "Stillstandsgründe", Desc: "Kreis: Stunden Stillstand nach Grund, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaAnlagenUID, 6, "Stillstandsgründe", "30d")},
	{Key: "gfa-down-asset", Name: "Stillstand je Anlage (Top 15)", Desc: "Balken: Anlagen mit den meisten Stillstandsstunden, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaAnlagenUID, 7, "Stillstand je Anlage", "30d")},
	{Key: "gfa-faults-asset", Name: "Störungen je Anlage (Statistik)", Desc: "Balken: Anlagen mit den meisten Störungen, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaAnlagenUID, 8, "Störungen je Anlage", "30d")},
	{Key: "gfa-energy-day", Name: "Energieverbrauch je Tag", Desc: "Verlauf: Verbrauch je Messstelle und Tag, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 4, Config: gfDash(grafanaAnlagenUID, 11, "Energieverbrauch je Tag", "30d")},
	{Key: "gfa-energy-top", Name: "Größte Energieverbraucher", Desc: "Balken: Messstellen mit dem höchsten Verbrauch, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaAnlagenUID, 12, "Größte Verbraucher", "30d")},

	{Key: "gfb-all", Name: "Betrieb gesamt (ganzes Dashboard)", Desc: "Die wichtigsten Kennzahlen auf einen Blick", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaBetriebUID, 0, "", "")},
	{Key: "gfb-overdue", Name: "Überfällig (alle Arten)", Desc: "Kennzahl: überfällige Störungen, Tickets, Aufgaben und Wartungen zusammen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaBetriebUID, 5, "Überfällig", "")},
	{Key: "gfb-weekly", Name: "Neue Vorgänge je Woche", Desc: "Verlauf: neue Störungen, Tickets, Aufgaben und Wartungen, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 4, Config: gfDash(grafanaBetriebUID, 9, "Neue Vorgänge je Woche", "90d")},
	{Key: "gfb-dept", Name: "Offene Vorgänge je Abteilung", Desc: "Balken: offene Vorgänge nach Abteilung", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaBetriebUID, 10, "Offene Vorgänge je Abteilung", "")},

	{Key: "gfs-all", Name: "Störungen & Stillstand (ganzes Dashboard)", Desc: "Offene Störungen, Bearbeitungszeit und Stillstand je Anlage und Grund", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaStoerungenUID, 0, "", "")},
	{Key: "gfs-stopped", Name: "Störungen mit stehender Anlage", Desc: "Kennzahl: offene Störungen, bei denen die Anlage steht", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaStoerungenUID, 2, "Störungen mit stehender Anlage", "")},
	{Key: "gfs-repair", Name: "Mittlere Bearbeitungszeit Störungen", Desc: "Kennzahl: Stunden von der Meldung bis zur Lösung, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaStoerungenUID, 4, "Mittlere Bearbeitungszeit", "30d")},
	{Key: "gfs-unplanned", Name: "Ungeplanter Stillstand", Desc: "Kennzahl: Stunden ungeplanter Stillstand, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaStoerungenUID, 6, "Ungeplanter Stillstand", "30d")},
	{Key: "gfs-weekly", Name: "Störungen je Woche (Anlage steht oder läuft)", Desc: "Verlauf: neue Störungen mit und ohne stehende Anlage, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 7, "Störungen je Woche", "90d")},
	{Key: "gfs-down-week", Name: "Stillstand je Woche (geplant und ungeplant)", Desc: "Verlauf: Stunden Stillstand je Woche, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 8, "Stillstand je Woche", "90d")},
	{Key: "gfs-repair-asset", Name: "Bearbeitungszeit je Anlage (Top 15)", Desc: "Balken: Anlagen mit der längsten Bearbeitungszeit, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 9, "Bearbeitungszeit je Anlage", "90d")},
	{Key: "gfs-open-asset", Name: "Offene Störungen je Anlage (Top 15)", Desc: "Balken: Anlagen mit den meisten offenen Störungen", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 10, "Offene Störungen je Anlage", "")},
	{Key: "gfs-reason", Name: "Stillstand je Anlage und Grund", Desc: "Tabelle: Anzahl und Stunden, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 11, "Stillstand je Anlage und Grund", "30d")},
	{Key: "gfs-reason-count", Name: "Häufigste Stillstandsgründe", Desc: "Balken: wie oft welcher Grund vorkam, letzte 30 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 12, "Häufigste Stillstandsgründe", "30d")},
	{Key: "gfs-age", Name: "Alter offener Störungen", Desc: "Balken: wie lange offene Störungen schon liegen", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaStoerungenUID, 13, "Alter offener Störungen", "")},

	{Key: "gfw-all", Name: "Wartung & Termine (ganzes Dashboard)", Desc: "Termintreue, überfällige und kommende Termine", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaWartungUID, 0, "", "")},
	{Key: "gfw-ontime", Name: "Termintreue der Wartung", Desc: "Kennzahl: Anteil pünktlich erledigter Wartungen, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaWartungUID, 1, "Termintreue der Wartung", "90d")},
	{Key: "gfw-overdue", Name: "Überfällige Wartungen (Statistik)", Desc: "Kennzahl: überfällige Wartungsaufträge, gezählt wie im PDH", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaWartungUID, 2, "Überfällige Wartungen", "")},
	{Key: "gfw-week", Name: "Wartungen fällig in 7 Tagen (Statistik)", Desc: "Kennzahl: offene Wartungsaufträge der nächsten 7 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaWartungUID, 3, "Wartungen in 7 Tagen", "")},
	{Key: "gfw-delay", Name: "Mittlere Verspätung der Wartung", Desc: "Kennzahl: Tage nach der Fälligkeit, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaWartungUID, 5, "Mittlere Verspätung", "90d")},
	{Key: "gfw-terms-late", Name: "Überfällige Termine (alle Arten)", Desc: "Kennzahl: Wartungen, Prüfpflichten und Wechselfristen", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaWartungUID, 6, "Überfällige Termine", "")},
	{Key: "gfw-ontime-week", Name: "Termintreue je Woche", Desc: "Verlauf: Anteil pünktlich erledigter Wartungen, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaWartungUID, 7, "Termintreue je Woche", "90d")},
	{Key: "gfw-done-week", Name: "Erledigte Wartungen je Woche", Desc: "Verlauf: pünktlich und verspätet erledigt, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaWartungUID, 8, "Erledigte Wartungen je Woche", "90d")},
	{Key: "gfw-coming", Name: "Kommende Termine je Kalenderwoche", Desc: "Balken: Wartungen, Prüfungen und Fristen der nächsten 12 Wochen", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 4, Config: gfDash(grafanaWartungUID, 9, "Kommende Termine", "")},
	{Key: "gfw-kinds", Name: "Termine nach Art", Desc: "Tabelle: überfällig, in 7 und in 30 Tagen je Art", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaWartungUID, 10, "Termine nach Art", "")},
	{Key: "gfw-late-asset", Name: "Überfällige Termine je Anlage (Top 15)", Desc: "Balken: Anlagen mit den meisten überfälligen Terminen", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaWartungUID, 11, "Überfällige Termine je Anlage", "")},
	{Key: "gfw-ontime-asset", Name: "Termintreue je Anlage", Desc: "Tabelle: erledigt, verspätet und Anteil pünktlich, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaWartungUID, 12, "Termintreue je Anlage", "90d")},
	{Key: "gfw-ontime-dept", Name: "Termintreue je Abteilung", Desc: "Tabelle: erledigt, verspätet und Anteil pünktlich, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaWartungUID, 13, "Termintreue je Abteilung", "90d")},

	{Key: "gfm-all", Perms: permsStock, Name: "Material & Lager (ganzes Dashboard)", Desc: "Mindestbestand, Lagerbewegungen und offene Bestellungen", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaMaterialUID, 0, "", "")},
	{Key: "gfm-low", Perms: permsStock, Name: "Teile unter Mindestbestand (Statistik)", Desc: "Kennzahl: Teile, deren Bestand den Mindestbestand erreicht hat", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaMaterialUID, 1, "Unter Mindestbestand", "")},
	{Key: "gfm-critical", Perms: permsStock, Name: "Teile mit kritischem Bestand", Desc: "Kennzahl: Teile am oder unter dem kritischen Bestand", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaMaterialUID, 2, "Kritischer Bestand", "")},
	{Key: "gfm-missing", Perms: permsPurchase, Name: "Unter Mindestbestand, nicht bestellt", Desc: "Kennzahl: knappe Teile ohne offene Bestellung", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaMaterialUID, 3, "Noch nicht bestellt", "")},
	{Key: "gfm-orders", Perms: permsPurchase, Name: "Offene Bestellungen (Statistik)", Desc: "Kennzahl: bestellt und noch nicht vollständig geliefert", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaMaterialUID, 4, "Offene Bestellungen", "")},
	{Key: "gfm-late", Perms: permsPurchase, Name: "Überfällige Lieferungen (Statistik)", Desc: "Kennzahl: Bestellungen mit überschrittenem Liefertermin", Type: "grafana", Group: tplGroupGrafana, Span: 3, Height: 2, Config: gfDash(grafanaMaterialUID, 5, "Überfällige Lieferungen", "")},
	{Key: "gfm-low-list", Perms: permsStock, Name: "Liste der Teile unter Mindestbestand", Desc: "Tabelle: Bestand und Mindestbestand, kritische Teile zuerst", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 4, Config: gfDash(grafanaMaterialUID, 7, "Teile unter Mindestbestand", "")},
	{Key: "gfm-moves", Perms: permsStock, Name: "Lagerbewegungen je Woche", Desc: "Verlauf: Zugänge, Entnahmen, Rückgaben, Umlagerungen, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaMaterialUID, 8, "Lagerbewegungen je Woche", "90d")},
	{Key: "gfm-status", Perms: permsPurchase, Name: "Bestellvorgänge nach Status", Desc: "Balken: offene Bestellvorgänge vom Angebot bis geliefert", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaMaterialUID, 9, "Bestellvorgänge nach Status", "")},
	{Key: "gfm-top", Perms: permsStock, Name: "Meistentnommene Teile (Top 20)", Desc: "Tabelle: Teile mit den meisten Entnahmen, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaMaterialUID, 10, "Meistentnommene Teile", "90d")},
	{Key: "gfm-asset", Perms: permsStock, Name: "Entnahmen je Anlage (Top 15)", Desc: "Balken: Anlagen mit den meisten Entnahmen, letzte 90 Tage", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaMaterialUID, 11, "Entnahmen je Anlage", "90d")},
	{Key: "gfm-late-list", Perms: permsPurchase, Name: "Liste der überfälligen Lieferungen", Desc: "Tabelle: Bestellung, Liefertermin und Tage überfällig", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaMaterialUID, 12, "Überfällige Lieferungen", "")},
	{Key: "gfm-idle", Perms: permsStock, Name: "Seit 12 Monaten nicht entnommene Teile", Desc: "Tabelle: Teile mit Bestand ohne Entnahme", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfDash(grafanaMaterialUID, 13, "Seit 12 Monaten nicht entnommen", "")},

	{Key: "gfp-all", Name: "Zeit je Person (ganzes Dashboard, personenbezogen)", Desc: "Gebuchte Stunden je Person – nur mit dem Recht „Statistik: personenbezogene Auswertungen“", Type: "grafana", Group: tplGroupGrafana, Span: 12, Height: 6, Config: gfDash(grafanaPersonenUID, 0, "", ""), Persons: true},
	{Key: "gf-time-kind", Name: "Zeit nach Art", Desc: "Kreis: wie sich die gebuchte Zeit auf die Arten verteilt", Type: "grafana", Group: tplGroupGrafana, Span: 6, Height: 4, Config: gfTplRange(9, "Zeit nach Art", "month")},
}

// gfTpl / gfTplRange: Einstellungen einer Grafana-Vorlage (Panel 0 = ganzes Dashboard).
func gfTpl(panel int, title string) map[string]string { return gfTplRange2(panel, title, "") }

func gfTplRange(panel int, title, rng string) map[string]string {
	return gfTplRange2(panel, title, rng)
}

// gfDash: Einstellungen einer Vorlage für ein beliebiges mitgeliefertes Dashboard (Panel 0 = ganzes Dashboard).
func gfDash(dash string, panel int, title, rng string) map[string]string {
	c := gfTplRange2(panel, title, rng)
	c["dash"] = dash
	return c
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
		if !ok || !can(d.Perm) || (t.Type == "grafana" && !grafanaReady) || (t.Persons && !can(permStatPersons)) || slices.ContainsFunc(t.Perms, func(p string) bool { return !can(p) }) {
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

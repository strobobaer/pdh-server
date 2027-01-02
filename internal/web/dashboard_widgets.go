package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
)

// Dashboard-Widgets: Jeder Benutzer stellt sich sein Dashboard aus einem
// Katalog zusammen (Schnellzugriffe, Kennzahlen, Listen, Persoenliches).
// Die Zusammenstellung liegt als JSON am Konto (users.dashboard_widgets);
// NULL = Standard. Jedes Widget laedt seinen Inhalt per htmx nach
// (GET /dashboard/w/{id}) und aktualisiert sich regelmaessig. Widgets mit
// Berechtigung erscheinen nur, wenn der Benutzer sie hat.

// WidgetInstance: ein Widget auf dem Dashboard eines Benutzers.
// Size (1–4) ist die alte Breitenangabe und bleibt gültig; Col/Row/Span/Height
// sind die Lage im Zwölf-Spalten-Raster (widget_grid.go), 0 = automatisch.
type WidgetInstance struct {
	ID     string            `json:"id"`
	Type   string            `json:"type"`
	Size   int               `json:"size"`             // Spalten 1–4 (alte Angabe)
	Col    int               `json:"col,omitempty"`    // Rasterspalte 1–12
	Row    int               `json:"row,omitempty"`    // Rasterzeile 1–40
	Span   int               `json:"span,omitempty"`   // Breite in Spalten 1–12
	Height int               `json:"height,omitempty"` // Höhe in Zeilen 1–6
	Config map[string]string `json:"config,omitempty"`
}

// WidgetDef: Eintrag im Widget-Katalog. Kind: zeigt das Widget eine Vorgangsart, gilt deren Symbol
// aus dem Register (Icon()), sonst das feste icon.
type WidgetDef struct {
	Type, Name, icon, Category, Desc string
	Kind                             string
	Size                             int    // Standardbreite in Spalten (1–4)
	Perm                             string // noetige Berechtigung ("" = alle)
	Config                           string // "" | "links" | "note" | "watch" | "docs"
	Refresh                          int    // Sekunden bis zur Aktualisierung (0 = nie)
	Single                           bool   // höchstens einmal je Dashboard (feste Element-IDs)
	Empty                            string // Listen: Satz ohne Einträge ("" = „Nichts offen – alles erledigt.“)
	DevDefault                       string // Vorgabe „Anzeigen auf“ für NEU hinzugefügte Kacheln ("" = allen Geräten | "mobile" | "desktop")
	load                             func(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error)
}

const (
	catQuick    = "Schnellzugriff"
	catStats    = "Kennzahlen"
	catLists    = "Listen"
	catPersonal = "Persönlich"
	maxWidgets  = 40
)

var widgetCategories = []string{catQuick, catStats, catLists, catPersonal}

var widgetDefs = []WidgetDef{
	{Type: "quick_actions", Name: "Schnellaktionen", icon: "ti-bolt", Category: catQuick, Size: 2, Desc: "Große Knöpfe für das, was du oft brauchst: melden, Zeit erfassen, Ersatzteil suchen …", load: loadQuickActions},
	{Type: "scan", Name: "Scannen", icon: "ti-scan", Category: catQuick, Size: 1, DevDefault: "mobile", Desc: "QR-Code oder Barcode mit der Handy-Kamera scannen – öffnet Anlage, Ersatzteil oder Kanban-Karte; auch für Handscanner", load: loadScan},
	{Type: "quickstart", Name: "Schnellstart", icon: "ti-bolt", Category: catQuick, Size: 2, Config: "qarea", Desc: "Die Schnellstart-Funktionen eines Bereichs als große Kacheln – dieselben wie im Menüband, für jeden Bereich eigens auswählbar", load: loadQuickstartTiles},
	{Type: "quick_links", Name: "Eigene Links", icon: "ti-link", Category: catQuick, Size: 1, Config: "links", Desc: "Deine Lesezeichen – Seiten im PDH oder im Netz", load: loadQuickLinks},
	{Type: "stat_tickets", Name: "Offene Tickets", Kind: "ticket", Category: catStats, Size: 1, Perm: "tickets.view", Refresh: 60, Desc: "Anzahl offener Tickets, davon kritisch", load: loadStatTickets},
	{Type: "stat_faults", Name: "Aktive Störungen", Kind: "fault", Category: catStats, Size: 1, Perm: "faults.view", Refresh: 30, Desc: "Störungen, die noch nicht behoben sind, davon neu gemeldet", load: loadStatFaults},
	{Type: "stat_maintenance", Name: "Wartung fällig", Kind: "maintenance_task", Category: catStats, Size: 1, Perm: "maintenance.view", Refresh: 300, Desc: "Bis heute fällige Wartungen, davon überfällig", load: loadStatMaintenance},
	{Type: "stat_stock", Name: "Nachbestellen", icon: "ti-package", Category: catStats, Size: 1, Perm: "inventory.view", Refresh: 300, Desc: "Ersatzteile unter Mindestbestand, davon kritisch", load: loadStatStock},
	{Type: "stat_kvp", Name: "KVP-Vorschläge", Kind: "kvp", Category: catStats, Size: 1, Perm: permKVPView, Refresh: 300, Desc: "Verbesserungsvorschläge, die auf eine Entscheidung warten, davon über der Rückmeldefrist", load: loadStatKVP},
	{Type: "stat_gauges", Name: "Messmittel fällig", icon: "ti-ruler-measure", Category: catStats, Size: 1, Perm: permGaugesView, Refresh: 300, Desc: "Messmittel mit abgelaufener oder bald ablaufender Kalibrierfrist, davon überfällig", load: loadStatGauges},
	{Type: "stat_tooling_parts", Name: "Kleinteile nach Zustand", icon: "ti-components", Category: catStats, Size: 1, Perm: permToolingView, Refresh: 300, Desc: "Kleinteile des Werkzeugarchivs: stumpf, außer Haus, im Einsatz, ohne scharfen Bestand und zu wenig einsatzbereit", load: loadStatToolingParts},
	{Type: "stat_tooling_stats", Name: "Werkzeugauswertung", icon: "ti-chart-bar", Category: catStats, Size: 1, Perm: permToolingView, Refresh: 900, Desc: "Werkzeugwechsel der letzten 12 Monate mit Anteil außerplanmäßig, Schärfungen und Ausmusterungen", load: loadStatToolingStats},
	{Type: "stat_tooling", Name: "Werkzeuge nach Zustand", icon: "ti-blade", Category: catStats, Size: 1, Perm: permToolingView, Refresh: 300, Desc: "Werkzeuge, die auf Schärfen warten, im Einsatz sind oder scharf im Lager liegen", load: loadStatTooling},
	{Type: "stat_lab", Name: "Prüfaufträge offen", icon: "ti-flask", Category: catStats, Size: 1, Perm: permLabView, Refresh: 300, Desc: "Prüfaufträge im Labor, die noch nicht bewertet sind, davon über dem Termin", load: loadStatLab},
	{Type: "stat_directory", Name: "Abgleich mit domainctl", icon: "ti-refresh", Category: catStats, Size: 1, Perm: permDirectorySync, Refresh: 300, Desc: "Kopien aus domainctl, die auf das Freischalten warten, und die Zahl der verknüpften Konten", load: loadStatDirectory},
	{Type: "stat_obligations", Name: "Prüfpflichten fällig", icon: "ti-clipboard-check", Category: catStats, Size: 1, Perm: "infrastructure.view|infrastructure.edit|infrastructure.obligations", Refresh: 600, Desc: "Prüfungen und Nachweise an Anlagen, die bald fällig sind, davon überfällig", load: loadStatObligations},
	{Type: "stat_purchases", Name: "Bestellungen offen", icon: "ti-truck-delivery", Category: catStats, Size: 1, Perm: permPurchaseView, Refresh: 300, Desc: "Bestellvorgänge, die noch nicht abgeschlossen sind, davon überfällig", load: loadStatPurchases},
	{Type: "stat_my_tasks", Name: "Meine Aufgaben", Kind: "task", Category: catStats, Size: 1, Refresh: 120, Desc: "Deine offenen Aufgaben, davon überfällig", load: loadStatMyTasks},
	{Type: "stat_my_hours", Name: "Meine Stunden", icon: "ti-clock", Category: catStats, Size: 1, Refresh: 120, Desc: "Erfasste Zeit diese Woche und heute", load: loadStatMyHours},
	{Type: "chart_trend", Name: "Verlauf 14 Tage", icon: "ti-chart-bar", Category: catStats, Size: 2, Refresh: 600, Desc: "Neue Tickets und Störungen pro Tag der letzten zwei Wochen", load: loadChartTrend},
	{Type: "stat_loans", Name: "Geliehen", icon: "ti-hand-grab", Category: catStats, Size: 1, Refresh: 300, Desc: "Offene Leihen von Betriebsmitteln, die du sehen darfst, davon überfällig", load: loadStatLoans},
	{Type: "stat_bm_orders", Name: "Betriebsmittel-Bestellungen", icon: "ti-truck-delivery", Category: catStats, Size: 1, Refresh: 300, Desc: "Offene Bestellungen der Terminal-Lager, die du sehen darfst, davon wartend auf Freigabe", load: loadStatBMOrders},
	{Type: "grafana", Name: "Grafana", icon: "ti-chart-line", Category: catStats, Size: 2, Perm: permGrafanaWidget, Config: "grafana", Single: false, Desc: "Ein Grafana-Dashboard oder einzelnes Panel (Diagramm, Kennzahl) eingebettet – Zeitraum, Aktualisierung und eine Variable wählbar; nur mit Recht „Statistik ansehen“", load: loadGrafanaWidget},
	{Type: "vg_table", Name: "Offene Vorgänge", icon: "ti-table", Category: catLists, Size: 4, Single: true, Desc: "Alle offenen Störungen, Tickets, Wartungen und Aufgaben als Tabelle, Kacheln oder Board – wie im Leitstand nach Art, „nur überfällig“ und „ohne Zuständigen“ filterbar", load: loadOpenView},
	{Type: "vg_timeline", Name: "Zeitstrahl", icon: "ti-timeline", Category: catLists, Size: 4, Single: true, Desc: "Offene Vorgänge mit Termin im Zeitstrahl – Termin per Ziehen verschieben, Doppelklick öffnet", load: loadNone},
	{Type: "list_mine", Name: "Mir zugewiesen", icon: "ti-user-check", Category: catLists, Size: 2, Refresh: 60, Desc: "Deine offenen Tickets, Störungen, Aufgaben und Wartungen – das Dringendste zuerst", load: loadListMine},
	{Type: "list_faults", Name: "Aktuelle Störungen", Kind: "fault", Category: catLists, Size: 2, Perm: "faults.view|tickets.view|maintenance.view", Config: "vorg", Refresh: 30, Desc: "Die neuesten offenen Vorgänge einer Art mit Anlage und Zähler – Störung, Wartung, Ticket oder Aufgabe unter Einstellungen wählbar (Vorgabe: Störungen); als Liste, Kacheln oder Board", load: loadListFaults},
	{Type: "list_maintenance", Name: "Wartungen nächste 7 Tage", Kind: "maintenance_task", Category: catLists, Size: 2, Perm: "maintenance.view", Refresh: 300, Desc: "Was in den nächsten Tagen fällig wird", load: loadListMaintenance},
	{Type: "list_maint_paused", Name: "Unterbrochene Wartungen", icon: "ti-player-pause", Category: catLists, Size: 2, Perm: "maintenance.view", Refresh: 120, Empty: "Keine Wartung ist unterbrochen.", Desc: "Rundgänge und Wartungen, die jemand unterbrochen hat – mit Station, Person und Zeitpunkt", load: loadListMaintPaused},
	{Type: "list_downtimes", Name: "Laufende Stillstände", Kind: "downtime", Category: catLists, Size: 2, Perm: permDowntimeView + "|" + permDowntimeEdit, Refresh: 60, Empty: "Keine Anlage steht still.", Desc: "Stillstände, die gerade laufen, der längste zuerst", load: loadListDowntimes},
	{Type: "list_planned_stops", Name: "Geplante Stillstände", Kind: "downtime", Category: catLists, Size: 2, Perm: permDowntimeView + "|" + permDowntimeEdit, Refresh: 300, Empty: "Kein Stillstand geplant.", Desc: "Laufende und kommende Stillstände aus Wartungen und Aufgaben, laufende zuerst, dann der nächste", load: loadListPlannedStops},
	{Type: "list_setups", Name: "Laufende Rüstzeiten", Kind: setupRef, Category: catLists, Size: 2, Perm: permSetupView, Refresh: 60, Empty: "Gerade wird nirgends gerüstet.", Desc: "Rüstzeiten, die gerade laufen – rot, wenn die Höchstdauer überschritten ist", load: loadListSetups},
	{Type: "project_timeline", Name: "Projekt-Zeitstrahl", icon: "ti-diamond", Category: catLists, Size: 4, Perm: permProjectsView, Config: "mstl", Refresh: 600, Desc: "Ein oder mehrere Projekte als Zeitstrahl: Projektbalken, Meilensteine als Raute in Statusfarbe und die Linie für heute – Antippen zeigt Termine, Status und Verantwortliche", load: loadProjectTimeline},
	{Type: "list_overhauls", Name: "Generalüberholungen", icon: "ti-tools", Category: catLists, Size: 2, Perm: permProjectsView + "|maintenance.view", Refresh: 300, Empty: "Keine Generalüberholung läuft oder steht an.", Desc: "Laufende und kommende Generalüberholungen (Wartung mit Projekt) mit Termin, laufende zuerst", load: loadListOverhauls},
	{Type: "list_budget", Name: "Budget über Plan", icon: "ti-coin", Category: catLists, Size: 2, Perm: permBudgetView, Refresh: 600, Empty: "Kein offenes Projekt hat 80 % seines Budgets erreicht.", Desc: "Offene Projekte, deren Kosten 80 % oder mehr vom Plan erreicht haben, die höchsten zuerst", load: loadListBudget},
	{Type: "list_resources", Name: "Ressourcen-Engpässe", icon: "ti-users-group", Category: catLists, Size: 2, Perm: permProjectsView, Refresh: 600, Empty: "In den nächsten Wochen ist kein Einsatz doppelt belegt oder von Abwesenheit betroffen.", Desc: "Geplante Projekteinsätze der nächsten acht Wochen mit Doppelbelegung oder Abwesenheit", load: loadListResources},
	{Type: "list_milestones", Name: "Nächste Meilensteine", icon: "ti-diamond", Category: catLists, Size: 2, Perm: permProjectsView, Refresh: 300, Empty: "Keine offenen Meilensteine.", Desc: "Die nächsten offenen Meilensteine aller Projekte, die du sehen darfst; verpasste in Rot", load: loadListMilestones},
	{Type: "list_projects", Name: "Offene Projekte", Kind: "project", Category: catLists, Size: 2, Perm: permProjectsView, Refresh: 300, Empty: "Keine offenen Projekte.", Desc: "Nicht abgeschlossene Projekte, der nächste Endtermin zuerst", load: loadListProjects},
	{Type: "stat_tailnet", Name: "Tailnet-Zugang", icon: "ti-world-share", Category: catStats, Size: 1, Perm: permNetwork, Refresh: 300, Desc: "Ob dieser Server über Tailscale mit https erreichbar ist", load: loadStatTailnet},
	{Type: "stat_warp", Name: "Cloudflare-Geräte", icon: "ti-device-mobile-check", Category: catStats, Size: 1, Perm: permNetwork, Refresh: 300, Desc: "Ob der Zugang für Handys und PCs über die Cloudflare-App offen ist, mit Zahl der zugelassenen Personen", load: loadStatWarp},
	{Type: "stat_warp_terminals", Name: "Terminals über Cloudflare", icon: "ti-device-tablet", Category: catStats, Size: 1, Perm: permNetwork, Refresh: 300, Desc: "Ob der Zugang für Terminals über Cloudflare offen ist, mit Zahl der freigegebenen Terminals und Hinweis vor dem Ablauf", load: loadStatWarpTerms},
	{Type: "stat_2fa", Name: "Konten ohne 2FA", icon: "ti-device-mobile-check", Category: catStats, Size: 1, Perm: permTwoFactorReset, Refresh: 600, Desc: "Aktive Konten ohne Zwei-Faktor, davon mit Rechteverlust bei eingeschalteter Regel", load: loadStatTwoFactor},
	{Type: "stat_mcp", Name: "KI-Zugang", icon: "ti-plug-connected", Category: catStats, Size: 1, Perm: permMCPUse + "|" + permMCPAdmin, Refresh: 600, Desc: "Deine gültigen Zugänge für KI-Werkzeuge (Claude-Verbindungen und Schlüssel), mit Hinweis vor dem Ablauf, bei wartenden Löschanträgen und bei Buchungen, die du noch bestätigen musst", load: loadStatMCP},
	{Type: "list_vault", Name: "Kennwörter", icon: "ti-lock-password", Category: catLists, Size: 1, Perm: permVaultUse + "|" + permVaultView, Refresh: 300, Empty: "Der Kennwort-Tresor ist nicht eingeschaltet, oder es ist nichts offen.", Desc: "Dein Zugang zum Kennwort-Tresor mit dem nächsten Schritt; für Verwalter dazu, was offen ist", load: loadListVault},
	{Type: "stat_attach_cleanup", Name: "Anhänge gelöschter Vorgänge", icon: "ti-paperclip", Category: catStats, Size: 1, Perm: permAttachCleanup, Refresh: 3600, Desc: "Anhänge, deren Vorgang es nicht mehr gibt, mit Größe", load: loadStatAttachCleanup},
	{Type: "stat_mcp_setup", Name: "KI-Änderungen", icon: "ti-arrow-back-up", Category: catStats, Size: 1, Perm: permMCPSetup, Refresh: 600, Desc: "Was die KI beim Einrichten in deinem Namen geändert hat, mit „Zurücknehmen“, und Vorschläge, die auf die Übernahme warten", load: loadStatMCPSetup},
	{Type: "stat_users", Name: "Aktive Benutzer", icon: "ti-users", Category: catStats, Size: 1, Perm: permUsersManage, Refresh: 600, Desc: "Aktive Konten, davon deaktiviert", load: loadStatUsers},
	{Type: "stat_users_never", Name: "Nie angemeldet", icon: "ti-user-off", Category: catStats, Size: 1, Perm: permUsersManage, Refresh: 600, Desc: "Aktive Personen, die sich noch nie angemeldet haben", load: loadStatUsersNever},
	{Type: "list_users_open", Name: "Benutzer: offene Punkte", icon: "ti-user-question", Category: catLists, Size: 2, Perm: permUsersManage, Refresh: 600, Empty: "Bei allen Personen ist alles eingetragen.", Desc: "Aktive Personen ohne Abteilung, ohne Rolle oder nie angemeldet", load: loadListUsersOpen},
	{Type: "list_users_dept", Name: "Benutzer nach Abteilung", icon: "ti-users-group", Category: catLists, Size: 1, Perm: permUsersManage, Refresh: 600, Empty: "Keine Benutzer.", Desc: "Aktive Konten je Abteilung", load: loadListUsersDept},
	{Type: "list_users_role", Name: "Benutzer nach Rolle", icon: "ti-shield-lock", Category: catLists, Size: 1, Perm: permUsersManage, Refresh: 600, Empty: "Keine Benutzer.", Desc: "Aktive Konten je Rolle", load: loadListUsersRole},
	{Type: "list_users_recent", Name: "Zuletzt angemeldet", icon: "ti-user-check", Category: catLists, Size: 2, Perm: permUsersManage, Refresh: 120, Empty: "Noch niemand angemeldet.", Desc: "Die Personen, die zuletzt im PDH angemeldet waren", load: loadListUsersRecent},
	{Type: "server_load", Name: "Serverauslastung", icon: "ti-activity", Category: catStats, Size: 2, Perm: permLoadView, Refresh: 60, Single: true, Desc: "Vier Ampeln des Servers: Prozessor, Arbeitsspeicher, vollstes Laufwerk und Datenbank, je mit dem Verlauf eines Tages", load: loadServerLoadWidget},
	{Type: "server_access", Name: "Server-Zugänge", icon: "ti-key", Category: catStats, Size: 2, Perm: permCloudflare, Refresh: 60, Single: true, Desc: "SSH-Zugang über Cloudflare, SSH-Dienst und Schlüssel je Server und offene Terminals im Browser – nur für Personen, die die Karte „SSH-Zugang über Cloudflare“ sehen", load: loadServerAccessWidget},
	{Type: "internet_access", Name: "Internetzugang", icon: "ti-world-check", Category: catStats, Size: 2, Perm: permServerConfig, Refresh: 300, Single: true, Desc: "Stammzertifikate der Firewall mit Ablauf, Proxy, letzte Prüfung der Verbindung und wartende Änderungen – nur für Administratoren mit dem Recht „Server-Einstellungen“", load: loadInternetWidget},
	{Type: "list_log_errors", Name: "Fehler im Protokoll", icon: "ti-file-analytics", Category: catLists, Size: 2, Perm: permSystemLogs, Refresh: 300, Single: true, Desc: "Anzahl und neueste Fehler der letzten 24 Stunden aus PDH und den Diensten am Server – nur für Administratoren mit dem Recht „Server-Protokoll ansehen“", load: loadListLogErrors},
	{Type: "list_device_errors", Name: "Geräte mit Fehlermeldungen heute", icon: "ti-alert-circle", Category: catLists, Size: 2, Perm: permITMessages, Refresh: 300, Single: true, Empty: "Heute hat kein Gerät einen Fehler gemeldet.", Desc: "IT-Geräte, die seit Mitternacht Fehler gemeldet haben (Syslog), die meisten zuerst", load: loadListDeviceErrors},
	{Type: "list_protocols", Name: "Protokolle zur Freigabe", icon: "ti-file-certificate", Category: catLists, Size: 2, Perm: permFormsView, Refresh: 300, Empty: "Nichts wartet auf deine Freigabe.", Desc: "Protokoll-Entwürfe, die du freigeben darfst: Wartung, Zeit, Wochenbericht, Vorgangsplanung und Projekt", load: loadListProtocols},
	{Type: "list_doc_drafts", Name: "Vorlagen in Arbeit", icon: "ti-edit", Category: catLists, Size: 2, Perm: permFormsView, Refresh: 300, Empty: "Keine Vorlage wartet auf dich.", Desc: "Vorlagen mit offenem Entwurf, die du gestalten darfst, solche in Prüfung, die du freigeben darfst, und Ableitungen mit „bitte prüfen“", load: loadListDocDrafts},
	{Type: "list_form_drafts", Name: "Meine Formular-Entwürfe", icon: "ti-forms", Category: catLists, Size: 2, Perm: permFormsView, Refresh: 120, Empty: "Keine offenen Entwürfe.", Desc: "Deine angefangenen Ausfüllformulare, auch die aus der PDH-App, die noch nicht abgegeben sind", load: loadListFormDrafts},
	{Type: "list_lab", Name: "Offene Prüfaufträge", icon: "ti-flask", Category: catLists, Size: 2, Perm: permLabView, Refresh: 300, Empty: "Keine offenen Prüfaufträge.", Desc: "Prüfaufträge im Labor, die noch nicht bewertet sind, der nächste Termin zuerst", load: loadListLab},
	{Type: "list_lab_flow", Name: "Labor: Anträge, Proben und Warnhinweise", icon: "ti-send", Category: catLists, Size: 2, Perm: permLabView, Refresh: 300, Empty: "Kein Antrag, keine offene Probe, kein Warnhinweis.", Desc: "Anträge, die auf das Labor warten, angeforderte Proben und n.i.O.-Ergebnisse, die noch nicht nachgeprüft sind", load: loadListLabFlow},
	{Type: "list_legal", Name: "Rechtskataster", icon: "ti-scale", Category: catLists, Size: 2, Perm: "legal.view|legal.edit", Refresh: 600, Empty: "Nichts zu prüfen.", Desc: "Geänderte Vorschriften, fällige Pflichten und noch nicht bewertete Vorschriften", load: loadListLegal},
	{Type: "list_legal_company", Name: "Betriebliche Pflichten", icon: "ti-building", Category: catLists, Size: 2, Refresh: 600, Empty: "Keine betriebliche Pflicht ist fällig.", Desc: "Pflichten ohne Anlage, die überfällig oder bald fällig sind oder keine Frist haben: die du sehen darfst oder für die du zuständig bist", load: loadListLegalCompany},
	{Type: "list_obligations", Name: "Fällige Prüfpflichten", icon: "ti-clipboard-check", Category: catLists, Size: 2, Perm: "infrastructure.view|infrastructure.edit|infrastructure.obligations", Refresh: 600, Empty: "Keine Prüfung fällig.", Desc: "Prüfungen und Nachweise an Anlagen, die überfällig sind oder bald fällig werden", load: loadListObligations},
	{Type: "list_it", Name: "IT: offline und in Wartung", icon: "ti-server", Category: catLists, Size: 2, Perm: "it.view|it.edit", Refresh: 120, Empty: "Kein Gerät offline oder in Wartung.", Desc: "IT-Geräte, die nicht erreichbar sind, danach die in Wartung", load: loadListIT},
	{Type: "list_it_deletions", Name: "IT: Löschungen", icon: "ti-trash-x", Category: catLists, Size: 2, Perm: itNetPermAdmin, Refresh: 300, Empty: "Kein IT-Asset ist zum Löschen vorgemerkt.", Desc: "Zum Löschen vorgemerkte IT-Assets mit Datum, was neu zu bestätigen ist, und der letzte Auftrag", load: loadListITDeletions},
	{Type: "list_esppdh", Name: "Messgeräte", icon: "ti-cpu", Category: catLists, Size: 2, Perm: permESPWidget, Refresh: 60, Empty: "Kein Messgerät angelegt.", Desc: "ESPPDH-Geräte mit Ampel: außerhalb der Grenzen und stumme zuerst, dazu der letzte Wert", load: loadListESPPDH},
	{Type: "list_purchases", Name: "Offene Bestellungen", icon: "ti-truck-delivery", Category: catLists, Size: 2, Perm: permPurchaseView, Refresh: 300, Empty: "Keine offenen Bestellungen.", Desc: "Bestellvorgänge, die noch nicht abgeschlossen sind, überfällige zuerst", load: loadListPurchases},
	{Type: "list_construction", Name: "Anlagen im Bau", icon: "ti-barrier-block", Category: catLists, Size: 2, Perm: "infrastructure.view|infrastructure.edit", Refresh: 300, Empty: "Keine Anlage im Bau.", Desc: "Anlagen im Projektmodus, an denen du beteiligt bist, mit Projekt", load: loadListConstruction},
	{Type: "list_handover", Name: "Vor der Übergabe", icon: "ti-transfer-in", Category: catLists, Size: 2, Perm: "infrastructure.view|infrastructure.edit", Refresh: 300, Empty: "Keine Anlage im Bau.", Desc: "Anlagen im Bau mit der Zahl der offenen Punkte vor der Übergabe in den Betrieb", load: loadListHandover},
	{Type: "stat_equipment_state", Name: "Geräte & Fahrzeuge nach Stand", icon: "ti-forklift", Category: catStats, Size: 2, Perm: permEquipmentView, Refresh: 300, Desc: "Prüfungen überfällig und bald fällig, Geräte mit offenen Vorgängen – jede Zahl führt in die Liste", load: loadStatEquipmentState},
	{Type: "list_equipment_hot", Name: "Auffälligste Geräte", icon: "ti-forklift", Category: catLists, Size: 2, Perm: permEquipmentView, Refresh: 300, Empty: "Alles in Ordnung – keine Auffälligkeiten.", Desc: "Geräte und Fahrzeuge mit überfälliger Prüfung oder offenem Vorgang, die dringendsten zuerst", load: loadListEquipmentHot},
	{Type: "list_equipment_due", Name: "Nächste Prüffristen der Geräte", icon: "ti-clipboard-check", Category: catLists, Size: 2, Perm: permEquipmentView, Refresh: 600, Empty: "Keine Prüffristen eingetragen.", Desc: "Die nächsten Prüftermine der Geräte, Fahrzeuge und Gebäude, überfällige zuerst", load: loadListEquipmentDue},
	{Type: "list_equipment_captured", Name: "Erfassen", icon: "ti-gas-station", Category: catLists, Size: 2, Perm: permEquipmentView, Refresh: 120, Empty: "Noch keine Werte erfasst.", Desc: "Sprung zum Tanken und Eintragen von Zählerständen, darunter die zuletzt eingetragenen Werte der Geräte und Fahrzeuge", load: loadListEquipmentCaptured},
	{Type: "list_file_exports", Name: "Energie-Exporte", icon: "ti-files", Category: catLists, Size: 2, Perm: "export.read", Refresh: 120, Empty: "Kein Energie-Export eingerichtet.", Desc: "Zustand der Dateien für das Energiemanagement (Efficio und Fuhrpark): letzter Lauf, wartende Dateien und Fehler", load: loadListFileExports},
	{Type: "stat_plant_state", Name: "Anlagen nach Zustand", icon: "ti-building-factory-2", Category: catStats, Size: 2, Perm: "infrastructure.view|infrastructure.edit", Refresh: 120, Desc: "Alle Anlagen nach Ampel (rot, gelb, grün) und im Stillstand – Ampelregel wie die Schnellübersicht, jede Zahl führt in die Liste", load: loadStatPlantState},
	{Type: "list_plant_hot", Name: "Auffälligste Anlagen", icon: "ti-building-factory-2", Category: catLists, Size: 2, Perm: "infrastructure.view|infrastructure.edit", Refresh: 120, Empty: "Alles in Ordnung – keine Auffälligkeiten.", Desc: "Anlagen auf Rot oder Gelb und im Stillstand, die dringendsten zuerst", load: loadListPlantHot},
	{Type: "list_chamber_failures", Name: "Trockenkammern: Ausfälle", icon: "ti-temperature", Category: catLists, Size: 2, Perm: permChamberStats, Refresh: 600, Empty: "Keine Ausfälle in den letzten 12 Monaten.", Desc: "Ausgefallene Bauteile je Trockenkammer in den letzten 12 Monaten, die meisten zuerst", load: loadListChamberFailures},
	{Type: "stat_due_shifts", Name: "Verschobene Fälligkeiten", icon: "ti-calendar-repeat", Category: catStats, Size: 2, Perm: permDueView, Refresh: 600, Desc: "Termine, die auf einen Arbeitstag verlegt wurden, und Termine auf freien Tagen zum Bestätigen", load: loadStatDueShifts},
	{Type: "site_plan", Name: "Lageplan", icon: "ti-map-2", Category: catLists, Size: 2, Perm: "infrastructure.view|infrastructure.edit", Single: true, Desc: "Der Geländeplan mit anklickbaren Flächen – ein Klick führt bis zur Anlage und öffnet ihre Seite", load: loadNone},
	{Type: "plant_watch", Name: "Anlagen-Schnellübersicht", icon: "ti-eye", Category: catLists, Size: 2, Perm: "infrastructure.view", Config: "watch", Refresh: 60, Desc: "Ampel einer Schnellübersicht – z. B. alle Trockenkammern mit NOK-Bauteilen und offenen Störungen", load: loadPlantWatch},
	{Type: "list_letterhead_own", Name: "Dokumente mit eigenem Kopf oder Fuß", icon: "ti-layout-navbar", Category: catLists, Size: 2, Perm: permFormsLetterhead, Refresh: 300, Empty: "Alle Dokumente tragen den Firmenkopf.", Desc: "Vorlagen, die bewusst vom firmenweiten Kopf oder Fuß abweichen", load: loadListLetterheadOwn},
	{Type: "list_mail_signatures", Name: "E-Mail-Signaturen", icon: "ti-signature", Category: catLists, Size: 2, Perm: permDesignView, Refresh: 600, Empty: "Keine Signatur, die du sehen darfst.", Desc: "Signatur der PDH-Mails und der Microsoft-365-Signaturen mit ihrem Stand", load: loadListMailSignatures},
	{Type: "list_gauges", Name: "Fällige Messmittel", icon: "ti-ruler-measure", Category: catLists, Size: 2, Perm: permGaugesView, Refresh: 300, Desc: "Messmittel mit abgelaufener oder bald ablaufender Kalibrierfrist", load: loadListGauges},
	{Type: "list_tooling_waiting", Name: "Werkzeuge: wartet auf Schärfen", icon: "ti-blade", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Nichts wartet auf Schärfen.", Desc: "Stumpfe Werkzeuge und offene Vorschläge zum Ausmustern", load: loadListToolingWaiting},
	{Type: "list_tooling_heads", Name: "Köpfe und Messer", icon: "ti-slice", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Kein Kopf für Messer angelegt.", Desc: "Zerspanerköpfe mit den Messern darin: stumpfe, fällige und fehlende Messer zuerst", load: loadListToolingHeads},
	{Type: "list_tooling_orders", Name: "Werkzeuge beim Schärfen", icon: "ti-truck-delivery", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Kein Schärfauftrag und keine Sendung offen.", Desc: "Laufende Schärfaufträge und Sendungen, überfällige Rückkehr und fehlende Ergebnisse zuerst", load: loadListToolingOrders},
	{Type: "list_tooling_costs", Name: "Schärfkosten fehlen", icon: "ti-receipt", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Keine Schärfkosten offen.", Desc: "Sendungen der letzten zwölf Monate, zu denen der Rechnungsbetrag noch fehlt – nur für Personen, die Schärfkosten eintragen dürfen", load: loadListToolingCosts},
	{Type: "list_tooling_changes", Name: "Letzte Werkzeugwechsel", icon: "ti-replace", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Noch kein Wechsel gebucht.", Desc: "Zuletzt eingebaute und ausgebaute Werkzeuge mit Einsatzstelle und Person", load: loadListToolingChanges},
	{Type: "list_tooling_due", Name: "Fällige Werkzeugwechsel", icon: "ti-alarm", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Kein Werkzeugwechsel ist fällig.", Desc: "Einsatzstellen, an denen ein Wechsel fällig oder bald fällig ist oder der Stand fehlt", load: loadListToolingDue},
	{Type: "list_tooling_unplanned", Name: "Außerplanmäßige Werkzeugwechsel", icon: "ti-replace", Category: catLists, Size: 2, Perm: permToolingView, Refresh: 300, Empty: "Kein außerplanmäßiger Wechsel in den letzten 30 Tagen.", Desc: "Außerplanmäßige Wechsel der letzten 30 Tage mit Grund", load: loadListToolingUnplanned},
	{Type: "list_loans", Name: "Offene Leihen", icon: "ti-hand-grab", Category: catLists, Size: 2, Refresh: 300, Empty: "Nichts geliehen.", Desc: "Geliehene Betriebsmittel mit Person, Teil, Menge und Termin, überfällige zuerst", load: loadListLoans},
	{Type: "list_bm_orders", Name: "Offene Betriebsmittel-Bestellungen", icon: "ti-truck-delivery", Category: catLists, Size: 2, Refresh: 300, Empty: "Nichts bestellt.", Desc: "Bestellungen der Terminal-Lager beim Zentrallager mit Artikeln und Stand", load: loadListBMOrders},
	{Type: "list_stock", Name: "Bestellliste", icon: "ti-shopping-cart", Category: catLists, Size: 2, Perm: "inventory.view", Refresh: 300, Desc: "Ersatzteile unter Mindestbestand mit Bestand und Lagerort", load: loadListStock},
	{Type: "my_calendar", Name: "Mein Kalender", icon: "ti-calendar", Category: catPersonal, Size: 2, Perm: "calendar.view", Refresh: 300, Desc: "Deine nächsten 7 Tage: Schicht, Urlaub, fällige Vorgänge und Prüfpflichten", load: loadMyCalendar},
	{Type: "shift_grid", Name: "Schichtplan", icon: "ti-calendar-week", Category: catLists, Size: 4, Perm: "shifts.view", Refresh: 600, Desc: "Der Schichtplan wie im Planer: Schichten × Tage mit den Namen, darunter Sonderdienste und Bereitschaft (mit Telefon) – Woche, Schichtmodell und Feldhöhe oben wählen", load: loadNone},
	{Type: "team_shifts", Name: "Schichtplan Team", icon: "ti-calendar-user", Category: catLists, Size: 4, Perm: "shifts.view", Refresh: 600, Desc: "Wer aus deiner Abteilung in den nächsten 7 Tagen welche Schicht hat – mit Urlaub und Abwesenheit", load: loadTeamShifts},
	{Type: "my_shifts", Name: "Meine Schichten", icon: "ti-calendar-time", Category: catPersonal, Size: 2, Refresh: 600, Desc: "Deine Schichten der nächsten 7 Tage", load: loadMyShifts},
	{Type: "list_qr_phones", Name: "Meine verknüpften Handys", icon: "ti-device-mobile-check", Category: catPersonal, Size: 1, Refresh: 600, Empty: "Die Anmeldung per QR-Code ist nicht eingeschaltet.", Desc: "Deine Handys, mit denen du dich am PC per QR-Code anmeldest – nur für dich sichtbar", load: loadListQRPhones},
	{Type: "documents", Name: "Dokumente", icon: "ti-files", Category: catLists, Size: 2, Config: "docs", Desc: "Bilder, PDF, Word- und Excel-Dateien anzeigen – mehrere wechseln sich ab", load: loadDisplayDocs},
	{Type: "note", Name: "Notizzettel", icon: "ti-note", Category: catPersonal, Size: 1, Config: "note", Desc: "Eine persönliche Notiz, nur für dich sichtbar", load: loadNote},
}

func widgetDef(t string) (WidgetDef, bool) {
	for _, d := range widgetDefs {
		if d.Type == t {
			return d, true
		}
	}
	return WidgetDef{}, false
}

// defaultWidgets: Zusammenstellung fuer Benutzer ohne eigene Auswahl und ohne
// Firmenstandard (user_defaults.go) – Kennzahlen, Persoenliches und die
// frueher fest eingebauten Teile (Tabelle, Zeitstrahl, Stoerungen,
// Schichten, Wartung).
func defaultWidgets() []WidgetInstance {
	types := []string{"stat_tickets", "stat_faults", "stat_maintenance", "stat_stock", "quick_actions", "list_mine",
		"vg_table", "vg_timeline", "list_faults", "my_shifts", "list_maintenance"}
	var out []WidgetInstance
	for i, t := range types {
		d, _ := widgetDef(t)
		size := d.Size
		if t == "list_maintenance" {
			size = 4 // volle Zeile wie frueher „Wartung fällig“
		}
		out = append(out, WidgetInstance{ID: fmt.Sprintf("d%d", i+1), Type: t, Size: size})
	}
	return out
}

// loadNone: Widgets ohne Serverdaten (Tabelle, Zeitstrahl zeichnen sich im
// Browser aus den Vorgängen der Dashboard-Seite).
func loadNone(*Handler, context.Context, string, WidgetInstance, func(string) bool) (any, error) {
	return nil, nil
}

// ── Laden/Speichern ──────────────────────────────────────────

func (h *Handler) userWidgets(ctx context.Context, uid string) []WidgetInstance {
	var raw []byte
	var role string
	if h.db != nil && uid != "" {
		_ = h.db.QueryRow(ctx, `SELECT dashboard_widgets, COALESCE(role, '') FROM users WHERE id = $1::uuid`, uid).Scan(&raw, &role)
	} else if uid != "" { // nur Tests ohne Datenbank
		role = h.getUpdateSetting(ctx, "users."+uid+".role", "")
	}
	var list []WidgetInstance
	if len(raw) == 0 || json.Unmarshal(raw, &list) != nil {
		// nichts Eigenes: Vorgabe der Rolle (dashboard_roles.go), sonst
		// Firmenstandard (user_defaults.go), sonst Vorgabe im Code.
		if rw := h.roleWidgets(ctx, role); rw != nil {
			return layoutWidgets(rw)
		}
		if c := h.companyWidgets(ctx); c != nil {
			// Alte Stände ohne Lage werden beim Lesen eingerastet (widget_grid.go).
			return layoutWidgets(c)
		}
		return layoutWidgets(defaultWidgets())
	}
	return layoutWidgets(list)
}

// sanitizeWidgets prueft eine vom Browser gesendete Zusammenstellung der Startseite.
func sanitizeWidgets(in []WidgetInstance) ([]WidgetInstance, error) {
	return sanitizeWidgetsFor(startBoard, in)
}

// widgetLink: ein Eintrag aus "Eigene Links".
type widgetLink struct{ Name, URL string }

// parseLinks: Zeilen "Name | Adresse"; nur PDH-Pfade (/…) oder http(s).
func parseLinks(s string) []widgetLink {
	var out []widgetLink
	for _, line := range strings.Split(s, "\n") {
		name, u, ok := strings.Cut(line, "|")
		if !ok {
			u, name = line, ""
		}
		name, u = strings.TrimSpace(name), strings.TrimSpace(u)
		if u == "" || !safeWidgetURL(u) {
			continue
		}
		if name == "" {
			name = u
		}
		out = append(out, widgetLink{Name: name, URL: u})
		if len(out) == 12 {
			break
		}
	}
	return out
}

func safeWidgetURL(u string) bool {
	if strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
		return true
	}
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "https" || p.Scheme == "http") && p.Host != ""
}

func cleanLinks(s string) string {
	var lines []string
	for _, l := range parseLinks(s) {
		lines = append(lines, l.Name+" | "+l.URL)
	}
	return strings.Join(lines, "\n")
}

// ── Ansicht ─────────────────────────────────────────────────

// DashboardWidgetView: ein Widget fuer die Dashboard-Seite.
type DashboardWidgetView struct {
	WidgetInstance
	Def   WidgetDef
	Title string
}

// widgetBgColors: helle Hintergründe je Kachel (Schlüssel „bg“ in Config, leer = Standard).
// Die Farbwerte stehen in widgets/dashboard_widgets.gohtml (.dw-bg-…, hell und gedämpft dunkel).
var widgetBgColors = []struct{ Key, Name string }{
	{"blue", "Hellblau"}, {"mint", "Mint"}, {"green", "Hellgrün"}, {"yellow", "Hellgelb"},
	{"peach", "Pfirsich"}, {"rose", "Rosé"}, {"lilac", "Flieder"}, {"gray", "Hellgrau"},
}

func widgetBgOK(key string) bool {
	for _, c := range widgetBgColors {
		if c.Key == key {
			return true
		}
	}
	return false
}

// Bg: gewählte Hintergrundfarbe der Kachel ("" = Standard); nur Werte aus widgetBgColors.
func (v DashboardWidgetView) Bg() string {
	if bg := v.Config["bg"]; widgetBgOK(bg) {
		return bg
	}
	return ""
}

// widgetDevices: Werte von „Anzeigen auf“ (Schlüssel „dev“ in Config; fehlt er, gilt: allen Geräten).
// mobile = nur Geräte mit Touch als Haupteingabe (Smartphone, Tablet), desktop = nur PC.
var widgetDevices = []struct{ Key, Name string }{
	{"", "Allen Geräten"}, {"mobile", "Nur Smartphone und Tablet"}, {"desktop", "Nur PC"},
}

func widgetDevOK(key string) bool { return key == "mobile" || key == "desktop" }

// Dev: gewählte Geräteart der Kachel ("" = allen Geräten); nur bekannte Werte.
func (v DashboardWidgetView) Dev() string {
	if d := v.Config["dev"]; widgetDevOK(d) {
		return d
	}
	return ""
}

func dwDeviceList() []struct{ Key, Name string } { return widgetDevices }

// dwBgColorList: Auswahl im Einstellungsbereich (Vorlagenfunktion dwBgColors – auch für die
// leere Vorlage neuer Kacheln, die keine DashboardWidgetView bekommt).
func dwBgColorList() []struct{ Key, Name string } { return widgetBgColors }

// WidgetCatalogGroup: Katalog nach Kategorien (nur erlaubte Widgets).
type WidgetCatalogGroup struct {
	Name      string
	Items     []WidgetDef
	Templates []widgetTemplateView // Gruppe „Vorlagen“ (widget_templates.go); sonst leer
	NoPreview bool                 // Leitstand: Vorlagen ohne Vorschau-Knopf
}

func (h *Handler) canFn(r *http.Request) func(string) bool {
	u := getUser(r)
	seen := map[string]bool{}
	return func(perm string) bool {
		if perm == permSystemLogs { // wie die Protokollseite: zusätzlich Administrator
			return h.canViewLogs(r)
		}
		if perm == permLoadView { // wie die Seite: überall und nie in der Kurzsitzung am Leitstand
			return h.canViewLoad(r)
		}
		// „!“ davor: es braucht das Recht selbst (Schnellaktionen zum Anlegen)
		list, raw := strings.CutPrefix(perm, "!")
		return widgetPermOK(list, func(p string) bool {
			if kind := viewPermKinds[p]; kind != "" && !raw {
				v, ok := seen[kind]
				if !ok {
					v = h.seesKind(r, kind)
					seen[kind] = v
				}
				return v
			}
			return h.rbac != nil && h.rbac.HasPermissionForUser(u.ID, string(u.Role), p)
		})
	}
}

func (h *Handler) dashboardWidgetViews(r *http.Request) ([]DashboardWidgetView, []WidgetCatalogGroup, string) {
	return h.widgetViewsFor(r, startBoard, h.canFn(r))
}

// widgetBody: Daten fuer das Fragment eines Widgets.
type widgetBody struct {
	Def  WidgetDef
	Inst WidgetInstance
	Data any
	Err  string
	Lang string
	Feed bool // neuer Rahmen: Zeilen öffnen den Baustein „Meldungen“ (klassischer Rahmen unverändert)
}

func (b widgetBody) Language() string { return b.Lang }

// DashboardWidgetWeb: GET /dashboard/w/{id} – Inhalt eines Widgets.
func (h *Handler) DashboardWidgetWeb(w http.ResponseWriter, r *http.Request) {
	h.widgetFragment(w, r, startBoard, h.canFn(r))
}

// DashboardWidgetsSaveWeb: POST /dashboard/widgets (JSON-Liste; leer = Standard)
func (h *Handler) DashboardWidgetsSaveWeb(w http.ResponseWriter, r *http.Request) {
	h.widgetsSave(w, r, startBoard)
}

// DashboardNoteSaveWeb: POST /dashboard/w/{id}/note – Text eines Notizzettels
// direkt aus dem Widget speichern (ohne "Dashboard anpassen").
func (h *Handler) DashboardNoteSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	uid := getUser(r).ID
	w.Header().Set("Content-Type", "application/json")
	fail := func(code int, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": msg})
	}
	if uid == "" {
		fail(http.StatusUnauthorized, "nicht angemeldet")
		return
	}
	var req struct {
		Note string `json:"note"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		fail(http.StatusBadRequest, "ungültige Daten")
		return
	}
	list := h.userWidgets(r.Context(), uid)
	found := false
	for i := range list {
		if list[i].ID == id && list[i].Type == "note" {
			if list[i].Config == nil {
				list[i].Config = map[string]string{}
			}
			list[i].Config["note"] = req.Note
			found = true
			break
		}
	}
	if !found {
		fail(http.StatusNotFound, "Notizzettel nicht gefunden – bitte Seite neu laden")
		return
	}
	list, err := sanitizeWidgets(list)
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	data, _ := json.Marshal(list)
	if _, err := h.db.Exec(r.Context(), `UPDATE users SET dashboard_widgets = $1::jsonb WHERE id = $2::uuid`, string(data), uid); err != nil {
		fail(http.StatusInternalServerError, "Speichern fehlgeschlagen")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// ── Inhalte ─────────────────────────────────────────────────

// statData: Kennzahl mit Zusatzzeile.
type statData struct {
	Value string
	Sub   string
	Color string // blue|red|amber|green|accent
	URL   string
	Alert bool // Zusatzwert > 0 hervorheben
	Warn  bool // ohne Alert: nur gelb (bald fällig)
	// Origins: „davon 3 aus SAP PM · 2 aus der App“ (Herkunft, record_origin.go; leer = keine), mit Logo des Fremdsystems
	Origins []originPart
}

func count(ctx context.Context, h *Handler, q string, args ...any) int {
	var n int
	_ = h.db.QueryRow(ctx, q, args...).Scan(&n)
	return n
}

func loadStatTickets(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	var open, crit int
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), "ticket", "r", 0)
	var planned int
	err := h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE NOT planned_offhours), COUNT(*) FILTER (WHERE priority = 'critical' AND NOT planned_offhours),
			COUNT(*) FILTER (WHERE planned_offhours) FROM tickets r
		WHERE status IN ('open','in_progress','pending') AND archived_at IS NULL`+cond, args...).Scan(&open, &crit, &planned)
	d := statData{Value: fmt.Sprint(open), Sub: withPlanned(ctxLang(ctx), tr(ctxLang(ctx), "%d kritisch", crit), planned), Color: "blue", URL: "/tickets?tab=items&chip=open", Alert: crit > 0}
	if err == nil {
		if cs, oerr := h.originCounts(ctx, "ticket", cond+notPlanned("ticket", "r."), args); oerr == nil {
			d.Origins = h.originPartLogos(ctx, originCountParts(cs, h.syncVisibleForUID(ctx, uid)))
		}
	}
	return d, err
}

func loadStatFaults(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	var active, fresh int
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), "fault", "r", 0)
	var planned int
	err := h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE NOT planned_offhours), COUNT(*) FILTER (WHERE status = 'detected' AND NOT planned_offhours),
			COUNT(*) FILTER (WHERE planned_offhours) FROM faults r
		WHERE status IN ('detected','analyzing','in_progress','pending') AND archived_at IS NULL`+cond, args...).Scan(&active, &fresh, &planned)
	d := statData{Value: fmt.Sprint(active), Sub: withPlanned(ctxLang(ctx), tr(ctxLang(ctx), "%d neu gemeldet", fresh), planned), Color: "red", URL: "/faults?tab=items&chip=open", Alert: fresh > 0}
	if err == nil {
		if cs, oerr := h.originCounts(ctx, "fault", cond+notPlanned("fault", "r."), args); oerr == nil {
			d.Origins = h.originPartLogos(ctx, originCountParts(cs, h.syncVisibleForUID(ctx, uid)))
		}
	}
	return d, err
}

func loadStatMaintenance(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var due, overdue int
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), "maintenance_task", "r", 0)
	// due_date ist ein Zeitpunkt – fällig ist alles bis einschließlich heute (Chip „Fällig“)
	today := listToday() // beide Grenzen vom selben Tag (Mitternacht)
	err := h.db.QueryRow(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE due_date < `+sqlDayAt(today, 0)+`) FROM maintenance_tasks r
		WHERE (status::text IN ('open','in_progress') OR `+sqlMaintLate("r")+`) AND due_date < `+sqlDayAt(today, 1)+` AND archived_at IS NULL`+cond, args...).Scan(&due, &overdue)
	return statData{Value: fmt.Sprint(due), Sub: tr(ctxLang(ctx), "%d überfällig", overdue), Color: "amber", URL: "/maintenance?tab=items&chip=due", Alert: overdue > 0}, err
}

// stockWidgetScope: Abteilungsbedingung der Lager-Widgets für Platzhalter $p (Alias sp) –
// dieselbe Sicht wie die Ersatzteilliste (Kennzahlen zeigen nie mehr als die Liste).
// Braucht stockPartDeptCTE in der Abfrage; Fehler heißen „nichts sichtbar“.
func stockWidgetScope(h *Handler, ctx context.Context, uid string, p int) (string, any) {
	sc, err := h.stockScopeForUserID(ctx, uid)
	if err != nil {
		componentLog("lager").Warn().Err(err).Msg("abteilungen für das lager-widget")
		sc = stockScope{}
	}
	return stockPartVisibleSQL("sp", p), sc.Arg()
}

func loadStatStock(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var low, crit int
	cond, deps := stockWidgetScope(h, ctx, uid, 1)
	err := h.db.QueryRow(ctx, `WITH `+stockPartDeptCTE+` SELECT COUNT(*) FILTER (WHERE stock_qty <= min_qty), COUNT(*) FILTER (WHERE critical_qty > 0 AND stock_qty <= critical_qty)
		FROM spare_parts sp WHERE active AND hidden_at IS NULL AND min_qty > 0 AND `+cond, deps).Scan(&low, &crit)
	return statData{Value: fmt.Sprint(low), Sub: tr(ctxLang(ctx), "%d kritisch", crit), Color: "green", URL: "/inventory", Alert: crit > 0}, err
}

// myTasksWhere: wie der Chip „Meine“ der Aufgaben – zuständig, verantwortlich oder über die Gruppe.
const myTasksWhere = `(EXISTS (SELECT 1 FROM task_assignees a WHERE a.task_id = t.id AND a.user_id = $1::uuid)
	     OR t.responsible_to = $1::uuid OR t.assigned_group_id IN ` + myGroupIDs + `)
	AND t.status IN ('open','in_progress','pending') AND t.archived_at IS NULL`

func loadStatMyTasks(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var open, overdue, later int
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), "task", "t", 1)
	// Nur Aufgaben bis Ende dieser Woche (ohne Termin immer); spätere zählt „später“,
	// zu sehen unter Aufgaben › Später fällig.
	weekEnd := `(date_trunc('week', CURRENT_DATE) + interval '6 days')::date`
	day := sqlPlanDay("t", "t.due_date") // Wartende zählen ab ihrer Wiedervorlage und sind nie überfällig
	err := h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE `+day+` IS NULL OR `+day+` <= `+weekEnd+`),
		COUNT(*) FILTER (WHERE t.due_date < CURRENT_DATE AND `+sqlNotWaiting("t")+`), COUNT(*) FILTER (WHERE `+day+` > `+weekEnd+`) FROM tasks t WHERE `+myTasksWhere+cond,
		append([]any{uid}, args...)...).Scan(&open, &overdue, &later)
	sub := tr(ctxLang(ctx), "%d überfällig", overdue)
	if later > 0 {
		sub += " · " + tr(ctxLang(ctx), "%d später", later)
	}
	return statData{Value: fmt.Sprint(open), Sub: sub, Color: "accent", URL: "/tasks?tab=items&chip=mine", Alert: overdue > 0}, err
}

func fmtHours(min int) string {
	return fmt.Sprintf("%d:%02d h", min/60, min%60)
}

func loadStatMyHours(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	var week, today int
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(SUM(m), 0)::int, COALESCE(SUM(m) FILTER (WHERE d = CURRENT_DATE), 0)::int FROM (
			SELECT started_at::date AS d,
			       COALESCE(duration_min, EXTRACT(EPOCH FROM (COALESCE(ended_at, NOW()) - started_at))::int / 60) AS m
			FROM time_entries WHERE user_id = $1::uuid AND NOT pending AND started_at >= date_trunc('week', NOW())
		) x`, uid).Scan(&week, &today)
	return statData{Value: fmtHours(week), Sub: tr(ctxLang(ctx), "heute %s", fmtHours(today)), Color: "blue", URL: "/time"}, err
}

// withPlanned: Zusatz „· n geplant“ für Kennzahlen, die Geplantes nicht mitzählen (record_planned.go).
func withPlanned(lang, sub string, planned int) string {
	if planned > 0 {
		sub += " · " + tr(lang, "%d geplant", planned)
	}
	return sub
}

// trendData: Saeulen je Tag (Tickets/Stoerungen).
type trendDay struct {
	Label           string
	Tickets, Faults int
	HT, HF          int // Hoehe in Prozent
}
type trendData struct {
	Days                    []trendDay
	SumTickets, SumFaults   int
	SumPlanned              int // geplant in produktionsfreier Zeit: nicht in den Säulen
	ShowTickets, ShowFaults bool
}

func loadChartTrend(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	d := trendData{ShowTickets: can("tickets.view"), ShowFaults: can("faults.view")}
	sc := h.scopeForUserID(ctx, uid)
	tCond, args := sightSQL(sc, "ticket", "tk", 0)
	fCond, fArgs := sightSQL(sc, "fault", "fl", len(args)) // eigene Platzhalter nach denen der Tickets
	args = append(args, fArgs...)
	rows, err := h.db.Query(ctx, `
		SELECT g::date,
		       (SELECT COUNT(*) FROM tickets tk WHERE NOT tk.planned_offhours AND tk.created_at::date = g::date`+tCond+`)::int,
		       (SELECT COUNT(*) FROM faults fl WHERE NOT fl.planned_offhours AND COALESCE(fl.detected_at, fl.created_at)::date = g::date`+fCond+`)::int,
		       (SELECT COUNT(*) FROM tickets tk WHERE tk.planned_offhours AND tk.created_at::date = g::date`+tCond+`)::int,
		       (SELECT COUNT(*) FROM faults fl WHERE fl.planned_offhours AND COALESCE(fl.detected_at, fl.created_at)::date = g::date`+fCond+`)::int
		FROM generate_series(CURRENT_DATE - 13, CURRENT_DATE, interval '1 day') g ORDER BY 1`, args...)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	max := 1
	lang := ctxLang(ctx)
	for rows.Next() {
		var day time.Time
		var t, f, pt, pf int
		if err := rows.Scan(&day, &t, &f, &pt, &pf); err != nil {
			return d, err
		}
		if !d.ShowTickets {
			t, pt = 0, 0
		}
		if !d.ShowFaults {
			f, pf = 0, 0
		}
		d.SumPlanned += pt + pf
		d.SumTickets += t
		d.SumFaults += f
		if t > max {
			max = t
		}
		if f > max {
			max = f
		}
		d.Days = append(d.Days, trendDay{Label: shortWeekday(lang, day.Weekday()) + " " + day.Format("02."), Tickets: t, Faults: f})
	}
	for i := range d.Days {
		d.Days[i].HT = d.Days[i].Tickets * 100 / max
		d.Days[i].HF = d.Days[i].Faults * 100 / max
	}
	return d, rows.Err()
}

// listItem: Zeile in Listen-Widgets.
type listItem struct {
	Icon, Kind, Title, Sub, URL, Badge, BadgeClass string
	Origin                                         string      // Herkunft als Schild (record_origin.go; "" = keins)
	OriginLogo                                     *OriginLogo // Logo des Abgleich-Profils vor dem Schild (sync_logo.go; nil = keins)
	Nr                                             string      // Vorgangsnummer vor dem Titel („ST-0012“; "" = keine)
	refType, id                                    string      // für die Herkunft (ticket/fault)
	Status                                         string      // Rohstatus (Board-Spalten)
	Who, Last, StatusText, Infra, Due, DueClass    string      // Zuständig, letzte Maßnahme, Status, Anlage, Termin (widget_vorgaenge.go)
	Sev                                            string      // Zeilenklassen nach Schweregrad (sevRowClass, Farben aus highrow_style.go)
	RowDone, RowAssign                             int         // Knöpfe „Fertigstellen“ / „Zuweisen“ wie im Leitstand (rowBtnNone/On/Off, work_row_acts.go)
	FeedKind, FeedID                               string      // Baustein „Meldungen“ (/work/<art>/<id>/feed); leer = keiner
	Planned                                        bool        // geplant in produktionsfreier Zeit
}

// listOrigins setzt die Herkunft der Tickets und Störungen einer Liste (eine Abfrage je Art).
func listOrigins(ctx context.Context, h *Handler, items []listItem, visible func(string) bool) {
	ids := map[string][]string{}
	for _, it := range items {
		if it.refType != "" {
			ids[it.refType] = append(ids[it.refType], it.id)
		}
	}
	for ref, list := range ids {
		texts, logos := h.originInfo(ctx, ref, list, visible)
		for i := range items {
			if items[i].refType == ref {
				items[i].Origin = texts[items[i].id]
				items[i].OriginLogo = logos[items[i].id]
			}
		}
	}
}

func loadListMine(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	rows, err := h.myOpenWork(ctx, uid, []string{"ticket", "fault", "task", "maintenance", setupRef}, 8)
	if err != nil {
		return nil, err
	}
	meta := map[string][3]string{
		"ticket": {recordIcon("ticket"), "Ticket", "/tickets/"}, "fault": {recordIcon("fault"), "Störung", "/faults/"},
		"task": {recordIcon("task"), "Aufgabe", "/tasks/"}, "maintenance": {recordIcon("maintenance"), "Wartung", "/maintenance/tasks/"},
		setupRef: {recordIcon(setupRef), "Rüstzeit", "/setup/"},
	}
	perm := map[string]string{"ticket": "tickets.view", "fault": "faults.view", "task": "", "maintenance": "maintenance.view", setupRef: permSetupView}
	var out []listItem
	today := localDayStart(time.Now())
	var waiting []string
	for _, w := range rows {
		if w.Status == waitStatus {
			waiting = append(waiting, w.ID)
		}
	}
	marks := h.waitMarks(ctx, waiting)
	for id := range h.maintLate(ctx, waiting) { // unterbrochene Wartung: ihr Termin zählt
		delete(marks, id)
	}
	for _, w := range rows {
		k, id, title, status, due := w.Type, w.ID, w.Title, w.Status, w.Due
		if !can(perm[k]) {
			continue
		}
		m := meta[k]
		lang := ctxLang(ctx)
		stat := statusLabel(status)
		if k == setupRef {
			stat = setupStatusText(status)
		}
		it := listItem{Icon: m[0], Kind: tr(lang, m[1]), Title: title, URL: m[2] + id, Sub: joinSub(vorgNrOf(k, w.Number), tr(lang, m[1]), tr(lang, stat))}
		if k == "ticket" || k == "fault" {
			it.refType, it.id = k, id
		}
		it.Sev = sevRowClass(w.Priority, false) // Zeilenfarbe wie im Leitstand
		if k != setupRef {                      // Rüstzeiten haben keinen Baustein
			it.FeedKind, it.FeedID = k, id
		}
		if until, ok := marks[id]; ok {
			var isDue bool
			it.Badge, isDue = waitBadge(lang, until, time.Now())
			it.BadgeClass = "b-gray"
			if isDue {
				it.BadgeClass = "b-amber"
			}
		} else if due != nil {
			it.Badge = due.Format("02.01.")
			it.BadgeClass = "b-gray"
			if due.Before(today) {
				it.Badge, it.BadgeClass = tr(ctxLang(ctx), "überfällig"), "b-red"
			} else if due.Equal(today) || due.Format("2006-01-02") == today.Format("2006-01-02") {
				it.Badge, it.BadgeClass = tr(ctxLang(ctx), "heute"), "b-amber"
			}
		}
		out = append(out, it)
	}
	listOrigins(ctx, h, out, h.syncVisibleForUID(ctx, uid))
	return out, nil
}

func loadListMaintenance(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	cond, args := sightSQL(h.scopeForUserID(ctx, uid), "maintenance_task", "m", 0)
	rows, err := h.db.Query(ctx, `
		SELECT m.id::text, `+vorgnr.SQL(vorgnr.Wartung, "m")+`, m.title, COALESCE(i.name, ''), m.due_date::date, CASE WHEN `+sqlMaintLate("m")+` THEN 'open' ELSE m.status::text END, m.wait_until, COALESCE(m.priority::text, '')
		FROM maintenance_tasks m LEFT JOIN infrastructure i ON i.id = m.infrastructure_id
		WHERE m.status::text IN ('open','in_progress','pending') AND m.archived_at IS NULL AND `+sqlPlanDayOf("maintenance", "m", "m.due_date::date")+` <= CURRENT_DATE + 7`+cond+`
		ORDER BY `+urgency.OrderBy("m.priority", sqlPlanDayOf("maintenance", "m", "m.due_date::date"), "m.created_at", "m.id")+` LIMIT 6`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []listItem
	today := time.Now().Format("2006-01-02")
	for rows.Next() {
		var id, nr, title, infra, status, prio string
		var due time.Time
		var until *time.Time
		if err := rows.Scan(&id, &nr, &title, &infra, &due, &status, &until, &prio); err != nil {
			return nil, err
		}
		it := listItem{Icon: recordIcon("maintenance_task"), Nr: nr, Title: title, Sub: infra, URL: "/maintenance/tasks/" + id, Badge: due.Format("02.01."), BadgeClass: "b-gray", FeedKind: "maintenance", FeedID: id, Sev: sevRowClass(prio, false)}
		if d := due.Format("2006-01-02"); status == waitStatus {
			var isDue bool
			if it.Badge, isDue = waitBadge(ctxLang(ctx), until, time.Now()); isDue {
				it.BadgeClass = "b-amber"
			}
		} else if d < today {
			it.Badge, it.BadgeClass = tr(ctxLang(ctx), "überfällig"), "b-red"
		} else if d == today {
			it.Badge, it.BadgeClass = tr(ctxLang(ctx), "heute"), "b-amber"
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func loadListStock(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	// Lagerort: der Platz mit dem größten Bestand (spare_part_stock, seit Migration 027;
	// die alte Spalte spare_parts.storage_location heißt dort storage_location_legacy).
	// Abteilung (0.82.100): nur sichtbare Teile, als Lagerort nur ein sichtbarer Ort
	cond, deps := stockWidgetScope(h, ctx, uid, 1)
	rows, err := h.db.Query(ctx, `WITH `+stockPartDeptCTE+`
		SELECT sp.id::text, sp.name, COALESCE(sp.part_number, ''), sp.stock_qty::float8, sp.min_qty::float8, sp.critical_qty::float8, COALESCE(sp.unit, ''),
		       COALESCE((SELECT st.storage_node_id::text FROM spare_part_stock st WHERE st.part_id = sp.id AND st.qty > 0
		                   AND `+stockNodeColVisibleSQL("st.storage_node_id", 1)+` ORDER BY st.qty DESC LIMIT 1), '')
		FROM spare_parts sp WHERE sp.active AND sp.hidden_at IS NULL AND sp.min_qty > 0 AND sp.stock_qty <= sp.min_qty AND `+cond+`
		ORDER BY (sp.critical_qty > 0 AND sp.stock_qty <= sp.critical_qty) DESC, sp.stock_qty - sp.min_qty LIMIT 8`, deps)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type stockRow struct {
		id, name, pn, unit, node string
		stock, min, crit         float64
	}
	var list []stockRow
	for rows.Next() {
		var s stockRow
		if err := rows.Scan(&s.id, &s.name, &s.pn, &s.stock, &s.min, &s.crit, &s.unit, &s.node); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	var paths map[string]string
	for _, s := range list {
		if s.node != "" {
			sc, _ := h.stockScopeForUserID(ctx, uid)
			_, paths, _ = h.stockVisiblePaths(ctx, sc) // Pfad wie in der Teile-Liste („Lager › Regal › Fach“), nur sichtbare Namen
			break
		}
	}
	var out []listItem
	for _, s := range list {
		id, name, pn, unit := s.id, s.name, s.pn, s.unit
		stock, min, crit := s.stock, s.min, s.crit
		sub := strings.Trim(pn+" · "+paths[s.node], " ·")
		it := listItem{Icon: "ti-package", Title: name, Sub: sub, URL: "/inventory/" + id,
			Badge: fmt.Sprintf("%s / %s %s", formatQty(stock), formatQty(min), unit), BadgeClass: "b-amber"}
		if crit > 0 && stock <= crit {
			it.BadgeClass = "b-red"
		}
		out = append(out, it)
	}
	return out, nil
}

// shiftDayView: Schicht an einem Tag.
type shiftDayView struct {
	Day, Date, Name, Short, Time, Color string
	Today                               bool
}

func loadMyShifts(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	rows, err := h.db.Query(ctx, `
		SELECT g::date, COALESCE(d.name, ''), COALESCE(d.short_name, ''), COALESCE(to_char(d.start_time, 'HH24:MI') || '–' || to_char(d.end_time, 'HH24:MI'), ''), COALESCE(d.color, '')
		FROM generate_series(CURRENT_DATE, CURRENT_DATE + 6, interval '1 day') g
		LEFT JOIN LATERAL (
			SELECT sd.* FROM shift_assignments sa JOIN shift_definitions sd ON sd.id = sa.shift_id
			WHERE sa.user_id = $1::uuid AND sa.date = g::date LIMIT 1
		) d ON true ORDER BY 1`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lang := ctxLang(ctx)
	var out []shiftDayView
	today := time.Now().Format("2006-01-02")
	for rows.Next() {
		var day time.Time
		var v shiftDayView
		if err := rows.Scan(&day, &v.Name, &v.Short, &v.Time, &v.Color); err != nil {
			return nil, err
		}
		if !hexColorRe.MatchString(v.Color) {
			v.Color = ""
		}
		v.Day, v.Date, v.Today = shortWeekday(lang, day.Weekday()), day.Format("02.01."), day.Format("2006-01-02") == today
		out = append(out, v)
	}
	return out, rows.Err()
}

func loadScan(_ *Handler, _ context.Context, _ string, _ WidgetInstance, _ func(string) bool) (any, error) {
	return nil, nil
}

func loadDisplayDocs(h *Handler, ctx context.Context, _ string, inst WidgetInstance, _ func(string) bool) (any, error) {
	return h.docViewFor(ctx, inst.Config, 320), nil
}

func loadNote(_ *Handler, _ context.Context, _ string, inst WidgetInstance, _ func(string) bool) (any, error) {
	return inst.Config["note"], nil
}

func loadQuickLinks(_ *Handler, _ context.Context, _ string, inst WidgetInstance, _ func(string) bool) (any, error) {
	return parseLinks(inst.Config["links"]), nil
}

// quickAction: Knopf im Widget "Schnellaktionen".
// Create: Art fuer den Erstellungs-Assistenten (oeffnet ihn statt URL)
type quickAction struct{ Name, Icon, URL, Color, Create string }

func loadQuickActions(_ *Handler, ctx context.Context, _ string, _ WidgetInstance, can func(string) bool) (any, error) {
	all := []struct {
		quickAction
		perm string
	}{
		{quickAction{"Neu anlegen", "ti-square-rounded-plus", "/assignments/new", "accent", "any"}, ""},
		{quickAction{"Störung melden", recordIcon("fault"), "/faults?create=fault", "red", "fault"}, "!faults.view|faults.edit"},
		{quickAction{"Ticket anlegen", recordIcon("ticket"), "/tickets?create=ticket", "blue", "ticket"}, "!tickets.view|tickets.edit"},
		{quickAction{"Idee einreichen", recordIcon("kvp"), "/kvp?tab=ideas&create=1", "green", ""}, ""},
		{quickAction{"Rüstzeit erfassen", recordIcon("setup"), "/setup/new", "amber", ""}, permSetupEdit},
		{quickAction{"Zeit erfassen", "ti-clock-play", "/time", "green", ""}, ""},
		{quickAction{"Ersatzteil suchen", "ti-package", "/inventory", "amber", ""}, "inventory.view"},
		{quickAction{"Wartung", recordIcon("maintenance_task"), "/maintenance", "amber", ""}, "maintenance.view"},
		{quickAction{"Chat", "ti-messages", "/chat", "blue", ""}, "chat.use"},
		{quickAction{"Handbuch", "ti-book", "/help", "muted", ""}, ""},
	}
	var out []quickAction
	lang := ctxLang(ctx)
	for _, a := range all {
		a.Name = tr(lang, a.Name)
		if can(a.perm) {
			out = append(out, a.quickAction)
		}
	}
	return out, nil
}

// severityWord: Schweregrad als deutsches Wort (wird dann uebersetzt).
func severityWord(s string) string {
	switch s {
	case "low":
		return "Niedrig"
	case "medium":
		return "Mittel"
	case "high":
		return "Hoch"
	case "critical":
		return "Kritisch"
	}
	return s
}

// Icon: Symbol des Widgets – das der Vorgangsart (recordIcon), sonst das feste.
func (d WidgetDef) Icon() string {
	if d.Kind != "" {
		return recordIcon(d.Kind)
	}
	return d.icon
}

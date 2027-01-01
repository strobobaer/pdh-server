package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Linke Navigation: feste Vorgabe-Gruppen, die jede Person umbauen kann
// (Gruppen umbenennen, anlegen, loeschen, Eintraege verschieben). Die eigene
// Anordnung liegt in users.nav_layout (migrations/089). Neue Eintraege, die in
// einer gespeicherten Anordnung noch fehlen, erscheinen in ihrer Vorgabe-Gruppe.

type navItem struct {
	Key, Href, Icon, Label, Page string
	External                     bool
}

type navGroup struct {
	Key, Label string // Label "" = ohne Ueberschrift (oberster Block)
	Items      []navItem
}

// navTopKey: Block ohne Ueberschrift ganz oben.
const navTopKey = "top"

type navDef struct {
	navItem
	group string
	show  func(b *BaseData) bool
}

func always(*BaseData) bool { return true }

// newFrameOnly: Seiten, die es nur im neuen Rahmen gibt (nicht in der klassischen Seitenleiste).
func newFrameOnly(show func(*BaseData) bool) func(*BaseData) bool {
	return func(b *BaseData) bool { return b.NewFrame && show(b) }
}

// needsEquipment: Betriebsmittel-Seiten brauchen equipment.view und das Ansehen der Anlagen (canViewEquipment).
func needsEquipment(b *BaseData) bool { return b.CanViewInfra && needs(permEquipmentView)(b) }

// needs: Eintrag nur zeigen, wenn die Person in dem Bereich wenigstens eines dieser
// Rechte hat (das Bereichsadministrator-Recht zählt von selbst mit). Ohne
// Rechteprüfung, z. B. im Test, immer.
func needs(perms ...string) func(*BaseData) bool {
	return func(b *BaseData) bool {
		if b.navCan == nil {
			return true
		}
		for _, p := range perms {
			if b.navCan(p) {
				return true
			}
		}
		return false
	}
}

// needsKind: wie needs; dazu der Eintrag, wenn die Person einzelne Vorgänge der Art sieht (view_menu.go).
func needsKind(kind string, perms ...string) func(*BaseData) bool {
	return func(b *BaseData) bool {
		return needs(perms...)(b) || (b.navSees != nil && b.navSees(kind))
	}
}

// tailnetNavShow: Seite Tailnet sehen, wer Netzwerk sieht oder die Tailnet-Namen ändern darf (wie mayViewTailnet).
func tailnetNavShow(b *BaseData) bool { return needs(permNetwork)(b) || b.CanManageUsers }

// navDefs: alle Eintraege in Vorgabe-Reihenfolge.
var navDefs = []navDef{
	{navItem{"dashboard", "/", "ti-dashboard", "Dashboard", "dashboard", false}, navTopKey, always},
	{navItem{"leitstand", "/leitstand", "ti-layout-dashboard", "Leitstand", "leitstand", false}, navTopKey, always},
	{navItem{"assign", "/assignments/new", "ti-square-rounded-plus", "Neu anlegen", "assignments-new", false}, navTopKey, always},
	{navItem{"assignments", "/assignments", "ti-inbox", "Zuweisung", "assignments", false}, navTopKey, func(b *BaseData) bool { return b.IsBroker || b.CanManageRoles }},

	{navItem{"chat", "/chat", "ti-messages", "Chat", "chat", false}, "work", func(b *BaseData) bool { return b.CanChat }},
	{navItem{"tickets", "/tickets", "ti-ticket", "Tickets", "tickets", false}, "work", needsKind("ticket", "tickets.view", "tickets.edit", "tickets.resolve")},
	{navItem{"faults", "/faults", "ti-alert-triangle", "Störungen", "faults", false}, "work", needsKind("fault", "faults.view", "faults.edit", "faults.resolve")},
	{navItem{"maintenance", "/maintenance", "ti-tool", "Wartung", "maintenance", false}, "work", needsKind("maintenance_task", "maintenance.view", "maintenance.edit", "maintenance.complete")},
	{navItem{"tasks", "/tasks", "ti-list-check", "Aufgaben", "tasks", false}, "work", needsKind("task", "tasks.view", "tasks.edit")},
	{navItem{"projects", "/projects", "ti-briefcase", "Projekte", "projects", false}, "work", needs(permProjectsView)},
	{navItem{"kvp", "/kvp", "ti-bulb", "KVP", "kvp", false}, "work", always},
	{navItem{"mailin", "/mailin", "ti-mail-opened", "E-Mail-Eingang", "mailin", false}, "work", needs(permMailinReview, permMailinAdmin)},
	{navItem{"setup", "/setup", "ti-arrows-exchange-2", "Rüstzeiten", "setup", false}, "work", needsKind(setupRef, permSetupView, permSetupEdit)},
	{navItem{"downtime", "/downtime", "ti-player-pause", "Stillstände", "downtime", false}, "work", needsKind("downtime", permDowntimeView, permDowntimeEdit)},
	{navItem{"time", "/time", "ti-clock", "Zeitbuchungen", "time", false}, "work", always},
	{navItem{"protocols", "/protocols", "ti-file-certificate", "Protokolle", "protocols", false}, "work", needs(permFormsView, permFormsCreate)},
	{navItem{"documents", "/documents", "ti-forms", "Formulare", "documents", false}, "admin", needs(permFormsView, permFormsCreate)},
	{navItem{"design", "/design", "ti-palette", "Design-Arbeitsplatz", "design", false}, "admin", needs(permDesignView)},
	{navItem{"formfill", "/forms", "ti-forms", "Ausfüllformulare", "formfill", false}, "admin", func(b *BaseData) bool { return needs(permFormsView, permFormsCreate)(b) && (b.navCan == nil || b.fillOn) }},
	{navItem{"shifts", "/planner", "ti-calendar-time", "Planer", "planner", false}, "work", func(b *BaseData) bool { return b.CanPlanner }},
	{navItem{"calendar", "/calendar", "ti-calendar-event", "Kalender", "calendar", false}, "work", needs("calendar.view")},
	{navItem{"duedates", duedateURL, "ti-calendar-repeat", "Verschobene Fälligkeiten", "duedates", false}, "work", newFrameOnly(needs(permDueView))},

	{navItem{"inventory", "/inventory", "ti-package", "Ersatzteile", "inventory", false}, "material", needs("inventory.view", "inventory.edit", "inventory.book", "inventory.correct", "inventory.create")},
	{navItem{"storage", "/storage", "ti-building-warehouse", "Lager", "storage", false}, "material", needs("inventory.view", "inventory.edit", "inventory.book", "inventory.correct", "inventory.create")},
	{navItem{"inventory-boms", "/inventory/boms", "ti-list-details", "Stücklisten", "inventory-boms", false}, "material", func(b *BaseData) bool { return !b.IsSystemUser && needs("inventory.view", "inventory.bom")(b) }},
	{navItem{"inventory-book", "/inventory/book", "ti-arrows-exchange-2", "Material buchen", "inventory-book", false}, "material", needs("inventory.book", "inventory.correct")},
	{navItem{"inventory-transfer", "/inventory/transfer", "ti-replace", "Umbuchen", "inventory-transfer", false}, "material", needs("inventory.book")},
	{navItem{"inventory-stocktake", "/inventory/stocktake", "ti-list-check", "Inventur", "inventory-stocktake", false}, "material", func(b *BaseData) bool { return !b.IsSystemUser && needs("inventory.book", "inventory.audit")(b) }}, // nicht am Terminal
	{navItem{"bm", "/bm", "ti-hand-grab", "Betriebsmittelausgabe", "bm", false}, "material", needs("bm.issue", "bm.order", "bm.approve", "bm.admin")},
	{navItem{"inventory-movements", "/inventory/movements", "ti-arrows-exchange", "Lagerbewegungen", "inventory-movements", false}, "material", needs("inventory.view")},
	{navItem{"inventory-stock-at", "/inventory/stock-at", "ti-calendar-stats", "Inventar zum Stichtag", "inventory-stock-at", false}, "material", func(b *BaseData) bool { return !b.IsSystemUser && needs("inventory.audit")(b) }},
	{navItem{"inventory-ledger-audit", "/inventory/ledger-audit", "ti-shield-check", "Lagerbuch prüfen", "inventory-ledger-audit", false}, "material", func(b *BaseData) bool { return !b.IsSystemUser && b.AuditAll }},
	{navItem{"gauges", "/gauges", "ti-ruler-measure", "Messmittel", "gauges", false}, "material", needs(permGaugesView)},
	{navItem{"lab", "/lab", "ti-flask", "Prüfaufträge", "lab", false}, "material", needs(permLabView)},
	{navItem{"lab-apply", "/lab/apply", "ti-send", "Prüfung beantragen", "lab-apply", false}, "material", newFrameOnly(needs(permLabRequest))},
	{navItem{"lab-plans", "/lab/plans", "ti-clipboard-list", "Prüfpläne", "lab-plans", false}, "material", needs(permLabView)},
	{navItem{"plantwatch", "/plant-watch", "ti-eye", "Anlagen-Schnellübersicht", "plant-watch", false}, "material", func(b *BaseData) bool { return b.CanViewInfra }},
	{navItem{"infrastructure", "/infrastructure", "ti-hierarchy-2", "Infrastruktur", "infrastructure", false}, "material", func(b *BaseData) bool { return b.CanViewInfra }},
	{navItem{"chamberstats", chamberStatsURL, "ti-chart-bar", "Trockenkammern", "chamber-stats", false}, "material", newFrameOnly(needs(permChamberStats))},
	{navItem{"equipment", equipmentURL, "ti-forklift", "Geräte & Fahrzeuge", "equipment", false}, "material", newFrameOnly(needsEquipment)},
	{navItem{"equipment-capture", equipmentCaptureURL, "ti-gas-station", "Erfassen", "equipment-capture", false}, "material", newFrameOnly(func(b *BaseData) bool {
		return !b.IsSystemUser && needsEquipment(b) && needs(permReadings, "infrastructure.edit")(b)
	})}, // am Terminal: Kachel „Erfassen“
	{navItem{"equipment-readings", equipmentReadingsURL, "ti-list-numbers", "Erfasste Werte", "equipment-readings", false}, "material", newFrameOnly(func(b *BaseData) bool { return !b.IsSystemUser && needsEquipment(b) })},
	{navItem{"tooling", toolingURL, "ti-blade", "Werkzeuge", "tooling", false}, "material", newFrameOnly(needs(permToolingView))},
	{navItem{"tooling-change", toolingChangeURL, "ti-replace", "Werkzeugwechsel", "tooling-change", false}, "material", newFrameOnly(needs(permToolingChange))},
	{navItem{"tooling-places", toolingPlacesURL, "ti-map-pin", "Einsatzstellen", "tooling-places", false}, "material", newFrameOnly(needs(permToolingView))},
	{navItem{"tooling-parts", toolingPartsURL, "ti-components", "Kleinteile", "tooling-parts", false}, "material", newFrameOnly(needs(permToolingView))},
	{navItem{"tooling-sharpen", toolingSharpenURL, "ti-diamond", "Schärfen", "tooling-sharpen", false}, "material", newFrameOnly(needs(permToolingView))},
	{navItem{"tooling-stats", toolingStatsURL, "ti-chart-bar", "Werkzeugauswertung", "tooling-stats", false}, "material", newFrameOnly(needs(permToolingView))},
	{navItem{"tooling-settings", toolingSettingsURL, "ti-adjustments", "Arten und Gründe", "tooling-settings", false}, "material", newFrameOnly(needs(permToolingEdit))},
	{navItem{"equipment-deadlines", equipmentDeadlinesURL, "ti-clipboard-check", "Prüffristen", "equipment-deadlines", false}, "material", newFrameOnly(needsEquipment)},
	{navItem{"it", "/it", "ti-server-2", "IT-Assets", "it", false}, "material", needs("it.view", "it.edit")},
	{navItem{"vpn", "/vpn", "ti-shield-lock", "VPN Maschinennetz", "vpn", false}, "material", func(b *BaseData) bool { return b.CanVPN }},
	{navItem{"directory", "/directory", "ti-building-factory-2", "Hersteller & Lieferanten", "directory", false}, "material", needs("directory.view", "directory.edit", "directory.credentials")},
	{navItem{"procurement", "/procurement", "ti-shopping-cart", "Beschaffung & Einkauf", "procurement", false}, "material", func(b *BaseData) bool { return b.CanProcurement }},
	{navItem{"purchases", "/purchases", "ti-truck-delivery", "Bestellvorgänge", "purchases", false}, "material", func(b *BaseData) bool { return b.CanProcurement }},
	{navItem{"m365", "/m365", "ti-brand-office", "Vorlagen & Signaturen", "m365", false}, "people", always},

	{navItem{"users", "/users", "ti-users", "Benutzer", "users", false}, "people", func(b *BaseData) bool { return b.CanManageUsers }},
	{navItem{"trainings", "/trainings", "ti-school", "Schulungen", "trainings", false}, "people", always},
	{navItem{"attendance", "/attendance", "ti-clock-check", "Anwesenheit & Arbeitszeit", "attendance", false}, "people", needs(permAttendanceView, permAttendanceEdit, permAttendanceOwn)},
	{navItem{"orgunits", "/admin/org-units", "ti-users-group", "Abteilungen & Gruppen", "org_units", false}, "people", func(b *BaseData) bool { return b.CanManageUsers }},
	{navItem{"orgchart", "/admin/orgchart", "ti-sitemap", "Organigramm", "orgchart", false}, "people", func(b *BaseData) bool { return b.CanManageRoles }},
	{navItem{"cards", "/cards", "ti-id-badge-2", "Karten", "cards", false}, "people", needs(permCardsView)}, // angelernte RFID-Karten (user_cards.go)

	{navItem{"roles", "/admin/roles", "ti-shield-lock", "Rollen & Rechte", "roles", false}, "admin", func(b *BaseData) bool { return b.CanManageRoles }},
	{navItem{"core", "/core/settings", "ti-settings", "Core-Einstellungen", "core-settings", false}, "admin", func(b *BaseData) bool { return b.CanCoreSettings }},
	{navItem{"leitstaende", "/leitstaende", "ti-device-tv", "Leitstände", "leitstaende", false}, "admin", func(b *BaseData) bool { return b.CanManageLeitstand }},
	{navItem{"costcenters", "/core/costcenters", "ti-building-bank", "Kostenstellen", "costcenters", false}, "admin", func(b *BaseData) bool { return b.CanCostCenters }},
	{navItem{"masterdata", "/admin/stammdaten", "ti-arrow-merge", "Stammdaten zusammenführen", "masterdata", false}, "admin", needs(permDirectoryAdmin, permCostCenters, "system.manage_roles")},
	{navItem{"icons", "/admin/icons", "ti-icons", "Symbole", "icons", false}, "admin", func(b *BaseData) bool { return b.CanManageRoles }},
	{navItem{"ui-catalog", "/admin/gestaltung", "ti-palette", "Gestaltung", "ui-catalog", false}, "admin", needs(permUIDefaults)},
	{navItem{"ui-layout", "/admin/gestaltung/seitenaufbau", "ti-layout", "Seitenaufbau", "ui-layout", false}, "admin", needs(permUIDefaults)},
	{navItem{"direktlinks", "/admin/direktlinks", "ti-link", "Direktlinks", "direktlinks", false}, "admin", needs(permUIDefaults)},
	{navItem{"support", "/admin/support", "ti-lifebuoy", "Support", "support", false}, "admin", needs(permSupport)},
	{navItem{"saver-device", "/schoner/geraet", "ti-device-desktop", "Bildschirmschoner dieses Geräts", "saver-device", false}, "admin", needs(permSaverAssign)},
	{navItem{"device-identities", "/admin/geraeteidentitaeten", "ti-fingerprint", "Geräteidentitäten (Pipinet)", "device-identities", false}, "admin", func(b *BaseData) bool { return b.navCan == nil || b.devicesAdmin }},
	{navItem{"directory-sync", "/admin/domainctl", "ti-refresh", "Abgleich mit domainctl", "directory-sync", false}, "admin", func(b *BaseData) bool { return b.navCan == nil || b.directorySync }},
	{navItem{"saver-windows", "/admin/schoner-windows", "ti-brand-windows", "Bildschirmschoner für Windows", "saver-windows", false}, "admin", needs(permSaverWindows)},
	{navItem{"categories", "/categories", "ti-hash", "Kategorien", "categories", false}, "admin", always},
	{navItem{"serverload", "/admin/auslastung", "ti-activity", "Serverauslastung", "server-load", false}, "admin", needs(permLoadView)},
	{navItem{"serverconfig", "/admin/server-config", "ti-adjustments-cog", "Server-Einstellungen", "server-config", false}, "admin", func(b *BaseData) bool { return b.CanServerConfig }},
	{navItem{"network", "/admin/network", "ti-network", "Netzwerk", "network", false}, "admin", needs(permNetwork)},
	{navItem{"tailnet", "/admin/network/tailnet", "ti-world-share", "Tailnet", "tailnet", false}, "admin", tailnetNavShow},
	{navItem{"warp", warpPath, "ti-device-mobile-check", "Cloudflare-Geräte", "warp", false}, "admin", needs(permNetwork)},
	{navItem{"terminal-slides", "/terminal-slides", "ti-slideshow", "Infobildschirm", "terminal-slides", false}, "admin", func(b *BaseData) bool { return b.navCan == nil || b.slidesAll }},
	{navItem{"backup", "/admin/backup", "ti-database-export", "Datensicherung", "backup", false}, "admin", func(b *BaseData) bool { return b.CanBackup }},
	{navItem{"cleanup", "/admin/cleanup", "ti-trash-x", "Bereinigung", "cleanup", false}, "admin", func(b *BaseData) bool { return b.CanCleanup }},
	{navItem{"vault", vaultOwnURL, "ti-lock-password", "Kennwörter", "vault", false}, "work", newFrameOnly(func(b *BaseData) bool { return b.navCan == nil || b.vaultOn && needs(permVaultUse)(b) })},
	{navItem{"vault-admin", vaultAdminURL, "ti-user-shield", "Tresor verwalten", "vault-admin", false}, "admin", newFrameOnly(func(b *BaseData) bool { return b.navCan == nil || b.vaultOn && needs(permVaultView)(b) })},
	{navItem{"attachments-cleanup", attachCleanupURL, "ti-paperclip", "Anhänge aufräumen", "attachments-cleanup", false}, "admin", func(b *BaseData) bool { return b.navCan == nil || b.attachCleanup }},
	{navItem{"printers", "/admin/printers", "ti-printer", "Drucker", "printers", false}, "admin", func(b *BaseData) bool { return b.CanPrinters }},
	{navItem{"labeldesign", "/labels/designer", "ti-layout-board-split", "Etiketten-Designer", "labels-designer", false}, "admin", func(b *BaseData) bool { return b.navCan == nil || b.labelDesign }},
	{navItem{"appdevices", "/app/devices", "ti-device-mobile", "App-Geräte", "app_devices", false}, "admin", needs(permAppAdmin)},
	{navItem{"kiosk", "/core/settings/kiosk-terminals", "ti-device-desktop-share", "Kiosk-Terminals", "kiosk-terminals", false}, "admin", func(b *BaseData) bool { return b.CanKioskTerminals }},

	{navItem{"ms", "/ms", "ti-certificate-2", "Dokumente", "ms", false}, "ms", func(b *BaseData) bool { return b.CanMS }},
	{navItem{"ms-handbook", "/ms?type=handbook", "ti-book-2", "Handbücher", "ms-handbook", false}, "ms", func(b *BaseData) bool { return b.CanMS }},
	{navItem{"ms-process", "/ms?type=process", "ti-route", "Prozessbeschreibungen", "ms-process", false}, "ms", func(b *BaseData) bool { return b.CanMS }},
	{navItem{"ms-instruction", "/ms?type=instruction", "ti-clipboard-text", "Arbeitsanweisungen", "ms-instruction", false}, "ms", func(b *BaseData) bool { return b.CanMS }},
	{navItem{"ms-form", "/ms?type=form", "ti-file-text", "Formblätter & Vorlagen", "ms-form", false}, "ms", func(b *BaseData) bool { return b.CanMS }},

	// Rechtsquellen (legal.go): Grundlagen mit Fundstelle und Link
	{navItem{"legal", "/rechtsquellen", "ti-scale", "Rechtskataster", "legal", false}, "ms", needs(permLegalView, permLegalEdit)},

	{navItem{"statistics", "/statistics", "ti-chart-histogram", "Statistik", "statistics", false}, "data", func(b *BaseData) bool { return b.CanStatistics }},
	{navItem{"import", "/import", "ti-database-import", "Import", "import", false}, "data", func(b *BaseData) bool { return b.CanImport }},
	{navItem{"export", "/export", "ti-database-export", "Export", "export", false}, "data", func(b *BaseData) bool { return b.CanExport }},
	{navItem{"sync", "/sync", "ti-arrows-exchange", "Abgleich", "sync", false}, "data", func(b *BaseData) bool { return b.CanSync }},
	{navItem{"datanet", "/datanet", "ti-topology-star-3", "Datennetz", "datanet", false}, "data", func(b *BaseData) bool { return b.CanDataNet }},
	{navItem{"energy", "/energy/meters", "ti-gauge", "Messstellen", "energy", false}, "data", func(b *BaseData) bool { return b.CanEnergy }},
	{navItem{"esppdh", "/import/esppdh", "ti-cpu", "ESPPDH", "esppdh", false}, "data", func(b *BaseData) bool { return b.CanESPPDH }},

	{navItem{"help", "/help", "ti-book", "Handbuch", "help", false}, "links", always},
	// Dienste im Mittelrahmen (services.go): nur mit Recht und eingetragenem Dienst
	{navItem{"services", "/dienste", "ti-apps", "Dienste", "services", false}, "links", func(b *BaseData) bool { return b.CanServices && (b.HasServices || nextcloudLink() != "") }},
	// Terminal zum Linux-Host (host_terminal.go): nur mit dem Recht überall, nie am Systembenutzer
	{navItem{"hostterm", "/services/terminal", "ti-terminal-2", "Terminal", "hostterm", false}, "links", func(b *BaseData) bool { return b.CanHostTerminal }},
	{navItem{"services-admin", "/admin/dienste", "ti-apps", "Dienste verwalten", "services-admin", false}, "admin", func(b *BaseData) bool { return b.CanServicesAdmin }},
	{navItem{"two_factor", "/zwei-faktor", "ti-device-mobile-check", "Zwei-Faktor-Anmeldung", "two_factor", false}, "admin", needs(permSecurity)},
	{navItem{"sso", "/admin/sso", "ti-key", "Anmeldung per SSO", "sso", false}, "admin", needs(permSSO)},
	{navItem{"security", "/admin/security", "ti-shield-lock", "Security", "security", false}, "admin", needs(permSecurity)},
	// Messenger (messenger.go): Telegram einrichten, Kopplungen ansehen und sperren
	{navItem{"messenger", "/admin/messenger", "ti-brand-telegram", "Messenger", "messenger", false}, "admin", needs(permMessengerView, permMessengerSetup, permMessengerBlock)},
	// KI-Zugang (MCP, mcp_tokens.go): eigene Zugangsschlüssel bzw. alle (mcp.admin)
	{navItem{"mcp", "/mcp-zugang", "ti-plug-connected", "KI-Zugang (MCP)", "mcp", false}, "admin", needs(permMCPUse, permMCPAdmin)},
	// Liste der KI-Vorschläge (mcp_proposals.go): wie canOpenMCPProposals
	{navItem{"mcp-proposals", "/ki-vorschlaege", "ti-sparkles", "KI-Vorschläge", "mcp-proposals", false}, "admin", needs(permMCPUse, permMCPAdmin, "fieldsets.manage", permSyncEdit)},
	// Adresse aus Server-Einstellungen → Nextcloud (buildNav setzt sie ein); ohne Adresse kein Eintrag
	{navItem{"nextcloud", "", "ti-cloud", "Nextcloud", "", true}, "links", func(*BaseData) bool { return nextcloudLink() != "" }},
}

// nextcloudLink: Nextcloud-Adresse aus den Server-Einstellungen
// (PDH_NEXTCLOUD_BASEURL), "" wenn keine oder keine gültige eingetragen ist.
func nextcloudLink() string {
	v := strings.TrimSpace(os.Getenv("PDH_NEXTCLOUD_BASEURL"))
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return v
}

// navDefaultGroups: Vorgabe-Gruppen (Schluessel, deutscher Name).
var navDefaultGroups = []struct{ Key, Label string }{
	{navTopKey, ""},
	{"work", "Instandhaltung"},
	{"material", "Material & Anlagen"},
	{"people", "Personal"},
	{"admin", "Verwaltung"},
	{"ms", "Managementsysteme"},
	{"data", "Daten"},
	{"links", "Hilfe & Links"},
}

type navLayoutGroup struct {
	Key   string   `json:"key"`
	Label string   `json:"label"`
	Items []string `json:"items"`
}

func navDefByKey(key string) (navDef, bool) {
	for _, d := range navDefs {
		if d.Key == key {
			return d, true
		}
	}
	return navDef{}, false
}

func defaultNavLayout() []navLayoutGroup {
	var out []navLayoutGroup
	for _, g := range navDefaultGroups {
		lg := navLayoutGroup{Key: g.Key, Label: g.Label}
		for _, d := range navDefs {
			if d.group == g.Key {
				lg.Items = append(lg.Items, d.Key)
			}
		}
		out = append(out, lg)
	}
	return out
}

// sanitizeNavLayout prueft eine gespeicherte/gesendete Anordnung: bekannte
// Eintraege, jeder hoechstens einmal, begrenzte Anzahl und Laenge.
func sanitizeNavLayout(in []navLayoutGroup) ([]navLayoutGroup, error) {
	if len(in) > 30 {
		return nil, fmt.Errorf("höchstens 30 Gruppen")
	}
	seenItem, seenGroup := map[string]bool{}, map[string]bool{}
	var out []navLayoutGroup
	for i, g := range in {
		key := strings.TrimSpace(g.Key)
		if key == "" || len(key) > 40 || seenGroup[key] {
			key = fmt.Sprintf("g%d%d", time.Now().UnixNano()%1e8, i)
		}
		seenGroup[key] = true
		label := strings.TrimSpace(g.Label)
		if r := []rune(label); len(r) > 40 {
			label = string(r[:40])
		}
		if key == navTopKey {
			label = ""
		}
		og := navLayoutGroup{Key: key, Label: label}
		for _, it := range g.Items {
			if _, ok := navDefByKey(it); ok && !seenItem[it] {
				seenItem[it] = true
				og.Items = append(og.Items, it)
			}
		}
		out = append(out, og)
	}
	return out, nil
}

func (h *Handler) userNavLayout(ctx context.Context, uid string) []navLayoutGroup {
	if h.db == nil || uid == "" {
		return nil
	}
	var raw []byte
	if row := userRowFrom(ctx, uid); row != nil {
		raw = row.navLayout
	} else if h.db.QueryRow(ctx, `SELECT nav_layout FROM users WHERE id = $1::uuid`, uid).Scan(&raw) != nil {
		return nil
	}
	if len(raw) == 0 {
		return h.companyNavLayout(ctx) // nichts Eigenes: Firmenstandard (user_defaults.go)
	}
	var l []navLayoutGroup
	if json.Unmarshal(raw, &l) != nil {
		return h.companyNavLayout(ctx)
	}
	l, _ = sanitizeNavLayout(l)
	return l
}

// buildNav: sichtbare Gruppen fuer eine Person in ihrer Sprache.
func buildNav(b *BaseData, layout []navLayoutGroup) []navGroup {
	custom := layout != nil
	if !custom {
		layout = defaultNavLayout()
	}
	placed := map[string]bool{}
	for _, g := range layout {
		for _, it := range g.Items {
			placed[it] = true
		}
	}
	// Eintraege, die in einer eigenen Anordnung fehlen (z. B. neu), in ihre Vorgabe-Gruppe
	if custom {
		for _, d := range navDefs {
			if placed[d.Key] {
				continue
			}
			idx := -1
			for i, g := range layout {
				if g.Key == d.group {
					idx = i
				}
			}
			if idx < 0 {
				label := ""
				for _, dg := range navDefaultGroups {
					if dg.Key == d.group {
						label = dg.Label
					}
				}
				layout = append(layout, navLayoutGroup{Key: d.group, Label: label})
				idx = len(layout) - 1
			}
			layout[idx].Items = append(layout[idx].Items, d.Key)
		}
	}
	defaultLabel := map[string]string{}
	for _, dg := range navDefaultGroups {
		defaultLabel[dg.Key] = dg.Label
	}
	var out []navGroup
	for _, g := range layout {
		label := g.Label
		if label != "" && label == defaultLabel[g.Key] {
			label = tr(b.Lang, label) // Vorgabe-Namen uebersetzen, eigene Namen nicht
		}
		ng := navGroup{Key: g.Key, Label: label}
		for _, key := range g.Items {
			d, ok := navDefByKey(key)
			if !ok || !b.navShown(d) {
				continue
			}
			ng.Items = append(ng.Items, navItemFor(b, d))
		}
		// leere Gruppen nur zeigen, wenn sie selbst angelegt sind (zum Befuellen)
		if len(ng.Items) > 0 || (custom && g.Key != navTopKey && !isDefaultNavGroup(g.Key)) {
			out = append(out, ng)
		}
	}
	return out
}

// navItemFor: Eintrag so, wie ihn Menü und Bereichsleiste zeigen – Symbol aus
// /admin/icons, übersetzte Beschriftung, Nextcloud-Adresse, „Meine Schulungen“.
func navItemFor(b *BaseData, d navDef) navItem {
	it := d.navItem
	it.Icon = navIcon(d.Key) // änderbar unter /admin/icons
	it.Label = tr(b.Lang, it.Label)
	if d.Key == "nextcloud" {
		it.Href = nextcloudLink()
	}
	if d.Key == "trainings" && !b.CanTrainings {
		it.Label = tr(b.Lang, "Meine Schulungen")
	}
	return it
}

func isDefaultNavGroup(key string) bool {
	for _, dg := range navDefaultGroups {
		if dg.Key == key {
			return true
		}
	}
	return false
}

// NavLayoutSaveWeb: POST /account/nav-layout (JSON {"groups": [...]} oder {"reset": true}).
func (h *Handler) NavLayoutSaveWeb(w http.ResponseWriter, r *http.Request) {
	uid := getUser(r).ID
	if uid == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "error": "nicht angemeldet"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	var req struct {
		Reset  bool             `json:"reset"`
		Groups []navLayoutGroup `json:"groups"`
	}
	if err == nil {
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": "ungültige Daten"})
		return
	}
	if req.Reset {
		_, err = h.db.Exec(r.Context(), `UPDATE users SET nav_layout = NULL WHERE id = $1::uuid`, uid)
	} else {
		var l []navLayoutGroup
		if l, err = sanitizeNavLayout(req.Groups); err == nil {
			data, _ := json.Marshal(l)
			_, err = h.db.Exec(r.Context(), `UPDATE users SET nav_layout = $1::jsonb WHERE id = $2::uuid`, string(data), uid)
		}
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

// navKindModule: Menüeinträge der Vorgangsarten → Modul. Sie zeigen das Symbol der Art aus
// dem Register (recordIcon) – ein Symbol je Vorgangsart in allen Ansichten.
var navKindModule = map[string]string{"tickets": "ticket", "faults": "fault", "maintenance": "maintenance_task",
	"tasks": "task", "projects": "project", "kvp": "kvp", "setup": "setup", "downtime": "downtime"}

// navIcon: Symbol eines Menüeintrags. Hat der Admin den Eintrag selbst geändert (nav.<Schlüssel>
// unter /admin/icons), gilt das; sonst folgen die Vorgangsarten dem Register der Art.
func navIcon(key string) string {
	if module, ok := navKindModule[key]; ok {
		iconMu.RLock()
		own := iconOverrides["nav."+key]
		iconMu.RUnlock()
		if own == "" {
			return recordIcon(module)
		}
	}
	return iconClass("nav." + key)
}

package web

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Seitenvorlagen (0.90.0, Entwurf 12.1/12.2): wenige Vorlagen, die immer wieder
// verwendet werden; jede Seite der Bereiche gehört zu genau einer. Den Hinweis auf
// die Vorlage sehen nur Gestaltungs-Administratoren (system.ui_defaults), als
// Tooltip über dem Seitentitel mit „zuletzt angepasst von … am …“ (11.10).

type pageTemplate string

const (
	tplCockpit pageTemplate = "cockpit"
	tplListe   pageTemplate = "liste"
	tplDetail  pageTemplate = "detail"
	tplEinst   pageTemplate = "einstellungen"
	tplPlanung pageTemplate = "planung"
	tplBaum    pageTemplate = "baum"
	tplDienst  pageTemplate = "dienst"
	tplAktion  pageTemplate = "aktion"
	tplDruck   pageTemplate = "druck"
	tplTabelle pageTemplate = "tabelle"
)

// pageTplDef: eine Seitenvorlage – Name, Zweck, Symbol und die Tasten, die ihr Menüband
// trägt (je nach Recht). Diese Liste ist die Tabelle 12.1 des Oberflächen-Entwurfs;
// sie steht nur noch hier (Seite Verwaltung → Seitenaufbau).
type pageTplDef struct {
	Key     pageTemplate
	Label   string
	Purpose string
	Icon    string
	Buttons []string
}

var pageTemplateDefs = []pageTplDef{
	{tplCockpit, "Cockpit", "Kacheln und Widgets im Raster: Dashboard, Leitstand, Schnellübersicht, Statistik.", "ti-layout-dashboard",
		[]string{"Bearbeiten", "Speichern", "Als Standard für alle setzen", "Widget hinzufügen"}},
	{tplListe, "Liste", "Listen mit Filter, Gruppen nach Infrastruktur und Detail daneben, im neuen Rahmen bei Vorgängen mit dem Baum links: Vorgänge, Ersatzteile, IT-Assets, Benutzer.", "ti-list",
		[]string{"Neu", "Öffnen", "Zuweisen", "Exportieren", "Drucken", "Spalten"}},
	{tplDetail, "Detail", "Ein Vorgang oder Datensatz: Kopf mit den wichtigsten Angaben, Reiter darunter – im neuen Rahmen bei Vorgängen mit dem Baum links und den Reitern im Menüband.", "ti-file-description",
		[]string{"Speichern", "Zuweisen", "Warten", "Fertigstellen", "Drucken"}},
	{tplEinst, "Einstellungen", "Optionen in Abschnitten: Core- und Server-Einstellungen, Regeln, eigene Vorgaben.", "ti-settings",
		[]string{"Speichern", "Zurücksetzen", "Testen"}},
	{tplPlanung, "Planung", "Kalender, Planer, Zeitstrahl, Jahresplan und Schichtplan.", "ti-calendar",
		[]string{"Heute", "Tag/Woche/Monat", "Neu", "Besetzen"}},
	{tplBaum, "Baum", "Baum links, Detail rechts: Infrastruktur, Lagerorte, Organigramm.", "ti-hierarchy-2",
		[]string{"Neu", "Unterknoten", "Verschieben"}},
	{tplDienst, "Dienst", "Ein Zusatzdienst im mittleren Feld, angemeldet mit dem PDH-Konto.", "ti-apps",
		[]string{"Neu laden", "In neuem Fenster öffnen"}},
	{tplAktion, "Aktion", "Eine Tätigkeit ausführen: große Flächen, wenige Felder, auch am Terminal – Material buchen, Rüstzeit, Neu anlegen.", "ti-hand-click",
		[]string{"Buchen", "Abbrechen", "Nachtragen"}},
	{tplDruck, "Druck", "Drucken mit Vorschau: Etiketten, Kanban-Karten, Berichte.", "ti-printer",
		[]string{"Drucken", "Drucker wählen", "Format", "PDF"}},
	{tplTabelle, "Tabelle/Zuordnung", "Tabellen- und Zuordnungsvorschau bearbeiten: Import, Export, Abgleich.", "ti-table",
		[]string{"Vorschau", "Spalte zuordnen", "Prüfen", "Übernehmen"}},
}

// pageTemplateDef: Beschreibung einer Vorlage (ok = bekannt).
func pageTemplateDef(t pageTemplate) (pageTplDef, bool) {
	for _, d := range pageTemplateDefs {
		if d.Key == t {
			return d, true
		}
	}
	return pageTplDef{}, false
}

// pageTemplateLabel: Name der Vorlage für Anwender.
func pageTemplateLabel(t pageTemplate) string {
	d, _ := pageTemplateDef(t)
	return d.Label
}

// pageTemplateOf: Vorlage je Menüeintrag (Schlüssel aus navDefs) – jeder Eintrag steht
// ausdrücklich hier, ohne stillen Rückfall (TestEveryPageExactlyOneTemplate).
var pageTemplateOf = map[string]pageTemplate{
	// Cockpit
	"dashboard": tplCockpit, "leitstand": tplCockpit, "plantwatch": tplCockpit, "chamberstats": tplCockpit, "equipment": tplBaum, "equipment-deadlines": tplListe, "equipment-capture": tplAktion, "equipment-readings": tplListe, "statistics": tplCockpit,
	"tooling": tplBaum, "tooling-change": tplAktion, "tooling-places": tplListe, "tooling-parts": tplListe, "tooling-sharpen": tplListe, "tooling-stats": tplListe, "tooling-settings": tplListe,
	// Liste
	"assignments": tplListe, "chat": tplListe, "tickets": tplListe, "faults": tplListe, "maintenance": tplListe,
	"tasks": tplListe, "projects": tplListe, "kvp": tplListe, "setup": tplListe, "downtime": tplListe, "duedates": tplListe, "time": tplListe,
	"attendance": tplListe, "inventory": tplListe, "inventory-boms": tplListe, "inventory-movements": tplListe, "gauges": tplListe, "lab": tplListe, "lab-apply": tplAktion, "lab-plans": tplListe, "it": tplListe, "vpn": tplListe, "directory": tplListe,
	"procurement": tplListe, "purchases": tplListe, "m365": tplListe, "users": tplListe, "trainings": tplListe,
	"orgunits": tplListe, "cards": tplListe, "leitstaende": tplListe, "costcenters": tplListe, "icons": tplListe, "categories": tplListe,
	"terminal-slides": tplListe, "printers": tplListe, "appdevices": tplListe, "kiosk": tplListe, "ms": tplListe,
	"ms-handbook": tplListe, "ms-process": tplListe, "ms-instruction": tplListe, "ms-form": tplListe, "legal": tplListe, "mailin": tplListe,
	"datanet": tplListe, "energy": tplListe, "esppdh": tplListe, "services": tplListe, "services-admin": tplListe,
	"mcp": tplListe, "messenger": tplEinst, "sso": tplEinst, "security": tplEinst, "two_factor": tplEinst, "mcp-proposals": tplListe, "ui-layout": tplListe, "protocols": tplListe, "labeldesign": tplListe, "documents": tplListe, "formfill": tplListe,
	// Aktion
	"inventory-book": tplAktion, "inventory-transfer": tplAktion, "inventory-stocktake": tplListe, "inventory-stock-at": tplListe, "inventory-ledger-audit": tplAktion, "bm": tplAktion,
	// Detail (Handbuch: Kapitel mit Inhaltsverzeichnis)
	"help": tplDetail,
	// Einstellungen
	"core": tplEinst, "serverconfig": tplEinst,
	"serverload": tplEinst, "network": tplEinst, "tailnet": tplEinst, "warp": tplEinst, "backup": tplEinst, "roles": tplEinst,
	// Bereich Design: Arbeitsplatz mit Baum der Bibliothek (design_workplace.go)
	"design":  tplBaum,
	"cleanup": tplEinst, "attachments-cleanup": tplEinst, "direktlinks": tplEinst, "masterdata": tplEinst, "support": tplEinst, "ui-catalog": tplEinst, "saver-device": tplEinst, "saver-windows": tplEinst, "device-identities": tplEinst, "directory-sync": tplEinst,
	// Planung
	"shifts": tplPlanung, "calendar": tplPlanung,
	// Baum
	"infrastructure": tplBaum, "storage": tplBaum, "orgchart": tplBaum,
	// Dienst
	"nextcloud": tplDienst, "hostterm": tplDienst,
	"vault": tplListe, "vault-admin": tplListe,
	// Aktion
	"assign": tplAktion,
	// Tabelle/Zuordnung
	"import": tplTabelle, "export": tplTabelle, "sync": tplTabelle,
}

// pageUse: eine Seite ohne eigenen Menüeintrag – Detail-, Aktions- und Druckseiten und
// Seiten, die man über andere Seiten erreicht. Parent ist der Menüeintrag, zu dessen
// Bereich sie gehört ("" = ohne Bereich, z. B. Benutzermenü).
type pageUse struct {
	Key, Label, Page, Href, Parent string
	Tpl                            pageTemplate
}

var pageExtraUses = []pageUse{
	{"mailin-settings", "E-Mail-Eingang einrichten", "mailin-settings", "/mailin/settings", "mailin", tplEinst},
	{"tree-order", "Verwaltungsbaum ordnen", "tree-order", "/admin/gestaltung/baum", "ui-layout", tplEinst},
	// Detail
	{"fault-detail", "Störung", "faults", "/faults/{id}", "faults", tplDetail},
	{"ticket-detail", "Ticket", "tickets", "/tickets/{id}", "tickets", tplDetail},
	{"task-detail", "Aufgabe", "tasks", "/tasks/{id}", "tasks", tplDetail},
	{"project-detail", "Projekt", "projects", "/projects/{id}", "projects", tplDetail},
	{"kvp-detail", "KVP-Vorschlag", "kvp", "/kvp/{id}", "kvp", tplDetail},
	{"setup-detail", "Rüstvorgang", "setup", "/setup/{id}", "setup", tplDetail},
	{"infra-detail", "Anlage", "infrastructure", "/infrastructure/{id}", "infrastructure", tplDetail},
	{"siteplan", "Lageplan Gelände", "infrastructure", "/lageplan/gelaende", "infrastructure", tplDetail},
	{"siteplan-node", "Lageplan einer Anlage", "infrastructure", "/infrastructure/{id}/lageplan", "infrastructure", tplDetail},
	{"asset-info", "Anlagen-Info (QR)", "asset-info", "/a/{id}", "infrastructure", tplDetail},
	{"it-detail", "IT-Asset", "it", "/it/{id}", "it", tplDetail},
	{"part-detail", "Ersatzteil", "inventory", "/inventory/{id}", "inventory", tplDetail},
	{"purchase-detail", "Bestellvorgang", "purchase", "/purchases/{id}", "purchases", tplDetail},
	{"user-detail", "Benutzer", "users", "/users/{id}", "users", tplDetail},
	{"ms-doc", "Dokument", "ms-doc", "/ms/{id}", "ms", tplDetail},
	{"import-connection", "Import-Verbindung", "import", "/import/connections/{id}", "import", tplDetail},
	{"export-connection", "Export-Verbindung", "export", "/export/connections/{id}", "export", tplDetail},
	{"sync-profile", "Abgleich-Profil", "sync", "/sync/{id}", "sync", tplDetail},
	{"maintenance-plan-new", "Wartungsplan anlegen", "maintenance", "/maintenance/plans/new", "maintenance", tplDetail},
	{"maintenance-plan", "Wartungsplan", "maintenance", "/maintenance/plans/{id}", "maintenance", tplDetail},
	{"app-request", "Anfrage eines App-Geräts", "app_request", "/app/requests/{id}", "appdevices", tplDetail},
	{"maintenance-detail", "Wartungsauftrag", "maintenance", "/maintenance/tasks/{id}", "maintenance", tplDetail},
	{"storage-detail", "Lagerort", "storage", "/storage/{id}", "storage", tplDetail},
	{"partner-detail", "Hersteller oder Lieferant", "directory", "/directory/{id}", "directory", tplDetail},
	{"mcp-proposal", "KI-Vorschlag", "mcp-proposals", "/ki-vorschlag/{id}", "mcp-proposals", tplDetail},
	{"gauge-detail", "Messmittel", "gauges", "/gauges/{id}", "gauges", tplDetail},
	{"gauge-new", "Messmittel anlegen", "gauges", "/gauges/new", "gauges", tplDetail},
	{"tooling-detail", "Werkzeug", "tooling", "/werkzeuge/{id}", "tooling", tplDetail},
	{"tooling-new", "Werkzeug anlegen", "tooling", "/werkzeuge/neu", "tooling", tplDetail},
	{"tooling-place", "Einsatzstelle", "tooling-places", "/werkzeuge/stellen/{id}", "tooling-places", tplDetail},
	{"tooling-part", "Kleinteil", "tooling-parts", "/werkzeuge/kleinteile/{id}", "tooling-parts", tplDetail},
	{"tooling-order", "Schärfauftrag", "tooling-sharpen", "/werkzeuge/auftraege/{id}", "tooling-sharpen", tplDetail},
	{"tooling-row", "Mehrere Werkzeuge anlegen", "tooling", "/werkzeuge/reihe", "tooling", tplAktion},
	{"lab-detail", "Prüfauftrag", "lab", "/lab/{id}", "lab", tplDetail},
	{"lab-new", "Prüfauftrag anlegen", "lab", "/lab/new", "lab", tplDetail},
	{"lab-plan", "Prüfplan", "lab-plans", "/lab/plans/{id}", "lab-plans", tplDetail},
	{"lab-plan-new", "Prüfplan anlegen", "lab-plans", "/lab/plans/new", "lab-plans", tplDetail},
	{"scan-detail", "Gescannter Lieferschein", "inventory-scan", "/inventory/scan/{id}", "inventory", tplAktion},
	// Aktion
	{"part-booking", "Material buchen (alte Adresse des Etiketten-QR, leitet weiter)", "inventory-book", "/inventory/{id}/booking", "inventory-book", tplAktion},
	{"stocktake-count", "Zählliste einer Inventur", "inventory-stocktake", "/inventory/stocktake/{id}", "inventory-stocktake", tplAktion},
	{"campaign-list", "Gesamtinventuren", "inventory-stocktake", "/inventory/campaigns", "inventory-stocktake", tplListe},
	{"campaign-detail", "Gesamtinventur", "inventory-stocktake", "/inventory/campaigns/{id}", "inventory-stocktake", tplDetail},
	{"campaign-review", "Stichprobe prüfen", "inventory-stocktake", "/inventory/campaigns/part/{pid}/review", "inventory-stocktake", tplAktion},
	{"campaign-print", "Gesamtprotokoll der Gesamtinventur", "inventory-stocktake", "/inventory/campaigns/{id}/print", "inventory-stocktake", tplDruck},
	{"inventory-scan", "Lieferschein scannen", "inventory-scan", "/inventory/scan", "inventory", tplAktion},
	{"setup-new", "Rüstzeit erfassen", "setup", "/setup/new", "setup", tplAktion},
	// Druck
	{"part-labels", "Etiketten Ersatzteile", "inventory", "/inventory/labels", "inventory", tplDruck},
	{"label-editor", "Etikettenvorlage bearbeiten", "labels-designer", "/labels/designer/{id}", "labeldesign", tplDruck},
	{"asset-labels", "Etiketten Anlagen", "infrastructure", "/a/labels", "infrastructure", tplDruck},
	{"tooling-labels", "Etiketten Werkzeuge", "tooling", "/werkzeuge/etiketten", "tooling", tplDruck},
	{"kanban-print", "Kanban-Karte", "procurement", "/procurement/kanban/{id}/print", "procurement", tplDruck},
	{"kvp-print", "KVP-Vorschlag drucken", "kvp", "/kvp/{id}/print", "kvp", tplDruck},
	{"legal-print", "Rechtskataster drucken", "legal", "/rechtsquellen/druck", "legal", tplDruck},
	{"vault-person", "Kennwort-Tresor: Person", "vault-person", "/kennwoerter/verwalten/{id}", "vault-admin", tplDetail},
	{"legal-company", "Betriebliche Pflichten", "legal", "/rechtsquellen/betrieb", "legal", tplListe},
	{"legal-company-duty", "Betriebliche Pflicht", "legal", "/rechtsquellen/betrieb/{id}", "legal", tplDetail},
	{"legal-company-new", "Betriebliche Pflicht anlegen", "legal", "/rechtsquellen/betrieb/neu", "legal", tplAktion},
	{"legal-apply", "Pflicht auf Anlagen anwenden", "legal", "/rechtsquellen/pflicht/{id}/anwenden", "legal", tplAktion},
	{"setup-report", "Rüstzeiten-Auswertung", "setup-report", "/setup/report", "setup", tplCockpit},
	{"area-overview", "Übersicht eines Bereichs", "uebersicht", "/uebersicht/{area}", "", tplCockpit},
	{"purchase-report", "Bestellvorschlag", "directory", "/directory/purchase-report", "directory", tplListe},
	// Formulare und Dokumente (documents.go)
	{"document-detail", "Dokument", "documents", "/documents/{id}", "documents", tplDetail},
	{"document-settings", "Formulare: Einstellungen", "documents", "/documents/settings", "documents", tplEinst},
	// Bereich Design (design_workplace.go): Prüfseite des Kerns
	{"design-check", "Design: Prüfseite des Kerns", "design-check", "/design/check", "design", tplDetail},
	{"design-import", "Design: Import", "design-import", "/design/import", "design", tplEinst},
	{"design-slide", "Design: Folie gestalten", "design-slide", "/design/d/{id}/edit", "design", tplDetail},
	{"design-label", "Design: Etikett gestalten", "design-label", "/design/d/{id}/edit", "design", tplDetail},
	{"design-form", "Design: Formular gestalten", "design-form", "/design/d/{id}/edit", "design", tplDetail},
	{"design-doc", "Design: Protokoll, Schein gestalten", "design-doc", "/design/d/{id}/edit", "design", tplDetail},
	{"design-special", "Design: Schichtplan, Mail gestalten", "design-special", "/design/d/{id}/edit", "design", tplDetail},
	// Ausfüllformulare (forms_fill_pages.go)
	{"form-instances", "Ausgefüllte Formulare", "formfill", "/forms/instances", "formfill", tplListe},
	{"form-instance", "Ausgefülltes Formular", "formfill", "/forms/instances/{id}", "formfill", tplDetail},
	{"form-new", "Formular ausfüllen", "formfill", "/forms/{id}/new", "formfill", tplAktion},
	// Protokollierung (protocol_pages.go)
	{"protocol-detail", "Protokoll", "protocols", "/protocols/{id}", "protocols", tplDetail},
	{"protocol-new", "Protokoll erstellen", "protocols", "/protocols/new", "protocols", tplAktion},
	{"protocol-auto", "Protokolle: Automatik", "protocols", "/protocols/automatik", "protocols", tplEinst},
	{"protocol-schedule", "Protokolle: Zeitplan", "protocols", "/protocols/zeitplan", "protocols", tplEinst},
	{"protocol-trigger", "Protokolle: Trigger", "protocols", "/protocols/trigger", "protocols", tplEinst},
	{"support-print", "Supportvertrag drucken", "support-print", "/admin/support/druck/{doc}", "support", tplDruck},
	// Weitere Seiten
	{"account", "Mein Konto", "account", "/account", "", tplEinst},
	{"account-cards", "Meine Karten (Karte am Terminal anlernen)", "account-cards", "/account/cards", "", tplAktion},
	{"account-channels", "Meine Kanäle (Messenger koppeln)", "account-channels", "/account/channels", "", tplEinst},
	{"imprint", "Impressum & Lizenzen", "imprint", imprintURL, "", tplDetail},
	{"imprint-text", "Lizenztext", "imprint", imprintTextURL, "", tplDetail},
	{"qr-approve", "Am PC anmelden", "qr_approve", "/am-pc-anmelden", "", tplAktion},
	{"app-install", "App installieren", "app_install", "/app/install", "", tplAktion},
	{"app-cockpit", "Startbildschirm der App", "app_cockpit", appCockpitURL, "", tplAktion},
	{"cockpit-start", "Cockpit", "cockpit_start", startURL, "", tplAktion},
	{"quickstart", "Schnellstart anpassen", "quickstart", "/quickstart", "", tplEinst},
	{"pki", "Zertifikate (PKI)", "pki", "/core/settings/pki", "core", tplEinst},
	{"server-logs", "Server-Protokoll", "server-logs", "/admin/server-config/logs", "serverconfig", tplListe},
	{"checklists", "Checklisten", "checklists", "/checklists", "maintenance", tplListe},
	{"it-categories", "IT-Kategorien", "it-categories", "/it/categories", "it", tplListe},
	{"it-net", "Netz-Abgleich", "it-net", "/it/net", "it", tplListe},
	{"it-deletions", "IT: Löschungen", "it-deletions", "/it/loeschungen", "it", tplListe},
	{"it-deletion", "IT-Assets löschen", "it-deletion", "/it/loeschungen/{did}", "it", tplDetail},
	{"hmi", "HMI-Ansicht", "hmi", "/infrastructure/{id}/hmi/{hmiID}", "infrastructure", tplDienst},
	{"dept-unlock", "Abteilung freigeben", "dept-unlock", "/abteilung/freigeben", "", tplAktion},
	{"service", "Dienst im Rahmen", "service", "/dienste/{id}", "services", tplDienst},
	// Abgleich: importierte Vorgänge zurücknehmen (sync_imports.go)
	{"readings-import", "Messwerte aus Datei", "readings-import", "/readings/import", "infrastructure", tplTabelle},
	{"sync-imports", "Importe verwalten", "sync-imports", "/sync/imports", "sync", tplTabelle},
	{"sync-imports-profile", "Importe eines Profils löschen", "sync-imports", "/sync/imports/{id}", "sync", tplAktion},
}

// useMatches: passt die aufgerufene Adresse auf das Muster einer weiteren Seite
// ({id} und andere Platzhalter stehen für genau einen Pfadabschnitt)?
func useMatches(pattern, path string) bool {
	ps, xs := strings.Split(strings.Trim(pattern, "/"), "/"), strings.Split(strings.Trim(path, "/"), "/")
	if len(ps) != len(xs) {
		return false
	}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if p != xs[i] {
			return false
		}
	}
	return true
}

// templateForRequest: Vorlage der aufgerufenen Seite. Detail-, Aktions- und Druckseiten
// teilen oft die Kennung ihrer Liste (z. B. „inventory“) – deshalb zählt zuerst die
// Adresse: feste Adressen vor Mustern, dann der Menüeintrag, dann die Kennung.
func templateForRequest(path, page string) (pageTemplate, bool) {
	if path != "" {
		// feste Adressen der Menüeinträge vor allen Mustern (sonst fängt z. B. /inventory/{id}
		// auch /inventory/book und /inventory/movements)
		for _, d := range navDefs {
			if t, ok := pageTemplateOf[d.Key]; ok && d.Href == path {
				return t, true
			}
		}
		for _, fixed := range []bool{true, false} {
			for _, u := range pageExtraUses {
				if strings.Contains(u.Href, "{") == fixed {
					continue
				}
				if useMatches(u.Href, path) {
					return u.Tpl, true
				}
			}
		}
	}
	return templateForPage(page)
}

// templateForPage: Vorlage einer Seite nach ihrer BaseData.Page-Kennung – der Menüeintrag
// geht vor, sonst die erste weitere Seite mit dieser Kennung.
func templateForPage(page string) (pageTemplate, bool) {
	if t, ok := pageTemplateOf[navKeyForPage(page)]; ok {
		return t, true
	}
	for _, u := range pageExtraUses {
		if u.Page == page {
			return u.Tpl, true
		}
	}
	return "", false
}

// keyUIMeta: wer eine Vorgabe der Firma zuletzt angepasst hat und wann, je Seite.
const keyUIMeta = "defaults.ui_meta"

type uiMeta struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// templateTip: Text des Tooltips über dem Seitentitel.
func templateTip(t pageTemplate, m uiMeta, hasMeta bool) string {
	s := "Vorlage: " + pageTemplateLabel(t)
	if hasMeta && strings.TrimSpace(m.By) != "" && !m.At.IsZero() {
		s += " · zuletzt angepasst von " + m.By + " am " + m.At.In(workLocation).Format("02.01.2006, 15:04")
	}
	return s
}

func decodeUIMeta(raw string) map[string]uiMeta {
	m := map[string]uiMeta{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	return m
}

// uiMetaFor: letzte Anpassung der Vorgabe einer Seite.
func (h *Handler) uiMetaFor(ctx context.Context, page string) (uiMeta, bool) {
	if h.db == nil {
		return uiMeta{}, false
	}
	m, ok := decodeUIMeta(h.appSetting(ctx, keyUIMeta, ""))[page]
	return m, ok
}

// setUIMeta: merkt, wer die Vorgabe einer Seite gerade angepasst hat.
func (h *Handler) setUIMeta(ctx context.Context, page, byName string) error {
	if h.db == nil {
		return nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, '{}', NOW()) ON CONFLICT (key) DO NOTHING`, keyUIMeta); err != nil {
		return err
	}
	var raw string
	if err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1 FOR UPDATE`, keyUIMeta).Scan(&raw); err != nil {
		return err
	}
	m := decodeUIMeta(raw)
	m[page] = uiMeta{By: byName, At: time.Now().UTC()}
	out, _ := json.Marshal(m)
	if _, err := tx.Exec(ctx, `UPDATE app_settings SET value = $2, updated_at = NOW() WHERE key = $1`, keyUIMeta, string(out)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// templateTipFor: Tooltip für die aktuelle Seite (nur mit system.ui_defaults).
func (h *Handler) templateTipFor(ctx context.Context, b *BaseData) string {
	if b.navCan == nil || !b.navCan(permUIDefaults) {
		return ""
	}
	t, ok := templateForRequest(b.reqPath, b.Page)
	if !ok {
		return ""
	}
	k := navKeyForPage(b.Page)
	if k == "" {
		k = b.Page
	}
	m, has := h.uiMetaFor(ctx, k)
	return templateTip(t, m, has)
}

package web

import (
	"net/url"
	"strings"
)

// Baum und Detail Paket 3a – Verwaltung: der Einstellbaum links im neuen Rahmen
// (Plan docs/superpowers/plans/2026-12-05-baum-detail-paket3-verwaltung.md, Tabelle
// „Einstellgruppen“). Eine feste Liste in Go statt einer Hierarchie aus der Datenbank:
// neun Gruppen, darunter die Einstellseiten als Blätter. Ohne Datenbankzugriff; die
// Anbindung an die Seiten (baseData) kommt mit Aufgabe 4.
//
// Schlüssel der Blätter: core:<abschnitt> = Karte der Core-Einstellungen,
// srv:<reiter> = Reiter der Server-Einstellungen, nav:<navKey> = eigene Seite aus
// navDefs (Adresse, Symbol und Sicht von dort), page:<name> = eigene Seite ohne
// Navigationseintrag.

// settingsCan: was die Person darf – einmal je Anfrage berechnet (Aufgabe 4).
// ManageRoles = Rollenverwaltung (Unterseiten Microsoft, Grafana, Netzlaufwerke); CoreRoles,
// ManageUsers, Defaults, SetupEdit, DowntimeEdit = Rechte der Core-Abschnitte, nur überall (coreMay);
// TimeAdmin = timetracking.admin überall (timeAdminEverywhere, wie /core/settings/time-web).
type settingsCan struct {
	ManageRoles, CoreRoles, ManageUsers, ServerConfig, PKI bool
	FieldSets, TreeOrder                                   bool
	Order                                                  treeOrder // Ordnung der Firma (settings_order.go)
	Defaults, SetupEdit, DowntimeEdit, TimeAdmin           bool
	Unifi, Omada, SNMP, Vault, Internet                              bool                     // Bedingungen der Reiter
	Nav                                                    func(navKey string) bool // navDef.show(b) des Eintrags
}

type settingsLeafDef struct {
	Key, Label, Icon string // Key: "core:faelligkeiten" | "srv:mail" | "nav:backup" | "page:pki"
	Href             string
	Show             func(c settingsCan) bool
}

type settingsGroupDef struct {
	Key, Label, Icon string // "g:allgemein" …
	Leaves           []settingsLeafDef
}

// coreSectionKeys: Abschnitte der Core-Einstellungen (?abschnitt=…).
var coreSectionKeys = []string{"vorgaben", "faelligkeiten", "verantwortliche", "abschluss",
	"easy", "abmelden", "push", "updates", "betriebssystem", "nextcloud", "ruestzeiten",
	"stillstaende", "zeiterfassung", "terminal", "leitstand"}

// coreSectionAllowed: darf die Person den Abschnitt sehen? Eine Quelle für Baum, Seite,
// Karte und Cockpit. Ein unbekannter Schlüssel ist nie erlaubt.
func coreSectionAllowed(key string, c settingsCan) bool {
	if !coreSectionKnown(key) {
		return false
	}
	switch key {
	case "vorgaben":
		return c.Defaults
	case "ruestzeiten":
		return c.SetupEdit
	case "stillstaende":
		return c.DowntimeEdit
	case "zeiterfassung":
		return c.TimeAdmin
	case "terminal":
		return c.ManageUsers
	}
	return c.CoreRoles
}

func coreSectionKnown(key string) bool {
	for _, k := range coreSectionKeys {
		if k == key {
			return true
		}
	}
	return false
}

// Bausteine der Tabelle.

func coreLeaf(key, label, icon string) settingsLeafDef {
	return settingsLeafDef{Key: "core:" + key, Label: label, Icon: icon, Href: "/core/settings?abschnitt=" + key,
		Show: func(c settingsCan) bool { return coreSectionAllowed(key, c) }}
}

// srvLeaf: Reiter der Server-Einstellungen; cond = zusätzliche Bedingung des Reiters (nil = keine).
func srvLeaf(tab, label, icon string, cond func(c settingsCan) bool) settingsLeafDef {
	return settingsLeafDef{Key: "srv:" + tab, Label: label, Icon: icon, Href: "/admin/server-config?tab=" + tab,
		Show: func(c settingsCan) bool { return c.ServerConfig && (cond == nil || cond(c)) }}
}

func pageLeaf(name, label, icon, href string, show func(c settingsCan) bool) settingsLeafDef {
	return settingsLeafDef{Key: "page:" + name, Label: label, Icon: icon, Href: href, Show: show}
}

// navLeaf: eigene Seite aus navDefs – Beschriftung, Adresse, Symbol und Sicht von dort.
// Ohne Eintrag in navDefs nie sichtbar (TestSettingsTreeCoversAdminArea fängt das).
func navLeaf(key string) settingsLeafDef {
	d, ok := navDefByKey(key)
	return settingsLeafDef{Key: "nav:" + key, Label: d.Label, Icon: d.Icon, Href: d.Href,
		Show: func(c settingsCan) bool { return ok && c.Nav != nil && c.Nav(key) }}
}

// tailnetLeaf: wie navLeaf, zusätzlich sichtbar für wen die Tailnet-Namen ändern darf (mayViewTailnet).
func tailnetLeaf() settingsLeafDef {
	l := navLeaf("tailnet")
	nav := l.Show
	l.Show = func(c settingsCan) bool { return nav(c) || c.ManageUsers }
	return l
}

// Serverauslastung: ein Blatt je Bereich der Seite, Sicht wie der Menüeintrag (system.load_view).
func loadServerLeaf() settingsLeafDef {
	l := navLeaf("serverload")
	l.Label = "Server"
	return l
}

func loadLeaf(name, label, icon string) settingsLeafDef {
	return pageLeaf("load-"+name, label, icon, "/admin/auslastung/"+name,
		func(c settingsCan) bool { return c.Nav != nil && c.Nav("serverload") })
}

func canManageRolesS(c settingsCan) bool { return c.ManageRoles }

// settingsGroups: die Gruppen und Blätter in Reihenfolge der Tabelle.
var settingsGroups = []settingsGroupDef{
	{"g:allgemein", "Allgemein", "ti-adjustments", []settingsLeafDef{
		coreLeaf("vorgaben", "Standards für alle", "ti-users-group"),
		coreLeaf("faelligkeiten", "Standard-Fälligkeiten", "ti-calendar-due"),
		coreLeaf("verantwortliche", "Verantwortliche aus der Infrastruktur", "ti-user-check"),
		coreLeaf("abschluss", "Abschluss-Assistent", "ti-checklist"),
		coreLeaf("easy", "Easy-Mode", "ti-wand"),
		srvLeaf("branding", "Erscheinungsbild", "ti-palette", nil),
	}},
	{"g:sicherheit", "Anmeldung & Sicherheit", "ti-lock", []settingsLeafDef{
		coreLeaf("abmelden", "Automatisch abmelden", "ti-logout"),
		srvLeaf("passwords", "Kennwortregeln", "ti-password", nil),
		srvLeaf("security", "Schlüssel", "ti-key", nil),
		pageLeaf("pki", "Zertifikate (Nextcloud)", "ti-certificate", "/core/settings/pki", func(c settingsCan) bool { return c.PKI }),
		navLeaf("two_factor"),
		navLeaf("sso"),
		navLeaf("mcp"),
		navLeaf("mcp-proposals"),
	}},
	{"g:server", "Server", "ti-server", []settingsLeafDef{
		srvLeaf("server", "Server", "ti-server", nil),
		navLeaf("security"),
		srvLeaf("database", "Datenbank", "ti-database", nil),
		srvLeaf("logging", "Protokoll", "ti-file-analytics", nil),
		srvLeaf("dr", "Ausfallschutz", "ti-shield-check", nil),
		srvLeaf("cache", "Zwischenspeicher (Valkey)", "ti-bolt", nil),
		srvLeaf("vault", "Kennwort-Tresor", "ti-lock-password", func(c settingsCan) bool { return c.Vault }),
	}},
	{"g:mail", "Mail & Benachrichtigungen", "ti-mail", []settingsLeafDef{
		srvLeaf("mail", "E-Mail", "ti-mail", nil),
		coreLeaf("push", "Push aufs Handy", "ti-bell-ringing"),
		navLeaf("messenger"),
	}},
	{"g:netzwerk", "Netzwerk & Fernzugang", "ti-network", []settingsLeafDef{
		navLeaf("network"),
		tailnetLeaf(),
		navLeaf("warp"),
		srvLeaf("vpn", "VPN", "ti-shield-lock", nil),
		srvLeaf("internet", "Internetzugang", "ti-world-check", func(c settingsCan) bool { return c.Internet }),
		srvLeaf("cloudflare", "Cloudflare-Tunnel", "ti-cloud-lock", nil),
		srvLeaf("unifi", "UniFi", "ti-router", func(c settingsCan) bool { return c.Unifi }),
		srvLeaf("omada", "Omada", "ti-access-point", func(c settingsCan) bool { return c.Omada }),
		srvLeaf("snmp", "SNMP", "ti-network", func(c settingsCan) bool { return c.SNMP }),
	}},
	{"g:anbindungen", "Anbindungen", "ti-plug-connected", []settingsLeafDef{
		srvLeaf("microsoft", "Microsoft 365", "ti-brand-windows", nil),
		pageLeaf("microsoft", "Microsoft 365: Organisation", "ti-sitemap", "/core/settings/microsoft", canManageRolesS),
		srvLeaf("nextcloud", "Nextcloud", "ti-cloud", nil),
		srvLeaf("copilot", "Copilot (KI)", "ti-brain", nil),
		srvLeaf("translate", "Übersetzung", "ti-language", nil),
		pageLeaf("grafana", "Grafana & Statistik", "ti-chart-histogram", "/core/settings/grafana", canManageRolesS),
		pageLeaf("drives", "Netzlaufwerke", "ti-server-2", "/core/settings/drives", canManageRolesS),
		srvLeaf("esppdh", "ESPPDH", "ti-cpu", nil),
		navLeaf("services-admin"),
	}},
	{"g:updates", "Updates & Sicherung", "ti-refresh", []settingsLeafDef{
		coreLeaf("updates", "PDH-Updates", "ti-download"),
		coreLeaf("betriebssystem", "Betriebssystem", "ti-cpu"),
		coreLeaf("nextcloud", "Nextcloud-Updates", "ti-cloud-download"),
		srvLeaf("system", "Update-Agent & Sicherungsordner", "ti-refresh", nil),
		navLeaf("backup"),
		navLeaf("cleanup"),
		navLeaf("attachments-cleanup"),
		navLeaf("support"),
	}},
	{"g:auslastung", "Serverauslastung", "ti-activity", []settingsLeafDef{
		loadServerLeaf(),
		loadLeaf("dienste", "Dienste", "ti-apps"),
		loadLeaf("datenbank", "Datenbank", "ti-database"),
		loadLeaf("zwischenspeicher", "Zwischenspeicher", "ti-bolt"),
		loadLeaf("nextcloud", "Nextcloud", "ti-cloud"),
		loadLeaf("warnungen", "Warnungen", "ti-bell"),
	}},
	{"g:betrieb", "Betrieb & Geräte", "ti-building-factory-2", []settingsLeafDef{
		coreLeaf("ruestzeiten", "Rüstzeiten", ""),
		coreLeaf("stillstaende", "Stillstände", ""),
		coreLeaf("zeiterfassung", "Zeiterfassung", "ti-clock"),
		coreLeaf("terminal", "Anlagenterminal", "ti-device-desktop"),
		coreLeaf("leitstand", "Leitstand: Wer führt aus?", "ti-layout-dashboard"),
		srvLeaf("faults", "Störungen (Abläufe)", "", nil),
		navLeaf("leitstaende"),
		navLeaf("terminal-slides"),
		navLeaf("kiosk"),
		navLeaf("direktlinks"),
		navLeaf("appdevices"),
		navLeaf("device-identities"),
		navLeaf("directory-sync"),
		navLeaf("printers"),
		navLeaf("labeldesign"),
		navLeaf("documents"),
		navLeaf("formfill"),
	}},
	{"g:stammdaten", "Stammdaten & Gestaltung", "ti-database", []settingsLeafDef{
		navLeaf("costcenters"),
		navLeaf("masterdata"),
		navLeaf("categories"),
		pageLeaf("fieldsets", "Feldsätze", "ti-forms", "/core/fieldsets", func(c settingsCan) bool { return c.FieldSets }),
		navLeaf("icons"),
		navLeaf("ui-catalog"),
		navLeaf("ui-layout"),
		pageLeaf("treeorder", "Verwaltungsbaum ordnen", "ti-arrows-sort", treeOrderPath, func(c settingsCan) bool { return c.TreeOrder }),
		navLeaf("saver-device"),
		navLeaf("saver-windows"),
	}},
}

// settingsLeafIndex: Blatt je Schlüssel, abgeleitet aus settingsGroups.
var settingsLeafIndex = func() map[string]settingsLeafDef {
	m := map[string]settingsLeafDef{}
	for _, g := range settingsGroups {
		for _, l := range g.Leaves {
			m[l.Key] = l
		}
	}
	return m
}()

// settingsLeafVisible: ist das Blatt für die Person sichtbar? Unbekannt = nein.
func settingsLeafVisible(key string, c settingsCan) bool {
	l, ok := settingsLeafIndex[key]
	return ok && l.Show != nil && l.Show(c)
}

// settingsAny: mindestens ein Blatt sichtbar.
func settingsAny(c settingsCan) bool {
	for _, g := range settingsGroups {
		for _, l := range g.Leaves {
			if l.Show(c) {
				return true
			}
		}
	}
	return false
}

// settingsFirstLeaf: Adresse des ersten sichtbaren Blatts in Reihenfolge des Baums ("" = keins).
func settingsFirstLeaf(c settingsCan) string {
	for _, g := range c.groups() {
		for _, l := range g.Leaves {
			if l.Show(c) {
				return l.Href
			}
		}
	}
	return ""
}

// settingsLeafFor: zu welchem Blatt gehört die Adresse? ok = die Seite gehört zum
// Einstellbaum; leaf "" = Core-Einstellungen ohne (gültigen) Abschnitt (Cockpit).
//   - /core/settings (genau): Abschnitt aus ?abschnitt=, sonst "".
//   - /admin/server-config samt Unterpfaden: Reiter aus ?tab=, leer oder unbekannt = server;
//     ausgenommen die Protokollansicht /admin/server-config/logs (nicht ok).
//   - sonst das längste Adress-Präfix der eigenen Seiten (nav:, page:) mit Grenze „/“.
func settingsLeafFor(path string, q url.Values) (leaf string, ok bool) {
	if path == "/core/settings" {
		if k := q.Get("abschnitt"); coreSectionKnown(k) {
			return "core:" + k, true
		}
		return "", true
	}
	if path == "/admin/server-config/logs" || strings.HasPrefix(path, "/admin/server-config/logs/") {
		return "", false // Protokollansicht: eigenes Recht (canViewLogs), kein Einstellbaum
	}
	if path == "/admin/server-config" || strings.HasPrefix(path, "/admin/server-config/") {
		if k := q.Get("tab"); k != "" {
			if _, known := settingsLeafIndex["srv:"+k]; known {
				return "srv:" + k, true
			}
		}
		return "srv:server", true
	}
	best := 0
	for _, g := range settingsGroups {
		for _, l := range g.Leaves {
			if !strings.HasPrefix(l.Key, "nav:") && !strings.HasPrefix(l.Key, "page:") {
				continue // core: und srv: oben
			}
			p, _, _ := strings.Cut(l.Href, "?")
			if p == "" || len(p) <= best {
				continue
			}
			if path == p || strings.HasPrefix(path, p+"/") {
				leaf, best = l.Key, len(p)
			}
		}
	}
	return leaf, leaf != ""
}

// buildSettingsTree: der Einstellbaum für die Person – Gruppen ohne sichtbares Blatt
// fallen weg, keine Zahlen, nie gekürzt. Die Wurzel führt zu den Core-Einstellungen
// ohne Abschnitt (Cockpit, F11).
func buildSettingsTree(c settingsCan, sel settingsSel, lang string) treeView {
	in := treeAssembleInput{Leaves: map[string][]treeLeaf{}, SelLeaf: sel.Leaf, LeafLimit: 1000, NoCounts: true}
	for _, g := range c.groups() {
		name := tr(lang, g.Label)
		in.Nodes = append(in.Nodes, treeFlat{ID: g.Key, Name: name, Path: name, Icon: g.Icon})
		for _, l := range g.Leaves {
			if l.Show(c) {
				in.Leaves[g.Key] = append(in.Leaves[g.Key], treeLeaf{ID: l.Key, Title: tr(lang, l.Label), URL: l.Href, Icon: settingsLeafIcon(l)})
			}
		}
	}
	label := tr(lang, "Einstellungen")
	v := treeView{Kind: "settings", Base: "/core/settings", Plural: label, ListURL: "/core/settings",
		TreeLabel: label, RootLabel: tr(lang, "Alle Einstellungen"), RootIcon: "ti-settings",
		FilterLocal: true, NoCounts: true}
	if sel.Leaf != "" && settingsLeafVisible(sel.Leaf, c) {
		v.Selected = sel.Leaf
	}
	v.Nodes, v.NoInfra, v.Total = assembleTree(in)
	return v
}

// settingsLeafIcon: Blätter, die eine Vorgangsart einstellen, tragen das Symbol der Art aus dem Register.
func settingsLeafIcon(l settingsLeafDef) string {
	switch l.Key {
	case "core:ruestzeiten":
		return recordIcon("setup")
	case "core:stillstaende":
		return recordIcon("downtime")
	case "srv:faults":
		return recordIcon("fault")
	}
	return l.Icon
}

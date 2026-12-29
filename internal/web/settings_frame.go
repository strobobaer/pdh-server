package web

import (
	"net/http"
	"net/url"
	"strings"
)

// Baum und Detail Paket 3a – Verwaltung, Aufgabe 4: Anbindung des Einstellbaums
// (settings_tree.go) an alle Einstellseiten. baseData hängt ihn im neuen Rahmen zentral an,
// sobald die Adresse zu einem Blatt passt – die Handler der Einstellseiten bleiben
// unberührt. Den Baum zeichnet frame.gohtml über BaseData.SideTree() mit der Vorlage
// widgets/work_tree.gohtml wie bei Vorgängen und Lager.

// settingsCanFor: was die Person im Einstellbaum darf – aus denselben Prüfungen wie die
// Seiten selbst (CoreSettingsPage, ServerConfigPage, PKIPage, Feldsätze, Karten der
// Abschnitte, Reiter UniFi/Omada/SNMP, navDefs).
func (h *Handler) settingsCanFor(r *http.Request, b *BaseData) settingsCan {
	c := settingsCan{
		ManageRoles:  h.coreMay(r, permManageRoles), // Unterseiten Microsoft, Grafana, Netzlaufwerke (wie ihre Schreibwege)
		CoreRoles:    h.coreMay(r, permManageRoles),
		ManageUsers:  h.coreMay(r, permManageUsers),
		ServerConfig: h.canServerConfig(r),
		PKI:          h.corePKI(r),
		FieldSets:    h.canManageFieldSets(r),
		TreeOrder:    h.coreMay(r, permTreeOrder),
		Defaults:     h.canSetDefaults(r),
		SetupEdit:    h.coreMay(r, permSetupEdit),
		DowntimeEdit: h.coreMay(r, permDowntimeEdit),
		TimeAdmin:    h.coreTimeAdmin(r),
		Unifi:        h.hasPerm(r, permUnifi), // wie unifiTabFor (Unifi.Can)
		Omada:        h.hasPerm(r, permOmada), // wie omadaTabFrom (Omada.Can)
		SNMP:         h.snmpCanManage(r),      // wie snmpTabFor (SNMP.Can)
		Vault:        h.vaultMaySee(r),        // wie vaultPanelFor (Vault.Can)
		Internet:     h.inetMay(r),            // Recht ohne Abteilungsgrenze, wie alle Wege der Seite
	}
	c.Nav = func(k string) bool {
		d, ok := navDefByKey(k)
		return ok && d.show(b)
	}
	return c
}

// coreSectionsFor: welche Abschnitte der Core-Einstellungen die Person sehen darf
// (Schlüssel → erlaubt, alle Schlüssel aus coreSectionKeys). Eine Quelle für Navigation
// (BaseData.CanCoreSettings), Einstellbaum und Seite (CoreSettingsPageData.secOK):
// coreSectionAllowed über settingsCanFor – dieselben Prüfungen wie die Schreibwege.
// Gäste, Systembenutzer (Terminal) und die Kurzsitzung am Leitstand bekommen keinen Abschnitt.
func (h *Handler) coreSectionsFor(r *http.Request, b *BaseData) map[string]bool {
	out := make(map[string]bool, len(coreSectionKeys))
	closed := !coreOpen(r) || b == nil || b.IsSystemUser
	var c settingsCan
	if !closed {
		c = h.settingsCanFor(r, b)
	}
	for _, k := range coreSectionKeys {
		out[k] = !closed && coreSectionAllowed(k, c)
	}
	return out
}

// Rechte der Core-Einstellungen, die nicht schon als Konstante bestehen.
const (
	permManageRoles = "system.manage_roles"
	permManageUsers = "system.manage_users"
)

// coreMay: firmenweiter Wert der Core-Einstellungen (Entscheidung des Anwenders 05.12.2026,
// „Nur Recht überall“). Das Recht muss ohne Abteilungsgrenze vorliegen (wie maintMayWindow;
// der Bereichsadministrator zählt mit) – ein nur in einer Abteilung vergebenes Recht öffnet
// weder Abschnitt noch Schreibweg. Nie für Gäste, Systembenutzer (Terminal) und die
// Kurzsitzung am Leitstand. Abschnitt (coreSectionsFor) und Schreibweg prüfen dasselbe.
// Nur für die Core-Einstellungen; canManageRoles bleibt für alle übrigen Seiten wie es ist.
func (h *Handler) coreMay(r *http.Request, perm string) bool {
	return coreOpen(r) && h.maintMayWindow(r, perm)
}

// coreTimeAdmin: Abschnitt „Zeiterfassung“ – dieselbe Prüfung wie TimeSettingsWeb
// (timetracking.admin überall, timeAdminEverywhere); in Tests über hasPermHook.
func (h *Handler) coreTimeAdmin(r *http.Request) bool {
	if !coreOpen(r) {
		return false
	}
	if h.hasPermHook != nil {
		return h.hasPermHook(r, permTimeAdmin)
	}
	return h.timeAdminEverywhere(r)
}

// coreOpen: angemeldete Person (kein Gast, kein Systembenutzer am Terminal) außerhalb der
// Kurzsitzung am Leitstand.
func coreOpen(r *http.Request) bool {
	u := getUser(r)
	return u != nil && u.ID != "" && !u.IsSystemUser && !isBoardVisit(r)
}

// coreNoticeMax: höchstens so viele Zeichen aus ?notice= erscheinen auf der Seite.
const coreNoticeMax = 200

// coreNotice: Hinweis aus der Adresse, gekürzt (nur als Text ausgegeben).
func coreNotice(s string) string {
	s = strings.TrimSpace(s)
	if rs := []rune(s); len(rs) > coreNoticeMax {
		return string(rs[:coreNoticeMax]) + "…"
	}
	return s
}

// CoreSection: darf die Person den Abschnitt der Core-Einstellungen öffnen? Aus baseData
// (coreSectionsFor) – Verweise in Menüband und Seitenaktionen fragen dasselbe wie die Seite.
func (b *BaseData) CoreSection(key string) bool { return b != nil && b.coreSec[key] }

// coreSectionsAny: mindestens ein Abschnitt erlaubt.
func coreSectionsAny(sec map[string]bool) bool {
	for _, on := range sec {
		if on {
			return true
		}
	}
	return false
}

// settingsLeafForCan: settingsLeafFor mit Rechten – die Reiter UniFi, Omada und SNMP sind nur
// mit ihrem Recht das gewählte Blatt; ohne Recht gilt wie in ServerConfigData.ActiveTab der
// Reiter „Server“ (Baum und Seite zeigen dasselbe).
func settingsLeafForCan(path string, q url.Values, c settingsCan) (string, bool) {
	leaf, ok := settingsLeafFor(path, q)
	if strings.HasPrefix(leaf, "srv:") && !settingsLeafVisible(leaf, c) {
		leaf = "srv:server"
	}
	return leaf, ok
}

// attachSettingsTree: Einstellbaum für die Seite (BaseData.Settings). Nur im neuen Rahmen,
// nur für angemeldete Personen (kein Gast, kein Systembenutzer am Terminal, keine
// Kurzsitzung am Leitstand), nicht eingebettet (?embed=1) und nicht für HTMX-Teilantworten.
// Eine Override-Sitzung („Anmelden zur Erledigung“) bekommt den Baum nach den Rechten der
// handelnden Person. baseData ruft die Funktion vor den Vorgangs- und Lagerseiten auf;
// attachWorkTree und attachStockTree nehmen den Einstellbaum wieder weg (nie zwei Bäume).
// Das Menüband baut baseData gleich danach.
func (h *Handler) attachSettingsTree(r *http.Request, b *BaseData) {
	if b == nil || !b.NewFrame || b.Work != nil || b.Stock != nil || b.IsSystemUser {
		return
	}
	if b.IsBoardVisit || isBoardVisit(r) { // Kurzsitzung am Leitstand: kein Einstellbaum (Ruling)
		return
	}
	if u := getUser(r); u.ID == "" || u.IsSystemUser {
		return
	}
	q := r.URL.Query()
	if q.Get("embed") == "1" || r.Header.Get("HX-Request") == "true" {
		return
	}
	if _, ok := settingsLeafFor(r.URL.Path, q); !ok {
		return
	}
	c := h.settingsCanFor(r, b)
	if !settingsAny(c) {
		return // kein einziges Blatt: kein leerer Baum
	}
	c.Order = h.companyTreeOrder(r.Context())
	leaf, _ := settingsLeafForCan(r.URL.Path, q, c)
	f := &settingsFrame{}
	if leaf != "" && settingsLeafVisible(leaf, c) { // ein Blatt ohne Recht ist keine Auswahl
		f.Sel = settingsSel{Leaf: leaf, Group: settingsGroupOf(c.groups(), leaf)}
	}
	if r.URL.Path == "/core/settings" && strings.HasPrefix(f.Sel.Leaf, "core:") {
		if k := strings.TrimPrefix(f.Sel.Leaf, "core:"); coreSectionAllowed(k, c) {
			f.Section = k
		}
	}
	if r.URL.Path == "/core/settings" && f.Section == "" && h.cockpitCan(r, b)(cockpitPermWarnings) {
		// Ohne gültigen Abschnitt zeigt die Mitte das Cockpit (cockpit.go) – nur wer mindestens
		// ein Widget sehen darf (wie cockpitAccess); sonst bleibt die Seite wie bisher. Hier statt
		// in CoreSettingsPage, weil baseData das Menüband gleich danach baut.
		f.Cockpit = true
		f.CockpitFirm = h.coreMay(r, permUIDefaults)
	} else if r.URL.Path == "/core/settings" && f.Section == "" {
		// Ruling W1: ohne Cockpit-Widget auf das erste sichtbare Blatt (auch die Wurzel des Baums
		// „Alle Einstellungen“ führt hierher) – nie stumm auf „/“. Ein unbekannter oder nicht
		// erlaubter ?abschnitt= (alte Adresse, Lesezeichen) genauso (F3): sonst stünden alle eigenen
		// Abschnitte da und „Speichern“ im Band wäre grau. Hinweis, Fehler und baum=1 gehen mit
		// (settingsFirstRedirect), eine Rückfrage (ask) nicht. Das erste Blatt ist immer ein
		// erlaubter Abschnitt oder eine andere Seite – keine Schleife.
		f.First = settingsFirstLeaf(c)
	}
	f.Form = settingsLeafHasForm(f.Sel.Leaf)
	switch r.URL.Path {
	case "/admin/server-config":
		f.CanRestart, f.CanLogs = h.restartFn != nil, h.canViewLogs(r)
	case "/core/settings":
		if f.CanCode = coreOpen(r) && h.canManageRoles(r) && h.actorIsAdmin(r); f.CanCode {
			f.AdminTools = enabledAdminTools()
		}
	}
	v := buildSettingsTree(c, f.Sel, b.Lang)
	v.View = settingsTreeView(r.URL.Path, q)
	v.BackURL = (&url.URL{Path: r.URL.Path, RawQuery: "baum=1"}).String()
	f.Tree = &v
	b.Settings = f
}

// settingsGroupOf: Gruppe eines Blatts ("" = unbekannt).
func settingsGroupOf(groups []settingsGroupDef, leaf string) string {
	for _, g := range groups {
		for _, l := range g.Leaves {
			if l.Key == leaf {
				return g.Key
			}
		}
	}
	return ""
}

// settingsTreeView: was am Handy zuerst zu sehen ist – "tree" (der Baum) oder "detail"
// (die Seite mit „Zurück“). Core-Einstellungen ohne Abfrage zeigen den Baum – außer baum
// und bereich zählt jede Angabe (abschnitt, notice, ask, err …) als Abfrage, sonst verdeckte
// der Baum z. B. die Rückfrage vor einem Update. Jede andere Einstellseite zeigt die Seite;
// ?baum=1 (Ziel von „Zurück“) immer den Baum.
func settingsTreeView(path string, q url.Values) string {
	if q.Get("baum") == "1" {
		return "tree"
	}
	if path != "/core/settings" {
		return "detail"
	}
	for k := range q {
		if k != "baum" && k != "bereich" {
			return "detail"
		}
	}
	return "tree"
}

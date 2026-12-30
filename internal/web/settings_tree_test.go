package web

import (
	"net/url"
	"sort"
	"strings"
	"testing"
)

// allSettingsLeafKeys: alle Blatt-Schlüssel in Reihenfolge der Tabelle.
func allSettingsLeafKeys() []string {
	var out []string
	for _, g := range settingsGroups {
		for _, l := range g.Leaves {
			out = append(out, l.Key)
		}
	}
	return out
}

// visibleSettingsLeaves: Gruppe → sichtbare Blätter des aufgebauten Baums.
func visibleSettingsLeaves(t *testing.T, v treeView) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, n := range v.Nodes {
		if len(n.Children) > 0 {
			t.Fatalf("Einstellbaum hat Unterknoten an %s", n.ID)
		}
		for _, l := range n.Leaves {
			out[n.ID] = append(out[n.ID], l.ID)
		}
	}
	return out
}

func TestSettingsTreeCoversAdminArea(t *testing.T) {
	want := map[string]bool{}
	skip := map[string]bool{"users": true, "orgunits": true, "orgchart": true, "cards": true, "roles": true, "core": true, "serverconfig": true}
	found := false
	for _, a := range navAreaDefs {
		if a.Key != "verwaltung" {
			continue
		}
		found = true
		for _, k := range a.Items {
			if !skip[k] {
				want["nav:"+k] = true
			}
		}
	}
	if !found {
		t.Fatal("Bereich verwaltung fehlt in navAreaDefs")
	}
	for _, g := range envGroups {
		want["srv:"+g.Key] = true
	}
	for _, k := range []string{"branding", "passwords", "vpn", "unifi", "omada", "snmp", "internet", "esppdh", "dr", "cache", "vault"} {
		want["srv:"+k] = true
	}
	if len(coreSectionKeys) != 15 {
		t.Errorf("coreSectionKeys: %d statt 15", len(coreSectionKeys))
	}
	for _, k := range coreSectionKeys {
		want["core:"+k] = true
	}
	for _, k := range []string{"pki", "microsoft", "grafana", "drives", "fieldsets", "treeorder", "load-dienste", "load-datenbank", "load-zwischenspeicher", "load-nextcloud", "load-warnungen"} {
		want["page:"+k] = true
	}

	seen := map[string]int{}
	for _, k := range allSettingsLeafKeys() {
		seen[k]++
	}
	for k, n := range seen {
		if n != 1 {
			t.Errorf("%s steht %d-mal im Baum", k, n)
		}
		if !want[k] {
			t.Errorf("%s steht im Baum, aber nicht in der Tabelle", k)
		}
	}
	var missing []string
	for k := range want {
		if seen[k] == 0 {
			missing = append(missing, k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("fehlen im Baum: %v", missing)
	}

	if len(settingsGroups) != 10 {
		t.Errorf("%d Gruppen statt 10", len(settingsGroups))
	}
	groupSeen := map[string]bool{}
	for _, g := range settingsGroups {
		if !strings.HasPrefix(g.Key, "g:") || g.Label == "" || !iconExists(g.Icon) || len(g.Leaves) == 0 {
			t.Errorf("Gruppe unvollständig: %+v", g.Key)
		}
		if groupSeen[g.Key] {
			t.Errorf("Gruppe %s doppelt", g.Key)
		}
		groupSeen[g.Key] = true
		for _, l := range g.Leaves {
			if l.Label == "" || l.Href == "" || !strings.HasPrefix(l.Href, "/") || l.Show == nil {
				t.Errorf("Blatt unvollständig: %s", l.Key)
			}
			if !iconExists(settingsLeafIcon(l)) {
				t.Errorf("Blatt %s: Symbol %q gibt es nicht", l.Key, settingsLeafIcon(l))
			}
			switch {
			case strings.HasPrefix(l.Key, "core:"):
				if l.Href != "/core/settings?abschnitt="+strings.TrimPrefix(l.Key, "core:") {
					t.Errorf("%s: Adresse %s", l.Key, l.Href)
				}
			case strings.HasPrefix(l.Key, "srv:"):
				if l.Href != "/admin/server-config?tab="+strings.TrimPrefix(l.Key, "srv:") {
					t.Errorf("%s: Adresse %s", l.Key, l.Href)
				}
			case strings.HasPrefix(l.Key, "nav:"):
				d, ok := navDefByKey(strings.TrimPrefix(l.Key, "nav:"))
				if !ok || d.Href != l.Href || d.Icon != l.Icon {
					t.Errorf("%s: Adresse/Symbol nicht aus navDefs (%s %s)", l.Key, l.Href, l.Icon)
				}
			}
		}
	}
	// Feste Adressen der eigenen Seiten (Tabelle)
	for k, href := range map[string]string{"page:pki": "/core/settings/pki", "page:microsoft": "/core/settings/microsoft",
		"page:grafana": "/core/settings/grafana", "page:drives": "/core/settings/drives", "page:fieldsets": "/core/fieldsets"} {
		if l, ok := settingsLeafIndex[k]; !ok || l.Href != href {
			t.Errorf("%s: Adresse %q statt %s", k, l.Href, href)
		}
	}
}

func TestSettingsLeafMatch(t *testing.T) {
	cases := []struct {
		path, query string
		leaf        string
		ok          bool
	}{
		{"/core/settings", "abschnitt=push", "core:push", true},
		{"/core/settings", "", "", true},
		{"/core/settings", "abschnitt=unsinn", "", true},
		{"/admin/server-config", "", "srv:server", true},
		{"/admin/server-config", "tab=mail", "srv:mail", true},
		{"/admin/server-config", "tab=unsinn", "srv:server", true},
		{"/admin/server-config/save", "", "srv:server", true},
		// Protokollansicht: eigenes Recht (canViewLogs), kein Einstellbaum
		{"/admin/server-config/logs", "", "", false},
		{"/admin/server-config/logs", "tab=mail", "", false},
		{"/admin/server-config/logs/rows", "", "", false},
		{"/admin/server-config/logsx", "", "srv:server", true},
		{"/core/settings/pki", "", "page:pki", true},
		{"/core/settings/kiosk-terminals", "", "nav:kiosk", true},
		{"/core/fieldsets", "", "page:fieldsets", true},
		{"/admin/dienste/123", "", "nav:services-admin", true},
		{"/admin/gestaltung/seitenaufbau", "", "nav:ui-layout", true},
		{"/admin/direktlinks", "", "nav:direktlinks", true},
		{"/admin/gestaltung", "", "nav:ui-catalog", true},
		{"/admin/backup", "", "nav:backup", true},
		{"/admin/backupx", "", "", false},
		{"/admin/server-configx", "", "", false},
		{"/tickets", "", "", false},
		{"/users", "", "", false},
		{"/admin/roles", "", "", false},
	}
	for _, c := range cases {
		q, _ := url.ParseQuery(c.query)
		leaf, ok := settingsLeafFor(c.path, q)
		if leaf != c.leaf || ok != c.ok {
			t.Errorf("%s?%s → (%q, %v), erwartet (%q, %v)", c.path, c.query, leaf, ok, c.leaf, c.ok)
		}
	}
}

func TestCoreSectionRights(t *testing.T) {
	allowed := func(c settingsCan) []string {
		var out []string
		for _, k := range coreSectionKeys {
			if coreSectionAllowed(k, c) {
				out = append(out, k)
			}
			if coreSectionAllowed(k, c) != settingsLeafVisible("core:"+k, c) {
				t.Errorf("%s: Abschnitt und Blatt widersprechen sich", k)
			}
		}
		return out
	}
	rest := []string{"faelligkeiten", "verantwortliche", "abschluss", "easy", "abmelden", "push", "updates", "betriebssystem", "nextcloud", "leitstand"}
	all := settingsCan{ManageRoles: true, CoreRoles: true, ManageUsers: true, ServerConfig: true, PKI: true, FieldSets: true,
		Defaults: true, SetupEdit: true, DowntimeEdit: true, TimeAdmin: true, Unifi: true, Omada: true, SNMP: true, Vault: true, Internet: true,
		Nav: func(string) bool { return true }}
	cases := []struct {
		name string
		c    settingsCan
		want []string
	}{
		{"nichts", settingsCan{}, nil},
		{"Defaults", settingsCan{Defaults: true}, []string{"vorgaben"}},
		{"SetupEdit", settingsCan{SetupEdit: true}, []string{"ruestzeiten"}},
		{"DowntimeEdit", settingsCan{DowntimeEdit: true}, []string{"stillstaende"}},
		{"TimeAdmin", settingsCan{TimeAdmin: true}, []string{"zeiterfassung"}},
		{"ManageUsers", settingsCan{ManageUsers: true}, []string{"terminal"}},
		{"CoreRoles", settingsCan{CoreRoles: true}, rest},
		// Rollenverwaltung nur in einer Abteilung (ManageRoles ohne CoreRoles): kein Core-Abschnitt
		{"ManageRoles ohne CoreRoles", settingsCan{ManageRoles: true}, nil},
		{"ServerConfig", settingsCan{ServerConfig: true, PKI: true, FieldSets: true, Nav: func(string) bool { return true }}, nil},
		{"alles", all, coreSectionKeys},
	}
	for _, c := range cases {
		got := allowed(c.c)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: %v, erwartet %v", c.name, got, c.want)
		}
	}
	if len(rest) != 10 {
		t.Fatalf("übrige Abschnitte: %d statt 10", len(rest))
	}
	// unbekannte Schlüssel sind nie erlaubt (fail-closed)
	for _, k := range []string{"", "unsinn", "Vorgaben", "core:push", "push "} {
		if coreSectionAllowed(k, all) {
			t.Errorf("unbekannter Abschnitt %q erlaubt", k)
		}
	}
	for _, k := range []string{"", "unsinn", "core:unsinn", "srv:unsinn", "nav:tickets", "nav:users", "page:x"} {
		if settingsLeafVisible(k, all) {
			t.Errorf("unbekanntes Blatt %q sichtbar", k)
		}
	}
}

func TestSettingsTreeRights(t *testing.T) {
	// ohne Rechte: nichts
	v := buildSettingsTree(settingsCan{}, settingsSel{}, "de")
	if len(v.Nodes) != 0 || v.Total != 0 || settingsAny(settingsCan{}) {
		t.Errorf("ohne Rechte: %d Gruppen, Total %d, settingsAny %v", len(v.Nodes), v.Total, settingsAny(settingsCan{}))
	}

	// nur ManageRoles: genau die Blätter mit diesem Recht, keine srv:-Blätter
	mr := settingsCan{ManageRoles: true, CoreRoles: true}
	got := visibleSettingsLeaves(t, buildSettingsTree(mr, settingsSel{}, "de"))
	var flat []string
	for _, g := range settingsGroups {
		flat = append(flat, got[g.Key]...)
	}
	want := []string{"core:faelligkeiten", "core:verantwortliche", "core:abschluss", "core:easy",
		"core:abmelden", "core:push", "page:microsoft", "page:grafana", "page:drives",
		"core:updates", "core:betriebssystem", "core:nextcloud", "core:leitstand"}
	if strings.Join(flat, ",") != strings.Join(want, ",") {
		t.Errorf("nur ManageRoles:\n got %v\nwant %v", flat, want)
	}
	if !settingsAny(mr) {
		t.Error("settingsAny(ManageRoles) falsch")
	}
	for _, k := range flat {
		if strings.HasPrefix(k, "srv:") || strings.HasPrefix(k, "nav:") {
			t.Errorf("nur ManageRoles zeigt %s", k)
		}
	}

	// Rollenverwaltung nur in einer Abteilung: die Unterseiten mit eigener Prüfung, kein Core-Abschnitt
	got = visibleSettingsLeaves(t, buildSettingsTree(settingsCan{ManageRoles: true}, settingsSel{}, "de"))
	flat = nil
	for _, g := range settingsGroups {
		flat = append(flat, got[g.Key]...)
	}
	if strings.Join(flat, ",") != "page:microsoft,page:grafana,page:drives" {
		t.Errorf("ManageRoles ohne CoreRoles: %v", flat)
	}

	// ServerConfig ohne Unifi/Omada/SNMP: keine dieser Reiter
	sc := settingsCan{ServerConfig: true}
	tree := visibleSettingsLeaves(t, buildSettingsTree(sc, settingsSel{}, "de"))
	var scLeaves []string
	for _, ls := range tree {
		scLeaves = append(scLeaves, ls...)
	}
	for _, k := range scLeaves {
		if !strings.HasPrefix(k, "srv:") {
			t.Errorf("nur ServerConfig zeigt %s", k)
		}
		if k == "srv:unifi" || k == "srv:omada" || k == "srv:snmp" || k == "srv:internet" {
			t.Errorf("ohne Bedingung des Reiters sichtbar: %s", k)
		}
	}
	if len(scLeaves) != 18 { // 22 Reiter der Tabelle ohne UniFi, Omada, SNMP, Internetzugang
		t.Errorf("nur ServerConfig: %d Reiter, erwartet 18: %v", len(scLeaves), scLeaves)
	}
	for _, x := range []struct {
		c   settingsCan
		key string
	}{{settingsCan{ServerConfig: true, Unifi: true}, "srv:unifi"}, {settingsCan{ServerConfig: true, Omada: true}, "srv:omada"},
		{settingsCan{ServerConfig: true, SNMP: true}, "srv:snmp"}, {settingsCan{ServerConfig: true, Internet: true}, "srv:internet"}} {
		if !settingsLeafVisible(x.key, x.c) {
			t.Errorf("%s mit Bedingung nicht sichtbar", x.key)
		}
		c := x.c
		c.ServerConfig = false
		if settingsLeafVisible(x.key, c) {
			t.Errorf("%s ohne ServerConfig sichtbar", x.key)
		}
	}

	// nur SetupEdit: genau Gruppe „Betrieb & Geräte“ mit „Rüstzeiten“
	sv := buildSettingsTree(settingsCan{SetupEdit: true}, settingsSel{}, "de")
	if len(sv.Nodes) != 1 || sv.Nodes[0].ID != "g:betrieb" || sv.Nodes[0].Name != "Betrieb & Geräte" ||
		len(sv.Nodes[0].Leaves) != 1 || sv.Nodes[0].Leaves[0].ID != "core:ruestzeiten" || sv.Nodes[0].Leaves[0].Title != "Rüstzeiten" {
		t.Errorf("nur SetupEdit: %+v", sv.Nodes)
	}
	if sv.Total != 1 {
		t.Errorf("nur SetupEdit: Total %d", sv.Total)
	}

	// nav:-Blätter nur über Nav; Nav == nil zeigt keines
	nb := settingsCan{Nav: func(k string) bool { return k == "backup" }}
	nt := visibleSettingsLeaves(t, buildSettingsTree(nb, settingsSel{}, "de"))
	if len(nt) != 1 || strings.Join(nt["g:updates"], ",") != "nav:backup" {
		t.Errorf("nur Nav(backup): %v", nt)
	}
	noNav := settingsCan{ManageRoles: true, CoreRoles: true, ManageUsers: true, ServerConfig: true, PKI: true, FieldSets: true,
		Defaults: true, SetupEdit: true, DowntimeEdit: true, TimeAdmin: true, Unifi: true, Omada: true, SNMP: true, Vault: true, Internet: true}
	for _, ls := range visibleSettingsLeaves(t, buildSettingsTree(noNav, settingsSel{}, "de")) {
		for _, k := range ls {
			if strings.HasPrefix(k, "nav:") && k != "nav:tailnet" { // Tailnet: auch für „Benutzer verwalten“ (mayViewTailnet)
				t.Errorf("Nav == nil zeigt %s", k)
			}
		}
	}

	// alles: jedes Blatt einmal, keine Kürzung
	all := noNav
	all.Nav = func(string) bool { return true }
	all.TreeOrder = true
	av := buildSettingsTree(all, settingsSel{}, "de")
	if av.Total != len(allSettingsLeafKeys()) || len(av.Nodes) != len(settingsGroups) {
		t.Errorf("alles: Total %d, Gruppen %d", av.Total, len(av.Nodes))
	}
	for _, n := range av.Nodes {
		if n.More != 0 || !n.NoCount {
			t.Errorf("Gruppe %s: More %d, NoCount %v", n.ID, n.More, n.NoCount)
		}
	}
}

func TestSettingsTreeSelection(t *testing.T) {
	c := settingsCan{ServerConfig: true}
	v := buildSettingsTree(c, settingsSel{Leaf: "srv:mail", Group: "g:mail"}, "de")
	var active []string
	for _, n := range v.Nodes {
		for _, l := range n.Leaves {
			if l.Active {
				active = append(active, l.ID)
			}
			if l.ID == "srv:mail" && (l.URL != "/admin/server-config?tab=mail" || l.Icon == "") {
				t.Errorf("Blatt srv:mail: %+v", l)
			}
		}
	}
	if strings.Join(active, ",") != "srv:mail" {
		t.Errorf("aktive Blätter: %v", active)
	}
	if v.Selected != "srv:mail" || !v.NoCounts || !v.FilterLocal || v.Kind != "settings" || v.ListURL != "/core/settings" {
		t.Errorf("treeView: Selected %q NoCounts %v FilterLocal %v Kind %q ListURL %q", v.Selected, v.NoCounts, v.FilterLocal, v.Kind, v.ListURL)
	}
	if v.RootLabel != "Alle Einstellungen" || v.RootIcon != "ti-settings" || v.TreeLabel != "Einstellungen" {
		t.Errorf("Wurzel: %q %q %q", v.RootLabel, v.RootIcon, v.TreeLabel)
	}
	// nicht sichtbares Blatt wird nicht gewählt
	h := buildSettingsTree(settingsCan{ManageRoles: true}, settingsSel{Leaf: "srv:mail"}, "de")
	if h.Selected != "" {
		t.Errorf("unsichtbares Blatt gewählt: %q", h.Selected)
	}
}

// TestSettingsTreeGroupsLiteral: Gruppen, ihre Namen und die Blätter je Gruppe in der
// Reihenfolge der bestätigten Tabelle „Einstellgruppen“ (Plan Zeilen 231–287), wörtlich.
func TestSettingsTreeGroupsLiteral(t *testing.T) {
	want := []struct {
		key, label string
		leaves     []string
	}{
		{"g:allgemein", "Allgemein", []string{"core:vorgaben", "core:faelligkeiten", "core:verantwortliche", "core:abschluss", "core:easy", "srv:branding"}},
		{"g:sicherheit", "Anmeldung & Sicherheit", []string{"core:abmelden", "srv:passwords", "srv:security", "page:pki", "nav:two_factor", "nav:sso", "nav:mcp", "nav:mcp-proposals"}},
		{"g:server", "Server", []string{"srv:server", "nav:security", "srv:database", "srv:logging", "srv:dr", "srv:cache", "srv:vault"}},
		{"g:mail", "Mail & Benachrichtigungen", []string{"srv:mail", "core:push", "nav:messenger"}},
		{"g:netzwerk", "Netzwerk & Fernzugang", []string{"nav:network", "nav:tailnet", "nav:warp", "srv:vpn", "srv:internet", "srv:cloudflare", "srv:unifi", "srv:omada", "srv:snmp"}},
		{"g:anbindungen", "Anbindungen", []string{"srv:microsoft", "page:microsoft", "srv:nextcloud", "srv:copilot", "srv:translate", "page:grafana", "page:drives", "srv:esppdh", "nav:services-admin"}},
		{"g:updates", "Updates & Sicherung", []string{"core:updates", "core:betriebssystem", "core:nextcloud", "srv:system", "nav:backup", "nav:cleanup", "nav:attachments-cleanup", "nav:support"}},
		{"g:auslastung", "Serverauslastung", []string{"nav:serverload", "page:load-dienste", "page:load-datenbank", "page:load-zwischenspeicher", "page:load-nextcloud", "page:load-warnungen"}},
		{"g:betrieb", "Betrieb & Geräte", []string{"core:ruestzeiten", "core:stillstaende", "core:zeiterfassung", "core:terminal", "core:leitstand", "srv:faults", "nav:leitstaende", "nav:terminal-slides", "nav:kiosk", "nav:direktlinks", "nav:appdevices", "nav:device-identities", "nav:directory-sync", "nav:printers", "nav:labeldesign", "nav:documents", "nav:formfill"}},
		{"g:stammdaten", "Stammdaten & Gestaltung", []string{"nav:costcenters", "nav:masterdata", "nav:categories", "page:fieldsets", "nav:icons", "nav:ui-catalog", "nav:ui-layout", "page:treeorder", "nav:saver-device", "nav:saver-windows"}},
	}
	if len(settingsGroups) != len(want) {
		t.Fatalf("%d Gruppen, erwartet %d", len(settingsGroups), len(want))
	}
	for i, w := range want {
		g := settingsGroups[i]
		var got []string
		for _, l := range g.Leaves {
			got = append(got, l.Key)
		}
		if g.Key != w.key || g.Label != w.label || strings.Join(got, ",") != strings.Join(w.leaves, ",") {
			t.Errorf("Gruppe %d:\n got %s %q %v\nwant %s %q %v", i+1, g.Key, g.Label, got, w.key, w.label, w.leaves)
		}
	}
	// Der aufgebaute Baum mit allen Rechten zeigt dieselbe Ordnung.
	all := settingsCan{ManageRoles: true, CoreRoles: true, ManageUsers: true, ServerConfig: true, PKI: true, FieldSets: true,
		Defaults: true, SetupEdit: true, DowntimeEdit: true, TimeAdmin: true, Unifi: true, Omada: true, SNMP: true, Vault: true, Internet: true, TreeOrder: true,
		Nav: func(string) bool { return true }}
	v := buildSettingsTree(all, settingsSel{}, "de")
	tree := visibleSettingsLeaves(t, v)
	for i, w := range want {
		if i >= len(v.Nodes) || v.Nodes[i].ID != w.key || v.Nodes[i].Name != w.label {
			t.Errorf("Baum Gruppe %d: erwartet %s %q", i+1, w.key, w.label)
			continue
		}
		if strings.Join(tree[w.key], ",") != strings.Join(w.leaves, ",") {
			t.Errorf("Baum %s: %v", w.key, tree[w.key])
		}
	}
}

// TestSettingsTreeSingleRightsPKIFieldSets: „nur PKI“ und „nur FieldSets“ zeigen genau ihr
// Blatt, ohne das Recht fehlt es auch bei allen übrigen Rechten.
func TestSettingsTreeSingleRightsPKIFieldSets(t *testing.T) {
	for _, x := range []struct {
		name  string
		c     settingsCan
		group string
		leaf  string
	}{
		{"nur PKI", settingsCan{PKI: true}, "g:sicherheit", "page:pki"},
		{"nur FieldSets", settingsCan{FieldSets: true}, "g:stammdaten", "page:fieldsets"},
	} {
		got := visibleSettingsLeaves(t, buildSettingsTree(x.c, settingsSel{}, "de"))
		if len(got) != 1 || strings.Join(got[x.group], ",") != x.leaf {
			t.Errorf("%s: %v, erwartet %s → %s", x.name, got, x.group, x.leaf)
		}
		if !settingsLeafVisible(x.leaf, x.c) || !settingsAny(x.c) {
			t.Errorf("%s: Blatt %s nicht sichtbar", x.name, x.leaf)
		}
	}
	// umgekehrt: alle Rechte außer PKI bzw. FieldSets → das Blatt fehlt
	all := settingsCan{ManageRoles: true, CoreRoles: true, ManageUsers: true, ServerConfig: true, PKI: true, FieldSets: true,
		Defaults: true, SetupEdit: true, DowntimeEdit: true, TimeAdmin: true, Unifi: true, Omada: true, SNMP: true, Vault: true, Internet: true,
		Nav: func(string) bool { return true }}
	noPKI, noFS := all, all
	noPKI.PKI, noFS.FieldSets = false, false
	for _, x := range []struct {
		name string
		c    settingsCan
		leaf string
	}{{"ohne PKI", noPKI, "page:pki"}, {"ohne FieldSets", noFS, "page:fieldsets"}} {
		if settingsLeafVisible(x.leaf, x.c) {
			t.Errorf("%s: %s sichtbar", x.name, x.leaf)
		}
		for _, ls := range visibleSettingsLeaves(t, buildSettingsTree(x.c, settingsSel{}, "de")) {
			for _, k := range ls {
				if k == x.leaf {
					t.Errorf("%s: %s im Baum", x.name, x.leaf)
				}
			}
		}
	}
}

func TestSettingsTreeTailnetLeaf(t *testing.T) {
	for name, c := range map[string]settingsCan{
		"nur Benutzer verwalten": {ManageUsers: true},
		"nur Netzwerk":           {Nav: func(k string) bool { return k == "tailnet" }},
		"beides":                 {ManageUsers: true, Nav: func(string) bool { return true }},
	} {
		if !tailnetLeaf().Show(c) {
			t.Errorf("%s: Blatt fehlt", name)
		}
	}
	if tailnetLeaf().Show(settingsCan{}) || tailnetLeaf().Show(settingsCan{Nav: func(string) bool { return false }}) {
		t.Error("ohne Recht sichtbar")
	}
}

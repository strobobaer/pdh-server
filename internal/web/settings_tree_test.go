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
func visibleSettingsLeaves(v treeView) map[string][]string {
	out := map[string][]string{}
	for _, n := range v.Nodes {
		if len(n.Children) > 0 {
			panic("Einstellbaum hat Unterknoten")
		}
		for _, l := range n.Leaves {
			out[n.ID] = append(out[n.ID], l.ID)
		}
	}
	return out
}

func TestSettingsTreeCoversAdminArea(t *testing.T) {
	want := map[string]bool{}
	skip := map[string]bool{"users": true, "orgunits": true, "orgchart": true, "roles": true, "core": true, "serverconfig": true}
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
	for _, k := range []string{"branding", "passwords", "vpn", "unifi", "omada", "snmp", "esppdh", "dr"} {
		want["srv:"+k] = true
	}
	if len(coreSectionKeys) != 14 {
		t.Errorf("coreSectionKeys: %d statt 14", len(coreSectionKeys))
	}
	for _, k := range coreSectionKeys {
		want["core:"+k] = true
	}
	for _, k := range []string{"pki", "microsoft", "grafana", "drives", "fieldsets"} {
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

	if len(settingsGroups) != 9 {
		t.Errorf("%d Gruppen statt 9", len(settingsGroups))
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
			if !iconExists(l.Icon) {
				t.Errorf("Blatt %s: Symbol %q gibt es nicht", l.Key, l.Icon)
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
		{"/core/settings/pki", "", "page:pki", true},
		{"/core/settings/kiosk-terminals", "", "nav:kiosk", true},
		{"/core/fieldsets", "", "page:fieldsets", true},
		{"/admin/dienste/123", "", "nav:services-admin", true},
		{"/admin/gestaltung/seitenaufbau", "", "nav:ui-layout", true},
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
	all := settingsCan{ManageRoles: true, ManageUsers: true, ServerConfig: true, PKI: true, FieldSets: true,
		Defaults: true, SetupEdit: true, DowntimeEdit: true, Unifi: true, Omada: true, SNMP: true,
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
		{"ManageUsers", settingsCan{ManageUsers: true}, []string{"terminal"}},
		{"ManageRoles", settingsCan{ManageRoles: true}, rest},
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
	mr := settingsCan{ManageRoles: true}
	got := visibleSettingsLeaves(buildSettingsTree(mr, settingsSel{}, "de"))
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

	// ServerConfig ohne Unifi/Omada/SNMP: keine dieser Reiter
	sc := settingsCan{ServerConfig: true}
	tree := visibleSettingsLeaves(buildSettingsTree(sc, settingsSel{}, "de"))
	var scLeaves []string
	for _, ls := range tree {
		scLeaves = append(scLeaves, ls...)
	}
	for _, k := range scLeaves {
		if !strings.HasPrefix(k, "srv:") {
			t.Errorf("nur ServerConfig zeigt %s", k)
		}
		if k == "srv:unifi" || k == "srv:omada" || k == "srv:snmp" {
			t.Errorf("ohne Bedingung des Reiters sichtbar: %s", k)
		}
	}
	if len(scLeaves) != 17 { // 20 Reiter der Tabelle ohne UniFi, Omada, SNMP
		t.Errorf("nur ServerConfig: %d Reiter, erwartet 17: %v", len(scLeaves), scLeaves)
	}
	for _, x := range []struct {
		c   settingsCan
		key string
	}{{settingsCan{ServerConfig: true, Unifi: true}, "srv:unifi"}, {settingsCan{ServerConfig: true, Omada: true}, "srv:omada"},
		{settingsCan{ServerConfig: true, SNMP: true}, "srv:snmp"}} {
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
	nt := visibleSettingsLeaves(buildSettingsTree(nb, settingsSel{}, "de"))
	if len(nt) != 1 || strings.Join(nt["g:updates"], ",") != "nav:backup" {
		t.Errorf("nur Nav(backup): %v", nt)
	}
	noNav := settingsCan{ManageRoles: true, ManageUsers: true, ServerConfig: true, PKI: true, FieldSets: true,
		Defaults: true, SetupEdit: true, DowntimeEdit: true, Unifi: true, Omada: true, SNMP: true}
	for _, ls := range visibleSettingsLeaves(buildSettingsTree(noNav, settingsSel{}, "de")) {
		for _, k := range ls {
			if strings.HasPrefix(k, "nav:") {
				t.Errorf("Nav == nil zeigt %s", k)
			}
		}
	}

	// alles: jedes Blatt einmal, keine Kürzung
	all := noNav
	all.Nav = func(string) bool { return true }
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

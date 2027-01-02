package web

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func settingsBand(b *BaseData, label string) []ribbonItem {
	for _, g := range settingsBandGroups(b) {
		if g.Label == label {
			return g.Items
		}
	}
	return nil
}

func settingsItem(items []ribbonItem, key string) (ribbonItem, bool) {
	for _, it := range items {
		if it.Key == key {
			return it, true
		}
	}
	return ribbonItem{}, false
}

func settingsBase(page, leaf string, form bool) *BaseData {
	return &BaseData{NewFrame: true, Lang: "de", Page: page,
		Settings: &settingsFrame{Tree: &treeView{Kind: "settings"}, Sel: settingsSel{Leaf: leaf}, Form: form}}
}

func TestSettingsBandSave(t *testing.T) {
	// Abschnitt mit Einstellformular: beide Tasten frei
	b := settingsBase("core-settings", "core:faelligkeiten", true)
	items := settingsBand(b, "Abschnitt")
	save, ok1 := settingsItem(items, "settings-save")
	reset, ok2 := settingsItem(items, "settings-reset")
	if !ok1 || !ok2 {
		t.Fatalf("Speichern/Verwerfen fehlen: %+v", items)
	}
	if !save.Primary || save.Action != "settings-save" || save.Why != "" {
		t.Errorf("Speichern: %+v", save)
	}
	if reset.Action != "settings-reset" || reset.Why != "" {
		t.Errorf("Verwerfen: %+v", reset)
	}
	// nur Aktionen: grau mit Grund
	b = settingsBase("core-settings", "core:vorgaben", false)
	for _, it := range settingsBand(b, "Abschnitt") {
		if it.Why != settingsWhyNoForm {
			t.Errorf("%s ohne Formular: Grund %q", it.Key, it.Why)
		}
	}
	// ein Reiter der Server-Einstellungen mit nur Aktionen (ESPPDH): nichts zu speichern, nicht „eigene Knöpfe“
	b = settingsBase("server-config", "srv:esppdh", false)
	for _, it := range settingsBand(b, "Abschnitt") {
		if it.Why != settingsWhyNoForm {
			t.Errorf("%s bei srv:esppdh: Grund %q", it.Key, it.Why)
		}
	}
	// eigene Seiten speichern noch über ihre Knöpfe
	for _, leaf := range []string{"nav:backup", "page:pki"} {
		b = settingsBase("backup", leaf, false)
		for _, it := range settingsBand(b, "Abschnitt") {
			if it.Why != settingsWhyOwnSave {
				t.Errorf("%s bei %s: Grund %q", it.Key, leaf, it.Why)
			}
		}
	}
	// ohne Einstellbaum: das Band der Seite, nichts davor
	for _, page := range []string{"dashboard", "ui-layout", "leitstand"} {
		b := &BaseData{NewFrame: true, Lang: "de", Page: page}
		if got, want := pageActions(b), pageActionsByPage(b); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Band weicht ab", page)
		}
		if g := settingsBandGroups(b); g != nil {
			t.Errorf("%s: Gruppen ohne Einstellbaum: %+v", page, g)
		}
	}
	// mit Einstellbaum stehen „Abschnitt“ und „Seite“ vor den Gruppen der Seite
	b = settingsBase("server-config", "srv:mail", true)
	b.Settings.CanRestart = true
	pa := pageActions(b)
	if len(pa.Band) < 2 || pa.Band[0].Label != "Abschnitt" || pa.Band[1].Label != "Seite" {
		t.Errorf("Reihenfolge: %+v", pa.Band)
	}
}

func TestSettingsLeafHasForm(t *testing.T) {
	var want []string
	for _, g := range envGroups {
		want = append(want, "srv:"+g.Key)
	}
	want = append(want, "srv:passwords", "srv:branding", "srv:dr", "srv:vpn", "srv:unifi", "srv:omada", "srv:snmp")
	for _, k := range coreSectionKeys {
		if k != "vorgaben" && k != "betriebssystem" {
			want = append(want, "core:"+k)
		}
	}
	for _, leaf := range want {
		if !settingsLeafHasForm(leaf) {
			t.Errorf("%s hat ein Einstellformular", leaf)
		}
	}
	for _, leaf := range []string{"core:vorgaben", "core:betriebssystem", "srv:esppdh", "core:unbekannt", "srv:unbekannt", "nav:backup", "page:pki", ""} {
		if settingsLeafHasForm(leaf) {
			t.Errorf("%s hat kein Einstellformular", leaf)
		}
	}
	for _, g := range settingsGroups {
		for _, l := range g.Leaves {
			if strings.HasPrefix(l.Key, "nav:") || strings.HasPrefix(l.Key, "page:") {
				if l.Key != "nav:security" && settingsLeafHasForm(l.Key) { // Security: eigenes Formular, Speichern im Band
					t.Errorf("%s ist eine eigene Seite", l.Key)
				}
			}
		}
	}
}

func TestSettingsBandServerConfig(t *testing.T) {
	b := settingsBase("server-config", "srv:mail", true)
	b.Settings.CanRestart, b.Settings.CanLogs = true, true
	page := settingsBand(b, "Seite")
	restart, ok := settingsItem(page, "settings-restart")
	if !ok || restart.Post != "/admin/server-config/restart" || restart.Why != "" || restart.Confirm != settingsRestartAsk {
		t.Errorf("Neustart: %+v", restart)
	}
	logs, ok := settingsItem(page, "settings-logs")
	if !ok || logs.Href != "/admin/server-config/logs" {
		t.Errorf("Protokoll: %+v", logs)
	}
	// die Frage ist die der Vorlage (klassischer Kopf)
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "server_config.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), settingsRestartAsk) {
		t.Error("Text der Rückfrage weicht von server_config.gohtml ab")
	}
	// ohne Neustart eingerichtet: grau mit Grund; ohne Recht kein Protokoll
	b.Settings.CanRestart, b.Settings.CanLogs = false, false
	page = settingsBand(b, "Seite")
	restart, ok = settingsItem(page, "settings-restart")
	if !ok || restart.Why != settingsWhyNoBoot || restart.Post != "" {
		t.Errorf("Neustart ohne Einrichtung: %+v", restart)
	}
	if _, ok := settingsItem(page, "settings-logs"); ok {
		t.Error("Protokoll ohne Recht")
	}
	// Core-Einstellungen: Quellcode und Verwaltungswerkzeuge nur für Administratoren
	c := settingsBase("core-settings", "core:updates", true)
	if g := settingsBand(c, "Seite"); g != nil {
		t.Errorf("ohne Recht: %+v", g)
	}
	c.Settings.CanCode = true
	c.Settings.AdminTools = []adminTool{{Label: "n8n (Automatisierung)", Icon: "ti-route", Prefix: "/n8n"}}
	page = settingsBand(c, "Seite")
	code, ok := settingsItem(page, "settings-code")
	if !ok || code.Href != "/code/" || !code.Blank {
		t.Errorf("Quellcode: %+v", code)
	}
	tool, ok := settingsItem(page, "settings-tool-n8n")
	if !ok || tool.Href != "/n8n/" || !tool.Blank || tool.Label != "n8n (Automatisierung)" {
		t.Errorf("Werkzeug: %+v", tool)
	}
}

func TestRibbonActionsSettings(t *testing.T) {
	js := uiFile(t, "pdh-frame.js")
	for _, a := range []string{"settings-save", "settings-reset"} {
		found := false
		for _, k := range ribbonActions {
			found = found || k == a
		}
		if !found {
			t.Errorf("ribbonActions kennt %q nicht", a)
		}
		if !strings.Contains(js, "'"+a+"': function") {
			t.Errorf("pdh-frame.js führt %q nicht aus", a)
		}
	}
	// die Rückfrage vor „Server neu starten“ sitzt am Formular des Bands
	if !strings.Contains(js, "dataset.ribbonConfirm") {
		t.Error("pdh-frame.js fragt bei Formularen des Bands nicht nach")
	}
}

func settingsTemplate(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r", "")
}

func TestSettingsFormMarked(t *testing.T) {
	core := settingsTemplate(t, "core_settings.gohtml")
	// jedes Einstellformular trägt das Merkmal im <form>-Tag (nur im neuen Rahmen)
	mark := regexp.MustCompile(`<form [^>\n]*\{\{if \$\.NewFrame\}\} data-settings-form="(?:[^"{]|\{\{[^}]*\}\})+"\{\{end\}\}>`)
	if n := len(mark.FindAllString(core, -1)); n != 14 { // Tailnet-Namen ziehen mit 0.82.127 auf die Seite Tailnet
		t.Errorf("core_settings.gohtml: %d markierte Formulare, erwartet 14", n)
	}
	for _, action := range []string{"/core/settings/due-dates", "/core/settings/infra-responsible", "/core/settings/setup-web",
		"/core/settings/downtime-web", "/core/settings/time-web", "/core/settings/time-factors-web", "/core/settings/easy-mode", "/core/settings/terminal", "/admin/settings",
		"/core/settings/push", "/core/settings/board-pick", "/core/settings/completion", "/core/settings/nextcloud/dir", `action="/core/settings"`} {
		re := regexp.MustCompile(`<form [^>\n]*` + regexp.QuoteMeta(strings.TrimPrefix(action, `action="`)) + `"?[^>\n]*data-settings-form=`)
		if !re.MatchString(core) {
			t.Errorf("core_settings.gohtml: Formular %s ohne Merkmal", action)
		}
	}
	// Aktionen (Prüfen, Installieren, Standards) tragen es nicht
	for _, action := range []string{"/core/settings/defaults", "/core/settings/check-update", "/core/settings/install-update", "/core/settings/nextcloud/check", "/core/settings/nextcloud/update"} {
		re := regexp.MustCompile(`<form [^>\n]*` + regexp.QuoteMeta(action) + `"[^>\n]*data-settings-form=`)
		if re.MatchString(core) {
			t.Errorf("core_settings.gohtml: Aktion %s ist als Einstellformular markiert", action)
		}
	}
	srv := settingsTemplate(t, "server_config.gohtml")
	for _, want := range []string{
		`id="sc-{{.Key}}" autocomplete="off"{{if $.NewFrame}} data-settings-form="{{.Label}}"{{end}}>`,
		`action="/admin/server-config/password-policy" autocomplete="off"{{if $.NewFrame}} data-settings-form="Passwort-Richtlinie"{{end}}>`,
		`id="th-form"{{if $.NewFrame}} data-settings-form=`,
		`id="tl-form"{{if $.NewFrame}} data-settings-form=`,
		`id="hr-form"{{if $.NewFrame}} data-settings-form=`,
		`action="/admin/branding/settings" style="margin-bottom:14px"{{if $.NewFrame}} data-settings-form="Erscheinungsbild"{{end}}>`,
		`margin-top:10px"{{if $.NewFrame}} data-settings-form="Anmelde-Hintergrund"{{end}}>`,
		`font-size:12px"{{if $.NewFrame}} data-settings-form="Startbild der App"{{end}}>`,
		`margin-top:10px" data-settings-form="Arbeitsflächen-Hintergrund">`,
	} {
		if !strings.Contains(srv, want) {
			t.Errorf("server_config.gohtml: %q fehlt", want)
		}
	}
	if n := strings.Count(srv, "data-settings-form="); n != 9 {
		t.Errorf("server_config.gohtml: %d Markierungen, erwartet 9", n)
	}
}

// Die Tabelle der alten Anker in pdh-settings.js passt zu den Karten der Core-Einstellungen.
func TestSettingsAnchorMap(t *testing.T) {
	js := uiFile(t, "pdh-settings.js")
	blk := regexp.MustCompile(`(?s)var ANCHORS = \{(.*?)\};`).FindStringSubmatch(js)
	if blk == nil {
		t.Fatal("Tabelle der Anker fehlt")
	}
	got := map[string]string{}
	for _, m := range regexp.MustCompile(`'([\w-]+)':\s*'([\w-]+)'`).FindAllStringSubmatch(blk[1], -1) {
		got[m[1]] = m[2]
	}
	want := map[string]string{"defaults": "vorgaben", "setup": "ruestzeiten", "downtime": "stillstaende", "time": "zeiterfassung", "terminal-idle": "terminal",
		"autologout": "abmelden", "push": "push", "nextcloud-updates": "nextcloud"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Anker: %v, erwartet %v", got, want)
	}
	core := settingsTemplate(t, "core_settings.gohtml")
	for id, key := range got {
		if !strings.Contains(core, `id="`+id+`"`) {
			t.Errorf("Karte #%s fehlt in core_settings.gohtml", id)
		}
		if !coreSectionKnown(key) {
			t.Errorf("#%s führt zu unbekanntem Abschnitt %q", id, key)
		}
	}
}

func TestPaletteSettings(t *testing.T) {
	hit := func(c settingsCan, q string) []paletteItem { return paletteSettings(c, "de", q, 10) }
	got := hit(settingsCan{CoreRoles: true}, "abmeld")
	if len(got) != 1 || got[0].Label != "Automatisch abmelden" || got[0].Href != "/core/settings?abschnitt=abmelden" || got[0].Kind != "page" {
		t.Errorf("abmeld: %+v", got)
	}
	// andere Rechte öffnen den Abschnitt nicht
	if got := hit(settingsCan{ManageRoles: true, ServerConfig: true}, "abmeld"); len(got) != 0 {
		t.Errorf("anderes Recht: %+v", got)
	}
	if got := hit(settingsCan{}, "abmeld"); len(got) != 0 {
		t.Errorf("ohne Recht: %+v", got)
	}
	got = hit(settingsCan{SetupEdit: true}, "rüstz")
	if len(got) != 1 || got[0].Label != "Rüstzeiten" {
		t.Errorf("nur SetupEdit: %+v", got)
	}
	if got := hit(settingsCan{CoreRoles: true}, "a"); len(got) != 0 {
		t.Errorf("ein Zeichen: %+v", got)
	}
	if got := paletteSettings(settingsCan{CoreRoles: true}, "de", "abmeld", 0); len(got) != 0 {
		t.Errorf("max 0: %+v", got)
	}
}

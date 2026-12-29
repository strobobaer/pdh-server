package web

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Aufgabe 8 (Baum und Detail Paket 3a – Verwaltung): Personen mit Einzelrechten sehen in
// den Core-Einstellungen genau ihre Abschnitte. Eine Quelle (coreSectionsFor) für Baum,
// Seite und Navigation; die Daten der übrigen Abschnitte werden weder geladen noch gezeigt.

// coreSectionMarks: ein eindeutiges Merkmal je Karte (Formularziel oder id), das weder im
// Einstellbaum noch im Menüband vorkommt.
var coreSectionMarks = map[string]string{
	"vorgaben":        `action="/core/settings/defaults"`,
	"faelligkeiten":   `action="/core/settings/due-dates"`,
	"verantwortliche": `action="/core/settings/infra-responsible"`,
	"abschluss":       `action="/core/settings/completion"`,
	"easy":            `action="/core/settings/easy-mode"`,
	"abmelden":        `action="/admin/settings"`,
	"push":            `action="/core/settings/push"`,
	"updates":         `action="/core/settings/check-update"`,
	"betriebssystem":  `id="os-update"`,
	"nextcloud":       `id="nextcloud-updates"`,
	"ruestzeiten":     `action="/core/settings/setup-web"`,
	"stillstaende":    `action="/core/settings/downtime-web"`,
	"zeiterfassung":   `action="/core/settings/time-web"`,
	"terminal":        `action="/core/settings/terminal"`,
	"leitstand":       `action="/core/settings/board-pick"`,
}

// coreRightsReq: Anfrage einer angemeldeten Person (ohne Datenbank).
func coreRightsReq(u *users.User) *http.Request {
	r := httptest.NewRequest("GET", "/core/settings", nil)
	return r.WithContext(context.WithValue(r.Context(), "user", u))
}

// coreRightsHandler: Rechte nur aus der Liste (überall).
func coreRightsHandler(perms ...string) *Handler {
	set := map[string]bool{}
	for _, p := range perms {
		set[p] = true
	}
	return &Handler{hasPermHook: func(_ *http.Request, p string) bool { return set[p] }}
}

func TestCoreSectionMarksComplete(t *testing.T) {
	if len(coreSectionMarks) != len(coreSectionKeys) {
		t.Fatalf("%d Merkmale, %d Abschnitte", len(coreSectionMarks), len(coreSectionKeys))
	}
	for _, k := range coreSectionKeys {
		if coreSectionMarks[k] == "" {
			t.Errorf("Abschnitt %q ohne Merkmal", k)
		}
	}
}

func TestCoreSectionsForSingleRights(t *testing.T) {
	u := &users.User{ID: "u-1", Role: users.Role("viewer")}
	cases := []struct {
		name     string
		perms    []string
		manUsers bool
		want     []string
	}{
		{"nur Rüstzeiten", []string{permSetupEdit}, false, []string{"ruestzeiten"}},
		{"nur Stillstände", []string{permDowntimeEdit}, false, []string{"stillstaende"}},
		{"nur Benutzer verwalten", []string{"system.manage_users"}, false, []string{"terminal"}},
		// BaseData.CanManageUsers (Recht auch nur in einer Abteilung) öffnet den Abschnitt nicht
		{"Benutzerverwaltung nur aus BaseData", nil, true, nil},
		{"nur Standards für alle", []string{permDefaults}, false, []string{"vorgaben"}},
		{"nichts davon", []string{"system.backup", "fieldsets.manage"}, false, nil},
	}
	for _, c := range cases {
		h := coreRightsHandler(c.perms...)
		got := h.coreSectionsFor(coreRightsReq(u), &BaseData{CanManageUsers: c.manUsers})
		var on []string
		for _, k := range coreSectionKeys {
			if got[k] {
				on = append(on, k)
			}
		}
		if fmt.Sprint(on) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, erwartet %v", c.name, on, c.want)
		}
		if len(got) != len(coreSectionKeys) {
			t.Errorf("%s: %d Schlüssel statt %d", c.name, len(got), len(coreSectionKeys))
		}
	}
}

// Systembenutzer (Terminal) und Gäste: kein einziger Abschnitt, auch mit allen Rechten.
func TestCoreSectionsNoSystemUserNoGuest(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	for name, u := range map[string]*users.User{
		"Systembenutzer": {ID: "u-term", Role: users.Role("terminal"), IsSystemUser: true},
		"Gast":           {FirstName: "Gast", Role: users.Role("viewer")},
	} {
		got := h.coreSectionsFor(coreRightsReq(u), &BaseData{CanManageUsers: true, IsSystemUser: u.IsSystemUser})
		for k, on := range got {
			if on {
				t.Errorf("%s: Abschnitt %q erlaubt", name, k)
			}
		}
	}
	// ohne Benutzer im Kontext (getUser liefert den Gast)
	r := httptest.NewRequest("GET", "/core/settings", nil)
	for k, on := range h.coreSectionsFor(r, &BaseData{CanManageUsers: true}) {
		if on {
			t.Errorf("ohne Anmeldung: Abschnitt %q erlaubt", k)
		}
	}
}

// Mit allen Rechten: alle Abschnitte erlaubt, und die Karte im klassischen Rahmen ist Byte
// für Byte der Golden-Fall „full“ (gleiche Datenfüllung, secOK aus coreSectionsFor).
func TestCoreSettingsAllRightsMatchGolden(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	secOK := h.coreSectionsFor(coreRightsReq(&users.User{ID: "u-all", Role: users.RoleAdmin}), &BaseData{CanManageUsers: true})
	for _, k := range coreSectionKeys {
		if !secOK[k] {
			t.Errorf("alle Rechte: Abschnitt %q nicht erlaubt", k)
		}
	}
	var full CoreSettingsPageData
	for _, c := range classicAdminCases(t)["core_settings"] {
		if c.name == "full" {
			full = c.data.(CoreSettingsPageData)
		}
	}
	full.secOK = secOK
	got := renderCoreContent(t, full)
	want, err := os.ReadFile(filepath.Join("testdata", "classic_admin_core_settings_full.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != "===== full =====\n"+got+"\n" {
		t.Errorf("alle Rechte: Inhalt weicht vom Golden-Fall ab: %s", firstDiff(w, "===== full =====\n"+got+"\n"))
	}
}

// renderCoreContent: Inhalt (ohne Rahmen) wie TestClassicAdminContentUnchanged.
func renderCoreContent(t *testing.T, d CoreSettingsPageData) string {
	t.Helper()
	c, err := loadTestTemplates(t).Clone()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.ParseFiles(filepath.Join("..", "..", "web", "templates", "core_settings.gohtml")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := c.ExecuteTemplate(&buf, "content", d); err != nil {
		t.Fatal(err)
	}
	return classicVendorRe.ReplaceAllString(strings.ReplaceAll(buf.String(), "\r\n", "\n"), "/vendor/V/")
}

// Vorlage: mit voller Datenfüllung, aber nur dem Recht „Rüstzeiten“ erscheint genau die
// Karte Rüstzeiten – keine Kachel-Karte, kein Update-Stand, keine Abteilungsliste.
func TestCoreSettingsTemplateSingleSection(t *testing.T) {
	var full CoreSettingsPageData
	for _, c := range classicAdminCases(t)["core_settings"] {
		if c.name == "full" {
			full = c.data.(CoreSettingsPageData)
		}
	}
	for _, only := range []string{"ruestzeiten", "stillstaende", "terminal", "vorgaben"} {
		for _, newFrame := range []bool{false, true} {
			d := full
			d.CanManageRoles, d.NewFrame = false, newFrame
			d.secOK = map[string]bool{only: true}
			got := renderCoreContent(t, d)
			for k, mark := range coreSectionMarks {
				if strings.Contains(got, mark) != (k == only) {
					t.Errorf("%s (neu %v): Karte %q %s", only, newFrame, k, map[bool]string{true: "fehlt", false: "darf nicht erscheinen"}[k == only])
				}
			}
			for _, no := range []string{"/core/settings/microsoft", "/admin/roles", "Installierter Commit", "Vorhandene Abteilungen", "aaaaaaa1"} {
				if strings.Contains(got, no) {
					t.Errorf("%s (neu %v): %q darf nicht erscheinen", only, newFrame, no)
				}
			}
		}
	}
	// Kachel-Karte im klassischen Rahmen nur mit „Rollen & Berechtigungen verwalten“
	d := full
	d.CanManageRoles = false
	if strings.Contains(renderCoreContent(t, d), "/core/settings/microsoft") {
		t.Error("Kachel-Karte ohne Rollenverwaltung")
	}
}

// Ein erlaubter Abschnitt, dessen Karte eine eigene Bedingung hat, die nicht erfüllt ist:
// Hinweis statt leerer Seite.
func TestCoreSettingsEmptySectionHint(t *testing.T) {
	const hint = "Für diesen Abschnitt gibt es hier nichts einzustellen."
	d := CoreSettingsPageData{Section: "ruestzeiten", secOK: map[string]bool{"ruestzeiten": true}}
	d.NewFrame = true
	if got := renderCoreContent(t, d); !strings.Contains(got, hint) {
		t.Error("Rüstzeiten ohne Karte: Hinweis fehlt")
	}
	d.CanSetupEdit = true
	if got := renderCoreContent(t, d); strings.Contains(got, hint) {
		t.Error("Rüstzeiten mit Karte: Hinweis darf nicht erscheinen")
	}
	if !d.Sec("ruestzeiten") || d.SecEmpty() {
		t.Error("SecEmpty mit sichtbarer Karte")
	}
	e := CoreSettingsPageData{secOK: map[string]bool{"betriebssystem": true}}
	if !e.SecEmpty() {
		t.Error("ohne Abschnitt, einzige Karte ohne Daten: SecEmpty falsch")
	}
}

func TestNavCoreShowsForSingleRights(t *testing.T) {
	d, ok := navDefByKey("core")
	if !ok {
		t.Fatal("Eintrag core fehlt")
	}
	if !d.show(&BaseData{CanCoreSettings: true}) {
		t.Error("core fehlt trotz CanCoreSettings")
	}
	if d.show(&BaseData{CanManageRoles: true}) {
		t.Error("core ohne CanCoreSettings sichtbar")
	}
	if d.show(&BaseData{}) {
		t.Error("core ohne Rechte sichtbar")
	}
}

func TestAreaSettingsNoDeadEnd(t *testing.T) {
	find := func(items []ribbonItem) (ribbonItem, bool) {
		for _, it := range items {
			if it.Key == "set-defaults" {
				return it, true
			}
		}
		return ribbonItem{}, false
	}
	with := &BaseData{navCan: func(p string) bool { return p == permDefaults }, CanCoreSettings: true, coreSec: map[string]bool{"vorgaben": true}}
	it, ok := find(areaSettings(with, "start"))
	if !ok || it.Href != "/core/settings?abschnitt=vorgaben" {
		t.Errorf("mit Recht: %v %q", ok, it.Href)
	}
	without := &BaseData{navCan: func(string) bool { return false }}
	if _, ok := find(areaSettings(without, "start")); ok {
		t.Error("ohne Recht: Eintrag set-defaults da")
	}
	// M1: Recht vorhanden (Navigation), aber kein Abschnitt – Systembenutzer, Kurzsitzung am
	// Leitstand oder Recht nur in einer Abteilung: kein Verweis ins Leere
	h := coreRightsHandler(permDefaults)
	bv := coreRightsReq(&users.User{ID: "u-bv", Role: users.Role("viewer")})
	bv.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	for name, r := range map[string]*http.Request{
		"Systembenutzer": coreRightsReq(&users.User{ID: "u-term", Role: users.Role("terminal"), IsSystemUser: true}),
		"Kurzsitzung":    bv,
	} {
		b := &BaseData{navCan: func(p string) bool { return p == permDefaults }, IsSystemUser: getUser(r).IsSystemUser}
		b.coreSec = h.coreSectionsFor(r, b)
		if _, ok := find(areaSettings(b, "start")); ok {
			t.Errorf("%s: Eintrag Startseite-Vorgaben ohne Abschnitt", name)
		}
		if b.Page = "dashboard"; hasAction(pageActions(b).Band, "dash-standard") {
			t.Errorf("%s: „Als Standard für alle“ ohne Abschnitt", name)
		}
	}
	// gleiche Person ohne Kurzsitzung: Eintrag da (Gegenprobe)
	r := coreRightsReq(&users.User{ID: "u-bv", Role: users.Role("viewer")})
	b := &BaseData{navCan: func(p string) bool { return p == permDefaults }}
	b.coreSec = h.coreSectionsFor(r, b)
	if _, ok := find(areaSettings(b, "start")); !ok {
		t.Error("Gegenprobe: Eintrag Startseite-Vorgaben fehlt")
	}
}

// Kurzsitzung am Leitstand (Karte am Wandbildschirm): keine Core-Einstellungen, auch mit allen
// Rechten überall (Entscheidung 05.12.2026).
func TestCoreSectionsNoBoardVisit(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	r := coreRightsReq(&users.User{ID: "u-bv", Role: users.RoleAdmin})
	r.AddCookie(&http.Cookie{Name: boardVisitCookie, Value: "1"})
	for k, on := range h.coreSectionsFor(r, &BaseData{IsBoardVisit: true}) {
		if on {
			t.Errorf("Kurzsitzung: Abschnitt %q erlaubt", k)
		}
	}
	for _, p := range []string{permManageRoles, permManageUsers, permDefaults, permSetupEdit, permDowntimeEdit} {
		if h.coreMay(r, p) {
			t.Errorf("Kurzsitzung: coreMay(%s)", p)
		}
	}
	if h.osMayAct(r) {
		t.Error("Kurzsitzung: Betriebssystem-Update erlaubt")
	}
}

// M3: ?notice= erscheint höchstens mit coreNoticeMax Zeichen.
func TestCoreNoticeCapped(t *testing.T) {
	long := strings.Repeat("ä", coreNoticeMax+50)
	if got := coreNotice(long); len([]rune(got)) != coreNoticeMax+1 || !strings.HasSuffix(got, "…") {
		t.Errorf("gekürzt: %d Zeichen", len([]rune(got)))
	}
	if got := coreNotice("  Gespeichert "); got != "Gespeichert" {
		t.Errorf("kurz: %q", got)
	}
}

// Quelltext-Wächter: keine Verweise auf /core/settings#… mehr (Anker gelten nur in der
// Seite selbst; Ziel ist ?abschnitt=…).
func TestNoCoreSettingsHashLinks(t *testing.T) {
	var bad []string
	check := func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "/core/settings#") {
			bad = append(bad, path)
		}
	}
	goFiles, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range goFiles {
		if !strings.HasSuffix(f, "_test.go") {
			check(f)
		}
	}
	root := filepath.Join("..", "..", "web", "templates")
	err = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !de.IsDir() && strings.HasSuffix(p, ".gohtml") && filepath.Base(p) != "core_settings.gohtml" {
			check(p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) > 0 {
		t.Errorf("Verweise auf /core/settings#… statt ?abschnitt=…: %v", bad)
	}
}

// Minor aus Aufgabe 7: UniFi, Omada und SNMP sind nur mit Recht das gewählte Blatt;
// ohne Recht – wie ServerConfigData.ActiveTab – der Reiter „Server“.
func TestSettingsLeafForTabRights(t *testing.T) {
	base := settingsCan{ServerConfig: true}
	for _, tab := range []string{"unifi", "omada", "snmp", "vault"} {
		q := url.Values{"tab": {tab}}
		if leaf, ok := settingsLeafForCan("/admin/server-config", q, base); !ok || leaf != "srv:server" {
			t.Errorf("%s ohne Recht: %q %v", tab, leaf, ok)
		}
		c := base
		switch tab {
		case "unifi":
			c.Unifi = true
		case "omada":
			c.Omada = true
		case "snmp":
			c.SNMP = true
		case "vault":
			c.Vault = true
		}
		if leaf, _ := settingsLeafForCan("/admin/server-config", q, c); leaf != "srv:"+tab {
			t.Errorf("%s mit Recht: %q", tab, leaf)
		}
		// Blatt und Seite entscheiden gleich
		d := ServerConfigData{Tab: tab, Groups: []envGroupView{{Key: "server"}},
			Unifi: unifiTab{Can: c.Unifi}, Omada: omadaTab{Can: c.Omada}, SNMP: snmpTab{Can: c.SNMP}, Vault: vaultPanel{Can: c.Vault}}
		if leaf, _ := settingsLeafForCan("/admin/server-config", q, c); leaf != "srv:"+d.ActiveTab() {
			t.Errorf("%s: Blatt %q, Seite %q", tab, leaf, d.ActiveTab())
		}
	}
	// übrige Adressen unverändert
	if leaf, ok := settingsLeafForCan("/core/settings", url.Values{"abschnitt": {"push"}}, base); leaf != "core:push" || !ok {
		t.Errorf("core:push: %q %v", leaf, ok)
	}
	if leaf, ok := settingsLeafForCan("/admin/server-config", url.Values{"tab": {"mail"}}, base); leaf != "srv:mail" || !ok {
		t.Errorf("srv:mail: %q %v", leaf, ok)
	}
}

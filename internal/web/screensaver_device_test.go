package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// saverDeviceTestData: Seite „Bildschirmschoner dieses Geräts“ ohne Datenbank, im neuen oder klassischen Rahmen.
func saverDeviceTestData(newFrame bool, mod func(*SaverDeviceData)) SaverDeviceData {
	d := SaverDeviceData{BaseData: frameTestData(newFrame).BaseData, Inside: true, SaverOn: true,
		Profiles: []saverDeviceOption{{ID: "p-1", Name: "Halle 2", DepartmentName: "Instandhaltung", Selected: true},
			{ID: "p-0", Name: "Allgemein", IsDefault: true}},
		Assigned: true, DeviceName: "PC Meisterbüro", CurrentName: "Halle 2"}
	d.Title, d.Page = "Bildschirmschoner dieses Geräts", "saver-device"
	if newFrame {
		d.navCan = func(string) bool { return true }
		d.Rail = buildAreas(&d.BaseData, uiAreaPrefs{})
		d.Ribbon = ribbonFor(&d.BaseData)
	}
	if mod != nil {
		mod(&d)
	}
	return d
}

func TestSaverDevicePageRenders(t *testing.T) {
	for _, nf := range []bool{false, true} {
		out := renderFrameForTest(t, "saver_device", saverDeviceTestData(nf, nil))
		for _, want := range []string{`action="/schoner/geraet"`, `hx-post="/schoner/geraet"`, `name="profile_id"`, `name="name"`,
			`value="PC Meisterbüro"`, `<option value="p-1" selected>Halle 2 · Instandhaltung</option>`, `Allgemein · Vorgabe`,
			"Gilt nur für diesen Browser auf diesem PC.", "dem Profil „Halle 2“ zugeordnet"} {
			if !strings.Contains(out, want) {
				t.Errorf("Rahmen neu=%v: %q fehlt", nf, want)
			}
		}
		if h1 := strings.Contains(out, `<h1><i class="ti ti-device-desktop"`); h1 == nf {
			t.Errorf("Rahmen neu=%v: eigene Überschrift %v (neuer Rahmen hat den Titel oben)", nf, h1)
		}
	}
	// von außen: kein Formular, nur der Hinweis
	out := renderFrameForTest(t, "saver_device", saverDeviceTestData(false, func(d *SaverDeviceData) { d.Inside = false }))
	if strings.Contains(out, `action="/schoner/geraet"`) || !strings.Contains(out, "Zuordnen nur aus dem Firmennetz.") {
		t.Error("von außen: Formular statt Hinweis")
	}
	// keine erlaubten Profile: kein Formular
	out = renderFrameForTest(t, "saver_device", saverDeviceTestData(false, func(d *SaverDeviceData) { d.Profiles = nil }))
	if strings.Contains(out, `action="/schoner/geraet"`) || !strings.Contains(out, "Für deine Abteilungen gibt es noch kein Profil.") {
		t.Error("ohne Profile: Formular statt Hinweis")
	}
	// Profil, das die Person nicht zuordnen darf: kein Formular (Umhängen braucht das Recht am bisherigen Profil),
	// keine Namen, nur der Hinweis – in beiden Rahmen
	for _, nf := range []bool{false, true} {
		out = renderFrameForTest(t, "saver_device", saverDeviceTestData(nf, func(d *SaverDeviceData) {
			d.CurrentName, d.DeviceName, d.CurrentForeign = "", "", true
			d.Profiles[0].Selected = false
		}))
		if strings.Contains(out, `action="/schoner/geraet"`) || strings.Contains(out, `name="profile_id"`) ||
			!strings.Contains(out, "einem Profil zugeordnet, das du nicht zuordnen darfst") ||
			!strings.Contains(out, "umhängen kann nur, wer dort zuordnen darf") || strings.Contains(out, "„“") {
			t.Errorf("Rahmen neu=%v, fremdes Profil: Formular statt Hinweis oder leerer Name", nf)
		}
	}
	// am Spiegel (nur lesen): Hinweis statt Formular, auch im Firmennetz
	for _, nf := range []bool{false, true} {
		out = renderFrameForTest(t, "saver_device", saverDeviceTestData(nf, func(d *SaverDeviceData) { d.Mirror = &MirrorBanner{} }))
		if strings.Contains(out, `action="/schoner/geraet"`) || !strings.Contains(out, "Dies ist der Spiegelserver (nur lesen).") {
			t.Errorf("Rahmen neu=%v, Spiegel: Formular statt Hinweis", nf)
		}
	}
	// nicht zugeordnet, Schoner aus
	out = renderFrameForTest(t, "saver_device", saverDeviceTestData(false, func(d *SaverDeviceData) {
		d.Assigned, d.DeviceName, d.CurrentName, d.SaverOn = false, "", "", false
	}))
	if !strings.Contains(out, "noch keinem Profil zugeordnet") || !strings.Contains(out, "Der Bildschirmschoner ist ausgeschaltet.") {
		t.Error("nicht zugeordnet / ausgeschaltet: Hinweis fehlt")
	}
}

// Nur Werte aus tokens.css: keine festen Farben, Abstände über --sp-*, Schriftgrößen über --fs-*.
func TestSaverDeviceTemplateTokens(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "saver_device.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if m := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(`).FindString(src); m != "" {
		t.Errorf("feste Farbe %q", m)
	}
	if m := regexp.MustCompile(`(?:gap|padding|margin|font-size|border-radius):[^;}]*\d+px`).FindString(src); m != "" {
		t.Errorf("fester Wert statt Variable: %q", m)
	}
}

// Menüband „Ansicht › Oberfläche“: Eintrag nur mit screensaver.assign; ohne Gestaltungsrecht nur dieser Eintrag.
func TestSaverDeviceRibbonAndNav(t *testing.T) {
	menu := func(can func(string) bool) []string {
		b := &BaseData{Lang: "de", Page: "dashboard", NewFrame: true, navCan: can}
		b.Rail = buildAreas(b, uiAreaPrefs{})
		var keys []string
		for _, tab := range ribbonFor(b) {
			for _, g := range tab.Groups {
				for _, it := range g.Items {
					if it.Key == "m-ui" {
						for _, m := range it.Menu {
							keys = append(keys, m.Key+"="+m.Href)
						}
					}
				}
			}
		}
		return keys
	}
	if got := strings.Join(menu(func(p string) bool { return p == permSaverAssign }), ","); got != "saver-device=/schoner/geraet" {
		t.Errorf("nur Zuordnen-Recht: %q", got)
	}
	if got := strings.Join(menu(func(p string) bool { return p == permUIDefaults }), ","); strings.Contains(got, "saver-device") || got == "" {
		t.Errorf("nur Gestaltungsrecht: %q", got)
	}
	if got := strings.Join(menu(func(string) bool { return false }), ","); got != "" {
		t.Errorf("ohne Recht: %q", got)
	}
	// klassischer Rahmen: Menüeintrag in der Gruppe Administration nur mit dem Recht
	found := false
	for _, d := range navDefs {
		if d.Key != "saver-device" {
			continue
		}
		found = true
		if d.Href != "/schoner/geraet" || d.group != "admin" || d.Page != "saver-device" {
			t.Errorf("navDefs: %+v", d)
		}
		if d.show(&BaseData{navCan: func(p string) bool { return p == permSaverAssign }}) != true ||
			d.show(&BaseData{navCan: func(string) bool { return false }}) != false {
			t.Error("navDefs: Sichtbarkeit hängt nicht am Recht")
		}
	}
	if !found {
		t.Error("navDefs ohne saver-device")
	}
}

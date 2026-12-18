package web

import (
	"strings"
	"testing"
)

// „Anzeigen auf“ (Schlüssel dev): nur bekannte Werte bleiben, fehlend = allen Geräten.
func TestWidgetDeviceSanitize(t *testing.T) {
	in := []WidgetInstance{
		{ID: "a", Type: "scan", Size: 1, Config: map[string]string{"dev": "mobile"}},
		{ID: "b", Type: "note", Size: 1, Config: map[string]string{"dev": "desktop"}},
		{ID: "c", Type: "quick_actions", Size: 2, Config: map[string]string{"dev": "<x>"}},
		{ID: "d", Type: "quick_links", Size: 1},
	}
	out, err := sanitizeWidgetsFor(startBoard, in)
	if err != nil || len(out) != 4 {
		t.Fatalf("out=%v err=%v", out, err)
	}
	for i, want := range []string{"mobile", "desktop", "", ""} {
		if got := out[i].Config["dev"]; got != want {
			t.Errorf("Widget %s: dev=%q, erwartet %q", out[i].ID, got, want)
		}
		if got := (DashboardWidgetView{WidgetInstance: out[i]}).Dev(); got != want {
			t.Errorf("Widget %s: Dev()=%q, erwartet %q", out[i].ID, got, want)
		}
	}
}

// Nur das Scannen-Widget bekommt beim Hinzufügen die Vorgabe „mobile“; alle anderen bleiben bei allen Geräten.
func TestWidgetDeviceDefaults(t *testing.T) {
	for _, d := range widgetDefs {
		want := ""
		if d.Type == "scan" {
			want = "mobile"
		}
		if d.DevDefault != want {
			t.Errorf("%s: DevDefault=%q, erwartet %q", d.Type, d.DevDefault, want)
		}
	}
}

// Die Kachel trägt data-dev, das Auswahlfeld steht in den Einstellungen, der Katalog nennt die Vorgabe;
// Kacheln ohne Wert (bestehende) bleiben ohne Attribut.
func TestWidgetDeviceRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := dashboardGridFixture(true)
	for i := range d.Widgets {
		if d.Widgets[i].ID == "d1" {
			d.Widgets[i].Config = map[string]string{"dev": "mobile"}
		}
	}
	html := renderFragment(t, tmpl, "dw-grid", d)
	if !strings.Contains(html, `data-id="d1"`) || !strings.Contains(html, `data-cfgkind=""  data-dev="mobile"`) && !strings.Contains(html, `data-dev="mobile" data-saved="1"`) {
		t.Errorf("Kachel d1 ohne data-dev=mobile")
	}
	if strings.Count(html, `data-dev="desktop" data-saved`) != 0 {
		t.Errorf("unerwartetes desktop")
	}
	if !strings.Contains(html, `data-cfg="dev"`) || !strings.Contains(html, "Nur Smartphone und Tablet") {
		t.Errorf("Auswahlfeld „Anzeigen auf“ fehlt")
	}
	if !strings.Contains(html, `data-type="scan"`) || !strings.Contains(html, `data-dev="mobile"><`) && !strings.Contains(html, `data-dev="mobile"`) {
		t.Errorf("Katalogeintrag Scannen ohne Vorgabe")
	}
	// bestehende Kachel ohne Wert: kein data-dev an der Kachel (Abwärtskompatibilität)
	if strings.Contains(html, `data-id="d2"`) {
		i := strings.Index(html, `data-id="d2"`)
		if j := strings.Index(html[i:], `data-saved`); j < 0 || strings.Contains(html[i:i+j], "data-dev") {
			t.Errorf("Kachel d2 darf kein data-dev tragen")
		}
	}
}

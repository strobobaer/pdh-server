package document

import (
	"reflect"
	"testing"

	"pdh/internal/modules/protocol"
)

const testAsset = "01939c0e-0000-7000-8000-000000000001"

// Jede Vorlage besteht die Prüfung der Art Folie, überlebt Speichern und Lesen und zeichnet sich für den Bildschirm.
func TestSlideTemplatesValid(t *testing.T) {
	for _, tp := range SlideTemplates {
		def := SlideTemplateDefinition(tp.Key, "Beispiel")
		if ps := Validate(KindSlide, def); len(ps) > 0 {
			t.Errorf("Vorlage %s: %v", tp.Key, ps)
		}
		back, err := CloneDefinition(def)
		if err != nil {
			t.Fatalf("Vorlage %s: %v", tp.Key, err)
		}
		a, _ := Fingerprint(def)
		b, _ := Fingerprint(back)
		if a != b {
			t.Errorf("Vorlage %s ändert sich beim Speichern und Lesen", tp.Key)
		}
		if sc := RenderScreen(def, map[string]string{}); len(sc.Objects) == 0 && tp.Key != "blank" {
			t.Errorf("Vorlage %s zeichnet nichts", tp.Key)
		}
		if !ValidSlideTemplate(tp.Key) {
			t.Errorf("ValidSlideTemplate(%q)", tp.Key)
		}
	}
	if ValidSlideTemplate("gibt-es-nicht") {
		t.Error("unbekannte Vorlage gilt als gültig")
	}
}

// Die Folie aus einer Textfolie besteht die Prüfung, trägt Hintergrund, Farbe und Schrift im Master und zeigt Titel und Text.
func TestSlideFromText(t *testing.T) {
	def := SlideFromText("Willkommen", "Heute geschlossen", "#102030", "#eeeeee", "serif")
	if ps := Validate(KindSlide, def); len(ps) > 0 {
		t.Fatalf("Umwandlung ungültig: %v", ps)
	}
	m := def.Masters[0]
	if m.Bg != "#102030" || m.Fg != "#eeeeee" || m.Font != "serif" {
		t.Errorf("Master: %+v", m)
	}
	sc := RenderScreen(def, nil)
	if len(sc.Objects) != 2 || sc.Objects[0].Text != "Willkommen" || sc.Objects[1].Text != "Heute geschlossen" || sc.Bg != "#102030" {
		t.Errorf("Bildschirm: %+v", sc)
	}
	if _, live := def.IsLiveSlide(); live {
		t.Error("die umgewandelte Folie darf kein Live-Objekt sein")
	}
	// Leere Angaben fallen auf die Standardwerte der Textfolie zurück.
	d2 := SlideFromText("", "", "", "", "")
	if m := d2.Masters[0]; m.Bg != "#000000" || m.Fg != "#d0d0d0" || m.Font != "system" || len(d2.Pages[0].Body) != 0 {
		t.Errorf("Standard: %+v", d2)
	}
	if ps := Validate(KindSlide, d2); len(ps) > 0 {
		t.Errorf("leere Umwandlung ungültig: %v", ps)
	}
}

// Bild (Asset oder noch keines), Firmenlogo und Uhr/Datum der Folie.
func TestSlideImageAndClock(t *testing.T) {
	def := SlideTemplateDefinition("blank", "x")
	body := func(e ...protocol.Element) Definition {
		d, _ := CloneDefinition(def)
		d.Pages[0].Body = e
		return d
	}
	ok := []protocol.Element{
		{Type: protocol.ElImage, X: 0, Y: 0, W: 50, H: 50, Asset: testAsset, Fit: "cover", Alt: "Halle"},
		{Type: protocol.ElImage, X: 0, Y: 0, W: 50, H: 50}, // noch kein Bild gewählt
		{Type: protocol.ElImage, X: 0, Y: 0, W: 50, H: 50, Field: "logo"},
		{Type: protocol.ElClock, X: 0, Y: 0, W: 80, H: 20, Field: "time"},
	}
	for i, e := range ok {
		if ps := Validate(KindSlide, body(e)); len(ps) > 0 {
			t.Errorf("Objekt %d sollte gelten: %v", i, ps)
		}
	}
	bad := []protocol.Element{
		{Type: protocol.ElImage, X: 0, Y: 0, W: 50, H: 50, Asset: testAsset, Field: "logo"},
		{Type: protocol.ElImage, X: 0, Y: 0, W: 50, H: 50, Asset: "kein-uuid"},
		{Type: protocol.ElImage, X: 0, Y: 0, W: 50, H: 50, Field: "unbekannt"},
		{Type: protocol.ElClock, X: 0, Y: 0, W: 80, H: 20, Field: "mondphase"},
		{Type: protocol.ElClock, X: 0, Y: 0, W: 80, H: 20},
	}
	for i, e := range bad {
		if ps := Validate(KindSlide, body(e)); len(ps) == 0 {
			t.Errorf("Objekt %d sollte abgelehnt werden", i)
		}
	}
	// Bild-Assets gibt es nur auf Bildschirm-Arten; ein Etikett mit Asset und ohne Katalogbild bleibt abgelehnt.
	sc := RenderScreen(body(ok[0], ok[3]), nil)
	if len(sc.Objects) != 2 || sc.Objects[0].Type != "image" || sc.Objects[0].Asset != testAsset || sc.Objects[0].Fit != "cover" ||
		sc.Objects[1].Type != "clock" || sc.Objects[1].Format != "time" {
		t.Errorf("Bildschirm: %+v", sc.Objects)
	}
	for _, f := range ClockFormats {
		if ps := Validate(KindSlide, body(protocol.Element{Type: protocol.ElClock, X: 0, Y: 0, W: 80, H: 20, Field: f})); len(ps) > 0 {
			t.Errorf("Format %s: %v", f, ps)
		}
	}
}

func TestDefinitionAssetIDsAndRemap(t *testing.T) {
	other := "01939c0e-0000-7000-8000-000000000002"
	d := SlideTemplateDefinition("blank", "x")
	d.Masters[0].BgAsset = testAsset
	d.Pages[0].Body = []protocol.Element{
		{Type: protocol.ElImage, X: 0, Y: 0, W: 10, H: 10, Asset: testAsset},
		{Type: protocol.ElImage, X: 0, Y: 0, W: 10, H: 10, Asset: other},
		{Type: protocol.ElText, X: 0, Y: 0, W: 10, H: 10, Text: "x"},
	}
	if got := d.AssetIDs(); !reflect.DeepEqual(got, []string{testAsset, other}) {
		t.Fatalf("AssetIDs = %v", got)
	}
	d.RemapAssets(map[string]string{testAsset: "01939c0e-0000-7000-8000-0000000000aa"})
	if d.Masters[0].BgAsset != "01939c0e-0000-7000-8000-0000000000aa" || d.Pages[0].Body[0].Asset != "01939c0e-0000-7000-8000-0000000000aa" || d.Pages[0].Body[1].Asset != other {
		t.Errorf("RemapAssets: %+v", d)
	}
}

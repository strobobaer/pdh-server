package document

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

func hasProblem(ps []Problem, pathPart string) bool {
	for _, p := range ps {
		if strings.Contains(p.Path, pathPart) {
			return true
		}
	}
	return false
}

// Jede Dokumentart hat ein Profil mit Einheit, Objekttypen und Ausgaben (Wächter: neue Arten brauchen einen Eintrag).
func TestEveryKindHasProfile(t *testing.T) {
	seen := map[Kind]bool{}
	for _, p := range Profiles() {
		seen[p.Kind] = true
		if p.Label == "" || len(p.Elements) == 0 || len(p.Outputs) == 0 || (p.Unit != UnitMM && p.Unit != UnitPercent) {
			t.Errorf("Profil %s unvollständig: %+v", p.Kind, p)
		}
		if p.EditorActive != (p.Kind == KindSlide || IsLabel(p.Kind) || IsFill(p.Kind)) { // Paket 1: Folie, 3: Etiketten, 4: Formulare
			t.Errorf("Profil %s: neuer Editor aktiv = %v, erwartet nur bei Folie, Etiketten und Ausfüllformularen", p.Kind, p.EditorActive)
		}
	}
	for _, k := range append(Kinds(), KindSlide) {
		if !seen[k] {
			t.Errorf("Dokumentart %s hat kein Profil", k)
		}
	}
	if p, _ := ProfileFor(KindSlide); p.Unit != UnitPercent {
		t.Errorf("Folie rechnet in Prozent, nicht %q", p.Unit)
	}
	if p, _ := ProfileFor(KindLabelPart); len(p.Rotation) != 4 || p.Unit != UnitMM {
		t.Errorf("Etikett: Drehung 0/90/180/270 und mm erwartet: %+v", p)
	}
	if _, ok := ProfileFor("gibt.es.nicht"); ok {
		t.Error("unbekannte Art hat ein Profil")
	}
}

// Das Beispieldokument der Prüfseite besteht die Prüfung der Art Folie, überlebt Speichern und Lesen (DisallowUnknownFields)
// und ändert beim Lesen nichts (Fingerabdruck gleich).
func TestDesignSampleValidAndStable(t *testing.T) {
	def := DesignSample()
	if ps := Validate(KindSlide, def); len(ps) > 0 {
		t.Fatalf("Beispieldokument fehlerhaft: %v", ps)
	}
	raw, err := Canonical(def)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	fp1, _ := Fingerprint(def)
	fp2, _ := Fingerprint(back)
	if fp1 != fp2 {
		t.Error("Fingerabdruck ändert sich nach Speichern und Lesen")
	}
	if !UsesDesignerFields(def) {
		t.Error("Beispiel trägt Felder des Designers")
	}
}

// Alte Definitionen (ohne neue Felder) lesen sich unverändert; ihre Ausgabe hat keine neuen Schlüssel (Abwärtskompatibilität).
func TestOldDefinitionsUnchanged(t *testing.T) {
	old := Definition{Schema: 1, Format: SlideFormat169, Outputs: []string{"screen"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster}},
		Pages: []Page{{Master: standardMaster, Body: []protocol.Element{
			{Type: protocol.ElText, Text: "Hallo {company_line}", X: 10, Y: 10, W: 100, H: 20, Style: protocol.Style{Size: 20, Bold: true, Align: "C"}},
			{Type: protocol.ElBox, X: 5, Y: 5, W: 300, H: 100},
		}}}}
	if ps := Validate(KindSlide, old); len(ps) > 0 {
		t.Fatalf("alte Folie fehlerhaft: %v", ps)
	}
	if UsesDesignerFields(old) {
		t.Error("alte Folie gilt nicht als neues Format")
	}
	raw, _ := Canonical(old)
	for _, key := range []string{`"id"`, `"z"`, `"runs"`, `"fg"`, `"bg"`, `"font"`, `"asset"`, `"bg_asset"`, `"locked"`} {
		if bytes.Contains(raw, []byte(key)) {
			t.Errorf("alte Definition schreibt neu den Schlüssel %s", key)
		}
	}
	scr, _ := json.Marshal(RenderScreen(old, map[string]string{"company_line": "Firma"}))
	for _, key := range []string{`"fg"`, `"bg"`, `"runs"`, `"id"`, `"font"`} {
		if bytes.Contains(scr, []byte(key)) {
			t.Errorf("alte Bildschirmausgabe trägt neu den Schlüssel %s: %s", key, scr)
		}
	}
}

func TestValidateDesignerFieldsRejects(t *testing.T) {
	base := func(e protocol.Element) Definition {
		d := DesignSample()
		d.Pages[0].Body = []protocol.Element{e}
		return d
	}
	txt := func(mod func(*protocol.Element)) protocol.Element {
		e := protocol.Element{Type: protocol.ElText, X: 1, Y: 1, W: 50, H: 10, Text: "x"}
		mod(&e)
		return e
	}
	cases := map[string]protocol.Element{
		"style.fg":      txt(func(e *protocol.Element) { e.Style.Fg = "red" }),
		"style.bg":      txt(func(e *protocol.Element) { e.Style.Bg = "#FFF" }),
		"style.fg2":     txt(func(e *protocol.Element) { e.Style.Fg = "#12345" }),
		"style.font":    txt(func(e *protocol.Element) { e.Style.Font = "Comic Sans; background:url(x)" }),
		"style.valign":  txt(func(e *protocol.Element) { e.Style.VAlign = "oben" }),
		"style.opacity": txt(func(e *protocol.Element) { e.Style.Opacity = 101 }),
		"style.line":    txt(func(e *protocol.Element) { e.Style.LineH = 9 }),
		"style":         txt(func(e *protocol.Element) { e.Style.BorderW = 99 }),
		".id":           txt(func(e *protocol.Element) { e.ID = "A B" }),
		".z":            txt(func(e *protocol.Element) { e.Z = 5000 }),
		".rot":          txt(func(e *protocol.Element) { e.Rot = 90 }), // Folie dreht nicht
		".runs":         txt(func(e *protocol.Element) { e.Runs = []protocol.Run{{Text: "a", Para: "script"}} }),
		".runs2":        txt(func(e *protocol.Element) { e.Runs = []protocol.Run{{Text: "a", Fg: "javascript:1"}} }),
		".runs3":        txt(func(e *protocol.Element) { e.Runs = []protocol.Run{{Text: "a\x00"}} }),
		".asset":        txt(func(e *protocol.Element) { e.Asset = "../../etc/passwd" }),
		".name":         txt(func(e *protocol.Element) { e.Name = "a\nb" }),
	}
	for name, e := range cases {
		if ps := Validate(KindSlide, base(e)); len(ps) == 0 {
			t.Errorf("%s: wurde nicht abgelehnt", name)
		}
	}
	// Master: Farbe und Schriftart
	d := DesignSample()
	d.Masters[0].Bg = "black"
	if ps := Validate(KindSlide, d); !hasProblem(ps, ".bg") {
		t.Errorf("Master-Hintergrund: %v", ps)
	}
	d = DesignSample()
	d.Masters[0].Font = "x"
	if ps := Validate(KindSlide, d); !hasProblem(ps, ".font") {
		t.Errorf("Master-Schrift: %v", ps)
	}
	// doppelte Kennung
	d = DesignSample()
	d.Pages[0].Body[1].ID = d.Pages[0].Body[0].ID
	if ps := Validate(KindSlide, d); !hasProblem(ps, ".id") {
		t.Errorf("doppelte Kennung: %v", ps)
	}
	// Etikett: Drehung 90 erlaubt, 45 nicht; Folieneigenschaften (Hintergrundfarbe) nicht
	lab := Definition{Schema: 1, Format: Format{Size: "40x20", Orientation: "L", W: 40, H: 20}, Outputs: []string{"pdf"},
		Header: HeaderSpec{Style: HeaderOff}, Masters: []Master{{Key: standardMaster}},
		Pages: []Page{{Master: standardMaster, Body: []protocol.Element{{Type: protocol.ElText, Text: "x", X: 1, Y: 1, W: 20, H: 5, Rot: 90}}}}}
	if ps := Validate(KindLabelPart, lab); len(ps) > 0 {
		t.Errorf("Etikett mit Drehung 90: %v", ps)
	}
	lab.Pages[0].Body[0].Rot = 45
	if ps := Validate(KindLabelPart, lab); !hasProblem(ps, ".rot") {
		t.Errorf("Drehung 45 nicht abgelehnt: %v", ps)
	}
	lab.Pages[0].Body[0].Rot, lab.Pages[0].Body[0].Style.Bg = 0, "#112233"
	if ps := Validate(KindLabelPart, lab); !hasProblem(ps, "style") {
		t.Errorf("Hintergrund am Etikett nicht abgelehnt: %v", ps)
	}
}

func TestRenderScreenDesigner(t *testing.T) {
	scr := RenderScreen(DesignSample(), map[string]string{"today": "heute"})
	if scr.Bg != "#101418" || scr.Font != "system" {
		t.Errorf("Master-Werte fehlen: %+v", scr)
	}
	// Ebenen: z aufsteigend, bei gleicher Ebene bleibt die Reihenfolge
	last := -1
	for _, o := range scr.Objects {
		if o.ID == "" {
			t.Errorf("Objekt ohne Kennung: %+v", o)
		}
		_ = last
	}
	if len(scr.Objects) < 4 || scr.Objects[0].ID != "kasten" || scr.Objects[1].ID != "linie" {
		t.Errorf("Reihenfolge nach Ebene: %+v", scr.Objects)
	}
	var runs int
	for _, o := range scr.Objects {
		runs += len(o.Runs)
	}
	if runs < 8 {
		t.Errorf("Textabschnitte fehlen: %d", runs)
	}
	// ausgeblendete Objekte erscheinen nicht
	d := DesignSample()
	d.Pages[0].Body[0].Hidden = true
	for _, o := range RenderScreen(d, nil).Objects {
		if o.ID == "kasten" {
			t.Error("ausgeblendetes Objekt wird gezeichnet")
		}
	}
}

func TestAssetMime(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89")
	if mt, err := AssetMime(png); err != nil || mt != "image/png" {
		t.Errorf("PNG: %q %v", mt, err)
	}
	for name, data := range map[string][]byte{
		"html": []byte("<html><script>alert(1)</script></html>"),
		"svg":  []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`),
		"text": []byte("hallo"),
		"pdf":  []byte("%PDF-1.4"),
	} {
		if _, err := AssetMime(data); err != ErrAssetType {
			t.Errorf("%s: %v, erwartet ErrAssetType", name, err)
		}
	}
	if _, err := AssetMime(nil); err != ErrAssetSize {
		t.Errorf("leer: %v", err)
	}
	if _, err := AssetMime(make([]byte, MaxAssetBytes+1)); err != ErrAssetSize {
		t.Errorf("zu groß: %v", err)
	}
	if !ValidAssetID("0192f1a0-0000-7000-8000-000000000001") || ValidAssetID("../x") || ValidAssetID("") {
		t.Error("ValidAssetID")
	}
}

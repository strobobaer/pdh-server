package document

import (
	"encoding/json"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

// Datenobjekte frei gestalteter Folien (Paket 2, 0.82.350): Live-Objekt, Messwert und QR-Code.

const (
	testMeter = "01939c0e-0000-7000-8000-0000000000a1"
	testInfra = "01939c0e-0000-7000-8000-0000000000a2"
)

func dataSlide(e ...protocol.Element) Definition {
	d, _ := CloneDefinition(SlideTemplateDefinition("blank", "x"))
	d.Pages[0].Body = e
	return d
}

func problems(d Definition) string {
	var out []string
	for _, p := range Validate(KindSlide, d) {
		out = append(out, p.Text)
	}
	return strings.Join(out, "; ")
}

func TestSlideLiveObjectNeedsIDAndKnownKind(t *testing.T) {
	ok := protocol.Element{Type: protocol.ElLive, ID: "vorgang", X: 10, Y: 20, W: 150, H: 100,
		Live: &protocol.Live{Kind: "vorgaenge", ShowFaults: true, ShowTickets: true}}
	if p := problems(dataSlide(ok)); p != "" {
		t.Fatalf("Live-Objekt sollte gelten: %s", p)
	}
	// mit Kennung ist es ein Objekt einer freien Folie, keine Datenfolie über die ganze Fläche
	if _, live := dataSlide(ok).IsLiveSlide(); live {
		t.Error("Live-Objekt mit Kennung darf die Folie nicht zur Datenfolie machen")
	}
	noID := ok
	noID.ID = ""
	if _, live := dataSlide(noID).IsLiveSlide(); !live {
		t.Error("Live-Objekt ohne Kennung bleibt die Datenfolie der alten Art (Paket 1 bleibt kompatibel)")
	}
	for name, mut := range map[string]func(*protocol.Element){
		"Grafana":    func(e *protocol.Element) { e.Live = &protocol.Live{Kind: "grafana", URL: "/grafana/d/x"} },
		"Website":    func(e *protocol.Element) { e.Live = &protocol.Live{Kind: "website", URL: "https://example.org"} },
		"Bildfolie":  func(e *protocol.Element) { e.Live = &protocol.Live{Kind: "image"} },
		"unbekannt":  func(e *protocol.Element) { e.Live = &protocol.Live{Kind: "gibt-es-nicht"} },
		"ohne Daten": func(e *protocol.Element) { e.Live = nil },
	} {
		e := ok
		mut(&e)
		if p := problems(dataSlide(e)); p == "" {
			t.Errorf("%s: sollte abgelehnt werden", name)
		}
	}
}

func TestSlideDataObjectLimit(t *testing.T) {
	var els []protocol.Element
	for i := 0; i <= MaxDataObjects; i++ {
		els = append(els, protocol.Element{Type: protocol.ElValue, ID: "w" + string(rune('a'+i)), X: 0, Y: float64(i), W: 20, H: 5,
			Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: testMeter}})
	}
	if p := problems(dataSlide(els[:MaxDataObjects]...)); p != "" {
		t.Errorf("%d Datenobjekte sollten gelten: %s", MaxDataObjects, p)
	}
	if p := problems(dataSlide(els...)); p == "" {
		t.Errorf("mehr als %d Datenobjekte sollten abgelehnt werden", MaxDataObjects)
	}
}

func TestSlideValueSpec(t *testing.T) {
	warn, crit := 70.0, 90.0
	base := protocol.Element{Type: protocol.ElValue, ID: "wert", X: 0, Y: 0, W: 60, H: 40,
		Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeasure, Ref: testInfra, Field: testMeter, Decimals: 2, Warn: &warn, Crit: &crit, Dir: "above", StaleMin: 30}}
	if p := problems(dataSlide(base)); p != "" {
		t.Fatalf("Messwert sollte gelten: %s", p)
	}
	nan := 0.0
	nan = nan / nan
	for name, v := range map[string]protocol.ValueSpec{
		"Quelle unbekannt": {Src: "x", Ref: testMeter},
		"Kennung kaputt":   {Src: protocol.ValueSrcMeter, Ref: "kein-uuid"},
		"Kennung fehlt":    {Src: protocol.ValueSrcMeter},
		"Messgröße fehlt":  {Src: protocol.ValueSrcMeasure, Ref: testInfra},
		"Stellen":          {Src: protocol.ValueSrcMeter, Ref: testMeter, Decimals: 9},
		"Richtung":         {Src: protocol.ValueSrcMeter, Ref: testMeter, Dir: "seitwärts"},
		"Schwelle NaN":     {Src: protocol.ValueSrcMeter, Ref: testMeter, Warn: &nan},
		"Alter":            {Src: protocol.ValueSrcMeter, Ref: testMeter, StaleMin: 99999},
		"Beschriftung":     {Src: protocol.ValueSrcMeter, Ref: testMeter, Label: strings.Repeat("x", 200)},
	} {
		e := base
		spec := v
		e.Value = &spec
		if p := problems(dataSlide(e)); p == "" {
			t.Errorf("%s: sollte abgelehnt werden", name)
		}
	}
}

func TestSlideQR(t *testing.T) {
	ok := protocol.Element{Type: protocol.ElQR, ID: "qr", X: 0, Y: 0, W: 50, H: 50, Text: "https://example.org/info"}
	if p := problems(dataSlide(ok)); p != "" {
		t.Fatalf("QR sollte gelten: %s", p)
	}
	for name, txt := range map[string]string{"leer": "", "zu lang": strings.Repeat("a", MaxQRText+1)} {
		e := ok
		e.Text = txt
		if p := problems(dataSlide(e)); p == "" {
			t.Errorf("QR %s: sollte abgelehnt werden", name)
		}
	}
	sc := RenderScreen(dataSlide(ok), nil)
	if len(sc.Objects) != 1 {
		t.Fatalf("Bildschirm: %+v", sc.Objects)
	}
	o := sc.Objects[0]
	if o.Type != "qr" || o.QR == nil || o.QR.N < 21 || len(o.QR.Bits) != o.QR.N*o.QR.N || strings.Trim(o.QR.Bits, "01") != "" || o.Text != "" {
		t.Errorf("QR-Objekt: %+v", o)
	}
	// Platzhalter im Text werden eingesetzt
	e := ok
	e.Text = "{today}"
	a := RenderScreen(dataSlide(e), map[string]string{"today": "1"}).Objects[0].QR
	b := RenderScreen(dataSlide(e), map[string]string{"today": "2"}).Objects[0].QR
	if a == nil || b == nil || a.Bits == b.Bits {
		t.Error("der QR-Code muss den eingesetzten Platzhalter enthalten")
	}
}

func TestSlideDataObjectsRender(t *testing.T) {
	live := protocol.Element{Type: protocol.ElLive, ID: "a", X: 0, Y: 0, W: 100, H: 80, Live: &protocol.Live{Kind: "tasks", TaskRange: "week"}}
	val := protocol.Element{Type: protocol.ElValue, ID: "b", X: 110, Y: 0, W: 50, H: 30, Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: testMeter, Label: "Leistung {today}"}}
	hidden := protocol.Element{Type: protocol.ElValue, ID: "c", X: 0, Y: 100, W: 50, H: 30, Hidden: true, Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: testMeter}}
	d := dataSlide(live, val, hidden)
	objs := d.DataObjects()
	if len(objs) != 2 || objs[0].OID != "a" || objs[0].Live == nil || objs[1].OID != "b" || objs[1].Value == nil {
		t.Fatalf("DataObjects: %+v", objs)
	}
	sc := RenderScreen(d, map[string]string{"today": "22.12."})
	if len(sc.Objects) != 2 || sc.Objects[0].Type != "live" || sc.Objects[0].LiveKind != "tasks" ||
		sc.Objects[1].Type != "value" || sc.Objects[1].Label != "Leistung 22.12." {
		t.Errorf("Bildschirm: %+v", sc.Objects)
	}
	// Die Quelle steht nie im Dokument des Bildschirms: Kennungen und Schwellen bleiben auf dem Server
	b, _ := screenJSONForTest(sc)
	if strings.Contains(b, testMeter) {
		t.Error("die Quelle eines Messwerts darf nicht in der Bildschirmfassung stehen")
	}
}

func TestSlideDataNotInMasters(t *testing.T) {
	d := dataSlide()
	d.Masters[0].Header = []protocol.Element{{Type: protocol.ElValue, ID: "k", X: 0, Y: 0, W: 20, H: 5, Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: testMeter}}}
	if p := problems(d); p == "" {
		t.Error("Datenobjekte im Kopf des Masters sollten abgelehnt werden")
	}
}

func TestSlideNewTemplatesCarryData(t *testing.T) {
	want := map[string]bool{"faults_tickets": true, "stats_pair": true, "plan_tasks": true, "board": true, "info_qr": true}
	for _, tp := range SlideTemplates {
		delete(want, tp.Key)
	}
	if len(want) != 0 {
		t.Errorf("Vorlagen fehlen: %v", want)
	}
	if n := len(SlideTemplateDefinition("faults_tickets", "x").DataObjects()); n != 1 {
		t.Errorf("faults_tickets: %d Datenobjekte, erwartet 1", n)
	}
	if n := len(SlideTemplateDefinition("info_qr", "x").DataObjects()); n != 0 {
		t.Errorf("info_qr hat keine Datenobjekte im Sinn der Rechte (QR zeigt nur Text): %d", n)
	}
}

func screenJSONForTest(sc ScreenDoc) (string, error) {
	b, err := json.Marshal(sc)
	return string(b), err
}

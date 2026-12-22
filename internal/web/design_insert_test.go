package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/document"
)

func insertTestFields() []insertField {
	return []insertField{{Key: "infra", Label: "Anlage"}, {Key: "today", Label: "Heutiges Datum"}, {Key: "qr", Label: "QR"}, {Key: "logo", Label: "Logo"}}
}

func TestValidateInsertProposal(t *testing.T) {
	f := insertTestFields()
	types := []string{"text", "field", "line", "box", "barcode"}
	good := `Hier ist der Vorschlag: {"summary":"Kopf","items":[
	  {"type":"text","text":"Anlage: {infra}"},{"type":"field","field":"today","text":"Datum"},{"type":"line"},{"type":"box"},{"type":"barcode","field":"infra"}]} Viel Erfolg.`
	p, err := validateInsertProposal(good, f, types, true)
	if err != nil || len(p.Items) != 5 || p.Dropped != 0 || p.Summary != "Kopf" {
		t.Fatalf("gültiger Vorschlag: %+v, %v", p, err)
	}

	// Fremdes fliegt raus und wird gezählt: unbekannte Art, fremder Schlüssel, fremder Platzhalter, HTML, Skript, Adresse als Feld.
	bad := `{"summary":"<b>x</b>","items":[
	  {"type":"script","text":"alert(1)"},
	  {"type":"image","field":"infra"},
	  {"type":"text","text":"Passwort {password}"},
	  {"type":"text","text":"{infra} {geheim}"},
	  {"type":"field","field":"users.password_hash"},
	  {"type":"barcode","field":"qr"},
	  {"type":"barcode","field":"logo"},
	  {"type":"text","text":"<img src=x onerror=alert(1)> {infra}"},
	  {"type":"text","text":"   "},
	  {"type":"field"},
	  {"type":"line"}]}`
	p, err = validateInsertProposal(bad, f, types, true)
	if err != nil {
		t.Fatal(err)
	}
	// übrig bleiben: der Text mit gesäuberter HTML-Klammer (nur Klammern fallen weg, kein Tag) und die Linie
	if len(p.Items) != 2 || p.Items[1].Type != "line" || p.Dropped != 9 {
		t.Fatalf("übrig: %+v", p)
	}
	if strings.ContainsAny(p.Items[0].Text, "<>") || strings.ContainsAny(p.Summary, "<>") {
		t.Fatalf("spitze Klammern übrig: %+v", p)
	}

	// Etikett: kein Platzhalter im Freitext.
	p, err = validateInsertProposal(`{"items":[{"type":"text","text":"Hallo {infra}"},{"type":"text","text":"Hallo"}]}`, f, types, false)
	if err != nil || len(p.Items) != 1 || p.Items[0].Text != "Hallo" {
		t.Fatalf("Etikett: %+v, %v", p, err)
	}

	// Nur erlaubte Arten des Profils (Folie kennt keinen Barcode, kein Feld).
	_, err = validateInsertProposal(`{"items":[{"type":"barcode","field":"infra"},{"type":"field","field":"infra"}]}`, f, []string{"text", "line", "box"}, true)
	if err == nil {
		t.Fatal("Art außerhalb des Profils muss abgelehnt werden")
	}

	// Kaputte oder leere Antworten.
	for _, raw := range []string{"", "kein JSON", `{"items":[]}`, `{"items":"x"}`, `{"summary":"x"}`, `[1,2]`} {
		if _, err := validateInsertProposal(raw, f, types, true); err == nil {
			t.Errorf("%q hätte abgelehnt werden müssen", raw)
		}
	}

	// Höchstens 12 Objekte.
	var items []string
	for i := 0; i < 30; i++ {
		items = append(items, `{"type":"line"}`)
	}
	p, err = validateInsertProposal(`{"items":[`+strings.Join(items, ",")+`]}`, f, types, true)
	if err != nil || len(p.Items) != insertMaxItems || p.Dropped != 30-insertMaxItems {
		t.Fatalf("Obergrenze: %d Objekte, %d verworfen, %v", len(p.Items), p.Dropped, err)
	}

	// Überlanger Text wird gekürzt.
	long := strings.Repeat("ä", 500)
	p, err = validateInsertProposal(`{"items":[{"type":"text","text":"`+long+`"}]}`, f, types, true)
	if err != nil || len([]rune(p.Items[0].Text)) != insertMaxText {
		t.Fatalf("Kürzen: %v", err)
	}
	// Die Antwort an die Seite ist reines JSON ohne Fremdfelder.
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "script") {
		t.Fatal("Fremdinhalt in der Antwort")
	}
}

func TestInsertClean(t *testing.T) {
	if got := insertClean("  a<b>c\u0000\n\td‮ ", 20); got != "abc  d" {
		t.Errorf("insertClean = %q", got)
	}
	if got := insertClean("`x`", 5); got != "x" {
		t.Errorf("Rückstriche: %q", got)
	}
}

// Die Variablenliste kommt aus dem Katalog der Art: Gruppen, Beispielwerte, Objektarten je Profil.
func TestDesignInsertFields(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	doc := &document.Document{Kind: string(document.KindFormIssue)}
	fields, types := designInsertFields("de", doc, nil)
	if len(fields) == 0 || len(types) == 0 {
		t.Fatalf("Schein: %d Variablen, Arten %v", len(fields), types)
	}
	groups := map[string]bool{}
	var infra insertField
	for _, f := range fields {
		groups[f.Group] = true
		if f.Key == "infra" {
			infra = f
		}
	}
	if !groups["Allgemein"] || !groups["Inhalt"] || infra.Sample == "" || infra.Label != "Anlage" {
		t.Errorf("Gruppen %v, infra %+v", groups, infra)
	}
	info, _ := document.Info(document.KindFormIssue)
	if len(fields) != len(info.Catalog.Fields) {
		t.Errorf("Katalog hat %d Felder, die Liste %d", len(info.Catalog.Fields), len(fields))
	}

	_, slide := designInsertFields("de", &document.Document{Kind: string(document.KindSlide)}, nil)
	if strings.Join(slide, ",") != "text,line,box" {
		t.Errorf("Folie: %v", slide)
	}
	lf, lt := designInsertFields("de", &document.Document{Kind: string(document.KindLabelPart)}, nil)
	if len(lf) == 0 || strings.Join(lt, ",") != "text,field,line,box,barcode" {
		t.Errorf("Etikett: %d, %v", len(lf), lt)
	}
	// Schichtplan und Mail: kein KI-Vorschlag.
	if _, mt := designInsertFields("de", &document.Document{Kind: string(document.KindMailTest)}, nil); len(mt) != 0 {
		t.Errorf("Mail: %v", mt)
	}
	// Unbekannte Art: nichts.
	if f, ty := designInsertFields("de", &document.Document{Kind: "gibt.es.nicht"}, nil); f != nil || ty != nil {
		t.Errorf("unbekannte Art: %v %v", f, ty)
	}
}

// Nur einfache Dateinamen unter /uploads/branding/ werden als Bild des Erscheinungsbilds angeboten.
func TestBrandImageName(t *testing.T) {
	ok := map[string]string{"/uploads/branding/logo-1.png": "logo-1.png", "/uploads/branding/bg_2.webp": "bg_2.webp"}
	for in, want := range ok {
		if got := brandImageName(in); got != want {
			t.Errorf("%q -> %q", in, got)
		}
	}
	for _, in := range []string{"", "/etc/passwd", "/uploads/branding/", "/uploads/branding/../x.png", "/uploads/branding/a/b.png", "/uploads/branding/.x.png",
		"https://fremd.example/x.png", "/uploads/branding/a b.png", "/uploads/other/x.png"} {
		if got := brandImageName(in); got != "" {
			t.Errorf("%q wurde angenommen: %q", in, got)
		}
	}
}

func TestDesignInsertNodeLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden – Logiktests (pdh-designer-insert.test.mjs) übersprungen")
	}
	out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", "pdh-designer-insert.test.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}

// Das Skript der Leiste trägt keine Vorlagen-Syntax; die Seiten der Designer binden die Leiste ein.
func TestDesignInsertBarWired(t *testing.T) {
	for _, p := range []string{"design_form", "design_label", "design_slide", "design_special"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", p+".gohtml"))
		if err != nil || !strings.Contains(string(b), `template "insert_bar"`) {
			t.Errorf("%s bindet die Leiste nicht ein", p)
		}
	}
}

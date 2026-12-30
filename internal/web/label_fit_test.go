package web

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

type labelFitCase struct {
	Name, Key, Text  string
	W, H, Size, Min  float64
	Lines            int
	Line, Bold, Mono bool
	Want             struct {
		Size  float64
		Lines []string
		Cut   bool
	}
}

// Die Druckseiten zeigen Etikettentext in der Schrift, mit deren Breiten label_fit.go umbricht. Mit der Schrift der Oberfläche
// liefe er über das Feld und den Etikettenrand.
func TestLabelPagesUseFitFont(t *testing.T) {
	rule := regexp.MustCompile(`\.lx-f\{[^}]*font-family:Arial,Helvetica,sans-serif[;}]`)
	pages := 0
	err := filepath.WalkDir(filepath.Join("..", "..", "web", "templates"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		s := string(src)
		if !strings.Contains(s, `class="lx-f lx-t"`) {
			return nil
		}
		pages++
		if !rule.MatchString(s) {
			t.Errorf("%s: .lx-f ohne die Schrift der Etiketten", filepath.Base(path))
		}
		if m := regexp.MustCompile(`\.lx-t\{[^}]*font`).FindString(s); m != "" {
			t.Errorf("%s: %s überschreibt die Schrift", filepath.Base(path), m)
		}
		return nil
	})
	if err != nil || pages < 2 {
		t.Fatalf("%d Druckseiten gefunden: %v", pages, err)
	}
}

// Go und Zeichenfläche brechen gleich um: dieselben Fälle prüft pdh-designer-label.test.mjs.
func TestLabelFitShared(t *testing.T) {
	raw, err := os.ReadFile("testdata/label_fit.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []labelFitCase
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 20 {
		t.Fatalf("%d Fälle: %v", len(cases), err)
	}
	for _, c := range cases {
		e := labelElement{Key: c.Key, W: c.W, H: c.H, Size: c.Size, Min: c.Min, Lines: c.Lines, Line: c.Line, Bold: c.Bold, Mono: c.Mono}
		f := e.fit(c.Text)
		if math.Abs(f.Size-c.Want.Size) > 0.001 || f.Cut != c.Want.Cut || strings.Join(f.Lines, "|") != strings.Join(c.Want.Lines, "|") {
			t.Errorf("%s: %+v statt %+v", c.Name, f, c.Want)
		}
	}
}

const labelBeforeSign = " \u00A0\u202F(:=<>"

var labelNumberRe = regexp.MustCompile(`(?m)(?:^|[ \x{A0}\x{202F}(:=<>])[+−±–-][0-9]+(?:[.,/][0-9]+)*|[0-9]+(?:[.,/][0-9]+)*`)

// numbersWhole: Jede Zahl, die auf dem Etikett steht, steht auch so im Text – nichts gekürzt, nichts auf zwei Zeilen verteilt.
func numbersWhole(f labelFit, t string) bool {
	plain := func(t string) string { // nur Grundzeichen: „ ́-2“ hat ein Leerzeichen vor dem Minus
		var b strings.Builder
		for i, ln := range strings.Split(t, "\n") { // je Zeile: ein Verbinder am Zeilenanfang klebt sonst das Vorzeichen an den Umbruch
			if i > 0 {
				b.WriteByte('\n')
			}
			for _, g := range labelGlyphs(ln) {
				b.WriteRune(g[0])
			}
		}
		return b.String()
	}
	have := map[string]bool{}
	for _, n := range labelNumberRe.FindAllString(plain(t), -1) {
		have[strings.TrimLeft(n, labelBeforeSign)] = true
	}
	for _, ln := range f.Lines {
		for _, n := range labelNumberRe.FindAllString(plain(ln), -1) {
			if !have[strings.TrimLeft(n, labelBeforeSign)] {
				return false
			}
		}
	}
	return true
}

// Zufallstexte: Go und Zeichenfläche liefern dasselbe Ergebnis; Zahlen bleiben ganz, die Schrift nie unter 1 pt.
func TestLabelFitFuzzJS(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	alpha := []rune("abcdefghiklmnorstuwz ABCDEHMSW 0123456789-/._,+−(:  –„“…шщжДорşğıİăț×😀漢é\u0301\u200D🏽🇩🇪")
	keys := []string{"name", "pn", "num", "path", "infra", labelKeyXText, "min", "qty", "loc", "ip", "empty", "notes"}
	type fuzz struct {
		labelFitCase
		Clip    int
		Clipped string
	}
	var cases []fuzz
	for i := 0; i < 20000; i++ {
		n := 1 + r.Intn(70)
		if i%50 == 0 {
			n = r.Intn(600)
		}
		var b strings.Builder
		for range n {
			if r.Intn(12) == 0 { // Gruppen, die zusammenbleiben, kämen zufällig kaum vor
				b.WriteString(labelGroups[r.Intn(len(labelGroups))])
				continue
			}
			b.WriteRune(alpha[r.Intn(len(alpha))])
		}
		var x fuzz
		x.Key, x.Text = keys[r.Intn(len(keys))], strings.TrimSpace(b.String())
		x.W, x.H, x.Size = float64(5+r.Intn(600))/10, float64(3+r.Intn(200))/10, float64(8+r.Intn(150))/4
		x.Min = math.Min(x.Size, 1+float64(r.Intn(30))/2)
		x.Lines, x.Line, x.Bold, x.Mono, x.Clip = 1+r.Intn(8), r.Intn(3) == 0, r.Intn(2) == 0, r.Intn(4) == 0, 1+r.Intn(30)
		if x.Key == labelKeyXText && r.Intn(2) == 0 {
			x.Text = strings.ReplaceAll(x.Text, " ", "\n")
		}
		e := labelElement{Key: x.Key, W: x.W, H: x.H, Size: x.Size, Min: x.Min, Lines: x.Lines, Line: x.Line, Bold: x.Bold, Mono: x.Mono}
		f := e.fit(x.Text)
		x.Want.Size, x.Want.Lines, x.Want.Cut = f.Size, f.Lines, f.Cut
		x.Clipped = labelClip(x.Text, x.Key, x.Clip)
		if n := len(labelGlyphs(x.Clipped)); n > x.Clip {
			t.Fatalf("%q auf %d gekürzt: %q", x.Text, x.Clip, x.Clipped)
		}
		if f.Size < labelFloorPt || len(f.Lines) == 0 {
			t.Fatalf("%+v: %+v", x, f)
		}
		if m := labelFitMode(x.Key); (m == labelFitWords || m == labelFitQty) && !numbersWhole(f, x.Text) {
			t.Fatalf("Zahl zerschnitten: %+v: %+v", x, f)
		}
		cases = append(cases, x)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node fehlt")
	}
	raw, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "fuzz.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	js, _ := filepath.Abs("../../web/static/ui/pdh-designer-label.js")
	out, err := exec.Command(node, "-e", `const L = require(process.argv[1]); let bad = 0;
for (const c of JSON.parse(require('fs').readFileSync(process.argv[2], 'utf8'))) {
  const f = L.fitText({ key: c.Key, w: c.W, h: c.H, size: c.Size, min: c.Min, lines: c.Lines, line: c.Line, bold: c.Bold, mono: c.Mono }, c.Text);
  if (Math.abs(f.size - c.Want.Size) > 1e-6 || f.cut !== c.Want.Cut || f.lines.join('\n') !== c.Want.Lines.join('\n') || L.clipText(c.Text, c.Key, c.Clip) !== c.Clipped)
    if (bad++ < 5) console.log(JSON.stringify(c), JSON.stringify(f));
}
if (bad) { console.log(bad + ' Abweichungen'); process.exit(1); }`, js, file).CombinedOutput()
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

var labelGroups = []string{"sch", "ch", "ck", "SCH", "CH", "CK", "Sch", "Ch", "scH", "cK"}

// Trennstelle: immer hinter dem Zeilenanfang und nie weiter, als die Zeile reicht; „sch“, „ch“ und „ck“ nur dann geteilt, wenn die
// Zeile mit ihnen beginnt und sie allein schon zu breit sind.
func TestLabelSyllableKeepsGroups(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	letters := []rune("aeiouäAEIOUhksctplmnrwHKSCTPLMNRW")
	for range 200000 {
		var b strings.Builder
		for range 2 + r.Intn(12) {
			if r.Intn(3) == 0 {
				b.WriteString(labelGroups[r.Intn(len(labelGroups))])
			} else {
				b.WriteRune(letters[r.Intn(len(letters))])
			}
		}
		w := []rune(b.String())
		if len(w) < 3 {
			continue
		}
		from := r.Intn(len(w) - 2)
		most := from + 1 + r.Intn(len(w)-from-1)
		at := from + 1 + r.Intn(most-from)
		to := labelSyllable(w, from, at, most)
		if to <= from || to > most {
			t.Fatalf("%q ab %d bis %d (%d): %d", string(w), from, at, most, to)
		}
		if a, e := labelGroupAt(w, to); a >= 0 && (a > from || e <= most) {
			t.Fatalf("%q ab %d bis %d (%d): „%s“ geteilt", string(w), from, at, most, string(w[a:e]))
		}
	}
	for in, want := range map[string]string{"WASCHANLAGE/4": "WA-SCHANLAGE", "WASCHANLAGE/5": "WASCH-ANLAGE", "Waschanlage/4": "Wa-schanlage", "TASCHENLAMPE/4": "TA-SCHENLAMPE", "SCHACHT/2": "SCH-ACHT", "DRUCKER/4": "DRU-CKER"} {
		word, n, _ := strings.Cut(in, "/")
		at, _ := strconv.Atoi(n)
		w := []rune(word)
		if to := labelSyllable(w, 0, at, len(w)-1); string(w[:to])+"-"+string(w[to:]) != want {
			t.Errorf("%s: %s-%s, nicht %s", in, string(w[:to]), string(w[to:]), want)
		}
	}
}

func TestLabelClip(t *testing.T) {
	for _, c := range []struct {
		key, in string
		n       int
		want    string
	}{{"min", "12 kg", 3, "…"}, {"min", "12 kg", 4, "12 …"}, {"min", "12 kg", 5, "12 kg"}, {"min", "-12,5 kg", 5, "…"}, {"min", "-12,5 kg", 7, "-12,5 …"},
		{"name", "Rillenkugellager", 7, "Rillen…"}, {"name", "Lager 6205", 8, "Lager …"}, {"name", "Lager", 1, "…"}} {
		if got := labelClip(c.in, c.key, c.n); got != c.want {
			t.Errorf("%q auf %d: %q statt %q", c.in, c.n, got, c.want)
		}
	}
}

// Sehr lange Texte und winzige Felder: endet schnell (nichts quadratisch), Schrift nie null oder negativ, das Ergebnis bleibt druckbar.
func TestLabelFitExtremes(t *testing.T) {
	texts := map[string]string{"Wort": strings.Repeat("W", 50000), "Ziffern": strings.Repeat("9", 50000), "Wörter": strings.Repeat("Lager ", 10000),
		"Umbrüche": "\n\n\n", "Striche": strings.Repeat("-", 20000), "leer": ""}
	for _, key := range []string{"name", "pn", "path", "min", labelKeyXText} {
		for name, txt := range texts {
			for _, wh := range [][2]float64{{1, 1}, {1, 80}, {60, 10}, {0.05, 0.1}} {
				for _, sz := range [][2]float64{{12, 3}, {0.7, 0.5}} {
					e := labelElement{Key: key, W: wh[0], H: wh[1], Size: sz[0], Min: sz[1], Lines: 8, Line: true, Visible: true}
					if f := e.fit(txt); f.Size < labelFloorPt || len(f.Lines) == 0 || len(f.Lines) > 8 {
						t.Errorf("%s %s %v: %.2f pt, %d Zeilen", key, name, wh, f.Size, len(f.Lines))
					}
				}
			}
		}
	}
}

// Mengen und Lagerplätze auf jeder Größe, auch 51 × 19 mm: eine Zahl steht ganz da oder fehlt sichtbar; übliche Mengen passen immer.
func TestBuiltinLabelsKeepNumbers(t *testing.T) {
	small := false
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			small = small || s.H < 20
			for _, e := range defaultKindLayout(k.Key, s).Elements {
				var texts []string
				switch e.Key {
				case "min":
					texts = []string{"Min 4 Stück", "Min 25 Packungen", "Min 1000 Packungen", "Min 12500 Meter", "Min 100000 Stück", "Min 12,5 Quadratmeter", "Min 2500 Verpackungseinheiten"}
				case "qty":
					texts = []string{"Menge je Behälter: 1000 Verpackungseinheiten", "Menge je Behälter: 100000 Quadratmeter"}
				case "loc":
					texts = []string{"A-03-12-07", "Hochregallager-A-03-12-07-links", "HRL031207A5588112233", "Regal 12 Fach 1307"}
				case "name":
					texts = []string{"Rillenkugellager 6205-2RSH 25x52x15 mm", "Hydraulikdichtungssatz für Zylinder 80/56 × 400"}
				}
				for _, txt := range texts {
					if !e.Visible {
						continue
					}
					f := e.fit(txt)
					if !numbersWhole(f, txt) {
						t.Errorf("%s %s: %s %q wird zu %q", k.Key, s.Label, e.Key, txt, f.Lines)
					}
					if (e.Key == "min" || e.Key == "qty") && !strings.Contains(strings.Join(f.Lines, " "), strings.TrimLeft(labelNumberRe.FindString(txt), labelBeforeSign)) {
						t.Errorf("%s %s: %s %q ohne Menge: %q", k.Key, s.Label, e.Key, txt, f.Lines)
					}
					if f.Cut && s.H < 20 {
						t.Logf("%s %s: %s %q → %q %.2f pt", k.Key, s.Label, e.Key, txt, f.Lines, f.Size)
					}
				}
			}
		}
	}
	if !small {
		t.Error("keine Größe unter 20 mm Höhe geprüft")
	}
}

// Die Breitentabelle ist die der PDF-Schrift.
func TestLabelWidthsMatchPDF(t *testing.T) {
	p := fpdf.New("P", "pt", "A4", "")
	for i, style := range []string{"", "B"} {
		p.SetFont("Helvetica", style, 1000)
		for _, s := range []string{"Rillenkugellager 6205-2RSH/C3", "ÄÖÜäöüß éçñ § 4,5 µm", "WWW iii @%&", "Halle 3 – Tor — außen"} {
			if got, want := labelTextW([]rune(s), i == 1, false), p.GetStringWidth(labelPDFText(p, s)); math.Abs(float64(got)-want) > 0.5 {
				t.Errorf("%q %q: %d statt %.0f", s, style, got, want)
			}
		}
	}
}

// labelSpill misst, was an einem Text nicht stimmt: über das Feld hinaus, gekürzt, zu klein, Nummer unvollständig.
func labelSpill(p *fpdf.Fpdf, e labelElement, t string) (cut bool, bad string) {
	f := e.fit(t)
	family, style := "Helvetica", ""
	if e.Mono {
		family = "Courier"
	}
	if e.Bold {
		style = "B"
	}
	p.SetFont(family, style, f.Size)
	for _, ln := range f.Lines {
		if w := p.GetStringWidth(labelPDFText(p, ln)); w > e.W {
			return f.Cut, fmt.Sprintf("Zeile %q ist %.1f mm breit, das Feld %.1f", ln, w, e.W)
		}
	}
	h := f.Height()
	if e.Line {
		h += labelUnderH
	}
	if h > e.H+0.06 {
		return f.Cut, fmt.Sprintf("%.2f mm hoch, das Feld %.2f", h, e.H)
	}
	number := labelFitMode(e.Key) == labelFitNumber
	if number && (f.Cut || strings.ReplaceAll(strings.Join(f.Lines, ""), " ", "") != strings.ReplaceAll(t, " ", "")) {
		return f.Cut, fmt.Sprintf("Nummer unvollständig: %q", f.Lines)
	}
	if !number && f.Size < e.Min {
		return f.Cut, fmt.Sprintf("Schrift %.2f pt unter %.1f", f.Size, e.Min)
	}
	return f.Cut, ""
}

// builtinLabelSizes: alle Größen, in denen das PDH ohne eigene Vorlage druckt, samt den DYMO-Papieren.
func builtinLabelSizes(kind string) []labelSize {
	if kind == "kanban" {
		quer, hoch := shippedLabelSizes(kind)
		return []labelSize{hoch, quer}
	}
	out := append([]labelSize(nil), labelSizes...)
	for _, d := range dymoLabelTypes {
		s, _ := labelSizeFor("", d.LongMM, d.ShortMM)
		out = append(out, s)
	}
	return out
}

// Alle mitgelieferten Gestaltungen: Kein Text ragt über sein Feld, kurze und typische Texte stehen ganz da, Nummern immer.
func TestBuiltinLabelsFitText(t *testing.T) {
	p := fpdf.New("P", "mm", "A4", "")
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			l := defaultKindLayout(k.Key, s)
			for _, set := range labelTextSets {
				it := labelTextItem(k.Key, set)
				for _, e := range l.Elements {
					txt := e.text(it)
					if !e.Visible || !labelHasText(e) || txt == "" {
						continue
					}
					if !e.fitted() {
						t.Errorf("%s %s: %s passt seine Schrift nicht an", k.Key, s.Label, e.Key)
						continue
					}
					cut, bad := labelSpill(p, e, txt)
					if bad != "" {
						t.Errorf("%s %s %s: %s %s", k.Key, s.Label, set, e.Key, bad)
					}
					f := e.fit(txt)
					if cut {
						t.Logf("gekürzt: %s %s %s: %s %.2f pt %q", k.Key, s.Label, set, e.Key, f.Size, f.Lines)
					}
					if cut && (set == "kurz" || set == "typisch") && s.H >= 24 {
						t.Errorf("%s %s %s: %s gekürzt: %q", k.Key, s.Label, set, e.Key, f.Lines)
					}
				}
			}
		}
	}
}

// Gegenprobe: In den Vorlagen bis 0.82.496 waren schon typische Texte abgeschnitten.
func TestOldShippedLabelsCutText(t *testing.T) {
	p := fpdf.New("P", "mm", "A4", "")
	for i, def := range oldShipped(t) {
		kind := labelKinds[i/2].Key
		_, w, h, els := labelFromDefinition(def)
		cut := map[string][]string{}
		for _, set := range labelTextSets {
			it := labelTextItem(kind, set)
			for _, e := range els {
				if txt := e.text(it); e.Visible && labelHasText(e) && txt != "" && labelTextCut(p, e, txt, 0) {
					cut[set] = append(cut[set], e.Key)
				}
			}
		}
		t.Logf("%s %gx%g: %v", kind, w, h, cut)
		if len(cut["lang"]) == 0 && !(kind == "kanban" && w > h) { // nur die Karte quer hatte überall genug Platz
			t.Errorf("%s %gx%g: bisher nichts abgeschnitten – die Messung taugt nichts", kind, w, h)
		}
	}
}

// Kleinste Schrift: Hauptzeile 7 pt, übrige 6 pt, auf der Kanban-Karte 9 pt.
func TestBuiltinLabelsMinSize(t *testing.T) {
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			for _, e := range defaultKindLayout(k.Key, s).Elements {
				if !e.Visible || !labelHasText(e) || s.H < 24 { // auf 51 × 19 mm geht es nicht größer
					continue
				}
				least := labelMinSide
				switch {
				case k.Key == "kanban":
					least = 9
				case e.Key == "loc", e.Key == "name":
					least = labelMinHead
				}
				if e.Min < least || e.Size < e.Min {
					t.Errorf("%s %s: %s %.1f–%.1f pt, verlangt %.0f", k.Key, s.Label, e.Key, e.Min, e.Size, least)
				}
			}
		}
	}
}

// Die festen Beschriftungen passen in allen Sprachen der Oberfläche.
func TestBuiltinLabelsTranslatedCaptions(t *testing.T) {
	p := fpdf.New("P", "mm", "A4", "")
	words := map[string][]string{
		"numkey":  {"Serien-Nr.", "Inventar-Nr.", "Serial no.", "Сериски бр.", "Nr. de serie", "Seri no."},
		"hintkey": {"Störung?", "Problem?", "Fault?", "Дефект?", "Defecțiune?", "Arıza?"},
		"hint":    {"QR scannen", "Scan QR", "Скенирај QR", "Scanați QR", "QR tara"},
		"min":     {"Min 1000 Packungen", "Min 25 pieces", "Мин 25 парчиња", "Min 25 bucăți", "Min 25 adet"},
		"empty": {kanbanEmptyHint, "Container empty? Scan the QR code and report the card as empty. Scan again on goods receipt.",
			"Празен сад? Скенирајте го QR-кодот и пријавете „картичката е празна“. При прием на стока скенирајте повторно.",
			"Recipient gol? Scanați codul QR și raportați „Card gol”. La recepția mărfii scanați din nou.",
			"Kap boş mu? QR kodunu tarayın ve „Kart boş“ bildirin. Mal girişinde yeniden tarayın."},
	}
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			for _, e := range defaultKindLayout(k.Key, s).Elements {
				for _, w := range words[e.Key] {
					if !e.Visible || s.H < 24 {
						continue
					}
					if cut, bad := labelSpill(p, e, w); cut || bad != "" {
						t.Errorf("%s %s: %s %q: %v %s", k.Key, s.Label, e.Key, w, e.fit(w).Lines, bad)
					}
				}
			}
		}
	}
}

// Der QR-Code bleibt so groß wie bisher und behält vier Module freien Rand zum Text.
func TestBuiltinLabelsQRSize(t *testing.T) {
	old := map[string]float64{}
	for i, def := range oldShipped(t) {
		_, w, h, els := labelFromDefinition(def)
		for _, e := range els {
			if e.Key == "qr" {
				old[fmt.Sprintf("%s %gx%g", labelKinds[i/2].Key, w, h)] = e.W
			}
		}
	}
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			l := defaultKindLayout(k.Key, s)
			q, _ := elementByKey(l, "qr")
			want := old[fmt.Sprintf("%s %gx%g", k.Key, s.W, s.H)]
			if want == 0 && k.Key != "kanban" && !stacked(s) && s.Key != "62x50" { // dort blieben 10 mm für den Text
				want = s.H - 3
			}
			if q.W < want-0.05 {
				t.Errorf("%s %s: QR-Code %.1f mm statt %.1f", k.Key, s.Label, q.W, want)
			}
			if s.H < 24 {
				continue
			}
			for _, e := range l.Elements {
				if !e.Visible || !labelHasText(e) {
					continue
				}
				gap := math.Max(math.Max(e.X-q.X-q.W, q.X-e.X-e.W), math.Max(e.Y-q.Y-q.H, q.Y-e.Y-e.H))
				if gap < labelQRGap-0.11 {
					t.Errorf("%s %s: %s nur %.1f mm neben dem QR-Code", k.Key, s.Label, e.Key, gap)
				}
			}
		}
	}
}

// Alle Druckwege nehmen dieselben Zeilen wie die Zeichenfläche.
func TestLabelRenderersShareLines(t *testing.T) {
	for _, k := range labelKinds {
		for _, s := range builtinLabelSizes(k.Key) {
			l := defaultKindLayout(k.Key, s)
			it := labelTextItem(k.Key, "lang")
			parts := map[string]bool{}
			for _, p := range l.parts(it, "") {
				parts[p.Text] = true
			}
			z := zebraSettingsFrom(map[string]string{"dpi": "203", "label_width_mm": fmt.Sprint(s.W), "label_height_mm": fmt.Sprint(s.H)})
			zpl := zplLayoutLabel(&l, it, s, z, 1)
			dymo := dymoLayoutLabel(&l, it, s, dymoLabelTypes[0], "")
			for _, e := range l.Elements {
				txt := e.text(it)
				if !e.Visible || !labelHasText(e) || txt == "" {
					continue
				}
				lines := strings.Join(e.fit(txt).Lines, "\n")
				if !parts[lines] || !strings.Contains(zpl, "^FD"+zplTextNL(lines)+"^FS") || !strings.Contains(dymo, "<String>"+xmlEsc(lines)+"</String>") {
					t.Errorf("%s %s: %s bricht nicht überall gleich um: %q", k.Key, s.Label, e.Key, lines)
				}
			}
		}
	}
}

// Eigene Vorlagen: Die Einstellung übersteht Speichern, Laden und Umrechnen; ohne sie bleibt alles wie bisher.
func TestLabelMinSizeRoundTrip(t *testing.T) {
	s := labelSizeByKey("62x29")
	l := labelLayout{Elements: []labelElement{
		{Key: "name", X: 30, Y: 2, W: 30, H: 8, Size: 9, Min: 6, Lines: 6, Visible: true},
		{Key: "qr", X: 1, Y: 1, W: 26, H: 26, Min: 6, Visible: true},
		{Key: "loc", X: 30, Y: 12, W: 30, H: 5, Size: 8, Min: 20, Visible: true},
		{Key: labelKeyXText, ID: "t1", X: 30, Y: 20, W: 30, H: 5, Size: 8, Min: 1, Lines: 3, Text: "x", Visible: true},
		{Key: labelKeyXText, ID: "t2", X: 30, Y: 20, W: 30, H: 5, Size: 8, Lines: 3, Text: "x", Visible: true},
	}}
	l.sanitize(s)
	for i, want := range []struct {
		min   float64
		lines int
	}{{6, 6}, {0, 1}, {8, 1}, {3, 3}, {0, 1}} {
		e := labelElementFromDoc(labelElementToDoc(l.Elements[i]))
		if e.Min != want.min || e.Lines != want.lines {
			t.Errorf("%s: %v pt, %d Zeilen statt %v", e.Key, e.Min, e.Lines, want)
		}
	}
	half, _ := labelSizeFor("", 31, 14.5)
	if e := scaleLayout(l, s, half).Elements[0]; e.Size != 6 || e.Min != 6 {
		t.Errorf("umgerechnet: %v / %v pt", e.Size, e.Min)
	}
	if e := fitLayout(l, s, 31, 14.5).Elements[0]; e.Size != 4.5 || e.Min != 3 {
		t.Errorf("verkleinert: %v / %v pt", e.Size, e.Min)
	}
}

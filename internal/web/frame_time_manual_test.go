package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Fenster „Zeit manuell erfassen“ (0.82.142, Entwurf 2026-12-09-zeit-manuell).

func readTimeManualJS(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-time-manual.js"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func TestTimeManualDialogParts(t *testing.T) {
	out := renderFrameForTest(t, "server_config", frameData(t, nil))
	dlg := between(out, `id="frame-time-manual"`, `</dialog>`)
	if dlg == "" {
		t.Fatal("Fenster fehlt")
	}
	for _, want := range []string{
		`data-ftm-kind="ref"`, `data-ftm-kind="plant"`, `data-ftm-kind="fleet"`, `data-ftm-kind="it"`, `data-ftm-kind="other"`,
		`id="ftm-plant-id"`, `id="ftm-fleet-id"`, `data-infra-types="trailer vehicle"`, `name="ref_title"`,
		`data-ftm-days`, `data-ftm-track`, `data-ftm-free`, `data-ftm-quick="now"`, `data-ftm-undo`, `data-ftm-book`,
		`id="ftm-from"`, `id="ftm-to"`,
	} {
		if !strings.Contains(dlg, want) {
			t.Errorf("%s fehlt im Fenster", want)
		}
	}
	if n := strings.Count(out, `id="frame-time-manual"`); n != 1 {
		t.Errorf("Fenster %d-mal im Rahmen", n)
	}
	if !strings.Contains(out, `pdh-time-manual.js`) {
		t.Error("Skript pdh-time-manual.js ist im neuen Rahmen nicht eingebunden")
	}
	// Abbrechen und Schließen dürfen nicht buchen
	for _, m := range regexp.MustCompile(`<button[^>]*data-time-close[^>]*>`).FindAllString(dlg, -1) {
		if !strings.Contains(m, `type="button"`) {
			t.Errorf("Schließen-Knopf ohne type=button: %s", m)
		}
	}
}

// Der Baum lädt erst beim Wählen von „Anlage“ bzw. „Fuhrpark“, nicht mit jeder Seite.
func TestTimeManualNoAutoLoad(t *testing.T) {
	out := renderFrameForTest(t, "server_config", frameData(t, nil))
	dlg := between(out, `id="frame-time-manual"`, `</dialog>`)
	pickers := regexp.MustCompile(`<[^>]*data-infra-picker[^>]*>`).FindAllString(dlg, -1)
	if len(pickers) != 2 {
		t.Fatalf("%d Anlagen-Picker im Fenster, erwartet 2", len(pickers))
	}
	for _, p := range pickers {
		if !strings.Contains(p, "data-infra-lazy") {
			t.Errorf("Picker lädt mit der Seite: %s", p)
		}
	}
	if strings.Contains(between(out, `<dialog class="frame-dialog ft-time"`, `>`), " open") {
		t.Error("Fenster ist beim Laden offen")
	}
}

// Jeder Text des Skripts steht im Datenblock pdh-boot (sonst bleibt er deutsch).
func TestTimeManualBootTexts(t *testing.T) {
	js := readTimeManualJS(t)
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_shared.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	boot := string(b)
	for _, m := range regexp.MustCompile(`T\('((?:[^'\\]|\\.)*)'\)`).FindAllStringSubmatch(js, -1) {
		if !strings.Contains(boot, `"`+m[1]+`" (t "`+m[1]+`")`) {
			t.Errorf("Text %q fehlt im Datenblock pdh-boot", m[1])
		}
	}
}

// Nach dem Buchen bleibt das Fenster offen; neu geladen wird erst beim Schließen.
func TestTimeManualScriptNoReloadOnBook(t *testing.T) {
	js := readTimeManualJS(t)
	book := between(js, "function book() {", "function undo() {")
	if book == "" {
		t.Fatal("function book fehlt")
	}
	if strings.Contains(book, "reload") || strings.Contains(book, "timePost") {
		t.Error("Buchen lädt die Seite neu")
	}
	if !strings.Contains(book, "X-PDH-Time-Id") {
		t.Error("Buchen merkt sich die Kennung für „Rückgängig“ nicht")
	}
	closeFn := between(js, "function onClose() {", "\n  }\n") + between(js, "function reloadIfBooked() {", "\n  }\n")
	if !strings.Contains(closeFn, "st.booked") || !strings.Contains(closeFn, "location.reload()") {
		t.Error("Schließen lädt nicht (nur nach einer Buchung) neu")
	}
	fr, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-frame.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(fr), "[data-time-manual]") {
		t.Error("pdh-frame.js schickt das Fenster noch selbst ab")
	}
	if !strings.Contains(string(fr), "window.pdhFrame.formPost = formPost") {
		t.Error("formPost ist nicht freigegeben")
	}
}

func TestTimeManualScriptEndpoints(t *testing.T) {
	js := readTimeManualJS(t)
	for _, want := range []string{"'/time/day?d='", "'/time/refs?q='", "'/time/it-assets?q='", "'/time/manual-web'", "'/delete-web'", "method: 'DELETE'"} {
		if !strings.Contains(js, want) {
			t.Errorf("%s fehlt im Skript", want)
		}
	}
	src, err := os.ReadFile("handler.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`r.Get("/time/day", h.TimeDayWeb)`, `r.Get("/time/refs", h.TimeRefsWeb)`, `r.Get("/time/it-assets", h.TimeITAssets)`, `r.Delete("/time/{id}/delete-web", h.TimeDeleteWeb)`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("Route %s fehlt", want)
		}
	}
}

// Rechnen des Fensters mit Node: Uhrzeit tippen, Überschneidung, Dauer, freier Bereich, Schnellwahl.
func TestTimeManualScriptBehaviour(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden")
	}
	src, _ := filepath.Abs(filepath.Join("..", "..", "web", "static", "ui", "pdh-time-manual.js"))
	script := `const m=require(` + "`" + filepath.ToSlash(src) + "`" + `);const o=[];
o.push(['730','7','1615','7:5','07:30','2460','','abc','12345','7:60'].map(m.parseTime).join(','));
o.push([m.overlaps([[480,540]],450,480),m.overlaps([[480,540]],450,481),m.overlaps([[600,null]],700,710),m.overlaps([[600,null]],500,600),m.overlaps([],0,10)].join(','));
o.push([m.durText(90),m.durText(45),m.durText(120),m.durText(0)].join(','));
const p=m.pickGap([600,690]);o.push([p.from,p.to,p.gap.join('-')].join(','));
o.push([m.quickTo(600,60,[600,630],900),m.quickTo(600,60,null,900),m.quickTo(600,'now',[600,630],900),m.quickTo(600,15,[600,630],900),m.quickTo(500,60,[600,630],900),m.quickTo(1410,30,[1410,1440],900),m.quickTo(1430,60,null,900)].join(','));
const f=m.firstGap([{from_min:360,to_min:600}]),g=m.firstGap([{from_min:400,to_min:430}]),e=m.firstGap([]);
o.push([f.from,f.to,f.gap.join('-'),g.from,g.to,e.from,e.to,e.gap].join(','));
o.push([m.addDays('2026-03-28',1),m.addDays('2026-01-01',-1),m.monday('2026-12-09'),m.monday('2026-12-13'),m.monday('2026-12-07')].join(','));
o.push(m.fmt(975));
const z=m.pickGap([1410,1440]);o.push([m.stamp('2026-12-08',z.from),m.stamp('2026-12-08',z.to),m.stamp('2026-12-31',1440),m.stamp('2026-12-08',0)].join(','));
console.log(o.join('|'));
`
	dir := t.TempDir()
	f := filepath.Join(dir, "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := strings.Join([]string{
		"450,420,975,425,450,,,,,",
		"false,true,true,false,false",
		"1 h 30 min,45 min,2 h,0 min",
		"600,690,600-690",
		"630,660,900,615,560,1440,1440",
		"360,420,360-600,400,430,450,510,",
		"2026-03-29,2025-12-31,2026-12-07,2026-12-07,2026-12-07",
		"16:15",
		"2026-12-08T23:30,2026-12-09T00:00,2027-01-01T00:00,2026-12-08T00:00",
	}, "|")
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("Ergebnis\n%s\nerwartet\n%s", got, want)
	}
}

// Nachbesserung 0.82.142: Serverabstand einmal, Fokus bleibt, Lücken nur einmal in der Tab-Folge, Warnung nur bei
// neuem Text, Baum lädt nach einem Fehler neu, Suche im Picker wird beim Öffnen geleert.
func TestTimeManualScriptNachbesserung(t *testing.T) {
	js := readTimeManualJS(t)
	for _, want := range []string{
		"if (clockOff === null)", "function init() { serverOffset(); bind(); }",
		"swap(box, html);", "swap(fr, ", "swap(box, (kind === 'ref'",
		`class="ft-free-btn" tabindex="-1" aria-hidden="true"`,
		"if (w.__ftmText !== wt)",
		"if (!tree && treeP === p) treeP = null;",
		"querySelectorAll('[data-infra-filter]')",
		"stamp(st.day, st.to)",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("%q fehlt im Skript", want)
		}
	}
	if strings.Contains(js, "w.innerHTML = bad ?") {
		t.Error("Warnung wird bei jedem Zeichnen neu geschrieben")
	}
	css, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "time-manual.css"))
	if err != nil {
		t.Fatal(err)
	}
	c := string(css)
	// Ecken wie pdh.css: Knöpfe Fiori 8 px (--r-m), Fluent 4 px (--r-s)
	if !strings.Contains(c, "padding:var(--sp-4) var(--sp-4) 0;--ft-r:var(--r-m)}") || !strings.Contains(c, `html[data-style="fluent"] .ft-time{--ft-r:var(--r-s)}`) {
		t.Error("Eckenradien des Fensters passen nicht zum PDH-Stil")
	}
	if strings.Contains(c, ".ft-days .ft-ib,.ft-time .ft-arrow{display:none}") {
		t.Error("Wochenpfeile sind am Handy ausgeblendet")
	}
	tpl, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_new.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tpl), `"EmptyLabel" (t "Keine Anlage gewählt")`) {
		t.Error("Anlagen-Picker im Fenster ohne übersetzten Text ohne Auswahl")
	}
}

// Codex-Prüfung 0.82.142: Tageswechsel leert und sperrt, Antworten tragen Laufnummern (Tag, Fenster, Suche),
// Aufträge sperren Buchen/Rückgängig/Tageswechsel und Schließen wartet; Zeitumstellungstag ohne Lücken.
func TestTimeManualScriptRaces(t *testing.T) {
	js := readTimeManualJS(t)
	load := between(js, "function loadDay(iso, keepTimes) {", "// ── Zeichnen")
	for _, want := range []string{"if (iso !== st.day) { st.data = null; st.gap = null; }", "st.loading = true;",
		"my !== seq || win !== winSeq || iso !== st.day", "st.loading = false;"} {
		if !strings.Contains(load, want) {
			t.Errorf("loadDay: %q fehlt", want)
		}
	}
	if !strings.Contains(js, "T('Tag wird geladen')") || !strings.Contains(between(js, "function reason() {", "function draw() {"), "st.loading") {
		t.Error("Buchen ist während des Ladens nicht gesperrt (Grund „Tag wird geladen“)")
	}
	book := between(js, "function book() {", "function undo() {")
	for _, want := range []string{"jobStart()", "win !== winSeq", "pageStale = true", "jobDone()"} {
		if !strings.Contains(book, want) {
			t.Errorf("book: %q fehlt", want)
		}
	}
	undo := between(js, "function undo() {", "function onClose() {")
	for _, want := range []string{"pending > 0", "jobStart()", "win !== winSeq", "if (cur.last === id) cur.last = null;", "jobDone()"} {
		if !strings.Contains(undo, want) {
			t.Errorf("undo: %q fehlt", want)
		}
	}
	if cl := between(js, "function onClose() {", "\n  }\n"); !strings.Contains(cl, "pending > 0") || !strings.Contains(cl, "closePending = true") {
		t.Error("Schließen wartet nicht auf den offenen Aufruf")
	}
	if !strings.Contains(js, "winSeq++") {
		t.Error("Öffnen zählt die Fenster-Nummer nicht hoch")
	}
	days := between(js, "if (b.dataset.ftmDay) {", "if (b.dataset.ftmGap)")
	if strings.Count(days, "pending") < 2 {
		t.Error("Tages- und Wochenwechsel sind während eines Auftrags nicht gesperrt")
	}
	list := between(js, "function loadList(kind) {", "// ── Anlagen-Picker")
	for _, want := range []string{"++listSeq[kind]", "stale()", "q.length === 1", "rawSet(box, '')"} {
		if !strings.Contains(list, want) {
			t.Errorf("loadList: %q fehlt", want)
		}
	}
	draw := between(js, "function draw() {", "// ── Listen")
	for _, want := range []string{"d && d.dst", "if (track && dst)", "if (ax && dst)", "An diesem Tag ist die Zeit umgestellt"} {
		if !strings.Contains(draw, want) {
			t.Errorf("draw: %q fehlt (Zeitumstellungstag)", want)
		}
	}
	if !strings.Contains(js, "if (box.__ftmHtml === html) return;") {
		t.Error("swap schreibt unveränderten Inhalt neu (Klick geht beim blur verloren)")
	}
	blur := between(js, "el.addEventListener('blur'", "});")
	if strings.Contains(blur, "draw()") {
		t.Error("blur zeichnet immer neu")
	}
	if !strings.Contains(blur, "later(draw)") {
		t.Error("blur zeichnet nicht erst im nächsten Bild")
	}
}

// Sperre 0.82.142 (vereinfacht): eine modulweite Zählung offener Aufrufe; reset() setzt sie nie zurück, nichts gibt sie
// an anderer Stelle frei. Auswahlwechsel ersetzt keine Knöpfe (morph statt innerHTML).
func TestTimeManualScriptPendingAndMorph(t *testing.T) {
	js := readTimeManualJS(t)
	if strings.Contains(js, "st.busy") || strings.Contains(js, "busy:") || strings.Contains(js, "inflight") {
		t.Error("alter Sperr-Mechanismus (busy/inflight) ist noch im Skript")
	}
	if strings.Count(js, "pending++") != 1 || strings.Count(js, "pending = Math.max(0, pending - 1)") != 1 {
		t.Error("pending wird nicht nur in jobStart/jobEnd geändert")
	}
	if rs := between(js, "function reset() {", "// Schließen wartet"); strings.Contains(rs, "pending") {
		t.Error("reset() fasst pending an")
	}
	// jeder Aufruf zählt und senkt genau einmal in der letzten then-Stufe
	if n := strings.Count(js, ".then(jobDone(), jobDone())"); n != 4 {
		t.Errorf("Buchen, Rückgängig, Vorschlag und Tag laden senken nicht je einmal (%d)", n)
	}
	if n := strings.Count(js, "jobStart();"); n != 4 {
		t.Errorf("jobStart in %d Stellen, erwartet 4 (Buchen, Rückgängig, Vorschlag, Tag laden)", n)
	}
	book := between(js, "function book() {", "function undo() {")
	if !strings.Contains(book, "return loadDay(cur.day)") || strings.Index(book, "return loadDay(") > strings.Index(book, ".then(jobDone()") {
		t.Error("Buchen schließt das Nachladen des Tages nicht in dieselbe Kette ein")
	}
	if !strings.Contains(between(js, "function reason() {", "function draw() {"), "pending > 0") {
		t.Error("Buchen ist während offener Aufrufe nicht gesperrt")
	}
	if !strings.Contains(js, "function morph(box, html)") || !strings.Contains(between(js, "function swap(box, html) {", "var a = document.activeElement"), "morph(box, html)") {
		t.Error("swap gleicht bei gleichem Aufbau nicht nur Merkmale ab")
	}
	draw := between(js, "function draw() {", "// ── Listen")
	if strings.Contains(draw, "track.innerHTML = html") || !strings.Contains(draw, "swap(track, html)") {
		t.Error("Zeitstrahl und Lückenknöpfe werden bei jeder Auswahl ersetzt")
	}
	in := between(js, "form.addEventListener(\x27input\x27", "// Auswahl im Anlagen-Picker")
	if !strings.Contains(in, "listSeq[q]++") || !strings.Contains(in, "length === 1") {
		t.Error("Suchnummer wird nicht schon beim Eintippen erhöht")
	}
}

// Handbuch: Kapitel Zeitbuchungen erklärt das Fenster samt Skizze und Übernahme eines freien Bereichs.
func TestHelpTimeManualFigure(t *testing.T) {
	h, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "help.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	ch := between(string(h), `<section class="hb-ch" id="time"`, `</section>`)
	for _, want := range []string{`{{template "hb-fig-zeitmanuell"}}`, "freien Bereich antippen", "Fuhrpark", "Rückgängig"} {
		if !strings.Contains(ch, want) {
			t.Errorf("%q fehlt im Kapitel Zeitbuchungen", want)
		}
	}
	f, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "help_figures.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f), `{{define "hb-fig-zeitmanuell"}}`) {
		t.Error("Skizze hb-fig-zeitmanuell fehlt")
	}
}

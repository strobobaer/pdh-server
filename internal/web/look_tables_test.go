package web

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Größe und Zeilenhöhe in 1-%-Schritten von 70 bis 200 %, überall mit denselben Grenzen.
func TestLookStepsOnePercent(t *testing.T) {
	for _, v := range []int{70, 71, 133, 199, 200} {
		if !validScale(v) || !validRow(v) {
			t.Errorf("%d %% abgelehnt", v)
		}
	}
	for _, v := range []int{69, 201} {
		if validScale(v) || validRow(v) {
			t.Errorf("%d %% angenommen", v)
		}
	}
	a := Branding{}.DefaultLook()
	a.Scale, a.Row = 133, 187
	if css := string(a.CSS()); !strings.Contains(css, "--ui-scale:1.33;--row-scale:1.87") {
		t.Errorf("CSS: %s", css)
	}
	shared := readStatic(t, "../../web/templates/widgets/frame_shared.gohtml")
	for _, want := range []string{`data-hold onclick="lookStep(-1)"`, `data-hold onclick="lookStep(1)"`, `data-hold onclick="lookRowStep(-1)"`, `data-hold onclick="lookRowStep(1)"`, `uiURL "pdh-hold.js"`} {
		if !strings.Contains(shared, want) {
			t.Errorf("Benutzermenü ohne %s", want)
		}
	}
	app := readStatic(t, "../../web/static/ui/pdh-app.js")
	if n := strings.Count(app, "lookClamp("); n != 3 || !strings.Contains(app, "Math.max(70, Math.min(200, v))") {
		t.Errorf("pdh-app.js: Grenzen 70 bis 200 nicht an einer Stelle (%d)", n)
	}
	board := readStatic(t, "../../web/templates/global_dashboard.gohtml")
	for _, want := range []string{`data-hold onclick="pdhRowStep(-1)"`, `data-hold onclick="pdhRowStep(1)"`, "Math.max(70, Math.min(200,", `uiURL "pdh-hold.js"`} {
		if !strings.Contains(board, want) {
			t.Errorf("Leitstand ohne %s", want)
		}
	}
	if s := readStatic(t, "../../web/templates/server_config.gohtml"); !strings.Contains(s, `type="number" name="scale" id="th-scale" min="70" max="200" step="1"`) {
		t.Error("Firmenvorgabe der Größe nicht in 1-%-Schritten")
	}
}

// Geteilte Tabellen (pdh-tables.js) und Gedrückthalten (pdh-hold.js): Logik in Node.
func TestLookScriptsLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	for _, f := range []string{"pdh-tables.test.mjs", "pdh-hold.test.mjs"} {
		if out, err := exec.Command(node, "--test", filepath.Join("..", "..", "web", "static", "ui", f)).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", f, err, out)
		}
	}
}

// Geteilt wird nur im neuen Rahmen und nur am Bildschirm; Raster bleiben Raster.
func TestTablesSplitWiring(t *testing.T) {
	frame, base := readStatic(t, "../../web/templates/frame.gohtml"), readStatic(t, "../../web/templates/base.gohtml")
	for _, f := range []string{"pdh-tables.js", "pdh-tables.css"} {
		if !strings.Contains(frame, `uiURL "`+f+`"`) {
			t.Errorf("neuer Rahmen ohne %s", f)
		}
		if strings.Contains(base, f) {
			t.Errorf("klassischer Rahmen lädt %s", f)
		}
	}
	css := readStatic(t, "../../web/static/ui/pdh-tables.css")
	body := strings.TrimSpace(css[strings.Index(css, "*/")+2:])
	if !strings.HasPrefix(body, "@media screen{") || strings.Count(css, "@media") != 1 {
		t.Error("geteilte Tabellen gelten auch im Druck")
	}
	for _, line := range strings.Split(css, "\n") {
		if strings.Contains(line, "{") && !strings.HasPrefix(line, "@media") && !strings.HasPrefix(line, "html.frame-ui table.pdh-split") && !strings.HasPrefix(line, "html.frame-ui [data-fit") && !strings.HasPrefix(line, ":where(html.frame-ui table.pdh-split") {
			t.Errorf("Regel ohne Bezug auf geteilte Tabellen: %s", line)
		}
	}
	if !strings.Contains(css, "html.frame-ui table.pdh-split{position:relative;") {
		t.Error("ohne Bezug an der Tabelle schiebt der versteckte Tabellenkopf die ganze Seite samt Kopfleiste nach oben")
	}
	if regexp.MustCompile(`display:(block|flex|grid)!important`).MatchString(css) || !strings.Contains(css, "table.pdh-split:not([hidden])") || !strings.Contains(css, "tr[data-sp-head]:not([hidden])") {
		t.Error("eine ausgeblendete Tabelle oder Kopfzeile bliebe geteilt zu sehen")
	}
	js := readStatic(t, "../../web/static/ui/pdh-tables.js")
	for _, want := range []string{"attributeFilter: ['class', 'hidden', 'open', 'style']", "W.PDH_HOLDING", "'pdh-hold-end'", "markRow(t, r)"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-tables.js ohne %s", want)
		}
	}
	for _, cls := range []string{"sg-grid", "pl-grid", "mt-cal", "mt-year", "cal-grid", "pm", "tm", "lab-matrix"} {
		if !strings.Contains(js, "."+cls) {
			t.Errorf("Raster .%s wird geteilt", cls)
		}
	}
}

// Bei 200 % am Handy (320 px = 160 Punkte) rücken Kopfzeile und Darstellungsmenü zusammen: Uhr, Benutzermenü und Regler
// bleiben erreichbar, sonst käme man nicht zurück.
func TestLookTinyKeepsClockAndMenu(t *testing.T) {
	app, css := readStatic(t, "../../web/static/ui/pdh-app.js"), readStatic(t, "../../web/static/ui/pdh.css")
	if !strings.Contains(app, "classList.toggle('ui-tiny', lookWin / (lookEffective('scale') / 100) <= 240)") || strings.Count(app, "lookFit()") < 3 {
		t.Error("pdh-app.js: ui-tiny wird nicht beim Laden und bei jeder Änderung gesetzt")
	}
	for _, want := range []string{"html.ui-tiny .ft-top{", "html.ui-tiny .topbar-user{", "html.ui-tiny #user-menu{left:8px;min-width:0!important}", "html.ui-tiny .look-menu .look-step{"} {
		if !strings.Contains(css, want) {
			t.Errorf("pdh.css ohne %q", want)
		}
	}
}

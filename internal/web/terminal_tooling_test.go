package web

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"pdh/internal/core/tooling"
)

// Handscanner am Terminal: nur eine schnelle Folge mit Eingabetaste ist ein Code, langsames Tippen nicht.
func TestTerminalToolingScanKeys(t *testing.T) {
	src, err := os.ReadFile("../../web/static/ui/pdh-tooling-scan.js")
	if err != nil {
		t.Fatal(err)
	}
	runNode(t, "let buf = '', last = 0;\n"+extractJSFuncs(t, src, "toolScanKey")+`
const out = [];
const run = (text, gap, want, what) => {
  let now = last + 5000, got = '';
  for (const k of [...text, 'Enter']) got = toolScanKey(k, now += gap);
  if (got !== want) out.push(what + ': ' + JSON.stringify(got));
};
run('WZ-00012', 10, 'WZ-00012', 'Scanner');
run('https://pdh/werkzeuge/1', 30, 'https://pdh/werkzeuge/1', 'QR');
run('WZ-00012', 250, '', 'von Hand');
run('', 10, '', 'nur Eingabetaste');
run('12', 10, '12', 'kurze Gravur');
run('7', 10, '7', 'einstellige Gravur');
run(' ', 10, '', 'nur Leertaste');
toolScanKey('Shift', last + 5000); 
if (out.length) console.log(out.join('\n'));
`)
}

// Scan ohne Treffer, einstellige Gravur, Uhrzeit: der ganze Schritt „Rein“ mit Tastenfolgen.
func TestToolingScanDOM(t *testing.T) {
	ui := filepath.Join("..", "..", "web", "static", "ui")
	wizNode(t, filepath.Join("testdata", "tooling_scan_dom.js"), filepath.Join(ui, "pdh-tooling-scan.js"), filepath.Join(ui, "pdh-tooling.js"))
}

// Der Verlauf ordnet Kostennachträge in einem Durchgang zu, auch bei sehr vielen Schritten.
func TestToolingCostTargets(t *testing.T) {
	const n = 40000
	out, results := make([]toolingEventRow, n), make([]string, n)
	for i := range out {
		out[i].ID, out[i].Label, out[i].At = strconv.Itoa(i), "L"+strconv.Itoa(i), "A"+strconv.Itoa(i)
	}
	results[0], results[5] = strconv.Itoa(n-1), "fehlt"
	start := time.Now()
	toolingCostTargets(out, results)
	if out[0].ForLabel != "L39999" || out[0].ForAt != "A39999" || out[1].ForLabel != "" || out[5].ForLabel != "" {
		t.Errorf("falsch zugeordnet: %+v", out[0])
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("%s für %d Schritte", d, n)
	}
}

func TestToolingEuro(t *testing.T) {
	for v, want := range map[string]string{"16": "16", "16,5": "16.5", "1.234,56": "1234.56", "0,29": "0.29", "1,10": "1.1", "": "nil", "0": "0", "99999999,99": "9.999999999e+07",
		"0,004": "Fehler", "0,0000001": "Fehler", "0,000": "0", "16,500": "16.5", "16,000000001": "Fehler", "0,07": "0.07", "1,005": "Fehler", "8,": "8", ",5": "0.5", "12,345": "Fehler", "1e5": "Fehler", "0x10": "Fehler", "-1": "Fehler", "abc": "Fehler"} {
		got := "nil"
		if n, err := toolingEuro(v, "Kosten"); err != nil {
			got = "Fehler"
		} else if n != nil {
			got = strconv.FormatFloat(*n, 'g', -1, 64)
		}
		if got != want {
			t.Errorf("%q: %s statt %s", v, got, want)
		}
	}
}

func TestToolingHits(t *testing.T) {
	id := "11111111-2222-3333-4444-555555555555"
	list := []toolingItem{
		{ID: id, Number: "WZ-00001", Engraved: "12", Status: tooling.Stock},
		{ID: "a", Number: "WZ-00012", Engraved: "7", Status: tooling.Stock},
		{ID: "b", Number: "WZ-00013", Engraved: "7", Status: tooling.InUse},
		{ID: "c", Number: "WZ-00014", Engraved: "12", Status: tooling.Retired},
		{ID: "d", Number: "WZ-00015", Engraved: "9", Status: tooling.Retired},
	}
	for code, want := range map[string]int{"12": 1, "7": 2, "9": 1, "wz-00012": 1, "": 0, "WZ": 0, "http://x/werkzeuge/" + id + "?a=1": 1, "http://x/werkzeuge/etiketten": 0} {
		if n := len(toolingHits(list, code)); n != want {
			t.Errorf("%q: %d Treffer statt %d", code, n, want)
		}
	}
	if toolingHits(list, "12")[0].ID != id {
		t.Error("Gravur 12: ausgemustertes Werkzeug geht vor")
	}
}

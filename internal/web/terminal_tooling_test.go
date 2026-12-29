package web

import (
	"os"
	"testing"

	"pdh/internal/core/tooling"
)

// Handscanner am Terminal: nur eine schnelle Folge mit Eingabetaste ist ein Code, langsames Tippen nicht.
func TestTerminalToolingScanKeys(t *testing.T) {
	src, err := os.ReadFile("../../web/static/ui/pdh-tooling-touch.js")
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
toolScanKey('Shift', last + 5000); 
if (out.length) console.log(out.join('\n'));
`)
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

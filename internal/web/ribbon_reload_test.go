package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Tasten, deren Ziel erst nachgeladen wird (0.82.208, Projekt › „Neuer Meilenstein“): Nach dem
// Nachladen prüft das Menüband neu. Ein Grund vom Server (fehlendes Recht) bleibt stehen.
func TestRibbonRecheckAfterReload(t *testing.T) {
	js := uiFile(t, "pdh-frame.js")
	if !strings.Contains(js, "addEventListener('htmx:afterSettle', recCheck)") {
		t.Error("pdh-frame.js prüft nach dem Nachladen nicht neu")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht vorhanden – nur Quelltextprüfung")
	}
	script := jsFunc(t, js, "ribbonOff") + jsFunc(t, js, "ribbonOn") + jsFunc(t, js, "recCheck") + `
const T = s => s, recMark = () => {};
const mk = (attrs, data) => {
  const a = Object.assign({}, attrs), cls = new Set();
  return { dataset: data, a, cls, classList: { add: c => cls.add(c), remove: c => cls.delete(c) },
    getAttribute: k => k in a ? a[k] : null, setAttribute: (k, v) => { a[k] = v; }, removeAttribute: k => { delete a[k]; },
    set title(v) { a.title = v; }, get title() { return a.title || ''; } };
};
const neu = mk({ title: 'Neuer Meilenstein' }, { ribbonArg: 'ms-new' });
// ohne Recht rendert der Server die Taste grau und ohne Aktion
const ohne = mk({ title: 'Dafür fehlt das Recht.', 'aria-disabled': 'true' }, {});
let fields = [];
const $ = () => null;
const $$ = s => s === '[data-rec-field]' ? fields : s === '[data-ribbon-action="rec-focus"]' ? [neu] : [];
const say = w => console.log([w, neu.a['aria-disabled'] || '-', neu.a.title, neu.a['aria-label'] || '-', neu.cls.has('off'), ohne.a['aria-disabled'], ohne.a.title].join('|'));
recCheck(); recCheck(); say('vorher');
fields = [{ dataset: { recField: 'ms-new' } }];
recCheck(); say('nachgeladen');
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, b)
	}
	want := strings.Join([]string{
		"vorher|true|Diese Funktion gibt es hier nicht.| – Diese Funktion gibt es hier nicht.|true|true|Dafür fehlt das Recht.",
		"nachgeladen|-|Neuer Meilenstein|-|false|true|Dafür fehlt das Recht.",
	}, "\n")
	if got := strings.ReplaceAll(strings.TrimSpace(string(b)), "\r", ""); got != want {
		t.Errorf("Menüband nach dem Nachladen:\n%s\nerwartet:\n%s", got, want)
	}
}

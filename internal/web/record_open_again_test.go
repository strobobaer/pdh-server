package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// „Wieder öffnen“ im Browser (pdh-app.js): nur die eigene Adresse, ein Klick = eine Anfrage, danach die
// Detailseite; nach einer Ablehnung ist der Knopf wieder frei (den Grund zeigt die Statusleiste).
func TestOpenAgainScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	app := uiFile(t, "pdh-app.js")
	from := strings.Index(app, "  window.pdhOpenAgain = ")
	to := strings.Index(app, "  document.addEventListener('click', function (e) {\n    var b = e.target && e.target.closest ? e.target.closest('[data-reopen],")
	if from < 0 || to < from {
		t.Fatal("pdhOpenAgain nicht in pdh-app.js")
	}
	script := `
const window = {}, location = { href: '' }; let calls = [], answer;
const fetch = async (u, o) => { calls.push(o.method + ' ' + u); return answer(); };
` + app[from:to] + `
const ID = '00000000-0000-4000-8000-000000000001', U = '/records/fault/' + ID + '/open-again', tick = () => new Promise(r => setTimeout(r, 5));
const run = async (name, url, ans, twice) => {
  calls = []; location.href = ''; answer = ans; const b = { disabled: false };
  window.pdhOpenAgain(url, b); if (twice) window.pdhOpenAgain(url, b); await tick();
  console.log(name + ': ' + calls.length + ' ' + (location.href || '-') + ' ' + (b.disabled ? 'gesperrt' : 'frei'));
};
const yes = u => () => ({ ok: true, json: async () => ({ success: true, url: u }) });
(async () => {
  await run('gut', U, yes('/faults/' + ID), true);
  await run('abgelehnt', U, () => ({ ok: false, json: async () => ({ success: false }) }));
  await run('Netz weg', U, () => { throw new Error('weg'); });
  await run('Anmeldeseite', U, () => ({ ok: true, json: async () => { throw new Error('html'); } }));
  await run('fremdes Ziel', U, yes('//boese.example/'));
  await run('andere Adresse', '/faults/' + ID, yes('/x'));
})();
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := "gut: 1 /faults/00000000-0000-4000-8000-000000000001 gesperrt\nabgelehnt: 1 - frei\nNetz weg: 1 - frei\nAnmeldeseite: 1 - frei\nfremdes Ziel: 1 - frei\nandere Adresse: 0 - frei"
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("Ablauf:\n%s\nerwartet:\n%s", got, want)
	}
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "'rec-open-again': function (arg, el)") {
		t.Error("Menüband führt rec-open-again nicht aus")
	}
}

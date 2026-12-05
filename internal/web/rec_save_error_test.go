package web

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Reiter „Bearbeiten“ an Störung, Ticket und Aufgabe: Wurde nicht gespeichert, steht der Satz der
// Statusleiste da (pdhErrText) – nie der Quelltext einer Seite, auch nicht nach abgelaufener Anmeldung.
func TestRecSaveErrorText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "work_board.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	app := uiFile(t, "pdh-app.js")
	from, to := strings.Index(app, "function pdhErrText("), strings.Index(app, "// pdhReadSome")
	if from < 0 || to < from {
		t.Fatal("pdhErrText und pdhLoggedOut nicht in pdh-app.js")
	}
	script := `
const window = { pdhT: s => s }, location = { href: 'https://pdh.example/faults/1' };
` + app[from:to] + jsFunc(t, string(src), "recErr") + `
const page = '<!DOCTYPE html><html><style>.x{color:var(--red)}</style><body><h1>Leitstand</h1></body></html>';
const r = (status, type, text, more) => recErr(Object.assign({ status, ok: status < 400, redirected: false, url: 'https://pdh.example/x', headers: { get: k => k === 'Content-Type' ? type : (more && more.head && k === 'X-PDH-Error' ? more.head : null) } }, more), text) || '-';
const JS = 'application/json', HT = 'text/html; charset=utf-8', TX = 'text/plain; charset=utf-8';
console.log([
  r(200, HT, page, { redirected: true, url: 'https://pdh.example/global/' }),
  r(200, HT, page, { redirected: true, url: 'https://pdh.example/login?next=x' }),
  r(401, JS, '{"error":"ungültiger token"}'),
  r(403, HT, page),
  r(502, HT, '<html><h1>Bad Gateway</h1></html>'),
  r(500, JS, '{"success":false,"error":"ERROR: relation x (SQLSTATE 42P01)"}'),
  r(409, JS, '{"success":false,"error":"schon erledigt"}'),
  r(200, JS, '{"success":false,"error":"schon erledigt"}'),
  r(403, TX, 'Keine Berechtigung.'),
  r(423, HT, '', { head: encodeURIComponent('Dieser Datensatz ist gesperrt.') }),
  r(200, HT, '<div style="color:var(--red);font-size:12px"><i class="ti ti-x"></i> Anlage nicht gefunden</div>'),
  r(400, HT, '<div>Status fehlt</div>'),
  r(200, HT, '<div style="color:var(--green)">Gespeichert</div>'),
  r(200, JS, '{"success":false}'),
  r(200, JS, '{"success":true,"data":{}}'),
  r(200, HT, page),
].join('\n'));
`
	f := filepath.Join(t.TempDir(), "probe.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, f).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	gone := "Die Anmeldung ist abgelaufen. Bitte neu anmelden."
	want := strings.Join([]string{
		gone, gone, gone,
		"Nicht ausgeführt (Fehler 403)", "Nicht ausgeführt (Fehler 502)", "Nicht ausgeführt (Fehler 500)",
		"Schon erledigt", "Schon erledigt", "Keine Berechtigung.", "Dieser Datensatz ist gesperrt.",
		"Anlage nicht gefunden", "Status fehlt", "-", "Nicht ausgeführt", "-", "-",
	}, "\n")
	if got := strings.TrimSpace(string(out)); got != want {
		t.Errorf("Meldungen:\n%s\nerwartet:\n%s", got, want)
	}
}

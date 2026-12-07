package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// Korrekturrunde nach der Schlussprüfung (Bildschirmschoner Weg 1): Verhaltenstests der Skripte.

// jsPart: Ausschnitt einer Skriptdatei von from (einschließlich) bis to (ausschließlich).
func jsPart(t *testing.T, src, from, to string) string {
	t.Helper()
	src = strings.ReplaceAll(src, "\r\n", "\n")
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("Skript ohne %q", from)
	}
	j := strings.Index(src[i:], to)
	if j < 0 {
		t.Fatalf("Skript ohne %q nach %q", to, from)
	}
	return src[i : i+j]
}

// F2 (N2): Nur ein geladenes und gestartetes pdh-saver.js schaltet den alten Auto-Logout ab. Fehlt das Skript (404
// beim Rollentausch) oder bricht es beim Start ab, meldet pdh-app.js nach der alten Wartezeit ab.
func TestAutoLogoutWithoutSaverScript(t *testing.T) {
	app := readStatic(t, "../../web/static/ui/pdh-app.js")
	code := jsPart(t, app, "function pdhSaverOn()", "\n") + "\n" +
		jsPart(t, app, "// ── Auto-Logout nach Inaktivität", "// Reiter der rechten Seitenleiste")
	runNode(t, `const code = `+jsLit(code)+`;
const out = [];
const eq = (got, want, what) => { if (got !== want) out.push(what + ': ' + got + ' statt ' + want); };
function run(saverOn, saverScript) {
  const timers = [];
  const PDH_BOOT = { saver: { on: saverOn }, idleMinutes: 30, isSystemUser: false, isOverride: false, isAdmin: false };
  const window = { PDH_BOOT, location: '/tickets' };
  if (saverScript) window.pdhSaverActive = () => false;
  const document = { addEventListener() {} };
  new Function('window', 'PDH_BOOT', 'document', 'setTimeout', 'clearTimeout', 'location', 'fetch', 'alert', 'history', 'URLSearchParams', code)(
    window, PDH_BOOT, document, (f, ms) => { timers.push({ f, ms }); return timers.length; }, () => {},
    { search: '', pathname: '/tickets' }, () => Promise.reject(new Error('kein Netz')), () => {}, { replaceState() {} }, URLSearchParams);
  const last = timers[timers.length - 1];
  if (last) last.f();
  return { timers: timers.length, ms: last ? last.ms : 0, loc: window.location };
}
let r = run(true, false);
eq(r.timers > 0 && r.ms, 30 * 60000, 'Schoner an, Skript fehlt: Auto-Logout nach 30 min');
eq(r.loc, '/logout', 'Schoner an, Skript fehlt: abgemeldet');
r = run(true, true);
eq(r.timers, 0, 'Schoner an, Skript gestartet: kein Auto-Logout');
r = run(false, false);
eq(r.loc, '/logout', 'Schoner aus: Auto-Logout wie bisher');
if (out.length) console.log(out.join('\n'));`)
}

// jsLit: Go-Zeichenkette als JavaScript-Literal (JSON ist gültiges JavaScript).
func jsLit(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

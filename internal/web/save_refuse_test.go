package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Dauerhafte Hinweise (Storno, gesperrte PIN, Frist überschritten) sehen aus wie eine Antwort, sind aber keine: Sie
// dürfen ein gelungenes Speichern nicht als „Nicht gespeichert“ melden.
func TestSaveAnswerIgnoresHints(t *testing.T) {
	runNode(t, `
global.window = { addEventListener() {} };
global.document = { addEventListener() {}, querySelectorAll: () => [] };
`+uiFile(t, "pdh-save.js")+`
const el = (text, attrs, pane) => ({ textContent: text, style: {}, getAttribute: (n) => attrs[n] || null, attrs, closest: (s) => (pane && s.indexOf('.rec-pane:not(.active)') >= 0 ? {} : null) });
const page = (...els) => ({ querySelectorAll: (s) => els.filter((e) => { const k = /^\[data-answer="(\w+)"\]$/.exec(s); return k ? e.attrs['data-answer'] === k[1] : s.indexOf(e.attrs.sel) >= 0; }) });
const hint = el('Storniert.', { sel: '.rec-msg.err' }), ok = el('Gespeichert.', { sel: '.rec-msg.ok', 'data-answer': 'ok' });
const err = el('Bitte einen Link angeben.', { sel: '.rec-msg.err', 'data-answer': 'err', 'data-field': 'url' });
const S = window.pdhSave, say = (name, got, want) => { const g = got && (got.bad ? '-' : '+') + got.text; if (g !== want) console.log(name + ': ' + g); };
say('nur Hinweis', S.answer(page(hint), false), null);
say('Hinweis und Erfolg', S.answer(page(hint, ok), false), '+Gespeichert.');
say('Hinweis, sicher abgelehnt', S.answer(page(hint, err), true), '-Bitte einen Link angeben.');
say('Erfolg hat Vorrang', S.answer(page(err, ok), false), '+Gespeichert.');
say('sicher gespeichert', S.answer(page(err), false, true), null);
say('inaktiver Reiter', S.answer(page(el('x', { 'data-answer': 'err', sel: '.rec-msg.err' }, true)), false), null);
`)
}

// Wächter: Gekennzeichnet (data-answer) sind genau die Sätze, die der Server auf ein Absenden schreibt – jede solche
// Meldung einer Seite trägt das Kennzeichen, ein dauerhafter Hinweis nie.
func TestAnswersMarked(t *testing.T) {
	const vars = `(?:SetErr|Err|Error|Errs|Errors|Fail|Msg|Message|Notice|Done|Saved|Note)`
	guard := regexp.MustCompile(`\{\{(?:else )?(?:if|with) \$?f?\.` + vars + `\}\}$`)
	should := regexp.MustCompile(`\{\{(?:if|with) \$?\.(?:Err|Error|Message|Msg)\}\}<(?:div|p)\b([^>]*(?:-msg\b[^"]*(?:err|ok)|alert-(?:error|success))"[^>]*)>`)
	skip := map[string]bool{"chamber_stats.gohtml": true, "forms_instance.gohtml": true} // lesende Seite; .Msg ist dort der Fehler
	n := 0
	for _, pat := range []string{"*.gohtml", "widgets/*.gohtml"} {
		files, err := filepath.Glob(filepath.Join("..", "..", "web", "templates", pat))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			src, name := string(b), filepath.Base(f)
			for i := 0; ; {
				j := strings.Index(src[i:], `data-answer="`)
				if j < 0 {
					break
				}
				i += j
				n++
				if open := strings.LastIndexByte(src[:i], '<'); open < 0 || !guard.MatchString(src[:open]) {
					t.Errorf("%s: data-answer an einem Satz, der keine Antwort ist: %.120s", name, src[max(0, open):])
				}
				i += 10
			}
			if pat != "*.gohtml" || skip[name] {
				continue
			}
			for _, m := range should.FindAllStringSubmatch(src, -1) {
				if !strings.Contains(m[1], "data-answer=") {
					t.Errorf("%s: Antwort ohne data-answer: %.160s", name, m[0])
				}
			}
		}
	}
	if n < 150 {
		t.Errorf("nur %d gekennzeichnete Antworten", n)
	}
}

// data-refuse-stay (pdh-save.js): Lehnt der Server mit einem Satz ab, bleibt das Formular stehen, die Statusleiste nennt den
// Satz und die Seite springt zum Feld; mit Erfolg wechselt sie wie gewohnt.
func TestSaveRefuseStay(t *testing.T) {
	runNode(t, `
const on = {}, told = [];
let focus = '';
const ip = { name: 'ip_address', tagName: 'INPUT', getAttribute: () => null, setAttribute() {}, addEventListener() {}, removeAttribute() {}, scrollIntoView() {}, focus() { focus = 'ip_address'; } };
const form = { id: 'f', tagName: 'FORM', getAttribute: (n) => ({ 'data-refuse-stay': '', action: '/it/1/edit-web', method: 'post' }[n] ?? null), hasAttribute: () => false };
global.window = { addEventListener(n, f) { on[n] = f; }, setGlobalStatus: (...a) => told.push(a) };
global.document = { addEventListener() {}, getElementsByName: (n) => (n === 'ip_address' ? [ip] : []), querySelectorAll: () => [] };
global.location = { href: '/it/1?edit=1' };
global.FormData = class { constructor() { return new Map(); } };
let answer;
global.fetch = () => Promise.resolve(answer);
`+uiFile(t, "pdh-save.js")+`
const send = async () => { let stopped = false; on.submit({ target: form, defaultPrevented: false, preventDefault() { stopped = true; } }); await new Promise((r) => setTimeout(r, 0)); return stopped; };
(async () => {
  const head = { 'X-PDH-Error': encodeURIComponent('„999.1.1“ ist keine gültige IP-Adresse.'), 'X-PDH-Field': 'ip_address' };
  answer = { ok: false, status: 400, url: '/it/1/edit-web', headers: { get: (k) => head[k] || null } };
  if (!await send()) console.log('sendet mit Seitenwechsel');
  if (JSON.stringify(told) !== JSON.stringify([['error', 'Nicht gespeichert', 0, '„999.1.1“ ist keine gültige IP-Adresse.']])) console.log('Statusleiste ' + JSON.stringify(told));
  if (focus !== 'ip_address' || location.href !== '/it/1?edit=1') console.log('Feld ' + focus + ' ' + location.href);
  answer = { ok: true, status: 200, url: '/it/1', headers: { get: () => null } };
  await send();
  if (location.href !== '/it/1' || told.length !== 1) console.log('Erfolg: ' + location.href);
})();
`)
}

// „Abbrechen“ am Druckerformular nimmt nur dessen eigene Ablehnung aus der Statusleiste, nie die Meldung einer anderen Stelle.
func TestPrinterCancelWithdrawsOwnRefusal(t *testing.T) {
	page := readTemplate(t, "printers.gohtml")
	i := strings.Index(page, "function prReset(){")
	j := strings.Index(page, "function prNew(")
	if i < 0 || j < i {
		t.Fatal("prReset/prClose nicht gefunden")
	}
	runNode(t, `
const on = {};
let state = 'ok', line = 'Keine Fehler';
const form = { tagName: 'FORM', reset() {}, querySelectorAll: () => [], getAttribute: (n) => ({ 'data-refuse-stay': '', action: '/admin/printers', method: 'post' }[n] ?? null), hasAttribute: () => false };
const setGlobalStatus = (s, m, p, e) => { if (window.pdhStatusHold && s === 'ok') return; state = s; line = e || (s === 'error' ? m : 'Keine Fehler'); };
global.window = { addEventListener(n, f) { on[n] = f; }, setGlobalStatus };
global.document = { addEventListener(n, f) { on['doc:' + n] = f; }, getElementsByName: () => [], querySelectorAll: () => [],
  getElementById: (id) => ({ 'pr-form': form, 'pr-form-card': {}, 'global-status-footer': { classList: { contains: (c) => c === state } }, 'footer-status-error': { get textContent() { return line; } } }[id] || null) };
global.location = { href: '/admin/printers' };
global.FormData = class { constructor() { return new Map(); } };
global.fetch = () => Promise.resolve({ ok: false, status: 400, url: '/admin/printers', headers: { get: (k) => (k === 'X-PDH-Error' ? 'Name fehlt.' : null) } });
`+uiFile(t, "pdh-save.js")+page[i:j]+`
const refuse = async () => { on.submit({ target: form, defaultPrevented: false, preventDefault() {} }); await new Promise((r) => setTimeout(r, 1)); };
const eq = (want, name) => { if (state + '|' + line !== want) console.log(name + ': ' + state + '|' + line); };
(async () => {
  await refuse(); eq('error|Name fehlt.', 'abgelehnt'); window.pdhStatusHold = true;
  prClose(); eq('ok|Keine Fehler', 'eigene Ablehnung');
  setGlobalStatus('error', 'Nicht gespeichert', 0, 'Anderes Formular'); window.pdhStatusHold = true;
  prClose(); eq('error|Anderes Formular', 'fremder Fehler ohne eigene Ablehnung');
  if (!window.pdhStatusHold) console.log('Halt der fremden Meldung aufgehoben');
  window.pdhStatusHold = false; await refuse(); setGlobalStatus('warn', 'Ungespeichert', 0, '2 Änderungen offen');
  prClose(); eq('warn|2 Änderungen offen', 'spätere Warnung');
  on['doc:invalid']({ target: { form, name: 'name', validationMessage: 'Füllen Sie dieses Feld aus.' } });
  prClose(); eq('ok|Keine Fehler', 'Pflichtfeld leer');
})();
`)
}

// Doppelklick auf einem Formular mit data-refuse-stay: gesendet wird einmal; nach der Antwort (auch ohne Netz) wieder frei.
func TestSaveRefuseStayOnce(t *testing.T) {
	runNode(t, `
const on = {};
const form = { tagName: 'FORM', getAttribute: (n) => ({ 'data-refuse-stay': '', action: '/x', method: 'post' }[n] ?? null), hasAttribute: () => false };
global.window = { addEventListener(n, f) { on[n] = f; }, setGlobalStatus() {} };
global.document = { addEventListener() {}, getElementsByName: () => [], querySelectorAll: () => [] };
form.dataset = { once: 'k1' }; // Einmal-Kennung (request_once.gohtml), beim Absenden vergeben
global.location = { href: '/y' };
global.FormData = class { constructor() { return new Map(); } };
let sent = 0, end;
global.fetch = () => { sent++; return new Promise((ok, no) => { end = { ok, no }; }); };
`+uiFile(t, "pdh-save.js")+`
const submit = () => { let stopped = false; on.submit({ target: form, defaultPrevented: false, preventDefault() { stopped = true; } }); if (!stopped) console.log('Seitenwechsel'); };
(async () => {
  submit(); submit();
  if (sent !== 1) console.log('doppelt gesendet: ' + sent);
  end.ok({ ok: false, status: 400, url: '/x', headers: { get: (k) => (k === 'X-PDH-Error' ? 'Nein' : null) } });
  await new Promise((r) => setTimeout(r, 1));
  if (form.dataset.once) console.log('alte Einmal-Kennung: das berichtigte Absenden bekäme die alte Antwort');
  submit(); submit();
  if (sent !== 2) console.log('nach der Ablehnung: ' + sent);
  end.no(new Error('kein Netz'));
  await new Promise((r) => setTimeout(r, 1));
  submit();
  if (sent !== 3) console.log('ohne Netz nicht freigegeben: ' + sent);
})();
`)
}

// Hält der Browser das Absenden an (Pflichtfeld leer), nennt die Statusleiste das erste Feld – einmal, nicht bei Suchformularen.
func TestSaveInvalidNamesField(t *testing.T) {
	runNode(t, `
const on = {}, told = [];
const form = (m) => ({ getAttribute: (n) => (n === 'method' ? m : null), hasAttribute: () => false });
const field = (f, label) => ({ form: f, name: 'url', labels: [{ textContent: label }], validationMessage: 'Füllen Sie dieses Feld aus.' });
global.window = { setGlobalStatus: (...a) => told.push(a) };
global.document = { addEventListener(n, f) { on[n] = f; }, querySelectorAll: () => [] };
`+uiFile(t, "pdh-save.js")+`
(async () => {
  on.invalid({ target: field(form('get'), 'Suche') });
  on.invalid({ target: field(form('POST'), 'Link zur Quelle *') });
  on.invalid({ target: field(form('POST'), 'Ausgabe') });
  const want = JSON.stringify([['error', 'Bitte prüfen: Link zur Quelle: Füllen Sie dieses Feld aus.']]);
  if (JSON.stringify(told) !== want) console.log(JSON.stringify(told));
  await new Promise((r) => setTimeout(r, 1));
  on.invalid({ target: field(form('POST'), 'Ausgabe') });
  if (told.length !== 2) console.log('zweites Absenden: ' + told.length);
})();
`)
}

// Abgelehnt: Was die Seite danach im Hintergrund nachlädt, überschreibt den Grund nicht mit „Fertig“.
func TestStatusHoldKeepsRefusal(t *testing.T) {
	js := uiFile(t, "pdh-app.js")
	i := strings.Index(js, "function setGlobalStatus(")
	j := strings.Index(js, "// pdhStatusWhat:")
	if i < 0 || j < i {
		t.Fatal("setGlobalStatus nicht gefunden")
	}
	runNode(t, `
const el = () => ({ className: '', textContent: '' }), els = { 'global-status-footer': el(), 'footer-status-text': el(), 'footer-status-error': el() };
global.window = { clearTimeout() {}, setTimeout() {}, setInterval() {} };
global.document = { getElementById: (id) => els[id], documentElement: { classList: { toggle() {} } } };
let globalStatusTimer = null;
const pdhStatus = { said: 0, value: 0 }, pdhStatusRender = () => {}, pdhStatusStopCreep = () => {};
`+js[i:j]+`
const text = () => els['footer-status-text'].textContent;
setGlobalStatus('error', 'Nicht gespeichert', 0, 'Grund');
window.pdhStatusHold = true;
setGlobalStatus('busy', 'Lade'); setGlobalStatus('ok', 'Fertig');
if (text() !== 'Nicht gespeichert' || els['footer-status-error'].textContent !== 'Grund') console.log('überschrieben: ' + text());
setGlobalStatus('error', 'Netzwerkfehler');
if (text() !== 'Netzwerkfehler') console.log('neuer Fehler verdeckt');
window.pdhStatusHold = false;
setGlobalStatus('ok', 'Fertig');
if (text() !== 'Fertig') console.log('hängt: ' + text());
`)
}

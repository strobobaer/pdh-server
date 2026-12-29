package web

import "testing"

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

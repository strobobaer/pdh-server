// pdhImage.submitForm aus web/static/ui/pdh-image.js mit gespielten Teilen (Aufruf: node image_submit_form.js <pdh-image.js>).
// Je Formular nur ein Upload gleichzeitig; 413 mit HTML wird zur übersetzten Meldung mit Dateiname, das Feld ist
// danach leer und das Formular wieder frei.
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

function make() {
  const env = { fetches: [], errors: [], nav: [], resolve: null };
  const input = { type: 'file', name: 'avatar', disabled: false, value: 'C:\\fakepath\\a.jpg', files: [{ name: 'a.jpg', size: 1000 }],
    getAttribute() { return null; }, hasAttribute() { return false; } };
  const button = { disabled: false };
  env.input = input; env.button = button;
  env.form = { action: '/users/1/avatar', method: 'post',
    querySelectorAll(sel) { return sel === 'input[type=file]' ? [input] : sel.indexOf('submit') >= 0 ? [button] : []; } };
  const win = {
    document: { addEventListener() {} },
    PDH_BOOT: {},
    FormData: class { constructor(f) { this.form = f; this.enabledAtCreation = !input.disabled; } },
    fetch(url, opt) { env.fetches.push([url, opt]); return new Promise(r => { env.resolve = r; }); },
    showGlobalError(title, text) { env.errors.push(title + '|' + text); },
    location: { href: 'http://x/page', assign(u) { env.nav.push(u); }, reload() { env.nav.push('reload'); } },
    pdhT: s => s,
  };
  win.window = win;
  env.win = win;
  vm.runInNewContext(fs.readFileSync(process.argv[2], 'utf8'), win);
  return env;
}
const tick = () => new Promise(r => setImmediate(r));
const html413 = () => ({ ok: false, status: 413, headers: { get: () => null } });

(async () => {
  // 1) zwei schnelle Aufrufe: nur ein fetch; Feld und Knopf sind gesperrt, die Daten wurden vorher gelesen
  let e = make();
  assert.strictEqual(e.win.pdhImage.submitForm(e.form), true);
  assert.strictEqual(e.win.pdhImage.submitForm(e.form), true);
  assert.strictEqual(e.fetches.length, 1);
  assert.strictEqual(e.input.disabled, true); assert.strictEqual(e.button.disabled, true);
  assert.strictEqual(e.fetches[0][1].body.enabledAtCreation, true, 'FormData muss vor dem Sperren entstehen');
  // 2) Antwort 413 mit HTML: Meldung über failText mit Dateiname, Feld geleert, Sperre frei
  e.resolve(html413()); await tick(); await tick();
  assert.strictEqual(e.errors.length, 1);
  assert.ok(/zu groß/.test(e.errors[0]) && e.errors[0].includes('a.jpg'), e.errors[0]);
  assert.strictEqual(e.input.value, ''); assert.strictEqual(e.input.disabled, false); assert.strictEqual(e.button.disabled, false);
  assert.strictEqual(e.form.pdhUploading, false);
  // 3) danach ist ein neuer Upload wieder möglich
  e.input.files = [{ name: 'b.jpg', size: 10 }];
  e.win.pdhImage.submitForm(e.form); assert.strictEqual(e.fetches.length, 2);
  // 4) Erfolg mit Weiterleitung: Wechsel auf die Zieladresse, kein Fehler
  e.resolve({ ok: true, status: 200, redirected: true, url: 'http://x/done', headers: { get: () => null } }); await tick(); await tick();
  assert.deepStrictEqual(e.nav, ['http://x/done']); assert.strictEqual(e.errors.length, 1);
  // 5) Netzwerkfehler: Meldung, Sperre frei
  e = make(); e.win.pdhImage.submitForm(e.form);
  const rej = e.resolve; e.fetches.length = 0;
  e.win.fetch = () => Promise.reject(new Error('weg'));
  e.form.pdhUploading = false; e.input.disabled = false;
  e.win.pdhImage.submitForm(e.form); await tick(); await tick();
  assert.ok(e.errors.length === 1 && e.errors[0].includes('weg')); assert.strictEqual(e.form.pdhUploading, false);
  console.log('ok');
})().catch(err => { console.error(err); process.exit(1); });

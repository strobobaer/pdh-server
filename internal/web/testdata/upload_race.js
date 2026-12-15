// Wettlauf zwischen Auswahl und Hochladen (pdh-attachments.js, pdh-upload.js): Aufruf
// node upload_race.js <pdh-image.js> <pdh-attachments.js> <pdh-upload.js>
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

function makeCtx(files) {
  const w = { PDH_BOOT: { upload: {} }, PDH_LOCALE: 'de-DE', errors: [], statuses: [] };
  w.window = w; w.addEventListener = () => {}; w.setTimeout = setTimeout; w.clearTimeout = clearTimeout; w.setInterval = () => 0; w.matchMedia = () => ({ matches: false, addEventListener() {} }); w.navigator = {}; w.console = console; w.Promise = Promise; w.Date = Date;
  w.pdhT = s => s;
  w.showGlobalError = (a, b) => w.errors.push(a + '|' + b);
  w.setGlobalStatus = () => {};
  w.localStorage = { getItem: () => '' };
  w.FormData = class { constructor() { this.m = []; } append(k, v) { this.m.push([k, v]); } getAll(k) { return this.m.filter(x => x[0] === k).map(x => x[1]); } };
  w.document = { cookie: 'pdh_token=t', addEventListener() {}, getElementById: () => null, querySelector: () => null, querySelectorAll: () => [], documentElement: { dataset: {}, classList: { add() {}, remove() {}, toggle() {} }, style: {} }, body: { dataset: {} } };
  w.pendingFetch = null;
  // fetch bleibt offen, bis der Test die Antwort liefert
  w.fetch = () => new Promise(res => { w.pendingFetch = res; });
  for (const f of files) vm.runInNewContext(fs.readFileSync(f, 'utf8'), w);
  return w;
}
const file = n => ({ name: n, size: 10 });
const res413 = () => ({ status: 413, ok: false, headers: { get: () => null }, json: async () => { throw new Error('HTML'); } });
const tick = () => new Promise(r => setImmediate(r));

(async () => {
  const [img, att, up] = process.argv.slice(2);

  for (const [label, script] of [['pdh-attachments.js', att], ['pdh-upload.js', up]]) {
    // 1) alte Antwort kommt, nachdem eine neue Auswahl getroffen wurde: das Feld der neuen Auswahl bleibt, die Namen sind die der alten Anfrage
    let w = makeCtx([img, script]);
    const input = { files: [file('alt.jpg')], value: 'alt', pdhGen: 1, dataset: {} };
    const p = w.uploadFiles(input, 'ticket', '1');
    await tick();
    input.pdhGen = 2; input.files = [file('neu.jpg')]; input.value = 'neu'; // neue Auswahl (change)
    if (script === up) input.dataset.saverIgnore = undefined;
    w.pendingFetch(res413());
    await p.catch(() => {});
    await tick();
    assert.strictEqual(input.value, 'neu', label + ': eine alte Antwort darf die neue Auswahl nicht leeren');
    const msg = w.errors.join('\n');
    assert.ok(/alt\.jpg/.test(msg) && !/neu\.jpg/.test(msg), label + ': Namen der alten Anfrage, nicht des Feldes: ' + msg);
    assert.ok(/für den Server zu groß/.test(msg), label + ': übersetzter Satz');

    // 2) ohne neue Auswahl: das Feld wird nach dem Fehlschlag geleert (nur pdh-attachments.js; pdh-upload.js lässt es stehen)
    w = makeCtx([img, script]);
    const inp2 = { files: [file('a.jpg')], value: 'a', pdhGen: 1, dataset: {} };
    const p2 = w.uploadFiles(inp2, 'ticket', '1');
    await tick();
    w.pendingFetch(res413());
    await p2.catch(() => {});
    await tick();
    if (script === att) assert.strictEqual(inp2.value, '', label + ': Feld nach dem Fehlschlag geleert');
    else assert.strictEqual(inp2.value, 'a', label + ': Feld bleibt');
  }
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });

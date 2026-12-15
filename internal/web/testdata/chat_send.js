// Chat: send() aus web/templates/chat.gohtml mit gespielten Teilen (Aufruf: node chat_send.js <chat.gohtml>).
// Die Antwort leert Text, Erwähnungen und Antwortbezug nur, wenn Chat, Absendenummer und Änderungsnummer des
// Entwurfs seit dem Absenden gleich sind; die gesendeten Dateien entfernt sie immer, neue bleiben.
'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

const src = fs.readFileSync(process.argv[2], 'utf8');
const a = src.indexOf('function touch(){'), tEnd = src.indexOf('\n', a);
const b = src.indexOf('let sending = false;'), c = src.indexOf('let lastTyping');
assert.ok(a > 0 && b > 0 && c > b, 'Ausschnitt nicht gefunden');
const code = src.slice(a, tEnd) + '\n' + src.slice(b, c);

function make() {
  const env = { log: [], resolve: null };
  env.S = { current: 'c1', pendingFiles: [], mentionIds: new Set(), editing: null, replyTo: null, msgs: {}, preparing: 0 };
  env.composer = { value: '', focus() {} };
  env.btn = { disabled: false };
  env.$ = () => env.btn;
  env.api = () => new Promise(r => { env.resolve = r; });
  env.FormData = class { constructor() { this.f = []; } append(k, v) { this.f.push([k, v]); } };
  env.upsertMessage = () => {}; env.renderPending = () => {}; env.renderBanner = () => {}; env.renderMessages = () => {};
  env.onConvMessage = () => {}; env.toast = m => env.log.push(m); env.userName = () => 'Ann'; env.autosize = () => {};
  env.window = env;
  vm.runInNewContext(code + '\nthis.send = send; this.touch = touch;', env);
  return env;
}
const tick = () => new Promise(r => setImmediate(r));
const file = n => ({ name: n, size: 1 });

(async () => {
  // 1) nichts geändert: Entwurf wird geleert, gesendete Datei entfällt
  let e = make(); e.composer.value = 'Hallo'; e.S.replyTo = 'm1'; e.S.mentionIds.add('u1'); const f1 = file('a.pdf'); e.S.pendingFiles = [f1];
  let p = e.send(); e.resolve({ id: 'm' }); await p;
  assert.strictEqual(e.composer.value, ''); assert.strictEqual(e.S.replyTo, null); assert.strictEqual(e.S.mentionIds.size, 0); assert.deepStrictEqual(e.S.pendingFiles, []);
  // 2) währenddessen weitergetippt: Text, Erwähnungen und Antwortbezug bleiben
  e = make(); e.composer.value = 'Hallo'; e.S.replyTo = 'm1'; e.S.mentionIds.add('u1');
  p = e.send(); e.composer.value = 'Hallo Welt'; e.touch(); e.resolve({ id: 'm' }); await p;
  assert.strictEqual(e.composer.value, 'Hallo Welt'); assert.strictEqual(e.S.replyTo, 'm1'); assert.strictEqual(e.S.mentionIds.size, 1);
  // 3) währenddessen anderer Antwortbezug oder neue Erwähnung (ohne Text zu ändern): alles bleibt
  e = make(); e.composer.value = 'Hallo'; e.S.replyTo = 'm1';
  p = e.send(); e.S.replyTo = 'm2'; e.touch(); e.resolve({ id: 'm' }); await p;
  assert.strictEqual(e.composer.value, 'Hallo'); assert.strictEqual(e.S.replyTo, 'm2');
  // 4) Chatwechsel während des Sendens: Entwurf des anderen Chats bleibt
  e = make(); e.composer.value = 'Hallo';
  p = e.send(); e.S.current = 'c2'; e.composer.value = 'anderer Entwurf'; e.resolve({ id: 'm' }); await p;
  assert.strictEqual(e.composer.value, 'anderer Entwurf');
  // 5) Anhang während des Sendens geändert (kein touch, wie addFiles/unfile): neue Datei bleibt, gesendete entfällt,
  //    der gesendete Text ist danach leer (er geht nicht ein zweites Mal mit)
  e = make(); e.composer.value = 'Hallo'; const g1 = file('g1.pdf'), g2 = file('g2.pdf'); e.S.pendingFiles = [g1];
  p = e.send(); e.S.pendingFiles.push(g2); e.resolve({ id: 'm' }); await p;
  assert.deepStrictEqual(e.S.pendingFiles.map(f => f.name), ['g2.pdf']); assert.strictEqual(e.composer.value, '');
  // 5b) Anhang während des Sendens entfernt: Text trotzdem leer
  e = make(); e.composer.value = 'Hallo'; const h1 = file('h1.pdf'), h2 = file('h2.pdf'); e.S.pendingFiles = [h1];
  p = e.send(); e.S.pendingFiles = [h1, h2]; e.S.pendingFiles.splice(1, 1); e.resolve({ id: 'm' }); await p;
  assert.deepStrictEqual(e.S.pendingFiles, []); assert.strictEqual(e.composer.value, '');
  // 6) die Epoche (laufende Aufbereitung) wird beim Senden nicht angefasst
  e = make(); e.composer.value = 'x'; e.S.epoch = 7; p = e.send(); e.resolve({ id: 'm' }); await p;
  assert.strictEqual(e.S.epoch, 7);
  // 7) fortlaufende Nummer je Absenden
  e = make(); e.composer.value = 'a'; p = e.send(); e.resolve({ id: 'm' }); await p; const s1 = e.S.sendSeq;
  e.composer.value = 'b'; p = e.send(); e.resolve({ id: 'm' }); await p;
  assert.strictEqual(e.S.sendSeq, s1 + 1);
  console.log('ok');
})().catch(err => { console.error(err); process.exit(1); });

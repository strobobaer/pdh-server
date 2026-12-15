// Verhalten des Lesebereichs unter dem Board in pdh-board.js (TestBoardReaderBehaviour).
// Aufruf: node board_reader_dom.js <pdh-board.js> <fixtures.json>. Das HTML stammt aus der echten
// Vorlage widgets/work_board.gohtml (Tab "board"); pdhFeed ist eine Attrappe, die die Aufrufe merkt.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const dom = require('./script_dom.js');
const assert = require('assert');
const F1 = '11111111-1111-4111-8111-111111111111', F2 = '22222222-2222-4222-8222-222222222222';
Object.defineProperty(dom.Node.prototype, 'parentNode', { get() { return this.parent; } });

function load(page, withFeed) {
  const { body, document } = dom.open(page);
  const listeners = {};
  document.addEventListener = (t, f) => { (listeners[t] = listeners[t] || []).push(f); };
  document.querySelectorAll = s => body.querySelectorAll(s);
  document.readyState = 'complete';
  const calls = [];
  const location = { href: '', reload() {} };
  const window = { pdhT: s => s, setGlobalStatus() {}, pdhLoadSortable() {} };
  if (withFeed) window.pdhFeed = { open: (h, k, id) => { calls.push('open:' + k + ':' + id); return Promise.resolve(true); }, close: h => { calls.push('close'); } };
  new Function('window', 'document', 'location', script)(window, document, location);
  return { window, body, calls, location, board: body.querySelector('.wa-board'), reader: () => body.querySelector('.wa-board-reader') };
}
const click = (n, extra) => n.fire('click', Object.assign({ button: 0 }, extra));

// ── Wirt entsteht, Klick auf den Titel liest (statt zu navigieren), ein anderer wechselt ──
{
  const p = load(fx.full, true);
  assert.ok(p.reader(), 'Lesebereich unter dem Board');
  assert.strictEqual(p.reader().hidden, true, 'anfangs verborgen');
  const link1 = p.body.querySelector('.wa-card[data-id="' + F1 + '"] .wa-card-link');
  const e = click(link1);
  assert.ok(e.prevented, 'Klick auf den Titel navigiert nicht');
  assert.deepStrictEqual(p.calls, ['open:fault:' + F1 + '']);
  assert.strictEqual(p.reader().hidden, false);
  assert.strictEqual(p.reader().querySelector('.wa-board-reader-open').getAttribute('href'), '/faults/' + F1);
  click(link1);
  assert.deepStrictEqual(p.calls, ['open:fault:' + F1 + ''], 'dieselbe Karte lädt nicht noch einmal');
  click(p.body.querySelector('.wa-card[data-id="' + F2 + '"] .wa-card-link'));
  assert.deepStrictEqual(p.calls, ['open:fault:' + F1 + '', 'open:fault:' + F2 + '']);
  assert.ok(!p.body.querySelector('.wa-card[data-id="' + F1 + '"]').classList.contains('wa-reading'), 'nur eine Karte liest');
  // Strg+Klick und Knöpfe lassen den Browser machen
  const e2 = click(link1, { ctrlKey: true });
  assert.ok(!e2.prevented, 'Strg+Klick öffnet normal');
  assert.deepStrictEqual(p.calls, ['open:fault:' + F1 + '', 'open:fault:' + F2 + '']);
  const fin = p.body.querySelector('.wa-card[data-id="' + F1 + '"] .cw-finish');
  click(fin);
  assert.deepStrictEqual(p.calls, ['open:fault:' + F1 + '', 'open:fault:' + F2 + ''], 'Fertigstellen-Knopf liest nicht');
  // Doppelklick öffnet die Detailseite, Schließen räumt auf
  p.body.querySelector('.wa-card[data-id="' + F2 + '"] .wa-card-link').fire('dblclick');
  assert.strictEqual(p.location.href, '/faults/' + F2);
  click(p.reader().querySelector('.wa-board-reader-close'));
  assert.strictEqual(p.reader().hidden, true);
  assert.strictEqual(p.calls[p.calls.length - 1], 'close');
  assert.ok(!p.body.querySelector('.wa-card[data-id="' + F2 + '"]').classList.contains('wa-reading'));
}

// ── Auswahl: eine gewählte Karte liest, zwei zeigen die Zahl, Abwahl schließt ──
{
  const p = load(fx.full, true);
  const box1 = p.body.querySelector('.wa-card[data-id="' + F1 + '"] .wa-sel-box');
  box1.checked = true; box1.attrs.checked = '';
  box1.fire('change');
  assert.deepStrictEqual(p.calls, ['open:fault:' + F1 + ''], 'eine Auswahl öffnet den Vorgang');
  assert.strictEqual(p.reader().hidden, false);
  // zweite Karte mit Kästchen gibt es im Test-HTML nicht; also zweite Karte von Hand auswählen
  const c2 = p.body.querySelector('.wa-card[data-id="' + F2 + '"]');
  c2.classList.add('wa-selected');
  p.board.__waBulkSync();
  assert.strictEqual(p.calls[p.calls.length - 1], 'close', 'bei zwei Karten kein Baustein');
  assert.strictEqual(p.reader().querySelector('.wa-board-reader-n').textContent, '2 Vorgänge gewählt');
  assert.strictEqual(p.reader().querySelector('.wa-board-reader-open').hidden, true);
  c2.classList.remove('wa-selected');
  box1.checked = false; delete box1.attrs.checked;
  p.body.querySelector('.wa-card[data-id="' + F1 + '"]').classList.remove('wa-selected');
  p.board.__waBulkSync();
  assert.strictEqual(p.reader().hidden, true, 'ohne Auswahl und ohne gelesene Karte verborgen');
}

// ── Codex 2/5: gemischte Auswahl (ein lesbarer Vorgang + eine nicht lesbare Karte) zählt die ganze Auswahl ──
{
  const p = load(fx.full, true);
  const c1 = p.body.querySelector('.wa-card[data-id="' + F1 + '"]');
  const cp = p.body.querySelector('.wa-card[data-id="plan:u1"]');
  c1.classList.add('wa-selected');
  cp.classList.add('wa-selected');
  p.board.__waBulkSync();
  assert.strictEqual(p.calls.indexOf('open:fault:' + F1), -1, 'gemischte Auswahl liest nicht den einen Vorgang');
  assert.strictEqual(p.reader().hidden, false);
  assert.strictEqual(p.reader().querySelector('.wa-board-reader-n').textContent, '2 Vorgänge gewählt');
  assert.strictEqual(p.reader().querySelector('.wa-board-reader-open').hidden, true);
}
// ── ohne pdhFeed (klassischer Rahmen) und ohne Verschieberecht ──
{
  const p = load(fx.full, false);
  assert.strictEqual(p.reader(), null, 'ohne pdh-feed.js kein Lesebereich');
  const e = click(p.body.querySelector('.wa-card[data-id="' + F1 + '"] .wa-card-link'));
  assert.ok(!e.prevented, 'klassisch navigiert der Titel wie bisher');
  const q = load(fx.plain, true);
  assert.ok(q.reader(), 'auch ohne Verschieberecht ein Lesebereich');
  click(q.body.querySelector('.wa-card[data-id="' + F2 + '"] .wa-card-link'));
  assert.deepStrictEqual(q.calls, ['open:fault:' + F2 + '']);
}
// ── K2: Karten ohne echte Kennung (anstehende Wartung ohne Auftrag, Rüstzeit) lesen nicht: normal navigieren ──
{
  const p = load(fx.full, true);
  const e = click(p.body.querySelector('.wa-card[data-id="plan:u1"] .wa-card-link'));
  assert.ok(!e.prevented, 'Karte ohne echte Kennung navigiert wie gewohnt');
  assert.deepStrictEqual(p.calls, [], 'kein Lesebereich dafür');
  assert.strictEqual(p.reader().hidden, true);
  const box = p.body.querySelector('.wa-card[data-id="plan:u1"] .wa-sel-box');
  if (box) { box.checked = true; box.attrs.checked = ''; box.fire('change'); assert.deepStrictEqual(p.calls, [], 'auch gewählt kein Lesebereich'); }
}
console.log('ok');
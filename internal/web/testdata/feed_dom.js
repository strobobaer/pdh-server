// Verhalten von pdh-feed.js gegen die Attrappe des DOM (TestFeedScriptBehaviour).
// Aufruf: node feed_dom.js <pdh-feed.js> <fixtures.json>. Das HTML stammt aus der echten Vorlage
// widgets/work_feed.gohtml.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const dom = require('./script_dom.js'), tick = dom.tick;
const assert = require('assert');

function load(matches) {
  const { body, document } = dom.open('<div id="host"></div><div id="host2"></div>');
  const calls = [], processed = [];
  if (!document.addEventListener) document.addEventListener = () => {}; // Klick-Delegation: Verdrahtung prüft der Go-Test
  const window = {
    pdhT: s => s,
    matchMedia: q => ({ matches: matches(q) }),
    htmx: { process: n => processed.push(n) },
    fetch: (url, opt) => new Promise(ok => {
      calls.push({ url, opt, answer: (status, text) => { ok({ ok: status < 400, status, text: async () => text }); return tick(); } });
    }),
  };
  new Function('window', 'document', script)(window, document);
  return { window, document, body, calls, processed, host: body.querySelector('#host'), host2: body.querySelector('#host2') };
}
const feedFor = id => fx.feed.replace(/data-wa-feed-for="[^"]*"/, 'data-wa-feed-for="' + id + '"');

(async () => {
  // ── Umschaltpunkt 1200 px ──
  let p = load(q => q === '(min-width:1200px)');
  assert.strictEqual(p.window.pdhFeed.wide(), true, 'breit ab 1200 px');
  p = load(() => false);
  assert.strictEqual(p.window.pdhFeed.wide(), false, 'schmal unter 1200 px');

  // ── open lädt den Baustein, htmx wird angeschlossen ──
  p = load(() => true);
  const A = 'idA', B = 'idB';
  const a = p.window.pdhFeed.open(p.host, 'ticket', A);
  assert.strictEqual(p.calls[0].url, '/work/ticket/idA/feed');
  assert.ok(p.host.textContent.includes('Lädt'), 'zeigt Lädt …');
  await p.calls[0].answer(200, feedFor(A));
  assert.strictEqual(await a, true);
  assert.ok(p.host.querySelector('.wa-feed'), 'Baustein im Wirt');
  assert.strictEqual(p.processed.length, 1, 'htmx.process aufgerufen');

  // ── A dann B, Antwort A kommt nach B: Wirt zeigt B ──
  p = load(() => true);
  const first = p.window.pdhFeed.open(p.host, 'ticket', A);
  const second = p.window.pdhFeed.open(p.host, 'fault', B);
  await p.calls[1].answer(200, feedFor(B));
  await p.calls[0].answer(200, feedFor(A));
  assert.strictEqual(await second, true);
  assert.strictEqual(await first, false, 'veraltete Antwort verworfen');
  assert.strictEqual(p.host.querySelector('.wa-feed').getAttribute('data-wa-feed-for'), B);
  assert.strictEqual(p.processed.length, 1);

  // ── umgekehrte Reihenfolge der Antworten ──
  p = load(() => true);
  const f1 = p.window.pdhFeed.open(p.host, 'ticket', A);
  const f2 = p.window.pdhFeed.open(p.host, 'ticket', B);
  await p.calls[0].answer(200, feedFor(A));
  await p.calls[1].answer(200, feedFor(B));
  await f1; await f2;
  assert.strictEqual(p.host.querySelector('.wa-feed').getAttribute('data-wa-feed-for'), B);

  // ── Wirte sind unabhängig ──
  p = load(() => true);
  const h1 = p.window.pdhFeed.open(p.host, 'ticket', A);
  const h2 = p.window.pdhFeed.open(p.host2, 'ticket', B);
  await p.calls[1].answer(200, feedFor(B));
  await p.calls[0].answer(200, feedFor(A));
  await h1; await h2;
  assert.strictEqual(p.host.querySelector('.wa-feed').getAttribute('data-wa-feed-for'), A);
  assert.strictEqual(p.host2.querySelector('.wa-feed').getAttribute('data-wa-feed-for'), B);

  // ── close leert und verwirft die laufende Anfrage ──
  p = load(() => true);
  const c = p.window.pdhFeed.open(p.host, 'ticket', A);
  p.window.pdhFeed.close(p.host);
  await p.calls[0].answer(200, feedFor(A));
  assert.strictEqual(await c, false);
  assert.strictEqual(p.host.querySelector('.wa-feed'), null, 'nach close nichts eingesetzt');
  assert.ok(p.host.hidden, 'Wirt versteckt');

  // ── Fehler: Statuscode, fremde Seite (Anmeldeseite), falsche Kennung ──
  for (const [status, text] of [[404, ''], [200, '<html><form>Anmelden</form></html>'], [200, feedFor('idX')]]) {
    p = load(() => true);
    const r = p.window.pdhFeed.open(p.host, 'ticket', A);
    await p.calls[0].answer(status, text);
    assert.strictEqual(await r, false);
    assert.strictEqual(p.host.querySelector('.wa-feed'), null);
    assert.ok(p.host.textContent.includes('konnten nicht geladen werden'), 'Fehlertext');
  }

  // ── Lösung eingetragen: Frage „Vorgang jetzt beenden?“ ──
  const askIn = () => {
    const q = load(() => true);
    const done = [];
    q.window.pdhComplete = (kind, id, cb, o) => done.push({ kind, id, cb, o });
    q.host.setAttribute('data-feed-host', '');
    q.host.innerHTML = fx.ask;
    const feed = q.host.querySelector('.wa-feed');
    return Object.assign(q, { done, feed, dlg: feed.querySelector('dialog.wa-feed-ask') });
  };
  p = askIn();
  assert.strictEqual(p.window.pdhFeed.ask(p.feed), true, 'Frage erscheint');
  assert.ok('open' in p.dlg.attrs, 'Dialog offen');
  p.dlg.querySelector('[data-ask="yes"]').click();
  assert.strictEqual(p.done.length, 1, 'Ja startet den Assistenten');
  assert.strictEqual(p.done[0].kind, 'ticket');
  assert.strictEqual(p.done[0].id, 'idA');
  assert.strictEqual(p.done[0].o.comment, 'Lichtschranke neu justiert', 'Lösung vorbelegt');
  assert.ok(!('open' in p.dlg.attrs), 'Dialog nach Ja zu');
  p.done[0].cb(); // Vorgang erledigt: Baustein wird neu geladen
  assert.strictEqual(p.calls[p.calls.length - 1].url, '/work/ticket/idA/feed');
  assert.strictEqual(p.window.pdhFeed.ask(p.feed), false, 'Frage nur einmal');

  p = askIn();
  p.window.pdhFeed.ask(p.feed);
  p.dlg.querySelector('[data-ask="no"]').click();
  assert.strictEqual(p.done.length, 0, 'Nein ruft nichts');
  assert.ok(!('open' in p.dlg.attrs), 'Dialog nach Nein zu');
  assert.strictEqual(p.calls.length, 0);

  p = askIn();
  p.window.pdhFeed.ask(p.feed);
  p.dlg.fire('cancel'); // Esc
  assert.strictEqual(p.done.length, 0, 'Esc = Nein');
  assert.ok(!('open' in p.dlg.attrs), 'Dialog nach Esc zu');

  // ohne data-can-complete (Recht fehlt, erledigt, archiviert) oder ohne Lösung: keine Frage
  p = askIn();
  p.feed.removeAttribute('data-can-complete');
  assert.strictEqual(p.window.pdhFeed.ask(p.feed), false, 'ohne Recht keine Frage');
  assert.ok(!('open' in p.dlg.attrs));
  p = askIn();
  p.feed.setAttribute('data-posted', 'comment');
  assert.strictEqual(p.window.pdhFeed.ask(p.feed), false, 'Kommentar fragt nicht');
  p = load(() => true); // normaler Baustein ohne Dialog
  p.host.innerHTML = fx.feed;
  assert.strictEqual(p.window.pdhFeed.ask(p.host.querySelector('.wa-feed')), false);

  // ── Adresse: nur Buchstaben, Ziffern, _ und - ──
  p = load(() => true);
  p.window.pdhFeed.open(p.host, 'ticket', '../x?y');
  assert.strictEqual(p.calls[0].url, '/work/ticket/xy/feed');
  console.log('ok');
})().catch(e => { console.error(e); process.exit(1); });

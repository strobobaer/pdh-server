// Verhalten der Kacheln und der Anmeldung in pdh-feed.js (TestFeedTilesScriptBehaviour).
// Aufruf: node feed_tiles_dom.js <pdh-feed.js> <fixtures.json>. Das HTML der Kacheln und des Bausteins
// stammt aus den echten Vorlagen (widgets/dashboard_widgets.gohtml, widgets/work_feed.gohtml).
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const dom = require('./script_dom.js'), tick = dom.tick;
const assert = require('assert');

function load(page, withHtmx) {
  const { body, document } = dom.open(page);
  const listeners = {};
  document.addEventListener = (t, f) => { (listeners[t] = listeners[t] || []).push(f); };
  const calls = [];
  const window = {
    pdhT: s => s,
    location: { href: '' },
    matchMedia: () => ({ matches: false }),
    fetch: (url, opt) => new Promise((ok, no) => {
      calls.push({ url, opt, answer: (status, text) => { ok({ ok: status < 400, status, text: async () => text }); return tick(); }, fail: err => no(err) });
    }),
  };
  if (withHtmx) window.htmx = { process() {} };
  new Function('window', 'document', script)(window, document);
  // Ereignis wie der Browser: zuerst am Ziel (Fensterblasen), dann die Zuhörer am document
  const fire = (type, target, extra) => {
    const e = Object.assign({ type, target, button: 0, preventDefault() { this.prevented = true; } }, extra);
    (listeners[type] || []).forEach(f => f(e));
    return e;
  };
  return { window, body, calls, fire, host: body.querySelector('[data-feed-host]') };
}
const feedFor = (id, text) => fx.feed.replace(/data-wa-feed-for="[^"]*"/, 'data-wa-feed-for="' + id + '"') + (text || '');
const tile = (p, kind) => p.body.querySelector('a.dw-li[data-feed-kind="' + kind + '"]');
const inner = a => a.querySelector('.t');

(async () => {
  // ── einfacher Klick liest; Baustein und „Öffnen“ (Berührung kennt keinen Doppelklick) ──
  let p = load(fx.tiles);
  assert.ok(p.host && p.host.hidden, 'Wirt anfangs verborgen');
  const a = tile(p, 'ticket');
  let e = p.fire('click', inner(a));
  assert.ok(e.prevented, 'Klick auf die Kachel navigiert nicht');
  assert.strictEqual(p.calls.length, 1);
  assert.strictEqual(p.calls[0].url, '/work/ticket/7/feed?link=1', 'Kachel: der Baustein bringt den Verweis „Öffnen“ mit');
  assert.strictEqual(p.calls[0].opt.headers.Authorization, undefined, 'Cookie-Anmeldung ohne Token-Kopf');
  assert.strictEqual(p.host.hidden, false);
  assert.ok(a.classList.contains('wa-reading'), 'gelesene Kachel markiert');
  await p.calls[0].answer(200, feedFor('7'));
  assert.ok(p.host.querySelector('.wa-feed'), 'Baustein eingesetzt');
  const open = p.host.querySelector('.wa-feed-open');
  assert.ok(open && open.getAttribute('href') === '/tickets/7', 'Verweis „Öffnen“ zur Seite des Vorgangs');
  // Codex 7: der Verweis ist Teil des Bausteins und bleibt nach dem Absenden (auch bei Abweisung) erhalten
  const tform = p.host.querySelector('form.wa-feed-add');
  assert.ok(/\?link=1$/.test(tform.getAttribute('hx-post')) && /\?link=1$/.test(tform.getAttribute('action')), 'Formular sendet link=1 mit');
  tform.querySelector('textarea').value = 'Hinweis';
  e = p.fire('submit', tform);
  assert.ok(e.prevented);
  const post = p.calls[p.calls.length - 1];
  assert.ok(/\/work\/ticket\/[^/]+\/feed\?link=1$/.test(post.url), post.url);
  assert.ok(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(post.opt.headers['X-PDH-Once']), 'Einmal-Kennung im Kopf: ' + post.opt.headers['X-PDH-Once']);
  await post.answer(409, feedFor('7'));
  assert.ok(p.host.querySelector('.wa-feed-open'), 'Verweis „Öffnen“ nach der Antwort noch da');

  // Codex 5: bleibt die Antwort aus, bleibt das Formular gesperrt mit Hinweis „Stand neu laden“ (keine stille Freigabe)
  const f2 = p.host.querySelector('form.wa-feed-add');
  f2.querySelector('textarea').value = 'Noch eine';
  p.fire('submit', f2);
  const lostCall = p.calls[p.calls.length - 1];
  lostCall.fail(new Error('net'));
  await tick();
  const hint = f2.querySelector('.wa-feed-lost');
  assert.ok(hint && hint.textContent.includes('Keine Antwort erhalten'), 'Hinweis erscheint');
  const reload = hint.querySelector('button.wa-feed-reload');
  assert.ok(reload, 'Knopf „Stand neu laden“');
  const nCalls = p.calls.length;
  p.fire('submit', f2);
  assert.strictEqual(p.calls.length, nCalls, 'nach verlorener Antwort wird nicht erneut gesendet');
  reload.fire('click');
  assert.strictEqual(p.calls[p.calls.length - 1].url, '/work/ticket/7/feed?link=1', 'lädt den Stand neu');

  // ── Strg, Meta, Umschalt, Alt, Mittelklick: normale Navigation, nichts geladen ──
  const n = p.calls.length;
  for (const extra of [{ ctrlKey: true }, { metaKey: true }, { shiftKey: true }, { altKey: true }, { button: 1 }]) {
    e = p.fire('click', inner(tile(p, 'fault')), extra);
    assert.ok(!e.prevented, 'Navigation bleibt: ' + JSON.stringify(extra));
  }
  assert.strictEqual(p.calls.length, n, 'kein Laden mit Zusatztaste');
  assert.ok(!tile(p, 'fault').classList.contains('wa-reading'));

  // ── Kachel ohne Baustein (Ersatzteil): nichts ──
  const spare = p.body.querySelectorAll('a.dw-li').find(x => x.getAttribute('href') === '/inventory/3');
  e = p.fire('click', inner(spare));
  assert.ok(!e.prevented && p.calls.length === n, 'Ersatzteil-Kachel unverändert');
  p.window.location.href = '';
  p.fire('dblclick', inner(spare));
  assert.strictEqual(p.window.location.href, '', 'Doppelklick auf Kachel ohne Baustein: nichts');

  // ── Doppelklick öffnet die Seite ──
  p.fire('dblclick', inner(a));
  assert.strictEqual(p.window.location.href, '/tickets/7');

  // ── zweiter Klick auf dieselbe Kachel schließt ──
  p.fire('click', inner(a));
  assert.strictEqual(p.host.hidden, true);
  assert.ok(!a.classList.contains('wa-reading'));

  // ── Token der Kurzsitzung geht in die Anfrage, auch beim Hinzufügen und Weiterladen (ohne htmx) ──
  p = load('<div id="panel"><div class="edit-panel-head"></div></div>');
  const panel = p.body.querySelector('#panel');
  const host = p.window.pdhFeed.ensureHost(panel);
  assert.strictEqual(host.id, 'edit-feed');
  assert.strictEqual(panel.querySelector('[data-feed-host]'), host);
  assert.strictEqual(p.window.pdhFeed.ensureHost(panel), host, 'Wirt wird nur einmal angelegt');
  p.window.pdhFeed.open(host, 'ticket', '7', { token: 'tok' });
  assert.strictEqual(p.calls[0].opt.headers.Authorization, 'Bearer tok');
  await p.calls[0].answer(200, feedFor('7'));
  const form = host.querySelector('form.wa-feed-add');
  assert.ok(form, 'Eingabefeld „Meldung ergänzen“ im Baustein');
  const ta = form.querySelector('textarea');
  ta.value = 'Neue Meldung';
  const before = host.querySelector('.wa-feed');
  e = p.fire('submit', form);
  assert.ok(e.prevented, 'ohne htmx sendet das Skript selbst');
  assert.strictEqual(p.calls.length, 2);
  assert.ok(/\/work\/ticket\/[^/]+\/feed(\?link=1)?$/.test(p.calls[1].url), p.calls[1].url);
  assert.strictEqual(p.calls[1].opt.method, 'POST');
  assert.strictEqual(p.calls[1].opt.headers.Authorization, 'Bearer tok');
  assert.strictEqual(p.calls[1].opt.headers['HX-Request'], 'true');
  assert.ok(p.calls[1].opt.body.toString().includes('Neue+Meldung'), p.calls[1].opt.body.toString());
  p.fire('submit', form);
  assert.strictEqual(p.calls.length, 2, 'doppeltes Absenden legt nichts doppelt an');
  await p.calls[1].answer(200, feedFor('7'));
  assert.notStrictEqual(host.querySelector('.wa-feed'), before, 'Antwort ersetzt den Baustein');

  // ── „Weitere laden“ mit Anmeldung, ersetzt nur den Abschnitt ──
  const more = host.querySelector('button.wa-feed-more');
  assert.ok(more, 'Weitere laden vorhanden');
  e = p.fire('click', more);
  assert.ok(e.prevented);
  assert.strictEqual(p.calls[2].opt.headers.Authorization, 'Bearer tok');
  assert.strictEqual(p.calls[2].url, more.getAttribute('hx-get'));
  const sec = more.closest('.wa-feed-sec');
  await p.calls[2].answer(200, '<section class="wa-feed-sec" data-sec="actions">mehr</section>');
  assert.ok(host.querySelector('.wa-feed-sec[data-sec="actions"]').textContent.includes('mehr'));
  assert.notStrictEqual(host.querySelector('.wa-feed-sec[data-sec="actions"]'), sec);

  // ── mit htmx übernimmt htmx: das Skript hält sich heraus ──
  p = load('<div id="panel"><div class="edit-panel-head"></div></div>', true);
  const h2 = p.window.pdhFeed.ensureHost(p.body.querySelector('#panel'));
  p.window.pdhFeed.open(h2, 'ticket', '7');
  await p.calls[0].answer(200, feedFor('7'));
  e = p.fire('submit', h2.querySelector('form.wa-feed-add'));
  assert.ok(!e.prevented && p.calls.length === 1, 'htmx sendet, nicht das Skript');
  console.log('ok');
})().catch(err => { console.error(err); process.exit(1); });

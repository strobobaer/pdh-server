// Verhalten von pdh-stocktake.js gegen eine kleine Attrappe des DOM (TestStocktakeScriptBehaviour).
// Aufruf: node stocktake_dom.js <pdh-stocktake.js> <fixtures.json>. Das HTML stammt aus den echten Vorlagen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const dom = require('./script_dom.js'), tick = dom.tick;
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));

// ── Seite laden ──
function load(page) {
  const p = { log: [], calls: [], timers: [], confirm: true, prompt: 'falschen Ort gewählt', location: { href: 'start', reload: () => { p.location.href = 'neu geladen'; } }, win: {} }, { body, document } = dom.open(page);
  p.document = document;
  const window = { setGlobalStatus: (k, m) => p.log.push(k + ': ' + m), confirm: m => { p.log.push('confirm: ' + m); if (p.onConfirm) p.onConfirm(); return p.confirm; }, prompt: m => { p.log.push('prompt: ' + m); if (p.onPrompt) p.onPrompt(); return p.prompt; }, addEventListener: (t, f) => { p.win[t] = f; } };
  // Zeitlimits (ab 10 s) laufen nicht von selbst: p.expire() lässt das laufende ablaufen
  const setTimeout = (f, ms) => { if (!(ms >= 10000)) return global.setTimeout(f, ms); const x = { f, ms }; p.timers.push(x); return x; };
  const clearTimeout = x => { if (x && x.f) p.timers = p.timers.filter(y => y !== x); else global.clearTimeout(x); };
  p.expire = () => { const x = p.timers.pop(); x.f(); return tick(); };
  // jede Anfrage wartet auf ihre Antwort: answer(status, objekt oder text, contentType)
  const fetch = (url, opt) => new Promise((ok, no) => {
    if (opt && opt.signal) opt.signal.addEventListener('abort', () => no(new Error('abgebrochen')));
    p.calls.push({ path: url.replace(/^\/inventory\/stocktake\/[^/?]+/, ''), body: opt && opt.body ? JSON.parse(opt.body) : null, net: () => { no(new Error('net')); return tick(); },
      answer: (status, b, type) => { const text = typeof b === 'string' ? b : JSON.stringify(b); ok({ ok: status < 400, status, url, redirected: false, headers: { get: () => type || 'application/json' }, text: async () => text, json: async () => JSON.parse(text) }); return tick(); } });
  });
  new Function('window', 'document', 'location', 'fetch', 'setTimeout', 'clearTimeout', script)(window, p.document, p.location, fetch, setTimeout, clearTimeout);
  p.st = window.pdhStocktake;
  p.$ = id => p.document.getElementById(id);
  p.row = id => body.querySelector('tr[data-id="' + id + '"]');
  p.qty = id => p.row(id).querySelector('.st-qty');
  p.type = (id, v) => { p.qty(id).value = v; p.qty(id).fire('input'); };
  p.scan = code => { p.$('st-find').value = code; p.$('st-find').fire('keydown', { key: 'Enter' }); return tick(); };
  p.diff = id => { const d = p.row(id).querySelector('.st-diff'); return d.textContent + ' ' + d.className.replace(/mb-num|st-diff/g, '').trim(); };
  p.last = () => p.calls[p.calls.length - 1];
  p.paths = () => p.calls.map(c => c.path.replace(/^\/inventory\/book\/part.*/, '/part')).join(' ');
  p.dirty = () => { const e = { preventDefault() { this.p = true; } }; p.win.beforeunload(e); return !!e.p; };
  return p;
}
const reply = (list, extra) => Object.assign({ html: fx.lists[list], band: '<div class="ribbon-group" data-neu="1"><button>neu</button></div>', book: true, why: '', row: '' }, extra);
const PART = { results: [{ id: 'p9', number: 'NEU', name: 'Neues Teil' }] }, PART2 = { results: [{ id: 'p8', number: 'ZWEI', name: 'Zweites Teil' }] };

const PA = 'aaaaaaaa-0000-7000-8000-000000000001', PB = 'aaaaaaaa-0000-7000-8000-000000000002', label = (part, loc) => 'https://pdh.example/inventory/' + part + '/booking?loc=' + loc;

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const has = (what, got, want) => { if (!String(got).includes(want)) fails.push(name + ', ' + what + ': ' + got + ' – ohne: ' + want); };

const cases = {
  'Werte der ganzen Inventur folgen': async () => {
    const p = load(fx.pages.zwei);
    eq('ohne Werte weg', p.$('st-total').hidden, true);
    p.type('r1', '4'); p.st.save(); await p.last().answer(200, reply('zwei4', { value: 'Wert Ist 12,00 €' }));
    eq('sichtbar', p.$('st-total').hidden, false); has('Summe', p.$('st-total').textContent, 'Wert Ist 12,00 €');
    p.st.save(); await p.last().answer(200, reply('zwei4', { value: '' })); eq('wieder weg', p.$('st-total').hidden, true);
  },
  'negatives Soll': async () => {
    const p = load(fx.pages.negativ);
    eq('Ist 2', p.diff('r1'), '+5 warn');
    p.type('r1', '0'); eq('Ist 0', p.diff('r1'), '+3 warn');
    p.type('r1', '-3'); has('Eingabe mit Minus', p.row('r1').querySelector('.mb-w').textContent, 'gültige Menge');
    p.type('r1', '2'); p.$('st-book').click(); await p.last().answer(200, reply('negativ'));
    has('Nachfrage', p.log, '1 Korrektur');
  },
  'buchen, während gespeichert wird getippt': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.$('st-book').click(); await tick();
    p.type('r2', '1');
    await p.last().answer(200, reply('zwei4'));
    eq('nicht gebucht', p.paths(), '/counts');
    eq('Eingabe', p.qty('r2').value, '1'); eq('keine Nachfrage', p.log.some(x => x.startsWith('confirm')), false);
    has('Meldung', p.log[p.log.length - 1], 'warn: '); eq('Verlassen fragt noch', p.dirty(), true);
    // noch einmal: speichert die zweite Zeile, fragt, bucht
    p.$('st-book').click(); await tick();
    eq('gesendet', JSON.stringify(p.last().body.items.map(i => [i.id, i.qty])), '[["r2","1"]]');
    await p.last().answer(200, reply('zwei41'));
    eq('gebucht', p.paths(), '/counts /counts /book');
  },
  'buchen, Eingabe kommt während der Nachfrage dazu': async () => {
    const p = load(fx.pages.zwei);
    p.onConfirm = () => p.type('r2', '1');
    p.$('st-book').click(); await p.last().answer(200, reply('zwei'));
    eq('nicht gebucht', p.paths(), '?zeilen=1'); eq('Eingabe', p.qty('r2').value, '1'); eq('frei', p.$('st').inert, false);
  },
  'während des Buchens gesperrt, nach einem Fehler frei': async () => {
    const p = load(fx.pages.zwei);
    p.$('st-book').click(); await p.last().answer(200, reply('zwei'));
    eq('Sperre', p.$('st').inert, true);
    p.st.save(); p.st.book(); p.st.cancel(); p.st.scan(); await tick();
    eq('nur eine Buchung', p.paths(), '?zeilen=1 /book'); eq('keine zweite Nachfrage', p.log.filter(x => x.startsWith('confirm')).length, 1);
    await p.last().answer(400, { error: 'geht nicht' });
    eq('frei', p.$('st').inert, false); has('Meldung', p.$('st-error').textContent, 'geht nicht');
    p.type('r2', '1'); eq('Verlassen fragt', p.dirty(), true);
    p.st.save(); await tick(); eq('speichert wieder', p.paths(), '?zeilen=1 /book /counts'); await p.last().answer(200, reply('zwei'));
    p.type('r2', '5'); p.$('st-book').click(); await p.last().answer(200, reply('zwei')); await p.last().answer(200, { url: '/fertig' });
    eq('weiter', p.location.href, '/fertig'); eq('bleibt gesperrt', p.$('st').inert, true);
  },
  'abbrechen': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick(); p.type('r2', '1');
    p.st.cancel(); await tick();
    has('Nachfrage nennt offene Eingaben', p.log, 'Nicht gespeicherte Eingaben gehen verloren');
    eq('wartet auf das Speichern', p.paths(), '/counts'); eq('Sperre', p.$('st').inert, true);
    await p.last().answer(200, reply('zwei4')); eq('dann abgebrochen', p.paths(), '/counts /cancel');
    await p.last().net(); eq('frei', p.$('st').inert, false); eq('Eingabe', p.qty('r2').value, '1'); eq('Verlassen fragt', p.dirty(), true);
  },
  'zuordnen, Konflikt, neu laden, weiter scannen': async () => {
    const p = load(fx.pages.leer);
    p.type('r1', '2'); p.row('r1').querySelector('[data-st="assign"]').click(); eq('Zuordnung offen', p.$('st-assign').hidden, false);
    await p.scan('NEU'); await p.last().answer(200, PART);
    eq('gesendet', JSON.stringify(p.last().body), JSON.stringify({ items: [{ id: 'r1', seen: '', seen_qty: '', part: 'p9', qty: '2' }] }));
    await p.last().answer(409, { error: 'geändert', row: 'r1', reload: true });
    p.$('st-error').querySelector('[data-st="reload"]').click(); await p.last().answer(200, reply('leerFremd'));
    eq('Zuordnung beendet', p.$('st-assign').hidden, true); has('Hinweis', p.$('st-hits').textContent, 'Zuordnung'); has('eigene Eingabe genannt', p.row('r1').textContent, 'Nicht übernommen');
    await p.scan('B'); eq('Scan springt', p.row('r2').classList.contains('st-on'), true); eq('Fokus', dom.doc.activeElement === p.qty('r2'), true);
    eq('keine weitere Anfrage', p.paths(), '/part /counts ?zeilen=1');
  },
  'zuordnen, ein normales Speichern ersetzt die Zeile': async () => {
    const p = load(fx.pages.leer);
    p.type('r2', '5'); p.row('r1').querySelector('[data-st="assign"]').click(); p.st.save(); await p.last().answer(200, reply('leerFremd'));
    eq('Zuordnung beendet', p.$('st-assign').hidden, true); await p.scan('B'); eq('Scan springt', p.row('r2').classList.contains('st-on'), true);
  },
  'Treffer zu einer inzwischen ersetzten Zeile': async () => {
    const p = load(fx.pages.zweimal);
    await p.scan('A'); const b = p.$('st-hits').querySelectorAll('button'); eq('zwei Orte', b.length, 2);
    p.type('r2', '3'); p.st.save(); await p.last().answer(200, reply('zweimalFremd'));
    b[0].click(); eq('kein Sprung auf die fremde Zeile', p.row('r1').classList.contains('st-on'), false); has('neues Angebot', p.$('st-hits').textContent, 'steht hier nicht in der Zählliste');
  },
  'ergänzen, während gespeichert wird': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick();
    await p.scan('NEU'); const save = p.calls[0]; await p.last().answer(200, PART);
    const b = p.$('st-hits').querySelector('button'); b.click(); b.click(); await tick();
    has('Angebot bleibt', p.$('st-hits').textContent, 'NEU'); eq('wartet', p.paths(), '/counts /part');
    await save.answer(200, reply('zwei4')); eq('danach einmal ergänzt', p.paths(), '/counts /part /items'); eq('Teil', p.last().body.part, 'p9');
    await p.last().answer(200, reply('zwei4')); eq('nur einmal', p.paths(), '/counts /part /items');
  },
  'ergänzen, das laufende Speichern scheitert': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick(); await p.scan('NEU'); const save = p.calls[0]; await p.last().answer(200, PART);
    p.$('st-hits').querySelector('button').click(); await save.answer(409, { error: 'geändert', row: 'r1', reload: true });
    eq('nicht ergänzt', p.paths(), '/counts /part'); has('Meldung bleibt', p.$('st-error').textContent, 'geändert'); eq('sichtbar', p.$('st-error').hidden, false);
    has('Angebot bleibt', p.$('st-hits').textContent, 'NEU'); p.$('st-hits').querySelector('button').click(); await tick(); eq('geht danach', p.paths(), '/counts /part /items');
  },
  'ergänzen, während zum Buchen gespeichert wird': async () => {
    const p = load(fx.pages.zwei);
    await p.scan('NEU'); await p.last().answer(200, PART); p.st.book(); await tick(); const save = p.last();
    p.$('st-hits').querySelector('button').click(); await save.answer(200, reply('zwei'));
    eq('ergänzt statt gebucht', p.paths(), '/part ?zeilen=1 /items'); eq('keine Nachfrage', p.log.some(x => x.startsWith('confirm')), false);
  },
  'Menüband nur bei Änderung neu': async () => {
    const p = load(fx.pages.zwei), g = () => p.document.querySelector('.ribbon-panel[data-ribbon-page] .ribbon-group'), old = g();
    g().querySelector('button').focus(); p.st.save(); await p.last().answer(200, reply('zwei'));
    eq('gleich geblieben', g() === old, true); eq('Fokus bleibt', dom.doc.activeElement === old.querySelector('button'), true);
    p.st.save(); await p.last().answer(200, reply('zwei', { book: false, why: 'Recht fehlt' })); eq('getauscht', g() === old, false); eq('Fokus im neuen Knopf', g().contains(dom.doc.activeElement), true);
    const second = g(); p.st.save(); await p.last().answer(200, reply('zwei', { book: false, why: 'Recht fehlt' })); eq('danach wieder gleich', g() === second, true);
  },
  'Antwort ohne JSON': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await p.last().answer(413, '<html><h1>Request Entity Too Large</h1></html>', 'text/html');
    has('Statuscode', p.$('st-error').textContent, '413'); eq('ohne Rohtext', /Entity|</.test(p.$('st-error').textContent), false); eq('Eingabe', p.qty('r1').value, '4');
    p.st.save(); await p.last().answer(409, 'Änderungen bitte am aktiven Server.', 'text/plain; charset=utf-8'); has('Klartext des PDH', p.$('st-error').textContent, 'am aktiven Server');
    p.st.save(); await p.last().answer(200, '<html>Anmeldung</html>', 'text/html'); has('200 ohne JSON', p.$('st-error').textContent, '200');
  },
  'buchen, das Speichern davor verwirft eine Eingabe': async () => {
    const p = load(fx.pages.zwei);
    p.type('r2', '4'); p.$('st-book').click(); await tick();
    p.type('r1', '2'); await p.last().answer(200, reply('zweiFremd'));
    eq('nicht gebucht', p.paths(), '/counts'); eq('keine Nachfrage', p.log.some(x => x.startsWith('confirm')), false);
    has('Meldung', p.log[p.log.length - 1], 'warn: Noch nicht gebucht'); has('nennt die Eingabe', p.row('r1').textContent, 'deine Eingabe 2');
    eq('springt zur Zeile', p.row('r1').classList.contains('st-on'), true);
    p.$('st-book').click(); await p.last().answer(200, reply('zweiFremd')); eq('danach wieder', p.paths(), '/counts ?zeilen=1 /book');
  },
  'buchen geklickt, während ein Speichern eine Eingabe verwirft': async () => {
    const p = load(fx.pages.zwei);
    p.type('r2', '4'); p.st.save(); await tick(); p.st.book(); p.type('r1', '2'); await p.last().answer(200, reply('zweiFremd'));
    eq('nicht weiter', p.paths(), '/counts'); has('Meldung', p.log[p.log.length - 1], 'warn: Noch nicht gebucht'); has('Hinweis bleibt', p.row('r1').textContent, 'deine Eingabe 2');
  },
  'ein früheres Speichern hat eine Eingabe verworfen': async () => {
    const p = load(fx.pages.zwei);
    p.type('r2', '4'); p.st.save(); await tick(); p.type('r1', '2'); await p.last().answer(200, reply('zweiFremd'));
    p.st.save(); await p.last().answer(200, reply('zweiFremd')); p.st.book(); await tick();
    eq('einmal hingewiesen', p.paths(), '/counts ?zeilen=1'); has('nennt die Eingabe', p.log[p.log.length - 1], 'deine Eingabe 2'); eq('Zeile', p.row('r1').classList.contains('st-on'), true);
    p.st.book(); await p.last().answer(200, reply('zweiFremd')); eq('dann bucht es', p.paths(), '/counts ?zeilen=1 ?zeilen=1 /book');
  },
  'zweites Teil, während eines wartet': async () => {
    const p = load(fx.pages.zwei), hits = () => p.$('st-hits');
    p.type('r1', '4'); p.st.save(); await tick(); const save = p.calls[0];
    await p.scan('NEU'); await p.last().answer(200, PART); hits().querySelector('button').click();
    await p.scan('ZWEI'); await p.last().answer(200, PART2); hits().querySelector('button').click(); await tick();
    has('Meldung nennt das zweite', p.log[p.log.length - 1], 'warn: Noch nicht ergänzt: ZWEI'); has('und das erste', p.log[p.log.length - 1], 'NEU'); has('Angebot bleibt', hits().textContent, 'ZWEI');
    await save.answer(200, reply('zwei4')); eq('das erste wird ergänzt', p.last().path + p.last().body.part, '/itemsp9'); has('zweites Angebot steht noch', hits().textContent, 'ZWEI');
    await p.last().answer(200, reply('zwei4')); has('auch danach', hits().textContent, 'ZWEI');
    hits().querySelector('button').click(); await tick(); eq('geht danach', p.last().path + p.last().body.part, '/itemsp8');
  },
  'zweites Teil beim Zuordnen, während eines wartet': async () => {
    const p = load(fx.pages.leer);
    p.row('r1').querySelector('[data-st="assign"]').click(); p.type('r2', '5'); p.st.save(); await tick();
    await p.scan('NEU'); await p.last().answer(200, PART); await p.scan('ZWEI'); await p.last().answer(200, PART2);
    has('Meldung', p.log[p.log.length - 1], 'warn: Noch nicht ergänzt: ZWEI'); has('Angebot', p.$('st-hits').textContent, 'ZWEI');
  },
  'mehrfach speichern': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); p.st.save(); p.st.save(); await tick(); await p.last().answer(200, reply('zwei4')); await tick();
    eq('nichts mehr offen: kein zweites', p.paths(), '/counts'); eq('Meldung bleibt', p.log[p.log.length - 1], 'ok: 1 Zeile(n) gespeichert');
    p.type('r1', '3'); p.st.save(); await tick(); p.type('r2', '1'); p.st.save(); p.st.save(); await tick(); await p.last().answer(200, reply('zwei4')); await tick();
    eq('genau ein weiteres', p.paths(), '/counts /counts /counts'); eq('mit der offenen Zeile', p.last().body.items.map(i => i.id), 'r2');
    await p.last().answer(200, reply('zwei41')); await tick(); eq('dann Schluss', p.paths(), '/counts /counts /counts');
  },
  'mehrfach speichern, das erste scheitert': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); p.st.save(); await p.last().answer(409, { error: 'geändert', row: 'r1', reload: true }); await tick();
    eq('nicht noch einmal', p.paths(), '/counts'); has('Meldung bleibt', p.$('st-error').textContent, 'geändert'); eq('sichtbar', p.$('st-error').hidden, false);
  },
  'mehrfach buchen, während gespeichert wird': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick(); p.st.book(); p.st.book(); await p.last().answer(200, reply('zwei4')); await p.last().answer(200, reply('zwei4'));
    eq('einmal', p.paths(), '/counts ?zeilen=1 /book'); await p.last().answer(400, { error: 'geht nicht' }); await tick();
    eq('kein zweiter Versuch von selbst', p.paths(), '/counts ?zeilen=1 /book'); has('Meldung bleibt', p.$('st-error').textContent, 'geht nicht');
  },
  'Zeitlimit beim Speichern': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.save(); await tick(); eq('30 s', p.timers.map(x => x.ms), 30000); await p.expire();
    has('Meldung', p.$('st-error').textContent, 'antwortet nicht'); eq('Eingabe', p.qty('r1').value, '4'); eq('frei', p.$('st').inert, false);
    p.st.save(); await tick(); eq('geht wieder', p.paths(), '/counts /counts'); await p.last().answer(200, reply('zwei4')); eq('Uhr steht', p.timers.length, 0);
  },
  'Zeitlimit beim Buchen': async () => {
    const p = load(fx.pages.zwei), part = sel => p.$('st').querySelector(sel);
    p.$('st-book').click(); await p.last().answer(200, reply('zwei')); eq('120 s', p.timers.map(x => x.ms), 120000); await p.expire();
    has('offen, ob gebucht', p.$('st-error').textContent, 'offen, ob gebucht'); eq('Knopf', part('[data-st="reopen"]').hidden, false);
    eq('Meldung bedienbar', p.$('st').inert || p.$('st-error').inert, false); eq('Liste gesperrt', p.$('st-list').parent.inert && p.$('st-save').parent.inert, true);
    p.st.save(); p.st.book(); p.st.cancel(); await tick(); eq('nicht noch einmal', p.paths(), '?zeilen=1 /book');
    part('[data-st="reopen"]').click(); eq('Stand neu laden', p.location.href, 'neu geladen');
  },
  'Buchen: Verbindung weg oder Antwort eines Rechners davor': async () => {
    for (const end of [c => c.net(), c => c.answer(504, '<html>Gateway Time-out</html>', 'text/html')]) {
      const p = load(fx.pages.zwei);
      p.$('st-book').click(); await p.last().answer(200, reply('zwei')); await end(p.last());
      has('offen, ob gebucht', p.$('st-error').textContent, 'offen, ob gebucht'); eq('Liste gesperrt', p.$('st-list').parent.inert, true);
    }
  },
  'Etikett: Lagerort außerhalb der Inventur': async () => {
    const p = load(fx.pages.etikett), quiet = what => {
      eq(what + ', kein Sprung', p.row('r1').classList.contains('st-on') || p.row('r2').classList.contains('st-on'), false);
      eq(what + ', Fokus im Scanfeld', dom.doc.activeElement === p.$('st-find'), true);
      has(what + ', Meldung', p.log[p.log.length - 1], 'warn: Der Lagerort auf dem Etikett gehört nicht zu dieser Inventur'); has(what + ', steht da', p.$('st-hits').textContent, 'gehört nicht zu dieser Inventur');
      eq(what + ', kein Angebot', p.$('st-hits').querySelectorAll('button').length, 0);
    };
    await p.scan(label(PA, 'fremd')); quiet('Teil der Liste');
    p.$('st-place').value = 'n2'; p.$('st-place').fire('change'); await p.scan(label(PA, 'fremd')); quiet('mit gewähltem Ort'); eq('Auswahl bleibt', p.$('st-place').value, 'n2');
    p.qty('r2').focus(); p.type('r2', label(PA, 'fremd')); p.qty('r2').fire('keydown', { key: 'Enter' }); await tick(); quiet('im Mengenfeld gescannt'); eq('Menge leer', p.qty('r2').value, '');
    eq('ohne Anfrage', p.paths(), '');
    await p.scan(label('aaaaaaaa-0000-7000-8000-000000000009', 'fremd')); await p.last().answer(200, PART); quiet('Teil nicht in der Liste'); eq('nichts ergänzt', p.paths(), '/part');
  },
  'Etikett: Lagerort der Inventur, aber nicht gewählt': async () => {
    const p = load(fx.pages.etikett);
    p.$('st-place').value = 'n2'; p.$('st-place').fire('change');
    await p.scan(label(PA, 'n1')); eq('wechselt', p.$('st-place').value, 'n1'); eq('springt', p.row('r1').classList.contains('st-on'), true);
  },
  'Etikett beim Zuordnen': async () => {
    const p = load(fx.pages.etikett);
    p.row('r3').querySelector('[data-st="assign"]').click();
    await p.scan(label(PA, 'fremd')); has('fremder Ort', p.$('st-hits').textContent, 'gehört nicht zu dieser Inventur');
    await p.scan(label(PA, 'n1')); has('anderer Ort der Inventur', p.$('st-hits').textContent, 'Fach n1'); has('Meldung', p.log[p.log.length - 1], 'warn: ');
    eq('nichts zugeordnet', p.paths(), ''); eq('Zuordnung bleibt offen', p.$('st-assign').hidden, false); eq('kein Sprung', p.row('r1').classList.contains('st-on'), false);
    await p.scan(label(PA, 'n3')); eq('derselbe Ort geht', p.last().path + p.last().body.node, '/itemsn3');
  },
  'gespeichert, aber die Liste lädt nicht': async () => {
    const p = load(fx.pages.zwei), btn = n => p.$('st-error').querySelector('[data-st="' + n + '"]').hidden, stale = { saved: true, closed: false, row: '', note: 'Gespeichert. Die Liste lädt nicht.' };
    p.type('r1', '4'); p.st.save(); await p.last().answer(200, stale);
    has('Meldung', p.$('st-error').textContent, 'Gespeichert.'); eq('sichtbar', p.$('st-error').hidden, false); eq('neu laden', btn('reload'), false); eq('nicht „Stand ansehen“', btn('reopen'), true);
    eq('keine Fehlermeldung', p.log.some(x => x.startsWith('error')), false); eq('gilt als gespeichert', p.row('r1').classList.contains('st-dirty'), false); eq('Verlassen fragt nicht', p.dirty(), false); eq('Eingabe', p.qty('r1').value, '4');
    p.$('st-error').querySelector('[data-st="reload"]').click(); await p.last().answer(200, reply('zwei4')); eq('danach weg', p.$('st-error').hidden, true); eq('Zeile', p.row('r1').dataset.ist, '4');
    p.type('r1', '3'); p.st.book(); await p.last().answer(200, stale); eq('bucht nicht mit altem Stand', p.paths(), '/counts ?zeilen=1 /counts');
    await p.scan('NEU'); await p.last().answer(200, PART); p.$('st-hits').querySelector('button').click(); await p.last().answer(200, stale);
    has('ergänzt', p.log[p.log.length - 1], 'warn: Gespeichert.'); eq('Angebot weg', p.$('st-hits').textContent, '');
  },
  'zugeordnet, aber die Liste lädt nicht': async () => {
    const p = load(fx.pages.leer);
    p.type('r1', '2'); p.row('r1').querySelector('[data-st="assign"]').click(); await p.scan('NEU'); await p.last().answer(200, PART);
    await p.last().answer(200, { saved: true, closed: false, row: '', note: 'Gespeichert.' });
    eq('Zuordnung beendet', p.$('st-assign').hidden, true); eq('gespeichert', p.dirty(), false); eq('ohne Warnung „Menge ohne Teil“', p.row('r1').querySelector('.mb-w').textContent, '');
    p.$('st-error').querySelector('[data-st="reload"]').click(); await p.last().answer(200, reply('leerFremd')); eq('Stand des Servers', p.row('r1').dataset.num, 'FREMD');
  },
  'gespeichert, inzwischen gebucht': async () => {
    const p = load(fx.pages.zwei);
    p.type('r1', '4'); p.st.book(); await p.last().answer(200, { saved: true, closed: true, row: '', note: 'Gespeichert. Die Inventur ist inzwischen zu.' });
    eq('nicht gebucht', p.paths(), '/counts'); eq('Verlassen fragt nicht', p.dirty(), false); eq('Stand ansehen', p.$('st-error').querySelector('[data-st="reopen"]').hidden, false);
    p.$('st-error').querySelector('[data-st="reopen"]').click(); eq('lädt', p.location.href, 'neu geladen');
  },
};
process.on('unhandledRejection', e => { fails.push(name + ': ' + (e && e.stack || e)); });
(async () => {
  for (name of Object.keys(cases)) {
    try { await cases[name](); await tick(); } catch (e) { fails.push(name + ': ' + String(e && e.stack || e).split('\n').slice(0, 2).join(' ')); }
  }
  if (fails.length) { console.error(fails.join('\n')); }
  process.exit(fails.length ? 1 : 0);
})();

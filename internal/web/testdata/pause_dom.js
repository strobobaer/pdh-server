// Verhalten von pdh-pause.js und der Wartungs-Teile des Assistenten (TestPauseScriptBehaviour).
// Aufruf: node pause_dom.js <pdh-pause.js> <pdh-material.js> <fixtures.json> <pdh-card-work.js>. Das HTML stammt aus den echten Vorlagen.
'use strict';
const fs = require('fs');
const dom = require('./script_dom.js'), tick = dom.tick;
const pauseJS = fs.readFileSync(process.argv[2], 'utf8'), matJS = fs.readFileSync(process.argv[3], 'utf8');
const cardJS = fs.readFileSync(process.argv[5], 'utf8');
const fx = JSON.parse(fs.readFileSync(process.argv[4], 'utf8'));

function load() {
  const p = { calls: [], timers: [], status: [], done: [], asked: [], yes: true, reloads: 0, cancelled: 0 };
  const { body, document } = dom.open(fx.wizard);
  const keys = { capture: [], bubble: [] };
  document.readyState = 'complete';
  document.addEventListener = (t, f, cap) => { if (t === 'keydown') keys[cap ? 'capture' : 'bubble'].push(f); else body.addEventListener(t, f); };
  document.querySelectorAll = s => body.querySelectorAll(s);
  const location = { reload() { p.reloads++; } };
  const window = { setGlobalStatus: (k, m) => p.status.push(k + ': ' + m), location, pdhConfirm: q => { p.asked.push(q); return Promise.resolve(p.yes); } };
  const setTimeout = (f, ms) => { const x = { f, ms }; p.timers.push(x); return x; };
  const clearTimeout = x => { p.timers = p.timers.filter(y => y !== x); };
  p.wait = ms => { const due = p.timers.filter(x => x.ms <= ms); p.timers = p.timers.filter(x => x.ms > ms); due.forEach(x => x.f()); return tick(); };
  window.fetch = (url, opt) => new Promise((ok, no) => {
    p.calls.push({ url: decodeURIComponent(url), method: (opt && opt.method) || 'GET', auth: opt && opt.headers && opt.headers.Authorization, body: !opt || !opt.body ? null : opt.body[0] === '{' ? JSON.parse(opt.body) : opt.body, net: () => { no(new Error('net')); return tick(); },
      answer: (status, b) => { const text = JSON.stringify(b), res = () => ({ ok: status < 400, status, url, headers: { get: () => 'application/json' }, clone: res, text: async () => text, json: async () => JSON.parse(text) }); ok(res()); return tick(); } });
  });
  new Function('window', 'document', 'setTimeout', 'clearTimeout', matJS)(window, document, setTimeout, clearTimeout);
  new Function('window', 'document', 'setTimeout', pauseJS)(window, document, setTimeout);
  new Function('window', 'document', 'setTimeout', 'clearTimeout', 'fetch', 'pdhMaterial', 'cwClose', 'location', 'cwGo', fx.wizardJS)(window, document, setTimeout, clearTimeout, window.fetch, window.pdhMaterial, () => window.cwClose(), location, d => window.cwGo(d));
  new Function('window', 'document', 'setTimeout', cardJS)(window, document, setTimeout);
  p.login = who => { let n = body.querySelector('[data-card-name]'); if (!n) { n = document.createElement('b'); n.setAttribute('data-card-name', ''); body.appendChild(n); } n.textContent = who || ''; body.fire('pdh-card-login', { detail: !!who }); return tick(); };
  p.ask = text => { const b = body.querySelectorAll('button').find(x => x.textContent === text); if (!b) throw new Error('Knopf fehlt: ' + text); b.click(); return tick(); };
  p.window = window;
  p.id = id => document.getElementById(id);
  p.at = n => p.id('cp').querySelector('[data-cp="' + n + '"]');
  p.isOpen = id => p.id(id).classList.contains('open');
  p.last = () => p.calls[p.calls.length - 1];
  p.posts = () => p.calls.filter(c => c.method === 'POST');
  p.esc = () => { let stop = false; const e = { key: 'Escape', preventDefault() {}, stopPropagation() { stop = true; } }; keys.capture.forEach(f => f(e)); if (!stop) keys.bubble.forEach(f => f(e)); };
  p.pause = (info, opts) => { window.pdhPause('maintenance', 'm1', Object.assign({ opened: '2027-01-01T07:00:00Z', onDone: j => p.done.push(j.message), onCancel: () => { p.cancelled++; } }, opts)); return p.last().answer(200, { success: true, data: Object.assign({}, INFO, info) }); };
  return p;
}
const INFO = { title: 'Rundgang Halle 2', suggest_start: '2027-01-01T08:10', suggest_min: 152, station_id: 's2', stations: [{ id: 's1', no: 1, name: 'Presse' }, { id: 's2', no: 2, name: 'Ofen' }],
  colleagues: [{ id: 'u2', name: 'Eva Muster', department: 'Elektro', suggested: true }, { id: 'u3', name: 'Udo Büro', department: 'Büro' }] };
const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const has = (what, got, want) => { if (!String(got).includes(want)) fails.push(name + ', ' + what + ': ' + got + ' – ohne: ' + want); };
const step = (id, st, more) => Object.assign({ id, label: 'Punkt ' + id, item_type: 'checkbox', required: true, station_infra_id: st, station_name: st === 's1' ? 'Presse' : 'Ofen', checklist_name: 'Liste', version: 0 }, more);
const wizard = async (p, more, opts) => {
  p.window.pdhComplete('maintenance', 'm1', null, Object.assign({ onDone: j => p.done.push(j.message) }, opts));
  await p.last().answer(200, { success: true, data: Object.assign({ Type: 'maintenance', Label: 'Wartung', Title: 'Rundgang', can_finish: true, can_wait: true, can_pause: true, suggest_start: '2027-01-01T08:00', booked_min: 5, parts_url: '/teile', colleagues: [],
    checklist: [step('a', 's1', { done: true, value: 'erledigt' }), step('b', 's2'), step('c', 's2')] }, more) });
  const parts = p.calls.find(c => c.url === '/teile'); if (parts) await parts.answer(200, { success: true, data: [] });
};

const cases = {
  'Vorschlag, Station, Mitwirkende': async () => {
    const p = load(); await p.pause();
    eq('Weg', p.calls[0].url, '/complete/maintenance/m1/pause?opened=2027-01-01T07:00:00Z');
    eq('Zeitraum', p.at('range').textContent, '08:10 – 10:42 (2:32 h)'); eq('Station', p.at('station').value, 's2'); has('Stationen', p.at('station').textContent, 'Station 2 · Ofen');
    eq('nur Vorgeschlagene', p.at('people').children.length, 1); eq('keine Uhr', p.at('run').hidden, true); eq('kein Hinweis', p.at('other').hidden, true);
    p.at('people-q').value = 'udo'; p.at('people-q').fire('input'); has('Suche findet alle', p.at('people').textContent, 'Udo Büro');
    p.at('min').value = '30'; p.at('min').fire('input'); eq('neu', p.at('range').textContent, '08:10 – 08:40 (0:30 h)');
  },
  'laufende Uhr: kein Feld, wird gestoppt': async () => {
    const p = load(); await p.pause({ stops: 'clock', since: '08:10', since_min: 152 });
    eq('Feld weg', p.at('time').hidden, true); eq('Hinweis', p.at('run').hidden, false); has('Text', p.at('run-text').textContent, 'seit 08:10 (≈ 2:32 h) und wird gestoppt');
    p.at('go').click(); await tick(); eq('ohne Minuten', 'minutes' in p.last().body, false);
  },
  'andere Zeit wird vorher genannt': async () => { const p = load(); await p.pause({ other: 'Deine Zeit läuft noch.' }); eq('sichtbar', p.at('other').hidden, false); has('Text', p.at('other-text').textContent, 'läuft noch'); },
  'Doppelklick sendet einmal, Erfolg schließt': async () => {
    const p = load(); await p.pause(null, { token: 'T1' });
    const x = p.at('people').querySelector('input'); x.checked = true; x.fire('change'); p.at('note').value = ' Kran gesperrt ';
    p.at('go').click(); p.at('go').click(); await tick();
    eq('einmal', p.posts().length, 1); const b = p.last().body; eq('Karte', p.last().auth, 'Bearer T1'); eq('Kennung', b.once.length, 32);
    eq('Inhalt', [b.start, b.minutes, b.note, b.station_id, b.colleagues, b.opened_at].join('|'), '2027-01-01T08:10|152|Kran gesperrt|s2|u2|2027-01-01T07:00:00Z');
    await p.last().answer(200, { success: true, message: 'Unterbrochen', data: {} }); eq('Statusleiste', p.status, 'ok: Unterbrochen'); eq('noch offen', p.isOpen('cp'), true);
    p.esc(); eq('Esc zählt nicht mehr', p.cancelled, 0); await p.wait(900); eq('zu', p.isOpen('cp'), false); eq('fertig', p.done, 'Unterbrochen'); eq('kein Abbruch', p.cancelled, 0);
  },
  'Ablehnung und kein Netz lassen alles stehen': async () => {
    const p = load(); await p.pause(); p.at('note').value = 'Kran'; p.at('go').click(); await tick(); const once = p.last().body.once;
    await p.last().answer(409, { success: false, error: 'Zeit überschneidet sich mit 09:00–09:30.' });
    has('Satz', p.at('msg').textContent, 'überschneidet'); eq('offen', p.isOpen('cp'), true); eq('Notiz bleibt', p.at('note').value, 'Kran'); eq('Knopf frei', p.at('go').disabled, false);
    p.at('go').click(); await tick(); eq('dieselbe Kennung', p.last().body.once, once); await p.last().net(); has('kein Netz', p.at('msg').textContent, 'nur einmal');
    p.esc(); eq('Abbruch', p.cancelled, 1); eq('zu', p.isOpen('cp'), false); await p.pause(); p.at('go').click(); await tick(); eq('neues Fenster: neue Kennung', p.last().body.once !== once, true);
  },
  'ohne Zeit nichts gesendet': async () => { const p = load(); await p.pause(); p.at('min').value = ''; p.at('go').click(); await tick(); eq('nichts', p.posts().length, 0); has('Hinweis', p.at('msg').textContent, 'Zeit angeben'); },
  'Assistent: Übergabe, Stationen, wer ist wo': async () => {
    const p = load(); await wizard(p, { pause: { by: 'Max Muster', at: '10:42', station: 'Presse', station_no: 1, station_count: 2, note: 'Kran <b>gesperrt</b>' }, working: [{ name: 'Eva Muster', station_no: 2 }] });
    eq('Kasten', p.id('cw-hand').textContent, 'Unterbrochen von Max Muster, 10:42, Station 1 von 2 (Presse).Notiz: Kran <b>gesperrt</b>'); eq('kein HTML', p.id('cw-hand').querySelectorAll('b').length, 0);
    const st = p.id('cw-ck').querySelectorAll('[data-stop]'); eq('Stationen', st.map(b => b.textContent.trim().replace(/\s+/g, ' ')).join(','), '1 1/1,2 0/2'); eq('fertige grün', st[0].classList.contains('ok'), true);
    has('gerade hier', p.id('cw-ck').textContent, 'Eva Muster gerade hier'); eq('Knopf', p.id('cw-pause').style.display, '');
    st[0].click(); await tick(); has('gesprungen', p.id('cw-ck').textContent, 'Punkt 1 von 3');
  },
  'Assistent: Unterbrechen speichert erst die Punkte': async () => {
    const p = load(); await wizard(p); p.id('cw-ck-done').checked = true; p.window.cwPause(); await tick();
    has('Punkt zuerst', p.last().url, '/steps/b'); eq('Fenster noch zu', p.isOpen('cp'), false);
    await p.last().answer(200, { success: true, data: { id: 'b', version: 1 } }); eq('Fenster', p.isOpen('cp'), true); has('dann die Auskunft', p.last().url, '/pause?opened=');
    await p.last().answer(200, { success: true, data: INFO }); p.esc(); eq('Esc nur das Fenster', p.isOpen('cw') + ' ' + p.isOpen('cp'), 'true false');
    p.window.cwPause(); await tick(); await p.last().answer(200, { success: true, data: INFO }); p.at('go').click(); await tick(); await p.last().answer(200, { success: true, message: 'Unterbrochen', data: {} }); await p.wait(900);
    eq('beide zu', p.isOpen('cw') + ' ' + p.isOpen('cp'), 'false false'); eq('gemeldet', p.done, 'Unterbrochen');
  },
  'Assistent: ohne Checkliste kein Unterbrechen': async () => { const p = load(); await wizard(p, { can_pause: false, checklist: null }); eq('Knopf', p.id('cw-pause').style.display, 'none'); eq('Kasten', p.id('cw-hand').hidden, true); },
  'Fertig, während andere arbeiten: erst fragen': async () => {
    for (const yes of [true, false]) {
      const p = load(); p.yes = yes; await wizard(p, { checklist: [step('a', 's1', { done: true, value: 'erledigt' })] });
      p.id('cw-noparts').checked = true; p.id('cw-comment').value = 'Alles geprüft'; p.window.cwSubmit(true); await tick();
      await p.last().answer(409, { success: false, error: 'An diesem Auftrag arbeitet noch jemand.', others_open: ['Eva Muster (Station 2)'] });
      has('Frage', p.asked, 'Eva Muster (Station 2)'); eq('Sendungen ' + yes, p.posts().length, yes ? 2 : 1);
      if (yes) { eq('bestätigt', p.last().body.close_others, true); await p.last().answer(200, { success: true, closed: true, message: 'Fertig' }); eq('gespeichert', p.id('cw-msg').textContent, 'Fertig'); }
      else { eq('wieder bedienbar', p.id('cw-finish').disabled, false); eq('offen', p.isOpen('cw'), true); }
    }
  },
  'Karte: abgelaufenes Token still erneuern': async () => {
    const p = load(); await card(p); p.id('cw-ck-done').checked = true; p.window.cwPause(); await tick();
    eq('mit erstem Token', p.last().auth, 'Bearer T1'); await p.last().answer(401, { success: false, code: 'token', error: 'abgelaufen' });
    eq('neues Token', p.last().url, '/terminal/vorgaenge/beenden'); eq('für den Auftrag', p.last().body, 'type=maintenance&id=m1'); await p.last().answer(200, { ok: true, token: 'T2', person: 'u1', card: true });
    has('wiederholt', p.last().url, '/steps/b'); eq('mit neuem Token', p.last().auth, 'Bearer T2');
  },
  'Karte abgemeldet: Eingaben bleiben, Karte erneut vorhalten': async () => {
    const p = load(); await card(p); p.id('cw-comment').value = 'Filter neu'; await p.login('');
    has('Bitte', p.id('cw-msg').textContent, 'Karte bitte erneut vorhalten'); eq('offen', p.isOpen('cw'), true); eq('beschäftigt', p.window.pdhCardBusy(), true); eq('keine Frage', p.window.pdhCardHold(() => {}), false);
    await p.login('Max Muster'); eq('holt Token', p.last().url, '/terminal/vorgaenge/beenden'); await p.last().answer(200, { ok: true, token: 'T2', person: 'u1', card: true });
    has('weiter', p.id('cw-msg').textContent, 'Wieder angemeldet'); eq('Text bleibt', p.id('cw-comment').value, 'Filter neu');
    await p.login('Eva Muster'); eq('andere Person: zu', p.isOpen('cw') + ' ' + p.window.pdhCardBusy(), 'false false');
  },
  'Terminal ohne Kartenpflicht: 422 heißt ebenfalls „Karte weg“': async () => {
    const p = load(); await card(p); p.id('cw-ck-done').checked = true; p.window.cwPause(); await tick(); await p.last().answer(401, { success: false, code: 'token' });
    await p.last().answer(422, { error: 'Bitte eine Person wählen oder die Karte vorhalten.' }); has('Bitte', p.id('cw-msg').textContent, 'Karte bitte erneut vorhalten');
  },
  'andere Person bekommt das Token nicht': async () => {
    const p = load(); await card(p); p.id('cw-ck-done').checked = true; p.window.cwPause(); await tick(); await p.last().answer(401, { success: false, code: 'token' }); const n = p.calls.length;
    await p.last().answer(200, { ok: true, token: 'T9', person: 'u2', card: true }); eq('nichts gesendet', p.calls.length, n);
  },
  'andere Karte: erst Unterbrechen anbieten': async () => {
    const p = load(); await card(p); let went = 0; const go = () => { went++; return Promise.resolve(); };
    eq('übernommen', p.window.pdhCardHold(go), true); eq('wartet', went, 0); await p.ask('Im Rundgang bleiben'); eq('bleibt', went + ' ' + p.isOpen('cw'), '0 true');
    p.window.pdhCardHold(go); await p.ask('Unterbrechen'); eq('Fenster', p.isOpen('cp'), true); await p.last().answer(200, { success: true, data: INFO }); eq('noch nicht', went, 0);
    p.at('go').click(); await tick(); await p.last().answer(200, { success: true, message: 'Unterbrochen', data: {} }); await p.wait(900); await tick(); eq('danach die andere Karte', went, 1); eq('gemeldet', p.done, 'Unterbrochen');
  },
  'andere Karte: ohne Unterbrechen wechseln': async () => {
    const p = load(); await card(p); let went = 0; p.window.pdhCardHold(() => { went++; return p.login('Eva Muster'); }); await p.ask('Ohne Unterbrechen wechseln'); eq('gewechselt', went + ' ' + p.isOpen('cw'), '1 false');
  },
  'nur Unterbrechen-Token': async () => {
    const p = load(); p.window.pdhCardComplete('maintenance', 'm1', () => p.done.push('zu'), { token: 'T1', who: 'Max Muster', person: 'u1', card: true, only: 'pause' }); await p.last().answer(401, { success: false, code: 'token' });
    eq('neues Token', p.last().url, '/terminal/vorgaenge/unterbrechen'); await p.last().answer(200, { ok: true, token: 'T2', person: 'u1', card: true }); await p.last().answer(200, { success: true, data: INFO }); eq('Zeitraum', p.at('range').textContent, '08:10 – 10:42 (2:32 h)');
  },
  'Terminal: Sprung zur Station hier': async () => {
    const p = load(); await wizard(p, { checklist: [step('a', 's1'), step('b', 's2'), step('c', 's2', { done: true, value: 'erledigt' })] }, { stations: ['s2'] }); has('Punkt der Station', p.id('cw-ck').textContent, 'Punkt 2 von 3');
  },
};
// Assistent am Terminal mit Karte
const card = async p => {
  p.window.pdhCardComplete('maintenance', 'm1', j => p.done.push(j.message), { token: 'T1', who: 'Max Muster', person: 'u1', card: true, pre: [], stations: [] });
  await p.last().answer(200, { success: true, data: { Type: 'maintenance', Label: 'Wartung', Title: 'Rundgang', can_finish: true, can_wait: true, can_pause: true, suggest_start: '2027-01-01T08:00', booked_min: 5, parts_url: '', colleagues: [],
    checklist: [step('a', 's1', { done: true, value: 'erledigt' }), step('b', 's2'), step('c', 's2')] } });
};
(async () => {
  for (name of Object.keys(cases)) { try { await cases[name](); } catch (e) { fails.push(name + ': ' + e.stack); } }
  if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
  console.log(Object.keys(cases).length + ' Fälle');
})();

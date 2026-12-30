// Werkzeugwechsel: Scannen im Schritt „Rein“ mit echten Tastenfolgen (TestToolingScanDOM).
// Aufruf: node tooling_scan_dom.js <pdh-tooling-scan.js> <pdh-tooling.js>
'use strict';
const path = require('path'), dom = require('./script_dom.js');
const fails = [];
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(what + ': ' + got + ' – erwartet: ' + want); };

// Ergänzungen zur Attrappe: Felder mit Haken, Fangphase, Selektoren ohne Anführungszeichen
const P = dom.Node.prototype, attr = (k, d) => ({ configurable: true, get() { return k in this.attrs ? this.attrs[k] : d; }, set(v) { this.attrs[k] = String(v); } });
Object.defineProperty(P, 'name', attr('name', ''));
Object.defineProperty(P, 'type', attr('type', ''));
Object.defineProperty(P, 'parentNode', { get() { return this.parent; } });
Object.defineProperty(P, 'form', { get() { return this.closest('form'); } });
Object.defineProperty(P, 'disabled', { get() { return 'disabled' in this.attrs; }, set(v) { if (v) this.attrs.disabled = ''; else delete this.attrs.disabled; } });
Object.defineProperty(P, 'checked', { get() { return 'checked' in this.attrs; }, set(v) {
  if (v && this.type === 'radio') root(this).walk([]).forEach(n => { if (n.attrs.name === this.attrs.name) delete n.attrs.checked; });
  if (v) this.attrs.checked = ''; else delete this.attrs.checked;
} });
const root = n => { while (n.parent) n = n.parent; return n; };
const plain = P.matches1;
P.matches1 = function (sel) {
  const free = /:not\(:disabled\)/.test(sel);
  return plain.call(this, sel.replace(/:not\(:disabled\)/g, '').replace(/\[([\w-]+)=([^"\]]+)\]/g, '[$1="$2"]')) && !(free && this.disabled);
};
P.dispatchEvent = function (e) { this.fire(e.type, { detail: e.detail }); };
P.hasAttribute = function (k) { return k in this.attrs; };
P.append = function (...n) { n.forEach(x => this.appendChild(x)); };
global.Event = global.CustomEvent = function (type, o) { this.type = type; this.detail = o && o.detail; };
let sent = '';
P.submit = function () { sent = this.attrs.action || 'gesendet'; };

const tool = (id, num, eng, checked) => `<label data-tl-find="${num} ${eng} Band" data-tl-num="${num}" data-tl-eng="${eng}"><input type="radio" name="rein" value="${id}" data-tl-label="${num}"${checked ? ' checked' : ''}><span>${num}</span></label>`;
const page = pre => `<form data-tl-wizard data-tl-start="rein" data-tl-now="2026-12-30T08:00"><input type="hidden" name="at0" value="2026-12-30T06:00">
<ol data-tl-steps hidden></ol>
<section data-tl-step="Wann" data-tl-key="wann"><button type="button" data-tl-ago="0">jetzt</button><button type="button" data-tl-ago="15">vor 15</button><input type="datetime-local" name="at" value=""></section>
<section data-tl-step="Rein" data-tl-key="rein"><input type="text" id="tl-scan" data-tl-filter><p data-tl-nohit hidden>Kein passendes Werkzeug</p>
<div data-tl-list>${tool('a', 'WZ-00001', '7', pre)}${tool('b', 'WZ-00002', '12')}${tool('c', 'WZ-00003', '9')}${tool('d', 'WZ-00004', '9')}</div>
<input type="checkbox" name="nichts" value="1" data-tl-none></section>
<section data-tl-step="Prüfen" data-tl-check><h2 data-tl-sumhead hidden></h2><dl data-tl-summary hidden></dl></section>
<div data-tl-msg hidden></div><div data-tl-nav hidden><button type="button" data-tl-back></button><button type="button" data-tl-next></button></div></form>`;

function open(html) {
  const { body, document } = dom.open(html), capture = {};
  document.querySelectorAll = s => body.querySelectorAll(s);
  document.addEventListener = (t, f, c) => { if (c) (capture[t] = capture[t] || []).push(f); else body.addEventListener(t, f); };
  global.document = document; global.window = { document };
  process.argv.slice(2).forEach(f => { const p = path.resolve(f); delete require.cache[p]; require(p); });
  let now = 1e6;
  const key = (el, k) => { // Fangphase, dann aufwärts
    let stop = false;
    const e = { type: 'keydown', key: k, target: el, timeStamp: now, preventDefault() {}, stopPropagation() { stop = true; } };
    (capture.keydown || []).forEach(f => f(e));
    for (let n = el; n && !stop; n = n.parent) (n.on && n.on.keydown || []).forEach(f => f(e));
  };
  const q = s => body.querySelector(s);
  return {
    q, body,
    tap: v => { const r = q(`[value="${v}"]`); r.checked = true; r.fire('change'); return r; },
    scan: (el, code, gap) => { // wie ein Handscanner: Zeichen, dann Eingabetaste
      now += 5000;
      if (el.attrs.id === 'tl-scan') el.value = '';
      for (const k of code) { now += gap || 10; key(el, k); if (el.attrs.id === 'tl-scan') { el.value += k; el.fire('input'); } }
      now += gap || 10; key(el, 'Enter');
    },
    picked: () => { const r = q('[name="rein"]:checked'); return r ? r.value : ''; },
    step: () => { const li = q('[aria-current]'); return li ? li.textContent : ''; },
    nohit: () => (q('[data-tl-nohit]').hidden ? '' : q('[data-tl-nohit]').textContent), msg: () => (q('[data-tl-msg]').hidden ? '' : q('[data-tl-msg]').textContent),
  };
}

for (const focus of [true, false]) {
  const w = focus ? 'im Feld: ' : 'ohne Fokus: ', el = p => (focus ? p.q('#tl-scan') : p.q('[data-tl-key="rein"]'));
  let p = open(page());
  p.tap('a'); p.scan(el(p), 'WZ-00099');
  eq(w + 'kein Treffer', [p.picked(), p.step(), p.nohit()], ',2 Rein,Kein passendes Werkzeug');
  p.q('[data-tl-next]').click();
  eq(w + 'Weiter danach', [p.step(), p.msg()], '2 Rein,Bitte ein Werkzeug wählen.');
  p = open(page(true));
  eq(w + 'vorgewählt', p.picked(), 'a');
  p.scan(el(p), 'http://x/werkzeuge/11111111-2222-3333-4444-555555555555');
  eq(w + 'vorgewählt, fremder QR-Code', [p.picked(), p.step(), p.nohit()], ',2 Rein,Kein passendes Werkzeug');
  p = open(page());
  p.tap('b'); p.scan(el(p), '7');
  eq(w + 'einstellige Gravur', [p.picked(), p.step()], focus ? 'a,3 Prüfen' : 'a,2 Rein');
  p = open(page());
  p.tap('b'); p.scan(el(p), '5');
  eq(w + 'einstellig, kein Treffer', [p.picked(), p.step()], ',2 Rein');
  p = open(page());
  p.tap('a'); p.scan(el(p), '3'); // Gravur 3 ist nicht im Lager, WZ-00003 passt nur zum Teil
  eq(w + 'nur Teil der Nummer', [p.picked(), p.step(), p.nohit()], ',2 Rein,Nummer und Gravur passen nicht genau. Bitte das richtige Werkzeug antippen.');
  p = open(page());
  p.tap('a'); p.scan(el(p), '9');
  eq(w + 'doppelte Gravur', [p.picked(), p.step(), p.nohit()], ',2 Rein,Mehrere Werkzeuge passen. Bitte eines antippen.');
  p.tap('c'); eq(w + 'Hinweis erledigt', p.nohit(), '');
  p.scan(el(p), 'WZ-00099'); eq(w + 'wieder kein Treffer', p.nohit(), 'Kein passendes Werkzeug');
  p = open(page());
  p.tap('c'); p.scan(el(p), '9'); // schon angetippt und dieselbe Gravur: Gescannt sein kann auch das andere
  eq(w + 'doppelte Gravur, eines davon gewählt', [p.picked(), p.step(), p.nohit()], ',2 Rein,Mehrere Werkzeuge passen. Bitte eines antippen.');
  p.q('[data-tl-next]').click();
  eq(w + 'Weiter ohne Wahl', [p.picked(), p.step(), p.msg()], ',2 Rein,Bitte ein Werkzeug wählen.');
  p = open(page().replace('value="c"', 'value="c" checked')); // vorgewählt (rein=)
  p.scan(el(p), '9');
  eq(w + 'doppelte Gravur, eines vorgewählt', [p.picked(), p.step()], ',2 Rein');
  p.tap('c'); p.q('[data-tl-next]').click();
  eq(w + 'danach angetippt', [p.picked(), p.step()], 'c,3 Prüfen');
}
let p = open(page().replace('value="d"', 'value="d" data-tl-blunt').replace('data-tl-eng="9"', 'data-tl-eng="8"'));
eq('Kopf mit stumpfen Messern gesperrt', p.q('[value="d"]').disabled, true);
p.scan(p.q('#tl-scan'), 'WZ-00004');
eq('Kopf mit stumpfen Messern gescannt', [p.picked(), p.step(), p.nohit()], ',2 Rein,In diesem Kopf stecken stumpfe Messer. Bitte sie zuerst tauschen.');
p = open(page()); // Taste aus der Liste heraus, kein Scanner
p.scan(p.tap('a'), '');
eq('Eingabetaste ohne Code', [p.picked(), p.step()], 'a,3 Prüfen');
p = open(page()); // Suche von Hand: Die Auswahl bleibt, solange sie zur Eingabe passt
p.tap('b'); p.q('#tl-scan').value = 'wz-0000'; p.q('#tl-scan').fire('input');
eq('Auswahl passt zur Suche', p.picked(), 'b');
p.q('#tl-scan').value = ''; p.q('#tl-scan').fire('input');
eq('Suche geleert', p.picked(), 'b');

// Laufleistung: Was der Server ablehnen würde, sagt schon „Weiter“ am Feld
const lauf = page().replace('<section data-tl-step="Rein"', '<section data-tl-step="Laufleistung" data-tl-key="lauf"><input type="text" name="w_h" data-tl-unit="h"></section><section data-tl-step="Rein"').replace('data-tl-start="rein"', 'data-tl-start="lauf"');
for (const [v, ok] of [['abc', 0], ['-5', 0], ['1.500', 0], ['12 h', 0], ['', 1], ['1200', 1], ['0,5', 1], ['0.500', 1], ['1.200,5', 1]]) {
  p = open(lauf);
  const f = p.q('[name="w_h"]');
  f.value = v; p.q('[data-tl-next]').click();
  eq('Laufleistung „' + v + '“', [p.step(), p.msg(), f.getAttribute('aria-invalid') || ''], ok ? '3 Rein,,' : '2 Laufleistung,Bitte eine Zahl eintragen, z. B. 1200 oder 0,5 – ohne Tausenderpunkt.,true');
}

// Kleinteile: „Weiter“ prüft die Menge gegen Bestand und Einheit, „Prüfen“ nennt die Einheit des Teils
const teil = (of, whole) => page().replace('<input type="checkbox" name="nichts"', `<label data-tl-find="KT-1"><input type="radio" name="rein" value="k" data-tl-switch="rein" data-tl-value="teil" data-tl-label="KT-1" data-tl-have="50" data-tl-of="${of}"${whole ? ' data-tl-whole' : ''}></label><label data-tl-when="rein=teil"><input type="text" name="in_qty"></label><input type="checkbox" name="nichts"`);
const ask = 'Bitte angeben, wie viele eingebaut werden – eine Zahl größer als 0.';
for (const [v, whole, want] of [['', 1, ask], ['0', 1, ask], ['abc', 1, ask], ['-2', 1, ask], ['1.500', 1, ask], ['51', 1, 'So viele liegen dort nicht.'], ['1,5', 1, 'Bitte eine ganze Zahl angeben.'], ['50', 1, ''], ['1,5', 0, '']]) {
  p = open(teil(whole ? 'Pck' : 'm', whole));
  p.tap('k');
  const f = p.q('[name="in_qty"]');
  f.value = v; p.q('[data-tl-next]').click();
  eq('Einbaumenge „' + v + '“', [p.step(), p.msg(), f.getAttribute('aria-invalid') || ''], want ? '2 Rein,' + want + ',true' : '3 Prüfen,,');
  if (!want) eq('Zusammenfassung', p.q('[data-tl-summary]').textContent.includes(v + (whole ? ' Pck' : ' m')), true);
}

// „jetzt“ meint den Augenblick des Antippens, nicht das Öffnen der Seite (08:00, nach einem Fehler steht at0 noch auf 06:00)
const real = Date.now;
p = open(page());
Date.now = () => real() + 20 * 60000;
p.q('[data-tl-ago="0"]').click(); eq('jetzt', p.q('[name="at"]').value, '2026-12-30T08:20');
p.q('[data-tl-ago="15"]').click(); eq('vor 15 Minuten', p.q('[name="at"]').value, '2026-12-30T08:05');
Date.now = real;

// Auswahl der Einsatzstelle: Der Scanner sucht wie das Feld
p = open('<form action="/terminal/werkzeug"><input type="text" name="code" data-tl-scan-first></form><h2>x</h2>');
p.scan(p.q('h2'), '7');
eq('vor der Einsatzstelle', [p.q('[name="code"]').value, sent], '7,/terminal/werkzeug');

if (fails.length) { console.log(fails.join('\n')); process.exit(1); }

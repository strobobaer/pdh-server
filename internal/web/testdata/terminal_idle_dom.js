// Leerlauf-Zeitgeber aus terminal.js (TestTerminalScriptIdleHold): der Block wird aus der echten Datei geschnitten und mit
// nachgebildetem document, body und Zeitgebern ausgeführt. Aufruf: node terminal_idle_dom.js <terminal.js>.
'use strict';
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8').replace(/\r\n/g, '\n'); // Arbeitskopie unter Windows mit CRLF
const a = src.indexOf('  var idle = parseInt(body.dataset.idle, 10) || 0;');
const b = a < 0 ? -1 : src.indexOf('\n  }\n', a);
if (a < 0 || b < 0) { process.stderr.write('Leerlauf-Block in terminal.js nicht gefunden\n'); process.exit(1); }
const block = src.slice(a, b + 4);

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };

function run(mode) {
  const st = { now: 0, timers: [], on: {}, events: [], replaced: [], left: 0 };
  const body = { dataset: { idle: '60' } };
  const document = {
    addEventListener(t, f) { (st.on[t] = st.on[t] || []).push(f); },
    dispatchEvent(e) { st.events.push(e.type); (st.on[e.type] || []).forEach(f => f(e)); return true; },
  };
  const setTimeout = (f, ms) => { const t = { f, at: st.now + ms, off: false }; st.timers.push(t); return t; };
  const clearTimeout = t => { if (t) t.off = true; };
  const location = { replace: u => st.replaced.push(u) };
  class CustomEvent { constructor(t) { this.type = t; } }
  const leaveVorgang = () => { st.left++; };
  new Function('body', 'document', 'setTimeout', 'clearTimeout', 'location', 'CustomEvent', 'mode', 'leaveVorgang', block)(
    body, document, setTimeout, clearTimeout, location, CustomEvent, mode, leaveVorgang);
  st.advance = ms => {
    const end = st.now + ms;
    for (;;) {
      const due = st.timers.filter(t => !t.off && t.at <= end).sort((x, y) => x.at - y.at)[0];
      if (!due) break;
      st.now = due.at; due.off = true; due.f();
    }
    st.now = end;
  };
  st.body = body; st.document = document; st.CustomEvent = CustomEvent;
  return st;
}

const cases = {
  'ohne Anhalten: nach data-idle zurück wie bisher': () => {
    const st = run('assistent');
    st.advance(59000);
    eq('nach 59 s', st.replaced.length, 0);
    st.advance(1000);
    eq('nach 60 s zurück', st.replaced.join(','), '/terminal');
    eq('pdh-idle gesendet', st.events.indexOf('pdh-idle') >= 0, true);
  },
  'Berührung setzt zurück wie bisher': () => {
    const st = run('assistent');
    st.advance(50000);
    (st.on.pointerdown || []).forEach(f => f({}));
    st.advance(59000);
    eq('nicht zurück', st.replaced.length, 0);
    st.advance(1000);
    eq('dann zurück', st.replaced.length, 1);
  },
  'angehalten (data-idle-hold): nicht zurück, bis der Assistent freigibt': () => {
    const st = run('assistent');
    st.body.dataset.idleHold = '1';
    st.advance(600000);
    eq('nicht zurück', st.replaced.length, 0);
    eq('kein pdh-idle', st.events.indexOf('pdh-idle'), -1);
    st.body.dataset.idleHold = '';
    st.document.dispatchEvent(new st.CustomEvent('pdh-idle-reset'));
    st.advance(59000);
    eq('59 s nach der Freigabe', st.replaced.length, 0);
    st.advance(1000);
    eq('60 s nach der Freigabe zurück', st.replaced.join(','), '/terminal');
  },
  'Vorgang: Rückkehr über leaveVorgang wie bisher': () => {
    const st = run('vorgang');
    st.advance(60000);
    eq('leaveVorgang', st.left, 1);
    eq('kein replace', st.replaced.length, 0);
  },
};

for (const [k, f] of Object.entries(cases)) {
  name = k;
  try { f(); } catch (e) { fails.push(k + ': ' + (e && e.stack || e)); }
}
if (fails.length) { process.stderr.write(fails.join('\n') + '\n'); process.exit(1); }
process.stdout.write('ok\n');

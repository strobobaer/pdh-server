// Verhalten von pdh-settings.js samt pdh-edit.js (TestSettingsScriptBehaviour).
// Aufruf: node settings_dom.js <pdh-settings.js> <pdh-edit.js>. Das Gerüst der Seite steht hier im Text:
// zwei Einstellformulare (data-settings-form), ein Aktionsformular mit Testen-Knopf und ein Link.
'use strict';
const fs = require('fs');
const dom = require('./script_dom.js'), tick = dom.tick, Node = dom.Node;
const settingsJS = fs.readFileSync(process.argv[2], 'utf8');
const editJS = fs.readFileSync(process.argv[3], 'utf8');
const saveJS = fs.readFileSync(process.argv[4], 'utf8');

// was die Attrappe nicht kann, hier ergänzt
const P = Node.prototype;
Object.defineProperties(P, {
  name: { get() { return this.attrs.name; } },
  type: { get() { return this.attrs.type || 'text'; }, set(v) { this.attrs.type = v; } },
  href: { get() { return this.attrs.href; } },
  target: { get() { return this.attrs.target; } },
  checked: { get() { return this._c !== undefined ? this._c : 'checked' in this.attrs; }, set(v) { this._c = !!v; } },
});
P.hasAttribute = function (k) { return k in this.attrs; };
P.remove = function () { this.detach(); };
P.dispatchEvent = function (ev) { return this.fire(ev.type); };
P.removeEventListener = function () {};

const PAGE = '<div class="wt-main">' +
  '<form id="f1" method="POST" action="/core/settings/due-dates" data-settings-form="Standard-Fälligkeiten">' +
  '<input id="a" name="a" value="1" type="text"><input id="c" name="c" type="checkbox" checked><button type="submit">Speichern</button></form>' +
  '<form id="f2" method="POST" action="/core/settings/setup-web" data-settings-form="Rüstzeiten"><input id="b" name="b" value="x" required></form>' +
  '<form id="act" method="POST" action="/core/settings/test"><input id="probe" name="probe" value="p"><button id="testen" type="button" hx-post="/t">Testen</button></form>' +
  '<div id="uni" data-settings-watch="UniFi"><form id="w1" hx-post="/admin/server-config/unifi" hx-target="#uni"><input id="u" name="u" value="a" type="text"><button id="wb" type="submit">Speichern</button></form>' +
  '<form id="w2" hx-post="/admin/server-config/unifi/check" hx-target="#uni"><input id="v" name="v" value="1" type="text"></form>' +
  '<form id="h1" hx-post="/admin/server-config/certs/settings" hx-target="#uni" data-settings-form="Zertifikate"><input id="hm" name="hm" value="e" type="text"></form>' +
  '<form id="k1" hx-post="/admin/server-config/ssh/key/generate" hx-target="#uni" data-band-action><input id="kk" name="kk" value="" type="text"></form></div>' +
  '<a id="lnk" href="/tickets">Weg</a></div>' +
  '<button id="band" type="button" data-ribbon-action="settings-save" title="Änderungen speichern"><span>Speichern</span></button>';

// tweak: Seite vor dem Laden abwandeln (z. B. gesperrte Formulare)
function load(loc, tweak) {
  const p = { log: [], sent: [], commits: 0, valid: true, on: {}, asked: [], buttons: [], answer: true }, { body, document } = dom.open(tweak ? tweak(PAGE) : PAGE);
  document.addEventListener = (t, f) => body.addEventListener(t, f);
  document.removeEventListener = () => {};
  document.querySelectorAll = s => body.querySelectorAll(s);
  p.loc = Object.assign({ pathname: '/core/settings', hash: '', search: '', href: '', replaced: '', replace(u) { this.replaced = u; } }, loc);
  const window = { setGlobalStatus: (k, m) => p.log.push(k + ': ' + m), addEventListener: (t, f) => { p.on[t] = f; }, confirm: m => { p.asked.push(m); return p.answer; } };
  p.window = window; p.body = body; p.document = document;
  const run = s => new Function('window', 'document', 'location', 'Event', s)(window, document, p.loc, Event);
  run(editJS);
  const commit = window.pdhEdit.commit; window.pdhEdit.commit = () => { p.commits++; commit(); };
  run(saveJS);
  run(settingsJS);
  const id = x => document.getElementById(x);
  ['f1', 'f2', 'act', 'w1', 'w2', 'h1', 'k1'].forEach(i => {
    const f = id(i);
    if (!f) return; // abgewandelte Seite ohne dieses Formular (Cockpit)
    f.requestSubmit = b => { p.sent.push(i); p.buttons.push(b ? b.id : ''); };
    f.reportValidity = () => (i === 'f2' ? p.valid : true);
    f.reset = () => f.querySelectorAll('input').forEach(el => { el._v = undefined; el._c = undefined; });
  });
  p.id = id;
  // eine Eingabe wie von Hand: Fokus, neuer Wert, Ereignisse
  p.edit = (x, v) => { const el = id(x); el.focus(); if (el.type === 'checkbox') el.checked = v; else el.value = v; el.fire('input'); el.fire('change'); };
  p.dialog = () => body.querySelector('.fe-ask');
  p.press = async text => { const b = p.dialog().querySelectorAll('button').find(x => x.textContent === text); b.onclick(); await tick(); };
  p.click = (x, extra) => { const e = id(x).fire('click', Object.assign({ button: 0 }, extra)); return e; };
  // Absenden wie der Browser: erst die Fensterebene (Aufnahme), dann das Dokument
  p.submit = x => { const e = { type: 'submit', target: id(x), preventDefault() { this.prevented = true; }, stopPropagation() {} }; if (p.on.submit) p.on.submit(e); const r = id(x).fire('submit', { target: id(x) }); return { prevented: e.prevented || r.prevented }; };
  return p;
}

const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };

const cases = {
  // (a) nichts geändert: Hinweis, nichts gesendet
  'keine Änderung': async () => {
    const p = load();
    const r = p.window.pdhSettings.save();
    eq('Ergebnis', r, true); eq('Meldung', p.log.pop(), 'ok: Keine Änderungen zu speichern.'); eq('gesendet', p.sent.length, 0);
    eq('Bearbeitung aktiv', p.window.pdhEdit.active(), true); eq('keine Schritte', p.window.pdhEdit.dirty(), false);
  },
  // (b) geändert: prüfen, Schritte als gespeichert markieren, genau einmal senden; zweites Speichern wartet auf dasselbe
  'speichern': async () => {
    const p = load();
    p.edit('a', '2'); eq('Schritt', p.window.pdhEdit.dirty(), true);
    let checked = 0; p.id('f1').reportValidity = () => { checked++; return true; };
    const r = p.window.pdhSettings.save();
    eq('Versprechen', typeof r.then, 'function'); eq('geprüft', checked, 1); eq('Schritte', p.window.pdhEdit.dirty(), false);
    eq('commit', p.commits, 1); eq('gesendet', p.sent.join(), 'f1');
    eq('zweites Speichern', p.window.pdhSettings.save() === r, true); eq('nicht doppelt', p.sent.length, 1);
  },
  // (c) ungültiges Pflichtfeld: nichts gesendet, Schritte bleiben
  'ungültig': async () => {
    const p = load(); p.valid = false;
    p.edit('b', ''); eq('Schritt', p.window.pdhEdit.dirty(), true);
    eq('Ergebnis', p.window.pdhSettings.save(), false); eq('gesendet', p.sent.length, 0); eq('commit', p.commits, 0); eq('Schritte', p.window.pdhEdit.dirty(), true);
  },
  // (d) Verwerfen: Feld wieder alt, Bearbeitung beginnt neu, danach nichts mehr zu speichern
  'verwerfen': async () => {
    const p = load();
    p.edit('a', '9'); p.edit('c', false);
    p.window.pdhSettings.reset();
    eq('Feld', p.id('a').value, '1'); eq('Haken', p.id('c').checked, true);
    eq('Bearbeitung', p.window.pdhEdit.active(), true); eq('Schritte', p.window.pdhEdit.dirty(), false);
    eq('nichts zu speichern', p.window.pdhSettings.save(), true); eq('gesendet', p.sent.length, 0);
  },
  // (e) Link mit Änderung: Nachfrage; „Speichern“ sendet das Formular und geht nicht weg; „Verwerfen“ geht
  'Link mit Änderung': async () => {
    let p = load();
    p.edit('a', '2');
    const e = p.click('lnk'); eq('abgefangen', e.prevented, true); eq('Frage da', !!p.dialog(), true); eq('noch hier', p.loc.href, '');
    await p.press('Speichern'); eq('gesendet', p.sent.join(), 'f1'); eq('nicht weg', p.loc.href, '');
    p = load();
    p.edit('a', '2'); p.click('lnk'); await p.press('Verwerfen');
    eq('weg', p.loc.href, '/tickets'); eq('Feld zurück', p.id('a').value, '1'); eq('nicht gesendet', p.sent.length, 0);
    p = load();
    p.click('lnk'); eq('ohne Änderung keine Frage', !!p.dialog(), false);
  },
  // (f) Aktionsformular: seine Eingaben sind keine Schritte; sein Absenden mit offener Änderung fragt nach
  'Aktionsformular': async () => {
    const p = load();
    p.edit('probe', 'q'); eq('kein Schritt', p.window.pdhEdit.dirty(), false);
    p.edit('a', '2'); eq('Schritt', p.window.pdhEdit.dirty(), true);
    const e = p.submit('act'); eq('abgefangen', e.prevented, true); eq('Frage da', !!p.dialog(), true);
  },
  // (g) alte Anker: Umleitung auf den Abschnitt; nicht, wenn schon ein Abschnitt gewählt ist; nicht auf anderen Seiten
  'Anker': async () => {
    let p = load({ hash: '#autologout' });
    eq('Umleitung', p.loc.replaced, '/core/settings?abschnitt=abmelden'); eq('Skript endet', p.window.pdhSettings, undefined);
    p = load({ hash: '#setup', search: '?x=1' }); eq('mit Abfrage', p.loc.replaced, '/core/settings?x=1&abschnitt=ruestzeiten');
    p = load({ hash: '#autologout', search: '?abschnitt=push' }); eq('schon gewählt', p.loc.replaced, '');
    p = load({ hash: '#autologout', pathname: '/admin/server-config' }); eq('andere Seite', p.loc.replaced, '');
    p = load({ hash: '#unbekannt' }); eq('unbekannter Anker', p.loc.replaced, '');
  },
  // Die Antwort ersetzt das gesendete Formular samt Karte: htmx 1.9 meldet das Ende dann an einem verbliebenen
  // Vorfahren, detail.elt ist dieser Vorfahr – nur detail.requestConfig.elt nennt noch das Formular. Ohne das hielt das
  // Skript das Speichern 60 s für laufend und verwarf den nächsten Klick („Trotzdem aktualisieren“).
  'Antwort ersetzt das Formular': async () => {
    for (const [ev, ok] of [['htmx:afterRequest', true], ['htmx:sendError', false]]) {
      const p = load(), w1 = p.id('w1');
      eq(ev + ': erster Klick', p.submit('w1').prevented, undefined);
      w1.detach();
      p.body.fire(ev, { detail: { successful: ok, elt: p.body, requestConfig: { elt: w1 } } });
      eq(ev + ': zweiter Klick geht durch', p.submit('w2').prevented, undefined);
      eq(ev + ': keine Sperrmeldung', p.log.some(x => x.indexOf('Speichern läuft') >= 0), false);
    }
  },
  // (h) Testen-Knopf (hx-post) im Aktionsformular löst keinen Wächter aus – auch nicht mit offener Änderung
  'Testen-Knopf': async () => {
    const p = load();
    p.edit('a', '2');
    const e = p.click('testen'); eq('nicht abgefangen', e.prevented, undefined); eq('keine Frage', !!p.dialog(), false);
  },
  // Speichern-Knopf im Abschnitt: pdh-edit.js fragt nicht noch einmal
  'Speichern im Abschnitt': async () => {
    const p = load();
    p.edit('a', '2');
    const e = p.submit('f1'); eq('nicht abgefangen', e.prevented, undefined); eq('keine Frage', !!p.dialog(), false); eq('commit', p.commits, 1);
  },
  // W2: Neuladen/Zurück/Tab schließen fragt der Browser, solange etwas ungespeichert ist
  'beforeunload': async () => {
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(e); return e.prevented === true && e.returnValue === ''; };
    let p = load();
    eq('ohne Änderung', ask(p), false);
    p.edit('a', '2'); eq('mit Änderung', ask(p), true);
    p.window.pdhSettings.reset(); eq('nach Verwerfen', ask(p), false);
    p = load(); p.edit('a', '2'); p.window.pdhSettings.save(); eq('beim Speichern', ask(p), false);
    p = load(); p.edit('a', '2'); p.submit('f1'); eq('beim Absenden des Formulars', ask(p), false);
    p = load(); p.edit('a', '2'); p.edit('a', '1'); eq('Wert wieder wie gespeichert', ask(p), false);
    p = load(); p.edit('a', '2'); p.click('lnk'); await p.press('Verwerfen'); eq('nach Verwerfen in der Nachfrage', ask(p), false);
    p = load(); p.edit('probe', 'q'); eq('nur Aktionsformular', ask(p), false);
  },
  // N1: Formulare, die über eigene Knöpfe speichern (data-settings-watch), werden überwacht
  'überwachtes Formular': async () => {
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(e); return e.prevented === true && e.returnValue === ''; };
    const done = (p, ok) => p.id('w1').fire('htmx:afterRequest', { detail: { successful: ok, elt: p.id('w1') } });
    let p = load();
    eq('ohne Änderung', ask(p), false);
    p.edit('u', 'b'); eq('mit Änderung', ask(p), true);
    p.submit('w1'); eq('beim Speichern noch ungespeichert', ask(p), true);
    done(p, true); eq('nach erfolgreichem Speichern', ask(p), false);
    p = load(); p.edit('u', 'b'); p.submit('w1'); done(p, false); eq('nach Fehler', ask(p), true);
    p.click('lnk'); eq('Nachfrage nach Fehler', !!p.dialog(), true);
    p = load(); p.edit('u', 'b'); p.click('lnk'); eq('Blattwechsel fragt', !!p.dialog(), true); eq('noch hier', p.loc.href, '');
    await p.press('Verwerfen'); eq('Verwerfen geht weiter', p.loc.href, '/tickets'); eq('nicht gesendet', p.sent.length, 0);
    // „Speichern“ in der Nachfrage sendet auch ein Formular mit eigenem Knopf (mit diesem Knopf), nie eines mit data-band-action
    p = load(); p.edit('u', 'b'); p.click('lnk'); await p.press('Speichern');
    eq('eigener Knopf: gesendet', p.sent.join(), 'w1'); eq('mit seinem Knopf', p.buttons.join(), 'wb'); eq('wartet auf die Antwort', p.loc.href, '');
    p = load(); p.edit('kk', 'b'); p.click('lnk'); await p.press('Speichern');
    eq('Befehlsformular: nichts gesendet', p.sent.length, 0); eq('Befehlsformular: bleibt', p.loc.href, ''); eq('Befehlsformular: Nachfrage bleibt', !!p.dialog(), true);
    // ein Einstellformular mit hx-post (h1) wartet auf die Antwort
    const doneH = (q, ok) => q.id('h1').fire('htmx:afterRequest', { detail: { successful: ok, elt: q.id('h1') } });
    p = load(); p.edit('hm', 'x'); p.click('lnk'); await p.press('Speichern');
    eq('Speichern sendet', p.sent.join(), 'h1'); eq('wartet auf die Antwort', p.loc.href, '');
    doneH(p, true); await tick(); await tick(); eq('danach weiter', p.loc.href, '/tickets');
    p = load(); p.edit('hm', 'x'); p.click('lnk'); await p.press('Speichern'); doneH(p, false); await tick(); await tick();
    eq('Fehler: bleibt', p.loc.href, ''); eq('Nachfrage bleibt', !!p.dialog(), true);
    p = load(); p.edit('u', 'b'); p.window.pdhSettings.reset(); eq('nach Verwerfen', ask(p), false);
  },
  // P1: Antwort mit 200, aber X-PDH-Error im Kopf = Fehler: das Formular bleibt geändert, nichts geht weiter
  '200 mit X-PDH-Error': async () => {
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(e); return e.prevented === true && e.returnValue === ''; };
    const bad = p => p.id('w1').fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('w1'), xhr: { getResponseHeader: k => (k === 'X-PDH-Error' ? 'Abgelehnt' : null) } } });
    let p = load(); p.edit('u', 'b'); p.submit('w1'); bad(p); eq('bleibt geändert', ask(p), true);
    const badH = q => q.id('h1').fire('htmx:afterRequest', { detail: { successful: true, elt: q.id('h1'), xhr: { getResponseHeader: k => (k === 'X-PDH-Error' ? 'Abgelehnt' : null) } } });
    p = load(); p.edit('hm', 'x'); p.click('lnk'); await p.press('Speichern'); badH(p); await tick(); await tick();
    eq('keine Navigation', p.loc.href, ''); eq('Nachfrage bleibt', !!p.dialog(), true);
  },
  // P2: nur die Antwort auf die eigene Anfrage zählt; bei outerHTML ist das Formular schon abgehängt
  'fremde Anfragen': async () => {
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(e); return e.prevented === true && e.returnValue === ''; };
    let p = load(); p.edit('u', 'b'); p.submit('w1');
    p.body.fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('lnk') } });
    eq('fremde Antwort beendet nichts', ask(p), true);
    p = load(); p.edit('hm', 'x'); p.click('lnk'); await p.press('Speichern');
    p.body.fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('lnk') } }); await tick(); await tick();
    eq('fremder Erfolg: wartet weiter', p.loc.href, '');
    p.body.fire('htmx:responseError', { detail: { elt: p.id('lnk') } }); await tick(); await tick();
    eq('fremder Fehler: Nachfrage bleibt', !!p.dialog(), true); eq('kein Abbruch', p.loc.href, '');
    p.id('h1').fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('h1') } }); await tick(); await tick();
    eq('eigene Antwort zählt', p.loc.href, '/tickets');
    p = load(); p.edit('u', 'b'); p.submit('w1'); const w1 = p.id('w1'); w1.detach();
    p.body.fire('htmx:afterRequest', { detail: { successful: true, elt: w1 } });
    eq('nach dem Austausch am Vorfahren: Erfolg', ask(p), false);
  },
  // N5: das abgesendete Formular schaltet den Hinweis nicht ab, solange ein anderes geändert ist
  'zwei geänderte Abschnitte': async () => {
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(e); return e.prevented === true && e.returnValue === ''; };
    let p = load(); p.edit('a', '2'); p.edit('b', 'y'); p.submit('f1'); eq('anderer Abschnitt geändert', ask(p), true);
    p = load(); p.edit('a', '2'); p.submit('f1'); eq('nur das abgesendete', ask(p), false);
    p = load(); p.edit('a', '2'); p.edit('u', 'b'); p.submit('f1'); eq('überwachtes Formular daneben', ask(p), true);
    p = load(); p.edit('a', '2'); p.submit('f1'); p.id('f1').fire('htmx:afterRequest', { detail: { successful: false, elt: p.id('f1') } });
    p.edit('a', '3'); eq('Absenden endete ohne Seitenwechsel', ask(p), true);
  },
  // mehrere geänderte Formulare: alle werden gespeichert, das mit dem Fokus (bzw. das zuletzt geänderte) zuletzt
  'Reihenfolge bei zwei Formularen': async () => {
    const first = async (prep) => {
      const p = load(); prep(p);
      p.window.pdhSettings.save();
      const a = p.sent[0]; p.id(a)._pdhVia(true, ''); await tick(); await tick();
      return p.sent.join();
    };
    eq('Fokus', await first(p => { p.edit('a', '2'); p.edit('b', 'y'); }), 'f1,f2');
    eq('Fokus im ersten', await first(p => { p.edit('a', '2'); p.edit('b', 'y'); p.id('a').focus(); }), 'f2,f1');
    eq('zuletzt geändert', await first(p => { p.edit('b', 'y'); p.edit('a', '2'); p.id('lnk').focus(); }), 'f2,f1');
  },
};

// Aufgabe 10: Speichern nur im Menüband
Object.assign(cases, {
  // (i) zwei geänderte Teile: keine Rückfrage, beide werden nacheinander gesendet; eine Ablehnung hält das andere nicht auf und nennt den Grund
  'zwei Teile: beide speichern': async () => {
    const warns = p => p.log.filter(x => x.startsWith('warn: '));
    let p = load();
    p.edit('a', '2'); p.edit('b', 'y');
    const r = p.window.pdhSettings.save();
    eq('erst das eine', p.sent.join(), 'f1'); eq('zweiter Klick wartet', p.window.pdhSettings.save() === r, true);
    p.id('f1')._pdhVia(true, ''); await tick(); await tick();
    eq('dann das andere', p.sent.join(), 'f1,f2'); eq('keine Rückfrage', p.asked.length, 0); eq('kein Hinweis', warns(p).length, 0);
    p = load(); p.edit('a', '2'); p.edit('b', 'y');
    const r2 = p.window.pdhSettings.save();
    p.id('f1')._pdhVia(false, 'Server sagt nein'); await tick(); await tick();
    eq('zweites trotzdem, ohne Seitenwechsel', typeof p.id('f2')._pdhVia, 'function');
    p.id('f2')._pdhVia(true, '');
    eq('Ergebnis', await r2, false); eq('beide gesendet', p.sent.join(), 'f1,f2');
    eq('Grund', p.log.filter(x => x.startsWith('error: ')).pop(), 'error: ‚Standard-Fälligkeiten‘ wurde nicht gespeichert: Server sagt nein');
    p.window.pdhSettings.save(); eq('danach wieder frei', p.sent.join(), 'f1,f2,f1');
    // ungültiges Pflichtfeld in einem der beiden: nichts geht ab
    p = load(); p.valid = false; p.edit('a', '2'); p.edit('b', '');
    eq('ungültig', p.window.pdhSettings.save(), false); eq('nichts gesendet', p.sent.length, 0);
  },
  // Karten mit eigenem Knopf: htmx zuerst, dann die übrigen; die Antwort entscheidet
  'Karte und Einstellformular': async () => {
    const p = load(); p.edit('a', '2'); p.edit('u', 'b');
    const r = p.window.pdhSettings.save();
    eq('erst htmx', p.sent.join(), 'w1');
    p.id('w1').fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('w1') } });
    p.body.fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('w1') } }); await tick(); await tick(); await tick();
    eq('dann das Einstellformular', p.sent.join(), 'w1,f1'); eq('Versprechen', typeof r.then, 'function');
  },
  // ein vom Browser ausgefülltes Kennwort des eigenen Kontos allein ist keine Änderung zum Speichern
  'ausgefülltes Kennwort': async () => {
    const p = load({}, s => s.replace('<input id="u" ', '<input id="pw" name="password" type="password" autocomplete="current-password" value=""><input id="u" '));
    p.window.pdhSettings.save(); p.edit('pw', 'geheim');
    p.window.pdhSettings.save(); eq('nichts gesendet', p.sent.length, 0);
  },
  // (j) Enter in einem Textfeld eines Einstellformulars = Speichern im Band; nicht in Knöpfen, Haken und überwachten Formularen
  'Enter im Textfeld': async () => {
    let p = load();
    p.edit('a', '2');
    let e = p.id('a').fire('keydown', { key: 'Enter' });
    eq('abgefangen', e.prevented, true); eq('gesendet wie Speichern', p.sent.join(), 'f1'); eq('commit', p.commits, 1);
    p = load(); p.edit('a', '2');
    e = p.id('c').fire('keydown', { key: 'Enter' }); eq('Haken: nicht abgefangen', e.prevented, undefined);
    e = p.id('a').fire('keydown', { key: 'Enter', shiftKey: true }); eq('mit Umschalttaste nicht', e.prevented, undefined);
    e = p.id('a').fire('keydown', { key: 'Tab' }); eq('andere Taste nicht', e.prevented, undefined);
    e = p.id('probe').fire('keydown', { key: 'Enter' }); eq('Aktionsformular: nicht abgefangen', e.prevented, undefined);
    e = p.id('u').fire('keydown', { key: 'Enter' }); eq('überwachtes Formular: nicht abgefangen', e.prevented, undefined); eq('nichts gesendet', p.sent.length, 0);
    // mit zwei geänderten Teilen läuft derselbe Weg: beide, das mit dem Fokus zuletzt
    p = load(); p.edit('a', '2'); p.edit('b', 'y'); p.id('b').fire('keydown', { key: 'Enter' });
    p.id('f1')._pdhVia(true, ''); await tick(); await tick();
    eq('Enter speichert beide', p.sent.join(), 'f1,f2');
  },
  // Q3: ein Abruf, der ein Formular mit ungespeicherten Eingaben ersetzen würde, wird nicht ausgeführt
  'Abruf ersetzt geänderte Eingaben': async () => {
    const before = (p, elt, target) => p.body.fire('htmx:beforeRequest', { detail: { elt, target } });
    let p = load();
    const wrap = p.body.querySelector('[data-settings-watch]');
    let e = before(p, p.id('lnk'), wrap); eq('ohne Änderung: läuft', e.prevented, undefined);
    p.edit('u', 'b');
    e = before(p, p.id('lnk'), wrap); eq('mit Änderung: gestoppt', e.prevented, true);
    eq('Hinweis', p.log.filter(x => x.startsWith('warn: ')).pop(), 'warn: ‚UniFi‘ hat ungespeicherte Änderungen – bitte erst speichern oder verwerfen.');
    const n = p.log.length;
    p.id('lnk').setAttribute('hx-trigger', 'every 5s');
    e = before(p, p.id('lnk'), wrap); eq('Abruf im Takt: gestoppt', e.prevented, true); eq('Abruf im Takt: nur ein Hinweis, einmal', p.log.length, n + 1);
    before(p, p.id('lnk'), wrap); eq('Abruf im Takt: danach still', p.log.length, n + 1);
    e = before(p, p.id('w1'), wrap); eq('eigenes Absenden: läuft', e.prevented, undefined);
    e = before(p, p.id('lnk'), p.id('f1')); eq('anderes Ziel: läuft', e.prevented, undefined);
  },
  // gesperrtes Speichern (Einstellungsdatei nicht beschreibbar): Taste im Band grau mit Grund, Speichern sendet nichts
  'gesperrtes Speichern': async () => {
    const why = 'Die Einstellungsdatei ist nicht beschreibbar.';
    const lock = s => ['f1', 'f2', 'h1'].reduce((t, i) => t.replace('id="' + i + '"', 'id="' + i + '" data-settings-why="' + why + '"'), s);
    let p = load({}, lock);
    const band = p.id('band');
    eq('Band grau', band.getAttribute('aria-disabled'), 'true'); eq('Grund im Titel', band.title, why); eq('Klasse', band.classList.contains('off'), true);
    p.edit('a', '2');
    eq('Speichern abgelehnt', p.window.pdhSettings.save(), false); eq('nichts gesendet', p.sent.length, 0);
    eq('Grund gemeldet', p.log.filter(x => x.startsWith('warn: ')).pop(), 'warn: ' + why);
    p = load();
    eq('ohne Sperre: Band frei', p.id('band').getAttribute('aria-disabled'), null); eq('Titel unverändert', p.id('band').title, 'Änderungen speichern');
    // nur ein Formular gesperrt: das Band bleibt frei
    p = load({}, s => s.replace('id="f1"', 'id="f1" data-settings-why="x"'));
    eq('nicht alle gesperrt: Band frei', p.id('band').getAttribute('aria-disabled'), null);
    // die Taste meldet den Grund auch für Hilfstechnik
    p = load({}, lock);
    eq('aria-label mit Grund', p.id('band').getAttribute('aria-label'), 'Speichern – ' + why);
  },
});

// Korrekturrunde 1: htmx-Einstellformular im Band, Abruf-Sperre ohne Sackgasse, Enter, Hinweis beim Takt
Object.assign(cases, {
  // W1: ein markiertes Formular mit hx-post speichert per htmx; die Seite bleibt, die Antwort entscheidet
  'htmx-Einstellformular im Band': async () => {
    const done = (p, ok) => p.id('h1').fire('htmx:afterRequest', { detail: { successful: ok, elt: p.id('h1') } });
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(e); return e.prevented === true && e.returnValue === ''; };
    let p = load();
    p.edit('hm', 'x');
    const r = p.window.pdhSettings.save();
    eq('sendet das Formular', p.sent.join(), 'h1'); eq('Versprechen', typeof r.then, 'function'); eq('commit', p.commits, 1);
    eq('noch ungespeichert bis zur Antwort', ask(p), true);
    done(p, true); eq('Antwort ok: Ergebnis', await r, true); eq('danach sauber', ask(p), false);
    p = load(); p.edit('hm', 'x'); const r2 = p.window.pdhSettings.save(); done(p, false);
    eq('Fehler: Ergebnis', await r2, false); eq('Fehler: bleibt ungespeichert', ask(p), true);
    // Enter im Feld: dasselbe wie Speichern im Band
    p = load(); p.edit('hm', 'x'); const e = p.id('hm').fire('keydown', { key: 'Enter' });
    eq('Enter abgefangen', e.prevented, true); eq('Enter sendet', p.sent.join(), 'h1');
  },
  // W2: das bestätigte oder eigene Senden bricht die Abruf-Sperre nie ab, auch wenn im selben Ziel ein zweites Formular geändert ist
  'Sperre bricht das eigene Senden nicht ab': async () => {
    const before = (p, elt) => p.body.fire('htmx:beforeRequest', { detail: { elt, target: p.id('uni') } });
    // über das Band: keine Rückfrage, das eigene Senden bleibt von der Sperre ausgenommen
    let p = load(); p.edit('hm', 'x'); p.edit('v', '2'); p.id('hm').focus();
    p.window.pdhSettings.save();
    eq('keine Rückfrage', p.asked.length, 0); eq('zuerst das andere', p.sent.join(), 'w2');
    let e = before(p, p.id('w2')); eq('Band: Anfrage läuft', e.prevented, undefined);
    // über den eigenen Knopf (Enter im Textfeld eines Aktionsformulars)
    p = load(); p.edit('u', 'b'); p.edit('v', '2');
    e = p.submit('w1'); eq('eigener Knopf: Absenden nicht gestoppt', e.prevented, undefined);
    eq('eigener Knopf: gefragt, weil die Antwort das andere ersetzt', p.asked.length, 1);
    e = before(p, p.id('w1')); eq('eigener Knopf: Anfrage läuft', e.prevented, undefined);
    p.id('w1').fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('w1') } });
    const stay = { preventDefault() { this.prevented = true; } }; p.on.beforeunload(stay);
    eq('das andere Formular bleibt als ungespeichert gemerkt', stay.prevented === true && stay.returnValue === '', true);
    // abgelehnt: nichts geht ab
    p = load(); p.answer = false; p.edit('u', 'b'); p.edit('v', '2');
    e = p.submit('w1'); eq('abgelehnt: Absenden gestoppt', e.prevented, true);
    // eine fremde Anfrage (Neu laden) wird weiter gestoppt
    p = load(); p.edit('v', '2');
    e = before(p, p.id('lnk')); eq('fremder Abruf: gestoppt', e.prevented, true);
    // ein Formular, dessen Antwort kein anderes ersetzt: keine Rückfrage
    p = load(); p.edit('u', 'b'); p.submit('w1'); eq('nichts anderes geändert: keine Frage', p.asked.length, 0);
  },
  // Q2 und K3: Enter in einem unveränderten Einstellformular sichert kein anderes still mit
  'Enter im unveränderten Formular': async () => {
    const p = load();
    p.edit('b', 'y');
    p.id('a').focus();
    const e = p.id('a').fire('keydown', { key: 'Enter' });
    eq('abgefangen', e.prevented, true); eq('nichts gesendet', p.sent.length, 0); eq('keine Rückfrage', p.asked.length, 0);
    const q = load(); q.id('a').focus(); q.id('a').fire('keydown', { key: 'Enter' });
    eq('nichts geändert: Hinweis', q.log.pop(), 'ok: Keine Änderungen zu speichern.'); eq('nichts gesendet', q.sent.length, 0);
  },
  // K2: ein Abruf im Takt, der wegen ungespeicherter Eingaben ausfällt, sagt es einmal
  'Abruf im Takt: einmal ein Hinweis': async () => {
    const before = p => { const t = p.body.querySelector('#uni'); p.id('lnk').setAttribute('hx-trigger', 'every 5s'); return p.body.fire('htmx:beforeRequest', { detail: { elt: p.id('lnk'), target: t } }); };
    const warns = p => p.log.filter(x => x.startsWith('warn: ')).filter(x => x.indexOf('aktualisiert') >= 0);
    const p = load(); p.edit('u', 'b');
    const w0 = p.log.filter(x => x.startsWith('warn: ')).length;
    before(p); before(p); before(p);
    eq('einmal', warns(p).join('|'), 'warn: Die Anzeige wird erst aktualisiert, wenn ‚UniFi‘ gespeichert oder verworfen ist.');
    eq('sonst nichts', p.log.filter(x => x.startsWith('warn: ')).length - w0, 1);
    p.window.pdhSettings.reset(); p.edit('u', 'c'); before(p);
    eq('nach Verwerfen wieder', warns(p).length, 2);
  },
});

// Aufgabe 12 (A12): Cockpit der Core-Einstellungen – Widget-Raster ohne Einstellformular. pdh-settings.js
// darf die Bearbeitung des Rasters (pdhEdit.begin in dwEdit) nicht belegen, die Abrufe der Widgets nicht
// stoppen und beim Verlassen nicht fragen.
const COCKPIT = '<div class="wt-main"><div id="dw-root" data-dw-base="/core/settings/cockpit"><div class="dw-grid" id="dw-grid">' +
  '<div class="dw" id="k1"><div class="dw-cfg"><input id="kt" name="title" value="Letzte Sicherung" type="text"></div>' +
  '<div class="dw-body" id="kb" hx-get="/core/settings/cockpit/w/k1" hx-trigger="load, every 60s"></div></div>' +
  '</div></div><a id="lnk" href="/tickets">Weg</a></div>' +
  '<button id="band" type="button" data-ribbon-action="settings-save" title="Änderungen speichern"><span>Speichern</span></button>';
Object.assign(cases, {
  'Cockpit ohne Einstellformular': async () => {
    const ask = p => { const e = { preventDefault() { this.prevented = true; } }; if (p.on.beforeunload) p.on.beforeunload(e); return e.prevented === true; };
    const before = p => p.body.fire('htmx:beforeRequest', { detail: { elt: p.id('kb'), target: p.id('kb') } });
    const p = load({}, () => COCKPIT);
    eq('keine Bearbeitung nach dem Laden', p.window.pdhEdit.active(), false);
    eq('Abruf eines Widgets läuft', before(p).prevented, undefined);
    // Eingabe im Raster (Einstellungen eines Widgets) belegt nichts
    p.edit('kt', 'Sicherung'); eq('Eingabe im Raster: keine Bearbeitung', p.window.pdhEdit.active(), false);
    // Bearbeiten im Menüband: das Raster beginnt wie in dwEdit
    let saved = 0;
    if (!p.window.pdhEdit.active()) p.window.pdhEdit.begin({ name: 'Dashboard', save: () => { saved++; return true; }, discard: () => {} });
    eq('Raster bearbeitet', p.window.pdhEdit.active(), true);
    p.edit('kt', 'Sicherung 2');
    eq('Abruf während der Bearbeitung läuft', before(p).prevented, undefined);
    eq('Verlassen: pdh-settings fragt nicht', p.log.filter(x => x.startsWith('warn: ')).length, 0);
    await p.window.pdhEdit.save();
    eq('Speichern ruft das Raster', saved, 1); eq('nichts aus Einstellformularen gesendet', p.sent.length, 0);
    eq('danach keine Rückfrage beim Verlassen', ask(p), false);
  },
});

// Korrekturrunde der Schlussprüfung (final-fixes.md)
Object.assign(cases, {
  // F1: „Speichern“ im Band sendet nie ein Aktionsformular; es nennt dessen eigenen Knopf
  'F1 Band sendet nie ein Befehlsformular': async () => {
    const warns = p => p.log.filter(x => x.startsWith('warn: '));
    let p = load();
    p.edit('kk', 'b');
    eq('nur Befehlsformular: Ergebnis', p.window.pdhSettings.save(), false);
    eq('nichts gesendet', p.sent.length, 0); eq('kein commit', p.commits, 0);
    eq('Hinweis', warns(p).pop(), 'warn: ‚UniFi‘ hat einen eigenen Knopf.');
    eq('Schritt bleibt', p.window.pdhEdit.dirty(), true);
    p = load(); p.edit('a', '2'); p.edit('kk', 'b'); p.window.pdhSettings.save(); eq('nur das Einstellformular', p.sent.join(), 'f1');
  },
  // F5: zwei Formulare geändert, eines gespeichert – das andere bleibt „geändert“ für die PDH-Nachfrage
  'F5 zweites Formular bleibt geändert': async () => {
    const ok = (p, id) => p.id(id).fire('htmx:afterRequest', { detail: { successful: true, elt: p.id(id) } });
    // über das Band: erst h1 (htmx), dann f1
    let p = load(); p.edit('a', '2'); p.edit('hm', 'x'); p.id('a').focus();
    p.window.pdhSettings.save(); eq('Band: gesendet', p.sent.join(), 'h1');
    ok(p, 'h1'); p.body.fire('htmx:afterRequest', { detail: { successful: true, elt: p.id('h1') } }); await tick(); await tick(); await tick();
    eq('Band: dann f1', p.sent.join(), 'h1,f1');
    // über den eigenen Knopf eines überwachten Formulars (w1): f1 bleibt geändert
    p = load(); p.edit('a', '2'); p.edit('u', 'b');
    p.submit('w1'); ok(p, 'w1'); await tick();
    eq('eigener Knopf: noch ungespeichert', p.window.pdhEdit.dirty(), true);
    p.click('lnk'); eq('eigener Knopf: Wechsel fragt mit dem PDH-Dialog', !!p.dialog(), true);
    // nichts anderes geändert: danach sauber, keine Nachfrage
    p = load(); p.edit('hm', 'x'); const r2 = p.window.pdhSettings.save(); ok(p, 'h1'); await r2; await tick(); await tick();
    eq('allein: sauber', p.window.pdhEdit.dirty(), false); p.click('lnk'); eq('allein: keine Nachfrage', !!p.dialog(), false);
  },
  // F6: Solange eine Speicher-Anfrage läuft, sendet kein zweites überwachtes Formular; jede Antwort gehört
  // genau ihrer Anfrage; jeder Ausgang gibt das Speichern wieder frei
  'F6 kein zweites Senden während einer Anfrage': async () => {
    const warns = p => p.log.filter(x => x.startsWith('warn: '));
    const fire = (p, id, t, detail) => p.id(id).fire(t, { detail: Object.assign({ elt: p.id(id) }, detail || {}) });
    // Band sendet h1; der eigene Knopf von w1 wird abgewiesen
    let p = load(); p.edit('hm', 'x');
    const r = p.window.pdhSettings.save(); eq('Band: gesendet', p.sent.join(), 'h1');
    p.edit('u', 'b');
    let e = p.submit('w1'); eq('eigener Knopf während des Speicherns: gestoppt', e.prevented, true);
    eq('Hinweis', warns(p).pop(), 'warn: Speichern läuft …');
    // die Antwort von h1 gehört h1 (ein Fehler bleibt ein Fehler von h1)
    fire(p, 'h1', 'htmx:afterRequest', { successful: false });
    eq('Antwort gehört h1', await r, false);
    e = p.submit('w1'); eq('danach wieder frei', e.prevented, undefined);
    // eigener Knopf läuft: Band und ein zweiter eigener Knopf warten
    p = load(); p.edit('u', 'b'); p.submit('w1');
    p.edit('hm', 'x');
    eq('Band während eigenem Knopf: abgelehnt', p.window.pdhSettings.save(), false); eq('Band: nichts gesendet', p.sent.length, 0);
    eq('Band: Hinweis', warns(p).pop(), 'warn: Speichern läuft …');
    e = p.submit('h1'); eq('zweiter eigener Knopf: gestoppt', e.prevented, true);
    fire(p, 'w1', 'htmx:afterRequest', { successful: true });
    const r2 = p.window.pdhSettings.save(); eq('nach der Antwort: Band sendet', p.sent.join(), 'h1');
    // jeder Ausgang gibt frei: Zeitlimit von htmx, Abbruch, Sendefehler
    for (const t of ['htmx:timeout', 'htmx:sendAbort', 'htmx:sendError', 'htmx:responseError']) {
      const q = load(); q.edit('hm', 'x');
      const rq = q.window.pdhSettings.save(); fire(q, 'h1', t);
      eq(t + ': Ergebnis', await rq, false);
      q.window.pdhSettings.save(); eq(t + ': wieder frei', q.sent.join(), 'h1,h1');
    }
    fire(p, 'h1', 'htmx:afterRequest', { successful: true }); eq('h1 ok', await r2, true);
    // Einstellformular ohne htmx: endet das Absenden ohne Seitenwechsel, ist Speichern wieder frei
    p = load(); p.edit('a', '2'); p.window.pdhSettings.save(); eq('f1 gesendet', p.sent.join(), 'f1');
    fire(p, 'f1', 'htmx:afterRequest', { successful: false });
    p.edit('a', '3'); p.window.pdhSettings.save(); eq('f1 wieder frei', p.sent.join(), 'f1,f1');
  },
  // Druckvorschau (data-edit-free): Die Wahl des Formats ist keine Änderung der Seite
  'Format der Druckvorschau zählt nicht': async () => {
    const steps = (free) => {
      const p = load({}, (s) => s + '<div id="pp"' + (free ? ' data-edit-free=""' : '') + '><select id="ppf"><option value="hoch">h</option></select></div>');
      p.window.pdhEdit.begin({});
      const el = p.id('ppf');
      el.fire('focusin', {}); el.value = 'quer'; el.fire('change', {});
      return p.window.pdhEdit.dirty();
    };
    eq('Feld der Seite', !!steps(false), true);
    eq('Feld der Vorschau', !!steps(true), false);
  },
  // Reiter ohne Einstellformular (z. B. nur Aktionen): Speichern und Verwerfen sind grau; sonst nicht
  'nichts zu speichern: Band grau': async () => {
    const band = (tweak) => { const p = load({}, (s) => (tweak ? tweak(s) : s) + '<button id="weg" type="button" data-ribbon-action="settings-reset" title="Verwerfen"></button>'); return ['band', 'weg'].map((i) => p.id(i).getAttribute('aria-disabled') === 'true' ? 'grau' : 'an').join(); };
    eq('mit Formularen', band(), 'an,an');
    eq('nur Aktionen', band((s) => s.replace(/<form id="(f1|f2|act|w1|w2|h1)"[\s\S]*?<\/form>/g, '')), 'grau,grau');
  },
  // F7: Ein Abruf im Takt, der schon unterwegs war, als getippt wurde, ersetzt die Eingaben nicht;
  // er tauscht wieder, sobald nichts mehr geändert ist
  'F7 Abruf ersetzt keine getippten Eingaben': async () => {
    const swap = (p, elt, target) => { const d = { elt, target, shouldSwap: true }; p.body.fire('htmx:beforeSwap', { detail: d }); return d.shouldSwap; };
    let p = load();
    const uni = p.id('uni');
    p.id('lnk').setAttribute('hx-trigger', 'every 5s');
    eq('nichts geändert: tauscht', swap(p, p.id('lnk'), uni), true);
    p.edit('u', 'b'); // während der Anfrage getippt
    eq('geändert: tauscht nicht', swap(p, p.id('lnk'), uni), false);
    eq('anderes Ziel: tauscht', swap(p, p.id('lnk'), p.id('f1')), true);
    p.id('lnk').setAttribute('hx-trigger', 'click');
    eq('kein Abruf im Takt: unberührt', swap(p, p.id('lnk'), uni), true);
    p.id('lnk').setAttribute('hx-trigger', 'every 5s');
    p.window.pdhSettings.reset();
    eq('nach Verwerfen: tauscht wieder', swap(p, p.id('lnk'), uni), true);
    // die Antwort auf das eigene Speichern tauscht immer
    p = load(); p.edit('hm', 'x'); p.id('h1').setAttribute('hx-trigger', 'every 5s'); p.window.pdhSettings.save();
    eq('eigenes Speichern: tauscht', swap(p, p.id('h1'), p.id('uni')), true);
  },
});

(async () => {
  for (const k of Object.keys(cases)) {
    name = k;
    // ein nie erfülltes Versprechen darf den Lauf nicht stumm beenden (Node endet sonst mit 0 und ohne Ausgabe)
    let timer;
    try {
      await Promise.race([cases[k](), new Promise((_, rej) => { timer = setTimeout(() => rej(new Error('Zeitüberschreitung: ein Versprechen wurde nie erfüllt')), 3000); })]);
    } catch (e) { fails.push(k + ': ' + (e && e.stack || e)); }
    clearTimeout(timer);
  }
  if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
  console.log('ok ' + Object.keys(cases).length);
  process.exit(0);
})();

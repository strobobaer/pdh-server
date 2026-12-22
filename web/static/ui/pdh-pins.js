// Reiter wie in einem Browser mit Haken „Dauerhaft anzeigen“ (Kombinationsansicht) – für alle Detailansichten.
// Jeder Reiter außer Übersicht, Bearbeiten, Stammdaten und Meldungen hat links ein Kästchen. Angehakte Reiter stehen
// in der linken Spalte neben dem gewählten Reiter, in der Übersicht als eigene Karten unter Beschreibung und
// Meldungen (Andockfläche [data-pin-dock]). Meldungen sind in der Übersicht immer da und haben keinen Haken.
// Die Haken merkt der Browser je Datenart (localStorage „pdh.pins.<art>“); ohne eigene Wahl gilt der persönliche
// Standard (Menüband Ansicht, serverseitig je Benutzer, pdh-boot „pinDefault“). „Kombinationsansicht
// beenden“ (Knopf am Ende der Leiste und im Menüband) nimmt alle Haken zurück.
//
// Zwei Bauarten der Seiten, dieselbe Leiste:
//   * Flächen in der Seite: .rec-tabs mit .rec-tab[data-tab] und .rec-panes mit .rec-pane[data-pane]
//     (Umschalten macht recTab() in pdh-viewer.js; Ereignis pdh:rectab).
//   * Reiter laden die Seite neu (Messmittel, Prüfauftrag): .rec-tab[data-pin-tab] mit href, der Inhalt des Reiters
//     steht in [data-pins-body] innerhalb von .rec-panes[data-pins-fetch]. Angehakte Reiter werden als
//     schreibgeschützte Kopie nachgeladen.
// Art und Texte stehen im Platzhalter [data-pins] (Vorlage widgets/rec_pins.gohtml), keine Vorlagen-Syntax hier.
(function () {
  'use strict';
  if (window.pdhPins) { window.pdhPins.init(); return; }
  // (zweiter Aufruf nach einem Seitenwechsel per htmx: Skript läuft erneut, die Teile unten gibt es schon)

  var NOPIN = ['overview', 'edit', 'master', 'msgs'];

  function one(sel, root) { return (root || document).querySelector(sel); }
  function all(sel, root) { return Array.prototype.slice.call((root || document).querySelectorAll(sel)); }
  function keyOf(t) { return (t.dataset && (t.dataset.tab || t.dataset.pinTab)) || ''; }
  function tabsOf(bar) { return all('.rec-tab', bar).filter(function (t) { return t.parentNode === bar && keyOf(t); }); }
  function store(bar) { return 'pdh.pins.' + (bar.dataset.pinKind || ''); }
  function conf() { return one('[data-pins]'); }
  function say(key, fallback) { var c = conf(); return (c && c.dataset[key]) || fallback; }
  function pinnable(k) { return !!k && NOPIN.indexOf(k) < 0; }
  function clean(v) { return Array.isArray(v) ? v.filter(function (x) { return typeof x === 'string' && pinnable(x); }) : []; }
  // persönlicher Standard (Reiternamen), vom Server im Datenblock pdh-boot („pinDefault“)
  function defaults() {
    var d = window.PDH_BOOT && window.PDH_BOOT.pinDefault;
    return clean(d);
  }
  // eigene Wahl an dieser Seite geht vor dem Standard; ohne eigene Wahl gilt der Standard
  function read(bar) {
    var raw = null;
    try { raw = window.localStorage.getItem(store(bar)); } catch (e) { /* kein Speicher */ }
    if (raw === null) return defaults();
    try { return clean(JSON.parse(raw)); } catch (e) { return defaults(); }
  }
  function write(bar, list) {
    try { window.localStorage.setItem(store(bar), JSON.stringify(list)); } catch (e) { /* kein Speicher: egal */ }
  }
  function activeKey(bar) {
    var a = one('.rec-tab.active', bar);
    return a ? keyOf(a) : '';
  }
  function nameOf(t) { return (t.textContent || '').replace(/\s+/g, ' ').trim(); }

  // Schreibgeschützte Kopie eines Reiters (nur Seiten, die beim Reiterwechsel neu laden)
  function copyOf(panes, t) {
    var key = keyOf(t);
    var ex = one('[data-pin-copy="' + key + '"]', panes);
    if (ex) return ex;
    var sec = document.createElement('section');
    sec.className = 'rec-pane pin-left';
    sec.dataset.pinCopy = key;
    var name = nameOf(t);
    sec.setAttribute('aria-label', name);
    var note = document.createElement('p');
    note.className = 'rec-sub';
    note.textContent = say('loading', '…');
    sec.appendChild(note);
    panes.insertBefore(sec, panes.firstChild);
    window.fetch(t.getAttribute('href'), { credentials: 'same-origin' }).then(function (r) {
      if (!r.ok) throw new Error('http ' + r.status);
      return r.text();
    }).then(function (txt) {
      var doc = new DOMParser().parseFromString(txt, 'text/html');
      var body = one('[data-pins-body]', doc);
      if (!body) throw new Error('kein Inhalt');
      var h = document.createElement('div');
      h.className = 'rec-pin-title';
      h.textContent = name;
      var fs = document.createElement('fieldset');
      fs.className = 'rec-pin-ro';
      fs.disabled = true; // nur lesen: zum Bearbeiten den Reiter selbst öffnen
      all('script', body).forEach(function (s) { s.parentNode.removeChild(s); });
      Array.prototype.forEach.call(body.childNodes, function (n) { fs.appendChild(document.importNode(n, true)); });
      sec.textContent = '';
      sec.appendChild(h);
      sec.appendChild(fs);
      if (window.htmx && window.htmx.process) window.htmx.process(sec);
    }).catch(function () { note.textContent = say('failed', '!'); });
    return sec;
  }

  // Fläche in die Andockfläche der Übersicht stellen (mit Titel) oder zurück in den Behälter
  function titleOf(bar, key) {
    var t = tabsOf(bar).filter(function (x) { return keyOf(x) === key; })[0];
    return t ? nameOf(t) : '';
  }
  function toDock(bar, dock, p, pos) {
    if (dock.children[pos] !== p) dock.insertBefore(p, dock.children[pos] || null);
    p.classList.add('pin-docked');
    p.classList.remove('pin-left');
    if (!one(':scope > .rec-pin-title', p)) {
      var h = document.createElement('div');
      h.className = 'rec-pin-title';
      h.textContent = titleOf(bar, p.dataset.pane);
      p.insertBefore(h, p.firstChild);
    }
  }
  function toPanes(panes, p, left) {
    if (p.parentNode !== panes) panes.appendChild(p);
    p.classList.remove('pin-docked');
    var h = one(':scope > .rec-pin-title', p);
    if (h && !p.dataset.pinCopy) p.removeChild(h);
    p.classList.toggle('pin-left', left);
  }

  function layout(bar) {
    var panes = one('.rec-panes');
    if (!panes) return;
    var fetchMode = panes.hasAttribute('data-pins-fetch');
    var active = activeKey(bar);
    var pins = read(bar), left = 0;
    var tabs = tabsOf(bar);
    var dock = !fetchMode && active === 'overview' ? one('[data-pin-dock]') : null;
    if (fetchMode) {
      all('[data-pin-copy]', panes).forEach(function (c) {
        if (pins.indexOf(c.dataset.pinCopy) < 0 || c.dataset.pinCopy === active) c.parentNode.removeChild(c);
      });
      tabs.forEach(function (t) {
        var k = keyOf(t);
        if (!pinnable(k) || k === active || pins.indexOf(k) < 0) return;
        copyOf(panes, t);
        left++;
      });
    } else {
      var byKey = {};
      all('.rec-pane[data-pane]').forEach(function (p) { byKey[p.dataset.pane] = p; });
      var order = [];
      if (dock && byKey.msgs) order.push('msgs'); // Meldungen: in der Übersicht immer da, ohne Haken
      tabs.forEach(function (t) {
        var k = keyOf(t);
        if (pinnable(k) && k !== active && pins.indexOf(k) >= 0 && byKey[k]) order.push(k);
      });
      Object.keys(byKey).forEach(function (k) {
        if (order.indexOf(k) >= 0) return;
        toPanes(panes, byKey[k], false);
      });
      order.forEach(function (k, i) {
        if (dock) { toDock(bar, dock, byKey[k], i); return; }
        toPanes(panes, byKey[k], true);
        left++;
      });
    }
    panes.classList.toggle('has-pins', left > 0);
    var any = 0;
    tabs.forEach(function (t) {
      var on = pins.indexOf(keyOf(t)) >= 0 && pinnable(keyOf(t));
      if (on) any++;
      t.classList.toggle('pinned', on);
      var cb = one('.rec-pin', t);
      if (cb) cb.checked = on;
    });
    var clr = one('.rec-pin-clear', bar);
    if (clr) clr.hidden = any === 0;
  }

  function theBar() { var b = one('.rec-tabs'); return b && b.dataset.pinReady ? b : null; }
  // Namen der Reiter, die an dieser Seite angehakt sind (für „als Standard“ im Menüband)
  function current() {
    var b = theBar();
    return b ? tabsOf(b).map(keyOf).filter(function (k) { return pinnable(k) && read(b).indexOf(k) >= 0; }) : [];
  }
  function clear() {
    var b = theBar();
    if (!b) return;
    write(b, []);
    layout(b);
  }

  function init() {
    var c = conf();
    var bar = c && one('.rec-tabs');
    if (!bar || bar.dataset.pinReady || !one('.rec-panes')) return;
    bar.dataset.pinReady = '1';
    bar.classList.add('rec-tabs-pin'); // Browser-Reiter; in der Baumansicht bleibt die Leiste statt der Auswahlliste
    bar.dataset.pinKind = c.dataset.kind || '';
    var label = say('label', 'Dauerhaft anzeigen');
    var tip = say('tip', label);
    tabsOf(bar).forEach(function (t) {
      var key = keyOf(t);
      if (!pinnable(key)) return;
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.className = 'rec-pin';
      cb.title = tip;
      cb.setAttribute('aria-label', label + ': ' + nameOf(t) + '. ' + tip);
      cb.addEventListener('click', function (e) {
        e.stopPropagation(); // der Haken wechselt nicht den Reiter
        var list = read(bar).filter(function (x) { return x !== key; });
        if (cb.checked) list.push(key);
        write(bar, list);
        layout(bar);
      });
      t.insertBefore(cb, t.firstChild);
    });
    var clr = document.createElement('button');
    clr.type = 'button';
    clr.className = 'rec-pin-clear btn btn-small';
    clr.hidden = true;
    clr.textContent = say('clear', 'Kombinationsansicht beenden');
    clr.addEventListener('click', clear);
    bar.appendChild(clr);
    document.addEventListener('pdh:rectab', function () { layout(bar); });
    layout(bar);
  }

  window.pdhPins = { init: init, current: current, clear: clear, defaults: defaults };
  // die Reiterflächen stehen erst nach diesem Skript im Quelltext: nach dem Parsen starten
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();

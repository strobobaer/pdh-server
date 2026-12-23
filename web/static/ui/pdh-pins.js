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
    var col = leftBox(panes);
    col.insertBefore(sec, col.firstChild);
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
  // Behälter der angehakten Reiter in .rec-panes: ohne Raster unsichtbar (display:contents), im Rastermodus
  // der Baustein „Info“ (pdh.css, worktree.css, pdh-stamm.js)
  function leftBox(panes) {
    var b = one(':scope > .rec-pin-col', panes);
    if (b) return b;
    b = document.createElement('div');
    b.className = 'rec-pin-col';
    b.setAttribute('data-block', 'info');
    panes.insertBefore(b, panes.firstChild);
    return b;
  }
  function toPanes(panes, p, left) {
    var host = left ? leftBox(panes) : panes;
    if (p.parentNode !== host) host.appendChild(p);
    p.classList.remove('pin-docked');
    var h = one(':scope > .rec-pin-title', p);
    if (h && !p.dataset.pinCopy) p.removeChild(h);
    p.classList.toggle('pin-left', left);
  }

  // ── Trenner zwischen angehakten Reitern und offenem Reiter (verschiebbar, Breite wird gemerkt) ──
  var WKEY = 'pdh.pinw', WMIN = 220;
  function savedW() {
    try { var v = parseInt(localStorage.getItem(WKEY), 10); return v > 0 ? v : 0; } catch (e) { return 0; }
  }
  function saveW(w) {
    try { if (w) localStorage.setItem(WKEY, String(w)); else localStorage.removeItem(WKEY); } catch (e) { /* Speicher gesperrt: Breite gilt nur für diese Seite */ }
  }
  function clampW(panes, w) {
    var max = Math.max(WMIN, Math.floor(panes.clientWidth * 0.65));
    return Math.min(Math.max(w, WMIN), max);
  }
  function placeSplit(panes) {
    var s = one(':scope > .rec-pin-split', panes);
    var first = one('.rec-pane.pin-left', panes);
    if (!s || !first) return;
    var gap = parseFloat(getComputedStyle(panes).columnGap) || 0;
    var w = first.offsetWidth;
    s.style.left = (first.offsetLeft - panes.offsetLeft + w + gap / 2) + 'px';
    s.setAttribute('aria-valuenow', String(Math.round(w)));
  }
  function setW(panes, w, keep) {
    if (w) {
      w = clampW(panes, w);
      panes.style.setProperty('--pin-w', w + 'px');
    } else {
      panes.style.removeProperty('--pin-w');
    }
    if (keep) saveW(w || 0);
    placeSplit(panes);
  }
  function ensureSplit(panes) {
    var s = one(':scope > .rec-pin-split', panes);
    if (s) return s;
    s = document.createElement('div');
    s.className = 'rec-pin-split';
    s.setAttribute('role', 'separator');
    s.setAttribute('aria-orientation', 'vertical');
    s.setAttribute('aria-valuemin', String(WMIN));
    s.tabIndex = 0;
    s.title = say('splitTip', 'Ziehen zum Verschieben, Doppelklick setzt die Breite zurück');
    s.setAttribute('aria-label', say('split', 'Breite der angehakten Reiter'));
    s.addEventListener('pointerdown', function (e) {
      if (e.button) return;
      var first = one('.rec-pane.pin-left', panes);
      if (!first) return;
      var x0 = e.clientX, w0 = first.offsetWidth;
      s.setPointerCapture(e.pointerId);
      s.classList.add('drag');
      document.documentElement.classList.add('pin-dragging');
      function mv(ev) { setW(panes, w0 + ev.clientX - x0, false); }
      function up() {
        s.removeEventListener('pointermove', mv);
        s.removeEventListener('pointerup', up);
        s.removeEventListener('pointercancel', up);
        s.classList.remove('drag');
        document.documentElement.classList.remove('pin-dragging');
        var f = one('.rec-pane.pin-left', panes);
        if (f) saveW(Math.round(f.offsetWidth));
      }
      s.addEventListener('pointermove', mv);
      s.addEventListener('pointerup', up);
      s.addEventListener('pointercancel', up);
      e.preventDefault();
    });
    s.addEventListener('dblclick', function () { setW(panes, 0, true); });
    s.addEventListener('keydown', function (e) {
      var first = one('.rec-pane.pin-left', panes);
      if (!first) return;
      var step = e.shiftKey ? 80 : 20, w = first.offsetWidth;
      if (e.key === 'ArrowLeft') w -= step;
      else if (e.key === 'ArrowRight') w += step;
      else if (e.key === 'Home' || e.key === 'Escape') { setW(panes, 0, true); e.preventDefault(); return; }
      else return;
      e.preventDefault();
      setW(panes, w, true);
    });
    panes.appendChild(s);
    return s;
  }
  function syncSplit(panes, has) {
    if (!has) {
      panes.style.removeProperty('--pin-w');
      return;
    }
    ensureSplit(panes);
    var w = savedW();
    if (w) panes.style.setProperty('--pin-w', clampW(panes, w) + 'px');
    else panes.style.removeProperty('--pin-w');
    placeSplit(panes);
  }
  var splitTimer = 0;
  window.addEventListener('resize', function () {
    clearTimeout(splitTimer);
    splitTimer = setTimeout(function () {
      var p = one('.rec-panes.has-pins');
      if (!p) return;
      var w = savedW();
      if (w) p.style.setProperty('--pin-w', clampW(p, w) + 'px');
      placeSplit(p);
    }, 60);
  });

  function layout(bar) {
    var panes = one('.rec-panes');
    if (!panes) return;
    var fetchMode = panes.hasAttribute('data-pins-fetch');
    var active = activeKey(bar);
    var pins = read(bar), left = 0;
    var tabs = tabsOf(bar);
    // im Rastermodus gibt es keine Andockfläche: die angehakten Reiter stehen immer in der Info
    var dock = !fetchMode && active === 'overview' && !one('.wt.wt-raster') ? one('[data-pin-dock]') : null;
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
    syncSplit(panes, left > 0);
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

  function relayout() { var b = theBar(); if (b) layout(b); }
  window.pdhPins = { init: init, current: current, clear: clear, defaults: defaults, relayout: relayout };
  // die Reiterflächen stehen erst nach diesem Skript im Quelltext: nach dem Parsen starten
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();

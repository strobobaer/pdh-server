// Kartenreihe der Übersicht (Störung, Ticket, Aufgabe, Wartungsauftrag): Leiste mit Auswahlknöpfen
// (role=tablist), darunter ein Feld je Knopf. Die Felder Maßnahmen, Meldungen, Kommentare und Ursachen kommen
// mit einem Aufruf (…/feed?view=side, htmx), das Feld „Dokumente“ steht in der Seite. Die Auswahl bleibt je
// Vorgangsart in der Sitzung (sessionStorage). Vorlage: widgets/rec_side_tabs.gohtml, Stil: pdh.css.
(function () {
  'use strict';
  if (window.pdhSide) { window.pdhSide.init(document); window.pdhSide.initPins(); return; }
  // (zweiter Aufruf nach einem Seitenwechsel per htmx: Skript läuft erneut, die Teile unten gibt es schon)

  var ORDER = ['actions', 'chat', 'comments', 'docs', 'cause'];

  function storeKey(root) { return 'pdh.side.' + String(root.dataset.side || '').split(':')[0]; }
  function remembered(root) {
    try { return window.sessionStorage.getItem(storeKey(root)) || ''; } catch (e) { return ''; }
  }
  function remember(root, key) {
    try { window.sessionStorage.setItem(storeKey(root), key); } catch (e) { /* kein Speicher: egal */ }
  }
  function tabs(root) { return Array.prototype.slice.call(root.querySelectorAll('[data-side-tab]')); }
  function hasTab(root, key) { return !!root.querySelector('[data-side-tab="' + key + '"]'); }
  function paneOf(root, key) { return root.querySelector('[data-side-pane="' + key + '"]'); }

  function select(root, key, focus, keep) {
    if (!hasTab(root, key)) key = 'actions';
    tabs(root).forEach(function (t) {
      var on = t.dataset.sideTab === key;
      t.setAttribute('aria-selected', on ? 'true' : 'false');
      t.tabIndex = on ? 0 : -1;
      t.classList.toggle('active', on);
      if (on && focus) t.focus();
    });
    Array.prototype.forEach.call(root.querySelectorAll('[data-side-pane]'), function (p) {
      p.hidden = p.dataset.sidePane !== key;
    });
    var loader = root.querySelector('[data-side-loader]');
    if (loader) loader.hidden = key === 'docs';
    root.dataset.sideOn = key;
    if (!keep) remember(root, key);
  }

  // Zähler an den Knöpfen: Maßnahmen, Meldungen, Kommentare, Ursachen aus dem Aufruf, Dokumente aus der Galerie
  function count(root, key) {
    var data = root.querySelector('.rec-side-data');
    if (key === 'docs') {
      var g = root.querySelector('[data-attach-ref]');
      var cards = g ? g.querySelectorAll('.attachment-card').length : 0;
      if (g && (cards > 0 || g.classList.contains('attachment-gallery'))) return cards;
      return data && data.dataset.sideDocs !== undefined ? parseInt(data.dataset.sideDocs, 10) : -1;
    }
    var p = data && data.querySelector('[data-side-pane="' + key + '"]');
    return p ? parseInt(p.dataset.n, 10) : -1;
  }
  function marks(root) {
    tabs(root).forEach(function (t) {
      var b = t.querySelector('[data-side-n]');
      var n = count(root, t.dataset.sideTab);
      if (!b) return;
      b.textContent = n >= 0 ? String(n) : '';
      b.classList.toggle('zero', n === 0);
    });
  }

  // Die Felder sind da: Zähler setzen, Auswahl wählen (gemerkt, sonst das erste Feld mit Inhalt, sonst Maßnahmen)
  function loaded(root) {
    marks(root);
    var bad = root.querySelector('.rec-side-pane [role="alert"]'); // abgelehnte Eingabe: Feld mit der Meldung zeigen
    if (bad) { select(root, bad.closest('[data-side-pane]').dataset.sidePane, false, true); return; }
    if (root.dataset.sideChosen) { select(root, root.dataset.sideOn || 'actions', false, true); return; }
    root.dataset.sideChosen = '1';
    var key = remembered(root);
    if (!key || !hasTab(root, key)) {
      key = 'actions';
      for (var i = 0; i < ORDER.length; i++) {
        if (hasTab(root, ORDER[i]) && count(root, ORDER[i]) > 0) { key = ORDER[i]; break; }
      }
    }
    select(root, key, false, true);
  }

  function init(scope) {
    Array.prototype.forEach.call((scope || document).querySelectorAll('[data-side]'), function (root) {
      if (root.dataset.sideReady) return;
      root.dataset.sideReady = '1';
      var want = remembered(root);
      select(root, want || 'actions', false, true);
      var bar = root.querySelector('[role="tablist"]');
      bar.addEventListener('click', function (e) {
        var t = e.target.closest('[data-side-tab]');
        if (t) select(root, t.dataset.sideTab, false, false);
      });
      bar.addEventListener('keydown', function (e) {
        var list = tabs(root), i = list.indexOf(document.activeElement), n = -1;
        if (i < 0) return;
        if (e.key === 'ArrowRight') n = (i + 1) % list.length;
        else if (e.key === 'ArrowLeft') n = (i + list.length - 1) % list.length;
        else if (e.key === 'Home') n = 0;
        else if (e.key === 'End') n = list.length - 1;
        if (n < 0) return;
        e.preventDefault();
        select(root, list[n].dataset.sideTab, true, false);
      });
      if (root.querySelector('.rec-side-data')) loaded(root);
    });
  }

  // neue Felder aus dem Aufruf (erstes Laden und nach „Hinzufügen“)
  document.addEventListener('htmx:load', function (e) {
    var el = e.detail && e.detail.elem ? e.detail.elem : e.target;
    if (!el || !el.classList || !el.classList.contains('rec-side-data')) return;
    var root = el.closest('[data-side]');
    if (root) loaded(root);
  });
  // Dokumente hinzugefügt oder entfernt: Zähler nachziehen (Galerie ist neu geladen)
  // Galerie fertig geladen, hinzugefügt oder entfernt (pdh-attachments.js): Zähler der Dokumente nachziehen
  document.addEventListener('pdh:gallery', function () {
    Array.prototype.forEach.call(document.querySelectorAll('[data-side]'), marks);
  });

  // ── Reiter mit Haken „Dauerhaft anzeigen“ ──
  // Jeder Reiter (außer Übersicht und Bearbeiten) hat links ein Kästchen. Angehakte Reiter stehen in der linken
  // Spalte neben dem gewählten Reiter (.rec-panes.has-pins, .rec-pane.pin-left). Die Haken merkt der Browser je
  // Vorgangsart (localStorage). In der Übersicht zeigt die Kartenreihe Meldungen und Dokumente schon: dort kein Doppel.
  function pinStore(bar) { return 'pdh.pins.' + (bar.dataset.pinKind || ''); }
  function pinRead(bar) {
    try {
      var v = JSON.parse(window.localStorage.getItem(pinStore(bar)) || '[]');
      return Array.isArray(v) ? v.filter(function (x) { return typeof x === 'string'; }) : [];
    } catch (e) { return []; }
  }
  function pinWrite(bar, list) {
    try { window.localStorage.setItem(pinStore(bar), JSON.stringify(list)); } catch (e) { /* kein Speicher: egal */ }
  }
  function pinLayout(bar) {
    var panes = document.querySelector('.rec-panes');
    if (!panes) return;
    var a = bar.querySelector('.rec-tab.active[data-tab]');
    var active = a ? a.dataset.tab : '';
    var pins = pinRead(bar), left = 0;
    Array.prototype.forEach.call(panes.children, function (p) {
      var key = p.dataset ? p.dataset.pane : '';
      var on = pins.indexOf(key) >= 0 && key !== active && !(active === 'overview' && (key === 'msgs' || key === 'docs'));
      p.classList.toggle('pin-left', on);
      if (on) left++;
    });
    panes.classList.toggle('has-pins', left > 0);
    Array.prototype.forEach.call(bar.querySelectorAll('.rec-tab[data-tab]'), function (t) {
      var on = pins.indexOf(t.dataset.tab) >= 0;
      t.classList.toggle('pinned', on);
      var cb = t.querySelector('.rec-pin');
      if (cb) cb.checked = on;
    });
  }
  function initPins() {
    var side = document.querySelector('[data-side]');
    var bar = side && document.querySelector('.rec-tabs');
    if (!bar || bar.dataset.pinReady || !document.querySelector('.rec-panes')) return;
    bar.dataset.pinReady = '1';
    bar.classList.add('rec-tabs-pin'); // Browser-Reiter; in der Baumansicht bleibt die Leiste statt der Auswahlliste
    bar.dataset.pinKind = String(side.dataset.side || '').split(':')[0];
    var label = (side && side.dataset.pinLabel) || 'Dauerhaft anzeigen';
    Array.prototype.forEach.call(bar.querySelectorAll('.rec-tab[data-tab]'), function (t) {
      var key = t.dataset.tab;
      if (key === 'overview' || key === 'edit') return;
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.className = 'rec-pin';
      var name = (t.textContent || '').replace(/\s+/g, ' ').trim();
      cb.title = label;
      cb.setAttribute('aria-label', label + ': ' + name);
      cb.addEventListener('click', function (e) {
        e.stopPropagation(); // der Haken wechselt nicht den Reiter
        var list = pinRead(bar).filter(function (x) { return x !== key; });
        if (cb.checked) list.push(key);
        pinWrite(bar, list);
        pinLayout(bar);
      });
      t.insertBefore(cb, t.firstChild);
    });
    document.addEventListener('pdh:rectab', function () { pinLayout(bar); });
    pinLayout(bar);
  }

  window.pdhSide = { init: init, select: select, initPins: initPins };
  init(document);
  // die Reiterflächen stehen erst nach diesem Skript im Quelltext: nach dem Parsen starten
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', initPins);
  else initPins();
})();

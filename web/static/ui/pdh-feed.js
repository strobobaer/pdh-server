// Baustein „Meldungen des Vorgangs“ im Browser (Plan 2026-12-08-vorgang-lesebereich, Aufgabe 5):
// lädt /work/<art>/<id>/feed (internal/web/work_feed.go) in einen Wirt – den Lesebereich neben
// der Liste (ab 1200 px) oder die aufgeklappte Zeile darunter. Antworten, die zu einer
// inzwischen anderen Wahl gehören, werden verworfen. Keine Vorlagen-Syntax; Texte über pdhT.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var WIDE = '(min-width:1200px)';

  function safe(s) { return String(s || '').replace(/[^a-z0-9_-]/gi, ''); }
  // Zähler je Wirt: nur die zuletzt gestartete Anfrage darf einsetzen
  function bump(host) { host.pdhFeedSeq = (host.pdhFeedSeq || 0) + 1; return host.pdhFeedSeq; }

  function note(host, text) {
    var d = document.createElement('div');
    d.className = 'wa-brief-load';
    d.textContent = text;
    host.replaceChildren(d);
  }

  // Ansicht breit genug für den Lesebereich neben der Liste?
  function wide() {
    return typeof window.matchMedia === 'function' && !!window.matchMedia(WIDE).matches;
  }

  function open(host, kind, id) {
    var mine = bump(host);
    kind = safe(kind); id = safe(id);
    if (!kind || !id) return Promise.resolve(false);
    host.hidden = false;
    note(host, T('Lädt …'));
    var url = '/work/' + kind + '/' + id + '/feed';
    return window.fetch(url, { credentials: 'same-origin', headers: { 'Accept': 'text/html' } }).then(function (res) {
      if (!res.ok) throw new Error(String(res.status));
      return res.text();
    }).then(function (html) {
      if (mine !== host.pdhFeedSeq) return false; // inzwischen eine andere Wahl
      // nur den erwarteten Baustein übernehmen – nicht z. B. die Anmeldeseite nach
      // abgelaufener Anmeldung (fetch folgt der Weiterleitung und meldet 200)
      var box = document.createElement('div');
      box.innerHTML = html; // vom eigenen Server, mit html/template erzeugt
      var feed = box.querySelector('.wa-feed');
      if (!feed || feed.getAttribute('data-wa-feed-for') !== id) throw new Error('kein Baustein');
      host.replaceChildren(feed);
      if (window.htmx && typeof window.htmx.process === 'function') window.htmx.process(feed);
      return true;
    }).catch(function () {
      if (mine !== host.pdhFeedSeq) return false;
      note(host, T('Die Meldungen konnten nicht geladen werden.'));
      return false;
    });
  }

  function close(host) {
    bump(host);
    host.replaceChildren();
    host.hidden = true;
  }

  window.pdhFeed = { open: open, close: close, wide: wide };

  // Zeilen mit data-feed-kind/-id (Reiter „Vorgänge“ der Anlage): Klick zeigt die Meldungen im
  // Wirt [data-feed-host] des nächsten [data-feed-scope]; erneuter Klick auf dieselbe Zeile schließt.
  // Der Verweis auf den Titel öffnet weiter die Detailseite. Die Sicht entscheidet allein das
  // Fragment (404 → Hinweis).
  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var row = t.closest('[data-feed-kind]');
    if (!row) return;
    // Kachel der Startseite (a.dw-li): einfacher Klick zeigt die Meldungen, Strg/Umschalt/
    // Mittelklick und Doppelklick (unten) öffnen weiter die Seite
    var tile = row.tagName === 'A' && row.classList.contains('dw-li');
    if (tile) {
      if (e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      e.preventDefault();
    } else if (t.closest('a, button, input, select, label, form')) return;
    var scope = row.closest('[data-feed-scope]');
    var host = scope ? scope.querySelector('[data-feed-host]') : null;
    if (!host) return;
    var same = row.classList.contains('wa-reading');
    scope.querySelectorAll('.wa-reading').forEach(function (r) { r.classList.remove('wa-reading'); });
    if (same) { close(host); return; }
    row.classList.add('wa-reading');
    open(host, row.getAttribute('data-feed-kind'), row.getAttribute('data-feed-id'));
  });
  document.addEventListener('dblclick', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a.dw-li[data-feed-kind]') : null;
    if (a && a.getAttribute('href')) window.location.href = a.getAttribute('href');
  });
})();

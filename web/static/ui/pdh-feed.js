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
})();

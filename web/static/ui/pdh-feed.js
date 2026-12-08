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

  // Kopfzeilen einer Anfrage aus diesem Wirt: am Wandmonitor (Leitstand, Kurzsitzung nach einer
  // Karte) kommt die Person nicht aus dem Cookie, sondern aus dem Token der Fertigmeldung.
  function heads(host, extra) {
    var h = extra || {};
    if (host && host.pdhFeedToken) h['Authorization'] = 'Bearer ' + host.pdhFeedToken;
    return h;
  }

  // Wirt unter dem Kopf eines Fensters anlegen (Leitstand: erst nach einer Karte, nie für Gäste)
  function ensureHost(panel) {
    var h = panel.querySelector('[data-feed-host]');
    if (h) return h;
    h = document.createElement('section');
    h.id = 'edit-feed';
    h.setAttribute('data-feed-host', '');
    h.hidden = true;
    var head = panel.querySelector('.edit-panel-head');
    if (head) head.after(h); else panel.appendChild(h);
    return h;
  }

  function open(host, kind, id, opts) {
    var mine = bump(host);
    kind = safe(kind); id = safe(id);
    if (!kind || !id) return Promise.resolve(false);
    host.pdhFeedToken = (opts && opts.token) || '';
    host.pdhFeedLink = !!(opts && opts.link); // Kacheln: der Baustein bringt den Verweis „Öffnen“ selbst mit
    host.hidden = false;
    note(host, T('Lädt …'));
    var url = '/work/' + kind + '/' + id + '/feed' + (host.pdhFeedLink ? '?link=1' : '');
    return window.fetch(url, { credentials: 'same-origin', headers: heads(host, { 'Accept': 'text/html' }) }).then(function (res) {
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

  // Nach einer Lösung (Server setzt data-posted="resolution" und data-can-complete="1"):
  // „Vorgang jetzt beenden?“. Ja öffnet den Fertigstellen-Assistenten (er prüft Recht, Material
  // und Zeit selbst) und lädt den Baustein danach neu, Nein und Esc lassen alles, wie es ist.
  function ask(feed) {
    if (!feed || feed.getAttribute('data-can-complete') !== '1' || feed.getAttribute('data-posted') !== 'resolution') return false;
    var dlg = feed.querySelector('dialog.wa-feed-ask');
    if (!dlg || dlg.pdhAsked) return false;
    dlg.pdhAsked = true;
    var host = feed.closest('[data-feed-host]');
    var kind = safe(feed.getAttribute('data-wa-feed-kind')), id = safe(feed.getAttribute('data-wa-feed-for'));
    var token = host && host.pdhFeedToken ? host.pdhFeedToken : '';
    var text = dlg.getAttribute('data-text') || '';
    function shut() {
      if (typeof dlg.close === 'function') dlg.close();
      dlg.removeAttribute('open');
    }
    var yes = dlg.querySelector('[data-ask="yes"]'), no = dlg.querySelector('[data-ask="no"]');
    if (yes) yes.addEventListener('click', function () {
      shut();
      if (typeof window.pdhComplete !== 'function') return;
      window.pdhComplete(kind, id, function () { if (host) open(host, kind, id, { token: token, link: host.pdhFeedLink }); }, { token: token, comment: text });
    });
    if (no) no.addEventListener('click', shut);
    dlg.addEventListener('cancel', shut);
    if (typeof dlg.showModal === 'function') dlg.showModal(); else dlg.setAttribute('open', '');
    if (yes && typeof yes.focus === 'function') yes.focus();
    return true;
  }

  window.pdhFeed = { open: open, close: close, wide: wide, ensureHost: ensureHost, ask: ask };

  // Antwort auf „Hinzufügen“ mit htmx: neuer Baustein im DOM
  document.addEventListener('htmx:load', function (e) {
    var t = e.target;
    if (!t || !t.querySelector) return;
    ask(t.classList && t.classList.contains('wa-feed') ? t : t.querySelector('.wa-feed[data-posted]'));
  });

  // Seiten ohne htmx (Leitstand): „Hinzufügen“ und „Weitere laden“ selbst ausführen, mit
  // derselben Anmeldung wie das Laden des Bausteins. Mit htmx übernimmt dieses.
  function fields(form) {
    var p = new URLSearchParams();
    form.querySelectorAll('input, select, textarea').forEach(function (f) {
      var n = f.getAttribute('name');
      if (n) p.append(n, f.value);
    });
    return p;
  }
  function swapIn(old, sel, html) {
    var box = document.createElement('div');
    box.innerHTML = html;
    var fresh = box.querySelector(sel);
    if (fresh) old.replaceWith(fresh);
    return !!fresh;
  }
  document.addEventListener('submit', function (e) {
    var form = e.target && e.target.closest ? e.target.closest('form.wa-feed-add') : null;
    var host = form ? form.closest('[data-feed-host]') : null;
    if (!form || !host || window.htmx) return;
    e.preventDefault();
    if (form.pdhBusy) return; // doppeltes Absenden
    form.pdhBusy = true;
    // Einmal-Kennung wie beim Formular mit htmx: derselbe Schlüssel wird nur einmal ausgeführt
    form.pdhOnce = form.pdhOnce || once();
    window.fetch(form.getAttribute('hx-post') || form.getAttribute('action'), {
      method: 'POST', credentials: 'same-origin', body: fields(form),
      headers: heads(host, { 'Accept': 'text/html', 'HX-Request': 'true', 'Content-Type': 'application/x-www-form-urlencoded', 'X-PDH-Once': form.pdhOnce })
    }).then(function (res) { if (!res.ok && res.status !== 409 && res.status !== 400 && res.status !== 403 && res.status !== 423) throw new Error(String(res.status)); return res.text(); }).then(function (html) {
      var cur = form.closest('.wa-feed');
      if (!cur || !swapIn(cur, '.wa-feed', html)) lost(form, host);
      else ask(host.querySelector('.wa-feed'));
    }).catch(function () { lost(form, host); });
  });
  // Neue Einmal-Kennung (UUID); ohne https fehlt crypto.randomUUID
  function once() {
    if (typeof window.pdhOnce === 'function') return window.pdhOnce();
    var b = new Uint8Array(16), c = window.crypto;
    if (c && c.getRandomValues) c.getRandomValues(b); else for (var i = 0; i < 16; i++) b[i] = Math.random() * 256;
    b[6] = (b[6] & 0x0f) | 0x40; b[8] = (b[8] & 0x3f) | 0x80;
    var h = Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
    return h.slice(0, 8) + '-' + h.slice(8, 12) + '-' + h.slice(12, 16) + '-' + h.slice(16, 20) + '-' + h.slice(20);
  }
  // Antwort blieb aus oder war unbrauchbar: die Meldung ist vielleicht schon gespeichert. Das Formular
  // bleibt gesperrt (kein stilles Freigeben, kein zweites Absenden mit neuer Kennung); „Stand neu
  // laden“ holt den Baustein neu.
  function lost(form, host) {
    var feed = form.closest('.wa-feed');
    var kind = feed ? safe(feed.getAttribute('data-wa-feed-kind')) : '', id = feed ? safe(feed.getAttribute('data-wa-feed-for')) : '';
    var p = form.querySelector('.wa-feed-lost');
    if (!p) {
      p = document.createElement('p');
      p.className = 'wa-feed-err wa-feed-lost';
      p.setAttribute('role', 'alert');
      form.appendChild(p);
    }
    p.textContent = T('Keine Antwort erhalten – die Meldung ist vielleicht schon gespeichert. Bitte den Stand neu laden.') + ' ';
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'btn btn-small wa-feed-reload';
    b.textContent = T('Stand neu laden');
    b.addEventListener('click', function () { if (kind && id) open(host, kind, id, { token: host.pdhFeedToken, link: host.pdhFeedLink }); });
    p.appendChild(b);
  }
  document.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('button.wa-feed-more') : null;
    var host = btn ? btn.closest('[data-feed-host]') : null;
    if (!btn || !host || window.htmx) return;
    e.preventDefault();
    var sec = btn.closest('.wa-feed-sec');
    window.fetch(btn.getAttribute('hx-get'), { credentials: 'same-origin', headers: heads(host, { 'Accept': 'text/html', 'HX-Request': 'true' }) })
      .then(function (res) { if (!res.ok) throw new Error(String(res.status)); return res.text(); }).then(function (html) { if (sec) swapIn(sec, '.wa-feed-sec', html); })
      .catch(function () { /* Abschnitt bleibt unverändert */ });
  });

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
    // Kachel: Berührung kennt keinen Doppelklick, deshalb bringt der Baustein den Verweis „Öffnen“
    // selbst mit (link=1) – er bleibt so auch nach dem Absenden und bei Meldungen mit Fehler
    open(host, row.getAttribute('data-feed-kind'), row.getAttribute('data-feed-id'), { link: tile });
  });
  document.addEventListener('dblclick', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a.dw-li[data-feed-kind]') : null;
    if (a && a.getAttribute('href')) window.location.href = a.getAttribute('href');
  });
})();

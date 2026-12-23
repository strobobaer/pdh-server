// Baustein „Meldungen des Vorgangs“ im Browser (Entwurf 2026-12-09-lesebereich-spalten, 0.82.139):
// lädt /work/<art>/<id>/feed (internal/web/work_feed.go) – drei Spalten Infos | Meldungen | Verlauf –
// in einen Wirt: die aufgeklappte Zeile unter der Liste, die Kachel, die Board-Karte, den Leitstand.
// „Neue Meldung“ ist ein Fenster (dialog); „…“ öffnet die Detailseite mit Rücksprung (?back=) oder
// lädt am Gerät die ganze Spalte nach. Antworten, die zu einer inzwischen anderen Wahl gehören,
// werden verworfen. Keine Vorlagen-Syntax; Texte über pdhT.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };

  function safe(s) { return String(s || '').replace(/[^a-z0-9_-]/gi, ''); }
  // Zähler je Wirt: nur die zuletzt gestartete Anfrage darf einsetzen
  function bump(host) { host.pdhFeedSeq = (host.pdhFeedSeq || 0) + 1; return host.pdhFeedSeq; }

  function note(host, text) {
    var d = document.createElement('div');
    d.className = 'wa-brief-load';
    d.textContent = text;
    host.replaceChildren(d);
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

  // Adresse des Bausteins: Gäste des Leitstands über /global/feed/…, sonst /work/…/feed
  function feedURL(host, kind, id, all) {
    var u = host.pdhFeedGuest ? '/global/feed/' + kind + '/' + id : '/work/' + kind + '/' + id + '/feed';
    var q = [];
    if (host.pdhFeedGuest && host.pdhFeedBoard) q.push('b=' + encodeURIComponent(host.pdhFeedBoard));
    if (all) q.push('all=' + encodeURIComponent(all));
    if (host.pdhFeedLayout === 'row' && !host.pdhFeedGuest) q.push('layout=row'); // aufgeklappte Listenzeile (row_panel.go)
    return u + (q.length ? '?' + q.join('&') : '');
  }

  function showDialog(dlg) {
    if (!dlg) return;
    if (typeof dlg.showModal === 'function') { if (!dlg.open) dlg.showModal(); } else dlg.setAttribute('open', '');
    var ta = dlg.querySelector('textarea');
    if (ta && typeof ta.focus === 'function') ta.focus();
  }
  function closeDialog(dlg) {
    if (!dlg) return;
    if (typeof dlg.close === 'function') dlg.close();
    dlg.removeAttribute('open');
  }

  // frisch eingesetzter Baustein: Fenster nach abgewiesener Eingabe wieder öffnen (mit dem Grund)
  function mounted(feed) {
    if (window.htmx && typeof window.htmx.process === 'function') window.htmx.process(feed);
    var again = feed.querySelector('dialog.wa-new-dlg[data-reopen]');
    showDialog(again);
    // gespeichert: der Fokus geht zurück auf „Neue Meldung“ (sonst landet er hinter dem alten Fenster am Seitenanfang)
    if (!again && feed.getAttribute('data-posted') !== null) {
      var nb = feed.querySelector('[data-wa-new]');
      if (nb && typeof nb.focus === 'function') nb.focus();
    }
    ask(feed);
    rowMount(feed);
  }

  // ── Reiter der aufgeklappten Listenzeile (row_panel.go, Layout „row“) ──
  // Reiter ohne Recht sind ausgegraut (aria-disabled, kein data-src) und laden nichts. Die Flächen laden beim ersten
  // Anklicken (Fragmente der Detailseite); ein zweiter Klick klappt sie zu. Reiter, die an der Detailseite dauerhaft
  // angehakt sind (localStorage „pdh.pins.<art>“, sonst der Standard der Person), stehen von Anfang an offen.
  function pinsOf(kind) {
    var raw = null;
    try { raw = window.localStorage.getItem('pdh.pins.' + kind); } catch (e) { /* kein Speicher */ }
    var list = null;
    if (raw !== null) { try { list = JSON.parse(raw); } catch (e) { list = null; } }
    if (!Array.isArray(list)) list = (window.PDH_BOOT && window.PDH_BOOT.pinDefault) || [];
    return list.filter(function (x) { return typeof x === 'string'; });
  }
  function rowPane(strip, tab) {
    var feed = strip.closest('.wa-feed'), key = tab.getAttribute('data-rt');
    var panes = feed && feed.querySelector('.wa-rowpanes');
    var src = tab.getAttribute('data-src') || '';
    if (!panes || !key || !/^\/[^/\\]/.test(src)) return null;
    var p = null;
    Array.prototype.forEach.call(panes.children, function (c) { if (c.getAttribute('data-rt') === key) p = c; });
    if (p) return p;
    p = document.createElement('section');
    p.className = 'wa-rowpane';
    p.setAttribute('data-rt', key);
    p.setAttribute('role', 'tabpanel');
    p.setAttribute('aria-labelledby', tab.id);
    var h = document.createElement('h4'), body = document.createElement('div');
    h.className = 'wa-feed-title';
    h.textContent = tab.getAttribute('data-label') || '';
    body.className = 'wa-rowbody rec-sub';
    body.textContent = strip.getAttribute('data-loading') || '…';
    p.appendChild(h);
    p.appendChild(body);
    panes.appendChild(p);
    window.fetch(src, { credentials: 'same-origin', headers: { 'Accept': 'text/html' } }).then(function (res) {
      if (res.status === 403) { body.textContent = strip.getAttribute('data-denied') || ''; return null; }
      if (!res.ok) throw new Error(String(res.status));
      return res.text();
    }).then(function (html) {
      if (html === null) return;
      body.className = 'wa-rowbody';
      body.innerHTML = html; // vom eigenen Server, mit html/template erzeugt
      if (window.htmx && typeof window.htmx.process === 'function') window.htmx.process(body);
    }).catch(function () { body.textContent = strip.getAttribute('data-failed') || '!'; });
    return p;
  }
  function rowSync(strip) {
    var feed = strip.closest('.wa-feed'), panes = feed && feed.querySelector('.wa-rowpanes');
    Array.prototype.forEach.call(strip.querySelectorAll('.wa-rowtab'), function (t) {
      if (t.getAttribute('aria-disabled') === 'true') return;
      var key = t.getAttribute('data-rt');
      var on = t.getAttribute('data-open') === '1' || t.getAttribute('data-pin') === '1';
      if (on) rowPane(strip, t); // lädt beim ersten Mal
      t.setAttribute('aria-selected', t.getAttribute('data-open') === '1' ? 'true' : 'false');
      t.classList.toggle('pinned', t.getAttribute('data-pin') === '1');
      if (panes) Array.prototype.forEach.call(panes.children, function (c) { if (c.getAttribute('data-rt') === key) c.hidden = !on; });
    });
  }
  function rowMount(feed) {
    var strip = feed && feed.querySelector ? feed.querySelector('.wa-rowtabs') : null;
    if (!strip || strip.pdhMounted) return;
    strip.pdhMounted = true;
    var pins = pinsOf(strip.getAttribute('data-pin-kind') || '');
    Array.prototype.forEach.call(strip.querySelectorAll('.wa-rowtab'), function (t) {
      if (t.getAttribute('aria-disabled') !== 'true' && pins.indexOf(t.getAttribute('data-rt')) >= 0) t.setAttribute('data-pin', '1');
    });
    rowSync(strip);
  }
  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest('.wa-rowtab') : null;
    if (!t) return;
    e.preventDefault();
    if (t.getAttribute('aria-disabled') === 'true') return; // ohne Recht: nichts laden
    var strip = t.closest('.wa-rowtabs');
    var was = t.getAttribute('data-open') === '1';
    Array.prototype.forEach.call(strip.querySelectorAll('.wa-rowtab'), function (x) { x.removeAttribute('data-open'); });
    if (!was) t.setAttribute('data-open', '1');
    rowSync(strip);
  });

  function open(host, kind, id, opts) {
    var mine = bump(host);
    kind = safe(kind); id = safe(id);
    if (!kind || !id) return Promise.resolve(false);
    if (opts && opts.token !== undefined) host.pdhFeedToken = opts.token || '';
    else if (!(opts && opts.keep)) host.pdhFeedToken = '';
    if (opts && opts.board !== undefined) host.pdhFeedBoard = opts.board || '';
    if (opts && opts.guest !== undefined) host.pdhFeedGuest = !!opts.guest;
    else if (!(opts && opts.keep)) host.pdhFeedGuest = false;
    if (opts && opts.layout !== undefined) host.pdhFeedLayout = opts.layout || '';
    else if (!(opts && opts.keep)) host.pdhFeedLayout = '';
    host.hidden = false;
    if (!(opts && opts.all)) note(host, T('Lädt …'));
    return window.fetch(feedURL(host, kind, id, opts && opts.all), { credentials: 'same-origin', headers: heads(host, { 'Accept': 'text/html' }) }).then(function (res) {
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
      mounted(feed);
      if (!host.pdhFeedGuest) unmarkNew(kind, id);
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
    function shut() { closeDialog(dlg); }
    var yes = dlg.querySelector('[data-ask="yes"]'), no = dlg.querySelector('[data-ask="no"]');
    if (yes) yes.addEventListener('click', function () {
      shut();
      if (typeof window.pdhComplete !== 'function') return;
      window.pdhComplete(kind, id, function () { if (host) open(host, kind, id, { keep: true, token: token }); }, { token: token, comment: text });
    });
    if (no) no.addEventListener('click', shut);
    dlg.addEventListener('cancel', shut);
    showDialog(dlg);
    if (yes && typeof yes.focus === 'function') yes.focus();
    return true;
  }

  window.pdhFeed = { open: open, close: close, ensureHost: ensureHost, ask: ask };

  // Antwort mit htmx (z. B. Sofort-Ersetzung durch eine andere Seite): Baustein im DOM
  document.addEventListener('htmx:load', function (e) {
    var t = e.target;
    if (!t || !t.querySelector) return;
    ask(t.classList && t.classList.contains('wa-feed') ? t : t.querySelector('.wa-feed[data-posted]'));
  });

  // ── „Neue Meldung“: Fenster ──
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
    if (fresh) { old.replaceWith(fresh); mounted(fresh); }
    return !!fresh;
  }
  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var nb = t.closest('[data-wa-new]');
    if (nb) { e.preventDefault(); showDialog(nb.closest('.wa-feed').querySelector('dialog.wa-new-dlg')); return; }
    var cb = t.closest('[data-wa-cancel]');
    if (cb) { e.preventDefault(); closeDialog(cb.closest('dialog')); }
  });
  document.addEventListener('submit', function (e) {
    var form = e.target && e.target.closest ? e.target.closest('form.wa-feed-add') : null;
    var host = form ? form.closest('[data-feed-host]') : null;
    if (!form || !host) return;
    e.preventDefault();
    if (form.pdhBusy) return; // doppeltes Absenden
    form.pdhBusy = true;
    // Einmal-Kennung: derselbe Schlüssel wird nur einmal ausgeführt
    form.pdhOnce = form.pdhOnce || once();
    window.fetch(form.getAttribute('action'), {
      method: 'POST', credentials: 'same-origin', body: fields(form),
      headers: heads(host, { 'Accept': 'text/html', 'HX-Request': 'true', 'Content-Type': 'application/x-www-form-urlencoded', 'X-PDH-Once': form.pdhOnce })
    }).then(function (res) {
      // Wartung (503) und Grenze (429) antworten mit einem Satz statt des Bausteins: Grund zeigen, nichts ist gespeichert
      // Kommt trotzdem ein Baustein (text/html, z. B. Hinweis des Geräts), wird er wie sonst eingesetzt.
      if (res.status === 503 || res.status === 429) {
        var ct = res.headers && res.headers.get ? String(res.headers.get('Content-Type') || '') : '';
        if (ct.indexOf('text/html') >= 0) return res.text();
        return res.text().then(function (t) { refused(form, t); return null; });
      }
      if (!res.ok && res.status !== 409 && res.status !== 400 && res.status !== 403 && res.status !== 423) throw new Error(String(res.status));
      return res.text();
    }).then(function (html) {
      if (html === null) return;
      var cur = form.closest('.wa-feed');
      if (!cur || !swapIn(cur, '.wa-feed', html)) lost(form, host);
    }).catch(function () { lost(form, host); });
  });
  // Der Server hat die Meldung abgelehnt, bevor etwas gespeichert wurde (Wartung, zu viele Meldungen):
  // den Grund anzeigen, das Formular freigeben (neue Einmal-Kennung beim nächsten Versuch).
  function refused(form, text) {
    var msg = String(text || '').trim();
    if (!msg || msg.length > 200 || msg.indexOf('<') >= 0) msg = T('Die Meldung wurde nicht gespeichert – bitte gleich noch einmal versuchen.');
    var p = form.querySelector('.wa-feed-refused');
    if (!p) {
      p = document.createElement('p');
      p.className = 'wa-feed-err wa-feed-refused';
      p.setAttribute('role', 'alert');
      p.setAttribute('aria-live', 'assertive');
      form.appendChild(p);
    }
    p.textContent = msg;
    form.pdhBusy = false;
    form.pdhOnce = '';
  }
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
    b.addEventListener('click', function () { if (kind && id) open(host, kind, id, { keep: true }); });
    p.appendChild(b);
  }

  // ── „…“ am Gerät und im Leitstand: die ganze Spalte nachladen; „Fertigstellen“ im Lesebereich ──
  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var all = t.closest('[data-wa-all]');
    var comp = all ? null : t.closest('[data-wa-complete]');
    var btn = all || comp;
    var host = btn ? btn.closest('[data-feed-host]') : null;
    var feed = btn ? btn.closest('.wa-feed') : null;
    if (!btn || !host || !feed) return;
    e.preventDefault();
    var kind = safe(feed.getAttribute('data-wa-feed-kind')), id = safe(feed.getAttribute('data-wa-feed-for'));
    if (all) { open(host, kind, id, { keep: true, all: all.getAttribute('data-wa-all') }); return; }
    if (typeof window.pdhComplete !== 'function') return;
    window.pdhComplete(kind, id, function () { open(host, kind, id, { keep: true }); }, { token: host.pdhFeedToken || '' });
  });

  // ── Sprung in die Stammdaten mit Rücksprung ──
  // Die Adresse der Seite, von der aus „…“, „Stammdaten“ oder „Bearbeiten“ geöffnet wird, hängt als
  // ?back= an (der Server prüft sie), samt open=<Vorgang>, damit der Vorgang beim Zurückkehren
  // wieder aufgeklappt ist. Gesetzt wird beim Zeigen, Fokussieren, Berühren und Klicken.
  function backfill(a) {
    var base = a.getAttribute('data-wa-base');
    if (base === null) { base = a.getAttribute('href') || ''; a.setAttribute('data-wa-base', base); }
    if (!base) return;
    var feed = a.closest('.wa-feed'), id = feed ? feed.getAttribute('data-wa-feed-for') : '';
    var back;
    try {
      var u = new URL(window.location.href);
      if (id) u.searchParams.set('open', id);
      back = u.pathname + u.search;
    } catch (err) { return; }
    if (back.length > 1900) return;
    a.setAttribute('href', base + (base.indexOf('?') < 0 ? '?' : '&') + 'back=' + encodeURIComponent(back));
  }
  ['mouseover', 'focusin', 'touchstart', 'mousedown', 'click', 'auxclick', 'contextmenu'].forEach(function (ev) {
    document.addEventListener(ev, function (e) {
      var a = e.target && e.target.closest ? e.target.closest('a[data-wa-back]') : null;
      if (a) backfill(a);
    }, true);
  });

  // Zeilen mit data-feed-kind/-id (Reiter „Vorgänge“ der Anlage, Kacheln der Startseite): Klick zeigt
  // die Meldungen im Wirt [data-feed-host] des nächsten [data-feed-scope]; erneuter Klick auf dieselbe
  // Zeile schließt. Der Verweis auf den Titel öffnet weiter die Detailseite. Die Sicht entscheidet
  // allein das Fragment (404 → Hinweis).
  // Kachel einer Widget-Liste: klappt direkt darunter eine Zeile mit derselben Fläche und Gestalt wie im
  // Leitstand auf (Infos | Meldungen, Reiter, Aktionen: row_panel.go); je Liste ist eine Zeile offen.
  // Gemeinsame Aufklappzeile (0.82.372, Anwender 23.12.2026: „alle Ausklappfelder im gleichen Design“): jede Stelle,
  // die einen Vorgang in Kurzform aufklappt (Kachel-Listen, Zeilen der Widgets, Zeilen mit data-rx-feed), ruft
  // expToggle. Es entsteht derselbe Wirt (.wa-exp) mit dem Baustein im Layout „row“ wie im Leitstand.
  //   o.group  Behälter, in dem höchstens eine Zeile offen ist (sonst beliebig viele)
  //   o.into   Elternknoten, an den der Wirt gehängt wird (sonst direkt hinter die Zeile)
  //   o.cls    zusätzliche Klasse des Wirts
  // Escape schließt die Zeile, in der der Fokus steht (oder die Zeile selbst) und setzt den Fokus zurück.
  function expShut(row) {
    var h = row.pdhExp, g = row.pdhExpGroup;
    row.pdhExp = null;
    row.pdhExpGroup = null;
    if (g && g.pdhOpenRow === row) g.pdhOpenRow = null;
    row.classList.remove('wa-reading');
    row.setAttribute('aria-expanded', 'false');
    if (!h) return;
    h.pdhExpRow = null;
    close(h);
    var wrap = h.pdhExpWrap || h; // Tabellenzeile: die ganze Zeile mit entfernen
    if (typeof wrap.remove === 'function') wrap.remove();
  }
  function expToggle(row, kind, id, o) {
    o = o || {};
    var group = o.group || null, was = group ? group.pdhOpenRow : null;
    if (was) expShut(was);
    if (row.pdhExp) { expShut(row); return false; }
    if (was === row) return false;
    var tr = row.tagName === 'TR', h = document.createElement(tr ? 'td' : 'div'), wrap = h;
    h.className = 'wa-exp' + (o.cls ? ' ' + o.cls : '');
    h.setAttribute('data-feed-host', '');
    h.setAttribute('aria-live', 'polite');
    if (tr) { // Tabellenzeile: eine eigene Zeile über die ganze Breite
      h.colSpan = Array.prototype.reduce.call(row.cells || [], function (n, c) { return n + (c.colSpan || 1); }, 0) || 1;
      wrap = document.createElement('tr');
      wrap.className = 'wa-exp-row';
      wrap.appendChild(h);
      h.pdhExpWrap = wrap;
    }
    if (o.into) o.into.appendChild(wrap); else row.after(wrap);
    row.pdhExp = h;
    row.pdhExpGroup = group;
    h.pdhExpRow = row;
    row.classList.add('wa-reading');
    row.setAttribute('aria-expanded', 'true');
    if (group) group.pdhOpenRow = row;
    open(h, kind, id, { layout: 'row' });
    return true;
  }
  window.pdhFeed.expToggle = expToggle;
  window.pdhFeed.expShut = expShut;
  function tileShut(tile) { expShut(tile); }
  function tileToggle(tile) {
    var list = tile.closest('.dw-list');
    if (!list) return;
    expToggle(tile, tile.getAttribute('data-feed-kind'), tile.getAttribute('data-feed-id'), { group: list });
  }
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape' || e.defaultPrevented) return;
    var t = e.target;
    if (!t || !t.closest) return;
    if (t.closest('dialog')) return; // Fenster schließen sich selbst
    var h = t.closest('.wa-exp'), row = h ? h.pdhExpRow : (t.pdhExp ? t : null);
    if (!row) return;
    e.preventDefault();
    expShut(row);
    if (typeof row.focus === 'function') row.focus();
  });
  // „Fertigstellen“ in der obersten Zeile eines Eintrags (Vorlage row-act-btns): der Abschluss-Assistent wie die
  // Menüband-Taste; ausgegraute Knöpfe tun nichts. Ohne den Assistenten (klassischer Rahmen) gilt die Seite des Vorgangs.
  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-wa-rowdone]') : null;
    if (!b || b.getAttribute('aria-disabled') === 'true') return;
    e.preventDefault();
    var p = String(b.getAttribute('data-wa-rowdone') || '').split(':');
    if (p.length === 2 && typeof window.pdhComplete === 'function') window.pdhComplete(safe(p[0]), safe(p[1]));
  });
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
      tileToggle(row);
      return;
    } else if (t.closest('a, button, input, select, label, form, dialog')) return;
    // Zeile mit Baustein (Reiter „Vorgänge“ der Anlage): klappt direkt darunter auf, wie überall; je Bereich eine offen
    var scope = row.closest('[data-feed-scope]');
    if (!scope) return;
    expToggle(row, row.getAttribute('data-feed-kind'), row.getAttribute('data-feed-id'), { group: scope });
  });
  // Tastatur: Enter und Leertaste klappen eine fokussierte Tabellenzeile mit Baustein auf (Kacheln sind Links)
  document.addEventListener('keydown', function (e) {
    var t = e.target;
    if ((e.key !== 'Enter' && e.key !== ' ') || !t || t.tagName !== 'TR' || !t.getAttribute || t.getAttribute('data-feed-kind') === null) return;
    var scope = t.closest('[data-feed-scope]');
    if (!scope) return;
    e.preventDefault();
    expToggle(t, t.getAttribute('data-feed-kind'), t.getAttribute('data-feed-id'), { group: scope });
  });
  document.addEventListener('dblclick', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a.dw-li[data-feed-kind]') : null;
    if (a && a.getAttribute('href')) window.location.href = a.getAttribute('href');
  });
  // ── „Neu“ auf Kacheln (Entwurf 2026-12-09-lesebereich-spalten, Abschnitt 7) ──
  // Board-Karten und Kacheln der Startseite fragen einmal /work/unseen und leuchten (--info-soft) mit
  // der Marke „Neu“, wenn seit dem letzten Öffnen eine fremde Meldung kam. Aufklappen löscht die Marke.
  var TILES = [['.wa-card[data-id][data-kind]', 'data-kind', 'data-id'], ['a.dw-li[data-feed-kind][data-feed-id]', 'data-feed-kind', 'data-feed-id']];
  function tileRef(el, ka, ia) { return safe(el.getAttribute(ka)) + ':' + safe(el.getAttribute(ia)); }
  function unmarkNew(kind, id) {
    if (typeof document.querySelectorAll !== 'function') return;
    var ref = safe(kind) + ':' + safe(id);
    TILES.forEach(function (t) {
      document.querySelectorAll(t[0]).forEach(function (el) {
        if (tileRef(el, t[1], t[2]) !== ref) return;
        el.classList.remove('wa-unseen');
        var m = el.querySelector('.wa-new-mark');
        if (m) m.remove();
      });
    });
  }
  var markBusy = false, markAgain = false;
  function markNew() {
    if (markBusy) { markAgain = true; return; }
    var refs = [], els = {};
    TILES.forEach(function (t) {
      document.querySelectorAll(t[0]).forEach(function (el) {
        var ref = tileRef(el, t[1], t[2]);
        if (ref.length < 5 || refs.length >= 200) return;
        refs.push(ref);
        (els[ref] = els[ref] || []).push(el);
      });
    });
    if (!refs.length || typeof window.fetch !== 'function') return;
    markBusy = true;
    window.fetch('/work/unseen?' + refs.map(function (r) { return 'r=' + encodeURIComponent(r); }).join('&'), { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
      .then(function (res) { return res.ok ? res.json() : { 'new': [] }; })
      .then(function (j) {
        var set = {};
        (j['new'] || []).forEach(function (r) { set[r] = true; });
        Object.keys(els).forEach(function (ref) {
          els[ref].forEach(function (el) {
            var on = !!set[ref] && !el.classList.contains('wa-reading');
            el.classList.toggle('wa-unseen', on);
            var m = el.querySelector('.wa-new-mark');
            if (on && !m) {
              m = document.createElement('span');
              m.className = 'wa-new-mark';
              m.textContent = T('Neu');
              el.appendChild(m);
            } else if (!on && m) m.remove();
          });
        });
      })
      .catch(function () { /* nur Komfort */ })
      .then(function () { markBusy = false; if (markAgain) { markAgain = false; markNew(); } });
  }
  window.pdhFeed.markNew = markNew;
  window.pdhFeed.unmarkNew = unmarkNew;
  // nur im neuen Rahmen (Menüband da); der klassische Rahmen bleibt unverändert
  function framed() { return typeof document.querySelector === 'function' && !!document.querySelector('.ribbon-panel'); }
  function markIfFramed() { if (framed()) markNew(); }
  document.addEventListener('htmx:load', markIfFramed);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', markIfFramed); else markIfFramed();
})();

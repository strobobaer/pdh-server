/* Stücklisten im Vorgang (0.82.313): lädt den Kasten „Stücklisten“ in den Reiter „Ersatzteile“ (BomCard, part_bom_apply.go)
   und schickt Übernehmen, Reservieren, Bedarf entfernen und „als Stückliste speichern“ ab. Alle Texte kommen vom Server. */
(function () {
  'use strict';

  // Einmal-Kennung einer Buchung (X-PDH-Once); ohne https fehlt crypto.randomUUID
  function newOnce() {
    var b = new Uint8Array(16), c = window.crypto;
    if (c && c.getRandomValues) c.getRandomValues(b);
    else for (var i = 0; i < 16; i++) b[i] = Math.random() * 256;
    return Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  }

  function card(host) {
    var parts = (host.getAttribute('data-bom-card') || '').split(':');
    var type = parts[0], id = parts[1];
    if (!type || !id) return;
    var busy = false;

    function msg(text, kind) {
      var m = host.querySelector('[data-bom="msg"]');
      if (!m) return;
      m.textContent = text || '';
      if (kind) m.setAttribute('data-kind', kind); else m.removeAttribute('data-kind');
    }

    function load(keepMsg) {
      var old = keepMsg ? (host.querySelector('[data-bom="msg"]') || {}) : {};
      var oldText = old.textContent, oldKind = old.getAttribute && old.getAttribute('data-kind');
      return window.fetch('/inventory/boms/card/' + encodeURIComponent(type) + '/' + encodeURIComponent(id),
        { credentials: 'same-origin', cache: 'no-store', pdhQuiet: true }).then(function (res) {
        if (res.status === 204 || !res.ok) { host.hidden = true; host.innerHTML = ''; return; }
        return res.text().then(function (html) {
          host.innerHTML = html;
          host.hidden = false;
          if (oldText) msg(oldText, oldKind);
        });
      }).catch(function () { host.hidden = true; });
    }

    function post(url, body) {
      if (busy) return Promise.resolve();
      busy = true;
      var form = new URLSearchParams();
      Object.keys(body || {}).forEach(function (k) { form.append(k, body[k]); });
      return window.fetch(url, { method: 'POST', credentials: 'same-origin', pdhQuiet: true,
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'X-PDH-Once': newOnce(), 'Accept': 'application/json' },
        body: form.toString() }).then(function (res) {
        if (res.status === 204) return { success: true };
        return res.json().catch(function () { return { success: false, error: res.status + '' }; });
      }).then(function (d) {
        busy = false;
        return d;
      }, function (e) {
        busy = false;
        return { success: false, error: (e && e.message) || '' };
      });
    }

    function done(d) {
      if (!d) return;
      var text = d.message || d.error || '';
      if (d.booked) { // Das Teil ist jetzt am Vorgang reserviert: Seite neu laden, damit die Teileliste stimmt.
        try { window.sessionStorage.setItem('pdh-bom-msg', text); } catch (e) { /* ohne Speicher: Meldung entfällt */ }
        window.location.reload();
        return;
      }
      load(false).then(function () { msg(text, d.success ? 'ok' : 'error'); });
    }

    host.addEventListener('submit', function (ev) {
      var f = ev.target.closest('[data-bom-form]');
      if (!f) return;
      ev.preventDefault();
      var kind = f.getAttribute('data-bom-form'), fd = new FormData(f), body = { type: type, id: id };
      fd.forEach(function (v, k) { body[k] = v; });
      if (kind === 'apply') post('/inventory/boms/apply', body).then(done);
      else if (kind === 'save') {
        post('/inventory/boms/from-record', body).then(function (d) {
          if (!d) return;
          load(false).then(function () { msg(d.message || d.error || '', d.success ? 'ok' : 'error'); });
        });
      }
    });

    host.addEventListener('click', function (ev) {
      var b = ev.target.closest('[data-bom-act]');
      if (!b) return;
      var nid = b.getAttribute('data-bom-nid');
      if (!nid) return;
      var act = b.getAttribute('data-bom-act');
      if (act === 'reserve' || act === 'delete') {
        post('/inventory/boms/needs/' + encodeURIComponent(nid) + '/' + act, {}).then(done);
      }
    });

    // Meldung nach dem Neuladen (nach einer Reservierung)
    load(false).then(function () {
      var t = null;
      try { t = window.sessionStorage.getItem('pdh-bom-msg'); window.sessionStorage.removeItem('pdh-bom-msg'); } catch (e) { t = null; }
      if (t) msg(t, 'ok');
    });
  }

  function start() { Array.prototype.forEach.call(document.querySelectorAll('[data-bom-card]'), card); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();

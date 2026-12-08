/* Material am Vorgang (0.82.106): eine Auswahl für Störung, Ticket, Aufgabe und den Fertigstellen-
   Assistenten – auf den Seiten, am Leitstand und am Anlagenterminal (Vorlagen material_pick.gohtml,
   Regel record_material.go).
   pdhMaterial(root, {type, id, fetch, onDone, t}) bindet Suche, Trefferliste, Lagerort, Menge, Meldung
   und den Knopf „Reservieren“ unter root (data-mat="q|hits|sel|loc|qty|msg|go") an einen Vorgang. Ein
   weiterer Aufruf leert alles für den nächsten Vorgang. fetch: Anfragefunktion des Aufrufers (Token des
   Assistenten). onDone(true) nach dem Reservieren; onDone(false), wenn offen ist, ob es geklappt hat.
   t: Übersetzung, wo es pdhT nicht gibt. pdhMaterial(root, null) schließt die Auswahl: nichts läuft weiter,
   nichts bleibt stehen (nächste Person am Leitstand oder Terminal).
   Der Server schickt nur Teile und Orte, die hier erlaubt sind. Fremde Texte stehen nie als HTML da. */
(function () {
  'use strict';
  var pageT = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; }, T = pageT;
  var API = { ticket: '/api/v1/tickets/', fault: '/api/v1/faults/', task: '/api/v1/tasks/', maintenance: '/api/v1/maintenance/tasks/' };
  var MAXQ = 1000000; // wie inventory.MaxQty – schützt vor Scannercodes im Mengenfeld

  function recURL(type, id, what) { return API[type] + encodeURIComponent(id) + '/' + what; }
  function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function put(s, v) { return s.replace(/%[sd]/, function () { return v; }); }
  function fmt(n) { return String(Math.round(n * 1000) / 1000).replace('.', document.documentElement.lang === 'en' ? '.' : ','); }
  // Menge mit Komma oder Punkt, höchstens drei Stellen; sonst 0
  function parse(s) {
    s = String(s).trim();
    var v = /^\d+([.,]\d{1,3})?$/.test(s) ? parseFloat(s.replace(',', '.')) : 0;
    return v <= MAXQ ? v : 0;
  }
  // json: Antwort des Servers als Objekt oder Fehler mit seinem Text (said: der Server hat geantwortet, es
  // ist nichts offen; status). Klartext kommt vom PDH (Wartung, Spiegel), eine HTML-Seite von einem Rechner
  // davor – oder mit 200 von der Anmeldung bzw. dem Leitstand, weil die Anmeldung abgelaufen ist.
  function json(res, T) {
    return res.text().then(function (t) {
      var d = null, html = /^\s*</.test(t), e;
      try { d = JSON.parse(t); } catch (x) { d = null; }
      if (res.ok && d && d.success !== false) return d;
      if (res.status === 401 || (res.ok && html)) t = T('Die Anmeldung ist abgelaufen. Bitte neu anmelden bzw. den Assistenten neu öffnen.');
      else if (res.status === 413 && window.pdhImage) t = window.pdhImage.failText(413, [], res); // zu groß, auch von nginx (HTML)
      else {
        t = (d && d.error) || (!d && !html ? t.trim().slice(0, 300) : '');
        // Innenleben von Serverfehlern und Texte der Datenbank erscheinen nie (wie pdhErrText in pdh-app.js)
        if (!t || (res.status >= 500 && res.status !== 503) || /SQLSTATE|^\s*(ERROR|FEHLER):/.test(t)) t = put(T('Nicht ausgeführt (Fehler %s)'), res.status);
      }
      e = new Error(t.charAt(0).toUpperCase() + t.slice(1));
      e.status = res.status;
      e.said = !!(d || html && res.ok || res.status < 500 || res.status === 503);
      throw e;
    });
  }
  function read(T) { return function (res) { return json(res, T).then(function (d) { return d.data; }); }; }
  // Einmal-Kennung einer Buchung (X-PDH-Once); ohne https fehlt crypto.randomUUID
  function newOnce() {
    var b = new Uint8Array(16), c = window.crypto;
    if (c && c.getRandomValues) c.getRandomValues(b);
    else for (var i = 0; i < 16; i++) b[i] = Math.random() * 256;
    return Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  }
  function status(kind, text) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, text); }

  function bind(root) {
    var at = function (n) { return root.querySelector('[data-mat="' + n + '"]'); };
    var q = at('q'), hits = at('hits'), sel = at('sel'), loc = at('loc'), qty = at('qty'), msg = at('msg'), go = at('go');
    var o = null;                  // offener Vorgang (Angaben des Aufrufers); null = geschlossen
    var tr = pageT, T = function (s) { return tr(s); };
    var part = null, sending = false;
    var picked = 0;                // wann das Teil gewählt wurde
    var tried = null;              // Buchung ohne Antwort: ein neuer Klick mit derselben Auswahl zählt als dieselbe
    var found = [], on = -1;       // Treffer der letzten Suche und der per Tastatur markierte
    var seq = 0, ctl = null, timer = null, busy = false;

    function say(kind, text) { msg.className = 'mat-msg mat-wide' + (kind ? ' ' + kind : ''); msg.textContent = text || ''; }
    // laufende oder wartende Suche gilt nicht mehr
    function stop() {
      clearTimeout(timer);
      timer = null;
      seq++;
      if (ctl) ctl.abort();
      ctl = null;
      busy = false;
    }
    function mark(i) {
      on = i;
      Array.prototype.forEach.call(hits.children, paint);
      if (i < 0) q.removeAttribute('aria-activedescendant');
      else { q.setAttribute('aria-activedescendant', hits.children[i].id); hits.children[i].scrollIntoView({ block: 'nearest' }); }
    }
    function paint(h, i) { h.setAttribute('aria-selected', i === on ? 'true' : 'false'); h.classList.toggle('on', i === on); }
    function show(yes) {
      hits.hidden = !yes;
      q.setAttribute('aria-expanded', yes ? 'true' : 'false');
      mark(-1);
    }
    function list(parts) {
      found = parts;
      hits.textContent = '';
      parts.forEach(function (p, i) {
        var h = el('div', 'mat-hit'), sum = p.locs.reduce(function (s, l) { return s + l.qty; }, 0);
        h.id = hits.id + '-' + i;
        h.setAttribute('role', 'option');
        h.appendChild(el('b', '', p.name));
        h.appendChild(el('span', '', p.number));
        h.appendChild(el('small', '', fmt(sum) + ' ' + p.unit + ' · ' + (p.locs.length === 1 ? p.locs[0].path : put(T('%d Lagerorte'), p.locs.length))));
        h.addEventListener('click', function () { pick(p, false); });
        hits.appendChild(h);
      });
      show(parts.length > 0);
    }
    // Teil und Lagerort leeren (die Menge bleibt)
    function clear() {
      part = null;
      sel.hidden = true;
      sel.textContent = '';
      loc.textContent = '';
      loc.appendChild(option('', T('Zuerst ein Teil wählen')));
      loc.value = '';
      loc.disabled = true;
    }
    function option(v, text) { var x = el('option', '', text); x.value = v; return x; }
    // pick: Teil übernehmen. Nennt das Etikett einen Lagerort, gilt nur dieser – nie still ein anderer.
    function pick(p, fromLabel) {
      stop();
      list([]);
      q.value = '';
      part = p;
      picked = Date.now();
      sel.textContent = put(T('Ausgewählt: %s'), p.name + (p.number ? ' (' + p.number + ')' : ''));
      sel.hidden = false;
      loc.textContent = '';
      loc.appendChild(option('', T('Lagerort wählen…')));
      p.locs.forEach(function (l) { loc.appendChild(option(l.id, l.path + ' (' + fmt(l.qty) + ' ' + p.unit + ')')); });
      loc.disabled = false;
      loc.value = fromLabel ? p.loc || '' : p.locs.length === 1 ? p.locs[0].id : '';
      if (fromLabel && !p.loc) say('err', T('An diesem Lagerort kannst du für diesen Vorgang nichts nehmen.'));
      else say();
      if (loc.value) { qty.focus(); qty.select(); } else loc.focus();
    }
    // ask: q = Suche beim Tippen, code = Scan oder Enter (genau ein Treffer ist gewählt)
    function ask(param, value) {
      stop();
      var mine = seq, cur = o, opt = { credentials: 'same-origin', pdhQuiet: true, cache: 'no-store' };
      busy = true;
      if (typeof AbortController === 'function') { ctl = new AbortController(); opt.signal = ctl.signal; }
      cur.fetch('/api/v1/material/' + cur.type + '/' + encodeURIComponent(cur.id) + '?' + param + '=' + encodeURIComponent(value), opt).then(read(T)).then(function (parts) {
        if (mine !== seq) return; // weitergetippt, gewählt oder anderer Vorgang
        busy = false;
        parts = parts || [];
        if (param === 'code') {
          var same = parts.filter(function (p) { return p.number.toLowerCase() === value.toLowerCase(); });
          if (same.length === 1 || parts.length === 1) { pick(same[0] || parts[0], /[?&]loc=/.test(value)); return; }
        }
        list(parts);
        say('', parts.length ? '' : T('Kein Teil mit Bestand gefunden, das du hier nehmen darfst.'));
      }).catch(function (e) {
        if (mine !== seq) return;
        busy = false;
        list([]);
        say('err', e.said ? e.message : T('Die Suche ist fehlgeschlagen.'));
      });
    }
    function reserve() {
      if (!o || sending) return;
      var n = parse(qty.value), cur = o, tmo = null;
      if (!part) { say('err', T('Bitte zuerst ein Ersatzteil suchen und antippen.')); q.focus(); return; }
      if (!loc.value) { say('err', T('Bitte den Lagerort wählen.')); loc.focus(); return; }
      if (!(n > 0)) { say('err', T('Bitte eine gültige Menge angeben.')); qty.focus(); return; }
      sending = go.disabled = true;
      say();
      var body = JSON.stringify({ part_id: part.id, storage_node_id: loc.value, qty: n });
      var mine = tried = tried && tried.body === body ? tried : { body: body, once: newOnce() };
      var answered = function () { if (tried === mine) tried = null; };
      Promise.race([new Promise(function (ok, no) { tmo = setTimeout(function () { no(new Error('')); }, 30000); }),
        cur.fetch(recURL(cur.type, cur.id, 'pending-parts'), { method: 'POST', credentials: 'same-origin', pdhQuiet: true,
          headers: { 'Content-Type': 'application/json', 'X-PDH-Once': mine.once }, body: body }).then(read(T))])
        .then(function () {
          answered();
          if (o === cur) {
            sending = go.disabled = false;
            clear();
            qty.value = '1';
            say('ok', T('Reserviert und vom Lager abgebucht.'));
            q.focus();
          }
          status('ok', T('Reserviert und vom Lager abgebucht.'));
          cur.onDone(true);
        }, function (e) {
          if (e.said) answered();
          if (o === cur) {
            sending = go.disabled = false;
            say('err', e.said ? e.message : T('Keine Antwort vom Server. Es ist offen, ob reserviert wurde – bitte die Liste der reservierten Teile ansehen.'));
          } else if (e.said) status('error', e.message); // Fenster ist schon zu
          if (!e.said) cur.onDone(false);
        }).then(function () { clearTimeout(tmo); });
    }

    q.addEventListener('input', function () {
      if (!o) return;
      stop();
      list([]);
      say();
      var v = q.value.trim();
      if (v && part) clear(); // ein neues Teil wird gesucht: nie versehentlich das alte reservieren
      if (Array.from(v).length >= 2) timer = setTimeout(function () { ask('q', v); }, 250);
    });
    q.addEventListener('keydown', function (e) {
      if (!o) return;
      var n = found.length, v = q.value.trim();
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        if (!n) return;
        e.preventDefault();
        if (hits.hidden) show(true);
        else mark(e.key === 'ArrowDown' ? (on + 1) % n : (on <= 0 ? n : on) - 1);
      } else if (e.key === 'Enter') { // auch das Ende eines Scans
        e.preventDefault();
        if (e.repeat) return; // gehaltene Taste
        if (!hits.hidden && on >= 0) pick(found[on], false);
        else if (Array.from(v).length >= 2) { ask('code', v); q.select(); } // der nächste Scan ersetzt den Text
      }
    });
    qty.addEventListener('keydown', function (e) {
      if (e.key !== 'Enter') return;
      e.preventDefault();
      // gehaltenes Enter oder das zweite Enter eines Handscanners reserviert nicht gleich 1 Stück
      if (!e.repeat && Date.now() - picked >= 400) reserve();
    });
    // Esc schließt zuerst die Trefferliste (oder bricht die Suche ab), erst dann das Fenster darum
    root.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || (hits.hidden && !busy && !timer)) return;
      e.preventDefault();
      e.stopPropagation();
      stop();
      show(false);
    });
    go.addEventListener('click', reserve);

    return function (opts) {
      stop();
      o = opts && { type: opts.type, id: opts.id, fetch: opts.fetch || function (u, x) { return window.fetch(u, x); }, onDone: opts.onDone || function () {} };
      if (opts) tr = opts.t || pageT;
      sending = go.disabled = false;
      tried = null;
      list([]);
      clear();
      q.value = '';
      qty.value = '1';
      say();
    };
  }
  window.pdhMaterial = function (root, opts) {
    if (!opts && !root.pdhMaterialOpen) return;
    root.pdhMaterialOpen = root.pdhMaterialOpen || bind(root);
    root.pdhMaterialOpen(opts || null);
  };
  window.pdhMaterial.json = json; // Antworten des Assistenten (completion_wizard.gohtml) und in pdh-reservation.js

  // ── Detailseiten: reservierte Teile, Fenster „Ersatzteil reservieren“ ──
  function card(box) {
    var type = box.dataset.material.split(':')[0], id = box.dataset.material.split(':')[1];
    var closed = box.getAttribute('data-closed') !== null, may = box.getAttribute('data-remove') !== null, seq = 0;
    function get(what) { return window.fetch(recURL(type, id, what), { credentials: 'same-origin', pdhQuiet: true, cache: 'no-store' }).then(read(T)).then(function (d) { return d || []; }); }
    function row(p, sub) {
      var r = el('div', 'li'), t = el('div', 'li-text'), n = el('div', 'li-title', p.part_name + ' ');
      n.appendChild(el('span', 'mat-no', '(' + p.part_number + ')'));
      t.appendChild(n);
      t.appendChild(el('div', 'li-sub', fmt(p.qty) + ' Stk · ' + sub));
      r.appendChild(t);
      return r;
    }
    function button(r, cls, icon, text, title, fn) {
      var b = el('button', 'btn btn-small' + cls);
      b.type = 'button';
      b.title = title;
      b.appendChild(el('i', 'ti ' + icon));
      if (text) b.appendChild(el('span', '', ' ' + text)); else b.setAttribute('aria-label', title);
      b.addEventListener('click', function () { fn(b); });
      r.appendChild(b);
    }
    function reserved(p) {
      var r = row(p, p.storage_name || '');
      if (p.reserved) {
        var tag = el('span', 'res-q', T('reserviert'));
        tag.title = T('bereits vom Lager abgebucht');
        r.querySelector('.li-sub').appendChild(el('span', '', ' · '));
        r.querySelector('.li-sub').appendChild(tag);
      }
      if (!may) return r;
      if (p.reserved) button(r, '', 'ti-arrow-back-up', T('Zurückbuchen'), T('Nicht benötigte Menge zurück an den Lagerplatz buchen'), function () { window.pdhReturnReservation(type, id, p.id, p.qty, load); });
      button(r, ' mat-del', 'ti-x', '', T('Entfernen'), function (b) {
        if (b.disabled) return;
        b.disabled = true;
        window.fetch(recURL(type, id, 'pending-parts/') + encodeURIComponent(p.id), { method: 'DELETE', credentials: 'same-origin', pdhQuiet: true }).then(read(T)).then(function () { load(); }, function (e) {
          b.disabled = false;
          note.className = 'mat-msg err';
          note.textContent = e.said ? e.message : T('Keine Verbindung – bitte die Liste neu laden.');
          if (e.status === 404) load(true); // schon entfernt (z. B. von einer anderen Person)
        });
      });
      return r;
    }
    var note = el('div', 'mat-msg');
    note.setAttribute('role', 'status');
    var rest = box.closest('[data-material-rest]'); // erledigte Aufgabe: Karte nur mit verbrauchten oder reservierten Teilen
    // load: Liste neu laden; keep: die Meldung darunter bleibt stehen
    function load(keep) {
      var mine = ++seq;
      return Promise.all([get('pending-parts'), closed ? get('parts-usage') : []]).then(function (d) {
        if (mine !== seq) return;
        box.textContent = '';
        if (keep !== true) { note.className = 'mat-msg'; note.textContent = ''; }
        d[1].forEach(function (m) { box.appendChild(row(m, m.created_by_name || '')); });
        d[0].forEach(function (p) { box.appendChild(reserved(p)); });
        if (!d[0].length && !d[1].length) box.appendChild(el('div', 'mat-none', closed ? T('Keine Ersatzteile verwendet') : T('Noch keine Ersatzteile reserviert')));
        box.appendChild(note);
        if (rest) rest.hidden = !d[0].length && !d[1].length;
      }, function () {
        if (mine !== seq) return;
        if (rest) rest.hidden = false;
        box.textContent = '';
        box.appendChild(el('div', 'mat-msg err', T('Fehler beim Laden')));
      });
    }
    load();

    var dlg = document.getElementById('material-dialog'), opener = document.querySelector('[data-material-open]');
    if (!dlg || !opener) return;
    var inner = dlg.querySelector('.w11-dialog-box'), open = null;
    function close() { if (!open) return; open = null; dlg.hidden = true; window.pdhMaterial(inner, null); opener.focus(); }
    opener.addEventListener('keydown', function (e) { if (e.key === 'Enter' && e.repeat) e.preventDefault(); }); // noch gehalten vom Reservieren
    opener.addEventListener('click', function () {
      var mine = open = {};
      dlg.hidden = false;
      window.pdhMaterial(inner, { type: type, id: id, onDone: function (ok) { load(); if (ok && open === mine) close(); } });
      dlg.querySelector('[data-mat="q"]').focus();
    });
    dlg.querySelector('[data-material-close]').addEventListener('click', close);
    dlg.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); return; }
      if (e.key !== 'Tab') return; // der Fokus bleibt im Fenster
      var f = Array.prototype.filter.call(dlg.querySelectorAll('input,select,button'), function (x) { return !x.disabled; });
      var i = f.indexOf(document.activeElement);
      if (e.shiftKey ? i > 0 : i >= 0 && i < f.length - 1) return;
      e.preventDefault();
      f[e.shiftKey ? f.length - 1 : 0].focus();
    });
  }
  function start() { Array.prototype.forEach.call(document.querySelectorAll('[data-material]'), card); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();

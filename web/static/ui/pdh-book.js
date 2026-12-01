/* Material buchen (material_book.go, inventory_book.gohtml, 0.82.97): Positionsliste, Teilesuche
   und Scan, Bezug (Vorgang suchen), Warnung „Lagerort wird leer“, Buchen/Abbrechen (auch aus dem
   Menüband über window.pdhBook) und am Terminal das Halten der Kartensitzung. Die Positionen
   bleiben nach einem Fehler im Browser (sessionStorage) und werden nach dem Buchen geleert. */
(function () {
  'use strict';
  var root = document.getElementById('mb');
  if (!root) return;
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var KEY = 'pdh_book_rows';
  var data = {};
  try { data = JSON.parse(document.getElementById('mb-data').textContent || '{}') || {}; } catch (e) { data = {}; }
  var storages = data.storages || [];
  var form = document.getElementById('mb-form');
  var tbody = document.querySelector('#mb-rows tbody');
  var rows = []; // {part:{id,number,name,unit,locs:[{id,path,qty}]}, loc, qty}
  var active = -1; // markierte Zeile (Entfernen)

  function art() { var r = form.querySelector('input[name="art"]:checked'); return r ? r.value : 'out'; }
  function target() { var r = form.querySelector('input[name="target"]:checked'); return r ? r.value : 'record'; }
  function fmt(n) { return (Math.round(n * 1000) / 1000).toLocaleString(document.documentElement.lang || 'de'); }
  function num(s) { var v = parseFloat(String(s == null ? '' : s).replace(',', '.')); return isNaN(v) ? NaN : v; }
  function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function stockAt(part, loc) {
    var l = (part.locs || []).filter(function (x) { return x.id === loc; })[0];
    return l ? l.qty : 0;
  }
  // Lagerorte je Art: Entnahme und Reservierung nur, wo Bestand liegt; sonst alle (mit Bestand vorn)
  function locOptions(part) {
    var withStock = (part.locs || []).map(function (l) { return { id: l.id, path: l.path, qty: l.qty }; });
    if (art() === 'out' || art() === 'reserve') return withStock;
    var seen = {};
    withStock.forEach(function (l) { seen[l.id] = true; });
    return withStock.concat(storages.filter(function (s) { return !seen[s.Value]; }).map(function (s) { return { id: s.Value, path: s.Label, qty: 0 }; }));
  }
  function save() {
    try { sessionStorage.setItem(KEY, JSON.stringify(rows)); } catch (e) { /* privat: ohne Merken */ }
  }
  var MAXQ = 1000000; // wie inventory.MaxQty – schützt vor Scannercodes im Mengenfeld
  // Summe aller Zeilen mit demselben Teil am selben Lagerort (zwei Zeilen dürfen den Bestand nicht überziehen)
  function sumAt(r) {
    return rows.reduce(function (s, x) { var q = num(x.qty); return s + (x.part.id === r.part.id && x.loc === r.loc && !isNaN(q) ? q : 0); }, 0);
  }
  function warnFor(r) {
    var have = stockAt(r.part, r.loc), q = num(r.qty), a = art();
    if (isNaN(q) || !isFinite(q) || q < 0 || q > MAXQ || (a !== 'correct' && q <= 0)) return { level: 'err', text: T('Bitte eine gültige Menge eingeben') };
    if (!r.loc) return { level: 'err', text: T('Kein Bestand') };
    if (a === 'out' || a === 'reserve') {
      var all = sumAt(r);
      if (all > have) return { level: 'err', text: T('nicht genug Bestand (vorhanden: %s)').replace('%s', fmt(have)) };
      if (all === have) return { level: 'warn', text: T('Lagerort wird leer') };
    }
    if (a === 'correct' && q === 0) return { level: 'warn', text: T('Lagerort wird leer') };
    return null;
  }
  function render() {
    tbody.textContent = '';
    document.getElementById('mb-empty').hidden = rows.length > 0;
    document.getElementById('mb-qty-head').textContent = art() === 'correct' ? T('Gezählt') : T('Menge');
    rows.forEach(function (r, i) {
      var tr = el('tr');
      if (i === active) tr.className = 'mb-on';
      tr.addEventListener('focusin', function () { active = i; });
      var td = el('td', 'mb-part');
      td.appendChild(el('b', null, r.part.number));
      td.appendChild(el('span', null, ' ' + r.part.name));
      var hid = el('input');
      hid.type = 'hidden'; hid.name = 'pos_part'; hid.value = r.part.id;
      td.appendChild(hid);
      tr.appendChild(td);
      var tl = el('td');
      var sel = el('select', 'form-input');
      sel.name = 'pos_loc';
      sel.setAttribute('aria-label', T('Lagerort'));
      var opts = locOptions(r.part);
      if (!opts.length) { var o0 = el('option', null, T('Kein Bestand')); o0.value = ''; sel.appendChild(o0); r.loc = ''; }
      if (r.wantLoc && opts.some(function (o) { return o.id === r.wantLoc; })) r.loc = r.wantLoc;
      if (opts.length && !opts.some(function (o) { return o.id === r.loc; })) r.loc = opts[0].id;
      opts.forEach(function (o) {
        var op = el('option', null, o.path + (o.qty ? ' (' + fmt(o.qty) + ')' : ''));
        op.value = o.id;
        if (o.id === r.loc) op.selected = true;
        sel.appendChild(op);
      });
      sel.addEventListener('change', function () { r.loc = sel.value; r.wantLoc = sel.value; render(); });
      tl.appendChild(sel);
      tr.appendChild(tl);
      tr.appendChild(el('td', 'mb-num', fmt(stockAt(r.part, r.loc)) + ' ' + (r.part.unit || '')));
      var tq = el('td', 'mb-num');
      var qi = el('input', 'form-input mb-qty');
      qi.name = 'pos_qty'; qi.inputMode = 'decimal'; qi.value = r.qty;
      qi.setAttribute('aria-label', T('Menge'));
      var w = el('div', 'mb-w');
      function showWarn() {
        var x = warnFor(r);
        w.textContent = x ? x.text : '';
        w.className = 'mb-w' + (x ? ' ' + x.level : '');
        qi.setAttribute('aria-invalid', x && x.level === 'err' ? 'true' : 'false');
      }
      qi.addEventListener('input', function () { r.qty = qi.value; save(); render2(); });
      qi.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); findIn.focus(); } });
      tq.appendChild(qi);
      tq.appendChild(w);
      showWarn();
      tr.appendChild(tq);
      var tx = el('td');
      var rm = el('button', 'btn btn-small');
      rm.type = 'button';
      rm.title = T('Entfernen');
      rm.setAttribute('aria-label', T('Entfernen'));
      rm.appendChild(el('i', 'ti ti-trash')).setAttribute('aria-hidden', 'true');
      rm.addEventListener('click', function () { removeAt(i); });
      tx.appendChild(rm);
      tr.appendChild(tx);
      tbody.appendChild(tr);
    });
    save();
  }
  // Warnungen aller Zeilen neu (Summe je Teil/Lagerort), ohne die Felder neu zu bauen
  function render2() {
    var ws = tbody.querySelectorAll('.mb-w'), qs = tbody.querySelectorAll('.mb-qty');
    rows.forEach(function (r, i) {
      var x = warnFor(r);
      if (!ws[i]) return;
      ws[i].textContent = x ? x.text : '';
      ws[i].className = 'mb-w' + (x ? ' ' + x.level : '');
      qs[i].setAttribute('aria-invalid', x && x.level === 'err' ? 'true' : 'false');
    });
  }
  function addPart(p, loc) {
    var has = (p.locs || []).some(function (l) { return l.id === loc; });
    var start = has || (loc && art() !== 'out' && art() !== 'reserve') ? loc : ((p.locs && p.locs[0]) ? p.locs[0].id : '');
    rows.push({ part: p, loc: start || '', wantLoc: loc || '', qty: '1' });
    active = rows.length - 1;
    render();
    var inputs = tbody.querySelectorAll('.mb-qty');
    if (inputs.length) { inputs[inputs.length - 1].focus(); inputs[inputs.length - 1].select(); }
  }
  function removeAt(i) {
    if (i < 0 || i >= rows.length) return;
    rows.splice(i, 1);
    active = -1;
    render();
  }
  function showSections() {
    var a = art();
    root.setAttribute('data-art', a);
    form.querySelectorAll('[data-show]').forEach(function (s) {
      var on = s.getAttribute('data-show').split(' ').indexOf(a) >= 0;
      s.hidden = !on;
      if (s.tagName === 'SECTION') s.querySelectorAll('input,select,textarea').forEach(function (x) { x.disabled = !on; });
    });
    var bezug = form.querySelector('section[data-show~="out"]');
    form.querySelectorAll('.mb-target').forEach(function (t) {
      var on = t.getAttribute('data-target') === target();
      t.hidden = !on;
      if (!bezug.hidden) t.querySelectorAll('input,select').forEach(function (x) { x.disabled = !on; });
    });
  }

  // Teilesuche und Scan
  var findIn = document.getElementById('mb-find');
  var findHits = document.getElementById('mb-find-hits');
  var timer = null;
  function search(param, value, addExact) {
    fetch('/inventory/book/part?' + param + '=' + encodeURIComponent(value), { credentials: 'same-origin' })
      .then(function (r) { return r.json(); })
      .then(function (d) {
        var list = (d && d.results) || [];
        findHits.textContent = '';
        if (addExact && list.length === 1) { addPart(list[0], list[0].loc); findIn.value = ''; return; }
        if (!list.length) { findHits.appendChild(el('div', 'mb-none', T('Keine Treffer'))); return; }
        list.forEach(function (p) {
          var b = el('button', 'mb-hit');
          b.type = 'button';
          b.setAttribute('role', 'option');
          b.appendChild(el('b', null, p.number));
          b.appendChild(el('span', null, ' ' + p.name));
          var total = (p.locs || []).reduce(function (s, l) { return s + l.qty; }, 0);
          b.appendChild(el('small', null, fmt(total) + ' ' + (p.unit || '')));
          b.addEventListener('click', function () { addPart(p, p.loc); findHits.textContent = ''; findIn.value = ''; });
          findHits.appendChild(b);
        });
      })
      .catch(function () { findHits.textContent = ''; findHits.appendChild(el('div', 'mb-none', T('Die Suche ist fehlgeschlagen.'))); });
  }
  findIn.addEventListener('input', function () {
    clearTimeout(timer);
    var v = findIn.value.trim();
    if (v.length < 2) { findHits.textContent = ''; return; }
    timer = setTimeout(function () { search('q', v, false); }, 300);
  });
  findIn.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter') return;
    e.preventDefault(); // Scanner schicken Enter: genau ein Treffer wird gleich übernommen
    clearTimeout(timer);
    var v = findIn.value.trim();
    if (v) search('code', v, true);
  });

  // Bezug: Vorgang suchen
  var refIn = document.getElementById('mb-ref-q');
  var refHits = document.getElementById('mb-ref-hits');
  var refHidden = document.getElementById('mb-ref');
  var refLabel = document.getElementById('mb-ref-label');
  var rtimer = null;
  function setRef(value, label) {
    refHidden.value = value;
    refLabel.querySelector('span').textContent = label;
    refLabel.hidden = !value;
    refHits.textContent = '';
    refIn.value = '';
  }
  refIn.addEventListener('keydown', function (e) { if (e.key === 'Enter') e.preventDefault(); });
  refIn.addEventListener('input', function () {
    clearTimeout(rtimer);
    var v = refIn.value.trim();
    rtimer = setTimeout(function () {
      fetch('/inventory/booking/refs?q=' + encodeURIComponent(v) + '&art=' + encodeURIComponent(art()), { credentials: 'same-origin' })
        .then(function (r) { return r.json(); })
        .then(function (d) {
          refHits.textContent = '';
          var list = (d && d.results) || [];
          if (!list.length) { refHits.appendChild(el('div', 'mb-none', T('Keine Treffer'))); return; }
          list.forEach(function (x) {
            var b = el('button', 'mb-hit');
            b.type = 'button';
            b.setAttribute('role', 'option');
            b.appendChild(el('b', null, x.label));
            b.appendChild(el('small', null, x.sub || ''));
            b.addEventListener('click', function () { setRef(x.value, x.label); });
            refHits.appendChild(b);
          });
        })
        .catch(function () { /* Liste bleibt leer */ });
    }, 250);
  });
  root.addEventListener('click', function (e) {
    var b = e.target.closest('[data-mb]');
    if (!b) return;
    if (b.getAttribute('data-mb') === 'ref-clear') setRef('', '');
    if (b.getAttribute('data-mb') === 'cancel') cancel();
  });
  form.addEventListener('change', function (e) {
    if (e.target.name === 'art' || e.target.name === 'target') { showSections(); render(); }
  });

  function cancel() {
    if (rows.length && !window.confirm(T('Eingaben verwerfen?'))) return;
    rows = [];
    try { sessionStorage.removeItem(KEY); } catch (e) { /* egal */ }
    location.href = data.back || '/inventory';
  }
  var sending = false;
  form.addEventListener('submit', function (e) {
    var msg = '';
    if (!rows.length) msg = T('Bitte mindestens ein Teil hinzufügen');
    else if (rows.some(function (r) { var x = warnFor(r); return x && x.level === 'err'; })) msg = T('Bitte die markierten Positionen prüfen');
    else if (['out', 'reserve', 'return'].indexOf(art()) >= 0 && target() === 'record' && !refHidden.value) msg = T('Bitte den Vorgang oder die Anlage wählen');
    if (msg || sending) {
      e.preventDefault();
      if (msg) {
        if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('warn', msg);
        else window.alert(msg);
      }
      return;
    }
    sending = true;
    document.getElementById('mb-submit').disabled = true;
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('busy', T('Buche …'));
  });

  // Start: nach einem Erfolg Liste leeren, sonst gemerkte Positionen zurückholen, dann Vorbelegung
  if (data.restore) { // nur nach einer abgelehnten Buchung: die Eingaben kommen zurück
    try { rows = JSON.parse(sessionStorage.getItem(KEY) || '[]') || []; } catch (e) { rows = []; }
    rows = rows.filter(function (r) { return r && r.part && r.part.id; });
  } else {
    try { sessionStorage.removeItem(KEY); } catch (e) { /* egal */ }
  }
  (data.prefill || []).forEach(function (p) {
    if (!rows.some(function (r) { return r.part.id === p.id; })) rows.push({ part: p, loc: p.loc || ((p.locs && p.locs[0]) ? p.locs[0].id : ''), wantLoc: p.loc || '', qty: '1' });
  });
  showSections();
  render();
  var m = document.getElementById('mb-msg'), er = document.getElementById('mb-err');
  if (typeof window.setGlobalStatus === 'function') {
    if (m) window.setGlobalStatus('ok', m.textContent.trim());
    else if (er) window.setGlobalStatus('error', er.textContent.trim());
  }
  if (!rows.length) findIn.focus();

  // Terminal: Kartensitzung halten, solange die Seite offen ist (sonst endet sie nach 2 Minuten)
  if (data.device) {
    var cardEl = document.getElementById('mb-card');
    var lastPing = 0;
    var ping = function () {
      if (Date.now() - lastPing < 20000) return;
      lastPing = Date.now();
      fetch('/terminal/card/ping', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: '{}' })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(function (d) {
          if (!d || !cardEl) return;
          cardEl.textContent = d.active ? '· ' + T('Es bucht') + ': ' + d.name : '· ' + T('Keine Karte – bitte am Terminal die Karte vorhalten.');
        })
        .catch(function () { /* offline: Anzeige bleibt */ });
    };
    // nur nach Bedienung verlängern (wie terminal.js): eine verlassene Seite hält keine fremde Karte offen
    document.addEventListener('pointerdown', ping, true);
    document.addEventListener('keydown', ping, true);
  }

  window.pdhBook = {
    submit: function () { if (form.requestSubmit) form.requestSubmit(); else form.submit(); },
    cancel: cancel,
    focusFind: function () { findIn.focus(); },
    scan: function () { findIn.value = ''; findIn.focus(); },
    removeRow: function () { removeAt(active >= 0 ? active : rows.length - 1); }
  };
})();

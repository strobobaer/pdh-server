/* Material buchen (material_book.go, inventory_book.gohtml, 0.82.97): Positionsliste, Teilesuche
   und Scan, Bezug (Vorgang suchen), Warnung „Lagerort wird leer“, Buchen/Abbrechen (auch aus dem
   Menüband über window.pdhBook) und am Terminal das Halten der Kartensitzung. Die Positionen
   bleiben nach einem Fehler im Browser (sessionStorage) und werden nach dem Buchen geleert; ebenso
   die Notiz, denn der Server schickt nur ihren Anfang zurück (bookKeepText).
   Dieselbe Positionsliste trägt die Seite „Umbuchen“ (stock_transfer.go, inventory_transfer.gohtml,
   0.82.103): dort gelten „Von Lagerort“ und „Nach Lagerort“ für alle Zeilen (MOVE). */
(function () {
  'use strict';
  var root = document.getElementById('mb');
  if (!root) return;
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var data = {};
  try { data = JSON.parse(document.getElementById('mb-data').textContent || '{}') || {}; } catch (e) { data = {}; }
  var MOVE = data.mode === 'transfer';
  var KEY = MOVE ? 'pdh_transfer_rows' : 'pdh_book_rows';
  var PART = '/inventory/book/part?' + (MOVE ? 'art=transfer&' : ''); // Umbuchen: nur Orte mit Buchungsrecht
  var fromSel = document.getElementById('mb-from'), toSel = document.getElementById('mb-to'); // nur Umbuchen
  var storages = data.storages || [];
  var form = document.getElementById('mb-form');
  var tbody = document.querySelector('#mb-rows tbody');
  var rows = []; // {part:{id,number,name,unit,locs:[{id,path,qty}]}, loc, qty}
  var active = -1; // markierte Zeile (Entfernen)

  function art() { if (MOVE) return 'transfer'; var r = form.querySelector('input[name="art"]:checked'); return r ? r.value : 'out'; }
  function target() { var r = form.querySelector('input[name="target"]:checked'); return r ? r.value : 'record'; }
  function fmt(n) { return (Math.round(n * 1000) / 1000).toLocaleString(document.documentElement.lang || 'de'); }
  function num(s) { var v = parseFloat(String(s == null ? '' : s).replace(',', '.')); return isNaN(v) ? NaN : v; }
  function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function stockAt(part, loc) {
    var l = (part.locs || []).filter(function (x) { return x.id === loc; })[0];
    return l ? l.qty : 0;
  }
  function hasStockAt(part, loc) { return (part.locs || []).some(function (x) { return x.id === loc; }); }
  // Pfad eines Lagerplatzes (für einen gescannten Platz ohne Bestand)
  function locLabel(id) {
    var s = storages.filter(function (x) { return x.Value === id; })[0];
    return s ? s.Label : T('Gescannter Lagerplatz');
  }
  // Umbuchen: wo das Teil liegt, wenn es am Quellort keinen Bestand hat (oder keiner gewählt ist)
  function elsewhere(part) {
    var l = (part.locs || []).filter(function (x) { return x.path && x.id !== fromSel.value; })
      .map(function (x) { return x.path + ' (' + fmt(x.qty) + ')'; });
    return l.length ? T('Liegt an: %s').replace('%s', function () { return l.join(', '); }) : '';
  }
  function samePlace() { return MOVE && !!fromSel.value && fromSel.value === toSel.value; }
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
  var notes = form.querySelector('textarea[name="notes"]');
  function keepNotes(v) {
    try { if (v) sessionStorage.setItem(KEY + '_notes', v); else sessionStorage.removeItem(KEY + '_notes'); } catch (e) { /* privat: ohne Merken */ }
  }
  // gekürzte Notiz („Anfang…“) durch die gemerkte ersetzen, wenn es dieselbe ist
  function restoreNotes() {
    var full = '', got = notes.value;
    try { full = sessionStorage.getItem(KEY + '_notes') || ''; } catch (e) { full = ''; }
    if (/…$/.test(got) && full.indexOf(got.slice(0, -1)) === 0) notes.value = full;
  }
  var MAXQ = 1000000; // wie inventory.MaxQty – schützt vor Scannercodes im Mengenfeld
  function round3(v) { return Math.round(v * 1000) / 1000; } // wie der Server: 0,1 + 0,2 ist 0,3
  // Summe aller Zeilen mit demselben Teil am selben Lagerort (zwei Zeilen dürfen den Bestand nicht überziehen)
  function sumAt(r) {
    return round3(rows.reduce(function (s, x) { var q = num(x.qty); return s + (x.part.id === r.part.id && x.loc === r.loc && !isNaN(q) ? q : 0); }, 0));
  }
  function warnFor(r) {
    var have = round3(stockAt(r.part, r.loc)), q = num(r.qty), a = art();
    if (isNaN(q) || !isFinite(q) || q < 0 || q > MAXQ || (a !== 'correct' && q <= 0)) return { level: 'err', text: T('Bitte eine gültige Menge eingeben') };
    if (!r.loc) return { level: 'err', text: MOVE ? T('Bitte „Von Lagerort“ wählen') : T('Kein Bestand') };
    // wiederhergestellte Zeilen: erst nach frisch geladenem Bestand buchbar
    if (r.pending) return { level: 'err', text: T('Bestand wird geladen …') };
    if (r.stale) return { level: 'err', text: T('Bestand konnte nicht neu geladen werden') };
    if (a === 'out' || a === 'reserve' || MOVE) {
      // gescannter/gewählter Platz ohne Bestand: nicht still wechseln, sondern sperren
      if (!hasStockAt(r.part, r.loc)) return { level: 'err', text: r.scanned && !MOVE ? T('Am gescannten Lagerplatz ist kein Bestand.') : T('Kein Bestand') };
      var all = sumAt(r);
      if (all > have) return { level: 'err', text: T('nicht genug Bestand (vorhanden: %s)').replace('%s', fmt(have)) };
      if (MOVE && r.wantLoc && r.wantLoc !== r.loc) return { level: 'warn', text: T('Auf dem Etikett steht: %s').replace('%s', function () { return locLabel(r.wantLoc); }) };
      if (all === have) return { level: 'warn', text: T('Lagerort wird leer') };
    }
    if (a === 'correct' && q === 0) return { level: 'warn', text: T('Lagerort wird leer') };
    return null;
  }
  function markActive() {
    Array.prototype.forEach.call(tbody.rows, function (x, j) { x.classList.toggle('mb-on', j === active); });
  }
  // Spalte Lagerort einer Zeile (Material buchen)
  function locCell(r) {
    var tl = el('td');
    var sel = el('select', 'form-input');
    sel.name = 'pos_loc';
    sel.setAttribute('aria-label', T('Lagerort'));
    var opts = locOptions(r.part);
    // gewünschter Platz (Scan, Vorbelegung oder eigene Wahl) bleibt stehen, auch ohne Bestand –
    // gewechselt wird nur durch eine bewusste Auswahl im Feld
    if (r.wantLoc && !opts.some(function (o) { return o.id === r.wantLoc; })) opts.unshift({ id: r.wantLoc, path: locLabel(r.wantLoc), qty: 0, none: true });
    if (r.wantLoc) r.loc = r.wantLoc;
    if (!opts.length) { var o0 = el('option', null, T('Kein Bestand')); o0.value = ''; sel.appendChild(o0); r.loc = ''; }
    if (opts.length && !opts.some(function (o) { return o.id === r.loc; })) r.loc = opts[0].id;
    opts.forEach(function (o) {
      var op = el('option', null, o.path + (o.qty || o.none ? ' (' + fmt(o.qty) + ')' : ''));
      op.value = o.id;
      if (o.id === r.loc) op.selected = true;
      sel.appendChild(op);
    });
    sel.addEventListener('change', function () { r.loc = sel.value; r.wantLoc = sel.value; r.scanned = false; render(); });
    tl.appendChild(sel);
    return tl;
  }
  function render() {
    tbody.textContent = '';
    document.getElementById('mb-empty').hidden = rows.length > 0;
    document.getElementById('mb-qty-head').textContent = art() === 'correct' ? T('Gezählt') : T('Menge');
    rows.forEach(function (r, i) {
      var tr = el('tr');
      if (i === active) tr.className = 'mb-on';
      tr.addEventListener('focusin', function () { active = i; markActive(); });
      var td = el('td', 'mb-part');
      td.appendChild(el('b', null, r.part.number));
      td.appendChild(el('span', null, ' ' + r.part.name));
      var hid = el('input');
      hid.type = 'hidden'; hid.name = 'pos_part'; hid.value = r.part.id;
      td.appendChild(hid);
      tr.appendChild(td);
      if (MOVE) {
        r.loc = fromSel.value;
        var away = hasStockAt(r.part, r.loc) ? '' : elsewhere(r.part);
        if (away) td.appendChild(el('small', 'mb-away', away));
      } else tr.appendChild(locCell(r));
      tr.appendChild(el('td', 'mb-num', MOVE && !r.loc ? '–' : fmt(stockAt(r.part, r.loc)) + ' ' + (r.part.unit || '')));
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
  // neue Zeile; der Fokus bleibt im Suchfeld (bereit für den nächsten Scan), die Menge per Klick/Tab
  function newRow(p, loc) { return { part: p, loc: loc || '', wantLoc: loc || '', scanned: !!loc, qty: '1' }; }
  // Ein verspäteter Scan-Treffer, während jemand in einer Position arbeitet (Menge, Lagerort):
  // die Zeile kommt in die Liste, neu gezeichnet wird erst, wenn der Fokus die Positionen
  // verlässt (oder spätestens beim Absenden) – sonst schlösse sich ein offenes Auswahlfeld.
  var drawLater = false;
  function addPart(p, loc, late) {
    if (sending) return; // geprüft und unterwegs: nichts kommt mehr dazu
    var ae = document.activeElement;
    if (data.max && rows.length >= data.max) {
      if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('warn', T('Höchstens %s Positionen').replace('%s', data.max));
      return;
    }
    // Umbuchen: das Etikett setzt den Quellort, solange keiner gewählt ist
    var setFrom = MOVE && loc && !fromSel.value && Array.prototype.some.call(fromSel.options, function (o) { return o.value === loc; });
    if (setFrom) { fromSel.value = loc; showPlaces(); }
    rows.push(newRow(p, loc));
    if (late && ae && tbody.contains(ae)) {
      drawLater = true;
      save();
      if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('ok', T('Gescannt') + ': ' + (p.number || p.name || ''));
      return;
    }
    active = rows.length - 1;
    render();
    if (!late || !ae || ae === document.body || ae === findIn) findIn.focus();
  }
  function flushDraw() {
    if (!drawLater) return;
    drawLater = false;
    render();
  }
  tbody.addEventListener('focusout', function () {
    setTimeout(function () { if (!tbody.contains(document.activeElement)) flushDraw(); }, 0);
  });
  function removeAt(i) {
    if (sending || i < 0 || i >= rows.length) return;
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
  // Jede Suche bekommt eine laufende Nummer; nur die Antwort der jüngsten Suche zählt, und nur,
  // solange die Eingabe noch dieselbe ist (sonst fügt ein verspäteter Scan-Treffer nichts mehr ein).
  function latest() {
    var s = { seq: 0, ctl: null };
    s.next = function () {
      s.seq++;
      if (s.ctl) { try { s.ctl.abort(); } catch (e) { /* egal */ } }
      s.ctl = typeof AbortController === 'function' ? new AbortController() : null;
      return { seq: s.seq, signal: s.ctl ? s.ctl.signal : undefined };
    };
    s.stop = function () { s.next(); };
    return s;
  }
  function getJSON(url, signal) {
    return fetch(url, { credentials: 'same-origin', signal: signal })
      .then(function (r) { return r.ok ? r.json() : Promise.reject(new Error('HTTP ' + r.status)); });
  }
  var findReq = latest();
  function showHits(list) {
    findHits.textContent = '';
    if (!list.length) { findHits.appendChild(el('div', 'mb-none', T('Keine Treffer'))); return; }
    list.forEach(function (p) {
      var b = el('button', 'mb-hit');
      b.type = 'button';
      b.appendChild(el('b', null, p.number));
      b.appendChild(el('span', null, ' ' + p.name));
      var total = (p.locs || []).reduce(function (s, l) { return s + l.qty; }, 0);
      b.appendChild(el('small', null, fmt(total) + ' ' + (p.unit || '')));
      b.addEventListener('click', function () { findReq.stop(); findHits.textContent = ''; findIn.value = ''; addPart(p, p.loc); });
      findHits.appendChild(b);
    });
  }
  // Scan (Enter): eigene Anfrage, die keine spätere Eingabe abbricht – jeder gescannte Artikel
  // kommt in die Liste, auch wenn sofort der nächste Scan folgt. Das Feld ist sofort wieder frei.
  var scansOpen = 0, scanSeq = 0;
  function scan(value) {
    if (sending) return;
    findReq.stop();
    findIn.value = '';
    findHits.textContent = '';
    var mine = ++scanSeq;
    scansOpen++;
    // Zeitgrenze: ein hängender Scan blockiert das Buchen höchstens 10 s
    var ctl = typeof AbortController === 'function' ? new AbortController() : null;
    var done = false;
    var finish = function () { if (!done) { done = true; scansOpen--; } };
    // auch ohne AbortController: nach 10 s gilt der Scan als beendet (eine spätere Antwort fügt nichts mehr ein)
    var tmo = setTimeout(function () {
      if (ctl) ctl.abort();
      if (!done && typeof window.setGlobalStatus === 'function') window.setGlobalStatus('warn', T('Die Suche ist fehlgeschlagen.') + ' (' + value + ')');
      finish();
    }, 10000);
    getJSON(PART + 'code=' + encodeURIComponent(value), ctl ? ctl.signal : undefined)
      .then(function (d) {
        var list = (d && d.results) || [];
        if (done) return; // Zeitgrenze überschritten
        if (list.length === 1) { addPart(list[0], list[0].loc, true); return; }
        // Trefferliste nur für den jüngsten Scan und nur, wenn nichts Neues getippt wurde
        if (mine === scanSeq && findIn.value.trim() === '') showHits(list);
      })
      .catch(function () {
        if (mine === scanSeq && findIn.value.trim() === '') { findHits.textContent = ''; findHits.appendChild(el('div', 'mb-none', T('Die Suche ist fehlgeschlagen.'))); }
      })
      .then(function () { clearTimeout(tmo); finish(); });
  }
  function search(param, value, addExact) {
    if (addExact) { scan(value); return; }
    var my = findReq.next();
    getJSON(PART + param + '=' + encodeURIComponent(value), my.signal)
      .then(function (d) {
        if (my.seq !== findReq.seq || findIn.value.trim() !== value) return; // veraltet
        showHits((d && d.results) || []);
      })
      .catch(function (e) {
        if (my.seq !== findReq.seq || (e && e.name === 'AbortError')) return;
        findHits.textContent = ''; findHits.appendChild(el('div', 'mb-none', T('Die Suche ist fehlgeschlagen.')));
      });
  }
  findIn.addEventListener('input', function () {
    clearTimeout(timer);
    findReq.stop(); // geänderte Eingabe: laufende Suche gilt nicht mehr
    scanSeq++; // auch Mehrfachtreffer eines noch laufenden Scans gelten nicht mehr
    findHits.textContent = ''; // alte Treffer nicht mehr wählbar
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

  // Bezug: Vorgang suchen (nur Material buchen)
  var refIn = document.getElementById('mb-ref-q');
  var refHits = document.getElementById('mb-ref-hits');
  var refHidden = document.getElementById('mb-ref');
  var refLabel = document.getElementById('mb-ref-label');
  var rtimer = null;
  var refReq = latest();
  function setRef(value, label) {
    refReq.stop();
    refHidden.value = value;
    refLabel.querySelector('span').textContent = label;
    refLabel.hidden = !value;
    refHits.textContent = '';
    refIn.value = '';
  }
  if (refIn) refIn.addEventListener('keydown', function (e) { if (e.key === 'Enter') e.preventDefault(); });
  if (refIn) refIn.addEventListener('input', function () {
    clearTimeout(rtimer);
    refReq.stop();
    refHits.textContent = ''; // alte Treffer nicht mehr wählbar
    var v = refIn.value.trim();
    rtimer = setTimeout(function () {
      var a = art(), my = refReq.next();
      getJSON('/inventory/booking/refs?q=' + encodeURIComponent(v) + '&art=' + encodeURIComponent(a), my.signal)
        .then(function (d) {
          if (my.seq !== refReq.seq || refIn.value.trim() !== v || art() !== a) return; // veraltet
          refHits.textContent = '';
          var list = (d && d.results) || [];
          if (!list.length) { refHits.appendChild(el('div', 'mb-none', T('Keine Treffer'))); return; }
          list.forEach(function (x) {
            var b = el('button', 'mb-hit');
            b.type = 'button';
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
    if (b.getAttribute('data-mb') === 'resend') resend();
    if (b.getAttribute('data-mb') === 'fresh') fresh();
  });
  form.addEventListener('change', function (e) {
    if (e.target.name === 'art') { refReq.stop(); refHits.textContent = ''; } // Vorgänge hängen an der Art
    if (e.target.name === 'art' || e.target.name === 'target') { showSections(); render(); }
    if (MOVE && (e.target === fromSel || e.target === toSel)) { showPlaces(); render(); }
  });

  // Umbuchen: Hinweis, wenn Von und Nach gleich sind
  function showPlaces() {
    var same = samePlace();
    document.getElementById('mb-same').hidden = !same;
    toSel.setAttribute('aria-invalid', same ? 'true' : 'false');
  }
  // sending: geprüft, die Frage nach der Anmeldung läuft oder abgesendet (Eingaben gesperrt); sent: abgesendet;
  // unclear: abgesendet, aber die Seite steht noch – Eingaben bleiben gesperrt, nur die Wege in #mb-unsure
  var sending = false, sent = false, cancelled = false, unclear = false;
  var unsureBox = document.getElementById('mb-unsure');
  // Bildschirmschoner: Positionen, ein laufender Scan, eine laufende oder „unklare“ Buchung sperren statt abzumelden
  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () {
    return !cancelled && (rows.length > 0 || sending || sent || unclear || scansOpen > 0);
  });
  function cancel() { // auch aus dem Menüband, also auch in der Wartezeit
    if (sent) return; // der Server bucht schon – „verworfen“ wäre falsch
    if (rows.length && !window.confirm(T('Eingaben verwerfen?'))) return;
    cancelled = true;
    rows = [];
    try { sessionStorage.removeItem(KEY); } catch (e) { /* egal */ }
    keepNotes('');
    location.href = data.back || '/inventory';
  }
  // obstacle: Grund, jetzt nicht zu senden ('' = keiner). Ohne Anmeldung, ohne Netz und während Wartung oder
  // Neustart wäre die Seite nach dem Absenden weg und die Eingaben mit ihr. Nur wenn in 8 s gar keine Antwort
  // kommt, hält das nichts auf – dann entscheidet der Server. Ist der Status da, gilt er, auch wenn der Text
  // stockt; den Text lesen wir höchstens 3 s.
  function obstacle() {
    var lost = T('Keine Verbindung zum Server. Deine Eingaben stehen noch da.');
    var ctl = typeof AbortController === 'function' ? new AbortController() : null, tmo = null;
    var ask = fetch(PART, { credentials: 'same-origin', pdhQuiet: true, signal: ctl ? ctl.signal : undefined }).then(function (r) {
      clearTimeout(tmo); // eine Antwort ist da: ab jetzt entscheidet ihr Status
      if (r.redirected || r.status === 401) return T('Die Anmeldung ist abgelaufen. Bitte neu anmelden.');
      if (!(r.status >= 502 && r.status <= 504)) return '';
      var cut = null;
      var text = r.text().then(function (t) {
        return typeof window.pdhErrText === 'function' && window.pdhErrText(r.status, r.headers.get('Content-Type'), t) || lost;
      }, function () { return lost; });
      var stop = new Promise(function (ok) { cut = setTimeout(function () { ok(lost); if (ctl) ctl.abort(); }, 3000); });
      return Promise.race([text, stop]).then(function (why) { clearTimeout(cut); return why; });
    }).catch(function () { return lost; });
    var late = new Promise(function (ok) { tmo = setTimeout(function () { ok(''); if (ctl) ctl.abort(); }, 8000); });
    // auch nach einem frühen Netzfehler: die Zeitgrenze darf später nichts mehr abbrechen
    return Promise.race([ask, late]).then(function (why) { clearTimeout(tmo); return why; });
  }
  // hold: Seite sperren, damit genau das hinausgeht, was geprüft ist; nach einem Hindernis wieder frei
  var focusBack = null;
  function hold(on) {
    if (on) focusBack = document.activeElement;
    sending = on;
    root.inert = on;
    form.inert = false; // nur bei unklarem Ausgang allein gesperrt (unsure)
    document.getElementById('mb-submit').disabled = on;
    if (!on && focusBack && root.contains(focusBack)) focusBack.focus();
  }
  var maybe = T('Die Buchung wurde vielleicht schon ausgeführt – bitte in den Lagerbewegungen prüfen.');
  function say(kind, msg, why) {
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg, 0, why);
    else window.alert(why || msg);
  }
  form.addEventListener('submit', function (e) {
    e.preventDefault(); // abgesendet wird unten, wenn die Anmeldung noch gilt
    if (unclear) { say('warn', maybe); return; } // nur über „Unverändert erneut senden“ oder „Neue Buchung beginnen“
    flushDraw(); // zurückgestellte Scan-Zeilen ins Formular, bevor es gesendet wird
    var msg = '';
    if (scansOpen > 0) msg = T('Ein Scan wird noch verarbeitet. Bitte kurz warten.');
    else if (MOVE && (!fromSel.value || !toSel.value)) msg = T('Bitte „Von Lagerort“ und „Nach Lagerort“ wählen');
    else if (samePlace()) msg = document.getElementById('mb-same').textContent;
    else if (!rows.length) msg = T('Bitte mindestens ein Teil hinzufügen');
    else if (rows.some(function (r) { var x = warnFor(r); return x && x.level === 'err'; })) msg = T('Bitte die markierten Positionen prüfen');
    else if (['out', 'reserve', 'return'].indexOf(art()) >= 0 && target() === 'record' && !refHidden.value) msg = T('Bitte den Vorgang oder die Anlage wählen');
    if (msg || sending) {
      if (msg) {
        if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('warn', msg);
        else window.alert(msg);
      }
      return;
    }
    keepNotes(notes.value.trim());
    go();
  });
  // go: sperren, nach der Anmeldung fragen, dann genau das Geprüfte absenden. Jeder Versuch hat eine Nummer:
  // Ist er inzwischen überholt (die Seite wurde wieder unklar, unsure), sendet sein Rückruf nie.
  var attempt = 0;
  function go() {
    var my = ++attempt;
    hold(true);
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('busy', T('Buche …'));
    obstacle().then(function (why) {
      if (cancelled || my !== attempt || unclear) return;
      if (!why) {
        sent = true;
        form.submit();
        stuck = setTimeout(unsure, 20000); // noch da: abgebrochene Navigation oder sehr lange Buchung
        return;
      }
      if (sent) unsure(); // erneutes Senden aufgehalten: der erste Versuch bleibt unklar
      else hold(false);
      say('error', T('Nicht ausgeführt'), why);
    });
  }
  // unsure: gesendet, aber die Seite steht noch (oder kommt aus dem Speicher des Browsers zurück). Die Eingaben
  // bleiben gesperrt: Geänderte Daten mit derselben Einmal-Kennung nähme der Server als Wiederholung der ersten
  // Buchung, die Änderung ginge still verloren. Es gibt nur „Unverändert erneut senden“ (dieselbe Kennung, also
  // nie doppelt), die Lagerbewegungen und „Neue Buchung beginnen“ (verwirft die erste Buchung am Server, fresh).
  var stuck = null;
  function unsure() {
    clearTimeout(stuck);
    if (!sent) return;
    attempt++; // ein laufendes erneutes Senden ist damit überholt
    unclear = true;
    root.inert = false;
    form.inert = true;
    if (unsureBox) unsureBox.hidden = false;
    say('warn', maybe);
    var b = unsureBox && unsureBox.querySelector('[data-mb="resend"]');
    if (b) b.focus();
    checkOnce();
  }
  // Stand der Einmal-Kennung („schon gebucht?“ und „verwerfen“). Jede Anfrage hat eine Nummer; die Antwort einer
  // älteren gilt nicht mehr, wenn schon eine neuere da ist. Endgültig sind „gebucht“ (done) und „verworfen“
  // (closed): Sie werden nie durch „bis jetzt nicht gebucht“ (open) ersetzt, auch wenn das später ankommt.
  // Antworten zu einer früheren Kennung (vor dem Verwerfen) zählen nicht.
  var onceIn = form.querySelector('input[name="once"]'), stateBox = document.getElementById('mb-unsure-state');
  var askN = 0, seenN = 0, final = '', closing = false;
  function take(my, forOnce, s) {
    if (!onceIn || forOnce !== onceIn.value) return '';
    if (s === 'done' || s === 'closed') {
      if (!final) final = s;
      seenN = Math.max(seenN, my);
      return final;
    }
    if (final || my < seenN) return '';
    seenN = my;
    return s === 'open' ? 'open' : 'unknown';
  }
  function showState(s) {
    if (!stateBox || !s) return;
    var text = { done: T('Bereits gebucht'), closed: T('Verworfen – wird nicht mehr gebucht'), open: T('Bis jetzt nicht gebucht') }[s] || '';
    stateBox.textContent = text;
    stateBox.hidden = !unclear || !text;
  }
  // checkOnce: Ist die Buchung mit dieser Einmal-Kennung schon gebucht? Nur die eigene, nur als Hinweis –
  // „bis jetzt nicht gebucht“ heißt nicht, dass sie nicht noch kommt. Verbindlich ist erst „verwerfen“.
  function checkOnce() {
    if (!onceIn || !unclear) return;
    var my = ++askN, forOnce = onceIn.value;
    fetch('/inventory/book/once?' + (MOVE ? 'art=transfer&' : '') + 'once=' + encodeURIComponent(forOnce), { credentials: 'same-origin', pdhQuiet: true })
      .then(function (r) { return r.ok ? r.json() : null; })
      .catch(function () { return null; })
      .then(function (d) { showState(take(my, forOnce, d && d.state)); });
  }
  function resend() {
    if (!unclear || closing) return;
    unclear = false;
    if (unsureBox) unsureBox.hidden = true;
    if (stateBox) stateBox.hidden = true; // der Stand gilt für den vorigen Versuch
    go();
  }
  // busyFresh: während das Verwerfen läuft, sind beide Wege grau (kein zweites Verwerfen, kein erneutes Senden)
  function busyFresh(on) {
    closing = on;
    ['fresh', 'resend'].forEach(function (k) {
      var b = unsureBox && unsureBox.querySelector('[data-mb="' + k + '"]');
      if (b) b.disabled = on;
    });
  }
  // fresh: „Neue Buchung beginnen“. Ist die erste Buchung gebucht, lädt die Seite neu (neue Kennung). Sonst fragt
  // sie nach und lässt den Server die erste Buchung verbindlich verwerfen: Läuft sie dort noch, wartet er ihr Ende
  // ab. Nur bei „verworfen“ gibt es eine neue Kennung und die Eingaben werden wieder frei – die erste Buchung kann
  // dann nie mehr ausgeführt werden. „Gebucht“ zeigt den Stand; ohne Entscheidung bleibt alles gesperrt.
  function fresh() {
    if (!unclear || closing) return;
    if (final === 'done') {
      try { sessionStorage.removeItem(KEY); } catch (e) { /* egal */ }
      keepNotes('');
      location.reload(); // gebucht: neue Seite, neue Einmal-Kennung
      return;
    }
    if (!window.confirm(T('Die erste Buchung wird verworfen, falls sie noch nicht ausgeführt ist. Danach kannst du die Eingaben ändern und neu buchen.'))) return;
    busyFresh(true);
    var my = ++askN, forOnce = onceIn.value;
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('busy', T('Verwerfe die erste Buchung …'));
    fetch('/inventory/book/once/close', { method: 'POST', credentials: 'same-origin', pdhQuiet: true,
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: 'once=' + encodeURIComponent(forOnce) + (MOVE ? '&art=transfer' : '') })
      .then(function (r) { return r.ok ? r.json() : null; })
      .catch(function () { return null; })
      .then(function (d) {
        busyFresh(false);
        var got = d && d.state;
        if (got === 'closed' && !d.once) got = 'unknown'; // ohne neue Kennung lässt sich nicht weiterbuchen
        var s = take(my, forOnce, got);
        if (s === 'closed' && got === 'closed') { restart(d.once); return; }
        showState(s);
        if (final === 'done') say('warn', T('Die Buchung ist schon ausgeführt. „Neue Buchung beginnen“ lädt die Seite neu.'));
        else say('error', T('Nicht ausgeführt'), T('Die erste Buchung ließ sich nicht sicher verwerfen. Bitte gleich noch einmal versuchen.'));
      });
  }
  // restart: Die erste Buchung ist verbindlich verworfen. Neue Kennung, die Eingaben bleiben stehen und sind wieder
  // frei. Eine noch laufende Navigation der ersten Buchung wird abgebrochen – ihre Antwort (verworfen) ersetzte
  // sonst später die Seite samt den neuen Eingaben. Auch die `_once`-Kennung der allgemeinen Doppel-Absende-Sperre
  // (request_once.gohtml) wird verworfen: Sie steht im action-Attribut und gälte beim nächsten form.submit() als
  // schon verbraucht – die neue Buchung würde dann nicht ausgeführt, sondern nur weitergeleitet.
  function restart(id) {
    if (typeof window.stop === 'function') window.stop();
    onceIn.value = id;
    delete form.dataset.once;
    try {
      var act = form.getAttribute('action');
      if (act && /[?&]_once=/.test(act)) {
        var u = new URL(act, location.href || 'http://localhost/');
        u.searchParams.delete('_once');
        form.setAttribute('action', u.pathname + u.search + u.hash);
      }
    } catch (e) { /* Adresse nicht lesbar: dann bleibt sie, wie sie ist */ }
    clearTimeout(stuck);
    attempt++;
    unclear = false;
    sent = false;
    final = '';
    seenN = askN; // alles, was noch unterwegs ist, gilt der alten Kennung
    if (unsureBox) unsureBox.hidden = true;
    if (stateBox) stateBox.hidden = true;
    form.inert = false;
    hold(false);
    say('ok', T('Die erste Buchung ist verworfen und wird nicht mehr ausgeführt. Du kannst die Eingaben ändern und neu buchen.'));
  }
  window.addEventListener('pageshow', function (e) {
    if (!e.persisted) return;
    if (sent) unsure();
    else if (cancelled) location.reload(); // verworfen und nichts gesendet: frisch laden
  });

  // Start: nach einem Erfolg Liste leeren, sonst gemerkte Positionen zurückholen, dann Vorbelegung
  if (data.restore) { // nur nach einer abgelehnten Buchung: die Eingaben kommen zurück
    try { rows = JSON.parse(sessionStorage.getItem(KEY) || '[]') || []; } catch (e) { rows = []; }
    rows = rows.filter(function (r) { return r && r.part && r.part.id; });
    restoreNotes();
  } else {
    try { sessionStorage.removeItem(KEY); } catch (e) { /* egal */ }
    keepNotes('');
  }
  // gemerkte Zeilen tragen den Bestand von damals: Teiledaten (Lagerorte, Bestand) frisch holen
  function refreshRows() {
    var keep = rows.slice(), byID = {};
    if (!keep.length) return;
    keep.forEach(function (r) { r.pending = true; });
    keep.forEach(function (r) {
      var id = r.part.id;
      if (!byID[id]) {
        byID[id] = getJSON(PART + 'id=' + encodeURIComponent(id))
          .then(function (d) {
            var list = (d && d.results) || [];
            return list.length === 1 && list[0].id === id ? list[0] : null;
          })
          .catch(function () { return null; });
      }
    });
    Promise.all(keep.map(function (r) { return byID[r.part.id]; })).then(function (parts) {
      keep.forEach(function (r, i) {
        r.pending = false;
        if (parts[i]) { r.part = parts[i]; r.stale = false; } else r.stale = true;
      });
      // Fokus im Mengenfeld bei der Neuzeichnung erhalten
      var ae = document.activeElement, qi = -1;
      if (ae && ae.classList && ae.classList.contains('mb-qty')) qi = Array.prototype.indexOf.call(tbody.querySelectorAll('.mb-qty'), ae);
      render();
      if (qi >= 0) { var q = tbody.querySelectorAll('.mb-qty')[qi]; if (q) q.focus(); }
    });
  }
  if (data.restore) refreshRows();
  (data.prefill || []).forEach(function (p) {
    if (!rows.some(function (r) { return r.part.id === p.id; })) rows.push(newRow(p, p.loc));
  });
  showSections();
  if (MOVE) showPlaces();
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
    // ohne requestSubmit über einen Klick auf den Buchen-Knopf, damit Prüfung und flushDraw laufen
    submit: function () { if (form.requestSubmit) form.requestSubmit(); else document.getElementById('mb-submit').click(); },
    cancel: cancel,
    focusFind: function () { findIn.focus(); },
    scan: function () { findIn.value = ''; findIn.focus(); },
    removeRow: function () { removeAt(active >= 0 ? active : rows.length - 1); }
  };
})();

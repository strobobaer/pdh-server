/* Zählliste der Inventur (stock_stocktake.go, inventory_stocktake_count.gohtml, 0.82.103).
   Gesendet werden nur geänderte Zeilen mit dem Teil und der Menge, die hier zu sehen sind (data-part,
   data-seen). Jede Antwort bringt die ganze Liste (Vorlage „st-list“): apply() übernimmt, was andere
   inzwischen gezählt haben, und lässt eigene, noch nicht gespeicherte Eingaben stehen. data-ist ist
   der gespeicherte Stand; data-seen folgt ihm an einer offenen Eingabe erst mit „Zählliste neu laden“ –
   sonst überschriebe das nächste Speichern einen Wert, den niemand gesehen hat. Scannen springt auf
   die Zeile am Lagerort oder bietet an, das Teil dort zu ergänzen. Knöpfe und Menüband rufen
   window.pdhStocktake auf. */
(function () {
  'use strict';
  var root = document.getElementById('st'), list = document.getElementById('st-list');
  if (!root || !list || !root.dataset.open) return; // Übersicht oder nicht mehr offen: nur lesen
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var URL0 = '/inventory/stocktake/' + root.dataset.id;
  var MAXQ = 1000000; // wie inventory.MaxQty – schützt vor Scannercodes im Mengenfeld
  var $ = function (id) { return document.getElementById(id); };
  var placeSel = $('st-place'), openOnly = $('st-open-only'), findIn = $('st-find'), hits = $('st-hits');
  var errBox = $('st-error'), saveBtn = $('st-save'), bookBtn = $('st-book');

  function all(sel, el) { return Array.prototype.slice.call((el || list).querySelectorAll(sel)); }
  function rows() { return all('tr.st-row'); }
  function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function fill(s) { // „%d von %d“, „%s“: der Reihe nach einsetzen
    var a = arguments, i = 1;
    return s.replace(/%[ds]/g, function () { return a[i++]; });
  }
  function round3(v) { return Math.round(v * 1000) / 1000; }
  function fmt(v) { return String(round3(v)).replace('.', ','); }
  // parse: null = leer, NaN = keine gültige Menge
  function parse(s) {
    s = String(s == null ? '' : s).trim();
    if (s === '') return null;
    if (!/^\d+([.,]\d+)?$/.test(s)) return NaN;
    var v = round3(parseFloat(s.replace(',', '.')));
    return v > MAXQ ? NaN : v;
  }
  // soll: gerechneter Bestand, auch negativ (Abschlüsse buchen ins Minus) – Eingaben bleiben ohne Minus
  function soll(tr) { return parseFloat(tr.dataset.soll.replace(',', '.')); }
  function inp(tr) { return tr.querySelector('.st-qty'); }
  // Zeilen über die Kennung merken, nie das Element: apply() ersetzt es, wenn das Teil wechselt
  function rowByID(id) { return rows().filter(function (tr) { return tr.dataset.id === id; })[0]; }
  function group(tr) { return tr.closest('tbody'); }
  function say(kind, msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg); }
  function partLabel(p) { return (p.number + ' ' + p.name).trim(); } // Teil einer anderen Abteilung: ohne Nummer
  function partText(tr) { return tr.dataset.part ? partLabel({ number: tr.dataset.num, name: tr.dataset.name }) : T('kein Teil'); }

  // Stand einer Zeile: v = Eingabe, dirty = noch nicht gespeichert, err = so nicht speicherbar
  function stateOf(tr) {
    var v = parse(inp(tr).value), s = parse(tr.dataset.ist), err = '';
    if (v !== v) err = T('Bitte eine gültige Menge eingeben');
    else if (v === null && s !== null) err = T('Bitte eine Menge eingeben (0 = nichts da)');
    return { v: v, dirty: v !== s, err: err };
  }
  function noPart(tr, v) { return !tr.dataset.part && v > 0; }
  function paint(tr) {
    var x = stateOf(tr), d = tr.querySelector('.st-diff'), w = tr.querySelector('.mb-w'), ok = typeof x.v === 'number' && x.v === x.v;
    var diff = ok ? round3(x.v - soll(tr)) : null;
    d.textContent = diff === null ? '' : diff > 0 ? '+' + fmt(diff) : diff < 0 ? '−' + fmt(-diff) : '0';
    d.className = 'mb-num st-diff' + (diff === null ? '' : diff > 0 ? ' warn' : diff < 0 ? ' err' : ' ok');
    var text = x.err, level = 'err';
    if (!text && noPart(tr, x.v)) text = T('Menge ohne Ersatzteil – bitte ein Teil zuordnen oder 0 eintragen');
    if (!text && tr.dataset.note) { text = tr.dataset.note; level = 'warn'; }
    w.textContent = text;
    w.className = 'mb-w' + (text ? ' ' + level : '');
    tr.classList.toggle('st-dirty', x.dirty);
    inp(tr).setAttribute('aria-invalid', text && level === 'err' ? 'true' : 'false');
  }
  function dirtyRows() { return rows().filter(function (tr) { return stateOf(tr).dirty; }); }
  function summary() {
    var rs = rows(), n = dirtyRows().length;
    $('st-progress').textContent = fill(T('%d von %d gezählt'), rs.filter(function (tr) { return tr.dataset.ist !== ''; }).length, rs.length);
    saveBtn.querySelector('span').textContent = T('Speichern') + (n ? ' (' + n + ')' : '');
    $('st-unsaved').hidden = !n;
  }

  // ── Auswahl: Lagerort und „nur noch nicht gezählte“ ──
  function filter() {
    all('tbody.st-group').forEach(function (g) {
      var shown = 0;
      all('tr.st-row', g).forEach(function (tr) {
        tr.hidden = openOnly.checked && tr.dataset.ist !== '' && !stateOf(tr).dirty;
        if (!tr.hidden) shown++;
      });
      g.hidden = !!(placeSel.value && placeSel.value !== g.dataset.node) || !shown;
    });
    $('st-none').hidden = all('tbody.st-group').some(function (g) { return !g.hidden; });
  }
  var scanned = null; // Zeile, auf die ein Scan gesprungen ist: Enter führt zurück ins Scanfeld
  function jump(tr, byScan) {
    group(tr).hidden = tr.hidden = false;
    all('tr.st-on').forEach(function (x) { x.classList.remove('st-on'); });
    tr.classList.add('st-on');
    tr.scrollIntoView({ block: 'center' });
    inp(tr).focus();
    inp(tr).select();
    scanned = byScan ? tr : null;
  }

  // ── Server ──
  // busy: eine Anfrage läuft (höchstens eine zugleich); locked: es wird gebucht oder abgebrochen,
  // die Seite nimmt nichts an; booking: „Buchen“ ist unterwegs (speichern, fragen, buchen)
  var busy = false, leaving = false, locked = false, booking = false, waiters = [], focusBack = null;
  // Bildschirmschoner: nicht gespeicherte Zählungen, eine laufende Anfrage oder Buchung sperren statt abzumelden
  // (die Zählfelder selbst tragen data-saver-ignore – nach dem Speichern weichen sie vom geladenen Stand ab)
  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () { return busy || locked || booking || dirtyRows().length > 0; });
  // idle: wenn keine Anfrage mehr läuft und ihre Antwort übernommen ist (jede Funktion höchstens einmal)
  function idle(fn) { if (!busy) fn(); else if (waiters.indexOf(fn) < 0) waiters.push(fn); }
  function lock(on) {
    if (locked === on) return;
    locked = on;
    if (on) focusBack = document.activeElement;
    root.inert = on;
    if (!on && focusBack && root.contains(focusBack)) focusBack.focus();
  }
  // call: eine Anfrage mit Zeitlimit. e.unsure: Es kam keine Antwort des PDH – offen, ob der Auftrag
  // ausgeführt wurde.
  function call(path, body) {
    if (busy) return Promise.reject({ busy: true });
    busy = true;
    root.setAttribute('aria-busy', 'true');
    var opt = { credentials: 'same-origin', pdhQuiet: true, cache: 'no-store' };
    if (body) { opt.method = 'POST'; opt.headers = { 'Content-Type': 'application/json' }; opt.body = JSON.stringify(body); }
    var ctl = typeof AbortController === 'function' ? new AbortController() : null, tmo = null, sec = path === '/book' ? 120 : 30;
    if (ctl) opt.signal = ctl.signal;
    var limit = new Promise(function (ok, no) {
      tmo = setTimeout(function () {
        no({ unsure: true, error: fill(T('Der Server antwortet nicht (%d Sekunden gewartet). Deine Eingaben stehen noch da.'), sec) });
        if (ctl) ctl.abort();
      }, sec * 1000);
    });
    function end() { clearTimeout(tmo); done(); }
    return Promise.race([limit, fetch(URL0 + path, opt).then(function (r) {
      if (r.redirected && /\/(login|global)(\/|\?|$)/.test(r.url)) throw { error: T('Bitte neu anmelden') };
      return r.text().then(function (t) {
        var d = null;
        try { d = JSON.parse(t); } catch (e) { d = null; }
        if (!r.ok && d && d.error) throw d;
        // Klartext kommt vom PDH (Rechte, Wartung, Spiegel), eine HTML-Seite von einem Rechner davor
        if (!r.ok && !d && t.trim() && !/^\s*</.test(t) && !/html/.test(r.headers.get('Content-Type') || '')) throw { error: t.trim().slice(0, 200) };
        if (!r.ok || !d) throw { unsure: true, error: fill(T('Der Server hat unerwartet geantwortet (HTTP %d). Deine Eingaben stehen noch da.'), r.status) };
        return d;
      });
    }).catch(function (e) { throw e && e.error ? e : { unsure: true, error: T('Keine Verbindung zum Server. Deine Eingaben stehen noch da.') }; })])
      .then(function (d) { end(); return d; }, function (e) { end(); throw e; });
  }
  function done() {
    busy = false;
    root.removeAttribute('aria-busy');
    var w = waiters;
    waiters = [];
    setTimeout(function () { w.forEach(idle); }, 0); // erst übernimmt der Aufrufer die Antwort
  }
  function clearError() {
    errBox.hidden = true;
    all('tr.st-bad').forEach(function (x) { x.classList.remove('st-bad'); });
  }
  function box(kind, msg, e) {
    errBox.hidden = false;
    errBox.classList.toggle('err', kind === 'error');
    errBox.classList.toggle('warn', kind === 'warn');
    errBox.querySelector('span').textContent = msg;
    errBox.querySelector('[data-st="reload"]').hidden = !e.reload;
    errBox.querySelector('[data-st="reopen"]').hidden = !e.closed;
    say(kind, msg);
  }
  function fail(e) {
    if (e && e.busy) return;
    box('error', e && e.error || String(e && e.message || e), e);
    var tr = e.row ? rowByID(e.row) : null;
    if (tr) {
      tr.classList.add('st-bad');
      group(tr).hidden = tr.hidden = false;
      if (!e.reload) { inp(tr).focus(); return; }
    }
    errBox.scrollIntoView({ block: 'nearest' });
  }

  // apply: Antwort des Servers übernehmen. Gleiche Zeile mit gleichem Teil: Stand übernehmen, eigene
  // offene Eingabe behalten und eine inzwischen andere Menge daneben nennen. Steht dort jetzt ein
  // anderes Teil, zählt der Stand des Servers; die eigene Eingabe wird nie darauf übertragen, sondern
  // daneben genannt (lost: die erste solche Zeile, auf die noch nichts hingewiesen hat).
  // seen: die Person hat gerade bewusst neu geladen.
  var lost = null;
  function apply(d, seen) {
    var t = document.createElement('template'), byID = {};
    t.innerHTML = '<table>' + d.html + '</table>';
    rows().forEach(function (tr) { byID[tr.dataset.id] = tr; });
    all('tbody.st-group', t.content).forEach(function (ng) {
      var g = all('tbody.st-group').filter(function (x) { return x.dataset.node === ng.dataset.node; })[0];
      if (!g) return;
      var prev = g.querySelector('tr.st-head'), head = ng.querySelector('tr.st-head');
      if (prev && head) prev.innerHTML = head.innerHTML; // Summen des Lagerorts
      all('tr.st-row', ng).forEach(function (n) {
        var o = byID[n.dataset.id], x = o ? stateOf(o) : null;
        if (o && o.dataset.part === n.dataset.part) {
          var open = x.dirty && x.v !== parse(n.dataset.ist), meta = n.querySelector('.st-meta').textContent;
          o.dataset.ist = n.dataset.ist;
          o.querySelector('.st-meta').textContent = meta;
          o.querySelector('.st-res').textContent = n.querySelector('.st-res').textContent;
          [ '.st-value', '.st-hist' ].forEach(function (s) { // Wert und Verlauf der Zeile
            var a = o.querySelector(s), b = n.querySelector(s);
            if (a && b) { if (a.open) b.open = true; a.replaceWith(b); } else if (b) o.querySelector('.st-part').appendChild(b);
          });
          if (!open) { inp(o).value = inp(n).value; delete o.dataset.note; } // auch „4.25“ → „4,25“
          else if (seen && parse(n.dataset.ist) !== parse(o.dataset.seen)) o.dataset.note = fill(T('Hier steht inzwischen %s (%s). „Speichern“ ersetzt das durch deine Eingabe.'), n.dataset.ist, meta);
          if (!open || seen) o.dataset.seen = n.dataset.ist;
          n = o;
        } else if (o) {
          if (x.dirty && x.v !== null && x.v !== parse(n.dataset.ist)) {
            n.dataset.note = fill(T('Nicht übernommen: deine Eingabe %s galt für „%s“'), inp(o).value, partText(o));
            lost = lost || { row: n.dataset.id, note: n.dataset.note };
          }
          var focus = o.contains(document.activeElement);
          o.replaceWith(n);
          if (focus) inp(n).focus();
        } else {
          prev.after(n);
        }
        if (n.dataset.seen === undefined) n.dataset.seen = n.dataset.ist; // neue Zeile
        prev = n;
        paint(n);
      });
    });
    var at = assignTo ? rowByID(assignTo) : null;
    if (assignTo && (!at || at.dataset.part)) { // jemand hat den Platz inzwischen belegt
      setAssign(null);
      hits.textContent = '';
      hint(T('Die Zuordnung ist beendet: An diesem Platz steht inzwischen ein Teil.'));
    }
    var total = $('st-total'); // Werte der ganzen Inventur
    if (total && d.value !== undefined) { total.querySelector('span').textContent = d.value; total.hidden = !d.value; }
    setBook(d);
    summary();
    filter();
  }
  // take: Antwort auf etwas Gespeichertes. Ohne Zeilen (d.saved: Die Liste ließ sich nicht neu laden,
  // oder die Inventur ist inzwischen zu) gilt es trotzdem als gespeichert – der Aufrufer hat das an den
  // Zeilen schon vermerkt. Ergebnis false = die Liste ist alt, also nicht damit weitermachen.
  function take(d) {
    if (!d.saved) { apply(d); return true; }
    rows().forEach(paint);
    summary();
    filter();
    box('warn', d.note, { reload: !d.closed, closed: d.closed });
    errBox.scrollIntoView({ block: 'nearest' });
    return false;
  }
  function off(b) { return b && b.getAttribute('aria-disabled') === 'true' ? b.title : ''; }
  function gateBtn(b, ok, why) {
    if (ok) { b.removeAttribute('aria-disabled'); b.removeAttribute('title'); }
    else { b.setAttribute('aria-disabled', 'true'); b.title = why; }
  }
  function setConfirm(d) {
    var p = $('st-conf'), b = $('st-confirm');
    if (p && d.confirm !== undefined) { p.textContent = d.confirm; p.hidden = !d.confirm; }
    if (b && d.confirmMine !== undefined) b.hidden = !d.confirmMine;
  }
  function setBook(d) {
    var cancelBtn = $('st-cancel');
    var was = off(bookBtn) + '|' + off(cancelBtn), now = (d.book ? '' : d.why) + '|' + (d.cancel === false ? d.cancelWhy : '');
    if (cancelBtn && d.cancel !== undefined) gateBtn(cancelBtn, d.cancel, d.cancelWhy);
    setConfirm(d);
    if (d.book) { bookBtn.removeAttribute('aria-disabled'); bookBtn.removeAttribute('title'); }
    else { bookBtn.setAttribute('aria-disabled', 'true'); bookBtn.title = d.why; }
    $('st-why').textContent = d.why || '';
    $('st-why').hidden = !!d.book;
    // Gruppe „Aktion“ im Menüband: sie ändert sich nur mit „Buchen“ und „Abbrechen“ – sonst ginge dort der Fokus verloren
    var sel = '.ribbon-panel[data-ribbon-page] .ribbon-group', g = document.querySelector(sel);
    if (was === now || !g || !d.band) return;
    var i = all('button', g).indexOf(document.activeElement);
    g.outerHTML = d.band;
    if (i >= 0) { var b = all('button', document.querySelector(sel)); (b[i] || b[0]).focus(); }
  }

  // save: offene Eingaben speichern (ohne: Liste auffrischen). Ergebnis false = nicht gespeichert.
  // Läuft schon eine Anfrage, wartet höchstens ein Speichern – und läuft nur, wenn danach noch etwas
  // offen und nichts schiefgegangen ist: Die Meldung davor bleibt sonst stehen.
  var nextSave = null;
  function save() {
    if (locked) return Promise.resolve(false);
    if (busy) {
      nextSave = nextSave || new Promise(function (ok) {
        idle(function () { nextSave = null; ok(errBox.hidden && (!dirtyRows().length || save())); });
      });
      return nextSave;
    }
    var ds = dirtyRows(), bad = ds.filter(function (tr) { return stateOf(tr).err; })[0];
    if (bad) { say('warn', partText(bad) + ': ' + stateOf(bad).err); jump(bad); return Promise.resolve(false); }
    clearError();
    say('busy', ds.length ? T('Speichere …') : T('Zählliste wird geladen …'));
    var items = ds.map(function (tr) { return { id: tr.dataset.id, seen: tr.dataset.part, seen_qty: tr.dataset.seen, qty: String(stateOf(tr).v) }; });
    return (items.length ? call('/counts', { items: items }) : call('?zeilen=1')).then(function (d) {
      // angenommen: das ist jetzt der gesehene Stand, auch wenn inzwischen weitergetippt wurde
      ds.forEach(function (tr, i) { delete tr.dataset.note; tr.dataset.ist = tr.dataset.seen = fmt(parseFloat(items[i].qty)); });
      if (!take(d)) return false;
      say('ok', items.length ? fill(T('%d Zeile(n) gespeichert'), items.length) : T('Zählliste ist aktuell'));
      return true;
    }).catch(function (e) { fail(e); return false; });
  }
  // reload: nach „inzwischen geändert“ – die eigenen Eingaben bleiben stehen; wo jemand anderes
  // gezählt hat, steht dessen Wert daneben, und die erste solche Zeile wird gezeigt
  function reload() {
    if (locked) return;
    if (busy) { idle(reload); return; }
    clearError();
    say('busy', T('Zählliste wird geladen …'));
    call('?zeilen=1').then(function (d) {
      apply(d, true);
      var noted = rows().filter(function (tr) { return tr.dataset.note; });
      lost = null; // die Meldung hier nennt sie
      if (!noted.length) { say('ok', T('Zählliste ist aktuell')); return; }
      say('warn', fill(T('%d Zeile(n) bitte prüfen: Dort hat inzwischen jemand gezählt.'), noted.length));
      jump(noted[0]);
    }).catch(fail);
  }
  function leave(d) { leaving = true; location.href = d.url; } // die Seite bleibt gesperrt
  function unlock(e) { lock(false); fail(e); }
  // unsure: „Buchen“ blieb ohne Antwort – es kann gebucht sein. Die Liste bleibt gesperrt, bedienbar ist
  // nur die Meldung mit „Stand ansehen“ (lädt die Seite neu; gebucht heißt dort: nur lesen). Verloren
  // geht nichts, vor dem Buchen war alles gespeichert.
  function unsure() {
    root.inert = false;
    Array.prototype.forEach.call(root.children, function (c) { c.inert = c !== errBox; });
    leaving = true;
    fail({ closed: true, error: T('Der Server hat nicht geantwortet. Es ist offen, ob gebucht wurde. Bitte „Stand ansehen“.') });
    errBox.querySelector('[data-st="reopen"]').focus();
  }
  // gone: Hat ein Speichern eine eigene Eingabe verworfen (anderes Teil in der Zeile)? Einmal hinweisen.
  function gone() {
    var x = lost, tr = x ? rowByID(x.row) : null;
    lost = null;
    if (!tr) return false;
    jump(tr);
    say('warn', fill(T('Noch nicht gebucht. %s. Bitte die Zeile prüfen und noch einmal buchen.'), x.note));
    return true;
  }
  // typed: Kam während des Speicherns oder der Nachfrage eine Eingabe dazu, oder wurde eine verworfen?
  // Dann nicht buchen – die Seite schlösse die Inventur mit dem alten Wert, und die Eingabe wäre weg.
  function typed() {
    if (gone()) return true;
    if (adding) { say('warn', T('Noch nicht gebucht: Ein Teil wird gerade ergänzt. Bitte danach noch einmal buchen.')); return true; }
    var tr = dirtyRows()[0];
    if (!tr) return false;
    say('warn', fill(T('Noch nicht gebucht: „%s“ ist noch nicht gespeichert. Bitte fertig eingeben und noch einmal buchen.'), partText(tr)));
    return true;
  }
  function book() {
    if (locked || booking) return;
    if (busy) { idle(book); return; }
    if (gone()) return;
    if (bookBtn.getAttribute('aria-disabled') === 'true') { say('warn', bookBtn.title); return; }
    booking = true;
    save().then(function (ok) {
      booking = false;
      if (!ok || typed()) return;
      if (bookBtn.getAttribute('aria-disabled') === 'true') { say('warn', bookBtn.title); return; } // Differenz an einem Ort ohne Recht
      var rs = rows(), open = rs.filter(function (tr) { return tr.dataset.ist === ''; });
      var loose = rs.filter(function (tr) { return noPart(tr, parse(tr.dataset.ist)); })[0];
      if (open.length) { say('warn', fill(T('Noch nicht gezählt: %d Zeile(n). Gebucht wird erst, wenn alle gezählt sind.'), open.length)); jump(open[0]); return; }
      if (loose) { say('warn', loose.querySelector('.mb-w').textContent); jump(loose); return; }
      var n = rs.filter(function (tr) { return parse(tr.dataset.ist) !== soll(tr); }).length;
      // Rückfrage im PDH-Fenster; ohne das Fenster (Logiktests) fragt der Browser
      var q = n ? fill(T('%d Korrektur(en) buchen und die Inventur abschließen?'), n) : T('Alles stimmt. Inventur abschließen?');
      (window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(window.confirm(q))).then(function (yes) { if (yes && !typed()) send(); });
    });
  }
  function send() {
    lock(true);
    say('busy', T('Buche …'));
    call('/book', {}).then(leave).catch(function (e) {
      // es fehlen Bestätigungen: mit Grund lässt sich trotzdem buchen (steht dann im Protokoll)
      var why = e.unconfirmed ? String(window.prompt(e.error) || '').trim() : '';
      if (why.length >= 10) { call('/book', { reason: why }).then(leave).catch(failed); return; }
      failed(e);
    });
  }
  function failed(e) { if (e.unsure) unsure(); else unlock(e); }
  function cancel() {
    if (locked || booking) return;
    var b = $('st-cancel');
    if (off(b)) { say('warn', b.title); return; }
    var q = T('Inventur abbrechen? Es wird nichts gebucht, und an den Lagerorten kann wieder gebucht werden.');
    if (dirtyRows().length) q += ' ' + T('Nicht gespeicherte Eingaben gehen verloren.');
    var why = window.prompt(q + ' ' + T('Grund (mindestens 10 Zeichen):'));
    if (why === null) return;
    why = String(why).trim();
    if (why.length < 10) { say('warn', T('Zum Abbrechen bitte einen Grund angeben (mindestens 10 Zeichen).')); return; }
    lock(true);
    idle(function () {
      say('busy', T('Breche ab …'));
      call('/cancel', { reason: why }).then(leave).catch(unlock);
    });
  }
  // confirmMine: die eigene Zählung bestätigen – vorher ist alles gespeichert
  function confirmMine() {
    if (locked || booking) return;
    if (busy) { idle(confirmMine); return; }
    save().then(function (ok) {
      if (!ok || typed()) return;
      pdhConfirm({ text: T('Ich habe die von mir eingetragenen Mengen selbst gezählt.'), ok: T('Bestätigen') }).then(function (yes) {
        if (!yes) return;
        say('busy', T('Speichere …'));
        call('/confirm', {}).then(function (d) { if (take(d)) say('ok', T('Deine Zählung ist bestätigt.')); }).catch(fail);
      });
    });
  }

  // ── Scannen, suchen, Teil ergänzen oder zuordnen ──
  var assignTo = null; // Kennung des leeren Platzes, dem das nächste Teil zugeordnet wird
  var adding = null;   // {p, node}: dieses Teil wartet auf das laufende Speichern
  var pending = null;  // gefundenes Teil, für das noch der Lagerort fehlt
  var seq = 0, timer = null;
  function groupOf(node) { return all('tbody.st-group').filter(function (g) { return g.dataset.node === node; })[0]; }
  function hint(text) { hits.appendChild(el('div', 'mb-none', text)); }
  function button(label, sub, fn) {
    var b = el('button', 'mb-hit');
    b.type = 'button';
    b.appendChild(el('b', null, label));
    if (sub) b.appendChild(el('span', null, ' ' + sub));
    b.addEventListener('click', fn);
    hits.appendChild(b);
  }
  function clearFind() { seq++; clearTimeout(timer); findIn.value = ''; hits.textContent = ''; pending = null; }
  function setAssign(tr) {
    assignTo = tr ? tr.dataset.id : null;
    $('st-assign').hidden = !tr;
    if (!tr) return;
    $('st-assign').querySelector('span').textContent = fill(T('Teil zuordnen: %s'), group(tr).dataset.path);
    clearFind();
    findIn.focus();
    findIn.scrollIntoView({ block: 'nearest' });
  }
  function rowsOf(part) { return rows().filter(function (tr) { return tr.dataset.part === part; }); }
  // place: Ort, an dem gezählt wird – Etikett vor Auswahl; eine Inventur an einem Ort hat nur den
  function place(loc) {
    if (loc && groupOf(loc)) {
      if (placeSel.value && placeSel.value !== loc) { placeSel.value = loc; filter(); }
      return loc;
    }
    var gs = all('tbody.st-group');
    return placeSel.value || (gs.length === 1 ? gs[0].dataset.node : '');
  }
  // stop: hier geht es mit dem Etikett nicht weiter – Meldung, Fokus zurück ins Scanfeld
  function stop(msg) {
    say('warn', msg);
    hint(msg);
    findIn.focus();
  }
  // found: ein Teil ist bestimmt – zuordnen, hinspringen oder ergänzen. loc: Lagerort auf dem Etikett.
  // Wird er hier nicht gezählt oder gehört das Etikett beim Zuordnen zu einem anderen Ort, geschieht
  // nichts: Die Menge landete sonst bei der Zeile eines anderen Orts.
  function found(p, loc) {
    clearFind();
    var at = assignTo ? rowByID(assignTo) : null;
    if (loc && !groupOf(loc)) { stop(T('Der Lagerort auf dem Etikett gehört nicht zu dieser Inventur. Liegt das Teil wirklich hier, bitte die Teilenummer eingeben.')); return; }
    if (at && loc && loc !== group(at).dataset.node) { stop(fill(T('Nicht zugeordnet: Das Etikett gehört zu einem anderen Lagerort (%s).'), groupOf(loc).dataset.path)); return; }
    if (at) { add(p, group(at).dataset.node, assignTo); return; }
    var node = place(loc), rs = rowsOf(p.id), here = rs.filter(function (tr) { return group(tr).dataset.node === node; })[0];
    if (here) { jump(here, true); return; }
    if (!node && rs.length === 1) { jump(rs[0], true); return; }
    var label = partLabel(p);
    if (node) {
      hint(fill(T('„%s“ steht hier nicht in der Zählliste: %s'), label, groupOf(node).dataset.path));
      offer(p, node, null);
    } else if (!rs.length) {
      pending = p;
      hint(fill(T('„%s“ steht nicht in der Zählliste. Zum Ergänzen oben den Lagerort wählen.'), label));
    }
    rs.forEach(function (tr) {
      var id = tr.dataset.id, at = group(tr).dataset.node;
      button(T('Zur Zeile'), group(tr).dataset.path, function () {
        var now = rowByID(id);
        if (now && now.dataset.part === p.id) { clearFind(); jump(now, true); } else found(p, at); // inzwischen geändert
      });
    });
  }
  function offer(p, node, row) { button(T('Teil ergänzen'), partLabel(p), function () { add(p, node, row); }); }
  // add: Teil am Ort ergänzen bzw. der Zeile row (Kennung) zuordnen. Läuft gerade ein Speichern, wartet
  // es; scheitert das, bleibt das Teil als Angebot stehen. Warten kann nur ein Teil – ein zweites bleibt
  // als Angebot stehen, auch wenn das erste drankommt (keep: inzwischen wurde weiter gesucht).
  function add(p, node, row, keep) {
    var label = partLabel(p);
    if (locked) return;
    if (adding) {
      if (adding.p.id === p.id && adding.node === node) return; // Doppelklick
      if (!hits.textContent) offer(p, node, row);
      say('warn', fill(T('Noch nicht ergänzt: %s. Zuerst kommt „%s“ – danach bitte noch einmal wählen.'), label, partLabel(adding.p)));
      return;
    }
    if (busy) {
      adding = { p: p, node: node };
      if (!hits.textContent) offer(p, node, row);
      var mark = seq;
      say('busy', fill(T('Wird nach dem Speichern ergänzt: %s'), label));
      idle(function () {
        adding = null;
        if (errBox.hidden) add(p, node, row, seq !== mark);
        else say('warn', fill(T('Noch nicht ergänzt: %s. Bitte zuerst die Meldung oben beachten.'), label));
      });
      return;
    }
    // der leere, noch nicht gezählte Platz nimmt das Teil auf; eine dort getippte Menge geht mit
    var at = row ? rowByID(row) : null;
    if (at && at.dataset.part) { found(p, node); return; } // inzwischen belegt
    var empty = at || all('tr.st-row', groupOf(node)).filter(function (tr) { return !tr.dataset.part && tr.dataset.ist === ''; })[0];
    var v = empty ? stateOf(empty).v : null, withQty = typeof v === 'number' && v === v;
    clearError();
    if (!keep) clearFind();
    var since = seq;
    say('busy', T('Speichere …'));
    (withQty ? call('/counts', { items: [{ id: empty.dataset.id, seen: '', seen_qty: empty.dataset.seen, part: p.id, qty: String(v) }] }) : call('/items', { node: node, part: p.id }))
      .then(function (d) {
        setAssign(null);
        if (d.saved && withQty) { // die Zeile zeigt ihr Teil erst nach dem Neuladen („?“ = der Stand des Servers ersetzt sie)
          var row = rowByID(empty.dataset.id);
          row.dataset.part = '?';
          row.dataset.num = p.number;
          row.dataset.name = p.name;
          row.dataset.ist = row.dataset.seen = fmt(v);
        }
        if (!take(d)) return;
        var tr = rowByID(d.row || empty.dataset.id);
        say('ok', fill(T('Ergänzt: %s'), label));
        if (tr && !keep && seq === since) jump(tr, true); // wer schon weiter sucht, bleibt im Suchfeld
      }).catch(fail);
  }
  function ask(param, value, then) {
    var my = ++seq, ctl = typeof AbortController === 'function' ? new AbortController() : null;
    var tmo = setTimeout(function () { if (ctl) ctl.abort(); }, 10000);
    fetch('/inventory/book/part?art=transfer&' + param + '=' + encodeURIComponent(value), { credentials: 'same-origin', pdhQuiet: true, signal: ctl ? ctl.signal : undefined })
      .then(function (r) { return r.ok ? r.json() : Promise.reject(new Error('HTTP ' + r.status)); })
      .then(function (d) { if (my === seq) { hits.textContent = ''; then((d && d.results) || []); } })
      .catch(function () { if (my === seq) { hits.textContent = ''; hint(T('Die Suche ist fehlgeschlagen.')); } })
      .then(function () { clearTimeout(tmo); });
  }
  function choose(ps) {
    if (!ps.length) hint(T('Keine Treffer'));
    ps.forEach(function (p) { button(p.number, p.name, function () { found(p, p.loc); }); });
  }
  // scan: erst die eigene Liste (Etikett, Teilenummer, EAN), dann die Teilesuche der Buchungsseiten
  function scan(code) {
    clearFind();
    var m = /\/inventory\/([0-9a-f-]{36})(?:\/booking)?(?:\?(.*))?$/i.exec(code), id = m ? m[1].toLowerCase() : '', loc = '', low = code.toLowerCase();
    if (m && m[2]) { try { loc = (new URLSearchParams(m[2]).get('loc') || '').toLowerCase(); } catch (e) { loc = ''; } }
    var mine = {};
    rows().forEach(function (tr) {
      var d = tr.dataset;
      if (d.part && (id ? d.part === id : d.num.toLowerCase() === low || d.ean === code)) mine[d.part] = { id: d.part, number: d.num, name: d.name };
    });
    var ids = Object.keys(mine);
    if (ids.length === 1) { found(mine[ids[0]], loc); return; }
    ask('code', code, function (ps) {
      if (ps.length === 1) found(ps[0], loc || ps[0].loc); else choose(ps);
      if (!ps.length) { findIn.value = code; findIn.select(); }
    });
  }
  findIn.addEventListener('input', function () {
    clearTimeout(timer);
    seq++;
    hits.textContent = '';
    pending = null;
    var v = findIn.value.trim();
    if (v.length >= 2) timer = setTimeout(function () { ask('q', v, choose); }, 300);
  });
  findIn.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && assignTo) { setAssign(null); clearFind(); return; }
    if (e.key !== 'Enter') return;
    e.preventDefault(); // Scanner schicken Enter
    var v = findIn.value.trim();
    if (v) scan(v);
  });
  placeSel.addEventListener('change', function () {
    var p = pending;
    filter();
    if (p && placeSel.value) found(p, '');
  });
  openOnly.addEventListener('change', filter);

  // ── Mengen ──
  list.addEventListener('input', function (e) {
    if (!e.target.classList.contains('st-qty')) return;
    var tr = e.target.closest('tr');
    delete tr.dataset.note;
    if (lost && lost.row === tr.dataset.id) lost = null;
    paint(tr);
    summary();
  });
  list.addEventListener('focusin', function (e) { if (e.target.classList.contains('st-qty')) e.target.select(); });
  list.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter' || !e.target.classList.contains('st-qty')) return;
    e.preventDefault();
    var tr = e.target.closest('tr'), raw = e.target.value.trim();
    // ein Code im Mengenfeld (gescannt, ohne vorher ins Scanfeld zu wechseln): wie dort behandeln
    if (stateOf(tr).v !== stateOf(tr).v && (/[^\d.,\s-]/.test(raw) || raw.length >= 8)) {
      e.target.value = tr.dataset.ist;
      paint(tr);
      summary();
      scan(raw);
      return;
    }
    if (scanned === tr) { findIn.focus(); return; }
    var vis = rows().filter(function (x) { return x === tr || (!x.hidden && !group(x).hidden); }), next = vis[vis.indexOf(tr) + 1];
    if (next) jump(next); else saveBtn.focus();
  });
  root.addEventListener('click', function (e) {
    var b = e.target.closest('[data-st]');
    if (!b) return;
    switch (b.dataset.st) {
      case 'save': save(); break;
      case 'book': book(); break;
      case 'cancel': cancel(); break;
      case 'confirm': confirmMine(); break;
      case 'reload': reload(); break;
      case 'reopen': leaving = true; location.reload(); break;
      case 'assign': setAssign(b.closest('tr')); break;
      case 'assign-end': setAssign(null); clearFind(); break;
    }
  });
  window.addEventListener('beforeunload', function (e) {
    if (leaving || !dirtyRows().length) return;
    e.preventDefault();
    e.returnValue = '';
  });

  // nach Buchen oder Abbrechen mit „Zurück“ aus dem Zwischenspeicher des Browsers: Stand neu holen
  window.addEventListener('pageshow', function (e) { if (e.persisted && leaving) location.reload(); });

  window.pdhStocktake = { save: save, book: book, cancel: cancel, scan: function () { if (locked) return; setAssign(null); clearFind(); findIn.focus(); } };
  // der Browser stellt nach „Zurück“ alte Feldinhalte wieder her – der Stand kommt vom Server
  rows().forEach(function (tr) { inp(tr).value = tr.dataset.seen = tr.dataset.ist; paint(tr); });
  summary();
  filter();
  if (window.matchMedia && window.matchMedia('(min-width:761px)').matches) findIn.focus(); // am Handy ginge sonst gleich die Tastatur auf
})();

// Fenster „Zeit manuell erfassen“ (0.82.142, Entwurf 2026-12-09-zeit-manuell): Band Start im neuen Rahmen,
// seit 0.82.171 auch „Manuell“ auf der Seite Zeitbuchungen (beide Oberflächen).
// Zeigt die eigenen Einträge des Tages und freie Zeiten (GET /time/day), große Uhrzeitfelder und die
// Grobauswahl Vorgang / Anlage / Fuhrpark / IT / Sonstiges. Gebucht wird über POST /time/manual-web ohne
// Neuladen; „Rückgängig“ löscht die gerade gebuchte Zeile (Kennung aus X-PDH-Time-Id). Die Seite lädt
// erst beim Schließen neu – und nur, wenn gebucht wurde. Texte über pdhT (pdh-boot), keine festen Farben.
(function () {
  'use strict';
  var T = function (k) { return typeof window !== 'undefined' && typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var DAY_MIN = 24 * 60;
  var STEP = 15;

  // ── Rechnen (ohne Seite; im Test mit Node geprüft) ─────────────
  // parseTime: „730“ → 450, „7“ → 420, „1615“ → 975, „7:5“ → 425; ungültig → null
  function parseTime(s) {
    s = String(s == null ? '' : s).trim();
    if (!s) return null;
    var h, m;
    var p = s.match(/^(\d{1,2})\s*[:.,h]\s*(\d{1,2})$/);
    if (p) { h = +p[1]; m = +p[2]; } else {
      var d = s.replace(/\D/g, '');
      if (!d || d.length > 4 || d.length !== s.replace(/\s/g, '').length) return null;
      if (d.length <= 2) { h = +d; m = 0; } else { h = +d.slice(0, -2); m = +d.slice(-2); }
    }
    if (h > 23 || m > 59) return null;
    return h * 60 + m;
  }
  function two(n) { return (n < 10 ? '0' : '') + n; }
  function fmt(min) { return two(Math.floor(min / 60)) + ':' + two(min % 60); }
  function durText(min) {
    var h = Math.floor(min / 60), m = min % 60, out = [];
    if (h) out.push(T('%d h').replace('%d', h));
    if (m || !h) out.push(T('%d min').replace('%d', m));
    return out.join(' ');
  }
  // overlaps: halboffene Strecken [a, b); b null = offen (läuft)
  function overlaps(busy, from, to) {
    return (busy || []).some(function (b) { var end = b[1] == null ? Infinity : b[1]; return from < end && to > b[0]; });
  }
  // pickGap: Antippen eines freien Bereichs setzt Von und Bis genau auf den ganzen Bereich
  function pickGap(gap) { return { from: gap[0], to: gap[1], gap: [gap[0], gap[1]] }; }
  // firstGap: beim Öffnen und bei Tageswechsel die erste freie Lücke, höchstens 1 h; ohne Lücke 07:30–08:30
  function firstGap(free) {
    var g = (free || [])[0];
    if (!g) return { from: 450, to: 510, gap: null };
    return { from: g.from_min, to: Math.min(g.to_min, g.from_min + 60), gap: [g.from_min, g.to_min] };
  }
  // quickTo: Schnellwahl (Minuten oder 'now'); in einem gewählten freien Bereich bleibt Bis darin
  function quickTo(from, d, gap, nowMin) {
    var to = d === 'now' ? nowMin : from + d;
    if (gap && from >= gap[0] && from < gap[1] && d !== 'now') to = Math.min(to, gap[1]);
    // 24:00 (1440) ist erlaubt: eine Lücke 23:30–24:00 lässt sich ganz übernehmen (stamp macht 00:00 des Folgetags)
    return Math.max(0, Math.min(DAY_MIN, to));
  }
  function clampMin(m) { return Math.max(0, Math.min(DAY_MIN - 1, m)); }
  // gaps: freie Bereiche aus der Antwort als [von, bis]
  function gaps(day) { return ((day && day.free) || []).map(function (g) { return [g.from_min, g.to_min]; }); }
  // addDays: Datum „JJJJ-MM-TT“ plus n Tage (Kalender, unabhängig von der Zeitzone des Geräts)
  function addDays(iso, n) {
    var p = iso.split('-'), t = Date.UTC(+p[0], +p[1] - 1, +p[2]) + n * 86400000;
    return new Date(t).toISOString().slice(0, 10);
  }
  function weekday(iso) { var p = iso.split('-'); return new Date(Date.UTC(+p[0], +p[1] - 1, +p[2])).getUTCDay(); }
  function monday(iso) { return addDays(iso, -((weekday(iso) + 6) % 7)); }
  // stamp: Zeitpunkt für den Server („JJJJ-MM-TTTHH:MM“). Eine freie Lücke kann um 24:00 enden (to_min 1440) –
  // das ist 00:00 des Folgetags; „T24:00“ lehnt der Server als ungültig ab.
  function stamp(iso, min) { return min >= DAY_MIN ? addDays(iso, 1) + 'T00:00' : iso + 'T' + fmt(min); }

  var api = { parseTime: parseTime, fmt: fmt, durText: durText, overlaps: overlaps, pickGap: pickGap, firstGap: firstGap,
    quickTo: quickTo, gaps: gaps, addDays: addDays, monday: monday, stamp: stamp, open: function () {} };
  if (typeof window !== 'undefined') window.pdhTimeManual = api;
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  if (typeof document === 'undefined') return;

  // ── Fenster ────────────────────────────────────────────────────
  var dlg = null, form = null;
  var st = null;
  var seq = 0, qTimer = null;
  // winSeq: Nummer des geöffneten Fensters. Antworten alter Aufrufe (anderes Fenster) ändern den Zustand des neuen
  // Fensters nie; sie merken nur pageStale (die Seite lädt beim Schließen neu, wenn gebucht wurde).
  // pending: Zahl der offenen Aufrufe (Buchen, Rückgängig, Tag laden) über alle Fenster. Nur jobStart/jobEnd ändern
  // sie, reset() nie. Solange pending > 0, sind Buchen, Rückgängig und Tageswechsel gesperrt.
  var winSeq = 0, pageStale = false, pending = 0, closePending = false;
  var listSeq = { ref: 0, it: 0 };
  var treeP = null;
  function $(s) { return form ? form.querySelector(s) : null; }
  function $$(s) { return form ? [].slice.call(form.querySelectorAll(s)) : []; }
  function esc(s) { return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) { return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]; }); }
  // Neu zeichnen ohne Fokusverlust: Lag der Fokus in box auf einem Knopf (Tag, Woche, freie Lücke, Eintrag), steht er
  // danach auf dem Knopf mit derselben Kennung – sonst auf dem gewählten bzw. ersten Knopf der Box.
  var FOCUS_KEYS = [['ftmPick', 'data-ftm-pick'], ['ftmOk', 'data-ftm-ok'], ['ftmNo', 'data-ftm-no'], ['ftmSg', 'data-ftm-sg'], ['ftmDay', 'data-ftm-day'], ['ftmWeek', 'data-ftm-week'], ['ftmGap', 'data-ftm-gap'], ['ftmItem', 'data-ftm-item']];
  function cssq(v) { return typeof CSS !== 'undefined' && CSS.escape ? CSS.escape(v) : String(v).replace(/["\\]/g, '\\$&'); }
  // Unveränderter Inhalt wird nicht neu geschrieben: sonst ersetzt das Neuzeichnen beim blur einer Uhrzeit den Knopf,
  // den der Finger gerade antippt (mousedown → blur → Knopf neu → kein click).
  // Wechselt nur die Auswahl (aria-pressed, Klassen, Lage), bleiben Knoten und Knöpfe dieselben: swap gleicht dann
  // nur die Merkmale ab (morph) statt innerHTML zu ersetzen. Neu geschrieben wird nur, wenn sich Aufbau, data-*-Werte
  // oder Texte ändern (anderer Tag, andere Einträge, Lücken, Liste).
  function rawSet(box, html) { box.__ftmHtml = null; box.__ftmKey = null; box.innerHTML = html; }
  function shape(root) {
    return [].map.call(root.querySelectorAll('*'), function (el) {
      var d = [].filter.call(el.attributes, function (a) { return a.name.indexOf('data-') === 0; }).map(function (a) { return a.name + '=' + a.value; }).join(',');
      return el.tagName + '[' + d + ']' + (el.children.length ? '' : el.textContent);
    }).join('\n');
  }
  function morph(box, html) {
    var tmp = document.createElement('div');
    tmp.innerHTML = html;
    var key = shape(tmp);
    if (box.__ftmKey !== key) { box.__ftmKey = key; return false; }
    var olds = box.querySelectorAll('*'), news = tmp.querySelectorAll('*');
    for (var i = 0; i < news.length; i++) {
      var o = olds[i], n = news[i], j;
      for (j = 0; j < n.attributes.length; j++) { var at = n.attributes[j]; if (o.getAttribute(at.name) !== at.value) o.setAttribute(at.name, at.value); }
      for (j = o.attributes.length - 1; j >= 0; j--) { var nm = o.attributes[j].name; if (!n.hasAttribute(nm)) o.removeAttribute(nm); }
    }
    return true;
  }
  function swap(box, html) {
    if (box.__ftmHtml === html) return;
    box.__ftmHtml = html;
    if (morph(box, html)) return;
    var a = document.activeElement, key = null;
    if (a && box.contains(a) && a.dataset) {
      for (var i = 0; i < FOCUS_KEYS.length; i++) {
        var v = a.dataset[FOCUS_KEYS[i][0]];
        if (v) { key = '[' + FOCUS_KEYS[i][1] + '="' + cssq(v) + '"]'; break; }
      }
      if (!key) key = '';
    }
    box.innerHTML = html;
    if (key === null) return;
    var n = (key && box.querySelector(key)) || null;
    if (!n || n.disabled) n = box.querySelector('button[aria-pressed="true"]:not([disabled])') || box.querySelector('button:not([disabled]):not([tabindex="-1"])');
    if (n) n.focus();
  }
  function locale() { try { return typeof PDH_LOCALE !== 'undefined' && PDH_LOCALE ? PDH_LOCALE : 'de-DE'; } catch (e) { return 'de-DE'; } }
  // Abstand Geräteuhr ↔ Serveruhr: einmal beim Laden der Seite (wie die Uhr in pdh-app.js). data-server-ms ist die
  // Serverzeit beim Aufbau der Seite – bei jedem Öffnen neu gerechnet, bliebe „Heute“ der Tag des Seitenaufbaus.
  var clockOff = null;
  function serverOffset() {
    if (clockOff === null) {
      var c = document.getElementById('pdh-clock');
      clockOff = c ? (parseInt(c.dataset.serverMs, 10) || Date.now()) - Date.now() : 0;
    }
    return clockOff;
  }
  // heute in Europe/Berlin nach der Serverzeit der Uhr (Kopfzeile), nicht nach der Uhr des Geräts
  function todayISO() {
    var off = serverOffset();
    try { return new Intl.DateTimeFormat('en-CA', { timeZone: 'Europe/Berlin', year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(Date.now() + off)); } catch (e) { return new Date(Date.now() + off).toISOString().slice(0, 10); }
  }
  function status(kind, msg, why) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg, kind === 'error' ? null : 0, why); }
  function say(msg, bad) {
    var m = $('[data-ftm-msg]');
    if (!m) return;
    m.textContent = msg || '';
    m.classList.toggle('is-bad', !!bad);
  }

  function reset() {
    var today = todayISO();
    st = { today: today, day: today, data: null, pick: null, from: 450, to: 510, gap: null, kind: 'ref',
      sel: { ref: null, plant: null, fleet: null, it: null }, itDenied: false, last: null, lastMsg: '', booked: false, loading: false };
  }
  // Schließen wartet, bis kein Aufruf mehr offen ist, und lädt dann (nach einer Buchung) neu.
  function jobStart() { pending++; }
  function jobEnd() {
    pending = Math.max(0, pending - 1);
    if (pending === 0 && closePending) {
      closePending = false;
      if (!(dlg && dlg.open)) reloadIfBooked();
    }
  }
  function reloadIfBooked() {
    if (!pageStale && !(st && st.booked)) return;
    if (typeof window.pdhRememberNote === 'function') window.pdhRememberNote((st && st.lastMsg) || T('Gebucht.'));
    location.reload();
  }

  // ── Laden ─────────────────────────────────────────────────────
  function readErr(r) {
    return r.text().then(function (t) {
      var j = null; try { j = JSON.parse(t); } catch (e) { j = null; }
      if (j && j.error) return j.error;
      return (typeof window.pdhErrText === 'function' && window.pdhErrText(r.status, r.headers.get('Content-Type'), t, r.headers.get('X-PDH-Error'))) || T('Nicht ausgeführt (Fehler %s)').replace('%s', r.status);
    });
  }
  function loadDay(iso, keepTimes) {
    var my = ++seq, win = winSeq;
    // Tageswechsel: Einträge, Lücken und Zeiten des alten Tages sofort weg; Buchen bleibt gesperrt, bis der neue
    // Tag da ist (sonst ließe sich eine Lücke von gestern für heute buchen). Gleicher Tag (nach Buchen/Rückgängig):
    // Anzeige bleibt, Buchen ist trotzdem bis zur Antwort gesperrt.
    if (iso !== st.day) { st.data = null; st.gap = null; }
    st.day = iso;
    st.loading = true;
    var rows = $('[data-ftm-rows]');
    if (rows && !st.data) rawSet(rows, '<div class="ft-empty">' + esc(T('Lädt …')) + '</div>');
    jobStart();
    draw();
    return fetch('/time/day?d=' + encodeURIComponent(iso), { credentials: 'same-origin', pdhQuiet: true })
      .then(function (r) {
        if (!r.ok) return readErr(r).then(function (m) { throw new Error(m); });
        return r.json();
      })
      .then(function (j) {
        if (my !== seq || win !== winSeq || iso !== st.day) return;
        st.loading = false;
        st.data = j;
        fillActivities(j.activities);
        if (!keepTimes) { var g = firstGap(j.free); st.from = g.from; st.to = g.to; st.gap = g.gap; if (st.pick) st.prev = [g.from, g.to, g.gap]; }
        // der gewählte Vorschlag kann sich auf dem Server geändert haben oder weg sein
        if (st.pick) { if (picked()) applyPick(); else unpick(true); }
        draw();
      })
      .catch(function (e) {
        if (my !== seq || win !== winSeq) return;
        st.loading = false;
        st.data = null;
        var m = String(e && e.message || e);
        say(m, true);
        status('error', T('Nicht geladen'), m);
        draw();
      })
      .then(jobDone(), jobDone());
  }
  // Ende eines gezählten Aufrufs: erst senken (genau einmal), dann das aktuelle Fenster neu zeichnen
  // (auch für ein neu geöffnetes Fenster: dessen Knöpfe waren wegen pending > 0 gesperrt)
  function jobDone() { return function () { jobEnd(); if (st && dlg && dlg.open) draw(); }; }

  // ── Zeichnen ──────────────────────────────────────────────────
  function drawDays() {
    var box = $('[data-ftm-days]');
    if (!box) return;
    var mon = monday(st.day), fd, fw;
    try { fd = new Intl.DateTimeFormat(locale(), { weekday: 'short', timeZone: 'UTC' }); fw = new Intl.DateTimeFormat(locale(), { weekday: 'long', day: 'numeric', month: 'long', timeZone: 'UTC' }); } catch (e) { fd = fw = null; }
    var yest = addDays(st.today, -1);
    var nextOff = addDays(mon, 7) > st.today;
    var html = '<button type="button" class="ft-ib" data-ftm-week="-7" aria-label="' + esc(T('Vorige Woche')) + '" title="' + esc(T('Vorige Woche')) + '"><i class="ti ti-chevron-left" aria-hidden="true"></i></button>';
    for (var i = 0; i < 7; i++) {
      var d = addDays(mon, i), p = d.split('-'), dt = new Date(Date.UTC(+p[0], +p[1] - 1, +p[2]));
      var sub = d === st.today ? T('Heute') : d === yest ? T('Gestern') : '';
      var future = d > st.today;
      html += '<button type="button" class="ft-day' + (i > 4 ? ' is-we' : '') + '" data-ftm-day="' + d + '" aria-pressed="' + (d === st.day) + '"' + (future ? ' disabled' : '') +
        ' aria-label="' + esc((fw ? fw.format(dt) : d) + (sub ? ' – ' + sub : '')) + '"><span>' + esc(fd ? fd.format(dt) : '') + '</span><b>' + (+p[2]) + '.</b><i>' + esc(sub) + '</i></button>';
    }
    html += '<button type="button" class="ft-ib" data-ftm-week="7" aria-label="' + esc(T('Nächste Woche')) + '" title="' + esc(T('Nächste Woche')) + '"' + (nextOff ? ' disabled' : '') + '><i class="ti ti-chevron-right" aria-hidden="true"></i></button>';
    swap(box, html);
  }
  function entryEnd(e) { return e.running ? Infinity : e.to_min; }
  function hits() {
    if (!st.data || st.data.dst) return [];
    if (picked()) return [];
    return st.data.entries.filter(function (e) { return st.from < entryEnd(e) && st.to > e.from_min; });
  }
  function suggText(by) { return (by ? T('von %s').replace('%s', by) + ' · ' : '') + T('unbestätigt'); }
  // Vorschläge aller Tage: Antippen zeigt den Tag, „Bestätigen“ und „Ablehnen“ entscheiden.
  function drawSuggestions() {
    var sec = $('[data-ftm-sugg]'), box = $('[data-ftm-sugg-list]');
    if (!sec || !box) return;
    var list = (st.data && st.data.suggestions) || [];
    // beim Tageswechsel (st.data leer) bleibt die Liste stehen, sonst springt das Fenster
    if (!st.data) return;
    sec.hidden = !list.length;
    var year = new Date().getFullYear();
    function dayText(iso) {
      var p = iso.split('-'), opt = { weekday: 'short', day: '2-digit', month: '2-digit', timeZone: 'UTC' };
      if (+p[0] !== year) opt.year = 'numeric';
      try { return new Intl.DateTimeFormat(locale(), opt).format(new Date(Date.UTC(+p[0], +p[1] - 1, +p[2]))); } catch (e) { return iso; }
    }
    var off = pending > 0 ? ' aria-disabled="true"' : '';
    swap(box, list.map(function (s) {
      var when = dayText(s.day) + ' · ' + s.from + (s.to ? '–' + (s.to_day ? dayText(s.to_day) + ' ' : '') + s.to : '');
      return '<div class="ft-sg"><button type="button" class="ft-sg-day" data-ftm-sg="' + esc(s.id) + '" data-ftm-sg-day="' + esc(s.day) + '" title="' + esc(T('Diesen Tag anzeigen')) + '"><b>' + esc(when) + '</b>' + esc(s.title) + '<small>' + esc(suggText(s.by)) + '</small></button>' +
        '<button type="button" class="btn btn-small btn-primary" data-ftm-ok="' + esc(s.id) + '"' + off + '>' + esc(T('Bestätigen')) + '</button>' +
        '<button type="button" class="btn btn-small" data-ftm-no="' + esc(s.id) + '"' + off + '>' + esc(T('Ablehnen')) + '</button></div>';
    }).join(''));
  }
  // decide: Vorschlag bestätigen (POST /confirm) oder ablehnen (Eintrag löschen); der Tag wird neu geladen.
  function decide(id, ok, confirmed) {
    if (pending > 0 || typeof window.pdhFormPost !== 'function') return;
    if (!ok && !confirmed) {
      var q = T('Vorschlag ablehnen? Der Eintrag wird gelöscht – du warst nicht dabei.');
      (window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(window.confirm(q))).then(function (yes) { if (yes) decide(id, ok, true); });
      return;
    }
    var win = winSeq, cur = st;
    var url = '/time/' + encodeURIComponent(id);
    jobStart(); draw();
    var req = ok ? window.pdhFormPost(url + '/confirm', {}) : fetch(url + '/delete-web', { method: 'DELETE', credentials: 'same-origin', pdhQuiet: true }).then(function (r) {
      if (!r.ok) return readErr(r).then(function (m) { throw new Error(m); });
      return r;
    });
    req.then(function () {
      pageStale = true;
      if (win !== winSeq) return null;
      cur.booked = true;
      if (cur.pick === id) unpick(true);
      cur.lastMsg = ok ? T('Vorschlag bestätigt.') : T('Vorschlag abgelehnt.');
      say(cur.lastMsg, false);
      status('ok', cur.lastMsg);
      return loadDay(cur.day, true);
    }).catch(function (e) {
      if (win !== winSeq) return null;
      var m = String(e && e.message || e); say(m, true); status('error', T('Nicht ausgeführt'), m);
      return loadDay(cur.day, true);
    }).then(jobDone(), jobDone());
  }
  function activity() {
    var s = $('#ftm-activity');
    if (!s || !s.value) return null;
    return { id: s.value, label: s.options[s.selectedIndex].text };
  }
  // Auswahl „Tätigkeit“: nur, wenn es Tätigkeiten gibt; die Wahl bleibt beim Tageswechsel erhalten.
  function fillActivities(groups) {
    var row = $('[data-ftm-act]'), sel = $('#ftm-activity');
    if (!row || !sel) return;
    var keep = sel.value;
    var html = '<option value="">' + esc(T('– keine –')) + '</option>' + (groups || []).map(function (g) {
      return '<optgroup label="' + esc(g.label) + '">' + (g.items || []).map(function (a) { return '<option value="' + esc(a.id) + '">' + esc(a.label) + '</option>'; }).join('') + '</optgroup>';
    }).join('');
    rawSet(sel, html);
    sel.value = keep;
    if (sel.value !== keep) sel.value = '';
    row.hidden = !(groups || []).length;
  }
  function reason() {
    if (pending > 0) return T('Lädt …');
    if (st.loading) return T('Tag wird geladen');
    if (!st.data) return T('Nicht geladen');
    if (picked()) return '';
    if (st.to <= st.from) return T('Bis liegt vor Von');
    if (overlaps(st.data.busy, st.from, st.to)) return T('Überschneidung');
    var note = ($('#ftm-note') || {}).value || '';
    if (st.kind === 'other') { if (!note.trim() && !activity()) return T('Bitte beschreiben, woran gearbeitet wurde.'); return ''; }
    if (st.kind === 'it' && st.itDenied) return T('Für IT-Geräte fehlt dir das Recht.');
    if (!st.sel[st.kind]) return T('Bitte einen Eintrag aus der Liste wählen.');
    return '';
  }
  // Gelbes Feld (eingetragene, unbestätigte Zeit): verhält sich wie „frei“ – antippen übernimmt Von und Bis,
  // der Hauptknopf bestätigt dann statt zu buchen. Jede Änderung der Zeit führt zurück zum Buchen.
  function picked() {
    if (!st.pick || !st.data) return null;
    return st.data.entries.filter(function (e) { return e.pending && e.id === st.pick; })[0] || null;
  }
  function applyPick() {
    var e = picked();
    if (e) { st.from = e.from_min; st.to = e.to_min; st.gap = null; }
  }
  // unpick(back): Auswahl lösen; mit back stehen Von und Bis wieder wie davor
  function unpick(back) {
    if (back && st.pick && st.prev) { st.from = st.prev[0]; st.to = st.prev[1]; st.gap = st.prev[2]; }
    st.pick = null; st.prev = null;
  }
  function pick(id) {
    if (!st.prev) st.prev = [st.from, st.to, st.gap];
    st.pick = id;
    applyPick();
  }
  // drawPick: unter dem Balken die gelben Knöpfe (wie „Frei …“) und zur Auswahl der Eintrag mit „Ablehnen“
  function drawPick() {
    var box = $('[data-ftm-pick-box]');
    if (!box) return;
    var list = ((st.data && st.data.entries) || []).filter(function (e) { return e.pending; });
    var p = picked();
    box.hidden = !list.length;
    var off = pending > 0 ? ' aria-disabled="true"' : '';
    swap(box, !list.length ? '' : '<div class="ft-chips"><span class="ft-hint">' + esc(T('Zu bestätigen – antippen zum Übernehmen')) + '</span>' + list.map(function (e) {
      return '<button type="button" class="ft-chip is-pend" data-ftm-pick="' + esc(e.id) + '" aria-pressed="' + (st.pick === e.id) + '">' + esc(e.from + '–' + e.to + ' · ' + durText(e.to_min - e.from_min)) + '</button>';
    }).join('') + '</div>' + (!p ? '' : '<div class="ft-sg"><div><b>' + esc(p.from + '–' + p.to) + '</b>' + esc(p.title) + '<small>' + esc(suggText(p.by)) + '</small></div>' +
      '<button type="button" class="btn btn-small" data-ftm-no="' + esc(p.id) + '"' + off + '>' + esc(T('Ablehnen')) + '</button></div>'));
  }
  function draw() {
    drawDays();
    drawPick();
    drawSuggestions();
    var d = st.data, axis = d ? d.axis : [360, 1080], span = Math.max(1, axis[1] - axis[0]);
    var pct = function (m) { return Math.max(0, Math.min(100, (m - axis[0]) / span * 100)); };
    // Zeitumstellungstag: keine Belegung, keine Lücken, keine Minutenflächen – Wanduhr-Minuten sind dort nicht
    // eindeutig. Der Server prüft Überschneidungen beim Buchen.
    var dst = !!(d && d.dst);
    var bad = d && !dst && !picked() ? overlaps(d.busy, st.from, st.to) : false;
    var H = hits();
    var track = $('[data-ftm-track]');
    if (track && dst) rawSet(track, '');
    if (track && !dst) {
      var html = '';
      gaps(d).forEach(function (g) {
        // nur für Maus und Touch: per Tastatur und Vorlesen gelten die Knöpfe „Frei …“ darunter (keine Dopplung)
        html += '<button type="button" class="ft-free-btn" tabindex="-1" aria-hidden="true" data-ftm-gap="' + g[0] + '-' + g[1] + '" style="left:' + pct(g[0]) + '%;width:' + (pct(g[1]) - pct(g[0])) + '%" aria-label="' +
          esc(T('Frei – antippen zum Übernehmen') + ': ' + fmt(g[0]) + '–' + fmt(g[1])) + '" title="' + esc(fmt(g[0]) + '–' + fmt(g[1])) + '"><span>' + esc(T('frei')) + '</span></button>';
      });
      (d ? d.entries : []).forEach(function (e) {
        var b = H.indexOf(e) >= 0, a = pct(e.from_min), z = pct(e.to_min);
        var tag = e.pending ? 'button' : 'div';
        var pick = e.pending ? ' type="button" tabindex="-1" aria-hidden="true" data-ftm-pick="' + esc(e.id) + '" aria-pressed="' + (st.pick === e.id) + '" aria-label="' + esc(e.from + '–' + e.to + ' ' + e.title + ' · ' + suggText(e.by)) + '"' : '';
        html += '<' + tag + pick + ' class="ft-blk' + (b ? ' is-bad' : '') + (e.running ? ' is-run' : '') + (e.pending ? ' is-pend' : '') + '" style="left:' + a + '%;width:' + Math.max(0.6, z - a) + '%" title="' + esc(e.from + '–' + e.to + ' ' + e.title) + '"><span>' + esc(e.pending ? T('offen') : e.title) + '</span></' + tag + '>';
      });
      // die Markierung steht immer da (bei Bis ≤ Von ohne Breite), damit der Aufbau gleich bleibt und die Lückenknöpfe
      // beim Ändern der Auswahl dieselben Knoten bleiben
      html += '<div class="ft-sel' + (bad ? ' is-bad' : '') + '" style="left:' + pct(st.from) + '%;width:' + Math.max(0, st.to > st.from ? pct(st.to) - pct(st.from) : 0) + '%"></div>';
      swap(track, html);
    }
    var ax = $('[data-ftm-axis]');
    if (ax && dst) ax.innerHTML = '';
    if (ax && !dst) {
      var stepH = span > 12 * 60 ? 6 : 3, t = '';
      for (var h = Math.ceil(axis[0] / 60); h * 60 <= axis[1]; h++) if (h % stepH === 0 || h * 60 === axis[0] || h * 60 === axis[1]) t += '<span style="left:' + pct(h * 60) + '%">' + two(h) + ':00</span>';
      ax.innerHTML = t;
    }
    var rows = $('[data-ftm-rows]');
    if (rows && d) {
      swap(rows, d.entries.length ? d.entries.map(function (e) {
        var b = H.indexOf(e) >= 0;
        var when = e.running ? T('seit') + ' ' + e.from + ' (' + (e.terminal ? T('Terminal') : T('läuft')) + ')' : e.from + '–' + e.to;
        var sub = e.pending ? ' · ' + suggText(e.by) : '';
        return '<div class="ft-row' + (b ? ' is-bad' : '') + (e.pending ? ' is-pend' : '') + '"><span class="ft-t">' + esc(when) + '</span><span class="ft-rx">' + esc(e.title) + (e.kind ? ' · ' + esc(e.kind) : '') + esc(sub) + '</span>' + (b ? '<b class="ft-tag">' + esc(T('Überschneidung')) + '</b>' : '') + '</div>';
      }).join('') : '<div class="ft-empty">' + esc(T('Keine Einträge an diesem Tag.')) + '</div>');
    }
    var fr = $('[data-ftm-free]');
    if (fr && !d) rawSet(fr, '');
    if (fr && d) {
      var G = gaps(d);
      if (dst) swap(fr, '<span class="ft-hint">' + esc(T('An diesem Tag ist die Zeit umgestellt – Überschneidungen prüft der Server beim Buchen.')) + '</span>');
      else swap(fr, G.length ? '<span class="ft-hint">' + esc(T('Frei – antippen zum Übernehmen')) + '</span>' + G.map(function (g) {
        return '<button type="button" class="ft-chip is-free" data-ftm-gap="' + g[0] + '-' + g[1] + '" aria-pressed="' + (st.from === g[0] && st.to === g[1]) + '">' + fmt(g[0]) + '–' + fmt(g[1]) + ' · ' + esc(durText(g[1] - g[0])) + '</button>';
      }).join('') : '<span class="ft-hint">' + esc(T('Kein freier Zeitraum mehr an diesem Tag.')) + '</span>');
    }
    [['#ftm-from', 'from'], ['#ftm-to', 'to']].forEach(function (x) {
      var el = $(x[0]);
      if (!el) return;
      if (document.activeElement !== el) el.value = fmt(st[x[1]]);
      el.classList.toggle('is-bad', bad || st.to <= st.from);
      el.setAttribute('aria-invalid', bad || st.to <= st.from ? 'true' : 'false');
    });
    var dur = $('[data-ftm-dur]');
    if (dur) { dur.textContent = st.to <= st.from ? T('Bis liegt vor Von') : durText(st.to - st.from); dur.classList.toggle('is-bad', st.to <= st.from); }
    var now = $('[data-ftm-quick="now"]');
    if (now) now.hidden = !(d && d.today);
    var w = $('[data-ftm-warn]');
    if (w) {
      w.hidden = !bad;
      var wt = bad ? '<i class="ti ti-clock-exclamation" aria-hidden="true"></i><span>' + esc(T('Überschneidet sich mit %s. Bitte Zeit anpassen oder einen freien Zeitraum wählen.').replace('%s', H.map(function (e) {
        return (e.running ? T('seit') + ' ' + e.from : e.from + '–' + e.to) + ' „' + e.title + '“';
      }).join(', ') || T('einer Buchung'))) + '</span>' : '';
      // role="alert" liest jede Änderung vor – nur schreiben, wenn sich der Text ändert (nicht bei jedem Tastendruck)
      if (w.__ftmText !== wt) { w.innerHTML = wt; w.__ftmText = wt; }
    }
    $$('[data-ftm-kind]').forEach(function (b) { b.setAttribute('aria-checked', String(b.dataset.ftmKind === st.kind)); b.tabIndex = b.dataset.ftmKind === st.kind ? 0 : -1; });
    $$('[data-ftm-pane]').forEach(function (p) { p.hidden = p.dataset.ftmPane !== st.kind; });
    var nl = $('[data-ftm-note-label]');
    if (nl) nl.textContent = st.kind === 'other' && !activity() ? T('Beschreibung (Pflicht)') : T('Notiz (optional)');
    var what = $('[aria-labelledby="ftm-l-what"]');
    if (what) what.hidden = !!picked();
    var book = $('[data-ftm-book]'), why = reason();
    if (book) {
      if (book.__ftmLabel == null) book.__ftmLabel = book.textContent;
      var label = picked() ? T('Bestätigen') : book.__ftmLabel;
      if (book.textContent !== label) book.textContent = label;
      book.__ftmConfirm = !!picked();
      book.setAttribute('aria-disabled', why ? 'true' : 'false');
      if (why) book.title = why; else book.removeAttribute('title');
    }
    var undo = $('[data-ftm-undo]');
    if (undo) { undo.hidden = !st.last; undo.setAttribute('aria-disabled', pending > 0 ? 'true' : 'false'); }
    // nach einer Buchung ist nichts mehr abzubrechen: „Schließen“ (lädt die Seite neu)
    var cancel = $('.frame-dialog-bar [data-time-close]');
    if (cancel) cancel.textContent = st.booked ? T('Schließen') : T('Abbrechen');
  }

  // ── Listen (Vorgang, IT) ──────────────────────────────────────
  function kindInfo(kind) {
    var mod = kind === 'maintenance' ? 'maintenance_task' : kind;
    var k = (window.PDH_BOOT && window.PDH_BOOT.kinds && window.PDH_BOOT.kinds[mod]) || {};
    return { icon: k.icon || '', label: T(k.label || kind) };
  }
  function drawList(kind, items, empty) {
    var box = $('[data-ftm-list="' + kind + '"]');
    if (!box) return;
    if (!items.length) { swap(box, '<div class="ft-empty">' + esc(empty) + '</div>'); return; }
    swap(box, (kind === 'ref' && !($('[data-ftm-q="ref"]') || {}).value ? '<div class="ft-hint ft-list-h">' + esc(T('Meine offenen Vorgänge')) + '</div>' : '') + items.map(function (o) {
      var on = st.sel[kind] && st.sel[kind].id === o.id;
      var sub, ic = '';
      if (kind === 'ref') { var ki = kindInfo(o.kind); ic = ki.icon ? '<i class="ti ' + esc(ki.icon) + '" aria-hidden="true"></i>' : ''; sub = [ki.label, o.status, o.infra].filter(Boolean).join(' · '); } else { sub = o.infra || ''; }
      return '<button type="button" class="ft-it" data-ftm-item="' + esc(o.id) + '" aria-pressed="' + !!on + '">' + ic + '<span><b>' + esc(o.title) + '</b>' + (sub ? '<small>' + esc(sub) + '</small>' : '') + '</span></button>';
    }).join(''));
    box.__items = items;
  }
  function loadList(kind) {
    var q = (($('[data-ftm-q="' + kind + '"]') || {}).value || '').trim();
    var url = kind === 'ref' ? '/time/refs?q=' + encodeURIComponent(q) : '/time/it-assets?q=' + encodeURIComponent(q);
    var box = $('[data-ftm-list="' + kind + '"]');
    var my = ++listSeq[kind], win = winSeq;
    // ein Zeichen reicht nicht für die Suche: Liste leeren, laufende Antwort verwerfen
    if (kind === 'ref' && q.length === 1) { if (box) { box.__items = null; rawSet(box, ''); } return; }
    var stale = function () { return my !== listSeq[kind] || win !== winSeq; };
    if (box && !box.__items) rawSet(box, '<div class="ft-empty">' + esc(T('Lädt …')) + '</div>');
    fetch(url, { credentials: 'same-origin', pdhQuiet: true }).then(function (r) {
      if (stale()) return null;
      if (kind === 'it' && r.status === 403) { st.itDenied = true; if (box) { box.__items = null; rawSet(box, '<div class="ft-empty is-bad">' + esc(T('Für IT-Geräte fehlt dir das Recht.')) + '</div>'); } draw(); return null; }
      if (!r.ok) return readErr(r).then(function (m) { throw new Error(m); });
      return r.json();
    }).then(function (j) {
      if (!j || stale()) return;
      drawList(kind, j.data || [], T('Kein Treffer – oben anders suchen oder „Sonstiges“ wählen.'));
    }).catch(function (e) {
      if (stale()) return;
      if (box) rawSet(box, '<div class="ft-empty is-bad">' + esc(String(e && e.message || e)) + '</div>');
    });
  }
  // ── Anlagen-Picker: der Baum lädt einmal beim ersten Wählen und gilt für beide ──
  function pickerRoot(kind) { return $('[data-ftm-pane="' + kind + '"] [data-infra-picker]'); }
  function ensureTree(kind) {
    var root = pickerRoot(kind);
    if (!root || root.__infraTree || typeof window.loadInfraPicker !== 'function') return;
    if (!treeP) {
      // loadInfraPicker fängt Fehler selbst ab: ohne Baum gilt der Versuch als gescheitert, der nächste lädt neu
      var p = treeP = window.loadInfraPicker(root).then(function () {
        var tree = root.__infraTree || null;
        if (!tree && treeP === p) treeP = null;
        return tree;
      });
      return;
    }
    treeP.then(function (tree) {
      if (!tree) { if (!treeP) ensureTree(kind); return; }
      if (root.__infraTree) return;
      root.__infraTree = tree; root.__infraTypeView = null; root.__infraCCView = null;
      if (typeof window.infraPickerReset === 'function') window.infraPickerReset(root);
    });
  }
  function setKind(kind) {
    st.kind = kind;
    if (kind === 'ref' || kind === 'it') { var box = $('[data-ftm-list="' + kind + '"]'); if (box && !box.__items) loadList(kind); }
    if (kind === 'plant' || kind === 'fleet') ensureTree(kind);
    draw();
  }

  // ── Buchen, Rückgängig, Schließen ─────────────────────────────
  function fields() {
    var f = { started_at: stamp(st.day, st.from), ended_at: stamp(st.day, st.to) };
    var note = (($('#ftm-note') || {}).value || '').trim();
    var s = st.sel[st.kind];
    switch (st.kind) {
      case 'ref': f.ref_type = s.kind; f.ref_id = s.id; f.ref_title = '1'; f.description = note; break;
      case 'plant': case 'fleet': f.target_kind = 'plant'; f.infrastructure_id = s.id; f.description = note; break;
      case 'it': f.target_kind = 'it_asset'; f.it_asset_id = s.id; f.description = note; break;
      default: f.target_kind = 'other'; f.description = note;
    }
    var act = activity();
    if (act) {
      f.activity_id = act.id;
      // „Sonstiges“ ohne Text: die Tätigkeit ist die Beschreibung (wie bisher im Formular der Zeitbuchungen)
      if (st.kind === 'other' && !note) f.description = act.label;
    }
    // die versteckten Felder des Formulars zeigen, was gesendet wird
    Object.keys(f).forEach(function (k) { var el = form.querySelector('input[type="hidden"][name="' + k + '"]'); if (el) el.value = f[k]; });
    return f;
  }
  function selLabel() {
    var s = st.sel[st.kind];
    if (st.kind === 'other') return (($('#ftm-note') || {}).value || '').trim();
    return s ? s.title : '';
  }
  function book() {
    var p = picked();
    if (p) { decide(p.id, true); return; }
    // Stand beim Antippen noch „Bestätigen“ da (Uhrzeit gerade geändert, noch nicht neu gezeichnet): nie buchen
    var btn = $('[data-ftm-book]');
    if (btn && btn.__ftmConfirm) { draw(); return; }
    var why = reason();
    if (why) { say(why, true); if (why === T('Überschneidung')) { var w = $('[data-ftm-warn]'); if (w && w.scrollIntoView) w.scrollIntoView({ block: 'nearest' }); } return; }
    if (typeof window.pdhFormPost !== 'function') return;
    var f = fields(), from = st.from, to = st.to, label = selLabel();
    var win = winSeq, cur = st, day = st.day;
    jobStart(); draw();
    status('busy', T('Buche …'));
    window.pdhFormPost('/time/manual-web', f).then(function (r) {
      // eine Buchung, die der Server angenommen hat, bleibt – auch wenn das Fenster inzwischen zu war
      pageStale = true;
      var id = r.headers.get('X-PDH-Time-Id') || null;
      if (win !== winSeq) return null;
      cur.last = id;
      cur.booked = true;
      var n = typeof window.pdhNoticeText === 'function' ? window.pdhNoticeText(r.headers.get('X-PDH-Notice')) : '';
      cur.lastMsg = T('Gebucht: %s').replace('%s', fmt(from) + '–' + fmt(to) + ' · ' + durText(to - from) + (label ? ' · ' + label : ''));
      say(cur.lastMsg + (n ? ' ' + n : ''), false);
      status('ok', cur.lastMsg);
      var note = $('#ftm-note'); if (note) note.value = '';
      return loadDay(cur.day);
    }).catch(function (e) {
      if (win !== winSeq) return null;
      var m = String(e && e.message || e);
      say(m, true);
      status('error', T('Nicht gebucht'), m);
      return loadDay(cur.day, true);
    }).then(jobDone(), jobDone());
  }
  function undo() {
    if (!st.last || pending > 0) return;
    var id = st.last, win = winSeq, cur = st;
    jobStart(); draw();
    fetch('/time/' + encodeURIComponent(id) + '/delete-web', { method: 'DELETE', credentials: 'same-origin', pdhQuiet: true }).then(function (r) {
      if (!r.ok) return readErr(r).then(function (m) { throw new Error(m); });
      if (win !== winSeq) return null;
      // nur dieselbe Buchung zurücknehmen lassen – eine neuere bleibt „Rückgängig“-fähig
      if (cur.last === id) cur.last = null;
      cur.lastMsg = T('Buchung zurückgenommen.');
      say(cur.lastMsg, false);
      status('ok', cur.lastMsg);
      return loadDay(cur.day, true);
    }).catch(function (e) {
      if (win !== winSeq) return null;
      var m = String(e && e.message || e); say(m, true); status('error', T('Nicht ausgeführt'), m);
    }).then(jobDone(), jobDone());
  }
  function onClose() {
    // läuft noch ein Aufruf, wartet das Schließen auf ihn (jobEnd lädt dann neu, wenn gebucht wurde)
    if (pending > 0) { closePending = true; return; }
    reloadIfBooked();
  }
  function setTimeState(k, m) {
    unpick(false);
    st[k] = clampMin(m);
    if (st.gap && (st.from < st.gap[0] || st.from >= st.gap[1] || st.to > st.gap[1])) st.gap = null;
  }
  function setTime(k, m) { setTimeState(k, m); draw(); }
  function later(fn) { if (typeof requestAnimationFrame === 'function') requestAnimationFrame(fn); else setTimeout(fn, 0); }

  function bind() {
    dlg = document.getElementById('frame-time-manual');
    form = dlg ? dlg.querySelector('form[data-time-manual]') : null;
    if (!form || form.__ftm) return;
    form.__ftm = true;
    form.addEventListener('submit', function (e) { e.preventDefault(); e.stopPropagation(); book(); });
    form.addEventListener('click', function (e) {
      var b = e.target.closest('button');
      if (!b || !form.contains(b)) return;
      if (b.hasAttribute('data-time-close')) { if (dlg.open) dlg.close(); return; }
      // Tageswechsel ist gesperrt, solange eine Buchung oder ein Rückgängig läuft
      if (b.dataset.ftmDay) { if (!b.disabled && pending === 0 && b.dataset.ftmDay !== st.day) { say(''); unpick(false); loadDay(b.dataset.ftmDay); } return; }
      if (b.dataset.ftmSgDay) { if (pending > 0) return; if (b.dataset.ftmSgDay !== st.day) { say(''); unpick(false); st.pick = b.dataset.ftmSg; loadDay(b.dataset.ftmSgDay); } else { pick(b.dataset.ftmSg); draw(); } return; }
      if (b.dataset.ftmPick) { if (st.pick === b.dataset.ftmPick) unpick(true); else pick(b.dataset.ftmPick); draw(); return; }
      if (b.dataset.ftmOk) { decide(b.dataset.ftmOk, true); return; }
      if (b.dataset.ftmNo) { decide(b.dataset.ftmNo, false); return; }
      if (b.dataset.ftmWeek) {
        if (b.disabled || pending > 0) return;
        var target = addDays(st.day, +b.dataset.ftmWeek);
        if (target > st.today) target = st.today;
        say(''); unpick(false); loadDay(target); return;
      }
      if (b.dataset.ftmGap) { if (st.loading || !st.data) return; unpick(false); var g = b.dataset.ftmGap.split('-').map(Number), p = pickGap(g); st.from = p.from; st.to = p.to; st.gap = p.gap; draw(); return; }
      if (b.dataset.ftmStep) { var s = b.dataset.ftmStep.split(':'); setTime(s[0], st[s[0]] + (+s[1])); return; }
      if (b.dataset.ftmQuick) {
        var q = b.dataset.ftmQuick;
        if (q === 'now' && !(st.data && st.data.today)) return;
        unpick(false);
        st.to = quickTo(st.from, q === 'now' ? 'now' : +q, st.gap, st.data ? st.data.now_min : st.to);
        if (st.gap && st.to > st.gap[1]) st.gap = null;
        draw(); return;
      }
      if (b.dataset.ftmKind) { setKind(b.dataset.ftmKind); return; }
      if (b.dataset.ftmItem) {
        var list = b.closest('[data-ftm-list]'), kind = list.dataset.ftmList;
        var it = (list.__items || []).filter(function (o) { return o.id === b.dataset.ftmItem; })[0] || null;
        st.sel[kind] = it;
        drawList(kind, list.__items || [], '');
        draw(); return;
      }
      if (b.hasAttribute('data-ftm-undo')) { undo(); return; }
    });
    // Grobauswahl als Radiogruppe: Pfeiltasten wechseln
    form.addEventListener('keydown', function (e) {
      // Enter in der Suche bucht nicht, sondern wählt den ersten Treffer
      if (e.key === 'Enter' && e.target.dataset && e.target.dataset.ftmQ) {
        e.preventDefault();
        var first = $('[data-ftm-list="' + e.target.dataset.ftmQ + '"] [data-ftm-item]');
        if (first) first.click();
        return;
      }
      // im Anlagen-Picker fängt pdh-app.js Enter ab; sonst bucht Enter nur auf der Taste „Buchen“
      if (e.key === 'Enter' && e.target.closest && e.target.closest('[data-infra-picker]')) return;
      var b = e.target.closest && e.target.closest('[data-ftm-kind]');
      if (b && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
        var all = $$('[data-ftm-kind]'), i = all.indexOf(b) + (e.key === 'ArrowRight' ? 1 : -1);
        var n = all[(i + all.length) % all.length];
        e.preventDefault(); setKind(n.dataset.ftmKind); n.focus();
      }
    });
    [['#ftm-from', 'from'], ['#ftm-to', 'to']].forEach(function (x) {
      var el = $(x[0]);
      if (!el) return;
      el.addEventListener('focus', function () { try { el.select(); } catch (e) {} });
      el.addEventListener('keydown', function (e) {
        if (e.key === 'ArrowUp' || e.key === 'ArrowDown') { e.preventDefault(); setTime(x[1], st[x[1]] + (e.key === 'ArrowUp' ? STEP : -STEP)); el.value = fmt(st[x[1]]); try { el.select(); } catch (er) {} }
        else if (e.key === 'Enter') { e.preventDefault(); el.blur(); }
      });
      // Wert sofort übernehmen, gezeichnet wird erst im nächsten Bild: so wird der Klick auf einen Knopf (pointerup) noch
      // zugestellt. Die Knöpfe bleiben beim Neuzeichnen dieselben Knoten (swap gleicht nur Merkmale ab).
      el.addEventListener('blur', function () {
        var m = parseTime(el.value), changed = false;
        if (m !== null && clampMin(m) !== st[x[1]]) { setTimeState(x[1], m); changed = true; }
        el.value = fmt(st[x[1]]);
        if (changed) later(draw);
      });
    });
    form.addEventListener('input', function (e) {
      var q = e.target.dataset && e.target.dataset.ftmQ;
      if (q) {
        // Antworten der vorigen Eingabe sofort verwerfen (nicht erst nach der Entprellzeit); bei einem Zeichen Liste leeren
        listSeq[q]++;
        if (q === 'ref' && (e.target.value || '').trim().length === 1) { var lb = $('[data-ftm-list="ref"]'); if (lb) { lb.__items = null; rawSet(lb, ''); } }
        clearTimeout(qTimer); qTimer = setTimeout(function () { st.sel[q] = null; loadList(q); draw(); }, 250); return; }
      if (e.target.id === 'ftm-note' || e.target.id === 'ftm-activity') draw();
    });
    // Auswahl im Anlagen-Picker (verstecktes Feld meldet change)
    [['ftm-plant-id', 'ftm-plant-label', 'plant'], ['ftm-fleet-id', 'ftm-fleet-label', 'fleet']].forEach(function (x) {
      var el = document.getElementById(x[0]);
      if (!el) return;
      el.addEventListener('change', function () {
        var lab = document.getElementById(x[1]);
        st.sel[x[2]] = el.value ? { id: el.value, title: lab ? lab.textContent.trim() : '' } : null;
        draw();
      });
    });
    dlg.addEventListener('close', onClose);
  }

  api.open = function () {
    bind();
    if (!dlg || !form) return;
    winSeq++; closePending = false; // Antworten des vorigen Fensters gelten nicht mehr
    reset();
    var note = $('#ftm-note'); if (note) note.value = '';
    var act = $('#ftm-activity'); if (act) act.value = '';
    $$('[data-ftm-q]').forEach(function (q) { q.value = ''; });
    $$('[data-ftm-list]').forEach(function (l) { l.__items = null; rawSet(l, ''); });
    ['plant', 'fleet'].forEach(function (k) {
      var r = pickerRoot(k);
      if (r && typeof window.clearInfraPicker === 'function') window.clearInfraPicker(r);
      else { var el = document.getElementById('ftm-' + k + '-id'); if (el) el.value = ''; }
      // Suchtext und aufgeklappte Äste vom letzten Mal verwerfen (infraPickerReset klappt neu auf und zeichnet)
      if (r) {
        [].slice.call(r.querySelectorAll('[data-infra-filter]')).forEach(function (q) { q.value = ''; });
        if (r.__infraTree && typeof window.infraPickerReset === 'function') window.infraPickerReset(r);
      }
    });
    var sg = $('[data-ftm-sugg]'); if (sg) sg.hidden = true;
    say('');
    if (typeof dlg.showModal === 'function' && !dlg.open) dlg.showModal();
    setKind('ref');
    loadDay(st.today);
  };
  function init() { serverOffset(); bind(); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init); else init();
})();

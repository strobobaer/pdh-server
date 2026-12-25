// Rastermodus (Baum und Detail Paket 4, raster_layout.go) – nur auf Seiten mit Baum im neuen
// Rahmen geladen, wenn die Person die Seite anordnen darf. Baum, Inhalt und Bausteine liegen auf
// einem Raster mit zwölf Spalten; „Ansicht › Seite anordnen“ startet die Bearbeitung: ziehen
// (Maus und Berührung), Größe an der Ecke ändern, ausblenden; mit der Tastatur verschieben die
// Pfeiltasten, Umschalt und Pfeiltasten ändern die Größe, Entf blendet aus. Jeder Schritt läuft
// über pdh-edit.js (Rückgängig, Nachfrage vor dem Verlassen). Gespeichert wird je Seite und
// Person; die Firmenvorgabe nur mit dem Recht. Daten im Block #pdh-raster (frame.gohtml).
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var COLS = 12, MAXR = 12;
  var boot = null, wt = document.querySelector('.wt');
  try { boot = JSON.parse(document.getElementById('pdh-raster').textContent); } catch (e) { boot = null; }
  if (!boot || !wt || !boot.defs || !boot.blocks) return;

  var defs = {}, order = [];
  boot.defs.forEach(function (d) { defs[d.key] = d; order.push(d.key); });
  function norm(b) { return { key: String(b.key), col: b.col | 0, row: b.row | 0, span: b.span | 0, height: b.height | 0, hidden: !!b.hidden }; }
  function copy(l) { return (l || []).map(norm); }
  function same(a, b) { return JSON.stringify(copy(a)) === JSON.stringify(copy(b)); }
  function find(l, key) { for (var i = 0; i < l.length; i++) if (l[i].key === key) return l[i]; return null; }
  function clamp(v, lo, hi) { return v < lo ? lo : v > hi ? hi : v; }

  // pack: gleiche Regeln wie rasterPack in raster_layout.go – erst der bewegte Baustein (first),
  // dann der Inhalt, dann nach Lage; belegt → schmaler/niedriger an Ort und Stelle → erster
  // freier Platz → Mindestgröße → ausgeblendet.
  function pack(list, first) {
    var work = [];
    list.forEach(function (x) {
      var d = defs[x.key];
      if (!d) return;
      var b = norm(x);
      b.span = clamp(b.span, d.minSpan, COLS);
      b.height = clamp(b.height, d.minHeight, MAXR);
      b.col = clamp(b.col, 1, COLS - b.span + 1);
      b.row = clamp(b.row, 1, MAXR - b.height + 1);
      if (d.fixed) b.hidden = false;
      work.push(b);
    });
    var prio = function (b) { return first && b.key === first ? 0 : defs[b.key].fixed ? 1 : 2; };
    var idx = work.map(function (_, i) { return i; });
    idx.sort(function (a, c) {
      var x = work[a], y = work[c];
      return (prio(x) - prio(y)) || (x.row - y.row) || (x.col - y.col) || (a - c);
    });
    var g = [];
    for (var r = 0; r <= MAXR; r++) { g.push([]); for (var c = 0; c <= COLS; c++) g[r].push(false); }
    function fits(r, c, s, h) {
      if (r < 1 || c < 1 || c + s - 1 > COLS || r + h - 1 > MAXR) return false;
      for (var y = r; y < r + h; y++) for (var x = c; x < c + s; x++) if (g[y][x]) return false;
      return true;
    }
    function take(r, c, s, h) { for (var y = r; y < r + h; y++) for (var x = c; x < c + s; x++) g[y][x] = true; }
    function free(s, h) {
      for (var r = 1; r + h - 1 <= MAXR; r++) for (var c = 1; c + s - 1 <= COLS; c++) if (fits(r, c, s, h)) return [r, c];
      return null;
    }
    // erst an Ort und Stelle schmaler bzw. niedriger (Nachbar weicht zur Seite aus)
    function shrink(b, d) {
      for (var h = b.height; h >= d.minHeight; h--)
        for (var s = b.span; s >= d.minSpan; s--)
          for (var c = b.col; c + s <= b.col + b.span; c++) if (fits(b.row, c, s, h)) return [s, c, h];
      return null;
    }
    idx.forEach(function (i) {
      var b = work[i], d = defs[b.key], p;
      if (b.hidden) return;
      if (!fits(b.row, b.col, b.span, b.height)) {
        if ((p = shrink(b, d))) { b.span = p[0]; b.col = p[1]; b.height = p[2]; }
        else if ((p = free(b.span, b.height))) { b.row = p[0]; b.col = p[1]; }
        else if ((p = free(d.minSpan, d.minHeight))) { b.row = p[0]; b.col = p[1]; b.span = d.minSpan; b.height = d.minHeight; }
        else if (d.fixed) { b.row = 1; b.col = 1; }
        else { b.hidden = true; return; }
      }
      take(b.row, b.col, b.span, b.height);
    });
    var out = [];
    order.forEach(function (k) { var b = find(work, k); if (b) out.push(b); });
    return out;
  }
  // Bausteine, die zum Inhalt gehören (kein Zusatzbaustein); Stammseiten teilen den Inhalt in Kopf, Info und Allgemein
  var CONTENT = { tree: 1, detail: 1, kopf: 1, info: 1, allgemein: 1 };
  var SPLIT = { kopf: 1, info: 1, allgemein: 1 }; // Bausteine ohne eigenes Element unter .wt (pdh-stamm.js zerlegt den Inhalt)
  function union(l) {
    var u = null;
    l.forEach(function (b) {
      if (b.hidden || (b.key !== 'kopf' && b.key !== 'info' && b.key !== 'allgemein')) return;
      if (!u) { u = { c1: b.col, r1: b.row, c2: b.col + b.span, r2: b.row + b.height }; return; }
      u.c1 = Math.min(u.c1, b.col); u.r1 = Math.min(u.r1, b.row);
      u.c2 = Math.max(u.c2, b.col + b.span); u.r2 = Math.max(u.r2, b.row + b.height);
    });
    return u ? { col: u.c1, row: u.r1, span: u.c2 - u.c1, height: u.r2 - u.r1 } : null;
  }
  function rowsUsed(l) { var n = 1; l.forEach(function (b) { if (!b.hidden && b.row + b.height - 1 > n) n = b.row + b.height - 1; }); return n; }

  var layout = pack(copy(boot.blocks), ''), editing = false, origClass = '', origStyle = null;
  var handles = {}, live = null;

  function blockEl(key) {
    var kids = wt.children;
    for (var i = 0; i < kids.length; i++) if (kids[i].getAttribute('data-block') === key) return kids[i];
    return null;
  }
  function posText(b) {
    return T('Spalte') + ' ' + b.col + ', ' + T('Zeile') + ' ' + b.row + ', ' + T('Breite') + ' ' + b.span + ', ' + T('Höhe') + ' ' + b.height;
  }
  // apply: Lage aller Bausteine an .wt (Klassen und CSS-Variablen), Griffe und Menüeinträge nachführen
  function apply() {
    wt.classList.add('wt-raster');
    wt.classList.toggle('wt-rextra', layout.some(function (b) { return !b.hidden && !CONTENT[b.key]; }));
    order.forEach(function (k) {
      wt.classList.remove('wt-rno-' + k);
      wt.style.removeProperty('--rb-' + k + '-c');
      wt.style.removeProperty('--rb-' + k + '-r');
    });
    layout.forEach(function (b) {
      if (b.hidden) { wt.classList.add('wt-rno-' + b.key); return; }
      wt.style.setProperty('--rb-' + b.key + '-c', b.col + ' / span ' + b.span);
      wt.style.setProperty('--rb-' + b.key + '-r', b.row + ' / span ' + b.height);
    });
    // Stammseite: der ungeteilte Inhalt (Liste ohne gewählten Eintrag) füllt das Rechteck von Kopf, Info und Allgemein
    var u = union(layout);
    if (u) {
      wt.style.setProperty('--rb-detail-c', u.col + ' / span ' + u.span);
      wt.style.setProperty('--rb-detail-r', u.row + ' / span ' + u.height);
    }
    if (typeof CustomEvent === 'function' && typeof document.dispatchEvent === 'function') {
      document.dispatchEvent(new CustomEvent('pdh:raster', { detail: { editing: editing } })); // pdh-stamm.js: Info leer = Allgemein breiter
    }
    var used = rowsUsed(layout);
    wt.style.setProperty('--wt-rows', String(editing ? Math.min(MAXR, used + 1) : used));
    layout.forEach(function (b) {
      var h = handles[b.key];
      if (!h) return;
      h.hidden = b.hidden;
      h.querySelector('.wt-rh-pos').textContent = b.col + '/' + b.row + ' · ' + b.span + '×' + b.height;
      h.setAttribute('aria-label', defs[b.key].label + ': ' + posText(b) + '. ' + T('Pfeiltasten verschieben, Umschalt und Pfeiltasten ändern die Größe, Entf blendet aus.'));
    });
    [].forEach.call(document.querySelectorAll('[data-ribbon-action="raster-toggle"]'), function (el) {
      var b = find(layout, el.getAttribute('data-ribbon-arg'));
      var on = !!b && !b.hidden;
      el.classList.toggle('on', on);
      if (on) el.setAttribute('aria-pressed', 'true'); else el.removeAttribute('aria-pressed');
    });
  }
  function say(msg) { if (live) live.textContent = msg; }
  function status(kind, msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg); }

  // change: neuer Stand als Schritt (Rückgängig stellt den vorigen her)
  function change(next, label, before) {
    var prev = before || copy(layout);
    if (same(prev, next)) { layout = copy(next); apply(); return false; }
    layout = copy(next); apply();
    if (window.pdhEdit) window.pdhEdit.step(label, function () { layout = copy(prev); apply(); say(T('Rückgängig') + ': ' + label); });
    return true;
  }

  // ── Griffe ──────────────────────────────────────────────────────
  function makeHandle(key) {
    var d = defs[key];
    var h = document.createElement('div');
    h.className = 'wt-rh'; h.setAttribute('data-rh', key); h.tabIndex = 0;
    h.setAttribute('role', 'group'); h.setAttribute('aria-roledescription', T('Baustein'));
    var bar = document.createElement('div'); bar.className = 'wt-rh-bar';
    var ic = document.createElement('i'); ic.className = 'ti ti-grip-vertical'; ic.setAttribute('aria-hidden', 'true');
    var name = document.createElement('span'); name.className = 'wt-rh-name'; name.textContent = d.label;
    var pos = document.createElement('span'); pos.className = 'wt-rh-pos';
    var x = document.createElement('button'); x.type = 'button'; x.className = 'wt-rh-x'; x.tabIndex = -1;
    x.title = d.fixed ? T('Der Inhalt bleibt immer sichtbar.') : T('Ausblenden');
    x.setAttribute('aria-label', x.title); x.disabled = !!d.fixed;
    x.innerHTML = '<i class="ti ti-eye-off" aria-hidden="true"></i>';
    x.addEventListener('click', function (e) { e.stopPropagation(); hide(key); });
    bar.appendChild(ic); bar.appendChild(name); bar.appendChild(pos); bar.appendChild(x);
    var size = document.createElement('span'); size.className = 'wt-rh-size'; size.title = T('Größe ändern'); size.setAttribute('aria-hidden', 'true');
    size.innerHTML = '<i class="ti ti-arrows-diagonal-2" aria-hidden="true"></i>';
    h.appendChild(bar); h.appendChild(size);
    h.addEventListener('pointerdown', function (e) { startDrag(e, key, e.target.closest('.wt-rh-size') ? 'size' : 'move'); });
    h.addEventListener('keydown', function (e) { keyMove(e, key); });
    return h;
  }

  // Maße einer Rasterzelle (Spalten- und Zeilenabstand einbezogen)
  function metrics() {
    var cs = getComputedStyle(wt), r = wt.getBoundingClientRect();
    var pl = parseFloat(cs.paddingLeft) || 0, pr = parseFloat(cs.paddingRight) || 0, pt = parseFloat(cs.paddingTop) || 0;
    var cg = parseFloat(cs.columnGap) || 0, rg = parseFloat(cs.rowGap) || 0;
    var rows = parseInt(cs.getPropertyValue('--wt-rows'), 10) || rowsUsed(layout);
    var rowsEl = (cs.gridTemplateRows || '').split(' ').filter(Boolean);
    var rowH = rowsEl.length ? parseFloat(rowsEl[0]) : (wt.scrollHeight - pt) / rows;
    return { col: (r.width - pl - pr + cg) / COLS, row: (rowH || 96) + rg };
  }

  var drag = null;
  function startDrag(e, key, mode) {
    if (!editing || e.button > 0 || e.target.closest('.wt-rh-x')) return;
    var b = find(layout, key);
    if (!b) return;
    e.preventDefault();
    var h = handles[key];
    h.focus({ preventScroll: true });
    drag = { key: key, mode: mode, x: e.clientX, y: e.clientY, from: copy(layout), b: norm(b), m: metrics(), id: e.pointerId };
    h.classList.add('drag');
    try { h.setPointerCapture(e.pointerId); } catch (err) {}
    h.addEventListener('pointermove', onMove);
    h.addEventListener('pointerup', endDrag);
    h.addEventListener('pointercancel', endDrag);
  }
  function onMove(e) {
    if (!drag || e.pointerId !== drag.id) return;
    var dc = Math.round((e.clientX - drag.x) / drag.m.col), dr = Math.round((e.clientY - drag.y) / drag.m.row);
    var next = copy(drag.from), b = find(next, drag.key);
    if (drag.mode === 'size') { b.span = drag.b.span + dc; b.height = drag.b.height + dr; }
    else { b.col = drag.b.col + dc; b.row = drag.b.row + dr; }
    layout = pack(next, drag.key);
    apply();
  }
  function endDrag(e) {
    if (!drag || e.pointerId !== drag.id) return;
    var h = handles[drag.key], d = drag;
    drag = null;
    h.classList.remove('drag');
    h.removeEventListener('pointermove', onMove);
    h.removeEventListener('pointerup', endDrag);
    h.removeEventListener('pointercancel', endDrag);
    var label = d.mode === 'size' ? T('Größe geändert') : T('Baustein verschoben');
    if (change(layout, label, d.from)) say(defs[d.key].label + ': ' + posText(find(layout, d.key)));
  }

  function keyMove(e, key) {
    if (!editing) return;
    var dx = 0, dy = 0;
    switch (e.key) {
      case 'ArrowLeft': dx = -1; break;
      case 'ArrowRight': dx = 1; break;
      case 'ArrowUp': dy = -1; break;
      case 'ArrowDown': dy = 1; break;
      case 'Delete': case 'Backspace': e.preventDefault(); hide(key); return;
      default: return;
    }
    e.preventDefault();
    var next = copy(layout), b = find(next, key);
    if (!b) return;
    if (e.shiftKey) { b.span += dx; b.height += dy; } else { b.col += dx; b.row += dy; }
    var packed = pack(next, key);
    if (change(packed, e.shiftKey ? T('Größe geändert') : T('Baustein verschoben'))) say(defs[key].label + ': ' + posText(find(layout, key)));
    else say(defs[key].label + ': ' + T('Weiter geht es nicht.'));
  }

  function hide(key) {
    var d = defs[key];
    if (!editing || !d || d.fixed) { if (d && d.fixed) status('ok', T('Der Inhalt bleibt immer sichtbar.')); return; }
    var next = copy(layout), b = find(next, key);
    if (!b || b.hidden) return;
    b.hidden = true;
    if (change(pack(next, ''), T('Baustein ausgeblendet'))) {
      say(d.label + ': ' + T('ausgeblendet'));
      var det = handles.detail || handles.kopf;
      if (det) det.focus({ preventScroll: true }); // Fokus nicht verlieren
    }
  }

  // ── Bearbeitung ─────────────────────────────────────────────────
  function post(url, body) {
    return fetch(url, { method: 'POST', credentials: 'same-origin', pdhQuiet: true, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { if (!r.ok || !j.success) throw new Error(j.error || ('HTTP ' + r.status)); return true; }); })
      .catch(function (e) {
        if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('error', T('Nicht gespeichert'), null, String(e && e.message || e));
        return false;
      });
  }
  function noteAfterReload(msg) {
    if (typeof window.pdhRememberNote === 'function') { window.pdhRememberNote(msg); return; }
    try { sessionStorage.setItem('pdh_frame_note', JSON.stringify({ t: Date.now(), m: String(msg) })); } catch (e) {}
  }
  var MQ = '(max-width:1023px)';
  function small() { return !!(window.matchMedia && window.matchMedia(MQ).matches); } // Raster erst ab 1024 px (worktree.css)

  // ask: Rückfrage im PDH-Dialog (wie „Änderungen speichern?“ in pdh-edit.js) – Esc, Klick daneben
  // und „Abbrechen“ heißen nein. Ohne Seite (Tests) bzw. ohne DOM: window.confirm.
  function ask(question, yes) {
    if (!document.body || typeof document.createElement !== 'function' || document.querySelector('.fe-ask')) {
      return Promise.resolve(typeof window.confirm === 'function' ? !!window.confirm(question) : false);
    }
    return new Promise(function (resolve) {
      var back = document.createElement('div'); back.className = 'fe-back';
      var box = document.createElement('div'); box.className = 'frame-dialog fe-ask';
      box.setAttribute('role', 'dialog'); box.setAttribute('aria-modal', 'true'); box.setAttribute('aria-label', T('Seitenaufbau'));
      var h = document.createElement('h2'); h.textContent = T('Seitenaufbau'); box.appendChild(h);
      var p = document.createElement('p'); p.textContent = question; box.appendChild(p);
      var bar = document.createElement('div'); bar.className = 'frame-dialog-bar';
      var no = document.createElement('button'); no.type = 'button'; no.className = 'btn'; no.textContent = T('Abbrechen');
      var ok = document.createElement('button'); ok.type = 'button'; ok.className = 'btn btn-primary'; ok.textContent = yes;
      bar.appendChild(no); bar.appendChild(ok); box.appendChild(bar);
      var done = false;
      function end(v) {
        if (done) return;
        done = true; box.remove(); back.remove(); document.removeEventListener('keydown', esc, true);
        resolve(v);
      }
      function esc(e) { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); end(false); } }
      no.onclick = function () { end(false); };
      back.onclick = function () { end(false); };
      ok.onclick = function () { end(true); };
      document.addEventListener('keydown', esc, true);
      document.body.appendChild(back); document.body.appendChild(box);
      no.focus();
    });
  }

  function enter() {
    origClass = wt.className; origStyle = wt.getAttribute('style'); // Stand vor der Bearbeitung (auch eine Breite vom Griff)
    editing = true;
    document.documentElement.classList.add('pdh-raster-edit');
    wt.classList.add('wt-redit');
    order.forEach(function (k) {
      var el = blockEl(k);
      if (el) el.setAttribute('inert', '');
      if (!handles[k] && (el || SPLIT[k])) { handles[k] = makeHandle(k); wt.appendChild(handles[k]); }
    });
    if (defs.kopf) { var mn = wt.querySelector('.wt-main'); if (mn) mn.setAttribute('inert', ''); } // Stammseite: Kopf, Info und Allgemein liegen darin
    if (!live) { live = document.createElement('div'); live.className = 'wt-rlive'; live.setAttribute('aria-live', 'polite'); wt.appendChild(live); }
    apply();
    var first = handles.tree && !find(layout, 'tree').hidden ? handles.tree : (handles.detail || handles.kopf);
    if (first) first.focus({ preventScroll: true });
    say(T('Seite anordnen: Pfeiltasten verschieben, Umschalt und Pfeiltasten ändern die Größe, Entf blendet aus.'));
  }
  // leave: Anordnen beenden – verworfen (Stand vor der Bearbeitung) oder gespeichert (kept: die
  // neue Anordnung bleibt stehen, bis die Seite neu lädt)
  function leave(kept) {
    editing = false;
    drag = null;
    document.documentElement.classList.remove('pdh-raster-edit');
    order.forEach(function (k) {
      var el = blockEl(k);
      if (el) el.removeAttribute('inert');
      if (handles[k]) { handles[k].remove(); delete handles[k]; }
    });
    if (defs.kopf) { var mn = wt.querySelector('.wt-main'); if (mn) mn.removeAttribute('inert'); }
    if (live) { live.remove(); live = null; }
    if (kept) {
      boot.blocks = copy(layout);
      wt.classList.remove('wt-redit');
      apply();
      return;
    }
    wt.className = origClass;
    if (origStyle === null) wt.removeAttribute('style'); else wt.setAttribute('style', origStyle);
    layout = pack(copy(boot.blocks), '');
  }

  // prev: Bearbeitung der Seite ohne Schritte, die beim Anordnen ruht (Einstellseiten halten von
  // Anfang an eine offen, pdh-settings.js) – nach dem Verwerfen gilt sie wieder.
  var prev = null;
  function endEdit() {
    leave(false);
    var p = prev; prev = null;
    if (p && window.pdhEdit && !window.pdhEdit.active()) window.pdhEdit.begin(p);
  }

  // Fenster wird beim Anordnen schmaler als 1024 px: das Raster gilt dort nicht – Anordnen beenden
  // (ungespeicherte Schritte verworfen, mit Hinweis), statt gesperrte Bausteine stehen zu lassen.
  function narrowed() {
    if (!editing || !small()) return;
    var had = !!(window.pdhEdit && window.pdhEdit.dirty());
    if (window.pdhEdit) window.pdhEdit.cancel(); else endEdit();
    if (editing) endEdit();
    status('warn', had ? T('Das Fenster ist schmaler als 1024 Pixel – Anordnen beendet, Änderungen verworfen.') : T('Das Fenster ist schmaler als 1024 Pixel – Anordnen beendet.'));
  }
  if (window.matchMedia) {
    var mq = window.matchMedia(MQ);
    if (mq && typeof mq.addEventListener === 'function') mq.addEventListener('change', narrowed);
    else if (mq && typeof mq.addListener === 'function') mq.addListener(narrowed);
  }

  var api = {
    edit: function () {
      if (editing) return;
      if (small()) { status('ok', T('Den Seitenaufbau ordnest du an einem Bildschirm ab 1024 Pixel Breite an. Schmaler gilt die feste Anordnung.')); return; }
      var pe = window.pdhEdit;
      // nur ungespeicherte Schritte sperren; eine leere Bearbeitung (Einstellseiten) ruht solange
      if (pe && pe.dirty()) { status('ok', T('Erst die offene Bearbeitung speichern oder verwerfen.')); return; }
      prev = pe && pe.active() && typeof pe.current === 'function' ? pe.current() : null;
      enter();
      if (pe) pe.begin({
        name: T('Seitenaufbau'),
        save: function () {
          var body = same(layout, boot.fallback) ? { reset: true } : { blocks: copy(layout) };
          return post(boot.saveURL, body);
        },
        discard: endEdit
      });
    },
    // Speichern im Band (raster-save) – danach neu laden; scheitert es, bleibt die Bearbeitung offen
    save: function () {
      if (!editing || !window.pdhEdit) return Promise.resolve(false);
      return window.pdhEdit.save().then(function (ok) {
        if (ok) { prev = null; leave(true); if (window.pdhStay) window.pdhStay.resume('raster'); location.reload(); }
        return ok;
      });
    },
    toggle: function (key) {
      var d = defs[key];
      if (!editing || !d || d.fixed) return;
      var b = find(layout, key);
      if (b && !b.hidden) { hide(key); return; }
      var next = copy(layout), nb = find(next, key), prog = find(copy(boot.program), key) || { span: d.minSpan, height: d.minHeight };
      nb.hidden = false; nb.span = prog.span; nb.height = prog.height; nb.col = 1; nb.row = rowsUsed(layout) + 1;
      var packed = pack(next, '');
      if (find(packed, key).hidden) { status('ok', T('Kein freier Platz – verkleinere erst einen Baustein.')); return; }
      if (change(packed, T('Baustein eingeblendet'))) {
        say(d.label + ': ' + posText(find(layout, key)));
        if (handles[key]) handles[key].focus({ preventScroll: true });
      }
    },
    reset: function () {
      if (editing) { change(pack(copy(boot.fallback), ''), T('Zurückgesetzt')); return Promise.resolve(true); }
      if (boot.source !== 'own') { status('ok', T('Es gilt schon die Vorgabe.')); return Promise.resolve(false); }
      return ask(T('Deine Anordnung dieser Seite löschen? Danach gilt wieder die Vorgabe.'), T('Zurücksetzen')).then(function (yes) {
        if (!yes) return false;
        return post(boot.saveURL, { reset: true }).then(function (ok) { if (ok) { noteAfterReload(T('Seitenaufbau zurückgesetzt.')); location.reload(); } return ok; });
      });
    },
    cancel: function () {
      if (!editing) return Promise.resolve(false);
      var dirty = !!(window.pdhEdit && window.pdhEdit.dirty());
      return (dirty ? ask(T('Änderungen am Seitenaufbau verwerfen?'), T('Verwerfen')) : Promise.resolve(true)).then(function (yes) {
        if (!yes || !editing) return false;
        if (window.pdhEdit) window.pdhEdit.cancel(); else endEdit();
        status('ok', T('Seitenaufbau unverändert.'));
        return true;
      });
    },
    firm: function () {
      if (!boot.canFirm) return Promise.resolve(false);
      // gleicht der Aufbau der Grundanordnung, wäre eine Firmenvorgabe wirkungslos: wie „Entfernen“
      if (same(layout, boot.program)) {
        if (!boot.hasFirm) { status('ok', T('Das ist die Grundanordnung – eine Firmenvorgabe ist dafür nicht nötig.')); return Promise.resolve(false); }
        return api.firmReset();
      }
      return ask(T('Dieser Seitenaufbau wird die Vorgabe der Firma für diese Seite. Wer die Seite selbst angeordnet hat, behält seine Anordnung, bis er sie zurücksetzt.'), T('Als Firmenvorgabe')).then(function (yes) {
        if (!yes) return false;
        return post(boot.firmURL, { action: 'set', blocks: copy(layout) }).then(function (ok) {
          if (!ok) return false;
          if (editing && window.pdhEdit) window.pdhEdit.commit();
          if (editing && window.pdhStay) window.pdhStay.resume('raster');
          noteAfterReload(T('Als Vorgabe der Firma gesetzt.'));
          location.reload();
          return true;
        });
      });
    },
    firmReset: function () {
      if (!boot.canFirm || !boot.hasFirm) return Promise.resolve(false);
      return ask(T('Firmenvorgabe für diese Seite entfernen? Danach gilt die Grundanordnung – außer für Personen mit eigener Anordnung.'), T('Entfernen')).then(function (yes) {
        if (!yes) return false;
        return post(boot.firmURL, { action: 'reset' }).then(function (ok) {
          if (!ok) return false;
          if (editing && window.pdhEdit) window.pdhEdit.commit();
          if (editing && window.pdhStay) window.pdhStay.resume('raster');
          noteAfterReload(T('Firmenvorgabe entfernt.'));
          location.reload();
          return true;
        });
      });
    },
    // für Tests (Node): Regeln ohne Seite prüfen
    _pack: pack
  };
  window.pdhRaster = api;
  // Bildschirmschoner: Eine begonnene, nicht gespeicherte Anordnung zählt als offene Eingabe (die Schritte liegen in pdhEdit).
  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () {
    return document.documentElement.classList.contains('pdh-raster-edit') && !!(window.pdhEdit && window.pdhEdit.dirty());
  });
})();

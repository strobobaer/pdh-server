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
      var det = handles.detail;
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
  function small() { return window.matchMedia && window.matchMedia('(max-width:1023px)').matches; } // Raster erst ab 1024 px (worktree.css)

  function enter() {
    origClass = wt.className; origStyle = wt.getAttribute('style'); // Stand vor der Bearbeitung (auch eine Breite vom Griff)
    editing = true;
    wt.classList.add('wt-redit');
    order.forEach(function (k) {
      var el = blockEl(k);
      if (el) el.setAttribute('inert', '');
      if (!handles[k] && el) { handles[k] = makeHandle(k); wt.appendChild(handles[k]); }
    });
    if (!live) { live = document.createElement('div'); live.className = 'wt-rlive'; live.setAttribute('aria-live', 'polite'); wt.appendChild(live); }
    apply();
    var first = handles.tree && !find(layout, 'tree').hidden ? handles.tree : handles.detail;
    if (first) first.focus({ preventScroll: true });
    say(T('Seite anordnen: Pfeiltasten verschieben, Umschalt und Pfeiltasten ändern die Größe, Entf blendet aus.'));
  }
  function leave() {
    editing = false;
    drag = null;
    order.forEach(function (k) {
      var el = blockEl(k);
      if (el) el.removeAttribute('inert');
      if (handles[k]) { handles[k].remove(); delete handles[k]; }
    });
    if (live) { live.remove(); live = null; }
    wt.className = origClass;
    if (origStyle === null) wt.removeAttribute('style'); else wt.setAttribute('style', origStyle);
    layout = pack(copy(boot.blocks), '');
  }

  var api = {
    edit: function () {
      if (editing) return;
      if (small()) { status('ok', T('Den Seitenaufbau ordnest du an einem Bildschirm ab 1024 Pixel Breite an. Schmaler gilt die feste Anordnung.')); return; }
      if (window.pdhEdit && window.pdhEdit.active()) { status('ok', T('Erst die offene Bearbeitung speichern oder verwerfen.')); return; }
      enter();
      if (window.pdhEdit) window.pdhEdit.begin({
        name: T('Seitenaufbau'),
        save: function () {
          var body = same(layout, boot.fallback) ? { reset: true } : { blocks: copy(layout) };
          return post(boot.saveURL, body);
        },
        discard: leave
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
      if (editing) { change(pack(copy(boot.fallback), ''), T('Zurückgesetzt')); return; }
      if (boot.source !== 'own') { status('ok', T('Es gilt schon die Vorgabe.')); return; }
      if (!window.confirm(T('Deine Anordnung dieser Seite löschen? Danach gilt wieder die Vorgabe.'))) return;
      post(boot.saveURL, { reset: true }).then(function (ok) { if (ok) { noteAfterReload(T('Seitenaufbau zurückgesetzt.')); location.reload(); } });
    },
    cancel: function () {
      if (!editing) return;
      if (window.pdhEdit && window.pdhEdit.dirty() && !window.confirm(T('Änderungen am Seitenaufbau verwerfen?'))) return;
      if (window.pdhEdit) window.pdhEdit.cancel(); else leave();
      status('ok', T('Seitenaufbau unverändert.'));
    },
    firm: function () {
      if (!boot.canFirm) return;
      if (!window.confirm(T('Dieser Seitenaufbau wird die Vorgabe der Firma für diese Seite. Wer die Seite selbst angeordnet hat, behält seine Anordnung, bis er sie zurücksetzt.'))) return;
      post(boot.firmURL, { action: 'set', blocks: copy(layout) }).then(function (ok) {
        if (!ok) return;
        if (editing && window.pdhEdit) window.pdhEdit.commit();
        noteAfterReload(T('Als Vorgabe der Firma gesetzt.'));
        location.reload();
      });
    },
    firmReset: function () {
      if (!boot.canFirm || !boot.hasFirm) return;
      if (!window.confirm(T('Firmenvorgabe für diese Seite entfernen? Danach gilt die Grundanordnung – außer für Personen mit eigener Anordnung.'))) return;
      post(boot.firmURL, { action: 'reset' }).then(function (ok) { if (ok) { noteAfterReload(T('Firmenvorgabe entfernt.')); location.reload(); } });
    },
    // für Tests (Node): Regeln ohne Seite prüfen
    _pack: pack
  };
  window.pdhRaster = api;
})();

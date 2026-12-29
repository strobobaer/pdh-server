/* Lageplan-Editor (siteplan_edit.go): Bild hochladen, Flächen zeichnen, Ziel zuordnen.
   Punkte sind Anteile des Bildes (0–1). Keine Vorlagen-Syntax in dieser Datei. */
(function (win) {
  'use strict';
  var doc = win.document;
  var MAX_AREAS = 200, MAX_PTS = 100;

  function T(s) { return typeof win.pdhT === 'function' ? win.pdhT(s) : s; }
  function el(tag, cls, text) {
    var e = doc.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }
  function svgEl(tag, attrs) {
    var e = doc.createElementNS('http://www.w3.org/2000/svg', tag);
    Object.keys(attrs || {}).forEach(function (k) { e.setAttribute(k, attrs[k]); });
    return e;
  }
  function button(icon, label, on, cls) {
    var b = el('button', 'btn btn-small' + (cls ? ' ' + cls : ''));
    b.type = 'button';
    var i = el('i', 'ti ' + icon);
    i.setAttribute('aria-hidden', 'true');
    b.appendChild(i);
    b.appendChild(doc.createTextNode(' ' + label));
    b.addEventListener('click', on);
    return b;
  }
  function clamp(v) { return Math.round(Math.max(0, Math.min(1, v)) * 10000) / 10000; }
  function rect(a, b) {
    var x0 = Math.min(a[0], b[0]), x1 = Math.max(a[0], b[0]), y0 = Math.min(a[1], b[1]), y1 = Math.max(a[1], b[1]);
    return [[x0, y0], [x1, y0], [x1, y1], [x0, y1]];
  }
  // verschieben ohne die Form zu ändern: am Rand bleibt die Fläche stehen
  function shift(points, dx, dy) {
    points.forEach(function (p) {
      dx = Math.max(dx, -p[0]); dx = Math.min(dx, 1 - p[0]);
      dy = Math.max(dy, -p[1]); dy = Math.min(dy, 1 - p[1]);
    });
    return points.map(function (p) { return [clamp(p[0] + dx), clamp(p[1] + dy)]; });
  }
  function center(points) {
    var x = 0, y = 0;
    points.forEach(function (p) { x += p[0]; y += p[1]; });
    return [x / points.length, y / points.length];
  }

  function init(root) {
    if (root.pdhSitePlanEdit) return;
    root.pdhSitePlanEdit = true;
    var base = root.getAttribute('data-base');
    var node = (base.match(/^\/infrastructure\/([^/]+)\//) || [])[1] || '';
    var bar = root.querySelector('[data-sp-bar]'), msg = root.querySelector('[data-sp-msg]'),
      stage = root.querySelector('[data-sp-stage]'), list = root.querySelector('[data-sp-list]'),
      targetBox = root.querySelector('[data-sp-target]'), picker = targetBox.querySelector('[data-infra-picker]'),
      targetInput = targetBox.querySelector('input[type=hidden]');
    var state, areas, sel = -1, tool = 'select', draft = [], drag = null, dirty = false, busy = false;
    var svg = null, dots = null;
    var file = el('input', 'form-input');
    file.type = 'file';
    file.accept = 'image/png,image/jpeg,image/webp';
    file.setAttribute('data-max-mb', '10');
    file.setAttribute('aria-label', T('Bild für den Plan'));

    if (node) picker.dataset.infraRoot = node; // nur Untereinträge wählbar
    picker.setAttribute('data-infra-noplan', '');
    if (typeof win.loadInfraPicker === 'function') win.loadInfraPicker(picker);

    function say(text, bad) {
      msg.textContent = text || '';
      msg.classList.toggle('is-err', !!bad);
    }
    function load(s) {
      state = s;
      areas = (s.areas || []).map(function (a) {
        return { target: a.target, name: a.name, moved: !!a.moved, points: a.points.map(function (p) { return [p[0], p[1]]; }) };
      });
      sel = -1; draft = []; drag = null; dirty = false;
      render();
    }
    function changed() { dirty = true; renderBar(); }
    // Kurzname: nur der letzte Teil des Pfads – kommt er im Plan mehrfach vor, samt dem Teil davor
    function shortName(a) {
      var parts = String(a.name || '').split(' › '), leaf = parts[parts.length - 1];
      var twice = areas.some(function (b) { return b !== a && b.target !== a.target && String(b.name || '').split(' › ').pop() === leaf; });
      return twice && parts.length > 1 ? parts.slice(-2).join(' › ') : leaf;
    }
    function areaName(a) {
      if (!a.target) return T('ohne Ziel');
      return shortName(a) + (a.moved ? ' – ' + T('liegt nicht mehr darunter') : '');
    }

    function send(path, opts, done) {
      if (busy) return;
      busy = true;
      root.inert = true; // was währenddessen geändert würde, ginge verloren
      drag = null;
      say(T('Wird gespeichert …'));
      win.fetch(base + path, Object.assign({ method: 'POST', credentials: 'same-origin', pdhQuiet: true }, opts)).then(function (r) {
        var type = r.headers.get('Content-Type') || '';
        if (r.ok && type.indexOf('json') >= 0) return r.json();
        return r.text().then(function (t) {
          var head = r.headers.get('X-PDH-Error');
          var text = head ? decodeURIComponent(head) : (type.indexOf('text/plain') === 0 ? t.trim() : '');
          throw new Error(text || T('Nicht gespeichert'));
        });
      }).then(function (s) {
        busy = false;
        root.inert = false;
        load(s);
        say(done || T('Gespeichert'));
      }).catch(function (e) {
        busy = false;
        root.inert = false;
        say(e.message, true);
      });
    }
    function save() {
      if (areas.some(function (a) { return !a.target; })) { say(T('Jede Fläche braucht ein Ziel.'), true); return; }
      send('/flaechen', {
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ stand: state.rev, areas: areas.map(function (a) { return { target: a.target, points: a.points }; }) })
      });
    }
    function upload() {
      if (file.pdhBusy) { say(T('Bilder werden verkleinert …')); return; }
      if (!file.files || !file.files.length) { say(T('Bitte zuerst ein Bild wählen.'), true); return; }
      if (dirty) { say(T('Bitte zuerst die Flächen speichern.'), true); return; }
      var fd = new win.FormData();
      fd.append('stand', state.rev);
      fd.append('file', file.files[0]);
      var replaced = state.rev > 0 && areas.length > 0;
      file.value = '';
      send('/bild', { body: fd }, replaced ? T('Bild ersetzt – bitte prüfen, ob die Flächen noch passen.') : '');
    }
    function remove() {
      var ask = typeof win.pdhConfirm === 'function' ? win.pdhConfirm(T('Plan mit Bild und allen Flächen entfernen?')) : Promise.resolve(false);
      ask.then(function (yes) {
        if (yes) send('/entfernen', { body: new win.URLSearchParams({ stand: state.rev }) });
      });
    }
    function add(points) {
      if (areas.length >= MAX_AREAS) { say(T('Ein Plan hat höchstens 200 Flächen.'), true); return; }
      areas.push({ target: '', name: '', moved: false, points: points });
      draft = [];
      dirty = true;
      select(areas.length - 1);
      say(T('Jetzt das Ziel der Fläche wählen.'));
    }
    function removeArea(i) {
      areas.splice(i, 1);
      sel = -1;
      dirty = true;
      render();
    }
    function select(i) {
      sel = i;
      render();
    }
    function setTool(t) {
      tool = t;
      draft = [];
      renderBar();
      drawOverlay();
    }

    function renderBar() {
      bar.textContent = '';
      bar.appendChild(file);
      bar.appendChild(button('ti-upload', state.rev ? T('Bild ersetzen') : T('Bild hochladen'), upload));
      if (!state.rev) return;
      [['select', 'ti-pointer', T('Auswählen')], ['rect', 'ti-square', T('Rechteck')], ['poly', 'ti-polygon', T('Ecken setzen')]].forEach(function (t) {
        var b = button(t[1], t[2], function () { setTool(t[0]); }, tool === t[0] ? 'btn-primary' : '');
        b.setAttribute('aria-pressed', String(tool === t[0]));
        bar.appendChild(b);
      });
      bar.appendChild(button('ti-plus', T('Fläche hinzufügen'), function () { add(rect([0.4, 0.4], [0.6, 0.6])); }));
      var s = button('ti-device-floppy', T('Speichern'), save, dirty ? 'btn-primary' : '');
      s.setAttribute('data-sp-save', '');
      bar.appendChild(s);
      bar.appendChild(button('ti-trash', T('Plan entfernen'), remove));
    }

    function renderStage() {
      stage.textContent = '';
      svg = dots = null;
      if (!state.image) { stage.appendChild(el('p', 'rec-sub', T('Noch kein Plan. Lade ein Bild hoch.'))); return; }
      var wrap = el('div', 'sp-canvas');
      wrap.tabIndex = 0;
      wrap.setAttribute('aria-label', T('Zeichenfläche'));
      var img = el('img');
      img.src = state.image;
      img.alt = '';
      img.draggable = false;
      svg = svgEl('svg', { viewBox: '0 0 1 1', preserveAspectRatio: 'none' });
      dots = el('div', 'sp-dots');
      wrap.appendChild(img);
      wrap.appendChild(svg);
      wrap.appendChild(dots);
      stage.appendChild(wrap);
      wrap.addEventListener('pointerdown', down);
      wrap.addEventListener('pointermove', move);
      wrap.addEventListener('pointerup', up);
      wrap.addEventListener('pointercancel', up);
      wrap.addEventListener('dblclick', closePoly);
      drawOverlay();
    }

    function drawOverlay() {
      if (!svg) return;
      svg.textContent = '';
      dots.textContent = '';
      areas.forEach(function (a, i) {
        svg.appendChild(svgEl('polygon', {
          points: a.points.join(' '), 'data-i': i,
          'class': 'sp-area' + (i === sel ? ' is-sel' : '') + (a.moved ? ' is-moved' : '') + (a.target ? '' : ' is-open')
        }));
        var c = center(a.points), tag = el('span', 'sp-tag', areaName(a));
        if (a.name) tag.title = a.name;
        tag.style.left = (c[0] * 100) + '%';
        tag.style.top = (c[1] * 100) + '%';
        dots.appendChild(tag);
      });
      if (draft.length) {
        svg.appendChild(svgEl('polyline', { points: draft.join(' '), 'class': 'sp-draft' }));
        draft.forEach(function (p) { dots.appendChild(dot(p, null)); });
      }
      if (sel >= 0 && areas[sel]) areas[sel].points.forEach(function (p, i) { dots.appendChild(dot(p, i)); });
    }
    function dot(p, i) {
      var d = el('span', 'sp-dot');
      d.style.left = (p[0] * 100) + '%';
      d.style.top = (p[1] * 100) + '%';
      if (i !== null) d.setAttribute('data-pt', i);
      return d;
    }

    function at(e) {
      var r = e.currentTarget.getBoundingClientRect();
      return [clamp((e.clientX - r.left) / r.width), clamp((e.clientY - r.top) / r.height)];
    }
    function down(e) {
      if (e.button) return;
      var p = at(e), t = e.target;
      e.currentTarget.focus({ preventScroll: true });
      if (tool === 'rect') {
        drag = { rect: p };
      } else if (tool === 'poly') {
        var first = draft[0];
        if (draft.length >= 3 && Math.abs(p[0] - first[0]) < 0.015 && Math.abs(p[1] - first[1]) < 0.015) { add(draft); return; }
        if (draft.length < MAX_PTS) draft.push(p);
        drawOverlay();
        return;
      } else if (t.hasAttribute('data-pt')) {
        drag = { pt: Number(t.getAttribute('data-pt')) };
      } else if (t.hasAttribute('data-i')) {
        select(Number(t.getAttribute('data-i')));
        drag = { from: p, points: areas[sel].points };
        // nach dem Neuzeichnen der Liste bleibt die Zeichenfläche dieselbe
      } else {
        select(-1);
        return;
      }
      e.preventDefault();
      e.currentTarget.setPointerCapture(e.pointerId);
    }
    function move(e) {
      if (!drag) return;
      var p = at(e);
      if (drag.rect) {
        draft = rect(drag.rect, p).concat([drag.rect]);
        draft[4] = draft[0];
      } else if (drag.pt !== undefined) {
        areas[sel].points[drag.pt] = p;
        drag.moved = true;
      } else {
        areas[sel].points = shift(drag.points, p[0] - drag.from[0], p[1] - drag.from[1]);
        drag.moved = drag.moved || p[0] !== drag.from[0] || p[1] !== drag.from[1];
      }
      drawOverlay();
    }
    function up(e) {
      if (!drag) return;
      var d = drag;
      drag = null;
      if (d.rect) {
        var r = rect(d.rect, at(e));
        draft = [];
        if (r[2][0] - r[0][0] > 0.005 && r[2][1] - r[0][1] > 0.005) add(r); else drawOverlay();
        return;
      }
      if (d.moved) { dirty = true; renderBar(); renderList(); }
    }
    function closePoly() {
      if (tool !== 'poly') return;
      // der Doppelklick hat denselben Punkt zweimal gesetzt
      var n = draft.length;
      if (n > 1 && Math.abs(draft[n - 1][0] - draft[n - 2][0]) < 0.01 && Math.abs(draft[n - 1][1] - draft[n - 2][1]) < 0.01) draft.pop();
      if (draft.length >= 3) add(draft);
    }

    function numberField(label, value, on) {
      var l = el('label', 'sp-num', label + ' ');
      var i = el('input', 'form-input');
      i.type = 'number';
      i.min = 0;
      i.max = 100;
      i.step = 0.1;
      i.value = Math.round(value * 1000) / 10;
      i.addEventListener('change', function () {
        on(clamp(Number(i.value) / 100));
        changed();
        drawOverlay();
      });
      l.appendChild(i);
      return l;
    }
    function renderList() {
      list.textContent = '';
      if (!state.rev) return;
      if (!areas.length) { list.appendChild(el('p', 'rec-sub', T('Noch keine Flächen.'))); return; }
      areas.forEach(function (a, i) {
        var row = el('div', 'sp-row' + (i === sel ? ' is-sel' : ''));
        var head = el('div', 'sp-row-head');
        var name = button(a.moved || !a.target ? 'ti-alert-octagon' : 'ti-vector', (i + 1) + '. ' + areaName(a), function () { select(i); });
        if (a.name) name.title = a.name;
        name.setAttribute('aria-pressed', String(i === sel));
        head.appendChild(name);
        head.appendChild(button('ti-x', T('Fläche löschen'), function () { removeArea(i); }));
        row.appendChild(head);
        if (i === sel) {
          // Weg ohne Maus: Ecken in Prozent des Bildes
          a.points.forEach(function (p, j) {
            var line = el('div', 'sp-pt', T('Ecke') + ' ' + (j + 1) + ' ');
            line.appendChild(numberField('X %', p[0], function (v) { a.points[j][0] = v; }));
            line.appendChild(numberField('Y %', p[1], function (v) { a.points[j][1] = v; }));
            row.appendChild(line);
          });
        }
        list.appendChild(row);
      });
    }

    function syncTarget() {
      var a = areas[sel];
      targetBox.hidden = !a;
      if (!a) return;
      targetInput.value = a.target;
      picker.__infraFocus = a.target;
      if (typeof win.infraPickerSetLabel === 'function') win.infraPickerSetLabel(picker, a.target, a.name);
      if (picker.__infraTree && typeof win.infraPickerReset === 'function') win.infraPickerReset(picker);
    }
    function render() {
      renderBar();
      if (!svg || svg.parentNode.querySelector('img').getAttribute('src') !== state.image) renderStage(); else drawOverlay();
      renderList();
      syncTarget();
    }

    targetInput.addEventListener('change', function () {
      var a = areas[sel];
      if (!a || targetInput.value === a.target) return;
      a.target = targetInput.value;
      var path = typeof win.infraPathNames === 'function' ? win.infraPathNames(picker.__infraTree, a.target) : null;
      a.name = path ? path.join(' › ') : '';
      a.moved = false;
      changed();
      drawOverlay();
      renderList();
    });
    root.addEventListener('keydown', function (e) {
      if (e.target.matches('input, select, textarea')) return;
      if (e.key === 'Delete' && sel >= 0) { e.preventDefault(); removeArea(sel); }
      else if (e.key === 'Escape' && draft.length) { e.preventDefault(); draft = []; drawOverlay(); }
      else if (e.key === 'Enter' && tool === 'poly' && draft.length >= 3 && e.target.classList.contains('sp-canvas')) { e.preventDefault(); add(draft); }
    });
    win.addEventListener('beforeunload', function (e) {
      if (dirty && root.isConnected) { e.preventDefault(); e.returnValue = ''; }
    });

    // Bildschirmschoner: bei ungespeicherten Flächen sperren statt abmelden
    (win.pdhDirtyChecks = win.pdhDirtyChecks || []).push(function () { return root.isConnected && (dirty || busy); });

    load(JSON.parse(root.getAttribute('data-state')));
  }

  function scan(scope) { (scope || doc).querySelectorAll('[data-siteplan-edit]').forEach(init); }
  if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', function () { scan(); }); else scan();
  doc.addEventListener('htmx:afterSwap', function (e) { scan(e.target); });
})(window);

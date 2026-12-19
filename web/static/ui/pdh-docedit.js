// Editor der Dokumente: freie Fläche mit Ziehen, Schnappen, Pfeiltasten und Berührung; Variablen-Einfügehilfe.
// Keine Texte hier: Beschriftungen kommen aus data-Attributen der Seite.
(function () {
  'use strict';
  var form = document.getElementById('de-form');
  var canvas = document.getElementById('de-canvas');
  if (!form || !canvas) return;
  var cw = parseFloat(canvas.dataset.w) || 180, ch = parseFloat(canvas.dataset.h) || 250;
  var scale = 3; // Pixel je Millimeter
  var boxes = {};
  var sel = null;
  var SNAP = 1.2;

  function field(i, n) { return form.elements['e' + i + '_' + n]; }
  function num(i, n) { var f = field(i, n); var v = parseFloat(String(f && f.value || '').replace(',', '.')); return isNaN(v) ? 0 : v; }
  function put(i, n, v) { var f = field(i, n); if (f) f.value = String(Math.round(v * 100) / 100).replace('.', ','); }
  function fit() {
    var avail = canvas.parentNode.clientWidth - 24;
    scale = Math.max(1.2, Math.min(4, avail / cw));
    canvas.style.width = (cw * scale) + 'px';
    canvas.style.height = (ch * scale) + 'px';
    Object.keys(boxes).forEach(draw);
  }
  function draw(i) {
    var b = boxes[i], f = field(i, 'type');
    if (!b) return;
    if (!f || !f.value) { b.style.display = 'none'; return; }
    b.style.display = '';
    b.style.left = num(i, 'x') * scale + 'px';
    b.style.top = num(i, 'y') * scale + 'px';
    b.style.width = Math.max(num(i, 'w'), 4) * scale + 'px';
    b.style.height = Math.max(num(i, 'h'), 3) * scale + 'px';
    var t = (field(i, 'text') || {}).value || (field(i, 'field') || {}).value || (field(i, 'source') || {}).value || (field(i, 'in_label') || {}).value || '';
    b.firstChild.textContent = f.value + (t ? ': ' + t : '');
  }
  function select(i) {
    sel = i;
    Object.keys(boxes).forEach(function (k) { boxes[k].classList.toggle('on', k === String(i)); });
    form.querySelectorAll('tr[data-row]').forEach(function (r) { r.classList.toggle('de-sel', r.dataset.row === String(i)); });
  }
  function snapAxis(i, v, size, isX) {
    var best = v, bd = SNAP, lim = isX ? cw : ch;
    var cand = [0, lim];
    Object.keys(boxes).forEach(function (k) {
      if (String(k) === String(i) || !(field(k, 'type') || {}).value) return;
      var p = num(k, isX ? 'x' : 'y'), s = num(k, isX ? 'w' : 'h');
      cand.push(p, p + s);
    });
    cand.forEach(function (c) {
      [[c, 0], [c - size, 1]].forEach(function (a) {
        var d = Math.abs(a[0] - v); if (d < bd) { bd = d; best = a[0]; }
      });
    });
    return best;
  }
  function clamp(i, x, y, w, h) {
    w = Math.max(1, Math.min(w, cw)); h = Math.max(1, h);
    x = Math.max(0, Math.min(x, cw - w)); y = Math.max(0, y);
    put(i, 'x', x); put(i, 'y', y); put(i, 'w', w); put(i, 'h', h); draw(i);
  }
  function make(i) {
    var b = document.createElement('div');
    b.className = 'de-box'; b.tabIndex = 0; b.dataset.i = i;
    b.setAttribute('role', 'button'); b.setAttribute('aria-label', canvas.dataset.label || '');
    b.appendChild(document.createElement('span'));
    var g = document.createElement('div'); g.className = 'de-grip'; b.appendChild(g);
    canvas.appendChild(b); boxes[i] = b;
    var mode = null, sx = 0, sy = 0, o = null;
    b.addEventListener('pointerdown', function (e) {
      select(i); mode = e.target === g ? 'size' : 'move';
      sx = e.clientX; sy = e.clientY; o = { x: num(i, 'x'), y: num(i, 'y'), w: num(i, 'w'), h: num(i, 'h') };
      b.setPointerCapture(e.pointerId); e.preventDefault();
    });
    b.addEventListener('pointermove', function (e) {
      if (!mode) return;
      var dx = Math.round((e.clientX - sx) / scale), dy = Math.round((e.clientY - sy) / scale);
      if (mode === 'move') {
        var x = snapAxis(i, o.x + dx, o.w, true), y = snapAxis(i, o.y + dy, o.h, false);
        clamp(i, x, y, o.w, o.h);
      } else clamp(i, o.x, o.y, o.w + dx, o.h + dy);
    });
    function end() { mode = null; }
    b.addEventListener('pointerup', end); b.addEventListener('pointercancel', end);
    b.addEventListener('focus', function () { select(i); });
    b.addEventListener('keydown', function (e) {
      var st = e.shiftKey ? 5 : 1, dx = 0, dy = 0;
      if (e.key === 'ArrowLeft') dx = -st; else if (e.key === 'ArrowRight') dx = st;
      else if (e.key === 'ArrowUp') dy = -st; else if (e.key === 'ArrowDown') dy = st; else return;
      e.preventDefault();
      var x = num(i, 'x'), y = num(i, 'y'), w = num(i, 'w'), h = num(i, 'h');
      if (e.ctrlKey || e.metaKey) clamp(i, x, y, w + dx, h + dy); else clamp(i, x + dx, y + dy, w, h);
    });
  }
  form.querySelectorAll('tr[data-row]').forEach(function (r) {
    var i = r.dataset.row; make(i); draw(i);
    r.addEventListener('focusin', function () { select(i); });
  });
  form.addEventListener('input', function (e) {
    var m = /^e(\d+)_/.exec(e.target.name || '');
    if (m) draw(m[1]);
  });
  window.addEventListener('resize', fit);
  fit();

  // Variablen-Einfügehilfe: setzt {name} an die Schreibmarke des zuletzt benutzten Textfelds
  var last = null;
  form.addEventListener('focusin', function (e) { if (/_text$/.test(e.target.name || '')) last = e.target; });
  var sel2 = document.getElementById('de-var');
  if (sel2) sel2.addEventListener('change', function () {
    if (!sel2.value || !last) { sel2.value = ''; return; }
    var s = last.selectionStart == null ? last.value.length : last.selectionStart, e2 = last.selectionEnd == null ? s : last.selectionEnd;
    var ins = '{' + sel2.value + '}';
    last.value = last.value.slice(0, s) + ins + last.value.slice(e2);
    last.focus(); last.setSelectionRange(s + ins.length, s + ins.length);
    last.dispatchEvent(new Event('input', { bubbles: true }));
    sel2.value = '';
  });
})();

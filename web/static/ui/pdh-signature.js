// Signatur-Editor (M365): bearbeiten wie in Word. Der Text steht in einem Rahmen mit
// sandbox="allow-same-origin" ohne Skripte – gespeichertes HTML kann nichts ausführen.
// Gespeichert wird weiter das Textfeld #m3-html; der Rahmen hält es aktuell.
(function () {
  'use strict';
  var ta = document.getElementById('m3-html');
  var frame = document.getElementById('m3-wysiwyg');
  var bar = document.getElementById('m3-bar');
  if (!ta || !frame || !bar) return;
  var doc = null, range = null, timer = null;

  function changed() {
    clearTimeout(timer);
    timer = setTimeout(function () { if (window.htmx) window.htmx.trigger(ta, 'm3change'); }, 600);
  }
  function sync() {
    if (!doc || frame.hidden) return;
    var html = doc.body.innerHTML.trim();
    if (html === '<br>') html = '';
    if (html !== ta.value) { ta.value = html; changed(); }
  }
  function keep() {
    var s = doc.getSelection();
    if (s && s.rangeCount) range = s.getRangeAt(0).cloneRange();
  }
  function restore() {
    frame.contentWindow.focus();
    doc.body.focus();
    if (range) { var s = doc.getSelection(); s.removeAllRanges(); s.addRange(range); }
  }
  function cmd(name, value) {
    restore();
    doc.execCommand('styleWithCSS', false, true);
    doc.execCommand(name, false, value == null ? null : value);
    keep(); sync();
  }
  function insertHTML(html) { cmd('insertHTML', html); }
  function attr(v) { return String(v).replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;'); }
  function image(url, width) {
    var w = Math.min(width || 300, 300);
    insertHTML('<img src="' + attr(url) + '" width="' + w + '" alt="" style="max-width:100%;height:auto;border:0">');
  }
  // Schriftgröße in Punkt: execCommand kennt nur Stufen, deshalb Stufe 7 durch pt ersetzen
  function size(pt) {
    restore();
    doc.execCommand('styleWithCSS', false, false);
    doc.execCommand('fontSize', false, '7');
    doc.querySelectorAll('font[size="7"]').forEach(function (f) {
      var s = doc.createElement('span');
      s.style.fontSize = pt + 'pt';
      while (f.firstChild) s.appendChild(f.firstChild);
      f.replaceWith(s);
    });
    keep(); sync();
  }

  function load() {
    doc = frame.contentDocument;
    doc.open();
    doc.write('<!doctype html><meta charset="utf-8"><style>body{font-family:Calibri,Arial,sans-serif;font-size:11pt;margin:12px;min-height:200px;outline:0}img{max-width:100%}</style><body></body>');
    doc.close();
    doc.body.innerHTML = ta.value;
    doc.designMode = 'on';
    doc.addEventListener('input', function () { keep(); sync(); });
    doc.addEventListener('selectionchange', keep);
    // Einfügen aus Word bringt sehr viel unsichtbares HTML mit (Grenze 5000 Zeichen)
    doc.addEventListener('paste', function (e) {
      e.preventDefault();
      doc.execCommand('insertText', false, (e.clipboardData || window.clipboardData).getData('text/plain'));
    });
  }

  bar.addEventListener('mousedown', function (e) { if (e.target.closest('button')) e.preventDefault(); });
  bar.addEventListener('click', function (e) {
    var b = e.target.closest('button');
    if (!b) return;
    if (b.dataset.cmd) { cmd(b.dataset.cmd); return; }
    if (b.dataset.ph) {
      if (frame.hidden) {
        var s = ta.selectionStart, end = ta.selectionEnd;
        ta.setRangeText(b.dataset.ph, s, end, 'end'); ta.focus(); changed();
      } else cmd('insertText', b.dataset.ph);
      return;
    }
    switch (b.dataset.act) {
      case 'link': {
        var url = (window.prompt('Adresse des Links (https://…, mailto:… oder tel:…)', 'https://') || '').trim();
        if (!/^(https?:\/\/.+|mailto:.+|tel:.+)/i.test(url)) return;
        restore();
        if (doc.getSelection().isCollapsed) insertHTML('<a href="' + attr(url) + '">' + attr(url.replace(/^(mailto:|tel:|https?:\/\/)/i, '')) + '</a>');
        else cmd('createLink', url);
        break;
      }
      case 'imgurl': {
        var src = (window.prompt('Adresse des Bildes (https://…)', 'https://') || '').trim();
        if (!/^https:\/\/.+/i.test(src)) return;
        image(src, 0);
        break;
      }
      case 'imgfile': document.getElementById('m3-img-file').click(); break;
      case 'source': {
        var toSource = !frame.hidden;
        if (toSource) sync();
        frame.hidden = toSource; ta.hidden = !toSource;
        b.setAttribute('aria-pressed', String(toSource));
        bar.querySelectorAll('[data-cmd],[data-act]:not([data-act="source"]),select,input[type=color]').forEach(function (x) { x.disabled = toSource; });
        if (!toSource) doc.body.innerHTML = ta.value;
        break;
      }
    }
  });
  document.getElementById('m3-font').addEventListener('change', function () { if (this.value) cmd('fontName', this.value); this.value = ''; });
  document.getElementById('m3-size').addEventListener('change', function () { if (this.value) size(this.value); this.value = ''; });
  document.getElementById('m3-color').addEventListener('input', function () { cmd('foreColor', this.value); });
  document.getElementById('m3-img-file').addEventListener('change', function () {
    var input = this, file = input.files && input.files[0], msg = document.getElementById('m3-img-msg');
    if (!file) return;
    var fd = new FormData();
    fd.append('file', file);
    msg.textContent = 'Bild wird hochgeladen …';
    fetch('/m365/signatures/image', {method: 'POST', body: fd})
      .then(function (res) { return res.json(); })
      .then(function (j) {
        if (j.error) { msg.textContent = j.error; return; }
        msg.textContent = '';
        image(j.url, j.width);
      })
      .catch(function () { msg.textContent = 'Hochladen nicht möglich.'; })
      .then(function () { input.value = ''; });
  });
  ta.form.addEventListener('submit', sync);
  load();
})();

// Signatur-Editor (M365): bearbeiten wie in Word. Der Text steht in einem eigenen Rahmen.
// Gespeichertes HTML kann dort nichts ausführen: Es wird vor der Anzeige gesäubert, und die
// Content-Security-Policy des Rahmens verbietet Skripte. Bewusst kein sandbox-Attribut ohne
// allow-scripts – Safari liefert dann auch die Ereignisse an diesen Editor nicht aus.
// Gespeichert wird weiter das Textfeld #m3-html; geschrieben wird nur, was geändert wurde.
(function () {
  'use strict';
  var ta = document.getElementById('m3-html');
  var frame = document.getElementById('m3-wysiwyg');
  var bar = document.getElementById('m3-bar');
  if (!ta || !frame || !bar) return;
  var doc = null, range = null, timer = null;
  var original = '', baseline = '';   // Stand beim Laden: Textfeld und dessen Darstellung im Rahmen
  var pt = '', oldBig = null;         // gewählte Schriftgröße; schon vorhandene <font size=7>
  var msg = document.getElementById('m3-img-msg');
  var FULL = /<\s*(!doctype|html|head|body)[\s>\/]/i;

  function clean(html) {
    var d = new DOMParser().parseFromString('<body>' + html, 'text/html');
    d.querySelectorAll('script,iframe,frame,object,embed,meta,base,link,form').forEach(function (el) { el.remove(); });
    d.querySelectorAll('*').forEach(function (el) {
      Array.prototype.slice.call(el.attributes).forEach(function (a) {
        if (/^on/i.test(a.name) || /^(javascript|vbscript):/i.test(a.value.replace(/[\u0000- ]/g, ''))) el.removeAttribute(a.name);
      });
    });
    return d.body.innerHTML;
  }
  function setBody() {
    original = ta.value;
    doc.body.innerHTML = clean(original);
    baseline = doc.body.innerHTML;
    oldBig = Array.prototype.slice.call(doc.querySelectorAll('font[size="7"]'));
    range = null;
  }
  function changed() {
    clearTimeout(timer);
    timer = setTimeout(function () { if (window.htmx) window.htmx.trigger(ta, 'm3change'); }, 600);
  }
  function sync() {
    if (!doc || frame.hidden) return;
    var cur = doc.body.innerHTML;
    var html = cur === baseline ? original : cur.trim();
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
  // Schriftgröße in Punkt: execCommand kennt nur Stufen, deshalb bekommt Stufe 7 die pt-Angabe.
  // Das Element bleibt stehen (nur Attribute ändern), damit der Cursor beim Tippen nicht springt.
  function applySize() {
    if (!pt) return;
    doc.querySelectorAll('font[size="7"]').forEach(function (f) {
      if (oldBig.indexOf(f) >= 0) return;
      f.removeAttribute('size');
      f.style.fontSize = pt + 'pt';
    });
  }
  function size(value) {
    pt = value;
    restore();
    doc.execCommand('styleWithCSS', false, false);
    doc.execCommand('fontSize', false, '7');
    applySize(); keep(); sync();
  }
  // Eingaben im Rahmen kommen im PDH nicht von selbst an: Auto-Abmeldung und Schoner Bescheid geben
  function activity(ev) {
    document.dispatchEvent(new Event('mousemove'));
    if (window.pdhSaverInput) window.pdhSaverInput(ev, ta);
  }
  function showSource(on) {
    var b = bar.querySelector('[data-act="source"]');
    frame.hidden = on; ta.hidden = !on;
    b.setAttribute('aria-pressed', String(on));
    bar.querySelectorAll('[data-cmd],[data-act]:not([data-act="source"]),select,input[type=color]').forEach(function (x) { x.disabled = on; });
  }

  // Freigegebene Signatur aus dem Designer einsetzen. Ersetzt nur den Inhalt des Editors; gespeichert wird weiter mit „Speichern“.
  function fromDesign(button) {
    button.disabled = true;
    msg.textContent = '';
    fetch('/m365/signatures/design', { credentials: 'same-origin', headers: { Accept: 'application/json' } })
      .then(function (res) { return res.json(); })
      .then(function (j) {
        if (j.error) { msg.textContent = j.error; return; }
        sync();
        var q = 'Den Inhalt des Editors durch die Signatur aus dem Designer ersetzen? Gespeichert wird erst mit „Speichern“.';
        return (ta.value.trim() && window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(true)).then(function (ok) {
          if (!ok) return;
          ta.value = j.html;
          if (!frame.hidden) setBody();
          changed();
          msg.textContent = 'Übernommen, noch nicht gespeichert.' + (j.logo ? ' Das Logo kommt nicht mit: bitte über „Bild hochladen“ einfügen.' : '');
        });
      })
      .catch(function () { msg.textContent = 'Die Signatur aus dem Designer ist gerade nicht lesbar.'; })
      .then(function () { button.disabled = false; });
  }

  function load() {
    doc = frame.contentDocument;
    doc.open();
    doc.write('<!doctype html><meta charset="utf-8">'
      + '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; img-src \'self\' https: http: data:; style-src \'unsafe-inline\'; font-src https: data:; base-uri \'none\'; form-action \'none\'">'
      + '<style>body{font-family:Calibri,Arial,sans-serif;font-size:11pt;margin:12px;min-height:200px;outline:0}img{max-width:100%}</style><body></body>');
    doc.close();
    setBody();
    doc.designMode = 'on';
    doc.addEventListener('input', function (e) { applySize(); keep(); sync(); activity(e); });
    doc.addEventListener('selectionchange', keep);
    ['keydown', 'pointerdown', 'wheel'].forEach(function (t) { doc.addEventListener(t, activity, { passive: true }); });
    // Links im Rahmen nie öffnen
    doc.addEventListener('click', function (e) { e.preventDefault(); });
    // Einfügen aus Word bringt sehr viel unsichtbares HTML mit (Grenze 5000 Zeichen)
    doc.addEventListener('paste', function (e) {
      e.preventDefault();
      doc.execCommand('insertText', false, (e.clipboardData || window.clipboardData).getData('text/plain'));
    });
    // Vollständige HTML-Dokumente verlören in der Ansicht Kopf und body-Angaben: als HTML bearbeiten
    if (FULL.test(ta.value)) {
      showSource(true);
      msg.textContent = 'Diese Signatur ist ein vollständiges HTML-Dokument und wird deshalb als HTML bearbeitet.';
    }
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
        var probe = new Image();
        probe.onload = function () { image(src, probe.naturalWidth); };
        probe.onerror = function () { image(src, 0); };
        probe.src = src;
        break;
      }
      case 'design': fromDesign(b); break;
      case 'imgfile': document.getElementById('m3-img-file').click(); break;
      case 'source': {
        var toSource = !frame.hidden;
        if (toSource) { sync(); showSource(true); return; }
        var toView = function () { setBody(); showSource(false); msg.textContent = ''; };
        if (!FULL.test(ta.value)) { toView(); break; }
        var q = 'In der Ansicht gehen <html>, <head> und <body> samt ihren Angaben verloren, sobald du etwas änderst. Trotzdem wechseln?';
        (window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(window.confirm(q))).then(function (ok) { if (ok) toView(); });
        break;
      }
    }
  });
  document.getElementById('m3-font').addEventListener('change', function () { if (this.value) cmd('fontName', this.value); this.value = ''; });
  document.getElementById('m3-size').addEventListener('change', function () { if (this.value) size(this.value); this.value = ''; });
  document.getElementById('m3-color').addEventListener('input', function () { cmd('foreColor', this.value); });
  document.getElementById('m3-img-file').addEventListener('change', function () {
    var input = this, file = input.files && input.files[0];
    if (!file) return;
    var fd = new FormData();
    fd.append('file', file);
    msg.textContent = 'Bild wird hochgeladen …';
    fetch('/m365/signatures/image', {method: 'POST', body: fd})
      .then(function (res) { return res.json(); })
      .then(function (j) {
        if (j.error) { msg.textContent = j.error; return; }
        msg.textContent = /^https:/i.test(j.url) ? '' : 'Achtung: Ohne öffentliche https-Adresse des PDH sehen Empfänger dieses Bild nicht.';
        image(j.url, j.width);
      })
      .catch(function () { msg.textContent = 'Hochladen nicht möglich.'; })
      .then(function () { input.value = ''; });
  });
  ta.form.addEventListener('submit', sync);
  load();
})();

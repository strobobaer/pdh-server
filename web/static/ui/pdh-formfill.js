/* Ausfüllformulare (D9b): Zwischenspeichern, Bedingungen, Unterschrift, Fotos.
   Texte kommen aus data-t-* am Formular (keine Vorlagen-Syntax in dieser Datei). */
(function () {
  'use strict';
  var form = document.querySelector('[data-ff-form]');
  if (!form) { return; }
  var statusEl = form.querySelector('[data-ff-status]');
  var versionEl = form.querySelector('[data-ff-version]');
  var dirty = false, busy = false, stopped = false;

  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () { return dirty || busy; }); // Schoner: sperren statt abmelden
  function t(k) { return form.getAttribute('data-t-' + k) || ''; }
  function say(txt) { if (statusEl) { statusEl.textContent = txt; } }

  /* ── Bedingungen: sichtbar, wenn das frühere Feld passt (wie auf dem Server) ── */
  function valuesOf(name) {
    var els = form.querySelectorAll('[name="' + name + '"]');
    var out = [];
    els.forEach(function (el) {
      if (el.disabled) { return; }
      if (el.type === 'checkbox') { if (el.checked) { out.push(el.value === '1' ? 'true' : el.value); } return; }
      if (el.type === 'radio') { if (el.checked) { out.push(el.value); } return; }
      if (el.value !== '') { out.push(el.value); }
    });
    return out;
  }
  function applyConditions() {
    form.querySelectorAll('[data-ff-field]').forEach(function (f) {
      var key = f.getAttribute('data-show-key');
      if (!key) { return; }
      var ctl = form.querySelector('[data-ff-field][data-key="' + key + '"]');
      var ok = !(ctl && ctl.hidden);
      if (ok) {
        var vals = valuesOf(key), op = f.getAttribute('data-show-op'), want = f.getAttribute('data-show-value');
        if (op === 'eq') { ok = vals.indexOf(want) >= 0; }
        else if (op === 'ne') { ok = vals.indexOf(want) < 0; }
        else if (op === 'set') { ok = vals.length > 0; }
        else if (op === 'unset') { ok = vals.length === 0; }
        else { ok = false; }
      }
      f.hidden = !ok;
      f.querySelectorAll('input,select,textarea').forEach(function (el) { el.disabled = !ok; });
    });
  }

  /* ── Zwischenspeichern ── */
  function data() {
    var fd = new FormData(form);
    Array.from(fd.keys()).forEach(function (k) { if (k.indexOf('p_') === 0 || k === 'act') { fd.delete(k); } });
    return fd;
  }
  function save() {
    if (!dirty || busy || stopped) { return; }
    busy = true; say(t('saving'));
    var sent = data();
    fetch(form.getAttribute('action'), { method: 'POST', body: sent, credentials: 'same-origin', headers: { 'X-PDH-Auto': '1' } })
      .then(function (r) {
        if (r.status === 409) { stopped = true; say(t('conflict')); return null; }
        if (!r.ok) { throw new Error('http'); }
        return r.json();
      })
      .then(function (j) {
        if (!j) { return; }
        if (versionEl && j.version) { versionEl.value = String(j.version); }
        dirty = false; say(t('saved'));
      })
      .catch(function () { say(t('error')); })
      .then(function () { busy = false; });
  }
  form.addEventListener('input', function (e) {
    if (e.target && e.target.type === 'file') { return; }
    dirty = true; applyConditions();
  });
  form.addEventListener('change', function (e) {
    if (e.target && e.target.type === 'file') { return; }
    dirty = true; applyConditions();
  });
  setInterval(save, 10000);
  /* Vor dem Abschicken ist alles im Formular: kein Zwischenspeichern mehr dazwischen */
  form.addEventListener('submit', function () { stopped = true; });
  applyConditions();

  /* ── Fotos: ohne Kamera und ohne Pflicht entfällt das Feld ── */
  var coarse = window.matchMedia && window.matchMedia('(pointer: coarse)').matches;
  if (!coarse && navigator.mediaDevices && navigator.mediaDevices.enumerateDevices) {
    navigator.mediaDevices.enumerateDevices().then(function (list) {
      var cam = list.some(function (d) { return d.kind === 'videoinput'; });
      if (cam) { return; }
      form.querySelectorAll('[data-ff-photo]').forEach(function (box) {
        if (box.getAttribute('data-required') === '1' || box.querySelector('.ff-thumbfig')) { return; }
        var f = box.closest('[data-ff-field]');
        if (f) { f.setAttribute('data-nocam', '1'); f.hidden = true; }
      });
    }).catch(function () { /* Kamera unbekannt: Feld bleibt */ });
  }

  /* ── Unterschrift ── */
  function post(url, body) {
    return fetch(url, { method: 'POST', body: body, credentials: 'same-origin', headers: { 'Content-Type': 'application/x-www-form-urlencoded' } });
  }
  function enc(o) { return Object.keys(o).map(function (k) { return encodeURIComponent(k) + '=' + encodeURIComponent(o[k]); }).join('&'); }

  form.querySelectorAll('[data-ff-sign]').forEach(function (box) {
    var canvas = box.querySelector('canvas'), pad = box.querySelector('[data-ff-pad]'), signed = box.querySelector('[data-ff-signed]');
    var by = box.querySelector('[data-ff-signedby]'), url = box.getAttribute('data-url'), key = box.getAttribute('data-key');
    var ctx = canvas.getContext('2d'), drawing = false, drawn = false;
    function pos(e) {
      var r = canvas.getBoundingClientRect();
      return { x: (e.clientX - r.left) * canvas.width / r.width, y: (e.clientY - r.top) * canvas.height / r.height };
    }
    function reset() {
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      ctx.lineWidth = 3; ctx.lineCap = 'round'; ctx.lineJoin = 'round'; ctx.strokeStyle = '#000';
      drawn = false;
    }
    reset();
    canvas.style.touchAction = 'none';
    canvas.addEventListener('pointerdown', function (e) {
      drawing = true; canvas.setPointerCapture(e.pointerId);
      var p = pos(e); ctx.beginPath(); ctx.moveTo(p.x, p.y); ctx.lineTo(p.x + 0.1, p.y + 0.1); ctx.stroke(); drawn = true; e.preventDefault();
    });
    canvas.addEventListener('pointermove', function (e) {
      if (!drawing) { return; }
      var p = pos(e); ctx.lineTo(p.x, p.y); ctx.stroke(); e.preventDefault();
    });
    function stop() { drawing = false; }
    canvas.addEventListener('pointerup', stop);
    canvas.addEventListener('pointercancel', stop);
    box.querySelector('[data-ff-signclear]').addEventListener('click', reset);
    box.querySelector('[data-ff-signsave]').addEventListener('click', function () {
      if (!drawn) { say(t('signempty')); return; }
      post(url, enc({ key: key, png: canvas.toDataURL('image/png') })).then(function (r) {
        if (!r.ok) { throw new Error('http'); }
        return r.json();
      }).then(function (j) {
        var img = signed.querySelector('img');
        if (!img) { img = document.createElement('img'); img.className = 'ff-signimg'; img.alt = ''; signed.insertBefore(img, signed.firstChild); }
        img.src = url.replace(/\/sign$/, '/att/') + j.att;
        by.textContent = j.name + ' · ' + j.at;
        signed.hidden = false; pad.hidden = true; reset(); say(t('signed'));
      }).catch(function () { say(t('signfail')); });
    });
    box.querySelector('[data-ff-signdel]').addEventListener('click', function () {
      post(url, enc({ key: key, 'delete': '1' })).then(function (r) {
        if (!r.ok) { throw new Error('http'); }
        signed.hidden = true; pad.hidden = false; reset();
      }).catch(function () { say(t('signfail')); });
    });
  });

  /* ── Entwurf verwerfen: Rückfrage ── */
  var discard = document.querySelector('.ff-discard');
  if (discard) {
    discard.addEventListener('submit', function (e) {
      if (!window.confirm(discard.getAttribute('data-confirm') || '')) { e.preventDefault(); }
    });
  }
})();

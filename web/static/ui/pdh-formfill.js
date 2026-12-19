/* Ausfüllformulare (D9b): Zwischenspeichern, Bedingungen, Unterschrift, Fotos.
   Texte kommen aus data-t-* am Formular (keine Vorlagen-Syntax in dieser Datei). */
(function () {
  'use strict';

  /* ── Bedingungen: dieselbe Auswertung wie auf dem Server (document.Visible, fill_answers.go) ──
     Der Wert eines Feldes wird nach seiner Art normalisiert: Zahl mit Dezimalkomma, Haken als „true“,
     Auswahl und Bezug als Kennung. Reine Funktionen, damit sie ohne Seite prüfbar sind. */
  function fmtNum(f) {
    var s = (Math.abs(f) < 1e21) ? f.toFixed(10) : String(f);
    return s.indexOf('.') >= 0 ? s.replace(/0+$/, '').replace(/\.$/, '') : s;
  }
  function normNumber(raw) {
    var s = String(raw).trim().replace(/,/g, '.');
    if (!/^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/.test(s)) { return null; }
    var f = Number(s);
    if (!isFinite(f) || Math.abs(f) > 1e15) { return null; }
    var r = Math.round(Math.abs(f) * 1e10) / 1e10;
    f = f < 0 ? -r : r;
    if (f === 0) { f = 0; }
    return fmtNum(f);
  }
  function cleanText(raw, multiline) {
    var s = String(raw).replace(/\r\n/g, '\n').replace(/\r/g, '\n'), out = '';
    for (var i = 0; i < s.length; i++) {
      var c = s.charCodeAt(i), ch = s.charAt(i);
      if (c === 10 && multiline) { out += ch; }
      else if (c === 9 || c === 10) { out += ' '; }
      else if (c < 32 || c === 127) { continue; }
      else { out += ch; }
    }
    return out.trim();
  }
  /* items: [{type, value, checked, multiline}] der Bedienelemente eines Feldes (disabled schon entfernt) */
  function answerValues(type, items) {
    var out = [];
    items.forEach(function (it) {
      switch (type) {
        case 'in.check': if (it.checked) { out.push('true'); } break;
        case 'in.choice': if (it.checked !== false && it.value !== '') { out.push(it.value.trim()); } break;
        case 'in.number': var n = normNumber(it.value); if (n !== null) { out.push(n); } break;
        case 'in.text': var t = cleanText(it.value, !!it.multiline); if (t !== '') { out.push(t); } break;
        case 'in.date': if (/^\d{4}-\d{2}-\d{2}$/.test(it.value.trim())) { out.push(it.value.trim()); } break;
        case 'in.ref': if (it.value.trim() !== '') { out.push(it.value.trim()); } break;
        default: break; /* Foto und Unterschrift: wie auf dem Server nie ein Wert */
      }
    });
    return out;
  }
  function condition(vals, op, want) {
    if (op === 'eq') { return vals.indexOf(want) >= 0; }
    if (op === 'ne') { return vals.indexOf(want) < 0; }
    if (op === 'set') { return vals.length > 0; }
    if (op === 'unset') { return vals.length === 0; }
    return false;
  }
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { normNumber: normNumber, cleanText: cleanText, answerValues: answerValues, condition: condition };
    return;
  }

  var form = document.querySelector('[data-ff-form]');
  if (!form) { return; }
  var statusEl = form.querySelector('[data-ff-status]');
  var versionEl = form.querySelector('[data-ff-version]');
  /* rev zählt jede Änderung im Formular; savedRev ist der Stand, der sicher auf dem Server liegt */
  var rev = 0, savedRev = 0, stopped = false, chain = Promise.resolve(), pending = 0;

  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () { return rev !== savedRev || pending > 0; }); // Schoner: sperren statt abmelden
  function t(k) { return form.getAttribute('data-t-' + k) || ''; }
  function say(txt) { if (statusEl) { statusEl.textContent = txt; } }
  function setVersion(v) { if (versionEl && v) { versionEl.value = String(v); } }

  /* Alle Aufrufe an den Server laufen nacheinander (Zwischenspeichern, Unterschrift): so liest jeder die Version
     des vorigen und es gibt keine Selbstkonflikte. */
  function enqueue(job) {
    pending++;
    var p = chain.then(job, job);
    chain = p.then(function () { pending--; }, function () { pending--; });
    return p;
  }

  function valuesOf(f) {
    var type = f.getAttribute('data-type') || '';
    var items = [], nm = f.getAttribute('data-key');
    f.querySelectorAll('input,select,textarea').forEach(function (el) {
      if (el.disabled || el.name !== nm) { return; }
      if (el.type === 'checkbox' || el.type === 'radio') {
        if (el.type === 'checkbox' && type === 'in.check') { items.push({ checked: el.checked, value: el.value }); }
        else if (el.checked) { items.push({ checked: true, value: el.value }); }
        return;
      }
      items.push({ value: el.value, multiline: el.tagName === 'TEXTAREA' });
    });
    return answerValues(type, items);
  }
  function applyConditions() {
    form.querySelectorAll('[data-ff-field]').forEach(function (f) {
      var key = f.getAttribute('data-show-key');
      if (!key) { return; }
      var ctl = form.querySelector('[data-ff-field][data-key="' + key + '"]');
      var ok = !(ctl && ctl.hidden);
      if (ok) {
        ok = condition(ctl ? valuesOf(ctl) : [], f.getAttribute('data-show-op'), f.getAttribute('data-show-value'));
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
  function resetSigns(keys) {
    (keys || []).forEach(function (k) {
      form.querySelectorAll('[data-ff-sign]').forEach(function (box) {
        if (box.getAttribute('data-key') === k && box.resetPad) { box.resetPad(); }
      });
    });
  }
  /* Speichert, solange es etwas Ungespeichertes gibt. Was während des Sendens geändert wird, bleibt ungespeichert. */
  function save() {
    if (rev === savedRev || stopped) { return Promise.resolve(); }
    return enqueue(function () {
      if (rev === savedRev || stopped) { return null; }
      var snap = rev;
      say(t('saving'));
      return fetch(form.getAttribute('action'), { method: 'POST', body: data(), credentials: 'same-origin', headers: { 'X-PDH-Auto': '1' } })
        .then(function (r) {
          if (r.status === 409) { stopped = true; say(t('conflict')); return null; }
          if (r.status === 422) {
            return r.json().then(function (j) {
              setVersion(j.version); savedRev = snap; resetSigns(j.signReset);
              say((j.problems && j.problems[0]) ? j.problems[0] : t('invalid'));
            });
          }
          if (!r.ok) { throw new Error('http'); }
          return r.json().then(function (j) {
            setVersion(j.version);
            if (rev === snap) { savedRev = snap; say(t('saved')); } else { say(''); }
            if (j.signReset && j.signReset.length) { resetSigns(j.signReset); say(t('signreset')); }
          });
        })
        .catch(function () { say(t('error')); });
    });
  }
  function touched(e) {
    if (e.target && e.target.type === 'file') { return; }
    rev++; applyConditions();
  }
  form.addEventListener('input', touched);
  form.addEventListener('change', touched);
  setInterval(save, 10000);
  /* Speichern/Abgeben von Hand: läuft gerade etwas im Hintergrund, erst abwarten, dann mit dem neuen Stand senden */
  form.addEventListener('submit', function (e) {
    if (stopped && pending === 0) { return; }
    if (pending === 0) { stopped = true; return; }
    e.preventDefault();
    if (e.submitter && e.submitter.name) {
      var h = document.createElement('input');
      h.type = 'hidden'; h.name = e.submitter.name; h.value = e.submitter.value;
      form.appendChild(h);
    }
    stopped = true;
    chain.then(function () { form.submit(); });
  });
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
    /* Server hat die Unterschrift entfernt (Angaben geändert): Zeichenfeld wieder zeigen */
    box.resetPad = function () { signed.hidden = true; pad.hidden = false; reset(); };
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
    /* Erst alles Ungespeicherte sichern, dann mit dem aktuellen Stand unterschreiben (die Unterschrift gilt für diesen Stand) */
    function signCall(body, ok) {
      save().then(function () {
        return enqueue(function () {
          body.version = versionEl ? versionEl.value : '';
          return post(url, enc(body)).then(function (r) {
            if (r.status === 409) { stopped = true; say(t('conflict')); return null; }
            if (!r.ok) { return r.text().then(function (txt) { throw new Error(txt || 'http'); }); }
            return r.json().then(function (j) { setVersion(j.version); ok(j); });
          });
        });
      }).catch(function (err) { say(err && err.message && err.message !== 'http' && err.message.length < 200 ? err.message : t('signfail')); });
    }
    box.querySelector('[data-ff-signsave]').addEventListener('click', function () {
      if (!drawn) { say(t('signempty')); return; }
      signCall({ key: key, png: canvas.toDataURL('image/png') }, function (j) {
        var img = signed.querySelector('img');
        if (!img) { img = document.createElement('img'); img.className = 'ff-signimg'; img.alt = ''; signed.insertBefore(img, signed.firstChild); }
        img.src = url.replace(/\/sign$/, '/att/') + j.att;
        by.textContent = j.name + ' · ' + j.at;
        signed.hidden = false; pad.hidden = true; reset(); say(t('signed'));
      });
    });
    box.querySelector('[data-ff-signdel]').addEventListener('click', function () {
      signCall({ key: key, 'delete': '1' }, function () { signed.hidden = true; pad.hidden = false; reset(); });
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

/* Ausfüllformulare (D9b): Zwischenspeichern, Bedingungen, Unterschrift, Fotos.
   Texte kommen aus data-t-* am Formular (keine Vorlagen-Syntax in dieser Datei). */
(function () {
  'use strict';

  /* ── Bedingungen: dieselbe Auswertung wie auf dem Server (document.Visible, fill_answers.go) ──
     Der Wert eines Feldes wird nach seiner Art normalisiert: Zahl mit Dezimalkomma, Haken als „true“,
     Auswahl und Bezug als Kennung. Reine Funktionen, damit sie ohne Seite prüfbar sind (gemeinsamer
     Datensatz internal/modules/document/testdata/fill_norm.json). */
  /* Zahl wie der Server (Go, document.parseNumber): Komma als Punkt, als float64 lesen, höchstens 1e15, auf 10 Nachkommastellen
     mit Math.round(f*1e10)/1e10 (Go: math.Round, bei Halbwerten vom Nullpunkt weg), Darstellung wie strconv.FormatFloat(x,'f',-1,64)
     (kürzeste Ziffernfolge, nie mit Exponent). Dieselbe Gleitkomma-Rechnung, damit Bedingungen auf beiden Seiten gleich entscheiden. */
  function plainFloat(x) {
    if (Object.is(x, -0)) { return '-0'; }
    var s = String(x), m = /^(-?)(\d+)(?:\.(\d+))?e([+-]\d+)$/.exec(s);
    if (!m) { return s; }
    var digits = m[2] + (m[3] || ''), point = m[2].length + parseInt(m[4], 10), out;
    if (point <= 0) { out = '0.' + new Array(-point + 1).join('0') + digits; }
    else if (point >= digits.length) { out = digits + new Array(point - digits.length + 1).join('0'); }
    else { out = digits.slice(0, point) + '.' + digits.slice(point); }
    return m[1] + out;
  }
  function goRound(x) { return x < 0 ? -Math.round(-x) : Math.round(x); }
  function normNumber(raw) {
    var s = String(raw).trim().replace(/,/g, '.');
    if (!/^[+-]?(\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$/.test(s)) { return null; }
    var f = Number(s);
    if (!isFinite(f) || Math.abs(f) > 1e15) { return null; }
    return plainFloat(goRound(f * 1e10) / 1e10);
  }  function validDate(s) {
    var m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s);
    if (!m) { return false; }
    var y = +m[1], mo = +m[2], d = +m[3];
    if (y < 1 || mo < 1 || mo > 12 || d < 1) { return false; }
    var dim = [31, (y % 4 === 0 && (y % 100 !== 0 || y % 400 === 0)) ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31][mo - 1];
    return d <= dim;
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
  /* items: [{value, checked, multiline}] der Bedienelemente eines Feldes (disabled schon entfernt) */
  function answerValues(type, items) {
    var out = [];
    if (type === 'in.text' || type === 'in.number' || type === 'in.date') { items = items.slice(0, 1); } /* wie der Server: nur der erste Wert */
    items.forEach(function (it) {
      switch (type) {
        case 'in.check': if (it.checked) { out.push('true'); } break;
        case 'in.choice': if (it.checked !== false && it.value.trim() !== '') { out.push(it.value.trim()); } break;
        case 'in.number': var n = normNumber(it.value); if (n !== null) { out.push(n); } break;
        case 'in.text': var t = cleanText(it.value, !!it.multiline); if (t !== '') { out.push(t); } break;
        case 'in.date': if (validDate(it.value.trim())) { out.push(it.value.trim()); } break;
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
  /* Darf die Unterschrift gesendet werden? s = {clickRev, rev, saveOk, snap, photos}.
     Sie gilt nur für den Stand, den die Person beim Klick sah: hat sich das Formular seitdem geändert (rev), wird sie
     verworfen ("changed"); der Server muss genau den sichtbaren Stand bestätigt haben ("hold"); offene Fotos ("photos"). */
  function signDecision(s) {
    if (s.rev !== s.clickRev) { return 'changed'; }
    if (!s.saveOk || s.rev !== s.snap) { return 'hold'; }
    if (s.photos) { return 'photos'; }
    return 'ok';
  }
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = { normNumber: normNumber, cleanText: cleanText, answerValues: answerValues, condition: condition, validDate: validDate, signDecision: signDecision };
    return;
  }

  var form = document.querySelector('[data-ff-form]');
  if (!form) { return; }
  var statusEl = form.querySelector('[data-ff-status]');
  var versionEl = form.querySelector('[data-ff-version]');
  /* rev zählt jede Änderung im Formular. savedRev = Stand, den der Server bestätigt hat (HTTP 200);
     rejectedRev = Stand, den der Server beanstandet hat (HTTP 422: nur die gültigen Angaben sind gespeichert) –
     er wird nicht von selbst noch einmal gesendet, gilt aber nicht als gespeichert. */
  var rev = 0, savedRev = 0, rejectedRev = -1, stopped = false, chain = Promise.resolve(), pending = 0, submitting = false, conflicted = false;

  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () { return rev !== savedRev || pending > 0; }); // Schoner: sperren statt abmelden
  function t(k) { return form.getAttribute('data-t-' + k) || ''; }
  function say(txt) { if (statusEl && !(conflicted && txt !== t('conflict'))) { statusEl.textContent = txt; } } /* ein Konflikthinweis bleibt stehen */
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
  /* Nur innerhalb der Warteschlange aufrufen. Ergebnis: {ok, snap}. ok = der Server hat genau den Stand snap bestätigt. */
  function saveNow() {
    if (stopped) { return Promise.resolve({ ok: false }); }
    if (rev === savedRev) { return Promise.resolve({ ok: true, snap: rev }); }
    /* ein schon beanstandeter Stand wird nicht noch einmal gesendet (auch nicht von später ausgeführten Aufträgen) */
    if (rev === rejectedRev) { return Promise.resolve({ ok: false }); }
    var snap = rev;
    say(t('saving'));
    return fetch(form.getAttribute('action'), { method: 'POST', body: data(), credentials: 'same-origin', headers: { 'X-PDH-Auto': '1' } })
      .then(function (r) {
        if (r.status === 409) { stopped = true; conflicted = true; say(t('conflict')); return { ok: false }; }
        if (r.status === 422) {
          return r.json().then(function (j) {
            setVersion(j.version); rejectedRev = snap; resetSigns(j.signReset);
            say((j.problems && j.problems[0]) ? j.problems[0] : t('invalid'));
            return { ok: false };
          });
        }
        if (!r.ok) { throw new Error('http'); }
        return r.json().then(function (j) {
          setVersion(j.version);
          savedRev = snap; rejectedRev = -1;
          if (rev === snap) { say(t('saved')); } else { say(''); }
          if (j.signReset && j.signReset.length) { resetSigns(j.signReset); say(t('signreset')); }
          return { ok: true, snap: snap };
        });
      })
      .catch(function () { say(t('error')); return { ok: false }; });
  }
  function save() {
    if (rev === savedRev || rev === rejectedRev || stopped || submitting) { return Promise.resolve(); }
    return enqueue(saveNow);
  }
  function touched(e) {
    if (e.target && e.target.type === 'file') { return; }
    rev++; applyConditions();
  }
  form.addEventListener('input', touched);
  form.addEventListener('change', touched);
  setInterval(save, 10000);

  /* Speichern/Abgeben von Hand: genau ein Absendeversuch; läuft noch etwas im Hintergrund (Zwischenspeichern, Unterschrift),
     wird erst alles abgewartet und dann mit dem neuen Stand gesendet. Die gewählte Aktion steht in einem einzigen act-Feld. */
  form.addEventListener('submit', function (e) {
    if (submitting) { e.preventDefault(); return; }
    submitting = true;
    if (pending === 0) { stopped = true; return; }
    e.preventDefault();
    var act = form.querySelector('input[type=hidden][data-ff-act]');
    if (!act) { act = document.createElement('input'); act.type = 'hidden'; act.name = 'act'; act.setAttribute('data-ff-act', '1'); form.appendChild(act); }
    act.value = (e.submitter && e.submitter.name === 'act') ? e.submitter.value : 'save';
    say(t('saving'));
    chain.then(function () { if (conflicted) { return; } stopped = true; form.submit(); });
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
  function photosPending() {
    return Array.from(form.querySelectorAll('input[type=file]')).some(function (el) { return el.files && el.files.length > 0; });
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
    /* Die ganze Aktion steht sofort in der Warteschlange: erst alles Ungespeicherte sichern, und nur wenn der Server genau
       den sichtbaren Stand bestätigt hat (kein Fehler, keine neue Eingabe, keine ausstehenden Fotos), unterschreiben.
       Entfernen (needsSaved = false) braucht das nicht. */
    function signCall(body, needsSaved, ok) {
      if (stopped || submitting) { return; }
      /* Stand beim Klick: Änderungszähler und – wenn alles gespeichert ist – die bestätigte Version */
      var clickRev = rev, clickVersion = (rev === savedRev && pending === 0 && versionEl) ? versionEl.value : null;
      enqueue(function () {
        if (needsSaved && rev !== clickRev) { say(t('signreset')); return null; } /* schon vor dem Speichern geändert */
        return saveNow().then(function (res) {
          if (needsSaved) {
            var d = signDecision({ clickRev: clickRev, rev: rev, saveOk: res.ok, snap: res.snap, photos: photosPending() });
            if (d === 'changed') { say(t('signreset')); return null; }
            if (d === 'hold') { say(t('signhold')); return null; }
            if (d === 'photos') { say(t('signphotos')); return null; }
          } else if (stopped) { return null; }
          body.version = (needsSaved && clickVersion) ? clickVersion : (versionEl ? versionEl.value : '');
          return post(url, enc(body)).then(function (r) {
            if (r.status === 409) { stopped = true; conflicted = true; say(t('conflict')); return null; }
            if (!r.ok) { return r.text().then(function (txt) { throw new Error(txt || 'http'); }); }
            return r.json().then(function (j) { setVersion(j.version); ok(j); });
          });
        }).catch(function (err) { say(err && err.message && err.message !== 'http' && err.message.length < 200 ? err.message : t('signfail')); });
      });
    }
    box.querySelector('[data-ff-signsave]').addEventListener('click', function () {
      if (!drawn) { say(t('signempty')); return; }
      var png = canvas.toDataURL('image/png');
      signCall({ key: key, png: png }, true, function (j) {
        var img = signed.querySelector('img');
        if (!img) { img = document.createElement('img'); img.className = 'ff-signimg'; img.alt = ''; signed.insertBefore(img, signed.firstChild); }
        img.src = url.replace(/\/sign$/, '/att/') + j.att;
        by.textContent = j.name + ' · ' + j.at;
        signed.hidden = false; pad.hidden = true; reset(); say(t('signed'));
      });
    });
    box.querySelector('[data-ff-signdel]').addEventListener('click', function () {
      signCall({ key: key, 'delete': '1' }, false, function () { signed.hidden = true; pad.hidden = false; reset(); });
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

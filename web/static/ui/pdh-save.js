// Speichern über das Menüband (0.82.408): alle geänderten Formulare nacheinander speichern.
// Benutzt von pdh-settings.js (Einstellseiten) und pdh-std.js (Standardtasten). Jedes Formular geht seinen
// eigenen Weg wie mit seinem eigenen Knopf (Rückfragen, Prüfungen, Rechte am Server):
//   – Formulare mit hx-post senden per htmx, die Antwort entscheidet;
//   – gewöhnliche Formulare werden vor dem letzten per fetch gesendet (das letzte lädt die Seite wie gewohnt).
// Ersetzt eine Antwort ein noch nicht gespeichertes Formular, bekommt das neue die Eingaben zurück.
// Wird eines abgelehnt oder ist sein Knopf gesperrt, werden die übrigen trotzdem gespeichert – dann ohne
// Seitenwechsel, damit die nicht gespeicherten Eingaben stehen bleiben. Nur „Abbrechen“ beendet alles.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  function status(kind, msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg); }
  // Meldung eines Formulars in der Statusleiste: Wer dessen Eingabe verwirft, nimmt mit withdraw(f) nur diese zurück –
  // steht dort inzwischen etwas anderes (oder scheiterten mehrere Formulare), bleibt es stehen.
  var spoke = null;
  function withdraw(f) {
    var mine = spoke && spoke.el === f ? spoke.text : null, bar = document.getElementById('global-status-footer'), line = document.getElementById('footer-status-error');
    if (mine === null) return;
    spoke = null;
    if (!bar || !line || !bar.classList.contains('error') || line.textContent !== mine) return;
    window.pdhStatusHold = false;
    status('ok', T('Bereit'));
  }
  function sub(s, vals) { var i = 0; return String(s).replace(/%s/g, function () { return i < vals.length ? vals[i++] : ''; }); }
  function toArray(l) { return [].slice.call(l || []); }
  // alle Felder des Formulars, auch die außerhalb mit form="…" (form.elements)
  function fields(f) {
    return toArray(f.elements && f.elements.length !== undefined ? f.elements : f.querySelectorAll('input,select,textarea,button'))
      .filter(function (el) { return /^(input|select|textarea|button)$/i.test(el.tagName || ''); });
  }
  function isHtmx(f) { return f.hasAttribute('hx-post'); }
  function hasFile(f) { return fields(f).some(function (el) { return el.type === 'file' && el.value; }); }
  // der Knopf, den auch die Eingabetaste nähme
  function submitter(f) {
    return fields(f).filter(function (el) {
      var tag = (el.tagName || '').toLowerCase(), type = (el.getAttribute && el.getAttribute('type') || '').toLowerCase();
      return (tag === 'button' && (!type || type === 'submit')) || (tag === 'input' && (type === 'submit' || type === 'image'));
    })[0] || null;
  }

  // Zugeklapptes öffnen und hinspringen: Reiter, <details>, ausgeblendete Karten
  function reveal(el) {
    var pane = el.closest ? el.closest('.rec-pane') : null;
    if (pane && pane.dataset && pane.dataset.pane && !pane.classList.contains('active') && typeof window.recTab === 'function') window.recTab(pane.dataset.pane);
    for (var n = el.parentElement || el.parent; n && n.tagName && n.tagName !== 'BODY'; n = n.parentElement || n.parent) {
      if (n.tagName === 'DETAILS') n.open = true;
      if (n.hidden) n.hidden = false;
      if (n.style && n.style.display === 'none') n.style.display = 'block';
    }
    var box = el.closest ? el.closest('#md-edit') : null;
    if (box && box.getClientRects && !box.getClientRects().length && typeof window.mdToggleEdit === 'function') window.mdToggleEdit();
    try { el.scrollIntoView({ block: 'center' }); } catch (e) { /* ohne Bild */ }
    try { el.focus(); } catch (e) { /* nicht fokussierbar */ }
  }
  function labelOf(el) {
    var l = el.labels && el.labels[0];
    if (!l && el.closest) l = el.closest('label');
    if (!l && el.closest && !(el.getAttribute && el.getAttribute('aria-label'))) { // Schild steht nur daneben
      var g = el.closest('.form-group');
      if (g && g.querySelectorAll('input:not([type="hidden"]),select,textarea').length === 1) l = g.querySelector('.form-label');
    }
    var t = l ? String(l.textContent || '') : '';
    if (l && l.contains && l.contains(el) && el.textContent) t = t.replace(el.textContent, ' '); // Auswahl im Schild: ohne ihre Einträge
    t = t.replace(/\*/g, ' ').replace(/\s+/g, ' ').trim();
    return (t || (el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('placeholder'))) || el.name || '').slice(0, 60);
  }
  // Nur Leerzeichen sind keine Angabe: Pflichtfelder gelten dann als leer (der Server lehnt sie ebenso ab)
  function blank(el) {
    if (el && el.required && /^(text|search|)$/.test(el.type === 'textarea' ? '' : el.type || '') && el.value && !/\S/.test(el.value)) el.value = '';
  }
  document.addEventListener('change', function (e) { blank(e.target); }, true); // vor der Prüfung des Browsers
  // Pflichtfelder prüfen; bei Fehler das Feld aufklappen, hinspringen und beim Namen nennen
  function check(f, name) {
    if (f.noValidate) return true;
    fields(f).forEach(blank);
    if (typeof f.checkValidity === 'function' && !f.checkValidity()) {
      var bad = fields(f).filter(function (el) { return el.willValidate && el.checkValidity && !el.checkValidity(); })[0];
      if (bad) {
        reveal(bad);
        status('error', sub(T('Bitte prüfen: %s'), [(name ? name + ' – ' : '') + labelOf(bad) + ': ' + (bad.validationMessage || '')]));
      }
      if (f.reportValidity) f.reportValidity();
      return false;
    }
    return typeof f.reportValidity !== 'function' || f.reportValidity();
  }

  // ── Eingaben merken und zurückgeben ────────────────────────────
  function keyOf(f) {
    var hidden = fields(f).filter(function (el) { return el.type === 'hidden' && el.name; }).map(function (el) { return el.name + '=' + el.value; });
    return [f.getAttribute('hx-post') || f.getAttribute('action') || '', f.getAttribute('data-settings-form') || ''].concat(hidden).join('|');
  }
  function editable(f) {
    return fields(f).filter(function (el) { return el.name && !/^(hidden|submit|button|reset|image|file)$/.test(el.type || '') && el.tagName !== 'BUTTON'; });
  }
  function box(el) { return el.type === 'checkbox' || el.type === 'radio'; }
  function values(f) { return editable(f).map(function (el) { return { name: el.name, v: box(el) ? el.checked : el.value }; }); }
  function restore(f, vals) {
    var seen = {};
    editable(f).forEach(function (el) {
      var i = seen[el.name] || 0; seen[el.name] = i + 1;
      var hit = vals.filter(function (x) { return x.name === el.name; })[i];
      if (!hit) return;
      var now = box(el) ? el.checked : el.value;
      if (now === hit.v) return;
      if (box(el)) el.checked = hit.v; else el.value = hit.v;
      try { el.dispatchEvent(new Event('input', { bubbles: true })); el.dispatchEvent(new Event('change', { bubbles: true })); } catch (e) { /* ohne Ereignisse */ }
    });
  }
  function live(f) { return f.isConnected !== undefined ? f.isConnected : (!document.body || !document.body.contains || document.body.contains(f)); }
  function find(key) { return toArray(document.querySelectorAll('form')).filter(function (x) { return keyOf(x) === key; })[0] || null; }

  // ── Meldung einer Seite ────────────────────────────────────────
  // Viele Seiten antworten auf ein abgelehntes Formular mit sich selbst und einem Satz darin (nicht mit X-PDH-Error).
  // Nur ausdrücklich gekennzeichnete Sätze zählen (data-answer="ok|err"): Dauerhafte Hinweise einer Seite („Storniert“,
  // „PIN gesperrt“, Frist überschritten) sehen genauso aus und sind keine Antwort (TestAnswersMarked).
  // answer(doc, bad, good): dieser Satz als { el, text, field, bad }; bad = sicher abgelehnt (Fehlerstatus, ?err=),
  // good = sicher gespeichert (Weiterleitung ohne ?err=). Ohne sicheres Zeichen hat die Erfolgsmeldung Vorrang.
  // field = Name des Felds, das der Server beanstandet (data-field, inField in form_error.go).
  function say(doc, kind) {
    var hit = toArray(doc.querySelectorAll('[data-answer="' + kind + '"]')).filter(function (el) {
      if (el.hidden || (el.style && el.style.display === 'none') || (el.closest && el.closest('dialog,[hidden],.rec-pane:not(.active)'))) return false;
      return !!String(el.textContent || '').trim();
    })[0];
    return hit ? { el: hit, text: String(hit.textContent).replace(/\s+/g, ' ').trim().slice(0, 300), field: hit.getAttribute('data-field') || '' } : null;
  }
  function answer(doc, bad, good) {
    var ok = bad ? null : say(doc, 'ok');
    if (ok || good) return ok;
    var e = say(doc, 'err');
    if (e) e.bad = true;
    return e;
  }
  // refusal: Grund aus der Adresse einer Weiterleitung – null = nicht abgelehnt; oft nur ein Kürzel (?e=…), dann steht
  // der Satz auf der Seite
  function refusal(search) {
    var q = new URLSearchParams(search || '');
    for (var i = 0, k = ['err', 'error', 'fehler', 'override_error', 'bulkerr', 'e']; i < k.length; i++) if (q.get(k[i])) return q.get(k[i]);
    return null;
  }
  // showField: zum beanstandeten Feld springen, sonst zur Meldung selbst. Gibt es den Namen mehrfach (gleiche
  // Formulare untereinander), zählt das gesendete, sonst das abgelehnte Formular (data-refused).
  function showField(a) {
    var f = null;
    var named = a.field ? toArray(document.getElementsByName(a.field)).filter(function (el) { return el.type !== 'hidden'; }) : [];
    f = named.filter(function (el) { return a.el && el.form === a.el; })[0] ||
      named.filter(function (el) { return el.closest && el.closest('[data-refused]'); })[0] || named[0] || null;
    if (!f) { if (a.el) reveal(a.el); return; }
    f.setAttribute('aria-invalid', 'true');
    if (a.el && !f.getAttribute('aria-describedby')) { if (!a.el.id) a.el.id = 'pdh-answer'; f.setAttribute('aria-describedby', a.el.id); }
    f.addEventListener('input', function () { f.removeAttribute('aria-invalid'); }, { once: true });
    reveal(f);
  }

  // ── Senden ─────────────────────────────────────────────────────
  var waiting = null; // { el, done } – hängende Rückfrage oder Antwort
  function plain(head) { try { return decodeURIComponent(head || ''); } catch (e) { return head || ''; } } // setErrHead verschlüsselt den Satz
  function htmxError(d) {
    var x = d.xhr, head = x && x.getResponseHeader ? plain(x.getResponseHeader('X-PDH-Error')) : '';
    if (!d.successful) return head || T('Nicht gespeichert');
    if (head) return head;
    var t = (x && x.responseText) || '', m = /data-act-result="err"[^>]*>([\s\S]*?)<\/div>/.exec(t);
    // Ältere Wege antworten auf eine Ablehnung nur mit einem einzigen roten Satz und Status 200 – das ist kein Erfolg
    if (!m && (m = /^\s*<(span|div|p)\b[^>]*color:\s*var\(--red\)[^>]*>((?:(?!<\/\1>)[\s\S])*)<\/\1>\s*$/.exec(t))) m = [m[0], m[2]];
    return m ? m[1].replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim() || T('Nicht gespeichert') : '';
  }
  // die Antwort nennt das beanstandete Feld (setFieldHead): hinspringen
  document.addEventListener('htmx:afterRequest', function (e) {
    var d = e.detail || {}, x = d.xhr, el = (d.requestConfig && d.requestConfig.elt) || d.elt;
    var field = x && x.getResponseHeader ? x.getResponseHeader('X-PDH-Field') : '';
    if (field && el && el.tagName === 'FORM') showField({ field: field, el: el });
  });
  function request(f, btn) {
    if (typeof f.requestSubmit === 'function') { if (btn) f.requestSubmit(btn); else f.requestSubmit(); }
    else f.submit();
  }
  // send: Ergebnis-Versprechen { ok, why } oder null, wenn die Seite mit der Antwort wechselt
  function send(f, isLast, btn) {
    if (isHtmx(f)) {
      return new Promise(function (resolve) {
        var done = function (ok, why, stop) {
          document.removeEventListener('htmx:afterRequest', after);
          waiting = null; resolve({ ok: ok, why: why, stop: stop });
        };
        var after = function (e) {
          var d = e.detail || {}, el = (d.requestConfig && d.requestConfig.elt) || d.elt;
          if (el !== f) return;
          var why = htmxError(d);
          done(!why, why);
        };
        document.addEventListener('htmx:afterRequest', after);
        waiting = { el: f, done: done };
        request(f, btn);
      });
    }
    var stays = f.getAttribute && f.getAttribute('data-refuse-stay') !== null;
    if (!isLast || stays) {
      return new Promise(function (resolve) {
        var done = function (ok, why, stop, url) {
          f._pdhVia = null; waiting = null;
          if (ok && isLast && url) { location.href = url; return; } // wie gesendet: die Seite wechselt
          resolve({ ok: ok, why: why, stop: stop });
        };
        f._pdhVia = done;
        waiting = { el: f, done: done };
        request(f, btn);
      });
    }
    request(f, btn);
    return null;
  }
  // Hält der Browser das Absenden an (Pflichtfeld leer, falsches Format), springt er selbst zum Feld – die Statusleiste
  // nennt es ebenfalls. Je Absenden nur das erste Feld; reine Suchformulare (GET) bleiben still.
  var told = false;
  document.addEventListener('invalid', function (e) {
    var el = e.target, f = el && el.form;
    if (told || !f || !f.getAttribute || !(f.hasAttribute('hx-post') || /^post$/i.test(f.getAttribute('method') || ''))) return;
    told = true;
    setTimeout(function () { told = false; }, 0);
    var text = sub(T('Bitte prüfen: %s'), [labelOf(el) + ': ' + (el.validationMessage || '')]);
    spoke = { el: f, text: text };
    status('error', text);
  }, true);
  // Zuletzt am Fenster: Rückfragen und Prüfungen der Seite sind durch – jetzt ohne Seitenwechsel senden
  if (typeof window.addEventListener === 'function') {
    window.addEventListener('submit', function (e) {
      var f = e.target, done = f && f._pdhVia;
      // data-refuse-stay: Der Server lehnt mit einem Satz ohne Seite ab – das Formular bleibt samt Eingaben stehen
      var stays = f && f.getAttribute && f.getAttribute('data-refuse-stay') !== null;
      // läuft schon ein Absenden dieses Formulars: das zweite (Doppelklick, Eingabetaste) verfällt
      if (stays && f._pdhBusy) { e.preventDefault(); if (done) done(false, ''); return; }
      if (!done && stays && !e.defaultPrevented) {
        done = function (ok, why, stop, url) {
          if (ok) location.href = url || location.href;
          else if (typeof window.setGlobalStatus === 'function') {
            spoke = { el: f, text: why || T('Nicht gespeichert') };
            window.setGlobalStatus('error', T('Nicht gespeichert'), 0, why);
          }
        };
      }
      if (!done) return;
      if (e.defaultPrevented) { done(false, ''); return; } // die Seite sendet selbst
      e.preventDefault();
      if (stays) done = busy(f, done);
      try { viaFetch(f, e.submitter, done); } catch (x) { done(false, x && x.message || String(x)); }
    });
    window.addEventListener('pageshow', function (e) { // aus dem Verlauf zurück: nichts läuft mehr
      if (e.persisted) toArray(document.querySelectorAll('form')).forEach(function (f) { f._pdhBusy = false; });
    });
  }
  // busy: sperrt das Formular, bis die Antwort da ist. Nach Erfolg wechselt die Seite gleich – bis dahin noch gesperrt.
  function busy(f, done) {
    f._pdhBusy = true;
    return function (ok) {
      if (ok) setTimeout(function () { f._pdhBusy = false; }, 3000); else f._pdhBusy = false;
      return done.apply(null, arguments);
    };
  }
  function viaFetch(f, btn, answered) {
    var data = new FormData(f);
    // abgelehnt: Das nächste Absenden ist ein neues. Eine Ablehnung per Weiterleitung gilt dem Server als ausgeführt – mit
    // derselben Kennung (request_once.gohtml) käme sie einfach noch einmal, und die berichtigte Eingabe ginge verloren.
    var gone = false;
    var done = function (ok) {
      if (!ok) { if (f.dataset) delete f.dataset.once; f._pdhGone = 0; }
      if (window.pdhStd && window.pdhStd.settled) window.pdhStd.settled(f, ok, gone);
      return answered.apply(null, arguments);
    };
    if (btn && btn.name) data.append(btn.name, btn.value || '');
    var action = (btn && btn.getAttribute && btn.getAttribute('formaction')) || f.getAttribute('action') || location.href;
    var body = (f.getAttribute('enctype') || '') === 'multipart/form-data' ? data : new URLSearchParams(data);
    fetch(action, { method: (f.getAttribute('method') || 'post').toUpperCase(), credentials: 'same-origin', body: body }).then(function (r) {
      gone = lost(r.status);
      var why = plain(r.headers.get('X-PDH-Error')), code = null;
      try { code = refusal(new URL(r.url, location.href).search); } catch (e) { /* ohne Adresse */ }
      if (!why && code && /\s/.test(code)) why = code;
      if (why || (r.ok && !code)) {
        var field = r.headers.get('X-PDH-Field');
        try { field = field || new URL(r.url, location.href).searchParams.get('feld'); } catch (e) { /* ohne Adresse */ }
        done(!why, why, false, why ? '' : r.url);
        if (why && field) showField({ field: field, el: f });
        return;
      }
      // die Seite selbst als Antwort: der Satz steht darin
      return r.text().then(function (t) {
        var a = null;
        var type = r.headers.get('Content-Type') || '';
        try { a = /html/i.test(type) ? answer(new DOMParser().parseFromString(t, 'text/html'), true) : null; } catch (e) { /* ohne Leser */ }
        var line = !a && !r.ok && typeof window.pdhErrText === 'function' ? window.pdhErrText(r.status, type, t, '') : '';
        done(false, a ? a.text : line || (r.ok ? T('Nicht gespeichert') : 'HTTP ' + r.status));
        if (a && a.field) showField({ field: a.field, el: f });
      });
    }).catch(function (e) { gone = true; done(false, e && e.message || String(e)); });
  }
  // lost: Die Antwort kam nicht vom PDH (Verbindung weg oder Vermittler davor) – gespeichert oder nicht, ist offen
  function lost(status) { return !status || status === 502 || status === 504; }
  // Rückfrage mit „Abbrechen“ beantwortet (pdh-dialog.js): der Vorgang ist beendet
  document.addEventListener('pdh:confirm-cancel', function (e) {
    if (waiting && e.target === waiting.el) waiting.done(false, T('Abgebrochen'), true);
  });

  // run: list der Formulare speichern. o.name(f) Name für Meldungen, o.send(f, isLast, btn) eigener Sendeweg,
  // o.saved(f) nach Erfolg. Ergebnis: false = nichts gesendet; ein Versprechen (true/false) sonst.
  // Wechselt die Seite mit dem letzten Formular, wird das Versprechen nie erfüllt.
  function run(list, o) {
    o = o || {};
    var name = o.name || function () { return ''; };
    var i;
    for (i = 0; i < list.length; i++) if (!check(list[i], name(list[i]))) return false;
    // htmx zuerst (die Seite bleibt), dann gewöhnliche; Datei-Formulare ans Ende (sie behalten ihre Datei)
    var rank = function (f) { return isHtmx(f) ? 0 : hasFile(f) ? 2 : 1; };
    var order = list.map(function (f, n) { return { f: f, n: n }; }).sort(function (a, b) { return rank(a.f) - rank(b.f) || a.n - b.n; })
      .map(function (x) { return { f: x.f, key: keyOf(x.f), vals: values(x.f), name: name(x.f) }; });
    var total = order.length, done = 0, errors = [];
    // die Eingaben der nicht gespeicherten Formulare zurückgeben, falls eine Antwort sie ersetzt hat
    function giveBack(list) { list.forEach(function (x) { var g = live(x.f) ? x.f : find(x.key); if (g) restore(g, x.vals); }); }
    function failed(item, why, stop) {
      // ohne Grund: die Seite sendet selbst – dann nichts weiter anstoßen
      if (why !== '') errors.push({ item: item, why: why });
      done++;
      if (why === '' || stop || done === total) return finish(order.slice(done));
      return step();
    }
    function finish(open) {
      giveBack(errors.map(function (e) { return e.item; }).concat(open || []));
      if (errors.length) {
        var text = sub(T('‚%s‘ wurde nicht gespeichert: %s'), [errors[0].item.name, errors[0].why]);
        spoke = errors.length === 1 ? { el: errors[0].item.f, text: text } : null;
        status('error', text);
      }
      else if (!open && total > 1) status('ok', T('Gespeichert'));
      return !errors.length && !open;
    }
    function step() {
      var item = order[done], f = item.f;
      if (!live(f)) { f = find(item.key); if (!f) return Promise.resolve(failed(item, T('Das Formular ist nicht mehr da – bitte die Seite neu laden.'))); item.f = f; }
      restore(f, item.vals);
      var btn = null;
      if (!f.hasAttribute('data-settings-form')) {
        btn = submitter(f);
        if (btn && btn.disabled) {
          if (total === 1) reveal(btn);
          return Promise.resolve(failed(item, sub(T('Der Knopf „%s“ ist noch gesperrt.'), [String(btn.textContent || '').replace(/\s+/g, ' ').trim()])));
        }
      }
      var p = (o.send || send)(f, done === total - 1 && !errors.length, btn);
      if (!p) return new Promise(function () {});
      return p.then(function (r) {
        if (!r.ok) return failed(item, r.why, r.stop);
        if (o.saved) o.saved(item.f);
        done++;
        if (done === total) return finish();
        return step();
      });
    }
    return step();
  }

  // ── Hervorhebung der Taste „Speichern“ (0.82.409) ──────────────
  // Farben und Schalter kommen aus der Darstellung (pdh-app.js → mark), das Aussehen aus pdh.css.
  var markColors = { '': 'var(--warn)', accent: 'var(--accent)', ok: 'var(--ok)', err: 'var(--err)' };
  function mark(m) {
    var root = document.documentElement;
    var color = function (c) { return String(c || '').charAt(0) === '#' ? c : markColors[c || ''] || markColors['']; };
    root.dataset.savemark = m.on ? 'on' : 'off';
    root.dataset.savemarkLine = m.line ? 'on' : 'off';
    root.dataset.savemarkBlink = m.blink ? 'on' : 'off';
    root.style.setProperty('--savemark-line', color(m.line_color));
    root.style.setProperty('--savemark-bg', color(m.bg_color));
    root.style.setProperty('--savemark-alpha', (100 - (m.trans || 0)) + '%');
  }
  // gibt es etwas zu speichern? Formulare der Seiten (pdh-std.js) oder Einstellungen (pdh-settings.js)
  function markCheck() {
    var s = window.pdhSettings;
    var dirty = !!document.querySelector('form[data-rec-dirty="1"]') || !!(s && s.dirty && s.dirty());
    document.documentElement.classList.toggle('pdh-unsaved', dirty);
  }
  if (window.PDH_MARK_DEFAULT) {
    var soon = function () { setTimeout(markCheck, 0); };
    ['input', 'change', 'click', 'reset', 'submit', 'htmx:afterRequest', 'htmx:afterSwap'].forEach(function (n) { document.addEventListener(n, soon); });
    setInterval(markCheck, 500); // Speichern und Verwerfen laufen auch ohne eigenes Ereignis
  }

  window.pdhSave = { run: run, send: send, check: check, reveal: reveal, answer: answer, refusal: refusal, showField: showField, fields: fields, mark: mark, markCheck: markCheck, withdraw: withdraw, problem: htmxError, lost: lost };
})();

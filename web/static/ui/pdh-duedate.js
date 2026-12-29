// Rückfrage „freier Tag“: Antwortet der Server beim Speichern mit 409 und der Kopfzeile X-PDH-Free-Day, fragt ein
// Fenster nach – Vorschlag nehmen, trotzdem setzen oder abbrechen. Die Anfrage wird dann mit
// X-PDH-Free-Day-Answer wiederholt (internal/core/duedate/http.go). Gilt für fetch, htmx und das Planer-Formular.
(function () {
  'use strict';
  var ASK = 'X-PDH-Free-Day', ANSWER = 'X-PDH-Free-Day-Answer';
  var W = window;
  var T = function (s) { return typeof W.pdhT === 'function' ? W.pdhT(s) : s; };

  function parse(value) {
    try { return value ? JSON.parse(decodeURIComponent(value)) : null; } catch (e) { return null; }
  }
  function short(day) { return day.slice(8, 10) + '.' + day.slice(5, 7) + '.'; }

  // Liefert 'use=JJJJ-MM-TT', 'keep' oder '' (abgebrochen).
  function ask(q) {
    return new Promise(function (resolve) {
      var opener = document.activeElement;
      var d = document.createElement('dialog');
      d.className = 'pdh-ask';
      d.setAttribute('aria-labelledby', 'pdh-free-title');
      var h = document.createElement('h2'); h.id = 'pdh-free-title'; h.textContent = T('Freier Tag'); d.appendChild(h);
      var p = document.createElement('p'); p.className = 'pdh-ask-text'; p.textContent = q.message; d.appendChild(p);
      var bar = document.createElement('div'); bar.className = 'pdh-ask-bar';
      var result = '';
      function button(label, value, cls) {
        var b = document.createElement('button'); b.type = 'button'; b.className = 'btn ' + cls; b.textContent = label;
        b.addEventListener('click', function () { result = value; d.close(); });
        bar.appendChild(b);
        return b;
      }
      button(T('Abbrechen'), '', '');
      button(T('Trotzdem setzen'), 'keep', '');
      var use = button(short(q.suggest) + ' ' + T('nehmen'), 'use=' + q.suggest, 'btn-primary');
      d.appendChild(bar);
      d.addEventListener('cancel', function () { result = ''; });
      d.addEventListener('close', function () {
        d.remove();
        try { if (opener && opener.focus && document.contains(opener)) opener.focus(); } catch (e) { /* Auslöser weg */ }
        if (result.indexOf('use=') === 0) showDay(q.day, q.suggest);
        resolve(result);
      });
      document.body.appendChild(d);
      if (typeof d.showModal === 'function') d.showModal(); else d.setAttribute('open', '');
      use.focus();
    });
  }

  // Datumsfelder mit dem abgelehnten Tag zeigen den übernommenen.
  function showDay(from, to) {
    document.querySelectorAll('input[type="date"]').forEach(function (i) { if (i.value === from) { i.value = to; i.defaultValue = to; } });
  }

  if (typeof W.fetch === 'function') {
    var inner = W.fetch.bind(W);
    W.fetch = function (input, init) {
      var again = typeof Request === 'function' && input instanceof Request ? input.clone() : input;
      return inner(input, init).then(function (res) {
        if (res.status !== 409) return res;
        var q = parse(res.headers.get(ASK));
        if (!q) return res;
        return ask(q).then(function (answer) {
          if (!answer) return res;
          var opts = Object.assign({}, init || {});
          var headers = new Headers(opts.headers || (again instanceof Request ? again.headers : undefined));
          headers.set(ANSWER, answer);
          opts.headers = headers;
          return W.fetch(again, opts);
        });
      });
    };
  }

  // htmx: die Antwort für das auslösende Element merken und die Anfrage erneut auslösen.
  var answers = new WeakMap();
  document.addEventListener('htmx:configRequest', function (e) {
    var el = e.detail.elt, a = answers.get(el);
    if (!a) return;
    e.detail.headers[ANSWER] = a;
    answers.delete(el);
  });
  document.addEventListener('htmx:beforeOnLoad', function (e) {
    var xhr = e.detail.xhr;
    if (!xhr || xhr.status !== 409) return;
    var q = parse(xhr.getResponseHeader(ASK));
    if (!q) return;
    e.preventDefault();
    var el = e.detail.requestConfig && e.detail.requestConfig.elt || e.detail.elt;
    var cfg = e.detail.requestConfig || {}, etc = e.detail.etc || {};
    ask(q).then(function (answer) {
      if (!answer) {
        // wer die Anzeige schon verändert hat (gezogene Raute im Zeitplan), nimmt das zurück
        document.dispatchEvent(new CustomEvent('pdh:free-day-cancel', { detail: { path: cfg.path || '' } }));
        return;
      }
      // htmx.ajax ohne Auslöser (elt = body): kein Klick, der die Anfrage wiederholt – selbst noch einmal senden
      if (el === document.body) {
        var headers = {}; headers[ANSWER] = answer;
        W.htmx.ajax(cfg.verb, cfg.path, { target: cfg.target, swap: etc.swapOverride, values: cfg.unfilteredParameters, headers: headers });
        return;
      }
      answers.set(el, answer);
      if (el.tagName === 'FORM' && el.requestSubmit) el.requestSubmit(); else W.htmx.trigger(el, 'click');
    });
  });

  function refused(res) {
    var text = '';
    try { text = res ? decodeURIComponent(res.headers.get('X-PDH-Error') || '') : ''; } catch (e) { text = ''; }
    W.alert(text || T('Nicht gespeichert'));
  }

  // Planer und Formulare mit data-free-day: gewöhnliche Formulare – per fetch senden, damit die Rückfrage
  // erscheinen kann. Speichert das Menüband (pdh-save.js, _pdhVia), sendet es selbst per fetch.
  document.addEventListener('submit', function (e) {
    var f = e.target;
    var action = f && f.getAttribute && f.getAttribute('action') || '';
    if (e.defaultPrevented || f._pdhVia || (action.indexOf('/planner/maintenance') !== 0 && !(f.hasAttribute && f.hasAttribute('data-free-day')))) return;
    e.preventDefault();
    var data = new FormData(f);
    if (e.submitter && e.submitter.name) data.append(e.submitter.name, e.submitter.value || '');
    var body = f.getAttribute('enctype') === 'multipart/form-data' ? data : new URLSearchParams(data);
    W.fetch(action, { method: 'POST', credentials: 'same-origin', body: body }).then(function (res) {
      if (res.redirected || res.ok) { W.location.assign(res.url); return; }
      // abgelehnt: die Eingabe bleibt stehen; die Meldung zeigt der Rahmen (pdh-app.js), sonst hier
      if (res.status === 409 && res.headers.get(ASK)) return; // Rückfrage abgebrochen
      if (typeof W.pdhShowRefusal !== 'function') { refused(res); return; }
      var field = res.headers.get('X-PDH-Field');
      if (field && W.pdhSave && W.pdhSave.showField) W.pdhSave.showField({ field: field, el: f });
      // antwortet die Seite mit sich selbst, steht der Satz darin (pdh-save.js)
      if (res.headers.get('X-PDH-Error') || !W.pdhSave || !W.pdhSave.answer || !/html/i.test(res.headers.get('Content-Type') || '')) return;
      return res.text().then(function (t) {
        var a = W.pdhSave.answer(new DOMParser().parseFromString(t, 'text/html'), true);
        if (!a) return;
        if (a.field && document.getElementsByName(a.field).length) W.pdhSave.showField({ field: a.field, el: f });
        W.setGlobalStatus('error', T('Nicht gespeichert'), 0, a.text);
      });
    }).catch(function () { if (typeof W.pdhShowRefusal !== 'function') refused(null); });
  });
})();

/* Abschluss-Assistent und Fenster „Unterbrechen“ am Anlagenterminal: pdhCardComplete(type, id, done, opts) öffnet das
   Passende mit dem Token aus /terminal/vorgaenge/beenden bzw. …/unterbrechen (opts = Antwort des Servers samt
   whoID = gewählte Person ohne Karte, onCancel).
   Das Token gilt fünf Minuten und nur für die angemeldete Karte. Läuft es ab, holt diese Datei ein neues; ist die Karte
   inzwischen abgemeldet, bittet sie um die Karte. Die Eingaben bleiben dabei stehen. Meldet sich eine andere Person an,
   schließt das Fenster – vorher bietet pdhCardHold „Unterbrechen“ für die bisherige Person an.
   Texte deutsch wie am ganzen Terminal. */
(function () {
  'use strict';
  var W = null; // offene Arbeit: {type, id, who, whoID, person, card, only, token, lost, renew, next, nextAt}
  var LOST = 'Karte bitte erneut vorhalten – deine Eingaben bleiben stehen.';
  var NEXT_MS = 180000; // so lange gilt „danach die andere Karte“
  var by = function (id) { return document.getElementById(id); };
  function el(tag, cls, text) { var e = document.createElement(tag); if (cls) e.className = cls; if (text) e.textContent = text; return e; }
  function fail(text) { var e = new Error(text); e.status = 401; return e; }
  function pauseOpen() { var p = by('cp'); return !!(p && p.classList.contains('open')); }
  function say(kind, text) {
    var m = pauseOpen() ? by('cp').querySelector('[data-cp="msg"]') : by('cw-msg');
    if (m) { m.className = 'cw-msg ' + kind; m.textContent = text; }
  }

  // Neues Token für dieselbe Person. Der Server prüft alles neu (Karte, Recht, Stand des Auftrags).
  function renew(w) {
    if (w.renew) return w.renew;
    var body = 'type=' + encodeURIComponent(w.type) + '&id=' + encodeURIComponent(w.id) + (w.whoID ? '&who=' + encodeURIComponent(w.whoID) : '');
    w.renew = window.fetch('/terminal/vorgaenge/' + (w.only === 'pause' ? 'unterbrechen' : 'beenden'), {
      method: 'POST', credentials: 'same-origin', cache: 'no-store',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', Accept: 'application/json' }, body: body
    }).then(function (r) {
      return r.text().then(function (t) {
        var d = null;
        try { d = JSON.parse(t); } catch (e) { d = null; }
        if (r.ok && d && d.token) {
          if (d.person !== w.person || d.card !== w.card) throw fail('Jetzt ist eine andere Person angemeldet.');
          w.token = d.token;
          w.lost = false;
          return;
        }
        // 422: Das Terminal arbeitet auch ohne Karte und verlangt eine Person – mit Karte heißt das ebenfalls „Karte weg“
        if (w.card && (r.status === 403 || (r.status === 422 && !w.whoID))) { w.lost = true; throw fail(LOST); }
        throw fail((d && d.error) || (/^\s*</.test(t) ? '' : t.trim().slice(0, 200)) || 'Die Anmeldung ist abgelaufen.');
      });
    });
    var clear = function () { w.renew = null; };
    w.renew.then(clear, clear);
    return w.renew;
  }

  function sender(w) {
    return function (url, o) {
      var send = function () {
        var x = Object.assign({ credentials: 'same-origin' }, o || {});
        x.headers = Object.assign({}, x.headers || {}, { Authorization: 'Bearer ' + w.token });
        return window.fetch(url, x);
      };
      // 401: Das Token gilt nicht mehr, der Server hat nichts getan – einmal erneuern und wiederholen
      return send().then(function (r) { return r.status === 401 ? renew(w).then(send) : r; });
    };
  }

  window.pdhCardComplete = function (type, id, done, opts) {
    opts = opts || {};
    var w = W = { type: type, id: id, who: opts.who || '', whoID: opts.whoID || '', person: opts.person || '', card: opts.card === true,
      only: opts.only || '', token: opts.token, lost: false, renew: null, next: null, nextAt: 0 };
    var ended = function (fn) {
      return function () {
        var a = arguments, go = w.next && Date.now() - w.nextAt < NEXT_MS ? w.next : null;
        if (W === w) W = null;
        // erst die wartende Karte melden, dann weiter wie gewohnt
        Promise.resolve(go ? go() : null).then(function () { if (typeof fn === 'function') fn.apply(null, a); });
      };
    };
    var cancelled = function () { if (W === w) W = null; if (typeof opts.onCancel === 'function') opts.onCancel(); };
    if (w.only === 'pause') {
      window.pdhPause(type, id, { fetch: sender(w), opened: new Date().toISOString(), onDone: ended(done), onCancel: cancelled });
      return;
    }
    return window.pdhComplete(type, id, ended(done), { token: opts.token, fetch: sender(w), who: opts.who, pre: opts.pre || [], stations: opts.stations || [], onCancel: cancelled });
  };

  // Ist ein Fenster offen? Dann lädt das Terminal die Seite nicht neu (terminal.js).
  window.pdhCardBusy = function () { return !!W; };

  function closeWork() {
    if (pauseOpen() && window.pdhPauseClose) window.pdhPauseClose();
    if (W && typeof window.cwClose === 'function') window.cwClose();
    return !W;
  }

  // Andere Karte vorgehalten oder „Abmelden“ getippt, solange die Person noch arbeitet: go() meldet erst nach der
  // Antwort um. true = übernommen, false = sofort wie gewohnt.
  window.pdhCardHold = function (go) {
    var w = W;
    if (!w || !w.card || w.lost) return false;
    if (by('pdh-card-ask')) return true; // die Frage steht schon da
    if (pauseOpen()) { say('warn', 'Bitte zuerst „Unterbrechen“ speichern oder abbrechen.'); return true; }
    if (typeof window.cwCanPause !== 'function' || !window.cwCanPause()) return false;
    var box = el('div', 'cw-overlay open'), card = el('div', 'cw'), head = el('div', 'cw-head'), foot = el('div', 'cw-body');
    box.id = 'pdh-card-ask';
    box.setAttribute('role', 'dialog');
    box.setAttribute('aria-modal', 'true');
    box.setAttribute('aria-labelledby', 'pdh-card-ask-h');
    var h = el('h2', '', 'Rundgang vorher unterbrechen?');
    h.id = 'pdh-card-ask-h';
    head.appendChild(h);
    head.appendChild(el('div', 'sub', (w.who || 'Die angemeldete Person') + ' arbeitet noch an diesem Auftrag. Unterbrechen bucht die Zeit und lässt eine Notiz für den Nächsten zu.'));
    var button = function (cls, text, fn) {
      var b = el('button', 't-btn big' + cls, text);
      b.type = 'button';
      b.addEventListener('click', function () { box.remove(); fn(); });
      foot.appendChild(b);
      return b;
    };
    var first = button(' primary', 'Unterbrechen', function () {
      if (W !== w) return;
      w.next = go;
      w.nextAt = Date.now();
      window.cwPause();
    });
    button('', 'Ohne Unterbrechen wechseln', function () {
      // erst ummelden: Schließen lädt die Seite neu und bräche die Anmeldung ab. War es dieselbe Karte, geht es weiter.
      Promise.resolve(go()).then(function () { if (W === w && w.lost) closeWork(); });
    });
    button('', 'Im Rundgang bleiben', function () {});
    card.appendChild(head);
    card.appendChild(foot);
    box.appendChild(card);
    document.body.appendChild(box);
    first.focus();
    return true;
  };

  // Stand der Anmeldung (terminal.js meldet ihn nach jeder Nachfrage)
  document.addEventListener('pdh-card-login', function (e) {
    var w = W, n = document.querySelector('[data-card-name]'), ask = by('pdh-card-ask');
    if (!w || !w.card) return;
    if (!e.detail) {
      if (ask) ask.remove();
      if (!w.lost) { w.lost = true; say('warn', LOST); }
      return;
    }
    var name = String((n && n.textContent) || '').trim();
    if (name !== w.who) { closeWork(); return; }
    if (!w.lost) return;
    renew(w).then(function () { if (W === w) say('ok', 'Wieder angemeldet – einfach weitermachen.'); },
      function (err) { if (W === w) say('err', err.message); });
  });
})();

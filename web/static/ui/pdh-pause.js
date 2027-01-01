/* Fenster „Unterbrechen“ einer Wartung mit Checkliste (Vorlage pause-dialog in completion_wizard.gohtml, Server
   maint_pause.go): Zeit mit Vorschlag oder „wird gestoppt“, wer war dabei, Station, Notiz für den Nächsten.
   pdhPause(type, id, {token, opened, fetch, t, onDone, onCancel}) öffnet es.
     token/fetch: wie im Assistenten (Karte am Leitstand oder Terminal); opened: Öffnen des Assistenten (ISO);
     onDone(Antwort) nach dem Speichern, sonst lädt die Seite neu; onCancel() beim Schließen ohne Speichern.
   Die Einmal-Kennung entsteht beim Öffnen und bleibt bis zum Erfolg oder Schließen: Ein zweites Absenden bucht nie
   doppelt. Eine Ablehnung (z. B. überschnittene Zeit) lässt das Fenster mit allen Eingaben offen.
   Texte stehen übersetzt als data-t-… am Fenster – der Leitstand und das Terminal haben kein pdh-boot. */
(function () {
  'use strict';
  var S = null; // Zustand des offenen Fensters
  var pad = function (n) { return String(n).padStart(2, '0'); };
  var box = function () { return document.getElementById('cp'); };
  var at = function (n) { return box().querySelector('[data-cp="' + n + '"]'); };
  var text = function (k) { return box().getAttribute('data-t-' + k) || ''; };
  function fill(s) { var a = [].slice.call(arguments, 1), n = 0; return s.replace(/%[sd]/g, function () { return a[n++]; }); }
  function dur(m) { return Math.floor(m / 60) + ':' + pad(m % 60) + ' h'; }
  function el(tag, cls, t) { var e = document.createElement(tag); if (cls) e.className = cls; if (t != null) e.textContent = t; return e; }
  // Einmal-Kennung; ohne https fehlt crypto.randomUUID
  function newOnce() {
    var b = new Uint8Array(16), c = window.crypto;
    if (c && c.getRandomValues) c.getRandomValues(b);
    else for (var i = 0; i < 16; i++) b[i] = Math.random() * 256;
    return Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  }
  function say(kind, t) { var m = at('msg'); m.className = 'cw-msg ' + kind; m.textContent = t || ''; }
  function read(res, t) { return window.pdhMaterial.json(res, t); }

  function minutes() { var v = String(at('min').value).trim(); return /^\d+$/.test(v) ? +v : 0; }
  // „08:10 – 10:42 (2:32 h)“
  function range() {
    var m = /T(\d\d):(\d\d)$/.exec(at('start').value), min = minutes(), out = '';
    if (m && min > 0) {
      var end = (+m[1] * 60 + +m[2] + min) % 1440;
      out = fill(text('range'), m[1] + ':' + m[2], pad(Math.floor(end / 60)) + ':' + pad(end % 60), dur(min));
    }
    at('range').textContent = out;
  }

  function people() {
    var i = S.info, q = at('people-q').value.trim().toLowerCase(), all = at('all').checked, list = at('people');
    var none = !(i.colleagues || []).some(function (c) { return c.suggested; });
    list.replaceChildren();
    (i.colleagues || []).forEach(function (c) {
      if (!S.sel[c.id] && (!(all || none || c.suggested || q) || (q && c.name.toLowerCase().indexOf(q) < 0))) return;
      var l = el('label'), x = el('input');
      x.setAttribute('type', 'checkbox');
      x.value = c.id;
      x.checked = !!S.sel[c.id];
      x.addEventListener('change', function () { S.sel[c.id] = x.checked; });
      l.appendChild(x);
      l.appendChild(el('span', '', ' ' + c.name));
      l.appendChild(el('span', 'dept', c.department || '–'));
      list.appendChild(l);
    });
    if (!list.children.length) list.appendChild(el('div', 'cw-empty', text('nobody')));
  }

  function show(i) {
    S.info = i;
    at('title').textContent = i.title;
    at('run').hidden = !i.stops;
    at('run-text').textContent = i.stops ? fill(text(i.stops === 'work' ? 'work' : 'clock'), i.since, dur(i.since_min || 0)) : '';
    at('time').hidden = !!i.stops;
    at('other').hidden = !i.other;
    at('other-text').textContent = i.other || '';
    at('start').value = i.suggest_start || '';
    at('min').value = String(i.suggest_min || 0);
    range();
    var sel = at('station'), none = el('option', '', text('last'));
    sel.replaceChildren();
    none.value = '';
    sel.appendChild(none);
    (i.stations || []).forEach(function (s) {
      var o = el('option', '', fill(text('station'), s.no) + (s.name ? ' · ' + s.name : ''));
      o.value = s.id;
      sel.appendChild(o);
    });
    sel.value = i.station_id || '';
    at('station-box').hidden = !(i.stations || []).length;
    people();
    at('body').hidden = false;
    at('go').disabled = false;
    at('note').focus();
  }

  function close(done) {
    var s = S;
    S = null;
    box().classList.remove('open');
    at('people').replaceChildren(); // am Leitstand und Terminal steht schon die nächste Person da
    at('note').value = '';
    at('title').textContent = '';
    if (s && !done && typeof s.opts.onCancel === 'function') s.opts.onCancel();
  }

  window.pdhPause = function (type, id, opts) {
    if (!box() || S) return;
    opts = opts || {};
    var cur = S = { once: newOnce(), type: type, id: id, opts: opts, sel: {}, info: null, busy: false };
    cur.t = opts.t || function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
    cur.fetch = opts.fetch || function (u, o) {
      o = Object.assign({ credentials: 'same-origin' }, o || {});
      if (opts.token) o.headers = Object.assign({}, o.headers || {}, { Authorization: 'Bearer ' + opts.token });
      return window.fetch(u, o);
    };
    cur.url = '/complete/' + encodeURIComponent(type) + '/' + encodeURIComponent(id) + '/pause';
    at('body').hidden = true;
    at('go').disabled = true;
    at('note').value = at('people-q').value = '';
    at('all').checked = false;
    at('title').textContent = '';
    say('', text('load'));
    box().classList.add('open');
    cur.fetch(cur.url + (opts.opened ? '?opened=' + encodeURIComponent(opts.opened) : '')).then(function (res) { return read(res, cur.t); }).then(function (j) {
      if (S !== cur) return;
      say('', '');
      show(j.data);
    }).catch(function (e) { if (S === cur) say('err', e.message); });
  };

  // schließt das Fenster ohne Speichern (andere Person am Terminal, pdh-card-work.js); nie, solange es speichert
  window.pdhPauseClose = function () { if (S && !S.busy) close(false); };

  function send() {
    var cur = S;
    if (!cur || cur.busy || !cur.info) return;
    var i = cur.info, min = minutes();
    if (!i.stops && (min < 1 || min > 1440)) { say('err', text('need')); at('min').focus(); return; }
    cur.busy = true;
    at('go').disabled = true;
    say('', text('save'));
    var body = { once: cur.once, station_id: at('station').value, note: at('note').value.trim(), opened_at: cur.opts.opened || '',
      colleagues: Object.keys(cur.sel).filter(function (k) { return cur.sel[k]; }) };
    if (!i.stops) { body.start = at('start').value; body.minutes = min; }
    cur.fetch(cur.url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      .then(function (res) { return read(res, cur.t); }).then(function (j) {
        // Meldung kurz stehen lassen (Hinweis zur Zeit länger), das Fenster bleibt so lange gesperrt
        say('ok', j.message);
        if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('ok', j.message);
        setTimeout(function () {
          close(true);
          if (typeof cur.opts.onDone === 'function') cur.opts.onDone(j); else window.location.reload();
        }, j.data && j.data.note_text ? 3500 : 900);
      }).catch(function (e) {
        cur.busy = false;
        if (S !== cur) return;
        say('err', e.status ? e.message : text('net'));
        at('go').disabled = false;
      });
  }

  function init() {
    if (!box()) return;
    at('go').addEventListener('click', send);
    at('cancel').addEventListener('click', function () { if (S && !S.busy) close(false); });
    at('start').addEventListener('input', range);
    at('min').addEventListener('input', range);
    at('people-q').addEventListener('input', function () { if (S && S.info) people(); });
    at('all').addEventListener('change', function () { if (S && S.info) people(); });
    // Esc schließt nur dieses Fenster, nicht den Assistenten darunter
    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || !S) return;
      e.preventDefault();
      e.stopPropagation();
      if (!S.busy) close(false);
    }, true);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init); else init();
})();

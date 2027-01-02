// Startbildschirm der App im Browser (widgets/start_cockpit.gohtml): Kacheln laden und jede Minute auffrischen, eine neue
// Störung groß in der Mitte zeigen. Was die Person schon gesehen hat, merkt sich der Browser.
(function () {
  'use strict';
  var root = document.getElementById('sk');
  if (!root) return;
  var body = root.querySelector('[data-sk-body]'), old = root.querySelector('[data-sk-old]'), layer = root.querySelector('[data-sk-new]');
  var key = 'pdh-start-seen-' + root.dataset.user, seen = [], back = null, busy = false, last = 0;
  try { seen = JSON.parse(localStorage.getItem(key)) || []; } catch (e) { seen = []; }

  function faults() { return Array.prototype.slice.call(body.querySelectorAll('[data-sk-fault]')); }
  function markSeen() {
    seen = faults().map(function (f) { return f.dataset.skFault; });
    try { localStorage.setItem(key, JSON.stringify(seen)); } catch (e) { /* ohne Speicher nur bis zum Neuladen */ }
  }
  function close() {
    layer.hidden = true;
    if (back && back.isConnected) back.focus();
    back = null;
  }
  function show() {
    var list = faults().filter(function (f) { return seen.indexOf(f.dataset.skFault) < 0; }), n = list.length;
    if (!n) { if (!layer.hidden) close(); return; }
    var head = layer.querySelector('h2'), go = layer.querySelector('[data-sk-go]');
    head.textContent = n === 1 ? head.dataset.t1 : n + ' ' + head.dataset.tn;
    layer.querySelector('.sk-new-t').textContent = list[0].dataset.title;
    layer.querySelector('.sk-new-i').textContent = list[0].dataset.info;
    go.textContent = n === 1 ? go.dataset.t1 : go.dataset.tn;
    go.href = n === 1 ? '/faults/' + encodeURIComponent(list[0].dataset.skFault) : '/faults?tab=items&chip=open';
    if (layer.hidden) { back = document.activeElement; layer.hidden = false; go.focus(); }
  }
  function visible() { return !document.hidden && root.offsetParent !== null; }
  function load() {
    if (busy || !visible()) return;
    busy = true;
    last = Date.now();
    fetch('/cockpit/kacheln', { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      if (r.status === 401 || r.redirected) { location.reload(); throw new Error('abgemeldet'); }
      if (!r.ok) throw new Error(String(r.status));
      return r.text();
    }).then(function (html) {
      var at = document.activeElement, tile = body.contains(at) ? at.getAttribute('data-sk-tile') : null;
      body.innerHTML = html;
      body.removeAttribute('aria-busy');
      old.hidden = true;
      if (tile) { var again = body.querySelector('[data-sk-tile="' + tile + '"]'); if (again) again.focus(); }
      show();
    }).catch(function () { old.hidden = false; }).then(function () { busy = false; });
  }

  root.querySelector('[data-sk-scan]').addEventListener('click', function () {
    if (typeof window.pdhScanLive === 'function') window.pdhScanLive(); else location.href = '/scan';
  });
  layer.querySelector('[data-sk-go]').addEventListener('click', markSeen);
  layer.querySelector('[data-sk-close]').addEventListener('click', function () { markSeen(); close(); });
  layer.addEventListener('keydown', function (e) {
    if (e.key === 'Escape') { markSeen(); close(); return; }
    if (e.key !== 'Tab') return;
    var a = layer.querySelector('[data-sk-go]'), b = layer.querySelector('[data-sk-close]');
    e.preventDefault();
    (document.activeElement === a ? b : a).focus();
  });
  var all = root.querySelector('[data-sk-all]'), dash = root.closest('.sk-dash');
  if (all && dash) all.addEventListener('click', function () {
    dash.classList.add('sk-all');
    all.hidden = true;
    var grid = document.getElementById('dw-root');
    if (grid) grid.scrollIntoView({ block: 'start' });
  });
  document.addEventListener('visibilitychange', function () { if (Date.now() - last > 10000) load(); });
  setInterval(load, 60000);
  load();
})();

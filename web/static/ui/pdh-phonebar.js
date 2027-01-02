// Fußleiste am Handy: Die Aktionen der offenen Seite stehen unten in 1 bis 4 Feldern, „Neu“ ist immer das rechte Viertel.
// Jedes Feld drückt den vorhandenen Knopf der Seite oder des Menübands – Rechte, Rückfragen und Ziele bleiben dort.
(function () {
  'use strict';
  var bar = document.getElementById('pdh-phonebar');
  if (!bar || document.documentElement.classList.contains('pdh-embedded')) return;
  // Felder: Text (data-t-…), Symbol, Knöpfe in der Reihenfolge, in der sie gelten. main: Hauptaktion, fresh: „Neu“, all: alle Knöpfe dieser Aktion ausblenden.
  var BOOK = {t: 'book', i: 'ti-arrows-exchange', main: 1, q: '[data-rk="part-book"],[data-rk="stock-book"],a.btn[href^="/inventory/book"]'};
  var STD_NEW = {t: 'new', i: 'ti-plus', fresh: 1, q: '[data-std="new"]'};
  var DETAIL = [
    {t: 'done', i: 'ti-check', main: 1, all: 1, q: '[data-rk="rec-complete"],[data-rk="rec-finish"],.cw-finish.md-do-btn'},
    {t: 'pause', i: 'ti-player-pause', q: '[data-rk="rec-pause"]'},
    {t: 'wait', i: 'ti-hourglass', q: '[data-rk="rec-wait"],[data-wait-open]'},
    {t: 'stop', i: 'ti-player-stop', q: '[data-rk="time-stop"]', or: {t: 'time', i: 'ti-player-play', q: '[data-rk="time-start"],[hx-post$="/time/start"]'}}
  ];
  var PAGES = [
    [/^\/inventory\/(book|transfer)$/, [
      {t: 'cancel', i: 'ti-x', q: '.mb-go .mb-cancel'},
      {t: 'book', i: 'ti-check', main: 1, q: '#mb-submit'}]],
    [/^\/inventory$|^\/inventory\/[0-9a-f-]{36}$|^\/storage/, [BOOK,
      {t: 'new', i: 'ti-plus', fresh: 1, q: '[data-std="new"],button.btn[onclick*="new-part-form"]'}]],
    [/^\/werkzeuge\/neu$/, [{t: 'create', i: 'ti-check', main: 1, q: '.main .tl-btns button[type=submit]'}]],
    [/^\/werkzeuge$/, [
      {t: 'change', i: 'ti-replace', main: 1, q: '[data-rk="tl-change"]'},
      {t: 'new', i: 'ti-plus', fresh: 1, q: '[data-rk="tl-new"]'}]],
    [/^\/betriebsmittel$/, [{t: 'new', i: 'ti-plus', fresh: 1, q: '[data-rk="eq-new"]'}]],
    [/^\/(faults|tickets|tasks|setup)\/[0-9a-f-]{36}$|^\/maintenance\/(tasks\/)?[0-9a-f-]{36}$/, DETAIL],
    [/^\/(faults|tickets|tasks|maintenance|setup)$/, [
      {t: 'new', i: 'ti-plus', fresh: 1, q: '[data-rk^="new-"],button.btn[onclick^="pdhCreate("],a.btn[href="/setup/new"]'}]],
    [/^\/infrastructure$/, [STD_NEW]],
    [/^\/projects$/, [{t: 'new', i: 'ti-plus', fresh: 1, q: '[data-std="new"],button.btn[onclick*="new-project-form"]'}]],
    [/^\/time$/, [
      {t: 'stop', i: 'ti-player-stop', q: '[data-rk="time-stop"]', or: {t: 'start', i: 'ti-player-play', q: '[data-rk="time-start"],.main button[onclick="openStart()"]'}},
      {t: 'time', i: 'ti-clock-plus', main: 1, q: '[data-rk="time-manual"],.main button[onclick^="window.pdhTimeManual.open"]'}]],
    [/^\/chat$/, [{t: 'new', i: 'ti-message-plus', fresh: 1, q: 'button[onclick="Chat.openNewChat()"]'}]]
  ];
  var hit = PAGES.find(function (p) { return p[0].test(location.pathname); });
  if (!hit) return;

  // Ausgegraut mit Grund (kein Recht) zählt nicht; nur kurz gesperrte Knöpfe bleiben als gesperrtes Feld.
  function find(f) {
    var all = Array.prototype.slice.call(document.querySelectorAll(f.q));
    return all.find(function (e) { return !e.closest('dialog') && !e.matches('.off,[data-std-off],[aria-disabled="true"]') && !(e.closest('[data-when]') && e.closest('[data-when]').hidden); });
  }
  function cell(f, src) {
    var b = document.createElement('button'), i = document.createElement('i'), s = document.createElement('span');
    b.type = 'button';
    b.className = 'pbar-f' + (f.main ? ' pbar-main' : '') + (f.fresh ? ' pbar-new' : '');
    b.disabled = !!src.disabled;
    i.className = 'ti ' + f.i;
    i.setAttribute('aria-hidden', 'true');
    s.textContent = bar.getAttribute('data-t-' + f.t);
    b.append(i, s);
    b.addEventListener('click', function () { src.click(); });
    return b;
  }
  var sig = '';
  function draw() {
    var out = [];
    hit[1].forEach(function (f) {
      var src = find(f);
      if (!src && f.or) { f = f.or; src = find(f); }
      if (src) out.push([f, src]);
    });
    out = out.slice(0, 4);
    var now = out.map(function (o) { return o[0].t + (o[1].disabled ? '-' : '+'); }).join() + out.length;
    if (now === sig && out.every(function (o, n) { return bar.children[n] && bar.children[n].pbSrc === o[1]; })) return;
    sig = now;
    bar.replaceChildren.apply(bar, out.map(function (o) { var c = cell(o[0], o[1]); c.pbSrc = o[1]; return c; }));
    bar.hidden = !out.length;
    document.documentElement.classList.toggle('has-pbar', !!out.length);
    // all: auch der zweite Knopf derselben Aktion verschwindet, wenn das Feld den aus dem Menüband drückt.
    out.forEach(function (o) {
      (o[0].all ? Array.prototype.slice.call(document.querySelectorAll(o[0].q)) : [o[1]]).forEach(function (e) {
        if (!e.closest('.ribbon,.fbar,dialog')) e.classList.add('pbar-src');
      });
    });
  }
  var wait = 0;
  function later() { if (!wait) wait = requestAnimationFrame(function () { wait = 0; draw(); }); }
  draw();
  document.addEventListener('DOMContentLoaded', draw);
  new MutationObserver(function (list) {
    if (list.some(function (m) { return !bar.contains(m.target); })) later();
  }).observe(document.body, {subtree: true, childList: true, attributes: true, attributeFilter: ['disabled', 'aria-disabled', 'hidden', 'data-std-off']});
})();

/* Widget „Offene Vorgänge“ der Startseite: Kacheln wie am Leitstand und Board nach Status.
   Die Liste (dieselben Daten und Filter wie die Tabelle) kommt von renderDashTable
   (dashboard.gohtml), Aufklappen über data-rx wie jede Tabellenzeile. Das Board ist nur
   Anzeige: es mischt alle Vorgangsarten, verschoben wird im Board der jeweiligen Art. */
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var COLUMNS = [
    ['open', 'Offen', 'ti-circle'],
    ['analyzing', 'Analysiert', 'ti-brain'],
    ['in_progress', 'In Arbeit', 'ti-player-play'],
    ['pending', 'Wartet', 'ti-hourglass']
  ];

  function el(tag, cls, text, icon) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (icon) {
      var i = document.createElement('i');
      i.className = 'ti ' + icon;
      i.setAttribute('aria-hidden', 'true');
      e.appendChild(i);
      e.appendChild(document.createTextNode(' '));
    }
    if (text) e.appendChild(document.createTextNode(text));
    return e;
  }
  function statusKey(t) { return t.st || (t.running ? 'in_progress' : 'open'); }
  function column(t) {
    var k = statusKey(t);
    return COLUMNS.some(function (c) { return c[0] === k; }) ? k : 'open';
  }
  function statusText(t) { return T(t.stl || (t.running ? 'In Arbeit' : 'Offen')); }
  function date(t) { return t.end.split('-').reverse().join('.'); }
  function kind(t) { return T(DV_LABEL[t.refType] || t.refType); }

  function tile(t) {
    var over = dvOverdue(t);
    var box = el('div', 'entry-tile ' + t.refType + (over ? ' is-overdue' : ''));
    box.setAttribute('role', 'button');
    box.style.setProperty('--tile-c', t.color);
    var top = el('span', 'et-top');
    top.appendChild(el('span', 'kind', kind(t)));
    if (t.prio) top.appendChild(el('span', 'et-prio', T(t.prio), 'ti-flag'));
    top.appendChild(el('span', 'et-due' + (over ? ' overdue' : ''),
      t.provisional ? T('Kein Termin') : date(t) + (over ? ' · ' + T('überfällig') : ''), 'ti-calendar'));
    box.appendChild(top);
    box.appendChild(el('span', 'et-title', t.name));
    var meta = el('span', 'et-meta');
    if (t.creator) {
      var c = el('span', '', t.creator, 'ti-user');
      c.title = T('Ersteller');
      meta.appendChild(c);
    }
    var a = t.unassigned || !t.assignee
      ? el('span', 'et-unassigned', T('Ohne Zuständigen'), 'ti-user-question')
      : el('span', '', t.assignee, 'ti-user-check');
    a.title = T('Zuständig');
    meta.appendChild(a);
    meta.appendChild(el('span', 'et-status', statusText(t)));
    box.appendChild(meta);
    return box;
  }

  function card(t) {
    var over = dvOverdue(t);
    var box = el('div', 'kvp-card wa-card' + (over ? ' overdue' : ''));
    box.setAttribute('role', 'button');
    box.style.setProperty('--tile-c', t.color);
    var head = el('div', 'rec-sub');
    var k = el('span', 'dv-kind');
    k.appendChild(document.createElement('i'));
    k.appendChild(document.createTextNode(kind(t)));
    head.appendChild(k);
    if (t.prio) head.appendChild(document.createTextNode(' · ' + T(t.prio)));
    box.appendChild(head);
    box.appendChild(el('div', 't', t.name));
    var foot = el('div', 'rec-sub', '', 'ti-user');
    foot.appendChild(t.unassigned || !t.assignee
      ? el('span', 'dv-nobody', T('Ohne Zuständigen'))
      : document.createTextNode(t.assignee));
    if (!t.provisional) {
      foot.appendChild(document.createTextNode(' · '));
      foot.appendChild(el('span', over ? 'dv-over' : '', date(t) + (over ? ' · ' + T('überfällig') : '')));
    }
    box.appendChild(foot);
    return box;
  }

  function fillTiles(target, items) {
    items.forEach(function (t) {
      var e = tile(t);
      dvRowData(e, t);
      target.appendChild(e);
    });
  }

  function fillBoard(target, items) {
    if (!items.length) return;
    COLUMNS.forEach(function (c) {
      var list = items.filter(function (t) { return column(t) === c[0]; });
      // „Analysiert“ gibt es nur bei Störungen – ohne Inhalt keine Spalte
      if (!list.length && c[0] === 'analyzing') return;
      var col = el('div', 'col');
      col.dataset.col = c[0];
      var head = el('div', 'ch', T(c[1]), c[2]);
      head.appendChild(document.createTextNode(' '));
      head.appendChild(el('b', '', String(list.length)));
      col.appendChild(head);
      list.forEach(function (t) {
        var e = card(t);
        dvRowData(e, t);
        col.appendChild(e);
      });
      if (!list.length) col.appendChild(el('div', 'rec-sub', '–'));
      target.appendChild(col);
    });
  }

  function current() {
    var wrap = document.getElementById('dash-open');
    return wrap ? wrap.dataset.view : 'table';
  }

  // render füllt die gewählte Ansicht, leert die anderen und nennt die Ansicht.
  function render(items) {
    var view = current();
    var table = document.getElementById('dash-table');
    var tiles = document.getElementById('dash-tiles');
    var board = document.getElementById('dash-board');
    if (!table || !tiles || !board) return 'table';
    table.hidden = view !== 'table';
    tiles.hidden = view !== 'tiles';
    board.hidden = view !== 'board';
    tiles.replaceChildren();
    board.replaceChildren();
    if (view === 'tiles') fillTiles(tiles, items);
    if (view === 'board') fillBoard(board, items);
    if (view !== 'table' && window.pdhRowsPrepare) {
      window.pdhRowsPrepare(view === 'tiles' ? tiles : board);
    }
    return view;
  }

  // Speichern nacheinander: sonst kann bei schnellem Umschalten die ältere Wahl zuletzt ankommen
  var saving = Promise.resolve();
  var saves = 0; // macht jeden Aufruf einmalig: gleicher Inhalt binnen 0,8 s gilt sonst als Doppelklick und entfällt
  function save(view) {
    saving = saving.then(function () {
      return fetch('/dashboard/view', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body: 'view=' + encodeURIComponent(view) + '&n=' + (++saves)
      });
    }).then(function (r) {
      if (!r.ok) console.warn('Ansicht nicht gemerkt: HTTP ' + r.status);
    }).catch(function (err) { console.warn('Ansicht nicht gemerkt', err); });
  }

  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-dv-view]');
    if (!b) return;
    var wrap = document.getElementById('dash-open');
    var view = b.dataset.dvView;
    if (!wrap || wrap.dataset.view === view) return;
    wrap.dataset.view = view;
    wrap.querySelectorAll('[data-dv-view]').forEach(function (x) {
      x.setAttribute('aria-pressed', x.dataset.dvView === view ? 'true' : 'false');
    });
    window.renderDashTable();
    save(view);
  });

  window.pdhOpenItems = { render: render };
})();

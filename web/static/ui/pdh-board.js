// Vorgänge-Board per Ziehen (Entwurf docs/superpowers/specs/2026-11-30-board-ziehen-design.md).
//
// Markup (widgets/work_board.gohtml, Vorlage "wa-board"): Wurzel [data-wa-board="<art>"]
// mit data-sortable (Adresse von Sortable), Spalten .col[data-col="<status>"] – die
// letzte data-col="done" ist „Erledigt“ –, Karten .wa-card[data-id][data-status] und
// data-move="direct" (sofort verschieben, Recht work.board_move) oder "wizard" (eigener
// Vorgang: Fertigstellen-Assistent mit Ziel). Karten ohne data-move lassen sich nicht ziehen.
// Mit dem Recht: Kästchen .wa-sel-box und die Leiste [data-wa-bulk] (Auswahl verschieben).
//
// Der Server (work_move.go) prüft Recht, Abteilung und Stand selbst:
//   POST /work/<art>/<id>/move {status}   → {success, message} oder {needWizard, target}
//   POST /work/<art>/move {status, ids}   → {moved, failed, results:[{id, ok, error}]}
(function () {
  'use strict';
  if (window.pdhBoardInit) { window.pdhBoardInit(); return; }

  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };

  function setStatus(state, msg) {
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(state, msg);
  }

  // Meldung über dem Board (zusätzlich zur Statusleiste; am Handy ist die Leiste knapp)
  function showMsg(board, cls, text, list) {
    var box = board.parentNode.querySelector('.wa-board-msg');
    if (!box) return;
    box.className = 'wa-board-msg' + (cls ? ' ' + cls : '');
    box.textContent = text || '';
    if (list && list.length) {
      var ul = document.createElement('ul');
      list.forEach(function (t) { var li = document.createElement('li'); li.textContent = t; ul.appendChild(li); });
      box.appendChild(ul);
    }
    box.hidden = !text;
  }

  function cardTitle(card) {
    var t = card.querySelector('.t');
    return t ? t.textContent.trim() : '';
  }

  function colOf(board, status) {
    return board.querySelector('.col[data-col="' + status + '"]');
  }

  function colLabel(col) { return col ? col.getAttribute('data-label') || '' : ''; }

  // Zahl im Spaltenkopf und Platzhalter „–“ nach jeder Änderung neu setzen
  function recount(board) {
    board.querySelectorAll('.col').forEach(function (col) {
      var n = col.querySelectorAll('.kvp-card').length;
      var b = col.querySelector('.wa-col-n');
      if (b) {
        var more = parseInt(b.getAttribute('data-more') || '0', 10) || 0;
        b.textContent = n + (more ? '+' + more : '');
      }
      var empty = col.querySelector('.wa-empty');
      if (empty) empty.hidden = n > 0;
    });
  }

  // Karte an das Ende der Spalte (vor Platzhalter und „… weitere“), in „Erledigt“ nach oben
  function placeIn(col, card) {
    if (!col) return;
    if (col.getAttribute('data-col') === 'done') {
      var head = col.querySelector('.ch');
      col.insertBefore(card, head ? head.nextSibling : col.firstChild);
      return;
    }
    var stop = col.querySelector('.wa-empty');
    col.insertBefore(card, stop || null);
  }

  // Erfolg: Status an der Karte; nach „Erledigt“ ist sie fertig (nicht mehr ziehbar)
  function applyMoved(board, card, status) {
    placeIn(colOf(board, status), card);
    card.setAttribute('data-status', status);
    if (status === 'done') {
      card.removeAttribute('data-move');
      card.classList.remove('wa-selected');
      var sel = card.querySelector('.wa-sel');
      if (sel) sel.remove();
      var fin = card.querySelector('.cw-finish');
      if (fin) (fin.closest('form') || fin).remove();
    }
  }

  function putBack(card) {
    var home = card.__waHome;
    if (home && home.parent) {
      home.parent.insertBefore(card, home.next && home.next.parentNode === home.parent ? home.next : home.parent.querySelector('.wa-empty'));
    }
  }

  function remember(card) {
    card.__waHome = { parent: card.parentNode, next: card.nextSibling };
  }

  // Antwort, deren Ausgang offen ist: der Server kann gespeichert haben (Text der Antwort
  // nicht lesbar, Fehler beim Auswerten). Dann gilt nur der Stand vom Server.
  function unclearResult() {
    return { success: false, unclear: true, error: T('Ergebnis unklar – der Stand wird neu geladen.') };
  }

  // Liefert immer ein Ergebnis-Objekt, nie eine abgelehnte Zusage.
  function post(url, body) {
    var p;
    try {
      p = fetch(url, {
        method: 'POST', credentials: 'same-origin', body: JSON.stringify(body),
        headers: { 'Content-Type': 'application/json', 'Accept': 'application/json', 'X-Requested-With': 'fetch' }
      });
    } catch (e) {
      return Promise.resolve({ success: false, error: T('Keine Verbindung – nicht verschoben.') });
    }
    return p.then(function (res) {
      return res.text().then(function (text) {
        var j = null;
        if (!res.redirected) { try { j = JSON.parse(text); } catch (e) { j = null; } }
        // keine JSON-Antwort (abgelaufene Anmeldung → Anmeldeseite, HTML-Fehlerseite):
        // kurze Meldung statt des ganzen Seitentextes
        if (!j || typeof j !== 'object') {
          var login = res.redirected || res.status === 401 || /<form[^>]*login|name="password"/i.test(text);
          j = { success: false, error: login ? T('Bitte neu anmelden.') : T('Nicht verschoben') + ' (HTTP ' + res.status + ')' };
        }
        if (!res.ok && j.success !== false) j.success = false;
        if (!res.ok && !j.error) j.error = 'HTTP ' + res.status;
        return j;
      }, function () {
        // Antwort kam an, ihr Text aber nicht: gespeichert oder nicht, ist offen
        return res.ok ? unclearResult() : { success: false, error: T('Nicht verschoben') + ' (HTTP ' + res.status + ')' };
      });
    }, function () {
      // Keine Antwort (Verbindung abgebrochen): Die Anfrage kann den Server erreicht und
      // gespeichert haben – bei mehreren Karten auch nur ein Teil. Karte nicht zurücklegen,
      // sondern den Stand vom Server laden. Zurückgelegt wird nur bei einer Fehlerantwort.
      return unclearResult();
    }).then(null, unclearResult);
  }

  // Ergebnis auswerten; aufgeräumt wird immer (auch wenn das Auswerten scheitert),
  // bei offenem Ausgang lädt unclear() den Stand vom Server.
  function settle(p, handle, cleanup, unclear) {
    return Promise.resolve(p).then(function (j) {
      if (!j || j.unclear) { unclear(j && j.error); return; }
      handle(j);
    }).then(null, function () { unclear(''); }).then(cleanup, cleanup);
  }

  function setup(board) {
    if (board.__waInit) return;
    board.__waInit = true;
    var kind = board.getAttribute('data-wa-board');
    var wrap = board.parentNode;
    var bulk = wrap.querySelector('[data-wa-bulk]');
    var sortables = [];
    var busy = false;
    var reloading = false; // Stand wird neu geladen – bis dahin nichts mehr verschieben

    function setBusy(on) {
      busy = on;
      var off = on || reloading;
      sortables.forEach(function (s) { s.option('disabled', off); });
      if (bulk) bulk.querySelectorAll('button,select').forEach(function (el) { el.disabled = off; });
    }

    // Ausgang offen (Antwort nicht lesbar, Fehler beim Auswerten): Die Karten zeigen
    // vielleicht nicht, was gespeichert ist – Seite mit dem Stand vom Server neu laden.
    function reloadState(text) {
      if (reloading) return;
      reloading = true;
      setBusy(busy);
      var msg = text || T('Ergebnis unklar – der Stand wird neu geladen.');
      setStatus('warn', msg);
      showMsg(board, 'err', msg);
      setTimeout(function () { location.reload(); }, 1500);
    }

    function selected() {
      return Array.prototype.slice.call(board.querySelectorAll('.wa-card.wa-selected[data-move="direct"]'));
    }

    function updateBulk() {
      if (board.__waReaderSync) board.__waReaderSync(); // Meldungen unter dem Board (setupReader)
      if (!bulk) return;
      var n = selected().length;
      bulk.hidden = n === 0;
      var lbl = bulk.querySelector('.wa-bulk-n');
      if (lbl) lbl.textContent = n + ' ' + T('ausgewählt');
    }

    function clearSel() {
      board.querySelectorAll('.wa-card.wa-selected').forEach(function (c) {
        c.classList.remove('wa-selected');
        var box = c.querySelector('.wa-sel-box');
        if (box) box.checked = false;
      });
      updateBulk();
    }

    // ein Vorgang: sofort (Recht) oder – eigener Vorgang ohne Recht – über den Assistenten
    // Ziel „Wartet“: erst Wiedervorlage erfragen; abgebrochen kommt die Karte zurück
    function withWait(status, cards, go) {
      if (status !== 'pending' || !window.pdhWait) { go(null); return; }
      setBusy(true);
      window.pdhWait.ask({}).then(function (w) {
        setBusy(false);
        if (w) { go(w); return; }
        cards.forEach(putBack);
        recount(board);
        updateBulk();
      });
    }

    function moveOne(card, status, wait) {
      var id = card.getAttribute('data-id');
      var body = { status: status };
      if (wait) { body.wait_until = wait.wait_until; body.wait_reason = wait.wait_reason; }
      setBusy(true);
      card.classList.add('wa-moving');
      setStatus('busy', T('Verschiebe …'));
      settle(post('/work/' + encodeURIComponent(kind) + '/' + encodeURIComponent(id) + '/move', body), function (j) {
        if (j.success && j.needWizard) {
          setStatus('ok', '');
          if (typeof window.pdhComplete !== 'function') {
            putBack(card); recount(board);
            showMsg(board, 'err', T('Der Assistent ist nicht geladen – bitte die Seite neu laden.'));
            return;
          }
          window.pdhComplete(kind, id, status === 'done', {
            target: j.target || status,
            wait: wait,
            onCancel: function () { putBack(card); recount(board); },
            onDone: function () { location.reload(); }
          });
          return;
        }
        if (j.success) {
          applyMoved(board, card, status);
          recount(board);
          updateBulk(); // eine ausgewählte Karte nach „Erledigt“ zählt nicht mehr mit
          var msg = j.message || T('Verschoben.');
          setStatus('ok', msg);
          showMsg(board, 'ok', msg);
          return;
        }
        putBack(card);
        recount(board);
        updateBulk();
        var err = j.error || T('Nicht verschoben');
        setStatus('error', err);
        showMsg(board, 'err', err);
      }, function () {
        card.classList.remove('wa-moving');
        setBusy(false);
      }, reloadState);
    }

    // mehrere (nur mit Recht): Ergebnis je Karte; misslungene bleiben bzw. kommen zurück
    function moveMany(cards, status, dragged, wait) {
      var ids = cards.map(function (c) { return c.getAttribute('data-id'); });
      setBusy(true);
      cards.forEach(function (c) { c.classList.add('wa-moving'); });
      setStatus('busy', T('Verschiebe …'));
      var body = { status: status, ids: ids };
      if (wait) { body.wait_until = wait.wait_until; body.wait_reason = wait.wait_reason; }
      settle(post('/work/' + encodeURIComponent(kind) + '/move', body), function (j) {
        var byID = {};
        (j.results || []).forEach(function (r) { byID[r.id] = r; });
        var fails = [];
        cards.forEach(function (c) {
          var r = byID[c.getAttribute('data-id')];
          if (r && r.ok) {
            applyMoved(board, c, status);
            c.classList.remove('wa-selected');
            var box = c.querySelector('.wa-sel-box');
            if (box) box.checked = false;
          } else {
            if (c === dragged) putBack(c);
            fails.push(cardTitle(c) + ': ' + ((r && r.error) || j.error || T('Nicht verschoben')));
          }
        });
        recount(board);
        updateBulk();
        var msg = j.message || (j.error || '');
        if (fails.length) {
          setStatus(j.moved ? 'warn' : 'error', msg || T('Nicht verschoben'));
          showMsg(board, 'err', msg || T('Nicht verschoben'), fails);
        } else {
          setStatus('ok', msg);
          showMsg(board, 'ok', msg);
        }
      }, function () {
        cards.forEach(function (c) { c.classList.remove('wa-moving'); });
        setBusy(false);
      }, reloadState);
    }

    function onEnd(evt) {
      var card = evt.item;
      if (evt.from === evt.to) return; // innerhalb der Spalte gibt es keine Reihenfolge
      var status = evt.to.getAttribute('data-col');
      if (!status || busy || reloading) { putBack(card); recount(board); return; }
      recount(board);
      showMsg(board, '', '');
      var sel = selected();
      if (card.classList.contains('wa-selected') && sel.length > 1) {
        // alle ausgewählten mitnehmen
        sel.forEach(function (c) { if (c !== card) remember(c); });
        withWait(status, sel, function (w) { moveMany(sel, status, card, w); });
        return;
      }
      withWait(status, [card], function (w) { moveOne(card, status, w); });
    }

    function start() {
      board.querySelectorAll('.col[data-col]').forEach(function (col) {
        var done = col.getAttribute('data-col') === 'done';
        sortables.push(window.Sortable.create(col, {
          group: { name: 'wa-' + kind, pull: !done, put: true },
          draggable: '.wa-card[data-move]',
          filter: 'button, input, label, select, form',
          preventOnFilter: false,
          sort: false,
          delay: 200,
          delayOnTouchOnly: true,
          touchStartThreshold: 6,
          animation: 150,
          ghostClass: 'wa-ghost',
          onStart: function (evt) { remember(evt.item); },
          onEnd: onEnd
        }));
      });
    }

    // Kästchen und Leiste (auch ohne Maus bedienbar)
    board.addEventListener('change', function (e) {
      var box = e.target.closest ? e.target.closest('.wa-sel-box') : null;
      if (!box) return;
      var card = box.closest('.wa-card');
      if (card) card.classList.toggle('wa-selected', box.checked);
      updateBulk();
    });
    if (bulk) {
      var go = bulk.querySelector('.wa-bulk-go');
      var to = bulk.querySelector('.wa-bulk-to');
      var clr = bulk.querySelector('.wa-bulk-clear');
      if (go) go.addEventListener('click', function () {
        var status = to ? to.value : '';
        if (!status) { showMsg(board, 'err', T('Bitte ein Ziel wählen.')); if (to) to.focus(); return; }
        var sel = selected();
        if (!sel.length || busy || reloading) return;
        showMsg(board, '', '');
        sel.forEach(remember);
        withWait(status, sel, function (w) { moveMany(sel, status, null, w); });
      });
      if (clr) clr.addEventListener('click', clearSel);
    }
    board.__waBulkSync = updateBulk;
    updateBulk();
    window.pdhLoadSortable(board.getAttribute('data-sortable'), start);
  }

  // Lesebereich unter dem Board (Plan 2026-12-08-vorgang-lesebereich, Aufgabe 6): Klick auf eine
  // Karte zeigt die Meldungen des Vorgangs (pdh-feed.js, nur im neuen Rahmen geladen – sonst bleibt
  // alles wie es war). Eine gewählte Karte (Kästchen) hat Vorrang vor der angeklickten; mehrere
  // gewählte zeigen nur die Zahl. Strg/Umschalt/Mitte und Doppelklick öffnen die Detailseite.
  function setupReader(board) {
    if (board.__waReader || !window.pdhFeed) return;
    board.__waReader = true;
    var wrap = board.parentNode;
    var box = document.createElement('section');
    box.className = 'wa-board-reader';
    box.setAttribute('aria-live', 'polite');
    box.setAttribute('aria-label', T('Meldungen des Vorgangs'));
    box.hidden = true;
    var bar = document.createElement('div');
    bar.className = 'wa-board-reader-bar';
    var info = document.createElement('b');
    info.className = 'wa-board-reader-n';
    var open = document.createElement('a');
    open.className = 'btn btn-small wa-board-reader-open';
    open.textContent = T('Öffnen');
    var shut = document.createElement('button');
    shut.type = 'button';
    shut.className = 'btn btn-small wa-board-reader-close';
    shut.textContent = T('Schließen');
    var host = document.createElement('div');
    host.setAttribute('data-feed-host', '');
    bar.appendChild(info); bar.appendChild(open); bar.appendChild(shut);
    box.appendChild(bar); box.appendChild(host);
    wrap.appendChild(box);
    var shown = ''; // Vorgang, dessen Meldungen im Wirt stehen

    function cards(sel) { return Array.prototype.slice.call(board.querySelectorAll(sel)); }
    // Meldungen gibt es nur für Störung, Ticket, Aufgabe und Wartung mit echter Kennung; Rüstzeiten und
    // anstehende Wartungen (noch kein Auftrag) navigieren wie gewohnt
    function readable(card) {
      return /^(fault|ticket|task|maintenance)$/.test(card.getAttribute('data-kind') || '') && /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(card.getAttribute('data-id') || '');
    }
    function hide() {
      shown = '';
      window.pdhFeed.close(host);
      box.hidden = true;
    }
    function sync() {
      var all = cards('.wa-card.wa-selected'); // Anzahl aus der ganzen Auswahl, auch nicht lesbare Karten
      var sel = all.filter(readable);
      if (all.length > 1) {
        shown = '';
        window.pdhFeed.close(host);
        info.textContent = all.length + ' ' + T('Vorgänge gewählt');
        open.hidden = true;
        box.hidden = false;
        return;
      }
      var card = sel[0] || cards('.wa-card.wa-reading').filter(readable)[0];
      if (!card) { hide(); return; }
      var id = card.getAttribute('data-id');
      var link = card.querySelector('.wa-card-link');
      var title = card.querySelector('.t');
      info.textContent = title ? title.textContent.trim() : '';
      open.hidden = !link;
      if (link) open.setAttribute('href', link.getAttribute('href'));
      box.hidden = false;
      if (shown === id) return;
      shown = id;
      window.pdhFeed.open(host, card.getAttribute('data-kind'), id, { layout: 'row' }); // Infos | Meldungen, Reiter, Aktionen wie in der aufgeklappten Zeile
    }
    board.__waReaderSync = sync;

    board.addEventListener('click', function (e) {
      var t = e.target;
      if (!t || !t.closest) return;
      if (t.closest('button, input, label, select, form, .wa-sel')) return;
      var card = t.closest('.wa-card');
      if (!card || !readable(card)) return; // nicht lesbar: normal navigieren
      var link = t.closest('a');
      if (link && (e.ctrlKey || e.metaKey || e.shiftKey || (e.button || 0) !== 0)) return; // neuer Reiter wie gewohnt
      if (link && !link.classList.contains('wa-card-link')) return;
      if (link && e.preventDefault) e.preventDefault();
      cards('.wa-card.wa-reading').forEach(function (c) { if (c !== card) c.classList.remove('wa-reading'); });
      card.classList.add('wa-reading');
      sync();
    });
    board.addEventListener('dblclick', function (e) {
      var card = e.target && e.target.closest ? e.target.closest('.wa-card') : null;
      var link = card ? card.querySelector('.wa-card-link') : null;
      if (link && link.getAttribute('href')) location.href = link.getAttribute('href');
    });
    shut.addEventListener('click', function () {
      cards('.wa-card.wa-reading').forEach(function (c) { c.classList.remove('wa-reading'); });
      cards('.wa-card.wa-selected').forEach(function (c) {
        c.classList.remove('wa-selected');
        var cb = c.querySelector('.wa-sel-box');
        if (cb) cb.checked = false;
      });
      if (board.__waBulkSync) board.__waBulkSync(); else hide();
      hide();
    });
  }

  window.pdhBoardInit = function () {
    document.querySelectorAll('[data-wa-board]').forEach(setup);
    document.querySelectorAll('.wa-board').forEach(setupReader);
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', window.pdhBoardInit);
  else window.pdhBoardInit();
  document.addEventListener('htmx:afterSettle', window.pdhBoardInit);
})();

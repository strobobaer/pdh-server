/* Chat: Nachrichten archivieren, Archiv ansehen, wiederherstellen, endgültig löschen (0.82.338).
   Rechtsklick (Touch: langes Drücken, Tastatur: Kontexttaste bzw. Umschalt+F10) auf den Titel eines
   Chats öffnet das Menü. Archivieren und Löschen betreffen nur die eigene Sicht; endgültig gelöscht
   werden kann nur, was im Archiv liegt – das erzwingt auch der Server.
   Keine Vorlagen-Syntax: Texte über pdhT (Eintrag im Datenblock pdh-boot). */
(function () {
  'use strict';
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var F = function (s) { var a = Array.prototype.slice.call(arguments, 1); var i = 0; return T(s).replace(/%s/g, function () { return a[i++]; }); };

  /* core: Zugriff auf die Seite (chat.gohtml): S, api, toast, esc, userName, fmtDay, fmtTime, renderBody,
     fileHtml, open, renderList, renderMessages, loadMessages, convName, $ */
  window.PdhChatArchive = function (core) {
    var S = core.S, esc = core.esc, $ = core.$;
    var menuEl = null, menuReturn = null, pressTimer = null;
    var view = { conv: null, msgs: [], count: 0, more: false, picked: {} };

    function base(id) { return '/chat/api/conversations/' + id; }
    function convOf(id) { return S.convs[id]; }

    // ── Menü ──
    function closeMenu() {
      if (menuEl) { menuEl.remove(); menuEl = null; }
      if (menuReturn && menuReturn.focus && document.contains(menuReturn)) menuReturn.focus();
      menuReturn = null;
    }
    function item(icon, label, fn, cls) {
      var b = document.createElement('button');
      b.type = 'button'; b.setAttribute('role', 'menuitem');
      if (cls) b.className = cls;
      b.innerHTML = '<i class="ti ' + icon + '"></i><span>' + esc(label) + '</span>';
      b.addEventListener('click', function () { closeMenu(); fn(); });
      return b;
    }
    function menu(convId, x, y, returnTo) {
      closeMenu();
      if (!convOf(convId)) return;
      menuReturn = returnTo || null;
      var m = document.createElement('div');
      m.className = 'chat-ctx'; m.setAttribute('role', 'menu'); m.setAttribute('aria-label', T('Chat-Nachrichten'));
      m.appendChild(item('ti-archive', T('Nachrichten archivieren …'), function () { archiveAll(convId); }));
      m.appendChild(item('ti-archive-off', T('Archiv ansehen'), function () { openView(convId); }));
      m.appendChild(document.createElement('hr'));
      m.appendChild(item('ti-trash', T('Archiv leeren …'), function () { emptyArchive(convId); }, 'danger'));
      document.body.appendChild(m);
      var r = m.getBoundingClientRect();
      m.style.left = Math.max(4, Math.min(x, window.innerWidth - r.width - 4)) + 'px';
      m.style.top = Math.max(4, Math.min(y, window.innerHeight - r.height - 4)) + 'px';
      m.querySelector('button').focus();
      m.addEventListener('keydown', function (e) {
        var bs = Array.prototype.slice.call(m.querySelectorAll('button')), i = bs.indexOf(document.activeElement);
        if (e.key === 'Escape') { e.preventDefault(); closeMenu(); }
        else if (e.key === 'ArrowDown') { e.preventDefault(); bs[(i + 1) % bs.length].focus(); }
        else if (e.key === 'ArrowUp') { e.preventDefault(); bs[(i - 1 + bs.length) % bs.length].focus(); }
        else if (e.key === 'Tab') { e.preventDefault(); closeMenu(); }
      });
      menuEl = m;
    }
    function convFrom(el) {
      var it = el && el.closest ? el.closest('[data-conv]') : null;
      if (it) return it.getAttribute('data-conv');
      if (el && el.closest && el.closest('.chat-head')) return S.current;
      return null;
    }
    function anchorOf(el) { var r = el.getBoundingClientRect(); return { x: r.left + 12, y: r.bottom }; }

    function bindMenus() {
      document.addEventListener('contextmenu', function (e) {
        var id = convFrom(e.target);
        if (!id || !(e.target.closest('#chat-list') || e.target.closest('.chat-head'))) return;
        e.preventDefault();
        var anchor = (e.clientX === 0 && e.clientY === 0) ? anchorOf(e.target.closest('[data-conv],.chat-head')) : { x: e.clientX, y: e.clientY };
        menu(id, anchor.x, anchor.y, e.target.closest('[data-conv],.chat-head'));
      });
      // Touch: langes Drücken
      document.addEventListener('touchstart', function (e) {
        var t = e.touches[0], id = convFrom(e.target);
        if (!id || !(e.target.closest('#chat-list') || e.target.closest('.chat-head .t'))) return;
        var host = e.target.closest('[data-conv],.chat-head');
        clearTimeout(pressTimer);
        pressTimer = setTimeout(function () { menu(id, t.clientX, t.clientY, host); }, 600);
      }, { passive: true });
      ['touchend', 'touchmove', 'touchcancel'].forEach(function (n) { document.addEventListener(n, function () { clearTimeout(pressTimer); }, { passive: true }); });
      document.addEventListener('mousedown', function (e) { if (menuEl && !menuEl.contains(e.target)) closeMenu(); });
      window.addEventListener('blur', closeMenu);
      window.addEventListener('resize', closeMenu);
      var btn = $('btn-archmenu');
      if (btn) btn.addEventListener('click', function (e) {
        e.stopPropagation();
        if (!S.current) return;
        var p = anchorOf(btn); menu(S.current, p.x - 160, p.y + 4, btn);
      });
    }

    // ── Aktionen ──
    async function archiveAll(id) {
      var c = convOf(id); if (!c) return;
      if (!(await pdhConfirm(F('Alle Nachrichten in „%s“ ins Archiv verschieben? Nur bei dir verschwinden sie aus dem Verlauf, für die anderen ändert sich nichts. Aus dem Archiv kannst du sie wiederherstellen.', core.convName(c))))) return;
      try {
        var total = 0, d;
        do { d = await core.api('POST', base(id) + '/archive-messages'); total += d.archived; } while (d.remaining && d.archived > 0);
        core.toast(F('%s Nachrichten archiviert.', total));
        await refreshConv(id);
      } catch (e) { core.toast(e.message, true); }
    }
    async function refreshConv(id) {
      delete S.msgs[id];
      if (view.conv === id) { await loadView(false); render(); }
      if (S.current === id && view.conv !== id) { await core.loadMessages(id); core.renderMessages(true); }
      try { await core.reload(); } catch (e) { /* Liste lädt beim nächsten Ereignis */ }
    }
    async function emptyArchive(id) {
      var c = convOf(id); if (!c) return;
      try {
        var d = await core.api('GET', base(id) + '/archive');
        if (!d.count) { core.toast(T('Das Archiv ist leer.')); return; }
        if (!(await pdhConfirm(F('%s archivierte Nachrichten in „%s“ endgültig löschen? Das kann nicht rückgängig gemacht werden.', d.count, core.convName(c))))) return;
        var left = d.count, res;
        do {
          res = await core.api('POST', base(id) + '/purge-archive', { all: true, expect: left > 5000 ? undefined : left });
          left = res.remaining;
        } while (res.remaining > 0 && res.purged > 0);
        core.toast(T('Archiv geleert.'));
        await refreshConv(id);
      } catch (e) { core.toast(e.message, true); }
    }

    // ── Ansicht „Archiv“ ──
    async function openView(id) {
      if (!convOf(id)) return;
      if (S.current !== id) await core.open(id);
      view = { conv: id, msgs: [], count: 0, more: false, picked: {} };
      S.archiveView = id;
      $('chat-conv').classList.add('arch-mode');
      var comp = document.querySelector('#chat-conv .composer'); if (comp) comp.style.display = 'none';
      try { await loadView(false); } catch (e) { core.toast(e.message, true); }
      render();
    }
    function leaveView() {
      if (!S.archiveView) return;
      S.archiveView = null; view = { conv: null, msgs: [], count: 0, more: false, picked: {} };
      var comp = document.querySelector('#chat-conv .composer'); if (comp) comp.style.display = '';
      $('chat-conv').classList.remove('arch-mode');
    }
    async function loadView(older) {
      var before = older && view.msgs.length ? '?before=' + encodeURIComponent(view.msgs[0].created_at) : '';
      var d = await core.api('GET', base(view.conv) + '/archive' + before);
      var known = {}; view.msgs.forEach(function (m) { known[m.id] = true; });
      var inc = d.messages.filter(function (m) { return !known[m.id]; });
      view.msgs = older ? inc.concat(view.msgs) : inc;
      view.more = d.has_more; view.count = d.count;
      Object.keys(view.picked).forEach(function (k) { if (!view.msgs.some(function (m) { return m.id === k; })) delete view.picked[k]; });
    }
    function pickedIDs() { return Object.keys(view.picked).filter(function (k) { return view.picked[k]; }); }
    function render() {
      if (!S.archiveView || S.archiveView !== S.current) return;
      var box = $('chat-msgs'); if (!box) return;
      var c = convOf(view.conv), n = pickedIDs().length;
      var h = '<div class="chat-arch-bar" role="toolbar" aria-label="' + esc(T('Archiv')) + '">' +
        '<b class="grow">' + esc(F('Archiv von „%s“ – %s Nachrichten', c ? core.convName(c) : '', view.count)) + '</b>' +
        '<button class="btn btn-small" data-arch="all"><i class="ti ti-checks"></i> ' + esc(T('Alle auswählen')) + '</button>' +
        '<button class="btn btn-small" data-arch="restore"' + (n ? '' : ' disabled') + '><i class="ti ti-arrow-back-up"></i> ' + esc(T('Wiederherstellen')) + '</button>' +
        '<button class="btn btn-small" data-arch="purge"' + (n ? '' : ' disabled') + '><i class="ti ti-trash"></i> ' + esc(T('Ausgewählte löschen')) + '</button>' +
        '<button class="btn btn-small" data-arch="empty"' + (view.count ? '' : ' disabled') + '><i class="ti ti-trash-x"></i> ' + esc(T('Archiv leeren')) + '</button>' +
        '<button class="btn btn-small btn-primary" data-arch="back"><i class="ti ti-arrow-left"></i> ' + esc(T('Zurück zum Chat')) + '</button></div>';
      h += '<div class="chat-arch-list">';
      if (view.more) h += '<button class="btn btn-small chat-arch-more" data-arch="older">' + esc(T('Ältere Nachrichten laden')) + '</button>';
      view.msgs.forEach(function (m) {
        var body = m.deleted ? esc(T('Diese Nachricht wurde gelöscht.')) : core.renderBody(m);
        var files = (m.files || []).map(core.fileHtml).join('');
        h += '<label class="chat-arch-row"><input type="checkbox" data-arch-id="' + esc(m.id) + '"' + (view.picked[m.id] ? ' checked' : '') + '>' +
          '<div class="b"><div class="who">' + esc(m.kind === 'system' ? T('System') : core.userName(m.user_id)) + ' · ' + esc(core.fmtDay(m.created_at)) + ' ' + esc(core.fmtTime(m.created_at)) + '</div>' +
          '<div>' + body + '</div>' + (files ? '<div>' + files + '</div>' : '') + '</div></label>';
      });
      if (!view.msgs.length) h += '<div class="chat-arch-empty"><i class="ti ti-archive-off"></i> ' + esc(T('Das Archiv ist leer.')) + '</div>';
      box.innerHTML = h + '</div>';
    }
    async function onViewClick(e) {
      var b = e.target.closest ? e.target.closest('[data-arch]') : null;
      if (!b || !S.archiveView || b.disabled) return;
      var id = view.conv, act = b.getAttribute('data-arch');
      try {
        if (act === 'back') { var cid = view.conv; leaveView(); delete S.msgs[cid]; await core.open(cid); }
        else if (act === 'older') { await loadView(true); render(); }
        else if (act === 'all') { view.msgs.forEach(function (m) { view.picked[m.id] = true; }); render(); }
        else if (act === 'restore') {
          var d = await core.api('POST', base(id) + '/restore-messages', { ids: pickedIDs() });
          core.toast(F('%s Nachrichten wiederhergestellt.', d.restored)); view.picked = {}; await refreshConv(id);
        } else if (act === 'purge') {
          var ids = pickedIDs();
          if (!ids.length || !(await pdhConfirm(F('%s ausgewählte Nachrichten endgültig löschen? Das kann nicht rückgängig gemacht werden.', ids.length)))) return;
          await core.api('POST', base(id) + '/purge-archive', { ids: ids });
          core.toast(T('Nachrichten gelöscht.')); view.picked = {}; await refreshConv(id);
        } else if (act === 'empty') { await emptyArchive(id); }
      } catch (err) { core.toast(err.message, true); }
    }
    function onViewChange(e) {
      var id = e.target && e.target.getAttribute ? e.target.getAttribute('data-arch-id') : null;
      if (!id) return;
      view.picked[id] = e.target.checked; render();
    }

    // Ereignis „archive“ vom Server (eigene Fenster): Verlauf neu laden
    async function onEvent(d) {
      if (!d || !convOf(d.conversation_id)) return;
      delete S.msgs[d.conversation_id];
      if (view.conv === d.conversation_id) { try { await loadView(false); render(); } catch (e) { /* weiter */ } }
      else if (S.current === d.conversation_id) { try { await core.loadMessages(d.conversation_id); core.renderMessages(true); } catch (e) { /* weiter */ } }
      try { await core.reload(); } catch (e) { /* weiter */ }
    }

    var msgs = $('chat-msgs');
    if (msgs) { msgs.addEventListener('click', onViewClick); msgs.addEventListener('change', onViewChange); }
    bindMenus();
    // Menüband (neuer Rahmen): Aktion „chat-arch“ mit Argument archive | view | empty
    function action(arg) {
      if (!S.current) { core.toast(T('Erst einen Chat öffnen.'), true); return; }
      if (arg === 'archive') archiveAll(S.current);
      else if (arg === 'view') openView(S.current);
      else if (arg === 'empty') emptyArchive(S.current);
    }
    return { menu: menu, openView: openView, leave: leaveView, render: render, onEvent: onEvent, action: action };
  };
})();

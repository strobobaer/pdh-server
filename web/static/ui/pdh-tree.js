// Baum links auf den Vorgangsseiten (0.82.98, widgets/work_tree.gohtml, worktree.css):
// Tastatur wie im Explorer, Auf-/Zuklappen (immer nur ein Ast offen), Breite per
// Griff und Einklappen am Tablet (localStorage), Filter beim Tippen, Ansicht-Auswahl und
// die Auswahl „Reiter“ unter dem Detailkopf. Keine Vorlagen-Syntax; Texte über pdhT.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var wt = document.querySelector('.wt');
  if (!wt) return;
  var aside = wt.querySelector('.wt-tree');
  var tree = wt.querySelector('.wt-root');
  var kind = (wt.getAttribute('data-wt-kind') || 'x').replace(/[^a-z0-9_-]/gi, '');
  var KEY_AT = 'pdh_wt_' + kind + '_at'; // Ort des zuletzt angeklickten Blatts (Teil an mehreren Orten)
  var KEY_SCROLL = 'pdh_wt_' + kind + '_scroll';
  var MIN_W = 240, MAX_W = 480;

  // Speicher: in privaten Fenstern oder bei gesperrten Daten wirft schon der Zugriff
  function session() { try { return window.sessionStorage; } catch (e) { return null; } }
  function local() { try { return window.localStorage; } catch (e) { return null; } }
  function get(st, k) { try { return st ? st.getItem(k) : null; } catch (e) { return null; } }
  function put(st, k, v) {
    try { if (!st) return; if (v === null) st.removeItem(k); else st.setItem(k, String(v)); } catch (e) { /* nur Komfort */ }
  }
  function ownPath(u) { return typeof u === 'string' && u.charAt(0) === '/' && u.charAt(1) !== '/' && u.charAt(1) !== '\\'; }
  function go(href) {
    var to = function () { location.href = href; };
    if (window.pdhEdit && typeof window.pdhEdit.guard === 'function') window.pdhEdit.guard(to); else to(); // offene Bearbeitung: erst nachfragen
  }
  var arr = function (l) { return Array.prototype.slice.call(l || []); };

  // ── Baum ────────────────────────────────────────────────
  function items() { return tree ? arr(tree.querySelectorAll('[role="treeitem"]')) : []; }
  function group(li) { return li.querySelector(':scope > [role="group"]'); }
  function parentItem(li) {
    var g = li.parentElement;
    return g && g !== tree ? g.closest('[role="treeitem"]') : null;
  }
  function expandable(li) { return li.hasAttribute('aria-expanded'); }
  function isOpen(li) { return li.getAttribute('aria-expanded') === 'true'; }
  function filtering() { return tree.classList.contains('wt-filtering'); }
  function visible(li) {
    if (li.hidden) return false;
    for (var p = parentItem(li); p; p = parentItem(p)) {
      if (p.hidden || (!filtering() && expandable(p) && !isOpen(p))) return false;
    }
    return true;
  }
  function visItems() { return items().filter(visible); }
  function link(li) { return li.querySelector(':scope > a.wt-row, :scope > .wt-row a'); }

  // Nur ein Ast offen (Entwurf 2026-12-24, Teil 0): offen sind höchstens ein Knoten und seine
  // Eltern. Beim Laden gilt das für den gewählten Eintrag, ohne Auswahl sind nur die
  // Hauptgruppen zu sehen; gemerkt werden offene Knoten nicht.
  var picked = null; // beim Suchen selbst geöffnet: gilt, wenn das Feld wieder leer ist
  function openOnly(li) {
    var path = [];
    for (var p = li; p; p = parentItem(p)) path.push(p);
    items().forEach(function (x) { if (expandable(x)) x.setAttribute('aria-expanded', path.indexOf(x) >= 0 ? 'true' : 'false'); });
  }
  // Suchtreffer werden gezeigt (Filter im Baum oder Suche vom Server): dann schließt nichts von selbst.
  function searching() { return filtering() || !!tree.querySelector('[data-wt-was]'); }
  function showAll(li) {
    if (!li.hasAttribute('data-wt-was')) li.setAttribute('data-wt-was', li.getAttribute('aria-expanded'));
    li.setAttribute('aria-expanded', 'true');
  }
  function setOpen(li, open) {
    if (!li || !expandable(li)) return;
    if (searching()) {
      li.setAttribute('aria-expanded', open ? 'true' : 'false');
      picked = open ? li : null;
    } else if (open) {
      openOnly(li);
    } else {
      [li].concat(arr(li.querySelectorAll('[role="treeitem"][aria-expanded]'))).forEach(function (x) { x.setAttribute('aria-expanded', 'false'); });
    }
    // oberhalb zugeklappt: die Zeile im Blick halten
    var row = open && li.querySelector(':scope > .wt-row');
    if (row && row.scrollIntoView) { try { row.scrollIntoView({ block: 'nearest' }); } catch (e) { /* nur Komfort */ } }
  }
  // Alle Knoten zuklappen („Alle zuklappen“ im Kopf); der Fokus bleibt im Baum.
  function collapseAll() {
    if (!tree) return;
    items().forEach(function (li) { if (expandable(li)) li.setAttribute('aria-expanded', 'false'); });
    var cur = tree.querySelector('[role="treeitem"][tabindex="0"]') || selected();
    while (cur && !visible(cur)) cur = parentItem(cur);
    setCurrent(cur || visItems()[0], true);
  }
  function setCurrent(li, focus) {
    items().forEach(function (x) { x.tabIndex = -1; });
    if (!li) return;
    li.tabIndex = 0;
    if (focus) { try { li.focus({ preventScroll: false }); } catch (e) { li.focus(); } }
  }
  function selected() {
    if (!tree) return null;
    var sel = arr(tree.querySelectorAll('[role="treeitem"][aria-selected="true"]'));
    var leaves = sel.filter(function (li) { return li.classList.contains('wt-leaf'); });
    var at = get(session(), KEY_AT);
    var last = leaves.filter(function (li) { var p = parentItem(li); return p && p.getAttribute('data-wt-node') === at; })[0];
    return last || leaves[0] || sel[sel.length - 1] || null; // sonst das tiefste gewählte
  }
  function rememberAt(li) {
    var p = li && li.classList.contains('wt-leaf') && parentItem(li);
    if (p) put(session(), KEY_AT, p.getAttribute('data-wt-node'));
  }
  // Weg zu einem Eintrag öffnen (Auswahl in der Liste, nach dem Verschieben)
  function reveal(li) {
    if (searching()) { picked = expandable(li) ? li : parentItem(li); return; }
    openOnly(li);
    var cur = tree.querySelector('[role="treeitem"][tabindex="0"]');
    if (!cur || !visible(cur)) setCurrent(li, false);
  }
  window.pdhTreeReveal = function (li) { if (tree && li && tree.contains(li)) reveal(li); };

  // Handy: Die Liste zu „Alle …“ steht schon hinter dem Baum. Der Eintrag zeigt sie, statt dieselbe Seite neu zu laden
  // (dann stünde wieder der Baum da). Führt er auf eine andere Adresse, zeigt die nächste Seite gleich die Liste.
  var KEY_LIST = 'pdh_wt_list', PHONE = '(max-width:760px)';
  function phone() { return !!(window.matchMedia && window.matchMedia(PHONE).matches); }
  function listShown() { return wt.getAttribute('data-wt-view') !== 'tree'; }
  function showList(on) {
    wt.setAttribute('data-wt-view', on ? 'list' : 'tree');
    var main = wt.querySelector('.wt-main'), back = main && main.querySelector('.wt-back');
    if (on && main && !back) {
      back = document.createElement('a');
      back.className = 'wt-back'; back.href = '#';
      var i = document.createElement('i'); i.className = 'ti ti-chevron-left'; i.setAttribute('aria-hidden', 'true');
      back.appendChild(i); back.appendChild(document.createTextNode(' ' + T('Zurück')));
      back.addEventListener('click', function (e) { e.preventDefault(); showList(false); setCurrent(tree.querySelector('.wt-all'), true); });
      main.insertBefore(back, main.firstChild);
    }
    if (on) { window.scrollTo(0, 0); if (back) back.focus({ preventScroll: true }); }
  }
  function plain(href) { // Adresse ohne die Angaben, die nur die Ansicht wählen
    var u = new URL(href, location.href);
    ['baum', 'liste'].forEach(function (k) { u.searchParams.delete(k); });
    u.searchParams.sort();
    return u.pathname + '?' + u.searchParams.toString();
  }
  function toList(li, e) {
    var a = link(li);
    if (!a || !phone() || listShown() || e.ctrlKey || e.metaKey || e.shiftKey) return false;
    if (plain(a.href) !== plain(location.href)) { put(session(), KEY_LIST, new URL(a.href, location.href).pathname); return false; }
    e.preventDefault();
    showList(true);
    return true;
  }
  if (tree) {
    var want = get(session(), KEY_LIST);
    put(session(), KEY_LIST, null);
    if (want === location.pathname && phone() && !listShown()) showList(true);
  }

  if (tree) {
    // Zustand anwenden: nur der Weg zum gewählten Eintrag ist offen
    var act = selected();
    openOnly(act);
    setCurrent(act || visItems()[0], false);

    tree.addEventListener('keydown', function (e) {
      var li = e.target.closest('[role="treeitem"]');
      if (!li || !tree.contains(li) || e.altKey || e.ctrlKey || e.metaKey) return;
      var vis = visItems(), i = vis.indexOf(li), n = null;
      switch (e.key) {
        case 'ArrowDown': n = vis[i + 1]; break;
        case 'ArrowUp': n = vis[i - 1]; break;
        case 'Home': n = vis[0]; break;
        case 'End': n = vis[vis.length - 1]; break;
        case 'ArrowRight':
          if (expandable(li) && !isOpen(li)) setOpen(li, true);
          else if (expandable(li)) {
            var g = group(li);
            n = g ? arr(g.children).filter(function (c) { return c.getAttribute('role') === 'treeitem' && !c.hidden; })[0] : null;
          }
          break;
        case 'ArrowLeft':
          if (expandable(li) && isOpen(li) && !filtering()) setOpen(li, false);
          else n = parentItem(li);
          break;
        case 'Enter': case ' ':
          var a = link(li);
          if (a && a.getAttribute('href')) {
            e.preventDefault();
            rememberAt(li);
            var lr = li.classList.contains('wt-leaf') && typeof window.pdhWorkOpenRow === 'function' && window.pdhWorkOpenRow(li.getAttribute('data-wt-leaf'));
            if (!lr) { setOpen(li, true); go(a.getAttribute('href')); } // Vorgang in der Liste: dort aufgeklappt
          }
          return;
        default: return;
      }
      e.preventDefault();
      if (n) setCurrent(n, true);
    });

    tree.addEventListener('click', function (e) {
      var li = e.target.closest('[role="treeitem"]');
      if (!li || !tree.contains(li)) return;
      var tw = e.target.closest('[data-wt-toggle]');
      if (tw) { e.preventDefault(); setOpen(li, !isOpen(li)); setCurrent(li, false); return; }
      setCurrent(li, false);
      if (li.classList.contains('wt-all') && toList(li, e)) return;
      if (e.target.closest('a[href]')) rememberAt(li);
      if (e.target.closest('a[href]') && expandable(li)) setOpen(li, true); // Knoten öffnen: aufklappen, Mitte zeigt seine Liste
    });

    // Scrollstelle je Art; danach den gewählten Eintrag in den sichtbaren Bereich holen
    if (aside) {
      var top = parseInt(get(session(), KEY_SCROLL), 10);
      if (top > 0) aside.scrollTop = top;
      if (act && act.scrollIntoView) {
        var r = act.getBoundingClientRect(), b = aside.getBoundingClientRect();
        if (r.top < b.top + 80 || r.bottom > b.bottom) { try { act.scrollIntoView({ block: 'nearest' }); } catch (e) { act.scrollIntoView(false); } }
      }
      var tick = 0;
      aside.addEventListener('scroll', function () {
        if (tick) return;
        tick = window.setTimeout(function () { tick = 0; put(session(), KEY_SCROLL, aside.scrollTop); }, 150);
      }, { passive: true });
      window.addEventListener('pagehide', function () { put(session(), KEY_SCROLL, aside.scrollTop); });
    }
  }

  arr(wt.querySelectorAll('[data-wt-expand]')).forEach(function (b) {
    b.addEventListener('click', collapseAll);
  });

  // ── Ansicht-Auswahl und Filter beim Tippen ──────────────
  var chip = wt.querySelector('[data-wt-chip]');
  if (chip) chip.addEventListener('change', function () { if (ownPath(chip.value)) go(chip.value); });

  var filt = wt.querySelector('[data-wt-filter]');
  // data-wt-filter="nodes" (Lagerorte): nach Knotennamen filtern – ein Knoten bleibt, wenn er
  // selbst oder ein Nachfahre passt; Enter schickt dann nichts ab (alles steht schon im Baum).
  var byNodes = !!filt && filt.getAttribute('data-wt-filter') === 'nodes';
  // data-wt-filter="local" (Einstellungen): filtert nur im Baum, Enter schickt ebenfalls nichts ab.
  var localOnly = byNodes || (!!filt && filt.getAttribute('data-wt-filter') === 'local');
  function ownName(li) {
    var n = li.querySelector(':scope > .wt-row .wt-name');
    return n ? n.textContent : '';
  }
  function norm(s) {
    s = String(s || '').toLowerCase();
    try { s = s.normalize('NFD').replace(/[̀-ͯ]/g, ''); } catch (e) { /* alte Browser */ }
    return s.replace(/\s+/g, ' ').trim();
  }
  function applyFilter() {
    if (!tree || !filt) return;
    var q = norm(filt.value);
    tree.classList.toggle('wt-filtering', !!q);
    arr(tree.querySelectorAll('.wt-leaf')).forEach(function (li) { li.hidden = !!q && norm(li.textContent).indexOf(q) < 0; });
    arr(tree.querySelectorAll('.wt-more')).forEach(function (li) { li.hidden = !!q; });
    // Knoten von unten nach oben: ohne passendes Blatt im Teilbaum ausblenden (nur Anzeige);
    // nach Knotennamen: sichtbar, wenn der Name passt oder ein Unterknoten bzw. Blatt sichtbar ist
    arr(tree.querySelectorAll('.wt-node')).reverse().forEach(function (li) {
      if (byNodes) li.hidden = !!q && norm(ownName(li)).indexOf(q) < 0 && !li.querySelector('.wt-node:not([hidden]), .wt-leaf:not([hidden])');
      else li.hidden = !!q && !li.querySelector('.wt-leaf:not([hidden])');
    });
    // Beim Filtern sind sichtbare Zweige offen – auch für den Screenreader (aria-expanded);
    // ohne Filter kommt der vorige Zustand zurück (data-wt-was) bzw. der Weg zum selbst Geöffneten.
    arr(tree.querySelectorAll('.wt-node')).forEach(function (li) {
      if (!expandable(li)) return;
      if (q && !li.hidden) {
        showAll(li);
      } else if (!q && li.hasAttribute('data-wt-was')) {
        li.setAttribute('aria-expanded', li.getAttribute('data-wt-was'));
        li.removeAttribute('data-wt-was');
      }
    });
    if (!q && picked) { openOnly(picked); picked = null; }
    // Immer genau ein Tabstopp: fehlt er (z. B. nach einer Suche ohne Treffer) oder ist er
    // ausgeblendet, bekommt ihn die erste sichtbare Zeile.
    var cur = tree.querySelector('[role="treeitem"][tabindex="0"]');
    if (!cur || !visible(cur)) setCurrent(visItems()[0], false);
  }
  // Suche vom Server (Enter im Feld): der Baum enthält nur Treffer, alle zeigen
  if (tree && filt && norm(filt.value)) items().forEach(function (li) { if (expandable(li)) showAll(li); });
  if (filt) {
    filt.addEventListener('input', applyFilter);
    filt.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && filt.value) { e.preventDefault(); filt.value = ''; applyFilter(); }
      else if (e.key === 'ArrowDown' && tree) { var f = visItems()[0]; if (f) { e.preventDefault(); setCurrent(f, true); } }
      else if (e.key === 'Enter' && localOnly) e.preventDefault(); // nur im Baum filtern
    }); // sonst schickt Enter das Formular ab (Suche auf dem Server)
  }

  // ── Breite per Griff (240–480 px) und Einklappen am Tablet ──
  var grip = wt.querySelector('[data-wt-grip]');
  function width() { return aside ? Math.round(aside.getBoundingClientRect().width) : 300; }
  function setWidth(px, save) {
    px = Math.max(MIN_W, Math.min(MAX_W, Math.round(px)));
    wt.style.setProperty('--wt-w', px + 'px');
    if (grip) grip.setAttribute('aria-valuenow', String(px));
    if (save) put(local(), 'pdh_wt_w', px);
  }
  var w0 = parseInt(get(local(), 'pdh_wt_w'), 10);
  if (w0 >= MIN_W && w0 <= MAX_W) setWidth(w0, false);
  else if (grip) grip.setAttribute('aria-valuenow', String(Math.max(MIN_W, Math.min(MAX_W, width() || 300))));
  if (grip) {
    var drag = null;
    grip.addEventListener('pointerdown', function (e) {
      if (e.button !== 0) return;
      drag = { x: e.clientX, w: width() };
      grip.classList.add('drag');
      try { grip.setPointerCapture(e.pointerId); } catch (err) { /* ohne Erfassung weiter */ }
      e.preventDefault();
    });
    grip.addEventListener('pointermove', function (e) { if (drag) setWidth(drag.w + e.clientX - drag.x, false); });
    var stop = function () { if (!drag) return; drag = null; grip.classList.remove('drag'); setWidth(width(), true); };
    grip.addEventListener('pointerup', stop);
    grip.addEventListener('pointercancel', stop);
    grip.addEventListener('keydown', function (e) {
      var w = parseInt(grip.getAttribute('aria-valuenow'), 10) || width(), step = e.shiftKey ? 48 : 16;
      if (e.key === 'ArrowLeft') w -= step;
      else if (e.key === 'ArrowRight') w += step;
      else if (e.key === 'Home') w = MIN_W;
      else if (e.key === 'End') w = MAX_W;
      else return;
      e.preventDefault();
      setWidth(w, true);
    });
  }

  var folds = arr(wt.querySelectorAll('[data-wt-collapse]'));
  function setCollapsed(on, save) {
    wt.classList.toggle('wt-collapsed', on);
    folds.forEach(function (b) { b.setAttribute('aria-expanded', on ? 'false' : 'true'); });
    if (save) put(local(), 'pdh_wt_collapsed', on ? '1' : null);
  }
  if (get(local(), 'pdh_wt_collapsed') === '1') setCollapsed(true, false);
  folds.forEach(function (b) {
    b.addEventListener('click', function () {
      var on = !wt.classList.contains('wt-collapsed');
      setCollapsed(on, true);
      if (on) { var u = wt.querySelector('.wt-unfold'); if (u) u.focus(); }
      else { var c = tree && tree.querySelector('[role="treeitem"][tabindex="0"]'); if (c) c.focus(); }
    });
  });

  // ── Auswahl „Reiter“ unter dem Detailkopf (die Reiterleiste ist im Baum-Modus ausgeblendet) ──
  var bar = wt.querySelector('.wt-main .rec-tabs');
  var tabs = bar ? arr(bar.children).filter(function (c) { return c.classList.contains('rec-tab') && c.hasAttribute('data-tab'); }) : [];
  // Alle Detailansichten behalten die Reiterleiste mit Haken „Dauerhaft anzeigen“ (pdh-pins.js, Platzhalter [data-pins]): keine Auswahlliste
  if (tabs.length && !wt.querySelector('[data-pins]')) {
    var lab = document.createElement('label');
    lab.className = 'wt-tabsel';
    var cap = document.createElement('span');
    cap.textContent = T('Reiter');
    var sel = document.createElement('select');
    sel.className = 'form-input';
    tabs.forEach(function (t) {
      var o = document.createElement('option');
      o.value = t.getAttribute('data-tab');
      o.textContent = (t.textContent || '').replace(/\s+/g, ' ').trim() || o.value;
      sel.appendChild(o);
    });
    lab.appendChild(cap);
    lab.appendChild(sel);
    bar.insertAdjacentElement('afterend', lab);
    var mark = function (tab) {
      var a = bar.querySelector(':scope > .rec-tab.active[data-tab]');
      var v = tab || (a && a.getAttribute('data-tab')) || '';
      if (v && tabs.some(function (t) { return t.getAttribute('data-tab') === v; })) sel.value = v;
    };
    mark('');
    sel.addEventListener('change', function () { if (typeof window.recTab === 'function') window.recTab(sel.value); });
    document.addEventListener('pdh:rectab', function (e) { mark((e.detail && e.detail.tab) || ''); });
  }

  // ── Kurzansicht unter der Zeile (0.82.99) ─────────────────
  // Anwender: „Die Detailansicht soll immer unter dem Listeneintrag aufklappen,
  // Schaltflächen befinden sich in der Symbolleiste“. Klick, Enter oder Leertaste auf
  // eine Zeile (tr[data-wa-row]) bzw. auf einen Vorgang im Baum klappt die Kurzansicht
  // (/work/{art}/{id}/brief) unter der Zeile auf; ihre Gruppen „Bearbeiten“ und
  // „Vorgang“ ersetzen die des Menübands, Zuklappen stellt sie wieder her. Doppelklick
  // öffnet die volle Detailseite. Die Adresse merkt sich die Zeile (?open=).
  var main = wt.querySelector('.wt-main');
  var saved = null; // Gruppen des Bands ohne gewählte Zeile: Beschriftung → Element
  var seq = 0;
  function pagePanel() { return document.querySelector('.ribbon-panel[data-ribbon-page]'); }
  function restoreGroups() {
    var panel = pagePanel();
    if (!panel || !saved) return;
    Object.keys(saved).forEach(function (l) {
      var cur = arr(panel.querySelectorAll('.ribbon-group')).filter(function (g) { return g.getAttribute('aria-label') === l; })[0];
      if (cur && cur !== saved[l]) cur.replaceWith(saved[l]);
    });
  }
  function swapGroups(tpl) {
    var panel = pagePanel();
    if (!panel || !tpl || !tpl.content) return;
    saved = saved || {};
    arr(document.importNode(tpl.content, true).children).forEach(function (g) {
      var l = g.getAttribute('aria-label');
      var cur = arr(panel.querySelectorAll('.ribbon-group')).filter(function (x) { return x.getAttribute('aria-label') === l; })[0];
      if (!cur) return;
      if (!saved[l]) saved[l] = cur;
      cur.replaceWith(g);
    });
  }
  function markLeaf(id) {
    if (!tree) return;
    arr(tree.querySelectorAll('.wt-leaf')).forEach(function (li) {
      var on = !!id && li.getAttribute('data-wt-leaf') === id;
      li.setAttribute('aria-selected', on ? 'true' : 'false');
      li.classList.toggle('on', on);
    });
    var hits = id ? arr(tree.querySelectorAll('.wt-leaf')).filter(function (li) { return li.getAttribute('data-wt-leaf') === id; }) : [];
    if (hits.length && !hits.some(visible)) reveal(parentItem(hits[0]));
  }
  function setOpenParam(id) {
    try {
      var u = new URL(location.href);
      if (id) u.searchParams.set('open', id); else u.searchParams.delete('open');
      history.replaceState(history.state, '', u.pathname + u.search + u.hash);
    } catch (e) { /* nur Komfort */ }
  }
  function rowById(id) {
    return main ? arr(main.querySelectorAll('tr[data-wa-row]')).filter(function (r) { return r.getAttribute('data-wa-row') === id; })[0] : null;
  }
  // Jede zweite Zeile der Liste abgesetzt (0.82.325): .wa-alt an jeder zweiten Listenzeile je Tabelle; die
  // Aufklappzeile (tr.wa-brief-row) und Gruppenköpfe zählen nicht, das Muster bleibt also beim Aufklappen.
  function zebra() {
    if (!main) return;
    arr(main.querySelectorAll('table')).forEach(function (t) {
      var n = 0;
      arr(t.querySelectorAll('tr[data-wa-row]')).forEach(function (r) { r.classList.toggle('wa-alt', (n++ % 2) === 1); });
    });
  }
  zebra();
  // Liste sichtbar? Am Handy zeigt die Baum-Ansicht nur den Baum – dann lädt ein Blatt die
  // Seite mit ?open= (der Server stellt auf die Liste um), statt unsichtbar aufzuklappen.
  function listShown() { return !!(main && main.getClientRects().length); }
  // „Meldungen des Vorgangs“ (pdh-feed.js): drei Spalten in der aufgeklappten Zeile
  // (Infos | Meldungen | Verlauf). Die Kurzansicht liefert dann nur noch die Gruppen des Menübands.
  var FEED_BRIEF = /^\/work\/([a-z_-]+)\/([^/?]+)\/brief/;
  function closeRow() {
    if (!main) return;
    arr(main.querySelectorAll('tr.wa-brief-row')).forEach(function (p) { p.remove(); });
    arr(main.querySelectorAll('tr[data-wa-row].wa-open')).forEach(function (r) {
      r.classList.remove('wa-open');
      r.setAttribute('aria-expanded', 'false');
    });
    restoreGroups();
    markLeaf('');
  }
  function openRow(row, scroll) {
    var id = row.getAttribute('data-wa-row');
    var url = row.getAttribute('data-wa-brief');
    var was = row.classList.contains('wa-open');
    closeRow();
    seq++;
    if (was) { setOpenParam(''); return; }
    var mine = seq;
    // Rüstzeit, Stillstand, KVP, Projekt: die Zeile nennt die Art des Lesebereichs selbst
    // (data-wa-feed, feed_more.go); die Kurzansicht kommt dann nur noch fürs Menüband.
    var fk = (row.getAttribute('data-wa-feed') || '').replace(/[^a-z_-]/g, '');
    var fm = fk ? [null, fk, id] : FEED_BRIEF.exec(url || ''), feed = !!(fm && window.pdhFeed);
    var panel = document.createElement('tr'), td = document.createElement('td');
    var wait = document.createElement('div');
    panel.className = 'wa-brief-row';
    td.colSpan = arr(row.cells).reduce(function (n, c) { return n + (c.colSpan || 1); }, 0);
    td.setAttribute('aria-live', 'polite');
    td.setAttribute('data-feed-host', '');
    wait.className = 'wa-brief-load';
    wait.textContent = T('Lädt …');
    td.appendChild(wait);
    panel.appendChild(td);
    row.after(panel);
    if (feed) window.pdhFeed.open(td, fm[1], fm[2], { layout: 'row' }); // Infos | Meldungen, darunter die Reiter (row_panel.go)
    row.classList.add('wa-open');
    row.setAttribute('aria-expanded', 'true');
    markLeaf(id);
    setOpenParam(id);
    if (scroll && row.scrollIntoView) { try { row.scrollIntoView({ block: 'nearest' }); } catch (e) { row.scrollIntoView(false); } }
    if (!ownPath(url)) return;
    fetch(url, { credentials: 'same-origin', headers: { 'Accept': 'text/html' } }).then(function (res) {
      if (!res.ok) throw new Error(String(res.status));
      return res.text();
    }).then(function (html) {
      if (mine !== seq) return; // inzwischen eine andere Zeile gewählt
      // nur die erwartete Kurzansicht übernehmen – z. B. nicht die Anmeldeseite nach
      // abgelaufener Anmeldung (fetch folgt der Weiterleitung und meldet 200)
      var box = document.createElement('div');
      box.innerHTML = html; // vom eigenen Server, mit html/template erzeugt
      var brief = box.querySelector('.wa-brief');
      if (!brief || brief.getAttribute('data-wa-brief-for') !== id) throw new Error('keine Kurzansicht');
      if (!feed) td.replaceChildren(brief); // mit Lesebereich zeigt pdh-feed.js die Meldungen
      var tpl = brief.querySelector('template.wa-brief-ribbon');
      swapGroups(tpl);
      if (tpl && !feed) tpl.remove();
    }).catch(function () {
      if (mine !== seq || feed) return; // der Lesebereich meldet seine Fehler selbst
      wait.textContent = T('Die Kurzansicht konnte nicht geladen werden.');
    });
  }
  if (main) {
    // Der Knopf „Fertigstellen“ der obersten Zeile wird von pdh-feed.js für alle Listen gemeinsam bedient
    main.addEventListener('click', function (e) {
      var row = e.target.closest('tr[data-wa-row]');
      if (!row || e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      var a = e.target.closest('a,button,input,select,textarea,label,summary');
      if (a && !a.classList.contains('wa-title-link')) return; // eigene Links und Felder bleiben
      e.preventDefault();
      openRow(row, false);
    });
    main.addEventListener('dblclick', function (e) {
      var row = e.target.closest('tr[data-wa-row]');
      var a = e.target.closest('a,button,input,select,textarea,label,summary');
      if (a && !a.classList.contains('wa-title-link')) return; // wie beim Klick: eigene Bedienelemente bleiben
      var href = row && row.getAttribute('data-wa-detail');
      if (row && ownPath(href)) go(href);
    });
    main.addEventListener('keydown', function (e) {
      // Escape schließt die aufgeklappte Zeile (Fokus in der Zeile oder in ihrer Fläche) wie bei allen Aufklappzeilen
      if (e.key === 'Escape' && !e.defaultPrevented && e.target.closest && !e.target.closest('dialog')) {
        var p = e.target.closest('tr.wa-brief-row'), open = p ? p.previousElementSibling : e.target.closest('tr[data-wa-row].wa-open');
        if (open && open.classList && open.classList.contains('wa-open')) {
          e.preventDefault();
          openRow(open, false); // war aufgeklappt: schließt
          if (open.focus) open.focus();
          return;
        }
      }
      var row = e.target.closest && e.target.closest('tr[data-wa-row]');
      if (!row || e.target !== row || (e.key !== 'Enter' && e.key !== ' ')) return;
      e.preventDefault();
      openRow(row, false);
    });
  }
  // Vorgang im Baum: steht er in der Liste dieser Seite, dort aufklappen statt neu zu laden
  if (tree) {
    tree.addEventListener('click', function (e) {
      var a = e.target.closest('.wt-leaf a');
      if (!a || e.button !== 0 || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
      var li = a.closest('.wt-leaf');
      var row = li && listShown() && rowById(li.getAttribute('data-wt-leaf'));
      if (!row) return;
      e.preventDefault();
      if (!row.classList.contains('wa-open')) openRow(row, true);
    }, true);
  }
  // für die Tastatur im Baum (Enter auf einem Vorgang): true = in der Liste aufgeklappt
  window.pdhWorkOpenRow = function (id) {
    var row = id && listShown() && rowById(id);
    if (!row) return false;
    if (!row.classList.contains('wa-open')) openRow(row, true);
    return true;
  };
  // beim Laden: ?open=<id> aufklappen (Server hat das Blatt schon markiert)
  try {
    var openID = new URL(location.href).searchParams.get('open');
    var openRowEl = openID && rowById(openID);
    if (openRowEl) openRow(openRowEl, true);
  } catch (e) { /* alte Browser */ }
  // Lagerort mit ?verschieben=1 (Menüband auf einer anderen Seite): nach dem Laden die Auswahl
  // „Verschieben nach …“ für den gewählten Knoten öffnen (pdh-tree-drag.js) und den Parameter
  // aus der Adresse nehmen, damit „neu laden“ sie nicht wieder öffnet.
  try {
    var mvURL = new URL(location.href);
    if (mvURL.searchParams.get('verschieben') === '1') {
      mvURL.searchParams.delete('verschieben');
      history.replaceState(history.state, '', mvURL.pathname + mvURL.search + mvURL.hash);
      var mvNode = tree && arr(tree.querySelectorAll('.wt-node[aria-selected="true"][data-tree-node]')).pop();
      if (mvNode && typeof window.pdhTreeMoveTo === 'function') window.pdhTreeMoveTo(mvNode);
    }
  } catch (e) { /* alte Browser */ }
  // Einstellungsseiten: ein POST-Formular in der Mitte nimmt den Abschnitt der Adresse mit
  // (verstecktes Feld „abschnitt“), damit der Server nach dem Speichern auf denselben
  // Abschnitt zurückführt (coreSettingsBack). Nur bei data-wt-kind="settings"; ein Formular
  // mit eigenem Feld „abschnitt“ bleibt unberührt.
  if (kind === 'settings' && main) {
    main.addEventListener('submit', function (e) {
      var f = e.target;
      if (!f || !f.tagName || f.tagName.toLowerCase() !== 'form') return;
      if (String(f.getAttribute('method') || '').toLowerCase() !== 'post') return;
      var sec = '';
      try { sec = new URL(location.href).searchParams.get('abschnitt') || ''; } catch (err) { return; }
      if (!sec || f.querySelector('input[name="abschnitt"]')) return;
      var h = document.createElement('input');
      h.type = 'hidden';
      h.name = 'abschnitt';
      h.value = sec;
      f.appendChild(h);
    });
  }
  // Detailseite mit ?print=1 (Drucken aus der Liste): nach dem Laden die Druckvorschau öffnen
  try {
    if (!main || !main.querySelector('tr[data-wa-row]')) {
      if (new URL(location.href).searchParams.get('print') === '1') {
        window.addEventListener('load', function () { window.setTimeout(function () { window.pdhPrint.page(); }, 300); });
      }
    }
  } catch (e) { /* alte Browser */ }
})();

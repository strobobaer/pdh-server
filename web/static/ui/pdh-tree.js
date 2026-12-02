// Baum links auf den Vorgangsseiten (0.82.98, widgets/work_tree.gohtml, worktree.css):
// Tastatur wie im Explorer, Auf-/Zuklappen mit Zustand je Art (sessionStorage), Breite per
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
  var KEY_CLOSED = 'pdh_wt_' + kind + '_closed';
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

  // zugeklappte Knoten je Art; Knoten, die gerade nicht im Baum stehen, bleiben gemerkt
  function closedList() {
    try { var a = JSON.parse(get(session(), KEY_CLOSED) || '[]'); return Array.isArray(a) ? a : []; } catch (e) { return []; }
  }
  function saveClosed() {
    var here = {}, now = [];
    items().forEach(function (li) {
      var id = li.getAttribute('data-wt-node');
      if (!id || !expandable(li)) return;
      here[id] = true;
      if (!isOpen(li)) now.push(id);
    });
    var keep = closedList().filter(function (id) { return !here[id]; });
    put(session(), KEY_CLOSED, JSON.stringify(keep.concat(now).slice(-500)));
  }
  function setOpen(li, open) {
    if (!li || !expandable(li)) return;
    li.setAttribute('aria-expanded', open ? 'true' : 'false');
    saveClosed();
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
    var leaf = sel.filter(function (li) { return li.classList.contains('wt-leaf'); })[0];
    return leaf || sel[sel.length - 1] || null; // das tiefste gewählte
  }

  if (tree) {
    // Zustand anwenden: gemerkte zugeklappt, der Pfad zum gewählten Eintrag immer offen
    var closed = {};
    closedList().forEach(function (id) { closed[id] = true; });
    items().forEach(function (li) {
      var id = li.getAttribute('data-wt-node');
      if (id && closed[id] && expandable(li)) li.setAttribute('aria-expanded', 'false');
    });
    var act = selected();
    for (var p = act && parentItem(act); p; p = parentItem(p)) {
      if (expandable(p)) p.setAttribute('aria-expanded', 'true');
    }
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
          if (a && a.getAttribute('href')) { e.preventDefault(); setOpen(li, true); go(a.getAttribute('href')); }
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

  // ── Ansicht-Auswahl und Filter beim Tippen ──────────────
  var chip = wt.querySelector('[data-wt-chip]');
  if (chip) chip.addEventListener('change', function () { if (ownPath(chip.value)) go(chip.value); });

  var filt = wt.querySelector('[data-wt-filter]');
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
    // Knoten von unten nach oben: ohne passendes Blatt im Teilbaum ausblenden (nur Anzeige)
    arr(tree.querySelectorAll('.wt-node')).reverse().forEach(function (li) {
      li.hidden = !!q && !li.querySelector('.wt-leaf:not([hidden])');
    });
    // Beim Filtern sind sichtbare Zweige offen – auch für den Screenreader (aria-expanded);
    // ohne Filter kommt der vorige Zustand zurück (data-wt-was, nicht gespeichert).
    arr(tree.querySelectorAll('.wt-node')).forEach(function (li) {
      if (!expandable(li)) return;
      if (q && !li.hidden) {
        if (!li.hasAttribute('data-wt-was')) li.setAttribute('data-wt-was', li.getAttribute('aria-expanded'));
        li.setAttribute('aria-expanded', 'true');
      } else if (!q && li.hasAttribute('data-wt-was')) {
        li.setAttribute('aria-expanded', li.getAttribute('data-wt-was'));
        li.removeAttribute('data-wt-was');
      }
    });
    // Immer genau ein Tabstopp: fehlt er (z. B. nach einer Suche ohne Treffer) oder ist er
    // ausgeblendet, bekommt ihn die erste sichtbare Zeile.
    var cur = tree.querySelector('[role="treeitem"][tabindex="0"]');
    if (!cur || !visible(cur)) setCurrent(visItems()[0], false);
  }
  if (filt) {
    filt.addEventListener('input', applyFilter);
    filt.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && filt.value) { e.preventDefault(); filt.value = ''; applyFilter(); }
      else if (e.key === 'ArrowDown' && tree) { var f = visItems()[0]; if (f) { e.preventDefault(); setCurrent(f, true); } }
    }); // Enter schickt das Formular ab (Suche auf dem Server)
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
  if (tabs.length) {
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
})();

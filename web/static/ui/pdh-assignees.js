// Mehrere Zuständige (0.82.202): Suche, Namen als Chips, die erste Person ist hauptzuständig.
// Baustein [data-asg] (Vorlage widgets/assignee_picker.gohtml). Gespeichert wird die versteckte
// Mehrfachauswahl [data-asg-value]: ihre Optionen sind genau die Gewählten, in dieser Reihenfolge.
// Zur Wahl steht, was die versteckte Liste [data-asg-source] enthält – pdh-team.js nimmt dort
// Personen anderer Abteilungen heraus, solange „Alle Abteilungen anzeigen“ nicht angekreuzt ist.
(function () {
  'use strict';
  var T = function (s) { return window.pdhT ? window.pdhT(s) : s; };
  var seq = 0;
  function $(sel, root) { return root.querySelector(sel); }
  function opts(sel) { return Array.prototype.slice.call(sel.options); }
  function ids(root) { return opts($('[data-asg-value]', root)).map(function (o) { return o.value; }); }
  function people(root) { return opts($('[data-asg-value]', root)).map(function (o) { return { id: o.value, name: o.textContent }; }); }
  function max(root) { return +root.dataset.max || 10; }
  function btn(icon, label, act, id) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'asg-btn';
    b.dataset.asgAct = act;
    b.dataset.id = id;
    b.title = label;
    b.setAttribute('aria-label', label);
    var i = document.createElement('i');
    i.className = 'ti ' + icon;
    i.setAttribute('aria-hidden', 'true');
    b.appendChild(i);
    return b;
  }

  function paint(root) {
    var list = $('.asg-chips', root), sel = people(root);
    list.textContent = '';
    sel.forEach(function (p, n) {
      var li = document.createElement('li');
      li.className = 'asg-chip' + (n === 0 ? ' asg-first' : '');
      var name = document.createElement('span');
      name.className = 'asg-name';
      name.textContent = p.name;
      li.appendChild(name);
      if (n === 0) {
        var main = document.createElement('span');
        main.className = 'asg-main';
        main.textContent = T('Haupt');
        li.appendChild(main);
      } else {
        li.appendChild(btn('ti-arrow-up', p.name + ': ' + T('nach vorn'), 'up', p.id));
      }
      if (n < sel.length - 1) li.appendChild(btn('ti-arrow-down', p.name + ': ' + T('nach hinten'), 'down', p.id));
      li.appendChild(btn('ti-x', p.name + ': ' + T('entfernen'), 'del', p.id));
      list.appendChild(li);
    });
    var input = $('[data-asg-search]', root), full = sel.length >= max(root);
    input.placeholder = full ? T('Höchstzahl erreicht') : (sel.length ? T('Weitere Person hinzufügen …') : T('Person suchen …'));
    input.readOnly = full;
  }

  // write: neue Reihenfolge in die versteckte Auswahl schreiben und melden
  function write(root, next) {
    var sel = $('[data-asg-value]', root);
    var have = {};
    opts(sel).forEach(function (o) { have[o.value] = o; });
    sel.textContent = '';
    next.forEach(function (p) {
      var o = have[p.id] || new Option(p.name, p.id, false, true);
      sel.appendChild(o);
      o.selected = true;
    });
    paint(root);
    sel.dispatchEvent(new Event('change', { bubbles: true }));
  }

  function matches(root) {
    var q = $('[data-asg-search]', root).value.trim().toLowerCase(), have = ids(root);
    return opts($('[data-asg-source]', root)).filter(function (o) {
      return o.value !== '' && have.indexOf(o.value) < 0 && (!q || o.textContent.toLowerCase().indexOf(q) >= 0);
    });
  }
  function close(root) {
    var list = $('.asg-list', root), input = $('[data-asg-search]', root);
    list.hidden = true;
    input.setAttribute('aria-expanded', 'false');
    input.removeAttribute('aria-activedescendant');
  }
  function mark(root, li) {
    var list = $('.asg-list', root), input = $('[data-asg-search]', root);
    Array.prototype.forEach.call(list.children, function (c) { c.setAttribute('aria-selected', c === li ? 'true' : 'false'); });
    if (li && li.id) {
      input.setAttribute('aria-activedescendant', li.id);
      // nur die Liste rollen, nie die Seite
      if (li.offsetTop < list.scrollTop) list.scrollTop = li.offsetTop;
      else if (li.offsetTop + li.offsetHeight > list.scrollTop + list.clientHeight) list.scrollTop = li.offsetTop + li.offsetHeight - list.clientHeight;
    } else input.removeAttribute('aria-activedescendant');
  }
  function open(root) {
    var list = $('.asg-list', root), input = $('[data-asg-search]', root);
    if (input.readOnly || input.disabled) return close(root);
    list.textContent = '';
    var found = matches(root);
    found.forEach(function (o, n) {
      var li = document.createElement('li');
      li.id = list.id + '-' + n;
      li.setAttribute('role', 'option');
      li.dataset.id = o.value;
      li.textContent = o.textContent;
      list.appendChild(li);
    });
    if (!found.length) {
      var none = document.createElement('li');
      none.className = 'asg-none';
      none.textContent = T('Niemand gefunden');
      list.appendChild(none);
    }
    list.hidden = false;
    input.setAttribute('aria-expanded', 'true');
    mark(root, found.length && input.value.trim() ? list.firstElementChild : null);
  }
  function add(root, id) {
    var o = opts($('[data-asg-source]', root)).filter(function (x) { return x.value === id; })[0];
    if (!o || ids(root).indexOf(id) >= 0 || ids(root).length >= max(root)) return;
    var next = people(root);
    next.push({ id: id, name: o.textContent });
    $('[data-asg-search]', root).value = '';
    write(root, next);
    close(root);
  }

  function act(root, what, id) {
    var next = people(root);
    var n = next.map(function (p) { return p.id; }).indexOf(id);
    if (n < 0) return;
    if (what === 'del') next.splice(n, 1);
    else {
      var to = what === 'up' ? n - 1 : n + 1;
      if (to < 0 || to >= next.length) return;
      var p = next[n];
      next[n] = next[to];
      next[to] = p;
    }
    write(root, next);
    // Fokus bleibt bei der Person (bzw. geht ins Suchfeld), damit die Tastatur weiterarbeiten kann
    var same = null;
    Array.prototype.forEach.call(root.querySelectorAll('.asg-btn'), function (b) {
      if (!same && b.dataset.id === id && b.dataset.asgAct === what) same = b;
    });
    if (!same && what !== 'del') same = Array.prototype.filter.call(root.querySelectorAll('.asg-btn'), function (b) { return b.dataset.id === id; })[0];
    (same || $('[data-asg-search]', root)).focus();
  }

  function init(root) {
    if (root._asg) return;
    root._asg = true;
    var input = $('[data-asg-search]', root), list = $('.asg-list', root), sel = $('[data-asg-value]', root);
    list.id = 'asg-list-' + (++seq);
    input.setAttribute('aria-controls', list.id);
    // Ausgangswert für „geändert?“ beim Speichern (pdhRecSave)
    if (sel.dataset.initial === undefined) sel.dataset.initial = ids(root).join(',');
    input.addEventListener('input', function () { open(root); });
    input.addEventListener('focus', function () { if (!root._quiet) open(root); });
    input.addEventListener('click', function () { open(root); });
    input.addEventListener('blur', function () { setTimeout(function () { if (document.activeElement !== input) close(root); }, 150); });
    input.addEventListener('keydown', function (e) {
      var items = Array.prototype.filter.call(list.children, function (c) { return c.dataset.id; });
      var at = items.map(function (c) { return c.getAttribute('aria-selected'); }).indexOf('true');
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        if (list.hidden) return open(root);
        if (items.length) mark(root, items[e.key === 'ArrowDown' ? (at + 1) % items.length : (at <= 0 ? items.length - 1 : at - 1)]);
      } else if (e.key === 'Enter') {
        // nie das Formular absenden oder den Assistenten weiterschalten
        e.preventDefault();
        e.stopPropagation();
        if (!list.hidden && at >= 0) add(root, items[at].dataset.id);
        else open(root);
      } else if (e.key === 'Escape' && !list.hidden) {
        e.preventDefault();
        e.stopPropagation();
        close(root);
      }
    });
    list.addEventListener('mousedown', function (e) { e.preventDefault(); }); // Fokus bleibt im Feld
    list.addEventListener('click', function (e) {
      var li = e.target.closest('li[data-id]');
      if (li) { add(root, li.dataset.id); e.preventDefault(); }
    });
    root.addEventListener('click', function (e) {
      var b = e.target.closest('.asg-btn');
      if (b && !b.disabled) act(root, b.dataset.asgAct, b.dataset.id);
    });
    paint(root);
  }
  function initAll(node) {
    if (node.matches && node.matches('[data-asg]')) init(node);
    Array.prototype.forEach.call(node.querySelectorAll('[data-asg]'), init);
  }

  window.pdhAssignees = {
    init: initAll,
    get: ids,
    people: people,
    // Liste der Gewählten setzen: [{id, name}]
    set: function (root, next) { init(root); $('[data-asg-search]', root).value = ''; write(root, next.slice(0, max(root))); close(root); },
    add: function (root, id) { init(root); add(root, id); },
    // Auswahlmöglichkeiten neu füllen: [{id, name, other}]
    source: function (root, persons) {
      init(root);
      var src = $('[data-asg-source]', root);
      src.textContent = '';
      src.appendChild(new Option('', ''));
      persons.forEach(function (p) {
        var o = new Option(p.name, p.id);
        if (p.other) o.setAttribute('data-other', '');
        src.appendChild(o);
      });
      if (window.pdhTeam) window.pdhTeam.apply(src);
    }
  };

  function start() {
    initAll(document.body);
    if (!window.MutationObserver) return;
    new MutationObserver(function (changes) {
      changes.forEach(function (c) {
        Array.prototype.forEach.call(c.addedNodes, function (n) { if (n.nodeType === 1) initAll(n); });
      });
    }).observe(document.body, { childList: true, subtree: true });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();

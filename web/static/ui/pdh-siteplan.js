/* Lageplan als Auswahl (Anlagen-Auswahl und Widget): Gelände → Halle → Maschine. Der Server liefert unter
   /lageplan/daten nur, was die Person sieht; durchgegangen wird der Anlagenbaum der Auswahl.
   Nur im neuen Rahmen eingebunden. Keine Vorlagen-Syntax in dieser Datei. */
(function (win) {
  'use strict';

  function T(s) { return typeof win.pdhT === 'function' ? win.pdhT(s) : s; }

  // Pfad von der Wurzel zum Knoten id, sonst null.
  function path(nodes, id) {
    for (var i = 0; i < (nodes || []).length; i++) {
      var n = nodes[i];
      if (n.id === id) return [n];
      var sub = path(n.children, id);
      if (sub) return [n].concat(sub);
    }
    return null;
  }
  function planOf(plans, node) {
    return (plans || []).filter(function (p) { return p.node === node; })[0] || null;
  }
  // Ohne Geländeplan gibt es die Ansicht nicht.
  function ready(plans) { return !!planOf(plans, ''); }

  // Startebene: die Ebene über der bisherigen Auswahl, sonst das Gelände.
  function start(tree, focus) {
    var p = focus ? path(tree, focus) : null;
    return p && p.length > 1 ? p[p.length - 2].id : '';
  }

  // Was auf der Ebene current ('' = Gelände) zu sehen ist. action: open = Ebene tiefer, pick = wählen,
  // none = weder noch (gesperrt oder falsche Art).
  function view(tree, plans, current, types) {
    var trail = current ? path(tree, current) : null;
    if (!trail) { current = ''; trail = []; }
    var node = trail.length ? trail[trail.length - 1] : null;
    var selectable = function (n) { return !n.locked && (!types || !types.length || types.indexOf(n.type) >= 0); };
    var action = function (n) {
      if (n.locked) return 'none';
      if ((n.children || []).length || planOf(plans, n.id)) return 'open';
      return selectable(n) ? 'pick' : 'none';
    };
    var plan = planOf(plans, current), areas = [], covered = {};
    ((plan && plan.areas) || []).forEach(function (a) {
      var p = path(tree, a.target), n = p && p[p.length - 1];
      if (!n || p.some(function (x) { return x.locked; })) return;
      covered[n.id] = true;
      areas.push({ id: n.id, name: n.name, type: n.type, points: a.points, action: action(n) });
    });
    var rest = (node ? node.children || [] : tree || []).filter(function (n) { return !covered[n.id]; })
      .map(function (n) { return { id: n.id, name: n.name, type: n.type, locked: !!n.locked, action: action(n) }; });
    return {
      current: current,
      path: trail.map(function (n) { return { id: n.id, name: n.name }; }),
      image: plan ? plan.image : '',
      here: !!node && selectable(node),
      node: node ? { id: node.id, name: node.name } : null,
      areas: areas,
      rest: rest
    };
  }

  // pdhSitePlan zeichnet die Ansicht in container; onPick(knoten) meldet die Auswahl {id, name}.
  // types: nur diese Arten sind wählbar (durchgehen kann man alle).
  function sitePlan(container, tree, plans, onPick, types, focus) {
    var doc = container.ownerDocument;
    var current = start(tree, focus);

    function el(tag, cls, text) {
      var e = doc.createElement(tag);
      if (cls) e.className = cls;
      if (text !== undefined) e.textContent = text;
      return e;
    }
    function button(cls, text, on) {
      var b = el('button', cls, text);
      b.type = 'button';
      if (on) b.addEventListener('click', function (e) { e.stopPropagation(); on(); });
      else b.disabled = true;
      return b;
    }
    function go(id) {
      var had = container.contains(doc.activeElement);
      current = id;
      draw();
      // Tastatur: nach dem Ebenenwechsel bleibt der Fokus in der Ansicht
      if (had) { var f = container.querySelector('.sp-crumbs button:not([disabled]), button:not([disabled])'); if (f) f.focus(); }
    }
    function run(entry) {
      if (entry.action === 'open') return function () { go(entry.id); };
      if (entry.action === 'pick') return function () { onPick({ id: entry.id, name: entry.name }); };
      return null;
    }
    function hint(entry) {
      return entry.name + (entry.action === 'open' ? ' – ' + T('Ebene öffnen') : entry.action === 'pick' ? ' – ' + T('auswählen') : '');
    }

    function draw() {
      var v = view(tree, plans, current, types);
      current = v.current;
      container.textContent = '';
      var wrap = el('div', 'sp-view');
      var crumbs = el('nav', 'sp-crumbs');
      crumbs.setAttribute('aria-label', T('Pfad'));
      crumbs.appendChild(button('btn btn-small', T('Gelände'), v.current ? function () { go(''); } : null));
      v.path.forEach(function (p, i) {
        crumbs.appendChild(el('span', 'sp-sep', '›'));
        crumbs.appendChild(button('btn btn-small', p.name, i < v.path.length - 1 ? function () { go(p.id); } : null));
      });
      if (v.here) crumbs.appendChild(button('btn btn-small btn-primary sp-here', T('Diese auswählen'), function () { onPick(v.node); }));
      wrap.appendChild(crumbs);

      if (v.image) {
        var canvas = el('div', 'sp-canvas');
        var img = el('img');
        img.src = v.image;
        img.alt = '';
        img.draggable = false;
        canvas.appendChild(img);
        var svg = doc.createElementNS('http://www.w3.org/2000/svg', 'svg');
        svg.setAttribute('viewBox', '0 0 1 1');
        svg.setAttribute('preserveAspectRatio', 'none');
        svg.setAttribute('aria-hidden', 'true');
        var labels = el('div', 'sp-dots');
        v.areas.forEach(function (a) {
          var poly = doc.createElementNS('http://www.w3.org/2000/svg', 'polygon');
          poly.setAttribute('points', a.points.join(' '));
          poly.setAttribute('class', 'sp-area' + (a.action === 'none' ? ' is-off' : ''));
          var on = run(a);
          if (on) poly.addEventListener('click', function (e) { e.stopPropagation(); on(); });
          svg.appendChild(poly);
          // die Beschriftung ist der Knopf für Tastatur und Finger
          var x = 0, y = 0;
          a.points.forEach(function (p) { x += p[0]; y += p[1]; });
          var tag = button('sp-tag sp-tag-btn', a.name, on);
          tag.title = hint(a);
          tag.setAttribute('aria-label', hint(a));
          tag.style.left = (x / a.points.length * 100) + '%';
          tag.style.top = (y / a.points.length * 100) + '%';
          labels.appendChild(tag);
        });
        canvas.appendChild(svg);
        canvas.appendChild(labels);
        wrap.appendChild(canvas);
      }
      if (v.rest.length) {
        if (v.image) wrap.appendChild(el('div', 'sp-rest-title', T('Ohne Fläche')));
        var list = el('ul', 'sp-rest');
        v.rest.forEach(function (n) {
          var li = el('li');
          var b = button('infra-picker-select', n.name + (n.locked ? ' – ' + T('im Bau, kein Zugang') : ''), run(n));
          b.setAttribute('aria-label', hint(n));
          if (n.action === 'open') b.appendChild(el('i', 'ti ti-chevron-right'));
          li.appendChild(b);
          list.appendChild(li);
        });
        wrap.appendChild(list);
      }
      container.appendChild(wrap);
    }
    draw();
  }

  // Widget „Lageplan“: Geländeplan mit denselben Klicks wie in der Auswahl; die Auswahl öffnet die Anlage.
  // Ohne Geländeplan oder bei einem Ladefehler bleibt der Verweis auf die Anlagen stehen.
  function widget() {
    var doc = win.document;
    var boxes = Array.prototype.filter.call(doc.querySelectorAll('[data-siteplan-widget]'), function (b) { return !b.pdhSitePlan; });
    if (!boxes.length) return;
    boxes.forEach(function (b) { b.pdhSitePlan = true; });
    function get(url) {
      return win.fetch(url, { credentials: 'same-origin', pdhQuiet: true }).then(function (r) {
        if (!r.ok) throw new Error(String(r.status));
        return r.json();
      });
    }
    Promise.all([get('/api/v1/infrastructure/tree'), get('/lageplan/daten')]).then(function (res) {
      var plans = res[1].plans;
      boxes.forEach(function (box) {
        if (!ready(plans)) {
          var p = doc.createElement('p');
          p.className = 'rec-sub';
          p.textContent = T('Noch kein Geländeplan.');
          box.insertBefore(p, box.firstChild);
          return;
        }
        sitePlan(box, res[0].data || [], plans, function (n) { win.location.href = '/infrastructure/' + n.id; });
      });
    }).catch(function () {
      boxes.forEach(function (b) { b.pdhSitePlan = false; });
    });
  }

  win.pdhSitePlanWidget = widget;
  win.pdhSitePlan = sitePlan;
  win.pdhSitePlanView = view;
  win.pdhSitePlanStart = start;
  win.pdhSitePlanReady = ready;
})(window);

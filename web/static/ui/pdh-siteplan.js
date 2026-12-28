/* Lageplan als Auswahl (Anlagen-Auswahl und Widget): Gelände → Halle → Maschine. Der Server liefert unter
   /lageplan/daten nur, was die Person sieht; durchgegangen wird der Anlagenbaum der Auswahl.
   Am Terminal (Assistent, Material buchen, Betriebsmittel) kommt die Fingerfläche dazu (pdhSitePlanTouch, Stil in
   pdh-siteplan-touch.css); die Menge liefert dort terminal_siteplan.go.
   Nur im neuen Rahmen und im Assistenten des Terminals eingebunden. Keine Vorlagen-Syntax in dieser Datei. */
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
  // Ohne Geländeplan gibt es die Ansicht nicht; am Terminal (root = oberste Anlage) genügt ein Plan darunter.
  function ready(plans, root) { return !!planOf(plans, '') || !!(root && (plans || []).length); }

  // Baum aus der flachen Liste des Terminals [{id, name, parent}] mit der Wurzel root.
  function treeOf(nodes, root) {
    var by = {}, top = null;
    (nodes || []).forEach(function (n) { by[n.id] = { id: n.id, name: n.name, children: [] }; });
    (nodes || []).forEach(function (n) {
      if (n.id === root) top = by[n.id];
      else if (by[n.parent] && n.parent !== n.id) by[n.parent].children.push(by[n.id]);
    });
    return top ? [top] : [];
  }

  // Startebene: die Ebene über der bisherigen Auswahl, sonst das Gelände.
  function start(tree, focus) {
    var p = focus ? path(tree, focus) : null;
    return p && p.length > 1 ? p[p.length - 2].id : '';
  }

  // Wählbarkeit nach types (Liste der Arten oder Prüfung): can(knoten) = selbst, leads(knoten) = selbst oder etwas darunter.
  function chooser(types) {
    var can = function (n) {
      if (n.locked) return false;
      return typeof types === 'function' ? !!types(n) : !types || !types.length || types.indexOf(n.type) >= 0;
    };
    var leads = function (n) { return !n.locked && (can(n) || (n.children || []).some(leads)); };
    return { can: can, leads: leads };
  }
  // Pläne, auf denen mindestens ein wählbares Ziel eingezeichnet ist.
  function usable(tree, plans, types) {
    var leads = chooser(types).leads;
    return (plans || []).filter(function (p) {
      return (p.areas || []).some(function (a) {
        var way = path(tree, a.target);
        return !!way && !way.some(function (x) { return x.locked; }) && leads(way[way.length - 1]);
      });
    });
  }

  // Was auf der Ebene current ('' = Gelände) zu sehen ist. action: open = Ebene tiefer, pick = wählen,
  // none = weder noch (gesperrt oder falsche Art). types: Liste der wählbaren Arten oder Prüfung function(knoten); mit
  // einer Prüfung (Liste eines Formulars, Auswahlfeld) stehen Einträge, unter denen nichts wählbar ist, ohne Namen da.
  function view(tree, plans, current, types) {
    var trail = current ? path(tree, current) : null;
    if (!trail) { current = ''; trail = []; }
    var node = trail.length ? trail[trail.length - 1] : null;
    var ways = chooser(types), selectable = ways.can, leads = ways.leads, only = typeof types === 'function';
    var action = function (n) {
      if (n.locked || (only && !leads(n))) return 'none';
      if ((n.children || []).length || planOf(plans, n.id)) return 'open';
      return selectable(n) ? 'pick' : 'none';
    };
    var plan = planOf(plans, current), areas = [], covered = {};
    ((plan && plan.areas) || []).forEach(function (a) {
      var p = path(tree, a.target), n = p && p[p.length - 1];
      if (!n || p.some(function (x) { return x.locked; })) return;
      covered[n.id] = true;
      areas.push({ id: n.id, name: only && !leads(n) ? '' : n.name, type: n.type, points: a.points, action: action(n) });
    });
    var rest = (node ? node.children || [] : tree || []).filter(function (n) { return !covered[n.id] && (!only || leads(n)); })
      .map(function (n) { return { id: n.id, name: n.name, type: n.type, locked: !!n.locked, action: action(n) }; });
    return {
      current: current,
      path: trail.map(function (n) { return { id: n.id, name: n.name }; }),
      image: plan ? plan.image : '',
      w: (plan && plan.w) || 0,
      h: (plan && plan.h) || 0,
      here: !!node && selectable(node),
      node: node ? { id: node.id, name: node.name } : null,
      areas: areas,
      rest: rest
    };
  }

  function hint(entry) {
    return entry.name + (entry.action === 'open' ? ' – ' + T('Ebene öffnen') : entry.action === 'pick' ? ' – ' + T('auswählen') : '');
  }
  function make(doc, tag, cls, text) {
    var e = doc.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }
  function press(doc, cls, text, on) {
    var b = make(doc, 'button', cls, text);
    b.type = 'button';
    if (on) b.addEventListener('click', function (e) { e.stopPropagation(); on(); });
    else b.disabled = true;
    return b;
  }

  // Bild, Flächen und Beschriftungen der Ansicht v in box zeichnen – für Maus und Finger dieselbe Stelle.
  // run(fläche) liefert, was ein Druck darauf tut, oder null. polyClick: auch die Fläche selbst nimmt Klicks an.
  function shapes(box, v, run, polyClick) {
    var doc = box.ownerDocument || win.document, svgNS = 'http://www.w3.org/2000/svg';
    var img = make(doc, 'img');
    img.setAttribute('src', v.image);
    img.alt = '';
    img.draggable = false;
    box.appendChild(img);
    var svg = doc.createElementNS(svgNS, 'svg');
    svg.setAttribute('viewBox', '0 0 1 1');
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('aria-hidden', 'true');
    var labels = make(doc, 'div', 'sp-dots'), tags = {}, polys = {};
    v.areas.forEach(function (a) {
      var poly = doc.createElementNS(svgNS, 'polygon');
      poly.setAttribute('points', a.points.join(' '));
      poly.setAttribute('class', 'sp-area' + (a.action === 'none' ? ' is-off' : ''));
      var on = run(a);
      if (on && polyClick) poly.addEventListener('click', function (e) { e.stopPropagation(); on(); });
      svg.appendChild(poly);
      (polys[a.id] = polys[a.id] || []).push(poly);
      if (!a.name) return; // nicht wählbar: nur der Umriss
      // die Beschriftung ist der Knopf für Tastatur und Finger
      var x = 0, y = 0;
      a.points.forEach(function (p) { x += p[0]; y += p[1]; });
      var tag = press(doc, 'sp-tag sp-tag-btn', a.name, on);
      tag.title = hint(a);
      tag.setAttribute('aria-label', hint(a));
      tag.style.left = (x / a.points.length * 100) + '%';
      tag.style.top = (y / a.points.length * 100) + '%';
      labels.appendChild(tag);
      (tags[a.id] = tags[a.id] || []).push(tag);
    });
    box.appendChild(svg);
    box.appendChild(labels);
    return { img: img, tags: tags, polys: polys };
  }

  // ---- Fingerfläche ----

  var FINGER = 44, SLOP = 12, ZOOM_MAX = 8; // kleinste Trefferfläche und Wackeln beim Tippen (px), größte Vergrößerung

  // Abstand des Punkts (x, y) von der Fläche pts (px); 0 = darin.
  function distance(pts, x, y) {
    var inside = false, best = Infinity;
    for (var i = 0, j = pts.length - 1; i < pts.length; j = i++) {
      var a = pts[j], b = pts[i], dx = b[0] - a[0], dy = b[1] - a[1], len = dx * dx + dy * dy;
      if ((b[1] > y) !== (a[1] > y) && x < (a[0] - b[0]) * (y - b[1]) / (a[1] - b[1]) + b[0]) inside = !inside;
      var t = len ? Math.max(0, Math.min(1, ((x - a[0]) * dx + (y - a[1]) * dy) / len)) : 0;
      best = Math.min(best, Math.sqrt(Math.pow(x - a[0] - t * dx, 2) + Math.pow(y - a[1] - t * dy, 2)));
    }
    return inside ? 0 : best;
  }
  // Welche Flächen meint ein Tipp bei (x, y) auf dem w × h px großen Bild? Eine Fläche, die schmaler als FINGER ist, bekommt
  // ringsum so viel Rand, dass sie auf FINGER kommt. rects: sichtbare Beschriftungen je Kennung [{x, y, w, h}] in px.
  function hit(areas, x, y, w, h, rects) {
    var out = [], seen = {};
    (areas || []).forEach(function (a) {
      if (a.action === 'none' || seen[a.id]) return;
      var pts = a.points.map(function (p) { return [p[0] * w, p[1] * h]; });
      var xs = pts.map(function (p) { return p[0]; }), ys = pts.map(function (p) { return p[1]; });
      var small = Math.min(Math.max.apply(null, xs) - Math.min.apply(null, xs), Math.max.apply(null, ys) - Math.min.apply(null, ys));
      var on = distance(pts, x, y) <= Math.max(0, (FINGER - small) / 2);
      if (!on) on = ((rects && rects[a.id]) || []).some(function (r) { return x >= r.x && x <= r.x + r.w && y >= r.y && y <= r.y + r.h; });
      if (on) { seen[a.id] = true; out.push(a); }
    });
    return out;
  }
  // Bild iw × ih in die Fläche sw × sh einpassen, k-fach vergrößert, linke obere Ecke bei x, y: nie leerer Rand, solange das
  // Bild größer als die Fläche ist, sonst mittig.
  function fit(sw, sh, iw, ih, k, x, y) {
    var s = Math.min(sw / iw, sh / ih) * k, w = iw * s, h = ih * s;
    var at = function (have, need, p) { return need <= have ? (have - need) / 2 : Math.min(0, Math.max(have - need, p)); };
    return { w: w, h: h, x: at(sw, w, x), y: at(sh, h, y) };
  }

  // Der Bereich, der um node herum rollt; null = die Seite selbst.
  function scroller(node) {
    for (var n = node.parentNode; n && n.nodeType === 1 && win.getComputedStyle; n = n.parentNode) {
      if (/auto|scroll/.test(win.getComputedStyle(n).overflowY) && n.scrollHeight > n.clientHeight) return n;
    }
    return null;
  }
  // Höhe der Fläche auf einer rollenden Seite: Plan, Pfad und Tasten passen zusammen in den sichtbaren Bereich.
  var AROUND = 150; // Pfad (48), Tasten (64) und Abstände
  function pageHeight(stage) {
    var doc = stage.ownerDocument || win.document, sc = scroller(stage);
    var room = sc ? sc.clientHeight : (doc.documentElement && doc.documentElement.clientHeight) || 0;
    return room ? Math.max(170, Math.min(520, room - AROUND)) : 0;
  }

  // box an den oberen Rand rollen – nur den rollenden Bereich, denn scrollIntoView verschöbe auch den festen Rahmen.
  function show(box) {
    var sc = scroller(box);
    if (!sc) { if (box.scrollIntoView) box.scrollIntoView({ block: 'start' }); return; }
    if (sc.clientHeight < 300 && box.querySelector) box = box.querySelector('.spt') || box; // wenig Platz (Handy quer): gleich der Plan
    var r = sc.getBoundingClientRect(), f = r.width && sc.offsetWidth ? r.width / sc.offsetWidth : 1;
    sc.scrollTop += (box.getBoundingClientRect().top - r.top) / f - 8;
  }

  // pdhSitePlanTouch zeichnet die Ansicht v (pdhSitePlanView) als Fingerfläche in container: ein Finger schiebt, zwei
  // vergrößern, ein Tipp wählt. onTap(fläche) meldet die gemeinte Fläche; meint ein Tipp mehrere oder eine ohne sichtbare
  // Beschriftung, fragt „Welche?“ nach. opts: on = gewählte Anlage; pos = gemerkter Ausschnitt {k, x, y} (wird fortgeschrieben);
  // page = die Fläche steht auf einer rollenden Seite. Rückgabe: Leiste mit + − Ganz für den Aufrufer.
  function touch(container, v, onTap, opts) {
    opts = opts || {};
    var doc = container.ownerDocument || win.document;
    var pos = opts.pos || {}, iw = v.w || 4, ih = v.h || 3, box = null, dead = false;
    pos.k = pos.k || 1; pos.x = pos.x || 0; pos.y = pos.y || 0;
    var stage = make(doc, 'div', 'spt' + (opts.page ? ' spt-page' : ''));
    var world = make(doc, 'div', 'spt-world');
    var act = function (a) { return a.action === 'none' ? null : function () { onTap(a); }; };
    var drawn = shapes(world, v, act, false);
    stage.appendChild(world);
    container.appendChild(stage);
    var high = opts.page ? pageHeight(stage) : 0;
    if (high) stage.style.setProperty('--spt-h', high + 'px');
    if (opts.on && drawn.polys[opts.on]) drawn.polys[opts.on].forEach(function (p) { p.setAttribute('class', 'sp-area is-sel'); });
    if (!v.w || !v.h) drawn.img.addEventListener('load', function () { iw = drawn.img.naturalWidth || iw; ih = drawn.img.naturalHeight || ih; layout(); });

    var rects = {}, hidden = {};
    // Beschriftungen, die eine frühere überdecken würden, treten zurück (die Tastatur erreicht sie weiter)
    function tidy() {
      var placed = [];
      rects = {}; hidden = {};
      var tall = {}, nth = {};
      v.areas.forEach(function (a) {
        rects[a.id] = [];
        var ys = a.points.map(function (p) { return p[1] * box.h; });
        (tall[a.id] = tall[a.id] || []).push(Math.max.apply(null, ys) - Math.min.apply(null, ys));
        nth[a.id] = 0;
      });
      Object.keys(drawn.tags).forEach(function (id) {
        drawn.tags[id].forEach(function (tag) {
          var w = tag.offsetWidth || 0, h = tag.offsetHeight || 0, bh = tall[id][nth[id]++];
          // auf einer kleinen Fläche steht die Beschriftung darunter, sonst wäre die Fläche nicht zu sehen
          var down = bh < 1.5 * h ? (bh + h) / 2 + 3 : 0;
          tag.style.marginTop = down + 'px';
          var r = { x: parseFloat(tag.style.left) / 100 * box.w - w / 2, y: parseFloat(tag.style.top) / 100 * box.h - h / 2 + down, w: w, h: h };
          var hit = placed.some(function (p) { return r.x < p.x + p.w && p.x < r.x + r.w && r.y < p.y + p.h && p.y < r.y + r.h; });
          tag.classList.toggle('is-under', hit);
          if (hit) return;
          placed.push(r);
          rects[id].push(r);
        });
        hidden[id] = !rects[id].length;
      });
    }
    function layout() {
      var sw = stage.clientWidth, sh = stage.clientHeight;
      if (!sw || !sh) return;
      var old = box;
      box = fit(sw, sh, iw, ih, pos.k, pos.x, pos.y);
      pos.x = box.x; pos.y = box.y;
      world.style.width = box.w + 'px';
      world.style.height = box.h + 'px';
      world.style.transform = 'translate(' + box.x + 'px,' + box.y + 'px)';
      stage.classList.toggle('is-zoomed', pos.k > 1);
      if (!old || old.w !== box.w || old.h !== box.h) tidy();
      out.disabled = whole.disabled = pos.k <= 1;
      into.disabled = pos.k >= ZOOM_MAX;
    }
    var waiting = false;
    function soon() {
      if (waiting) return;
      waiting = true;
      (win.requestAnimationFrame || function (f) { f(); })(function () { waiting = false; layout(); });
    }
    // k-fach vergrößern; der Punkt (x, y) der Fläche bleibt, wo er ist
    function zoom(k, x, y) {
      k = Math.max(1, Math.min(ZOOM_MAX, k));
      var f = k / pos.k;
      pos.x = x - (x - pos.x) * f;
      pos.y = y - (y - pos.y) * f;
      pos.k = k;
      soon();
    }
    function mid(f) { return function () { zoom(pos.k * f, stage.clientWidth / 2, stage.clientHeight / 2); }; }

    var bar = make(doc, 'div', 'spt-bar');
    var out = press(doc, 'spt-btn', '−', mid(1 / 1.6)), into = press(doc, 'spt-btn', '+', mid(1.6));
    var whole = press(doc, 'spt-btn', T('Ganz'), function () { pos.k = 1; soon(); });
    out.setAttribute('aria-label', T('Verkleinern'));
    into.setAttribute('aria-label', T('Vergrößern'));
    whole.setAttribute('aria-label', T('Ganzen Plan zeigen'));
    [out, into, whole].forEach(function (b) { bar.appendChild(b); });

    // Nachfrage: ein Knopf je gemeinter Fläche
    function ask(list) {
      var over = make(doc, 'div', 'spt-ask');
      over.setAttribute('role', 'dialog');
      over.setAttribute('aria-label', T('Welche?'));
      var close = function () { over.remove(); };
      over.appendChild(make(doc, 'b', '', T('Welche?')));
      var rows = make(doc, 'div', 'spt-ask-list');
      list.forEach(function (a) { rows.appendChild(press(doc, 'spt-btn', a.name, function () { close(); onTap(a); })); });
      over.appendChild(rows);
      over.appendChild(press(doc, 'spt-btn spt-quiet', T('Abbrechen'), close));
      stage.appendChild(over);
      var first = rows.querySelector('button');
      if (first && first.focus) first.focus();
    }
    function tap(x, y) {
      if (!box) return;
      var hits = hit(v.areas, x - box.x, y - box.y, box.w, box.h, rects);
      if (hits.length === 1 && !hidden[hits[0].id]) onTap(hits[0]);
      else if (hits.length) ask(hits);
    }

    var fingers = {}, order = [], start = null, pinch = null;
    // Ort in der Fläche ab der Innenkante des Rahmens; die Seite kann vergrößert sein (--ui-scale). Das Rechteck der Seite
    // schließt den Rahmen ein, deshalb Faktor aus offsetWidth und danach clientLeft/clientTop abziehen.
    function at(e) {
      var r = stage.getBoundingClientRect(), f = r.width && stage.offsetWidth ? r.width / stage.offsetWidth : 1;
      return [(e.clientX - r.left) / f - (stage.clientLeft || 0), (e.clientY - r.top) / f - (stage.clientTop || 0)];
    }
    function two() {
      var a = fingers[order[0]], b = fingers[order[1]];
      return { d: Math.max(1, Math.sqrt(Math.pow(a[0] - b[0], 2) + Math.pow(a[1] - b[1], 2))), x: (a[0] + b[0]) / 2, y: (a[1] + b[1]) / 2 };
    }
    world.addEventListener('pointerdown', function (e) {
      if (e.button) return;
      if (order.length >= 2 || fingers[e.pointerId]) return;
      try { world.setPointerCapture(e.pointerId); } catch (err) { /* ohne Fang zählt, was auf der Fläche bleibt */ }
      fingers[e.pointerId] = at(e);
      order.push(e.pointerId);
      if (order.length === 1) { start = fingers[e.pointerId]; dead = false; } else { dead = true; pinch = two(); }
    });
    world.addEventListener('pointermove', function (e) {
      var was = fingers[e.pointerId];
      if (!was) return;
      var p = at(e);
      if (order.length === 1 && !dead && Math.abs(p[0] - start[0]) <= SLOP && Math.abs(p[1] - start[1]) <= SLOP) return;
      dead = true; // kein Tipp mehr
      fingers[e.pointerId] = p;
      if (order.length === 2) {
        var now = two();
        pos.x += now.x - pinch.x; pos.y += now.y - pinch.y;
        zoom(pos.k * now.d / pinch.d, now.x, now.y);
        pinch = now;
      } else {
        pos.x += p[0] - was[0]; pos.y += p[1] - was[1];
        soon();
      }
    });
    function lift(e, tapped) {
      if (!fingers[e.pointerId]) return;
      delete fingers[e.pointerId];
      order = order.filter(function (id) { return id !== e.pointerId; });
      pinch = null;
      if (tapped && !dead && !order.length) tap(start[0], start[1]);
    }
    world.addEventListener('pointerup', function (e) { lift(e, true); });
    world.addEventListener('pointercancel', function (e) { lift(e, false); });
    // Der Tipp ist mit dem Loslassen erledigt: der Klick, den der Browser danach an dieselbe Stelle schickt, träfe sonst die
    // Taste, die dort gerade erst erschienen ist („Welche?“, Kacheln der nächsten Ebene)
    world.addEventListener('touchend', function (e) { if (e.cancelable) e.preventDefault(); }, { passive: false });
    stage.addEventListener('wheel', function (e) {
      if (opts.page && !e.ctrlKey) return; // auf einer rollenden Seite rollt das Rad die Seite
      e.preventDefault();
      var p = at(e);
      zoom(pos.k * (e.deltaY < 0 ? 1.25 : 0.8), p[0], p[1]);
    }, { passive: false });
    if (win.ResizeObserver) new win.ResizeObserver(soon).observe(stage);
    layout();
    return { bar: bar, stage: stage };
  }

  // pdhSitePlan zeichnet die Ansicht in container; onPick(knoten) meldet die Auswahl {id, name}.
  // types: nur diese Arten sind wählbar (durchgehen kann man alle).
  // opts (Terminal, terminal_siteplan.go): touch = Fingerfläche; root = oberste Anlage – ohne Plan darüber gibt es keine Ebene
  // darüber; start = Ebene für den Anfang; top = Name des Plans darüber.
  function sitePlan(container, tree, plans, onPick, types, focus, opts) {
    opts = opts || {};
    var doc = container.ownerDocument;
    if (opts.root) { var rp = path(tree, opts.root); tree = rp ? [rp[rp.length - 1]] : []; }
    var above = !opts.root || !!planOf(plans, '');
    var current = start(tree, focus) || opts.start || '', places = {};
    // Terminal: hat nur eine Unteranlage einen Plan, beginnt die Ansicht dort; mehrere stehen zur Auswahl (draw).
    // Es zählen nur Pläne, auf denen sich etwas wählen lässt; ohne einen bleibt die Liste.
    var below = opts.root && !above && !planOf(plans, opts.root) ? usable(tree, plans, types).filter(function (p) { return path(tree, p.node); }) : [];
    if (below.length === 1 && (!current || current === opts.root)) current = below[0].node;

    function el(tag, cls, text) { return make(doc, tag, cls, text); }
    function button(cls, text, on) { return press(doc, cls, text, on); }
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

    function draw() {
      var v = view(tree, plans, current, types);
      if (!v.current && !above && tree.length) v = view(tree, plans, tree[0].id, types);
      current = v.current;
      container.textContent = '';
      var wrap = el('div', 'sp-view' + (opts.touch ? ' spt-view' : ''));
      container.appendChild(wrap); // zuerst: die Fingerfläche misst beim Zeichnen
      var crumbs = el('nav', 'sp-crumbs');
      crumbs.setAttribute('aria-label', T('Pfad'));
      if (above) crumbs.appendChild(button('btn btn-small', opts.top || T('Gelände'), v.current ? function () { go(''); } : null));
      v.path.forEach(function (p, i) {
        if (above || i) crumbs.appendChild(el('span', 'sp-sep', '›'));
        crumbs.appendChild(button('btn btn-small', p.name, i < v.path.length - 1 ? function () { go(p.id); } : null));
      });
      if (v.here) crumbs.appendChild(button('btn btn-small btn-primary sp-here', T('Diese auswählen'), function () { onPick(v.node); }));
      wrap.appendChild(crumbs);

      if (v.image && opts.touch) {
        var host = el('div', 'spt-host');
        wrap.appendChild(host);
        var t = touch(host, v, function (a) { var on = run(a); if (on) on(); }, { page: true, pos: places[v.current] = places[v.current] || {} });
        wrap.appendChild(t.bar);
      } else if (v.image) {
        var canvas = el('div', 'sp-canvas');
        shapes(canvas, v, run, true);
        wrap.appendChild(canvas);
      }
      if (below.length > 1 && v.current === opts.root) {
        wrap.appendChild(el('div', 'sp-rest-title', T('Lageplan')));
        var picks = el('div', 'sp-plans');
        below.forEach(function (p) {
          var way = path(tree, p.node).slice(1).map(function (n) { return n.name; }).join(' › ');
          picks.appendChild(button('btn', way, function () { go(p.node); }));
        });
        wrap.appendChild(picks);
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
  win.pdhSitePlanUsable = usable;
  win.pdhSitePlanReady = ready;
  win.pdhSitePlanTree = treeOf;
  win.pdhSitePlanHit = hit;
  win.pdhSitePlanFit = fit;
  win.pdhSitePlanTouch = touch;
  win.pdhSitePlanShow = show;
})(window);

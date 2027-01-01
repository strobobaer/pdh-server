// Zeichenfläche des Ausfüllformulars (Gemeinsamer Designer, Profil Formular, Paket 4, 0.82.355).
// Die Seite /design/d/{id}/edit lädt für Ausfüllformulare den Kern (pdh-designer.js); dieses Skript
//   - registriert die Objektarten des Formulars (Eingabeobjekte in.*, Feld, Kasten, Unterschriftslinien, Tabelle …),
//   - hält die Seiten (Seitenarten), Kopf und Fuß des Masters und baut je Ansicht eine Fläche in mm,
//   - baut Werkzeuge, Eigenschaften, Bezug des Formulars, Objektliste, Prüfliste und das Speichern in den Entwurf.
// Die Definition kommt und geht als Objekte des Protokoll-Modells (Schriftgröße für die Fläche in mm; der Server rechnet zurück).
// Alle Texte kommen über T() (Datenblock df-t der Seite, sonst pdhT). Keine Vorlagen-Syntax in dieser Datei.
(function (G) {
  'use strict';

  var PT = 25.4 / 72;
  var IN_TYPES = ['in.text', 'in.number', 'in.date', 'in.choice', 'in.check', 'in.photo', 'in.sign', 'in.ref'];
  var PLAIN_TYPES = ['text', 'field', 'table', 'line', 'box', 'signature'];
  var OTHER_TYPES = ['photos', 'kpi', 'image', 'docheader', 'history', 'pagenumber', 'date'];
  var KEY_BASE = { 'in.text': 'text', 'in.number': 'zahl', 'in.date': 'datum', 'in.choice': 'auswahl', 'in.check': 'haken', 'in.photo': 'foto', 'in.sign': 'unterschrift', 'in.ref': 'bezug' };
  var MAX_PAGES = 50; // wie designFormMaxPages
  var KEY_RE = /^[a-z][a-z0-9_]{0,39}$/;

  function r2(v) { return Math.round(v * 100) / 100; }
  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }
  function copy(v) { return JSON.parse(JSON.stringify(v)); }
  function clamp(v, a, b) { return Math.max(a, Math.min(b, v)); }

  // ---------- reine Hilfen (wie documents_edit.go / fill.go; der Go-Test und der Node-Test prüfen sie) ----------

  // Neue Schlüsselkennung: Grundname, bei Belegung mit _2, _3 … (wie document.NewInput).
  function newKey(type, taken) {
    var base = KEY_BASE[type] || 'feld', key = base;
    for (var i = 2; taken && taken[key]; i++) key = base + '_' + i;
    return key;
  }
  // Ein neues Eingabeobjekt mit Vorgaben (wie document.NewInput).
  function newInput(type, taken, labels) {
    var inp = { key: newKey(type, taken), label: (labels && labels[type]) || '' };
    if (type === 'in.choice') inp.options = ['Ja', 'Nein'];
    if (type === 'in.photo') inp.max_photos = 1;
    if (type === 'in.ref') inp.ref = 'asset';
    return inp;
  }
  // Vorgabehöhe in mm (wie docInputHeight).
  function inputHeight(type, inp) {
    switch (type) {
      case 'in.text': return inp && inp.multiline ? 22 : 11;
      case 'in.check': return 8;
      case 'in.choice': return 7 + 5 * Math.max((inp && inp.options ? inp.options.length : 0), 1);
      case 'in.photo': return 32;
      case 'in.sign': return 24;
    }
    return 11;
  }
  function bottomOf(els) { return (els || []).reduce(function (m, o) { return Math.max(m, o.y + o.h); }, 0); }
  // Wie viele Seitenhöhen braucht die Fläche, damit alle Objekte darauf liegen (mindestens 1)?
  function extFor(els, bodyH) { return Math.max(1, Math.ceil((bottomOf(els) - 0.001) / Math.max(bodyH, 1))); }
  // Hat sich die Lage eines Objekts einer Seite gegenüber dem Stand beim Öffnen geändert, oder steht ein neues Objekt oberhalb eines
  // früheren? Dann folgt die Reihenfolge der Objekte ihrer Lage (sonst bleibt sie, wie sie war: ein neues Feld unten ändert nichts).
  function geomChanged(orig, els) {
    var maxY = -Infinity;
    for (var i = 0; i < els.length; i++) {
      var o = els[i], g = orig[o.id];
      if (g) { if (Math.abs(g.x - o.x) > 0.001 || Math.abs(g.y - o.y) > 0.001) return true; } else if (o.y + 0.5 < maxY) return true;
      maxY = Math.max(maxY, o.y);
    }
    return false;
  }
  // Objekt für den Server: nichts, was der Server nicht kennt (Name, Drehung, ausgeblendet, Gruppe bleiben auf der Fläche).
  function toWire(o) {
    var w = copy(o);
    delete w.name; delete w.rot; delete w.hidden; delete w.group; delete w.fixed;
    if (!w.locked) delete w.locked;
    return w;
  }
  function parseColumns(s) {
    var out = [];
    String(s || '').replace(/\r/g, '').split('\n').forEach(function (line) {
      if (!line.trim()) return;
      var p = line.split('|');
      out.push({ key: (p[0] || '').trim(), title: (p[1] || '').trim(), w: Number(String(p[2] || '0').replace(',', '.')) || 0, align: (p[3] || '').trim() });
    });
    return out;
  }
  function columnsText(cols) { return (cols || []).map(function (c) { return [c.key, c.title, c.w, c.align || ''].join('|'); }).join('\n'); }

  // Unveränderte Objekte gehen wörtlich zurück: Die Fläche rundet und ergänzt Angaben, der Server sähe sonst eine Änderung –
  // an einem gesperrten Objekt ein Fehler, in einer Ableitung eine ungewollte Abweichung. before: die geladenen Objekte,
  // loaded: die Fläche direkt nach dem Laden, now: die Fläche jetzt.
  function plain(o) { var c = copy(o); delete c.z; return JSON.stringify(c); }
  function keepOriginals(before, loaded, now) {
    var src = {}, was = {};
    (before || []).forEach(function (o) { if (o.id) src[o.id] = o; });
    (loaded || []).forEach(function (o) { was[o.id] = plain(o); });
    return (now || []).map(function (o) { return src[o.id] && was[o.id] === plain(o) ? copy(src[o.id]) : copy(o); });
  }
  // Reihenfolge der Ebenen, wie der Kern sie beim Laden herstellt (sortByZ): nach z, ohne z zählt der Platz in der Liste.
  function layerOrder(list) {
    return list.map(function (o, i) { return { o: o, i: i, z: typeof o.z === 'number' ? o.z : i }; })
      .sort(function (a, b) { return a.z - b.z || a.i - b.i; }).map(function (e) { return e.o; });
  }
  // Ebenen festhalten: list geht in dieser Reihenfolge an den Server, want (dieselben Objekte) ist die Reihenfolge der Ebenen auf
  // der Fläche. Passt sie nach dem Laden nicht, bekommen möglichst wenige Objekte ein neues z; gesperrte nur, wenn es anders
  // nicht geht, von der Firmenvorlage gesperrte (fixed) nie. z = 0 speichert der Server nicht, deshalb kommt es nicht vor.
  function withLayers(list, want, fixed) {
    function pos(o) { return list.indexOf(o); }
    function zOf(o) { return typeof o.z === 'number' && o.z !== 0 ? o.z : pos(o); }
    function run(dir, free) {
      var z = new Map(), n = 0, prev = null, seq = dir > 0 ? want : want.slice().reverse();
      seq.forEach(function (o, k) {
        var cur = { z: zOf(o), i: pos(o) };
        if (free(o)) {
          var lo = prev && dir * (cur.z - prev.z || cur.i - prev.i) < 0, hi = null;
          for (var j = k + 1; j < seq.length && !hi; j++) if (!free(seq[j])) hi = { z: zOf(seq[j]), i: pos(seq[j]) };
          // Zu tief: hinter den Vorgänger. Zu hoch: vor das nächste feste Objekt, das selbst stehen bleibt.
          var next = lo ? prev : (hi && dir * (cur.z - hi.z || cur.i - hi.i) > 0 ? hi : null);
          if (next) {
            var step = lo ? dir : -dir;
            cur.z = next.z + (step * (cur.i - next.i) > 0 ? 0 : step);
            if (cur.z === 0) cur.z = step;
            z.set(o, cur.z); n++;
          }
        }
        prev = cur;
      });
      var out = list.map(function (o) { if (!z.has(o)) return o; var c = copy(o); c.z = z.get(o); return c; });
      var back = layerOrder(out.map(function (o) { var c = Object.assign({}, o, { at: o }); if (!c.z) delete c.z; return c; }));
      return { n: n, out: out, ok: back.every(function (c, i) { return c.at === out[pos(want[i])]; }) };
    }
    function isFixed(o) { return !!(o.fixed || (o.id && own(fixed || {}, o.id))); }
    var best = null;
    [function (o) { return !isFixed(o) && !o.lock; }, function (o) { return !isFixed(o); }].forEach(function (free) {
      if (best && best.ok) return;
      [run(1, free), run(-1, free)].forEach(function (r) { if (!best || (r.ok && (!best.ok || r.n < best.n))) best = r; });
    });
    return best.out;
  }
  // Die Reihenfolge, die der Server beim Ordnen nach der Lage herstellt (reflowByPosition: Zeilen von 2 mm, links vor rechts).
  function sortLikeServer(list) {
    return list.map(function (o, i) { return { o: o, i: i }; }).sort(function (a, b) {
      var ra = Math.floor(a.o.y / 2), rb = Math.floor(b.o.y / 2);
      return ra !== rb ? ra - rb : (a.o.x !== b.o.x ? a.o.x - b.o.x : a.i - b.i);
    }).map(function (e) { return e.o; });
  }
  // Woher eine Kopie der Gestaltung src Hintergrund und Schrift hat: von der letzten gespeicherten in der Kette. src selbst kann noch
  // ungespeichert sein und vor dem Speichern wieder entfernt werden.
  function copySource(src) { return src.from || src.key; }
  // Stehen ab Seite i Objekte der Firmenvorlage? Sie gehören zu ihrer Seitennummer; davor darf keine Seite dazukommen oder wegfallen.
  function pinnedFrom(pages, i, fixed) {
    return pages.slice(i).some(function (p) { return p.some(function (o) { return !!(o.lock || o.fixed || (o.id && own(fixed || {}, o.id))); }); });
  }
  // Kopie der Liste für die Fläche; was die Firmenvorlage sperrt (ids), ist dort fest.
  function markFixed(list, ids) {
    return (list || []).map(function (o) { var c = copy(o); if (o.id && own(ids || {}, o.id)) { c.fixed = true; c.locked = true; } return c; });
  }
  // Freier Name für eine neue Seitengestaltung.
  function newMasterKey(masters) {
    var used = {};
    (masters || []).forEach(function (m) { used[m.key] = true; });
    var i = (masters || []).length + 1;
    while (used['master-' + i]) i++;
    return 'master-' + i;
  }

  // Der Wiederholbereich, in dem das Objekt ganz liegt (wie protocol.RepeatOf), sonst null.
  var REPEAT_KIDS = ['text', 'field', 'kpi', 'image', 'line', 'box'];
  function repeatOwner(list, o) {
    if (REPEAT_KIDS.indexOf(o.type) < 0) return null;
    for (var i = 0; i < list.length; i++) {
      var f = list[i];
      if (f.type === 'repeat' && o.x >= f.x - 0.01 && o.y >= f.y - 0.01 && o.x + o.w <= f.x + f.w + 0.01 && o.y + o.h <= f.y + f.h + 0.01) return f;
    }
    return null;
  }
  // „Alle Seiten drucken“ nach „Seite hinzufügen“: Aus einer Seite werden zwei – dann ist der Druck beider gemeint. Bei Dokumenten,
  // die schon mehrere Seiten hatten, bleibt die Wahl.
  function allPagesAfterAdd(before, all) { return before === 1 ? true : all; }

  // Seite i samt Inhalt kopieren; die Kopie steht dahinter. Sie bekommt keine Objektkennungen und je Eingabeobjekt eine neue
  // Schlüsselkennung (taken: schon belegte), Bedingungen innerhalb der Seite folgen den neuen Kennungen.
  function copyPage(state, i, taken, unlock) {
    var used = {}, renamed = {};
    Object.keys(taken || {}).forEach(function (k) { used[k] = true; });
    var page = copy(state.pages[i]);
    page.forEach(function (o) {
      delete o.id;
      if (unlock) { delete o.lock; delete o.locked; delete o.fixed; } // Ableitung: die Kopie ist ein eigenes, freies Objekt
      if (!o.input) return;
      var key = newKey(o.type, used);
      used[key] = true;
      if (o.input.key) renamed[o.input.key] = key;
      o.input.key = key;
    });
    page.forEach(function (o) {
      var si = o.input && o.input.show_if;
      if (si && own(renamed, si.key)) si.key = renamed[si.key];
    });
    var pages = state.pages.slice(), ext = [], when = [];
    pages.splice(i + 1, 0, page);
    for (var j = 0; j < pages.length; j++) {
      var from = j <= i ? j : j - 1;
      ext.push(state.ext[from]);
      when.push((state.when || [])[from] || '');
    }
    if (i === 0) when[1] = ''; // wie auf der ersten Seite: keine Bedingung
    return { pages: pages, ext: ext, when: when };
  }

  // Was die Fläche bei Dokumenten annimmt; der Wiederholbereich hat eine eigene Zeichnung und steht deshalb in keiner der beiden Listen.
  // Seitenbedingungen nach dem Entfernen der Seite i; die neue erste Seite wird immer gedruckt.
  function dropWhen(list, i) { var out = list.slice(); out.splice(i, 1); if (out.length) out[0] = ''; return out; }
  // Gruppierung ändern: ohne Gruppe gibt es keine Zwischensumme; eine neue Quelle hat andere Spalten.
  function groupPatch(key, value) {
    var p = {}; p[key] = value || undefined;
    if (key === 'source') { p.group_by = undefined; p.group_sum = undefined; }
    if (key === 'group_by' && !value) p.group_sum = undefined;
    return p;
  }
  function docTypes() { return PLAIN_TYPES.concat(OTHER_TYPES, 'repeat'); }
  // Objektarten im Inhalt, die es neben den Grundknöpfen der Werkzeugleiste gibt. Kopf und Fuß haben Seitenzahl und Datum schon.
  // Dem Formular fehlen Tabellen, Bilder und Fotos als Quelle, deshalb weder Wiederholbereich noch Bild noch Fotoreihe.
  function extraTools(profile, part, hasFields) {
    if (part !== 'body') return [];
    var out = profile === 'doc' ? [] : (hasFields ? ['kpi'] : []).concat('history', 'docheader');
    return out.concat('pagenumber', 'date');
  }
  // „Nur, wenn“ und „Ohne Inhalt weglassen“: was der PDF-Zeichner ausblenden kann.
  function condProps(profile, type) { return ['text', 'field', 'table', 'photos', 'kpi'].indexOf(type) >= 0 ? ['when', 'hide_empty'] : []; }
  // Wer eine Breite mitgibt (Text, Linie: volle Breite), beginnt am linken Rand – sonst griffe die Vorgabe x = 10 % der
  // Zeichnung und das Objekt ragte rechts über die Seite hinaus (Server: „Das Objekt liegt außerhalb der Seite“).
  function leftAligned(base) { if (base.w && !own(base, 'x')) base.x = 0; return base; }

  // Format umstellen (wie document.reformatList; beide prüfen testdata/reformat.json): Lage und Breite im Verhältnis der nutzbaren
  // Breiten, auf Hundertstel nach unten. Höhen, Kennungen, Reihenfolge und Ebenen bleiben, nichts ragt rechts über den Rand.
  function mmDown(v) { return Math.floor(v * 100 + 1e-4) / 100; }
  function reformatList(list, from, to, keep) {
    var out = copy(list || []);
    if (!(from > 0) || !(to > 0) || from === to) return out;
    var f = to / from;
    // Was ganz oder fast ganz rechts neben der Seite läge, rückt nach innen; was eine Breite hatte, behält eine.
    function span(x, w, limit) {
      var l = Math.min(mmDown(x * f), limit), width = r2(Math.min(mmDown((x + w) * f), limit) - l), full = Math.max(mmDown(w * f), 0.01);
      if (!(w > 0)) return [l, width];
      if ((x + w) * f > limit + 0.01 && width < Math.min(full, 1)) { width = Math.min(full, limit); l = r2(limit - width); }
      else if (width <= 0) { width = 0.01; l = Math.min(l, r2(limit - width)); }
      return [l, width];
    }
    var fixed = keepSet(list, keep);
    out.forEach(function (o, i) {
      if (fixed[i]) return;
      var e = list[i], p = span(e.x, e.w, to);
      o.x = p[0]; o.w = p[1];
      var at = 0;
      (o.columns || []).forEach(function (c, j) { var w = e.columns[j].w || 0; if (w) c.w = span(at, w, Infinity)[1]; at += w; }); // breiter als die Seite bleibt breiter: keine Spalte verschwindet
      if (o.type === 'repeat' && e.gap > 0) o.gap = mmDown(e.gap * f);
    });
    // Wiederholbereiche mit mehreren Spalten: Rundungsreste gehen zulasten des Abstands, notfalls der Breite.
    out.forEach(function (r, i) {
      if (r.type !== 'repeat' || !(r.cols > 1) || fixed[i]) return;
      var gap = r.gap || 0, room = mmDown((to - r.x - r.cols * r.w) / (r.cols - 1));
      if (gap > 0 && gap > room) { gap = Math.max(room, 0); r.gap = gap; }
      var w = mmDown((to - r.x - (r.cols - 1) * gap) / r.cols);
      if (!(r.w > w) || !(w > 0)) return;
      r.w = w;
      out.forEach(function (o, j) {
        if (repeatOwner(list, list[j]) !== list[i] || o.x + o.w <= r.x + w) return;
        o.x = Math.min(o.x, r.x + w); o.w = r2(r.x + w - o.x);
        if (o.w <= 0 && list[j].w > 0) { o.x = r2(r.x + w - 0.01); o.w = 0.01; } // lag ganz neben der gekürzten Spalte
      });
    });
    return out;
  }
  // Was beim Umrechnen wörtlich bleibt (Platz in der Liste): Objekte aus keep und alles, was mit ihnen in einem Wiederholbereich steht.
  function keepSet(list, keep) {
    var out = {}, frames = [];
    list.forEach(function (o) {
      if (!(o.fixed || (o.id && own(keep || {}, o.id)))) return;
      var f = o.type === 'repeat' ? o : repeatOwner(list, o);
      if (f) frames.push(f);
    });
    list.forEach(function (o, i) {
      var f = o.type === 'repeat' ? o : repeatOwner(list, o);
      if (o.fixed || (o.id && own(keep || {}, o.id)) || (f && frames.indexOf(f) >= 0)) out[i] = true;
    });
    return out;
  }
  // Der Stand beim Öffnen (geomChanged) nach dem Umrechnen: Umgerechnet ist nicht verschoben, sonst ordnete das Speichern die Objekte um.
  function movedOrigin(orig, before, after) {
    var out = {};
    Object.keys(orig).forEach(function (id) { out[id] = orig[id]; });
    before.forEach(function (p, pi) {
      p.forEach(function (o, i) { var g = orig[o.id]; if (g && Math.abs(g.x - o.x) <= 0.001) out[o.id] = { x: after[pi][i].x, y: g.y }; });
    });
    return out;
  }
  // Hin und zurück rundet zweimal. formatMemo merkt sich die Maße vor dem Umstellen (key: das Format davor); formatBack setzt sie beim
  // Zurückstellen wieder ein, wo seitdem niemand Lage oder Breite geändert hat – sonst entstünde in einer Ableitung eine Abweichung.
  function eachObject(st, fn) { st.masters.forEach(function (m) { m.header.concat(m.footer).forEach(fn); }); st.pages.forEach(function (p) { p.forEach(fn); }); }
  function across(o) { return { x: o.x, w: o.w, gap: o.gap, cols: (o.columns || []).map(function (c) { return c.w; }) }; }
  function formatMemo(key, before, after) {
    var was = {}, is = {};
    eachObject(before, function (o) { if (o.id) was[o.id] = across(o); });
    eachObject(after, function (o) { if (o.id) is[o.id] = across(o); });
    return { key: key, was: was, is: is };
  }
  function formatBack(memo, now, next) {
    var same = {};
    eachObject(now, function (o) { if (o.id && own(memo.is, o.id) && own(memo.was, o.id) && JSON.stringify(memo.is[o.id]) === JSON.stringify(across(o))) same[o.id] = memo.was[o.id]; });
    eachObject(next, function (o) {
      var g = o.id && own(same, o.id) ? same[o.id] : null;
      if (!g) return;
      o.x = g.x; o.w = g.w;
      if (g.gap !== undefined) o.gap = g.gap;
      (o.columns || []).forEach(function (c, i) { if (g.cols[i] !== undefined) c.w = g.cols[i]; });
    });
    return next;
  }
  // Der ganze Stand in einem anderen Format. from, to: Seitenbreiten; keep: Kennungen, die die Firmenvorlage sperrt; keepMasters: Kopf
  // und Fuß sind gesperrt; toH: Höhe der neuen Seite. Liefert null, wenn etwas Festes nicht passt (wie document.LockedOverflow) – dann
  // bleibt das Format. Text und Tabellen laufen auf der nächsten Seite weiter, alles andere braucht seine Höhe auf einer Seite.
  function reformatState(st, from, to, keep, keepMasters, toH) {
    var fits = true, rest = {};
    function list(l, m, h) {
      var fixed = keepSet(l, keep), room = r2(to - 2 * m), out = reformatList(l, r2(from - 2 * m), room, keep);
      out.forEach(function (o, i) { var n = Math.max(o.cols || 1, 1); if (fixed[i] && o.x + n * o.w + (n - 1) * (o.gap || 0) > room + 0.01) fits = false;
        if (fixed[i] && h !== undefined && ['text', 'table', 'repeat'].indexOf(o.type) < 0 && o.h > h + 0.01) fits = false; });
      return out;
    }
    var margin = {};
    var masters = st.masters.map(function (m) {
      var c = copy(m);
      margin[m.key] = m.margin;
      if (toH) rest[m.key] = r2(toH - 21 - (m.headerH || 0) - (m.footerH || 0));
      if (keepMasters) {
        if (toH && (m.headerH || 0) + (m.footerH || 0) > toH - 20) fits = false;
        m.header.concat(m.footer).forEach(function (o) { if (o.x + o.w > to - 2 * m.margin + 0.01) fits = false; });
      } else { c.header = list(m.header, m.margin); c.footer = list(m.footer, m.margin); }
      return c;
    });
    var pages = st.pages.map(function (p, i) { return list(p, margin[st.pm[i]] || 0, rest[st.pm[i]]); });
    return fits ? { masters: masters, pages: pages } : null;
  }

  // „Zur Prüfung“ aus dem Menüband: eingereicht wird nur der gespeicherte Stand.
  function submitStep(dirty, saving, doc, rev) {
    if (dirty || saving) return { msg: 'Bitte zuerst speichern.' };
    return { url: '/documents/' + encodeURIComponent(doc) + '/revisions/' + encodeURIComponent(rev) + '/submit?back=design' };
  }
  // „Freigeben“ aus dem Menüband: einreichen und freigeben in einem Schritt, ebenfalls nur mit dem gespeicherten Stand.
  function releaseStep(dirty, saving, doc, rev, stamp) {
    if (dirty || saving) return { msg: 'Bitte zuerst speichern.' };
    return { url: '/documents/' + encodeURIComponent(doc) + '/revisions/' + encodeURIComponent(rev) + '/submit-release', fields: { back: 'design', stand: stamp || '' } };
  }
  var pure = { releaseStep: releaseStep, formatMemo: formatMemo, formatBack: formatBack, reformatList: reformatList, reformatState: reformatState, movedOrigin: movedOrigin, layerOrder: layerOrder, withLayers: withLayers, sortLikeServer: sortLikeServer, copySource: copySource, pinnedFrom: pinnedFrom, keepOriginals: keepOriginals, markFixed: markFixed, newMasterKey: newMasterKey, submitStep: submitStep, copyPage: copyPage, extraTools: extraTools, condProps: condProps, dropWhen: dropWhen, groupPatch: groupPatch, leftAligned: leftAligned, docTypes: docTypes, repeatOwner: repeatOwner, allPagesAfterAdd: allPagesAfterAdd, PT: PT, newKey: newKey, newInput: newInput, inputHeight: inputHeight, bottomOf: bottomOf, extFor: extFor,
    geomChanged: geomChanged, toWire: toWire, parseColumns: parseColumns, columnsText: columnsText, IN_TYPES: IN_TYPES, KEY_RE: KEY_RE };
  G.PDHFormDesigner = pure;
  // Namen in der Objektliste: Art und Inhalt; gleiche Namen bekommen eine laufende Nummer.
  // nameOf(liste, schlüssel) übersetzt Feld- und Tabellenschlüssel in ihre Anzeigenamen.
  function outlineNames(objs, typeLabel, nameOf) {
    var names = (objs || []).map(function (o) {
      var what = o.input ? o.input.label : o.type === 'text' ? String(o.text || '').replace(/\{([^{}]*)\}/g, function (m, k) { return '{' + nameOf('fields', k) + '}'; }) : o.field ? nameOf('fields', o.field) : o.source ? nameOf('tables', o.source) : '';
      what = String(what || '').replace(/\s+/g, ' ').trim();
      if (!o.input && what.length > 24) what = what.slice(0, 24) + '…';
      return typeLabel(o.type) + (what ? ': ' + what : '');
    });
    var total = {}, seen = {};
    names.forEach(function (n) { total['$' + n] = (total['$' + n] || 0) + 1; });
    return names.map(function (n) {
      if (total['$' + n] < 2) return n;
      seen['$' + n] = (seen['$' + n] || 0) + 1;
      return n + ' (' + seen['$' + n] + ')';
    });
  }
  pure.outlineNames = outlineNames;

  if (typeof module === 'object' && module && module.exports) module.exports = pure;

  // ---------- Oberfläche (nur auf der Seite der Zeichenfläche) ----------

  if (typeof document === 'undefined' || !document.getElementById('df-boot')) return;

  var DFT = {};
  try { DFT = JSON.parse(document.getElementById('df-t').textContent) || {}; } catch (e) { DFT = {}; }
  var baseT = typeof G.pdhT === 'function' ? G.pdhT : function (k) { return k; };
  function T(k) { return own(DFT, k) && DFT[k] ? DFT[k] : baseT(k); }
  G.pdhT = T;
  var B = JSON.parse(document.getElementById('df-boot').textContent);
  var K = G.PDHDesigner;
  if (!K) return;
  // Schriften des Dokuments: feste mit ihrer CSS-Angabe, importierte („f…“) lädt pdh-slide-draw.js erst bei Benutzung vom PDH.
  var FONT_CSS = {};
  (B.fonts || []).forEach(function (f) {
    var css = f.css || (G.pdhSlideDraw && G.pdhSlideDraw.addFont ? G.pdhSlideDraw.addFont(f.key) : '');
    if (css) FONT_CSS[f.key] = css;
  });
  // Paket 5: dieselbe Zeichenfläche gestaltet Protokolle und Scheine (profile doc): keine Eingabeobjekte, keine Bezüge, dafür Kennzahl,
  // Bild, Fotoreihe, Historie, Dokumentenkopf und der Dokumentenkopf des Dokuments.
  var DOC = B.profile === 'doc';
  var ALLOWED = {};
  (B.elements || []).forEach(function (t) { ALLOWED[t] = true; });
  function allowed(t) { return !DOC || !!ALLOWED[t]; }

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function btn(label, icon, fn, title) {
    var b = el('button', 'btn btn-small');
    b.type = 'button';
    if (icon) { var i = el('i', 'ti ' + icon); i.setAttribute('aria-hidden', 'true'); b.appendChild(i); b.appendChild(document.createTextNode(' ')); }
    b.appendChild(el('span', 'df-l', label));
    b.title = title ? label + ' – ' + title : label; // im Menüband stehen nur die Symbole
    b.addEventListener('click', fn);
    return b;
  }

  var PALETTE = {};
  (B.palette || []).forEach(function (p) { PALETTE[p.type] = p; });
  var FIELD_LABEL = {};
  (B.fields || []).forEach(function (f) { FIELD_LABEL[f.key] = f.label; });
  var REF_LABEL = {};
  (B.refTargets || []).forEach(function (f) { REF_LABEL[f.key] = f.label; });
  var TYPE_LABEL = { text: 'Text', field: 'Feld', table: 'Tabelle', line: 'Linie', box: 'Kasten', signature: 'Unterschriftslinien', photos: 'Fotoreihe', kpi: 'Kennzahl',
    repeat: 'Wiederholbereich', image: 'Bild', docheader: 'Dokumentenkopf', history: 'Änderungshistorie', pagenumber: 'Seitenzahl', date: 'Datum' };
  function typeLabel(t) { return PALETTE[t] ? PALETTE[t].label : T(TYPE_LABEL[t] || 'Objekt'); }

  // ---------- Zeichner ----------

  var INK = '#000', PAPER = '#fff', SOFT = '#666', RULE = '#999';
  function sampleOf(key) { return own(FIELD_LABEL, key) ? '{' + FIELD_LABEL[key] + '}' : '{' + key + '}'; }
  function paper(e) { e.style.background = PAPER; e.style.color = INK; e.style.overflow = 'hidden'; }
  function label(parent, ctx, text, bold) {
    var d = el('div', null, text);
    d.style.cssText = 'font-size:' + ctx.len(2.8) + ';line-height:1.15;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;' + (bold ? 'font-weight:700;' : '');
    parent.appendChild(d);
    return d;
  }
  function inputLabel(key) { // Beschriftung statt Schlüssel, solange das Feld bekannt ist
    var r = key;
    if (S && S.pages) liveInputs().forEach(function (o) { if (o.input.key === key && o.input.label) r = o.input.label; });
    return r;
  }
  function drawInput(e, o, ctx) {
    var inp = o.input || {}, t = o.type, lab = (inp.label || T('Ohne Beschriftung')) + (inp.required ? ' *' : '');
    paper(e);
    e.style.border = ctx.len(0.25) + ' solid ' + RULE;
    e.style.padding = ctx.len(0.8);
    if (t === 'in.check') { label(e, ctx, '☐ ' + lab, false); return; }
    label(e, ctx, lab, true);
    var hint = null;
    if (t === 'in.text') hint = inp.multiline ? T('Text, mehrere Zeilen') : T('Text');
    else if (t === 'in.number') hint = T('Zahl') + (inp.unit ? ' [' + inp.unit + ']' : '');
    else if (t === 'in.date') hint = T('TT.MM.JJJJ');
    else if (t === 'in.photo') hint = T('Foto (bis zu {n})').replace('{n}', String(inp.max_photos || 1));
    else if (t === 'in.sign') hint = (inp.counter ? T('Unterschrift mit Gegenzeichnung') : T('Unterschrift'));
    else if (t === 'in.ref') hint = T('Bezug: {ziel}').replace('{ziel}', REF_LABEL[inp.ref] || inp.ref || '');
    if (t === 'in.choice') {
      (inp.options || []).forEach(function (op) { label(e, ctx, (inp.multi ? '☐ ' : '○ ') + op, false).style.color = SOFT; });
    } else if (hint) {
      var h = label(e, ctx, hint, false); h.style.color = SOFT;
      if (t === 'in.text' || t === 'in.number' || t === 'in.date') { var l = el('div'); l.style.cssText = 'border-bottom:' + ctx.len(0.2) + ' solid ' + RULE + ';height:' + ctx.len(3.2); e.appendChild(l); }
    }
    if (inp.show_if) { var c = label(e, ctx, T('nur wenn {feld}').replace('{feld}', inputLabel(inp.show_if.key)), false); c.style.color = SOFT; c.style.fontStyle = 'italic'; }
  }
  IN_TYPES.forEach(function (t) {
    K.register(t, {
      label: (PALETTE[t] && PALETTE[t].label) || t,
      defaults: function (p) { return { x: 0, y: 0, w: p.w, h: inputHeight(t, null), style: {} }; },
      draw: drawInput
    });
  });
  K.register('field', {
    label: 'Feld',
    defaults: function (p) { return { x: 0, y: 0, w: p.w / 2, h: 6, text: T('Bezeichnung'), field: B.fields && B.fields[0] ? B.fields[0].key : '', style: { size: r2(10 * PT) } }; },
    draw: function (e, o, ctx) { paper(e); ctx.applyTextStyle(e, o.style, ctx); e.style.whiteSpace = 'nowrap'; e.textContent = (o.text ? o.text + ' ' : '') + sampleOf(o.field); }
  });
  K.register('box', {
    label: 'Kasten',
    defaults: function (p) { return { x: 0, y: 0, w: p.w, h: 20, style: { border: 0.3 } }; },
    draw: function (e, o, ctx) { e.style.background = 'transparent'; e.style.border = ctx.len(o.style && o.style.border > 0 ? o.style.border : 0.3) + ' solid ' + INK; }
  });
  K.register('signature', {
    label: 'Unterschriftslinien',
    defaults: function (p) { return { x: 0, y: 0, w: p.w, h: 18, text: T('Erstellt|Geprüft'), style: {} }; },
    draw: function (e, o, ctx) {
      paper(e);
      var names = String(o.text || '').split('|'), row = el('div'), i;
      row.style.cssText = 'display:flex;gap:' + ctx.len(4) + ';height:100%;align-items:flex-end';
      for (i = 0; i < names.length; i++) {
        var c = el('div'); c.style.cssText = 'flex:1;border-top:' + ctx.len(0.3) + ' solid ' + INK + ';font-size:' + ctx.len(2.8) + ';text-align:center';
        c.textContent = names[i]; row.appendChild(c);
      }
      e.appendChild(row);
    }
  });
  K.register('table', {
    label: 'Tabelle',
    defaults: function (p) { var t = B.tables && B.tables[0]; return { x: 0, y: 0, w: p.w, h: 30, source: t ? t.key : '', columns: [], style: {} }; },
    draw: function (e, o, ctx) {
      paper(e); e.style.border = ctx.len(0.25) + ' solid ' + RULE;
      var cols = (o.columns && o.columns.length ? o.columns : [{ title: o.source || T('Tabelle') }]);
      var row = el('div'); row.style.cssText = 'display:flex;font-weight:700;font-size:' + ctx.len(2.8) + ';border-bottom:' + ctx.len(0.25) + ' solid ' + RULE;
      cols.forEach(function (c) { var d = el('div', null, c.title || c.key || ''); d.style.cssText = 'flex:' + (c.w > 0 ? c.w : 1) + ';padding:' + ctx.len(0.6) + ';overflow:hidden'; row.appendChild(d); });
      e.appendChild(row);
    }
  });
  // Wiederholbereich: ein Rahmen; was ganz darin liegt, wird im PDF je Zeile der Quelle einmal gezeichnet.
  function colsOf(source) {
    var out = [];
    (B.tables || []).forEach(function (t) { if (t.key === source) out = String(t.cols || '').split(',').filter(Boolean); });
    return out;
  }
  if (DOC) K.register('repeat', {
    label: 'Wiederholbereich',
    defaults: function (p) { return { x: 0, y: 0, w: p.w, h: 20, source: firstKey(B.tables), style: {} }; },
    draw: function (e, o, ctx) {
      e.style.background = 'transparent'; e.style.border = ctx.len(0.4) + ' dashed ' + SOFT; e.style.overflow = 'hidden';
      var d = label(e, ctx, T('Wiederholbereich') + ': ' + (o.source || '') + (o.cols > 1 ? ' × ' + o.cols : ''), false);
      d.style.color = SOFT; d.style.position = 'absolute'; d.style.right = ctx.len(0.8); d.style.bottom = '0';
    }
  });
  OTHER_TYPES.forEach(function (t) {
    K.register(t, {
      label: TYPE_LABEL[t] || t,
      defaults: function (p) { return { x: 0, y: 0, w: p.w / 3, h: 6, style: {} }; },
      draw: function (e, o, ctx) { paper(e); e.style.border = ctx.len(0.25) + ' dashed ' + RULE; label(e, ctx, T(TYPE_LABEL[o.type] || o.type), false).style.color = SOFT; }
    });
  });

  // Protokolle und Scheine (Paket 5): Kennzahl, Bild und Fotoreihe zeigen, woher ihr Inhalt kommt.
  function firstKey(list) { return list && list[0] ? list[0].key : ''; }
  function labelOf(list, key) { var r = key; (list || []).forEach(function (x) { if (x.key === key) r = x.label; }); return r; }
  K.register('kpi', {
    label: 'Kennzahl',
    defaults: function (p) { return { x: 0, y: 0, w: p.w / 3, h: 16, text: '', field: firstKey(B.fields), style: {} }; },
    draw: function (e, o, ctx) {
      paper(e); e.style.border = ctx.len(0.25) + ' dashed ' + RULE;
      var v = label(e, ctx, sampleOf(o.field), true); v.style.fontSize = ctx.len(5);
      label(e, ctx, o.text || '', false).style.color = SOFT;
    }
  });
  if (DOC) K.register('image', {
    label: 'Bild',
    defaults: function (p) { return { x: 0, y: 0, w: 40, h: 16, field: firstKey(B.images), style: {} }; },
    draw: function (e, o, ctx) { paper(e); e.style.border = ctx.len(0.25) + ' dashed ' + RULE; label(e, ctx, T('Bild') + ': ' + labelOf(B.images, o.field), false).style.color = SOFT; }
  });
  if (DOC) K.register('photos', {
    label: 'Fotoreihe',
    defaults: function (p) { return { x: 0, y: 0, w: p.w, h: 32, source: firstKey(B.photos), style: {} }; },
    draw: function (e, o, ctx) { paper(e); e.style.border = ctx.len(0.25) + ' dashed ' + RULE; label(e, ctx, T('Fotoreihe') + ': ' + labelOf(B.photos, o.source), false).style.color = SOFT; }
  });

  // ---------- Zustand ----------

  var fmt = B.format;
  var S = { allPages: !!B.allPages, sessions: !!B.sessions, pages: copy(B.pages), header: copy(B.header), footer: copy(B.footer), refs: copy(B.refs), docHeader: B.docHeader || '', margin: B.margin, headerH: B.headerH, footerH: B.footerH, ext: [] };
  S.when = S.pages.map(function (p, i) { return (B.pageWhen || [])[i] || ''; });
  // Seitengestaltungen: S.masters hält alle, S.pm die Zuordnung je Seite; S.header … S.footerH sind die Gestaltung S.cur.
  S.masters = copy(B.masters && B.masters.length ? B.masters : [{ key: 'standard', margin: B.margin, headerH: B.headerH, footerH: B.footerH, header: B.header, footer: B.footer }]);
  S.pm = S.pages.map(function (p, i) { return (B.pageMaster || [])[i] || S.masters[0].key; });
  S.cur = '';
  function masterOf(key) { var m = S.masters[0]; S.masters.forEach(function (x) { if (x.key === key) m = x; }); return m; }
  function syncMaster() {
    if (!S.cur) return;
    var m = masterOf(S.cur);
    m.margin = S.margin; m.headerH = S.headerH; m.footerH = S.footerH; m.header = S.header; m.footer = S.footer;
  }
  function loadMaster(key) {
    var m = masterOf(key);
    S.cur = m.key; S.margin = m.margin; S.headerH = m.headerH; S.footerH = m.footerH; S.header = m.header; S.footer = m.footer;
  }
  function useMaster(key) { if (key !== S.cur) { syncMaster(); loadMaster(key); } }
  loadMaster(S.pm[0]);
  // Ableitung einer Firmenvorlage (D) und Sperren, die die Firmenvorlage setzt.
  var D = B.derived || null;
  var FIXED = {};
  ((D && D.fixed) || []).forEach(function (id) { FIXED[id] = true; });
  if (B.lockTokens) S.locks = B.lockTokens.filter(function (t) { return t.on; }).map(function (t) { return t.key; });
  // frozen: Kopf und Fuß sind von der Firmenvorlage gesperrt.
  function frozen() { return !!(D && D.masters) && view.part !== 'body'; }
  var loadedFrom = [], loadedAs = [];
  var view = { part: B.isLetterhead ? 'header' : 'body', page: 0 };
  // Firmenweiter Kopf und Fuß: LH ist der freigegebene Stand (nur zum Ansehen). Je Teil 'company', 'own' oder 'none'.
  // B.letterheads: je Richtung (P hoch, L quer) einer, damit er beim Umstellen des Formats wechselt.
  var LH = B.letterhead || null;
  // Die Auswahl „Format“: B.formats sind die Formate der Dokumentart, S.format der gewählte Schlüssel.
  S.format = B.formatKey || '';
  function setFormat(key) {
    var to = null;
    (B.formats || []).forEach(function (f) { if (f.key === key) to = f; });
    if (!to || key === S.format) return;
    stash(); syncMaster();
    var next = reformatState({ masters: S.masters, pages: S.pages, pm: S.pm }, fmt.w, to.w, FIXED, D && D.masters, to.h);
    if (!next) { say(T('Von der Firmenvorlage gesperrte Objekte passen nicht auf dieses Format. Das Format bleibt.'), true); pageProps(); return; }
    if (S.memo && S.memo.key === key) formatBack(S.memo, S, next);
    S.memo = formatMemo(S.format, S, next);
    orig = movedOrigin(orig, S.pages, next.pages);
    S.masters = next.masters; S.pages = next.pages; S.format = key;
    fmt = { w: to.w, h: to.h };
    if (B.letterheads) LH = B.letterheads[to.orientation] || LH;
    S.ext = S.pages.map(function () { return 1; });
    loadMaster(S.pm[view.page]);
    setDirty(true); build();
  }
  S.headMode = B.headMode || 'company'; S.footMode = B.footMode || 'company';
  function modeOf(part) { return !LH ? 'own' : part === 'header' ? S.headMode : S.footMode; }
  function partH(part) {
    var m = modeOf(part);
    return m === 'none' ? 0 : m === 'company' ? (part === 'header' ? LH.headerH : LH.footerH) : (part === 'header' ? S.headerH : S.footerH);
  }
  // fixed: die Ansicht zeigt Kopf oder Fuß, die dieses Dokument nicht selbst gestaltet.
  function fixed() { return view.part !== 'body' && modeOf(view.part) !== 'own'; }
  // Objekte des Firmenkopfs auf die Breite dieses Formats gezogen, wie im Druck.
  function companyList(part) {
    var w = r2(fmt.w - 2 * LH.margin), f = LH.width ? w / LH.width : 1;
    return copy(part === 'header' ? LH.header : LH.footer).map(function (o) { o.x = r2(o.x * f); o.w = r2(o.w * f); return o; });
  }
  var api = null;
  var changes = 0, dirty = false, saving = false, edited = B.edited || '', stamp = B.stamp || '';
  var orig = {};
  function origin() { orig = {}; S.pages.forEach(function (p) { p.forEach(function (o) { orig[o.id] = { x: o.x, y: o.y }; }); }); }
  origin();
  var canvas = document.getElementById('df-canvas');
  var statusEl = document.getElementById('df-status'), saveBtn = document.getElementById('df-save'), noteIn = document.getElementById('df-note');
  noteIn.value = B.note || '';
  function say(msg, bad) { statusEl.textContent = msg || ''; statusEl.className = 'df-status' + (bad ? ' df-bad' : ''); }
  function setDirty(v) { if (v) changes++; dirty = v; saveBtn.disabled = saving || !v; if (v) say(T('Nicht gespeichert')); }

  function bodyW() { return Math.max(10, r2(fmt.w - 2 * S.margin)); }
  function bodyH() { return Math.max(10, r2(fmt.h - 2 * S.margin - partH('header') - partH('footer'))); }
  function viewList() { return fixed() ? (modeOf(view.part) === 'company' ? companyList(view.part) : []) : view.part === 'header' ? S.header : view.part === 'footer' ? S.footer : S.pages[view.page]; }
  function setViewList(l) { if (view.part === 'header') S.header = l; else if (view.part === 'footer') S.footer = l; else S.pages[view.page] = l; }
  function canvasSize() {
    if (fixed()) return { w: r2(fmt.w - 2 * LH.margin), h: partH(view.part) };
    if (view.part === 'header') return { w: bodyW(), h: S.headerH };
    if (view.part === 'footer') return { w: bodyW(), h: S.footerH };
    var ext = Math.max(S.ext[view.page] || 1, extFor(S.pages[view.page], bodyH()));
    S.ext[view.page] = ext;
    return { w: bodyW(), h: r2(bodyH() * ext) };
  }
  function kernTypes() {
    if (DOC) return docTypes().filter(allowed);
    return view.part === 'body' ? IN_TYPES.concat(PLAIN_TYPES, OTHER_TYPES) : PLAIN_TYPES.concat(OTHER_TYPES);
  }

  function stash() {
    if (!api || fixed() || frozen()) return;
    var l = keepOriginals(loadedFrom, loadedAs, api.serialize().pages[0].body);
    setViewList(withLayers(l, l, FIXED));
  }
  function wireList(list) { return list.map(toWire); }
  // Alle Eingabeobjekte des Formulars; die Seite in der Ansicht aus der Fläche (der Stand in S ist erst nach stash() aktuell).
  function liveInputs() {
    var out = [];
    S.pages.forEach(function (p, pi) {
      var list = api && view.part === 'body' && view.page === pi ? api.serialize().pages[0].body : p;
      list.forEach(function (o) { if (o.input) out.push(o); });
    });
    return out;
  }
  function takenKeys() { var t = {}; liveInputs().forEach(function (o) { if (o.input.key) t[o.input.key] = true; }); return t; }
  function labelMap() { var m = {}; IN_TYPES.forEach(function (t) { m[t] = PALETTE[t] ? PALETTE[t].label : ''; }); return m; }

  // ---------- Fläche ----------

  // build baut die Fläche der Ansicht neu aus S auf; wer S ändert oder die Ansicht wechselt, ruft vorher stash().
  function build() {
    if (api) { api.destroy(); api = null; }
    var cs = canvasSize();
    canvas.textContent = '';
    if (cs.h <= 0) {
      canvas.appendChild(el('p', 'df-hint df-pad', fixed() ? (view.part === 'header' ? T('Dieses Dokument druckt keinen Kopf.') : T('Dieses Dokument druckt keinen Fuß.')) : view.part === 'header' ? T('Der Kopf hat die Höhe 0. Trage unter „Seite“ rechts eine Höhe ein.') : T('Der Fuß hat die Höhe 0. Trage unter „Seite“ rechts eine Höhe ein.')));
      render(); outline(); tabs();
      return;
    }
    loadedFrom = viewList();
    var kdoc = { schema: 1, page: { w: cs.w, h: cs.h, unit: 'mm' }, pages: [{ id: 'p1', bg: '#ffffff', body: markFixed(loadedFrom, FIXED) }] };
    api = K.create(canvas, { fonts: FONT_CSS, doc: kdoc, page: { w: cs.w, h: cs.h, unit: 'mm' }, types: kernTypes(), rotate: false, snap: true, step: 0.5, minSize: 0, readOnly: frozen() });
    loadedAs = api.serialize().pages[0].body;
    if (view.part === 'body') {
      for (var k = 1; k < (S.ext[view.page] || 1); k++) { try { api.addGuide('y', r2(bodyH() * k)); } catch (e) { /* Hilfslinie nur Anzeige */ } }
    }
    api.on('select', function () { render(); outline(); });
    api.on('change', function (e) {
      if (!fixed() && e && (e.kind === 'commit' || e.kind === 'restore')) { setDirty(true); refreshValues(); outline(); if (e.kind === 'restore') render(); }
    });
    render(); outline(); tabs();
  }

  // ---------- Seiten, Kopf, Fuß ----------

  var tabsEl = document.getElementById('df-tabs');
  function show(part, page) { stash(); view.part = part; view.page = clamp(page || 0, 0, S.pages.length - 1); useMaster(S.pm[view.page]); build(); }
  function tabs() {
    tabsEl.textContent = '';
    if (!B.isLetterhead) pageTabs();
    [['header', 'Kopf'], ['footer', 'Fuß']].forEach(function (p) {
      var b = btn(T(p[1]), null, function () { show(p[0], view.page); });
      if (view.part === p[0]) { b.classList.add('df-on'); b.setAttribute('aria-current', 'page'); }
      tabsEl.appendChild(b);
    });
  }
  function pageTabs() {
    S.pages.forEach(function (p, i) {
      var b = btn(T('Seite {n}').replace('{n}', i + 1), null, function () { show('body', i); });
      if (view.part === 'body' && view.page === i) { b.classList.add('df-on'); b.setAttribute('aria-current', 'page'); }
      tabsEl.appendChild(b);
    });
    if (D && D.pages) { tabsEl.appendChild(el('span', 'df-sep')); return; } // Seitenaufbau von der Firmenvorlage gesperrt
    var addPage = btn(T('Seite hinzufügen'), 'ti-plus', function () {
      stash(); if (B.pageChoice) S.allPages = allPagesAfterAdd(S.pages.length, S.allPages); S.pages.push([]); S.when.push(''); S.pm.push(S.cur); setDirty(true); view.part = 'body'; view.page = S.pages.length - 1; build();
    });
    addPage.disabled = S.pages.length >= MAX_PAGES;
    tabsEl.appendChild(addPage);
    var dupPage = btn(T('Seite kopieren'), 'ti-copy', function () {
      if (view.part !== 'body') return;
      stash();
      var taken = takenKeys();
      Object.keys(released).forEach(function (k) { taken[k] = true; }); // freigegebene Kennungen bleiben am Original
      var next = copyPage({ pages: S.pages, ext: S.ext, when: S.when }, view.page, taken, !!D);
      S.pm.splice(view.page + 1, 0, S.pm[view.page]);
      if (B.pageChoice) S.allPages = allPagesAfterAdd(S.pages.length, S.allPages);
      S.pages = next.pages; S.ext = next.ext; S.when = next.when; view.page += 1; setDirty(true); build();
    });
    // Ableitung: gesperrte Objekte bleiben auf ihrer Seitennummer
    var pinCopy = !!D && view.part === 'body' && pinnedFrom(S.pages, view.page + 1, FIXED), pinDrop = !!D && view.part === 'body' && pinnedFrom(S.pages, view.page, FIXED);
    dupPage.disabled = view.part !== 'body' || S.pages.length >= MAX_PAGES || pinCopy;
    if (pinCopy) dupPage.title = T('Auf einer der folgenden Seiten stehen von der Firmenvorlage gesperrte Objekte; ihre Seitennummer bleibt.');
    tabsEl.appendChild(dupPage);
    var rm = btn(T('Seite entfernen'), 'ti-trash', function () {
      if (S.pages.length < 2) { say(T('Die letzte Seite bleibt.'), true); return; }
      if (view.part !== 'body') { say(T('Wähle zuerst eine Seite.'), true); return; }
      stash();
      var n = S.pages[view.page].length;
      var page = S.pages[view.page]; // vor der Rückfrage merken
      var drop = function () {
        var i = S.pages.indexOf(page);
        if (i < 0 || S.pages.length < 2) return;
        S.pages.splice(i, 1); S.ext.splice(i, 1); S.pm.splice(i, 1); S.when = dropWhen(S.when, i); view.page = Math.max(0, i - 1);
        useMaster(S.pm[view.page]); setDirty(true); build();
      };
      if (!n) { drop(); return; }
      // Rückfrage im PDH-Fenster; ohne das Fenster (Logiktests) fragt der Browser
      var q = T('Die Seite hat {n} Objekte. Wirklich entfernen?').replace('{n}', n);
      (G.pdhConfirm ? G.pdhConfirm(q) : Promise.resolve(G.confirm(q))).then(function (ok) { if (ok) drop(); });
    });
    tabsEl.appendChild(rm);
    rm.disabled = pinDrop;
    if (pinDrop) rm.title = T('Auf dieser oder einer der folgenden Seiten stehen von der Firmenvorlage gesperrte Objekte; sie bleibt.');
    tabsEl.appendChild(el('span', 'df-sep'));
  }

  // ---------- Werkzeuge ----------

  var tools = document.getElementById('df-tools');
  function place(type, p) {
    if (fixed()) { say(T('Kopf und Fuß der Firma lassen sich hier nicht ändern. Wähle rechts „eigener“, um selbst zu gestalten.'), true); return null; }
    if (frozen()) { say(T('Kopf und Fuß sind von der Firmenvorlage gesperrt.'), true); return null; }
    if (!api) { say(T('Hier gibt es keine Fläche.'), true); return null; }
    var cs = canvasSize(), cur = api.serialize().pages[0].body, y = cur.length ? bottomOf(cur) + 3 : 0;
    var base = leftAligned(p || {});
    if (view.part === 'body' && !own(base, 'y')) {
      base.y = r2(y);
      if (y + (base.h || 8) > cs.h) { S.ext[view.page] = (S.ext[view.page] || 1) + 1; stash(); api.destroy(); api = null; build(); }
    }
    var o = api.add(type, base);
    if (o) api.focus(o.id);
    return o;
  }
  // Der Rahmen liegt hinter den Objekten, sonst ließen sie sich darin nicht anfassen.
  function placeRepeat() { if (place('repeat', { w: bodyW() }) && api) api.order('back'); }
  function addInput(type) {
    var inp = newInput(type, takenKeys(), labelMap());
    stash();
    place(type, { w: bodyW(), h: inputHeight(type, inp), input: inp });
  }
  // Die zusätzlichen Objektarten der Ansicht als Knöpfe und Menüpunkte (nur, was die Dokumentart kennt).
  var EXTRA_ICON = { kpi: 'ti-number', history: 'ti-history', docheader: 'ti-id', pagenumber: 'ti-number', date: 'ti-calendar' };
  function extras() {
    return extraTools(DOC ? 'doc' : 'fill', view.part, !!(B.fields || []).length).filter(allowed).map(function (t) {
      return { label: T(TYPE_LABEL[t]), icon: EXTRA_ICON[t], fn: function () { place(t, t === 'history' || t === 'docheader' ? { w: bodyW() } : undefined); } };
    });
  }
  function toolButtons() {
    tools.textContent = '';
    if (fixed() || frozen()) return;
    if (DOC) { docToolButtons(); return; }
    if (view.part === 'body') {
      (B.palette || []).forEach(function (p) { tools.appendChild(btn(p.label, p.icon, function () { addInput(p.type); }, T('Eingabefeld einfügen'))); });
      tools.appendChild(el('span', 'df-sep'));
    }
    tools.appendChild(btn(T('Text'), 'ti-text-size', function () { place('text', { w: bodyW() }); }));
    tools.appendChild(btn(T('Feld'), 'ti-forms', function () { place('field'); }));
    if ((B.tables || []).length) tools.appendChild(btn(T('Tabelle'), 'ti-table', function () { place('table'); }));
    tools.appendChild(btn(T('Linie'), 'ti-minus', function () { place('line', { w: bodyW(), h: 1 }); }));
    tools.appendChild(btn(T('Kasten'), 'ti-square', function () { place('box'); }));
    tools.appendChild(btn(T('Unterschriftslinien'), 'ti-signature', function () { place('signature'); }));
    extras().forEach(function (x) { tools.appendChild(btn(x.label, x.icon, x.fn)); });
    if (view.part !== 'body') {
      tools.appendChild(btn(T('Seitenzahl'), 'ti-number', function () { place('pagenumber'); }));
      tools.appendChild(btn(T('Datum'), 'ti-calendar', function () { place('date'); }));
    } else {
      tools.appendChild(btn(T('Fläche verlängern'), 'ti-arrow-bar-down', function () {
        stash(); S.ext[view.page] = (S.ext[view.page] || 1) + 1; if (api) { api.destroy(); api = null; } build();
      }, T('Eine weitere Seitenhöhe unter der Fläche; gestrichelte Linien zeigen die Seitenwechsel')));
    }
    tools.appendChild(el('span', 'df-sep'));
    tools.appendChild(btn(T('Rückgängig'), 'ti-arrow-back-up', function () { if (api) api.undo(); }));
    tools.appendChild(btn(T('Wiederholen'), 'ti-arrow-forward-up', function () { if (api) api.redo(); }));
    tools.appendChild(btn(T('Duplizieren'), 'ti-copy', function () { if (api) dup(); }));
    tools.appendChild(btn(T('Löschen'), 'ti-trash', function () { if (api) api.remove(); }));
    tools.appendChild(btn(T('Nach vorn'), 'ti-stack-front', function () { if (api) api.order('front'); }));
    tools.appendChild(btn(T('Nach hinten'), 'ti-stack-back', function () { if (api) api.order('back'); }));
    tools.appendChild(btn(T('Ganze Seite'), 'ti-zoom-reset', function () { if (api) api.zoomFit(); }));
  }
  // Werkzeuge der Protokolle und Scheine (Paket 5): nur die Objektarten, die die Art kennt; Kopf und Fuß ohne Tabellen und Fotos.
  function docToolButtons() {
    var body = view.part === 'body';
    tools.appendChild(btn(T('Text'), 'ti-text-size', function () { place('text', { w: bodyW() }); }));
    if ((B.fields || []).length) tools.appendChild(btn(T('Feld'), 'ti-forms', function () { place('field'); }));
    if (body && allowed('table') && (B.tables || []).length) tools.appendChild(btn(T('Tabelle'), 'ti-table', function () { place('table'); }));
    if (body && allowed('repeat') && (B.tables || []).length) tools.appendChild(btn(T('Wiederholbereich'), 'ti-repeat', placeRepeat));
    if (body && allowed('kpi') && (B.fields || []).length) tools.appendChild(btn(T('Kennzahl'), 'ti-number', function () { place('kpi'); }));
    if (allowed('image') && (B.images || []).length) tools.appendChild(btn(T('Bild'), 'ti-photo', function () { place('image'); }));
    if (body && allowed('photos') && (B.photos || []).length) tools.appendChild(btn(T('Fotoreihe'), 'ti-camera', function () { place('photos'); }));
    if (body && allowed('history')) tools.appendChild(btn(T('Änderungshistorie'), 'ti-history', function () { place('history', { w: bodyW() }); }));
    if (body && allowed('docheader')) tools.appendChild(btn(T('Dokumentenkopf'), 'ti-id', function () { place('docheader', { w: bodyW() }); }));
    tools.appendChild(btn(T('Linie'), 'ti-minus', function () { place('line', { w: bodyW(), h: 1 }); }));
    tools.appendChild(btn(T('Kasten'), 'ti-square', function () { place('box'); }));
    if (allowed('signature')) tools.appendChild(btn(T('Unterschriftslinien'), 'ti-signature', function () { place('signature'); }));
    extras().forEach(function (x) { tools.appendChild(btn(x.label, x.icon, x.fn)); });
    if (!body) {
      tools.appendChild(btn(T('Seitenzahl'), 'ti-number', function () { place('pagenumber'); }));
      tools.appendChild(btn(T('Datum'), 'ti-calendar', function () { place('date'); }));
    } else {
      tools.appendChild(btn(T('Fläche verlängern'), 'ti-arrow-bar-down', function () {
        stash(); S.ext[view.page] = (S.ext[view.page] || 1) + 1; if (api) { api.destroy(); api = null; } build();
      }, T('Eine weitere Seitenhöhe unter der Fläche; gestrichelte Linien zeigen die Seitenwechsel')));
    }
    tools.appendChild(el('span', 'df-sep'));
    tools.appendChild(btn(T('Rückgängig'), 'ti-arrow-back-up', function () { if (api) api.undo(); }));
    tools.appendChild(btn(T('Wiederholen'), 'ti-arrow-forward-up', function () { if (api) api.redo(); }));
    tools.appendChild(btn(T('Duplizieren'), 'ti-copy', function () { if (api) api.duplicate(); }));
    tools.appendChild(btn(T('Löschen'), 'ti-trash', function () { if (api) api.remove(); }));
    tools.appendChild(btn(T('Nach vorn'), 'ti-stack-front', function () { if (api) api.order('front'); }));
    tools.appendChild(btn(T('Nach hinten'), 'ti-stack-back', function () { if (api) api.order('back'); }));
    tools.appendChild(btn(T('Ganze Seite'), 'ti-zoom-reset', function () { if (api) api.zoomFit(); }));
  }
  // Duplizieren: eine Kopie eines Eingabeobjekts braucht eine neue Schlüsselkennung.
  function dup() {
    var s = api.get(api.selection()[0]);
    if (!s) return;
    if (!s.input) { api.duplicate(); return; }
    stash();
    var inp = copy(s.input); inp.key = newKey(s.type, takenKeys());
    var o = api.add(s.type, { x: s.x, y: s.y + s.h + 2, w: s.w, h: s.h, input: inp, style: copy(s.style || {}) });
    if (o) api.focus(o.id);
  }

  // ---------- Eigenschaften ----------

  var panel = document.getElementById('df-props');
  function row(labelText, input) {
    var r = el('label', 'df-row');
    r.appendChild(el('span', 'df-lab', labelText));
    r.appendChild(input);
    return r;
  }
  function inp(type, val, fn, attrs) {
    var i = el('input', type === 'checkbox' ? '' : 'form-input');
    i.type = type;
    if (type === 'checkbox') i.checked = !!val; else i.value = val == null ? '' : String(val);
    if (attrs) Object.keys(attrs).forEach(function (k) { i.setAttribute(k, attrs[k]); });
    i.addEventListener('change', function () { fn(type === 'checkbox' ? i.checked : i.value, i); });
    return i;
  }
  function area(val, fn, rows) {
    var a = el('textarea', 'form-input'); a.rows = rows || 3; a.value = val == null ? '' : String(val);
    a.addEventListener('change', function () { fn(a.value); });
    return a;
  }
  function sel(options, val, fn) {
    var s = el('select', 'form-input');
    options.forEach(function (o) { var x = el('option', null, o[1]); x.value = o[0]; s.appendChild(x); });
    s.value = val == null ? '' : String(val);
    s.addEventListener('change', function () { fn(s.value); });
    return s;
  }
  function patch(o, p) { api.update([o.id], p); }
  function stylePatch(o, k, v) { var s = {}; s[k] = v; patch(o, { style: s }); }
  function numIn(o, key, min, max) {
    var i = inp('number', r2(o[key]), function (v) { var n = Number(v); if (!isFinite(n)) return; var p = {}; p[key] = clamp(n, min, max); patch(o, p); }, { min: min, max: max, step: 'any' });
    i.dataset.key = key; i.required = true; // leer wäre 0
    return i;
  }
  function setIn(o, p) {
    var n = copy(o.input || {});
    Object.keys(p).forEach(function (k) { var v = p[k]; if (v === undefined || v === '' || v === false || v === null) delete n[k]; else n[k] = v; });
    patch(o, { input: n });
  }
  var released = {};
  (B.locked || []).forEach(function (k) { released[k] = true; });

  function pageProps() {
    panel.textContent = '';
    panel.appendChild(el('h3', 'df-h', T('Seite')));
    panel.appendChild(el('p', 'df-hint', DOC ? T('Wähle ein Objekt auf der Fläche, um es zu bearbeiten. Tabellen und Texte rücken im PDF nach, wenn sie wachsen.') : T('Wähle ein Objekt auf der Fläche, um es zu bearbeiten. Eingabefelder fügst du über den Werkzeugen ein.')));
    if ((B.formats || []).length > 1) {
      panel.appendChild(row(T('Format'), off(D && D.format, sel(B.formats.map(function (f) { return [f.key, f.label]; }), S.format, setFormat))));
      panel.appendChild(el('p', 'df-hint', D && D.format ? T('Das Seitenformat ist von der Firmenvorlage gesperrt.') : T('Beim Umstellen passen sich Lage und Breite der Objekte an; Höhen bleiben, und kein Objekt geht verloren.')));
    }
    if (LH) [['headMode', 'Kopf'], ['footMode', 'Fuß']].forEach(function (f) {
      panel.appendChild(row(T(f[1]), off(D && D.masters, sel([['company', T('Firmenkopf')], ['own', T('eigener')], ['none', T('ohne')]], S[f[0]], function (v) {
        stash(); S[f[0]] = v; setDirty(true); build();
      }))));
    });
    if (LH && fixed() && modeOf(view.part) === 'company') panel.appendChild(el('p', 'df-hint', T('Das ist der freigegebene Firmenkopf. Er wird im Design unter „Firmenweiter Kopf und Fuß“ geändert.')));
    [['margin', 'Rand (mm)', 0, 50], ['headerH', 'Höhe des Kopfs (mm)', 0, 80], ['footerH', 'Höhe des Fußes (mm)', 0, 80]].forEach(function (f) {
      if ((f[0] === 'headerH' && modeOf('header') !== 'own') || (f[0] === 'footerH' && modeOf('footer') !== 'own')) return;
      panel.appendChild(row(T(f[1]), off(D && D.masters, inp('number', S[f[0]], function (v) {
        var n = clamp(Number(v), f[2], f[3]);
        if (!isFinite(n)) return;
        stash(); S[f[0]] = r2(n); setDirty(true); build();
      }, { min: f[2], max: f[3], step: '0.5' }))));
    });
    if (DOC && B.pageChoice && S.pages.length > 1) {
      panel.appendChild(row(T('Alle Seiten drucken'), off(D && D.pages, inp('checkbox', S.allPages, function (v) { S.allPages = !!v; setDirty(true); }))));
      panel.appendChild(el('p', 'df-hint', T('Ohne Haken druckt nur die erste Seite.')));
    }
    if (DOC && B.sessionsChoice) {
      panel.appendChild(row(T('Abschnitte drucken'), off(D && D.pages, inp('checkbox', S.sessions, function (v) { S.sessions = !!v; setDirty(true); }))));
      panel.appendChild(el('p', 'df-hint', T('Vor der Unterschrift steht dann, wer wann an welcher Station gearbeitet hat. Die Fläche zeigt es nicht, die Vorschau schon.')));
    }
    if (DOC && B.pageChoice && view.part === 'body' && view.page > 0) {
      panel.appendChild(row(T('Seite nur, wenn Inhalt da ist'), off(D && D.pages, sel(whenOptions(), S.when[view.page] || '', function (v) { S.when[view.page] = v; setDirty(true); }))));
      panel.appendChild(el('p', 'df-hint', T('Ist das gewählte Feld oder die Tabelle leer, wird diese Seite nicht gedruckt.')));
    }
    if ((B.docHeaders || []).length) {
      panel.appendChild(row(T('Dokumentenkopf'), off(D && D.header, sel(B.docHeaders.map(function (m) { return [m.key, m.label]; }), S.docHeader || 'off', function (v) { S.docHeader = v; setDirty(true); }))));
    }
    masterProps();
    lockProps();
    if (D && (B.refKinds || []).length) { panel.appendChild(el('p', 'df-hint', T('Der Bezug des Formulars kommt von der Firmenvorlage.'))); return; }
    if ((B.refKinds || []).length) panel.appendChild(el('h3', 'df-h', T('Bezug des Formulars')));
    (B.refKinds || []).forEach(function (rk) {
      panel.appendChild(row(rk.label, sel((B.refModes || []).map(function (m) { return [m.key, m.label]; }), S.refs[rk.key] || 'none', function (v) { S.refs[rk.key] = v; setDirty(true); })));
    });
  }
  function off(disabled, input) { if (disabled) input.disabled = true; return input; }
  // Seitengestaltung: je Seite wählen, kopieren, entfernen, den mitgelieferten Firmenkopf übernehmen.
  function masterProps() {
    if (B.isLetterhead) return;
    var locked = !!(D && (D.masters || D.pages));
    if (locked && S.masters.length < 2) return;
    panel.appendChild(el('h3', 'df-h', T('Seitengestaltung')));
    panel.appendChild(row(T('Gestaltung dieser Seite'), off(locked, sel(S.masters.map(function (m, i) { return [m.key, T('Gestaltung {n}').replace('{n}', i + 1) + ' (' + m.key + ')']; }), S.cur, function (v) {
      stash(); S.pm[view.page] = v; useMaster(v); setDirty(true); build();
    }))));
    panel.appendChild(el('p', 'df-hint', T('Kopf, Fuß und Ränder gehören zur Gestaltung und gelten für alle Seiten, die sie nutzen.')));
    if (locked) return;
    var box = el('div', 'df-btns');
    box.appendChild(btn(T('Gestaltung kopieren'), 'ti-copy', function () {
      stash(); syncMaster();
      var src = masterOf(S.cur), m = copy(src);
      m.key = newMasterKey(S.masters); m.from = copySource(src);
      m.header.concat(m.footer).forEach(function (o) { delete o.id; if (D) { delete o.lock; } });
      S.masters.push(m); S.pm[view.page] = m.key; loadMaster(m.key); setDirty(true); build();
    }));
    var rm = btn(T('Gestaltung entfernen'), 'ti-trash', function () {
      var key = S.cur;
      var drop = function () {
        if (S.masters.length < 2) return;
        stash(); syncMaster();
        S.masters = S.masters.filter(function (m) { return m.key !== key; });
        S.pm = S.pm.map(function (k) { return k === key ? S.masters[0].key : k; });
        loadMaster(S.pm[view.page]); setDirty(true); build();
      };
      var q = T('Gestaltung „{n}“ entfernen? Seiten, die sie nutzen, bekommen die erste.').replace('{n}', key);
      (G.pdhConfirm ? G.pdhConfirm(q) : Promise.resolve(false)).then(function (ok) { if (ok) drop(); });
    });
    rm.disabled = S.masters.length < 2;
    box.appendChild(rm);
    if (B.firmenkopf) box.appendChild(btn(T('Firmenkopf übernehmen'), 'ti-building', function () {
      var drop = function () {
        stash();
        var f = copy(B.firmenkopf);
        f.header = reformatList(f.header, r2(210 - 2 * f.margin), r2(fmt.w - 2 * f.margin)); // mitgeliefert für A4 hoch
        f.footer = reformatList(f.footer, r2(210 - 2 * f.margin), r2(fmt.w - 2 * f.margin));
        f.header.concat(f.footer).forEach(function (o) { delete o.id; });
        S.margin = f.margin; S.headerH = f.headerH; S.footerH = f.footerH; S.header = f.header; S.footer = f.footer;
        syncMaster();
        if (LH) { S.headMode = 'company'; S.footMode = 'company'; }
        setDirty(true); build();
      };
      var q = T('Kopf, Fuß und Ränder dieser Gestaltung durch den Firmenkopf ersetzen?');
      (G.pdhConfirm ? G.pdhConfirm(q) : Promise.resolve(false)).then(function (ok) { if (ok) drop(); });
    }));
    panel.appendChild(box);
  }
  // Firmenvorlage: Teile, die Ableitungen nicht ändern dürfen.
  function lockProps() {
    if (!B.lockTokens) return;
    panel.appendChild(el('h3', 'df-h', T('Für Ableitungen sperren')));
    B.lockTokens.forEach(function (t) {
      panel.appendChild(row(t.label, inp('checkbox', S.locks.indexOf(t.key) >= 0, function (v) {
        S.locks = S.locks.filter(function (k) { return k !== t.key; });
        if (v) S.locks.push(t.key);
        setDirty(true);
      })));
    });
    panel.appendChild(el('p', 'df-hint', T('Einzelne Objekte im Inhalt sperrst du, wenn du sie auf der Fläche wählst.')));
  }
  function inputProps(o) {
    var t = o.type, i = o.input || {}, lock = !!released[i.key];
    panel.appendChild(row(T('Beschriftung'), inp('text', i.label, function (v) { setIn(o, { label: v.replace(/[\r\n]+/g, ' ').slice(0, 200) }); outline(); })));
    var key = inp('text', i.key, function (v) { setIn(o, { key: v.trim() }); }, { maxlength: '40', pattern: '[a-z][a-z0-9_]*' });
    if (lock) { key.readOnly = true; key.title = T('Die Kennung steht schon in einer freigegebenen Revision und bleibt.'); }
    panel.appendChild(row(T('Schlüsselkennung'), key));
    panel.appendChild(row(T('Pflichtfeld'), inp('checkbox', i.required, function (v) { setIn(o, { required: v }); })));
    panel.appendChild(row(T('Hilfetext'), area(i.help, function (v) { setIn(o, { help: v.slice(0, 500) }); }, 2)));
    if (t === 'in.text') panel.appendChild(row(T('Mehrere Zeilen'), inp('checkbox', i.multiline, function (v) { setIn(o, { multiline: v }); patch(o, { h: inputHeight(t, { multiline: v }) }); })));
    if (t === 'in.number') {
      panel.appendChild(row(T('Einheit'), inp('text', i.unit, function (v) { setIn(o, { unit: v.slice(0, 20) }); })));
      panel.appendChild(row(T('Kleinster Wert'), inp('number', i.min, function (v) { setIn(o, { min: v === '' ? null : Number(v) }); }, { step: 'any' })));
      panel.appendChild(row(T('Größter Wert'), inp('number', i.max, function (v) { setIn(o, { max: v === '' ? null : Number(v) }); }, { step: 'any' })));
    }
    if (t === 'in.choice') {
      panel.appendChild(row(T('Auswahlwerte (einer je Zeile)'), area((i.options || []).join('\n'), function (v) {
        var opts = v.replace(/\r/g, '').split('\n').map(function (s) { return s.trim(); }).filter(Boolean);
        setIn(o, { options: opts }); patch(o, { h: inputHeight(t, { options: opts }) });
      }, 4)));
      panel.appendChild(row(T('Mehrfachauswahl'), inp('checkbox', i.multi, function (v) { setIn(o, { multi: v }); })));
    }
    if (t === 'in.photo') panel.appendChild(row(T('Höchstens Fotos (1–10)'), inp('number', i.max_photos || 1, function (v) { setIn(o, { max_photos: clamp(Math.round(Number(v) || 1), 1, 10) }); }, { min: 1, max: 10 })));
    if (t === 'in.sign') panel.appendChild(row(T('Gegenzeichnung durch eine andere Person'), inp('checkbox', i.counter, function (v) { setIn(o, { counter: v }); })));
    if (t === 'in.ref') panel.appendChild(row(T('Bezug auf'), sel((B.refTargets || []).map(function (x) { return [x.key, x.label]; }), i.ref, function (v) { setIn(o, { ref: v }); })));
    // Sichtbar, wenn: nur auf ein früheres Feld (kein Foto, keine Unterschrift)
    var cand = liveInputs().filter(function (c) { return c.id !== o.id && c.type !== 'in.photo' && c.type !== 'in.sign' && c.input.key; });
    var si = i.show_if || {};
    var opts = [['', T('immer')]].concat(cand.map(function (c) { return [c.input.key, c.input.label || c.input.key]; }));
    panel.appendChild(row(T('Sichtbar, wenn'), sel(opts, si.key || '', function (v) {
      setIn(o, { show_if: v ? { key: v, op: si.op || 'eq', value: si.value || '' } : null }); render();
    })));
    if (si.key) {
      panel.appendChild(row(T('Bedingung'), sel([['eq', T('ist gleich')], ['ne', T('ist nicht gleich')], ['set', T('ist ausgefüllt')], ['unset', T('ist leer')]], si.op || 'eq', function (v) {
        setIn(o, { show_if: { key: si.key, op: v, value: si.value || '' } }); render();
      })));
      if (si.op !== 'set' && si.op !== 'unset') panel.appendChild(row(T('Wert'), inp('text', si.value, function (v) { setIn(o, { show_if: { key: si.key, op: si.op || 'eq', value: v.slice(0, 80) } }); })));
      panel.appendChild(el('p', 'df-hint', T('Das Feld, auf das sich die Bedingung bezieht, muss in der Reihenfolge weiter oben stehen.')));
    }
  }
  // Felder zur Wahl; in einem Wiederholbereich zuerst die Spalten seiner Quelle.
  function fieldOptions(o) {
    var f = api ? repeatOwner(api.serialize().pages[0].body, o) : null;
    var cols = f ? colsOf(f.source).map(function (c) { return [c, '{' + c + '}']; }) : [];
    return cols.concat((B.fields || []).filter(function (x) { return !f || colsOf(f.source).indexOf(x.key) < 0; }).map(function (x) { return [x.key, x.label]; }));
  }
  function repeatProps(o) {
    panel.appendChild(row(T('Quelle'), sel((B.tables || []).map(function (x) { return [x.key, x.key]; }), o.source, function (v) { patch(o, groupPatch('source', v)); render(); })));
    panel.appendChild(row(T('Spalten nebeneinander'), inp('number', o.cols || 1, function (v) {
      var n = clamp(Math.round(Number(v) || 1), 1, 10); patch(o, { cols: n > 1 ? n : undefined });
    }, { min: 1, max: 10, step: '1' })));
    panel.appendChild(row(T('Abstand (mm)'), inp('number', o.gap || 0, function (v) {
      var n = clamp(Number(v) || 0, 0, 30); patch(o, { gap: n > 0 ? r2(n) : undefined });
    }, { min: 0, max: 30, step: '0.5' })));
    panel.appendChild(row(T('Rahmen um jede Wiederholung'), inp('checkbox', o.style.grid, function (v) { stylePatch(o, 'grid', v ? true : null); })));
    panel.appendChild(row(T('Ohne Inhalt weglassen'), inp('checkbox', o.hide_empty, function (v) { patch(o, { hide_empty: v ? true : undefined }); })));
    panel.appendChild(el('p', 'df-hint', T('Lege Texte, Felder und Linien ganz in den Rahmen. Sie werden je Zeile der Quelle einmal gedruckt. Platzhalter im Rahmen:')));
    panel.appendChild(el('p', 'df-hint', colsOf(o.source).map(function (c) { return '{' + c + '}'; }).join(' ')));
    groupProps(o);
  }
  // Gruppierung von Tabelle und Wiederholbereich, mit Zwischensumme, wo die Quelle summierbare Spalten hat.
  function groupProps(o) {
    var cols = colsOf(o.source);
    if (!DOC || !cols.length) return;
    panel.appendChild(row(T('Gruppieren nach'), sel([['', T('nicht gruppieren')]].concat(cols.map(function (c) { return [c, c]; })), o.group_by || '', function (v) {
      patch(o, groupPatch('group_by', v)); render();
    })));
    if (!o.group_by) return;
    var sums = [];
    (B.tables || []).forEach(function (t) { if (t.key === o.source) sums = String(t.sums || '').split(',').filter(Boolean); });
    if (sums.length) panel.appendChild(row(T('Zwischensumme je Gruppe'), sel([['', T('keine')]].concat(sums.map(function (c) { return [c, c]; })), o.group_sum || '', function (v) {
      patch(o, groupPatch('group_sum', v)); render();
    })));
    panel.appendChild(el('p', 'df-hint', T('Überschriften und Summen der Quelle entfallen beim Gruppieren.')));
  }
  function whenOptions() {
    return [['', T('immer')]].concat((B.fields || []).map(function (f) { return [f.key, f.label]; }), (B.tables || []).map(function (x) { return [x.key, x.key]; }));
  }
  function textProps(o) {
    var t = o.type;
    if (t === 'text') {
      panel.appendChild(row(T('Text'), area(o.text, function (v) { patch(o, { text: v.slice(0, 4000) }); }, 3)));
    }
    if (t === 'field') {
      panel.appendChild(row(T('Bezeichnung'), inp('text', o.text, function (v) { patch(o, { text: v.slice(0, 200) }); })));
      panel.appendChild(row(T('Feld'), sel(fieldOptions(o), o.field, function (v) { patch(o, { field: v }); })));
    }
    if (t === 'signature') panel.appendChild(row(T('Beschriftungen (mit | getrennt)'), inp('text', o.text, function (v) { patch(o, { text: v.slice(0, 400) }); })));
    if (t === 'table') {
      panel.appendChild(row(T('Quelle'), sel((B.tables || []).map(function (x) { return [x.key, x.key]; }), o.source, function (v) { patch(o, groupPatch('source', v)); render(); })));
      panel.appendChild(row(T('Spalten (Schlüssel|Titel|Breite|Ausrichtung)'), area(columnsText(o.columns), function (v) { patch(o, { columns: parseColumns(v) }); }, 4)));
      groupProps(o);
    }
    if (t === 'repeat') repeatProps(o);
    if (DOC) docProps(o); else { kpiProps(o); condRows(o); }
    if (t === 'text' || t === 'field' || t === 'kpi' || t === 'table') {
      panel.appendChild(row(T('Schriftart'), sel(fontOptions(o), o.style.font || '', function (v) { stylePatch(o, 'font', v || null); })));
    }
    if (t === 'text' || t === 'field' || t === 'kpi') {
      panel.appendChild(row(T('Schriftgröße (pt)'), inp('number', Math.round((o.style.size || 0) / PT * 10) / 10 || '', function (v) {
        var n = Number(v); stylePatch(o, 'size', isFinite(n) && n > 0 ? r2(clamp(n, 4, 72) * PT) : null);
      }, { min: 4, max: 72, step: '0.5' })));
      panel.appendChild(row(T('Fett'), inp('checkbox', o.style.bold, function (v) { stylePatch(o, 'bold', v ? true : null); })));
      panel.appendChild(row(T('Kursiv'), inp('checkbox', o.style.italic, function (v) { stylePatch(o, 'italic', v ? true : null); })));
      panel.appendChild(row(T('Ausrichtung'), sel([['left', T('Links')], ['center', T('Zentriert')], ['right', T('Rechts')]], o.style.align || 'left', function (v) { stylePatch(o, 'align', v === 'left' ? null : v); })));
    }
  }
  // Schriften des Ausdrucks: Standard, mitgelieferte und importierte (Datenblock „fonts“). Eine früher gesetzte andere bleibt wählbar.
  function fontOptions(o) {
    var out = [['', T('Standard')]].concat((B.fonts || []).filter(function (f) { return f.pick; }).map(function (f) { return [f.key, f.label]; }));
    if (o && o.style.font && !out.some(function (x) { return x[0] === o.style.font; })) out.push([o.style.font, o.style.font]);
    return out;
  }
  // Eigenschaften der Protokoll- und Scheinobjekte (Paket 5): Quelle von Kennzahl, Bild und Fotoreihe, „nur wenn“, „ohne Inhalt weglassen“
  // und die Stilfelder des PDF-Zeichners (Gitternetz, Linie darunter, zusammen mit dem Folgenden, Grauwert).
  function kpiProps(o) {
    if (o.type !== 'kpi') return;
    panel.appendChild(row(T('Bezeichnung'), inp('text', o.text, function (v) { patch(o, { text: v.slice(0, 200) }); })));
    panel.appendChild(row(T('Feld'), sel(fieldOptions(o), o.field, function (v) { patch(o, { field: v }); })));
  }
  function condRows(o) {
    if (!condProps(DOC ? 'doc' : 'fill', o.type).length) return;
    panel.appendChild(row(T('Nur, wenn Inhalt da ist'), sel(whenOptions(), o.when || '', function (v) { patch(o, { when: v || undefined }); })));
    panel.appendChild(row(T('Ohne Inhalt weglassen'), inp('checkbox', o.hide_empty, function (v) { patch(o, { hide_empty: v ? true : undefined }); })));
  }
  function docProps(o) {
    var t = o.type;
    kpiProps(o);
    if (t === 'image') panel.appendChild(row(T('Bild'), sel((B.images || []).map(function (f) { return [f.key, f.label]; }), o.field, function (v) { patch(o, { field: v }); })));
    if (t === 'photos') panel.appendChild(row(T('Quelle'), sel((B.photos || []).map(function (f) { return [f.key, f.label]; }), o.source, function (v) { patch(o, { source: v }); })));
    condRows(o);
    if (t === 'table') panel.appendChild(row(T('Gitternetz mit Kopfzeile'), inp('checkbox', o.style.grid, function (v) { stylePatch(o, 'grid', v ? true : null); })));
    if (t === 'text' || t === 'field' || t === 'table' || t === 'kpi') {
      panel.appendChild(row(T('Linie darunter'), inp('checkbox', o.style.underline, function (v) { stylePatch(o, 'underline', v ? true : null); })));
      panel.appendChild(row(T('Zusammen mit dem nächsten Objekt'), inp('checkbox', o.style.keep_with_next, function (v) { stylePatch(o, 'keep_with_next', v ? true : null); })));
    }
    if (t === 'text' || t === 'field') panel.appendChild(row(T('Schriftgrau (0 schwarz bis 200)'), inp('number', o.style.gray || '', function (v) {
      var n = Math.round(Number(v)); stylePatch(o, 'gray', isFinite(n) && n > 0 ? clamp(n, 1, 200) : null);
    }, { min: 0, max: 200, step: '1' })));
  }
  function render() {
    toolButtons();
    if (pdiBar) pdiBar.refresh();
    if (!api || fixed()) { pageProps(); return; }
    var ids = api.selection();
    if (ids.length !== 1) {
      if (!ids.length) { pageProps(); return; }
      panel.textContent = '';
      panel.appendChild(el('h3', 'df-h', T('{n} Objekte gewählt').replace('{n}', ids.length)));
      return;
    }
    var o = api.get(ids[0]);
    if (!o) { pageProps(); return; }
    panel.textContent = '';
    panel.appendChild(el('h3', 'df-h', typeLabel(o.type)));
    if (o.fixed || frozen()) { panel.appendChild(el('p', 'df-hint', T('Von der Firmenvorlage gesperrt: sichtbar, aber nicht zu ändern.'))); return; }
    if (B.lockObjects && view.part === 'body') {
      panel.appendChild(row(T('In Ableitungen gesperrt'), inp('checkbox', o.lock, function (v) { patch(o, { lock: v ? true : false }); })));
    }
    var prob = problemsFor(o.id);
    if (prob.length) { var ul = el('ul', 'df-hints'); prob.forEach(function (p) { ul.appendChild(el('li', null, p.text)); }); panel.appendChild(ul); }
    [['x', T('Links (mm)')], ['y', T('Oben (mm)')], ['w', T('Breite (mm)')], ['h', T('Höhe (mm)')]].forEach(function (p) {
      panel.appendChild(row(p[1], numIn(o, p[0], p[0] === 'w' || p[0] === 'h' ? 0 : 0, 400)));
    });
    if (o.input) inputProps(o);
    textProps(o);
  }
  function refreshValues() {
    if (!api) return;
    var ids = api.selection();
    if (ids.length !== 1) return;
    var o = api.get(ids[0]);
    if (!o) return;
    panel.querySelectorAll('input[data-key]').forEach(function (i) {
      if (i === document.activeElement) return;
      i.value = String(r2(o[i.dataset.key]));
    });
  }

  // ---------- Objektliste ----------

  var listEl = document.getElementById('df-objects');
  function outline() {
    listEl.textContent = '';
    if (!api || fixed()) return;
    var sel1 = api.selection();
    var objs = api.serialize().pages[0].body;
    var names = outlineNames(objs, typeLabel, function (list, key) { return labelOf(B[list], key); });
    objs.forEach(function (o, i) {
      var li = el('li', 'df-obj' + (sel1.indexOf(o.id) >= 0 ? ' df-on' : ''));
      var b = btn(names[i], null, function () { api.select([o.id]); api.focus(o.id); });
      if (problemsFor(o.id).length) { var w = el('span', 'df-warn', ' ⚠'); b.appendChild(w); }
      li.appendChild(b);
      listEl.appendChild(li);
    });
  }

  // ---------- Prüfung ----------

  var problems = (B.problems || []).slice();
  var probEl = document.getElementById('df-problems');
  function problemsFor(id) { return problems.filter(function (p) { return p.id === id; }); }
  function locate(id) {
    for (var pi = 0; pi < S.pages.length; pi++) {
      if (S.pages[pi].some(function (o) { return o.id === id; })) {
        if (view.part !== 'body' || view.page !== pi) show('body', pi);
        if (api) { api.select([id]); api.focus(id); }
        return;
      }
    }
  }
  function showProblems() {
    probEl.textContent = '';
    if (!problems.length) { probEl.appendChild(el('p', 'df-hint', DOC ? T('Nichts offen: das Dokument lässt sich zur Prüfung einreichen.') : T('Nichts offen: das Formular lässt sich zur Prüfung einreichen.'))); return; }
    probEl.appendChild(el('p', 'df-hint', T('Das muss vor der Prüfung noch behoben werden:')));
    var ul = el('ul', 'df-hints');
    problems.forEach(function (p) {
      var li = el('li');
      if (p.id) { var b = btn(p.text, null, function () { locate(p.id); }); li.appendChild(b); } else li.textContent = p.text;
      ul.appendChild(li);
    });
    probEl.appendChild(ul);
  }

  // ---------- Speichern ----------

  var savePromise = null, pdiBar = null;
  function save() {
    if (saving) return;
    stash(); syncMaster();
    var needNote = B.needNote && !noteIn.value.trim();
    if (needNote) { say(T('Bitte einen Änderungsvermerk eintragen.'), true); noteIn.focus(); return; }
    var reflow = S.pages.some(function (p) { return geomChanged(orig, p); });
    if (reflow) S.pages.forEach(function (p) { withLayers(sortLikeServer(p), layerOrder(p), FIXED).forEach(function (o, i) { p[i] = o; }); });
    var body = {
      head_mode: LH ? (S.headMode === 'company' ? '' : S.headMode) : undefined, foot_mode: LH ? (S.footMode === 'company' ? '' : S.footMode) : undefined,
      all_pages: DOC && B.pageChoice ? S.allPages : undefined,
      sessions: DOC && B.sessionsChoice ? S.sessions : undefined,
      format: S.format || undefined,
      edited: edited, note: noteIn.value, reflow: reflow, margin: S.margin, header_h: S.headerH, footer_h: S.footerH, refs: DOC ? undefined : S.refs, doc_header: (B.docHeaders || []).length ? S.docHeader : undefined,
      pages: S.pages.map(function (p, i) { return { body: wireList(p), when: DOC && B.pageChoice ? S.when[i] || '' : undefined, master: S.pm[i] }; }), header: wireList(S.header), footer: wireList(S.footer),
      masters: S.masters.map(function (m) { return { key: m.key, from: m.from, margin: m.margin, header_h: m.headerH, footer_h: m.footerH, header: wireList(m.header), footer: wireList(m.footer) }; }),
      locks: B.lockTokens ? S.locks : undefined, base_rev: D ? B.baseRev : undefined
    };
    saving = true; saveBtn.disabled = true; say(T('Speichert …'));
    var sent = changes; // was danach noch geändert wird, ist nicht gespeichert
    savePromise = fetch(B.urls.save, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { s: r.status, j: j }; }); })
      .then(function (res) {
        saving = false;
        if (res.s === 200 && res.j.ok) {
          edited = res.j.edited || ''; stamp = res.j.stamp || ''; problems = res.j.problems || [];
          body.masters.forEach(function (sent) { S.masters.forEach(function (m) { if (m.key === sent.key) delete m.from; }); }); // jetzt gespeichert
          origin(); setDirty(false); showProblems(); say(T(document.querySelector('[data-ribbon-arg="submit"]') ? 'Gespeichert – als Entwurf. Zur Prüfung oder Freigeben: Menüband, Gruppe „Datei“.' : 'Gespeichert – als Entwurf. Zur Prüfung einreichst du auf der Seite des Dokuments.'));
          if (changes !== sent) setDirty(true);
          if (body.reflow && api) { var keep = api.selection(); build(); if (keep.length && api) api.select(keep); } else { render(); outline(); }
        } else {
          saveBtn.disabled = false;
          say((res.j && res.j.error) || T('Das Speichern ist fehlgeschlagen.'), true);
          if (res.j && res.j.needNote) noteIn.focus();
        }
      })
      .catch(function () { saving = false; saveBtn.disabled = false; say(T('Keine Verbindung zum Server.'), true); });
  }
  saveBtn.addEventListener('click', save);
  var submitted = false;
  G.addEventListener('pageshow', function () { submitted = false; }); // „Zurück“ des Browsers
  document.addEventListener('pdh:design', function (e) {
    if (!e.detail || e.detail.cmd !== 'submit' || submitted) return;
    var step = submitStep(dirty, saving, B.doc, B.rev);
    if (step.msg) { say(T(step.msg), true); return; }
    submitted = true;
    sendStep(step);
  });
  function sendStep(step) {
    var f = document.createElement('form');
    f.method = 'post'; f.action = step.url; f.hidden = true;
    Object.keys(step.fields || {}).forEach(function (k) {
      var i = document.createElement('input');
      i.type = 'hidden'; i.name = k; i.value = step.fields[k];
      f.appendChild(i);
    });
    document.body.appendChild(f);
    f.submit();
  }
  document.addEventListener('pdh:design', function (e) {
    if (!e.detail || e.detail.cmd !== 'release' || submitted) return;
    var step = releaseStep(dirty, saving, B.doc, B.rev, stamp);
    if (step.msg) { say(T(step.msg), true); return; }
    submitted = true; // auch während der Rückfrage kein zweites Absenden
    var ask = G.pdhConfirm ? G.pdhConfirm({ text: T('Revision freigeben? Danach ist sie unveränderlich.'), ok: T('Freigeben') }) : Promise.resolve(false);
    ask.then(function (ok) {
      var now = ok ? releaseStep(dirty, saving, B.doc, B.rev, stamp) : null; // seit der Frage nichts geändert?
      if (!now || now.msg) { submitted = false; if (now) say(T(now.msg), true); return; }
      sendStep(now);
    }, function () { submitted = false; });
  });
  noteIn.addEventListener('input', function () { setDirty(true); });
  (G.pdhDirtyChecks = G.pdhDirtyChecks || []).push(function () { return dirty || saving; });
  G.addEventListener('beforeunload', function (ev) { if (dirty) { ev.preventDefault(); ev.returnValue = ''; } });
  document.addEventListener('keydown', function (ev) {
    if ((ev.ctrlKey || ev.metaKey) && (ev.key === 's' || ev.key === 'S')) { ev.preventDefault(); if (!saveBtn.disabled) save(); }
  });

  // ---------- Menü- und Knopfleiste (pdh-designer-insert.js) ----------

  (function () {
    var PI = G.PDHInsert, host = document.getElementById('pdi-bar');
    if (!PI || !host) return;
    var PX = PI.T;
    function selObj() { var ids = api ? api.selection() : []; return ids.length === 1 ? api.get(ids[0]) : null; }
    function styleObj() { var o = selObj(); return o && (o.type === 'text' || o.type === 'field' || o.type === 'kpi') ? o : null; }
    function item(label, ic, fn) { return { label: label, icon: ic, fn: fn }; }
    function insertItems() {
      var it = [], body = view.part === 'body';
      it.push(item(PX('Textfeld'), 'ti-text-size', function () { place('text', { w: bodyW() }); }));
      if ((B.fields || []).length) it.push(item(PX('Feld'), 'ti-forms', function () { place('field'); }));
      if (body && (!DOC || allowed('table')) && (B.tables || []).length) it.push(item(PX('Tabelle'), 'ti-table', function () { place('table'); }));
      if (DOC && allowed('image') && (B.images || []).length) it.push(item(PX('Bild'), 'ti-photo', function () { place('image'); }));
      if (body && DOC && allowed('repeat') && (B.tables || []).length) it.push(item(T('Wiederholbereich'), 'ti-repeat', placeRepeat));
      it.push(item(PX('Linie'), 'ti-minus', function () { place('line', { w: bodyW(), h: 1 }); }));
      it.push(item(PX('Kasten'), 'ti-square', function () { place('box'); }));
      if (!DOC || allowed('signature')) it.push(item(PX('Unterschriftslinien'), 'ti-signature', function () { place('signature'); }));
      if (!body) {
        it.push(item(PX('Seitenzahl'), 'ti-number', function () { place('pagenumber'); }));
        it.push(item(PX('Datum'), 'ti-calendar', function () { place('date'); }));
      }
      extras().forEach(function (x) { it.push(item(x.label, x.icon, x.fn)); });
      if (!DOC && body) (B.palette || []).forEach(function (p) { it.push(item(p.label, p.icon, function () { addInput(p.type); })); });
      return it;
    }
    var ins = B.insert || {};
    function previewPdf() {
      var win = G.open('', '_blank');
      var go = function () { if (win) win.location = B.urls.preview; };
      if (dirty && !saving) {
        save();
        (savePromise || Promise.resolve()).then(function () { if (dirty) { if (win) win.close(); } else go(); });
      } else go();
    }
    var aligns = [['left', 'Links'], ['hcenter', 'Mitte waagrecht'], ['right', 'Rechts'], ['top', 'Oben'], ['vcenter', 'Mitte senkrecht'], ['bottom', 'Unten']];
    pdiBar = PI.mount(host, {
      selected: styleObj,
      say: function (m) { say(m); },
      menus: [
        { label: PX('Datei'), items: [item(PX('Speichern'), 'ti-device-floppy', function () { if (!saveBtn.disabled) save(); }), item(PX('Vorschau'), 'ti-eye', previewPdf)] },
        { label: PX('Bearbeiten'), items: [
          item(PX('Rückgängig'), 'ti-arrow-back-up', function () { if (api) api.undo(); }), item(PX('Wiederholen'), 'ti-arrow-forward-up', function () { if (api) api.redo(); }),
          item(PX('Duplizieren'), 'ti-copy', function () { if (api) dup(); }), item(PX('Löschen'), 'ti-trash', function () { if (api) api.remove(); }),
          { sep: true }, item(PX('Nach vorn'), 'ti-stack-front', function () { if (api) api.order('front'); }), item(PX('Nach hinten'), 'ti-stack-back', function () { if (api) api.order('back'); })
        ].concat([{ sep: true }], aligns.map(function (a) { return item(PX('Ausrichten') + ': ' + PX(a[1]), 'ti-layout-align-' + (a[0] === 'hcenter' ? 'center' : a[0] === 'vcenter' ? 'middle' : a[0]), function () { if (api) api.align(a[0]); }); })) },
        { label: PX('Einfügen'), items: insertItems },
        { label: PX('Ansicht'), items: [item(PX('Ganze Seite'), 'ti-zoom-reset', function () { if (api) api.zoomFit(); })] }
      ],
      vars: {
        fields: ins.fields || [],
        pick: function (f) {
          var o = selObj(), ta = o && o.type === 'text' ? panel.querySelector('textarea') : null;
          if (ta) {
            var r = PI.insertText(ta.value, ta.selectionStart, ta.selectionEnd, PI.token(f.key));
            ta.value = r.value; ta.dispatchEvent(new Event('change', { bubbles: true }));
            try { ta.focus(); ta.setSelectionRange(r.caret, r.caret); } catch (e) { /* Schreibmarke nur Komfort */ }
            return PX('{name} steht jetzt im Text.').replace('{name}', f.label);
          }
          var n = place('text', { w: bodyW(), text: PI.token(f.key) });
          return n ? PX('{name} liegt als neues Textfeld auf der Fläche.').replace('{name}', f.label) : '';
        }
      },
      ai: ins.ai ? { ok: !!ins.ai.ok, why: ins.ai.why, url: ins.ai.url, fields: ins.fields || [], types: ins.types || [], apply: function (items) {
        var n = 0;
        items.forEach(function (x) {
          var o = null;
          if (x.type === 'text') o = place('text', { w: bodyW(), text: x.text });
          else if (x.type === 'field') o = place('field', { field: x.field, text: x.text || '' });
          else if (x.type === 'line') o = place('line', { w: bodyW(), h: 1 });
          else if (x.type === 'box') o = place('box');
          if (o) n++;
        });
        return PX('{n} Objekte aus dem KI-Vorschlag angelegt.').replace('{n}', n);
      } } : null,
      fonts: {
        family: { options: fontOptions(null), get: function (o) { return o.style.font || ''; }, set: function (v) { var o = styleObj(); if (o) stylePatch(o, 'font', v || null); } },
        size: { min: 4, max: 72, step: 0.5, get: function (o) { return Math.round((o.style.size || 0) / PT * 10) / 10 || ''; }, set: function (n) { var o = styleObj(); if (o) stylePatch(o, 'size', r2(clamp(n, 4, 72) * PT)); } },
        bold: { get: function (o) { return !!o.style.bold; }, set: function (v) { var o = styleObj(); if (o) stylePatch(o, 'bold', v ? true : null); } },
        italic: { get: function (o) { return !!o.style.italic; }, set: function (v) { var o = styleObj(); if (o) stylePatch(o, 'italic', v ? true : null); } },
        align: { get: function (o) { return o.style.align || 'left'; }, set: function (v) { var o = styleObj(); if (o) stylePatch(o, 'align', v === 'left' ? null : v); } }
      },
      preview: previewPdf
    });
  })();
  build();
  showProblems();
})(typeof window !== 'undefined' ? window : globalThis);

// Menü- und Knopfleiste der Designer (0.82.361): Menüs Datei, Bearbeiten, Einfügen, Ansicht, dazu „Variable einfügen“ (durchsuchbare
// Liste nach Gruppen mit Beispielwert), „Mit KI vorschlagen“, Schriftwahl und „Vorschau“. Gemeinsam für Etikett, Folie, Formular,
// Protokoll, Schein und Mail; jeder Designer reicht seine Aktionen als Beschreibung herein (PDHInsert.mount).
// Reine Rechenfunktionen (gruppieren, filtern, Text an der Schreibmarke einfügen) stehen oben und sind per Node testbar.
// Keine Vorlagen-Syntax; Texte über cfg.T (pdhT bzw. Datenblock der Seite).
(function (G) {
  'use strict';

  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }

  // Texte: Datenblock pdi-t der Seite, sonst pdhT, sonst der deutsche Text selbst.
  var PT = null;
  function pdiT(k) {
    if (PT === null) { try { PT = JSON.parse(document.getElementById('pdi-t').textContent) || {}; } catch (e) { PT = {}; } }
    if (own(PT, k) && PT[k]) return PT[k];
    return typeof G.pdhT === 'function' ? G.pdhT(k) : k;
  }

  // ---------- Rechnen ----------

  // Gruppen in der Reihenfolge ihres ersten Auftretens; Einträge behalten ihre Reihenfolge.
  function groups(fields) {
    var order = [], by = {};
    (fields || []).forEach(function (f) {
      var g = f.group || '';
      if (!own(by, g)) { by[g] = []; order.push(g); }
      by[g].push(f);
    });
    return order.map(function (g) { return { name: g, items: by[g] }; });
  }

  // Suche ohne Rücksicht auf Groß-/Kleinschreibung in Beschriftung, Schlüssel und Beispielwert; Wörter müssen alle vorkommen.
  function filter(fields, q) {
    var words = String(q || '').toLowerCase().split(/\s+/).filter(Boolean);
    if (!words.length) return (fields || []).slice();
    return (fields || []).filter(function (f) {
      var hay = ((f.label || '') + ' ' + (f.key || '') + ' ' + (f.sample || '')).toLowerCase();
      return words.every(function (w) { return hay.indexOf(w) >= 0; });
    });
  }

  function token(key) { return '{' + key + '}'; }

  // Fügt ins Textfeld an der Schreibmarke (oder ersetzt die Auswahl) ein; ohne Marke ans Ende.
  function insertText(value, start, end, ins) {
    value = String(value == null ? '' : value);
    var s = typeof start === 'number' ? start : value.length;
    var e = typeof end === 'number' ? end : s;
    if (s > e) { var x = s; s = e; e = x; }
    s = Math.max(0, Math.min(s, value.length)); e = Math.max(s, Math.min(e, value.length));
    return { value: value.slice(0, s) + ins + value.slice(e), caret: s + ins.length };
  }

  // Beschreibung eines KI-Vorschlags für die Vorschau (nur Text, nie HTML).
  function describeItem(it, labels, T) {
    var lab = function (k) { return own(labels || {}, k) ? labels[k] : k; };
    switch (it.type) {
      case 'text': return T('Text') + ': ' + String(it.text || '').replace(/\{([^{}]*)\}/g, function (m, k) { return '{' + lab(k) + '}'; });
      case 'field': return T('Feld') + ': ' + (it.text ? it.text + ' ' : '') + '{' + lab(it.field) + '}';
      case 'line': return T('Linie');
      case 'box': return T('Kasten');
      case 'barcode': return T('Barcode') + ': ' + lab(it.field);
    }
    return String(it.type || '');
  }

  // Prüfung auf der Seite: dieselben Regeln wie der Server (zweite Schranke; maßgebend bleibt die Prüfung des Servers).
  function safeItems(items, fields, types) {
    var keys = {}, ok = {};
    (fields || []).forEach(function (f) { keys[f.key] = true; });
    (types || []).forEach(function (t) { ok[t] = true; });
    return (items || []).filter(function (it) {
      if (!it || !ok[it.type]) return false;
      if (it.type === 'field' || it.type === 'barcode') return !!keys[it.field];
      if (it.type === 'text') {
        if (!it.text || /[<>]/.test(it.text)) return false;
        var bad = false;
        String(it.text).replace(/\{([^{}]*)\}/g, function (m, k) { if (!keys[k]) bad = true; return m; });
        return !bad;
      }
      return true;
    }).slice(0, 12);
  }

  // ---------- Oberfläche ----------

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function icon(name) { var i = el('i', 'ti ' + name); i.setAttribute('aria-hidden', 'true'); return i; }
  function button(T, label, ic, fn, title, cls) {
    var b = el('button', cls || 'btn btn-small');
    b.type = 'button';
    if (ic) { b.appendChild(icon(ic)); b.appendChild(document.createTextNode(' ')); }
    b.appendChild(document.createTextNode(label));
    if (title) b.title = title;
    if (fn) b.addEventListener('click', fn);
    return b;
  }

  // Im Menüband liegt das Feld frei über der Seite (das Band scrollt waagrecht und würde es abschneiden): unter dem Knopf, im Bild.
  function placeFixed(btn, pop) {
    if (!btn.closest || !btn.closest('.ribbon-slot')) { pop.style.top = pop.style.left = ''; return; }
    var r = btn.getBoundingClientRect(), w = pop.offsetWidth || 0, vw = document.documentElement.clientWidth;
    pop.style.top = Math.round(r.bottom + 4) + 'px';
    pop.style.left = Math.max(8, Math.min(Math.round(r.left), vw - w - 8)) + 'px';
    pop.style.maxHeight = Math.max(160, window.innerHeight - r.bottom - 16) + 'px';
  }

  function mount(host, cfg) {
    var T = pdiT;
    var open = null;                       // { btn, pop }
    var refreshers = [];
    host.textContent = '';
    host.classList.add('pdi-bar');
    host.setAttribute('role', 'toolbar');
    host.setAttribute('aria-label', T('Menü- und Knopfleiste'));

    function closeAll() {
      if (open) { open.pop.hidden = true; open.btn.setAttribute('aria-expanded', 'false'); open = null; }
    }
    // Ein Knopf mit aufklappendem Feld (Menü, Variablenliste, KI).
    function popper(label, ic, build, title, wide) {
      var wrap = el('span', 'pdi-pop');
      var b = button(T, label, ic, null, title);
      b.setAttribute('aria-haspopup', 'true'); b.setAttribute('aria-expanded', 'false');
      var pop = el('div', 'pdi-panel' + (wide ? ' pdi-wide' : '')); pop.hidden = true;
      b.addEventListener('click', function (e) {
        e.stopPropagation();
        if (open && open.pop === pop) { closeAll(); return; }
        closeAll();
        pop.textContent = '';
        build(pop, closeAll);
        pop.hidden = false; b.setAttribute('aria-expanded', 'true'); open = { btn: b, pop: pop };
        placeFixed(b, pop);
        var first = pop.querySelector('input,textarea,button');
        if (first) first.focus();
      });
      wrap.appendChild(b); wrap.appendChild(pop);
      wrap.addEventListener('keydown', function (e) {
        if (e.key === 'Escape') { closeAll(); b.focus(); }
        if (pop.getAttribute('role') === 'menu' && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
          var items = Array.prototype.slice.call(pop.querySelectorAll('[role=menuitem]:not([disabled])'));
          var i = items.indexOf(document.activeElement);
          i = e.key === 'ArrowDown' ? (i + 1) % items.length : (i - 1 + items.length) % items.length;
          if (items[i]) { items[i].focus(); e.preventDefault(); }
        }
      });
      return wrap;
    }
    document.addEventListener('click', function (e) { if (open && !open.pop.parentNode.contains(e.target)) closeAll(); });

    // ----- Menüs -----
    var row1 = el('div', 'pdi-row'), row2 = el('div', 'pdi-row');
    (cfg.menus || []).forEach(function (m) {
      row1.appendChild(popper(m.label, null, function (pop, close) {
        pop.setAttribute('role', 'menu');
        (typeof m.items === 'function' ? m.items() : m.items).forEach(function (it) {
          if (it.sep) { pop.appendChild(el('hr', 'pdi-sep')); return; }
          var b = button(T, it.label, it.icon, function () { close(); it.fn(); }, it.title, 'pdi-item');
          b.setAttribute('role', 'menuitem');
          if (it.disabled && it.disabled()) b.disabled = true;
          pop.appendChild(b);
        });
      }));
    });
    host.appendChild(row1);

    // ----- Variable einfügen -----
    var V = cfg.vars;
    if (V) {
      row2.appendChild(popper(T('Variable einfügen'), 'ti-braces', function (pop) {
        pop.appendChild(el('h4', 'pdi-h', T('Variable einfügen')));
        var q = el('input', 'form-input'); q.type = 'search'; q.placeholder = T('Variable suchen …'); q.setAttribute('aria-label', T('Variable suchen …'));
        pop.appendChild(q);
        var msg = el('p', 'pdi-msg'); msg.setAttribute('role', 'status'); msg.setAttribute('aria-live', 'polite');
        var list = el('div', 'pdi-vars');
        function draw() {
          list.textContent = '';
          var found = filter(V.fields, q.value);
          if (!(V.fields || []).length) { list.appendChild(el('p', 'pdi-empty', V.empty || T('Für diese Art gibt es keine Variablen.'))); return; }
          if (!found.length) { list.appendChild(el('p', 'pdi-empty', T('Keine Variable gefunden.'))); return; }
          groups(found).forEach(function (g) {
            if (g.name) list.appendChild(el('h5', 'pdi-gh', g.name));
            g.items.forEach(function (f) {
              var b = el('button', 'pdi-var'); b.type = 'button';
              b.appendChild(el('span', 'pdi-vl', f.label));
              b.appendChild(el('code', 'pdi-vk', token(f.key)));
              if (f.sample) b.appendChild(el('span', 'pdi-vs', T('Beispiel') + ': ' + f.sample));
              b.addEventListener('click', function () { msg.textContent = V.pick(f) || ''; });
              list.appendChild(b);
            });
          });
        }
        q.addEventListener('input', draw);
        pop.appendChild(list); pop.appendChild(msg);
        draw();
      }, T('Variablen und Platzhalter in den Text einfügen'), true));
    }

    // ----- Mit KI vorschlagen -----
    var A = cfg.ai;
    if (A) {
      var aib = popper(T('Mit KI vorschlagen'), 'ti-sparkles', function (pop, close) {
        pop.appendChild(el('h4', 'pdi-h', T('Mit KI vorschlagen')));
        if (!A.ok) { pop.appendChild(el('p', 'pdi-empty', A.why || T('Die KI ist nicht eingerichtet.'))); return; }
        pop.appendChild(el('p', 'pdi-hint', T('Beschreibe in einem Satz, was du brauchst. Die KI sieht nur deine Beschreibung und die Namen der Variablen, keine Daten. Du siehst den Vorschlag, bevor etwas übernommen wird.')));
        var ta = el('textarea', 'form-input'); ta.rows = 3; ta.maxLength = 400; ta.setAttribute('aria-label', T('Was brauchst du?'));
        ta.placeholder = T('z. B. Kopf mit Anlage und Datum');
        pop.appendChild(ta);
        var go = button(T, T('Vorschlag holen'), 'ti-wand', null, null, 'btn btn-small btn-primary');
        var msg = el('p', 'pdi-msg'); msg.setAttribute('role', 'status'); msg.setAttribute('aria-live', 'polite');
        var res = el('div', 'pdi-res');
        var labels = {}; (A.fields || []).forEach(function (f) { labels[f.key] = f.label; });
        var items = null;
        go.addEventListener('click', function () {
          var text = ta.value.trim();
          if (text.length < 3) { msg.textContent = T('Beschreibe in einem Satz, was du brauchst.'); return; }
          go.disabled = true; msg.textContent = T('Die KI denkt nach …'); res.textContent = ''; items = null;
          fetch(A.url, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ prompt: text }) })
            .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { ok: r.ok, j: j }; }); })
            .then(function (x) {
              go.disabled = false;
              if (!x.ok) { msg.textContent = (x.j && x.j.error) || T('Die KI hat nicht geantwortet.'); return; }
              items = safeItems(x.j.items, A.fields, A.types);
              if (!items.length) { msg.textContent = T('Die KI hat keinen brauchbaren Vorschlag gemacht.'); return; }
              msg.textContent = x.j.summary || T('Vorschlag der KI');
              var ul = el('ul', 'pdi-prev');
              items.forEach(function (it) { ul.appendChild(el('li', null, describeItem(it, labels, T))); });
              res.appendChild(ul);
              var row = el('div', 'pdi-actions');
              row.appendChild(button(T, T('Übernehmen'), 'ti-check', function () { var m = A.apply(items); close(); if (m && cfg.say) cfg.say(m); }, null, 'btn btn-small btn-primary'));
              row.appendChild(button(T, T('Verwerfen'), 'ti-x', function () { res.textContent = ''; msg.textContent = ''; items = null; }));
              res.appendChild(row);
            })
            .catch(function () { go.disabled = false; msg.textContent = T('Keine Verbindung zum Server.'); });
        });
        pop.appendChild(go); pop.appendChild(msg); pop.appendChild(res);
      }, A.ok ? T('Die KI schlägt Objekte aus den vorhandenen Variablen vor') : (A.why || ''), true);
      if (!A.ok) { var ab = aib.querySelector('button'); ab.classList.add('pdi-off'); ab.setAttribute('aria-disabled', 'true'); }
      row2.appendChild(aib);
    }

    // ----- Schrift -----
    var F = cfg.fonts;
    if (F) {
      var g = el('span', 'pdi-font'); g.setAttribute('role', 'group'); g.setAttribute('aria-label', T('Schrift'));
      if (F.family) {
        var fs = el('select', 'form-input pdi-sel'); fs.setAttribute('aria-label', T('Schriftart'));
        F.family.options.forEach(function (o) { var op = el('option', null, o[1]); op.value = o[0]; fs.appendChild(op); });
        fs.addEventListener('change', function () { F.family.set(fs.value); });
        g.appendChild(fs); refreshers.push(function (s) { fs.value = (s && F.family.get(s)) || ''; fs.disabled = !s; });
      }
      var sz = el('input', 'form-input pdi-num'); sz.type = 'number'; sz.min = F.size.min || 4; sz.max = F.size.max || 72; sz.step = F.size.step || 0.5; sz.setAttribute('aria-label', T('Schriftgröße (pt)'));
      sz.title = T('Schriftgröße (pt)');
      sz.addEventListener('change', function () { var n = Number(sz.value); if (isFinite(n) && n > 0) F.size.set(n); });
      g.appendChild(sz); refreshers.push(function (s) { sz.value = s ? (F.size.get(s) || '') : ''; sz.disabled = !s; });
      [['bold', 'Fett', 'ti-bold'], ['italic', 'Kursiv', 'ti-italic']].forEach(function (p) {
        if (!F[p[0]]) return;
        var b = button(T, '', p[2], null, T(p[1]), 'btn btn-small pdi-tog'); b.setAttribute('aria-label', T(p[1])); b.setAttribute('aria-pressed', 'false');
        b.addEventListener('click', function () { F[p[0]].set(b.getAttribute('aria-pressed') !== 'true'); });
        g.appendChild(b); refreshers.push(function (s) { b.setAttribute('aria-pressed', s && F[p[0]].get(s) ? 'true' : 'false'); b.disabled = !s; });
      });
      if (F.align) {
        var as = el('select', 'form-input pdi-sel'); as.setAttribute('aria-label', T('Ausrichtung'));
        [['left', 'Links'], ['center', 'Zentriert'], ['right', 'Rechts']].forEach(function (o) { var op = el('option', null, T(o[1])); op.value = o[0]; as.appendChild(op); });
        as.addEventListener('change', function () { F.align.set(as.value); });
        g.appendChild(as); refreshers.push(function (s) { as.value = (s && F.align.get(s)) || 'left'; as.disabled = !s; });
      }
      if (F.color) {
        var co = el('input', 'pdi-color'); co.type = 'color'; co.setAttribute('aria-label', T('Textfarbe')); co.title = T('Textfarbe');
        co.addEventListener('change', function () { F.color.set(co.value); });
        g.appendChild(co); refreshers.push(function (s) { var v = s && F.color.get(s); if (v) co.value = v; co.disabled = !s; });
      }
      row2.appendChild(g);
    }

    // ----- Vorschau -----
    if (cfg.preview) row2.appendChild(button(T, T('Vorschau'), 'ti-eye', cfg.preview, T('Zeigt das Ergebnis mit Beispielwerten, wie die Ausgabe es erzeugt – ohne zu speichern')));
    host.appendChild(row2);

    function refresh() {
      var s = cfg.selected ? cfg.selected() : null;
      refreshers.forEach(function (fn) { fn(s); });
    }
    refresh();
    return { refresh: refresh, close: closeAll };
  }

  // Bild des Erscheinungsbilds als Bild des Dokuments anlegen (Server kopiert; Auslieferung nur über die geprüfte Bildroute).
  function brandImage(url, source) {
    return fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ source: source }) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { if (!r.ok) throw new Error((j && j.error) || ''); return j; }); });
  }

  // ---------- Menüband ----------

  function saveButton() { return document.getElementById('dl-save') || document.getElementById('df-save') || document.getElementById('ds-save'); }

  // Hängt die vom Designer gebauten Leisten in die Plätze des Menübands um (nur neuer Rahmen; sonst fehlen die Plätze und alles bleibt
  // im Inhalt). Die Knöpfe sind dieselben Elemente, ihre Funktionen ändern sich nicht. Gibt true zurück, wenn umgehängt wurde.
  function dock(doc) {
    var rb = doc.querySelector('.ribbon');
    if (!rb) return false;
    var slot = function (n) { return rb.querySelector('[data-design-slot="' + n + '"]'); };
    var menus = slot('menus'), ins = slot('insert'), tools = slot('tools'), bar = doc.getElementById('pdi-bar'), moved = false;
    if (bar && menus && ins && bar.children.length >= 2) {
      menus.appendChild(bar.children[0]); ins.appendChild(bar.children[0]); bar.hidden = true; moved = true;
    }
    if (tools) {
      ['dl-tools', 'df-tools', 'ds-tools'].forEach(function (id) { var t = doc.getElementById(id); if (t) { tools.appendChild(t); moved = true; } });
    }
    return moved;
  }

  // „Speichern“ im Band löst den Speichern-Knopf des Designers aus und folgt dessen Sperre (frei erst bei Änderungen).
  function wireSave() {
    var b = saveButton();
    if (!b) return;
    var sync = function () {
      Array.prototype.forEach.call(document.querySelectorAll('.ribbon [data-ribbon-action="design-cmd"][data-ribbon-arg="save"]'), function (x) { x.disabled = !!b.disabled; });
    };
    sync();
    if (typeof MutationObserver === 'function') new MutationObserver(sync).observe(b, { attributes: true, attributeFilter: ['disabled'] });
    document.addEventListener('pdh:design', function (e) {
      if (e.detail && e.detail.cmd === 'save' && !b.disabled) b.click();
    });
  }

  if (typeof document !== 'undefined') {
    document.addEventListener('DOMContentLoaded', function () { dock(document); wireSave(); });
  }

  G.PDHInsert = { dock: dock, T: pdiT, groups: groups, filter: filter, token: token, insertText: insertText, describeItem: describeItem, safeItems: safeItems, mount: mount, brandImage: brandImage };
  if (typeof module !== 'undefined' && module.exports) module.exports = G.PDHInsert;
})(typeof window !== 'undefined' ? window : globalThis);

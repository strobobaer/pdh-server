// Assistent am Anlagenterminal (terminal_wizard.go, Modus assistent): ein Bildschirm statt langer Formulare.
// Dieses Muster liefert Ablauf, Anlagenwahl (Schritt „wo“), Prüfen (Schritt „pruefen“), Blättern ohne Scrollen,
// Leerlauf-Hinweis, Kartenwechsel ohne Neuladen, Bildschirmtastatur und das genau einmalige Absenden.
// Die Funktionen (Störung, Ticket, Stillstand, Rüsten, Nachtragen) melden sich unten mit TW.register an.
// Stil wie terminal.js (var/function); unter node: module.exports = TW (reine Hilfsfunktionen und Tests).
(function () {
  'use strict';
  var TW = { defs: {} };

  var MIN_W = 220, MIN_H = 72, GAP = 12; // kleinste Taste und Abstand (Trefferfläche mindestens 64 px)
  var T_NOPERM = 'Keine Berechtigung';
  var T_OFF = 'Diese Funktion ist am Terminal gerade ausgeschaltet.';
  var T_FAIL = 'Das hat nicht geklappt – bitte nochmal versuchen.';
  var T_OFFLINE = 'Keine Verbindung – die Eingaben stehen noch da. Bitte nochmal versuchen.';
  var T_PLANT_NOPERM = 'Keine Berechtigung für diese Anlage';

  // ---- reine Hilfsfunktionen ----

  // Wie viele Tasten passen auf die freie Fläche (mindestens 1 × 1)?
  TW.pageSize = function (w, h, minW, minH, gap) {
    var cols = Math.max(1, Math.floor(((w || 0) + gap) / (minW + gap)));
    var rows = Math.max(1, Math.floor(((h || 0) + gap) / (minH + gap)));
    return { cols: cols, rows: rows, size: cols * rows };
  };

  // Seite n (ab 0) einer Liste; n wird auf 0…pages−1 begrenzt.
  TW.page = function (items, size, n) {
    size = Math.max(1, size | 0);
    var pages = Math.max(1, Math.ceil(items.length / size));
    n = Math.min(Math.max(0, n | 0), pages - 1);
    return { items: items.slice(n * size, n * size + size), n: n, pages: pages };
  };

  // Eine Ebene des Anlagenbaums: der geöffnete Knoten, der Weg dorthin (ohne ihn) und seine Unteranlagen.
  TW.level = function (data, nodeId) {
    var by = {}, kids = {};
    (data.nodes || []).forEach(function (n) {
      by[n.id] = n;
      (kids[n.parent] = kids[n.parent] || []).push(n);
    });
    var id = by[nodeId] ? nodeId : data.root;
    var here = by[id] || { id: id, name: data.rootName || '' };
    var crumbs = [];
    for (var cur = here.parent, i = 0; cur && by[cur] && i < 50; i++) {
      crumbs.unshift({ id: cur, name: by[cur].name });
      cur = by[cur].parent;
    }
    var items = (kids[id] || []).filter(function (n) { return n.id !== id; }).map(function (n) {
      return { id: n.id, name: n.name, kids: !!(kids[n.id] && kids[n.id].length) };
    });
    return { here: { id: id, name: here.name }, crumbs: crumbs, items: items };
  };

  // Antwort eines Schreibwegs. status 0 = kein Netz. Ohne JSON gilt der Text nach dem Status.
  TW.reply = function (status, isJSON, body) {
    var r = { ok: false, step: '', text: '', again: false, unclear: false, busy: false, reload: false, offline: false };
    if (!status) { r.offline = true; return r; }
    if (isJSON && body && typeof body === 'object') {
      r.ok = body.ok === true;
      r.step = typeof body.step === 'string' ? body.step : '';
      r.text = String(body.error || body.message || '');
      r.again = body.again === true;
      r.unclear = body.unclear === true;
      r.busy = body.busy === true;
      r.reload = body.reload === true;
      if (!r.ok && !r.text) r.text = status === 403 ? T_NOPERM : status === 404 ? T_OFF : T_FAIL;
      return r;
    }
    r.text = status === 403 ? T_NOPERM : status === 404 ? T_OFF : T_FAIL;
    return r;
  };

  // Wann erscheint „Noch da?“ (Sekunden nach der letzten Berührung)? 20 s vor der Rückkehr, bei kurzer Zeit die Hälfte.
  TW.warnAt = function (idle) {
    idle = idle | 0;
    if (idle <= 0) return 0;
    if (idle < 40) return Math.floor(idle / 2);
    return idle - 20;
  };

  // Einmal-Kennung: 32 Hex-Zeichen (Server: [0-9a-f]{16,64}).
  TW.newOnce = function (cryptoObj) {
    var b = [], i;
    if (cryptoObj && cryptoObj.getRandomValues) {
      var a = new Uint8Array(16);
      cryptoObj.getRandomValues(a);
      for (i = 0; i < 16; i++) b.push(a[i]);
    } else {
      for (i = 0; i < 16; i++) b.push(Math.floor(Math.random() * 256));
    }
    return b.map(function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
  };

  // ---- Anmeldung der Funktionen ----

  // def = { steps(s, env) → [Schlüssel …], render: {<Schlüssel>: function (ui, s)}, check: {<Schlüssel>: function (s) → ''|Text},
  //         submit(s) → { url, fields: [[Name, Wert] …], files: [Blob …] }, read: true|false (Leseroute je Anlage),
  //         summary(s) → [[Name, Wert] …] (Zeilen in „Prüfen“), finish: Text der Abschlusstaste }
  TW.register = function (fn, def) { TW.defs[fn] = def; };

  // ---- Seite ----

  TW.start = function (doc, win) {
    var dataEl = doc.getElementById('tw-data');
    if (!dataEl) return null;
    var data;
    try { data = JSON.parse(dataEl.textContent); } catch (e) { return null; }
    var def = TW.defs[data.fn];
    if (!def) return null;
    var body = doc.body;
    var q = function (sel) { return doc.querySelector(sel); };
    var el = {
      plant: q('[data-tw-plant]'), dots: q('[data-tw-dots]'), person: q('[data-tw-person]'),
      loginBtn: q('[data-tw-loginbtn]'), hint: q('[data-tw-cardhint]'), q: q('[data-tw-q]'), sub: q('[data-tw-sub]'),
      note: q('[data-tw-note]'), body: q('[data-tw-body]'), pager: q('[data-tw-pager]'), pageinfo: q('[data-tw-pageinfo]'),
      prev: q('[data-tw-prevpage]'), nextp: q('[data-tw-nextpage]'), back: q('[data-tw-back]'), next: q('[data-tw-next]'),
      cancel: q('[data-tw-cancel]'), ask: q('[data-tw-ask]'), askYes: q('[data-tw-ask-yes]'), askNo: q('[data-tw-ask-no]'),
      foot: q('.tw-foot'), idle: q('[data-tw-idle]'), done: q('[data-tw-done]'), doneMsg: q('[data-tw-donemsg]'),
      login: q('[data-tw-login]'), loginClose: q('[data-tw-login-close]')
    };
    var by = {};
    (data.nodes || []).forEach(function (n) { by[n.id] = n; });
    var s = {
      step: '', infra: '', infraName: '', nav: data.root, plant: {}, once: '', sending: false, touched: false,
      person: data.person || '', loginOn: false, retry: false, pages: {}, done: false
    };
    var plantP = {}; // laufende und fertige Abfragen der Leseroute je Anlage
    var pagerGo = null, relayout = null, nextOff = false, nextLabel = '', loadErr = false;

    // ----- kleine Helfer -----
    var setVar = function (node, k, v) {
      if (node.style && node.style.setProperty) node.style.setProperty(k, String(v)); else node.style[k] = String(v);
    };
    var mk = function (tag, cls, text) {
      var n = doc.createElement(tag);
      if (cls) n.className = cls;
      if (text !== undefined) n.textContent = text;
      return n;
    };
    var plantLabel = function (id) {
      if (!by[id]) return '';
      if (id === data.root) return by[id].name;
      var names = [];
      for (var cur = id, i = 0; cur && cur !== data.root && by[cur] && i < 50; i++) { names.unshift(by[cur].name); cur = by[cur].parent; }
      return names.join(' › ');
    };
    var env = function () { return { pick: data.pick, data: data, person: s.person, card: s.person !== '' }; };
    var stepList = function () { return def.steps(s, env()); };
    var position = function () {
      var list = stepList();
      var i = list.indexOf(s.step);
      if (i < 0) { i = 0; s.step = list[0]; }
      return { list: list, i: i };
    };
    var blocked = function () { var p = s.plant[s.infra]; return !!(s.infra && p && p.can === false); };
    var leave = function (url) { win.location.replace(url); };

    // ----- Kopf -----
    var syncHead = function () {
      var hasBar = !!q('[data-card-bar]');
      el.person.textContent = s.person;
      el.person.hidden = !s.person;
      if (el.loginBtn) el.loginBtn.hidden = !(hasBar && !s.person && s.loginOn);
      if (el.hint) el.hint.hidden = !(hasBar && !s.person && !s.loginOn);
      el.plant.textContent = s.infra ? plantLabel(s.infra) : '';
    };
    var paintDots = function (pos) {
      el.dots.textContent = '';
      pos.list.forEach(function (k, i) { el.dots.appendChild(mk('li', i < pos.i ? 'done' : i === pos.i ? 'on' : '')); });
      el.dots.setAttribute('aria-label', 'Schritt ' + (pos.i + 1) + ' von ' + pos.list.length);
    };
    var syncButtons = function () {
      var pos = position();
      var last = pos.i >= pos.list.length - 1;
      el.next.textContent = nextLabel || (s.retry && last ? 'Nochmal' : last ? (def.finish || 'Senden') : 'Weiter');
      el.next.disabled = !!(s.sending || nextOff || blocked());
      el.back.disabled = !!(s.sending || (pos.i === 0 && !(s.step === 'wo' && s.nav !== data.root)));
      el.cancel.disabled = !!s.sending;
    };

    // ----- Bausteine für die Schritte -----
    var ui = {
      data: data, s: s,
      el: mk,
      q: function (t) { el.q.textContent = t; },
      sub: function (t) { el.sub.textContent = t || ''; el.sub.hidden = !t; },
      note: function (t) { el.note.textContent = t || ''; el.note.hidden = !t; },
      touch: function () { s.touched = true; },
      nextOff: function (off) { nextOff = !!off; },
      nextLabel: function (t) { nextLabel = t || ''; },
      clear: function () {
        el.body.textContent = '';
        pagerGo = null; relayout = null;
        el.pager.classList.add('tw-off');
      },
      // Tasten in Seiten (kein Scrollen): items = [{id, label, sub, on, cls}], onPick(item)
      grid: function (items, onPick, key) {
        var g = mk('div', 'tw-grid');
        el.body.appendChild(g);
        key = key || s.step;
        var draw = function () {
          var sz = TW.pageSize(g.clientWidth, g.clientHeight, MIN_W, MIN_H, GAP);
          var p = TW.page(items, sz.size, s.pages[key] || 0);
          s.pages[key] = p.n;
          g.textContent = '';
          setVar(g, '--tw-cols', sz.cols);
          setVar(g, '--tw-rows', sz.rows);
          p.items.forEach(function (it) {
            var b = mk('button', 'tw-tile' + (it.on ? ' on' : '') + (it.cls ? ' ' + it.cls : ''));
            b.setAttribute('type', 'button');
            b.setAttribute('data-id', it.id);
            b.appendChild(mk('span', '', it.label));
            if (it.sub) b.appendChild(mk('small', '', it.sub));
            b.addEventListener('click', function () { onPick(it); });
            g.appendChild(b);
          });
          el.pager.classList.toggle('tw-off', p.pages < 2);
          el.pageinfo.textContent = (p.n + 1) + ' / ' + p.pages;
          el.prev.disabled = p.n === 0;
          el.nextp.disabled = p.n >= p.pages - 1;
        };
        pagerGo = function (d) { s.pages[key] = (s.pages[key] || 0) + d; draw(); };
        relayout = draw;
        draw();
      },
      // Textfeld oben im Schritt; Enter im einzeiligen Feld = „Weiter“
      field: function (o) {
        var wrap = mk('div', 'tw-field');
        if (o.label) wrap.appendChild(mk('label', '', o.label));
        var inp = mk(o.multiline ? 'textarea' : 'input');
        if (!o.multiline) inp.setAttribute('type', 'text');
        if (o.max) inp.setAttribute('maxlength', String(o.max));
        if (o.label) inp.setAttribute('aria-label', o.label);
        inp.value = s[o.key] || '';
        inp.addEventListener('input', function () { s[o.key] = inp.value; s.touched = true; });
        if (!o.multiline) {
          inp.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); onNext(); } });
        }
        wrap.appendChild(inp);
        el.body.appendChild(wrap);
        return inp;
      },
      // Zusammenfassung: rows = [[Name, Wert] …]
      lines: function (rows) {
        var box = mk('div', 'tw-sum');
        rows.forEach(function (r) {
          var d = mk('div');
          d.appendChild(mk('b', '', r[0]));
          d.appendChild(mk('span', '', r[1]));
          box.appendChild(d);
        });
        el.body.appendChild(box);
      },
      send: function () { send(); }
    };

    // ----- Schritte des Musters -----
    var base = {
      render: {
        // Wo? – Anlage in Ebenen wählen; ein Blatt wählt und geht weiter
        wo: function (u) {
          var lv = TW.level(data, s.nav);
          u.q('Wo?');
          u.sub(lv.crumbs.concat([lv.here]).map(function (c) { return c.name; }).join(' › '));
          var items = [{ id: lv.here.id, label: lv.here.name + ' wählen', cls: 'here', on: s.infra === lv.here.id }];
          lv.items.forEach(function (n) {
            items.push({ id: n.id, label: n.name, sub: n.kids ? 'Unteranlagen …' : '', kids: n.kids, on: s.infra === n.id });
          });
          u.grid(items, function (it) {
            if (it.kids && it.id !== lv.here.id) { s.nav = it.id; render(); return; }
            choose(it.id);
          }, 'wo:' + lv.here.id);
          if (!s.infra) u.nextOff(true);
        },
        // Prüfen – Zusammenfassung, ohne Anmeldung das freiwillige Kürzel/Name
        pruefen: function (u) {
          u.q('Alles richtig?');
          var rows = [];
          if (s.infra) rows.push(['Wo', plantLabel(s.infra)]);
          if (def.summary) rows = rows.concat(def.summary(s) || []);
          if (s.person) rows.push(['Von', s.person]);
          u.lines(rows);
          if (!s.person) u.field({ key: 'name', label: 'Kürzel/Name (freiwillig)', max: 40 });
        }
      },
      check: {
        wo: function () { return s.infra ? (blocked() ? T_PLANT_NOPERM : '') : 'Bitte eine Anlage wählen.'; }
      }
    };

    // ----- Leseroute je Anlage -----
    var loadPlant = function (id) {
      if (def.read === false) return Promise.resolve({ can: true });
      if (s.plant[id]) return Promise.resolve(s.plant[id]);
      if (plantP[id]) return plantP[id];
      var url = '/terminal/assistent/' + encodeURIComponent(data.fn) + '/anlage?infra=' + encodeURIComponent(id);
      plantP[id] = win.fetch(url, { credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json' } })
        .then(function (r) { return r.text().then(function (t) { return { status: r.status, text: t }; }); })
        .then(function (r) {
          var j = null;
          try { j = JSON.parse(r.text); } catch (e) { j = null; }
          delete plantP[id];
          if (!j || typeof j !== 'object' || r.status >= 400) {
            var rep = TW.reply(r.status, !!j && typeof j === 'object', j || r.text);
            var err = new Error(rep.text);
            err.reply = rep;
            throw err;
          }
          s.plant[id] = j;
          return j;
        }, function (e) { delete plantP[id]; throw e; });
      return plantP[id];
    };

    // Anlage gewählt: Daten holen, dann weiter
    var choose = function (id) {
      s.infra = id;
      s.touched = true;
      syncHead();
      ui.note('');
      loadPlant(id).then(function (p) {
        if (s.infra !== id) return;
        if (p.can === false) { render(); ui.note(T_PLANT_NOPERM); return; }
        var pos = position();
        if (pos.i < pos.list.length - 1) show(pos.list[pos.i + 1]); else render();
      }, function (e) {
        if (s.infra !== id) return;
        s.infra = '';
        render();
        ui.note(e && e.reply && !e.reply.offline && e.reply.text ? e.reply.text : T_OFFLINE);
      });
    };

    // ----- Anzeige -----
    var render = function () {
      var pos = position();
      var fn = (def.render && def.render[s.step]) || base.render[s.step];
      nextOff = false;
      nextLabel = '';
      ui.clear();
      ui.q('');
      ui.sub('');
      ui.note('');
      paintDots(pos);
      syncHead();
      if (loadErr) {
        ui.q('Die Daten konnten nicht geladen werden.');
        ui.note(T_OFFLINE);
        nextLabel = 'Nochmal';
      } else if (fn) {
        fn(ui, s);
        if (blocked()) { ui.note(T_PLANT_NOPERM); }
      }
      syncButtons();
    };
    var show = function (key, text) {
      s.step = key;
      render();
      if (text) ui.note(text);
    };

    // ----- Weiter, Zurück, Abbrechen -----
    function onNext() {
      if (s.sending) return;
      if (loadErr) { init(); return; }
      var pos = position();
      var key = pos.list[pos.i];
      var chk = (def.check && def.check[key]) || base.check[key];
      var err = chk ? chk(s) : '';
      if (err) { ui.note(err); return; }
      if (blocked()) { ui.note(T_PLANT_NOPERM); return; }
      if (pos.i >= pos.list.length - 1) { send(); return; }
      s.retry = false;
      show(pos.list[pos.i + 1]);
    }
    var onBack = function () {
      if (s.sending) return;
      var pos = position();
      if (s.step === 'wo' && s.nav !== data.root) {
        s.nav = (by[s.nav] && by[s.nav].parent) || data.root;
        render();
        return;
      }
      if (pos.i > 0) { s.retry = false; show(pos.list[pos.i - 1]); }
    };
    var askOpen = function (on) {
      el.ask.hidden = !on;
      el.foot.classList.toggle('asking', on);
    };
    var onCancel = function () {
      if (s.sending) return;
      if (!s.touched) { leave(data.back); return; }
      askOpen(true);
    };

    // ----- Absenden: genau einmal, Eingaben bleiben stehen -----
    var finish = function (rep) {
      s.done = true;
      if (idleT) { win.clearTimeout(idleT); idleT = null; }
      el.idle.hidden = true;
      el.doneMsg.textContent = rep.text || 'Danke';
      el.done.hidden = false;
      win.setTimeout(function () { leave(data.home); }, rep.unclear ? 6000 : 3000);
    };
    var handle = function (rep) {
      s.sending = false;
      if (rep.offline) {
        s.retry = true;
        render();
        ui.note(T_OFFLINE);
        return;
      }
      if (rep.ok) { finish(rep); return; }
      s.retry = rep.busy === true;
      var pos = position();
      var key = rep.step && pos.list.indexOf(rep.step) >= 0 ? rep.step : s.step;
      var text = rep.text || T_FAIL;
      if (rep.reload && s.infra) {
        delete s.plant[s.infra];
        var id = s.infra;
        loadPlant(id).then(function () { show(key, text); }, function () { show(key, text); });
        return;
      }
      show(key, text);
    };
    function send() {
      if (s.sending) return;
      var sub = def.submit(s);
      s.sending = true;
      s.once = s.once || TW.newOnce(win.crypto);
      syncButtons();
      ui.note('');
      var fd = new win.FormData();
      (sub.fields || []).forEach(function (f) { fd.append(f[0], f[1]); });
      (sub.files || []).forEach(function (b, i) { fd.append('files', b, 'foto' + (i + 1) + '.jpg'); });
      fd.append('once', s.once);
      var req;
      try {
        req = win.fetch(sub.url, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' }, body: fd });
      } catch (e) { req = Promise.reject(e); }
      req.then(function (r) {
        return r.text().then(function (t) {
          var j = null;
          try { j = JSON.parse(t); } catch (e) { j = null; }
          var isJ = !!j && typeof j === 'object';
          return TW.reply(r.status, isJ, isJ ? j : t);
        });
      }, function () { return TW.reply(0, false); }).then(handle, function () { handle(TW.reply(0, false)); });
    }

    // ----- Leerlauf: 20 s vor der Rückkehr „Noch da?“ -----
    var idleT = null;
    var idleArm = function () {
      if (idleT) win.clearTimeout(idleT);
      idleT = null;
      var sec = TW.warnAt(parseInt(body.dataset.idle, 10) || 0);
      if (sec > 0 && !s.done) idleT = win.setTimeout(function () { idleT = null; el.idle.hidden = false; }, sec * 1000);
    };
    var onTouch = function () { if (el.idle.hidden) idleArm(); };

    // ----- Bildschirmtastatur: sichtbare Höhe folgt visualViewport -----
    var vv = win.visualViewport;
    var maxH = win.innerHeight || 0;
    var fit = function () {
      var h = vv && vv.height ? vv.height : win.innerHeight;
      if (!h) return;
      maxH = Math.max(maxH, win.innerHeight || 0, h);
      setVar(body, '--tw-h', Math.round(h) + 'px');
      body.classList.toggle('tw-kb', h < maxH - 100);
      if (relayout) relayout();
    };

    // ----- Verdrahtung -----
    el.next.addEventListener('click', onNext);
    el.back.addEventListener('click', onBack);
    el.cancel.addEventListener('click', onCancel);
    el.askNo.addEventListener('click', function () { askOpen(false); });
    el.askYes.addEventListener('click', function () { leave(data.back); });
    el.prev.addEventListener('click', function () { if (pagerGo) pagerGo(-1); });
    el.nextp.addEventListener('click', function () { if (pagerGo) pagerGo(1); });
    el.idle.addEventListener('click', function () { el.idle.hidden = true; idleArm(); });
    el.done.addEventListener('click', function () { leave(data.home); });
    if (el.loginBtn) el.loginBtn.addEventListener('click', function () { if (el.login) el.login.hidden = false; });
    if (el.loginClose) el.loginClose.addEventListener('click', function () { if (el.login) el.login.hidden = true; });
    doc.addEventListener('pointerdown', onTouch, true);
    doc.addEventListener('keydown', onTouch, true);
    // Karte vorgehalten oder abgemeldet: nichts neu laden, Eingaben bleiben, Kopf und „Prüfen“ zeigen die Person von jetzt
    doc.addEventListener('pdh-card-login', function (e) {
      var on = !!(e && e.detail);
      var nameEl = q('[data-card-name]');
      s.person = on && nameEl ? String(nameEl.textContent || '').trim() : '';
      if (on && el.login) el.login.hidden = true;
      if (!s.sending && !s.done) render(); else syncHead();
    });
    doc.addEventListener('pdh-login-panel', function (e) { s.loginOn = !!(e && e.detail); syncHead(); });
    if (vv && vv.addEventListener) vv.addEventListener('resize', fit);
    if (win.addEventListener) win.addEventListener('resize', fit);

    function init() {
      loadErr = false;
      s.step = stepList()[0];
      if (data.pick) {
        s.infra = data.pick;
        s.plant = {};
        syncHead();
        loadPlant(data.pick).then(function () { render(); }, function () { loadErr = true; render(); });
        ui.clear();
        ui.q('Lädt …');
        nextOff = true;
        syncButtons();
      } else {
        render();
      }
    }
    fit();
    idleArm();
    init();
    return { state: s, render: render };
  };

  // ---- Funktionen (Aufgaben 3–7) ----
  // Jede Funktion meldet sich hier mit TW.register('<fn>', {...}) an, bevor die Seite startet.

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = TW;
  } else if (typeof window !== 'undefined') {
    window.TW = TW;
    if (!window.TW_MANUAL && document.getElementById('tw-data')) TW.start(document, window);
  }
})();

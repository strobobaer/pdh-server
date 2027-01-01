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
  var T_BIG = 'Die Fotos sind zu groß – bitte weniger oder kleinere Fotos senden.'; // wie terminalPhotosTooBig (Server)
  var T_OFFLINE = 'Keine Verbindung – die Eingaben stehen noch da. Bitte nochmal versuchen.';
  var T_PLANT_NOPERM = 'Keine Berechtigung für diese Anlage';
  var T_PREP = 'Foto wird vorbereitet …';
  // „Nochmal“, nachdem unter derselben Kennung verschiedene Eingaben gesendet wurden: welche angekommen ist, weiß das Skript
  // nicht – der Hinweis nennt keine bestimmte (passt für Melden, Rüsten und Stillstand)
  var T_EARLIER = 'Schon gespeichert – vielleicht mit einer früheren Eingabe. Bitte in der Liste nachsehen.';
  var T_FORMAT = 'Dieses Bildformat kann das Terminal nicht verarbeiten.';
  var T_PHOTO_BIG = 'Dieses Foto ist zu groß.';
  var T_PHOTO_FULL = function (max) { return 'Höchstens ' + max + ' Fotos – die übrigen sind nicht übernommen.'; };
  // Fotos, die nicht verkleinert werden können, gehen nur unverändert, wenn der Server sie annimmt (attachments.Upload:
  // .jpg .png .gif .webp) und sie die Grenze je Foto einhalten (recordPhotoMaxSize, TestTerminalWizardPhotoLimits)
  var PHOTO_TYPES = { 'image/jpeg': 1, 'image/png': 1, 'image/gif': 1, 'image/webp': 1 };
  var PHOTO_MAX = 15 * 1024 * 1024;
  // Obergrenze des Anhaltens bei ungeklärtem Ausgang: so lange nach der letzten Berührung kehrt das Terminal zurück (ms)
  var HOLD_MAX = 10 * 60 * 1000;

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
    var r = { ok: false, step: '', text: '', again: false, unclear: false, busy: false, reload: false, relogin: false, person: '', offline: false };
    if (!status) { r.offline = true; return r; }
    if (isJSON && body && typeof body === 'object') {
      r.ok = body.ok === true;
      r.raw = body; // Felder über das Übliche hinaus (z. B. das Token des Abschluss-Assistenten)
      r.step = typeof body.step === 'string' ? body.step : '';
      r.text = String(body.error || body.message || '');
      r.again = body.again === true;
      r.unclear = body.unclear === true;
      r.busy = body.busy === true;
      r.reload = body.reload === true;
      r.relogin = body.relogin === true; // Kartensitzung abgelaufen: die angezeigte Person gilt nicht mehr
      r.person = typeof body.person === 'string' ? body.person : ''; // die tatsächlich angemeldete Person
      if (!r.ok && !r.text) r.text = byStatus(status);
      return r;
    }
    r.text = byStatus(status);
    return r;
  };
  var byStatus = function (status) {
    return status === 403 ? T_NOPERM : status === 404 ? T_OFF : status === 413 ? T_BIG : T_FAIL;
  };

  // Geräteangaben aus dem Navigator: mobile (userAgentData.mobile === true), User-Agent, Berührungspunkte.
  TW.uaOf = function (nav) {
    nav = nav || {};
    return {
      mobile: !!nav.userAgentData && nav.userAgentData.mobile === true,
      agent: typeof nav.userAgent === 'string' ? nav.userAgent : '',
      touch: typeof nav.maxTouchPoints === 'number' ? nav.maxTouchPoints : 0
    };
  };
  // Handy oder Tablet? userAgentData.mobile, sonst Mobil-Kennung im User-Agent (Android-Tablets melden mobile = false);
  // iPadOS gibt sich als Mac aus (Macintosh) und fällt nur durch mehrere Berührungspunkte auf.
  var handheld = function (ua) {
    if (!ua) return false;
    if (ua.mobile === true) return true;
    var a = String(ua.agent || '');
    if (/Android|iPhone|iPad|Mobile/i.test(a)) return true;
    return /Macintosh/.test(a) && (ua.touch | 0) > 1;
  };
  // Gibt es den Schritt „Foto“? hasApi = navigator.mediaDevices.enumerateDevices gibt es (sicherer Kontext); dann gilt allein,
  // ob die Schnittstelle eine Kamera meldet. Ohne Schnittstelle (z. B. Handy über http) gibt es den Schritt an Handy und
  // Tablet – dort öffnet das Dateifeld mit capture die Kamera –, nie an fest montierten Terminals (Linux/X11, Windows-Kiosk).
  TW.photoStep = function (hasApi, camera, ua) {
    return hasApi ? !!camera : handheld(ua);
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

  // Dateiname eines Fotos nach dem Format, das wirklich gesendet wird (verkleinert = JPEG, sonst das Original): foto<n>.<Endung>
  TW.photoName = function (blob, n) {
    var t = String((blob && blob.type) || '').toLowerCase().split(';')[0];
    var m = /^image\/([a-z0-9.+-]+)$/.exec(t);
    var ext = !m ? 'jpg' : m[1] === 'jpeg' || m[1] === 'pjpeg' ? 'jpg' : m[1] === 'svg+xml' ? 'svg' : m[1].replace(/[^a-z0-9]/g, '');
    return 'foto' + n + '.' + (ext || 'jpg');
  };

  // ---- Anmeldung der Funktionen ----

  // def = { steps(s, env) → [Schlüssel …], render: {<Schlüssel>: function (ui, s)}, check: {<Schlüssel>: function (s) → ''|Text},
  //         enter: {<Schlüssel>: function (s)} (optional: vor dem Zeichnen des Schritts, z. B. eine Wahl zurücksetzen),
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
    if (!def) { // Eintrag ohne passendes TW.register: nicht auf einer toten Seite stehen bleiben
      if (win.location && win.location.replace) win.location.replace(data.back || '/terminal/neu');
      return null;
    }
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
    // Lageplan (terminal_siteplan.go, pdh-siteplan.js): zweiter Weg zur Anlage neben der Liste; ohne ihn bleibt alles wie bisher
    var site = data.site && typeof win.pdhSitePlanTouch === 'function' ? data.site : null;
    var siteTree = site ? win.pdhSitePlanTree(data.nodes, data.root) : null;
    // Hat die Startebene keinen Plan (nur Unteranlagen haben einen): gleich der einzige Plan, bei mehreren die Auswahl
    var SITE_PICK = '^plans';
    var startPlan = site && site.plans.some(function (p) { return p.node === site.start; });
    // may(id): wählbar in diesem Schritt (Formular) – dann zählen nur Pläne mit einem wählbaren Ziel; null = keiner, es bleibt die Liste
    var siteMay = function (may) { return may ? function (n) { return may(n.id); } : null; };
    var sitePicks = function (may) { return may ? win.pdhSitePlanUsable(siteTree, site.plans, siteMay(may)) : site.plans; };
    var siteStart = function (may) {
      if (!site) return null;
      if (startPlan) return site.start;
      var list = sitePicks(may);
      return list.length > 1 ? SITE_PICK : list.length ? list[0].node : null;
    };
    if (site) site.start = siteStart(null);
    var s = {
      step: '', infra: '', infraName: '', nav: site && site.first ? site.start : data.root, plant: {}, once: '', onceUrl: '', sending: false, touched: false,
      person: data.person || '', loginOn: false, retry: false, pages: {}, done: false,
      // Fotos, die gerade verkleinert werden; Fingerabdrücke aller unter der jetzigen Kennung gesendeten Eingaben;
      // Hinweis zu abgelehnten Fotos (bis zur nächsten Auswahl)
      shrinking: 0, onceFps: [], photoNote: '',
      // Lageplan statt Liste; siteRest = Ebene, deren Einträge ohne Fläche gerade offen sind; sitePos = Ausschnitt je Ebene
      siteOn: !!(site && site.first), siteRest: null, sitePos: {}
    };
    var plantP = {}; // laufende und fertige Abfragen der Leseroute je Anlage
    var pagerGo = null, relayout = null, nextOff = false, nextLabel = '', loadErr = false;
    var locked = false, lockT = null; // kurze Sperre nach einem Schritt vorwärts: ein Doppeltipp zählt einmal
    var loadingPlant = false, chooseSeq = 0, chooseId = ''; // Anlage wird gerade geholt
    var T_LOCK = 400, T_SEND = 20000, T_READ = 8000; // Sperre, Zeitlimit Absenden, Zeitlimit Leseroute (ms)
    var T_LOADING = 'Lädt …';
    // EINE Schranke für jede Eingabe, die den Schritt wechselt oder sendet (Weiter, Kachel, Anlagenwahl, ui.send, Absenden):
    // nichts, solange gesendet wird oder die Sperre nach einem Schritt vorwärts gilt; Weiter/Senden zusätzlich nicht, solange
    // die Anlage geholt wird (tile = true: eine Kachel der Anlagenwahl darf in dieser Zeit eine andere Anlage wählen).
    var busy = function (tile) { return !!(s.sending || locked || (!tile && loadingPlant)); };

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
    var camera = false; // Kamera am Gerät (enumerateDevices, unten): nur dann gibt es Foto-Schritte
    var env = function () { return { pick: data.pick, data: data, person: s.person, card: s.person !== '', camera: camera }; };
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
      var bar = q('[data-card-bar]');
      var hasBar = !!bar;
      el.person.textContent = s.person;
      el.person.hidden = !s.person || (hasBar && !bar.hidden); // steht der Name schon in der sichtbaren Kartenleiste, nicht doppelt
      if (el.loginBtn) el.loginBtn.hidden = !(hasBar && !s.person && s.loginOn);
      if (el.hint) el.hint.hidden = !(hasBar && !s.person && !s.loginOn);
      el.plant.textContent = s.infra ? plantLabel(s.infra) : '';
    };
    var paintDots = function (pos) {
      el.dots.textContent = '';
      if (pos.list.length > 12) el.dots.appendChild(mk('li', 'count', (pos.i + 1) + ' / ' + pos.list.length));
      else pos.list.forEach(function (k, i) { el.dots.appendChild(mk('li', i < pos.i ? 'done' : i === pos.i ? 'on' : '')); });
      el.dots.setAttribute('aria-label', 'Schritt ' + (pos.i + 1) + ' von ' + pos.list.length);
    };
    var sitePlanAt = function (at) { return site.plans.filter(function (p) { return p.node === at; })[0] || null; };
    // Ebene über at; null = es gibt keine ('' = der Plan über der Anlage des Terminals, nur in der Ansicht Lageplan)
    var levelUp = function (at, may) {
      if (s.siteOn && s.siteRest === at) return at; // erst die Liste „ohne Fläche“ schließen
      if (at === '' || at === SITE_PICK) return null;
      if (at === data.root || !by[at]) return !s.siteOn ? null : sitePlanAt('') ? '' : siteStart(may) === SITE_PICK ? SITE_PICK : null;
      return by[by[at].parent] ? by[at].parent : data.root;
    };
    var syncButtons = function () {
      var pos = position();
      var last = pos.i >= pos.list.length - 1;
      var fin = typeof def.finish === 'function' ? def.finish(s) : def.finish;
      el.next.textContent = nextLabel || (s.retry && last ? 'Nochmal' : last ? (fin || 'Senden') : 'Weiter');
      el.next.disabled = !!(s.sending || loadingPlant || nextOff || blocked() || s.shrinking);
      el.back.disabled = !!(s.sending || (pos.i === 0 && !(s.step === 'wo' && levelUp(s.nav) !== null)));
      el.cancel.disabled = !!s.sending;
    };

    // ----- Bausteine für die Schritte -----
    var ui = {
      data: data, s: s,
      el: mk,
      q: function (t) { el.q.textContent = t; },
      sub: function (t, warn) { el.sub.textContent = t || ''; el.sub.hidden = !t; el.sub.classList.toggle('tw-warn', !!(t && warn)); },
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
            if (it.off) b.disabled = true; // gesperrt (z. B. die laufende Rüsttaste)
            b.addEventListener('click', function () { if (it.off || busy(true)) return; onPick(it); });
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
      // Kachel „Lageplan“ für eine Auswahlliste (oder nichts): öffnet die nächste Ebene ab at aufwärts, die einen Plan hat
      siteStart: siteStart,
      siteTile: function (at, may) { return siteStart(may) !== null ? [{ id: '^plan', label: 'Lageplan', sub: 'auf dem Bild antippen', cls: 'here', plan: at }] : []; },
      siteOpen: function (at, may) {
        s.siteOn = true;
        s.siteRest = null;
        for (var i = 0; at !== null && i < 50; i++) { if (sitePlanAt(at)) return at; at = levelUp(at, may); }
        return siteStart(may);
      },
      // Auswahl auf dem Lageplan. o = {at: Ebene, on: gewählte Anlage, may(id): wählbar?, pick(id, name), go(Ebene), key}.
      // false = die Liste ist dran (kein Lageplan oder umgeschaltet).
      site: function (o) {
        if (!site || !s.siteOn) return false;
        if (o.at === SITE_PICK) {
          ui.sub('Welcher Lageplan?');
          ui.grid(sitePicks(o.may).map(function (p) { return { id: p.node, label: plantLabel(p.node), run: function () { o.go(p.node); } }; })
            .concat([{ id: '^list', label: 'Als Liste', cls: 'here', run: function () { s.siteOn = false; o.go(data.root); } }]),
          function (it) { it.run(); }, 'plans:' + (o.key || s.step));
          return true;
        }
        var v = win.pdhSitePlanView(siteTree, site.plans, o.at, siteMay(o.may));
        if (!v.current && !v.image) v = win.pdhSitePlanView(siteTree, site.plans, data.root, siteMay(o.may));
        var up = levelUp(v.current, o.may), rest = s.siteRest === v.current;
        var usable = v.rest.filter(function (n) { return n.action !== 'none'; });
        var names = v.path.map(function (p) { return p.name; });
        if (site.top) names.unshift(site.top);
        ui.sub(names.join(' › ') + (rest ? ' – ohne Fläche' : ''));
        var go = function (at) { s.siteRest = null; o.go(at); };
        var run = function (n) { if (busy(true)) return; if (n.action === 'open') go(n.id); else o.pick(n.id, n.name); };
        var list = function () { s.siteOn = false; go(v.current || data.root); };
        if (!v.image || rest) { // Ebene ohne Plan: Kacheln wie in der Liste
          var items = [];
          if (v.here && !rest) items.push({ id: v.node.id, label: v.node.name + ' wählen', cls: 'here', on: o.on === v.node.id, run: function () { o.pick(v.node.id, v.node.name); } });
          usable.forEach(function (n) { items.push({ id: n.id, label: n.name, sub: n.action === 'open' ? 'Unteranlagen …' : '', on: o.on === n.id, run: function () { run(n); } }); });
          if (rest) items.push({ id: '^plan', label: 'Lageplan', cls: 'here', run: function () { go(v.current); } });
          else if (up !== null) items.push({ id: '^', label: 'Eine Ebene hoch', cls: 'here', run: function () { go(up); } });
          items.push({ id: '^list', label: 'Als Liste', cls: 'here', run: list });
          ui.grid(items, function (it) { it.run(); }, (rest ? 'rest:' : 'plan:') + (o.key || s.step) + ':' + v.current);
          return true;
        }
        var split = mk('div', 'spt-split'), side = mk('div', 'spt-side');
        el.body.appendChild(split);
        var t = win.pdhSitePlanTouch(split, v, run, { on: o.on, pos: s.sitePos[v.current] = s.sitePos[v.current] || {} });
        var button = function (label, cls, fn) {
          var b = mk('button', 'spt-btn' + (cls ? ' ' + cls : ''), label);
          b.setAttribute('type', 'button');
          b.addEventListener('click', function () { if (!busy(true)) fn(); });
          side.appendChild(b);
        };
        if (v.here) button(v.node.name + ' wählen', 'is-main' + (o.on === v.node.id ? ' on' : ''), function () { o.pick(v.node.id, v.node.name); });
        if (usable.length) button('Ohne Fläche (' + usable.length + ')', '', function () { s.siteRest = v.current; o.go(v.current); });
        if (up !== null) button('Eine Ebene hoch', '', function () { go(up); });
        button('Als Liste', '', list);
        side.appendChild(t.bar);
        split.appendChild(side);
        return true;
      },
      // Textfeld oben im Schritt; Enter im einzeiligen Feld = „Weiter“
      field: function (o) {
        var wrap = mk('div', 'tw-field');
        if (o.label) wrap.appendChild(mk('label', '', o.label));
        var inp = mk(o.multiline ? 'textarea' : 'input');
        if (!o.multiline) inp.setAttribute('type', 'text');
        if (o.max) inp.setAttribute('maxlength', String(o.max));
        if (o.label) { inp.setAttribute('aria-label', o.label); inp.setAttribute('placeholder', o.label); } // am kleinen Bildschirm ersetzt der Platzhalter die Beschriftung (CSS)
        inp.value = s[o.key] || '';
        inp.addEventListener('input', function () { s[o.key] = inp.value; s.touched = true; });
        if (!o.multiline) {
          inp.addEventListener('keydown', function (e) { if (e.key === 'Enter') { e.preventDefault(); onNext(); } });
        }
        wrap.appendChild(inp);
        el.body.appendChild(wrap);
        return inp;
      },
      // Zusammenfassung: rows = [[Name, Wert] …]; cls = weitere Klasse des Kastens (z. B. tw-run)
      lines: function (rows, cls) {
        var box = mk('div', 'tw-sum' + (cls ? ' ' + cls : ''));
        rows.forEach(function (r) {
          var d = mk('div');
          d.appendChild(mk('b', '', r[0]));
          d.appendChild(mk('span', '', r[1]));
          box.appendChild(d);
        });
        el.body.appendChild(box);
      },
      send: function () { if (busy()) return; send(); },
      finish: function (rep) { finish(rep); },
      body: function () { return el.body; },
      // zu einem Schritt springen (er muss in der Schrittliste stehen)
      show: function (key) { if (!s.done) show(key, '', true); },
      // Blätterleiste im Fuß für eigene Seiten: pages, aktuelle Seite n (ab 0), go(neues n)
      pager: function (pages, n, go) {
        el.pager.classList.toggle('tw-off', pages < 2);
        el.pageinfo.textContent = (n + 1) + ' / ' + Math.max(1, pages);
        el.prev.disabled = n <= 0;
        el.nextp.disabled = n >= pages - 1;
        pagerGo = function (d) { go(n + d); };
      },
      // Neu zeichnen bei geänderter Größe (Bildschirmtastatur, Drehen)
      onResize: function (fn) { relayout = fn; },
      // Hilfen der Vorgangs-Funktionen: Schritt neu zeichnen, JSON holen, Seite wechseln, Formular senden (POST mit Seitenwechsel)
      redraw: function () { if (!s.done) render(); },
      fetchJSON: function (url) {
        return timed(T_READ, function (signal) {
          var o = { credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json' } };
          if (signal) o.signal = signal;
          return win.fetch(url, o).then(function (r) {
            return r.text().then(function (t) {
              var j = null;
              try { j = JSON.parse(t); } catch (e) { j = null; }
              return { status: r.status, json: j };
            });
          });
        });
      },
      go: function (url) { leave(url); },
      post: function (url, fields) {
        var f = mk('form');
        f.setAttribute('method', 'post');
        f.setAttribute('action', url);
        (fields || []).forEach(function (kv) {
          var i = mk('input');
          i.setAttribute('type', 'hidden');
          i.setAttribute('name', kv[0]);
          i.value = kv[1];
          f.appendChild(i);
        });
        body.appendChild(f);
        f.submit();
      },
      // Abschluss-Assistent des PDH (completion_wizard.gohtml): erst beim Aufruf nachsehen, das Widget kommt nach diesem Skript
      hold: function (on) { holdIdle(!!on); capArm(); }, // Leerlauf-Rückkehr anhalten (z. B. solange der Abschluss-Assistent offen ist)
      hasComplete: function () { return typeof win.pdhComplete === 'function'; },
      // Reiter über der Tastenfläche: list = [{id, label}], activeId, onPick(id)
      tabs: function (list, activeId, onPick) {
        var bar = mk('div', 'tw-tabs');
        bar.setAttribute('role', 'tablist');
        list.forEach(function (t) {
          var b = mk('button', 'tw-tab' + (t.id === activeId ? ' on' : ''), t.label);
          b.setAttribute('type', 'button');
          b.setAttribute('role', 'tab');
          b.setAttribute('aria-selected', t.id === activeId ? 'true' : 'false');
          b.addEventListener('click', function () { if (busy(true)) return; onPick(t.id); });
          bar.appendChild(b);
        });
        el.body.appendChild(bar);
      },
      // mit erneuertem Token und „Unterbrechen“ (pdh-card-work.js), sonst direkt
      complete: function () {
        var f = typeof win.pdhCardComplete === 'function' ? win.pdhCardComplete : win.pdhComplete;
        return typeof f === 'function' ? f.apply(win, arguments) : null;
      },
      camera: function () { return camera; },
      // Schreibweg eines Zwischenschritts (multipart wie das Absenden): fields = [[Name, Wert]], files = [[Name, Blob, Datei]]
      upload: function (url, fields, files) {
        var fd = new win.FormData();
        (fields || []).forEach(function (f) { fd.append(f[0], f[1]); });
        (files || []).forEach(function (f) { fd.append(f[0], f[1], f[2]); });
        fd.append('tw_person', s.person || '');
        return timed(T_SEND, function (signal) {
          var o = { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json', 'X-PDH-Wizard': '1' }, body: fd };
          if (signal) o.signal = signal;
          return win.fetch(url, o).then(function (r) {
            return r.text().then(function (t) {
              var j = null;
              try { j = JSON.parse(t); } catch (e) { j = null; }
              return { status: r.status, json: j, text: j ? '' : String(t).trim().slice(0, 300) };
            });
          });
        });
      },
      // wie die Taste „Weiter“ (Kachel wählt und geht weiter): dieselbe Schranke und dieselbe Prüfung des Schritts
      next: function () { onNext(); },
      // Fotos des Schritts (höchstens max, in s.photos): Vorschau mit Entfernen, eine Kachel öffnet die Kamera,
      // Bilder werden verkleinert (lange Seite 1600 px, JPEG). Ohne Foto heißt Weiter „Ohne Foto weiter“.
      photos: function (max) {
        var step = s.step;
        s.photos = s.photos || [];
        var file = mk('input', 'tw-file');
        file.setAttribute('type', 'file');
        file.setAttribute('accept', 'image/*');
        file.setAttribute('capture', 'environment');
        file.hidden = true;
        file.addEventListener('change', function () {
          // was nicht verarbeitet werden kann, fällt mit Hinweis weg (nie still): Dateien mit einem Typ, der kein Bild ist, gleich;
          // Bilder und Dateien ohne Typ gehen der Reihe nach durch shrink, bis die freien Plätze mit angenommenen Fotos belegt
          // sind (ein abgelehntes Bild nimmt keinem guten den Platz). Mehrere Auswahlen kommen in eine Warteschlange und
          // werden in ihrer Reihenfolge abgearbeitet; die freien Plätze zählen erst beim Start einer Auswahl.
          var all = Array.prototype.slice.call(file.files || [], 0).filter(function (f) { return !!f; });
          file.value = '';
          if (!all.length) return;
          s.touched = true;
          // bis die Bilder verkleinert sind: Weiter gesperrt, Hinweis – gesendet wird nur, was Vorschau und „Prüfen“ zeigen
          s.shrinking++;
          ui.note(T_PREP);
          syncButtons();
          photoQueue = photoQueue.then(function () { return takePhotos(all, max, step); }).then(null, function () { /* weiter mit der nächsten */ });
        });
        el.body.appendChild(file);
        if (s.photos.length) {
          var row = mk('div', 'tw-photos');
          s.photos.forEach(function (ph, i) {
            var box = mk('div', 'tw-photo');
            var img = mk('img');
            img.setAttribute('alt', 'Foto ' + (i + 1));
            var src = photoURL(ph);
            if (src) img.setAttribute('src', src);
            var x = mk('button', 't-btn', '×');
            x.setAttribute('type', 'button');
            x.setAttribute('aria-label', 'Foto ' + (i + 1) + ' entfernen');
            x.addEventListener('click', function () {
              if (busy()) return;
              s.photoNote = '';
              s.photos.splice(i, 1);
              freePhoto(ph);
              render();
            });
            box.appendChild(img);
            box.appendChild(x);
            row.appendChild(box);
          });
          el.body.appendChild(row);
        }
        if (s.photos.length < max) {
          ui.grid([{ id: 'foto', label: s.photos.length ? 'Noch ein Foto' : 'Foto aufnehmen' }], function () { file.click(); }, step);
        }
        ui.nextLabel(s.photos.length ? '' : 'Ohne Foto weiter');
        if (s.shrinking) ui.note(T_PREP);
        else if (s.photoNote) ui.note(s.photoNote);
      }
    };
    // Foto verkleinern wie im Easy-Modus (easy.gohtml, shrink): lange Seite höchstens 1600 px, JPEG. Ergebnis {blob} oder
    // {why: Hinweis}: kann der Browser das Bild nicht lesen (HEIC, TIFF, ohne Typ …), geht es nur unverändert, wenn der Server
    // das Format annimmt und es die Grenze je Foto einhält (PHOTO_TYPES, PHOTO_MAX); GIF bleibt unverändert (Bewegung).
    var original = function (f) {
      if (!PHOTO_TYPES[String(f.type || '').toLowerCase()]) return { why: T_FORMAT };
      if ((f.size || 0) > PHOTO_MAX) return { why: T_PHOTO_BIG };
      return { blob: f };
    };
    var shrink = function (f) {
      var t = String(f.type || '').toLowerCase();
      if (t === 'image/gif' || !win.createImageBitmap || (t && t.indexOf('image/') !== 0)) return Promise.resolve(original(f));
      return win.createImageBitmap(f).then(function (bmp) {
        var k = Math.min(1, 1600 / Math.max(bmp.width, bmp.height));
        var c = doc.createElement('canvas');
        c.width = Math.round(bmp.width * k);
        c.height = Math.round(bmp.height * k);
        c.getContext('2d').drawImage(bmp, 0, 0, c.width, c.height);
        return new Promise(function (res) { c.toBlob(function (b) { res(b ? { blob: b } : original(f)); }, 'image/jpeg', 0.85); });
      }).then(null, function () { return original(f); });
    };
    var photoSeq = 0; // Zähler der angenommenen Fotos (Kennung je Foto, twId)
    var photoQueue = Promise.resolve(); // Fotoauswahlen nacheinander, in der Reihenfolge der Auswahl
    // takePhotos: eine Auswahl abarbeiten (s.shrinking ist schon erhöht und wird hier gesenkt); Hinweise in s.photoNote
    var takePhotos = function (all, max, step) {
      var notImg = function (f) { var t = String(f.type || ''); return t !== '' && t.indexOf('image/') !== 0; };
      var picked = all.filter(function (f) { return !notImg(f); });
      var free = Math.max(0, max - s.photos.length);
      var ok = [], over = false;
      s.photoNote = all.some(notImg) ? T_FORMAT : '';
      var ready = function () {
        s.shrinking--;
        // jedes angenommene Foto bekommt eine eigene Kennung (Fingerabdruck beim Senden: getauschtes Foto = geänderte Eingabe)
        ok.forEach(function (b) { try { b.twId = ++photoSeq; } catch (e) { /* ohne Kennung zählt Größe und Art */ } });
        s.photos = s.photos.concat(ok).slice(0, max);
        // Höchstzahl immer nennen, auch neben einem Formathinweis (beide zusammen)
        if (over) s.photoNote = s.photoNote ? s.photoNote + ' ' + T_PHOTO_FULL(max) : T_PHOTO_FULL(max);
        if (s.done) return;
        if (s.step === step && !s.sending) { render(); return; }
        if (!s.shrinking && el.note.textContent === T_PREP) ui.note(s.photoNote);
        syncButtons();
      };
      var each = function (i) {
        if (i >= picked.length) return Promise.resolve();
        if (ok.length >= free) { over = true; return Promise.resolve(); } // voll: der Rest wird nicht übernommen (Hinweis)
        return shrink(picked[i]).then(function (x) {
          if (x && x.blob) ok.push(x.blob);
          else if (x && !s.photoNote) s.photoNote = x.why;
          return each(i + 1);
        });
      };
      return each(0).then(ready, ready);
    };
    var freePhoto = function (ph) {
      if (ph && ph.twUrl && win.URL && win.URL.revokeObjectURL) { try { win.URL.revokeObjectURL(ph.twUrl); } catch (e) { /* schon frei */ } }
      if (ph) ph.twUrl = '';
    };
    var photoURL = function (ph) {
      if (!ph.twUrl && win.URL && win.URL.createObjectURL) {
        try { ph.twUrl = win.URL.createObjectURL(ph); } catch (e) { ph.twUrl = ''; }
      }
      return ph.twUrl || '';
    };

    // ----- Schritte des Musters -----
    var base = {
      render: {
        // Wo? – Anlage in Ebenen wählen; ein Blatt wählt und geht weiter
        wo: function (u) {
          u.q('Wo?');
          if (!s.infra) u.nextOff(true);
          if (u.site({ at: s.nav, on: s.infra, pick: function (id) { choose(id); }, go: function (at) { s.nav = at; render(); } })) return;
          var lv = TW.level(data, s.nav);
          u.sub(lv.crumbs.concat([lv.here]).map(function (c) { return c.name; }).join(' › '));
          var items = [{ id: lv.here.id, label: lv.here.name + ' wählen', cls: 'here', on: s.infra === lv.here.id }].concat(u.siteTile(lv.here.id));
          lv.items.forEach(function (n) {
            items.push({ id: n.id, label: n.name, sub: n.kids ? 'Unteranlagen …' : '', kids: n.kids, on: s.infra === n.id });
          });
          u.grid(items, function (it) {
            if (it.plan) { s.nav = u.siteOpen(it.plan); render(); return; }
            if (it.kids && it.id !== lv.here.id) { s.nav = it.id; render(); return; }
            choose(it.id);
          }, 'wo:' + lv.here.id);
        },
        // Prüfen – Zusammenfassung, ohne Anmeldung das freiwillige Kürzel/Name
        pruefen: function (u) {
          u.q('Alles richtig?');
          var rows = [];
          if (s.infra) rows.push(['Wo', plantLabel(s.infra)]);
          if (def.summary) rows = rows.concat(def.summary(s, data) || []);
          if (s.person) rows.push(['Von', s.person]);
          u.lines(rows);
          if (!s.person) u.field({ key: 'name', label: 'Kürzel/Name (freiwillig)', max: 40 });
        }
      },
      check: {
        wo: function () { return s.infra ? (blocked() ? T_PLANT_NOPERM : '') : 'Bitte eine Anlage wählen.'; }
      }
    };

    // Anfrage mit Zeitlimit: nach ms bricht sie ab (AbortController, wo es ihn gibt) und gilt als „keine Verbindung“.
    // start(signal) liefert das Ergebnis; ein spätes Ergebnis nach dem Zeitlimit zählt nicht mehr.
    var timed = function (ms, start) {
      return new Promise(function (resolve, reject) {
        var ctl = null, over = false;
        try { ctl = win.AbortController ? new win.AbortController() : null; } catch (e) { ctl = null; }
        var t = win.setTimeout(function () {
          if (over) return;
          over = true;
          if (ctl) { try { ctl.abort(); } catch (e) { /* ok */ } }
          reject(new Error('timeout'));
        }, ms);
        var p;
        try { p = start(ctl ? ctl.signal : undefined); } catch (e) { p = Promise.reject(e); }
        p.then(function (v) { if (over) return; over = true; win.clearTimeout(t); resolve(v); },
          function (e) { if (over) return; over = true; win.clearTimeout(t); reject(e); });
      });
    };

    // ----- Leseroute je Anlage -----
    var loadPlant = function (id) {
      if (def.read === false) return Promise.resolve({ can: true });
      if (s.plant[id]) return Promise.resolve(s.plant[id]);
      if (plantP[id]) return plantP[id];
      var url = '/terminal/assistent/' + encodeURIComponent(data.fn) + '/anlage?infra=' + encodeURIComponent(id);
      plantP[id] = timed(T_READ, function (signal) {
        var o = { credentials: 'same-origin', cache: 'no-store', headers: { Accept: 'application/json' } };
        if (signal) o.signal = signal;
        return win.fetch(url, o).then(function (r) { return r.text().then(function (t) { return { status: r.status, text: t }; }); });
      })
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
      if (busy(true) || (loadingPlant && chooseId === id)) return; // Doppeltipp, oder dieselbe Anlage wird schon geholt
      var from = s.step, seq = ++chooseSeq;
      s.infra = id;
      chooseId = id;
      s.touched = true;
      syncHead();
      // Kachel sofort markieren, „Lädt …“ zeigen, Weiter sperren bis die Daten da sind
      el.body.querySelectorAll('.tw-tile').forEach(function (t) { t.classList.toggle('on', t.getAttribute('data-id') === id); });
      loadingPlant = !s.plant[id] && def.read !== false;
      ui.note(loadingPlant ? T_LOADING : '');
      syncButtons();
      var stale = function () { return seq !== chooseSeq || s.infra !== id || s.step !== from; };
      loadPlant(id).then(function (p) {
        if (seq === chooseSeq) loadingPlant = false;
        if (stale()) { syncButtons(); return; }
        if (p.can === false) { render(); ui.note(T_PLANT_NOPERM); return; }
        var pos = position();
        if (pos.i < pos.list.length - 1) show(pos.list[pos.i + 1], '', true); else render();
      }, function (e) {
        if (seq === chooseSeq) loadingPlant = false;
        if (stale()) { syncButtons(); return; }
        s.infra = '';
        render();
        ui.note(e && e.reply && !e.reply.offline && e.reply.text ? e.reply.text : T_OFFLINE);
      });
    };

    // ----- Anzeige -----
    var render = function () {
      if (def.enter && def.enter[s.step]) def.enter[s.step](s); // der Schritt darf den Zustand setzen, bevor die Schrittliste gilt
      var pos = position();
      var fn = (def.render && def.render[s.step]) || def.renderAny || base.render[s.step];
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
    var unlock = function () { locked = false; if (lockT) win.clearTimeout(lockT); lockT = null; };
    // lock = true bei einem Schritt vorwärts: kurz nichts annehmen, damit ein Doppeltipp keinen Schritt (z. B. „Prüfen“) überspringt
    var show = function (key, text, lock) {
      s.step = key;
      render();
      if (text) ui.note(text);
      if (lock) {
        unlock();
        locked = true;
        lockT = win.setTimeout(function () { lockT = null; locked = false; }, T_LOCK);
      }
    };

    // ----- Weiter, Zurück, Abbrechen -----
    function onNext() {
      if (busy()) return;
      if (s.shrinking) { ui.note(T_PREP); return; } // ein Foto wird noch verkleinert
      if (loadErr) { init(); return; }
      var pos = position();
      var key = pos.list[pos.i];
      var chk = (def.check && def.check[key]) || def.checkAny || base.check[key];
      var err = chk ? chk(s, data) : '';
      if (err) { ui.note(err); return; }
      if (blocked()) { ui.note(T_PLANT_NOPERM); return; }
      // def.commit: die Funktion speichert den Schritt zuerst (Promise mit Fehlertext, '' oder {go: Schritt}); bis dahin ist gesperrt
      var saving = def.commit ? def.commit(s, key, ui) : null;
      if (!saving) { advance(); return; }
      s.sending = true;
      holdIdle(true);
      syncButtons();
      var back = function () { s.sending = false; holdIdle(false); };
      saving.then(function (res) {
        back();
        if (s.done) return;
        if (res && res.go) { show(res.go, '', true); return; }
        if (res) { render(); ui.note(res); return; }
        advance();
      }, function () { back(); render(); ui.note(T_OFFLINE); });
    }
    // einen Schritt weiter bzw. senden (die Schrittliste kann sich durch das Speichern geändert haben)
    function advance() {
      var pos = position();
      if (pos.i >= pos.list.length - 1) { send(); return; }
      s.retry = false;
      show(pos.list[pos.i + 1], '', true);
    }
    var onBack = function () {
      if (s.sending) return;
      unlock();
      var pos = position();
      var up = s.step === 'wo' ? levelUp(s.nav) : null;
      if (up !== null) {
        s.siteRest = null;
        s.nav = up;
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
      (s.photos || []).forEach(freePhoto); // die Vorschau-Adressen werden nicht mehr gebraucht
      s.photos = [];
      if (idleT) { win.clearTimeout(idleT); idleT = null; }
      el.idle.hidden = true;
      el.doneMsg.textContent = rep.text || 'Danke';
      el.done.hidden = false;
      win.setTimeout(function () { leave(data.home); }, rep.unclear || rep.first ? 6000 : 3000);
    };
    var handle = function (rep, fp) {
      s.sending = false;
      // ungeklärt (keine Antwort, oder der erste Versuch läuft am Server noch): das Terminal kehrt erst HOLD_MAX nach der
      // letzten Berührung von selbst zurück (capArm); geklärt: der Zähler läuft wieder wie sonst
      unsettled = !!(rep.offline || rep.busy === true);
      holdIdle(unsettled);
      capArm();
      if (rep.offline) {
        s.retry = true;
        render();
        ui.note(T_OFFLINE);
        return;
      }
      if (rep.ok && def.after && def.after(rep, ui, s)) return; // die Funktion führt selbst weiter (z. B. Abschluss-Assistent)
      if (rep.ok) {
        // „Nochmal“ nach verlorener Antwort: wurden unter dieser Kennung verschiedene Eingaben gesendet, ist offen, welche
        // gespeichert ist – neutraler Hinweis. „Unklar“ bleibt immer „unklar“ (der Server weiß nicht, ob etwas ankam).
        if (rep.again && !rep.unclear && s.onceFps.some(function (x) { return x !== fp; })) { rep.text = T_EARLIER; rep.first = true; }
        finish(rep);
        return;
      }
      s.retry = rep.busy === true;
      var pos = position();
      var key = rep.step && pos.list.indexOf(rep.step) >= 0 ? rep.step : s.step;
      // beim Nachtragen bleibt ein Fehler im Weg Nachtragen: nie zurück zu den Rüsttasten (Antippen würde eine Rüstzeit starten)
      if (key === 'taste' && s.rMode === 'add' && pos.list.indexOf('pruefen') >= 0) key = 'pruefen';
      var text = rep.text || T_FAIL;
      if (rep.reload && def.onReload) def.onReload(s); // die Liste der Funktion ist veraltet
      if (rep.relogin) { // Kartensitzung abgelaufen: die Person gilt nicht mehr, das Kürzelfeld kommt zurück
        s.person = '';
        syncHead();
      } else if (rep.person) { // am Terminal ist jemand anderes angemeldet, als der Bildschirm zeigte: Kopf und Leiste nachziehen
        s.person = rep.person;
        var nm = q('[data-card-name]');
        if (nm) nm.textContent = rep.person;
        syncHead();
      }
      if (rep.reload && s.infra) {
        delete s.plant[s.infra];
        var id = s.infra;
        // bis die Anlage neu da ist: „Lädt …“ und keine Taste
        loadingPlant = true;
        ui.note(T_LOADING);
        syncButtons();
        var back = function () { loadingPlant = false; show(key, text); };
        loadPlant(id).then(back, back);
        return;
      }
      show(key, text);
    };
    function send() {
      if (s.sending || s.shrinking) return;
      var sub = def.submit(s, data);
      s.sending = true;
      holdIdle(true);
      capArm(); // solange gesendet wird, läuft die Obergrenze nicht
      // eine Einmal-Kennung gilt für eine Adresse und eine Anlage (und, wenn die Funktion es angibt, eine Wahl, sub.sig – z. B. die
      // Rüsttaste): wechselt eines davon nach einem Netzfehler, entsteht eine neue Kennung, sonst meldet der Server „again“ für etwas,
      // das dort nie angelegt wurde
      var sig = sub.url + '|' + s.infra + '|' + (sub.sig || '');
      // Fingerabdruck der Eingaben (Felder; Fotos nach ihrer Kennung beim Hinzufügen, Größe und Art): zeigt bei „again“, ob
      // inzwischen etwas geändert wurde – auch ein gegen ein gleich großes Bild getauschtes Foto
      var fp = JSON.stringify(sub.fields || []) + '|' + (sub.files || []).map(function (b) {
        return (b && b.twId ? '#' + b.twId + ':' : '') + (b && b.size || 0) + ':' + (b && b.type || '');
      }).join(',');
      if (!s.once || s.onceUrl !== sig) { s.once = TW.newOnce(win.crypto); s.onceUrl = sig; s.onceFps = []; }
      if (s.onceFps.indexOf(fp) < 0) s.onceFps.push(fp);
      syncButtons();
      ui.note('');
      var fd = new win.FormData();
      (sub.fields || []).forEach(function (f) { fd.append(f[0], f[1]); });
      (sub.files || []).forEach(function (b, i) { fd.append('files', b, TW.photoName(b, i + 1)); });
      // die angezeigte Person: der Server lehnt ab, wenn die Kartensitzung inzwischen abgelaufen ist (terminalWizPersonOK)
      fd.append('tw_person', s.person || '');
      fd.append('once', s.once);
      timed(T_SEND, function (signal) {
        var o = { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json', 'X-PDH-Wizard': '1' }, body: fd }; // das Kennzeichen trennt den Assistenten von den Formularen der Vorgangsleiste (die auch Accept: json senden)
        if (signal) o.signal = signal;
        return win.fetch(sub.url, o).then(function (r) {
          return r.text().then(function (t) {
            var j = null;
            try { j = JSON.parse(t); } catch (e) { j = null; }
            var isJ = !!j && typeof j === 'object';
            return TW.reply(r.status, isJ, isJ ? j : t);
          });
        });
      }).then(function (rep) { handle(rep, fp); }, function () { handle(TW.reply(0, false), fp); });
    }

    // ----- Leerlauf: 20 s vor der Rückkehr „Noch da?“ -----
    // unsettled: der Ausgang des letzten Sendens ist ungeklärt („Keine Verbindung“ bzw. „wird noch gespeichert“);
    // lastTouch: letzte Berührung; idleBase: letzter Neustart des Zeitgebers in terminal.js (Berührung oder „pdh-idle-reset“)
    var clock = function () { return (win.Date || Date).now(); };
    var idleT = null, idleHeld = false, capT = null, unsettled = false;
    var lastTouch = clock(), idleBase = lastTouch;
    var idleSec = function () { return parseInt(body.dataset.idle, 10) || 0; };
    // base: Zeitpunkt, ab dem gezählt wird (Vorgabe jetzt) – „Noch da?“ steht dann TW.warnAt Sekunden danach
    var idleArm = function (base) {
      if (idleT) win.clearTimeout(idleT);
      idleT = null;
      if (idleHeld) return;
      var sec = TW.warnAt(idleSec());
      if (sec <= 0 || s.done) return;
      var ms = Math.max(0, (base === undefined ? clock() : base) + sec * 1000 - clock());
      idleT = win.setTimeout(function () { idleT = null; el.idle.hidden = false; }, ms);
    };
    // Anhalten, solange gesendet wird oder der Ausgang ungeklärt ist: data-idle-hold hält auch den Zeitgeber in terminal.js an.
    // Beim Freigeben starten beide Zähler neu („pdh-idle-reset“) – außer keep: dann läuft der Zeitgeber in terminal.js ab
    // idleBase weiter (er ist noch nicht abgelaufen) und „Noch da?“ zählt ab derselben Stelle.
    function holdIdle(on, keep) {
      on = !!on;
      if (on === idleHeld) return;
      idleHeld = on;
      body.dataset.idleHold = on ? '1' : '';
      if (on) {
        if (idleT) { win.clearTimeout(idleT); idleT = null; }
        el.idle.hidden = true;
        return;
      }
      capArm();
      if (keep) { idleArm(idleBase); return; }
      idleBase = clock();
      try { if (doc.dispatchEvent && win.CustomEvent) doc.dispatchEvent(new win.CustomEvent('pdh-idle-reset')); } catch (e) { /* ohne Ereignis startet die nächste Berührung neu */ }
      idleArm();
    }
    // Obergrenze (Anwender 07.12.2026: 10 Minuten): Ist der Ausgang ungeklärt, kehrt das Terminal genau HOLD_MAX nach der
    // letzten Berührung zurück – ist die Ruhezeit länger, nach der Ruhezeit (die Grenze verkürzt sie nie); vorher wie immer
    // „Noch da?“. Eingaben und Kürzel gehen dabei mit der Seite verloren. Dafür löst sich der Halt Ruhezeit vor dieser Frist:
    // terminal.js zählt dann die Ruhezeit und kehrt zurück. Das Zeitlimit des Sendens verschiebt die Frist nicht (sie hängt an
    // der Berührung); während gesendet wird, löst sich der Halt nie. Ruhezeit aus (0): keine Rückkehr, wie sonst auch.
    function capArm() {
      if (capT) { win.clearTimeout(capT); capT = null; }
      if (!idleHeld || !unsettled || s.sending || s.done) return;
      var idle = idleSec() * 1000;
      if (idle <= 0) return;
      var due = lastTouch + Math.max(HOLD_MAX, idle); // Rückkehr
      capT = win.setTimeout(function () {
        capT = null;
        if (s.sending) return;
        // ist der Zeitgeber in terminal.js noch nicht abgelaufen und endet er genau zur Frist (lange Ruhezeit), läuft er weiter
        holdIdle(false, idleBase + idle > clock() && idleBase + idle >= due);
      }, Math.max(0, due - idle - clock()));
    }
    // Berührung: bei ungeklärtem Ausgang hält das Terminal wieder an (auch nach der Freigabe durch die Grenze und nach
    // „Weitermachen“), die Frist zählt neu ab jetzt
    var onTouch = function () {
      lastTouch = idleBase = clock();
      if (unsettled && !s.sending && !s.done) {
        // „Noch da?“ bleibt bis zum Klick stehen (sonst träfe der Klick, was darunter liegt); der Klick blendet es aus
        var shown = !el.idle.hidden;
        holdIdle(true);
        el.idle.hidden = !shown;
        capArm();
        return;
      }
      if (idleHeld) { capArm(); return; }
      if (el.idle.hidden) idleArm();
    };

    // ----- Bildschirmtastatur: sichtbare Höhe folgt visualViewport -----
    var vv = win.visualViewport;
    var maxH = win.innerHeight || 0, lastW = win.innerWidth || 0;
    var fit = function () {
      var h = vv && vv.height ? vv.height : win.innerHeight;
      if (!h) return;
      if ((win.innerWidth || 0) !== lastW) { lastW = win.innerWidth || 0; maxH = 0; } // gedreht: die größte Höhe gilt neu
      maxH = Math.max(maxH, win.innerHeight || 0, h);
      setVar(body, '--tw-h', Math.round(h) + 'px');
      body.classList.toggle('tw-kb', h < maxH - 100);
      if (relayout) relayout();
    };

    // ----- Verdrahtung -----
    if (data.view) { // reine Anzeige (Schichtplan): im Fuß nur „Zum Start“, ohne Nachfrage
      var root = q('[data-tw]');
      if (root) root.classList.add('tw-view');
      el.cancel.textContent = 'Zum Start';
      onCancel = function () { if (!s.sending) leave(data.home); };
    }
    el.next.addEventListener('click', onNext);
    el.back.addEventListener('click', onBack);
    el.cancel.addEventListener('click', onCancel);
    el.askNo.addEventListener('click', function () { askOpen(false); });
    el.askYes.addEventListener('click', function () { leave(data.back); });
    el.prev.addEventListener('click', function () { if (pagerGo) pagerGo(-1); });
    el.nextp.addEventListener('click', function () { if (pagerGo) pagerGo(1); });
    el.idle.addEventListener('click', function () {
      el.idle.hidden = true;
      // „Weitermachen“ bei ungeklärtem Ausgang: wieder anhalten, die Frist zählt ab jetzt (die Berührung davor hat es meist
      // schon getan; ohne sie – z. B. Klick per Tastatur – hier)
      if (unsettled && !s.sending && !s.done) { lastTouch = clock(); holdIdle(true); capArm(); return; }
      idleArm();
    });
    el.done.addEventListener('click', function () { leave(data.home); });
    if (el.loginBtn) el.loginBtn.addEventListener('click', function () { if (el.login) el.login.hidden = false; });
    if (el.loginClose) el.loginClose.addEventListener('click', function () { if (el.login) el.login.hidden = true; });
    doc.addEventListener('pointerdown', onTouch, true);
    doc.addEventListener('keydown', onTouch, true);
    // Karte vorgehalten oder abgemeldet: nichts neu laden, Eingaben bleiben, Kopf und „Prüfen“ zeigen die Person von jetzt
    // terminal.js sendet das Ereignis nach jeder Nachfrage (auch bei gleicher Person): nur ein echter Wechsel zählt, und
    // gezeichnet werden nur Schritte neu, die von der Person abhängen (Textfeld, Fokus und Hinweise bleiben sonst stehen).
    var personStep = function (k) { return k === 'pruefen' || !!(def.personSteps && def.personSteps.indexOf(k) >= 0); };
    doc.addEventListener('pdh-card-login', function (e) {
      var on = !!(e && e.detail);
      var nameEl = q('[data-card-name]');
      var now = on && nameEl ? String(nameEl.textContent || '').trim() : '';
      var prev = s.person;
      s.person = now;
      if (now !== prev && def.onPerson) def.onPerson(s, ui);
      if (on && el.login) el.login.hidden = true;
      syncHead();
      if (now === prev || s.sending || s.done) return;
      if (personStep(s.step) || stepList().indexOf(s.step) < 0) { render(); return; }
      paintDots(position());
      syncButtons();
    });
    doc.addEventListener('pdh-login-panel', function (e) { s.loginOn = !!(e && e.detail); syncHead(); });
    var lp = doc.getElementById('login-panel'); // das erste Ereignis kam schon vor diesem Skript
    s.loginOn = !!(lp && !lp.hidden);
    if (vv && vv.addEventListener) vv.addEventListener('resize', fit);
    if (win.addEventListener) win.addEventListener('resize', fit);

    s.ui = ui; // für Rückrufe ohne ui (onReload)
    // erster Schritt: die Funktion darf vorwählen (begin liefert dann den Schritt, bei dem es weitergeht)
    var firstStep = function () {
      var k = typeof def.begin === 'function' ? def.begin(s, env()) : '';
      return k && stepList().indexOf(k) >= 0 ? k : stepList()[0];
    };
    function init() {
      loadErr = false;
      s.step = firstStep();
      if (data.pick) {
        s.infra = data.pick;
        s.plant = {};
        syncHead();
        // erst mit den Daten der Anlage steht fest, welcher Schritt der erste ist (z. B. Meldetexte)
        loadPlant(data.pick).then(function () { s.step = firstStep(); render(); }, function () { loadErr = true; render(); });
        ui.clear();
        ui.q('Lädt …');
        nextOff = true;
        syncButtons();
      } else {
        render();
      }
    }
    // Kamera: Liste der Geräte (ohne Freigabe nur die Arten); kommt sie später, Punkte und Tasten nachziehen.
    // Ohne die Schnittstelle (kein sicherer Kontext) entscheidet das Gerät: Handy und Tablet ja, feste Terminals nein.
    try {
      var nav = win.navigator;
      var md = nav && nav.mediaDevices;
      if (md && md.enumerateDevices) {
        md.enumerateDevices().then(function (list) {
          camera = TW.photoStep(true, (list || []).some(function (d) { return !!d && d.kind === 'videoinput'; }), null);
          if (camera && !s.done) { paintDots(position()); syncButtons(); }
        }, function () { camera = false; });
      } else {
        camera = TW.photoStep(false, false, TW.uaOf(nav));
      }
    } catch (e) { camera = false; }
    fit();
    idleArm();
    init();
    return { state: s, render: render };
  };

  // ---- Funktionen (Aufgaben 3–7) ----
  // Jede Funktion meldet sich hier mit TW.register('<fn>', {...}) an, bevor die Seite startet.

  // ---- Melden (Störung; Ticket nutzt dieselbe Definition) ----
  var KIND_DE = { electrical: 'elektrisch', mechanical: 'mechanisch' };
  var STATE_DE = { running: 'Anlage läuft', stopped: 'Anlage steht' };

  // Meldetexte der gewählten Anlage (Leseroute: texts = [{id, label, kind}])
  TW.reportTexts = function (s) {
    var p = s && s.infra && s.plant ? s.plant[s.infra] : null;
    return p && Array.isArray(p.texts) ? p.texts : [];
  };
  // der gewählte Meldetext – nur, wenn es ihn an der gewählten Anlage gibt
  TW.reportText = function (s) {
    if (!s || !s.textId) return null;
    var list = TW.reportTexts(s);
    for (var i = 0; i < list.length; i++) if (list[i] && list[i].id === s.textId) return list[i];
    return null;
  };
  // Schritte: wo (ohne bei nur einer Anlage) → was (nur mit Meldetexten) → text → art (nicht, wenn der Meldetext eine Art hat)
  // → zustand → foto (nur mit Kamera) → pruefen
  TW.reportSteps = function (s, env) {
    env = env || {};
    var out = [];
    if (!env.pick) out.push('wo');
    if (TW.reportTexts(s).length) out.push('was');
    out.push('text');
    var t = TW.reportText(s);
    if (!(t && t.kind)) out.push('art');
    out.push('zustand');
    if (env.camera) out.push('foto');
    out.push('pruefen');
    return out;
  };
  var cut = function (t, n) { return t.length > n ? t.slice(0, n - 1) + '…' : t; };

  // Definition für eine Meldung an url (POST mit Accept: application/json, terminal_report.go). o = Texte der Art:
  // ask = Frage am Schritt „was“ und „text“ (Störung: „Was ist los?“, Ticket: „Was wird gebraucht?“), need = Hinweis bei zu
  // kurzem Text. Dankestext und Überschrift kommen vom Server (terminalReportDone, terminalReportTitle).
  TW.reportDef = function (url, o) {
    o = o || {};
    var ask = o.ask || 'Was ist los?';
    var need = o.need || 'Bitte beschreiben, was los ist (mindestens 3 Zeichen).';
    var kindOf = function (s) { var t = TW.reportText(s); return t && t.kind ? t.kind : (s.kind || ''); };
    var pick = function (u, s, key, q, items) {
      u.q(q);
      u.grid(items.map(function (it) { return { id: it[0], label: it[1], on: s[key] === it[0] }; }), function (it) {
        s[key] = it.id;
        u.touch();
        u.next();
      }, key);
    };
    return {
      read: true,
      finish: 'Melden',
      steps: function (s, env) { return TW.reportSteps(s, env); },
      render: {
        was: function (u, s) {
          u.q(ask);
          var cur = TW.reportText(s);
          var items = TW.reportTexts(s).map(function (t) { return { id: t.id, label: t.label, on: !!cur && cur.id === t.id }; });
          items.push({ id: '', label: 'Eigener Text', cls: 'here', on: !cur && !!s.own });
          u.grid(items, function (it) {
            s.textId = it.id;
            s.own = !it.id;
            u.touch();
            u.next();
          }, 'was:' + s.infra);
        },
        text: function (u, s) {
          var t = TW.reportText(s);
          u.q(t ? 'Noch etwas dazu?' : ask);
          if (t) u.sub(t.label);
          u.field({ key: 'text', label: t ? 'Ergänzung (freiwillig)' : ask + ' (mindestens 3 Zeichen)', multiline: true, max: 2000 });
        },
        art: function (u, s) { pick(u, s, 'kind', 'Elektrisch oder mechanisch?', [['electrical', 'Elektrisch'], ['mechanical', 'Mechanisch']]); },
        zustand: function (u, s) { pick(u, s, 'state', 'Läuft die Anlage noch?', [['running', 'Anlage läuft'], ['stopped', 'Anlage steht']]); },
        foto: function (u) { u.q('Foto dazu?'); u.photos(3); }
      },
      check: {
        was: function (s) { return TW.reportText(s) || s.own ? '' : 'Bitte einen Meldetext oder „Eigener Text“ antippen.'; },
        text: function (s) {
          var n = String(s.text || '').trim().length;
          if (n > 2000) return 'Höchstens 2000 Zeichen.';
          return TW.reportText(s) || n >= 3 ? '' : need;
        },
        art: function (s) { return KIND_DE[kindOf(s)] ? '' : 'Bitte „Elektrisch“ oder „Mechanisch“ antippen.'; },
        zustand: function (s) { return STATE_DE[s.state] ? '' : 'Bitte antippen, ob die Anlage läuft oder steht.'; }
      },
      summary: function (s) {
        var t = TW.reportText(s), txt = String(s.text || '').trim(), rows = [];
        if (t) rows.push(['Meldung', t.label]);
        if (txt) rows.push([t ? 'Ergänzung' : 'Meldung', cut(txt, 120)]);
        if (KIND_DE[kindOf(s)]) rows.push(['Art', KIND_DE[kindOf(s)]]);
        if (STATE_DE[s.state]) rows.push(['Zustand', STATE_DE[s.state]]);
        if (s.photos && s.photos.length) rows.push(['Fotos', String(s.photos.length)]);
        return rows;
      },
      submit: function (s) {
        var t = TW.reportText(s);
        return {
          url: url,
          fields: [['infra', s.infra], ['text_id', t ? t.id : ''], ['text', String(s.text || '').trim()], ['kind', kindOf(s)],
            ['state', s.state || ''], ['name', s.person ? '' : (s.name || '')]],
          files: (s.photos || []).slice(0, 3)
        };
      }
    };
  };
  TW.register('stoerung', TW.reportDef('/terminal/stoerung'));
  TW.register('ticket', TW.reportDef('/terminal/ticket', { ask: 'Was wird gebraucht?', need: 'Bitte beschreiben, was gebraucht wird (mindestens 3 Zeichen).' }));

  // ---- Stillstand (terminal_downtime.go): wo → grund. Leseroute: reasons = [{id, name}], running = null | {reason, since}. ----
  var downInfo = function (s) { return s && s.infra && s.plant && s.plant[s.infra] ? s.plant[s.infra] : {}; };
  // die Gründe der gewählten Anlage
  TW.downtimeReasons = function (s) { var p = downInfo(s); return Array.isArray(p.reasons) ? p.reasons : []; };
  // der laufende Stillstand der gewählten Anlage (null, wenn keiner läuft)
  TW.downtimeRunning = function (s) { var p = downInfo(s); return p.running && typeof p.running === 'object' ? p.running : null; };
  // Schritte: wo (ohne bei nur einer Anlage) → grund; ein Tippen auf einen Grund beginnt sofort, „Ende“ beendet – kein „Prüfen“
  TW.downtimeSteps = function (s, env) { return env && env.pick ? ['grund'] : ['wo', 'grund']; };
  TW.register('stillstand', {
    read: true,
    finish: 'Melden',
    personSteps: ['grund'], // mit der Karte entfällt das Kürzelfeld
    steps: function (s, env) { return TW.downtimeSteps(s, env); },
    render: {
      grund: function (u, s) {
        var run = TW.downtimeRunning(s), list = TW.downtimeReasons(s);
        if (run) {
          u.q('Der Stillstand läuft');
          u.lines([['Grund', run.reason || 'ohne Grund'], ['Läuft', String(run.since || '')]], 'tw-run');
          u.grid([{ id: 'ende', label: 'Ende', cls: 'here' }], function () { u.touch(); u.send(); }, 'ende:' + s.infra);
          u.nextLabel('Ende'); // „Ende“ (Kachel oder Weiter) beendet
        } else if (!list.length) {
          u.q('Keine Stillstandsgründe an dieser Anlage');
          u.nextOff(true);
        } else {
          u.q('Warum steht die Anlage?');
          if (!s.person) u.field({ key: 'name', label: 'Kürzel/Name (freiwillig)', max: 40 });
          u.grid(list.map(function (r) { return { id: r.id, label: r.name, on: s.reasonId === r.id }; }), function (it) {
            s.reasonId = it.id;
            u.touch();
            u.send();
          }, 'grund:' + s.infra);
        }
      }
    },
    check: {
      grund: function (s) {
        if (TW.downtimeRunning(s)) return ''; // Weiter heißt dann „Ende“
        return TW.downtimeReasons(s).some(function (r) { return r.id === s.reasonId; }) ? '' : 'Bitte einen Grund antippen.';
      }
    },
    submit: function (s) {
      if (TW.downtimeRunning(s)) return { url: '/terminal/stillstand/finish', fields: [['infra', s.infra]], files: [], sig: 'finish' };
      // anderer Grund nach einem Netzfehler = neue Kennung (wie die Rüsttaste)
      return { url: '/terminal/stillstand/start', fields: [['infra', s.infra], ['reason_id', s.reasonId || ''], ['name', s.person ? '' : (s.name || '')]], files: [], sig: s.reasonId || '' };
    }
  });

  // ---- Rüsten (terminal_setup.go): wo → taste. Leseroute: buttons = [{id, name, current}], running = null | {text, overrun}, fault = Text. ----
  var setupInfo = function (s) { return s && s.infra && s.plant && s.plant[s.infra] ? s.plant[s.infra] : {}; };
  // die Rüsttasten der gewählten Anlage
  TW.setupButtons = function (s) { var p = setupInfo(s); return Array.isArray(p.buttons) ? p.buttons : []; };
  // die laufende Rüstzeit der gewählten Anlage (null, wenn keine läuft)
  TW.setupRunning = function (s) { var p = setupInfo(s); return p.running && typeof p.running === 'object' ? p.running : null; };
  // Text „Störung durch Rüsten“ (leer, wenn nichts ansteht)
  TW.setupFault = function (s) { var p = setupInfo(s); return typeof p.fault === 'string' ? p.fault : ''; };
  // eine Rüsttaste, die jetzt gestartet werden kann (nicht die laufende)
  TW.setupStartable = function (s) {
    return TW.setupButtons(s).some(function (b) { return b.id === s.buttonId && !b.current; });
  };
  // Darf an der gewählten Anlage nachgetragen werden (Leseroute: nachtragen) und gibt es die Auswahlwerte (Seitendaten ago, dur)?
  TW.setupCanAdd = function (s, data) {
    var p = setupInfo(s);
    return p.nachtragen === true && !!data && Array.isArray(data.ago) && data.ago.length > 0 && Array.isArray(data.dur) && data.dur.length > 0;
  };
  // Die Dauern der Auswahl, die nicht über den Beginn hinausreichen (dur = [{value, label}], ago = Minuten zurück): nur diese gelten.
  TW.durFor = function (dur, ago) {
    var a = Number(ago);
    return (dur || []).filter(function (c) { return Number(c.value) <= a; });
  };
  var choiceLabel = function (list, v) {
    for (var i = 0; i < (list || []).length; i++) if (list[i].value === v) return list[i].label;
    return '';
  };
  // Schritte: wo (ohne bei nur einer Anlage) → taste; ein Tippen auf eine Rüsttaste beginnt sofort, „Fertig“ beendet – kein „Prüfen“.
  // Die Taste „Nachtragen“ (s.rMode = 'add') führt weiter: nachtaste → beginn → dauer → pruefen.
  TW.setupSteps = function (s, env) {
    var head = env && env.pick ? ['taste'] : ['wo', 'taste'];
    return s && s.rMode === 'add' ? head.concat(['nachtaste', 'beginn', 'dauer', 'pruefen']) : head;
  };
  TW.register('rusten', {
    read: true,
    finish: function (s) { return s && s.rMode === 'add' ? 'Nachtragen' : 'Starten'; },
    personSteps: ['taste'], // mit der Karte entfällt das Kürzelfeld
    steps: function (s, env) { return TW.setupSteps(s, env); },
    enter: { taste: function (s) { s.rMode = ''; } }, // zurück zur Tastenwahl: der Weg „Nachtragen“ ist verlassen (die Wahl bleibt gespeichert)
    render: {
      nachtaste: function (u, s) {
        u.q('Welche Rüstzeit wird nachgetragen?');
        u.grid(TW.setupButtons(s).map(function (b) { return { id: b.id, label: b.name, on: s.addBtn === b.id }; }), function (it) {
          s.addBtn = it.id;
          u.touch();
          u.next();
        }, 'nachtaste:' + s.infra);
      },
      beginn: function (u, s) {
        u.q('Wann hat es angefangen?');
        u.grid((u.data.ago || []).map(function (c) { return { id: c.value, label: c.label, on: s.ago === c.value }; }), function (it) {
          s.ago = it.id;
          if (s.dur && !TW.durFor(u.data.dur, s.ago).some(function (c) { return c.value === s.dur; })) s.dur = ''; // die Dauer darf nicht über den Beginn hinausreichen
          u.touch();
          u.next();
        }, 'beginn');
      },
      dauer: function (u, s) {
        u.q('Wie lange hat es gedauert?');
        u.grid(TW.durFor(u.data.dur, s.ago).map(function (c) { return { id: c.value, label: c.label, on: s.dur === c.value }; }), function (it) {
          s.dur = it.id;
          u.touch();
          u.next();
        }, 'dauer:' + s.ago);
      },
      taste: function (u, s) {
        var run = TW.setupRunning(s), list = TW.setupButtons(s), fault = TW.setupFault(s), items = [];
        if (run) {
          u.q('Es wird gerüstet'); // am kleinen Bildschirm blendet das CSS die Frage aus, wenn das Kürzelfeld dabei ist (Platz für die Tasten)
          // eine Zeile: der Platz am kleinen Bildschirm gehört den Tasten
          u.lines([['Läuft', String(run.text || '') + (run.overrun ? ' – Höchstdauer überschritten' : '')]], 'tw-run');
          items.push({ id: 'fertig', label: 'Fertig', cls: 'here' });
          // „Fertig“ (Kachel oder Weiter) beendet; nach einem Netzfehler heißt die Fußtaste „Nochmal“ und wiederholt den
          // ausstehenden Auftrag (auch einen Tastenwechsel) – „Fertig“ bleibt als Kachel
          if (!s.retry) u.nextLabel('Fertig');
        } else {
          u.q(list.length ? 'Was wird gerüstet?' : 'Keine Rüsttasten an dieser Anlage');
          if (fault) u.sub(fault, true); // Störung durch Rüsten: auffällig und nicht gekürzt
        }
        // Weiter ist ohne Wahl gesperrt (die Taste würde nur einen Hinweis zeigen); mit laufender Rüstzeit heißt es Fertig
        if (!run && !TW.setupStartable(s)) u.nextOff(true);
        // das Kürzel gehört auch zum Wechsel der Taste bei laufender Rüstzeit (die neue Rüstzeit trägt es)
        if (list.length && !s.person) u.field({ key: 'name', label: 'Kürzel/Name (freiwillig)', max: 40 });
        list.forEach(function (b) { items.push({ id: b.id, label: b.name, sub: b.current ? 'läuft' : '', off: !!b.current, on: !b.current && s.buttonId === b.id }); });
        // Nachtragen ist eine Nebenaktion: letzte Kachel, mit dem Rand der Hauptwahl (cls here) statt der Fläche einer Rüsttaste
        if (TW.setupCanAdd(s, u.data)) items.push({ id: 'nachtragen', label: 'Nachtragen', cls: 'here' });
        if (items.length) {
          u.grid(items, function (it) {
            u.touch();
            if (it.id === 'nachtragen') { s.rMode = 'add'; u.next(); return; } // weiter zu „Welche Rüstzeit?“
            s.rMode = '';
            if (it.id === 'fertig') { s.rAct = 'finish'; u.send(); return; }
            s.buttonId = it.id;
            s.rAct = 'start';
            u.send();
          }, 'taste:' + s.infra);
        }
      }
    },
    check: {
      taste: function (s) {
        if (s.rMode === 'add') return ''; // „Nachtragen“ gewählt
        if (s.retry && s.rAct) return ''; // „Nochmal“: derselbe Auftrag (Start oder Ende) mit derselben Kennung
        if (TW.setupRunning(s)) { s.rAct = 'finish'; return ''; } // Weiter heißt dann „Fertig“
        if (TW.setupStartable(s)) { s.rAct = 'start'; return ''; }
        return 'Bitte eine Rüsttaste antippen.';
      },
      nachtaste: function (s) { return TW.setupButtons(s).some(function (b) { return b.id === s.addBtn; }) ? '' : 'Bitte eine Rüsttaste antippen.'; },
      beginn: function (s, data) {
        return data && (data.ago || []).some(function (c) { return c.value === s.ago; }) ? '' : 'Bitte antippen, wann es angefangen hat.';
      },
      dauer: function (s, data) {
        return data && TW.durFor(data.dur, s.ago).some(function (c) { return c.value === s.dur; }) ? '' : 'Bitte antippen, wie lange es gedauert hat.';
      }
    },
    summary: function (s, data) {
      if (s.rMode !== 'add') return [];
      var b = TW.setupButtons(s).filter(function (x) { return x.id === s.addBtn; })[0];
      return [['Rüsttaste', b ? b.name : ''], ['Beginn', choiceLabel(data && data.ago, s.ago)], ['Dauer', choiceLabel(data && data.dur, s.dur)]];
    },
    submit: function (s) {
      if (s.rMode === 'add') {
        return {
          url: '/terminal/rusten/add',
          fields: [['infra', s.infra], ['button_id', s.addBtn || ''], ['ago', s.ago || ''], ['dur', s.dur || ''], ['name', s.person ? '' : (s.name || '')]],
          files: [],
          sig: 'add|' + (s.addBtn || '') + '|' + (s.ago || '') + '|' + (s.dur || '') // Taste, Beginn, Dauer: andere Angaben = neue Kennung
        };
      }
      if (s.rAct === 'finish') return { url: '/terminal/rusten/finish', fields: [['infra', s.infra]], files: [], sig: 'finish' };
      return { url: '/terminal/rusten/start', fields: [['infra', s.infra], ['button_id', s.buttonId || ''], ['name', s.person ? '' : (s.name || '')]], files: [], sig: s.buttonId || '' };
    }
  });

  // ---- Vorgänge und Wartungen (terminal_wizard_vorg.go): Vorgang wählen, Aktion wählen, Person/Text, senden ----
  var V_URL = { start: '/terminal/vorgaenge/start', warten: '/terminal/vorgaenge/warten', beenden: '/terminal/vorgaenge/beenden', unterbrechen: '/terminal/vorgaenge/unterbrechen', ergaenzen: '/terminal/vorgaenge/ergaenzen' };
  var V_ACTS = { start: 'Starten', warten: 'Wartet', beenden: 'Fertig melden', unterbrechen: 'Unterbrechen', ergaenzen: 'Ergänzen' };

  // Vorgänge eines Reiters: 'mine' = die der Person; sonst die Art. Mit nur einer Art gibt es keinen Reiter (alle).
  TW.vorgItems = function (vorg, tab) {
    var list = (vorg && vorg.items) || [];
    if (!vorg || (vorg.kinds || []).length < 2) return list;
    return list.filter(function (it) { return tab === 'mine' ? it.mine : it.type === tab; });
  };
  // Reiter: „Meine“ nur, wenn es welche gibt; dann die Arten.
  TW.vorgTabs = function (vorg) {
    var tabs = [];
    if (!vorg || (vorg.kinds || []).length < 2) return tabs;
    if ((vorg.items || []).some(function (it) { return it.mine; })) tabs.push({ id: 'mine', label: 'Meine' });
    vorg.kinds.forEach(function (k) { tabs.push({ id: k.type, label: k.plural || k.label }); });
    return tabs;
  };
  TW.vorgFind = function (vorg, sel) {
    var l = (vorg && vorg.items) || [];
    for (var i = 0; i < l.length; i++) if (l[i].sel === sel) return l[i];
    return null;
  };
  // Welche Aktionen bietet ein Vorgang an? (Der Server prüft jede noch einmal.)
  TW.vorgActs = function (it, vorg) {
    if (!it || !vorg) return [];
    var ro = vorg.readOnly === true, can = !ro && it.canAct, out = [];
    // Wartung mit Checkliste: Unterbrechen (bucht die Zeit, Notiz für den Nächsten) statt Warten
    if (it.group === 'work') out.push({ id: it.check ? 'unterbrechen' : 'warten', on: can }); else out.push({ id: 'start', on: can, label: it.group === 'wait' ? 'Weiter arbeiten' : 'Starten' });
    if (it.group === 'work') out.push(it.check ? { id: 'beenden', on: !ro && it.canDone, label: 'Checkliste' } : { id: 'beenden', on: !ro && it.canDone }); // nur Laufendes nimmt der Server an
    out.push({ id: 'ergaenzen', on: can });
    return out;
  };

  var stepsFor = function (s, env) {
    var st = ['vorgang', 'aktion'];
    if (s.act === 'ergaenzen') st.push('text');
    if (s.act === 'warten') st.push('wieder'); // Wiedervorlage mit einem Tipp (wait.go)
    if (s.act === 'start' || (!env.card && (s.act === 'ergaenzen' || s.act === 'beenden' || s.act === 'unterbrechen'))) st.push('personen');
    return st;
  };
  var vorgDef = function (maintenance) {
    return {
      read: false,
      personSteps: ['vorgang', 'aktion', 'personen'],
      finish: function (s) { return V_ACTS[s && s.act] || 'Senden'; },
      steps: function (s, env) { return stepsFor(s, env); },
      enter: { vorgang: function (s) { if (s.act) s.act = ''; } },
      // aus der Vorgangsleiste: ?sel=<Vorgang>&act=<Aktion> wählt den Vorgang (und die Aktion) vor
      begin: function (s, env) {
        var v = env.data.vorg;
        if (v && v.miss) s.vMiss = true;
        if (!v || !v.sel) return '';
        var it = TW.vorgFind(v, v.sel);
        if (!it) return '';
        s.sel = v.sel;
        var act = v.act === 'fertig' ? 'beenden' : v.act;
        var ok = TW.vorgActs(it, v).some(function (a) { return a.id === act && a.on; });
        if (!ok) return 'aktion';
        s.act = act;
        var list = stepsFor(s, env);
        return list[list.indexOf('aktion') + 1] || 'aktion';
      },
      onReload: function (s) { s.vAt = 0; }, // der Server sagt „nicht mehr da“: die Liste beim nächsten Zeichnen neu holen
      onPerson: function (s) { s.pplSet = false; s.ppl = []; s.who = ''; }, // andere Person: die Vorwahl gilt nicht mehr
      render: {
        vorgang: function (u, s) {
          var vorg = u.data.vorg || { kinds: [], items: [] };
          // frisch halten: beim Zeichnen, nach Kartenwechsel und wenn die Liste älter als 4 s ist
          var now = Date.now();
          if (!s.vBusy && (s.vPerson !== s.person || !s.vAt || now - s.vAt > 4000)) {
            s.vBusy = true;
            u.fetchJSON('/terminal/assistent/' + encodeURIComponent(u.data.fn) + '/liste').then(function (r) {
              s.vBusy = false;
              s.vAt = Date.now();
              s.vPerson = s.person;
              if (r && r.status === 200 && r.json && r.json.items) { u.data.vorg = r.json; u.data.err = ''; if (s.step === 'vorgang') u.redraw(); }
            }, function () { s.vBusy = false; s.vAt = Date.now(); });
          }
          var tabs = TW.vorgTabs(vorg);
          if (tabs.length && !tabs.some(function (t) { return t.id === s.tab; })) s.tab = tabs[0].id;
          u.q(maintenance ? 'Welche Wartung?' : 'Welcher Vorgang?');
          if (u.data.err) u.note(u.data.err);
          else if (s.vMiss) u.note('Der Vorgang aus der Leiste steht nicht mehr in der Liste. Bitte hier wählen.');
          else if (vorg.readOnly && vorg.why) u.note(vorg.why);
          if (tabs.length) u.tabs(tabs, s.tab, function (id) { s.tab = id; u.redraw(); });
          var items = TW.vorgItems(vorg, s.tab).map(function (it) {
            return { id: it.sel, label: it.title, sub: [it.status, it.wait || '', it.here || '', it.path, it.overdue ? 'überfällig' : ''].filter(Boolean).join(' · '), on: s.sel === it.sel };
          });
          if (vorg.more && items.length) u.sub('… und ' + vorg.more + ' weitere offene Vorgänge (im PDH)');
          if (!items.length) { u.sub(maintenance ? 'Keine Wartung fällig.' : 'Keine offenen Vorgänge.'); u.nextOff(true); return; }
          u.grid(items, function (it) { s.sel = it.id; s.act = ''; s.vMiss = false; u.touch(); u.next(); }, 'vorgang:' + (s.tab || ''));
        },
        aktion: function (u, s) {
          var vorg = u.data.vorg || {};
          var it = TW.vorgFind(vorg, s.sel);
          s.vDetail = s.vDetail || {};
          u.q('Was möchtest du tun?');
          if (!it) { u.sub('Der Vorgang ist nicht mehr da.', true); u.nextOff(true); return; }
          var det = s.vDetail[it.sel];
          if (!det && !s.vDetBusy) {
            s.vDetBusy = it.sel;
            u.fetchJSON('/terminal/assistent/' + encodeURIComponent(u.data.fn) + '/detail?sel=' + encodeURIComponent(it.sel)).then(function (r) {
              s.vDetBusy = '';
              s.vDetail[it.sel] = r && r.status === 200 && r.json ? r.json : { none: true };
              if (s.step === 'aktion') u.redraw();
            }, function () { s.vDetBusy = ''; s.vDetail[it.sel] = { none: true }; });
          }
          var rows = [['Vorgang', it.title], ['Wo', it.path || ''], ['Stand', it.status + (it.overdue ? ' – überfällig' : '') + (it.wait ? ' · ' + it.wait : '')]];
          if (it.here) rows.push(['Rundgang', it.here]);
          if (it.due) rows.push(['Fällig', it.due]);
          if (it.people && it.people.length) rows.push(['Dabei', it.people.map(function (p) { return p.name; }).join(', ')]);
          if (det && det.desc) rows.push(['Beschreibung', det.desc]);
          u.lines(rows, 'tw-vorg');
          var why = (det && det.lock) || (vorg.readOnly && vorg.why) || '';
          if (why) u.note(why);
          var items = TW.vorgActs(it, vorg).map(function (a) { return { id: a.id, label: a.label || V_ACTS[a.id], off: !a.on }; });
          if (vorg.pdh && it.type === 'maintenance') items.push({ id: 'pdh', label: 'Im PDH öffnen', cls: 'here' });
          u.nextOff(true);
          u.grid(items, function (c) {
            u.touch();
            if (c.id === 'pdh') { u.post('/terminal/pdh', [['next', '/maintenance/tasks/' + it.id + (it.stations && it.stations[0] ? '?station=' + it.stations[0] : '')]]); return; }
            s.act = c.id;
            u.next();
          }, 'aktion');
        },
        wieder: function (u, s) {
          u.q('Bis wann warten?');
          var cur = s.wait || '1w';
          u.grid([['1d', 'Bis morgen'], ['1w', '1 Woche'], ['2w', '2 Wochen']].map(function (w) { return { id: w[0], label: w[1], on: cur === w[0] }; }), function (c) {
            u.touch();
            s.wait = c.id;
            u.next();
          }, 'wieder');
        },
        text: function (u, s) {
          u.q('Was soll vermerkt werden?');
          u.field({ key: 'text', label: 'Maßnahme oder Hinweis', multiline: true, max: 500 });
        },
        personen: function (u, s) {
          var vorg = u.data.vorg || {};
          var multi = s.act === 'start';
          u.q(multi ? 'Wer arbeitet daran?' : 'Wer meldet das?');
          if (multi && !s.pplSet) {
            s.pplSet = true;
            s.ppl = (vorg.people || []).filter(function (p) { return s.person && p.name === s.person; }).map(function (p) { return p.id; });
          }
          var items = (vorg.people || []).map(function (p) { return { id: p.id, label: p.name, on: multi ? (s.ppl || []).indexOf(p.id) >= 0 : s.who === p.id }; });
          if (!items.length) { u.sub('Keine Personen zur Auswahl.', true); u.nextOff(true); return; }
          u.grid(items, function (c) {
            u.touch();
            if (multi) {
              var a = (s.ppl || []).slice(), i = a.indexOf(c.id);
              if (i >= 0) a.splice(i, 1); else a.push(c.id);
              s.ppl = a;
              u.redraw();
              return;
            }
            s.who = c.id;
            u.next();
          }, 'personen:' + s.act);
        }
      },
      check: {
        vorgang: function (s, data) { return TW.vorgFind(data.vorg, s.sel) ? '' : 'Bitte einen Vorgang antippen.'; },
        aktion: function (s) { return s.act ? '' : 'Bitte eine Aktion antippen.'; },
        wieder: function () { return ''; },
        text: function (s) { return String(s.text || '').trim() ? '' : 'Bitte einen Text eingeben.'; },
        personen: function (s) {
          if (s.act === 'start') return (s.ppl || []).length ? '' : 'Bitte mindestens eine Person antippen.';
          return s.who ? '' : 'Bitte eine Person antippen.';
        }
      },
      summary: function (s, data) {
        var it = TW.vorgFind(data && data.vorg, s.sel);
        var sum = [['Vorgang', it ? it.title : ''], ['Aktion', V_ACTS[s.act] || '']];
        if (s.act === 'warten') sum.push(['Wiedervorlage', { '1d': 'morgen', '1w': 'in 1 Woche', '2w': 'in 2 Wochen' }[s.wait || '1w']]);
        return sum;
      },
      submit: function (s) {
        var p = String(s.sel || '').split(':');
        var f = [['type', p[0] || ''], ['id', p.slice(1).join(':')]];
        if (s.act === 'start') (s.ppl || []).forEach(function (id) { f.push(['people', id]); });
        else if (s.act === 'ergaenzen' || s.act === 'beenden' || s.act === 'unterbrechen') { if (!s.person && s.who) f.push(['who', s.who]); }
        if (s.act === 'ergaenzen') f.push(['text', String(s.text || '').trim()]);
        if (s.act === 'warten') f.push(['wait', s.wait || '1w']);
        return { url: V_URL[s.act], fields: f, files: [], sig: s.act + '|' + s.sel + '|' + (s.ppl || []).join(',') + '|' + (s.who || '') + '|' + (s.act === 'ergaenzen' ? s.text : s.act === 'warten' ? s.wait || '1w' : '') };
      },
      // „Fertig melden“ antwortet mit dem Token für den Abschluss-Assistenten des PDH (Störung, Ticket, Wartung)
      after: function (rep, u, s) {
        var b = rep.raw;
        if (!b || !b.token) return false;
        if (!u.hasComplete()) { u.note('Der Abschluss-Assistent fehlt – bitte im PDH abschließen.'); return true; }
        u.hold(true); // solange der Abschluss-Assistent offen ist, kehrt das Terminal nicht zur Startseite zurück
        u.complete(b.type, b.id, function () { u.hold(false); u.go(u.data.home); }, Object.assign({}, b, { pre: b.pre || [], whoID: s.person ? '' : s.who || '', onCancel: function () { u.hold(false); } }));
        return true;
      }
    };
  };
  TW.register('vorgaenge', vorgDef(false));
  TW.register('wartung', vorgDef(true));

  // ---- Zeiterfassung (terminal_wizard_zeit.go): Person, Buchung, Mitarbeitende, Ziel, Tätigkeit, Prüfen ----
  var Z_KINDS = [['kommen', 'Kommen'], ['gehen', 'Gehen'], ['pause_beginn', 'Pause Beginn'], ['pause_ende', 'Pause Ende']];
  var Z_LABEL = { kommen: 'Kommen', gehen: 'Gehen', pause_beginn: 'Pause Beginn', pause_ende: 'Pause Ende', start: 'Arbeit beginnen', stop: 'Arbeit beenden' };
  var Z_URL = '/terminal/assistent/zeit/';
  var PLAN_URL = '/terminal/assistent/schichtplan/';
  var zext = function (data) { return (data && data.ext) || {}; };
  var zpeople = function (data) { return zext(data).people || []; };
  // Dürfen Personen mitarbeiten (Mehrfachwahl)? Nur ohne Karte und mit mehr als einer Person zur Auswahl.
  TW.zeitMulti = function (s, env) { return !env.card && zpeople(env.data).length > 1; };
  TW.zeitCut = function (list, max) {
    list = list || [];
    var t = list.slice(0, max).join(', ');
    return list.length > max ? t + ' … und ' + (list.length - max) + ' weitere' : t;
  };
  // Schritte: Person (ohne Karte) → Buchung → (Arbeit:) Mitarbeitende → Woran → Ziel → Tätigkeit → Notiz → Prüfen
  TW.zeitSteps = function (s, env) {
    var e = zext(env.data), out = [];
    if (s.status) return ['status'];
    if (s.act === 'weiter') return ['weiter'];
    if (e.needCard) return ['karte'];
    if (!env.card) {
      if (!e.canAct) return ['karte'];
      out.push('wer');
    }
    out.push('was');
    if (s.act === 'start' || s.act === 'stop') {
      if (TW.zeitMulti(s, env)) out.push('mitarbeit');
    }
    if (s.act === 'start') {
      out.push('woran');
      if (s.ziel === 'vorgang') out.push('vorgang');
      else if (s.ziel === 'plant') out.push('anlage');
      else if (s.ziel === 'it_asset') out.push('asset');
      else if (s.ziel === 'other') out.push('freitext');
      if (s.ziel && s.ziel !== 'vorgang' && (e.activities || []).length) out.push('taetigkeit');
      if (s.ziel === 'plant' || s.ziel === 'it_asset') out.push('notiz');
      out.push('pruefen');
    } else if (s.act === 'stop') out.push('pruefen');
    return out;
  };
  TW.zeitTargetLabel = function (s, data) {
    var e = zext(data);
    if (s.ziel === 'vorgang') {
      var it = (e.items || []).filter(function (x) { return x.sel === s.sel; })[0];
      return it ? it.label + ': ' + it.title : '';
    }
    if (s.ziel === 'plant') return s.plantName || '';
    if (s.ziel === 'it_asset') return s.assetName || '';
    if (s.ziel === 'other') return String(s.text || '').trim();
    return '';
  };
  TW.zeitActLabel = function (id, data) {
    var a = zext(data).activities || [];
    for (var i = 0; i < a.length; i++) for (var j = 0; j < a[i].items.length; j++) if (a[i].items[j].id === id) return a[i].items[j].name;
    return '';
  };
  // wer bucht? Ohne Karte die gewählten Personen, sonst niemand (die Karte entscheidet am Server)
  TW.zeitWho = function (s, env) {
    if (env.card) return [];
    var l = (s.mit || []).slice();
    if (!l.length && s.wer) l.push(s.wer);
    return l;
  };
  TW.zeitSubmit = function (s, env) {
    var f = [], who = TW.zeitWho(s, env);
    if (s.act === 'weiter') {
      f.push(['jti', s.wJti || ''], ['antwort', s.wAnswer || '']);
      if (s.wAnswer === 'uebernehmen') { f.push(['sel', s.wSel || '']); if (!env.card && s.wWho) f.push(['who', s.wWho]); }
      return { url: '/terminal/zeit/weiter', fields: f, files: [], sig: 'w|' + s.wJti + '|' + s.wAnswer + '|' + (s.wSel || '') + '|' + (s.wWho || '') };
    }
    if (s.act !== 'start' && s.act !== 'stop') {
      f.push(['kind', s.act]);
      // eine Einzelbuchung gilt immer der gewählten Person, nie einer Mitarbeit-Auswahl
      var one = env.card ? [] : (s.wer ? [s.wer] : who.slice(0, 1));
      one.forEach(function (id) { f.push(['who', id]); });
      return { url: '/terminal/zeit/buchen', fields: f, files: [], sig: 'k|' + s.act + '|' + one.join(',') };
    }
    if (s.act === 'stop') {
      who.forEach(function (id) { f.push(['who', id]); });
      return { url: '/terminal/zeit/arbeit/stop', fields: f, files: [], sig: 'stop|' + who.join(',') };
    }
    if (s.ziel === 'vorgang') f.push(['sel', s.sel || '']);
    else if (s.ziel === 'plant') f.push(['type', 'plant'], ['id', s.plantId || '']);
    else if (s.ziel === 'it_asset') f.push(['type', 'it_asset'], ['id', s.assetId || '']);
    else f.push(['type', 'other'], ['id', '']);
    who.forEach(function (id) { f.push(['who', id]); });
    if (s.ziel !== 'vorgang') {
      var t = String(s.text || '').trim();
      if (t) f.push(['text', t]);
      if (s.activity) f.push(['activity_id', s.activity]);
    }
    return { url: '/terminal/zeit/arbeit/start', fields: f, files: [],
      sig: 'start|' + s.ziel + '|' + (s.sel || s.plantId || s.assetId || '') + '|' + who.join(',') + '|' + (s.text || '') + '|' + (s.activity || '') };
  };

  var zui = null;
  var zSearch = function () {
    var u = zui;
    if (!u) return;
    var s = u.s;
    s.assetBusy = true;
    u.fetchJSON(Z_URL + 'assets?q=' + encodeURIComponent(String(s.assetQ || '').trim())).then(function (r) {
      s.assetBusy = false;
      if (r && r.status === 200 && r.json) { s.assets = r.json; if (s.step === 'asset') u.redraw(); }
    }, function () { s.assetBusy = false; });
  };

  TW.register('zeit', {
    read: false,
    personSteps: ['wer', 'was', 'mitarbeit', 'woran', 'pruefen', 'weiter', 'karte'],
    finish: function (s) { return s.act === 'start' ? 'Starten' : s.act === 'stop' ? 'Beenden' : 'Buchen'; },
    steps: function (s, env) { return TW.zeitSteps(s, env); },
    // eine offene Nachfrage „Macht jemand weiter?“ zuerst; „Jetzt nicht“ überspringt sie
    begin: function (s, env) {
      var e = zext(env.data);
      if (e.ask && !s.askSkip && e.canAct) { s.act = 'weiter'; return 'weiter'; }
      return '';
    },
    // andere Person an der Karte: Daten neu holen (Buchungen, Vorgänge, Nachfrage hängen an der Person)
    onPerson: function (s, u) {
      s.wer = ''; s.mit = []; s.sel = ''; s.wItem = ''; s.wSel = ''; s.wWho = ''; s.wAnswer = '';
      if (s.act !== 'weiter') s.act = '';
      if (u) u.fetchJSON(Z_URL + 'liste').then(function (r) {
        if (r && r.status === 200 && r.json) { u.data.ext = r.json; if (!u.s.done && !u.s.sending) u.redraw(); }
      }, function () { /* die alten Daten bleiben */ });
    },
    enter: { was: function (s) { s.act = ''; s.mit = s.wer ? [s.wer] : []; }, woran: function (s) { s.ziel = ''; } },
    render: {
      karte: function (u, s) {
        var e = zext(u.data);
        u.q(e.needCard ? 'Bitte Karte vorhalten' : 'Die Zeiterfassung bedient nur das Terminal selbst.');
        u.nextOff(true);
        u.grid([{ id: 'status', label: 'Wer ist da?', cls: 'here' }], function () { s.status = true; u.redraw(); }, 'karte');
      },
      wer: function (u, s) {
        var ppl = zpeople(u.data);
        u.q('Wer bist du?');
        u.nextOff(true);
        var items = ppl.map(function (p) { return { id: p.id, label: p.name, on: s.wer === p.id }; });
        items.push({ id: '', label: 'Wer ist da?', cls: 'here' });
        u.grid(items, function (it) {
          if (!it.id) { s.status = true; u.redraw(); return; }
          u.touch();
          // die Daten der gewählten Person holen (Buchungen, Vorgänge, Nachfrage), dann weiter
          u.fetchJSON(Z_URL + 'liste?wer=' + encodeURIComponent(it.id)).then(function (r) {
            if (r && r.status === 200 && r.json && r.json.personId === it.id) {
              u.data.ext = r.json; s.wer = it.id; s.mit = [it.id]; s.act = '';
              if (r.json.ask && !s.askSkip) { s.act = 'weiter'; s.step = 'weiter'; u.redraw(); return; }
              u.next();
            } else { u.note('Diese Person steht nicht zur Auswahl.'); }
          }, function () { u.note('Keine Verbindung – bitte nochmal versuchen.'); });
        }, 'wer');
      },
      status: function (u, s) {
        var e = zext(u.data), rows = [];
        u.q('Wer ist da?');
        u.nextOff(true);
        rows.push(['Anwesend', TW.zeitCut(e.present, 6) || '–']);
        if ((e.pause || []).length) rows.push(['In Pause', TW.zeitCut(e.pause, 4)]);
        (e.working || []).slice(0, 4).forEach(function (w) { rows.push([w.name, w.what]); });
        if ((e.working || []).length > 4) rows.push(['', '… und ' + ((e.working || []).length - 4) + ' weitere bei der Arbeit']);
        u.lines(rows, 'tw-vorg');
        u.grid([{ id: 'zurueck', label: 'Zurück', cls: 'here' }], function () { s.status = false; u.redraw(); }, 'status');
      },
      was: function (u, s) {
        var e = zext(u.data), can = e.can || {};
        u.q(e.person ? e.person + ': Was möchtest du buchen?' : 'Was möchtest du buchen?');
        if (e.stateLabel) u.sub(e.stateLabel + (e.running ? ' · Arbeit: ' + e.running : ''));
        u.nextOff(true);
        var items = Z_KINDS.map(function (k) { return { id: k[0], label: k[1], off: can[k[0]] === false }; });
        items.push({ id: 'start', label: 'Arbeit beginnen', cls: 'here' });
        items.push({ id: 'stop', label: 'Arbeit beenden', cls: 'here', off: !!e.personId && !e.running });
        u.grid(items, function (it) {
          u.touch();
          s.act = it.id;
          if (it.id === 'start' || it.id === 'stop') { s.mit = s.mit && s.mit.length ? s.mit : (s.wer ? [s.wer] : []); u.next(); return; }
          u.send(); // eine Buchung wird mit dem Antippen gebucht
        }, 'was');
      },
      mitarbeit: function (u, s) {
        var ppl = zpeople(u.data);
        u.q(s.act === 'stop' ? 'Wer beendet die Arbeit?' : 'Wer arbeitet mit?');
        var items = ppl.map(function (p) { return { id: p.id, label: p.name, on: (s.mit || []).indexOf(p.id) >= 0 }; });
        u.grid(items, function (it) {
          u.touch();
          var a = (s.mit || []).slice(), i = a.indexOf(it.id);
          if (i >= 0) a.splice(i, 1); else a.push(it.id);
          s.mit = a;
          u.redraw();
        }, 'mitarbeit');
      },
      woran: function (u, s) {
        var e = zext(u.data);
        u.q('Woran wird gearbeitet?');
        u.nextOff(true);
        var items = [];
        if ((e.items || []).length) items.push({ id: 'vorgang', label: 'Vorgang', sub: e.items.length + ' offen' });
        items.push({ id: 'plant', label: 'Anlage' }, { id: 'it_asset', label: 'IT-Gerät' }, { id: 'other', label: 'Sonstiges' });
        u.grid(items, function (it) { u.touch(); s.ziel = it.id; s.sel = ''; u.next(); }, 'woran');
      },
      vorgang: function (u, s) {
        var e = zext(u.data);
        u.q('Welcher Vorgang?');
        var items = (e.items || []).map(function (x) { return { id: x.sel, label: x.title, sub: x.label + (x.path ? ' · ' + x.path : ''), on: s.sel === x.sel }; });
        if (!items.length) { u.sub('Keine offenen Vorgänge.'); u.nextOff(true); return; }
        u.nextOff(!s.sel);
        u.grid(items, function (it) { u.touch(); s.sel = it.id; u.next(); }, 'vorgang');
      },
      anlage: function (u, s) {
        u.q('An welcher Anlage?');
        u.nextOff(!s.plantId);
        if (s.zNav === undefined) s.zNav = s.siteOn ? u.data.site.start : u.data.root;
        var take = function (id, name) { u.touch(); s.plantId = id; s.plantName = name; u.next(); };
        if (u.site({ at: s.zNav, on: s.plantId, pick: take, go: function (at) { s.zNav = at; u.redraw(); } })) return;
        var lv = TW.level(u.data, s.zNav);
        u.sub(lv.crumbs.concat([lv.here]).map(function (c) { return c.name; }).join(' › '));
        var items = [{ id: lv.here.id, label: lv.here.name + ' wählen', cls: 'here', on: s.plantId === lv.here.id }].concat(u.siteTile(lv.here.id));
        lv.items.forEach(function (n) { items.push({ id: n.id, label: n.name, sub: n.kids ? 'Unteranlagen …' : '', kids: n.kids, on: s.plantId === n.id }); });
        if (lv.here.id !== u.data.root) items.push({ id: '^', label: 'Eine Ebene hoch', cls: 'here' });
        u.grid(items, function (it) {
          if (it.plan) { s.zNav = u.siteOpen(it.plan); u.redraw(); return; }
          if (it.id === '^') { var up = lv.crumbs[lv.crumbs.length - 1]; s.zNav = up ? up.id : u.data.root; u.redraw(); return; }
          if (it.kids && it.id !== lv.here.id) { s.zNav = it.id; u.redraw(); return; }
          take(it.id, it.id === lv.here.id ? lv.here.name : it.label);
        }, 'anlage:' + lv.here.id);
      },
      asset: function (u, s) {
        zui = u;
        if (s.assetQ === undefined) { s.assetQ = ''; zSearch(); }
        u.q('Welches IT-Gerät?');
        u.field({ key: 'assetQ', label: 'Suche (Name, Host, Adresse) – Enter sucht' });
        var res = s.assets || {};
        var items = (res.assets || []).map(function (a) { return { id: a.id, label: a.name, sub: a.path, on: s.assetId === a.id }; });
        if (res.more) u.sub('Es gibt mehr Treffer – bitte genauer suchen.');
        if (!items.length) { u.sub(s.assetBusy ? 'Sucht …' : 'Kein IT-Gerät gefunden.'); u.nextOff(true); return; }
        u.nextOff(!s.assetId);
        u.grid(items, function (it) { u.touch(); s.assetId = it.id; s.assetName = it.label; u.next(); }, 'asset');
      },
      freitext: function (u) {
        u.q('Woran wird gearbeitet?');
        u.field({ key: 'text', label: 'Kurz beschreiben (höchstens 200 Zeichen)', max: 200 });
      },
      taetigkeit: function (u, s) {
        var items = [{ id: '', label: 'Ohne Tätigkeit', cls: 'here', on: !s.activity }];
        (zext(u.data).activities || []).forEach(function (g) {
          g.items.forEach(function (a) { items.push({ id: a.id, label: a.name, sub: g.label, on: s.activity === a.id }); });
        });
        u.q('Welche Tätigkeit?');
        u.grid(items, function (it) { u.touch(); s.activity = it.id; u.next(); }, 'taetigkeit');
      },
      notiz: function (u) {
        u.q('Notiz dazu?');
        u.field({ key: 'text', label: 'Notiz (freiwillig, höchstens 200 Zeichen)', max: 200 });
      },
      pruefen: function (u, s) {
        var env = { card: !!s.person, data: u.data };
        u.q('Alles richtig?');
        var rows = [['Aktion', Z_LABEL[s.act] || '']];
        var who = TW.zeitWho(s, env).map(function (id) { var p = zpeople(u.data).filter(function (x) { return x.id === id; })[0]; return p ? p.name : ''; }).filter(Boolean);
        if (who.length) rows.push(['Wer', who.join(', ')]); else if (s.person) rows.push(['Wer', s.person]);
        if (s.act === 'start') {
          rows.push(['Woran', TW.zeitTargetLabel(s, u.data)]);
          if (s.activity) rows.push(['Tätigkeit', TW.zeitActLabel(s.activity, u.data)]);
          if (s.ziel !== 'vorgang' && s.ziel !== 'other' && String(s.text || '').trim()) rows.push(['Notiz', String(s.text).trim()]);
        }
        u.lines(rows);
      },
      weiter: function (u, s) {
        var e = zext(u.data), a = e.ask;
        if (!a) {
          u.q('Die Nachfrage ist beendet.');
          u.nextOff(true);
          u.grid([{ id: 'ok', label: 'Weiter', cls: 'here' }], function () { s.act = ''; s.askSkip = true; u.redraw(); }, 'weiter0');
          return;
        }
        var what = a.kind === 'gehen' ? 'Gehen' : 'Pause';
        u.q('Macht jemand weiter?');
        u.sub((a.fromName ? a.fromName + ' hat ' : '') + what + ' gebucht.' + (a.hidden ? ' (' + a.hidden + ' weiterer Vorgang ohne Anzeige)' : ''));
        u.nextOff(true);
        s.wJti = a.jti;
        if (s.wItem && !u.s.person) { // ohne Karte: wer übernimmt?
          u.q('Wer macht weiter?');
          var pk = (a.pick || []).map(function (p) { return { id: p.id, label: p.name }; });
          pk.push({ id: '', label: 'Abbrechen', cls: 'here' });
          u.grid(pk, function (it) {
            if (!it.id) { s.wItem = ''; u.redraw(); return; }
            s.wAnswer = 'uebernehmen'; s.wSel = s.wItem; s.wWho = it.id;
            u.send();
          }, 'weiterwer');
          return;
        }
        if (a.selfCard) u.note('Zum Weitermachen: Karte der anderen Person vorhalten.');
        var items = [];
        if (!a.selfCard) (a.items || []).forEach(function (it) { items.push({ id: it.sel, label: 'Übernehmen: ' + it.title, sub: it.label + (it.path ? ' · ' + it.path : '') }); });
        items.push({ id: '-', label: 'Niemand', cls: 'here' }, { id: '+', label: 'Jetzt nicht', cls: 'here' });
        u.grid(items, function (it) {
          u.touch();
          if (it.id === '+') { s.act = ''; s.askSkip = true; s.wItem = ''; u.redraw(); return; }
          if (it.id === '-') { s.wAnswer = 'niemand'; s.wSel = ''; s.wWho = ''; u.send(); return; }
          if (u.s.person) { s.wAnswer = 'uebernehmen'; s.wSel = it.id; s.wWho = ''; u.send(); return; }
          s.wItem = it.id;
          u.redraw();
        }, 'weiter');
      }
    },
    check: {
      wer: function (s, data) { return s.wer && zext(data).personId === s.wer ? '' : 'Bitte eine Person antippen.'; },
      was: function (s) { return s.act === 'start' || s.act === 'stop' ? '' : 'Bitte eine Buchung antippen.'; },
      mitarbeit: function (s) { return (s.mit || []).length ? '' : 'Bitte mindestens eine Person antippen.'; },
      woran: function (s) { return s.ziel ? '' : 'Bitte antippen, woran gearbeitet wird.'; },
      vorgang: function (s) { return s.sel ? '' : 'Bitte einen Vorgang antippen.'; },
      anlage: function (s) { return s.plantId ? '' : 'Bitte eine Anlage antippen.'; },
      asset: function (s) {
        if (!s.assetId) { zSearch(); return 'Bitte ein IT-Gerät antippen (oder suchen).'; }
        return '';
      },
      freitext: function (s) { return String(s.text || '').trim() ? '' : 'Bitte eintragen, woran gearbeitet wird.'; }
    },
    summary: function () { return []; },
    submit: function (s, data) { return TW.zeitSubmit(s, { card: !!s.person, data: data }); },
    // nach Gehen oder Pause Beginn: gibt es jetzt die Nachfrage „Macht jemand weiter?“ – dann kommt sie zuerst
    after: function (rep, u, s) {
      if (s.act !== 'gehen' && s.act !== 'pause_beginn') return false;
      u.fetchJSON(Z_URL + 'liste' + (s.wer ? '?wer=' + encodeURIComponent(s.wer) : '')).then(function (r) {
        if (r && r.status === 200 && r.json && r.json.ask && r.json.ask.items && r.json.ask.items.length) {
          u.data.ext = r.json; s.act = 'weiter'; s.step = 'weiter'; s.wAnswer = '';
          u.redraw();
          u.note(rep.text || '');
        } else { u.finish(rep); }
      }, function () { u.finish(rep); });
      return true;
    }
  });

  // ---- HMI (terminal_wizard_anzeige.go): Welches HMI? Ansehen oder Bedienen? Der Viewer bleibt eigener Bildschirm ----
  TW.hmiItems = function (data) { return zext(data).items || []; };
  TW.hmiFind = function (data, id) {
    var l = TW.hmiItems(data);
    for (var i = 0; i < l.length; i++) if (l[i].id === id) return l[i];
    return null;
  };
  // Schritte: die Auswahl entfällt bei genau einem HMI, „Ansehen/Bedienen“ entfällt, wenn nur Ansehen erlaubt ist
  TW.hmiSteps = function (s, env) {
    var l = TW.hmiItems(env.data), out = [];
    if (l.length !== 1) out.push('hmi');
    var it = l.length === 1 ? l[0] : TW.hmiFind(env.data, s.hmi);
    if (it && it.control) out.push('modus');
    return out.length ? out : ['hmi'];
  };
  TW.register('hmi', {
    read: false,
    steps: function (s, env) { return TW.hmiSteps(s, env); },
    begin: function (s, env) {
      var l = TW.hmiItems(env.data);
      if (l.length === 1) { s.hmi = l[0].id; return 'modus'; }
      return '';
    },
    render: {
      hmi: function (u, s) {
        var l = TW.hmiItems(u.data);
        u.q(l.length ? 'Welches HMI?' : 'Kein HMI verfügbar');
        u.nextOff(true);
        if (!l.length) return;
        u.grid(l.map(function (x) { return { id: x.id, label: x.name, sub: x.path, on: s.hmi === x.id }; }), function (it) {
          var x = TW.hmiFind(u.data, it.id);
          u.touch();
          s.hmi = it.id;
          if (x && x.control) u.next(); else if (x) u.go(x.view);
        }, 'hmi');
      },
      modus: function (u, s) {
        var x = TW.hmiFind(u.data, s.hmi);
        u.q('Ansehen oder Bedienen?');
        if (x) u.sub(x.name + (x.path ? ' · ' + x.path : ''));
        u.nextOff(true);
        if (!x) return;
        u.grid([{ id: 'view', label: 'Ansehen' }, { id: 'ctl', label: 'Bedienen' }], function (it) { u.go(it.id === 'ctl' ? x.ctl : x.view); }, 'modus');
      }
    },
    check: { hmi: function (s, data) { return TW.hmiFind(data, s.hmi) ? '' : 'Bitte ein HMI antippen.'; } },
    submit: function () { return { url: '/terminal/assistent/hmi', fields: [], files: [] }; } // wird nie gesendet (Navigation)
  });

  // ---- Schichtplan: Anzeige im Rahmen, Abteilung, Plan und Woche als Reiter ohne Seitenwechsel ----
  // Spalten je Seite: 7 Tage ab 720 px Breite, sonst 3; Zeilen je Seite nach der freien Höhe
  TW.planCols = function (w) { return w >= 720 ? 7 : 3; };
  TW.planRows = function (h, rowH) { return Math.max(1, Math.floor((h || 0) / (rowH || 54))); };
  TW.register('schichtplan', {
    read: false,
    steps: function () { return ['plan']; },
    render: {
      plan: function (u, s) {
        var p = u.data.ext || {};
        if (p.forbidden || p.denied) {
          u.q('Keine Berechtigung');
          u.sub('Für die Abteilungen dieses Terminals darf der Schichtplan hier nicht angezeigt werden.');
          u.nextOff(true);
          return;
        }
        u.q('Schichtplan ' + (p.deptName || '') + (p.planName ? ' · ' + p.planName : ''));
        var load = function (o) {
          if (s.pBusy) return;
          s.pBusy = true;
          var a = [];
          if (o.abt) a.push('abt=' + encodeURIComponent(o.abt));
          if (o.next) a.push('woche=naechste');
          a.push('plan=' + encodeURIComponent(o.plan || 'alle'));
          u.fetchJSON(PLAN_URL + 'liste?' + a.join('&')).then(function (r) {
            s.pBusy = false;
            if (r && r.status === 200 && r.json && !r.json.forbidden) { u.data.ext = r.json; s.pPage = s.pPageWant = 0; s.pDay = 0; u.redraw(); } else u.note('Das hat nicht geklappt – bitte nochmal versuchen.');
          }, function () { s.pBusy = false; u.note('Keine Verbindung.'); });
        };
        var tabRow = u.el('div', 'tw-ptabs');
        var tabsDone = function () { var b = u.body(); Array.prototype.slice.call(b.querySelectorAll(':scope > .tw-tabs')).forEach(function (x) { tabRow.appendChild(x); }); b.appendChild(tabRow); };
        if ((p.depts || []).length > 1) u.tabs(p.depts.map(function (d) { return { id: d.id, label: d.name }; }), p.dept, function (id) { load({ abt: id, next: p.next, plan: '' }); });
        if ((p.plans || []).length > 1 || p.plan) {
          var pl = [{ id: '', label: 'Alle' }].concat((p.plans || []).map(function (x) { return { id: x.id, label: x.name }; }));
          u.tabs(pl, p.plan || '', function (id) { load({ abt: p.dept, next: p.next, plan: id }); });
        }
        u.tabs([{ id: 'this', label: 'Diese Woche' }, { id: 'next', label: 'Nächste Woche' }], p.next ? 'next' : 'this', function (id) { load({ abt: p.dept, next: id === 'next', plan: p.plan }); });
        tabsDone();
        var today = p.showToday && (p.today || []).length ? ' · Heute: ' + p.today.map(function (g) { return g.title + ': ' + g.names.join(', '); }).join(' · ') : '';
        u.sub((p.week || '') + today);
        var box = u.el('div', 'tw-plan');
        u.body().appendChild(box);
        var draw = function () {
          box.textContent = '';
          var cols = TW.planCols(box.clientWidth || 0);
          var days = p.days || [];
          var dpages = Math.max(1, Math.ceil(days.length / cols));
          s.pDay = Math.min(s.pDay || 0, dpages - 1);
          var d0 = s.pDay * cols, dd = days.slice(d0, d0 + cols);
          var rows = p.rows || [];
          var rpp = rows.length || 1, pages = 1;
          var tbl = u.el('table', 'tw-ptab');
          var cap = u.el('caption', 'tw-sr', 'Schichtplan ' + (p.deptName || '') + (p.planName ? ' · ' + p.planName : '') + ' ' + (p.week || ''));
          tbl.appendChild(cap);
          var hr = u.el('tr');
          var th0 = u.el('th', 'tw-pname', ''); th0.setAttribute('scope', 'col'); th0.setAttribute('aria-label', 'Person');
          hr.appendChild(th0);
          dd.forEach(function (d) { var th = u.el('th', 'tw-pday' + (d.today ? ' today' : '') + (d.weekend ? ' wk' : ''), d.short + ' ' + d.label); th.setAttribute('scope', 'col'); hr.appendChild(th); });
          tbl.appendChild(hr);
          var fill = function () { rows.slice(s.pPage * rpp, s.pPage * rpp + rpp).forEach(function (r) {
            var tr = u.el('tr');
            var rh = u.el('th', 'tw-pname', r.name); rh.setAttribute('scope', 'row'); tr.appendChild(rh);
            dd.forEach(function (d, i) {
              var c = r.cells[d0 + i] || {};
              var td = u.el('td', 'tw-pcell' + (d.today ? ' today' : '') + (c.absent ? ' abs' : ''));
              if (c.absent) td.textContent = 'abwesend';
              else {
                if (c.shift) { td.appendChild(u.el('b', '', c.shift)); if (c.time) td.appendChild(u.el('small', '', c.time)); }
                (c.duties || []).forEach(function (x) { td.appendChild(u.el('small', 'duty', x)); });
              }
              tr.appendChild(td);
            });
            tbl.appendChild(tr);
          }); };
          box.appendChild(tbl);
          // alle Zeilen einsetzen, messen, wie viele ganz in den Platz passen, dann neu aufbauen
          s.pPage = 0;
          fill();
          var bar0 = dpages > 1 ? 104 : 0, avail = (box.clientHeight || 0) - bar0 - (hr.offsetHeight || 0) - 16;
          var trs = tbl.querySelectorAll('tr'), used = 0, fit = 0;
          for (var k = 1; k < trs.length; k++) { used += trs[k].offsetHeight; if (used > avail) break; fit++; }
          rpp = Math.max(1, fit || 1);
          pages = Math.max(1, Math.ceil(rows.length / rpp));
          s.pPage = Math.min(s.pPageWant || 0, pages - 1);
          s.pPageWant = s.pPage;
          Array.prototype.slice.call(tbl.querySelectorAll('tr')).slice(1).forEach(function (x) { tbl.removeChild(x); });
          fill();
          if (!rows.length) box.appendChild(u.el('p', 'tw-pempty', 'Keine Einteilung in dieser Woche.'));
          if (dpages > 1) {
            var bar = u.el('div', 'tw-pdays');
            var b1 = u.el('button', 't-btn', 'Frühere Tage'), b2 = u.el('button', 't-btn', 'Spätere Tage');
            b1.setAttribute('type', 'button');
            b2.setAttribute('type', 'button');
            b1.disabled = s.pDay <= 0;
            b2.disabled = s.pDay >= dpages - 1;
            b1.addEventListener('click', function () { s.pDay--; draw(); });
            b2.addEventListener('click', function () { s.pDay++; draw(); });
            bar.appendChild(b1);
            bar.appendChild(b2);
            box.appendChild(bar);
          }
          u.pager(pages, s.pPage, function (n) { s.pPage = s.pPageWant = Math.max(0, Math.min(pages - 1, n)); draw(); });
        };
        u.onResize(draw);
        draw();
        u.nextOff(true);
      }
    },
    submit: function () { return { url: '/terminal/assistent/schichtplan', fields: [], files: [] } } // reine Anzeige, wird nie gesendet
  });

  // ---- Formular: Ausfüllformulare (terminal_wizard_formular.go). Ein Feld je Schritt, nach jedem Schritt gespeichert ----
  var F_URL = '/terminal/assistent/formular/';
  var F_NOCAM = 'Dieses Gerät hat keine Kamera – das Foto bitte am PC oder Handy ergänzen. Der Entwurf bleibt erhalten.';
  var F_NET = 'Keine Verbindung – bitte nochmal versuchen.';
  // Schritte: Formular wählen, ggf. Bezug; mit Entwurf je sichtbarem Feld einer, „Prüfen“, danach die Unterschriften
  TW.formSteps = function (s) {
    var d = s.draft;
    if (!d) return s.tpl ? ['formular', 'bezug'] : ['formular'];
    var shown = (d.fields || []).filter(function (f) { return !f.hidden; });
    var out = ['formular'];
    shown.forEach(function (f) { if (f.type !== 'in.sign') out.push('f:' + f.key); });
    out.push('pruefen');
    shown.forEach(function (f) { if (f.type === 'in.sign') out.push('s:' + f.key); });
    return out;
  };
  // Anzeigewert eines Feldes in „Prüfen“
  TW.formShow = function (f, v) {
    if (f.type === 'in.check') return v === '1' ? 'Ja' : 'Nein';
    if (f.type === 'in.photo') return (f.photos || []).length ? (f.photos || []).length + ' Foto(s)' : '';
    if (f.type === 'in.choice' || f.type === 'in.ref') {
      var vals = [].concat(v || []);
      return (f.options || []).filter(function (o) { return vals.indexOf(o.id) >= 0; }).map(function (o) { return o.label; }).join(', ');
    }
    if (f.type === 'in.date' && /^\d{4}-\d\d-\d\d$/.test(v || '')) return v.slice(8) + '.' + v.slice(5, 7) + '.' + v.slice(0, 4);
    return v ? String(v) + (f.unit ? ' ' + f.unit : '') : '';
  };
  // Pflichtfelder (ohne Unterschrift), die noch fehlen
  TW.formMissing = function (fields, val) {
    return (fields || []).filter(function (f) {
      if (f.hidden || !f.required || f.type === 'in.sign') return false;
      if (f.type === 'in.check') return val(f.key) !== '1';
      return !TW.formShow(f, val(f.key));
    }).map(function (f) { return f.label; });
  };
  // Unterzeile eines Entwurfs: kurz, damit der Name in der Kachel lesbar bleibt
  TW.formDraftSub = function (d) {
    var w = String(d.when || ''), r = String(d.ref || '');
    if (w.length >= 16) w = w.slice(0, 6) + ' ' + w.slice(11);
    if (r.length > 18) r = r.slice(0, 17) + '…';
    return ['Entwurf ' + w, r].filter(Boolean).join(' · ');
  };
  var fKey = function (s) { return String(s.step || '').slice(2); };
  var fField = function (s) {
    var k = fKey(s);
    return s.draft ? (s.draft.fields || []).filter(function (f) { return f.key === k; })[0] : null;
  };
  // Entwurf vom Server übernehmen: der Server gilt (Werte, sichtbare Felder, Stand)
  var fLoad = function (s, j) {
    s.draft = { id: j.id, name: j.name, version: j.version, fields: j.fields || [] };
    s.draft.fields.forEach(function (f) {
      var v = f.value || '';
      if (f.type === 'in.choice') {
        var on = (f.options || []).filter(function (o) { return o.chosen; }).map(function (o) { return o.id; });
        v = f.multi ? on : (on[0] || '');
      }
      s['v_' + f.key] = v;
    });
  };
  var fReset = function (s) { s.draft = null; s.tpl = null; s.photos = []; s.photoFor = ''; s.pick = null; s.sig = null; s.tab = ''; };
  var fList = function (u) {
    u.fetchJSON(F_URL + 'liste').then(function (r) {
      if (r && r.status === 200 && r.json) { u.data.ext = r.json; if (!u.s.done && !u.s.sending) u.redraw(); }
    }, function () { /* die alte Liste bleibt */ });
  };
  var fFields = function (s) {
    var out = [['id', s.draft.id], ['version', String(s.draft.version)]];
    (s.draft.fields || []).forEach(function (f) {
      if (f.type === 'in.photo' || f.type === 'in.sign') return;
      [].concat(s['v_' + f.key] || []).forEach(function (v) { out.push(['f_' + f.key, v]); });
    });
    return out;
  };
  // Antwort eines Schreibwegs: Fehlertext oder ''
  var fFail = function (u, s, r) {
    var j = r.json || {};
    if (j.relogin) return 'Anmeldung abgelaufen – bitte die Karte vorhalten. Der Entwurf ist gespeichert.';
    if (j.reload && s.draft) fReload(u, s);
    return j.error || r.text || 'Das hat nicht geklappt – bitte nochmal versuchen.';
  };
  var fReload = function (u, s) {
    if (!u || !s.draft) return;
    u.fetchJSON(F_URL + 'entwurf?id=' + encodeURIComponent(s.draft.id)).then(function (r) {
      if (r && r.status === 200 && r.json && r.json.ok && s.draft) fLoad(s, r.json);
    }, function () { /* beim nächsten Speichern erneut */ });
  };
  var fSave = function (u, s, extra, files) {
    return u.upload('/terminal/formular/speichern', fFields(s).concat(extra || []), files || []).then(function (r) {
      if (r.status !== 200 || !r.json || !r.json.ok) return fFail(u, s, r);
      fLoad(s, r.json);
      s.photos = [];
      return (r.json.problems || []).join(' ');
    }, function () { return F_NET; });
  };
  var fButton = function (u, label, onClick) {
    var b = u.el('button', 't-btn tw-fbtn', label);
    b.setAttribute('type', 'button');
    b.addEventListener('click', onClick);
    u.body().appendChild(b);
    return b;
  };
  // Zeichenfläche der Unterschrift; das Gezeichnete bleibt in s.sig, auch wenn der Schritt neu gezeichnet wird
  var fSignPad = function (u, s) {
    var c = u.el('canvas', 'tw-sign');
    c.setAttribute('aria-label', 'Unterschriftsfeld');
    u.body().appendChild(c);
    c.width = Math.min(1200, Math.max(300, c.clientWidth || 600));
    c.height = Math.min(600, Math.max(150, c.clientHeight || 240));
    var g = c.getContext('2d');
    if (!g) return;
    g.fillStyle = '#fff';
    g.fillRect(0, 0, c.width, c.height);
    g.lineWidth = 3;
    g.lineCap = 'round';
    g.lineJoin = 'round';
    g.strokeStyle = '#000';
    if (s.sig && s.sig.url) {
      var img = c.ownerDocument.createElement('img');
      img.onload = function () { g.drawImage(img, 0, 0, c.width, c.height); };
      img.src = s.sig.url;
    }
    var down = false, last = null;
    var at = function (e) {
      var r = c.getBoundingClientRect();
      return [(e.clientX - r.left) * c.width / (r.width || c.width), (e.clientY - r.top) * c.height / (r.height || c.height)];
    };
    var line = function (a, b) { g.beginPath(); g.moveTo(a[0], a[1]); g.lineTo(b[0], b[1]); g.stroke(); };
    c.addEventListener('pointerdown', function (e) {
      down = true; last = at(e); line(last, [last[0] + 0.1, last[1]]); u.touch(); u.note('');
      if (c.setPointerCapture) { try { c.setPointerCapture(e.pointerId); } catch (x) { /* ohne Fangen */ } }
      e.preventDefault();
    });
    c.addEventListener('pointermove', function (e) {
      if (!down) return;
      var p = at(e); line(last, p); last = p;
      e.preventDefault();
    });
    var up = function () { if (!down) return; down = false; s.sig = { url: c.toDataURL('image/png') }; };
    c.addEventListener('pointerup', up);
    c.addEventListener('pointercancel', up);
    fButton(u, 'Feld leeren', function () { s.sig = null; u.redraw(); });
  };
  var fOptions = function (u, items, key) {
    if (!items.length) { u.note('Hier gibt es nichts zur Auswahl.'); return; }
    u.grid(items, function (it) { it.pick(); }, key);
  };
  // Anlagen eines Formulars auf dem Lageplan: wählbar ist genau, was die Liste anbietet. at = gemerkte Ebene je Schritt
  var fMay = function (options) {
    var ids = {};
    (options || []).forEach(function (o) { ids[o.id] = true; });
    return function (id) { return ids[id] === true; };
  };
  var fSite = function (u, s, options, on, pick) {
    var may = fMay(options), first = u.siteStart(may);
    if (first === null) return false; // kein Plan mit wählbarem Ziel: die Liste
    s.fAt = s.fAt || {};
    if (s.fAt[s.step] === undefined) s.fAt[s.step] = s.siteOn ? first : u.data.root;
    return u.site({ at: s.fAt[s.step], on: on, may: may, pick: pick, go: function (at) { s.fAt[s.step] = at; u.redraw(); } });
  };
  var fSiteTile = function (u, s, options) {
    var may = fMay(options);
    return u.siteTile(u.data.root, may).map(function (t) { t.pick = function () { s.fAt[s.step] = u.siteOpen(s.fAt[s.step], may); u.redraw(); }; return t; });
  };
  var fRender = {
    formular: function (u, s) {
      var e = u.data.ext || {};
      u.nextOff(true);
      if (e.needCard || !s.person) {
        u.q('Bitte Karte vorhalten oder anmelden');
        u.sub('Formulare werden immer auf eine Person ausgefüllt.');
        return;
      }
      u.q('Welches Formular?');
      var forms = (e.forms || []).slice();
      if (u.data.root) forms.sort(function (a, b) { return (b.asset ? 1 : 0) - (a.asset ? 1 : 0); });
      var open = function (url, then) {
        if (s.sending) return;
        u.touch();
        u.fetchJSON(url).then(function (r) {
          if (r && r.status === 200 && r.json && !r.json.error) then(r.json);
          else u.note((r && r.json && r.json.error) || 'Das hat nicht geklappt – bitte nochmal versuchen.');
        }, function () { u.note(F_NET); });
      };
      var items = forms.map(function (f) {
        return { id: 'n:' + f.id, label: f.name, sub: f.number, pick: function () {
          open(F_URL + 'vorlage?id=' + encodeURIComponent(f.id), function (j) {
            s.tpl = j; s.pick = null; s.tab = '';
            (j.refs || []).forEach(function (k) { if (k.kind === 'asset' && j.pick) s.pick = { kind: 'asset', id: j.pick }; });
            u.show('bezug');
          });
        } };
      });
      (e.drafts || []).forEach(function (d) {
        items.push({ id: 'd:' + d.id, label: d.name, sub: TW.formDraftSub(d), cls: 'here', pick: function () {
          open(F_URL + 'entwurf?id=' + encodeURIComponent(d.id), function (j) {
            fLoad(s, j);
            u.show(TW.formSteps(s)[1]);
          });
        } });
      });
      if (!items.length) { u.sub('Für dich gibt es hier keine Formulare.'); return; }
      fOptions(u, items, 'formular');
    },
    bezug: function (u, s) {
      var refs = (s.tpl && s.tpl.refs) || [];
      u.q((s.tpl && s.tpl.name) || 'Formular');
      if (!refs.length) { u.sub('Mit „Weiter“ beginnt das Ausfüllen.'); return; }
      var cur = refs.filter(function (k) { return k.kind === (s.tab || (s.pick && s.pick.kind)); })[0] || refs[0];
      u.sub('Wofür ist das Formular?' + (refs.some(function (k) { return k.required; }) ? '' : ' (freiwillig)'));
      if (refs.length > 1) u.tabs(refs.map(function (k) { return { id: k.kind, label: k.label }; }), cur.kind, function (id) { s.tab = id; u.redraw(); });
      var asset = cur.kind === 'asset' && (cur.options || []).length > 0;
      if (asset && fSite(u, s, cur.options, s.pick && s.pick.kind === 'asset' ? s.pick.id : '', function (id) {
        u.touch();
        s.pick = s.pick && s.pick.kind === 'asset' && s.pick.id === id ? null : { kind: 'asset', id: id }; // nochmal tippen löst, wie in der Liste
        u.redraw();
      })) {
        var got = s.pick && s.pick.kind === 'asset' ? cur.options.filter(function (o) { return o.id === s.pick.id; })[0] : null;
        if (got) u.sub('Gewählt: ' + got.label);
        return;
      }
      fOptions(u, (asset ? fSiteTile(u, s, cur.options) : []).concat((cur.options || []).map(function (o) {
        var on = !!(s.pick && s.pick.kind === cur.kind && s.pick.id === o.id);
        return { id: o.id, label: o.label, on: on, pick: function () { u.touch(); s.pick = on ? null : { kind: cur.kind, id: o.id }; u.redraw(); } };
      })), 'bezug:' + cur.kind);
    },
    pruefen: function (u, s) {
      u.q('Alles richtig?');
      var rows = [];
      (s.draft.fields || []).forEach(function (f) {
        if (f.hidden || f.type === 'in.sign') return;
        rows.push([f.label, TW.formShow(f, s['v_' + f.key]) || '–']);
      });
      var per = Math.max(2, Math.floor(((u.body().clientHeight || 240) - 8) / 34));
      var pages = Math.max(1, Math.ceil(rows.length / per));
      s.rPage = Math.min(s.rPage || 0, pages - 1);
      u.lines(rows.slice(s.rPage * per, s.rPage * per + per), 'tw-check');
      u.pager(pages, s.rPage, function (n) { s.rPage = Math.max(0, Math.min(pages - 1, n)); u.redraw(); });
      var missing = TW.formMissing(s.draft.fields, function (k) { return s['v_' + k]; });
      if (missing.length) { u.sub('Noch offen: ' + missing.join(', '), true); u.nextOff(true); }
    }
  };
  var fRenderSign = function (u, s, f) {
    u.q(f.label);
    if (f.signed && !s.resign) {
      u.sub('Die Unterschrift ist gespeichert.');
      fButton(u, 'Neu unterschreiben', function () { s.resign = true; s.sig = null; u.redraw(); });
      return;
    }
    u.sub((f.help ? f.help + ' · ' : '') + 'Hier mit dem Finger unterschreiben.');
    fSignPad(u, s);
  };
  var fRenderField = function (u, s, f) {
    var key = 'v_' + f.key;
    u.q(f.label + (f.required ? ' *' : ''));
    u.sub([f.help, f.unit ? 'Einheit: ' + f.unit : ''].filter(Boolean).join(' · '));
    if (f.type === 'in.text' || f.type === 'in.number' || f.type === 'in.date') {
      if (f.type === 'in.date' && !s[key]) { var now = new Date(); s[key] = new Date(now.getTime() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 10); }
      var inp = u.field({ key: key, label: f.label, multiline: !!f.multiline, max: 2000 });
      if (f.type === 'in.number') inp.setAttribute('inputmode', 'decimal');
      if (f.type === 'in.date') inp.setAttribute('type', 'date');
    } else if (f.type === 'in.check') {
      fOptions(u, [['1', 'Ja'], ['', 'Nein']].map(function (o) {
        return { id: o[0] || '0', label: o[1], on: (s[key] || '') === o[0], pick: function () { u.touch(); s[key] = o[0]; u.next(); } };
      }), s.step);
    } else if (f.type === 'in.choice' || f.type === 'in.ref') {
      var asset = !!f.asset && !f.multi && (f.options || []).length > 0;
      if (asset && fSite(u, s, f.options, s[key] || '', function (id) {
        u.touch();
        if (s[key] === id) { s[key] = ''; u.redraw(); return; } // nochmal tippen löst, wie in der Liste
        s[key] = id;
        u.next();
      })) return;
      fOptions(u, (asset ? fSiteTile(u, s, f.options) : []).concat((f.options || []).map(function (o) {
        var on = [].concat(s[key] || []).indexOf(o.id) >= 0;
        return { id: o.id, label: o.label, on: on, pick: function () {
          u.touch();
          if (f.multi) {
            var vals = [].concat(s[key] || []).filter(function (x) { return x !== o.id; });
            if (!on) vals.push(o.id);
            s[key] = vals;
            u.redraw();
            return;
          }
          s[key] = on ? '' : o.id;
          if (on) u.redraw(); else u.next();
        } };
      })), s.step);
    } else if (f.type === 'in.photo') {
      var have = (f.photos || []).length;
      if (have) {
        u.lines([['Gespeichert', have + ' Foto(s)']]);
        fButton(u, 'Gespeicherte Fotos entfernen', function () {
          if (s.sending) return;
          fSave(u, s, (f.photos || []).map(function (p) { return ['del_' + p.id, '1']; })).then(function (err) { u.redraw(); if (err) u.note(err); });
        });
      }
      var free = (f.maxPhotos || 1) - have;
      if (!u.camera()) u.note(F_NOCAM);
      else if (free > 0) { u.photos(free); if (have && !(s.photos || []).length) u.nextLabel('Weiter'); }
    }
  };
  TW.register('formular', {
    read: false,
    personSteps: ['formular'],
    finish: function (s) { return s.draft ? 'Abgeben' : 'Weiter'; },
    steps: function (s) { return TW.formSteps(s); },
    // andere oder keine Person: nichts von der vorigen bleibt stehen
    onPerson: function (s, u) {
      fReset(s);
      if (u) { u.data.ext = { needCard: !s.person, forms: [], drafts: [] }; if (s.person) fList(u); }
    },
    enter: {
      formular: function (s) { if (s.draft || s.tpl) { fReset(s); s.relist = true; } }
    },
    renderAny: function (u, s) {
      if (s.photoFor !== s.step) { s.photoFor = s.step; s.photos = []; s.photoNote = ''; s.sig = null; s.resign = false; }
      if (s.step === 'formular' && s.relist) { s.relist = false; fList(u); }
      if (fRender[s.step]) { fRender[s.step](u, s); return; }
      var f = fField(s);
      if (!f) return;
      if (f.type === 'in.sign') fRenderSign(u, s, f); else fRenderField(u, s, f);
    },
    checkAny: function (s) {
      if (s.step === 'bezug') {
        var need = ((s.tpl && s.tpl.refs) || []).some(function (k) { return k.required; });
        return need && !s.pick ? 'Bitte wähle den Bezug des Formulars.' : '';
      }
      var f = fField(s);
      if (f && f.type === 'in.sign' && f.required && !s.sig && (!f.signed || s.resign)) return 'Bitte unterschreiben.';
      return '';
    },
    // „Weiter“ und „Abgeben“: vorher speichern. Rückgabe null = nichts zu tun, sonst Promise mit Fehlertext oder {go: Schritt}
    commit: function (s, key, u) {
      if (key === 'bezug') {
        var fields = [['doc', s.tpl.id]];
        if (s.pick) fields.push(['ref_' + s.pick.kind, s.pick.id]);
        return u.upload('/terminal/formular/start', fields, []).then(function (r) {
          if (r.status !== 200 || !r.json || !r.json.ok) return fFail(u, s, r);
          fLoad(s, r.json);
          s.tpl = null;
          return { go: TW.formSteps(s)[1] };
        }, function () { return F_NET; });
      }
      var f = fField(s);
      if (!f) return null;
      if (f.type === 'in.sign') {
        if (!s.sig) return null;
        return u.upload('/terminal/formular/unterschrift', [['id', s.draft.id], ['version', String(s.draft.version)], ['key', f.key], ['png', s.sig.url]], []).then(function (r) {
          if (r.status !== 200 || !r.json || !r.json.ok) { fReload(u, s); return fFail(u, s, r); }
          s.draft.version = r.json.version;
          f.signed = true;
          s.sig = null;
          s.resign = false;
          return '';
        }, function () { return F_NET; });
      }
      var files = (s.photos || []).map(function (b, i) { return ['p_' + f.key, b, TW.photoName(b, i + 1)]; });
      return fSave(u, s, [], files);
    },
    onReload: function (s) { if (s.ui) fReload(s.ui, s); },
    summary: function () { return []; },
    submit: function (s) { return { url: '/terminal/formular/abgeben', fields: fFields(s), files: [], sig: s.draft.id }; }
  });

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = TW;
  } else if (typeof window !== 'undefined') {
    window.TW = TW;
    if (!window.TW_MANUAL && document.getElementById('tw-data')) TW.start(document, window);
  }
})();

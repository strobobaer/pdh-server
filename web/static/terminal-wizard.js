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
    var s = {
      step: '', infra: '', infraName: '', nav: data.root, plant: {}, once: '', onceUrl: '', sending: false, touched: false,
      person: data.person || '', loginOn: false, retry: false, pages: {}, done: false,
      // Fotos, die gerade verkleinert werden; Fingerabdrücke aller unter der jetzigen Kennung gesendeten Eingaben;
      // Hinweis zu abgelehnten Fotos (bis zur nächsten Auswahl)
      shrinking: 0, onceFps: [], photoNote: ''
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
      pos.list.forEach(function (k, i) { el.dots.appendChild(mk('li', i < pos.i ? 'done' : i === pos.i ? 'on' : '')); });
      el.dots.setAttribute('aria-label', 'Schritt ' + (pos.i + 1) + ' von ' + pos.list.length);
    };
    var syncButtons = function () {
      var pos = position();
      var last = pos.i >= pos.list.length - 1;
      var fin = typeof def.finish === 'function' ? def.finish(s) : def.finish;
      el.next.textContent = nextLabel || (s.retry && last ? 'Nochmal' : last ? (fin || 'Senden') : 'Weiter');
      el.next.disabled = !!(s.sending || loadingPlant || nextOff || blocked() || s.shrinking);
      el.back.disabled = !!(s.sending || (pos.i === 0 && !(s.step === 'wo' && s.nav !== data.root)));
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
      complete: function () { return typeof win.pdhComplete === 'function' ? win.pdhComplete.apply(win, arguments) : null; },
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
      var chk = (def.check && def.check[key]) || base.check[key];
      var err = chk ? chk(s, data) : '';
      if (err) { ui.note(err); return; }
      if (blocked()) { ui.note(T_PLANT_NOPERM); return; }
      if (pos.i >= pos.list.length - 1) { send(); return; }
      s.retry = false;
      show(pos.list[pos.i + 1], '', true);
    }
    var onBack = function () {
      if (s.sending) return;
      unlock();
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
      var sub = def.submit(s);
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
      if (now !== prev && def.onPerson) def.onPerson(s);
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

    function init() {
      loadErr = false;
      s.step = stepList()[0];
      if (data.pick) {
        s.infra = data.pick;
        s.plant = {};
        syncHead();
        // erst mit den Daten der Anlage steht fest, welcher Schritt der erste ist (z. B. Meldetexte)
        loadPlant(data.pick).then(function () { s.step = stepList()[0]; render(); }, function () { loadErr = true; render(); });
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
  var V_URL = { start: '/terminal/vorgaenge/start', warten: '/terminal/vorgaenge/warten', beenden: '/terminal/vorgaenge/beenden', ergaenzen: '/terminal/vorgaenge/ergaenzen' };
  var V_ACTS = { start: 'Starten', warten: 'Wartet', beenden: 'Fertig melden', ergaenzen: 'Ergänzen' };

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
    if (it.group === 'work') out.push({ id: 'warten', on: can }); else out.push({ id: 'start', on: can, label: it.group === 'wait' ? 'Weiter arbeiten' : 'Starten' });
    out.push({ id: 'beenden', on: !ro && it.canDone });
    out.push({ id: 'ergaenzen', on: can });
    return out;
  };

  var vorgDef = function (maintenance) {
    return {
      read: false,
      personSteps: ['vorgang', 'aktion', 'personen'],
      finish: function (s) { return V_ACTS[s && s.act] || 'Senden'; },
      steps: function (s, env) {
        var st = ['vorgang', 'aktion'];
        if (s.act === 'ergaenzen') st.push('text');
        if (s.act === 'start' || (!env.card && (s.act === 'ergaenzen' || s.act === 'beenden'))) st.push('personen');
        return st;
      },
      enter: { vorgang: function (s) { if (s.act) s.act = ''; } },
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
          else if (vorg.readOnly && vorg.why) u.note(vorg.why);
          if (tabs.length) u.tabs(tabs, s.tab, function (id) { s.tab = id; u.redraw(); });
          var items = TW.vorgItems(vorg, s.tab).map(function (it) {
            return { id: it.sel, label: it.title, sub: [it.status, it.path, it.overdue ? 'überfällig' : ''].filter(Boolean).join(' · '), on: s.sel === it.sel };
          });
          if (vorg.more && items.length) u.sub('… und ' + vorg.more + ' weitere offene Vorgänge (im PDH)');
          if (!items.length) { u.sub(maintenance ? 'Keine Wartung fällig.' : 'Keine offenen Vorgänge.'); u.nextOff(true); return; }
          u.grid(items, function (it) { s.sel = it.id; s.act = ''; u.touch(); u.next(); }, 'vorgang:' + (s.tab || ''));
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
          var rows = [['Vorgang', it.title], ['Wo', it.path || ''], ['Stand', it.status + (it.overdue ? ' – überfällig' : '')]];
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
            if (c.id === 'pdh') { u.post('/terminal/pdh', [['next', '/maintenance/tasks/' + it.id]]); return; }
            s.act = c.id;
            u.next();
          }, 'aktion');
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
        text: function (s) { return String(s.text || '').trim() ? '' : 'Bitte einen Text eingeben.'; },
        personen: function (s) {
          if (s.act === 'start') return (s.ppl || []).length ? '' : 'Bitte mindestens eine Person antippen.';
          return s.who ? '' : 'Bitte eine Person antippen.';
        }
      },
      summary: function (s, data) {
        var it = TW.vorgFind(data && data.vorg, s.sel);
        return [['Vorgang', it ? it.title : ''], ['Aktion', V_ACTS[s.act] || '']];
      },
      submit: function (s) {
        var p = String(s.sel || '').split(':');
        var f = [['type', p[0] || ''], ['id', p.slice(1).join(':')]];
        if (s.act === 'start') (s.ppl || []).forEach(function (id) { f.push(['people', id]); });
        else if (s.act === 'ergaenzen' || s.act === 'beenden') { if (!s.person && s.who) f.push(['who', s.who]); }
        if (s.act === 'ergaenzen') f.push(['text', String(s.text || '').trim()]);
        return { url: V_URL[s.act], fields: f, files: [], sig: s.act + '|' + s.sel + '|' + (s.ppl || []).join(',') + '|' + (s.who || '') + '|' + (s.act === 'ergaenzen' ? s.text : '') };
      },
      // „Fertig melden“ antwortet mit dem Token für den Abschluss-Assistenten des PDH (Störung, Ticket, Wartung)
      after: function (rep, u, s) {
        var b = rep.raw;
        if (!b || !b.token) return false;
        if (!u.hasComplete()) { u.note('Der Abschluss-Assistent fehlt – bitte im PDH abschließen.'); return true; }
        u.hold(true); // solange der Abschluss-Assistent offen ist, kehrt das Terminal nicht zur Startseite zurück
        u.complete(b.type, b.id, function () { u.hold(false); u.go(u.data.home); }, { token: b.token, who: b.who, pre: b.pre || [], onCancel: function () { u.hold(false); } });
        return true;
      }
    };
  };
  TW.register('vorgaenge', vorgDef(false));
  TW.register('wartung', vorgDef(true));

  if (typeof module !== 'undefined' && module.exports) {
    module.exports = TW;
  } else if (typeof window !== 'undefined') {
    window.TW = TW;
    if (!window.TW_MANUAL && document.getElementById('tw-data')) TW.start(document, window);
  }
})();

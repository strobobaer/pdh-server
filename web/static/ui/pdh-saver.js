// Bildschirmschoner im Rahmen (Weg 1): Leerlauf zählen, alle PDH-Fenster desselben Browsers über den Kanal
// BroadcastChannel('pdh-saver') abstimmen, beim Ablauf abmelden oder – mit nicht gespeicherter Arbeit – sperren.
// Werte nur aus pdh-boot (saver: {on, idle, wake, lock, jump}). Steht in beiden Rahmen im Kopf (ui-head, direkt nach
// pdh-boot und htmx) vor allen übrigen Skripten, weil es die Hülle um EventSource anlegt (window.__pdhStreams) –
// auch Seiten-Skripte mitten im Inhalt öffnen Ströme –, damit beim Anspringen alle Live-Verbindungen zugehen.
// Beim Laden gibt es noch kein <body>: document.body erst beim Anspringen.
// Nachrichten im Kanal: {t:'aktiv', id, at} | {t:'frage', id, q} | {t:'antwort', q, id, dirty} | {t:'start', gesperrt} |
// {t:'ende', grund} | {t:'weg', id} (Fenster geschlossen) | {t:'lokal', gesperrt} (PDH nicht erreichbar, lokal gesperrt). Nie ein Cookie, nie Anmeldedaten: Entsperren geschieht
// allein in der Ebene (/schoner?ebene=1); von ihr kommen nur die drei Werte entsperrt, andere, verwerfen.
(function () {
  'use strict';

  // Feld weicht vom geladenen Stand ab. Nicht gezählt: gesperrte Felder, Knöpfe, Suchfelder, alles mit
  // data-saver-ignore und Filter – aber nur ausdrückliche: Feld mit hx-get, Formular oder Bereich mit role="search",
  // Formular mit dem Attribut method="get" bzw. hx-get und ohne schreibendes hx-post/put/patch/delete. Ein Formular
  // ohne method zählt als Arbeit (form.method meldet dort im Browser „get“ – deshalb nur das Attribut lesen).
  // Auswahlfelder mit data-initial vergleichen damit.
  function saverFieldDirty(el) {
    if (!el || el.disabled) {
      return false;
    }
    var type = String(el.type || '').toLowerCase();
    if (/^(search|submit|button|reset|image)$/.test(type)) {
      return false;
    }
    if ((el.dataset && el.dataset.saverIgnore !== undefined) || (el.closest && el.closest('[data-saver-ignore], [role="search"]'))) {
      return false;
    }
    var attr = function (node, name) { return node && node.getAttribute ? node.getAttribute(name) : null; };
    if (attr(el, 'hx-get') !== null) {
      return false;
    }
    // Erst den Wert vergleichen: die Prüfung der Knöpfe des Formulars nur für geänderte Felder.
    if (!saverValueChanged(el, type)) {
      return false;
    }
    var form = el.form;
    if (form) {
      if (String(attr(form, 'role') || '').toLowerCase() === 'search') {
        return false;
      }
      var writeAttr = function (node) {
        return attr(node, 'hx-post') !== null || attr(node, 'hx-put') !== null || attr(node, 'hx-patch') !== null || attr(node, 'hx-delete') !== null;
      };
      var writes = writeAttr(form);
      // Absendeknöpfe (auch per form=-Attribut, beides in form.elements): schreibendes hx-Attribut oder formmethod="post"
      var els = form.elements || [];
      for (var b = 0; !writes && b < els.length; b++) {
        var k = els[b], kt = String((k && k.type) || '').toLowerCase();
        if (k && (k.tagName === 'BUTTON' || kt === 'submit' || kt === 'image') &&
            (writeAttr(k) || String(attr(k, 'formmethod') || '').toLowerCase() === 'post')) {
          writes = true;
        }
      }
      var method = String(attr(form, 'method') || '').toLowerCase();
      if (!writes && (method === 'get' || attr(form, 'hx-get') !== null)) {
        return false;
      }
    }
    return true;
  }

  function saverValueChanged(el, type) {
    if (type === 'checkbox' || type === 'radio') {
      return !!el.checked !== !!el.defaultChecked;
    }
    if (el.dataset && el.dataset.initial !== undefined) {
      return String(el.value == null ? '' : el.value) !== String(el.dataset.initial);
    }
    if (type === 'hidden') {
      return false;
    }
    if (el.options && /^select/.test(type)) {
      var opts = el.options, preset = false, i;
      for (i = 0; i < opts.length; i++) {
        if (opts[i].defaultSelected) { preset = true; }
      }
      for (i = 0; i < opts.length; i++) {
        if (preset ? !!opts[i].selected !== !!opts[i].defaultSelected : (opts[i].selected && (i > 0 || type === 'select-multiple'))) {
          return true;
        }
      }
      return false;
    }
    return String(el.value == null ? '' : el.value) !== String(el.defaultValue == null ? '' : el.defaultValue);
  }

  // answers: [{id, dirty}] – die eigene Antwort und die der anderen Fenster. Ein „nicht gespeichert“ sperrt sofort.
  // Abmelden erst nach den vollen 2 s und nur, wenn jedes erwartete Fenster (expectIds: zuletzt gehört) und jedes
  // Fenster mit hinterlegter ungespeicherter Arbeit (dirtyIds, auch schlafende und abgestürzte) „gespeichert“
  // gemeldet hat; sonst sperren (im Zweifel sperren). '' = noch warten.
  function saverDecide(answers, waitedMs, expectIds, dirtyIds) {
    var list = answers || [], clean = {}, i;
    for (i = 0; i < list.length; i++) {
      if (!list[i] || list[i].dirty !== false) { return 'sperren'; }
      if (typeof list[i].id === 'string') { clean[list[i].id] = true; }
    }
    if (!(waitedMs >= 2000)) {
      return '';
    }
    var need = (expectIds || []).concat(dirtyIds || []);
    for (i = 0; i < need.length; i++) {
      if (!Object.prototype.hasOwnProperty.call(clean, need[i])) { return 'sperren'; }
    }
    return 'abmelden';
  }

  // Die kleinste Kennung führt.
  function saverLeader(ids, me) {
    var list = ids || [];
    for (var i = 0; i < list.length; i++) {
      if (String(list[i]) < String(me)) { return false; }
    }
    return true;
  }

  window.pdhDirtyChecks = window.pdhDirtyChecks || [];
  // Schreibende Anfragen von htmx (alles außer GET), die noch laufen, zählen als nicht gespeichert.
  var writing = [];
  document.addEventListener('htmx:beforeSend', function (ev) {
    var d = ev.detail || {}, verb = d.requestConfig && d.requestConfig.verb;
    if (d.xhr && verb && String(verb).toLowerCase() !== 'get') { writing.push(d.xhr); }
  }, true);
  window.pdhDirtyChecks.push(function () {
    writing = writing.filter(function (x) { return x.readyState > 0 && x.readyState < 4; });
    return writing.length > 0;
  });
  // Nicht gespeicherte Arbeit in diesem Fenster: Schritte im Menüband (pdh-edit.js), geänderte Formularfelder –
  // auch in offenen Assistenten und Bearbeiten-Fenstern –, eigene Prüfungen der Seiten (pdhDirtyChecks).
  // Jeder Fehler zählt als „ja“: eine Sperre schadet weniger als verlorene Eingaben.
  // Eingebettete Rahmen derselben Herkunft zählen mit (Leitstand im neuen Rahmen); in fremde sieht das PDH nicht.
  function windowDirty(win, doc, depth) {
    if (win.pdhEdit && typeof win.pdhEdit.dirty === 'function' && win.pdhEdit.dirty()) {
      return true;
    }
    var fields = doc.querySelectorAll('input, select, textarea');
    for (var i = 0; i < fields.length; i++) {
      if (saverFieldDirty(fields[i])) { return true; }
    }
    var checks = win.pdhDirtyChecks || [];
    for (var j = 0; j < checks.length; j++) {
      if (typeof checks[j] === 'function' && checks[j]()) { return true; }
    }
    var frames = depth < 4 ? doc.querySelectorAll('iframe') : [];
    for (var k = 0; k < frames.length; k++) {
      var inner = null;
      try { inner = frames[k].contentDocument; } catch (e) { inner = null; }
      if (inner && windowDirty(frames[k].contentWindow, inner, depth + 1)) { return true; }
    }
    return false;
  }
  window.pdhSaverDirty = function () {
    try {
      return windowDirty(window, document, 0);
    } catch (e) {
      return true;
    }
  };

  var boot = window.PDH_BOOT || {};
  var cfg = boot.saver || {};
  var embedded = window.top !== window;
  var LOGIN_KEY = 'pdh-saver-anmeldung';
  var channel = null;
  try { channel = typeof BroadcastChannel === 'function' ? new BroadcastChannel('pdh-saver') : null; } catch (e) { channel = null; }
  function send(msg) {
    if (channel) {
      try { channel.postMessage(msg); } catch (e) { /* Kanal zu */ }
    }
  }

  // Neue Anmeldung in diesem Tab (login.gohtml merkt sich das Absenden): alle gesperrten Fenster verwerfen ihre
  // Eingaben – auch wenn auf dieser Seite selbst kein Schoner läuft. Nur auf einer Seite mit angemeldeter Person:
  // Enter ohne echte Anmeldung (leeres Feld, danach eine Seite ohne Anmeldung) verwirft nichts.
  if (!embedded) {
    try {
      var sent = Number(window.sessionStorage.getItem(LOGIN_KEY));
      if (sent) {
        window.sessionStorage.removeItem(LOGIN_KEY);
        if (boot.userKey && Date.now() - sent < 120000) { send({ t: 'ende', grund: 'anmeldung' }); }
      }
    } catch (e) { /* kein sessionStorage */ }
  }

  // Rücksprung vor dem Schoner (cfg.jump, Ziel boot.idleTarget). Grundsatz: Er zögert den Schoner nie hinaus. Die
  // Ruhezeit läuft über den Seitenwechsel weiter; ist sie beim Laden schon um, kommt der Schoner sofort. Der Vermerk
  // steht nur in diesem Tab: {at: letzte Bedienung, since: geschrieben, user, idle/wake/lock: Werte des Schoners,
  // used: am Ziel schon bedient}. Er bleibt bis zur ersten echten Bedienung am Ziel (auch wenn sich die Seite selbst
  // neu lädt) und gilt nicht für eine andere Person oder nach einer neuen Anmeldung (auch login.gohtml löscht ihn).
  // Am Leitstand läuft sonst kein Schoner. Nach einem Sprung dorthin läuft er mit den Werten aus dem Vermerk, und der
  // Vermerk bleibt (used), solange der Leitstand offen ist.
  var JUMP_KEY = 'pdh-saver-sprung', USED_MAX_MS = 600000, JUMP_REST_MS = 30000;
  var onBoard = window.location.pathname === '/leitstand';
  function putJump(at, used) {
    try {
      window.sessionStorage.setItem(JUMP_KEY, JSON.stringify({ at: at, since: Date.now(), user: boot.userKey || '',
        idle: cfg.idle, wake: cfg.wake, lock: cfg.lock, used: used === true }));
      return window.sessionStorage.getItem(JUMP_KEY) !== null;
    } catch (e) { return false; }
  }
  function dropJump() {
    try { window.sessionStorage.removeItem(JUMP_KEY); } catch (e) { /* kein sessionStorage */ }
  }
  function takeJump() {
    try {
      var raw = window.sessionStorage.getItem(JUMP_KEY), now = Date.now();
      var j = raw ? JSON.parse(raw) : null;
      if (!j || sent || !boot.userKey || j.user !== boot.userKey || !(j.at > 0) || !(j.idle > 0) ||
          (j.used && !(onBoard && now - j.since < USED_MAX_MS))) {
        dropJump();
        return null;
      }
      if (j.at > now) { j.at = 1; } // Uhr zurückgestellt: im Zweifel abgelaufen
      return j;
    } catch (e) { return null; }
  }
  var jumped = embedded ? null : takeJump();
  if (jumped && onBoard && cfg.on !== true) {
    cfg = boot.saver = { on: true, idle: jumped.idle, wake: jumped.wake, lock: jumped.lock };
  }
  // Gesprungen und noch nicht bedient: nur eine echte Eingabe zählt, kein Vollbild, Video oder Fokus eines Rahmens.
  var fresh = !!jumped && !jumped.used;

  var idleMs = Number(cfg.idle) * 1000;
  if (cfg.on !== true || embedded || !(idleMs > 0)) {
    // Eingebettet zählt das oberste Fenster. Sonst läuft hier kein Schoner: pdhSaverActive bleibt ungesetzt, damit
    // der Auto-Logout von pdh-app.js an bleibt (pdhSaverOn).
    if (embedded) { window.pdhSaverActive = function () { return false; }; }
    if (!embedded) { dropJump(); }
    return;
  }

  // Hülle um EventSource: jede Live-Verbindung landet in window.__pdhStreams und geht beim Anspringen zu.
  var streams = window.__pdhStreams = window.__pdhStreams || [];
  var NativeES = window.EventSource;
  if (typeof NativeES === 'function' && !NativeES.pdhWrapped) {
    var Wrapped = function (url, opts) {
      var es = new NativeES(url, opts);
      for (var i = streams.length - 1; i >= 0; i--) {
        if (streams[i].readyState === 2) { streams.splice(i, 1); }
      }
      streams.push(es);
      return es;
    };
    Wrapped.prototype = NativeES.prototype;
    Wrapped.CONNECTING = 0;
    Wrapped.OPEN = 1;
    Wrapped.CLOSED = 2;
    Wrapped.pdhWrapped = true;
    window.EventSource = Wrapped;
  }

  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var rnd = function () {
    var a = new Uint32Array(2);
    window.crypto.getRandomValues(a);
    return a[0].toString(36) + a[1].toString(36);
  };
  var myId = rnd();
  var lastActive = jumped ? jumped.at : Date.now(), lastSent = 0, retryAt = 0, failDelay = 0, frageSeen = 0;
  var peers = {};
  var PEER_MS = 70000; // Fenster im Hintergrund melden sich gedrosselt höchstens einmal je Minute
  var deciding = false, myQ = '', answers = [];
  // Start gescheitert (Netz, 5xx, Frist): Zahl in Folge und Zeit des ersten Fehlers. Drei in Folge oder 60 s → die
  // Ebene lokal (ohne Server), weiter versuchen. localLock: lokale Ebene liegt; localGesperrt: Entscheidung dazu.
  var failN = 0, failFirst = 0, tryFirst = 0, tryGesperrt = true, localLock = false, localGesperrt = true, localMono = null, lockSeq = 0;
  // starting: Eine Startanfrage dieses Fensters läuft – es läuft nie mehr als eine.
  var starting = false;
  var FETCH_MS = 15000;
  var active = false, pendingShow = false, layer = null, frame = null, inerted = [], hidden = [], reopen = [], focusBack = null, liveLost = false, titleBack = '';
  var dragging = false, printing = false, leaving = false, swallow = false, stopped = false;

  // Ungespeicherte Arbeit hinterlegt jedes Fenster dauerhaft im gemeinsamen Speicher des Browsers (ein Schlüssel je
  // Fenster, Wert = letzte Bestätigung). Ein schlafendes, gedrosseltes oder abgestürztes Fenster antwortet nicht –
  // sein Eintrag sorgt trotzdem für „sperren“. Weg ist er, sobald das Fenster gespeichert bzw. verworfen hat oder
  // geschlossen wird (pagehide); nach DIRTY_MAX_MS ohne Bestätigung (länger als eine Anmeldung gilt) verfällt er.
  var DIRTY_KEY = 'pdh-saver-dirty:', DIRTY_MAX_MS = 24 * 3600000, DIRTY_RENEW_MS = 60000;
  var dirtyNoted = 0, dirtyCheckedAt = 0;
  function store() {
    try { return window.localStorage || null; } catch (e) { return null; }
  }
  function noteDirty(dirty, now) {
    var s = store();
    if (!s) {
      return;
    }
    try {
      if (dirty && (!dirtyNoted || now - dirtyNoted >= DIRTY_RENEW_MS)) {
        s.setItem(DIRTY_KEY + myId, String(now));
        dirtyNoted = now;
      } else if (!dirty && dirtyNoted) {
        s.removeItem(DIRTY_KEY + myId);
        dirtyNoted = 0;
      }
    } catch (e) { /* Speicher voll oder gesperrt */ }
  }
  // Eigenen Stand prüfen und hinterlegen; liefert ihn zurück.
  function checkDirty(now) {
    var d = window.pdhSaverDirty();
    dirtyCheckedAt = now;
    noteDirty(d, now);
    return d;
  }
  function dirtyIds(now) {
    var s = store(), ids = [];
    if (!s) {
      return ids;
    }
    try {
      for (var i = s.length - 1; i >= 0; i--) {
        var k = s.key(i);
        if (k && k.indexOf(DIRTY_KEY) === 0) {
          var at = Number(s.getItem(k));
          if (!(at > 0) || now - at > DIRTY_MAX_MS) {
            s.removeItem(k);
          } else {
            ids.push(k.slice(DIRTY_KEY.length));
          }
        }
      }
    } catch (e) { /* Speicher gesperrt */ }
    return ids;
  }

  function livePeers(now) {
    var ids = [];
    for (var k in peers) {
      if (Object.prototype.hasOwnProperty.call(peers, k)) {
        if (now - peers[k] < PEER_MS) { ids.push(k); } else { delete peers[k]; }
      }
    }
    return ids;
  }

  function beat(now) {
    lastSent = now;
    send({ t: 'aktiv', id: myId, at: lastActive });
  }

  function markActive() {
    if (active) {
      return;
    }
    var now = Date.now();
    lastActive = now;
    // höchstens alle 5 s – während ein Fenster gerade fragt, sofort (die Bedienung bricht den Start ab)
    if (now - lastSent >= 5000 || now - frageSeen < 10000) { beat(now); }
  }

  // Rücksprung fällig: nur ohne nicht gespeicherte Arbeit, nicht am Ziel, mit Abstand vor Ablauf der Wartezeit und
  // solange kein Fenster über den Schoner entscheidet. lastActive kennt auch die Bedienung der anderen Fenster.
  var jumpMs = Number(cfg.jump) * 1000, jumpTried = 0, going = false;
  function jumpOk(now) {
    return !active && !stopped && !pendingShow && !deciding && !starting && now - frageSeen >= 10000 &&
      now - lastActive >= jumpMs && now - lastActive < idleMs - JUMP_REST_MS;
  }
  function jumpDue(now) {
    return jumpMs > 0 && !going && !!boot.idleTarget && window.location.pathname !== boot.idleTarget &&
      now - jumpTried >= 60000 && jumpOk(now) && !dirtyNoted && !checkDirty(now);
  }
  // Erst fragen, ob das PDH antwortet und die Anmeldung noch gilt – sonst bliebe statt des Schoners eine Fehlerseite.
  function jump(now) {
    var since = lastActive;
    jumpTried = now;
    sessionCheck().then(function (c) {
      var t = Date.now();
      if (c.s !== 'ok' || lastActive !== since || !jumpOk(t) || checkDirty(t) || !putJump(lastActive)) {
        return;
      }
      going = true;
      window.location.assign(boot.idleTarget);
    });
  }
  // Laufenden Sprung abbrechen (Bedienung oder Schoner). Ist die neue Seite schon unterwegs, zählt sie vom Vermerk weiter.
  function stopJump() {
    going = false;
    for (var i = 0; i < streams.length; i++) {
      if (streams[i].readyState !== 2 && !streams[i].pdhSelfRenew) { liveLost = true; }
    }
    try { window.stop(); } catch (e) { /* ohne stop() */ }
    // Bleibt die Seite offen, ist der Vermerk erledigt (gesperrt: erst mit dem Entsperren bzw. Verwerfen).
    window.setTimeout(function () { if (!going && !fresh && !active) { dropJump(); } }, 3000);
  }
  function liveNote() {
    if (liveLost && typeof window.setGlobalStatus === 'function') {
      window.setGlobalStatus('warn', T('Live-Anzeige nach Neuladen wieder aktiv'), 0, T('Live-Anzeige nach Neuladen wieder aktiv'));
    }
    liveLost = false;
  }

  // Zählt diese Eingabe als Bedienung? Nach einem Sprung nur eine echte: kein „blur“ (Fokus wandert in einen Rahmen),
  // und der Zeiger muss sich bewegen – unter einem ruhenden meldet der Browser beim Laden selbst eine Bewegung.
  var fx = -1, fy = -1, fdoc = null;
  function counts(ev) {
    if (!fresh) {
      return true;
    }
    if (ev.type === 'blur' || ev.type === 'focusin') {
      return false;
    }
    if (ev.type === 'pointermove' || ev.type === 'mousemove') {
      var d = (ev.target && ev.target.ownerDocument) || document;
      if (d !== fdoc) {
        fdoc = d;
        fx = ev.clientX;
        fy = ev.clientY;
        return false;
      }
      return Math.abs(ev.clientX - fx) > 10 || Math.abs(ev.clientY - fy) > 10;
    }
    return true;
  }
  // Bedienung durch die Person.
  function used(ev) {
    if (!counts(ev)) {
      return;
    }
    markActive();
    if (active) {
      return;
    }
    if (fresh) {
      fresh = false;
      if (onBoard) { putJump(lastActive, true); } else { dropJump(); }
    }
    if (going) { // der Sprung läuft: hier bleiben, nichts Getipptes verlieren
      putJump(lastActive);
      stopJump();
      liveNote();
    }
  }

  // Video, Vollbild, Ziehen und Druck halten den Schoner auf wie eine Bedienung.
  function busyHere() {
    if (dragging || printing) {
      return true;
    }
    if (fresh || (jumped && onBoard)) {
      return false; // nach einem Rücksprung hält eine Anzeige allein den Schoner nicht auf
    }
    if (document.fullscreenElement) {
      return true;
    }
    var media = document.querySelectorAll('video, audio');
    for (var i = 0; i < media.length; i++) {
      if (!media[i].paused && !media[i].ended) { return true; }
    }
    return false;
  }

  // Bedienung im PDH – nur echte Eingaben der Person (isTrusted): Zeiger über 10 px, Tippen, Taste, Mausrad,
  // Eingabe; Fokus in einem eingebetteten Dienst (das PDH sieht dort keine Eingaben). Kein Bildlauf: Chat, Bau-
  // Protokoll und wachsender Live-Inhalt rollen selbst; Bildlauf durch Menschen kommt mit Rad, Taste oder Zeiger.
  // Eine Eingabe in ein Feld hinterlegt den Stand sofort (danach kann das Fenster einschlafen).
  var px = -1, py = -1;
  var onInput = function (ev) {
    if (!ev || ev.isTrusted !== true) {
      return;
    }
    used(ev);
    if ((ev.type === 'input' || ev.type === 'change') && saverFieldDirty(ev.target)) { noteDirty(true, Date.now()); }
  };
  ['pointerdown', 'keydown', 'wheel', 'touchstart', 'touchmove', 'input', 'change'].forEach(function (t) {
    window.addEventListener(t, onInput, { capture: true, passive: true });
  });
  // Eigener Editor-Rahmen (pdh-signature.js): dessen Eingaben erreichen dieses Fenster nicht von selbst.
  // field = das Feld, in das der Rahmen schreibt (für „ungespeichert“).
  window.pdhSaverInput = function (ev, field) {
    onInput(ev);
    if (ev && ev.isTrusted === true && field && saverFieldDirty(field)) { noteDirty(true, Date.now()); }
  };
  window.addEventListener('pointermove', function (ev) {
    if (ev.isTrusted !== true) {
      return;
    }
    if (px < 0 || Math.abs(ev.clientX - px) > 10 || Math.abs(ev.clientY - py) > 10) {
      px = ev.clientX;
      py = ev.clientY;
      used(ev);
    }
  }, { capture: true, passive: true });
  document.addEventListener('focusin', function (ev) {
    if (ev.isTrusted === true && ev.target && ev.target.tagName === 'IFRAME') { used(ev); }
  }, true);
  window.addEventListener('blur', function (ev) {
    if (!ev || ev.isTrusted !== true) {
      return;
    }
    window.setTimeout(function () {
      var a = document.activeElement;
      if (a && a.tagName === 'IFRAME' && a !== frame) { used(ev); }
    }, 0);
  });
  var onDrag = function (on) {
    return function (ev) {
      if (ev.isTrusted === true) {
        dragging = on;
        used(ev);
      }
    };
  };
  document.addEventListener('dragstart', onDrag(true), true);
  document.addEventListener('dragend', onDrag(false), true);
  document.addEventListener('drop', onDrag(false), true);
  window.addEventListener('beforeprint', function () { printing = true; markActive(); });
  window.addEventListener('afterprint', function () { printing = false; markActive(); });

  // Nach dem Entsperren zählt erst eine neue Eingabe: Wiederholungen der Taste, Loslassen und Klick der Eingabe,
  // mit der entsperrt wurde, werden verschluckt, bis eine Taste neu gedrückt oder der Zeiger neu angesetzt wird.
  var swallowEv = function (ev) {
    if (!swallow || ev.isTrusted !== true) {
      return; // Klicks aus Skripten (el.click()) laufen durch
    }
    if ((ev.type === 'keydown' && !ev.repeat) || ev.type === 'pointerdown') {
      swallow = false;
      return;
    }
    ev.preventDefault();
    ev.stopImmediatePropagation();
  };
  ['keydown', 'keyup', 'keypress', 'pointerup', 'mouseup', 'touchend', 'click', 'pointerdown'].forEach(function (t) {
    window.addEventListener(t, swallowEv, true);
  });

  // Seite verwerfen: Nachfragen „Seite verlassen?“ anderer Skripte bleiben aus – die Eingaben sind ohnehin verloren.
  // In der Einfangphase: Am Fenster selbst laufen solche Zuhörer vor allen ohne capture (auch vor Seiten-Skripten,
  // die früher geladen wurden).
  window.addEventListener('beforeunload', function (ev) {
    if (leaving) { ev.stopImmediatePropagation(); }
  }, true);
  function discard(to) {
    leaving = true;
    dropJump();
    window.onbeforeunload = null;
    window.location.replace(to);
  }

  // „close“ der vom Schoner geschlossenen modalen Fenster erreicht die Seite nicht (siehe show).
  window.addEventListener('close', function (ev) {
    if (reopen.indexOf(ev.target) >= 0) { ev.stopImmediatePropagation(); }
  }, true);

  // Abfragen von htmx ruhen, solange der Schoner läuft (auch die Probe von pdh-app.js; deren Statusleiste soll
  // die abgebrochene Abfrage nicht als „lädt“ zeigen).
  document.addEventListener('htmx:beforeRequest', function (ev) {
    if (active) {
      ev.preventDefault();
      ev.stopPropagation();
    }
  }, true);

  // local: Ebene ohne Server (PDH nicht erreichbar) – kein Rahmen, nur der Hinweis; lösen nur über einen
  // gelungenen Start (dann die Ebene des Servers) bzw. 401, nie durch Tasten. Liegt sie schon, wechselt ein
  // Start ohne local auf die Ebene des Servers.
  function show(gesperrt, local) {
    if (active) {
      if (localLock && !local) { serverLayer(gesperrt); }
      return;
    }
    if (!document.body) {
      // Seite lädt noch (start kam beim Neuladen): verwerfen geht sofort, die Ebene erst mit dem <body>.
      if (!gesperrt && !local) {
        discard('/schoner');
      } else if (!pendingShow) {
        pendingShow = true;
        document.addEventListener('DOMContentLoaded', function () {
          pendingShow = false;
          show(true, local);
        });
      }
      return;
    }
    active = true;
    if (going) { stopJump(); }
    // Ein Element im Vollbild läge über der Ebene.
    if (document.fullscreenElement && document.exitFullscreen) {
      try { Promise.resolve(document.exitFullscreen()).then(null, function () { /* schon beendet */ }); } catch (e) { /* ohne Vollbild */ }
    }
    lockSeq++; // jede Sperre hat ihre Nummer: verspätete Prüfungen früherer Sperren lösen nichts
    if (!starting) {
      // Läuft noch eine Startanfrage dieses Fensters, bleibt `deciding` bis zu ihrem Ende (sonst startet der Fristpfad
      // der lokalen Ebene sofort einen zweiten Start).
      deciding = false;
      myQ = '';
    }
    for (var i = 0; i < streams.length; i++) {
      var es = streams[i];
      if (es.readyState !== 2) {
        if (!es.pdhSelfRenew) { liveLost = true; }
        es.close();
      }
    }
    document.dispatchEvent(new CustomEvent('pdh:saver', { detail: { t: 'start' } }));
    focusBack = document.activeElement;
    // Fenstertitel und Druck verraten die Seite darunter nicht (pdh.css: html.pdh-saver-on druckt nichts).
    titleBack = document.title;
    document.title = T('Bildschirmschoner');
    try { document.documentElement.classList.add('pdh-saver-on'); } catch (e) { /* ohne classList */ }
    var kids = document.body ? document.body.children : [];
    inerted = [];
    for (var k = 0; k < kids.length; k++) {
      if (!kids[k].inert) {
        kids[k].inert = true;
        inerted.push(kids[k]);
      }
    }
    // Modale Fenster liegen in der obersten Ebene und machen alles andere – auch die Ebene des Schoners – inert:
    // schließen und nach dem Entsperren wieder öffnen. Ihr Ereignis „close“ bekommt die Seite nicht zu sehen
    // (sonst setzt manche Seite ihr Formular zurück); die Eingaben bleiben im Fenster stehen. Popover nur
    // ausblenden.
    hidden = [];
    reopen = [];
    var tops = document.querySelectorAll('dialog[open], [popover]');
    for (var h = 0; h < tops.length; h++) {
      var el = tops[h], modal = false, pop = false;
      try { modal = el.matches(':modal'); pop = el.matches(':popover-open'); } catch (e) { modal = el.tagName === 'DIALOG' && el.open; }
      if (modal) {
        reopen.push(el);
        el.close();
      } else if (pop) {
        hidden.push([el, el.style.visibility]);
        el.style.visibility = 'hidden';
      }
    }
    if (local) {
      localLock = true;
      localGesperrt = gesperrt;
      localMono = mono(); // Beginn der lokalen Sperre auf der gleichmäßigen Uhr (nie Date.now: die Systemuhr kann springen)
      layer = document.createElement('div');
      layer.className = 'pdh-saver-layer pdh-saver-local';
      layer.tabIndex = -1;
      if (layer.setAttribute) { layer.setAttribute('role', 'alert'); }
      var msg = document.createElement('p');
      msg.textContent = T('PDH nicht erreichbar – gesperrt');
      layer.appendChild(msg);
      document.body.appendChild(layer);
      try { layer.focus(); } catch (e) { /* ohne Fokus */ }
      return;
    }
    frameLayer(gesperrt);
  }

  function frameLayer(gesperrt) {
    layer = document.createElement('div');
    layer.className = 'pdh-saver-layer';
    frame = document.createElement('iframe');
    frame.title = T('Bildschirmschoner');
    frame.src = '/schoner?ebene=1';
    layer.appendChild(frame);
    document.body.appendChild(layer);
    try { frame.focus(); } catch (e) { /* Fokus folgt beim Laden */ }
    if (!gesperrt) {
      window.setTimeout(function () { discard('/schoner'); }, 0);
    }
  }

  // Lokale Ebene → Ebene des Servers (Start gelungen bzw. 401): Seite bleibt inert, Titel und Druck wie gehabt.
  function serverLayer(gesperrt) {
    lockSeq++; // jeder Wechsel der Ebene ist eine neue Sperrnummer: Prüfungen der lokalen Ebene lösen diese nie
    localLock = false;
    resetFails();
    if (layer && layer.parentNode) { layer.parentNode.removeChild(layer); }
    frameLayer(gesperrt);
  }

  function unlock(tellOthers) {
    if (!active) {
      return;
    }
    if (layer && layer.parentNode) { layer.parentNode.removeChild(layer); }
    layer = null;
    frame = null;
    localLock = false;
    lockSeq++;
    for (var i = 0; i < inerted.length; i++) { inerted[i].inert = false; }
    inerted = [];
    for (var h = 0; h < hidden.length; h++) { hidden[h][0].style.visibility = hidden[h][1]; }
    hidden = [];
    for (var r = 0; r < reopen.length; r++) {
      if (document.contains(reopen[r]) && !reopen[r].open) {
        try { reopen[r].showModal(); } catch (e) { /* Fenster nicht mehr zu öffnen */ }
      }
    }
    reopen = [];
    document.title = titleBack;
    try { document.documentElement.classList.remove('pdh-saver-on'); } catch (e) { /* ohne classList */ }
    active = false;
    swallow = true;
    lastActive = Date.now();
    fresh = false;
    if (onBoard && jumped) { putJump(lastActive, true); } else { dropJump(); }
    lastSent = 0;
    if (focusBack && focusBack.focus && document.contains(focusBack)) {
      try { focusBack.focus({ preventScroll: true }); } catch (e) { /* Feld nicht mehr fokussierbar */ }
    }
    focusBack = null;
    if (tellOthers) { send({ t: 'ende', grund: 'entsperrt' }); }
    beat(Date.now());
    document.dispatchEvent(new CustomEvent('pdh:saver', { detail: { t: 'ende' } }));
    liveNote();
  }

  // Nur die eigene Ebene (gleiche Herkunft, genau dieser Rahmen) und nur die drei bekannten Werte.
  window.addEventListener('message', function (ev) {
    if (!frame || ev.source !== frame.contentWindow) {
      return;
    }
    if (ev.origin !== location.origin) {
      return;
    }
    var kind = ev.data && typeof ev.data === 'object' ? ev.data.pdhSaver : '';
    if (kind === 'entsperrt') {
      unlock(true);
    } else if (kind === 'andere' || kind === 'verwerfen') {
      discard('/login');
    }
  });

  // Anfrage mit Frist (15 s) bis zum Ende des Körpers: Bleibt die Antwort aus – auch nach den Kopfzeilen –, wird sie
  // abgebrochen und gilt als gescheitert; ein hängender Server hält den Schoner nicht auf. Liefert
  // {status, ok, redirected, data}; data ist der gelesene JSON-Körper (nur mit body und Status 200, sonst null;
  // unlesbar: null). Ohne body endet die Frist mit den Kopfzeilen.
  function timedFetch(url, opts, body) {
    var ctl = null;
    try { ctl = typeof AbortController === 'function' ? new AbortController() : null; } catch (e) { ctl = null; }
    if (ctl) { opts.signal = ctl.signal; }
    return new Promise(function (resolve, reject) {
      var done = false;
      var t = window.setTimeout(function () {
        if (done) {
          return;
        }
        done = true;
        if (ctl) {
          try { ctl.abort(); } catch (e) { /* schon zu */ }
        }
        reject(new Error('Frist'));
      }, FETCH_MS);
      var end = function (ok, v) {
        if (done) {
          return;
        }
        done = true;
        window.clearTimeout(t);
        if (ok) { resolve(v); } else { reject(v); }
      };
      try {
        fetch(url, opts).then(function (r) {
          var res = { status: r.status, ok: r.ok, redirected: !!r.redirected, data: null };
          if (!body || r.status !== 200) {
            end(true, res);
            return;
          }
          Promise.resolve().then(function () { return r.json(); })
            .then(function (d) { res.data = d === undefined ? null : d; end(true, res); }, function () { end(true, res); });
        }, function (e) { end(false, e); });
      } catch (e) { end(false, e); }
    });
  }

  function resetFails() {
    failN = 0;
    failFirst = 0;
    tryFirst = 0;
  }

  // Gescheitert (Netz weg, 5xx, Frist): erneut nach 5 s, dann steigend bis 60 s. Drei Fehler in Folge oder 60 s
  // seit dem ersten → im Zweifel sperren: die Ebene lokal auflegen (alle Fenster), weiter versuchen. Hat die Person
  // seit dem Beginn der Entscheidung etwas getan (since), sperrt nichts – die Eingabe bricht ab.
  function fail(gesperrt, since) {
    var now = Date.now();
    deciding = false;
    myQ = '';
    failDelay = failDelay ? Math.min(failDelay * 2, 60000) : 5000;
    retryAt = now + failDelay;
    if (localLock || active) {
      return;
    }
    if (since === undefined || lastActive !== since) {
      resetFails();
      return;
    }
    failN++;
    if (!failFirst) { failFirst = now; }
    if (failN >= 3 || now - failFirst >= 60000) {
      goLocal(gesperrt);
    }
  }

  function goLocal(gesperrt) {
    send({ t: 'lokal', gesperrt: gesperrt });
    show(gesperrt, true);
  }

  function start(gesperrt, since) {
    var failed = function () { starting = false; fail(gesperrt, since); };
    starting = true;
    if (!tryFirst) { tryFirst = Date.now(); }
    tryGesperrt = gesperrt;
    timedFetch('/schoner/start', {
      method: 'POST', credentials: 'same-origin', cache: 'no-store', pdhQuiet: true,
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ gesperrt: gesperrt })
    }, true).then(function (r) {
      starting = false;
      deciding = false; // in jedem Ausgang: auch wenn show() nichts mehr tut (schon aktiv)
      myQ = '';
      if (r.status === 200) {
        failDelay = 0;
        resetFails();
        // Der Server behält eine schon bestehende Sperre (zweites Fenster war schneller) und sagt das: dann sperren,
        // auch wenn hier „abmelden“ entschieden war. Unlesbare Antwort: die eigene Entscheidung.
        var g = gesperrt || !!(r.data && r.data.gesperrt === true);
        send({ t: 'start', gesperrt: g });
        show(g);
      } else if (r.status === 401) {
        failDelay = 0;
        resetFails();
        // Schon abgemeldet (anderes Fenster oder Ablauf): nur die Ebene, nichts verwerfen. Das Cookie gilt für alle
        // Fenster des Browsers – auch die anderen bekommen die Ebene (ein Fenster auf der lokalen Ebene wechselt).
        send({ t: 'start', gesperrt: true });
        show(true);
      } else if (r.status === 403 || r.status === 409) {
        // Kein Schoner für diese Anmeldung (403) oder inzwischen ausgeschaltet (409): Der Auto-Logout von
        // pdh-app.js ist auf dieser Seite aus – deshalb hier wie er nach seiner Wartezeit abmelden.
        stopped = true;
        if (localLock) { giveUp(); }
        mayJump = r.status === 409; // 403 (Kurz-, Override-, Geräte-, Terminalsitzung): immer abmelden
        legacyLogout();
      } else {
        failed();
      }
    }, failed);
  }

  // Die lokale Ebene hört auf, Starts zu versuchen (403/409): Ausweg „Neu anmelden“ (über /logout zur Anmeldung) und die
  // Führung geben wir ab – ein anderes Fenster kann den Server weiter fragen und die Ebene des Servers zeigen.
  function giveUp() {
    send({ t: 'weg', id: myId });
    if (!layer || !layer.appendChild) {
      return;
    }
    var msg = document.createElement('p');
    msg.textContent = T('Für diese Anmeldung ist kein Bildschirmschoner möglich. Bitte neu anmelden.');
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'btn btn-primary';
    btn.textContent = T('Neu anmelden');
    btn.addEventListener('click', function () {
      leaving = true;
      window.onbeforeunload = null;
      window.location.assign('/logout');
    });
    layer.appendChild(msg);
    layer.appendChild(btn);
    try { btn.focus(); } catch (e) { /* ohne Fokus */ }
  }

  // Rücksprung nach Leerlauf (pdh-boot idleTarget, wie in pdh-app.js): Ziel oder ''. Nur wenn der Schoner inzwischen
  // ausgeschaltet ist (409), nie für Anmeldungen ohne Schoner (403) und nie aus der lokalen Sperre heraus –
  // dort führt der Weg weiter über die Abmeldung, sonst läge die Seite danach offen.
  var mayJump = false;
  function jumpTarget() {
    return mayJump && boot.idleTarget && Number(boot.idleJumpMinutes) > 0 && !boot.isOverride && !localLock && !active ? String(boot.idleTarget) : '';
  }

  // Ersatz für den Auto-Logout (pdh-boot idleMinutes), wenn der Schoner nicht starten darf: nach der Wartezeit ohne
  // Bedienung in einem PDH-Fenster abmelden oder, wenn ein Rücksprung gilt (jumpTarget), angemeldet dorthin springen.
  // Beides nicht, solange Werkzeuge der Administratoren offen sind.
  function legacyLogout() {
    var target = jumpTarget();
    var mins = Number(target ? boot.idleJumpMinutes : boot.idleMinutes);
    if (!(mins > 0) || boot.isSystemUser) {
      return;
    }
    var left = mins * 60000 - (Date.now() - lastActive);
    if (left > 0) {
      window.setTimeout(legacyLogout, Math.min(left, 60000));
      return;
    }
    if (target && location.pathname === target.split(/[?#]/)[0]) { // schon dort: von vorn warten
      lastActive = Date.now();
      window.setTimeout(legacyLogout, 60000);
      return;
    }
    adminToolsBusy().then(function (busy) {
      if (busy) {
        lastActive = Date.now();
        window.setTimeout(legacyLogout, 60000);
        return;
      }
      window.location.assign(target || '/logout'); // wie der bisherige Auto-Logout
    });
  }

  function mono() {
    var p = window.performance;
    return p && typeof p.now === 'function' ? p.now() : Date.now();
  }

  // Leise Probe der Sitzung: ohne Anmeldung leitet authMiddleware zur Anmeldeseite um (fetch folgt). Die Antwort
  // nennt den Schlüssel der angemeldeten Person (wie userKey in pdh-boot): s = 'ok' nur für dieselbe Person,
  // 'andere' für eine andere, sonst 'nein' (keine Sitzung, Fehler, Antwort ohne Person). fresh: die Sitzung wurde
  // in Serverzeit nach dem Beginn der lokalen Sperre ausgestellt – nur dann ist neu angemeldet bzw. entsperrt worden
  // und nicht bloß die alte Sitzung noch gültig. Der Sperrbeginn in Serverzeit ist die Serverzeit der Antwort minus
  // die gleichmäßige Zeit zwischen Sperrbeginn und dem Absenden der Probe (nie die Systemuhr des Geräts, nie die
  // Ankunft der Antwort: eine verspätete Antwort macht eine alte Sitzung nicht frisch). Streng größer, ohne Zuschlag:
  // die gleiche Sekunde zählt als nicht frisch – dann entsperrt die Person noch einmal.
  function sessionCheck() {
    var sentMono = mono();
    return timedFetch('/api/admin-tools/active', { cache: 'no-store', credentials: 'same-origin', pdhQuiet: true }, true)
      .then(function (r) {
        if (r.status !== 200 || r.redirected) {
          return { s: 'nein', fresh: false };
        }
        var d = r.data || {};
        var who = typeof d.user === 'string' ? d.user : '';
        if (!who || !boot.userKey) {
          return { s: 'nein', fresh: false };
        }
        var since = Number(d.since), serverNow = Number(d.now);
        var fresh = since > 0 && serverNow > 0 && localMono !== null &&
          since > Math.floor((serverNow - (sentMono - localMono)) / 1000);
        return { s: who === boot.userKey ? 'ok' : 'andere', fresh: fresh };
      }).then(null, function () { return { s: 'nein', fresh: false }; });
  }

  function adminToolsBusy() {
    if (!boot.isAdmin) {
      return Promise.resolve(false);
    }
    return timedFetch('/api/admin-tools/active', { cache: 'no-store', credentials: 'same-origin', pdhQuiet: true }, true)
      .then(function (r) { return !!(r.data && r.data.active); }, function () { return false; });
  }

  function decide() {
    deciding = true;
    if (going) { stopJump(); }
    var since = lastActive;
    adminToolsBusy().then(function (busy) {
      if (!deciding) {
        return;
      }
      if (busy) {
        deciding = false;
        markActive();
        return;
      }
      if (lastActive !== since || active) {
        deciding = false;
        return;
      }
      myQ = rnd();
      // Die 2 s Wartezeit mit gleichmäßiger Uhr (eine zurückgestellte Systemuhr verlängert sie sonst).
      var t0 = mono(), q = myQ;
      answers = [{ id: myId, dirty: checkDirty(Date.now()) }];
      send({ t: 'frage', id: myId, q: q });
      var wait = function () {
        if (!deciding || myQ !== q) {
          return;
        }
        if (lastActive !== since) {
          deciding = false;
          myQ = '';
          return;
        }
        var now = Date.now();
        var d = saverDecide(answers, mono() - t0, livePeers(now).concat([myId]), dirtyIds(now));
        if (!d) {
          window.setTimeout(wait, 100);
          return;
        }
        start(d === 'sperren', since);
      };
      wait();
    });
  }

  function tick() {
    var now = Date.now();
    if (localLock) {
      // Lokale Ebene: weiter melden (Anführer bleibt bekannt) und im Abstand 5–60 s erneut starten – nur das
      // Fenster mit der kleinsten Kennung; fällt es aus, nach einer Minute das nächste.
      if (!stopped && now - lastSent >= 5000) { beat(now); }
      if (!stopped && !deciding && !starting && now >= retryAt && saverLeader(livePeers(now), myId)) {
        deciding = true;
        start(localGesperrt);
      }
      return;
    }
    if (active || stopped || pendingShow) {
      return;
    }
    if (busyHere()) { markActive(); }
    if (now - lastSent >= 5000) { beat(now); }
    if (now - dirtyCheckedAt >= 5000) { checkDirty(now); }
    if (now - lastActive < idleMs) {
      resetFails(); // Bedienung: die Fehler in Folge zählen neu
    }
    // Vermerk auf dem Stand halten: auch die Bedienung anderer Fenster zählt, falls sich die Seite neu lädt.
    if (fresh || going) { putJump(lastActive); } else if (jumped && onBoard) { putJump(lastActive, true); }
    if (jumpDue(now)) {
      jump(now);
      return;
    }
    // Eigener Auslöser der 60-s-Grenze: auch eine hängende Folgeanfrage hält die lokale Ebene nicht länger auf.
    if (tryFirst && now - tryFirst >= 60000 && (deciding || failN > 0)) {
      goLocal(tryGesperrt);
      return;
    }
    if (deciding || starting || now < retryAt || now - lastActive < idleMs || now - frageSeen < 10000) {
      return;
    }
    // Fällt der Anführer aus (geschlossen, eingefroren), entscheidet nach einer Minute ein anderes Fenster.
    if (!saverLeader(livePeers(now), myId) && now - lastActive < idleMs + PEER_MS) {
      return;
    }
    decide();
  }

  if (channel) {
    channel.onmessage = function (ev) {
      var m = ev.data || {}, now = Date.now();
      if (m.t === 'aktiv' && typeof m.id === 'string') {
        peers[m.id] = now;
        var at = Number(m.at);
        if (!active && at > lastActive) { lastActive = Math.min(at, now); }
      } else if (m.t === 'weg' && typeof m.id === 'string') {
        delete peers[m.id];
      } else if (m.t === 'frage' && typeof m.id === 'string') {
        peers[m.id] = now;
        frageSeen = now;
        if (deciding && myQ && m.id < myId) {
          deciding = false; // ein Fenster mit kleinerer Kennung entscheidet
          myQ = '';
        }
        beat(now); // ein eben geladenes Fenster kennt die letzte Bedienung hier vielleicht noch nicht
        send({ t: 'antwort', q: m.q, id: myId, dirty: checkDirty(now) });
      } else if (m.t === 'antwort') {
        if (deciding && myQ && m.q === myQ) {
          answers.push({ id: typeof m.id === 'string' ? m.id : '', dirty: m.dirty === false ? false : true });
        }
      } else if (m.t === 'start') {
        show(m.gesperrt !== false);
      } else if (m.t === 'lokal') {
        show(m.gesperrt !== false, true); // ein anderes Fenster erreicht das PDH nicht: auch hier lokal sperren
      } else if (m.t === 'ende') {
        if (active && m.grund === 'entsperrt') {
          // Nur mit gültiger Sitzung derselben Person (die Sperre hat sie zurückgezogen, erst das Entsperren gibt
          // eine neue). Hat sich eine andere Person angemeldet, gehört die Seite nicht mehr ihr: verwerfen.
          var seq = lockSeq;
          sessionCheck().then(function (c) {
            if (!active || seq !== lockSeq) {
              return;
            }
            if (c.s === 'ok') {
              // Auf der lokalen Ebene (Start gescheitert, Sitzung evtl. nicht zurückgezogen) zählt nur eine nach dem
              // Sperrbeginn ausgestellte Sitzung.
              if (!localLock || c.fresh) { unlock(false); }
            } else if (c.s === 'andere') {
              discard('/login');
            }
          });
        } else if (active && m.grund === 'anmeldung') {
          discard('/login');
        } else if (!active) {
          lastActive = now;
          if (fresh) { putJump(now); }
        }
      }
    };
  }
  window.addEventListener('pagehide', function () {
    send({ t: 'weg', id: myId });
    noteDirty(false, Date.now()); // Fenster zu bzw. Seite verlassen: der Eintrag geht mit
  });
  window.addEventListener('pageshow', function (ev) {
    if (ev.persisted) {
      going = false;
      dropJump();
      if (!active) { lastActive = Date.now(); } // zurückgeblättert: wie eine neu geladene Seite
      beat(Date.now());
      checkDirty(Date.now()); // aus dem Zwischenspeicher zurück: Eingaben wieder hinterlegen
    }
  });
  beat(Date.now());
  window.setInterval(tick, 1000);
  // Erst jetzt, voll gestartet: pdh-app.js schaltet daran den alten Auto-Logout ab (pdhSaverOn).
  window.pdhSaverActive = function () { return active || deciding || Date.now() - frageSeen < 10000; };
  // Liegt die Sperre jetzt? (Seiten mit eigenen Verbindungen, die nicht hinter der Sperre laufen dürfen, z. B. HMI)
  window.pdhSaverLocked = function () { return active; };
})();

/* Terminal zum Linux-Host (host_terminal.go): xterm.js im Browser, Datenstrom über /services/terminal/ws.
   Texte kommen aus data-Attributen der Seite, Farben aus den Gestaltungswerten (tokens.css).
   Die Karte „Zusatzdienste und Updates“ übergibt nur eine Kennung (Dienst und Schritt; localStorage
   pdh.hostterm.cmd beim Öffnen, danach BroadcastChannel pdh-hostterm). Den Befehlstext holt diese Seite selbst
   vom Server (/services/terminal/cmd), zeigt ihn an und setzt ihn erst auf „Befehl einsetzen“ ein – nie mit der
   Eingabetaste, nie von selbst; die Person prüft ihn und drückt selbst. */
(function () {
  'use strict';
  var root = document.getElementById('ht');
  if (!root) return;
  var openBtn = document.getElementById('ht-open');
  var closeBtn = document.getElementById('ht-close');
  var pwForm = document.getElementById('ht-pw');
  var pwIn = document.getElementById('ht-pw-in');
  var pwErr = document.getElementById('ht-pw-err');
  var status = document.getElementById('ht-status');
  var box = document.getElementById('ht-term');
  var enc = new TextEncoder();
  var ws = null, term = null, fit = null, busy = false;
  var CHUNK = 16384; // unter der Grenze des Servers (64 KiB je Nachricht)

  function txt(k) { return root.getAttribute('data-t-' + k) || ''; }
  function say(s) { status.textContent = s || ''; }

  // Befehl vom Server: Steuerzeichen entfernen (kein verstecktes Enter, keine Escape-Folgen), eine Zeile
  function clean(s) { return String(s || '').replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/g, ' ').trim().slice(0, 4000); }
  // Kennung aus der Karte pr\u00fcfen: Dienst-Schl\u00fcssel und Schrittnummer, sonst nichts
  function ref(svc, step) {
    if (typeof svc !== 'string' || !/^[A-Za-z0-9._:-]{1,128}$/.test(svc)) return null;
    if (typeof step !== 'number' || step !== Math.floor(step) || step < 0 || step > 50) return null;
    return { svc: svc, step: step };
  }
  var cmdBox = document.getElementById('ht-cmd');
  var cmdText = document.getElementById('ht-cmd-text');
  var cmdUse = document.getElementById('ht-cmd-use');
  var cmdDrop = document.getElementById('ht-cmd-drop');
  var pending = '';
  function showCmd(c) {
    pending = c;
    cmdText.textContent = c;
    cmdBox.hidden = !c;
  }
  // Befehlstext immer vom Server (pr\u00fcft Recht und Stand der Karte), nie aus dem anderen Tab
  function loadCmd(k) {
    if (!k) return;
    fetch('/services/terminal/cmd?svc=' + encodeURIComponent(k.svc) + '&step=' + k.step, { credentials: 'same-origin' })
      .then(function (r) { return r.ok ? r.json() : null; })
      .then(function (j) {
        var c = j && typeof j.cmd === 'string' ? clean(j.cmd) : '';
        if (!c) { say(txt('cmdgone')); return; }
        showCmd(c);
      })
      .catch(function () { say(txt('cmdgone')); });
  }
  // Beim \u00d6ffnen aus der Karte liegt die Kennung h\u00f6chstens 60 s in localStorage (pdh.hostterm.cmd) und wird einmal gelesen.
  var startRef = null;
  try {
    var raw = localStorage.getItem('pdh.hostterm.cmd');
    localStorage.removeItem('pdh.hostterm.cmd');
    var j = raw ? JSON.parse(raw) : null;
    if (j && typeof j.at === 'number' && Math.abs(Date.now() - j.at) < 60000) startRef = ref(j.svc, j.step);
  } catch (e) { startRef = null; }

  function cssVar(n) { return getComputedStyle(document.documentElement).getPropertyValue(n).trim(); }
  function theme() {
    return {
      background: cssVar('--bg2'), foreground: cssVar('--text'),
      cursor: cssVar('--accent'), cursorAccent: cssVar('--bg2'),
      selectionBackground: cssVar('--accent'), selectionForeground: cssVar('--on-accent'),
      red: cssVar('--err'), green: cssVar('--ok'), yellow: cssVar('--warn'), blue: cssVar('--info'),
      brightRed: cssVar('--err'), brightGreen: cssVar('--ok'), brightYellow: cssVar('--warn'), brightBlue: cssVar('--info')
    };
  }
  function fontSize() { var n = parseInt(cssVar('--fs-md'), 10); return n > 0 ? n : 14; }

  function send(bytes) {
    if (!ws || ws.readyState !== 1) return;
    for (var i = 0; i < bytes.length; i += CHUNK) ws.send(bytes.subarray(i, i + CHUNK));
  }

  function ensureTerm() {
    if (term) return;
    if (typeof Terminal === 'undefined' || typeof FitAddon === 'undefined') { say(txt('failed')); return; }
    term = new Terminal({
      cursorBlink: true, fontFamily: 'ui-monospace, Consolas, "DejaVu Sans Mono", monospace', fontSize: fontSize(), theme: theme(), scrollback: 5000,
      // Verweise aus der Shell (OSC 8): nur http/https, ohne Verbindung zu dieser Seite; nie javascript: o. Ä.
      linkHandler: {
        allowNonHttpProtocols: false,
        activate: function (e, uri) {
          var u;
          try { u = new URL(uri); } catch (x) { return; }
          if (u.protocol !== 'http:' && u.protocol !== 'https:') return;
          var w = window.open(u.href, '_blank', 'noopener,noreferrer');
          if (w) w.opener = null;
        }
      }
    });
    fit = new FitAddon.FitAddon();
    term.loadAddon(fit);
    box.hidden = false;
    term.open(box);
    fit.fit();
    term.onData(function (d) { send(enc.encode(d)); });
    term.onBinary(function (d) {
      var b = new Uint8Array(d.length);
      for (var i = 0; i < d.length; i++) b[i] = d.charCodeAt(i) & 255;
      send(b);
    });
    term.onResize(function (s) {
      if (ws && ws.readyState === 1) ws.send(JSON.stringify({ type: 'resize', cols: s.cols, rows: s.rows }));
    });
    window.addEventListener('resize', function () { if (fit && !box.hidden) fit.fit(); });
    // Hell/Dunkel oder Stil gewechselt: Farben neu
    new MutationObserver(function () { if (term) term.options.theme = theme(); })
      .observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'data-style', 'data-theme', 'style'] });
  }

  // Lebenszeichen für die Karte (pdh-svu.js): solange verbunden, alle 5 s die Uhrzeit in localStorage.
  var beatTimer = null;
  function beat() {
    var on = !!(ws && ws.readyState === 1);
    try {
      if (on) localStorage.setItem('pdh.hostterm.live', String(Date.now()));
      else localStorage.removeItem('pdh.hostterm.live');
    } catch (e) { /* ohne Ablage öffnet die Karte jedes Mal einen neuen Tab */ }
    if (on && !beatTimer) beatTimer = setInterval(beat, 5000);
    if (!on && beatTimer) { clearInterval(beatTimer); beatTimer = null; }
  }

  function setOpen(on) {
    openBtn.hidden = on;
    closeBtn.hidden = !on;
  }

  function connect(ticket) {
    ensureTerm();
    if (!term) return;
    term.reset();
    fit.fit();
    var proto = location.protocol === 'https:' ? 'wss://' : 'ws://';
    var url = proto + location.host + '/services/terminal/ws?ticket=' + encodeURIComponent(ticket) +
      '&cols=' + term.cols + '&rows=' + term.rows;
    say(txt('connecting'));
    ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';
    ws.onopen = function () {
      setOpen(true);
      beat();
      say(txt('connected'));
      term.focus();
    };
    ws.onmessage = function (ev) {
      if (typeof ev.data === 'string') return;
      term.write(new Uint8Array(ev.data));
    };
    ws.onclose = function (ev) {
      ws = null;
      setOpen(false);
      beat();
      say(ev.reason || (ev.code === 1000 ? txt('ended') : txt('lost')));
    };
  }

  function open(password) {
    if (busy || root.getAttribute('data-blocked') === '1') return;
    busy = true;
    pwErr.textContent = '';
    var body = new FormData();
    if (password) body.append('reauth_password', password);
    fetch('/services/terminal/open', { method: 'POST', body: body, credentials: 'same-origin', headers: { 'X-PDH-Hostterm': '1' } })
      .then(function (r) { return r.json().catch(function () { return { error: 'failed' }; }); })
      .then(function (j) {
        busy = false;
        if (j && j.ticket) {
          pwForm.hidden = true;
          pwIn.value = '';
          connect(j.ticket);
          return;
        }
        if (j && (j.error === 'need_password' || j.error === 'wrong_password')) {
          pwForm.hidden = false;
          if (j.error === 'wrong_password') pwErr.textContent = j.text || '';
          pwIn.focus();
          return;
        }
        say((j && j.text) || txt('failed'));
      })
      .catch(function () { busy = false; say(txt('failed')); });
  }

  openBtn.addEventListener('click', function () { open(''); });
  closeBtn.addEventListener('click', function () { if (ws) ws.close(1000); });
  pwForm.addEventListener('submit', function (e) {
    e.preventDefault();
    var p = pwIn.value;
    pwIn.value = '';
    open(p);
  });
  window.addEventListener('beforeunload', function () { if (ws) ws.close(1000); });

  // „Befehl einsetzen“: nur in ein verbundenes Terminal, als Einfügen (paste), nie mit Enter
  cmdUse.addEventListener('click', function () {
    if (!pending) return;
    if (!ws || ws.readyState !== 1 || !term) { say(txt('cmdopen')); return; }
    term.paste(pending);
    showCmd('');
    say(txt('prefill'));
    term.focus();
  });
  cmdDrop.addEventListener('click', function () { showCmd(''); });

  // Weitere Kennungen aus der Karte (anderer Tab desselben PDH): nur, solange ein Terminal verbunden ist.
  // Die Karte wartet auf die Bestätigung; ohne offenes Terminal öffnet sie diese Seite neu.
  if (typeof BroadcastChannel === 'function') {
    var bc = new BroadcastChannel('pdh-hostterm');
    bc.onmessage = function (ev) {
      var m = ev.data;
      if (!m || m.type !== 'cmd' || typeof m.id !== 'string' || !ws || ws.readyState !== 1) return;
      var k = ref(m.svc, m.step);
      if (!k) return;
      bc.postMessage({ type: 'ack', id: m.id });
      loadCmd(k);
    };
  }

  // Aus der Karte gekommen: Befehl anzeigen; geöffnet wird erst auf Knopfdruck (mit Kennwort)
  if (startRef) loadCmd(startRef);
})();

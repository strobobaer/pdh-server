/* Terminal zum Linux-Host (host_terminal.go): xterm.js im Browser, Datenstrom über /services/terminal/ws.
   Texte kommen aus data-Attributen der Seite, Farben aus den Gestaltungswerten (tokens.css).
   Ein Befehl aus der Karte „Zusatzdienste und Updates“ (localStorage pdh.hostterm.cmd beim Öffnen, danach
   BroadcastChannel pdh-hostterm) wird nur eingesetzt,
   nie mit der Eingabetaste abgeschickt – die Person prüft ihn und drückt selbst. */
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

  // Befehl aus der Karte: Steuerzeichen entfernen (kein verstecktes Enter, keine Escape-Folgen), eine Zeile
  function clean(s) { return String(s || '').replace(/[\u0000-\u001f\u007f-\u009f\u2028\u2029]/g, ' ').trim().slice(0, 4000); }
  // Beim \u00d6ffnen aus der Karte liegt er h\u00f6chstens 60 s in localStorage (pdh.hostterm.cmd) und wird einmal gelesen.
  var prefill = '';
  try {
    var raw = localStorage.getItem('pdh.hostterm.cmd');
    localStorage.removeItem('pdh.hostterm.cmd');
    var j = raw ? JSON.parse(raw) : null;
    if (j && typeof j.cmd === 'string' && typeof j.at === 'number' && Math.abs(Date.now() - j.at) < 60000) prefill = clean(j.cmd);
  } catch (e) { prefill = ''; }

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
    term = new Terminal({ cursorBlink: true, fontFamily: 'ui-monospace, Consolas, "DejaVu Sans Mono", monospace', fontSize: fontSize(), theme: theme(), scrollback: 5000 });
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
      if (prefill) {
        send(enc.encode(prefill));
        prefill = '';
        say(txt('prefill'));
      }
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

  // Weitere Befehle aus der Karte (anderer Tab desselben PDH): nur in ein verbundenes Terminal, nie mit Enter.
  // Die Karte wartet auf die Bestätigung; ohne offenes Terminal öffnet sie diese Seite neu.
  if (typeof BroadcastChannel === 'function') {
    var bc = new BroadcastChannel('pdh-hostterm');
    bc.onmessage = function (ev) {
      var m = ev.data;
      if (!m || m.type !== 'cmd' || typeof m.id !== 'string' || !ws || ws.readyState !== 1) return;
      var c = clean(m.cmd);
      if (!c) return;
      bc.postMessage({ type: 'ack', id: m.id });
      send(enc.encode(c));
      say(txt('prefill'));
      term.focus();
    };
  }

  // Aus der Karte gekommen: gleich öffnen (die Bestätigung fragt nötigenfalls nach dem Kennwort)
  if (prefill && root.getAttribute('data-blocked') !== '1') open('');
})();

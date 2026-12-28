// Bildschirmschoner (Seite /schoner): Folienschau über den gemeinsamen Player (pdh-slides.js), Aufwecken und
// Sperrdialog. Zustand nur aus pdh-boot {locked, lockName, lockLeft, pass, layer, wake, pc, card, t}; die Seite liest
// weder Cookies noch den Ausweis. Das Kennwort steht nur im Feld und in der einen Anfrage an /schoner/entsperren –
// nie im Speicher, in der Konsole, in der Adresse oder in einer Nachricht an die Elternseite; das Feld wird nach
// jedem Versuch geleert. Nachrichten an die Elternseite (nur als Ebene, /schoner?ebene=1) gehen ausschließlich an
// die eigene Herkunft: {pdhSaver:'entsperrt'} | {pdhSaver:'andere'} | {pdhSaver:'verwerfen'}. Eingehende
// Nachrichten nimmt die Seite nicht an. Zeichnen nur über textContent.
(function () {
  'use strict';

  // Bildschirm wach halten nur über https, mit gültigem Ausweis und nicht auf Akku ohne Ladung
  // (battery = navigator.getBattery(); null = unbekannt bzw. Netzteil).
  function wakeAllowed(proto, battery, hasPass) {
    if (proto !== 'https:' || hasPass !== true) {
      return false;
    }
    return !(battery && battery.charging === false);
  }

  // Aufwecken: state = {phase: 'schau'|'wach'|'dialog', since: Zeit des Aufweckens, held: ''|'zeiger'|'taste:<key>'};
  // ev = {type, key, repeat, dx, dy} (dx/dy: Weg einer Bewegung seit ihrem Anfang). Rückgabe {state, swallow}.
  // In der Schau weckt die erste Eingabe nur (Taste ohne Wiederholung, Berührung, Klick, Mausrad, Bewegung über
  // 10 px) und wird verschluckt, alles andere wird nur verschluckt. Danach zählen Klicks und Enter/Leertaste 400 ms
  // lang nicht; der weckende Finger bzw. die weckende Taste löst auch beim Loslassen nichts aus.
  function swallowWake(state, ev, now) {
    var st = state || {};
    var s = { phase: st.phase || 'schau', since: Number(st.since) || 0, held: typeof st.held === 'string' ? st.held : '' };
    var t = String(ev && ev.type || ''), key = String(ev && ev.key || ''), rep = !!(ev && ev.repeat);
    var acts = ['pointerdown', 'pointerup', 'mousedown', 'mouseup', 'touchstart', 'touchend', 'click', 'dblclick', 'auxclick', 'contextmenu'];
    var isAct = acts.indexOf(t) >= 0;
    if (s.phase === 'schau') {
      var wake = false, held = '';
      if (t === 'keydown') {
        if (!rep) {
          wake = true;
          held = 'taste:' + key;
        }
      } else if (t === 'pointerdown' || t === 'mousedown' || t === 'touchstart') {
        wake = true;
        held = 'zeiger';
      } else if (t === 'click' || t === 'wheel') {
        wake = true;
      } else if (t === 'pointermove' || t === 'mousemove' || t === 'touchmove') {
        var dx = Number(ev.dx) || 0, dy = Number(ev.dy) || 0;
        wake = dx * dx + dy * dy > 100;
      }
      if (wake) {
        s = { phase: 'wach', since: now, held: held };
      }
      return { state: s, swallow: true };
    }
    if (s.held === 'zeiger') {
      if (t === 'pointerdown') {
        s.held = ''; // neue Berührung
      } else if (t === 'click' || t === 'contextmenu') {
        s.held = '';
        return { state: s, swallow: true };
      } else if (isAct) {
        return { state: s, swallow: true };
      }
    } else if (s.held.indexOf('taste:') === 0) {
      var hk = s.held.slice(6);
      if (t === 'keydown' && rep) {
        return { state: s, swallow: true };
      }
      if ((t === 'keypress' || t === 'keyup') && key === hk) {
        if (t === 'keyup') {
          s.held = '';
        }
        return { state: s, swallow: true };
      }
      if (t === 'keydown') {
        s.held = ''; // neue Taste: die weckende ist losgelassen
      }
    }
    var early = now - s.since < 400;
    var confirmKey = (t === 'keydown' || t === 'keypress' || t === 'keyup') && (key === 'Enter' || key === ' ' || key === 'Spacebar');
    return { state: s, swallow: early && (isAct || confirmKey) };
  }

  // Restdauer der Sperrfrist in ms: leftSec kommt vom Server (beim Laden der Seite), gezählt wird mit einer monotonen
  // Uhr (performance.now) ab startMono – die Uhrzeit des Geräts spielt keine Rolle (K1). Unsinn: keine Frist (0).
  function lockLeftMs(leftSec, startMono, nowMono) {
    var left = Number(leftSec);
    if (!isFinite(left) || left <= 0) {
      return 0;
    }
    var gone = Math.max(0, Number(nowMono) - Number(startMono)) || 0;
    return Math.max(0, left * 1000 - gone);
  }

  // Antwort von /schoner/entsperren → {kind: 'ok'|'verwerfen'|'anmeldung'|'warten'|'fehler', msg, wait}.
  // Texte kommen aus der Antwort (keine eigenen je Grund); fallback nur, wenn sie keinen hat.
  function unlockAction(status, body, retryAfter, fallback) {
    var b = body && typeof body === 'object' ? body : {};
    var msg = typeof b.msg === 'string' && b.msg ? b.msg : fallback;
    if (status === 200) {
      return b.ok === true ? { kind: 'ok' } : { kind: 'fehler', msg: fallback };
    }
    if (status === 409) {
      return b.verwerfen === true ? { kind: 'verwerfen' } : { kind: 'anmeldung', msg: msg };
    }
    if (status === 429) {
      var w = Number(retryAfter);
      w = isFinite(w) && w > 0 ? Math.ceil(w) : 30;
      return { kind: 'warten', msg: msg, wait: Math.min(w, 3600) };
    }
    if (status === 401 || status === 500) {
      if (b.code === true) return { kind: 'fehler', msg: msg, code: true }; // Konto mit Zwei-Faktor
      return { kind: 'fehler', msg: msg };
    }
    return { kind: 'fehler', msg: fallback };
  }

  // Bremse gegen eine Neulade-Schleife: höchstens 3 Neuladungen in 10 Minuten. rec = gespeicherter Zähler
  // {n, t} (nur Anzahl und Zeit, nie ein Geheimnis). Rückgabe {allow, next}.
  function reloadStep(rec, now) {
    var n = rec && typeof rec.n === 'number' && isFinite(rec.n) && rec.n >= 0 ? rec.n : -1;
    var t0 = rec && typeof rec.t === 'number' && isFinite(rec.t) ? rec.t : NaN;
    if (n < 0 || isNaN(t0) || t0 > now || now - t0 >= 600000) {
      n = 0;
      t0 = now;
    }
    if (n >= 3) {
      return { allow: false, next: { n: n, t: t0 } };
    }
    return { allow: true, next: { n: n + 1, t: t0 } };
  }

  var boot = window.PDH_BOOT || {};
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var $ = function (id) { return document.getElementById(id); };
  var RELOAD_KEY = 'pdh-schoner-neu';
  var layer = boot.layer === true && window.parent !== window;
  var hasPass = boot.pass === true;
  var isPC = boot.pc === true; // im Windows-Programm (/schoner?pc=1)
  var locked = boot.locked === true;
  var stage = $('g-stage'), idle = $('sv-idle'), statusEl = $('sv-status');
  var player = null, maintSeen = false, retryTimer = null, lockTimer = null, reloadTimer = null, gone = false;

  function post(kind) { if (layer) window.parent.postMessage({ pdhSaver: kind }, location.origin); }

  function setStatus(text) {
    statusEl.textContent = text || '';
    statusEl.hidden = !text;
  }
  function showIdle() { stage.hidden = true; idle.hidden = false; }
  function showStage() { idle.hidden = true; stage.hidden = false; }

  // Uhr und Datum der Ruheansicht
  var clockEl = $('sv-clock'), dateEl = $('sv-date');
  function tickClock() {
    var d = new Date(), loc = window.PDH_LOCALE || 'de-DE';
    try {
      clockEl.textContent = d.toLocaleTimeString(loc, { hour: '2-digit', minute: '2-digit' });
      dateEl.textContent = d.toLocaleDateString(loc, { weekday: 'long', day: 'numeric', month: 'long' });
    } catch (e) {
      clockEl.textContent = d.toTimeString().slice(0, 5);
    }
  }
  tickClock();
  setInterval(tickClock, 1000);

  // Neu laden mit Bremse (K3). Ohne Zugriff auf den Zähler: höchstens alle 5 Minuten.
  function guardedReload() {
    if (gone) return;
    var step = null;
    try {
      step = reloadStep(JSON.parse(window.sessionStorage.getItem(RELOAD_KEY) || 'null'), Date.now());
      window.sessionStorage.setItem(RELOAD_KEY, JSON.stringify(step.next));
    } catch (e) {
      step = null;
    }
    if (step && step.allow) {
      location.reload();
      return;
    }
    showIdle();
    clearTimeout(reloadTimer);
    reloadTimer = setTimeout(step ? guardedReload : function () { location.reload(); }, 300000);
  }
  function reloadOK() {
    try { window.sessionStorage.removeItem(RELOAD_KEY); } catch (e) { /* ohne Speicher: nichts zu tun */ }
  }

  // Bildschirm wach halten
  var wantWake = boot.wake === true, sentinel = null, wakePending = false, battery = null;
  var batteryKnown = !(navigator.getBattery && typeof navigator.getBattery === 'function');
  function wakeOK() {
    return wantWake && !!player && batteryKnown && wakeAllowed(location.protocol, battery, hasPass) && document.visibilityState === 'visible';
  }
  function releaseWake() {
    if (sentinel) {
      var s = sentinel;
      sentinel = null;
      s.release().catch(function () { /* schon gelöst */ });
    }
  }
  function syncWake() {
    if (!wakeOK()) { releaseWake(); return; }
    if (sentinel || wakePending || !navigator.wakeLock || typeof navigator.wakeLock.request !== 'function') return;
    wakePending = true;
    navigator.wakeLock.request('screen').then(function (s) {
      wakePending = false;
      if (!wakeOK()) { s.release().catch(function () { /* schon gelöst */ }); return; }
      sentinel = s;
      s.addEventListener('release', function () { if (sentinel === s) sentinel = null; });
    }, function () { wakePending = false; });
  }
  if (!batteryKnown) {
    navigator.getBattery().then(function (b) {
      battery = b;
      batteryKnown = true;
      b.addEventListener('levelchange', syncWake);
      b.addEventListener('chargingchange', syncWake);
      syncWake();
    }, function () { batteryKnown = true; syncWake(); });
  }
  document.addEventListener('visibilitychange', syncWake);

  // Folienschau (nur mit Ausweis; ohne Ausweis Uhr und Logo, keine Abfrage)
  function endShow() {
    if (player) { player.stop(); player = null; }
    clearTimeout(retryTimer);
    hasPass = false;
    releaseWake();
    showIdle();
  }
  function onSlidesResponse(r) {
    if (r.status === 503) { // Wartung oder Update: Uhr und Logo, später erneut fragen; der Ausweis bleibt
      maintSeen = true;
      showIdle();
      setStatus(T('PDH wird gerade aktualisiert …'));
      var ra = Number(r.headers && r.headers.get ? r.headers.get('Retry-After') : NaN);
      var wait = isFinite(ra) && ra > 0 ? Math.min(Math.max(ra, 5), 300) : 30;
      clearTimeout(retryTimer);
      retryTimer = setTimeout(function () { if (player) player.load(false); }, wait * 1000);
      return true;
    }
    if (r.redirected || r.status === 401 || r.status === 403 || r.status === 409) { // Ausweis abgelaufen bzw. Schoner aus
      endShow();
      return true;
    }
    if (r.ok && maintSeen) { // nach dem Update: die Seite neu holen (neue Skripte)
      guardedReload();
      return true;
    }
    return false;
  }
  function startShow() {
    if (!hasPass) return;
    if (!window.pdhSlides || typeof window.pdhSlides.mount !== 'function') { // K1: Player fehlt
      showIdle();
      clearTimeout(reloadTimer);
      reloadTimer = setTimeout(guardedReload, 60000);
      return;
    }
    player = window.pdhSlides.mount(stage, {
      url: '/schoner/slides.json',
      interactive: false,
      onResponse: onSlidesResponse,
      onReload: function () { guardedReload(); },
      onStatus: function (text) { setStatus(text); },
      onData: function (d) {
        reloadOK();
        if (d && Array.isArray(d.slides) && d.slides.length) showStage(); else showIdle();
        syncWake();
      },
      onTap: function () { /* Berührung weckt nur, öffnet nichts */ }
    });
    syncWake();
  }

  function stopAll() {
    gone = true;
    if (player) { player.stop(); player = null; }
    clearTimeout(retryTimer);
    clearTimeout(lockTimer);
    clearTimeout(reloadTimer);
    releaseWake();
  }
  function toLogin() {
    stopAll();
    if (layer) post('verwerfen'); else location.href = '/login';
  }

  // Sperrdialog
  var dlg = $('sv-dlg'), form = $('sv-form'), pw = $('sv-pw'), card = $('sv-card'), msgEl = $('sv-msg');
  var submitBtn = $('sv-submit'), modeBtn = $('sv-mode'), confirmBox = $('sv-confirm'), reloginBox = $('sv-relogin');
  var mode = 'passwort', busy = false, waitTimer = null, dlgIdle = null;
  var wstate = { phase: 'schau', since: 0, held: '' };

  function showMsg(text, err) {
    if (!msgEl) return;
    msgEl.textContent = text || '';
    msgEl.className = 'sv-msg' + (err && text ? ' err' : '');
  }
  function field() { return mode === 'karte' ? card : pw; }
  function clearFields() { if (pw) pw.value = ''; if (card) card.value = ''; }
  function setMode(m) {
    mode = m === 'karte' && modeBtn ? 'karte' : 'passwort';
    clearFields();
    $('sv-pw-row').hidden = mode !== 'passwort';
    $('sv-card-row').hidden = mode !== 'karte';
    if ($('sv-code-row')) { $('sv-code-row').hidden = true; $('sv-code').value = ''; }
    if (modeBtn) modeBtn.textContent = mode === 'karte' ? T('Mit Kennwort') : T('Mit Karte');
  }
  function bumpIdle() {
    clearTimeout(dlgIdle);
    if (wstate.phase === 'dialog') dlgIdle = setTimeout(closeDialog, 60000); // eine Minute ohne Eingabe: zurück zur Schau
  }
  function openDialog() {
    if (!dlg) { toLogin(); return; }
    wstate.phase = 'dialog';
    setMode('passwort');
    showMsg('');
    confirmBox.hidden = true;
    reloginBox.hidden = true;
    if (!dlg.open) {
      if (typeof dlg.showModal === 'function') dlg.showModal(); else dlg.setAttribute('open', '');
    }
    field().focus();
    bumpIdle();
  }
  function closeDialog() {
    clearTimeout(dlgIdle);
    clearFields();
    showMsg('');
    if (dlg && dlg.open) {
      if (typeof dlg.close === 'function') dlg.close(); else dlg.removeAttribute('open');
    }
    wstate = { phase: 'schau', since: 0, held: '' };
  }
  function done() {
    stopAll();
    if (layer) post('entsperrt'); else location.replace('/');
  }
  function handle(a) {
    busy = false;
    if (a.kind === 'ok') { done(); return; }
    if (a.kind === 'verwerfen') { toLogin(); return; } // Ausweis ungültig oder Sperrfrist vorbei
    submitBtn.disabled = false;
    if (a.kind === 'anmeldung') { // z. B. Kennwortwechsel fällig: nur über die Anmeldeseite
      showMsg(a.msg, true);
      reloginBox.hidden = false;
      $('sv-relogin-btn').focus();
      return;
    }
    showMsg(a.msg, true);
    if (a.code && $('sv-code-row')) $('sv-code-row').hidden = false;
    if (a.kind === 'warten') {
      submitBtn.disabled = true;
      clearTimeout(waitTimer);
      waitTimer = setTimeout(function () { submitBtn.disabled = false; }, a.wait * 1000);
    }
    field().focus();
  }
  if (form) {
    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      if (busy || submitBtn.disabled) return;
      var f = field(), value = f.value;
      f.value = '';
      if (!value) {
        showMsg(mode === 'karte' ? T('Keine Karte erkannt.') : T('Bitte Kennwort eingeben.'), true);
        f.focus();
        return;
      }
      var body = JSON.stringify(mode === 'karte' ? { art: 'karte', karte: value } : { art: 'passwort', kennwort: value, code: $('sv-code') ? $('sv-code').value : '' });
      if ($('sv-code')) $('sv-code').value = '';
      value = '';
      busy = true;
      submitBtn.disabled = true;
      showMsg(T('Wird geprüft …'));
      var fallback = T('Entsperren ist gerade nicht möglich.');
      fetch('/schoner/entsperren', { method: 'POST', credentials: 'same-origin', cache: 'no-store', headers: { 'Content-Type': 'application/json' }, body: body })
        .then(function (r) {
          var ra = Number(r.headers.get('Retry-After'));
          if (r.redirected) return unlockAction(0, null, ra, fallback);
          return r.json().then(function (b) { return b; }, function () { return null; })
            .then(function (b) { return unlockAction(r.status, b, ra, fallback); });
        }, function () { return { kind: 'fehler', msg: T('Keine Verbindung zu PDH') }; })
        .then(handle);
      body = null;
    });
    if (modeBtn) modeBtn.addEventListener('click', function () { setMode(mode === 'karte' ? 'passwort' : 'karte'); showMsg(''); field().focus(); });
    $('sv-close').addEventListener('click', closeDialog);
    // Verwerfen ist nie vorgewählt: ein versehentliches Enter bricht ab
    $('sv-other').addEventListener('click', function () { confirmBox.hidden = false; $('sv-other-no').focus(); });
    $('sv-other-no').addEventListener('click', function () { confirmBox.hidden = true; field().focus(); });
    $('sv-other-yes').addEventListener('click', function () {
      stopAll();
      if (layer) post('andere'); else location.href = '/login';
    });
    $('sv-relogin-btn').addEventListener('click', toLogin);
    dlg.addEventListener('cancel', function (ev) { ev.preventDefault(); closeDialog(); }); // Esc: zurück zur Schau
    dlg.addEventListener('keydown', function (ev) { // Fokus bleibt im Dialog
      if (ev.key !== 'Tab') return;
      var list = Array.prototype.filter.call(dlg.querySelectorAll('button, input'), function (el) {
        return !el.disabled && el.offsetParent !== null;
      });
      if (!list.length) return;
      var first = list[0], last = list[list.length - 1];
      if (ev.shiftKey && document.activeElement === first) { ev.preventDefault(); last.focus(); }
      else if (!ev.shiftKey && document.activeElement === last) { ev.preventDefault(); first.focus(); }
    });
  }

  // Sperrfrist: danach gilt die Sperre nicht mehr (als Ebene: Elternseite verwirft und geht zur Anmeldung)
  var mono = function () { return window.performance && typeof performance.now === 'function' ? performance.now() : 0; };
  var lockStart = mono();
  function lockExpired() {
    var left = lockLeftMs(boot.lockLeft, lockStart, mono());
    if (left > 1000) { lockTimer = setTimeout(lockExpired, Math.min(left, 2000000000)); return; }
    locked = false;
    if (layer) { toLogin(); return; }
    closeDialog();
  }
  if (locked && Number(boot.lockLeft) > 0) lockExpired();

  // Eingaben in der Einfangphase: die erste weckt nur
  var moveFrom = null;
  function onInput(ev) {
    if (gone) return;
    if (isPC) { // Windows-Programm: Beenden bei einer Eingabe macht das Programm selbst – nie zur Anmeldung
      if (ev.cancelable) ev.preventDefault();
      ev.stopPropagation();
      return;
    }
    var info = { type: ev.type, key: ev.key, repeat: ev.repeat };
    if (/move$/.test(ev.type)) {
      var p = ev.touches && ev.touches[0] ? ev.touches[0] : ev, now = Date.now();
      if (!moveFrom || now - moveFrom.t > 1000) moveFrom = { x: p.clientX, y: p.clientY, t: now };
      info.dx = p.clientX - moveFrom.x;
      info.dy = p.clientY - moveFrom.y;
      moveFrom.t = now;
    }
    var before = wstate.phase;
    var r = swallowWake(wstate, info, Date.now());
    wstate = r.state;
    if (r.swallow) {
      if (ev.cancelable) ev.preventDefault();
      ev.stopPropagation();
      ev.stopImmediatePropagation();
    }
    if (before === 'schau' && wstate.phase === 'wach') {
      if (locked) openDialog(); else toLogin();
    } else if (wstate.phase === 'dialog' && !/move$/.test(ev.type)) {
      bumpIdle();
    }
  }
  ['pointerdown', 'pointerup', 'pointermove', 'mousedown', 'mouseup', 'mousemove', 'touchstart', 'touchend', 'touchmove',
    'click', 'dblclick', 'auxclick', 'contextmenu', 'wheel', 'keydown', 'keypress', 'keyup'].forEach(function (t) {
    window.addEventListener(t, onInput, { capture: true, passive: false });
  });
  window.addEventListener('dragstart', function (ev) { ev.preventDefault(); }, true);

  showIdle();
  startShow();
})();

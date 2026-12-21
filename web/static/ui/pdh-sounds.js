/* Klänge: Willkommensklang nach der Anmeldung und Störungsklang bei einer neuen Störung (sounds.go).
   Werte nur aus pdh-boot: sound = {welcome: login|day|off, fault: off|all|maint, welcomeURL, faultURL}. Fehlt der
   Eintrag (Gast, Terminal, Leitstand, Druck), bleibt es still. Keine Vorlagen-Syntax in dieser Datei.
   - Willkommen: der Server setzt bei jeder Anmeldung das Cookie pdh_welcome. Browser dürfen erst nach einer
     Bedienung abspielen; scheitert das Abspielen, wartet das Skript auf die erste Berührung. Das Cookie fällt erst
     weg, wenn der Klang wirklich läuft (ein Seitenwechsel davor verliert ihn nicht).
   - Störung: höchstens alle 30 s im ganzen Browser (nur aus der sichtbaren Seite, Zeitstempel in localStorage)
     fragt das Skript GET /api/klang/stoerung; der Server liefert nur Störungen, die diese Person sehen darf.
     Gemerkt wird, was schon geläutet hat (localStorage, sonst Arbeitsspeicher), damit ein Seitenwechsel oder
     ein zweites Fenster nicht doppelt klingt. */
(function(){
  'use strict';
  var boot = window.PDH_BOOT || {};
  var S = boot.sound || {};
  if(!S.welcome && !S.fault) return;
  if(document.documentElement.classList.contains('pdh-embedded')) return;
  var user = boot.userKey || 'x';
  var COOKIE = 'pdh_welcome';
  var audios = {};

  function ls(){ try { return window.localStorage; } catch(e){ return null; } }
  function get(k){ var s = ls(); try { return s ? s.getItem(k) : null; } catch(e){ return null; } }
  function set(k, v){ var s = ls(); try { if(s) s.setItem(k, v); } catch(e){} }
  function hasCookie(){ return document.cookie.split(';').some(function(c){ return c.trim().indexOf(COOKIE + '=') === 0; }); }
  function dropCookie(){ document.cookie = COOKIE + '=; Path=/; Max-Age=0; SameSite=Lax'; }

  function audio(kind){
    var url = kind === 'welcome' ? S.welcomeURL : S.faultURL;
    if(!url) return null;
    if(!audios[kind]){ var a = new Audio(url); a.preload = 'auto'; a.volume = 0.8; audios[kind] = a; }
    return audios[kind];
  }
  // Abspielen; liefert ein Versprechen, das bei gesperrter Wiedergabe (noch keine Bedienung) ablehnt.
  function play(kind){
    var a = audio(kind);
    if(!a) return Promise.reject(new Error('kein Klang'));
    try { a.currentTime = 0; } catch(e){}
    var p = a.play();
    return p && p.then ? p : Promise.resolve();
  }
  // Nach der ersten Bedienung nachholen, was der Browser vorher gesperrt hat.
  function afterGesture(fn){
    var done = false;
    function go(){
      if(done) return;
      done = true;
      ['pointerdown','keydown','touchstart'].forEach(function(t){ document.removeEventListener(t, go, true); });
      fn();
    }
    ['pointerdown','keydown','touchstart'].forEach(function(t){ document.addEventListener(t, go, true); });
  }

  function today(){
    var d = new Date();
    return d.getFullYear() + '-' + (d.getMonth() + 1) + '-' + d.getDate();
  }

  function welcome(){
    if(S.welcome === 'off' || !S.welcome || !hasCookie()) return;
    var dayKey = 'pdh-snd-day:' + user;
    if(S.welcome === 'day' && get(dayKey) === today()){ dropCookie(); return; }
    function ok(){ dropCookie(); if(S.welcome === 'day') set(dayKey, today()); }
    play('welcome').then(ok, function(){ afterGesture(function(){ play('welcome').then(ok, function(){}); }); });
  }

  // ── neue Störung ──
  var key = 'pdh-snd-fault:' + user;
  // Ohne Zugriff auf localStorage (Datenschutzmodus o. Ä.) bleibt der Stand nur im Arbeitsspeicher: der Klang
  // läutet trotzdem, je Störung höchstens einmal je geöffneter Seite.
  var mem = {t: 0, ids: []};
  function load(){
    try { var o = JSON.parse(get(key) || 'null'); if(o && typeof o.t === 'number' && Array.isArray(o.ids)) return o; } catch(e){}
    return mem;
  }
  function save(o){ mem = o; set(key, JSON.stringify(o)); }
  // Höchstens eine Abfrage je 30 s im ganzen Browser: ein Zeitstempel in localStorage, den alle Fenster teilen.
  var lockKey = 'pdh-snd-lock:' + user, lastOwn = 0;
  function mayPoll(){
    var now = Date.now(), last = parseInt(get(lockKey) || '0', 10) || 0;
    if(!ls()) last = lastOwn;                 // ohne Speicher zählt nur die eigene Seite
    if(now - last < 28000 && now >= last) return false;
    lastOwn = now; set(lockKey, String(now));
    return true;
  }
  var busy = false;
  function poll(){
    if(busy || document.visibilityState !== 'visible' || !mayPoll()) return;
    busy = true;
    var st = load();
    var q = st.t > 0 ? '?seit=' + Math.max(0, st.t - 60000) : '';
    fetch('/api/klang/stoerung' + q, {credentials: 'same-origin', headers: {'Accept': 'application/json'}, cache: 'no-store'})
      .then(function(r){ return r.ok ? r.json() : null; })
      .then(function(j){
        if(!j || typeof j.now !== 'number') return;
        var cur = load();                      // ein anderes Fenster kann inzwischen geläutet haben
        var fresh = (j.ids || []).filter(function(id){ return cur.ids.indexOf(id) < 0; });
        save({t: j.now, ids: cur.ids.concat(fresh).slice(-100)});
        if(st.t > 0 && fresh.length) play('fault').catch(function(){});
      })
      .catch(function(){})
      .then(function(){ busy = false; });
  }
  function faults(){
    if(!S.fault || S.fault === 'off') return;
    poll();
    setInterval(poll, 30000);
    document.addEventListener('visibilitychange', function(){ if(document.visibilityState === 'visible') poll(); });
  }

  // „Probe hören“ unter Mein Konto: <button data-snd-test="welcome|fault">
  document.addEventListener('click', function(e){
    var b = e.target.closest && e.target.closest('[data-snd-test]');
    if(!b) return;
    e.preventDefault();
    play(b.getAttribute('data-snd-test')).catch(function(){});
  });

  welcome();
  faults();
})();

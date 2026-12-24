// Karte „Zusatzdienste und Updates“ (widgets/service_update_card.gohtml): kopiert die fertigen Befehle zum
// Aktualisieren von Hand, meldet das Ergebnis von „Jetzt prüfen“ in der Statusleiste und liest den Zustand in der
// dauerhaften Live-Region #svu-live vor. Alle Texte kommen aus den data-Attributen der Karte. Das Skript führt nie einen Befehl aus, es kopiert nur Text.
(function () {
  'use strict';
  var lastLive = '', focusId = null;

  function say(kind, msg) {
    if (!msg || typeof window.setGlobalStatus !== 'function') return;
    if (kind === 'error') window.setGlobalStatus('error', msg, null, msg);
    else window.setGlobalStatus(kind === 'warn' ? 'warn' : 'ok', msg);
  }

  function live(msg) {
    var l = document.getElementById('svu-live');
    if (!l || !msg || msg === lastLive) return;
    lastLive = msg;
    l.textContent = msg;
  }

  function restoreFocus(el) {
    if (focusId === null || el._svuFocused) return;
    el._svuFocused = true;
    var t = el.querySelector('[data-svu-id="' + focusId + '"]');
    if (!t || t.offsetParent === null) t = el;
    focusId = null;
    if (t && typeof t.focus === 'function') t.focus();
  }

  // Eine Rückfrage in den Blick holen: Der Fokus auf „Trotzdem aktualisieren“ rollt die Karte dorthin.
  function showAsk(el) {
    var b = el.querySelector('[data-svu-ask] button');
    if (!b || el._svuAsked) return;
    el._svuAsked = true;
    b.focus();
  }

  function svu() {
    var el = document.querySelector('[data-svu-card]');
    if (!el) return;
    live(el.getAttribute('data-svu-done') || el.getAttribute('data-svu-text'));
    restoreFocus(el);
    showAsk(el);
    if (el._svuSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-svu-done');
    if (done) {
      el._svuSaid = true;
      say(el.getAttribute('data-svu-kind') || 'ok', done);
    }
  }

  // Vor dem Austausch merken, welche Taste den Fokus hatte.
  function remember() {
    var a = document.activeElement;
    var card = a && a.closest ? a.closest('[data-svu-card]') : null;
    focusId = card ? (a.getAttribute('data-svu-id') || null) : null; // nur eine Taste mit Kennung kommt zurück
  }

  // Text in die Zwischenablage: Clipboard-Schnittstelle, sonst markieren und kopieren.
  function copyText(text, done) {
    function fallback() {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      document.body.removeChild(ta);
      done(ok);
    }
    if (navigator.clipboard && navigator.clipboard.writeText && window.isSecureContext) {
      navigator.clipboard.writeText(text).then(function () { done(true); }, fallback);
    } else {
      fallback();
    }
  }

  function copied(card, ok) {
    say(ok ? 'ok' : 'warn', card ? card.getAttribute(ok ? 'data-svu-copied' : 'data-svu-copyfail') : '');
  }

  document.addEventListener('click', function (e) {
    // Jeder Schritt wird einzeln kopiert – es gibt keinen gemeinsamen Befehl.
    var t = e.target && e.target.closest ? e.target.closest('[data-svu-copy]') : null;
    if (!t) return;
    e.preventDefault();
    var pre = t.parentNode && t.parentNode.querySelector('[data-svu-cmd]');
    if (pre) copyText(pre.textContent, function (ok) { copied(t.closest('[data-svu-card]'), ok); });
  });

  // „Im Terminal öffnen“: nur die Kennung (Dienst und Schritt) ans offene Terminal (anderer Tab) geben, sonst das
  // Terminal in einem neuen Tab öffnen. Den Befehlstext holt die Terminal-Seite selbst vom Server und setzt ihn erst
  // auf „Befehl einsetzen“ ein – nie mit Enter, die Person prüft und drückt selbst.
  function toTerminal(card, svc, step) {
    var id = String(Date.now()) + Math.random().toString(36).slice(2);
    var done = false;
    function fresh(tab) {
      try { localStorage.setItem('pdh.hostterm.cmd', JSON.stringify({ svc: svc, step: step, at: Date.now() })); } catch (e) { /* ohne Ablage öffnet nur das Terminal */ }
      var w = tab ? window.open('/services/terminal', '_blank') : null; // neuer Tab nur direkt im Klick (Popup-Sperre)
      if (!w) window.location.href = '/services/terminal';
    }
    // Läuft gerade ein Terminal (Lebenszeichen der Seite, höchstens 10 s alt)? Sonst sofort einen neuen Tab.
    var live = 0;
    try { live = parseInt(localStorage.getItem('pdh.hostterm.live') || '0', 10) || 0; } catch (e) { live = 0; }
    if (typeof BroadcastChannel !== 'function' || Math.abs(Date.now() - live) > 10000) { fresh(true); return; }
    var bc = new BroadcastChannel('pdh-hostterm');
    bc.onmessage = function (ev) {
      if (done || !ev.data || ev.data.type !== 'ack' || ev.data.id !== id) return;
      done = true;
      bc.close();
      say('ok', card ? card.getAttribute('data-svu-termed') : '');
    };
    bc.postMessage({ type: 'cmd', id: id, svc: svc, step: step });
    setTimeout(function () {
      if (done) return;
      done = true;
      bc.close();
      fresh(false);
    }, 400);
  }

  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest('[data-svu-term]') : null;
    if (!t) return;
    e.preventDefault();
    var svc = t.getAttribute('data-svu-svc') || '';
    var step = parseInt(t.getAttribute('data-svu-step') || '', 10);
    if (svc && step >= 0) toTerminal(t.closest('[data-svu-card]'), svc, step);
  });

  document.addEventListener('htmx:beforeSwap', remember);
  document.addEventListener('htmx:afterSettle', svu);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', svu);
  else svu();
})();

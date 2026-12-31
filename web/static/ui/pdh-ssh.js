// Karte „SSH-Zugang über Cloudflare“ (widgets/ssh_card.gohtml): kopiert die fertigen Zeilen für den Client, meldet das
// Ergebnis in der Statusleiste, liest den Zustand in der Live-Region #ssh-live vor, schaltet „Freischalten“ erst mit dem
// Haken frei und zeigt die zweite Bestätigung nur bei „bis ich ausschalte“. Alle Texte kommen aus den data-Attributen
// der Karte. Das Skript führt nie einen Befehl aus, es kopiert nur Text.
(function () {
  'use strict';
  var lastLive = '', focusId = null;

  function say(kind, msg) {
    if (!msg || typeof window.setGlobalStatus !== 'function') return;
    if (kind === 'error') window.setGlobalStatus('error', msg, null, msg);
    else window.setGlobalStatus(kind === 'warn' ? 'warn' : 'ok', msg);
  }

  function live(msg) {
    var l = document.getElementById('ssh-live');
    if (!l || !msg || msg === lastLive) return;
    lastLive = msg;
    l.textContent = msg;
  }

  function restoreFocus(el) {
    if (focusId === null || el._sshFocused) return;
    el._sshFocused = true;
    var t = el.querySelector('[data-ssh-id="' + focusId + '"]');
    if (!t || t.offsetParent === null) t = el;
    focusId = null;
    if (t && typeof t.focus === 'function') t.focus();
  }

  // Haken „freischalten“ → Knopf; „bis ich ausschalte“ → zweite Bestätigung.
  function wire(el) {
    var form = el.querySelector('[data-ssh-form]');
    if (!form) return;
    var on = form.querySelector('[data-ssh-on]'), go = form.querySelector('[data-ssh-go]');
    var dur = form.querySelector('[data-ssh-dur]'), row = form.querySelector('[data-ssh-unl]');
    var conf = form.querySelector('[data-ssh-unl-box]'), cl = form.querySelector('[data-ssh-cl]'); // cl: nur im Verbund
    function sync() {
      var unl = dur && dur.value === 'unbegrenzt';
      if (row) row.hidden = !unl;
      if (go && on) go.disabled = !on.checked || (unl && conf && !conf.checked) || (cl && !cl.checked);
    }
    [on, dur, conf, cl].forEach(function (x) { if (x && !x._sshWired) { x._sshWired = true; x.addEventListener('change', sync); } });
    sync();
  }

  function ssh() {
    var el = document.querySelector('[data-ssh-card]');
    if (!el) return;
    live(el.getAttribute('data-ssh-done') || el.getAttribute('data-ssh-text'));
    restoreFocus(el);
    wire(el);
    armPriv();
    if (el._sshSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-ssh-done');
    if (done) {
      el._sshSaid = true;
      say(el.getAttribute('data-ssh-kind') || 'ok', done);
    }
  }

  function remember() {
    var a = document.activeElement;
    var card = a && a.closest ? a.closest('[data-ssh-card]') : null;
    focusId = card ? (a.getAttribute('data-ssh-id') || null) : null; // nur eine Taste mit Kennung kommt zurück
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

  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest('[data-ssh-copy]') : null;
    if (!t) return;
    e.preventDefault();
    var pre = t.parentNode && t.parentNode.querySelector('[data-ssh-cmd]');
    if (!pre) return;
    copyText(pre.textContent, function (ok) {
      var card = t.closest('[data-ssh-card]');
      say(ok ? 'ok' : 'warn', card ? card.getAttribute(ok ? 'data-ssh-copied' : 'data-ssh-copyfail') : '');
    });
  });

  // Erstes Laden fehlgeschlagen: der Grund steht im Platzhalter.
  function failed(e) {
    var d = e && e.detail, elt = d && d.elt;
    if (!elt || !elt.hasAttribute || !elt.hasAttribute('data-ssh-ph')) return;
    var x = d.xhr, msg = '';
    if (x && typeof window.pdhErrText === 'function') {
      msg = window.pdhErrText(x.status, x.getResponseHeader('Content-Type'), x.responseText, x.getResponseHeader('X-PDH-Error'));
    }
    elt.textContent = msg || elt.getAttribute('data-ssh-fail') || '';
  }

  // Privater Schlüssel (nur direkt nach dem Erzeugen): Herunterladen und Ausblenden. Er steht nur in diesem Fenster,
  // wird nach 5 Minuten und beim Verlassen der Seite gelöscht und nie in einem Speicher des Browsers abgelegt.
  function privBox() { return document.querySelector('[data-ssh-priv-box]'); }

  function forgetPriv(announce) {
    var box = privBox();
    if (!box) return;
    var pre = box.querySelector('[data-ssh-priv]');
    if (pre) pre.textContent = '';
    if (box._sshT) clearTimeout(box._sshT);
    var card = box.closest('[data-ssh-card]');
    if (box.parentNode) box.parentNode.removeChild(box);
    if (announce && card) say('ok', card.getAttribute('data-ssh-forgot'));
  }

  function armPriv() {
    var box = privBox();
    if (!box || box._sshArmed) return;
    box._sshArmed = true;
    box._sshT = setTimeout(function () { forgetPriv(true); }, 5 * 60 * 1000);
  }

  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target : null;
    if (!t) return;
    var dl = t.closest('[data-ssh-download]');
    if (dl) {
      e.preventDefault();
      var box = dl.closest('[data-ssh-priv-box]'), pre = box && box.querySelector('[data-ssh-priv]');
      if (!pre || !pre.textContent) return;
      var url = URL.createObjectURL(new Blob([pre.textContent], { type: 'application/octet-stream' }));
      var a = document.createElement('a');
      a.href = url;
      a.download = box.getAttribute('data-ssh-priv-name') || 'pdh_ed25519';
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
      var card = dl.closest('[data-ssh-card]');
      say('ok', card ? card.getAttribute('data-ssh-downloaded') : '');
      // nach dem ersten Download nicht mehr sichtbar (der Text bleibt bis zum Ausblenden/Ablauf nur im Speicher)
      pre.hidden = true; pre.style.display = 'none';
      return;
    }
    var sh = t.closest('[data-ssh-show]');
    if (sh) {
      e.preventDefault();
      var b2 = sh.closest('[data-ssh-priv-box]'), p2 = b2 && b2.querySelector('[data-ssh-priv]');
      if (p2) { p2.hidden = !p2.hidden; p2.style.display = p2.hidden ? 'none' : ''; }
      return;
    }
    if (t.closest('[data-ssh-forget]')) {
      e.preventDefault();
      forgetPriv(true);
    }
  });
  window.addEventListener('pagehide', function () { forgetPriv(false); });

  document.addEventListener('htmx:beforeSwap', remember);
  document.addEventListener('htmx:afterSettle', armPriv);
  document.addEventListener('htmx:afterSettle', ssh);
  document.addEventListener('htmx:responseError', failed);
  document.addEventListener('htmx:sendError', failed);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', ssh);
  else ssh();
})();

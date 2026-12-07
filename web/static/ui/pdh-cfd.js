// Karte „cloudflared auf diesem Server“ (widgets/cloudflared_card.gohtml): meldet den Auftrag und das
// Ergebnis in der Statusleiste. Alle Texte kommen aus den data-Attributen der Karte (keine eigenen Texte).
// [data-cfd-state="laeuft"] → „arbeitet“ mit data-cfd-label; danach (Wechsel aus „laeuft“) das Ergebnis des
// letzten Laufs (data-cfd-last/-last-kind), sonst die Meldung einer Aktion (data-cfd-done/data-cfd-kind).
(function () {
  'use strict';
  var busy = false;

  function say(kind, msg) {
    if (!msg || typeof window.setGlobalStatus !== 'function') return;
    if (kind === 'error') window.setGlobalStatus('error', msg, null, msg);
    else window.setGlobalStatus(kind === 'warn' ? 'warn' : 'ok', msg);
  }

  function cfd() {
    var el = document.querySelector('[data-cfd-card]');
    if (!el || typeof window.setGlobalStatus !== 'function') return;
    if (el.getAttribute('data-cfd-state') === 'laeuft') {
      busy = true;
      window.setGlobalStatus('busy', el.getAttribute('data-cfd-label') || '');
      if (typeof window.pdhStatusStopCreep === 'function') window.pdhStatusStopCreep();
      return;
    }
    if (el._cfdSaid) return; // diese Karte hat schon gemeldet (htmx:afterSettle kommt auch für andere Bausteine)
    var done = el.getAttribute('data-cfd-done');
    if (busy) {
      busy = false;
      el._cfdSaid = true;
      say(el.getAttribute('data-cfd-last-kind') || 'ok', el.getAttribute('data-cfd-last') || done);
    } else if (done) {
      el._cfdSaid = true;
      say(el.getAttribute('data-cfd-kind') || 'ok', done);
    }
  }

  document.addEventListener('htmx:afterSettle', cfd);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', cfd);
  else cfd();
})();

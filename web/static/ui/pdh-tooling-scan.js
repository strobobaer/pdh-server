// Werkzeugwechsel (Terminal und PC): Handscanner. Er tippt den Code sehr schnell und schließt mit der Eingabetaste ab – auch wenn kein
// Feld angetippt ist. Lädt vor pdh-tooling.js (Ereignis tl:step).
(function () {
  'use strict';
  var step = '', buf = '', last = 0;
  document.addEventListener('tl:step', function (e) { step = e.detail; });

  // toolScanKey sammelt Tasten; liefert den Code, wenn eine schnelle Folge mit der Eingabetaste endet, sonst ''.
  function toolScanKey(key, now) {
    if (now - last > 100) buf = '';
    last = now;
    if (key === 'Enter') { var code = buf.trim(); buf = ''; return code; } // auch einstellige Gravuren
    if (key.length === 1) buf += key;
    return '';
  }

  document.addEventListener('keydown', function (e) {
    var el = e.target, text = /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) && !/^(radio|checkbox)$/.test(el.type);
    if (text || e.ctrlKey || e.altKey || e.metaKey) {
      buf = '';
      if (e.key === 'Enter' && el.id === 'tl-scan') el.select(); // der nächste Scan ersetzt diesen
      return;
    }
    var code = toolScanKey(e.key, e.timeStamp);
    if (e.key === ' ' && buf.length > 1) e.preventDefault(); // Leerzeichen im Code hakt nichts an
    if (!code) return;
    e.preventDefault();
    e.stopPropagation();
    var form = document.querySelector('[data-tl-wizard]'), field = document.getElementById('tl-scan');
    if (!form) { // Auswahl der Einsatzstelle: wie im Feld „Werkzeug scannen“
      var first = document.querySelector('[data-tl-scan-first]');
      if (first) { first.value = code; first.form.submit(); }
      return;
    }
    if (step === 'rein' && field) {
      field.value = code;
      field.dispatchEvent(new Event('input', { bubbles: true }));
      field.dispatchEvent(new CustomEvent('pdh:scan', { bubbles: true }));
      return;
    }
    var msg = form.querySelector('[data-tl-msg]');
    msg.textContent = (typeof window.pdhT === 'function' ? window.pdhT : String)('Das neue Werkzeug bitte erst beim Schritt „Rein“ scannen.');
    msg.hidden = false;
  }, true);
})();

// Prüfseite des gemeinsamen Designers (/design/check): zeigt das Beispieldokument mit der gemeinsamen Zeichenfunktion
// (pdh-slide-draw.js) und hängt – sobald vorhanden – den Kern (pdh-designer.js) an. Alle Texte kommen als data-Attribute aus der
// Vorlage (schon übersetzt), die Daten als JSON in data-screen; es wird nie HTML aus den Daten erzeugt.
(function () {
  'use strict';
  var host = document.getElementById('dc-host');
  if (!host) return;
  var status = document.getElementById('dc-status');
  var say = function (key) { if (status) status.textContent = host.getAttribute('data-msg-' + key) || ''; };
  var screen = null, def = null, profile = null;
  try {
    screen = JSON.parse(host.getAttribute('data-screen') || 'null');
    def = JSON.parse(host.getAttribute('data-def') || 'null');
    profile = JSON.parse(host.getAttribute('data-profile') || 'null');
  } catch (e) { say('bad'); return; }
  if (!window.pdhSlideDraw) { say('nodraw'); return; }
  var preview = document.getElementById('dc-preview');
  if (preview) { preview.textContent = ''; preview.appendChild(window.pdhSlideDraw.draw(screen)); }
  var canvas = document.getElementById('dc-canvas');
  var kern = window.PDHDesigner;
  if (canvas && kern && typeof kern.mount === 'function') {
    try {
      kern.mount(canvas, { doc: def, screen: screen, profile: profile, readOnly: host.getAttribute('data-edit') !== '1' });
      say('mounted');
    } catch (e) { say('kernerr'); }
  } else {
    say('nokern');
  }
})();

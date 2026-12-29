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
    profile = JSON.parse(host.getAttribute('data-dc-profile') || 'null');
  } catch (e) { say('bad'); return; }
  if (!window.pdhSlideDraw) { say('nodraw'); return; }
  var preview = document.getElementById('dc-preview');
  if (preview) { preview.textContent = ''; preview.appendChild(window.pdhSlideDraw.draw(screen)); }
  var canvas = document.getElementById('dc-canvas');
  var kern = window.PDHDesigner;
  if (canvas && kern && typeof kern.create === 'function') {
    try {
      // Der Kern kennt seine eigene Seitenbeschreibung (page + pages[].body); die Elemente des Dokumentmodells sind dort die Objekte.
      var pg = def && def.pages && def.pages[0] ? def.pages[0] : {};
      var unit = profile && profile.Unit === 'mm' ? 'mm' : 'pct';
      var doc = { page: unit === 'mm' ? { w: 210, h: 297, unit: 'mm' } : { w: 100, h: 56.25, unit: 'pct' }, pages: [{ body: pg.body || [] }] };
      kern.create(canvas, {
        doc: doc, page: doc.page, readOnly: host.getAttribute('data-edit') !== '1',
        fonts: window.pdhSlideDraw.FONTS || {},
        assetURL: function (id) { return '/design/assets/' + encodeURIComponent(id); }
      });
      say('mounted');
    } catch (e) { say('kernerr'); }
  } else {
    say('nokern');
  }})();

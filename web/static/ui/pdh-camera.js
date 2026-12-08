/* Kamera nur, wenn eine vorhanden ist (Term 3).
   Am Kiosk-Terminal (Systembenutzer oder <html data-pdh-terminal>) verschwindet jedes Element mit
   data-needs-camera (Taste „Foto aufnehmen“), wenn die Seite keinen sicheren Kontext hat oder
   enumerateDevices() keine Kamera (videoinput) liefert. „Bild wählen“ bleibt. Außerhalb des
   Terminals ändert das Skript nichts. Keine Vorlagen-Syntax in dieser Datei. */
(function () {
  'use strict';
  var camP = null;

  function terminalMode() {
    var b = window.PDH_BOOT;
    if (b && b.isSystemUser) return true;
    var de = document.documentElement;
    return !!(de && typeof de.hasAttribute === 'function' && de.hasAttribute('data-pdh-terminal'));
  }

  function hasCamera() {
    if (camP) return camP;
    camP = new Promise(function (resolve) {
      try {
        var md = window.isSecureContext ? navigator.mediaDevices : null;
        if (!md || typeof md.enumerateDevices !== 'function') { resolve(false); return; }
        md.enumerateDevices().then(function (list) {
          resolve((list || []).some(function (d) { return d && d.kind === 'videoinput'; }));
        }, function () { resolve(false); });
      } catch (e) { resolve(false); }
    });
    return camP;
  }

  // pdhCameraGate(root): versteckt die Kamera-Tasten unter root; liefert ein Versprechen mit „Kamera da“.
  window.pdhCameraGate = function (root) {
    if (!terminalMode()) return Promise.resolve(true);
    root = root || document;
    return hasCamera().then(function (cam) {
      if (!cam) {
        var els = root.querySelectorAll('[data-needs-camera]');
        for (var i = 0; i < els.length; i++) {
          els[i].hidden = true;
          if (els[i].style) els[i].style.display = 'none';
        }
      }
      return cam;
    });
  };

  function start() {
    if (!terminalMode()) return;
    window.pdhCameraGate(document);
    if (typeof MutationObserver === 'function') {
      // Assistenten bauen ihre Tasten erst beim Öffnen
      new MutationObserver(function () { window.pdhCameraGate(document); })
        .observe(document.documentElement, { childList: true, subtree: true });
    }
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();
// Installierte Web-App (vom Startbildschirm geöffnet): Die Anmeldung gilt, solange sie benutzt wird; nach
// 24 Stunden ohne Benutzung ist sie abgelaufen. Als Benutzung zählt nur ein Tipp oder eine Taste – nie eine
// Abfrage im Hintergrund.
(function () {
  if (window.pdhPWA) return;
  window.pdhPWA = true;
  var app = navigator.standalone === true || ['standalone', 'fullscreen', 'minimal-ui'].some(function (m) {
    return !!(window.matchMedia && window.matchMedia('(display-mode: ' + m + ')').matches) && !document.fullscreenElement;
  });
  document.cookie = app ? 'pdh_app=1; path=/; max-age=31536000; samesite=lax' : 'pdh_app=; path=/; max-age=0; samesite=lax';
  if (!app) return;
  var last = 0;
  function used(e) {
    if (e && e.isTrusted === false) return;
    var now = Date.now();
    if (now - last < 300000) return;
    last = now;
    fetch('/session/aktiv', { method: 'POST', credentials: 'same-origin', cache: 'no-store' }).catch(function () { last = 0; });
  }
  document.addEventListener('pointerdown', used, true);
  document.addEventListener('keydown', used, true);
})();

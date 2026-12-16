// Meilensteine im Projekt (milestones.go): die Karte „Nächster Meilenstein“ springt in den Reiter.
(function () {
  'use strict';
  document.addEventListener('click', function (e) {
    var a = e.target.closest ? e.target.closest('[data-ms-tab]') : null;
    if (!a || typeof window.recTab !== 'function') return;
    e.preventDefault();
    window.recTab(a.getAttribute('data-ms-tab'));
  });
})();

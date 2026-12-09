// Sichtbarer Bereich für die Assistenten-Fenster (.cw-overlay: Anlegen, Fertigstellen, KVP).
// Die Handy-Tastatur verkleinert nur den sichtbaren Bereich (visualViewport), nicht 100dvh –
// ohne Anpassung läge der Fuß mit „OK – weiter“ / „Anlegen“ unter der Tastatur. Hier wird die
// Überlagerung auf den sichtbaren Bereich gelegt (html.pdh-vv, --pdh-vv-top, --pdh-vv-h); Werte
// durch die Größe (--ui-scale, zoom am Body) geteilt. html.pdh-kb: Tastatur offen (Schrittleiste aus).
(function () {
  if (window.pdhViewportInit) return;
  window.pdhViewportInit = true;
  const vv = window.visualViewport;
  if (!vv) return;
  const root = document.documentElement;
  let raf = 0;
  function scale() {
    const b = document.body;
    const s = b ? parseFloat(getComputedStyle(b).getPropertyValue('--ui-scale')) : NaN;
    return s > 0 ? s : 1;
  }
  function apply() {
    raf = 0;
    const s = scale();
    root.style.setProperty('--pdh-vv-top', (vv.offsetTop / s).toFixed(2) + 'px');
    root.style.setProperty('--pdh-vv-h', (vv.height / s).toFixed(2) + 'px');
    root.classList.add('pdh-vv');
    const kb = vv.height < window.innerHeight * 0.8 && vv.scale <= 1.01;
    root.classList.toggle('pdh-kb', kb);
    const a = document.activeElement;
    if (kb && a && a.closest && a.closest('.cw-overlay.open .cw-body')) {
      try { a.scrollIntoView({ block: 'nearest' }); } catch (e) { /* alte Browser */ }
    }
  }
  function queue() { if (!raf) raf = requestAnimationFrame(apply); }
  vv.addEventListener('resize', queue);
  vv.addEventListener('scroll', queue);
  window.addEventListener('orientationchange', queue);
  window.addEventListener('resize', queue);
  document.addEventListener('focusin', queue);
  if (document.body) apply(); else document.addEventListener('DOMContentLoaded', apply);
})();

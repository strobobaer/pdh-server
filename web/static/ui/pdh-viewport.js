// Sichtbarer Bereich für die Assistenten-Fenster (.cw-overlay: Anlegen, Fertigstellen, KVP).
// Die Handy-Tastatur verkleinert nur den sichtbaren Bereich (visualViewport), nicht 100dvh –
// ohne Anpassung läge der Fuß mit „OK – weiter“ / „Anlegen“ unter der Tastatur. Hier wird die
// Überlagerung auf den sichtbaren Bereich gelegt (html.pdh-vv, --pdh-vv-top, --pdh-vv-h); Werte
// durch die Größe (--ui-scale, zoom am Body) geteilt. html.pdh-kb: Tastatur offen (Schrittleiste aus).
(function () {
  if (window.pdhViewportInit) return;
  window.pdhViewportInit = true;
  const vv = window.visualViewport;
  // Ohne visualViewport entfallen nur die --pdh-vv-Werte; der Fuß-Teil (cw-narrow/cw-tiny) läuft immer.
  const root = document.documentElement;
  let raf = 0;
  function scale() {
    const b = document.body;
    const s = b ? parseFloat(getComputedStyle(b).getPropertyValue('--ui-scale')) : NaN;
    return s > 0 ? s : 1;
  }
  function apply() {
    raf = 0;
    if (!vv) return;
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
  // Schmaler Fuß der Assistenten: gemessene Breite (Größe zoomt den Body, Medienabfragen sehen das nicht)
  // → Klassen cw-narrow (≤ 560) und cw-tiny (≤ 250); die Regeln stehen in wizard-styles.
  function markFoot(f) {
    const w = f.clientWidth;
    if (!w) return;
    f.classList.toggle('cw-narrow', w <= 560);
    f.classList.toggle('cw-tiny', w <= 250);
  }
  const footRO = window.ResizeObserver ? new ResizeObserver(function (l) { l.forEach(function (e) { markFoot(e.target); }); }) : null;
  const seen = new WeakSet();
  function feet() {
    document.querySelectorAll('.cw-foot').forEach(function (f) {
      if (footRO && !seen.has(f)) { seen.add(f); footRO.observe(f); }
      markFoot(f);
    });
  }
  function queue() { if (!raf) raf = requestAnimationFrame(function () { apply(); feet(); }); }
  if (vv) {
    vv.addEventListener('resize', queue);
    vv.addEventListener('scroll', queue);
  }
  window.addEventListener('orientationchange', queue);
  window.addEventListener('resize', queue);
  document.addEventListener('focusin', queue);
  // Größe (--ui-scale) im Darstellungsdialog geändert (ohne Neuladen): Werte neu berechnen.
  // Der Beobachter am html-Stil ignoriert die eigenen Schreibzugriffe (nur bei anderer Größe).
  let lastScale = 0;
  new MutationObserver(function () {
    const s = scale();
    if (s !== lastScale) { lastScale = s; queue(); }
  }).observe(root, { attributes: true, attributeFilter: ['style', 'class', 'data-style'] });
  // Ein Assistent wird geöffnet oder geschlossen (.cw-overlay.open): sichtbaren Bereich neu holen.
  function watchOverlays() {
    if (!document.body) return;
    new MutationObserver(function (list) {
      for (let i = 0; i < list.length; i++) {
        const t = list[i].target;
        if (t.classList && t.classList.contains('cw-overlay')) { queue(); return; }
      }
    }).observe(document.body, { attributes: true, attributeFilter: ['class'], subtree: true });
  }
  if (document.body) watchOverlays(); else document.addEventListener('DOMContentLoaded', watchOverlays);
  function first() { apply(); feet(); }
  if (document.body) first(); else document.addEventListener('DOMContentLoaded', first);
})();

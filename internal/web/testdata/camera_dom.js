// Prüft pdh-camera.js mit gespielten Browser-Teilen (Aufruf: node camera_dom.js <skript>).
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8');
let fails = 0;
const eq = (a, b, m) => { if (a !== b) { console.error('FEHLER ' + m + ': ' + a + ' != ' + b); fails++; } };

async function run(name, o) {
  const els = [{ hidden: false, style: {} }, { hidden: false, style: {} }];
  const g = {
    window: null,
    document: {
      readyState: 'complete',
      documentElement: { hasAttribute: (n) => !!o.attr && n === 'data-pdh-terminal' },
      querySelectorAll: (s) => (s === '[data-needs-camera]' ? els : []),
      addEventListener() {},
    },
    navigator: o.nav,
  };
  g.window = { PDH_BOOT: o.boot, isSecureContext: o.secure, ...{} };
  const fn = new Function('window', 'document', 'navigator', 'MutationObserver', src);
  fn(g.window, g.document, g.navigator, undefined);
  const cam = await g.window.pdhCameraGate(g.document);
  await new Promise((r) => setTimeout(r, 5));
  return { cam, hidden: els.map((e) => e.hidden && e.style.display === 'none') };
}
const dev = (kinds) => ({ mediaDevices: { enumerateDevices: () => Promise.resolve(kinds.map((k) => ({ kind: k }))) } });

(async () => {
  let r = await run('ohne Kamera', { attr: true, secure: true, nav: dev(['audioinput', 'audiooutput']) });
  eq(r.hidden.join(), 'true,true', 'ohne Kamera versteckt');
  eq(r.cam, false, 'ohne Kamera Ergebnis');
  r = await run('mit Kamera', { attr: true, secure: true, nav: dev(['audioinput', 'videoinput']) });
  eq(r.hidden.join(), 'false,false', 'mit Kamera sichtbar');
  r = await run('unsicherer Kontext', { attr: true, secure: false, nav: dev(['videoinput']) });
  eq(r.hidden.join(), 'true,true', 'unsicherer Kontext versteckt');
  r = await run('Fehler', { attr: true, secure: true, nav: { mediaDevices: { enumerateDevices: () => Promise.reject(new Error('x')) } } });
  eq(r.hidden.join(), 'true,true', 'Fehler versteckt');
  r = await run('Wurf', { attr: true, secure: true, nav: { mediaDevices: { enumerateDevices: () => { throw new Error('x'); } } } });
  eq(r.hidden.join(), 'true,true', 'Ausnahme versteckt');
  r = await run('keine mediaDevices', { attr: true, secure: true, nav: {} });
  eq(r.hidden.join(), 'true,true', 'ohne mediaDevices versteckt');
  r = await run('Systembenutzer', { boot: { isSystemUser: true }, secure: true, nav: dev([]) });
  eq(r.hidden.join(), 'true,true', 'Systembenutzer ohne Kamera versteckt');
  r = await run('kein Terminal', { boot: { isSystemUser: false }, secure: false, nav: dev([]) });
  eq(r.hidden.join(), 'false,false', 'außerhalb des Terminals unverändert');
  r = await run('kein Terminal, Fehler', { secure: true, nav: {} });
  eq(r.hidden.join(), 'false,false', 'außerhalb des Terminals unverändert (2)');
  process.exit(fails ? 1 : 0);
})();
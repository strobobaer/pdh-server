// Browserprüfung von Schichtplan, HMI und Zeiterfassung im Assistentenrahmen (ohne Anmeldung, ohne Datenbank).
// Aufruf: node anzeige.js <vorschau-ordner> <bilder-ordner>   (Vorschau: PDH_TW_PREVIEW=<ordner> go test ./internal/web -run TestTerminalWizardAnzeigePreview)
// Prüft je Größe: Seite scrollt nicht, Fuß liegt ganz im Bild, keine Konsolenfehler. Edge über playwright-core (PW_DIR).
'use strict';
const fs = require('fs');
const path = require('path');
const staticDir = path.join(__dirname, '..', '..', '..', 'web', 'static');
const { chromium } = require(require.resolve('playwright-core', { paths: [process.env.PW_DIR || process.cwd()] }));
const [, , prev, shots] = process.argv;
fs.mkdirSync(shots, { recursive: true });
const SIZES = [[390, 844], [844, 390], [1366, 768]];
let bad = 0;
const fail = m => { bad++; console.error('FEHLER ' + m); };
(async () => {
  const browser = await chromium.launch({ channel: 'msedge' });
  for (const fn of ['schichtplan', 'hmi', 'zeit']) for (const v of ['hell', 'dunkel']) for (const [w, h] of SIZES) {
    const errs = [];
    const ctx = await browser.newContext({ viewport: { width: w, height: h } });
    const page = await ctx.newPage();
    page.on('console', m => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) errs.push(m.text()); });
    page.on('pageerror', e => errs.push(String(e)));
    const html = fs.readFileSync(path.join(prev, fn + '-' + v + '.html'), 'utf8');
    await page.route('**/*', r => {
      const p = new URL(r.request().url()).pathname, send = (b, t) => r.fulfill({ status: 200, contentType: t, body: b });
      if (p === '/terminal/assistent/' + fn) return send(html, 'text/html; charset=utf-8');
      if (p === '/terminal/terminal-wizard.js') return send(fs.readFileSync(path.join(staticDir, 'terminal-wizard.js')), 'text/javascript');
      if (p === '/terminal/terminal.js') return send(fs.readFileSync(path.join(staticDir, 'terminal.js')), 'text/javascript');
      const ui = /^\/vendor\/[^/]+\/ui\/(.+)$/.exec(p);
      if (ui && fs.existsSync(path.join(staticDir, 'ui', ui[1]))) return send(fs.readFileSync(path.join(staticDir, 'ui', ui[1])), p.endsWith('.js') ? 'text/javascript' : 'text/css');
      if (p.startsWith('/vendor/')) return send('', p.endsWith('.js') ? 'text/javascript' : 'text/css');
      if (p.includes('events')) return send('', 'text/event-stream');
      return send('{}', 'application/json');
    });
    await page.goto('http://t.test/terminal/assistent/' + fn, { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('[data-tw-q]', { state: 'attached' });
    await page.waitForTimeout(400);
    const m = await page.evaluate(() => {
      const over = el => !!el && (el.scrollHeight - el.clientHeight > 1 || el.scrollWidth - el.clientWidth > 1);
      const f = document.querySelector('.tw-foot'), b = f && f.getBoundingClientRect();
      return { q: document.querySelector('[data-tw-q]').textContent,
        scroll: over(document.documentElement) || over(document.querySelector('.tw-mid')) || over(document.querySelector('.tw-plan')),
        footOut: !b || b.bottom > innerHeight + 1 || b.right > innerWidth + 1 };
    });
    const label = fn + ' ' + v + ' ' + w + 'x' + h;
    if (m.scroll) fail(label + ': scrollt (' + m.q + ')');
    if (m.footOut) fail(label + ': Fuß nicht im Bild');
    errs.forEach(e => fail(label + ': Konsole ' + e));
    await page.screenshot({ path: path.join(shots, fn + '-' + v + '-' + w + 'x' + h + '.png') });
    await ctx.close();
  }
  await browser.close();
  console.log(bad ? bad + ' Fehler' : 'alles in Ordnung');
  process.exit(bad ? 1 : 0);
})();

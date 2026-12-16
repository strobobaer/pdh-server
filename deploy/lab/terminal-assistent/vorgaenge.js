// Browserprüfung des Vorgangs-Assistenten und des Prüfschritts bei 844 x 390 (ohne Anmeldung, ohne Datenbank).
// Aufruf: node vorgaenge.js <vorschau-ordner> <bilder-ordner>   (Vorschau: PDH_TW_PREVIEW=<ordner> go test ./internal/web -run TestTerminalWizardVorgPreview)
// Prüft je Größe und Schritt: nichts scrollt, Fuß und Eingabefeld liegen ganz im Bild, keine Konsolenfehler. Edge über playwright-core (PW_DIR).
'use strict';
const fs = require('fs');
const path = require('path');
const staticDir = path.join(__dirname, '..', '..', '..', 'web', 'static');
const { chromium } = require(require.resolve('playwright-core', { paths: [process.env.PW_DIR || process.cwd()] }));
const [, , prev, shots] = process.argv;
fs.mkdirSync(shots, { recursive: true });
const SIZES = [[320, 568], [390, 844], [844, 390], [1024, 600], [1366, 768]];
let bad = 0;
const fail = m => { bad++; console.error('FEHLER ' + m); };
const json = 'application/json; charset=utf-8';

async function open(browser, fn, variant, w, h, errs, pre) {
  const ctx = await browser.newContext({ viewport: { width: w, height: h } });
  const page = await ctx.newPage();
  page.on('console', m => { if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) errs.push(m.text()); });
  page.on('pageerror', e => errs.push(String(e)));
  const html = fs.readFileSync(path.join(prev, fn + '-' + (pre ? pre + '-' : '') + variant + '.html'), 'utf8');
  const lf = path.join(prev, fn + '-liste.json');
  const liste = fs.existsSync(lf) ? fs.readFileSync(lf) : '{}';
  await page.route('**/*', r => {
    const u = new URL(r.request().url()), p = u.pathname, send = (b, t) => r.fulfill({ status: 200, contentType: t, body: b });
    if (r.request().method() === 'POST') return send(JSON.stringify({ ok: true, message: 'Danke' }), json);
    if (p === '/terminal/assistent/' + fn) return send(html, 'text/html; charset=utf-8');
    if (p.endsWith('/liste')) return send(liste, json);
    if (p.endsWith('/detail')) return send(JSON.stringify({ desc: 'Die Pumpe ist laut und verliert Öl. Bitte prüfen.', canAct: true, canDone: true }), json);
    if (p.endsWith('/anlage')) return send(JSON.stringify({ can: true, texts: [], reasons: [], buttons: [] }), json);
    if (p === '/terminal/terminal-wizard.js') return send(fs.readFileSync(path.join(staticDir, 'terminal-wizard.js')), 'text/javascript');
    if (p === '/terminal/terminal.js') return send(fs.readFileSync(path.join(staticDir, 'terminal.js')), 'text/javascript');
    const ui = /^\/vendor\/[^/]+\/ui\/(.+)$/.exec(p);
    if (ui && fs.existsSync(path.join(staticDir, 'ui', ui[1]))) return send(fs.readFileSync(path.join(staticDir, 'ui', ui[1])), p.endsWith('.js') ? 'text/javascript' : 'text/css');
    if (p.startsWith('/vendor/')) return send('', p.endsWith('.js') ? 'text/javascript' : 'text/css');
    if (p.includes('events') || /event-stream/.test(r.request().headers().accept || '')) return send('', 'text/event-stream');
    return send('{}', json);
  });
  await page.goto('http://t.test/terminal/assistent/' + fn, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('[data-tw-q]');
  await page.waitForTimeout(300);
  return { ctx, page };
}

async function check(page, label, field) {
  const m = await page.evaluate(() => {
    const over = el => !!el && (el.scrollHeight - el.clientHeight > 1 || el.scrollWidth - el.clientWidth > 1);
    const vh = innerHeight, vw = innerWidth, r = s => { const e = document.querySelector(s); return e ? e.getBoundingClientRect() : null; };
    const f = r('.tw-foot'), fld = r('.tw-field input, .tw-field textarea');
    return {
      q: document.querySelector('[data-tw-q]').textContent,
      scroll: over(document.documentElement) || over(document.querySelector('.tw-mid')) || over(document.querySelector('.tw-grid')),
      footOut: !f || f.bottom > vh + 1 || f.right > vw + 1 || f.left < -1,
      fieldOut: fld ? (fld.bottom > vh + 1 || fld.top < -1 || fld.height < 60 || fld.bottom > r('.tw-mid').bottom + 1) : false,
      fieldH: fld ? Math.round(fld.height) : 0,
    };
  });
  if (m.scroll) fail(label + ': scrollt (' + m.q + ')');
  if (m.footOut) fail(label + ': Fuß nicht ganz im Bild (' + m.q + ')');
  if (field && m.fieldOut) fail(label + ': Eingabefeld nicht ganz sichtbar, Höhe ' + m.fieldH + ' (' + m.q + ')');
  return m;
}

(async () => {
  const browser = await chromium.launch({ channel: 'msedge' });
  for (const fn of ['vorgaenge', 'wartung']) for (const variant of ['dunkel', 'hell']) for (const [w, h] of SIZES) {
    const errs = [], tag = `${fn}-${variant}-${w}x${h}`;
    const { ctx, page } = await open(browser, fn, variant, w, h, errs);
    await check(page, tag + ' Vorgang');
    await page.screenshot({ path: path.join(shots, tag + '-1.png') });
    const tabs = await page.$$('.tw-tab');
    if (tabs.length > 1) { await tabs[1].click(); await page.waitForTimeout(150); await check(page, tag + ' Reiter 2'); }
    const tiles = await page.$$('.tw-tile:not([disabled])');
    await tiles[Math.min(2, tiles.length - 1)].click(); // möglichst der dritte Vorgang (offen: Starten)
    await page.waitForTimeout(700); // Sperre nach dem Schritt
    await check(page, tag + ' Aktion');
    await page.screenshot({ path: path.join(shots, tag + '-2.png') });
    const start = await page.$('.tw-tile[data-id="start"]:not([disabled]), .tw-tile[data-id="warten"]:not([disabled])');
    if (start) {
      await start.click(); await page.waitForTimeout(700);
      await check(page, tag + ' Personen');
      await page.screenshot({ path: path.join(shots, tag + '-3.png') });
    }
    if (errs.length) fail(tag + ': Konsole ' + errs.join(' | '));
    await ctx.close();
  }
  // Befund Paket 1: Prüfschritt (844 x 390 und weitere Größen) – das Feld „Kürzel/Name“ muss ganz sichtbar sein
  for (const [w, h] of SIZES) {
    const errs = [], tag = `pruefen-${w}x${h}`;
    const { ctx, page } = await open(browser, 'stoerung', 'dunkel', w, h, errs, 'ohne');
    let got = false;
    for (let i = 0; i < 10 && !got; i++) {
      if (/richtig/.test(await page.textContent('[data-tw-q]'))) { got = true; break; }
      const ta = await page.$('.tw-field textarea, .tw-field input');
      if (ta && !(await ta.inputValue())) await ta.fill('Test');
      const tile = await page.$('.tw-tile:not([disabled])');
      if (tile) { await tile.click(); await page.waitForTimeout(450); continue; }
      await page.click('[data-tw-next]'); await page.waitForTimeout(450);
    }
    if (!got) fail(tag + ': Prüfschritt nicht erreicht'); else { await check(page, tag, true); await page.screenshot({ path: path.join(shots, tag + '.png') }); }
    if (errs.length) fail(tag + ': Konsole ' + errs.join(' | '));
    await ctx.close();
  }
  await browser.close();
  console.log(bad ? bad + ' Befund(e)' : 'alles in Ordnung');
  process.exit(bad ? 1 : 0);
})();

// Browserprüfung des Terminal-Assistenten ohne Anmeldung und ohne Datenbank.
// Aufruf: node pruefung.js <vorschau-ordner> <bilder-ordner> [Funktion ...]
// Die Vorschau schreibt `PDH_TW_PREVIEW=<ordner> go test ./internal/web -run TestTerminalWizardPreview`
// (<fn>-<variante>.html und <fn>-anlage.json). Edge wird über playwright-core gesteuert; den Ordner mit
// node_modules nennt die Umgebungsvariable PW_DIR (sonst der aktuelle Ordner).
// Je Größe und Variante (Karte/ohne, hell/dunkel) geht das Skript alle Schritte durch und prüft je Schritt:
// kein Scrollen (html, .tw-mid, Raster), Kopf (.tw-head) ohne Überlauf, Kürzung und Ragen aus dem Bild, Fuß ganz im Bild,
// keine Konsolenfehler; ein Bild je Schritt. Das <meta viewport> bleibt ohne interactive-widget: es steht in der
// gemeinsamen Terminalseite (alle Modi), die Tastatur wird über visualViewport gelöst (TestTerminalWizardScriptBehaviour).
'use strict';
const fs = require('fs');
const path = require('path');
const root = path.resolve(__dirname, '..', '..', '..');
const staticDir = path.join(root, 'web', 'static');
const { chromium } = require(require.resolve('playwright-core', { paths: [process.env.PW_DIR || process.cwd()] }));

const SIZES = [[800, 480], [480, 800], [1024, 600], [600, 1024], [1280, 800], [1920, 1080], [820, 1180]];
const [, , prevDir, shotDir, ...only] = process.argv;
if (!prevDir || !shotDir) { console.error('Aufruf: node pruefung.js <vorschau-ordner> <bilder-ordner> [Funktion ...]'); process.exit(2); }
fs.mkdirSync(shotDir, { recursive: true });

const files = fs.readdirSync(prevDir);
const fns = files.filter(f => f.endsWith('-anlage.json')).map(f => f.replace(/-anlage\.json$/, '')).filter(f => !only.length || only.includes(f));
// Die Testfunktion „probe“ ist im ausgelieferten Skript nicht angemeldet: Prüfskript meldet sie wie testdata/terminal_wizard_dom.js an
const PROBE = `window.TW.register('probe',{read:true,steps:function(s,env){return env.pick?['pruefen']:['wo','pruefen']},submit:function(s){return{url:'/terminal/assistent/probe',fields:[['infra',s.infra]],files:[]}}});window.TW.start(document,window);`;

const mime = { '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8', '.json': 'application/json; charset=utf-8' };
const problems = [];
const problem = m => { problems.push(m); console.error('FEHLER ' + m); };

async function route(page, fn, html, anlage) {
  await page.route('**/*', r => {
    const req = r.request(), u = new URL(req.url()), p = u.pathname;
    const send = (body, type, status) => r.fulfill({ status: status || 200, contentType: type, body });
    if (req.method() === 'POST') return send(JSON.stringify({ ok: true, message: 'Danke' }), mime['.json']);
    if (p === '/terminal/assistent/' + fn) return send(html, 'text/html; charset=utf-8');
    if (p === '/terminal/assistent/' + fn + '/anlage') return send(anlage, mime['.json']);
    if (p === '/terminal/terminal-wizard.js') return send(fs.readFileSync(path.join(staticDir, 'terminal-wizard.js')), mime['.js']);
    if (p === '/terminal/terminal.js') return send(fs.readFileSync(path.join(staticDir, 'terminal.js')), mime['.js']);
    const ui = /^\/vendor\/[^/]+\/ui\/(.+)$/.exec(p);
    if (ui && fs.existsSync(path.join(staticDir, 'ui', ui[1]))) return send(fs.readFileSync(path.join(staticDir, 'ui', ui[1])), mime[path.extname(ui[1])] || 'text/plain');
    if (p.startsWith('/vendor/')) return send('', p.endsWith('.js') ? mime['.js'] : mime['.css']); // Symbole leer
    if (p === '/terminal/events' || /text\/event-stream/.test(req.headers().accept || '')) return send('', 'text/event-stream'); // auch der Kartendienst des Geräts
    if (p.startsWith('/terminal/card')) return send(JSON.stringify({ active: false }), mime['.json']);
    return send('{}', mime['.json']);
  });
}

// Maße je Schritt: nichts scrollt, der Fuß liegt ganz im Bild
async function measure(page) {
  return page.evaluate(() => {
    const h = document.documentElement, mid = document.querySelector('.tw-mid'), grid = document.querySelector('.tw-grid'), foot = document.querySelector('.tw-foot');
    const over = el => (el ? el.scrollHeight - el.clientHeight : 0) > 1 || (el ? el.scrollWidth - el.clientWidth : 0) > 1;
    const f = foot.getBoundingClientRect();
    // Kopf: nichts läuft über den Rand, nichts wird gekürzt (text-overflow), nichts ragt aus dem Bild
    const head = document.querySelector('.tw-head');
    const cut = [];
    if (head) {
      const hr = head.getBoundingClientRect();
      if (head.scrollWidth - head.clientWidth > 1) cut.push('.tw-head läuft über');
      if (hr.right > window.innerWidth + 1 || hr.left < -1) cut.push('.tw-head ragt aus dem Bild');
      for (const c of head.querySelectorAll('*')) {
        if (c.offsetParent === null) continue; // ausgeblendet
        const r = c.getBoundingClientRect();
        if (r.width > 0 && r.right > window.innerWidth + 1) cut.push((c.className || c.tagName) + ' ragt aus dem Bild');
        else if (c.children.length === 0 && c.scrollWidth - c.clientWidth > 1) cut.push((c.className || c.tagName) + ' gekürzt');
      }
    }
    return {
      head: cut,
      scroll: [over(h) && 'html', over(mid) && '.tw-mid', over(grid) && '.tw-grid', over(document.body) && 'body'].filter(Boolean),
      footIn: f.bottom <= window.innerHeight + 1 && f.top >= 0,
      // Fuß und jede sichtbare Taste darin liegen seitlich ganz im Bild und werden nicht gekürzt
      footSide: (() => {
        const bad = [];
        if (f.right > window.innerWidth + 1 || f.left < -1) bad.push('Fuß');
        if (foot.scrollWidth - foot.clientWidth > 1) bad.push('Fuß läuft über');
        for (const b of foot.querySelectorAll('button')) {
          if (b.offsetParent === null) continue;
          const r = b.getBoundingClientRect();
          if (r.width > 0 && (r.right > window.innerWidth + 1 || r.left < -1)) bad.push(b.textContent.trim() + ' ragt aus dem Bild');
          else if (r.width > 0 && b.scrollWidth - b.clientWidth > 1) bad.push(b.textContent.trim() + ' gekürzt');
        }
        return bad;
      })(),
      done: !document.querySelector('[data-tw-done]').hidden,
      q: (document.querySelector('[data-tw-q]') || {}).textContent,
    };
  });
}

// ein Schritt weiter: Taste (Blatt vor Unteranlagen) oder Text füllen, dann „Weiter“
// Kachel mit genau diesem Text antippen, bei Bedarf seitenweise blättern
async function tapByText(page, text) {
  for (let k = 0; k < 30; k++) {
    const hd = await page.evaluateHandle(t => [...document.querySelectorAll('.tw-tile')].find(x => x.textContent.trim() === t) || null, text);
    const el = hd.asElement();
    if (el) { await el.click(); return true; }
    const nb = await page.$('[data-tw-nextpage]:not(:disabled)');
    if (!nb) return false;
    await nb.click(); await page.waitForTimeout(450);
  }
  return false;
}

// Modus „nachtragen“ (Rüsten): im ersten Schritt nach „Wo?“ gezielt die Kachel „Nachtragen“ antippen
async function advance(page, mode) {
  if (mode === 'nachtragen') {
    const q = await page.$eval('[data-tw-q]', e => e.textContent);
    if (/gerüstet/.test(q) && (await tapByText(page, 'Nachtragen'))) return;
  }
  const tiles = await page.$$('.tw-tile');
  if (tiles.length) {
    const leaf = [];
    for (const t of tiles) if (!(await t.$('small'))) leaf.push(t);
    await (leaf[1] || leaf[0] || tiles[tiles.length - 1]).click(); // die erste Taste wählt die Ebene selbst, lieber eine Unteranlage
    return;
  }
  for (const f of await page.$$('.tw-field input, .tw-field textarea')) if (!(await f.inputValue())) await f.fill('Test');
  const next = await page.$('[data-tw-next]');
  if (next && !(await next.isDisabled())) await next.click();
}

(async () => {
  const browser = await chromium.launch({ channel: 'msedge', headless: true });
  let steps = 0;
  for (const fn of fns) {
    // TW_ANLAGE=lauf liest <fn>-anlage-lauf.json (z. B. Stillstand mit laufendem Stillstand), wenn es die Datei gibt
    const alt = process.env.TW_ANLAGE ? fn + '-anlage-' + process.env.TW_ANLAGE + '.json' : '';
    const anlage = fs.readFileSync(path.join(prevDir, alt && fs.existsSync(path.join(prevDir, alt)) ? alt : fn + '-anlage.json'), 'utf8');
    const variants = files.filter(f => f.startsWith(fn + '-') && f.endsWith('.html')).map(f => f.slice(fn.length + 1, -5));
    for (const variant of variants) {
      const html = fs.readFileSync(path.join(prevDir, fn + '-' + variant + '.html'), 'utf8');
      for (const mode of fn === 'rusten' ? ['', 'nachtragen'] : [''])
      for (const [w, h] of SIZES) {
        const ctx = await browser.newContext({ viewport: { width: w, height: h }, hasTouch: true });
        const page = await ctx.newPage();
        page.setDefaultTimeout(8000);
        const errs = [];
        page.on('console', m => { if (m.type() === 'error') errs.push(m.text()); });
        page.on('pageerror', e => errs.push('PE ' + e.message));
        await route(page, fn, html, anlage);
        if (fn === 'probe') await page.addInitScript(() => { window.TW_MANUAL = true; });
        await page.goto('http://tw.test/terminal/assistent/' + fn, { waitUntil: 'load' });
        if (fn === 'probe') await page.evaluate(PROBE);
        const tag = fn + (mode ? '-' + mode : '') + '-' + variant + '-' + w + 'x' + h;
        let sawAdd = false;
        for (let i = 0; i < 14; i++) {
          await page.waitForTimeout(450); // länger als die Sperre nach einem Schritt vorwärts (400 ms)
          const m = await measure(page);
          steps++;
          if (/nachgetragen/.test(m.q || '')) sawAdd = true;
          if (m.head.length) problem(tag + ' Schritt ' + i + ' (' + m.q + '): Kopf ' + m.head.join('; '));
          if (m.scroll.length) problem(tag + ' Schritt ' + i + ' (' + m.q + '): scrollt ' + m.scroll.join(','));
          if (!m.footIn) problem(tag + ' Schritt ' + i + ' (' + m.q + '): Fuß nicht ganz im Bild');
          if (m.footSide.length) problem(tag + ' Schritt ' + i + ' (' + m.q + '): Fuß seitlich ' + m.footSide.join('; '));
          await page.screenshot({ path: path.join(shotDir, tag + '-' + String(i).padStart(2, '0') + '.png') });
          if (m.done) break;
          await advance(page, mode);
        }
        if (mode === 'nachtragen' && !sawAdd && fns.includes('rusten')) problem(tag + ': Weg „Nachtragen“ nicht erreicht');
        errs.forEach(e => problem(tag + ' Konsole: ' + e));
        await ctx.close();
      }
    }
  }
  // Bildschirmtastatur bei 480 px Breite: Textschritt von Störung und Ticket mit (a) verkleinertem Fenster 480x240 und (b) hochkant
  // 480x800 mit nur auf 240 px verkleinerter sichtbarer Fläche (visualViewport, wie Chrome auf Android). Fuß ganz im sichtbaren
  // Bereich (auch seitlich) und das Textfeld zeigt mindestens eine Zeile.
  for (const fn of fns.filter(f => f === 'stoerung' || f === 'ticket')) {
    for (const variant of ['ohne-hell', 'karte-dunkel', 'einzeln-dunkel']) {
      if (!fs.existsSync(path.join(prevDir, fn + '-' + variant + '.html'))) continue;
      const html = fs.readFileSync(path.join(prevDir, fn + '-' + variant + '.html'), 'utf8');
      const anlage = fs.readFileSync(path.join(prevDir, fn + '-anlage.json'), 'utf8');
      for (const kb of ['fenster', 'visualviewport']) {
        const ctx = await browser.newContext({ viewport: { width: 480, height: 800 }, hasTouch: true });
        const page = await ctx.newPage();
        page.setDefaultTimeout(8000);
        const errs = [];
        page.on('console', m => { if (m.type() === 'error') errs.push(m.text()); });
        page.on('pageerror', e => errs.push('PE ' + e.message));
        await route(page, fn, html, anlage);
        // eigene visualViewport-Attrappe, deren Höhe der Test steuert
        if (kb === 'visualviewport') await page.addInitScript(() => {
          const l = [];
          window.__vv = { height: window.innerHeight, width: window.innerWidth, addEventListener: (t, f) => { if (t === 'resize') l.push(f); }, set: h => { window.__vv.height = h; l.forEach(f => f()); } };
          Object.defineProperty(window, 'visualViewport', { value: window.__vv, configurable: true });
        });
        await page.goto('http://tw.test/terminal/assistent/' + fn, { waitUntil: 'load' });
        await page.waitForTimeout(500);
        const tag = 'kb-' + fn + '-' + variant + '-480-' + kb;
        for (let k = 0; k < 8 && !(await page.$('.tw-field textarea, .tw-field input')); k++) {
          const own = page.locator('.tw-tile', { hasText: 'Eigener Text' });
          if (await own.count()) await own.first().click(); else await page.locator('.tw-tile').first().click();
          await page.waitForTimeout(500);
        }
        if (kb === 'fenster') await page.setViewportSize({ width: 480, height: 240 });
        else await page.evaluate(() => window.__vv.set(240));
        await page.waitForTimeout(600);
        const visH = 240;
        const m = await page.evaluate(vh => {
          const foot = document.querySelector('.tw-foot'), f = document.querySelector('.tw-field textarea, .tw-field input');
          const inV = r => r.top >= -1 && r.bottom <= vh + 1 && r.left >= -1 && r.right <= window.innerWidth + 1;
          const bad = [];
          for (const b of foot.querySelectorAll('button')) { if (b.offsetParent === null) continue; const r = b.getBoundingClientRect(); if (r.width > 0 && !inV(r)) bad.push(b.textContent.trim() + ' nicht ganz im sichtbaren Bereich'); else if (r.width > 0 && b.scrollWidth - b.clientWidth > 1) bad.push(b.textContent.trim() + ' gekürzt'); }
          const fr = f.getBoundingClientRect(), top = Math.max(fr.top, 0), bottom = Math.min(fr.bottom, foot.getBoundingClientRect().top, vh);
          return { bad, fieldVisible: Math.round(bottom - top), kb: document.body.classList.contains('tw-kb'), h: document.body.style.getPropertyValue('--tw-h') };
        }, visH);
        steps++;
        await page.screenshot({ path: path.join(shotDir, tag + '.png') });
        m.bad.forEach(b => problem(tag + ': ' + b));
        if (m.fieldVisible < 28) problem(tag + ': Textfeld zeigt nur ' + m.fieldVisible + ' px (mindestens eine Zeile erwartet)');
        errs.forEach(e => problem(tag + ' Konsole: ' + e));
        await ctx.close();
      }
    }
  }
  await browser.close();
  console.log(steps + ' Schritte geprüft, ' + problems.length + ' Befunde');
  process.exit(problems.length ? 1 : 0);
})().catch(e => { console.error(e); process.exit(2); });

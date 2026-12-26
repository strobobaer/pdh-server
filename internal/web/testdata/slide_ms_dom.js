// Meilensteinfolie im Player (TestSlideMilestonesFreshOnShow): Sie wird erst nach erfolgreichem Neuladen
// gezeigt und bei einem Fehler übersprungen. Aufruf: node slide_ms_dom.js <pdh-slides.js>.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const out = [];
const flush = async () => { for (let i = 0; i < 8; i++) await new Promise(r => setImmediate(r)); };

function node(tag) {
  let own = '';
  return {
    tagName: tag, children: [], style: {}, dataset: {}, className: '',
    appendChild(c) { this.children.push(c); return c; },
    get textContent() { return own + this.children.map(c => c.textContent).join('|'); },
    set textContent(v) { own = String(v); this.children = []; },
    setAttribute() {}, addEventListener() {}, removeEventListener() {},
  };
}

async function run(name, answer, want) {
  const fetches = [];
  const window = { addEventListener() {}, removeEventListener() {} };
  const document = { createElement: node, createElementNS: (_, t) => node(t), createTextNode: s => { const n = node('#'); n.textContent = s; return n; } };
  const fetch = () => new Promise((resolve, reject) => fetches.push({ resolve, reject }));
  const noTimer = () => 0;
  new Function('window', 'document', 'navigator', 'fetch', 'setTimeout', 'setInterval', 'clearTimeout', 'clearInterval', script)(
    window, document, { onLine: true }, fetch, noTimer, noTimer, () => {}, () => {});
  const stage = node('div');
  const text = { id: 't', kind: 'text', title: 'HALLO' };
  const ms = n => ({ id: 'm', kind: 'milestones', title: 'MS', ms: { items: [{ name: n, date: '01.01.2027' }] } });
  const ok = doc => ({ ok: true, status: 200, redirected: false, json: async () => doc });
  const player = window.pdhSlides.mount(stage, { url: '/slides.json' });
  fetches.shift().resolve(ok({ version: '1', slides: [text, ms('ALT')] }));
  await flush();
  player.next();
  if (stage.textContent.includes('ALT')) out.push(name + ': alter Stand vor dem Neuladen gezeigt');
  const f = fetches.shift();
  if (!f) { out.push(name + ': kein Neuladen beim Erscheinen'); return; }
  answer(f, ok, { text, ms });
  await flush();
  const shown = stage.textContent;
  if (!shown.includes(want) || shown.includes('ALT')) out.push(name + ': gezeigt wird "' + shown + '", erwartet ' + want);
}

(async () => {
  await run('neu geladen', (f, ok, s) => f.resolve(ok({ version: '2', slides: [s.text, s.ms('NEU')] })), 'NEU');
  await run('unverändert', (f, ok, s) => f.resolve(ok({ version: '1', slides: [s.text, s.ms('GLEICH')] })), 'GLEICH');
  await run('Netzfehler', f => f.reject(new TypeError('Failed to fetch')), 'HALLO');
  await run('Serverfehler', f => f.resolve({ ok: false, status: 500, redirected: false }), 'HALLO');
  await run('Freigabe zurückgenommen', (f, ok, s) => f.resolve(ok({ version: '3', slides: [s.text] })), 'HALLO');
  if (out.length) console.log(out.join('\n'));
})();

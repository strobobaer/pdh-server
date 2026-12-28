// Fingerfläche des Lageplans (TestSitePlanTouchScript). Aufruf: node siteplan_touch_dom.js <pdh-siteplan.js>
'use strict';
const dom = require('./script_dom.js');
const fails = [];
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(what + ': ' + got + ' – erwartet: ' + want); };
const S = { w: 400, h: 200 }; // Fläche; das Bild (1000 × 500) passt genau hinein
Object.defineProperty(dom.Node.prototype, 'clientWidth', { configurable: true, get() { return this.classList.contains('spt') ? S.w : 0; } });
Object.defineProperty(dom.Node.prototype, 'clientHeight', { configurable: true, get() { return this.classList.contains('spt') ? S.h : 0; } });
Object.defineProperty(dom.Node.prototype, 'offsetWidth', { configurable: true, get() { return this.classList.contains('spt') ? S.w + 2 * S.b : this.classList.contains('sp-tag') ? 50 : 0; } });
Object.defineProperty(dom.Node.prototype, 'offsetHeight', { configurable: true, get() { return this.classList.contains('spt') ? S.h + 2 * S.b : 20; } });
Object.defineProperty(dom.Node.prototype, 'clientLeft', { configurable: true, get() { return this.classList.contains('spt') ? S.b : 0; } });
Object.defineProperty(dom.Node.prototype, 'clientTop', { configurable: true, get() { return this.classList.contains('spt') ? S.b : 0; } });
// das Maß der Seite schließt den Rahmen ein, clientWidth/clientHeight nicht
dom.Node.prototype.getBoundingClientRect = function () { return { left: 10, top: 20, width: (S.w + 2 * S.b) * S.f, height: (S.h + 2 * S.b) * S.f }; };
S.f = 1; S.b = 0;
const { body, document } = dom.open('<div id="box"></div>');
document.createElementNS = (ns, t) => new dom.Node(t);
global.window = { document };
require(require('path').resolve(process.argv[2]));
const w = global.window;

const box = (x, y, bw, bh) => [[x, y], [x + bw, y], [x + bw, y + bh], [x, y + bh]];
const area = (id, pts, action) => ({ id, name: id, points: pts, action: action || 'pick' });

// ---- Treffer ----
const hits = (as, x, y, rects) => w.pdhSitePlanHit(as, x, y, 400, 200, rects).map(a => a.id).join(',');
const big = area('gross', box(0, 0, .5, .5)), nb = area('nachbar', box(.5, 0, .5, .5)); // 200 × 100 px, Kante bei 200
eq('innen', hits([big, nb], 100, 50), 'gross');
eq('knapp neben der Kante', hits([big, nb], 199, 50), 'gross');
eq('große Fläche ohne Rand', hits([big], 202, 50), '');
const dot = area('klein', box(.75, .75, .02, .04)); // 8 × 8 px bei (300, 150): Rand 18 px
eq('klein: Rand', hits([dot], 285, 154), 'klein');
eq('klein: außerhalb des Randes', hits([dot], 275, 154), '');
const strip = area('schmal', box(.1, .5, .6, .03)); // 240 × 6 px: Rand 19 px nur quer dazu
eq('schmal: Rand', hits([strip], 150, 85), 'schmal');
eq('schmal: zu weit', hits([strip], 150, 75), '');
eq('Überlappung', hits([big, area('darin', box(.1, .1, .1, .1))], 60, 30), 'gross,darin');
eq('gesperrt zählt nicht', hits([area('aus', box(0, 0, 1, 1), 'none')], 50, 50), '');
eq('zwei Flächen derselben Anlage', hits([big, area('gross', box(0, 0, .3, .3))], 20, 20), 'gross');
eq('Beschriftung', hits([dot], 330, 150, { klein: [{ x: 320, y: 140, w: 50, h: 20 }] }), 'klein');
eq('L-Form: die Ecke gehört nicht dazu', hits([area('l', [[0, 0], [1, 0], [1, .3], [.3, .3], [.3, 1], [0, 1]])], 300, 150), '');

// ---- Einpassen ----
const fit = (...a) => { const r = w.pdhSitePlanFit(...a); return [r.w, r.h, r.x, r.y].map(Math.round).join(' '); };
eq('eingepasst', fit(400, 200, 1000, 500, 1, 0, 0), '400 200 0 0');
eq('hochkant mittig', fit(400, 200, 500, 500, 1, 0, 0), '200 200 100 0');
eq('vergrößert, kein leerer Rand', fit(400, 200, 1000, 500, 2, 50, -500), '800 400 0 -200');

// ---- Bedienung ----
const v = { image: '/b', w: 1000, h: 500, areas: [big, nb, dot, area('darin', box(.1, .1, .1, .1)), area('zu', box(.5, .6, .2, .3), 'none')] };
const show = (opts, view) => {
  const c = document.getElementById('box');
  c.textContent = '';
  const got = [];
  const t = w.pdhSitePlanTouch(c, view || v, a => got.push(a.id), opts);
  c.appendChild(t.bar);
  const world = c.querySelector('.spt-world');
  const ev = (type, x, y, id) => world.fire(type, { pointerId: id || 1, clientX: 10 + (x + S.b) * S.f, clientY: 20 + (y + S.b) * S.f, button: 0 });
  const tap = (x, y) => { ev('pointerdown', x, y); ev('pointerup', x, y); };
  return { c, got, world, ev, tap, t, ask: () => c.querySelector('.spt-ask'), btn: s => c.querySelectorAll('button').find(b => b.textContent === s) };
};
let p = show();
p.tap(300, 40);
eq('Tipp wählt', p.got.join(), 'nachbar');
p.tap(240, 150);
eq('gesperrte Fläche: nichts', p.got.join(), 'nachbar');
p.tap(60, 30);
eq('Überlappung fragt', p.ask() && p.ask().querySelectorAll('button').map(b => b.textContent).join('|'), 'gross|darin|Abbrechen');
p.btn('Abbrechen').click();
eq('abgebrochen', p.ask() + ' ' + p.got.join(), 'null nachbar');
p.tap(60, 30);
p.ask().querySelectorAll('button')[1].click();
eq('gewählt aus der Nachfrage', p.ask() + ' ' + p.got.join(), 'null nachbar,darin');
// wackelnder Finger bleibt ein Tipp, Wischen nicht
p.ev('pointerdown', 300, 40); p.ev('pointermove', 306, 44); p.ev('pointerup', 306, 44);
eq('Wackeln', p.got.length, 3);
p.ev('pointerdown', 300, 40); p.ev('pointermove', 340, 44); p.ev('pointermove', 300, 40); p.ev('pointerup', 300, 40);
eq('Wischen wählt nicht', p.got.length, 3);
p.ev('pointerdown', 300, 40); p.ev('pointercancel', 300, 40);
eq('abgebrochene Berührung', p.got.length, 3);
// Tastatur: die Beschriftung ist ein Knopf
p.world.querySelectorAll('.sp-tag').find(b => b.textContent === 'klein').click();
eq('Tastatur', p.got[3], 'klein');

// zwei Finger vergrößern um ihre Mitte, danach kein Tipp
const pos = {};
p = show({ pos });
eq('Tasten am Anfang', p.btn('−').disabled + ' ' + p.btn('Ganz').disabled + ' ' + p.btn('+').disabled, 'true true false');
p.ev('pointerdown', 150, 100, 1); p.ev('pointerdown', 250, 100, 2);
p.ev('pointermove', 100, 100, 1); p.ev('pointermove', 300, 100, 2);
p.ev('pointerup', 100, 100, 1); p.ev('pointerup', 300, 100, 2);
eq('zwei Finger', [pos.k, pos.x, pos.y].map(Math.round).join(' '), '2 -200 -100');
eq('kein Tipp nach zwei Fingern', p.got.length, 0);
// vergrößert: ein Finger schiebt, der Tipp trifft die verschobene Stelle
p.ev('pointerdown', 200, 100); p.ev('pointermove', 360, 180); p.ev('pointerup', 360, 180);
eq('geschoben', [pos.x, pos.y].map(Math.round).join(' '), '-40 -20');
p.tap(300, 100); // Bildpunkt (340, 120) von 800 × 400 = (170, 60) von 400 × 200
eq('Tipp vergrößert', p.got.join(), 'gross');
// neu gezeichnet: der Ausschnitt bleibt; „Ganz“ setzt zurück
p = show({ pos });
eq('Ausschnitt bleibt', p.world.style.width, '800px');
p.btn('Ganz').click();
eq('Ganz', p.world.style.width + ' ' + p.btn('Ganz').disabled, '400px true');
for (let i = 0; i < 9; i++) p.btn('+').click();
eq('größte Stufe', pos.k + ' ' + p.btn('+').disabled, '8 true');
// Rad: auf rollender Seite nur mit Strg
p = show({ page: true, pos: {} });
p.world.fire('wheel', { deltaY: -1, clientX: 10, clientY: 20 });
eq('Rad rollt die Seite', p.world.style.width, '400px');
p.world.fire('wheel', { deltaY: -1, clientX: 10, clientY: 20, ctrlKey: true });
eq('Strg + Rad', p.world.style.width, '500px');
// vergrößerte Oberfläche (--ui-scale)
S.f = 1.5;
p = show();
p.tap(300, 40);
eq('mit Oberflächen-Zoom', p.got.join(), 'nachbar');
// Rahmen der Fläche: gerechnet wird ab der Innenkante, sonst träfe der Tipp nahe der Kante die Nachbarfläche
S.b = 20;
for (S.f of [1, 1.5]) {
  p = show(null, { image: '/b', w: 1000, h: 500, areas: [big, nb] });
  p.tap(195, 40); p.tap(205, 40); p.tap(5, 5); p.tap(395, 95);
  eq('Rahmen, Faktor ' + S.f, p.got.join(), 'gross,nachbar,gross,nachbar');
}
S.f = 1; S.b = 0;
// verdeckte Beschriftung: der Tipp nennt den Namen, bevor er wählt
p = show({ on: 'a' }, { image: '/b', w: 1000, h: 500, areas: [area('a', box(.4, .2, .1, .2)), area('b', box(.5, .2, .12, .2))] });
eq('zweite Beschriftung tritt zurück', p.world.querySelectorAll('.sp-tag').map(t => t.classList.contains('is-under')).join(), 'false,true');
eq('gewählte Fläche', p.world.querySelectorAll('polygon').map(x => x.getAttribute('class')).join('|'), 'sp-area is-sel|sp-area');
p.tap(240, 60);
eq('verdeckt: Nachfrage', p.got.length + ' ' + (p.ask() ? p.ask().querySelectorAll('button').map(b => b.textContent).join('|') : ''), '0 b|Abbrechen');

// kleine Fläche: Beschriftung darunter; der nachgereichte Klick des Browsers wird geschluckt
p = show();
eq('Beschriftung unter der kleinen Fläche', p.world.querySelectorAll('.sp-tag').map(t => t.style.marginTop).join(), '0px,0px,17px,23px,0px');
eq('kein Klick hinterher', p.world.fire('touchend', { cancelable: true }).prevented, 'true');

// auf einer rollenden Seite: Höhe nach dem freien Bereich, gerollt wird nur dieser
const host = document.getElementById('box'), room = h => { host.high = h; const r = show({ page: true, pos: {} }); return r.c.querySelector('.spt').style['--spt-h']; };
dom.Node.prototype.nodeType = 1; Object.defineProperty(dom.Node.prototype, 'parentNode', { configurable: true, get() { return this.parent; } });
const mkNode = document.createElement;
document.createElement = t => { const n = mkNode.call(document, t); n.style.setProperty = (k, v) => { n.style[k] = v; }; return n; };
w.getComputedStyle = n => ({ overflowY: n === host ? 'auto' : 'hidden' });
Object.defineProperty(dom.Node.prototype, 'scrollHeight', { configurable: true, get() { return this === host ? 2000 : 0; } });
const wasHigh = Object.getOwnPropertyDescriptor(dom.Node.prototype, 'clientHeight').get;
Object.defineProperty(dom.Node.prototype, 'clientHeight', { configurable: true, get() { return this === host ? host.high : wasHigh.call(this); } });
eq('Höhe', [room(330), room(280), room(1200)].join(' '), '180px 170px 520px');
host.scrollTop = 100;
document.createElement = mkNode;
const inner = { parentNode: host, getBoundingClientRect: () => ({ top: 320 }) };
w.pdhSitePlanShow(inner);
eq('gerollt', host.scrollTop, 392); // 100 + (320 − 20) − 8
delete w.getComputedStyle;

// ---- Auswahlbaustein mit Terminalmenge ----
const tree = w.pdhSitePlanTree([{ id: 'r', name: 'Linie' }, { id: 'x', name: 'Presse', parent: 'r' }, { id: 'y', name: 'Ofen', parent: 'r' }, { id: 'z', name: 'Fremd', parent: 'weg' }], 'r');
eq('Baum', JSON.stringify(tree), '[{"id":"r","name":"Linie","children":[{"id":"x","name":"Presse","children":[]},{"id":"y","name":"Ofen","children":[]}]}]');
const plans = [{ node: 'r', image: '/r', w: 1000, h: 500, areas: [{ target: 'x', points: box(0, 0, .5, 1) }] }];
eq('bereit nur mit Wurzel', w.pdhSitePlanReady(plans) + ' ' + w.pdhSitePlanReady(plans, 'r') + ' ' + w.pdhSitePlanReady([], 'r'), 'false true false');
eq('Prüfung statt Arten', JSON.stringify(w.pdhSitePlanView(tree, plans, 'r', n => n.id === 'y').areas.map(a => a.action).concat(w.pdhSitePlanView(tree, plans, 'r', n => n.id === 'y').rest.map(a => a.action))), '["none","pick"]');
const pick = (tr, pl, o, focus, types) => {
  const c = document.getElementById('box'), got = [];
  c.ownerDocument = document;
  c.textContent = '';
  w.pdhSitePlan(c, tr, pl, n => got.push(n.id), types || [], focus || '', o);
  return { c, got, crumbs: () => c.querySelector('.sp-crumbs').querySelectorAll('button').map(b => b.textContent).join('|') };
};
// nicht Wählbares hat keinen Namen und keine Ebene; wer Wählbares unter sich hat, bleibt der Weg dorthin
const nested = [{ id: 'r', name: 'Linie', children: [{ id: 'x', name: 'Presse', children: [{ id: 'x1', name: 'Pumpe', children: [] }] }, { id: 'y', name: 'Ofen', children: [{ id: 'y1', name: 'Brenner', children: [] }] }, { id: 'z', name: 'Lager', children: [] }] }];
const only = w.pdhSitePlanView(nested, [{ node: 'r', image: '/r', areas: [{ target: 'x', points: box(0, 0, .5, 1) }, { target: 'y', points: box(.5, 0, .5, 1) }] }], 'r', n => n.id === 'x1');
eq('nur Wählbares mit Namen', only.areas.map(a => a.name + ':' + a.action).join('|') + ' / ' + only.rest.map(a => a.name).join(), 'Presse:open|:none / ');
p = show(null, Object.assign({ w: 1000, h: 500 }, only));
eq('Fläche ohne Beschriftung', p.world.querySelectorAll('.sp-tag').length + ' ' + p.world.querySelectorAll('polygon').length, '1 2');
p.tap(300, 100);
eq('und ohne Wirkung', p.got.length, 0);
const wide = [{ id: 'werk', name: 'Werk', children: tree.concat([{ id: 'f', name: 'Fremd', children: [] }]) }];
let q = pick(wide, plans, { touch: true, root: 'r', start: 'r' });
eq('keine Ebene über der Wurzel', q.crumbs(), 'Linie|Diese auswählen');
eq('Fingerfläche und Leiste', !!q.c.querySelector('.spt') + ' ' + q.c.querySelectorAll('.spt-btn').length, 'true 3');
eq('ohne Fläche', q.c.querySelectorAll('.sp-rest button').map(b => b.textContent).join('|'), 'Ofen');
// nur eine Unteranlage hat einen Plan: gleich dort; mehrere: Auswahl
const planX = { node: 'x', image: '/x', w: 10, h: 5, areas: [{ target: 'x1', points: box(0, 0, 1, 1) }] }, planY = { node: 'y', image: '/y', w: 10, h: 5, areas: [{ target: 'y1', points: box(0, 0, 1, 1) }] };
q = pick(nested, [planX], { touch: true, root: 'r', start: 'r' }, 'r');
eq('einziger Plan', q.crumbs() + ' ' + !!q.c.querySelector('.spt'), 'Linie|Presse|Diese auswählen true');
q = pick(nested, [planX, planY], { touch: true, root: 'r', start: 'r' }, 'r');
eq('mehrere Pläne', q.c.querySelectorAll('.sp-plans button').map(b => b.textContent).join('|') + ' ' + q.c.querySelector('.spt'), 'Presse|Ofen null');
q.c.querySelectorAll('.sp-plans button')[1].click();
eq('Plan geöffnet', q.crumbs() + ' ' + !!q.c.querySelector('.spt'), 'Linie|Ofen|Diese auswählen true');
// zur Auswahl stehen nur Pläne mit einem wählbaren Ziel; bleibt einer, gleich dieser, bleibt keiner, die Liste
const some = ok => { q = pick(nested, [planX, planY], { touch: true, root: 'r', start: 'r' }, 'r', n => ok.includes(n.id)); return q.crumbs() + ' ' + !!q.c.querySelector('.spt') + ' ' + q.c.querySelectorAll('.sp-plans button').length; };
eq('ein Plan mit wählbarem Ziel', some(['y1', 'z']), 'Linie|Ofen true 0');
eq('beide', some(['x1', 'y1']), 'Linie false 2');
eq('keiner', some(['z']) + ' ' + q.c.querySelectorAll('.sp-rest button').map(b => b.textContent), 'Linie false 0 Lager');
q = pick(wide, plans.concat([{ node: '', image: '/h', w: 10, h: 5, areas: [{ target: 'r', points: box(0, 0, 1, 1) }] }]), { touch: true, root: 'r', start: '', top: 'Halle' });
eq('Plan darüber', q.crumbs(), 'Halle');
q = pick(wide, [{ node: '', image: '/g', areas: [{ target: 'werk', points: box(0, 0, 1, 1) }] }]);
eq('ohne Terminal wie bisher', q.crumbs() + ' ' + !!q.c.querySelector('.sp-canvas') + ' ' + q.c.querySelector('.spt'), 'Gelände true null');
q.c.querySelector('polygon').click();
eq('Klick auf die Fläche', q.crumbs(), 'Gelände|Werk|Diese auswählen');

if (fails.length) { console.error(fails.join('\n')); process.exit(1); }
console.log('ok');

// Zeitplan (pdh-milestones.js) und Rückfrage „freier Tag“ (pdh-duedate.js) zusammen: Raute auf einen Samstag verschieben.
const fs = require('fs'), assert = require('assert');
const listeners = {}, calls = [];
const on = (n, f) => { (listeners[n] = listeners[n] || []).push(f); };
const fire = (n, e) => (listeners[n] || []).forEach((f) => f(e));
const url = '/projects/p/milestones/m/status';

const attrs = { 'data-msp-mark': 'm', 'data-msp-date': '2027-01-27', 'data-msp-url': url };
let tip = null;
const planEl = {
  id: 'ms-plan', getAttribute: (n) => ({ 'data-from': '2027-01-01', 'data-days': '100' }[n] || ''),
  querySelector: (s) => (s.indexOf('data-msp-mark') > 0 ? mark : null),
};
const mark = {
  style: {}, getAttribute: (n) => attrs[n] || null,
  closest: (s) => (s === '[data-msp-mark]' ? mark : s === '[data-msp]' ? planEl : null),
  parentNode: { querySelector: () => tip, appendChild: (t) => { tip = t; } },
};
let dialog;
function element(tag) {
  const el = { tag, style: {}, on: {}, kids: [], setAttribute() {}, appendChild(c) { this.kids.push(c); }, focus() {}, remove() { tip = null; },
    addEventListener(n, f) { this.on[n] = f; }, showModal() { dialog = this; }, close() { this.on.close(); } };
  return el;
}
const body = { appendChild() {} };
global.CustomEvent = class { constructor(type, o) { this.type = type; this.detail = o.detail; } };
global.document = {
  body, activeElement: null, addEventListener: on, createElement: element, contains: () => false,
  querySelectorAll: () => [], getElementById: (id) => (id === 'ms-plan' ? planEl : null), dispatchEvent: (e) => fire(e.type, e),
};
global.window = { addEventListener() {}, htmx: { ajax: (verb, path, o) => calls.push({ verb, path, o }), trigger: () => calls.push('trigger') } };
eval(fs.readFileSync(process.argv[2], 'utf8'));
eval(fs.readFileSync(process.argv[3], 'utf8'));

const key = (k) => fire('keydown', { target: mark, key: k, shiftKey: false, preventDefault() {} });
const wait = () => new Promise((r) => setTimeout(r, 10));
// wie htmx: ohne Auslöser ist elt der body, der Server antwortet mit der Rückfrage
async function refuse(button) {
  const sent = calls[calls.length - 1];
  let stopped = false;
  fire('htmx:beforeOnLoad', {
    preventDefault: () => { stopped = true; },
    detail: { elt: body, etc: { swapOverride: sent.o.swap },
      requestConfig: { verb: 'post', path: sent.path, target: planEl, unfilteredParameters: sent.o.values },
      xhr: { status: 409, getResponseHeader: (h) => (h === 'X-PDH-Free-Day'
        ? encodeURIComponent(JSON.stringify({ day: '2027-01-30', suggest: '2027-01-29', message: 'Samstag' })) : null) } },
  });
  assert(stopped, 'Rückfrage nicht erkannt');
  const bar = dialog.kids[dialog.kids.length - 1];
  bar.kids[button].on.click();
  await wait();
}
const old = 26 + '%';
(async () => {
  for (const [button, answer] of [[1, 'keep'], [2, 'use=2027-01-29']]) {
    calls.length = 0;
    key('ArrowRight'); key('ArrowRight'); key('ArrowRight'); key('Enter');
    assert.strictEqual(calls.length, 1);
    await refuse(button);
    assert.strictEqual(calls.length, 2, answer + ': Anfrage nicht wiederholt');
    const c = calls[1];
    assert.strictEqual(c.path, url);
    assert.strictEqual(c.verb, 'post');
    assert.strictEqual(c.o.swap, 'outerHTML');
    assert.strictEqual(c.o.target, planEl);
    assert.strictEqual(c.o.values.forecast_date, '2027-01-30');
    assert.deepStrictEqual(c.o.headers, { 'X-PDH-Free-Day-Answer': answer });
    fire('htmx:beforeSwap', { detail: { target: planEl } });
  }
  calls.length = 0;
  key('ArrowRight'); key('ArrowRight'); key('ArrowRight'); key('Enter');
  assert.notStrictEqual(mark.style.left, old);
  await refuse(0);
  assert.strictEqual(calls.length, 1, 'Abbruch darf nichts senden');
  assert.strictEqual(mark.style.left, old, 'Raute nach dem Abbruch: ' + mark.style.left);
  // ein späterer Aufruf ohne Auslöser trägt keine alte Antwort
  const headers = {};
  fire('htmx:configRequest', { detail: { elt: body, headers } });
  assert.deepStrictEqual(headers, {});
})().catch((e) => { console.error(e.message); process.exit(1); });

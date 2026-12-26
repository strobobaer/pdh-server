// Planer-Formular (pdh-duedate.js): Ablehnungen erscheinen als Meldung, die Seite wird nicht neu geladen.
const fs = require('fs'), assert = require('assert');
const listeners = {}, log = [];
global.document = { addEventListener: (n, f) => { (listeners[n] = listeners[n] || []).push(f); }, querySelectorAll: () => [] };
let response;
global.window = {
  fetch: () => Promise.resolve(response),
  alert: (t) => log.push('alert ' + t),
  location: { assign: (u) => log.push('assign ' + u), reload: () => log.push('reload') },
};
global.FormData = class { constructor() { return []; } };
eval(fs.readFileSync(process.argv[2], 'utf8'));

function submit() {
  const form = { getAttribute: () => '/planner/maintenance/x', submit: () => log.push('submit') };
  listeners.submit.forEach((f) => f({ target: form, defaultPrevented: false, preventDefault() {} }));
  return new Promise((r) => setTimeout(r, 20));
}
(async () => {
  for (const [status, text] of [[409, 'Gesperrt'], [403, 'Keine Berechtigung'], [500, '']]) {
    log.length = 0;
    response = { status, ok: false, redirected: false, headers: { get: (h) => (h === 'X-PDH-Error' && text ? encodeURIComponent(text) : null) } };
    await submit();
    assert.deepStrictEqual(log, ['alert ' + (text || 'Nicht gespeichert')], 'Status ' + status + ': ' + log);
  }
  log.length = 0;
  response = { status: 200, ok: true, redirected: true, url: '/planner?msg=ok', headers: { get: () => null } };
  await submit();
  assert.deepStrictEqual(log, ['assign /planner?msg=ok']);
})().catch((e) => { console.error(e.message); process.exit(1); });

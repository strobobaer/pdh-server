// Verhalten von pdh-book.js auf „Umbuchen“ und „Material buchen“ (TestBookScriptBehaviour).
// Aufruf: node book_dom.js <pdh-book.js> <fixtures.json>. Das HTML stammt aus den echten Vorlagen.
'use strict';
const fs = require('fs');
const script = fs.readFileSync(process.argv[2], 'utf8');
const dom = require('./script_dom.js'), tick = dom.tick;
const fx = JSON.parse(fs.readFileSync(process.argv[3], 'utf8')); // Seiten und ein Teil mit Bestand 0,3

function load(page, store) {
  const p = { log: [], store: store || {} }, { body, document } = dom.open(fx[page]);
  const window = { setGlobalStatus: (k, m, pct, why) => p.log.push(k + ': ' + m + (why ? ' – ' + why : '')), confirm: () => true, addEventListener: (t, f) => { p.on[t] = f; },
    pdhErrText: (status, type, text) => (/^</.test(text) ? '' : text) };
  p.window = window; p.on = {}; p.late = []; p.loc = { href: '', reload() { this.href = 'neu geladen'; } };
  // Zeitgrenzen ab 3 s löst der Test aus: p.due(ms) ruft die noch gestellten mit genau dieser Dauer
  const setTimeout = (f, ms) => { if (ms < 3000) return globalThis.setTimeout(f, ms); const t = { f, ms }; p.late.push(t); return t; };
  const clearTimeout = t => { if (t && t.f) t.off = true; else globalThis.clearTimeout(t); };
  p.due = async ms => { p.late.filter(t => t.ms === ms && !t.off).forEach(t => { t.off = true; t.f(); }); await tick(); };
  const sessionStorage = { getItem: k => (k in p.store ? p.store[k] : null), setItem: (k, v) => { p.store[k] = String(v); }, removeItem: k => { delete p.store[k]; } };
  p.auth = async () => ({ ok: true, redirected: false }); // Anfrage vor dem Absenden: ist die Person noch angemeldet?
  // schon gebucht? (/inventory/book/once) – p.asks merkt die Adressen, p.onceState ist die Antwort. Mit p.later = true
  // bleiben die Antworten offen: p.answer(i, state) beantwortet die i-te Frage (Reihenfolge der Antworten prüfen).
  p.asks = []; p.onceState = 'open'; p.later = false; p.open = [];
  p.answer = async (i, state) => { p.open[i]({ ok: true, json: async () => ({ state }) }); await tick(); await tick(); };
  // verwerfen (POST /inventory/book/once/close) – p.closes merkt Methode und Inhalt, p.closeReply ist die Antwort
  // (null = Netzfehler, Funktion = selbst beantworten)
  p.closes = []; p.closeReply = { state: 'closed', once: 'neu1' };
  const fetch = async (url, o) => {
    if (/\/inventory\/book\/once\?/.test(url)) {
      p.asks.push(url);
      return p.later ? new Promise(ok => p.open.push(ok)) : { ok: true, json: async () => ({ state: p.onceState }) };
    }
    if (url === '/inventory/book/once/close') {
      p.closes.push([o.method, o.body].join(' '));
      if (typeof p.closeReply === 'function') return p.closeReply();
      if (!p.closeReply) throw new Error('weg');
      const reply = p.closeReply;
      return { ok: true, json: async () => reply };
    }
    return /[?&]$/.test(url) ? p.auth(url, o) : { ok: true, json: async () => ({ results: [fx.part] }) }; // sonst Scan und Bestand neu laden
  };
  p.stopped = 0; window.stop = () => { p.stopped++; }; // laufende Navigation der verworfenen Buchung abbrechen
  const sel = id => document.getElementById(id), from = sel('mb-from'), to = sel('mb-to');
  if (from) [from, to].forEach(x => { const o = x.querySelector('option[selected]'); x.value = o ? o.attrs.value : ''; });
  const notes = body.querySelector('textarea[name="notes"]'); // Wert eines Textfelds = sein Inhalt
  notes.value = notes.textContent;
  new Function('window', 'document', 'location', 'fetch', 'sessionStorage', 'setTimeout', 'clearTimeout', script)(window, document, p.loc, fetch, sessionStorage, setTimeout, clearTimeout);
  p.once = () => body.querySelector('input[name="once"]').value;
  p.notes = notes; p.form = sel('mb-form');
  p.warn = () => body.querySelectorAll('#mb-rows .mb-w').map(w => w.className.replace('mb-w', '').trim() + ': ' + w.textContent);
  p.qty = (i, v) => { const q = body.querySelectorAll('#mb-rows .mb-qty')[i]; q.value = v; q.fire('input'); };
  p.scan = () => { sel('mb-find').value = 'x'; sel('mb-find').fire('keydown', { key: 'Enter' }); return tick(); };
  p.sent = 0; sel('mb-form').submit = () => { p.sent++; };
  // abgesendet wird erst nach der Antwort auf die Frage nach der Anmeldung
  p.submit = async () => { const n = p.sent; sel('mb-form').fire('submit'); await tick(); return p.sent > n; };
  p.button = () => (sel('mb-submit').disabled === true ? 'gesperrt' : 'frei') + (sel('mb').inert ? ', Seite gesperrt' : '') + (sel('mb-form').inert ? ', Formular gesperrt' : '');
  // unklarer Ausgang: was die Seite anbietet ('' = nichts), und ein Druck darauf
  p.unsure = () => { const u = sel('mb-unsure'); return !u || u.hidden ? '' : u.querySelectorAll('[data-mb]').map(b => b.getAttribute('data-mb')).concat(u.querySelectorAll('a[href="/inventory/movements"]').map(() => 'Lagerbewegungen')).join(); };
  p.press = async what => { sel('mb-unsure').querySelector('[data-mb="' + what + '"]').click(); await tick(); };
  // „Neue Buchung beginnen“ (grau, solange das Verwerfen läuft); Stand „schon gebucht?“
  p.fresh = () => (sel('mb-unsure').querySelector('[data-mb="fresh"]').disabled === true ? 'wartet' : 'frei');
  p.state = () => (sel('mb-unsure-state').hidden ? '' : sel('mb-unsure-state').textContent);
  p.tab = () => { const a = sel('mb-unsure').querySelector('a[href="/inventory/movements"]'); return a.getAttribute('target') + ' ' + a.getAttribute('rel'); };
  // Absenden, aber die Frage nach der Anmeldung bleibt offen, bis der Test antwortet
  p.hold = async () => { let answer; p.auth = () => new Promise(ok => { answer = ok; }); sel('mb-form').fire('submit'); await tick(); return async r => { answer(r || { ok: true, status: 200, redirected: false }); await tick(); }; };
  return p;
}
const fails = [];
let name = '';
const eq = (what, got, want) => { if (String(got) !== String(want)) fails.push(name + ', ' + what + ': ' + got + ' – erwartet: ' + want); };
const LONG = 'д'.repeat(400);

const cases = {
  // 0,1 + 0,2 bei Bestand 0,3: nicht sperren, aber mehr als vorhanden bleibt gesperrt
  'Dezimalmengen': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); await p.scan();
      p.qty(0, '0,1'); p.qty(1, '0,2'); eq(page + ' genau der Bestand', p.warn(), 'warn: Lagerort wird leer,warn: Lagerort wird leer');
      p.qty(1, '0,201'); eq(page + ' zu viel', p.warn()[1], 'err: nicht genug Bestand (vorhanden: 0,3)');
    }
  },
  // die Weiterleitung nach einem Fehler trägt nur den Anfang der Notiz – der Browser kennt sie ganz
  'lange Notiz nach einem Fehler': async () => {
    const p = load('umbuchen'); await p.scan(); await p.scan();
    p.qty(0, '0,1'); p.qty(1, '0,2'); p.notes.value = LONG + '\nEnde'; eq('abgeschickt', await p.submit(), true);
    eq('wieder ganz da', load('umbuchenFehler', p.store).notes.value, LONG + '\nEnde');
    const q = load('umbuchen', p.store); eq('nach einer Buchung leer', q.notes.value, ''); eq('nicht mehr gemerkt', Object.keys(p.store), 'pdh_transfer_rows');
  },
  // Anmeldung abgelaufen: nicht absenden (die Seite wäre sonst weg), Eingaben bleiben, Knopf wieder frei
  'abgelaufene Anmeldung': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); p.notes.value = 'Notiz';
      let asked = null; p.auth = async (url, o) => { asked = [o && o.pdhQuiet, o && o.credentials].join(); return { ok: true, redirected: true, url: 'https://pdh.example/global/' }; };
      eq(page + ' nicht abgeschickt', await p.submit(), false); eq(page + ' leise gefragt', asked, 'true,same-origin');
      eq(page + ' Meldung', p.log.pop(), 'error: Nicht ausgeführt – Die Anmeldung ist abgelaufen. Bitte neu anmelden.');
      eq(page + ' Knopf', p.button(), 'frei'); eq(page + ' Notiz', p.notes.value, 'Notiz'); eq(page + ' Zeilen', p.warn().length, 1);
      p.auth = async () => ({ ok: true, redirected: false }); eq(page + ' nach der Anmeldung', await p.submit(), true); eq(page + ' Knopf danach', p.button(), 'gesperrt, Seite gesperrt');
    }
  },
  // „Abbrechen“ im Menüband, während die Frage nach der Anmeldung läuft: Es wird nie mehr gebucht
  'Abbrechen während der Wartezeit': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); const answer = await p.hold();
      p.window.confirm = () => false; p.window.pdhBook.cancel(); eq(page + ' doch nicht abgebrochen', p.loc.href, ''); p.window.confirm = () => true;
      p.window.pdhBook.cancel(); eq(page + ' verlassen', p.loc.href !== '', true); await answer(); eq(page + ' gesendet', p.sent, 0);
      p.on.pageshow({ persisted: true }); eq(page + ' zurück auf die Seite', p.loc.href, 'neu geladen');
      // schon gesendet: „verworfen“ wäre falsch
      const q = load(page); await q.scan(); q.qty(0, '0,1'); eq(page + ' abgeschickt', await q.submit(), true); q.window.pdhBook.cancel(); eq(page + ' nach dem Senden', q.loc.href, '');
    }
  },
  // gesendet wird genau, was geprüft ist: In der Wartezeit nimmt die Seite nichts an
  'Wartezeit sperrt die Eingaben': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); const answer = await p.hold(); eq(page + ' wartet', p.button(), 'gesperrt, Seite gesperrt');
      await p.scan(); eq(page + ' Scan', p.warn().length, 1); p.window.pdhBook.removeRow(); eq(page + ' Entfernen', p.warn().length, 1);
      await answer({ ok: true, status: 200, redirected: true }); eq(page + ' nicht gesendet', p.sent, 0); eq(page + ' danach', p.button(), 'frei');
      await p.scan(); eq(page + ' Scan danach', p.warn().length, 2); p.window.pdhBook.removeRow(); eq(page + ' Entfernen danach', p.warn().length, 1);
    }
  },
  // ohne Netz oder in der Wartung wäre die Seite samt Eingaben weg; nur ohne Antwort (8 s) entscheidet der Server
  'Server nicht da': async () => {
    const lost = 'error: Nicht ausgeführt – Keine Verbindung zum Server. Deine Eingaben stehen noch da.', body = (status, t) => async () => ({ ok: false, status, redirected: false, headers: { get: () => 'text/plain' }, text: async () => t });
    for (const page of ['umbuchen', 'entnahme']) for (const [what, auth, want] of [
      ['kein Netz', async () => { throw new Error('weg'); }, lost],
      ['Wartung', body(503, 'Wartung läuft, bitte später.'), 'error: Nicht ausgeführt – Wartung läuft, bitte später.'],
      ['Seite eines Rechners davor', body(502, '<html>Bad Gateway'), lost],
    ]) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); p.auth = auth; eq(page + ', ' + what + ' gesendet', await p.submit(), false);
      eq(page + ', ' + what + ', Zeitgrenze erledigt', p.late.filter(t => t.ms === 8000 && !t.off).length, 0); // sonst bricht sie später ab
      eq(page + ', ' + what, p.log.pop(), want); eq(page + ', ' + what + ', Seite', p.button(), 'frei'); eq(page + ', ' + what + ', Zeilen', p.warn().length, 1);
    }
    const p = load('umbuchen'); await p.scan(); p.qty(0, '0,1'); const answer = await p.hold(); eq('wartet', p.sent, 0); await p.due(8000); eq('Zeitgrenze', p.sent, 1); await answer(); eq('einmal', p.sent, 1);
  },
  // der Status ist da, nur der Text stockt: das ist schon ein Hindernis – die 8 s senden nicht mehr
  'Status da, Text stockt': async () => {
    const stuck = status => async () => ({ ok: false, status, redirected: false, headers: { get: () => 'text/plain' }, text: () => new Promise(() => {}) });
    for (const page of ['umbuchen', 'entnahme']) {
      for (const status of [503, 502, 504]) {
        const p = load(page); await p.scan(); p.qty(0, '0,1'); p.auth = stuck(status); eq(page + ' ' + status + ' gesendet', await p.submit(), false);
        await p.due(8000); eq(page + ' ' + status + ' nach 8 s', p.sent, 0); eq(page + ' ' + status + ' wartet auf den Text', p.button(), 'gesperrt, Seite gesperrt');
        await p.due(3000); eq(page + ' ' + status + ' Text begrenzt', p.log.pop(), 'error: Nicht ausgeführt – Keine Verbindung zum Server. Deine Eingaben stehen noch da.');
        eq(page + ' ' + status + ' Seite', p.button(), 'frei'); await p.due(8000); eq(page + ' ' + status + ' danach', p.sent, 0);
      }
      const q = load(page); await q.scan(); q.qty(0, '0,1'); q.auth = stuck(401); eq(page + ' 401 gesendet', await q.submit(), false);
      eq(page + ' 401', q.log.pop(), 'error: Nicht ausgeführt – Die Anmeldung ist abgelaufen. Bitte neu anmelden.'); await q.due(8000); eq(page + ' 401 nach 8 s', q.sent, 0);
    }
  },
  // gesendet, aber die Seite bleibt stehen (Navigation abgebrochen) oder kommt aus dem Speicher des Browsers zurück.
  // Die Eingaben bleiben gesperrt: Geänderte Daten mit derselben Kennung nähme der Server als Wiederholung der
  // ersten Buchung, die Änderung ginge still verloren. Angeboten: unverändert erneut senden (dieselbe Kennung),
  // die Lagerbewegungen und „Neue Buchung beginnen“: Das verwirft die erste Buchung erst am Server verbindlich.
  'gesendet, Seite bleibt stehen': async () => {
    const hint = 'warn: Die Buchung wurde vielleicht schon ausgeführt – bitte in den Lagerbewegungen prüfen.', offer = 'resend,fresh,Lagerbewegungen';
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); const once = p.once(); eq(page + ' abgeschickt', await p.submit(), true);
      eq(page + ' gesperrt', p.button(), 'gesperrt, Seite gesperrt'); eq(page + ' vorher nichts angeboten', p.unsure(), ''); await p.due(20000);
      eq(page + ' Hinweis', p.log.pop(), hint); eq(page + ' Eingaben gesperrt', p.button(), 'gesperrt, Formular gesperrt'); eq(page + ' Angebot', p.unsure(), offer);
      eq(page + ' neuer Tab', p.tab(), '_blank noopener');
      // schon gebucht? – eigene Kennung, bei Umbuchen mit art=transfer; „bis jetzt nicht“ ist kein endgültiger Stand
      eq(page + ' gefragt', p.asks.join(), '/inventory/book/once?' + (page === 'umbuchen' ? 'art=transfer&' : '') + 'once=' + once); eq(page + ' Stand', p.state(), 'Bis jetzt nicht gebucht');
      eq(page + ' neu beginnen sofort möglich', p.fresh(), 'frei');
      await p.scan(); eq(page + ' Scan', p.warn().length, 1); p.window.pdhBook.removeRow(); eq(page + ' Entfernen', p.warn().length, 1);
      eq(page + ' Buchen', await p.submit(), false); eq(page + ' Buchen meldet', p.log.pop(), hint); p.window.pdhBook.cancel(); eq(page + ' Abbrechen', p.loc.href, '');
      await p.press('resend'); eq(page + ' unverändert erneut', p.sent, 2); eq(page + ' dieselbe Kennung', p.once(), once); eq(page + ' Angebot weg', p.unsure(), '');
      eq(page + ' wartet wieder', p.button(), 'gesperrt, Seite gesperrt'); p.onceState = 'done'; await p.due(20000); eq(page + ' wieder unklar', p.unsure(), offer);
      // gebucht: „Neue Buchung beginnen“ lädt ohne Rückfrage neu und verwirft nichts am Server
      eq(page + ' gebucht', p.state(), 'Bereits gebucht'); let asked = ''; p.window.confirm = q => { asked = q; return true; }; await p.press('fresh');
      eq(page + ' gebucht: keine Rückfrage', asked, ''); eq(page + ' gebucht: nichts verworfen', p.closes.length, 0); eq(page + ' neue Buchung', p.loc.href, 'neu geladen'); eq(page + ' gesendet insgesamt', p.sent, 2);
      const q = load(page); await q.scan(); q.qty(0, '0,1'); const once2 = q.once(); eq(page + ' abgeschickt (Speicher)', await q.submit(), true);
      q.on.pageshow({ persisted: true }); eq(page + ' zurück: Angebot', q.unsure(), offer); eq(page + ' zurück: Hinweis', q.log.pop(), hint);
      eq(page + ' zurück: gesperrt', q.button(), 'gesperrt, Formular gesperrt'); eq(page + ' zurück: nicht neu geladen', q.loc.href, ''); eq(page + ' zurück: Kennung', q.once(), once2);
      await q.due(20000); eq(page + ' zurück: kein zweiter Hinweis', q.log[q.log.length - 1] === hint, false);
    }
  },
  // läuft die Vorabfrage von „Unverändert erneut senden“ und wird die Seite inzwischen wieder unklar (z. B. aus dem
  // Speicher des Browsers zurück), sendet der überholte Versuch nie – auch nicht nach einer Ablehnung
  'erneutes Senden überholt': async () => {
    for (const page of ['umbuchen', 'entnahme']) for (const late of [{ ok: true, status: 200, redirected: false }, { ok: true, status: 200, redirected: true }]) {
      const what = page + (late.redirected ? ', abgemeldet' : ''), p = load(page); await p.scan(); p.qty(0, '0,1'); eq(what + ' abgeschickt', await p.submit(), true); await p.due(20000);
      let answer = null; p.auth = () => new Promise(ok => { answer = ok; }); await p.press('resend'); eq(what + ' fragt', typeof answer, 'function'); eq(what + ' noch nicht', p.sent, 1);
      p.on.pageshow({ persisted: true }); eq(what + ' wieder unklar', p.unsure(), 'resend,fresh,Lagerbewegungen'); const n = p.log.length;
      answer(late); await tick(); await tick();
      eq(what + ' überholt: nicht gesendet', p.sent, 1); eq(what + ' bleibt unklar', p.unsure(), 'resend,fresh,Lagerbewegungen');
      eq(what + ' bleibt gesperrt', p.button(), 'gesperrt, Formular gesperrt'); eq(what + ' keine Meldung', p.log.length, n);
      p.auth = async () => ({ ok: true, redirected: false }); await p.press('resend'); eq(what + ' neuer Versuch', p.sent, 2);
    }
  },
  // „Neue Buchung beginnen“: erst nach Rückfrage, dann verwirft der Server die erste Buchung verbindlich. Nur bei
  // „verworfen“ gibt es eine neue Kennung und die Eingaben werden wieder frei (sie bleiben stehen).
  'Neue Buchung beginnen verwirft verbindlich': async () => {
    const ask = 'Die erste Buchung wird verworfen, falls sie noch nicht ausgeführt ist. Danach kannst du die Eingaben ändern und neu buchen.';
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); const once = p.once(); await p.submit(); await p.due(20000);
      let asked = ''; p.window.confirm = q => { asked = q; return false; }; await p.press('fresh');
      eq(page + ' Rückfrage', asked, ask); eq(page + ' ohne Ja nichts verworfen', p.closes.length, 0); eq(page + ' ohne Ja gesperrt', p.button(), 'gesperrt, Formular gesperrt');
      p.window.confirm = () => true; await p.press('fresh'); await tick();
      eq(page + ' verworfen', p.closes.join(), 'POST once=' + once + (page === 'umbuchen' ? '&art=transfer' : ''));
      eq(page + ' neue Kennung', p.once(), 'neu1'); eq(page + ' frei', p.button(), 'frei'); eq(page + ' Angebot weg', p.unsure(), ''); eq(page + ' Stand weg', p.state(), '');
      eq(page + ' alte Navigation abgebrochen', p.stopped, 1); eq(page + ' Eingaben bleiben', p.warn().length, 1); eq(page + ' nicht neu geladen', p.loc.href, '');
      eq(page + ' Meldung', p.log.pop(), 'ok: Die erste Buchung ist verworfen und wird nicht mehr ausgeführt. Du kannst die Eingaben ändern und neu buchen.');
      await p.scan(); eq(page + ' Scan danach', p.warn().length, 2); p.window.pdhBook.removeRow(); eq(page + ' Entfernen danach', p.warn().length, 1);
      eq(page + ' neu gebucht', await p.submit(), true); eq(page + ' gesendet', p.sent, 2); eq(page + ' mit neuer Kennung', p.once(), 'neu1');
    }
  },
  // Die `_once`-Kennung der Doppel-Absende-Sperre (action-Attribut, dataset.once) wird mit verworfen, sonst gälte sie
  // beim nächsten Absenden als verbraucht.
  'Neue Buchung erneuert die Kennung der Doppel-Absende-Sperre': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page), f = p.form; await p.scan(); p.qty(0, '0,1');
      const base = f.getAttribute('action'); f.setAttribute('action', base + '?x=1&_once=alt#h'); f.dataset.once = 'alt';
      await p.submit(); await p.due(20000);
      p.window.confirm = () => true; await p.press('fresh'); await tick();
      eq(page + ' Buchungskennung neu', p.once(), 'neu1'); eq(page + ' action ohne _once', f.getAttribute('action'), base + '?x=1#h');
      eq(page + ' dataset.once leer', f.dataset.once, undefined);
    }
  },
  'Neue Buchung: schon gebucht oder keine Entscheidung': async () => {
    const locked = 'gesperrt, Formular gesperrt';
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); const once = p.once(); await p.submit(); await p.due(20000);
      // keine Antwort oder „unknown“: nichts wird frei, neu versuchen geht
      for (const [what, reply] of [['Netzfehler', null], ['unbekannt', { state: 'unknown' }], ['ohne Kennung', { state: 'closed' }]]) {
        p.closeReply = reply; await p.press('fresh'); await tick();
        eq(page + ', ' + what + ': gesperrt', p.button(), locked); eq(page + ', ' + what + ': Kennung', p.once(), once); eq(page + ', ' + what + ': Taste', p.fresh(), 'frei');
        eq(page + ', ' + what + ': Meldung', p.log.pop(), 'error: Nicht ausgeführt – Die erste Buchung ließ sich nicht sicher verwerfen. Bitte gleich noch einmal versuchen.');
      }
      // während das Verwerfen läuft: kein zweites Verwerfen, kein erneutes Senden
      let reply = null; p.closeReply = () => new Promise(ok => { reply = ok; }); const n = p.closes.length;
      await p.press('fresh'); eq(page + ' läuft: Taste', p.fresh(), 'wartet'); await p.press('fresh'); await p.press('resend');
      eq(page + ' läuft: einmal verworfen', p.closes.length, n + 1); eq(page + ' läuft: nicht gesendet', p.sent, 1);
      // gebucht: Stand zeigen, gesperrt lassen; danach lädt „Neue Buchung beginnen“ neu
      reply({ ok: true, json: async () => ({ state: 'done' }) }); await tick(); await tick();
      eq(page + ' gebucht: Stand', p.state(), 'Bereits gebucht'); eq(page + ' gebucht: gesperrt', p.button(), locked); eq(page + ' gebucht: Kennung', p.once(), once);
      eq(page + ' gebucht: Meldung', p.log.pop(), 'warn: Die Buchung ist schon ausgeführt. „Neue Buchung beginnen“ lädt die Seite neu.');
      await p.press('fresh'); eq(page + ' gebucht: neu geladen', p.loc.href, 'neu geladen'); eq(page + ' gebucht: nicht noch einmal verworfen', p.closes.length, n + 1);
    }
  },
  // Antworten kommen in anderer Reihenfolge an: eine ältere gilt nicht mehr, „gebucht“ und „verworfen“ bleiben
  'Reihenfolge der Antworten': async () => {
    for (const page of ['umbuchen', 'entnahme']) {
      const p = load(page); await p.scan(); p.qty(0, '0,1'); p.later = true; await p.submit(); await p.due(20000);
      p.on.pageshow({ persisted: true }); eq(page + ' zwei Fragen', p.asks.length, 2);
      await p.answer(1, 'done'); eq(page + ' neuere: gebucht', p.state(), 'Bereits gebucht');
      await p.answer(0, 'open'); eq(page + ' ältere überschreibt nicht', p.state(), 'Bereits gebucht');
      const q = load(page); await q.scan(); q.qty(0, '0,1'); q.later = true; await q.submit(); await q.due(20000); q.on.pageshow({ persisted: true });
      await q.answer(1, 'open'); eq(page + ' neuere: offen', q.state(), 'Bis jetzt nicht gebucht');
      await q.answer(0, 'done'); eq(page + ' ältere, aber endgültig', q.state(), 'Bereits gebucht');
      // „verworfen“ kommt nach einem später gefragten „bis jetzt nicht gebucht“: gilt trotzdem
      const r = load(page); await r.scan(); r.qty(0, '0,1'); r.later = true; await r.submit(); await r.due(20000);
      let reply = null; r.closeReply = () => new Promise(ok => { reply = ok; }); await r.press('fresh');
      r.on.pageshow({ persisted: true }); await r.answer(1, 'open'); eq(page + ' vor dem Verwerfen', r.button(), 'gesperrt, Formular gesperrt');
      reply({ ok: true, json: async () => ({ state: 'closed', once: 'neu2' }) }); await tick(); await tick();
      eq(page + ' verworfen trotz späterer Frage', r.once(), 'neu2'); eq(page + ' frei', r.button(), 'frei');
      // eine Antwort zur alten Kennung ändert nach dem Verwerfen nichts mehr
      await r.answer(0, 'done'); eq(page + ' alte Kennung: kein Stand', r.state(), ''); eq(page + ' alte Kennung: frei', r.button(), 'frei'); eq(page + ' alte Kennung: kein Angebot', r.unsure(), '');
    }
  },
  'zweimal klicken sendet einmal': async () => {
    const q = load('umbuchen'); await q.scan(); q.qty(0, '0,1'); q.submit(); await q.submit(); eq('einmal', q.sent, 1);
  },
  'andere Notiz vom Server bleibt': async () => {
    const p = load('umbuchenFehler', { pdh_transfer_rows: '[]', pdh_transfer_rows_notes: 'ganz andere Notiz' });
    eq('Notiz', p.notes.value.slice(0, 3), 'ддд'); eq('Länge', p.notes.value.length, 301);
  },
};
process.on('unhandledRejection', e => { fails.push(name + ': ' + (e && e.stack || e)); });
(async () => {
  for (name of Object.keys(cases)) {
    try { await cases[name](); await tick(); } catch (e) { fails.push(name + ': ' + String(e && e.stack || e).split('\n').slice(0, 3).join(' ')); }
  }
  if (fails.length) console.error(fails.join('\n'));
  process.exit(fails.length ? 1 : 0);
})();

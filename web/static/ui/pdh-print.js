// Druckvorschau: Nichts wird gedruckt oder gespeichert, bevor es auf dem Bildschirm steht. Drei Verwendungen:
//   Leiste data-pp="pdf"   – Vorschauseite einer PDF (print_preview.gohtml): Bild über pdf.js, Drucken am Gerät, an einen
//                            Drucker des PDH oder „Als PDF speichern“
//   Leiste data-pp="label" – Etiketten und Kanban: Die Seite selbst ist das Bild
//   Leiste data-pp="sheet" – andere Druckseiten (A3-Report, Kataster …)
//   pdhPrint.page()        – Listen und Seiten im Rahmen: Druckbild der Seite in einem Fenster
// Jeder Auftrag hat eine Kennung (job); mit derselben druckt der Server nie zweimal (orders).
// Einzige Stelle mit print(): Wächter TestPrintOnlyViaPreview.
(function () {
  'use strict';
  var D = document, W = window;
  var texts = {};
  try { texts = JSON.parse((D.getElementById('pp-boot') || {}).textContent || '{}'); } catch (e) { /* Rahmen: pdhT */ }
  function T(s) { return texts[s] || (typeof W.pdhT === 'function' ? W.pdhT(s) : s); }

  // crypto.randomUUID gibt es nur über https, getRandomValues überall
  function newJob() {
    var b = W.crypto.getRandomValues(new Uint8Array(16));
    b[6] = (b[6] & 15) | 64; b[8] = (b[8] & 63) | 128;
    var h = Array.prototype.map.call(b, function (x) { return ('0' + x.toString(16)).slice(-2); }).join('');
    return h.slice(0, 8) + '-' + h.slice(8, 12) + '-' + h.slice(12, 16) + '-' + h.slice(16, 20) + '-' + h.slice(20);
  }

  // Tablets und Handys drucken keine PDF aus einem unsichtbaren Fenster
  function touchDevice() {
    return /iPhone|iPad|Android/i.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  }

  function leave(back) {
    W.close(); // eigener Tab
    W.setTimeout(function () {
      if (W.history.length > 1) W.history.back(); else W.location.replace(back || '/');
    }, 150);
  }

  function onEscape(fn) {
    D.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || e.defaultPrevented) return;
      var pop = D.querySelector('details[open].pp-pop');
      try { if (!pop && e.target.matches('select:open')) return; } catch (x) { /* ältere Browser */ } // schließt nur die offene Liste
      e.preventDefault();
      if (pop) { pop.open = false; return; }
      fn();
    });
  }

  function say(bar, text, state) {
    var m = bar.querySelector('.pp-msg');
    if (!m) return;
    m.textContent = text || '';
    if (state) m.setAttribute('data-state', state); else m.removeAttribute('data-state');
  }

  // Anzahl und freie Felder: Was nicht passt, wird am Feld gemeldet, nie still geändert. false = nicht weitermachen.
  // quiet: beim Tippen und Verlassen eines Felds – der Fokus bleibt, wo die Person ihn hingesetzt hat
  function amounts(bar, quiet) {
    var bad = null;
    bar.querySelectorAll('input[type=number]').forEach(function (el) {
      var ok = el.disabled || (el.value.trim() !== '' && el.checkValidity()), hint = el.parentNode.querySelector('.pp-bad');
      if (ok) { el.removeAttribute('aria-invalid'); if (hint) hint.remove(); return; }
      bad = bad || el;
      if (hint) return;
      hint = D.createElement('small');
      hint.className = 'pp-bad'; hint.setAttribute('role', 'alert');
      hint.textContent = T('Bitte eine ganze Zahl eingeben:') + ' ' + el.min + '–' + el.max;
      el.setAttribute('aria-invalid', 'true');
      el.parentNode.appendChild(hint);
    });
    if (!quiet && bad && bad !== D.activeElement) bad.focus();
    return !bad;
  }

  // Name der Datei, wie der Server sie ausgibt (Original und Kopie heißen verschieden)
  function fileName(res) {
    var h = res.headers.get('Content-Disposition') || '', x = /filename\*=utf-8\'\'([^;]+)/i.exec(h);
    if (x) try { return decodeURIComponent(x[1].trim()); } catch (e) { /* unlesbar kodiert */ }
    x = /filename="((?:[^"\\]|\\.)*)"|filename=([^;]+)/i.exec(h);
    return x ? (x[1] !== undefined ? x[1].replace(/\\(.)/g, '$1') : x[2].trim()) : '';
  }

  function saveBlob(blob, name) {
    var a = D.createElement('a'), url = URL.createObjectURL(blob);
    a.href = url; a.download = name;
    D.body.appendChild(a); a.click(); a.remove();
    W.setTimeout(function () { URL.revokeObjectURL(url); }, 60000);
  }

  // Meldung mit Knöpfen: acts = [[Text, Funktion], …]
  function ask(bar, text, acts) {
    say(bar, text + ' ', 'err');
    var m = bar.querySelector('.pp-msg');
    acts.forEach(function (x) {
      var b = D.createElement('button');
      b.type = 'button'; b.className = 'pp-btn'; b.textContent = T(x[0]);
      b.addEventListener('click', x[1]);
      m.appendChild(b);
    });
  }

  function pause(ms) { return new Promise(function (ok) { W.setTimeout(ok, ms); }); }

  // ── Aufträge ───────────────────────────────────────────────
  // Jeder Auftrag behält seine Kennung, bis der Server sagt, was daraus geworden ist. Kommt keine Antwort (Netz weg, 502
  // oder 504 eines Proxys), fragt die Seite nach dem Stand, statt noch einmal zu senden. Ein neuer Auftrag entsteht nach
  // einem unklaren Ausgang nur mit „Erneut drucken“. Offene Aufträge überstehen Neuladen und Schließen (localStorage); gemerkt
  // sind sie je Weg und Auswahl, damit kein anderer Ausdruck sie für seinen hält.
  // o: url, fields(to), done(to, antwort), current() = gewähltes Ziel, soft(to) = liefert nur eine Datei oder den Dialog
  function orders(bar, o) {
    var pdf = bar.dataset.pp === 'pdf', win = newJob(); // win: dieses Fenster (DYMO)
    var where = new URL(o.url, W.location.href), what = pdf ? where.searchParams : new URLSearchParams(o.fields(''));
    if (!pdf) ['printer', 'stand', 'fuer', 'copies', 'zurueck_zu'].forEach(function (k) { what.delete(k); });
    var place = 'pdh-druck:' + where.pathname + '?' + what;
    var main = bar.querySelector('[data-pp-print]');
    var acts = '[data-pp-print],[data-pp-save],[data-pp-deposit] button';
    var controls = Array.prototype.filter.call(bar.querySelectorAll('select,input:not([type=hidden]),textarea,button'), function (el) { return !el.hasAttribute('data-pp-cancel'); });
    var fixed = controls.filter(function (el) { return el.disabled && !(pdf && el.matches(acts)); }); // nichts zu drucken
    var jobs = {}, open = null, busy = false, hold = false, seen = !pdf, stop = false, warned = false;

    // Mit einer ungültigen Zahl bleiben die Knöpfe gesperrt; auf der Etikettenseite, bis die Vorschau neu geladen ist
    function badAmount() {
      return Array.prototype.some.call(bar.querySelectorAll('input[type=number]'), function (el) {
        return el.hasAttribute('data-pp-bad') || (!el.disabled && (el.value.trim() === '' || !el.checkValidity()));
      });
    }
    function refresh() {
      if (o.sync) o.sync(busy);
      var bad = badAmount();
      controls.forEach(function (el) {
        el.disabled = fixed.indexOf(el) >= 0 || busy || (el.matches('[data-pp-print],[data-pp-save]') && bad) || (!seen && el.matches(acts)) || (hold && el === main);
      });
      if (o.sync) o.sync(busy);
    }
    function keep(p) { try { W.localStorage.setItem(place, JSON.stringify(p)); } catch (e) { /* privater Modus */ } }
    function forget(p) {
      delete jobs[p.to];
      if (open === p) open = null;
      try { if ((JSON.parse(W.localStorage.getItem(place) || '{}')).job === p.job) W.localStorage.removeItem(place); } catch (e) { /* privater Modus */ }
    }

    // answer: was der Server gesagt hat. Ohne Zustand des PDH bleibt offen, ob der Auftrag lief („warten“).
    function answer(res) {
      if (res.redirected || res.status === 401) return { state: 'anmelden' }; // das PDH leitet nur ohne Anmeldung um
      if (res.ok && /^application\/pdf/.test(res.headers.get('Content-Type') || '')) return res.blob().then(function (b) { return { state: 'datei', blob: b, name: fileName(res) }; });
      return res.text().then(function (t) {
        var j = null;
        try { j = JSON.parse(t); } catch (e) { /* Seite eines Proxys oder die Anmeldung */ }
        if (j && j.state) return j;
        if (res.status >= 400 && res.status < 500 && res.status !== 408) { // abgelehnt, bevor der Auftrag begann
          return { state: 'frei', error: (j && j.error) || (t.length < 300 && !/</.test(t) && t.trim()) || 'HTTP ' + res.status };
        }
        return { state: 'warten' };
      });
    }
    // about: Drucker und Anzahl, wie sie beim Senden gewählt waren
    function about(to) {
      var s = bar.querySelector('[name="printer"],[data-pp-target]'), c = bar.querySelector('[name="copies"],[data-pp-copies]');
      var x = Array.prototype.find.call((s && s.options) || [], function (e) { return e.value === to; });
      return T('Drucker') + ': ' + (x ? x.textContent.trim() : to) + (c ? ', ' + T('Anzahl') + ': ' + c.value : '') + '.';
    }
    function post(p, more) {
      var body = new URLSearchParams(p.body);
      body.set('job', p.job);
      body.set('hand_fenster', win);
      Object.keys(more || {}).forEach(function (k) { body.set(k, more[k]); });
      return fetch(p.url, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/pdf, application/json' }, body: body })
        .then(answer).catch(function () { return { state: 'warten' }; });
    }

    function send(to) {
      if (busy || !amounts(bar)) return;
      jobs[to] = jobs[to] || newJob();
      run({ job: jobs[to], to: to, url: o.url, body: new URLSearchParams(o.fields(to)).toString(), about: about(to), at: Date.now(), soft: !!(o.soft && o.soft(to)) });
    }
    function run(p, more) {
      if (busy) return;
      open = p; busy = true; hold = stop = warned = false;
      refresh();
      say(bar, T(p.soft ? 'Wird vorbereitet …' : 'Wird gesendet …'), 'info');
      if (!p.soft) keep(p);
      post(p, more).then(function (j) { return settle(p, j); }).catch(function (e) { say(bar, e.message, 'err'); }).then(function () {
        return hold ? null : pause(1200); // kurz gesperrt lassen: ein Doppelklick soll nicht zwei Aufträge auslösen
      }).then(function () { busy = warned = false; refresh(); });
    }
    function again(p) { if (busy) return; forget(p); hold = false; send(o.current()); }

    function settle(p, j) {
      switch (j.state) {
        case 'datei': forget(p); return o.done(p.to, j);
        case 'ok': forget(p); return o.done(p.to, j);
        case 'bereit':
          if (j.labels) return hand(p, j);
          if (j.busy) wait(p, elsewhere(j)); else partly(p, j);
          return null;
        case 'anmelden': // die Kennung bleibt: nach dem Anmelden steht hier, was aus dem Auftrag geworden ist
          hold = !p.soft;
          ask(bar, T('Deine Anmeldung ist abgelaufen. Bitte neu anmelden und den Ausdruck wieder öffnen.'), [['Neu anmelden', function () {
            W.location.href = '/login?next=' + encodeURIComponent(W.location.pathname + W.location.search);
          }]]);
          return null;
        case 'verworfen': forget(p); hold = false; say(bar, j.message, 'info'); return null;
        case 'frei': case 'fremd': forget(p); hold = false; say(bar, j.error || j.message, 'err'); return null;
        case 'veraltet':
          forget(p);
          ask(bar, j.error, [['Vorschau neu laden', function () { W.location.reload(); }]]);
          return null;
        case 'fehler': case 'unklar': // steht fest und ist gemeldet; neu gesendet wird nur auf ausdrückliche Wahl
          forget(p);
          hold = true;
          ask(bar, j.error || j.message, [['Erneut drucken', function () { again(p); }]]);
          return null;
      }
      if (p.soft) { say(bar, T('Der Server antwortet nicht. Bitte noch einmal versuchen.'), 'err'); return null; } // liefert nur dieselbe Datei
      wait(p, T('Keine Antwort. Der Stand des Auftrags wird abgefragt …'));
      return null;
    }

    // drop meldet die Kennung am Server als verbraucht an: Auch wenn der Auftrag noch unterwegs ist, druckt er nicht mehr
    function drop(p) {
      if (busy) return;
      busy = true;
      refresh();
      fetch('/druck/verwerfen', { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' }, body: new URLSearchParams({ job: p.job, hand_fenster: win }) })
        .then(answer).catch(function () { return { state: 'warten' }; }).then(function (j) {
          busy = false;
          if (j.state === 'warten' || j.state === 'frei') { ask(bar, j.error || T('Der Server antwortet nicht.'), [['Stand abfragen', function () { wait(p, T('Der Stand des Auftrags wird abgefragt …')); }]]); return; }
          if (j.state === 'ok') { hold = false; j.repeat = true; }
          settle(p, j);
        }).then(refresh);
    }

    // wait fragt nach dem Stand, bis er feststeht; gesendet wird dabei nichts
    function wait(p, text, quiet) {
      var missed = 0;
      open = p; hold = true; jobs[p.to] = p.job;
      refresh();
      say(bar, text, 'info');
      (function look() {
        if (open !== p) return;
        var later = function () { W.setTimeout(look, 2000); };
        fetch('/druck/stand?job=' + p.job + '&hand_fenster=' + win, { credentials: 'same-origin', headers: { Accept: 'application/json' } }).then(function (r) { return r.redirected || r.status === 401 ? { state: 'anmelden' } : r.json(); }).then(function (j) {
          if (open !== p) return;
          if (!j.state) throw new Error();
          missed = 0;
          if (j.state === 'lauf') { say(bar, T('Der Auftrag läuft noch …'), 'info'); later(); return; }
          if (j.busy) { say(bar, elsewhere(j), 'info'); later(); return; }
          if (j.state === 'neu') { // vielleicht noch unterwegs: wiederholt wird nur derselbe Auftrag, der druckt höchstens einmal
            ask(bar, T('Der Auftrag ist bisher nicht beim Server angekommen. „Auftrag senden“ schickt denselben noch einmal; gedruckt wird er höchstens einmal.') + ' ' + (p.about || ''), [
              ['Auftrag senden', function () { run(p); }], ['Verwerfen', function () { drop(p); }]]);
            return;
          }
          if (j.state === 'fremd') { forget(p); hold = false; refresh(); say(bar, quiet ? '' : j.message, 'err'); return; }
          if (j.state === 'ok') { hold = false; j.repeat = true; }
          settle(p, j);
          refresh();
        }).catch(function () {
          if (open !== p) return;
          if (++missed < 4) { later(); return; }
          ask(bar, T('Der Server antwortet nicht. Ob gedruckt wurde, ist unklar – bitte am Drucker nachsehen.'), [
            ['Stand abfragen', function () { wait(p, T('Der Stand des Auftrags wird abgefragt …')); }]]);
        });
      })();
    }

    // hand gibt die Etiketten einzeln an DYMO Connect. Vor jedem holt es sich die Zusage des Servers („weiter“): Der Auftrag
    // gehört dann diesem Fenster, und das Etikett ist als begonnen vermerkt (print_hand.go).
    function hand(p, j) {
      var total = j.labels.length, n = j.done, stand = j.stand; // stand: Nummer des Standes, den der Server zuletzt genannt hat
      function tell(more, tries) {
        return post(p, Object.assign({ gedruckt: n, hand_stand: stand }, more)).then(function (a) {
          return a.state === 'warten' && tries > 1 ? pause(800).then(function () { return tell(more, tries - 1); }) : a;
        });
      }
      function mine(open) { return { done: n, total: total, stand: stand, open: open }; }
      // unclear: Vielleicht hat DYMO Connect das Etikett doch angenommen
      function halt(err, unclear) {
        return tell({ hand_was: 'frei', hand_offen: unclear ? 1 : '' }, 1).then(function (a) {
          if (a.state === 'warten') partly(p, mine(unclear), err);
          else if (a.state === 'bereit' && !a.busy) partly(p, a, err);
          else settle(p, a);
        });
      }
      function step() {
        if (stop && n < total) return halt('', false);
        if (n >= total) return next();
        // erst DYMO Connect suchen, dann die Zusage holen: So liegt zwischen ihr und dem Druck nichts, was dauert
        return W.pdhDymo.status(j.service_port).then(next, function (e) { return halt(e.message, false); });
      }
      function next() {
        var asked = Date.now();
        return tell({ hand_was: 'weiter' }, 3).then(function (a) {
          if (a.state === 'warten') { partly(p, mine(false), T('Der Server antwortet nicht.')); return null; }
          if (a.state !== 'bereit' || !a.success) return settle(p, a);
          stand = a.stand;
          return W.pdhDymo.print(j.service_port, j.printer_name, j.labels[n], asked + 30000).then(function () {
            n++;
            say(bar, count(mine(false)), 'info');
            return step();
          }, function (e) { return e.late ? step() : halt(e.message, !e.unsent); }); // late: der PC hat geschlafen, Zusage erneuern
        });
      }
      return step();
    }
    function count(j) { return j.done + ' ' + T('von') + ' ' + j.total + ' ' + T('Etiketten gedruckt') + '.'; }
    function elsewhere(j) { return T('Dieser Auftrag wird gerade in einem anderen Fenster gedruckt.') + ' ' + count(j); }
    // partly: unterbrochen. Beim begonnenen Etikett (open) entscheidet die Person, ob es gedruckt wurde.
    function partly(p, j, err) {
      open = p; hold = true; jobs[p.to] = p.job;
      function go(n) {
        return function () { run(p, { gedruckt: n, hand_stand: j.stand, hand_was: n >= j.total ? 'weiter' : '' }); };
      }
      if (j.done >= j.total) { ask(bar, T('Alles gedruckt, aber der Vermerk fehlt noch.'), [['Vermerk nachholen', go(j.done)]]); return; }
      var text = count(j) + ' ' + (err ? err + ' ' : '');
      if (j.open) {
        ask(bar, text + T('Bitte am Drucker nachsehen, was aus diesem Etikett geworden ist:') + ' ' + (j.done + 1), [['Gedruckt', go(j.done + 1)], ['Nicht gedruckt', go(j.done)]]);
        return;
      }
      ask(bar, text, [['Rest drucken', go(j.done)], ['Von vorn drucken', function () { again(p); }]]);
    }

    W.addEventListener('beforeunload', function (e) { if (busy && open && !open.soft && !warned) e.preventDefault(); });
    // offener Auftrag dieses Ausdrucks aus einem früheren Fenster
    try {
      Object.keys(W.localStorage).forEach(function (k) { // vergessene, auch von anderen Ausdrucken
        if (k.indexOf('pdh-druck:') === 0 && !(Date.now() - JSON.parse(W.localStorage.getItem(k)).at < 12 * 3600e3)) W.localStorage.removeItem(k);
      });
      var old = JSON.parse(W.localStorage.getItem(place) || 'null');
      if (old && old.job) wait(old, T('Der Stand des letzten Auftrags wird abgefragt …'), true);
    } catch (e) { /* privater Modus */ }
    bar.addEventListener('input', function (e) { if (e.target.matches('input[type=number]')) { amounts(bar, true); refresh(); } });
    bar.addEventListener('change', function (e) { if (e.target.matches('input[type=number]')) { amounts(bar, true); refresh(); } });
    refresh();
    amounts(bar, true);
    return {
      send: send,
      refresh: refresh,
      shown: function () { if (!seen) { seen = true; refresh(); } },
      release: function () { if (hold && !busy) { open = null; hold = false; say(bar, ''); refresh(); } }, // anderer Drucker gewählt
      // false = noch nicht schließen: Der Auftrag ist unterwegs
      mayLeave: function () {
        if (!busy || !open || open.soft || warned) return true;
        warned = stop = true;
        say(bar, T('Der Auftrag ist schon unterwegs und lässt sich nicht zurückholen. Noch einmal „Abbrechen“ schließt nur die Vorschau; beim nächsten Öffnen steht hier, was daraus geworden ist.'), 'info');
        return false;
      }
    };
  }

  function sent(bar, data) {
    say(bar, data.repeat ? T('Schon gesendet:') + ' ' + data.message : data.message, 'ok');
    var b = bar.querySelector('[data-pp-print]');
    if (b) b.textContent = T('Noch einmal drucken');
  }

  // ── Vorschauseite einer PDF ────────────────────────────────
  function pdfBar(bar) {
    var data = bar.dataset, sheets = D.querySelector('.pp-sheets');
    var target = bar.querySelector('[data-pp-target]'), copies = bar.querySelector('[data-pp-copies]');
    var file = null, shown = null, frame = null, order = null;

    if (data.view) { // nur ansehen
      drawAll();
      return function () { return true; };
    }
    // Die Wahl von Drucker und Anzahl übersteht den Wechsel der Vorlage
    var kept = new URLSearchParams(W.location.hash.slice(1));
    if (kept.get('ziel') && target.querySelector('option[value="' + CSS.escape(kept.get('ziel')) + '"]')) target.value = kept.get('ziel');
    if (copies && kept.get('anzahl')) copies.value = kept.get('anzahl');
    function sync(busy) { if (copies) copies.disabled = busy || target.value === 'pc'; }
    order = orders(bar, {
      url: data.post, sync: sync, current: function () { return target.value; }, soft: function (to) { return to === 'pc'; },
      fields: function (to) {
        var f = { ziel: to, stand: data.stand || '' };
        if (copies && to !== 'pc') f.anzahl = copies.value;
        return f;
      },
      done: function (to, j) { if (to === 'pc') then(j); else sent(bar, j); }
    });
    target.addEventListener('change', function () { order.release(); order.refresh(); });

    bar.querySelectorAll('[data-pp-param]').forEach(function (sel) {
      sel.addEventListener('change', function () {
        var u = new URL(W.location.href);
        if (sel.value) u.searchParams.set(sel.dataset.ppParam, sel.value); else u.searchParams.delete(sel.dataset.ppParam);
        u.searchParams.set('zurueck_zu', data.back);
        u.hash = new URLSearchParams({ ziel: target.value, anzahl: copies ? copies.value : '1' }).toString();
        W.location.replace(u.href);
      });
    });

    function printBlob(blob) {
      var url = URL.createObjectURL(blob);
      if (touchDevice() || navigator.pdfViewerEnabled === false) {
        say(bar, T('Dieses Gerät druckt aus der geöffneten Datei:') + ' ', 'info');
        var a = D.createElement('a');
        a.href = url; a.target = '_blank'; a.rel = 'noopener'; a.textContent = T('PDF öffnen');
        bar.querySelector('.pp-msg').appendChild(a);
        return;
      }
      if (frame) frame.remove();
      frame = D.createElement('iframe');
      frame.setAttribute('aria-hidden', 'true');
      frame.tabIndex = -1;
      frame.style.cssText = 'position:fixed;right:0;bottom:0;width:1px;height:1px;border:0;opacity:0';
      frame.addEventListener('load', function () {
        W.setTimeout(function () {
          try { frame.contentWindow.focus(); frame.contentWindow.print(); } catch (e) { W.open(url, '_blank', 'noopener'); }
        }, 100);
      });
      frame.src = url;
      D.body.appendChild(frame);
      say(bar, T('Der Druckdialog ist offen.'), 'ok');
    }

    // Einmal geholt, danach auf dieser Seite wiederverwendet: Drucken und Speichern nehmen dieselbe Datei. Vom Original gibt
    // es nur ein Exemplar – dort holt jeder weitere Klick die Kopie.
    var then = null;
    function withFile(f) {
      if (file) { f(file); return; }
      then = function (j) { if (!data.single) file = j; f(j); };
      if (data.mirror) { // Ersatzserver, nur lesen: ohne Vermerk
        fetchRaw().then(function (r) { return r.blob(); }).then(function (b) { then({ blob: b }); }).catch(function (e) { if (!staleRaw(e)) say(bar, e.message, 'err'); });
        return;
      }
      order.send('pc');
    }

    bar.querySelector('[data-pp-print]').addEventListener('click', function () {
      if (target.value === 'pc') withFile(function (j) { printBlob(j.blob); }); else order.send(target.value);
    });
    bar.querySelector('[data-pp-save]').addEventListener('click', function () {
      withFile(function (j) { saveBlob(j.blob, j.name || data.file); say(bar, T('Gespeichert.'), 'ok'); });
    });
    var dep = bar.querySelector('[data-pp-deposit]');
    if (dep) dep.addEventListener('submit', function (e) {
      if (dep.dataset.sent) { e.preventDefault(); return; }
      dep.dataset.sent = '1';
      say(bar, T('Wird gesendet …'), 'info');
    });
    // Zurück aus dem Verlauf: Vielleicht ist inzwischen abgelegt – die Seite neu bewerten
    W.addEventListener('pageshow', function (e) { if (e.persisted && dep) W.location.reload(); });

    drawAll();
    return order.mayLeave;

    // Bild der Seiten; Drucken und Speichern gehen erst, wenn etwas zu sehen ist
    function visible() { if (order) order.shown(); }
    function fetchRaw() {
      return fetch(data.raw, { credentials: 'same-origin', headers: { Accept: 'application/pdf' } }).then(function (r) {
        if (r.ok) return r;
        return r.text().then(function (t) {
          var e = new Error(r.status === 409 ? t.trim() : 'HTTP ' + r.status);
          e.stale = r.status === 409;
          throw e;
        });
      });
    }
    // Die gezeigte Datei ist nicht mehr da: neue Vorschau statt einer anderen Datei
    function staleRaw(e) {
      if (e && e.stale) ask(bar, e.message, [['Vorschau neu laden', function () { W.location.reload(); }]]);
      return !!(e && e.stale);
    }
    function plain() {
      sheets.textContent = '';
      if (touchDevice()) {
        say(bar, T('Die Vorschau lässt sich hier nicht zeichnen. Bitte zuerst ansehen:') + ' ', 'err');
        var a = D.createElement('a');
        a.href = data.raw; a.target = '_blank'; a.rel = 'noopener'; a.textContent = T('PDF öffnen');
        a.addEventListener('click', visible);
        bar.querySelector('.pp-msg').appendChild(a);
        return;
      }
      var f = D.createElement('iframe');
      f.className = 'pp-plain'; f.title = data.file;
      f.addEventListener('load', visible);
      f.src = data.raw;
      sheets.appendChild(f);
    }
    function draw(page, box) {
      var ratio = Math.min(W.devicePixelRatio || 1, 2), vp = page.getViewport({ scale: 96 / 72 * ratio });
      var c = D.createElement('canvas');
      c.width = Math.floor(vp.width); c.height = Math.floor(vp.height);
      box.replaceChildren(c);
      return page.render({ canvas: c, canvasContext: c.getContext('2d'), viewport: vp }).promise.then(visible);
    }
    function drawAll() {
      sheets.setAttribute('aria-busy', 'true');
      Promise.all([import(data.lib), fetchRaw().then(function (r) { return r.arrayBuffer(); })]).then(function (got) {
        got[0].GlobalWorkerOptions.workerSrc = data.worker;
        return got[0].getDocument({ data: new Uint8Array(got[1]) }).promise;
      }).then(function (doc) {
        shown = doc;
        var n = bar.querySelector('[data-pp-pages]');
        if (n) n.textContent = '· ' + doc.numPages + ' ' + T(doc.numPages === 1 ? 'Seite' : 'Seiten');
        // Gezeichnet ist nur, was im Bild oder nahe daran steht: ein Jahresbericht hat Hunderte Seiten
        var near = new IntersectionObserver(function (list) {
          list.forEach(function (x) {
            var box = x.target;
            box.near = x.isIntersecting;
            if (!x.isIntersecting) { if (!box.drawing) box.replaceChildren(); return; }
            if (box.drawing || box.firstChild) return;
            box.drawing = true;
            shown.getPage(Number(box.dataset.page)).then(function (p) { return draw(p, box); }).then(function () {
              box.drawing = false;
              if (!box.near) box.replaceChildren();
            }).catch(plain);
          });
        }, { rootMargin: '1200px' });
        var chain = Promise.resolve();
        for (var i = 1; i <= doc.numPages; i++) (function (no) {
          chain = chain.then(function () { return shown.getPage(no); }).then(function (p) {
            var vp = p.getViewport({ scale: 96 / 72 }), box = D.createElement('div');
            box.className = 'pp-sheet';
            box.dataset.page = no;
            box.setAttribute('role', 'img');
            box.setAttribute('aria-label', T('Seite') + ' ' + no + ' ' + T('von') + ' ' + shown.numPages);
            box.style.width = vp.width + 'px';
            box.style.aspectRatio = vp.width + ' / ' + vp.height;
            sheets.appendChild(box);
            near.observe(box);
          });
        })(i);
        return chain;
      }).catch(function (e) { if (!staleRaw(e)) plain(); }).then(function () { sheets.removeAttribute('aria-busy'); });
    }
  }

  // ── Etiketten und Kanban ───────────────────────────────────
  function labelBar(bar) {
    var target = bar.querySelector('[name="printer"]');
    var order = orders(bar, {
      url: bar.dataset.post, current: function () { return (target && target.value) || 'pc'; },
      soft: function (to) { return to === 'pc' || to === 'datei'; },
      fields: function (to) {
        var f = new URLSearchParams(new FormData(bar));
        f.set('printer', to);
        f.set('stand', bar.dataset.stand || '');
        if (to === 'datei' && target) f.set('fuer', target.value); // dasselbe Format wie im Bild
        return f;
      },
      done: function (to, j) {
        if (to === 'datei') { saveBlob(j.blob, j.name || bar.dataset.file || 'Etiketten.pdf'); say(bar, T('Gespeichert.'), 'ok'); return; }
        if (to !== 'pc') { sent(bar, j); return; }
        say(bar, T('Der Druckdialog ist offen.'), 'ok');
        W.setTimeout(function () { W.print(); }, 50);
      }
    });
    function reload(quiet) { if (!amounts(bar, quiet)) return; W.location.replace(bar.getAttribute('action') + '?' + new URLSearchParams(new FormData(bar))); }
    bar.addEventListener('submit', function (e) { e.preventDefault(); reload(); });
    bar.addEventListener('change', function (e) {
      if (!e.target.closest('[data-pp-auto]')) return;
      if (e.target.hasAttribute('data-pp-tpl')) {
        if (bar.elements.size) bar.elements.size.value = '';
        // Der Freitext der bisherigen Vorlage gilt für die neue nicht; ein selbst geschriebener bleibt.
        var note = bar.querySelector('[data-pp-note="' + e.target.name + '"]');
        if (note && note.value === note.dataset.def) note.disabled = true;
      }
      reload(true);
    });
    bar.querySelector('[data-pp-print]').addEventListener('click', function () {
      if (bar.dataset.mirror) { W.print(); return; }
      order.send((target && target.value) || 'pc');
    });
    var save = bar.querySelector('[data-pp-save]');
    if (save) save.addEventListener('click', function () { order.send('datei'); });
    // Auf dem Handy steht ein breites Etikett ganz im Bild; gedruckt wird in voller Größe (pdh-print.css, nur am Bildschirm)
    var preview = D.querySelector('.preview');
    function small() {
      var wide = 0;
      preview.style.removeProperty('--pp-fit');
      preview.querySelectorAll('.sheet,.label,.kcard').forEach(function (el) { wide = Math.max(wide, el.offsetWidth); });
      var css = W.getComputedStyle(preview), room = preview.clientWidth - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight);
      if (wide > room && room > 0) preview.style.setProperty('--pp-fit', Math.max(0.3, room / wide - 0.002).toFixed(3));
    }
    if (preview) { small(); W.addEventListener('resize', small); }
    return order.mayLeave;
  }

  // ── andere Druckseiten ─────────────────────────────────────
  function sheetBar(bar) {
    var orient = bar.querySelector('[data-pp-orient]'), style = null;
    if (orient) orient.addEventListener('change', function () {
      style = style || D.head.appendChild(D.createElement('style'));
      style.textContent = '@page{size:' + orient.value + '}';
      var doc = D.querySelector('.pp-doc');
      if (doc) doc.toggleAttribute('data-wide', /landscape/.test(orient.value));
    });
    bar.querySelector('[data-pp-print]').addEventListener('click', function () { W.print(); });
  }

  // ── Seite im Rahmen ────────────────────────────────────────
  // Rahmenteile weg, alles in voller Höhe; dieselben Regeln wie beim Drucken einer Liste (pdh.css)
  var FRAME_CSS = 'html,body{background:none!important;height:auto!important;min-height:0!important;overflow:visible!important}' +
    ':is(body,.app,.frame-app,.frame-body,.main-wrap,.frame-main,.main){display:block!important;height:auto!important;min-height:0!important;' +
    'max-height:none!important;overflow:visible!important;margin:0!important;border:0!important;box-shadow:none!important;background:none!important}' +
    ':is(.sidebar,.topbar,.context,.ctx-tabs,.rail,.ft-top,.ribbon,.ft-user,.global-footer,.pdh-resizer,.lb-noprint,.frame-dialog,.fbar,.tfa-hint,dialog){display:none!important}';

  // offPaper kennzeichnet vor jedem Druck, was reine Bedienung ist (data-pp-off, ausgeblendet in pdh-print.css): Filter,
  // Formulare, in denen noch nichts steht, zugeklappte Formulare und Karten, in denen danach nichts übrig bleibt. Ein
  // Formular mit Angaben, einer Tabelle oder einer Liste ist Inhalt und bleibt. Was der Server ins Feld geschrieben hat, ist
  // immer eine Angabe; einen bloßen Vorgabewert (heutiges Datum in einem leeren Formular) kennzeichnet die Vorlage am Feld
  // mit data-pp-default. Im Zweifel wird gedruckt.
  var OFF = '.btn,.btn-icon,.rec-tabs,[role=tablist],.list-tabs,.cat-toggle,.rec-pin,.tree-grip,.md-do,.wa-feed-add,.lb-filter,.dv-filter,.dv-chip,.dv-switch,.wa-row-acts,.ab-action,.wv-m,.dw-qa,.team-all,.lb-noprint,.asg-btn,#easy-texts,#downtime-catalog,#setup-catalog,' +
    '[data-pp-off],[hidden],template,script,style,select,input,textarea,button';
  function offPaper() {
    var main = D.querySelector('.frame-main,.main');
    if (!main) return;
    function off(el) { el.setAttribute('data-pp-off', ''); }
    function shown(el) { return el.getClientRects().length > 0; }
    function untouched(el) { // in diesem Feld hat noch niemand etwas angegeben
      var preset = el.hasAttribute('data-pp-default');
      if (el.tagName === 'SELECT') {
        return Array.prototype.every.call(el.selectedOptions, function (x) { return !x.value || (preset ? x.defaultSelected || !x.index : !x.index && !x.defaultSelected); });
      }
      if (el.type === 'checkbox' || el.type === 'radio') return !el.checked || (preset && el.defaultChecked);
      return el.value.trim() === '' || (preset && el.value === el.defaultValue);
    }
    function asks(el) { return el.matches('textarea,input:not([type=checkbox]):not([type=radio])') || /(wählen|auswählen)\s*(…|\.\.\.)?\s*$/.test(((el.options || [])[0] || {}).text || ''); }
    // was außer Bedienung in el steht; skip = zusätzlich übergehen
    function rest(el, skip) {
      var w = D.createTreeWalker(el, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, function (n) {
        return n.nodeType === 1 && (n.matches(OFF) || (skip && n.matches(skip)) || !shown(n) && !n.matches('option')) ? NodeFilter.FILTER_REJECT : NodeFilter.FILTER_ACCEPT;
      }), out = '';
      while (w.nextNode()) out += w.currentNode.nodeType === 3 ? w.currentNode.data.trim() : /^(IMG|SVG|CANVAS)$/i.test(w.currentNode.tagName) ? '*' : '';
      return out;
    }
    var touched = [];
    main.querySelectorAll('form').forEach(function (f) {
      if (!shown(f) || f.closest('td,li') || f.querySelector('table,ul,ol,dl,canvas,[data-pp-keep]') || f.hasAttribute('data-band-save')) return;
      var list = Array.prototype.filter.call(f.elements, function (el) { return /^(INPUT|SELECT|TEXTAREA)$/.test(el.tagName) && el.type !== 'hidden' && shown(el); });
      var filter = f.getAttribute('method') && f.method === 'get' && !f.matches('[hx-post],[hx-put],[hx-patch]');
      if (!list.length || (list.length > 12 && !filter)) return;
      if (filter || (list.some(asks) && list.every(untouched))) { off(f); touched.push(f); }
    });
    // Zuständigkeit am Vorgang: nur Felder, in denen etwas gewählt ist
    main.querySelectorAll('form[hx-post$="/people"]').forEach(function (f) {
      var left = false;
      f.querySelectorAll('.form-group').forEach(function (g) {
        var set = Array.prototype.some.call(g.querySelectorAll('select'), function (s) { return s.value && s.value !== '__keep__'; });
        if (set || rest(g, 'label,.form-label')) left = true; else off(g);
      });
      if (!left) off(f);
    });
    // Auswahl ohne Formular: „Aufgabe wählen …“
    main.querySelectorAll('select').forEach(function (s) { if (shown(s) && !s.closest('form,td') && !s.value && asks(s)) { off(s); touched.push(s); } });
    // Zugeklappt und nur zum Eingeben
    main.querySelectorAll('details:not([open])').forEach(function (d) {
      if (!d.closest('td,li') && d.querySelector('form,textarea,input:not([type=hidden])') && !d.querySelector('table,dl')) { off(d); touched.push(d); }
    });
    // Ein Knopf mit Text, der allein in einer Tabellenzelle steht, ist deren Inhalt; nur in einer Spalte ohne Überschrift oder
    // „Aktion“ ist er Bedienung
    main.querySelectorAll('td .btn,th .btn,td .btn-icon,th .btn-icon').forEach(function (el) {
      var cell = el.closest('td,th'), table = cell.closest('table'), head = table.tHead && table.tHead.rows[0], th = head && head.cells.length > cell.cellIndex && head.cells[cell.cellIndex];
      if (!el.textContent.trim() || cell.textContent.trim() !== el.textContent.trim()) return;
      var row = cell.parentElement; // eigene Zeile „Neue …“: nur, wenn wirklich nichts anderes darin steht
      if (el.tagName === 'BUTTON' && cell.colSpan > 1 && !el.hasAttribute('aria-expanded') && row.textContent.trim() === el.textContent.trim() &&
        !row.querySelector('input:not([type=hidden]),select,textarea,img,svg,canvas,meter,progress')) { off(row); return; }
      var col = th ? th.textContent.trim() : '';
      if (th && cell !== th && (/^(aktion(en)?)?$/i.test(col) || col === T('Aktion'))) return;
      el.setAttribute('data-pp-text', '');
    });
    main.querySelectorAll(OFF).forEach(function (el) { if (!el.closest('tr') && !el.matches('[hidden],template,script,style')) touched.push(el); });
    // Karten und Angaben, in denen nur Bedienung stand, samt Überschrift und Hinweis
    touched.forEach(function (el) {
      var box = el.parentElement && el.parentElement.closest('.card,.dw,section,fieldset,dd,.form-group');
      if (!box || box.hasAttribute('data-pp-off') || !main.contains(box) || !shown(box) || box.querySelector('input:not([type=hidden]),select,textarea') && !el.matches('form,details,select')) return;
      if (rest(box, 'h1,h2,h3,h4,.card-title,.dw-head,.rec-sub,label')) return;
      if (Array.prototype.some.call(box.querySelectorAll('input:not([type=hidden]),select,textarea'), function (x) { return shown(x) && !x.closest('[data-pp-off]'); })) return;
      if (!el.matches('form,details,select') && rest(box)) return; // Überschrift mit Text, der Knopf war nur Beiwerk
      off(box);
      if (box.tagName === 'DD' && box.previousElementSibling && box.previousElementSibling.tagName === 'DT') off(box.previousElementSibling);
    });
  }
  // Auswahl über einen Baum (verstecktes Feld, der Knopf nennt sie), wie sie beim Laden der Seite galt
  function pickText(el) {
    var box = el.closest('label,.lb-f'), pick = box && box.querySelector('.infra-compact-btn');
    return pick ? pick.textContent : '';
  }
  var picks = new Map();
  function rememberPicks() {
    D.querySelectorAll('form[method=get] input[type=hidden]').forEach(function (el) { var text = pickText(el); if (text) picks.set(el, { value: el.value, text: text }); });
  }
  // Der Filter selbst steht nicht auf dem Papier, wohl aber, wonach gefiltert ist: Sonst sähe ein Ausschnitt wie die ganze Liste aus
  function filterLine() {
    var main = D.querySelector('.frame-main,.main'), head = main && main.querySelector('.print-brand'), parts = [];
    if (!head) return;
    function addLink(a) {
      var t = a.cloneNode(true);
      t.querySelectorAll('b,i,small,span').forEach(function (x) { x.remove(); });
      if (!t.textContent.trim()) t = a;
      if (t.textContent.trim() !== T('Alle')) add(t.textContent);
    }
    function add(text) { text = text.replace(/\s+/g, ' ').trim(); if (text && parts.indexOf(text) < 0) parts.push(text); }
    var url = new URLSearchParams(W.location.search), named = {};
    function seen(el) { // auch in einem zugeklappten Bereich, nicht aber in einem anderen Reiter
      var d = el.closest('details:not([open])');
      return el.getClientRects().length > 0 || !!(d && d.getClientRects().length);
    }
    // Gefiltert ist nach dem, was der Server ins Feld geschrieben hat, nicht nach dem, was gerade erst eingetippt wurde. Felder,
    // die sofort wirken (hx-get, Filter im Browser), gelten mit ihrem jetzigen Wert.
    function applied(f, el) {
      var live = f.matches('[hx-get]') || el.matches('[hx-get],[oninput],[onkeyup],[data-wt-filter=local]');
      if (el.type === 'hidden') return picks.has(el) ? picks.get(el) : { value: el.value, text: pickText(el) };
      if (/^(checkbox|radio)$/.test(el.type)) return { on: live ? el.checked : el.defaultChecked, value: el.value };
      if (el.tagName !== 'SELECT') return { value: live ? el.value : el.defaultValue };
      var o = live ? el.selectedOptions[0] : Array.prototype.find.call(el.options, function (x) { return x.defaultSelected; }) || el.options[0];
      return { value: o ? o.value : '', text: o ? o.text : '' };
    }
    main.querySelectorAll('form').forEach(function (f) {
      if (f.method !== 'get' || !f.getAttribute('method') || f.matches('[hx-post],[hx-put],[hx-patch]') || !seen(f)) return;
      Array.prototype.forEach.call(f.elements, function (el) {
        if (!el.name || !/^(INPUT|SELECT)$/.test(el.tagName)) return;
        var is = applied(f, el), val = is.value;
        if (!val.trim()) return;
        var box = el.closest('label,.lb-f'), cap = box && box.querySelector('span'), name = ((cap && cap.textContent) || el.getAttribute('aria-label') || '').trim();
        if (el.type === 'hidden') { if (is.text) { named[el.name] = true; add(is.text); } return; }
        named[el.name] = true;
        if (/^(checkbox|radio)$/.test(el.type)) { if (is.on) add((el.labels && el.labels[0] ? el.labels[0].textContent : name)); return; }
        if (el.tagName === 'SELECT') val = is.text;
        else if (el.type === 'date') val = new Date(val + 'T00:00').toLocaleDateString(W.PDH_LOCALE || undefined);
        add((name ? name + ': ' : '') + val);
      });
    });
    // Suchfelder ohne Formular filtern im Browser, sobald man tippt
    main.querySelectorAll('input[type=search][oninput],input[type=search][onkeyup]').forEach(function (el) {
      if (!el.closest('form') && el.value.trim() && seen(el)) add((el.getAttribute('aria-label') || el.placeholder || T('Suche')).replace(/\s*…$/, '') + ': ' + el.value);
    });
    // Filter über Links: der gewählte Link nennt, wonach (Rolle, Art, Zustand …)
    main.querySelectorAll('a.active[href*="?"],a.on[href*="?"],a.btn-primary[href*="?"],a[aria-current][href*="?"]').forEach(function (a) {
      if (a.closest('.rec-tabs,[role=tablist],.list-tabs,th[aria-sort]') || a.pathname !== W.location.pathname || !seen(a)) return;
      var hit = false;
      new URLSearchParams(a.search).forEach(function (v, k) { if (v && !/^(tab|view|v|ansicht|page|seite|sort|dir|edit|neu|new|id|sel)$/.test(k) && !named[k] && url.get(k) === v) hit = true; });
      if (hit) addLink(a);
    });
    main.querySelectorAll('.list-tabs a.active').forEach(function (a) { // Reiter mit Anzahl: „Offen 3“
      addLink(a);
    });
    main.querySelectorAll('[data-pp-filter]').forEach(function (el) { add(el.getAttribute('data-pp-filter')); }); // Filter aus der Adresse, der sonst nirgends steht
    main.querySelectorAll('.plan-sel b').forEach(function (b) { add(b.textContent); }); // Auswahl im Baum
    if (!parts.length) return;
    var p = D.createElement('p');
    p.className = 'pp-filter';
    p.textContent = T('Filter') + ': ' + parts.join(' · ');
    head.after(p);
  }
  W.addEventListener('beforeprint', function () { filterLine(); offPaper(); });
  W.addEventListener('afterprint', function () { D.querySelectorAll('.pp-filter').forEach(function (el) { el.remove(); }); D.querySelectorAll('[data-pp-off]').forEach(function (el) { el.removeAttribute('data-pp-off'); }); D.querySelectorAll('[data-pp-text]').forEach(function (el) { el.removeAttribute('data-pp-text'); }); });

  // Druckregeln für das Bild einschalten: „print“ gilt, „screen“ nicht. Bedingungen zur Breite gelten wie an einem PC –
  // sonst druckte ein Blatt A4 hoch die Handyansicht (Liste ausgeblendet, nur der Baum).
  var DESK = 1366;
  function printMedia(text) {
    return text.split(',').map(function (q) {
      q = q.trim();
      if (/^not\b/i.test(q)) return q;
      if (/^(only\s+)?screen\b/i.test(q)) return 'not all';
      var ok = true;
      q = q.replace(/^(only\s+)?print\b/i, 'all').replace(/\(\s*(min|max)-width\s*:\s*([\d.]+)(px|r?em)\s*\)/gi, function (_, side, n, unit) {
        n = Number(n) * (unit.toLowerCase() === 'px' ? 1 : 16);
        if (side.toLowerCase() === 'min' ? DESK < n : DESK > n) ok = false;
        return '';
      }).split(/\s+and\s+|^and\s+|\s+and$/i).filter(function (x) { return x.trim() && x.trim() !== 'and'; }).join(' and ');
      return ok ? (q || 'all') : 'not all';
    }).join(', ');
  }
  function switchMedia(rules) {
    Array.prototype.forEach.call(rules, function (r) {
      if (r.media && /print|screen|width/i.test(r.media.mediaText)) r.media.mediaText = printMedia(r.media.mediaText);
      if (r.cssRules) switchMedia(r.cssRules);
    });
  }

  function snapshot() {
    W.dispatchEvent(new Event('beforeprint')); // trägt Datum und Ähnliches ein, wie vor einem echten Druck
    var src = D.documentElement, copy = src.cloneNode(true);
    var from = src.querySelectorAll('input,textarea,select,canvas'), to = copy.querySelectorAll('input,textarea,select,canvas');
    from.forEach(function (el, i) {
      var c = to[i];
      if (el.tagName === 'CANVAS') {
        try {
          var img = D.createElement('img');
          img.src = el.toDataURL(); img.className = el.className;
          img.style.cssText = el.style.cssText + ';width:' + el.clientWidth + 'px;max-width:100%';
          c.replaceWith(img);
        } catch (e) { /* fremdes Bild darin */ }
      } else if (el.tagName === 'TEXTAREA') c.textContent = el.value;
      else if (el.tagName === 'SELECT' && !el.multiple && el.closest('td') && el.getClientRects().length && !c.closest('[data-pp-off]')) {
        var val = D.createElement('span'); // in einer schmalen Spalte schnitte das Feld seinen Text ab
        val.textContent = el.selectedOptions[0] ? el.selectedOptions[0].text : '';
        c.replaceWith(val);
      }
      else if (el.tagName === 'SELECT') Array.prototype.forEach.call(c.options, function (o, k) { o.toggleAttribute('selected', el.options[k].selected); });
      else if (el.type === 'checkbox' || el.type === 'radio') c.toggleAttribute('checked', el.checked);
      else if (el.type !== 'password' && el.type !== 'file') c.setAttribute('value', el.value);
    });
    W.dispatchEvent(new Event('afterprint'));
    copy.querySelectorAll('script,noscript,iframe,object,embed,video,audio,dialog,base').forEach(function (el) { el.remove(); });
    copy.querySelectorAll('*').forEach(function (el) { // im Abbild läuft ohnehin nichts (sandbox)
      Array.prototype.slice.call(el.attributes).forEach(function (at) { if (/^on/i.test(at.name)) el.removeAttribute(at.name); });
    });
    copy.querySelectorAll('img[loading]').forEach(function (el) { el.removeAttribute('loading'); });
    copy.querySelectorAll('[media]').forEach(function (el) { el.setAttribute('media', printMedia(el.getAttribute('media'))); });
    copy.setAttribute('data-theme', 'light'); // Papier ist hell
    return '<!DOCTYPE html>' + copy.outerHTML;
  }

  // Teile, die erst beim Hinblättern laden (Meldungen), vor dem Druckbild holen; höchstens 3 s warten. Kommen sie nicht,
  // sagt es das Blatt, und then bekommt true.
  function loadRest(then) {
    function open() { // darin steht noch nur der Ladehinweis
      return Array.prototype.filter.call(D.querySelectorAll('.rec-msgs[hx-get]'), function (el) { return el.getClientRects().length && el.children.length === 1 && el.firstElementChild.matches('.rec-sub'); });
    }
    var left = open(), tries = 0;
    if (!left.length || !W.htmx) { then(false); return; }
    if (W.setGlobalStatus) W.setGlobalStatus('busy', T('Meldungen werden geladen…'));
    left.forEach(function (el) { W.htmx.trigger(el, 'intersect'); });
    (function wait() {
      var still = open();
      // „intersect“ wirkt nur einmal: Ist die erste Anfrage gescheitert, selbst fragen
      if (tries === 1) still.forEach(function (el) { if (!el.classList.contains('htmx-request')) W.htmx.ajax('GET', el.getAttribute('hx-get'), { source: el, target: el, swap: 'innerHTML' }); });
      if (still.length && ++tries <= 30) { W.setTimeout(wait, 100); return; }
      still.forEach(function (el) { el.firstElementChild.textContent = T('Die Meldungen fehlen hier: Sie ließen sich nicht laden.'); });
      // Das Nachladen gilt als still und meldet kein „Fertig“; eine inzwischen gezeigte Meldung bleibt stehen
      var bar = D.getElementById('global-status-footer');
      if (W.setGlobalStatus && bar && bar.classList.contains('busy')) W.setGlobalStatus('ok', 'Bereit');
      then(still.length > 0);
    })();
  }

  // cls: Klasse an <html>, die nur für das Druckbild gilt (nur ein Teil der Seite)
  var opening = false, MIN = 0.4; // kleiner liest es niemand mehr
  function page(cls) {
    if (opening) return;
    opening = true;
    loadRest(function (missing) { opening = false; show(cls, missing); });
  }
  // Auf dem Papier lässt sich nichts rollen: Kästen um eine Tabelle zeigen alles, erst dann wird gemessen und verkleinert
  function unroll(doc) {
    Array.prototype.forEach.call(doc.querySelectorAll('table'), function (t) {
      if (t.closest('.dw')) return; // Kacheln haben ihre eigenen Regeln: fit, tiles
      for (var el = t.parentElement; el && el !== doc.body; el = el.parentElement) {
        var css = doc.defaultView.getComputedStyle(el), roll = /auto|scroll/;
        if (el.clientHeight < 5) continue; // zugeklappt oder nur für Vorleseprogramme
        if (!roll.test(css.overflowX) && !roll.test(css.overflowY) && !(/hidden|clip/.test(css.overflowX) && el.scrollWidth > el.clientWidth)) continue;
        el.style.setProperty('overflow', 'visible', 'important');
        el.style.setProperty('max-height', 'none', 'important');
        if (el.scrollHeight > el.clientHeight) el.style.setProperty('height', 'auto', 'important');
      }
    });
  }
  // Was sich zur Seite rollen lässt (Zeitstrahl, Board, Tabelle in einer schmalen Kachel), wird so weit verkleinert, dass es
  // hineinpasst. true = trotzdem fehlt rechts etwas.
  function fit(doc) {
    var cut = false, page = doc.querySelector('.frame-main,.main') || doc.body;
    Array.prototype.forEach.call(page.querySelectorAll('*'), function (el) {
      if (/^(TEXTAREA|INPUT|SELECT)$/.test(el.tagName)) return;
      if (el.hasAttribute('data-pp-fit')) { el.style.zoom = ''; el.removeAttribute('data-pp-fit'); }
      if (el.clientHeight < 5 || el.scrollWidth <= el.clientWidth + 1 || !(/auto|scroll/.test(doc.defaultView.getComputedStyle(el).overflowX) || el.matches('.dw-body'))) return;
      el.setAttribute('data-pp-fit', '');
      for (var z = 1, i = 0; i < 6 && z > MIN && el.scrollWidth > el.clientWidth + 1; i++) {
        z = Math.max(MIN, z * el.clientWidth / el.scrollWidth - 0.002);
        el.style.zoom = z.toFixed(3);
      }
      if (el.scrollWidth > el.clientWidth + 1) cut = true;
    });
    return cut;
  }
  // Geöffnete Kacheln wieder wie am Schirm: vor jedem neuen Messen (anderes Format, andere Fenstergröße) nötig, sonst sieht
  // fit() nicht mehr, was sich rollen ließ.
  function untile(doc) {
    Array.prototype.forEach.call(doc.querySelectorAll('[data-pp-tile]'), function (el) {
      el.setAttribute('style', el.getAttribute('data-pp-tile'));
      el.removeAttribute('data-pp-tile');
    });
  }
  // Kacheln der Startseite haben eine feste Höhe. Auf dem Papier wächst eine Kachel, in der sonst Zeilen fehlten; die
  // Reihen des Rasters wachsen mit, damit nichts über der nächsten Kachel liegt.
  function tiles(doc) {
    untile(doc);
    Array.prototype.forEach.call(doc.querySelectorAll('.dw'), function (tile) {
      var open = Array.prototype.filter.call(tile.querySelectorAll('*'), function (el) {
        return el.clientHeight >= 5 && el.scrollHeight > el.clientHeight + 1 && !/^(TEXTAREA|SELECT)$/.test(el.tagName) &&
          (el.matches('.dw-body') || /auto|scroll/.test(doc.defaultView.getComputedStyle(el).overflowY));
      });
      if (!open.length) return;
      var boxes = [tile];
      open.forEach(function (el) { for (; el && el !== tile; el = el.parentElement) if (boxes.indexOf(el) < 0) boxes.push(el); });
      boxes.forEach(function (el) {
        el.setAttribute('data-pp-tile', el.getAttribute('style') || '');
        [['overflow', 'visible'], ['max-height', 'none'], ['height', 'auto'], ['flex', 'none']].forEach(function (x) { if (el !== tile || x[0] !== 'flex') el.style.setProperty(x[0], x[1], 'important'); });
      });
      var grid = tile.parentElement; // mehrere Kacheln teilen sich das Raster: nur den ersten Stand merken
      if (!grid) return;
      if (!grid.hasAttribute('data-pp-tile')) grid.setAttribute('data-pp-tile', grid.getAttribute('style') || '');
      grid.style.setProperty('grid-auto-rows', 'minmax(88px,auto)', 'important');
    });
  }
  function show(cls, missing) {
    if (D.querySelector('.pp-dlg')) return;
    var mark = function (on) { if (cls) D.documentElement.classList.toggle(cls, on); };
    mark(true);
    var html = snapshot(), opener = D.activeElement;
    mark(false);
    var dlg = D.createElement('dialog');
    dlg.className = 'pp-dlg';
    dlg.setAttribute('data-edit-free', ''); // die Wahl des Formats ist keine Änderung der Seite (pdh-edit.js)
    dlg.setAttribute('aria-label', T('Druckvorschau'));
    var bar = D.createElement('div');
    bar.className = 'pp-bar';
    var title = D.createElement('h2');
    title.className = 'pp-title';
    title.textContent = T('Druckvorschau');
    var name = D.createElement('small');
    name.textContent = D.title;
    title.appendChild(name);
    var lab = D.createElement('label'), cap = D.createElement('span'), orient = D.createElement('select');
    lab.className = 'pp-f';
    cap.textContent = T('Format');
    [['portrait', 'A4 hoch'], ['landscape', 'A4 quer']].forEach(function (o) { orient.add(new Option(T(o[1]), o[0])); });
    lab.append(cap, orient);
    var acts = D.createElement('div'), go = D.createElement('button'), no = D.createElement('button');
    acts.className = 'pp-acts';
    go.type = no.type = 'button';
    go.className = 'pp-btn pp-main'; no.className = 'pp-btn';
    go.textContent = T('Drucken'); no.textContent = T('Abbrechen');
    go.disabled = true;
    acts.append(go, no);
    var note = D.createElement('p');
    note.className = 'pp-note';
    note.textContent = T('Drucker, Anzahl und „Als PDF speichern“ wählst du danach im Druckdialog des Geräts.');
    function hint() { var p = D.createElement('p'); p.className = 'pp-msg'; p.dataset.state = 'err'; p.setAttribute('role', 'status'); return p; }
    var wideMsg = hint(), gone = hint();
    bar.append(title, lab, acts, note, wideMsg, gone);
    if (missing) {
      var again = D.createElement('button');
      again.type = 'button'; again.className = 'pp-btn'; again.textContent = T('Neu laden');
      again.addEventListener('click', function () { close(); page(cls); });
      gone.append(T('Die Meldungen ließen sich nicht laden und fehlen auf dem Ausdruck.'), ' ', again);
    }
    var scroll = D.createElement('div'), hold = D.createElement('div'), paper = D.createElement('div'), frame = D.createElement('iframe');
    scroll.className = 'pp-scroll'; paper.className = 'pp-paper';
    hold.style.display = 'inline-block';
    frame.setAttribute('sandbox', 'allow-same-origin allow-modals'); // keine Skripte im Abbild
    frame.title = T('Druckvorschau');
    paper.appendChild(frame); hold.appendChild(paper); scroll.appendChild(hold);
    dlg.append(bar, scroll);
    D.body.appendChild(dlg);

    var MM = 96 / 25.4, EDGE = 10, pageRule = null, NARROW = 900; // so breit rechnet A4 hoch, damit Tabellen nicht zerquetscht werden
    function layout() {
      var doc = frame.contentDocument, wide = orient.value === 'landscape';
      if (!doc || !doc.body) return;
      function rule() { if (pageRule) pageRule.textContent = '@page{size:A4 ' + orient.value + ';margin:' + EDGE + 'mm}html{zoom:' + zoom.toFixed(3) + '}'; }
      var w = (wide ? 297 : 210) * MM, inner = w - 2 * EDGE * MM, zoom = wide ? 1 : inner / NARROW, need;
      paper.style.padding = EDGE + 'mm';
      frame.style.width = inner + 'px';
      rule();
      untile(doc);
      unroll(doc);
      // Steht eine Tabelle über den Rand hinaus, alles verkleinern, statt Spalten abzuschneiden
      for (var i = 0; i < 6 && zoom > MIN && (need = doc.documentElement.scrollWidth) > Math.ceil(inner); i++) {
        zoom = Math.max(MIN, zoom * inner / need - 0.002);
        rule();
      }
      var cut = fit(doc);
      tiles(doc);
      wideMsg.textContent = !cut && doc.documentElement.scrollWidth <= Math.ceil(inner) + 1 ? '' :
        T(wide ? 'Zu breit für das Blatt, auch im Querformat: Rechts fehlt etwas.' : 'Zu breit für das Blatt: Rechts fehlt etwas. Bitte „A4 quer“ wählen.');
      frame.style.height = '0';
      frame.style.height = Math.max((wide ? 190 : 277) * MM, doc.documentElement.scrollHeight, doc.body.scrollHeight) + 'px';
      var k = Math.min(1, (scroll.clientWidth - 24) / w);
      paper.style.transform = k < 1 ? 'scale(' + k + ')' : '';
      hold.style.width = paper.offsetWidth * k + 'px';
      hold.style.height = paper.offsetHeight * k + 'px';
    }
    function ready() {
      var doc = frame.contentDocument;
      Array.prototype.forEach.call(doc.styleSheets, function (s) { try { switchMedia(s.cssRules); } catch (e) { /* fremde Datei */ } });
      doc.head.appendChild(doc.createElement('style')).textContent = FRAME_CSS;
      pageRule = doc.head.appendChild(doc.createElement('style'));
      layout();
      go.disabled = false;
      go.focus();
    }
    function close() { W.removeEventListener('resize', layout); dlg.close(); dlg.remove(); if (opener && opener.focus) opener.focus(); }
    W.addEventListener('resize', layout);
    orient.addEventListener('change', layout);
    no.addEventListener('click', close);
    dlg.addEventListener('cancel', function (e) { e.preventDefault(); close(); });
    go.addEventListener('click', function () {
      if (go.disabled) return;
      if (touchDevice()) { // dort druckt nur die Seite selbst
        close();
        W.addEventListener('afterprint', function () { mark(false); }, { once: true });
        W.setTimeout(function () { mark(true); W.print(); }, 50);
        return;
      }
      go.disabled = true;
      frame.contentWindow.focus();
      frame.contentWindow.print(); // hält an, bis der Druckdialog zu ist; Ereignisse aus dem Abbild kommen hier nicht an (keine Skripte)
      W.setTimeout(function () { if (dlg.isConnected) close(); }, 300);
    });
    dlg.showModal();
    var doc = frame.contentDocument, started = false;
    doc.open(); doc.write(html); doc.close();
    var start = function () { if (!started && dlg.isConnected) { started = true; ready(); } };
    // „complete“ gilt bei kleinen Seiten schon, bevor die Gestaltungsdateien da sind – ohne sie griffen die Druckregeln nicht
    function unstyled() { return Array.prototype.some.call(doc.querySelectorAll('link[rel=stylesheet]'), function (l) { return !l.sheet; }); }
    var tries = 0, wait = function () { // höchstens 4 s, falls ein Bild hängt
      if ((doc.readyState === 'complete' && !unstyled()) || ++tries > 40) start(); else if (dlg.isConnected) W.setTimeout(wait, 100);
    };
    wait();
  }

  W.pdhPrint = { page: page, unroll: unroll, fit: fit, tiles: tiles, untile: untile };

  function init() {
    var bar = D.querySelector('.pp-bar[data-pp]');
    if (!bar) { rememberPicks(); return; }
    var mayLeave = ({ pdf: pdfBar, label: labelBar, sheet: sheetBar })[bar.dataset.pp](bar);
    var cancel = function () { if (!mayLeave || mayLeave()) leave(bar.dataset.back); };
    bar.querySelector('[data-pp-cancel]').addEventListener('click', cancel);
    onEscape(cancel);
  }
  if (D.readyState === 'loading') D.addEventListener('DOMContentLoaded', init); else init();
})();

// Druckvorschau: Nichts wird gedruckt oder gespeichert, bevor es auf dem Bildschirm steht. Drei Verwendungen:
//   Leiste data-pp="pdf"   – Vorschauseite einer PDF (print_preview.gohtml): Bild über pdf.js, Drucken am Gerät, an einen
//                            Drucker des PDH oder „Als PDF speichern“
//   Leiste data-pp="label" – Etiketten und Kanban: Die Seite selbst ist das Bild
//   Leiste data-pp="sheet" – andere Druckseiten (A3-Report, Kataster …)
//   pdhPrint.page()        – Listen und Seiten im Rahmen: Druckbild der Seite in einem Fenster
// Jeder Auftrag hat eine Kennung (job). Kommt keine Antwort, bleibt sie gleich – der Server druckt dann nicht doppelt.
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

  function saveBlob(blob, name) {
    var a = D.createElement('a'), url = URL.createObjectURL(blob);
    a.href = url; a.download = name;
    D.body.appendChild(a); a.click(); a.remove();
    W.setTimeout(function () { URL.revokeObjectURL(url); }, 60000);
  }

  // ── Senden ─────────────────────────────────────────────────
  // sender merkt sich je Ziel die Kennung und lässt immer nur einen Auftrag gleichzeitig zu.
  function sender(bar) {
    var jobs = {}, busy = false;
    var buttons = function () { return bar.querySelectorAll('[data-pp-print],[data-pp-save],[data-pp-deposit] button'); };
    return function (key, url, fields, done) {
      if (busy) return Promise.resolve();
      busy = true;
      buttons().forEach(function (b) { b.disabled = true; });
      say(bar, T(key === 'file' ? 'Wird vorbereitet …' : 'Wird gesendet …'), 'info');
      jobs[key] = jobs[key] || newJob();
      var body = new URLSearchParams(fields);
      body.set('job', jobs[key]);
      var answered = false;
      return fetch(url, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/pdf, application/json' }, body: body }).then(function (res) {
        var pdf = /^application\/pdf/.test(res.headers.get('Content-Type') || '');
        return (pdf ? res.blob() : res.text().then(function (t) {
          try { return JSON.parse(t); } catch (e) { return { error: t.length < 300 && !/</.test(t) ? t.trim() : '' }; }
        })).then(function (data) {
          answered = true;
          if (res.status >= 500 || res.status === 409 || res.ok) delete jobs[key]; // abgeschlossen: der nächste Druck ist ein neuer Auftrag
          if (!res.ok || (!pdf && !data.success)) throw new Error(data.error || ('HTTP ' + res.status));
          return done(data);
        });
      }).catch(function (e) {
        say(bar, answered ? e.message : T('Der Server antwortet nicht. Ein zweiter Versuch druckt nicht doppelt.'), 'err');
      }).then(function () {
        // kurz gesperrt lassen: ein Doppelklick soll nicht zwei Aufträge auslösen
        W.setTimeout(function () { busy = false; buttons().forEach(function (b) { b.disabled = false; }); }, 1200);
      });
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
    var send = sender(bar), file = null, shown = null, frame = null;

    // Die Wahl von Drucker und Anzahl übersteht den Wechsel der Vorlage
    var kept = new URLSearchParams(W.location.hash.slice(1));
    if (kept.get('ziel') && target.querySelector('option[value="' + CSS.escape(kept.get('ziel')) + '"]')) target.value = kept.get('ziel');
    if (copies && kept.get('anzahl')) copies.value = kept.get('anzahl');
    function sync() { if (copies) copies.disabled = target.value === 'pc'; }
    target.addEventListener('change', sync);
    sync();

    bar.querySelectorAll('[data-pp-param]').forEach(function (sel) {
      sel.addEventListener('change', function () {
        var u = new URL(W.location.href);
        if (sel.value) u.searchParams.set(sel.dataset.ppParam, sel.value); else u.searchParams.delete(sel.dataset.ppParam);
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

    // einmal geholt, danach auf dieser Seite wiederverwendet: Drucken und Speichern nehmen dieselbe Datei
    function withFile(then) {
      if (file) { then(file); return; }
      if (data.mirror) { // Ersatzserver, nur lesen: ohne Vermerk
        fetch(data.raw, { credentials: 'same-origin', headers: { Accept: 'application/pdf' } }).then(function (r) {
          if (!r.ok) throw new Error('HTTP ' + r.status);
          return r.blob();
        }).then(function (b) { file = b; then(b); }).catch(function (e) { say(bar, e.message, 'err'); });
        return;
      }
      send('file', data.post, { ziel: 'pc' }, function (blob) { file = blob; then(blob); });
    }

    bar.querySelector('[data-pp-print]').addEventListener('click', function () {
      if (target.value === 'pc') { withFile(printBlob); return; }
      send(target.value, data.post, { ziel: target.value, anzahl: copies ? copies.value : '1' }, function (j) { sent(bar, j); });
    });
    bar.querySelector('[data-pp-save]').addEventListener('click', function () {
      withFile(function (blob) { saveBlob(blob, data.file); say(bar, T('Gespeichert.'), 'ok'); });
    });
    var dep = bar.querySelector('[data-pp-deposit]');
    if (dep) dep.addEventListener('submit', function (e) {
      if (dep.dataset.sent) { e.preventDefault(); return; }
      dep.dataset.sent = '1';
      say(bar, T('Wird gesendet …'), 'info');
    });
    // Zurück aus dem Verlauf: Der Knopf „ablegen“ gilt wieder, die Kennung bleibt – abgelegt wird trotzdem nur einmal
    W.addEventListener('pageshow', function (e) { if (e.persisted && dep) { delete dep.dataset.sent; say(bar, ''); } });

    // Bild der Seiten
    function plain() {
      sheets.textContent = '';
      if (touchDevice()) { say(bar, T('Die Vorschau lässt sich hier nicht zeichnen.'), 'err'); return; }
      var f = D.createElement('iframe');
      f.className = 'pp-plain'; f.src = data.raw; f.title = data.file;
      sheets.appendChild(f);
    }
    function draw(page, box) {
      var ratio = Math.min(W.devicePixelRatio || 1, 2), vp = page.getViewport({ scale: 96 / 72 * ratio });
      var c = D.createElement('canvas');
      c.width = Math.floor(vp.width); c.height = Math.floor(vp.height);
      box.appendChild(c);
      return page.render({ canvas: c, canvasContext: c.getContext('2d'), viewport: vp }).promise;
    }
    sheets.setAttribute('aria-busy', 'true');
    Promise.all([import(data.lib), fetch(data.raw, { credentials: 'same-origin', headers: { Accept: 'application/pdf' } }).then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.arrayBuffer();
    })]).then(function (got) {
      got[0].GlobalWorkerOptions.workerSrc = data.worker;
      return got[0].getDocument({ data: new Uint8Array(got[1]) }).promise;
    }).then(function (doc) {
      shown = doc;
      var n = bar.querySelector('[data-pp-pages]');
      if (n) n.textContent = '· ' + doc.numPages + ' ' + T(doc.numPages === 1 ? 'Seite' : 'Seiten');
      // Seiten erst zeichnen, wenn sie ins Bild kommen: ein Jahresbericht hat Hunderte
      var seen = new IntersectionObserver(function (list) {
        list.forEach(function (x) {
          if (!x.isIntersecting) return;
          seen.unobserve(x.target);
          shown.getPage(Number(x.target.dataset.page)).then(function (p) { return draw(p, x.target); }).catch(function () { plain(); });
        });
      }, { rootMargin: '800px' });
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
          seen.observe(box);
        });
      })(i);
      return chain;
    }).catch(plain).then(function () { sheets.removeAttribute('aria-busy'); });
  }

  // ── Etiketten und Kanban ───────────────────────────────────
  function labelBar(bar) {
    var send = sender(bar), target = bar.querySelector('[name="printer"]');
    function fields(to) {
      var f = new URLSearchParams(new FormData(bar));
      f.set('printer', to);
      return f;
    }
    function reload() { W.location.replace(bar.getAttribute('action') + '?' + new URLSearchParams(new FormData(bar))); }
    bar.addEventListener('submit', function (e) { e.preventDefault(); reload(); });
    bar.addEventListener('change', function (e) {
      if (!e.target.closest('[data-pp-auto]')) return;
      if (e.target.hasAttribute('data-pp-tpl') && bar.elements.size) bar.elements.size.value = '';
      reload();
    });
    bar.querySelector('[data-pp-print]').addEventListener('click', function () {
      if (bar.dataset.mirror) { W.print(); return; }
      var to = (target && target.value) || 'pc';
      send(to, bar.dataset.post, fields(to), function (j) {
        if (to === 'pc') { say(bar, T('Der Druckdialog ist offen.'), 'ok'); W.setTimeout(function () { W.print(); }, 50); return null; }
        if (!j.dymo || !j.labels) { sent(bar, j); return null; }
        var n = 0;
        return j.labels.reduce(function (p, xml) {
          return p.then(function () { return W.pdhDymo.print(j.service_port, j.printer_name, xml); }).then(function () {
            n++;
            say(bar, n + ' ' + T('von') + ' ' + j.labels.length + ' ' + T('Etiketten gesendet'), 'info');
          });
        }, Promise.resolve()).then(function () { sent(bar, { message: n + ' ' + T('von') + ' ' + n + ' ' + T('Etiketten gesendet') }); });
      });
    });
    var save = bar.querySelector('[data-pp-save]');
    if (save) save.addEventListener('click', function () {
      send('datei', bar.dataset.post, fields('datei'), function (blob) { saveBlob(blob, bar.dataset.file || 'Etiketten.pdf'); say(bar, T('Gespeichert.'), 'ok'); });
    });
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

  // cls: Klasse an <html>, die nur für das Druckbild gilt (nur ein Teil der Seite)
  function page(cls) {
    if (D.querySelector('.pp-dlg')) return;
    var mark = function (on) { if (cls) D.documentElement.classList.toggle(cls, on); };
    mark(true);
    var html = snapshot(), opener = D.activeElement;
    mark(false);
    var dlg = D.createElement('dialog');
    dlg.className = 'pp-dlg';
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
    bar.append(title, lab, acts, note);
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
      if (pageRule) pageRule.textContent = '@page{size:A4 ' + orient.value + ';margin:' + EDGE + 'mm}html{zoom:' + (wide ? 1 : ((210 - 2 * EDGE) * MM / NARROW).toFixed(3)) + '}';
      var w = (wide ? 297 : 210) * MM, inner = w - 2 * EDGE * MM;
      paper.style.padding = EDGE + 'mm';
      frame.style.width = inner + 'px';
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
    var tries = 0, wait = function () { // höchstens 4 s, falls ein Bild hängt
      if (frame.contentDocument.readyState === 'complete' || ++tries > 40) start(); else if (dlg.isConnected) W.setTimeout(wait, 100);
    };
    wait();
  }

  W.pdhPrint = { page: page };

  function init() {
    var bar = D.querySelector('.pp-bar[data-pp]');
    if (!bar) return;
    ({ pdf: pdfBar, label: labelBar, sheet: sheetBar })[bar.dataset.pp](bar);
    var cancel = function () { leave(bar.dataset.back); };
    bar.querySelector('[data-pp-cancel]').addEventListener('click', cancel);
    onEscape(cancel);
  }
  if (D.readyState === 'loading') D.addEventListener('DOMContentLoaded', init); else init();
})();

// Schichtplan und Mail im Designer (Paket 5, 0.82.356). Die Seite /design/d/{id}/edit lädt dieses Skript für Dokumente, die keine
// Zeichenfläche brauchen:
//   - Schichtplan (schedule.shift): Skizze der Seite mit dem Sonderobjekt „Planraster“; Schalter für Überschrift, Logo, Firma, Anschrift,
//     Stand, Auswahl, Verantwortliche, Pflichtangaben, Seitenzahl, Legende und das Format A4/A3.
//   - Mail (mail.*): Betreff und Text mit Variablen in {Klammern}, Fußzeile, Absendername und eine Vorschau mit Beispielwerten.
// Gespeichert wird in den Entwurf der Revision (POST doc-save, Stand gegen gleichzeitiges Speichern, Änderungsvermerk ab Revision 2).
// Alle Texte kommen über T() (Datenblock ds-t der Seite, sonst pdhT). Keine Vorlagen-Syntax in dieser Datei.
(function (G) {
  'use strict';

  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }
  function copy(v) { return JSON.parse(JSON.stringify(v)); }

  // ---------- reine Hilfen (der Node-Test prüft sie) ----------

  // Absätze einer Mail: ein Absatz je nicht leerer Zeile, getrimmt (wie der alte Editor).
  function paragraphs(text) {
    return String(text || '').replace(/\r/g, '').split('\n').map(function (s) { return s.trim(); }).filter(Boolean);
  }
  // Variablen {Name} ersetzen; ohne Beispielwert bleibt die Klammer stehen.
  function expand(text, samples) {
    return String(text || '').replace(/\{([A-Za-z0-9_]+)\}/g, function (m, k) { return own(samples || {}, k) && samples[k] !== '' ? samples[k] : m; });
  }
  // Legende in fester Reihenfolge der Schlüssel.
  function legendOrdered(on, all) {
    return (all || []).filter(function (k) { return (on || []).indexOf(k) >= 0; });
  }
  // Blöcke der Seitenskizze in der Reihenfolge des PDF; nur, was eingeschaltet ist.
  // head, foot: 'company' (Firmenkopf), 'own' (Vorgabe) oder 'none'. Nur beim eigenen zählen die Kopf- bzw. Fußschalter.
  function planBlocks(plan, head, foot) {
    var out = [], ownHead = !head || head === 'own', ownFoot = !foot || foot === 'own';
    if (head === 'company') out.push('lhead');
    if (ownHead && plan.logo) out.push('logo');
    out.push('title');
    if (ownHead && plan.company) out.push('company');
    if (ownHead && plan.address) out.push('address');
    if (plan.filters) out.push('filters');
    if (plan.stand) out.push('stand');
    if (plan.responsible) out.push('responsible');
    out.push('grid');
    if (plan.legend && plan.legend.length) out.push('legend');
    if (ownFoot && plan.legal) out.push('legal');
    if (ownFoot && plan.page_numbers) out.push('pages');
    if (foot === 'company') out.push('lfoot');
    return out;
  }

  // „Zur Prüfung“ aus dem Menüband: eingereicht wird nur der gespeicherte Stand.
  function submitStep(dirty, saving, doc, rev) {
    if (dirty || saving) return { msg: 'Bitte zuerst speichern.' };
    return { url: '/documents/' + encodeURIComponent(doc) + '/revisions/' + encodeURIComponent(rev) + '/submit?back=design' };
  }
  // „Freigeben“ aus dem Menüband: einreichen und freigeben in einem Schritt, ebenfalls nur mit dem gespeicherten Stand.
  function releaseStep(dirty, saving, doc, rev, stamp) {
    if (dirty || saving) return { msg: 'Bitte zuerst speichern.' };
    return { url: '/documents/' + encodeURIComponent(doc) + '/revisions/' + encodeURIComponent(rev) + '/submit-release', fields: { back: 'design', stand: stamp || '' } };
  }
  // Bausteine der E-Mail-Signatur: verschieben (dir -1/+1), entfernen, anfügen. Immer eine neue Liste.
  function sigMove(list, i, dir) {
    var out = list.slice(), j = i + dir;
    if (i < 0 || i >= out.length || j < 0 || j >= out.length) return out;
    var b = out[i]; out[i] = out[j]; out[j] = b;
    return out;
  }
  function sigRemove(list, i) { return list.filter(function (b, k) { return k !== i; }); }
  // Neuer Baustein mit dem Aussehen der Vorgabe seiner Art; das Logo gibt es nur einmal.
  function sigAdd(list, type, defaults) {
    if (type === 'logo' && list.some(function (b) { return b.type === 'logo'; })) return list.slice();
    var d = (defaults || []).filter(function (b) { return b.type === type; })[0];
    return list.concat([d ? copy(d) : type === 'logo' ? { type: 'logo', width: 140, space: 10 } : { type: type, size: 12 }]);
  }
  // Was gespeichert wird: automatisch oder eigene Signatur.
  function sigPayload(own, sig) { return own ? { mode: 'own', signature: sig } : { mode: 'auto', signature: null }; }
  var pure = { sigMove: sigMove, sigRemove: sigRemove, sigAdd: sigAdd, sigPayload: sigPayload, releaseStep: releaseStep, submitStep: submitStep, paragraphs: paragraphs, expand: expand, legendOrdered: legendOrdered, planBlocks: planBlocks };
  G.PDHDesignerSpecial = pure;
  if (typeof module === 'object' && module && module.exports) module.exports = pure;

  // ---------- Oberfläche (nur auf der Seite des Designers) ----------

  if (typeof document === 'undefined' || !document.getElementById('ds-boot')) return;

  var DST = {};
  try { DST = JSON.parse(document.getElementById('ds-t').textContent) || {}; } catch (e) { DST = {}; }
  var baseT = typeof G.pdhT === 'function' ? G.pdhT : function (k) { return k; };
  function T(k) { return own(DST, k) && DST[k] ? DST[k] : baseT(k); }
  var B = JSON.parse(document.getElementById('ds-boot').textContent);

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  var form = document.getElementById('ds-form'), preview = document.getElementById('ds-preview'), hint = document.getElementById('ds-hint');
  var statusEl = document.getElementById('ds-status'), saveBtn = document.getElementById('ds-save'), noteIn = document.getElementById('ds-note');
  var probEl = document.getElementById('ds-problems');
  noteIn.value = B.note || '';
  var changes = 0, dirty = false, saving = false, edited = B.edited || '', stamp = B.stamp || '';
  function say(msg, bad) { statusEl.textContent = msg || ''; statusEl.className = 'df-status' + (bad ? ' df-bad' : ''); }
  function setDirty(v) { if (v) changes++; dirty = v; saveBtn.disabled = saving || !v; if (v) say(T('Nicht gespeichert')); }

  function check(label, on, fn) {
    var l = el('label', 'check'), i = el('input');
    i.type = 'checkbox'; i.checked = !!on;
    i.addEventListener('change', function () { fn(i.checked); setDirty(true); draw(); });
    l.appendChild(i); l.appendChild(el('span', null, label));
    return l;
  }
  function group(title) { var f = el('fieldset'); f.appendChild(el('legend', null, title)); return f; }

  var PLAN = B.plan ? copy(B.plan) : null, SIZE = B.size || 'a4';
  var MAIL = B.mail ? copy(B.mail) : null;
  if (PLAN && !PLAN.legend) PLAN.legend = [];
  var HEAD = B.headMode || 'company', FOOT = B.footMode || 'company';
  var paraText = MAIL ? (MAIL.paragraphs || []).join('\n') : '';
  var subjectIn = null, textIn = null;
  // E-Mail-Signatur (nur „Mail: Absender und Fußzeile“)
  var SIG = B.general && MAIL ? copy(MAIL.signature || B.sigDefault || { blocks: [] }) : null;
  var SIGOWN = !!(SIG && MAIL.signature), sigPerson = true, sigBox = null, sigFrame = null, sigHints = null, sigTimer = null, sigSeq = 0;

  // ---------- Schichtplan ----------

  function buildPlanForm() {
    var g = group(T('Seite'));
    var l = el('label', 'df-row'); l.appendChild(el('span', 'df-lab', T('Format')));
    var s = el('select', 'form-input');
    [['a4p', T('A4 hoch')], ['a4', T('A4 quer')], ['a3', T('A3 quer')]].forEach(function (o) { var x = el('option', null, o[1]); x.value = o[0]; s.appendChild(x); });
    s.value = SIZE;
    s.addEventListener('change', function () { SIZE = s.value; setDirty(true); draw(); });
    l.appendChild(s); g.appendChild(l);
    form.appendChild(g);
    g = group(T('Kopf und Fuß'));
    if (B.letterheadModes) [['Kopf', HEAD, function (v) { HEAD = v; }], ['Fuß', FOOT, function (v) { FOOT = v; }]].forEach(function (f) {
      var ml = el('label', 'df-row'); ml.appendChild(el('span', 'df-lab', T(f[0])));
      var ms = el('select', 'form-input');
      [['company', T('Firmenkopf')], ['own', T('eigener')], ['none', T('ohne')]].forEach(function (o) { var x = el('option', null, o[1]); x.value = o[0]; ms.appendChild(x); });
      ms.value = f[1];
      ms.addEventListener('change', function () { f[2](ms.value); setDirty(true); form.textContent = ''; buildPlanForm(); draw(); });
      ml.appendChild(ms); g.appendChild(ml);
    });
    var tl = el('label', 'df-row'); tl.appendChild(el('span', 'df-lab', T('Überschrift')));
    var ti = el('input', 'form-input'); ti.type = 'text'; ti.maxLength = 80; ti.value = PLAN.title || ''; ti.placeholder = T('Schichtplan');
    ti.addEventListener('input', function () { PLAN.title = ti.value; setDirty(true); draw(); });
    tl.appendChild(ti); g.appendChild(tl);
    var anyOff = false;
    [['logo', 'Logo der Firma'], ['company', 'Firmenname'], ['address', 'Anschrift'], ['filters', 'Auswahl (Gruppe, Plan, Schichtmodell)'],
      ['stand', 'Stand mit Datum und Person'], ['responsible', 'Verantwortliche'], ['legal', 'Pflichtangaben im Fuß'], ['page_numbers', 'Seitenzahl']].forEach(function (f) {
      var c = check(T(f[1]), PLAN[f[0]], function (v) { PLAN[f[0]] = v; });
      var off = B.letterheadModes && (/^(logo|company|address)$/.test(f[0]) ? HEAD !== 'own' : /^(legal|page_numbers)$/.test(f[0]) && FOOT !== 'own');
      if (off) { anyOff = true; c.querySelector('input').disabled = true; c.title = T('Gilt nur bei eigenem Kopf bzw. Fuß.'); }
      g.appendChild(c);
    });
    if (anyOff) g.appendChild(el('p', 'df-hint', T('Graue Haken kommen aus dem Firmenkopf bzw. Firmenfuß. Zum Ändern oben bei Kopf oder Fuß „eigener“ wählen.')));
    form.appendChild(g);
    g = group(T('Legende'));
    (B.legend || []).forEach(function (lg) {
      g.appendChild(check(lg.label, PLAN.legend.indexOf(lg.key) >= 0, function (v) {
        var i = PLAN.legend.indexOf(lg.key);
        if (v && i < 0) PLAN.legend.push(lg.key);
        if (!v && i >= 0) PLAN.legend.splice(i, 1);
      }));
    });
    g.appendChild(el('p', 'df-hint', T('Einträge für externe, beantragte und Entwurfs-Einträge erscheinen nur, wenn es solche im Plan gibt.')));
    form.appendChild(g);
    form.appendChild(el('p', 'df-hint', T('Das Planraster (Wochen, Schichten, Dienste, Abwesende) zeichnet das PDH selbst und bleibt unverändert.')));
  }
  var BLOCK_TEXT = { logo: 'Logo der Firma', title: 'Überschrift', company: 'Firmenname', address: 'Anschrift', filters: 'Auswahl (Gruppe, Plan, Schichtmodell)',
    stand: 'Stand mit Datum und Person', responsible: 'Verantwortliche', grid: 'Planraster', legend: 'Legende', legal: 'Pflichtangaben im Fuß', pages: 'Seitenzahl', lhead: 'Firmenkopf', lfoot: 'Firmenfuß' };
  function drawPlan() {
    preview.textContent = '';
    var sheet = el('div', 'ds-sheet');
    sheet.style.aspectRatio = { a3: '420 / 297', a4p: '210 / 297' }[SIZE] || '297 / 210';
    (B.letterheadModes ? planBlocks(PLAN, HEAD, FOOT) : planBlocks(PLAN)).forEach(function (k) {
      if (k === 'grid') { sheet.appendChild(el('div', 'ds-grid-blk', T(BLOCK_TEXT.grid))); return; }
      var b = el('div', 'ds-blk');
      if (k === 'title') b.appendChild(el('b', null, PLAN.title || T('Schichtplan')));
      else if (k === 'legend') b.textContent = T('Legende') + ': ' + (B.legend || []).filter(function (x) { return PLAN.legend.indexOf(x.key) >= 0; }).map(function (x) { return x.label; }).join(' · ');
      else b.textContent = T(BLOCK_TEXT[k]);
      sheet.appendChild(b);
    });
    preview.appendChild(sheet);
    hint.textContent = T('Skizze der Seite: Die Blöcke zeigen, was im PDF steht und wo. Das Planraster füllt den Rest der Seite.');
  }

  // ---------- Mail ----------

  function buildMailForm() {
    var g = el('div');
    if (B.text) {
      var sl = el('label', 'df-row'); sl.appendChild(el('span', 'df-lab', T('Betreff')));
      subjectIn = el('input', 'form-input'); subjectIn.type = 'text'; subjectIn.maxLength = 200; subjectIn.value = MAIL.subject || '';
      subjectIn.addEventListener('input', function () { MAIL.subject = subjectIn.value; setDirty(true); draw(); });
      sl.appendChild(subjectIn); g.appendChild(sl);
      var tl = el('label', 'df-row'); tl.appendChild(el('span', 'df-lab', T('Text (ein Absatz je Zeile)')));
      textIn = el('textarea', 'form-input'); textIn.rows = 8; textIn.maxLength = 4000; textIn.value = paraText;
      textIn.addEventListener('input', function () { paraText = textIn.value; setDirty(true); draw(); });
      tl.appendChild(textIn); g.appendChild(tl);
    } else {
      g.appendChild(el('p', 'df-hint', T('Dieses Dokument bestimmt, ob die Mails Fußzeile und Absendernamen der Firma tragen. Die Mails mit eigenem Text (Protokoll, Statusmeldung, Passwort, Testmail) haben dazu noch einen eigenen Schalter; beide müssen es erlauben.')));
    }
    g.appendChild(check(T('Fußzeile der Firma anhängen (Ansprechpartner, Anschrift, Pflichtangaben)'), MAIL.footer, function (v) { MAIL.footer = v; }));
    g.appendChild(check(T('Firmenname als Absendername (nur bei SMTP; bei Microsoft 365 bestimmt das Postfach den Namen)'), MAIL.sender, function (v) { MAIL.sender = v; }));
    if (SIG) buildSigForm(g);
    if (B.text && B.kind !== 'mail.protocol') g.appendChild(el('p', 'df-hint', T('Fußzeile und Absendername gelten nur, wenn auch das Dokument „Mail: Absender und Fußzeile“ sie erlaubt.')));
    form.appendChild(g);
  }

  // ---------- E-Mail-Signatur ----------

  var SIG_LABEL = { contact: 'Ansprechpartner', company: 'Firmenname', address: 'Anschrift', reach: 'Telefon, E-Mail und Website', legal: 'Pflichtangaben', logo: 'Logo der Firma', text: 'Eigener Text', line: 'Trennlinie' };
  var SIG_FIELD = { title: 'Funktion', phone: 'Telefon', mobile: 'Mobil', email: 'E-Mail' };

  function sigSelect(label, options, value, fn) {
    var l = el('label', 'df-row'), s = el('select', 'form-input');
    l.appendChild(el('span', 'df-lab', label));
    options.forEach(function (o) { var x = el('option', null, o[1]); x.value = o[0]; s.appendChild(x); });
    s.value = value;
    s.addEventListener('change', function () { fn(s.value); setDirty(true); draw(); });
    l.appendChild(s);
    return l;
  }
  function sigNumber(label, b, key, min, max, std) {
    var l = el('label', 'df-row'), i = el('input', 'form-input');
    l.appendChild(el('span', 'df-lab', label));
    i.type = 'number'; i.min = min; i.max = max; i.value = b[key] || std;
    i.addEventListener('input', function () {
      var v = Math.round(Number(i.value));
      if (i.value === '' || !isFinite(v)) return;
      b[key] = Math.max(min, Math.min(max, v)); setDirty(true); draw();
    });
    i.addEventListener('change', function () { i.value = b[key] || std; });
    l.appendChild(i);
    return l;
  }
  function sigColor(b, std) {
    var l = el('label', 'df-row'), i = el('input');
    l.appendChild(el('span', 'df-lab', T('Farbe')));
    i.type = 'color'; i.value = b.color || std;
    i.addEventListener('input', function () { b.color = i.value; setDirty(true); draw(); });
    l.appendChild(i);
    return l;
  }
  function sigText(label, b, rows) {
    var l = el('label', 'df-row'), i = el(rows > 1 ? 'textarea' : 'input', 'form-input');
    l.appendChild(el('span', 'df-lab', label));
    if (rows > 1) i.rows = rows; else i.type = 'text';
    i.maxLength = 500; i.value = b.text || '';
    i.addEventListener('input', function () { b.text = i.value; setDirty(true); draw(); });
    l.appendChild(i);
    return l;
  }
  function sigButton(icon, label, off, fn) {
    var b = el('button', 'btn btn-small');
    b.type = 'button'; b.title = label; b.setAttribute('aria-label', label); b.disabled = off;
    var i = el('i', 'ti ' + icon); i.setAttribute('aria-hidden', 'true'); b.appendChild(i);
    b.addEventListener('click', fn);
    return b;
  }
  // Nach dem Umbau der Liste steht die Eingabe wieder am selben Baustein.
  function sigChange(list, focus) {
    SIG.blocks = list; setDirty(true); buildSig(); draw();
    var box = sigBox.querySelectorAll('.ds-sig')[focus];
    if (box) { var b = box.querySelector('button:not([disabled])'); if (b) b.focus(); } else { var add = sigBox.querySelector('.ds-sig-add'); if (add) add.focus(); }
  }
  function buildSig() {
    sigBox.textContent = '';
    sigBox.hidden = !SIGOWN;
    if (!SIGOWN) return;
    sigBox.appendChild(sigSelect(T('Schrift'), [['', T('wie die Mail')], ['arial', 'Arial'], ['calibri', 'Calibri'], ['verdana', 'Verdana'], ['georgia', 'Georgia']], SIG.font || '', function (v) { SIG.font = v; }));
    SIG.blocks.forEach(function (b, i) {
      var f = group(T(SIG_LABEL[b.type] || b.type)), bar = el('div', 'ds-row');
      f.className = 'ds-sig';
      bar.appendChild(sigButton('ti-arrow-up', T('Nach oben'), i === 0, function () { sigChange(sigMove(SIG.blocks, i, -1), i - 1); }));
      bar.appendChild(sigButton('ti-arrow-down', T('Nach unten'), i === SIG.blocks.length - 1, function () { sigChange(sigMove(SIG.blocks, i, 1), i + 1); }));
      bar.appendChild(sigButton('ti-trash', T('Entfernen'), false, function () { sigChange(sigRemove(SIG.blocks, i), Math.min(i, SIG.blocks.length - 2)); }));
      f.appendChild(bar);
      if (b.type === 'contact') {
        f.appendChild(sigText(T('Text davor'), b, 1));
        (B.sigFields || []).forEach(function (k) {
          f.appendChild(check(T(SIG_FIELD[k] || k), (b.fields || []).indexOf(k) >= 0, function (v) {
            b.fields = (B.sigFields || []).filter(function (x) { return x === k ? v : (b.fields || []).indexOf(x) >= 0; });
          }));
        });
        f.appendChild(check(T('Jede Angabe in eine eigene Zeile'), b.stack, function (v) { b.stack = v; }));
      }
      if (b.type === 'text') {
        f.appendChild(sigText(T('Text'), b, 3));
        f.appendChild(el('p', 'df-hint', T('Variablen') + ': ' + (B.sigVars || []).map(function (v) { return '{' + v + '}'; }).join(' ')));
      }
      if (b.type === 'logo') f.appendChild(sigNumber(T('Breite (Pixel)'), b, 'width', 40, 400, 140));
      else if (b.type === 'line') f.appendChild(sigColor(b, '#dddddd'));
      else {
        f.appendChild(sigNumber(T('Schriftgröße (Pixel)'), b, 'size', 8, 24, 12));
        f.appendChild(check(T('Fett'), b.bold, function (v) { b.bold = v; }));
        f.appendChild(sigColor(b, '#000000'));
      }
      if (b.type !== 'line') f.appendChild(sigSelect(T('Ausrichtung'), [['', T('links')], ['C', T('Mitte')], ['R', T('rechts')]], b.align || '', function (v) { b.align = v; }));
      f.appendChild(sigNumber(T('Abstand nach oben (Pixel)'), b, 'space', 0, 40, 0));
      sigBox.appendChild(f);
    });
    var add = el('label', 'df-row'), s = el('select', 'form-input ds-sig-add');
    add.appendChild(el('span', 'df-lab', T('Baustein hinzufügen')));
    s.appendChild(el('option', null, T('Bitte wählen')));
    s.options[0].value = '';
    (B.sigBlocks || []).forEach(function (k) {
      var x = el('option', null, T(SIG_LABEL[k] || k)); x.value = k;
      x.disabled = k === 'logo' && SIG.blocks.some(function (b) { return b.type === 'logo'; });
      s.appendChild(x);
    });
    s.disabled = SIG.blocks.length >= 20;
    // „change“ kommt mit der Tastatur schon beim Durchblättern; deshalb ein eigener Knopf
    var go = el('button', 'btn btn-small', T('Hinzufügen'));
    go.type = 'button';
    go.addEventListener('click', function () { if (s.value) sigChange(sigAdd(SIG.blocks, s.value, (B.sigDefault || {}).blocks), SIG.blocks.length); });
    add.appendChild(s); sigBox.appendChild(add); sigBox.appendChild(go);
  }
  function buildSigForm(host) {
    host.appendChild(sigSelect(T('Fußzeile'), [['auto', T('Automatisch aus den Firmenstammdaten')], ['own', T('Eigene Signatur')]], SIGOWN ? 'own' : 'auto', function (v) { SIGOWN = v === 'own'; buildSig(); }));
    sigBox = el('div'); host.appendChild(sigBox);
    buildSig();
  }
  // Die Vorschau zeichnet der Server mit demselben Zeichner wie der Versand.
  function drawSig() {
    if (!sigFrame) {
      preview.textContent = '';
      var l = el('label', 'check'), i = el('input');
      i.type = 'checkbox'; i.checked = sigPerson;
      i.addEventListener('change', function () { sigPerson = i.checked; drawSig(); });
      l.appendChild(i); l.appendChild(el('span', null, T('Mail mit Ansprechpartner (du); ohne Haken: automatische Mail')));
      preview.appendChild(l);
      sigFrame = el('iframe', 'ds-sig-frame');
      sigFrame.setAttribute('sandbox', ''); sigFrame.title = T('Vorschau');
      preview.appendChild(sigFrame);
      sigHints = el('ul', 'df-hints'); sigHints.setAttribute('role', 'status');
      preview.appendChild(sigHints);
    }
    clearTimeout(sigTimer);
    var seq = ++sigSeq;
    sigTimer = setTimeout(function () {
      fetch(B.urls.signature, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ signature: sigPayload(SIGOWN, SIG).signature, person: sigPerson }) })
        .then(function (r) { return r.json(); })
        .then(function (j) {
          if (seq !== sigSeq) return; // inzwischen weiter geändert
          if (j.error) { sigNote([j.error]); return; }
          sigFrame.srcdoc = '<!doctype html><meta charset="utf-8"><body style="font-family:Arial,sans-serif;font-size:14px;margin:12px"><p>…</p>' + (MAIL.footer ? j.html : '');
          sigNote(j.hints || []);
        })
        .catch(function () { if (seq === sigSeq) sigNote([T('Keine Verbindung zum Server.')]); });
    }, 300);
    hint.textContent = (MAIL.footer ? '' : T('Die Fußzeile ist ausgeschaltet.') + ' ') + T('So steht die Signatur unter den Mails des PDH. Mails aus Outlook tragen die Signatur aus Microsoft 365.');
  }
  function sigNote(list) {
    sigHints.textContent = '';
    list.forEach(function (t) { sigHints.appendChild(el('li', null, t)); });
  }

  function drawMail() {
    if (SIG) { drawSig(); return; }
    preview.textContent = '';
    var m = el('div', 'ds-mail');
    var samples = B.samples || {};
    if (B.text) {
      m.appendChild(el('p', 'ds-mail-subject', expand(MAIL.subject, samples) || T('(Betreff der Mail)')));
      m.appendChild(el('hr'));
      paragraphs(paraText).forEach(function (p) {
        var only = /^\{([A-Za-z0-9_]+)\}$/.exec(p);
        var d = el('p', null, expand(p, samples));
        if (only && !own(samples, only[1])) d.className = 'ds-raw';
        m.appendChild(d);
      });
    }
    if (MAIL.footer) m.appendChild(el('div', 'ds-foot', T('Fußzeile der Firma (Ansprechpartner, Anschrift, Pflichtangaben)')));
    if (MAIL.sender) m.appendChild(el('div', 'ds-foot', T('Absender') + ': ' + T('Firmenname')));
    preview.appendChild(m);
    hint.textContent = T('Vorschau mit Beispielwerten. Die echte Mail setzt die Werte beim Versand ein; Platzhalter ohne Beispiel bleiben in Klammern stehen.');
  }

  function draw() { if (PLAN) drawPlan(); else drawMail(); }

  // ---------- Prüfung und Speichern ----------

  var problems = (B.problems || []).slice();
  function showProblems() {
    probEl.textContent = '';
    if (!problems.length) { probEl.appendChild(el('p', 'df-hint', T('Nichts offen: das Dokument lässt sich zur Prüfung einreichen.'))); return; }
    probEl.appendChild(el('p', 'df-hint', T('Das muss vor der Prüfung noch behoben werden:')));
    var ul = el('ul', 'df-hints');
    problems.forEach(function (p) { ul.appendChild(el('li', null, p.text)); });
    probEl.appendChild(ul);
  }

  function save() {
    if (saving) return;
    if (B.needNote && !noteIn.value.trim()) { say(T('Bitte einen Änderungsvermerk eintragen.'), true); noteIn.focus(); return; }
    var body = { edited: edited, note: noteIn.value };
    if (PLAN) { body.plan = PLAN; body.size = SIZE; if (B.letterheadModes) { body.head_mode = HEAD === 'company' ? '' : HEAD; body.foot_mode = FOOT === 'company' ? '' : FOOT; } }
    else { var m = copy(MAIL); m.paragraphs = paragraphs(paraText); delete m.signature; if (SIG) { var sp = sigPayload(SIGOWN, SIG); body.signature_mode = sp.mode; if (sp.signature) m.signature = sp.signature; } body.mail = m; }
    saving = true; saveBtn.disabled = true; say(T('Speichert …'));
    var sent = changes; // was danach noch geändert wird, ist nicht gespeichert
    fetch(B.urls.save, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { return { s: r.status, j: j }; }); })
      .then(function (res) {
        saving = false;
        if (res.s === 200 && res.j.ok) {
          edited = res.j.edited || ''; stamp = res.j.stamp || ''; problems = res.j.problems || [];
          setDirty(false); showProblems(); say(T(document.querySelector('[data-ribbon-arg="submit"]') ? 'Gespeichert – als Entwurf. Zur Prüfung oder Freigeben: Menüband, Gruppe „Datei“.' : 'Gespeichert – als Entwurf. Zur Prüfung einreichst du auf der Seite des Dokuments.'));
          if (changes !== sent) setDirty(true);
        } else {
          saveBtn.disabled = false;
          say((res.j && res.j.error) || T('Das Speichern ist fehlgeschlagen.'), true);
          if (res.j && res.j.needNote) noteIn.focus();
        }
      })
      .catch(function () { saving = false; saveBtn.disabled = false; say(T('Keine Verbindung zum Server.'), true); });
  }
  saveBtn.addEventListener('click', save);
  var submitted = false;
  G.addEventListener('pageshow', function () { submitted = false; }); // „Zurück“ des Browsers
  document.addEventListener('pdh:design', function (e) {
    if (!e.detail || e.detail.cmd !== 'submit' || submitted) return;
    var step = submitStep(dirty, saving, B.doc, B.rev);
    if (step.msg) { say(T(step.msg), true); return; }
    submitted = true;
    sendStep(step);
  });
  function sendStep(step) {
    var f = document.createElement('form');
    f.method = 'post'; f.action = step.url; f.hidden = true;
    Object.keys(step.fields || {}).forEach(function (k) {
      var i = document.createElement('input');
      i.type = 'hidden'; i.name = k; i.value = step.fields[k];
      f.appendChild(i);
    });
    document.body.appendChild(f);
    f.submit();
  }
  document.addEventListener('pdh:design', function (e) {
    if (!e.detail || e.detail.cmd !== 'release' || submitted) return;
    var step = releaseStep(dirty, saving, B.doc, B.rev, stamp);
    if (step.msg) { say(T(step.msg), true); return; }
    submitted = true; // auch während der Rückfrage kein zweites Absenden
    var ask = G.pdhConfirm ? G.pdhConfirm({ text: T('Revision freigeben? Danach ist sie unveränderlich.'), ok: T('Freigeben') }) : Promise.resolve(false);
    ask.then(function (ok) {
      var now = ok ? releaseStep(dirty, saving, B.doc, B.rev, stamp) : null; // seit der Frage nichts geändert?
      if (!now || now.msg) { submitted = false; if (now) say(T(now.msg), true); return; }
      sendStep(now);
    }, function () { submitted = false; });
  });
  noteIn.addEventListener('input', function () { setDirty(true); });
  (G.pdhDirtyChecks = G.pdhDirtyChecks || []).push(function () { return dirty || saving; });
  G.addEventListener('beforeunload', function (ev) { if (dirty) { ev.preventDefault(); ev.returnValue = ''; } });
  document.addEventListener('keydown', function (ev) {
    if ((ev.ctrlKey || ev.metaKey) && (ev.key === 's' || ev.key === 'S')) { ev.preventDefault(); if (!saveBtn.disabled) save(); }
  });

  if (PLAN) buildPlanForm(); else buildMailForm();
  // Menü- und Knopfleiste (pdh-designer-insert.js): Datei, Variable einfügen (Betreff und Text der Mail), Vorschau.
  (function () {
    var PI = G.PDHInsert, host = document.getElementById('pdi-bar');
    if (!PI || !host) return;
    var PX = PI.T, samples = B.samples || {};
    var last = null;
    form.addEventListener('focusin', function (e) { if (e.target === subjectIn || e.target === textIn) last = e.target; });
    function item(label, ic, fn) { return { label: label, icon: ic, fn: fn }; }
    var cfg = {
      say: function (m) { say(m); },
      menus: [{ label: PX('Datei'), items: [item(PX('Speichern'), 'ti-device-floppy', function () { if (!saveBtn.disabled) save(); })] }],
      preview: function () { preview.scrollIntoView({ block: 'nearest' }); draw(); }
    };
    if (!PLAN && B.text) {
      cfg.vars = {
        fields: (B.vars || []).map(function (v) { return { key: v.key, label: v.label, sample: own(samples, v.key) ? String(samples[v.key]).replace(/\s+/g, ' ').slice(0, 80) : '', group: PX('Variablen') }; }),
        pick: function (f) {
          var t = last && form.contains(last) ? last : textIn, ins = PI.token(f.key);
          var r = PI.insertText(t.value, t.selectionStart, t.selectionEnd, ins);
          t.value = r.value; t.dispatchEvent(new Event('input', { bubbles: true }));
          try { t.focus(); t.setSelectionRange(r.caret, r.caret); } catch (e) { /* Schreibmarke nur Komfort */ }
          return PX('{name} steht jetzt im Text.').replace('{name}', f.label);
        }
      };
    }
    PI.mount(host, cfg);
  })();
  draw();
  showProblems();
})(typeof window !== 'undefined' ? window : globalThis);

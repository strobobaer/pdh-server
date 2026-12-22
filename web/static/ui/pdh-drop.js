// Dateien an einen Datensatz hängen (0.82.325): Büroklammer im Menüband (Aktion „rec-attach“) und Ziehen von
// Dateien auf einen Listeneintrag, eine Kachel oder eine Boardkarte – zugeklappt oder aufgeklappt. Ziel ist jedes
// Element mit data-drop-ref="art:id" (Anhangsart wie /api/v1/attachments/{art}/{id}); Kacheln der Startseite und
// Boardkarten nennen ihre Art in data-feed-kind bzw. data-kind. Nur Datei-Ziehen (dataTransfer.types enthält
// „Files“) löst den Upload aus; das Ziehen von Karten im Board läuft unverändert. Verkleinern, Größengrenzen und
// Meldungen wie im vorhandenen Upload (pdh-image.js, pdh-attachments.js). Das Recht prüft der Server beim Ablegen
// (apiAttachmentWrite, 403 → Hinweis). Keine Vorlagen-Syntax; Texte über pdhT.
(function () {
  'use strict';
  if (window.pdhDrop) return;
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var KIND_REF = { maintenance: 'maintenance_task' }; // Art im Lesebereich → Art der Anhänge
  var ALLOWED = { ticket: 1, fault: 1, task: 1, maintenance_task: 1, project: 1, kvp: 1, setup: 1 };
  var over = null, depth = 0;

  function hasFiles(e) {
    var t = e.dataTransfer && e.dataTransfer.types;
    if (!t) return false;
    for (var i = 0; i < t.length; i++) if (t[i] === 'Files') return true;
    return false;
  }
  // Ziel unter dem Zeiger: data-drop-ref, sonst Kachel (a.dw-li) bzw. Karte (.wa-card) mit Art und Kennung
  function targetOf(el) {
    var t = el && el.closest ? el.closest('[data-drop-ref],a.dw-li[data-feed-kind][data-feed-id],.wa-card[data-kind][data-id]') : null;
    if (!t) return null;
    var ref = t.getAttribute('data-drop-ref');
    if (!ref) {
      var k = t.getAttribute('data-feed-kind') || t.getAttribute('data-kind'), id = t.getAttribute('data-feed-id') || t.getAttribute('data-id');
      ref = (KIND_REF[k] || k) + ':' + id;
    }
    var p = ref.split(':');
    if (p.length !== 2 || !ALLOWED[p[0]] || !/^[0-9a-f-]{36}$/i.test(p[1])) return null;
    return { el: t, art: p[0], id: p[1] };
  }
  function mark(t) {
    // bei einer Tabellenzeile trägt die erste Zelle das Schild (::after der Zeile gibt es nicht)
    var lab = function (el) { return el.tagName === 'TR' && el.cells && el.cells[0] ? el.cells[0] : el; };
    if (over && over.el !== (t && t.el)) { over.el.classList.remove('pdh-drop-over'); lab(over.el).removeAttribute('data-drop-text'); }
    over = t;
    if (t) { t.el.classList.add('pdh-drop-over'); lab(t.el).setAttribute('data-drop-text', T('Datei hier ablegen')); }
  }
  function say(ok, text, detail) {
    if (ok && typeof window.setGlobalStatus === 'function') window.setGlobalStatus('ok', text, 100, T('Keine Fehler'));
    else if (!ok && typeof window.showGlobalError === 'function') window.showGlobalError(text, detail || text);
  }

  // Dateien aufbereiten (verkleinern) und an art:id schicken
  function upload(art, id, files, el) {
    files = Array.prototype.slice.call(files || []);
    if (!files.length) return Promise.resolve();
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('busy', T('Dateien werden hochgeladen …'), 40, '');
    var prep = window.pdhImage && window.pdhImage.prepare
      ? window.pdhImage.prepare(files, { maxTotalMB: 60 }) : Promise.resolve({ files: files, errors: [], shrunk: 0 });
    return prep.then(function (r) {
      if (r.errors && r.errors.length) say(false, r.errors[0], r.errors.join('\n'));
      if (!r.files.length) return;
      var fd = new FormData();
      r.files.forEach(function (f) { fd.append('files', f); });
      return fetch('/api/v1/attachments/' + art + '/' + id, { method: 'POST', body: fd, credentials: 'same-origin' }).then(function (res) {
        if (res.status === 403) throw new Error(T('Dafür fehlt dir das Recht'));
        var big = window.pdhImage && res.status === 413 ? window.pdhImage.failText(413, r.files, res) : '';
        if (big) throw new Error(big);
        return res.json().catch(function () { return {}; }).then(function (j) {
          if (!res.ok || !j.success) throw new Error(j.error || T('Upload fehlgeschlagen'));
          say(true, T('Dateien hochgeladen.'));
          var skip = window.pdhImage ? window.pdhImage.skipped(res) : '';
          if (skip) say(false, skip, skip);
          bump(el, r.files.length);
          if (typeof window.loadAttachmentGallery === 'function') window.loadAttachmentGallery(art, id);
          document.body.dispatchEvent(new CustomEvent('pdh:attachments-changed', { detail: { refType: art, refId: id } }));
        });
      });
    }).catch(function (err) {
      say(false, T('Upload fehlgeschlagen'), err && err.message ? err.message : String(err));
    });
  }
  // Dokumentenzähler am Ziel nachziehen, wenn es einen gibt (data-doc-n)
  function bump(el, n) {
    var c = el && el.querySelector ? el.querySelector('[data-doc-n]') : null;
    if (!c) return;
    var v = parseInt(c.textContent, 10);
    c.textContent = String((isNaN(v) ? 0 : v) + n);
    c.hidden = false;
  }

  // Büroklammer im Menüband: Dateidialog (am Handy auch Kamera), mehrere Dateien
  function pick(ref) {
    var p = String(ref || '').split(':');
    if (p.length !== 2 || !ALLOWED[p[0]]) return;
    var inp = document.createElement('input');
    inp.type = 'file';
    inp.multiple = true;
    inp.accept = 'image/*,application/pdf,.doc,.docx,.xls,.xlsx,.txt,.csv';
    inp.style.display = 'none';
    inp.addEventListener('change', function () {
      var files = inp.files;
      var row = document.querySelector('[data-drop-ref="' + ref + '"]') || null;
      upload(p[0], p[1], files, row).then(function () { inp.remove(); });
    });
    document.body.appendChild(inp);
    inp.click();
  }

  document.addEventListener('dragenter', function (e) {
    if (!hasFiles(e)) return;
    depth++;
    var t = targetOf(e.target);
    if (t) { e.preventDefault(); e.stopPropagation(); }
    mark(t);
  }, true);
  document.addEventListener('dragover', function (e) {
    if (!hasFiles(e)) return;
    var t = targetOf(e.target);
    if (!t) return; // kein Ziel: Browser-Verhalten bleibt (andere Ablageflächen der Seite)
    e.preventDefault();
    e.stopPropagation(); // das Board reagiert nur auf Karten, nicht auf Dateien
    if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
    if (!over || over.el !== t.el) mark(t);
  }, true);
  document.addEventListener('dragleave', function (e) {
    if (!hasFiles(e)) return;
    depth = Math.max(0, depth - 1);
    if (over && !over.el.contains(e.relatedTarget)) mark(null);
  }, true);
  document.addEventListener('drop', function (e) {
    depth = 0;
    if (!hasFiles(e)) return;
    var t = targetOf(e.target);
    mark(null);
    if (!t) return;
    e.preventDefault();
    e.stopPropagation();
    upload(t.art, t.id, e.dataTransfer.files, t.el);
  }, true);
  document.addEventListener('dragend', function () { depth = 0; mark(null); }, true);

  window.pdhDrop = { pick: pick, upload: upload };
})();

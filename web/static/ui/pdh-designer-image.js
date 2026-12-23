// Bildauswahl der Designer (0.82.371): ein Dialog mit Vorschaukacheln, Suche und Quellen (Firmenlogos und Hintergründe, Bilder, die schon in
// Dokumenten des Designers liegen, Bilder der Anhänge im PDH). Der Server liefert nur, was die Person sehen darf (design_images.go);
// die Auswahl wird als Bild des Dokuments übernommen und die Kennung dieses Bildes an die Zeichenfläche gegeben. Hochladen bleibt möglich.
// Reine Rechenfunktionen oben (per Node testbar), Oberfläche unten. Keine Vorlagen-Syntax; Texte über PDHInsert.T bzw. pdhT.
(function (G) {
  'use strict';

  // ---------- Rechnen ----------

  var SOURCES = [['all', 'Alle Quellen'], ['brand', 'Firmenlogos und Hintergründe'], ['asset', 'Schon im Designer benutzt'], ['file', 'Dateien aus dem PDH']];

  // Adresse der Liste: Quelle, Suchtext und Startposition.
  function listURL(base, src, q, next) {
    var p = [];
    if (src && src !== 'all') p.push('src=' + encodeURIComponent(src));
    if (q) p.push('q=' + encodeURIComponent(q));
    if (next) p.push('next=' + encodeURIComponent(String(next)));
    return base + (p.length ? (base.indexOf('?') >= 0 ? '&' : '?') + p.join('&') : '');
  }

  // Hängt neue Kacheln an und lässt doppelte Kennungen weg.
  function mergeItems(have, more) {
    var seen = {}, out = [];
    (have || []).concat(more || []).forEach(function (it) {
      if (!it || typeof it.ref !== 'string' || seen[it.ref]) return;
      seen[it.ref] = true; out.push(it);
    });
    return out;
  }

  // Nur Vorschauadressen des eigenen Servers (zweite Schranke; maßgebend ist die Prüfung des Servers).
  function safeThumb(u) { return typeof u === 'string' && u.indexOf('/design/') === 0 && u.indexOf('//') < 0; }

  // ---------- Oberfläche ----------

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function T(k) { return G.PDHInsert && G.PDHInsert.T ? G.PDHInsert.T(k) : (typeof G.pdhT === 'function' ? G.pdhT(k) : k); }

  // opts: { listUrl, useUrl, onPick(assetId), onUpload(), onError(msg) }
  function open(opts) {
    var back = el('div', 'pdi-img-back'), dlg = el('div', 'pdi-img');
    dlg.setAttribute('role', 'dialog'); dlg.setAttribute('aria-modal', 'true'); dlg.setAttribute('aria-label', T('Bild auswählen'));
    var head = el('div', 'pdi-img-head'), h = el('h3', null, T('Bild auswählen'));
    var close = el('button', 'btn btn-small', T('Schließen')); close.type = 'button';
    head.appendChild(h); head.appendChild(close);
    var q = el('input', 'form-input'); q.type = 'search'; q.placeholder = T('Bilder suchen …'); q.setAttribute('aria-label', T('Bilder suchen …'));
    var tabs = el('div', 'pdi-img-tabs'); tabs.setAttribute('role', 'group');
    var grid = el('div', 'pdi-img-grid'), msg = el('p', 'pdi-img-msg'); msg.setAttribute('role', 'status'); msg.setAttribute('aria-live', 'polite');
    var moreBtn = el('button', 'btn btn-small', T('Mehr laden')); moreBtn.type = 'button'; moreBtn.hidden = true;
    var foot = el('div', 'pdi-img-foot');
    var up = el('button', 'btn btn-small', T('Neues Bild hochladen …')); up.type = 'button';
    foot.appendChild(up); foot.appendChild(moreBtn);
    dlg.appendChild(head); dlg.appendChild(q); dlg.appendChild(tabs); dlg.appendChild(grid); dlg.appendChild(msg); dlg.appendChild(foot);
    back.appendChild(dlg);

    var src = 'all', items = [], next = 0, seq = 0, busy = false, timer = 0, prev = document.activeElement;
    var tabBtns = {};
    SOURCES.forEach(function (s) {
      var b = el('button', 'btn btn-small', T(s[1])); b.type = 'button'; b.setAttribute('aria-pressed', s[0] === src ? 'true' : 'false');
      b.addEventListener('click', function () { src = s[0]; Object.keys(tabBtns).forEach(function (k) { tabBtns[k].setAttribute('aria-pressed', k === src ? 'true' : 'false'); }); load(true); });
      tabBtns[s[0]] = b; tabs.appendChild(b);
    });

    function shut() {
      document.removeEventListener('keydown', onKey, true);
      if (back.parentNode) back.parentNode.removeChild(back);
      try { if (prev && prev.focus) prev.focus(); } catch (e) { /* Fokus nur Komfort */ }
    }
    function onKey(ev) { if (ev.key === 'Escape') { ev.preventDefault(); ev.stopPropagation(); shut(); } }
    function fail(m) { msg.textContent = m; if (opts.onError) opts.onError(m); }

    function draw() {
      grid.textContent = '';
      items.forEach(function (it) {
        var b = el('button', 'pdi-img-tile'); b.type = 'button'; b.title = it.label || '';
        if (safeThumb(it.thumb)) { var im = el('img'); im.loading = 'lazy'; im.alt = ''; im.src = it.thumb; im.draggable = false; b.appendChild(im); }
        b.appendChild(el('span', null, (it.label || '–')));
        b.addEventListener('click', function () { choose(it, b); });
        grid.appendChild(b);
      });
      msg.textContent = items.length ? '' : (busy ? '' : T('Keine Bilder gefunden.'));
    }

    function load(reset) {
      if (reset) { items = []; next = 0; moreBtn.hidden = true; }
      var my = ++seq; busy = true;
      fetch(listURL(opts.listUrl, src, q.value.trim(), next), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.json() : Promise.reject(new Error('http')); })
        .then(function (j) {
          if (my !== seq) return;
          busy = false;
          items = mergeItems(items, j.items);
          next = j.next || 0;
          moreBtn.hidden = !(j.more && src !== 'all' && src !== 'brand');
          draw();
        })
        .catch(function () { if (my !== seq) return; busy = false; fail(T('Die Bilder lassen sich nicht laden.')); });
    }

    function choose(it, btn) {
      btn.disabled = true;
      fetch(opts.useUrl, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ref: it.ref }) })
        .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { if (!r.ok || !j.id) throw new Error((j && j.error) || ''); return j; }); })
        .then(function (j) { shut(); opts.onPick(j.id); })
        .catch(function (e) { btn.disabled = false; fail((e && e.message) || T('Das Bild lässt sich nicht holen.')); });
    }

    close.addEventListener('click', shut);
    back.addEventListener('click', function (ev) { if (ev.target === back) shut(); });
    up.addEventListener('click', function () { shut(); if (opts.onUpload) opts.onUpload(); });
    moreBtn.addEventListener('click', function () { load(false); });
    q.addEventListener('input', function () { clearTimeout(timer); timer = setTimeout(function () { load(true); }, 250); });
    document.addEventListener('keydown', onKey, true);
    document.body.appendChild(back);
    q.focus();
    load(true);
    return { close: shut };
  }

  G.PDHImage = { open: open, listURL: listURL, mergeItems: mergeItems, safeThumb: safeThumb, SOURCES: SOURCES };
  if (typeof module !== 'undefined' && module.exports) module.exports = G.PDHImage;
})(typeof window !== 'undefined' ? window : globalThis);

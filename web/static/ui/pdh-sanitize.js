/* Bereinigung von HTML aus Word- und Excel-Vorschauen (mammoth, SheetJS).
 *
 * Eigene Positivliste statt Fremdbibliothek: Das HTML wird in einem inerten
 * Dokument (DOMParser, keine Skripte, keine Bilder geladen) gelesen und
 * Knoten für Knoten in neue Elemente kopiert. Übernommen werden nur erlaubte
 * Tags und Attribute; alles andere fällt weg (gefährliche Tags samt Inhalt).
 * Links nur http, https, mailto oder Anker; Bilder nur data:image/… oder blob:.
 */
(function (root) {
  'use strict';
  // Tags, die samt Inhalt verschwinden
  var DROP = {script: 1, style: 1, template: 1, noscript: 1, iframe: 1, frame: 1, frameset: 1, object: 1, embed: 1,
    applet: 1, svg: 1, math: 1, form: 1, input: 1, button: 1, select: 1, textarea: 1, link: 1, meta: 1, base: 1,
    head: 1, title: 1, audio: 1, video: 1, source: 1, track: 1, canvas: 1, portal: 1, dialog: 1};
  // erlaubte Tags (kleingeschrieben) mit ihren erlaubten Attributen
  var ALLOW = {
    p: [], br: [], hr: [], div: [], span: [], strong: [], b: [], em: [], i: [], u: [], s: [], strike: [], sub: [], sup: [],
    h1: [], h2: [], h3: [], h4: [], h5: [], h6: [], ul: [], ol: ['start'], li: [], blockquote: [], pre: [], code: [],
    table: [], thead: [], tbody: [], tfoot: [], tr: [], caption: [], colgroup: [], col: ['span'],
    td: ['colspan', 'rowspan'], th: ['colspan', 'rowspan'],
    a: ['href', 'title'], img: ['src', 'alt', 'width', 'height']
  };
  var IMG_OK = /^(data:image\/(png|jpe?g|gif|webp|bmp);base64,[a-z0-9+\/=\s]+|blob:[^\s]+)$/i;

  function cleanURL(v) {
    v = String(v || '').replace(/[\u0000-\u0020\u007f-\u009f\u00ad\u200b-\u200f\u2028\u2029\ufeff]/g, '');
    if (/^#[^\s]*$/.test(v)) return v;
    if (/^(https?:|mailto:)/i.test(v)) return v;
    return '';
  }
  function cleanNumber(v) { return /^\d{1,5}$/.test(String(v).trim()) ? String(v).trim() : ''; }

  // src: Knoten aus dem inerten Dokument, dst: Zielknoten, doc: Dokument zum Erzeugen
  // Tiefe: der HTML-Parser des Browsers begrenzt die Verschachtelung ohnehin; die Obergrenze hier schützt zusätzlich vor
  // einem Aufrufstapel-Überlauf bei künstlich tiefem Fremd-HTML – tiefer Liegendes fällt weg.
  var MAX_DEPTH = 200;
  function copyChildren(src, dst, doc, depth) {
    depth = depth || 0;
    if (depth > MAX_DEPTH) return;
    var kids = src.childNodes;
    for (var i = 0; i < kids.length; i++) {
      var n = kids[i];
      if (n.nodeType === 3) { dst.appendChild(doc.createTextNode(n.nodeValue)); continue; }
      if (n.nodeType !== 1) continue; // Kommentare, Anweisungen u. a. fallen weg
      var tag = String(n.tagName || n.nodeName).toLowerCase();
      if (DROP[tag] === 1) continue;
      if (!Object.prototype.hasOwnProperty.call(ALLOW, tag)) { copyChildren(n, dst, doc, depth + 1); continue; } // auspacken
      var attrs = ALLOW[tag], out = doc.createElement(tag), ok = true;
      for (var j = 0; j < attrs.length; j++) {
        var name = attrs[j], val = n.getAttribute(name);
        if (val == null) continue;
        if (name === 'href') { val = cleanURL(val); if (!val) continue; }
        else if (name === 'src') { val = String(val).trim(); if (!IMG_OK.test(val)) { ok = false; continue; } }
        else if (name === 'colspan' || name === 'rowspan' || name === 'span' || name === 'start' || name === 'width' || name === 'height') { val = cleanNumber(val); if (!val) continue; }
        out.setAttribute(name, val);
      }
      if (tag === 'img' && (!ok || !out.getAttribute('src'))) continue; // Bild ohne erlaubte Quelle
      if (tag === 'a') { out.setAttribute('rel', 'noopener noreferrer'); out.setAttribute('target', '_blank'); }
      copyChildren(n, out, doc, depth + 1);
      dst.appendChild(out);
    }
  }

  // sanitizeTree: Wurzel eines gelesenen Dokuments → neues DocumentFragment
  function sanitizeTree(srcRoot, doc) {
    var frag = doc.createDocumentFragment();
    copyChildren(srcRoot, frag, doc);
    return frag;
  }
  // sanitizeHTML: HTML-Text → bereinigtes DocumentFragment (nie innerHTML auf Fremdtext)
  function sanitizeHTML(html) {
    var parsed = new DOMParser().parseFromString(String(html == null ? '' : html), 'text/html');
    return sanitizeTree(parsed.body, document);
  }
  root.pdhSanitizeTree = sanitizeTree;
  root.pdhSanitizeHTML = sanitizeHTML;
})(typeof window !== 'undefined' ? window : globalThis);

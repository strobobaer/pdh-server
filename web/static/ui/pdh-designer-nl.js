// Zeilenumbruch mit Alt+Enter in den Textfeldern aller Designer (0.82.371).
// Enter allein bleibt wie bisher: in einzeiligen Feldern bestätigt es, in Textfeldern mit mehreren Zeilen macht es eine neue Zeile.
// Alt+Enter macht in jedem Textfeld der Designer eine neue Zeile. Einzeilige Felder, die einen festen Umbruch speichern dürfen
// (Freitext des Etiketts), sind dafür kleine Textfelder (PDHNl.field): Enter bestätigt, Alt+Enter bricht um.
// Reine Rechenfunktionen oben (per Node testbar), Oberfläche unten. Keine Vorlagen-Syntax; Texte über pdhT.
(function (G) {
  'use strict';

  var HINT = 'Alt+Enter = neue Zeile';

  // Text: Datenblock pdi-t der Seite (Einfügen-Leiste), sonst pdhT, sonst der deutsche Text selbst.
  var PT = null;
  function hint() {
    if (PT === null) {
      PT = {};
      try { PT = JSON.parse(G.document.getElementById('pdi-t').textContent) || {}; } catch (e) { PT = {}; }
    }
    if (Object.prototype.hasOwnProperty.call(PT, HINT) && PT[HINT]) return PT[HINT];
    return typeof G.pdhT === 'function' ? G.pdhT(HINT) : HINT;
  }

  // Vereinheitlicht Zeilenumbrüche („\r\n“ und „\r“ werden „\n“).
  function unify(s) { return String(s == null ? '' : s).replace(/\r\n?/g, '\n'); }

  // Begrenzt Umbrüche und Länge: höchstens maxBreaks Umbrüche (weitere werden zu Leerzeichen), höchstens maxLen Zeichen.
  function limit(s, maxBreaks, maxLen) {
    var parts = unify(s).split('\n'), mb = typeof maxBreaks === 'number' ? maxBreaks : 3, out = parts[0], i;
    for (i = 1; i < parts.length; i++) out += (i <= mb ? '\n' : ' ') + parts[i];
    return typeof maxLen === 'number' && out.length > maxLen ? out.slice(0, maxLen) : out;
  }

  // Fügt an der Schreibmarke (oder statt der Auswahl) einen Umbruch ein. Gibt null zurück, wenn kein weiterer Umbruch erlaubt ist.
  function insertBreak(value, start, end, maxBreaks, maxLen) {
    value = unify(value);
    var s = typeof start === 'number' ? start : value.length, e = typeof end === 'number' ? end : s, t;
    if (s > e) { t = s; s = e; e = t; }
    s = Math.max(0, Math.min(s, value.length)); e = Math.max(s, Math.min(e, value.length));
    var next = value.slice(0, s) + '\n' + value.slice(e);
    if (typeof maxBreaks === 'number' && next.split('\n').length - 1 > maxBreaks) return null;
    if (typeof maxLen === 'number' && next.length > maxLen) return null;
    return { value: next, caret: s + 1 };
  }

  // Ist es Alt+Enter (ohne Strg/Befehl)?
  function isAltEnter(ev) { return !!ev && ev.key === 'Enter' && !!ev.altKey && !ev.ctrlKey && !ev.metaKey; }

  // Zeilen eines Textes für die Anzeige in der Zeichenfläche (Umbrüche bleiben sichtbar).
  function lineCount(s) { return unify(s).split('\n').length; }

  function intAttr(el, name) {
    var n = parseInt(el.getAttribute(name), 10);
    return isFinite(n) ? n : undefined;
  }

  // ---------- Oberfläche ----------

  function onKeydown(ev) {
    var t = ev.target;
    if (!t || t.tagName !== 'TEXTAREA' || t.readOnly || t.disabled) return;
    var single = t.hasAttribute('data-nl-single');
    if (isAltEnter(ev)) {
      var r = insertBreak(t.value, t.selectionStart, t.selectionEnd, intAttr(t, 'data-nl-max'), intAttr(t, 'maxlength'));
      ev.preventDefault();
      if (!r) return;
      t.value = r.value;
      try { t.setSelectionRange(r.caret, r.caret); } catch (e) { /* ohne Marke weiter */ }
      t.dispatchEvent(new G.Event('input', { bubbles: true }));
      return;
    }
    if (single && ev.key === 'Enter' && !ev.shiftKey && !ev.ctrlKey && !ev.metaKey && !ev.isComposing) {
      ev.preventDefault();
      t.blur(); // löst „change“ aus: bestätigt wie ein einzeiliges Feld
    }
  }

  // Ein kleines Textfeld, das einen festen Umbruch speichern darf: Enter bestätigt, Alt+Enter bricht um.
  // opts: { value, maxBreaks, maxLen, label, onChange(value) }
  function field(opts) {
    opts = opts || {};
    var ta = G.document.createElement('textarea');
    ta.className = 'form-input pdh-nl-field';
    ta.rows = Math.max(1, Math.min(4, lineCount(opts.value || '')));
    ta.value = unify(opts.value || '');
    ta.setAttribute('data-nl-single', '');
    ta.setAttribute('data-nl-max', String(typeof opts.maxBreaks === 'number' ? opts.maxBreaks : 3));
    if (opts.maxLen) ta.maxLength = opts.maxLen;
    ta.title = hint();
    if (opts.label) ta.setAttribute('aria-label', opts.label);
    ta.addEventListener('input', function () { ta.rows = Math.max(1, Math.min(4, lineCount(ta.value))); });
    ta.addEventListener('change', function () {
      var v = limit(ta.value, opts.maxBreaks, opts.maxLen);
      if (typeof opts.onChange === 'function') opts.onChange(v);
    });
    return ta;
  }

  // Erklärung als Tooltip an jedem Textfeld mit mehreren Zeilen, das noch keine hat.
  function onFocusin(ev) {
    var t = ev.target;
    if (t && t.tagName === 'TEXTAREA' && !t.title && !t.readOnly) t.title = hint();
  }

  if (typeof document !== 'undefined') {
    document.addEventListener('keydown', onKeydown, true);
    document.addEventListener('focusin', onFocusin);
  }

  G.PDHNl = { hint: hint, unify: unify, limit: limit, insertBreak: insertBreak, isAltEnter: isAltEnter, lineCount: lineCount, field: field };
  if (typeof module !== 'undefined' && module.exports) module.exports = G.PDHNl;
})(typeof window !== 'undefined' ? window : globalThis);

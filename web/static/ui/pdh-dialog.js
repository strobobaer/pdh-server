// Gemeinsames Abfragefenster (pdhConfirm): Bestätigungen erscheinen in der Mitte des sichtbaren Bildschirms – mit dem
// Firmenlogo, einer Überschrift (was passiert), einer Beschreibung (was betroffen ist und welche Folgen es hat) und einem
// Bestätigungsknopf mit passendem Verb. Ersetzt das Browserfenster confirm(), das ganz oben am Fensterrand steht.
//
// Aufrufe:
//   pdhConfirm({title, text, ok, cancel, danger}) -> Promise<boolean|null>  (oder pdhConfirm('Frage?'))
//     true: Bestätigungsknopf, false: zweiter Knopf, null: ohne Knopf geschlossen (Escape) – immer „nicht tun“
//   data-pdh-confirm="Titel? Beschreibung …" an Formular, Knopf oder Link (optional data-pdh-confirm-ok="Löschen",
//     data-pdh-confirm-danger="1|0", data-pdh-confirm-title="…")
//   hx-confirm="…" an htmx-Elementen (Ereignis htmx:confirm)
//   window.confirm(…) in alten Inline-Handlern (onsubmit/onclick/onchange): wird abgefangen, das Fenster gezeigt und die
//     Aktion nach „Ja“ erneut ausgelöst; ohne Ereignis (Zeitgeber o. Ä.) gilt das Browserfenster.
// Texte kommen über pdhT() aus dem Datenblock pdh-boot, das Logo aus PDH_BOOT.brandLogo – keine Vorlagen-Syntax hier.
(function () {
  'use strict';
  var W = typeof window !== 'undefined' ? window : {};
  var T = function (s) { return typeof W.pdhT === 'function' ? W.pdhT(s) : s; };
  var boot = function () { return W.PDH_BOOT || {}; };

  // Verb des Bestätigungsknopfs aus der Überschrift (Reihenfolge zählt, erstes Wort gewinnt)
  var VERBS = [
    [/endgültig löschen|löschen|lösche\b|gelöscht/i, 'Löschen', true],
    [/entfern/i, 'Entfernen', true],
    [/sperr/i, 'Sperren', true],
    [/verwerf/i, 'Verwerfen', true],
    [/trenn|kopplung lösen/i, 'Trennen', true],
    [/ablehn/i, 'Ablehnen', true],
    [/zurücksetz|zurück auf|wiederherstellen von/i, 'Zurücksetzen', true],
    [/deaktivier|ausschalten|abbrechen/i, 'Ja', true]
  ];
  var DANGER = /endgültig|nicht rückgängig|unwiderruf|gehen .* verloren|geht verloren|werden gelöscht|wird gelöscht/i;

  // Zerlegt eine Frage in Überschrift und Beschreibung: „Gerät sperren? Die App wird sofort gesperrt.“
  function split(msg) {
    msg = String(msg == null ? '' : msg).replace(/\s+/g, ' ').trim();
    var m = /^(.+?\?)(?:\s+(.*))?$/.exec(msg);
    if (m) return { title: m[1], text: m[2] || '' };
    return { title: T('Bitte bestätigen'), text: msg };
  }

  function describe(msg, o) {
    o = o || {};
    var s = split(msg);
    var title = o.title || s.title;
    var text = o.title ? (o.text != null ? o.text : String(msg || '')) : (o.text != null ? o.text : s.text);
    var verb = o.ok || '', danger = o.danger;
    var hay = title + ' ' + text;
    for (var i = 0; i < VERBS.length; i++) {
      if (VERBS[i][0].test(title)) {
        if (!verb) verb = VERBS[i][1] === 'Ja' ? '' : T(VERBS[i][1]);
        if (danger == null) danger = VERBS[i][2];
        break;
      }
    }
    if (danger == null) danger = DANGER.test(hay);
    return { title: title, text: text, ok: verb || T('Bestätigen'), cancel: o.cancel || T('Abbrechen'), danger: !!danger };
  }

  var queue = Promise.resolve();

  function ask(o) {
    var run = function () { return new Promise(function (resolve) { open(o, resolve); }); };
    var p = queue.then(run, run);
    queue = p.then(function () {}, function () {});
    return p;
  }

  function open(o, done) {
    var opener = document.activeElement;
    var d = document.createElement('dialog');
    d.className = 'pdh-ask' + (o.danger ? ' pdh-ask-danger' : '');
    d.setAttribute('aria-labelledby', 'pdh-ask-title');
    d.setAttribute('aria-describedby', 'pdh-ask-text');
    var head = document.createElement('div'); head.className = 'pdh-ask-head';
    var logo = boot().brandLogo;
    if (logo) {
      var img = document.createElement('img'); img.className = 'pdh-ask-logo'; img.src = logo; img.alt = boot().brandName || ''; head.appendChild(img);
    }
    var h = document.createElement('h2'); h.id = 'pdh-ask-title'; h.textContent = o.title; head.appendChild(h);
    d.appendChild(head);
    var p = document.createElement('p'); p.id = 'pdh-ask-text'; p.className = 'pdh-ask-text'; p.textContent = o.text; if (!o.text) p.hidden = true; d.appendChild(p);
    var bar = document.createElement('div'); bar.className = 'pdh-ask-bar';
    var no = document.createElement('button'); no.type = 'button'; no.className = 'btn'; no.textContent = o.cancel;
    var yes = document.createElement('button'); yes.type = 'button'; yes.className = 'btn ' + (o.danger ? 'btn-danger' : 'btn-primary'); yes.textContent = o.ok;
    bar.appendChild(no); bar.appendChild(yes); d.appendChild(bar);
    document.body.appendChild(d);
    var result = null, finished = false; // null: ohne Knopf geschlossen (Escape)
    var finish = function () {
      if (finished) return; finished = true;
      document.documentElement.classList.remove('pdh-ask-open');
      if (d.parentNode) d.parentNode.removeChild(d);
      try { if (opener && opener.focus && document.contains(opener)) opener.focus(); } catch (e) { /* Auslöser weg */ }
      done(result);
    };
    yes.addEventListener('click', function () { result = true; d.close(); });
    no.addEventListener('click', function () { result = false; d.close(); });
    d.addEventListener('close', finish);
    document.documentElement.classList.add('pdh-ask-open');
    if (typeof d.showModal === 'function') d.showModal(); else d.setAttribute('open', '');
    (o.danger ? no : yes).focus();
  }

  function pdhConfirm(a) {
    if (typeof a === 'string') a = { text: a };
    a = a || {};
    return ask(describe(a.text || '', a));
  }
  var api = { describe: describe, split: split };
  if (typeof document === 'undefined') { // Logiktest ohne Browser
    if (typeof globalThis !== 'undefined' && globalThis.__PDHDialogTest) globalThis.__PDHDialogTest = api;
    return;
  }
  window.pdhConfirm = pdhConfirm;

  // ---- data-pdh-confirm an Formularen, Knöpfen und Links --------------------------------------------------------------
  var released = new WeakSet();
  function optsFor(el, submitter) {
    var src = el.getAttribute('data-pdh-confirm') || '';
    var o = { ok: el.getAttribute('data-pdh-confirm-ok') || '', title: el.getAttribute('data-pdh-confirm-title') || '' };
    var dg = el.getAttribute('data-pdh-confirm-danger');
    if (dg != null) o.danger = dg === '1' || dg === 'true';
    var d = describe(src, o);
    // Knopfbeschriftung als Verb, wenn kurz und nicht nur ein Symbol („Löschen“, „Sperren“, „Absenden“ …)
    if (!o.ok && submitter) {
      var label = (submitter.textContent || submitter.value || '').replace(/\s+/g, ' ').trim();
      if (label && label.length <= 24 && !/^(ok|ja|weiter)$/i.test(label)) d.ok = label;
    }
    return d;
  }
  // „Abbrechen“ melden: ein Speichern über das Menüband (pdh-save.js, pdh-settings.js) wartet sonst weiter
  function cancelled(el) { try { el.dispatchEvent(new Event('pdh:confirm-cancel', { bubbles: true })); } catch (e) { /* ohne Ereignisse */ } }
  function holder(t) { return t && t.closest ? t.closest('[data-pdh-confirm]') : null; }

  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f || !f.getAttribute || !f.hasAttribute('data-pdh-confirm') || released.has(f)) return;
    e.preventDefault(); e.stopImmediatePropagation();
    var sub = e.submitter || null;
    ask(optsFor(f, sub)).then(function (ok) {
      if (!ok) { cancelled(f); return; }
      released.add(f);
      try { if (f.requestSubmit) f.requestSubmit(sub || undefined); else f.submit(); } finally { released.delete(f); }
    });
  }, true);

  document.addEventListener('click', function (e) {
    var el = holder(e.target);
    if (!el || el.tagName === 'FORM' || released.has(el)) return;
    e.preventDefault(); e.stopImmediatePropagation();
    ask(optsFor(el, el)).then(function (ok) {
      if (!ok) return;
      released.add(el);
      try { el.click(); } finally { released.delete(el); }
    });
  }, true);

  // ---- htmx: hx-confirm ---------------------------------------------------------------------------------------------
  document.addEventListener('htmx:confirm', function (e) {
    var q = e.detail && e.detail.question;
    if (!q) return;
    e.preventDefault();
    var el = e.detail.elt, o = {};
    if (el && el.getAttribute) {
      o.ok = el.getAttribute('data-pdh-confirm-ok') || '';
      o.title = el.getAttribute('data-pdh-confirm-title') || '';
      var dg = el.getAttribute('data-pdh-confirm-danger');
      if (dg != null) o.danger = dg === '1' || dg === 'true';
    }
    var d = describe(q, o);
    if (!o.ok && el) {
      var label = (el.textContent || '').replace(/\s+/g, ' ').trim();
      if (label && label.length <= 24 && !/^(ok|ja|weiter)$/i.test(label)) d.ok = label;
    }
    ask(d).then(function (ok) { if (ok) e.detail.issueRequest(true); else cancelled(el); });
  });

  // ---- window.confirm in alten Inline-Handlern -------------------------------------------------------------------------
  // Die Antwort kommt erst nach der Frage: zunächst „false“, nach „Ja“ dieselbe Aktion erneut auslösen – immer am
  // ursprünglichen Ziel (ev.target), nie am Lauscher (bei window/document fehlte dem neuen Ereignis das Ziel und nichts
  // geschah). Ein „Ja“ gilt nur für genau die gefragte Stelle (Lauscher-Element, Aufrufstelle, Fragetext) und nur, solange
  // der Datensatz derselbe ist. Schon bejahte Fragen desselben Ablaufs gelten beim erneuten Auslösen, auch mehrere
  // nacheinander. Ein Ergebnis als Wert (OK = …, Abbrechen = …) kann dieser Weg nicht liefern: dafür pdhConfirm().
  var nativeConfirm = typeof window.confirm === 'function' ? window.confirm.bind(window) : null;
  var open_ = null;  // beim erneuten Auslösen: noch nicht verbrauchte Zusagen {msg, cur, at}
  var chain = null;  // beim erneuten Auslösen: alle Zusagen
  function callSite() { // Zeile im Aufrufer von confirm (Chrome/Edge mit Kopfzeile „Error“, Firefox ohne)
    var l = String(new Error().stack || '').split('\n').filter(function (x) { return x && !/^\w*Error\b/.test(x); });
    return l[2] || ''; // [0] = callSite, [1] = confirm, [2] = Aufrufer
  }
  // Woran der Datensatz hängt: Seite, Merkmale am Element, an seinem Formular und an seiner Zeile, versteckte Felder
  // (sichtbare Felder nicht: hinter dem Fenster ändert sie niemand, außer laufende Anzeigen wie Uhrzeiten)
  function stamp(el) {
    var out = [W.location ? W.location.pathname + W.location.search : ''];
    var form = el.form || (el.closest && el.closest('form'));
    var row = el.closest && el.closest('[data-id],[data-key],[data-row],tr');
    [el, form, row].forEach(function (n) {
      if (!n || !n.attributes) return;
      Array.prototype.forEach.call(n.attributes, function (a) {
        if (/^(id|name|value|href|action|formaction|hx-(get|post|put|patch|delete|vals)|data-(?!rec-dirty|pdh-).*)$/.test(a.name)) out.push(a.name + '=' + a.value);
      });
    });
    if (form && form.elements) Array.prototype.forEach.call(form.elements, function (f) {
      if (f.name && f.type === 'hidden') out.push(f.name + ':' + f.value);
    });
    return JSON.stringify(out);
  }
  window.confirm = function (msg) {
    msg = String(msg == null ? '' : msg);
    var ev = window.event;
    var el = ev && ev.target;
    var key = { msg: msg, cur: ev ? ev.currentTarget : null, at: callSite() };
    if (open_) {
      for (var i = 0; i < open_.length; i++) {
        var k = open_[i];
        if (k.msg === msg && k.cur === key.cur && k.at === key.at) { open_.splice(i, 1); return true; }
      }
      // Ein zweiter Lauscher fragt während des erneuten Auslösens: nie durch die Zusage freigegeben. Sofort im
      // Browserfenster fragen – ein weiteres Auslösen ließe den ersten Lauscher doppelt handeln.
      if (chain.some(function (c) { return c.cur !== key.cur || (c.msg === msg && c.at !== key.at); }))
        return nativeConfirm ? nativeConfirm(msg) : false;
    }
    if (!ev || !el || !ev.type || !el.dispatchEvent) return nativeConfirm ? nativeConfirm(msg) : false;
    var sub = ev.submitter || null, type = ev.type, yes = (chain || []).concat([key]);
    // Lauscher danach erst beim bejahten Auslösen laufen lassen – sonst handeln sie zweimal
    if (/^(click|submit|change|keydown)$/.test(type) && ev.stopImmediatePropagation) ev.stopImmediatePropagation();
    // Häkchen und Auswahl: Handler nehmen sie bei „false“ zurück – Stand von jetzt merken
    var toggle = type === 'change' && (el.type === 'checkbox' || el.type === 'radio'), checked = toggle && el.checked;
    var select = type === 'change' && el.tagName === 'SELECT', value = select && el.value;
    var d = describe(msg, {});
    var lb = sub ? (sub.textContent || '').replace(/\s+/g, ' ').trim() : '';
    if (lb && lb.length <= 24) d.ok = lb;
    // Stand des Datensatzes, nachdem der Handler mit „false“ fertig ist
    var wasConnected = el.isConnected !== false, before = null;
    Promise.resolve().then(function () { before = stamp(el); });
    var notRun = function () { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('error', T('Nicht ausgeführt')); };
    ask(d).then(function (ok) {
      if (!ok) { cancelled(el); return; }
      // Inzwischen entfernt oder ein anderer Datensatz: die Zusage galt nicht dafür
      if ((wasConnected && el.isConnected === false) || stamp(el) !== before) { cancelled(el); notRun(); return; }
      var prevOpen = open_, prevChain = chain, rest;
      open_ = yes.slice(); chain = yes;
      try {
        if (toggle) el.checked = checked;
        if (select) el.value = value;
        if (type === 'submit' && el.requestSubmit) el.requestSubmit(sub || undefined);
        else if (type === 'click' && el.click) el.click();
        else el.dispatchEvent(new ev.constructor(type, ev));
      } finally { rest = open_.length; open_ = prevOpen; chain = prevChain; }
      // Die Stelle war schon beim Fragen aus der Seite entfernt (z. B. Eintrag im Kontextmenü): ihre eigenen Lauscher
      // laufen trotzdem. Hat niemand erneut gefragt, lief nichts – dann nicht still verschlucken.
      if (el.isConnected === false && rest === yes.length) notRun();
    });
    return false;
  };

})();

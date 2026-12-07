// Einstellseiten im neuen Rahmen (Baum und Detail Paket 3, Aufgabe 9) – nur mit Einstellbaum geladen
// (frame.gohtml, BaseData.Settings). „Speichern“ und „Verwerfen“ im Menüband (settings-save,
// settings-reset) wirken auf das geänderte Einstellformular (data-settings-form) der Seite; wer mit
// ungespeicherten Änderungen weggeht, wird von pdh-edit.js gefragt. Formulare ohne diese Markierung
// sind Aktionen (Testen, Prüfen, Hinzufügen …): ihre Eingaben zählen nicht als Änderung.
// Einstellformulare mit hx-post (UniFi, Omada, SNMP, Zertifikate) speichern per htmx: die Seite bleibt
// stehen, die Antwort entscheidet (nach Erfolg gilt das Formular wieder als sauber, nach einem Fehler nicht).
// Formulare in einem Bereich mit data-settings-watch, die nicht markiert sind (Eintragen, Prüfen …), sind
// Aktionen mit eigenem Knopf: ihre Eingaben werden überwacht (Nachfrage beim Wechsel, Hinweis beim Verlassen,
// kein Abruf ersetzt sie still); das Band sendet sie nie, es nennt nur ihren eigenen Knopf.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  function status(kind, msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg); }

  // alte Anker der Core-Einstellungen → Abschnitt (?abschnitt=…); TestSettingsAnchorMap prüft die Tabelle
  var ANCHORS = {
    'defaults': 'vorgaben',
    'setup': 'ruestzeiten',
    'downtime': 'stillstaende',
    'time': 'zeiterfassung',
    'terminal-idle': 'terminal',
    'autologout': 'abmelden',
    'push': 'push',
    'nextcloud-updates': 'nextcloud'
  };
  function redirectAnchor() {
    if (location.pathname !== '/core/settings') return false;
    var key = ANCHORS[String(location.hash || '').replace(/^#/, '')];
    if (!key || /(^|[?&])abschnitt=/.test(location.search || '')) return false;
    var q = String(location.search || '').replace(/^\?/, '');
    location.replace('/core/settings?' + (q ? q + '&' : '') + 'abschnitt=' + key);
    return true;
  }
  if (redirectAnchor()) return;

  function toArray(l) { return [].slice.call(l || []); }
  function main() { return document.querySelector('.wt-main') || document.body; }
  // Einheit = Einstellformular (data-settings-form) oder Formular in einem Überwachungsbereich
  function isUnit(f) { return !!f && (f.hasAttribute('data-settings-form') || !!f.closest('[data-settings-watch]')); }
  function isMarked(f) { return f.hasAttribute('data-settings-form'); }
  // sendet per htmx (die Seite bleibt stehen, die Antwort entscheidet) – sonst wechselt die Seite mit der Antwort
  function isWatch(f) { return f.hasAttribute('hx-post'); }
  function unitOf(el) { var f = el && el.closest ? el.closest('form') : null; return isUnit(f) ? f : null; }
  // Einheiten der Seite; in den Server-Einstellungen nur die des gezeigten Reiters
  function forms() {
    return toArray(main().querySelectorAll('form')).filter(function (f) {
      if (!isUnit(f)) return false;
      var pane = f.closest('.rec-pane');
      return !pane || pane.classList.contains('active');
    });
  }
  function title(f) { return f.getAttribute('data-settings-form') || (f.closest('[data-settings-watch]') || f).getAttribute('data-settings-watch') || ''; }
  function sig(f) {
    return toArray(f.querySelectorAll('input,select,textarea')).filter(function (el) {
      return el.name && el.type !== 'submit' && el.type !== 'button' && el.type !== 'file';
    }).map(function (el) {
      return el.name + '\u0001' + (el.type === 'checkbox' || el.type === 'radio' ? (el.checked ? '1' : '0') : el.value);
    }).join('\u0002');
  }
  // %s der Reihe nach ersetzen (ohne Sonderzeichen des Ersatztexts auszuwerten)
  function sub(s, vals) { var i = 0; return String(s).replace(/%s/g, function () { return i < vals.length ? vals[i++] : ''; }); }
  function snap(f) { if (f._pdhSig === undefined) f._pdhSig = sig(f); }
  function changed() { return forms().filter(function (f) { snap(f); return sig(f) !== f._pdhSig; }); }

  // sending: Speichern über das Band läuft (Versprechen); lastSent: gesendetes htmx-Formular (Band oder eigener
  // Knopf), bis seine Antwort kommt; sendFor: Einstellformular ohne htmx, das das Band gerade absendet.
  // Solange eines davon läuft, sendet kein zweites überwachtes Formular (F6) – jede Antwort gehört genau
  // ihrer Anfrage.
  var last = null, sending = null, sendRes = null, submitUnit = null, lastSent = null, confirmed = null, sendFor = null;
  // Eingaben anderer Teile, die dieses Senden mitnimmt: bei htmx die im Ziel der Antwort, sonst (Seitenwechsel) alle
  function lost(f, list) {
    var others = list.filter(function (x) { return x !== f; });
    if (!isWatch(f)) return others;
    var sel = f.getAttribute('hx-target'), t = null;
    if (sel && sel !== 'this') { try { t = document.querySelector(sel); } catch (err) { t = null; } }
    return t ? others.filter(function (x) { return t.contains(x); }) : [];
  }
  function askLost(f, gone) {
    if (!gone.length || typeof window.confirm !== 'function') return true;
    return window.confirm(sub(T('‚%s‘ wird gespeichert. Die Änderungen in ‚%s‘ gehen dabei verloren. Weiter?'), [title(f), gone.map(title).join(', ')]));
  }
  // das Formular mit dem Fokus, sonst das zuletzt geänderte (nur Einstellformulare, siehe doSave)
  function pick(list) {
    var a = document.activeElement;
    for (var i = 0; i < list.length; i++) if (a && list[i].contains(a)) return list[i];
    return last && list.indexOf(last) >= 0 ? last : list[list.length - 1];
  }

  // Formulare ohne Markierung sind Aktionen: ihre Eingaben sind keine Schritte (pdh-edit.js)
  function markFree() {
    toArray(main().querySelectorAll('form')).forEach(function (f) {
      if (!isUnit(f)) f.setAttribute('data-edit-free', '');
    });
    forms().forEach(snap);
  }

  // Sind alle Einstellformulare des Reiters gesperrt (data-settings-why), steht „Speichern“ im Menüband grau mit dem Grund
  function bandWhy() {
    var btn = document.querySelector('[data-ribbon-action="settings-save"]');
    if (!btn) return;
    var fs = forms().filter(function (f) { return f.hasAttribute('data-settings-form'); });
    var why = fs.length && fs.every(function (f) { return f.hasAttribute('data-settings-why'); }) ? fs[0].getAttribute('data-settings-why') : '';
    if (why && !btn._pdhWhy) {
      var label = btn.getAttribute('aria-label');
      btn._pdhWhy = { title: btn.getAttribute('title') || '', label: label };
      btn.setAttribute('aria-disabled', 'true');
      btn.classList.add('off');
      btn.title = why;
      btn.setAttribute('aria-label', (label || (btn.textContent || '')).trim() + ' – ' + why); // wie die Taste ohne Recht: „Name – Grund“
    } else if (!why && btn._pdhWhy) {
      btn.removeAttribute('aria-disabled');
      btn.classList.remove('off');
      btn.title = btn._pdhWhy.title;
      if (btn._pdhWhy.label === null || btn._pdhWhy.label === undefined) btn.removeAttribute('aria-label'); else btn.setAttribute('aria-label', btn._pdhWhy.label);
      btn._pdhWhy = null;
    }
  }

  function begin() {
    var fs = forms();
    if (!window.pdhEdit || !fs.length) return;
    window.pdhEdit.begin({ name: title(fs[0]), save: doSave, discard: doDiscard });
  }
  function doSave() {
    if (sending) return sending;
    if (lastSent) { status('warn', T('Speichern läuft …')); return false; } // eigener Knopf eines Formulars läuft noch
    var list = changed();
    if (!list.length) { status('ok', T('Keine Änderungen zu speichern.')); return true; }
    // Das Band sendet nur Einstellformulare (markiert). Aktionsformulare (Eintrag anlegen, Profil anlegen …)
    // haben einen eigenen Knopf: nennen, nie absenden. Ihre Eingaben bleiben für die Nachfrage beim Weggehen.
    var own = list.filter(function (x) { return !isMarked(x); });
    if (own.length) status('warn', sub(T('‚%s‘ hat einen eigenen Knopf.'), [own.map(title).join(', ')]));
    var marked = list.filter(isMarked);
    if (!marked.length) return false;
    var f = pick(marked);
    var why = f.getAttribute('data-settings-why');
    if (why) { status('warn', why); return false; } // Speichern gesperrt (z. B. Einstellungsdatei nicht beschreibbar)
    if (typeof f.reportValidity === 'function' && !f.reportValidity()) return false;
    // zwei Teile geändert: gespeichert wird nur dieser; die Rückfrage nennt, was dabei verloren geht
    if (!askLost(f, lost(f, list))) return false;
    confirmed = f; // bestätigt: weder der Absende-Wächter noch die Abruf-Sperre fragen oder stoppen noch einmal
    if (window.pdhEdit) window.pdhEdit.commit();
    var timer, mine;
    if (isWatch(f)) {
      // htmx: die Seite bleibt stehen; die Antwort entscheidet (afterRequest)
      lastSent = f;
      mine = sending = new Promise(function (res) { sendRes = res; });
      timer = setTimeout(function () { if (sending === mine) endSend(false); }, 60000); // nur diese Anfrage
    } else {
      // Die Seite wechselt mit der Antwort des Servers; das Versprechen wird nie erfüllt, damit die
      // Nachfrage von pdh-edit.js die gewünschte Navigation nicht vor dem Ergebnis ausführt.
      submitUnit = sendFor = f;
      mine = sending = new Promise(function () {});
      timer = setTimeout(function () { // ging nichts ab: wieder freigeben
        if (sending === mine) { sending = null; sendFor = null; }
        if (submitUnit === f) submitUnit = null;
      }, 20000);
    }
    if (timer && timer.unref) timer.unref();
    var p = sending;
    if (typeof f.requestSubmit === 'function') f.requestSubmit(); else f.submit();
    confirmed = null;
    return p;
  }
  function doDiscard() {
    forms().forEach(function (f) { if (typeof f.reset === 'function') f.reset(); f._pdhSig = sig(f); f._pdhWarn = false; f._pdhPoll = false; });
  }
  // das Formular, das nach dem Austausch an die Stelle von f getreten ist (gleiche hx-post-Adresse)
  function replacement(f) {
    var k = f.getAttribute('hx-post');
    return k ? forms().filter(function (x) { return x.getAttribute('hx-post') === k; })[0] : null;
  }
  // gehört das Ereignis zu dieser Anfrage? (htmx löst nach dem Austausch am Vorfahren aus; detail.elt
  // bleibt das gesendete Element)
  function same(el, f) { return !!el && !!f && (el === f || f.contains(el)); }
  // Ende einer htmx-Anfrage aus einem überwachten Formular
  function endSend(ok) {
    var f = lastSent; lastSent = null;
    if (ok && f && main().contains(f)) f._pdhSig = sig(f); // ohne Austausch: jetzt gespeichert
    if (!ok && f) {
      // Fehler: die Eingaben bleiben ungespeichert, auch für die Nachfrage beim Wechsel. Wurde der Bereich
      // ausgetauscht (outerHTML), gilt das gleichartige neue Formular als geändert.
      var g = main().contains(f) ? f : replacement(f);
      if (g && g !== f) g._pdhSig = '\u0000';
      if (g && window.pdhEdit && window.pdhEdit.step) {
        if (!window.pdhEdit.active()) begin();
        if (!window.pdhEdit.dirty()) window.pdhEdit.step(T('Eingabe geändert'), function () {});
      }
    }
    var r = sendRes; sending = null; sendRes = null;
    if (r) {
      r(ok);
      // pdh-edit.js beendet die Bearbeitung nach dem Speichern – die Seite bleibt aber stehen
      if (ok) setTimeout(function () { if (window.pdhEdit && !window.pdhEdit.active()) begin(); restep(); }, 0);
    } else if (ok) restep();
  }
  // Nach erfolgreichem Speichern: Vor dem Senden hat commit() alle Schritte geleert. Ist ein anderes
  // überwachtes Formular weiter geändert, wird es wieder ein Schritt – Baumwechsel, Strg+K und „Zurück“
  // fragen dann weiter mit dem PDH-Dialog. Rückgängig setzt dieses Formular auf den Stand der Seite zurück.
  function restep() {
    if (!window.pdhEdit || !window.pdhEdit.step) return;
    var rest = changed();
    if (!rest.length) return;
    if (!window.pdhEdit.active()) begin();
    if (window.pdhEdit.dirty()) return;
    rest.forEach(function (g) {
      window.pdhEdit.step(T('Eingabe geändert'), function () { if (typeof g.reset === 'function') g.reset(); g._pdhSig = sig(g); });
    });
    status('warn', sub(T('Auch ‚%s‘ hat ungespeicherte Änderungen – Speichern sichert immer nur einen Teil.'), [rest.map(title).join(', ')]));
  }

  window.pdhSettings = {
    save: function () { return doSave(); },
    reset: function () {
      if (window.pdhEdit) window.pdhEdit.cancel();
      doDiscard();
      begin();
    }
  };

  // Zweites geändertes Formular auf der Seite: Hinweis, dass Speichern immer nur einen Teil sichert
  function touched(e) {
    var f = unitOf(e.target);
    if (!f) return;
    last = f;
    var list = changed();
    if (list.indexOf(f) < 0) { f._pdhWarn = false; f._pdhPoll = false; return; }
    if (list.length > 1 && !f._pdhWarn) {
      f._pdhWarn = true;
      status('warn', sub(T('Auch ‚%s‘ hat ungespeicherte Änderungen – Speichern sichert immer nur einen Teil.'), [title(f)]));
    }
  }
  document.addEventListener('focusin', function (e) {
    var f = unitOf(e.target);
    if (f) snap(f);
  }, true);
  document.addEventListener('input', touched, true);
  document.addEventListener('change', touched, true);
  document.addEventListener('htmx:afterSettle', function () { markFree(); bandWhy(); });
  // Enter in einem Textfeld eines Einstellformulars wirkt wie „Speichern“ im Menüband (ein Weg, eine Rückfrage)
  document.addEventListener('keydown', function (e) {
    if (!e || e.key !== 'Enter' || e.defaultPrevented || e.isComposing || e.shiftKey || e.ctrlKey || e.altKey || e.metaKey) return;
    var el = e.target;
    if (!el || el.tagName !== 'INPUT' || /^(button|submit|reset|image|checkbox|radio|file)$/.test(el.type || 'text')) return;
    var f = el.closest ? el.closest('form') : null;
    if (!f || !isMarked(f)) return;
    e.preventDefault();
    last = f;
    // Enter in einem unveränderten Formular sichert nie ein anderes, geändertes still mit
    if (changed().indexOf(f) < 0) { if (!changed().length) status('ok', T('Keine Änderungen zu speichern.')); return; }
    doSave();
  }, true);
  // Im neuen Rahmen haben Einstellformulare keinen eigenen Knopf mehr. Ein relativer Selektor in
  // hx-disabled-elt / hx-indicator („find button“, „closest …“), der ins Leere läuft, lässt htmx abstürzen
  // (null.htmx-internal-data) – das Speichern im Menüband sendet dann nichts. Vor der Anfrage werden solche
  // Teile entfernt (htmx liest die Attribute erst nach htmx:beforeRequest). Alles andere bleibt unberührt.
  function pruneTargets(el) {
    ['hx-disabled-elt', 'hx-indicator'].forEach(function (a) {
      var v = el.getAttribute(a);
      if (!v || !/(^|,)\s*(find|closest)\s/.test(v)) return;
      var keep = v.split(',').filter(function (part) {
        var m = /^\s*(find|closest)\s+(.+?)\s*$/.exec(part);
        if (!m) return true;
        try { return !!(m[1] === 'find' ? el.querySelector(m[2]) : (el.closest && el.closest(m[2]))); } catch (x) { return false; }
      });
      if (keep.length === v.split(',').length) return;
      if (keep.length) el.setAttribute(a, keep.join(',').trim()); else el.removeAttribute(a);
    });
  }
  document.addEventListener('htmx:beforeRequest', function (e) {
    var el = e.detail && e.detail.elt;
    if (el && typeof el.getAttribute === 'function' && typeof el.querySelector === 'function') pruneTargets(el);
  }, true);
  // Ein Abruf, der ein Formular mit ungespeicherten Eingaben ersetzen würde (z. B. die Zertifikatskarte, die
  // sich alle 5 Sekunden neu lädt): nicht ausführen. Das eigene, von der Person ausgelöste oder in der
  // Rückfrage bestätigte Senden ist ausgenommen (es wird nie gestoppt – sonst wäre kein Formular mehr zu speichern,
  // solange im selben Ziel ein zweites geändert ist); der Absende-Weg hat dort schon gefragt.
  document.addEventListener('htmx:beforeRequest', function (e) {
    var d = e.detail || {}, el = d.elt, tgt = d.target;
    if (!el || !tgt || typeof tgt.contains !== 'function') return;
    if ((lastSent && same(el, lastSent)) || (confirmed && same(el, confirmed))) return;
    var own = unitOf(el);
    var hit = changed().filter(function (f) { return f !== own && tgt.contains(f); });
    if (!hit.length) return;
    e.preventDefault();
    var poll = typeof el.getAttribute === 'function' && /every/.test(el.getAttribute('hx-trigger') || '');
    if (!poll) status('warn', sub(T('‚%s‘ hat ungespeicherte Änderungen – bitte erst speichern oder verwerfen.'), [title(hit[0])]));
    else if (!hit[0]._pdhPoll) { // der Stand einer laufenden Anzeige bleibt stehen: einmal sagen, warum
      hit[0]._pdhPoll = true;
      status('warn', sub(T('Die Anzeige wird erst aktualisiert, wenn ‚%s‘ gespeichert oder verworfen ist.'), [title(hit[0])]));
    }
  });
  // F7: Ein Abruf im Takt war schon unterwegs, als getippt wurde – die Antwort ersetzt die Eingaben dann nicht.
  // Der Abruf läuft weiter und tauscht wieder, sobald nichts mehr geändert ist.
  document.addEventListener('htmx:beforeSwap', function (e) {
    var d = e.detail || {}, el = d.elt, tgt = d.target;
    if (!el || !tgt || typeof tgt.contains !== 'function' || typeof el.getAttribute !== 'function') return;
    if (!/every/.test(el.getAttribute('hx-trigger') || '')) return;
    if ((lastSent && same(el, lastSent)) || (confirmed && same(el, confirmed))) return;
    var own = unitOf(el);
    if (changed().some(function (f) { return f !== own && tgt.contains(f); })) d.shouldSwap = false;
  });
  // Nur die Antwort auf die eigene Anfrage zählt (andere htmx-Abrufe laufen nebenher). Ein Fehler zeigt sich
  // an Status oder an der Kopfzeile X-PDH-Error: die Handler antworten mit 200 und Fehlertext im Bereich.
  document.addEventListener('htmx:afterRequest', function (e) {
    var d = e.detail || {}, el = d.elt;
    if (submitUnit && same(el, submitUnit)) submitUnit = null; // Absenden endete ohne Seitenwechsel
    if (sendFor && same(el, sendFor)) { sending = null; sendFor = null; } // … das Band ist wieder frei
    markFree();
    if (lastSent && same(el, lastSent)) {
      var head = d.xhr && typeof d.xhr.getResponseHeader === 'function' ? d.xhr.getResponseHeader('X-PDH-Error') : '';
      endSend(!!d.successful && !head);
    }
  });
  ['htmx:responseError', 'htmx:sendError', 'htmx:sendAbort', 'htmx:timeout'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      var el = e.detail && e.detail.elt;
      if (submitUnit && same(el, submitUnit)) submitUnit = null;
      if (sendFor && same(el, sendFor)) { sending = null; sendFor = null; }
      if (lastSent && same(el, lastSent)) endSend(false);
    });
  });  // Speichern-Knopf im Abschnitt und Enter im Feld: pdh-edit.js soll nicht noch einmal fragen
  // (window kommt vor document dran)
  if (typeof window.addEventListener === 'function') {
    window.addEventListener('submit', function (e) {
      var f = e.target;
      if (f && f.matches && f.matches('form') && isUnit(f)) {
        // F6: läuft schon ein Speichern (Band oder eigener Knopf), sendet kein zweites Formular – sonst
        // gehörte die erste Antwort nicht mehr zu ihrer Anfrage. Das Band selbst (confirmed) ist ausgenommen.
        if (confirmed !== f && (sending || lastSent)) {
          e.preventDefault();
          if (typeof e.stopPropagation === 'function') e.stopPropagation();
          status('warn', T('Speichern läuft …'));
          return;
        }
        // eigener Knopf eines Aktionsformulars (Eintragen, Prüfen …) per htmx: ersetzt die Antwort ein anderes,
        // geändertes Formular, fragt es vorher – außer das Band hat schon gefragt
        if (isWatch(f) && confirmed !== f && !askLost(f, lost(f, changed()))) {
          e.preventDefault();
          if (typeof e.stopPropagation === 'function') e.stopPropagation();
          return;
        }
        if (window.pdhEdit) window.pdhEdit.commit();
        if (isWatch(f)) {
          lastSent = f;
          if (!sending) {
            // Enter im Feld oder eigener Knopf: Ende meldet afterRequest
            var t = setTimeout(function () { if (lastSent === f && !sendRes) lastSent = null; }, 60000);
            if (t && t.unref) t.unref();
          }
        } else {
          // die Seite wechselt gleich: kein Hinweis für dieses Formular; geänderte ANDERE melden weiter
          submitUnit = f;
          var s = setTimeout(function () { if (submitUnit === f) submitUnit = null; }, 20000);
          if (s && s.unref) s.unref();
        }
      }
    }, true);
    // Neuladen, „Zurück“, Tab schließen, eingetippte Adresse: der Browser fragt, solange etwas ungespeichert
    // ist (nicht beim Speichern, nicht nach Verwerfen – dann sind die Werte wieder die gespeicherten).
    // Das gerade abgesendete Formular zählt nicht, ein anderes geändertes schon.
    window.addEventListener('beforeunload', function (e) {
      var rest = changed().filter(function (f) { return f !== submitUnit; });
      if (!rest.length) return;
      e.preventDefault();
      e.returnValue = '';
    });
    window.addEventListener('pageshow', function (e) { if (e && e.persisted) { sending = null; sendRes = null; submitUnit = null; sendFor = null; lastSent = null; } });
  }

  markFree();
  bandWhy();
  begin();
})();

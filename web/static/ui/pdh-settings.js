// Einstellseiten im neuen Rahmen (Baum und Detail Paket 3, Aufgabe 9) – nur mit Einstellbaum geladen
// (frame.gohtml, BaseData.Settings). „Speichern“ und „Verwerfen“ im Menüband (settings-save,
// settings-reset) wirken auf alle geänderten Formulare der Seite (pdh-save.js speichert nacheinander); wer mit
// ungespeicherten Änderungen weggeht, wird von pdh-edit.js gefragt. Formulare ohne diese Markierung
// sind Aktionen (Testen, Prüfen, Hinzufügen …): ihre Eingaben zählen nicht als Änderung.
// Einstellformulare mit hx-post (UniFi, Omada, SNMP, Zertifikate) speichern per htmx: die Seite bleibt
// stehen, die Antwort entscheidet (nach Erfolg gilt das Formular wieder als sauber, nach einem Fehler nicht).
// Formulare in einem Bereich mit data-settings-watch, die nicht markiert sind (Eintragen, Speichern in einer
// Karte …), werden überwacht (Nachfrage beim Wechsel, Hinweis beim Verlassen, kein Abruf ersetzt sie still);
// „Speichern“ im Band sendet sie mit ihrem eigenen Knopf. Nur data-band-action (Schlüssel erzeugen, Testen,
// Befehle am Server) sendet das Band nie.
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
  // plain: ohne Kennwortfelder für das eigene Konto (die füllt der Browser oft selbst aus)
  function sig(f, plain) {
    var list = f.elements && f.elements.length !== undefined ? f.elements : f.querySelectorAll('input,select,textarea'); // auch Felder mit form="…"
    return toArray(list).filter(function (el) {
      if (plain && el.type === 'password' && el.getAttribute('autocomplete') === 'current-password') return false;
      return el.name && el.type !== 'submit' && el.type !== 'button' && el.tagName !== 'BUTTON';
    }).map(function (el) {
      return el.name + '\u0001' + (el.type === 'checkbox' || el.type === 'radio' ? (el.checked ? '1' : '0') : el.value);
    }).join('\u0002');
  }
  // %s der Reihe nach ersetzen (ohne Sonderzeichen des Ersatztexts auszuwerten)
  function sub(s, vals) { var i = 0; return String(s).replace(/%s/g, function () { return i < vals.length ? vals[i++] : ''; }); }
  function saved(f) { f._pdhSig = sig(f); f._pdhPlain = sig(f, true); }
  function snap(f) { if (f._pdhSig === undefined) saved(f); }
  function changed() { return forms().filter(function (f) { snap(f); return sig(f) !== f._pdhSig; }); }
  // was „Speichern“ im Band sendet
  function savable(f) { return !f.hasAttribute('data-band-action') && (f._pdhSig === '\u0000' || sig(f, true) !== f._pdhPlain); }

  // sending: Speichern über das Band läuft (Versprechen); lastSent: gesendetes htmx-Formular (Band oder eigener
  // Knopf), bis seine Antwort kommt; sendFor: Einstellformular ohne htmx, das das Band gerade absendet.
  // Solange eines davon läuft, sendet kein zweites überwachtes Formular (F6) – jede Antwort gehört genau
  // ihrer Anfrage.
  var last = null, sending = null, sendRes = null, submitUnit = null, lastSent = null, confirmed = null, sendFor = null;
  var busy = null, lastWhy = ''; // busy: das ganze Speichern über das Band (mehrere Formulare nacheinander)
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

  // Sind alle Einstellformulare des Reiters gesperrt (data-settings-why), steht „Speichern“ im Menüband grau mit dem Grund.
  // Hat der Reiter gar kein Formular, das das Band speichert, sind „Speichern“ und „Verwerfen“ grau.
  function bandWhy() {
    var none = forms().some(function (f) { return !f.hasAttribute('data-band-action'); }) ? '' : T('Hier gibt es nichts zu speichern.');
    bandOff(document.querySelector('[data-ribbon-action="settings-save"]'), none || lockedWhy());
    bandOff(document.querySelector('[data-ribbon-action="settings-reset"]'), none);
  }
  function lockedWhy() {
    var fs = forms().filter(function (f) { return f.hasAttribute('data-settings-form'); });
    return fs.length && fs.every(function (f) { return f.hasAttribute('data-settings-why'); }) &&
      !changed().some(function (f) { return !f.hasAttribute('data-settings-why') && savable(f); }) ? fs[0].getAttribute('data-settings-why') : '';
  }
  function bandOff(btn, why) {
    if (!btn) return;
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
  // ein Formular senden (pdh-save.js ruft das der Reihe nach auf); null = die Seite wechselt mit der Antwort
  function sendOne(f, isLast, btn) {
    confirmed = f; // das Band sendet: weder der Absende-Wächter noch die Abruf-Sperre fragen oder stoppen
    if (window.pdhEdit) window.pdhEdit.commit();
    var timer, mine;
    if (isWatch(f)) {
      // htmx: die Seite bleibt stehen; die Antwort entscheidet (afterRequest)
      lastSent = f; lastWhy = '';
      mine = sending = new Promise(function (res) { sendRes = res; });
      timer = setTimeout(function () { if (sending === mine) endSend(false); }, 60000); // nur diese Anfrage
      if (timer && timer.unref) timer.unref();
      if (btn) f.requestSubmit(btn); else if (typeof f.requestSubmit === 'function') f.requestSubmit(); else f.submit();
      return mine.then(function (ok) { confirmed = null; return { ok: ok, why: ok ? '' : lastWhy }; });
    }
    if (!isLast) { // vor dem letzten ohne Seitenwechsel senden
      mine = sending = new Promise(function () {});
      return window.pdhSave.send(f, false, btn).then(function (r) {
        if (sending === mine) sending = null;
        confirmed = null; submitUnit = null;
        return r;
      });
    }
    // Die Seite wechselt mit der Antwort des Servers; das Versprechen wird nie erfüllt, damit die
    // Nachfrage von pdh-edit.js die gewünschte Navigation nicht vor dem Ergebnis ausführt.
    submitUnit = sendFor = f;
    mine = sending = new Promise(function () {});
    timer = setTimeout(function () { // ging nichts ab: wieder freigeben
      if (sending === mine) { sending = null; sendFor = null; busy = null; confirmed = null; }
      if (submitUnit === f) submitUnit = null;
    }, 20000);
    if (timer && timer.unref) timer.unref();
    if (btn) f.requestSubmit(btn); else if (typeof f.requestSubmit === 'function') f.requestSubmit(); else f.submit();
    return null;
  }
  function doSave() {
    if (busy) return busy;
    if (sending) return sending;
    if (lastSent) { status('warn', T('Speichern läuft …')); return false; } // eigener Knopf eines Formulars läuft noch
    var all = changed();
    if (!all.length) { status('ok', T('Keine Änderungen zu speichern.')); return true; }
    var list = all.filter(savable);
    if (!list.length) {
      var own = all.filter(function (x) { return x.hasAttribute('data-band-action'); });
      if (own.length) status('warn', sub(T('‚%s‘ hat einen eigenen Knopf.'), [own.map(title).join(', ')]));
      else status('ok', T('Keine Änderungen zu speichern.'));
      return false;
    }
    var locked = list.filter(function (x) { return x.getAttribute('data-settings-why'); }); // z. B. Einstellungsdatei nicht beschreibbar
    if (locked.length) {
      status('warn', locked[0].getAttribute('data-settings-why'));
      list = list.filter(function (x) { return locked.indexOf(x) < 0; });
      if (!list.length) return false;
    }
    // das Formular mit dem Fokus zuletzt: seine Antwort bleibt sichtbar
    var f = pick(list);
    list = list.filter(function (x) { return x !== f; }).concat([f]);
    var res = window.pdhSave.run(list, { name: title, send: sendOne, saved: saved });
    if (res === false) return false;
    var p = busy = list.length === 1 && !isWatch(f) ? sending || res : res;
    p.then(function () { if (busy === p) busy = null; });
    return p;
  }
  function doDiscard() {
    forms().forEach(function (f) { if (typeof f.reset === 'function') f.reset(); saved(f); f._pdhPoll = false; });
  }
  // das Formular, das nach dem Austausch an die Stelle von f getreten ist (gleiche hx-post-Adresse)
  function replacement(f) {
    var k = f.getAttribute('hx-post');
    return k ? forms().filter(function (x) { return x.getAttribute('hx-post') === k; })[0] : null;
  }
  // Das gesendete Element eines htmx-Ereignisses. Ersetzt die Antwort das Formular, meldet htmx das Ende an einem
  // verbliebenen Vorfahren und setzt detail.elt auf diesen – nur requestConfig.elt nennt dann noch das Formular.
  function senderOf(d) { return (d.requestConfig && d.requestConfig.elt) || d.elt; }
  // gehört das Ereignis zu dieser Anfrage?
  function same(el, f) { return !!el && !!f && (el === f || f.contains(el)); }
  // Ende einer htmx-Anfrage aus einem überwachten Formular
  function endSend(ok) {
    var f = lastSent; lastSent = null;
    if (ok && f && main().contains(f)) saved(f); // ohne Austausch: jetzt gespeichert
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
    if (!window.pdhEdit || !window.pdhEdit.step || busy) return;
    var rest = changed();
    if (!rest.length) return;
    if (!window.pdhEdit.active()) begin();
    if (window.pdhEdit.dirty()) return;
    rest.forEach(function (g) {
      window.pdhEdit.step(T('Eingabe geändert'), function () { if (typeof g.reset === 'function') g.reset(); saved(g); });
    });
  }

  // Während die Seite angeordnet wird (pdh-raster.js, html.pdh-raster-edit), ruht die Bearbeitung der
  // Einstellungen: Speichern und Verwerfen des Abschnitts wirken dann nicht, die Statusleiste sagt warum.
  function arranging() {
    if (!document.documentElement.classList.contains('pdh-raster-edit')) return false;
    status('warn', T('Erst das Anordnen der Seite speichern oder verwerfen.'));
    return true;
  }
  window.pdhSettings = {
    dirty: function () { return changed().some(savable); },
    save: function () { return arranging() ? false : doSave(); },
    reset: function () {
      if (arranging()) return;
      if (window.pdhEdit) window.pdhEdit.cancel();
      doDiscard();
      begin();
    }
  };

  // welches Formular zuletzt geändert wurde (es wird als letztes gesendet)
  function touched(e) {
    var f = unitOf(e.target);
    if (!f) return;
    last = f;
    if (changed().indexOf(f) < 0) f._pdhPoll = false;
    bandWhy();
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
    var d = e.detail || {}, el = senderOf(d);
    if (submitUnit && same(el, submitUnit)) submitUnit = null; // Absenden endete ohne Seitenwechsel
    if (sendFor && same(el, sendFor)) { sending = null; sendFor = null; busy = null; confirmed = null; } // … das Band ist wieder frei
    markFree();
    if (lastSent && same(el, lastSent)) {
      var head = d.xhr && typeof d.xhr.getResponseHeader === 'function' ? d.xhr.getResponseHeader('X-PDH-Error') || '' : '';
      try { head = decodeURIComponent(head); } catch (x) { /* unverschlüsselter Satz */ } // setErrHead verschlüsselt den Satz
      var shown = !head && /data-act-result="err"/.test((d.xhr && d.xhr.responseText) || ''); // Fehlertext steht in der Karte
      lastWhy = head || (shown ? T('Siehe Meldung in der Karte.') : d.successful ? '' : T('Nicht gespeichert'));
      endSend(!!d.successful && !head && !shown);
    }
  });
  ['htmx:responseError', 'htmx:sendError', 'htmx:sendAbort', 'htmx:timeout'].forEach(function (t) {
    document.addEventListener(t, function (e) {
      var el = senderOf(e.detail || {});
      if (submitUnit && same(el, submitUnit)) submitUnit = null;
      if (sendFor && same(el, sendFor)) { sending = null; sendFor = null; busy = null; confirmed = null; }
      if (lastSent && same(el, lastSent)) { lastWhy = T('Nicht gespeichert'); endSend(false); }
    });
  });  // Rückfrage mit „Abbrechen“ beantwortet (pdh-dialog.js): nichts läuft mehr
  document.addEventListener('pdh:confirm-cancel', function (e) {
    if (lastSent && e.target === lastSent) { lastWhy = T('Abgebrochen'); endSend(false); }
    if (sendFor && e.target === sendFor) { sending = null; sendFor = null; busy = null; confirmed = null; submitUnit = null; }
  });
  // Speichern-Knopf im Abschnitt und Enter im Feld: pdh-edit.js soll nicht noch einmal fragen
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
    // Bildschirmschoner (pdh-saver.js): ungespeicherte Einstellungen sperren das Fenster statt es abzumelden.
    (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function () { return changed().filter(function (f) { return f !== submitUnit; }).length > 0; });
    window.addEventListener('pageshow', function (e) { if (e && e.persisted) { sending = null; sendRes = null; submitUnit = null; sendFor = null; lastSent = null; busy = null; } });
  }

  markFree();
  bandWhy();
  begin();
})();

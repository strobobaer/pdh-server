// Einstellseiten im neuen Rahmen (Baum und Detail Paket 3, Aufgabe 9) – nur mit Einstellbaum geladen
// (frame.gohtml, BaseData.Settings). „Speichern“ und „Verwerfen“ im Menüband (settings-save,
// settings-reset) wirken auf das geänderte Einstellformular (data-settings-form) der Seite; wer mit
// ungespeicherten Änderungen weggeht, wird von pdh-edit.js gefragt. Formulare ohne diese Markierung
// sind Aktionen (Testen, Prüfen, Hinzufügen …): ihre Eingaben zählen nicht als Änderung.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  function status(kind, msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg); }

  // alte Anker der Core-Einstellungen → Abschnitt (?abschnitt=…); TestSettingsAnchorMap prüft die Tabelle
  var ANCHORS = {
    'defaults': 'vorgaben',
    'setup': 'ruestzeiten',
    'downtime': 'stillstaende',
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
  // Einstellformulare der Seite; in den Server-Einstellungen nur die des gezeigten Reiters
  function forms() {
    return toArray(main().querySelectorAll('form[data-settings-form]')).filter(function (f) {
      var pane = f.closest('.rec-pane');
      return !pane || pane.classList.contains('active');
    });
  }
  function title(f) { return f.getAttribute('data-settings-form') || ''; }
  function sig(f) {
    return toArray(f.querySelectorAll('input,select,textarea')).filter(function (el) {
      return el.name && el.type !== 'submit' && el.type !== 'button' && el.type !== 'file';
    }).map(function (el) {
      return el.name + '\u0001' + (el.type === 'checkbox' || el.type === 'radio' ? (el.checked ? '1' : '0') : el.value);
    }).join('\u0002');
  }
  function snap(f) { if (f._pdhSig === undefined) f._pdhSig = sig(f); }
  function changed() { return forms().filter(function (f) { snap(f); return sig(f) !== f._pdhSig; }); }

  var last = null, sending = null, submitting = false;
  // das Formular mit dem Fokus, sonst das zuletzt geänderte
  function pick(list) {
    var a = document.activeElement;
    for (var i = 0; i < list.length; i++) if (a && list[i].contains(a)) return list[i];
    return last && list.indexOf(last) >= 0 ? last : list[list.length - 1];
  }

  // Formulare ohne data-settings-form sind Aktionen: ihre Eingaben sind keine Schritte (pdh-edit.js)
  function markFree() {
    toArray(main().querySelectorAll('form')).forEach(function (f) {
      if (!f.hasAttribute('data-settings-form')) f.setAttribute('data-edit-free', '');
    });
    forms().forEach(snap);
  }

  function doSave() {
    if (sending) return sending;
    var list = changed();
    if (!list.length) { status('ok', T('Keine Änderungen zu speichern.')); return true; }
    var f = pick(list);
    if (typeof f.reportValidity === 'function' && !f.reportValidity()) return false;
    if (window.pdhEdit) window.pdhEdit.commit();
    // Die Seite wechselt mit der Antwort des Servers; das Versprechen wird nie erfüllt, damit die
    // Nachfrage von pdh-edit.js die gewünschte Navigation nicht vor dem Ergebnis ausführt.
    sending = new Promise(function () {});
    var timer = setTimeout(function () { sending = null; }, 20000); // ging nichts ab: wieder freigeben
    if (timer && timer.unref) timer.unref();
    if (typeof f.requestSubmit === 'function') f.requestSubmit(); else f.submit();
    return sending;
  }
  function doDiscard() {
    forms().forEach(function (f) { if (typeof f.reset === 'function') f.reset(); f._pdhSig = sig(f); });
  }
  function begin() {
    var fs = forms();
    if (!window.pdhEdit || !fs.length) return;
    window.pdhEdit.begin({ name: title(fs[0]), save: doSave, discard: doDiscard });
  }

  window.pdhSettings = {
    save: function () { return doSave(); },
    reset: function () {
      if (window.pdhEdit) window.pdhEdit.cancel();
      doDiscard();
      begin();
    }
  };

  function touched(e) {
    var f = e.target && e.target.closest ? e.target.closest('form[data-settings-form]') : null;
    if (f) last = f;
  }
  document.addEventListener('focusin', function (e) {
    var f = e.target && e.target.closest ? e.target.closest('form[data-settings-form]') : null;
    if (f) snap(f);
  }, true);
  document.addEventListener('input', touched, true);
  document.addEventListener('change', touched, true);
  document.addEventListener('htmx:afterSettle', markFree);
  // Speichern-Knopf im Abschnitt und Enter im Feld: pdh-edit.js soll nicht noch einmal fragen
  // (window kommt vor document dran)
  if (typeof window.addEventListener === 'function') {
    window.addEventListener('submit', function (e) {
      var f = e.target;
      if (f && f.matches && f.matches('form[data-settings-form]')) {
        if (window.pdhEdit) window.pdhEdit.commit();
        submitting = true; // die Seite wechselt gleich: kein Hinweis beim Verlassen
        var s = setTimeout(function () { submitting = false; }, 20000);
        if (s && s.unref) s.unref();
      }
    }, true);
    // Neuladen, „Zurück“, Tab schließen, eingetippte Adresse: der Browser fragt, solange etwas ungespeichert
    // ist (nicht beim Speichern, nicht nach Verwerfen – dann sind die Werte wieder die gespeicherten)
    window.addEventListener('beforeunload', function (e) {
      if (sending || submitting || !changed().length) return;
      e.preventDefault();
      e.returnValue = '';
    });
    window.addEventListener('pageshow', function (e) { if (e && e.persisted) { sending = null; submitting = false; } });
  }

  markFree();
  begin();
})();

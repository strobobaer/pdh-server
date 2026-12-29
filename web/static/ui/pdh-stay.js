// Nach dem Speichern an derselben Stelle bleiben (nur neuer Rahmen): Lädt die Seite nach dem
// Speichern neu, kommen Scrollstand, Aufgeklapptes, offene Bearbeiten-Karten, Reiter und das
// Bearbeiten von Dashboard bzw. Seitenaufbau zurück. Den Zustand in der Adresse (?edit=1 …)
// hält der Server (stay_edit.go). Wer selbst einen Verweis anklickt oder abbricht, verlässt
// die Stelle wie gewohnt.
(function () {
  'use strict';
  var KEY = 'pdh_stay', saved = 0, resume = '', hidden = [], sentNew = '', sentTo = null;
  var asked = location.search; // sofort merken: recTab (pdh-viewer.js) nimmt ?err= gleich aus der Adresse

  // zuletzt abgeschicktes Formular zum Anlegen (data-stay-new): Kennung seines Bereichs. Weitergetippt oder ein
  // anderes Formular gesendet: gilt nicht mehr – ein bloßes Neuladen lässt den Bereich offen.
  function noteNew(f) { var n = f && f.closest && f.closest('[data-stay-new]'); sentNew = n ? n.id : ''; sentTo = f && f.getAttribute ? target(f) : null; }
  // ohne die Einmal-Kennung des Absendens (request_once.gohtml): die neu geladene Seite hat sie nicht
  function target(f) { return (f.getAttribute('action') || '').replace(/([?&])_once=[^&#]*(&|(?=#|$))/, function (m, a, z) { return z ? a : ''; }); }
  document.addEventListener('input', function (e) {
    var n = sentNew && e.target && e.target.closest && e.target.closest('[data-stay-new]');
    if (n && n.id === sentNew) sentNew = '';
  }, true);

  function mark() { saved = Date.now(); }
  function drop() { saved = 0; resume = ''; try { sessionStorage.removeItem(KEY); } catch (e) {} }
  window.pdhStay = { mark: mark, drop: drop, resume: function (k) { resume = k; mark(); } };

  function writes(method) { return !/^(get|head|options)$/i.test(method || 'get'); }
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (f && f.getAttribute && (f.getAttribute('hx-post') || writes(f.getAttribute('method'))) &&
      f.getAttribute('method') !== 'dialog' && f.target !== '_blank') { mark(); noteNew(f); }
  }, true);
  var nativeSubmit = HTMLFormElement.prototype.submit; // form.submit() meldet kein Ereignis
  HTMLFormElement.prototype.submit = function () {
    if (writes(this.getAttribute('method'))) { mark(); noteNew(this); }
    return nativeSubmit.call(this);
  };
  if (window.fetch) {
    var nativeFetch = window.fetch;
    window.fetch = function (input, init) {
      var w = writes((init && init.method) || (input && input.method));
      if (w) mark();
      var p = nativeFetch.apply(this, arguments);
      if (w) p.then(function (r) { if (r.ok && saved) mark(); if (!r.ok) sentNew = ''; }, function () { sentNew = ''; });
      return p;
    };
  }
  ['htmx:beforeRequest', 'htmx:afterRequest'].forEach(function (name) {
    document.addEventListener(name, function (e) {
      var c = e.detail && e.detail.requestConfig;
      if (c && writes(c.verb)) mark();
    });
  });
  // selbst weitergegangen (Verweis, Baum, „Abbrechen“): nichts wiederherstellen
  document.addEventListener('click', function (e) {
    var a = e.isTrusted && e.target.closest && e.target.closest('a[href],#dw-cancel-btn,[data-std="cancel"]');
    if (a && (a.getAttribute('href') || '').charAt(0) !== '#') drop();
  }, true);

  // Adresse eines Elements in der Seite: bis zur nächsten Kennung nach oben
  function pathOf(el) {
    var parts = [];
    while (el && el !== document.body && el.nodeType === 1) {
      if (el.id) { parts.unshift('#' + (window.CSS && CSS.escape ? CSS.escape(el.id) : el.id)); return parts.join('>'); }
      var i = 1, s = el;
      while ((s = s.previousElementSibling)) i++;
      parts.unshift(el.tagName.toLowerCase() + ':nth-child(' + i + ')');
      el = el.parentElement;
    }
    parts.unshift('body');
    return parts.join('>');
  }
  function all(sel) { return [].slice.call(document.querySelectorAll(sel)); }
  function visible(el) { return !el.hidden && el.style.display !== 'none'; }
  // zugeklappte Bearbeiten-Karten (keine Fenster, Menüs oder Meldungen)
  function collapsed() {
    return all('[id][style*="display:none"],[id][style*="display: none"],[id][hidden]').filter(function (el) {
      if (el.tagName === 'DIALOG' || /modal|dlg|menu|pop|toast|drop|wizard/i.test(el.id + ' ' + el.className)) return false;
      if (window.getComputedStyle(el).position === 'fixed') return false;
      return !!el.querySelector('form,input,select,textarea');
    });
  }

  function snapshot() {
    var tab = document.querySelector('.rec-tab.active[data-tab]');
    return {
      sentNew: sentNew, sentTo: sentTo, t: Date.now(), path: location.pathname, y: window.scrollY,
      boxes: all('body *').filter(function (el) { return el.scrollTop > 0 || el.scrollLeft > 0; })
        .map(function (el) { return [pathOf(el), el.scrollTop, el.scrollLeft]; }),
      details: all('details').map(function (el) { return [pathOf(el), el.open]; }),
      shown: hidden.filter(function (el) { return el.isConnected && visible(el); }).map(function (el) { return el.id; }),
      tab: tab ? tab.dataset.tab : '',
      resume: resume || (document.querySelector('#dw-root.dw-edit-on') ? 'dashboard' : '')
    };
  }
  window.addEventListener('pagehide', function () {
    if (!saved || Date.now() - saved > 15000) return;
    try { sessionStorage.setItem(KEY, JSON.stringify(snapshot())); } catch (e) {}
  });

  function find(sel) { try { return document.querySelector(sel); } catch (e) { return null; } }
  function scroll(s) {
    s.boxes.forEach(function (b) { var el = find(b[0]); if (el) { el.scrollTop = b[1]; el.scrollLeft = b[2]; } });
    if (s.y) window.scrollTo(0, s.y);
  }
  // hat der Server abgelehnt? (Weiterleitung mit ?err=, ?error=, ?fehler= oder ?e=)
  function refused() {
    var S = window.pdhSave;
    return S && S.refusal ? S.refusal(asked) : ['err', 'error', 'fehler', 'e'].map(function (k) { return new URLSearchParams(asked).get(k); }).filter(Boolean)[0] || null;
  }
  // Die Antwort auf das eben gesendete Formular (Satz auf der Seite) gehört in die Statusleiste: Die Seite steht
  // danach oft so, dass die Meldung oben nicht zu sehen ist. Abgelehnt: zum beanstandeten Feld springen, sonst zur
  // Meldung. Sichere Zeichen gehen vor: Fehlerstatus oder ?err= = abgelehnt, Weiterleitung ohne ?err= = gespeichert.
  // Den Status der Seite (responseStatus) kennen manche Browser nicht – dann entscheidet die gekennzeichnete Meldung.
  function nav() { try { return performance.getEntriesByType('navigation')[0] || {}; } catch (e) { return {}; } }
  function told(s) {
    var S = window.pdhSave, why = refused(), n = nav(), no = why !== null || n.responseStatus >= 400;
    var a = S && S.answer ? S.answer(document, no, !no && n.redirectCount > 0) : null;
    if (!a && no) a = { bad: true, text: why && /\s/.test(why) ? why : '', field: '' };
    if (!a) return false;
    // abgelehnt und die Seite zeigt die Eingaben wieder (keine Weiterleitung): sie sind noch nicht gespeichert
    if (a.bad && why === null && s && s.sentTo !== null && s.sentTo !== undefined && window.pdhStd && window.pdhStd.touch) {
      all('form').filter(function (f) { return writes(f.getAttribute('method')) && target(f) === s.sentTo; }).slice(0, 1).forEach(window.pdhStd.touch);
    }
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(a.bad ? 'error' : 'ok', a.bad ? T('Nicht gespeichert') : a.text, a.bad ? 0 : 100, a.bad && a.text ? a.text : undefined);
    window.pdhStatusHold = !!a.bad; // Nachgeladenes meldet „Fertig“ (setGlobalStatus) – erst wieder, wenn weitergearbeitet wird
    if (a.bad) { window.setTimeout(function () { S.showField(a); }, 0); window.setTimeout(function () { if (!touched) S.showField(a); }, 450); }
    return !!a.bad;
  }
  var touched = false; // schon weitergearbeitet: nicht noch einmal springen
  ['pointerdown', 'keydown', 'wheel'].forEach(function (n) { document.addEventListener(n, function () { touched = true; window.pdhStatusHold = false; }, true); });
  // Klick ohne Zeiger (Vorlesehilfe), Spracheingabe, Absenden
  ['click', 'input', 'submit'].forEach(function (n) { document.addEventListener(n, function (e) { if (e.isTrusted) window.pdhStatusHold = false; }, true); });
  function T(k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; }
  function restore() {
    var s = null, bad = false;
    hidden = collapsed();
    try { s = JSON.parse(sessionStorage.getItem(KEY) || 'null'); sessionStorage.removeItem(KEY); } catch (e) {}
    if (s && Date.now() - s.t <= 60000) {
      var tell = function () { bad = told(s); };
      // vor dem Wiederherstellen der Stelle (later unten), aber erst wenn alle Skripte der Seite da sind
      if (document.readyState === 'complete') tell(); else window.addEventListener('load', tell);
    }
    if (!s || s.path !== location.pathname || Date.now() - s.t > 60000) return;
    s.details.forEach(function (d) { var el = find(d[0]); if (el && el.tagName === 'DETAILS') el.open = d[1]; });
    s.shown.forEach(function (id) {
      var el = document.getElementById(id);
      // Formular zum Anlegen: zu, wenn genau dieses gesendet und nicht abgelehnt wurde
      if (!el || (el.hasAttribute('data-stay-new') && s.sentNew === id && !refused())) return;
      el.hidden = false;
      if (el.style.display === 'none') el.style.display = 'block';
      el.dispatchEvent(new CustomEvent('pdh:stay-shown', { bubbles: true })); // Seiten gleichen ihre Felder ab
    });
    if (s.tab && typeof window.recTab === 'function' && !new URLSearchParams(location.search).get('tab')) window.recTab(s.tab);
    var later = function () {
      if (s.resume === 'dashboard' && typeof window.dwEdit === 'function') window.dwEdit(true);
      if (s.resume === 'raster' && window.pdhRaster) window.pdhRaster.edit();
      if (location.hash || bad) return; // die Weiterleitung nennt selbst die Stelle
      scroll(s);
      window.setTimeout(function () { if (!touched) scroll(s); }, 400); // nachgeladene Inhalte
    };
    if (document.readyState === 'complete') later(); else window.addEventListener('load', later);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', restore); else restore();
})();

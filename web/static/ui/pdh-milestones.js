// Meilensteine im Projekt (milestones.go, project_plan.go):
// die Karte „Nächster Meilenstein“ springt in den Reiter; im Zeitplan lässt sich die Raute ziehen oder mit
// den Pfeiltasten verschieben (ändert die Prognose). Ob die Person das darf, sagt der Server je Raute
// (data-msp-url bzw. data-msp-deny) und prüft es beim Speichern noch einmal.
// Die Entscheidungen stehen in pdhMsPlanController, damit sie ohne Browser prüfbar sind
// (TestMsPlanScriptBehaviour).
(function (root) {
  'use strict';

  function addDays(iso, n) {
    var d = new Date(iso + 'T00:00:00Z');
    d.setUTCDate(d.getUTCDate() + n);
    return d.toISOString().slice(0, 10);
  }
  function dayDiff(a, b) { return Math.round((Date.parse(b + 'T00:00:00Z') - Date.parse(a + 'T00:00:00Z')) / 86400000); }
  function clampDay(iso, from, days) {
    var last = addDays(from, days - 1);
    return iso < from ? from : (iso > last ? last : iso);
  }
  function german(iso) { return iso.slice(8, 10) + '.' + iso.slice(5, 7) + '.' + iso.slice(0, 4); }

  /* mark: {id, date (ISO), url, deny, from (ISO), days, width (Pixel der Zeitachse)}.
     ui: preview(id, iso), restore(id, iso), save(mark, iso), deny(text). */
  function controller(ui) {
    var drag = null, keys = null;
    function reset() {
      if (keys) { ui.restore(keys.mark.id, keys.mark.date); keys = null; }
      if (drag) { ui.restore(drag.mark.id, drag.mark.date); drag = null; }
    }
    function commit(mark, iso) {
      if (iso === mark.date) { ui.restore(mark.id, mark.date); return false; }
      ui.save(mark, iso);
      return true;
    }
    return {
      dragging: function () { return !!(drag && drag.moved); },
      pending: function () { return keys ? keys.iso : ''; },
      start: function (mark, x) { reset(); drag = { mark: mark, x: x, iso: mark.date, moved: false }; },
      move: function (x) {
        if (!drag) return;
        var dx = x - drag.x;
        if (!drag.moved && Math.abs(dx) < 4) return; // Tippen und Zittern sind kein Ziehen
        drag.moved = true;
        if (!drag.mark.url) return;
        var width = drag.mark.width || 1;
        drag.iso = clampDay(addDays(drag.mark.date, Math.round(dx / width * drag.mark.days)), drag.mark.from, drag.mark.days);
        ui.preview(drag.mark.id, drag.iso);
      },
      // end: true = es war ein Ziehen (der folgende Klick öffnet dann nicht das Info-Fenster)
      end: function () {
        if (!drag) return false;
        var d = drag;
        drag = null;
        if (!d.moved) return false;
        if (!d.mark.url) { ui.deny(d.mark.deny); return true; }
        commit(d.mark, d.iso);
        return true;
      },
      cancel: function () { reset(); },
      // key: true = die Taste ist verarbeitet (Standardverhalten unterdrücken)
      key: function (mark, key, shift) {
        if (key === 'ArrowLeft' || key === 'ArrowRight') {
          if (!mark.url) { ui.deny(mark.deny); return true; }
          if (!keys || keys.mark.id !== mark.id) { reset(); keys = { mark: mark, iso: mark.date }; }
          var step = (shift ? 7 : 1) * (key === 'ArrowLeft' ? -1 : 1);
          keys.iso = clampDay(addDays(keys.iso, step), mark.from, mark.days);
          ui.preview(mark.id, keys.iso);
          return true;
        }
        if (!keys || keys.mark.id !== mark.id) return false;
        if (key === 'Enter' || key === ' ') { var k = keys; keys = null; commit(k.mark, k.iso); return true; }
        if (key === 'Escape') { reset(); return true; }
        return false;
      },
      blur: function (id) { if (keys && keys.mark.id === id) reset(); }
    };
  }
  root.pdhMsPlanController = controller;
  root.pdhMsPlanDays = { add: addDays, diff: dayDiff, german: german };
  if (typeof document === 'undefined' || !document.addEventListener || root.pdhMsPlanBound) return;
  root.pdhMsPlanBound = true;

  function markOf(t) { return t && t.closest ? t.closest('[data-msp-mark]') : null; }
  function plan() { return document.getElementById('ms-plan'); }
  function button(id) { var p = plan(); return p ? p.querySelector('[data-msp-mark="' + id + '"]') : null; }
  function info(btn) {
    var p = btn.closest('[data-msp]'), track = btn.closest('.msp-track');
    return {
      id: btn.getAttribute('data-msp-mark'), date: btn.getAttribute('data-msp-date'),
      url: btn.getAttribute('data-msp-url') || '', deny: btn.getAttribute('data-msp-deny') || '',
      base: btn.getAttribute('data-msp-base') || '', ask: btn.getAttribute('data-msp-ask') || '',
      from: p.getAttribute('data-from'), days: parseInt(p.getAttribute('data-days'), 10) || 1,
      width: track ? track.getBoundingClientRect().width : 1
    };
  }
  function note(text) {
    var p = plan(), box = p && p.querySelector('.msp-note');
    if (!box) return;
    box.textContent = text || '';
    box.hidden = !text;
  }
  function live(text) { var p = plan(), box = p && p.querySelector('.msp-live'); if (box) box.textContent = text; }
  function place(btn, iso) {
    var p = btn.closest('[data-msp]');
    btn.style.left = (dayDiff(p.getAttribute('data-from'), iso) / (parseInt(p.getAttribute('data-days'), 10) || 1) * 100) + '%';
  }
  function closePop() { if (typeof root.pdhMstlClose === 'function') root.pdhMstlClose(); }

  var saving = null, moved = null, refocus = '', scroll = null;
  var ctl = controller({
    preview: function (id, iso) {
      var b = button(id); if (!b) return;
      closePop();
      note('');
      place(b, iso);
      var tip = b.parentNode.querySelector('.msp-tip');
      if (!tip) { tip = document.createElement('span'); tip.className = 'msp-tip'; tip.setAttribute('aria-hidden', 'true'); b.parentNode.appendChild(tip); }
      tip.style.left = b.style.left;
      tip.textContent = german(iso);
      live(german(iso) + '. ' + (plan().getAttribute('data-moved') || ''));
    },
    restore: function (id, iso) {
      var b = button(id); if (!b) return;
      place(b, iso);
      var tip = b.parentNode.querySelector('.msp-tip');
      if (tip) tip.remove();
      live('');
    },
    save: function (mark, iso) {
      if (!root.htmx) { this.restore(mark.id, mark.date); return; }
      var values = { act: 'forecast', forecast_date: iso, view: 'plan' };
      // festgesetzter Termin: ohne Grund wird nicht verschoben
      if (mark.base && iso !== mark.base && iso !== mark.date) {
        var why = String(root.prompt(mark.ask) || '').trim();
        if (!why) { this.restore(mark.id, mark.date); return; }
        values.reason = why;
      }
      saving = { mark: mark };
      moved = mark;
      root.htmx.ajax('POST', mark.url, { target: '#ms-plan', swap: 'outerHTML', values: values });
    },
    deny: function (text) { closePop(); note(text); }
  });

  document.addEventListener('click', function (e) {
    var a = e.target.closest ? e.target.closest('[data-ms-tab]') : null;
    if (!a || typeof root.recTab !== 'function') return;
    e.preventDefault();
    root.recTab(a.getAttribute('data-ms-tab'));
  });

  var swallow = false;
  document.addEventListener('pointerdown', function (e) {
    var b = markOf(e.target);
    if (!b || e.button !== 0) return;
    swallow = false;
    ctl.start(info(b), e.clientX);
    if (b.getAttribute('data-msp-url') && b.setPointerCapture) b.setPointerCapture(e.pointerId);
  });
  document.addEventListener('pointermove', function (e) { ctl.move(e.clientX); });
  document.addEventListener('pointerup', function () { swallow = ctl.end(); });
  document.addEventListener('pointercancel', function () { ctl.cancel(); });
  // der Klick nach einem Ziehen darf das Info-Fenster nicht öffnen
  root.addEventListener('click', function (e) {
    if (swallow && markOf(e.target)) { e.stopPropagation(); e.preventDefault(); }
    swallow = false;
  }, true);
  document.addEventListener('keydown', function (e) {
    var b = markOf(e.target);
    if (!b) { if (e.key === 'Escape') ctl.cancel(); return; }
    if (e.altKey || e.ctrlKey || e.metaKey) return;
    if (ctl.key(info(b), e.key, e.shiftKey)) { e.preventDefault(); refocus = b.getAttribute('data-msp-mark'); }
  });
  document.addEventListener('focusout', function (e) {
    var b = markOf(e.target);
    if (b) ctl.blur(b.getAttribute('data-msp-mark'));
  });

  function failed(e) {
    var d = e.detail || {}, path = (d.requestConfig && d.requestConfig.path) || (d.pathInfo && d.pathInfo.requestPath) || '';
    if (!saving || path !== saving.mark.url) return;
    var m = saving.mark, p = plan();
    saving = null;
    var b = button(m.id);
    if (b) {
      place(b, m.date);
      var tip = b.parentNode.querySelector('.msp-tip');
      if (tip) tip.remove();
    }
    var text = d.xhr && d.xhr.responseText ? d.xhr.responseText.trim() : '';
    if (!text || text.length > 200 || text.charAt(0) === '<') text = p ? p.getAttribute('data-save-error') : '';
    note(text);
  }
  document.addEventListener('htmx:responseError', failed);
  document.addEventListener('htmx:sendError', failed);
  // Rückfrage „freier Tag“ abgebrochen (pdh-duedate.js): die Raute geht an ihren alten Platz
  document.addEventListener('pdh:free-day-cancel', function (e) {
    if (!moved || !e.detail || e.detail.path !== moved.url) return;
    var m = moved, b = button(m.id);
    saving = moved = null;
    if (!b) return;
    place(b, m.date);
    var tip = b.parentNode.querySelector('.msp-tip');
    if (tip) tip.remove();
    live('');
  });

  document.addEventListener('htmx:beforeSwap', function (e) {
    var t = e.detail && e.detail.target;
    if (!t || t.id !== 'ms-plan') return;
    moved = null;
    closePop();
    var s = t.querySelector('.pms-scroll');
    scroll = s ? s.scrollLeft : null;
  });
  // Verschiebung nach dem Neuladen behalten, sonst auf heute rollen (erst wenn der Plan sichtbar ist)
  function placeScroll() {
    var p = plan(), s = p && p.querySelector('.pms-scroll');
    if (!s || s.dataset.placed || !s.clientWidth) return;
    s.dataset.placed = '1';
    var today = s.querySelector('.msp-axis .msp-today');
    if (scroll) s.scrollLeft = scroll;
    else if (today) s.scrollLeft = Math.max(0, today.offsetLeft - s.clientWidth / 3);
  }
  document.addEventListener('click', function () { setTimeout(placeScroll, 0); }); // Reiter wechseln
  // nach dem Laden: rollen und den Fokus zurück auf die verschobene Raute
  document.addEventListener('htmx:afterSettle', function () {
    var p = plan(); if (!p) return;
    placeScroll();
    if (saving) {
      saving = null;
      var b = refocus && button(refocus);
      if (b && (!document.activeElement || document.activeElement === document.body)) b.focus({ preventScroll: true });
      refocus = '';
    }
  });
})(typeof window !== 'undefined' ? window : globalThis);

// Merkliste der zuletzt geöffneten Seiten (0.82.379): Pfeile Zurück/Vor neben dem Logo, Liste „Zuletzt geöffnet“.
// Gemerkt werden die letzten 20 Seiten dieser Sitzung – nur im Browser (sessionStorage), nichts geht an den Server.
// Das Tab-Ende und das Abmelden leeren die Liste. Bedienung: Pfeilknöpfe (data-hist="back|fwd|list"), Menüband (Ansicht >
// Verlauf) und die Tasten Alt+Umschalt+Links/Rechts/Unten (Alt+Links/Rechts macht schon der Browser selbst).
// Texte über pdhT, Werte aus window.PDH_BOOT – keine Vorlagen-Syntax hier.
(function () {
  'use strict';
  var MAX = 20;
  var KEY = 'pdh_hist';
  var GO = 'pdh_hist_go';

  // ── Logik ohne Browser (Test: pdh-history.test.mjs) ──────────────────────────
  // Zustand: { u: Benutzerschlüssel, l: [{h, t, at}], i: Zeiger }
  function empty(u) { return { u: u || '', l: [], i: -1 }; }

  // Adressen, die nie gemerkt werden: Anmeldung, Schnittstellen, Druck, eingebettete Ansichten, Geheimnisse in der Adresse
  var SKIP_PATH = /^\/(login|logout|api|auth|sso|oauth|uploads|terminal|override|unlock|saver|print|health|static|vendor|events|ws)(\/|$)/i;
  var SKIP_QUERY = /(^|[?&])(token|access_token|key|apikey|api_key|secret|pw|pass|password|code|sig|signature|auth|otp|embed|print)=/i;
  function recordable(path, search) {
    if (typeof path !== 'string' || path.charAt(0) !== '/' || path.charAt(1) === '/') return false;
    if (SKIP_PATH.test(path)) return false;
    if (/\/(print|druck|pdf)(\/|$)/i.test(path)) return false;
    if (search && SKIP_QUERY.test(search)) return false;
    return true;
  }

  function clean(t) { return String(t || '').replace(/\s+/g, ' ').trim().slice(0, 100); }

  // Eine Seite wurde geöffnet. nav: 'reload' | 'back_forward' | 'navigate'; go: Ziel aus der Merkliste ({i,h}) oder null.
  function visit(st, url, title, nav, go, now) {
    var s = { u: st.u, l: st.l.map(function (x) { return { h: x.h, t: x.t, at: x.at }; }), i: st.i };
    title = clean(title);
    var cur = s.l[s.i];
    if (go && typeof go.i === 'number' && go.i >= 0 && go.i < s.l.length) { // Sprung aus der Merkliste: Liste bleibt
      s.i = go.i; s.l[s.i] = { h: url, t: title || s.l[s.i].t, at: s.l[s.i].at };
      return s;
    }
    if (nav === 'reload' && cur && cur.h === url) { if (title) cur.t = title; return s; }
    if (cur && cur.h === url) { if (title) cur.t = title; return s; } // doppelter Folgeeintrag
    if (nav === 'back_forward') { // Browser-Pfeil: Eintrag in der Nähe des Zeigers suchen
      for (var d = 1; d < s.l.length; d++) {
        var cand = [s.i - d, s.i + d];
        for (var c = 0; c < 2; c++) {
          var k = cand[c];
          if (k >= 0 && k < s.l.length && s.l[k].h === url) { s.i = k; if (title) s.l[k].t = title; return s; }
        }
      }
    }
    s.l = s.l.slice(0, s.i + 1); // ein neuer Aufruf nach einem Zurück verwirft die Vorwärtsliste
    s.l.push({ h: url, t: title || url, at: now });
    while (s.l.length > MAX) s.l.shift();
    s.i = s.l.length - 1;
    return s;
  }
  function canBack(st) { return st.i > 0; }
  function canFwd(st) { return st.i >= 0 && st.i < st.l.length - 1; }

  var api = { MAX: MAX, empty: empty, recordable: recordable, visit: visit, canBack: canBack, canFwd: canFwd };
  if (typeof globalThis !== 'undefined' && globalThis.__PDHHistoryTest) { Object.assign(globalThis.__PDHHistoryTest, api); return; }
  if (typeof document === 'undefined') return;

  // ── Browser ──────────────────────────────────────────────────────────────────
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var $$ = function (s, el) { return [].slice.call((el || document).querySelectorAll(s)); };
  var userKey = function () { return String((window.PDH_BOOT || {}).userKey || ''); };

  function load() {
    try {
      var v = JSON.parse(sessionStorage.getItem(KEY) || 'null');
      if (v && Array.isArray(v.l) && typeof v.i === 'number' && v.u === userKey()) {
        v.l = v.l.filter(function (x) { return x && typeof x.h === 'string' && recordable(x.h.split('?')[0], x.h.indexOf('?') >= 0 ? x.h.slice(x.h.indexOf('?')) : ''); }).slice(-MAX);
        if (v.i >= v.l.length) v.i = v.l.length - 1;
        return v;
      }
    } catch (e) {}
    return empty(userKey());
  }
  function store(st) { try { sessionStorage.setItem(KEY, JSON.stringify(st)); } catch (e) {} }
  function clear() { try { sessionStorage.removeItem(KEY); sessionStorage.removeItem(GO); } catch (e) {} }

  var state = load();

  function pageUrl() { return location.pathname + location.search; }
  function inEmbed() { return window.name === 'pdh-embed' || document.documentElement.classList.contains('pdh-embedded') || window.top !== window; }

  function remember() {
    if (inEmbed() || !recordable(location.pathname, location.search) || !userKey()) return;
    var nav = 'navigate';
    try { var e = performance.getEntriesByType('navigation')[0]; if (e && e.type) nav = e.type; } catch (e2) {}
    var go = null;
    try { go = JSON.parse(sessionStorage.getItem(GO) || 'null'); sessionStorage.removeItem(GO); } catch (e3) {}
    state = visit(state, pageUrl(), document.title.replace(/^[^–]*?\s–\s/, '') || document.title, nav, go, Date.now());
    store(state);
  }

  function go(i) {
    if (i < 0 || i >= state.l.length || i === state.i) return;
    try { sessionStorage.setItem(GO, JSON.stringify({ i: i, h: state.l[i].h })); } catch (e) {}
    location.assign(state.l[i].h);
  }
  function note(msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('warn', msg); }
  function back() { if (canBack(state)) go(state.i - 1); else note(T('Kein früherer Eintrag in der Merkliste.')); }
  function fwd() { if (canFwd(state)) go(state.i + 1); else note(T('Kein späterer Eintrag in der Merkliste.')); }

  function timeText(at) {
    try { return new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }); } catch (e) { return ''; }
  }

  // Zustand der Knöpfe (Kopfzeile und Menüband): ausgegraut ohne Ziel, Tooltip nennt die Zielseite
  function paint() {
    var b = canBack(state), f = canFwd(state);
    var bt = b ? T('Zurück zu') + ': ' + state.l[state.i - 1].t : T('Zurück (kein früherer Eintrag)');
    var ft = f ? T('Vor zu') + ': ' + state.l[state.i + 1].t : T('Vor (kein späterer Eintrag)');
    $$('[data-hist="back"],[data-ribbon-action="hist-back"]').forEach(function (e) { e.setAttribute('aria-disabled', b ? 'false' : 'true'); e.title = bt; });
    $$('[data-hist="fwd"],[data-ribbon-action="hist-fwd"]').forEach(function (e) { e.setAttribute('aria-disabled', f ? 'false' : 'true'); e.title = ft; });
  }

  // Liste „Zuletzt geöffnet“: neueste zuerst, die aktuelle Seite markiert; ein Klick springt dorthin
  function fillList(box, rowClass) {
    box.textContent = '';
    var h = document.createElement('div'); h.className = 'pdh-hist-head';
    h.textContent = T('Zuletzt geöffnet') + ' (' + state.l.length + ' / ' + MAX + ')';
    box.appendChild(h);
    if (!state.l.length) {
      var none = document.createElement('div'); none.className = rowClass; none.setAttribute('aria-disabled', 'true');
      none.textContent = T('Noch nichts gemerkt'); box.appendChild(none); return;
    }
    for (var n = state.l.length - 1; n >= 0; n--) {
      (function (idx) {
        var x = state.l[idx];
        var a = document.createElement('button'); a.type = 'button'; a.className = rowClass + ' pdh-hist-row'; a.setAttribute('role', 'menuitem');
        a.dataset.histGo = String(idx);
        if (idx === state.i) { a.setAttribute('aria-current', 'page'); a.classList.add('on'); }
        var t = document.createElement('span'); t.className = 'pdh-hist-t'; t.textContent = x.t || x.h;
        var tm = document.createElement('span'); tm.className = 'pdh-hist-at'; tm.textContent = timeText(x.at);
        a.title = (x.t || x.h) + ' – ' + x.h.split('?')[0];
        a.appendChild(t); a.appendChild(tm); box.appendChild(a);
      })(n);
    }
  }

  var pop = null, popOwner = null;
  function popClose() {
    if (pop) { pop.remove(); pop = null; }
    if (popOwner) { popOwner.setAttribute('aria-expanded', 'false'); popOwner = null; }
  }
  function popOpen(owner) {
    popClose();
    pop = document.createElement('div'); pop.className = 'pdh-hist-pop'; pop.setAttribute('role', 'menu');
    pop.setAttribute('aria-label', T('Zuletzt geöffnet'));
    fillList(pop, 'pdh-hist-item');
    document.body.appendChild(pop);
    var z = typeof window.pdhZoom === 'function' ? window.pdhZoom() : 1;
    var r = (owner || document.body).getBoundingClientRect();
    var top = owner ? r.bottom / z + 2 : 52, left = owner ? r.left / z : 12;
    pop.style.top = Math.round(top) + 'px';
    pop.style.left = Math.round(Math.max(8, Math.min(left, window.innerWidth / z - pop.offsetWidth - 8))) + 'px';
    popOwner = owner || null;
    if (owner) owner.setAttribute('aria-expanded', 'true');
    var cur = pop.querySelector('[aria-current]') || pop.querySelector('.pdh-hist-row');
    if (cur) cur.focus();
  }

  // Aufruf aus dem Menüband (pdh-frame.js): Liste in das Aufklappmenü schreiben
  function renderMenu(dd) {
    var m = dd && dd.querySelector('.ribbon-menu'); if (!m) return;
    fillList(m, 'ribbon-item');
  }

  document.addEventListener('click', function (e) {
    var t = e.target; if (!t.closest) return;
    var g = t.closest('[data-hist-go]');
    if (g) { var i = parseInt(g.dataset.histGo, 10); popClose(); go(i); return; }
    var b = t.closest('[data-hist]');
    if (b) {
      e.preventDefault();
      if (b.getAttribute('aria-disabled') === 'true' && b.dataset.hist !== 'list') { note(b.title); return; }
      if (b.dataset.hist === 'back') back();
      else if (b.dataset.hist === 'fwd') fwd();
      else if (pop && popOwner === b) popClose(); else popOpen(b);
      return;
    }
    if (pop && !t.closest('.pdh-hist-pop')) popClose();
    if (t.closest('a[href="/logout"],a[href^="/logout?"],form[action="/logout"]')) clear(); // gemeinsam genutzte Rechner
  }, true);
  // Rechtsklick auf den Zurück-Pfeil öffnet ebenfalls die Liste
  document.addEventListener('contextmenu', function (e) {
    var b = e.target.closest && e.target.closest('[data-hist="back"],[data-hist="fwd"]');
    if (b) { e.preventDefault(); var l = document.querySelector('[data-hist="list"]'); popOpen(l || b); }
  });
  document.addEventListener('keydown', function (e) {
    if (pop) {
      var rows = $$('.pdh-hist-row', pop), at = rows.indexOf(document.activeElement);
      if (e.key === 'Escape') { var o = popOwner; popClose(); if (o) o.focus(); e.preventDefault(); return; }
      if (e.key === 'ArrowDown') { e.preventDefault(); (rows[Math.min(rows.length - 1, at + 1)] || rows[0]).focus(); return; }
      if (e.key === 'ArrowUp') { e.preventDefault(); (rows[Math.max(0, at - 1)] || rows[0]).focus(); return; }
    }
    if (!e.altKey || !e.shiftKey || e.ctrlKey || e.metaKey) return;
    if (e.getModifierState && e.getModifierState('AltGraph')) return;
    if (e.key === 'ArrowLeft') { e.preventDefault(); back(); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); fwd(); }
    else if (e.key === 'ArrowDown') { e.preventDefault(); popOpen(document.querySelector('[data-hist="list"]')); }
  });

  window.pdhHistory = { back: back, forward: fwd, renderMenu: renderMenu, paint: paint, clear: clear };
  var start = function () { remember(); paint(); };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start); else start();
})();

// Standardtasten des neuen Rahmens (0.82.145, Entwurf docs/superpowers/specs/2026-12-09-
// menueband-standard-design.md): Neu (Plus), Speichern, Kopieren, Einfügen, Sammelanlegen,
// Abbrechen, Ausschneiden, Zum Löschen vormerken – als Gruppe im Band und (bis 1180 px) als
// Leiste im Formular. Beide zeichnet derselbe Baustein, hier läuft nur das Verhalten.
//
// Seiten melden sich mit pdhStd.register({ save, cancel, dirty, newItem, bulk, copyTo, cards }).
// „cards“: Kennungen der Karten (Neu, Sammelanlegen, Kopieren), die auf der Seite ein- und
// ausgeblendet werden – offene Karte = geändert; Speichern sendet ihr Formular, Abbrechen
// blendet sie aus. Die Auswahl kennt der Server (data-std-sel an der Gruppe) oder sie wird im
// Baum angeklickt ([data-std-pick] an der Wurzel, Knoten [data-tree-node]).
//
// Zwischenablage: sessionStorage „pdh.clip“ mit { mode, kind, id, label, parent } – nie Inhalte.
// Esc leert sie. Der Server vertraut ihr nicht: Rechte, Schleifen und Stand prüft er bei jedem
// Einfügen neu (Verschieben über dieselbe Route wie das Ziehen, Kopieren über das Formular).
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var CLIP = 'pdh.clip';
  var reg = {};          // Meldungen der Seite
  var picked = null;     // im Baum angeklickt: { id, name, parent }

  function $(s, r) { return (r || document).querySelector(s); }
  function $$(s, r) { return [].slice.call((r || document).querySelectorAll(s)); }
  function group() { return $('.ribbon-group[data-std-group]'); }
  function kind() { var g = group(); return g ? g.getAttribute('data-std-kind') || '' : ''; }
  function status(kind, msg) { if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus(kind, msg); }
  function fmt(k, name) { return T(k).replace('%s', name); }

  // ── Auswahl ────────────────────────────────────────────────────
  function sel() {
    if (picked) return picked;
    var g = group();
    var id = g ? g.getAttribute('data-std-sel') || '' : '';
    return { id: id, name: g ? g.getAttribute('data-std-name') || '' : '', parent: '', can: g ? g.getAttribute('data-std-can') : null };
  }

  // Rechte am markierten Eintrag: der Server schreibt sie je Zeile in data-std-can („cut mark into“;
  // fehlt das Attribut, entscheidet allein der Server). Für die vom Server gewählte Auswahl (Lager)
  // und für „ganz oben“ steht data-std-into an der Gruppe („cut copy“, „-“ = nirgends; fehlt = unbeschränkt).
  function words(v) { return String(v || '').split(/\s+/).filter(function (x) { return x && x !== '-'; }); }
  function mayDo(s, what) { return s.can === null || words(s.can).indexOf(what) >= 0; }
  function mayInto(s, mode) {          // mode: 'cut' (verschieben) | 'copy' (kopieren)
    if (s.can !== null) return words(s.can).indexOf('into') >= 0;
    var g = group(), v = g ? g.getAttribute('data-std-into') : null;
    return v === null || words(v).indexOf(mode) >= 0;
  }

  // ── Zwischenablage ─────────────────────────────────────────────
  var clip = {
    get: function () {
      try {
        var o = JSON.parse(sessionStorage.getItem(CLIP) || 'null');
        return o && o.id && o.kind && (o.mode === 'copy' || o.mode === 'cut') ? o : null;
      } catch (e) { return null; }
    },
    set: function (mode, k, s) {
      var o = { mode: mode, kind: k, id: String(s.id), label: String(s.name || ''), parent: String(s.parent || '') };
      try { sessionStorage.setItem(CLIP, JSON.stringify(o)); } catch (e) { /* ohne Speicher: keine Ablage */ }
      return o;
    },
    clear: function () { try { sessionStorage.removeItem(CLIP); } catch (e) { /* schon leer */ } }
  };

  function markCut() {
    $$('.std-cut').forEach(function (n) { n.classList.remove('std-cut'); });
    var c = clip.get();
    if (!c || c.mode !== 'cut') return;
    $$('[data-tree-node],[data-storage-id]').forEach(function (n) {
      if (n.getAttribute('data-tree-node') === c.id || n.getAttribute('data-storage-id') === c.id) {
        var row = n.querySelector('[data-tree-row]') || n;
        row.classList.add('std-cut');
      }
    });
  }

  // ── Zustand der Tasten ─────────────────────────────────────────
  function dirty() {
    if (reg.dirty) return !!reg.dirty();
    if (reg.cards && openCard()) return true;
    if (units().length) return true;
    return !!(window.pdhEdit && window.pdhEdit.active && window.pdhEdit.active());
  }
  // Stammdatenformular der Detailseite (Leiste .rec-actbar im offenen Reiter): Speichern und Abbrechen des Bands
  // gelten ihm; die Leiste im Formular entfällt im neuen Rahmen (pdh.css). Geändert = ein Feld wurde berührt.
  // Markierung: .rec-actbar (Leiste mit Speichern/Abbrechen im Formular) oder .rec-actbtn (nur der Speichern-Knopf,
  // z. B. bei den Zeilen im Reiter Bearbeiten der Vorgänge, pdhRecSave); beide verschwinden im neuen Rahmen.
  var MARK = '.rec-pane.active .rec-actbar, .rec-pane.active .rec-actbtn';
  function recMark() { return $(MARK); }
  function recForm() {
    var m = recMark();
    return m ? (m.closest('form') || m.closest('.rec-edit')) : null;
  }
  // Formulare mit ungespeicherten Eingaben (in jedem Reiter); Zeilen ohne Formular sind .rec-edit
  function units() { return $$('[data-rec-dirty="1"]'); }
  // „Speichern“ sendet auch Formulare mit eigenem Knopf: POST bzw. hx-post in der Seite, nicht in Dialog oder
  // Seitenleiste, mit mindestens einem Text- oder Auswahlfeld (reine Häkchenlisten sind Sammelaktionen), nicht
  // mit data-band-action und nicht, wenn ihr Knopf löscht. data-band-save: auch ohne Text- oder Auswahlfeld
  // (ein Häkchen mit Bezug, z. B. „Generalüberholung“ lösen)
  // „Speichern“ steht im Band: als Standardgruppe oder (Vorgangs-Detailseiten) in der Gruppe „Bearbeiten“
  function saveKey() { return group() || $('.ribbon [data-ribbon-action="std-save"]'); }
  function ownForm(f) {
    if (f.tagName !== 'FORM' || !saveKey() || f.hasAttribute('data-band-action') || f.closest('dialog, aside, nav, .ribbon')) return false;
    // Seiten ohne Standardgruppe (Vorgangs-Detailseiten) haben auch Formulare, die buchen, beenden oder anlegen:
    // dort sendet „Speichern“ nur, was ausdrücklich mit data-band-save markiert ist
    if (!group() && !f.hasAttribute('data-band-save')) return false;
    if (!f.hasAttribute('hx-post') && (f.getAttribute('method') || '').toLowerCase() !== 'post') return false;
    // löscht der Speichern-Knopf selbst? (ein Lösch-Knopf daneben, z. B. am IT-Asset, zählt nicht)
    var s = f.querySelector('button:not([type="button"]):not([type="reset"]), input[type="submit"]');
    if (s && s.classList.contains('btn-danger')) return false;
    return f.hasAttribute('data-band-save') || !!f.querySelector('select, textarea, input:not([type="hidden"]):not([type="checkbox"]):not([type="radio"]):not([type="search"])');
  }
  // Formular ist unterwegs, die Seite wechselt gleich: ein zweites „Speichern“ sendet es nicht noch einmal
  window.addEventListener('submit', function (e) {
    var f = e.target;
    if (f && !(f.hasAttribute && f.hasAttribute('hx-post'))) leaves(f); // hx-post: erst htmx:beforeRequest
    if (f && !e.defaultPrevented && /^post$/i.test(f.getAttribute && f.getAttribute('method') || '')) f._pdhGone = Date.now();
  });
  function recSubmit(list) {
    list = list.filter(function (f) { return !(f._pdhGone && Date.now() - f._pdhGone < 3000); });
    if (!list.length) return;
    var rows = list.filter(function (x) { return x.tagName !== 'FORM'; }), forms = list.filter(function (x) { return x.tagName === 'FORM'; });
    var clickRows = function () {
      rows.forEach(function (f) { // pdhRecSave nimmt das Merkmal nach dem Speichern weg
        var b = $('.rec-actbtn', f) || $('.rec-actbar .btn-primary', f); if (b) b.click();
      });
      refresh();
    };
    if (!forms.length) { clickRows(); return; }
    var res = window.pdhSave.run(forms, {
      // Stammdatenformulare senden wie bisher ohne Knopf; Formulare mit eigenem Knopf mit diesem
      send: function (f, isLast, btn) {
        // geändert bleibt es, bis der Server gespeichert hat (nicht, wenn inzwischen weitergetippt wurde)
        f._pdhTyped = false;
        var p = window.pdhSave.send(f, isLast && !rows.length, f.querySelector('.rec-actbar, .rec-actbtn') ? null : btn);
        return p && p.then(function (r) { if (r.ok || r.why) settled(f, r.ok); /* ohne Grund: die Seite sendet selbst, Ergebnis unbekannt */ if (r.ok && !f._pdhTyped) f.removeAttribute('data-rec-dirty'); refresh(); return r; });
      }
    });
    if (res && rows.length) res.then(function (ok) { if (ok) clickRows(); });
    refresh();
  }
  function touched(e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var f = t.form || t.closest('form, .rec-edit'); // auch Felder außerhalb mit form="…"
    if (f) { f._pdhSent = false; f._pdhTyped = true; f._pdhGone = 0; }
    if (f && back(f)) { // zurückgetippt: nichts mehr zu speichern
      if (f.getAttribute('data-rec-dirty') === '1') { f.removeAttribute('data-rec-dirty'); refresh(); }
      return;
    }
    touch(f);
  }
  // Ausgangsstand eines Formulars, solange es nicht geändert ist: alle Felder samt der versteckten (Auswahlen mit
  // eigenem Skript). Unterwegs (_pdhOut = gesendeter Stand) zählt er nicht, denn was am Server steht, weiß erst die
  // Antwort: gespeichert = der gesendete Stand ist der neue Ausgangsstand, abgelehnt = der alte gilt weiter.
  function snap(f) {
    return [].slice.call(f.elements || f.querySelectorAll('input, select, textarea')).filter(function (el) { return el.name; }).map(function (el) {
      if (el.type === 'checkbox' || el.type === 'radio') return [el, el.checked];
      if (el.tagName === 'SELECT') return [el, [].slice.call(el.options || []).filter(function (o) { return o.selected; }).map(function (o) { return o.value; }).join('\n')];
      return [el, el.value];
    });
  }
  function leaves(f) {
    if (f._pdhOut) f._pdhBase = null; // die vorige Antwort blieb aus: der Stand am Server ist unbekannt
    f._pdhOut = snap(f);
  }
  // lost: keine Antwort vom PDH – vielleicht ist doch gespeichert, der Stand am Server ist unbekannt
  function settled(f, ok, lost) {
    var out = f._pdhOut;
    if (!out) return;
    f._pdhOut = null;
    if (lost && !ok) f._pdhBase = null;
    if (ok) saved(f, out);
    if (back(f)) f.removeAttribute('data-rec-dirty');
  }
  // saved: diese Felder von f stehen jetzt so am Server (auch nur ein Abschnitt, pdhRecSave)
  function saved(f, out) {
    if (f && f._pdhBase) f._pdhBase = f._pdhBase.map(function (x) { return out.filter(function (y) { return y[0] === x[0]; })[0] || x; });
  }
  function back(f) { return !!f._pdhBase && !f._pdhOut && same(f._pdhBase, snap(f)); }
  function same(a, b) { return a.length === b.length && a.every(function (x, i) { return x[0] === b[i][0] && x[1] === b[i][1]; }); }
  function remember(e) {
    var t = e.target, f = t && t.closest && (t.form || t.closest('form, .rec-edit'));
    if (f && f.getAttribute('data-rec-dirty') !== '1' && !f._pdhSent && !(f._pdhGone && Date.now() - f._pdhGone < 3000)) f._pdhBase = snap(f);
  }
  ['focusin', 'pointerdown', 'keydown', 'beforeinput'].forEach(function (n) { document.addEventListener(n, remember, true); });
  function touch(f) {
    if (!f || f.getAttribute('data-rec-dirty') === '1' || !(f.querySelector('.rec-actbar, .rec-actbtn') || ownForm(f))) return;
    f.setAttribute('data-rec-dirty', '1');
    refresh();
  }
  // Nach dem Neuladen oder „Zurück“ füllt der Browser die Felder wieder mit den alten Eingaben, ohne Ereignis:
  // weicht ein Feld vom Stand des Servers ab, gilt das Formular als geändert.
  function differs(el) {
    if (!el.name || el.disabled || /^(hidden|submit|button|reset|image|file|password|search)$/.test(el.type || '')) return false;
    if (el.type === 'checkbox' || el.type === 'radio') return el.checked !== el.defaultChecked;
    if (el.tagName !== 'SELECT') return el.value !== el.defaultValue;
    var o = [].slice.call(el.options || []), set = o.some(function (x) { return x.defaultSelected; });
    if (!set && !el.multiple) return el.selectedIndex > 0;
    return o.some(function (x) { return x.selected !== x.defaultSelected; });
  }
  function restored(e) {
    var n = {};
    try { n = performance.getEntriesByType('navigation')[0] || {}; } catch (x) { /* unbekannt */ }
    if (!(e && e.persisted) && n.type !== 'reload' && n.type !== 'back_forward') return;
    $$('form, .rec-edit').forEach(function (f) {
      f._pdhGone = 0;
      if (f.tagName === 'FORM' ? [].slice.call(f.elements || []).some(differs) : window.pdhRecDirty && window.pdhRecDirty(f)) touch(f);
    });
  }
  window.addEventListener('pageshow', function (e) { window.setTimeout(function () { restored(e); }, 0); });
  document.addEventListener('input', touched);
  document.addEventListener('change', touched);
  document.addEventListener('pdh:rectab', function () { refresh(); });
  // Mit dem eigenen Knopf (hx-post) gespeichert: das Formular gilt nicht mehr als geändert – außer es wurde während
  // des Speicherns weitergetippt. Danach zeigen Baumzeile, Beteiligte und [data-fresh] den gespeicherten Stand.
  function htmxForm(e) {
    var d = e.detail || {}, c = d.requestConfig || {}, f = c.elt || d.elt;
    return f && f.tagName === 'FORM' && !/^get$/i.test(c.verb || '') && f.hasAttribute('hx-post') && (f.querySelector('.rec-actbar, .rec-actbtn') || ownForm(f)) ? f : null;
  }
  document.addEventListener('htmx:beforeRequest', function (e) { var f = htmxForm(e); if (f) { f._pdhSent = true; leaves(f); } });
  document.addEventListener('htmx:afterRequest', function (e) {
    var f = htmxForm(e);
    if (!f) return;
    var bad = !!window.pdhSave.problem(e.detail);
    settled(f, !bad, window.pdhSave.lost(e.detail.xhr ? e.detail.xhr.status : 0));
    if (!f._pdhSent || bad) { refresh(); return; }
    f._pdhSent = false;
    f.removeAttribute('data-rec-dirty');
    refresh();
    fresh();
  });
  var freshNo = 0; // nur die Antwort auf die letzte Speicherung zählt
  function fresh() {
    var no = ++freshNo, at = location.href;
    $$('[hx-get$="/parties"]').forEach(function (el) {
      if (window.htmx && !el.contains(document.activeElement)) window.htmx.ajax('GET', el.getAttribute('hx-get'), { target: el, swap: 'innerHTML' });
    });
    if (typeof window.fetch !== 'function' || !$('.wt-leaf.on, [data-fresh]')) return;
    window.fetch(at, { credentials: 'same-origin' }).then(function (r) { return r.ok ? r.text() : ''; }).then(function (html) {
      if (!html || no !== freshNo || at !== location.href) return; // überholt oder die Seite zeigt etwas anderes
      var doc = new DOMParser().parseFromString(html, 'text/html');
      $$('.wt-leaf.on, [data-fresh]').forEach(function (el) {
        var name = el.hasAttribute('data-fresh') ? 'data-fresh' : 'data-wt-leaf', v = el.getAttribute(name);
        var n = $$('[' + name + ']', doc).filter(function (x) { return x.getAttribute(name) === v; })[0];
        if (!n || el.contains(document.activeElement)) return;
        el.innerHTML = n.innerHTML;
        if (window.htmx) window.htmx.process(el);
      });
    }).catch(function () { /* die Anzeige bleibt bis zum nächsten Laden alt */ });
  }
  function openCard() {
    var ids = reg.cards || [];
    for (var i = 0; i < ids.length; i++) {
      var c = document.getElementById(ids[i]);
      if (c && c.style.display !== 'none' && c.offsetParent !== null) return c;
    }
    return null;
  }

  // Taste grau mit Grund bzw. frei – nur Tasten mit data-why-idle (die übrigen entscheidet der Server)
  function setIdle(el, idle, whyOverride) {
    var why = whyOverride || el.getAttribute('data-why-idle') || '';
    if (el.getAttribute('data-title0') === null) el.setAttribute('data-title0', el.getAttribute('title') || '');
    var label = el.getAttribute('aria-label') || '';
    if (el.getAttribute('data-label0') === null) el.setAttribute('data-label0', label);
    if (idle) {
      el.setAttribute('aria-disabled', 'true'); el.classList.add('off');
      el.setAttribute('title', why); el.setAttribute('aria-label', el.getAttribute('data-label0') + ' – ' + why);
    } else {
      el.removeAttribute('aria-disabled'); el.classList.remove('off');
      el.setAttribute('title', el.getAttribute('data-title0')); el.setAttribute('aria-label', el.getAttribute('data-label0'));
    }
  }

  function refresh() {
    var s = sel(), c = clip.get(), d = dirty(), k = kind();
    $$('.ribbon-group[data-std-group] [data-why-idle], .fbar [data-why-idle], [data-ribbon-action="std-save"][data-why-idle], [data-ribbon-action="std-cancel"][data-why-idle]').forEach(function (el) {
      var key = el.getAttribute('data-std') || String(el.getAttribute('data-ribbon-action') || '').replace('std-', ''), idle = false, why = '', right = el.getAttribute('data-why-right') || '';
      switch (key) {
        case 'save': case 'cancel': idle = !d; break;
        case 'copy': idle = !s.id; break;
        case 'cut': case 'mark':
          idle = !s.id;
          if (!idle && !mayDo(s, key)) { idle = true; why = right; }
          break;
        case 'paste':
          idle = !c || c.kind !== (el.getAttribute('data-std-clip') || k);
          if (!idle && !mayInto(s, c.mode)) { idle = true; why = right; }
          break;
      }
      setIdle(el, idle, idle ? why : '');
    });
    // Leiste im Formular: nichts zu speichern → sie rollt mit, statt über dem Inhalt zu liegen (frame.css)
    var bar = $('.fbar');
    if (bar) bar.classList.toggle('idle', !d);
    markCut();
  }

  // ── Dialog: Grund für die Löschvormerkung ──────────────────────
  function askReason(name, o) {
    o = o || {}; // title, text, label, ok, required (Vorgabe: Grund Pflicht, Löschvormerkung)
    return new Promise(function (resolve) {
      var d = document.createElement('dialog');
      d.className = 'frame-dialog';
      d.setAttribute('role', 'dialog'); d.setAttribute('aria-modal', 'true'); d.setAttribute('aria-labelledby', 'std-mark-title');
      var f = document.createElement('form'); f.method = 'dialog';
      var h = document.createElement('h3'); h.id = 'std-mark-title'; h.textContent = o.title || T('Zum Löschen vormerken');
      var p = document.createElement('p'); p.textContent = o.text || (name ? '„' + name + '“' : '');
      var lab = document.createElement('label'); lab.className = 'form-label'; lab.htmlFor = 'std-mark-reason'; lab.textContent = o.label || T('Grund für die Löschvormerkung');
      var ta = document.createElement('textarea'); ta.id = 'std-mark-reason'; ta.className = 'form-input'; ta.rows = 2; ta.maxLength = 500; ta.required = o.required !== false;
      var bar = document.createElement('div'); bar.className = 'frame-dialog-bar';
      var no = document.createElement('button'); no.type = 'button'; no.className = 'btn'; no.textContent = T('Abbrechen');
      var ok = document.createElement('button'); ok.type = 'submit'; ok.className = 'btn btn-primary'; ok.textContent = o.ok || T('Vormerken');
      no.onclick = function () { d.close('cancel'); };
      bar.appendChild(no); bar.appendChild(ok);
      [h, p, lab, ta, bar].forEach(function (x) { f.appendChild(x); });
      d.appendChild(f); document.body.appendChild(d);
      f.addEventListener('submit', function (e) {
        e.preventDefault();
        if (ta.required && !ta.value.trim()) { ta.focus(); status('error', T('Bitte einen Grund eintragen.')); return; }
        d.close('ok');
      });
      d.addEventListener('close', function () {
        var v = d.returnValue === 'ok' ? ta.value.trim() : null;
        d.remove(); resolve(v);
      });
      d.showModal(); ta.focus();
    });
  }

  function note(msg) {
    if (typeof window.pdhRememberNote === 'function') window.pdhRememberNote(msg);
  }

  // fehlt das Recht am Ziel, sagt die Statusleiste warum (Grund vom Server in data-why-right)
  function denyInto(s, mode, el) {
    if (mayInto(s, mode)) return false;
    status('error', el && el.getAttribute && el.getAttribute('data-why-right') || T('Erst einen Eintrag markieren.'));
    return true;
  }

  // ── „Neu“ je Reiter (area_pages.go areaNewTabs) ────────────────
  // Arg „tabs:{"<Reiter>":{t,l,w},"*":{…}}“: Seiten, deren Reiter ohne Neuladen wechseln (recTab).
  // t = „show:<id>“ oder Pfad dieses Servers, l = Beschriftung, w = Grund, wenn hier nichts angelegt wird.
  function paneNow() { var p = $('.rec-pane.active[data-pane]'); return p ? p.getAttribute('data-pane') : ''; }
  function tabsMap(a) {
    a = String(a || '');
    if (a.indexOf('tabs:') !== 0) return null;
    try { var m = JSON.parse(a.slice(5)); return m && typeof m === 'object' ? m : null; } catch (e) { return null; }
  }
  function tabsPick(m) { var e = m[paneNow()] || m['*']; return e && typeof e === 'object' ? e : null; }
  function ownPath(u) { return typeof u === 'string' && /^\/(?![\/\\])/.test(u); }
  function tabsFollow() {
    $$('[data-std="new"][data-ribbon-arg^="tabs:"]').forEach(function (b) {
      var m = tabsMap(b.getAttribute('data-ribbon-arg'));
      if (!m) return;
      var e = tabsPick(m), sp = $('span', b), label = (e && e.l) || T('Neu');
      if (sp) sp.textContent = label;
      b.setAttribute('data-title0', label); b.setAttribute('data-label0', label);
      var off = !e || !e.t;
      setIdle(b, off, off ? ((e && e.w) || T('Hier kann nichts angelegt werden.')) : '');
    });
  }
  document.addEventListener('pdh:rectab', tabsFollow);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', tabsFollow); else tabsFollow();

  // ── Behandler ──────────────────────────────────────────────────
  var run = {
    'new': function (arg, el) {
      var a = String(arg || ''), s = sel(), m = tabsMap(a);
      if (m) {
        var e = tabsPick(m);
        if (!e || !e.t) { status('error', (e && e.w) || T('Hier kann nichts angelegt werden.')); return; }
        if (e.t.indexOf('show:') === 0) window.pdhFrame.run('show', e.t.slice(5));
        else if (ownPath(e.t)) location.href = e.t;
        return;
      }
      if (a === 'call:new' && denyInto(s, 'copy', el)) return;
      if (a.indexOf('show:') === 0) { window.pdhFrame.run('show', a.slice(5)); return; }
      if (a.indexOf('create:') === 0 && typeof window.pdhCreate === 'function') { window.pdhCreate(a.slice(7)); return; }
      if (a === 'call:new' && reg.newItem) { reg.newItem(s.id); return; }
    },
    save: function () {
      if (reg.save) { reg.save(); return; }
      var list = units(), card = reg.cards && openCard(), cf = card ? $('form', card) : null;
      if (list.length) { recSubmit(list); return; }
      if (cf) { recSubmit([cf]); return; }
      var rf = recForm();
      if (rf) { recSubmit([rf]); return; }
      if (window.pdhEdit && window.pdhEdit.active && window.pdhEdit.active()) { window.pdhFrame.run('save-edit', ''); return; }
      status('ok', T('Keine Änderung zu speichern.'));
    },
    cancel: function (confirmed) {
      if (!dirty()) { status('ok', T('Keine Änderung zu verwerfen.')); return; }
      var edit = window.pdhEdit && window.pdhEdit.dirty && window.pdhEdit.dirty(), list = units();
      if (!confirmed && (reg.cards || edit || list.length)) {
        // Rückfrage im PDH-Fenster; ohne das Fenster (Logiktests) fragt der Browser
        var self = this, q = T('Änderungen verwerfen?');
        (window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(window.confirm(q))).then(function (ok) { if (ok) self.cancel(true); });
        return;
      }
      if (reg.cancel) { reg.cancel(); return; }
      var card = reg.cards && openCard();
      if (card) { card.style.display = 'none'; list.forEach(function (f) { if (card.contains(f)) f.removeAttribute('data-rec-dirty'); }); refresh(); return; }
      if (list.length) { // Formulare zurücksetzen; die Leiste kennt den Rückweg („Abbrechen“ als Verweis), sonst bleibt man auf der Seite
        var back = null, reload = false;
        list.forEach(function (f) {
          back = back || $('.rec-actbar a[href]', f);
          f.removeAttribute('data-rec-dirty');
          if (f.tagName === 'FORM') f.reset(); else reload = true; // Zeilen ohne Formular: Seite neu laden
        });
        if (reload) { location.reload(); return; }
        refresh();
        if (back) location.href = back.getAttribute('href');
        return;
      }
      window.pdhFrame.run('cancel-edit', '');
    },
    copy: function () { mark('copy', T('„%s“ kopiert.')); },
    cut: function () { mark('cut', T('„%s“ ausgeschnitten.')); },
    paste: function (arg, el) {
      var c = clip.get(), s = sel();
      if (!c || c.kind !== ((el && el.getAttribute('data-std-clip')) || kind())) return;
      if (c.mode === 'cut') {
        if (typeof window.pdhTreeDrop !== 'function') return;
        if (denyInto(s, 'cut', el)) return;
        // die Ablage bleibt, bis der Server das Verschieben bestätigt hat; bei einem Fehler nennt die Statusleiste den Grund
        var drop;
        try { drop = Promise.resolve(window.pdhTreeDrop(c.id, s.id)); } catch (e) { drop = Promise.reject(e); }
        // nur leeren, wenn die Ablage noch dieselbe ist (inzwischen neu belegt = behalten)
        drop.then(function (moved) { var cur = clip.get(); if (moved && cur && cur.id === c.id && cur.mode === c.mode) clip.clear(); })
          .catch(function (err) { status('error', err && err.message ? err.message : String(err)); });
        return;
      }
      if (denyInto(s, 'copy', el)) return;
      if (reg.copyTo) { reg.copyTo(c, s.id); return; } // Kopieren bleibt in der Ablage (mehrfach einfügbar), Esc leert
      var a = String(arg || '');
      if (a.indexOf('url:') === 0) {
        var q = '?kopieren=' + encodeURIComponent(c.id) + (s.id ? '&ziel=' + encodeURIComponent(s.id) : '');
        location.href = a.slice(4) + q;
      }
    },
    bulk: function (arg, el) { var s = sel(); if (reg.bulk && !denyInto(s, 'copy', el)) reg.bulk(s.id); },
    mark: function (arg, el) {
      var s = sel(), module = String(arg || '');
      if (!s.id || !module) { status('error', T('Erst einen Eintrag markieren.')); return; }
      if (!mayDo(s, 'mark')) { status('error', el && el.getAttribute && el.getAttribute('data-why-right') || T('Erst einen Eintrag markieren.')); return; }
      askReason(s.name || s.id).then(function (reason) {
        if (reason === null) return;
        var go = function () {
          window.pdhFrame.formPost('/records/state/' + encodeURIComponent(module) + '/' + encodeURIComponent(s.id), { action: 'mark', reason: reason })
            .then(function () { note(T('Zum Löschen vorgemerkt.')); location.reload(); })
            .catch(function (err) { status('error', err && err.message ? err.message : String(err)); });
        };
        if (window.pdhEdit && window.pdhEdit.guard) window.pdhEdit.guard(go); else go();
      });
    }
  };

  function mark(mode, msg) {
    var s = sel();
    if (!s.id) { status('error', T('Erst einen Eintrag markieren.')); return; }
    clip.set(mode, kind(), s);
    status('ok', fmt(msg, s.name || s.id));
    refresh();
  }

  window.pdhStd = {
    register: function (o) { reg = Object.assign(reg, o || {}); refresh(); },
    sel: sel,
    snap: snap, saved: saved, settled: settled, // Abschnitte einzeln gespeichert (pdhRecSave)
    touch: touch, // Formular gilt als geändert (pdh-stay.js nach einer Ablehnung)
    // Taste „Status“ im Menüband (record_status_ribbon.go): arg = „<Modul>:<id>:<Aktion>“, Aktionen wie
    // POST /records/state/{Modul}/{id} (lock, unlock, deactivate, activate, mark, unmark, delete_now)
    state: function (arg, el) {
      var p = String(arg || '').split(':');
      if (p.length !== 3 || !p[0] || !p[1] || !p[2]) return;
      var module = p[0], id = p[1], action = p[2];
      var go = function (reason) {
        var fields = { action: action };
        if (reason) fields.reason = reason;
        var send = function () {
          window.pdhFrame.formPost('/records/state/' + encodeURIComponent(module) + '/' + encodeURIComponent(id), fields)
            .then(function (r) {
              var to = r && r.headers ? r.headers.get('HX-Redirect') : ''; // endgültig gelöscht: zurück zur Liste
              if (to && /^\/(?![\/\\])/.test(to)) { note(T('Datensatz gelöscht.')); location.href = to; return null; }
              return r.text().then(function (html) {
                var n = new DOMParser().parseFromString(html, 'text/html').querySelector('.rm-note'); // Meldung des Servers
                note((n && n.textContent.trim()) || T('Status geändert.'));
                location.reload();
              });
            })
            .catch(function (err) { status('error', err && err.message ? err.message : String(err)); });
        };
        if (window.pdhEdit && window.pdhEdit.guard) window.pdhEdit.guard(send); else send();
      };
      if (['lock', 'deactivate', 'mark', 'delete_now'].indexOf(action) < 0) { go(''); return; }
      askReason('', {
        title: (el && el.getAttribute('aria-label')) || T('Status'), text: (el && el.getAttribute('data-ribbon-confirm')) || '',
        label: T('Grund (optional, erscheint in der Historie)'), ok: T(action === 'delete_now' ? 'Löschen' : 'Ausführen'), required: false
      }).then(function (reason) { if (reason !== null) go(reason); });
    },
    clip: clip,
    refresh: refresh,
    run: function (key, arg, el) { if (run[key]) run[key](arg, el); window.setTimeout(refresh, 60); }
  };

  // ── Auswahl im Baum anklicken ([data-std-pick] an der Wurzel) ──
  document.addEventListener('click', function (e) {
    var root = e.target.closest && e.target.closest('[data-std-pick]');
    if (!root || e.target.closest('a,button,input,select,textarea,label,summary')) return;
    var node = e.target.closest('[data-tree-node]');
    if (!node) return;
    $$('.std-sel').forEach(function (n) { n.classList.remove('std-sel'); });
    picked = { id: node.getAttribute('data-tree-node'), name: node.getAttribute('data-tree-name') || '', parent: node.getAttribute('data-tree-parent') || '', can: node.getAttribute('data-std-can') };
    $$('[data-std-pick] [aria-current=true]').forEach(function (n) { n.removeAttribute('aria-current'); });
    var prow = node.querySelector('[data-tree-row]') || node;   // Zustand auch für Vorlesegeräte
    prow.setAttribute('aria-current', 'true');
    prow.classList.add('std-sel');
    refresh();
  });
  // Tastatur: Zeilen der Baumauswahl fokussierbar, Enter/Leertaste wählt aus
  function makeKeyboard() {
    $$('[data-std-pick] [data-tree-node]').forEach(function (n) {
      var row = n.querySelector('[data-tree-row]') || n;
      if (row.getAttribute('tabindex') === null) { row.setAttribute('tabindex', '0'); row.setAttribute('role', 'button'); }
    });
  }
  document.addEventListener('keydown', function (e) {
    if ((e.key === 'Enter' || e.key === ' ') && e.target.matches && e.target.matches('[data-std-pick] [data-tree-row][role=button], [data-std-pick] [data-tree-node][role=button]')) {
      e.preventDefault(); e.target.click(); return;
    }
    if (e.key === 'Escape' && clip.get() && !document.querySelector('dialog[open]')) { clip.clear(); refresh(); }
  });
  // Bearbeitung der Seite (pdh-edit.js) beginnt oder endet; Formulare öffnen sich
  document.addEventListener('pdh:edit', refresh);
  document.addEventListener('change', refresh);
  window.addEventListener('storage', refresh);
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', refresh); else refresh();
  // Karten werden mit style.display ein- und ausgeblendet: ein leichter Takt hält die Tasten aktuell
  window.setInterval(function () { if (document.visibilityState === 'visible') { makeKeyboard(); refresh(); } }, 1000);
  makeKeyboard();
})();

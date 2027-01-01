// Neuer Rahmen (0.90.0 Teil 2) – nur von frame.gohtml geladen. Bereiche, Menüband,
// Befehlszeile Strg+K und Statusleiste; Werte aus window.PDH_BOOT, Texte über pdhT
// (Datenblock pdh-boot in widgets/frame_shared.gohtml). Aktionen des Menübands kommen
// als Namen aus ribbon.go (data-ribbon-action), nie als JavaScript-Text.
(function () {
  'use strict';
  var T = function (k) { return typeof window.pdhT === 'function' ? window.pdhT(k) : k; };
  var $ = function (s, el) { return (el || document).querySelector(s); };
  var $$ = function (s, el) { return [].slice.call((el || document).querySelectorAll(s)); };
  window.pdhFrame = window.pdhFrame || {};

  // ── Bereichsleiste ─────────────────────────────────────────────
  function railToggle(open) {
    var rail = $('.rail'), btn = $('[data-rail-more]');
    if (!rail || !btn) return;
    rail.classList.toggle('open', open);
    btn.setAttribute('aria-expanded', open ? 'true' : 'false');
  }
  try { if (localStorage.getItem('pdh_rail_narrow') === '1') document.documentElement.classList.add('rail-narrow'); } catch (e) {}

  // Reihenfolge der sichtbaren Bereiche (data-order). Favoriten schickt der Server
  // nicht mit: „Favorit“ sendet nur den einen Eintrag, ausgeblendete bleiben erhalten.
  function order() {
    var r = $('.rail');
    return ((r && r.dataset.order) || '').split(' ').filter(Boolean);
  }
  function save(url, body, reload, okMsg) {
    return fetch(url, { method: 'POST', credentials: 'same-origin', pdhQuiet: true, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      .then(function (r) { return r.json().catch(function () { return {}; }).then(function (j) { if (!r.ok || !j.success) throw new Error(j.error || ('HTTP ' + r.status)); }); })
      .then(function () {
        if (okMsg && typeof window.setGlobalStatus === 'function') window.setGlobalStatus('ok', okMsg);
        if (reload) location.reload();
      })
      .catch(function (e) {
        if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('error', T('Nicht gespeichert'), null, String(e && e.message || e));
      });
  }

  // Bereiche ordnen: kleiner Dialog mit Nach oben / Nach unten
  function openOrder() {
    var rail = $('.rail');
    if (!rail || $('.frame-dialog')) return;
    var items = $$('[data-area]', rail).map(function (a) { return { key: a.dataset.area, label: a.getAttribute('title') || a.dataset.area }; });
    var box = document.createElement('div');
    box.className = 'frame-dialog';
    box.setAttribute('role', 'dialog');
    box.setAttribute('aria-modal', 'true');
    box.setAttribute('aria-label', T('Bereiche ordnen'));
    var close = function () { box.remove(); };
    var draw = function () {
      box.innerHTML = '';
      var h = document.createElement('h2'); h.textContent = T('Bereiche ordnen'); box.appendChild(h);
      var ul = document.createElement('ol'); ul.className = 'frame-order';
      items.forEach(function (it, i) {
        var li = document.createElement('li');
        var s = document.createElement('span'); s.textContent = it.label; li.appendChild(s);
        [['up', 'ti-arrow-up', T('Nach oben'), -1], ['down', 'ti-arrow-down', T('Nach unten'), 1]].forEach(function (m) {
          var b = document.createElement('button');
          b.type = 'button'; b.className = 'btn btn-small'; b.title = m[2]; b.setAttribute('aria-label', m[2] + ': ' + it.label);
          b.innerHTML = '<i class="ti ' + m[1] + '"></i>';
          var j = i + m[3];
          b.disabled = j < 0 || j >= items.length;
          b.onclick = function () { var x = items[i]; items[i] = items[j]; items[j] = x; draw(); };
          li.appendChild(b);
        });
        ul.appendChild(li);
      });
      box.appendChild(ul);
      var bar = document.createElement('div'); bar.className = 'frame-dialog-bar';
      var firm = document.createElement('button'); firm.type = 'button'; firm.className = 'btn'; firm.classList.add('fd-firm'); firm.textContent = T('Wie Firmenvorgabe');
      firm.onclick = function () { save('/account/ui-areas', { reset_order: true }, true); };
      var cancel = document.createElement('button'); cancel.type = 'button'; cancel.className = 'btn'; cancel.textContent = T('Abbrechen'); cancel.onclick = close;
      var ok = document.createElement('button'); ok.type = 'button'; ok.className = 'btn btn-primary'; ok.textContent = T('Speichern');
      ok.onclick = function () { save('/account/ui-areas', { order: items.map(function (it) { return it.key; }) }, true); };
      bar.appendChild(firm); bar.appendChild(cancel); bar.appendChild(ok); box.appendChild(bar);
    };
    draw();
    box.addEventListener('keydown', function (e) { if (e.key === 'Escape') close(); });
    document.body.appendChild(box);
    var first = $('button:not([disabled])', box); if (first) first.focus();
  }

  // ── Menüband ───────────────────────────────────────────────────
  var ACTIONS = {
    'create': function (arg) { if (typeof window.pdhCreate === 'function') { if (arg) window.pdhCreate(arg); else window.pdhCreate(); } },
    // mit Wert: diesen Reiter der rechten Leiste öffnen (Copilot, Chat, Hilfe), sonst Leiste ein/aus
    'toggle-right': function (arg) {
      if (arg && typeof window.activateContextTab === 'function') window.activateContextTab(arg);
      else if (typeof window.toggleSidebar === 'function') window.toggleSidebar('right');
    },
    // sichtbares Suchfeld im Menüband, sonst die Befehlszeile (0.82.98)
    'search': function () { searchOpen(); },
    // Vorgangsseiten (0.82.98, work_ribbon.go): Reiter öffnen, Feld eines Reiters fokussieren,
    // Bearbeiten, Fertigstellen-Assistent, Löschen, Zeit am Vorgang, Baum-Ansicht je Benutzer
    'rec-tab': function (arg) {
      if (!arg || typeof window.recTab !== 'function') return;
      window.recTab(arg);
      var a = $('.rec-tabs > .rec-tab.active[data-tab]');
      recMark(a ? a.dataset.tab : arg);
    },
    'rec-focus': function (arg) { recFocus(arg); },
    'rec-wait': function (arg) {
      var p = splitRef(arg);
      if (p && window.pdhWait) window.pdhWait.open(p[0], p[1]);
    },
    'rec-pause': function (arg) {
      var p = splitRef(arg);
      if (p && typeof window.pdhPause === 'function') window.pdhPause(p[0], p[1]);
    },
    'rec-edit': function () {
      if (typeof window.mdToggleEdit === 'function') window.mdToggleEdit();
      else if (typeof window.recTab === 'function') window.recTab('edit');
    },
    // Büroklammer (0.82.325, pdh-drop.js): Dateien an den markierten bzw. aufgeklappten Vorgang hängen
    'rec-attach': function (arg) { if (window.pdhDrop && arg) window.pdhDrop.pick(arg); },
    'complete': function (arg) {
      var p = splitRef(arg);
      if (!p) return;
      if (typeof window.pdhComplete === 'function') window.pdhComplete(p[0], p[1]);
      else failed(new Error(T('Der Assistent ist nicht geladen – bitte die Seite neu laden.')));
    },
    // Taste Status der Stammdaten (record_status_ribbon.go, pdh-std.js)
    'rec-state': function (arg, el) { if (window.pdhStd && window.pdhStd.state) window.pdhStd.state(arg, el); },
    'rec-post': function (arg, el) { recPost(arg, el && el.dataset ? el.dataset.ribbonConfirm : ''); },
    // Seite öffnen, die der Server erst anlegt (Übersicht vor dem Löschen, it_deletion_web.go): absenden wie ein Formular, ohne Rückfrage
    'post-open': function (arg) {
      if (!ownPath(arg)) return;
      withGuard(function () {
        var f = document.createElement('form');
        f.method = 'post'; f.action = arg; f.hidden = true;
        document.body.appendChild(f); f.submit();
      });
    },
    // Kästchen einer Liste ein- und ausblenden (it.gohtml)
    'pick': function (arg) {
      var el = arg ? document.getElementById(arg) : null;
      if (el) el.dispatchEvent(new CustomEvent('pdh-pick'));
    },
    // Status eines Projekts (project_status_web.go): „<id>:<jetzt>:<neu>“
    'prj-status': function (arg) {
      var p = String(arg || '').split(':');
      if (p.length !== 3 || !p[0] || !p[2]) return;
      withGuard(function () {
        formPost('/projects/' + encodeURIComponent(p[0]) + '/status', { old: p[1], status: p[2] })
          .then(function () { noteAfterReload(T('Status geändert.')); location.reload(); }).catch(failed);
      });
    },
    // laufenden Stillstand beenden (downtime_tree.go): bestätigen, senden, Seite neu laden
    'rec-end': function (arg, el) {
      if (!ownPath(arg)) return;
      ask((el && el.dataset && el.dataset.ribbonConfirm) || T('Diesen Stillstand jetzt beenden?')).then(function (ok) { if (ok) withGuard(function () {
        formPost(arg, {}).then(function (r) {
          var u = null;
          if (r && r.redirected) { try { u = new URL(r.url); } catch (e) { u = null; } }
          if (u && u.origin === location.origin && u.searchParams.get('err')) throw new Error(u.searchParams.get('err'));
          noteAfterReload(T('Stillstand beendet.'));
          location.reload();
        }).catch(failed);
      }); });
    },
    // Aus dem Archiv zurückholen: Fenster vom Server (pdh-app.js, record_reopen.go)
    'rec-reopen': function (arg) { if (typeof window.pdhReopen === 'function') window.pdhReopen(arg); },
    // erledigte Störung oder Aufgabe wieder öffnen (record_open_again.go)
    'rec-open-again': function (arg, el) { withGuard(function () { if (typeof window.pdhOpenAgain === 'function') window.pdhOpenAgain(arg, el); }); },
    // Lagerseiten (stock_ribbon.go): Formular per Kennung zeigen, Lagerort verschieben
    'show': function (arg) { showEl(arg); },
    // Messstellen (plant_tree.go): Knopf in der Zeile der ausgewählten Messstelle drücken
    'meter-row': function (arg) { if (typeof window.pdhMeter === 'function') window.pdhMeter(arg); },
    // Stammdaten hinzufügen (pdh-masterdata.js): Hersteller/Lieferant oder Kostenstelle
    // Chat-Archiv (pdh-chat-archive.js über chat.gohtml): archive | view | empty
    'chat-arch': function (arg) { if (window.Chat && typeof window.Chat.archiveAction === 'function') window.Chat.archiveAction(arg); },
    'md-add': function (arg) { if (typeof window.pdhMasterAdd === 'function') window.pdhMasterAdd(arg, null); },
    'tree-move': function (arg) {
      if (!arg || typeof window.pdhTreeMoveTo !== 'function') return;
      var b = document.createElement('button'); b.setAttribute('data-tree-id', arg); window.pdhTreeMoveTo(b);
    },
    // nicht /<art>/{id}/time/start – das antwortet auch bei Fehlern mit 200
    'rec-time': function (arg) { var p = splitRef(arg); if (p) timePost('/time/start-web', { ref_type: p[0], ref_id: p[1] }, T('Zeit läuft.')); },
    // je Benutzer gespeichert (users.ui_areas), kein Cookie
    'tree-mode': function (arg) { if (arg === 'full' || arg === 'plant') withGuard(function () { save('/account/ui-areas', { tree: arg }, true); }); },
    // Ziehen im Baum ein/aus (Vorgabe aus); gilt für diese Sitzung, übersteht das Neuladen nach einem Verschieben
    'tree-edit': function () { treeEdit(!document.documentElement.classList.contains('tree-edit')); },
    // Zeilen je Spalte im Lesebereich: je Benutzer gespeichert (users.ui_areas), 0 = wie die Firma
    'feed-rows': function (arg) { var n = parseInt(arg, 10); if ([0, 3, 5, 10, 20].indexOf(n) >= 0) withGuard(function () { save('/account/feed-rows', { rows: n }, true); }); },
    // Kombinationsansicht (pdh-pins.js): angehakte Reiter als eigener Standard für alle Detailansichten
    // (users.ui_areas, „pindef“); gilt schon genau dasselbe, wird der Standard gelöscht
    'pins-default': function () {
      var p = window.pdhPins; if (!p) return;
      var cur = p.current(), def = p.defaults();
      var same = cur.length === def.length && cur.every(function (k) { return def.indexOf(k) >= 0; });
      withGuard(function () { save('/account/pin-default', { tabs: same ? [] : cur }, true); });
    },
    'pins-clear': function () { if (window.pdhPins) window.pdhPins.clear(); },
    'share-chat': function () { if (typeof window.pdhShareToChat === 'function') window.pdhShareToChat(); },
    'override-login': function () { var m = document.getElementById('override-login-modal'); if (m) m.style.display = 'flex'; },
    'undo': function () { if (window.pdhEdit) window.pdhEdit.undo(); },
    // Band „Speichern“: speichern und die Seite neu – sie bleibt im Bearbeiten (pdh-stay.js).
    // „Abbrechen“ beendet es; eine Seite mit data-edit-after führt dann zur Ansicht
    'save-edit': function () { if (window.pdhEdit) window.pdhEdit.save().then(function (ok) { if (ok) location.reload(); }); },
    'cancel-edit': function () { if (window.pdhEdit) { window.pdhEdit.cancel(); if (window.pdhStay) window.pdhStay.drop(); afterEdit(); } },
    // Standardtasten (ribbon_std.go, pdh-std.js): Behandler und Zwischenablage liegen in window.pdhStd
    'std-new': function (arg, el) { if (window.pdhStd) window.pdhStd.run('new', arg, el); },
    'std-save': function (arg, el) { if (window.pdhStd) window.pdhStd.run('save', arg, el); },
    'std-copy': function (arg, el) { if (window.pdhStd) window.pdhStd.run('copy', arg, el); },
    'std-paste': function (arg, el) { if (window.pdhStd) window.pdhStd.run('paste', arg, el); },
    'std-bulk': function (arg, el) { if (window.pdhStd) window.pdhStd.run('bulk', arg, el); },
    'std-cancel': function (arg, el) { if (window.pdhStd) window.pdhStd.run('cancel', arg, el); },
    'std-cut': function (arg, el) { if (window.pdhStd) window.pdhStd.run('cut', arg, el); },
    'std-mark': function (arg, el) { if (window.pdhStd) window.pdhStd.run('mark', arg, el); },
    'scan': function () { if (typeof window.pdhScanLive === 'function') window.pdhScanLive(); }, // Kamera (pdh-viewer.js)
    'noop': function () {}, // Platzhalter (z. B. „Noch nichts geöffnet“)
    // Dienst im Mittelrahmen (services.go): Rahmen neu laden bzw. die Adresse in neuem Fenster
    'service-reload': function () { var f = document.getElementById('svc-frame'); if (f) f.src = f.src; },
    'service-open': function () { var f = document.getElementById('svc-frame'); var u = f ? f.dataset.url : ''; if (u) window.open(u, '_blank', 'noopener'); },
    'dash-reset': function () { if (typeof window.dwReset === 'function') window.dwReset(); },
    // Cockpit der Core-Einstellungen (cockpit.go): das Raster der Seite selbst bearbeiten
    // (nie auf die Startseite wechseln wie „Startseite anpassen“), Firmenvorgabe mit Rückfrage
    'grid-edit': function () { if (typeof window.dwEdit === 'function') window.dwEdit(true); },
    // Rastermodus (pdh-raster.js): Seite mit Baum anordnen
    'raster-edit': function () { if (window.pdhRaster) window.pdhRaster.edit(); },
    'raster-toggle': function (arg) { if (window.pdhRaster) window.pdhRaster.toggle(arg); },
    'raster-reset': function () { if (window.pdhRaster) window.pdhRaster.reset(); },
    'raster-save': function () { if (window.pdhRaster) window.pdhRaster.save(); },
    'raster-cancel': function () { if (window.pdhRaster) window.pdhRaster.cancel(); },
    'raster-firm': function () { if (window.pdhRaster) window.pdhRaster.firm(); },
    'raster-firm-reset': function () { if (window.pdhRaster) window.pdhRaster.firmReset(); },
    'cockpit-standard': function () { confirmPost('/core/settings/cockpit/default', { action: 'set' }, T('Die jetzige Zusammenstellung des Cockpits wird die Vorgabe der Firma. Wer sein Cockpit schon angepasst hat, behält es, bis er „Auf Vorgabe zurücksetzen“ drückt.'), T('Als Standard für alle gesetzt.')); },
    // Übersicht eines Bereichs (area_overview.go): Firmenvorgabe mit Rückfrage
    'area-standard': function (arg) { if (arg) confirmPost('/uebersicht/' + encodeURIComponent(arg) + '/default', { action: 'set' }, T('Die jetzige Zusammenstellung dieser Übersicht wird die Vorgabe der Firma. Wer sie schon angepasst hat, behält seine, bis er „Auf Vorgabe zurücksetzen“ drückt.'), T('Als Standard für alle gesetzt.')); },
    // Baustein Liste (pdh-list.js): Spalten wählen, Liste drucken
    'list-cols': function () { if (window.pdhList) window.pdhList.cols(); },
    'list-print': function () { window.pdhPrint.page(); },
    // Schichtplan als PDF: Auswahlfenster der Planerseite
    'planner-pdf': function () { var d = document.getElementById('pl-pdf'); if (d && d.showModal && !d.open) d.showModal(); },
    // Protokolle (pdh-protocol.js): Drucken, Freigeben, Senden der Auswahl
    'proto-bulk': function (arg) { if (window.pdhProtocol) window.pdhProtocol.bulk(arg); },
    // Material buchen (pdh-book.js)
    'book-submit': function () { if (window.pdhBook) window.pdhBook.submit(); },
    'book-cancel': function () { if (window.pdhBook) window.pdhBook.cancel(); },
    'book-add': function () { if (window.pdhBook) window.pdhBook.focusFind(); },
    'book-scan': function () { if (window.pdhBook) window.pdhBook.scan(); },
    'book-remove': function () { if (window.pdhBook) window.pdhBook.removeRow(); },
    // Inventur (pdh-stocktake.js)
    'st-save': function () { if (window.pdhStocktake) window.pdhStocktake.save(); },
    'st-book': function () { if (window.pdhStocktake) window.pdhStocktake.book(); },
    'st-cancel': function () { if (window.pdhStocktake) window.pdhStocktake.cancel(); },
    'st-scan': function () { if (window.pdhStocktake) window.pdhStocktake.scan(); },
    // Einstellseiten (pdh-settings.js): Abschnitt speichern bzw. verwerfen
    'settings-save': function () { if (window.pdhSettings) window.pdhSettings.save(); },
    // Personenseite: das Formular des offenen Reiters absenden, ohne Formular zum Reiter Stammdaten
    'person-save': function () {
      var f = document.querySelector('.rec-pane.active form.rec-form');
      if (f && f.requestSubmit) { f.requestSubmit(); return; }
      if (ACTIONS['rec-tab']) ACTIONS['rec-tab']('master');
    },
    'settings-reset': function () { if (window.pdhSettings) window.pdhSettings.reset(); },
    'addw': function () { if (typeof window.dwOpenCatalog === 'function') window.dwOpenCatalog(); },
    // Zeit ohne Vorgang braucht einen kurzen Text (Zielart „Sonstiges“, zeit_ziele.go)
    'time-start': function () {
      var txt = window.prompt(T('Woran arbeitest du?'));
      if (txt && txt.trim()) timePost('/time/start-web', { target_kind: 'other', description: txt.trim() }, T('Zeit läuft.'));
    },
    'time-stop': function (arg) { if (arg) timePost('/time/' + encodeURIComponent(arg) + '/stop-web', null, T('Zeit gestoppt und gebucht.')); },
    // Fenster „Zeit manuell erfassen“ (pdh-time-manual.js): Tag, freie Zeiten, Grobauswahl
    'time-manual': function () { if (window.pdhTimeManual) window.pdhTimeManual.open(); },
    // Formular der Seite mit seinem eigenen Knopf absenden (Kennung in arg): Rückfrage und Pflichtfelder gelten wie beim Klick
    'form-submit': function (arg) {
      var f = arg && document.getElementById(arg);
      if (!f || !f.requestSubmit) return;
      f.requestSubmit(f.querySelector('button[type="submit"]') || undefined);
    },
    // Designer (pdh-designer-insert.js): Befehl der Zeichenfläche, z. B. „save“ – der Designer hört auf pdh:design
    'design-cmd': function (arg) { document.dispatchEvent(new CustomEvent('pdh:design', { detail: { cmd: arg || '' } })); },
    'dash-standard': function () { confirmPost('/core/settings/defaults', { what: 'dashboard', action: 'set' }, T('Die jetzige Anordnung wird die Vorgabe der Firma. Wer seine Startseite schon angepasst hat, behält sie, bis er „Auf Vorgabe zurücksetzen“ drückt.'), T('Als Standard für alle gesetzt.')); },
    'leit-standard': function (arg) { if (arg) confirmPost('/leitstaende/' + encodeURIComponent(arg) + '/default', {}, T('Dieser Leitstand wird der Standard-Leitstand für alle.'), T('Als Standard für alle gesetzt.')); },
    // Merkliste der zuletzt geöffneten Seiten (pdh-history.js)
    'hist-back': function () { if (window.pdhHistory) window.pdhHistory.back(); },
    'hist-fwd': function () { if (window.pdhHistory) window.pdhHistory.forward(); },
    'toggle-narrow': function () {
      var on = !document.documentElement.classList.contains('rail-narrow');
      document.documentElement.classList.toggle('rail-narrow', on);
      try { localStorage.setItem('pdh_rail_narrow', on ? '1' : ''); } catch (e) {}
    },
    'fullscreen': function () {
      if (document.fullscreenElement) document.exitFullscreen();
      else if (document.documentElement.requestFullscreen) document.documentElement.requestFullscreen();
    },
    'fav': function (arg) { withGuard(function () { save('/account/ui-areas', { fav: arg }, true); }); }, // anheften oder lösen
    'areas-order': function () { openOrder(); },
    'dashboard-edit': function () { if (typeof window.pdhDashboardEdit === 'function') window.pdhDashboardEdit(); },
    // nur die Reihenfolge – eigene Favoriten gehen nicht an alle
    'areas-firm': function () { save('/admin/gestaltung/areas', { order: order() }, false, T('Als Firmenvorgabe gespeichert')); },
    'style': function (arg) { if (typeof window.lookSet === 'function') { window.lookSet('style', arg); window.lookSave(); } },
    'mode': function (arg) { if (typeof window.applyThemeMode === 'function') window.applyThemeMode(arg); },
    'palette': function () { if (typeof window.toggleMenu === 'function') window.toggleMenu('user-menu'); },
    'density': function (arg) { if (typeof window.lookSet === 'function') { window.lookSet('row', parseInt(arg, 10)); window.lookSave(); } }
  };
  // Formular-Eintrag im Band mit Rückfrage (z. B. „Server neu starten“): erst fragen, dann senden
  window.addEventListener('submit', function (e) {
    var f = e.target, q = f && f.dataset ? f.dataset.ribbonConfirm : '';
    if (!q || !f.classList.contains('ribbon-form')) return;
    if (window.pdhSubmitAsk) window.pdhSubmitAsk(e, q); else e.preventDefault(); // ohne Rückfrage nie senden
  }, true);
  function treeEdit(on) {
    document.documentElement.classList.toggle('tree-edit', on);
    $$('[data-ribbon-action="tree-edit"]').forEach(function (b) { b.setAttribute('aria-pressed', on ? 'true' : 'false'); });
    try { sessionStorage.setItem('pdh_tree_edit', on ? '1' : ''); } catch (e) {}
  }
  // nur auf Seiten mit dem Schalter (sonst gäbe es kein Zurück)
  function treeEditRestore() {
    var on = false;
    try { on = sessionStorage.getItem('pdh_tree_edit') === '1'; } catch (e) {}
    if (on && $('[data-ribbon-action="tree-edit"]')) treeEdit(true);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', treeEditRestore); else treeEditRestore();
  // Nur Symbole: auch eine graue Taste nennt beim Darüberfahren ihren Namen, nicht nur den Grund
  function nameGrey(e) {
    var b = e.target.closest && e.target.closest('.ribbon:not(.ribbon-text) .ribbon-item[aria-disabled="true"]');
    var sp = b && $('span', b), name = sp ? sp.textContent.trim() : '';
    if (name && b.title && b.title.indexOf(name) !== 0) b.title = name + ' – ' + b.title;
  }
  document.addEventListener('mouseover', nameGrey);
  document.addEventListener('focus', nameGrey, true); // Tastatur: Name auch bei Fokus
  window.pdhFrame.run = function (action, arg, el) { var f = ACTIONS[action]; if (f) f(arg, el); };

  // Formular-POST (Zeiterfassung, Firmenvorgaben): danach neu laden, Meldung über die Statusleiste
  var formPost = window.pdhFormPost; // pdh-app.js (auch ohne neuen Rahmen)
  // offene Bearbeitung (pdh-edit.js): vor jeder Aktion, die neu lädt, nachfragen
  function withGuard(fn) { if (window.pdhEdit) window.pdhEdit.guard(fn); else fn(); }
  // gemerkter Hinweis mit Zeitpunkt (pdh-app.js zeigt ihn nach dem Neuladen nur, solange er frisch ist)
  function noteAfterReload(msg) {
    if (typeof window.pdhRememberNote === 'function') { window.pdhRememberNote(msg); return; }
    try { sessionStorage.setItem('pdh_frame_note', JSON.stringify({ t: Date.now(), m: String(msg) })); } catch (e) {}
  }
  function failed(e) {
    var m = String(e && e.message || e), none = T('Nicht ausgeführt'); // denselben Satz nicht zweimal
    if (typeof window.setGlobalStatus === 'function') window.setGlobalStatus('error', m.indexOf(none) === 0 ? T('Fehler') : none, null, m);
  }
  // Zeit 1: Hinweis des Servers (X-PDH-Notice, z. B. „Die laufende Zeit … wurde beendet.“) statt der Erfolgsmeldung
  function timePost(url, fields, okMsg) {
    withGuard(function () {
      formPost(url, fields).then(function (r) {
        var n = r && r.headers && typeof window.pdhNoticeText === 'function' ? window.pdhNoticeText(r.headers.get('X-PDH-Notice')) : '';
        noteAfterReload(n || okMsg); location.reload();
      }).catch(failed);
    });
  }
  // afterEdit: nach dem Abbrechen einer Bearbeitung – neu laden oder, wenn die Seite
  // es vorgibt (data-edit-after, nur eigene Pfade), zur Ansicht wechseln
  function afterEdit() {
    var el = document.querySelector('[data-edit-after]');
    var to = el ? el.getAttribute('data-edit-after') : '';
    if (ownPath(to)) location.href = to; else location.reload();
  }
  // Rückfrage im PDH-Fenster (pdh-dialog.js); ohne das Fenster (Logiktests) fragt der Browser
  function ask(q) { return window.pdhConfirm ? window.pdhConfirm(q) : Promise.resolve(window.confirm(q)); }
  function confirmPost(url, fields, question, okMsg) {
    ask(question).then(function (ok) {
      if (ok) withGuard(function () { formPost(url, fields).then(function () { noteAfterReload(okMsg); location.reload(); }).catch(failed); });
    });
  }
  window.pdhFrame.timePost = timePost;
  window.pdhFrame.formPost = formPost; // Buchen ohne Neuladen (pdh-time-manual.js)

  // ── Vorgang im Menüband (0.82.98) ─────────────────────────────
  // splitRef: „<art>:<id>“ (Fertigstellen, Zeit am Vorgang) – null bei falscher Form
  function splitRef(arg) {
    var s = String(arg || ''), i = s.indexOf(':');
    if (i <= 0 || i === s.length - 1) return null;
    return [s.slice(0, i), s.slice(i + 1)];
  }
  // ownPath: nur Pfade dieses Servers (/…, nicht //… oder /\…)
  function ownPath(u) { return typeof u === 'string' && /^\/(?![\/\\])/.test(u); }
  // Löschen mit Nachfrage; danach zur Liste – dorthin, wohin der Server weiterleitet, sonst
  // zum Zurück-Verweis der Seite. Leitet der Server auf dieselbe Seite zurück, ging es schief.
  function recPost(url, question) {
    if (!ownPath(url)) return;
    ask(question || T('Vorgang endgültig löschen?')).then(function (ok) { if (ok) withGuard(function () {
      formPost(url, {}).then(function (r) {
        var dest = '', u = null;
        if (r && r.redirected) { try { u = new URL(r.url); } catch (e) { u = null; } }
        if (u && u.origin === location.origin) {
          // Fehler meldet der Server mit ?err= – sonst ist es die Liste, auch wenn man gerade
          // auf ihr steht (Löschen aus der aufgeklappten Zeile, 0.82.99)
          if (u.searchParams.get('err')) throw new Error(u.searchParams.get('err'));
          if (u.pathname === location.pathname && !$('tr[data-wa-row]')) throw new Error(T('Nicht gespeichert'));
          dest = u.pathname + u.search;
        }
        if (!dest) {
          var b = $('[data-ribbon-back]') || $('.wt-back');
          dest = b ? (b.getAttribute('data-ribbon-back') || b.getAttribute('href') || '') : '';
        }
        // ?msg=: der Server hat nicht gelöscht, sondern z. B. archiviert – dann seine Meldung statt „Gelöscht.“
        noteAfterReload((u && u.searchParams.get('msg')) || T('Gelöscht.'));
        location.href = ownPath(dest) ? dest : '/';
      }).catch(failed);
    }); });
  }
  // Element per Kennung zeigen (verstecktes Formular), hinscrollen, erstes Feld fokussieren
  function showEl(id) {
    var el = id ? document.getElementById(id) : null;
    if (!el) return;
    // Ziel in einem ausgeblendeten Reiter (M365, Schulungen wechseln ohne Neuladen): erst den Reiter öffnen
    var pane = el.closest ? el.closest('.rec-pane') : null;
    if (pane && pane.dataset && pane.dataset.pane && !pane.classList.contains('active') && typeof window.recTab === 'function') window.recTab(pane.dataset.pane);
    // Dialog (z. B. „Neues Dokument“, Paket 5b): modal öffnen statt nur einblenden
    if (el.tagName === 'DIALOG') { if (!el.open && typeof el.showModal === 'function') el.showModal(); return; }
    if (el.style.display === 'none') el.style.display = 'block';
    el.hidden = false;
    try { el.scrollIntoView({ block: 'center' }); } catch (e) {}
    var f = /^(INPUT|SELECT|TEXTAREA)$/.test(el.tagName) ? el : $('input:not([type="hidden"]),select,textarea', el);
    if (f && typeof f.focus === 'function') f.focus();
  }
  // Feld eines Reiters (data-rec-field): erst den Reiter öffnen, dann das Feld fokussieren
  function recFocus(name) {
    var el = $$('[data-rec-field]').filter(function (f) { return f.dataset.recField === name; })[0];
    if (!el) return;
    var pane = el.closest('.rec-pane');
    if (pane && pane.dataset.pane && typeof window.recTab === 'function') window.recTab(pane.dataset.pane);
    var box = el.closest('#md-edit'); // Wartung: das Formular ist zugeklappt
    if (box && !box.getClientRects().length && typeof window.mdToggleEdit === 'function') window.mdToggleEdit();
    var f = el.matches('input,select,textarea,button') ? el : $('input:not([type="hidden"]),select,textarea,button', el);
    try { (f || el).scrollIntoView({ block: 'center' }); } catch (e) {}
    if (f && typeof f.focus === 'function') f.focus();
  }
  // Tasten „rec-tab“ markieren den offenen Reiter (Ereignis pdh:rectab aus recTab)
  function recMark(tab) {
    $$('[data-ribbon-action="rec-tab"]').forEach(function (b) {
      var on = !!tab && b.dataset.ribbonArg === tab;
      b.classList.toggle('on', on);
      b.setAttribute('aria-pressed', on ? 'true' : 'false');
    });
  }
  // ribbonOff: Taste ausgrauen mit Grund (wie .Why aus ribbon.go) – bleibt fokussierbar
  function ribbonOff(b, why) {
    var sp = $('span', b);
    if (!b.pdhOn) b.pdhOn = { title: b.getAttribute('title'), label: b.getAttribute('aria-label') }; // für ribbonOn
    b.setAttribute('aria-disabled', 'true');
    b.classList.add('off');
    b.title = why;
    b.setAttribute('aria-label', (sp ? sp.textContent : '') + ' – ' + why);
  }
  // ribbonOn: nur Tasten, die ribbonOff ausgegraut hat – ein Grund vom Server (fehlendes Recht) bleibt
  function ribbonOn(b) {
    var o = b.pdhOn;
    if (!o) return;
    b.pdhOn = null;
    b.removeAttribute('aria-disabled');
    b.classList.remove('off');
    if (o.title === null) b.removeAttribute('title'); else b.setAttribute('title', o.title);
    if (o.label === null) b.removeAttribute('aria-label'); else b.setAttribute('aria-label', o.label);
  }
  // Beim Laden und nach jedem Nachladen (htmx, z. B. die Meilensteine): Reiter bzw. Feld, das es auf
  // dieser Seite nicht gibt, macht die Taste grau; ist es inzwischen da, gilt sie wieder.
  // Nur Reiter der Reiterleiste zählen (.rec-tab[data-tab] steht auch an Verweisen im Inhalt).
  function recCheck() {
    var tabs = $$('.rec-tabs > .rec-tab[data-tab]').map(function (t) { return t.dataset.tab; });
    var fields = $$('[data-rec-field]').map(function (f) { return f.dataset.recField; });
    $$('[data-ribbon-action="rec-tab"]').forEach(function (b) {
      if (tabs.indexOf(b.dataset.ribbonArg || '') < 0) ribbonOff(b, T('Diesen Reiter gibt es hier nicht.'));
      else ribbonOn(b);
    });
    $$('[data-ribbon-action="rec-focus"]').forEach(function (b) {
      if (fields.indexOf(b.dataset.ribbonArg || '') < 0) ribbonOff(b, T('Diese Funktion gibt es hier nicht.'));
      else ribbonOn(b);
    });
    $$('[data-ribbon-action="pins-default"],[data-ribbon-action="pins-clear"]').forEach(function (b) {
      if (!$('[data-pins]')) ribbonOff(b, T('Diese Funktion gibt es hier nicht.'));
      else ribbonOn(b);
    });
    var act = $('.rec-tabs > .rec-tab.active[data-tab]');
    recMark(act ? act.dataset.tab : '');
  }
  document.addEventListener('pdh:rectab', function (e) { recMark((e.detail && e.detail.tab) || ''); });
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', recCheck); else recCheck();
  document.addEventListener('htmx:afterSettle', recCheck);
  // ?focus=<Feld> (Knopf „Zuweisen“ in der Listenzeile, 0.82.332): nach dem Laden das Feld wie die Taste
  // „Diesen Vorgang zuweisen“ anspringen und den Parameter aus der Adresse nehmen.
  function recFocusParam() {
    try {
      var u = new URL(location.href), f = u.searchParams.get('focus');
      if (!f || !/^[a-z_-]{1,24}$/.test(f)) return;
      u.searchParams.delete('focus');
      history.replaceState(history.state, '', u.pathname + u.search + u.hash);
      recFocus(f);
    } catch (e) { /* nur Komfort */ }
  }
  window.addEventListener('load', function () { window.setTimeout(recFocusParam, 0); });
  // Die gemerkte Meldung (noteAfterReload) zeigt nach dem Neuladen pdh-app.js (für beide Rahmen).

  // Laufende Dauer an
  // „Zeit stoppen“ (Entwurf 11.9). Die Dauer zählt mit der Serverzeit der Uhr, nicht mit der Uhr des Geräts.
  (function () {
    var c = document.getElementById('pdh-clock');
    var off = c ? (parseInt(c.dataset.serverMs, 10) || Date.now()) - Date.now() : 0;
    var two = function (n) { return (n < 10 ? '0' : '') + n; };
    function upd() {
      document.querySelectorAll('[data-since]').forEach(function (b) {
        var s = Date.parse(b.dataset.since);
        if (isNaN(s)) return;
        var sec = Math.max(0, Math.floor((Date.now() + off - s) / 1000));
        var sp = b.querySelector('span');
        if (sp) sp.textContent = T('Zeit stoppen') + ' ' + Math.floor(sec / 3600) + ':' + two(Math.floor(sec / 60) % 60) + ':' + two(sec % 60);
      });
    }
    upd();
    setInterval(upd, 1000);
  })();

  // Als App installieren (Entwurf 11.11): der Browser bietet die Installation nur über HTTPS an.
  // Läuft das PDH schon als App (ohne Browserleisten), bleibt der Eintrag weg.
  var installEv = null;
  var standalone = window.matchMedia && window.matchMedia('(display-mode: standalone)').matches;
  window.addEventListener('beforeinstallprompt', function (e) { e.preventDefault(); installEv = e; });
  document.querySelectorAll('[data-app-install]').forEach(function (a) { a.hidden = standalone; });
  document.addEventListener('click', function (e) {
    var a = e.target.closest('[data-app-install]');
    if (!a) return;
    e.preventDefault();
    if (installEv) { installEv.prompt(); installEv = null; return; }
    // Safari hat kein Installationsangebot; das iPad meldet sich als Mac
    var ios = /iPhone|iPad|iPod/.test(navigator.userAgent) || (/Macintosh/.test(navigator.userAgent) && navigator.maxTouchPoints > 1);
    window.alert(ios ? T('Auf iPhone und iPad: das PDH in Safari öffnen, auf „Teilen“ tippen (je nach Version zuerst auf „…“), dann „Zum Home-Bildschirm“ und „Hinzufügen“ wählen. Das PDH startet danach wie eine App.') : T('Im Browser-Menü „App installieren“ wählen. Das geht nur über HTTPS mit gültigem Zertifikat.'));
  });

  // Aufklappmenüs im Menüband (Neu, Darstellung, Anpassen)
  function menuClose(except) {
    $$('.ribbon-dd').forEach(function (dd) {
      if (dd === except) return;
      var m = $('.ribbon-menu', dd), b = $('[data-ribbon-menu]', dd);
      if (m) m.hidden = true;
      if (b) b.setAttribute('aria-expanded', 'false');
    });
  }
  function menuToggle(btn) {
    var dd = btn.closest('.ribbon-dd'), m = $('.ribbon-menu', dd), open = m.hidden;
    if (open && dd.hasAttribute('data-opened')) openedRender(dd);
    if (open && dd.hasAttribute('data-history') && window.pdhHistory) window.pdhHistory.renderMenu(dd);
    menuClose(dd);
    m.hidden = !open;
    btn.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (open) { // fest positioniert: das Band scrollt waagerecht und würde das Menü abschneiden
      // Größe der Oberfläche (zoom am body): Bildschirmmaße in CSS-Pixel umrechnen
      var z = typeof window.pdhZoom === 'function' ? window.pdhZoom() : 1;
      var r = btn.getBoundingClientRect(), w = m.offsetWidth;
      m.style.top = Math.round((r.bottom + 2) / z) + 'px';
      m.style.left = Math.round(Math.max(8, Math.min(r.left / z, window.innerWidth / z - w - 8))) + 'px';
    }
    if (open) { var first = $('.ribbon-item', m); if (first) first.focus(); }
  }

  // ── Geöffnete Vorgänge (Dropdown „Geöffnet“ im Band Start, Entwurf 11.8 Nr. 1) ──
  // Gemerkt im Browser je Person (PDH_BOOT.userKey), höchstens 10, neueste zuerst.
  var OPENED_MAX = 10;
  var OPENED_KINDS = [
    { re: /^\/faults\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'fault' },
    { re: /^\/tickets\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'ticket' },
    { re: /^\/tasks\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'task' },
    { re: /^\/maintenance\/tasks\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'maintenance_task' },
    { re: /^\/setup\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'setup' },
    { re: /^\/projects\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'project' },
    { re: /^\/kvp\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, kind: 'kvp' }
  ];
  function openedKey() { var k = (window.PDH_BOOT || {}).userKey; return k ? 'pdh_opened_' + k : ''; }
  function openedLoad() {
    var k = openedKey(); if (!k) return [];
    try { var v = JSON.parse(localStorage.getItem(k) || '[]'); return Array.isArray(v) ? v : []; } catch (e) { return []; }
  }
  function openedStore(list) { var k = openedKey(); if (k) try { localStorage.setItem(k, JSON.stringify(list.slice(0, OPENED_MAX))); } catch (e) {} }
  // Symbol und Bezeichnung je Art kommen aus dem Register (PDH_BOOT.kinds, record_symbols.go) – kein Ton (F6)
  function openedKindInfo(kind) {
    var k = ((window.PDH_BOOT || {}).kinds || {})[kind && kind.kind] || {};
    return { icon: k.icon || 'ti-file', label: k.label || '' };
  }
  function openedKind(path) { for (var i = 0; i < OPENED_KINDS.length; i++) if (OPENED_KINDS[i].re.test(path)) return OPENED_KINDS[i]; return null; }
  (function openedRemember() {
    var path = location.pathname, kind = openedKind(path);
    if (!kind || !openedKey()) return;
    // Titel aus dem Inhalt, nicht aus der Kopfzeile (.ft-title zeigt den Seitentitel)
    var h1 = document.querySelector('.wt-main .wt-dtitle') || // Baum und Detail: Überschrift ist h2
      document.querySelector('main h1, .content h1') || document.querySelector('h1:not(.ft-title)');
    var title = ((h1 && h1.textContent) || document.title || '').replace(/\s+/g, ' ').trim().slice(0, 120);
    var list = openedLoad().filter(function (x) { return x && x.h !== path; });
    list.unshift({ h: path, t: title || T(openedKindInfo(kind).label), at: Date.now() });
    openedStore(list);
  })();
  function openedRender(dd) {
    var m = $('.ribbon-menu', dd); if (!m) return;
    // Nur Einträge, deren Pfad ein Vorgang ist – nie fremde Adressen oder javascript:
    var list = openedLoad().filter(function (x) { return x && typeof x.h === 'string' && openedKind(x.h); });
    m.textContent = '';
    if (!list.length) {
      var none = document.createElement('div'); none.className = 'ribbon-item'; none.setAttribute('aria-disabled', 'true');
      none.innerHTML = '<i class="ti ti-info-circle"></i>'; none.appendChild(document.createTextNode(T('Noch nichts geöffnet')));
      m.appendChild(none); return;
    }
    list.forEach(function (x) {
      var kind = openedKindInfo(openedKind(x.h));
      var row = document.createElement('div'); row.className = 'opened-row';
      var a = document.createElement('a'); a.className = 'ribbon-item'; a.href = x.h; a.setAttribute('role', 'menuitem');
      a.title = T(kind.label) + ': ' + String(x.t || '');
      var i = document.createElement('i'); i.className = 'ti ' + kind.icon; a.appendChild(i);
      var s = document.createElement('span'); s.textContent = String(x.t || ''); a.appendChild(s);
      var c = document.createElement('button'); c.type = 'button'; c.className = 'opened-close'; c.dataset.openedClose = x.h; c.setAttribute('role', 'menuitem');
      c.setAttribute('aria-label', T('Schließen') + ': ' + x.t); c.title = T('Schließen'); c.innerHTML = '<i class="ti ti-x"></i>';
      row.appendChild(a); row.appendChild(c); m.appendChild(row);
    });
    var all = document.createElement('button'); all.type = 'button'; all.className = 'ribbon-item'; all.dataset.openedClear = '1'; all.setAttribute('role', 'menuitem');
    all.innerHTML = '<i class="ti ti-x"></i>'; all.appendChild(document.createTextNode(T('Alle schließen'))); m.appendChild(all);
  }

  // ── Suche: Befehlszeile Strg+K und Suchfeld im Menüband ─────────
  // searchCtl (0.82.98): gemeinsame Suchlogik für ein Eingabefeld und seine Trefferliste –
  // Treffer von /api/palette, Pfeile, Enter = markierter (sonst erster) Treffer, Esc, offene
  // Bearbeitung (pdhEdit.guard), „#create:“ öffnet den Neu-anlegen-Assistenten. o.id: Anfang
  // der Kennungen der Treffer; o.close: Liste bzw. Befehlszeile schließen; o.show: Liste zeigen.
  // palSeq macht ausstehende Antworten ungültig; palLoading: neue Treffer kommen noch
  // (dann gibt es nichts zu wählen – Enter öffnet nie einen Treffer der vorigen Suche).
  function searchCtl(inp, ul, o) {
    var palTimer = 0, palItems = [], palSel = 0, palSeq = 0, palLoading = false;
    function reset() { clearTimeout(palTimer); palSeq++; palItems = []; palSel = 0; palLoading = false; }
    function palClose() { reset(); o.close(); }
    function palRender() {
      ul.innerHTML = '';
      if (palLoading) { inp.removeAttribute('aria-activedescendant'); return; }
      if (!palItems.length) {
        var e = document.createElement('li'); e.className = 'fp-empty'; e.textContent = T('Keine Treffer'); ul.appendChild(e);
        inp.removeAttribute('aria-activedescendant');
        return;
      }
      palItems.forEach(function (it, i) {
        var li = document.createElement('li');
        li.id = o.id + i; li.setAttribute('role', 'option');
        li.className = 'fp-item fp-' + it.kind + (it.locked ? ' infra-locked' : '') + (i === palSel ? ' on' : '');
        li.setAttribute('aria-selected', i === palSel ? 'true' : 'false');
        if (it.locked) li.setAttribute('aria-label', T('%s – im Bau, kein Zugang').replace('%s', it.label));
        var l = document.createElement('span'); l.className = 'fp-label'; l.textContent = it.label; li.appendChild(l);
        // Anlage im Bau: Schild; gesperrt (Nicht-Mitglied) ausgegraut, der Verweis führt zur Hinweisseite
        if (it.badge) { var b = document.createElement('span'); b.className = 'im-bau-badge' + (it.locked ? '' : ' im-bau-member'); b.textContent = it.badge; li.appendChild(b); }
        if (it.hint) { var h = document.createElement('span'); h.className = 'fp-hint'; h.textContent = it.hint; li.appendChild(h); }
        li.addEventListener('mousedown', function (ev) { ev.preventDefault(); palGo(i); });
        ul.appendChild(li);
      });
      inp.setAttribute('aria-activedescendant', o.id + palSel);
      var cur = document.getElementById(o.id + palSel);
      if (cur && cur.scrollIntoView) cur.scrollIntoView({ block: 'nearest' });
    }
    function palQuery(q) {
      var seq = ++palSeq;
      fetch('/api/palette?q=' + encodeURIComponent(q), { credentials: 'same-origin', pdhQuiet: true })
        .then(function (r) { return r.ok ? r.json() : { items: [] }; })
        .then(function (j) { if (seq !== palSeq) return; palLoading = false; palItems = (j && Array.isArray(j.items)) ? j.items : []; palSel = 0; palRender(); })
        .catch(function () { if (seq !== palSeq) return; palLoading = false; palItems = []; palRender(); });
    }
    function palGo(i) {
      var it = palItems[i];
      if (!it || typeof it.href !== 'string') return;
      palClose();
      if (it.href.indexOf('#create:') === 0) {
        if (typeof window.pdhCreate === 'function') window.pdhCreate(it.href.slice(8));
        return;
      }
      var go = function () { location.href = it.href; };
      if (window.pdhEdit) window.pdhEdit.guard(go); else go(); // offene Bearbeitung: erst nachfragen
    }
    function palKey(e) {
      // Esc nicht weiterreichen: ein offener Assistent dahinter (Fertigstellen) bliebe sonst nicht offen
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); palClose(); return; }
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        if (!palItems.length) return;
        palSel = (palSel + (e.key === 'ArrowDown' ? 1 : palItems.length - 1)) % palItems.length;
        palRender();
        return;
      }
      if (e.key === 'Enter') { e.preventDefault(); palGo(palSel); }
    }
    inp.addEventListener('input', function () {
      palItems = []; palSel = 0; palSeq++; palLoading = true; palRender();
      if (o.show) o.show();
      clearTimeout(palTimer); palTimer = setTimeout(function () { palQuery(inp.value); }, 200);
    });
    inp.addEventListener('keydown', palKey);
    // search: sofort suchen (Befehlszeile beim Öffnen, Suchfeld mit Strg+K oder Pfeil nach unten)
    return { reset: reset, search: function (q) { reset(); palLoading = true; palRender(); if (o.show) o.show(); palQuery(q); } };
  }

  // Befehlszeile Strg+K (Fenster in der Mitte) – ohne sichtbares Suchfeld im Menüband
  var pal = null, palCtl = null, palReturn = null;
  function palClose() {
    if (palCtl) palCtl.reset();
    palCtl = null;
    // Fokus nur zurückgeben, wenn er noch in der Befehlszeile steht (nicht, wenn jemand
    // daneben in ein Feld der Seite geklickt hat)
    var a = document.activeElement, back = !a || a === document.body || (pal && pal.contains(a));
    if (pal) { pal.remove(); pal = null; }
    if (back && palReturn && document.contains(palReturn) && typeof palReturn.focus === 'function') palReturn.focus();
    palReturn = null;
  }
  function palOpen(initial) {
    if (pal) { $('.fp-input', pal).focus(); return; }
    palReturn = document.activeElement;
    pal = document.createElement('div');
    pal.className = 'frame-palette';
    pal.setAttribute('role', 'dialog');
    pal.setAttribute('aria-modal', 'true');
    pal.setAttribute('aria-label', T('Was möchtest du tun?'));
    pal.innerHTML = '<input type="search" class="fp-input" autocomplete="off" role="combobox" aria-expanded="true" aria-controls="fp-list"><ul id="fp-list" class="fp-list" role="listbox"></ul>';
    document.body.appendChild(pal);
    var inp = $('.fp-input', pal);
    inp.placeholder = T('Was möchtest du tun?');
    inp.setAttribute('aria-label', T('Was möchtest du tun?'));
    palCtl = searchCtl(inp, $('.fp-list', pal), { id: 'fp-o', close: palClose });
    inp.focus();
    inp.value = initial || '';
    palCtl.search(inp.value);
  }
  window.pdhFrame.palette = function (q) { palOpen(typeof q === 'string' ? q : ''); };

  // Suchfeld rechts in der Reiterzeile des Menübands (0.82.98, Entwurf 6.3). Die Liste steht
  // fest unter dem Feld (das Band scrollt waagerecht). Am Handy zeigt das Band nur die Lupe;
  // sie klappt das Feld über die ganze Reiterzeile auf.
  var rsBox = $('.ribbon-search'), rsInp = rsBox && $('[data-frame-search]', rsBox), rsList = document.getElementById('rs-list');
  var rsToggle = rsBox && $('[data-frame-search-toggle]', rsBox), rsCtl = null;
  function shown(el) { return !!(el && el.getClientRects().length); }
  function rsPlace() {
    if (!rsInp || !rsList) return;
    var z = typeof window.pdhZoom === 'function' ? window.pdhZoom() : 1;
    var r = rsInp.getBoundingClientRect(), vw = window.innerWidth / z;
    var w = Math.min(Math.max(r.width / z, 280), vw - 16);
    rsList.style.width = Math.round(w) + 'px';
    rsList.style.top = Math.round((r.bottom + 2) / z) + 'px';
    rsList.style.left = Math.round(Math.max(8, Math.min(r.right / z - w, vw - w - 8))) + 'px';
  }
  function rsShow() {
    if (!rsList) return;
    rsList.hidden = false;
    rsInp.setAttribute('aria-expanded', 'true');
    rsPlace();
  }
  function rsHide() {
    if (!rsList) return;
    rsList.hidden = true;
    rsInp.setAttribute('aria-expanded', 'false');
    rsInp.removeAttribute('aria-activedescendant');
  }
  function rsCollapse() { // Handy: aufgeklapptes Feld wieder zur Lupe
    if (!rsBox || !rsBox.classList.contains('open')) return;
    rsBox.classList.remove('open');
    if (rsToggle) rsToggle.setAttribute('aria-expanded', 'false');
  }
  if (rsInp && rsList) {
    // vor searchCtl angemeldet: läuft vor dessen Tasten
    rsInp.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && rsList.hidden) { rsCollapse(); if (shown(rsToggle)) rsToggle.focus(); return; }
      if (e.key === 'ArrowDown' && rsList.hidden) { e.preventDefault(); rsCtl.search(rsInp.value); return; }
      if (e.key === 'Tab') { rsCtl.reset(); rsHide(); }
    });
    rsCtl = searchCtl(rsInp, rsList, { id: 'rs-o', close: rsHide, show: rsShow });
    rsInp.addEventListener('blur', function () {
      setTimeout(function () {
        if (document.activeElement === rsInp) return;
        rsCtl.reset(); rsHide();
        if (!rsInp.value) rsCollapse();
      }, 0);
    });
    // aufgeklappt (Handy): die Lupe nimmt dem Feld den Fokus nicht – ihr Klick klappt es zu
    if (rsToggle) rsToggle.addEventListener('mousedown', function (e) { if (rsBox.classList.contains('open')) e.preventDefault(); });
    window.addEventListener('resize', function () { if (!rsList.hidden) rsPlace(); });
  }
  // searchFocus: sichtbares Suchfeld fokussieren (Strg+K, „Suchen“ im Band Start); false,
  // wenn es keins gibt (eingebettet, Seite ohne Menüband) – dann öffnet die Befehlszeile.
  function searchFocus() {
    if (!rsInp || !shown(rsBox)) return false;
    if (!shown(rsInp)) { rsBox.classList.add('open'); if (rsToggle) rsToggle.setAttribute('aria-expanded', 'true'); }
    if (!shown(rsInp)) { rsCollapse(); return false; }
    rsInp.focus();
    rsInp.select();
    if (rsInp.value) rsCtl.search(rsInp.value);
    return true;
  }
  function searchOpen() { if (pal || !searchFocus()) palOpen(); }
  window.pdhFrame.search = searchOpen;

  // ── Statusleiste ───────────────────────────────────────────────
  // Meldungen von setGlobalStatus merken (letzte 20, nur diese Sitzung); Tippen auf die
  // Leiste zeigt sie. Update-Stand kommt aus pdh-maint-band.js (Ereignis pdh:maint).
  var LOG_KEY = 'pdh_frame_log';
  function logRead() {
    try { var l = JSON.parse(sessionStorage.getItem(LOG_KEY) || '[]'); return Array.isArray(l) ? l : []; } catch (e) { return []; }
  }
  // logWorthy: nur Meldungen mit Aussage – nicht „Bereit“/„Fertig“ nach jedem Abruf und
  // nicht „Ausgewaehlt: …“ bei jedem Listenklick (sonst verdrängen sie die Fehler).
  function logWorthy(state, msg, err) {
    if (state === 'busy') return false;
    if (state === 'error' || state === 'warn') return true;
    var m = String(msg || ''), e = String(err || '');
    var noErr = !e || e === 'Keine Fehler' || e === T('Keine Fehler');
    if (m === 'Bereit' || m === 'Fertig' || m === T('Bereit') || m === T('Fertig')) return !noErr;
    if (m.indexOf('Ausgewaehlt:') === 0) return false;
    return !!m || !noErr;
  }
  function logAdd(state, msg, err) {
    try {
      if (!logWorthy(state, msg, err)) return;
      var l = logRead();
      l.unshift({ t: new Date().toLocaleTimeString(), s: state || '', m: String(msg || ''), e: String(err || '') });
      sessionStorage.setItem(LOG_KEY, JSON.stringify(l.slice(0, 20)));
    } catch (e) {}
  }
  if (typeof window.setGlobalStatus === 'function') {
    var origStatus = window.setGlobalStatus;
    window.setGlobalStatus = function (state, message, progress, errorText) {
      logAdd(state, message, errorText);
      var r = origStatus.apply(this, arguments);
      statusTitles();
      return r;
    };
  }
  // statusTitles: gekürzte Texte der Statusleiste ganz im Tooltip
  function statusTitles() {
    ['#footer-status-text', '#footer-status-error'].forEach(function (s) { var el = $(s); if (el) el.title = el.textContent; });
  }
  statusTitles();
  function logToggle(open) {
    var box = $('#frame-log'), foot = $('#global-status-footer');
    if (!box || !foot) return;
    if (open) {
      var ol = $('ol', box);
      ol.innerHTML = '';
      var l = logRead();
      if (!l.length) { var e = document.createElement('li'); e.textContent = T('Keine Meldungen'); ol.appendChild(e); }
      l.forEach(function (x) {
        var li = document.createElement('li');
        li.className = 'fl-' + x.s;
        li.textContent = x.t + ' · ' + x.m + (x.e && x.e !== x.m ? ' – ' + x.e : '');
        ol.appendChild(li);
      });
    }
    box.hidden = !open;
    foot.setAttribute('aria-expanded', open ? 'true' : 'false');
  }
  var mirrorText = ($('#frame-warn') || {}).textContent || '';
  document.addEventListener('pdh:maint', function (e) {
    var v = e.detail || {}, warn = $('#frame-warn');
    if (!warn) return;
    var parts = [];
    if (v.locked || v.active && !v.countdown_until) parts.push(T('Update läuft – PDH ist gleich kurz weg'));
    else if (v.countdown_until) {
      var min = Math.max(0, Math.ceil((Date.parse(v.countdown_until) - Date.now()) / 60000));
      parts.push(T('Automatische Wartung in %s min').replace('%s', String(min)) + (v.to_version ? ' (' + v.to_version + ')' : ''));
    }
    if (mirrorText) parts.push(mirrorText);
    if (v.cfd_warn) parts.push(String(v.cfd_warn)); // fertiger Text vom Server (Tunnel gestört), nur als Text
    warn.textContent = parts.join(' · ');
    warn.title = warn.textContent; // gekürzt am schmalen Bildschirm – ganz im Tooltip
    warn.hidden = !parts.length;
  });

  // ── Bänder schieben (0.82.106) ─────────────────────────────────
  // Reicht der Platz neben dem Suchfeld nicht, schieben sich die Bänder in ihrem eigenen Bereich:
  // Rad, Wischen, Tab- und Pfeiltasten. Der Rand läuft aus, solange es dort weitergeht.
  function tabsEdges(box) {
    box.classList.toggle('more-l', box.scrollLeft > 1);
    box.classList.toggle('more-r', box.scrollLeft < box.scrollWidth - box.clientWidth - 1);
  }
  // tabsShow: das Band ganz ins Bild holen, mit seinen Nachbarn links und rechts
  function tabsShow(box, tab) {
    var edge = 48; // Auslauf (32 px) bzw. „…“ am Handy (44 px) in frame.css
    if (tab) {
      var x = tab.offsetLeft - box.offsetLeft, w = tab.offsetWidth;
      if (w > box.clientWidth) box.scrollLeft = x;
      else if (x - edge < box.scrollLeft || x + w + edge > box.scrollLeft + box.clientWidth) box.scrollLeft = x - (box.clientWidth - w) / 2;
    }
    tabsEdges(box);
  }
  function tabsWheel(box, e) {
    if (e.ctrlKey || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
    var from = box.scrollLeft;
    box.scrollLeft = from + e.deltaY * (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? box.clientWidth : 1);
    if (box.scrollLeft !== from) e.preventDefault();
  }
  function tabsKey(box, e) {
    if (e.ctrlKey || e.altKey || e.metaKey || e.shiftKey) return;
    var all = [].slice.call(box.querySelectorAll('.ribbon-tab')).filter(function (t) { return t.getClientRects().length; });
    var i = all.indexOf(e.target.closest('.ribbon-tab')), n = all.length;
    var to = { ArrowRight: (i + 1) % n, ArrowLeft: (i + n - 1) % n, Home: 0, End: n - 1 }[e.key];
    if (i < 0 || to === undefined) return;
    e.preventDefault();
    all[to].focus();
    tabsShow(box, all[to]); // ein teilweise verdecktes Band lässt der Browser stehen
  }
  var tabsBox = $('.ribbon-tabs');
  function tabsSelected() { if (tabsBox) tabsShow(tabsBox, $('.ribbon-tab[aria-selected="true"]', tabsBox)); }
  if (tabsBox) {
    tabsBox.addEventListener('scroll', function () { tabsEdges(tabsBox); }, { passive: true });
    tabsBox.addEventListener('wheel', function (e) { tabsWheel(tabsBox, e); }, { passive: false });
    tabsBox.addEventListener('keydown', function (e) { tabsKey(tabsBox, e); });
    // mit der Tab-Taste erreicht: ebenfalls ganz zeigen
    tabsBox.addEventListener('keyup', function (e) { if (e.key === 'Tab' && e.target.closest('.ribbon-tab')) tabsShow(tabsBox, e.target); });
    tabsSelected();
    // andere Breite: Fenster, Größe, rechte Leiste, nachgeladene Schrift, Menüband am Handy aufgeklappt
    if (typeof ResizeObserver === 'function') {
      var tabsWatch = new ResizeObserver(tabsSelected);
      tabsWatch.observe(tabsBox);
      $$('.ribbon-tab', tabsBox).forEach(function (t) { tabsWatch.observe(t); });
    }
  }

  // Auch die Funktionen unter dem Band schieben sich, wenn sie nicht ganz passen (0.82.128):
  // Rad, Wischen, Tab-Taste; der Rand läuft aus, solange es dort weitergeht.
  $$('.ribbon-panel').forEach(function (p) {
    var edges = function () { tabsEdges(p); };
    p.addEventListener('scroll', edges, { passive: true });
    p.addEventListener('wheel', function (e) { if (!e.target.closest || !e.target.closest('.ribbon-menu')) tabsWheel(p, e); }, { passive: false });
    if (typeof ResizeObserver === 'function') new ResizeObserver(edges).observe(p);
    if (typeof MutationObserver === 'function') new MutationObserver(edges).observe(p, { childList: true, subtree: true });
    edges();
  });

  function ribbonSelect(key) {
    $$('[data-ribbon-tab]').forEach(function (t) { t.setAttribute('aria-selected', t.dataset.ribbonTab === key ? 'true' : 'false'); });
    $$('[data-ribbon-panel]').forEach(function (p) { p.hidden = p.dataset.ribbonPanel !== key; });
    tabsSelected();
  }

  document.addEventListener('click', function (e) {
    var t = e.target;
    if (t.closest('#global-status-footer')) { logToggle($('#frame-log').hidden); return; }
    if (!t.closest('#frame-log')) logToggle(false);
    if (t.closest('[data-palette-open]')) { palOpen(); return; }
    if (pal && !t.closest('.frame-palette')) palClose();
    if (t.closest('[data-rail-more]')) { railToggle(!$('.rail').classList.contains('open')); return; }
    if (!t.closest('.rail')) railToggle(false);
    var oc = t.closest('[data-opened-close]');
    if (oc) { // einen geöffneten Vorgang aus der Liste nehmen; das Menü bleibt offen
      var h = oc.dataset.openedClose, odd = oc.closest('.ribbon-dd');
      var idx = $$('[data-opened-close]', odd).indexOf(oc);
      openedStore(openedLoad().filter(function (x) { return x && x.h !== h; }));
      openedRender(odd);
      var rest = $$('[data-opened-close]', odd); // Fokus zum nächsten Eintrag (Tastatur)
      // nächster Eintrag, sonst „Alle schließen“; ist die Liste leer, der Knopf „Geöffnet“
      // (der Platzhalter „Noch nichts geöffnet“ ist nicht fokussierbar)
      var next = rest[Math.min(idx, rest.length - 1)] || $('[data-opened-clear]', odd) || $('[data-ribbon-menu]', odd);
      if (next) next.focus();
      return;
    }
    if (t.closest('[data-opened-clear]')) {
      var cdd = t.closest('.ribbon-dd'); openedStore([]); openedRender(cdd);
      var b0 = $('[data-ribbon-menu]', cdd); if (b0) b0.focus();
      return;
    }
    // Abmelden: die Liste der Person im Browser leeren (gemeinsam genutzte Rechner)
    if (t.closest('a[href="/logout"]')) openedStore([]);
    // ausgegraut mit Grund (aria-disabled): nichts ausführen, keinem Verweis folgen
    var off = t.closest('.ribbon [aria-disabled="true"], .fbar [aria-disabled="true"], .ribbon-menu [aria-disabled="true"], .wt-rb [aria-disabled="true"]');
    if (off) { e.preventDefault(); if (!off.closest('.ribbon-menu')) menuClose(null);
      // Handy: Beschriftung ist ausgeblendet - der Grund erscheint in der Statusleiste; ebenso im
      // Baustein „Schnellstart“ des Rastermodus (Antippen nennt den Grund, kein Darüberfahren)
      var why = off.getAttribute('data-why-idle') || (off.getAttribute('title') || '').trim();
      if (why && off.closest('.fbar, .wt-rb') && typeof window.setGlobalStatus === 'function') window.setGlobalStatus('warn', why);
      return; }
    if (t.closest('[data-frame-search-toggle]')) { // Handy: die Lupe klappt das Suchfeld auf bzw. zu
      if (rsBox && rsBox.classList.contains('open')) { rsCtl.reset(); rsHide(); rsCollapse(); }
      else searchFocus();
      return;
    }
    var mb = t.closest('[data-ribbon-menu]');
    if (mb) { menuToggle(mb); return; }
    if (!t.closest('.ribbon-menu')) menuClose(null);
    var tab = t.closest('[data-ribbon-tab]');
    if (tab) { ribbonSelect(tab.dataset.ribbonTab); return; }
    var more = t.closest('[data-ribbon-more]');
    if (more) {
      var rb = $('.ribbon'), open = !rb.classList.contains('open');
      rb.classList.toggle('open', open);
      more.setAttribute('aria-expanded', open ? 'true' : 'false');
      return;
    }
    var act = t.closest('[data-ribbon-action]');
    if (act && !act.disabled && act.getAttribute('aria-disabled') !== 'true') { menuClose(null); window.pdhFrame.run(act.dataset.ribbonAction, act.dataset.ribbonArg || '', act); }
  });
  document.addEventListener('keydown', function (e) {
    if ((e.ctrlKey || e.metaKey) && !e.altKey && (e.key === 'k' || e.key === 'K')) { e.preventDefault(); searchOpen(); return; }
    if (e.key === 'Escape') { railToggle(false); logToggle(false); menuClose(null); }
    if ((e.key === 'Enter' || e.key === ' ') && e.target.id === 'global-status-footer') { e.preventDefault(); logToggle($('#frame-log').hidden); }
    // Suchzeile: Tab geht vorbei; Enter, Leertaste oder ein Buchstabe öffnet die Befehlszeile
    var altGr = e.getModifierState && e.getModifierState('AltGraph'); // @, € usw. auf deutscher Tastatur
    if (e.target.matches && e.target.matches('[data-palette-open]') && (altGr || (!e.ctrlKey && !e.metaKey && !e.altKey)) &&
        (e.key === 'Enter' || e.key === ' ' || e.key.length === 1)) {
      e.preventDefault();
      palOpen(e.key.length === 1 && e.key !== ' ' ? e.key : '');
    }
  });
})();

// Baumblätter mit data-wt-direct (Person, Teil, Messmittel, Prüfplan): der Klick öffnet immer die
// Seite des Datensatzes. Vor pdh-tree.js (Erfassungsphase am Dokument), das sonst die Zeile der
// Liste aufklappt; der Verweis selbst wirkt wie gewohnt (auch Strg-Klick und mittlere Taste).
(function () {
  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('[data-wt-direct] a[href]');
    if (a) e.stopPropagation();
  }, true);
  document.addEventListener('keydown', function (e) {
    if (e.altKey || e.ctrlKey || e.metaKey || (e.key !== 'Enter' && e.key !== ' ')) return;
    var li = e.target.closest && e.target.closest('[data-wt-direct]');
    var a = li && li.querySelector('a[href]');
    if (!a) return;
    e.preventDefault();
    e.stopPropagation();
    a.click();
  }, true);
})();

const API = '';

const THEME_MODES = ['system','light','dark'];
function resolveTheme(mode) {
  if(mode === 'light' || mode === 'dark') return mode;
  return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}
function themeMeta(mode) {
  if(mode === 'light') return {label:'Hell', icon:'ti ti-sun'};
  if(mode === 'dark') return {label:'Dunkel', icon:'ti ti-moon'};
  return {label:'System', icon:'ti ti-device-desktop'};
}
function applyThemeMode(mode) {
  const selected = THEME_MODES.includes(mode) ? mode : 'system';
  localStorage.setItem('pdh_theme', selected);
  document.documentElement.dataset.themeMode = selected;
  document.documentElement.dataset.theme = resolveTheme(selected);
  const meta = themeMeta(selected);
  const icon = document.getElementById('theme-toggle-icon');
  const label = document.getElementById('theme-toggle-label');
  const btn = document.getElementById('theme-toggle');
  if(icon) icon.className = meta.icon;
  if(label) label.textContent = meta.label;
  if(btn) btn.title = 'Hell/Dunkel: ' + meta.label + ' – klicken zum Wechseln';
}
// Darstellung (Farbschema, Schrift, Groesse, Zeilenhoehe): sofort sichtbar, mit
// „Speichern“ am Konto abgelegt. Leer/0 = Firmenstandard.
const lookDraft = Object.assign({}, window.PDH_LOOK_SAVED);
lookDraft.mark = window.PDH_MARK_SAVED || null; // Hervorhebung der Taste „Speichern“; null = Firmenvorgabe
function lookChanged() {
  return ['palette','font','style','scale','row'].some(k => (lookDraft[k] || '') !== (window.PDH_LOOK_SAVED[k] || ''))
    || JSON.stringify(lookDraft.mark) !== JSON.stringify(window.PDH_MARK_SAVED || null);
}
function lookMarkShow() {
  if(!window.PDH_MARK_DEFAULT) return;
  const m = lookDraft.mark || window.PDH_MARK_DEFAULT;
  if(window.pdhSave && window.pdhSave.mark) window.pdhSave.mark(m);
  document.querySelectorAll('[data-mark]').forEach(e => {
    const v = m[e.dataset.mark];
    if(e.type === 'checkbox') e.checked = !!v;
    else e.value = String(v).charAt(0) === '#' ? 'own' : v;
  });
  document.querySelectorAll('[data-mark-own]').forEach(e => {
    const v = String(m[e.dataset.markOwn]), own = v.charAt(0) === '#';
    e.hidden = !own; if(own) e.value = v;
  });
}
function lookMark(k, v) { lookDraft.mark = Object.assign({}, lookDraft.mark || window.PDH_MARK_DEFAULT); lookDraft.mark[k] = v; lookApply(); }
// „Eigene Farbe“: mit der sichtbaren Warnfarbe als Start wäre kein fester Wert bekannt – das Farbfeld liefert ihn
function lookMarkColor(k, v) {
  if(v !== 'own') { lookMark(k, v); return; }
  const inp = document.querySelector('[data-mark-own="' + k + '"]');
  if(inp) { lookMark(k, inp.value); if(inp.showPicker) { try { inp.showPicker(); } catch(e) { /* ohne Klick */ } } }
}
function lookMarkFirm() { lookDraft.mark = null; lookApply(); }
const PDH_FONTS = PDH_BOOT.fonts || {};
function lookEffective(k) { return lookDraft[k] || window.PDH_LOOK_DEFAULT[k]; }
function lookApply() {
  const root = document.documentElement;
  const pal = window.PDH_LOOK_ALLOW && window.PDH_PALETTES.indexOf(lookDraft.palette) >= 0 ? lookDraft.palette : window.PDH_LOOK_DEFAULT.palette;
  root.dataset.palette = pal;
  const font = PDH_FONTS[window.PDH_LOOK_ALLOW && lookDraft.font ? lookDraft.font : window.PDH_LOOK_DEFAULT.font];
  if(font) {
    root.style.setProperty('--font', font[0]);
    let link = document.getElementById('pdh-font');
    if(font[1]) {
      if(!link) { link = document.createElement('link'); link.rel = 'stylesheet'; link.id = 'pdh-font'; document.head.appendChild(link); }
      if(link.href !== font[1]) link.href = font[1];
    }
  }
  const scale = lookEffective('scale');
  root.style.setProperty('--ui-scale', (scale / 100).toFixed(2));
  const pct = document.getElementById('look-pct'); if(pct) pct.textContent = scale + ' %';
  const row = lookEffective('row');
  root.style.setProperty('--row-scale', (row / 100).toFixed(2));
  const rp = document.getElementById('look-row'); if(rp) rp.textContent = row + ' %';
  lookFit();
  if(window.pdhTopbarFitSoon) pdhTopbarFitSoon();
  root.dataset.style = window.PDH_LOOK_ALLOW && lookDraft.style ? lookDraft.style : window.PDH_LOOK_DEFAULT.style;
  document.querySelectorAll('[data-style-pick]').forEach(b => { const on = b.dataset.stylePick === root.dataset.style; b.classList.toggle('on', on); b.setAttribute('aria-pressed', on); });
  const sel = document.getElementById('look-font'); if(sel) sel.value = lookDraft.font || '';
  document.querySelectorAll('[data-palette-pick]').forEach(b => b.classList.toggle('on', b.dataset.palettePick === (lookDraft.palette || '')));
  lookMarkShow();
  const dirty = lookChanged();
  const save = document.getElementById('look-save'); if(save) save.disabled = !dirty;
  const msg = document.getElementById('look-msg'); if(msg && dirty) msg.textContent = 'Vorschau – zum Behalten speichern';
}
function lookSet(k, v) { lookDraft[k] = v; lookApply(); }
// Medienabfragen kennen nur das Fenster, nicht die Größe: Bleiben bei großer Schrift am Handy höchstens 240 Punkte Breite,
// rücken Kopfzeile, Bereichsleiste und Darstellungsmenü zusammen (html.ui-tiny in pdh.css), damit Uhr und Benutzermenü ganz
// sichtbar bleiben und man die Größe zurückstellen kann.
let lookWin = window.innerWidth; // gemerkt: das Abfragen nach jeder Änderung rechnete beim Gedrückthalten jedes Mal die ganze Seite
function lookFit() {
  document.documentElement.classList.toggle('ui-tiny', lookWin / (lookEffective('scale') / 100) <= 240);
  document.documentElement.classList.toggle('menu-wide', lookWin / (lookEffective('scale') / 100) >= 510); // Benutzermenü zweispaltig (frame.css)
}
window.addEventListener('resize', () => { lookWin = window.innerWidth; lookFit(); });
// Größe und Zeilenhöhe: 70 bis 200 % in Schritten von 1 % (Grenzen wie appearance.go; gedrückt halten: pdh-hold.js)
function lookClamp(v) { return Math.max(70, Math.min(200, v)); }
function lookStep(d) { lookDraft.scale = lookClamp(lookEffective('scale') + d); lookApply(); }
function lookRowStep(d) { lookDraft.row = lookClamp(lookEffective('row') + d); lookApply(); }
function lookReset() { lookDraft.palette = ''; lookDraft.font = ''; lookDraft.style = ''; lookDraft.scale = 0; lookDraft.row = 0; lookDraft.mark = null; lookApply(); }
// Bildschirmschoner: eine nicht gespeicherte Vorschau der Darstellung zählt als nicht gespeicherte Arbeit
(window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(function() {
  return typeof lookDraft === 'object' && !!window.PDH_LOOK_SAVED && lookChanged();
});
async function lookSave() {
  const msg = document.getElementById('look-msg');
  const body = new URLSearchParams({palette: lookDraft.palette || '', font: lookDraft.font || '', style: lookDraft.style || '', scale: String(lookDraft.scale || 0), row: String(lookDraft.row || 0)});
  if(window.PDH_MARK_DEFAULT) body.set('mark', lookDraft.mark ? JSON.stringify(lookDraft.mark) : 'firm');
  try {
    const res = await fetch('/account/appearance', {method: 'POST', body, credentials: 'same-origin'});
    const json = await res.json();
    if(!res.ok || !json.success) throw new Error(json.error || 'Fehler');
    window.PDH_LOOK_SAVED = Object.assign({}, lookDraft);
    window.PDH_MARK_SAVED = lookDraft.mark;
    lookApply();
    if(msg) msg.textContent = 'Gespeichert – gilt jetzt auf allen Geräten';
  } catch(e) { if(msg) msg.textContent = 'Nicht gespeichert: ' + e.message; }
}
// ── Uhr in der Kopfleiste: Serverzeit, tickt genau zum Sekundenwechsel ──
(function(){
  const el = document.getElementById('pdh-clock');
  if(!el) return;
  // Abstand Geraeteuhr ↔ Serveruhr; so zeigen alle Terminals dieselbe Zeit
  const offset = (parseInt(el.dataset.serverMs, 10) || Date.now()) - Date.now();
  const fDay = new Intl.DateTimeFormat(PDH_LOCALE, {weekday: 'long'});
  const fDate = new Intl.DateTimeFormat(PDH_LOCALE, {day: '2-digit', month: '2-digit', year: 'numeric'});
  const fTime = new Intl.DateTimeFormat(PDH_LOCALE, {hour: '2-digit', minute: '2-digit', second: '2-digit'});
  const day = el.querySelector('.clk-day'), date = el.querySelector('.clk-date'), time = el.querySelector('.clk-time');
  function kw(d) { // ISO-Kalenderwoche
    const t = new Date(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()));
    const n = t.getUTCDay() || 7; t.setUTCDate(t.getUTCDate() + 4 - n);
    return Math.ceil(((t - new Date(Date.UTC(t.getUTCFullYear(), 0, 1))) / 86400000 + 1) / 7);
  }
  function tick() {
    const now = new Date(Date.now() + offset);
    day.textContent = fDay.format(now) + ',';
    date.textContent = fDate.format(now);
    time.textContent = fTime.format(now);
    el.title = fDay.format(now) + ', ' + fDate.format(now) + ' · KW ' + kw(now) + ' – Zeiterfassung öffnen';
    setTimeout(tick, 1000 - ((Date.now() + offset) % 1000) + 5);
  }
  tick();
})();
// aktueller Zoom-Faktor (fuer pixelgenaue Positionierung von Menues)
function pdhZoom() { return parseFloat(getComputedStyle(document.body).zoom) || 1; }
document.addEventListener('DOMContentLoaded', lookApply);
// Kopfleiste: passt nicht alles hinein, Knöpfe nach data-tb-hide ausblenden
// (1 zuerst, Sprache zuletzt). Uhr und Konto-Knopf bleiben immer; der
// Seitentitel darf vorher bis auf einen Rest schrumpfen.
function pdhTopbarFit() {
  const tb = document.querySelector('.topbar'); if(!tb) return;
  const lang = tb.querySelector('.lang-switch');
  if(lang) lang.dataset.tbHide = '6';
  const off = [...tb.querySelectorAll('[data-tb-hide]')];
  off.forEach(e => e.classList.remove('tb-auto-off'));
  const html = document.documentElement;
  [...html.classList].filter(c => c.startsWith('tb-off-')).forEach(c => html.classList.remove(c));
  tb.querySelectorAll('.tb-sep').forEach(e => e.classList.remove('tb-auto-off'));
  const cur = tb.querySelector('.topbar-cur');
  const tight = () => tb.scrollWidth > tb.clientWidth + 1 || (cur && cur.scrollWidth > cur.clientWidth + 1 && cur.clientWidth < 60);
  if(!tight()) return;
  tb.querySelectorAll('.tb-sep').forEach(e => e.classList.add('tb-auto-off'));
  off.sort((a, b) => a.dataset.tbHide - b.dataset.tbHide);
  for(const e of off) {
    if(!tight()) break;
    if(getComputedStyle(e).display === 'none') continue;
    e.classList.add('tb-auto-off');
    html.classList.add('tb-off-' + e.dataset.tbHide);
  }
  if(tight()) html.classList.add('tb-off-name'); // zuletzt: vom Benutzermenü bleibt das Symbol, der Name steht im Menü
}
(function(){
  let t = 0;
  const run = () => { cancelAnimationFrame(t); t = requestAnimationFrame(pdhTopbarFit); };
  document.addEventListener('DOMContentLoaded', () => {
    run();
    const tb = document.querySelector('.topbar');
    if(tb && window.ResizeObserver) new ResizeObserver(run).observe(tb);
    if(document.fonts) document.fonts.ready.then(run);
  });
  window.addEventListener('resize', run);
  window.pdhTopbarFitSoon = run;
})();
function cycleThemeMode() {
  const current = localStorage.getItem('pdh_theme') || 'system';
  const index = THEME_MODES.indexOf(current);
  applyThemeMode(THEME_MODES[(index + 1) % THEME_MODES.length]);
}
lookFit();
document.addEventListener('DOMContentLoaded', () => applyThemeMode(localStorage.getItem('pdh_theme') || 'system'));
if(window.matchMedia) {
  window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
    if((localStorage.getItem('pdh_theme') || 'system') === 'system') applyThemeMode('system');
  });
}

function applySidebarState() {
  // Auf dem Smartphone ist die Navigation ein ausfahrbares Menue – dort immer mit Beschriftung
  const left = localStorage.getItem('pdh_sidebar_left') !== 'expanded' && !window.matchMedia('(max-width:760px)').matches;
  document.documentElement.classList.toggle('sidebar-left-collapsed', left);
}
// Rechte Seitenleiste oeffnen/schliessen (Zustand wird bewusst nicht gespeichert).
function setRightSidebar(open) {
  document.documentElement.classList.toggle('sidebar-right-collapsed', !open);
  if(open && localStorage.getItem('pdh_context_tab') === 'chat' && window.pdhSideChat) window.pdhSideChat.shown();
}
// ── Smartphone/Tablet: Navigation (☰) und Kontextleiste als Overlay ──
const PDH_PHONE = window.matchMedia('(max-width:760px)');
const PDH_NARROW = window.matchMedia('(max-width:1180px)');
function pdhNav(open) {
  const h = document.documentElement;
  h.classList.toggle('nav-open', open === undefined ? !h.classList.contains('nav-open') : open);
}
function pdhCloseOverlays() {
  pdhNav(false);
  if(PDH_NARROW.matches) setRightSidebar(false);
}
document.addEventListener('keydown', e => {
  const h = document.documentElement;
  if(e.key === 'Escape' && (h.classList.contains('nav-open') || (PDH_NARROW.matches && !h.classList.contains('sidebar-right-collapsed')))) pdhCloseOverlays();
});
PDH_PHONE.addEventListener('change', () => { pdhNav(false); applySidebarState(); });
// Lange druecken = Rechtsklick (iPhone/iPad kennen kein contextmenu-Ereignis;
// Android liefert es selbst – dann wird hier nichts doppelt ausgeloest).
(function(){
  if(!('ontouchstart' in window)) return;
  let timer = null, start = null, nativeFired = false, suppressClick = false;
  document.addEventListener('contextmenu', e => { if(e.isTrusted) nativeFired = true; }, true);
  document.addEventListener('touchstart', e => {
    if(e.touches.length !== 1) { clearTimeout(timer); start = null; return; }
    const t = e.touches[0];
    start = {x: t.clientX, y: t.clientY, target: e.target};
    nativeFired = false;
    clearTimeout(timer);
    timer = setTimeout(() => {
      if(nativeFired || !start) return;
      const ev = new MouseEvent('contextmenu', {bubbles: true, cancelable: true, clientX: start.x, clientY: start.y, button: 2});
      if(!start.target.dispatchEvent(ev)) { suppressClick = true; if(navigator.vibrate) navigator.vibrate(15); }
      start = null;
    }, 550);
  }, {passive: true});
  document.addEventListener('touchmove', e => {
    if(!start) return;
    const t = e.touches[0];
    if(Math.hypot(t.clientX - start.x, t.clientY - start.y) > 10) { clearTimeout(timer); start = null; }
  }, {passive: true});
  document.addEventListener('touchend', () => { clearTimeout(timer); start = null; }, {passive: true});
  document.addEventListener('click', e => { if(suppressClick) { suppressClick = false; e.preventDefault(); e.stopPropagation(); } }, true);
})();
function toggleSidebar(side) {
  if(side === 'right') {
    setRightSidebar(document.documentElement.classList.contains('sidebar-right-collapsed'));
    return;
  }
  const collapsed = localStorage.getItem('pdh_sidebar_left') !== 'expanded';
  localStorage.setItem('pdh_sidebar_left', collapsed ? 'expanded' : 'collapsed');
  applySidebarState();
}
// ── Menü-Umschalter (globaler Fallback; einzelne Seiten dürfen das lokal
// überschreiben, z.B. für andere ID-Präfixe) ──────────────────────────
function toggleMenu(id){
  var m = document.getElementById(id);
  if(m) m.style.display = (m.style.display === 'none' || !m.style.display) ? 'block' : 'none';
}
function closeMenu(id){
  var m = document.getElementById(id);
  if(m) m.style.display = 'none';
}
document.addEventListener('click', function(e){
  if(!e.target.closest('[onclick*="toggleMenu"]') && !e.target.closest('.look-menu')){
    document.querySelectorAll('[id$="-menu"]').forEach(function(m){ m.style.display = 'none'; });
  }
});

// ── Auto-Logout nach Inaktivität, mit Systemnutzer-/Override-Ausnahme ──
(function(){
  var isSystemUser = PDH_BOOT.isSystemUser;
  // Kurzzugang aus dem Leitstand verhaelt sich wie eine Override-Sitzung
  var isOverride    = PDH_BOOT.isOverride;
  var idleMinutes     = PDH_BOOT.idleMinutes;
  var overrideMinutes = PDH_BOOT.overrideMinutes;

  var logoutUrl = null, minutes = 0;
  if(isOverride){
    // Inaktivität beendet auch eine Override-Sitzung und führt zum Leitstand.
    logoutUrl = '/logout';
    minutes = overrideMinutes;
  } else if(!isSystemUser){
    logoutUrl = '/logout';
    minutes = idleMinutes;
    // Rücksprung der Abteilung/Person (start_page.go): nach der Wartezeit zum Dashboard oder Leitstand, angemeldet bleiben
    if(PDH_BOOT.idleTarget && Number(PDH_BOOT.idleJumpMinutes) > 0){
      logoutUrl = PDH_BOOT.idleTarget;
      minutes = Number(PDH_BOOT.idleJumpMinutes);
    }
  }
  var isJump = logoutUrl !== null && logoutUrl !== '/logout';
  // reiner Systemnutzer (kein Override aktiv): kein Timer, bleibt wie
  // gewünscht dauerhaft eingeloggt.

  // Administratoren: solange code-server, n8n oder pgAdmin in einem anderen
  // Tab offen sind, nicht abmelden (admin_tool_activity.go).
  var waitForAdminTools = (PDH_BOOT.isAdmin ? !isOverride : false);

  // Eingaben der Person (Maus, Tippen, Berührung, Taste): in der Erfassungsphase, damit auch Bedienelemente zählen,
  // die das Ereignis nicht weiterreichen; dazu in eingebetteten Rahmen derselben Herkunft. Kein Bildlauf – Chat und
  // Live-Anzeigen rollen selbst. Skript-Ereignisse (isTrusted false) zählen nicht.
  function pdhWatchInput(note){
    var px = -1, py = -1;
    function on(ev){
      if(!ev || ev.isTrusted !== true) return;
      if(ev.type === 'pointermove' || ev.type === 'mousemove'){ // Zittern der Maus zählt nicht
        if(px >= 0 && Math.abs(ev.clientX - px) <= 10 && Math.abs(ev.clientY - py) <= 10) return;
        px = ev.clientX; py = ev.clientY;
      }
      note(ev);
    }
    function listen(doc){
      ['pointerdown','pointermove','mousemove','click','keydown','wheel','touchstart','touchmove','input','change'].forEach(function(t){
        doc.addEventListener(t, on, {capture:true, passive:true});
      });
      // Rahmen in Rahmen (Leitstand mit Dashboard-Baustein), auch später geladene
      if(doc.querySelectorAll) Array.prototype.forEach.call(doc.querySelectorAll('iframe'), hook);
      doc.addEventListener('load', function(ev){ if(ev.target && ev.target.tagName === 'IFRAME') hook(ev.target); }, true);
    }
    function hook(fr){ // fremde Herkunft: kein Zugriff, dort zählt nur der Klick hinein (blur unten)
      try{ var d = fr.contentDocument; if(d && !d.__pdhInput){ d.__pdhInput = true; listen(d); } }catch(e){}
    }
    listen(document);
    if(window.addEventListener) window.addEventListener('blur', function(ev){
      if(!ev || ev.isTrusted !== true) return;
      setTimeout(function(){ var a = document.activeElement; if(a && a.tagName === 'IFRAME') note(ev); }, 0);
    });
  }

  // Mit Bildschirmschoner zählt pdh-saver.js den Leerlauf (Wartezeit höchstens so lang wie der Auto-Logout).
  if(pdhSaverOn() && window.pdhSaverInput) pdhWatchInput(window.pdhSaverInput);
  if(logoutUrl && minutes > 0 && !pdhSaverOn()){
    // Alle Fenster desselben Browsers zählen gemeinsam: die letzte Eingabe steht in localStorage. Sonst meldete ein
    // unbedientes zweites Fenster alle ab, während in einem anderen gearbeitet wird.
    var idleTimer, armedAt = 0, wrote = 0, limit = minutes * 60 * 1000;
    function lastElsewhere(){
      try{ return Number(window.localStorage.getItem('pdh.aktiv')) || 0; }catch(e){ return 0; }
    }
    function idleExpired(){
      var other = lastElsewhere(), left = limit - (Date.now() - other);
      if(other > armedAt && left > 0){ armedAt = other; idleTimer = setTimeout(idleExpired, Math.min(left, limit)); return; }
      if(isJump){ // schon am Ziel: bleiben, Zeitgeber neu starten (kein Neuladen im Kreis)
        if(location.pathname === logoutUrl){ resetIdleTimer(); return; }
        window.location = logoutUrl; return;
      }
      if(!waitForAdminTools){ window.location = logoutUrl; return; }
      fetch('/api/admin-tools/active', {cache: 'no-store', credentials: 'same-origin'})
        .then(function(r){ return r.ok ? r.json() : {}; })
        .then(function(d){ if(d && d.active) resetIdleTimer(); else window.location = logoutUrl; })
        .catch(function(){ window.location = logoutUrl; });
    }
    function resetIdleTimer(){
      clearTimeout(idleTimer);
      armedAt = Date.now();
      idleTimer = setTimeout(idleExpired, limit);
    }
    pdhWatchInput(function(){
      var now = Date.now();
      if(now - wrote >= 2000){ wrote = now; try{ window.localStorage.setItem('pdh.aktiv', String(now)); }catch(e){} }
      resetIdleTimer();
    });
    resetIdleTimer();
  }

  var params = new URLSearchParams(location.search);
  var overrideErr = params.get('override_error');
  if(overrideErr){
    var messages = {
      'nur_am_systemnutzer': 'Override-Anmeldung ist nur an einem Systemnutzer-Terminal möglich.',
      'zugangsdaten': 'E-Mail/Benutzername oder Passwort falsch.',
      'zweiter_faktor': typeof window.pdhT === 'function' ? window.pdhT('Bitte den 6-stelligen Code aus der Authenticator-App eingeben.') : 'Bitte den 6-stelligen Code aus der Authenticator-App eingeben.',
      'unbekannte_karte': 'Diese RFID-Karte ist keinem Konto zugeordnet.',
      'karte_ort': typeof window.pdhT === 'function' ? window.pdhT('Anmeldung mit Karte ist von hier nicht möglich – bitte mit Passwort anmelden.') : 'Anmeldung mit Karte ist von hier nicht möglich – bitte mit Passwort anmelden.',
      'karte_gestoert': typeof window.pdhT === 'function' ? window.pdhT('Anmeldung mit Karte ist gerade gestört – bitte mit Passwort anmelden.') : 'Anmeldung mit Karte ist gerade gestört – bitte mit Passwort anmelden.',
      'keine_berechtigung':'Dieses Konto hat keine Berechtigung für die Override-Anmeldung.',
      'passwort_aendern': 'Für dieses Konto muss zuerst das Passwort geändert werden – bitte einmal normal anmelden.',
      'token': 'Anmeldung fehlgeschlagen, bitte erneut versuchen.',
      'gebremst': typeof window.pdhT === 'function' ? window.pdhT('Zu viele Fehlversuche. Bitte später erneut versuchen.') : 'Zu viele Fehlversuche. Bitte später erneut versuchen.',
      'warteschlange': typeof window.pdhT === 'function' ? window.pdhT('Gerade melden sich viele gleichzeitig an – bitte in einer Minute noch einmal.') : 'Gerade melden sich viele gleichzeitig an – bitte in einer Minute noch einmal.'
    };
    alert(messages[overrideErr] || 'Anmeldung fehlgeschlagen.');
    history.replaceState({}, '', location.pathname);
  }
})();

// Reiter der rechten Seitenleiste waehlen. Mit id: Leiste oeffnen - ein
// erneuter Klick auf den bereits offenen Reiter klappt sie wieder ein
// (ausser opts.keepOpen). Ohne id: nur den gespeicherten Reiter vorwaehlen.
function activateContextTab(id, opts) {
  const html = document.documentElement;
  const stored = localStorage.getItem('pdh_context_tab') || 'search';
  let selected = id || stored;
  if(!document.querySelector('[data-context-panel="' + selected + '"]')) selected = 'search';
  const isOpen = !html.classList.contains('sidebar-right-collapsed');
  if(id && isOpen && selected === stored && !(opts && opts.keepOpen)) { setRightSidebar(false); return; }
  document.querySelectorAll('[data-context-tab]').forEach(btn => btn.classList.toggle('active', btn.dataset.contextTab === selected));
  document.querySelectorAll('[data-context-panel]').forEach(panel => panel.classList.toggle('active', panel.dataset.contextPanel === selected));
  localStorage.setItem('pdh_context_tab', selected);
  html.classList.toggle('ctx-chat-open', selected === 'chat');
  if(selected === 'copilot' && id && window.pdhCopilotSeen) window.pdhCopilotSeen();
  if(id) setRightSidebar(true);
  if(selected === 'help' && id) pdhLoadContextHelp();
}
document.addEventListener('DOMContentLoaded', () => {
  applySidebarState();
  activateContextTab(null);
});

// Sitzungs-Cookie ist HttpOnly: kein Token im Skript; Anfragen an denselben Ursprung tragen es selbst.
function escapeHtml(s){return String(s||'').replace(/[&<>"]/g,m=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[m]))}

/* ── Rechtsklick-Kontextmenü (Win11-Stil), projektweit nutzbar ──
   showContextMenu(event, items) öffnet direkt an der Mausposition.
   items: [{label, icon, onClick, danger, disabled, shortcut}] oder
   {separator:true} oder {heading:'...'}.
   bindContextMenu(el, event => items) hängt den Rechtsklick-Handler an
   ein Element, itemsFn wird bei jedem Rechtsklick neu ausgewertet. */
let win11ActiveMenu = null;
function closeContextMenu(){
  if(!win11ActiveMenu) return;
  win11ActiveMenu.remove();
  win11ActiveMenu = null;
  document.removeEventListener('click', closeContextMenu, true);
  document.removeEventListener('contextmenu', win11CloseOnOutsideContext, true);
  document.removeEventListener('keydown', win11CloseOnEscape, true);
  document.removeEventListener('scroll', closeContextMenu, true);
}
function win11CloseOnEscape(e){ if(e.key === 'Escape') closeContextMenu(); }
function win11CloseOnOutsideContext(e){ if(win11ActiveMenu && !win11ActiveMenu.contains(e.target)) closeContextMenu(); }

function showContextMenu(event, items){
  event.preventDefault();
  event.stopPropagation();
  closeContextMenu();
  const menu = document.createElement('div');
  menu.className = 'win11-menu';
  (items || []).forEach(function(item){
    if(item.separator){
      const sep = document.createElement('div');
      sep.className = 'win11-menu-separator';
      menu.appendChild(sep);
      return;
    }
    if(item.heading){
      const heading = document.createElement('div');
      heading.className = 'win11-menu-label';
      heading.textContent = item.heading;
      menu.appendChild(heading);
      return;
    }
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'win11-menu-item' + (item.danger ? ' danger' : '');
    btn.disabled = !!item.disabled;
    if(item.icon){
      const icon = document.createElement('i');
      icon.className = 'ti ' + item.icon;
      btn.appendChild(icon);
    }
    const label = document.createElement('span');
    label.textContent = item.label;
    btn.appendChild(label);
    if(item.shortcut){
      const sc = document.createElement('span');
      sc.className = 'win11-menu-shortcut';
      sc.textContent = item.shortcut;
      btn.appendChild(sc);
    }
    if(!item.disabled){
      btn.addEventListener('click', function(){
        closeContextMenu();
        if(item.onClick) item.onClick();
      });
    }
    menu.appendChild(btn);
  });
  document.body.appendChild(menu);
  win11ActiveMenu = menu;

  const menuRect = menu.getBoundingClientRect();
  let x = event.clientX, y = event.clientY;
  if(x + menuRect.width > window.innerWidth) x = window.innerWidth - menuRect.width - 6;
  if(y + menuRect.height > window.innerHeight) y = window.innerHeight - menuRect.height - 6;
  const z = pdhZoom();
  menu.style.left = Math.max(4, x) / z + 'px';
  menu.style.top = Math.max(4, y) / z + 'px';

  setTimeout(function(){
    document.addEventListener('click', closeContextMenu, true);
    document.addEventListener('contextmenu', win11CloseOnOutsideContext, true);
    document.addEventListener('keydown', win11CloseOnEscape, true);
    document.addEventListener('scroll', closeContextMenu, true);
  }, 0);
}

function bindContextMenu(el, itemsFn){
  if(!el) return;
  el.addEventListener('contextmenu', function(event){
    showContextMenu(event, itemsFn(event));
  });
}
// Symbole aus der Symbol-Tabelle (icons.go, änderbar unter /admin/icons)
const PDH_ICONS = PDH_BOOT.icons;
function infraIcon(type){return '<i class="ti ' + (PDH_ICONS['infra.' + type] || 'ti-point') + '"></i>'}
// Typ nur als Symbol im Baum; der Name steht im Tooltip (title) und für Screenreader im aria-label
const INFRA_TYPE_LABEL = PDH_BOOT.infraTypes || {};
// Versteckte Felder melden eine Änderung nicht von selbst – Formulare mit automatischem
// Speichern oder eigener Logik hören auf input/change.
function infraPickerChanged(target){
  if(!target) return;
  target.dispatchEvent(new Event('input', {bubbles:true}));
  target.dispatchEvent(new Event('change', {bubbles:true}));
}
// Text ohne Auswahl: kompakte Filter zeigen „Alle Anlagen“ (data-empty-label).
function infraPickerEmptyLabel(root){return root.dataset.emptyLabel || 'Keine Infrastruktur ausgewählt'}
// Namen von der Wurzel bis zum Knoten id (immer aus dem Standort-Baum, auch in der Kostenstellen-Ansicht).
function infraPathNames(nodes, id){
  for(const n of (nodes||[])){
    if(n.id===id) return [n.name];
    const sub=infraPathNames(n.children, id);
    if(sub) return [n.name, ...sub];
  }
  return null;
}
// Beschriftung der Auswahl setzen; data-path-label zeigt den ganzen Pfad.
function infraPickerSetLabel(root, id, name){
  const label=document.getElementById(root.dataset.selectedLabel);
  let text=name || infraPickerEmptyLabel(root);
  if(id && root.dataset.pathLabel!==undefined){ const p=infraPathNames(root.__infraTree, id); if(p) text=p.join(' › '); }
  if(label) label.textContent=text;
  const box=root.closest('[data-infra-compact]');
  const btn=box && box.querySelector('[data-infra-compact-btn]');
  if(btn) btn.title=(btn.getAttribute('aria-label') || box.querySelector('.infra-compact-panel')?.getAttribute('aria-label') || '') + ': ' + text;
}
function selectInfra(btn){
  const root=btn.closest('[data-infra-picker]');
  if(!root) return;
  infraPickerPick(root, btn.dataset.infraId || '', btn.dataset.infraName);
  btn.closest('.infra-picker-row')?.classList.add('is-focus');
}
// Manche Seiten sperren Einträge per CSS auf [data-infra-node] (z. B. „Übergeordnet“: die Anlage selbst).
// Gesperrte und so ausgeblendete Einträge gibt es im Lageplan samt Unteranlagen nicht.
function infraPickerPrune(root, nodes){
  const probe=document.createElement('div');
  probe.className='infra-picker-node';
  root.appendChild(probe);
  const walk=list=>(list||[]).filter(n=>{
    if(n.locked) return false;
    probe.setAttribute('data-infra-node', n.id);
    return getComputedStyle(probe).display!=='none';
  }).map(n=>({...n, children:walk(n.children)}));
  const out=walk(nodes);
  probe.remove();
  return out;
}
// Auswahl übernehmen (Baum und Lageplan).
function infraPickerPick(root, id, name){
  const target=document.getElementById(root.dataset.target);
  infraPickerSetLabel(root, id, name);
  root.__infraFocus=id;
  root.querySelectorAll('.infra-picker-row.is-focus').forEach(r=>r.classList.remove('is-focus'));
  const box=root.closest('[data-infra-compact]');
  if(box) closeInfraCompact(box, true);
  if(target && target.value!==id){ target.value=id; infraPickerChanged(target); }
}
function clearInfraPicker(root){
  if(!root) return;
  const target=document.getElementById(root.dataset.target);
  infraPickerSetLabel(root, '', '');
  root.__infraFocus='';
  root.querySelectorAll('.infra-picker-row.is-focus').forEach(r=>r.classList.remove('is-focus'));
  const box=root.closest('[data-infra-compact]');
  if(box) closeInfraCompact(box, true);
  if(target && target.value!==''){ target.value=''; infraPickerChanged(target); }
}
// ── Kompakte Form (Filterleisten): Knopf öffnet den Baum als Aufklappfeld ──
function toggleInfraCompact(btn){
  const box=btn.closest('[data-infra-compact]');
  if(!box) return;
  if(box.classList.contains('is-open')) closeInfraCompact(box, true); else openInfraCompact(box);
}
function openInfraCompact(box){
  document.querySelectorAll('[data-infra-compact].is-open').forEach(b=>{ if(b!==box) closeInfraCompact(b, false); });
  const panel=box.querySelector('.infra-compact-panel');
  const btn=box.querySelector('[data-infra-compact-btn]');
  const root=panel && panel.querySelector('[data-infra-picker]');
  if(!panel) return;
  panel.hidden=false;
  box.classList.add('is-open');
  if(btn) btn.setAttribute('aria-expanded','true');
  placeInfraCompact(box);
  // Baum erst beim ersten Öffnen laden – Filterleisten bleiben schnell
  if(root && !root.__infraTree && !root.__infraLoading){
    root.__infraLoading=true;
    loadInfraPicker(root).finally(()=>{ root.__infraLoading=false; placeInfraCompact(box); scrollInfraFocus(root); });
  }
  panel.querySelector('[data-infra-filter]')?.focus();
}
function closeInfraCompact(box, focusButton){
  if(!box) return;
  const panel=box.querySelector('.infra-compact-panel');
  const btn=box.querySelector('[data-infra-compact-btn]');
  if(panel) panel.hidden=true;
  box.classList.remove('is-open');
  if(btn){ btn.setAttribute('aria-expanded','false'); if(focusButton) btn.focus(); }
}
// Aufklappfeld im Fenster halten: waagerecht verschieben, oben oder unten öffnen.
// Der Rahmen vergrößert per zoom (--ui-scale): Bildschirmmaße durch den Faktor teilen.
function placeInfraCompact(box){
  const panel=box.querySelector('.infra-compact-panel');
  if(!panel || panel.hidden) return;
  const scale=parseFloat(getComputedStyle(document.body).getPropertyValue('--ui-scale')) || 1;
  const r=box.getBoundingClientRect(), gap=8;
  // Inhaltsbereich statt Fenster: Seitenleisten, Kopf und Fußzeile schneiden das Feld sonst ab.
  // In einem Dialog gilt das Fenster.
  const area=box.closest('dialog,[role="dialog"]') ? null : box.closest('.wt-main,.main');
  const a=area ? area.getBoundingClientRect() : {left:0, top:0, right:Infinity, bottom:Infinity};
  const main=area && area.closest('.main') ? area.closest('.main').getBoundingClientRect() : a; // .wt-main kann länger sein als der sichtbare Bereich
  const x0=Math.max(0, a.left), x1=Math.min(document.documentElement.clientWidth, a.right);
  const y0=Math.max(0, main.top), y1=Math.min(window.innerHeight, main.bottom);
  // Lageplan braucht Platz für das Bild
  const wide=!!box.querySelector('.infra-picker-tree.is-plan');
  const width=Math.min((wide?640:380)*scale, x1-x0-2*gap);
  const left=Math.max(x0+gap, Math.min(r.left, x1-width-gap));
  const below=y1-r.bottom-gap, above=r.top-y0-gap;
  const up=below<260 && above>below;
  panel.style.width=(width/scale)+'px';
  panel.style.left=((left-r.left)/scale)+'px';
  panel.classList.toggle('is-up', up);
  panel.style.maxHeight=(Math.max(180, Math.min((wide?620:440)*scale, (up?above:below)-4))/scale)+'px';
}
// Erster sichtbarer Suchtreffer. Seiten blenden nicht wählbare Knoten per CSS aus
// (z. B. das Element selbst und seine Unteranlagen als „Übergeordnet“) – ein
// ausgeblendeter Knopf hat keine Rechtecke und zählt nicht.
function infraPickerFirstHit(root){
  if(!root) return null;
  for(const b of root.querySelectorAll('[data-infra-tree] .infra-picker-select[data-infra-hit]')){
    if(!b.disabled && b.getClientRects().length) return b;
  }
  return null;
}
document.addEventListener('keydown', event => {
  // Enter im Suchfeld eines Anlagen-Pickers: ersten Treffer wählen statt das umgebende
  // Formular abzuschicken (kompakter Filter wie normale Formulare)
  if(event.key==='Enter' && event.target.matches?.('[data-infra-picker] [data-infra-filter]')){
    event.preventDefault();
    // nur ein eigener Treffer zählt, nicht ein Vorfahr, der wegen eines Treffers darunter sichtbar ist
    const hit=infraPickerFirstHit(event.target.closest('[data-infra-picker]'));
    if(hit && event.target.value.trim()) selectInfra(hit);
    return;
  }
  if(event.key!=='Escape') return;
  const box=event.target.closest?.('[data-infra-compact].is-open') || document.querySelector('[data-infra-compact].is-open');
  if(box){ event.preventDefault(); event.stopPropagation(); closeInfraCompact(box, true); }
}, true);
document.addEventListener('pointerdown', event => {
  document.querySelectorAll('[data-infra-compact].is-open').forEach(b=>{ if(!b.contains(event.target)) closeInfraCompact(b, false); });
});
document.addEventListener('focusin', event => {
  document.querySelectorAll('[data-infra-compact].is-open').forEach(b=>{ if(!b.contains(event.target)) closeInfraCompact(b, false); });
});
window.addEventListener('resize', ()=>document.querySelectorAll('[data-infra-compact].is-open').forEach(placeInfraCompact));
// Filter mit „Submit“: nach der Auswahl abschicken wie ein Auswahlfeld mit onchange
document.addEventListener('change', event => {
  const el=event.target;
  if(!el.matches || !el.matches('input[data-infra-submit]') || !el.form) return;
  if(el.form.requestSubmit) el.form.requestSubmit(); else if(!window.pdhImage || window.pdhImage.checkForm(el.form)) el.form.submit();
});
async function loadInfraPicker(root){
  if(!root) return;
  const box=root.querySelector('[data-infra-tree]');
  if(box) box.innerHTML='<div class="infra-picker-empty">Lade Baum...</div>';
  try{
    root.__infraPlanData=undefined; // jedes Laden fragt frisch und vergisst die alten Flächen
    root.__infraPlans=root.__infraSite=null;
    const own=await infraPickerTerminal(root);
    const res=own ? null : await fetch('/api/v1/infrastructure/tree',{pdhQuiet:true}); // lädt beim Öffnen jeder Seite: die Statusleiste behält ihre Meldung
    const json=own ? {success:true, data:own} : await res.json();
    if((res && !res.ok) || !json.success) throw new Error(json.error || 'Infrastruktur konnte nicht geladen werden');
    root.__infraTree=json.data||[];
    root.__infraCCView=null;
    root.__infraTypeView=null;
    root.__infraMode=infraPickerSavedMode();
    infraPickerSyncModeButtons(root);
    infraPickerReset(root);
    infraPickerLoadPlans(root); // nicht abwarten: ohne Lageplan bleibt alles wie bisher
  }catch(e){
    if(box) box.innerHTML='<div class="infra-picker-empty" style="color:var(--red)">Infrastruktur konnte nicht geladen werden</div>';
  }
}
// Ansicht des Pickers: "tree" = nach Standort (Baum), "cc" = nach Kostenstelle.
// Die Wahl gilt je Browser für alle Picker.
function infraPickerSavedMode(){try{const m=localStorage.getItem('pdh.infraPickerMode'); return m==='cc'||m==='plan'?m:'tree'}catch(e){return 'tree'}}
// Pläne und am Terminal auch der Baum; ein Laden des Bausteins fragt nur einmal (loadInfraPicker vergisst die Antwort).
// Am Terminal und in seiner Testansicht antwortet nur /terminal/lageplan/daten – auch bei einem Fehler nie der Weg des PCs,
// der eine andere Menge zeigt. Wer dort als Person arbeitet (person), fragt wie am PC.
async function infraPlanData(root){
  if(root.__infraPlanData!==undefined) return root.__infraPlanData;
  const get=async url=>{
    try{ const res=await fetch(url,{pdhQuiet:true, credentials:'same-origin'}); return res.ok ? await res.json() : null; }catch(e){ return null; }
  };
  if(window.PDH_TERMINAL_INFRA){
    const d=await get('/terminal/lageplan/daten');
    if(!d || !d.person) return root.__infraPlanData=Object.assign({terminal:true}, d && d.root ? d : {plans:[]});
  }
  return root.__infraPlanData=await get('/lageplan/daten');
}
// Am Terminal kommt der Anlagenbaum immer mit dieser Antwort, auch ohne Lageplan (terminal_siteplan.go): die Schnittstelle
// /api/v1 nimmt keine Gerätesitzung an. null = kein Terminal, dann wie sonst; ohne Baum zeigt loadInfraPicker die Meldung.
async function infraPickerTerminal(root){
  if(!window.PDH_TERMINAL_INFRA) return null;
  const d=await infraPlanData(root);
  if(!d || !d.terminal) return null;
  if(!d.nodes || !d.nodes.length) throw new Error('Anlagenbaum des Terminals fehlt');
  return d.nodes;
}
// Ansicht „Lageplan“ (pdh-siteplan.js, nur neuer Rahmen): der Knopf kommt erst, wenn ein Geländeplan geliefert wurde.
// Ohne ihn gilt eine gemerkte Wahl „plan“ als Baum (infraPickerPlanOn).
async function infraPickerLoadPlans(root){
  if(typeof window.pdhSitePlan!=='function' || root.hasAttribute('data-infra-noplan')) return;
  const d=await infraPlanData(root);
  const plans=d && d.plans;
  const group=root.querySelector('.infra-picker-mode');
  if(!window.pdhSitePlanReady(plans, d && d.root)){
    // keine Pläne (mehr): der Knopf geht, es bleibt die Liste
    group?.querySelector('[data-infra-mode="plan"]')?.remove();
    group?.classList.remove('has-plan');
    infraPickerSyncModeButtons(root);
    return;
  }
  root.__infraPlans=plans;
  // am Terminal (terminal_siteplan.go): Fingerfläche, nur die Anlage des Terminals; beginnt auf Wunsch mit dem Plan,
  // solange an diesem Gerät niemand eine andere Ansicht gewählt hat
  root.__infraSite=d.root ? {touch:true, root:d.root, start:d.start, top:d.top} : null;
  if(d.root && d.first){ let own=null; try{ own=localStorage.getItem('pdh.infraPickerMode'); }catch(e){} if(!own) root.__infraMode='plan'; }
  if(group && !group.querySelector('[data-infra-mode="plan"]')){
    const b=document.createElement('button');
    b.type='button'; b.dataset.infraMode='plan'; b.setAttribute('aria-pressed','false');
    b.innerHTML='<i class="ti ti-map-2"></i> '+escapeHtml(infraT('Lageplan'));
    b.addEventListener('click', ()=>setInfraPickerMode(b));
    group.appendChild(b);
    group.classList.add('has-plan');
  }
  infraPickerSyncModeButtons(root);
  if(infraPickerPlanOn(root)) infraPickerRender(root);
}
function infraPickerPlanOn(root){return root.__infraMode === 'plan' && !!root.__infraPlans}
function infraPickerSyncModeButtons(root){root.querySelectorAll('[data-infra-mode]').forEach(b=>b.setAttribute('aria-pressed', String(b.dataset.infraMode===(root.__infraMode==='plan' && !root.__infraPlans ? 'tree' : root.__infraMode||'tree'))))}
function infraView(root){
  // data-infra-root (Lageplan-Editor): nur die Untereinträge dieser Anlage
  if(root.dataset && root.dataset.infraRoot){
    const find=ns=>{ for(const n of (ns||[])){ if(n.id===root.dataset.infraRoot) return n; const s=find(n.children); if(s) return s; } return null; };
    return find(root.__infraTree)?.children||[];
  }
  // data-infra-types (z. B. Fuhrpark): nur Knoten dieser Typen, Vorfahren als Pfad – ohne Kostenstellen-Ansicht
  if(root.dataset && root.dataset.infraTypes){
    if(!root.__infraTypeView) root.__infraTypeView=buildInfraTypeView(root.__infraTree||[], root.dataset.infraTypes.split(/\s+/).filter(Boolean));
    return root.__infraTypeView;
  }
  if(root.__infraMode!=='cc') return root.__infraTree||[];
  if(!root.__infraCCView) root.__infraCCView=buildInfraCCView(root.__infraTree||[]);
  return root.__infraCCView;
}
// Aufklappen bis zur aktuellen Auswahl, sonst bis zum Terminal-Standort;
// ohne beides bleibt der Baum zugeklappt.
function infraPickerReset(root){
  root.__infraExpanded=new Set();
  const target=document.getElementById(root.dataset.target);
  const focus=(target && target.value) || window.PDH_TERMINAL_INFRA || '';
  const path=focus ? findInfraPath(infraView(root), focus) : null;
  if(path){ path.forEach(id=>root.__infraExpanded.add(id)); root.__infraFocus=focus; }
  // Typ-Ansicht (Fuhrpark): Pfad-Knoten sind nicht wählbar – aufgeklappt, damit die Treffer gleich sichtbar sind
  if(root.dataset && root.dataset.infraTypes){ const open=ns=>(ns||[]).forEach(n=>{ if(n.pathOnly){ root.__infraExpanded.add(n.id); open(n.children); } }); open(infraView(root)); }
  infraPickerRender(root);
  if(path) scrollInfraFocus(root);
}
function infraPickerRender(root){
  const q=(root.querySelector('[data-infra-filter]')?.value||'').toLowerCase().trim();
  const box=root.querySelector('[data-infra-tree]');
  const plan=!q && infraPickerPlanOn(root); // eine Suche zeigt immer die Trefferliste
  box?.classList?.toggle('is-plan', plan);
  const compact=root.closest?.('[data-infra-compact].is-open');
  if(plan && box){
    const types=(root.dataset.infraTypes||'').split(/\s+/).filter(Boolean);
    window.pdhSitePlan(box, infraPickerPrune(root, root.__infraTree), root.__infraPlans, n=>infraPickerPick(root, n.id, n.name), types, root.__infraFocus||'', root.__infraSite);
  }else renderInfraPicker(root, q ? filterInfraTree(infraView(root), q) : infraView(root));
  if(compact) placeInfraCompact(compact);
}
function setInfraPickerMode(btn){
  const root=btn.closest('[data-infra-picker]');
  if(!root) return;
  root.__infraMode=['cc','plan'].includes(btn.dataset.infraMode)?btn.dataset.infraMode:'tree';
  try{localStorage.setItem('pdh.infraPickerMode', root.__infraMode)}catch(e){}
  infraPickerSyncModeButtons(root);
  if(root.__infraTree) infraPickerReset(root);
  // Fingerfläche: gleich ganz ins Bild rollen
  if(infraPickerPlanOn(root) && root.__infraSite) window.pdhSitePlanShow(root.querySelector('[data-infra-tree]'));
}
// Beschnittener Baum für data-infra-types: Knoten der Typen samt Vorfahren mit passenden Nachkommen; die
// Vorfahren tragen pathOnly (nur Pfad, nicht wählbar), Äste ohne passenden Knoten fallen weg.
function buildInfraTypeView(tree, types){
  const want=new Set(types||[]);
  const walk=nodes=>(nodes||[]).map(n=>{
    const children=walk(n.children);
    if(want.has(n.type)) return {...n, children};
    return children.length ? {...n, pathOnly:true, children} : null;
  }).filter(Boolean);
  return walk(tree);
}
// Ansicht „Nach Kostenstelle“: oberste Ebene sind die Kostenstellen. Ohne
// eigene Kostenstelle gilt die des übergeordneten Knotens; darunter bleibt
// der Baum erhalten. Teile mit anderer Kostenstelle stehen bei ihrer eigenen
// Gruppe, mit dem Standort als Hinweis.
function buildInfraCCView(tree){
  const groups=new Map();
  const group=(cc)=>{
    const key=cc.id||'none';
    if(!groups.has(key)) groups.set(key,{id:'cc:'+key, group:true, type:'cc', name:cc.id?(cc.label||'Kostenstelle'):'Ohne Kostenstelle', none:!cc.id, children:[], count:0});
    return groups.get(key);
  };
  const walk=(nodes, inherited, path, parent)=>{
    (nodes||[]).forEach(n=>{
      const cc=n.cost_center_id ? {id:n.cost_center_id, label:[n.cost_center_number, n.cost_center_name].filter(Boolean).join(' ')} : inherited;
      const copy={...n, children:[]};
      group(cc).count++;
      if(parent && cc.id===inherited.id) parent.children.push(copy);
      else { if(path) copy.path=path; group(cc).children.push(copy); }
      walk(n.children, cc, path ? path+' › '+n.name : n.name, copy);
    });
  };
  walk(tree, {id:'', label:''}, '', null);
  return [...groups.values()].sort((a,b)=>(a.none-b.none) || a.name.localeCompare(b.name, 'de', {numeric:true}));
}
function renderInfraPicker(root, nodes){
  const box=root.querySelector('[data-infra-tree]');
  if(!box) return;
  if(!nodes.length){box.innerHTML='<div class="infra-picker-empty">'+escapeHtml(root.dataset.emptyTree||'Keine Infrastruktur vorhanden')+'</div>'; return}
  box.innerHTML=renderInfraNodes(root, nodes, 0);
}
function findInfraPath(nodes, id){
  for(const n of (nodes||[])){
    if(n.id===id) return [n.id];
    const sub=findInfraPath(n.children, id);
    if(sub) return [n.id, ...sub];
  }
  return null;
}
function scrollInfraFocus(root){
  const box=root.querySelector('[data-infra-tree]');
  const row=box && box.querySelector('.infra-picker-row.is-focus');
  if(row) box.scrollTop=Math.max(0, row.getBoundingClientRect().top - box.getBoundingClientRect().top + box.scrollTop - 40);
}
function infraT(s){return typeof window.pdhT==='function'?window.pdhT(s):s}
function renderInfraNodes(root, nodes, depth){
  const expanded=root.__infraExpanded||new Set();
  const q=(root.querySelector('[data-infra-filter]')?.value||'').toLowerCase().trim();
  const filtering=!!q; // Suchtreffer immer sichtbar
  return (nodes||[]).map(n=>{
    const children=n.children||[];
    const hasChildren=children.length>0;
    const open=hasChildren && (filtering || expanded.has(n.id));
    const toggle=hasChildren
      ? `<button type="button" class="infra-picker-toggle" aria-label="Ast ein- oder ausklappen" aria-expanded="${open}" onclick="toggleInfraBranch(event,this)" data-infra-toggle="${escapeHtml(n.id)}"><i class="ti ti-chevron-right"></i></button>`
      : `<span class="infra-picker-spacer"></span>`;
    // Kostenstellen-Gruppe: nur auf- und zuklappen, nicht auswählbar
    // Anlage im Bau (Projektmodus): n.locked = für die Person gesperrt – ausgegraut, nicht wählbar,
    // ohne Unteranlagen (der Server liefert keine); n.under_construction = im Bau (Schild)
    const label=n.group
      ? `<button type="button" class="infra-picker-group" data-infra-toggle="${escapeHtml(n.id)}" onclick="toggleInfraBranch(event,this)" aria-expanded="${open}"><span class="infra-picker-ic" aria-hidden="true"><i class="ti ${n.none?'ti-circle-dashed':'ti-building-bank'}"></i></span> ${escapeHtml(n.name)}<span class="n">${n.count}</span></button>`
      : n.pathOnly
      ? `<span class="infra-picker-path"><span class="infra-picker-ic" aria-hidden="true">${infraIcon(n.type)}</span> ${escapeHtml(n.name)}</span>`
      : n.locked
      ? `<button type="button" class="infra-picker-select infra-locked" aria-disabled="true" tabindex="-1" aria-label="${escapeHtml(n.name+' – '+infraT('im Bau, kein Zugang'))}"><span class="infra-picker-ic" aria-hidden="true">${infraIcon(n.type)}</span> ${escapeHtml(n.name)}<span class="im-bau-badge">${escapeHtml(infraT('Im Bau'))}</span>${n.path?`<span class="infra-picker-sub">in ${escapeHtml(n.path)}</span>`:''}</button>`
      : `<button type="button" class="infra-picker-select"${filtering && infraNodeMatches(n, q) ? ' data-infra-hit' : ''} data-infra-id="${escapeHtml(n.id)}" data-infra-name="${escapeHtml(n.name)}" onclick="selectInfra(this)" aria-label="${escapeHtml((INFRA_TYPE_LABEL[n.type]||n.type)+': '+n.name)}"><span class="infra-picker-ic" title="${escapeHtml(INFRA_TYPE_LABEL[n.type]||n.type)}" aria-hidden="true">${infraIcon(n.type)}</span> ${escapeHtml(n.name)}${n.under_construction?`<span class="im-bau-badge im-bau-member">${escapeHtml(infraT('Im Bau'))}</span>`:''}${n.path?`<span class="infra-picker-sub">in ${escapeHtml(n.path)}</span>`:''}</button>`;
    return `<div class="infra-picker-node" data-infra-node="${escapeHtml(n.id)}"${n.under_construction?' data-construction':''} style="--depth:${depth*12}px"><div class="infra-picker-row${root.__infraFocus===n.id?' is-focus':''}">${toggle}${label}</div>${hasChildren?`<div data-infra-children="${escapeHtml(n.id)}" style="display:${open?'block':'none'}">${renderInfraNodes(root, children, depth+1)}</div>`:''}</div>`;
  }).join('');
}
function toggleInfraBranch(event, btn){
  event.stopPropagation();
  const root=btn.closest('[data-infra-picker]');
  const id=btn.dataset.infraToggle;
  root.__infraExpanded=root.__infraExpanded||new Set();
  // nur ein Ast offen: beim Öffnen bleiben nur der Knoten und seine Vorfahren aufgeklappt
  const path=findInfraPath(infraView(root), id)||[id];
  if(root.__infraExpanded.has(id)) root.__infraExpanded=new Set(path.slice(0,-1)); else root.__infraExpanded=new Set(path);
  const hadFocus=document.activeElement===btn;
  // Pfeil und Gruppen-Beschriftung tragen dieselbe Kennung: denselben Knopf wieder fokussieren
  const kind=btn.classList.contains('infra-picker-group')?'.infra-picker-group':'.infra-picker-toggle';
  infraPickerRender(root);
  // Tastatur: nach dem Neuzeichnen bleibt der Fokus auf dem Ast
  if(hadFocus) root.querySelector(kind+'[data-infra-toggle="'+CSS.escape(id)+'"]')?.focus();
}
// Treffer in Name, Typ oder Kostenstelle; trifft eine Kostenstellen-Gruppe, bleibt sie ganz sichtbar
function infraNodeMatches(n, q){return [n.name, n.type, n.cost_center_number, n.cost_center_name].join(' ').toLowerCase().includes(q)}
function filterInfraTree(nodes, q){return (nodes||[]).map(n=>{const own=infraNodeMatches(n, q); if(n.group && own) return n; const children=filterInfraTree(n.children||[],q); return own||children.length?{...n,children}:null}).filter(Boolean)}
function filterInfraPicker(input){const root=input.closest('[data-infra-picker]'); if(root) infraPickerRender(root)}
document.addEventListener('input', event => {
  if(event.target.matches('[data-infra-filter]')) filterInfraPicker(event.target);
});
// Kompakte Picker (data-infra-lazy) laden erst beim Öffnen
document.addEventListener('DOMContentLoaded',()=>document.querySelectorAll('[data-infra-picker]:not([data-infra-lazy])').forEach(loadInfraPicker));

// pdhFormPost: POST ohne Neuladen; abgelaufene Anmeldung und Ablehnung des Servers werden zum Fehler.
function pdhFormPost(url, fields) {
  var body = new URLSearchParams();
  Object.keys(fields || {}).forEach(function (k) { body.append(k, fields[k]); });
  return fetch(url, { method: 'POST', credentials: 'same-origin', pdhQuiet: true, body: body })
    .then(function (r) {
      // abgelaufene Anmeldung: fetch folgt der Weiterleitung (Anmeldung, Leitstand) – kein Erfolg
      if (r.redirected && window.pdhLoggedOut(r.url)) throw new Error(pdhT('Die Anmeldung ist abgelaufen. Bitte neu anmelden.'));
      if (/nicht(%20|\+)gespeichert/.test(r.url)) throw new Error(pdhT('Nicht gespeichert'));
      var head = r.headers.get('X-PDH-Error');
      if (r.ok && !head) return r;
      return r.text().then(function (t) {
        throw new Error(window.pdhErrText(r.status, r.headers.get('Content-Type'), t, head) || pdhT('Nicht ausgeführt (Fehler %s)').replace('%s', r.status));
      });
    });
}
window.pdhFormPost = pdhFormPost;

let globalStatusTimer = null;
let selectedListItem = null;
// Statusbalken unten: Tätigkeit und Fortschritt in %. Solange gearbeitet wird
// (busy), läuft der Balken gleichmäßig auf 90 % zu; echte Werte (Upload/Download)
// setzt pdhStatusProgress(). Fertig = 100 %, danach leert sich der Balken.
const pdhStatus = {value: 0, message: '', creep: null, active: 0, said: 0}; // said: Zahl der Fehler und Warnungen
function pdhStatusRender(state) {
  const fill = document.getElementById('footer-progress-fill');
  const label = document.getElementById('footer-progress-label');
  const bar = document.getElementById('footer-progress');
  const pct = Math.round(Math.max(0, Math.min(100, pdhStatus.value)));
  if(fill) fill.style.width = pct + '%';
  if(bar) bar.setAttribute('aria-valuenow', String(pct));
  if(label) {
    label.textContent = '';
    if(pdhStatus.message && (state !== 'ok' || pct > 0)) {
      label.appendChild(document.createTextNode(pdhStatus.message));
      if(state === 'busy' || pct > 0) {
        const b = document.createElement('b');
        b.textContent = pct + ' %';
        label.appendChild(b);
      }
    }
  }
}
function pdhStatusStopCreep() {
  if(pdhStatus.creep) window.clearInterval(pdhStatus.creep);
  pdhStatus.creep = null;
}
// pdhStatusProgress: echter Fortschritt (0–100) einer laufenden Aktion.
function pdhStatusProgress(pct) {
  pdhStatus.value = Math.max(pdhStatus.value, Math.min(99, Number(pct) || 0));
  pdhStatusRender('busy');
}
function setGlobalStatus(state, message, progress, errorText) {
  const footer = document.getElementById('global-status-footer');
  if(!footer) return;
  const normalized = ['ok','busy','warn','error'].includes(state) ? state : 'ok';
  // eben abgelehnt und noch niemand weitergearbeitet: Nachladen im Hintergrund überschreibt den Grund nicht (pdh-stay.js)
  if(window.pdhStatusHold && (normalized === 'ok' || normalized === 'busy')) return;
  footer.className = 'global-footer ' + normalized;
  const text = document.getElementById('footer-status-text');
  const error = document.getElementById('footer-status-error');
  pdhStatus.message = message || (normalized === 'busy' ? 'Arbeite …' : 'Bereit');
  if(text) text.textContent = pdhStatus.message;
  if(error) { error.textContent = errorText || (normalized === 'error' ? (message || 'Fehler') : 'Keine Fehler'); error.title = error.textContent; }
  if(normalized === 'error' && errorText) pdhStatus.message = errorText; // im Balken der Grund: Am Handy ist nur er zu sehen
  if(globalStatusTimer) window.clearTimeout(globalStatusTimer);
  // Spielerei: Logo dreht sich, solange gearbeitet wird
  document.documentElement.classList.toggle('pdh-busy', normalized === 'busy');
  if(normalized === 'busy') {
    pdhStatus.value = progress === undefined || progress === null ? Math.max(pdhStatus.value < 100 ? pdhStatus.value : 0, 8) : Number(progress) || 0;
    if(!pdhStatus.creep) pdhStatus.creep = window.setInterval(() => {
      if(pdhStatus.value < 90) { pdhStatus.value += Math.max(0.4, (90 - pdhStatus.value) * 0.06); pdhStatusRender('busy'); }
    }, 200);
    pdhStatusRender('busy');
    return;
  }
  pdhStatusStopCreep();
  // Warnung und Fehler sind kein Erfolg: Balken leer, nur der Text
  if(normalized !== 'ok') { pdhStatus.said++; progress = 0; }
  pdhStatus.value = progress === undefined || progress === null ? 100 : Number(progress) || 0;
  pdhStatusRender(normalized);
  if(normalized === 'ok') {
    globalStatusTimer = window.setTimeout(() => {
      pdhStatus.value = 0;
      pdhStatusRender('ok');
    }, 1500);
  }
}
// pdhStatusWhat: Beschreibung der auslösenden Aktion (data-status, Beschriftung
// des Knopfes bzw. Formulars), z. B. „Speichere: Anlegen“.
function pdhStatusWhat(elt, method) {
  let what = '';
  if(elt && elt.closest) {
    const own = elt.closest('[data-status]');
    if(own) return own.dataset.status;
    let src = elt;
    if(elt.tagName === 'FORM') src = elt.querySelector('[type=submit]') || elt;
    what = src.getAttribute('aria-label') || src.getAttribute('title') || '';
    if(!what && elt.tagName === 'FORM') {
      const head = elt.closest('.card') && elt.closest('.card').querySelector('.card-title');
      what = head ? head.textContent : '';
    }
    if(!what && elt.tagName !== 'FORM' && elt.tagName !== 'DIV' && elt.tagName !== 'BODY') what = elt.textContent || '';
  }
  what = what.replace(/\s+/g, ' ').trim();
  if(what.length > 60) what = what.slice(0, 57) + '…';
  const verb = (method || 'GET').toUpperCase() === 'GET' ? 'Lade' : 'Speichere';
  return what ? verb + ': ' + what + ' …' : (verb === 'Lade' ? 'Lade Daten …' : 'Speichere …');
}
function showGlobalError(message, detail) {
  setGlobalStatus('error', message || 'Fehler', 0, detail || message || 'Fehler');
}
// ── Ablehnung vom Server (0.82.106) ──
// pdhErrText: der Satz für die Anzeige – aus der Kopfzeile X-PDH-Error, aus JSON (error, message) oder
// aus Klartext; '' ohne verwertbaren Text. HTML, das Innenleben von Serverfehlern und Texte der Datenbank
// erscheinen nie (dieselbe Regel in pdh-material.js, json).
function pdhErrText(status, type, text, head) {
  let t = '';
  if(head) { try { t = decodeURIComponent(head); } catch(e) { t = ''; } }
  if(!t) {
    if(status >= 500 && status !== 503) return '';
    t = String(text || '').trim();
    if(/html/i.test(type || '') || /^</.test(t)) t = '';
    if(/json/i.test(type || '') || /^[{[]/.test(t)) {
      let d = null;
      try { d = JSON.parse(t); } catch(e) { d = null; }
      t = d && (typeof d.error === 'string' && d.error || typeof d.message === 'string' && d.message) || '';
    }
    if(status === 401 && (!t || /token|claims|^nicht angemeldet/i.test(t))) return window.pdhT('Die Anmeldung ist abgelaufen. Bitte neu anmelden.');
  }
  t = t.replace(/\s+/g, ' ').trim();
  if(/^<|^404 page not found|SQLSTATE|^(ERROR|FEHLER):/.test(t)) return '';
  if(t.length > 300) t = t.slice(0, 300) + '…';
  t = t.charAt(0).toUpperCase() + t.slice(1);
  // Sätze, die pdh-boot (Teil "t") kennt, erscheinen in der Sprache der Oberfläche; alle anderen unverändert.
  return typeof window.pdhT === 'function' ? window.pdhT(t) : t;
}
// pdhLoggedOut: Die Anfrage landete auf der Anmeldung, am Leitstand oder (am Terminal, terminal_pdh.go) auf
// dessen Startseite – die Anmeldung ist abgelaufen. Auf den Terminalseiten selbst ist /terminal normal.
function pdhLoggedOut(url) {
  let p = '';
  try { p = new URL(url, location.href).pathname; } catch(e) { return false; }
  return /^\/(login|global)(\/|$)/.test(p) || (/^\/terminal\/?$/.test(p) && !/^\/terminal(\/|$)/.test(location.pathname));
}
// Abgelaufene Anmeldung erkannt (Umleitung oder 401 mit diesem Grund): keine Abfragen im Hintergrund mehr –
// höchstens eine je Minute als Probe –, bis eine Anfrage gelingt, die nach dem Erkennen gestartet wurde.
// Eine ältere, die erst danach zurückkommt, zählt nicht. pdhReqSeq nummeriert die Anfragen, pdhOkSeq ist die
// jüngste gelungene. Ebenso zählt die Abmeldung einer älteren Anfrage nicht mehr, wenn schon eine neuere
// gelungen ist: Sie sperrt nicht, verschiebt die Probe nicht und wird nicht gemeldet.
// Rückgabe: true = diese Abmeldung gilt (dann melden).
let pdhAuthGone = false, pdhReqSeq = 0, pdhGoneSeq = 0, pdhOkSeq = 0, pdhProbeAt = 0;
// Bildschirmschoner eingeschaltet (pdh-boot saver.on) und pdh-saver.js geladen und gestartet (setzt pdhSaverActive
// erst am Ende)? Dann zählt es den Leerlauf. Fehlt das Skript oder bricht es ab, bleibt der Auto-Logout an.
function pdhSaverOn() { return !!(window.PDH_BOOT && PDH_BOOT.saver && PDH_BOOT.saver.on) && typeof window.pdhSaverActive === 'function'; }
// Der Schoner springt gerade an oder läuft: Die Sitzung ist absichtlich weg – kein „Anmeldung abgelaufen“.
function pdhSaverQuiet() { return pdhSaverOn() && typeof window.pdhSaverActive === 'function' && window.pdhSaverActive(); }
function pdhAuthSeen(seq, gone, ok) {
  if(gone) {
    if(seq && seq < pdhOkSeq) return false;
    pdhAuthGone = true; pdhGoneSeq = pdhReqSeq; pdhProbeAt = Date.now();
    return true;
  }
  if(ok) {
    if(seq > pdhOkSeq) pdhOkSeq = seq;
    if(seq > pdhGoneSeq) pdhAuthGone = false;
  }
  return false;
}
// pdhGone401: eine direkte 401, deren Grund die abgelaufene Anmeldung ist (nicht z. B. „Bitte RFID-Karte scannen“)
function pdhGone401(status, type, text, head) {
  return status === 401 && pdhErrText(401, type, text, head) === window.pdhT('Die Anmeldung ist abgelaufen. Bitte neu anmelden.');
}
// pdhReadSome: Text einer Ablehnung aus einer Kopie – der Aufrufer bekommt die Antwort weiter ganz.
// Nur JSON und Klartext, höchstens 64 KB und 3 Sekunden, sonst ''.
function pdhReadSome(response) {
  const max = 65536, type = response.headers.get('content-type') || '';
  if(!/json|text\/plain/i.test(type) || Number(response.headers.get('content-length')) > max) return Promise.resolve('');
  let reader = null;
  try { reader = response.clone().body.getReader(); } catch(e) { return Promise.resolve(''); }
  const dec = new TextDecoder();
  let n = 0, text = '';
  const step = () => reader.read().then(r => {
    if(r.done) return text + dec.decode();
    n += r.value.length;
    if(n > max) { reader.cancel().catch(() => {}); return ''; }
    text += dec.decode(r.value, {stream: true});
    return step();
  });
  return Promise.race([step(), new Promise(ok => window.setTimeout(() => { ok(''); reader.cancel().catch(() => {}); }, 3000))]).catch(() => '');
}
function pdhShowRefusal(status, type, text, head, mirror) {
  const why = pdhErrText(status, type, text, head);
  if(status === 423) showGlobalError('Gesperrt', why || 'Datensatz gesperrt');
  else if(mirror) showGlobalError('Spiegel – nur lesen', why || 'Änderungen bitte am aktiven Server.');
  else if(why) showGlobalError(window.pdhT('Nicht ausgeführt'), why);
  else showGlobalError(window.pdhT('Fehler'), status < 400 ? window.pdhT('Nicht ausgeführt') : window.pdhT('Nicht ausgeführt (Fehler %s)').replace('%s', status));
}
// ── Hinweis vom Server (Zeit 1) ──
// pdhNoticeText: der Hinweis aus der Kopfzeile X-PDH-Notice einer gelungenen Antwort (beendete, vergessene oder
// gekürzte Zeit) – dieselben Filter wie bei Ablehnungen, '' ohne verwertbaren Text.
function pdhNoticeText(head) {
  return head ? pdhErrText(200, '', '', head) : '';
}
// pdhRememberNote: Hinweis für die Seite nach einem Neuladen merken – mit Zeitpunkt; der Lesepunkt unten zeigt
// ihn nur, wenn er höchstens pdhNoteTTL alt ist (folgt kein Neuladen, erscheint er nie später woanders).
const pdhNoteTTL = 10000;
function pdhRememberNote(text) {
  try { window.sessionStorage.setItem('pdh_frame_note', JSON.stringify({ t: Date.now(), m: String(text) })); } catch(e) { /* ohne Speicher nur jetzt */ }
}
window.pdhRememberNote = pdhRememberNote;
// pdhShowNotice: Hinweis in der Statusleiste zeigen und für die Seite nach einem Neuladen merken
// (dort zeigt ihn der Lesepunkt unten einmal).
function pdhShowNotice(text) {
  setGlobalStatus('ok', text, 100, 'Keine Fehler');
  pdhRememberNote(text);
}
function csrfHeaders() {
  // Das Sitzungs-Cookie ist HttpOnly (kein Lesen per Skript); der Browser sendet es bei Anfragen
  // an denselben Ursprung selbst mit, der Server nimmt es wie ein Bearer-Token an.
  return {};
}
function markSelectedListItem(item) {
  if(!item) return;
  document.querySelectorAll('.selectable-item.is-selected').forEach(el => {
    if(el !== item) el.classList.remove('is-selected');
  });
  selectedListItem = item;
  item.classList.add('is-selected');
  const title = item.dataset.title || item.querySelector('.li-title')?.textContent || item.textContent || '';
  setGlobalStatus('ok', 'Ausgewaehlt: ' + title.trim().slice(0, 80), 100, 'Keine Fehler');
}
function getSelectedListItem() {
  if(selectedListItem && document.body.contains(selectedListItem)) return selectedListItem;
  selectedListItem = document.querySelector('.selectable-item.is-selected');
  if(selectedListItem) return selectedListItem;
  setGlobalStatus('warn', 'Bitte zuerst einen Listeneintrag auswaehlen', 100, 'Keine Auswahl');
  return null;
}
function resolveTargetElement(selectorOrId, root) {
  if(!selectorOrId) return null;
  const scope = root || document;
  if(selectorOrId.startsWith('#') || selectorOrId.startsWith('.') || selectorOrId.includes('[')) {
    return scope.querySelector(selectorOrId) || document.querySelector(selectorOrId);
  }
  return document.getElementById(selectorOrId) || scope.querySelector(selectorOrId);
}
async function postSelectedAction(item, action) {
  const url = item.dataset[action + 'Url'] || item.dataset.actionUrl;
  if(!url) return false;
  const method = item.dataset[action + 'Method'] || item.dataset.actionMethod || 'POST';
  const headers = csrfHeaders();
  let body = null;
  const bodyValue = item.dataset[action + 'Body'] || item.dataset.actionBody;
  if(bodyValue) {
    headers['Content-Type'] = 'application/x-www-form-urlencoded;charset=UTF-8';
    body = bodyValue;
  }
  setGlobalStatus('busy', 'Sende Aktion...', 45, '');
  const res = await fetch(url, {method, headers, body});
  if(res.redirected && pdhLoggedOut(res.url)) throw new Error(window.pdhT('Die Anmeldung ist abgelaufen. Bitte neu anmelden.'));
  if(!res.ok) throw new Error('HTTP ' + res.status + ' ' + res.statusText);
  setGlobalStatus('ok', 'Aktion ausgefuehrt', 100, 'Keine Fehler');
  window.setTimeout(() => location.reload(), 350);
  return true;
}
async function runSelectedItemAction(action) {
  const item = getSelectedListItem();
  if(!item) return false;
  try {
    if(action === 'view') {
      const href = item.dataset.viewHref || item.dataset.href || item.getAttribute('data-href') || item.querySelector('a[href]')?.getAttribute('href');
      if(href) location.href = href;
      else setGlobalStatus('warn', 'Keine Detailansicht hinterlegt', 100, 'Keine Detailansicht');
      return false;
    }
    if(action === 'edit') {
      const target = resolveTargetElement(item.dataset.editTarget, item);
      if(target) {
        target.style.display = target.style.display === 'none' || !target.style.display ? 'block' : 'none';
        setGlobalStatus('ok', 'Bearbeiten umgeschaltet', 100, 'Keine Fehler');
      } else if(item.dataset.editUrl) {
        location.href = item.dataset.editUrl;
      } else {
        setGlobalStatus('warn', 'Keine Bearbeiten-Aktion hinterlegt', 100, 'Keine Bearbeiten-Aktion');
      }
      return false;
    }
    if(action === 'save') {
      const form = resolveTargetElement(item.dataset.saveTarget, item) || resolveTargetElement(item.dataset.editTarget, item)?.querySelector('form');
      if(form && form.requestSubmit) form.requestSubmit();
      else if(form) { if(!window.pdhImage || window.pdhImage.checkForm(form)) form.submit(); }
      else setGlobalStatus('warn', 'Kein Formular zum Speichern gefunden', 100, 'Kein Formular');
      return false;
    }
    if(action === 'cancel') {
      const target = resolveTargetElement(item.dataset.cancelTarget || item.dataset.editTarget, item);
      if(target) {
        target.style.display = 'none';
        setGlobalStatus('ok', 'Abgebrochen', 100, 'Keine Fehler');
      } else {
        setGlobalStatus('warn', 'Keine Abbrechen-Aktion hinterlegt', 100, 'Keine Abbrechen-Aktion');
      }
      return false;
    }
    if(action === 'copy') {
      if(await postSelectedAction(item, 'copy')) return false;
      const text = item.dataset.copyText || item.dataset.title || item.textContent;
      if(navigator.clipboard && text) {
        await navigator.clipboard.writeText(text.trim());
        setGlobalStatus('ok', 'In Zwischenablage kopiert', 100, 'Keine Fehler');
      } else {
        setGlobalStatus('warn', 'Keine Kopieren-Aktion hinterlegt', 100, 'Keine Kopieren-Aktion');
      }
      return false;
    }
    if(action === 'refresh') {
      location.reload();
      return false;
    }
    // Erledigen von Vorgaengen: immer ueber den Abschluss-Assistenten
    if(action === 'done' && item.dataset.complete) {
      const [type, id] = item.dataset.complete.split(':');
      pdhComplete(type, id);
      return false;
    }
    if(['analyze','done','activate','deactivate','delete','start','stop'].includes(action)) {
      return await postSelectedAction(item, action);
    }
    setGlobalStatus('warn', 'Aktion nicht hinterlegt: ' + action, 100, 'Unbekannte Aktion');
  } catch(err) {
    showGlobalError('Aktion fehlgeschlagen', err.message || String(err));
  }
  return false;
}
document.addEventListener('click', (event) => {
  const item = event.target.closest('[data-selectable]');
  if(!item) return;
  if(event.target.closest('button,input,select,textarea,label,.widget-icon-toolbar,[data-ignore-select]')) return;
  const link = event.target.closest('a[href]');
  if(link && item.contains(link)) event.preventDefault();
  markSelectedListItem(item);
});
document.addEventListener('dblclick', (event) => {
  const item = event.target.closest('[data-selectable]');
  if(!item || event.target.closest('button,input,select,textarea,label,[data-ignore-select]')) return;
  const link = event.target.closest('a[href]');
  if(link && item.contains(link)) event.preventDefault();
  markSelectedListItem(item);
  runSelectedItemAction('view');
});
document.addEventListener('DOMContentLoaded', () => {
  if(!pdhStatus.message) setGlobalStatus('ok', 'Bereit', 100, 'Keine Fehler');
});
// ── Aufklappbare Listenzeilen ────────────────────────────
// Einheitliche Bedienung aller Listen und Tabellen: Klick (oder Enter) auf eine
// Zeile mit data-rx klappt sie auf, darunter erscheinen die Aktionen. Attribute:
//   data-rx-view="/url"   Ansehen (Schnellansicht im Overlay)
//   data-rx-edit="/url"   Bearbeiten (öffnet den Datensatz); Doppelklick ebenso
//   data-rx-done="art:id" Fertigstellen über den Abschluss-Assistenten
//                         (data-rx-done-label / data-rx-done-icon ändern Text/Symbol)
//   data-rx-title, data-rx-desc  Titel bzw. Kurztext im aufgeklappten Bereich
//   <template class="rx-more"> in der Zeile: weitere, seitenspezifische Knöpfe
(function(){
  const IGNORE = 'a,button,input,select,textarea,label,summary,[data-rx-ignore],.win11-menu';
  function close(row){
    const p = row && row.nextElementSibling;
    if(p && p.classList.contains('rx-panel')) p.remove();
    if(row){ row.classList.remove('rx-open'); row.setAttribute('aria-expanded', 'false'); }
  }
  function btn(tag, cls, icon, label){
    const b = document.createElement(tag);
    b.className = 'btn btn-small ' + cls;
    if(tag === 'button') b.type = 'button';
    const i = document.createElement('i'); i.className = 'ti ' + icon;
    b.append(i, ' ' + label);
    return b;
  }
  // Ohne Recht bleibt der Knopf sichtbar, ist ausgegraut und nennt den Grund (nie ausgeblendet)
  function offBtn(icon, label){
    const b = btn('button', 'off', icon, label);
    b.setAttribute('aria-disabled', 'true');
    b.title = pdhT("Dafür fehlt dir das Recht");
    return b;
  }
  // Vorgang mit Baustein (data-rx-feed="art:id", neuer Rahmen mit pdh-feed.js): dieselbe Aufklappfläche wie im
  // Leitstand (Infos | Meldungen, Reiter), die Zeile selbst ist der Wirt. Ohne pdh-feed.js (klassischer Rahmen) bleiben
  // die Knöpfe unten.
  function feedRef(row){
    const ref = row.dataset.rxFeed || '';
    return window.pdhFeed && /^[a-z_-]+:[A-Za-z0-9_-]+$/.test(ref) ? ref.split(':') : null;
  }
  function build(row){
    const d = row.dataset, box = document.createElement('div');
    box.className = 'rx-box';
    const title = d.rxTitle || '';
    if(d.rxDesc){ const p = document.createElement('div'); p.className = 'rx-desc'; p.textContent = d.rxDesc; box.appendChild(p); }
    if(d.rxView){
      const b = btn('button', '', 'ti-eye', pdhT("Ansehen"));
      b.addEventListener('click', () => openPdhFrame(d.rxView, title));
      box.appendChild(b);
    }
    if(d.rxEdit){
      const a = btn('a', '', 'ti-edit', pdhT("Bearbeiten"));
      a.href = d.rxEdit;
      box.appendChild(a);
    } else if(d.rxEditOff) box.appendChild(offBtn('ti-edit', pdhT("Bearbeiten")));
    if(d.rxDone){
      const [kind, id] = d.rxDone.split(':');
      const b = btn('button', 'cw-finish btn-primary', d.rxDoneIcon || 'ti-circle-check', d.rxDoneLabel || pdhT("Fertigstellen"));
      b.addEventListener('click', () => window.pdhComplete && window.pdhComplete(kind, id));
      box.appendChild(b);
    } else if(d.rxDoneOff) box.appendChild(offBtn(d.rxDoneIcon || 'ti-circle-check', d.rxDoneLabel || pdhT("Fertigstellen")));
    const more = row.querySelector('template.rx-more');
    if(more){
      const g = document.createElement('span'); g.className = 'grow'; box.appendChild(g);
      box.appendChild(more.content.cloneNode(true));
    }
    if(row.tagName === 'TR'){
      const tr = document.createElement('tr'), td = document.createElement('td');
      tr.className = 'rx-panel';
      td.colSpan = [...row.cells].reduce((n, c) => n + (c.colSpan || 1), 0);
      td.appendChild(box); tr.appendChild(td);
      return tr;
    }
    const div = document.createElement('div');
    div.className = 'rx-panel'; div.appendChild(box);
    return div;
  }
  function buildFeed(row, ref){
    const tr = row.tagName === 'TR';
    const host = document.createElement(tr ? 'td' : 'div');
    host.className = 'wa-exp';
    host.setAttribute('data-feed-host', '');
    host.setAttribute('aria-live', 'polite');
    if(!tr){ host.classList.add('rx-panel'); return {panel: host, host, ref}; }
    host.colSpan = [...row.cells].reduce((n, c) => n + (c.colSpan || 1), 0);
    const p = document.createElement('tr');
    p.className = 'rx-panel';
    p.appendChild(host);
    return {panel: p, host, ref};
  }
  function toggle(row){
    const wasOpen = row.classList.contains('rx-open');
    document.querySelectorAll('[data-rx].rx-open').forEach(close);
    if(wasOpen) return;
    const ref = feedRef(row), fp = ref ? buildFeed(row, ref) : null;
    const panel = fp ? fp.panel : build(row);
    row.after(panel);
    row.classList.add('rx-open');
    row.setAttribute('aria-expanded', 'true');
    if(fp) window.pdhFeed.open(fp.host, ref[0], ref[1], {layout: 'row'});
    if(window.htmx) htmx.process(panel);
    const first = panel.querySelector('button,a');
    if(first && row.matches(':focus')) first.focus();
  }
  function prepare(root){
    (root || document).querySelectorAll('[data-rx]:not([tabindex])').forEach(r => {
      r.tabIndex = 0;
      r.setAttribute('aria-expanded', 'false');
      if(!r.title) r.title = pdhT("Klicken zum Aufklappen") + (r.dataset.rxEdit ? pdhT(" · Doppelklick öffnet") : '');
    });
  }
  window.pdhRowsPrepare = prepare;
  document.addEventListener('click', e => {
    const row = e.target.closest('[data-rx]');
    if(!row || e.target.closest(IGNORE)) return;
    toggle(row);
  });
  document.addEventListener('dblclick', e => {
    const row = e.target.closest('[data-rx]');
    if(!row || e.target.closest(IGNORE) || !row.dataset.rxEdit) return;
    location.href = row.dataset.rxEdit;
  });
  document.addEventListener('keydown', e => {
    const row = e.target.closest && e.target.closest('[data-rx]');
    if(!row || e.target !== row || (e.key !== 'Enter' && e.key !== ' ')) return;
    e.preventDefault();
    toggle(row);
  });
  // Escape schließt die aufgeklappte Zeile (Fokus in der Zeile oder in ihrer Fläche) und gibt den Fokus zurück
  document.addEventListener('keydown', e => {
    if(e.key !== 'Escape' || e.defaultPrevented || (e.target.closest && e.target.closest('dialog'))) return;
    const t = e.target.closest ? e.target : null;
    const p = t && t.closest('.rx-panel');
    const row = p ? p.previousElementSibling : (t && t.closest('[data-rx].rx-open'));
    if(!row || !row.classList || !row.classList.contains('rx-open')) return;
    e.preventDefault();
    close(row);
    row.focus();
  });
  document.addEventListener('DOMContentLoaded', () => prepare());
  document.addEventListener('htmx:afterSwap', e => prepare(e.target));
})();
// Handshake: kurzer Puls, wenn ein Zähler seit dem letzten Abruf weitergezählt hat (handshake.gohtml)
window.pdhHS = window.pdhHS || {};
function pdhHandshakePulse(root){
  (root || document).querySelectorAll('[data-hs]').forEach(el => {
    const id = el.dataset.hs, c = el.dataset.count, prev = window.pdhHS[id];
    if(prev !== undefined && prev !== c){ el.classList.remove('hs-pulse'); void el.offsetWidth; el.classList.add('hs-pulse'); }
    window.pdhHS[id] = c;
  });
}
document.addEventListener('DOMContentLoaded', () => pdhHandshakePulse());
document.addEventListener('htmx:afterSwap', e => pdhHandshakePulse(e.target));
const pdhNativeFetch = window.fetch ? window.fetch.bind(window) : null;
if(pdhNativeFetch) {
  window.fetch = async function(input, init) {
    if(init && init.pdhQuiet) return pdhNativeFetch(input, init);
    setGlobalStatus('busy', pdhStatusWhat(document.activeElement, init && init.method));
    const seq = ++pdhReqSeq;
    try {
      const response = await pdhNativeFetch(input, init);
      const head = response.headers.get('X-PDH-Error');
      const gone = response.redirected && pdhLoggedOut(response.url);
      const counts = pdhAuthSeen(seq, gone, response.ok);
      if(gone) { if(counts && !pdhSaverQuiet()) pdhShowRefusal(401); /* sonst alt: eine neuere Anfrage ist schon gelungen */ }
      else if(response.ok && !head) {
        const note = pdhNoticeText(response.headers.get('X-PDH-Notice'));
        if(note) pdhShowNotice(note);
        else setGlobalStatus('ok', 'Fertig', 100, 'Keine Fehler');
      }
      else {
        // meldet der Aufrufer selbst schneller etwas, bleibt seine Meldung stehen
        const said = pdhStatus.said, type = response.headers.get('content-type');
        pdhReadSome(response).then(text => {
          const gone401 = pdhGone401(response.status, type, text, head);
          if(gone401 && !pdhAuthSeen(seq, true, false)) return; // alte Abmeldung
          if(gone401 && pdhSaverQuiet()) return; // Bildschirmschoner: absichtlich abgemeldet
          if(pdhStatus.said === said) pdhShowRefusal(response.status, type, text, head, response.status === 409 && response.headers.get('X-PDH-Spiegel'));
        });
      }
      return response;
    } catch(err) {
      showGlobalError('Netzwerkfehler', err.message || String(err));
      throw err;
    }
  };
}
// Hintergrund-Abfragen (hx-trigger „every …“, Nachladen beim Öffnen) zeigen keinen Balken
function pdhHtmxQuiet(event) {
  const elt = event.detail && event.detail.elt;
  const trig = elt && elt.getAttribute ? (elt.getAttribute('hx-trigger') || '') : '';
  return /every|load|revealed|intersect/.test(trig) && !(event.detail.requestConfig && event.detail.requestConfig.triggeringEvent && event.detail.requestConfig.triggeringEvent.isTrusted);
}
document.body.addEventListener('htmx:beforeRequest', (event) => {
  if(pdhHtmxQuiet(event)) {
    if(pdhAuthGone && /every/.test(event.detail.elt.getAttribute('hx-trigger'))) {
      if(Date.now() - pdhProbeAt < 60000) { event.preventDefault(); return; }
      pdhProbeAt = Date.now(); // diese darf als Probe durch
    }
    if(event.detail.xhr) event.detail.xhr.pdhSeq = ++pdhReqSeq;
    return;
  }
  if(event.detail.xhr) event.detail.xhr.pdhSeq = ++pdhReqSeq;
  const verb = event.detail.requestConfig ? event.detail.requestConfig.verb : 'get';
  setGlobalStatus('busy', pdhStatusWhat(event.detail.elt, verb));
});
document.body.addEventListener('htmx:xhr:progress', (event) => {
  if(event.detail && event.detail.lengthComputable && event.detail.total > 0) pdhStatusProgress(event.detail.loaded / event.detail.total * 95);
});
// Anmeldung abgelaufen: Die Antwort ist der Leitstand. Nichts davon einsetzen, und die Anfrage gilt als
// gescheitert (event.detail.successful) – Vorlagen laden dann nicht neu und melden keinen Erfolg.
document.body.addEventListener('htmx:beforeSwap', (event) => {
  const d = event.detail;
  if(d && d.xhr && pdhLoggedOut(d.xhr.responseURL)) { d.shouldSwap = false; d.isError = true; }
});
document.body.addEventListener('htmx:afterRequest', (event) => {
  const xhr = event.detail && event.detail.xhr, head = xhr && xhr.getResponseHeader('X-PDH-Error');
  const gone = !!xhr && (pdhLoggedOut(xhr.responseURL) || pdhGone401(xhr.status, xhr.getResponseHeader('Content-Type'), xhr.responseText, head));
  const counts = !!xhr && pdhAuthSeen(xhr.pdhSeq || 0, gone, xhr.status >= 200 && xhr.status < 400);
  if(gone && !counts) { /* alte Abmeldung: eine neuere Anfrage ist schon gelungen – nichts melden */ }
  else if(gone && pdhSaverQuiet()) { /* Bildschirmschoner: absichtlich abgemeldet – nichts melden */ }
  else if(xhr && xhr.status === 403 && event.detail.elt && event.detail.elt.hasAttribute && event.detail.elt.hasAttribute('data-quiet-denied')) { /* leise: Status anderer Anfragen nicht anfassen */ }
  else if(xhr && pdhLoggedOut(xhr.responseURL)) pdhShowRefusal(401);
  else if(xhr && (xhr.status >= 400 || head)) {
    pdhShowRefusal(xhr.status, xhr.getResponseHeader('Content-Type'), xhr.responseText, head, xhr.status === 409 && xhr.getResponseHeader('X-PDH-Spiegel'));
    // Ablehnung mit X-PDH-Error (unter htmx auch mit 200, damit der Satz im Baustein steht): die
    // after-request-Handler der Vorlage (hx-on::after-request, z. B. Neuladen) laufen nicht – sonst wäre der
    // Satz gleich wieder weg. htmx schickt htmx:after-request nur, wenn htmx:afterRequest nicht abgebrochen ist.
    if(head) event.preventDefault();
  }
  else {
    const note = xhr ? pdhNoticeText(xhr.getResponseHeader('X-PDH-Notice')) : '';
    if(note) pdhShowNotice(note);
    else if(!pdhHtmxQuiet(event)) setGlobalStatus('ok', 'Fertig', 100, 'Keine Fehler');
  }
});
// normale Formulare und Seitenwechsel: Balken läuft, bis die neue Seite da ist
document.addEventListener('submit', (event) => {
  window.setTimeout(() => {
    const f = event.target;
    if(event.defaultPrevented || !f || f.target === '_blank' || f.hasAttribute('hx-post') || f.hasAttribute('hx-get')) return;
    setGlobalStatus('busy', pdhStatusWhat(event.submitter || f, f.method));
  }, 0);
});
window.addEventListener('pageshow', (event) => { if(event.persisted) setGlobalStatus('ok', 'Bereit', 0, 'Keine Fehler'); });
// Hinweis der vorigen Seite (pdhRememberNote, pdh-frame.js vor dem Neuladen): einmal zeigen, dann vergessen –
// nur wenn er frisch ist (höchstens pdhNoteTTL alt); alte Form ohne Zeitpunkt nie
try {
  const pdhNoteRaw = window.sessionStorage.getItem('pdh_frame_note');
  if(pdhNoteRaw !== null) {
    window.sessionStorage.removeItem('pdh_frame_note');
    let pdhNote = '';
    try {
      const v = JSON.parse(pdhNoteRaw), age = Date.now() - Number(v && v.t);
      if(v && typeof v.m === 'string' && age >= 0 && age <= pdhNoteTTL) pdhNote = v.m;
    } catch(e) { /* kein Zeitpunkt: verfallen */ }
    if(pdhNote) window.addEventListener('load', () => setGlobalStatus('ok', pdhNote));
  }
} catch(e) { /* ohne Speicher kein Hinweis */ }
document.body.addEventListener('htmx:responseError', (event) => {
  const xhr = event.detail && event.detail.xhr;
  // Nachgeladene Teile, die ohne Recht leise abgelehnt werden (z. B. Historie): Hinweis statt Fehlermeldung
  const elt = event.detail && event.detail.elt;
  if(xhr && xhr.status === 403 && elt && elt.hasAttribute && elt.hasAttribute('data-quiet-denied')) { const note = document.createElement('div'); note.style.cssText = 'font-size:12px;color:var(--muted);padding:8px 0'; note.textContent = elt.getAttribute('data-quiet-denied'); elt.replaceChildren(note); }
  // den Grund der Ablehnung zeigt htmx:afterRequest
});
document.body.addEventListener('htmx:sendError', () => showGlobalError('HTMX-Sendefehler', 'Anfrage konnte nicht gesendet werden'));
window.addEventListener('error', (event) => showGlobalError('JavaScript-Fehler', event.message || 'Unbekannter Fehler'));
window.addEventListener('unhandledrejection', (event) => showGlobalError('Promise-Fehler', event.reason && event.reason.message ? event.reason.message : String(event.reason || 'Unbekannter Fehler')));

// Copilot in der Seitenleiste: auf einer Stoerung mit deren Kontext, sonst allgemein
async function sendCop() {
  const input = document.getElementById('cop-in');
  const q = input.value.trim();
  if(!q) return;
  const msgs = document.getElementById('cop-msgs');
  const add = (cls, text, style) => { const d = document.createElement('div'); d.className = cls; if(style) d.style.cssText = style; d.textContent = text; msgs.appendChild(d); msgs.scrollTop = msgs.scrollHeight; return d; };
  add('cop-q', 'Du: ' + q);
  input.value = '';
  const wait = add('cop-a', 'Copilot denkt nach …', 'color:var(--muted)');
  try{
    const res = await fetch('/copilot/ask', {method: 'POST', credentials: 'same-origin', body: new URLSearchParams({q, fault: PDH_BOOT.faultID, conn: PDH_BOOT.copilotConn, web: (document.getElementById('cop-web') || {}).checked ? '1' : ''})});
    const raw = await res.text();
    let j = {};
    try{ j = JSON.parse(raw); }catch(e){}
    wait.remove();
    if(!j.reply){
      // keine JSON-Antwort: meist Zeitlimit oder Fehlerseite eines Proxys davor
      let why = j.error;
      if(!why) why = 'HTTP ' + res.status + (res.status === 502 || res.status === 504 || res.status === 524
        ? ' – die Antwort kam nicht durch (Zeitlimit oder Proxy vor PDH). Details im Server-Protokoll unter „copilot“.'
        : (raw ? ' – ' + raw.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 160) : ''));
      add('cop-a', 'Copilot: ' + why, 'color:var(--red)');
    }
    else {
      // Antwort als Text; PDH-Pfade (/faults/…, /inventory/…) werden zu Links
      const a = add('cop-a', 'Copilot: ');
      String(j.reply).split(/(\/(?:faults|tickets|tasks|maintenance\/tasks|projects|infrastructure|inventory)\/[0-9a-fA-F-]{36})/).forEach(function(part, i){
        if(i % 2){ const l = document.createElement('a'); l.href = part; l.textContent = part; l.style.color = 'var(--accent)'; a.appendChild(l); }
        else a.appendChild(document.createTextNode(part));
      });
      if(j.sources && j.sources.length) add('cop-a', 'Aus dem PDH: ' + j.sources.filter((s, i, all) => all.indexOf(s) === i).join(', '), 'color:var(--muted);font-size:11px');
      if(j.links && j.links.length) copRenderLinks(msgs, j.links);
      if(j.proposal) copRenderProposal(msgs, j.proposal);
    }
  }catch(e){ wait.remove(); add('cop-a', 'Copilot nicht erreichbar: ' + e.message, 'color:var(--red)'); }
}

// Quellen aus dem Internet (Websuche des Copilot auf Verbindungsseiten)
function copRenderLinks(msgs, links) {
  const box = document.createElement('div');
  box.className = 'cop-links';
  box.appendChild(document.createTextNode('Quellen aus dem Internet:'));
  links.forEach(function(l){
    if(!l || !/^https?:\/\//i.test(l.url || '')) return;
    const a = document.createElement('a');
    a.href = l.url; a.target = '_blank'; a.rel = 'noopener noreferrer';
    a.textContent = l.title || l.url;
    box.appendChild(a);
  });
  msgs.appendChild(box);
}

// Änderungsliste des Copilot (copilot_mapping.go): Zeilen mit Haken, angelegt
// wird erst mit „Übernehmen“ (POST /copilot/proposals/{id}/apply).
function copRenderProposal(msgs, p) {
  const el = (tag, cls, text) => { const e = document.createElement(tag); if(cls) e.className = cls; if(text) e.textContent = text; return e; };
  const put = (text, mark, value) => (typeof window.pdhT === 'function' ? window.pdhT(text) : text).replace(mark, () => value);
  const card = el('div', 'cop-diff');
  card.appendChild(el('div', 'cop-diff-head', p.summary || 'Vorschlag'));
  const rows = p.rows || [];
  const usable = r => r.valid && !r.applied && (r.op === 'add' || r.op === 'change');
  const nAdd = rows.filter(r => usable(r) && r.op === 'add').length;
  const nChg = rows.filter(r => usable(r) && r.op === 'change').length;
  card.appendChild(el('div', 'cop-diff-count', '+' + nAdd + ' neu · ~' + nChg + ' geändert'));
  const boxes = [];
  rows.forEach(function(r, i){
    const row = el('div', 'cop-diff-row');
    let sign = '–', cls = '', state = '';
    if(r.op === 'keep'){ sign = '='; state = 'unverändert'; }
    else if(r.op === 'delete'){ sign = '✕'; state = 'löschen – bitte von Hand'; }
    else if(!r.valid && !r.applied){ state = 'wird nicht angefasst'; }
    else if(r.op === 'add'){ sign = '+'; cls = 'add'; }
    else { sign = '~'; cls = 'chg'; }
    if(usable(r)){
      const cb = document.createElement('input');
      cb.type = 'checkbox'; cb.checked = true; cb.dataset.i = i;
      cb.setAttribute('aria-label', 'Zeile ' + (i + 1) + ' übernehmen');
      row.appendChild(cb); boxes.push(cb);
    } else { row.classList.add('off'); row.appendChild(el('span', 'nobox')); }
    row.appendChild(el('span', 'cop-diff-sign' + (cls ? ' ' + cls : ''), sign));
    const body = el('div', 'cop-diff-body');
    const what = p.direction === 'export' ? (r.field || '') : (r.name || '');
    body.appendChild(el('div', '', (r.label || '') + (r.asset ? ' → ' + r.asset : '') + (what ? ' · ' + what : '')));
    if(r.formula_old){ // Fassung einer Messstelle (energy_copilot.go): bisher und neu untereinander
      body.appendChild(el('div', 'm', put('bisher: {f}', '{f}', r.formula_old)));
      body.appendChild(el('div', 'new', put('neu: {f}', '{f}', r.formula)));
    } else if(r.formula) body.appendChild(el('div', 'm', '= ' + r.formula));
    if(r.probe) body.appendChild(el('div', 'm', 'Probe mit den Werten von jetzt: ' + r.probe));
    if(r.valid_from) body.appendChild(el('div', 'm', r.valid_from_old && r.valid_from_old !== r.valid_from
      ? put('gültig ab {d} (bisher {alt})', '{d}', r.valid_from).replace('{alt}', r.valid_from_old) : put('gültig ab {d}', '{d}', r.valid_from)));
    if(r.valid_until) body.appendChild(el('div', 'm', put('gilt bis {d}, dann kommt die nächste geplante Fassung', '{d}', r.valid_until)));
    (r.lines || []).forEach(l => body.appendChild(el('div', 'm', l))); // eigene ESPPDH-Vorlage (esppdh_copilot.go)
    if(r.note) body.appendChild(el('div', 'm', r.note));
    if(r.reason) body.appendChild(el('div', 'm', r.reason));
    if(state) body.appendChild(el('div', 'm', state));
    if(r.applied) body.appendChild(el('div', 'm', 'schon übernommen'));
    if(r.problem && r.op !== 'delete') body.appendChild(el('div', 'p', r.problem));
    if(r.url && /^https?:\/\//i.test(r.url)){
      const a = el('a', '', 'Quelle'); a.href = r.url; a.target = '_blank'; a.rel = 'noopener noreferrer';
      body.appendChild(a);
    }
    row.appendChild(body);
    card.appendChild(row);
  });
  const foot = el('div', 'cop-diff-foot');
  const btn = el('button', 'cop-btn', 'Übernehmen');
  btn.type = 'button';
  btn.disabled = !boxes.length;
  const res = el('div', 'cop-diff-res', boxes.length ? 'Noch ist nichts angelegt.' : 'Nichts zu übernehmen.');
  btn.addEventListener('click', async function(){
    const picked = boxes.filter(b => b.checked && !b.disabled).map(b => b.dataset.i);
    if(!picked.length){ res.textContent = 'Bitte mindestens eine Zeile auswählen.'; return; }
    btn.disabled = true;
    res.textContent = 'Wird übernommen …';
    try{
      const r = await fetch('/copilot/proposals/' + encodeURIComponent(p.id) + '/apply', {method: 'POST', credentials: 'same-origin', headers: csrfHeaders(), body: new URLSearchParams({rows: picked.join(',')})});
      let j = {};
      try{ j = await r.json(); }catch(e){}
      res.replaceChildren();
      if(!r.ok || j.error){ res.appendChild(el('div', 'p', j.error || ('HTTP ' + r.status))); btn.disabled = false; return; }
      const parts = [(j.created || 0) + ' angelegt', (j.changed || 0) + ' geändert'];
      if(j.skipped) parts.push(j.skipped + ' schon vorhanden');
      res.appendChild(el('div', '', parts.join(', ') + '.'));
      const failed = {};
      (j.errors || []).forEach(function(e){ failed[e.index] = true; res.appendChild(el('div', 'p', (e.index >= 0 ? 'Zeile ' + (e.index + 1) + ': ' : '') + e.error)); });
      boxes.forEach(function(b){ if(picked.indexOf(b.dataset.i) >= 0 && !failed[b.dataset.i]){ b.checked = false; b.disabled = true; } });
      const again = el('a', '', 'Seite neu laden');
      again.href = '#';
      again.addEventListener('click', function(ev){ ev.preventDefault(); location.reload(); });
      res.appendChild(again);
      btn.disabled = !boxes.some(b => !b.disabled);
    }catch(e){ res.replaceChildren(el('div', 'p', 'Nicht erreichbar: ' + e.message)); btn.disabled = false; }
  });
  foot.appendChild(btn);
  foot.appendChild(res);
  card.appendChild(foot);
  msgs.appendChild(card);
  msgs.scrollTop = Math.max(0, card.offsetTop - msgs.offsetTop - 4); // Anfang der Liste zeigen, nicht das Ende
}

// ── Copilot-Vorschläge zu aktiven Störungen und Tickets (copilot_suggest.go) ──
// Auf der Detailseite (CopilotRef) und im Behebungs-Assistenten lädt die
// Seitenleiste automatisch Dopplungen, bewährte Lösungen und Ersatzteile aus der
// Datensammlung. Solange sie ungelesen sind, blinkt der Copilot-Reiter gelb.
(function(){
  const PAGE_REF = PDH_BOOT.copilotRef;
  const cache = {};
  let shown = '', wizard = false;
  const KIND = {fault: 'Störung', ticket: 'Ticket'};
  function el(tag, cls, text){ const e = document.createElement(tag); if(cls) e.className = cls; if(text != null) e.textContent = text; return e; }
  function link(r){ const a = el('a', '', r.title); a.href = r.url; a.setAttribute('data-frame', ''); a.dataset.frameTitle = r.title; return a; }
  function pill(text, cls){ return el('span', 'cop-pill' + (cls ? ' ' + cls : ''), text); }
  function seenKey(ref, d){ return ref + '#' + d.duplicates.length + '/' + d.cases.map(c => c.id).join(','); }
  function isSeen(ref, d){ try{ return sessionStorage.getItem('pdh_cop_seen_' + ref) === seenKey(ref, d); }catch(e){ return false; } }
  function copilotVisible(){
    return !document.documentElement.classList.contains('sidebar-right-collapsed') && localStorage.getItem('pdh_context_tab') === 'copilot';
  }
  function setAlert(on){
    document.querySelectorAll('[data-context-tab="copilot"], .topbar-ctx, .topbar-cop').forEach(b => b.classList.toggle('cop-alert', on));
    const head = document.querySelector('#cw .cw-head');
    let btn = document.getElementById('cw-cop');
    const d = cache[shown];
    if(wizard && head && d && d.count){
      if(!btn){
        btn = el('button', 'cw-cop'); btn.type = 'button'; btn.id = 'cw-cop';
        btn.addEventListener('click', () => activateContextTab('copilot', {keepOpen: true}));
        head.appendChild(btn);
      }
      btn.replaceChildren(el('i', 'ti ti-bulb'), document.createTextNode(' Copilot: ' + d.count + (d.count === 1 ? ' Vorschlag' : ' Vorschläge') + ' aus euren Daten'));
      btn.style.display = '';
      btn.style.animation = on ? '' : 'none';
    } else if(btn) btn.style.display = 'none';
  }
  function render(ref){
    const box = document.getElementById('cop-suggest');
    const d = cache[ref];
    shown = ref;
    if(!box) return;
    box.replaceChildren();
    if(!d || !d.count && !d.parts.length){ box.hidden = true; setAlert(false); return; }
    box.hidden = false;
    const [kind] = ref.split(':');
    if(d.duplicates.length){
      box.appendChild(el('h4', 'warn', '⚠ Mögliche Dopplung – gibt es schon'));
      d.duplicates.forEach(x => {
        const c = el('div', 'cop-card dup');
        c.append(el('span', 'm', KIND[x.type] + ' · '), link(x), pill(x.percent + ' %'));
        c.appendChild(el('div', 'm', [x.status, x.infra, x.same_asset ? 'gleiche Anlage' : ''].filter(Boolean).join(' · ')));
        box.appendChild(c);
      });
    }
    if(d.cases.length){
      box.appendChild(el('h4', '', '💡 Bewährte Lösungen'));
      d.cases.forEach(x => {
        const c = el('div', 'cop-card');
        c.append(el('span', 'm', KIND[x.type] + ' · '), link(x), pill(x.percent + ' %'));
        if(x.count > 1) c.appendChild(pill(x.count + '× so gelöst', 'g'));
        if(x.same_asset) c.appendChild(pill('gleiche Anlage'));
        else if(x.infra) c.appendChild(el('div', 'm', x.infra));
        if(x.root_cause){ c.appendChild(el('div', 'l', 'Ursache')); c.appendChild(el('div', '', x.root_cause)); }
        if(x.resolution){ c.appendChild(el('div', 'l', 'Lösung')); c.appendChild(el('div', '', x.resolution)); }
        if(x.actions.length){ c.appendChild(el('div', 'l', 'Maßnahmen')); const ul = el('ul'); x.actions.forEach(a => ul.appendChild(el('li', '', a))); c.appendChild(ul); }
        if(x.parts && x.parts.length){ c.appendChild(el('div', 'l', 'Ersatzteile')); c.appendChild(el('div', '', x.parts.join(', '))); }
        if(x.more.length){
          const m = el('div', 'm', 'auch: ');
          x.more.forEach((r, i) => { if(i) m.append(', '); m.appendChild(link(r)); });
          c.appendChild(m);
        }
        box.appendChild(c);
      });
    }
    if(d.parts.length){
      box.appendChild(el('h4', '', '📦 Oft benötigte Ersatzteile'));
      const c = el('div', 'cop-card');
      d.parts.forEach(p => {
        const row = el('div');
        row.append(link({title: p.name, url: p.url}), el('span', 'm', ' ' + p.number + ' · in ' + p.cases + (p.cases === 1 ? ' Fall' : ' Fällen')));
        row.appendChild(pill('Bestand ' + (Math.round(p.stock * 1000) / 1000).toLocaleString('de-DE') + (p.unit ? ' ' + p.unit : ''), p.stock > 0 ? 'g' : 'r'));
        c.appendChild(row);
      });
      box.appendChild(c);
    }
    box.appendChild(el('div', 'm', 'Vorschläge aus euren Daten – ' + (kind === 'ticket' ? 'Tickets' : 'Störungen') + ' und Tickets mit ähnlicher Beschreibung. Für Details unten fragen.'));
    setAlert(d.count > 0 && !(copilotVisible() || isSeen(ref, d)));
  }
  async function load(ref){
    if(!cache[ref]){
      const [type, id] = ref.split(':');
      try{
        const res = await fetch('/copilot/suggest?type=' + encodeURIComponent(type) + '&id=' + encodeURIComponent(id), {credentials: 'same-origin', pdhQuiet: true}); // im Hintergrund: ohne Recht kein Fehler in der Statusleiste
        if(!res.ok) return;
        const d = await res.json();
        if(!d || !d.active) return;
        cache[ref] = d;
      }catch(e){ return; }
    }
    render(ref);
  }
  // gelesen: Copilot-Reiter geöffnet
  window.pdhCopilotSeen = function(){
    const d = cache[shown];
    if(d){ try{ sessionStorage.setItem('pdh_cop_seen_' + shown, seenKey(shown, d)); }catch(e){} }
    setAlert(false);
  };
  // Behebungs-Assistent: pdhCopilotFor(art, id, true) beim Öffnen, pdhCopilotFor(null) beim Schließen
  window.pdhCopilotFor = function(type, id){
    if(!type){
      wizard = false;
      document.documentElement.classList.remove('cop-raise');
      if(PAGE_REF && cache[PAGE_REF]) render(PAGE_REF); else setAlert(false);
      return;
    }
    if(!KIND[type]) return;
    wizard = true;
    document.documentElement.classList.add('cop-raise');
    const ref = type + ':' + id;
    try{ sessionStorage.removeItem('pdh_cop_seen_' + ref); }catch(e){} // in der Behebung erneut hinweisen
    load(ref);
  };
  if(PAGE_REF){
    if(document.readyState === 'loading') document.addEventListener('DOMContentLoaded', () => load(PAGE_REF)); else load(PAGE_REF);
  }
})();

// Sortable bei Bedarf nachladen (Board, Abgleich-Regeln): cb läuft, sobald window.Sortable da ist.
window.pdhLoadSortable = function (url, cb) {
  if (window.Sortable) { cb(); return; }
  var boot = window.PDH_BOOT || {};
  url = url || boot.sortableURL;
  if (!url) return;
  var s = document.querySelector('script[data-pdh-sortable]');
  if (!s) {
    s = document.createElement('script');
    s.src = url;
    s.setAttribute('data-pdh-sortable', '');
    document.head.appendChild(s);
  }
  s.addEventListener('load', function () { if (window.Sortable) cb(); });
};

// Archivierter Vorgang (0.82.102, Vorlage „rec-archived“): Felder und Knöpfe der Reiter nur
// lesen – auch in nachgeladenen Bausteinen (Maßnahmen, Kommentare, Feldsätze …) und in
// Listen, die ein Skript per fetch zeichnet (Ersatzteile): ein MutationObserver sperrt alles,
// was neu in die Reiter kommt. Die Historie bleibt bedienbar (Sortieren, Weitere laden);
// [data-archive-keep] bleibt frei (Zurückholen, Drucken).
// Der Server sperrt ohnehin jeden Schreibweg (archive_guard.go).
(function () {
  'use strict';
  var SEL = '.rec-pane input, .rec-pane select, .rec-pane textarea, .rec-pane button, [data-save] button';
  function archived() { return !!document.querySelector('[data-rec-archived]'); }
  function lockEl(el) {
    if (el.closest('[data-pane="history"]') || el.closest('[data-archive-keep]')) return;
    el.disabled = true;
  }
  function lock(root) {
    if (!archived()) return;
    var r = root && root.querySelectorAll ? root : document;
    if (r.matches && r.matches(SEL)) lockEl(r);
    [].forEach.call(r.querySelectorAll(SEL), lockEl);
  }
  window.pdhArchiveLock = lock;
  function start() {
    lock(document);
    if (!archived() || !window.MutationObserver) return;
    new MutationObserver(function (list) {
      list.forEach(function (m) {
        [].forEach.call(m.addedNodes, function (n) { if (n.nodeType === 1) lock(n); });
      });
    }).observe(document.body, { childList: true, subtree: true });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
  document.addEventListener('htmx:afterSettle', function (e) { lock(e.target && e.target.closest ? (e.target.closest('.rec-pane') || document) : document); });
})();

// Aus dem Archiv zurückholen (0.82.102, record_reopen.go): das Fenster kommt vom Server
// (GET /records/{art}/{id}/reopen), wird als Dialog geöffnet und per fetch an dieselbe
// Adresse geschickt; danach zur Detailseite (Stillstand: Seite neu laden). Aufruf aus dem
// Menüband (pdh-frame.js, rec-reopen) und über Knöpfe mit data-reopen (beide Rahmen).
(function () {
  'use strict';
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var RE = /^\/records\/[a-z_]+\/[0-9a-fA-F-]{36}\/reopen$/;
  function errText(t, code) {
    try { var j = JSON.parse(t); if (j && j.error) return j.error; } catch (e) {}
    return (t || '').trim().slice(0, 300) || (T('Fehler') + ' ' + code);
  }
  function wire(d, url) {
    var form = d.querySelector('[data-reopen-form]'), msg = d.querySelector('[data-reopen-msg]');
    var statusBox = d.querySelector('[data-reopen-status]');
    var status = statusBox && statusBox.querySelector('select');
    // Status nur bei „Wieder öffnen“ – bei „Erledigt lassen“ ausgeblendet und gesperrt
    function sync() {
      var open = form.querySelector('input[name="mode"][value="open"]');
      var on = !!(open && open.checked);
      if (status) status.disabled = !on;
      if (statusBox) statusBox.hidden = !on;
    }
    form.addEventListener('change', sync);
    sync();
    d.querySelector('[data-reopen-close]').addEventListener('click', function () { d.close(); });
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      var btn = form.querySelector('button[type="submit"]');
      if (btn) btn.disabled = true;
      msg.textContent = '';
      fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'Accept': 'application/json' }, body: new URLSearchParams(new FormData(form)) })
        .then(function (r) { return r.text().then(function (t) { return { r: r, t: t }; }); })
        .then(function (x) {
          var j = null;
          try { j = JSON.parse(x.t); } catch (e) {}
          if (x.r.ok && j && j.success) {
            if (j.url && j.url.charAt(0) === '/' && j.url.charAt(1) !== '/') location.href = j.url; else location.reload();
            return;
          }
          msg.textContent = errText(x.t, x.r.status);
          if (btn) btn.disabled = false;
        })
        .catch(function () { msg.textContent = T('Nicht gespeichert'); if (btn) btn.disabled = false; });
    });
  }
  window.pdhReopen = function (url) {
    if (!RE.test(url || '')) return;
    fetch(url, { credentials: 'same-origin', headers: { 'HX-Request': 'true' } })
      .then(function (r) { return r.text().then(function (t) { return { r: r, t: t }; }); })
      .then(function (x) {
        var box = document.createElement('div');
        box.innerHTML = x.r.ok ? x.t : '';
        var d = box.querySelector('dialog[data-reopen-dlg]');
        if (!d || typeof d.showModal !== 'function') { window.alert(errText(x.t, x.r.status)); return; }
        document.body.appendChild(d);
        d.addEventListener('close', function () { d.remove(); });
        wire(d, url);
        d.showModal();
        var first = d.querySelector('input[name="mode"]:checked');
        if (first) first.focus();
      })
      .catch(function () { window.alert(T('Fehler')); });
  };
  // Wieder öffnen (record_open_again.go): erledigte, nicht archivierte Störung oder Aufgabe. Warum es
  // nicht ging, zeigt die Statusleiste von selbst (pdhShowRefusal).
  window.pdhOpenAgain = function (url, btn) {
    if (!/^\/records\/[a-z_]+\/[0-9a-fA-F-]{36}\/open-again$/.test(url || '') || (btn && btn.disabled)) return;
    if (btn) btn.disabled = true;
    fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .catch(function () { return null; })
      .then(function (j) {
        if (j && j.success && /^\/[^/]/.test(j.url || '')) location.href = j.url;
        else if (btn) btn.disabled = false;
      });
  };
  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-reopen],[data-open-again]') : null;
    if (!b) return;
    e.preventDefault();
    if (b.hasAttribute('data-open-again')) window.pdhOpenAgain(b.getAttribute('data-open-again'), b);
    else window.pdhReopen(b.getAttribute('data-reopen'));
  });
})();

// Kategorien (#) ein- und ausblenden (Vorgabe aus, je Browser gemerkt). Die Leisten werden
// nachgeladen, deshalb nach jedem htmx-Tausch den Zustand der Knöpfe nachführen.
(function () {
  var KEY = 'pdh_show_cats';
  function on() { return document.documentElement.classList.contains('show-cats'); }
  function mark() {
    var list = document.querySelectorAll('[data-cat-toggle]');
    for (var i = 0; i < list.length; i++) list[i].setAttribute('aria-pressed', on() ? 'true' : 'false');
  }
  try { if (localStorage.getItem(KEY) === '1') document.documentElement.classList.add('show-cats'); } catch (e) {}
  document.addEventListener('click', function (e) {
    if (!e.target.closest || !e.target.closest('[data-cat-toggle]')) return;
    document.documentElement.classList.toggle('show-cats');
    try { localStorage.setItem(KEY, on() ? '1' : ''); } catch (err) {}
    mark();
  });
  document.addEventListener('htmx:afterSettle', mark);
})();

// Nachgeladene Kacheln der Startseite: was nach dem Laden einzurichten ist, steht als data-dw-run an der Kachel.
// Ein Skript in der nachgeladenen Teilseite trägt eine fremde Nonce und stünde als „gesperrt“ im Sicherheitsbericht.
document.addEventListener('htmx:afterSettle', function (e) {
  var b = e.target;
  if (!b || !b.classList || !b.classList.contains('dw-body')) return;
  b.querySelectorAll('[data-dw-run]').forEach(function (el) {
    var name = el.dataset.dwRun;
    if (/^(pdhDashMount|pdhShiftGridBoot|pdhSitePlanWidget)$/.test(name) && typeof window[name] === 'function') window[name]();
  });
});

// PDH-Viewer: verknuepfte Datensaetze (data-frame) bzw. freigegebene
// externe Portale (data-frame-external) im Overlay statt Seitenwechsel.
// Strg/Cmd/Mittelklick oeffnen weiterhin normal im neuen Tab.
function openPdhFrame(href, title, external){
  closePdhFrame();
  const wrap = document.createElement('div');
  wrap.className = 'pdh-frame';
  wrap.id = 'pdh-frame';
  wrap.addEventListener('click', function(e){ if(e.target === wrap) closePdhFrame(); });
  const panel = document.createElement('div');
  panel.className = 'pdh-frame-panel';
  const head = document.createElement('div');
  head.className = 'pdh-frame-head';
  const t = document.createElement('div');
  t.className = 'pdh-frame-title';
  t.textContent = title || href;
  const btn = function(icon, label, fn){
    const b = document.createElement('button');
    b.type = 'button'; b.className = 'btn btn-small'; b.title = label;
    b.innerHTML = '<i class="ti '+icon+'"></i>';
    b.addEventListener('click', fn);
    return b;
  };
  const frame = document.createElement('iframe');
  frame.name = external ? 'pdh-external' : 'pdh-embed';
  if(external){
    frame.setAttribute('sandbox', 'allow-scripts allow-forms allow-same-origin allow-popups allow-popups-to-escape-sandbox allow-downloads');
    frame.setAttribute('referrerpolicy', 'no-referrer');
  }
  frame.src = href;
  head.appendChild(t);
  head.appendChild(btn('ti-arrows-maximize', 'Breite umschalten', function(){ panel.classList.toggle('wide'); }));
  head.appendChild(btn('ti-external-link', 'In neuem Tab öffnen', function(){
    let url = href;
    try { if(!external && frame.contentWindow) url = frame.contentWindow.location.href; } catch(e) {}
    window.open(url, '_blank', 'noopener');
  }));
  head.appendChild(btn('ti-x', 'Schließen', closePdhFrame));
  panel.appendChild(head);
  if(external){
    const hint = document.createElement('div');
    hint.className = 'pdh-frame-hint';
    hint.innerHTML = '<i class="ti ti-info-circle"></i> Externes Portal. Bleibt die Ansicht leer, verbietet der Anbieter die Einbettung – dann über <i class="ti ti-external-link"></i> in neuem Tab öffnen.';
    panel.appendChild(hint);
  }
  panel.appendChild(frame);
  wrap.appendChild(panel);
  document.body.appendChild(wrap);
}
function closePdhFrame(){
  const f = document.getElementById('pdh-frame');
  if(f) f.remove();
}
document.addEventListener('keydown', function(e){ if(e.key === 'Escape') closePdhFrame(); });

// Reiter der Stammdaten-Detailseiten (.rec-tab[data-tab] / .rec-pane[data-pane]);
// der aktive Reiter steht in ?tab=, damit Links und Ruecksprung ihn behalten.
function recTab(tab){
  const tabs = document.querySelectorAll('.rec-tab[data-tab]');
  if(!tabs.length) return;
  // alte Adressen: ?tab=work und ?tab=comments gibt es an Störung, Ticket und Aufgabe nicht mehr (Reiter Meldungen)
  if((tab === 'work' || tab === 'comments') && !document.querySelector('.rec-pane[data-pane="'+tab+'"]') && document.querySelector('.rec-pane[data-pane="msgs"]')) tab = 'msgs';
  if(!document.querySelector('.rec-pane[data-pane="'+tab+'"]')) tab = tabs[0].dataset.tab;
  tabs.forEach(t => t.classList.toggle('active', t.dataset.tab === tab));
  document.querySelectorAll('.rec-pane').forEach(p => p.classList.toggle('active', p.dataset.pane === tab));
  const u = new URL(location.href);
  u.searchParams.set('tab', tab); u.searchParams.delete('msg'); u.searchParams.delete('err');
  history.replaceState(null, '', u);
  // Menüband (Gruppe „Vorgang“) und Auswahl „Reiter“ im Baum folgen dem Wechsel.
  document.dispatchEvent(new CustomEvent('pdh:rectab', {detail: {tab: tab}}));
}
document.addEventListener('click', function(e){
  const t = e.target.closest('.rec-tab[data-tab]');
  if(t){ e.preventDefault(); recTab(t.dataset.tab); }
});
document.addEventListener('DOMContentLoaded', function(){
  if(document.querySelector('.rec-tab[data-tab]')) recTab(new URL(location.href).searchParams.get('tab') || '');
});

// ── Kontexthilfe: Handbuchkapitel zur aktuellen Seite ────
// Kapitel in /help tragen data-pages="<BaseData.Page …>"; ohne Treffer
// wird das allgemeine Kapitel "Arbeiten mit Datensaetzen" gezeigt.
// Hat die Seite Reiter (?tab=), geht ein Kapitel mit data-tabs="<Reiter …>" vor.
let pdhHelpLoaded = false;
function pdhHelpChapter(sections, page, tab){
  const has = (list, v) => !!v && (list || '').split(/\s+/).includes(v);
  const mine = sections.filter(s => has(s.dataset.pages, page));
  return mine.find(s => has(s.dataset.tabs, tab)) || mine.find(s => !s.dataset.tabs) || mine[0];
}
async function pdhLoadContextHelp(){
  const box = document.getElementById('ctx-help');
  if(!box || pdhHelpLoaded) return;
  pdhHelpLoaded = true;
  try {
    const res = await fetch('/help?fragment=1', {credentials: 'same-origin'});
    if(!res.ok) throw new Error('HTTP ' + res.status);
    const doc = new DOMParser().parseFromString(await res.text(), 'text/html');
    const page = box.dataset.page;
    const sections = [...doc.querySelectorAll('section[data-pages]')];
    const tab = new URL(location.href).searchParams.get('tab') || '';
    const sec = pdhHelpChapter(sections, page, tab) || doc.getElementById('records') || sections[0];
    if(!sec) throw new Error('kein Kapitel');
    // Anleitungen zum offenen Reiter stehen vor dem übrigen Kapitel
    const own = tab ? [...sec.querySelectorAll('[data-tabs]')].filter(e => e.dataset.tabs.split(/\s+/).includes(tab)) : [];
    const head = sec.querySelector('h2');
    if(head) head.after(...own);
    // Styles und SVG-Definitionen der Illustrationen mitnehmen
    const extras = [...doc.querySelectorAll('style'), ...doc.querySelectorAll('body > svg')].map(e => e.outerHTML).join('');
    box.innerHTML = extras + sec.innerHTML;
    if(typeof initAttachmentGalleries === 'function') initAttachmentGalleries();
    const link = document.getElementById('ctx-help-chapter');
    if(link) link.href = '/help#' + ((own.find(e => e.id) || sec).id);
    // Kapitel-interne Links (#…) ins Handbuch umleiten
    box.querySelectorAll('a[href^="#"]').forEach(a => a.href = '/help' + a.getAttribute('href'));
  } catch(e){ pdhHelpLoaded = false; box.textContent = 'Hilfe konnte nicht geladen werden (' + e.message + ').'; }
}

// ── Zurueck zur vorherigen Seite ─────────────────────────
// Pro Browser-Tab (sessionStorage) wird der Seitenverlauf gefuehrt; Zurueck-
// Knoepfe (Pfeil links / "Zurück" / data-back) springen zur vorherigen ANDEREN
// Seite. Reiterwechsel, Speichern (Redirect auf dieselbe Seite) und Meldungen
// zaehlen nicht als eigener Schritt. Ohne Vorgaenger gilt das feste href.
(function(){
  if(document.documentElement.classList.contains('pdh-embedded')) return;
  const KEY = 'pdh_nav';
  let stack = [];
  try { stack = JSON.parse(sessionStorage.getItem(KEY) || '[]'); } catch(e) { stack = []; }
  const clean = location.search.replace(/([?&])(msg|err)=[^&]*/g, '$1').replace(/[?&]+$/, '').replace('?&', '?');
  const here = {p: location.pathname, u: location.pathname + clean, t: document.title.replace(/^PDH – /, '')};
  const last = stack[stack.length - 1];
  if(last && last.p === here.p) { last.u = here.u; last.t = here.t; }
  else if(stack.length > 1 && stack[stack.length - 2].p === here.p) { stack.pop(); stack[stack.length - 1].u = here.u; } // Browser-Zurueck
  else { stack.push(here); if(stack.length > 40) stack = stack.slice(-40); }
  const save = () => { try { sessionStorage.setItem(KEY, JSON.stringify(stack)); } catch(e) {} };
  save();
  // aktuellen Reiter (?tab=) im Verlauf mitfuehren, damit "zurueck" dort landet
  window.addEventListener('pagehide', () => {
    const top = stack[stack.length - 1];
    if(top && top.p === location.pathname) { top.u = location.pathname + location.search.replace(/([?&])(msg|err)=[^&]*/g, '$1').replace(/[?&]+$/, '').replace('?&', '?'); save(); }
  });
  function previous(){
    for(let i = stack.length - 2; i >= 0; i--) if(stack[i].p !== here.p) return i;
    return -1;
  }
  const isBack = a => a && a.tagName === 'A' && (a.hasAttribute('data-back') || a.getAttribute('aria-label') === 'Zurück' ||
    (a.classList.contains('btn-icon') && a.querySelector('i.ti-arrow-left')));
  document.addEventListener('click', e => {
    const a = e.target.closest('a');
    if(!isBack(a) || e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) return;
    const i = previous();
    if(i < 0) return; // kein Vorgaenger: festes Ziel
    e.preventDefault();
    const target = stack[i].u;
    stack = stack.slice(0, i + 1); save();
    location.href = target;
  });
  document.addEventListener('DOMContentLoaded', () => {
    const i = previous();
    if(i < 0) return;
    document.querySelectorAll('a').forEach(a => { if(isBack(a)) { a.title = 'Zurück zu: ' + stack[i].t; a.setAttribute('aria-label', 'Zurück'); } });
  });
})();

// "Im Chat teilen": aktuelle Seite (ohne embed-Parameter) an den Chat uebergeben
// Oeffnet den Chat in der rechten Seitenleiste im Teilen-Modus (Fallback: Chat-Seite).
function pdhShareToChat(){
  const path = location.pathname + location.search.replace(/[?&]embed=1/, '').replace(/[?&](msg|err)=[^&]*/g, '');
  const title = ((document.querySelector('.main h1') || {}).textContent || document.title.replace(/^PDH – /, '')).trim();
  if(window.pdhSideChat) { window.pdhSideChat.share(location.origin + path, title); return; }
  location.href = '/chat?share=' + encodeURIComponent(path) + '&title=' + encodeURIComponent(title);
}

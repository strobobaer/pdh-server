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

// Codes lesen: BarcodeDetector des Browsers (Chrome/Android, Edge; QR-Code und Strichcode), sonst jsQR
// (web/static/vendor/jsqr, erst bei Bedarf geladen; nur QR-Codes) – Safari auf iPhone und iPad hat keinen.
// Liefert {all, read(quelle)}; all: auch Strichcodes. null: gar nichts verfügbar.
async function pdhCodeReader(){
  if('BarcodeDetector' in window){
    try{
      const formats = await BarcodeDetector.getSupportedFormats();
      if(formats.includes('qr_code')){
        const detector = new BarcodeDetector({formats: formats});
        return {all: true, read: async src => { const c = await detector.detect(src); return c && c.length ? c[0].rawValue || '' : ''; }};
      }
    }catch(e){ /* weiter mit jsQR */ }
  }
  try{ await pdhLoadQR(); }catch(e){ return null; }
  return {all: false, read: async src => pdhReadQR(src)};
}
let pdhQRLoading = null;
function pdhLoadQR(){
  if(window.jsQR) return Promise.resolve();
  if(!pdhQRLoading) pdhQRLoading = new Promise((ok, fail) => {
    const sc = document.createElement('script');
    sc.src = PDH_BOOT.jsqrURL; sc.onload = ok;
    sc.onerror = () => { pdhQRLoading = null; sc.remove(); fail(new Error('jsQR')); };
    document.head.appendChild(sc);
  });
  return pdhQRLoading;
}
// Video: nur das mittlere Quadrat (dort liegt der Rahmen). Foto: ganzes Bild in zwei Größen, weil kleine Codes
// die feine und unscharfe die grobe Auflösung brauchen.
function pdhReadQR(src){
  const video = !!src.videoWidth, w = src.videoWidth || src.width, h = src.videoHeight || src.height;
  if(!w || !h) return '';
  const side = Math.min(w, h), sw = video ? side : w, sh = video ? side : h;
  const c = document.createElement('canvas'), g = c.getContext('2d', {willReadFrequently: true});
  for(const max of video ? [640] : [1600, 800]){
    const f = Math.min(1, max / Math.max(sw, sh));
    c.width = Math.round(sw * f); c.height = Math.round(sh * f);
    g.drawImage(src, (w - sw) / 2, (h - sh) / 2, sw, sh, 0, 0, c.width, c.height);
    const hit = jsQR(g.getImageData(0, 0, c.width, c.height).data, c.width, c.height, {inversionAttempts: video ? 'dontInvert' : 'attemptBoth'});
    if(hit && hit.data) return hit.data;
  }
  return '';
}
function pdhTypeCode(question){
  const typed = prompt(question);
  return typed ? typed.trim() : '';
}
// Code von einem Foto lesen. Ohne Treffer: Nummer abtippen lassen.
async function pdhReadBarcode(file){
  const reader = file ? await pdhCodeReader() : null;
  if(reader){
    try{
      const code = await reader.read(await createImageBitmap(file));
      if(code) return code;
    }catch(e){ /* weiter mit Eingabe */ }
    return pdhTypeCode(pdhT(reader.all ? 'Kein Code erkannt. Nummer unter dem Code eintippen:' : 'Kein QR-Code erkannt. Strichcodes kann dieser Browser nicht lesen – Nummer unter dem Code eintippen:'));
  }
  return pdhTypeCode(pdhT('Dieser Browser kann keine Codes lesen. Nummer unter dem Code eintippen:'));
}
async function scanBarcodeIntoInput(fileInput, targetInputId){
  const target = document.getElementById(targetInputId);
  if(!target || !fileInput.files || !fileInput.files.length) return;
  try{
    const code = await pdhReadBarcode(fileInput.files[0]);
    if(code){ target.value = code; target.dispatchEvent(new Event('input', {bubbles: true})); target.focus(); }
  }finally{ fileInput.value = ''; }
}
// Ersatzteil per Barcode öffnen (Ersatzteil-Liste → „Barcode“)
async function pdhBarcodeLookup(fileInput){
  if(!fileInput.files || !fileInput.files.length) return;
  try{
    const code = await pdhReadBarcode(fileInput.files[0]);
    if(code) location.href = '/inventory/lookup?code=' + encodeURIComponent(code);
  }finally{ fileInput.value = ''; }
}

// Widget „Scannen“ und Menüband „Scannen“: Live-Scan mit der Rückkamera, Treffer → /scan?code=…
// Ohne Kamera (http, nicht erlaubt, keine da): Foto aufnehmen und daraus lesen.
// Eine Seite kann ein eigenes Ziel angeben: data-scan-to="/seite?code=" am Foto-Feld.
function pdhScanDest(input){ return (input && input.getAttribute('data-scan-to')) || '/scan?code='; }
// pdhScanInput: Foto-Feld für Aufrufe ohne eigenes Feld (Menüband)
function pdhScanInput(){
  let el = document.getElementById('pdh-scan-photo');
  if(!el){
    el = document.createElement('input');
    el.type = 'file'; el.id = 'pdh-scan-photo'; el.accept = 'image/*'; el.hidden = true;
    el.setAttribute('capture', 'environment'); el.setAttribute('data-no-drop', ''); el.setAttribute('data-no-shrink', '');
    el.addEventListener('change', () => pdhScanPhoto(el));
    document.body.appendChild(el);
  }
  return el;
}
async function pdhScanLive(photoInput){
  photoInput = photoInput || pdhScanInput();
  if(document.querySelector('.pdh-scan-ov')) return;
  if(!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia){ photoInput.click(); return; }
  const ov = document.createElement('div');
  ov.className = 'pdh-scan-ov';
  ov.setAttribute('role', 'dialog'); ov.setAttribute('aria-modal', 'true'); ov.setAttribute('aria-label', pdhT('Code scannen'));
  ov.innerHTML = '<video playsinline muted></video><div class="pdh-scan-frame"></div><div class="pdh-scan-hint" role="status"></div>' +
    '<div class="pdh-scan-btns"><button type="button" class="btn" data-type></button><button type="button" class="btn" data-stop></button></div>';
  const hint = ov.querySelector('.pdh-scan-hint'), type = ov.querySelector('[data-type]'), cancel = ov.querySelector('[data-stop]');
  hint.textContent = pdhT('Kamera startet …'); type.textContent = pdhT('Nummer eintippen'); cancel.textContent = pdhT('Abbrechen');
  document.body.appendChild(ov);
  let done = false, stream = null;
  const key = e => { if(e.key === 'Escape'){ e.preventDefault(); stop(); } };
  const stop = () => {
    done = true;
    if(stream) stream.getTracks().forEach(t => t.stop());
    document.removeEventListener('keydown', key); window.removeEventListener('pagehide', stop); ov.remove();
  };
  const go = code => { stop(); location.href = pdhScanDest(photoInput) + encodeURIComponent(code); };
  cancel.onclick = stop;
  type.onclick = () => { const code = pdhTypeCode(pdhT('Nummer unter dem Code eintippen:')); if(code) go(code); };
  document.addEventListener('keydown', key); window.addEventListener('pagehide', stop);
  cancel.focus();
  // Foto statt Live-Bild: eigener Tipp, weil Safari die Kamera nur direkt auf einen Tipp hin öffnet
  const noLive = () => {
    if(done) return;
    if(stream) stream.getTracks().forEach(t => t.stop());
    hint.textContent = pdhT('Die Kamera ist nicht freigegeben. Erlaube sie in den Einstellungen des Browsers oder nimm ein Foto vom Code auf.');
    const photo = document.createElement('button');
    photo.type = 'button'; photo.className = 'btn btn-primary'; photo.textContent = pdhT('Foto aufnehmen');
    photo.onclick = () => { stop(); photoInput.click(); };
    type.before(photo); photo.focus();
  };
  const reading = pdhCodeReader();
  try{ stream = await navigator.mediaDevices.getUserMedia({video: {facingMode: 'environment', width: {ideal: 1280}, height: {ideal: 720}}, audio: false}); }
  catch(e){ noLive(); return; }
  if(done){ stream.getTracks().forEach(t => t.stop()); return; } // inzwischen abgebrochen
  const video = ov.querySelector('video');
  video.srcObject = stream;
  await video.play().catch(() => {});
  const reader = await reading;
  if(done) return;
  if(!reader){ noLive(); return; }
  hint.textContent = pdhT(reader.all ? 'QR-Code oder Barcode in den Rahmen halten' : 'QR-Code in den Rahmen halten');
  const tick = async () => {
    if(done) return;
    try{
      const code = await reader.read(video);
      if(done) return;
      if(code){ if(navigator.vibrate) navigator.vibrate(80); go(code); return; }
    }catch(e){ /* Bild noch nicht bereit */ }
    setTimeout(tick, 200);
  };
  tick();
}
async function pdhScanPhoto(fileInput){
  if(!fileInput.files || !fileInput.files.length) return;
  try{
    const code = await pdhReadBarcode(fileInput.files[0]);
    if(code) location.href = pdhScanDest(fileInput) + encodeURIComponent(code);
  }finally{ fileInput.value = ''; }
}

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
let pdhHelpLoaded = false;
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
    const sec = sections.find(s => (s.dataset.pages || '').split(/\s+/).includes(page)) || doc.getElementById('records') || sections[0];
    if(!sec) throw new Error('kein Kapitel');
    // Styles und SVG-Definitionen der Illustrationen mitnehmen
    const extras = [...doc.querySelectorAll('style'), ...doc.querySelectorAll('body > svg')].map(e => e.outerHTML).join('');
    box.innerHTML = extras + sec.innerHTML;
    if(typeof initAttachmentGalleries === 'function') initAttachmentGalleries();
    const link = document.getElementById('ctx-help-chapter');
    if(link) link.href = '/help#' + sec.id;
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

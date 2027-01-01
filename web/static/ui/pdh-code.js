// Codes scannen: Kamera, Foto und Eingabe. Auf allen Seiten des Rahmens und am Terminal (dort ohne PDH_BOOT: Texte
// deutsch, jsQR über data-jsqr am body).
function pdhCodeT(s){ return typeof pdhT === 'function' ? pdhT(s) : s; }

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
    sc.src = window.PDH_BOOT ? PDH_BOOT.jsqrURL : document.body.dataset.jsqr; sc.onload = ok;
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
async function pdhReadBarcode(file, only){
  const reader = file ? await pdhCodeReader() : null;
  const fail = () => { alert(pdhCodeT('Kein QR-Code erkannt. Bitte noch einmal versuchen.')); return ''; };
  if(reader){
    try{
      const code = await reader.read(await createImageBitmap(file));
      if(code) return code;
    }catch(e){ /* weiter mit Eingabe */ }
    if(only) return fail();
    return pdhTypeCode(pdhCodeT(reader.all ? 'Kein Code erkannt. Nummer unter dem Code eintippen:' : 'Kein QR-Code erkannt. Strichcodes kann dieser Browser nicht lesen – Nummer unter dem Code eintippen:'));
  }
  if(only) return fail();
  return pdhTypeCode(pdhCodeT('Dieser Browser kann keine Codes lesen. Nummer unter dem Code eintippen:'));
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
// Eine Seite kann ein eigenes Ziel angeben: data-scan-to="/seite?code=" am Foto-Feld. data-scan-fill="Kennung" schreibt den
// Code stattdessen in dieses Feld (Ereignisse input und pdh:scan) und bleibt auf der Seite. data-scan-only: Der Code hat
// keine Nummer zum Abtippen (Anmeldung am PC).
// Der QR-Code einer Anmeldung am PC („pdh-login:…“) geht immer als Formular an /am-pc-anmelden, nie in die Adresse: Der
// Server nimmt ihn nur von einer Seite des PDH an.
function pdhScanDest(input){ return (input && input.getAttribute('data-scan-to')) || '/scan?code='; }
function pdhScanField(input){ const id = input && input.getAttribute('data-scan-fill'); return id ? document.getElementById(id) : null; }
function pdhScanDone(input, code){
  const field = pdhScanField(input);
  if(!field && (input.hasAttribute('data-scan-only') || (/^\s*pdh-login:/.test(code) && !input.hasAttribute('data-scan-to')))){
    const form = document.createElement('form'), val = document.createElement('input');
    form.method = 'post'; form.action = '/am-pc-anmelden'; form.hidden = true;
    val.type = 'hidden'; val.name = 'code'; val.value = code;
    form.append(val); document.body.appendChild(form); form.submit();
    return;
  }
  if(!field){ location.href = pdhScanDest(input) + encodeURIComponent(code); return; }
  field.value = code; field.dispatchEvent(new Event('input', {bubbles: true})); field.dispatchEvent(new CustomEvent('pdh:scan', {bubbles: true})); field.focus();
  if(field.hasAttribute('data-scan-go')) field.form.submit(); // Suchfeld: gleich suchen
}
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
  ov.setAttribute('role', 'dialog'); ov.setAttribute('aria-modal', 'true'); ov.setAttribute('aria-label', pdhCodeT('Code scannen'));
  ov.innerHTML = '<video playsinline muted></video><div class="pdh-scan-frame"></div><div class="pdh-scan-hint" role="status"></div>' +
    '<div class="pdh-scan-btns"><button type="button" class="btn" data-type></button><button type="button" class="btn" data-stop></button></div>';
  const hint = ov.querySelector('.pdh-scan-hint'), type = ov.querySelector('[data-type]'), cancel = ov.querySelector('[data-stop]');
  hint.textContent = pdhCodeT('Kamera startet …'); type.textContent = pdhCodeT('Nummer eintippen'); cancel.textContent = pdhCodeT('Abbrechen');
  if(photoInput.hasAttribute('data-scan-only')) type.hidden = true;
  document.body.appendChild(ov);
  let done = false, stream = null;
  const key = e => { if(e.key === 'Escape'){ e.preventDefault(); stop(); } };
  const stop = () => {
    done = true;
    if(stream) stream.getTracks().forEach(t => t.stop());
    document.removeEventListener('keydown', key); window.removeEventListener('pagehide', stop); ov.remove();
  };
  const go = code => { stop(); pdhScanDone(photoInput, code); };
  const kiosk = document.documentElement.hasAttribute('data-pdh-terminal'); // dort gibt es keine Dateiauswahl
  cancel.onclick = stop;
  type.onclick = () => {
    const field = pdhScanField(photoInput);
    if(field){ stop(); field.focus(); return; }
    const code = pdhTypeCode(pdhCodeT('Nummer unter dem Code eintippen:')); if(code) go(code);
  };
  document.addEventListener('keydown', key); window.addEventListener('pagehide', stop);
  cancel.focus();
  // Foto statt Live-Bild: eigener Tipp, weil Safari die Kamera nur direkt auf einen Tipp hin öffnet
  const noLive = () => {
    if(done) return;
    if(stream) stream.getTracks().forEach(t => t.stop());
    if(kiosk){ hint.textContent = pdhCodeT('Die Kamera ist nicht freigegeben.'); return; }
    hint.textContent = pdhCodeT('Die Kamera ist nicht freigegeben. Erlaube sie in den Einstellungen des Browsers oder nimm ein Foto vom Code auf.');
    const photo = document.createElement('button');
    photo.type = 'button'; photo.className = 'btn btn-primary'; photo.textContent = pdhCodeT('Foto aufnehmen');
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
  hint.textContent = pdhCodeT(reader.all ? 'QR-Code oder Barcode in den Rahmen halten' : 'QR-Code in den Rahmen halten');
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
    const code = await pdhReadBarcode(fileInput.files[0], fileInput.hasAttribute('data-scan-only'));
    if(code) pdhScanDone(fileInput, code);
  }finally{ fileInput.value = ''; }
}

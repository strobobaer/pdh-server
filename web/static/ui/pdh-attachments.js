// Das Sitzungs-Cookie ist HttpOnly: Anfragen an denselben Ursprung tragen es selbst, kein Token im Skript.
function attachmentAuth(){ return {}; }
function escapeAttr(value){
  return String(value || '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
}
function attachmentCard(a, refType, refId){
  const name = escapeAttr(a.filename || 'Datei');
  const url = escapeAttr(a.url || ('/uploads/' + (a.filepath || '')));
  const isImage = !!a.is_image;
  const recordBadge = a.record_image ? '<span class="attachment-badge">Datensatzbild</span>' : '';
  // aus dem Internet uebernommene Dokumente: Art, Stand und Quelle
  const docLabel = ({datasheet: 'Datenblatt', manual: 'Benutzerhandbuch'})[a.doc_kind] || '';
  const docBadge = docLabel ? `<span class="attachment-badge doc">${docLabel}</span>` : '';
  const preview = isImage ? `<img src="${url}" alt="${name}">${recordBadge}` : `<i class="ti ${a.doc_kind === 'manual' ? 'ti-book' : 'ti-file-description'}"></i>${docBadge}`;
  const checked = a.source_checked_at ? new Date(a.source_checked_at).toLocaleDateString(PDH_LOCALE) : '';
  const srcLine = a.source_url ? `<div class="attachment-src" title="${escapeAttr(a.source_url)}">Stand ${checked} · <a href="${escapeAttr(a.source_url)}" target="_blank" rel="noopener noreferrer">Quelle</a></div>` : '';
  const refreshButton = a.source_url && refType === 'inventory'
    ? `<button type="button" class="btn" onclick="pdhRefreshDoc('${refId}','${a.id}',this)" title="Beim Anbieter nach einer neueren Fassung schauen"><i class="ti ti-refresh"></i> Aktualisieren</button>`
    : '';
  const imageButton = isImage && !a.record_image
    ? `<button type="button" class="btn" onclick="setRecordImage('${refType}','${refId}','${a.id}')"><i class="ti ti-photo-check"></i> Aktivieren</button>`
    : '';
  return `<div class="attachment-card">
    <a class="attachment-preview" href="${url}" target="_blank" rel="noopener">${preview}</a>
    <div class="attachment-meta">
      <div class="attachment-name" title="${name}">${name}</div>
      ${srcLine}
      <div class="attachment-actions">
        ${imageButton}${refreshButton}
        <button type="button" class="btn btn-danger" onclick="deleteAttachment('${a.id}','${refType}','${refId}')"><i class="ti ti-trash"></i> Entfernen</button>
      </div>
    </div>
  </div>`;
}
async function loadAttachmentGallery(refType, refId) {
  // jede Galerie dieses Datensatzes (die Seite kann dieselbe zweimal zeigen, z. B. Reiter und Kartenreihe der Übersicht)
  const found = [...document.querySelectorAll('[data-attach-ref]')].filter(el => el.dataset.attachRef === refType+':'+refId);
  const byId = document.getElementById('attachments-'+refId);
  if(byId && !found.includes(byId)) found.push(byId);
  if(!found.length) return;
  found.forEach(container => {
    container.classList.add('attachment-gallery');
    container.style.display = 'grid';
    container.style.flexWrap = '';
    container.style.gap = '10px';
    container.innerHTML = '<div style="font-size:12px;color:var(--muted)">Lade Galerie...</div>';
  });
  const show = html => found.forEach(container => { container.innerHTML = html; });
  try {
    const res = await fetch('/api/v1/attachments/'+refType+'/'+refId, {headers:attachmentAuth()});
    const json = await res.json();
    if(!res.ok || !json.success) throw new Error(json.error || 'Galerie konnte nicht geladen werden');
    const files = json.data || [];
    show(files.length ? files.map(a => attachmentCard(a, refType, refId)).join('') : '<div style="font-size:12px;color:var(--muted)">Keine Bilder oder Dokumente vorhanden</div>');
  } catch(err) {
    show('<div style="font-size:12px;color:var(--red)">Fehler: '+escapeAttr(err.message || err)+'</div>');
  }
  document.dispatchEvent(new CustomEvent('pdh:gallery', {detail:{refType:refType, refId:refId}}));
}
async function uploadFiles(input, refType, refId) {
  if(!input.files.length) return;
  const fd = new FormData();
  const sent = [...input.files]; // die Dateien dieser Anfrage: für die Meldung bei 413, nicht später aus dem Feld gelesen
  for(const f of sent) fd.append('files', f);
  // nur wer noch zur jüngsten Auswahl gehört, darf das Feld leeren: pdhGen wechselt schon beim change (pdh-image.js),
  // pdhUploadGen zählt die Aufrufe (Seiten ohne pdh-image.js)
  const sel = input.pdhGen, gen = input.pdhUploadGen = (input.pdhUploadGen || 0) + 1;
  const current = () => input.pdhGen === sel && input.pdhUploadGen === gen;
  try {
    const res = await fetch('/api/v1/attachments/'+refType+'/'+refId, {
      method:'POST',
      headers:attachmentAuth(),
      body:fd
    });
    // bei 413 immer der übersetzte Satz mit den Namen (nginx antwortet mit HTML, der Server nur deutsch)
    const big = window.pdhImage && res.status === 413 ? pdhImage.failText(413, sent, res) : '';
    if(big) throw new Error(big);
    const json = await res.json().catch(() => ({}));
    if(!res.ok || !json.success) throw new Error(json.error || 'Upload fehlgeschlagen');
    if(current()) input.value = '';
    await loadAttachmentGallery(refType, refId);
    document.body.dispatchEvent(new CustomEvent('pdh:attachments-changed', {detail:{refType:refType, refId:refId}}));
    const skipped = window.pdhImage ? pdhImage.skipped(res) : '';
    if(skipped) showGlobalError(skipped, skipped); // ein Teil der Dateien war zu groß
  } catch(err) {
    if(current()) input.value = '';
    showGlobalError(window.pdhT ? pdhT('Upload fehlgeschlagen') : 'Upload fehlgeschlagen', err.message || String(err));
  }
}
async function deleteAttachment(id, refType, refId) {
  try {
    const res = await fetch('/api/v1/attachments/'+id, {method:'DELETE',headers:attachmentAuth()});
    const json = await res.json();
    if(!res.ok || !json.success) throw new Error(json.error || 'Loeschen fehlgeschlagen');
    await loadAttachmentGallery(refType, refId);
    document.body.dispatchEvent(new CustomEvent('pdh:attachments-changed', {detail:{refType:refType, refId:refId}}));
  } catch(err) {
    showGlobalError('Anhang konnte nicht entfernt werden', err.message || String(err));
  }
}
async function setRecordImage(refType, refId, id) {
  try {
    const res = await fetch('/api/v1/attachments/'+refType+'/'+refId+'/'+id+'/record-image', {method:'POST',headers:attachmentAuth()});
    const json = await res.json();
    if(!res.ok || !json.success) throw new Error(json.error || 'Datensatzbild konnte nicht gesetzt werden');
    await loadAttachmentGallery(refType, refId);
    setGlobalStatus('ok', 'Datensatzbild gesetzt', 100, 'Keine Fehler');
  } catch(err) {
    showGlobalError('Datensatzbild fehlgeschlagen', err.message || String(err));
  }
}
// Seitenleisten in der Breite ziehen: Griff am Innenrand, Breite bleibt im
// Browser gespeichert; Doppelklick = Standard, Pfeiltasten = 16 px.
(function(){
  const root = document.documentElement, app = document.querySelector('.app');
  if(!app) return;
  const LIM = {left: [160, 480, 200], right: [220, 760, 260]}; // min, max, Standard
  const MAIN_MIN = 420; // Inhalt in der Mitte bleibt bedienbar
  function cur(side){ return parseInt(getComputedStyle(root).getPropertyValue('--' + side + '-open-w'), 10) || LIM[side][2]; }
  function set(side, w, save){
    const other = side === 'left' ? 'right' : 'left';
    const otherW = root.classList.contains('sidebar-' + other + '-collapsed') ? 54 : (parseInt(getComputedStyle(root).getPropertyValue('--' + other + '-sidebar-w'), 10) || 0);
    const max = Math.min(LIM[side][1], app.clientWidth - otherW - MAIN_MIN);
    w = Math.round(Math.max(LIM[side][0], Math.min(max, w)));
    root.style.setProperty('--' + side + '-open-w', w + 'px');
    if(save){ try{ localStorage.setItem('pdh_sidebar_' + side + '_w', String(w)); }catch(e){} window.dispatchEvent(new Event('resize')); }
    return w;
  }
  document.querySelectorAll('.pdh-resizer').forEach(el => {
    const side = el.classList.contains('left') ? 'left' : 'right';
    el.addEventListener('pointerdown', e => {
      if(e.button !== 0) return;
      e.preventDefault();
      el.setPointerCapture(e.pointerId);
      el.classList.add('on'); root.classList.add('pdh-resizing');
      const r = app.getBoundingClientRect();
      const move = ev => set(side, side === 'left' ? ev.clientX - r.left : r.right - ev.clientX, false);
      const up = () => {
        el.removeEventListener('pointermove', move); el.removeEventListener('pointerup', up); el.removeEventListener('pointercancel', up);
        el.classList.remove('on'); root.classList.remove('pdh-resizing');
        set(side, cur(side), true);
      };
      el.addEventListener('pointermove', move); el.addEventListener('pointerup', up); el.addEventListener('pointercancel', up);
    });
    el.addEventListener('dblclick', () => {
      root.style.removeProperty('--' + side + '-open-w');
      try{ localStorage.removeItem('pdh_sidebar_' + side + '_w'); }catch(e){}
      window.dispatchEvent(new Event('resize'));
    });
    el.addEventListener('keydown', e => {
      if(e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      e.preventDefault();
      const grow = (e.key === 'ArrowRight') === (side === 'left');
      set(side, cur(side) + (grow ? 16 : -16), true);
    });
  });
})();
// Dokument (oder 'all') erneut von der Quelle laden – ersetzt nur bei neuer Fassung
async function pdhRefreshDoc(partId, attId, btn) {
  if(btn) btn.disabled = true;
  setGlobalStatus('busy', 'Prüfe auf neue Fassung…', 40, '');
  try {
    const res = await fetch('/inventory/' + partId + '/documents/' + attId + '/refresh', {method: 'POST', credentials: 'same-origin'});
    const json = await res.json().catch(() => ({}));
    if(!res.ok || !json.success) throw new Error(json.error || ('HTTP ' + res.status));
    await loadAttachmentGallery('inventory', partId);
    setGlobalStatus(json.failed ? 'error' : 'ok', json.message, 100, json.failed ? 'Teilweise fehlgeschlagen' : 'Keine Fehler');
  } catch(err) {
    showGlobalError('Aktualisieren fehlgeschlagen', err.message || String(err));
  }
  if(btn) btn.disabled = false;
}
function initAttachmentGalleries(){
  const seen = new Set(); // ein Datensatz, ein Aufruf – auch wenn die Seite die Galerie zweimal zeigt
  document.querySelectorAll('[data-attach-ref]').forEach(el => {
    const [refType, refId] = String(el.dataset.attachRef || '').split(':');
    if(refType && refId && !seen.has(el.dataset.attachRef)){ seen.add(el.dataset.attachRef); loadAttachmentGallery(refType, refId); }
  });
}
if(document.readyState === 'loading') document.addEventListener('DOMContentLoaded', initAttachmentGalleries);
else initAttachmentGalleries();
// Dateien ziehen und ablegen: die Dateien kommen in das Dateifeld, das beim Ablegeort liegt –
// danach läuft alles wie beim Auswählen (Verkleinern, Rechte, Hochladen). Auf der ganzen Seite
// nur für Anhänge (uploadFiles); andere Felder nur in ihrer Karte oder ihrem Formular.
(function(){
  const AREA = '.card, form, dialog, .modal, label, .mt-item, .composer, .ar-card'; // .ar-card: Karte eines Messwerts (Vergleichsbilder)
  // Fenster über der Seite: ein Ablegen darin landet nie bei der Seite dahinter
  const isOverlay = el => el.matches('dialog, [role=dialog], [aria-modal=true], .modal') ||
    (el !== document.body && el !== document.documentElement && getComputedStyle(el).position === 'fixed' && el.offsetWidth >= innerWidth && el.offsetHeight >= innerHeight);
  const hasFiles = e => !!e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  const shown = i => !!i.parentElement && i.parentElement.getClientRects().length > 0;
  const purpose = i => [i.getAttribute('onchange'), i.dataset.mod, i.dataset.id, i.name, i.form ? [...document.forms].indexOf(i.form) : ''].join('|');
  const isAttach = i => (i.getAttribute('onchange') || '').includes('uploadFiles(');
  function accepts(input, file){
    const list = (input.getAttribute('accept') || '').toLowerCase().split(',').map(s => s.trim()).filter(Boolean);
    if(!list.length) return true;
    const name = file.name.toLowerCase(), type = (file.type || '').toLowerCase();
    return list.some(a => a[0] === '.' ? name.endsWith(a) : a.endsWith('/*') ? type.startsWith(a.slice(0, -1)) : type === a);
  }
  // Zone und Felder zum Ziel: das nächste Element mit Dateifeldern, die alle demselben Zweck dienen.
  function find(from){
    for(let el = from; el; el = el.parentElement){
      if(el.closest && el.closest('[data-no-drop]')) return null;
      const overlay = isOverlay(el);
      const near = el !== document.body && el !== document.documentElement && (overlay || !!el.closest(AREA));
      // data-no-drop am Feld selbst: Leser für Barcodes u. Ä., keine Ablage
      const inputs = [...el.querySelectorAll('input[type=file]')].filter(i => !i.disabled && !i.hasAttribute('data-no-drop') && shown(i) && (near || isAttach(i)));
      if(!inputs.length) { if(overlay) return null; continue; }
      if(new Set(inputs.map(purpose)).size > 1) return null;
      const use = inputs.filter(i => !i.hasAttribute('capture'));
      return {zone: el === document.documentElement ? document.body : el, inputs: use.length ? use : inputs};
    }
    return null;
  }
  let zone = null;
  function mark(el){
    if(zone === el) return;
    if(zone) zone.classList.remove('pdh-drop-over');
    zone = el;
    if(zone) zone.classList.add('pdh-drop-over');
  }
  const start = e => e.target.nodeType === 1 ? e.target : e.target.parentElement;
  // Ziehen innerhalb der Seite (z. B. ein Vorschaubild) meldet auch „Files“ – nie erneut hochladen
  let own = false;
  document.addEventListener('dragstart', () => { own = true; }, true);
  document.addEventListener('dragend', () => { own = false; }, true);
  document.addEventListener('drop', () => { setTimeout(() => { own = false; }); }, true);
  // abgebrochenes Ziehen ohne dragend (Quelle neu gezeichnet): der nächste Zeigerdruck gibt frei
  document.addEventListener('pointerdown', () => { own = false; }, true);
  document.addEventListener('dragover', e => {
    if(own || e.defaultPrevented || !hasFiles(e)) { mark(null); return; }
    const hit = find(start(e));
    // ohne Ziel nicht die Datei anstelle der Seite öffnen, solange es hier Dateifelder gibt
    if(!hit && !document.querySelector('input[type=file]')) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = hit ? 'copy' : 'none';
    mark(hit ? hit.zone : null);
  });
  document.addEventListener('dragleave', e => { if(!e.relatedTarget) mark(null); });
  document.addEventListener('dragend', () => mark(null));
  document.addEventListener('drop', e => {
    mark(null);
    if(own || e.defaultPrevented || !hasFiles(e)) return;
    const hit = find(start(e));
    if(!hit) { if(document.querySelector('input[type=file]')) e.preventDefault(); return; }
    e.preventDefault();
    let rest = [...e.dataTransfer.files];
    hit.inputs.forEach(input => {
      let take = rest.filter(f => accepts(input, f));
      if(!input.multiple) take = take.slice(0, 1);
      if(!take.length) return;
      const dt = new DataTransfer();
      take.forEach(f => dt.items.add(f));
      rest = rest.filter(f => !take.includes(f));
      input.files = dt.files;
      input.dispatchEvent(new Event('change', {bubbles: true}));
    });
    if(rest.length) {
      const head = window.pdhT ? pdhT('Hier nicht abgelegt') : 'Hier nicht abgelegt';
      showGlobalError(head + ': ' + rest.map(f => f.name).join(', '), head);
    }
  });
})();
// Druckkopf: Datum beim Drucken eintragen
window.addEventListener("beforeprint", function(){ document.querySelectorAll("[data-print-date]").forEach(function(el){ el.textContent = new Date().toLocaleString(PDH_LOCALE); }); });

// Dokumente der Anlage als Baum (infra_documents.go): „Weitere laden“ liefert Gruppen je Anlage;
// steht eine Anlage schon in der Art, wandern die neuen Dateien in die vorhandene Gruppe.
function pdhMergeDocGroups(root){
  (root || document).querySelectorAll('.idoc-kind').forEach(kind => {
    const seen = {};
    kind.querySelectorAll(':scope > .idoc-group').forEach(g => {
      const id = g.getAttribute('data-infra');
      const first = seen[id];
      if(!first){ seen[id] = g; return; }
      const dst = first.querySelector('.idoc-files');
      g.querySelectorAll('.idoc-files > li').forEach(li => dst.appendChild(li));
      g.remove();
      const n = first.querySelector('.idoc-n');
      if(n) n.textContent = '(' + dst.children.length + ')';
    });
  });
}
document.addEventListener('htmx:afterSettle', () => pdhMergeDocGroups(document));
// Bildschirmschoner: Solange ein Hochladen läuft, sperrt der Schoner statt abzumelden.
let pdhUploadsRunning = 0;
(window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(() => pdhUploadsRunning > 0);

async function uploadFiles(input, refType, refId) {
  if(!input.files.length) return;
  const token = document.cookie.split(';').find(c=>c.trim().startsWith('pdh_token='))?.split('=')[1]||'';
  const fd = new FormData();
  for(const f of input.files) fd.append('files', f);

  delete input.dataset.saverIgnore; // neue Wahl: zählt bis zum Erfolg als offene Eingabe
  // Generation je Feld: nur das jüngste Hochladen darf die Marke setzen – ein überholtes nicht.
  const gen = input.pdhUploadGen = (input.pdhUploadGen || 0) + 1;
  pdhUploadsRunning++;
  let res;
  try {
    res = await fetch('/api/v1/attachments/'+refType+'/'+refId, {
      method:'POST', headers:{'Authorization':'Bearer '+token}, body:fd
    });
  } finally {
    pdhUploadsRunning--;
  }
  if(res.status === 413 && typeof pdhImage !== 'undefined') { // zu groß: der Server nennt den Grund, nginx antwortet mit HTML
    let why = '';
    try { why = (await res.json()).error || ''; } catch(e) { why = ''; }
    why = why || pdhImage.failText(413);
    if(typeof showGlobalError === 'function') showGlobalError(why, why);
    return; // gescheitert: das Feld bleibt eine offene Eingabe
  }
  const data = await res.json();
  const skipped = typeof pdhImage !== 'undefined' ? pdhImage.skipped(res) : '';
  if(skipped && typeof showGlobalError === 'function') showGlobalError(skipped, skipped); // ein Teil war zu groß
  if(data.data) {
    if(input.pdhUploadGen === gen) input.dataset.saverIgnore = ''; // hochgeladen: für den Bildschirmschoner keine offene Eingabe mehr
    const container = document.getElementById('attachments-'+refId);
    if(container) {
      data.data.forEach(a => {
        container.insertAdjacentHTML('beforeend',
          `<div style="position:relative">
            <img src="${a.url}" style="width:80px;height:80px;object-fit:cover;border-radius:8px;border:1px solid var(--border)">
            <button onclick="deleteAttachment('${a.id}','${refType}','${refId}')"
              style="position:absolute;top:-6px;right:-6px;background:var(--red);border:0;color:#fff;border-radius:50%;width:18px;height:18px;font-size:11px;cursor:pointer;display:flex;align-items:center;justify-content:center">×</button>
          </div>`
        );
      });
    }
  }
}

async function deleteAttachment(id, refType, refId) {
  const token = document.cookie.split(';').find(c=>c.trim().startsWith('pdh_token='))?.split('=')[1]||'';
  await fetch('/api/v1/attachments/'+id, {method:'DELETE',headers:{'Authorization':'Bearer '+token}});
  htmx.trigger('#attachments-'+refId, 'load');
}

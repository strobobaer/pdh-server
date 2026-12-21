/* Kennwortabfrage als Popup für die Zusatzrolle „Administrator“ (extra_role_popup.go).
   Der Server antwortet auf eine Anfrage in eine fremde Abteilung mit 403 und der Kopfzeile X-PDH-Unlock. Dieses Skript
   - öffnet das Popup (alle Texte kommen übersetzt vom Server, keine Vorlagen-Syntax hier),
   - prüft das Kennwort über POST /abteilung/freigeben (popup=1, Antwort JSON; der Server entscheidet),
   - wiederholt danach dieselbe Aktion: htmx-Aufruf noch einmal, Seitenaufruf neu laden, Formular noch einmal abschicken.
   Auf einer Seite „Abteilung freigeben“ mit Block pdh-unlock-data geht das Popup sofort auf. */
(function(){
  'use strict';
  var dlg = null;

  function el(tag, cls, text){
    var e = document.createElement(tag);
    if(cls) e.className = cls;
    if(text != null) e.textContent = text;
    return e;
  }

  function css(){
    if(document.getElementById('pdh-unlock-css')) return;
    var me = document.currentScript || document.querySelector('script[src*="pdh-unlock.js"]');
    var l = document.createElement('link');
    l.id = 'pdh-unlock-css'; l.rel = 'stylesheet';
    l.href = me && me.src ? me.src.replace(/\.js(\?.*)?$/, '.css') : '/vendor/ui/pdh-unlock.css';
    document.head.appendChild(l);
  }

  function close(){
    if(!dlg) return;
    try { dlg.close(); } catch(e){}
    if(dlg.parentNode) dlg.parentNode.removeChild(dlg);
    dlg = null;
  }

  // Popup öffnen; done() läuft nach erfolgreicher Freigabe, cancel() beim Abbrechen.
  function open(p, done, cancel){
    if(!p || !p.dept) return;
    css();
    close();
    dlg = el('dialog', 'pdh-unlock');
    dlg.setAttribute('aria-labelledby', 'pdh-unlock-title');
    var f = el('form', 'pdh-unlock-form');
    f.setAttribute('autocomplete', 'off');
    var h = el('h2', 'pdh-unlock-title', p.title); h.id = 'pdh-unlock-title';
    var t = el('p', 'pdh-unlock-text', p.text);
    var n = el('p', 'pdh-unlock-note', p.note);
    var lab = el('label', 'pdh-unlock-label', p.label);
    var pw = el('input', 'pdh-unlock-pw'); pw.type = 'password'; pw.name = 'password'; pw.required = true;
    pw.setAttribute('autocomplete', 'current-password'); pw.id = 'pdh-unlock-pw'; lab.htmlFor = pw.id;
    var err = el('p', 'pdh-unlock-err'); err.setAttribute('role', 'alert'); err.hidden = true;
    var row = el('div', 'pdh-unlock-actions');
    var ok = el('button', 'btn btn-primary', p.submit); ok.type = 'submit';
    var no = el('button', 'btn', p.cancel); no.type = 'button';
    row.appendChild(ok); row.appendChild(no);
    [h, t, n, lab, pw, err, row].forEach(function(x){ f.appendChild(x); });
    dlg.appendChild(f);
    document.body.appendChild(dlg);
    no.addEventListener('click', function(){ close(); if(cancel) cancel(); });
    dlg.addEventListener('cancel', function(){ if(cancel) cancel(); });
    f.addEventListener('submit', function(e){
      e.preventDefault();
      ok.disabled = true; err.hidden = true;
      var body = 'popup=1&dept=' + encodeURIComponent(p.dept) + '&password=' + encodeURIComponent(pw.value);
      fetch('/abteilung/freigeben', {
        method: 'POST', credentials: 'same-origin',
        headers: {'Content-Type': 'application/x-www-form-urlencoded', 'X-Requested-With': 'pdh-unlock', 'Accept': 'application/json'},
        body: body
      }).then(function(r){ return r.json().catch(function(){ return {ok: false}; }); })
        .then(function(j){
          ok.disabled = false;
          if(j && j.ok){ pw.value = ''; close(); if(done) done(); return; }
          err.textContent = (j && j.error) || p.wrong; err.hidden = false; pw.select();
        }).catch(function(){ ok.disabled = false; err.textContent = p.wrong; err.hidden = false; });
    });
    if(dlg.showModal) dlg.showModal(); else dlg.setAttribute('open', '');
    pw.focus();
  }

  // Seite „Abteilung freigeben“ mit Daten: Popup sofort, danach Adresse neu laden oder Formular abschicken.
  function page(){
    var s = document.getElementById('pdh-unlock-data');
    if(!s) return;
    var p; try { p = JSON.parse(s.textContent); } catch(e){ return; }
    open(p, function(){
      if(p.replay && p.replay.action){
        var f = document.createElement('form');
        f.method = 'post'; f.action = p.replay.action; f.style.display = 'none';
        (p.replay.fields || []).forEach(function(kv){
          var i = document.createElement('input'); i.type = 'hidden'; i.name = kv[0]; i.value = kv[1]; f.appendChild(i);
        });
        document.body.appendChild(f); f.submit();
      } else {
        location.replace(p.next || '/');
      }
    }, function(){ if(history.length > 1) history.back(); else location.replace('/'); });
  }

  // htmx: 403 mit X-PDH-Unlock → Popup, danach derselbe Aufruf noch einmal.
  document.addEventListener('htmx:responseError', function(e){
    var xhr = e.detail && e.detail.xhr;
    if(!xhr || xhr.status !== 403 || !xhr.getResponseHeader('X-PDH-Unlock')) return;
    var data; try { data = JSON.parse(xhr.responseText); } catch(x){ return; }
    var cfg = e.detail.requestConfig || {};
    if(!data || !data.popup || !window.htmx || !cfg.path) return;
    open(data.popup, function(){
      var opt = {source: cfg.elt, values: cfg.parameters};
      if(cfg.target) opt.target = cfg.target;
      window.htmx.ajax(cfg.verb || 'get', cfg.path, opt);
    });
  });

  if(document.readyState === 'loading') document.addEventListener('DOMContentLoaded', page); else page();
})();

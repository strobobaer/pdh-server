/* Projekt-Zeitstrahl (Widget): Info-Fenster zu einer Meilenstein-Marke.
   Öffnet bei Fahren mit der Maus, Fokus, Tippen, Enter und Leertaste; Esc schließt und gibt den Fokus zurück.
   Alle Texte kommen aus data-Attributen des Widgets (serverseitig übersetzt). */
(function(){
  'use strict';
  var pop = null, cur = null;
  function el(tag, cls, txt){ var e = document.createElement(tag); if(cls) e.className = cls; if(txt != null) e.textContent = txt; return e; }
  function root(btn){ return btn.closest('[data-pms]'); }
  function close(restore){
    if(!pop) return;
    if(cur){ cur.setAttribute('aria-expanded', 'false'); if(restore) cur.focus(); }
    pop.remove(); pop = null; cur = null;
  }
  function row(box, label, val){
    if(!val) return;
    var r = el('div', 'pms-pop-row');
    r.appendChild(el('span', 'pms-pop-k', label));
    r.appendChild(el('span', 'pms-pop-v', val));
    box.appendChild(r);
  }
  function open(btn, focusIn){
    if(cur === btn && pop) return;
    close(false);
    var r = root(btn); if(!r) return;
    var d = btn.dataset, L = r.dataset;
    pop = el('div', 'pms-pop');
    pop.setAttribute('role', 'dialog');
    pop.setAttribute('aria-label', d.name || '');
    var head = el('div', 'pms-pop-head');
    head.appendChild(el('strong', '', d.name));
    var x = el('button', 'pms-pop-x', '×'); x.type = 'button'; x.setAttribute('aria-label', L.close || 'Close');
    x.addEventListener('click', function(){ close(true); });
    head.appendChild(x);
    pop.appendChild(head);
    row(pop, L.lState, d.state);
    row(pop, L.lPhase, d.phase);
    row(pop, L.lPlanned, d.planned);
    row(pop, L.lForecast, d.forecast);
    row(pop, L.lReached, d.reached);
    row(pop, '', d.delta);
    row(pop, L.lResp, d.resp);
    row(pop, L.lTasks, d.tasks);
    if(d.url){ var a = el('a', 'pms-pop-link', L.tabHint || 'Open'); a.href = d.url; pop.appendChild(a); }
    document.body.appendChild(pop);
    cur = btn; btn.setAttribute('aria-expanded', 'true');
    // Lage: unter der Marke, innerhalb des Widgets gehalten
    var bb = btn.getBoundingClientRect(), vw = document.documentElement.clientWidth, vh = document.documentElement.clientHeight;
    var left = Math.max(8, Math.min(bb.left + bb.width / 2 - pop.offsetWidth / 2, vw - pop.offsetWidth - 8));
    var top = bb.bottom + 6;
    if(top + pop.offsetHeight > vh - 8) top = Math.max(8, bb.top - pop.offsetHeight - 6);
    pop.style.left = left + 'px';
    pop.style.top = top + 'px';
    if(focusIn) x.focus();
  }
  document.addEventListener('click', function(e){
    var b = e.target.closest && e.target.closest('[data-pms-mark]');
    if(b){ if(cur === b && pop) close(false); else open(b, false); return; }
    if(pop && !e.target.closest('.pms-pop')) close(false);
  });
  document.addEventListener('mouseover', function(e){
    var b = e.target.closest && e.target.closest('[data-pms-mark]');
    if(b && b !== cur) open(b, false);
  });
  document.addEventListener('focusin', function(e){
    var b = e.target.closest && e.target.closest('[data-pms-mark]');
    if(b && b !== cur) open(b, false);
  });
  document.addEventListener('keydown', function(e){
    if(e.key === 'Escape' && pop){ e.preventDefault(); close(true); }
  });
})();

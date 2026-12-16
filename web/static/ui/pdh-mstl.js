/* Projekt-Zeitstrahl (Widget): Info-Fenster zu einer Meilenstein-Marke.
   Maus: Fahren über die Marke zeigt das Fenster, Verlassen schließt es; Klick hält es fest.
   Tastatur: Fokus zeigt das Fenster, Enter oder Leertaste öffnet es und setzt den Fokus hinein (dort sind
   „Schließen“ und „Zum Projekt“ per Tab erreichbar); Esc schließt und gibt den Fokus zurück.
   Berührung: nur Tippen (click) zeigt oder schließt; Fahren und Fokus der Berührung werden ignoriert.
   Alle Texte kommen aus data-Attributen des Widgets (serverseitig übersetzt). Die Entscheidungen stehen in
   controller(), damit sie ohne Browser prüfbar sind (TestMstlScriptBehaviour). */
(function(root){
  'use strict';

  /* ui: show(btn, focusIn), hide(restoreFocus), focusPop(). how = wodurch das Fenster offen ist:
     hover | focus | click | key. Von selbst verschwinden hover (Maus weg) und focus/key (Fokus weg). */
  function controller(ui){
    var st = {btn: null, how: ''};
    function open(btn, how, focusIn){ ui.show(btn, !!focusIn); st = {btn: btn, how: how}; }
    function shut(restore){ ui.hide(!!restore); st = {btn: null, how: ''}; }
    return {
      state: function(){ return {btn: st.btn, how: st.how}; },
      pointerOver: function(btn, type){
        if(type !== 'mouse' || st.btn === btn) return;
        open(btn, 'hover');
      },
      pointerOut: function(btn, type, toPopup){
        if(type !== 'mouse' || toPopup) return;
        if(st.btn === btn && st.how === 'hover') shut(false);
      },
      popupLeave: function(type, toMark){
        if(type !== 'mouse' || toMark) return;
        if(st.how === 'hover') shut(false);
      },
      focusIn: function(btn, keyboardFocus){
        if(!keyboardFocus || st.btn === btn) return; // Berührung und Mausklick setzen auch Fokus: ignorieren
        open(btn, 'focus');
      },
      focusOut: function(stillInside){
        if(stillInside || !st.btn) return;
        if(st.how === 'focus' || st.how === 'key') shut(false);
      },
      click: function(btn, detail){
        if(detail === 0){ // Enter oder Leertaste auf dem Knopf
          if(st.btn === btn){ st.how = 'key'; ui.focusPop(); } else open(btn, 'key', true);
          return;
        }
        if(st.btn === btn && (st.how === 'click' || st.how === 'key')){ shut(false); return; } // zweiter Klick oder Tippen schließt
        if(st.btn === btn){ st.how = 'click'; return; } // Klick hält das Hover- oder Fokus-Fenster fest
        open(btn, 'click');
      },
      outsideClick: function(){ if(st.btn) shut(false); },
      escape: function(){ if(!st.btn) return false; shut(true); return true; }
    };
  }
  root.pdhMstlController = controller;
  if(typeof document === 'undefined' || !document.addEventListener) return;

  var pop = null, cur = null;
  function el(tag, cls, txt){ var e = document.createElement(tag); if(cls) e.className = cls; if(txt != null) e.textContent = txt; return e; }
  function row(box, label, val){
    if(!val) return;
    var r = el('div', 'pms-pop-row');
    r.appendChild(el('span', 'pms-pop-k', label));
    r.appendChild(el('span', 'pms-pop-v', val));
    box.appendChild(r);
  }
  function mark(t){ return t && t.closest ? t.closest('[data-pms-mark]') : null; }
  function inPop(t){ return !!(pop && t && pop.contains && pop.contains(t)); }

  var ctl, quiet = false; // quiet: Fokuswechsel beim Schließen löst nichts aus
  var ui = {
    show: function(btn, focusIn){
      ui.hide(false);
      var r = btn.closest('[data-pms]'); if(!r) return;
      var d = btn.dataset, L = r.dataset;
      pop = el('div', 'pms-pop');
      pop.setAttribute('role', 'dialog');
      pop.setAttribute('aria-label', d.name || '');
      var head = el('div', 'pms-pop-head');
      head.appendChild(el('strong', '', d.name));
      var x = el('button', 'pms-pop-x', '×'); x.type = 'button'; x.setAttribute('aria-label', L.close || 'Close');
      x.addEventListener('click', function(){ ctl.escape(); });
      head.appendChild(x);
      pop.appendChild(head);
      row(pop, L.lState, d.state); row(pop, L.lPhase, d.phase); row(pop, L.lPlanned, d.planned);
      row(pop, L.lForecast, d.forecast); row(pop, L.lReached, d.reached); row(pop, '', d.delta);
      row(pop, L.lResp, d.resp); row(pop, L.lTasks, d.tasks);
      if(d.url){ var a = el('a', 'pms-pop-link', L.tabHint || 'Open'); a.href = d.url; pop.appendChild(a); }
      pop.addEventListener('pointerleave', function(e){ ctl.popupLeave(e.pointerType, mark(e.relatedTarget) === cur); });
      pop.addEventListener('focusout', function(e){ if(quiet) return; var n = e.relatedTarget; ctl.focusOut(inPop(n) || n === cur); });
      document.body.appendChild(pop);
      cur = btn; btn.setAttribute('aria-expanded', 'true');
      var bb = btn.getBoundingClientRect(), vw = document.documentElement.clientWidth, vh = document.documentElement.clientHeight;
      var left = Math.max(8, Math.min(bb.left + bb.width / 2 - pop.offsetWidth / 2, vw - pop.offsetWidth - 8));
      var top = bb.bottom + 6;
      if(top + pop.offsetHeight > vh - 8) top = Math.max(8, bb.top - pop.offsetHeight - 6);
      pop.style.left = left + 'px'; pop.style.top = top + 'px';
      if(focusIn) x.focus();
    },
    hide: function(restore){
      if(!pop) return;
      var focusInside = inPop(document.activeElement);
      var b = cur, p = pop;
      pop = null; cur = null;
      quiet = true;
      try {
        if(b){ b.setAttribute('aria-expanded', 'false'); if(restore || focusInside) b.focus(); }
        p.remove();
      } finally { quiet = false; }
    },
    focusPop: function(){ var f = pop && pop.querySelector('button, a'); if(f) f.focus(); }
  };
  ctl = controller(ui);
  // Zeitplan (pdh-milestones.js): beim Ziehen und vor dem Neuladen das Fenster schließen
  root.pdhMstlClose = function(){ ctl.outsideClick(); };

  document.addEventListener('pointerover', function(e){ var b = mark(e.target); if(b) ctl.pointerOver(b, e.pointerType); });
  document.addEventListener('pointerout', function(e){
    var b = mark(e.target); if(!b) return;
    ctl.pointerOut(b, e.pointerType, inPop(e.relatedTarget));
  });
  document.addEventListener('click', function(e){
    var b = mark(e.target);
    if(b){ ctl.click(b, e.detail); return; }
    if(pop && !inPop(e.target)) ctl.outsideClick();
  });
  document.addEventListener('focusin', function(e){
    if(quiet) return;
    var b = mark(e.target);
    if(b) ctl.focusIn(b, !!(b.matches && b.matches(':focus-visible')));
  });
  document.addEventListener('focusout', function(e){
    if(quiet) return;
    var b = mark(e.target); if(!b) return;
    var n = e.relatedTarget;
    ctl.focusOut(inPop(n) || n === b);
  });
  document.addEventListener('keydown', function(e){
    if(e.key === 'Escape' && ctl.escape()) e.preventDefault();
  });
})(typeof window !== 'undefined' ? window : globalThis);

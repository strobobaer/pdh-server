// Auffrischen bei Anlagenstillstand: /wartung/status liefert mit „dt“ eine Kennung ohne Inhalt, die sich mit jedem
// Beginn und Ende ändert (live_stamp.go). Rahmenseiten bekommen sie über pdh:maint (pdh-maint-band.js), Leitstand und
// Terminal fragen selbst. Eingaben gehen nicht verloren: solange ein Fenster offen ist, ein Feld den Cursor hat, etwas
// getippt, eine Zeile aufgeklappt oder im Board eine Karte gewählt ist, wird das Auffrischen zurückgestellt und nachgeholt.
(function(){
  if(window.pdhLive) return;
  const PAGES = /^\/(downtime|faults)\/?$/; // ganze Seite neu laden: Stillstands- und Störungsliste
  const OPEN = 'dialog[open],[role="dialog"],.cw-overlay.open,.te-modal,.chat-modal,.pl-modal,.ip-modal,.cd-modal';
  // aufgeklappte Zeile; Board: ausgewählte, gelesene oder gerade verschobene Karte; Vorschau rechts (klassisch)
  const HELD = '.wa-open,.wa-card.wa-selected,.wa-card.wa-reading,.wa-card.wa-moving,#wa-peek>:not(.wa-peek-empty)';
  const handlers = [];
  let seen = null, waiting = false, touched = [];
  const shown = el => el.getClientRects().length > 0 && getComputedStyle(el).visibility !== 'hidden';
  function edited(el){
    if(!el.isConnected) return false;
    if(el.isContentEditable) return true;
    if(el.tagName === 'SELECT') return Array.prototype.some.call(el.options, o => o.selected !== o.defaultSelected);
    if(el.type === 'checkbox' || el.type === 'radio') return el.checked !== el.defaultChecked;
    return el.value !== el.defaultValue;
  }
  function busy(){
    const a = document.activeElement;
    if(a && (a.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName))) return true;
    if(Array.prototype.some.call(document.querySelectorAll(OPEN), shown)) return true;
    if(document.querySelector(HELD)) return true;
    return touched.some(edited);
  }
  // Getipptes und Angaben in Formularen merken; Anzeigeschalter (Spaltenwahl) halten das Auffrischen nicht auf.
  function remember(e){
    const el = e.target;
    if(!el || !el.tagName) return;
    const typed = el.isContentEditable || el.tagName === 'TEXTAREA' ||
      (el.tagName === 'INPUT' && !/^(checkbox|radio|button|submit|hidden)$/.test(el.type));
    if((typed || (el.form && el.form.method === 'post')) && touched.indexOf(el) < 0) touched.push(el);
  }
  document.addEventListener('input', remember, true);
  document.addEventListener('change', remember, true);

  function run(){
    if(!waiting || document.hidden) return;
    let done = true;
    handlers.forEach(f => { if(f() === false) done = false; });
    if(done) waiting = false;
  }
  function feed(v){
    if(!v || !v.dt) return;
    if(seen !== null && v.dt !== seen) waiting = true;
    seen = v.dt;
    run();
  }
  // on(f): f frischt auf; gibt false zurück, wenn es gerade nicht geht (dann wird nachgeholt)
  window.pdhLive = {on: f => { handlers.push(f); }, feed: feed};
  if(PAGES.test(location.pathname)) handlers.push(() => { if(busy()) return false; location.reload(); });
  document.addEventListener('pdh:maint', e => feed(e.detail));

  // Ohne das Wartungsband (Leitstand, Terminal, eingebettete Ansicht) selbst fragen.
  async function poll(){
    if(document.hidden) return;
    if(document.getElementById('maint-band') && !document.documentElement.classList.contains('pdh-embedded')) return;
    try {
      const r = await fetch('/wartung/status', {credentials: 'same-origin', cache: 'no-store', pdhQuiet: true});
      feed(await r.json());
    } catch(e) { /* offline: alter Stand bleibt */ }
  }
  setInterval(run, 3000);
  setInterval(poll, 15000);
  setTimeout(poll, 3000);
})();

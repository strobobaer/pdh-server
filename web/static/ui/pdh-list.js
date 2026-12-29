/* Baustein „Liste“ (list_block.go): Spalten ein- und ausblenden, Drucken.
   Eine Liste markiert ihre Tabelle mit data-list-cols="<Name>", jede abwählbare
   Spalte mit data-col="<Schlüssel>" an th und td. Die Wahl merkt sich der Browser
   je Liste (localStorage). Menüband: Aktionen list-cols und list-print (pdh-frame.js). */
(function () {
  'use strict';
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var KEY = 'pdh_list_cols_';
  var opener = null; // Taste, die das Fenster geöffnet hat (Fokus kehrt dorthin zurück)

  function hidden(name) {
    try { return JSON.parse(localStorage.getItem(KEY + name) || '[]') || []; } catch (e) { return []; }
  }
  function store(name, list) {
    try { localStorage.setItem(KEY + name, JSON.stringify(list)); } catch (e) {}
  }
  function apply(table) {
    var off = hidden(table.getAttribute('data-list-cols'));
    table.querySelectorAll('[data-col]').forEach(function (c) {
      c.classList.toggle('lb-off', off.indexOf(c.getAttribute('data-col')) >= 0);
    });
  }
  function closePop(keepFocus) {
    var p = document.getElementById('lb-cols-pop');
    if (!p) return;
    var back = p.contains(document.activeElement);
    p.remove();
    if (opener) {
      opener.setAttribute('aria-expanded', 'false');
      if (back && !keepFocus && typeof opener.focus === 'function') opener.focus();
    }
    opener = null;
  }
  function cols(anchor) {
    var table = document.querySelector('table[data-list-cols]');
    if (!table) return;
    if (document.getElementById('lb-cols-pop')) { closePop(); return; }
    opener = anchor || document.activeElement;
    if (opener && opener.setAttribute) opener.setAttribute('aria-expanded', 'true');
    var name = table.getAttribute('data-list-cols');
    var off = hidden(name);
    var pop = document.createElement('div');
    pop.id = 'lb-cols-pop';
    pop.className = 'lb-cols-pop';
    pop.setAttribute('data-saver-ignore', ''); // Spalten werden sofort gemerkt, keine offene Arbeit
    pop.setAttribute('role', 'dialog');
    pop.setAttribute('aria-label', T('Spalten'));
    var h = document.createElement('div');
    h.className = 'lb-cols-title';
    h.textContent = T('Spalten zeigen');
    pop.appendChild(h);
    table.querySelectorAll('thead th[data-col]').forEach(function (th) {
      var k = th.getAttribute('data-col');
      var lab = document.createElement('label');
      var cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.checked = off.indexOf(k) < 0;
      cb.addEventListener('change', function () {
        var now = hidden(name).filter(function (x) { return x !== k; });
        if (!cb.checked) now.push(k);
        store(name, now);
        apply(table);
      });
      lab.appendChild(cb);
      lab.appendChild(document.createTextNode(' ' + (th.textContent || k).trim()));
      pop.appendChild(lab);
    });
    var done = document.createElement('button');
    done.type = 'button';
    done.className = 'btn btn-small';
    done.textContent = T('Schließen');
    done.addEventListener('click', function () { closePop(); });
    pop.appendChild(done);
    var host = document.querySelector('.lb-tools');
    if (!host) { // Liste ohne Werkzeugzeile: Anker über der Karte, sonst liegt das Fenster unter der Fußzeile
      var card = table.closest('.card') || table;
      host = document.createElement('div');
      host.className = 'lb-tools';
      card.parentNode.insertBefore(host, card);
    }
    host.appendChild(pop);
    var first = pop.querySelector('input');
    if (first) first.focus();
  }
  document.addEventListener('keydown', function (e) { if (e.key === 'Escape') closePop(); });
  document.addEventListener('click', function (e) {
    var t = e.target.closest('[data-list-action]');
    if (t) {
      e.preventDefault();
      e.stopPropagation();
      if (t.getAttribute('data-list-action') === 'cols') cols(t); else window.pdhPrint.page();
      return;
    }
    var p = document.getElementById('lb-cols-pop');
    if (p && !p.contains(e.target) && !e.target.closest('[data-ribbon-action="list-cols"]')) closePop(true);
  });
  function init() { document.querySelectorAll('table[data-list-cols]').forEach(apply); }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init); else init();
  window.pdhList = { cols: cols, print: function () { window.pdhPrint.page(); } };
})();

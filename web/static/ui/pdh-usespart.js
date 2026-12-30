/* Ersatzteile am Gerät eintragen (Stammdaten einer Anlage, Block „Standort und Zugehörigkeit“).
   Suche nach Nummer oder Name über GET /infrastructure/<id>/parts-search; der Server nennt nur Teile,
   die die Person sehen darf. Das gewählte Teil steht in <input name="uses_add">.
   Andere Seiten nennen ihre Suche in data-uses-url; data-uses-go sendet das Formular nach der Auswahl ab.
   Markup: <div data-uses-pick="<Anlagen-ID>" data-t-none="…" data-t-fail="…"> mit data-up="q|hits|id|sel".
   Fremde Texte kommen nur als textContent in die Seite. */
(function () {
  'use strict';
  var timers = new WeakMap(), seqs = new WeakMap();

  function part(box, n) { return box.querySelector('[data-up="' + n + '"]'); }
  function label(p) { return (p.number ? p.number + ' · ' : '') + p.name + (p.unit ? ' (' + p.unit + ')' : ''); }

  function render(box, list, text) {
    var hits = part(box, 'hits');
    hits.textContent = '';
    if (text) {
      var m = document.createElement('div');
      m.className = 'rec-sub';
      m.textContent = text;
      hits.appendChild(m);
      return;
    }
    list.forEach(function (p) {
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'btn btn-sm';
      b.style.cssText = 'display:block;width:100%;text-align:left;margin-top:4px';
      b.textContent = label(p);
      b.addEventListener('click', function () {
        part(box, 'id').value = p.id;
        part(box, 'sel').textContent = label(p);
        part(box, 'q').value = '';
        hits.textContent = '';
        var qty = box.querySelector('[name="uses_add_qty"]');
        if (qty) qty.focus();
        if (box.hasAttribute('data-uses-go')) part(box, 'id').form.requestSubmit(); // Auswahl öffnet gleich die Seite
      });
      hits.appendChild(b);
    });
  }

  function search(box) {
    var q = part(box, 'q').value.trim();
    var n = (seqs.get(box) || 0) + 1;
    seqs.set(box, n);
    if (q.length < 2) { render(box, [], ''); return; }
    fetch((box.getAttribute('data-uses-url') || '/infrastructure/' + encodeURIComponent(box.getAttribute('data-uses-pick')) + '/parts-search') + '?q=' + encodeURIComponent(q), { credentials: 'same-origin', cache: 'no-store' })
      .then(function (res) { return res.json().then(function (d) { return { ok: res.ok, d: d }; }); })
      .then(function (x) {
        if (seqs.get(box) !== n) return; // eine neuere Suche läuft
        if (!x.ok) { render(box, [], box.getAttribute('data-t-fail') || ''); return; }
        var list = (x.d && x.d.results) || [];
        render(box, list, list.length ? '' : (box.getAttribute('data-t-none') || ''));
      })
      .catch(function () { if (seqs.get(box) === n) render(box, [], box.getAttribute('data-t-fail') || ''); });
  }

  document.addEventListener('input', function (e) {
    var q = e.target.closest && e.target.closest('[data-up="q"]');
    var box = q && q.closest('[data-uses-pick]');
    if (!box) return;
    // wer neu tippt, hat die frühere Auswahl verworfen
    part(box, 'id').value = '';
    part(box, 'sel').textContent = '';
    clearTimeout(timers.get(box));
    timers.set(box, setTimeout(function () { search(box); }, 250));
  });
  // Enter in der Suche sucht, schickt das Formular aber nicht ab
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Enter') return;
    var q = e.target.closest && e.target.closest('[data-up="q"]');
    var box = q && q.closest('[data-uses-pick]');
    if (!box) return;
    e.preventDefault();
    clearTimeout(timers.get(box));
    search(box);
  });
})();

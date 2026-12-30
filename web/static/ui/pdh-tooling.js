// Werkzeugarchiv: Schritte des Assistenten „Werkzeugwechsel“, abhängige Felder, weitere Zeilen der
// Reihenerfassung. Läuft auch am Terminal (Texte deutsch, Adresse der Vorschläge in data-tl-suggest-url). Ohne dieses Skript stehen alle Felder untereinander und lassen sich genauso absenden.
(function () {
  'use strict';
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  var all = function (sel, el) { return Array.prototype.slice.call((el || document).querySelectorAll(sel)); };

  function amount(el) { return Number(el.value.trim().replace(',', '.')) || 0; }

  // Feld [data-tl-when="name=a,b"] zeigen, wenn der Schalter [data-tl-switch=name] a oder b hat
  function switches() {
    var now = {};
    all('[data-tl-switch]').forEach(function (s) {
      if (s.type === 'radio' && (!s.checked || s.disabled)) return;
      now[s.getAttribute('data-tl-switch')] = s.hasAttribute('data-tl-positive') ? (amount(s) > 0 ? '1' : '0') : s.getAttribute('data-tl-value') || s.value;
    });
    all('[data-tl-when]').forEach(function (el) {
      var p = el.getAttribute('data-tl-when').split('=');
      el.hidden = p[1].split(',').indexOf(now[p[0]]) < 0;
      if (el.style.display === 'none' || el.hidden) el.style.display = el.hidden ? 'none' : '';
    });
  }

  function none(form) { // „Nichts einbauen“ sperrt die Auswahl
    var n = form.querySelector('[data-tl-none]');
    all('[name=rein]', form).forEach(function (r) { r.disabled = !!(n && n.checked) || r.getAttribute('data-tl-blocked') !== null; });
  }

  // Vorschläge des Zählers zum gewählten Zeitpunkt. Übernommen wird nie von selbst; ein schon übernommener, jetzt
  // anderer Vorschlag wird wieder geleert.
  function suggests(form, done) {
    var when = form.querySelector('[name=at]'), place = form.querySelector('[name=stelle]'), boxes = all('[data-tl-suggest]', form);
    if (!boxes.length || !when || !place) return;
    var asked = when.value;
    when.addEventListener('change', function () {
      if (when.value === asked) return;
      var mine = asked = when.value;
      fetch((form.getAttribute('data-tl-suggest-url') || '/werkzeuge/wechsel/vorschlag') + '?stelle=' + encodeURIComponent(place.value) + '&at=' + encodeURIComponent(mine), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.json() : []; })
        .catch(function () { return []; })
        .then(function (list) {
          if (mine !== asked) return;
          boxes.forEach(function (box) {
            var id = box.getAttribute('data-tl-suggest'), u = list.filter(function (x) { return x.id === id; })[0] || { value: '', text: '' };
            var field = form.querySelector('[name="w_' + id + '"]'), took = form.querySelector('[name="u_' + id + '"]');
            box.querySelector('small').textContent = u.text;
            box.querySelector('[data-tl-take]').setAttribute('data-value', u.value);
            box.hidden = !u.value;
            box.style.display = u.value ? '' : 'none';
            if (took.value && field.value !== u.value) field.value = took.value = '';
          });
          done();
        });
    });
  }

  function wizard(form) {
    var steps = all('[data-tl-step]', form), at = 0;
    var head = form.querySelector('[data-tl-steps]'), nav = form.querySelector('[data-tl-nav]');
    var back = nav.querySelector('[data-tl-back]'), next = nav.querySelector('[data-tl-next]');
    var sum = form.querySelector('[data-tl-summary]'), msg = form.querySelector('[data-tl-msg]');
    form.noValidate = true; // Pflichtfelder prüft „Weiter“ je Schritt, der Server am Ende

    function text(name) {
      var el = all('[name="' + name + '"]', form).filter(function (x) { return !x.closest('[hidden]') || x.closest('[data-tl-step]'); });
      for (var i = 0; i < el.length; i++) {
        var x = el[i];
        if (x.disabled) continue;
        if (x.type === 'radio' || x.type === 'checkbox') {
          if (x.checked && !(x.closest('[data-tl-when]') || {}).hidden) return x.getAttribute('data-tl-label') || x.parentNode.textContent.trim();
        } else if (x.tagName === 'SELECT') {
          if (x.value && !(x.closest('[data-tl-when]') || {}).hidden) return x.selectedOptions[0].textContent.trim();
        } else if (x.value) {
          return x.type === 'datetime-local' ? x.value.replace(/^(\d+)-(\d+)-(\d+)T(\d+:\d+).*$/, '$3.$2.$1 $4') : x.value;
        }
      }
      return '';
    }
    function join() { return Array.prototype.filter.call(arguments, Boolean).join(' · '); }

    suggests(form, function () { if (at === steps.length - 1) summary(); });

    function summary() {
      sum.textContent = '';
      var rows = [];
      var split = all('[data-tl-part]', form).filter(function (x) { return amount(x) > 0; }).map(function (x) { return x.value.trim() + ' ' + x.getAttribute('data-tl-part'); }).join(', ');
      if (split) rows.push([T('Raus'), join(text('warum'), text('reason_id'), split, text('retire_reason_id'))]);
      if (form.querySelector('[name=ziel]')) rows.push([T('Raus'), join(text('warum'), text('reason_id'), text('ziel'), text('retire_reason_id'))]);
      rows.push([T('Wann'), text('at')]);
      var run = all('[data-tl-unit]', form).filter(function (x) { return x.value; });
      var knife = function (x) { return x.name.indexOf('w_m_') === 0; };
      [[T(form.querySelector('[name=messer_einsatz]') ? 'Laufleistung Kopf' : 'Laufleistung'), run.filter(function (x) { return !knife(x); })], [T('Laufleistung Messer'), run.filter(knife)]].forEach(function (g) {
        if (g[1].length) rows.push([g[0], g[1].map(function (x) { return x.value + ' ' + x.getAttribute('data-tl-unit'); }).join(', ')]);
      });
      var inQty = form.querySelector('[name=in_qty]'), part = form.querySelector('[name=rein]:checked');
      var count = inQty && part && !inQty.closest('[data-tl-when]').hidden && inQty.value ? inQty.value.trim() + ' ' + (part.getAttribute('data-tl-of') || '') : '';
      var inside = part && !part.disabled && part.getAttribute('data-tl-knives'); // nur an Köpfen; leer = ohne Messer
      rows.push([T('Rein'), text('nichts') || join(count, text('rein'), inside ? T('Messer') + ': ' + inside : inside === '' && T('ohne Messer')) || '–']);
      if (text('note')) rows.push([T('Bemerkung'), text('note')]);
      rows.forEach(function (r) {
        var d = document.createElement('div'), a = document.createElement('dt'), b = document.createElement('dd');
        a.textContent = r[0];
        b.textContent = r[1];
        d.append(a, b);
        sum.appendChild(d);
      });
    }

    // wie toolingPosNum (tooling.go): „1.500“ kann 1500 oder 1,5 heißen und wird nicht angenommen
    function number(v) {
      v = v.trim();
      if (!v) return true;
      if (/^[1-9]\d{0,2}(\.\d{3})+$/.test(v)) return false;
      return /^(\d+([.,]\d*)?|[.,]\d+|\d{1,3}(\.\d{3})+,\d*)$/.test(v);
    }

    function missing(step) { // erstes fehlendes Pflichtfeld des Schritts
      var need = function (name, text) {
        var el = step.querySelector('[name="' + name + '"]');
        var set = el && (el.type === 'radio' ? step.querySelector('[name="' + name + '"]:checked') : el.value);
        return el && !set && !(el.closest('[data-tl-when]') || {}).hidden ? [el, text] : null;
      };
      var bad = all('[data-tl-unit]', step).filter(function (x) { return !number(x.value); })[0];
      if (bad) return [bad, 'Bitte eine Zahl eintragen, z. B. 1200 oder 0,5 – ohne Tausenderpunkt.'];
      var m = need('reason_id', 'Bitte einen Grund wählen.') || need('retire_reason_id', 'Bitte einen Grund wählen.');
      if (m) return m;
      var split = step.querySelector('[data-tl-split]');
      if (split) { // die ganze ausgebaute Menge muss verteilt sein
        var parts = all('[data-tl-part]', split), sum = parts.reduce(function (n, x) { return n + amount(x); }, 0);
        if (Math.abs(sum - Number(split.getAttribute('data-tl-split'))) > 0.0005) return [parts[0], 'Bitte die ganze ausgebaute Menge aufteilen.'];
      }
      if (step.querySelector('[data-tl-list],[data-tl-none]') && !step.querySelector('[name=rein]:checked:not(:disabled)') && !step.querySelector('[data-tl-none]:checked')) {
        return [step.querySelector('[name=rein],[data-tl-none]'), 'Bitte ein Werkzeug wählen.'];
      }
      return tooMany(step);
    }

    // Einbaumenge gegen den Bestand am gewählten Lagerort; dieselben Regeln prüft der Server beim Buchen
    function tooMany(step) {
      var el = step.querySelector('[name=in_qty]'), part = step.querySelector('[name=rein]:checked');
      if (!el || !part || el.closest('[data-tl-when]').hidden) return null;
      var v = el.value.trim(), n = number(v) ? Number((v.indexOf(',') < 0 ? v : v.replace(/\./g, '')).replace(',', '.')) : 0;
      if (!(n > 0)) return [el, 'Bitte angeben, wie viele eingebaut werden – eine Zahl größer als 0.'];
      if (n > Number(part.getAttribute('data-tl-have')) + 0.0005) return [el, 'So viele liegen dort nicht.'];
      return part.hasAttribute('data-tl-whole') && n % 1 ? [el, 'Bitte eine ganze Zahl angeben.'] : null;
    }

    function show(i, focus) {
      at = Math.max(0, Math.min(steps.length - 1, i));
      steps.forEach(function (s, n) { s.style.display = n === at ? '' : 'none'; });
      all('li', head).forEach(function (li, n) { if (n === at) li.setAttribute('aria-current', 'step'); else li.removeAttribute('aria-current'); });
      back.disabled = at === 0;
      next.hidden = at === steps.length - 1;
      next.style.display = next.hidden ? 'none' : '';
      if (at === steps.length - 1) summary();
      form.dispatchEvent(new CustomEvent('tl:step', { bubbles: true, detail: steps[at].getAttribute('data-tl-key') || 'check' }));
      if (focus) { steps[at].tabIndex = -1; steps[at].focus({ preventScroll: true }); }
    }

    steps.forEach(function (s, n) {
      var li = document.createElement('li');
      li.textContent = (n + 1) + ' ' + s.getAttribute('data-tl-step');
      head.appendChild(li);
    });
    head.hidden = nav.hidden = sum.hidden = false;
    form.querySelector('[data-tl-sumhead]').hidden = false;
    back.addEventListener('click', function () { msg.hidden = true; show(at - 1, true); });
    next.addEventListener('click', function () {
      var m = missing(steps[at]);
      msg.hidden = !m;
      all('[data-tl-unit],[name=in_qty]', steps[at]).forEach(function (x) { if (m && m[0] === x) x.setAttribute('aria-invalid', 'true'); else x.removeAttribute('aria-invalid'); });
      if (m) { msg.textContent = T(m[1]); m[0].focus(); return; }
      show(at + 1, true);
    });
    form.addEventListener('keydown', function (e) { // Eingabetaste geht weiter, statt halb Fertiges abzusenden
      if (e.key !== 'Enter' || at === steps.length - 1 || /^(BUTTON|A|TEXTAREA)$/.test(e.target.tagName)) return;
      e.preventDefault();
      if (e.target.matches('[data-tl-filter]') && e.target.value.trim()) { // Scan oder Suche: weiter nur mit genau einem Treffer
        if (!scanned(e.target)) return;
      }
      next.click();
    });
    function scanned(field) { // wählt und sagt, warum nichts gewählt ist
      var why = filter(field, true), hint = form.querySelector('[data-tl-nohit]');
      msg.hidden = true;
      if (why && why !== 'none') { // über der Liste, dort sieht man ihn auch auf kleinen Bildschirmen
        hint.textContent = T(why);
        hint.hidden = false;
        hint.scrollIntoView({ block: 'nearest' });
      }
      return !why;
    }
    form.addEventListener('pdh:scan', function (e) { scanned(e.target); }); // Handscanner ohne Feld, Kamera
    ['change', 'input'].forEach(function (ev) {
      form.addEventListener(ev, function (e) {
        if (!msg.hidden && !missing(steps[at])) msg.hidden = true; // der Hinweis hat sich erledigt
      });
    });
    var start = steps.findIndex(function (s) { return s.getAttribute('data-tl-key') === form.getAttribute('data-tl-start'); });
    show(start < 0 ? 0 : start);
  }

  // Suche und Scanner: Gewählt wird nur, was genau passt (QR-Code, Nummer oder Gravur). Alles andere grenzt nur die Liste ein:
  // Ist das Werkzeug mit der Gravur „7“ gerade nicht im Lager, darf nicht WZ-00017 gewählt sein.
  // Jede andere Wahl, die nicht zur Eingabe passt, fällt weg – auch eine angetippte oder vorgewählte: Sonst würde nach einem
  // Scan ohne Treffer das alte Werkzeug gebucht. Liefert '' (gewählt), 'none' (kein Treffer) oder den Grund.
  var picked = null, nohit = '';
  // strict (Scan, Eingabetaste): Die bisherige Wahl fällt immer weg. Passen mehrere, kann das Angetippte das falsche sein.
  function filter(input, strict) {
    var q = input.value.trim().toLowerCase(), qr = q.match(/\/werkzeuge\/([0-9a-f-]{36})(?:[/?#]|$)/);
    var list = all('[data-tl-find]'), radio = function (l) { return l.querySelector('[name=rein]'); };
    var same = function (key) { return function (l) { return q && (l.getAttribute(key) || '').toLowerCase() === q; }; };
    var hits = qr ? list.filter(function (l) { return radio(l).value.toLowerCase() === qr[1]; })
      : list.filter(function (l) { return l.getAttribute('data-tl-find').toLowerCase().indexOf(q) >= 0; });
    var num = list.filter(same('data-tl-num')), eng = list.filter(same('data-tl-eng'));
    var one = qr ? hits : num.length === 1 ? num : eng;
    list.forEach(function (l) { l.style.display = hits.indexOf(l) >= 0 ? '' : 'none'; });
    if (picked && picked.checked) picked.checked = false;
    picked = null;
    var keep = strict ? [] : one.length ? one : hits;
    list.forEach(function (l) { if (q && keep.indexOf(l) < 0) radio(l).checked = false; });
    if (q && one.length === 1 && !radio(one[0]).disabled) {
      picked = radio(one[0]);
      picked.checked = true;
      picked.dispatchEvent(new Event('change', { bubbles: true }));
    }
    var none = document.querySelector('[data-tl-nohit]');
    if (none) {
      if (!nohit) nohit = none.textContent;
      none.textContent = nohit;
      none.hidden = !!hits.length;
      if (!hits.length) none.scrollIntoView({ block: 'nearest' });
    }
    switches();
    return picked ? '' : !hits.length ? 'none' : !one.length ? 'Nummer und Gravur passen nicht genau. Bitte das richtige Werkzeug antippen.'
      : one.length === 1 && radio(one[0]).getAttribute('data-tl-blocked') !== null ? 'Die Messer in diesem Kopf sind noch nicht als scharf gemeldet.'
      : one.length > 1 ? 'Mehrere Werkzeuge passen. Bitte eines antippen.'
      : '„Nichts einbauen“ ist angekreuzt. Bitte den Haken entfernen und noch einmal scannen.';
  }

  // clock: Uhrzeit des Servers beim Öffnen (Ortszeit ohne Zone) plus die seither vergangene Zeit, minus minutes. Gerechnet wird
  // ohne Zeitzone: Die Uhr des Geräts darf falsch gestellt sein oder in einer anderen Zone laufen.
  var opened = Date.now();
  function clock(server, passed, minutes) {
    return new Date(Date.parse(server + ':00Z') + passed - minutes * 60000).toISOString().slice(0, 16);
  }

  // Terminal: ohne Netz nicht absenden – sonst ersetzt die Fehlerseite des Browsers das ausgefüllte Formular.
  function whenOnline(form) {
    var msg = form.querySelector('[data-tl-msg]'), busy = false;
    form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (busy) return;
      busy = true;
      var stop = new AbortController(), timer = setTimeout(function () { stop.abort(); }, 5000);
      fetch(form.getAttribute('data-tl-online'), { cache: 'no-store', signal: stop.signal })
        .then(function (r) { if (r.status >= 500) throw new Error(r.status); msg.hidden = true; form.submit(); setTimeout(function () { busy = false; }, 3000); })
        .catch(function () { busy = false; msg.textContent = T('Keine Verbindung – bitte nochmal versuchen. Es ist nichts gebucht.'); msg.hidden = false; })
        .then(function () { clearTimeout(timer); });
    });
  }

  function addRow(table) {
    var body = table.tBodies[0], tr = body.rows[body.rows.length - 1].cloneNode(true);
    all('input', tr).forEach(function (i) { i.value = ''; });
    all('select', tr).forEach(function (s) { s.selectedIndex = 0; });
    all('.tl-err', tr).forEach(function (e) { e.remove(); });
    body.appendChild(tr);
    tr.querySelector('input').focus();
  }

  document.addEventListener('change', function (e) {
    if (e.target.matches('[data-tl-switch]')) switches();
    if (e.target.name === 'rein' && e.target !== picked) picked = null; // von Hand gewählt: bleibt
    if (e.target.name === 'rein' && document.querySelector('[data-tl-nohit]')) document.querySelector('[data-tl-nohit]').hidden = true;
    if (e.target.matches('[data-tl-none]')) { none(e.target.form); switches(); }
    if (e.target.matches('[data-tl-all]')) all('[data-tl-one]').forEach(function (c) { c.checked = e.target.checked; });
  });
  document.addEventListener('input', function (e) {
    if (e.target.matches('[data-tl-filter]')) filter(e.target);
    if (e.target.matches('[data-tl-positive]')) switches();
    if (e.target.matches('[data-tl-unit]')) e.target.form.querySelector('[name="u_' + e.target.name.slice(2) + '"]').value = ''; // von Hand geändert
  });
  document.addEventListener('click', function (e) {
    var add = e.target.closest('[data-tl-add-row]'), fault = e.target.closest('[data-tl-fault]');
    if (e.target.closest('[data-tl-sharp-all]')) {
      all('[data-tl-result]').forEach(function (s) { if (!s.value) s.value = 'sharpened'; });
      switches();
    }
    var take = e.target.closest('[data-tl-take]'); // Vorschlag übernehmen – nie von selbst
    if (take) {
      var unit = take.getAttribute('data-tl-take');
      document.getElementById('tl-w-' + unit).value = take.getAttribute('data-value');
      take.form.querySelector('[name="u_' + unit + '"]').value = '1';
    }
    var ago = e.target.closest('[data-tl-ago]'); // Terminal: Zeitpunkt mit einem Tipp – so viele Minuten vor jetzt
    if (ago) {
      var when = ago.form.querySelector('[name=at]');
      when.value = clock(ago.form.getAttribute('data-tl-now'), Date.now() - opened, Number(ago.getAttribute('data-tl-ago')));
      when.dispatchEvent(new Event('change', { bubbles: true }));
    }
    if (add) addRow(document.querySelector('[data-tl-rows]'));
    if (fault) window.pdhCreate('fault', { infra_id: fault.dataset.infra, infra_label: fault.dataset.label });
  });

  all('[data-tl-scanrow],[data-tl-filter],[data-tl-add-row],[data-tl-all],[data-tl-all-text],[data-tl-take],[data-tl-sharp-all]').forEach(function (el) { el.hidden = false; });
  if (typeof window.pdhCreate === 'function') all('[data-tl-fault]').forEach(function (el) { el.hidden = false; });
  all('table.tl-row').forEach(function (t) { // Beschriftung je Feld für die schmale Ansicht (pdh.css)
    var head = all('thead th', t).map(function (th) { return th.querySelector('[data-tl-all]') ? '' : th.textContent.trim(); });
    all('tbody tr', t).forEach(function (tr) {
      all('td', tr).forEach(function (td, i) { if (head[i]) td.setAttribute('data-label', head[i]); });
    });
  });
  all('[data-tl-wizard]').forEach(none);
  all('[data-tl-ask]').forEach(function (f) { suggests(f, function () {}); });
  switches();
  all('[data-tl-wizard]').forEach(function (f) { wizard(f); if (f.getAttribute('data-tl-online')) whenOnline(f); });
})();

// Stammdaten anlegen (0.90.0): ein Fenster für Hersteller/Lieferanten und Kostenstellen – aus dem „+“ neben
// einem Auswahlfeld (data-md-add, data-md-target) und aus dem Menüband (Aktion md-add, pdh-frame.js).
// Der Server (masterdata_web.go) sieht nach, ob es den Eintrag schon gibt, und liefert dann den vorhandenen.
// Der Eintrag erscheint sofort in allen passenden Auswahlfeldern der Seite; im Feld, aus dem das Fenster
// geöffnet wurde (bzw. im einzigen leeren Feld der Art), ist er gewählt.
(function () {
  'use strict';
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };

  function picker(kind) { return kind === 'kostenstelle' ? '[data-cost-center-picker]' : '[data-directory-picker]'; }

  function field(label, name, max) {
    var w = document.createElement('label');
    w.className = 'md-add-field';
    var s = document.createElement('span');
    s.className = 'form-label';
    s.textContent = label;
    var i = document.createElement('input');
    i.className = 'form-input';
    i.name = name;
    i.maxLength = max;
    i.autocomplete = 'off';
    w.appendChild(s);
    w.appendChild(i);
    return w;
  }

  function dialog() {
    var d = document.getElementById('md-add-dlg');
    if (d) return d;
    d = document.createElement('dialog');
    d.id = 'md-add-dlg';
    d.className = 'tree-dlg';
    d.innerHTML = '<form method="dialog"><h3 class="tree-dlg-title"></h3><div class="md-add-fields"></div>' +
      '<p class="sel-add-err" role="alert" hidden></p>' +
      '<div class="tree-dlg-actions"><button class="btn" value="cancel" formnovalidate></button><button class="btn btn-primary" value="ok"></button></div></form>';
    document.body.appendChild(d);
    d.querySelector('[value=cancel]').textContent = T('Abbrechen');
    d.querySelector('[value=ok]').textContent = T('Anlegen');
    d.addEventListener('click', function (e) { if (e.target === d) d.close('cancel'); });
    return d;
  }

  // fits: passt der Eintrag zur Art des Auswahlfelds (Hersteller, Lieferant, alle)?
  function fits(sel, kind, res) {
    if (kind === 'kostenstelle') return true;
    var k = sel.getAttribute('data-kind') || 'manufacturer';
    return k === 'all' || res.kind === 'both' || res.kind === k;
  }

  function put(sel, res, choose) {
    var opt = null;
    for (var i = 0; i < sel.options.length; i++) if (sel.options[i].value === res.id) opt = sel.options[i];
    if (!opt) {
      opt = document.createElement('option');
      opt.value = res.id;
      opt.textContent = res.label;
      sel.appendChild(opt);
    }
    if (choose && sel.value !== res.id) {
      sel.value = res.id;
      sel.dispatchEvent(new Event('change', { bubbles: true }));
    }
  }

  function post(kind, data) {
    return fetch('/stammdaten/neu/' + kind, {
      method: 'POST', body: new URLSearchParams(data), credentials: 'same-origin',
      headers: { 'X-Requested-With': 'fetch', 'Accept': 'application/json' }
    }).then(function (res) {
      if (res.redirected && typeof window.pdhLoggedOut === 'function' && window.pdhLoggedOut(res.url)) throw new Error(T('Die Anmeldung ist abgelaufen. Bitte neu anmelden.'));
      if (!res.ok) return res.text().then(function (t) {
        var m = typeof window.pdhErrText === 'function' ? window.pdhErrText(res.status, res.headers.get('Content-Type'), t) : t;
        throw new Error(m || T('Nicht angelegt'));
      });
      return res.json();
    });
  }

  function open(kind, target) {
    kind = kind === 'kostenstelle' ? 'kostenstelle' : 'partner';
    var d = dialog(), box = d.querySelector('.md-add-fields'), err = d.querySelector('.sel-add-err'), ok = d.querySelector('[value=ok]');
    box.textContent = '';
    var number = null, name, art = null;
    if (kind === 'kostenstelle') {
      d.querySelector('.tree-dlg-title').textContent = T('Kostenstelle hinzufügen');
      number = field(T('Nummer'), 'number', 20);
      box.appendChild(number);
      name = field(T('Name'), 'name', 255);
      box.appendChild(name);
    } else {
      d.querySelector('.tree-dlg-title').textContent = T('Hersteller/Lieferant hinzufügen');
      name = field(T('Name'), 'name', 200);
      box.appendChild(name);
      var w = document.createElement('label');
      w.className = 'md-add-field';
      w.innerHTML = '<span class="form-label"></span><select class="form-input" name="kind"><option value="manufacturer"></option><option value="supplier"></option><option value="both"></option></select>';
      w.querySelector('span').textContent = T('Art');
      art = w.querySelector('select');
      art.options[0].textContent = T('Hersteller');
      art.options[1].textContent = T('Lieferant');
      art.options[2].textContent = T('Hersteller & Lieferant');
      art.value = target && target.getAttribute('data-kind') === 'supplier' ? 'supplier' : 'manufacturer';
      box.appendChild(w);
    }
    var first = (number || name).querySelector('input');
    err.hidden = true;
    ok.disabled = false;
    ok.onclick = function (e) {
      e.preventDefault();
      var data = { name: name.querySelector('input').value.trim() };
      if (number) data.number = number.querySelector('input').value.trim();
      if (art) data.kind = art.value;
      var miss = number && !data.number ? T('Bitte eine Nummer eingeben') : (!data.name ? T('Bitte einen Namen eingeben') : '');
      if (miss) { err.textContent = miss; err.hidden = false; (number && !data.number ? number : name).querySelector('input').focus(); return; }
      ok.disabled = true;
      post(kind, data).then(function (res) {
        var all = Array.prototype.filter.call(document.querySelectorAll(picker(kind)), function (s) { return fits(s, kind, res); });
        var pick = target && all.indexOf(target) >= 0 ? target : null;
        if (!pick && !target) {
          var empty = all.filter(function (s) { return !s.value; });
          if (empty.length === 1) pick = empty[0];
        }
        all.forEach(function (s) { put(s, res, s === pick); });
        d.close('ok');
        var msg = res.existing ? T('Gibt es schon – der vorhandene Eintrag wird verwendet:') : T('Angelegt:');
        if (typeof window.setGlobalStatus === 'function') {
          // Hinweis des Servers (z. B. gleicher Name unter anderer Nummer) als Warnung zeigen
          if (res.hint) window.setGlobalStatus('warn', msg + ' ' + res.label + ' – ' + res.hint);
          else window.setGlobalStatus('ok', msg + ' ' + res.label);
        }
        if (pick) pick.focus();
      }).catch(function (e2) {
        err.textContent = e2.message || String(e2);
        err.hidden = false;
        ok.disabled = false;
        first.focus();
      });
    };
    box.onkeydown = function (e) { if (e.key === 'Enter' && e.target.tagName === 'INPUT') { e.preventDefault(); ok.click(); } };
    d.showModal();
    first.focus();
  }

  window.pdhMasterAdd = open;

  document.addEventListener('click', function (e) {
    var btn = e.target.closest && e.target.closest('[data-md-add]');
    if (!btn) return;
    e.preventDefault();
    var id = btn.getAttribute('data-md-target');
    open(btn.getAttribute('data-md-add'), id ? document.getElementById(id) : null);
  });
})();

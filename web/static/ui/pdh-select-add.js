// „+“ neben Auswahlfeldern: neuen Auswahlwert direkt am Feld anlegen (Anwender 08.12.2026).
//
// Markup (Vorlage widgets/select_add.gohtml): ein <select data-opt-field="<Feld-ID>"> und
// daneben ein Knopf [data-add-url="/fieldsets/fields/<Feld-ID>/options"] mit
// data-add-field="<Feld-ID>" und data-add-perm="<Recht>" (nur sichtbar mit Recht, der Server
// prüft es erneut). Der Knopf öffnet ein kleines Fenster mit einem Namensfeld; der Server legt
// den Wert an (Doppelte ohne Groß-/Kleinschreibung werden abgelehnt), das Skript wählt ihn im
// Feld aus und ergänzt ihn in allen anderen offenen Feldern derselben Definition der Seite.
// Die Knöpfe können per htmx nachgeladen werden – deshalb Ereignisse am Dokument.
(function () {
  'use strict';

  function dialog() {
    var d = document.getElementById('select-add-dlg');
    if (d) return d;
    d = document.createElement('dialog');
    d.id = 'select-add-dlg';
    d.className = 'tree-dlg';
    d.innerHTML = '<form method="dialog"><h3 class="tree-dlg-title"></h3>' +
      '<input type="text" class="form-input sel-add-name" maxlength="100" autocomplete="off">' +
      '<p class="sel-add-err" role="alert" hidden></p>' +
      '<div class="tree-dlg-actions"><button class="btn" value="cancel" formnovalidate></button><button class="btn btn-primary" value="ok"></button></div></form>';
    document.body.appendChild(d);
    d.querySelector('.tree-dlg-title').textContent = pdhT('Neuen Eintrag anlegen');
    d.querySelector('.sel-add-name').setAttribute('aria-label', pdhT('Name des neuen Eintrags'));
    d.querySelector('[value=cancel]').textContent = pdhT('Abbrechen');
    d.querySelector('[value=ok]').textContent = pdhT('Anlegen');
    d.addEventListener('click', function (e) { if (e.target === d) d.close('cancel'); }); // daneben = abbrechen
    return d;
  }

  function fieldsOf(id) {
    var out = [];
    document.querySelectorAll('select[data-opt-field]').forEach(function (s) {
      if (s.getAttribute('data-opt-field') === id) out.push(s);
    });
    return out;
  }

  // key: Wert der Option, wenn er nicht der Name ist (Antwort des Servers mit „key“, z. B. Arten der Werkzeuge)
  function addOption(sel, name, choose, key) {
    var value = key || name;
    var found = null;
    for (var i = 0; i < sel.options.length; i++) if (sel.options[i].value === value) found = sel.options[i];
    if (!found) {
      found = document.createElement('option');
      found.value = value;
      found.textContent = name;
      sel.appendChild(found);
    }
    if (choose) {
      sel.value = value;
      sel.dispatchEvent(new Event('change', { bubbles: true }));
    }
  }

  function post(url, value) {
    return fetch(url, {
      method: 'POST', body: new URLSearchParams({ value: value }), credentials: 'same-origin',
      headers: { 'X-Requested-With': 'fetch' }
    }).then(function (res) {
      if (res.redirected && pdhLoggedOut(res.url)) throw new Error(pdhT('Die Anmeldung ist abgelaufen. Bitte neu anmelden.'));
      if (!res.ok) return res.text().then(function (t) { throw new Error(pdhErrText(res.status, res.headers.get('Content-Type'), t) || pdhT('Nicht angelegt')); });
      return res.json();
    });
  }

  function open(btn) {
    var url = btn.getAttribute('data-add-url'), id = btn.getAttribute('data-add-field') || '';
    var own = btn.parentNode ? btn.parentNode.querySelector('select[data-opt-field]') : null;
    var d = dialog(), input = d.querySelector('.sel-add-name'), err = d.querySelector('.sel-add-err'), ok = d.querySelector('[value=ok]');
    input.value = '';
    err.hidden = true;
    ok.disabled = false;
    // „Anlegen“ bleibt im Fenster, bis der Server geantwortet hat – Fehler stehen im Fenster
    ok.onclick = function (e) {
      e.preventDefault();
      var v = input.value.trim();
      if (!v) { err.textContent = pdhT('Bitte einen Namen eingeben'); err.hidden = false; input.focus(); return; }
      ok.disabled = true;
      post(url, v).then(function (j) {
        fieldsOf(id).forEach(function (s) { addOption(s, j.value, s === own, j.key); });
        if (own && !fieldsOf(id).length) addOption(own, j.value, true, j.key);
        d.close('ok');
      }).catch(function (e2) {
        err.textContent = e2.message || String(e2);
        err.hidden = false;
        ok.disabled = false;
        input.focus();
      });
    };
    input.onkeydown = function (e) { if (e.key === 'Enter') { e.preventDefault(); ok.click(); } };
    d.returnValue = '';
    d.showModal();
    input.focus();
  }

  document.addEventListener('click', function (e) {
    var btn = e.target.closest && e.target.closest('[data-add-url]');
    if (!btn || !btn.classList.contains('sel-add-btn')) return;
    e.preventDefault();
    open(btn);
  });
})();

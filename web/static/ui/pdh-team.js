// Zuweisungsfelder: Personen außerhalb der Instandhaltung (option[data-other]) stehen nur mit
// „Alle Abteilungen anzeigen“ zur Wahl (Vorlage widgets/team_all.gohtml, Regel internal/web/team.go).
// Die Optionen werden aus der Liste genommen (nicht nur versteckt, das kann Safari nicht) und beim
// Ankreuzen wieder eingesetzt. Ausgewählte und gespeicherte Personen bleiben immer stehen.
(function () {
  'use strict';
  var taken = new WeakMap(); // select -> [{node, parent, next}]
  var list = function (root, sel) { return Array.prototype.slice.call(root.querySelectorAll(sel)); };
  // Leereintrag, „unverändert“, „Mir selbst“ und Gruppen sind keine wählbaren Personen der Liste
  function isPerson(o) { return o.value !== '' && o.value !== '__keep__' && o.value !== 'me' && o.value !== '-' && !/^(g|group):/.test(o.value); }
  function restore(sel) {
    var t = taken.get(sel);
    if (!t) return;
    for (var i = t.length - 1; i >= 0; i--) t[i].parent.insertBefore(t[i].node, t[i].next && t[i].next.parentNode === t[i].parent ? t[i].next : null);
    taken.delete(sel);
  }
  function strip(sel) {
    var t = [];
    list(sel, 'option[data-other]').forEach(function (o) {
      if (o.selected || o.defaultSelected) return;
      t.push({ node: o, parent: o.parentNode, next: o.nextSibling });
      o.parentNode.removeChild(o);
    });
    if (t.length) taken.set(sel, t);
  }
  function update(scope) {
    var box = scope.querySelector('input[data-team-all]');
    if (!box) return;
    var sels = list(scope, 'select[data-team-select]');
    var others = false, team = false;
    sels.forEach(function (s) {
      restore(s);
      list(s, 'option').forEach(function (o) {
        if (o.hasAttribute('data-other')) others = true;
        else if (isPerson(o)) team = true;
      });
    });
    var nobody = others && !team;
    if (nobody) { box.checked = true; box.dataset.forced = '1'; }
    else if (box.dataset.forced) { box.checked = false; delete box.dataset.forced; }
    box.disabled = nobody;
    var label = box.closest('[data-team-box]');
    label.hidden = !others;
    var none = label.querySelector('[data-team-none]');
    if (none) none.hidden = !nobody;
    if (!box.checked) sels.forEach(strip);
  }
  function scopes(root) {
    var found = list(root, '[data-team-scope]');
    var up = root.closest ? root.closest('[data-team-scope]') : null;
    if (up && found.indexOf(up) < 0) found.push(up);
    return found;
  }
  function refresh(root) { scopes(root || document).forEach(update); }
  function scopeOf(sel) { return sel.closest('[data-team-scope]'); }

  window.pdhTeam = {
    refresh: refresh,
    // die Liste wurde neu gefüllt: Gemerktes gilt nicht mehr
    apply: function (sel) { taken.delete(sel); var s = scopeOf(sel); if (s) update(s); },
    // Wert per Skript setzen, auch wenn die Person gerade ausgeblendet ist
    set: function (sel, value) { restore(sel); sel.value = value; var s = scopeOf(sel); if (s) update(s); }
  };

  // Anlage im Bau: Wer ausgewählt ist und nicht zum Projekt gehört, wird genannt (construction_assign.go)
  function members(scope) {
    var hint = scope.querySelector('[data-cm-assign]');
    if (!hint) return;
    var ok = hint.getAttribute('data-members').split(' ');
    var names = [];
    list(scope, 'select[name=assignees] option, select[name=assigned_to] option, select[name=responsible_to] option').forEach(function (o) {
      if (o.selected && isPerson(o) && ok.indexOf(o.value) < 0 && names.indexOf(o.textContent) < 0) names.push(o.textContent);
    });
    hint.querySelector('[data-cm-warn]').hidden = !names.length;
    hint.querySelector('[data-cm-names]').textContent = names.join(', ');
    var add = hint.querySelector('[data-cm-add]');
    if (add) {
      add.hidden = !names.length;
      var box = add.querySelector('input');
      if (!names.length) box.checked = false;
      // nur angehakt bekommt der Haken einen Namen: Das Speichern der Seite nimmt jedes Feld mit Namen mit
      if (box.checked) box.name = 'add_project_members'; else box.removeAttribute('name');
    }
  }
  document.addEventListener('change', function (e) {
    var t = e.target, s = t && t.closest ? t.closest('[data-team-scope]') : null;
    if (s) members(s);
  });
  document.addEventListener('htmx:afterSettle', function () { list(document, '[data-team-scope]').forEach(members); });

  document.addEventListener('change', function (e) {
    var box = e.target;
    if (!box || !box.matches || !box.matches('input[data-team-all]')) return;
    var s = box.closest('[data-team-scope]');
    if (s) update(s);
  });
  // nachgeladene Teile (htmx oder fetch): neue Bereiche gleich einrichten
  function watch() {
    refresh(document);
    if (!window.MutationObserver) return;
    new MutationObserver(function (changes) {
      changes.forEach(function (c) {
        Array.prototype.forEach.call(c.addedNodes, function (n) {
          if (n.nodeType !== 1 || n.tagName === 'OPTION' || n.tagName === 'OPTGROUP') return;
          if (n.matches('[data-team-scope]') || n.querySelector('[data-team-scope]')) refresh(n.matches('[data-team-scope]') ? n.parentNode : n);
        });
      });
    }).observe(document.body, { childList: true, subtree: true });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', watch);
  else watch();
})();

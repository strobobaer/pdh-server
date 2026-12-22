/* Einstellungen des Widgets „Grafana“ (Startseite, Übersichten, Leitstand): füllt die Auswahllisten für Dashboard und Panel
   aus /dashboard/grafana/dashboards und /dashboard/grafana/panels. Das PDH holt die Listen mit der Anmeldung der Person aus
   Grafana. Geht das nicht (fremde Grafana-Adresse, nicht erreichbar), bleiben die Listen verborgen und die Kennung wird
   von Hand eingetragen. Die Listen laden erst, wenn jemand die Einstellung berührt; die Felder selbst (data-cfg) liest der
   Raster-Editor beim Speichern. Texte kommen als data-t-… aus der Vorlage. */
(function () {
  'use strict';
  var listP = null;

  function getJSON(url) {
    return fetch(url, { credentials: 'same-origin', headers: { Accept: 'application/json' } })
      .then(function (r) { return r.ok ? r.json() : null; })
      .catch(function () { return null; });
  }

  function dashboards(base) {
    if (!listP) listP = getJSON(base + '/dashboards');
    return listP;
  }

  function option(value, text) {
    var o = document.createElement('option');
    o.value = value;
    o.textContent = text;
    return o;
  }

  function fill(sel, first, items, valueOf, textOf) {
    sel.textContent = '';
    sel.appendChild(option('', first));
    items.forEach(function (x) { sel.appendChild(option(valueOf(x), textOf(x))); });
    sel.hidden = items.length === 0;
  }

  function loadPanels(box, uid) {
    var sel = box.querySelector('[data-gf-panel-pick]');
    var base = box.dataset.gfUrl;
    if (!/^[A-Za-z0-9_-]{1,40}$/.test(uid)) { sel.hidden = true; return; }
    getJSON(base + '/panels?uid=' + encodeURIComponent(uid)).then(function (j) {
      var items = (j && j.panels) || [];
      fill(sel, box.dataset.tAll, items, function (p) { return String(p.id); },
        function (p) { return p.id + ' – ' + p.title; });
      var cur = box.querySelector('[data-gf-panel]').value;
      if (cur) sel.value = cur;
    });
  }

  function init(box) {
    if (box.dataset.gfReady) return;
    box.dataset.gfReady = '1';
    var dsel = box.querySelector('[data-gf-dash-pick]');
    var din = box.querySelector('[data-gf-dash]');
    dashboards(box.dataset.gfUrl).then(function (j) {
      if (!j || j.manual || !j.dashboards || !j.dashboards.length) return;
      fill(dsel, box.dataset.tPick, j.dashboards, function (d) { return d.uid; },
        function (d) { return (d.folder ? d.folder + ' / ' : '') + d.title; });
      if (din.value) dsel.value = din.value;
      if (din.value) loadPanels(box, din.value);
    });
  }

  function boxOf(e) { return e.target && e.target.closest ? e.target.closest('[data-gf-cfg]') : null; }

  ['pointerover', 'focusin', 'click'].forEach(function (ev) {
    document.addEventListener(ev, function (e) { var b = boxOf(e); if (b) init(b); }, true);
  });

  document.addEventListener('change', function (e) {
    var box = boxOf(e);
    if (!box) return;
    var t = e.target;
    if (t.matches('[data-gf-dash-pick]')) {
      var din = box.querySelector('[data-gf-dash]');
      din.value = t.value;
      box.querySelector('[data-gf-panel]').value = '';
      loadPanels(box, t.value);
    } else if (t.matches('[data-gf-panel-pick]')) {
      box.querySelector('[data-gf-panel]').value = t.value;
    } else if (t.matches('[data-gf-dash]')) {
      loadPanels(box, t.value.trim());
    }
  });
})();

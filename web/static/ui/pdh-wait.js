// Wiedervorlage bei „Wartet“ (Server wait.go): gemeinsames Fenster mit Datum (vorbelegt 1 Woche),
// Schnellwahl und Wartegrund – für „Warten“ im Menüband und auf der Detailseite, das Board
// (pdh-board.js) und den Fertigstellen-Assistenten.
(function () {
  if (window.pdhWait) return;
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };
  function iso(days) {
    var d = new Date();
    d.setDate(d.getDate() + days);
    return d.getFullYear() + '-' + String(d.getMonth() + 1).padStart(2, '0') + '-' + String(d.getDate()).padStart(2, '0');
  }
  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text) e.textContent = text;
    return e;
  }

  // ask({until, reason, title}) → Zusage mit {wait_until, wait_reason} oder null (abgebrochen).
  function ask(opts) {
    opts = opts || {};
    return new Promise(function (resolve) {
      var dlg = el('dialog', 'wait-dlg');
      dlg.setAttribute('aria-label', opts.title || T('Warten'));
      var form = el('form');
      form.method = 'dialog';
      form.appendChild(el('h3', '', opts.title || T('Warten')));
      var lab = el('label', 'wait-field');
      lab.appendChild(el('span', '', T('Wiedervorlage am')));
      var date = el('input', 'form-input');
      date.type = 'date';
      date.name = 'wait_until';
      date.required = true;
      date.min = iso(0);
      date.value = opts.until && opts.until >= iso(0) ? opts.until : iso(7);
      lab.appendChild(date);
      form.appendChild(lab);
      var quick = el('div', 'wait-quick');
      quick.setAttribute('role', 'group');
      quick.setAttribute('aria-label', T('Schnellwahl'));
      var marks = [];
      [[1, T('Morgen')], [7, T('1 Woche')], [14, T('2 Wochen')]].forEach(function (q) {
        var b = el('button', 'btn btn-small', q[1]);
        b.type = 'button';
        b.addEventListener('click', function () { date.value = iso(q[0]); mark(); });
        marks.push([b, q[0]]);
        quick.appendChild(b);
      });
      function mark() {
        marks.forEach(function (m) { m[0].setAttribute('aria-pressed', date.value === iso(m[1]) ? 'true' : 'false'); });
      }
      date.addEventListener('input', mark);
      mark();
      form.appendChild(quick);
      var rl = el('label', 'wait-field');
      rl.appendChild(el('span', '', T('Worauf wird gewartet? (freiwillig)')));
      var reason = el('input', 'form-input');
      reason.name = 'wait_reason';
      reason.maxLength = 200;
      reason.value = opts.reason || '';
      rl.appendChild(reason);
      form.appendChild(rl);
      var foot = el('div', 'wait-foot');
      var cancel = el('button', 'btn', T('Abbrechen'));
      cancel.type = 'button';
      var ok = el('button', 'btn btn-primary', T('Warten'));
      ok.type = 'submit';
      foot.appendChild(cancel);
      foot.appendChild(ok);
      form.appendChild(foot);
      dlg.appendChild(form);
      document.body.appendChild(dlg);
      var result = null;
      cancel.addEventListener('click', function () { dlg.close(); });
      form.addEventListener('submit', function (e) {
        e.preventDefault();
        if (!date.value || !form.checkValidity()) { form.reportValidity(); return; }
        result = { wait_until: date.value, wait_reason: reason.value.trim() };
        dlg.close();
      });
      dlg.addEventListener('close', function () { dlg.remove(); resolve(result); });
      dlg.showModal();
    });
  }

  // open(kind, id, cur): Fenster zeigen und speichern; danach lädt die Seite neu.
  function open(kind, id, cur) {
    var box = document.querySelector('[data-wait-box][data-wait-kind="' + kind + '"][data-wait-id="' + id + '"]');
    cur = cur || {};
    if (box) {
      cur.until = cur.until || box.getAttribute('data-wait-until');
      cur.reason = cur.reason || box.getAttribute('data-wait-reason');
    }
    return ask(cur).then(function (v) {
      if (!v) return;
      var body = new URLSearchParams();
      body.set('wait_until', v.wait_until);
      body.set('wait_reason', v.wait_reason);
      return fetch('/work/' + encodeURIComponent(kind) + '/' + encodeURIComponent(id) + '/wait', {
        method: 'POST', credentials: 'same-origin', body: body,
        headers: { 'Accept': 'application/json', 'X-Requested-With': 'fetch' }
      }).then(function (res) {
        return res.json().catch(function () { return {}; }).then(function (j) {
          if (!res.ok || j.success === false) {
            fail(j.error || T('Nicht ausgeführt'));
            return;
          }
          location.reload();
        });
      }, function () { fail(T('Keine Verbindung – nicht gespeichert.')); });
    });
  }
  function fail(msg) {
    if (typeof window.pdhStatus === 'function') window.pdhStatus('error', msg);
    var box = document.querySelector('[data-wait-box] [data-wait-msg]');
    if (box) box.textContent = msg;
    else window.alert(msg);
  }

  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-wait-open]') : null;
    if (!b) return;
    var box = b.closest('[data-wait-box]');
    if (box) open(box.getAttribute('data-wait-kind'), box.getAttribute('data-wait-id'));
  });

  // Status-Auswahl der Detailseite („Wartet“): Datum und Grund in derselben Zeile zeigen;
  // ausgeblendet sind sie gesperrt und werden nicht mitgespeichert.
  document.addEventListener('change', function (e) {
    var sel = e.target;
    if (!sel || sel.name !== 'status' || !sel.closest) return;
    var row = sel.closest('[data-save]');
    var box = row ? row.querySelector('[data-wait-inline]') : null;
    if (!box) return;
    var was = Array.prototype.some.call(sel.options, function (o) { return o.value === 'pending' && o.defaultSelected; });
    var on = sel.value === 'pending' && !was;
    box.hidden = !on;
    Array.prototype.forEach.call(box.querySelectorAll('input'), function (i) {
      i.disabled = !on;
      if (on && i.type === 'date') { i.min = iso(0); if (!i.value) i.value = iso(7); }
    });
  });

  window.pdhWait = { ask: ask, open: open };
})();

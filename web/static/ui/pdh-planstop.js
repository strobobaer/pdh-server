// Geplanter Stillstand (planned_stop.go): „Steht die Anlage jetzt?“ beim Arbeitsbeginn und „Läuft sie wieder?“ nach
// dem Abschluss. Die offene Frage kommt vom Server (/planned-stop/ask); gefragt wird nach der Aktion bzw. beim
// nächsten Seitenaufruf – die Arbeit wird nie aufgehalten. „Später“ und Esc merken nichts.
(function () {
  'use strict';
  if (window.pdhPlanStop) return;
  var shown = null, timer = 0, LATER = 'pdhStopLater:', WAIT = 30 * 60 * 1000, ACTION = /\/(complete|time|records|maintenance|tasks|global|work)\b|start|stop|resolve/;

  // „Später“ gilt in diesem Browser-Reiter eine halbe Stunde
  function postponed(url) { try { return Date.now() - Number(sessionStorage.getItem(LATER + url) || 0) < WAIT; } catch (e) { return false; } }
  function remember(url) { try { sessionStorage.setItem(LATER + url, String(Date.now())); } catch (e) {} }

  function pageRef() {
    var el = document.querySelector('[data-planstop-ref]');
    return el ? el.getAttribute('data-planstop-ref') : '';
  }

  function load(ref) {
    return fetch('/planned-stop/ask' + (ref ? '?ref=' + encodeURIComponent(ref) : ''), { credentials: 'same-origin', pdhQuiet: true, headers: { Accept: 'application/json' } })
      .then(function (r) { return r.ok && (r.headers.get('Content-Type') || '').indexOf('json') >= 0 ? r.json() : null; })
      .then(function (j) {
        var list = (j && j.questions) || [];
        for (var i = 0; i < list.length; i++) if (!postponed(list[i].url)) return { q: list[i], later: j.later };
        return null;
      })
      .catch(function () { return null; });
  }

  // Auf der Detailseite zuerst die Frage zu diesem Vorgang, sonst die eigenen offenen
  function check() {
    if (shown) return;
    var ref = pageRef();
    load(ref).then(function (hit) { return hit || !ref ? hit : load(''); }).then(function (hit) { if (hit && !shown) show(hit.q, hit.later); });
  }

  function soon() { clearTimeout(timer); timer = setTimeout(check, 900); }

  function el(tag, text, cls) {
    var n = document.createElement(tag);
    if (text) n.textContent = text;
    if (cls) n.className = cls;
    return n;
  }

  function show(q, laterText) {
    var back = el('div'), box = el('div', '', 'card'), row = el('div'), err = el('p');
    back.style.cssText = 'position:fixed;inset:0;z-index:4000;display:flex;align-items:center;justify-content:center;background:color-mix(in srgb,var(--text) 35%,transparent);padding:var(--sp-4)';
    box.style.cssText = 'max-width:28rem;width:100%;margin:0';
    box.setAttribute('role', 'dialog');
    box.setAttribute('aria-modal', 'true');
    box.setAttribute('aria-label', q.heading);
    box.appendChild(el('div', q.heading, 'card-title'));
    box.appendChild(el('p', q.text));
    err.setAttribute('role', 'alert');
    err.style.color = 'var(--err)';
    row.style.cssText = 'display:flex;gap:var(--sp-2);flex-wrap:wrap;justify-content:flex-end;margin-top:var(--sp-3)';

    function close() { document.removeEventListener('keydown', esc, true); back.remove(); shown = null; }
    function postpone() { remember(q.url); close(); }
    function esc(e) { if (e.key === 'Escape') { e.stopPropagation(); postpone(); } }
    function answer(value) {
      var body = new URLSearchParams();
      body.set('answer', value);
      fetch(q.url, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' }, body: body })
        .then(function (r) { return r.json().then(function (j) { if (!r.ok || !j.success) throw new Error(j.error || j.message || r.status); return j; }); })
        .then(function () {
          close();
          if (value === 'yes' && pageRef() === q.kind + '/' + q.id) location.reload(); else check();
        })
        .catch(function (e) { err.textContent = String(e.message || e); });
    }
    function button(text, cls, fn) {
      var b = el('button', text, 'btn' + (cls ? ' ' + cls : ''));
      b.type = 'button';
      b.addEventListener('click', fn);
      row.appendChild(b);
      return b;
    }
    button(laterText || 'Später', '', postpone);
    button(q.no, '', function () { answer('no'); });
    var yes = button(q.yes, 'btn-primary', function () { answer('yes'); });
    box.appendChild(err);
    box.appendChild(row);
    back.appendChild(box);
    document.body.appendChild(back);
    document.addEventListener('keydown', esc, true);
    shown = back;
    yes.focus();
  }

  var plain = window.fetch;
  window.fetch = function (input, init) {
    var p = plain.apply(this, arguments);
    var method = String((init && init.method) || (input && input.method) || 'GET').toUpperCase();
    var url = String((input && input.url) || input || '');
    if (method !== 'GET' && method !== 'HEAD' && url.indexOf('/planned-stop/') < 0 && ACTION.test(url)) {
      p.then(function (r) { if (r && r.ok) soon(); }, function () {});
    }
    return p;
  };
  document.addEventListener('htmx:afterRequest', function (e) {
    var d = e.detail || {}, c = d.requestConfig || {};
    if (d.successful && c.verb && c.verb !== 'get' && ACTION.test(c.path || '')) soon();
  });
  window.pdhPlanStop = { check: check };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', soon); else soon();
})();

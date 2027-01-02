// Benutzer dieses Geräts (app_view.go): Die Anmeldeseite zeigt die letzten zehn Personen, die sich hier angemeldet haben,
// und fragt nach der Auswahl nur noch nach dem Kennwort. Gespeichert werden Name und Anmeldename, nur in diesem Browser
// und erst nach einer gelungenen Anmeldung. Kennwort, Code und Rechte prüft weiter allein der Server.
(function () {
  'use strict';
  var KEY = 'pdh_known', PICK = 'pdh-known-pick', MAX = 10;
  function load() {
    try {
      var l = JSON.parse(localStorage.getItem(KEY) || '[]');
      return Array.isArray(l) ? l.filter(function (u) { return u && typeof u.l === 'string' && u.l && typeof u.n === 'string'; }).slice(0, MAX) : [];
    } catch (e) { return []; }
  }
  function save(l) { try { localStorage.setItem(KEY, JSON.stringify(l.slice(0, MAX))); } catch (e) {} }
  function same(a, b) { return a.toLowerCase() === b.toLowerCase(); }
  function pick(v) { try { if (v) sessionStorage.setItem(PICK, v); else sessionStorage.removeItem(PICK); } catch (e) {} }
  function picked() { try { return sessionStorage.getItem(PICK) || ''; } catch (e) { return ''; } }

  // ── angemeldet: an die erste Stelle setzen, „Benutzer wechseln“ ──
  var sw = document.querySelector('[data-user-switch]');
  if (sw) {
    var me = { l: sw.getAttribute('data-login'), n: (sw.getAttribute('data-name') || '').trim() };
    if (me.l) save([{ l: me.l, n: me.n || me.l }].concat(load().filter(function (u) { return !same(u.l, me.l); })));
    pick('');
    sw.addEventListener('click', function (e) {
      e.preventDefault();
      var gone = false, go = function () { if (!gone) { gone = true; location.href = sw.href; } };
      setTimeout(go, 2000);
      pushOff().then(go, go);
    });
  }
  // Nachrichten der bisherigen Person kommen hier nicht mehr an. Das Gerät bleibt erlaubt; wer sich als Nächstes
  // anmeldet, bekommt seine eigenen (pdh-push.js).
  function pushOff() {
    if (!('serviceWorker' in navigator)) return Promise.resolve();
    return navigator.serviceWorker.getRegistration('/').then(function (r) {
      return r && r.pushManager ? r.pushManager.getSubscription() : null;
    }).then(function (s) {
      return s && fetch('/push/unsubscribe', { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ endpoint: s.endpoint }) });
    });
  }

  // ── Anmeldeseite ──
  var box = document.getElementById('known');
  if (!box) return;
  var form = document.getElementById('login-form'), name = form.elements.email, pw = form.elements.password;
  var list = box.querySelector('[data-known-list]'), one = box.querySelector('[data-known-one]'), other = box.querySelector('[data-known-other]');
  var fresh = /[?&]wechsel=1/.test(location.search);
  if (load().length > 1 || fresh) window.pdhPickUser = true; // erst auswählen, nicht gleich nach dem Passkey fragen

  function initials(n) {
    var p = n.split(/\s+/).filter(Boolean);
    return ((p[0] || '').charAt(0) + (p.length > 1 ? p[p.length - 1].charAt(0) : '')).toUpperCase();
  }
  function face(u) {
    var a = document.createElement('span'), n = document.createElement('span');
    a.className = 'kn-av'; a.setAttribute('aria-hidden', 'true'); a.textContent = initials(u.n);
    n.className = 'kn-n'; n.textContent = u.n;
    return [a, n];
  }
  function view(mode) { // list: Auswahl, one: gewählte Person, form: leeres Formular
    list.hidden = mode !== 'list';
    one.hidden = mode !== 'one';
    form.hidden = mode === 'list';
    name.closest('.form-group').hidden = mode === 'one';
    other.hidden = mode === 'form' && !load().length;
    other.textContent = box.getAttribute(mode === 'list' ? 'data-t-other' : 'data-t-list');
    other.dataset.to = mode === 'list' ? 'form' : 'list';
  }
  function choose(u) {
    name.value = u.l; pw.value = '';
    one.replaceChildren.apply(one, face(u));
    view('one');
    pw.focus();
  }
  function draw() {
    var l = load();
    list.replaceChildren.apply(list, l.map(function (u) {
      var li = document.createElement('li'), b = document.createElement('button'), x = document.createElement('button');
      b.type = x.type = 'button';
      b.className = 'kn-go';
      b.append.apply(b, face(u));
      b.addEventListener('click', function () { choose(u); });
      x.className = 'kn-x'; x.textContent = '×';
      x.title = box.getAttribute('data-t-remove');
      x.setAttribute('aria-label', u.n + ': ' + x.title);
      x.addEventListener('click', function () {
        save(load().filter(function (k) { return !same(k.l, u.l); }));
        if (load().length) draw(); else { name.value = ''; view('form'); name.focus(); }
      });
      li.append(b, x);
      return li;
    }));
    name.value = '';
    view('list');
  }
  other.addEventListener('click', function () {
    if (other.dataset.to === 'list') { draw(); return; }
    name.value = pw.value = ''; view('form'); name.focus();
  });
  form.addEventListener('submit', function () { pick(one.hidden ? '' : name.value); });

  var l = load(), again = box.hasAttribute('data-error') && l.find(function (u) { return same(u.l, picked()); });
  pick('');
  if (!l.length || (box.hasAttribute('data-error') && !again)) { if (l.length) { box.hidden = false; view('form'); } return; }
  box.hidden = false;
  if (again) choose(again);
  else if (l.length === 1 && !fresh) choose(l[0]);
  else draw();
})();

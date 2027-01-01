// Anmeldung per QR-Code am PC (login.gohtml, #qr-login; Server: qr_login_pc.go). Zeigt QR-Code und Zahl, fragt den Stand ab
// und schickt das Formular ab, sobald das Handy bestätigt hat. Ob die Bestätigung gilt, entscheidet allein der Server.
(function () {
  var form = document.getElementById('qr-login');
  if (!form) return;
  var part = function (n) { return form.querySelector('[data-qr-' + n + ']'); };
  var view = part('view'), msg = part('msg'), left = part('left'), again = part('new');
  var id = '', end = 0, fails = 0, poll = 0, tick = 0;

  function say(key) { msg.textContent = form.getAttribute('data-' + key) || ''; }
  function stop(key) {
    clearTimeout(poll);
    clearInterval(tick);
    id = '';
    view.hidden = true;
    again.hidden = key === 'login' || key === 'many';
    say(key);
  }
  function clock() {
    var s = Math.max(0, Math.round((end - Date.now()) / 1000));
    left.textContent = form.getAttribute('data-left') + ' ' + Math.floor(s / 60) + ':' + ('0' + s % 60).slice(-2);
  }
  function json(url, method) {
    return fetch(url, { method: method, credentials: 'same-origin', cache: 'no-store' }).then(function (r) { return r.json(); });
  }
  function ask() {
    var mine = id;
    json('/login/qr/status?id=' + encodeURIComponent(mine), 'GET').then(function (d) {
      if (mine !== id) return;
      if (d.state === 'error') throw new Error('stand');
      fails = 0;
      if (d.state === 'approved') {
        clearInterval(tick);
        say('approved');
        try { sessionStorage.setItem('pdh-saver-anmeldung', String(Date.now())); } catch (e) {} // siehe login.gohtml
        form.elements.id.value = mine;
        form.submit();
        return;
      }
      if (d.state !== 'open' && d.state !== 'scanned') { stop(form.hasAttribute('data-' + d.state) ? d.state : 'expired'); return; }
      say(d.state);
      poll = setTimeout(ask, 2000);
    }).catch(function () {
      if (mine !== id) return;
      if (++fails > 5) { stop('fail'); return; }
      poll = setTimeout(ask, 3000);
    });
  }
  function start() {
    again.hidden = true;
    msg.textContent = '';
    json('/login/qr/start', 'POST').then(function (d) {
      if (d.state !== 'open') { stop(d.state === 'login' || d.state === 'many' ? d.state : 'fail'); return; }
      id = d.id;
      fails = 0;
      end = Date.now() + d.seconds * 1000;
      part('img').src = d.qr;
      part('number').textContent = d.number;
      view.hidden = false;
      say('open');
      clock();
      clearInterval(tick);
      tick = setInterval(clock, 1000);
      poll = setTimeout(ask, 2000);
    }).catch(function () { stop('fail'); });
  }
  again.addEventListener('click', start);
  form.addEventListener('submit', function (e) { e.preventDefault(); });
  form.hidden = false;
  if (form.hasAttribute('data-error')) again.hidden = false; else start(); // nach einem Fehler erst auf Knopfdruck
})();

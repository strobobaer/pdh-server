// PDH-App per QR-Code einrichten (app_setup_code.go).
// Am PC (app_install.gohtml, #app-pair): Code anzeigen und warten, bis ein Telefon ihn eingelöst hat.
// Am Telefon (app_setup.gohtml, #app-connect): Hat die Kamera statt der App den Code gelesen, übergibt der Knopf ihn an
// die App. Der Code steht hinter „#“ und geht so nicht an den Server.
(function () {
  'use strict';
  var box = document.getElementById('app-connect');
  if (box) {
    var m = /^#c=([A-Za-z0-9_-]{32})$/.exec(location.hash);
    if (m) {
      box.querySelector('a').href = 'pdh://setup?d=' + encodeURIComponent(box.getAttribute('data-host')) + '&c=' + m[1];
      box.hidden = false;
    }
  }

  var card = document.getElementById('app-pair');
  if (!card) return;
  var qr = card.querySelector('[data-pair-qr]'), msg = card.querySelector('[data-pair-msg]');
  var btn = card.querySelector('[data-pair-show]'), label = card.querySelector('[data-pair-label]');
  var url = card.getAttribute('data-url'), timer = 0;
  function say(key, more) { msg.textContent = card.getAttribute('data-' + key) + (more ? ' ' + more : ''); }
  function end(key, more) {
    clearTimeout(timer);
    qr.hidden = true;
    qr.textContent = '';
    btn.hidden = false;
    label.textContent = card.getAttribute('data-again');
    say(key, more);
  }
  function wait(id, until) {
    timer = setTimeout(function () {
      if (Date.now() > until) { end('expired'); return; }
      fetch(url + '/' + id, { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
        if (!r.ok) throw new Error('stand');
        return r.json();
      }).then(function (s) {
        if (s.status === 'open') wait(id, until);
        else if (s.status === 'used') end('used', s.device ? '(' + s.device + ')' : '');
        else end('expired');
      }).catch(function () { wait(id, until); }); // kurz ohne Netz: weiter warten
    }, 2000);
  }
  btn.addEventListener('click', function () {
    btn.disabled = true;
    fetch(url, { method: 'POST', credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      return r.json().then(function (d) { if (!r.ok) throw d; return d; });
    }).then(function (d) {
      qr.innerHTML = d.qr; // vom Server selbst erzeugtes SVG
      qr.hidden = false;
      btn.hidden = true;
      say('wait');
      wait(d.id, Date.now() + d.minutes * 60000);
    }).catch(function (d) {
      end('fail');
      if (d && d.error) msg.textContent = d.error;
    }).then(function () { btn.disabled = false; });
  });
})();

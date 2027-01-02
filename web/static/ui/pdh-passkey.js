// Passkeys (Face ID, Fingerabdruck, Windows Hello): Anmelden (login.gohtml, #pk-login) und Einrichten
// (two_factor.gohtml, #pk-new), Bestätigen in der laufenden Anmeldung (#pk-confirm: Handy verknüpfen, qr_approve.gohtml). Der Server prüft alles; hier wird nur das Gerät gefragt und die Antwort abgeschickt.
(function () {
  if (window.pdhPasskey) return;
  window.pdhPasskey = true;
  var ok = !!(window.isSecureContext && window.PublicKeyCredential && navigator.credentials);

  function bytes(s) {
    s = s.replace(/-/g, '+').replace(/_/g, '/');
    return Uint8Array.from(atob(s + '==='.slice((s.length + 3) % 4)), function (c) { return c.charCodeAt(0); });
  }
  function text(buf) {
    var s = '';
    new Uint8Array(buf).forEach(function (b) { s += String.fromCharCode(b); });
    return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function ready(o) {
    o.challenge = bytes(o.challenge);
    if (o.user) o.user.id = bytes(o.user.id);
    (o.allowCredentials || []).concat(o.excludeCredentials || []).forEach(function (c) { c.id = bytes(c.id); });
    return o;
  }
  function answer(c) {
    var r = { clientDataJSON: text(c.response.clientDataJSON) };
    ['attestationObject', 'authenticatorData', 'signature', 'userHandle'].forEach(function (k) {
      if (c.response[k]) r[k] = text(c.response[k]);
    });
    if (c.response.getTransports) r.transports = c.response.getTransports();
    return JSON.stringify({ id: c.id, rawId: text(c.rawId), type: c.type, clientExtensionResults: {}, response: r,
      authenticatorAttachment: c.authenticatorAttachment || undefined });
  }
  function cookie(name) { return ('; ' + document.cookie + ';').indexOf('; ' + name + '=1;') >= 0; }
  function say(form, key) {
    var m = form.querySelector('[data-pk-msg]');
    m.textContent = form.getAttribute('data-' + key) || '';
    m.hidden = !m.textContent;
  }
  function failed(e) {
    if (e && e.name === 'InvalidStateError') return 'have';
    return e && (e.name === 'NotAllowedError' || e.name === 'AbortError') ? 'cancel' : 'fail';
  }

  var login = document.getElementById('pk-login');
  if (login && !ok) {
    var away = document.getElementById('pk-away');
    if (away && !window.isSecureContext) away.hidden = false;
  }
  if (login && ok) {
    document.getElementById('pk-wrap').hidden = false;
    var ctl = null, timer = 0;
    var stop = function () { clearTimeout(timer); if (ctl) ctl.abort(); ctl = null; };
    var ask = function () {
      return fetch('/login/passkey/start', { method: 'POST', credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
        if (!r.ok) throw new Error('start');
        return r.json();
      });
    };
    var send = function (c, q) {
      login.elements.stand.value = q.stand;
      login.elements.antwort.value = answer(c);
      try { sessionStorage.setItem('pdh-saver-anmeldung', String(Date.now())); } catch (e) {} // siehe login.gohtml
      login.submit();
    };
    // Knopf oder von selbst: das Gerät fragt sofort
    var open = function (quiet) {
      stop();
      say(login, '');
      return ask().then(function (q) {
        return navigator.credentials.get({ publicKey: ready(q.publicKey) }).then(function (c) { send(c, q); });
      }).catch(function (e) {
        if (!quiet) say(login, failed(e));
        suggest();
      });
    };
    // Vorschlag im Namensfeld; die Frage gilt fünf Minuten und wird vorher erneuert
    var suggest = function () {
      if (!document.querySelector('input[autocomplete~="webauthn"]') || !PublicKeyCredential.isConditionalMediationAvailable) return;
      PublicKeyCredential.isConditionalMediationAvailable().then(function (can) {
        if (!can) return;
        stop();
        var mine = ctl = new AbortController();
        return ask().then(function (q) {
          if (mine.signal.aborted) return;
          timer = setTimeout(function () { stop(); suggest(); }, 240000);
          return navigator.credentials.get({ publicKey: ready(q.publicKey), mediation: 'conditional', signal: mine.signal })
            .then(function (c) { clearTimeout(timer); send(c, q); });
        });
      }).catch(function () {});
    };
    login.addEventListener('submit', function (e) { e.preventDefault(); open(false); });
    // Installierte Website, Anmeldung fällig: gleich fragen – nicht nach dem Abmelden und nicht nach einem Fehler
    var due = login.elements.schritt.value === '2' || /[?&]next=/.test(location.search);
    if (!(window.pdhPickUser && login.elements.schritt.value !== '2') && cookie('pdh_app') && due && cookie('pdh_pk') && !login.hasAttribute('data-error')) open(true); else suggest();
  }

  var confirm = document.getElementById('pk-confirm');
  if (confirm && !ok) { confirm.querySelector('button').disabled = true; say(confirm, 'none'); }
  if (confirm && ok) {
    confirm.addEventListener('submit', function (e) {
      e.preventDefault();
      say(confirm, '');
      navigator.credentials.get({ publicKey: ready(JSON.parse(confirm.getAttribute('data-ask'))) }).then(function (c) {
        confirm.elements.antwort.value = answer(c);
        confirm.submit();
      }).catch(function (err) { say(confirm, failed(err)); });
    });
  }

  var fresh = document.getElementById('pk-new');
  if (fresh) {
    if (!ok) { fresh.querySelector('button').disabled = true; say(fresh, 'none'); return; }
    fresh.addEventListener('submit', function (e) {
      e.preventDefault();
      say(fresh, '');
      navigator.credentials.create({ publicKey: ready(JSON.parse(fresh.getAttribute('data-ask'))) }).then(function (c) {
        fresh.elements.antwort.value = answer(c);
        fresh.submit();
      }).catch(function (err) { say(fresh, failed(err)); });
    });
  }
})();

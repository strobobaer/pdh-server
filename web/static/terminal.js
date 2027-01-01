// Anlagenterminal (terminal_page.go): Uhr, Rückkehr zum Schoner, Aktualisierung der Störungsinfo.
(function () {
  'use strict';
  var body = document.body;
  var mode = body.dataset.mode;
  // Testansicht (Direktlink am eigenen Browser): kein Gerät, also kein Zwischenspeicher, kein Ereignisstrom des
  // Geräts und kein Sprung zur Startseite des Kartendienstes.
  var testView = body.dataset.test === '1';
  // Folienschau als Bildschirmschoner (normales Terminal): derselbe Player wie beim globalen Terminal, aber
  // Berührung außerhalb eines Vorgangs und jede Karte wecken das Terminal; kein Zwischenspeicher.
  var saver = mode === 'schoner' && body.dataset.saverSlides === '1' && !!document.getElementById('g-stage');

  // Ohne Player (pdh-slides.js nicht geladen, z. B. Seitenaufruf genau beim Rollentausch): nach einer Minute neu
  // laden. Im Schoner weckt bis dahin jede Berührung und jede Taste das Terminal wie sonst (Störungsinfo).
  function withoutPlayer(isSaver, win, doc) {
    win.setTimeout(function () { win.location.reload(); }, 60000);
    if (!isSaver) {
      return;
    }
    var wake = function () { win.location.replace('/terminal/info'); };
    doc.addEventListener('pointerup', wake, true);
    doc.addEventListener('keydown', wake, true);
  }

  // Anmeldung ohne Kartenleser – reine Funktionen (keine DOM-/Netzzugriffe), unabhängig lesbar.
  // readerState: 'ok' | 'none' | 'error'; settings: {manual_login, password_button, idle}.
  // Rückgabe: 'card' (Leser ok: nur Karte) | 'card_pin' | 'password' | 'card_only' | 'none'.
  function loginView(readerState, settings) {
    if (readerState === 'none' || readerState === 'error') {
      var m = settings && settings.manual_login;
      return (m === 'card_pin' || m === 'password' || m === 'card_only') ? m : 'none';
    }
    return 'card';
  }
  // Knopf „Mit Benutzer und Passwort“: nur wenn eingeschaltet und die Anmeldung nicht ganz aus ist.
  function showPasswordButton(readerState, settings) {
    return !!(settings && settings.password_button && settings.manual_login !== 'none');
  }

  // Ziffernfeld der Anmeldung: eingeklappt (nur Kartenfeld) bis das Kartenfeld angetippt wird. Zustand true = ausgeklappt.
  // Ereignisse: 'open' (Kartenfeld angetippt), 'ok' (OK gedrückt), 'cancel' (Schließen), 'login' (angemeldet),
  // 'idle' (Rückkehr zum Schoner). Alles außer 'open' klappt zu; Unbekanntes lässt den Zustand.
  function keypadState(open, event) {
    if (event === 'open') return true;
    if (event === 'ok' || event === 'cancel' || event === 'login' || event === 'idle') return false;
    return !!open;
  }

  // Folienschau (Infobildschirm, Bildschirmschoner): Player, Kreisdiagramm und die reinen Hilfsfunktionen dazu
  // (nextSlideIndex, slideDurationMs, websiteFrameUrl, showableIndex, isSwipeLeft, pie*) stehen in ui/pdh-slides.js.
  // Hier bleibt, was am Terminal hängt: Zwischenspeicher, Rückkehr bei Ausfall, Antippen eines Vorgangs.

  // Folienarten, die ältere Terminals kennen. Neuere Arten (Statistik, Grafana, Website, Planung, Aufgaben, Projekte) bleiben aus dem
  // Zwischenspeicher: ein Terminal mit älterem Stand lehnt unbekannte Arten ab und würde alles verwerfen.
  var CACHEABLE_KINDS = ['image', 'text', 'vorgaenge'];

  // Nutzdaten für POST /api/slides/cache: {version, saved_at, slides, images:{id: base64}}.
  // Je Bild höchstens 5 MB (größere entfallen), gesamt höchstens 50 MB (sonst gar keine Bilder).
  // images: {id: base64-Text}; savedAt optional (Date), sonst jetzt.
  function cachePayload(json, images, savedAt) {
    var out = {};
    var total = 0;
    var src = images && typeof images === 'object' ? images : {};
    Object.keys(src).forEach(function (id) {
      var b = src[id];
      if (typeof b !== 'string' || !b) return;
      var pad = b.charAt(b.length - 1) === '=' ? (b.charAt(b.length - 2) === '=' ? 2 : 1) : 0;
      var bytes = Math.floor(b.length * 3 / 4) - pad;
      if (bytes > 5 * 1024 * 1024) return;
      out[id] = b;
      total += bytes;
    });
    if (total > 50 * 1024 * 1024) out = {};
    json = json || {};
    return {
      version: typeof json.version === 'string' ? json.version : '',
      saved_at: (savedAt instanceof Date ? savedAt : new Date()).toISOString(),
      slides: Array.isArray(json.slides) ? json.slides.filter(function (s) {
        return s && CACHEABLE_KINDS.indexOf(s.kind) !== -1;
      }) : [],
      images: out
    };
  }

  // Kartendienst des lokalen Terminals (Ursprung der Ereignisse und der Rückmeldung). Der Port kommt vom Gerät
  // (data-local-port am body, ab Terminal 0.4.6 auch ein anderer als 8080); ohne gültiges Attribut gilt 8080.
  function localOrigin(attr) {
    var p = 8080;
    if (typeof attr === 'string' && /^[0-9]{4,5}$/.test(attr)) {
      var n = parseInt(attr, 10);
      if (n >= 1024 && n <= 65534) p = n;
    }
    return 'http://127.0.0.1:' + p;
  }
  var CARD_ORIGIN = localOrigin(body.getAttribute('data-local-port'));

  // Funktionen und Farben (Ereignis settings: functions, theme): ändert sich ein Schalter oder das Farbschema,
  // lädt die Seite neu, damit Kacheln und Farben stimmen. Das erste Ereignis ist der Ausgangsstand.
  var fnSig = null;
  function fnChanged(d) {
    if (!d || !d.functions || typeof d.functions !== 'object') return false;
    var s = Object.keys(d.functions).sort().map(function (k) {
      return k + '=' + (d.functions[k] && d.functions[k].enabled === true);
    }).join(',') + '|' + (d.theme && d.theme.scheme);
    if (fnSig === null) { fnSig = s; return false; }
    return s !== fnSig;
  }

  // Bildschirmtastatur auf Anforderung (nur auf dem Gerät, Gerätesitzung): focusin auf ein Texteingabefeld zeigt
  // sie, focusout (150 ms verzögert, wenn nicht gleich das nächste Feld den Fokus bekommt), Absenden und pagehide
  // verbergen sie. Felder mit inputmode="none" haben ihr eigenes Ziffernfeld. Fehler werden ignoriert
  // (Windows und ältere Geräte antworten 503 oder gar nicht).
  var KB_TYPES = { text: 1, password: 1, number: 1, search: 1, email: 1, tel: 1, url: 1 };
  function wantsKeyboard(el) {
    if (!el || el.disabled || el.readOnly) return false;
    var tag = String(el.tagName || '').toLowerCase();
    if (el.getAttribute && el.getAttribute('inputmode') === 'none') return false;
    if (tag === 'textarea') return true;
    if (tag !== 'input') return false;
    var t = String((el.getAttribute && el.getAttribute('type')) || 'text').toLowerCase();
    return KB_TYPES[t] === 1;
  }
  // Tastatur nur nach echter Berührung: Zeigen nur, wenn kurz zuvor ein Zeiger/Touch auf dem Feld (oder seinem
  // Etikett) begann. Programmatischer Fokus, autofocus und vom Browser wiederhergestellter Fokus zeigen sie nie.
  var KB_POINTER_MS = 800;
  function kbShowDecision(pointerAt, now) {
    if (typeof pointerAt !== 'number' || typeof now !== 'number' || pointerAt <= 0) return false;
    var d = now - pointerAt;
    return d >= 0 && d <= KB_POINTER_MS;
  }
  if (body.classList.contains('has-gear')) {
    var kbHide = null;
    var kbPointerAt = 0, kbPointerEl = null;
    var kbPointer = function (ev) { kbPointerAt = Date.now(); kbPointerEl = ev.target || null; };
    document.addEventListener('pointerdown', kbPointer, true);
    document.addEventListener('touchstart', kbPointer, true);
    // Knopf, der ein Feld absichtlich öffnet und fokussiert (z. B. „Benutzer/Passwort“)
    var kbUserGesture = function () { kbPointerAt = Date.now(); kbPointerEl = null; };
    var kbFromPointer = function (el) {
      var t = kbPointerEl;
      if (!t) return true; // ausdrückliche Geste (Knopf), kein Zielfeld
      if (t === el || (t.contains && t.contains(el)) || (el.contains && el.contains(t))) return true;
      var lab = t.closest ? t.closest('label') : null;
      return !!(lab && lab.control === el);
    };
    var kbCall = function (action) {
      try { fetch(CARD_ORIGIN + '/api/keyboard/' + action, { method: 'POST', keepalive: action === 'hide' }).catch(function () { /* ignorieren */ }); } catch (e) { /* kein fetch */ }
    };
    document.addEventListener('focusin', function (ev) {
      if (!wantsKeyboard(ev.target)) return;
      if (kbHide) { clearTimeout(kbHide); kbHide = null; }
      if (kbShowDecision(kbPointerAt, Date.now()) && kbFromPointer(ev.target)) kbCall('show');
    });
    document.addEventListener('focusout', function (ev) {
      if (!wantsKeyboard(ev.target)) return;
      if (kbHide) clearTimeout(kbHide);
      kbHide = setTimeout(function () {
        kbHide = null;
        if (!wantsKeyboard(document.activeElement)) kbCall('hide');
      }, 150);
    });
    window.pdhKbGesture = kbUserGesture;
    document.addEventListener('submit', function () { kbCall('hide'); }, true);
    window.addEventListener('pagehide', function () { kbCall('hide'); });
  }

  // Ausfall des PDH-Servers – reine Funktionen. Im globalen Modus zeigt der Kartendienst des Terminals
  // (CARD_ORIGIN + '/start') die zwischengespeicherte Folienschau, solange PDH nicht erreichbar ist.
  var OUTAGE_LIMIT = 3;
  // Zähler aufeinanderfolgender Netzfehler: failed=true zählt hoch, failed=false setzt zurück.
  // Rückgabe {fails, leave}; leave=true ab OUTAGE_LIMIT Fehlern in Folge.
  function outageStep(fails, failed) {
    var n = failed ? (typeof fails === 'number' && fails > 0 ? fails : 0) + 1 : 0;
    return { fails: n, leave: n >= OUTAGE_LIMIT };
  }
  // Ziel beim Verlassen der Vorgang-Ansicht: PDH erreichbar → Folienschau (/terminal),
  // Netzfehler → Startseite des Terminals (zeigt offline die zwischengespeicherte Folienschau).
  function backTarget(networkFailed, cardOrigin) {
    return networkFailed ? String(cardOrigin) + '/start' : '/terminal';
  }

  // Rückmeldung an das Terminal – reine Funktionen.
  // Nutzdaten für POST /api/card/result: {ok, name, message, notify, logout}.
  function resultPayload(d, notify, logout) {
    d = d || {};
    return {
      ok: d.ok === true,
      name: typeof d.name === 'string' ? d.name : '',
      message: typeof d.message === 'string' ? d.message : '',
      notify: Array.isArray(notify) ? notify : [],
      logout: !!logout
    };
  }
  // Ergebnis der Abmeldung für das Terminal: ok nur, wenn PDH die Abmeldung angenommen hat (HTTP 2xx);
  // sonst steht eine Meldung dabei. Ohne Antwort (null) gilt sie als fehlgeschlagen.
  function logoutResult(r, who) {
    var ok = !!(r && r.ok);
    return { ok: ok, name: typeof who === 'string' ? who : '', message: ok ? '' : 'Abmeldung fehlgeschlagen' };
  }
  // Benachrichtigungsarten aus dem JSON-Text (data-card-notify); fehlt oder ungültig → [].
  function parseNotify(text) {
    var v = null;
    try { v = JSON.parse(text); } catch (e) { return []; }
    if (!Array.isArray(v)) return [];
    return v.filter(function (x) { return typeof x === 'string'; });
  }
  // Karte, die der Schoner hinterlegt hat: liefert die UID, wenn der Eintrag höchstens 10 s alt ist; löscht ihn immer.
  function takePendingCard(store, now) {
    var raw = null;
    try {
      raw = store.getItem('pdh.pendingCard');
      store.removeItem('pdh.pendingCard');
    } catch (e) { return ''; }
    if (!raw) return '';
    var v = null;
    try { v = JSON.parse(raw); } catch (e) { return ''; }
    if (!v || typeof v.uid !== 'string' || !v.uid || typeof v.t !== 'number') return '';
    var age = now - v.t;
    return (age <= 10000 && age >= -2000) ? v.uid : '';
  }
  // Dasselbe Kartenereignis (uid + at) nur einmal verarbeiten: der Pi spielt beim Verbinden ein bis zu 5 s
  // altes Ereignis erneut ab (jede Seitennavigation). true = schon gesehen.
  function seenCardEvent(d) {
    var evKey = d.uid + '|' + String(d.at);
    var seen = null;
    try { seen = sessionStorage.getItem('pdhLastCardEvent'); } catch (e) { /* kein Speicher */ }
    if (seen === evKey) return true;
    try { sessionStorage.setItem('pdhLastCardEvent', evKey); } catch (e) { /* kein Speicher */ }
    return false;
  }

  // Uhr (nur Anzeige)
  var clocks = document.querySelectorAll('[data-clock]');
  function tick() {
    var t = new Date().toLocaleTimeString('de-DE', { hour: '2-digit', minute: '2-digit' });
    for (var i = 0; i < clocks.length; i++) clocks[i].textContent = t;
  }
  if (clocks.length) { tick(); setInterval(tick, 5000); }

  // Vorgang-Ansicht verlassen (Zurück oder Ruhezeit): erst prüfen, ob PDH antwortet; bei Netzfehler zur
  // Startseite des Terminals (dort läuft offline die zwischengespeicherte Folienschau).
  function leaveVorgang() {
    var go = function (failed) {
      if (testView) { location.replace('/terminal'); return; }
      location.replace(backTarget(failed, CARD_ORIGIN));
    };
    try {
      fetch('/terminal/slides.json', { cache: 'no-store', credentials: 'same-origin' })
        .then(function () { go(false); }, function () { go(true); });
    } catch (e) { go(true); }
  }
  if (mode === 'vorgang') {
    var backLink = document.querySelector('.v-back');
    if (backLink) backLink.addEventListener('click', function (ev) { ev.preventDefault(); leaveVorgang(); });
  }

  // Inaktivität: keine Berührung/Taste für data-idle Sekunden → zurück zum Schoner.
  // Auf dem Schoner selbst (data-idle="0") gibt es keinen Timer.
  var idle = parseInt(body.dataset.idle, 10) || 0;
  if (mode !== 'schoner' && idle > 0) {
    var timer = null;
    var reset = function () {
      if (timer) clearTimeout(timer);
      // Rückkehrzeit bei jeder Rücksetzung neu aus data-idle lesen (eine geänderte Einstellung gilt sofort; der Assistent liest sie ebenfalls)
      var sec = parseInt(body.dataset.idle, 10) || idle;
      timer = setTimeout(function () {
        // der Assistent hält an, solange gesendet wird oder der Ausgang ungeklärt ist; „pdh-idle-reset“ startet neu
        if (body.dataset.idleHold === '1') { timer = null; return; }
        document.dispatchEvent(new CustomEvent('pdh-idle')); if (mode === 'vorgang') leaveVorgang(); else location.replace('/terminal');
      }, sec * 1000);
    };
    document.addEventListener('pointerdown', reset, true);
    document.addEventListener('keydown', reset, true);
    document.addEventListener('pdh-idle-reset', reset);
    reset();
  }

  // Störungsinfo: alle 30 s neu laden (nur Zahlen und Listen, kein Seitenwechsel)
  if (mode === 'info') {
    var fill = function (kind, items, total) {
      var list = document.querySelector('[data-list="' + kind + '"]');
      var empty = document.querySelector('[data-empty="' + kind + '"]');
      var more = document.querySelector('[data-more="' + kind + '"]');
      var cnt = document.querySelector('[data-count="' + kind + '"]');
      if (!list || !cnt || !more) return; // Kachel ohne Berechtigung: nichts zu füllen
      cnt.textContent = total;
      cnt.classList.toggle('has', total > 0);
      list.textContent = '';
      items.forEach(function (it) {
        var li = document.createElement('li');
        if (it.done) li.className = 'is-done';
        var a = document.createElement('span'); a.className = 'ti-title'; a.textContent = it.title;
        var b = document.createElement('span'); b.className = 'ti-st'; b.textContent = it.statusLabel;
        var c = document.createElement('span'); c.className = 'ti-meta';
        c.textContent = (it.path ? it.path + ' · ' : '') + it.age;
        li.appendChild(a); li.appendChild(b); li.appendChild(c);
        list.appendChild(li);
      });
      list.hidden = items.length === 0;
      if (empty) empty.hidden = items.length > 0;
      else if (items.length === 0) {
        // Leer-Hinweis nachträglich anlegen
        var e = document.createElement('div');
        e.className = 't-empty'; e.setAttribute('data-empty', kind);
        e.textContent = kind === 'faults' ? 'Keine offenen Störungen' : 'Keine offenen Tickets';
        list.parentNode.insertBefore(e, list.nextSibling);
      }
      // gerade Gelöstes steht in der Liste, zählt aber nicht zu „total“
      var rest = Math.max(0, total - items.filter(function (it) { return !it.done; }).length);
      more.hidden = rest === 0;
      more.textContent = rest ? '… und ' + rest + ' weitere' : '';
    };
    var refresh = function () {
      fetch('/terminal/info.json', { cache: 'no-store', credentials: 'same-origin' })
        .then(function (r) {
          // Anlage nicht mehr zugeordnet/ausgeblendet (403/404 ...): zurück zum Schoner statt veralteter Liste
          if (r.status === 403 || r.status === 404 || r.redirected) { location.replace('/terminal'); return null; }
          if (!r.ok) return null; // vorübergehender Fehler: alter Stand bleibt
          return r.json();
        })
        .then(function (d) {
          if (!d) return;
          if (d.canFaults !== false) fill('faults', d.faults || [], d.faultsTotal || 0);
          if (d.canTickets !== false) fill('tickets', d.tickets || [], d.ticketsTotal || 0);
        })
        .catch(function () { /* offline: alter Stand bleibt */ });
    };
    setInterval(refresh, 30000);
    // sofort, wenn ein Anlagenstillstand beginnt oder endet (pdh-live.js)
    if (window.pdhLive) window.pdhLive.on(function () { refresh(); });

    // Vorgangsleiste: alle 30 s nur die Leiste neu holen (kein Seitenwechsel, Ruhezeit bleibt unberührt); nicht
    // während ein Fenster oder der Abschluss-Assistent offen ist.
    if (body.dataset.vbar === '1') {
      setInterval(function () {
        var bar = document.getElementById('vbar'), cw = document.getElementById('cw');
        if (!bar || document.querySelector('[data-bar-dialog]') || (cw && cw.classList.contains('open'))) return;
        fetch('/terminal/info?fragment=bar', { cache: 'no-store', credentials: 'same-origin' })
          .then(function (r) { return r.ok ? r.text() : null; })
          .then(function (html) {
            var cur = document.getElementById('vbar');
            if (!html || !cur || document.querySelector('[data-bar-dialog]')) return;
            var doc = new DOMParser().parseFromString(html, 'text/html');
            var next = doc.getElementById('vbar');
            if (next) { next = document.importNode(next, true); var st = cur.scrollTop; cur.replaceWith(next); next.scrollTop = st; }
          })
          .catch(function () { /* offline: alter Stand bleibt */ });
      }, 30000);
    }
  }

  // Gerätesitzung ohne Anmeldeteil (Schoner, Seite „keine Anlage“): auf Einstellungen hören. Wird das Terminal
  // zum globalen, lädt die Seite neu und wird zur Folienschau. (Info und Neu tun das im Anmeldeteil.)
  if (body.dataset.settingsEvents === '1' && mode !== 'global' && !saver && (body.dataset.cardEvents !== '1' || mode === 'schoner')) {
    try {
      var sev = new EventSource('/terminal/events');
      sev.addEventListener('settings', function (ev) {
        var d = null;
        try { d = JSON.parse(ev.data); } catch (e) { /* ungültig */ }
        if (d && (d.global_screen === true || (mode === 'schoner' && d.saver_slides === true) || fnChanged(d))) location.reload();
      });
      sev.onerror = function () { /* stumm: der EventSource verbindet selbst neu */ };
    } catch (e) { /* kein EventSource */ }
  }

  // Bildschirmschoner: eine Karte weckt ihn. Die UID wandert (mit Zeit) in den Sitzungsspeicher, die
  // Info-Seite meldet sie an wie eine frisch gelesene.
  if (body.dataset.cardEvents === '1' && mode === 'schoner') {
    try {
      var ses = new EventSource(CARD_ORIGIN + '/api/card/events');
      ses.addEventListener('card', function (ev) {
        var d = null;
        try { d = JSON.parse(ev.data); } catch (e) { /* ungültig */ }
        if (!d || typeof d.uid !== 'string' || !d.uid) return;
        if (seenCardEvent(d)) return;
        try { sessionStorage.setItem('pdh.pendingCard', JSON.stringify({ uid: d.uid, t: Date.now() })); } catch (e) { /* kein Speicher */ }
        ses.close();
        location.replace('/terminal/info');
      });
      ses.onerror = function () { /* stumm: der EventSource verbindet selbst neu */ };
    } catch (e) { /* kein Kartendienst */ }
  }

  // Rüsten (Neu, Rüsten): wer rüstet und was sichtbar ist, hängt an der Kartenanmeldung – bei Wechsel neu laden.
  // (Info-Seite mit Vorgangsleiste ebenfalls: Fertigmelden und Ergänzen hängen an der Anmeldung)
  // Zeiterfassung mit offenem Fenster „Macht jemand weiter?“ (#z-weiter): jede andere Karte lädt neu (auch ein
  // Wechsel von Karte zu Karte – das Fenster zeigt dann „<Name> übernimmt“), siehe unten.
  var zWeiter = mode === 'zeit' ? document.getElementById('z-weiter') : null;
  if (mode === 'neu' || mode === 'rusten' || mode === 'stillstand' || mode === 'melden' || mode === 'hmi' || mode === 'wartung' || mode === 'vorgaenge' || (mode === 'zeit' && !zWeiter) || (mode === 'info' && body.dataset.vbar === '1')) {
    document.addEventListener('pdh-card-login', function (e) {
      if (window.pdhCardBusy && window.pdhCardBusy()) return; // offener Assistent: Eingaben bleiben (pdh-card-work.js)
      if (!!e.detail !== (body.dataset.cardIn === '1')) location.reload();
    });
  }
  // Erfassen (terminal_erfassen.go): Name, Geräte und Formular gehören zur angemeldeten Person. Bei jedem Wechsel
  // (auch Karte zu Karte) verschwinden sie sofort, dann lädt die Seite neu – beim Abmelden erst, wenn der Server
  // die Abmeldung hat ('pdh-card-out'), sonst käme der alte Stand zurück. card = Name beim Aufbau der Seite, '' = ohne
  // Karte, undefined = unbekannt (dann nie, sonst liefe die Seite im Kreis).
  function erfCardWatch(card, hide, reload) {
    var pending = false, now = card;
    return {
      login: function (name, leaving) {
        if (card === undefined) return;
        now = name;
        if (now === card) return;
        pending = true;
        hide();
        if (!leaving) reload(!!now);
      },
      out: function () { if (pending) reload(!!now); }
    };
  }
  if (mode === 'erfassen' || mode === 'werkzeug') { // Werkzeugwechsel: terminal_tooling.go
    var erfName = document.querySelector('[data-card-name]');
    var erf = erfCardWatch(body.dataset.erfCard, function () {
      document.querySelectorAll('[data-erf-hide]').forEach(function (el) { el.style.display = 'none'; });
    }, function (login) { // immer neu abrufen, nie das abgesendete Formular wiederholen
      var dev = login && body.dataset.erfDevice;
      location.replace('/terminal/' + mode + (dev ? '?geraet=' + encodeURIComponent(dev) : ''));
    });
    document.addEventListener('pdh-card-login', function (e) {
      erf.login(e.detail && erfName ? erfName.textContent || '' : '', body.dataset.cardLeaving === '1');
    });
    document.addEventListener('pdh-card-out', erf.out);
  }
  if (zWeiter) {
    // Die Anmeldeleiste meldet jede Anmeldung und jede Nachfrage (ping) mit pdh-card-login; neu geladen wird nur, wenn
    // die angemeldete Karte eine andere ist als beim Aufbau der Seite (data-card = Name, leer ohne Karte) – sonst
    // liefe die Seite beim ersten ping im Kreis.
    var cardNameEl = document.querySelector('[data-card-name]');
    document.addEventListener('pdh-card-login', function (e) {
      var now = e.detail && cardNameEl ? (cardNameEl.textContent || '').trim() : '';
      if (now !== (zWeiter.dataset.card || '')) location.reload();
    });
    // Ablauf: nach data-until (Sekunden) neu laden – der Server lässt die Nachfrage ablaufen wie „keine Antwort“.
    // Frühestens 5 s nach dem Laden, damit eine falsch gehende Uhr am Gerät keine Schleife erzeugt.
    var zUntil = (parseInt(zWeiter.dataset.until, 10) || 0) * 1000, zLoaded = Date.now();
    if (zUntil > 0) {
      setInterval(function () { if (Date.now() >= zUntil && Date.now() - zLoaded > 5000) location.reload(); }, 1000);
    }
  }

  // Zeiterfassung (terminal_zeit.go): Stand (wer ist da, wer arbeitet woran) alle 30 s neu holen, solange kein Fenster offen ist.
  if (mode === 'zeit') {
    setInterval(function () {
      if (document.querySelector('.t-dialog')) return;
      fetch('/terminal/zeit?fragment=status', { cache: 'no-store', credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : null; })
        .then(function (html) {
          var cur = document.getElementById('z-status');
          if (!html || !cur || document.querySelector('.t-dialog')) return;
          var next = new DOMParser().parseFromString(html, 'text/html').getElementById('z-status');
          if (next) cur.replaceWith(document.importNode(next, true));
        })
        .catch(function () { /* offline: alter Stand bleibt */ });
    }, 30000);
  }

  // Vorgänge (terminal_vorgaenge.go): Eine vorgehaltene Karte öffnet den Stand der Person – von der Info-Seite aus
  // einmal je Anmeldung (Marker im Sitzungsspeicher, damit Zurück nicht gleich wieder dorthin führt).
  // Mit Vorgangsleiste entfällt der Sprung: die Leiste zeigt die Vorgänge der Person selbst.
  if (mode === 'info' && body.dataset.vorgaenge === '1' && body.dataset.vbar !== '1') {
    document.addEventListener('pdh-card-login', function (e) {
      var seen = false;
      try { seen = sessionStorage.getItem('pdh.vorgShown') === '1'; } catch (err) { /* kein Speicher */ }
      if (!e.detail) { try { sessionStorage.removeItem('pdh.vorgShown'); } catch (err) { /* ok */ } return; }
      if (seen) return;
      try { sessionStorage.setItem('pdh.vorgShown', '1'); } catch (err) { /* ok */ }
      location.href = '/terminal/vorgaenge';
    });
  }

  // Vorgänge: Beenden einer Störung/eines Tickets öffnet den Abschluss-Assistenten (Token nur für diesen Vorgang);
  // bei einer Aufgabe antwortet der Server mit der Liste.
  if (mode === 'vorgaenge' || (mode === 'info' && body.dataset.vbar === '1')) {
    var vNote = document.getElementById('v-note');
    var vShow = function (t) { vNote = document.getElementById('v-note') || vNote; if (!vNote) { alert(t); return; } vNote.textContent = t; vNote.hidden = false; };
    document.addEventListener('submit', function (ev) {
      var f = ev.target;
      if (!f || !f.hasAttribute || !f.hasAttribute('data-fin')) return;
      var sub = ev.submitter;
      if (sub && sub.getAttribute('formaction')) return; // „Warten“ im selben Formular: normal absenden
      ev.preventDefault();
      var btns = f.querySelectorAll('button');
      btns.forEach(function (b) { b.disabled = true; });
      fetch(f.action, {
        method: 'POST', credentials: 'same-origin', cache: 'no-store',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
        body: new URLSearchParams(new FormData(f)).toString()
      }).then(function (r) {
        var ct = r.headers.get('Content-Type') || '';
        if (ct.indexOf('application/json') >= 0) return r.json().then(function (d) { return { ok: r.ok, d: d }; });
        if (r.redirected) { location.href = r.url; return null; }
        return r.text().then(function (t) { return { ok: false, text: t }; });
      }).then(function (x) {
        if (!x) return;
        if (!x.ok || !x.d || !x.d.token) {
          btns.forEach(function (b) { b.disabled = false; });
          vShow((x.text || 'Das hat nicht geklappt – bitte nochmal versuchen.').slice(0, 200));
          return;
        }
        if (typeof window.pdhComplete !== 'function') { location.reload(); return; }
        var back = f.getAttribute('data-back') || '/terminal/vorgaenge';
        var who = f.querySelector('[name="who"]:checked');
        // abgebrochen: frisch laden – inzwischen kann eine andere Karte angemeldet sein
        (window.pdhCardComplete || window.pdhComplete)(x.d.type, x.d.id, function () { location.href = back; },
          Object.assign({}, x.d, { pre: x.d.pre || [], whoID: who ? who.value : '', onCancel: function () { location.href = back; } }));
      }).catch(function () {
        btns.forEach(function (b) { b.disabled = false; });
        vShow('Keine Verbindung – bitte nochmal versuchen.');
      });
    });
  }

  // Sensoren (ESPPDH) nach Kartenanmeldung: /terminal/sensors.json alle 10 s; ohne Anmeldung
  // oder ohne Recht liefert der Server {"show": false} – dann bleibt der Bereich leer und verborgen.
  var sens = document.querySelector('[data-sensors]');
  if (sens && mode === 'info') {
    var sensBody = sens.querySelector('[data-sensors-body]');
    var hsPrev = {};
    var mk = function (tag, cls, text) {
      var e = document.createElement(tag);
      if (cls) e.className = cls;
      if (text !== undefined) e.textContent = text;
      return e;
    };
    var hsNode = function (h) {
      var s = mk('span', 'hs ' + (h.Running ? 'hs-run' : (h.Stopped ? 'hs-stop' : 'hs-none')));
      s.appendChild(mk('span', 'hs-label', h.Label));
      s.appendChild(mk('code', 'hs-count', h.Count));
      s.appendChild(mk('span', 'hs-state', h.Running ? 'läuft' : (h.Stopped ? (h.Since ? 'steht seit ' + h.Since : 'kein Lebenszeichen') : 'noch kein Lebenszeichen')));
      if (hsPrev[h.ID] !== undefined && hsPrev[h.ID] !== h.Count) s.classList.add('hs-pulse');
      hsPrev[h.ID] = h.Count;
      return s;
    };
    var hideSensors = function () { sensBody.textContent = ''; sens.hidden = true; };
    var drawSensors = function (d) {
      if (!d || !d.show) { hideSensors(); return; }
      sensBody.textContent = '';
      sens.hidden = false;
      if (!d.available) sensBody.appendChild(mk('div', 't-sens', 'Werte gerade nicht verfügbar'));
      (d.handshakes || []).forEach(function (h) {
        var c = mk('div', 't-sens');
        c.appendChild(hsNode(h));
        sensBody.appendChild(c);
      });
      (d.devices || []).forEach(function (v) {
        var c = mk('div', 't-sens');
        var head = mk('div', 't-sens-head');
        head.appendChild(mk('span', null, v.Name));
        head.appendChild(hsNode(v.Handshake));
        c.appendChild(head);
        (v.Groups || []).forEach(function (g) {
          c.appendChild(mk('div', 't-sens-g', g.Name));
          (g.Rows || []).forEach(function (r) {
            var row = mk('div', 't-sens-row' + (r.Stale ? ' stale' : ''));
            row.appendChild(mk('span', null, r.Name));
            row.appendChild(mk('span', 'v', r.Value + (r.Unit ? ' ' + r.Unit : '')));
            c.appendChild(row);
          });
        });
        sensBody.appendChild(c);
      });
      if (!(d.devices || []).length && !(d.handshakes || []).length) sensBody.appendChild(mk('div', 't-sens', 'Keine Sensoren an dieser Anlage'));
    };
    var pullSensors = function () {
      fetch('/terminal/sensors.json', { cache: 'no-store', credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.json() : null; })
        .then(drawSensors)
        .catch(function () { /* offline: alter Stand bleibt */ });
    };
    document.addEventListener('pdh-card-login', function (e) {
      if (!e.detail) hideSensors(); // abgemeldet: sofort weg, nicht erst beim nächsten Abruf
      pullSensors();
    });
    pullSensors();
    setInterval(pullSensors, 10000);
  }

  // Kartenleser: der Kartendienst auf dem Pi (nur Gerätesitzung, data-card-events) meldet
  // gelesene Karten per Server-Sent Events; die Seite reicht sie an PDH weiter.
  if (body.dataset.cardEvents === '1' && mode !== 'schoner') {
    var bar = document.querySelector('[data-card-bar]');
    var nameEl = document.querySelector('[data-card-name]');
    var msgEl = document.querySelector('[data-card-msg]');
    var logoutBtn = document.querySelector('[data-card-logout]');
    if (bar && nameEl && msgEl && logoutBtn) {
      var loggedIn = false, lastPing = 0, msgTimer = null, gen = 0;
      var onLoginChange = function () {}; // wird vom Anmeldeteil unten gesetzt
      var onReader = function () {};      // Leserstatus des Kartendienstes
      var notify = parseNotify(body.dataset.cardNotify); // wirksame Benachrichtigungsarten (alter PDH: [])
      var reportOk = true;
      // Ergebnis an das lokale Terminal melden (Windows-Mitteilung im Hintergrund). Jeder Fehler und jedes 404
      // (älteres Terminal ohne diese Schnittstelle) bleibt stumm; nach dem ersten Fehlschlag ruht es bis zum Neuladen.
      var report = function (d, logout) {
        if (!reportOk) return;
        try {
          fetch(CARD_ORIGIN + '/api/card/result', {
            mode: 'cors', method: 'POST', cache: 'no-store',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(resultPayload(d, notify, logout))
          }).then(function (r) { if (!r.ok) reportOk = false; })
            .catch(function () { reportOk = false; });
        } catch (e) { reportOk = false; }
      };
      var post = function (url, data) {
        return fetch(url, {
          method: 'POST', credentials: 'same-origin', cache: 'no-store',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(data || {})
        });
      };
      var showBar = function (name) {
        loggedIn = !!name;
        nameEl.textContent = name || '';
        bar.hidden = !loggedIn;
        onLoginChange();
        // Sensoren (unten) sofort neu laden bzw. ausblenden
        document.dispatchEvent(new CustomEvent('pdh-card-login', { detail: loggedIn }));
      };
      var showMsg = function (text) {
        msgEl.textContent = text;
        msgEl.hidden = false;
        if (msgTimer) clearTimeout(msgTimer);
        msgTimer = setTimeout(function () { msgEl.hidden = true; }, 4000);
      };
      var ping = function () {
        lastPing = Date.now();
        var g = gen; // Antworten aus älterer Generation (vor Abmelden/neuer Karte) verwerfen
        post('/terminal/card/ping').then(function (r) { return r.ok ? r.json() : null; })
          .then(function (d) { if (d && g === gen) showBar(d.active ? d.name : ''); })
          .catch(function () { /* offline: Stand bleibt */ });
      };
      // Arbeitet die angemeldete Person noch im Assistenten, fragt pdh-card-work.js zuerst nach „Unterbrechen“
      var onCard = function (uid) {
        if (loggedIn && window.pdhCardHold && window.pdhCardHold(function () { return readCard(uid); })) return;
        readCard(uid);
      };
      var readCard = function (uid) {
        var g = ++gen;
        return post('/terminal/card', { uid: uid })
          .then(function (r) { return r.json().catch(function () { return null; }); })
          .then(function (d) {
            if (!d) return;
            if (g !== gen) return;
            report(d, false);
            if (d.ok) { msgEl.hidden = true; showBar(d.name); lastPing = Date.now(); }
            else if (d.message) showMsg(d.message);
          })
          .catch(function () { /* offline: ignorieren */ });
      };
      logoutBtn.addEventListener('click', function () {
        if (window.pdhCardHold && window.pdhCardHold(logout)) return;
        logout();
      });
      var logout = function () {
        gen++;
        var who = nameEl.textContent;
        body.dataset.cardLeaving = '1';
        showBar('');
        return post('/terminal/card/abmelden').then(function (r) {
          report(logoutResult(r, who), true);
        }).catch(function () {}).then(function () {
          delete body.dataset.cardLeaving;
          document.dispatchEvent(new CustomEvent('pdh-card-out'));
        });
      };
      // Berührung bei laufender Kartensitzung: höchstens alle 20 s nachfragen, ob sie noch läuft
      document.addEventListener('pointerdown', function (ev) {
        if (loggedIn && Date.now() - lastPing > 20000 && !logoutBtn.contains(ev.target)) ping();
      }, true);
      ping();

      // ---- Anmeldung ohne Kartenleser ----
      var panel = document.getElementById('login-panel');
      var keypad = document.getElementById('login-keypad');
      var pwBtn = document.getElementById('login-password-btn');
      var dialog = document.getElementById('login-dialog');
      if (panel && keypad && pwBtn && dialog) {
        var loginMsg = panel.querySelector('[data-login-msg]');
        var fieldsEl = panel.querySelector('[data-login-fields]');
        var cardIn = document.getElementById('login-card');
        var pinIn = document.getElementById('login-pin');
        var userIn = document.getElementById('login-user');
        var passIn = document.getElementById('login-pass');
        var dForm = dialog.querySelector('form');
        var settings = {
          manual_login: body.dataset.manualLogin || 'card_pin',
          password_button: body.dataset.passwordButton !== '0',
          idle: idle
        };
        // Ältere Geräte senden kein „reader“: dann bleibt es beim Standard „ok“ (= nach 3 s ohne Ereignis).
        var reader = 'ok';
        var activeIn = cardIn, dialogOpen = false;
        var padEl = panel.querySelector('[data-login-pad]');
        var padOpen = false;
        var padEvent = function (ev) { padOpen = keypadState(padOpen, ev); };

        var render = function () {
          var view = loginView(reader, settings);
          var btn = !loggedIn && (showPasswordButton(reader, settings) || view === 'password');
          if (!btn) dialogOpen = false; // ohne den Knopf kein Dialog; ein funktionierender Leser schließt ihn nicht
          if (loggedIn) { padEvent('login'); clearInputs(); } // Karte hat angemeldet: halb getippte Eingaben verwerfen
          // Der Dialog Benutzer/Passwort öffnet nur auf ausdrücklichen Klick auf den Knopf, nie von selbst.
          var open = !loggedIn && dialogOpen;
          var noReader = !loggedIn && view === 'none';
          var fields = !loggedIn && (view === 'card_pin' || view === 'card_only');
          loginMsg.textContent = noReader ? 'Kein Kartenleser – Anmeldung nicht möglich' : '';
          loginMsg.hidden = !noReader;
          fieldsEl.hidden = !fields;
          if (!fields) padEvent('cancel');
          padEl.hidden = !padOpen;
          cardIn.setAttribute('aria-expanded', padOpen ? 'true' : 'false');
          pinIn.hidden = view !== 'card_pin';
          if (pinIn.hidden && activeIn === pinIn) activeIn = cardIn;
          pwBtn.hidden = !btn;
          dialog.hidden = !open;
          panel.hidden = loginMsg.hidden && fieldsEl.hidden && pwBtn.hidden;
          // der Assistent zeigt „Anmelden“ im Kopf nur, wenn es etwas anzumelden gibt
          document.dispatchEvent(new CustomEvent('pdh-login-panel', { detail: !panel.hidden }));
        };
        onLoginChange = render;
        var clearInputs = function (keepFocus) {
          cardIn.value = ''; pinIn.value = ''; userIn.value = ''; passIn.value = '';
          if (keepFocus) return; // nach Fehlschlag: Fokus im Feld lassen, nur der Inhalt wird geleert
          var ae = document.activeElement;
          if (ae && (ae === pinIn || ae === userIn || ae === passIn)) ae.blur(); // activeIn passt zum Fokus
          activeIn = cardIn;
        };
        var submit = function (data) {
          var good = false, g = ++gen; // Antworten älterer Versuche/Abmelden verwerfen
          post('/terminal/login', data)
            .then(function (r) {
              var status = r.status;
              return r.json().catch(function () { return null; }).then(function (d) { return { s: status, d: d }; });
            })
            .then(function (x) {
              if (g !== gen) return;
              var d = x.d;
              if (d && d.ok) { good = true; msgEl.hidden = true; dialogOpen = false; padEvent('login'); showBar(d.name); lastPing = Date.now(); }
              else if (x.s === 429) showMsg((d && d.message) || 'Bitte kurz warten');
              else showMsg((d && d.message) || 'Anmeldung fehlgeschlagen');
            })
            .catch(function () { if (g === gen) showMsg('Anmeldung fehlgeschlagen'); }) // Netzfehler
            .then(function () { clearInputs(!good); if (!good) padEvent('open'); render(); }); // Eingaben nach jedem Versuch leeren; blurren nur nach Erfolg
        };

        // Ziffernfeld: 0–9, A–F, Löschen, OK (Tasten mindestens 64 px, siehe .t-keypad)
        var mkKey = function (label, val, aria, primary) {
          var b = document.createElement('button');
          b.type = 'button'; b.className = 't-btn' + (primary ? ' primary' : '');
          b.textContent = label; b.setAttribute('data-key', val);
          if (aria) b.setAttribute('aria-label', aria);
          return b;
        };
        '0123456789ABCDEF'.split('').forEach(function (k) { keypad.appendChild(mkKey(k, k)); });
        keypad.appendChild(mkKey('⌫', 'del', 'Löschen'));
        keypad.appendChild(mkKey('OK', 'ok', 'OK', true));
        cardIn.addEventListener('focus', function () { activeIn = cardIn; });
        // Nur ein Antippen des Kartenfeldes klappt das Ziffernfeld aus (Fokus allein nicht).
        cardIn.addEventListener('click', function () { activeIn = cardIn; padEvent('open'); render(); });
        panel.querySelector('[data-login-collapse]').addEventListener('click', function () { padEvent('cancel'); render(); });
        document.addEventListener('pdh-idle', function () { padEvent('idle'); render(); });
        pinIn.addEventListener('focus', function () { activeIn = pinIn; });
        keypad.addEventListener('pointerdown', function (ev) { ev.preventDefault(); }); // Fokus im Feld lassen
        keypad.addEventListener('click', function (ev) {
          var b = ev.target.closest ? ev.target.closest('button[data-key]') : null;
          if (!b) return;
          var k = b.getAttribute('data-key'), f = activeIn;
          if (k === 'del') { f.value = f.value.slice(0, -1); return; }
          if (k === 'ok') {
            var view = loginView(reader, settings), card = cardIn.value.trim();
            if (!card) { cardIn.focus(); return; }
            if (view === 'card_pin') {
              if (!pinIn.value) { pinIn.focus(); return; }
              padEvent('ok'); render();
              submit({ kind: 'card_pin', card: card, pin: pinIn.value });
            } else if (view === 'card_only') {
              padEvent('ok'); render();
              submit({ kind: 'card_only', card: card });
            }
            return;
          }
          if (f === pinIn && !/^[0-9]$/.test(k)) return; // PIN nur Ziffern
          if (f.value.length < (f === pinIn ? 8 : 32)) f.value += k;
        });

        // Dialog Benutzer/Passwort
        pwBtn.addEventListener('click', function () { dialogOpen = true; render(); if (window.pdhKbGesture) window.pdhKbGesture(); userIn.focus(); });
        dialog.querySelector('[data-login-cancel]').addEventListener('click', function () {
          dialogOpen = false; clearInputs(); render();
        });
        dForm.addEventListener('submit', function (ev) {
          ev.preventDefault();
          var u = userIn.value.trim(), p = passIn.value;
          if (!u || !p) { showMsg('Anmeldung fehlgeschlagen'); clearInputs(true); return; }
          submit({ kind: 'password', user: u, password: p });
        });

        onReader = function (state) {
          reader = (state === 'none' || state === 'error') ? state : 'ok';
          render();
        };

        // Einstellungen des Terminals: Anfangswerte stehen in der Seite, Änderungen kommen sofort per Strom.
        try {
          var sset = new EventSource('/terminal/events');
          sset.addEventListener('settings', function (ev) {
            var d = null;
            try { d = JSON.parse(ev.data); } catch (e) { /* ungültig */ }
            if (!d) return;
            if (d.global_screen === true) { location.reload(); return; } // jetzt ein globales Terminal: Seite wird zur Folienschau
            if (fnChanged(d)) { location.reload(); return; } // Funktion oder Farbschema geändert: Kacheln und Farben neu
            if (typeof d.manual_login === 'string') settings.manual_login = d.manual_login;
            if (typeof d.password_button === 'boolean') settings.password_button = d.password_button;
            // neue Rückkehrzeit gilt ab dem nächsten Zurücksetzen des Timers
            if (typeof d.idle === 'number' && d.idle > 0) { idle = d.idle; settings.idle = d.idle; body.dataset.idle = String(d.idle); }
            if (Array.isArray(d.card_notify)) notify = parseNotify(JSON.stringify(d.card_notify));
            render();
          });
          sset.onerror = function () { /* stumm: der EventSource verbindet selbst neu */ };
        } catch (e) { /* kein EventSource */ }
        render();
      }

      try {
        var es = new EventSource(CARD_ORIGIN + '/api/card/events');
        es.addEventListener('reader', function (ev) {
          var d = null;
          try { d = JSON.parse(ev.data); } catch (e) { /* ungültig */ }
          if (d && typeof d.state === 'string') onReader(d.state);
        });
        es.addEventListener('card', function (ev) {
          var d = null;
          try { d = JSON.parse(ev.data); } catch (e) { /* ungültig */ }
          if (d && typeof d.uid === 'string' && d.uid) {
            // Doppelte Wiedergabe sonst: Karte doppelt gemeldet bzw. nach "Abmelden" + Navigation wieder angemeldet.
            if (seenCardEvent(d)) return;
            onCard(d.uid);
          }
        });
        es.onerror = function () { /* stumm: der EventSource verbindet selbst neu */ };
      } catch (e) { /* kein Kartendienst */ }

      // Karte vom Schoner: wie eine frisch gelesene anmelden (Eintrag wird sofort gelöscht, höchstens 10 s alt).
      var pending = '';
      try { pending = takePendingCard(sessionStorage, Date.now()); } catch (e) { /* kein Speicher */ }
      if (pending) onCard(pending);
    }
  }

  // Zwischenspeicher des lokalen Terminals (Ursprung wie bei /api/card/result). Fehler und 404 (älteres
  // Terminal) bleiben stumm; nach dem ersten Fehlschlag ruht es bis zum Neuladen.
  var cacheOk = !testView;
  function cacheCall(method, data) {
    if (!cacheOk) return;
    try {
      var opt = { mode: 'cors', method: method, cache: 'no-store' };
      if (data) { opt.headers = { 'Content-Type': 'application/json' }; opt.body = JSON.stringify(data); }
      fetch(CARD_ORIGIN + '/api/slides/cache', opt)
        .then(function (r) { if (!r.ok) cacheOk = false; })
        .catch(function () { cacheOk = false; });
    } catch (e) { cacheOk = false; }
  }

  // Normales Terminal (Gerätesitzung): ein eventuell vorhandener Zwischenspeicher wird gelöscht.
  if (mode !== 'global' && body.dataset.cardEvents === '1') cacheCall('DELETE', null);

  // Infobildschirm: Folienschau (Player: ui/pdh-slides.js).
  if (mode === 'global' || saver) {
    var stage = document.getElementById('g-stage');
    var player = null;
    var cachedVersion = null, caching = false, again = false;
    document.addEventListener('contextmenu', function (ev) { ev.preventDefault(); });
    document.addEventListener('selectstart', function (ev) { ev.preventDefault(); });
    document.addEventListener('dragstart', function (ev) { ev.preventDefault(); });

    // Zwischenspeicher füllen: Bilder einzeln holen, base64, dann an das lokale Terminal senden.
    var toB64 = function (blob) {
      return new Promise(function (res, rej) {
        var fr = new FileReader();
        fr.onload = function () { var s = String(fr.result); res(s.slice(s.indexOf(',') + 1)); };
        fr.onerror = function () { rej(fr.error); };
        fr.readAsDataURL(blob);
      });
    };
    var saveCache = function (json) {
      if (saver || !cacheOk || json.version === cachedVersion) return; // nur globale Terminals legen den Zwischenspeicher an
      if (caching) { again = true; return; }
      caching = true;
      var imgs = {}, total = 0;
      var chain = Promise.resolve();
      json.slides.forEach(function (s) {
        if (s.kind !== 'image' || !s.image_url) return;
        chain = chain.then(function () {
          if (total > 50 * 1024 * 1024) return null;
          return fetch(s.image_url, { credentials: 'same-origin' })
            .then(function (r) { return r.ok ? r.blob() : null; })
            .then(function (b) { if (!b || b.size > 5 * 1024 * 1024) return null; total += b.size; return toB64(b); })
            .then(function (b64) { if (b64) imgs[s.id] = b64; })
            .catch(function () { /* Bild fehlt im Zwischenspeicher */ });
        });
      });
      chain.then(function () {
        cachedVersion = json.version;
        cacheCall('POST', cachePayload(json, imgs));
      }).catch(function () { /* stumm */ }).then(function () {
        caching = false;
        if (again) { again = false; player.load(true); }
      });
    };

    // Netzfehler zählen (Folienliste und Ereignisstrom getrennt); ab OUTAGE_LIMIT in Folge zur Startseite des
    // Terminals: sie zeigt offline die zwischengespeicherte Folienschau und kehrt nach PDH zurück, sobald es antwortet.
    var loadFails = 0, streamFails = 0, left = false;
    var leaveOnOutage = function (st) {
      if (!saver && !testView && st.leave && !left) { left = true; location.replace(CARD_ORIGIN + '/start'); }
    };
    // Eingabe: Tippen auf freie Fläche oder Wischen nach links blättert weiter (Player), ein Vorgang öffnet seine Ansicht.
    // Schoner: nur ein Vorgang öffnet seine Ansicht, jede andere Berührung weckt das Terminal.
    // Fehlt der Player (Seitenaufruf genau beim Rollentausch), nach einer Minute neu laden statt stehen zu bleiben.
    if (!window.pdhSlides || typeof window.pdhSlides.mount !== 'function') {
      withoutPlayer(saver, window, document);
      return;
    }
    player = window.pdhSlides.mount(stage, {
      url: '/terminal/slides.json',
      interactive: !saver,
      onTap: function (item) {
        if (item && (item.kind === 'fault' || item.kind === 'ticket') && /^[0-9a-fA-F-]{36}$/.test(item.id)) location.href = '/terminal/vorgang/' + item.kind + '/' + item.id;
        else if (saver) location.replace('/terminal/info');
      },
      onData: saveCache,
      onOffline: function (failed) { // Abfrage der Folienliste: PDH hat geantwortet (false) oder nicht (true)
        var st = outageStep(loadFails, failed); loadFails = st.fails;
        if (failed) leaveOnOutage(st);
      },
      isOffline: function () { return streamFails > 0; }
    });

    // Änderungen: Ereignis „slides“ lädt neu, „settings“ mit global_screen aus macht die Seite zum normalen Terminal.
    if (!testView) try {
      var gev = new EventSource('/terminal/events');
      gev.addEventListener('slides', function () { player.load(true); });
      gev.addEventListener('settings', function (ev) {
        var d = null;
        try { d = JSON.parse(ev.data); } catch (e) { /* ungültig */ }
        if (d && ((saver ? (d.global_screen === true || d.saver_slides === false) : d.global_screen === false) || fnChanged(d))) location.reload();
      });
      gev.onopen = function () { streamFails = outageStep(streamFails, false).fails; };
      gev.onerror = function () { // der EventSource verbindet selbst neu; viele Fehler in Folge = PDH nicht erreichbar
        var st = outageStep(streamFails, true); streamFails = st.fails; leaveOnOutage(st);
        player.skipIfOffline();
      };
    } catch (e) { /* kein EventSource */ }
  }
})();

// Folien-Player (Infobildschirm): gemeinsam für das Terminal (terminal.js) und den Bildschirmschoner.
// window.pdhSlides.mount(stage, opts) -> { load(keep), next(), stop(), skipIfOffline() }
// opts: { url, interactive, onTap(item), onStatus(text), onData(doc), onOffline(failed), isOffline() }
//   url          Adresse der Folienliste (nur über opts, nie aus Cookie oder Speicher)
//   interactive  true: Tippen auf freie Fläche und Wischen nach links blättern, ein Vorgang meldet sich über onTap;
//                false: nichts blättert, jede Berührung meldet sich über onTap (Vorgang oder null)
//   onTap(item)  item = {kind, id} der angetippten Zeile mit data-kind und data-id, sonst null
//   onStatus(t)  kurzer Statustext bei fehlender Verbindung, '' sobald PDH antwortet
//   onData(doc)  die geladene Folienliste (nach dem Zeichnen), z. B. für einen Zwischenspeicher
//   onOffline(f) Ergebnis jeder Abfrage der Folienliste: f = true bei Netzfehler, false wenn PDH geantwortet hat
//   isOffline()  zusätzliche Offline-Auskunft des Hosts (z. B. Ereignisstrom ohne Verbindung)
//   onResponse(r) (frei) jede Antwort der Folienliste vor der Auswertung; gibt der Host true zurück, hat er sie
//                erledigt: der Player wertet sie nicht aus (Bildschirmschoner: 401, 409, 503 …). Mit onResponse lädt
//                der Player nie selbst neu; eine umgeleitete Antwort wertet er auch bei false nicht aus.
//                Ohne onResponse wie bisher (Terminal): 403 oder Umleitung laden die Seite neu, andere Fehler lassen
//                den alten Stand stehen.
//   onReload(why) (frei) statt location.reload(), wenn die frame-src-Regel der Folien nicht zur Seite passt ('csp').
// Ohne url fragt der Player nichts ab. Nach stop() wirkt auch eine noch laufende Abfrage nicht mehr.
// Die Seite zeichnet nur über textContent bzw. DOM-Methoden, nie HTML aus den Daten.
(function () {
  'use strict';
  var T = function (s) { return typeof window.pdhT === 'function' ? window.pdhT(s) : s; };

  // Kreisdiagramm der Rüstzeiten nach Anlagen (Statistikfolie und Seite „Rüstzeiten – Auswertung“; derselbe Text steht
  // in setup_report.gohtml). Geometrie rein; Zeichnen nur über DOM-Methoden und textContent, nie HTML aus Daten.
  // slices: [{label, value, count, percent, color, duration, reasons}]. Rückgabe je Stück mit value > 0:
  // {d: Pfad, x, y: Ort der Prozentangabe, slice}.
  function pieGeometry(slices, cx, cy, r) {
    var out = [], total = 0;
    var list = Array.isArray(slices) ? slices : [];
    list.forEach(function (s) { var v = Number(s && s.value); if (v > 0) total += v; });
    if (!(total > 0)) return out;
    var rnd = function (n) { return Math.round(n * 10) / 10; };
    var pt = function (a, rr) { return rnd(cx + rr * Math.cos(a)) + ' ' + rnd(cy + rr * Math.sin(a)); };
    var a0 = -Math.PI / 2;
    list.forEach(function (s, idx) {
      var v = Number(s && s.value);
      if (!(v > 0)) return;
      var a1 = a0 + 2 * Math.PI * v / total, mid = (a0 + a1) / 2, d;
      if (v >= total) {
        d = 'M ' + (cx - r) + ' ' + cy + ' A ' + r + ' ' + r + ' 0 1 1 ' + (cx + r) + ' ' + cy + ' A ' + r + ' ' + r + ' 0 1 1 ' + (cx - r) + ' ' + cy + ' Z';
      } else {
        d = 'M ' + cx + ' ' + cy + ' L ' + pt(a0, r) + ' A ' + r + ' ' + r + ' 0 ' + (a1 - a0 > Math.PI ? 1 : 0) + ' 1 ' + pt(a1, r) + ' Z';
      }
      out.push({ d: d, x: rnd(cx + r * 0.62 * Math.cos(mid)), y: rnd(cy + r * 0.62 * Math.sin(mid)), slice: s, i: idx });
      a0 = a1;
    });
    return out;
  }
  // Text für den barrierefreien Titel: „Anlage A 60 %, Anlage B 40 %“.
  function pieText(pie) {
    var sl = pie && Array.isArray(pie.slices) ? pie.slices : [];
    return sl.map(function (s) { return String(s.label) + ' ' + Number(s.percent) + ' %'; }).join(', ');
  }
  // Farbe nur als Hexwert, sonst Grau.
  function pieColor(c) {
    return typeof c === 'string' && /^#[0-9a-fA-F]{6}$/.test(c) ? c : '#94a3b8';
  }
  // Beschriftungsfarbe nach Helligkeit des Stücks: dunkle Schrift auf hellen, weiße auf dunklen Farben; das Kontrastverhältnis
  // ist so immer mindestens 4,5 : 1, ohne auf einen Rand angewiesen zu sein.
  function pieTextColor(c) {
    var h = pieColor(c), lin = function (v) { v = v / 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };
    var lum = 0.2126 * lin(parseInt(h.slice(1, 3), 16)) + 0.7152 * lin(parseInt(h.slice(3, 5), 16)) + 0.0722 * lin(parseInt(h.slice(5, 7), 16));
    return lum > 0.179 ? '#000000' : '#ffffff';
  }
  // Eine Zeile der Legende: „Anlage – Dauer – Anteil % – Anzahl Rüstvorgänge“ (Dauer und Anzahl nur, wenn vorhanden).
  // Texte: PIE_TX (Seite, je Art) oder die Texte der Rüstzeiten (Folie).
  function pieLine(s) {
    var tx = (typeof PIE_TX === 'object' && PIE_TX) || {};
    var parts = [String(s.label)];
    if (s.duration) parts.push(String(s.duration));
    parts.push(Number(s.percent) + ' %');
    var n = Number(s.count);
    if (n > 0) parts.push(n === 1 ? '1 ' + (tx.one || 'Rüstvorgang') : n + ' ' + (tx.many || 'Rüstvorgänge'));
    return parts.join(' – ');
  }
  // Ein Stück oder ein Legendeneintrag zum Antippen: Tastatur (Enter, Leertaste) und Maus/Finger.
  function pieBindPick(el, text, fn) {
    el.setAttribute('tabindex', '0');
    el.setAttribute('role', 'button');
    el.setAttribute('aria-pressed', 'false');
    el.setAttribute('aria-label', text);
    el.addEventListener('click', fn);
    el.addEventListener('keydown', function (ev) {
      if (ev && (ev.key === 'Enter' || ev.key === ' ')) {
        if (ev.preventDefault) ev.preventDefault();
        fn();
      }
    });
  }
  var pieSeq = 0;
  // Ein Kreisdiagramm samt Legende als DOM-Baum (div.pie-box). Mit onPick(Stück, Nummer) sind Stücke und
  // Legendeneinträge antippbar; box.setPicked(Nummer oder -1) markiert das gewählte Stück. Die Legende nennt alle
  // Einträge, auch solche ohne Stück (Anteil 0); mit maxLegend > 0 zeigt sie höchstens so viele und dann „+N weitere“.
  function drawPie(pie, onPick, maxLegend) {
    var NS = 'http://www.w3.org/2000/svg', n = ++pieSeq;
    var box = document.createElement('div');
    box.className = 'pie-box';
    var geo = pieGeometry(pie && pie.slices, 150, 150, 140);
    if (!geo.length) {
      var none = document.createElement('div');
      none.className = 'pie-none';
      none.textContent = (typeof PIE_TX === 'object' && PIE_TX && PIE_TX.none) || 'Keine abgeschlossenen Rüstzeiten';
      box.appendChild(none);
      return box;
    }
    var pick = typeof onPick === 'function' ? onPick : null;
    var paths = {}, items = {};
    var svg = document.createElementNS(NS, 'svg');
    svg.setAttribute('viewBox', '0 0 300 300');
    svg.setAttribute('class', 'pie-svg');
    if (pick) { // mit Schaltflächen darin: Gruppe mit Beschriftung statt Bild
      svg.setAttribute('role', 'group');
      svg.setAttribute('aria-label', ((typeof PIE_TX === 'object' && PIE_TX && PIE_TX.title) || 'Anteil der Anlagen an der Rüstdauer') + ' – ' + String((pie && pie.title) || '') + ': ' + pieText(pie));
    } else {
      svg.setAttribute('role', 'img');
      svg.setAttribute('aria-labelledby', 'pie-t' + n + ' pie-d' + n);
    }
    var t = document.createElementNS(NS, 'title');
    t.setAttribute('id', 'pie-t' + n);
    t.textContent = ((typeof PIE_TX === 'object' && PIE_TX && PIE_TX.title) || 'Anteil der Anlagen an der Rüstdauer') + ' – ' + String((pie && pie.title) || '');
    var ds = document.createElementNS(NS, 'desc');
    ds.setAttribute('id', 'pie-d' + n);
    ds.textContent = pieText(pie);
    svg.appendChild(t);
    svg.appendChild(ds);
    geo.forEach(function (g) {
      var p = document.createElementNS(NS, 'path');
      p.setAttribute('d', g.d);
      p.setAttribute('fill', pieColor(g.slice.color));
      p.setAttribute('class', 'pie-slice');
      if (pick) {
        pieBindPick(p, pieLine(g.slice), function () { pick(g.slice, g.i); });
        p.setAttribute('class', 'pie-slice pie-pick');
      }
      paths[g.i] = p;
      svg.appendChild(p);
    });
    geo.forEach(function (g) {
      if (!(Number(g.slice.percent) >= 4)) return; // kleine Stücke nur in der Legende
      var tx = document.createElementNS(NS, 'text');
      tx.setAttribute('x', g.x);
      tx.setAttribute('y', g.y + 7);
      tx.setAttribute('class', 'pie-pct');
      tx.setAttribute('pointer-events', 'none');
      tx.style.fill = pieTextColor(g.slice.color);
      tx.style.stroke = 'none';
      tx.textContent = Number(g.slice.percent) + ' %';
      svg.appendChild(tx);
    });
    box.appendChild(svg);
    var ul = document.createElement('ul');
    ul.className = 'pie-legend';
    var entries = Array.isArray(pie.slices) ? pie.slices : [];
    var shown = maxLegend > 0 ? Math.min(entries.length, maxLegend) : entries.length;
    entries.slice(0, shown).forEach(function (s, k) {
      var li = document.createElement('li');
      var sw = document.createElement('span');
      sw.className = 'sw';
      sw.style.backgroundColor = pieColor(s.color);
      li.appendChild(sw);
      li.appendChild(document.createTextNode(pieLine(s)));
      if (pick) {
        pieBindPick(li, pieLine(s), function () { pick(s, k); });
        li.setAttribute('class', 'pie-pick');
      }
      items[k] = li;
      ul.appendChild(li);
    });
    if (shown < entries.length) {
      var more = document.createElement('li');
      more.textContent = T('+%d weitere').replace('%d', entries.length - shown);
      ul.appendChild(more);
    }
    box.appendChild(ul);
    box.setPicked = function (k) {
      Object.keys(paths).forEach(function (key) {
        var i = Number(key);
        paths[i].setAttribute('class', 'pie-slice' + (pick ? ' pie-pick' : '') + (i === k ? ' pie-on' : ''));
        paths[i].setAttribute('aria-pressed', i === k ? 'true' : 'false');
      });
      Object.keys(items).forEach(function (key) {
        var i = Number(key);
        items[i].setAttribute('class', (pick ? 'pie-pick' : '') + (i === k ? ' pie-on' : ''));
        items[i].setAttribute('aria-pressed', i === k ? 'true' : 'false');
      });
    };
    return box;
  }
  // Die Rüstgründe einer Anlage als Liste mit Balken in der Farbe der Anlage (div.pie-detail-body).
  function drawPieReasons(slice) {
    var wrap = document.createElement('div');
    wrap.className = 'pie-detail-body';
    var h = document.createElement('div');
    h.className = 'pie-detail-h';
    h.textContent = 'Rüstgründe – ' + String(slice.label);
    wrap.appendChild(h);
    var ul = document.createElement('ul');
    ul.className = 'pie-reasons';
    (Array.isArray(slice.reasons) ? slice.reasons : []).forEach(function (r) {
      var li = document.createElement('li');
      var bar = document.createElement('span');
      bar.className = 'pie-rbar';
      var fill = document.createElement('span');
      fill.className = 'pie-rfill';
      fill.style.width = Math.max(0, Math.min(100, Number(r.percent) || 0)) + '%';
      fill.style.backgroundColor = pieColor(slice.color);
      bar.appendChild(fill);
      li.appendChild(bar);
      li.appendChild(document.createTextNode(pieLine(r)));
      ul.appendChild(li);
    });
    wrap.appendChild(ul);
    return wrap;
  }
  // Das Kreisdiagramm nach Anlagen (div.pie-set); ohne Diagramm leer. Enthalten die Stücke Gründe (Seite), zeigt
  // Antippen eines Stücks oder Legendeneintrags darunter die Gründe der Anlage, nochmal Antippen blendet sie aus;
  // ohne Gründe (Folie) ist nichts antippbar.
  function drawPieSet(pies) {
    var set = document.createElement('div');
    set.className = 'pie-set';
    var list = Array.isArray(pies) ? pies : [];
    if (!list.length) return set;
    var pie = list[0];
    var slices = Array.isArray(pie.slices) ? pie.slices : [];
    // Ohne Gründe zum Aufklappen (Folie, Ordnung & Sauberkeit mit nur einem Grund) ist nichts antippbar.
    var noReasons = typeof PIE_TX === 'object' && PIE_TX && PIE_TX.noReasons;
    var interactive = !noReasons && slices.some(function (s) { return Array.isArray(s.reasons) && s.reasons.length > 0; });
    var holder = document.createElement('div');
    holder.className = 'pie-holder';
    var detail = document.createElement('div');
    detail.className = 'pie-detail';
    var cur = -1, box = null;
    var onPick = function (slice, k) {
      while (detail.firstChild) detail.removeChild(detail.firstChild);
      cur = cur === k ? -1 : k;
      box.setPicked(cur);
      if (cur >= 0) detail.appendChild(drawPieReasons(slice));
    };
    box = drawPie(pie, interactive ? onPick : null, interactive ? 0 : 10); // Folie: höchstens 10 Legendenzeilen
    holder.appendChild(box);
    set.appendChild(holder);
    if (interactive && typeof box.setPicked === 'function') {
      var hint = document.createElement('div');
      hint.className = 'pie-hint';
      hint.textContent = 'Anlage antippen: Rüstgründe anzeigen';
      set.appendChild(hint);
      set.appendChild(detail);
    }
    return set;
  }

  // Folienschau des Infobildschirms – reine Funktionen.
  // Nächste Folie (reihum); ohne Folien 0.
  function nextSlideIndex(slides, i) {
    var n = Array.isArray(slides) ? slides.length : 0;
    if (n < 1) return 0;
    if (typeof i !== 'number' || i < 0 || i >= n - 1) return 0;
    return i + 1;
  }
  // Anzeigedauer einer Folie in Millisekunden: 5 bis 600 s, sonst 15 s.
  function slideDurationMs(slide) {
    var s = slide && typeof slide.duration === 'number' ? slide.duration : 15;
    if (!(s >= 5 && s <= 600)) s = 15;
    return Math.round(s * 1000);
  }
  // Adresse einer Website-Folie für den Rahmen: nur http(s), nie der eigene Ursprung (das PDH im Rahmen wäre nicht
  // abgeschottet). Sonst ''.
  function websiteFrameUrl(url, ownOrigin) {
    if (typeof url !== 'string' || url.length > 2048 || !/^https?:\/\//i.test(url)) return '';
    var u;
    try { u = new URL(url); } catch (e) { return ''; }
    if (u.username || u.password || (u.protocol !== 'http:' && u.protocol !== 'https:')) return '';
    if (ownOrigin && u.origin === ownOrigin) return '';
    return u.href;
  }
  // Adresse einer Grafana-Folie für den Rahmen (zweite Linie hinter der Prüfung am Server): ein Pfad unter /grafana/
  // auf dem PDH, eine https-Adresse oder http nur für localhost – geprüft mit new URL, nie mit Benutzerangabe. Sonst ''.
  function grafanaFrameUrl(url, ownOrigin) {
    if (typeof url !== 'string' || url.length > 2048 || !/^(https:\/\/|\/grafana\/|http:\/\/(localhost|127\.0\.0\.1)([:\/]|$))/.test(url)) return '';
    var u;
    try { u = new URL(url, ownOrigin); } catch (e) { return ''; }
    if (u.username || u.password) return '';
    if (url.charAt(0) === '/') return u.origin === ownOrigin && u.pathname.indexOf('/grafana/') === 0 ? u.href : '';
    if (u.protocol === 'https:') return u.href;
    return u.protocol === 'http:' && (u.hostname === 'localhost' || u.hostname === '127.0.0.1') ? u.href : '';
  }
  // Erste zeigbare Folie ab Index i (reihum). Website- und Planungsfolien (plan_*) entfallen ohne Verbindung
  // (offline); -1 = keine.
  function showableIndex(slides, i, offline) {
    var n = Array.isArray(slides) ? slides.length : 0;
    if (n < 1) return -1;
    var start = typeof i === 'number' && i >= 0 && i < n ? i : 0;
    for (var k = 0; k < n; k++) {
      var j = (start + k) % n;
      if (!(offline && slides[j] && (slides[j].kind === 'website' || /^(plan_.*|tasks|projects_year|milestones)$/.test(String(slides[j].kind)) || slideHasData(slides[j])))) return j;
    }
    return -1;
  }
  // Wischgeste nach links: mindestens 60 px waagerecht, weniger als 40 px senkrecht.
  function isSwipeLeft(start, end) {
    if (!start || !end) return false;
    var dx = start.x - end.x, dy = Math.abs(start.y - end.y);
    return dx >= 60 && dy < 40;
  }

  // Schriftarten der Textfolie (Schlüssel wie slideTextFonts in slide_text_style.go): Systemschriften und mitgelieferte.
  var TEXT_FONTS = {
    system: 'system-ui, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif',
    arial: 'Arial, Helvetica, "Liberation Sans", sans-serif',
    verdana: 'Verdana, Geneva, "DejaVu Sans", sans-serif',
    serif: 'Georgia, "Times New Roman", "Liberation Serif", serif',
    mono: 'ui-monospace, Consolas, "Courier New", "Liberation Mono", monospace',
    inter: '"PDH Inter", system-ui, sans-serif',
    roboto: '"PDH Roboto", system-ui, sans-serif'
  };

  var el = function (tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  };
  var fillList = function (tile, kind, items, total) {
    var ul = el('ul', 't-list');
    items.forEach(function (it) {
      var li = el('li', it.done ? 'is-done' : null);
      li.setAttribute('data-kind', kind);
      li.setAttribute('data-id', it.id);
      li.appendChild(el('span', 'ti-title', it.title));
      li.appendChild(el('span', 'ti-st', it.statusLabel));
      li.appendChild(el('span', 'ti-meta', (it.path ? it.path + ' · ' : '') + it.age));
      ul.appendChild(li);
    });
    if (items.length) tile.appendChild(ul);
    else tile.appendChild(el('div', 't-empty', kind === 'fault' ? T('Keine offenen Störungen') : T('Keine offenen Tickets')));
    // gerade Gelöstes steht in der Liste, zählt aber nicht zu „total“
    var rest = Math.max(0, total - items.filter(function (it) { return !it.done; }).length);
    if (rest) tile.appendChild(el('div', 't-more', T('… und %d weitere').replace('%d', rest)));
  };
  var tileFor = function (kind, items, total) {
    var t = el('section', 't-tile ' + (kind === 'fault' ? 'faults' : 'tickets'));
    var h = el('h2', null, kind === 'fault' ? T('Offene Störungen') + ' ' : T('Offene Tickets') + ' ');
    h.appendChild(el('span', 'n' + (total ? ' has' : ''), String(total)));
    t.appendChild(h);
    fillList(t, kind, items, total);
    return t;
  };
  // Statistikfolie: Kennzahlen und Säulendiagramm (SVG, Beschriftungen nur über textContent).
  var SVGNS = 'http://www.w3.org/2000/svg';
  var svgEl = function (tag, attrs, text) {
    var e = document.createElementNS(SVGNS, tag);
    Object.keys(attrs || {}).forEach(function (k) { e.setAttribute(k, String(attrs[k])); });
    if (text !== undefined) e.textContent = text;
    return e;
  };
  var drawChart = function (st) {
    var labels = st.labels || [], series = st.series || [];
    // Bei Rüstzeiten (Einheit min) zeigt das Diagramm nur die Anzahl; die Minuten stehen bei den Kennzahlen.
    if (st.unit === 'min') series = series.slice(0, 1);
    var W = 1000, H = 420, L = 50, B = 50, T = 20, R = 10;
    var svg = svgEl('svg', { viewBox: '0 0 ' + W + ' ' + H, preserveAspectRatio: 'xMidYMid meet', 'class': 'g-chart', role: 'img' });
    var max = 1;
    series.forEach(function (se) { (se.values || []).forEach(function (v) { if (v > max) max = v; }); });
    max = Math.ceil(max);
    var plotH = H - T - B, plotW = W - L - R, n = labels.length || 1;
    for (var i = 0; i <= 4; i++) {
      var y = T + plotH - plotH * i / 4;
      svg.appendChild(svgEl('line', { x1: L, x2: W - R, y1: y, y2: y, 'class': 'g-grid' }));
      svg.appendChild(svgEl('text', { x: L - 8, y: y + 6, 'text-anchor': 'end', 'class': 'g-axis' }, String(Math.round(max * i / 4 * 10) / 10)));
    }
    var slot = plotW / n, bw = Math.min(60, slot / (series.length + 1));
    labels.forEach(function (lb, li) {
      var cx = L + slot * li + slot / 2;
      svg.appendChild(svgEl('text', { x: cx, y: H - 16, 'text-anchor': 'middle', 'class': 'g-axis' }, lb));
      series.forEach(function (se, si) {
        var v = (se.values || [])[li] || 0, bh = plotH * v / max;
        var x = cx - bw * series.length / 2 + bw * si;
        svg.appendChild(svgEl('rect', { x: x, y: T + plotH - bh, width: Math.max(bw - 4, 2), height: bh, 'class': 'g-bar s' + si }));
      });
    });
    return svg;
  };
  var drawStats = function (s) {
    var st = s.stats || { numbers: [], labels: [], series: [] };
    var box = el('div', 'g-stats');
    if (s.title) box.appendChild(el('h1', null, s.title));
    var nums = el('div', 'g-nums');
    (st.numbers || []).forEach(function (n) {
      var c = el('div', 'g-num');
      c.appendChild(el('b', null, n.value));
      c.appendChild(el('span', null, n.label));
      nums.appendChild(c);
    });
    box.appendChild(nums);
    var wrap = el('div', 'g-chartbox');
    wrap.appendChild(drawChart(st));
    var leg = el('div', 'g-legend');
    var legSeries = st.unit === 'min' ? (st.series || []).slice(0, 1) : (st.series || []);
    legSeries.forEach(function (se, i) { leg.appendChild(el('span', 'k s' + i, se.name)); });
    wrap.appendChild(leg);
    if (Array.isArray(st.pies) && st.pies.length) {
      // Rüstzeiten: Säulen und Kreisdiagramm nebeneinander
      var row = el('div', 'g-statrow');
      row.appendChild(wrap);
      row.appendChild(drawPieSet(st.pies));
      box.appendChild(row);
    } else {
      box.appendChild(wrap);
    }
    return box;
  };
  // Planungsfolie (Schichtplan, Abwesenheiten, Dienste, Wartung): je Tag eine Spalte mit Gruppen und Einträgen.
  // Alles über textContent; die Farbe einer Gruppe nur, wenn sie ein Hexwert ist.
  var PLAN_TITLES = { plan_shifts: 'Schichtplan', plan_absences: 'Abwesenheiten', plan_duties: 'Dienste und Bereitschaft', plan_maint: 'Wartungsplanung' };
  var drawPlan = function (s) {
    var pl = s.plan || { days: [] };
    var box = el('div', 'g-plan');
    box.appendChild(el('h1', null, (s.title || (PLAN_TITLES[s.kind] ? T(PLAN_TITLES[s.kind]) : T('Planung'))) + (pl.label ? ' – ' + pl.label : '')));
    var days = Array.isArray(pl.days) ? pl.days : [];
    var any = days.some(function (d) { return d && Array.isArray(d.groups) && d.groups.length > 0; });
    if (!any) {
      box.appendChild(el('div', 'g-plan-empty', T('Keine Einträge')));
      return box;
    }
    var grid = el('div', 'g-plan-days' + (days.length === 1 ? ' one' : ''));
    days.forEach(function (d) {
      var col = el('section', 'g-plan-day' + (d.today ? ' today' : ''));
      col.appendChild(el('h2', null, String(d.label || '')));
      var groups = Array.isArray(d.groups) ? d.groups : [];
      if (!groups.length) col.appendChild(el('div', 'g-plan-none', '–'));
      groups.forEach(function (g) {
        var gr = el('div', 'g-plan-group');
        var gh = el('h3', null, String(g.name || ''));
        if (typeof g.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(g.color)) gh.style.borderLeftColor = g.color;
        gr.appendChild(gh);
        (Array.isArray(g.items) ? g.items : []).forEach(function (it) { gr.appendChild(el('div', 'g-plan-item', String(it))); });
        if (g.more > 0) gr.appendChild(el('div', 'g-plan-item more', T('+%d weitere').replace('%d', g.more)));
        col.appendChild(gr);
      });
      grid.appendChild(col);
    });
    box.appendChild(grid);
    return box;
  };
  // Aufgabenfolie: überfällige offene Aufgaben oben, darunter je Woche und Tag. Nur textContent; die Farbe einer
  // Aufgabe nur, wenn sie ein Hexwert ist.
  var drawTasks = function (s) {
    var tk = s.tasks || {};
    var box = el('div', 'g-tk');
    box.appendChild(el('h1', null, (s.title || T('Aufgaben')) + (tk.label ? ' – ' + tk.label : '')));
    var overdue = Array.isArray(tk.overdue) ? tk.overdue : [];
    var weeks = Array.isArray(tk.weeks) ? tk.weeks : [];
    var any = overdue.length > 0 || weeks.some(function (w) { return w && Array.isArray(w.days) && w.days.length > 0; });
    if (!any) {
      box.appendChild(el('div', 'g-plan-empty', T('Keine offenen Aufgaben')));
      return box;
    }
    var item = function (it, late) {
      var row = el('div', 'g-tk-item' + (late ? ' late' : ''));
      if (typeof it.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(it.color)) row.style.borderLeftColor = it.color;
      var head = el('div', 'g-tk-title');
      if (late) head.appendChild(el('span', 'g-tk-badge', T('überfällig')));
      head.appendChild(document.createTextNode(String(it.title || '')));
      row.appendChild(head);
      var meta = [];
      if (it.plant) meta.push(String(it.plant));
      if (Array.isArray(it.assignees) && it.assignees.length) meta.push(it.assignees.map(String).join(', '));
      if (late && it.due) meta.push('fällig ' + String(it.due));
      if (it.status_label) meta.push(String(it.status_label));
      if (meta.length) row.appendChild(el('div', 'g-tk-meta', meta.join(' · ')));
      return row;
    };
    var cols = el('div', 'g-tk-cols');
    if (overdue.length) {
      var ob = el('section', 'g-tk-block late');
      ob.appendChild(el('h2', null, T('Überfällig')));
      overdue.forEach(function (it) { ob.appendChild(item(it, true)); });
      if (tk.overdue_more > 0) ob.appendChild(el('div', 'g-tk-meta', T('+%d weitere').replace('%d', tk.overdue_more)));
      cols.appendChild(ob);
    }
    weeks.forEach(function (w) {
      var wb = el('section', 'g-tk-block');
      wb.appendChild(el('h2', null, String(w.label || '')));
      (Array.isArray(w.days) ? w.days : []).forEach(function (d) {
        wb.appendChild(el('h3', d.today ? 'today' : null, String(d.label || '')));
        (Array.isArray(d.items) ? d.items : []).forEach(function (it) { wb.appendChild(item(it, false)); });
      });
      cols.appendChild(wb);
    });
    if (tk.more > 0) cols.appendChild(el('div', 'g-tk-meta', T('+%d weitere').replace('%d', tk.more)));
    box.appendChild(cols);
    return box;
  };
  // Projektfolie: Jahresband mit Monatsspalten, je Projekt ein Balken von Start bis Ende, Linie für heute. Die Seiten
  // (höchstens 14 Balken) wechseln innerhalb der Anzeigedauer der Folie; die Seite bleibt beim Neuzeichnen erhalten.
  // Alles über textContent; Zahlen werden auf 0 bis 100 begrenzt, Farben nur als Hexwert.
  // Zustand der Jahresbänder je Folie bzw. Objekt (Seite) und laufende Seitenwechsel; clearTimers() beim Neuzeichnen.
  var yearState = {};
  var timers = [];
  var clearTimers = function () { timers.forEach(function (x) { clearInterval(x); }); timers = []; };
  var pct = function (v) { v = Number(v); return isFinite(v) ? Math.max(0, Math.min(100, v)) : 0; };
  var drawYear = function (s) {
    var yr = s.year || {};
    var box = el('div', 'g-yr');
    box.appendChild(el('h1', null, (s.title || T('Projekte')) + (yr.label ? ' – ' + yr.label : '')));
    var pages = Array.isArray(yr.pages) ? yr.pages : [];
    if (!pages.length) {
      box.appendChild(el('div', 'g-plan-empty', T('Keine Projekte')));
      return box;
    }
    var ys = yearState[s.id] || (yearState[s.id] = { page: 0 });
    var body = el('div', 'g-yr-body');
    var info = el('div', 'g-yr-info');
    box.appendChild(body);
    box.appendChild(info);
    var months = Array.isArray(yr.months) ? yr.months : [];
    var paint = function () {
      body.textContent = '';
      var page = pages[ys.page % pages.length] || { bars: [] };
      var bars = Array.isArray(page.bars) ? page.bars.slice(0, 14) : [];
      body.style.gridTemplateRows = 'auto repeat(' + Math.max(bars.length, 1) + ', minmax(0, 1fr))';
      var head = el('div', 'g-yr-months');
      head.style.gridColumn = '2';
      head.style.gridRow = '1';
      months.forEach(function (m) {
        var c = el('span', 'g-yr-month', String(m.label || ''));
        c.style.left = pct(m.l) + '%';
        c.style.width = pct(m.w) + '%';
        head.appendChild(c);
      });
      body.appendChild(head);
      var plot = el('div', 'g-yr-plot');
      plot.style.gridColumn = '2';
      plot.style.gridRow = '2 / -1';
      months.forEach(function (m) {
        var ln = el('i', 'g-yr-line');
        ln.style.left = pct(m.l) + '%';
        plot.appendChild(ln);
      });
      if (typeof yr.today === 'number') {
        var td = el('i', 'g-yr-today');
        td.style.left = pct(yr.today) + '%';
        plot.appendChild(td);
      }
      body.appendChild(plot);
      bars.forEach(function (b, i) {
        var nm = el('div', 'g-yr-name');
        nm.style.gridColumn = '1';
        nm.style.gridRow = String(i + 2);
        nm.appendChild(el('b', null, String(b.name || '')));
        nm.appendChild(el('small', null, String(b.status_label || '')));
        body.appendChild(nm);
        var tr = el('div', 'g-yr-track');
        tr.style.gridColumn = '2';
        tr.style.gridRow = String(i + 2);
        var bar = el('div', 'g-yr-bar' + (b.clip_l ? ' cl' : '') + (b.clip_r ? ' cr' : ''), String(b.start || '') + ' – ' + String(b.end || ''));
        bar.style.left = pct(b.l) + '%';
        bar.style.width = pct(b.w) + '%';
        if (typeof b.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(b.color)) bar.style.background = b.color;
        tr.appendChild(bar);
        body.appendChild(tr);
      });
      info.textContent = '';
      (Array.isArray(yr.legend) ? yr.legend : []).forEach(function (l) {
        var k = el('span', 'k', String(l.label || ''));
        if (typeof l.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(l.color)) k.style.setProperty('--k', l.color);
        info.appendChild(k);
      });
      if (pages.length > 1) info.appendChild(el('span', 'pg', T('Seite %d von %d').replace('%d', (ys.page % pages.length) + 1).replace('%d', pages.length)));
    };
    paint();
    if (pages.length > 1) {
      var sec = typeof yr.page_seconds === 'number' && yr.page_seconds >= 1 ? yr.page_seconds : 5;
      timers.push(setInterval(function () { ys.page = (ys.page + 1) % pages.length; paint(); }, sec * 1000));
    }
    return box;
  };
  // Meilensteine eines Projekts: Name und Termin, keine Personen.
  var drawMilestones = function (s) {
    var m = s.ms || {};
    var box = el('div', 'g-tk');
    box.appendChild(el('h1', null, s.title || (T('Meilensteine') + (m.project ? ' – ' + m.project : ''))));
    var items = Array.isArray(m.items) ? m.items : [];
    if (!items.length) {
      box.appendChild(el('div', 'g-plan-empty', T('Keine Meilensteine')));
      return box;
    }
    var cols = el('div', 'g-tk-cols');
    var block = el('section', 'g-tk-block');
    items.forEach(function (it) {
      var row = el('div', 'g-tk-item' + (it.late ? ' late' : ''));
      var head = el('div', 'g-tk-title');
      if (it.late) head.appendChild(el('span', 'g-tk-badge', T('überfällig')));
      head.appendChild(document.createTextNode(String(it.name || '')));
      row.appendChild(head);
      row.appendChild(el('div', 'g-tk-meta', String(it.date || '') + (it.done ? ' · ' + T('erreicht') : '')));
      block.appendChild(row);
    });
    if (m.more > 0) block.appendChild(el('div', 'g-tk-meta', T('+%d weitere').replace('%d', m.more)));
    cols.appendChild(block);
    box.appendChild(cols);
    return box;
  };
  // Vorgänge-Folie: Kacheln Störungen und Tickets.
  var drawVorg = function (s) {
    var g = el('div', 'g-vorg');
    var f = s.faults || [], t = s.tickets || [];
    var hasF = f.length > 0 || (s.faults_total || 0) > 0, hasT = t.length > 0 || (s.tickets_total || 0) > 0;
    // Eine Art ohne jeden Eintrag nur zeigen, wenn auch die andere leer ist (dann beide, mit Leer-Hinweis)
    if (hasF || !hasT) g.appendChild(tileFor('fault', f, s.faults_total || 0));
    if (hasT || !hasF) g.appendChild(tileFor('ticket', t, s.tickets_total || 0));
    if (g.children.length === 1) g.className += ' one';
    return g;
  };
  // Der Inhalt einer Datenart (Vorgänge, Statistik, Planung, Aufgaben, Projektband) als Element, sonst null. Gemeinsam für ganze
  // Folien, Live-Objekte frei gestalteter Folien und die Vorschau im Designer.
  var liveBody = function (s) {
    var k = s && typeof s.kind === 'string' ? s.kind : '';
    if (k === 'vorgaenge') return drawVorg(s);
    if (/^stats_(faults|tickets|setup|downtime)$/.test(k)) return drawStats(s);
    if (/^plan_/.test(k)) return drawPlan(s);
    if (k === 'tasks') return drawTasks(s);
    if (k === 'projects_year') return drawYear(s);
    if (k === 'milestones') return drawMilestones(s);
    return null;
  };

  // Messwert-Objekt: gezeichnet von der gemeinsamen Zeichenfunktion (pdh-slide-draw.js).
  var drawValue = function (v) { return window.pdhSlideDraw && window.pdhSlideDraw.drawValue ? window.pdhSlideDraw.drawValue(v) : document.createTextNode(String((v && v.text) || '')); };

  // Frei gestaltete Folie mit Datenobjekten (Live, Messwert): wird wie eine Datenfolie regelmäßig aufgefrischt und fällt ohne Verbindung weg.
  function slideHasData(s) {
    return !!s && s.kind === 'dokument' && ((s.lives && Object.keys(s.lives).length > 0) || (s.values && Object.keys(s.values).length > 0));
  }

  // Den Player auf der Bühne (stage) starten und gleich die erste Folienliste laden.
  function mount(stage, opts) {
    opts = opts || {};
    var interactive = opts.interactive !== false;
    var pdhName = (stage && stage.dataset.name) || 'PDH';
    var reloadTimer = null; // Website-Folie: regelmäßiges Neuladen des Rahmens
    var slides = [], version = '', cur = -1, slideTimer = null, refreshTimer = null, stopped = false;
    var loadFails = 0; // Abfragen der Folienliste ohne Antwort in Folge
    // Meilensteinfolie: erst nach frischem Laden zeigen (eine zurückgenommene Freigabe gilt sofort).
    var loadSeq = 0, applied = 0, pending = null; // {id, seq}: Folie wartet auf die Antwort der Abfrage ab seq

    // Frei gestaltete Folie (Art dokument): Objekte in Prozent der Folie, Schrift in Prozent der Breite (cqw).
    var drawDoc = function (s) {
      var d = s.doc || {};
      var box = el('div', 'g-doc');
      var ratio = typeof d.ratio === 'number' && d.ratio > 0.5 && d.ratio < 4 ? d.ratio : 16 / 9;
      box.style.aspectRatio = String(ratio);
      if (window.pdhSlideDraw && typeof window.pdhSlideDraw.draw === 'function') {
        // Gemeinsame Zeichenfunktion des Designers (Text, Bilder, Formen, Uhr): Vorschau und Wiedergabe sind dieselbe.
        var base = typeof s.asset_base === 'string' && /^\/[^\/]/.test(s.asset_base) ? s.asset_base : '';
        var lives = s.lives && typeof s.lives === 'object' ? s.lives : {}, values = s.values && typeof s.values === 'object' ? s.values : {};
        box.appendChild(window.pdhSlideDraw.draw(d, {
          assetURL: function (id) { return base + id; },
          // Datenobjekte: nur, was der Server für diesen Betrachter geliefert hat (fehlt es, bleibt das Feld leer)
          renderLive: function (host, o) {
            var data = Object.prototype.hasOwnProperty.call(lives, o.id) ? lives[o.id] : null;
            var body = data ? liveBody(data) : null;
            if (!body) return false;
            body.querySelectorAll('[data-kind]').forEach(function (x) { x.removeAttribute('data-kind'); x.removeAttribute('data-id'); }); // nur im Objekt: keine Vorgangsansicht
            host.appendChild(body);
            return true;
          },
          renderValue: function (host, o) {
            var v = Object.prototype.hasOwnProperty.call(values, o.id) ? values[o.id] : null;
            if (!v) return false;
            host.appendChild(drawValue(v));
            return true;
          }
        }));
        return box;
      }
      var pct =function (v) { return (typeof v === 'number' && isFinite(v) ? Math.max(0, Math.min(100, v)) : 0) + '%'; };
      (Array.isArray(d.objects) ? d.objects : []).forEach(function (o) {
        if (!o || typeof o !== 'object') return;
        var t = o.type === 'text' ? 'text' : o.type === 'line' ? 'line' : o.type === 'box' ? 'box' : '';
        if (!t) return; // Bilder aus Dokumenten folgen später
        var n = el('div', 'g-do g-do-' + t, t === 'text' ? String(o.text || '') : null);
        n.style.left = pct(o.x); n.style.top = pct(o.y); n.style.width = pct(o.w);
        if (t !== 'line') n.style.height = pct(o.h);
        if (t === 'text') {
          n.style.fontSize = (typeof o.size === 'number' && o.size > 0 && o.size < 60 ? o.size : 4) + 'cqw';
          if (o.bold) n.style.fontWeight = '700';
          if (o.italic) n.style.fontStyle = 'italic';
          n.style.textAlign = o.align === 'center' ? 'center' : o.align === 'right' ? 'right' : 'left';
        }
        box.appendChild(n);
      });
      return box;
    };
    // Eine Folie anzeigen (nur textContent, nie HTML aus den Daten).
    var draw = function (s) {
      if (reloadTimer) { clearInterval(reloadTimer); reloadTimer = null; }
      clearTimers();
      stage.textContent = ''; // entfernt auch einen Website-Rahmen: er lädt nur, solange seine Folie läuft
      stage.style.background = ''; // Aussehen der Textfolie zurücknehmen (Rückfall: Farben der Seite)
      if (s && pending && s.id === pending.id && s.kind === 'milestones') s = { kind: 'text', title: pdhName };
      if (!s) {
        var e = el('div', 'g-empty', T('Keine Folien eingerichtet'));
        e.appendChild(el('small', null, pdhName));
        stage.appendChild(e);
        return;
      }
      if (s.kind === 'image') {
        if (s.image_url) { var img = el('img', 'g-img'); img.alt = ''; img.src = s.image_url; stage.appendChild(img); }
        if (s.title) stage.appendChild(el('div', 'g-cap', s.title));
      } else if (s.kind === 'grafana') {
        var gu = grafanaFrameUrl(s.url, location.origin);
        if (gu) {
          var fr = el('iframe', 'g-frame');
          fr.title = s.title || T('Dashboard');
          fr.setAttribute('referrerpolicy', 'no-referrer');
          fr.src = gu;
          stage.appendChild(fr);
        }
        if (s.title) stage.appendChild(el('div', 'g-cap', s.title));
      } else if (s.kind === 'website') {
        var wu = websiteFrameUrl(s.url, location.origin);
        if (wu) {
          var wf = el('iframe', 'g-frame g-web');
          wf.title = s.title || T('Website');
          wf.setAttribute('sandbox', 'allow-scripts allow-same-origin');
          wf.setAttribute('referrerpolicy', 'no-referrer');
          wf.setAttribute('allow', '');
          wf.src = wu;
          stage.appendChild(wf);
          stage.appendChild(el('div', 'g-shield')); // fängt Berührungen: die Website ist nicht bedienbar, Tippen blättert weiter
          if (typeof s.reload === 'number' && s.reload > 0) reloadTimer = setInterval(function () { wf.src = wu; }, s.reload * 60000);
        }
        if (s.title) stage.appendChild(el('div', 'g-cap', s.title));
      } else if (s.kind === 'stats_faults' || s.kind === 'stats_tickets' || s.kind === 'stats_setup' || s.kind === 'stats_downtime') {
        stage.appendChild(drawStats(s));
      } else if (typeof s.kind === 'string' && /^plan_/.test(s.kind)) {
        stage.appendChild(drawPlan(s));
      } else if (s.kind === 'tasks') {
        stage.appendChild(drawTasks(s));
      } else if (s.kind === 'projects_year') {
        stage.appendChild(drawYear(s));
      } else if (s.kind === 'milestones') {
        stage.appendChild(drawMilestones(s));
      } else if (s.kind === 'dokument') {
        stage.appendChild(drawDoc(s));
      } else if (s.kind === 'vorgaenge') {
        stage.appendChild(drawVorg(s));
      } else {
        var box = el('div', 'g-text');
        // Aussehen der Textfolie: Farben nur als #rrggbb, Schrift nur aus der festen Liste (nie freies CSS).
        // Ohne Angaben (z. B. Leerlauf-Bildschirm) bleiben die Farben der Seite.
        if (typeof s.bg === 'string' && /^#[0-9a-fA-F]{6}$/.test(s.bg)) stage.style.background = s.bg;
        if (typeof s.fg === 'string' && /^#[0-9a-fA-F]{6}$/.test(s.fg)) box.style.color = s.fg;
        if (typeof s.font === 'string' && Object.prototype.hasOwnProperty.call(TEXT_FONTS, s.font)) box.style.fontFamily = TEXT_FONTS[s.font];
        if (s.title) box.appendChild(el('h1', null, s.title));
        if (s.body) box.appendChild(el('p', null, s.body));
        stage.appendChild(box);
      }
    };
    // Keine Verbindung zu PDH (oder zum Netz): Website-Folien werden übersprungen statt als Fehler gezeigt.
    var isOffline = function () { return navigator.onLine === false || loadFails > 0 || !!(opts.isOffline && opts.isOffline()); };
    var skipWebsiteIfOffline = function () {
      if (cur >= 0 && slides[cur] && (slides[cur].kind === 'website' || /^(plan_.*|tasks|projects_year|milestones)$/.test(String(slides[cur].kind)) || slideHasData(slides[cur])) && isOffline()) show(nextSlideIndex(slides, cur));
    };
    var show = function (i) {
      if (stopped) return;
      if (slideTimer) { clearTimeout(slideTimer); slideTimer = null; }
      if (slides.length) {
        var ok = showableIndex(slides, i, isOffline());
        if (ok < 0) { // nur Website-Folien und keine Verbindung: ruhiger Bildschirm, später erneut versuchen
          cur = -1;
          draw({ kind: 'text', title: pdhName });
          slideTimer = setTimeout(function () { show(0); }, 10000);
          return;
        }
        i = ok;
      }
      cur = slides.length ? i : -1;
      yearState = {}; // Projektfolie beginnt beim Erscheinen mit der ersten Seite
      pending = cur >= 0 && slides[cur].kind === 'milestones' && opts.url ? { id: slides[cur].id, seq: loadSeq + 1 } : null;
      draw(slides.length ? slides[cur] : null);
      if (slides.length) {
        slideTimer = setTimeout(function () { show(nextSlideIndex(slides, cur)); }, slideDurationMs(slides[cur]));
        if (slides[cur].kind === 'vorgaenge' || /^(stats_|plan_)/.test(slides[cur].kind) || slides[cur].kind === 'tasks' || slides[cur].kind === 'projects_year' || slides[cur].kind === 'milestones' || slideHasData(slides[cur])) load(true); // Liste beim Erscheinen neu holen
      }
    };

    // Das frische Laden schlug fehl: die wartende Folie überspringen (ist sie die einzige, ruhiger Bildschirm).
    var skipPending = function (seq) {
      if (stopped || !pending || seq < pending.seq) return;
      var p = pending;
      pending = null;
      if (cur < 0 || !slides[cur] || slides[cur].id !== p.id) return;
      var next = nextSlideIndex(slides, cur);
      if (next !== cur && slides[next].kind !== 'milestones') { show(next); return; }
      draw({ kind: 'text', title: pdhName });
      if (slideTimer) clearTimeout(slideTimer);
      slideTimer = setTimeout(function () { show(next); }, 10000);
    };

    // Folienliste laden. keep: die laufende Folie bleibt stehen (Timer unberührt), nur ihr Inhalt wird erneuert.
    var load = function (keep) {
      if (stopped || !opts.url) return;
      var seq = ++loadSeq;
      fetch(opts.url, { cache: 'no-store', credentials: 'same-origin' })
        .then(function (r) {
          if (stopped) return null;
          loadFails = 0; // PDH hat geantwortet
          if (opts.onOffline) opts.onOffline(false);
          if (opts.onStatus) opts.onStatus('');
          if (opts.onResponse) { // der Host entscheidet; der Player lädt nie selbst neu
            if (opts.onResponse(r) === true || r.redirected) return null;
          } else if (r.status === 403 || r.redirected) { // Kein globales Terminal mehr (403) oder Sitzung weg: Seite neu laden, sie wird zum normalen Terminal
            location.reload();
            return null;
          }
          if (!r.ok) return null; // vorübergehender Fehler: alter Stand bleibt
          return r.json();
        })
        .then(function (d) {
          if (stopped) return;
          if (seq < applied) return; // eine neuere Antwort gilt schon: sonst käme eine entzogene Freigabe zurück
          if (!d || !Array.isArray(d.slides)) { skipPending(seq); return; }
          // Die Seite trägt ihre frame-src-Regel im Kopf; kommt für die Folien eine andere, neu laden.
          if (typeof d.frame_csp === 'string' && stage && stage.dataset.frameCsp && d.frame_csp !== stage.dataset.frameCsp) {
            if (opts.onReload) opts.onReload('csp'); else location.reload();
            return;
          }
          applied = seq;
          if (pending && seq >= pending.seq) pending = null;
          var same = d.version === version;
          var curId = cur >= 0 && slides[cur] ? slides[cur].id : null;
          slides = d.slides; version = d.version;
          if (!same || cur < 0 || !keep) {
            var idx = -1;
            if (keep && curId) for (var k = 0; k < slides.length; k++) if (slides[k].id === curId) { idx = k; break; }
            if (keep && idx >= 0) { cur = idx; draw(slides[cur]); } // gleiche Folie weiter, nur neu zeichnen
            else show(0);
          } else if (cur >= 0 && slides[cur] && (/^(stats|plan)_/.test(slides[cur].kind) || slides[cur].kind === 'tasks' || slides[cur].kind === 'projects_year' || slides[cur].kind === 'milestones' || slideHasData(slides[cur]))) {
            draw(slides[cur]); // Zahlen der laufenden Statistik-, Planungs-, Aufgaben- bzw. Projektfolie erneuern; die Reihenfolge bleibt
          }
          if (opts.onData) opts.onData(d);
        })
        .catch(function () { // offline: alter Stand bleibt, der Host entscheidet nach mehreren Fehlern in Folge (onOffline)
          if (stopped) return;
          loadFails = loadFails > 0 ? loadFails + 1 : 1;
          if (opts.onOffline) opts.onOffline(true);
          if (opts.onStatus) opts.onStatus(T('Keine Verbindung zu PDH'));
          skipPending(seq);
          skipWebsiteIfOffline();
        });
    };

    // Eingabe: Tippen auf freie Fläche oder Wischen nach links blättert weiter, ein Vorgang meldet sich über onTap.
    // Ohne interactive meldet jede Berührung die angetippte Zeile (oder null), blättern tut nichts.
    var down = null;
    var onDown = function (ev) { down = { x: ev.clientX, y: ev.clientY }; };
    var onCancel = function () { down = null; };
    var onUp = function (ev) {
      var hit = ev.target && ev.target.closest ? ev.target.closest('[data-kind][data-id]') : null;
      var item = hit ? { kind: hit.getAttribute('data-kind'), id: hit.getAttribute('data-id') } : null;
      if (!interactive) {
        if (opts.onTap) opts.onTap(item);
        return;
      }
      var st = down; down = null;
      if (!st || !slides.length) return;
      var end = { x: ev.clientX, y: ev.clientY };
      if (isSwipeLeft(st, end)) { show(nextSlideIndex(slides, cur)); return; }
      if (Math.abs(end.x - st.x) > 20 || Math.abs(end.y - st.y) > 20) return; // Ziehen ohne Wischen: nichts
      if (item) {
        if (opts.onTap) opts.onTap(item);
        return;
      }
      show(nextSlideIndex(slides, cur));
    };
    stage.addEventListener('pointerdown', onDown);
    stage.addEventListener('pointercancel', onCancel);
    stage.addEventListener('pointerup', onUp);
    window.addEventListener('offline', skipWebsiteIfOffline);
    refreshTimer = setInterval(function () { load(true); }, 60000); // Vorgänge und Version auch ohne Ereignis aktuell halten
    load(false);

    return {
      load: load,
      next: function () { show(nextSlideIndex(slides, cur)); },
      skipIfOffline: skipWebsiteIfOffline,
      stop: function () {
        stopped = true;
        if (slideTimer) { clearTimeout(slideTimer); slideTimer = null; }
        if (reloadTimer) { clearInterval(reloadTimer); reloadTimer = null; }
        clearTimers();
        if (refreshTimer) { clearInterval(refreshTimer); refreshTimer = null; }
        stage.removeEventListener('pointerdown', onDown);
        stage.removeEventListener('pointercancel', onCancel);
        stage.removeEventListener('pointerup', onUp);
        window.removeEventListener('offline', skipWebsiteIfOffline);
      }
    };
  }

  window.pdhSlides = { mount: mount, drawLive: liveBody, drawValue: drawValue, clearTimers: clearTimers };
})();

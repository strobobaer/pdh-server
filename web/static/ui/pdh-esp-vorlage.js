// Assistent „Messgerät aus Vorlage“: Platinen je nach Anschluss sperren, bedingte Angaben, Einheit der Grenzen, Einkaufsliste
// drucken. Der Server prüft alles noch einmal; ohne Skript geht der Assistent auch.
// Eigene Vorlage: Freigegeben wird der gespeicherte Entwurf. Solange im Formular etwas anderes steht, bleibt „Freigeben“ gesperrt.
(() => {
  const draft = document.querySelector('[data-espo-draft]'), release = document.querySelector('[data-espo-release]');
  if (!draft || !release) return;
  const note = document.getElementById('espo-dirty'), button = release.querySelector('[type="submit"]');
  const changed = (el) => {
    if (!el.name || el.type === 'hidden') return false;
    if (el.type === 'checkbox' || el.type === 'radio') return el.checked !== el.defaultChecked;
    if (el.tagName === 'SELECT') {
      const o = [...el.options], first = o.findIndex((x) => x.defaultSelected);
      return el.selectedIndex !== Math.max(first, 0);
    }
    return el.value !== el.defaultValue;
  };
  const sync = () => {
    const dirty = [...draft.elements].some(changed);
    note.hidden = !dirty;
    button.disabled = dirty;
    return dirty;
  };
  for (const ev of ['input', 'change']) draft.addEventListener(ev, sync);
  draft.addEventListener('reset', () => setTimeout(sync));
  // Bildschirmschoner: bei ungespeicherten Eingaben sperren statt abmelden.
  (window.pdhDirtyChecks = window.pdhDirtyChecks || []).push(() => [...draft.elements].some(changed));
  release.addEventListener('submit', (e) => {
    if (!sync()) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    note.scrollIntoView({ block: 'center' });
  }, true);
  window.addEventListener('pageshow', sync); // „Zurück“ im Browser stellt alte Eingaben wieder her
  sync();
})();
(() => {
  const root = document.querySelector('.espt-form');
  if (!root) return;
  const net = root.querySelector('[data-espt-net]'), boards = root.querySelector('[data-espt-boards]');
  let chosen = false; // Platine von Hand gewählt: Vorschlag nicht mehr überschreiben
  const syncBoards = () => {
    const wired = net.value === 'wired', key = wired ? 'whyWired' : 'whyWlan';
    root.querySelector('[data-espt-seg]').hidden = !wired;
    for (const l of boards.querySelectorAll('label')) {
      const why = l.dataset[key], input = l.querySelector('input');
      l.classList.toggle('is-off', !!why);
      l.querySelector('[data-espt-why]').textContent = why;
      input.disabled = !!why;
    }
    const cur = boards.querySelector('input:checked');
    if (!chosen || !cur || cur.disabled) {
      const s = boards.querySelector('input[value="' + (wired ? boards.dataset.suggestWired : boards.dataset.suggestWlan) + '"]');
      const next = s && !s.disabled ? s : boards.querySelector('input:not(:disabled)');
      if (next) next.checked = true;
    }
  };
  if (net && boards) {
    chosen = !!root.querySelector('[name="name"]').value; // zurück aus einem späteren Schritt: Wahl behalten
    boards.addEventListener('change', () => { chosen = true; });
    net.addEventListener('change', syncBoards);
    syncBoards();
  }
  const only = [...root.querySelectorAll('[data-espt-only]')];
  const syncOnly = () => only.forEach(el => {
    const src = root.querySelector('[name="a_' + el.dataset.esptOnly + '"]');
    el.hidden = !!src && src.value !== el.dataset.esptVal;
  });
  if (only.length) { root.addEventListener('change', syncOnly); syncOnly(); }
  // Einheit der Grenzen folgt der gewählten Einheit des Messwerts
  const box = root.querySelector('[data-espt-unit-from]'), unit = box && root.querySelector('[name="a_' + box.dataset.esptUnitFrom + '"]');
  if (unit) {
    const syncUnit = () => box.querySelectorAll('[data-espt-unit]').forEach(el => { el.textContent = unit.value; });
    unit.addEventListener('change', syncUnit);
    syncUnit();
  }
  const print = root.querySelector('[data-espt-print]');
  if (print) {
    print.addEventListener('click', () => window.pdhPrint.page('espt-print'));
  }
})();

package web

import (
	"os/exec"
	"testing"
)

// Anlage: Der Wechsel der Pflicht ersetzt, was die vorige gefüllt hat, und lässt von Hand Eingegebenes stehen.
func TestLegalDutyPickScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node nicht gefunden")
	}
	js := `
const on = {};
globalThis.window = {};
globalThis.document = {readyState: 'complete', querySelectorAll: () => [], addEventListener: (k, f) => (on[k] = on[k] || []).push(f)};
require('../../web/static/ui/pdh-legal.js');
function make(neu, values) {
  const fields = {}, form = {};
  const opt = (value, kind, a) => ({value, hidden: false, disabled: false, getAttribute: k => (k === 'data-kind' ? kind : a[k.slice(5)]) ?? null});
  const options = [opt('', null, {}),
    opt('a', 'inspection', {title: 'A', basis: '§ A', inspector: 'Prüfer A', months: '6'}),
    opt('b', 'inspection', {title: 'B', basis: '§ B', inspector: '', months: ''}),
    opt('c', 'replacement', {title: 'C', basis: '§ C', inspector: '', months: '72'})];
  for (const k of ['title', 'basis', 'inspector', 'interval_months', 'kind']) {
    fields[k] = {name: k, value: values[k] || '', defaultValue: values[k] || '', dataset: {}, required: false, closest: () => form, matches: s => s.includes('"' + k + '"')};
  }
  const sel = {name: 'legal_duty_id', value: '', options, dataset: {}, closest: () => form, matches: s => s.includes('data-lg-duty'), hasAttribute: () => neu,
    get selectedOptions() { return options.filter(o => o.value === sel.value); }};
  form.querySelector = s => s.includes('data-lg-duty') ? sel : fields[(s.match(/name="(\w+)"/) || [])[1]] || null;
  form.querySelectorAll = () => [];
  const fire = (k, target) => (on[k] || []).forEach(f => f({target}));
  return {
    pick: v => { sel.value = v; fire('change', sel); },
    kind: v => { fields.kind.value = v; fire('change', fields.kind); },
    type: (k, v) => { fields[k].value = v; fire('input', fields[k]); fire('change', fields[k]); },
    show: () => ['title', 'basis', 'inspector', 'interval_months'].map(k => fields[k].value).join('|'),
    sel, options,
  };
}

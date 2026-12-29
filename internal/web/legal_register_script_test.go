package web

import (
	"os/exec"
	"strings"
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
    opt('a', 'inspection', {title: 'A', basis: '§ A', inspector: 'Prüfer A', months: '6', 'month-end': '1'}),
    opt('b', 'inspection', {title: 'B', basis: '§ B', inspector: '', months: ''}),
    opt('c', 'replacement', {title: 'C', basis: '§ C', inspector: '', months: '72'})];
  for (const k of ['title', 'basis', 'inspector', 'interval_months', 'kind']) {
    fields[k] = {name: k, value: values[k] || '', defaultValue: values[k] || '', dataset: {}, required: false, closest: () => form, matches: s => s.includes('"' + k + '"')};
  }
  fields.month_end = {name: 'month_end', type: 'checkbox', value: '1', checked: false, defaultChecked: false, dataset: {}, closest: () => form, matches: () => false};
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
    sel, options, end: fields.month_end,
    tick: v => { fields.month_end.checked = v; fire('input', fields.month_end); fire('change', fields.month_end); },
  };
}
const out = [];
let f = make(true, {interval_months: '12', kind: 'inspection'});
f.pick('a'); out.push(f.show());
f.pick('b'); out.push(f.show());
f.pick('a'); f.type('title', 'Eigener'); f.type('interval_months', '9'); f.pick('b'); out.push(f.show());
f = make(true, {interval_months: '12', kind: 'inspection'});
f.pick('a'); f.pick(''); out.push(f.show());
f = make(false, {interval_months: '24', title: 'Alt', kind: 'inspection'});
f.pick('a'); out.push(f.show());
f.pick('b'); out.push(f.show());
f = make(true, {interval_months: '12', kind: 'inspection'});
f.pick('a'); out.push('c ' + f.options[3].disabled);
f.kind('replacement'); out.push(f.show() + ' ' + (f.sel.value || 'keine') + ' a ' + f.options[1].disabled + ' c ' + f.options[3].disabled);
f = make(true, {kind: 'inspection'});
const ends = [];
f.pick('a'); ends.push(f.end.checked); f.pick('b'); ends.push(f.end.checked); f.pick('a'); f.pick(''); ends.push(f.end.checked);
f.pick('a'); f.tick(false); f.pick('b'); f.pick('a'); ends.push(f.end.checked);
f = make(false, {kind: 'inspection'}); f.pick('a'); ends.push(f.end.checked);
out.push('Monatsende ' + ends.join(' '));
console.log(out.join('\n'));`
	got, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	want := `A|§ A|Prüfer A|6
B|§ B||
Eigener|§ B||9
|||12
Alt|§ A|Prüfer A|24
Alt|§ B||24
c true
|||12 keine a true c false
Monatsende true false false false false`
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("Auswahl:\n%s\nerwartet:\n%s", got, want)
	}
}

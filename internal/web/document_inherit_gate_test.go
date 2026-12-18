package web

import "testing"

// Die neuen Wege der Vererbung (D3) haben Rechte-Regeln; ohne Recht kommt keine Anfrage durch.
func TestDocumentInheritGateRules(t *testing.T) {
	id := "01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b"
	want := map[string]struct{ perm, ref string }{
		"/documents/" + id + "/derive":                       {permFormsCreate, ""},
		"/documents/" + id + "/publish":                      {permFormsAdmin, gateEverywhere},
		"/documents/" + id + "/exceptions/" + id + "/decide": {permFormsAdmin, gateEverywhere},
		"/documents/" + id + "/exceptions/" + id + "/revoke": {permFormsAdmin, gateEverywhere},
		"/documents/" + id + "/default":                      {permFormsCreate, ""},
		"/documents/" + id + "/base-check":                   {permFormsCreate, docRef},
		"/documents/" + id + "/exceptions":                   {permFormsCreate, docRef},
	}
	for path, w := range want {
		_, perm, ref, _, hit := matchGate("POST", path)
		if !hit || perm != w.perm || ref != w.ref {
			t.Errorf("%s: Treffer %v Recht %q Bezug %q, erwartet %q/%q", path, hit, perm, ref, w.perm, w.ref)
		}
	}
}
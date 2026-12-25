//go:build integration

// Neu angelegter Prüfplan bleibt im neuen Rahmen im Bearbeiten (stay_edit.go).
package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestLabPlanCreateStaysInEdit(t *testing.T) {
	e := newLabEnv(t)
	plant := e.infra("LST", e.dA, "")
	fresh := e.person("lstn", "lab.view", "lab.edit")
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, fresh)
	classic := e.person("lstc", "lab.view", "lab.edit")
	e.warm()
	e.inRepoRoot()
	for _, c := range []struct {
		uid  string
		stay bool
	}{{fresh, true}, {classic, false}} {
		form := url.Values{"name": {"Plan bleibt " + c.uid}, "infrastructure_id": {plant}, "f_name": {"Maß"}, "f_key": {"m"}, "f_kind": {"measure"}}
		loc := e.serve("/lab/plans", e.h.LabPlanSaveWeb, e.req("POST", "/lab/plans", c.uid, form)).Header().Get("Location")
		if strings.Contains(loc, "fehler=") || strings.Contains(loc, "edit=1") != c.stay {
			t.Errorf("neuer Rahmen %v: %s", c.stay, loc)
		}
	}
}

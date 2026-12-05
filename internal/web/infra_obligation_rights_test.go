package web

import (
	"errors"
	"testing"
)

// hasFrom: Rechte-Abfrage wie im Betrieb – infrastructure.admin schließt alle
// infrastructure.*-Rechte ein.
func hasFrom(perms ...string) func(string) bool {
	set := map[string]bool{}
	for _, p := range perms {
		set[p] = true
	}
	return func(p string) bool {
		return set[p] || (set["infrastructure.admin"] && len(p) > 15 && p[:15] == "infrastructure.")
	}
}

func TestObligationRightsMatrix(t *testing.T) {
	all := obligationRights{View: true, Edit: true, Release: true, Delete: true}
	tests := []struct {
		name    string
		perms   []string
		deptErr error
		kind    string
		want    obligationRights
	}{
		{"nur obligations, Cybersecurity", []string{"infrastructure.obligations"}, nil, "cybersecurity", obligationRights{}},
		{"nur edit, Cybersecurity", []string{"infrastructure.edit"}, nil, "cybersecurity", obligationRights{}},
		{"cyber, Cybersecurity", []string{"infrastructure.cyber"}, nil, "cybersecurity", obligationRights{View: true, Edit: true}},
		{"cyber, Prüfpflicht", []string{"infrastructure.cyber"}, nil, "inspection", obligationRights{View: true}},
		{"obligations, Prüfpflicht", []string{"infrastructure.obligations"}, nil, "inspection", obligationRights{View: true, Edit: true}},
		{"obligations, Pflichtenheft", []string{"infrastructure.obligations"}, nil, "specification", obligationRights{View: true, Edit: true}},
		{"edit, Pflichtenheft", []string{"infrastructure.edit"}, nil, "specification", obligationRights{View: true, Edit: true, Release: true}},
		{"edit+cyber, Cybersecurity", []string{"infrastructure.edit", "infrastructure.cyber"}, nil, "cybersecurity", obligationRights{View: true, Edit: true, Release: true}},
		{"admin, Prüfpflicht", []string{"infrastructure.admin"}, nil, "inspection", all},
		{"admin, Cybersecurity", []string{"infrastructure.admin"}, nil, "cybersecurity", all},
		{"admin, Pflichtenheft", []string{"infrastructure.admin"}, nil, "specification", all},
		{"keine Rechte", nil, nil, "inspection", obligationRights{View: true}},
		{"Abteilungsfehler, admin", []string{"infrastructure.admin"}, errors.New("db"), "inspection", obligationRights{}},
		{"Abteilungsfehler, Cybersecurity", []string{"infrastructure.cyber"}, errors.New("db"), "cybersecurity", obligationRights{}},
	}
	for _, tc := range tests {
		if got := obligationRightsFrom(hasFrom(tc.perms...), tc.deptErr, tc.kind); got != tc.want {
			t.Errorf("%s: erwartet %+v, bekam %+v", tc.name, tc.want, got)
		}
	}
}

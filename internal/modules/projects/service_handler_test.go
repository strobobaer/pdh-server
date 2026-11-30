package projects

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeInfraID(t *testing.T) {
	empty, blank, v := "", "  ", " abc "
	if NormalizeInfraID(nil) != nil || NormalizeInfraID(&empty) != nil || NormalizeInfraID(&blank) != nil {
		t.Error("leere Anlage muss nil (keine Anlage) sein")
	}
	if got := NormalizeInfraID(&v); got == nil || *got != "abc" {
		t.Errorf("Anlage = %v", got)
	}
}

// Anlegen mit einer Anlage ohne Recht für deren Abteilung: 403, bevor gespeichert wird.
func TestCreateDeniesForeignAsset(t *testing.T) {
	var asked string
	h := &Handler{svc: NewService(NewRepository(nil)), AssetAllowed: func(_ *http.Request, id string) bool {
		asked = id
		return false
	}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"P","infrastructure_id":" 0190a000-0000-7000-8000-0000000000aa "}`))
	rec := httptest.NewRecorder()
	h.Create(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Status %d, erwartet 403", rec.Code)
	}
	if asked != "0190a000-0000-7000-8000-0000000000aa" {
		t.Errorf("geprüfte Anlage %q", asked)
	}
}

// Fehlt „infrastructure_id“, bleibt die Anlage; null oder "" heißt entfernen.
func TestDecodeUpdateInputInfraPresence(t *testing.T) {
	cases := []struct {
		body    string
		set     bool
		wantNil bool
	}{
		{`{"name":"P"}`, false, true},
		{`{"name":"P","infrastructure_id":null}`, true, true},
		{`{"name":"P","infrastructure_id":"  "}`, true, true},
		{`{"name":"P","infrastructure_id":" abc "}`, true, false},
	}
	for _, c := range cases {
		in, err := DecodeUpdateInput(strings.NewReader(c.body))
		if err != nil {
			t.Fatalf("%s: %v", c.body, err)
		}
		if in.InfrastructureSet != c.set || (in.InfrastructureID == nil) != c.wantNil {
			t.Errorf("%s: gesetzt=%v anlage=%v", c.body, in.InfrastructureSet, in.InfrastructureID)
		}
		if !c.wantNil && *in.InfrastructureID != "abc" {
			t.Errorf("%s: Anlage %q", c.body, *in.InfrastructureID)
		}
	}
	if _, err := DecodeUpdateInput(strings.NewReader(`{kaputt`)); err == nil {
		t.Error("ungültige Eingabe ohne Fehler")
	}
}

package main

import "testing"

func TestMaterialAllowed(t *testing.T) {
	t.Setenv("PDH_LAST_PRODUCTION", "192.0.2.202")
	if err := materialAllowed(true); err == nil {
		t.Error("-material mit PDH_LAST_PRODUCTION hätte abgelehnt werden müssen")
	}
	if err := materialAllowed(false); err != nil {
		t.Errorf("ohne -material kein Fehler erwartet: %v", err)
	}
	if purgeMaterialAllowed() {
		t.Error("Lagerbuchungen dürfen mit PDH_LAST_PRODUCTION nie aufgeräumt werden")
	}
	t.Setenv("PDH_LAST_PRODUCTION", "")
	if err := materialAllowed(true); err != nil {
		t.Errorf("im Labor erlaubt: %v", err)
	}
	if !purgeMaterialAllowed() {
		t.Error("im Labor darf aufgeräumt werden")
	}
}

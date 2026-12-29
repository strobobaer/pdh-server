package infrastructure

import (
	"testing"

	"pdh"
)

func TestValidInfraTypeCoversEnum(t *testing.T) {
	vals, err := EnumValuesFromMigrations(pdh.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if len(vals) != 13 {
		t.Fatalf("erwartet 13 Enum-Werte, gefunden %d: %v", len(vals), vals)
	}
	for _, v := range vals {
		if !validInfraType(InfraType(v)) {
			t.Errorf("%s fehlt in validInfraType", v)
		}
	}
	if validInfraType("halle") {
		t.Error("unbekannter Typ gilt als gültig")
	}
}
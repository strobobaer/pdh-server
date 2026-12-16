package infrastructure

import "testing"

func TestValidInfraTypeCoversEnum(t *testing.T) {
	vals, err := EnumValuesFromMigrations("../../../migrations")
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
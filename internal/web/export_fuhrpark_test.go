package web

import (
	"slices"
	"testing"

	"pdh/internal/modules/energie"
)

func TestFleetConfig(t *testing.T) {
	c, err := fleetConfig("x", map[string]string{}, nil)
	if err != nil || c.Prefix != "fuhrpark" || c.RetentionDays != 90 || c.ConnectionID != "x" || !c.CSV.Header || !c.CSV.DecimalComma {
		t.Errorf("Vorgaben: %+v %v", c, err)
	}
	if _, ok := c.Target.(energie.PickupTarget); !ok {
		t.Errorf("Ablage: %T", c.Target)
	}
	for name, cfg := range map[string]map[string]string{
		"Aufbewahrung 31": {"retention_days": "31"},
		"Präfix":          {"file_prefix": "../x"},
		"Abteilung":       {"filter_department_id": "x"},
		"Ablage":          {"target": "cloud"},
		"SFTP ohne Host":  {"target": "sftp"},
	} {
		if _, err := fleetConfig("", cfg, nil); err == nil {
			t.Errorf("%s: nicht abgewiesen", name)
		}
	}
}

func TestFleetInRegistries(t *testing.T) {
	if !slices.Contains(exportKindOptions, KindOption{fleetKind, "Fuhrpark-CSV (Energiedaten)"}) || !exportableKind(fleetKind) || exportKindLabel(fleetKind) == fleetKind {
		t.Error("Art fuhrpark ist nicht überall eingetragen")
	}
	if slices.Contains(setupExportKinds(), fleetKind) {
		t.Error("über den KI-Zugang vorzuschlagen, obwohl die Abteilung ein Mensch wählt")
	}
	if tools := connectionTools("export", fleetKind, "X", nil); len(tools) != 2 || tools[0].Label != "Dateien & Protokoll" {
		t.Errorf("Werkzeuge: %+v", tools)
	}
}

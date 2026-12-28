package web

import (
	"path/filepath"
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

func absDir(t *testing.T, dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestFleetTargetKey(t *testing.T) {
	ftp := energie.FTPTarget{Host: "Server", User: "pdh", Folder: "/ein/"}
	for name, c := range map[string]struct {
		a, b energie.Target
		same bool
	}{
		"FTP und SFTP":               {ftp, energie.SFTPTarget{Host: "server", User: "x", Folder: "/ein"}, true},
		"anderer Ordner":             {ftp, energie.FTPTarget{Host: "server", User: "pdh", Folder: "/zwei"}, false},
		"ohne Ordner, ein Benutzer":  {energie.FTPTarget{Host: "s", User: "a"}, energie.FTPTarget{Host: "s", User: "a", Folder: "."}, true},
		"ohne Ordner, zwei":          {energie.FTPTarget{Host: "s", User: "a"}, energie.FTPTarget{Host: "s", User: "b"}, false},
		"Laufwerk":                   {energie.DirTarget{Dir: "/mnt/a/x"}, energie.DirTarget{Dir: "/mnt/a/./x/"}, true},
		"Laufwerk, relativ und ganz": {energie.DirTarget{Dir: "ablage/x"}, energie.DirTarget{Dir: absDir(t, "ablage/x")}, true},
	} {
		if got := fleetTargetKey(c.a) == fleetTargetKey(c.b); got != c.same {
			t.Errorf("%s: gleich = %v (%q, %q)", name, got, fleetTargetKey(c.a), fleetTargetKey(c.b))
		}
	}
	if k := fleetTargetKey(energie.PickupTarget{}); k != "" {
		t.Errorf("Abholen: %q", k)
	}
}

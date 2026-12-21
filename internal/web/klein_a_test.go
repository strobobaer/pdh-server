package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Wartungsauftrag: Reiter „Ersatzteile“ mit Material und Stücklisten wie bei Störung, Ticket und Aufgabe.
func TestMaintenanceDetailHasPartsTab(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := MaintenanceTaskDetailData{Task: MaintenanceTaskDetailView{ID: "m1", IsOpen: true}}
	d.Material = materialView{Reserve: true, Remove: true}
	out := renderPage(t, tmpl, "maintenance_detail", d)
	for _, want := range []string{`data-tab="parts"`, `data-pane="parts"`, `data-material="maintenance:m1"`, `data-bom-card="maintenance:m1"`, `id="material-dialog"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Wartung ohne %s", want)
		}
	}
	// ohne Materialrecht: Reiter bleibt, aber kein Reservieren-Fenster
	d.Material = materialView{}
	if out = renderPage(t, tmpl, "maintenance_detail", d); strings.Contains(out, `id="material-dialog"`) {
		t.Error("Reservieren-Fenster ohne Recht")
	}
	// erledigt: Kasten nur sichtbar, wenn Material da ist (pdh-material.js)
	d.Task.IsOpen = false
	if out = renderPage(t, tmpl, "maintenance_detail", d); !strings.Contains(out, `data-material-rest hidden`) {
		t.Error("erledigter Auftrag: Ersatzteile nicht ausgeblendet")
	}
}

// Die Server-Wege nehmen Wartungsaufträge an: Stücklisten-Art, Spalte und Material-Skript.
func TestMaintenancePartsServerPaths(t *testing.T) {
	if k, ok := bomKindOf("maintenance"); !ok || k != "maintenance_task" {
		t.Errorf("bomKindOf(maintenance) = %q %v", k, ok)
	}
	if bomRefColumn["maintenance_task"] != "maintenance_task_id" {
		t.Error("bomRefColumn ohne Wartung")
	}
	js, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-material.js"))
	if err != nil || !strings.Contains(string(js), "maintenance: '/api/v1/maintenance/tasks/'") {
		t.Errorf("pdh-material.js kennt die Wartung nicht: %v", err)
	}
}

// „Im Lager anlegen“ öffnet das Formular „Teil anlegen“ mit Nummer und Bezeichnung.
func TestBomCardCreateLinkPrefill(t *testing.T) {
	tmpl := loadTestTemplates(t)
	d := bomCardData{Type: "task", ID: "t1", CanCreate: true,
		Needs: []bomNeedRow{{ID: "n1", Number: "A 1&2", Name: "Dichtung Ø 20", QtyText: "2", Unit: "Stk", Free: true}}}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "bom-card", d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `href="/inventory?neu=1&amp;nummer=A%201%262&amp;name=Dichtung%20%c3%98%2020"`) {
		t.Errorf("Link ohne Vorbelegung:\n%s", out)
	}
	d.CanCreate = false
	buf.Reset()
	if err := tmpl.ExecuteTemplate(&buf, "bom-card", d); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "neu=1") {
		t.Error("Link ohne inventory.create")
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "inventory.gohtml"))
	if err != nil || !strings.Contains(string(src), "q.get('nummer')") || !strings.Contains(string(src), "q.get('name')") {
		t.Errorf("Teileliste liest nummer/name nicht: %v", err)
	}
}

func TestAppQueryHas(t *testing.T) {
	for q, want := range map[string]bool{"scan=1": true, "a=b&scan=1": true, "scan=0": false, "": false, "xscan=1": false} {
		if got := appQueryHas(q, "scan", "1"); got != want {
			t.Errorf("appQueryHas(%q) = %v", q, got)
		}
	}
}

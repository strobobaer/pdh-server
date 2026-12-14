package web

import (
	"strings"
	"testing"
)

// Schalter „Wartungsauftrag erzeugen“: vorbelegt nur außerhalb der Maschinen, bei bestehenden
// Pflichten ihr Stand; Verweis auf den offenen Auftrag.
func TestObligationOrderFields(t *testing.T) {
	tmpl := loadTestTemplates(t)
	all := func(string) obligationRights { return obligationRights{View: true, Edit: true, Delete: true} }
	render := func(def bool, items ...obligationView) string {
		kinds := buildObligationKinds(items, all)
		return renderPage(t, tmpl, "infra_detail", InfraDetailData{Node: InfraNodeView{ID: "n1", Name: "Stapler"}, Types: infraTypes,
			ObKinds: kinds, ObEditKinds: obligationEditKinds(kinds), OrdersDefault: def, Today: "2026-12-14"})
	}
	const checked, unchecked = `name="create_task" value="1" checked`, `name="create_task" value="1" >`
	if out := render(true); !strings.Contains(out, checked) || strings.Contains(out, unchecked) {
		t.Error("Gerät: neue Pflicht muss vorbelegt sein")
	}
	if out := render(false); strings.Contains(out, checked) || !strings.Contains(out, unchecked) {
		t.Error("Maschine: Schalter darf nicht vorbelegt sein")
	}
	out := render(true, obligationView{ID: "o1", InfraID: "n1", Kind: "replacement", KindLabel: "Wechselfrist", Title: "Schlauch",
		MonthEnd: true, OpenTaskID: "t1"})
	for _, want := range []string{`href="/maintenance/tasks/t1"`, `data-ob-kinds="inspection replacement"`, `name="month_end" value="1" checked`,
		"zum Monatsende"} {
		if !strings.Contains(out, want) {
			t.Errorf("Zeile ohne %q", want)
		}
	}
	checkScripts(t, "infra_detail", out)
}

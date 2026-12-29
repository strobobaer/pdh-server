package web

import "strings"

// Kostenstelle einer Zeitbuchung (Alias te = time_entries) – die eine Regel für Filter, Monats-CSV,
// Kostenstellen-Seite und das Grafana-Dashboard. Der erste Treffer gilt:
//  1. Kostenstelle der Buchung,
//  2. Kostenstelle ihrer Tätigkeit,
//  3. gebuchte Anlage, sonst die nächste übergeordnete Anlage mit Kostenstelle,
//  4. Kostenstelle des Vorgangs (timeCostCenterRecords); ist er samt IT-Asset gelöscht, die beim Löschen
//     festgehaltene (gone_cost_center_id),
//  5. Anlage des Vorgangs (timeRecInfraSQL), samt übergeordneter Anlagen.
// Ohne Treffer: ohne Kostenstelle (NULL).

// infraCostCenterMapSQL: alle Anlagen mit ihrer (geerbten) Kostenstelle als jsonb {Anlage: Kostenstelle}.
// Dieselbe Vererbung wie inventory.infraCostCenter (höchstens 50 Ebenen), aber für alle Anlagen in
// einem Durchgang von oben nach unten: Die Unterabfrage hängt an keiner Zeile, die Datenbank rechnet
// sie einmal je Abfrage und schlägt dann je Buchung nur nach.
const infraCostCenterMapSQL = `(WITH RECURSIVE e(id, cc, d) AS (
		SELECT x.id, x.cost_center_id, 0 FROM infrastructure x WHERE x.cost_center_id IS NOT NULL
		UNION ALL
		SELECT c.id, e.cc, e.d + 1 FROM infrastructure c JOIN e ON c.parent_id = e.id
		 WHERE c.cost_center_id IS NULL AND e.d < 50)
	SELECT COALESCE(jsonb_object_agg(e.id, e.cc), '{}'::jsonb) FROM e)`

// timeCostCenterRecords: Vorgangsarten (ref_type) mit eigener Kostenstelle und ihre Tabelle.
var timeCostCenterRecords = []struct{ ref, table string }{
	{"ticket", "tickets"},
	{"fault", "faults"},
	{"maintenance", "maintenance_tasks"},
	{"project", "projects"},
}

var timeCostCenterSQL = buildTimeCostCenterSQL()

func buildTimeCostCenterSQL() string {
	var rec strings.Builder
	rec.WriteString("CASE te.ref_type::text")
	for _, k := range timeCostCenterRecords {
		rec.WriteString(" WHEN '" + k.ref + "' THEN (SELECT x.cost_center_id FROM " + k.table + " x WHERE x.id = te.ref_id)")
	}
	rec.WriteString(" END")
	ofInfra := func(expr string) string {
		return "(" + infraCostCenterMapSQL + " ->> (" + expr + ")::text)::uuid"
	}
	return "COALESCE(te.cost_center_id, (SELECT ca.cost_center_id FROM cost_activities ca WHERE ca.id = te.activity_id), " +
		ofInfra("te.infrastructure_id") + ", " + rec.String() + ", te.gone_cost_center_id, " + ofInfra(timeRecInfraSQL("te")) + ")"
}

//go:build integration

package web

import (
	"context"
	"testing"
)

// Nachprüfung des KI-Zugangs (28.12.2026): was zwischen Prüfung und Buchung dazwischenkommt.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run KIRest ./internal/web/

// onAction führt stmt aus, sobald am Vorgang eine Maßnahme gespeichert wird – also nach allen Vorprüfungen des
// Abschlusses und unmittelbar vor seiner Transaktion. NEW.<fk> ist der Vorgang.
func (k *kiEnv) onAction(kind, stmt string) {
	k.t.Helper()
	table, name := actionModules[mcpScopeRef(kind)].ActionsTable, "ki_probe_"+kind
	k.exec(`CREATE OR REPLACE FUNCTION ` + name + `() RETURNS trigger LANGUAGE plpgsql AS $f$ BEGIN ` + stmt + `; RETURN NEW; END $f$`)
	k.exec(`CREATE TRIGGER ` + name + ` AFTER INSERT ON ` + table + ` FOR EACH ROW EXECUTE FUNCTION ` + name + `()`)
	k.t.Cleanup(func() {
		_, _ = k.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+name+`() CASCADE`)
	})
}

func (k *kiEnv) maintRecord(title string) string {
	return k.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ($1, $2::uuid, CURRENT_DATE, $3::uuid) RETURNING id::text`, title, k.infra, k.me)
}

// record: offener Vorgang der Art, mit Bezug auf die Anlage des Labors.
func (k *kiEnv) record(kind string) string {
	k.t.Helper()
	if kind == "maintenance" {
		return k.maintRecord("KI Abschluss")
	}
	return k.ok("work_create", map[string]any{"type": kind, "title": "KI Abschluss " + kind, "asset_id": k.infra})["id"].(string)
}

func (k *kiEnv) finish(kind, id string) (tool string, args map[string]any) {
	args = map[string]any{"id": id, "stand": k.stand(kind, id), "comment": "Getauscht", "root_cause": "Verschleiß", "no_parts": true, "minutes": 5}
	if kind == "maintenance" {
		delete(args, "root_cause")
		return "maint_finish", args
	}
	args["type"] = kind
	return "work_finish", args
}

func (k *kiEnv) closed(kind, id string) bool {
	return k.count(`SELECT count(*) FROM `+completionKinds[kind].Table+` WHERE id = $1::uuid AND status::text IN ('resolved', 'closed', 'done')`, id) == 1
}

// Reserviertes Material verbraucht die KI nie – auch nicht, wenn es erst unmittelbar vor dem Abschluss reserviert wird.
func TestKIRestNeverConsumesReserved(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	part, node := k.part("Lager 6205", "", 20)
	for _, kind := range []string{"fault", "ticket", "task", "maintenance"} {
		ref := mcpScopeRef(kind)
		used := func(id string) int {
			return k.count(`SELECT count(*) FROM stock_movements WHERE `+map[string]string{"fault": "fault_id", "ticket": "ticket_id", "task": "task_id", "maintenance": "maintenance_task_id"}[kind]+` = $1::uuid AND type::text IN ('consume', 'out')`, id)
		}
		// schon reserviert: abgelehnt, mit Link; andere Werkzeuge verbrauchen ebenfalls nichts
		id := k.record(kind)
		_, err := k.h.inv.Reserve(k.ctx, ref, id, part, node, 1, k.me)
		k.must(err)
		tool, args := k.finish(kind, id)
		for _, noParts := range []bool{true, false} {
			args["no_parts"], args["use_reserved"] = noParts, true // die frühere Zustimmung gilt nicht mehr
			k.fails(tool, args, workKinds[kind].Detail+id)
		}
		if kind == "maintenance" {
			k.ok("maint_action", map[string]any{"id": id, "text": "Angesehen"})
			k.ok("maint_update", map[string]any{"id": id, "stand": k.stand(kind, id), "priority": "high"})
		} else {
			k.ok("work_action", map[string]any{"type": kind, "id": id, "text": "Angesehen"})
			k.ok("work_update", map[string]any{"type": kind, "id": id, "stand": k.stand(kind, id), "status": "in_progress"})
			k.fails("work_update", map[string]any{"type": kind, "id": id, "stand": k.stand(kind, id), "status": "resolved"}, "")
		}
		if k.closed(kind, id) || used(id) != 0 {
			t.Errorf("%s: reserviertes Material verbraucht oder abgeschlossen", kind)
		}

		// unmittelbar vor der Abschluss-Transaktion reserviert
		id = k.record(kind)
		am := actionModules[ref]
		k.onAction(kind, `INSERT INTO `+mcpPendingTable(kind)+` (id, `+am.FK+`, part_id, storage_node_id, qty, created_by, reserved)
			VALUES (pdh_uuid_v7(), NEW.`+am.FK+`, '`+part+`', '`+node+`', 1, '`+k.me+`', true)`)
		tool, args = k.finish(kind, id)
		if out := k.ok(tool, args); out["closed"] != false || out["ok"] != false {
			t.Errorf("%s: trotz neuer Reservierung abgeschlossen: %v", kind, out)
		}
		if k.closed(kind, id) || used(id) != 0 || k.count(`SELECT count(*) FROM `+mcpPendingTable(kind)+` WHERE `+am.FK+` = $1::uuid AND reserved`, id) != 1 {
			t.Errorf("%s: gleichzeitig entstandene Reservierung mitverbraucht", kind)
		}
		k.exec(`DROP FUNCTION ki_probe_` + kind + `() CASCADE`)
	}
	if n := k.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND mcp_calls::text LIKE '%Lager 6205%'`, k.me); n != 0 {
		t.Error("Teilename im KI-Protokoll")
	}
}

// Prüfpflicht, die erst nach der Vorprüfung mit dem Auftrag verknüpft wird: kein Abschluss, kein Nachweis.
func TestKIRestObligationLinkedLate(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	id := k.maintRecord("KI Pflicht spät")
	ob := k.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'inspection', 'UVV spät') RETURNING id::text`, k.infra)
	k.onAction("maintenance", `UPDATE maintenance_tasks SET obligation_id = '`+ob+`' WHERE id = NEW.task_id`)
	tool, args := k.finish("maintenance", id)
	if out := k.ok(tool, args); out["closed"] != false {
		t.Errorf("abgeschlossen: %v", out)
	}
	if k.closed("maintenance", id) || k.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, ob) != 0 {
		t.Error("Auftrag aus Prüfpflicht über die KI abgeschlossen")
	}
}

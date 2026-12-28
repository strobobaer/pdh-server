//go:build integration

package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// maintTask: offener Wartungsauftrag an der Anlage mit den Punkten Haken, Text und Zahl (2–8 bar).
func (k *kiEnv) maintTask(infra string) (id string, steps map[string]string) {
	k.t.Helper()
	id = k.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ('KI Wartung ' || $1::text, $2::uuid, CURRENT_DATE, $3::uuid) RETURNING id::text`,
		k.sfx, infra, k.me)
	steps = map[string]string{}
	for i, s := range []struct{ typ, label string }{{"checkbox", "Ölstand geprüft"}, {"text", "Zustand Riemen"}, {"number", "Druck"}} {
		steps[s.typ] = k.id(`INSERT INTO maintenance_task_steps (task_id, checklist_name, sort_order, label, item_type, required, unit, min_value, max_value)
			VALUES ($1::uuid, 'Monatlich', $2, $3, $4, true, CASE WHEN $4 = 'number' THEN 'bar' ELSE '' END, CASE WHEN $4 = 'number' THEN 2 END, CASE WHEN $4 = 'number' THEN 8 END) RETURNING id::text`,
			id, i, s.label, s.typ)
	}
	return id, steps
}

// maintInfo: Zusatz von get_record (Checkliste, Prüfpflicht, stand).
func (k *kiEnv) maintInfo(id string) map[string]any {
	k.t.Helper()
	text, isErr := k.raw(k.key, "get_record", map[string]any{"type": "maintenance", "id": id})
	i := strings.LastIndex(text, "\n{")
	if isErr || i < 0 {
		k.t.Fatalf("get_record ohne Checkliste: %s", text)
	}
	out := map[string]any{}
	k.must(json.Unmarshal([]byte(text[i:]), &out))
	return out
}

func TestKIRestMaintCreateUpdate(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.exec(`DELETE FROM app_settings WHERE key LIKE 'mcp.area.%'`)
	k.fails("maint_create", map[string]any{"asset_id": k.infra, "title": "x", "due_date": "2027-03-01"}, "ausgeschaltet")
	k.area(mcpAreaMaint)
	other := k.person("ki-kollege", "technician")
	k.warm()

	k.fails("maint_create", map[string]any{"asset_id": k.infra, "title": "Schmieren"}, "Fälligkeit")
	free := time.Now().AddDate(0, 2, 0)
	for free.Weekday() != time.Sunday {
		free = free.AddDate(0, 0, 1)
	}
	k.fails("maint_create", map[string]any{"asset_id": k.infra, "title": "Schmieren", "due_date": free.Format("2006-01-02")}, "confirm_due")
	if n := k.count(`SELECT count(*) FROM maintenance_tasks WHERE infrastructure_id = $1::uuid`, k.infra); n != 0 {
		t.Fatalf("abgelehntes Anlegen hat geschrieben: %d", n)
	}
	out := k.ok("maint_create", map[string]any{"asset_id": k.infra, "title": "Schmieren", "due_date": free.Format("2006-01-02"), "confirm_due": true, "assignees": []string{k.me}})
	id := out["id"].(string)
	stand := out["stand"].(string)

	k.fails("maint_update", map[string]any{"id": id, "stand": "alt", "priority": "high"}, "inzwischen geändert")
	k.fails("maint_update", map[string]any{"id": id, "stand": stand}, "Keine Änderung")
	next := free.AddDate(0, 0, 7)
	out = k.ok("maint_update", map[string]any{"id": id, "stand": stand, "priority": "high", "assignees": []string{other, k.me},
		"due_date": next.Format("2006-01-02"), "confirm_due": true})
	if n := k.count(`SELECT count(*) FROM maintenance_tasks WHERE id = $1::uuid AND priority = 'high' AND staff_manual AND assigned_to = $2::uuid AND pdh_local_day(due_date) = $3::date`,
		id, other, next.Format("2006-01-02")); n != 1 {
		t.Error("Änderung nicht gespeichert")
	}
	if n := k.count(`SELECT count(*) FROM record_history WHERE ref_type = 'maintenance_task' AND ref_id = $1::uuid AND field_name = 'due_date' AND old_value = $2 AND new_value = $3 AND message LIKE '%KI-Zugang%'`,
		id, free.Format("2006-01-02"), next.Format("2006-01-02")); n != 1 {
		t.Error("alter und neuer Termin fehlen im Verlauf")
	}
	k.ok("maint_action", map[string]any{"id": id, "text": "Fettpresse gefüllt"})
	k.exec(`UPDATE maintenance_tasks SET archived_at = now() WHERE id = $1::uuid`, id)
	k.fails("maint_update", map[string]any{"id": id, "stand": k.stand("maintenance", id), "priority": "low"}, "archiviert")
	k.fails("maint_action", map[string]any{"id": id, "text": "zu spät"}, "abgeschlossen")
}

func TestKIRestMaintSteps(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	id, s := k.maintTask(k.infra)
	info := k.maintInfo(id)
	if len(info["checklist"].([]any)) != 3 || info["inspection_duty"] != false || info["stand"] == "" {
		t.Fatalf("get_record: %v", info)
	}
	stored := func() int {
		return k.count(`SELECT count(*) FROM maintenance_task_steps WHERE task_id = $1::uuid AND (done OR value <> '')`, id)
	}
	// ganz oder gar nicht; alle Fehler auf einmal
	msg := k.fails("maint_steps", map[string]any{"id": id, "steps": []map[string]any{
		{"id": s["checkbox"], "done": true}, {"id": s["text"], "value": "rissig"}, {"id": s["number"], "value": "viel"}}}, "kein Punkt wurde gespeichert")
	if !strings.Contains(msg, "3. Druck") || stored() != 0 {
		t.Fatalf("teilweise gespeichert (%d): %s", stored(), msg)
	}
	msg = k.fails("maint_steps", map[string]any{"id": id, "steps": []map[string]any{
		{"id": s["number"], "done": true}, {"id": s["checkbox"], "value": "ja"}, {"id": k.infra, "value": "x"}, {"id": s["checkbox"], "done": true}}}, "kein Punkt")
	for _, want := range []string{"1. Druck: braucht einen Wert", "2. Ölstand geprüft", "3. Punkt: nicht gefunden", "4. Ölstand geprüft: doppelt"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q fehlt: %s", want, msg)
		}
	}
	if n := k.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND (error LIKE '%Ölstand%' OR args::text LIKE '%rissig%')`, k.me); n != 0 {
		t.Error("Inhalt der Checkliste steht im KI-Protokoll")
	}
	out := k.ok("maint_steps", map[string]any{"id": id, "steps": []map[string]any{
		{"id": s["checkbox"], "done": true}, {"id": s["text"], "value": "rissig"}, {"id": s["number"], "value": 9.0625}}})
	if stored() != 3 || !strings.Contains(string(mustJSON(out["steps"])), `"out_of_range":true`) {
		t.Fatalf("nicht gespeichert: %v", out)
	}
	if v := k.id(`SELECT value FROM maintenance_task_steps WHERE id = $1::uuid`, s["number"]); v != "9,0625" {
		t.Errorf("Messwert gerundet: %s", v)
	}
	// schon ausgefüllt: nur mit passender Version; der alte Wert steht im Verlauf
	k.fails("maint_steps", map[string]any{"id": id, "steps": []map[string]any{{"id": s["text"], "value": "neu"}}}, "version")
	k.fails("maint_steps", map[string]any{"id": id, "steps": []map[string]any{{"id": s["text"], "value": "neu", "version": 0}}}, "neu lesen")
	k.ok("maint_steps", map[string]any{"id": id, "steps": []map[string]any{{"id": s["text"], "value": "neu", "version": 1}}})
	if n := k.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid AND field_name = 'Zustand Riemen' AND old_value = 'rissig' AND new_value = 'neu'`, id); n != 1 {
		t.Error("alter Wert fehlt im Verlauf")
	}
	k.exec(`UPDATE maintenance_tasks SET status = 'done' WHERE id = $1::uuid`, id)
	k.fails("maint_steps", map[string]any{"id": id, "steps": []map[string]any{{"id": s["text"], "value": "zu spät", "version": 2}}}, "abgeschlossen")
}

// Zählerstand: kleiner = abgelehnt (Tausch nur im PDH), ungewöhnlich nur mit Grund.
func TestKIRestMaintCounter(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	set := k.id(`INSERT INTO field_sets (name, module) VALUES ('KI-Werte ' || $1::text, 'infrastructure') RETURNING id::text`, k.sfx)
	t.Cleanup(func() { _, _ = k.pool.Exec(k.ctx, `DELETE FROM field_sets WHERE id = $1::uuid`, set) })
	field := k.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Stunden', 'number', 'h') RETURNING id::text`, set)
	k.exec(`INSERT INTO field_measures (field_id, kind, max_rise_per_day) VALUES ($1::uuid, 'counter', 100)`, field)
	k.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, k.infra, set)
	k.exec(`INSERT INTO asset_readings (infrastructure_id, field_id, value, value_num, unit, measured_at, source)
		VALUES ($1::uuid, $2::uuid, '1000', 1000, 'h', now() - interval '60 days', 'manual')`, k.infra, field)
	id := k.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, due_date, created_by) VALUES ('KI Zähler', $1::uuid, CURRENT_DATE, $2::uuid) RETURNING id::text`, k.infra, k.me)
	list := k.maintInfo(id)["checklist"].([]any)
	if len(list) != 1 {
		t.Fatalf("Zählerpunkt fehlt: %v", list)
	}
	ref := list[0].(map[string]any)["id"].(string)
	save := func(m map[string]any) map[string]any {
		m["id"] = ref
		return map[string]any{"id": id, "steps": []map[string]any{m}}
	}
	k.fails("maint_steps", save(map[string]any{"value": "10"}), "im PDH ein")
	k.fails("maint_steps", save(map[string]any{"value": "900000"}), "confirm_unusual")
	k.fails("maint_steps", save(map[string]any{"value": "900000", "confirm_unusual": true}), "Grund")
	if n := k.count(`SELECT count(*) FROM asset_readings WHERE infrastructure_id = $1::uuid`, k.infra); n != 1 {
		t.Fatalf("abgelehnter Stand gespeichert: %d", n)
	}
	k.ok("maint_steps", save(map[string]any{"value": "900000", "confirm_unusual": true, "note": "Zähler zählt Minuten"}))
	if n := k.count(`SELECT count(*) FROM asset_readings WHERE infrastructure_id = $1::uuid AND value_num = 900000 AND note = 'Zähler zählt Minuten'`, k.infra); n != 1 {
		t.Error("bestätigter Stand fehlt")
	}
}

// Prüfpflicht: vorbereiten ja, abschließen nie.
func TestKIRestMaintObligation(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	id, s := k.maintTask(k.infra)
	ob := k.id(`INSERT INTO infra_obligations (infrastructure_id, kind, title) VALUES ($1::uuid, 'inspection', 'UVV') RETURNING id::text`, k.infra)
	k.exec(`UPDATE maintenance_tasks SET obligation_id = $2::uuid WHERE id = $1::uuid`, id, ob)
	if k.maintInfo(id)["inspection_duty"] != true {
		t.Error("Prüfpflicht fehlt in get_record")
	}
	k.ok("maint_steps", map[string]any{"id": id, "steps": []map[string]any{{"id": s["checkbox"], "done": true}, {"id": s["text"], "value": "gut"}, {"id": s["number"], "value": 5}}})
	k.fails("maint_finish", map[string]any{"id": id, "stand": k.stand("maintenance", id), "comment": "geprüft", "no_parts": true, "minutes": 10}, "Prüfpflicht")
	if n := k.count(`SELECT count(*) FROM maintenance_tasks WHERE id = $1::uuid AND status = 'open'`, id); n != 1 {
		t.Error("Auftrag aus Prüfpflicht wurde abgeschlossen")
	}
	if n := k.count(`SELECT count(*) FROM infra_obligation_log WHERE obligation_id = $1::uuid`, ob); n != 0 {
		t.Error("Prüfnachweis über die KI entstanden")
	}
}

// Fremde Abteilung, Betrachter und fehlendes Recht: nichts lesen, nichts schreiben.
func TestKIRestMaintDepartments(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaMaint)
	dA, dB := k.dept("KI A "), k.dept("KI B ")
	a, b := k.infra0("KI Anlage A ", dA), k.infra0("KI Anlage B ", dB)
	taskA, _ := k.maintTask(a)
	taskB, stepsB := k.maintTask(b)
	t.Cleanup(func() {
		_, _ = k.pool.Exec(k.ctx, `DELETE FROM maintenance_tasks WHERE infrastructure_id = ANY($1::uuid[])`, []string{a, b})
	})
	p := k.person("ki-abt", "technician")
	for _, q := range []string{"maintenance.view", "maintenance.edit", "maintenance.complete", "infrastructure.view", "maintenance.admin"} {
		k.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key = $2 ON CONFLICT DO NOTHING`, p, q)
		k.exec(`UPDATE user_permissions SET granted = true, department_id = $3::uuid WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, p, q, dA)
	}
	for _, q := range []string{permMCPUse, permMCPWork, permMCPMaint} {
		k.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, true FROM permissions WHERE key = $2 ON CONFLICT DO NOTHING`, p, q)
	}
	k.key = k.token(p)
	k.warm()
	k.ok("maint_action", map[string]any{"id": taskA, "text": "eigene Abteilung"})
	due := map[string]any{"asset_id": b, "title": "fremd", "due_date": "2027-03-01"}
	k.fails("maint_create", due, "nicht gefunden oder keine Berechtigung")
	k.fails("maint_action", map[string]any{"id": taskB, "text": "fremd"}, "keine Berechtigung")
	k.fails("maint_steps", map[string]any{"id": taskB, "steps": []map[string]any{{"id": stepsB["checkbox"], "done": true}}}, "keine Berechtigung")
	k.fails("maint_update", map[string]any{"id": taskB, "stand": k.stand("maintenance", taskB), "priority": "high"}, "keine Berechtigung")
	if text, _ := k.raw(k.key, "get_record", map[string]any{"type": "maintenance", "id": taskB}); strings.Contains(text, "Ölstand") {
		t.Error("Checkliste einer fremden Abteilung lesbar")
	}
	k.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key = 'mcp.maintenance' ON CONFLICT (user_id, permission_id) DO UPDATE SET granted = false`, p)
	k.warm()
	if text, isErr := k.raw(k.key, "maint_action", map[string]any{"id": taskA, "text": "ohne Recht"}); !isErr {
		t.Errorf("ohne mcp.maintenance: %s", text)
	}
}

func (k *kiEnv) infra0(name, dept string) string { return k.atEnv.infra(name, dept, "") }

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

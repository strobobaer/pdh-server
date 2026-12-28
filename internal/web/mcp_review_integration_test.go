//go:build integration

package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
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

// ── Bestätigen: zwischen Prüfung und Buchung ────────────────

// between hält die Zeile lock (Vorgang, Teil …) fest, drückt „Buchen“ und führt change in der haltenden
// Transaktion aus, sobald die Buchung wartet. So wirkt change nach allen Vorprüfungen und vor der Buchung.
func (k *kiEnv) between(lock, lockID, proposal string, change func(q func(string, ...any))) (int, string) {
	k.t.Helper()
	tx, err := k.pool.Begin(k.ctx)
	k.must(err)
	defer func() { _ = tx.Rollback(context.Background()) }()
	q := func(sql string, args ...any) {
		k.t.Helper()
		if _, err := tx.Exec(k.ctx, sql, args...); err != nil {
			k.t.Fatalf("%s: %v", sql, err)
		}
	}
	q(`SELECT 1 FROM `+lock+` WHERE id = $1::uuid FOR UPDATE`, lockID)
	var pid int
	k.must(tx.QueryRow(k.ctx, `SELECT pg_backend_pid()`).Scan(&pid))
	type answer struct {
		code int
		body string
	}
	ch := make(chan answer, 1)
	go func() {
		c, b := k.browser(k.me, proposal, "buchen", kiForm(), nil)
		ch <- answer{c, b}
	}()
	for range 200 {
		var waits bool
		k.must(k.pool.QueryRow(k.ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&waits))
		if waits {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	change(q)
	k.must(tx.Commit(k.ctx))
	a := <-ch
	return a.code, a.body
}

// kiForm: das vollständige Formular der Seite.
func kiForm(persons ...string) url.Values { return url.Values{"person": persons, "ganz": {"1"}} }

// Rechte, Zugang, Bereich und der Vorgang selbst zählen in dem Augenblick, in dem gebucht wird.
func TestKIRestRecheckedInBooking(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime, mcpAreaStock)
	admin, adminKey := k.me, k.key
	dA, dB := k.dept("KIB A "), k.dept("KIB B ")
	inA, inB := k.infra0("KIB Anlage A ", dA), k.infra0("KIB Anlage B ", dB)
	part, node := k.part("Riemen", dA, 50)
	t.Cleanup(func() {
		_, _ = k.pool.Exec(context.Background(), `DELETE FROM faults WHERE infrastructure_id = ANY($1::uuid[])`, []string{inA, inB})
	})
	revoke := func(perm string) func(q func(string, ...any)) {
		return func(q func(string, ...any)) {
			q(`DELETE FROM user_permissions WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = $2)`, k.me, perm)
		}
	}
	record := func(sql string, args ...any) func(q func(string, ...any)) {
		return func(q func(string, ...any)) { q(sql, args...) }
	}
	n := 0
	for name, c := range map[string]struct {
		only   string // "" = Zeit und Material
		change func(f string) func(q func(string, ...any))
	}{
		"Buchungsrecht entzogen": {"stock", func(string) func(func(string, ...any)) { return revoke("inventory.book") }},
		"Bereichsrecht Material": {"stock", func(string) func(func(string, ...any)) { return revoke(permMCPStock) }},
		"Bereichsrecht Zeiten":   {"time", func(string) func(func(string, ...any)) { return revoke(permMCPTime) }},
		"KI-Zugang entzogen":     {"", func(string) func(func(string, ...any)) { return revoke(permMCPUse) }},
		"Schlüssel zurückgezogen": {"", func(string) func(func(string, ...any)) {
			return func(q func(string, ...any)) {
				q(`UPDATE mcp_tokens SET revoked_at = now() WHERE user_id = $1::uuid`, k.me)
			}
		}},
		"Bereich ausgeschaltet": {"", func(string) func(func(string, ...any)) {
			return record(`UPDATE app_settings SET value = '0' WHERE key LIKE 'mcp.area.%'`)
		}},
		"Person deaktiviert": {"", func(string) func(func(string, ...any)) {
			return func(q func(string, ...any)) { q(`UPDATE users SET active = false WHERE id = $1::uuid`, k.me) }
		}},
		"Vorgang verschoben": {"", func(f string) func(func(string, ...any)) {
			return record(`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f, inB)
		}},
		"Vorgang archiviert": {"", func(f string) func(func(string, ...any)) {
			return record(`UPDATE faults SET status = 'resolved', resolved_at = now(), archived_at = now() WHERE id = $1::uuid`, f) // offen Archiviertes gibt es nicht (Migration 108)
		}},
		"Vorgang gelöscht": {"", func(f string) func(func(string, ...any)) {
			return record(`DELETE FROM faults WHERE id = $1::uuid`, f)
		}},
		"Vorgang abgeschlossen": {"stock", func(f string) func(func(string, ...any)) {
			return record(`UPDATE faults SET status = 'resolved', resolved_at = now() WHERE id = $1::uuid`, f)
		}},
	} {
		for _, kind := range []string{"time", "stock"} {
			if c.only != "" && c.only != kind {
				continue
			}
			t.Run(name+"/"+kind, func(t *testing.T) {
				outer := k.t
				k.t = t
				defer func() { k.t = outer }()
				n++
				k.exec(`UPDATE app_settings SET value = '1' WHERE key LIKE 'mcp.area.%'`)
				k.me, k.key = admin, adminKey
				f := k.fault("Nachprüfung")
				k.exec(`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, f, inA)
				p := k.person("ki-zw"+strconv.Itoa(n)+"-", "kib"+k.sfx) // eigene Rolle ohne Rechte, alles nur in A
				for _, q := range []string{permMCPUse, permMCPWork, permMCPStock, permMCPTime} {
					k.grant(p, q, "", true)
				}
				for _, q := range []string{"faults.view", "faults.edit", "infrastructure.view", "inventory.view", "inventory.book"} {
					k.grant(p, q, dA, true)
				}
				k.me, k.key = p, k.token(p)
				k.warm()
				var id string
				if kind == "time" {
					id = k.proposal("time_book", map[string]any{"type": "fault", "id": f, "start": k.ago(120), "end": k.ago(110)})
				} else {
					id = k.proposal("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 1}}})
				}
				before := k.qty(part, node)
				code, body := k.between("faults", f, id, c.change(f))
				if code < 400 || code >= 500 {
					t.Errorf("Antwort %d: %.300s", code, body)
				}
				if k.times(p) != 0 || k.qty(part, node) != before {
					t.Error("trotzdem gebucht")
				}
				if n := k.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NOT NULL`, id); n != 0 {
					t.Error("Vorschlag gilt als gebucht")
				}
				k.exec(`DELETE FROM mcp_proposals WHERE id = $1::uuid`, id)
			})
		}
	}
	k.me, k.key = admin, adminKey
}

// Administrator mit Stammabteilung: Die Grenze gilt auch, wenn sie erst beim Buchen entsteht.
func TestKIRestAdminHomeInBooking(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime, mcpAreaStock)
	dA, dB := k.dept("KIH A "), k.dept("KIH B ")
	inA, inB := k.infra0("KIH Anlage A ", dA), k.infra0("KIH Anlage B ", dB)
	partA, nodeA := k.part("Kette A", dA, 9)
	partB, nodeB := k.part("Kette B", dB, 9)
	fA, fB := k.fault("Stamm A"), k.fault("Stamm B")
	k.exec(`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, fA, inA)
	k.exec(`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, fB, inB)
	t.Cleanup(func() {
		_, _ = k.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = ANY($1::uuid[])`, []string{fA, fB})
	})
	out := func(f, part, node string) string {
		return k.proposal("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 1}}})
	}
	home := func(d string) func(q func(string, ...any)) {
		return func(q func(string, ...any)) {
			q(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, k.me, d)
		}
	}
	k.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, k.me, dB)
	k.adminMode("on")
	t.Cleanup(func() { k.adminMode("off") })
	k.warm()
	stock, clock := out(fB, partB, nodeB), k.proposal("time_book", map[string]any{"type": "fault", "id": fB, "start": k.ago(120), "end": k.ago(110)})
	k.reject("time_book", map[string]any{"type": "fault", "id": fA, "start": k.ago(90), "end": k.ago(80)}, "")
	for name, id := range map[string]string{"Material": stock, "Zeit": clock} {
		k.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, k.me, dB)
		k.warm()
		if code, body := k.between("faults", fB, id, home(dA)); code != 409 {
			t.Errorf("%s: %d %.300s", name, code, body)
		}
	}
	if k.qty(partB, nodeB) != 9 || k.times(k.me) != 0 {
		t.Error("außerhalb der Stammabteilung gebucht")
	}
	// in der Stammabteilung geht es
	k.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, k.me, dA)
	k.warm()
	k.book(out(fA, partA, nodeA), 303)
}

// ── Bereich ausschalten ─────────────────────────────────────

// areaPost: der Schalter, wie ihn die Verwaltung drückt.
func (k *kiEnv) areaPost(area, on string) {
	k.t.Helper()
	u, err := k.h.userByID(k.ctx, k.me)
	k.must(err)
	req := httptest.NewRequest("POST", "/mcp-zugang/bereich", strings.NewReader("area="+area+"&on="+on))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	k.h.MCPAreaSwitchWeb(rec, withUser(req, u))
	if rec.Code != 303 || strings.Contains(rec.Header().Get("Location"), "error") {
		k.t.Fatalf("Schalter %s=%q: %d %s", area, on, rec.Code, rec.Header().Get("Location"))
	}
}

// Ausschalten verwirft die wartenden Vorschläge des Bereichs endgültig – Wiedereinschalten holt sie nicht zurück.
func TestKIRestAreaOffDiscards(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime, mcpAreaStock, mcpAreaMaint)
	part, node := k.part("Filter", "", 5)
	col := k.person("ki-mit", "technician")
	in := func() string {
		return k.proposal("stock_propose", map[string]any{"kind": "in", "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 1}}})
	}
	slot := 0
	finish := func(kind string, persons ...string) string {
		slot += 20
		id := k.record(kind)
		tool, args := k.finish(kind, id)
		args["start"] = k.ago(slot)
		if len(persons) > 0 {
			args["colleagues"] = persons
		}
		args["request_id"] = "ao" + k.sfx + "-" + id
		link := k.ok(tool, args)["time_proposal"].(string)
		return link[strings.LastIndex(link, "/")+1:]
	}
	for _, c := range []struct {
		name, id string
		off      []string // jeder dieser Schalter verwirft den Vorschlag
		keep     []string
	}{
		{"Material", in(), []string{mcpAreaStock}, []string{mcpAreaTime, mcpAreaMaint}},
		{"Wartung allein", finish("maintenance"), []string{mcpAreaMaint}, []string{mcpAreaTime, mcpAreaStock}},
		{"Wartung mit Kollegen, Wartung aus", finish("maintenance", col), []string{mcpAreaMaint}, []string{mcpAreaStock}},
		{"Wartung mit Kollegen, Zeiten aus", finish("maintenance", col), []string{mcpAreaTime}, []string{mcpAreaStock}},
		{"Störung mit Kollegen", finish("fault", col), []string{mcpAreaTime}, []string{mcpAreaMaint, mcpAreaStock}},
		{"Störung allein", finish("fault"), nil, []string{mcpAreaMaint, mcpAreaTime, mcpAreaStock}},
	} {
		live := func() bool {
			p, err := k.h.loadMCPProposal(k.ctx, c.id)
			k.must(err)
			return p.Live
		}
		// andere Vorschläge dabei beiseite legen, sonst verwirft sie der Schalter mit
		k.exec(`UPDATE mcp_proposals SET token_id = NULL WHERE user_id = $1::uuid AND id <> $2::uuid`, k.me, c.id)
		k.exec(`UPDATE mcp_proposals SET token_id = (SELECT id FROM mcp_tokens WHERE user_id = $1::uuid LIMIT 1) WHERE id = $2::uuid`, k.me, c.id)
		saved := map[string]time.Time{}
		rows, err := k.pool.Query(k.ctx, `SELECT id::text, expires_at FROM mcp_proposals WHERE user_id = $1::uuid AND id <> $2::uuid`, k.me, c.id)
		k.must(err)
		for rows.Next() {
			var id string
			var x time.Time
			k.must(rows.Scan(&id, &x))
			saved[id] = x
		}
		k.must(rows.Err())
		for _, a := range c.keep {
			k.areaPost(a, "")
			k.areaPost(a, "1")
			if !live() {
				t.Errorf("%s: „%s“ aus hat den Vorschlag verworfen", c.name, a)
			}
		}
		for _, a := range c.off {
			k.areaPost(a, "")
			k.areaPost(a, "1")
			if live() {
				t.Errorf("%s: nach „%s“ aus und an wieder buchbar", c.name, a)
			}
			k.book(c.id, 410)
		}
		for id, x := range saved {
			k.exec(`UPDATE mcp_proposals SET expires_at = $2 WHERE id = $1::uuid`, id, x)
		}
	}
	if k.times(k.me) != 0 || k.qty(part, node) != 5 {
		t.Error("verworfener Vorschlag gebucht")
	}
	// Recht: Wartung mit Kollegen braucht beide Rechte
	if !k.h.mcpBookingMay(withUser(httptest.NewRequest("GET", "/", nil), k.userOf(k.me)), bookingProposal{Area: mcpAreaMaint, Also: mcpAreaTime}) {
		t.Error("mit beiden Rechten abgelehnt")
	}
	k.deny(k.me, permMCPTime)
	if k.h.mcpBookingMay(withUser(httptest.NewRequest("GET", "/", nil), k.userOf(k.me)), bookingProposal{Area: mcpAreaMaint, Also: mcpAreaTime}) {
		t.Error("ohne das Recht für Zeiten erlaubt")
	}
}

func (k *kiEnv) userOf(id string) *users.User {
	k.t.Helper()
	u, err := k.h.userByID(k.ctx, id)
	k.must(err)
	return u
}

// ── Doppelte Buchung, knapper Bestand, unvollständiges Formular ──

func TestKIRestDoubleAsksAgain(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaStock)
	part, node := k.part("Sicherung", "", 20)
	_, node2 := k.part("Zweites Regal", "", 0)
	f := k.fault("Doppelt")
	seen := func(body string) url.Values {
		v := kiForm()
		for _, m := range regexp.MustCompile(`name="gesehen" value="([^"]+)"`).FindAllStringSubmatch(body, -1) {
			v.Add("gesehen", m[1])
		}
		return v
	}
	for name, c := range map[string]struct {
		args map[string]any
		same func()
	}{
		"Entnahme": {map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 2}}}, func() {
			_, err := k.h.inv.Book(k.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementOut, Qty: 2, StorageNodeID: node, FaultID: f}, k.me)
			k.must(err)
		}},
		"Umbuchung": {map[string]any{"kind": "transfer", "items": []map[string]any{{"part_id": part, "place_id": node, "to_place_id": node2, "qty": 3}}}, func() {
			_, _, err := k.h.inv.Transfer(k.ctx, []inventory.TransferItem{{PartID: part, FromNodeID: node, ToNodeID: node2, Qty: 3}}, k.me, inventory.TransferOpts{})
			k.must(err)
		}},
	} {
		id := k.proposal("stock_propose", c.args)
		form := seen(k.page(k.me, id, 200))
		c.same() // zwischen Anzeigen und Buchen dieselbe Buchung von Hand
		n := k.count(`SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, part)
		code, body := k.browser(k.me, id, "buchen", form, nil)
		if code != 409 || !strings.Contains(body, "Trotzdem buchen") || !strings.Contains(body, "schon einmal gebucht") {
			t.Errorf("%s: ohne zweite Bestätigung: %d", name, code)
		}
		if k.count(`SELECT count(*) FROM stock_movements WHERE part_id = $1::uuid`, part) != n {
			t.Fatalf("%s: ohne zweite Bestätigung gebucht", name)
		}
		if code, body = k.browser(k.me, id, "buchen", seen(body), nil); code != 303 {
			t.Errorf("%s: zweite Bestätigung: %d %.300s", name, code, body)
		}
	}
	// Zwei gleiche Vorschläge gleichzeitig: Der zweite fragt nach
	args := map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 1}}}
	a, b := k.proposal("stock_propose", args), k.proposal("stock_propose", args)
	if got := k.together([2]string{a, b}, [2]url.Values{seen(k.page(k.me, a, 200)), seen(k.page(k.me, b, 200))}); got != [2]int{303, 409} {
		t.Errorf("zwei gleiche Vorschläge: %v", got)
	}
}

// together bucht zwei Vorschläge gleichzeitig; die Codes kommen sortiert zurück.
func (k *kiEnv) together(ids [2]string, forms [2]url.Values) [2]int {
	k.t.Helper()
	var wg sync.WaitGroup
	var codes [2]int
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = k.browser(k.me, ids[i], "buchen", forms[i], nil)
		}()
	}
	wg.Wait()
	if codes[0] > codes[1] {
		codes[0], codes[1] = codes[1], codes[0]
	}
	return codes
}

// Zwei verschiedene Vorschläge gleichzeitig auf knappen Bestand: genau einer bucht, der Bestand wird nie negativ.
func TestKIRestScarceStock(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaStock)
	part, node := k.part("Knapp", "", 0)
	_, node2 := k.part("Knapp Ziel", "", 0)
	f := k.fault("Knapp")
	for i := range 5 {
		_, err := k.h.inv.Book(k.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: float64(5 - k.qty(part, node)), StorageNodeID: node}, k.me)
		k.must(err)
		a := k.proposal("stock_propose", map[string]any{"kind": "out", "ref_type": "fault", "ref_id": f, "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 3}}})
		b := k.proposal("stock_propose", map[string]any{"kind": "transfer", "items": []map[string]any{{"part_id": part, "place_id": node, "to_place_id": node2, "qty": 4}}})
		all := func(id string) url.Values {
			v := kiForm()
			for _, m := range regexp.MustCompile(`name="gesehen" value="([^"]+)"`).FindAllStringSubmatch(k.page(k.me, id, 200), -1) {
				v.Add("gesehen", m[1])
			}
			return v
		}
		if got := k.together([2]string{a, b}, [2]url.Values{all(a), all(b)}); got != [2]int{303, 409} {
			t.Fatalf("Runde %d: %v", i, got)
		}
		if q := k.qty(part, node); q != 2 && q != 1 {
			t.Fatalf("Runde %d: Bestand %d", i, q)
		}
		k.exec(`DELETE FROM mcp_proposals WHERE id = ANY($1::uuid[]) AND applied_at IS NULL`, []string{a, b})
	}
}

// Ein Formular, das nicht vollständig ankommt, bucht nichts.
func TestKIRestBrokenForm(t *testing.T) {
	k := newKIEnv(t, "admin")
	k.area(mcpAreaTime, mcpAreaStock)
	part, node := k.part("Form", "", 5)
	clock := k.proposal("time_book", map[string]any{"type": "plant", "id": k.infra, "start": k.ago(120), "end": k.ago(110)})
	stock := k.proposal("stock_propose", map[string]any{"kind": "in", "items": []map[string]any{{"part_id": part, "place_id": node, "qty": 1}}})
	for name, body := range map[string]string{"ungültig": "ganz=1&person=%zz", "abgeschnitten": "person=" + k.me, "leer": ""} {
		for _, id := range []string{clock, stock} {
			code, _ := k.browser(k.me, id, "buchen", nil, func(r *http.Request) {
				r.Body = io.NopCloser(strings.NewReader(body))
			})
			if code != 400 {
				t.Errorf("%s: %d", name, code)
			}
		}
	}
	if k.times(k.me) != 0 || k.qty(part, node) != 5 {
		t.Error("trotz kaputtem Formular gebucht")
	}
}

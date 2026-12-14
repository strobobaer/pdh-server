//go:build integration

package database

import (
	"strconv"
	"testing"
	"time"
)

// Die Betriebsmittelausgabe ist Teil des Lagerbuchs: fortschreibbar, nur die vorgesehenen
// Kennzeichen lassen sich einmal setzen, und sie steht im Tagessiegel.
func TestInventurAusgabenFestgeschrieben(t *testing.T) {
	e := newInvEnv(t)
	node := e.node("Regal", nil)
	part := e.part(1)
	m := e.move(part, node, "out", 5, 4, nil)
	back := e.move(part, node, "storno", 4, 5, map[string]any{"cancels_id": m, "reason": "Irrtum"})
	kst := e.str(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, 'KST', $2::uuid) RETURNING id::text`, "K"+strconv.FormatInt(time.Now().UnixNano(), 36), e.user)
	row := e.str(`INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, cost_center_id, qty, created_by)
		VALUES ($1::uuid, 'issue', $2::uuid, $3::uuid, $4::uuid, $5::uuid, 1, $4::uuid) RETURNING id::text`, m, part, node, e.user, kst)
	sum := func() string {
		return e.str(`SELECT encode(hash, 'hex') FROM pdh_ledger_hash(pdh_local_day_start(pdh_local_day(now())), pdh_local_day_start(pdh_local_day(now()) + 1), NULL)`)
	}

	e.refused("festgeschrieben", `DELETE FROM bm_issues WHERE id = $1::uuid`, row)
	e.refused("festgeschrieben", `UPDATE bm_issues SET qty = 2 WHERE id = $1::uuid`, row)
	e.refused("festgeschrieben", `UPDATE bm_issues SET recorded_at = recorded_at - interval '1 day' WHERE id = $1::uuid`, row)
	e.refused("kann nicht geleert werden", `TRUNCATE bm_issues CASCADE`)
	e.refusedCode("23503", `DELETE FROM cost_centers WHERE id = $1::uuid`, kst)

	h0 := sum()
	e.exec(`UPDATE bm_issues SET storno_movement_id = $2::uuid WHERE id = $1::uuid`, row, back)
	h1 := sum()
	if h1 == h0 {
		t.Error("das Storno-Kennzeichen geht nicht in das Siegel ein")
	}
	e.refused("festgeschrieben", `UPDATE bm_issues SET storno_movement_id = NULL WHERE id = $1::uuid`, row)
	e.exec(`UPDATE bm_issues SET superseded_at = now(), superseded_by = $2::uuid, superseded_reason = 'berichtigt' WHERE id = $1::uuid`, row, e.user)
	if h2 := sum(); h2 == h1 {
		t.Error("das Ersetzen geht nicht in das Siegel ein")
	}
	e.refused("festgeschrieben", `UPDATE bm_issues SET superseded_reason = 'anders' WHERE id = $1::uuid`, row)
	e.refused("festgeschrieben", `UPDATE bm_issues SET superseded_at = NULL, superseded_by = NULL, superseded_reason = NULL WHERE id = $1::uuid`, row)

	// versiegelter Tag: keine neue Zeile, auch nicht mit altem Buchungszeitpunkt
	m2 := e.move(part, node, "out", 5, 4, nil)
	e.exec(`INSERT INTO ledger_seals (day, kind, rows, hash) VALUES (pdh_local_day(now()), 'day', 0, '\x00')`)
	e.refused("bereits versiegelt", `INSERT INTO bm_issues (movement_id, kind, part_id, storage_node_id, person_id, qty, created_by, created_at)
		VALUES ($1::uuid, 'issue', $2::uuid, $3::uuid, $4::uuid, 1, $4::uuid, now() + interval '2 days')`, m2, part, node, e.user)
}

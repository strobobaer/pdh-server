//go:build integration

// Kostenstelle einer Zeitbuchung (time_costcenter.go): jede Stufe, alle Vorgangsarten, übergeordnete
// Anlagen; Filter, Liste, Summe, Monats-CSV und Kostenstellen-Seite meinen dieselben Buchungen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestTimeCostCenter ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/internal/modules/timetracking"
)

func TestTimeCostCenterRule(t *testing.T) {
	e := newATEnv(t)
	role := "kstest" + e.sfx
	owner := e.user("ksow", role, false)
	e.warm()

	var centers []string
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM cost_centers WHERE id = ANY($1::uuid[])`, centers)
	})
	cc := func(number string) string {
		id := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, $1, $2::uuid) RETURNING id::text`, number+e.sfx, owner)
		centers = append(centers, id)
		return id
	}
	ccBook, ccAct, ccTop, ccMid, ccRec, ccRecPlant := cc("K1"), cc("K2"), cc("K3"), cc("K4"), cc("K5"), cc("K6")

	top := e.infra("KS Werk ", "", "")
	low := e.infra("KS Linie ", "", top)
	deep := e.infra("KS Station ", "", low)
	mid := e.infra("KS Halle ", "", top) // eigene Kostenstelle: die nächste gewinnt
	midChild := e.infra("KS Zelle ", "", mid)
	bare := e.infra("KS Ohne ", "", "")
	recRoot := e.infra("KS Vorgangswerk ", "", "")
	recPlant := e.infra("KS Vorgangsanlage ", "", recRoot)
	for id, c := range map[string]string{top: ccTop, mid: ccMid, recRoot: ccRecPlant} {
		e.exec(`UPDATE infrastructure SET cost_center_id = $2::uuid WHERE id = $1::uuid`, id, c)
	}

	act := e.id(`INSERT INTO cost_activities (number, name, description, cost_center_id, created_by, sort)
		VALUES ($1, 'KS', '', $2::uuid, $3::uuid, 0) RETURNING id::text`, "A"+e.sfx, ccAct, owner)

	// je Vorgangsart einer mit eigener Kostenstelle und einer ohne (dann zählt die Anlage)
	record := func(kind, infra, costCenter string) string {
		var q string
		switch kind {
		case "fault":
			q = `INSERT INTO faults (title, description, severity, status, created_by, infrastructure_id, cost_center_id)
				VALUES ('KS', '', 'low', 'detected', $1::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid)`
		case "ticket":
			q = `INSERT INTO tickets (title, description, priority, status, created_by, infrastructure_id, cost_center_id)
				VALUES ('KS', '', 'medium', 'open', $1::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid)`
		case "task":
			// Aufgaben haben keine eigene Kostenstelle
			q = `INSERT INTO tasks (title, status, created_by, infrastructure_id)
				VALUES ('KS' || LEFT($3, 0), 'open', $1::uuid, NULLIF($2,'')::uuid)`
		case "maintenance":
			q = `INSERT INTO maintenance_tasks (title, priority, status, due_date, created_by, infrastructure_id, cost_center_id)
				VALUES ('KS', 'low', 'open', now(), $1::uuid, NULLIF($2,'')::uuid, NULLIF($3,'')::uuid)`
		case "project":
			q = `INSERT INTO projects (name, created_by, cost_center_id)
				VALUES ('KS' || $2, $1::uuid, NULLIF($3,'')::uuid)`
		}
		return e.id(q+` RETURNING id::text`, owner, infra, costCenter)
	}

	type booking struct{ name, id, want string }
	var bookings []booking
	n := 0
	start := time.Date(2024, 5, 1, 0, 0, 0, 0, workLocation)
	entry := func(name, refType, refID, infra, activity, costCenter, want string) {
		t.Helper()
		n++
		id := e.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min,
				infrastructure_id, activity_id, cost_center_id)
			VALUES ($1::uuid, $2, COALESCE(NULLIF($3,'')::uuid, gen_random_uuid()), $4, $5, $5::timestamptz + interval '10 minutes', 10,
				NULLIF($6,'')::uuid, NULLIF($7,'')::uuid, NULLIF($8,'')::uuid) RETURNING id::text`,
			owner, refType, refID, name, start.Add(time.Duration(n)*time.Hour), infra, activity, costCenter)
		bookings = append(bookings, booking{name, id, want})
	}
	var records []struct{ kind, id string }
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, owner)
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_activities WHERE id = $1::uuid`, act)
		for _, r := range records {
			table := map[string]string{"ticket": "tickets", "fault": "faults", "task": "tasks",
				"maintenance": "maintenance_tasks", "project": "projects"}[r.kind]
			_, _ = e.pool.Exec(bg, `DELETE FROM `+table+` WHERE id = $1::uuid`, r.id)
		}
	})
	mk := func(kind, infra, costCenter string) string {
		id := record(kind, infra, costCenter)
		records = append(records, struct{ kind, id string }{kind, id})
		return id
	}

	// Stufen 1 bis 3
	ticketAll := mk("ticket", recPlant, ccRec)
	entry("Buchung", "ticket", ticketAll, low, act, ccBook, ccBook)
	entry("Tätigkeit", "ticket", ticketAll, low, act, "", ccAct)
	entry("gebuchte Anlage", "ticket", ticketAll, top, "", "", ccTop)
	entry("übergeordnete", "ticket", ticketAll, low, "", "", ccTop)
	entry("zwei Ebenen höher", "ticket", ticketAll, deep, "", "", ccTop)
	entry("nächste gewinnt", "ticket", ticketAll, midChild, "", "", ccMid)
	// Anlage ohne Kostenstelle → Vorgang
	entry("Anlage ohne, dann Vorgang", "ticket", ticketAll, bare, "", "", ccRec)
	// Stufe 4 und 5 je Vorgangsart
	for _, kind := range []string{"ticket", "fault", "task", "maintenance", "project"} {
		own := ccRec
		if kind == "task" {
			own = ccRecPlant
		}
		entry(kind+": Vorgang", kind, mk(kind, recPlant, ccRec), "", "", "", own)
		want := ccRecPlant // Anlage des Vorgangs, geerbt
		if kind == "project" {
			want = "" // Projekte haben keine Anlage des Vorgangs (timeRefInfra)
		}
		entry(kind+": Anlage des Vorgangs", kind, mk(kind, recPlant, ""), "", "", "", want)
		none := ""
		if kind == "maintenance" { // Wartungsaufträge haben immer eine Anlage
			none = bare
		}
		entry(kind+": nichts", kind, mk(kind, none, ""), "", "", "", "")
	}
	entry("Zeit auf eine Anlage", "production", midChild, midChild, "", "", ccMid)
	entry("Sonstiges", "production", "", "", "", "", "")

	check := map[string][]string{} // Kostenstelle → Buchungen
	for _, b := range bookings {
		var got string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE((`+timeCostCenterSQL+`)::text, '') FROM time_entries te WHERE te.id = $1::uuid`, b.id).Scan(&got))
		if got != b.want {
			t.Errorf("%s: %q, will %q", b.name, got, b.want)
		}
		check[b.want] = append(check[b.want], b.id)
	}

	// dieselbe Vererbung wie bei der Betriebsmittelausgabe
	inv := inventory.NewService(inventory.NewRepository(e.pool))
	for _, id := range []string{top, low, deep, mid, midChild, bare, recRoot, recPlant} {
		want, err := inv.InfraCostCenter(e.ctx, id)
		e.must(err)
		var got string
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(`+infraCostCenterMapSQL+` ->> $1::text, '')`, id).Scan(&got))
		if got != want {
			t.Errorf("Vererbung %s: %q, Ausgabe %q", id, got, want)
		}
	}

	h := &Handler{db: e.pool, rbac: e.rb, infra: infrastructure.NewService(infrastructure.NewRepository(e.pool)),
		time:  timetracking.NewService(timetracking.NewRepository(e.pool)),
		users: users.NewService(users.NewRepository(e.pool), "test", 1)}
	export := func(query string) [][]string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/time?export=monat&von=2024-05-01&bis=2024-05-31&"+query, nil)
		h.TimeTracking(rec, withUser(req, &users.User{ID: owner, Role: users.Role(role)}))
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		return csvRows(t, rec.Body.String())
	}
	csvByNumber := map[string]string{}
	for _, row := range export("") {
		if row[4] != "Summe" && row[1] != "Gesamtsumme" {
			csvByNumber[row[3]] = row[5]
		}
	}

	// Export der Zeitbuchungen: je Buchung „Nummer Name“ derselben Kostenstelle wie Filter und Summe
	ids := make([]string, 0, len(bookings))
	for _, b := range bookings {
		ids = append(ids, b.id)
	}
	labels, err := h.loadTimeCostCenterLabels(e.ctx, ids)
	e.must(err)
	for _, b := range bookings {
		want := ""
		if b.want != "" {
			var number, name string
			e.must(e.pool.QueryRow(e.ctx, `SELECT number, name FROM cost_centers WHERE id = $1::uuid`, b.want).Scan(&number, &name))
			want = number + " " + name
		}
		if labels[b.id] != want {
			t.Errorf("Export-Kostenstelle %s: %q, will %q", b.name, labels[b.id], want)
		}
	}
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/time?export=csv&von=2024-05-01&bis=2024-05-31", nil)
		h.TimeTracking(rec, withUser(req, &users.User{ID: owner, Role: users.Role(role)}))
		if rec.Code != http.StatusOK {
			t.Fatalf("CSV Zeitbuchungen: HTTP %d: %s", rec.Code, rec.Body.String())
		}
		all := csvRows(t, rec.Body.String())
		without, with := 0, 0
		for _, row := range all {
			if row[8] == timeNoCostCenter {
				without++
			} else if strings.Contains(row[8], " ") {
				with++
			}
		}
		if without != len(check[""]) || with != len(bookings)-len(check[""]) {
			t.Errorf("CSV Zeitbuchungen: %d mit, %d ohne Kostenstelle, will %d/%d", with, without, len(bookings)-len(check[""]), len(check[""]))
		}
	}

	yearFrom := time.Date(2024, 1, 1, 0, 0, 0, 0, time.Local)
	rows, err := h.loadCostCenters(e.ctx, nil, false, yearFrom, yearFrom.AddDate(1, 0, 0))
	e.must(err)
	page := map[string]int{}
	for _, c := range rows {
		page[c.ID] = c.Minutes
	}

	day := time.Date(2024, 5, 1, 0, 0, 0, 0, workLocation)
	for i, id := range centers {
		want := len(check[id]) * 10
		f := timeFilter{uid: owner, person: owner, cc: id, from: day, to: day.AddDate(0, 0, 30)}
		list, err := h.loadTimeList(e.ctx, f, 100)
		e.must(err)
		got := map[string]bool{}
		for _, r := range list {
			got[r.e.ID] = true
		}
		for _, b := range check[id] {
			if !got[b] {
				t.Errorf("Filter K%d: Buchung %s fehlt", i+1, b)
			}
		}
		total, _, err := h.timeSums(e.ctx, f)
		e.must(err)
		if len(list) != len(check[id]) || total != want || page[id] != want {
			t.Errorf("K%d: Liste %d/%d, Summe %d, Seite %d, will %d min", i+1, len(list), len(check[id]), total, page[id], want)
		}
		number := "K" + strconv.Itoa(i+1) + e.sfx
		if csvByNumber[number] != decimalHours(want) {
			t.Errorf("CSV K%d: %q, will %q", i+1, csvByNumber[number], decimalHours(want))
		}
	}
	if csvByNumber[""] != decimalHours(len(check[""])*10) {
		t.Errorf("CSV ohne Kostenstelle: %q, will %q", csvByNumber[""], decimalHours(len(check[""])*10))
	}
}

// Jede Vorgangsart der Zeitbuchung, deren Tabelle eine Kostenstelle hat, steht in der Regel.
func TestTimeCostCenterRecordTables(t *testing.T) {
	e := newATEnv(t)
	listed := map[string]bool{}
	for _, k := range timeCostCenterRecords {
		listed[k.table] = true
		if n := e.id(`SELECT COUNT(*)::text FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'cost_center_id'`, k.table); n != "1" {
			t.Errorf("%s ohne cost_center_id", k.table)
		}
	}
	for _, k := range timeRefInfra {
		if k.table == "" || listed[k.table] {
			continue
		}
		if n := e.id(`SELECT COUNT(*)::text FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'cost_center_id'`, k.table); n != "0" {
			t.Errorf("%s (%s) hat eine Kostenstelle und fehlt in timeCostCenterRecords", k.ref, k.table)
		}
	}
}

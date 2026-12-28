//go:build integration

// Zuständige Paket 3, Befunde der Prüfung: Besetzen ohne Verlust, Abwesenheitsgrund nur mit Recht,
// erneute Prüfung unter der Sperre beim Mitmachen.
package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/assignees"
)

func TestVisitStaffKeepsInactiveMain(t *testing.T) {
	f := newCVFx(t)
	zwei := f.second("Bea")
	plan := f.mk("INA", f.infraA, time.Now().AddDate(0, 1, 0), &f.person, nil, nil)
	v := f.visits(plan)[1]
	f.people(assignees.Visit, v.ID, f.person, zwei)
	f.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, f.person)
	staff := func(body string) {
		t.Helper()
		if w := f.postJSON(f.editA, f.roleEditA, f.h.MaintenanceVisitStaffWeb, "/maintenance/visits/"+v.ID+"/staff", v.ID, body); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	group := func() string {
		return f.id(`SELECT COALESCE(assigned_group_id::text, '') FROM maintenance_visits WHERE id = $1::uuid`, v.ID)
	}
	both := f.person + "," + zwei
	for _, body := range []string{`{}`, `{"assigned_to":"","group_id":"` + f.groupA + `"}`, `{"group_id":"` + f.groupA + `"}`, `{"assigned_to":""}`} {
		staff(body)
		if got := f.who(assignees.Visit, v.ID); got != both {
			t.Fatalf("%s: Zuständige %q statt beider", body, got)
		}
	}
	if group() != f.groupA {
		t.Error("Gruppe nicht gespeichert oder ohne Angabe wieder entfernt")
	}
	staff(`{"group_id":""}`)
	if group() != "" || f.who(assignees.Visit, v.ID) != both {
		t.Error("Gruppe entfernen berührt die Personen oder lässt die Gruppe stehen")
	}
	staff(`{"assigned_to":"-"}`)
	if got := f.who(assignees.Visit, v.ID); got != "" {
		t.Errorf("„niemand“: %q", got)
	}
	if w := f.postJSON(f.editA, f.roleEditA, f.h.MaintenanceVisitStaffWeb, "/maintenance/visits/"+v.ID+"/staff", v.ID, `{"assigned_to":"x"}`); w.Code != http.StatusBadRequest {
		t.Errorf("ungültige Person: %d", w.Code)
	}
}

// W3: Der Grund einer Abwesenheit ist nur mit dem Recht „alle Abwesenheiten sehen“ oder bei sich selbst zu lesen.
func TestPlannerAbsenceReasonNeedsRight(t *testing.T) {
	f := newCVFx(t)
	base := dueWorkday(t, f.pool, time.Date(time.Now().Year(), time.Now().Month()+2, 12, 0, 0, 0, 0, time.Local))
	f.taskOf("KRANK", time.Date(base.Year(), base.Month(), base.Day(), 10, 0, 0, 0, time.Local), f.person)
	f.exec(`INSERT INTO absences (user_id, type, status, start_date, end_date, days, note) VALUES ($1::uuid, 'sick', 'approved', $2, $2, 1, '')`, f.person, base.Format(dayISO))
	t.Cleanup(func() { f.pool.Exec(context.Background(), `DELETE FROM absences WHERE user_id = $1::uuid`, f.person) })
	seesAll := f.role("vf_cvabs", map[string]string{"maintenance.view": "", "absences.view_all": ""})
	boss := f.user("vf_cvabs", seesAll)
	warn := func(uid, role string) string {
		t.Helper()
		d := f.h.maintTab(f.asUser(uid, role, "/planner?tab=maintenance&month="+base.Format("2006-01")))
		for _, w := range d.Weeks {
			for _, day := range w {
				for _, it := range day.Items {
					if strings.Contains(it.Title, "KRANK "+f.sfx) {
						return it.Warn
					}
				}
			}
		}
		t.Fatal("Auftrag fehlt im Planer")
		return ""
	}
	label := absenceTypeLabels["sick"]
	if got := warn(f.viewAll, f.roleView); !strings.Contains(got, "ist abwesend") || strings.Contains(got, label) {
		t.Errorf("ohne Recht: %q", got)
	}
	if got := warn(boss, seesAll); !strings.Contains(got, label) {
		t.Errorf("mit Recht: %q", got)
	}
	if got := warn(f.person, f.roleView); !strings.Contains(got, label) {
		t.Errorf("eigene Abwesenheit: %q", got)
	}
}

// W4: Zwischen Prüfung und Sperre geändert – beim zweiten Blick unter der Sperre zählt der neue Stand.
func TestAppWorkJoinRechecksUnderLock(t *testing.T) {
	e := newAppActEnv(t)
	t.Cleanup(func() { recordAfterCheck = func() {} })
	deptA, deptB := e.dept("JA"), e.dept("JB")
	plantA, plantB, plantC := e.atEnv.infra("JPA ", deptA, ""), e.atEnv.infra("JPB ", deptB, ""), e.atEnv.infra("JPC ", deptA, "")
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "JP "+e.sfx, e.other)
	e.exec(`UPDATE infrastructure SET construction_project_id = $2::uuid, construction_since = now() WHERE id = $1::uuid`, plantC, project)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, plantC)
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	e.grant(e.uid, "faults.edit", deptA, true)
	e.warm()
	e.h.forgetConstruction()

	for name, c := range map[string]struct {
		change string
		args   func(id string) []any
		status int
		code   string
	}{
		"abgeschlossen": {`UPDATE faults SET status = 'resolved' WHERE id = $1::uuid`, func(id string) []any { return []any{id} }, 409, "app_conflict"},
		"andere Anlage": {`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, func(id string) []any { return []any{id, plantB} }, 403, "app_no_permission"},
		"Anlage im Bau": {`UPDATE faults SET infrastructure_id = $2::uuid WHERE id = $1::uuid`, func(id string) []any { return []any{id, plantC} }, 403, "app_no_permission"},
		"Recht entzogen": {`UPDATE user_permissions SET granted = false, department_id = NULL WHERE user_id = $1::uuid
			AND permission_id = (SELECT id FROM permissions WHERE key = 'faults.edit')`, func(string) []any { return []any{e.uid} }, 403, "app_no_permission"},
	} {
		for _, op := range []string{"join", "start"} {
			if op == "start" && name == "Recht entzogen" {
				continue // ein freier Vorgang gehört allen, die ihn sehen – das Bearbeiten-Recht ist nicht nötig
			}
			t.Run(name+"/"+op, func(t *testing.T) {
				e.t = t
				e.exec(`UPDATE user_permissions SET granted = true, department_id = $2::uuid WHERE user_id = $1::uuid
					AND permission_id = (SELECT id FROM permissions WHERE key = 'faults.edit')`, e.uid, deptA)
				e.warm()
				id := e.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
					e.title("Wettlauf"), plantA, e.other)
				want := ""
				if op == "join" {
					want = e.other
					_, err := assignees.Save(e.ctx, e.pool, assignees.Fault, id, []string{e.other}, e.other)
					e.must(err)
				}
				changed := false
				recordAfterCheck = func() {
					if !changed { // einmal: genau zwischen Prüfung und Sperre
						changed = true
						e.exec(c.change, c.args(id)...)
					}
				}
				rec, m := e.post("/api/app/v1/work/fault/"+id+"/"+op, nil, "")
				if !changed {
					t.Fatal("Haltepunkt nicht erreicht")
				}
				if name == "andere Anlage" && op == "start" {
					// Sicht überall: ein freier Vorgang darf auch dort angenommen werden
					if rec.Code != 200 {
						t.Fatalf("%d %s", rec.Code, rec.Body)
					}
					return
				}
				e.wantCode(rec, m, c.status, c.code)
				ids, err := assignees.List(e.ctx, e.pool, assignees.Fault, id)
				e.must(err)
				if got := strings.Join(ids, ","); got != want {
					t.Errorf("trotz Ablehnung eingetragen: %q", got)
				}
				if st := e.id(`SELECT status::text FROM faults WHERE id = $1::uuid`, id); st == "in_progress" {
					t.Error("trotz Ablehnung begonnen")
				}
			})
		}
	}

	// ändert sich der Vorgang nur nebenbei, klappt es beim zweiten Anlauf; hört es nicht auf, wird abgebrochen
	e.t = t
	e.warm()
	busy := func(times int) (int, string) {
		e.exec(`UPDATE user_permissions SET granted = true, department_id = NULL WHERE user_id = $1::uuid AND permission_id = (SELECT id FROM permissions WHERE key = 'faults.edit')`, e.uid)
		e.warm()
		id := e.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
			e.title("Nebenbei"), plantA, e.other)
		_, err := assignees.Save(e.ctx, e.pool, assignees.Fault, id, []string{e.other}, e.other)
		e.must(err)
		n := 0
		recordAfterCheck = func() {
			if n++; n <= times {
				e.exec(`UPDATE faults SET updated_at = now() WHERE id = $1::uuid`, id)
			}
		}
		rec, _ := e.post("/api/app/v1/work/fault/"+id+"/join", nil, "")
		ids, err := assignees.List(e.ctx, e.pool, assignees.Fault, id)
		e.must(err)
		return rec.Code, strings.Join(ids, ",")
	}
	if code, who := busy(1); code != 200 || who != e.other+","+e.uid {
		t.Errorf("einmal nebenbei geändert: %d %s", code, who)
	}
	if code, who := busy(99); code != 409 || who != e.other {
		t.Errorf("dauernd geändert: %d %s", code, who)
	}
}

// K5: Teams – die Konten aller Empfänger in einer Abfrage, in der Reihenfolge der Zuständigen.
func TestTeamsRecipientsOneQuery(t *testing.T) {
	e := newAppActEnv(t)
	tenant := "t" + e.sfx
	e.h.ConfigureMicrosoft(MicrosoftOAuthConfig{TenantID: tenant})
	off := e.user("teamsaus", "worker", false)
	for uid, on := range map[string]bool{e.uid: true, e.other: true, off: false} {
		e.exec(`INSERT INTO microsoft_directory_users (tenant_id, microsoft_user_id, pdh_user_id, email, account_enabled) VALUES ($1, 'ms-' || $2::text, $2::uuid, '', $3)`, tenant, uid, on)
	}
	got, err := e.h.microsoftGraphUserIDs(e.ctx, []string{e.uid, off, e.other})
	e.must(err)
	if strings.Join(got, ",") != "ms-"+e.uid+",ms-"+e.other {
		t.Errorf("Empfänger: %v", got)
	}
}

// W4: eine Verbindung reicht – unter der Sperre wird keine zweite aus dem Vorrat geholt.
func TestJoinRecordSingleConnection(t *testing.T) {
	e := newAppActEnv(t)
	cfg := e.pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(e.ctx, cfg)
	e.must(err)
	t.Cleanup(one.Close)
	h := &Handler{db: one, rbac: e.rb}
	e.grant(e.uid, "faults.edit", "", true)
	e.warm()
	id := e.id(`INSERT INTO faults (title, severity, status, infrastructure_id, created_by) VALUES ($1, 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`,
		e.title("Eine"), e.infra, e.other)
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	may := func(context.Context) error { return nil }
	e.must(h.joinRecord(ctx, assignees.Fault, "faults", id, e.uid, e.uid, true, may))
	e.must(h.joinRecord(ctx, assignees.Fault, "faults", id, e.uid, e.uid, false, may))
}

// W4: Am Terminal wird nur zuständig, wer den Vorgang nach dem Start noch übernehmen darf.
func TestTerminalTakerRechecked(t *testing.T) {
	z := newWeiterEnv(t)
	t.Cleanup(func() { recordAfterCheck = func() {} })
	a := z.gehtVomVorgang(z.anna, attGehen)
	_, err := assignees.Save(z.e.ctx, z.e.pool, assignees.Fault, z.fault, []string{z.anna}, z.anna)
	z.e.must(err)
	z.pdhEnv.card(z.vgEnv.card)
	recordAfterCheck = func() { z.e.exec(`UPDATE faults SET status = 'resolved' WHERE id = $1::uuid`, z.fault) }
	if rec := z.weiter(url.Values{"jti": {a.Jti}, "antwort": {"uebernehmen"}, "sel": {"fault:" + z.fault}}); tcNotice(rec) != "weiter_ok" {
		t.Fatalf("übernehmen: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	ids, err := assignees.List(z.e.ctx, z.e.pool, assignees.Fault, z.fault)
	z.e.must(err)
	if strings.Join(ids, ",") != z.anna {
		t.Errorf("abgeschlossen und trotzdem zuständig: %v", ids)
	}
}

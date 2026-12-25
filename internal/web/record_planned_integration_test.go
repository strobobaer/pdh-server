//go:build integration

// Kennzeichen „geplant in produktionsfreier Zeit“ (record_planned.go, Migration 463): Rechte je Abteilung über die
// Kette wie im Programm, Verlauf, Archivsperre, Zählung in den Auswertungen, Rechtevergabe der Migration.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestPlanned ./internal/web/
package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type plEnv struct {
	*matEnv
	web http.Handler
}

func newPLEnv(t *testing.T) *plEnv {
	e := &plEnv{matEnv: newMatEnv(t)}
	r := chi.NewRouter()
	r.Use(NonCanonicalUUIDPathMiddleware, e.h.PermissionGateMiddleware, e.h.ArchivedWriteGuard)
	r.With(e.h.authMiddleware, e.h.DepartmentScopeMiddleware).Post("/records/{refType}/{id}/planned", e.h.RecordPlannedWeb)
	e.web = r
	return e
}

func (e *plEnv) set(uid, kind, id, on string) int {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/records/"+kind+"/"+id+"/planned?on="+on, nil)
	req.Header.Set("Accept", "application/json")
	if uid != "" {
		req.AddCookie(e.cookie(uid))
	}
	w := httptest.NewRecorder()
	e.web.ServeHTTP(w, req)
	return w.Code
}

func (e *plEnv) flag(table, id string) (on bool) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT planned_offhours FROM `+table+` WHERE id = $1::uuid`, id).Scan(&on))
	return
}

func TestPlannedRightsAndHistory(t *testing.T) {
	e := newPLEnv(t)
	plantA := e.plant("PL-A ", e.dA)
	for _, k := range []matKind{matKinds[0], matKinds[1], matKinds[2]} {
		none := e.person("pln" + k.typ)
		editor := e.person("ple"+k.typ, k.typ+"s.edit@"+e.dA) // Bearbeiten allein reicht nicht
		foreign := e.person("plf"+k.typ, k.typ+"s.planned@"+e.dB, k.typ+"s.view@"+e.dB)
		planner := e.person("plp"+k.typ, k.typ+"s.planned@"+e.dA, k.typ+"s.view@"+e.dA)
		e.warm()
		id := e.record(k, plantA, "")
		for name, uid := range map[string]string{"ohne Recht": none, "nur Bearbeiten": editor, "fremde Abteilung": foreign, "ohne Anmeldung": ""} {
			if code := e.set(uid, k.typ, id, "1"); code == http.StatusOK || code == http.StatusSeeOther {
				t.Errorf("%s/%s: HTTP %d", k.typ, name, code)
			}
		}
		if e.flag(k.table, id) {
			t.Fatalf("%s: trotz Ablehnung gesetzt", k.typ)
		}
		if code := e.set(planner, k.typ, id, "x"); code != http.StatusBadRequest {
			t.Errorf("%s ungültig: HTTP %d", k.typ, code)
		}
		for _, on := range []string{"1", "1", "0"} {
			if code := e.set(planner, k.typ, id, on); code != http.StatusOK {
				t.Fatalf("%s on=%s: HTTP %d", k.typ, on, code)
			}
			if e.flag(k.table, id) != (on == "1") {
				t.Errorf("%s on=%s: Spalte falsch", k.typ, on)
			}
		}
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND field_name = 'planned_offhours' AND created_by = $3::uuid`, k.typ, id, planner).Scan(&n))
		if n != 2 { // das zweite Setzen ändert nichts
			t.Errorf("%s: %d Verlaufseinträge, erwartet 2", k.typ, n)
		}
		// Archiviert: nur lesen
		e.exec(`UPDATE `+k.table+` SET status = 'resolved', resolved_at = now(), archived_at = now() WHERE id = $1::uuid`, id)
		if code := e.set(planner, k.typ, id, "1"); code != http.StatusLocked {
			t.Errorf("%s archiviert: HTTP %d", k.typ, code)
		}
		if err := e.h.setPlanned(e.ctx, k.typ, id, true, planner); err != errPlannedArchived {
			t.Errorf("%s archiviert (Transaktion): %v", k.typ, err)
		}
		if e.flag(k.table, id) {
			t.Errorf("%s: archiviert geändert", k.typ)
		}
	}
	for _, kind := range []string{"fault", "ticket", "task"} {
		if _, perm, ref, _, ok := matchGate("POST", "/records/"+kind+"/11111111-1111-1111-1111-111111111111/planned"); !ok || perm != kind+"s.planned" || ref != kind {
			t.Errorf("gateRules %s: %q %q %v", kind, perm, ref, ok)
		}
	}
}

// plannedNumbers: die abteilungsweiten Zahlen. Die Labor-Datenbank kann Altbestand enthalten, der Test rechnet
// deshalb mit der Differenz.
func (e *plEnv) plannedNumbers(uid string) map[string]int {
	e.t.Helper()
	out := map[string]int{}
	all := func(string) bool { return true }
	geplant := regexp.MustCompile(`(\d+) geplant`)
	for name, load := range map[string]func() (any, error){
		"stat fault":  func() (any, error) { return loadStatFaults(e.h, e.ctx, uid, WidgetInstance{}, all) },
		"stat ticket": func() (any, error) { return loadStatTickets(e.h, e.ctx, uid, WidgetInstance{}, all) },
	} {
		got, err := load()
		e.must(err)
		d := got.(statData)
		out[name], _ = strconv.Atoi(d.Value)
		if m := geplant.FindStringSubmatch(d.Sub); m != nil {
			out[name+" geplant"], _ = strconv.Atoi(m[1])
		}
	}
	got, err := loadChartTrend(e.h, e.ctx, uid, WidgetInstance{}, all)
	e.must(err)
	tr := got.(trendData)
	out["verlauf fault"], out["verlauf ticket"], out["verlauf geplant"] = tr.SumFaults, tr.SumTickets, tr.SumPlanned
	for _, key := range []string{"fault", "ticket"} {
		k := workKinds[key]
		a := e.h.buildWorkArea(e.req("GET", k.Base+"?tab=dashboard", uid, nil), k, "")
		for _, c := range a.Dash.KPIs {
			out[key+" "+strings.TrimRight(c.Label, " 0123456789")], _ = strconv.Atoi(c.Value)
		}
	}
	return out
}

// Gekennzeichnete zählen in den Kennzahlen nicht als Störung, sondern getrennt.
func TestPlannedCounting(t *testing.T) {
	e := newPLEnv(t)
	plant := e.plant("PL-Z ", e.dA)
	u := e.person("plz", "faults.view@"+e.dA, "tickets.view@"+e.dA)
	e.warm()
	before := e.plannedNumbers(u)
	for _, k := range []matKind{matKinds[0], matKinds[1]} {
		e.record(k, plant, "")
		p := e.record(k, plant, "")
		e.exec(`UPDATE `+k.table+` SET planned_offhours = true WHERE id = $1::uuid`, p)
	}
	ctx := e.ctx
	after := e.plannedNumbers(u)
	want := map[string]int{"verlauf geplant": 2}
	for _, key := range []string{"fault", "ticket"} {
		for _, name := range []string{"stat " + key, "stat " + key + " geplant", "verlauf " + key, key + " Offen", key + " Angelegt", key + " Geplant (produktionsfrei)"} {
			want[name] = 1
		}
	}
	for name, n := range want {
		if after[name]-before[name] != n {
			t.Errorf("%s: %d → %d, erwartet +%d", name, before[name], after[name], n)
		}
	}
	for _, kind := range []string{slideKindStatsFaults, slideKindStatsTickets} {
		st, err := e.h.slideStats(ctx, kind, 7, []string{plant})
		e.must(err)
		nums := map[string]string{}
		for _, n := range st.Numbers {
			nums[n.Label] = n.Value
		}
		name := map[string]string{slideKindStatsFaults: "Offene Störungen", slideKindStatsTickets: "Offene Tickets"}[kind]
		if nums[name] != "1" || nums["Geplant offen (produktionsfrei)"] != "1" || nums["Neu (7 Tage)"] != "1" {
			t.Errorf("Folie %s: %v", kind, nums)
		}
	}
	w := e.h.watchStatsFor(ctx, []string{plant}, constructionSight{})[plant]
	if w.Faults != 1 || w.Tickets != 1 || w.Planned != 2 {
		t.Errorf("Schnellübersicht: %+v", w)
	}
	info, err := e.h.loadTerminalInfo(ctx, constructionSight{}, plant, true, true)
	e.must(err)
	if info.FaultsTotal != 1 || len(info.Faults) != 2 || openItems(info.Faults) != 1 {
		t.Errorf("Terminal: %d von %d", info.FaultsTotal, len(info.Faults))
	}

	// Liste: Kennzeichen an der Karte, eigener Filter
	for _, key := range []string{"fault", "ticket"} {
		k := workKinds[key]
		a := e.h.buildWorkArea(e.req("GET", k.Base+"?tab=items&chip=offhours&infra="+plant, u, nil), k, "")
		if len(a.Items) != 1 || !a.Items[0].Planned {
			t.Errorf("%s Filter geplant: %d", key, len(a.Items))
		}
	}
}

// Migration 463: wer die Art bearbeiten darf, bekommt das Kennzeichen-Recht in derselben Abteilung.
func TestPlannedMigrationGrants(t *testing.T) {
	e := newPLEnv(t)
	sql, err := os.ReadFile("../../migrations/463_planned_offhours.up.sql")
	e.must(err)
	role := func(key, perm, dept string) string {
		id := e.id(`INSERT INTO roles (key, label) VALUES ($1, $1) RETURNING id::text`, key+e.sfx)
		e.t.Cleanup(func() { e.pool.Exec(e.ctx, `DELETE FROM roles WHERE id = $1::uuid`, id) })
		e.exec(`INSERT INTO role_permissions (role_id, permission_id, department_id) SELECT $1::uuid, id, NULLIF($3,'')::uuid FROM permissions WHERE key = $2`, id, perm, dept)
		return id
	}
	edit := role("plmed", "faults.edit", e.dA)
	admin := role("plmad", "tickets.admin", "")
	view := role("plmvi", "tasks.view", "")
	denied := e.person("plmdeny")
	allowed := e.person("plmallow", "tasks.edit@"+e.dB)
	e.exec(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, id, false FROM permissions WHERE key = 'faults.edit'`, denied)
	for i := 0; i < 2; i++ { // wiederholbar; nur der Rechte-Teil (ALTER TABLE sperrt neben den Hintergrundläufen)
		_, err = e.pool.Exec(e.ctx, string(sql)[strings.Index(string(sql), "INSERT INTO permissions"):])
		e.must(err)
	}
	roleGrant := func(id string) (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(p.key || '@' || COALESCE(rp.department_id::text, ''), ','), '') FROM role_permissions rp
			JOIN permissions p ON p.id = rp.permission_id WHERE rp.role_id = $1::uuid AND p.key LIKE '%.planned'`, id).Scan(&s))
		return s
	}
	for id, want := range map[string]string{edit: "faults.planned@" + e.dA, admin: "tickets.planned@", view: ""} {
		if got := roleGrant(id); got != want {
			t.Errorf("Rolle: %q, erwartet %q", got, want)
		}
	}
	userGrant := func(uid string) (s string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(string_agg(p.key || '=' || up.granted::text || '@' || COALESCE(up.department_id::text, ''), ','), '') FROM user_permissions up
			JOIN permissions p ON p.id = up.permission_id WHERE up.user_id = $1::uuid AND p.key LIKE '%.planned'`, uid).Scan(&s))
		return s
	}
	if got := userGrant(denied); got != "faults.planned=false@" {
		t.Errorf("Verbot: %q", got)
	}
	if got := userGrant(allowed); got != "tasks.planned=true@"+e.dB {
		t.Errorf("Einzelrecht: %q", got)
	}
	var sys int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
		WHERE r.key IN ('terminal', 'bildschirmschoner') AND p.key LIKE '%.planned'`).Scan(&sys))
	if sys != 0 {
		t.Errorf("Systemrollen: %d", sys)
	}
}

// Der Abgleich mit Fremdsystemen schreibt das Kennzeichen nie.
func TestPlannedUntouchedBySync(t *testing.T) {
	files, err := os.ReadDir("../modules/extsync")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile("../modules/extsync/" + f.Name())
		if err == nil && strings.Contains(string(b), "planned_offhours") {
			t.Errorf("%s: schreibt oder liest das Kennzeichen", f.Name())
		}
	}
}

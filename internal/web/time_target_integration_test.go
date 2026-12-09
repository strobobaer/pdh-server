//go:build integration

// Zeiten an Anlage, IT-Gerät und Vorgang (0.82.143): Summen und Sicht der Einzelbuchungen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestTimeTarget ./internal/web/
package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/timetracking"
)

type ttEnv struct {
	*atEnv
	role                          string
	owner, other, lead, boss, adm string
	deptA                         string
	linie, presse, fremd          string
	fault, itAsset                string
	h                             *Handler
}

func newTTEnv(t *testing.T) *ttEnv {
	e := newATEnv(t)
	x := &ttEnv{atEnv: e, role: "ttrole" + e.sfx}
	x.deptA = e.dept("TTA")
	x.owner = e.user("ttow", x.role, false)
	x.other = e.user("ttot", x.role, false) // darf die Anlage sehen, aber nicht fremde Zeiten
	x.lead = e.user("ttle", x.role, false)  // Zeiten aller in A
	x.boss = e.user("ttbo", x.role, false)  // Zeiten aller überall
	x.adm = e.user("ttad", x.role, false)   // timetracking.admin
	for _, u := range []string{x.owner, x.other, x.lead, x.boss, x.adm} {
		e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, u, x.deptA)
		e.grant(u, "infrastructure.view", "", true)
		e.grant(u, "faults.view", "", true)
		e.grant(u, "it.view", "", true)
	}
	e.grant(x.lead, "timetracking.view_all", x.deptA, true)
	e.grant(x.boss, "timetracking.view_all", "", true)
	e.grant(x.adm, "timetracking.admin", "", true)
	x.linie = e.infra("TT Linie ", x.deptA, "")
	x.presse = e.infra("TT Presse ", "", x.linie)
	x.fremd = e.infra("TT Fremd ", "", "")
	x.fault = e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, "TT Stoerung "+e.sfx, x.presse, x.owner)
	x.itAsset = e.id(`INSERT INTO it_assets (name, type, status, created_by, infrastructure_id) VALUES ($1, 'server', 'active', $2::uuid, $3::uuid) RETURNING id::text`,
		"TT IT "+e.sfx, x.owner, x.presse)
	t.Cleanup(func() {
		bg := context.Background()
		for _, u := range []string{x.owner, x.other, x.lead, x.boss, x.adm} {
			_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE user_id = $1::uuid`, u)
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM it_assets WHERE id = $1::uuid`, x.itAsset)
		_, _ = e.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, x.fault)
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, x.linie)
	})
	e.warm()
	x.h = x.newH()
	return x
}

func (x *ttEnv) newH() *Handler {
	return &Handler{db: x.pool, rbac: x.rb, infra: infrastructure.NewService(infrastructure.NewRepository(x.pool)),
		time:  timetracking.NewService(timetracking.NewRepository(x.pool)),
		users: users.NewService(users.NewRepository(x.pool), "test", 1), tmpl: loadTestTemplates(x.t)}
}

// book: beendete Buchung von 30 Minuten (pending/running wie angegeben).
func (x *ttEnv) book(user, refType, refID, infra, itAsset, targetKind, ago string, running, pending bool) string {
	return x.id(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, it_asset_id, target_kind, pending)
		VALUES ($1::uuid, $2::time_ref_type, $3::uuid, 'TT', NOW() - $4::interval,
		        CASE WHEN $5 THEN NULL ELSE NOW() - $4::interval + interval '30 minutes' END, CASE WHEN $5 THEN NULL ELSE 30 END,
		        NULLIF($6,'')::uuid, NULLIF($7,'')::uuid, NULLIF($8,''), $9) RETURNING id::text`,
		user, refType, refID, ago, running, infra, itAsset, targetKind, pending)
}

func (x *ttEnv) req(h *Handler, uid, kind, id, query, suffix string) (*httptest.ResponseRecorder, *http.Request) {
	u := &users.User{ID: uid, Role: users.Role(x.role)}
	r := withUser(httptest.NewRequest(http.MethodGet, "/time/ziel/"+kind+"/"+id+suffix+"?"+query, nil), u)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("kind", kind)
	rc.URLParams.Add("id", id)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	return httptest.NewRecorder(), r
}

// sums: Summe, Zahl und Personenzahl des Ziels aus der Zielbedingung (ohne Personensicht).
func (x *ttEnv) sums(h *Handler, uid, kind, id, query string) timeTargetSums {
	x.t.Helper()
	_, r := x.req(h, uid, kind, id, query, "")
	tg, ok := parseTimeTarget(kind, id, r.URL.Query())
	if !ok {
		x.t.Fatal("Ziel nicht lesbar")
	}
	var args []any
	conds, err := h.timeTargetConds(x.ctx, nil, r, tg, &args)
	x.must(err)
	conds = append(conds, timeTargetRangeConds(parseTimeTargetRange(r.URL.Query(), listToday()), &args)...)
	s, err := h.loadTimeTargetSums(x.ctx, x.pool, tg, conds, args)
	x.must(err)
	return s
}

func (x *ttEnv) page(h *Handler, uid, kind, id, query string) (int, string) {
	rec, r := x.req(h, uid, kind, id, query, "")
	h.TimeTargetWeb(rec, r)
	return rec.Code, rec.Body.String()
}

func TestTimeTargetSumsRecordWithoutOwnInfra(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "fault", x.fault, "", "", "", "5 hours", false, false) // Vorgang ohne eigene Anlage
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "4 hours", false, false)
	s := x.sums(x.h, x.boss, "infra", x.presse, "range=all")
	if s.Min != 60 || s.Count != 2 {
		t.Fatalf("Anlage: %d min, %d Buchungen, erwartet 60/2", s.Min, s.Count)
	}
	f := x.sums(x.h, x.boss, "fault", x.fault, "range=all")
	if f.Min < 30 {
		t.Fatalf("Vorgang: %d min", f.Min)
	}
}

func TestTimeTargetSumsITNotDoubled(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.itAsset, x.presse, x.itAsset, "it_asset", "3 hours", false, false)
	if s := x.sums(x.h, x.boss, "infra", x.presse, "range=all"); s.Min != 30 || s.Count != 1 {
		t.Fatalf("Anlage: %d/%d, erwartet 30/1", s.Min, s.Count)
	}
	if s := x.sums(x.h, x.boss, "it", x.itAsset, "range=all"); s.Min != 30 {
		t.Fatalf("IT: %d min", s.Min)
	}
}

func TestTimeTargetSumsOtherNotCounted(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "other", "3 hours", false, false)
	if s := x.sums(x.h, x.boss, "infra", x.presse, "range=all"); s.Min != 0 || s.Count != 0 {
		t.Fatalf("Sonstiges darf nie zählen: %d/%d", s.Min, s.Count)
	}
}

func TestTimeTargetSumsSubtree(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	if s := x.sums(x.h, x.boss, "infra", x.linie, "range=all&filtered=1"); s.Min != 0 {
		t.Fatalf("ohne Unteranlagen: %d min", s.Min)
	}
	if s := x.sums(x.h, x.boss, "infra", x.linie, "range=all&children=1"); s.Min != 30 {
		t.Fatalf("mit Unteranlagen: %d min", s.Min)
	}
}

func TestTimeTargetSumsRunningPendingNotInSum(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "2 hours", false, true)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "10 minutes", true, false)
	s := x.sums(x.h, x.boss, "infra", x.presse, "range=all")
	if s.Min != 30 || s.Count != 1 || s.Running != 1 || s.Pending != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestTimeTargetForbiddenWithoutView(t *testing.T) {
	x := newTTEnv(t)
	nobody := x.user("ttno", "tt-none"+x.sfx, false)
	if code, _ := x.page(x.h, nobody, "infra", x.presse, "range=all"); code != http.StatusForbidden {
		t.Fatalf("ohne Recht: HTTP %d", code)
	}
}

func TestTimeTargetPrivacyNoOthers(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	code, body := x.page(x.h, x.other, "infra", x.presse, "range=all")
	if code != http.StatusOK {
		t.Fatalf("HTTP %d", code)
	}
	if !strings.Contains(body, "30") && !strings.Contains(body, "30min") {
		t.Logf("Summe nicht im Text gefunden (Format)")
	}
	rec, r := x.req(x.h, x.other, "infra", x.presse, "range=all", "/csv")
	x.h.TimeTargetCSV(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("CSV HTTP %d", rec.Code)
	}
	if n := len(csvRows(t, rec.Body.String())); n != 0 {
		t.Fatalf("fremde Buchung sichtbar: %d Zeilen", n)
	}
	rec, r = x.req(x.h, x.owner, "infra", x.presse, "range=all", "/csv")
	x.h.TimeTargetCSV(rec, r)
	if n := len(csvRows(t, rec.Body.String())); n != 1 {
		t.Fatalf("eigene Buchung fehlt: %d Zeilen", n)
	}
}

func csvCount(t *testing.T, x *ttEnv, h *Handler, uid, kind, id string) int {
	t.Helper()
	rec, r := x.req(h, uid, kind, id, "range=all&children=1", "/csv")
	h.TimeTargetCSV(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("CSV HTTP %d", rec.Code)
	}
	return len(csvRows(t, rec.Body.String()))
}

func TestTimeTargetViewAllDepartment(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	if n := csvCount(t, x, x.h, x.lead, "infra", x.linie); n != 1 {
		t.Fatalf("Teamleitung (Abteilung A): %d Zeilen, erwartet 1", n)
	}
}

func TestTimeTargetSuperiorSeesSubordinates(t *testing.T) {
	x := newTTEnv(t)
	x.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, x.owner, x.other)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	if n := csvCount(t, x, x.h, x.other, "infra", x.linie); n != 1 {
		t.Fatalf("Vorgesetzter: %d Zeilen, erwartet 1", n)
	}
}

func TestTimeTargetAdminSeesAll(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	if n := csvCount(t, x, x.h, x.adm, "infra", x.linie); n != 1 {
		t.Fatalf("timetracking.admin: %d Zeilen, erwartet 1", n)
	}
	if n := csvCount(t, x, x.h, x.boss, "infra", x.linie); n != 1 {
		t.Fatalf("view_all überall: %d Zeilen, erwartet 1", n)
	}
}

func TestTimeTargetConstructionLock(t *testing.T) {
	x := newTTEnv(t)
	project := x.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "TT P "+x.sfx, x.owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = x.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, x.linie)
		_, _ = x.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	x.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, x.linie)
	if code, _ := x.page(x.h, x.boss, "infra", x.linie, "range=all"); code != http.StatusForbidden {
		t.Fatalf("Anlage im Bau, kein Mitglied: HTTP %d, erwartet 403", code)
	}
	x.exec(`INSERT INTO project_members (project_id, user_id) VALUES ($1::uuid, $2::uuid)`, project, x.boss)
	t.Cleanup(func() {
		_, _ = x.pool.Exec(context.Background(), `DELETE FROM project_members WHERE project_id = $1::uuid`, project)
	})
	if n := csvCount(t, x, x.h, x.boss, "infra", x.linie); n != 1 {
		t.Fatalf("Mitglied: %d Zeilen, erwartet 1", n)
	}
}

func TestTimeTargetDBErrorFailsClosed(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	hb := x.newH()
	hb.construction = &constructionCache{load: func(context.Context) (*constructionSnapshot, error) { return nil, errors.New("kaputt") }}
	code, body := x.page(hb, x.boss, "infra", x.linie, "range=all&children=1")
	if code == http.StatusOK && !strings.Contains(body, "tt-") {
		t.Fatalf("HTTP %d ohne Fragment", code)
	}
	if code == http.StatusOK {
		// Ladefehler: nie eine fremde Zeile zeigen
		rec, r := x.req(hb, x.boss, "infra", x.linie, "range=all&children=1", "/csv")
		hb.TimeTargetCSV(rec, r)
		if rec.Code == http.StatusOK && len(csvRows(t, rec.Body.String())) > 0 {
			t.Fatalf("Ladefehler zeigt fremde Buchungen")
		}
	}
}

func TestTimeTargetCSVOnlyVisible(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	x.book(x.other, "production", x.fault, x.presse, "", "plant", "2 hours", false, false)
	if n := csvCount(t, x, x.h, x.other, "infra", x.presse); n != 1 {
		t.Fatalf("eigene Zeile: %d, erwartet 1", n)
	}
	if n := csvCount(t, x, x.h, x.boss, "infra", x.presse); n != 2 {
		t.Fatalf("view_all: %d, erwartet 2", n)
	}
}

func TestTimeTargetSumEqualsRowsPlusRest(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	x.book(x.other, "production", x.fault, x.presse, "", "plant", "2 hours", false, false)
	x.exec(`UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, x.other, x.lead) // lead sieht other als Untergebenen
	s := x.sums(x.h, x.lead, "infra", x.presse, "range=all")
	if s.Min != 60 {
		t.Fatalf("Summe %d, erwartet 60", s.Min)
	}
	_, r := x.req(x.h, x.lead, "infra", x.presse, "range=all", "")
	var f timeFilter
	x.must(x.h.timeScope(r, &f))
	tg, _ := parseTimeTarget("infra", x.presse, r.URL.Query())
	people, rest, err := x.h.loadTimeTargetPeople(x.ctx, x.pool, f, tg, parseTimeTargetRange(r.URL.Query(), listToday()), r, s.Min)
	x.must(err)
	sum := rest
	for _, p := range people {
		sum += p.Min
	}
	if sum != s.Min {
		t.Fatalf("Personen %d + Rest = %d, Summe %d", sum-rest, sum, s.Min)
	}
}

// --- /time: Anlagenfilter und neue Filter (it, vorgang, typgruppe) ---

func (x *ttEnv) listIDs(uid, query string) map[string]bool {
	x.t.Helper()
	u := &users.User{ID: uid, Role: users.Role(x.role)}
	req := withUser(httptest.NewRequest(http.MethodGet, "/time?"+query, nil), u)
	f := timeFilterFrom(req.URL.Query(), x.h.infraTreeRaw(x.ctx))
	x.must(x.h.timeScope(req, &f))
	rows, err := x.h.loadTimeList(x.ctx, f, 2000)
	x.must(err)
	out := map[string]bool{}
	for _, r := range rows {
		out[r.e.ID] = true
	}
	return out
}

func timeListRange() string {
	today := listToday()
	return "von=" + today.AddDate(0, 0, -2).Format("2006-01-02") + "&bis=" + today.Format("2006-01-02")
}

func TestTimeListInfraFilterIncludesRecordTimes(t *testing.T) {
	x := newTTEnv(t)
	rec := x.book(x.owner, "fault", x.fault, "", "", "", "5 hours", false, false) // ohne eigene Anlage, Vorgang an der Presse
	own := x.book(x.owner, "production", x.fault, x.presse, "", "plant", "4 hours", false, false)
	got := x.listIDs(x.boss, timeListRange()+"&anlage="+x.presse)
	if !got[rec] || !got[own] {
		t.Fatalf("Anlagenfilter findet Vorgangsbuchung=%v, eigene=%v", got[rec], got[own])
	}
	if got := x.listIDs(x.boss, timeListRange()+"&anlage="+x.fremd); got[rec] || got[own] {
		t.Fatal("andere Anlage darf nichts finden")
	}
}

func TestTimeListFilterIT(t *testing.T) {
	x := newTTEnv(t)
	it := x.book(x.owner, "production", x.itAsset, x.presse, x.itAsset, "it_asset", "3 hours", false, false)
	other := x.book(x.owner, "production", x.fault, x.presse, "", "plant", "4 hours", false, false)
	got := x.listIDs(x.boss, timeListRange()+"&it="+x.itAsset)
	if !got[it] || got[other] {
		t.Fatalf("IT-Filter: it=%v andere=%v", got[it], got[other])
	}
}

func TestTimeListFilterRecord(t *testing.T) {
	x := newTTEnv(t)
	rec := x.book(x.owner, "fault", x.fault, "", "", "", "5 hours", false, false)
	other := x.book(x.owner, "production", x.fault, x.presse, "", "plant", "4 hours", false, false)
	got := x.listIDs(x.boss, timeListRange()+"&vorgang=fault:"+x.fault)
	if !got[rec] || got[other] {
		t.Fatalf("Vorgangsfilter: vorgang=%v andere=%v", got[rec], got[other])
	}
	if got := x.listIDs(x.boss, timeListRange()+"&vorgang=fault:nix"); !got[rec] {
		// ungültige Kennung fällt weg (kein Filter) – nichts darf abstürzen
		t.Log("ungültige Kennung: Filter entfällt")
	}
}

func TestTimeListFilterFleetGroup(t *testing.T) {
	x := newTTEnv(t)
	car := x.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'vehicle') RETURNING id::text`, "TT Auto "+x.sfx)
	t.Cleanup(func() {
		_, _ = x.pool.Exec(context.Background(), `DELETE FROM infrastructure WHERE id = $1::uuid`, car)
	})
	fl := x.book(x.owner, "production", x.fault, car, "", "plant", "3 hours", false, false)
	pl := x.book(x.owner, "production", x.fault, x.presse, "", "plant", "4 hours", false, false)
	got := x.listIDs(x.boss, timeListRange()+"&typgruppe=fleet")
	if !got[fl] || got[pl] {
		t.Fatalf("Fuhrpark: Auto=%v Presse=%v", got[fl], got[pl])
	}
}

// Ohne Einzelrecht: nur Summe, Monats- und Zielwerte; keine Personenzahl, keine Daten, keine Fremdzähler.
func TestTimeTargetLimitedHidesMeta(t *testing.T) {
	x := newTTEnv(t)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "3 hours", false, false)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "1 hours", true, false)
	x.book(x.owner, "production", x.fault, x.presse, "", "plant", "50 hours", false, true)
	_, body := x.page(x.h, x.other, "infra", x.presse, "range=all")
	for _, bad := range []string{"1 Personen", "1 Buchungen", "unbestätigt (nicht", "1 laufend", "weitere Personen"} {
		if strings.Contains(body, bad) {
			t.Fatalf("ohne Einzelrecht sichtbar: %q in %s", bad, body)
		}
	}
	if !strings.Contains(body, "Summe gesamt") || !strings.Contains(body, "30min") {
		t.Fatalf("Summe fehlt: %s", body)
	}
	// auch der Besitzer ohne Einzelrecht sieht keine Zahlen (kein Vergleich eigen/gesamt)
	_, own := x.page(x.h, x.owner, "infra", x.presse, "range=all")
	for _, bad := range []string{"1 Personen", "1 Buchungen", "1 laufend"} {
		if strings.Contains(own, bad) {
			t.Fatalf("Besitzer ohne Einzelrecht sieht %q", bad)
		}
	}
	// mit Einzelrecht überall sieht man alles
	_, all := x.page(x.h, x.boss, "infra", x.presse, "range=all")
	for _, want := range []string{"1 Personen", "1 Buchungen", "1 laufend"} {
		if !strings.Contains(all, want) {
			t.Fatalf("view_all sieht %q nicht", want)
		}
	}
	// die Zahl am Reiter zählt ohne Recht nur EIGENE Buchungen (die sieht die Person immer)
	_, r := x.req(x.h, x.other, "fault", x.fault, "", "")
	if n := x.h.timeTargetCount(r, "fault", x.fault); n != 0 {
		t.Fatalf("Reiterzahl ohne Recht: %d", n)
	}
}

// Fuhrpark-Filter findet auch Buchungen an Vorgängen eines Fahrzeugs; ohne_unter lässt Unteranlagen weg.
func TestTimeListFleetViaRecordAndWithoutChildren(t *testing.T) {
	x := newTTEnv(t)
	car := x.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'vehicle') RETURNING id::text`, "TT Auto2 "+x.sfx)
	cf := x.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ($1, '', 'low', 'detected', $2::uuid, $3::uuid) RETURNING id::text`, "TT Auto-Stoerung "+x.sfx, car, x.owner)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = x.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, cf)
		_, _ = x.pool.Exec(bg, `DELETE FROM faults WHERE id = $1::uuid`, cf)
		_, _ = x.pool.Exec(bg, `DELETE FROM infrastructure WHERE id = $1::uuid`, car)
	})
	via := x.book(x.owner, "fault", cf, "", "", "", "3 hours", false, false)
	child := x.book(x.owner, "production", x.fault, x.presse, "", "plant", "4 hours", false, false)
	if got := x.listIDs(x.boss, timeListRange()+"&typgruppe=fleet"); !got[via] || got[child] {
		t.Fatalf("Fuhrpark über Vorgang: via=%v presse=%v", got[via], got[child])
	}
	if got := x.listIDs(x.boss, timeListRange()+"&anlage="+x.linie); !got[child] {
		t.Fatal("mit Unteranlagen fehlt die Buchung an der Presse")
	}
	if got := x.listIDs(x.boss, timeListRange()+"&anlage="+x.linie+"&ohne_unter=1"); got[child] {
		t.Fatal("ohne_unter zeigt Unteranlagen")
	}
}
// Einzelrecht nur in Abteilung A: Buchung an einer Anlage der Abteilung B – Summe sichtbar, aber weder
// Zähler noch Datum noch Personenzahl noch Reiterzahl.
func TestTimeTargetDepartmentRightHidesForeignMeta(t *testing.T) {
	x := newTTEnv(t)
	deptB := x.dept("TTB")
	anlageB := x.infra("TT B ", deptB, "")
	x.book(x.other, "production", x.fault, anlageB, "", "plant", "3 hours", false, false)
	_, body := x.page(x.h, x.lead, "infra", anlageB, "range=all")
	if !strings.Contains(body, "30min") {
		t.Fatalf("Summe fehlt: %s", body)
	}
	date := time.Now().In(workLocation).Add(-3 * time.Hour).Format("02.01.2006")
	for _, bad := range []string{"1 Buchungen", "1 Personen", date} {
		if strings.Contains(body, bad) {
			t.Fatalf("fremde Abteilung sichtbar: %q", bad)
		}
	}
	if !strings.Contains(body, "0 Buchungen · 0 Personen") {
		t.Fatalf("Zähler zeigen fremde Buchungen: %s", body)
	}
	if strings.Contains(body, "<td class=\"tt-date\">") {
		t.Fatal("Einzelzeile fremder Abteilung sichtbar")
	}
	_, r := x.req(x.h, x.lead, "infra", anlageB, "", "")
	if n := x.h.timeTargetCount(r, "infra", anlageB); n != 0 {
		t.Fatalf("Reiterzahl %d, erwartet 0", n)
	}
	// wer in B Einzelrecht hat (überall), sieht es
	_, r = x.req(x.h, x.boss, "infra", anlageB, "", "")
	if n := x.h.timeTargetCount(r, "infra", anlageB); n != 1 {
		t.Fatalf("Reiterzahl boss %d, erwartet 1", n)
	}
}
// Ohne Einzelrecht verrät eine fremde Buchung ohne Minuten nichts: Summe 0, keine eigenen Buchungen → leer.
func TestTimeTargetLimitedEmptyHasNoData(t *testing.T) {
	x := newTTEnv(t)
	x.exec(`INSERT INTO time_entries (user_id, ref_type, ref_id, description, started_at, ended_at, duration_min, infrastructure_id, target_kind, pending)
		VALUES ($1::uuid, 'production', $2::uuid, 'TT0', NOW() - interval '3 hours', NOW() - interval '3 hours', 0, $3::uuid, 'plant', false)`, x.owner, x.fault, x.presse)
	_, body := x.page(x.h, x.other, "infra", x.presse, "range=all")
	if !strings.Contains(body, "Noch keine Zeit gebucht") || strings.Contains(body, "Summe gesamt") {
		t.Fatalf("fremde 0-Minuten-Buchung verrät sich: %s", body)
	}
}
//go:build integration

// KI-Vorschlag für Unteranlagen und Zuordnungsliste (mcp_syncmap.go, 0.82.105) gegen die
// Labor-Datenbank: vorschlagen, ansehen, übernehmen.
// Aufruf: PDH_TEST_DSN=postgres://… go test -tags integration -run KIZu ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/extsync"
)

// kizuEnv: Werk › Halle › Presse 1/Presse 2 (Abteilung A), Werk › Fremd › Ofen (Abteilung B).
type kizuEnv struct {
	*atEnv
	h                                           *Handler
	admin                                       string
	deptA, deptB                                string
	werk, halle, presse1, presse2, fremd, ofen  string
	conn, profile                               string
	werkN, halleN, presse1N, presse2N, fremdN   string
	ofenN, catElektrik, catMechanik, catEN, cMN string
	userCache                                   map[string]*users.User
}

func newKizuEnv(t *testing.T) *kizuEnv {
	t.Helper()
	e := &kizuEnv{atEnv: newATEnv(t), userCache: map[string]*users.User{}}
	e.h = mcpTestHandler(t, e.atEnv)
	t.Chdir("../..") // h.render liest web/templates/… vom Arbeitsordner
	e.admin = e.user("kizu-admin", "admin", false)
	e.deptA, e.deptB = e.dept("KIZu A "), e.dept("KIZu B ")
	e.werk = e.infra("KIZu Werk ", "", "")
	e.halle = e.infra("Halle ", e.deptA, e.werk)
	e.presse1 = e.infra("Presse 1 ", "", e.halle)
	e.presse2 = e.infra("Presse 2 ", "", e.halle)
	e.fremd = e.infra("Fremd ", e.deptB, e.werk)
	e.ofen = e.infra("Ofen ", "", e.fremd)
	e.werkN, e.halleN, e.presse1N, e.presse2N = "KIZu Werk "+e.sfx, "Halle "+e.sfx, "Presse 1 "+e.sfx, "Presse 2 "+e.sfx
	e.fremdN, e.ofenN = "Fremd "+e.sfx, "Ofen "+e.sfx
	cc := e.id(`INSERT INTO cost_centers (number, name, created_by) VALUES ($1, 'KIZu', $2::uuid) RETURNING id::text`, "K"+e.sfx[len(e.sfx)-8:], e.admin)
	e.exec(`UPDATE infrastructure SET location = 'Hof 3', cost_center_id = $2::uuid WHERE id = $1::uuid`, e.halle, cc)
	e.catEN, e.cMN = "Elektrik "+e.sfx, "Mechanik "+e.sfx
	e.catElektrik = e.id(`INSERT INTO categories (name, color, icon) VALUES ($1, '#6366f1', 'ti-hash') RETURNING id::text`, e.catEN)
	e.catMechanik = e.id(`INSERT INTO categories (name, color, icon) VALUES ($1, '#6366f1', 'ti-hash') RETURNING id::text`, e.cMN)
	e.conn = e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mssql', $1) RETURNING id::text`, "zz-kizu "+e.sfx)
	e.profile = e.id(`INSERT INTO sync_profiles (name, connection_id, department_id, target_type, source_schema, source_table, key_columns, defaults)
		VALUES ($1, $2::uuid, $3::uuid, 'fault', 'dbo', 'Meldungen', '{Nr}', '{"category_id":"2"}') RETURNING id::text`, "Instandhaltung "+e.sfx, e.conn, e.deptA)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_proposals WHERE link_ref = 'sync_profile:' || $1`, e.profile)
		_, _ = e.pool.Exec(bg, `DELETE FROM sync_profiles WHERE connection_id = $1::uuid`, e.conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, e.conn)
		_, _ = e.pool.Exec(bg, `DELETE FROM categories WHERE id IN ($1::uuid, $2::uuid)`, e.catElektrik, e.catMechanik)
		// neue Anlagen der Tests von unten nach oben
		for i := 0; i < 6; i++ {
			_, _ = e.pool.Exec(bg, `WITH RECURSIVE sub AS (SELECT id FROM infrastructure WHERE id = $1::uuid
				UNION ALL SELECT i.id FROM infrastructure i JOIN sub ON i.parent_id = sub.id)
				DELETE FROM infrastructure i USING sub WHERE i.id = sub.id AND i.id <> ALL($2::uuid[])
				AND NOT EXISTS (SELECT 1 FROM infrastructure c WHERE c.parent_id = i.id)`, e.werk,
				[]string{e.werk, e.halle, e.presse1, e.presse2, e.fremd, e.ofen})
		}
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET cost_center_id = NULL WHERE cost_center_id = $1::uuid`, cc)
		_, _ = e.pool.Exec(bg, `DELETE FROM cost_centers WHERE id = $1::uuid`, cc)
	})
	e.warm()
	return e
}

// editor: Person mit „Abgleich einrichten“ und „Infrastruktur bearbeiten“ nur in dept.
func (e *kizuEnv) editor(name, dept string, perms ...string) string {
	e.t.Helper()
	uid := e.user(name, "viewer", false)
	for _, p := range perms {
		e.grant(uid, p, dept, true)
	}
	e.warm()
	return uid
}

func (e *kizuEnv) path(names ...string) string {
	return strings.Join(append([]string{e.werkN}, names...), " › ")
}

func (e *kizuEnv) entry(kind, key, target string) string {
	e.t.Helper()
	return e.id(`INSERT INTO sync_map_entries (profile_id, kind, foreign_key, target_id, seen_at)
		VALUES ($1::uuid, $2, $3, NULLIF($4, '')::uuid, now()) RETURNING id::text`, e.profile, kind, key, target)
}

func (e *kizuEnv) target(kind, key string) string {
	e.t.Helper()
	var s string
	_ = e.pool.QueryRow(e.ctx, `SELECT COALESCE(target_id::text, '') FROM sync_map_entries WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3`,
		e.profile, kind, key).Scan(&s)
	return s
}

func (e *kizuEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *kizuEnv) child(parent, name string) string {
	e.t.Helper()
	var s string
	_ = e.pool.QueryRow(e.ctx, `SELECT id::text FROM infrastructure WHERE parent_id = $1::uuid AND name = $2`, parent, name).Scan(&s)
	return s
}

func (e *kizuEnv) req(uid, method, target string, body url.Values, id string) *http.Request {
	e.t.Helper()
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, target, strings.NewReader(body.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	u := e.userCache[uid]
	if u == nil {
		var err error
		u, err = e.h.userByID(e.ctx, uid)
		e.must(err)
		e.userCache[uid] = u
	}
	ctx := context.WithValue(r.Context(), "user", u)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	return r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rc))
}

func (e *kizuEnv) propose(uid string, entries ...map[string]any) (map[string]any, error) {
	e.t.Helper()
	b, _ := json.Marshal(map[string]any{"profile_id": e.profile, "reason": "Nummern gehören zu den Unteranlagen", "entries": entries})
	out, err := e.h.mcpSyncMapPropose(e.req(uid, "POST", "/mcp", nil, ""), b)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	e.must(json.Unmarshal([]byte(out), &m))
	return m, nil
}

func (e *kizuEnv) mustPropose(uid string, entries ...map[string]any) string {
	e.t.Helper()
	m, err := e.propose(uid, entries...)
	if err != nil {
		var d *mcpDetailError
		if asDetail(err, &d) {
			e.t.Fatalf("%v\n%s", err, d.detail)
		}
		e.t.Fatal(err)
	}
	id, _ := m["proposal_id"].(string)
	if id == "" || !strings.Contains(fmt.Sprint(m["link"]), "/ki-vorschlag/"+id) {
		e.t.Fatalf("Antwort: %v", m)
	}
	return id
}

func (e *kizuEnv) page(uid, pid string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.MCPProposalPage(rec, e.req(uid, "GET", "/ki-vorschlag/"+pid, nil, pid))
	return rec
}

func (e *kizuEnv) apply(uid, pid string, form url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.h.MCPSyncMapApplyWeb(rec, e.req(uid, "POST", "/ki-vorschlag/"+pid+"/uebernehmen", form, pid))
	return rec
}

var (
	kizuInputRe = regexp.MustCompile(`<input[^>]*>`)
	kizuNameRe  = regexp.MustCompile(`\bname="([^"]*)"`)
	kizuValueRe = regexp.MustCompile(`\bvalue="([^"]*)"`)
)

// kizuForm: das Formular der Seite, wie es ein Browser ohne Änderung abschickt.
func kizuForm(page string) url.Values {
	form := url.Values{}
	i := strings.Index(page, `/uebernehmen"`)
	if i < 0 {
		return form
	}
	page = page[i:]
	page = page[:strings.Index(page, "</form>")]
	for _, in := range kizuInputRe.FindAllString(page, -1) {
		n := kizuNameRe.FindStringSubmatch(in)
		v := kizuValueRe.FindStringSubmatch(in)
		if n == nil || v == nil || regexp.MustCompile(`\sdisabled\b`).MatchString(in) {
			continue
		}
		if strings.Contains(in, `type="checkbox"`) && !regexp.MustCompile(`\schecked\b`).MatchString(in) {
			continue
		}
		form.Add(n[1], v[1])
	}
	return form
}

func asDetail(err error, d **mcpDetailError) bool {
	x, ok := err.(*mcpDetailError)
	if ok {
		*d = x
	}
	return ok
}

func kizuWithout(form url.Values, name, value string) url.Values {
	out := url.Values{}
	for k, vs := range form {
		for _, v := range vs {
			if k != name || v != value {
				out.Add(k, v)
			}
		}
	}
	return out
}

// Ganzer Weg: vorschlagen (nichts geschrieben), ansehen, mit einem Klick übernehmen –
// mehrstufige neue Anlagen, geerbte Angaben, Verlauf, Zuständigkeit, Vorgabewert, Zustand.
func TestKIZuProposeAndApply(t *testing.T) {
	e := newKizuEnv(t)
	group := e.id(`INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "KIZu Gruppe "+e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM user_groups WHERE id = $1::uuid`, group) })
	e.entry("asset", "17", e.halle)
	e.entry("asset", "18", e.presse1)
	e.entry("asset", "19", "")
	e.entry("category", "2", e.catElektrik)
	e.exec(`UPDATE sync_map_entries SET assign_group_id = $2::uuid, responsible_user_id = $3::uuid WHERE profile_id = $1::uuid AND foreign_key = '2'`, e.profile, group, e.admin)

	linie, modul, greifer := "Linie "+e.sfx, "Modul "+e.sfx, "Greifer "+e.sfx
	pid := e.mustPropose(e.admin,
		// absichtlich durcheinander: die unterste Ebene zuerst
		map[string]any{"kind": "asset_part", "foreign_key": "903", "target": e.path(e.halleN, linie, modul, greifer), "create_type": "device"},
		map[string]any{"kind": "asset", "foreign_key": "17", "target": e.path(e.halleN, linie), "create_type": "line"},
		map[string]any{"kind": "asset_part", "foreign_key": "902", "target": e.path(e.halleN, linie, modul), "create_type": "plant"},
		map[string]any{"kind": "asset", "foreign_key": "18", "target": e.path(e.halleN, e.presse1N)}, // stimmt schon
		map[string]any{"kind": "asset", "foreign_key": 19, "target": strings.ToUpper(e.presse2N)},    // Zahl, eindeutiger Name, ohne Groß/Klein
		map[string]any{"kind": "category", "foreign_key": "2", "target": e.cMN})
	if n := e.count(`SELECT count(*) FROM infrastructure WHERE name = ANY($1)`, []string{linie, modul, greifer}); n != 0 || e.target("asset", "17") != e.halle {
		t.Fatal("Vorschlag hat schon etwas geändert")
	}
	e.exec(`UPDATE sync_profiles SET state = 'getestet', test_dry_at = now() WHERE id = $1::uuid`, e.profile)

	rec := e.page(e.admin, pid)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("Seite: %d", rec.Code)
	}
	for _, want := range []string{"Instandhaltung " + e.sfx, "Nummern gehören zu den Unteranlagen", e.path(e.halleN, linie, modul, greifer), "Linie", "Gerät",
		e.path(e.halleN, e.presse2N), e.catEN, e.cMN, "903"} {
		if !strings.Contains(body, want) {
			t.Errorf("Seite ohne %q", want)
		}
	}
	form := kizuForm(body)
	if len(form["a"]) != 3 || len(form["e"]) != 5 {
		t.Fatalf("Formular: %v", form)
	}
	rec = e.apply(e.admin, pid, form)
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/sync/"+e.profile) || !strings.Contains(loc, "3 neue Anlagen") || !strings.Contains(loc, "5 Nummern") || !strings.Contains(loc, "Entwurf") {
		t.Fatalf("Übernehmen: %d %q %.400s", rec.Code, loc, rec.Body.String())
	}
	l := e.child(e.halle, linie)
	m := e.child(l, modul)
	g := e.child(m, greifer)
	if l == "" || m == "" || g == "" {
		t.Fatalf("Anlagen: %q %q %q", l, m, g)
	}
	for key, want := range map[[2]string]string{{"asset", "17"}: l, {"asset_part", "902"}: m, {"asset_part", "903"}: g, {"asset", "18"}: e.presse1,
		{"asset", "19"}: e.presse2, {"category", "2"}: e.catMechanik} {
		if got := e.target(key[0], key[1]); got != want {
			t.Errorf("%v: %q, erwartet %q", key, got, want)
		}
	}
	// Standort, Kostenstelle und Abteilung wie beim Sammelanlegen geerbt, Typ aus dem Vorschlag
	if n := e.count(`SELECT count(*) FROM infrastructure i JOIN infrastructure p ON p.id = $2::uuid WHERE i.id = $1::uuid AND i.type = 'device'
		AND i.location = 'Hof 3' AND i.cost_center_id = p.cost_center_id AND i.department_id = $3::uuid`, g, e.halle, e.deptA); n != 1 {
		t.Error("Greifer hat Standort, Kostenstelle, Abteilung oder Typ nicht übernommen")
	}
	// Verlauf an der Anlage und am Elternknoten
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND action = 'create' AND created_by = $2::uuid`, l, e.admin); n != 1 {
		t.Errorf("Verlauf an der neuen Anlage: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND message LIKE '%' || $2 || '%'`, e.halle, linie); n != 1 {
		t.Errorf("Verlauf am Elternknoten: %d", n)
	}
	// Zuständigkeit der Kategorie bleibt, ebenso der Vorgabewert „2“ (eine Nummer der Liste)
	if n := e.count(`SELECT count(*) FROM sync_map_entries WHERE profile_id = $1::uuid AND foreign_key = '2' AND assign_group_id = $2::uuid AND responsible_user_id = $3::uuid`, e.profile, group, e.admin); n != 1 {
		t.Error("Zuständigkeit der Kategorie ist weg")
	}
	if n := e.count(`SELECT count(*) FROM sync_profiles WHERE id = $1::uuid AND defaults = '{"category_id":"2"}'::jsonb`, e.profile); n != 1 {
		t.Error("Vorgabewert „2“ geändert")
	}
	prof, err := e.h.syncStore().GetProfile(e.ctx, e.profile)
	e.must(err)
	for _, f := range extsync.CheckFields(prof) {
		if f.Key == "category_id" {
			e.must(e.h.syncStore().CheckRefDefault(e.ctx, e.profile, f, "2"))
		}
	}
	// Zustand wie beim Speichern der Zuordnungen
	if prof.State != extsync.StateDraft || prof.TestDryAt != nil {
		t.Errorf("Zustand: %s %v", prof.State, prof.TestDryAt)
	}

	// Genau einmal; die Seite zeigt danach, was geschehen ist.
	if rec = e.apply(e.admin, pid, form); rec.Code != http.StatusConflict {
		t.Errorf("zweites Übernehmen: %d", rec.Code)
	}
	body = e.page(e.admin, pid).Body.String()
	if !strings.Contains(body, "übernommen") || !strings.Contains(body, linie) || strings.Contains(body, "/uebernehmen") {
		t.Error("Seite nach dem Übernehmen")
	}
	if rec = httptest.NewRecorder(); true {
		e.h.MCPProposalDiscardWeb(rec, e.req(e.admin, "POST", "/ki-vorschlag/"+pid+"/verwerfen", url.Values{}, pid))
		if rec.Code != http.StatusConflict {
			t.Errorf("Verwerfen nach dem Übernehmen: %d", rec.Code)
		}
	}
	// derselbe Vorschlag noch einmal: nichts zu tun
	m2, err := e.propose(e.admin, map[string]any{"kind": "asset", "foreign_key": "17", "target": e.path(e.halleN, linie), "create_type": "line"})
	if err != nil || m2["proposal_id"] != nil || m2["unchanged"] != float64(1) {
		t.Errorf("ohne Änderung: %v %v", m2, err)
	}
}

// Das Profil darf in jedem Zustand stehen; danach ist es Entwurf wie nach dem Speichern der
// Liste in der Oberfläche. Werden nur Anlagen angelegt, bleibt der Zustand.
func TestKIZuProfileStates(t *testing.T) {
	e := newKizuEnv(t)
	for i, st := range []string{extsync.StateDraft, extsync.StateTested, extsync.StateArmed, extsync.StateHalted} {
		key := fmt.Sprint(100 + i)
		e.exec(`UPDATE sync_profiles SET state = $2, state_note = 'x', test_dry_at = now(), test_write_at = now(), cursor = 'c' WHERE id = $1::uuid`, e.profile, st)
		name := "Neu " + key + " " + e.sfx
		pid := e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": key, "target": e.path(e.halleN, name), "create_type": "plant"})
		body := e.page(e.admin, pid).Body.String()
		if st == extsync.StateArmed && !strings.Contains(body, "läuft gerade") {
			t.Error("Seite warnt nicht, dass ein scharfes Profil anhält")
		}
		form := kizuForm(body)
		// nur die Anlage, nicht die Nummer: Zustand unverändert
		if i == 2 {
			if rec := e.apply(e.admin, pid, kizuWithout(form, "e", "0")); rec.Code != http.StatusSeeOther {
				t.Fatalf("%s: %d", st, rec.Code)
			}
			if n := e.count(`SELECT count(*) FROM sync_profiles WHERE id = $1::uuid AND state = 'scharf' AND test_dry_at IS NOT NULL`, e.profile); n != 1 || e.child(e.halle, name) == "" || e.target("asset", key) != "" {
				t.Error("nur Anlage anlegen: Zustand geändert oder Anlage fehlt")
			}
			pid = e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": key, "target": e.path(e.halleN, name)})
			form = kizuForm(e.page(e.admin, pid).Body.String())
		}
		if rec := e.apply(e.admin, pid, form); rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %.300s", st, rec.Code, rec.Body.String())
		}
		if n := e.count(`SELECT count(*) FROM sync_profiles WHERE id = $1::uuid AND state = 'entwurf' AND state_note = '' AND test_dry_at IS NULL AND test_write_at IS NULL AND cursor = 'c'`, e.profile); n != 1 {
			t.Errorf("%s: Zustand danach falsch", st)
		}
		if e.target("asset", key) != e.child(e.halle, name) {
			t.Errorf("%s: Nummer %s nicht zugeordnet", st, key)
		}
	}
}

// Fehler mitten drin: nichts bleibt, der Vorschlag ist weiter offen.
func TestKIZuAllOrNothing(t *testing.T) {
	e := newKizuEnv(t)
	e.entry("asset", "1", e.presse1)
	fn := "kizu_fail_" + e.sfx
	e.exec(`CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.foreign_key = 'boom-` + e.sfx + `' THEN RAISE EXCEPTION 'kizu-kaputt'; END IF; RETURN NEW; END $$`)
	e.exec(`CREATE TRIGGER ` + fn + ` BEFORE INSERT OR UPDATE ON sync_map_entries FOR EACH ROW EXECUTE FUNCTION ` + fn + `()`)
	drop := func() { _, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`() CASCADE`) }
	t.Cleanup(drop)
	name := "Neu " + e.sfx
	pid := e.mustPropose(e.admin,
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, name), "create_type": "plant"},
		map[string]any{"kind": "asset", "foreign_key": "boom-" + e.sfx, "target": e.path(e.halleN, e.presse2N)})
	e.exec(`UPDATE sync_profiles SET state = 'scharf' WHERE id = $1::uuid`, e.profile)
	form := kizuForm(e.page(e.admin, pid).Body.String())
	rec := e.apply(e.admin, pid, form)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "kizu-kaputt") || !strings.Contains(rec.Body.String(), "Nichts gespeichert") {
		t.Errorf("Antwort: %d", rec.Code)
	}
	if e.child(e.halle, name) != "" || e.target("asset", "1") != e.presse1 ||
		e.count(`SELECT count(*) FROM sync_profiles WHERE id = $1::uuid AND state = 'scharf'`, e.profile) != 1 ||
		e.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, pid) != 1 ||
		e.count(`SELECT count(*) FROM record_history WHERE ref_id = $1::uuid`, e.halle) != 0 {
		t.Error("halb übernommen")
	}
	drop()
	if rec = e.apply(e.admin, pid, form); rec.Code != http.StatusSeeOther {
		t.Errorf("danach: %d", rec.Code)
	}
}

// Zwei gleichzeitige Klicks: eine Anlage, einmal übernommen.
func TestKIZuTwoClicks(t *testing.T) {
	e := newKizuEnv(t)
	name := "Neu " + e.sfx
	pid := e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, name), "create_type": "plant"})
	form := kizuForm(e.page(e.admin, pid).Body.String())
	_ = e.req(e.admin, "GET", "/", nil, "") // Benutzer vorab laden
	const n = 6
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			// zwei Server teilen sich treeMoveMu nicht: die Hälfte geht ohne sie direkt an die Datenbank
			if i%2 == 0 {
				e.h.MCPSyncMapApplyWeb(rec, e.req(e.admin, "POST", "/x", form, pid))
				codes[i] = rec.Code
				return
			}
			r := e.req(e.admin, "POST", "/x", form, pid)
			p, err := e.h.loadMCPProposal(e.ctx, pid)
			if err != nil {
				codes[i] = -1
				return
			}
			_ = r.ParseForm()
			if _, err := e.h.applySyncMap(r, p, syncMapSelection(r)); err == nil {
				codes[i] = http.StatusSeeOther
			} else {
				codes[i] = http.StatusConflict
			}
		}()
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == http.StatusSeeOther {
			ok++
		} else if c != http.StatusConflict {
			t.Errorf("Antworten: %v", codes)
		}
	}
	if ok != 1 || e.count(`SELECT count(*) FROM infrastructure WHERE name = $1`, name) != 1 {
		t.Errorf("Antworten %v, Anlagen %d", codes, e.count(`SELECT count(*) FROM infrastructure WHERE name = $1`, name))
	}
}

// Jemand hat eine Nummer seit dem Vorschlag bzw. seit dem Öffnen der Seite geändert.
func TestKIZuNumberChanged(t *testing.T) {
	e := newKizuEnv(t)
	e.entry("asset", "1", e.halle)
	e.entry("asset", "2", e.halle)
	pid := e.mustPropose(e.admin,
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, e.presse1N)},
		map[string]any{"kind": "asset", "foreign_key": "2", "target": e.path(e.halleN, e.presse1N)})
	form := kizuForm(e.page(e.admin, pid).Body.String())
	set := func(key, target string) {
		e.exec(`UPDATE sync_map_entries SET target_id = $3::uuid WHERE profile_id = $1::uuid AND foreign_key = $2`, e.profile, key, target)
	}
	// nach dem Öffnen geändert: nichts gespeichert, jetziger Stand, Zeile nicht mehr angehakt
	set("1", e.presse2)
	rec := e.apply(e.admin, pid, form)
	body := rec.Body.String()
	if rec.Code != http.StatusConflict || !strings.Contains(body, "Nichts gespeichert") || !strings.Contains(body, e.path(e.halleN, e.presse2N)) {
		t.Fatalf("Konflikt: %d", rec.Code)
	}
	if e.target("asset", "1") != e.presse2 || e.target("asset", "2") != e.halle {
		t.Fatal("trotz Konflikt gespeichert")
	}
	form2 := kizuForm(body)
	if fmt.Sprint(form2["e"]) != "[1]" {
		t.Errorf("angehakt nach dem Konflikt: %v", form2["e"])
	}
	// beim Öffnen schon geändert: Hinweis, nicht angehakt
	body = e.page(e.admin, pid).Body.String()
	if !strings.Contains(body, "seit dem Vorschlag geändert") || fmt.Sprint(kizuForm(body)["e"]) != "[1]" {
		t.Errorf("Seite nach der Änderung: %v", kizuForm(body)["e"])
	}
	// bewusst wieder angehakt: die Person bestätigt den jetzigen Stand
	form2.Add("e", "0")
	if rec = e.apply(e.admin, pid, form2); rec.Code != http.StatusSeeOther || e.target("asset", "1") != e.presse1 || e.target("asset", "2") != e.presse1 {
		t.Errorf("erneut bestätigt: %d %s", rec.Code, e.target("asset", "1"))
	}
	// Jemand hat die Nummer schon genau so gesetzt: nichts mehr zu tun
	set("1", e.halle)
	set("2", e.halle)
	pid = e.mustPropose(e.admin,
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, e.presse1N)},
		map[string]any{"kind": "asset", "foreign_key": "2", "target": e.path(e.halleN, e.presse1N)})
	set("1", e.presse1)
	body = e.page(e.admin, pid).Body.String()
	if !strings.Contains(body, "schon so zugeordnet") || fmt.Sprint(kizuForm(body)["e"]) != "[1]" {
		t.Errorf("schon gesetzt: %v", kizuForm(body)["e"])
	}
	// Nummer inzwischen aus der Liste gelöscht: gilt als geändert
	e.exec(`DELETE FROM sync_map_entries WHERE profile_id = $1::uuid AND foreign_key = '2'`, e.profile)
	if rec = e.apply(e.admin, pid, kizuForm(body)); rec.Code != http.StatusConflict || e.target("asset", "2") != "" {
		t.Errorf("gelöschte Nummer: %d", rec.Code)
	}
}

// Die neue Anlage hat inzwischen jemand angelegt: sie wird verwendet, nicht verdoppelt.
func TestKIZuAssetExistsMeanwhile(t *testing.T) {
	e := newKizuEnv(t)
	name, sub := "Neu "+e.sfx, "Teil "+e.sfx
	mk := func() string {
		return e.mustPropose(e.admin,
			map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, name), "create_type": "plant"},
			map[string]any{"kind": "asset_part", "foreign_key": "2", "target": e.path(e.halleN, name, sub), "create_type": "device"})
	}
	pid := mk()
	form := kizuForm(e.page(e.admin, pid).Body.String())
	made := e.infra("NEU ", "", e.halle) // andere Groß-/Kleinschreibung, nach dem Öffnen der Seite
	rec := e.apply(e.admin, pid, form)
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || !strings.Contains(loc, "1 neue Anlage ") {
		t.Fatalf("%d %s %.300s", rec.Code, loc, rec.Body.String())
	}
	if e.target("asset", "1") != made || e.target("asset_part", "2") != e.child(made, sub) || e.child(made, sub) == "" {
		t.Error("vorhandene Anlage nicht verwendet")
	}
	if n := e.count(`SELECT count(*) FROM infrastructure WHERE parent_id = $1::uuid AND lower(name) = lower($2)`, e.halle, name); n != 1 {
		t.Errorf("%d Anlagen mit dem Namen", n)
	}
	// vor dem Öffnen angelegt: die Seite sagt es
	e.exec(`UPDATE sync_map_entries SET target_id = $2::uuid WHERE profile_id = $1::uuid`, e.profile, e.halle)
	e.exec(`DELETE FROM infrastructure WHERE parent_id = $1::uuid`, made)
	e.exec(`DELETE FROM infrastructure WHERE id = $1::uuid`, made)
	pid = mk()
	made = e.infra("Neu ", "", e.halle)
	body := e.page(e.admin, pid).Body.String()
	if !strings.Contains(body, "gibt es inzwischen") {
		t.Error("Seite nennt die inzwischen angelegte Anlage nicht")
	}
	if rec = e.apply(e.admin, pid, kizuForm(body)); rec.Code != http.StatusSeeOther || e.target("asset", "1") != made {
		t.Errorf("vor dem Öffnen angelegt: %d", rec.Code)
	}
	// Elternknoten inzwischen ausgeblendet: nicht wählbar, manipuliert abgelehnt
	pid = e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": "5", "target": e.path(e.halleN, name, "Y "+e.sfx), "create_type": "device"})
	form = kizuForm(e.page(e.admin, pid).Body.String())
	e.exec(`UPDATE infrastructure SET hidden_at = now() WHERE id = $1::uuid`, made)
	body = e.page(e.admin, pid).Body.String()
	if !strings.Contains(body, "übergeordnete") || len(kizuForm(body)["a"]) != 0 || len(kizuForm(body)["e"]) != 0 {
		t.Error("ausgeblendeter Elternknoten noch wählbar")
	}
	if rec = e.apply(e.admin, pid, form); rec.Code != http.StatusForbidden || e.target("asset", "5") != "" {
		t.Errorf("ausgeblendeter Elternknoten: %d", rec.Code)
	}
}

// Abgewählte neue Anlage: Unteranlagen und Nummern, die sie brauchen, entfallen mit.
func TestKIZuDeselected(t *testing.T) {
	e := newKizuEnv(t)
	linie, modul, solo := "Linie "+e.sfx, "Modul "+e.sfx, "Solo "+e.sfx
	pid := e.mustPropose(e.admin,
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, linie), "create_type": "line"},
		map[string]any{"kind": "asset", "foreign_key": "2", "target": e.path(e.halleN, linie, modul), "create_type": "plant"},
		map[string]any{"kind": "asset", "foreign_key": "3", "target": e.path(e.halleN, solo), "create_type": "plant"},
		map[string]any{"kind": "asset", "foreign_key": "4", "target": e.path(e.halleN, e.presse1N)})
	body := e.page(e.admin, pid).Body.String()
	form := kizuForm(body)
	idx := ""
	for _, a := range []string{"0", "1", "2"} {
		if regexp.MustCompile(`name="a" value="` + a + `"[^>]*aria-label="[^"]*` + linie + `"`).MatchString(body) {
			idx = a
		}
	}
	if idx == "" {
		t.Fatal("Kästchen der Linie nicht gefunden")
	}
	rec := e.apply(e.admin, pid, kizuWithout(kizuWithout(form, "a", idx), "e", "3"))
	loc, _ := url.QueryUnescape(rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || !strings.Contains(loc, "1 neue Anlage ") || !strings.Contains(loc, "1 Nummer ") || !strings.Contains(loc, "2 Nummern entfielen") {
		t.Fatalf("%d %s", rec.Code, loc)
	}
	if e.child(e.halle, linie) != "" || e.count(`SELECT count(*) FROM infrastructure WHERE name = $1`, modul) != 0 || e.child(e.halle, solo) == "" {
		t.Error("falsche Anlagen angelegt")
	}
	if e.target("asset", "1")+e.target("asset", "2")+e.target("asset", "4") != "" || e.target("asset", "3") != e.child(e.halle, solo) {
		t.Error("abgewählte oder abhängige Nummern geschrieben")
	}
	// gar nichts gewählt: kein Übernehmen, Vorschlag bleibt offen
	pid = e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, linie), "create_type": "line"})
	form = kizuForm(e.page(e.admin, pid).Body.String())
	if rec = e.apply(e.admin, pid, kizuWithout(form, "a", "0")); rec.Code != http.StatusBadRequest ||
		e.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND applied_at IS NULL`, pid) != 1 {
		t.Errorf("nichts übrig: %d", rec.Code)
	}
}

// Rechte nur in einer Abteilung: fremde Pfade verborgen, Zeilen nicht wählbar, ein
// manipuliertes Formular wird ganz abgewiesen.
func TestKIZuDepartmentRights(t *testing.T) {
	e := newKizuEnv(t)
	e.entry("asset", "1", e.ofen)  // bisher fremd
	e.entry("asset", "2", e.halle) // bisher eigene
	neuF, neuA := "NeuFremd "+e.sfx, "NeuEigen "+e.sfx
	entries := []map[string]any{
		{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, e.presse1N)},
		{"kind": "asset", "foreign_key": "2", "target": e.path(e.fremdN, e.ofenN)},
		{"kind": "asset", "foreign_key": "3", "target": e.path(e.fremdN, neuF), "create_type": "plant"},
		{"kind": "asset", "foreign_key": "4", "target": e.path(e.halleN, neuA), "create_type": "plant"},
	}
	pid := e.mustPropose(e.admin, entries...)
	meister := e.editor("kizu-a", e.deptA, permSyncView, permSyncEdit, "infrastructure.edit", "infrastructure.view")
	body := e.page(meister, pid).Body.String()
	for _, secret := range []string{e.ofenN, e.fremdN, neuF} {
		if strings.Contains(body, secret) {
			t.Errorf("fremder Name sichtbar: %s", secret)
		}
	}
	if !strings.Contains(body, "Anlage einer anderen Abteilung") || !strings.Contains(body, "Die bisherige Anlage darfst du nicht bearbeiten") ||
		!strings.Contains(body, "Infrastruktur bearbeiten") || !strings.Contains(body, neuA) {
		t.Error("Hinweise fehlen")
	}
	form := kizuForm(body)
	if fmt.Sprint(form["e"]) != "[3]" || len(form["a"]) != 1 {
		t.Fatalf("wählbar: %v", form)
	}
	nothing := func(what string) {
		t.Helper()
		if e.target("asset", "1") != e.ofen || e.target("asset", "2") != e.halle || e.target("asset", "3")+e.target("asset", "4") != "" ||
			e.count(`SELECT count(*) FROM infrastructure WHERE name = ANY($1)`, []string{neuF, neuA}) != 0 {
			t.Fatalf("%s: etwas gespeichert", what)
		}
	}
	// Formular des Administrators (alles angehakt, richtige Stände) von der eingeschränkten Person
	all := kizuForm(e.page(e.admin, pid).Body.String())
	if len(all["e"]) != 4 || len(all["a"]) != 2 {
		t.Fatalf("Administrator: %v", all)
	}
	if rec := e.apply(meister, pid, all); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), e.ofenN) {
		t.Errorf("manipuliertes Formular: %d", rec.Code)
	}
	nothing("manipuliert")
	for _, one := range []string{"0", "1", "2"} {
		f := url.Values{}
		for k, v := range all {
			f[k] = v
		}
		f["e"] = []string{one}
		if rec := e.apply(meister, pid, f); rec.Code != http.StatusForbidden {
			t.Errorf("Zeile %s: %d", one, rec.Code)
		}
		nothing("Zeile " + one)
	}

	// ohne infrastructure.edit: Anlagen-Zeilen gesperrt, die Kategorie nicht
	nurSync := e.editor("kizu-s", e.deptA, permSyncView, permSyncEdit, "infrastructure.view")
	pid2 := e.mustPropose(e.admin, entries[3], map[string]any{"kind": "category", "foreign_key": "9", "target": e.cMN})
	body = e.page(nurSync, pid2).Body.String()
	if f := kizuForm(body); len(f["a"]) != 0 || fmt.Sprint(f["e"]) != "[1]" || !strings.Contains(body, neuA) {
		t.Errorf("ohne infrastructure.edit: %v", f)
	}
	if rec := e.apply(nurSync, pid2, kizuForm(e.page(e.admin, pid2).Body.String())); rec.Code != http.StatusForbidden {
		t.Errorf("ohne infrastructure.edit übernommen: %d", rec.Code)
	}
	nothing("ohne infrastructure.edit")
	if rec := e.apply(nurSync, pid2, kizuForm(body)); rec.Code != http.StatusSeeOther || e.target("category", "9") != e.catMechanik || e.target("asset", "4") != "" {
		t.Errorf("Kategorie allein: %d", rec.Code)
	}

	// „Abgleich einrichten“ nur in der anderen Abteilung: Seite, Übernehmen und Verwerfen gesperrt
	fremdling := e.editor("kizu-b", e.deptB, permSyncView, permSyncEdit, "infrastructure.edit", "fieldsets.manage")
	if rec := e.page(fremdling, pid); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/ki-vorschlaege?msg=gone" {
		t.Errorf("fremde Abteilung sieht den Vorschlag: %d", rec.Code)
	}
	if rec := e.apply(fremdling, pid, all); rec.Code != http.StatusForbidden {
		t.Errorf("fremde Abteilung übernimmt: %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	e.h.MCPProposalDiscardWeb(rec, e.req(fremdling, "POST", "/x", url.Values{}, pid))
	if rec.Code != http.StatusForbidden {
		t.Errorf("fremde Abteilung verwirft: %d", rec.Code)
	}
	// Feldsatz-Route nimmt keinen Zuordnungs-Vorschlag an und umgekehrt
	feld := e.editor("kizu-f", "", "fieldsets.manage")
	rec = httptest.NewRecorder()
	e.h.MCPProposalApplyWeb(rec, e.req(feld, "POST", "/x", url.Values{"name": {"X"}}, pid))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Feldsatz-Recht am Zuordnungs-Vorschlag: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.h.MCPProposalApplyWeb(rec, e.req(e.admin, "POST", "/x", url.Values{"name": {"X"}}, pid))
	if rec.Code != http.StatusNotFound {
		t.Errorf("Zuordnungs-Vorschlag über die Feldsatz-Route: %d", rec.Code)
	}
	nothing("Feldsatz-Route")

	// Wer vorgeschlagen hat, sieht die Seite auch ohne das Recht, übernehmen geht nicht
	ki := e.editor("kizu-ki", e.deptA, permSyncView, permSyncEdit, "infrastructure.view")
	pid3 := e.mustPropose(ki, map[string]any{"kind": "category", "foreign_key": "10", "target": e.cMN})
	if _, err := e.propose(ki, map[string]any{"kind": "asset", "foreign_key": "11", "target": e.path(e.fremdN, e.ofenN)}); err == nil {
		t.Error("KI löst einen Pfad auf, den die Person nicht sehen darf")
	}
	e.exec(`DELETE FROM user_permissions WHERE user_id = $1::uuid`, ki)
	e.warm()
	recP := e.page(ki, pid3)
	if recP.Code != 200 || strings.Contains(recP.Body.String(), "/uebernehmen") {
		t.Errorf("Vorschlagende Person: %d", recP.Code)
	}
	f := url.Values{"e": {"0"}}
	if rec := e.apply(ki, pid3, f); rec.Code != http.StatusForbidden || e.target("category", "10") != "" {
		t.Errorf("ohne sync.edit übernommen: %d", rec.Code)
	}
	// Vorschlagen braucht sync.edit am Profil
	if _, err := e.propose(fremdling, entries[0]); err == nil || !strings.Contains(err.Error(), "keine Berechtigung") {
		t.Errorf("Vorschlag ohne Recht am Profil: %v", err)
	}
}

// Abgelaufen, verworfen, Profil gelöscht, Wartung und Spiegel.
func TestKIZuExpiredMaintenanceMirror(t *testing.T) {
	e := newKizuEnv(t)
	mk := func(key string) string {
		return e.mustPropose(e.admin, map[string]any{"kind": "asset", "foreign_key": key, "target": e.path(e.halleN, "Neu "+key+e.sfx), "create_type": "plant"})
	}
	untouched := func(what, key string) {
		t.Helper()
		if e.target("asset", key) != "" || e.child(e.halle, "Neu "+key+e.sfx) != "" {
			t.Errorf("%s: geschrieben", what)
		}
	}
	pid := mk("1")
	form := kizuForm(e.page(e.admin, pid).Body.String())
	if n := e.count(`SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid AND kind = 'sync_map' AND expires_at BETWEEN now() + interval '6 days 23 hours' AND now() + interval '7 days'`, pid); n != 1 {
		t.Error("nicht 7 Tage gültig")
	}
	e.exec(`UPDATE mcp_proposals SET expires_at = now() - interval '1 minute' WHERE id = $1::uuid`, pid)
	if rec := e.apply(e.admin, pid, form); rec.Code != http.StatusGone {
		t.Errorf("abgelaufen: %d", rec.Code)
	}
	if body := e.page(e.admin, pid).Body.String(); !strings.Contains(body, "abgelaufen") || strings.Contains(body, "/uebernehmen") {
		t.Error("Seite eines abgelaufenen Vorschlags")
	}
	untouched("abgelaufen", "1")

	pid = mk("2")
	form = kizuForm(e.page(e.admin, pid).Body.String())
	setLock := func(on bool) {
		e.h.mlock.mu.Lock()
		e.h.mlock.locked = on
		e.h.mlock.mu.Unlock()
	}
	setLock(true)
	if rec := e.apply(e.admin, pid, form); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("Wartung: %d", rec.Code)
	}
	setLock(false)
	e.h.mirror = MirrorInfo{On: true}
	if rec := e.apply(e.admin, pid, form); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("Spiegel: %d", rec.Code)
	}
	e.h.mirror = MirrorInfo{}
	untouched("Wartung/Spiegel", "2")

	// verworfen
	rec := httptest.NewRecorder()
	e.h.MCPProposalDiscardWeb(rec, e.req(e.admin, "POST", "/x", url.Values{}, pid))
	if rec.Code != http.StatusSeeOther || e.page(e.admin, pid).Code != http.StatusSeeOther || e.apply(e.admin, pid, form).Code != http.StatusNotFound {
		t.Errorf("verworfen: %d", rec.Code)
	}
	untouched("verworfen", "2")

	// Profil gelöscht: nur noch die vorschlagende Person sieht ihn
	pid = mk("3")
	form = kizuForm(e.page(e.admin, pid).Body.String())
	other := e.editor("kizu-o", "", permSyncView, permSyncEdit, "infrastructure.edit")
	e.exec(`DELETE FROM sync_profiles WHERE id = $1::uuid`, e.profile)
	if rec := e.page(e.admin, pid); rec.Code != 200 || !strings.Contains(rec.Body.String(), "gibt es nicht mehr") {
		t.Errorf("Profil gelöscht: %d", rec.Code)
	}
	if rec := e.page(other, pid); rec.Code != http.StatusSeeOther {
		t.Errorf("Profil gelöscht, andere Person: %d", rec.Code)
	}
	if rec := e.apply(e.admin, pid, form); rec.Code != http.StatusConflict {
		t.Errorf("Profil gelöscht, übernehmen: %d", rec.Code)
	}
	untouched("Profil gelöscht", "3")
}

// Prüfung der Eingabe: alle betroffenen Zeilen genannt, nichts gespeichert.
func TestKIZuProposeValidation(t *testing.T) {
	e := newKizuEnv(t)
	dup1 := e.infra("Doppelt ", "", e.halle)
	_ = dup1
	e.infra("Doppelt ", "", e.halle)
	dup := "Doppelt " + e.sfx
	_, err := e.propose(e.admin,
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, e.presse1N)},
		map[string]any{"kind": "asset", "foreign_key": "1", "target": e.path(e.halleN, e.presse2N)},                                  // doppelt
		map[string]any{"kind": "asset", "foreign_key": "2", "target": e.path(e.halleN, dup)},                                         // mehrdeutig
		map[string]any{"kind": "asset", "foreign_key": "3", "target": e.path(e.halleN, "Gibtsnicht")},                                // unbekannt
		map[string]any{"kind": "category", "foreign_key": "4", "target": "Gibtsnicht " + e.sfx},                                      // unbekannt
		map[string]any{"kind": "category", "foreign_key": "5", "target": e.cMN, "create_type": "plant"},                              // Typ am Katalog
		map[string]any{"kind": "asset", "foreign_key": "6", "target": e.path("Nirgends", "Neu"), "create_type": "plant"},             // Elternpfad fehlt
		map[string]any{"kind": "asset", "foreign_key": "7", "target": e.path(e.halleN, "A", "B", "C", "D"), "create_type": "device"}, // Elternpfad fehlt
		map[string]any{"kind": "asset", "foreign_key": "8", "target": "Ganz oben", "create_type": "plant"},                           // ohne Elternpfad
		map[string]any{"kind": "asset", "foreign_key": "9", "target": e.path(e.halleN, "T1"), "create_type": "plant"},
		map[string]any{"kind": "asset", "foreign_key": "10", "target": e.path(e.halleN, "t1"), "create_type": "line"}, // anderer Typ
		map[string]any{"kind": "quatsch", "foreign_key": "11", "target": "x"},
		map[string]any{"kind": "asset", "foreign_key": "", "target": "x"},
		map[string]any{"kind": "asset", "foreign_key": "12", "target": ""},
		map[string]any{"kind": "asset", "foreign_key": "13", "target": e.path(e.halleN, "X"), "create_type": "raumschiff"},
	)
	var d *mcpDetailError
	if err == nil || !asDetail(err, &d) {
		t.Fatalf("Fehler: %v", err)
	}
	for _, n := range []int{2, 3, 4, 5, 6, 7, 8, 9, 11, 12, 13, 14, 15} {
		if !strings.Contains("\n"+d.detail, fmt.Sprintf("\nEintrag %d (", n)) {
			t.Errorf("Eintrag %d nicht genannt:\n%s", n, d.detail)
		}
	}
	for _, n := range []int{1, 10} {
		if strings.Contains("\n"+d.detail, fmt.Sprintf("\nEintrag %d (", n)) {
			t.Errorf("Eintrag %d zu Unrecht genannt", n)
		}
	}
	if strings.Contains(err.Error(), "Presse") || !strings.Contains(err.Error(), "ichts gespeichert") {
		t.Errorf("kurzer Text (Protokoll): %s", err)
	}
	// vier neue Ebenen sind zu viel, drei gehen
	lv := func(n int) []map[string]any {
		var out []map[string]any
		names := []string{e.halleN}
		for i := 0; i < n; i++ {
			names = append(names, fmt.Sprintf("E%d %s", i, e.sfx))
			out = append(out, map[string]any{"kind": "asset", "foreign_key": fmt.Sprint(i), "target": e.path(names...), "create_type": "plant"})
		}
		return out
	}
	if _, err := e.propose(e.admin, lv(4)...); err == nil {
		t.Error("vier neue Ebenen angenommen")
	}
	if _, err := e.propose(e.admin, lv(3)...); err != nil {
		t.Errorf("drei neue Ebenen: %v", err)
	}
	// Grenzen
	many := func(n int, create bool) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"kind": "asset", "foreign_key": fmt.Sprint(i), "target": e.path(e.halleN, e.presse1N)}
			if create {
				out[i]["target"], out[i]["create_type"] = e.path(e.halleN, fmt.Sprintf("M%d %s", i, e.sfx)), "plant"
			}
		}
		return out
	}
	if _, err := e.propose(e.admin, many(501, false)...); err == nil {
		t.Error("501 Einträge angenommen")
	}
	if _, err := e.propose(e.admin, many(500, false)...); err != nil {
		t.Errorf("500 Einträge: %v", err)
	}
	if _, err := e.propose(e.admin, many(101, true)...); err == nil {
		t.Error("101 neue Anlagen angenommen")
	}
	if _, err := e.propose(e.admin, many(100, true)...); err != nil {
		t.Errorf("100 neue Anlagen: %v", err)
	}
	if _, err := e.propose(e.admin); err == nil {
		t.Error("ohne Einträge angenommen")
	}
	if n := e.count(`SELECT count(*) FROM mcp_proposals WHERE link_ref = 'sync_profile:' || $1`, e.profile); n != 3 {
		t.Errorf("gespeicherte Vorschläge: %d, erwartet 3", n)
	}
	// Tippfehler in einer Angabe fällt auf
	b := `{"profile_id":"` + e.profile + `","entries":[{"kind":"asset","foreign_key":"1","target":"x","createtype":"plant"}]}`
	if _, err := e.h.mcpSyncMapPropose(e.req(e.admin, "POST", "/mcp", nil, ""), json.RawMessage(b)); err == nil {
		t.Error("unbekannte Angabe angenommen")
	}
	// Profil ohne Quelle: wie in der Oberfläche erst die Quelle
	e.exec(`UPDATE sync_profiles SET source_table = '' WHERE id = $1::uuid`, e.profile)
	if _, err := e.propose(e.admin, lv(1)...); err == nil || !strings.Contains(err.Error(), "Quelle") {
		t.Errorf("ohne Quelle: %v", err)
	}
}

// Liste aus einer Vorlage: Änderungen werden vorgeschlagen, fehlende Anlagen sind Fehler,
// die Zuständigkeit bleibt.
func TestKIZuFromTemplate(t *testing.T) {
	e := newKizuEnv(t)
	e.entry("asset", "1", e.halle)
	e.entry("asset", "2", e.presse2)
	tpl := func(dept string, entries ...extsync.TemplateMapEntry) string {
		t.Helper()
		b, _ := json.Marshal(extsync.TemplatePayload{Format: extsync.TemplateFormat, TargetType: "fault",
			Source: extsync.TemplateSource{Table: "Meldungen", KeyColumns: []string{"Nr"}}, MapEntries: entries})
		id := e.id(`INSERT INTO sync_templates (name, department_id, payload) VALUES ($1, NULLIF($2, '')::uuid, $3::jsonb) RETURNING id::text`, "KIZu "+e.sfx, dept, string(b))
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM sync_templates WHERE id = $1::uuid`, id)
		})
		return id
	}
	run := func(uid, tid string, extra string) (map[string]any, error) {
		out, err := e.h.mcpSyncMapPropose(e.req(uid, "POST", "/mcp", nil, ""), json.RawMessage(`{"profile_id":"`+e.profile+`","template_id":"`+tid+`"`+extra+`}`))
		if err != nil {
			return nil, err
		}
		var m map[string]any
		e.must(json.Unmarshal([]byte(out), &m))
		return m, nil
	}
	good := tpl("", extsync.TemplateMapEntry{Kind: "asset", ForeignKey: "1", Target: e.path(e.halleN, e.presse1N)},
		extsync.TemplateMapEntry{Kind: "asset", ForeignKey: "2", Target: e.path(e.halleN, e.presse2N)},
		extsync.TemplateMapEntry{Kind: "category", ForeignKey: "7", Target: e.cMN},
		extsync.TemplateMapEntry{Kind: "category", ForeignKey: "8"})
	m, err := run(e.admin, good, "")
	if err != nil || m["changed_numbers"] != float64(2) || m["unchanged"] != float64(1) {
		t.Fatalf("%v %v", m, err)
	}
	pid := m["proposal_id"].(string)
	if rec := e.apply(e.admin, pid, kizuForm(e.page(e.admin, pid).Body.String())); rec.Code != http.StatusSeeOther || e.target("asset", "1") != e.presse1 || e.target("category", "7") != e.catMechanik {
		t.Errorf("Vorlage übernommen: %d", rec.Code)
	}
	if _, err := run(e.admin, good, `,"entries":[]`); err == nil {
		t.Error("Vorlage und Einträge zusammen angenommen")
	}
	secret := "Geheim " + e.sfx
	bad := tpl("", extsync.TemplateMapEntry{Kind: "asset", ForeignKey: "1", Target: e.path(e.halleN, secret)})
	var d *mcpDetailError
	if _, err := run(e.admin, bad, ""); err == nil || !asDetail(err, &d) || !strings.Contains(d.detail, secret) {
		t.Errorf("fehlende Anlage: %v", err)
	}
	// ohne „Fremddatenbanken lesen“ keine Werte der Vorlage
	ed := e.editor("kizu-t", "", permSyncView, permSyncEdit, "infrastructure.edit")
	if _, err := run(ed, bad, ""); err == nil || asDetail(err, &d) && strings.Contains(d.detail, secret) || strings.Contains(err.Error(), secret) {
		t.Errorf("Werte der Vorlage ohne mcp.read_external: %v", err)
	}
	// Vorlage einer anderen Abteilung nur mit dem Recht überall
	sub := e.dept("KIZu A1 ")
	e.exec(`UPDATE departments SET parent_id = $2::uuid WHERE id = $1::uuid`, sub, e.deptA)
	other := tpl(sub, extsync.TemplateMapEntry{Kind: "category", ForeignKey: "7", Target: e.catEN})
	onlyA := e.editor("kizu-ab", e.deptA, permSyncView, permSyncEdit)
	if _, err := run(onlyA, other, ""); err == nil || !strings.Contains(err.Error(), "genau dieser Abteilung") {
		t.Errorf("Vorlage einer anderen Abteilung: %v", err)
	}
}

// Über das Werkzeug-Verzeichnis: Schlüssel, Sperren, request_id, Protokoll ohne Werte.
func TestKIZuToolCall(t *testing.T) {
	e := newKizuEnv(t)
	tl, ok := mcpLookup("sync_map_propose")
	if !ok || !tl.Write || tl.ReadOnly || tl.Destructive {
		t.Fatalf("Werkzeug: %+v", tl)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM mcp_calls WHERE user_id = $1::uuid`, e.admin)
	})
	call := func(args map[string]any) (string, bool) {
		b, _ := json.Marshal(args)
		return e.h.mcpCallTool(e.req(e.admin, "POST", "/mcp", nil, ""), mcpToken{Scope: mcpScopeWrite, Prefix: "pdhmcp_KZ", UserID: e.admin}, tl, b)
	}
	secret := "Geheim " + e.sfx
	out, isErr := call(map[string]any{"profile_id": e.profile, "entries": []any{map[string]any{"kind": "asset", "foreign_key": "4711", "target": secret}}})
	if !isErr || !strings.Contains(out, "Eintrag 1") || !strings.Contains(out, secret) {
		t.Errorf("Fehlerliste: %v %s", isErr, out)
	}
	args := map[string]any{"profile_id": e.profile, "request_id": "kizu-" + e.sfx, "reason": secret,
		"entries": []any{map[string]any{"kind": "asset", "foreign_key": "4711", "target": e.path(e.halleN, secret), "create_type": "plant"}}}
	a, isErr := call(args)
	b, isErr2 := call(args)
	if isErr || isErr2 || a != b {
		t.Errorf("request_id: %s / %s", a, b)
	}
	if n := e.count(`SELECT count(*) FROM mcp_proposals WHERE link_ref = 'sync_profile:' || $1`, e.profile); n != 1 {
		t.Errorf("Vorschläge: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND tool = 'sync_map_propose'
		AND (args::text || error || result) LIKE '%' || $2 || '%'`, e.admin, secret); n != 0 {
		t.Error("Werte im Protokoll")
	}
	if n := e.count(`SELECT count(*) FROM mcp_calls WHERE user_id = $1::uuid AND ok AND result_ref LIKE 'mcp_proposal:%' AND args->>'profile_id' = $2`, e.admin, e.profile); n != 1 {
		t.Error("Protokoll ohne Verweis")
	}
	e.h.mirror = MirrorInfo{On: true}
	if out, isErr = call(map[string]any{"profile_id": e.profile}); !isErr || !strings.Contains(out, "Spiegel") {
		t.Errorf("Spiegel: %s", out)
	}
}

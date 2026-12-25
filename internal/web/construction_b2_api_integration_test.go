//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/calc"
	"pdh/internal/modules/faults"
)

// Paket B2: /api/v1, App, Copilot/KI, Abgleich, Import/Export und Berechnete Werte.
// Aufbau wie B1: Halle (frei) › Linie (im Bau, oberster Knoten) › Presse (verborgen).

type b2Env struct {
	*b5Env
	a          *covApp
	out, in    covPerson // Nicht-Mitglied, Mitglied
	presseName string
}

func newB2Env(t *testing.T) *b2Env {
	e := &b2Env{b5Env: newB5Env(t)}
	role := "b2r" + e.sfx
	mk := func(name string) covPerson {
		uid := e.user(name, role, false)
		for _, p := range []string{"infrastructure.view", "infrastructure.edit", "faults.view", "faults.edit",
			"maintenance.view", "maintenance.edit", "it.view", "it.edit"} {
			e.grant(uid, p, "", true)
		}
		return covPerson{key: name, uid: uid, role: role}
	}
	e.out, e.in = mk("b2out"), mk("b2in")
	e.member(e.in.uid)
	e.a = newCovApp(t, e.b5Env)
	e.build()
	e.warm()
	e.a.h.forgetConstruction()
	e.presseName = e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.presse)
	return e
}

// ctx: Kontext einer angemeldeten Person (Web, Copilot, KI-Zugang).
func (e *b2Env) ctx(p covPerson) context.Context {
	u := p.user()
	u.Active = true
	return context.WithValue(context.Background(), "user", u)
}

func (e *b2Env) req(p covPerson, method, path string) *http.Request {
	return httptest.NewRequest(method, path, nil).WithContext(e.ctx(p))
}

// both: das Nicht-Mitglied erfährt nichts, das Mitglied sieht den Text.
func (e *b2Env) both(what, secret string, read func(p covPerson) string) {
	e.t.Helper()
	if got := read(e.out); strings.Contains(got, secret) {
		e.t.Errorf("%s: Nicht-Mitglied sieht %q: %.400s", what, secret, got)
	}
	if got := read(e.in); !strings.Contains(got, secret) {
		e.t.Errorf("%s: Mitglied sieht %q nicht: %.400s", what, secret, got)
	}
}

func b2JSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestConstructionB2APIInfra(t *testing.T) {
	e := newB2Env(t)
	list := "/api/v1/infrastructure/?limit=1000" // nur oberste Knoten: hier zählt allein das Nicht-Mitglied
	if b := e.a.do(e.out, http.MethodGet, list, "", "").Body.String(); strings.Contains(b, e.presseName) {
		t.Errorf("/api/v1 Liste: %s", b)
	}
	for name, path := range map[string]string{
		"Kinder": "/api/v1/infrastructure/" + e.linie + "/children",
		"Suche":  "/api/v1/infrastructure/search?q=" + e.sfx,
		"Baum":   "/api/v1/infrastructure/tree",
	} {
		e.both("/api/v1 "+name, e.presseName, func(p covPerson) string {
			return e.a.do(p, http.MethodGet, path, "", "").Body.String()
		})
	}
}

func TestConstructionB2APINames(t *testing.T) {
	e := newB2Env(t)
	body := `{"data":[{"infrastructure_id":"` + e.presse + `","infra_name":"` + e.presseName + `"}]}`
	h := e.a.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	for _, path := range []string{"/api/v1/maintenance/tasks", "/api/v1/it/assets", "/api/v1/inventory/parts",
		"/api/v1/projects/x", "/api/v1/time/entries"} {
		e.both(path, e.presseName, func(p covPerson) string {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set("Authorization", "Bearer "+e.token(p.uid))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			return rec.Body.String()
		})
	}
}

// Zeit auf einen Vorgang an einer gesperrten Anlage starten (Web und /api/v1).
func TestConstructionB2APITime(t *testing.T) {
	e := newB2Env(t)
	fault := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ('B2 Zeit', '', 'low', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, e.presse, e.creator)
	t.Cleanup(func() { e.exec(`DELETE FROM faults WHERE id = $1::uuid`, fault) })
	api := e.a.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(b5Through))
	}))
	call := func(p covPerson) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/time", strings.NewReader(`{"ref_type":"fault","ref_id":"`+fault+`"}`))
		r.Header.Set("Authorization", "Bearer "+e.token(p.uid))
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, r)
		return rec
	}
	if rec := call(e.out); rec.Code != http.StatusForbidden {
		t.Errorf("Nicht-Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(e.in); !strings.Contains(rec.Body.String(), b5Through) {
		t.Errorf("Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

// Stationsschritt eines Auftrags, der selbst an einer freien Anlage hängt.
func (e *b2Env) station() (task, step string) {
	task = e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'open', now(), $3::uuid, $4::uuid) RETURNING id::text`, "B2 Auftrag "+e.sfx, e.halle, e.out.uid, e.creator)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM maintenance_tasks WHERE id = $1::uuid`, task)
	})
	step = e.id(`INSERT INTO maintenance_task_steps (task_id, checklist_name, station_infra_id, station_name, sort_order, label, item_type)
		VALUES ($1::uuid, 'Sicht', $2::uuid, $3, 1, 'Schutzgitter', 'checkbox') RETURNING id::text`, task, e.presse, e.presseName)
	return task, step
}

func TestConstructionB2APIStation(t *testing.T) {
	e := newB2Env(t)
	task, step := e.station()
	done := func() string {
		return e.id(`SELECT COALESCE(value, '') FROM maintenance_task_steps WHERE id = $1::uuid`, step)
	}

	rec := e.a.do(e.out, http.MethodPost, "/complete/maintenance/"+task+"/steps/"+step, `{"value":"ja","done":true}`, "application/json")
	if rec.Code != http.StatusForbidden || done() != "" {
		t.Errorf("Web-Schritt Nicht-Mitglied: HTTP %d %s, Wert %q", rec.Code, rec.Body.String(), done())
	}
	rec = e.a.do(e.out, http.MethodPost, "/complete/maintenance/"+task+"/steps/"+step+"/photo", "x", "text/plain")
	if rec.Code != http.StatusForbidden {
		t.Errorf("Foto Nicht-Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
	api := e.a.h.APIDepartmentScope(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(b5Through))
	}))
	call := func(p covPerson) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/maintenance/tasks/"+task+"/steps/"+step, strings.NewReader(`{"done":true}`))
		r.Header.Set("Authorization", "Bearer "+e.token(p.uid))
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		return w
	}
	if rec := call(e.out); rec.Code != http.StatusForbidden {
		t.Errorf("/api/v1-Schritt Nicht-Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(e.in); !strings.Contains(rec.Body.String(), b5Through) {
		t.Errorf("/api/v1-Schritt Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
	// andere Kennung desselben Punkts (Alias): die Sperre gilt genauso
	alias := e.id(`SELECT gen_random_uuid()::text`)
	e.exec(`INSERT INTO app_id_aliases (id, target_type, target_id) VALUES ($1::uuid, 'maintenance_step', $2::uuid)`, alias, step)
	t.Cleanup(func() { e.exec(`DELETE FROM app_id_aliases WHERE id = $1::uuid`, alias) })
	step = alias
	if rec := call(e.out); rec.Code != http.StatusForbidden {
		t.Errorf("/api/v1-Schritt über Alias, Nicht-Mitglied: HTTP %d %s", rec.Code, rec.Body.String())
	}
}

func TestConstructionB2APIApp(t *testing.T) {
	e := newAppScanEnv(t)
	e.h.construction = &constructionCache{load: e.h.loadConstructionSnapshot}
	child := e.atEnv.infra("Pruefplatz ", "", e.infra)
	creator := e.user("b2cr", "worker", false)
	project := e.id(`INSERT INTO projects (name, created_by) VALUES ($1, $2::uuid) RETURNING id::text`, "B2 App "+e.sfx, creator)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE infrastructure SET construction_project_id = NULL, construction_since = NULL WHERE id = $1::uuid`, e.infra)
		_, _ = e.pool.Exec(bg, `DELETE FROM projects WHERE id = $1::uuid`, project)
	})
	for _, p := range []string{permAppCreate, "infrastructure.view", "maintenance.edit"} {
		e.grant(e.uid, p, "", true)
	}
	free := e.atEnv.infra("Frei ", "", "")
	task := e.id(`INSERT INTO maintenance_tasks (title, infrastructure_id, priority, status, due_date, assigned_to, created_by)
		VALUES ($1, $2::uuid, 'low', 'in_progress', now(), $3::uuid, $4::uuid) RETURNING id::text`, e.title("B2 Station"), free, e.uid, creator)
	step := e.id(`INSERT INTO maintenance_task_steps (task_id, checklist_name, station_infra_id, station_name, sort_order, label, item_type)
		VALUES ($1::uuid, 'Sicht', $2::uuid, 'Geheimstation', 1, 'Schutzgitter', 'checkbox') RETURNING id::text`, task, child)
	e.exec(`UPDATE infrastructure SET construction_project_id = $1::uuid, construction_since = NOW() WHERE id = $2::uuid`, project, e.infra)
	e.warm()
	r := e.router.(*chi.Mux)
	r.With(e.h.AppAuth).Get("/api/app/v1/assets", e.h.AppAssetsAPI)
	r.With(e.h.AppAuth, e.h.AppWrite).Post("/api/app/v1/work/{type}/{id}/steps/{stepID}", e.h.AppWorkStepAPI)
	childName := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, child)

	rec := e.call("GET", "/api/app/v1/assets", nil, e.key, e.token, "1.0.0")
	if b := rec.Body.String(); strings.Contains(b, childName) || !strings.Contains(b, `"construction":true`) {
		t.Errorf("Anlagenliste der App: %s", b)
	}
	for _, id := range []string{child, e.infra} {
		if code, m := e.scan(appScanBase + "/a/" + id); code != http.StatusForbidden {
			t.Errorf("Scan %s: %d %v", id, code, m)
		}
	}
	res, _ := e.post("/api/app/v1/work/maintenance/"+task+"/steps/"+step, map[string]any{"value": "ja", "done": true}, "")
	if res.Code != http.StatusForbidden {
		t.Errorf("App-Schritt: %d %s", res.Code, res.Body.String())
	}
	if b := e.call("GET", "/api/app/v1/work/maintenance/"+task, nil, e.key, e.token, "1.0.0").Body.String(); strings.Contains(b, "Geheimstation") || strings.Contains(b, childName) {
		t.Errorf("App-Auftragsansicht nennt die Station: %s", b)
	}
}

func TestConstructionB2APICopilot(t *testing.T) {
	e := newB2Env(t)
	d := func(p covPerson) *copilotData {
		return &copilotData{h: e.a.h, userID: p.uid, can: func(string) bool { return true }}
	}
	e.both("Suche", e.presseName, func(p covPerson) string {
		out, err := d(p).search(e.ctx(p), e.sfx, []string{"asset"}, 25)
		return out + b2Err(err)
	})
	e.both("Einzelabruf", e.presseName, func(p covPerson) string {
		out, err := d(p).getRecord(e.ctx(p), "asset", e.presse)
		return out + b2Err(err)
	})
	e.both("Anlagenübersicht", e.presseName, func(p covPerson) string {
		out, err := d(p).assetOverview(e.ctx(p), e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.linie))
		return out + b2Err(err)
	})
	if _, name, err := d(e.out).findAsset(e.ctx(e.out), e.presseName); err == nil {
		t.Errorf("findAsset findet %q", name)
	}
	e.both("Anlagenbaum (KI)", e.presseName, func(p covPerson) string {
		list, err := e.a.h.assetList(e.ctx(p))
		return b2JSON(list) + b2Err(err)
	})
}

func b2Err(err error) string {
	if err == nil {
		return ""
	}
	return " " + err.Error()
}

func TestConstructionB2APISyncMCP(t *testing.T) {
	e := newB2Env(t)
	h := e.a.h
	e.both("Zuordnungsziele des Abgleichs", e.presseName, func(p covPerson) string {
		r := e.req(p, http.MethodGet, "/sync")
		return b2JSON(h.syncMapAssets(r.Context(), r))
	})
	e.both("Namen der Zuordnungsziele", e.presseName, func(p covPerson) string {
		return b2JSON(h.syncMapAssetLabels(e.ctx(p), []string{e.presse}))
	})
	for p, want := range map[*covPerson]bool{&e.out: false, &e.in: true} {
		r := e.req(*p, http.MethodGet, "/sync")
		if got := h.syncMayViewAsset(r, e.presse); got != want {
			t.Errorf("syncMayViewAsset %s = %v", p.key, got)
		}
		if got := h.mcpIOAllowed(r, "infrastructure.view", []string{e.presse})[e.presse]; got != want {
			t.Errorf("mcpIOAllowed %s = %v", p.key, got)
		}
	}
}

// Zuordnung, Exportzuordnung und berechneter Wert an der verborgenen Anlage.
func (e *b2Env) values() (conn, export, mapping string) {
	conn = e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mqtt', $1) RETURNING id::text`, "B2 ein "+e.sfx)
	export = e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('export', 'mqtt', $1) RETURNING id::text`, "B2 aus "+e.sfx)
	mapping = e.id(`INSERT INTO import_mappings (connection_id, source_ref, infrastructure_id, name, note, last_value, last_received_at)
		VALUES ($1::uuid, 'b2/geheim', $2::uuid, 'B2 Geheimdruck', '', '42', now()) RETURNING id::text`, conn, e.presse)
	e.exec(`INSERT INTO export_mappings (connection_id, import_mapping_id, field_name) VALUES ($1::uuid, $2::uuid, 'druck')`, export, mapping)
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM import_export_connections WHERE id IN ($1::uuid, $2::uuid)`, conn, export)
	})
	return conn, export, mapping
}

func b2Inputs(mapping string) []calc.InputRef {
	return []calc.InputRef{{Short: "a", MappingID: mapping}}
}

func TestConstructionB2APIValues(t *testing.T) {
	e := newB2Env(t)
	h := e.a.h
	conn, export, mapping := e.values()
	const secret = "B2 Geheimdruck"
	e.both("Importzuordnungen", secret, func(p covPerson) string {
		l, err := h.importMappings(e.ctx(p), conn)
		return b2JSON(l) + b2Err(err)
	})
	e.both("Exportquellen", secret, func(p covPerson) string {
		l, err := h.availableExportSources(e.ctx(p))
		return b2JSON(l) + b2Err(err)
	})
	e.both("Exportzuordnungen", secret, func(p covPerson) string {
		l, err := h.exportMappings(e.ctx(p), export)
		return b2JSON(l) + b2Err(err)
	})
	// Der Exportlauf selbst bleibt vollständig.
	if l, err := h.exportMappingsAll(e.ctx(e.out), export); err != nil || len(l) != 1 {
		t.Errorf("Exportlauf: %d %v", len(l), err)
	}
	e.both("Auswahl für berechnete Werte", secret, func(p covPerson) string {
		c, err := h.calcStore().Candidates(context.Background(), e.sfx, 50, "")
		if len(c) == 0 {
			c, err = h.calcStore().Candidates(context.Background(), "", 0, "")
		}
		return b2JSON(h.calcCandidatesFor(e.ctx(p), c)) + b2Err(err)
	})
	if h.constructionInputsLocked(e.ctx(e.in), b2Inputs(mapping)) || !h.constructionInputsLocked(e.ctx(e.out), b2Inputs(mapping)) {
		t.Error("Formel mit gesperrtem Eingang")
	}
}

// Ähnliche Fälle nennen keine Störung einer fremden Anlage im Bau.
func TestConstructionB2APISimilar(t *testing.T) {
	e := newB2Env(t)
	mk := func(title, infra, status string) string {
		id := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, resolution, created_by)
			VALUES ($1, 'Hydraulikpumpe verliert Druck und pfeift', 'low', $2, $3::uuid, NULLIF($4,''), $5::uuid) RETURNING id::text`,
			title, status, infra, map[string]string{"resolved": "Dichtung getauscht"}[status], e.creator)
		t.Cleanup(func() { e.exec(`DELETE FROM faults WHERE id = $1::uuid`, id) })
		return id
	}
	mk("Hydraulikpumpe verliert Druck B2GEHEIM", e.presse, "resolved")
	free := mk("Hydraulikpumpe verliert Druck", e.halle, "detected")
	repo := faults.NewRepository(e.pool)
	f, err := repo.GetByID(context.Background(), free)
	e.must(err)
	cases, err := repo.FindSimilar(context.Background(), f, 20)
	e.must(err)
	if s := b2JSON(cases); strings.Contains(s, "B2GEHEIM") {
		t.Errorf("ähnliche Fälle: %s", s)
	}
}

// Der Kasten „Stückliste“ eines freien Vorgangs nennt keine Liste einer Anlage im Bau.
func TestConstructionB2APIBomCard(t *testing.T) {
	e := newB2Env(t)
	for _, p := range []string{"inventory.view", "inventory.reserve", "inventory.remove"} {
		e.grant(e.out.uid, p, "", true)
		e.grant(e.in.uid, p, "", true)
	}
	e.warm()
	fault := e.id(`INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by)
		VALUES ('B2 Frei', '', 'low', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, e.halle, e.creator)
	bom := e.id(`INSERT INTO part_boms (name, infrastructure_id) VALUES ($1, $2::uuid) RETURNING id::text`, "B2 Geheimliste "+e.sfx, e.presse)
	t.Cleanup(func() {
		e.exec(`DELETE FROM part_bom_uses WHERE ref_id = $1::uuid`, fault)
		e.exec(`DELETE FROM faults WHERE id = $1::uuid`, fault)
		e.exec(`DELETE FROM part_boms WHERE id = $1::uuid`, bom)
	})
	e.exec(`INSERT INTO part_bom_uses (kind, ref_id, bom_id, bom_name, factor) VALUES ($1, $2::uuid, $3::uuid, $4, 1)`,
		b2Kind(t), fault, bom, "B2 Geheimliste "+e.sfx)
	e.both("Stücklisten-Kasten", "B2 Geheimliste", func(p covPerson) string {
		return e.a.do(p, http.MethodGet, "/inventory/boms/card/fault/"+fault, "", "").Body.String()
	})
}

func b2Kind(t *testing.T) string {
	k, ok := bomKindOf("fault")
	if !ok {
		t.Fatal("Art fault unbekannt")
	}
	return string(k)
}

// Kachel „Anlagen im Bau“: nur, wer die Anlage sehen darf.
func TestConstructionB2APIWidget(t *testing.T) {
	d, ok := widgetDef("list_construction")
	if !ok {
		t.Fatal("Widget fehlt")
	}
	if d.Perm != "infrastructure.view|infrastructure.edit" || d.Category != catLists || d.Empty == "" {
		t.Errorf("Katalog: %q %q %q", d.Perm, d.Category, d.Empty)
	}
	if out := renderWidgetBody(t, widgetBody{Def: d, Data: []listItem{{Title: "Zeile eins", URL: "/x/1"}}}); !strings.Contains(out, `href="/x/1"`) {
		t.Errorf("Kachel zeigt die Zeile nicht: %s", out)
	}
	e := newB2Env(t)
	noView := e.user("b2nv", "b2n"+e.sfx, false) // Mitglied ohne Recht an Anlagen
	e.member(noView)
	e.a.h.forgetConstruction()
	load := func(uid, role string) string {
		u := &users.User{ID: uid, Role: users.Role(role), Active: true}
		ctx := context.WithValue(context.Background(), "user", u)
		data, err := d.load(e.a.h, ctx, uid, WidgetInstance{ID: "x", Type: d.Type}, func(string) bool { return true })
		e.must(err)
		return b2JSON(data)
	}
	linie := e.id(`SELECT name FROM infrastructure WHERE id = $1::uuid`, e.linie)
	if got := load(e.in.uid, e.in.role); !strings.Contains(got, linie) || !strings.Contains(got, "/infrastructure/"+e.linie) || !strings.Contains(got, e.projectName) {
		t.Errorf("Mitglied: %s", got)
	}
	for who, got := range map[string]string{"Nicht-Mitglied": load(e.out.uid, e.out.role), "ohne Anlagenrecht": load(noView, "b2n"+e.sfx)} {
		if strings.Contains(got, linie) || strings.Contains(got, e.linie) || strings.Contains(got, e.projectName) {
			t.Errorf("%s: %s", who, got)
		}
	}
}

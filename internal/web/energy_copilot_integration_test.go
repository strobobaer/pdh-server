//go:build integration

// Copilot auf „Messstellen“ gegen eine echte PostgreSQL (ohne KI-Anbieter).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestEnergyCopilot ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/energie"
	"pdh/internal/modules/faults"
)

func (e *versionWebEnv) copilotReq(body url.Values, id string) *http.Request {
	r := httptest.NewRequest("POST", "/copilot/proposals/x/apply", strings.NewReader(body.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rc := chi.NewRouteContext()
	rc.URLParams.Add("id", id)
	ctx := context.WithValue(r.Context(), chi.RouteCtxKey, rc)
	return r.WithContext(context.WithValue(ctx, "user", &users.User{ID: e.uid, Role: "admin"}))
}

func (e *versionWebEnv) copilot(t *testing.T) (*copilotData, *copilotEnergy) {
	t.Helper()
	c := e.h.buildEnergyCopilot(e.copilotReq(nil, ""))
	if c == nil {
		t.Fatal("kein Zugriff auf die Messstellen")
	}
	return &copilotData{h: e.h, userID: e.uid, energy: c, can: func(string) bool { return true }}, c
}

type energyRowIn map[string]any

func (e *versionWebEnv) propose(t *testing.T, rows ...energyRowIn) (*mappingProposal, string) {
	t.Helper()
	d, c := e.copilot(t)
	raw, _ := json.Marshal(map[string]any{"summary": "Vorschlag", "rows": rows})
	out, err := d.exec(context.Background(), "propose_energy", raw)
	if err != nil {
		t.Fatal(err)
	}
	return c.Proposal, out
}

func (e *versionWebEnv) apply(t *testing.T, id, rows string) (int, applyResult) {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.CopilotProposalApplyWeb(w, e.copilotReq(url.Values{"rows": {rows}}, id))
	var res applyResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	return w.Code, res
}

func (e *versionWebEnv) day(n int) string { return e.today.AddDate(0, 0, n).Format("2006-01-02") }

func (e *versionWebEnv) versions(t *testing.T) []energie.Version {
	t.Helper()
	vs, err := e.st.Versions(context.Background(), e.v)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

// newCopilotVersionEnv: Vorschläge der Testperson verschwinden mit ihr (ON DELETE CASCADE).
func newCopilotVersionEnv(t *testing.T) *versionWebEnv {
	e := newVersionWebEnv(t)
	e.perms = map[string]bool{permEnergyView: true, permEnergyEdit: true, permEnergyAdmin: true}
	return e
}

func TestEnergyCopilotProposeAndApply(t *testing.T) {
	e := newCopilotVersionEnv(t)
	d, _ := e.copilot(t)
	list, err := d.exec(context.Background(), "energy_meters", []byte(`{"only_calculated":true,"query":"`+e.vk+`"}`))
	if err != nil || !strings.Contains(list, e.v) || strings.Contains(list, e.a) || !strings.Contains(list, "["+e.ak+"]") {
		t.Fatalf("energy_meters: %s %v", list, err)
	}
	p, out := e.propose(t, energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(10)})
	if !strings.Contains(out, `"uebernehmbar":1`) || strings.Contains(out, p.Rows[0].StandMeter) {
		t.Errorf("Ausgabe: %s", out)
	}
	if r := p.Rows[0]; r.FormulaOld != "["+e.ak+"]" || !strings.Contains(r.Label, "Summe V ["+e.vk+"]") || r.AssetPath == "" {
		t.Errorf("Gegenüberstellung: %+v", r)
	}
	if n := len(e.versions(t)); n != 1 {
		t.Fatalf("der Vorschlag hat gespeichert: %d", n)
	}
	// die Zeile geht nicht doppelt; eine weitere Fassung kommt mit dem nächsten Vorschlag
	if code, res := e.apply(t, p.ID, "0"); code != 200 || res.Created != 1 || len(res.Errors) != 0 {
		t.Fatalf("Zeile 1: %d %+v", code, res)
	}
	if _, res := e.apply(t, p.ID, "0"); res.Created != 0 || res.Skipped != 1 || len(res.Errors) != 0 {
		t.Fatalf("noch einmal: %+v", res)
	}
	p, _ = e.propose(t, energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*3", "valid_from": e.day(20)})
	if _, res := e.apply(t, p.ID, "0"); res.Created != 1 {
		t.Fatalf("zweite Fassung: %+v", res)
	}
	vs := e.versions(t)
	if len(vs) != 3 || vs[0].Formula != "["+e.ak+"]*3" || vs[0].Status != energie.StatusPlanned || vs[0].CreatedBy != "Eva Muster" {
		t.Fatalf("Fassungen: %+v", vs)
	}
	// geplante Fassung ändern
	p, _ = e.propose(t, energyRowIn{"op": "change", "meter_id": e.v, "version_id": vs[1].ID, "formula": "[" + e.ak + "]*4", "valid_from": e.day(11)})
	if r := p.Rows[0]; !r.Valid || r.FormulaOld != "["+e.ak+"]*2" || r.ValidFromOld != e.day(10) || r.ValidUntil != e.day(19) {
		t.Errorf("Änderung: %+v", r)
	}
	if _, res := e.apply(t, p.ID, "0"); res.Changed != 1 || len(e.versions(t)) != 3 {
		t.Errorf("Änderung übernehmen: %+v", res)
	}
}

func TestEnergyCopilotRejects(t *testing.T) {
	e := newCopilotVersionEnv(t) // auch als Bereichsadministrator nie rückwirkend
	f := "[" + e.ak + "]*2"
	rows := []energyRowIn{
		{"op": "add", "meter_id": e.v, "formula": f, "valid_from": e.day(-1)},
		{"op": "add", "meter_id": e.v, "formula": f, "valid_from": e.day(0)},
		{"op": "add", "meter_id": e.v, "formula": f},
		{"op": "add", "meter_id": e.a, "formula": f, "valid_from": e.day(5)},
		{"op": "add", "meter_id": e.v, "formula": "[GIBT-ES-NICHT]", "valid_from": e.day(5)},
		{"op": "add", "meter_id": e.v, "formula": "[" + e.vk + "]", "valid_from": e.day(5)},
		{"op": "add", "meter_id": e.v, "formula": "MAX([" + e.ak + "]; 1)", "valid_from": e.day(6)},
		{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]", "valid_from": e.day(7)},
		{"op": "delete", "meter_id": e.v},
		{"op": "add", "meter_id": "00000000-0000-7000-8000-000000000001", "formula": f, "valid_from": e.day(5)}}
	for i, want := range []string{errEnergyPast, errEnergyPast, "Datum", "Fassungen", "nbekannte Messstelle", "Zirkelbezug", "Funktionen", "gilt an dem Tag schon", errProposalDelete, errMeterUnknown} {
		p, _ := e.propose(t, rows[i])
		if r := p.Rows[0]; r.Valid || !strings.Contains(r.Problem, want) {
			t.Errorf("Zeile %d: %q, erwartet %q", i+1, r.Problem, want)
		}
		if _, res := e.apply(t, p.ID, "0"); res.Created+res.Changed != 0 || len(res.Errors) != 1 || len(e.versions(t)) != 1 {
			t.Errorf("abgelehnte Zeile %d übernommen: %+v", i+1, res)
		}
	}
}

func TestEnergyCopilotStale(t *testing.T) {
	e := newCopilotVersionEnv(t)
	p, _ := e.propose(t, energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(10)})
	if w := e.save(t, map[string]any{"valid_from": e.day(30), "formula": "[" + e.ak + "]*9"}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_, res := e.apply(t, p.ID, "0")
	if res.Created != 0 || len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error, "seit dem Vorschlag geändert") || len(e.versions(t)) != 2 {
		t.Errorf("veralteter Vorschlag: %+v", res)
	}
	// Vorschlag von gestern für „morgen“: der Tag ist heute, also rückwirkend
	p, _ = e.propose(t, energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(1)})
	if _, err := e.pool.Exec(context.Background(), `UPDATE copilot_proposals SET rows = jsonb_set(rows, '{0,valid_from}', to_jsonb($2::text)) WHERE id = $1::uuid`, p.ID, e.day(0)); err != nil {
		t.Fatal(err)
	}
	if _, res := e.apply(t, p.ID, "0"); res.Created != 0 || len(res.Errors) != 1 || res.Errors[0].Error != errEnergyPast {
		t.Errorf("Tag ist inzwischen heute: %+v", res)
	}
}

func TestEnergyCopilotRights(t *testing.T) {
	e := newCopilotVersionEnv(t)
	ctx := context.Background()
	row := energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(10)}
	p, _ := e.propose(t, row)
	e.perms[permEnergyEdit] = false
	if code, _ := e.apply(t, p.ID, "0"); code != http.StatusForbidden || len(e.versions(t)) != 1 {
		t.Errorf("Recht entzogen: %d", code)
	}
	d, c := e.copilot(t)
	raw, _ := json.Marshal(map[string]any{"summary": "x", "rows": []any{row}})
	if _, err := d.exec(ctx, "propose_energy", raw); err == nil || c.Proposal != nil {
		t.Error("Vorschlag ohne energy.edit")
	}
	e.perms[permEnergyView] = false
	if e.h.buildEnergyCopilot(e.copilotReq(nil, "")) != nil {
		t.Error("ohne energy.view kein Zugriff")
	}
	e.perms = map[string]bool{permEnergyView: true, permEnergyEdit: true}

	// fremde Messstellen: nicht in der Liste, nicht als neuer Bezug
	second := &energie.Meter{Key: e.ak + "-B", Name: "B", InfraID: e.infra, Kind: energie.KindCounter, Active: true, Formula: "1"}
	if _, err := e.st.Save(ctx, second, ""); err != nil {
		t.Fatal(err)
	}
	d, c = e.copilot(t)
	all := c.Meters
	c.Meters = func() ([]energie.Meter, error) {
		list, err := all()
		var out []energie.Meter
		for _, m := range list {
			if m.ID != e.a {
				out = append(out, m)
			}
		}
		return out, err
	}
	list, err := d.exec(ctx, "energy_meters", []byte(`{"limit":100,"query":"Zähler A"}`))
	if err != nil || strings.Contains(list, e.a) {
		t.Errorf("fremde Messstelle in der Liste: %s %v", list, err)
	}
	row2 := energyRowIn{"op": "add", "meter_id": second.ID, "formula": "[" + e.ak + "]", "valid_from": e.day(10)}
	raw, _ = json.Marshal(map[string]any{"summary": "x", "rows": []any{row, row2}})
	if _, err := d.exec(ctx, "propose_energy", raw); err != nil {
		t.Fatal(err)
	}
	if r := c.Proposal.Rows; !r[0].Valid || r[1].Valid || !strings.Contains(r[1].Problem, "nbekannte Messstelle") {
		t.Errorf("Bezug: eigener bleibt, neuer fremder nicht: %+v", r)
	}
	// Recht nur an anderen Messstellen
	c.CanEdit = func(id string) bool { return id != e.v }
	if _, err := d.exec(ctx, "propose_energy", raw); err != nil || c.Proposal.Rows[0].Problem != errMeterEditDenied {
		t.Errorf("ohne Recht an der Messstelle: %+v %v", c.Proposal, err)
	}
	// Bearbeiten ohne Ansehen: kein Vorschlag, denn „bisher“ würde eine geplante Formel verraten
	c.CanEdit = func(string) bool { return true }
	c.CanView = func(id string) bool { return id != e.v }
	if _, err := d.exec(ctx, "propose_energy", raw); err != nil || c.Proposal.Rows[0].Valid || c.Proposal.Rows[0].Problem != errMeterEditDenied {
		t.Errorf("ohne Ansehen der Messstelle: %+v %v", c.Proposal, err)
	}
	// Vorschlag einer anderen Person
	if _, err := e.h.loadProposal(ctx, p.ID, e.a); err == nil {
		t.Error("fremder Vorschlag lesbar")
	}
}

// Mit echten Rechten je Abteilung: Der Copilot nennt keine fremde Anlage, schlägt nur für
// Messstellen der eigenen Abteilung vor – und die Seite kennt ihn nur im neuen Rahmen mit Claude.
func TestEnergyCopilotDepartments(t *testing.T) {
	e := newGaugeEnv(t)
	e.inRepoRoot()
	e.h.users = users.NewService(users.NewRepository(e.pool), "test", 1)
	ctx := context.Background()
	st := energie.NewStore(e.pool)
	place := func(name, dept string) string {
		return e.id(`INSERT INTO infrastructure (name, type, department_id) VALUES ($1 || $2::text, 'plant', $3::uuid) RETURNING id::text`, name, e.sfx, dept)
	}
	meter := func(key, infra string) string {
		m := &energie.Meter{Key: key + e.sfx, Name: key + " " + e.sfx, InfraID: infra, Kind: energie.KindInstant, Formula: "1", Active: true}
		if _, err := st.Save(ctx, m, ""); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Delete(context.Background(), m.ID) })
		return m.ID
	}
	own, foreign := meter("ECO", place("Eigen", e.dA)), meter("ECF", place("Geheim", e.dB))
	for id, f := range map[string]string{own: "11+1", foreign: "41+1"} {
		if _, err := st.SaveVersion(ctx, energie.VersionInput{MeterID: id, Formula: f, ValidFrom: st.Today().AddDate(0, 0, 9)}, ""); err != nil {
			t.Fatal(err)
		}
	}
	uid := e.person("ecop", permEnergyView+"@"+e.dA, permEnergyEdit+"@"+e.dA)

	var list string
	var p *mappingProposal
	day := st.Today().AddDate(0, 0, 5).Format("2006-01-02")
	e.serve("/copilot/ask", func(w http.ResponseWriter, r *http.Request) {
		c := e.h.buildEnergyCopilot(r)
		if c == nil {
			t.Fatal("kein Zugriff")
		}
		d := &copilotData{h: e.h, userID: uid, energy: c, can: func(string) bool { return true }}
		var err error
		if list, err = d.exec(ctx, "energy_meters", []byte(`{"limit":100,"query":"`+e.sfx+`"}`)); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"summary": "x", "rows": []any{
			energyRowIn{"op": "add", "meter_id": own, "formula": "2", "valid_from": day},
			energyRowIn{"op": "add", "meter_id": foreign, "formula": "2", "valid_from": day}}})
		if _, err = d.exec(ctx, "propose_energy", raw); err != nil {
			t.Fatal(err)
		}
		p = c.Proposal
	}, e.req("POST", "/copilot/ask", uid, nil))
	if !strings.Contains(list, own) || strings.Contains(list, "Geheim") {
		t.Errorf("Liste nennt eine fremde Anlage: %s", list)
	}
	if !strings.Contains(list, foreign) || !strings.Contains(list, "11+1") || strings.Contains(list, "41+1") {
		t.Errorf("geplante Fassungen nur mit Ansichtsrecht an der Messstelle: %s", list)
	}
	if !p.Rows[0].Valid || p.Rows[1].Valid || strings.Contains(p.Rows[1].AssetPath, "Geheim") {
		t.Errorf("Vorschlag: %+v", p.Rows)
	}

	page := func() string {
		w := e.serve("/energy/meters", e.h.EnergyMetersPage, e.req("GET", "/energy/meters", uid, nil))
		if w.Code != 200 {
			t.Fatalf("Seite: %d", w.Code)
		}
		return w.Body.String()
	}
	claude := faults.NewService(faults.NewRepository(e.pool), faults.NewCopilot("sk-ant-test-0000000000", "", "", "", nil))
	ollama := faults.NewService(faults.NewRepository(e.pool), faults.NewCopilot("", "", "", "", nil))
	const hint = "kommt Presse 4 in die Hallensumme"
	e.h.faults = claude
	if body := page(); bootValue(t, body, "copilotConn") != "" || strings.Contains(body, hint) {
		t.Error("klassischer Rahmen ist nicht unverändert")
	}
	e.exec(`UPDATE users SET ui_frame = 'new' WHERE id = $1::uuid`, uid)
	if body := page(); bootValue(t, body, "copilotConn") != proposalEnergy || !strings.Contains(body, hint) {
		t.Error("neuer Rahmen: Kennung oder Beispiel fehlt")
	}
	e.h.faults = ollama
	if body := page(); bootValue(t, body, "copilotConn") != "" || strings.Contains(body, hint) {
		t.Error("ohne Claude erscheint der Hinweis")
	}

	// ohne Ansichtsrecht: /copilot/ask lehnt ab, bevor ein Anbieter gefragt wird
	r := e.req("POST", "/copilot/ask?q=Hallo&conn=energy", e.person("ecnone"), nil)
	if w := e.serve("/copilot/ask", e.h.CopilotAskWeb, r); w.Code != http.StatusForbidden {
		t.Errorf("ohne energy.view: %d %s", w.Code, w.Body.String())
	}
}

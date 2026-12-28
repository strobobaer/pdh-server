//go:build integration

// Befunde der Prüfung 0.82.477: eine Zeile je Messstelle, Stand über Bezüge, gleichzeitiges
// Übernehmen, verborgene Bezüge, nur Energie-Werkzeuge.
package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/energie"
	"pdh/internal/modules/faults"
)

// calcMeter legt eine weitere berechnete Messstelle der Testanlage an.
func (e *versionWebEnv) calcMeter(t *testing.T, suffix, formula string) *energie.Meter {
	t.Helper()
	m := &energie.Meter{Key: e.vk + suffix, Name: "Summe " + suffix, InfraID: e.infra, Kind: energie.KindCounter, Active: true, Formula: formula}
	if _, err := e.st.Save(context.Background(), m, ""); err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *versionWebEnv) plan(t *testing.T, meter, formula string, day int) string {
	t.Helper()
	res, err := e.st.SaveVersion(context.Background(), energie.VersionInput{MeterID: meter, Formula: formula, ValidFrom: e.today.AddDate(0, 0, day)}, "")
	if err != nil {
		t.Fatal(err)
	}
	return res.Version.ID
}

func (e *versionWebEnv) plannedOf(t *testing.T, meter string) []energie.Version {
	t.Helper()
	all, err := e.st.PlannedVersions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return all[meter]
}

func (e *versionWebEnv) storedRows(t *testing.T, id string) []proposalRow {
	t.Helper()
	p, err := e.h.loadProposal(context.Background(), id, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	return p.Rows
}

func TestEnergyCopilotOneRowPerMeter(t *testing.T) {
	e := newCopilotVersionEnv(t)
	vid := e.plan(t, e.v, "["+e.ak+"]*2", 10)
	p, _ := e.propose(t,
		energyRowIn{"op": "change", "meter_id": e.v, "version_id": vid, "formula": "[" + e.ak + "]*3", "valid_from": e.day(10)},
		energyRowIn{"op": "change", "meter_id": strings.ToUpper(e.v), "version_id": vid, "formula": "[" + e.ak + "]*4", "valid_from": e.day(12)},
		energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*5", "valid_from": e.day(20)})
	for i, r := range p.Rows {
		if (i == 0) != r.Valid || (i > 0 && !strings.Contains(r.Problem, "nacheinander")) {
			t.Errorf("Zeile %d: %+v", i+1, r)
		}
	}
	_, res := e.apply(t, p.ID, "0,1,2")
	if pl := e.plannedOf(t, e.v); res.Changed != 1 || len(res.Errors) != 2 || len(pl) != 1 || pl[0].Formula != "["+e.ak+"]*3" {
		t.Errorf("nur die erste Zeile: %+v %+v", res, pl)
	}
}

// Eine Zeile ändert einen (auch mittelbaren) Bezug einer anderen: die eigene Übernahme zählt nicht
// als fremde Änderung, eine echte fremde dazwischen schon.
func TestEnergyCopilotRowsReferToEachOther(t *testing.T) {
	e := newCopilotVersionEnv(t)
	mid := e.calcMeter(t, "-M", "["+e.vk+"]")
	top := e.calcMeter(t, "-T", "["+mid.Key+"]")
	propose := func(day int, factor string) *mappingProposal {
		p, _ := e.propose(t,
			energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*" + factor, "valid_from": e.day(day)},
			energyRowIn{"op": "add", "meter_id": top.ID, "formula": "[" + mid.Key + "]*" + factor, "valid_from": e.day(day)})
		return p
	}
	if _, res := e.apply(t, propose(10, "2").ID, "0,1"); res.Created != 2 || len(res.Errors) != 0 {
		t.Errorf("zusammen: %+v", res)
	}
	p := propose(20, "3")
	if _, res := e.apply(t, p.ID, "0"); res.Created != 1 {
		t.Fatalf("Zeile 1: %+v", res)
	}
	if _, res := e.apply(t, p.ID, "1"); res.Created != 1 || len(res.Errors) != 0 {
		t.Errorf("Zeile 2 später: %+v", res)
	}
	p = propose(30, "4")
	if _, res := e.apply(t, p.ID, "0"); res.Created != 1 {
		t.Fatalf("Zeile 1: %+v", res)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE energy_meters SET unit = 'MWh' WHERE id = $1::uuid`, e.a); err != nil {
		t.Fatal(err)
	}
	if _, res := e.apply(t, p.ID, "1"); res.Created != 0 || len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error, "seit dem Vorschlag geändert") {
		t.Errorf("fremde Änderung am mittelbaren Bezug: %+v", res)
	}
}

// Gleichzeitige Aufrufe: jeder Vermerk bleibt stehen, keine Zeile läuft doppelt.
func TestEnergyCopilotParallelApply(t *testing.T) {
	e := newCopilotVersionEnv(t)
	other := e.calcMeter(t, "-P", "["+e.ak+"]")
	p, _ := e.propose(t,
		energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(10)},
		energyRowIn{"op": "add", "meter_id": other.ID, "formula": "[" + e.ak + "]*3", "valid_from": e.day(10)})
	ctx := context.Background()
	hold, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Rollback(ctx)
	if _, err := hold.Exec(ctx, `LOCK TABLE energy_meters IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	res := make([]applyResult, 3)
	for i, rows := range []string{"0", "1", "0,1"} {
		wg.Add(1)
		go func() { defer wg.Done(); _, res[i] = e.apply(t, p.ID, rows) }()
	}
	time.Sleep(1500 * time.Millisecond) // alle drei haben den Vorschlag gelesen und warten
	_ = hold.Rollback(ctx)
	wg.Wait()
	created, skipped := 0, 0
	for _, r := range res {
		created, skipped = created+r.Created, skipped+r.Skipped
		if len(r.Errors) != 0 {
			t.Errorf("Fehler: %+v", r)
		}
	}
	rows := e.storedRows(t, p.ID)
	if created != 2 || skipped != 2 || !rows[0].Applied || !rows[1].Applied || len(e.plannedOf(t, e.v)) != 1 || len(e.plannedOf(t, other.ID)) != 1 {
		t.Errorf("angelegt %d, übersprungen %d, Vermerke %v/%v", created, skipped, rows[0].Applied, rows[1].Applied)
	}
}

// Mit nur einer Datenbankverbindung: Unter der Sperre holt das Übernehmen keine zweite.
func TestEnergyCopilotApplyOneConnection(t *testing.T) {
	e := newCopilotVersionEnv(t)
	p, _ := e.propose(t, energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(10)})
	cfg, err := pgxpool.ParseConfig(os.Getenv("PDH_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns, cfg.MinConns = 1, 0
	one, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	h := &Handler{db: one, hasPermHook: e.h.hasPermHook}
	r := e.copilotReq(url.Values{"rows": {"0"}}, p.ID)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	h.CopilotProposalApplyWeb(w, r.WithContext(ctx))
	if !strings.Contains(w.Body.String(), `"created":1`) || !e.storedRows(t, p.ID)[0].Applied {
		t.Errorf("mit einer Verbindung: %d %s", w.Code, w.Body.String())
	}
}

// Lässt sich „übernommen“ nicht festhalten, ist auch nichts gespeichert – und die Person erfährt es.
func TestEnergyCopilotMarkFails(t *testing.T) {
	e := newCopilotVersionEnv(t)
	p, _ := e.propose(t, energyRowIn{"op": "add", "meter_id": e.v, "formula": "[" + e.ak + "]*2", "valid_from": e.day(10)})
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `ALTER TABLE copilot_proposals ADD CONSTRAINT zz_test_mark CHECK (applied_at IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `ALTER TABLE copilot_proposals DROP CONSTRAINT IF EXISTS zz_test_mark`)
	})
	code, res := e.apply(t, p.ID, "0")
	if code != http.StatusInternalServerError || res.Created != 0 || len(e.plannedOf(t, e.v)) != 0 || e.storedRows(t, p.ID)[0].Applied {
		t.Errorf("Vermerk gescheitert: %d %+v, geplant %d", code, res, len(e.plannedOf(t, e.v)))
	}
}

// Ein nicht sichtbarer Bezug darf nur bleiben, wo er in der ersetzten Fassung schon steht.
func TestEnergyCopilotHiddenRefOnlyFromReplaced(t *testing.T) {
	e := newCopilotVersionEnv(t)
	hidden := e.calcMeter(t, "-H", "["+e.ak+"]")
	f := "[" + e.ak + "]+[" + hidden.Key + "]"
	vid := e.plan(t, e.v, f, 20)
	run := func(row energyRowIn) proposalRow {
		d, c := e.copilot(t)
		all := c.Meters
		c.Meters = func() ([]energie.Meter, error) {
			list, err := all()
			var out []energie.Meter
			for _, m := range list {
				if m.ID != hidden.ID {
					out = append(out, m)
				}
			}
			return out, err
		}
		raw, _ := json.Marshal(map[string]any{"summary": "x", "rows": []any{row}})
		if _, err := d.exec(context.Background(), "propose_energy", raw); err != nil {
			t.Fatal(err)
		}
		return c.Proposal.Rows[0]
	}
	if r := run(energyRowIn{"op": "add", "meter_id": e.v, "formula": f + "*2", "valid_from": e.day(5)}); r.Valid || !strings.Contains(r.Problem, "nbekannte Messstelle") {
		t.Errorf("Bezug aus einer anderen geplanten Fassung: %+v", r)
	}
	if r := run(energyRowIn{"op": "change", "meter_id": e.v, "version_id": vid, "formula": f + "*2", "valid_from": e.day(5)}); !r.Valid {
		t.Errorf("geänderte Fassung: %+v", r)
	}
	if r := run(energyRowIn{"op": "add", "meter_id": e.v, "formula": f + "*3", "valid_from": e.day(25)}); !r.Valid {
		t.Errorf("Nachfolger dieser Fassung: %+v", r)
	}
}

func TestEnergyCopilotWrongVersionID(t *testing.T) {
	e := newCopilotVersionEnv(t)
	current := e.versions(t)[0].ID
	for _, id := range []string{"00000000-0000-7000-8000-000000000009", current, "", "quatsch"} {
		p, _ := e.propose(t, energyRowIn{"op": "change", "meter_id": e.v, "version_id": id, "formula": "[" + e.ak + "]*2", "valid_from": e.day(5)})
		if r := p.Rows[0]; r.Valid || !strings.Contains(r.Problem, "geplante Fassung gibt es nicht") {
			t.Errorf("version_id %q: %q", id, r.Problem)
		}
	}
}

type fakeAnthropic struct{ bodies []string }

func (f *fakeAnthropic) RoundTrip(r *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(r.Body)
	f.bodies = append(f.bodies, string(b))
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))}, nil
}

// Auf „Messstellen“ gehen weder die allgemeinen Werkzeuge noch eine Störung noch der Name hinaus.
func TestEnergyCopilotOnlyEnergyTools(t *testing.T) {
	e := newCopilotVersionEnv(t)
	d, _ := e.copilot(t)
	for _, x := range copilotTools() {
		if _, err := d.exec(context.Background(), x.Name, []byte(`{"query":"Zähler","type":"fault","asset":"x","id":"`+e.a+`"}`)); err == nil || !strings.Contains(err.Error(), "unbekanntes Werkzeug") {
			t.Errorf("%s ist auf der Seite nutzbar: %v", x.Name, err)
		}
	}
	fake := &fakeAnthropic{}
	old := http.DefaultTransport
	http.DefaultTransport = fake
	defer func() { http.DefaultTransport = old }()
	var fid string
	if err := e.pool.QueryRow(context.Background(), `INSERT INTO faults (title, description, created_by, infrastructure_id) VALUES ('Geheimstörung', 'Kollege Huber', $1::uuid, $2::uuid) RETURNING id::text`, e.uid, e.infra).Scan(&fid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM faults WHERE id = $1::uuid`, fid) })
	repo := faults.NewRepository(e.pool)
	e.h.faults = faults.NewService(repo, faults.NewCopilot("sk-ant-test-0000000000", "", "", "", repo))
	if _, _, _, err := e.h.askCopilot(context.Background(), d, "Eva Muster", "Hallo", fid); err != nil {
		t.Fatal(err)
	}
	if len(fake.bodies) != 1 {
		t.Fatalf("%d Aufrufe", len(fake.bodies))
	}
	for _, bad := range []string{`"list_records"`, `"get_record"`, `"search"`, "Geheimstörung", "Huber", "Eva Muster"} {
		if strings.Contains(fake.bodies[0], bad) {
			t.Errorf("%s geht an den Anbieter", bad)
		}
	}
	if !strings.Contains(fake.bodies[0], `"energy_meters"`) || !strings.Contains(fake.bodies[0], `"propose_energy"`) {
		t.Error("Energie-Werkzeuge fehlen")
	}
	// ohne Werkzeuge (Ollama): keine Suche in Vorgängen
	e.h.faults = faults.NewService(repo, faults.NewCopilot("", "", "", "", repo))
	if _, _, _, err := e.h.askCopilot(context.Background(), d, "Eva Muster", "Hallo", ""); err == nil || len(fake.bodies) != 1 {
		t.Errorf("ohne Claude: %v, %d Aufrufe", err, len(fake.bodies))
	}
}

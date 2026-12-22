//go:build integration

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Datenobjekte einer frei gestalteten Folie (Paket 2, 0.82.350): Messwerte und Live-Objekte erscheinen in slides.json nur,
// wenn der Betrachter die Quelle sehen darf (Recht an der Abteilung der Anlage); der Schoner zusätzlich nur in seiner
// Abteilungsgrenze und nur freigegeben. Die Kennung der Quelle steht nie im JSON.
func TestSlideDataObjectsRespectViewerRights(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("sdAdm", "admin", false)
	deptA, deptB := e.dept("SDA"), e.dept("SDB")
	inA, inB := e.infra("SDAnlageA", deptA, ""), e.infra("SDAnlageB", deptB, "")
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SD-A', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, inA, admin)
	e.id(`INSERT INTO faults (title, status, infrastructure_id, created_by) VALUES ('SD-B', 'detected', $1::uuid, $2::uuid) RETURNING id::text`, inB, admin)
	meter := func(name, infra string, val float64) string {
		id := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, unit, kind, last_value, last_at)
			VALUES ($1, $2, $3::uuid, 'kW', 'instant', $4, now()) RETURNING id::text`, "sd-"+name+e.sfx, "SD "+name, infra, val)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM energy_meters WHERE id = $1::uuid`, id) })
		return id
	}
	mA, mB := meter("A", inA, 91.26), meter("B", inB, 12)

	s := terminalSlide{Kind: slideKindDokument, Title: "SD " + e.sfx, DurationSeconds: 10, Active: true, SaverKeep: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { e.must(h.deleteTerminalSlide(context.Background(), s.ID)) })
	warn, crit := 70.0, 90.0
	def := document.SlideTemplateDefinition("blank", "x")
	def.Pages[0].Body = []protocol.Element{
		{Type: protocol.ElValue, ID: "wa", X: 0, Y: 0, W: 60, H: 40, Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: mA, Decimals: 1, Warn: &warn, Crit: &crit}},
		{Type: protocol.ElValue, ID: "wb", X: 70, Y: 0, W: 60, H: 40, Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: mB}},
		{Type: protocol.ElLive, ID: "lv", X: 0, Y: 50, W: 200, H: 100, Live: &protocol.Live{Kind: "vorgaenge", ShowFaults: true, InfraIDs: []string{inA, inB}}},
	}
	if ps := document.Validate(document.KindSlide, def); len(ps) > 0 {
		t.Fatalf("Folie ungültig: %v", ps)
	}
	e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", def, "SD-Test"))

	viewer := func(name string, perms map[string]string) slideViewer {
		uid := e.user(name, "terminal", true)
		for perm, dept := range perms {
			e.grant(uid, perm, dept, true)
		}
		e.warm()
		v, err := h.terminalViewer(e.ctx, uid)
		e.must(err)
		return v
	}
	view := func(v slideViewer) (*terminalSlideJSON, string) {
		raw, doc := slideDocJSON(t, e, h, v)
		return slideByID(doc, s.ID), raw
	}

	// Terminal mit Rechten nur in Abteilung A: nur der Wert und die Vorgänge von A
	va := viewer("sdTermA", map[string]string{"energy.view": deptA, "faults.view": deptA})
	js, raw := view(va)
	if js == nil || js.Values["wa"].Text != "91,3" || js.Values["wa"].State != "crit" || js.Values["wa"].Unit != "kW" {
		t.Fatalf("Wert A: %+v (%s)", js, raw)
	}
	if _, ok := js.Values["wb"]; ok {
		t.Errorf("Wert aus fremder Abteilung gezeigt: %+v", js.Values["wb"])
	}
	if lv := js.Lives["lv"]; lv.FaultsTotal != 1 || len(lv.Faults) != 1 || lv.Faults[0].Title != "SD-A" {
		t.Errorf("Vorgangsliste im Objekt: %+v", lv)
	}
	for _, id := range []string{mA, mB} {
		if strings.Contains(raw, id) {
			t.Errorf("die Kennung der Quelle %s steht im JSON", id)
		}
	}

	// Terminal ohne Rechte: die Folie bleibt, aber ohne Daten
	vn := viewer("sdTermNone", nil)
	e.grant(vn.UserID, "faults.view", "", false) // die Rolle Terminal darf Störungen sehen: hier ausdrücklich verboten
	e.warm()
	js, raw = view(vn)
	if js == nil || len(js.Values) != 0 || js.Lives["lv"].FaultsTotal != 0 || len(js.Lives["lv"].Faults) != 0 { // leere Liste wie bei einer Datenfolie am Terminal
		t.Fatalf("Terminal ohne Rechte: %+v", js)
	}

	// Beide Abteilungen
	vb := viewer("sdTermAB", map[string]string{"energy.view": "", "faults.view": ""})
	js, _ = view(vb)
	if js == nil || len(js.Values) != 2 || js.Lives["lv"].FaultsTotal != 2 {
		t.Fatalf("Terminal mit Rechten überall: %+v", js)
	}

	// Schoner: nur freigegeben, nur in der Grenze des Profils; ohne Grenze oder ohne Erlaubtes entfällt die Folie
	saverUser := e.user("sdSaver", saverRole, true)
	e.grant(saverUser, "energy.view", "", true)
	e.grant(saverUser, "faults.view", "", true)
	e.warm()
	sv := slideViewer{UserID: saverUser, Role: saverRole, Saver: true, DeptLimit: []string{deptA}}
	if js, _ = view(sv); js != nil {
		t.Fatal("nicht freigegebene Folie im Schoner")
	}
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, s.ID)
	js, _ = view(sv)
	if js == nil || js.Values["wa"].Text != "91,3" || len(js.Values) != 1 || js.Lives["lv"].FaultsTotal != 1 {
		t.Fatalf("Schoner in Abteilung A: %+v", js)
	}
	if js, _ = view(slideViewer{UserID: saverUser, Role: saverRole, Saver: true}); js != nil {
		t.Fatal("Schoner ohne Abteilungsgrenze zeigt eine Datenfolie")
	}
	if js, _ = view(slideViewer{UserID: saverUser, Role: saverRole, Saver: true, DeptLimit: []string{e.dept("SDC")}}); js != nil {
		t.Fatal("Schoner in fremder Abteilung zeigt eine Folie ohne erlaubte Daten")
	}

	// Die Version ändert sich mit dem Wert, nicht mit der Zeit
	_, d1 := slideDocJSON(t, e, h, va)
	e.exec(`UPDATE energy_meters SET last_value = 10, last_at = now() WHERE id = $1::uuid`, mA)
	_, d2 := slideDocJSON(t, e, h, va)
	if d1.Version == d2.Version {
		t.Error("die Version ändert sich nicht, obwohl sich ein Messwert geändert hat")
	}
	_, d3 := slideDocJSON(t, e, h, va)
	if d2.Version != d3.Version {
		t.Error("die Version ändert sich ohne Datenänderung")
	}
}

// Speichern, Auswahl und Vorschau der Zeichenfläche: Rechte an der Quelle, Rücknahme der Schoner-Freigabe.
func TestDesignSlideDataHTTP(t *testing.T) {
	e := newProtoEnv(t)
	h := e.h
	dept := e.dept("SDH")
	infra := e.infra("SDHAnlage", dept, "")
	meter := e.id(`INSERT INTO energy_meters (meter_key, name, infrastructure_id, unit, kind, last_value, last_at)
		VALUES ($1, 'SDH Leistung', $2::uuid, 'kW', 'instant', 42.5, now()) RETURNING id::text`, "sdh"+e.sfx, infra)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM energy_meters WHERE id = $1::uuid`, meter) })

	withRel := e.person("sdhRel", "", "design.view", "design.edit", "energy.view", "infrastructure.view", "screensaver.release")
	noRel := e.person("sdhNoRel", "", "design.view", "design.edit", "energy.view", "infrastructure.view")
	noSee := e.person("sdhNoSee", "", "design.view", "design.edit")
	e.warm()

	s := terminalSlide{Kind: slideKindDokument, Title: "SDH " + e.sfx, DurationSeconds: 10, Active: true, SaverKeep: true}
	e.must(h.saveTerminalSlide(e.ctx, &s))
	t.Cleanup(func() { e.must(h.deleteTerminalSlide(context.Background(), s.ID)) })
	e.must(h.publishSlideDefinition(e.ctx, s.DocumentID, "", document.SlideTemplateDefinition("blank", "x"), "SDH"))

	valueDef := func(ref string) document.Definition {
		d := document.SlideTemplateDefinition("blank", "x")
		d.Pages[0].Body = []protocol.Element{{Type: protocol.ElValue, ID: "w", X: 0, Y: 0, W: 50, H: 30, Value: &protocol.ValueSpec{Src: protocol.ValueSrcMeter, Ref: ref, Decimals: 1}}}
		return d
	}
	rev := func() int {
		n := 0
		e.must(e.pool.QueryRow(e.ctx, `SELECT r.rev FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id WHERE d.id = $1::uuid`, s.DocumentID).Scan(&n))
		return n
	}
	call := func(fn func(http.ResponseWriter, *http.Request), uid, method, path string, body any) (int, map[string]any) {
		r := e.req(uid, method, path, nil)
		if body != nil {
			b, _ := json.Marshal(body)
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		fn(w, withURLID(r, s.DocumentID))
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	save := func(uid string, def document.Definition) (int, map[string]any) {
		raw, err := document.Canonical(def)
		e.must(err)
		return call(h.DesignSlideSave, uid, "POST", "/design/d/"+s.DocumentID+"/save", map[string]any{"rev": rev(), "force": true, "def": json.RawMessage(raw)})
	}
	released := func() bool {
		var b bool
		e.must(e.pool.QueryRow(e.ctx, `SELECT screensaver_release FROM terminal_slides WHERE id = $1::uuid`, s.ID).Scan(&b))
		return b
	}

	// ohne das Recht, die Quelle zu sehen: abgelehnt, nichts gespeichert
	before := rev()
	if code, out := save(noSee, valueDef(meter)); code != http.StatusUnprocessableEntity || rev() != before {
		t.Fatalf("Quelle ohne Recht: %d %v, Revision %d -> %d", code, out, before, rev())
	}
	// unbekannte Quelle: abgelehnt
	if code, _ := save(withRel, valueDef("01939c0e-0000-7000-8000-0000000000ff")); code != http.StatusUnprocessableEntity {
		t.Fatalf("unbekannte Quelle: %d", code)
	}
	// ohne Recht zum Freigeben: gespeichert, die Freigabe fällt
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, s.ID)
	code, out := save(noRel, valueDef(meter))
	if code != http.StatusOK || out["saverRevoked"] != true || released() {
		t.Fatalf("Speichern ohne Freigaberecht: %d %v, freigegeben=%v", code, out, released())
	}
	// mit dem Recht (und gleichem Stand): die Freigabe bleibt
	e.exec(`UPDATE terminal_slides SET screensaver_release = true WHERE id = $1::uuid`, s.ID)
	d2 := valueDef(meter)
	d2.Pages[0].Body[0].Value.Decimals = 2
	if code, out = save(withRel, d2); code != http.StatusOK || out["saverRevoked"] == true || !released() {
		t.Fatalf("Speichern mit Freigaberecht: %d %v, freigegeben=%v", code, out, released())
	}
	// unverändert ohne Recht an der Quelle speichern geht (Quelle bleibt wie sie war)
	if code, out = save(noSee, d2); code != http.StatusOK {
		t.Fatalf("unveränderte Datenobjekte ohne Quellenrecht: %d %v", code, out)
	}

	// Auswahl: nur, was die Person sehen darf
	pick := func(uid, q string) []any {
		_, o := call(h.DesignSlidePick, uid, "GET", "/design/d/"+s.DocumentID+"/pick?"+q, nil)
		items, _ := o["items"].([]any)
		return items
	}
	if n := len(pick(withRel, "what=meter&q=SDH")); n != 1 {
		t.Errorf("Messstellen für den Gestaltenden: %d, erwartet 1", n)
	}
	if n := len(pick(noSee, "what=meter&q=SDH")); n != 0 {
		t.Errorf("Messstellen ohne Recht: %d, erwartet 0", n)
	}
	if n := len(pick(withRel, "what=infra&q=SDHAnlage")); n != 1 {
		t.Errorf("Anlagen für den Gestaltenden: %d, erwartet 1", n)
	}
	if code, _ := call(h.DesignSlidePick, withRel, "GET", "/design/d/"+s.DocumentID+"/pick?what=nichts", nil); code != http.StatusBadRequest {
		t.Errorf("unbekannte Auswahl: %d", code)
	}

	// Vorschau: echte Werte mit den Rechten des Gestaltenden
	code, out = call(h.DesignSlidePreview, withRel, "POST", "/design/d/"+s.DocumentID+"/preview", map[string]any{"def": valueDefRaw(t, valueDef(meter))})
	vals, _ := out["values"].(map[string]any)
	w, _ := vals["w"].(map[string]any)
	if code != http.StatusOK || w == nil || w["text"] != "42,5" || w["unit"] != "kW" {
		t.Fatalf("Vorschau: %d %v", code, out)
	}
	if _, out = call(h.DesignSlidePreview, noSee, "POST", "/design/d/"+s.DocumentID+"/preview", map[string]any{"def": valueDefRaw(t, valueDef(meter))}); out["values"] != nil {
		if m, _ := out["values"].(map[string]any); len(m) != 0 {
			t.Errorf("Vorschau zeigt einen Wert ohne Recht: %v", out)
		}
	}
}

func valueDefRaw(t *testing.T, d document.Definition) json.RawMessage {
	t.Helper()
	raw, err := document.Canonical(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
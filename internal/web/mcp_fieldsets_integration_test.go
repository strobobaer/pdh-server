//go:build integration

// Feldsätze über den KI-Zugang (mcp_fieldsets.go) gegen die Labor-Datenbank: Vorschlag
// speichern, auf /ki-vorschlag/{id} ansehen und anlegen (Fremdsystem merken), Werte an
// Anlagen setzen mit Abteilungsrecht und Zuordnungsprüfung.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run MCPFieldset ./internal/web/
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
)

func TestMCPFieldsetProposeApplyIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	t.Chdir("../..") // h.render liest web/templates/… vom Arbeitsordner
	admin := e.user("mcp-fs-admin", "admin", false)
	viewer := e.user("mcp-fs-view", "viewer", false)
	other := e.user("mcp-fs-other", "viewer", false)
	e.warm()
	conn := e.id(`INSERT INTO import_export_connections (direction, kind, name) VALUES ('import', 'mssql', $1) RETURNING id::text`, "SAP PM "+e.sfx)
	setName := "SAP PM " + e.sfx
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM mcp_proposals WHERE user_id IN ($1::uuid, $2::uuid)`, admin, viewer)
		_, _ = e.pool.Exec(bg, `DELETE FROM field_sets WHERE name LIKE $1`, "%"+e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM import_export_connections WHERE id = $1::uuid`, conn)
	})
	ua, _ := h.userByID(e.ctx, admin)
	uv, _ := h.userByID(e.ctx, viewer)
	uo, _ := h.userByID(e.ctx, other)
	req := func(u any, method, target string, body url.Values, id string) *http.Request {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, target, strings.NewReader(body.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		ctx := context.WithValue(r.Context(), "user", u)
		rc := chi.NewRouteContext()
		rc.URLParams.Add("id", id)
		return r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rc))
	}

	args := `{"link_ref":"connection:` + conn + `","auto_match":"plant","fields":[{"name":"Equipment-Nr."},{"name":"Schutzart","type":"select","options":["IP54","IP65"]}]}`
	out, err := h.mcpFieldsetPropose(req(ua, "POST", "/mcp", nil, ""), json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "/ki-vorschlag/") || !strings.Contains(out, "„"+setName+"“") {
		t.Fatalf("Antwort: %s", out)
	}
	pid := out[strings.LastIndex(out, "proposal_id: ")+len("proposal_id: "):]
	var n int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM field_sets WHERE name = $1`, setName).Scan(&n)
	if n != 0 {
		t.Fatal("Vorschlag hat schon einen Feldsatz angelegt")
	}

	// Ohne Leserecht an der Verbindung kein Name aus dem Fremdsystem
	if _, err := h.mcpFieldsetPropose(req(uv, "POST", "/mcp", nil, ""), json.RawMessage(args)); err == nil {
		t.Error("Betrachter liest Namen einer Verbindung ohne import.read")
	}

	// Seite: fremder Betrachter 403, Ersteller und Verwalter 200
	rec := httptest.NewRecorder()
	h.MCPProposalPage(rec, req(uo, "GET", "/ki-vorschlag/"+pid, nil, pid))
	if rec.Code != http.StatusForbidden {
		t.Errorf("fremd: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.MCPProposalPage(rec, req(ua, "GET", "/ki-vorschlag/"+pid, nil, pid))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), setName) {
		t.Fatalf("Seite: %d %s", rec.Code, rec.Body.String())
	}

	// Anlegen mit geändertem Namen
	newName := "Felder SAP " + e.sfx
	rec = httptest.NewRecorder()
	h.MCPProposalApplyWeb(rec, req(ua, "POST", "/ki-vorschlag/"+pid, url.Values{"name": {newName}}, pid))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("Anlegen: %d %s", rec.Code, rec.Body.String())
	}
	var srcRef, srcLabel, auto string
	var fields, opts int
	if err := e.pool.QueryRow(e.ctx, `SELECT source_ref, source_label, auto_match,
		(SELECT count(*) FROM field_defs WHERE field_set_id = fs.id),
		(SELECT count(*) FROM field_options o JOIN field_defs f ON f.id = o.field_id WHERE f.field_set_id = fs.id)
		FROM field_sets fs WHERE module = 'infrastructure' AND name = $1`, newName).Scan(&srcRef, &srcLabel, &auto, &fields, &opts); err != nil {
		t.Fatal(err)
	}
	if srcRef != "connection:"+conn || srcLabel != setName || auto != "plant" || fields != 2 || opts != 2 {
		t.Errorf("angelegt: %s %s %s %d %d", srcRef, srcLabel, auto, fields, opts)
	}
	// zweites Anlegen: abgelehnt, kein zweiter Feldsatz
	rec = httptest.NewRecorder()
	h.MCPProposalApplyWeb(rec, req(ua, "POST", "/ki-vorschlag/"+pid, url.Values{"name": {newName + "2"}}, pid))
	if rec.Code != http.StatusConflict {
		t.Errorf("zweites Anlegen: %d", rec.Code)
	}
	// Liste zeigt das Fremdsystem
	list, err := h.mcpFieldsetsList(req(ua, "POST", "/mcp", nil, ""), json.RawMessage(`{"source_ref":"connection:`+conn+`"}`))
	if err != nil || !strings.Contains(list, newName) || !strings.Contains(list, `"source_label":"`+setName+`"`) {
		t.Errorf("Liste: %v %s", err, list)
	}

	// Verwerfen: Ersteller ohne fieldsets.manage darf, Anlegen nicht
	out, err = h.mcpFieldsetPropose(req(uv, "POST", "/mcp", nil, ""), json.RawMessage(`{"name":"Nur Text `+e.sfx+`","fields":[{"name":"A"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	pid2 := out[strings.LastIndex(out, "proposal_id: ")+len("proposal_id: "):]
	rec = httptest.NewRecorder()
	h.MCPProposalApplyWeb(rec, req(uv, "POST", "/ki-vorschlag/"+pid2, url.Values{}, pid2))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Anlegen ohne fieldsets.manage: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.MCPProposalDiscardWeb(rec, req(uo, "POST", "/ki-vorschlag/"+pid2+"/verwerfen", url.Values{}, pid2))
	if rec.Code != http.StatusForbidden {
		t.Errorf("fremd verwirft: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.MCPProposalDiscardWeb(rec, req(uv, "POST", "/ki-vorschlag/"+pid2+"/verwerfen", url.Values{}, pid2))
	if rec.Code != http.StatusSeeOther {
		t.Errorf("Verwerfen: %d", rec.Code)
	}
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM mcp_proposals WHERE id = $1::uuid`, pid2).Scan(&n)
	if n != 0 {
		t.Error("Vorschlag nach Verwerfen noch da")
	}
}

func TestMCPFieldsetValuesSetIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	d1, d2 := e.dept("fsA"), e.dept("fsB")
	worker := e.user("mcp-fs-worker", "viewer", false)
	e.grant(worker, "infrastructure.edit", d1, true)
	a1, a2, a3 := e.infra("FS-A1", d1, ""), e.infra("FS-A2", d2, ""), e.infra("FS-A3", d1, "")
	e.exec(`UPDATE infrastructure SET type = 'device' WHERE id = $1::uuid`, a3)
	e.warm()
	set := e.id(`INSERT INTO field_sets (module, name, auto_match) VALUES ('infrastructure', $1, 'plant') RETURNING id::text`, "FS Werte "+e.sfx)
	num := e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Leistung', 'number', 'kW') RETURNING id::text`, set)
	sel := e.id(`INSERT INTO field_defs (field_set_id, name, field_type) VALUES ($1::uuid, 'Schutzart', 'select') RETURNING id::text`, set)
	e.exec(`INSERT INTO field_options (field_id, value) VALUES ($1::uuid, 'IP54'), ($1::uuid, 'IP65')`, sel)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_field_values WHERE field_id IN ($1::uuid, $2::uuid)`, num, sel)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'infrastructure' AND ref_id IN ($1::uuid, $2::uuid, $3::uuid)`, a1, a2, a3)
		_, _ = e.pool.Exec(bg, `DELETE FROM field_sets WHERE id = $1::uuid`, set)
	})
	u, _ := h.userByID(e.ctx, worker)
	call := func(args string) (string, error) {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r = r.WithContext(context.WithValue(r.Context(), "user", u))
		return h.mcpFieldsetValuesSet(r, json.RawMessage(args))
	}
	value := func(infra, field string) string {
		var v string
		_ = e.pool.QueryRow(e.ctx, `SELECT value FROM record_field_values WHERE module = 'infrastructure' AND record_id = $1::uuid AND field_id = $2::uuid`, infra, field).Scan(&v)
		return v
	}

	out, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"leistung":"7,5","Schutzart":"IP65"}}]}`)
	if err != nil || value(a1, num) != "7.5" || value(a1, sel) != "IP65" {
		t.Fatalf("setzen: %v %s / %q %q", err, out, value(a1, num), value(a1, sel))
	}
	// gleiche Werte: keine Änderung
	if out, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"Leistung":7.5}}]}`); err != nil || !strings.Contains(out, "Keine Änderungen") {
		t.Errorf("unverändert: %v %s", err, out)
	}
	// fremde Abteilung: nichts gespeichert, auch nicht an der erlaubten Anlage
	_, err = call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"Leistung":9}},{"infrastructure_id":"` + a2 + `","values":{"Leistung":9}}]}`)
	if err == nil || !strings.Contains(err.Error(), "keine Berechtigung") || value(a1, num) != "7.5" || value(a2, num) != "" {
		t.Errorf("fremde Abteilung: %v / %q %q", err, value(a1, num), value(a2, num))
	}
	// Feldsatz gilt nicht (Typ device, nicht zugeordnet)
	if _, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a3 + `","values":{"Leistung":1}}]}`); err == nil || !strings.Contains(err.Error(), "gilt für diese Anlage nicht") {
		t.Errorf("nicht zugeordnet: %v", err)
	}
	// nach Zuordnung geht es
	e.exec(`INSERT INTO record_field_sets (module, record_id, field_set_id) VALUES ('infrastructure', $1::uuid, $2::uuid)`, a3, set)
	if _, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a3 + `","values":{"Leistung":1}}]}`); err != nil || value(a3, num) != "1" {
		t.Errorf("zugeordnet: %v", err)
	}
	// ungültiger Auswahlwert, unbekanntes Feld
	for _, bad := range []string{`{"Schutzart":"IP99"}`, `{"Gibtsnicht":"x"}`, `{"Leistung":"viel"}`} {
		if _, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":` + bad + `}]}`); err == nil {
			t.Errorf("%s angenommen", bad)
		}
	}
	// null löscht
	if _, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"Schutzart":null}}]}`); err != nil || value(a1, sel) != "" {
		t.Errorf("löschen: %v %q", err, value(a1, sel))
	}
	var hist int
	_ = e.pool.QueryRow(e.ctx, `SELECT count(*) FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND message = 'Feld geändert (KI-Zugang)'`, a1).Scan(&hist)
	if hist != 3 {
		t.Errorf("Verlauf: %d Einträge", hist)
	}
	// Liste mit record_id zeigt die Werte
	r := httptest.NewRequest("POST", "/mcp", nil)
	r = r.WithContext(context.WithValue(r.Context(), "user", u))
	list, err := h.mcpFieldsetsList(r, json.RawMessage(`{"record_id":"`+a1+`"}`))
	if err != nil || !strings.Contains(list, `"value":"7.5"`) || !strings.Contains(list, `"applies":"auto"`) {
		t.Errorf("Liste: %v %s", err, list)
	}

	// Lesen je Anlage: ohne infrastructure.view nur, wo das Bearbeiten-Recht gilt (d1),
	// nicht die Anlage der Abteilung d2 – Infrastruktur hat im PDH kein eigenes Leserecht.
	e.exec(`INSERT INTO record_field_values (module, record_id, field_id, value) VALUES ('infrastructure', $1::uuid, $2::uuid, '42')`, a2, num)
	e.grant(worker, "infrastructure.view", "", false)
	e.warm()
	list, err = h.mcpFieldsetsList(r, json.RawMessage(`{"record_id":"`+a1+`"}`))
	if err != nil || !strings.Contains(list, `"value":"7.5"`) {
		t.Errorf("eigene Abteilung: %v %s", err, list)
	}
	if list, err := h.mcpFieldsetsList(r, json.RawMessage(`{"record_id":"`+a2+`"}`)); err == nil || strings.Contains(list, "42") {
		t.Errorf("fremde Abteilung gelesen: %v %s", err, list)
	}
	nobody := e.user("mcp-fs-nobody", "viewer", false)
	e.grant(nobody, "infrastructure.view", "", false)
	e.grant(nobody, "infrastructure.edit", "", false)
	e.warm()
	un, _ := h.userByID(e.ctx, nobody)
	rn := httptest.NewRequest("POST", "/mcp", nil)
	rn = rn.WithContext(context.WithValue(rn.Context(), "user", un))
	if list, err := h.mcpFieldsetsList(rn, json.RawMessage(`{"record_id":"`+a1+`"}`)); err == nil {
		t.Errorf("ohne Infrastruktur-Recht gelesen: %s", list)
	}
	if list, err := h.mcpFieldsetsList(rn, json.RawMessage(`{}`)); err == nil {
		t.Errorf("Feldsätze der Infrastruktur ohne Recht: %s", list)
	}
}

// Codex Runde 1, Befund 6: dasselbe Feld über Kennung und Namen in einem Aufruf wird
// abgelehnt (nichts gespeichert); die Historie nennt den tatsächlich ersetzten Wert.
func TestMCPFieldsetValuesSetDuplicateFieldIntegration(t *testing.T) {
	e := newATEnv(t)
	h := mcpTestHandler(t, e)
	d1 := e.dept("fsD")
	worker := e.user("mcp-fs-dup", "viewer", false)
	e.grant(worker, "infrastructure.edit", d1, true)
	a1 := e.infra("FS-D1", d1, "")
	e.warm()
	set := e.id(`INSERT INTO field_sets (module, name, auto_match) VALUES ('infrastructure', $1, 'plant') RETURNING id::text`, "FS Doppelt "+e.sfx)
	num := e.id(`INSERT INTO field_defs (field_set_id, name, field_type, unit) VALUES ($1::uuid, 'Leistung', 'number', 'kW') RETURNING id::text`, set)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM record_field_values WHERE field_id = $1::uuid`, num)
		_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid`, a1)
		_, _ = e.pool.Exec(bg, `DELETE FROM field_sets WHERE id = $1::uuid`, set)
	})
	u, _ := h.userByID(e.ctx, worker)
	call := func(args string) (string, error) {
		r := httptest.NewRequest("POST", "/mcp", nil)
		r = r.WithContext(context.WithValue(r.Context(), "user", u))
		return h.mcpFieldsetValuesSet(r, json.RawMessage(args))
	}
	value := func() string {
		var v string
		_ = e.pool.QueryRow(e.ctx, `SELECT value FROM record_field_values WHERE module = 'infrastructure' AND record_id = $1::uuid AND field_id = $2::uuid`, a1, num).Scan(&v)
		return v
	}
	_, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"` + num + `":5,"Leistung":6}}]}`)
	if err == nil || !strings.Contains(err.Error(), "doppelt") || value() != "" {
		t.Errorf("doppeltes Feld: %v / %q", err, value())
	}
	if _, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"Leistung":7}}]}`); err != nil || value() != "7" {
		t.Fatalf("setzen: %v %q", err, value())
	}
	e.exec(`UPDATE record_field_values SET value = '9' WHERE record_id = $1::uuid AND field_id = $2::uuid`, a1, num)
	if _, err := call(`{"fieldset_id":"` + set + `","items":[{"infrastructure_id":"` + a1 + `","values":{"Leistung":8}}]}`); err != nil || value() != "8" {
		t.Fatalf("ändern: %v %q", err, value())
	}
	var old string
	e.must(e.pool.QueryRow(e.ctx, `SELECT old_value FROM record_history WHERE ref_type = 'infrastructure' AND ref_id = $1::uuid AND new_value = '8'`, a1).Scan(&old))
	if old != "9" {
		t.Errorf("Altwert in der Historie: %q", old)
	}
}

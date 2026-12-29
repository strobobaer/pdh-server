//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LabelTemplate ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Druckansicht und Dymo-Druck nehmen dieselbe Vorlage; ohne Vorlage bleibt das Etikett wie mitgeliefert.
func TestLabelTemplatePrint(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("lbl-druck", "admin", false)
	e.warm()
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('LP-'||$1::text, 'Lager 6205', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, admin)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Fach LP'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, admin)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3)`, part, node)
	printer := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Dymo LP'||$1::text, 'dymo', '{"printer_name":"X"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		cleanLabelTemplates(e.pool, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM printers WHERE id = $1::uuid`, printer)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})

	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	t.Chdir("../..")
	id, err := h.createLabelTemplate(e.ctx, "part", "Druck "+e.sfx, labelSizeByKey("100x50"), []labelElement{
		{Key: "text", Text: "EIGENE-" + e.sfx, X: 2, Y: 2, W: 60, H: 8, Size: 12, Visible: true},
		{Key: "pn", X: 2, Y: 12, W: 60, H: 8, Size: 12, Visible: true},
	}, admin)
	e.must(err)

	do := func(handle http.HandlerFunc, method, path string, form url.Values) *httptest.ResponseRecorder {
		var req *http.Request
		if method == "GET" {
			req = httptest.NewRequest(method, path+"?"+form.Encode(), nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		handle(w, withUser(req, &users.User{ID: admin, Role: users.Role("admin")}))
		return w
	}
	sel := func(kv ...string) url.Values {
		v := url.Values{"part": {part}}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}

	// Anlagen-Etiketten: auch dort führt ein Link zum Designer
	if out := do(h.AssetLabelsPage, "GET", "/a/labels", url.Values{}).Body.String(); !strings.Contains(out, "/labels/designer?art=asset") {
		t.Error("Anlagen-Etiketten ohne Link zum Designer")
	}
	// ohne Standardvorlage: mitgeliefert
	out := do(h.PartLabelsPage, "GET", "/inventory/labels", sel()).Body.String()
	if strings.Contains(out, "EIGENE-") || !strings.Contains(out, "62mm 29mm") {
		t.Error("ohne Auswahl soll die mitgelieferte Gestaltung gelten")
	}
	// gewählte Vorlage mit eigener Größe
	out = do(h.PartLabelsPage, "GET", "/inventory/labels", sel("tpl", id, "size", "")).Body.String()
	for _, want := range []string{"EIGENE-" + e.sfx, "label lx", "LP-" + e.sfx, "100mm 50mm", "wie Vorlage", "/labels/designer/" + id} {
		if !strings.Contains(out, want) {
			t.Errorf("Druckansicht mit Vorlage: %q fehlt", want)
		}
	}
	order := sel("tpl", id, "size", "", "printer", printer, "job", newPrintJob(), handWindow, newPrintJob(), "stand", standRe.FindStringSubmatch(out)[1])
	dymo := do(h.PartLabelsPrintWeb, "POST", "/inventory/labels/print", order)
	if dymo.Code != http.StatusOK || !strings.Contains(dymo.Body.String(), "EIGENE-"+e.sfx) {
		t.Errorf("Dymo mit Vorlage: %d %s", dymo.Code, dymo.Body)
	}
	// der Druck ist als Verwendung der Vorlage vermerkt (ein Etikett, ein Satz je Druckauftrag), sobald der Browser ihn meldet
	if n := e.labelCount(`SELECT count(*) FROM document_uses WHERE document_id = $1::uuid`, id); n != 0 {
		t.Errorf("bereitgestellt, aber schon %d Vermerke", n)
	}
	order.Set(handHolder, order.Get(handWindow))
	order.Set(handStep, handNext)
	for _, n := range []string{"0", "1"} {
		order.Set("gedruckt", n)
		do(h.PartLabelsPrintWeb, "POST", "/inventory/labels/print", order)
	}
	var uses, labels int
	e.must(e.pool.QueryRow(e.ctx, `SELECT count(*), coalesce(sum(count), 0) FROM document_uses WHERE document_id = $1::uuid AND output = 'dymo'`, id).Scan(&uses, &labels))
	if uses != 1 || labels != 1 {
		t.Errorf("Verwendungsvermerk: %d Sätze, %d Etiketten statt 1 und 1", uses, labels)
	}
	// Standard der Art gilt ohne Auswahl, „mitgeliefert“ schaltet ihn ab
	e.must(h.setLabelDefault(e.ctx, id, true))
	if out = do(h.PartLabelsPage, "GET", "/inventory/labels", sel()).Body.String(); !strings.Contains(out, "EIGENE-") {
		t.Error("Standardvorlage greift nicht")
	}
	std := standRe.FindStringSubmatch(do(h.PartLabelsPage, "GET", "/inventory/labels", sel("tpl", "std")).Body.String())[1]
	dymo = do(h.PartLabelsPrintWeb, "POST", "/inventory/labels/print", sel("tpl", "std", "printer", printer, "job", newPrintJob(), handWindow, newPrintJob(), "stand", std))
	if dymo.Code != http.StatusOK || strings.Contains(dymo.Body.String(), "EIGENE-") {
		t.Errorf("mitgeliefert trotz Standard: %d %s", dymo.Code, dymo.Body)
	}
}

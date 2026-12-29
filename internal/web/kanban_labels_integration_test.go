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

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

func TestLabelTemplateKanban(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("lbl-kanban", "admin", false)
	none := e.user("lbl-ohne", "viewer", false)
	e.warm()
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('LK-'||$1::text, 'Filter', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, admin)
	e.exec(`INSERT INTO kanban_loops (part_id, card_count, card_qty) VALUES ($1::uuid, 2, 25)`, part)
	for i := 1; i <= 2; i++ {
		e.exec(`INSERT INTO kanban_cards (part_id, card_no, status) VALUES ($1::uuid, $2::int, 'full')`, part, i)
	}
	printer := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Dymo LK'||$1::text, 'dymo', '{"printer_name":"X"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() {
		bg := context.Background()
		cleanLabelTemplates(e.pool, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM printers WHERE id = $1::uuid`, printer)
		_, _ = e.pool.Exec(bg, `DELETE FROM kanban_cards WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM kanban_loops WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
	})

	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	t.Chdir("../..")
	rt := chi.NewRouter()
	rt.Get("/procurement/kanban/{id}/print", h.KanbanPrintPage)
	rt.Post("/procurement/kanban/{id}/print", h.KanbanPrintDirectWeb)
	do := func(uid, role, method string, form url.Values) *httptest.ResponseRecorder {
		path := "/procurement/kanban/" + part + "/print"
		var req *http.Request
		if method == "GET" {
			req = httptest.NewRequest(method, path+"?"+form.Encode(), nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, withUser(req, &users.User{ID: uid, Role: users.Role(role)}))
		return w
	}
	get := func(form url.Values) string { return do(admin, "admin", "GET", form).Body.String() }

	// ohne Vorlage: mitgelieferter Bogen; „eine Karte je Etikett“ nimmt den Nachbau
	if out := get(nil); !strings.Contains(out, `class="kc"`) || strings.Contains(out, `class="kx"`) {
		t.Error("ohne Vorlage: mitgelieferter Bogen erwartet")
	}
	if out := get(nil); !strings.Contains(out, `href="/labels/designer?art=kanban"`) {
		t.Error("Kanban-Druck ohne Link zum Designer")
	}
	out := get(url.Values{"mode": {"single"}})
	if strings.Count(out, `class="kx"`) != 2 || !strings.Contains(out, "@page{size:90mm 128mm") || !strings.Contains(out, "Kanban-Karte 1/2") {
		t.Errorf("eine Karte je Etikett: %.400s", out)
	}

	id, err := h.createLabelTemplate(e.ctx, "kanban", "Karte "+e.sfx, kanbanLabelSize(), []labelElement{
		{Key: "text", Text: "EIGENE-" + e.sfx, X: 2, Y: 2, W: 80, H: 8, Size: 12, Visible: true},
		{Key: "qty", X: 2, Y: 12, W: 80, H: 8, Size: 12, Visible: true},
	}, admin)
	e.must(err)
	out = get(url.Values{"tpl": {id}})
	for _, want := range []string{"EIGENE-" + e.sfx, "25 Stk", `class="kx"`, "repeat(2,"} {
		if !strings.Contains(out, want) {
			t.Errorf("Bogen mit Vorlage: %q fehlt", want)
		}
	}
	// gedruckt und gespeichert wird, was die Ansicht für denselben Drucker zeigt
	order := func(to, shownFor string) *httptest.ResponseRecorder {
		stand := standRe.FindStringSubmatch(get(url.Values{"tpl": {id}, "printer": {shownFor}}))[1]
		return do(admin, "admin", "POST", url.Values{"tpl": {id}, "printer": {to}, "fuer": {shownFor}, "job": {newPrintJob()}, handWindow: {newPrintJob()}, "stand": {stand}})
	}
	for _, c := range [][2]string{{"pc", "pc"}, {"datei", "pc"}, {"datei", printer}} {
		if w := order(c[0], c[1]); w.Code != http.StatusOK {
			t.Errorf("%s, gezeigt für %s: %d %.200s", c[0], c[1], w.Code, w.Body)
		}
	}
	dymo := order(printer, printer)
	if dymo.Code != http.StatusOK || !strings.Contains(dymo.Body.String(), "EIGENE-"+e.sfx) {
		t.Errorf("Direktdruck: %d %s", dymo.Code, dymo.Body)
	}
	// Während DYMO druckt, verschwinden erst die Karten, dann der ganze Regelkreis: Der Vermerk kommt trotzdem
	uses := func() (n int) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(SUM(count), 0) FROM document_uses WHERE document_id = $1::uuid AND output = 'dymo'`, id).Scan(&n))
		return n
	}
	for i, gone := range []string{`DELETE FROM kanban_cards WHERE part_id = $1::uuid`, `DELETE FROM kanban_loops WHERE part_id = $1::uuid`} {
		f := url.Values{"tpl": {id}, "printer": {printer}, "job": {newPrintJob()}, handWindow: {newPrintJob()}, "stand": {standRe.FindStringSubmatch(get(url.Values{"tpl": {id}, "printer": {printer}}))[1]}}
		if w := do(admin, "admin", "POST", f); w.Code != http.StatusOK {
			t.Fatalf("bereitstellen: %d %s", w.Code, w.Body)
		}
		e.exec(gone, part)
		f.Set(handStep, handNext)
		for _, n := range []string{"0", "1", "2"} {
			f.Set("gedruckt", n)
			if w := do(admin, "admin", "POST", f); w.Code != http.StatusOK {
				t.Errorf("Rückmeldung %s, Daten weg (%d): %d %s", n, i, w.Code, w.Body)
			}
		}
		if n := uses(); n != 2*(i+1) {
			t.Errorf("Vermerk über %d Karten statt %d", n, 2*(i+1))
		}
		if w := do(none, "viewer", "POST", f); w.Code != http.StatusForbidden {
			t.Errorf("Rückmeldung ohne Recht: %d", w.Code)
		}
		if i == 0 { // für den zweiten Durchgang wieder da
			e.exec(`INSERT INTO kanban_cards (part_id, card_no, status) VALUES ($1::uuid, 1, 'full'), ($1::uuid, 2, 'full')`, part)
		}
	}
	// ebenso eine Auswahl von Anlagen, die es nicht mehr gibt
	f := url.Values{"infra": {newPrintJob()}, "printer": {printer}, "job": {newPrintJob()}, handWindow: {newPrintJob()}, handStep: {handNext}, "gedruckt": {"1"}}
	req := httptest.NewRequest("POST", "/a/labels/print", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.exec(`INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, f.Get("job"), admin,
		"druck:bereit:"+printTarget(req, printer)+"\n"+printHand{total: 1, who: f.Get(handWindow), open: true}.String())
	if w := printPost(http.HandlerFunc(h.AssetLabelsPrintWeb), "/a/labels/print", admin, "admin", f); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"ok"`) {
		t.Errorf("Anlagen-Etiketten, Auswahl weg: %d %s", w.Code, w.Body)
	}
	if w := do(none, "viewer", "POST", url.Values{"printer": {printer}, "job": {newPrintJob()}}); w.Code != http.StatusForbidden {
		t.Errorf("Direktdruck ohne Recht: %d", w.Code)
	}
}

//go:build integration

// Testansicht eines Terminals: alle Seiten, Buchungen, eigene Rechte, Kartensitzung des Wandgeräts.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TerminalTestView ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// tvTerm: Anlagenterminal mit gekoppeltem Gerät, Personen und offenen Vorgängen (vgEnv); die Person Karla testet.
type tvTerm struct {
	*zeitEnv
	sess, test       *http.Cookie
	hmiOwn, hmiOther string
}

func newTVTerm(t *testing.T) *tvTerm {
	t.Helper()
	z := newZeitEnv(t, true)
	v := &tvTerm{zeitEnv: z}
	e := z.e
	all := map[string]bool{}
	for _, d := range terminalFnDefs {
		all[d.Key] = true
	}
	all["saver_slides"] = false
	_, err := z.h.setTerminalFunctionsDetail(e.ctx, z.term, all)
	e.must(err)
	e.must(z.h.saveTerminalTestLink(e.ctx, z.term, true))
	for _, p := range []string{"hmi.view", "hmi.control", "maintenance.view"} {
		e.grant(z.card, p, "", true)
	}
	e.warm()
	v.hmiOwn = z.pdhEnv.hmi(z.plant, "Eigen", hmiTermCard, hmiTermCard, true)
	v.hmiOther = z.pdhEnv.hmi(z.foreign, "Fremd", hmiTermCard, hmiTermCard, true)
	v.login(z.card, "technician")
	t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM faults WHERE infrastructure_id = $1::uuid AND id <> $2::uuid`, z.plant, z.fault)
		e.pool.Exec(bg, `DELETE FROM infrastructure_hmis WHERE id = ANY($1::uuid[])`, []string{v.hmiOwn, v.hmiOther})
		e.pool.Exec(bg, `DELETE FROM attendance_events WHERE terminal_user_id = $1::uuid`, z.term)
	})
	return v
}

// login: eigene Anmeldung samt Testcookie dieser Person.
func (v *tvTerm) login(person, role string) {
	tok, err := v.h.users.IssueToken(&users.User{ID: person, Role: users.Role(role)}, time.Hour, nil)
	v.e.must(err)
	signed, err := v.h.testViewSigned(person, v.term, time.Hour)
	v.e.must(err)
	v.sess, v.test = &http.Cookie{Name: "pdh_token", Value: tok}, &http.Cookie{Name: testViewCookie, Value: signed}
}

func (v *tvTerm) as(method, target string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.AddCookie(v.sess)
	req.AddCookie(v.test)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	v.mux2.ServeHTTP(rec, req)
	return rec
}

// cardRow: Kartensitzung des Wandgeräts als Text (Person und beide Zeiten).
func (v *tvTerm) cardRow() string {
	return v.e.id(`SELECT COALESCE(string_agg(person_id::text || ' ' || started_at::text || ' ' || last_seen_at::text, ','), '')
		FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, v.term)
}

func (v *tvTerm) tokenReq(token string, cookies ...*http.Cookie) *http.Request {
	req := httptest.NewRequest("GET", "/complete/fault/"+v.fault, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	return req
}

var tvPages = []string{"/terminal", "/terminal/info", "/terminal/neu", "/terminal/rusten", "/terminal/stillstand", "/terminal/stoerung",
	"/terminal/ticket", "/terminal/assistent/ticket", "/terminal/assistent/stoerung", "/terminal/assistent/stillstand",
	"/terminal/assistent/rusten", "/terminal/vorgaenge", "/terminal/zeit", "/terminal/wartung", "/terminal/schichtplan", "/terminal/hmi"}

func TestTerminalTestViewPages(t *testing.T) {
	v := newTVTerm(t)
	v.pdhEnv.card(v.anna) // am Wandgerät ist eine andere Person angemeldet
	before := v.cardRow()
	pages := append([]string{}, tvPages...)
	pages = append(pages, "/terminal/hmi/"+v.plant+"/"+v.hmiOwn, "/terminal/vorgaenge?sel=fault:"+v.fault, "/terminal/info?sel=fault:"+v.fault)
	for _, p := range pages {
		rec := v.as("GET", p, nil)
		b := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", p, rec.Code, b)
			continue
		}
		for _, bad := range []string{`class="t-gear"`, `data-card-events="1"`, `data-settings-events="1"`, `data-local-port="`, "Anna VGTest ist angemeldet"} {
			if strings.Contains(b, bad) {
				t.Errorf("%s enthält %s", p, bad)
			}
		}
	}
	for _, p := range []string{"/terminal/info.json", "/terminal/sensors.json"} {
		if rec := v.as("GET", p, nil); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	// die Person der Testansicht steht auf den Seiten, nie die am Wandgerät
	if b := v.as("GET", "/terminal/hmi", nil).Body.String(); !strings.Contains(b, "Karla VGKarte") || !strings.Contains(b, v.hmiOwn) || strings.Contains(b, v.hmiOther) {
		t.Error("HMI-Liste: Person oder Anlagenbaum falsch")
	}
	if rec := v.as("GET", "/terminal/hmi/"+v.foreign+"/"+v.hmiOther, nil); rec.Code != http.StatusNotFound {
		t.Errorf("fremdes HMI: %d", rec.Code)
	}
	// PDH öffnen geht direkt ins PDH, ohne Übergabe
	rec := v.as("POST", "/terminal/pdh", url.Values{"next": {"/maintenance/tasks/x"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/maintenance/tasks/x" {
		t.Errorf("PDH öffnen: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if n := v.count(`terminal_pdh_sessions WHERE terminal_user_id = $1::uuid`, v.term); n != "0" {
		t.Errorf("Übergaben angelegt: %s", n)
	}
	if after := v.cardRow(); after != before || before == "" {
		t.Errorf("Kartensitzung am Gerät verändert: %q -> %q", before, after)
	}
}

func TestTerminalTestViewGlobal(t *testing.T) {
	v := newTVEnv(t)
	rec := v.as(v.termG, "GET", "/terminal", nil)
	if b := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(b, `data-mode="global"`) || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("globales Terminal: %d", rec.Code)
	}
	if rec := v.as(v.termG, "GET", "/terminal/slides.json", nil); rec.Code != http.StatusOK {
		t.Errorf("slides.json: %d %s", rec.Code, rec.Body.String())
	}
	id := v.slide(terminalSlide{Kind: "text", Title: "Hallo", Body: "Welt", Active: true})
	if rec := v.as(v.termG, "GET", "/terminal/slides/"+id+"/image", nil); rec.Code == http.StatusForbidden {
		t.Errorf("Folienbild: %d", rec.Code)
	}
	wall := v.do("GET", "/terminal/vorgang/fault/"+v.fA, v.cookie(v.termG, v.devG), nil).Code
	if rec := v.as(v.termG, "GET", "/terminal/vorgang/fault/"+v.fA, nil); rec.Code != wall || rec.Code == http.StatusForbidden {
		t.Errorf("Vorgang: %d, am Wandgerät %d", rec.Code, wall)
	}
	// ohne Folienschau am normalen Terminal gesperrt, mit Bildschirmschoner-Folien offen
	if rec := v.as(v.termNormal, "GET", "/terminal/slides.json", nil); rec.Code != http.StatusForbidden {
		t.Errorf("slides.json ohne Folienschau: %d", rec.Code)
	}
	_, err := v.h.setTerminalFunctionsDetail(v.e.ctx, v.termNormal, map[string]bool{"saver_slides": true})
	v.e.must(err)
	if b := v.as(v.termNormal, "GET", "/terminal", nil).Body.String(); !strings.Contains(b, "data-saver-slides") {
		t.Error("Bildschirmschoner ohne Folien")
	}
	if rec := v.as(v.termNormal, "GET", "/terminal/slides.json", nil); rec.Code != http.StatusOK {
		t.Errorf("slides.json Schoner: %d", rec.Code)
	}
	// Kartenwege und Ereignisstrom bleiben dem Gerät vorbehalten
	for _, p := range [][2]string{{"POST", "/terminal/card"}, {"POST", "/terminal/card/abmelden"}, {"GET", "/terminal/events"}} {
		if rec := v.as(v.termNormal, p[0], p[1], nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", p[0], p[1], rec.Code)
		}
	}
}

func TestTerminalTestViewBooking(t *testing.T) {
	v := newTVTerm(t)
	v.pdhEnv.card(v.anna)
	before := v.cardRow()

	rec := v.as("POST", "/terminal/stoerung", url.Values{"infra": {v.plant}, "text": {"Testmeldung"}, "kind": {"mechanical"}, "state": {"running"}, "name": {"fremd"}})
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "done=fault") {
		t.Fatalf("melden: %d %s %s", rec.Code, loc, rec.Body.String())
	}
	if by := v.e.id(`SELECT created_by::text FROM faults WHERE infrastructure_id = $1::uuid AND id <> $2::uuid`, v.plant, v.fault); by != v.card {
		t.Errorf("Störung von %s, erwartet Karla", by)
	}

	// wie mit Karte: nur für sich selbst
	if rec := v.as("POST", "/terminal/zeit/buchen", url.Values{"kind": {"kommen"}, "who": {v.anna}}); rec.Code < 400 {
		t.Errorf("Buchen für eine andere Person: %d", rec.Code)
	}
	if rec := v.as("POST", "/terminal/zeit/buchen", url.Values{"kind": {"kommen"}}); rec.Code >= 400 {
		t.Fatalf("Zeit: %d %s", rec.Code, rec.Body.String())
	}
	if n := v.count(`attendance_events WHERE user_id = $1::uuid AND terminal_user_id = $2::uuid`, v.card, v.term); n != "1" {
		t.Errorf("Zeitbuchung der Person: %s", n)
	}
	if n := v.count(`attendance_events WHERE user_id = $1::uuid`, v.anna); n != "0" {
		t.Error("Buchung für eine andere Person")
	}

	rec = v.as("POST", "/terminal/vorgaenge/start", url.Values{"type": {"fault"}, "id": {v.fault}, "people": {v.berta}})
	if rec.Code != http.StatusSeeOther || v.status("faults", v.fault) == "detected" {
		t.Fatalf("Vorgang starten: %d %s Status %s", rec.Code, rec.Body.String(), v.status("faults", v.fault))
	}
	if by := v.e.id(`SELECT created_by::text FROM record_history WHERE ref_type = 'fault' AND ref_id = $1::uuid AND origin_via = 'terminal_karte' ORDER BY created_at DESC LIMIT 1`, v.fault); by != v.card {
		t.Errorf("Verlauf von %s, erwartet Karla", by)
	}

	rec = v.as("POST", "/terminal/vorgaenge/beenden", url.Values{"type": {"fault"}, "id": {v.fault}})
	var done struct{ Token, Who string }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &done) != nil || done.Token == "" || done.Who != "Karla VGKarte" {
		t.Fatalf("beenden: %d %s", rec.Code, rec.Body.String())
	}
	if rec := v.as("GET", "/complete/fault/"+v.fault, nil, "Authorization", "Bearer "+done.Token); rec.Code != http.StatusOK {
		t.Errorf("Assistent mit Token: %d %s", rec.Code, rec.Body.String())
	}
	if v.h.boardCompleteClaims(v.tokenReq(done.Token, v.sess, v.test)) == nil {
		t.Error("Token in der Testansicht ungültig")
	}
	if v.h.boardCompleteClaims(v.tokenReq(done.Token, v.sess)) != nil {
		t.Error("Token ohne Testcookie gültig")
	}

	if after := v.cardRow(); after != before || before == "" {
		t.Errorf("Kartensitzung am Gerät verändert: %q -> %q", before, after)
	}
}

// Die Rechte des Terminals zählen bei den Vorgängen nicht für die Person: Carla (fremde Abteilung) darf nichts.
func TestTerminalTestViewOwnRights(t *testing.T) {
	v := newTVTerm(t)
	other := v.e.user("tvnorecht", "viewer", false)
	v.e.warm()
	v.login(other, "viewer")
	rec := v.as("POST", "/terminal/vorgaenge/start", url.Values{"type": {"fault"}, "id": {v.fault}, "people": {other}})
	if rec.Code != http.StatusForbidden || v.status("faults", v.fault) != "detected" {
		t.Errorf("Start ohne eigenes Recht: %d Status %s", rec.Code, v.status("faults", v.fault))
	}
}

func TestTerminalTestViewBanner(t *testing.T) {
	v := newTVTerm(t)
	const note = "Testansicht – Buchungen sind echt"
	pages := append([]string{}, tvPages...)
	pages = append(pages, "/terminal/hmi/"+v.plant+"/"+v.hmiOwn)
	for _, p := range pages {
		b := v.as("GET", p, nil).Body.String()
		if !strings.Contains(b, note) || !strings.Contains(b, "Testansicht beenden") || !strings.Contains(b, `data-test="1"`) {
			t.Errorf("%s ohne Hinweisleiste: %.200s", p, b)
		}
	}
	// die PDH-Seiten, die die Leiste verlinkt, zeigen den Hinweis ebenfalls
	t.Chdir("../..") // diese Seiten lesen ihre Vorlagen vom Wurzelordner
	for p, hf := range map[string]http.HandlerFunc{"/inventory/book": v.h.MaterialBookPage, "/bm": v.h.BMPage} {
		if p == "/bm" {
			e := v.e
			node := e.id(`INSERT INTO storage_nodes (name, type, created_by, issue_point) VALUES ($1, 'lagerort', $2::uuid, true) RETURNING id::text`, "TV Lager "+e.sfx, v.card)
			e.exec(`INSERT INTO bm_stores (storage_node_id) VALUES ($1::uuid)`, node)
			e.exec(`UPDATE terminal_settings SET bm_node_id = $2::uuid WHERE user_id = $1::uuid`, v.term, node)
			t.Cleanup(func() {
				bg := context.Background()
				e.pool.Exec(bg, `UPDATE terminal_settings SET bm_node_id = NULL WHERE user_id = $1::uuid`, v.term)
				e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, node)
				e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
			})
			e.grant(v.card, "bm.issue", "", true)
			e.warm()
		} else {
			v.e.grant(v.card, "inventory.book", "", true)
			v.e.warm()
		}
		req := withUser(httptest.NewRequest("GET", p, nil), &users.User{ID: v.card, Role: "technician"})
		req.AddCookie(v.sess)
		req.AddCookie(v.test)
		rec := httptest.NewRecorder()
		hf(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), note) {
			t.Errorf("%s: %d ohne Hinweisleiste %.300s", p, rec.Code, rec.Body.String())
		}
	}
	// am Wandgerät nie; die Vorgang-Seite gibt es nur am Infobildschirm
	t.Chdir("internal/web")
	w := newTVEnv(t)
	if b := w.as(w.termG, "GET", "/terminal/vorgang/fault/"+w.fA, nil).Body.String(); !strings.Contains(b, note) || !strings.Contains(b, `data-test="1"`) {
		t.Errorf("Vorgang-Seite ohne Hinweisleiste: %.200s", b)
	}
	for _, c := range []struct{ term, dev string }{{w.termG, w.devG}} {
		if b := w.do("GET", "/terminal", w.cookie(c.term, c.dev), nil).Body.String(); strings.Contains(b, note) || strings.Contains(b, `data-test="1"`) {
			t.Error("Hinweisleiste am Wandgerät")
		}
	}
}

func TestTerminalTestViewMaterialBM(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	b.h.users = users.NewService(users.NewRepository(e.pool), "test-geheim", 1)
	b.h.jwtSecret = "test-geheim"
	term := e.user("tvbmterm", b.role, true)
	person := e.user("tvbmper", b.role, false)
	other := e.user("tvbmohne", b.role, false)
	for _, p := range []string{"terminal.test", "bm.issue", "inventory.book"} {
		e.grant(person, p, "", true)
	}
	e.grant(other, "terminal.test", "", true)
	e.grant(term, "bm.issue", "", true)
	e.grant(term, "inventory.book", "", true)
	e.warm()
	store := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, true) RETURNING id::text`, "TV BM "+e.sfx, b.boss, b.deptA)
	e.exec(`INSERT INTO bm_stores (storage_node_id) VALUES ($1::uuid)`, store)
	e.exec(`INSERT INTO terminal_settings (user_id, test_link, bm_node_id) VALUES ($1::uuid, true, $2::uuid)
		ON CONFLICT (user_id) DO UPDATE SET test_link = true, bm_node_id = $2::uuid, fn_bm = false, fn_material = false`, term, store)
	_, err := b.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: b.partCons, Type: inventory.MovementIn, Qty: 5, StorageNodeID: store, Reference: "BM-Start"}, b.boss)
	e.must(err)
	t.Cleanup(func() {
		bg := context.Background()
		e.pool.Exec(bg, `DELETE FROM terminal_settings WHERE user_id = $1::uuid`, term)
		_ = testdb.ExecFrozen(bg, e.pool, `DELETE FROM bm_issues WHERE storage_node_id = $1::uuid`, store)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Nodes: []string{store}})
		e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE storage_node_id = $1::uuid`, store)
		e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, store)
		e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, store)
	})
	req := func(uid, method, path string, form url.Values) *http.Request {
		var r *http.Request
		if form != nil {
			if form.Get("once") == "" {
				bmOnceN++
				form.Set("once", fmt.Sprintf("tvbm-%s-%d", e.sfx, bmOnceN))
			}
			r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		tok, err := b.h.users.IssueToken(&users.User{ID: uid, Role: users.Role(b.role)}, time.Hour, nil)
		e.must(err)
		signed, err := b.h.testViewSigned(uid, term, time.Hour)
		e.must(err)
		r = withUser(r, &users.User{ID: uid, Role: users.Role(b.role)})
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		r.AddCookie(&http.Cookie{Name: testViewCookie, Value: signed})
		return r
	}
	issue := func(uid, node string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		b.h.BMBookWeb(inventory.BMIssue)(rec, req(uid, "POST", "/bm/issue", b.issueForm(node, b.partCons, "1")))
		return rec
	}
	if rec := issue(person, store); rec.Code != http.StatusForbidden {
		t.Errorf("Ausgabe ohne Schalter fn_bm: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if _, _, ok := b.h.bookTerminalFor(req(person, "GET", "/inventory/book", nil)); ok {
		t.Error("Material ohne Schalter fn_material offen")
	}
	e.exec(`UPDATE terminal_settings SET fn_bm = true, fn_material = true WHERE user_id = $1::uuid`, term)
	if msg, er := redirectMsg(t, issue(person, store)); er != "" || msg == "" {
		t.Fatalf("Ausgabe: msg %q err %q", msg, er)
	}
	if by := e.id(`SELECT created_by::text FROM stock_movements WHERE storage_node_id = $1::uuid ORDER BY created_at DESC LIMIT 1`, store); by != person {
		t.Errorf("Ausgabe gebucht von %s, erwartet die angemeldete Person", by)
	}
	if rec := issue(person, b.pointA); rec.Code != http.StatusForbidden {
		t.Errorf("fremdes Lager in der Testansicht: %d", rec.Code)
	}
	// die Rechte des Terminalbenutzers geben der Person nichts
	if rec := issue(other, store); rec.Code != http.StatusForbidden {
		t.Errorf("Ausgabe ohne eigenes Recht: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	bt, card, ok := b.h.bookTerminalFor(req(person, "GET", "/inventory/book", nil))
	if !ok || bt == nil || card == nil || card.ID != person || bt.NeedCard || bt.Device {
		t.Errorf("Material in der Testansicht: %+v %v", bt, ok)
	}
	rec := httptest.NewRecorder()
	b.h.MaterialBookWeb(rec, req(other, "POST", "/inventory/book", url.Values{"art": {"out"}}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Material ohne eigenes Buchungsrecht: %d", rec.Code)
	}
}

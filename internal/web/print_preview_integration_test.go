//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PrintPreview ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// catchPrinter: Netzwerkdrucker (RAW) zum Auffangen; jeder Auftrag ist eine Verbindung.
type catchPrinter struct {
	host, port string
	mu         sync.Mutex
	jobs       []string
}

func newCatchPrinter(t *testing.T) *catchPrinter {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &catchPrinter{}
	c.host, c.port, _ = net.SplitHostPort(l.Addr().String())
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				b, _ := io.ReadAll(conn)
				c.mu.Lock()
				c.jobs = append(c.jobs, string(b))
				c.mu.Unlock()
			}()
		}
	}()
	return c
}

// got wartet, bis want Aufträge da sind, und danach noch kurz auf überzählige.
func (c *catchPrinter) got(want int) []string {
	read := func() []string { c.mu.Lock(); defer c.mu.Unlock(); return append([]string(nil), c.jobs...) }
	for i := 0; i < 100 && len(read()) < want; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	return read()
}

func (e *atEnv) netPrinter(name, host, port string) string {
	id := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ($1 || ' ' || $2::text, 'network', jsonb_build_object('host', $3::text, 'port', $4::text, 'protocol', 'raw'), TRUE) RETURNING id::text`,
		name, e.sfx, host, port)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM printers WHERE id = $1::uuid`, id) })
	return id
}

// printPost: POST der Vorschau als Person uid.
func printPost(h http.Handler, path, uid, role string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, withUser(req, &users.User{ID: uid, Role: users.Role(role)}))
	return w
}

func printGet(h http.Handler, path, uid, role string, browser bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	if browser {
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, withUser(req, &users.User{ID: uid, Role: users.Role(role)}))
	return w
}

func TestPrintPreviewSendsOnce(t *testing.T) {
	e := newATEnv(t)
	admin, other := e.user("druck-a", "admin", false), e.user("druck-b", "admin", false)
	guest := e.user("druck-c", "viewer", false)
	e.grant(guest, "printers.use", "", false)
	e.warm()
	catch := newCatchPrinter(t)
	printer := e.netPrinter("Fang", catch.host, catch.port)
	dead := e.netPrinter("Tot", "127.0.0.1", "1")

	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	marks, calls, broken := 0, 0, false
	r := chi.NewRouter()
	h.printRoute(r, "/test/{id}/blatt", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/test/7/blatt" || chi.URLParam(r, "id") != "7" {
			t.Errorf("der Handler sieht %s %s", r.Method, r.URL.Path)
		}
		if broken {
			http.Error(w, "Vorlage fehlt.", http.StatusNotFound)
			return
		}
		printDone(r, func() { marks++ })
		printChoose(r, printChoice{Param: "format", Label: "Format", Value: r.URL.Query().Get("format"), Options: []KindOption{{"", "Wie im Dokument"}, {"a4", "A4 quer"}}})
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="Blatt 7.pdf"`)
		_, _ = w.Write([]byte("%PDF-1.4 blatt " + r.URL.Query().Get("format")))
	})
	const path = "/test/7/blatt"

	// Ansehen ändert nichts
	page := printGet(r, path+"?format=a4", admin, "admin", true)
	out := page.Body.String()
	for _, want := range []string{"Blatt 7", `data-post="/test/7/blatt/drucken?format=a4"`, "roh=1", printer, `<option value="a4" selected>`, "pdfjs/pdf.min.js", "Als PDF speichern", "Abbrechen"} {
		if !strings.Contains(out, want) {
			t.Errorf("Vorschauseite ohne %q", want)
		}
	}
	if strings.Contains(out, "ZgotmplZ") {
		t.Error("Vorschauseite mit gesperrtem Wert")
	}
	if raw := printGet(r, path+"?roh=1", admin, "admin", true); raw.Body.String() != "%PDF-1.4 blatt " {
		t.Errorf("Rohansicht: %q", raw.Body.String())
	}
	if raw := printGet(r, path, admin, "admin", false); raw.Header().Get("Content-Type") != "application/pdf" {
		t.Error("ohne Browser soll die PDF kommen")
	}
	if marks != 0 {
		t.Fatalf("Vorschau hat %d Vermerke hinterlassen", marks)
	}
	if strings.Contains(printGet(r, path, guest, "viewer", true).Body.String(), printer) {
		t.Error("ohne „Drucker benutzen“ sind Drucker des PDH zu sehen")
	}

	// ohne Kennung nichts
	if w := printPost(r, path+"/drucken", admin, "admin", url.Values{"ziel": {printer}}); w.Code != http.StatusBadRequest {
		t.Errorf("ohne Kennung: %d", w.Code)
	}
	// gleichzeitig und wiederholt: ein Auftrag, zwei Exemplare
	job := newPrintJob()
	form := url.Values{"job": {job}, "ziel": {printer}, "anzahl": {"2"}}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); printPost(r, path+"/drucken?format=a4", admin, "admin", form) }()
	}
	wg.Wait()
	if jobs := catch.got(2); len(jobs) != 2 || jobs[0] != "%PDF-1.4 blatt a4" {
		t.Fatalf("Fangdrucker bekam %d Aufträge: %q", len(jobs), jobs)
	}
	if marks != 1 {
		t.Errorf("%d Vermerke statt 1", marks)
	}
	w := printPost(r, path+"/drucken", admin, "admin", form)
	var j struct {
		Success, Repeat bool
		Message         string
	}
	_ = json.Unmarshal(w.Body.Bytes(), &j)
	if w.Code != http.StatusOK || !j.Success || !j.Repeat || !strings.HasPrefix(j.Message, "2×") {
		t.Errorf("Wiederholung: %d %s", w.Code, w.Body)
	}
	// fremde Person, anderes Ziel
	if w := printPost(r, path+"/drucken", other, "admin", form); w.Code != http.StatusConflict {
		t.Errorf("fremde Person: %d", w.Code)
	}
	if w := printPost(r, path+"/drucken", admin, "admin", url.Values{"job": {job}, "ziel": {"pc"}}); w.Code != http.StatusConflict {
		t.Errorf("gleiche Kennung, anderes Ziel: %d", w.Code)
	}
	// ohne Recht: abgelehnt, die Kennung bleibt frei
	if w := printPost(r, path+"/drucken", guest, "viewer", url.Values{"job": {newPrintJob()}, "ziel": {printer}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne printers.use: %d", w.Code)
	}
	// Fehler beim Erzeugen: nichts gesendet, dieselbe Kennung darf noch einmal
	job = newPrintJob()
	form = url.Values{"job": {job}, "ziel": {printer}}
	broken = true
	if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Vorlage fehlt.") {
		t.Errorf("Fehler beim Erzeugen: %d %s", w.Code, w.Body)
	}
	broken = false
	if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusOK {
		t.Errorf("zweiter Versuch: %d %s", w.Code, w.Body)
	}
	if n := len(catch.got(3)); n != 3 {
		t.Errorf("Fangdrucker: %d Aufträge statt 3", n)
	}
	// Drucker weg: Fehler bleibt an der Kennung, kein zweiter Versuch
	form = url.Values{"job": {newPrintJob()}, "ziel": {dead}}
	before := calls
	for i := 0; i < 2; i++ {
		if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusBadGateway {
			t.Errorf("toter Drucker, Versuch %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if calls != before+1 {
		t.Errorf("toter Drucker: %d Läufe statt 1", calls-before)
	}
	// hängender Auftrag
	form = url.Values{"job": {newPrintJob()}, "ziel": {printer}}
	e.exec(`INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, form.Get("job"), admin, "druck:lauf:"+path+"/drucken|"+printer)
	if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "am Drucker nachsehen") {
		t.Errorf("hängender Auftrag: %d %s", w.Code, w.Body)
	}
	// am PC: Datei, ein Vermerk; die Wiederholung bekommt sie ohne Vermerk
	marks = 0
	form = url.Values{"job": {newPrintJob()}, "ziel": {"pc"}}
	for i := 0; i < 2; i++ {
		if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "%PDF") {
			t.Errorf("am PC: %d %s", w.Code, w.Body)
		}
	}
	if marks != 1 {
		t.Errorf("am PC: %d Vermerke statt 1", marks)
	}
}

// Etiketten: Ansehen vermerkt nichts, jeder Auftrag geht genau einmal an Zebra, Netzwerkdrucker, Datei oder das eigene Gerät.
func TestPrintPreviewLabels(t *testing.T) {
	e := newATEnv(t)
	admin, guest := e.user("etik-a", "admin", false), e.user("etik-b", "viewer", false)
	e.warm()
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('DV-'||$1::text, 'Lager 6205', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, admin)
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('Fach DV'||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, admin)
	e.exec(`INSERT INTO spare_part_stock (part_id, storage_node_id, qty) VALUES ($1::uuid, $2::uuid, 3)`, part, node)
	catch := newCatchPrinter(t)
	network := e.netPrinter("Büro", catch.host, catch.port)
	zebra := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Zebra DV'||$1::text, 'zebra', jsonb_build_object('host', $2::text, 'port', $3::text, 'label_width_mm', '80', 'label_height_mm', '40'), TRUE) RETURNING id::text`,
		e.sfx, catch.host, catch.port)
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	tpl, err := h.createLabelTemplate(e.ctx, "part", "Vorschau "+e.sfx, labelSizeByKey("100x50"), []labelElement{
		{Key: "pn", X: 2, Y: 2, W: 60, H: 8, Size: 12, Visible: true}}, admin)
	e.must(err)
	t.Cleanup(func() {
		bg := context.Background()
		cleanLabelTemplates(e.pool, e.sfx)
		_, _ = e.pool.Exec(bg, `DELETE FROM printers WHERE id = $1::uuid`, zebra)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	r := chi.NewRouter()
	r.Get("/inventory/labels", h.PartLabelsPage)
	r.Post("/inventory/labels/print", h.PartLabelsPrintWeb)
	uses := func() int {
		return e.labelCount(`SELECT count(*) FROM document_uses WHERE document_id = $1::uuid`, tpl)
	}
	const post = "/inventory/labels/print"
	sel := "part=" + part + "&tpl=" + tpl

	out := printGet(r, "/inventory/labels?"+sel, admin, "admin", true).Body.String()
	for _, want := range []string{`data-pp="label"`, network, zebra, "100mm 50mm", "Als PDF speichern", "Abbrechen"} {
		if !strings.Contains(out, want) {
			t.Errorf("Ansicht ohne %q", want)
		}
	}
	if out := printGet(r, "/inventory/labels?printer="+zebra+"&"+sel, admin, "admin", true).Body.String(); !strings.Contains(out, "80mm 40mm") || !strings.Contains(out, "wie im Drucker") {
		t.Error("Ansicht nimmt nicht die Größe des Zebra-Etiketts")
	}
	if out := printGet(r, "/inventory/labels?printer="+zebra+"&"+sel, guest, "viewer", true).Body.String(); strings.Contains(out, zebra) {
		t.Error("Drucker ohne „Drucker benutzen“ sichtbar")
	}
	if n := uses(); n != 0 {
		t.Fatalf("Ansehen hat %d Vermerke hinterlassen", n)
	}

	form := func(printer string) url.Values {
		return url.Values{"part": {part}, "tpl": {tpl}, "copies": {"2"}, "printer": {printer}, "job": {newPrintJob()}}
	}
	if w := printPost(r, post, guest, "viewer", form(zebra)); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
	noJob := form(zebra)
	noJob.Del("job")
	if w := printPost(r, post, admin, "admin", noJob); w.Code != http.StatusBadRequest {
		t.Errorf("ohne Kennung: %d", w.Code)
	}
	for i, c := range []struct{ to, head string }{{zebra, "^XA"}, {network, "%PDF"}} {
		f := form(c.to)
		for k := 0; k < 3; k++ {
			if w := printPost(r, post, admin, "admin", f); w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", c.head, w.Code, w.Body)
			}
		}
		jobs := catch.got(i + 1)
		if len(jobs) != i+1 || !strings.Contains(jobs[i][:min(40, len(jobs[i]))], c.head) {
			t.Fatalf("%s: Fangdrucker hat %d Aufträge: %.60q", c.head, len(jobs), jobs)
		}
		if n := uses(); n != i+1 {
			t.Errorf("%s: %d Vermerke statt %d", c.head, n, i+1)
		}
	}
	file := form("datei")
	for k := 0; k < 2; k++ {
		if w := printPost(r, post, admin, "admin", file); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "%PDF") {
			t.Errorf("Datei: %d %.200s", w.Code, w.Body)
		}
	}
	pc := form("pc")
	for k := 0; k < 2; k++ {
		if w := printPost(r, post, admin, "admin", pc); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"success":true`) {
			t.Errorf("dieses Gerät: %d %s", w.Code, w.Body)
		}
	}
	if n := uses(); n != 4 {
		t.Errorf("%d Vermerke statt 4", n)
	}
	if n := len(catch.got(2)); n != 2 {
		t.Errorf("Fangdrucker: %d Aufträge statt 2", n)
	}
}

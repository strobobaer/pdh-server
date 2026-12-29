//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PrintPreview ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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
	e.grant(guest, "printers.pages", "", false)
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
		t.Error("ohne das Recht für Unterlagen sind Netzwerkdrucker zu sehen")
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
	w := printPost(r, path+"/drucken?format=a4", admin, "admin", form)
	var j struct {
		Success, Repeat bool
		State, Message  string
		Done, Total     int
	}
	_ = json.Unmarshal(w.Body.Bytes(), &j)
	if w.Code != http.StatusOK || !j.Success || !j.Repeat || !strings.HasPrefix(j.Message, "2×") {
		t.Errorf("Wiederholung: %d %s", w.Code, w.Body)
	}
	// die Kennung gilt nur für diese Person, dieses Ziel und diese Auswahl
	if w := printPost(r, path+"/drucken?format=a4", other, "admin", form); w.Code != http.StatusConflict {
		t.Errorf("fremde Person: %d", w.Code)
	}
	for what, x := range map[string]struct {
		query string
		form  url.Values
	}{
		"anderes Ziel":   {"?format=a4", url.Values{"job": {job}, "ziel": {"pc"}, "anzahl": {"2"}}},
		"andere Auswahl": {"", form},
		"andere Anzahl":  {"?format=a4", url.Values{"job": {job}, "ziel": {printer}, "anzahl": {"3"}}},
	} {
		if w := printPost(r, path+"/drucken"+x.query, admin, "admin", x.form); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"fremd"`) {
			t.Errorf("gleiche Kennung, %s: %d %s", what, w.Code, w.Body)
		}
	}
	// Stand abfragen: nur der eigene, gesendet wird nichts
	r.Get("/druck/stand", h.PrintStateWeb)
	state := func(uid, job string) string {
		j.State = ""
		_ = json.Unmarshal(printGet(r, "/druck/stand?job="+job, uid, "admin", false).Body.Bytes(), &j)
		return j.State
	}
	if s := state(admin, job); s != "ok" || !strings.HasPrefix(j.Message, "2×") {
		t.Errorf("Stand: %s %q", s, j.Message)
	}
	if s := state(other, job); s != "fremd" || strings.HasPrefix(j.Message, "2×") {
		t.Errorf("Stand für andere: %s %q", s, j.Message)
	}
	if s := state(admin, newPrintJob()); s != "neu" {
		t.Errorf("Stand einer unbekannten Kennung: %s", s)
	}
	// ohne Recht: abgelehnt, die Kennung bleibt frei
	if w := printPost(r, path+"/drucken", guest, "viewer", url.Values{"job": {newPrintJob()}, "ziel": {printer}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne printers.pages: %d", w.Code)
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
	req := httptest.NewRequest("POST", path+"/drucken", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.exec(`INSERT INTO request_once (token, user_id, path) VALUES ($1::uuid, $2::uuid, $3)`, form.Get("job"), admin, "druck:lauf:"+printTarget(req, printer))
	for _, want := range []string{"lauf", "unklar"} {
		if s := state(admin, form.Get("job")); s != want {
			t.Errorf("Stand des hängenden Auftrags: %s statt %s", s, want)
		}
		if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "am Drucker nachsehen") {
			t.Errorf("hängender Auftrag: %d %s", w.Code, w.Body)
		}
		e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '10 minutes' WHERE token = $1::uuid`, form.Get("job"))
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

var (
	standRe   = regexp.MustCompile(`data-stand="([^"]+)"`)
	pickedRe  = regexp.MustCompile(`<option value="([^"]+)"[^>]* selected`)
	printerRe = regexp.MustCompile(`(?s)<select (?:data-pp-target|name="printer")[^>]*>.*?</select>`)
)

// picked: vorgewählter Drucker einer Vorschau ("" = dieses Gerät).
func picked(html string) string {
	if m := pickedRe.FindStringSubmatch(printerRe.FindString(html)); m != nil {
		return m[1]
	}
	return ""
}

// Gedruckt wird die gezeigte Datei; Word und Excel umgehen die Vorschau nur, wo es sie gibt; der Standarddrucker ist vorgewählt.
func TestPrintPreviewShownIsPrinted(t *testing.T) {
	e := newATEnv(t)
	admin, other := e.user("stand-a", "admin", false), e.user("stand-b", "admin", false)
	e.warm()
	catch := newCatchPrinter(t)
	printer := e.netPrinter("Standard", catch.host, catch.port)
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	n, single := 0, false
	r := chi.NewRouter()
	h.printRoute(r, "/test/{id}/blatt", func(w http.ResponseWriter, r *http.Request) {
		n++
		printRunOf(r).single = single
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = fmt.Fprintf(w, "%%PDF-1.4 Lauf %d", n)
	})
	const path = "/test/7/blatt"
	show := func(query string) (html, stand string) {
		html = printGet(r, path+query, admin, "admin", true).Body.String()
		if m := standRe.FindStringSubmatch(html); m != nil {
			stand = m[1]
		}
		return html, stand
	}

	html, stand := show("")
	if stand == "" || picked(html) != "" {
		t.Fatalf("Stand %q, vorgewählt %q ohne Standarddrucker", stand, picked(html))
	}
	if raw := printGet(r, path+"?roh=1&stand="+stand, admin, "admin", false).Body.String(); raw != "%PDF-1.4 Lauf 1" {
		t.Errorf("Bild der Vorschau: %q", raw)
	}
	for _, to := range []string{"pc", printer} {
		w := printPost(r, path+"/drucken", admin, "admin", url.Values{"job": {newPrintJob()}, "ziel": {to}, "stand": {stand}})
		if w.Code != http.StatusOK || to == "pc" && w.Body.String() != "%PDF-1.4 Lauf 1" {
			t.Errorf("%s: %d %s", to, w.Code, w.Body)
		}
	}
	if jobs := catch.got(1); len(jobs) != 1 || jobs[0] != "%PDF-1.4 Lauf 1" {
		t.Errorf("Fangdrucker: %q", jobs)
	}
	// anderer Stand, andere Person, andere Auswahl: neue Vorschau verlangt
	for what, x := range map[string][3]string{"unbekannt": {admin, "", newPrintJob()}, "fremd": {other, "", stand}, "andere Auswahl": {admin, "?format=a4", stand}} {
		w := printPost(r, path+"/drucken"+x[1], x[0], "admin", url.Values{"job": {newPrintJob()}, "ziel": {"pc"}, "stand": {x[2]}})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"veraltet"`) {
			t.Errorf("Stand %s: %d %s", what, w.Code, w.Body)
		}
	}
	// ?datei=word an einem Weg ohne Word: weiter Vorschau
	if html, _ := show("?datei=word"); !strings.Contains(html, "data-pp-print") {
		t.Errorf("officeParam umgeht die Vorschau: %.200s", html)
	}
	// Original: bewusst eine andere Datei als das Bild
	single = true
	_, stand = show("")
	if w := printPost(r, path+"/drucken", admin, "admin", url.Values{"job": {newPrintJob()}, "ziel": {"pc"}, "stand": {stand}}); w.Body.String() != fmt.Sprintf("%%PDF-1.4 Lauf %d", n) {
		t.Errorf("Original: %s", w.Body)
	}
	// Rücksprung: nur eigene Adressen
	for to, want := range map[string]string{"/faults?status=open": "/faults?status=open", "//boese.example/": "/", "https://boese.example/": "/", `/\boese.example`: "/"} {
		html, _ := show("?zurueck_zu=" + url.QueryEscape(to))
		if !strings.Contains(html, `data-back="`+want+`"`) {
			t.Errorf("Rücksprung %s: %q fehlt", to, want)
		}
	}
	e.exec(`UPDATE printers SET is_default = false WHERE kind = 'network'`)
	e.exec(`UPDATE printers SET is_default = true WHERE id = $1::uuid`, printer)
	if html, _ := show(""); picked(html) != printer {
		t.Errorf("vorgewählt ist %q statt des Standarddruckers", picked(html))
	}
}

// Netzwerkdrucker für Unterlagen und Kanban-Karten: ab Werk Administrator, Manager, Techniker.
func TestPrintPagesRightPerRole(t *testing.T) {
	e := newATEnv(t)
	people := map[string]string{}
	for _, role := range []string{"admin", "manager", "technician", "worker", "viewer"} {
		people[role] = e.user("recht-"+role, role, false)
	}
	e.warm()
	catch := newCatchPrinter(t)
	printer := e.netPrinter("Recht", catch.host, catch.port)
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	r := chi.NewRouter()
	h.printRoute(r, "/test/{id}/blatt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4"))
	})
	r.HandleFunc("/karten", func(w http.ResponseWriter, r *http.Request) {
		h.printLabelOutput(w, r, labelOutput{Count: 1, Pages: r.URL.Query().Has("kanban"), File: "K.pdf",
			PDF: func() ([]byte, error) { return []byte("%PDF-1.4"), nil }, Used: func(string) {}})
	})
	sent := 0
	for role, uid := range people {
		may := role == "admin" || role == "manager" || role == "technician"
		html := printGet(r, "/test/7/blatt", uid, role, true).Body.String()
		if strings.Contains(html, printer) != may || !strings.Contains(html, "Dieses Gerät") || !strings.Contains(html, "data-pp-save") {
			t.Errorf("%s: Auswahl der Vorschau stimmt nicht (darf senden: %v)", role, may)
		}
		job := func(key string) url.Values { return url.Values{"job": {newPrintJob()}, key: {printer}} }
		for what, w := range map[string]*httptest.ResponseRecorder{
			"PDF":    printPost(r, "/test/7/blatt/drucken", uid, role, job("ziel")),
			"Kanban": printPost(r, "/karten?kanban=1", uid, role, job("printer")),
		} {
			if want := map[bool]int{true: http.StatusOK, false: http.StatusForbidden}[may]; w.Code != want {
				t.Errorf("%s als %s: %d %s", what, role, w.Code, w.Body)
			}
			if may {
				sent++
			}
		}
		if w := printPost(r, "/karten", uid, role, job("printer")); w.Code != http.StatusOK { // Etiketten wie bisher
			t.Errorf("Etiketten als %s: %d %s", role, w.Code, w.Body)
		}
		sent++
		if w := printPost(r, "/test/7/blatt/drucken", uid, role, url.Values{"job": {newPrintJob()}, "ziel": {"datei"}}); w.Code != http.StatusOK {
			t.Errorf("Speichern als %s: %d %s", role, w.Code, w.Body)
		}
	}
	if n := len(catch.got(sent)); n != sent {
		t.Errorf("Fangdrucker: %d Aufträge statt %d", n, sent)
	}
}

// DYMO druckt der Browser: bereitgestellt ist nicht gedruckt, vermerkt wird einmal mit dem letzten Etikett.
func TestPrintPreviewDymoHandover(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("dymo-a", "admin", false)
	e.warm()
	dymo := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Dymo DH'||$1::text, 'dymo', '{"printer_name":"X"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM printers WHERE id = $1::uuid`, dymo) })
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	used := 0
	r := chi.NewRouter()
	r.Get("/druck/stand", h.PrintStateWeb)
	r.Post("/karten", func(w http.ResponseWriter, r *http.Request) {
		h.printLabelOutput(w, r, labelOutput{Count: 3, File: "K.pdf",
			Dymo: func(dymoLabelType, string) []string { return []string{"a", "b", "c"} }, Used: func(string) { used++ }})
	})
	form := url.Values{"job": {newPrintJob()}, "printer": {dymo}}
	send := func(done string) (state string, n, total, labels int) {
		t.Helper()
		f := url.Values{"job": form["job"], "printer": form["printer"]}
		if done != "" {
			f.Set("gedruckt", done)
		}
		w := printPost(r, "/karten", admin, "admin", f)
		var j struct {
			State       string
			Done, Total int
			Labels      []string
		}
		_ = json.Unmarshal(w.Body.Bytes(), &j)
		return j.State, j.Done, j.Total, len(j.Labels)
	}
	check := func(what, done, state string, n, labels, marks int) {
		t.Helper()
		if s, d, total, l := send(done); s != state || state == "bereit" && (d != n || total != 3) || l != labels || used != marks {
			t.Errorf("%s: %s %d/%d, %d Etiketten, %d Vermerke", what, s, d, total, l, used)
		}
	}
	if s, _, _, _ := send("3"); s != "fremd" || used != 0 {
		t.Errorf("Rückmeldung ohne Auftrag: %s, %d Vermerke", s, used)
	}
	check("bereitgestellt", "", "bereit", 0, 3, 0)
	check("eins gedruckt", "1", "bereit", 1, 0, 0)
	check("noch einmal geholt", "", "bereit", 1, 3, 0)
	if body := printGet(r, "/druck/stand?job="+form.Get("job"), admin, "admin", false).Body.String(); !strings.Contains(body, `"done":1`) || !strings.Contains(body, `"total":3`) {
		t.Errorf("Stand: %s", body)
	}
	check("geht nicht zurück", "0", "bereit", 1, 0, 0)
	check("alle gedruckt", "3", "ok", 3, 0, 1)
	check("Meldung doppelt", "3", "ok", 3, 0, 1)
	check("Auftrag wiederholt", "", "ok", 3, 0, 1)
}

// Etiketten: Ansehen vermerkt nichts, jeder Auftrag geht genau einmal an Zebra, Netzwerkdrucker, Datei oder das eigene Gerät.
func TestPrintPreviewLabels(t *testing.T) {
	e := newATEnv(t)
	admin, guest := e.user("etik-a", "admin", false), e.user("etik-b", "viewer", false)
	e.grant(guest, "printers.use", "", false)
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
	// gespeichert wird im Format des gewählten Druckers, wie im Bild
	size := func(f url.Values) string {
		w := printPost(r, post, admin, "admin", f)
		return regexp.MustCompile(`/MediaBox \[[^\]]*\]`).FindString(w.Body.String())
	}
	like := form("datei")
	like.Set("fuer", zebra)
	if a, b := size(form("datei")), size(like); a == "" || a == b {
		t.Errorf("Format der Datei: %q frei, %q wie im Zebra", a, b)
	}
	// Daten seit der Ansicht geändert: neue Vorschau verlangt
	old := form(zebra)
	old.Set("stand", standRe.FindStringSubmatch(out)[1])
	e.exec(`UPDATE spare_parts SET name = 'Lager 6206' WHERE id = $1::uuid`, part)
	if w := printPost(r, post, admin, "admin", old); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"veraltet"`) {
		t.Errorf("veraltete Ansicht: %d %s", w.Code, w.Body)
	}
	// Standarddrucker vorgewählt, „Dieses Gerät“ bleibt wählbar
	e.exec(`UPDATE printers SET is_default = false WHERE kind = 'zebra'`)
	e.exec(`UPDATE printers SET is_default = true WHERE id = $1::uuid`, zebra)
	if got := picked(printGet(r, "/inventory/labels?"+sel, admin, "admin", true).Body.String()); got != zebra {
		t.Errorf("vorgewählt: %q statt Zebra", got)
	}
	if got := picked(printGet(r, "/inventory/labels?printer=pc&"+sel, admin, "admin", true).Body.String()); got != "" {
		t.Errorf("ausdrücklich dieses Gerät, vorgewählt: %q", got)
	}
	pc := form("pc")
	for k := 0; k < 2; k++ {
		if w := printPost(r, post, admin, "admin", pc); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"success":true`) {
			t.Errorf("dieses Gerät: %d %s", w.Code, w.Body)
		}
	}
	if n := uses(); n != 6 { // Zebra, Netz, dreimal Datei, Gerät
		t.Errorf("%d Vermerke statt 6", n)
	}
	if n := len(catch.got(2)); n != 2 {
		t.Errorf("Fangdrucker: %d Aufträge statt 2", n)
	}
}

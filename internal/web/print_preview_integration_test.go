//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run PrintPreview ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh"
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
	printerAllowLoopback = true
	t.Cleanup(func() { printerAllowLoopback = false })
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
// slotWriter merkt sich, wie viele Plätze beim Schreiben der Antwort belegt sind.
type slotWriter struct {
	*httptest.ResponseRecorder
	slots int
}

func (w *slotWriter) Write(p []byte) (int, error) {
	w.slots = len(printRenderSlots)
	return w.ResponseRecorder.Write(p)
}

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

// printStand öffnet die Vorschau wie ein Browser und nennt die Kennung der gezeigten Datei.
func printStand(h http.Handler, path, uid, role string) string {
	if m := standRe.FindStringSubmatch(printGet(h, path, uid, role, true).Body.String()); m != nil {
		return m[1]
	}
	return ""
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
	seen, plain := printStand(r, path+"?format=a4", admin, "admin"), printStand(r, path, admin, "admin")
	form := url.Values{"job": {job}, "ziel": {printer}, "anzahl": {"2"}, "stand": {seen}}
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
	if w := printPost(r, path+"/drucken?format=a4", other, "admin", url.Values{"job": {job}, "ziel": {printer}, "anzahl": {"2"},
		"stand": {printStand(r, path+"?format=a4", other, "admin")}}); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"fremd"`) {
		t.Errorf("fremde Person: %d", w.Code)
	}
	for what, x := range map[string]struct {
		query string
		form  url.Values
	}{
		"anderes Ziel":   {"?format=a4", url.Values{"job": {job}, "ziel": {"pc"}, "anzahl": {"2"}, "stand": {seen}}},
		"andere Auswahl": {"", url.Values{"job": {job}, "ziel": {printer}, "anzahl": {"2"}, "stand": {plain}}},
		"andere Anzahl":  {"?format=a4", url.Values{"job": {job}, "ziel": {printer}, "anzahl": {"3"}, "stand": {seen}}},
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
	// verwerfen: nur, was noch nicht angekommen ist; danach druckt und liefert die Kennung nichts mehr
	r.Post("/druck/verwerfen", h.PrintDropWeb)
	for _, x := range [][3]string{{admin, job, "ok"}, {other, job, "fremd"}} {
		if w := printPost(r, "/druck/verwerfen", x[0], "admin", url.Values{"job": {x[1]}}); !strings.Contains(w.Body.String(), `"state":"`+x[2]+`"`) {
			t.Errorf("verwerfen: %s statt %s", w.Body, x[2])
		}
	}
	for _, to := range []string{printer, "pc"} {
		f := url.Values{"job": {newPrintJob()}, "ziel": {to}, "stand": {plain}}
		printPost(r, "/druck/verwerfen", admin, "admin", f)
		if w := printPost(r, path+"/drucken", admin, "admin", f); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "wurde verworfen") {
			t.Errorf("verspäteter Auftrag nach dem Verwerfen (%s): %d %.200s", to, w.Code, w.Body)
		}
	}
	// ohne Recht: abgelehnt, die Kennung bleibt frei
	if w := printPost(r, path+"/drucken", guest, "viewer", url.Values{"job": {newPrintJob()}, "ziel": {printer}, "stand": {printStand(r, path, guest, "viewer")}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne printers.pages: %d", w.Code)
	}
	// Fehler beim Erzeugen: nichts gesendet, dieselbe Kennung darf noch einmal
	job = newPrintJob()
	form = url.Values{"job": {job}, "ziel": {printer}, "stand": {plain}}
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
	// Drucker nicht erreichbar: Er hat sicher nichts bekommen, dieselbe Kennung darf noch einmal
	form = url.Values{"job": {newPrintJob()}, "ziel": {dead}, "stand": {plain}}
	before := calls
	for i := 0; i < 2; i++ {
		if w := printPost(r, path+"/drucken", admin, "admin", form); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "keine Verbindung an. Es wurde nichts gedruckt.") ||
			!strings.Contains(w.Body.String(), `"state":"frei"`) || strings.Contains(w.Body.String(), "nachsehen") || strings.Contains(w.Body.String(), "dial") {
			t.Errorf("toter Drucker, Versuch %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if calls != before+2 {
		t.Errorf("toter Drucker: %d Läufe statt 2", calls-before)
	}
	// Anzahl: nichts wird still geändert, gesendet wird nichts
	for _, n := range []string{"0", "-1", "", "2,5", "2.5", "100000", "x"} {
		w := printPost(r, path+"/drucken", admin, "admin", url.Values{"job": {newPrintJob()}, "ziel": {printer}, "stand": {plain}, "anzahl": {n}})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "ganze Zahl von 1 bis") || !strings.Contains(w.Body.String(), `"state":"frei"`) {
			t.Errorf("Anzahl %q: %d %s", n, w.Code, w.Body)
		}
	}
	if n := len(catch.got(3)); n != 3 {
		t.Errorf("ungültige Anzahl: %d Aufträge statt 3", n)
	}
	// hängender Auftrag
	form = url.Values{"job": {newPrintJob()}, "ziel": {printer}, "stand": {plain}}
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
	form = url.Values{"job": {newPrintJob()}, "ziel": {"pc"}, "stand": {plain}}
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
	n, saved, single, viewOnly, denied := 0, 0, false, false, false
	r := chi.NewRouter()
	h.printRoute(r, "/test/{id}/blatt", func(w http.ResponseWriter, r *http.Request) {
		if denied {
			http.Error(w, "Keine Berechtigung", http.StatusForbidden)
			return
		}
		n++
		printRunOf(r).single, printRunOf(r).viewOnly = single, viewOnly
		printDone(r, func() { saved++ })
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
	// Recht seit dem Öffnen entzogen: Auch die schon gezeigte Datei gibt es nicht mehr
	denied = true
	if w := printGet(r, path+"?roh=1&stand="+stand, admin, "admin", false); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "%PDF") {
		t.Errorf("Bild nach dem Entzug: %d %s", w.Code, w.Body)
	}
	if w := printPost(r, path+"/drucken", admin, "admin", url.Values{"job": {newPrintJob()}, "ziel": {"datei"}, "stand": {stand}}); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "%PDF") {
		t.Errorf("Speichern nach dem Entzug: %d %s", w.Code, w.Body)
	}
	denied = false
	// Anderer Server im Verbund oder abgelaufen: nie eine andere Datei als die gezeigte
	if w := printGet(r, path+"?roh=1&stand="+newPrintJob(), admin, "admin", false); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "neu laden") {
		t.Errorf("Bild ohne gezeigte Datei: %d %s", w.Code, w.Body)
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
	for what, x := range map[string][3]string{"unbekannt": {admin, "", newPrintJob()}, "ohne": {admin, "", ""}, "fremd": {other, "", stand}, "andere Auswahl": {admin, "?format=a4", stand}} {
		w := printPost(r, path+"/drucken"+x[1], x[0], "admin", url.Values{"job": {newPrintJob()}, "ziel": {"pc"}, "stand": {x[2]}})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"veraltet"`) {
			t.Errorf("Stand %s: %d %s", what, w.Code, w.Body)
		}
	}
	// der Platz zum Erzeugen ist frei, bevor das Senden beginnt
	req := httptest.NewRequest("POST", path+"/drucken", strings.NewReader(url.Values{"job": {newPrintJob()}, "ziel": {"pc"}, "stand": {stand}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	held := &slotWriter{ResponseRecorder: httptest.NewRecorder()}
	r.ServeHTTP(held, withUser(req, &users.User{ID: admin, Role: "admin"}))
	if held.Code != http.StatusOK || held.slots != 0 {
		t.Errorf("beim Versand %d Plätze belegt (%d)", held.slots, held.Code)
	}
	r.Get("/viele.pdf", h.printPreview(func(w http.ResponseWriter, r *http.Request) {
		printRunOf(r).extra = &printLink{URL: "/viele.zip", Label: "Einzeln speichern (ZIP)"}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4 viele"))
	}))
	r.Get("/viele.zip", h.printPreview(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write([]byte("PK-1234567"))
	}))
	// zu groß zum Aufheben: keine Vorschau, die anders gedruckt würde
	limit := printSeenFile
	printSeenFile = 5
	// eine einzelne Unterlage lässt sich trotzdem öffnen und speichern; vermerkt wird nur das Speichern
	w := printGet(r, path+"?format=a4", admin, "admin", true)
	for _, x := range []string{"zu groß", `href="` + path + `?format=a4&amp;roh=1"`, `href="` + path + `?format=a4&amp;ganz=1"`, ">Zurück<"} {
		if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), x) {
			t.Errorf("zu große Datei ohne %s: %d %.200s", x, w.Code, w.Body)
		}
	}
	saved = 0
	if w := printGet(r, path+"?format=a4&roh=1", admin, "admin", true); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "%PDF-1.4 Lauf") || saved != 0 {
		t.Errorf("zu große Datei öffnen: %d %.200s, %d Vermerke", w.Code, w.Body, saved)
	}
	if w := printGet(r, path+"?format=a4&ganz=1", admin, "admin", true); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "%PDF-1.4 Lauf") ||
		!strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") || saved != 1 {
		t.Errorf("zu große Datei speichern: %d %v %.200s, %d Vermerke", w.Code, w.Header(), w.Body, saved)
	}
	viewOnly = true
	if w := printGet(r, path, admin, "admin", true); !strings.Contains(w.Body.String(), "roh=1") || strings.Contains(w.Body.String(), "ganz=1") {
		t.Errorf("zu große Datei nur ansehen: %.300s", w.Body)
	}
	// der direkte Aufruf ist am Server gesperrt, nicht nur ausgeblendet
	saved = 0
	noSave := func(what string) {
		t.Helper()
		w := printGet(r, path+"?ganz=1", admin, "admin", true)
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "%PDF") || w.Header().Get("Content-Disposition") != "" || saved != 0 || strings.Contains(w.Body.String(), "ganz=1") {
			t.Errorf("?ganz=1 %s: %d %v, %d Vermerke, %.200s", what, w.Code, w.Header(), saved, w.Body)
		}
	}
	noSave("nur ansehen")
	viewOnly = false
	h.SetMirror(MirrorInfo{On: true})
	noSave("am Spiegel")
	h.SetMirror(MirrorInfo{})
	if w := printGet(r, "/viele.pdf", admin, "admin", true); w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), "zu groß") || !strings.Contains(w.Body.String(), `href="/viele.zip"`) {
		t.Errorf("zu große Sammelauswahl ohne ZIP-Weg: %d %.300s", w.Code, w.Body)
	}
	if w := printGet(r, "/viele.zip", admin, "admin", false); w.Code != http.StatusOK || w.Body.String() != "PK-1234567" {
		t.Errorf("ZIP an der Grenze der Vorschau gescheitert: %d %s", w.Code, w.Body)
	}
	printSeenFile = limit
	saved = 0
	if w := printGet(r, path+"?ganz=1", admin, "admin", true); w.Code != http.StatusSeeOther || w.Header().Get("Location") != path || saved != 0 {
		t.Errorf("?ganz=1 umgeht die Vorschau: %d %v", w.Code, w.Header())
	}
	// alle Plätze belegt: eine Seite mit Rückweg und neuem Versuch
	gone, cancel := context.WithCancel(e.ctx)
	cancel()
	for range cap(printRenderSlots) {
		printRenderSlots <- struct{}{}
	}
	busyReq := httptest.NewRequest("GET", path, nil).WithContext(gone)
	busyReq.Header.Set("Accept", "text/html")
	busy := httptest.NewRecorder()
	r.ServeHTTP(busy, withUser(busyReq, &users.User{ID: admin, Role: "admin"}))
	for range cap(printRenderSlots) {
		<-printRenderSlots
	}
	if b := busy.Body.String(); busy.Code != http.StatusServiceUnavailable || !strings.Contains(b, "viele Ausdrucke") || !strings.Contains(b, ">Neu versuchen<") || !strings.Contains(b, ">Zurück<") {
		t.Errorf("alle Plätze belegt: %d %.300s", busy.Code, b)
	}
	if len(printRenderSlots) != 0 {
		t.Errorf("%d Plätze zum Erzeugen nicht freigegeben", len(printRenderSlots))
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

// stuckWriter: ein Empfänger, der die Datei erst abnimmt, wenn open geschlossen ist.
type stuckWriter struct {
	*httptest.ResponseRecorder
	at   chan struct{}
	open chan struct{}
}

func (w *stuckWriter) Write(p []byte) (int, error) {
	w.at <- struct{}{}
	<-w.open
	return w.ResponseRecorder.Write(p)
}

// Langsame Empfänger großer Unterlagen: Es sind nie mehr als vorgesehen im Speicher; Vorschau und kleine Dateien gehen sofort.
func TestPrintPreviewBigTransfers(t *testing.T) {
	limit, wait := printSeenFile, printBigWait
	printSeenFile, printBigWait = 20, 300*time.Millisecond
	defer func() { printSeenFile, printBigWait = limit, wait }()
	h := &Handler{tmpl: loadTestTemplates(t)}
	r := chi.NewRouter()
	var runs, saved atomic.Int32
	h.printRoute(r, "/test/{id}/blatt", func(w http.ResponseWriter, r *http.Request) {
		runs.Add(1)
		printDone(r, func() { saved.Add(1) })
		w.Header().Set("Content-Type", "application/pdf")
		body := "%PDF-1.4"
		if chi.URLParam(r, "id") == "gross" {
			body += strings.Repeat("x", 40)
		}
		_, _ = w.Write([]byte(body))
	})
	const path = "/test/gross/blatt"
	at, release := make(chan struct{}, 8), make(chan struct{})
	var wg sync.WaitGroup
	done := sync.OnceFunc(func() { close(release); wg.Wait() })
	defer done() // auch nach einem Abbruch: sonst hängen die Empfänger und ihre Plätze
	slow := func(query string) *stuckWriter {
		w := &stuckWriter{httptest.NewRecorder(), at, release}
		req := withUser(httptest.NewRequest("GET", path+query, nil), &users.User{ID: "a", Role: "admin"})
		wg.Add(1)
		go func() { defer wg.Done(); r.ServeHTTP(w, req) }()
		return w
	}
	var open []*stuckWriter
	for i := range cap(printBigSlots) {
		open = append(open, slow([]string{"?ganz=1", "?roh=1", ""}[i%3]))
		select {
		case <-at:
		case <-time.After(10 * time.Second):
			t.Fatal("große Übertragung beginnt nicht")
		}
	}
	// keiner mehr frei: Meldung als Seite, „Neu versuchen“ wiederholt genau diesen Aufruf
	for _, mode := range []string{"ganz=1", "roh=1"} {
		w := printGet(r, path+"?format=a4&"+mode, "a", "admin", true)
		m := regexp.MustCompile(`href="([^"]+)">Neu versuchen<`).FindStringSubmatch(w.Body.String())
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "große Unterlagen") || m == nil || !strings.Contains(m[1], mode) || !strings.Contains(m[1], "format=a4") {
			t.Errorf("%s ohne freien Platz: %d %v %.300s", mode, w.Code, m, w.Body)
		}
	}
	if w := printGet(r, path+"?roh=1", "a", "admin", false); w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "<html") {
		t.Errorf("Skript ohne freien Platz: %d %.200s", w.Code, w.Body)
	}
	// Wartende belegen keinen Platz zum Erzeugen; Vorschau und kleine Dateien merken nichts
	printBigWait = 5 * time.Second
	n := runs.Load()
	late := slow("?roh=1")
	for i := 0; runs.Load() == n && i < 500; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	for _, q := range []string{"", "?roh=1"} {
		if w := printGet(r, "/test/klein/blatt"+q, "a", "admin", q == ""); w.Code != http.StatusOK {
			t.Errorf("kleine Unterlage %q: %d", q, w.Code)
		}
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("große Übertragungen halten die Vorschau auf: %v", d)
	}
	if w := printGet(r, "/test/klein/blatt?ganz=1", "a", "admin", true); w.Code != http.StatusSeeOther { // klein: kein Warten auf große
		t.Errorf("kleine Unterlage ganz: %d", w.Code)
	}
	if w := printGet(r, path, "a", "admin", true); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("Hinweis auf die Größe: %d", w.Code)
	}
	if len(printRenderSlots) != 0 {
		t.Errorf("%d Plätze zum Erzeugen belegt", len(printRenderSlots))
	}
	done()
	for i, w := range append(open, late) {
		if w.Code != http.StatusOK || w.Body.Len() != 48 {
			t.Errorf("Übertragung %d: %d, %d Zeichen", i, w.Code, w.Body.Len())
		}
	}
	if len(printBigSlots) != 0 || saved.Load() != 1 {
		t.Errorf("%d Plätze belegt, %d Vermerke", len(printBigSlots), saved.Load())
	}
}

// Vier Drucker nehmen die Verbindung an und antworten nie: Vorschau, Speichern und andere Drucker gehen trotzdem sofort.
func TestPrintPreviewSilentPrinters(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("stumm-a", "admin", false)
	e.warm()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	e.must(err)
	conns := make(chan net.Conn, 64)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			conns <- c
		}
	}()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	catch := newCatchPrinter(t)
	good := e.netPrinter("Gut", catch.host, catch.port)
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	r := chi.NewRouter()
	h.printRoute(r, "/test/{id}/blatt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4"))
	})
	wait := printerWait
	printerWait = 50 * time.Millisecond
	defer func() { printerWait = wait }()
	const path = "/test/7/blatt"
	stand := printStand(r, path, admin, "admin")
	send := func(to string) *httptest.ResponseRecorder {
		return printPost(r, path+"/drucken", admin, "admin", url.Values{"job": {newPrintJob()}, "ziel": {to}, "stand": {stand}})
	}
	var wg sync.WaitGroup
	var silent []string
	var open []net.Conn
	for i := range 4 {
		id := e.netPrinter(fmt.Sprintf("Stumm %d", i), host, port)
		e.exec(`UPDATE printers SET config = config || '{"protocol":"ipp"}' WHERE id = $1::uuid`, id)
		silent = append(silent, id)
		wg.Add(1)
		go func() { defer wg.Done(); send(id) }()
	}
	for range 4 {
		select {
		case c := <-conns:
			open = append(open, c)
		case <-time.After(10 * time.Second):
			t.Fatal("die Aufträge erreichen die stummen Drucker nicht")
		}
	}
	start := time.Now()
	if w := printGet(r, path, admin, "admin", true); w.Code != http.StatusOK {
		t.Errorf("Vorschau: %d", w.Code)
	}
	for _, to := range []string{"pc", good} {
		if w := send(to); w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", to, w.Code, w.Body)
		}
	}
	if w := send(silent[0]); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "beschäftigt oder antwortet nicht") || !strings.Contains(w.Body.String(), `"state":"frei"`) {
		t.Errorf("zweiter Auftrag an den stummen Drucker: %d %s", w.Code, w.Body)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("stumme Drucker halten die anderen auf: %v", d)
	}
	_ = l.Close()
	for _, c := range open {
		_ = c.Close()
	}
	wg.Wait()
	free, err := printerSlot(e.ctx, "de", printerView{ID: silent[0]})
	if err != nil {
		t.Fatalf("Drucker bleibt nach dem Fehler belegt: %v", err)
	}
	free()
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
		stand := standRe.FindStringSubmatch(html)[1]
		job := func(key string) url.Values {
			return url.Values{"job": {newPrintJob()}, key: {printer}, "stand": {stand}}
		}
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
		if w := printPost(r, "/test/7/blatt/drucken", uid, role, url.Values{"job": {newPrintJob()}, "ziel": {"datei"}, "stand": {stand}}); w.Code != http.StatusOK {
			t.Errorf("Speichern als %s: %d %s", role, w.Code, w.Body)
		}
	}
	if n := len(catch.got(sent)); n != sent {
		t.Errorf("Fangdrucker: %d Aufträge statt %d", n, sent)
	}
}

// DYMO druckt der Browser: bereitgestellt ist nicht gedruckt, vermerkt wird einmal mit dem letzten Etikett. Der Auftrag
// gehört immer nur einem Fenster, der Zähler geht nur aufwärts, und ein begonnenes Etikett wird nie von selbst wiederholt.
func TestPrintPreviewDymoHandover(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("dymo-a", "admin", false)
	e.warm()
	dymo := e.id(`INSERT INTO printers (name, kind, config, enabled) VALUES ('Dymo DH'||$1::text, 'dymo', '{"printer_name":"X"}', TRUE) RETURNING id::text`, e.sfx)
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM printers WHERE id = $1::uuid`, dymo) })
	h := &Handler{db: e.pool, rbac: e.rb, tmpl: loadTestTemplates(t)}
	used, stale := 0, false
	r := chi.NewRouter()
	r.Get("/druck/stand", h.PrintStateWeb)
	r.Post("/karten", func(w http.ResponseWriter, r *http.Request) {
		h.printLabelOutput(w, r, labelOutput{Count: 5, File: "K.pdf", Stale: stale,
			Dymo: func(dymoLabelType, string) []string { return []string{"a", "b", "c", "d", "e"} }, Used: func(string) { used++ }})
	})
	r.Post("/druck/verwerfen", h.PrintDropWeb)
	job, a, b := newPrintJob(), newPrintJob(), newPrintJob()
	type reply struct {
		Success, Open, Busy bool
		State, Error        string
		Done, Total, Stand  int
		Labels              []string
	}
	// send: win fragt; done = "" ohne Angabe, sonst bezogen auf den gesehenen Stand (0 = keiner genannt)
	send := func(win, step, done string, seen int) (j reply) {
		t.Helper()
		f := url.Values{"job": {job}, "printer": {dymo}, handWindow: {win}, handStep: {step}}
		if done != "" {
			f.Set("gedruckt", done)
		}
		if seen > 0 {
			f.Set(handSeen, strconv.Itoa(seen))
		}
		_ = json.Unmarshal(printPost(r, "/karten", admin, "admin", f).Body.Bytes(), &j)
		return j
	}
	want := func(what string, j reply, state string, ok bool, done, labels int) reply {
		t.Helper()
		if j.State != state || j.Success != ok || state == "bereit" && (j.Done != done || j.Total != 5) || len(j.Labels) != labels {
			t.Errorf("%s: %+v", what, j)
		}
		return j
	}
	look := func(win string) (j reply) {
		t.Helper()
		_ = json.Unmarshal(printGet(r, "/druck/stand?job="+job+"&"+handWindow+"="+win, admin, "admin", false).Body.Bytes(), &j)
		return j
	}
	expire := func() {
		e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '10 minutes' WHERE token = $1::uuid`, job)
	}
	want("Rückmeldung ohne Auftrag", send(a, handNext, "5", 0), "fremd", false, 0, 0)
	want("ohne Fenster", send("", "", "", 0), "frei", false, 0, 0)
	want("bereitgestellt", send(a, "", "", 0), "bereit", true, 0, 5)
	if j := send(b, "", "", 0); j.State != "bereit" || j.Success || !j.Busy || len(j.Labels) != 0 {
		t.Errorf("zweites Fenster holt die Etiketten: %+v", j)
	}
	want("erstes begonnen", send(a, handNext, "0", 0), "bereit", true, 0, 0)
	want("Zusage wiederholt", send(a, handNext, "0", 0), "bereit", true, 0, 0)
	want("zweites begonnen", send(a, handNext, "1", 0), "bereit", true, 1, 0)
	want("nicht zurück", send(a, handNext, "0", 0), "bereit", false, 1, 0)
	want("nichts überspringen", send(a, handNext, "3", 0), "bereit", false, 1, 0)
	// Fenster a ist weg: b muss erst sagen, was aus dem zweiten Etikett geworden ist
	expire()
	if j := send(b, "", "", 0); j.Success || j.Busy || !j.Open || j.Done != 1 || len(j.Labels) != 0 {
		t.Errorf("begonnenes Etikett ohne Nachfrage: %+v", j)
	}
	want("Antwort ohne Stand", send(b, "", "1", 0), "bereit", false, 1, 0)
	seen := look(b)
	if seen.Done != 1 || seen.Total != 5 || !seen.Open || seen.Busy || seen.Stand == 0 {
		t.Errorf("Stand: %+v", seen)
	}
	want("Antwort zu einem anderen Stand", send(b, "", "1", seen.Stand-1), "bereit", false, 1, 0)
	// zwei Fenster antworten gleichzeitig auf dieselbe Frage: eines bekommt den Auftrag
	var wg sync.WaitGroup
	got, wins := make([]reply, 6), make([]string, 6)
	for i := range got {
		wins[i] = newPrintJob()
		wg.Add(1)
		go func() { defer wg.Done(); got[i] = send(wins[i], "", "2", seen.Stand) }()
	}
	wg.Wait()
	winner, won := "", 0
	for i, j := range got {
		if j.Success {
			won, winner = won+1, wins[i]
		}
	}
	if won != 1 {
		t.Fatalf("%d Fenster haben den Auftrag übernommen: %+v", won, got)
	}
	want("altes Fenster kommt zurück", send(a, handNext, "2", 0), "bereit", false, 2, 0)
	// Beide Fenster fragen nach dem dritten Etikett. Eines klärt es und druckt weiter, das vierte wird unklar: Die späte
	// Antwort des anderen gilt nicht für das vierte.
	unclear := func(win, done string) reply {
		t.Helper()
		j := want(done+" gedruckt, nächstes begonnen", send(win, handNext, done, 0), "bereit", true, int(done[0]-'0'), 0)
		f := url.Values{"job": {job}, "printer": {dymo}, handWindow: {win}, handStep: {handFree}, "gedruckt": {done}, handSeen: {strconv.Itoa(j.Stand)}, handOpen: {"1"}}
		printPost(r, "/karten", admin, "admin", f)
		return look(b)
	}
	third := unclear(winner, "2")
	want("drittes geklärt", send(winner, "", "3", third.Stand), "bereit", true, 3, 5)
	fourth := unclear(winner, "3")
	if j := want("späte Antwort zum dritten", send(b, "", "3", third.Stand), "bereit", false, 3, 0); !j.Open || j.Stand != fourth.Stand {
		t.Errorf("späte Antwort zeigt nicht den neuen Stand: %+v, %+v", j, fourth)
	}
	// dann haben sich auch noch die Daten geändert
	stale = true
	if j := send(b, "", "4", fourth.Stand); j.State != "veraltet" || !strings.Contains(j.Error, "4 von 5") {
		t.Errorf("geänderte Daten: %+v", j)
	}
	if used != 0 {
		t.Errorf("%d Vermerke vor dem letzten Etikett", used)
	}
	last := want("viertes gedruckt, trotz geänderter Daten", send(b, handNext, "4", fourth.Stand), "bereit", true, 4, 0)
	want("alle gedruckt", send(b, handNext, "5", last.Stand), "ok", true, 5, 0)
	want("Meldung doppelt", send(b, handNext, "5", last.Stand), "ok", true, 5, 0)
	want("Auftrag wiederholt", send(b, "", "", 0), "ok", true, 5, 0)
	if used != 1 {
		t.Errorf("%d Vermerke statt 1", used)
	}
	// unlesbarer Stand: unklar, nie „alles gedruckt“
	stale = false
	job = newPrintJob()
	want("noch ein Auftrag", send(a, "", "", 0), "bereit", true, 0, 5)
	e.exec(`UPDATE request_once SET path = split_part(path, E'\n', 1) || E'\n' || '0/0' WHERE token = $1::uuid`, job)
	want("unlesbar, weiter", send(a, handNext, "0", 0), "unklar", false, 0, 0)
	want("unlesbar, Etiketten", send(a, "", "", 0), "unklar", false, 0, 0)
	if j := look(a); j.State != "unklar" {
		t.Errorf("unlesbar, Stand: %+v", j)
	}
	// verworfen, bevor er ankam: Ein verspäteter Auftrag druckt, speichert und vermerkt nichts mehr
	for _, to := range []string{dymo, "pc", "datei"} {
		f := url.Values{"job": {newPrintJob()}, "printer": {to}, handWindow: {a}}
		for range 2 {
			if w := printPost(r, "/druck/verwerfen", admin, "admin", url.Values{"job": f["job"]}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"verworfen"`) {
				t.Errorf("verwerfen (%s): %d %s", to, w.Code, w.Body)
			}
		}
		if w := printPost(r, "/karten", admin, "admin", f); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "wurde verworfen") {
			t.Errorf("verspäteter Auftrag (%s): %d %s", to, w.Code, w.Body)
		}
	}
	if used != 1 {
		t.Errorf("%d Vermerke nach dem Verwerfen", used)
	}
}

// Eine Ablage gehört dem Versuch, der sie angemeldet hat: Wer abgelöst wurde, ändert daran nichts mehr.
func TestPrintDepositTakeover(t *testing.T) {
	e := newATEnv(t)
	admin := e.user("ablage-a", "admin", false)
	h := &Handler{db: e.pool, rbac: e.rb}
	form := url.Values{"job": {newPrintJob()}}
	claim := func() (printTicket, string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/ablage", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		ticket, state, err := h.printDepositClaim(e.ctx, withUser(req, &users.User{ID: admin, Role: "admin"}))
		e.must(err)
		return ticket, state
	}
	first, state := claim()
	if state != printStateNew {
		t.Fatalf("erster Versuch: %s", state)
	}
	if _, state := claim(); state != printStateRun {
		t.Fatalf("zweiter Versuch, während der erste läuft: %s", state)
	}
	e.exec(`UPDATE request_once SET created_at = NOW() - INTERVAL '10 minutes' WHERE token = $1::uuid`, first.job)
	second, state := claim()
	if state != printStateNew {
		t.Fatalf("Übernahme: %s", state)
	}
	h.printSettle(first, printStateNew, "") // verspätetes Aufräumen des ersten
	if err := printDepositIn(e.ctx, e.pool, first); err == nil {
		t.Error("der abgelöste Versuch durfte abschließen")
	}
	if _, state := claim(); state != printStateRun {
		t.Fatalf("der zweite Versuch wurde freigegeben: %s", state)
	}
	// Commit ohne klare Antwort: nachsehen wartet auf das Ende der Transaktion
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	e.must(printDepositIn(e.ctx, tx, second))
	go func() { time.Sleep(300 * time.Millisecond); _ = tx.Rollback(e.ctx) }()
	if done, sure := h.printDeposited(second); done || !sure {
		t.Errorf("zurückgerollt: %v %v", done, sure)
	}
	e.must(printDepositIn(e.ctx, e.pool, second))
	if done, sure := h.printDeposited(second); !done || !sure {
		t.Errorf("abgeschlossen: %v %v", done, sure)
	}
	if done, _ := h.printDeposited(first); done {
		t.Error("die Ablage des zweiten gilt auch für den ersten")
	}
}

// Migration 580: nur Rollen, die Drucker überhaupt benutzen dürfen, mit derselben Abteilung; ein zweiter Lauf ändert nichts.
func TestPrintPagesMigration(t *testing.T) {
	e := newATEnv(t)
	sql, err := fs.ReadFile(pdh.Migrations(), "580_printers_pages.up.sql")
	e.must(err)
	dep := e.dept("Druck580")
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx) //nolint:errcheck
	do := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(e.ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	do(`DELETE FROM permissions WHERE key = 'printers.pages'`)
	do(`DELETE FROM role_permissions rp USING permissions p, roles r WHERE p.id = rp.permission_id AND r.id = rp.role_id AND p.key = 'printers.use' AND r.key = 'manager'`)
	do(`UPDATE role_permissions rp SET department_id = $1::uuid FROM permissions p, roles r WHERE p.id = rp.permission_id AND r.id = rp.role_id AND p.key = 'printers.use' AND r.key = 'technician'`, dep)
	have := func() (out string) {
		t.Helper()
		if err := tx.QueryRow(e.ctx, `SELECT COALESCE(string_agg(r.key || ':' || COALESCE(rp.department_id::text, 'alle'), ' ' ORDER BY r.key), '') FROM role_permissions rp
			JOIN permissions p ON p.id = rp.permission_id JOIN roles r ON r.id = rp.role_id WHERE p.key = 'printers.pages'`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	do(string(sql))
	if got, want := have(), "admin:alle technician:"+dep; got != want {
		t.Errorf("vergeben an %q statt %q", got, want)
	}
	do(`DELETE FROM role_permissions rp USING permissions p, roles r WHERE p.id = rp.permission_id AND r.id = rp.role_id AND p.key = 'printers.pages' AND r.key = 'technician'`)
	do(string(sql))
	if got := have(); got != "admin:alle" {
		t.Errorf("zweiter Lauf vergibt neu: %q", got)
	}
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

	stand := standRe.FindStringSubmatch(out)[1]
	form := func(printer string) url.Values {
		return url.Values{"part": {part}, "tpl": {tpl}, "copies": {"2"}, "printer": {printer}, "job": {newPrintJob()}, "stand": {stand}}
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
	e.exec(`UPDATE spare_parts SET name = 'Lager 6206' WHERE id = $1::uuid`, part)
	if w := printPost(r, post, admin, "admin", old); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"state":"veraltet"`) {
		t.Errorf("veraltete Ansicht: %d %s", w.Code, w.Body)
	}
	stand = printStand(r, "/inventory/labels?"+sel, admin, "admin")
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

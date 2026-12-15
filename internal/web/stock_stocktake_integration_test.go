//go:build integration

// Seiten „Inventur“ /inventory/stocktake (0.82.103): anlegen, zählen mit zwei Personen, Teil
// ergänzen und zuordnen, buchen, abbrechen – mit den Rechten je Lagerort.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run StocktakeWeb ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

// stWeb: die Seiten hinter der Rechte-Sperre wie im Programm.
type stWeb struct {
	*srEnv
	rt *chi.Mux
}

func newSTWeb(t *testing.T) *stWeb {
	x := &stWeb{srEnv: newSREnv(t), rt: chi.NewRouter()}
	x.inRepoRoot()
	h := x.h
	x.rt.Get("/inventory/stocktake", h.StocktakeListPage)
	x.rt.Post("/inventory/stocktake", h.StocktakeCreateWeb)
	x.rt.Get("/inventory/stocktake/{id}", h.StocktakePage)
	x.rt.Post("/inventory/stocktake/{id}/counts", h.StocktakeCountsWeb)
	x.rt.Post("/inventory/stocktake/{id}/items", h.StocktakeItemsWeb)
	x.rt.Post("/inventory/stocktake/{id}/book", h.StocktakeBookWeb)
	x.rt.Post("/inventory/stocktake/{id}/cancel", h.StocktakeCancelWeb)
	x.rt.Post("/inventory/stocktake/{id}/confirm", h.StocktakeConfirmWeb)
	x.rt.Post("/inventory/stocktake/{id}/reverse", h.StocktakeReverseWeb)
	return x
}

func (x *stWeb) do(uid, method, path string, form url.Values, body any) *httptest.ResponseRecorder {
	x.t.Helper()
	r := x.req(method, path, uid, form)
	if body != nil {
		b, err := json.Marshal(body)
		x.must(err)
		j := httptest.NewRequest(method, path, strings.NewReader(string(b)))
		j.Header.Set("Content-Type", "application/json")
		r = j.WithContext(r.Context())
	}
	w := httptest.NewRecorder()
	x.rt.ServeHTTP(w, r)
	return w
}

func (x *stWeb) page(uid, path string, code int) string {
	x.t.Helper()
	w := x.do(uid, "GET", path, nil, nil)
	if w.Code != code {
		x.t.Errorf("GET %s: HTTP %d %s, erwartet %d", path, w.Code, w.Body.String(), code)
	}
	return w.Body.String()
}

// create legt über die Seite eine Inventur an und liefert ihre Adresse.
func (x *stWeb) create(uid, loc string) string {
	x.t.Helper()
	w := x.do(uid, "POST", "/inventory/stocktake", url.Values{"loc": {loc}}, nil)
	path := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !uuidInPathRe.MatchString(strings.TrimPrefix(path, "/inventory/stocktake/")) {
		x.t.Fatalf("anlegen: HTTP %d → %q", w.Code, path)
	}
	x.t.Cleanup(func() { // vor den Benutzern (person): Inventur und Buchungen verweisen auf sie
		sid := strings.TrimPrefix(path, "/inventory/stocktake/")
		_ = testdb.PurgeStock(context.Background(), x.pool, testdb.Scope{Sessions: []string{sid}, SessionNodes: []string{sid}})
	})
	return path
}

type stReply struct {
	HTML, Band, Why, Row, URL, Error, Note string
	Book, Reload, Closed, Saved            bool
	Unconfirmed                            bool
}

// json: POST mit erwartetem Code.
func (x *stWeb) json(name, uid, path string, body any, code int) stReply {
	x.t.Helper()
	w := x.do(uid, "POST", path, nil, body)
	var out stReply
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != code || (err != nil && code != http.StatusForbidden) {
		x.t.Errorf("%s: HTTP %d %s, erwartet %d", name, w.Code, w.Body.String(), code)
	}
	return out
}

func stItems(items ...stocktakeCount) map[string]any { return map[string]any{"items": items} }

var stRowRe = regexp.MustCompile(`data-id="([0-9a-f-]+)" data-part="([0-9a-f-]*)"`)

// rowOf: Kennung der Zeile mit dem Teil ("" = leerer Platz) im HTML.
func (x *stWeb) rowOf(html, part string) string {
	x.t.Helper()
	for _, m := range stRowRe.FindAllStringSubmatch(html, -1) {
		if m[2] == part {
			return m[1]
		}
	}
	x.t.Fatalf("keine Zeile mit Teil %q", part)
	return ""
}

func TestStocktakeWebFlow(t *testing.T) {
	x := newSTWeb(t)
	root := x.node("IW-Halle ", "lagerort", "", "")
	n1, n2, n3 := x.node("IW-F1 ", "fach", root, ""), x.node("IW-F2 ", "fach", root, ""), x.node("IW-F3 ", "fach", root, "")
	p1, p2, p3 := x.part("IW-P1 ", ""), x.part("IW-P2 ", ""), x.part("IW-P3 ", "")
	x.stock(p1, n1, 5)
	x.stock(p2, n1, 2.5)
	anna, ben := x.person("iwan", "inventory.book"), x.person("iwbe", "inventory.book")
	boss := x.person("iwbo", "inventory.book", "inventory.correct", "inventory.view")
	x.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Zähler' WHERE id = $1::uuid`, anna)
	x.exec(`INSERT INTO kanban_loops (part_id, card_count, card_qty) VALUES ($1::uuid, 5, 1)`, p1)
	t.Cleanup(func() {
		_, _ = x.pool.Exec(context.Background(), `DELETE FROM kanban_cards WHERE part_id = $1::uuid`, p1)
		_, _ = x.pool.Exec(context.Background(), `DELETE FROM kanban_loops WHERE part_id = $1::uuid`, p1)
	})
	for i := 1; i <= 5; i++ {
		x.exec(`INSERT INTO kanban_cards (part_id, card_no, status) VALUES ($1::uuid, $2::int, 'full')`, p1, i)
	}
	x.warm()

	// Übersicht mit Vorbelegung, anlegen, Zählliste
	if out := x.page(anna, "/inventory/stocktake?loc="+root, 200); !strings.Contains(out, `<option value="`+root+`" selected>`) {
		t.Error("Lagerort nicht vorbelegt")
	}
	path := x.create(anna, root)
	out := x.page(anna, path, 200)
	for _, want := range []string{"IW-Halle " + x.sfx + " › IW-F1 ", "IW-F3 ", "IW-P1 ", `data-soll="2,5"`, "0 von 4 gezählt", "Anna Zähler", "kein Teil"} {
		if !strings.Contains(out, want) {
			t.Errorf("Zählliste: %q fehlt", want)
		}
	}
	if out = x.page(ben, "/inventory/stocktake", 200); !strings.Contains(out, path) || !strings.Contains(out, "0 von 4 gezählt") {
		t.Error("offene Inventur fehlt in der Übersicht der zweiten Person")
	}
	if w := x.do(ben, "POST", "/inventory/stocktake", url.Values{"loc": {n1}}, nil); !strings.Contains(w.Header().Get("Location"), "laufende+Inventur") {
		t.Errorf("zweite Inventur am selben Ort: %s", w.Header().Get("Location"))
	}

	// Zwischenstand von Anna; Ben sieht ihn samt Person und ändert nur seine Zeile
	out = x.page(anna, path, 200)
	r1, r2 := x.rowOf(out, p1), x.rowOf(out, p2)
	st := x.json("zählen", anna, path+"/counts", stItems(stocktakeCount{ID: r1, Seen: p1, Qty: "3,5"}), 200)
	if !strings.Contains(st.HTML, `data-ist="3,5"`) || !strings.Contains(st.HTML, "−1,5") || !strings.Contains(st.Band, "st-save") {
		t.Errorf("Antwort nach dem Speichern: %+v", st)
	}
	if out = x.page(ben, path, 200); !strings.Contains(out, `data-ist="3,5"`) || !strings.Contains(out, "gezählt: Anna Zähler") || !strings.Contains(out, "1 von 4 gezählt") {
		t.Error("die zweite Person sieht den Zwischenstand nicht")
	}
	x.json("Punkt statt Komma", ben, path+"/counts", stItems(stocktakeCount{ID: r2, Seen: p2, Qty: " 2.5 "}), 200)
	if out = x.page(anna, path, 200); !strings.Contains(out, `data-ist="3,5"`) || !strings.Contains(out, `data-ist="2,5"`) {
		t.Error("Bens Speichern hat Annas Wert verändert")
	}
	if rows := x.page(anna, path+"?zeilen=1", 200); !strings.Contains(rows, `"html":`) || !strings.Contains(rows, `"value":`) || !strings.Contains(rows, r2) {
		t.Errorf("Zeilen allein: %s", rows)
	}

	// abgelehnte Eingaben nennen Lagerort und Teil, gespeichert wird nichts
	for name, q := range map[string]string{"leer": "", "negativ": "-1", "keine Zahl": "NaN", "Text": "zwei", "zu groß": "4012345678901"} {
		bad := x.json(name, anna, path+"/counts", stItems(stocktakeCount{ID: r2, Seen: p2, SeenQty: "2,5", Qty: "9"}, stocktakeCount{ID: r1, Seen: p1, SeenQty: "3,5", Qty: q}), 400)
		if bad.Row != r1 || !strings.Contains(bad.Error, "IW-F1 ") || !strings.Contains(bad.Error, "IW-P1 ") {
			t.Errorf("%s: %+v", name, bad)
		}
	}
	if out = x.page(anna, path, 200); strings.Contains(out, `data-ist="9"`) {
		t.Error("trotz Fehler gespeichert")
	}

	// Teil am leeren Platz ergänzen; wer die Zeile noch leer sieht, überschreibt nichts
	st = x.json("ergänzen", anna, path+"/items", map[string]string{"node": n2, "part": p3}, 200)
	if st.Row == "" || x.rowOf(st.HTML, p3) != st.Row {
		t.Errorf("ergänzte Zeile: %q", st.Row)
	}
	empty := st.Row
	old := x.json("veraltete Seite", ben, path+"/counts", stItems(stocktakeCount{ID: empty, Seen: "", Qty: "7"}), 409)
	if !old.Reload || old.Closed || old.Row != empty || !strings.Contains(old.Error, "inzwischen jemand geändert") || !strings.Contains(old.Error, "IW-F2 ") {
		t.Errorf("veraltete Seite: %+v", old)
	}
	if bad := x.json("doppelt ergänzen", anna, path+"/items", map[string]string{"node": n2, "part": p3}, 400); !strings.Contains(bad.Error, "schon in der Zählliste") {
		t.Errorf("doppelt: %+v", bad)
	}
	x.json("ergänztes Teil zählen", anna, path+"/counts", stItems(stocktakeCount{ID: empty, Seen: p3, Qty: "1"}), 200)

	// buchen: ohne Recht grau und 403, unvollständig abgelehnt, dann gebucht
	if out = x.page(anna, path, 200); !strings.Contains(out, "Dafür fehlt das Recht ‚") {
		t.Error("Grund für das graue „Buchen“ fehlt")
	}
	if bad := x.json("noch nicht alles gezählt", boss, path+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 400); !strings.Contains(bad.Error, "noch nicht alle") {
		t.Errorf("unvollständig: %+v", bad)
	}
	out = x.page(boss, path, 200)
	last := x.rowOf(out, "")
	x.json("Menge ohne Teil", boss, path+"/counts", stItems(stocktakeCount{ID: last, Qty: "2"}), 200)
	if bad := x.json("Menge ohne Teil buchen", boss, path+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 400); !strings.Contains(bad.Error, "IW-F3 ") {
		t.Errorf("Menge ohne Teil: %+v", bad)
	}
	if x.stockAt(p1, n1) != 5 {
		t.Errorf("vor dem Buchen geändert: %v", x.stockAt(p1, n1))
	}
	if st = x.json("zuordnen", boss, path+"/counts", stItems(stocktakeCount{ID: last, SeenQty: "2", Part: p1, Qty: "2"}), 200); !st.Book || st.Why != "" {
		t.Errorf("Buchen mit Recht: %+v", st)
	}
	if st = x.json("ohne Korrektur", anna, path+"/counts", stItems(), 200); st.Book || st.Why == "" || !strings.Contains(st.Band, `aria-disabled="true"`) {
		t.Errorf("Buchen ohne Recht: %+v", st)
	}
	if bad := x.json("buchen ohne Korrektur", anna, path+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 403); !strings.Contains(bad.Error, "Dafür fehlt das Recht") {
		t.Errorf("buchen ohne Korrektur: %+v", bad)
	}
	done := x.json("buchen", boss, path+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 200)
	if u, _ := url.Parse(done.URL); u == nil || u.Path != path || !strings.HasPrefix(u.Query().Get("msg"), "Inventur gebucht: 3 Korrektur(en).") {
		t.Errorf("Rückmeldung: %q", done.URL)
	}
	for _, c := range []struct {
		part, node string
		want       float64
	}{{p1, n1, 3.5}, {p2, n1, 2.5}, {p3, n2, 1}, {p1, n3, 2}} {
		if got := x.stockAt(c.part, c.node); got != c.want {
			t.Errorf("Bestand %v, erwartet %v", got, c.want)
		}
	}
	// Kanban: Bestand 5,5 reicht für 5 Karten zu je 1 – erst die nächste Inventur leert welche
	full := func() (n int) {
		x.must(x.pool.QueryRow(x.ctx, `SELECT COUNT(*) FROM kanban_cards WHERE part_id = $1::uuid AND status = 'full'`, p1).Scan(&n))
		return n
	}
	if full() != 5 {
		t.Errorf("volle Karten: %d", full())
	}

	// geschlossen: nur lesen, mit Person und Zeit; Schreiben 409
	out = x.page(anna, path, 200)
	if !strings.Contains(out, "Gebucht") || strings.Contains(out, "st-qty") {
		t.Error("gebuchte Inventur ist nicht nur zum Lesen")
	}
	for _, w := range []struct {
		what string
		body any
	}{{"/counts", stItems(stocktakeCount{ID: r1, Seen: p1, Qty: "1"})}, {"/items", map[string]string{"node": n1, "part": p3}}, {"/book", map[string]any{"reason": "Test ohne Bestätigung"}}, {"/cancel", map[string]any{"reason": "Test ohne Bestätigung"}}} {
		if bad := x.json("geschlossen "+w.what, boss, path+w.what, w.body, 409); !bad.Closed || bad.Reload {
			t.Errorf("geschlossen %s: %+v", w.what, bad)
		}
	}
	if w := x.do(anna, "GET", path+"?zeilen=1", nil, nil); w.Code != 409 || !strings.Contains(w.Body.String(), `"closed":true`) {
		t.Errorf("Zeilen einer geschlossenen Inventur: HTTP %d", w.Code)
	}
	if out = x.page(anna, "/inventory/stocktake", 200); strings.Contains(out, path) {
		t.Error("gebuchte Inventur steht noch in der Übersicht")
	}

	// zweite Inventur: Kanban leert Karten; abbrechen gibt die Orte frei
	path = x.create(boss, n1)
	out = x.page(boss, path, 200)
	x.json("zählen", boss, path+"/counts", stItems(stocktakeCount{ID: x.rowOf(out, p1), Seen: p1, Qty: "0"}, stocktakeCount{ID: x.rowOf(out, p2), Seen: p2, Qty: "2,5"}), 200)
	x.json("buchen", boss, path+"/book", map[string]any{"reason": "Test ohne Bestätigung"}, 200)
	if full() != 2 { // Gesamtbestand 2 (nur noch am Fach 3)
		t.Errorf("volle Karten nach der Inventur: %d, erwartet 2", full())
	}
	path = x.create(anna, n2)
	if u := x.json("abbrechen (angelegt, nichts gezählt)", anna, path+"/cancel", map[string]any{"reason": "falschen Ort gewählt"}, 200).URL; !strings.HasPrefix(u, "/inventory/stocktake?msg=") {
		t.Errorf("nach dem Abbrechen: %q", u)
	}
	if out = x.page(anna, path, 200); !strings.Contains(out, "Abgebrochen") || strings.Contains(out, "st-qty") || x.stockAt(p3, n2) != 1 {
		t.Error("abgebrochene Inventur")
	}
	x.create(anna, n2) // wieder frei
}

// Rechte: nur Orte und Inventuren der eigenen Abteilung, keine Namen fremder Orte.
func TestStocktakeWebScope(t *testing.T) {
	x := newSTWeb(t)
	root := x.node("IR-Geheim ", "lagerort", "", x.dB) // fremd, mit einem eigenen Regal darunter
	inA := x.node("IR-InA ", "regal", root, x.dA)
	mixed := x.node("IR-Gemischt ", "lagerort", "", x.dA)
	x.node("IR-A1 ", "regal", mixed, "")
	nB := x.node("IR-VerstecktB ", "regal", mixed, x.dB)
	p, foreign := x.part("IR-P ", ""), x.part("IR-FremdTeil ", "")
	x.stock(p, inA, 2)
	x.stock(foreign, nB, 2)
	onlyA := x.person("irba", "inventory.book@"+x.dA)
	all, viewer := x.person("iral", "inventory.book", "inventory.correct"), x.person("irvw", "inventory.view")
	x.warm()

	out := x.page(onlyA, "/inventory/stocktake", 200)
	if !strings.Contains(out, `value="`+inA+`"`) || !strings.Contains(out, "IR-InA ") {
		t.Error("eigener Ort fehlt in der Auswahl")
	}
	for _, bad := range []string{"Geheim", "VerstecktB", `value="` + mixed + `"`, `value="` + root + `"`} {
		if strings.Contains(out, bad) {
			t.Errorf("%q in der Auswahl", bad)
		}
	}
	for name, loc := range map[string]string{"fremder Ort": root, "fremder Unterort": mixed, "unbekannt": p, "keine Kennung": "x", "leer": ""} {
		w := x.do(onlyA, "POST", "/inventory/stocktake", url.Values{"loc": {loc}}, nil)
		_, er := redirectMsg(t, w)
		if er == "" || strings.Contains(er, "IR-") || (loc != "" && er != stocktakeNoPlace) {
			t.Errorf("%s: %q", name, er)
		}
	}
	if out = x.page(onlyA, "/inventory/stocktake?loc="+mixed, 200); !strings.Contains(out, "oder an einem Unterort fehlt das Recht") {
		t.Error("Vorbelegung eines gesperrten Orts ohne Hinweis")
	}

	// Inventur einer Person mit Recht überall am fremden Oberort: die Person in A sieht ihren Teil
	// nur, wenn sie an allen Orten zählen darf – und nie den Namen des Oberorts
	path := x.create(all, root)
	out = x.page(onlyA, path, 200)
	if strings.Contains(out, "Geheim") || !strings.Contains(out, "Lagerort einer anderen Abteilung") || !strings.Contains(out, "IR-InA ") {
		t.Error("Inventur am fremden Oberort: Name sichtbar oder Zeilen fehlen")
	}
	if out = x.page(onlyA, "/inventory/stocktake", 200); strings.Contains(out, "Geheim") || !strings.Contains(out, path) {
		t.Error("Übersicht: Name des fremden Oberorts")
	}
	if out = x.page(all, path, 200); !strings.Contains(out, "IR-Geheim ") {
		t.Error("Recht überall: Name fehlt")
	}
	// fremdes Teil ergänzen
	if bad := x.json("fremdes Teil", onlyA, path+"/items", map[string]string{"node": inA, "part": foreign}, 400); !strings.Contains(bad.Error, "Ersatzteil gibt es nicht") || strings.Contains(bad.Error, "Fremd") {
		t.Errorf("fremdes Teil: %+v", bad)
	}

	pathMixed := x.create(all, mixed)
	x.page(onlyA, pathMixed, 404)
	if out = x.page(onlyA, "/inventory/stocktake", 200); strings.Contains(out, pathMixed) {
		t.Error("Inventur mit fremdem Ort in der Übersicht")
	}
	x.json("fremd zählen", onlyA, pathMixed+"/counts", stItems(), 403)
	x.json("fremd abbrechen", onlyA, pathMixed+"/cancel", map[string]any{"reason": "Test ohne Bestätigung"}, 403)
	x.page(onlyA, "/inventory/stocktake/"+p, 404)
	x.page(onlyA, "/inventory/stocktake/xyz", 404)
	x.json("unbekannt", onlyA, "/inventory/stocktake/"+p+"/counts", stItems(), 404)
	x.json("keine Kennung", onlyA, "/inventory/stocktake/xyz/book", nil, 404)
	x.page(viewer, "/inventory/stocktake", 403)
	x.page(viewer, path, 403)
}

// Zwei Personen zählen dieselbe Zeile: Die zweite überschreibt die erste nur bewusst.
func TestStocktakeWebSameRow(t *testing.T) {
	x := newSTWeb(t)
	n := x.node("IZ-F ", "lagerort", "", "")
	p, p2 := x.part("IZ-P ", ""), x.part("IZ-Q ", "")
	x.stock(p, n, 5)
	x.stock(p2, n, 5)
	anna, ben := x.person("izan", "inventory.book"), x.person("izbe", "inventory.book")
	x.exec(`UPDATE users SET first_name = 'Ben', last_name = 'Zweiter' WHERE id = $1::uuid`, ben)
	x.warm()
	path := x.create(anna, n)
	out := x.page(anna, path, 200)
	row, row2 := x.rowOf(out, p), x.rowOf(out, p2)
	cnt := func(seen, qty string) map[string]any {
		return stItems(stocktakeCount{ID: row2, Seen: p2, Qty: "1"}, stocktakeCount{ID: row, Seen: p, SeenQty: seen, Qty: qty})
	}
	x.json("Ben zählt", ben, path+"/counts", stItems(stocktakeCount{ID: row, Seen: p, Qty: "3,5"}), 200)
	bad := x.json("Anna zählt anders", anna, path+"/counts", cnt("", "4"), 409)
	if !bad.Reload || bad.Closed || bad.Row != row || !strings.Contains(bad.Error, "IZ-P ") || !strings.Contains(bad.Error, "3,5") || !strings.Contains(bad.Error, "Ben Zweiter") {
		t.Errorf("Meldung: %+v", bad)
	}
	if out = x.page(anna, path, 200); !strings.Contains(out, `data-ist="3,5"`) || strings.Contains(out, `data-ist="4"`) || strings.Contains(out, `data-ist="1"`) {
		t.Error("trotz Ablehnung gespeichert")
	}
	x.json("Anna zählt dasselbe", anna, path+"/counts", cnt("", "3.5"), 200)
	x.json("Anna entscheidet sich nach dem Neuladen", anna, path+"/counts", stItems(stocktakeCount{ID: row, Seen: p, SeenQty: "3,5", Qty: "4"}), 200)
	if out = x.page(ben, path, 200); !strings.Contains(out, `data-ist="4"`) {
		t.Error("bewusst geänderte Menge fehlt")
	}
}

// Anlegen: Ein Fehler der Datenbank heißt nicht „den Lagerort gibt es nicht“ und kommt nie roh auf die Seite.
func TestStocktakeWebCreateErrors(t *testing.T) {
	x := newSTWeb(t)
	n := x.node("IF-L ", "lagerort", "", "")
	uid := x.person("ifan", "inventory.book")
	x.warm()
	const retry = "Die Inventur konnte nicht angelegt werden. Bitte erneut versuchen."
	good := x.h.inv
	// technischer Fehler des Kerns: geschlossene Verbindung (kein PgError)
	closed, err := pgxpool.New(x.ctx, os.Getenv("PDH_TEST_DSN"))
	x.must(err)
	closed.Close()
	x.h.inv = inventory.NewService(inventory.NewRepository(closed))
	if _, er := redirectMsg(t, x.do(uid, "POST", "/inventory/stocktake", url.Values{"loc": {n}}, nil)); er != retry {
		t.Errorf("Orte nicht lesbar: %q", er)
	}
	x.h.inv = good
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"Zeitlimit":            {context.DeadlineExceeded, retry},
		"Datenbank":            {&pgconn.PgError{Code: "23503", Message: "violates foreign key"}, retry},
		"anderer Fehler":       {errors.New("conn closed"), retry},
		"Sperre der Datenbank": {&pgconn.PgError{Code: "P0001", Message: "dieser Lagerort ist gesperrt"}, "Dieser Lagerort ist gesperrt"},
		"fachlich":             {inventory.StocktakeDenied(400, "schon gesperrt"), "Schon gesperrt"},
	} {
		if got := x.h.stocktakeCreateText(x.req("POST", "/", uid, nil), c.err); got != c.want {
			t.Errorf("%s: %q, erwartet %q", name, got, c.want)
		}
	}
	x.create(uid, n)
	if _, er := redirectMsg(t, x.do(uid, "POST", "/inventory/stocktake", url.Values{"loc": {n}}, nil)); !strings.Contains(er, "laufende Inventur") {
		t.Errorf("zweite Inventur: %q", er)
	}
}

// Nach dem Speichern ist gespeichert: Lässt sich die Liste nicht neu laden oder ist die Inventur
// inzwischen zu, heißt die Antwort trotzdem „gespeichert“ (200) – mit Hinweis statt Fehler.
func TestStocktakeWebSaved(t *testing.T) {
	x := newSTWeb(t)
	node, part := x.node("IS-Fach ", "fach", "", ""), x.part("IS-P ", "")
	x.stock(part, node, 5)
	anna := x.person("isan", "inventory.book")
	x.warm()
	path := x.create(anna, node)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	saved := func(name, sid string, ctx context.Context) stReply {
		t.Helper()
		w := httptest.NewRecorder()
		x.h.stocktakeSaved(w, x.req("POST", path+"/counts", anna, nil).WithContext(ctx), sid, "zeile")
		var out stReply
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Errorf("%s: HTTP %d %s", name, w.Code, w.Body.String())
		}
		return out
	}
	ctx := x.req("GET", path, anna, nil).Context()
	if r := saved("offen", sid, ctx); r.Saved || r.HTML == "" || r.Row != "zeile" {
		t.Errorf("offen: %+v", r)
	}
	broken, cancel := context.WithCancel(ctx)
	cancel()
	if r := saved("Ladefehler", sid, broken); !r.Saved || r.Closed || r.HTML != "" || !strings.HasPrefix(r.Note, "Gespeichert.") || !strings.Contains(r.Note, "Zählliste neu laden") || r.Error != "" {
		t.Errorf("Ladefehler: %+v", r)
	}
	x.must(x.h.inv.CancelStocktake(context.Background(), sid, anna, "nur zum Testen angelegt", func(inventory.StocktakeCancelInfo) error { return nil }))
	if r := saved("geschlossen", sid, ctx); !r.Saved || !r.Closed || r.HTML != "" || !strings.HasPrefix(r.Note, "Gespeichert.") || !strings.Contains(r.Note, "Stand ansehen") || r.Error != "" {
		t.Errorf("geschlossen: %+v", r)
	}
	// nur lesen (neu laden) bleibt an einer geschlossenen Inventur ein Fehler
	if r := x.do(anna, "GET", path+"?zeilen=1", nil, nil); r.Code != http.StatusConflict {
		t.Errorf("neu laden: HTTP %d", r.Code)
	}
}

// Inventur als Nachweis auf den Seiten: Nummer, Bestätigung, Grund beim Buchen und Abbrechen,
// Abbruchrecht (Festlegung F2) und Storno der ganzen Inventur.
func TestStocktakeWebNachweis(t *testing.T) {
	x := newSTWeb(t)
	n1, n2 := x.node("IN-F1 ", "fach", "", ""), x.node("IN-F2 ", "fach", "", "")
	p1, p2 := x.part("IN-P1 ", ""), x.part("IN-P2 ", "")
	x.stock(p1, n1, 5)
	x.stock(p2, n2, 3)
	anna := x.person("inan", "inventory.book")
	boss := x.person("inbo", "inventory.book", "inventory.correct", "inventory.view")
	admin := x.person("inad", "inventory.admin", "inventory.book", "inventory.view")
	x.exec(`UPDATE users SET first_name = 'Anna', last_name = 'Nachweis' WHERE id = $1::uuid`, anna)
	x.warm()

	path := x.create(anna, n1)
	sid := strings.TrimPrefix(path, "/inventory/stocktake/")
	var number string
	x.must(x.pool.QueryRow(context.Background(), `SELECT number FROM inventory_sessions WHERE id = $1::uuid`, sid).Scan(&number))
	if out := x.page(anna, path, 200); !strings.Contains(out, number) {
		t.Errorf("Zählliste ohne Nummer %s", number)
	}
	if out := x.page(anna, "/inventory/stocktake", 200); !strings.Contains(out, number) {
		t.Errorf("Übersicht ohne Nummer %s", number)
	}
	row := x.rowOf(x.page(anna, path, 200), p1)
	x.json("zählen", anna, path+"/counts", stItems(stocktakeCount{ID: row, Seen: p1, Qty: "4"}), 200)
	if got := x.id(`SELECT source FROM inventory_count_entries WHERE session_id = $1::uuid`, sid); got != "page" {
		t.Errorf("Quelle des Zähleintrags: %q", got)
	}
	if out := x.page(anna, path, 200); !strings.Contains(out, "Bestätigt: 0 von 1 Zählenden") || !strings.Contains(out, `data-st="confirm"`) {
		t.Error("Zählliste ohne Stand der Bestätigung oder Knopf")
	}
	out := x.json("buchen ohne Bestätigung", boss, path+"/book", map[string]any{}, 409)
	if !out.Unconfirmed || !strings.Contains(out.Error, "Anna Nachweis") {
		t.Errorf("Antwort: %+v", out)
	}
	x.json("abbrechen: angelegt, aber schon gezählt", anna, path+"/cancel", map[string]any{"reason": "doch nicht heute"}, 403)
	x.json("bestätigen ohne gezählt", boss, path+"/confirm", map[string]any{}, 400)
	x.json("bestätigen", anna, path+"/confirm", map[string]any{}, 200)
	if page := x.page(anna, path, 200); !strings.Contains(page, "Bestätigt: 1 von 1 Zählenden") || strings.Contains(page, `data-st="confirm"`) && !strings.Contains(page, `data-st="confirm" hidden`) {
		t.Error("Stand nach der Bestätigung")
	}
	x.json("buchen", boss, path+"/book", map[string]any{}, 200)

	// Storno der ganzen Inventur: nur mit Lager-Administration an allen Orten
	if page := x.page(boss, path, 200); strings.Contains(page, path+"/reverse") {
		t.Error("Storno ohne Recht angeboten")
	}
	if page := x.page(admin, path, 200); !strings.Contains(page, path+"/reverse") {
		t.Error("Storno mit Recht nicht angeboten")
	}
	if w := x.do(boss, "POST", path+"/reverse", url.Values{"reason": {"falsches Regal gezählt"}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("Storno ohne Recht: %d", w.Code)
	}
	// Korrigieren und Stornieren ohne Lager-Administration reichen für eine ganze Inventur nicht
	half := x.person("inst", "inventory.book", "inventory.correct", "inventory.storno", "inventory.view")
	x.warm()
	if page := x.page(half, path, 200); strings.Contains(page, path+"/reverse") {
		t.Error("Storno ohne Administration angeboten")
	}
	if w := x.do(half, "POST", path+"/reverse", url.Values{"reason": {"falsches Regal gezählt"}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("Storno ohne Administration: %d", w.Code)
	}
	w := x.do(admin, "POST", path+"/reverse", url.Values{"reason": {"kurz"}}, nil)
	if loc, _ := url.QueryUnescape(w.Header().Get("Location")); w.Code != http.StatusSeeOther || !strings.Contains(loc, "err=") {
		t.Errorf("kurzer Grund: %d %s", w.Code, loc)
	}
	w = x.do(admin, "POST", path+"/reverse", url.Values{"reason": {"falsches Regal gezählt"}}, nil)
	if loc, _ := url.QueryUnescape(w.Header().Get("Location")); w.Code != http.StatusSeeOther || !strings.Contains(loc, "msg=") {
		t.Fatalf("Storno: %d %s", w.Code, loc)
	}
	if got := x.id(`SELECT qty::float8::text FROM spare_part_stock WHERE part_id = $1::uuid AND storage_node_id = $2::uuid`, p1, n1); got != "5" {
		t.Errorf("Bestand nach dem Storno: %s", got)
	}
	if page := x.page(admin, path, 200); !strings.Contains(page, "Storniert") || !strings.Contains(page, "falsches Regal gezählt") || strings.Contains(page, path+"/reverse") {
		t.Error("stornierte Inventur: Anzeige")
	}

	// Abbrechen: wer angelegt hat, darf, solange nichts gezählt ist – immer mit Grund
	other := x.create(anna, n2)
	x.json("ohne Grund", anna, other+"/cancel", map[string]any{}, 400)
	x.json("abbrechen", anna, other+"/cancel", map[string]any{"reason": "falschen Ort gewählt"}, 200)
	if page := x.page(anna, other, 200); !strings.Contains(page, "falschen Ort gewählt") {
		t.Error("abgebrochene Inventur ohne Grund in der Anzeige")
	}
}

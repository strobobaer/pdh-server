//go:build integration

// Seite „Umbuchen“ /inventory/transfer (0.82.103): Positionen in einer Umbuchung, Rechte je Ort,
// Einmal-Kennung, Vorbelegung ohne Namen fremder Orte, Terminal und Taste im Menüband.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run StockTransfer ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"pdh/pkg/testdb"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
)

// transferForm: Formular der Seite „Umbuchen“ – pairs sind Teil und Menge im Wechsel.
func transferForm(once, from, to string, pairs ...string) url.Values {
	f := url.Values{"once": {once}, "from": {from}, "to": {to}}
	for i := 0; i+1 < len(pairs); i += 2 {
		f.Add("pos_part", pairs[i])
		f.Add("pos_qty", pairs[i+1])
	}
	return f
}

func (e *srEnv) postTransfer(uid string, f url.Values) *httptest.ResponseRecorder {
	return e.serve("/inventory/transfer", e.h.StockTransferWeb, e.req("POST", "/inventory/transfer", uid, f))
}

func (e *srEnv) cleanOnce(uids ...string) {
	e.t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM request_once WHERE path IN ('/inventory/transfer', '/inventory/book', '/inventory/transfer:closed', '/inventory/book:closed') AND user_id = ANY($1::uuid[])`, uids)
	})
}

func TestStockTransferWebBooks(t *testing.T) {
	e := newSREnv(t)
	n1, n2 := e.node("UW-1 ", "regal", "", ""), e.node("UW-2 ", "regal", "", "")
	p1, p2 := e.part("UW-T1 ", ""), e.part("UW-T2 ", "")
	e.stock(p1, n1, 5)
	e.stock(p2, n1, 2)
	uid := e.person("uwbo", "inventory.book")
	other, none := e.person("uwbo2", "inventory.book"), e.person("uwbo3", "inventory.view") // für „schon gebucht?“
	e.warm()
	e.cleanOnce(uid)

	// zwei Positionen: beide gebucht, eine Umbuchung; Von und Nach bleiben stehen
	f := transferForm("uw1-"+e.sfx, n1, n2, p1, "3", p2, "2")
	f.Set("reference", strings.Repeat("ä", 300))
	f.Set("notes", "Regal voll")
	w := e.postTransfer(uid, f)
	msg, er := redirectMsg(t, w)
	if er != "" || !strings.Contains(msg, "2 Position(en) umgebucht") || !strings.Contains(msg, "UW-1 ") || !strings.Contains(msg, "jetzt leer") {
		t.Fatalf("Meldung %q, Fehler %q", msg, er)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	if q := loc.Query(); loc.Path != "/inventory/transfer" || q.Get("loc") != n1 || q.Get("nach") != n2 || q.Get("reference") != "" || q.Get("notes") != "" {
		t.Errorf("Weiterleitung: %s", loc)
	}
	for _, c := range []struct {
		part, node string
		want       float64
	}{{p1, n1, 2}, {p1, n2, 3}, {p2, n1, 0}, {p2, n2, 2}} {
		if got := e.stockAt(c.part, c.node); got != c.want {
			t.Errorf("Bestand %v, erwartet %v", got, c.want)
		}
	}
	var ids, rows int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(DISTINCT transfer_id), COUNT(transfer_id) FROM stock_movements WHERE part_id = ANY($1::uuid[])`, []string{p1, p2}).Scan(&ids, &rows))
	if ids != 1 || rows != 4 {
		t.Errorf("%d Umbuchungen mit %d Bewegungen, erwartet 1 mit 4", ids, rows)
	}
	var ref, notes, by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT reference, notes, created_by::text FROM stock_movements WHERE part_id = $1::uuid AND type = 'transfer'`, p1).Scan(&ref, &notes, &by))
	if len([]rune(ref)) != 255 || notes != "Regal voll" || by != uid {
		t.Errorf("Referenz %d Zeichen, Notiz %q, von %s", len([]rune(ref)), notes, by)
	}

	// noch einmal dieselbe Einmal-Kennung: nichts gebucht
	w = e.postTransfer(uid, transferForm("uw1-"+e.sfx, n1, n2, p1, "1"))
	if _, er := redirectMsg(t, w); er != "Diese Buchung wurde schon ausgeführt." || e.stockAt(p1, n1) != 2 {
		t.Errorf("doppelt abgeschickt: %q, Bestand %v", er, e.stockAt(p1, n1))
	}
	if !strings.Contains(w.Header().Get("Location"), "ok=1") { // die Positionen kommen dann nicht zurück
		t.Errorf("doppelt abgeschickt: %s", w.Header().Get("Location"))
	}
	// dieselbe Kennung auf „Material buchen“ ist eine andere Buchung, jede Seite mit ihrem Pfad
	w = e.serve("/inventory/book", e.h.MaterialBookWeb, e.req("POST", "/inventory/book", uid, pos(url.Values{"art": {"in"}, "once": {"uw1-" + e.sfx}}, p1, n1, "1")))
	if _, er := redirectMsg(t, w); er != "" || e.stockAt(p1, n1) != 3 {
		t.Errorf("gleiche Kennung auf Material buchen: %q", er)
	}
	for path, token := range map[string]string{"/inventory/transfer": pageOnceToken("transfer", uid, "uw1-"+e.sfx), "/inventory/book": bookOnceToken(uid, "uw1-"+e.sfx)} {
		var n int
		e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM request_once WHERE token = $1::uuid AND path = $2`, token, path).Scan(&n))
		if n != 1 {
			t.Errorf("Einmal-Kennung für %s: %d Einträge", path, n)
		}
	}
	// schon gebucht? – nur die eigene Kennung, Recht wie beim Buchen
	onceState := func(who, query string) (int, string) {
		w := e.serve("/inventory/book/once", e.h.MaterialBookOnceWeb, e.req("GET", "/inventory/book/once?"+query, who, nil))
		var got struct{ State string }
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got.State
	}
	for _, c := range []struct {
		who, query, want string
		code             int
	}{
		{uid, "art=transfer&once=uw1-" + e.sfx, "done", 200}, {uid, "once=uw1-" + e.sfx, "done", 200},
		{uid, "art=transfer&once=uw9-" + e.sfx, "open", 200}, {other, "art=transfer&once=uw1-" + e.sfx, "open", 200},
		{none, "art=transfer&once=uw1-" + e.sfx, "", 403}, {uid, "art=transfer", "", 400},
	} {
		if code, got := onceState(c.who, c.query); code != c.code || got != c.want {
			t.Errorf("schon gebucht? %s: %d %q, erwartet %d %q", c.query, code, got, c.code, c.want)
		}
	}

	// Fehler: nichts gebucht, Eingaben bleiben, Kennung bleibt frei
	f = transferForm("uw2-"+e.sfx, n1, n2, p1, "1", p2, "9")
	f.Set("reference", "R1")
	f.Set("notes", "N1")
	w = e.postTransfer(uid, f)
	if _, er = redirectMsg(t, w); !strings.HasPrefix(er, "Position 2") || !strings.Contains(er, "nicht genug Bestand") || e.stockAt(p1, n1) != 3 {
		t.Errorf("zu viel: %q, Bestand %v", er, e.stockAt(p1, n1))
	}
	loc, _ = url.Parse(w.Header().Get("Location"))
	if q := loc.Query(); q.Get("loc") != n1 || q.Get("nach") != n2 || q.Get("reference") != "R1" || q.Get("notes") != "N1" {
		t.Errorf("Eingaben nach dem Fehler: %s", loc)
	}
	// eine lange Notiz steht nur mit ihrem Anfang in der Weiterleitung (Platz für den Antwortkopf im nginx)
	f.Set("notes", strings.Repeat("д", 1000))
	f.Set("reference", strings.Repeat("д", 255))
	w = e.postTransfer(uid, f)
	loc, _ = url.Parse(w.Header().Get("Location"))
	if n := len([]rune(loc.Query().Get("notes"))); n != 301 || len(w.Header().Get("Location")) > 4000 {
		t.Errorf("lange Notiz: %d Zeichen, Location %d Byte", n, len(w.Header().Get("Location")))
	}
	if _, er := redirectMsg(t, e.postTransfer(uid, transferForm("uw2-"+e.sfx, n1, n2, p1, "0,5"))); er != "" || e.stockAt(p1, n1) != 2.5 {
		t.Errorf("zweiter Versuch: %q, Bestand %v", er, e.stockAt(p1, n1))
	}

	// abgelehnte Eingaben
	many := transferForm("uw3-"+e.sfx, n1, n2)
	for i := 0; i <= inventory.MaxTransferItems; i++ {
		many.Add("pos_part", p1)
		many.Add("pos_qty", "0,001")
	}
	short := transferForm("uw4-"+e.sfx, n1, n2, p1, "1")
	short.Add("pos_part", p2)
	for name, c := range map[string]struct {
		f    url.Values
		want string
	}{
		"ohne Kennung":     {transferForm("", n1, n2, p1, "1"), "veraltet"},
		"ohne Ziel":        {transferForm("uw5-"+e.sfx, n1, "", p1, "1"), "Nach Lagerort"},
		"gleicher Ort":     {transferForm("uw6-"+e.sfx, n1, strings.ToUpper(n1), p1, "1"), "gleich"},
		"unbekannter Ort":  {transferForm("uw7-"+e.sfx, n1, p1, p1, "1"), "Nach Lagerort"},
		"keine Position":   {transferForm("uw8-"+e.sfx, n1, n2), "mindestens ein Teil"},
		"Menge 0":          {transferForm("uw9-"+e.sfx, n1, n2, p1, "0"), "Position 1"},
		"Menge keine Zahl": {transferForm("uwa-"+e.sfx, n1, n2, p1, "NaN"), "Position 1"},
		"unbekanntes Teil": {transferForm("uwb-"+e.sfx, n1, n2, p1, "1", n1, "1"), "Position 2"},
		"unvollständig":    {short, "unvollständig"},
		"zu viele":         {many, "100"},
	} {
		if _, er := redirectMsg(t, e.postTransfer(uid, c.f)); !strings.Contains(er, c.want) {
			t.Errorf("%s: %q, erwartet %q", name, er, c.want)
		}
	}
	if e.stockAt(p1, n1) != 2.5 {
		t.Errorf("Bestand nach Ablehnungen: %v", e.stockAt(p1, n1))
	}
}

// Rechte: inventory.book in der Abteilung beider Orte; Orte fremder Abteilungen erscheinen nirgends.
func TestStockTransferWebScope(t *testing.T) {
	e := newSREnv(t)
	nA, nA2 := e.node("UR-A1 ", "regal", "", e.dA), e.node("UR-A2 ", "regal", "", e.dA)
	nB := e.node("UR-Geheim ", "lagerort", "", e.dB)
	e.node("UR-InA ", "regal", nB, e.dA) // eigener Ort unter einem fremden
	free := e.node("UR-Frei ", "regal", "", "")
	p := e.part("UR-Teil ", "")
	pPlantB := e.part("UR-AnlB ", e.plant("UR-Anlage ", e.dB))
	pB := e.part("UR-NurB ", "")
	e.stock(p, nA, 5)
	e.stock(p, nB, 7)
	e.stock(pPlantB, nA, 5)
	e.stock(pB, nB, 5)
	onlyA := e.person("urba", "inventory.book@"+e.dA)
	onlyB := e.person("urbb", "inventory.book@"+e.dB)
	mixed := e.person("urmi", "inventory.book@"+e.dA, "inventory.correct@"+e.dB)
	both := e.person("urbo", "inventory.book")
	e.warm()
	e.cleanOnce(onlyA, onlyB, mixed, both)
	e.inRepoRoot()

	n := 0
	post := func(uid, from, to string, pairs ...string) string {
		n++
		w := e.postTransfer(uid, transferForm(fmt.Sprintf("ur%d-%s", n, e.sfx), from, to, pairs...))
		_, er := redirectMsg(t, w)
		if uid != both && strings.Contains(w.Header().Get("Location"), "Geheim") {
			t.Errorf("Name eines fremden Orts in der Weiterleitung: %s", w.Header().Get("Location"))
		}
		return er
	}
	const noPlace = "oder dort fehlt das Recht zum Buchen"
	for name, c := range map[string][2]string{
		"Ziel fremd":              {post(onlyA, nA, nB, p, "1"), noPlace},
		"Quelle fremd":            {post(onlyB, nA, nB, p, "1"), noPlace},
		"Korrektur-Recht am Ziel": {post(mixed, nA, nB, p, "1"), noPlace},
		// Ort ohne Abteilung: es zählt die Anlage des Teils
		"Teil einer fremden Anlage": {post(onlyA, nA, free, pPlantB, "1"), "Position 1"},
		"zweite Position nicht":     {post(onlyA, nA, free, p, "1", pPlantB, "1"), "Position 2"},
		"Teil nur in B":             {post(onlyA, nA, nA2, pB, "1"), "Position 1"},
	} {
		if !strings.Contains(c[0], c[1]) {
			t.Errorf("%s: %q, erwartet %q", name, c[0], c[1])
		}
	}
	if a, b := e.stockAt(p, nA), e.stockAt(p, nB); a != 5 || b != 7 || e.stockAt(pPlantB, nA) != 5 {
		t.Fatalf("trotz Ablehnung gebucht: %v und %v", a, b)
	}
	if er := post(onlyA, nA, nA2, p, "2", pPlantB, "1"); er != "" || e.stockAt(p, nA2) != 2 {
		t.Errorf("in der eigenen Abteilung: %q", er)
	}
	if er := post(both, nA, nB, p, "1"); er != "" || e.stockAt(p, nB) != 8 {
		t.Errorf("Recht überall: %q", er)
	}

	page := func(uid, query string) string {
		w := e.serve("/inventory/transfer", e.h.StockTransferPage, e.req("GET", "/inventory/transfer"+query, uid, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("Seite: HTTP %d", w.Code)
		}
		return w.Body.String()
	}
	// Vorbelegung: Position und Quellort; keine Namen fremder Orte (auch nicht als Teil eines Pfads)
	out := page(onlyA, "?teil="+p+"&loc="+nA)
	for _, want := range []string{`<option value="` + nA + `" selected>`, `"id":"` + p + `"`, "UR-InA ", "UR-Frei "} {
		if !strings.Contains(out, want) {
			t.Errorf("Vorbelegung: %q fehlt", want)
		}
	}
	if strings.Contains(out, "Geheim") || strings.Contains(out, nB) {
		t.Error("Ort einer fremden Abteilung auf der Seite")
	}
	if strings.Contains(page(mixed, "?teil="+p), nB) { // Korrektur-Recht zählt hier nicht
		t.Error("Ort mit bloßem Korrektur-Recht auf der Seite")
	}
	out = page(onlyA, "?teil="+pB+"&loc="+nB)
	if strings.Contains(out, "UR-NurB") || strings.Contains(out, "Geheim") || !strings.Contains(out, "Recht zum Buchen") {
		t.Error("Vorbelegung mit fremdem Teil und Ort")
	}
	if !strings.Contains(page(both, "?loc="+nB), `<option value="`+nB+`" selected>UR-Geheim`) {
		t.Error("Recht überall: Ort nicht vorbelegt")
	}
	// Teilesuche der Seite: nur Orte mit inventory.book; die von „Material buchen“ bleibt wie bisher
	find := func(uid, query string) string {
		return e.serve("/inventory/book/part", e.h.MaterialBookPartWeb, e.req("GET", "/inventory/book/part?"+query+"id="+p, uid, nil)).Body.String()
	}
	if s := find(mixed, "art=transfer&"); strings.Contains(s, nB) || !strings.Contains(s, nA) {
		t.Errorf("Teilesuche Umbuchen: %s", s)
	}
	if s := find(mixed, ""); !strings.Contains(s, nB) || !strings.Contains(s, nA) {
		t.Errorf("Teilesuche Material buchen: %s", s)
	}
}

// Terminal: wie „Material buchen“ – Schalter, Betriebsart „nur mit Karte“, die Person der Karte bucht.
func TestStockTransferWebTerminal(t *testing.T) {
	x := newPDHEnv(t)
	e := x.e
	part := e.id(`INSERT INTO spare_parts (part_number, name, unit, created_by) VALUES ('UTT-'||$1::text, 'Riemen', 'Stk', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	n1 := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('UTT Regal 1 '||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	n2 := e.id(`INSERT INTO storage_nodes (name, type, created_by) VALUES ('UTT Regal 2 '||$1::text, 'regal', $2::uuid) RETURNING id::text`, e.sfx, x.person)
	t.Cleanup(func() {
		bg := context.Background()
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Parts: []string{part}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE part_id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_parts WHERE id = $1::uuid`, part)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = ANY($1::uuid[])`, []string{n1, n2})
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_settings WHERE user_id = $1::uuid`, x.term)
		_, _ = e.pool.Exec(bg, `DELETE FROM request_once WHERE path = '/inventory/transfer' AND user_id = $1::uuid`, x.term)
	})
	x.h.inv = inventory.NewService(inventory.NewRepository(e.pool))
	_, err := x.h.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: part, Type: inventory.MovementIn, Qty: 5, StorageNodeID: n1, Reference: "UTT-Start"}, x.person)
	e.must(err)
	r := chi.NewRouter()
	r.Use(x.h.authMiddleware)
	r.Get("/inventory/transfer", x.h.StockTransferPage)
	r.Post("/inventory/transfer", x.h.StockTransferWeb)
	setFn := func(on bool) {
		e.exec(`INSERT INTO terminal_settings (user_id) VALUES ($1::uuid) ON CONFLICT (user_id) DO NOTHING`, x.term)
		e.exec(`UPDATE terminal_settings SET fn_material = $2, fn_material_at = now() WHERE user_id = $1::uuid`, x.term, on)
	}
	n := 0
	send := func(method string) *httptest.ResponseRecorder {
		n++
		q := httptest.NewRequest(method, "/inventory/transfer", strings.NewReader(transferForm(fmt.Sprintf("utt%d-%s", n, e.sfx), n1, n2, part, "2").Encode()))
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		q.AddCookie(x.devCookie)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, q)
		return rec
	}
	setFn(false)
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		if rec := send(m); rec.Code != http.StatusForbidden {
			t.Errorf("Schalter aus, %s: HTTP %d", m, rec.Code)
		}
	}
	setFn(true)
	e.must(x.h.saveTerminalVorgaengeModus(e.ctx, x.term, vorgModusNurKarte, x.person))
	if _, er := redirectMsg(t, send(http.MethodPost)); !strings.Contains(er, "Karte") {
		t.Errorf("nur mit Karte ohne Karte: %q", er)
	}
	e.must(x.h.cardSessionStart(e.ctx, x.term, x.person))
	if _, er := redirectMsg(t, send(http.MethodPost)); er != "" {
		t.Fatalf("mit Karte: %q", er)
	}
	var notes string
	var rows int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(MIN(notes), ''), COUNT(*) FROM stock_movements WHERE part_id = $1::uuid AND transfer_id IS NOT NULL AND created_by = $2::uuid`, part, x.person).Scan(&notes, &rows))
	if rows != 2 || !strings.Contains(notes, "am Terminal") {
		t.Errorf("%d Bewegungen der Person mit der Karte (erwartet 2), Notiz %q", rows, notes)
	}
}

// Menüband der Lagerseiten: „Umbuchen“ am festen Ort nur mit inventory.book dort (wie die Buchung).
func TestStockTransferRibbonFixedNode(t *testing.T) {
	e := newSREnv(t)
	nA, nB := e.node("UB-A ", "lagerort", "", e.dA), e.node("UB-B ", "lagerort", "", e.dB)
	p := e.part("UB-Teil ", "")
	e.stock(p, nA, 1)
	uid := e.person("ubab", "inventory.view", "inventory.book@"+e.dA, "inventory.correct@"+e.dB)
	e.warm()
	acts := func(node string) stockActs {
		return e.h.stockActsFor(e.req("GET", "/inventory", uid, nil), &BaseData{NewFrame: true, Lang: "de", Stock: &stockFrame{Page: "parts"}}, stockSel{NodeID: node, OpenID: p})
	}
	if a := acts(nA); !a.Transfer.OK {
		t.Errorf("Ort der eigenen Abteilung: %+v", a.Transfer)
	}
	if a := acts(nB); a.Transfer.OK || !a.Book.OK || !strings.Contains(a.Transfer.Why, "SRB") {
		t.Errorf("Ort mit bloßem Korrektur-Recht: Umbuchen %+v, Material buchen %+v", a.Transfer, a.Book)
	}
}

// Lassen sich Orte oder Abteilungen nicht laden, heißt es nicht „fehlt das Recht“ – gebucht wird nichts.
func TestStockTransferWebLoadError(t *testing.T) {
	e := newSREnv(t)
	n1, n2 := e.node("UL-1 ", "regal", "", ""), e.node("UL-2 ", "regal", "", "")
	p := e.part("UL-T ", "")
	e.stock(p, n1, 5)
	uid := e.person("ulad", "inventory.book")
	e.warm()
	e.cleanOnce(uid)
	e.inRepoRoot()
	const want = "Die Lagerorte konnten nicht geladen werden. Bitte erneut versuchen."
	gone, cancel := context.WithCancel(e.ctx) // jede Abfrage der Seite scheitert
	cancel()
	req := func(method, path string, f url.Values) *http.Request {
		q := e.req(method, path, uid, f)
		return q.WithContext(context.WithValue(gone, "user", q.Context().Value("user")))
	}
	w := httptest.NewRecorder()
	e.h.StockTransferWeb(w, req("POST", "/inventory/transfer", transferForm("ul1-"+e.sfx, n1, n2, p, "1")))
	if _, er := redirectMsg(t, w); er != want || e.stockAt(p, n1) != 5 {
		t.Errorf("Buchen: %q, Bestand %v", er, e.stockAt(p, n1))
	}
	w = httptest.NewRecorder()
	e.h.StockTransferPage(w, req("GET", "/inventory/transfer?loc="+n1+"&nach="+n2, nil))
	if out := w.Body.String(); !strings.Contains(out, want) || strings.Contains(out, "fehlt das Recht") {
		t.Errorf("Seite: HTTP %d, Meldung fehlt oder nennt das Recht", w.Code)
	}
}

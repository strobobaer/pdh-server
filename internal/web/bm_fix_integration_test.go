//go:build integration

// Betriebsmittelausgabe (0.82.136): Nachbesserungen nach der Codex-Prüfung (Rechte je Stelle, offene Menge
// je Stelle, Kosten der Rückgabe, Terminal-Zuordnung, Karteninhaber, Aufheben, Migration).
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"pdh/pkg/testdb"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

// ctxHandler: Handler mit Benutzerdienst und Token-Geheimnis (Kartensitzung, Kartensuche).
func (b *bmEnv) ctxHandler() *Handler {
	// derselbe Handler (Kopie wäre eine Kopie der Sperren): die Testumgebung gehört nur diesem Test
	h := b.h
	h.users = users.NewService(users.NewRepository(b.e.pool), "test-secret", 1)
	h.jwtSecret = "test-geheim"
	return h
}

func (b *bmEnv) getReq(uid string, system bool) *http.Request {
	return withUser(httptest.NewRequest(http.MethodGet, "/bm", nil), &users.User{ID: uid, Role: users.Role(b.role), IsSystemUser: system})
}

// Punkte 1 und 2: erlaubte Stellen je Recht getrennt; Rückgabe nur mit gewählter Stelle.
func TestBMStellenPerRight(t *testing.T) {
	b := newBMEnv(t)
	u := b.e.user("bmmix", b.role, false)
	b.e.grant(u, "bm.issue", b.deptA, true)
	b.e.warm()
	req := b.getReq(u, false)
	issue, _, err := b.h.bmStellenFor(req, "bm.issue")
	if err != nil {
		t.Fatal(err)
	}
	if len(issue) != 1 || issue[0].Value != b.pointA {
		t.Errorf("bm.issue: Stellen %v, erwartet nur A", issue)
	}
	if adm, _, _ := b.h.bmStellenFor(req, "bm.admin"); len(adm) != 0 {
		t.Errorf("bm.admin: Stellen %v, erwartet keine (nur bm.issue erteilt)", adm)
	}
	// Verwalter von B (bm.admin schließt alle Rechte des Bereichs ein) sieht B, aber nicht A
	admB := b.e.user("bmadmb", b.role, false)
	b.e.grant(admB, "bm.admin", b.deptB, true)
	b.e.warm()
	if s, _, _ := b.h.bmStellenFor(b.getReq(admB, false), "bm.admin"); len(s) != 1 || s[0].Value != b.pointB {
		t.Errorf("bm.admin in B: Stellen %v", s)
	}
	// Rückgabe ohne Stelle zeigt nichts, auch nicht für fremde Lager
	_, er := redirectMsg(t, b.post(b.issuerB, "/bm/issue", b.h.BMBookWeb(inventory.BMIssue), b.issueForm(b.pointB, b.partRet, "2")))
	if er != "" {
		t.Fatal(er)
	}
	if rows, err := b.h.bmReturnRows(b.getReq(u, false), b.person, ""); err != nil || len(rows) != 0 {
		t.Errorf("Rückgabe ohne Stelle: %v %v", rows, err)
	}
	if rows, err := b.h.bmReturnRows(b.getReq(u, false), b.person, b.pointA); err != nil || len(rows) != 0 {
		t.Errorf("Rückgabe an A (ausgegeben wurde nur an B): %v %v", rows, err)
	}
}

// Punkte 1 und 2 (Runde 2): offene Menge und Rückgabe gelten je Ausgabestelle; Kosten zum Preis der Ausgabe.
func TestBMReturnPerStoreAtIssuePrice(t *testing.T) {
	b := newBMEnv(t)
	issue, ret := b.h.BMBookWeb(inventory.BMIssue), b.h.BMBookWeb(inventory.BMReturn)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, "2"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	b.e.exec(`UPDATE spare_parts SET price = 4 WHERE id = $1::uuid`, b.partRet)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, "2"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	if _, er := redirectMsg(t, b.post(b.issuerB, "/bm/issue", issue, b.issueForm(b.pointB, b.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	retForm := func(node, qty string) url.Values {
		return url.Values{"tab": {"rueckgabe"}, "stelle": {node}, "person": {b.person}, "r_" + b.partRet + "|" + b.kst + "|": {qty}}
	}
	// ohne Verwendungsort abgelehnt
	f := url.Values{"stelle": {b.pointB}, "person": {b.person}, "q_" + b.partRet: {"1"}}
	if _, er := redirectMsg(t, b.post(b.issuerB, "/bm/return", ret, f)); !strings.Contains(er, "Verwendungsort") {
		t.Errorf("ohne Verwendungsort: %q", er)
	}
	// Lesen: jede Stelle sieht nur ihre eigene offene Menge (A 4, B 1), nichts der anderen
	for node, want := range map[string]float64{b.pointA: 4, b.pointB: 1} {
		rows, err := b.h.bmHeld(b.getReq(b.issuerB, false), b.person, node, nil)
		if err != nil || len(rows) != 1 || rows[0].QtyNum != want {
			t.Fatalf("offene Menge an %s: %v %v", node, rows, err)
		}
	}
	if rows, _ := b.h.bmHeld(b.getReq(b.issuerB, false), "", "", []string{b.pointB}); len(rows) != 1 || rows[0].QtyNum != 1 {
		t.Errorf("Wer hat noch was an B: %v", rows)
	}
	// Buchen rechnet gleich: an B ist nur 1 offen
	if _, er := redirectMsg(t, b.post(b.issuerB, "/bm/return", ret, retForm(b.pointB, "2"))); !strings.Contains(er, "nur noch 1") {
		t.Errorf("zu viel an B: %q", er)
	}
	msg, er := redirectMsg(t, b.post(b.issuerB, "/bm/return", ret, retForm(b.pointB, "1")))
	if er != "" || !strings.Contains(msg, "4,00") {
		t.Fatalf("Rückgabe an B: msg %q err %q", msg, er)
	}
	// an A: die ältesten Ausgaben zuerst (2 × 2,50 und 1 × 4,00 = 9,00), 4 sind offen
	msg, er = redirectMsg(t, b.post(b.issuer, "/bm/return", ret, retForm(b.pointA, "3")))
	if er != "" || !strings.Contains(msg, "9,00") {
		t.Fatalf("Rückgabe an A: msg %q err %q", msg, er)
	}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, retForm(b.pointA, "2"))); !strings.Contains(er, "nur noch 1") {
		t.Errorf("zu viel an A: %q", er)
	}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, retForm(b.pointA, "1"))); er != "" {
		t.Fatalf("letzte Rückgabe: %q", er)
	}
	var net float64
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(SUM(cost), 0)::float8 FROM bm_issues WHERE cost_center_id = $1::uuid AND part_id = $2::uuid`, b.kst, b.partRet).Scan(&net))
	if net != 0 {
		t.Errorf("netto je Kostenstelle: %v", net)
	}
}

// Punkt 7 (Runde 2): Teilrückgaben runden kumulativ, die Summe bleibt genau 0 (1 × 0,10 € in vier Viertelmengen).
func TestBMReturnRoundingNetZero(t *testing.T) {
	b := newBMEnv(t)
	b.e.exec(`UPDATE spare_parts SET price = 0.10 WHERE id = $1::uuid`, b.partRet)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", b.h.BMBookWeb(inventory.BMIssue), b.issueForm(b.pointA, b.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	ret := b.h.BMBookWeb(inventory.BMReturn)
	for i := 0; i < 4; i++ {
		f := url.Values{"tab": {"rueckgabe"}, "stelle": {b.pointA}, "person": {b.person}, "r_" + b.partRet + "|" + b.kst + "|": {"0,25"}}
		if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, f)); er != "" {
			t.Fatalf("Rückgabe %d: %q", i+1, er)
		}
	}
	var net float64
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(SUM(cost), 0)::float8 FROM bm_issues WHERE cost_center_id = $1::uuid AND part_id = $2::uuid`, b.kst, b.partRet).Scan(&net))
	if net != 0 {
		t.Errorf("Saldo nach vollständiger Rückgabe in Teilen: %v", net)
	}
}

// Punkt 3: Terminal zuordnen und lösen nur mit bm.admin am alten und neuen Lager und in der Abteilung des Terminals.
func TestBMTerminalAssignScope(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	adminA := e.user("bmadma", b.role, false)
	e.grant(adminA, "bm.admin", b.deptA, true)
	e.warm()
	store := func(name, dept string) string {
		n := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, true) RETURNING id::text`, name+e.sfx, b.boss, dept)
		e.exec(`INSERT INTO bm_stores (storage_node_id) VALUES ($1::uuid)`, n)
		t.Cleanup(func() {
			_, _ = e.pool.Exec(context.Background(), `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`, n)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, n)
			_, _ = e.pool.Exec(context.Background(), `DELETE FROM storage_nodes WHERE id = $1::uuid`, n)
		})
		return n
	}
	sA, sB := store("BM TL A ", b.deptA), store("BM TL B ", b.deptB)
	termA, termB := e.user("bmtera", b.role, true), e.user("bmterb", b.role, true)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, termA, b.deptA)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, termB, b.deptB)
	assign := func(user, node string) int {
		return b.post(adminA, "/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {user}, "node": {node}}).Code
	}
	if c := assign(termB, sA); c != http.StatusForbidden {
		t.Errorf("Terminal einer fremden Abteilung zuordnen: HTTP %d", c)
	}
	if c := assign(termA, sB); c != http.StatusForbidden {
		t.Errorf("auf ein Lager einer fremden Abteilung: HTTP %d", c)
	}
	if c := assign(termA, sA); c != http.StatusSeeOther {
		t.Fatalf("eigenes Terminal, eigenes Lager: HTTP %d", c)
	}
	// ein Terminal, das (von einem Verwalter der Abteilung B) am Lager B hängt, lässt sich von A weder lösen noch umhängen
	e.exec(`INSERT INTO terminal_settings (user_id, bm_node_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT (user_id) DO UPDATE SET bm_node_id = EXCLUDED.bm_node_id`, termA, sB)
	if c := assign(termA, ""); c != http.StatusForbidden {
		t.Errorf("Terminal am Lager einer fremden Abteilung lösen: HTTP %d", c)
	}
	if c := assign(termA, sA); c != http.StatusForbidden {
		t.Errorf("Terminal am Lager einer fremden Abteilung umhängen: HTTP %d", c)
	}
}

// Punkt 4: am Terminal mit Karte ist der Empfänger immer der Karteninhaber.
func TestBMCardHolderIsRecipient(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	h := b.ctxHandler()
	store := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, true) RETURNING id::text`, "BM TL K "+e.sfx, b.boss, b.deptA)
	e.exec(`INSERT INTO bm_stores (storage_node_id) VALUES ($1::uuid)`, store)
	term := e.user("bmterk", b.role, true)
	holder := e.user("bmholder", b.role, false)
	e.grant(term, "bm.issue", "", true)
	e.warm()
	e.exec(`INSERT INTO terminal_settings (user_id, fn_bm, bm_node_id, vorgaenge_modus) VALUES ($1::uuid, true, $2::uuid, 'nur_karte') ON CONFLICT (user_id) DO UPDATE SET fn_bm = true, bm_node_id = EXCLUDED.bm_node_id, vorgaenge_modus = 'nur_karte'`, term, store)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM terminal_card_sessions WHERE terminal_user_id = $1::uuid`, term)
		_, _ = e.pool.Exec(bg, `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`, store)
		_ = testdb.ExecFrozen(bg, e.pool, `DELETE FROM bm_issues WHERE storage_node_id = $1::uuid`, store)
		_ = testdb.PurgeStock(bg, e.pool, testdb.Scope{Nodes: []string{store}})
		_, _ = e.pool.Exec(bg, `DELETE FROM spare_part_stock WHERE storage_node_id = $1::uuid`, store)
		_, _ = e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, store)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, store)
	})
	_, err := b.inv.Book(e.ctx, &inventory.BookMovementInput{PartID: b.partCons, Type: inventory.MovementIn, Qty: 5, StorageNodeID: store, Reference: "BM-Start"}, b.boss)
	e.must(err)
	post := func(withCard bool) *httptest.ResponseRecorder {
		bmOnceN++
		form := url.Values{"tab": {"ausgabe"}, "stelle": {store}, "person": {b.person}, "kst": {b.kst}, "q_" + b.partCons: {"1"}, "once": {"bmk-" + e.sfx + string(rune('a'+bmOnceN%26)) + time.Now().Format("150405.000000")}}
		req := withUser(httptest.NewRequest(http.MethodPost, "/bm/issue", strings.NewReader(form.Encode())), &users.User{ID: term, Role: users.Role(b.role), IsSystemUser: true})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		tok, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": term, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "device": "dev-1"}).SignedString([]byte("test-geheim"))
		req.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		rec := httptest.NewRecorder()
		h.BMBookWeb(inventory.BMIssue)(rec, req)
		return rec
	}
	// ohne Karte (Betriebsart „nur mit Karte“): gesperrt
	if rec := post(false); rec.Code != http.StatusForbidden {
		t.Fatalf("ohne Karte: HTTP %d", rec.Code)
	}
	e.must(h.cardSessionStart(e.ctx, term, holder))
	if rec := post(true); rec.Code != http.StatusSeeOther {
		t.Fatalf("mit Karte: HTTP %d", rec.Code)
	}
	var person, by string
	e.must(e.pool.QueryRow(e.ctx, `SELECT person_id::text, created_by::text FROM bm_issues WHERE storage_node_id = $1::uuid`, store).Scan(&person, &by))
	if person != holder || by != holder {
		t.Errorf("Empfänger %s, Buchender %s – erwartet der Karteninhaber %s (nicht %s)", person, by, holder, b.person)
	}
}

// Punkt 8: Aufheben gegen Zuordnen und Min/Max, issue_point zurück, alle Zuordnungen gelöst.
func TestBMStoreDeleteLocksAndResets(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ($1, 'lagerort', $2::uuid, $3::uuid) RETURNING id::text`, "BM TL D "+e.sfx, b.boss, b.deptA)
	term := e.user("bmterd", b.role, true)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, term, b.deptA)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`, node)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_part_levels WHERE storage_node_id = $1::uuid`, node)
		_, _ = e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, node)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id = $1::uuid`, node)
	})
	adm := e.user("bmadmd", b.role, false)
	e.grant(adm, "bm.admin", "", true)
	e.warm()
	do := func(path string, h http.HandlerFunc, f url.Values) int { return b.post(adm, path, h, f).Code }
	if c := do("/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}}); c != http.StatusSeeOther {
		t.Fatalf("anlegen: %d", c)
	}
	var point, made bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT n.issue_point, s.made_issue_point FROM storage_nodes n JOIN bm_stores s ON s.storage_node_id = n.id WHERE n.id = $1::uuid`, node).Scan(&point, &made))
	if !point || !made {
		t.Fatalf("issue_point %v, gemerkt %v", point, made)
	}
	do("/bm/levels", b.h.BMLevelsWeb, url.Values{"node": {node}, "part": {b.partCons}, "min": {"1"}, "max": {"4"}})
	do("/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {term}, "node": {node}})

	// Wettlauf: Aufheben hält die Zeile gesperrt, Min/Max und Zuordnen warten und scheitern danach sauber
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM bm_stores WHERE storage_node_id = $1::uuid FOR UPDATE`, node)
	e.must(err)
	var wg sync.WaitGroup
	var codes [2]atomic.Int32 // gelesen und geschrieben aus verschiedenen Goroutinen
	wg.Add(2)
	go func() {
		defer wg.Done()
		codes[0].Store(int32(do("/bm/levels", b.h.BMLevelsWeb, url.Values{"node": {node}, "part": {b.partCons}, "min": {"2"}, "max": {"9"}})))
	}()
	go func() {
		defer wg.Done()
		codes[1].Store(int32(do("/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {term}, "node": {node}})))
	}()
	time.Sleep(400 * time.Millisecond)
	if codes[0].Load() != 0 || codes[1].Load() != 0 {
		t.Errorf("Schreiber haben nicht gewartet: %d %d", codes[0].Load(), codes[1].Load())
	}
	_, err = tx.Exec(e.ctx, `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id = $1::uuid`, node)
	e.must(err)
	_, err = tx.Exec(e.ctx, `DELETE FROM storage_part_levels WHERE storage_node_id = $1::uuid`, node)
	e.must(err)
	_, err = tx.Exec(e.ctx, `DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, node)
	e.must(err)
	e.must(tx.Commit(e.ctx))
	wg.Wait()
	// Min/Max leitet mit Fehlermeldung zurück (303), Zuordnen zu einem aufgehobenen Lager ist verboten (403)
	if codes[0].Load() != http.StatusSeeOther || codes[1].Load() != http.StatusForbidden {
		t.Errorf("Antworten nach dem Aufheben: Min/Max %d, Zuordnen %d", codes[0].Load(), codes[1].Load())
	}
	var n int
	e.must(e.pool.QueryRow(e.ctx, `SELECT (SELECT COUNT(*) FROM storage_part_levels WHERE storage_node_id = $1::uuid) + (SELECT COUNT(*) FROM terminal_settings WHERE bm_node_id = $1::uuid)`, node).Scan(&n))
	if n != 0 {
		t.Errorf("nach dem Aufheben bleiben %d Zeilen", n)
	}

	// echtes Aufheben über den Handler: issue_point geht zurück, wenn das Terminal-Lager es gesetzt hat
	e.exec(`UPDATE storage_nodes SET issue_point = false WHERE id = $1::uuid`, node)
	do("/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}})
	do("/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {term}, "node": {node}})
	if c := do("/bm/store/delete", b.h.BMStoreDeleteWeb, url.Values{"node": {node}}); c != http.StatusSeeOther {
		t.Fatalf("aufheben: %d", c)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT (SELECT issue_point FROM storage_nodes WHERE id = $1::uuid)::int + (SELECT COUNT(*) FROM terminal_settings WHERE bm_node_id = $1::uuid)`, node).Scan(&n))
	if n != 0 {
		t.Errorf("nach dem Aufheben: issue_point oder Zuordnung bleibt (%d)", n)
	}
	// danach lassen sich weder Min/Max noch Zuordnung schreiben
	if c := do("/bm/levels", b.h.BMLevelsWeb, url.Values{"node": {node}, "part": {b.partCons}, "min": {"1"}, "max": {"4"}}); c != http.StatusSeeOther {
		t.Errorf("Min/Max nach dem Aufheben: %d", c)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM storage_part_levels WHERE storage_node_id = $1::uuid`, node).Scan(&n))
	if n != 0 {
		t.Errorf("Min/Max nach dem Aufheben geschrieben (%d)", n)
	}
	if c := do("/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {term}, "node": {node}}); c != http.StatusForbidden {
		t.Errorf("Zuordnen nach dem Aufheben: %d", c)
	}
	// war der Lagerort schon vorher Ausgabestelle, bleibt er es
	e.exec(`UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, node)
	do("/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}})
	do("/bm/store/delete", b.h.BMStoreDeleteWeb, url.Values{"node": {node}})
	var still bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT issue_point FROM storage_nodes WHERE id = $1::uuid`, node).Scan(&still))
	if !still {
		t.Error("vorhandene Ausgabestelle wurde beim Aufheben zurückgesetzt")
	}
}

// Punkt 5: ausdrückliche Einzelverbote wandern in die neuen Rechte.
func TestBMMigrationCopiesDenies(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	raw, err := os.ReadFile(filepath.Join("..", "..", "migrations", "270_bm_ausgabe.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	i := strings.Index(sql, "INSERT INTO user_permissions")
	j := strings.Index(sql[i:], "ON CONFLICT DO NOTHING;")
	if i < 0 || j < 0 {
		t.Fatal("Einzelrechte-Anweisung nicht gefunden")
	}
	stmt := sql[i : i+j+len("ON CONFLICT DO NOTHING;")]
	if strings.Contains(stmt, "WHERE up.granted") {
		t.Fatal("die Migration übernimmt nur erteilte Einzelrechte")
	}
	u := e.user("bmdeny", b.role, false)
	e.grant(u, "inventory.book", b.deptB, false) // ausdrückliches Einzelverbot
	e.exec(stmt)
	var granted *bool
	_ = e.pool.QueryRow(e.ctx, `SELECT up.granted FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
		WHERE up.user_id = $1::uuid AND p.key = 'bm.issue' AND up.department_id = $2::uuid`, u, b.deptB).Scan(&granted)
	if granted == nil || *granted {
		t.Errorf("Einzelverbot für bm.issue nicht übernommen: %v", granted)
	}
}

// Punkte 9 bis 11: Personensuche, Karte nicht in der Adresse, keine doppelten Mengenfelder.
func TestBMPersonSearchAndFields(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	h := b.ctxHandler()
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash($2)) ON CONFLICT (uid_hash) DO UPDATE SET user_id = EXCLUDED.user_id`, b.person, "BMCARD"+e.sfx)
	post := func(f url.Values) string {
		req := withUser(httptest.NewRequest(http.MethodPost, "/bm/person", strings.NewReader(f.Encode())), &users.User{ID: b.issuer, Role: users.Role(b.role)})
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "10.20.30.5:5000" // Kartennetz im Haus (checkCard prüft den Ort)
		rec := httptest.NewRecorder()
		h.BMPersonWeb(rec, req)
		return rec.Header().Get("Location")
	}
	loc := post(url.Values{"tab": {"ausgabe"}, "stelle": {b.pointA}, "karte": {"BMCARD" + e.sfx}})
	if !strings.Contains(loc, "person="+b.person) || strings.Contains(strings.ToLower(loc), "karte") || strings.Contains(loc, "BMCARD") {
		t.Errorf("Kartensuche: %s", loc)
	}
	if loc := post(url.Values{"tab": {"ausgabe"}, "karte": {"UNBEKANNT"}}); !strings.Contains(loc, "err=") || strings.Contains(loc, "UNBEKANNT") {
		t.Errorf("unbekannte Karte: %s", loc)
	}
	if loc := post(url.Values{"tab": {"ausgabe"}, "q": {"Muster"}}); !strings.Contains(loc, "q=Muster") || strings.Contains(loc, "person=") {
		t.Errorf("Namenssuche: %s", loc)
	}
	// Kiosk, Schritt 3: eine Suche ist keine Buchung – nie die Bestätigung „Gebucht“ zeigen
	if loc := post(url.Values{"tab": {"start"}, "mode": {"ausgabe"}, "step": {"3"}, "stelle": {b.pointA}, "q": {"Muster"}}); strings.Contains(loc, "step=done") || !strings.Contains(loc, "step=3") || !strings.Contains(loc, "q=Muster") {
		t.Errorf("Kiosk-Personensuche im Schritt 3: %s", loc)
	}
	// die Vorlage schickt Name und Karte per POST, ohne die bisherige Person mitzugeben
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "bm.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	tpl := string(raw)
	k := strings.Index(tpl, `name="karte"`)
	form := tpl[strings.LastIndex(tpl[:k], "<form"):k]
	if !strings.Contains(form, `method="post"`) || strings.Contains(form, `name="person"`) {
		t.Errorf("Suchformular: %s", form)
	}
	// ein Teil nur einmal im Bestandsformular
	rows := []bmStockRow{{ID: "a"}, {ID: "b"}}
	got := bmPartsNotIn([]bmStockRow{{ID: "b"}, {ID: "c"}}, rows)
	if len(got) != 1 || got[0].ID != "c" {
		t.Errorf("doppelte Teile: %v", got)
	}
}

// Runde 2, Punkte 4 bis 6: die Schreibwege warten auf die richtigen Zeilensperren (Terminal-Benutzer ohne
// Einstellungszeile, Lagerort vor dem Lesen von issue_point, Bezugsstelle mit gemeinsamer Sperre).
func TestBMLockOrderRound2(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	node := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id) VALUES ($1, 'lagerort', $2::uuid, $3::uuid) RETURNING id::text`, "BM TL R2 "+e.sfx, b.boss, b.deptA)
	src := e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, true) RETURNING id::text`, "BM Bezug R2 "+e.sfx, b.boss, b.deptA)
	term := e.user("bmterr2", b.role, true)
	e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, term, b.deptA)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `UPDATE terminal_settings SET bm_node_id = NULL WHERE bm_node_id IN ($1::uuid, $2::uuid)`, node, src)
		_, _ = e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id IN ($1::uuid, $2::uuid)`, node, src)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id IN ($1::uuid, $2::uuid)`, node, src)
	})
	adm := e.user("bmadmr2", b.role, false)
	e.grant(adm, "bm.admin", "", true)
	e.warm()
	do := func(path string, h http.HandlerFunc, f url.Values) int { return b.post(adm, path, h, f).Code }
	// waiter startet f, prüft, dass sie wartet, gibt die Sperre frei (nach release) und liefert den Statuscode
	wait := func(f func() int, release func()) int {
		var code atomic.Int32
		var done sync.WaitGroup
		done.Add(1)
		go func() { defer done.Done(); code.Store(int32(f())) }()
		time.Sleep(400 * time.Millisecond)
		if code.Load() != 0 {
			t.Errorf("wartete nicht auf die Sperre (HTTP %d)", code.Load())
		}
		release()
		done.Wait()
		return int(code.Load())
	}

	// Punkt 4: ohne terminal_settings-Zeile sperrt die Zeile des Terminal-Benutzers
	e.exec(`DELETE FROM terminal_settings WHERE user_id = $1::uuid`, term)
	e.exec(`INSERT INTO bm_stores (storage_node_id) VALUES ($1::uuid)`, src)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR UPDATE`, term)
	e.must(err)
	if c := wait(func() int { return do("/bm/terminal", b.h.BMTerminalWeb, url.Values{"user": {term}, "node": {src}}) }, func() { e.must(tx.Commit(e.ctx)) }); c != http.StatusSeeOther {
		t.Errorf("Zuordnen nach der Sperre: HTTP %d", c)
	}
	e.exec(`UPDATE terminal_settings SET bm_node_id = NULL WHERE user_id = $1::uuid`, term)
	e.exec(`DELETE FROM bm_stores WHERE storage_node_id = $1::uuid`, src)

	// Punkt 5: Anlegen sperrt den Lagerort vor dem Lesen; eine fremde Anlage mit gemerktem issue_point bleibt gemerkt
	tx, err = e.pool.Begin(e.ctx)
	e.must(err)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM storage_nodes WHERE id = $1::uuid FOR UPDATE`, node)
	e.must(err)
	if c := wait(func() int { return do("/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}}) }, func() {
		_, err := tx.Exec(e.ctx, `UPDATE storage_nodes SET issue_point = true WHERE id = $1::uuid`, node)
		e.must(err)
		_, err = tx.Exec(e.ctx, `INSERT INTO bm_stores (storage_node_id, made_issue_point) VALUES ($1::uuid, true)`, node)
		e.must(err)
		e.must(tx.Commit(e.ctx))
	}); c != http.StatusSeeOther {
		t.Errorf("Anlegen nach der Sperre: HTTP %d", c)
	}
	var made bool
	e.must(e.pool.QueryRow(e.ctx, `SELECT made_issue_point FROM bm_stores WHERE storage_node_id = $1::uuid`, node).Scan(&made))
	if !made {
		t.Error("made_issue_point wurde von true auf false gesetzt")
	}
	if c := do("/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}}); c != http.StatusSeeOther { // erneut speichern
		t.Errorf("erneut speichern: HTTP %d", c)
	}
	e.must(e.pool.QueryRow(e.ctx, `SELECT made_issue_point FROM bm_stores WHERE storage_node_id = $1::uuid`, node).Scan(&made))
	if !made {
		t.Error("erneutes Speichern verlor die Kennzeichnung")
	}

	// Punkt 6: Bezugsstelle gemeinsam gesperrt; wird sie gerade aufgehoben, scheitert das Zuordnen sauber
	tx, err = e.pool.Begin(e.ctx)
	e.must(err)
	_, err = tx.Exec(e.ctx, `SELECT 1 FROM storage_nodes WHERE id = $1::uuid FOR UPDATE`, src)
	e.must(err)
	wait(func() int { return do("/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}, "source": {src}}) }, func() {
		_, err := tx.Exec(e.ctx, `UPDATE storage_nodes SET issue_point = false WHERE id = $1::uuid`, src)
		e.must(err)
		e.must(tx.Commit(e.ctx))
	})
	var srcSet int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COUNT(*) FROM bm_stores WHERE storage_node_id = $1::uuid AND source_node_id IS NOT NULL`, node).Scan(&srcSet))
	if srcSet != 0 {
		t.Error("Bezugslager gesetzt, obwohl die Stelle gleichzeitig aufgehoben wurde")
	}
}

// Runde 3, Punkt 2: 1 Stück zu 0,15 € in drei krummen Teilen (0,009 / 0,091 / 0,900) ergibt genau 0,15 € Gutschrift.
func TestBMReturnRoundingBoundary(t *testing.T) {
	b := newBMEnv(t)
	b.e.exec(`UPDATE spare_parts SET price = 0.15 WHERE id = $1::uuid`, b.partRet)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", b.h.BMBookWeb(inventory.BMIssue), b.issueForm(b.pointA, b.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	ret := b.h.BMBookWeb(inventory.BMReturn)
	for i, q := range []string{"0,009", "0,091", "0,9"} {
		f := url.Values{"tab": {"rueckgabe"}, "stelle": {b.pointA}, "person": {b.person}, "r_" + b.partRet + "|" + b.kst + "|": {q}}
		if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, f)); er != "" {
			t.Fatalf("Rückgabe %d: %q", i+1, er)
		}
	}
	var credit float64
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(-SUM(cost), 0)::float8 FROM bm_issues WHERE kind = 'return' AND part_id = $1::uuid AND person_id = $2::uuid`, b.partRet, b.person).Scan(&credit))
	if credit != 0.15 {
		t.Errorf("Gutschrift gesamt %v, erwartet 0,15", credit)
	}
}

// Runde 3, Punkt 1: Speichern A→B und B→A gleichzeitig verklemmt sich nicht (kein 40P01).
func TestBMStoreCrossSourceNoDeadlock(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	mk := func(n string) string {
		return e.id(`INSERT INTO storage_nodes (name, type, created_by, department_id, issue_point) VALUES ($1, 'lagerort', $2::uuid, $3::uuid, true) RETURNING id::text`, n+e.sfx, b.boss, b.deptA)
	}
	a, c := mk("BM X A "), mk("BM X B ")
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM bm_stores WHERE storage_node_id IN ($1::uuid, $2::uuid)`, a, c)
		_, _ = e.pool.Exec(bg, `DELETE FROM storage_nodes WHERE id IN ($1::uuid, $2::uuid)`, a, c)
	})
	adm := e.user("bmadmx", b.role, false)
	e.grant(adm, "bm.admin", "", true)
	e.warm()
	for i := 0; i < 40; i++ {
		var wg sync.WaitGroup
		locs := make([]string, 2)
		for k, p := range [][2]string{{a, c}, {c, a}} {
			wg.Add(1)
			go func(k int, node, src string) {
				defer wg.Done()
				locs[k] = b.post(adm, "/bm/store", b.h.BMStoreWeb, url.Values{"node": {node}, "source": {src}}).Header().Get("Location")
			}(k, p[0], p[1])
		}
		wg.Wait()
		for _, l := range locs {
			if strings.Contains(l, "err=") {
				t.Fatalf("Durchlauf %d: Fehler beim gleichzeitigen Speichern: %s", i, l)
			}
		}
	}
}

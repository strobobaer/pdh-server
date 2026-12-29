//go:build integration

// Rückgabedatum bei Betriebsmitteln (0.82.413, Entwurf 2026-12-25-rueckgabedatum).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BMLoan ./internal/web/
package web

import (
	"math"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/infrastructure"
	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
	"pdh/pkg/testdb"
)

func newBMLoanEnv(t *testing.T) *bmEnv {
	b := newBMEnv(t)
	b.e.exec(`UPDATE spare_parts SET loan_days = 14 WHERE id = $1::uuid`, b.partRet)
	return b
}

func bmDay(offset int) string { return listToday().AddDate(0, 0, offset).Format("2006-01-02") }

// issueLoan gibt qty vom Rückgabeartikel aus und liefert die Ausgabe-Bewegung.
func (b *bmEnv) issueLoan(t *testing.T, qty string) string {
	t.Helper()
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", b.h.BMBookWeb(inventory.BMIssue), b.issueForm(b.pointA, b.partRet, qty))); er != "" {
		t.Fatalf("Ausgabe: %s", er)
	}
	return b.lastMove(t)
}

func (b *bmEnv) lastMove(t *testing.T) string {
	t.Helper()
	var id string
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT movement_id::text FROM bm_issues WHERE part_id = $1::uuid AND kind = 'issue' ORDER BY created_at DESC, id DESC LIMIT 1`, b.partRet).Scan(&id))
	return id
}

func (b *bmEnv) due(t *testing.T, move string) string {
	t.Helper()
	var d string
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(to_char(due_on, 'YYYY-MM-DD'), '') FROM bm_loans WHERE movement_id = $1::uuid`, move).Scan(&d))
	return d
}

func (b *bmEnv) sumCost(t *testing.T) float64 {
	t.Helper()
	var v float64
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(SUM(cost), 0)::float8 FROM bm_issues_valid WHERE part_id = $1::uuid`, b.partRet).Scan(&v))
	return v
}

func (b *bmEnv) loss(t *testing.T, uid, move, qty string, charge bool) (string, int) {
	t.Helper()
	f := url.Values{"movement": {move}, "qty": {qty}, "note": {"kaputt"}, "charge": {"0"}}
	if charge {
		f.Set("charge", "1")
	}
	rec := b.post(uid, "/bm/loan/loss", b.h.BMLoanLossWeb, f)
	if rec.Code != http.StatusSeeOther {
		return "", rec.Code
	}
	_, er := redirectMsg(t, rec)
	return er, rec.Code
}

func TestBMLoanIssueDueAndNoCost(t *testing.T) {
	b := newBMLoanEnv(t)
	move := b.issueLoan(t, "3")
	// die Vorbelegung (heute + Leihdauer) liegt ohne Nachfrage an einem Arbeitstag
	res, err := duedate.Resolve(context.Background(), b.e.pool, listToday().AddDate(0, 0, 14), []string{b.person}, listToday())
	b.e.must(err)
	if got := b.due(t, move); got != res.Day.Format("2006-01-02") {
		t.Errorf("Vorbelegung: %q, erwartet %q", got, res.Day.Format("2006-01-02"))
	}
	if c := b.sumCost(t); c != 0 {
		t.Errorf("Leihe kostet bei der Ausgabe nichts: %v", c)
	}
	if q := b.stock(b.partRet, b.pointA); q != 7 {
		t.Errorf("Bestand: %v", q)
	}
	var price float64
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT unit_price::float8 FROM stock_movements WHERE id = $1::uuid`, move).Scan(&price))
	if price != 2.5 {
		t.Errorf("Preis der Lagerbewegung (Bestandswert): %v", price)
	}
	// geändertes Datum, leeres Datum, Datum in der Vergangenheit
	issue := b.h.BMBookWeb(inventory.BMIssue)
	f := b.issueForm(b.pointA, b.partRet, "1")
	n := 3 // ein Arbeitstag: an freien Tagen (z. B. Neujahr) fragt die Ausgabe erst nach
	for ; n < 14; n++ {
		day := listToday().AddDate(0, 0, n)
		r, err := duedate.Resolve(context.Background(), b.e.pool, day, []string{b.person}, listToday())
		b.e.must(err)
		if r.Day.Equal(day) {
			break
		}
	}
	f.Set("due_"+b.partRet, bmDay(n))
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); er != "" || b.due(t, b.lastMove(t)) != bmDay(n) {
		t.Errorf("eigenes Datum: %q / %q", er, b.due(t, b.lastMove(t)))
	}
	f = b.issueForm(b.pointA, b.partRet, "1")
	f.Set("due_"+b.partRet, "")
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); er != "" || b.due(t, b.lastMove(t)) != "" {
		t.Errorf("ohne Datum: %q / %q", er, b.due(t, b.lastMove(t)))
	}
	f = b.issueForm(b.pointA, b.partRet, "1")
	f.Set("due_"+b.partRet, bmDay(-1))
	before := b.stock(b.partRet, b.pointA)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, f)); er == "" || b.stock(b.partRet, b.pointA) != before {
		t.Errorf("Datum in der Vergangenheit angenommen: %q", er)
	}
	// Hilfsmittel: Kosten bei der Ausgabe, kein Rückgabedatum
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partCons, "2"))); er != "" {
		t.Fatal(er)
	}
	var cost float64
	var loans int
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(SUM(b.cost), 0)::float8, COUNT(l.movement_id) FROM bm_issues b LEFT JOIN bm_loans l ON l.movement_id = b.movement_id WHERE b.part_id = $1::uuid`, b.partCons).Scan(&cost, &loans))
	if cost != 2 || loans != 0 {
		t.Errorf("Hilfsmittel: Kosten %v, Leihen %d", cost, loans)
	}
}

func TestBMLoanReturnLossRevoke(t *testing.T) {
	b := newBMLoanEnv(t)
	move := b.issueLoan(t, "5")
	ret := b.h.BMBookWeb(inventory.BMReturn)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, b.issueForm(b.pointA, b.partRet, "2"))); er != "" {
		t.Fatalf("Teilrückgabe: %s", er)
	}
	if b.openValid(b.person, b.partRet) != 3 || b.sumCost(t) != 0 || b.stock(b.partRet, b.pointA) != 7 {
		t.Fatalf("nach Teilrückgabe: offen %v Kosten %v Bestand %v", b.openValid(b.person, b.partRet), b.sumCost(t), b.stock(b.partRet, b.pointA))
	}
	b.e.grant(b.admin, "bm.approve", "", true)
	if er, _ := b.loss(t, b.admin, move, "4", true); er == "" {
		t.Error("mehr ausgebucht als offen")
	}
	if er, _ := b.loss(t, b.admin, move, "1", true); er != "" {
		t.Fatalf("Ausbuchen verrechnet: %s", er)
	}
	if er, _ := b.loss(t, b.admin, move, "1", false); er != "" {
		t.Fatalf("Ausbuchen ohne Verrechnung: %s", er)
	}
	if b.openValid(b.person, b.partRet) != 1 || b.sumCost(t) != 2.5 || b.stock(b.partRet, b.pointA) != 7 {
		t.Fatalf("nach Ausbuchen: offen %v Kosten %v Bestand %v", b.openValid(b.person, b.partRet), b.sumCost(t), b.stock(b.partRet, b.pointA))
	}
	lots, err := b.inv.BMOpenLoans(b.e.ctx, inventory.BMLoanFilter{Person: b.person})
	b.e.must(err)
	if len(lots) != 1 || lots[0].Open != 1 || lots[0].MovementID != move {
		t.Fatalf("offene Leihen: %+v", lots)
	}
	// Rückgabe des Rests, danach nichts mehr offen und nichts ausbuchbar
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", ret, b.issueForm(b.pointA, b.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	if er, _ := b.loss(t, b.admin, move, "1", true); er == "" {
		t.Error("ausgebucht, obwohl nichts offen ist")
	}
	// verrechnetes Ausbuchen aufheben: Menge wieder offen, Kosten weg
	var id string
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT id::text FROM bm_issues_valid WHERE part_id = $1::uuid AND kind = 'loss' AND cost > 0`, b.partRet).Scan(&id))
	rec := b.post(b.admin, "/bm/loan/revoke", b.h.BMLoanRevokeWeb, url.Values{"id": {id}, "reason": {"wiedergefunden"}})
	if _, er := redirectMsg(t, rec); er != "" {
		t.Fatalf("Aufheben: %s", er)
	}
	if b.openValid(b.person, b.partRet) != 1 || b.sumCost(t) != 0 {
		t.Errorf("nach Aufheben: offen %v Kosten %v", b.openValid(b.person, b.partRet), b.sumCost(t))
	}
}

// Storno und Berichtigung einer Ausgabe mit Ausbuchung werden abgelehnt.
func TestBMLoanStornoAndCorrectGuard(t *testing.T) {
	b := newBMLoanEnv(t)
	first := b.issueLoan(t, "2")
	second := b.issueLoan(t, "2")
	b.e.grant(b.admin, "bm.approve", "", true)
	if er, _ := b.loss(t, b.admin, second, "1", true); er != "" {
		t.Fatal(er)
	}
	if _, err := b.inv.Storno(b.e.ctx, second, "Irrtum", b.boss, inventory.StornoOpts{}); err != inventory.ErrBMHasLoss {
		t.Errorf("Storno mit Ausbuchung: %v", err)
	}
	var id string
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT id::text FROM bm_issues_valid WHERE movement_id = $1::uuid`, second).Scan(&id))
	other := b.e.user("bmoth", b.role, false)
	if err := b.inv.BMCorrect(b.e.ctx, id, inventory.BMCorrection{PersonID: other, CostCenterID: b.kst, Reason: "falsch"}, b.boss, nil); err != inventory.ErrBMHasLoss {
		t.Errorf("Berichtigung mit Ausbuchung: %v", err)
	}
	if _, err := b.inv.Storno(b.e.ctx, first, "Irrtum", b.boss, inventory.StornoOpts{}); err != nil {
		t.Errorf("Storno ohne Ausbuchung: %v", err)
	}
	if b.openValid(b.person, b.partRet) != 1 || b.sumCost(t) != 2.5 {
		t.Errorf("nach Storno: offen %v Kosten %v", b.openValid(b.person, b.partRet), b.sumCost(t))
	}
}

// Alte Ausgaben (mit Kosten, ohne Datum) behalten ihre Gutschrift; danach folgt die Leihe ohne Kosten.
func TestBMLoanOldIssuesKeepCost(t *testing.T) {
	b := newBMLoanEnv(t)
	old := b.issueLoan(t, "2")
	// so sah eine Ausgabe vor dem Update aus: Kosten bei der Ausgabe, keine Zeile in bm_loans
	b.e.exec(`DELETE FROM bm_loans WHERE movement_id = $1::uuid`, old)
	b.e.must(testdb.ExecFrozen(b.e.ctx, b.e.pool, `UPDATE bm_issues SET cost = 5.00 WHERE movement_id = $1::uuid`, old))
	b.issueLoan(t, "2")
	lots, err := b.inv.BMOpenLoans(b.e.ctx, inventory.BMLoanFilter{Person: b.person})
	b.e.must(err)
	if len(lots) != 1 || lots[0].Open != 2 || lots[0].MovementID == old {
		t.Errorf("alte Ausgabe steht nicht in der Leih-Übersicht: %+v", lots)
	}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", b.h.BMBookWeb(inventory.BMReturn), b.issueForm(b.pointA, b.partRet, "3"))); er != "" {
		t.Fatal(er)
	}
	if c := b.sumCost(t); c != 0 {
		t.Errorf("Gutschrift nur für die alte Ausgabe: Summe %v", c)
	}
	var value float64
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT value_delta::float8 FROM stock_movements WHERE part_id = $1::uuid AND type = 'in' AND reference LIKE 'Rückgabe%'`, b.partRet).Scan(&value))
	if value != 7.5 {
		t.Errorf("Bestandswert der Rückgabe: %v", value)
	}
}

// Wird das Teil auf Hilfsmittel umgestellt, bleiben offene Leihen rückgebbar und sichtbar.
func TestBMLoanPartSwitchedToAid(t *testing.T) {
	b := newBMLoanEnv(t)
	b.issueLoan(t, "2")
	b.e.exec(`UPDATE spare_parts SET returnable = false WHERE id = $1::uuid`, b.partRet)
	held, err := b.h.bmHeld(b.getReq(b.issuer, false), b.person, b.pointA, nil)
	b.e.must(err)
	if len(held) != 1 {
		t.Fatalf("hat noch: %+v", held)
	}
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", b.h.BMBookWeb(inventory.BMReturn), b.issueForm(b.pointA, b.partRet, "2"))); er != "" || b.openValid(b.person, b.partRet) != 0 {
		t.Errorf("Rückgabe nach Umstellung: %q offen %v", er, b.openValid(b.person, b.partRet))
	}
}

func TestBMLoanWhoDecides(t *testing.T) {
	b := newBMLoanEnv(t)
	move := b.issueLoan(t, "4")
	manager := b.e.user("bmmgr", b.role, false)
	station := b.e.user("bmst", b.role, false)
	stranger := b.e.user("bmstr", b.role, false)
	b.e.exec(`UPDATE departments SET manager_id = $2::uuid WHERE id = $1::uuid`, b.deptA, manager)
	b.e.exec(`UPDATE users SET department_id = $2::uuid WHERE id = $1::uuid`, b.person, b.deptA)
	rec := b.post(b.admin, "/bm/responsible", b.h.BMResponsibleWeb, url.Values{"node": {b.pointA}, "person": {station}})
	if _, er := redirectMsg(t, rec); er != "" {
		t.Fatal(er)
	}
	extend := func(uid, due string) int {
		return b.post(uid, "/bm/loan/extend", b.h.BMLoanExtendWeb, url.Values{"movement": {move}, "due": {due}, "confirm_due": {"1"}}).Code
	}
	for _, uid := range []string{stranger, b.issuer, b.person} {
		if c := extend(uid, bmDay(30)); c != http.StatusForbidden {
			t.Errorf("verlängern ohne Zuständigkeit: HTTP %d", c)
		}
		if _, c := b.loss(t, uid, move, "1", false); c != http.StatusForbidden {
			t.Errorf("ausbuchen ohne Zuständigkeit: HTTP %d", c)
		}
	}
	for i, uid := range []string{manager, station} {
		if c := extend(uid, bmDay(20+i)); c != http.StatusSeeOther || b.due(t, move) != bmDay(20+i) {
			t.Errorf("verlängern durch Verantwortliche: HTTP %d, Datum %q", c, b.due(t, move))
		}
	}
	if extend(manager, bmDay(-2)); b.due(t, move) != bmDay(21) {
		t.Errorf("Verlängern in die Vergangenheit: %q", b.due(t, move))
	}
	// die Übersicht sieht auch, wer nur verantwortlich ist (ohne ein Betriebsmittel-Recht)
	rows, err := b.h.bmLoanRows(b.getReq(manager, false), inventory.BMLoanFilter{})
	b.e.must(err)
	if len(rows) != 1 || !rows[0].CanDecide {
		t.Errorf("Übersicht der Abteilungsleitung: %+v", rows)
	}
	if rows, _ := b.h.bmLoanRows(b.getReq(stranger, false), inventory.BMLoanFilter{}); len(rows) != 0 {
		t.Errorf("Fremde sehen Leihen: %+v", rows)
	}
	if rows, _ := b.h.bmLoanRows(b.getReq(b.person, false), inventory.BMLoanFilter{}); len(rows) != 1 || rows[0].CanDecide {
		t.Errorf("eigene Leihen: %+v", rows)
	}
}

func TestBMLoanNotices(t *testing.T) {
	b := newBMLoanEnv(t)
	move := b.issueLoan(t, "1")
	station := b.e.user("bmst", b.role, false)
	b.e.exec(`UPDATE storage_nodes SET bm_responsible_id = $2::uuid WHERE id = $1::uuid`, b.pointA, station)
	ctx := context.Background()
	at := func(day int) map[string]string {
		n, err := b.h.bmLoanNotices(ctx, listToday().AddDate(0, 0, day))
		b.e.must(err)
		out := map[string]string{}
		for _, x := range n {
			if strings.Contains(x.Body, move) { // andere Tests lassen keine Leihen zurück, sicher ist sicher
				out[x.To] += x.Body
			}
		}
		return out
	}
	// das vorgeschlagene Datum liegt an einem Arbeitstag: die Meldungen zählen ab dem gespeicherten Tag
	day, err := time.ParseInLocation("2006-01-02", b.due(t, move), listToday().Location())
	b.e.must(err)
	shift := int(math.Round(day.Sub(listToday()).Hours()/24)) - 14
	base := at
	at = func(d int) map[string]string { return base(d + shift) }
	if n := at(12); len(n) != 0 {
		t.Errorf("zwei Tage vorher: %v", n)
	}
	if n := at(13); len(n) != 1 || n[b.person] == "" {
		t.Errorf("Erinnerung am Vortag: %v", n)
	}
	if n := at(13); len(n) != 0 {
		t.Errorf("Erinnerung nur einmal: %v", n)
	}
	if n := at(14); len(n) != 0 {
		t.Errorf("am Termin selbst: %v", n)
	}
	if n := at(15); n[station] == "" || n[b.person] != "" {
		t.Errorf("überfällig: %v", n)
	}
	if n := at(21); len(n) != 0 {
		t.Errorf("vor Ablauf der Woche: %v", n)
	}
	if n := at(22); n[station] == "" {
		t.Errorf("wöchentlich: %v", n)
	}
	// Verlängern: neu erinnern
	b.e.must(b.inv.BMExtend(ctx, move, listToday().AddDate(0, 0, 40), station, listToday()))
	if n := base(39); n[b.person] == "" { // von Hand verlängert: nicht verlegt
		t.Errorf("Erinnerung nach Verlängerung: %v", n)
	}
	// nach der Rückgabe keine Meldung mehr
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/return", b.h.BMBookWeb(inventory.BMReturn), b.issueForm(b.pointA, b.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	if n := at(60); len(n) != 0 {
		t.Errorf("nach Rückgabe: %v", n)
	}
	_ = time.Now
}

// openValid: offene Menge nur aus gültigen Zeilen (ohne stornierte und aufgehobene).
func (b *bmEnv) openValid(person, part string) float64 {
	var q float64
	_ = b.e.pool.QueryRow(b.e.ctx, `SELECT COALESCE(SUM(CASE kind WHEN 'issue' THEN qty ELSE -qty END), 0)::float8 FROM bm_issues_valid WHERE person_id = $1::uuid AND part_id = $2::uuid`, person, part).Scan(&q)
	return q
}

// asOld macht aus den Ausgaben des Teils solche von vor dem Rückgabedatum (0.82.413): Kosten bei der
// Ausgabe, keine Leihe. Alte Ausgaben behalten so ihre Gutschrift – das prüfen diese Tests.
func (b *bmEnv) asOld(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := testdb.ExecFrozen(ctx, b.e.pool, `UPDATE bm_issues SET cost = ROUND(qty * unit_price, 2)
		WHERE part_id = $1::uuid AND kind = 'issue' AND movement_id IN (SELECT movement_id FROM bm_loans)`, b.partRet); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.pool.Exec(ctx, `DELETE FROM bm_loans WHERE movement_id IN (SELECT movement_id FROM bm_issues WHERE part_id = $1::uuid)`, b.partRet); err != nil {
		t.Fatal(err)
	}
}

// Die Seiten mit Leihen rendern (Vorlagenfehler zeigen sich erst beim Ausführen).
func TestBMLoanPagesRender(t *testing.T) {
	b := newBMLoanEnv(t)
	move := b.issueLoan(t, "2")
	admin := b.e.user("bmseite", "admin", false)
	b.e.warm()
	h := b.ctxHandler()
	h.infra = infrastructure.NewService(infrastructure.NewRepository(b.e.pool))
	h.tmpl = loadTestTemplates(t)
	t.Chdir("../..") // die Seiten lesen ihre Vorlagen vom Wurzelordner
	get := func(hf http.HandlerFunc, target, id string) string {
		t.Helper()
		req := withUser(httptest.NewRequest(http.MethodGet, target, nil), &users.User{ID: admin, Role: "admin"})
		if id != "" {
			rc := chi.NewRouteContext()
			rc.URLParams.Add("id", id)
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
		}
		rec := httptest.NewRecorder()
		hf(rec, req)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "</html>") {
			t.Fatalf("%s: HTTP %d …%s", target, rec.Code, body[max(0, len(body)-600):])
		}
		return body
	}
	want := func(name, body string, parts ...string) {
		t.Helper()
		for _, p := range parts {
			if !strings.Contains(body, p) {
				t.Errorf("%s: %q fehlt", name, p)
			}
		}
	}
	want("geliehen", get(h.BMPage, "/bm?tab=geliehen&stelle="+b.pointA+"&lot="+move, ""), "/bm/loan/extend", "/bm/loan/loss", move, "Schürze")
	want("stellen", get(h.BMPage, "/bm?tab=stellen&teil=Sch%C3%BCrze", ""), "/bm/responsible", `name="art"`, `name="days"`)
	want("ausgabe Schritt 3", get(h.BMPage, "/bm?tab=start&mode=ausgabe&step=3&ziel=1&stelle="+b.pointA+"&person="+b.person+"&q_"+b.partRet+"=1", ""),
		`name="due_`+b.partRet+`" value="`+bmDay(14)+`"`)
	want("teil", get(h.PartDetailPage, "/inventory/"+b.partRet, b.partRet), "Geliehen", "lot="+move, `name="bm_art"`, `name="loan_days"`)
	want("person", get(h.UserDetailPage, "/users/"+b.person+"?tab=loans", b.person), `data-pane="loans"`, "lot="+move)
}

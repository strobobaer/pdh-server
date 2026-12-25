//go:build integration

// Stornierte Zeilen der Betriebsmittelausgabe: sichtbar mit „storniert“, ohne Menge und Kosten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BM ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

func (b *bmEnv) report(t *testing.T, query string) (*BMData, string) {
	t.Helper()
	req := withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=auswertung"+query, nil), &users.User{ID: b.issuer, Role: users.Role(b.role)})
	d, rec := &BMData{}, httptest.NewRecorder()
	b.h.bmReport(rec, req, d, func(what string, err error) { t.Fatal(what, err) })
	return d, rec.Body.String()
}

func TestBMStornoReport(t *testing.T) {
	b := newBMEnv(t)
	issue := b.h.BMBookWeb(inventory.BMIssue)
	for _, q := range []string{"2", "1"} {
		if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, q))); er != "" {
			t.Fatal(er)
		}
		b.asOld(t)
	}
	var move string
	b.e.must(b.e.pool.QueryRow(b.e.ctx, `SELECT movement_id::text FROM bm_issues WHERE person_id = $1::uuid AND qty = 2`, b.person).Scan(&move))
	if _, err := b.inv.Storno(context.Background(), move, "Falsch gebucht", b.boss, inventory.StornoOpts{}); err != nil {
		t.Fatal(err)
	}
	d, _ := b.report(t, "")
	voided := 0
	for _, x := range d.Report {
		if x.Void {
			voided++
		}
	}
	if len(d.Report) != 2 || voided != 1 || d.Total != "2,50" {
		t.Errorf("Auswertung: %d Zeilen, %d storniert, gesamt %s", len(d.Report), voided, d.Total)
	}
	_, csv := b.report(t, "&export=csv")
	if !strings.Contains(csv, "Ausgabe (storniert)") || strings.Contains(csv, "5,00") {
		t.Errorf("CSV: %q", csv)
	}
	held, err := b.h.bmHeld(withUser(httptest.NewRequest(http.MethodGet, "/bm", nil), &users.User{ID: b.issuer, Role: users.Role(b.role)}), b.person, b.pointA, nil)
	if err != nil || len(held) != 1 || held[0].QtyNum != 1 {
		t.Errorf("offene Menge: %+v %v", held, err)
	}
}

// Berichtigen über die Seite: nur mit inventory.correct am Lagerort, nicht mit dem Storno-Recht.
func TestBMCorrectRoute(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	other := e.user("bmneu", b.role, false)
	corr := e.user("bmcorr", b.role, false)
	e.grant(corr, "bm.issue", b.deptA, true)
	e.grant(corr, "inventory.correct", b.deptA, true)
	foreign := e.user("bmfor", b.role, false)
	e.grant(foreign, "bm.issue", b.deptA, true)
	e.grant(foreign, "inventory.correct", b.deptB, true)
	e.grant(foreign, "inventory.storno", "", true)
	e.warm()
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", b.h.BMBookWeb(inventory.BMIssue), b.issueForm(b.pointA, b.partRet, "2"))); er != "" {
		t.Fatal(er)
	}
	b.asOld(t)
	current := func() (id, person string) {
		e.must(e.pool.QueryRow(e.ctx, `SELECT id::text, person_id::text FROM bm_issues_valid WHERE part_id = $1::uuid`, b.partRet).Scan(&id, &person))
		return
	}
	id, _ := current()
	report := func(uid, query string) *BMData {
		req := withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=auswertung"+query, nil), &users.User{ID: uid, Role: users.Role(b.role)})
		d := &BMData{}
		b.h.bmReport(httptest.NewRecorder(), req, d, func(what string, err error) { t.Fatal(what, err) })
		return d
	}
	for name, uid := range map[string]string{"ohne Korrektur": b.issuer, "Recht in fremder Abteilung": foreign} {
		if d := report(uid, "&fix="+id); d.Fix != nil || len(d.Report) != 1 || d.Report[0].FixURL != "" {
			t.Errorf("%s: Berichtigen angeboten", name)
		}
	}
	if d := report(corr, "&fix="+id); d.Fix == nil || d.Fix.Kst != b.kst || d.Report[0].FixURL == "" {
		t.Fatalf("mit Recht: %+v", d.Fix)
	}
	form := func() url.Values {
		return url.Values{"id": {id}, "neu_person": {other}, "neu_kst": {b.kst}, "reason": {"Karte verwechselt"}, "stelle": {b.pointA}}
	}
	for name, uid := range map[string]string{"ohne Korrektur": b.issuer, "Recht in fremder Abteilung": foreign} {
		w := b.post(uid, "/bm/correct", b.h.BMCorrectWeb, form())
		if _, er := redirectMsg(t, w); !strings.Contains(er, "Recht zum Korrigieren") {
			t.Errorf("%s: %d %q", name, w.Code, er)
		}
	}
	if _, p := current(); p != b.person {
		t.Fatal("trotz Ablehnung berichtigt")
	}
	msg, er := redirectMsg(t, b.post(corr, "/bm/correct", b.h.BMCorrectWeb, form()))
	if er != "" || !strings.Contains(msg, "berichtigt") {
		t.Fatalf("Berichtigen: %q %q", msg, er)
	}
	if _, p := current(); p != other {
		t.Error("Person unverändert")
	}
	d := report(corr, "")
	if len(d.Report) != 1 || d.Report[0].Before == "" || d.Report[0].Why != "Karte verwechselt" || d.Total != "5,00" {
		t.Errorf("Auswertung: %+v gesamt %s", d.Report, d.Total)
	}
}

// Die jetzige Person bleibt wählbar, auch wenn die Liste voll ist.
func TestBMCorrectKeepsCurrentPersonBeyondLimit(t *testing.T) {
	b := newBMEnv(t)
	e := b.e
	corr := e.user("bmlim", b.role, false)
	e.grant(corr, "bm.issue", b.deptA, true)
	e.grant(corr, "inventory.correct", b.deptA, true)
	e.warm()
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", b.h.BMBookWeb(inventory.BMIssue), b.issueForm(b.pointA, b.partRet, "1"))); er != "" {
		t.Fatal(er)
	}
	var id string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM bm_issues_valid WHERE part_id = $1::uuid`, b.partRet).Scan(&id))
	e.exec(`INSERT INTO users (username, email, password_hash, first_name, last_name)
		SELECT 'bmfull' || $1 || g, 'bmfull' || $1 || g || '@x', 'x', 'F', '0000 ' || g FROM generate_series(1, 2000) g`, e.sfx)
	t.Cleanup(func() { e.exec(`UPDATE users SET active = false WHERE username LIKE 'bmfull' || $1 || '%'`, e.sfx) })
	req := withUser(httptest.NewRequest(http.MethodGet, "/bm?tab=auswertung&fix="+id, nil), &users.User{ID: corr, Role: users.Role(b.role)})
	d := &BMData{}
	b.h.bmReport(httptest.NewRecorder(), req, d, func(what string, err error) { t.Fatal(what, err) })
	if d.Fix == nil {
		t.Fatal("kein Formular")
	}
	for _, p := range d.Fix.Persons {
		if p.ID == b.person {
			return
		}
	}
	t.Errorf("jetzige Person fehlt unter %d Einträgen", len(d.Fix.Persons))
}

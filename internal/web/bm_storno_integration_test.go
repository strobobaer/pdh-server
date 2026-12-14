//go:build integration

// Stornierte Zeilen der Betriebsmittelausgabe: sichtbar mit „storniert“, ohne Menge und Kosten.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run BM ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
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

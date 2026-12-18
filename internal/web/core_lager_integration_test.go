//go:build integration

// Kern Lager der Inventur Paket A (Migration 282) über die Wege der Anwender: Löschen eines
// Vorgangs mit Lagerbuchungen (verworfen und archiviert statt gelöscht), Storno-Route mit Recht,
// Anhänge der Inventur.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CoreLager ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/inventory"
)

// Aufgabe und Wartungsauftrag mit Lagerbuchungen werden beim „Löschen“ verworfen und archiviert,
// die Reservierung geht zurück; ohne Buchungen wird wirklich gelöscht.
func TestCoreLagerDeleteWithBookings(t *testing.T) {
	e := newRREnv(t)
	ctx := context.Background()
	state := func(table, id string) (n int, archived bool, status string) {
		t.Helper()
		_ = e.pool.QueryRow(ctx, `SELECT count(*), COALESCE(bool_or(archived_at IS NOT NULL), false), COALESCE(max(status::text), '') FROM `+table+` WHERE id = $1::uuid`, id).Scan(&n, &archived, &status)
		return
	}

	task, _ := e.record("task")
	if e.qty() != 99 {
		t.Fatalf("Bestand nach der Reservierung %v, erwartet 99", e.qty())
	}
	w := e.send("DELETE", "/api/v1/tasks/"+task)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Aufgabe hat Lagerbuchungen – wurde verworfen und archiviert statt gelöscht.") {
		t.Errorf("Aufgabe löschen: HTTP %d %s", w.Code, w.Body.String())
	}
	if n, archived, status := state("tasks", task); n != 1 || !archived || status != "closed" {
		t.Errorf("Aufgabe: %d Zeilen, archiviert=%v, Status %q; erwartet 1, true, closed", n, archived, status)
	}
	if e.qty() != 100 {
		t.Errorf("Bestand nach dem Verwerfen %v, erwartet 100 (Reservierung zurück)", e.qty())
	}

	maint, _ := e.record("maintenance_task")
	w = e.send("POST", "/maintenance/tasks/"+maint+"/delete-web")
	if w.Code != http.StatusFound || !strings.Contains(w.Header().Get("Location"), url.QueryEscape("Auftrag hat Lagerbuchungen – wurde verworfen und archiviert statt gelöscht.")) {
		t.Errorf("Wartungsauftrag löschen: HTTP %d, Ort %q", w.Code, w.Header().Get("Location"))
	}
	if n, archived, status := state("maintenance_tasks", maint); n != 1 || !archived || status != "skipped" {
		t.Errorf("Wartungsauftrag: %d Zeilen, archiviert=%v, Status %q; erwartet 1, true, skipped", n, archived, status)
	}
	if e.qty() != 100 {
		t.Errorf("Bestand nach dem Verwerfen des Auftrags %v, erwartet 100", e.qty())
	}

	// ohne Lagerbuchungen: wirklich gelöscht
	var plain string
	e.must(e.pool.QueryRow(ctx, `INSERT INTO tasks (title, description, priority, status, created_by) VALUES ('RR leer', 'x', 'medium', 'open', $1::uuid) RETURNING id::text`, e.uid).Scan(&plain))
	if w := e.send("DELETE", "/api/v1/tasks/"+plain); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "gelöscht") {
		t.Errorf("Aufgabe ohne Buchungen löschen: HTTP %d %s", w.Code, w.Body.String())
	}
	if n, _, _ := state("tasks", plain); n != 0 {
		t.Errorf("Aufgabe ohne Buchungen steht noch da")
	}
}

// Storno über die Seite: nur mit dem Sonderrecht inventory.storno in der Abteilung des Orts
// (inventory.correct reicht nicht), Grund Pflicht, danach ist der Bestand zurück.
func TestCoreLagerStornoRoute(t *testing.T) {
	e := newRREnv(t)
	ctx := context.Background()
	e.rt.Post("/inventory/movements/{id}/storno", e.h.StockStornoWeb)
	booker := e.person("stbook", "inventory.book")
	corrector := e.person("stcorr", "inventory.book", "inventory.correct")
	foreign := e.person("stforeign", "inventory.book", "inventory.correct", "inventory.storno@"+e.dB)
	fixer := e.person("stfix", "inventory.book", "inventory.storno@"+e.dA)
	e.exec(`UPDATE storage_nodes SET department_id = $2::uuid WHERE id = $1::uuid`, e.node, e.dA)
	e.warm()

	out, err := e.h.inv.Book(ctx, &inventory.BookMovementInput{PartID: e.part, Type: inventory.MovementOut, Qty: 3, StorageNodeID: e.node, Reference: "Storno-Test"}, e.uid)
	e.must(err)
	if e.qty() != 97 {
		t.Fatalf("Bestand nach der Entnahme %v", e.qty())
	}
	post := func(uid string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		r := e.req("POST", "/inventory/movements/"+out.ID+"/storno", uid, form)
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": uid, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}).SignedString([]byte("test-secret"))
		e.must(err)
		r.AddCookie(&http.Cookie{Name: "pdh_token", Value: tok})
		w := httptest.NewRecorder()
		e.rt.ServeHTTP(w, r)
		return w
	}
	loc := func(w *httptest.ResponseRecorder) string { u, _ := url.QueryUnescape(w.Header().Get("Location")); return u }

	// ohne das Recht: Gate lehnt ab (403) oder der Handler meldet es – Bestand bleibt
	for name, uid := range map[string]string{"nur buchen": booker, "nur korrigieren": corrector, "Storno-Recht in fremder Abteilung": foreign} {
		if w := post(uid, url.Values{"reason": {"Falsch"}}); w.Code < 300 && !strings.Contains(loc(w), "err=") || e.qty() != 97 {
			t.Errorf("%s: HTTP %d, Ort %q, Bestand %v", name, w.Code, loc(w), e.qty())
		}
	}
	// ohne Grund
	if w := post(fixer, url.Values{}); !strings.Contains(loc(w), "err=") || e.qty() != 97 {
		t.Errorf("ohne Grund: HTTP %d, Ort %q, Bestand %v", w.Code, loc(w), e.qty())
	}
	w := post(fixer, url.Values{"reason": {"Falsches Teil entnommen"}})
	if w.Code != http.StatusSeeOther || !strings.Contains(loc(w), "ok=1") || e.qty() != 100 {
		t.Errorf("Storno: HTTP %d, Ort %q, Bestand %v", w.Code, loc(w), e.qty())
	}
	// ein zweites Mal: abgelehnt
	if w := post(fixer, url.Values{"reason": {"nochmal"}}); !strings.Contains(loc(w), "err=") || e.qty() != 100 {
		t.Errorf("zweites Storno: HTTP %d, Ort %q, Bestand %v", w.Code, loc(w), e.qty())
	}
}

// Anhänge, die zum Nachweis einer Inventur gehören (doc_kind stocktake_…), lassen sich nicht löschen.
func TestCoreLagerStocktakeProofKept(t *testing.T) {
	e := newRREnv(t)
	ctx := context.Background()
	var att string
	e.must(e.pool.QueryRow(ctx, `INSERT INTO attachments (ref_type, ref_id, filename, filepath, mimetype, size_bytes, created_by, doc_kind)
		VALUES ('inventory', $1::uuid, 'beleg.pdf', 'x/beleg.pdf', 'application/pdf', 1, $2::uuid, 'stocktake_protocol') RETURNING id::text`, e.part, e.uid).Scan(&att))
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM attachments WHERE id = $1::uuid`, att) })
	if err := attachments.NewService(attachments.NewRepository(e.pool)).Delete(ctx, att, e.uid); err == nil {
		t.Errorf("Nachweis der Inventur wurde gelöscht")
	}
	var n int
	e.must(e.pool.QueryRow(ctx, `SELECT count(*) FROM attachments WHERE id = $1::uuid`, att).Scan(&n))
	if n != 1 {
		t.Errorf("Nachweis weg: %d Zeilen", n)
	}
}

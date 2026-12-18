//go:build integration

// D8-Korrekturrunde: Rechte der Scheine (Lagerort, Abteilungsrecht „Formulare drucken“, stornierte Positionen).
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/modules/inventory"
)

func (b *bmEnv) formGet(uid, path string, handler http.HandlerFunc, params map[string]string) *httptest.ResponseRecorder {
	req := withUser(httptest.NewRequest(http.MethodGet, path, nil), &users.User{ID: uid, Role: users.Role(b.role)})
	rc := chi.NewRouteContext()
	for k, v := range params {
		rc.URLParams.Add(k, v)
	}
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc))
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestFormBMIssueRights(t *testing.T) {
	b := newBMEnv(t)
	issue := b.h.BMBookWeb(inventory.BMIssue)
	if _, er := redirectMsg(t, b.post(b.issuer, "/bm/issue", issue, b.issueForm(b.pointA, b.partRet, "3"))); er != "" {
		t.Fatalf("Ausgabe: %s", er)
	}
	var rid, mid string
	if err := b.e.pool.QueryRow(b.e.ctx, `SELECT id::text, movement_id::text FROM bm_issues WHERE person_id = $1::uuid AND part_id = $2::uuid`, b.person, b.partRet).Scan(&rid, &mid); err != nil {
		t.Fatal(err)
	}
	get := func(uid string) int {
		return b.formGet(uid, "/forms/ausgabeschein/bm/"+rid, b.h.FormBMIssueWeb, map[string]string{"id": rid}).Code
	}
	// ohne „Formulare drucken“: 403
	if c := get(b.issuer); c != http.StatusForbidden {
		t.Errorf("ohne forms.print: HTTP %d", c)
	}
	// mit Drucken in Abteilung A und Ausgaberecht: erlaubt (200) – oder 500 nur, wenn Vorlage/Datenbank im Test fehlt
	b.e.grant(b.issuer, "forms.print", b.deptA, true)
	b.e.warm()
	if c := get(b.issuer); c != http.StatusOK {
		t.Errorf("mit Rechten: HTTP %d", c)
	}
	// Drucken, aber kein Ausgaberecht am Lagerort: 404
	nobm := b.e.user("bmnobm", b.role, false)
	b.e.grant(nobm, "forms.print", b.deptA, true)
	// Ausgaberecht nur in Abteilung B: fremder Lagerort: 404
	issB := b.issuerB
	b.e.grant(issB, "forms.print", b.deptB, true)
	b.e.warm()
	if c := get(nobm); c != http.StatusNotFound {
		t.Errorf("ohne Ausgaberecht: HTTP %d", c)
	}
	if c := get(issB); c != http.StatusNotFound {
		t.Errorf("Lagerort fremder Abteilung: HTTP %d", c)
	}
	// Drucken nur in Abteilung B, Ausgaberecht in A: 404 (Abteilungsebene von „Formulare drucken“)
	mix := b.e.user("bmmix2", b.role, false)
	b.e.grant(mix, "bm.issue", b.deptA, true)
	b.e.grant(mix, "forms.print", b.deptB, true)
	b.e.warm()
	if c := get(mix); c != http.StatusNotFound {
		t.Errorf("Drucken nur in fremder Abteilung: HTTP %d", c)
	}
	// stornierte Position gehört nicht auf den Schein
	b.e.exec(`UPDATE bm_issues SET storno_movement_id = movement_id WHERE id = $1::uuid`, rid)
	if c := get(b.issuer); c != http.StatusNotFound {
		t.Errorf("stornierte Position: HTTP %d", c)
	}
	_ = mid
}
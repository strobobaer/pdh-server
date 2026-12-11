//go:build integration

package web

// Zeitkorrektur (0.82.164): eigene Zeiten nur im laufenden Monat, Vorgesetzte alle.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

func TestZeitkorrekturEigenerMonatUndVorgesetzte(t *testing.T) {
	z := newZeitEnv(t, true)
	t.Cleanup(func() {
		for _, u := range []string{z.anna, z.berta} {
			z.e.pool.Exec(context.Background(), `DELETE FROM attendance_events WHERE user_id = $1::uuid`, u)
		}
		z.e.pool.Exec(context.Background(), `UPDATE users SET manager_id = NULL WHERE id = $1::uuid`, z.berta)
	})
	z.e.warm()
	z.chdirRoot(t)
	c := z.pdhCookie(z.anna, "technician")
	today := time.Now().In(workLocation).Format("2006-01-02") + "T00:01"
	old := correctMonthStart().Add(-24*time.Hour).Format("2006-01-02") + "T07:00"
	add := func(who, at string) (int, string) {
		rec := z.pdhReq("POST", "/attendance/event", url.Values{"user": {who}, "kind": {"kommen"}, "at": {at}, "reason": {"Karte vergessen"}}, c)
		return rec.Code, rec.Header().Get("Location")
	}

	if code, loc := add(z.anna, old); code != http.StatusSeeOther || !strings.Contains(loc, "n=month") {
		t.Fatalf("eigene Zeit im Vormonat: %d %s", code, loc)
	}
	if code, loc := add(z.anna, today); code != http.StatusSeeOther || !strings.Contains(loc, "n=ok") {
		t.Fatalf("eigene Zeit heute: %d %s", code, loc)
	}
	if code, _ := add(z.berta, today); code != http.StatusForbidden {
		t.Fatalf("fremde Zeit ohne Vorgesetztenverhältnis: %d", code)
	}
	if rec := z.pdhReq("GET", "/attendance", nil, c); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="at-add"`) {
		t.Fatalf("Seite für eigene Zeiten: %d", rec.Code)
	}

	// eigene Zeitbuchung: Vormonat gesperrt, laufender Monat frei
	req := httptest.NewRequest("POST", "/time", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: z.anna, Role: "technician"}))
	before := correctMonthStart().Add(-time.Hour)
	if !z.h.ownTimeLocked(req, timeEntryCur{UserID: z.anna}, before) {
		t.Error("eigene Buchung aus dem Vormonat nicht gesperrt")
	}
	if z.h.ownTimeLocked(req, timeEntryCur{UserID: z.anna}, correctMonthStart()) {
		t.Error("eigene Buchung im laufenden Monat gesperrt")
	}
	if z.h.mayEditOtherTime(req, timeEntryCur{UserID: z.berta}) {
		t.Error("fremde Buchung ohne Vorgesetztenverhältnis änderbar")
	}

	// Fertigstellen-Assistent: dieselbe Grenze beim Nachtragen
	past := correctMonthStart().Add(-48*time.Hour).Format("2006-01-02") + "T07:00"
	if rec := z.completionJSONReq("/complete/ticket/"+z.ticket, `{"comment":"nachgetragen","finish":false,"minutes":60,"start":"`+past+`"}`, c); rec.Code != http.StatusForbidden {
		t.Fatalf("Assistent im Vormonat: %d %s", rec.Code, rec.Body.String())
	}

	_, err := z.e.pool.Exec(context.Background(), `UPDATE users SET manager_id = $2::uuid WHERE id = $1::uuid`, z.berta, z.anna)
	z.e.must(err)
	if !z.h.mayEditOtherTime(req, timeEntryCur{UserID: z.berta}) {
		t.Error("Vorgesetzte dürfen die Buchung nicht ändern")
	}
	if code, loc := add(z.berta, old); code != http.StatusSeeOther || !strings.Contains(loc, "n=ok") {
		t.Fatalf("Vorgesetzte im Vormonat: %d %s", code, loc)
	}
}

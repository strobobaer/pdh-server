//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'WarpDB' ./internal/web/

func TestWarpDBMigration(t *testing.T) {
	e := newATEnv(t)
	roles := func() string {
		return e.id(`SELECT COALESCE(string_agg(r.key, ',' ORDER BY r.key), '') FROM role_permissions rp JOIN roles r ON r.id = rp.role_id
			JOIN permissions p ON p.id = rp.permission_id WHERE p.key = 'system.warp'`)
	}
	if got := roles(); got != "admin" {
		t.Errorf("Recht bei %q", got)
	}
	if e.count(`SELECT count(*) FROM permissions a JOIN permissions b ON b.category = a.category WHERE a.key = 'system.warp' AND b.key = 'system.ssh'`) != 1 {
		t.Error("Kategorie")
	}
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(e.ctx, `DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'system.warp')`)
	e.must(err)
	for range 2 {
		for _, f := range []string{"650_warp_right", "651_warp_people"} {
			sql, err := os.ReadFile("../../migrations/" + f + ".up.sql")
			e.must(err)
			_, err = tx.Exec(e.ctx, string(sql))
			e.must(err)
		}
	}
	var n int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'system.warp')`).Scan(&n))
	if n != 0 {
		t.Error("erneuter Lauf vergibt Entzogenes")
	}
}

func TestWarpDBPeopleAndState(t *testing.T) {
	e, h := loadEnv(t)
	clean := func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE 'warp.%'`) }
	clean()
	t.Cleanup(clean)
	h.users = users.NewService(users.NewRepository(e.pool), "test-geheim", 1)
	h.warpShow = func(w http.ResponseWriter, d warpPageData) {
		_, _ = w.Write([]byte(d.Err + strings.Join(warpEmails(d.People), ",")))
	}
	h.osAllHook = func(*http.Request, string) bool { return true }
	admin := &users.User{ID: e.user("zwarp", "admin", false), Role: "admin", Active: true}
	a, b := e.user("zwarpa", "worker", false), e.user("zwarpb", "worker", false)
	e.exec(`UPDATE users SET email = 'Anna.'||$2::text||'@Example.org' WHERE id = $1::uuid`, a, e.sfx)
	mail := "anna." + e.sfx + "@example.org"
	e.warm()
	post := func(act string, form url.Values) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, warpPath+"/"+act, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.WarpActWeb(w, withUser(r, admin))
		return w.Code, w.Body.String()
	}
	ok := func() string {
		ps, err := h.warpPeople(e.ctx)
		e.must(err)
		return strings.Join(warpEmails(ps), ",")
	}
	if code, body := post("person", url.Values{"user": {a}}); code != http.StatusSeeOther || ok() != mail {
		t.Fatalf("zulassen: %d %q %s", code, ok(), body)
	}
	if code, _ := post("person", url.Values{"user": {b}}); code == http.StatusSeeOther { // Adresse ohne Domain
		t.Error("Konto ohne brauchbare Adresse zugelassen")
	}
	if code, _ := post("person", url.Values{"user": {"x' OR 1=1"}}); code == http.StatusSeeOther {
		t.Error("Unsinn als Person angenommen")
	}
	picks, err := h.warpPickList(e.ctx)
	e.must(err)
	for _, p := range picks {
		if p.ID == a || p.ID == b {
			t.Errorf("steht zur Wahl: %+v", p)
		}
	}
	w := httptest.NewRecorder()
	h.WarpPage(w, withUser(httptest.NewRequest("GET", warpPath, nil), admin))
	if w.Code != 200 || !strings.Contains(w.Body.String(), mail) {
		t.Errorf("Seite: %d", w.Code)
	}

	// Geänderte Adresse, gesperrtes Konto: zählt nicht mehr
	e.exec(`UPDATE users SET email = 'neu'||$2::text||'@example.org' WHERE id = $1::uuid`, a, e.sfx)
	if ok() != "" {
		t.Error("geänderte Adresse zählt")
	}
	e.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, a, mail)
	e.exec(`UPDATE users SET active = false WHERE id = $1::uuid`, a)
	if ok() != "" {
		t.Error("gesperrtes Konto zählt")
	}
	e.exec(`UPDATE users SET active = true WHERE id = $1::uuid`, a)

	// Stand speichern, lesen, Eingang
	now := time.Now()
	first := warpState{Phase: warpOpen, Host: "intern.example.org", Team: "firma", AUD: "x", RuleAt: now, Emails: []string{mail}}
	stale := first
	e.must(h.warpSave(e.ctx, &first))
	if first.Rev != 1 || h.warpSave(e.ctx, &stale) != errWarpMoved {
		t.Error("überholter Stand überschreibt den neuen")
	}
	if v := h.warpGateNow(e.ctx); !v.Open || len(v.Emails) != 1 || v.Host != "intern.example.org" {
		t.Errorf("Eingang: %+v", v)
	}
	if d, err := loadStatWarp(h, e.ctx, "", WidgetInstance{}, nil); err != nil || d.(statData).Value != "an" {
		t.Errorf("Widget: %+v %v", d, err)
	}
	if !h.inetFeatures(e.ctx, inetAgentStatus{})["warp"] {
		t.Error("Ziele fehlen auf der Freigabeliste")
	}
	if code, _ := post("entfernen", url.Values{"user": {a}}); code != http.StatusSeeOther || ok() != "" || len(h.warpGateNow(e.ctx).Emails) != 0 {
		t.Error("nach dem Entfernen noch zugelassen")
	}
	if code, _ := post("plaetze", url.Values{"seats": {"120"}}); code != http.StatusSeeOther || h.warpSeatMax(e.ctx) != 120 {
		t.Error("Plätze")
	}
	if code, _ := post("plaetze", url.Values{"seats": {"0"}}); code == http.StatusSeeOther {
		t.Error("0 Plätze angenommen")
	}
	if c, err := h.warpLoadE(e.ctx); err != nil || c.Active() {
		t.Errorf("nach der letzten Person nicht geschlossen: %+v %v", c, err)
	}
	// Ein kaputter Stand gilt nie als „aus“
	c, err := h.warpLoadE(e.ctx)
	e.must(err)
	c.Phase, c.Host, c.RuleAt = warpOpen, "intern.example.org", now
	e.must(h.warpSave(e.ctx, &c))
	_ = h.warpGateNow(e.ctx)
	e.exec(`UPDATE app_settings SET value = 'kaputt' WHERE key = 'warp.access'`)
	h.warpGateForget()
	if v := h.warpGateNow(e.ctx); v.Open || v.Host != "intern.example.org" {
		t.Errorf("Eingang bei kaputtem Stand: %+v", v)
	}
	if h.warpGuard(e.ctx, "x.example.org", "") == nil {
		t.Error("kaputter Stand gilt als frei")
	}
}

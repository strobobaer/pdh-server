//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/infrastructure"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/middleware"
)

// pendingSuggestion: unbestätigte Buchung auf ein Ticket, das die Person nicht sieht.
func pendingSuggestion(w *twEnv, uid, text string) string {
	col := w.person("zrvc")
	id := w.entry(uid, text, tdAt(2, 8, 0), tptr(tdAt(2, 9, 0)))
	w.exec(`UPDATE time_entries SET pending = true, pending_from = $2::uuid WHERE id = $1::uuid`, id, col)
	return id
}

func TestReviewPendingCardMasked(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n")
	tmpl := loadTestTemplates(t)
	w := newTWEnv(t)
	u := w.person("zrvk")
	secret := "ZRVGEHEIM" + w.sfx
	id := pendingSuggestion(w, u, secret)
	h := &Handler{db: w.pool, rbac: w.rb, tmpl: tmpl, infra: infrastructure.NewService(infrastructure.NewRepository(w.pool)),
		time: w.h.time, users: users.NewService(users.NewRepository(w.pool), "test", 1)}
	rec := httptest.NewRecorder()
	h.TimeTracking(rec, withUser(httptest.NewRequest(http.MethodGet, "/time", nil), &users.User{ID: u, Role: users.Role(w.role)}))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `id="pend-`+id+`"`) {
		t.Fatalf("Karte fehlt: %d", rec.Code)
	}
	if strings.Contains(body, secret) {
		t.Error("Karte „Zu bestätigen“ zeigt den fremden Titel")
	}
	if !strings.Contains(body, `openEditEntry('`+id+`','',`) {
		t.Error("Bearbeiten bekommt den Platzhalter statt eines leeren Textes")
	}
	if !strings.Contains(body, `window.teMasked = { "`+id+`": true`) || !strings.Contains(body, "(window.teMasked || {})[") {
		t.Error("Bearbeiten kennt maskierte Einträge nicht und setzt den Tätigkeitsnamen als Text")
	}
}

// Wer den Titel nicht sieht, kann ihn beim Bearbeiten auch nicht überschreiben.
func TestReviewMaskedEditKeepsText(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("zrve")
	secret := "ZRVBLEIBT" + w.sfx
	id := pendingSuggestion(w, u, secret)
	// im laufenden Monat, von einer auf zwei Minuten: geht ohne weiteres Recht auch am Monatsersten
	b := monthSlot(0)
	w.exec(`UPDATE time_entries SET started_at = $2, ended_at = $3, duration_min = 1 WHERE id = $1::uuid`, id, b, b.Add(time.Minute))
	form := url.Values{"description": {"Montage"}, "started_at": {local(b)}, "ended_at": {local(b.Add(2 * time.Minute))}}
	rec := w.req(u, "POST", "/time/"+id+"/edit-web", form)
	var desc string
	var minutes int
	w.must(w.pool.QueryRow(w.ctx, `SELECT description, duration_min FROM time_entries WHERE id = $1::uuid`, id).Scan(&desc, &minutes))
	if rec.Code != http.StatusOK || minutes != 2 {
		t.Fatalf("Speichern: %d, %d Minuten, %s", rec.Code, minutes, rec.Body.String())
	}
	if desc != secret {
		t.Errorf("Text überschrieben: %q", desc)
	}
}

// Mit nur einer Verbindung darf die Sichtprüfung nicht innerhalb der offenen Zeilen laufen.
func TestReviewTimeDayOneConnection(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("zrvd")
	secret := "ZRVTAG" + w.sfx
	pendingSuggestion(w, u, secret)
	cfg := w.pool.Config()
	cfg.MaxConns = 1
	one, err := pgxpool.NewWithConfig(w.ctx, cfg)
	w.must(err)
	t.Cleanup(one.Close)
	rb := rbac.NewService(rbac.NewRepository(one))
	w.must(rb.Warm(w.ctx))
	h := &Handler{db: one, rbac: rb, time: timetracking.NewService(timetracking.NewRepository(one))}
	ctx, cancel := context.WithTimeout(w.ctx, 8*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/time/day?d="+tdAt(2, 0, 0).Format("2006-01-02"), nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.TimeDayWeb(rec, withUser(req, &users.User{ID: u, Role: users.Role(w.role)}))
	var got timeDayResp
	if rec.Code != http.StatusOK || ctx.Err() != nil {
		t.Fatalf("/time/day blockiert: %d %v %s", rec.Code, ctx.Err(), rec.Body.String())
	}
	w.must(json.Unmarshal(rec.Body.Bytes(), &got))
	if len(got.Entries) != 1 || strings.Contains(rec.Body.String(), secret) {
		t.Errorf("Tag: %s", rec.Body.String())
	}
}

func TestReviewAPITimeListMasksSuggestions(t *testing.T) {
	w := newTWEnv(t)
	u := w.person("zrva")
	secret, own := "ZRVAPI"+w.sfx, "ZRVEIGEN"+w.sfx
	pendingSuggestion(w, u, secret)
	w.entry(u, own, tdAt(2, 10, 0), tptr(tdAt(2, 11, 0)))
	w.h.users = users.NewService(users.NewRepository(w.pool), "test", 1)
	api := timetracking.NewHandler(w.h.time)
	w.h.GuardAPI(&users.Handler{}, &infrastructure.Handler{}, api, &attachments.Handler{})
	t.Cleanup(func() { middleware.SetAccountCheck(nil) })
	ctx := context.WithValue(context.WithValue(w.ctx, middleware.UserIDKey, u), middleware.RoleKey, w.role)
	rec := httptest.NewRecorder()
	api.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/time?from=2000-01-01&to=2100-01-01", nil).WithContext(ctx))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, own) {
		t.Fatalf("Liste: %d %s", rec.Code, body)
	}
	if strings.Contains(body, secret) {
		t.Error("die Schnittstelle zeigt den Titel des Vorschlags")
	}
}

func TestReviewCategoryCountsDroppedOnError(t *testing.T) {
	e := newViewScopeEnv(t)
	role := e.role("zrvkat", e.depA, "faults.view")
	uid := e.user("zrvkat", role)
	r := withScopeCache(e.request(uid, role, http.MethodGet, "/x"))
	e.h.requestScope(r) // die Sicht steht, nur die Zählabfragen scheitern
	ctx, cancel := context.WithCancel(r.Context())
	cancel()
	if _, ok := e.h.hiddenCategoryCounts(r.WithContext(ctx), "fault"); ok {
		t.Error("Fehler beim Zählen: die Rohzahlen würden gezeigt")
	}
}

func TestReviewPlantDownFollowsSight(t *testing.T) {
	e := newViewScopeEnv(t)
	role := e.role("zrvstop", e.depA, "downtime.view")
	uid := e.user("zrvstop", role)
	for _, plant := range []string{e.infraA, e.infraB} {
		id := e.one(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin)
			VALUES ($1::uuid, 'ZRV '||$2::text, now() - interval '1 hour', 'sync') RETURNING id::text`, plant, e.sfx)
		t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM downtimes WHERE id = $1::uuid`, id) })
	}
	r := e.request(uid, role, http.MethodGet, "/x")
	got, err := e.h.plantDown(e.ctx, []string{e.infraA, e.infraB}, e.h.requestScope(r))
	if err != nil || len(got) != 1 || got[0] != e.infraA {
		t.Errorf("Stillstand: %v %v, erwartet nur %s", got, err, e.infraA)
	}
}

func TestReviewClassicDowntimeForParticipant(t *testing.T) {
	e := newKVPEnv(t)
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	u := e.person("zrvbet", e.roleNone)
	other := e.id(`INSERT INTO infrastructure (name, type) VALUES ($1, 'plant') RETURNING id::text`, "ZRV Fremd "+e.sfx)
	e.exec(`UPDATE infrastructure SET responsible_to = $2::uuid WHERE id = $1::uuid`, e.infraA, u.ID)
	t.Cleanup(func() {
		e.exec(`DELETE FROM downtimes WHERE infrastructure_id = ANY($1::uuid[])`, []string{e.infraA, other})
		e.exec(`UPDATE infrastructure SET responsible_to = NULL WHERE responsible_to = $1::uuid`, u.ID)
		e.exec(`DELETE FROM infrastructure WHERE id = $1::uuid`, other)
	})
	for plant, note := range map[string]string{e.infraA: "ZRVMEIN" + e.sfx, other: "ZRVFREMD" + e.sfx} {
		e.exec(`INSERT INTO downtimes (infrastructure_id, reason_name, started_at, origin, note)
			VALUES ($1::uuid, $2, now() - interval '1 hour', 'sync', $2)`, plant, note)
	}
	rec := e.do(e.h.DowntimePage, "GET", "/downtime", u, nil, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "ZRVMEIN"+e.sfx) {
		t.Errorf("klassisch: der eigene Stillstand fehlt (%d)", rec.Code)
	}
	if strings.Contains(body, "ZRVFREMD"+e.sfx) {
		t.Error("klassisch: fremder Stillstand sichtbar")
	}
}

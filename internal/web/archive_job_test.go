package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/archive"
	"pdh/internal/core/users"
	"pdh/pkg/appsettings"
)

func archiveForm(h http.HandlerFunc, pattern, path string, form url.Values) *httptest.ResponseRecorder {
	rt := chi.NewRouter()
	rt.Post(pattern, h)
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// angemeldete Person (Core-Einstellungen nie für Gäste, coreMay)
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "a1", Role: users.RoleAdmin}))
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, req)
	return w
}

func memSetting(h *Handler, key string) string {
	h.memSettings.mu.Lock()
	defer h.memSettings.mu.Unlock()
	return h.memSettings.m[key]
}

func TestWorkSettingsArchiveDays(t *testing.T) {
	allowed := true
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return allowed }}
	for _, c := range []struct{ kind, key string }{
		{"ticket", appsettings.KeyArchiveDaysTicket},
		{"fault", appsettings.KeyArchiveDaysFault},
		{"task", appsettings.KeyArchiveDaysTask},
	} {
		post := func(v string) *httptest.ResponseRecorder {
			return archiveForm(h.WorkSettingsWeb, "/work/{kind}/settings", "/work/"+c.kind+"/settings",
				url.Values{"due_days": {"7"}, "archive_days": {v}})
		}
		for _, bad := range []string{"-1", "3651", "abc", "", "1.5"} {
			w := post(bad)
			if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), url.QueryEscape("0 bis 3650")) {
				t.Errorf("%s %q: %d %s", c.kind, bad, w.Code, w.Header().Get("Location"))
			}
			if memSetting(h, c.key) != "" {
				t.Errorf("%s %q: trotz Fehler gespeichert", c.kind, bad)
			}
		}
		for _, ok := range []string{"0", "10", "3650"} {
			if w := post(ok); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), url.QueryEscape("0 bis 3650")) {
				t.Errorf("%s %q: %d %s", c.kind, ok, w.Code, w.Header().Get("Location"))
			}
			if got := memSetting(h, c.key); got != ok {
				t.Errorf("%s: gespeichert %q, erwartet %q", c.kind, got, ok)
			}
		}
		if got := h.archiveDays(context.Background(), c.kind); got != 3650 {
			t.Errorf("%s: archiveDays = %d", c.kind, got)
		}
	}
	allowed = false
	if w := archiveForm(h.WorkSettingsWeb, "/work/{kind}/settings", "/work/ticket/settings",
		url.Values{"due_days": {"7"}, "archive_days": {"5"}}); w.Code != http.StatusForbidden {
		t.Errorf("ohne Recht: %d", w.Code)
	}
}

func TestArchiveDaysDefaultAndClamp(t *testing.T) {
	h := &Handler{}
	ctx := context.Background()
	if got := h.archiveDays(ctx, "ticket"); got != 10 {
		t.Errorf("Vorgabe: %d", got)
	}
	_ = h.setUpdateSetting(ctx, appsettings.KeyArchiveDaysTicket, "99999")
	if got := h.archiveDays(ctx, "ticket"); got != appsettings.MaxArchiveDays {
		t.Errorf("Begrenzung oben: %d", got)
	}
	_ = h.setUpdateSetting(ctx, appsettings.KeyArchiveDaysTicket, "-4")
	if got := h.archiveDays(ctx, "ticket"); got != 0 {
		t.Errorf("Begrenzung unten: %d", got)
	}
}

func TestDowntimeSettingsArchiveDays(t *testing.T) {
	var asked []string
	allowed := true
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { asked = append(asked, p); return allowed }}
	post := func(v string) *httptest.ResponseRecorder {
		return archiveForm(h.DowntimeSettingsWeb, "/core/settings/downtime-web", "/core/settings/downtime-web", url.Values{"archive_days": {v}})
	}
	if w := post("3651"); !strings.Contains(w.Header().Get("Location"), url.QueryEscape("0 bis 3650")) || memSetting(h, appsettings.KeyArchiveDaysDowntime) != "" {
		t.Errorf("3651: %s", w.Header().Get("Location"))
	}
	if w := post("30"); w.Code != http.StatusSeeOther || memSetting(h, appsettings.KeyArchiveDaysDowntime) != "30" {
		t.Errorf("30: %d %q", w.Code, memSetting(h, appsettings.KeyArchiveDaysDowntime))
	}
	if len(asked) == 0 || asked[0] != permDowntimeEdit {
		t.Errorf("geprüftes Recht: %v", asked)
	}
	allowed = false
	if w := post("5"); w.Code != http.StatusForbidden || memSetting(h, appsettings.KeyArchiveDaysDowntime) != "30" {
		t.Errorf("ohne Recht: %d", w.Code)
	}
	// Rechte-Schranke kennt die Route
	g, _, _, _, ok := matchGate("POST", "/core/settings/downtime-web")
	if !ok || g.perm != permDowntimeEdit {
		t.Errorf("Gate-Regel: %+v ok=%v", g, ok)
	}
}

func TestSetupSettingsArchiveDays(t *testing.T) {
	f := newSetupFx(t)
	key := appsettings.KeyArchiveDaysSetup
	var old string
	hadOld := f.pool.QueryRow(f.ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&old) == nil
	oldMax, oldGrace := f.store.GlobalMax(f.ctx), f.store.Grace(f.ctx)
	t.Cleanup(func() {
		_ = f.store.SetGlobal(f.ctx, oldMax, oldGrace)
		if hadOld {
			f.pool.Exec(f.ctx, `UPDATE app_settings SET value=$2 WHERE key=$1`, key, old)
		} else {
			f.pool.Exec(f.ctx, `DELETE FROM app_settings WHERE key=$1`, key)
		}
	})
	f.pool.Exec(f.ctx, `DELETE FROM app_settings WHERE key=$1`, key)
	base := func(v string) url.Values {
		return url.Values{"max_minutes": {"95"}, "grace_minutes": {"5"}, "archive_days": {v}}
	}
	loc := setupLocation(t, setupDo(f.h.SetupSettingsWeb, "POST", "/core/settings/setup-web", "", f.user(), base("3651")))
	if !strings.Contains(loc, "0 bis 3650") || f.h.archiveDays(f.ctx, "setup") != 10 {
		t.Errorf("3651: %s", loc)
	}
	loc = setupLocation(t, setupDo(f.h.SetupSettingsWeb, "POST", "/core/settings/setup-web", "", f.user(), base("0")))
	if !strings.Contains(loc, "gespeichert") {
		t.Errorf("0: %s", loc)
	}
	var got string
	f.must(f.pool.QueryRow(f.ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&got))
	if got != "0" || f.h.archiveDays(f.ctx, "setup") != 0 {
		t.Errorf("gespeichert %q", got)
	}
	// ohne Feld bleibt der Wert unverändert (alte Formulare)
	setupLocation(t, setupDo(f.h.SetupSettingsWeb, "POST", "/core/settings/setup-web", "", f.user(),
		url.Values{"max_minutes": {"95"}, "grace_minutes": {"5"}}))
	if f.h.archiveDays(f.ctx, "setup") != 0 {
		t.Errorf("Wert ohne Feld verändert")
	}
}

// ── Tageslauf ────────────────────────────────────────────────────────────

// archiveFx legt je Art einen seit 4000 Tagen erledigten Eintrag an (älter als jede
// erlaubte Frist) und stellt alle Archiv-Tage auf 3650 – so trifft der Lauf in der
// gemeinsamen Labor-Datenbank nur diese Zeilen.
func archiveFx(t *testing.T) (*setupFx, map[string]string) {
	t.Helper()
	f := newSetupFx(t)
	ctx := f.ctx
	saved := map[string]*string{}
	for _, key := range appsettings.ArchiveDaysKeys {
		var v string
		if f.pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&v) == nil {
			saved[key] = &v
		} else {
			saved[key] = nil
		}
		f.must(f.h.setUpdateSetting(ctx, key, "3650"))
	}
	closed := time.Now().AddDate(0, 0, -4000)
	start := closed.Add(-time.Hour)
	sys := pdhSystemUserID
	infra := f.infra("ARCH")
	ids := map[string]string{}
	ins := func(kind, q string, args ...any) {
		var id string
		f.must(f.pool.QueryRow(ctx, q, args...).Scan(&id))
		ids[kind] = id
	}
	ins("ticket", `INSERT INTO tickets (title, status, infrastructure_id, created_by, created_at, resolved_at, updated_at)
		VALUES ('Archiv', 'resolved', $1::uuid, $2::uuid, $3, $4, $4) RETURNING id::text`, infra, sys, start, closed)
	ins("fault", `INSERT INTO faults (title, description, severity, status, infrastructure_id, created_by, created_at, detected_at, resolved_at, updated_at)
		VALUES ('Archiv', 'x', 'medium', 'closed', $1::uuid, $2::uuid, $3, $3, $4, $4) RETURNING id::text`, infra, sys, start, closed)
	ins("task", `INSERT INTO tasks (title, status, infrastructure_id, created_by, created_at, resolved_at, updated_at)
		VALUES ('Archiv', 'resolved', $1::uuid, $2::uuid, $3, $4, $4) RETURNING id::text`, infra, sys, start, closed)
	ins("maintenance_task", `INSERT INTO maintenance_tasks (title, type, infrastructure_id, priority, status, due_date, completed_at, created_by, updated_at)
		VALUES ('Archiv', 'preventive', $1::uuid, 'medium', 'done', $3, $3, $2::uuid, $3) RETURNING id::text`, infra, sys, closed)
	ins("setup", `INSERT INTO setup_times (infrastructure_id, started_at, ended_at, reason_id, origin, status, max_minutes, grace_minutes, created_by, updated_at)
		VALUES ($1::uuid, $3, $4, (SELECT id FROM setup_reasons ORDER BY sort LIMIT 1), 'manual', 'done', 120, 15, $2::uuid, $4) RETURNING id::text`, infra, sys, start, closed)
	ins("downtime", `INSERT INTO downtimes (infrastructure_id, started_at, ended_at, origin, created_by)
		VALUES ($1::uuid, $3, $4, 'manual', $2::uuid) RETURNING id::text`, infra, sys, start, closed)
	for kind, id := range ids { // auch im PDH zu diesem Zeitpunkt erledigt (Auslöser: sonst jetzt)
		_, err := f.pool.Exec(f.ctx, `UPDATE `+archive.Kinds[kind].Table+` SET closed_seen_at = $2 WHERE id = $1::uuid`, id, closed)
		f.must(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		for kind, id := range ids {
			f.pool.Exec(c, `DELETE FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid`, archive.Kinds[kind].HistoryRef, id)
			f.pool.Exec(c, `DELETE FROM `+archive.Kinds[kind].Table+` WHERE id = $1::uuid`, id)
		}
		for key, v := range saved {
			if v == nil {
				f.pool.Exec(c, `DELETE FROM app_settings WHERE key=$1`, key)
			} else {
				f.pool.Exec(c, `UPDATE app_settings SET value=$2 WHERE key=$1`, key, *v)
			}
		}
	})
	return f, ids
}

func archivedKinds(t *testing.T, f *setupFx, ids map[string]string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for kind, id := range ids {
		var at *time.Time
		f.must(f.pool.QueryRow(f.ctx, `SELECT archived_at FROM `+archive.Kinds[kind].Table+` WHERE id = $1::uuid`, id).Scan(&at))
		out[kind] = at != nil
	}
	return out
}

func TestArchiveRunAllKinds(t *testing.T) {
	f, ids := archiveFx(t)
	res, err := f.h.archiveRun(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for kind, archived := range archivedKinds(t, f, ids) {
		if !archived {
			t.Errorf("%s: nicht archiviert", kind)
		}
		if res[kind] < 1 {
			t.Errorf("%s: Ergebnis %d", kind, res[kind])
		}
	}
	// zweiter Lauf: alles schon archiviert
	res, err = f.h.archiveRun(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for kind, n := range res {
		if n != 0 {
			t.Errorf("zweiter Lauf %s: %d", kind, n)
		}
	}
}

func TestArchiveRunZeroNever(t *testing.T) {
	f, ids := archiveFx(t)
	f.must(f.h.setUpdateSetting(f.ctx, appsettings.KeyArchiveDaysFault, "0"))
	if _, err := f.h.archiveRun(f.ctx); err != nil {
		t.Fatal(err)
	}
	got := archivedKinds(t, f, ids)
	if got["fault"] {
		t.Error("fault trotz 0 = nie archiviert")
	}
	if !got["ticket"] || !got["downtime"] {
		t.Errorf("übrige Arten: %v", got)
	}
}

func TestArchiveRunSkipsInMaintenance(t *testing.T) {
	f, ids := archiveFx(t)
	f.h.mlock.mu.Lock()
	f.h.mlock.locked = true
	f.h.mlock.mu.Unlock()
	if ran, _ := f.h.archiveTick(); ran {
		t.Error("archiveTick lief trotz Wartungssperre")
	}
	for kind, archived := range archivedKinds(t, f, ids) {
		if archived {
			t.Errorf("%s: in der Wartungssperre archiviert", kind)
		}
	}
	f.h.mlock.mu.Lock()
	f.h.mlock.locked = false
	f.h.mlock.mu.Unlock()
	if ran, err := f.h.archiveTick(); !ran || err != nil {
		t.Errorf("archiveTick lief nach der Sperre nicht: %v %v", ran, err)
	}
	for kind, archived := range archivedKinds(t, f, ids) {
		if !archived {
			t.Errorf("%s: nach der Sperre nicht archiviert", kind)
		}
	}
}

// A5 (c1.1): Der Tageslauf läuft nachts um 02:30 Ortszeit – der erste Lauf zur nächsten
// 02:30, nicht kurz nach dem Start; nach einem Fehler erneut nach 15 Minuten.
func TestNextArchiveRun(t *testing.T) {
	loc := time.FixedZone("Ort", 3600)
	cases := []struct{ now, want time.Time }{
		{time.Date(2026, 12, 2, 14, 0, 0, 0, loc), time.Date(2026, 12, 3, 2, 30, 0, 0, loc)},
		{time.Date(2026, 12, 2, 1, 0, 0, 0, loc), time.Date(2026, 12, 2, 2, 30, 0, 0, loc)},
		{time.Date(2026, 12, 2, 2, 30, 0, 0, loc), time.Date(2026, 12, 3, 2, 30, 0, 0, loc)},
		{time.Date(2026, 12, 31, 23, 59, 0, 0, loc), time.Date(2027, 1, 1, 2, 30, 0, 0, loc)},
	}
	for _, c := range cases {
		if got := nextArchiveRun(c.now); !got.Equal(c.want) {
			t.Errorf("nach %v: %v, erwartet %v", c.now, got, c.want)
		}
	}
	if archiveRetryAfter != 15*time.Minute {
		t.Errorf("Wiederholung nach Fehler: %v", archiveRetryAfter)
	}
}

// A6: Ein Lesefehler der Tage ist kein fehlender Schlüssel – die Art wird im Lauf
// ausgelassen, nie mit der Vorgabe 10 archiviert.
func TestArchiveDaysReadError(t *testing.T) {
	f := newSetupFx(t)
	if n, err := f.h.archiveDaysSetting(f.ctx, "ticket"); err != nil || n < 0 {
		t.Fatalf("Lesen: %d %v", n, err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if n, err := f.h.archiveDaysSetting(ctx, "ticket"); err == nil {
		t.Fatalf("Lesefehler als %d Tage gemeldet", n)
	}
	res, err := f.h.archiveRun(ctx)
	if err == nil || len(res) != 0 {
		t.Errorf("Lauf mit Lesefehler: %v %v", res, err)
	}
	// ohne Datenbank (Tests): fehlender Schlüssel = Vorgabe
	h := &Handler{}
	if n, err := h.archiveDaysSetting(context.Background(), "ticket"); err != nil || n != appsettings.DefaultArchiveDays {
		t.Errorf("Vorgabe: %d %v", n, err)
	}
}

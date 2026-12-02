//go:build integration

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/pkg/appsettings"
)

func TestMaintRulesArchiveDays(t *testing.T) {
	f := newJPWeb(t)
	ctx := context.Background()
	key := appsettings.KeyArchiveDaysMaintenance
	var old string
	hadOld := f.pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&old) == nil
	reset := func() {
		if hadOld {
			f.pool.Exec(context.Background(), `UPDATE app_settings SET value = $2 WHERE key = $1`, key, old)
		} else {
			f.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, key)
		}
	}
	t.Cleanup(reset)
	f.pool.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, key)
	roleA := f.role("vf_ra2", map[string]string{"maintenance.admin": f.deptA})
	rA := f.req(f.user("vf_ra2", roleA), roleA)
	if w := f.post(rA, f.h.MaintenanceRulesWeb, "/maintenance/rules", url.Values{"archive_days": {"5"}}, nil); w.Code != http.StatusForbidden {
		t.Errorf("nur in Abteilung A: %d, erwartet 403", w.Code)
	}
	roleAll := f.role("vf_rall2", map[string]string{"maintenance.admin": ""})
	rAll := f.req(f.user("vf_rall2", roleAll), roleAll)
	if w := f.post(rAll, f.h.MaintenanceRulesWeb, "/maintenance/rules", url.Values{"archive_days": {"3651"}}, nil); w.Code != http.StatusSeeOther ||
		!strings.Contains(w.Header().Get("Location"), url.QueryEscape("0 bis 3650")) {
		t.Errorf("3651: %d %s", w.Code, w.Header().Get("Location"))
	}
	if got := f.h.archiveDays(ctx, "maintenance_task"); got != 10 {
		t.Errorf("Vorgabe nach Fehler: %d", got)
	}
	if w := f.post(rAll, f.h.MaintenanceRulesWeb, "/maintenance/rules", url.Values{"archive_days": {"0"}}, nil); w.Code != http.StatusSeeOther ||
		!strings.Contains(w.Header().Get("Location"), "tab=rules") {
		t.Errorf("0: %d %s", w.Code, w.Header().Get("Location"))
	}
	if got := f.h.archiveDays(ctx, "maintenance_task"); got != 0 {
		t.Errorf("gespeichert: %d", got)
	}
}

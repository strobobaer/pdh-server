//go:build integration

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// R4: Die Speichern-Route im echten Router (Routes hinter der Rechte-Sperre): Recht nur in einer Abteilung,
// fremde Seite, Spiegel- und Wartungssperre; und die Rücknahme, wenn ein späterer Wert nicht geschrieben werden kann.
func TestTerminalTailnetRealRouter(t *testing.T) {
	e := newSREnv(t)
	appSettingsKeep(e)
	srv := coreServer(e)
	e.h.mirrorPeerFetch = func(context.Context) (haStatus, error) {
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: "aktiv"}, Peers: []haNode{{ID: "pdh-zwei", Kind: "node", Role: "passiv"}}}, nil
	}
	inDept := e.user("tnd", coreRole(e, "tndept", permManageUsers+"@"+e.dA), false)
	everywhere := e.user("tna", coreRole(e, "tnall", permManageUsers), false)
	e.warm()
	e.inRepoRoot()
	const path = "/core/settings/terminal/tailnet"
	keyA, keyZ := keyTerminalTailnetPrefix+"pdh-a", keyTerminalTailnetPrefix+"pdh-zwei"
	val := func(k string) string {
		var v string
		_ = e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, k).Scan(&v)
		return v
	}
	form := url.Values{"tailnet.pdh-a": {"https://a.t-1.ts.net"}, "tailnet.pdh-zwei": {"https://zwei.t-1.ts.net"}}

	if w := coreSend(e, srv, "POST", path, inDept, form); w.Code != http.StatusForbidden || val(keyA) != "" {
		t.Errorf("Recht nur in einer Abteilung: %d, gespeichert %q", w.Code, val(keyA))
	}
	for _, sfs := range []string{"cross-site", "same-site"} { // R8: auch die Nachbar-Subdomain
		cross := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", sfs)
			srv.ServeHTTP(w, r)
		})
		if w := coreSend(e, cross, "POST", path, everywhere, form); w.Code != http.StatusForbidden || val(keyA) != "" {
			t.Errorf("Sec-Fetch-Site %s: %d, gespeichert %q", sfs, w.Code, val(keyA))
		}
	}
	if w := coreSend(e, srv, "POST", path, everywhere, form); w.Code != http.StatusSeeOther || val(keyA) != "https://a.t-1.ts.net" || val(keyZ) != "https://zwei.t-1.ts.net" {
		t.Fatalf("Speichern mit Recht überall: %d, A %q, Z %q", w.Code, val(keyA), val(keyZ))
	}

	// Rücknahme: Ein Auslöser lehnt das Schreiben des zweiten Werts ab, der erste darf nicht stehen bleiben.
	dropFail := func() {
		_, _ = e.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS pdh_test_tailnet_fail ON app_settings`)
		_, _ = e.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS pdh_test_tailnet_fail()`)
	}
	dropFail() // Reste eines abgebrochenen Laufs
	t.Cleanup(dropFail)
	e.exec(`CREATE OR REPLACE FUNCTION pdh_test_tailnet_fail() RETURNS trigger AS $f$ BEGIN
		IF NEW.key = 'terminal.tailnet_url.pdh-zwei' THEN RAISE EXCEPTION 'abgelehnt'; END IF; RETURN NEW; END $f$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER pdh_test_tailnet_fail BEFORE INSERT OR UPDATE ON app_settings FOR EACH ROW EXECUTE FUNCTION pdh_test_tailnet_fail()`)
	w := coreSend(e, srv, "POST", path, everywhere, url.Values{"tailnet.pdh-a": {"https://neu.t-1.ts.net"}, "tailnet.pdh-zwei": {"https://zwei2.t-1.ts.net"}})
	if loc, _ := url.QueryUnescape(w.Header().Get("Location")); !strings.Contains(loc, "nicht gespeichert") || val(keyA) != "https://a.t-1.ts.net" || val(keyZ) != "https://zwei.t-1.ts.net" {
		t.Errorf("Rücknahme: %q, A %q, Z %q", loc, val(keyA), val(keyZ))
	}

	// Spiegel: dieselbe Route im Spiegelbetrieb ist gesperrt
	e.h.SetMirror(MirrorInfo{On: true})
	if w := coreSend(e, e.h.MirrorMiddleware(srv), "POST", path, everywhere, url.Values{"tailnet.pdh-a": {"https://spiegel.t-1.ts.net"}}); w.Code != http.StatusConflict || val(keyA) != "https://a.t-1.ts.net" {
		t.Errorf("Spiegel: %d, A %q", w.Code, val(keyA))
	}
	e.h.SetMirror(MirrorInfo{})

	// Wartung: gesperrt, nichts gespeichert
	hw, _ := maintTestHandler(t, lockedView())
	w = coreSend(e, hw.MaintLockMiddleware(srv), "POST", path, everywhere, url.Values{"tailnet.pdh-a": {"https://wartung.t-1.ts.net"}})
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "Wartung") || val(keyA) != "https://a.t-1.ts.net" {
		t.Errorf("Wartung: %d, Retry-After %q, A %q", w.Code, w.Header().Get("Retry-After"), val(keyA))
	}
}

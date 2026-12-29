//go:build integration

package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'VaultDB' ./internal/web/

func TestVaultDBMigration(t *testing.T) {
	e := newATEnv(t)
	has := func(role, perm string) bool {
		return e.count(`SELECT count(*) FROM role_permissions rp JOIN roles r ON r.id = rp.role_id JOIN permissions p ON p.id = rp.permission_id
			WHERE r.key = '`+role+`' AND p.key = '`+perm+`'`) > 0
	}
	for perm, want := range map[string]bool{"vault.use": false, "vault.view": true, "vault.manage": true, "vault.admin": true} {
		if n := e.count(`SELECT count(*) FROM permissions WHERE category = 'Dienste' AND key = '` + perm + `'`); n != 1 {
			t.Fatalf("%s: %d", perm, n)
		}
		if has("admin", perm) != want {
			t.Errorf("Rolle admin, %s: erwartet %v", perm, want)
		}
		for _, r := range []string{"manager", "technician", "worker", "viewer"} {
			if has(r, perm) {
				t.Errorf("%s hat %s", r, perm)
			}
		}
	}
	// Ein zweiter Lauf gibt Entzogenes nicht zurück
	sql, err := os.ReadFile("../../migrations/585_vault_rights.up.sql")
	e.must(err)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(context.Background())
	_, err = tx.Exec(e.ctx, `DELETE FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'vault.manage')`)
	e.must(err)
	for range 2 {
		_, err = tx.Exec(e.ctx, string(sql))
		e.must(err)
	}
	var n int
	e.must(tx.QueryRow(e.ctx, `SELECT count(*) FROM role_permissions WHERE permission_id = (SELECT id FROM permissions WHERE key = 'vault.manage')`).Scan(&n))
	if n != 0 {
		t.Error("erneuter Lauf vergibt Entzogenes")
	}
}

func TestVaultDBSettingsSetupAndWatch(t *testing.T) {
	e, h := loadEnv(t)
	esppdhTestEnv(t, false)
	t.Setenv("PDH_NEXTCLOUD_BASEURL", "https://cloud.example.org")
	clean := func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key LIKE 'vault.%'`) }
	clean()
	t.Cleanup(clean)
	admin := &users.User{ID: e.user("zv", "admin", false), Role: "admin", Email: "erika@example.org", Active: true}
	e.warm()
	agent := &loadAgent{reply: map[string]string{}}
	agent.start(t, h)
	status := func(s string) { agent.set("GET /v1/vault/status", `{"ok":true,`+s+`}`) }
	status(`"installed":false`)
	post := func(act string, form url.Values) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/admin/server-config/vault/"+act, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rc := chi.NewRouteContext()
		rc.URLParams.Add("aktion", act)
		r = withUser(r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc)), admin)
		w := httptest.NewRecorder()
		h.VaultActionWeb(w, r)
		return w.Code, w.Body.String()
	}
	const pw = "Probe-Kennwort-7g"
	form := url.Values{"name": {"tresor.example.org"}, "host": {"smtp.example.org"}, "port": {"587"}, "security": {"starttls"},
		"user": {"tresor"}, "from": {"tresor@example.org"}, "password": {pw}}
	with := func(k, v string) url.Values {
		f := url.Values{}
		for a, b := range form {
			f[a] = b
		}
		f.Set(k, v)
		return f
	}

	if _, b := post("setup", nil); !strings.Contains(b, "zuerst Adresse und Postfach") {
		t.Fatalf("Einrichten ohne Angaben:\n%s", b)
	}
	if _, b := post("settings", with("password", "")); !strings.Contains(b, "Kennwort des Postfachs eingeben") {
		t.Error("ohne Kennwort gespeichert")
	}
	if _, b := post("settings", with("name", "cloud.example.org")); !strings.Contains(b, "eigene Unteradresse") {
		t.Error("Adresse der Nextcloud angenommen")
	}
	_, b := post("settings", form)
	loadWant(t, b, "Gespeichert.", `value="tresor.example.org"`, "gespeichert – leer = unverändert")
	if strings.Contains(b, pw) {
		t.Fatal("Kennwort in der Antwort")
	}
	if n := e.count(`SELECT count(*) FROM app_settings WHERE value LIKE '%` + pw + `%'`); n != 0 {
		t.Fatal("Kennwort im Klartext gespeichert")
	}
	next := with("password", "")
	next.Set("host", "smtp.anders.example.org")
	if _, b := post("settings", next); !strings.Contains(b, "Kennwort des Postfachs neu eingeben") {
		t.Error("altes Kennwort für neues Ziel übernommen")
	}
	if h.vaultRecordLoad(e.ctx).Host != "smtp.example.org" {
		t.Error("abgelehnte Angaben gespeichert")
	}

	// Verbund: Der Agent lehnt ab, die Karte zeigt den Grund, nichts gilt als eingerichtet
	agent.set("POST /v1/vault/setup", `{"ok":false,"error":"Im Ausfallschutz-Verbund geht das noch nicht."}`)
	if _, b := post("setup", nil); !strings.Contains(b, "Im Ausfallschutz-Verbund geht das noch nicht.") || h.vaultShown(e.ctx) {
		t.Error("Ablehnung des Agenten")
	}
	agent.set("POST /v1/vault/setup", `{"ok":true}`)
	status(`"installed":false,"job":{"running":true}`)
	if _, b := post("setup", nil); !strings.Contains(b, "every 2s") || !h.vaultShown(e.ctx) {
		t.Errorf("Einrichten:\n%s", b)
	}
	agent.mu.Lock()
	first, last := agent.sent[len(agent.sent)-2], agent.sent[len(agent.sent)-1]
	agent.mu.Unlock()
	tok, _ := last["admin_token"].(string)
	smtp, _ := last["smtp"].(map[string]any)
	if len(tok) != 64 || first["admin_token"] != tok || smtp["password"] != pw || last["name"] != "tresor.example.org" {
		t.Error("Auftrag an den Agenten unvollständig, oder der Admin-Schlüssel wechselt je Versuch")
	}
	if n := e.count(`SELECT count(*) FROM app_settings WHERE value LIKE '%` + tok + `%'`); n != 0 {
		t.Error("Admin-Schlüssel im Klartext gespeichert")
	}

	// eingerichtet: Quelle sichtbar, Angaben gelten; geänderte Angaben sind „noch nicht übernommen“
	rev, _ := last["rev"].(string)
	if len(rev) != 64 {
		t.Errorf("Kennung %q", rev)
	}
	// Einrichten angenommen, aber gescheitert: Der Agent kennt die Angaben nicht, sie gelten nicht als übernommen
	status(`"installed":true,"running":true,"version":"1.37.5"`)
	if p := h.vaultPanelFor(withUser(httptest.NewRequest(http.MethodGet, "/", nil), admin)); !p.Dirty {
		t.Error("gescheitertes Einrichten gilt als übernommen")
	}
	status(`"installed":true,"running":true,"version":"1.37.5","state":{"rev":"` + rev + `"}`)
	if p := h.vaultPanelFor(withUser(httptest.NewRequest(http.MethodGet, "/", nil), admin)); p.Dirty || !p.HasPassword {
		t.Errorf("Dirty=%v HasPassword=%v", p.Dirty, p.HasPassword)
	}
	found := false
	for _, s := range h.logSourceViews(nil) {
		found = found || s.ID == vaultLogSource
	}
	if !found {
		t.Error("Protokollquelle fehlt")
	}
	if _, b := post("settings", with("from_name", "Tresor Werk")); !strings.Contains(b, "gelten im Tresor noch nicht") {
		t.Error("geänderte Angaben nicht gemeldet")
	}
	if v := h.vaultRecordLoad(e.ctx); !v.Setup || v.FromName != "Tresor Werk" {
		t.Errorf("Speichern ändert „eingerichtet“: %+v", v)
	}
	// Der Merker schreibt nie alte Angaben zurück
	e.must(h.vaultMark(e.ctx, true, false))
	if v := h.vaultRecordLoad(e.ctx); v.FromName != "Tresor Werk" {
		t.Errorf("%+v", v)
	}
	agent.set("POST /v1/vault/restore", `{"ok":true}`)
	post("restore", url.Values{"backup": {"20261229T020000Z-1.37.5-hand"}})
	agent.mu.Lock()
	if l := agent.sent[len(agent.sent)-1]; l["admin_token"] != nil || l["backup"] == nil {
		t.Error("Rückspielen verschickt den Admin-Schlüssel")
	}
	agent.mu.Unlock()
	agent.set("POST /v1/vault/testmail", `{"ok":true}`)
	if _, b := post("testmail", url.Values{"to": {"kein Empfänger"}}); !strings.Contains(b, "gültige E-Mail-Adresse") {
		t.Error("Testmail ohne Empfänger")
	}
	post("testmail", url.Values{"to": {"erika@example.org"}})
	agent.mu.Lock()
	last = agent.sent[len(agent.sent)-1]
	agent.mu.Unlock()
	if last["admin_token"] != tok || last["to"] != "erika@example.org" {
		t.Error("Testmail-Auftrag")
	}

	// Wächter: neue Version einmal melden, nicht bei jedem Lauf
	status(`"installed":true,"running":true,"version":"1.37.5","newer":true,"state":{"latest":"1.38.0","new_since":"` + time.Now().Format(time.RFC3339) + `"}`)
	msgs := func() int {
		return e.count(`SELECT count(*) FROM chat_messages WHERE body LIKE '%Kennwort-Tresor%1.38.0%'`)
	}
	before := msgs()
	h.vaultWatchOnce(e.ctx, time.Now())
	n1 := msgs()
	h.vaultWatchOnce(e.ctx, time.Now().Add(10*time.Minute))
	if n1 <= before || msgs() != n1 {
		t.Errorf("Meldungen: %d, %d, %d", before, n1, msgs())
	}
	var n vaultNotified
	e.must(json.Unmarshal([]byte(h.appSetting(e.ctx, vaultSetNotify, "")), &n))
	if n.Version != "1.38.0" {
		t.Errorf("%+v", n)
	}

	// abgeschaltet: Die Protokollquelle verschwindet, eingerichtet bleibt er; wieder eingeschaltet ist sie zurück
	status(`"installed":true,"running":false,"version":"1.37.5"`)
	h.vaultWatchOnce(e.ctx, time.Now())
	if v := h.vaultRecordLoad(e.ctx); h.vaultShown(e.ctx) || !v.Setup || !v.Off {
		t.Errorf("abgeschaltet: %+v", v)
	}
	status(`"installed":true,"running":true,"version":"1.37.5"`)
	h.vaultWatchOnce(e.ctx, time.Now())
	if !h.vaultShown(e.ctx) {
		t.Error("nach dem Einschalten unsichtbar")
	}

	// entfernt: nichts mehr sichtbar, der Agent wird nicht mehr gefragt
	status(`"installed":false,"data_kept":true`)
	h.vaultWatchOnce(e.ctx, time.Now())
	if h.vaultShown(e.ctx) {
		t.Error("gilt nach dem Entfernen noch als eingerichtet")
	}
	if h.vaultRecordLoad(e.ctx).Name != "tresor.example.org" || h.vaultSecret(e.ctx, vaultSetAdmin) != tok {
		t.Error("Angaben gingen beim Entfernen verloren")
	}

	// Umstellung des Geheimnisformats kennt den Zweck
	for _, k := range []string{vaultSetAdmin, vaultSetSMTPPw} {
		if _, _, err := h.rewriteValue(h.rewritePurposes(), h.appSetting(e.ctx, k, ""), false); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
}

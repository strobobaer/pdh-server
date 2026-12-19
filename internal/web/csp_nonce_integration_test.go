//go:build integration

// Sicherheitspaket 8 gegen die Labor-Datenbank: Bearer-Weg von /uploads mit gesperrtem Gerät und beendeter
// PDH-Sitzung, Ordner statt Datei an der Scan-Route, Speichern der Skript-Regel.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run 'Paket8' ./internal/web/
package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"

	"pdh/internal/core/users"
)

func TestPaket8UploadsActorBearerDeviceAndSession(t *testing.T) {
	e := newWFEnv(t)
	e.h.jwtSecret = "p8secret"
	e.h.users = users.NewService(users.NewRepository(e.pool), "test-secret", 1)
	sign := func(claims jwt.MapClaims) string {
		s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("p8secret"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	actor := func(claims jwt.MapClaims) *users.User {
		req := httptest.NewRequest("GET", "/uploads/ticket/x/a.jpg", nil)
		req.Header.Set("Authorization", "Bearer "+sign(claims))
		return e.h.uploadsActor(req)
	}
	claims := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": e.other, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
	}
	if actor(claims()) == nil {
		t.Fatal("Vergleichsfall: gewöhnliches Token ohne Gerät muss gelten")
	}

	// Gerät: gehört zu einer anderen Person (hier e.other ist nicht der Terminal-Benutzer) bzw. ist gesperrt.
	term := e.roleUser("p8term", "")
	e.exec(`UPDATE users SET is_system_user = true WHERE id = $1::uuid`, term.ID)
	dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256) VALUES ($1::uuid, 'P8', $2) RETURNING id::text`, term.ID, hashDeviceSecret("p8"+e.sfx))
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, dev) })

	c := claims()
	c["sub"], c["device"] = term.ID, dev
	terminalDevices.mu.Lock()
	terminalDevices.m = map[string]deviceCacheEntry{}
	terminalDevices.mu.Unlock()
	if actor(c) == nil {
		t.Fatal("aktives Gerät muss gelten")
	}
	e.exec(`UPDATE terminal_devices SET revoked_at = now() WHERE id = $1::uuid`, dev)
	terminalDevices.mu.Lock()
	terminalDevices.m = map[string]deviceCacheEntry{}
	terminalDevices.mu.Unlock()
	if u := actor(c); u != nil {
		t.Error("gesperrtes Gerät: Token wurde als Person erkannt")
	}
	c2 := claims()
	c2["device"] = dev // Gerät gehört nicht zu dieser Person
	if u := actor(c2); u != nil {
		t.Error("Gerät einer anderen Person: Token wurde erkannt")
	}

	// PDH-Sitzung am Terminal: nie eingelöst bzw. beendet gilt nicht (auch ohne Rückkehr-Cookie).
	sess := "00000000-0000-4000-8000-0000000000a1"
	c3 := claims()
	c3["tsess"], c3["tdev"] = sess, dev
	if u := actor(c3); u != nil {
		t.Error("unbekannte oder beendete Terminal-Sitzung: Token wurde erkannt")
	}
}

func TestPaket8ScanFileFolderIs404(t *testing.T) {
	e := newWFEnv(t)
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("uploads", "inventory-scans", "ordner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("uploads", "inventory-scans", "ordner", "geheim.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	scan := e.id(`INSERT INTO inventory_scans (kind, status, files, created_by) VALUES ('delivery', 'done', $1::jsonb, $2::uuid) RETURNING id::text`,
		`[{"path":"inventory-scans/ordner","name":"ordner","type":"image/png"}]`, e.other)
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM inventory_scans WHERE id = $1::uuid`, scan)
	})
	with := e.roleUser("p8scan", "")
	e.grant(with.ID, "inventory.edit", "", true)
	e.warm()
	r := chi.NewRouter()
	r.Get("/inventory/scan/{id}/file/{n}", e.h.InventoryScanFile)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/inventory/scan/"+scan+"/file/0", nil), with))
	if rec.Code != http.StatusNotFound {
		t.Errorf("Ordner statt Datei: %d, will 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "geheim") {
		t.Error("Ordnerliste ausgeliefert")
	}
}

func TestPaket8SecuritySaveScriptMode(t *testing.T) {
	e := newWFEnv(t)
	// bestehende Einstellungen sichern und am Ende zurückschreiben
	rows, err := e.pool.Query(context.Background(), `SELECT key, value FROM app_settings WHERE key LIKE 'security.%'`)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]string{}
	for rows.Next() {
		var k, v string
		_ = rows.Scan(&k, &v)
		old[k] = v
	}
	rows.Close()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = e.pool.Exec(ctx, `DELETE FROM app_settings WHERE key LIKE 'security.%'`)
		for k, v := range old {
			_, _ = e.pool.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2)`, k, v)
		}
		e.h.secForget()
	})
	admin := &users.User{ID: e.other, Role: users.RoleAdmin}
	post := func(script string, set bool) (int, string) {
		f := url.Values{"csp_mode": {"report"}, "uploads_mode": {"report"}, "max_body_mb": {"64"}}
		if set {
			f.Set("csp_script_mode", script)
		}
		req := httptest.NewRequest("POST", "/admin/security", strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		e.h.SecuritySave(rec, withUser(req, admin))
		return rec.Code, rec.Header().Get("Location")
	}
	stored := func() string {
		e.h.secForget()
		return e.h.secCfg().CSPScript
	}
	if code, loc := post("report-all", true); code != http.StatusSeeOther || strings.Contains(loc, "invalid") {
		t.Fatalf("report-all: %d %s", code, loc)
	}
	if got := stored(); got != cspScriptReportAll {
		t.Errorf("nach report-all: %q", got)
	}
	// Feld fehlt: Wert bleibt
	if code, loc := post("", false); code != http.StatusSeeOther || strings.Contains(loc, "invalid") {
		t.Fatalf("ohne Feld: %d %s", code, loc)
	}
	if got := stored(); got != cspScriptReportAll {
		t.Errorf("ohne Feld muss der Wert bleiben: %q", got)
	}
	// ungültig: abgelehnt, Wert bleibt
	if _, loc := post("enforce", true); !strings.Contains(loc, "invalid") {
		t.Errorf("ungültiger Wert wurde nicht abgelehnt: %s", loc)
	}
	if got := stored(); got != cspScriptReportAll {
		t.Errorf("nach ungültigem Wert: %q", got)
	}
	if code, loc := post("off", true); code != http.StatusSeeOther || strings.Contains(loc, "invalid") {
		t.Fatalf("off: %d %s", code, loc)
	}
	if got := stored(); got != cspScriptOff {
		t.Errorf("nach off: %q", got)
	}
}

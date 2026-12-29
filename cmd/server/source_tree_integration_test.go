//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh"
	"pdh/pkg/database"
)

// Das gebaute Programm startet in einem Arbeitsordner, dessen Quelltext schon weiter ist: Vorlagen mit einer
// unbekannten Funktion und eine Migration, die es nicht kennt. Es muss Seiten liefern und darf die Migration
// nicht ausführen (Testverbund 0.82.487 → 0.82.492) – auch nicht, wenn der Entwicklungsschalter im Betrieb gesetzt ist.
func TestServerStartsWithNewerSourceTreeIntegration(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := database.RunMigrationsFS(ctx, pool, pdh.Migrations()); err != nil {
		t.Fatal(err)
	}
	// Ein Mensch muss da sein, sonst öffnet das PDH den Einrichtungsassistenten
	var user string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, active, department, phone)
		VALUES ($1::text, $1::text || '@localhost', '!', 'Quell', 'Ordner', 'worker', false, '', '') RETURNING id::text`,
		fmt.Sprintf("zz-quellordner-%d", time.Now().UnixNano())).Scan(&user); err != nil {
		t.Fatal(err)
	}
	defer func() { // nur den eben selbst angelegten
		if _, err := pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1::uuid`, user); err != nil {
			t.Error(err)
		}
	}()

	bin := filepath.Join(t.TempDir(), "pdh")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("bauen: %v\n%s", err, out)
	}
	work := t.TempDir()
	for name, body := range map[string]string{
		"VERSION": "999.0.0\n", "migrations/9999_neu.up.sql": "SELECT 1/0;",
		"web/templates/base.gohtml": "{{railLabelNeu .}}", "web/templates/frame.gohtml": "{{railLabelNeu .}}",
		"web/templates/login.gohtml": "{{railLabelNeu .}}", "web/templates/widgets/x.gohtml": "{{railLabelNeu .}}",
	} {
		p := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), pdh.DevFilesEnv+"="+work, "PDH_ENV_FILE="+filepath.Join(work, "pdh.env"), "PDH_SERVER_ENV=production", "PDH_SERVER_HOST=127.0.0.1", "PDH_SERVER_PORT="+port,
		"PDH_DATABASE_HOST="+u.Hostname(), "PDH_DATABASE_PORT="+u.Port(), "PDH_DATABASE_USER="+u.User.Username(), "PDH_DATABASE_PASSWORD="+pw,
		"PDH_DATABASE_NAME="+strings.TrimPrefix(u.Path, "/"), "PDH_DATABASE_SSLMODE=disable", "PDH_SKIP_UPDATE_BACKUP=1",
		"PDH_AUTH_JWTSECRET=test-jwt-secret-0123456789abcdefghijklmnopqrstuv", "PDH_SETTINGS_KEY=test-settings-key-0123456789abcdefghijklmnopqrs")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill(); <-done }()

	get := func(path string) (int, string) {
		resp, err := http.Get("http://127.0.0.1:" + port + path)
		if err != nil {
			return 0, err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for start := time.Now(); ; time.Sleep(300 * time.Millisecond) {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("das Programm hat sich beendet (%v):\n%s", err, log.String())
		default:
		}
		if code, _ := get("/health"); code == http.StatusOK {
			break
		}
		if time.Since(start) > 2*time.Minute {
			t.Fatal("keine Antwort von /health nach 2 min")
		}
	}
	if code, body := get("/login"); code != http.StatusOK || !strings.Contains(body, "<form") {
		t.Errorf("Anmeldeseite: %d %.300s", code, body)
	}
	if !strings.Contains(log.String(), pdh.DevFilesEnv+" wird im Betrieb") {
		t.Error("kein Fehler im Protokoll über den Entwicklungsschalter im Betrieb")
	}
	var foreign int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = 9999`).Scan(&foreign); err != nil || foreign != 0 {
		t.Errorf("fremde Migration angewendet: %d, %v", foreign, err)
	}
}

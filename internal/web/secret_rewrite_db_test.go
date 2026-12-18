package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"pdh/pkg/datakey"
)

// Umschreiben gegen eine echte Datenbank: Verbindungs-Konfiguration und Einstellungen,
// beide Richtungen, zweiter Lauf ohne Wirkung, unlesbare Werte bleiben stehen.
func TestRewriteSecretsDB(t *testing.T) {
	pool := connTestPool(t)
	h := sealTestHandler(t)
	h.db = pool
	ctx := context.Background()

	enc, _ := encryptSecret(h.connKey(), "Geheim-Verbindung-1")
	id := insertConnRow(t, pool, map[string]string{"host": "h", "password_enc": enc})
	setKey := "zz.test.secret.rewrite"
	setEnc, _ := encryptSecret(h.pkiKey(), "Geheim-Einstellung-2")
	if _, err := pool.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, setKey, setEnc); err != nil {
		t.Fatal(err)
	}
	foreignKey := "zz.test.secret.foreign"
	foreign, _ := encryptSecret((&Handler{jwtSecret: "anderer"}).pkiKey(), "x")
	if _, err := pool.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, foreignKey, foreign); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM app_settings WHERE key IN ($1,$2)`, setKey, foreignKey)
	})

	st, err := h.RewriteSecrets(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if st.Converted < 2 || st.Unreadable < 1 {
		t.Fatalf("Zähler: %s", st)
	}
	var raw []byte
	_ = pool.QueryRow(ctx, `SELECT config FROM import_export_connections WHERE id=$1`, id).Scan(&raw)
	cfg := map[string]string{}
	_ = json.Unmarshal(raw, &cfg)
	if !datakey.IsV2(cfg["password_enc"]) {
		t.Fatalf("Verbindung nicht umgeschrieben: %q", cfg["password_enc"])
	}
	if plain, err := openConnConfig(h.connKey(), cfg); err != nil || plain["password"] != "Geheim-Verbindung-1" {
		t.Fatalf("Verbindung lesen: %v %v", plain, err)
	}
	var v string
	_ = pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, setKey).Scan(&v)
	if got, err := decryptSecret(h.pkiKey(), v); err != nil || got != "Geheim-Einstellung-2" || !datakey.IsV2(v) {
		t.Fatalf("Einstellung: %q %v", got, err)
	}
	_ = pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, foreignKey).Scan(&v)
	if v != foreign {
		t.Fatal("fremder Wert wurde verändert")
	}

	// zweiter Lauf: nichts mehr zu tun
	st2, err := h.RewriteSecrets(ctx, true)
	if err != nil || st2.Converted != 0 {
		t.Fatalf("zweiter Lauf: %s %v", st2, err)
	}

	// zurück ins alte Format
	if _, err := h.RewriteSecrets(ctx, false); err != nil {
		t.Fatal(err)
	}
	_ = pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, setKey).Scan(&v)
	if !strings.HasPrefix(v, "v1:") {
		t.Fatalf("Rückweg: %q", v)
	}
	if got, _ := decryptSecret(h.pkiKey(), v); got != "Geheim-Einstellung-2" {
		t.Fatalf("Rückweg lesen: %q", got)
	}
}

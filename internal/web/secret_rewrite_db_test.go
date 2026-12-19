package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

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

// Ein altes Klartext-Kennwort in der Verbindung wird beim Umschreiben eingesiegelt (6d).
func TestRewriteSealsPlaintextConnSecret(t *testing.T) {
	pool := connTestPool(t)
	h := sealTestHandler(t)
	h.db = pool
	ctx := context.Background()
	id := insertConnRow(t, pool, map[string]string{"host": "h", "password": "Klartext-Altlast-9"})
	if _, err := h.RewriteSecrets(ctx, false); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	_ = pool.QueryRow(ctx, `SELECT config FROM import_export_connections WHERE id=$1`, id).Scan(&raw)
	if strings.Contains(string(raw), "Klartext-Altlast-9") {
		t.Fatalf("Klartext steht noch in der Konfiguration: %s", raw)
	}
	cfg := map[string]string{}
	_ = json.Unmarshal(raw, &cfg)
	if cfg["password"] != "" || cfg["password_enc"] == "" {
		t.Fatalf("Felder: %v", cfg)
	}
	if plain, err := openConnConfig(h.connKey(), cfg); err != nil || plain["password"] != "Klartext-Altlast-9" {
		t.Fatalf("lesen: %v %v", plain, err)
	}
}

func waitDataKeyJob(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if running, _, _, _ := dkJob.snapshot(); !running {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("der Auftrag endet nicht")
}

// Hintergrundauftrag gegen die Datenbank: Sperre vor dem Schalter, Umschreiben, Rückweg mit Wartezeit,
// übersprungene Fälle werden gezählt.
func TestDataKeyJobDB(t *testing.T) {
	pool := connTestPool(t)
	h := sealTestHandler(t)
	h.db = pool
	ctx := context.Background()
	oldGap := dataKeyGap
	dataKeyGap = 300 * time.Millisecond
	setKey := "zz.test.datakey.job"
	t.Cleanup(func() {
		dataKeyGap = oldGap
		_, _ = pool.Exec(ctx, `DELETE FROM app_settings WHERE key IN ($1,$2)`, setKey, settingWriteV2)
	})
	_, _ = pool.Exec(ctx, `DELETE FROM app_settings WHERE key=$1`, settingWriteV2)
	setEnc, _ := encryptSecret(h.pkiKey(), "Geheim-Job-1")
	if _, err := pool.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, setKey, setEnc); err != nil {
		t.Fatal(err)
	}
	// gültiges JSON, aber keine Konfiguration (Liste) – kann nicht umgeschrieben werden
	var badID string
	if err := pool.QueryRow(ctx, `INSERT INTO import_export_connections (direction, kind, name, config) VALUES ('import','mssql','zz-datakey-bad','["a_enc"]'::jsonb) RETURNING id::text`).Scan(&badID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM import_export_connections WHERE id::text=$1`, badID) })

	readSetting := func() string {
		var v string
		_ = pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, setKey).Scan(&v)
		return v
	}
	readSwitch := func() string {
		var v string
		_ = pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, settingWriteV2).Scan(&v)
		return v
	}

	// Hält ein anderer Server die Sperre, ändert sich der Schalter nicht.
	other, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, rewriteLockName); err != nil {
		t.Fatal(err)
	}
	if err := h.startDataKeyJob(true, "Test"); err == nil || !strings.Contains(err.Error(), "anderen Server") {
		t.Fatalf("Ablehnung wegen fremder Sperre erwartet: %v", err)
	}
	if readSwitch() != "" || datakey.WriteV2() {
		t.Fatal("Schalter darf sich ohne Sperre nicht ändern")
	}
	_, _ = other.Exec(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rewriteLockName)
	other.Release()

	// einschalten: im Hintergrund, alles v2
	if err := h.startDataKeyJob(true, "Test"); err != nil {
		t.Fatal(err)
	}
	waitDataKeyJob(t)
	if _, _, msg, errTxt := dkJob.snapshot(); errTxt != "" || !strings.Contains(msg, "neue Format") {
		t.Fatalf("Ergebnis: %q %q", msg, errTxt)
	}
	if readSwitch() != "1" || !datakey.WriteV2() || !datakey.IsV2(readSetting()) {
		t.Fatalf("nach dem Einschalten: Schalter %q, Wert %q", readSwitch(), readSetting())
	}
	// die Zahlen der Karte
	if st := h.dataKeyStatus(ctx); !st.V2On || st.New < 1 {
		t.Fatalf("Karte: %+v", st)
	}
	// übersprungen wird gezählt
	if st := h.rewriteAll(ctx, true); st.Skipped < 1 {
		t.Fatalf("übersprungene Fälle nicht gezählt: %s", st)
	}

	// Rückweg: wartet, nimmt die Sperre, ein zweiter Lauf wird abgewiesen
	if err := h.startDataKeyJob(false, "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RewriteSecrets(ctx, false); err == nil || !strings.Contains(err.Error(), "läuft schon") {
		t.Fatalf("zweiter Lauf müsste abgewiesen werden: %v", err)
	}
	if err := h.startDataKeyJob(false, "Test"); err == nil {
		t.Fatal("zweiter Auftrag müsste abgewiesen werden")
	}
	// der Schalter geht gleich aus (der Auftrag setzt ihn als Erstes), umgeschrieben wird erst nach der Wartezeit
	for i := 0; i < 50 && readSwitch() != "0"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if readSwitch() != "0" || datakey.WriteV2() {
		t.Fatal("der Schalter muss ausgeschaltet sein")
	}
	if !datakey.IsV2(readSetting()) {
		t.Fatal("vor Ablauf der Wartezeit darf noch nichts zurückgeschrieben sein")
	}
	waitDataKeyJob(t)
	if !strings.HasPrefix(readSetting(), "v1:") {
		t.Fatalf("nach dem Rückweg: %q", readSetting())
	}
	if got, _ := decryptSecret(h.pkiKey(), readSetting()); got != "Geheim-Job-1" {
		t.Fatalf("Rückweg lesen: %q", got)
	}
	if st := h.dataKeyStatus(ctx); st.V2On || st.Running {
		t.Fatalf("Karte nach dem Rückweg: %+v", st)
	}
}

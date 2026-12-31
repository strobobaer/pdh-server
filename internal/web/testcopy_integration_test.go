//go:build integration

package web

// Sichern und Wiederherstellen „als Testkopie“ gegen eine Wegwerf-Datenbank
// (PDH_TESTCOPY_DSN; der Datenbankname muss „testkopie“ enthalten – sie wird geleert
// und ersetzt). Jede Tabelle, die testCopyStatements ändert oder löscht, hat vorher
// mindestens eine getroffene Zeile samt abhängiger Zeilen.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/internal/core/scheduler"
	"pdh/pkg/database"
)

// testCopySeed: der Stand der „Produktion“. Feste Kennungen, damit abhängige Zeilen passen.
var testCopySeed = []string{
	`INSERT INTO users (id, username, email, password_hash, first_name, last_name)
		VALUES ('00000000-0000-7000-8000-000000000001', 'tk-user', 'tk@example.invalid', 'x', 'T', 'K')`,
	`INSERT INTO infrastructure (id, name, type)
		SELECT '00000000-0000-7000-8000-000000000002', 'TK Anlage', (enum_range(NULL::infra_type))[1]`,
	`INSERT INTO server_settings (key, value, updated_by) VALUES ('TK_HOST', 'produktion', '00000000-0000-7000-8000-000000000001')`,

	// Verbindungen mit Messwerten, Abfrage und Export
	`INSERT INTO import_export_connections (id, direction, kind, name, config, enabled) VALUES
		('00000000-0000-7000-8000-000000000010', 'import', 'mqtt', 'TK MQTT',
			'{"schedule_cron":"0 * * * *","int_public_host":"mqtt.example.invalid","int_public_pending":"neu.example.invalid","bleibt":"ja"}', true),
		('00000000-0000-7000-8000-000000000011', 'export', 'excel', 'TK Export', '{"schedule_cron":"0 * * * *"}', true)`,
	`INSERT INTO import_mappings (id, connection_id, source_ref, infrastructure_id, name, last_value, last_received_at)
		VALUES ('00000000-0000-7000-8000-000000000012', '00000000-0000-7000-8000-000000000010', 'tk/wert',
			'00000000-0000-7000-8000-000000000002', 'TK Messwert', '42', NOW())`,
	`INSERT INTO export_mappings (connection_id, import_mapping_id, field_name)
		VALUES ('00000000-0000-7000-8000-000000000011', '00000000-0000-7000-8000-000000000012', 'tk')`,
	`INSERT INTO connection_queries (connection_id, name, enabled, interval_minutes)
		VALUES ('00000000-0000-7000-8000-000000000010', 'TK Abfrage', true, 15)`,

	// Abgleich: je ein Profil scharf/getestet, ein offener und ein erledigter Auftrag
	`INSERT INTO sync_profiles (id, name, connection_id, target_type, source_table, key_columns, state) VALUES
		('00000000-0000-7000-8000-000000000020', 'TK scharf', '00000000-0000-7000-8000-000000000010', 'ticket', 't', '{id}', 'scharf'),
		('00000000-0000-7000-8000-000000000021', 'TK getestet', '00000000-0000-7000-8000-000000000010', 'fault', 't', '{id}', 'getestet')`,
	`INSERT INTO sync_links (id, profile_id, foreign_key, ref_type)
		VALUES ('00000000-0000-7000-8000-000000000022', '00000000-0000-7000-8000-000000000020', '1', 'ticket')`,
	`INSERT INTO sync_outbox (link_id, kind, payload, done_at, sending_at) VALUES
		('00000000-0000-7000-8000-000000000022', 'update', '{}', NULL, NOW()),
		('00000000-0000-7000-8000-000000000022', 'comment', '{}', NOW(), NULL)`,

	// Meldewege
	`INSERT INTO addins (id, name, enabled, webhook_url, created_by)
		VALUES ('00000000-0000-7000-8000-000000000030', 'TK Webhook', true, 'https://example.invalid/hook', '00000000-0000-7000-8000-000000000001')`,
	`INSERT INTO addin_event_subscriptions (addin_id, event_name) VALUES ('00000000-0000-7000-8000-000000000030', 'tk.event')`,
	`INSERT INTO addin_run_log (addin_id, event_name, success) VALUES ('00000000-0000-7000-8000-000000000030', 'tk.event', true)`,
	`INSERT INTO push_subscriptions (user_id, endpoint, p256dh, auth)
		VALUES ('00000000-0000-7000-8000-000000000001', 'https://example.invalid/push', 'p', 'a')`,
	`INSERT INTO microsoft_user_connections (user_id, microsoft_user_id, access_token, refresh_token, expires_at)
		VALUES ('00000000-0000-7000-8000-000000000001', 'tk-ms', 'a', 'r', NOW())`,

	// Netzlaufwerk mit allen Verwendungen
	`INSERT INTO network_drives (key, name, kind, source, auto_mount, use_data, use_import_export, use_backup, use_documents)
		VALUES ('tk-lw', 'TK', 'smb', '//x/y', true, true, true, true, true)`,

	// Geräte und Anlagen
	`INSERT INTO it_snmp_profiles (id, name, mode, community_enc) VALUES ('00000000-0000-7000-8000-000000000040', 'TK SNMP', 'v2c', 'v1:x')`,
	`INSERT INTO it_snmp_targets (host, profile_id, enabled) VALUES ('192.0.2.9', '00000000-0000-7000-8000-000000000040', true)`,
	`INSERT INTO it_assets (id, name, created_by, infrastructure_id, net_monitored, net_state)
		VALUES ('00000000-0000-7000-8000-000000000041', 'TK Switch', '00000000-0000-7000-8000-000000000001',
			'00000000-0000-7000-8000-000000000002', true, 'online')`,
	`INSERT INTO it_asset_ports (asset_id, idx) VALUES ('00000000-0000-7000-8000-000000000041', 1)`,
	`INSERT INTO tickets (title, created_by, infrastructure_id, it_asset_id)
		VALUES ('TK Ticket', '00000000-0000-7000-8000-000000000001', '00000000-0000-7000-8000-000000000002', '00000000-0000-7000-8000-000000000041')`,
	`INSERT INTO kiosk_terminals (id, name, base_url, pubkey_sha256, active)
		VALUES ('00000000-0000-7000-8000-000000000050', 'TK Terminal', 'https://192.0.2.5', repeat('a', 64), true)`,
	`UPDATE infrastructure SET kiosk_terminal_id = '00000000-0000-7000-8000-000000000050' WHERE id = '00000000-0000-7000-8000-000000000002'`,
	`INSERT INTO infrastructure_hmis (id, infrastructure_id, name, host, password_enc, allow_control, terminal_view, terminal_control)
		VALUES ('00000000-0000-7000-8000-000000000051', '00000000-0000-7000-8000-000000000002', 'TK HMI', '192.0.2.6', 'geheim', true, 'everyone', 'everyone')`,
	`INSERT INTO infrastructure_hmi_sessions (hmi_id, user_id, mode, kiosk_terminal_id, kiosk_terminal_name)
		VALUES ('00000000-0000-7000-8000-000000000051', '00000000-0000-7000-8000-000000000001', 'control',
			'00000000-0000-7000-8000-000000000050', 'TK Terminal')`,

	// VPN: Gegenstelle nach außen, Benutzer, schon gesperrt (gleiche Adresse), Protokoll
	`INSERT INTO vpn_peers (id, kind, name, address, public_key, private_key_enc, revoked_at) VALUES
		('00000000-0000-7000-8000-000000000060', 'outbound', 'TK raus', '10.9.0.1', 'k1', 'x', NULL),
		('00000000-0000-7000-8000-000000000061', 'user', 'TK Nutzer', '10.9.0.2', 'k2', 'x', NULL),
		('00000000-0000-7000-8000-000000000062', 'user', 'TK alt', '10.9.0.2', 'k2', 'x', '2020-01-01')`,
	`INSERT INTO vpn_events (peer_id, peer_name, action) VALUES
		('00000000-0000-7000-8000-000000000060', 'TK raus', 'tk'), ('00000000-0000-7000-8000-000000000061', 'TK Nutzer', 'tk')`,
	`INSERT INTO datanet_clients (id, name, token_hash) VALUES ('00000000-0000-7000-8000-000000000070', 'TK Client', repeat('b', 64))`,
	`INSERT INTO datanet_events (client_id, client_name, action) VALUES ('00000000-0000-7000-8000-000000000070', 'TK Client', 'tk')`,
	`INSERT INTO le_certs (name, staging, key_enc) VALUES ('tk.example.invalid', false, 'x'), ('tk2.example.invalid', true, 'x')`,

	// ESPPDH: je ein wartender und ein laufender Auftrag
	`INSERT INTO esppdh_devices (id, slug, name, infrastructure_id, connection_id, board_key, mqtt_password_enc) VALUES
		('00000000-0000-7000-8000-000000000080', 'tk-geraet-1', 'TK 1', '00000000-0000-7000-8000-000000000002', '00000000-0000-7000-8000-000000000010', 'esp32dev', 'x'),
		('00000000-0000-7000-8000-000000000081', 'tk-geraet-2', 'TK 2', '00000000-0000-7000-8000-000000000002', '00000000-0000-7000-8000-000000000010', 'esp32dev', 'x')`,
	`INSERT INTO esppdh_blocks (device_id, position, kind, nr) VALUES ('00000000-0000-7000-8000-000000000080', 1, 'tk', 1)`,
	`INSERT INTO esppdh_builds (id, device_id, status, config_hash) VALUES
		('00000000-0000-7000-8000-000000000082', '00000000-0000-7000-8000-000000000080', 'queued', 'h'),
		('00000000-0000-7000-8000-000000000083', '00000000-0000-7000-8000-000000000081', 'running', 'h')`,
	`INSERT INTO esppdh_ota_runs (device_id, build_id, status) VALUES
		('00000000-0000-7000-8000-000000000080', '00000000-0000-7000-8000-000000000082', 'queued'),
		('00000000-0000-7000-8000-000000000081', '00000000-0000-7000-8000-000000000083', 'running')`,

	// Bildschirmschoner für Windows: Code-Signatur, signierte Datei, Codes, ein aktiver und ein von Hand gesperrter PC
	`INSERT INTO code_sign_keys (id, cert_pem, private_key_enc) VALUES (1, 'zertifikat', 'schluessel')`,
	`INSERT INTO screensaver_pc_programs (version, sha256, size, data) VALUES ('9.9.9', repeat('c', 64), 2, 'MZ')`,
	`INSERT INTO screensaver_pc_codes (code_sha256, profile_id, max_uses, expires_at)
		SELECT repeat('d', 64), id, 5, NOW() + interval '1 hour' FROM screensaver_profiles WHERE is_default`,
	`INSERT INTO screensaver_pc_downloads (code_sha256, file_sha256, expires_at) VALUES (repeat('e', 64), repeat('c', 64), NOW() + interval '10 minutes')`,
	`INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind, revoked_at, revoked_reason) VALUES
		('00000000-0000-7000-8000-000000000001', 'TK PC aktiv', repeat('f', 64), 'schoner-pc', NULL, NULL),
		('00000000-0000-7000-8000-000000000001', 'TK PC hand', repeat('0', 64), 'schoner-pc', '2020-01-01', 'hand')`,

	// Zugänge über Cloudflare
	`INSERT INTO warp_people (user_id, email) VALUES ('00000000-0000-7000-8000-000000000001', 'tk@example.invalid')`,
	`INSERT INTO warp_terminals (device_name, account, token_name, token_id, expires_at) VALUES ('TK Halle', 'tk', 'TK Token', 'tk', NOW() + interval '80 days')`,
	`INSERT INTO app_settings (key, value) VALUES ('warp.access', '{"phase":"offen"}'), ('warp.terminals', '{"phase":"offen"}')
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,

	// Zugänge und Schalter in app_settings
	`INSERT INTO app_settings (key, value)
		SELECT k, 'geheim' FROM unnest(ARRAY['unifi.url', 'unifi.key', 'unifi.pin', 'unifi.site', 'dr.enabled', 'dr.form', 'dr.drive',
			'mail_bridge.attached', 'mail_bridge.attached_at', 'datanet.cloud.apitoken', 'datanet.cloud.authkey.x', 'datanet.cloud.node.x', 'tk.bleibt']) k
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
	`INSERT INTO app_settings (key, value)
		SELECT k, '1' FROM unnest(ARRAY['push_enabled', 'nextcloud.sync', 'nextcloud.service_account', 'it.net.unifi.enabled',
			'it.net.omada.enabled', 'it.net.snmp.enabled', 'vpn.enabled', 'esppdh.enabled', 'esppdh.autoupdate', 'purchase_report_enabled']) k
		ON CONFLICT (key) DO UPDATE SET value = '1'`,
	`INSERT INTO app_settings (key, value) VALUES ('datanet.cloud.enabled', 'true') ON CONFLICT (key) DO UPDATE SET value = 'true'`,
}

// testCopyChecks: Abfrage, Stand in der Testkopie, Stand nach normaler Wiederherstellung.
var testCopyChecks = []struct{ query, copied, normal string }{
	{`SELECT value FROM server_settings WHERE key = 'TK_HOST'`, "testsystem", "produktion"},
	{`SELECT string_agg(enabled::text || ' ' || (config ? 'schedule_cron' OR config ? 'int_public_host' OR config ? 'int_public_pending')::text, ',' ORDER BY name)
		FROM import_export_connections WHERE name LIKE 'TK %'`, "false false,false false", "true true,true true"},
	{`SELECT config->>'bleibt' FROM import_export_connections WHERE name = 'TK MQTT'`, "ja", "ja"},
	{`SELECT last_value FROM import_mappings WHERE name = 'TK Messwert'`, "42", "42"},
	{`SELECT enabled::text || ' ' || interval_minutes FROM connection_queries WHERE name = 'TK Abfrage'`, "false 0", "true 15"},
	{`SELECT string_agg(state || '/' || state_note, ',' ORDER BY name DESC) FROM sync_profiles`, "angehalten/Testkopie,getestet/", "scharf/,getestet/"},
	{`SELECT string_agg(kind, ',' ORDER BY kind) FROM sync_outbox`, "comment", "comment,update"},
	{`SELECT enabled::text FROM addins WHERE name = 'TK Webhook'`, "false", "true"},
	{`SELECT COUNT(*)::text FROM push_subscriptions`, "0", "1"},
	{`SELECT COUNT(*)::text FROM microsoft_user_connections`, "0", "1"},
	{`SELECT concat_ws(' ', auto_mount, use_data, use_import_export, use_backup, use_documents) FROM network_drives WHERE key = 'tk-lw'`, "f f f f f", "t t t t t"},
	{`SELECT enabled::text FROM it_snmp_targets WHERE host = '192.0.2.9'`, "false", "true"},
	{`SELECT community_enc FROM it_snmp_profiles WHERE name = 'TK SNMP'`, "", "v1:x"},
	{`SELECT net_monitored::text FROM it_assets WHERE name = 'TK Switch'`, "false", "true"},
	{`SELECT it_asset_id::text IS NOT NULL || '' FROM tickets WHERE title = 'TK Ticket'`, "true", "true"},
	{`SELECT active::text FROM kiosk_terminals WHERE name = 'TK Terminal'`, "false", "true"},
	// Die HMI-Zugriffe sind ein Protokoll und bleiben; die Verbindung selbst ist entschärft
	{`SELECT COUNT(*)::text FROM infrastructure_hmi_sessions`, "1", "1"},
	{`SELECT concat_ws(' ', host, password_enc = '', allow_control) FROM infrastructure_hmis WHERE name = 'TK HMI'`,
		"testkopie.invalid t f", "192.0.2.6 f t"},
	{`SELECT string_agg(name || ' ' || (revoked_at IS NOT NULL)::text, ',' ORDER BY name) FROM vpn_peers`,
		"TK alt true,TK Nutzer true", "TK alt true,TK Nutzer false,TK raus false"},
	{`SELECT revoked_at::date::text FROM vpn_peers WHERE name = 'TK alt'`, "2020-01-01", "2020-01-01"},
	{`SELECT (revoked_at IS NOT NULL)::text FROM datanet_clients WHERE name = 'TK Client'`, "true", "false"},
	{`SELECT COUNT(*)::text FROM le_certs`, "0", "2"},
	{`SELECT concat_ws(' ', (SELECT COUNT(*) FROM code_sign_keys), (SELECT COUNT(*) FROM screensaver_pc_programs),
		(SELECT COUNT(*) FROM screensaver_pc_codes), (SELECT COUNT(*) FROM screensaver_pc_downloads))`, "0 0 0 0", "1 1 1 1"},
	{`SELECT string_agg(name || ' ' || COALESCE(revoked_reason, '-') || ' ' || (revoked_at IS NOT NULL)::text, ',' ORDER BY name)
		FROM terminal_devices WHERE client_kind = 'schoner-pc'`, "TK PC aktiv testkopie true,TK PC hand hand true", "TK PC aktiv - false,TK PC hand hand true"},
	{`SELECT revoked_at::date::text FROM terminal_devices WHERE name = 'TK PC hand'`, "2020-01-01", "2020-01-01"},
	{`SELECT string_agg(status, ',' ORDER BY id) FROM esppdh_builds`, "canceled,canceled", "queued,running"},
	{`SELECT string_agg(status, ',' ORDER BY device_id) FROM esppdh_ota_runs`, "canceled,canceled", "queued,running"},
	{`SELECT COUNT(*)::text FROM app_settings WHERE value = 'geheim' AND key <> 'tk.bleibt'`, "0", "12"},
	{`SELECT value FROM app_settings WHERE key = 'tk.bleibt'`, "geheim", "geheim"},
	{`SELECT string_agg(DISTINCT value, ',') FROM app_settings WHERE key IN ('push_enabled', 'nextcloud.sync', 'nextcloud.service_account',
		'it.net.unifi.enabled', 'it.net.omada.enabled', 'it.net.snmp.enabled', 'vpn.enabled', 'esppdh.enabled', 'esppdh.autoupdate', 'purchase_report_enabled')`, "0", "1"},
	{`SELECT COUNT(*)::text FROM app_settings WHERE key IN ('warp.access', 'warp.terminals')`, "0", "2"},
	{`SELECT value FROM app_settings WHERE key = 'datanet.cloud.enabled'`, "false", "true"},
}

// testCopyMayShrink: nur hier darf die Testkopie Zeilen entfernen (app_settings wird je
// Schlüssel geprüft).
var testCopyMayShrink = map[string]int{
	"sync_outbox": 1, "push_subscriptions": 1, "microsoft_user_connections": 1, "vpn_peers": 1, "le_certs": 2,
	"code_sign_keys": 1, "screensaver_pc_programs": 1, "screensaver_pc_codes": 1, "screensaver_pc_downloads": 1,
	"warp_people": 1, "warp_terminals": 1,
}

func TestRestoreAsTestCopy(t *testing.T) {
	dsn := os.Getenv("PDH_TESTCOPY_DSN")
	if dsn == "" {
		t.Skip("PDH_TESTCOPY_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if n := pool.Config().ConnConfig.Database; !strings.Contains(n, "testkopie") {
		t.Fatalf("Datenbank %q ist keine Wegwerf-Datenbank", n)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`DROP SCHEMA public CASCADE`)
	exec(`CREATE SCHEMA public`)
	pool.Reset() // Typen des alten Schemas vergessen
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	pool.Reset()
	t.Setenv("PDH_BACKUP_DIR", t.TempDir())
	h := &Handler{db: pool, importPoll: scheduler.NewIntervalManager()}
	for _, q := range testCopySeed {
		exec(q)
	}
	counts := func() map[string]int {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
		if err != nil {
			t.Fatal(err)
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]int{}
		for _, name := range names {
			if backupSkipTables[name] || name == "app_settings" || name == sealEventsTable || // Siegelverlauf wächst je Wiederherstellung
				name == "production_calendar_dirty" { // Vormerkung „neu aufbauen“ kommt je Wiederherstellung dazu
				continue
			}
			var n int
			if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM `+pgx.Identifier{name}.Sanitize()).Scan(&n); err != nil {
				t.Fatal(err)
			}
			out[name] = n
		}
		return out
	}
	before := counts()
	_, file, err := h.createBackup(ctx, []string{backupCompDatabase}, "manual", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Das „Testsystem“ hat eigene Server-Einstellungen
	exec(`UPDATE server_settings SET value = 'testsystem' WHERE key = 'TK_HOST'`)

	check := func(label string, testCopy bool) {
		t.Helper()
		for _, c := range testCopyChecks {
			want := c.normal
			if testCopy {
				want = c.copied
			}
			var got string
			if err := pool.QueryRow(ctx, c.query).Scan(&got); err != nil {
				t.Errorf("%s: %s: %v", label, c.query, err)
			} else if got != want {
				t.Errorf("%s: %s: %q, erwartet %q", label, c.query, got, want)
			}
		}
		after := counts()
		for name, n := range before {
			lost := 0
			if testCopy {
				lost = testCopyMayShrink[name]
			}
			if after[name] != n-lost {
				t.Errorf("%s: Tabelle %s hat %d Zeilen, erwartet %d", label, name, after[name], n-lost)
			}
		}
	}

	// Ein Lauf aus dem Stand davor darf die Wiederherstellung nicht überleben
	h.importPoll.Start("alt", time.Hour, func() {})
	notes, err := h.restoreBackup(ctx, file, []string{backupCompDatabase}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(notes)
	check("Testkopie", true)
	if h.importPoll.Running("alt") {
		t.Error("Intervall aus dem alten Stand läuft weiter")
	}
	if !h.testCopyActive(ctx) {
		t.Error("Kennzeichen Testkopie fehlt")
	}
	if err := h.sendRawSMTP("a@x.de", []string{"b@x.de"}, nil); !errors.Is(err, errTestCopyMail) {
		t.Errorf("SMTP nicht gesperrt: %v", err)
	}
	if err := h.graphSendMail(ctx, "text/plain", nil); !errors.Is(err, errTestCopyMail) {
		t.Errorf("Microsoft-Mail nicht gesperrt: %v", err)
	}

	// Ohne Haken: alles wie in der Sicherung
	if _, err := h.restoreBackup(ctx, file, []string{backupCompDatabase}, "", false); err != nil {
		t.Fatal(err)
	}
	check("normale Wiederherstellung", false)
	if h.testCopyActive(ctx) {
		t.Error("Kennzeichen Testkopie blieb nach normaler Wiederherstellung")
	}
}

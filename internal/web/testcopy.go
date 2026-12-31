package web

// Wiederherstellen „als Testkopie“ (0.82.150): Eine Sicherung der Produktion auf einem
// Testsystem darf dort nichts von selbst nach außen tun. Drei Schichten:
//
//  1. Die Server-Einstellungen aus der Sicherung werden nicht übernommen (Mail, Microsoft,
//     Cloudflare, Nextcloud, öffentliche Adresse bleiben die des Testsystems).
//  2. testCopyDisarm schaltet in derselben Transaktion wie die Wiederherstellung alle
//     Aufträge, Verbindungen und Zugänge aus – vorher kann nichts anlaufen.
//  3. Das Kennzeichen testCopyKey sperrt den Mailversand, auch mit den eigenen
//     Zugangsdaten des Testsystems.
//
// Neue Wege nach außen gehören hier mit in die Liste.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const testCopyKey = "testcopy" // app_settings: '1' = Testkopie

var errTestCopyMail = errors.New("Testkopie: Der E-Mail-Versand ist gesperrt")

var testCopyStatements = []string{
	// Abgleich mit Fremddatenbanken: anhalten, nichts Offenes zurückschreiben
	`UPDATE sync_profiles SET state = 'angehalten', state_note = 'Testkopie' WHERE state = 'scharf'`,
	`DELETE FROM sync_outbox WHERE done_at IS NULL`,
	// Verbindungen aller Art (Import, Export, MQTT, Efficio) und gespeicherte Abfragen
	`UPDATE import_export_connections SET enabled = false, config = config - 'schedule_cron' - 'int_public_host' - 'int_public_pending'`,
	`UPDATE connection_queries SET enabled = false, interval_minutes = 0`,
	// Schnittstelle domainctl: aus, Schlüssel ungültig
	`UPDATE app_settings SET value = '0' WHERE key = 'directory.enabled'`,
	`DELETE FROM app_settings WHERE key = 'directory.key_sha256'`,
	`UPDATE directory_coupling SET coupled_at = NULL, device = '', peer_key_enc = '', old_key_sha256 = '', old_key_until = NULL,
		last_alive = NULL, silent_seconds = 0, warned_at = NULL, ticket_at = NULL, ticket_id = NULL`,
	`UPDATE directory_devices SET address = 'https://testkopie.invalid', fingerprint = repeat('0', 64), state = ''`,
	// Meldewege
	`UPDATE addins SET enabled = false`,
	`DELETE FROM push_subscriptions`,
	`DELETE FROM microsoft_user_connections`,
	// Netzlaufwerke
	`UPDATE network_drives SET auto_mount = false, use_data = false, use_import_export = false, use_backup = false, use_documents = false`,
	// Netz, Geräte und Anlagen
	`UPDATE it_snmp_targets SET enabled = false`,
	// Die Community (v1/v2c) ginge bei „Prüfen“ unverschlüsselt durchs Netz – aus der Testkopie nie
	`UPDATE it_snmp_profiles SET community_enc = ''`,
	`UPDATE it_assets SET net_monitored = false`,
	`UPDATE kiosk_terminals SET active = false`,
	// nicht löschen: daran hängt das Zugriffsprotokoll (ON DELETE CASCADE)
	`UPDATE infrastructure_hmis SET host = 'testkopie.invalid', password_enc = '', allow_control = false`,
	`DELETE FROM vpn_peers WHERE kind = 'outbound'`,
	`UPDATE vpn_peers SET revoked_at = NOW() WHERE revoked_at IS NULL`,
	`UPDATE datanet_clients SET revoked_at = NOW() WHERE revoked_at IS NULL`,
	`DELETE FROM le_certs`,
	`UPDATE esppdh_builds SET status = 'canceled' WHERE status IN ('queued', 'running')`,
	`UPDATE esppdh_ota_runs SET status = 'canceled' WHERE status IN ('queued', 'running')`,
	// Bildschirmschoner für Windows: Code-Signatur (Schlüssel und Zertifikat) und signierte Dateien entfernen – eine
	// Testkopie darf nichts signieren, dem die Firmen-PCs vertrauen; Codes weg, gekoppelte PCs gesperrt.
	`DELETE FROM code_sign_keys`,
	`DELETE FROM pipinet_ca_keys`,
	`DELETE FROM screensaver_pc_programs`,
	`DELETE FROM screensaver_pc_downloads`,
	`DELETE FROM screensaver_pc_codes`,
	`UPDATE terminal_devices SET revoked_reason = CASE WHEN revoked_at IS NULL THEN 'testkopie' ELSE revoked_reason END,
		revoked_at = COALESCE(revoked_at, NOW()) WHERE client_kind = 'schoner-pc'`,
	// Pipinet: Geräteidentitäten gesperrt – die Geräte der Firma dürfen mit einer Testkopie nichts anfangen können
	`UPDATE device_identities SET revoked_at = COALESCE(revoked_at, NOW()), revoked_reason = COALESCE(revoked_reason, 'entfernt')`,
	// Kennwort-Tresor: Die Zuordnungen meinen Konten des echten Tresors
	`DELETE FROM vault_people`,
	// Terminals über Cloudflare: Die Dienst-Token gehören dem echten Betrieb
	`DELETE FROM warp_terminals`,
	// Zugänge über Cloudflare: Der offene Stand meint Name, Anwendung und Tunnel des echten Betriebs. Bliebe er stehen, schlösse der Lauf
	// der Kopie ihn dort. Auch zugelassen ist in der Kopie niemand von selbst.
	`DELETE FROM app_settings WHERE key IN ('warp.access', 'warp.terminals')`,
	`DELETE FROM warp_people`,
	`DELETE FROM app_settings WHERE key = 'auth_cards_cloudflare_terminals'`,
	// Zugänge und Schalter in app_settings
	`DELETE FROM app_settings WHERE key IN ('unifi.url', 'unifi.key', 'unifi.pin', 'unifi.site', 'dr.enabled', 'dr.form', 'dr.drive',
		'mail_bridge.attached', 'mail_bridge.attached_at', 'datanet.cloud.apitoken', 'cache.config')
		OR key LIKE 'vault.%' OR key LIKE 'datanet.cloud.authkey.%' OR key LIKE 'datanet.cloud.node.%'`,
	`INSERT INTO app_settings (key, value)
		SELECT k, '0' FROM unnest(ARRAY['push_enabled', 'nextcloud.sync', 'nextcloud.service_account', 'it.net.unifi.enabled',
			'it.net.omada.enabled', 'it.net.snmp.enabled', 'vpn.enabled', 'esppdh.enabled', 'esppdh.autoupdate',
			'purchase_report_enabled']) k
		ON CONFLICT (key) DO UPDATE SET value = '0'`,
	`INSERT INTO app_settings (key, value) VALUES ('datanet.cloud.enabled', 'false'), ('` + testCopyKey + `', '1')
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
}

// testCopyDisarm läuft in der Transaktion der Wiederherstellung. Ein Fehler bricht die
// ganze Wiederherstellung ab – eine halb abgeschaltete Kopie darf es nicht geben.
func testCopyDisarm(ctx context.Context, tx pgx.Tx) error {
	for i, q := range testCopyStatements {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("testkopie, schritt %d: %w", i+1, err)
		}
	}
	return nil
}

// testCopyActive: ist dieses System eine Testkopie? Ist das nicht lesbar, gilt „ja“ –
// lieber eine Mail zu wenig als eine aus der Testkopie an echte Empfänger.
func (h *Handler) testCopyActive(ctx context.Context) bool {
	if h.db == nil {
		return false
	}
	var v string
	err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, testCopyKey).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return false
	}
	return err != nil || v == "1"
}

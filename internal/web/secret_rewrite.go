package web

// Umstellung der gespeicherten Geheimnisse zwischen den Formaten v1 (bisheriger Schlüssel aus dem
// Anmelde-Schlüssel) und v2 (Unterschlüssel je Zweck aus PDH_SETTINGS_KEY, pkg/datakey).
//
// Ablauf („Auf neues Format umstellen“ unter Server-Einstellungen → Datenschlüssel):
//  1. Schalter „v2 schreiben“ setzen (app_settings crypto.write_v2, gilt für beide Server).
//  2. Alle gespeicherten Geheimnisse einmalig umschreiben (idempotent, je Zeile eine Transaktion
//     mit Zeilensperre, ein Lauf zur Zeit über eine Advisory-Sperre).
//
// Rückweg („Zurück auf altes Format“): Schalter aus und alles wieder nach v1 schreiben – nötig
// vor dem Zurückrollen des Programms auf eine Version ohne v2-Unterstützung.
//
// Das Umschreiben ändert keinen Klartext: Jeder Wert wird mit dem Schlüssel geöffnet, mit dem er
// sich öffnen lässt (der Zweck ergibt sich daraus), und für denselben Zweck neu verschlüsselt. Was
// sich mit keinem Schlüssel öffnen lässt, bleibt unberührt und wird gezählt.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/pkg/datakey"
)

const (
	settingWriteV2   = "crypto.write_v2"
	rewriteLockName  = "pdh-secret-rewrite"
	rewriteRowBudget = 50000
)

// secretColumn: eine Spalte mit Geheimnissen im Format v1/v2 (Text).
type secretColumn struct{ table, pk, col string }

// secretColumns listet alle Spalten, die encryptSecret füllt. Neue Spalten mit Geheimnissen
// gehören hier mit hinein (TestSecretColumnsComplete sucht nach „_enc“-Spalten in den Migrationen).
var secretColumns = []secretColumn{
	{"business_partner_links", "id", "password_enc"},
	{"infrastructure_hmis", "id", "password_enc"},
	{"network_drives", "id", "password_enc"},
	{"pki_certificates", "id", "key_enc"},
	{"pki_certificates", "id", "p12_enc"},
	{"pki_certificates", "id", "password_enc"},
	{"vpn_peers", "id", "private_key_enc"},
	{"vpn_peers", "id", "psk_enc"},
	{"le_certs", "name", "key_enc"},
	{"le_certs", "name", "prev_key_enc"},
	{"warp_terminals", "id", "secret_enc"},
	{"it_snmp_profiles", "id", "community_enc"},
	{"it_snmp_profiles", "id", "auth_secret_enc"},
	{"it_snmp_profiles", "id", "priv_secret_enc"},
	{"kiosk_terminals", "id", "api_key_enc"},
	{"kiosk_terminals", "id", "cf_client_id_enc"},
	{"kiosk_terminals", "id", "cf_client_secret_enc"},
	{"net_wlans", "id", "password_enc"},
	{"esppdh_devices", "id", "mqtt_password_enc"},
	{"esppdh_devices", "id", "ap_password_enc"},
	{"esppdh_devices", "id", "web_password_enc"},
	{"esppdh_devices", "id", "ota_password_enc"},
	{"code_sign_keys", "id", "private_key_enc"},
	{"pipinet_ca_keys", "id", "private_key_enc"},
	{"messenger_channels", "kind", "token_enc"},
	{"messenger_links", "id", "address_enc"},
	{"user_totp", "user_id", "secret_enc"},
	{"directory_coupling", "id", "peer_key_enc"},
}

// rewritePurposes: alle Zwecke samt ihrem bisherigen Schlüssel.
func (h *Handler) rewritePurposes() []secretKey {
	return []secretKey{
		h.credentialKey(), h.connKey(), h.dataNetKey(), h.esppdhKey(), h.hmiKey(), h.kioskKey(),
		h.mailBridgeKey(), h.networkKey(), h.pkiKey(), h.vpnKey(), h.messengerKey(), h.totpKey(), h.directoryPeerKey(), h.vaultKey(),
	}
}

// rewriteValue schreibt einen Wert in das Zielformat um. changed=false: nichts zu tun;
// err != nil (errUnreadable): mit keinem Schlüssel zu öffnen.
func (h *Handler) rewriteValue(keys []secretKey, enc string, toV2 bool) (string, bool, error) {
	if enc == "" {
		return enc, false, nil
	}
	if toV2 {
		if datakey.IsV2(enc) {
			return enc, false, nil
		}
		if !datakey.Available() {
			return enc, false, datakey.ErrNoKey
		}
		for _, k := range keys {
			if plain, err := openV1(k.legacy, enc); err == nil {
				out, err := datakey.SealV2(k.purpose, plain)
				return out, err == nil, err
			}
		}
		return enc, false, errUnreadable
	}
	if !datakey.IsV2(enc) {
		return enc, false, nil
	}
	for _, k := range keys {
		if plain, err := datakey.OpenV2(k.purpose, enc); err == nil {
			out, err := sealV1(k.legacy, plain)
			return out, err == nil, err
		}
	}
	return enc, false, errUnreadable
}

var errUnreadable = errors.New("mit keinem Schlüssel lesbar")

// RewriteStats: Ergebnis eines Laufs.
type RewriteStats struct {
	Converted  int
	Unreadable int
	Skipped    int // nicht bearbeitet: leer/ungültig gespeichert oder über der Obergrenze eines Laufs
	Errors     []string
}

func (s RewriteStats) String() string {
	return fmt.Sprintf("%d umgeschrieben, %d nicht lesbar, %d übersprungen, %d Fehler", s.Converted, s.Unreadable, s.Skipped, len(s.Errors))
}

var rewriteRunning atomic.Bool

// RewriteSecrets schreibt alle gespeicherten Geheimnisse in das Zielformat um. Ein Lauf zur Zeit
// je Prozess und (über die Advisory-Sperre) je Datenbank.
func (h *Handler) RewriteSecrets(ctx context.Context, toV2 bool) (RewriteStats, error) {
	unlock, err := h.lockRewrite(ctx)
	if err != nil {
		return RewriteStats{}, err
	}
	defer unlock()
	return h.rewriteAll(ctx, toV2), nil
}

// lockRewrite nimmt die Umstellungssperre (ein Lauf je Prozess und, über die Advisory-Sperre der
// Datenbank, je Verbund). Wer den Schalter „v2 schreiben“ ändert, nimmt sie vorher.
func (h *Handler) lockRewrite(ctx context.Context) (func(), error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	if !rewriteRunning.CompareAndSwap(false, true) {
		return nil, errors.New("Es läuft schon eine Umstellung.")
	}
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		rewriteRunning.Store(false)
		return nil, err
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, rewriteLockName).Scan(&got); err != nil {
		conn.Release()
		rewriteRunning.Store(false)
		return nil, err
	}
	if !got {
		conn.Release()
		rewriteRunning.Store(false)
		return nil, errors.New("Auf einem anderen Server läuft schon eine Umstellung.")
	}
	return func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext($1))`, rewriteLockName)
		conn.Release()
		rewriteRunning.Store(false)
	}, nil
}

// rewriteAll schreibt alles um; die Umstellungssperre hält der Aufrufer.
func (h *Handler) rewriteAll(ctx context.Context, toV2 bool) RewriteStats {
	var st RewriteStats
	keys := h.rewritePurposes()
	note := func(where string, err error) {
		if errors.Is(err, errUnreadable) {
			st.Unreadable++
			return
		}
		if len(st.Errors) < 20 {
			st.Errors = append(st.Errors, where+": "+err.Error())
		}
	}
	for _, c := range secretColumns {
		if err := h.rewriteColumn(ctx, c, keys, toV2, &st, note); err != nil {
			// fehlende Tabelle (ältere Sicherung) ist kein Abbruchgrund
			if strings.Contains(err.Error(), "does not exist") {
				continue
			}
			note(c.table+"."+c.col, err)
		}
	}
	if err := h.rewriteConnConfigs(ctx, keys, toV2, &st, note); err != nil {
		note("import_export_connections", err)
	}
	if err := h.rewriteAppSettings(ctx, keys, toV2, &st, note); err != nil {
		note("app_settings", err)
	}
	if err := h.rewriteMicrosoft(ctx, toV2, &st, note); err != nil {
		note("microsoft_user_connections", err)
	}
	log.Info().Bool("v2", toV2).Int("umgeschrieben", st.Converted).Int("nicht_lesbar", st.Unreadable).Int("uebersprungen", st.Skipped).Int("fehler", len(st.Errors)).Msg("geheimnisse: umstellung beendet")
	return st
}

// rewriteColumn: je Zeile eine Transaktion mit Sperre; der Wert wird unter der Sperre neu gelesen.
func (h *Handler) rewriteColumn(ctx context.Context, c secretColumn, keys []secretKey, toV2 bool, st *RewriteStats, note func(string, error)) error {
	cond := c.col + ` NOT LIKE 'v2:%'`
	if !toV2 {
		cond = c.col + ` LIKE 'v2:%'`
	}
	q := fmt.Sprintf(`SELECT %s::text FROM %s WHERE COALESCE(%s,'') <> '' AND %s LIMIT %d`,
		c.pk, c.table, c.col, cond, rewriteRowBudget)
	rows, err := h.db.Query(ctx, q)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) >= rewriteRowBudget {
		st.Skipped++
		note(c.table+"."+c.col, fmt.Errorf("Obergrenze von %d Werten je Lauf erreicht – die Umstellung noch einmal ausführen", rewriteRowBudget))
	}
	for _, id := range ids {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		var cur *string
		err = tx.QueryRow(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE %s::text = $1 FOR UPDATE`, c.col, c.table, c.pk), id).Scan(&cur)
		if err != nil || cur == nil {
			_ = tx.Rollback(ctx)
			switch {
			case err != nil && !errors.Is(err, pgx.ErrNoRows):
				note(c.table+"."+c.col, err)
			case err == nil: // NULL: inzwischen geleert
				st.Skipped++
			}
			continue
		}
		out, changed, rerr := h.rewriteValue(keys, *cur, toV2)
		if rerr != nil {
			_ = tx.Rollback(ctx)
			note(c.table+"."+c.col, rerr)
			continue
		}
		if changed {
			if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET %s = $1 WHERE %s::text = $2`, c.table, c.col, c.pk), out, id); err != nil {
				_ = tx.Rollback(ctx)
				note(c.table+"."+c.col, err)
				continue
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		if changed {
			st.Converted++
		}
	}
	return nil
}

// rewriteConnConfigs: die „<feld>_enc“-Werte in der Konfiguration der Verbindungen.
func (h *Handler) rewriteConnConfigs(ctx context.Context, keys []secretKey, toV2 bool, st *RewriteStats, note func(string, error)) error {
	// Auch alte Klartext-Felder (vor der Verschlüsselung gespeichert) werden hier eingesiegelt;
	// sie haben sonst nichts verschlüsselt, was dieser Lauf umstellen könnte.
	rows, err := h.db.Query(ctx, `SELECT id::text FROM import_export_connections
		WHERE config::text LIKE '%\_enc"%' OR config::jsonb ?| $1::text[]`, sortedSecretFields())
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		var raw []byte
		if err := tx.QueryRow(ctx, `SELECT config FROM import_export_connections WHERE id::text=$1 FOR UPDATE`, id).Scan(&raw); err != nil {
			_ = tx.Rollback(ctx)
			if !errors.Is(err, pgx.ErrNoRows) {
				note("import_export_connections", err)
			}
			continue
		}
		cfg := map[string]any{}
		if json.Unmarshal(raw, &cfg) != nil {
			_ = tx.Rollback(ctx)
			st.Skipped++
			log.Warn().Str("verbindung", id).Msg("datenschlüssel: konfiguration ist kein gültiges json – übersprungen")
			continue
		}
		n := 0
		// Klartext-Kennwörter alter Verbindungen verschlüsseln (ein vorhandenes „_enc“ gilt
		// weiter, so liest es auch openConnConfig).
		sealFailed := false
		for _, f := range sortedSecretFields() {
			raw, present := cfg[f]
			if !present {
				continue
			}
			plain, _ := raw.(string)
			if existing, _ := cfg[f+"_enc"].(string); plain != "" && existing == "" {
				enc, err := encryptSecret(h.connKey(), plain)
				if err != nil {
					note("import_export_connections."+f, err)
					sealFailed = true
					continue
				}
				cfg[f+"_enc"] = enc
			}
			delete(cfg, f)
			n++
		}
		if sealFailed {
			_ = tx.Rollback(ctx)
			continue
		}
		for k, v := range cfg {
			s, ok := v.(string)
			if !ok || !strings.HasSuffix(k, "_enc") || !connSecretFields[strings.TrimSuffix(k, "_enc")] {
				continue
			}
			out, changed, rerr := h.rewriteValue(keys, s, toV2)
			if rerr != nil {
				note("import_export_connections."+k, rerr)
				continue
			}
			if changed {
				cfg[k] = out
				n++
			}
		}
		if n > 0 {
			b, _ := json.Marshal(cfg)
			if _, err := tx.Exec(ctx, `UPDATE import_export_connections SET config=$1 WHERE id::text=$2`, b, id); err != nil {
				_ = tx.Rollback(ctx)
				note("import_export_connections", err)
				continue
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		st.Converted += n
	}
	return nil
}

// rewriteAppSettings: Werte in app_settings, die wie ein Geheimtext aussehen (v1: / v2:).
func (h *Handler) rewriteAppSettings(ctx context.Context, keys []secretKey, toV2 bool, st *RewriteStats, note func(string, error)) error {
	like := `v1:%`
	if !toV2 {
		like = `v2:%`
	}
	rows, err := h.db.Query(ctx, `SELECT key FROM app_settings WHERE value LIKE $1`, like)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		names = append(names, k)
	}
	rows.Close()
	for _, name := range names {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		var cur string
		if err := tx.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1 FOR UPDATE`, name).Scan(&cur); err != nil {
			_ = tx.Rollback(ctx)
			continue
		}
		out, changed, rerr := h.rewriteValue(keys, cur, toV2)
		if rerr != nil {
			_ = tx.Rollback(ctx)
			note("app_settings", rerr)
			continue
		}
		if changed {
			if _, err := tx.Exec(ctx, `UPDATE app_settings SET value=$1 WHERE key=$2`, out, name); err != nil {
				_ = tx.Rollback(ctx)
				note("app_settings", err)
				continue
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		if changed {
			st.Converted++
		}
	}
	return nil
}

// rewriteMicrosoft: Zugriffs- und Aktualisierungstoken der verbundenen Microsoft-Konten
// (anderes Textformat: Base64 ohne Präfix).
func (h *Handler) rewriteMicrosoft(ctx context.Context, toV2 bool, st *RewriteStats, note func(string, error)) error {
	rows, err := h.db.Query(ctx, `SELECT user_id::text FROM microsoft_user_connections`)
	if err != nil {
		if strings.Contains(err.Error(), "does not exist") {
			return nil
		}
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	conv := func(v string) (string, bool, error) {
		if v == "" {
			return v, false, nil
		}
		if toV2 {
			if datakey.IsV2(v) {
				return v, false, nil
			}
			plain, err := h.decryptMicrosoftToken(v)
			if err != nil {
				return v, false, errUnreadable
			}
			out, err := datakey.SealV2(purposeMSToken, plain)
			return out, err == nil, err
		}
		if !datakey.IsV2(v) {
			return v, false, nil
		}
		plain, err := datakey.OpenV2(purposeMSToken, v)
		if err != nil {
			return v, false, errUnreadable
		}
		out, err := h.sealMicrosoftLegacy(plain)
		return out, err == nil, err
	}
	for _, id := range ids {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		var atp, rtp *string
		if err := tx.QueryRow(ctx, `SELECT access_token, refresh_token FROM microsoft_user_connections WHERE user_id::text=$1 FOR UPDATE`, id).Scan(&atp, &rtp); err != nil {
			_ = tx.Rollback(ctx)
			if !errors.Is(err, pgx.ErrNoRows) {
				note("microsoft_user_connections", err)
			}
			continue
		}
		at, rt := "", ""
		if atp != nil {
			at = *atp
		}
		if rtp != nil {
			rt = *rtp
		}
		a2, c1, e1 := conv(at)
		r2, c2, e2 := conv(rt)
		outA, outR := atp, rtp // ein leer (NULL) gespeicherter Wert bleibt NULL
		if c1 {
			outA = &a2
		}
		if c2 {
			outR = &r2
		}
		if e1 != nil {
			note("microsoft_user_connections", e1)
		}
		if e2 != nil {
			note("microsoft_user_connections", e2)
		}
		if (c1 || c2) && e1 == nil && e2 == nil {
			if _, err := tx.Exec(ctx, `UPDATE microsoft_user_connections SET access_token=$1, refresh_token=$2 WHERE user_id::text=$3`, outA, outR, id); err != nil {
				_ = tx.Rollback(ctx)
				note("microsoft_user_connections", err)
				continue
			}
			if c1 {
				st.Converted++
			}
			if c2 {
				st.Converted++
			}
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

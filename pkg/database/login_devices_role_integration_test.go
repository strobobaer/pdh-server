//go:build integration

package database

import (
	"os"
	"strings"
	"testing"
)

// Migration 420: Rollenwechsel und neue Kartennummer löschen die gemerkten Geräte, ein stilles
// Anheben des Kennwort-Hashs nicht; die Datei lässt sich wiederholen.
func TestLoginDevicesRoleTrigger(t *testing.T) {
	e := newInvEnv(t)
	sqlText, err := os.ReadFile(migrationsDir + "/420_login_devices_role.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	// ein zweites Mal ausführen (wiederholbar); 420 kennt noch das alte Feld, das 435 entfernt hat
	e.exec(`ALTER TABLE users ADD COLUMN IF NOT EXISTS rfid_uid VARCHAR(100)`)
	e.exec(string(sqlText))

	dev := func() int {
		var n int
		if err := e.tx.QueryRow(e.ctx, `SELECT count(*) FROM login_devices WHERE user_id = $1::uuid`, e.user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	add := func(tag string) {
		e.exec(`INSERT INTO login_devices (user_id, token_hash, expires_at) VALUES ($1::uuid, $2, now() + interval '1 day')`, e.user, tag+strings.Repeat("x", 8))
	}
	e.exec(`UPDATE users SET role = 'viewer' WHERE id = $1::uuid`, e.user)

	// gleiche Werte: Geräte bleiben
	add("a")
	e.exec(`UPDATE users SET role = 'viewer', first_name = 'Neu' WHERE id = $1::uuid`, e.user)
	if dev() != 1 {
		t.Fatal("gleiche Rolle darf die Geräte nicht löschen")
	}
	// stilles Anheben des Hashs: Geräte bleiben
	e.exec(`SELECT set_config('pdh.rehash', 'on', true)`)
	e.exec(`UPDATE users SET password_hash = 'y' WHERE id = $1::uuid`, e.user)
	e.exec(`SELECT set_config('pdh.rehash', 'off', true)`)
	if dev() != 1 {
		t.Fatal("Rehash darf die Geräte nicht löschen")
	}
	// Rollenwechsel: weg
	e.exec(`UPDATE users SET role = 'admin' WHERE id = $1::uuid`, e.user)
	if dev() != 0 {
		t.Fatal("Rollenwechsel muss die Geräte löschen")
	}
	// neue Karte: Geräte bleiben (Anlernen beendet keine Anmeldung); Karte löschen: weg (Auslöser aus 429)
	add("b")
	e.exec(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('zz-6f-karte'))`, e.user)
	if dev() != 1 {
		t.Fatal("Anlernen einer Karte darf die Geräte nicht löschen")
	}
	e.exec(`DELETE FROM user_cards WHERE user_id = $1::uuid`, e.user)
	if dev() != 0 {
		t.Fatal("Löschen einer Karte muss die Geräte löschen")
	}
	// neues Kennwort: weiter weg (Bestand)
	add("c")
	e.exec(`UPDATE users SET password_hash = 'z' WHERE id = $1::uuid`, e.user)
	if dev() != 0 {
		t.Fatal("neues Kennwort muss die Geräte löschen")
	}
	// Rehash zusammen mit Rollenwechsel löscht trotzdem
	add("d")
	e.exec(`SELECT set_config('pdh.rehash', 'on', true)`)
	e.exec(`UPDATE users SET password_hash = 'q', role = 'viewer' WHERE id = $1::uuid`, e.user)
	if dev() != 0 {
		t.Fatal("Rollenwechsel zusammen mit Rehash muss die Geräte löschen")
	}
}

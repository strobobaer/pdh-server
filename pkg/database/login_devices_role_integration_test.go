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
	// ein zweites Mal ausführen (wiederholbar)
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
	// neue Karte: weg
	add("b")
	e.exec(`UPDATE users SET rfid_uid = 'zz-6f-karte' WHERE id = $1::uuid`, e.user)
	if dev() != 0 {
		t.Fatal("neue Kartennummer muss die Geräte löschen")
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

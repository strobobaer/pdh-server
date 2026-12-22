//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 429: Die bisher am Benutzer hinterlegte Karte (users.rfid_uid) wird als angelernte Karte übernommen – nichts
// geht verloren, nur der Hash steht in user_cards; die Migration lässt sich wiederholen; wer Benutzer verwalten darf,
// bekommt die Karten-Rechte (Rolle und Einzelrecht), alle anderen nicht.
func TestMigrationUserCards(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := RunMigrations(ctx, pool, migrationsDir); err != nil {
		t.Fatal(err)
	}
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "429_user_cards.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // Testdaten nie festschreiben
	must := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// Migration 435 hat das alte Feld inzwischen entfernt: Für diesen Test steht es – nur in dieser Transaktion – wieder da.
	must(`ALTER TABLE users ADD COLUMN IF NOT EXISTS rfid_uid VARCHAR(100)`)
	user := func(name string, card *string) (id string) {
		t.Helper()
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, role, first_name, last_name, rfid_uid)
			VALUES ($1::text, $1::text || '@x.test', 'x', 'viewer', 'T', 'T', $2) RETURNING id::text`, name, card).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	s := func(v string) *string { return &v }
	a := user("t_kar_a", s("  ab12cd34 "))
	b := user("t_kar_b", s("ZZ-KARTE-B"))
	user("t_kar_leer", s("   "))
	user("t_kar_null", nil)
	dup := user("t_kar_dup", s("AB12CD34")) // dieselbe Karte wie a, nur anders geschrieben: gehört der älteren Person
	must(`UPDATE users SET created_at = now() - interval '1 day' WHERE id = $1::uuid`, a)
	must(`DELETE FROM user_cards`)

	must(`INSERT INTO roles (key, label) VALUES ('t_kar_adm', 'Benutzer verwalten'), ('t_kar_x', 'ohne')`)
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_kar_adm' AND p.key='system.manage_users'`)
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, p.id, false FROM permissions p WHERE p.key='system.manage_users'`, b)

	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_cards WHERE user_id = ANY($1::uuid[])`, []string{a, b, dup}).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 2 {
			t.Fatalf("Lauf %d: %d Karten übernommen, erwartet 2 (a, b; dup ist dieselbe Karte wie a)", run, n)
		}
		var owner string
		if err := tx.QueryRow(ctx, `SELECT user_id::text FROM user_cards WHERE uid_hash = pdh_card_hash('AB12CD34')`).Scan(&owner); err != nil || owner != a {
			t.Fatalf("Lauf %d: Karte AB12CD34 gehört %q (%v), erwartet die ältere Person", run, owner, err)
		}
		// Schreibweise und Leerraum zählen nicht; im Hash steht nie die Nummer selbst
		var same bool
		if err := tx.QueryRow(ctx, `SELECT pdh_card_hash(' ab12cd34') = pdh_card_hash('AB12CD34 ') AND pdh_card_hash('AB12CD34') !~* 'AB12CD34'`).Scan(&same); err != nil || !same {
			t.Fatalf("Lauf %d: Hash nicht stabil oder enthält die Nummer (%v)", run, err)
		}
		// Rechte: Rolle mit system.manage_users bekommt beide Karten-Rechte, die andere nichts; Verweigerung wird mit übernommen
		got := map[string]int{}
		rows, err := tx.Query(ctx, `SELECT r.key, COUNT(*) FROM role_permissions rp JOIN roles r ON r.id=rp.role_id
			JOIN permissions p ON p.id=rp.permission_id WHERE p.key IN ('people.cards.view','people.cards.delete') AND r.key LIKE 't\_kar\_%' GROUP BY r.key`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k string
			var c int
			if err := rows.Scan(&k, &c); err != nil {
				t.Fatal(err)
			}
			got[k] = c
		}
		rows.Close()
		if got["t_kar_adm"] != 2 || len(got) != 1 {
			t.Fatalf("Lauf %d: Vergabe %v, erwartet nur t_kar_adm mit 2 Rechten", run, got)
		}
		var denied int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id=up.permission_id
			WHERE up.user_id=$1::uuid AND NOT up.granted AND p.key IN ('people.cards.view','people.cards.delete')`, b).Scan(&denied); err != nil || denied != 2 {
			t.Fatalf("Lauf %d: %d Verweigerungen übernommen (%v), erwartet 2", run, denied, err)
		}
		var cat string
		if err := tx.QueryRow(ctx, `SELECT category FROM permissions WHERE key='people.admin'`).Scan(&cat); err != nil || cat != "Personal" {
			t.Fatalf("Lauf %d: people.admin fehlt oder falsche Kategorie %q (%v)", run, cat, err)
		}
	}
	// Eindeutig: dieselbe Karte ein zweites Mal ist in der Datenbank nicht möglich
	if _, err := tx.Exec(ctx, `SAVEPOINT s`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('ZZ-KARTE-B'))`, dup); err == nil {
		t.Fatal("doppelte Karte angenommen")
	}
}

//go:build integration

package database

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 435: Das alte Kartenfeld users.rfid_uid wird entfernt. Eine Karte, die dort noch allein steht, wird vorher als
// angelernte Karte übernommen (nichts doppelt, nichts geht verloren); steht dieselbe Karte bei zwei Personen, bricht die
// Migration mit einer klaren Meldung ab und lässt alles unverändert. Wer Karten löschen darf, bekommt das Anlernen mit.
func TestMigrationUserCardsDropLegacy(t *testing.T) {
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
	sqlText, err := os.ReadFile(filepath.Join(migrationsDir, "435_user_cards_drop_legacy.up.sql"))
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
	hasColumn := func() bool {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'users' AND column_name = 'rfid_uid'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if hasColumn() {
		t.Fatal("nach den Migrationen darf es users.rfid_uid nicht mehr geben")
	}
	// Das alte Feld steht – nur in dieser Transaktion – wieder da, mit dem Stand von damals.
	must(`ALTER TABLE users ADD COLUMN rfid_uid VARCHAR(100) UNIQUE`)
	must(`CREATE INDEX idx_users_rfid_uid_upper_all ON users (upper(btrim(rfid_uid)))`)
	user := func(name, card string) (id string) {
		t.Helper()
		var c any
		if card != "" {
			c = card
		}
		if err := tx.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, role, first_name, last_name, rfid_uid)
			VALUES ($1::text, $1::text || '@x.test', 'x', 'viewer', 'T', 'T', $2) RETURNING id::text`, name, c).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	count := func(users ...string) (n int) {
		t.Helper()
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_cards WHERE user_id = ANY($1::uuid[])`, users).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	must(`DELETE FROM user_cards`)
	a := user("t_k435_a", "  ab12cd34 ") // nur im alten Feld: wird übernommen
	b := user("t_k435_b", "ZZ-KARTE-B")  // schon angelernt (Migration 429 oder später): bleibt eine Karte
	c := user("t_k435_c", "")            // ohne Karte
	d := user("t_k435_d", "   ")         // nur Leerraum: keine Karte
	must(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('zz-karte-b')), ($1::uuid, pdh_card_hash('ZZ-ZWEITE-B'))`, b)

	// Rechte: eine Rolle, die Karten löschen darf, bekommt das Anlernen; eine ohne nicht
	must(`INSERT INTO roles (key, label) VALUES ('t_k435_del', 'Karten löschen'), ('t_k435_x', 'ohne')`)
	must(`INSERT INTO role_permissions (role_id, permission_id) SELECT r.id, p.id FROM roles r, permissions p WHERE r.key='t_k435_del' AND p.key='people.cards.delete'`)
	must(`INSERT INTO user_permissions (user_id, permission_id, granted) SELECT $1::uuid, p.id, false FROM permissions p WHERE p.key='people.cards.delete'`, c)

	// Konflikt: dieselbe Karte (nur anders geschrieben) bei einer zweiten Person bricht ab, es bleibt alles beim Alten
	if _, err := tx.Exec(ctx, `SAVEPOINT vor_konflikt`); err != nil {
		t.Fatal(err)
	}
	dup := user("t_k435_dup", "ab12cd34")
	if _, err := tx.Exec(ctx, string(sqlText)); err == nil {
		t.Fatal("dieselbe Karte bei zwei Personen: die Migration hätte abbrechen müssen")
	} else if !strings.Contains(err.Error(), "435") || !strings.Contains(err.Error(), "t_k435_a") || !strings.Contains(err.Error(), "t_k435_dup") ||
		strings.Contains(strings.ToLower(err.Error()), "ab12cd34") {
		t.Fatalf("Meldung unklar oder verrät die Karte: %v", err)
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT vor_konflikt`); err != nil {
		t.Fatal(err)
	}
	if !hasColumn() || count(a, dup) != 0 {
		t.Fatal("nach dem Abbruch darf nichts verändert sein")
	}
	_ = dup
	must(`DELETE FROM users WHERE username = 't_k435_dup'`)

	// Konflikt über angelernte Karten: die Karte von a gehört schon einer anderen Person
	if _, err := tx.Exec(ctx, `SAVEPOINT vor_konflikt2`); err != nil {
		t.Fatal(err)
	}
	other := user("t_k435_other", "")
	must(`INSERT INTO user_cards (user_id, uid_hash) VALUES ($1::uuid, pdh_card_hash('AB12CD34'))`, other)
	if _, err := tx.Exec(ctx, string(sqlText)); err == nil || !strings.Contains(err.Error(), "435") {
		t.Fatalf("Karte von a gehört angelernt einer anderen Person: Abbruch erwartet, bekam %v", err)
	}
	if _, err := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT vor_konflikt2`); err != nil {
		t.Fatal(err)
	}

	// Ohne Konflikt – zweimal hintereinander (die zweite Ausführung findet das Feld nicht mehr)
	for run := 1; run <= 2; run++ {
		must(string(sqlText))
		if hasColumn() {
			t.Fatalf("Lauf %d: users.rfid_uid ist noch da", run)
		}
		if n := count(a); n != 1 {
			t.Fatalf("Lauf %d: a hat %d Karten, erwartet 1 (übernommen)", run, n)
		}
		if n := count(b); n != 2 {
			t.Fatalf("Lauf %d: b hat %d Karten, erwartet 2 (nichts doppelt)", run, n)
		}
		if n := count(c, d); n != 0 {
			t.Fatalf("Lauf %d: ohne Karte darf nichts entstehen, %d gefunden", run, n)
		}
		var owner string
		if err := tx.QueryRow(ctx, `SELECT user_id::text FROM user_cards WHERE uid_hash = pdh_card_hash('AB12CD34')`).Scan(&owner); err != nil || owner != a {
			t.Fatalf("Lauf %d: Karte gehört %q (%v), erwartet a", run, owner, err)
		}
		got := map[string]int{}
		rows, err := tx.Query(ctx, `SELECT r.key, COUNT(*) FROM role_permissions rp JOIN roles r ON r.id=rp.role_id
			JOIN permissions p ON p.id=rp.permission_id WHERE p.key = 'people.cards.add' AND r.key LIKE 't\_k435\_%' GROUP BY r.key`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				t.Fatal(err)
			}
			got[k] = n
		}
		rows.Close()
		if got["t_k435_del"] != 1 || len(got) != 1 {
			t.Fatalf("Lauf %d: Anlernen vergeben an %v, erwartet nur t_k435_del", run, got)
		}
		var denied int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_permissions up JOIN permissions p ON p.id=up.permission_id
			WHERE up.user_id=$1::uuid AND NOT up.granted AND p.key='people.cards.add'`, c).Scan(&denied); err != nil || denied != 1 {
			t.Fatalf("Lauf %d: %d Verweigerungen übernommen (%v), erwartet 1", run, denied, err)
		}
	}
	// Die Auslöser arbeiten ohne das alte Feld weiter: Rollenwechsel beendet Sitzungen und vergisst Geräte, ohne Fehler
	must(`UPDATE users SET role = 'worker' WHERE id = $1::uuid`, c)
	var epoch bool
	if err := tx.QueryRow(ctx, `SELECT tokens_valid_after IS NOT NULL FROM users WHERE id = $1::uuid`, c).Scan(&epoch); err != nil || !epoch {
		t.Fatalf("Rollenwechsel setzt tokens_valid_after nicht mehr (%v)", err)
	}
}

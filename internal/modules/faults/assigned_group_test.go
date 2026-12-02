package faults

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Zuständigkeit nach Kategorie (0.82.101): Der Abgleich setzt die zugewiesene
// Gruppe schon beim Anlegen. CreateFaultInput.AssignedGroupID muss deshalb in
// faults.assigned_group_id ankommen (vorher schrieb insertFault die Spalte nicht).
func TestFaultCreateWritesGroup(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Skip("Labor-Datenbank nicht erreichbar: ", err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	var uid, gid string
	must(pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Gabi', 'Gruppe', '', '') RETURNING id::text`, "fgrp"+sfx).Scan(&uid))
	must(pool.QueryRow(ctx, `INSERT INTO user_groups (name) VALUES ($1) RETURNING id::text`, "Störgruppe "+sfx).Scan(&gid))
	var fid string
	defer func() {
		if fid != "" {
			_, _ = pool.Exec(ctx, `DELETE FROM faults WHERE id = $1::uuid`, fid)
		}
		_, _ = pool.Exec(ctx, `DELETE FROM user_groups WHERE id = $1::uuid`, gid)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, uid)
	}()
	svc := NewService(NewRepository(pool), nil)
	due := time.Now().Add(24 * time.Hour)
	tx, err := pool.Begin(ctx)
	must(err)
	defer tx.Rollback(ctx) //nolint:errcheck
	f, err := svc.CreateInTx(ctx, tx, &CreateFaultInput{Title: "Gruppe " + sfx, Symptoms: []string{}, Severity: SeverityMedium,
		AssignedGroupID: &gid, DueDate: &due}, uid)
	must(err)
	must(tx.Commit(ctx))
	fid = f.ID
	var got string
	must(pool.QueryRow(ctx, `SELECT COALESCE(assigned_group_id::text, '') FROM faults WHERE id = $1::uuid`, fid).Scan(&got))
	if got != gid {
		t.Fatalf("assigned_group_id %q, erwartet %q", got, gid)
	}
}

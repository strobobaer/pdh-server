//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestExternal ./internal/core/users/
package users

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func extPool(t *testing.T) *pgxpool.Pool {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	p, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestExternalCreateWithoutEmail(t *testing.T) {
	p := extPool(t)
	ctx := context.Background()
	repo := NewRepository(p)
	tag := strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
	t.Cleanup(func() { p.Exec(ctx, `DELETE FROM users WHERE username LIKE $1`, "zz-ext-"+tag+"%") })
	until := Today().AddDate(0, 0, -1)
	mk := func(name string, valid *time.Time, email string) *User {
		u := &User{Username: "zz-ext-" + tag + name, Email: email, PasswordHash: "x", FirstName: "Z", LastName: name,
			Role: RoleWorker, IsExternal: true, AgencyName: "Test AG", ValidUntil: valid, LoginMode: LoginCard}
		if err := repo.Create(ctx, u); err != nil {
			t.Fatalf("anlegen %s: %v", name, err)
		}
		return u
	}
	a := mk("a", &until, "")
	b := mk("b", nil, "") // zweite Person ohne E-Mail: erlaubt
	var n int
	if err := p.QueryRow(ctx, `SELECT count(*) FROM users WHERE id IN ($1,$2) AND email IS NULL`, a.ID, b.ID).Scan(&n); err != nil || n != 2 {
		t.Fatalf("E-Mail muss NULL sein: n=%d err=%v", n, err)
	}
	// Eindeutigkeit der E-Mail bleibt
	mail := "zz-ext-" + tag + "@example.invalid"
	mk("c", nil, mail)
	dup := &User{Username: "zz-ext-" + tag + "d", Email: mail, PasswordHash: "x", Role: RoleWorker}
	if err := repo.Create(ctx, dup); err == nil {
		t.Error("doppelte E-Mail muss abgelehnt werden")
	}
	// Tageslauf: nur das abgelaufene Konto wird still gelegt
	got, err := repo.ExpireDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundA, foundB := false, false
	for _, e := range got {
		foundA = foundA || e.ID == a.ID
		foundB = foundB || e.ID == b.ID
	}
	if !foundA || foundB {
		t.Errorf("ExpireDue: a=%v (erwartet true), b=%v (erwartet false)", foundA, foundB)
	}
	var active bool
	p.QueryRow(ctx, `SELECT active FROM users WHERE id=$1`, a.ID).Scan(&active)
	if active {
		t.Error("abgelaufenes Konto muss inaktiv sein")
	}
	if again, _ := repo.ExpireDue(ctx); len(again) != 0 {
		for _, e := range again {
			if e.ID == a.ID {
				t.Error("zweiter Lauf darf dasselbe Konto nicht noch einmal melden")
			}
		}
	}
}

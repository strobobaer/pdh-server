//go:build integration

package addins

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Webhook-Geheimnis beim Speichern: neu setzen, leer lässt es stehen, „entfernen“ löscht es.
func TestUpdateWebhookSecretSQL(t *testing.T) {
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
	name := "zz_addin_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	var uid string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name)
		VALUES ($1::text, $1::text || '@x', 'x', 'T', 'T') RETURNING id::text`, name).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, uid)
	repo := NewRepository(pool)
	a := &Addin{Name: name, Type: TypeWebhook, WebhookURL: "https://example.org/h", WebhookSecret: "s1", CreatedBy: uid}
	if err := repo.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	defer repo.Delete(ctx, a.ID)
	secret := func() string {
		got, err := repo.GetByID(ctx, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.WebhookSecret
	}
	upd := func(in UpdateAddinInput) {
		in.Name, in.WebhookURL = name, "https://example.org/h"
		if err := repo.Update(ctx, a.ID, &in); err != nil {
			t.Fatal(err)
		}
	}
	upd(UpdateAddinInput{})
	if secret() != "s1" {
		t.Fatalf("leer muss das Geheimnis lassen, ist %q", secret())
	}
	upd(UpdateAddinInput{WebhookSecret: "s2"})
	if secret() != "s2" {
		t.Fatalf("neues Geheimnis: %q", secret())
	}
	upd(UpdateAddinInput{ClearWebhookSecret: true})
	if secret() != "" {
		t.Fatalf("entfernen: %q", secret())
	}
}

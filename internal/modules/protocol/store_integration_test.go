//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration ./internal/modules/protocol/
package protocol

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func testStore(t *testing.T) (Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return Store{DB: pool}, ctx
}

func create(t *testing.T, s Store, ctx context.Context, p *Protocol) error {
	t.Helper()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := s.Create(ctx, tx, p, 2099); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func draft(s Store, ctx context.Context) *Protocol {
	tpl, _ := s.Template(ctx, KindTime)
	return &Protocol{Kind: KindTime, Title: "Test", Template: tpl, Data: Data{Fields: map[string]string{"title": "a\x00b"}}, Origin: "manual"}
}

func TestNumbersAndVersions(t *testing.T) {
	s, ctx := testStore(t)
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := draft(s, ctx)
			if err := create(t, s, ctx, p); err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if seen[p.Number] {
				t.Error("Nummer doppelt:", p.Number)
			}
			seen[p.Number] = true
		}()
	}
	wg.Wait()
	first := draft(s, ctx)
	if err := create(t, s, ctx, first); err != nil {
		t.Fatal(err)
	}
	second := draft(s, ctx)
	second.Number = first.Number
	if err := create(t, s, ctx, second); !errors.Is(err, ErrHasDraft) {
		t.Fatalf("zweiter Entwurf je Nummer: %v", err)
	}
	release(t, s, ctx, first)
	second = draft(s, ctx)
	second.Number = first.Number
	if err := create(t, s, ctx, second); err != nil {
		t.Fatal(err)
	}
	if second.Version != 2 {
		t.Fatalf("Fassung %d", second.Version)
	}
	old, err := s.Get(ctx, first.ID)
	if err != nil || old.NewerVersion != 2 {
		t.Fatalf("Vermerk fehlt: %v %+v", err, old)
	}
}

func release(t *testing.T, s Store, ctx context.Context, p *Protocol) {
	t.Helper()
	cur, err := s.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := s.Release(ctx, tx, p.ID, cur.GeneratedAt, time.Now(), "", "Vera", false, "a.pdf", []byte("%PDF")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestReleasedProtocolFrozen(t *testing.T) {
	s, ctx := testStore(t)
	p := draft(s, ctx)
	if err := create(t, s, ctx, p); err != nil {
		t.Fatal(err)
	}
	release(t, s, ctx, p)
	for _, sql := range []string{
		`UPDATE protocols SET pdf = 'x'::bytea WHERE id = $1::uuid`,
		`UPDATE protocols SET data = '{}'::jsonb WHERE id = $1::uuid`,
		`UPDATE protocols SET state = 'draft' WHERE id = $1::uuid`,
		`DELETE FROM protocols WHERE id = $1::uuid`,
	} {
		if _, err := s.DB.Exec(ctx, sql, p.ID); err == nil {
			t.Error("erlaubt:", sql)
		}
	}
	cur, err := s.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Delete(ctx, p.ID, cur.GeneratedAt); !errors.Is(err, ErrNotDraft) {
		t.Errorf("Löschen: %v", err)
	}
	id, to, err := s.StartSend(ctx, p.ID, "", "Vera", "manual", []string{"a@b.de"})
	if err != nil || len(to) != 1 {
		t.Fatal(to, err)
	}
	if _, _, err := s.StartSend(ctx, p.ID, "", "Vera", "manual", []string{"A@B.de"}); !errors.Is(err, ErrSendRunning) {
		t.Errorf("zweiter Versand während des ersten: %v", err)
	}
	if err := s.FinishSend(ctx, id, SendSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, to, err := s.StartSend(ctx, p.ID, "", "Regel", "trigger", []string{"a@b.de"}); err != nil || len(to) != 0 {
		t.Errorf("Trigger an schon bedienten Empfänger: %v %v", to, err)
	}
	// Prozess mitten im Versand beendet: erst als unklar melden, dann darf die Person neu
	if _, _, err := s.StartSend(ctx, p.ID, "", "Vera", "manual", []string{"c@d.de"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE protocol_sends SET created_at = now() - interval '1 hour' WHERE protocol_id = $1::uuid AND state = 'sending'`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, to, err := s.StartSend(ctx, p.ID, "", "Regel", "trigger", []string{"C@D.de"}); err != nil || len(to) != 0 {
		t.Errorf("Trigger nach unterbrochenem Versand: %v %v", to, err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE protocol_sends SET state = 'sending' WHERE protocol_id = $1::uuid AND state = 'unclear'`, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartSend(ctx, p.ID, "", "Vera", "manual", []string{"c@d.de"}); !errors.Is(err, ErrSendBroken) {
		t.Errorf("unterbrochener Versand: %v", err)
	}
	again, to, err := s.StartSend(ctx, p.ID, "", "Vera", "manual", []string{"c@d.de"})
	if err != nil || len(to) != 1 {
		t.Errorf("neuer Versuch nach dem Hinweis: %v %v", to, err)
	} else if err := s.FinishSend(ctx, again, SendSent, ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, p.ID)
	if err != nil || got.State != StateSent || got.SendState != "sent" || got.Data.Fields["title"] != "ab" {
		t.Fatalf("%v %+v", err, got)
	}
}

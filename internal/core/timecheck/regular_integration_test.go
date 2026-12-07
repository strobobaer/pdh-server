//go:build integration

package timecheck

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/pkg/appsettings"
)

// keepRegular merkt die Zeile und stellt sie wieder her (nicht parallel).
func (e *env) keepRegular() {
	e.t.Helper()
	var old string
	had := true
	if err := e.pool.QueryRow(e.ctx, `SELECT value FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes).Scan(&old); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			e.t.Fatal(err)
		}
		had = false
	}
	e.t.Cleanup(func() {
		if had {
			_, _ = e.pool.Exec(e.ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW()) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, appsettings.KeyTimeRegularDayMinutes, old)
			return
		}
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes)
	})
}

func (e *env) setRegular(v string) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW()) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, appsettings.KeyTimeRegularDayMinutes, v)
	e.must(err)
}

func TestRegularDayMinutes(t *testing.T) {
	e := newEnv(t)
	e.keepRegular()
	u1, u2 := e.user("rg1"), e.user("rg2")
	day := time.Now()

	get := func(uid string, d time.Time) int {
		t.Helper()
		n, err := RegularDayMinutes(e.ctx, e.pool, uid, d)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	_, err := e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, appsettings.KeyTimeRegularDayMinutes)
	e.must(err)
	if got := get(u1, day); got != 480 {
		t.Errorf("ohne Zeile: %d", got)
	}
	for _, c := range []struct {
		raw  string
		want int
	}{{"450", 450}, {"x", 480}, {"", 480}, {"5000", 960}, {"10", 60}, {"-5", 60}, {" 420 ", 420}} {
		e.setRegular(c.raw)
		if got := get(u1, day); got != c.want {
			t.Errorf("Wert %q: %d, erwartet %d", c.raw, got, c.want)
		}
	}

	e.setRegular("450")
	if a, b := get(u1, day), get(u2, day.AddDate(0, 0, -40)); a != 450 || b != 450 {
		t.Errorf("Person und Tag ohne Wirkung: %d %d", a, b)
	}

	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	defer tx.Rollback(e.ctx)
	n, err := RegularDayMinutes(e.ctx, tx, u1, day)
	if err != nil || n != 450 {
		t.Errorf("in Transaktion: %d %v", n, err)
	}
}

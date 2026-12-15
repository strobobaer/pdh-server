//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run OpenView ./internal/web/
package web

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"pdh/pkg/database"
)

func TestOpenViewDatabase(t *testing.T) {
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
	id := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := pool.QueryRow(ctx, q, args...).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	uid := id(`INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'Anna', 'Ansicht', 'admin', '', '') RETURNING id::text`, "ov"+sfx)
	ticket := id(`INSERT INTO tickets (title, priority, status, created_by, assigned_to) VALUES ($1, 'high', 'pending', $2::uuid, $2::uuid) RETURNING id::text`, "Ansicht "+sfx, uid)
	other := id(`INSERT INTO tickets (title, priority, status, created_by) VALUES ($1, 'low', 'open', $2::uuid) RETURNING id::text`, "Andere "+sfx, uid)
	defer func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tickets WHERE id = ANY($1::uuid[])`, []string{ticket, other})
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1::uuid`, uid)
	}()
	h := &Handler{db: pool}

	// Angaben nur für die übergebenen Kennungen; es kommt kein Vorgang dazu
	items := []GanttItem{{ID: ticket, RefType: "ticket"}, {ID: other, RefType: "ticket", IsUpcoming: true}}
	h.openItemDetails(ctx, items)
	if got := items[0]; got.Priority != "Hoch" || got.StatusKey != "pending" || got.StatusText != "Wartet" || got.Assignee != "Anna Ansicht" || got.Creator != "Anna Ansicht" {
		t.Errorf("Angaben: %+v", got)
	}
	if items[1].StatusKey != "" || len(items) != 2 {
		t.Errorf("anstehender Eintrag angefasst: %+v", items[1])
	}

	// users.ui_areas: eigener Schlüssel, andere Schreibwege lassen ihn stehen
	view := func() string { v, _ := loadOpenView(h, ctx, uid, WidgetInstance{}, nil); return v.(string) }
	if err := h.setOwnTreeMode(ctx, uid, workTreeModePlant); err != nil {
		t.Fatal(err)
	}
	if err := h.setOwnOpenView(ctx, uid, "board"); err != nil {
		t.Fatal(err)
	}
	if err := h.setOwnAreaPrefs(ctx, uid, uiAreaPrefs{Favorites: []string{"tickets"}}); err != nil {
		t.Fatal(err)
	}
	if view() != "board" || h.ownAreaPrefs(ctx, uid).Tree != workTreeModePlant {
		t.Errorf("nach Favoriten: %q %+v", view(), h.ownAreaPrefs(ctx, uid))
	}
	if err := h.setOwnOpenView(ctx, uid, "unsinn"); err != nil {
		t.Fatal(err)
	}
	if view() != "table" || h.ownAreaPrefs(ctx, uid).Tree != workTreeModePlant {
		t.Errorf("unbekannter Wert: %q %+v", view(), h.ownAreaPrefs(ctx, uid))
	}
}

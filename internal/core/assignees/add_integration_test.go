//go:build integration

package assignees

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestAddAndPromoteKeepPeople(t *testing.T) {
	tx, ctx := testTx(t)
	a, b, c := newUser(t, tx, ctx, "ap-a"), newUser(t, tx, ctx, "ap-b"), newUser(t, tx, ctx, "ap-c")
	tk := newTicket(t, tx, ctx, a, a)
	if _, err := Add(ctx, tx, Ticket, tk, []string{b, a}, a); err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Ticket, tk); !slices.Equal(l, []string{a, b}) {
		t.Fatalf("Add: %v", l)
	}
	ch, err := Promote(ctx, tx, Ticket, tk, c, c)
	if err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Ticket, tk); !slices.Equal(l, []string{c, a, b}) || len(ch.Removed) != 0 || col(t, tx, ctx, "tickets", tk) != c {
		t.Fatalf("Promote: %v %+v", l, ch)
	}
}

// Höchstzahl: eine längere Liste aus dem Bestand darf bleiben, umsortiert und gekürzt werden;
// nur wenn jemand neu dazukommt, gilt die Grenze.
func TestLimitOnlyForNewPeople(t *testing.T) {
	tx, ctx := testTx(t)
	var ids []string
	for i := 0; i < Max+3; i++ {
		ids = append(ids, newUser(t, tx, ctx, fmt.Sprintf("lim%d", i)))
	}
	tk := newTicket(t, tx, ctx, ids[0], "")
	for i, u := range ids[:Max+2] {
		if _, err := tx.Exec(ctx, `INSERT INTO record_assignees (ref_type, ref_id, user_id, position) VALUES ('ticket', $1::uuid, $2::uuid, $3)`, tk, u, i+1); err != nil {
			t.Fatal(err)
		}
	}
	reordered := append([]string{ids[1], ids[0]}, ids[2:Max+2]...)
	if _, err := Set(ctx, tx, Ticket, tk, reordered, ids[0]); err != nil {
		t.Fatalf("umsortieren: %v", err)
	}
	if _, err := Set(ctx, tx, Ticket, tk, reordered[:Max+1], ids[0]); err != nil {
		t.Fatalf("kürzen: %v", err)
	}
	if _, err := Set(ctx, tx, Ticket, tk, append(slices.Clone(reordered[:Max]), ids[Max+2]), ids[0]); !errors.Is(err, ErrTooMany) {
		t.Fatalf("neue Person über der Grenze: %v", err)
	}
	// „Annehmen“ an voller Liste: die bisherige Hauptperson macht Platz
	ch, err := Promote(ctx, tx, Ticket, tk, ids[Max+2], ids[Max+2])
	if err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Ticket, tk); len(l) != Max || l[0] != ids[Max+2] || !slices.Contains(ch.Removed, ids[1]) {
		t.Fatalf("Promote voll: %d %v %+v", len(l), l, ch)
	}
}

// Wiederherstellen einer Sicherung von vor der Liste: die Zuständigen der Aufgaben kommen aus
// der alten Tabelle task_assignees.
func TestRestoreLegacyTasks(t *testing.T) {
	tx, ctx := testTx(t)
	a, b := newUser(t, tx, ctx, "rl-a"), newUser(t, tx, ctx, "rl-b")
	var task string
	if err := tx.QueryRow(ctx, `INSERT INTO tasks (title, created_by) VALUES ('zz', $1::uuid) RETURNING id::text`, a).Scan(&task); err != nil {
		t.Fatal(err)
	}
	csv := "task_id,user_id,created_at\n" + task + "," + b + ",2026-01-01 08:00:00+00\n" + task + "," + a + ",2026-01-02 08:00:00+00\n"
	if err := RestoreLegacy(ctx, tx, []string{"task_id", "user_id", "created_at"}, strings.NewReader(csv)); err != nil {
		t.Fatal(err)
	}
	if l := list(t, tx, ctx, Task, task); !slices.Equal(l, []string{b, a}) {
		t.Fatalf("Liste: %v", l)
	}
}

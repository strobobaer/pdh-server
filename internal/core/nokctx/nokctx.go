// Package nokctx: nOK am Bauteil (Migration 493). Der Auslöser auf tickets.status führt das Bauteil
// nach; was nur das Programm kennt – Person, „getauscht“, „verworfen“ – geht transaktionslokal mit.
// Jeder Statuswechsel setzt immer alle drei Werte (auch leer): so gilt nie die Angabe eines
// früheren Wechsels derselben Transaktion.
package nokctx

import (
	"context"
	"strconv"

	"github.com/jackc/pgx/v5/pgconn"
)

// Replaced: beim Fertigmelden gewählt „Getauscht“ (sonst gilt „Repariert“).
const Replaced = "replaced"

type key int

const (
	outcomeKey key = iota
	discardKey
)

// WithOutcome merkt „repariert/getauscht“ für den Abschluss mit diesem Kontext.
func WithOutcome(ctx context.Context, outcome string) context.Context {
	return context.WithValue(ctx, outcomeKey, outcome)
}

// WithDiscard: der Abschluss mit diesem Kontext ist ein Verwerfen (auch über eine Verknüpfung);
// am Bauteil ändert sich nichts.
func WithDiscard(ctx context.Context) context.Context {
	return context.WithValue(ctx, discardKey, true)
}

// Args: Person, Ergebnis und Verworfen in der Reihenfolge von CTE und Set.
func Args(ctx context.Context, actor string) []any {
	outcome, _ := ctx.Value(outcomeKey).(string)
	discard := ""
	if d, _ := ctx.Value(discardKey).(bool); d {
		discard = "1"
	}
	return []any{actor, outcome, discard}
}

func setSQL(first int) string {
	p := func(i int) string { return "$" + strconv.Itoa(first+i) + "::text" }
	return `SELECT set_config('pdh.nok_actor', ` + p(0) + `, true), set_config('pdh.nok_outcome', ` + p(1) +
		`, true), set_config('pdh.nok_discard', ` + p(2) + `, true)`
}

// CTE: für Statuswechsel als einzelne Anweisung (auch ohne Transaktion). Die Anweisung hängt
// „FROM nok“ an; first ist die Nummer des ersten der drei Parameter aus Args.
func CTE(first int) string {
	return `WITH nok AS MATERIALIZED (` + setSQL(first) + `) `
}

// Set setzt die drei Werte in der Transaktion tx.
func Set(ctx context.Context, tx interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, actor string) error {
	_, err := tx.Exec(ctx, setSQL(1), Args(ctx, actor)...)
	return err
}

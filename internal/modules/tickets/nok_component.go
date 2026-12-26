package tickets

import "context"

// nOK am Bauteil (Migration 493): Der Auslöser auf tickets.status führt das Bauteil nach. Was nur
// das Programm kennt – Person, „getauscht“, „verworfen“ – geht transaktionslokal mit.

// ComponentReplaced: beim Fertigmelden gewählt „Getauscht“ (sonst gilt „Repariert“).
const ComponentReplaced = "replaced"

type componentOutcomeKey struct{}

// WithComponentOutcome merkt „repariert/getauscht“ für den Abschluss mit diesem Kontext.
func WithComponentOutcome(ctx context.Context, outcome string) context.Context {
	return context.WithValue(ctx, componentOutcomeKey{}, outcome)
}

func componentOutcome(ctx context.Context) string {
	s, _ := ctx.Value(componentOutcomeKey{}).(string)
	return s
}

// nokActorCTE: für Statuswechsel als einzelne Anweisung (auch ohne Transaktion). Die Anweisung
// hängt „FROM nok“ an; n ist die Nummer des Parameters mit der Person.
func nokActorCTE(n string) string {
	return `WITH nok AS MATERIALIZED (SELECT set_config('pdh.nok_actor', $` + n + `::text, true) AS actor) `
}

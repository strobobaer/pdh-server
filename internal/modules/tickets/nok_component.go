package tickets

import (
	"context"

	"pdh/internal/core/nokctx"
)

// ComponentReplaced: beim Fertigmelden gewählt „Getauscht“ (sonst gilt „Repariert“).
const ComponentReplaced = nokctx.Replaced

// WithComponentOutcome merkt „repariert/getauscht“ für den Abschluss mit diesem Kontext.
func WithComponentOutcome(ctx context.Context, outcome string) context.Context {
	return nokctx.WithOutcome(ctx, outcome)
}

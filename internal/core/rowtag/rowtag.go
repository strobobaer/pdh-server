// Package rowtag traegt die Herkunft einer Meldung (Massnahme, Kommentar) durch den Kontext bis zum
// INSERT, damit sie in derselben Anweisung wie die Meldung gespeichert wird (0.82.139, Spalte origin,
// z. B. "guest_link" = Gast ueber den Link des Leitstands). Leer = normal.
package rowtag

import "context"

type key struct{}

// WithOrigin merkt die Herkunft fuer alle Meldungen, die mit diesem Kontext gespeichert werden.
func WithOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, key{}, origin)
}

// Origin liefert die Herkunft aus dem Kontext ("" = keine).
func Origin(ctx context.Context) string {
	s, _ := ctx.Value(key{}).(string)
	return s
}

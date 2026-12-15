package extsync

import (
	"context"
	"errors"
	"fmt"
)

// ErrKeysIncomplete: die Schlüssel der Quelle konnten nicht vollständig gelesen
// werden. Ohne vollständige Liste darf nichts als „fehlt in der Quelle“ gelten.
var ErrKeysIncomplete = errors.New("Schlüssel der Quelle unvollständig")

const purgeKeyPage = 1000

// SourceKeys liest alle Schlüssel der Quelltabelle mit dem Filter des Profils,
// aber ohne Zeitfenster (window_days). Jeder Fehler macht die Liste ungültig.
// progress (optional) bekommt die bisher gelesene Anzahl.
func SourceKeys(ctx context.Context, p *Profile, f Foreign, d Dialect, progress func(n int)) (map[string]bool, error) {
	fail := func(err error) (map[string]bool, error) {
		return nil, fmt.Errorf("%w: %v", ErrKeysIncomplete, err)
	}
	t, err := f.Describe(ctx, p.SourceSchema, p.SourceTable)
	if err != nil {
		return fail(err)
	}
	keys := map[string]bool{}
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		st, err := d.SelectRows(t, nil, p.KeyColumns, "", changeKindNone, cursor, p.FilterSQL, 0, purgeKeyPage)
		if err != nil {
			return fail(err)
		}
		rows, err := f.Query(ctx, st)
		if err != nil {
			return fail(err)
		}
		for _, row := range rows {
			kv, err := d.KeyValues(t, p.KeyColumns, row)
			if err != nil {
				return fail(err)
			}
			keys[EncodeKey(kv)] = true
		}
		if progress != nil {
			progress(len(keys))
		}
		if len(rows) < purgeKeyPage {
			return keys, nil
		}
		cursor, err = d.NextCursor(t, p.KeyColumns, "", changeKindNone, rows[len(rows)-1])
		if err != nil {
			return fail(err)
		}
	}
}

// MissingKeys liefert die verknüpften Schlüssel, die in der Quelle nicht mehr stehen.
func MissingKeys(linked []string, keys map[string]bool) []string {
	var out []string
	for _, k := range linked {
		if !keys[k] {
			out = append(out, k)
		}
	}
	return out
}

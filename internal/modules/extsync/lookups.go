package extsync

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Nachschlagetabellen (Entwurf 3.1): Eine Zahlenspalte der Quelle wird über eine
// Fremdtabelle in Text aufgelöst. Die Texte stehen danach als virtuelle Spalte zur
// Verfügung (Lookup.FieldKey); gelesen wird JE SEITE einmal, nie je Zeile.
//
// Fehler beim Lesen einer Nachschlagetabelle beenden den Lauf: sonst entstünden
// Datensätze mit halben Werten, die niemand mehr als Fehler erkennt.

// lookupBatch: so viele Nummern stehen höchstens in einem IN-Befehl.
const lookupBatch = 500

// Lookups liefert die Nachschlagetabellen eines Profils nach Position.
func (s *Store) Lookups(ctx context.Context, profileID string) ([]Lookup, error) {
	return listLookups(ctx, s.db, profileID)
}

// lookupsQuerier: Pool oder Transaktion.
type lookupsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listLookups(ctx context.Context, q lookupsQuerier, profileID string) ([]Lookup, error) {
	rows, err := q.Query(ctx, `SELECT id::text, profile_id::text, position, label, foreign_column,
			lookup_schema, lookup_table, key_column, text_column
		FROM sync_lookups WHERE profile_id = $1 ORDER BY position, foreign_column`, profileID)
	if err != nil {
		return nil, fmt.Errorf("abgleich: nachschlagetabellen laden: %w", err)
	}
	defer rows.Close()
	out := []Lookup{}
	for rows.Next() {
		var l Lookup
		if err := rows.Scan(&l.ID, &l.ProfileID, &l.Position, &l.Label, &l.ForeignColumn,
			&l.Schema, &l.Table, &l.KeyColumn, &l.TextColumn); err != nil {
			return nil, fmt.Errorf("abgleich: nachschlagetabellen laden: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: nachschlagetabellen laden: %w", err)
	}
	return out, nil
}

// ReplaceLookups ersetzt die Nachschlagetabellen eines Profils. Ändert sich dadurch
// etwas, wird das Profil wieder Entwurf und muss neu getestet werden – die
// aufgelösten Texte gehen in Titel und Beschreibung ein.
func (s *Store) ReplaceLookups(ctx context.Context, profileID string, lookups []Lookup) error {
	if len(lookups) > MaxLookups {
		return fmt.Errorf("abgleich: höchstens %d Nachschlagetabellen je Profil", MaxLookups)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: nachschlagetabellen speichern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := replaceLookupsTx(ctx, tx, profileID, lookups); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: nachschlagetabellen speichern: %w", err)
	}
	return nil
}

// replaceLookupsTx: ReplaceLookups innerhalb einer Transaktion.
func replaceLookupsTx(ctx context.Context, tx pgx.Tx, profileID string, lookups []Lookup) error {
	if len(lookups) > MaxLookups {
		return fmt.Errorf("abgleich: höchstens %d Nachschlagetabellen je Profil", MaxLookups)
	}
	// Erst die Zeile des Profils sperren: alle Schreibwege der Einrichtung reihen sich
	// so hintereinander (WriteProfile vergleicht unter derselben Sperre den Stand).
	var locked int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM sync_profiles WHERE id = $1 FOR UPDATE`, profileID).Scan(&locked); err != nil {
		return notFound(err, "nachschlagetabellen speichern")
	}
	old, err := listLookups(ctx, tx, profileID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sync_lookups WHERE profile_id = $1`, profileID); err != nil {
		return fmt.Errorf("abgleich: nachschlagetabellen speichern: %w", err)
	}
	for i, l := range lookups {
		if _, err := tx.Exec(ctx, `INSERT INTO sync_lookups
				(profile_id, position, label, foreign_column, lookup_schema, lookup_table, key_column, text_column)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			profileID, i, strings.TrimSpace(l.Label), l.ForeignColumn, l.Schema, l.Table, l.KeyColumn, l.TextColumn); err != nil {
			return fmt.Errorf("abgleich: nachschlagetabelle speichern (%s): %w", l.ForeignColumn, err)
		}
	}
	if !sameLookups(old, lookups) {
		tag, err := tx.Exec(ctx, `UPDATE sync_profiles SET state = 'entwurf', state_note = '',
				test_dry_at = NULL, test_write_at = NULL, updated_at = now() WHERE id = $1`, profileID)
		if err != nil {
			return fmt.Errorf("abgleich: nachschlagetabellen speichern: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("abgleich: nachschlagetabellen speichern: %w", ErrNotFound)
		}
	}
	return nil
}

// sameLookups vergleicht zwei Listen feldweise in ihrer Reihenfolge.
func sameLookups(a, b []Lookup) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ForeignColumn != y.ForeignColumn || x.Schema != y.Schema || x.Table != y.Table ||
			x.KeyColumn != y.KeyColumn || x.TextColumn != y.TextColumn || strings.TrimSpace(x.Label) != strings.TrimSpace(y.Label) {
			return false
		}
	}
	return true
}

// LookupDialect baut die Abfrage der Nachschlagetabelle. Jeder Dialekt, der
// Nachschlagen anbietet, setzt sie um; sonst meldet ResolveLookups einen Fehler.
type LookupDialect interface {
	SelectLookup(t *TableInfo, keyCol, textCol string, keys []string) (Stmt, error)
}

// ResolveLookups setzt für die Zeilen einer Seite die virtuellen Spalten
// (Lookup.FieldKey) aus den Nachschlagetabellen. missing nennt Nummern, die in
// ihrer Nachschlagetabelle fehlen (je Nummer einmal); die Zeile kommt trotzdem.
// Je Nachschlagetabelle läuft eine Abfrage je Stapel von lookupBatch Nummern.
func ResolveLookups(ctx context.Context, f Foreign, d Dialect, lookups []Lookup, rows []map[string]any) (missing []string, err error) {
	if len(lookups) == 0 || len(rows) == 0 {
		return nil, nil
	}
	ld, ok := d.(LookupDialect)
	if !ok {
		return nil, fmt.Errorf("Nachschlagen wird für diese Datenbankart nicht unterstützt")
	}
	seen := map[string]bool{}
	for _, l := range lookups {
		keys := make([]string, 0, len(rows))
		for _, row := range rows {
			k := foreignText(row[l.ForeignColumn])
			if k == "" || containsStr(keys, k) {
				continue
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			continue
		}
		info, err := f.Describe(ctx, l.Schema, l.Table)
		if err != nil {
			return nil, fmt.Errorf("Nachschlagetabelle %s.%s nicht lesbar: %w", l.Schema, l.Table, err)
		}
		texts := map[string]string{}
		for start := 0; start < len(keys); start += lookupBatch {
			end := min(start+lookupBatch, len(keys))
			st, err := ld.SelectLookup(info, l.KeyColumn, l.TextColumn, keys[start:end])
			if err != nil {
				return nil, fmt.Errorf("Nachschlagetabelle %s.%s: %w", l.Schema, l.Table, err)
			}
			got, err := f.Query(ctx, st)
			if err != nil {
				return nil, fmt.Errorf("Nachschlagetabelle %s.%s nicht lesbar: %w", l.Schema, l.Table, err)
			}
			for _, row := range got {
				k := foreignText(row[lookupKeyAlias])
				if k != "" {
					texts[k] = foreignText(row[lookupTextAlias])
				}
			}
		}
		for _, row := range rows {
			k := foreignText(row[l.ForeignColumn])
			if k == "" {
				continue
			}
			text, ok := texts[k]
			if !ok || text == "" {
				name := l.DisplayName() + " " + k
				if !seen[name] {
					seen[name] = true
					missing = append(missing, name)
				}
				delete(row, l.FieldKey())
				continue
			}
			row[l.FieldKey()] = text
		}
	}
	return missing, nil
}

// Spaltennamen der Nachschlage-Abfrage (siehe SelectLookup).
const (
	lookupKeyAlias  = "k"
	lookupTextAlias = "v"
)

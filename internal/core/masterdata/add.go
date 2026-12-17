package masterdata

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Anlegen aus einem Auswahlfeld oder dem Menüband („… hinzufügen“): erst nachsehen, ob es den
// Eintrag schon gibt – dann diesen nehmen statt eine Dublette anzulegen. Schlüssel ist bei
// Herstellern/Lieferanten der Name (ohne Groß-/Kleinschreibung und Leerzeichen, auch der
// Kurzname; eine Partnernummer vergibt das PDH selbst), bei Kostenstellen allein die Nummer.

// Added: Ergebnis des Anlegens.
type Added struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Kind     string `json:"kind,omitempty"` // Partner: manufacturer | supplier | both
	Existing bool   `json:"existing"`       // schon vorhanden, nichts neu angelegt
	Hint     string `json:"hint,omitempty"` // Hinweis, z. B. gleicher Name unter anderer Nummer
}

var (
	ErrNameMissing   = errors.New("Bitte einen Namen eingeben")
	ErrNumberMissing = errors.New("Bitte eine Nummer eingeben")
	ErrTooLong       = errors.New("Der Text ist zu lang.")
	ErrPlaceholder   = errors.New("Das ist kein Name (z. B. „-“, „?“ oder „unbekannt“). Bitte den richtigen Namen eingeben oder das Feld leer lassen.")
	ErrInactive      = errors.New("Den Eintrag gibt es schon, er ist aber ausgeschaltet. Bitte in der Verwaltung wieder einschalten.")
)

func partnerKind(k string) string {
	switch k {
	case "supplier", "both":
		return k
	}
	return "manufacturer"
}

// AddPartner legt einen Hersteller bzw. Lieferanten an oder liefert den vorhandenen mit gleichem Namen.
// Passt die Art nicht (Lieferant gesucht, Eintrag ist nur Hersteller), wird er zu „beides“.
func AddPartner(ctx context.Context, pool *pgxpool.Pool, name, kind, userID string) (*Added, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return nil, ErrNameMissing
	}
	if utf8.RuneCountInString(name) > 200 {
		return nil, ErrTooLong
	}
	kind = partnerKind(kind)
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit ohne Wirkung
	// Platzhalter werden nie ein Eintrag (dieselbe Regel wie die Brücke der Migration 390)
	var placeholder bool
	if err := tx.QueryRow(ctx, `SELECT pdh_master_placeholder($1)`, name).Scan(&placeholder); err != nil {
		return nil, err
	}
	if placeholder {
		return nil, ErrPlaceholder
	}
	// gleichzeitiges Anlegen desselben Namens: nur einer legt an
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pdh_partner_name:' || pdh_master_norm($1), 0))`, name); err != nil {
		return nil, err
	}
	out := &Added{}
	var active bool
	err = tx.QueryRow(ctx, `SELECT id::text, name, kind, active FROM business_partners
		 WHERE merged_into_id IS NULL AND hidden_at IS NULL
		   AND (pdh_master_norm(name) = pdh_master_norm($1) OR (short_name <> '' AND pdh_master_norm(short_name) = pdh_master_norm($1)))
		 ORDER BY (name = $1) DESC, active DESC, created_at LIMIT 1`, name).Scan(&out.ID, &out.Label, &out.Kind, &active)
	switch {
	case err == nil:
		if !active {
			return nil, ErrInactive
		}
		out.Existing = true
		if out.Kind != kind && out.Kind != "both" {
			if _, err := tx.Exec(ctx, `UPDATE business_partners SET kind = 'both', updated_at = NOW() WHERE id = $1::uuid`, out.ID); err != nil {
				return nil, err
			}
			out.Kind = "both"
		}
	case errors.Is(err, pgx.ErrNoRows):
		out.Label, out.Kind = name, kind
		if err := tx.QueryRow(ctx, `INSERT INTO business_partners (name, kind, partner_no, created_by)
			VALUES ($1, $2, 'P-' || (SELECT lpad(v::text, greatest(5, length(v::text)), '0') FROM (SELECT nextval('business_partner_no_seq') AS v) s), $3)
			RETURNING id::text`, name, kind, nullID(userID)).Scan(&out.ID); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// AddCostCenter legt eine Kostenstelle an oder liefert die vorhandene mit gleicher Nummer (bei einer
// zusammengeführten deren Nachfolger). Ein gleicher Name unter anderer Nummer legt trotzdem an und
// steht nur als Hinweis in Added.Hint.
func AddCostCenter(ctx context.Context, pool *pgxpool.Pool, number, name, userID string) (*Added, error) {
	number = strings.TrimSpace(number)
	name = strings.Join(strings.Fields(name), " ")
	if number == "" {
		return nil, ErrNumberMissing
	}
	if name == "" {
		return nil, ErrNameMissing
	}
	if utf8.RuneCountInString(number) > 20 || utf8.RuneCountInString(name) > 255 {
		return nil, ErrTooLong
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit ohne Wirkung
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pdh_cost_center_add', 0))`); err != nil {
		return nil, err
	}
	out := &Added{}
	var active, merged bool
	// Schlüssel ist allein die Nummer; ein gleicher Name unter anderer Nummer ist nur ein Hinweis.
	err = tx.QueryRow(ctx, `SELECT id::text, number || ' – ' || name, active, merged_into_id IS NOT NULL FROM cost_centers
		 WHERE lower(number) = lower($1)
		 ORDER BY (merged_into_id IS NULL) DESC, active DESC LIMIT 1`, number).Scan(&out.ID, &out.Label, &active, &merged)
	switch {
	case err == nil:
		if merged {
			// die Nummer gehört einer zusammengeführten Kostenstelle: deren Nachfolger nehmen
			if err := tx.QueryRow(ctx, `WITH RECURSIVE c AS (
					SELECT id, merged_into_id, 1 AS d FROM cost_centers WHERE id = $1::uuid
					UNION ALL SELECT k.id, k.merged_into_id, c.d + 1 FROM cost_centers k JOIN c ON k.id = c.merged_into_id WHERE c.d < 20)
				SELECT k.id::text, k.number || ' – ' || k.name, k.active FROM c JOIN cost_centers k ON k.id = c.id
				 WHERE c.merged_into_id IS NULL`, out.ID).Scan(&out.ID, &out.Label, &active); err != nil {
				return nil, err
			}
		}
		if !active {
			return nil, ErrInactive
		}
		out.Existing = true
	case errors.Is(err, pgx.ErrNoRows):
		out.Label = number + " – " + name
		var same []string
		if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(number || ' – ' || name ORDER BY number), '{}') FROM (
				SELECT number, name FROM cost_centers
				 WHERE merged_into_id IS NULL AND pdh_master_norm(name) = pdh_master_norm($1)
				 ORDER BY number LIMIT 3) s`, name).Scan(&same); err != nil {
			return nil, err
		}
		if len(same) > 0 {
			out.Hint = "Den Namen gibt es schon unter anderer Nummer: " + strings.Join(same, ", ") + ". Die neue Kostenstelle wurde trotzdem angelegt."
		}
		if err := tx.QueryRow(ctx, `INSERT INTO cost_centers (id, number, name, created_by)
			VALUES (pdh_uuid_v7(), $1, $2, $3) RETURNING id::text`, number, name, userID).Scan(&out.ID); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

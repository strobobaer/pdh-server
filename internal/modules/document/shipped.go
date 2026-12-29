package document

// Mitgelieferte Vorlagen in Hoch- und Querformat (Designer-Umzug Paket 4). Angelegt wird nur, was fehlt, und jede Vorlage nur
// einmal: Ein Merker je Art und Richtung in app_settings verhindert, dass eine umbenannte, ausgeblendete oder gelöschte Vorlage
// beim nächsten Start wiederkommt. Vorhandene Vorlagen und Standards bleiben, wie sie sind.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ShippedNote: Änderungsvermerk der mitgelieferten Vorlagen. Daran, an Revision 1 und am fehlenden Freigeber erkennt der Speicher
// die unveränderte Fassung (Document.AsShipped).
const ShippedNote = "Mitgelieferte Vorlage"

// Shipped: eine mitgelieferte Vorlage. Sie ist freigegeben, aber nicht Standard.
type Shipped struct {
	Kind      Kind
	Landscape bool
	Name      string
	Def       Definition
	SizeKey   string // nur Etiketten: Schlüssel der festen Größe
	Unsure    bool   // nur MissingShipped: vielleicht nie angelegt, weil es schon eine eigene Vorlage gab
}

// Key: Kennung der Vorlage (Art und Richtung) für die Auswahl beim Wiederherstellen.
func (x Shipped) Key() string { return strings.TrimPrefix(x.settingKey(), "forms.shipped.") }

// shippedThere: Es gibt die mitgelieferte Vorlage dieser Art und Richtung noch, auch umbenannt oder weiterbearbeitet. Erkannt
// an der ersten Fassung: freigegeben ohne Person. Übernommene eigene Etikettenvorlagen ($3) sind keine mitgelieferten.
const shippedThere = `SELECT EXISTS (SELECT 1 FROM documents d JOIN document_revisions r ON r.document_id = d.id AND r.rev = 1
	WHERE d.kind = $1 AND d.scope = 'company' AND d.archived_at IS NULL AND r.released_at IS NOT NULL AND r.released_by IS NULL AND r.change_note <> $3
	  AND COALESCE((r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric, false) = $2)`

// shippedTrace: Eine ausgeblendete mitgelieferte Vorlage dieser Art und Richtung liegt noch in der Datenbank.
var shippedTrace = strings.Replace(shippedThere, "d.archived_at IS NULL", "d.archived_at IS NOT NULL", 1)

// Werte des Merkers forms.shipped.*: angelegt oder nicht angelegt, weil es schon eine eigene Vorlage gab. „1“ stammt aus
// Versionen bis 0.82.495 und sagt nicht, welcher der beiden Fälle es war.
const (
	shippedMade = "angelegt"
	shippedOwn  = "eigene"
)

// shippedRival: Als der Merker „1“ entstand, gab es schon eine eigene Vorlage dieser Art und Richtung, und sie ist noch da. Nur dann
// kann es sein, dass die mitgelieferte nie angelegt wurde.
const shippedRival = `SELECT EXISTS (SELECT 1 FROM documents d JOIN document_revisions r ON r.document_id = d.id
	JOIN app_settings a ON a.key = $3 AND d.created_at <= a.updated_at
	WHERE d.kind = $1 AND d.scope = 'company' AND r.released_at IS NOT NULL
	  AND COALESCE((r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric, false) = $2)`

// MissingShipped: die mitgelieferten Vorlagen aus list, die angelegt waren und nicht mehr da sind. Unsure = nicht sicher, ob es
// sie je gab: Der alte Merker „1“ steht auch dort, wo wegen einer eigenen Vorlage nichts angelegt wurde. Ohne eine solche eigene
// Vorlage war es sicher angelegt.
func MissingShipped(ctx context.Context, s Store, list []Shipped) ([]Shipped, error) {
	var out []Shipped
	for _, x := range list {
		missing, unsure, err := shippedMissing(ctx, s.DB, x)
		if err != nil {
			return nil, err
		}
		if missing {
			x.Unsure = unsure
			out = append(out, x)
		}
	}
	return out, nil
}

func shippedMissing(ctx context.Context, q Q, x Shipped) (missing, unsure bool, err error) {
	var mark string
	var there, trace bool
	if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT value FROM app_settings WHERE key = $1), '')`, x.settingKey()).Scan(&mark); err != nil || mark == "" || mark == shippedOwn {
		return false, false, err
	}
	args := []any{string(x.Kind), x.Landscape, LabelImportNote}
	if err := q.QueryRow(ctx, shippedThere, args...).Scan(&there); err != nil || there {
		return false, false, err
	}
	if mark != shippedMade {
		if err := q.QueryRow(ctx, shippedTrace, args...).Scan(&trace); err != nil {
			return false, false, err
		}
		if !trace {
			if err := q.QueryRow(ctx, shippedRival, string(x.Kind), x.Landscape, x.settingKey()).Scan(&unsure); err != nil {
				return false, false, err
			}
		}
	}
	return true, unsure, nil
}

// RestoreShipped legt fehlende mitgelieferte Vorlagen wieder an (nur auf Wunsch einer Person). Vorhandenes bleibt, wie es ist;
// ein vergebener Name bekommt einen Zusatz. Jede Vorlage hat ihre eigene Transaktion samt Merker: Bricht eine ab, bleibt sie
// wiederherstellbar. Liefert, wie viele dieser Aufruf angelegt hat – auch bei einem Fehler.
func RestoreShipped(ctx context.Context, s Store, list []Shipped, today time.Time) (int, error) {
	n := 0
	var errs []error
	for _, x := range list {
		made, err := restoreShipped(ctx, s, x, today)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", x.Name, err))
		} else if made {
			n++
		}
	}
	return n, errors.Join(errs...)
}

func restoreShipped(ctx context.Context, s Store, x Shipped, today time.Time) (bool, error) {
	tx, err := s.beginShipped(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// unter der Sperre neu geprüft: Ein zweiter Klick oder der andere Server kann schneller gewesen sein
	if missing, _, err := shippedMissing(ctx, tx, x); err != nil || !missing {
		return false, err
	}
	if err := s.createShipped(ctx, tx, x, today); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE app_settings SET value = $2 WHERE key = $1`, x.settingKey(), shippedMade); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (x Shipped) settingKey() string {
	return "forms.shipped." + string(x.Kind) + "." + map[bool]string{false: "P", true: "L"}[x.Landscape]
}

// ShippedTemplates: die mitgelieferten Vorlagen der Protokolle, Scheine, Ausfüllformulare und des Schichtplans. Mails haben kein
// Format, Folien gibt es nur quer; Etiketten kommen aus dem Etiketten-Designer (internal/web/label_shipped.go).
func ShippedTemplates() []Shipped {
	var out []Shipped
	for _, k := range Kinds() {
		info := kinds[k]
		if IsLabel(k) || IsLetterhead(k) || info.Class == ClassMail {
			continue
		}
		def, ok := StartDefinition(k)
		if !ok {
			continue
		}
		for _, f := range []Format{A4Portrait, FormatA4Landscape} {
			name := info.Label + " – Hochformat"
			if f.Orientation == "L" {
				name = info.Label + " – Querformat"
			}
			out = append(out, Shipped{Kind: k, Landscape: f.Orientation == "L", Name: name, Def: Reformat(def, f)})
		}
	}
	return out
}

// EnsureShipped legt die Vorlagen an, die fehlen. Vorhanden ist eine Art in einer Richtung, sobald es dafür eine freigegebene,
// nicht ausgeblendete Firmenvorlage gibt. Wiederholbar und gleichzeitig ausführbar; ein Fehler bei einer Vorlage hält die anderen
// nicht auf.
func EnsureShipped(ctx context.Context, s Store, list []Shipped, today time.Time) error {
	var errs []error
	for _, x := range list {
		if err := ensureShipped(ctx, s, x, today); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", x.Name, err))
		}
	}
	return errors.Join(errs...)
}

func ensureShipped(ctx context.Context, s Store, x Shipped, today time.Time) error {
	var done bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_settings WHERE key = $1)`, x.settingKey()).Scan(&done); err != nil || done {
		return err
	}
	tx, err := s.beginShipped(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Der Merker entsteht in derselben Transaktion wie die Vorlage; wer hier keine Zeile anlegt, kam zu spät.
	tag, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING`, x.settingKey(), shippedMade)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.kind = $1 AND d.scope = 'company' AND d.archived_at IS NULL
		  AND COALESCE((r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric, false) = $2)`, string(x.Kind), x.Landscape).Scan(&exists); err != nil {
		return err
	}
	if exists {
		_, err = tx.Exec(ctx, `UPDATE app_settings SET value = $2 WHERE key = $1`, x.settingKey(), shippedOwn)
	} else {
		err = s.createShipped(ctx, tx, x, today)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// beginShipped: Transaktion unter der gemeinsamen Sperre – mitgelieferte Vorlagen entstehen immer nacheinander.
func (s Store) beginShipped(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-ensure-shipped'))`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}

func (s Store) createShipped(ctx context.Context, tx pgx.Tx, x Shipped, today time.Time) error {
	name := x.Name
	for i := 2; ; i++ { // der Name kann schon vergeben sein, auch an eine ausgeblendete Vorlage oder einen Entwurf
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE kind = $1 AND scope = 'company' AND lower(name) = lower($2))`,
			string(x.Kind), name).Scan(&taken); err != nil {
			return err
		}
		if !taken {
			break
		}
		name = fmt.Sprintf("%s (mitgeliefert %d)", x.Name, i)
	}
	d := &Document{Kind: string(x.Kind), Name: name, Scope: ScopeCompany}
	if err := s.CreateReleased(ctx, tx, d, x.Def, ShippedNote, Actor{Name: "System"}, today); err != nil {
		return err
	}
	if x.SizeKey == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE documents SET size_key = $2 WHERE id = $1::uuid`, d.ID, x.SizeKey)
	return err
}

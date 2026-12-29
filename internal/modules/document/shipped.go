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
	restore   bool   // von Hand wiederherstellen (RestoreShipped): eigene Vorlagen derselben Art zählen nicht als vorhanden
}

// Key: Kennung der Vorlage (Art und Richtung) für die Auswahl beim Wiederherstellen.
func (x Shipped) Key() string { return strings.TrimPrefix(x.settingKey(), "forms.shipped.") }

// shippedThere: Es gibt die mitgelieferte Vorlage dieser Art und Richtung noch, auch umbenannt oder weiterbearbeitet. Erkannt
// an der ersten Fassung: freigegeben ohne Person. Übernommene eigene Etikettenvorlagen ($3) sind keine mitgelieferten.
const shippedThere = `SELECT EXISTS (SELECT 1 FROM documents d JOIN document_revisions r ON r.document_id = d.id AND r.rev = 1
	WHERE d.kind = $1 AND d.scope = 'company' AND d.archived_at IS NULL AND r.released_at IS NOT NULL AND r.released_by IS NULL AND r.change_note <> $3
	  AND COALESCE((r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric, false) = $2)`

// MissingShipped: die mitgelieferten Vorlagen aus list, die schon einmal angelegt waren und nicht mehr da sind.
func MissingShipped(ctx context.Context, s Store, list []Shipped) ([]Shipped, error) {
	var out []Shipped
	for _, x := range list {
		var marked, there bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_settings WHERE key = $1)`, x.settingKey()).Scan(&marked); err != nil {
			return nil, err
		}
		if err := s.DB.QueryRow(ctx, shippedThere, string(x.Kind), x.Landscape, LabelImportNote).Scan(&there); err != nil {
			return nil, err
		}
		if marked && !there {
			out = append(out, x)
		}
	}
	return out, nil
}

// RestoreShipped legt fehlende mitgelieferte Vorlagen wieder an (nur auf Wunsch einer Person): Der Merker fällt, EnsureShipped
// legt an. Vorhandenes bleibt, wie es ist; ein vergebener Name bekommt einen Zusatz. Liefert, wie viele dazugekommen sind.
func RestoreShipped(ctx context.Context, s Store, list []Shipped, today time.Time) (int, error) {
	missing, err := MissingShipped(ctx, s, list)
	if err != nil || len(missing) == 0 {
		return 0, err
	}
	for i := range missing {
		missing[i].restore = true
		if _, err := s.DB.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, missing[i].settingKey()); err != nil {
			return 0, err
		}
	}
	err = EnsureShipped(ctx, s, missing, today)
	left, lerr := MissingShipped(ctx, s, missing)
	return len(missing) - len(left), errors.Join(err, lerr)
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
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-ensure-shipped'))`); err != nil {
		return err
	}
	// Der Merker entsteht in derselben Transaktion wie die Vorlage; wer hier keine Zeile anlegt, kam zu spät.
	tag, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO NOTHING`, x.settingKey())
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	var exists bool
	there, args := `SELECT EXISTS (SELECT 1 FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.kind = $1 AND d.scope = 'company' AND d.archived_at IS NULL
		  AND COALESCE((r.definition->'format'->>'w')::numeric > (r.definition->'format'->>'h')::numeric, false) = $2)`, []any{string(x.Kind), x.Landscape}
	if x.restore {
		there, args = shippedThere, append(args, LabelImportNote)
	}
	if err := tx.QueryRow(ctx, there, args...).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if err := s.createShipped(ctx, tx, x, today); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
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

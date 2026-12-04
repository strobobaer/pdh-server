package extsync

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Kennungen im Feldsatz (0.82.104): Anlage, Anlagenteil, Kategorie, Stillstandsgrund und
// Rüstgrund sind im PDH Kennungen, das Fremdsystem liefert Nummern oder Namen. Vorrang hat
// die Zuordnungsliste des Profils. Steht der Wert nicht darin, gilt bei den Katalogen
// (Kategorie, Gründe) ein Name, den es dort genau einmal gibt; Anlagen nur über die Liste.
// Alles andere entfällt mit einem Hinweis – nie geht ein Text als Kennung in die
// Datenbank.

var (
	refUUID   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	refNumber = regexp.MustCompile(`^[0-9]+$`)
)

// refCatalogs: Tabelle (mit Bedingung) je Art der Zuordnungsliste; byName: auch Namen zählen.
var refCatalogs = map[string]struct {
	from   string
	byName bool
}{
	KindAsset:          {from: `infrastructure WHERE true`},
	KindAssetPart:      {from: `infrastructure WHERE true`},
	KindCategory:       {from: `categories WHERE active`, byName: true},
	KindDowntimeReason: {from: `downtime_reasons WHERE active`, byName: true},
	KindSetupReason:    {from: `setup_reasons WHERE active AND grp = 'setup'`, byName: true},
}

// CatalogID sucht raw im Katalog der Art: eine Kennung, die es gibt, oder ein Name, der
// genau einmal vorkommt (ohne Groß/Klein; eine reine Nummer ist nie ein Name). "" = keiner.
func (s *Store) CatalogID(ctx context.Context, kind, raw string) (string, error) {
	c, ok := refCatalogs[kind]
	raw = strings.TrimSpace(raw)
	if !ok || raw == "" {
		return "", nil
	}
	var sql string
	switch {
	case refUUID.MatchString(raw):
		sql = `SELECT COALESCE(min(id::text), '') FROM ` + c.from + ` AND id = $1::text::uuid`
	case c.byName && !refNumber.MatchString(raw):
		sql = `SELECT CASE WHEN count(*) = 1 THEN min(id::text) ELSE '' END FROM ` + c.from + ` AND lower(btrim(name)) = lower($1::text)`
	default:
		return "", nil
	}
	var id string
	if err := s.db.QueryRow(ctx, sql, raw).Scan(&id); err != nil {
		return "", fmt.Errorf("abgleich: %s nachschlagen: %w", MapKindLabel(kind), err)
	}
	return id, nil
}

// ErrRefDefault: der Vorgabewert eines Kennungsfelds ist im PDH nicht (eindeutig) zu finden
// – im Unterschied zu einem Fehler der Datenbank beim Prüfen.
var ErrRefDefault = errors.New("Vorgabewert unbekannt")

type refDefaultError struct{ msg string }

func (e *refDefaultError) Error() string        { return e.msg }
func (e *refDefaultError) Is(target error) bool { return target == ErrRefDefault }

// CheckRefDefault prüft einen Vorgabewert v des Kennungsfelds f beim Speichern: eine
// Nummer der Zuordnungsliste des Profils, eine Kennung oder ein eindeutiger Name aus dem
// Katalog. Andere Felder: immer in Ordnung. Unbekannt: ErrRefDefault.
func (s *Store) CheckRefDefault(ctx context.Context, profileID string, f PDHField, v string) error {
	if f.Kind != fieldKindRef || strings.TrimSpace(v) == "" {
		return nil
	}
	if profileID != "" {
		targets, err := s.MapTargets(ctx, profileID)
		if err != nil {
			return err
		}
		if targets[f.RefKind][strings.TrimSpace(v)].ID != "" {
			return nil
		}
	}
	id, err := s.CatalogID(ctx, f.RefKind, v)
	if err != nil || id != "" {
		return err
	}
	how := "bitte den genauen Namen eintragen"
	if !refCatalogs[f.RefKind].byName {
		how = "bitte eine Nummer aus der Zuordnungsliste oder die Kennung eintragen"
	}
	return &refDefaultError{fmt.Sprintf("Vorgabewert für %s: „%s“ gibt es im PDH nicht oder mehrfach – %s", f.Label, strings.TrimSpace(v), how)}
}

// catalogID wie Store.CatalogID, je Lauf nur einmal je Wert gefragt.
func (r *inboundRun) catalogID(ctx context.Context, kind, raw string) (string, error) {
	if r.in == nil || r.in.Store == nil {
		return "", nil
	}
	key := kind + ":" + raw
	if id, ok := r.refIDs[key]; ok {
		return id, nil
	}
	id, err := r.in.Store.CatalogID(ctx, kind, raw)
	if err != nil {
		return "", err
	}
	if r.refIDs == nil {
		r.refIDs = map[string]string{}
	}
	r.refIDs[key] = id
	return id, nil
}

// refMissing: Hinweis zu einem Wert ohne Zuordnung, einmal je Lauf.
func (r *inboundRun) refMissing(f PDHField, raw string) {
	key := "ref:" + f.RefKind + ":" + raw
	if r.lookupMissing[key] {
		return
	}
	r.lookupMissing[key] = true
	label := MapKindLabel(f.RefKind)
	what := fmt.Sprintf("%s: Nummer %s ist nicht zugeordnet", label, raw)
	if !refNumber.MatchString(raw) {
		what = fmt.Sprintf("%s „%s“ ist nicht zugeordnet", label, raw)
	}
	if isTimeKind(r.curTarget) && (f.RefKind == KindAsset || f.RefKind == KindAssetPart || f.RefKind == KindSetupReason) {
		// Pflicht bei Rüstzeit und Stillstand: die Zeile wartet (kindRequired).
		r.hint("ref", what+" – die Zeile wird erst angelegt, wenn sie zugeordnet ist")
		return
	}
	r.hint("ref", what+" – die Meldung kommt ohne "+label)
}

// resolveDefaults löst die Vorgabewerte der Kennungsfelder auf (complete setzt sie ein,
// wenn das Feld nicht zugeordnet ist). Ein unbekannter Wert entfällt mit Hinweis.
func (r *inboundRun) resolveDefaults(ctx context.Context) error {
	r.refDefaults = map[string]string{}
	for _, fs := range append([][]PDHField{r.baseFields}, r.allFields()...) {
		for _, f := range fs {
			raw := strings.TrimSpace(r.p.Defaults[f.Key])
			if f.Kind != fieldKindRef || raw == "" {
				continue
			}
			if _, done := r.refDefaults[f.Key]; done {
				continue
			}
			id := r.mapTargets[f.RefKind][raw].ID
			if id == "" {
				var err error
				if id, err = r.catalogID(ctx, f.RefKind, raw); err != nil {
					return err
				}
			}
			r.refDefaults[f.Key] = id
			if id == "" {
				r.hint("ref", fmt.Sprintf("Vorgabewert für %s „%s“ gibt es im PDH nicht (oder mehrfach) – er entfällt", f.Label, raw))
			}
		}
	}
	return nil
}

func (r *inboundRun) allFields() [][]PDHField {
	var out [][]PDHField
	for _, k := range TargetKinds {
		if fs := r.fieldsByTarget[k]; fs != nil {
			out = append(out, fs)
		}
	}
	return out
}

// fieldDBError: Fehler beim Schreiben eines Felds für das Protokoll – ohne den Text der
// Datenbank, wenn sie den Wert abgelehnt hat (Datenfehler 22…, Regel verletzt 23…).
func fieldDBError(fields []PDHField, key string, err error) error {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || !strings.HasPrefix(pe.Code, "22") && !strings.HasPrefix(pe.Code, "23") {
		return err
	}
	label := key
	if f, ok := fieldIndex(fields)[key]; ok {
		label = f.Label
	}
	return fmt.Errorf("Wert für Feld ‚%s‘ passt nicht und wurde nicht übernommen (Fehler %s)", label, pe.Code)
}

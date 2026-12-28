package energie

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Vorschläge für Fassungen (Copilot, internal/web/energy_copilot.go): prüfen,
// ohne zu schreiben, und beim Übernehmen erkennen, dass sich seither etwas
// geändert hat.

// Stand ist ein Fingerabdruck: Meter für die Messstelle mit allen Fassungen,
// Refs für die Messstellen, die die neue Formel nennt, samt allen, auf denen
// diese aufbauen. Enthalten ist, was das Ergebnis ändert (Art, Einheit, Faktor,
// Quelle, aktiv, Fassungen). Die geltende Formel allein zählt nicht mit – sie
// wechselt um Mitternacht planmäßig.
type Stand struct{ Meter, Refs string }

func fingerprint(parts []string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// describe nennt alles an der Messstelle, was in den Stand gehört.
func (r *meterRow) describe() string {
	parts := []string{r.id, r.key, r.kind, r.unit, fmt.Sprint(r.factor), r.mapping, fmt.Sprint(r.active)}
	for _, v := range r.vers {
		parts = append(parts, fmt.Sprintf("%s|%s|%d|%s", v.id, sqlDay(v.validFrom), v.createdAt.UnixMicro(), v.formula))
	}
	if len(r.vers) == 0 {
		parts = append(parts, r.formula)
	}
	return strings.Join(parts, "\x01")
}

// standOf bildet den Stand der Messstelle cur für die neue Formel src.
func standOf(rows []meterRow, cur *meterRow, src string) Stand {
	byKey := make(map[string]*meterRow, len(rows))
	for i := range rows {
		byKey[rows[i].key] = &rows[i]
	}
	// alle Bezüge, auch mittelbare; die Messstelle selbst steckt schon in Meter
	seen := map[string]bool{cur.key: true}
	var list []string
	for queue := refsOf([]string{src}); len(queue) > 0; {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		r := byKey[k]
		if r == nil {
			list = append(list, k)
			continue
		}
		list = append(list, r.describe())
		fs := []string{r.formula}
		if len(r.vers) > 0 {
			fs = fs[:0]
			for _, v := range r.vers {
				fs = append(fs, v.formula)
			}
		}
		queue = append(queue, refsOf(fs)...)
	}
	sort.Strings(list)
	return Stand{Meter: fingerprint([]string{cur.infra, cur.describe()}), Refs: fingerprint(list)}
}

// Stands liefert den jetzigen Stand zu jeder Eingabe (leer, wenn es die
// Messstelle nicht gibt). In einer Transaktion (WithTx) bleiben die Messstellen
// danach bis zu ihrem Ende gesperrt: Niemand sonst kann sie dazwischen ändern.
func (s *Store) Stands(ctx context.Context, in []VersionInput) ([]Stand, error) {
	tx, err := s.q().Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := lockAndLoad(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make([]Stand, len(in))
	for i, x := range in {
		if cur := findMeter(rows, x.MeterID); cur != nil {
			out[i] = standOf(rows, cur, strings.TrimSpace(x.Formula))
		}
	}
	return out, tx.Commit(ctx)
}

// VersionCheck: Ergebnis einer Prüfung ohne Speichern.
type VersionCheck struct {
	OldFormula string    // geänderte Fassung bzw. die Formel, die an dem Tag bisher gälte
	OldFrom    time.Time // „gültig ab“ dazu (leer ohne Fassung)
	NextFrom   *time.Time
	Unchanged  bool
	Stand      Stand
}

// CheckVersion prüft eine geplante Fassung wie SaveVersion, schreibt aber
// nichts. Ein Datum bis heute ist ErrPastDate, auch mit Recalc.
func (s *Store) CheckVersion(ctx context.Context, in VersionInput) (VersionCheck, error) {
	in.Recalc = false
	res, info, err := s.saveVersion(ctx, in, "", true)
	if err != nil {
		return VersionCheck{}, err
	}
	return VersionCheck{OldFormula: info.old.formula, OldFrom: info.old.validFrom, NextFrom: info.nextFrom,
		Unchanged: res.Unchanged, Stand: info.stand}, nil
}

// PlannedVersions liefert alle geplanten Fassungen je Messstelle, nach Tag.
func (s *Store) PlannedVersions(ctx context.Context) (map[string][]Version, error) {
	rows, err := s.q().Query(ctx, `SELECT id::text, meter_id::text, valid_from, formula FROM energy_formula_versions
		WHERE valid_from > $1::date ORDER BY meter_id, valid_from, created_at, id`, sqlDay(s.today()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Version{}
	for rows.Next() {
		v := Version{Status: StatusPlanned}
		if err := rows.Scan(&v.ID, &v.MeterID, &v.ValidFrom, &v.Formula); err != nil {
			return nil, err
		}
		v.ValidFrom = asDay(v.ValidFrom)
		out[v.MeterID] = append(out[v.MeterID], v)
	}
	return out, rows.Err()
}

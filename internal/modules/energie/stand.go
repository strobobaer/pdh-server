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
// Refs für die Messstellen, die die neue Formel nennt. Die geltende Formel
// allein zählt nicht mit – sie wechselt um Mitternacht planmäßig.
type Stand struct{ Meter, Refs string }

func fingerprint(parts []string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// standOf bildet den Stand der Messstelle cur für die neue Formel src.
func standOf(rows []meterRow, cur *meterRow, src string) Stand {
	parts := []string{cur.id, cur.key, cur.kind, cur.infra}
	for _, v := range cur.vers {
		parts = append(parts, fmt.Sprintf("%s|%s|%d|%s", v.id, sqlDay(v.validFrom), v.createdAt.UnixMicro(), v.formula))
	}
	byKey := make(map[string]*meterRow, len(rows))
	for i := range rows {
		byKey[rows[i].key] = &rows[i]
	}
	refs := refsOf([]string{src})
	sort.Strings(refs)
	var list []string
	for _, k := range refs {
		if r := byKey[k]; r != nil {
			list = append(list, k+"|"+r.id+"|"+r.kind)
		} else {
			list = append(list, k+"|")
		}
	}
	return Stand{Meter: fingerprint(parts), Refs: fingerprint(list)}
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
	rows, err := s.DB.Query(ctx, `SELECT id::text, meter_id::text, valid_from, formula FROM energy_formula_versions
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

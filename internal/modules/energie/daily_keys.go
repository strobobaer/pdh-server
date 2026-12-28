package energie

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"
)

// Kennungen der Tagesdateien (equipment_export_keys): je Gerät und Größe eine, überall dieselbe. Beim ersten Lauf
// wird der Vorschlag aus dem Gerätenamen vergeben und hängt danach nicht mehr am Namen. Eindeutig – ohne
// Groß/Klein – untereinander, gegen die Messstellen-IDs (beide landen im selben Energiemanagement) und gegen
// Kennungen, die in noch aufbewahrten Dateien zu einem anderen Gerät gehören.

const dailyKeyLock = `SELECT pg_advisory_xact_lock(hashtext('equipment_export_keys'))`

// DailyKeyError: Fehler beim Ändern einer Kennung, zum Anzeigen.
type DailyKeyError struct{ Msg string }

func (e *DailyKeyError) Error() string { return e.Msg }

var translit = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "Ae", "Ö", "Oe", "Ü", "Ue", "ß", "ss")

// dailyKeyBase: Gerätename als Kennung – Umlaute ausgeschrieben, sonst nur Buchstaben, Ziffern und „-“.
func dailyKeyBase(name string) string {
	var sb strings.Builder
	dash := false
	for _, r := range norm.NFD.String(translit.Replace(norm.NFC.String(name))) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if dash && sb.Len() > 0 {
				sb.WriteByte('-')
			}
			dash = false
			sb.WriteRune(r)
		default:
			dash = true
		}
	}
	s := sb.String()
	if s == "" {
		s = "Geraet"
	}
	if len(s) > 50 { // Platz für Zähler und Endung
		s = strings.TrimRight(s[:50], "-")
	}
	return s
}

func dailySuffix(size string) string {
	for _, s := range DailySizes {
		if s.Key == size {
			return s.Suffix
		}
	}
	return ""
}

type dailyKeys struct {
	stored map[string]string          // Gerät|Größe → vergebene Kennung
	taken  map[string]map[string]bool // Kennung (klein) → Inhaber; meterOwner für Messstellen-IDs
}

const meterOwner = "messstelle"

func (k dailyKeys) take(key, owner string) {
	key = strings.ToLower(key)
	if k.taken[key] == nil {
		k.taken[key] = map[string]bool{}
	}
	k.taken[key][owner] = true
}

// free: Die Kennung gehört niemandem außer owner.
func (k dailyKeys) free(key, owner string) bool {
	for o := range k.taken[strings.ToLower(key)] {
		if o != owner {
			return false
		}
	}
	return true
}

func loadDailyKeys(ctx context.Context, q Querier) (dailyKeys, error) {
	k := dailyKeys{stored: map[string]string{}, taken: map[string]map[string]bool{}}
	rows, err := q.Query(ctx, `SELECT 'k', infrastructure_id::text || '|' || size, export_key FROM equipment_export_keys
		UNION ALL (SELECT DISTINCT 'l', infrastructure_id::text || '|' || size, export_key FROM energy_export_lines)
		UNION ALL SELECT 'm', '', meter_key FROM energy_meters`)
	if err != nil {
		return k, err
	}
	defer rows.Close()
	for rows.Next() {
		var src, owner, key string
		if err := rows.Scan(&src, &owner, &key); err != nil {
			return k, err
		}
		switch src {
		case "k":
			k.stored[owner] = key
		case "m":
			owner = meterOwner
		}
		k.take(key, owner)
	}
	return k, rows.Err()
}

// fill setzt vergebene Kennungen ein und schlägt für die übrigen eine vor (je Gerät derselbe Stamm).
func (k dailyKeys) fill(meters []DailyMeter) []DailyMeter {
	out := append([]DailyMeter(nil), meters...)
	open := map[string][]int{}
	var order []string
	for i := range out {
		m := &out[i]
		if m.Key = k.stored[m.Owner()]; m.Key != "" {
			m.Proposed = false
			continue
		}
		m.Proposed = true
		if open[m.InfraID] == nil {
			order = append(order, m.InfraID)
		}
		open[m.InfraID] = append(open[m.InfraID], i)
	}
	sort.Slice(order, func(i, j int) bool { // gleiche Namen: immer dieselbe Reihenfolge
		a, b := out[open[order[i]][0]], out[open[order[j]][0]]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.InfraID < b.InfraID
	})
	for _, id := range order {
		base := dailyKeyBase(out[open[id][0]].Name)
		for n := 1; ; n++ {
			stem, ok := base, true
			if n > 1 {
				stem = fmt.Sprintf("%s-%d", base, n)
			}
			for _, i := range open[id] {
				ok = ok && k.free(stem+dailySuffix(out[i].Size), out[i].Owner())
			}
			if !ok {
				continue
			}
			for _, i := range open[id] {
				out[i].Key = stem + dailySuffix(out[i].Size)
				k.take(out[i].Key, out[i].Owner())
			}
			break
		}
	}
	return out
}

// DailyKeys: die Größen mit ihrer Kennung oder einem Vorschlag; ändert nichts.
func (s *Store) DailyKeys(ctx context.Context, meters []DailyMeter) ([]DailyMeter, error) {
	k, err := loadDailyKeys(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	return k.fill(meters), nil
}

// assignDailyKeys vergibt fehlende Kennungen und liefert die Größen mit ihrer Kennung. Bis zum Ende der
// Transaktion ändert niemand sonst eine Kennung.
func assignDailyKeys(ctx context.Context, tx pgx.Tx, meters []DailyMeter) ([]DailyMeter, error) {
	if _, err := tx.Exec(ctx, dailyKeyLock); err != nil {
		return nil, err
	}
	k, err := loadDailyKeys(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := k.fill(meters)
	for i := range out {
		if !out[i].Proposed {
			continue
		}
		if err := putDailyKey(ctx, tx, out[i], ""); err != nil {
			return nil, err
		}
		out[i].Proposed = false
	}
	return out, nil
}

func putDailyKey(ctx context.Context, tx pgx.Tx, m DailyMeter, userID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO equipment_export_keys (infrastructure_id, size, export_key, updated_by)
		VALUES ($1::uuid, $2, $3, NULLIF($4, '')::uuid)`, m.InfraID, m.Size, m.Key, userID)
	return err
}

// SaveDailyKeys ändert Kennungen. keys: DailyMeter.Owner → neue Kennung; andere Größen als die aus source (gefragt
// in derselben Transaktion) werden abgewiesen.
// Alles oder nichts; zwei Kennungen tauschen geht, solange sie noch in keiner Datei stehen. Liefert die Zahl der
// geänderten Kennungen.
func (s *Store) SaveDailyKeys(ctx context.Context, source DailySource, keys map[string]string, userID string) (int, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	meters, err := source(ctx, tx)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, dailyKeyLock); err != nil {
		return 0, err
	}
	k, err := loadDailyKeys(ctx, tx)
	if err != nil {
		return 0, err
	}
	known := map[string]DailyMeter{}
	for _, m := range meters {
		known[m.Owner()] = m
	}
	var change []DailyMeter
	for o, key := range keys {
		o = strings.ToLower(o)
		m, ok := known[o]
		if !ok {
			return 0, &DailyKeyError{"Dieses Gerät gehört nicht zu diesem Export. Bitte die Seite neu laden."}
		}
		if key = strings.TrimSpace(key); !validKey(key) {
			return 0, &DailyKeyError{m.Name + ": Die Kennung muss 1 bis 64 Zeichen lang sein und darf kein [, ], ;, \" und keinen Zeilenumbruch enthalten."}
		}
		if key == k.stored[o] {
			continue
		}
		if strings.ContainsRune("=+-@", rune(key[0])) { // Tabellenprogramme lesen das als Formel
			return 0, &DailyKeyError{m.Name + ": Die Kennung darf nicht mit =, +, - oder @ beginnen."}
		}
		m.Key = key
		change = append(change, m)
	}
	if len(change) == 0 {
		return 0, nil
	}
	sort.Slice(change, func(i, j int) bool { return change[i].Owner() < change[j].Owner() })
	var infra, size []string
	for _, m := range change {
		infra, size = append(infra, m.InfraID), append(size, m.Size)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM equipment_export_keys k USING unnest($1::text[]::uuid[], $2::text[]) AS x(i, s)
		WHERE k.infrastructure_id = x.i AND k.size = x.s`, infra, size); err != nil {
		return 0, err
	}
	if k, err = loadDailyKeys(ctx, tx); err != nil {
		return 0, err
	}
	for _, m := range change {
		if !k.free(m.Key, m.Owner()) {
			return 0, &DailyKeyError{fmt.Sprintf("Die Kennung „%s“ ist schon vergeben: an ein anderes Gerät, eine Messstelle oder in einer noch vorhandenen Datei.", m.Key)}
		}
		k.take(m.Key, m.Owner())
		if err := putDailyKey(ctx, tx, m, userID); err != nil {
			return 0, err
		}
	}
	return len(change), tx.Commit(ctx)
}

// dailyKeyTaken: ErrKeyTaken, wenn die neue Messstellen-ID schon einem Gerät der Tagesdateien gehört. Sperrt bis
// zum Ende der Transaktion.
func dailyKeyTaken(ctx context.Context, tx pgx.Tx, key string) error {
	if _, err := tx.Exec(ctx, dailyKeyLock); err != nil {
		return err
	}
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM equipment_export_keys WHERE lower(export_key) = lower($1))
		OR EXISTS (SELECT 1 FROM energy_export_lines WHERE lower(export_key) = lower($1))`, key).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrKeyTaken
	}
	return nil
}

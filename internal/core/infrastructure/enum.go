package infrastructure

import (
	"io/fs"
	"regexp"
	"sort"
	"strings"
)

var (
	enumCreateRe = regexp.MustCompile(`(?is)CREATE TYPE infra_type AS ENUM \(([^)]*)\)`)
	enumAddRe    = regexp.MustCompile(`(?i)ALTER TYPE infra_type ADD VALUE IF NOT EXISTS '([a-z_]+)'`)
	enumValueRe  = regexp.MustCompile(`'([a-z_]+)'`)
)

// EnumValuesFromMigrations liest alle Werte des Enums infra_type aus den
// *.up.sql-Dateien (CREATE TYPE und ALTER TYPE … ADD VALUE), nach Dateiname
// geordnet und ohne Doppelte. Nur für Tests (zwei Pakete, deshalb hier); Aufruf mit pdh.Migrations().
func EnumValuesFromMigrations(migrations fs.FS) ([]string, error) {
	files, err := fs.Glob(migrations, "*.up.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.ToLower(v)
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, f := range files {
		b, err := fs.ReadFile(migrations, f)
		if err != nil {
			return nil, err
		}
		src := string(b)
		for _, m := range enumCreateRe.FindAllStringSubmatch(src, -1) {
			for _, v := range enumValueRe.FindAllStringSubmatch(m[1], -1) {
				add(v[1])
			}
		}
		for _, m := range enumAddRe.FindAllStringSubmatch(src, -1) {
			add(m[1])
		}
	}
	return out, nil
}
package attachments

// Verweisprüfung für das Aufräumen: Nennt irgendein Text der Datenbank die Datei oder die Kennung eines Anhangs?

import (
	"context"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

var slashesRe = regexp.MustCompile(`/{2,}`)

// NormPath: gespeicherter Pfad in einer Schreibweise – „/“ statt „\“, ohne Vorsatz „/“, „uploads/“ oder „/uploads/“.
func NormPath(f string) string {
	f = strings.TrimPrefix(slashesRe.ReplaceAllString(strings.ReplaceAll(f, `\`, "/"), "/"), "/")
	if len(f) > len(UploadDir) && strings.EqualFold(f[:len(UploadDir)+1], UploadDir+"/") {
		f = f[len(UploadDir)+1:]
	}
	if f == "" {
		return ""
	}
	return path.Clean(f)
}

// NormPathSQL: NormPath als SQL-Ausdruck über col.
func NormPathSQL(col string) string {
	return `regexp_replace(regexp_replace(replace(` + col + `, E'\\', '/'), '/{2,}', '/', 'g'), '^/?(uploads/)?', '', 'i')`
}

// LinkNeedle: das längste Stück des Dateinamens, das in jeder Schreibweise gleich aussieht – roh, URL-kodiert (auch mit
// „+“), in HTML und in JSON, mit zusammengesetzten oder zerlegten Umlauten. Kleingeschrieben. „“ = kein brauchbares Stück.
func LinkNeedle(file string) string {
	best, run := "", []rune{}
	end := func() {
		if len(run) > len(best) {
			best = string(run)
		}
		run = run[:0]
	}
	for _, c := range path.Base(NormPath(file)) {
		switch {
		case c < 128 && (unicode.IsLetter(c) || unicode.IsDigit(c) || c == '.' || c == '-' || c == '_'):
			run = append(run, c)
		case unicode.Is(unicode.Mn, c) && len(run) > 0: // zerlegter Umlaut: der Buchstabe davor gehört dazu
			run = run[:len(run)-1]
			end()
		default:
			end()
		}
	}
	end()
	if len(best) < 4 {
		return ""
	}
	return strings.ToLower(best)
}

// LinkTarget: ein Anhang, nach dem gesucht wird.
type LinkTarget struct{ ID, Path string }

// Querier: Verbindung, Pool oder Transaktion.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// CleanupFilesTable merkt sich Dateien schon gelöschter Einträge; sie zählt nicht als Verweis.
const CleanupFilesTable = "attachment_cleanup_files"

// linkColumnsSQL: alle Spalten, in denen ein Verweis stehen kann – aus dem Schema selbst, damit neue Tabellen und Spalten
// ohne Zutun dazugehören. Texte, JSON und Textlisten; dazu Kennungen, die auf Anhänge zeigen.
const linkColumnsSQL = `SELECT c.relname, a.attname, t.typcategory = 'S' OR t.typname IN ('json', 'jsonb', '_text', '_varchar', '_json', '_jsonb') AS txt
	FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_type t ON t.oid = a.atttypid
	WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p') AND NOT c.relispartition AND a.attnum > 0 AND NOT a.attisdropped
	  AND c.relname <> '` + CleanupFilesTable + `' AND NOT (c.relname = 'attachments' AND a.attname IN ('filename', 'filepath', 'ref_type'))
	  AND (t.typcategory = 'S' OR t.typname IN ('json', 'jsonb', '_text', '_varchar', '_json', '_jsonb')
		OR (t.typname IN ('uuid', '_uuid') AND (a.attname ~ 'attachment' OR EXISTS (SELECT 1 FROM pg_constraint k
			WHERE k.conrelid = c.oid AND k.confrelid = 'attachments'::regclass AND a.attnum = ANY(k.conkey)))))
	ORDER BY c.relname, a.attnum`

const linkArgsMax = 80 // Spalten je concat_ws (höchstens 100 Argumente)

var (
	uuidRe  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-`)
	digitRe = regexp.MustCompile(`[0-9]{12}`)
)

// needleShape: grobes Muster, das auf jeden Text mit n passt. Wenige gemeinsame Muster statt hunderter einzelner: Ein
// langes „a|b|c…“ kostet Postgres je Zeile ein Vielfaches (gemessen an einer Million Verlaufszeilen).
func needleShape(n string) string {
	switch {
	case uuidRe.MatchString(n):
		return `[0-9a-f]{8}-[0-9a-f]{4}-`
	case digitRe.MatchString(n):
		return `[0-9]{12}`
	}
	return regexp.QuoteMeta(n[max(0, len(n)-5):])
}

// Linked: welche dieser Anhänge (nach Kennung) nennt noch jemand? Gesucht wird in allen Spalten aus linkColumnsSQL, für
// alle Anhänge zusammen mit einem Durchgang je Tabelle. Lieber einer zu viel: Ein gleich lautender Dateiname genügt.
// In Dateien und Binärspalten (PDF, Bilder) sucht das PDH nicht. Der Verlauf (record_history) nennt Kennungen und Namen
// auch ohne Verweis; dort zählt nur ein Text mit einer Adresse.
func Linked(ctx context.Context, q Querier, targets []LinkTarget) (map[string]bool, error) {
	out := map[string]bool{}
	byNeedle := map[string][]string{}
	for _, t := range targets {
		id := strings.ToLower(t.ID)
		byNeedle[id] = append(byNeedle[id], t.ID)
		switch n := LinkNeedle(t.Path); {
		case t.Path == "":
		case n == "":
			out[t.ID] = true
		default:
			byNeedle[n] = append(byNeedle[n], t.ID)
		}
	}
	if len(targets) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, linkColumnsSQL)
	if err != nil {
		return nil, err
	}
	type column struct {
		Table, Name string
		Text        bool
	}
	cols, err := pgx.CollectRows(rows, pgx.RowToStructByPos[column])
	if err != nil {
		return nil, err
	}
	needles := make([]string, 0, len(byNeedle))
	shapes := map[string]bool{}
	for n := range byNeedle {
		needles = append(needles, n)
		shapes[needleShape(n)] = true
	}
	pattern := strings.Join(slices.Sorted(maps.Keys(shapes)), "|")
	for i := 0; i < len(cols); {
		table := cols[i].Table
		var args []string
		for ; i < len(cols) && cols[i].Table == table && len(args) < linkArgsMax; i++ {
			args = append(args, pgx.Identifier{cols[i].Name}.Sanitize())
		}
		where := ""
		if table == "record_history" {
			where = `(strpos(s.x, 'uploads') > 0 OR strpos(s.x, '/attachments/') > 0) AND `
		}
		// Das Muster siebt je Zeile einmal vor (needleShape), erst dann wird einzeln verglichen.
		rows, err := q.Query(ctx, `SELECT DISTINCT n FROM (SELECT lower(concat_ws(E'\n', `+strings.Join(args, ", ")+`)) AS x FROM `+
			pgx.Identifier{"public", table}.Sanitize()+` OFFSET 0) s CROSS JOIN LATERAL unnest($1::text[]) n
			WHERE `+where+`s.x ~ $2 AND strpos(s.x, n) > 0`, pgx.QueryExecModeExec, needles, pattern)
		if err != nil {
			return nil, err
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		for _, n := range found {
			for _, id := range byNeedle[n] {
				out[id] = true
			}
		}
	}
	return out, nil
}

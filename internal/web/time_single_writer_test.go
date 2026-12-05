package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// sqlTableRe: Tabellenname mit optionalem Schema und optionalen Anführungszeichen.
const sqlTableRe = `("?public"?\.)?"?`

// sqlWriteRe erkennt Schreiben auf die Tabelle: INSERT INTO, UPDATE [ONLY], DELETE FROM, MERGE INTO, COPY.
func sqlWriteRe(table string) *regexp.Regexp {
	return regexp.MustCompile(`(?is)\b(INSERT\s+INTO|UPDATE(\s+ONLY)?|DELETE\s+FROM|MERGE\s+INTO|COPY)\s+` + sqlTableRe + table + `\b`)
}

// scanGoSources liefert je Go-Datei (ohne Tests) unter internal, cmd und pkg den Pfad relativ zur Projektwurzel
// und den Inhalt – für die Wächter, die Schreibstellen im Quelltext suchen.
func scanGoSources(t *testing.T, visit func(rel string, src []byte)) {
	t.Helper()
	for _, root := range []string{"../../internal", "../../cmd", "../../pkg"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			visit(strings.TrimPrefix(filepath.ToSlash(path), "../../"), b)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Zeitbuchungen schreibt nur das Paket internal/core/timecheck (Writer) – dort entstehen Prüfung, Sperrreihenfolge
// und die Regel „eine Person, eine laufende Sache“. Jede andere Schreibstelle würde sie umgehen.
//
// Begründete Ausnahmen (keine Einträge, sie treffen das Suchmuster nicht oder liegen außerhalb der Wurzeln):
//   - internal/core/recmove setzt beim Umwandeln eines Vorgangs nur ref_type/ref_id um; der Tabellenname kommt als
//     Wert aus tables.go (kein Treffer) und der Auslöser für Überschneidungen bleibt unberührt.
//   - pkg/database/migrations.go nennt time_entries nur als Tabellennamen in einer Liste.
//   - internal/web/backup.go (Wiederherstellen einer Sicherung) kopiert alle Tabellen mit abgeschalteten Auslösern (COPY, Tabellenname aus einer Liste,\n//     kein Treffer): ein in sich stimmiger gesicherter Stand ersetzt den Bestand, TRUNCATE/ALTER sperren die Tabellen ohnehin ganz.\n//   - deploy/lab (Lasttest-Werkzeug, räumt seine Testdaten auf) liegt außerhalb der gescannten Wurzeln.
func TestTimeEntriesSingleWriter(t *testing.T) {
	re := sqlWriteRe("time_entries")
	const allowedDir = "internal/core/timecheck/"
	seen := 0
	scanGoSources(t, func(rel string, src []byte) {
		if !re.Match(src) {
			return
		}
		if strings.HasPrefix(rel, allowedDir) {
			seen++
			return
		}
		t.Errorf("%s schreibt time_entries selbst – Zeitbuchungen nur über internal/core/timecheck (Writer), sonst fehlen Prüfung und Sperrreihenfolge", rel)
	})
	if seen == 0 {
		t.Errorf("keine Schreibstelle in %s gefunden – stimmt das Suchmuster noch?", allowedDir)
	}
}

// Arbeitssitzungen (work_sessions) beginnen nur am Terminal (terminal_zeit.go, zeitWorkStart).
func TestWorkSessionsStartOnlyAtTerminal(t *testing.T) {
	re := regexp.MustCompile(`(?is)\b(INSERT\s+INTO|MERGE\s+INTO|COPY)\s+` + sqlTableRe + `work_sessions\b`)
	const allowed = "internal/web/terminal_zeit.go"
	seen := 0
	scanGoSources(t, func(rel string, src []byte) {
		if !re.Match(src) {
			return
		}
		if rel == allowed {
			seen++
			return
		}
		t.Errorf("%s legt Arbeitssitzungen an – sie beginnen nur am Terminal (%s)", rel, allowed)
	})
	if seen != 1 {
		t.Errorf("erwartet die Anlage in %s, gefunden in %d Dateien – stimmt das Suchmuster noch?", allowed, seen)
	}
}

// Wer work_sessions schreibt (INSERT, UPDATE, DELETE, MERGE, COPY), steht hier fest – Datei und Zahl der Stellen.
// Alle diese Stellen nehmen vorher die Sperre der Person (timecheck.Lock) und erst dann die Zeile: attendance.go in
// attWorkChange, terminal_zeit.go über workStopTx/zeitWorkStart (Aufrufer sperren zuerst). Kommt eine Stelle dazu
// (auch in diesen Dateien), muss die Sperrreihenfolge geprüft und die Zahl hier angepasst werden.
//
// Bekannte Schreibstelle ohne Personensperre (trifft das Muster nicht, Tabellen aus tables.go): internal/core/recmove
// (recmove.go:1022, tables.go:73–74) hängt beim Umwandeln eines Vorgangs ref_id in time_entries und danach in
// work_sessions um, ohne die Person zu sperren – gegenläufig zu attWorkChange (attendance.go:843: erst Sitzung, dann
// Zeitbuchung). Offener Punkt: Personen sortiert sperren, bevor recmove Zeitbuchungen und Sitzungen umhängt.
// Das Wiederherstellen einer Sicherung (internal/web/backup.go) ist wie bei time_entries ausgenommen.
func TestWorkSessionsWriteSites(t *testing.T) {
	re := sqlWriteRe("work_sessions")
	allowed := map[string]int{
		"internal/web/attendance.go":    3,
		"internal/web/terminal_zeit.go": 4,
	}
	found := map[string]int{}
	scanGoSources(t, func(rel string, src []byte) {
		if n := len(re.FindAll(src, -1)); n > 0 {
			found[rel] = n
		}
	})
	for rel, n := range found {
		want, ok := allowed[rel]
		switch {
		case !ok:
			t.Errorf("%s schreibt work_sessions (%d Stellen) – neue Schreibstelle: erst timecheck.Lock der Person, dann die Zeile; danach hier eintragen", rel, n)
		case n != want:
			t.Errorf("%s hat %d Schreibstellen auf work_sessions, erwartet %d – Sperrreihenfolge prüfen (erst timecheck.Lock der Person, dann die Zeile) und die Zahl hier anpassen", rel, n, want)
		}
	}
	for rel := range allowed {
		if found[rel] == 0 {
			t.Errorf("%s: keine Schreibstelle auf work_sessions gefunden – stimmt das Suchmuster noch?", rel)
		}
	}
}

package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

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
//   - deploy/lab (Lasttest-Werkzeug, räumt seine Testdaten auf) liegt außerhalb der gescannten Wurzeln.
func TestTimeEntriesSingleWriter(t *testing.T) {
	re := regexp.MustCompile(`(?is)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+time_entries\b`)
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
	re := regexp.MustCompile(`(?is)INSERT\s+INTO\s+work_sessions\b`)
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

// Wer work_sessions schreibt (INSERT, UPDATE, DELETE), steht hier fest. Alle Stellen nehmen vorher die Sperre der
// Person (timecheck.Lock) und erst dann die Zeile: attendance.go in attWorkChange, terminal_zeit.go über
// workStopTx/zeitWorkStart (Aufrufer sperren zuerst). Eine neue Schreibstelle muss diese Reihenfolge einhalten
// und hier eingetragen werden.
func TestWorkSessionsWriteSites(t *testing.T) {
	re := regexp.MustCompile(`(?is)\b(INSERT\s+INTO|UPDATE|DELETE\s+FROM)\s+work_sessions\b`)
	allowed := map[string]bool{
		"internal/web/attendance.go":    true,
		"internal/web/terminal_zeit.go": true,
	}
	seen := 0
	scanGoSources(t, func(rel string, src []byte) {
		if !re.Match(src) {
			return
		}
		if allowed[rel] {
			seen++
			return
		}
		t.Errorf("%s schreibt work_sessions – neue Schreibstelle: erst timecheck.Lock der Person, dann die Zeile; danach hier eintragen", rel)
	})
	if seen != len(allowed) {
		t.Errorf("erwartet die Schreibstellen in %d Dateien, gefunden in %d – stimmt das Suchmuster noch?", len(allowed), seen)
	}
}

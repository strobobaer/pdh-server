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

// sqlSepRe: Zwischenraum in SQL – Leerzeichen, Zeilenumbrüche, /* … */- und -- …-Kommentare.
const sqlSepRe = `(?:\s|/\*.*?\*/|--[^\n]*\n)+`

// sqlWriteRe erkennt Schreiben auf die Tabelle: INSERT INTO, UPDATE [ONLY], DELETE FROM, MERGE INTO, COPY – auch mit
// Kommentaren und Zeilenumbrüchen zwischen den Wörtern.
func sqlWriteRe(table string) *regexp.Regexp {
	return regexp.MustCompile(`(?is)\b(INSERT` + sqlSepRe + `INTO|UPDATE(` + sqlSepRe + `ONLY)?|DELETE` + sqlSepRe + `FROM|MERGE` + sqlSepRe + `INTO|COPY)` +
		sqlSepRe + sqlTableRe + table + `\b`)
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
//     Wert aus tables.go (kein Treffer) und der Auslöser für Überschneidungen bleibt unberührt. Die Personen sperrt
//     es vorher wie jede Schreibstelle (lockPeople, geprüft in TestWorkSessionsWriteSites).
//   - pkg/database/migrations.go nennt time_entries nur als Tabellennamen in einer Liste.
//   - internal/web/backup.go (Wiederherstellen einer Sicherung) kopiert alle Tabellen mit abgeschalteten Auslösern (COPY, Tabellenname aus einer Liste,
//     kein Treffer): ein in sich stimmiger gesicherter Stand ersetzt den Bestand, TRUNCATE/ALTER sperren die Tabellen ohnehin ganz.
//   - deploy/lab (Lasttest-Werkzeug, räumt seine Testdaten auf) liegt außerhalb der gescannten Wurzeln.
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
	re := regexp.MustCompile(`(?is)\b(INSERT` + sqlSepRe + `INTO|MERGE` + sqlSepRe + `INTO|COPY)` + sqlSepRe + sqlTableRe + `work_sessions\b`)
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
// internal/core/recmove hängt beim Umwandeln eines Vorgangs ref_id in time_entries und work_sessions um (trifft das
// Muster nicht, Tabellen aus tables.go). Auch dort zuerst die Personen, aufsteigend und jede einmal (lockPeople in
// convertMove), dann die Zeilen – das prüft dieser Test am Quelltext, TestRecmoveLockOrder am Verhalten.
// Das Wiederherstellen einer Sicherung (internal/web/backup.go) ist wie bei time_entries ausgenommen.
func TestWorkSessionsWriteSites(t *testing.T) {
	recmoveLocksPeople(t)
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

// recmoveLocksPeople: convertMove sperrt die Personen (lockPeople → timecheck.Lock), bevor es etwas umhängt (m.run).
func recmoveLocksPeople(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile("../../internal/core/recmove/recmove.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	body := regexp.MustCompile(`(?s)\nfunc convertMove\(.*?\n}\r?\n`).FindString(src) // Arbeitskopie unter Windows mit CRLF
	lock, run := strings.Index(body, "lockPeople(ctx, tx, s)"), strings.Index(body, "m.run(ctx)")
	if body == "" || run < 0 {
		t.Fatal("internal/core/recmove/recmove.go: convertMove mit m.run nicht gefunden – stimmt das Suchmuster noch?")
	}
	if lock < 0 || lock > run {
		t.Error("internal/core/recmove: convertMove hängt Zeitbuchungen und Sitzungen um, ohne vorher die Personen zu sperren (lockPeople)")
	}
	if !regexp.MustCompile(`(?s)\nfunc lockPeople\(.*?timecheck\.Lock\(ctx, tx, `).MatchString(src) {
		t.Error("internal/core/recmove: lockPeople sperrt nicht über timecheck.Lock")
	}
}

// F15 (C5.w4): Das Suchmuster der Wächter erkennt Schreiben auch mit Kommentaren und Zeilenumbrüchen zwischen
// Schlüsselwort und Tabellenname – sonst ließe sich die eine Schreibstelle unbemerkt umgehen.
func TestSQLWriteRePatterns(t *testing.T) {
	re := sqlWriteRe("time_entries")
	for _, q := range []string{
		"UPDATE time_entries SET x = 1",
		"update\n\t\ttime_entries set",
		"UPDATE /* still */ time_entries SET",
		"UPDATE -- Kommentar\n  time_entries SET",
		"UPDATE ONLY /* a */ public.time_entries SET",
		"DELETE /* b */ FROM\n-- c\ntime_entries WHERE",
		"INSERT -- x\nINTO \"time_entries\" (id)",
		"MERGE INTO /**/time_entries t",
		"COPY\n/* y */ time_entries FROM STDIN",
	} {
		if !re.MatchString(q) {
			t.Errorf("nicht erkannt: %q", q)
		}
	}
	for _, q := range []string{
		"SELECT * FROM time_entries",
		"UPDATE time_entries_archive SET",
		"UPDATE work_sessions SET -- time_entries",
	} {
		if re.MatchString(q) {
			t.Errorf("fälschlich erkannt: %q", q)
		}
	}
}

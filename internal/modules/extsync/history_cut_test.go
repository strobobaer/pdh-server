package extsync

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTruncateHistory(t *testing.T) {
	const (
		a    = "01.12.2026 08:00 Anna Muster: erste Lösung"
		b    = "02.12.2026 09:00 Ben Muster: zweite Lösung"
		c    = "03.12.2026 10:00 Cem Muster: dritte Lösung"
		all  = a + "\n\n" + b + "\n\n" + c
		hint = "[Älteres gekürzt]\n\n"
	)
	n := utf8.RuneCountInString
	d := &mssqlDialect{}
	col := func(max int) Column { return Column{Type: "nvarchar", MaxLen: max} }
	long := "04.12.2026 11:00 Dora Muster: " + strings.Repeat("sehr lange Lösung ", 20)
	for _, x := range []struct {
		name, in string
		max      int
		want     string
	}{
		{"passt", all, n(all), all},
		{"ohne Höchstlänge", all, 0, all},
		{"ältester fällt weg", all, n(all) - 1, hint + b + "\n\n" + c},
		{"genau passend", all, n(hint + b + "\n\n" + c), hint + b + "\n\n" + c},
		{"nur der neueste", all, n(hint+b+"\n\n"+c) - 1, hint + c},
		{"kurzer Hinweis", all, n(c) + 2, "… " + c},
		{"ohne Platz für den Hinweis", all, n(c), c},
		{"neuester allein zu lang", a + "\n\n" + long, 100, string([]rune(hint + long)[:100])},
		{"sehr schmale Spalte", a + "\n\n" + long, 30, string([]rune(long)[:30])},
		{"nur ein Eintrag", long, 100, string([]rune(long)[:100])},
		{"Text ohne Kopf", "Zeile eins\n\nZeile zwei", 10, "Zeile eins"},
		{"erster Eintrag von Hand", "von Hand eingetragen\n\n" + c, n(hint + c), hint + c},
	} {
		got := truncateHistory(d, col(x.max), x.in)
		if got != x.want {
			t.Errorf("%s: %q, erwartet %q", x.name, got, x.want)
		}
		if again := truncateHistory(d, col(x.max), got); again != got {
			t.Errorf("%s: zweites Kürzen ändert: %q", x.name, again)
		}
	}
	// nvarchar zählt UTF-16-Einheiten: ein Emoji belegt zwei.
	in := a + "\n\n" + c + " 😀"
	if got := truncateHistory(d, col(n(hint+c+" 😀")), in); got == hint+c+" 😀" {
		t.Errorf("Maß der Datenbankart nicht beachtet: %q", got)
	}
}

// Der Lösungskommentar behält das Neueste, andere Kommentare werden wie bisher gekürzt;
// beide Formen (und die bisherige) gelten beim Einlesen als selbst geschrieben.
func TestHistoryCommentCut(t *testing.T) {
	const (
		a = "01.12.2026 08:00 Anna Muster: erste Lösung"
		b = "02.12.2026 09:00 Ben Muster: zweite Lösung"
	)
	d := &mssqlDialect{}
	child := &TableInfo{Columns: []Column{{Name: "Text", Type: "nvarchar", MaxLen: 70}, {Name: "Nr", Type: "int"}}}
	ct := &CommentTable{FKColumn: "Nr", TextColumn: "Text"}
	full := a + "\n\n" + b
	newest := "[Älteres gekürzt]\n\n" + b
	old := string([]rune(full)[:70])
	for resolving, want := range map[bool]string{true: newest, false: old} {
		v := commentValues(d, child, ct, "1", full, "", time.Now(), time.UTC, resolving)
		if v["Text"] != want {
			t.Errorf("Lösung %v: %q, erwartet %q", resolving, v["Text"], want)
		}
	}
	for _, x := range []string{newest, old, full} {
		if !sentByPDH(d, &child.Columns[0], x, []string{full}) {
			t.Errorf("nicht als eigener Kommentar erkannt: %q", x)
		}
	}
}

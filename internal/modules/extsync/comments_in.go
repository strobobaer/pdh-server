package extsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Kommentare aus dem Fremdsystem einlesen (Entwurf 3.7):
//
//   - Gelesen wird JE SEITE mit EINER Abfrage für alle Nummern der Seite
//     (Foreign.Query über Dialect.SelectComments), nie eine je Zeile.
//   - Jeder Kommentar kommt genau einmal herein. Den Schlüssel bilden die
//     Spalten des Primärschlüssels bzw. des ersten eindeutigen Schlüssels der
//     Kommentartabelle; hat sie keinen, ein Prüfwert aus Text, Verfasser und
//     Zeit.
//   - Kommentare ohne Text werden übergangen (leere Zeilen im Fremdsystem).
//   - Verfasser und Zeit kommen mit, soweit die Kommentartabelle sie hat.

// ImportedComment ist ein Kommentar aus dem Fremdsystem.
type ImportedComment struct {
	// Key ist der Schlüssel im Fremdsystem (siehe CommentKey).
	Key string
	// ForeignKey ist die Nummer der Meldung (Fremdschlüssel der Kommentarzeile).
	ForeignKey string
	Text       string
	// Author ist der Verfasser, wie er im Fremdsystem steht (leer = unbekannt).
	Author string
	// At ist die Zeit des Kommentars (AtOK false = keine lesbare Zeit).
	At   time.Time
	AtOK bool
}

// CommentRows baut aus den gelesenen Zeilen die Kommentare einer Seite. Die
// Funktion ist rein (keine Datenbank), damit sie prüfbar bleibt.
func CommentRows(child *TableInfo, ct *CommentTable, loc *time.Location, rows []map[string]any) []ImportedComment {
	if child == nil || ct == nil || len(rows) == 0 {
		return nil
	}
	out := make([]ImportedComment, 0, len(rows))
	for _, row := range rows {
		text := strings.TrimSpace(foreignText(row[ct.TextColumn]))
		if text == "" {
			continue // leere Zeile im Fremdsystem
		}
		c := ImportedComment{
			ForeignKey: strings.TrimSpace(foreignText(row[ct.FKColumn])),
			Text:       text,
		}
		if ct.AuthorColumn != "" {
			c.Author = strings.TrimSpace(foreignText(row[ct.AuthorColumn]))
		}
		if ct.TimeColumn != "" {
			if tm, ok := createdTime(row[ct.TimeColumn], false, loc); ok {
				c.At, c.AtOK = tm, true
			}
		}
		c.Key = CommentKey(child, row, c)
		out = append(out, c)
	}
	return out
}

// CommentKey bildet den Schlüssel eines Kommentars: die Schlüsselspalten der
// Kommentartabelle (als Textfeld, wie EncodeKey es für Verknüpfungen tut),
// sonst einen Prüfwert aus Text, Verfasser und Zeit. Beides ist stabil, weil es
// allein aus den Werten des Kommentars entsteht.
func CommentKey(child *TableInfo, row map[string]any, c ImportedComment) string {
	for _, cols := range child.UniqueKeys {
		vals := make([]string, 0, len(cols))
		complete := len(cols) > 0
		for _, col := range cols {
			v := strings.TrimSpace(foreignText(row[col]))
			if v == "" {
				complete = false
				break
			}
			vals = append(vals, v)
		}
		if complete {
			return EncodeKey(vals)
		}
	}
	at := ""
	if c.AtOK {
		at = c.At.UTC().Format(time.RFC3339Nano)
	}
	sum := sha256.Sum256([]byte(c.Text + "\x1f" + c.Author + "\x1f" + at))
	return "pruefwert:" + hex.EncodeToString(sum[:])
}

// ReadComments liest die Kommentare zu den Nummern einer Seite (eine Abfrage).
// loc ist der Ort, in dem zonenlose Zeiten gelesen werden (Profil-Zeitzone).
func ReadComments(ctx context.Context, f Foreign, d Dialect, child *TableInfo, ct *CommentTable, keys []string, loc *time.Location) ([]ImportedComment, error) {
	if f == nil || d == nil || child == nil || ct == nil || len(keys) == 0 {
		return nil, nil
	}
	st, err := d.SelectComments(child, ct, keys)
	if err != nil {
		return nil, err
	}
	rows, err := f.Query(ctx, st)
	if err != nil {
		return nil, err
	}
	return CommentRows(child, ct, loc, rows), nil
}

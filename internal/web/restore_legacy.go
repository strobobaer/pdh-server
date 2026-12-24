package web

import (
	"archive/zip"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"slices"

	"github.com/jackc/pgx/v5"
)

// droppedColumn: eine Spalte, die eine Migration entfernt und deren Inhalt sie (oder eine davor) übernimmt.
type droppedColumn struct {
	table, column, def string
	removedBy          int      // Migration, die die Spalte entfernt
	replacedBy         []string // Tabellen, in die der Inhalt wandert
}

var droppedColumns = []droppedColumn{
	// Die Karten-ID am Benutzer wandert als Hash in user_cards (Migrationen 429 und 435).
	{table: "users", column: "rfid_uid", def: "text", removedBy: 435, replacedBy: []string{"user_cards"}},
}

// reviveDroppedColumns legt für eine ältere Sicherung die entfallenen Spalten in der laufenden Transaktion wieder an.
// Beim erneuten Anwenden der neueren Migrationen wird der Inhalt übernommen und die Spalte wieder entfernt. Zurück
// kommen die Nachfolge-Tabellen, die zusätzlich zu leeren sind: die Sicherung kennt sie noch nicht, ihr heutiger
// Inhalt gehört nicht zum gesicherten Stand.
func reviveDroppedColumns(ctx context.Context, tx pgx.Tx, zr *zip.Reader, tables []string, schema int) ([]string, error) {
	var empty []string
	for _, d := range droppedColumns {
		if schema >= d.removedBy || !slices.Contains(tables, d.table) {
			continue
		}
		f := zipEntry(zr, "db/"+d.table+".csv")
		if f == nil {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		header, err := csv.NewReader(io.LimitReader(rc, 1<<20)).Read()
		rc.Close()
		if err != nil || !slices.Contains(header, d.column) {
			continue // leere Tabelle oder ohne die Spalte: copyTableFromZip entscheidet
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s`,
			pgx.Identifier{d.table}.Sanitize(), pgx.Identifier{d.column}.Sanitize(), d.def)); err != nil {
			return nil, fmt.Errorf("spalte %s.%s: %w", d.table, d.column, err)
		}
		for _, t := range d.replacedBy {
			cur, err := tableColumns(ctx, tx, t)
			if err != nil {
				return nil, err
			}
			if len(cur) > 0 && !slices.Contains(tables, t) {
				empty = append(empty, t)
			}
		}
	}
	return empty, nil
}

package recmove

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrNeverDelete: der Vorgang hat Zeit- oder Materialbuchungen und wird nie gelöscht.
var ErrNeverDelete = errors.New("recmove: Vorgang hat Zeit- oder Materialbuchungen")

// ErrLinkedDelete: an dem Vorgang hängen Zeilen anderer Module (Alarmzustand, Prüfauftrag …).
var ErrLinkedDelete = errors.New("recmove: Vorgang ist mit einem anderen Modul verknüpft")

// Deleted: was DeleteRecord entfernt hat.
type Deleted struct {
	Rows        map[string]int // Tabelle → Zahl der gelöschten Zeilen (DelRows und der Vorgang selbst)
	Attachments []string       // Dateipfade der gelöschten Anhänge, nach dem Festschreiben zu löschen
}

// fkApplies: gehört die Fremdschlüssel-Spalte zu dieser Art? (Die Spalten zeigen nur auf Tickets bzw. Störungen.)
func fkApplies(kind, column string) bool {
	switch kind {
	case KindTicket:
		return strings.Contains(column, "ticket")
	case KindFault:
		return strings.Contains(column, "fault")
	}
	return false
}

// polyType: Typwert der Art in der polymorphen Tabelle.
func polyType(p polyRef, kind string) string {
	if p.SyncKind {
		return kind
	}
	return histRef(kind)
}

func recordTable(kind string) string {
	switch kind {
	case KindTicket:
		return "tickets"
	case KindFault:
		return "faults"
	case KindSetup, KindClean:
		return "setup_times"
	case KindDowntime:
		return "downtimes"
	}
	return ""
}

// DeleteRecord entfernt einen Vorgang (kind: ticket, fault, setup, clean, downtime) samt der DelRows-Bezüge
// und der Weiterleitungen in record_moved in tx. Gibt es DelNever-Zeilen (Zeit, Material), kommt
// ErrNeverDelete, bei DelBlock-Zeilen ErrLinkedDelete – dann ist nichts entfernt. Verknüpfungen des Abgleichs
// (DelCaller) und abhängige Vorgänge (DelSetNull) behandelt der Aufrufer vorher.
func DeleteRecord(ctx context.Context, tx pgx.Tx, kind, id string) (Deleted, error) {
	res := Deleted{Rows: map[string]int{}}
	table := recordTable(kind)
	if table == "" || !uuidRe.MatchString(id) {
		return res, fmt.Errorf("löschen: unbekannte Art oder Kennung")
	}
	if err := Blockers(ctx, tx, kind, id); err != nil {
		return res, err
	}
	// 2. Dateipfade der Anhänge merken.
	rows, err := tx.Query(ctx, `SELECT filepath FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, histRef(kind), id)
	if err != nil {
		return res, fmt.Errorf("löschen: anhänge: %w", err)
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return res, err
		}
		res.Attachments = append(res.Attachments, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	// 3. Zeilen der polymorphen Bezüge.
	for _, p := range polyRefs {
		if p.OnDelete != DelRows {
			continue
		}
		if (p.Table == "record_field_sets" || p.Table == "record_field_values") && fieldModule(kind) == "" {
			continue
		}
		tag, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE %s::text = $1 AND %s = $2::uuid`, p.Table, p.TypeCol, p.IDCol), polyType(p, kind), id)
		if err != nil {
			return res, fmt.Errorf("löschen: %s: %w", p.Table, err)
		}
		if n := int(tag.RowsAffected()); n > 0 {
			res.Rows[p.Table] += n
		}
	}
	// 4. Weiterleitungen nach dem Umwandeln.
	tag, err := tx.Exec(ctx, `DELETE FROM record_moved WHERE old_id = $1::uuid OR new_id = $1::uuid`, id)
	if err != nil {
		return res, fmt.Errorf("löschen: record_moved: %w", err)
	}
	if n := int(tag.RowsAffected()); n > 0 {
		res.Rows["record_moved"] += n
	}
	// 5. Der Vorgang selbst.
	tag, err = tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = $1::uuid`, table), id)
	if err != nil {
		return res, fmt.Errorf("löschen: %s: %w", table, err)
	}
	res.Rows[table] += int(tag.RowsAffected())
	return res, nil
}

// Blockers prüft, ob ein Vorgang gelöscht werden darf: ErrNeverDelete bei Zeit- oder Materialbuchungen
// (auch Reservierungen, deren Lagerbewegung festgeschrieben bleibt), ErrLinkedDelete bei Zeilen anderer Module,
// sonst nil. Liest nur.
func Blockers(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, kind, id string) error {
	count := func(sql string, args ...any) (int, error) {
		var n int
		err := q.QueryRow(ctx, sql, args...).Scan(&n)
		return n, err
	}
	// 1. Bezüge, die das Löschen verbieten.
	for _, f := range fkRefs {
		if (f.OnDelete != DelNever && f.OnDelete != DelBlock) || !fkApplies(kind, f.Column) {
			continue
		}
		n, err := count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s = $1::uuid`, f.Table, f.Column), id)
		if err != nil {
			return fmt.Errorf("löschen: %s.%s: %w", f.Table, f.Column, err)
		}
		if n > 0 {
			return refuse(f.OnDelete)
		}
	}
	for _, p := range polyRefs {
		if p.OnDelete != DelNever && p.OnDelete != DelBlock {
			continue
		}
		n, err := count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s::text = $1 AND %s = $2::uuid`, p.Table, p.TypeCol, p.IDCol), polyType(p, kind), id)
		if err != nil {
			return fmt.Errorf("löschen: %s: %w", p.Table, err)
		}
		if n > 0 {
			return refuse(p.OnDelete)
		}
	}
	return nil
}

func refuse(behaviour string) error {
	if behaviour == DelNever {
		return ErrNeverDelete
	}
	return ErrLinkedDelete
}

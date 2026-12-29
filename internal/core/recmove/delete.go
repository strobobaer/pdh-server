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
	return DeleteRecordWith(ctx, tx, kind, id, DeleteOptions{})
}

// DeleteOptions: Abweichungen für Wege, die das selbst regeln (IT-Assets samt Vorgängen löschen, core/itdelete).
type DeleteOptions struct {
	Ignore map[string]bool // „Tabelle.Spalte“: Zeilen dort halten den Vorgang nicht fest
	Keep   map[string]bool // Tabelle: ihre Zeilen bleiben stehen (sonst DelRows)
}

// DeleteRecordWith ist DeleteRecord mit Abweichungen.
func DeleteRecordWith(ctx context.Context, tx pgx.Tx, kind, id string, o DeleteOptions) (Deleted, error) {
	res := Deleted{Rows: map[string]int{}}
	table := recordTable(kind)
	if table == "" || !uuidRe.MatchString(id) {
		return res, fmt.Errorf("löschen: unbekannte Art oder Kennung")
	}
	if err := blockers(ctx, tx, kind, id, o.Ignore); err != nil {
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
	// 3. und 4. Zeilen der polymorphen Bezüge und Weiterleitungen – eine Fahrt zur Datenbank für alle.
	batch := &pgx.Batch{}
	var names []string
	for _, p := range polyRefs {
		if p.OnDelete != DelRows || o.Keep[p.Table] {
			continue
		}
		if (p.Table == "record_field_sets" || p.Table == "record_field_values") && fieldModule(kind) == "" {
			continue
		}
		batch.Queue(fmt.Sprintf(`DELETE FROM %s WHERE %s::text = $1 AND %s = $2::uuid`, p.Table, p.TypeCol, p.IDCol), polyType(p, kind), id)
		names = append(names, p.Table)
	}
	batch.Queue(`DELETE FROM record_moved WHERE old_id = $1::uuid OR new_id = $1::uuid`, id)
	names = append(names, "record_moved")
	br := tx.SendBatch(ctx, batch)
	for _, name := range names {
		tag, err := br.Exec()
		if err != nil {
			_ = br.Close()
			return res, fmt.Errorf("löschen: %s: %w", name, err)
		}
		if n := int(tag.RowsAffected()); n > 0 {
			res.Rows[name] += n
		}
	}
	if err := br.Close(); err != nil {
		return res, fmt.Errorf("löschen: %w", err)
	}
	// Kurz vor dem Löschen noch einmal prüfen: Zeit und Material schreiben ohne die Zeilensperre des
	// Vorgangs, zwischen erster Prüfung und Löschen kann eine Buchung dazugekommen sein.
	if err := blockers(ctx, tx, kind, id, o.Ignore); err != nil {
		return res, err
	}
	// 5. Der Vorgang selbst.
	tag, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE id = $1::uuid`, table), id)
	if err != nil {
		return res, fmt.Errorf("löschen: %s: %w", table, err)
	}
	res.Rows[table] += int(tag.RowsAffected())
	return res, nil
}

// Blockers prüft, ob ein Vorgang gelöscht werden darf: ErrNeverDelete bei Zeit- oder Materialbuchungen
// (auch Reservierungen, deren Lagerbewegung festgeschrieben bleibt), ErrLinkedDelete bei Zeilen anderer Module,
// sonst nil. Liest nur.
func Blockers(ctx context.Context, q rowQuerier, kind, id string) error {
	return blockers(ctx, q, kind, id, nil)
}

func blockers(ctx context.Context, q rowQuerier, kind, id string, ignore map[string]bool) error {
	// Alle Zählungen in einer Abfrage (eine Fahrt zur Datenbank); die Reihenfolge entscheidet,
	// welcher Grund zuerst genannt wird.
	var parts, behaviours []string
	for _, f := range fkRefs {
		if (f.OnDelete != DelNever && f.OnDelete != DelBlock) || !fkApplies(kind, f.Column) || ignore[f.Table+"."+f.Column] {
			continue
		}
		parts = append(parts, fmt.Sprintf(`(SELECT count(*) FROM %s WHERE %s = $3::uuid)`, f.Table, f.Column))
		behaviours = append(behaviours, f.OnDelete)
	}
	for _, p := range polyRefs {
		if (p.OnDelete != DelNever && p.OnDelete != DelBlock) || ignore[p.Table+"."+p.IDCol] {
			continue
		}
		typeParam := "$1"
		if p.SyncKind {
			typeParam = "$2"
		}
		parts = append(parts, fmt.Sprintf(`(SELECT count(*) FROM %s WHERE %s::text = %s::text AND %s = $3::uuid)`, p.Table, p.TypeCol, typeParam, p.IDCol))
		behaviours = append(behaviours, p.OnDelete)
	}
	if len(parts) == 0 {
		return nil
	}
	counts := make([]int, len(parts))
	dest := make([]any, len(parts)+1)
	for i := range counts {
		dest[i] = &counts[i]
	}
	var echo string // $1 und $2 immer verwenden, auch wenn keine Zeile sie braucht (sonst ist ihr Typ unbestimmt)
	dest[len(parts)] = &echo
	if err := q.QueryRow(ctx, `SELECT `+strings.Join(parts, ", ")+`, $1::text || $2::text`, histRef(kind), kind, id).Scan(dest...); err != nil {
		return fmt.Errorf("löschen: prüfen: %w", err)
	}
	for i, n := range counts {
		if n > 0 {
			return refuse(behaviours[i])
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

// DropRows löscht die DelRows-Zeilen eines Vorgangs, den DeleteRecord nicht kennt (Aufgabe, Wartungsauftrag) – ohne
// Anhänge (attachments.DeleteRecordRows) und ohne die Tabellen in keep. Die Kennungen sind überall eindeutig, deshalb zählt
// jede Zeile mit dieser Kennung, gleich unter welcher Art sie steht.
func DropRows(ctx context.Context, tx pgx.Tx, id string, keep map[string]bool) error {
	for _, p := range polyRefs {
		if p.OnDelete != DelRows || p.Table == "attachments" || keep[p.Table] {
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+p.Table+` WHERE `+p.IDCol+` = $1::uuid`, id); err != nil {
			return fmt.Errorf("löschen: %s: %w", p.Table, err)
		}
	}
	return nil
}

// BlocksKind: gehört der Bezug „Tabelle.Spalte“ (BlockRefs) zu dieser Art?
func BlocksKind(kind, column string) bool { return fkApplies(kind, column) }

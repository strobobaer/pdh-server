package extsync

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/recmove"
	"pdh/pkg/database"
)

// OutboxDoneNote steht an Wartelisteneinträgen, die beim Löschen des Vorgangs erledigt wurden.
const OutboxDoneNote = "Vorgang im PDH gelöscht – nicht gesendet"

// Ergebnis je Vorgang.
const (
	PurgeDeleted = "geloescht"
	PurgeKept    = "bleibt"
)

// PurgeOptions steuert PurgeImports.
type PurgeOptions struct {
	Dry     bool
	Ticked  map[string]bool // angekreuzte bearbeitete Vorgänge (Kennung)
	Refetch bool            // true = Verknüpfung entfernen (neu einlesen), false = LinkErrPurged
	// Allowed: Recht je Vorgang (nil = alle erlaubt).
	Allowed func(ctx context.Context, it PurgeItem) bool
	// Stop wird nach jedem Vorgang gefragt (Wartung/Abbruch); ein Fehler beendet die Schleife.
	Stop     func() error
	Progress func(done, total int)
	// OnOutcome wird nach jedem Vorgang einer echten Ausführung (nicht Dry) gerufen – noch in der
	// Schleife, damit das Protokoll nicht erst am Ende entsteht.
	OnOutcome func(PurgeOutcome)
}

// PurgeOutcome: was mit einem Vorgang geschah.
type PurgeOutcome struct {
	Item   PurgeItem
	Result string // geloescht | bleibt
	Reason string
	Edited []string
	// Extra: zusätzlich mitgelöschte Vorgänge je Art (abgeleitete Stillstände).
	Extra map[string]int
}

// PurgeResult fasst einen Lauf zusammen.
type PurgeResult struct {
	Outcomes      []PurgeOutcome
	Deleted, Kept map[string]int
	OutboxDone    int
	Files         []string // nur Ausführung: nach dem Commit zu löschen
	Stopped       error
}

// PurgeImports löscht die übergebenen importierten Vorgänge – je Vorgang in einer eigenen
// Transaktion, still (kein Hinausschreiben, keine Meldung) und nie gegen Buchungen.
// Dry rechnet genau dasselbe und rollt jede Transaktion zurück.
func (s *Store) PurgeImports(ctx context.Context, profileID string, items []PurgeItem, o PurgeOptions) (*PurgeResult, error) {
	res := &PurgeResult{Deleted: map[string]int{}, Kept: map[string]int{}}
	inJob := map[string]bool{}
	for _, it := range items {
		inJob[it.ID] = true
	}
	for i, it := range items {
		out, files, outbox, err := s.purgeOne(ctx, profileID, it, inJob, o)
		if err != nil {
			return res, err
		}
		if out != nil {
			res.Outcomes = append(res.Outcomes, *out)
			if out.Result == PurgeDeleted {
				res.Deleted[it.Kind]++
				for k, n := range out.Extra {
					res.Deleted[k] += n
				}
			} else {
				res.Kept[it.Kind]++
			}
			res.OutboxDone += outbox
			if !o.Dry {
				res.Files = append(res.Files, files...)
				if o.OnOutcome != nil {
					o.OnOutcome(*out)
				}
			}
		}
		if o.Progress != nil {
			o.Progress(i+1, len(items))
		}
		if o.Stop != nil {
			if err := o.Stop(); err != nil {
				res.Stopped = err
				break
			}
		}
		if err := ctx.Err(); err != nil {
			res.Stopped = err
			break
		}
	}
	return res, nil
}

func (s *Store) purgeOne(ctx context.Context, profileID string, it PurgeItem, inJob map[string]bool, o PurgeOptions) (*PurgeOutcome, []string, int, error) {
	keep := func(reason string, edited []string) *PurgeOutcome {
		return &PurgeOutcome{Item: it, Result: PurgeKept, Reason: reason, Edited: edited}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("löschen: transaktion: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.sync_origin', '1', true), set_config('pdh.sync_silent', '1', true)`); err != nil {
		return nil, nil, 0, fmt.Errorf("löschen: still schalten: %w", err)
	}
	table, _, _, _, _, err := purgeKindSQL(it.Kind)
	if err != nil {
		return nil, nil, 0, err
	}
	var one int
	if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT 1 FROM %s WHERE id = $1::uuid FOR UPDATE`, table), it.ID).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, 0, nil // schon gelöscht: zählt nicht
		}
		return nil, nil, 0, fmt.Errorf("löschen: zeile sperren: %w", err)
	}
	g, err := purgeGuard(ctx, tx, profileID, it, inJob)
	if err != nil {
		return nil, nil, 0, err
	}
	if g.Hard != "" {
		return keep(g.Hard, nil), nil, 0, nil
	}
	if g.Bearbeitet() && !o.Ticked[it.ID] {
		return keep(g.GuardReason(), g.Edited), nil, 0, nil
	}
	if o.Allowed != nil && !o.Allowed(ctx, it) {
		return keep(KeepNoPerm, nil), nil, 0, nil
	}
	var files []string
	extra := map[string]int{}
	if it.Kind == RefFault {
		dts, err := DerivedDowntimes(ctx, tx, it.ID)
		if err != nil {
			return nil, nil, 0, err
		}
		for _, d := range dts {
			del, err := recmove.DeleteRecord(ctx, tx, RefDowntime, d)
			if err != nil {
				return purgeRefused(it, err, keep)
			}
			files = append(files, del.Attachments...)
			extra["downtime"]++
		}
	}
	// Verknüpfung des Profils und Warteliste.
	tag, err := tx.Exec(ctx, `UPDATE sync_outbox o SET done_at = now(), last_error = $3
		FROM sync_links l WHERE l.id = o.link_id AND l.profile_id = $1::uuid AND l.ref_id = $2::uuid AND o.done_at IS NULL`,
		profileID, it.ID, OutboxDoneNote)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("löschen: warteliste: %w", err)
	}
	outbox := int(tag.RowsAffected())
	if o.Refetch {
		_, err = tx.Exec(ctx, `DELETE FROM sync_links WHERE profile_id = $1::uuid AND ref_id = $2::uuid`, profileID, it.ID)
	} else {
		_, err = tx.Exec(ctx, `UPDATE sync_links SET last_error = $3, updated_at = now() WHERE profile_id = $1::uuid AND ref_id = $2::uuid`,
			profileID, it.ID, LinkErrPurged)
	}
	if err != nil {
		return nil, nil, 0, fmt.Errorf("löschen: verknüpfung: %w", err)
	}
	del, err := recmove.DeleteRecord(ctx, tx, it.Kind, it.ID)
	if err != nil {
		return purgeRefused(it, err, keep)
	}
	files = append(files, del.Attachments...)
	if o.Dry {
		_ = tx.Rollback(ctx)
	} else if err := tx.Commit(ctx); err != nil {
		if database.IsRefusal(err) {
			return keep(KeepInvent+": "+database.UserError(err).Error(), nil), nil, 0, nil
		}
		if isFKViolation(err) {
			return keep(KeepStillUsed, nil), nil, 0, nil
		}
		return nil, nil, 0, fmt.Errorf("löschen: festschreiben: %w", err)
	}
	return &PurgeOutcome{Item: it, Result: PurgeDeleted, Extra: extra}, files, outbox, nil
}

// KeepStillUsed: ein Fremdschlüssel hält den Vorgang (zwischen Prüfung und Löschen hat jemand etwas angehängt).
const KeepStillUsed = "noch verwendet"

// isFKViolation: Verstoß gegen einen Fremdschlüssel (SQLSTATE 23503).
func isFKViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23503"
}

// purgeRefused macht aus einer Ablehnung beim Löschen einen Grund; andere Fehler brechen ab.
func purgeRefused(it PurgeItem, err error, keep func(string, []string) *PurgeOutcome) (*PurgeOutcome, []string, int, error) {
	switch {
	case errors.Is(err, recmove.ErrNeverDelete):
		return keep(KeepBooked, nil), nil, 0, nil
	case errors.Is(err, recmove.ErrLinkedDelete):
		return keep(KeepLinked, nil), nil, 0, nil
	case database.IsRefusal(err):
		return keep(KeepInvent+": "+database.UserError(err).Error(), nil), nil, 0, nil
	case isFKViolation(err):
		return keep(KeepStillUsed, nil), nil, 0, nil
	}
	return nil, nil, 0, fmt.Errorf("löschen %s: %w", it.Kind, err)
}

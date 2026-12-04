package extsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pdh/internal/modules/stillstand"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Stillstand als Ziel des Abgleichs (0.82.101): eine Zeile in downtimes an der
// Anlage, Herkunft „sync“, ohne Störmeldung (fault_id leer). Verlauf und
// Kategorie laufen über ref_type bzw. Modul „downtime“; Titel und Beschreibung
// stehen im Vermerk wie bei der Rüstzeit (composeNote, noteParts).

const downtimeRef = "downtime"

type downtimeTarget struct {
	db *pgxpool.Pool
	st *stillstand.Store
}

// NewDowntimeTarget liefert das Ziel Stillstand.
func NewDowntimeTarget(db *pgxpool.Pool, st *stillstand.Store) Target {
	return &downtimeTarget{db: db, st: st}
}

func (t *downtimeTarget) Create(ctx context.Context, values map[string]string, systemUser, origin string, opt CreateOptions) (string, error) {
	infra := strings.TrimSpace(values["infrastructure_id"])
	if infra == "" {
		return "", errors.New(errKindNoAsset)
	}
	start, ok := parseTime(values["started_at"])
	if !ok {
		return "", errors.New(errKindNoStart)
	}
	tx, err := beginSync(ctx, t.db, opt.Silent)
	if err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	in := stillstand.SyncInput{InfraID: infra, ActorName: values["reporter_name"], ActorID: systemUser, Start: start}
	if r := strings.TrimSpace(values["downtime_reason_id"]); r != "" {
		in.ReasonID = &r
	}
	title, desc := strings.TrimSpace(values["title"]), strings.TrimSpace(values["description"])
	in.Note = composeNote(title, desc)
	end, endNote, err := createEnd(values["closed_at"], start)
	if err != nil {
		return "", err
	}
	in.End = end
	id, err := t.st.CreateTx(ctx, tx, in)
	if errors.Is(err, stillstand.ErrAlreadyRunning) {
		return "", errors.New(errDowntimeRunning)
	}
	if err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	if opt.CreatedAt != nil {
		if _, err := tx.Exec(ctx, `UPDATE downtimes SET created_at = $2 WHERE id = $1::uuid`, id, *opt.CreatedAt); err != nil {
			return "", fmt.Errorf("anlegen (Anlagezeit): %w", err)
		}
	}
	if err := historyNote(ctx, tx, downtimeRef, id, actionOrigin, "", "", "", origin, systemUser); err != nil {
		return "", err
	}
	if err := noteTitleParts(ctx, tx, downtimeRef, id, map[string]string{}, map[string]string{"title": title, "description": desc}, nil, systemUser); err != nil {
		return "", err
	}
	if name := strings.TrimSpace(values["reporter_name"]); name != "" {
		if err := historyNote(ctx, tx, downtimeRef, id, actionSync, "reporter_name", "", name, "Gemeldet von "+name, systemUser); err != nil {
			return "", err
		}
	}
	if err := noteCreateEnd(ctx, tx, downtimeRef, id, end, endNote, systemUser); err != nil {
		return "", err
	}
	if cat := strings.TrimSpace(values["category_id"]); cat != "" {
		if err := setModuleCategory(ctx, tx, downtimeRef, id, cat, systemUser); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	return id, nil
}

type downtimeState struct {
	values   map[string]string
	note     string
	start    time.Time
	endedAt  *time.Time
	archived bool
}

func (t *downtimeTarget) read(ctx context.Context, q rowQuerier, id string, lock bool) (*downtimeState, error) {
	sql := `SELECT d.note, d.actor_name, d.infrastructure_id::text, COALESCE(d.reason_id::text, ''), d.started_at, d.ended_at,
		d.archived_at IS NOT NULL, ` + moduleCategorySQL(downtimeRef, "d.id") + ` FROM downtimes d WHERE d.id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE OF d`
	}
	var st downtimeState
	var actor, infra, reason, category string
	var start time.Time
	err := q.QueryRow(ctx, sql, id).Scan(&st.note, &actor, &infra, &reason, &start, &st.endedAt, &st.archived, &category)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	hist, err := syncedParts(ctx, q, downtimeRef, id)
	if err != nil {
		return nil, err
	}
	title, desc := noteParts(st.note, hist)
	st.values = map[string]string{"title": title, "description": desc, "reporter_name": actor,
		"infrastructure_id": infra, "downtime_reason_id": reason, "started_at": canonTime(start), "category_id": category,
		"closed_at": ""}
	if st.endedAt != nil {
		st.values["closed_at"] = canonTime(*st.endedAt)
	}
	st.start = start
	return &st, nil
}

func (t *downtimeTarget) Read(ctx context.Context, id string) (map[string]string, error) {
	st, err := t.read(ctx, connOf(ctx, t.db), id, false)
	if err != nil {
		return nil, fmt.Errorf("abgleich: %s lesen: %w", downtimeRef, err)
	}
	return st.values, nil
}

// Apply führt den Stillstand nach. Einen archivierten Stillstand ändert der
// Abgleich nicht mehr (schreibgeschützt bis zum Zurückholen, 0.82.102) – weicht das
// Fremdsystem ab, steht ein Vermerk im Verlauf.
func (t *downtimeTarget) Apply(ctx context.Context, id string, values, notes map[string]string, systemUser string) error {
	tx, err := beginSync(ctx, t.db, false)
	if err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", downtimeRef, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	cur, err := t.read(ctx, tx, id, true)
	if err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", downtimeRef, err)
	}
	if cur.archived {
		if !valuesDiffer(cur.values, values) {
			return nil
		}
		if err := archivedSkipNote(ctx, tx, downtimeRef, id, systemUser); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	old := cur.values
	set := func(field, expr string, arg any, oldV, newV string) error {
		if _, err := tx.Exec(ctx, `UPDATE downtimes SET `+expr+` WHERE id = $1::uuid`, id, arg); err != nil {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23505" {
				return errors.New(errDowntimeRunning)
			}
			return fmt.Errorf("abgleich: %s ändern (%s): %w", downtimeRef, field, fieldDBError(Fields(RefDowntime), field, err))
		}
		return historyNote(ctx, tx, downtimeRef, id, actionSync, field, oldV, newV, noteFor(notes, field), systemUser)
	}
	// „Beendet am“ = Ende (stillstand.SetEndTx).
	closeVal, hasClose := values["closed_at"]
	closeVal = strings.TrimSpace(closeVal)
	applyEnd := func() error {
		end, ok, err := applyEndTx(ctx, tx, downtimeRef, id, closeVal, old["closed_at"], cur.start, func(end *time.Time) error {
			err := t.st.SetEndTx(ctx, tx, id, end, systemUser)
			if errors.Is(err, stillstand.ErrAlreadyRunning) {
				return errors.New(errDowntimeRunning)
			}
			return err
		}, notes, systemUser)
		if ok {
			cur.endedAt = end
		}
		return err
	}
	early := hasClose && endFirst(closeVal, cur.start)
	if early {
		if err := applyEnd(); err != nil {
			return err
		}
	}
	_, hasT := values["title"]
	_, hasD := values["description"]
	if hasT || hasD {
		now := map[string]string{"title": old["title"], "description": old["description"]}
		if hasT {
			now["title"] = strings.TrimSpace(values["title"])
		}
		if hasD {
			now["description"] = strings.TrimSpace(values["description"])
		}
		if note := composeNote(now["title"], now["description"]); note != cur.note {
			if _, err := tx.Exec(ctx, `UPDATE downtimes SET note = $2 WHERE id = $1::uuid`, id, note); err != nil {
				return fmt.Errorf("abgleich: %s ändern (Vermerk): %w", downtimeRef, err)
			}
		}
		if err := noteTitleParts(ctx, tx, downtimeRef, id, old, now, notes, systemUser); err != nil {
			return err
		}
	}
	for _, k := range sortedKeys(values) {
		nv := strings.TrimSpace(values[k])
		if k == "title" || k == "description" || k == "closed_at" || nv == old[k] {
			continue
		}
		switch k {
		case "reporter_name":
			if r := []rune(nv); len(r) > 40 {
				nv = strings.TrimSpace(string(r[:40]))
			}
			if nv == old[k] {
				continue
			}
			if err := set(k, "actor_name = $2", nv, old[k], nv); err != nil {
				return err
			}
		case "infrastructure_id":
			if nv == "" {
				continue // Pflicht: wird nie geleert
			}
			if err := set(k, "infrastructure_id = $2::uuid", nv, old[k], nv); err != nil {
				return err
			}
		case "downtime_reason_id":
			// Grund mit Namen aus dem Katalog (bleibt lesbar, auch wenn der Grund gelöscht wird).
			if err := set(k, `reason_id = NULLIF($2, '')::uuid,
				reason_name = COALESCE((SELECT left(name, 80) FROM downtime_reasons WHERE id = NULLIF($2, '')::uuid), '')`,
				nv, old[k], nv); err != nil {
				return err
			}
		case "started_at":
			if nv == "" {
				continue // Pflicht: wird nie geleert
			}
			tm, ok := parseTime(nv)
			if !ok {
				return fmt.Errorf("Wert ‚%s‘ für Feld ‚Beginn‘ ist kein gültiger Zeitpunkt", nv)
			}
			tm = tm.Truncate(time.Microsecond)
			if cur.endedAt != nil && !cur.endedAt.After(tm) {
				return errors.New("Beginn liegt nicht vor dem Ende des Stillstands")
			}
			if err := set(k, "started_at = $2", tm, old[k], canonTime(tm)); err != nil {
				return err
			}
			cur.start = tm
		case "category_id":
			if err := setModuleCategory(ctx, tx, downtimeRef, id, nv, systemUser); err != nil {
				return err
			}
			if err := historyNote(ctx, tx, downtimeRef, id, actionSync, k, old[k], nv, noteFor(notes, k), systemUser); err != nil {
				return err
			}
		default:
			return fmt.Errorf("Feld ‚%s‘ ist unbekannt", k)
		}
	}
	if hasClose && !early {
		if err := applyEnd(); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", downtimeRef, err)
	}
	return nil
}

func (t *downtimeTarget) Note(ctx context.Context, id, action, field, oldV, newV, message, systemUser string) error {
	return historyNote(ctx, t.db, downtimeRef, id, action, field, oldV, newV, message, systemUser)
}

// AddImported: Rüstzeit und Stillstand haben weder Kommentare noch Maßnahmen
// noch Ursache – jeder Kommentar wird ein Verlaufseintrag (EffectiveCommentTarget).
func (t *downtimeTarget) AddImported(ctx context.Context, id string, c ImportedComment, _, systemUser string) (string, error) {
	return importComment(ctx, t.db, downtimeRef, id, c, systemUser)
}

func (t *downtimeTarget) UpdateImported(ctx context.Context, id, entryID string, c ImportedComment, _, systemUser string) error {
	return updateImportedHistory(ctx, t.db, downtimeRef, id, entryID, c, systemUser)
}

// MoveImported: es gibt nur den Verlaufseintrag – nichts zu verschieben.
func (t *downtimeTarget) MoveImported(_ context.Context, _, entryID, _, _ string, _ ImportedComment, _ string) (string, error) {
	return entryID, nil
}

func (t *downtimeTarget) FindOrigin(ctx context.Context, profileID, foreignKey string) (string, bool, error) {
	return findOriginIn(ctx, t.db, downtimeRef, "downtimes", "", profileID, foreignKey)
}

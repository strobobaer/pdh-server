package web

// Quelle an der Messgröße (Messwert-Import Teil 1): Eine Import-Zuordnung liefert die Werte, das PDH
// übernimmt im gewählten Abstand den jüngsten. Passt ein Wert nicht, entsteht ein Prüffall – das PDH
// bucht nie selbst einen Zählertausch. Regeln: internal/core/readings/source.go; Entwurf
// docs/superpowers/specs/2026-12-16-messwert-import-design.md.
//
// Nur der aktive Server übernimmt (main.go), nie in der Wartungssperre. Sperre je Messgröße
// (readings.Lock), dann die Zeile der Quelle – so wirkt jede Übernahme und Entscheidung genau einmal.

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
)

const (
	measureSourceEvery = 30 * time.Second
	permImportRead     = "import.read"
)

// mayConfigureSource: Quelle einrichten, ändern, entfernen.
func (h *Handler) mayConfigureSource(r *http.Request, infraID string) bool {
	return h.maySeeReadings(r, infraID) && h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID) &&
		h.hasPermRec(r, permImportRead, "infrastructure", infraID)
}

// ── Übernahme ────────────────────────────────────────────────

// StartMeasureSources: Hintergrundlauf für die Quellen der Messgrößen.
func (h *Handler) StartMeasureSources(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		t := time.NewTicker(measureSourceEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h.maintSkip("messwert-quellen") {
					continue
				}
				runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				if _, err := h.runMeasureSources(runCtx, time.Now()); err != nil {
					componentLog("anlagenwerte").Error().Err(err).Msg("messwert-quellen übernehmen")
				}
				cancel()
			}
		}
	}()
}

type sourceCandidate struct {
	infraID, fieldID, mappingID string
}

// runMeasureSources übernimmt, was jetzt ansteht; liefert die Zahl der neuen Werte. Eine Abfrage findet
// die Kandidaten – nur für sie wird je Quelle nachgesehen.
func (h *Handler) runMeasureSources(ctx context.Context, now time.Time) (int, error) {
	var replica bool
	if err := h.db.QueryRow(ctx, `SELECT pg_is_in_recovery()`).Scan(&replica); err != nil || replica {
		return 0, err
	}
	if err := h.releaseSourceHolds(ctx); err != nil {
		return 0, err
	}
	// Kandidaten: neue Daten und entweder der Abstand ist um oder eine Grenze könnte neu verletzt sein.
	rows, err := h.db.Query(ctx, `SELECT s.infrastructure_id::text, s.field_id::text, s.mapping_id::text
		FROM measure_sources s
		JOIN import_mappings m ON m.id = s.mapping_id
		JOIN field_measures fm ON fm.field_id = s.field_id AND fm.active
		LEFT JOIN infra_measures o ON o.infrastructure_id = s.infrastructure_id AND o.field_id = s.field_id
		WHERE s.hold_kind IS NULL AND COALESCE(o.active, true) AND COALESCE(m.last_value, '') <> ''
		  AND m.last_received_at > COALESCE(s.seen_at, '-infinity')
		  AND (s.taken_at IS NULL OR s.taken_at < CASE s.every WHEN 'hour' THEN $1::timestamptz WHEN 'week' THEN $3::timestamptz
				WHEN 'month' THEN $4::timestamptz ELSE $2::timestamptz END
			OR (m.last_received_at > COALESCE(s.checked_at, '-infinity') AND COALESCE(s.alarm_at, '-infinity') < $2::timestamptz
				AND (COALESCE(o.min_value, fm.min_value) IS NOT NULL OR COALESCE(o.max_value, fm.max_value) IS NOT NULL OR fm.bad_values <> '')))
		  AND `+readings.SourceWithinSQL("m.infrastructure_id", "s.infrastructure_id")+`
		  AND NOT `+readings.SourceRestingSQL("s.infrastructure_id")+`
		  AND NOT `+readings.SourceRestingSQL("m.infrastructure_id"),
		readings.PeriodStart(now, readings.EveryHour), readings.PeriodStart(now, readings.EveryDay),
		readings.PeriodStart(now, readings.EveryWeek), readings.PeriodStart(now, readings.EveryMonth))
	if err != nil {
		return 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (c sourceCandidate, err error) {
		return c, row.Scan(&c.infraID, &c.fieldID, &c.mappingID)
	})
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, c := range list {
		took, err := h.takeSource(ctx, c, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if took {
			n++
		}
	}
	return n, errors.Join(errs...)
}

// releaseSourceHolds: Ein Prüffall erledigt sich, wenn inzwischen ein Wert eingetragen wurde oder der
// Zähler jetzt rückwärts laufen darf (dann wird der Wert beim nächsten Lauf übernommen).
func (h *Handler) releaseSourceHolds(ctx context.Context) error {
	const clear = `hold_kind = NULL, hold_value = '', hold_msg = '', hold_at = NULL, hold_since = NULL, updated_at = now()`
	if _, err := h.db.Exec(ctx, `UPDATE measure_sources s SET seen_at = s.hold_at, `+clear+`
		WHERE s.hold_kind IS NOT NULL AND EXISTS (SELECT 1 FROM asset_readings r WHERE r.infrastructure_id = s.infrastructure_id
			AND r.field_id = s.field_id AND r.voided_at IS NULL AND r.entered_at > s.hold_since)`); err != nil {
		return err
	}
	_, err := h.db.Exec(ctx, `UPDATE measure_sources s SET seen_at = NULL, taken_at = NULL, `+clear+`
		FROM field_measures fm
		WHERE s.hold_kind = 'lower' AND fm.field_id = s.field_id
		  AND COALESCE((SELECT x.allow_backward FROM infra_measures x WHERE x.infrastructure_id = s.infrastructure_id AND x.field_id = s.field_id),
			fm.allow_backward)`)
	return err
}

// takeSource prüft eine Quelle in eigener Transaktion und übernimmt den jüngsten Wert, wenn er ansteht.
func (h *Handler) takeSource(ctx context.Context, cand sourceCandidate, now time.Time) (bool, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if err := readings.Lock(ctx, tx, cand.infraID, cand.fieldID); err != nil {
		return false, err
	}
	var factor, offset float64
	var every, raw, connKind, createdBy string
	var taken, seen, alarm *time.Time
	var at time.Time
	err = tx.QueryRow(ctx, `SELECT s.factor, s.value_offset, s.every, s.taken_at, s.seen_at, s.alarm_at, COALESCE(s.created_by::text, ''),
			COALESCE(m.last_value, ''), m.last_received_at, c.kind
		FROM measure_sources s JOIN import_mappings m ON m.id = s.mapping_id JOIN import_export_connections c ON c.id = m.connection_id
		WHERE s.infrastructure_id = $1::uuid AND s.field_id = $2::uuid AND s.mapping_id = $3::uuid AND s.hold_kind IS NULL
		  AND m.last_received_at IS NOT NULL FOR UPDATE OF s`, cand.infraID, cand.fieldID, cand.mappingID).
		Scan(&factor, &offset, &every, &taken, &seen, &alarm, &createdBy, &raw, &at, &connKind)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || (seen != nil && !at.After(*seen)) {
		return false, err
	}
	// mark merkt sich den Stand ohne Übernahme: seen = erledigt, sonst nur auf Grenzen geprüft.
	mark := func(done bool) (bool, error) {
		if _, err := tx.Exec(ctx, `UPDATE measure_sources SET checked_at = $3, seen_at = CASE WHEN $4 THEN $3 ELSE seen_at END
			WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, cand.infraID, cand.fieldID, at, done); err != nil {
			return false, err
		}
		return false, tx.Commit(ctx)
	}
	due := taken == nil || taken.Before(readings.PeriodStart(now, every))
	c, err := readings.Get(ctx, tx, cand.infraID, cand.fieldID)
	if errors.Is(err, readings.ErrNoMeasure) || (err == nil && !c.Active) {
		return mark(true) // ruht; erst neue Daten sehen wieder nach
	}
	if err != nil {
		return false, err
	}
	var holdKind, holdValue, holdMsg string
	hold := func() (bool, error) {
		if _, err := tx.Exec(ctx, `UPDATE measure_sources SET hold_kind = $3, hold_value = $4, hold_msg = $5, hold_at = $6,
				hold_since = clock_timestamp(), checked_at = $6, updated_at = now()
			WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, cand.infraID, cand.fieldID, holdKind, holdValue, holdMsg, at); err != nil {
			return false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		h.notifySourceHold(ctx, c, holdMsg, createdBy)
		return false, nil
	}
	value, num, err := readings.SourceValue(c, connKind == "excel" || connKind == "csv", raw, factor, offset)
	if err != nil {
		if !due {
			return mark(false)
		}
		holdKind, holdValue, holdMsg = readings.HoldInvalid, shortText(raw, 200), err.Error()
		return hold()
	}
	if value == "" {
		return mark(true)
	}
	last, err := readings.Last(ctx, tx, cand.infraID, cand.fieldID, "")
	if err != nil {
		return false, err
	}
	if last != nil && !at.After(last.MeasuredAt) {
		return mark(true)
	}
	newAlarm := sourceAlarm(c, value, num, last, alarm, now)
	if !due && !newAlarm {
		return mark(false)
	}
	// Ein Messwert zählt einmal je Abstand; Zähler, Verbrauch, Zustand und Text nur, wenn er sich ändert.
	if c.Kind != readings.KindMeasure && sameReading(last, value, num) {
		return mark(true)
	}
	id, err := readings.Write(ctx, tx, readings.Entry{InfraID: cand.infraID, FieldID: cand.fieldID, Value: value, MeasuredAt: at, Source: "import"})
	var le *readings.LowerError
	var re *readings.RiseError
	var ie *readings.InputError
	switch {
	case errors.As(err, &le):
		holdKind, holdValue, holdMsg = readings.HoldLower, value, err.Error()
		return hold()
	case errors.As(err, &re):
		holdKind, holdValue, holdMsg = readings.HoldRise, value, err.Error()
		return hold()
	case errors.As(err, &ie):
		holdKind, holdValue, holdMsg = readings.HoldInvalid, value, err.Error()
		return hold()
	case err != nil:
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE measure_sources SET taken_at = $3, seen_at = $4, checked_at = $4,
			alarm_at = CASE WHEN $5 THEN $3 ELSE alarm_at END
		WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, cand.infraID, cand.fieldID, now, at, newAlarm); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	h.afterReadingTicket(context.WithoutCancel(ctx), id, "", newAlarm)
	return true, nil
}

// sourceAlarm: Der Wert liegt neu außerhalb der Grenzen (der Vorwert war in Ordnung), und heute gab es
// das noch nicht. Nur dann entsteht bei Werten aus der Quelle ein Ticket oder Kommentar – sonst käme mit
// jeder Übernahme einer.
func sourceAlarm(c readings.Config, value string, num *float64, last *readings.Reading, alarm *time.Time, now time.Time) bool {
	in := readings.InRange(c, value, num)
	return in != nil && !*in && (last == nil || !last.Out()) && (alarm == nil || alarm.Before(readings.PeriodStart(now, readings.EveryDay)))
}

func sameReading(last *readings.Reading, value string, num *float64) bool {
	if last == nil {
		return false
	}
	if num != nil {
		return last.Num != nil && math.Abs(*last.Num-*num) < 0.0005
	}
	return strings.EqualFold(last.Value, value)
}

// notifySourceHold: einmal je Prüffall an die verantwortliche Person, sonst an die, die die Quelle
// eingerichtet hat.
func (h *Handler) notifySourceHold(ctx context.Context, c readings.Config, msg, createdBy string) {
	var uid string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE((SELECT responsible_to::text FROM infrastructure_responsible WHERE infrastructure_id = $1::uuid), $2)`,
		c.InfraID, createdBy).Scan(&uid); err != nil {
		componentLog("anlagenwerte").Error().Err(err).Msg("verantwortliche person zum prüffall")
		uid = createdBy
	}
	h.systemNotify(context.WithoutCancel(ctx), []string{uid}, "Messwert prüfen – "+c.InfraName+": "+msg+
		" Der Wert aus der Quelle ist nicht gespeichert. /infrastructure/"+c.InfraID+"?tab=readings")
}

// measureSourceUsers: Anlagen, deren Messgrößen eine der Zuordnungen als Quelle haben (by wie
// calcInputUsers). Schutz vor dem stillen Löschen.
func (h *Handler) measureSourceUsers(ctx context.Context, by string, args ...string) ([]string, error) {
	if h.db == nil || len(args) == 0 || !bareUUIDRe.MatchString(args[0]) {
		return nil, nil
	}
	cond := ""
	params := []any{args[0]}
	switch by {
	case "mapping":
		cond = `m.id = $1::uuid`
	case "connection":
		cond = `m.connection_id = $1::uuid`
	case "source-prefix":
		if len(args) < 2 {
			return nil, nil
		}
		cond = `m.connection_id = $1::uuid AND left(m.source_ref, length($2::text)) = $2::text`
		params = append(params, args[1])
	default:
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT DISTINCT i.name FROM measure_sources s JOIN import_mappings m ON m.id = s.mapping_id
		JOIN infrastructure i ON i.id = s.infrastructure_id WHERE `+cond+` ORDER BY 1`, params...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// ── Anzeige ──────────────────────────────────────────────────

type sourceOption struct {
	ID, Label string
}

// sourceView: Quelle einer Messgröße am Anlagenstamm.
type sourceView struct {
	MappingID, Label      string // Label leer = die Person darf die Zuordnung nicht sehen
	Every, EveryText      string
	Factor, Offset        string
	Note                  string // warum gerade nichts kommt
	HoldKind, HoldMsg     string
	HoldValue, HoldAt     string
	HoldToken             string
	Supplying             bool
	lastRaw, mappingInfra string
}

var everyTexts = map[string]string{readings.EveryHour: "stündlich", readings.EveryDay: "täglich",
	readings.EveryWeek: "wöchentlich", readings.EveryMonth: "monatlich"}

// plainNumber: Faktor und Versatz ohne Rundung, mit Komma.
func plainNumber(v float64) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', -1, 64), ".", ",", 1)
}

// sourceMappings: Zuordnungen der Anlage und ihrer Unteranlagen, die die Person sehen darf.
func (h *Handler) sourceMappings(r *http.Request, infraID string) ([]sourceOption, error) {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `WITH RECURSIVE sub AS (SELECT id, 0 AS depth FROM infrastructure WHERE id = $1::uuid
			UNION ALL SELECT i.id, s.depth + 1 FROM infrastructure i JOIN sub s ON i.parent_id = s.id WHERE s.depth < 50)
		SELECT m.id::text, m.infrastructure_id::text, i.name, c.name, m.name, m.source_ref
		FROM sub JOIN import_mappings m ON m.infrastructure_id = sub.id JOIN infrastructure i ON i.id = m.infrastructure_id
		JOIN import_export_connections c ON c.id = m.connection_id AND c.direction = 'import'
		ORDER BY lower(i.name), lower(c.name), lower(m.name), lower(m.source_ref)`, infraID)
	if err != nil {
		return nil, err
	}
	type row struct{ id, infra, asset, conn, name, ref string }
	list, err := pgx.CollectRows(rows, func(x pgx.CollectableRow) (v row, err error) {
		return v, x.Scan(&v.id, &v.infra, &v.asset, &v.conn, &v.name, &v.ref)
	})
	if err != nil {
		return nil, err
	}
	labels := h.calcSourceLabels(ctx)
	allowed := map[string]bool{}
	out := []sourceOption{}
	for _, m := range list {
		ok, seen := allowed[m.infra]
		if !seen {
			ok = h.maySeeReadings(r, m.infra) && h.hasPermRec(r, permImportRead, "infrastructure", m.infra)
			allowed[m.infra] = ok
		}
		if !ok {
			continue
		}
		ref := calcSourceLabel(labels, m.id, m.ref)
		if m.name != "" {
			ref = m.name + " (" + ref + ")"
		}
		out = append(out, sourceOption{ID: m.id, Label: m.asset + " · " + m.conn + " · " + ref})
	}
	return out, nil
}

// infraSources: die Quellen der Anlage je Messgröße (eine Abfrage).
func (h *Handler) infraSources(ctx context.Context, infraID string, now time.Time) (map[string]*sourceView, error) {
	rows, err := h.db.Query(ctx, `SELECT s.field_id::text, s.mapping_id::text, m.infrastructure_id::text, s.every, s.factor, s.value_offset,
			m.last_received_at, COALESCE(m.last_value, ''), COALESCE(s.hold_kind, ''), s.hold_value, s.hold_msg, s.hold_at, s.hold_since,
			`+readings.SourceWithinSQL("m.infrastructure_id", "s.infrastructure_id")+`,
			`+readings.SourceRestingSQL("s.infrastructure_id")+` OR `+readings.SourceRestingSQL("m.infrastructure_id")+`
		FROM measure_sources s JOIN import_mappings m ON m.id = s.mapping_id WHERE s.infrastructure_id = $1::uuid`, infraID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*sourceView{}
	for rows.Next() {
		var v sourceView
		var field string
		var factor, offset float64
		var received, holdAt, holdSince *time.Time
		var within, resting bool
		if err := rows.Scan(&field, &v.MappingID, &v.mappingInfra, &v.Every, &factor, &offset, &received, &v.lastRaw,
			&v.HoldKind, &v.HoldValue, &v.HoldMsg, &holdAt, &holdSince, &within, &resting); err != nil {
			return nil, err
		}
		v.EveryText, v.Factor, v.Offset = everyTexts[v.Every], plainNumber(factor), plainNumber(offset)
		if holdAt != nil && holdSince != nil {
			v.HoldAt, v.HoldToken = holdAt.In(workLocation).Format("02.01.2006 15:04"), holdSince.UTC().Format(time.RFC3339Nano)
		}
		switch {
		case resting:
			v.Note = "Die Anlage (oder die der Zuordnung) ist inaktiv oder im Bau – es wird nichts übernommen."
		case !within:
			v.Note = "Die Zuordnung gehört nicht mehr zu dieser Anlage. Bitte eine andere wählen."
		case received == nil || v.lastRaw == "":
			v.Note = "Noch keine Daten von der Quelle."
		case now.Sub(*received) > readings.SilentAfter(v.Every):
			v.Note = "Keine Daten seit " + received.In(workLocation).Format("02.01.2006 15:04") + "."
		default:
			v.Supplying = v.HoldKind == ""
		}
		out[field] = &v
	}
	return out, rows.Err()
}

// loadCardSources ergänzt die Karten um Quelle und Auswahl.
func (h *Handler) loadCardSources(r *http.Request, d *infraReadingsData) error {
	src, err := h.infraSources(r.Context(), d.InfraID, time.Now())
	if err != nil {
		return err
	}
	d.CanSource = h.mayConfigureSource(r, d.InfraID)
	labels := map[string]string{}
	if d.CanSource {
		if d.Mappings, err = h.sourceMappings(r, d.InfraID); err != nil {
			return err
		}
		for _, m := range d.Mappings {
			labels[m.ID] = m.Label
		}
	}
	for i := range d.Cards {
		if v := src[d.Cards[i].FieldID]; v != nil {
			v.Label = labels[v.MappingID]
			d.Cards[i].Source = v
		}
	}
	return nil
}

// ── Einrichten und entscheiden ───────────────────────────────

// sourceInput: Faktor (größer 0, Vorgabe 1) und Versatz aus dem Formular.
func sourceInput(r *http.Request) (factor, offset float64, msg string) {
	f, err1 := formNum(r, "factor")
	o, err2 := formNum(r, "offset")
	if err := errors.Join(err1, err2); err != nil {
		return 0, 0, err.Error()
	}
	factor = 1
	if f != nil {
		factor = *f
	}
	if o != nil {
		offset = *o
	}
	if factor <= 0 {
		return 0, 0, "Der Faktor muss größer als 0 sein."
	}
	return factor, offset, ""
}

// InfraSourceSaveWeb: POST /infrastructure/{id}/sources/{field} – Quelle wählen, ändern, entfernen.
func (h *Handler) InfraSourceSaveWeb(w http.ResponseWriter, r *http.Request) {
	id, field := chi.URLParam(r, "id"), chi.URLParam(r, "field")
	if !bareUUIDRe.MatchString(field) || !h.mayConfigureSource(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	c, err := readings.Get(ctx, h.db, id, field)
	if err != nil {
		http.Error(w, "Messgröße nicht gefunden", http.StatusNotFound)
		return
	}
	uid := getUser(r).ID
	fail := func(msg string) { h.renderInfraReadings(w, r, id, "", msg, nil) }
	if r.FormValue("remove") == "1" {
		tag, err := h.db.Exec(ctx, `DELETE FROM measure_sources WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, id, field)
		if err != nil {
			fail(readingErrText(err))
			return
		}
		if tag.RowsAffected() > 0 {
			h.addHistory(ctx, "infrastructure", id, "update", c.Name, "", "", "Quelle der Messgröße entfernt", uid)
		}
		h.renderInfraReadings(w, r, id, "Quelle entfernt.", "", nil)
		return
	}
	factor, offset, msg := sourceInput(r)
	if msg != "" {
		fail(msg)
		return
	}
	every := r.FormValue("every")
	if !readings.ValidEvery(every) {
		every = readings.EveryDay
	}
	options, err := h.sourceMappings(r, id)
	if err != nil {
		fail(readingErrText(err))
		return
	}
	mapping, label := r.FormValue("mapping"), ""
	for _, o := range options {
		if strings.EqualFold(o.ID, mapping) {
			mapping, label = o.ID, o.Label
		}
	}
	if label == "" {
		fail("Bitte eine Zuordnung dieser Anlage oder einer Unteranlage wählen.")
		return
	}
	// Eine neue Einrichtung beginnt von vorn: kein Prüffall, der erste Wert kommt beim nächsten Lauf.
	if _, err := h.db.Exec(ctx, `INSERT INTO measure_sources (infrastructure_id, field_id, mapping_id, factor, value_offset, every, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7::uuid)
		ON CONFLICT (infrastructure_id, field_id) DO UPDATE SET mapping_id = EXCLUDED.mapping_id, factor = EXCLUDED.factor,
			value_offset = EXCLUDED.value_offset, every = EXCLUDED.every, created_by = EXCLUDED.created_by, taken_at = NULL, seen_at = NULL,
			checked_at = NULL, alarm_at = NULL, hold_kind = NULL, hold_value = '', hold_msg = '', hold_at = NULL, hold_since = NULL,
			updated_at = now()`, id, field, mapping, factor, offset, every, nullID(uid)); err != nil {
		fail(readingErrText(err))
		return
	}
	h.addHistory(ctx, "infrastructure", id, "update", c.Name, "",
		label+" · Faktor "+plainNumber(factor)+" · Versatz "+plainNumber(offset)+" · "+everyTexts[every], "Quelle der Messgröße eingerichtet", uid)
	h.renderInfraReadings(w, r, id, "Quelle gespeichert.", "", nil)
}

// InfraSourcePreviewWeb: GET /infrastructure/{id}/sources/{field}/preview – „Quelle 7200 → 2 h“.
func (h *Handler) InfraSourcePreviewWeb(w http.ResponseWriter, r *http.Request) {
	id, field := chi.URLParam(r, "id"), chi.URLParam(r, "field")
	if !bareUUIDRe.MatchString(field) || !h.mayConfigureSource(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	say := func(text string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(esc(text)))
	}
	mapping := r.FormValue("mapping")
	if mapping == "" {
		say("")
		return
	}
	options, err := h.sourceMappings(r, id)
	if err != nil {
		say("Die Vorschau ist gerade nicht möglich.")
		return
	}
	visible := false
	for _, o := range options {
		visible = visible || strings.EqualFold(o.ID, mapping)
	}
	c, err := readings.Get(ctx, h.db, id, field)
	if !visible || err != nil {
		say("")
		return
	}
	factor, offset, msg := sourceInput(r)
	if msg != "" {
		say(msg)
		return
	}
	var raw, connKind string
	if err := h.db.QueryRow(ctx, `SELECT COALESCE(m.last_value, ''), c.kind FROM import_mappings m
		JOIN import_export_connections c ON c.id = m.connection_id WHERE m.id = $1::uuid`, mapping).Scan(&raw, &connKind); err != nil || raw == "" {
		say("Noch keine Daten von der Quelle.")
		return
	}
	value, _, err := readings.SourceValue(c, connKind == "excel" || connKind == "csv", raw, factor, offset)
	if err != nil {
		say("Quelle " + shortText(raw, 80) + " → " + err.Error())
		return
	}
	say("Quelle " + shortText(raw, 80) + " → " + strings.TrimSpace(value+" "+c.Unit))
}

// InfraSourceDecideWeb: POST /infrastructure/{id}/sources/{field}/decide – Prüffall entscheiden:
// action = reset (Zähler getauscht, mit Grund), accept (Anstieg trotzdem) oder discard.
func (h *Handler) InfraSourceDecideWeb(w http.ResponseWriter, r *http.Request) {
	id, field := chi.URLParam(r, "id"), chi.URLParam(r, "field")
	if !bareUUIDRe.MatchString(field) || !h.maySeeReadings(r, id) || !h.mayEnterReadings(r, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	if len([]rune(note)) > 500 {
		h.renderInfraReadings(w, r, id, "", "Der Vermerk darf höchstens 500 Zeichen haben.", nil)
		return
	}
	msg, readingID, alarm, err := h.decideSource(r.Context(), id, field, r.FormValue("token"), r.FormValue("action"), note, getUser(r).ID, time.Now())
	if err != nil {
		h.renderInfraReadings(w, r, id, "", readingErrText(err), nil)
		return
	}
	h.afterReadingTicket(context.WithoutCancel(r.Context()), readingID, getUser(r).ID, alarm)
	h.renderInfraReadings(w, r, id, msg, "", nil)
}

var errHoldGone = &readings.InputError{Msg: "Dieser Prüffall ist schon erledigt oder hat sich geändert."}

func (h *Handler) decideSource(ctx context.Context, infraID, field, token, action, note, uid string, now time.Time) (msg, readingID string, newAlarm bool, err error) {
	since, err := time.Parse(time.RFC3339Nano, token)
	if err != nil {
		return "", "", false, errHoldGone
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", "", false, err
	}
	defer tx.Rollback(ctx)
	if err := readings.Lock(ctx, tx, infraID, field); err != nil {
		return "", "", false, err
	}
	var kind, value string
	var at time.Time
	var alarm *time.Time
	err = tx.QueryRow(ctx, `SELECT hold_kind, hold_value, hold_at, alarm_at FROM measure_sources
		WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND hold_kind IS NOT NULL AND hold_since = $3 FOR UPDATE`,
		infraID, field, since).Scan(&kind, &value, &at, &alarm)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, errHoldGone
	}
	if err != nil {
		return "", "", false, err
	}
	msg = "Prüffall verworfen."
	switch {
	case action == "discard":
	case action == "reset" && kind == readings.HoldLower, action == "accept" && kind == readings.HoldRise:
		e := readings.Entry{InfraID: infraID, FieldID: field, Value: value, MeasuredAt: at, By: uid, Source: "import", Note: note,
			Reset: action == "reset", ConfirmRise: action == "accept"}
		if e.Reset && note == "" {
			return "", "", false, &readings.InputError{Msg: "Bitte den Grund für den Zählertausch angeben."}
		}
		c, err := readings.Get(ctx, tx, infraID, field)
		if err != nil {
			return "", "", false, err
		}
		last, err := readings.Last(ctx, tx, infraID, field, "")
		if err != nil {
			return "", "", false, err
		}
		if readingID, err = readings.Write(ctx, tx, e); err != nil {
			return "", "", false, err
		}
		var num *float64
		if n, ok := readings.ParseNumber(value); ok && c.Numeric() {
			num = &n
		}
		newAlarm = sourceAlarm(c, value, num, last, alarm, now)
		msg = "Wert übernommen."
	default:
		return "", "", false, errHoldGone
	}
	if _, err := tx.Exec(ctx, `UPDATE measure_sources SET hold_kind = NULL, hold_value = '', hold_msg = '', hold_at = NULL, hold_since = NULL,
			taken_at = $3, seen_at = $4, checked_at = $4, alarm_at = CASE WHEN $5 THEN $3 ELSE alarm_at END, updated_at = now()
		WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid`, infraID, field, now, at, newAlarm); err != nil {
		return "", "", false, err
	}
	return msg, readingID, newAlarm, tx.Commit(ctx)
}

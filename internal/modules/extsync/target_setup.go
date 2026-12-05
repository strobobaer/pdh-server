package extsync

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"pdh/internal/modules/ruesten"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Rüstzeit und Ordnung & Sauberkeit als Ziel des Abgleichs (0.82.101,
// Festlegungen 2, 4, 5, 6). Beide stehen in setup_times (Art kind); Verlauf
// und Kategorie laufen über ref_type bzw. Modul „setup“, die Verknüpfung trägt
// die Zielart (setup oder clean).
//
// Titel und Beschreibung gibt es an der Rüstzeit nicht: sie stehen zusammen im
// Vermerk (composeNote). Damit der Abgleich sie getrennt vergleichen kann,
// schreibt jede Übernahme ihren Wert in den Verlauf (Aktion „sync“, Feld title
// bzw. description); Read setzt sie daraus wieder zusammen, solange der
// Vermerk dazu passt (noteParts). Hat jemand den Vermerk im PDH geändert, gilt
// seine erste Zeile als Titel – der Abgleich sieht dann eine Änderung im PDH
// und überschreibt sie nicht.

// noteMaxRunes: Länge des Vermerks an Rüstzeit und Stillstand.
const noteMaxRunes = 1000

// Zeilenfehler, wenn an der Anlage schon eine Zeit derselben Art läuft
// (Festlegung 6: nicht angelegt, beim nächsten Lauf erneut versucht).
const (
	errSetupRunning    = "An der Anlage läuft schon eine Rüstzeit – die Zeile wird beim nächsten Lauf erneut versucht"
	errCleanRunning    = "An der Anlage läuft schon eine Ordnung & Sauberkeit – die Zeile wird beim nächsten Lauf erneut versucht"
	errDowntimeRunning = "An der Anlage läuft schon ein Stillstand – die Zeile wird beim nächsten Lauf erneut versucht"
)

// composeNote bildet den Vermerk aus Titel und Beschreibung: Titel (einzeilig)
// in der ersten Zeile, darunter die Beschreibung; höchstens noteMaxRunes
// Zeichen, Leerzeichen am Rand entfernt (so speichern ihn auch ruesten und
// stillstand, ein zweites Kürzen ändert nichts).
func composeNote(title, desc string) string {
	t := strings.Join(strings.Fields(title), " ")
	d := strings.TrimSpace(desc)
	note := t + d
	if t != "" && d != "" {
		note = t + "\n" + d
	}
	if r := []rune(note); len(r) > noteMaxRunes {
		note = string(r[:noteMaxRunes])
	}
	return strings.TrimSpace(note)
}

// noteParts liefert Titel und Beschreibung zum Vermerk: die zuletzt übernommenen
// Werte (hist), wenn der Vermerk genau aus ihnen besteht, sonst die erste Zeile
// als Titel und den Rest als Beschreibung.
func noteParts(note string, hist map[string]string) (title, desc string) {
	if t, d := hist["title"], hist["description"]; composeNote(t, d) == note {
		return t, d
	}
	if i := strings.IndexByte(note, '\n'); i >= 0 {
		return strings.TrimSpace(note[:i]), strings.TrimSpace(note[i+1:])
	}
	return note, ""
}

// rowQuerier ist der gemeinsame Teil von Pool und Transaktion.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// syncedParts liest die zuletzt übernommenen Titel und Beschreibung aus dem Verlauf.
func syncedParts(ctx context.Context, q rowQuerier, histRef, id string) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (field_name) field_name, COALESCE(new_value, '')
		FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND action = $3
		  AND field_name IN ('title', 'description')
		ORDER BY field_name, created_at DESC`, histRef, id, actionSync)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// beginSync startet eine schreibende Transaktion des Abgleichs (pdh.sync_origin,
// bei silent oder stillem Kontext – WithSilent – zusätzlich pdh.sync_silent).
func beginSync(ctx context.Context, db *pgxpool.Pool, silent bool) (pgx.Tx, error) {
	tx, err := connOf(ctx, db).Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_origin = '1'`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	if silent || IsSilent(ctx) {
		if _, err := tx.Exec(ctx, `SET LOCAL pdh.sync_silent = '1'`); err != nil {
			_ = tx.Rollback(ctx)
			return nil, err
		}
	}
	return tx, nil
}

// NoteArchivedSkipped: Vermerk, wenn das Fremdsystem einen archivierten Vorgang ändern
// will – archivierte Vorgänge sind schreibgeschützt (0.82.102), erst zurückholen.
const NoteArchivedSkipped = "Archiviert – Änderung aus dem Fremdsystem nicht übernommen"

// archivedSkipNote schreibt den Vermerk NoteArchivedSkipped – nicht noch einmal, wenn er
// schon der letzte Verlaufseintrag ist (jeder Lauf meldet dieselbe Abweichung).
func archivedSkipNote(ctx context.Context, q rowQuerier, histRef, id, user string) error {
	if _, err := q.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, message, created_by)
		SELECT $1::text, $2::uuid, $3::text, $4::text, $5::uuid
		 WHERE COALESCE((SELECT h.message FROM record_history h WHERE h.ref_type = $1::text AND h.ref_id = $2::uuid
		                  ORDER BY h.created_at DESC, h.id DESC LIMIT 1), '') <> $4::text`,
		histRef, id, actionSync, NoteArchivedSkipped, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return nil
}

// historyNote schreibt einen Verlaufseintrag über q.
func historyNote(ctx context.Context, q rowQuerier, histRef, id, action, field, oldV, newV, message, user string) error {
	if _, err := q.Exec(ctx, noteSQL, histRef, id, action, nilIfEmpty(field), oldV, newV, message, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
	}
	return nil
}

// syncedClosedAt liefert den Wert, den der Abgleich zuletzt als „Beendet am“
// übernommen hat (Verlauf, Aktion „sync“, Feld closed_at; "" = keiner). Stimmt
// er mit dem jetzigen Ende bzw. der Lösungszeit überein, kam diese aus dem
// Abgleich – nur dann leert bzw. öffnet ein leeres Feld im Fremdsystem wieder.
// Abgelehnte Werte (Vermerk noteClosedRejected) zählen nicht.
func syncedClosedAt(ctx context.Context, q rowQuerier, histRef, id string) (string, error) {
	var v string
	err := q.QueryRow(ctx, `SELECT COALESCE(new_value, '') FROM record_history
		WHERE ref_type = $1 AND ref_id = $2::uuid AND action = $3 AND field_name = 'closed_at'
		  AND left(COALESCE(message, ''), length($4)) <> $4
		ORDER BY created_at DESC, id DESC LIMIT 1`, histRef, id, actionSync, noteClosedRejected).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// endRejected: das Ende wird nicht übernommen (Vermerk statt Zeilenfehler, die
// übrigen Felder der Zeile gehen weiter).
type endRejected struct{ msg string }

func (e *endRejected) Error() string { return e.msg }

// endFirst: „Beendet am“ vor dem Beginn übernehmen? Ja beim Leeren und wenn das
// neue Ende nach dem bisherigen Beginn liegt – so verletzt ein gleichzeitig
// verschobener Beginn nie „Ende nach Beginn“ in einem Zwischenstand.
func endFirst(nv string, start time.Time) bool {
	if nv == "" {
		return true
	}
	tm, ok := parseTime(nv)
	return ok && tm.Truncate(time.Microsecond).After(start)
}

// applyEndTx übernimmt „Beendet am“ (nv, leer = geleert) als Ende einer Rüstzeit
// bzw. eines Stillstands mit Beginn start und jetzigem Ende ov (PDH-Form). set
// schreibt das Ende (nil = läuft wieder). Geleert wird nur ein Ende, das aus dem
// Abgleich kam (syncedClosedAt) oder zurückgemeldet war (withOwnEnd) – ein anderes
// am Terminal oder von Hand gesetztes Ende bleibt. Ein Ende nicht nach dem Beginn und ein von set abgelehntes Ende
// (endRejected) stehen als Vermerk im Verlauf; die Zeile läuft weiter.
// Liefert das neue Ende und ob es geschrieben wurde.
func applyEndTx(ctx context.Context, tx pgx.Tx, histRef, id, nv, ov string, start time.Time,
	set func(end *time.Time) error, notes map[string]string, user string) (*time.Time, bool, error) {
	if nv == ov {
		return nil, false, nil
	}
	var end *time.Time
	if nv != "" {
		tm, ok := parseTime(nv)
		if !ok {
			return nil, false, fmt.Errorf("Wert ‚%s‘ für Feld ‚Beendet am‘ ist kein gültiger Zeitpunkt", nv)
		}
		tm = tm.Truncate(time.Microsecond)
		if nv = canonTime(tm); nv == ov {
			return nil, false, nil
		}
		if !tm.After(start) {
			return nil, false, historyNote(ctx, tx, histRef, id, actionSync, "closed_at", ov, nv, noteClosedBeforeStart, user)
		}
		end = &tm
	} else {
		last, err := syncedClosedAt(ctx, tx, histRef, id)
		if err != nil {
			return nil, false, fmt.Errorf("abgleich: ende lesen: %w", err)
		}
		if last != ov && !isOwnEnd(ctx) {
			return nil, false, nil // Ende nicht aus dem Abgleich: bleibt
		}
	}
	if err := set(end); err != nil {
		var rej *endRejected
		if errors.As(err, &rej) {
			return nil, false, historyNote(ctx, tx, histRef, id, actionSync, "closed_at", ov, nv, noteClosedRejected+rej.msg, user)
		}
		return nil, false, err
	}
	return end, true, historyNote(ctx, tx, histRef, id, actionSync, "closed_at", ov, nv, noteFor(notes, "closed_at"), user)
}

// noteTitleParts schreibt Titel und Beschreibung in den Verlauf, wo sie sich
// gegenüber old geändert haben (Grundlage von noteParts).
func noteTitleParts(ctx context.Context, q rowQuerier, histRef, id string, old, now, notes map[string]string, user string) error {
	for _, k := range []string{"title", "description"} {
		if old[k] == now[k] {
			continue
		}
		if err := historyNote(ctx, q, histRef, id, actionSync, k, old[k], now[k], noteFor(notes, k), user); err != nil {
			return err
		}
	}
	return nil
}

// setModuleCategory ersetzt die Kategorie eines Datensatzes (record_categories
// je Modul); leer entfernt sie.
func setModuleCategory(ctx context.Context, q rowQuerier, module, id, categoryID, user string) error {
	if _, err := q.Exec(ctx, `DELETE FROM record_categories WHERE module = $1 AND record_id = $2::uuid`, module, id); err != nil {
		return fmt.Errorf("abgleich: kategorie setzen: %w", err)
	}
	if categoryID == "" {
		return nil
	}
	if _, err := q.Exec(ctx, `INSERT INTO record_categories (module, record_id, category_id, created_by)
		VALUES ($1, $2::uuid, $3::uuid, $4) ON CONFLICT DO NOTHING`, module, id, categoryID, nilIfEmpty(user)); err != nil {
		return fmt.Errorf("abgleich: kategorie setzen: %w", err)
	}
	return nil
}

// moduleCategorySQL: erste Kategorie des Datensatzes (Spalte, Alias r.id).
func moduleCategorySQL(module, idCol string) string {
	return `COALESCE((SELECT rc.category_id::text FROM record_categories rc
		WHERE rc.module = '` + module + `' AND rc.record_id = ` + idCol + ` ORDER BY rc.category_id LIMIT 1), '')`
}

// importComment trägt einen Kommentar aus dem Fremdsystem als Verlaufseintrag
// ein (Rüstzeit und Stillstand haben keine Kommentartabelle) und liefert dessen
// Kennung.
func importComment(ctx context.Context, db *pgxpool.Pool, histRef, id string, c ImportedComment, user string) (string, error) {
	text := strings.TrimSpace(c.Text)
	if text == "" {
		return "", nil
	}
	at := time.Time{}
	if c.AtOK {
		at = c.At
	}
	tx, err := beginSync(ctx, db, false)
	if err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var cid string
	if err := tx.QueryRow(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by, created_at)
		VALUES ($1, $2::uuid, $3, 'comment', '', $4, $5, $6, COALESCE($7::timestamptz, now())) RETURNING id::text`,
		histRef, id, actionSync, text, "Kommentar aus dem Fremdsystem: "+commentBody(c), nilIfEmpty(user), atOrNil(at)).Scan(&cid); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("abgleich: Kommentar eintragen: %w", err)
	}
	return cid, nil
}

// updateImportedHistory ändert einen als Verlaufseintrag übernommenen Kommentar
// (geänderter Text im Fremdsystem) und vermerkt es.
func updateImportedHistory(ctx context.Context, db *pgxpool.Pool, histRef, id, entryID string, c ImportedComment, user string) error {
	text := strings.TrimSpace(c.Text)
	if text == "" || entryID == "" {
		return nil
	}
	tx, err := beginSync(ctx, db, false)
	if err != nil {
		return fmt.Errorf("abgleich: Kommentar ändern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	changed, err := updateHistoryEntry(ctx, tx, histRef, id, entryID, text, "Kommentar aus dem Fremdsystem: "+commentBody(c))
	if err != nil {
		return fmt.Errorf("abgleich: Kommentar ändern: %w", err)
	}
	if changed {
		if err := historyNote(ctx, tx, histRef, id, actionSync, "comment", "", text, noteCommentChanged, user); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: Kommentar ändern: %w", err)
	}
	return nil
}

// findOriginIn sucht den Datensatz über den Herkunftseintrag (wie recordTarget).
// cond: weitere Bedingung am Datensatz (Alias r), "" = keine.
func findOriginIn(ctx context.Context, db *pgxpool.Pool, histRef, table, cond, profileID, foreignKey string) (string, bool, error) {
	prefix := profileID + "|" + foreignKey + "|"
	var id string
	err := db.QueryRow(ctx, `SELECT h.ref_id::text FROM record_history h
		JOIN `+table+` r ON r.id = h.ref_id
		WHERE h.ref_type = $1 AND h.action = $2 AND left(h.message, length($3)) = $3`+cond+`
		ORDER BY h.created_at, h.id LIMIT 1`, histRef, actionOrigin, prefix).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("abgleich: herkunft suchen: %w", err)
	}
	return id, true, nil
}

// sortedKeys: Schlüssel in fester Reihenfolge (gleicher Verlauf bei jedem Lauf).
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ── Rüstzeit / Ordnung & Sauberkeit ──────────────────────────────────────

// setupRef ist ref_type im Verlauf und Modul der Kategorie für beide Arten.
const setupRef = "setup"

type setupTarget struct {
	db   *pgxpool.Pool
	st   *ruesten.Store
	kind string // RefSetup oder RefClean (= ruesten.KindSetup/KindClean)
}

// NewSetupTarget liefert das Ziel Rüstzeit (kind RefSetup) bzw. Ordnung &
// Sauberkeit (kind RefClean). Angelegt wird über ruesten.Store.CreateTx
// (Herkunft Abgleich: keine Überwachung, keine Störung durch Rüsten).
func NewSetupTarget(db *pgxpool.Pool, st *ruesten.Store, kind string) Target {
	if kind != RefClean {
		kind = RefSetup
	}
	return &setupTarget{db: db, st: st, kind: kind}
}

func (t *setupTarget) runningErr() string {
	if t.kind == RefClean {
		return errCleanRunning
	}
	return errSetupRunning
}

// reasonFor: Grund für die Zeit. Rüstzeit: der zugeordnete Rüstgrund (Pflicht).
// Ordnung & Sauberkeit: immer "" – CreateTx setzt den mitgelieferten Grund
// clean_default (der Feldsatz hat keinen Rüstgrund).
func (t *setupTarget) reasonFor(reason string) string {
	if t.kind != RefSetup {
		return ""
	}
	return strings.TrimSpace(reason)
}

func (t *setupTarget) Create(ctx context.Context, values map[string]string, systemUser, origin string, opt CreateOptions) (string, error) {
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
	reason := t.reasonFor(values["setup_reason_id"])
	if t.kind == RefSetup && reason == "" {
		return "", errors.New(errKindNoReason)
	}
	title, desc := strings.TrimSpace(values["title"]), strings.TrimSpace(values["description"])
	end, endNote, err := createEnd(values["closed_at"], start)
	if err != nil {
		return "", err
	}
	e, err := t.st.CreateTx(ctx, tx, ruesten.ManualInput{InfraID: infra, ReasonID: reason, Note: composeNote(title, desc),
		Origin: ruesten.OriginSync, Operator: values["reporter_name"], StartedAt: start, EndedAt: end, Kind: t.kind}, systemUser)
	if errors.Is(err, ruesten.ErrAlreadyRunning) {
		return "", errors.New(t.runningErr())
	}
	if err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	id := e.ID
	if opt.CreatedAt != nil {
		if _, err := tx.Exec(ctx, `UPDATE setup_times SET created_at = $2 WHERE id = $1::uuid`, id, *opt.CreatedAt); err != nil {
			return "", fmt.Errorf("anlegen (Anlagezeit): %w", err)
		}
	}
	if err := historyNote(ctx, tx, setupRef, id, actionOrigin, "", "", "", origin, systemUser); err != nil {
		return "", err
	}
	if err := noteTitleParts(ctx, tx, setupRef, id, map[string]string{}, map[string]string{"title": title, "description": desc}, nil, systemUser); err != nil {
		return "", err
	}
	if name := strings.TrimSpace(values["reporter_name"]); name != "" {
		if err := historyNote(ctx, tx, setupRef, id, actionSync, "reporter_name", "", name, "Gemeldet von "+name, systemUser); err != nil {
			return "", err
		}
	}
	if err := noteCreateEnd(ctx, tx, setupRef, id, end, endNote, systemUser); err != nil {
		return "", err
	}
	if cat := strings.TrimSpace(values["category_id"]); cat != "" {
		if err := setModuleCategory(ctx, tx, setupRef, id, cat, systemUser); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("anlegen: %w", err)
	}
	return id, nil
}

// setupState ist der gelesene Stand samt den Angaben, die Apply prüft.
type setupState struct {
	values   map[string]string
	note     string
	status   string
	start    time.Time
	endedAt  *time.Time
	archived bool // archiviert: der Abgleich ändert nichts mehr (0.82.102)
}

// valuesDiffer: weicht ein Wert aus dem Fremdsystem vom gespeicherten Stand ab?
func valuesDiffer(cur, values map[string]string) bool {
	for k, v := range values {
		if strings.TrimSpace(v) != cur[k] {
			return true
		}
	}
	return false
}

func (t *setupTarget) read(ctx context.Context, q rowQuerier, id string, lock bool) (*setupState, error) {
	sql := `SELECT s.note, s.operator_name, s.infrastructure_id::text, s.reason_id::text, s.started_at, s.status, s.ended_at,
		s.archived_at IS NOT NULL, ` + moduleCategorySQL(setupRef, "s.id") + ` FROM setup_times s WHERE s.id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE OF s`
	}
	var st setupState
	var operator, infra, reason, category string
	var start time.Time
	err := q.QueryRow(ctx, sql, id).Scan(&st.note, &operator, &infra, &reason, &start, &st.status, &st.endedAt, &st.archived, &category)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	hist, err := syncedParts(ctx, q, setupRef, id)
	if err != nil {
		return nil, err
	}
	title, desc := noteParts(st.note, hist)
	st.values = map[string]string{"title": title, "description": desc, "reporter_name": operator,
		"infrastructure_id": infra, "started_at": canonTime(start), "category_id": category, "closed_at": ""}
	if st.endedAt != nil {
		st.values["closed_at"] = canonTime(*st.endedAt)
	}
	st.start = start
	if t.kind == RefSetup {
		st.values["setup_reason_id"] = reason // Ordnung & Sauberkeit: kein Feld Rüstgrund
	}
	return &st, nil
}

func (t *setupTarget) Read(ctx context.Context, id string) (map[string]string, error) {
	st, err := t.read(ctx, connOf(ctx, t.db), id, false)
	if err != nil {
		return nil, fmt.Errorf("abgleich: %s lesen: %w", t.kind, err)
	}
	return st.values, nil
}

func (t *setupTarget) Apply(ctx context.Context, id string, values, notes map[string]string, systemUser string) error {
	tx, err := beginSync(ctx, t.db, false)
	if err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", t.kind, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	cur, err := t.read(ctx, tx, id, true)
	if err != nil {
		return fmt.Errorf("abgleich: %s ändern: %w", t.kind, err)
	}
	if cur.archived { // archiviert: schreibgeschützt, nur Vermerk (0.82.102)
		if !valuesDiffer(cur.values, values) {
			return nil
		}
		if err := archivedSkipNote(ctx, tx, setupRef, id, systemUser); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	old := cur.values
	set := func(field, expr string, arg any, oldV, newV string) error {
		if _, err := tx.Exec(ctx, `UPDATE setup_times SET `+expr+`, updated_at = now(), updated_by = NULLIF($3, '')::uuid
			WHERE id = $1::uuid`, id, arg, systemUser); err != nil {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23505" {
				return errors.New(t.runningErr())
			}
			return fmt.Errorf("abgleich: %s ändern (%s): %w", t.kind, field, fieldDBError(Fields(t.kind), field, err))
		}
		return historyNote(ctx, tx, setupRef, id, actionSync, field, oldV, newV, noteFor(notes, field), systemUser)
	}
	// „Beendet am“ = Ende (ruesten.SetEndTx: Status läuft/beendet, eigener Verlauf).
	closeVal, hasClose := values["closed_at"]
	closeVal = strings.TrimSpace(closeVal)
	applyEnd := func() error {
		end, ok, err := applyEndTx(ctx, tx, setupRef, id, closeVal, old["closed_at"], cur.start, func(end *time.Time) error {
			err := t.st.SetEndTx(ctx, tx, id, end, systemUser, "aus dem Fremdsystem")
			switch {
			case errors.Is(err, ruesten.ErrAlreadyRunning):
				return errors.New(t.runningErr())
			case errors.Is(err, ruesten.ErrReadOnly):
				return &endRejected{msg: err.Error()}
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
	// Titel und Beschreibung bilden zusammen den Vermerk.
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
			if _, err := tx.Exec(ctx, `UPDATE setup_times SET note = $2, updated_at = now(), updated_by = NULLIF($3, '')::uuid
				WHERE id = $1::uuid`, id, note, systemUser); err != nil {
				return fmt.Errorf("abgleich: %s ändern (Vermerk): %w", t.kind, err)
			}
		}
		if err := noteTitleParts(ctx, tx, setupRef, id, old, now, notes, systemUser); err != nil {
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
			nv = ruesten.TrimOperator(nv)
			if nv == old[k] {
				continue
			}
			if err := set(k, "operator_name = $2", nv, old[k], nv); err != nil {
				return err
			}
		case "infrastructure_id":
			if nv == "" {
				continue // Pflicht: wird nie geleert
			}
			if err := set(k, "infrastructure_id = $2::uuid", nv, old[k], nv); err != nil {
				return err
			}
		case "setup_reason_id":
			reason := t.reasonFor(nv)
			if reason == "" || reason == old[k] {
				continue // Pflicht bei der Rüstzeit; Ordnung & Sauberkeit behält clean_default
			}
			if err := set(k, "reason_id = $2::uuid", reason, old[k], reason); err != nil {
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
			if cur.status == ruesten.StatusFault {
				return errors.New("Beginn einer Rüstzeit mit Störmeldung ist nicht änderbar")
			}
			if cur.endedAt != nil && !cur.endedAt.After(tm) {
				return errors.New("Beginn liegt nicht vor dem Ende der Rüstzeit")
			}
			if err := set(k, "started_at = $2", tm, old[k], canonTime(tm)); err != nil {
				return err
			}
			cur.start = tm
		case "category_id":
			if err := setModuleCategory(ctx, tx, setupRef, id, nv, systemUser); err != nil {
				return err
			}
			if err := historyNote(ctx, tx, setupRef, id, actionSync, k, old[k], nv, noteFor(notes, k), systemUser); err != nil {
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
		return fmt.Errorf("abgleich: %s ändern: %w", t.kind, err)
	}
	return nil
}

// createEnd: Ende beim Anlegen aus „Beendet am“ (nil = läuft). Liegt es nicht
// nach dem Beginn, wird ohne Ende angelegt und note nennt den Wert für den
// Vermerk.
func createEnd(v string, start time.Time) (end *time.Time, note string, err error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, "", nil
	}
	tm, ok := parseTime(v)
	if !ok {
		return nil, "", fmt.Errorf("Wert ‚%s‘ für Feld ‚Beendet am‘ ist kein gültiger Zeitpunkt", v)
	}
	tm = tm.Truncate(time.Microsecond)
	if !tm.After(start.Truncate(time.Microsecond)) {
		return nil, canonTime(tm), nil
	}
	return &tm, "", nil
}

// noteCreateEnd schreibt beim Anlegen den Verlauf zu „Beendet am“: das
// übernommene Ende (Grundlage von syncedClosedAt) bzw. den abgelehnten Wert.
func noteCreateEnd(ctx context.Context, q rowQuerier, histRef, id string, end *time.Time, rejected, user string) error {
	switch {
	case end != nil:
		return historyNote(ctx, q, histRef, id, actionSync, "closed_at", "", canonTime(*end), noteApplied, user)
	case rejected != "":
		return historyNote(ctx, q, histRef, id, actionSync, "closed_at", "", rejected, noteClosedBeforeStart, user)
	}
	return nil
}

func (t *setupTarget) Note(ctx context.Context, id, action, field, oldV, newV, message, systemUser string) error {
	return historyNote(ctx, t.db, setupRef, id, action, field, oldV, newV, message, systemUser)
}

// AddImported: Rüstzeit und Stillstand haben weder Kommentare noch Maßnahmen
// noch Ursache – jeder Kommentar wird ein Verlaufseintrag (EffectiveCommentTarget).
func (t *setupTarget) AddImported(ctx context.Context, id string, c ImportedComment, _, systemUser string) (string, error) {
	return importComment(ctx, t.db, setupRef, id, c, systemUser)
}

func (t *setupTarget) UpdateImported(ctx context.Context, id, entryID string, c ImportedComment, _, systemUser string) error {
	return updateImportedHistory(ctx, t.db, setupRef, id, entryID, c, systemUser)
}

// MoveImported: es gibt nur den Verlaufseintrag – nichts zu verschieben.
func (t *setupTarget) MoveImported(_ context.Context, _, entryID, _, _ string, _ ImportedComment, _ string) (string, error) {
	return entryID, nil
}

func (t *setupTarget) FindOrigin(ctx context.Context, profileID, foreignKey string) (string, bool, error) {
	return findOriginIn(ctx, t.db, setupRef, "setup_times", ` AND r.kind = '`+t.kind+`'`, profileID, foreignKey)
}

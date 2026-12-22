package extsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/listsort"
)

// Store speichert Profile, Zuordnungen, Verknüpfungen, Warteliste und Läufe.
type Store struct{ db *pgxpool.Pool }

// NewStore legt einen Speicher auf dem Datenbankpool an.
func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// ── Hilfen ───────────────────────────────────────────────────────────────

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// decodeMap liest ein JSONB-Objekt; NULL und leer ergeben eine leere Map.
func decodeMap(b []byte) (map[string]string, error) {
	m := map[string]string{}
	if len(b) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m == nil { // JSON "null"
		m = map[string]string{}
	}
	return m, nil
}

func encodeMap(m map[string]string) []byte {
	if m == nil {
		return []byte("{}")
	}
	b, _ := json.Marshal(m)
	return b
}

func notFound(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("abgleich: %s: %w", what, ErrNotFound)
	}
	return fmt.Errorf("abgleich: %s: %w", what, err)
}

// ── Profile ──────────────────────────────────────────────────────────────

const profileCols = `id::text, name, connection_id::text, department_id::text, target_type,
	row_target_column, row_target_fault_value, row_target_rule,
	source_schema, source_table, key_columns, COALESCE(change_column, ''), change_kind, created_column,
	filter_sql, window_days, defaults, comment_table, interval_minutes, max_new,
	state, state_note, test_dry_at, test_write_at, next_run_at, cursor, fail_count, notify_from, time_zone,
	template, row_target_rules, row_target_default, comment_rules, comments_from, feedback, feedback_from, ack_reply`

func scanProfile(row pgx.Row) (*Profile, error) {
	var p Profile
	var defaults, comment, rule, rules, crules, feedback, ack []byte
	if err := row.Scan(&p.ID, &p.Name, &p.ConnectionID, &p.DepartmentID, &p.TargetType,
		&p.RowTargetColumn, &p.RowTargetFaultValue, &rule,
		&p.SourceSchema, &p.SourceTable, &p.KeyColumns, &p.ChangeColumn, &p.ChangeKind, &p.CreatedColumn,
		&p.FilterSQL, &p.WindowDays, &defaults, &comment, &p.IntervalMinutes, &p.MaxNew,
		&p.State, &p.StateNote, &p.TestDryAt, &p.TestWriteAt, &p.NextRunAt, &p.Cursor, &p.FailCount, &p.NotifyFrom, &p.TimeZone,
		&p.Template, &rules, &p.RowDefault, &crules, &p.CommentsFrom, &feedback, &p.FeedbackFrom, &ack); err != nil {
		return nil, err
	}
	p.RowRule = parseRowRule(rule)
	p.RowRules = parseTargetRules(rules)
	p.CommentRules = parseCommentRules(crules)
	var err error
	if p.Defaults, err = decodeMap(defaults); err != nil {
		return nil, fmt.Errorf("vorgaben: %w", err)
	}
	if p.Feedback, err = parseFeedback(feedback); err != nil {
		return nil, err
	}
	if p.AckReply, err = parseAckReply(ack); err != nil {
		return nil, err
	}
	if len(comment) > 0 && string(comment) != "null" {
		var ct CommentTable
		if err := json.Unmarshal(comment, &ct); err != nil {
			return nil, fmt.Errorf("kommentartabelle: %w", err)
		}
		p.CommentTable = &ct
		p.CommentTable = p.SavedCommentTable()
	}
	return &p, nil
}

func (s *Store) queryProfiles(ctx context.Context, what, sql string, args ...any) ([]Profile, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("abgleich: %s: %w", what, err)
	}
	defer rows.Close()
	out := []Profile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, fmt.Errorf("abgleich: %s: %w", what, err)
		}
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: %s: %w", what, err)
	}
	return out, nil
}

// ListProfiles liefert alle Profile nach Name.
func (s *Store) ListProfiles(ctx context.Context) ([]Profile, error) {
	return s.queryProfiles(ctx, "profile laden", `SELECT `+profileCols+` FROM sync_profiles ORDER BY name, created_at`)
}

// GetProfile lädt ein Profil; fehlt es, kommt ErrNotFound.
func (s *Store) GetProfile(ctx context.Context, id string) (*Profile, error) {
	p, err := scanProfile(s.db.QueryRow(ctx, `SELECT `+profileCols+` FROM sync_profiles WHERE id = $1`, id))
	if err != nil {
		return nil, notFound(err, "profil laden")
	}
	return p, nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// SaveProfile legt ein Profil an (p.ID leer, die ID wird gesetzt) oder ändert es.
// Die Quelle (Verbindung, Schema, Tabelle, Schlüsselspalten) ist fest, sobald
// das Profil eine Verknüpfung hat (R31): eine Änderung daran wird ganz
// abgelehnt (ErrSourceLocked), sonst träfen alte Schlüssel fremde Zeilen.
// Ändert sich Verbindung, Ziel, Abteilung, Quelle, Schlüssel, Änderungsspalte,
// Anlagedatum-Spalte (sie entscheidet, was still angelegt wird), Zeitzone,
// Filter, Zeitfenster, Vorgaben, Kommentartabelle oder Rückmeldung, wird das Profil
// wieder Entwurf; Testzeiten und Fortschrittsmarke werden geleert. Name, Takt und
// Höchstzahl ändern den Zustand nicht. Der Zustand selbst wird nur über SetState
// bzw. Arm gesetzt. Ändert sich die Zeitzone, wird zusätzlich seen_mark aller
// Verknüpfungen geleert: Die Änderungsmarke (Rohwert) bliebe sonst gleich und
// die mit der alten Zone gelesenen Zeitwerte würden nie berichtigt.
//
// feedback_from führt allein diese Funktion: jetzt, wenn die Rückmeldung
// eingeschaltet wird (Feedback.Active), leer, wenn sie aus ist, sonst
// unverändert. p.FeedbackFrom wird nicht übernommen.
func (s *Store) SaveProfile(ctx context.Context, p *Profile, userID string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	newID := p.ID == ""
	if err := saveProfileTx(ctx, tx, p, userID); err != nil {
		if newID {
			p.ID = ""
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		if newID {
			p.ID = ""
		}
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	return nil
}

// saveProfileTx: SaveProfile innerhalb einer Transaktion (WriteProfile).
func saveProfileTx(ctx context.Context, tx pgx.Tx, p *Profile, userID string) error {
	if p.IntervalMinutes <= 0 {
		p.IntervalMinutes = DefaultIntervalMinutes
	}
	// Takt nur 5 bis 30 Minuten (Entwurf 4.9).
	p.IntervalMinutes = min(max(p.IntervalMinutes, MinIntervalMinutes), MaxIntervalMinutes)
	if p.MaxNew <= 0 {
		p.MaxNew = DefaultMaxNew
	}
	if p.ChangeKind == "" {
		p.ChangeKind = "none"
	}
	keys := p.KeyColumns
	if keys == nil {
		keys = []string{}
	}
	var comment any
	if ct := p.SavedCommentTable(); ct != nil {
		b, _ := json.Marshal(ct)
		comment = b
	}
	defaults := encodeMap(p.Defaults)
	// Regel-Liste (0.82.101): Ist sie gesetzt, werden die alten Angaben (Ja/Nein-
	// Spalte, Störungsregel) geleert – sie werden nur noch gelesen.
	if len(p.RowRules) > 0 || p.RowDefault != "" {
		p.RowTargetColumn, p.RowTargetFaultValue, p.RowRule = "", "", RowRule{}
	}
	rule, err := marshalRowRule(p.RowRule)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	rules, err := marshalTargetRules(p.RowRules)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	// Ohne Kommentartabelle gibt es keine Kommentar-Regeln.
	if p.CommentTable == nil {
		p.CommentRules = nil
	}
	crules, err := marshalCommentRules(p.CommentRules)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	feedback, err := marshalFeedback(p.Feedback)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	if err := p.AckReply.Validate(); err != nil {
		return err
	}
	ack, err := marshalAckReply(p.AckReply)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}

	if p.ID == "" {
		err := tx.QueryRow(ctx, `INSERT INTO sync_profiles
			(name, connection_id, department_id, target_type, source_schema, source_table, key_columns,
			 change_column, change_kind, filter_sql, window_days, defaults, comment_table,
			 interval_minutes, max_new, created_by, created_column, time_zone,
			 row_target_column, row_target_fault_value, template, row_target_rule,
			 row_target_rules, row_target_default, comment_rules, feedback, feedback_from, ack_reply)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::jsonb,$13::jsonb,$14,$15,$16,$17,$18,$19,$20,$21,$22::jsonb,
			 $23::jsonb,$24,$25::jsonb,$26::jsonb,CASE WHEN $27::boolean THEN now() END,$28::jsonb)
			RETURNING id::text`,
			p.Name, p.ConnectionID, p.DepartmentID, p.TargetType, p.SourceSchema, p.SourceTable, keys,
			nilIfEmpty(p.ChangeColumn), p.ChangeKind, p.FilterSQL, p.WindowDays, defaults, comment,
			p.IntervalMinutes, p.MaxNew, nilIfEmpty(userID), p.CreatedColumn, p.TimeZone,
			p.RowTargetColumn, p.RowTargetFaultValue, p.Template, rule, rules, p.RowDefault, crules,
			feedback, p.Feedback.Active(), ack).Scan(&p.ID)
		if err != nil {
			return fmt.Errorf("abgleich: profil anlegen: %w", err)
		}
		return nil
	}

	// Rechte Seite eines UPDATE sieht immer die alten Werte: der Vergleich
	// "alt IS DISTINCT FROM neu" erkennt Änderungen an Quelle/Ziel.
	// Nur ausschalten ($28): Die Rückmeldung gilt dann als unverändert – das Profil bleibt
	// in seinem Zustand (Anwender 05.12.2026).
	const changed = `(connection_id, department_id, target_type, source_schema, source_table, key_columns,
			COALESCE(change_column, ''), change_kind, filter_sql, window_days, defaults, comment_table, created_column, time_zone,
			row_target_column, row_target_fault_value, template, row_target_rule,
			row_target_rules, row_target_default, comment_rules, CASE WHEN $28::boolean THEN $26::jsonb ELSE feedback END)
		IS DISTINCT FROM
		($2::uuid, $3::uuid, $4::text, $5::text, $6::text, $7::text[], $8::text, $9::text, $10::text, $11::int,
			$12::jsonb, $13::jsonb, $17::text, $18::text, $19::text, $20::text, $21::text, $22::jsonb,
			$23::jsonb, $24::text, $25::jsonb, $26::jsonb)`
	var oldZone, oldConn, oldSchema, oldTable string
	var oldKeys []string
	var oldFeedbackRaw []byte
	// FOR UPDATE wartet auf Transaktionen, die gerade eine Verknüpfung des Profils
	// anlegen (deren Fremdschlüsselprüfung hält FOR KEY SHARE), und hält neue auf,
	// bis hier entschieden ist: Prüfen und Ändern sind damit eins (R31).
	if err := tx.QueryRow(ctx, `SELECT time_zone, connection_id::text, source_schema, source_table, key_columns, feedback
		FROM sync_profiles WHERE id = $1 FOR UPDATE`, p.ID).Scan(&oldZone, &oldConn, &oldSchema, &oldTable, &oldKeys, &oldFeedbackRaw); err != nil {
		return notFound(err, "profil speichern")
	}
	oldFeedback, err := parseFeedback(oldFeedbackRaw)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	onlyOff := feedbackOnlyOff(oldFeedback, p.Feedback)
	if oldConn != p.ConnectionID || oldSchema != p.SourceSchema || oldTable != p.SourceTable || !sameStrings(oldKeys, keys) {
		var linked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sync_links WHERE profile_id = $1)`, p.ID).Scan(&linked); err != nil {
			return fmt.Errorf("abgleich: profil speichern: %w", err)
		}
		if linked {
			return ErrSourceLocked
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE sync_profiles SET
			state         = CASE WHEN `+changed+` THEN 'entwurf' ELSE state END,
			state_note    = CASE WHEN `+changed+` THEN '' ELSE state_note END,
			test_dry_at   = CASE WHEN `+changed+` THEN NULL ELSE test_dry_at END,
			test_write_at = CASE WHEN `+changed+` THEN NULL ELSE test_write_at END,
			cursor        = CASE WHEN `+changed+` THEN '' ELSE cursor END,
			fail_count    = CASE WHEN `+changed+` THEN 0 ELSE fail_count END,
			next_run_at   = CASE WHEN `+changed+` THEN NULL ELSE next_run_at END,
			connection_id = $2, department_id = $3, target_type = $4, source_schema = $5,
			source_table = $6, key_columns = $7, change_column = NULLIF($8, ''), change_kind = $9,
			filter_sql = $10, window_days = $11, defaults = $12::jsonb, comment_table = $13::jsonb,
			name = $14, interval_minutes = $15, max_new = $16, created_column = $17, time_zone = $18,
			row_target_column = $19, row_target_fault_value = $20, template = $21,
			row_target_rule = $22::jsonb,
			row_target_rules = $23::jsonb, row_target_default = $24,
			comment_rules = $25::jsonb, feedback = $26::jsonb,
			-- Neue oder umgestellte Kommentartabelle an einem schon einmal scharfen Profil:
			-- ihre Geschichte kommt still herein (commentCutoff).
			comments_from = CASE WHEN notify_from IS NOT NULL AND $13::jsonb IS NOT NULL AND (comment_table IS NULL
				OR jsonb_build_array(comment_table->'Schema', comment_table->'Table', comment_table->'FKColumn', comment_table->'TextColumn')
				<> jsonb_build_array($13::jsonb->'Schema', $13::jsonb->'Table', $13::jsonb->'FKColumn', $13::jsonb->'TextColumn'))
				THEN now() ELSE comments_from END,
			feedback_from = CASE WHEN $27::boolean THEN COALESCE(feedback_from, now()) END,
			ack_reply = $29::jsonb,
			updated_at = now()
		WHERE id = $1`,
		p.ID, p.ConnectionID, p.DepartmentID, p.TargetType, p.SourceSchema, p.SourceTable, keys,
		p.ChangeColumn, p.ChangeKind, p.FilterSQL, p.WindowDays, defaults, comment,
		p.Name, p.IntervalMinutes, p.MaxNew, p.CreatedColumn, p.TimeZone,
		p.RowTargetColumn, p.RowTargetFaultValue, p.Template, rule, rules, p.RowDefault, crules,
		feedback, p.Feedback.Active(), onlyOff, ack)
	if err != nil {
		return fmt.Errorf("abgleich: profil speichern: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: profil speichern: %w", ErrNotFound)
	}
	if oldFeedback.Active() && !p.Feedback.Active() {
		if err := discardFeedbackTx(ctx, tx, p.ID); err != nil {
			return err
		}
	}
	if oldZone != p.TimeZone {
		if _, err := tx.Exec(ctx, `UPDATE sync_links SET seen_mark = '', updated_at = now() WHERE profile_id = $1`, p.ID); err != nil {
			return fmt.Errorf("abgleich: profil speichern: %w", err)
		}
	}
	return nil
}

// Arm schaltet ein Profil scharf und setzt dabei den Stichtag notify_from auf
// dayStart, falls er noch fehlt (siehe Profile.NotifyFrom). dayStart ist
// DayStart(jetzt, Ort des Servers). Jeder Weg zum Zustand "scharf" geht hier
// entlang; SetState setzt nur die übrigen Zustände.
//
// Scharf schalten geht nur nach bestandenen Teststufen (Entwurf 4.6): aus
// "getestet" oder "angehalten" (fortsetzen), wenn der Trockenlauf und – falls
// das Profil ins Fremdsystem schreibt (NeedsWriteTest) – der Schreibversuch
// bestanden sind (test_dry_at/test_write_at gesetzt). Sonst *NotTestedError
// (errors.Is(err, ErrNotTested)) mit der fehlenden Stufe. Ein schon scharfes
// Profil bleibt scharf (nichts ändert sich außer einem fehlenden Stichtag).
// Prüfen und Schalten in einer Transaktion unter Zeilensperre.
func (s *Store) Arm(ctx context.Context, id string, dayStart time.Time) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: scharf schalten: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	ts, err := loadTestState(ctx, tx, id)
	if err != nil {
		return notFound(err, "scharf schalten")
	}
	// Maßnahmen ohne Kommentartabelle gingen nie hinaus (sie blieben in der Warteliste
	// hängen): so wird kein Profil scharf, auch wenn die Teststufen bestanden sind.
	if ts.actionsNoComments {
		return ErrFeedbackNoComments
	}
	if ts.state != StateArmed {
		switch {
		case !ts.dry:
			return &NotTestedError{Stage: TestStageDry}
		case ts.needsWrite && !ts.write:
			return &NotTestedError{Stage: TestStageWrite}
		case ts.state != StateTested && ts.state != StateHalted:
			// Entwurf trotz Testzeiten (kommt über MarkTest nicht vor): neu testen.
			return &NotTestedError{Stage: TestStageDry}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_profiles SET state = 'scharf', state_note = '',
			notify_from = COALESCE(notify_from, $2), updated_at = now() WHERE id = $1`, id, dayStart); err != nil {
		return fmt.Errorf("abgleich: scharf schalten: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: scharf schalten: %w", err)
	}
	return nil
}

// testState ist der Stand der Teststufen eines Profils (unter Zeilensperre gelesen).
type testState struct {
	state      string
	dry, write bool
	needsWrite bool
	// actionsNoComments: Maßnahmen als Kommentar übertragen, aber keine Kommentartabelle.
	actionsNoComments bool
}

// loadTestState liest Zustand und Testzeiten FOR UPDATE und bestimmt mit der
// Feldzuordnung, ob ein Schreibversuch nötig ist (NeedsWriteTest).
func loadTestState(ctx context.Context, tx pgx.Tx, id string) (*testState, error) {
	var ts testState
	var p Profile
	var comment, feedback []byte
	if err := tx.QueryRow(ctx, `SELECT state, test_dry_at IS NOT NULL, test_write_at IS NOT NULL,
			target_type, key_columns, comment_table, feedback
		FROM sync_profiles WHERE id = $1 FOR UPDATE`, id).Scan(&ts.state, &ts.dry, &ts.write,
		&p.TargetType, &p.KeyColumns, &comment, &feedback); err != nil {
		return nil, err
	}
	var err error
	if p.Feedback, err = parseFeedback(feedback); err != nil {
		return nil, err
	}
	if len(comment) > 0 && string(comment) != "null" {
		var ct CommentTable
		if err := json.Unmarshal(comment, &ct); err != nil {
			return nil, fmt.Errorf("kommentartabelle: %w", err)
		}
		p.CommentTable = &ct
		p.CommentTable = p.SavedCommentTable()
	}
	maps, err := listMaps(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	ts.needsWrite = NeedsWriteTest(maps, &p)
	ts.actionsNoComments = p.Feedback != nil && p.Feedback.Actions && (p.CommentTable == nil || p.CommentTable.Table == "" || p.CommentTable.ReadOnly)
	return &ts, nil
}

// MarkTest hält das Ergebnis einer Teststufe fest (stage TestStageDry oder
// TestStageWrite): bestanden setzt test_dry_at bzw. test_write_at auf jetzt,
// nicht bestanden leert es. Zustand: ein Entwurf wird "getestet", sobald der
// Trockenlauf und – falls das Profil schreibt (NeedsWriteTest) – der
// Schreibversuch bestanden sind; eine gescheiterte Stufe setzt ein getestetes
// Profil auf Entwurf zurück. Scharfe und angehaltene Profile behalten ihren
// Zustand (Testen schaltet nicht ab), nur die Zeiten werden gesetzt. Alles in
// einer Transaktion unter Zeilensperre.
func (s *Store) MarkTest(ctx context.Context, profileID, stage string, ok bool) error {
	col := map[string]string{TestStageDry: "test_dry_at", TestStageWrite: "test_write_at"}[stage]
	if col == "" {
		return fmt.Errorf("abgleich: teststufe %q ist unbekannt", stage)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: test festhalten: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	ts, err := loadTestState(ctx, tx, profileID)
	if err != nil {
		return notFound(err, "test festhalten")
	}
	if stage == TestStageDry {
		ts.dry = ok
	} else {
		ts.write = ok
	}
	state := ts.state
	switch {
	case state == StateDraft && ts.dry && (!ts.needsWrite || ts.write):
		state = StateTested
	case state == StateTested && !ok:
		state = StateDraft
	}
	note := "state_note"
	if state != ts.state {
		note = "''"
	}
	// col und note sind Festtexte (siehe oben), nie Eingaben.
	if _, err := tx.Exec(ctx, `UPDATE sync_profiles SET `+col+` = CASE WHEN $2 THEN now() END,
			state = $3, state_note = `+note+`, updated_at = now() WHERE id = $1`, profileID, ok, state); err != nil {
		return fmt.Errorf("abgleich: test festhalten: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: test festhalten: %w", err)
	}
	return nil
}

// SetState setzt Zustand und Hinweis eines Profils. "scharf" setzt allein Arm
// (mit der Prüfung der Teststufen); SetState lehnt es ab.
func (s *Store) SetState(ctx context.Context, id, state, note string) error {
	if state == StateArmed {
		return errors.New("abgleich: zustand setzen: scharf schalten nur über Arm")
	}
	tag, err := s.db.Exec(ctx, `UPDATE sync_profiles SET state = $2, state_note = $3, updated_at = now() WHERE id = $1`,
		id, state, note)
	if err != nil {
		return fmt.Errorf("abgleich: zustand setzen: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: zustand setzen: %w", ErrNotFound)
	}
	return nil
}

// DeleteProfile löscht ein Profil samt Zuordnung, Verknüpfungen, Warteliste und Läufen.
func (s *Store) DeleteProfile(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM sync_profiles WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("abgleich: profil löschen: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: profil löschen: %w", ErrNotFound)
	}
	return nil
}

// DueProfiles liefert scharfe Profile, deren nächster Lauf fällig ist.
func (s *Store) DueProfiles(ctx context.Context) ([]Profile, error) {
	return s.queryProfiles(ctx, "fällige profile laden", `SELECT `+profileCols+` FROM sync_profiles
		WHERE state = 'scharf' AND (next_run_at IS NULL OR next_run_at <= NOW())
		ORDER BY next_run_at NULLS FIRST, name`)
}

// SetSchedule speichert Fehlerzähler, nächsten Lauf und Fortschrittsmarke.
func (s *Store) SetSchedule(ctx context.Context, id string, failCount int, next time.Time, cursor string) error {
	tag, err := s.db.Exec(ctx, `UPDATE sync_profiles SET fail_count = $2, next_run_at = $3, cursor = $4 WHERE id = $1`,
		id, failCount, next, cursor)
	if err != nil {
		return fmt.Errorf("abgleich: zeitplan speichern: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: zeitplan speichern: %w", ErrNotFound)
	}
	return nil
}

// DemoteConnection stuft scharfe Profile einer Verbindung auf "getestet" zurück
// (Weg der Verbindung geändert); die Testzeiten werden geleert. Liefert die Anzahl.
func (s *Store) DemoteConnection(ctx context.Context, connectionID string) (int, error) {
	tag, err := s.db.Exec(ctx, `UPDATE sync_profiles SET state = 'getestet',
			state_note = 'Weg der Verbindung geändert', test_dry_at = NULL, test_write_at = NULL, updated_at = now()
		WHERE connection_id = $1 AND state = 'scharf'`, connectionID)
	if err != nil {
		return 0, fmt.Errorf("abgleich: verbindung zurückstufen: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// ── Feldzuordnung ────────────────────────────────────────────────────────

// ListMaps liefert die Feldzuordnung eines Profils nach Position.
func (s *Store) ListMaps(ctx context.Context, profileID string) ([]FieldMap, error) {
	return listMaps(ctx, s.db, profileID)
}

// mapQuerier: Pool oder Transaktion.
type mapQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listMaps(ctx context.Context, q mapQuerier, profileID string) ([]FieldMap, error) {
	rows, err := q.Query(ctx, `SELECT id::text, profile_id::text, foreign_column, pdh_field, direction,
			translate, fixed_value, position
		FROM sync_field_maps WHERE profile_id = $1 ORDER BY position, pdh_field`, profileID)
	if err != nil {
		return nil, fmt.Errorf("abgleich: zuordnung laden: %w", err)
	}
	defer rows.Close()
	out := []FieldMap{}
	for rows.Next() {
		var m FieldMap
		var tr []byte
		if err := rows.Scan(&m.ID, &m.ProfileID, &m.ForeignColumn, &m.PDHField, &m.Direction, &tr, &m.FixedValue, &m.Position); err != nil {
			return nil, fmt.Errorf("abgleich: zuordnung laden: %w", err)
		}
		if m.Translate, err = decodeMap(tr); err != nil {
			return nil, fmt.Errorf("abgleich: zuordnung laden: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: zuordnung laden: %w", err)
	}
	return out, nil
}

// ReplaceMaps ersetzt die Feldzuordnung eines Profils und setzt es auf Entwurf zurück.
func (s *Store) ReplaceMaps(ctx context.Context, profileID string, maps []FieldMap) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: zuordnung speichern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := replaceMapsTx(ctx, tx, profileID, maps); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: zuordnung speichern: %w", err)
	}
	return nil
}

// resetAfterMapsTx: Folge jeder gespeicherten Zuordnung – das Profil ist wieder Entwurf
// und muss neu getestet werden (auch ein scharfes oder angehaltenes).
func resetAfterMapsTx(ctx context.Context, tx pgx.Tx, profileID string) error {
	tag, err := tx.Exec(ctx, `UPDATE sync_profiles SET state = 'entwurf', state_note = '',
			test_dry_at = NULL, test_write_at = NULL, updated_at = now() WHERE id = $1`, profileID)
	if err != nil {
		return fmt.Errorf("abgleich: zuordnung speichern: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: zuordnung speichern: %w", ErrNotFound)
	}
	return nil
}

// replaceMapsTx: ReplaceMaps innerhalb einer Transaktion.
func replaceMapsTx(ctx context.Context, tx pgx.Tx, profileID string, maps []FieldMap) error {
	if err := resetAfterMapsTx(ctx, tx, profileID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sync_field_maps WHERE profile_id = $1`, profileID); err != nil {
		return fmt.Errorf("abgleich: zuordnung speichern: %w", err)
	}
	for _, m := range maps {
		dir := m.Direction
		if dir == "" {
			dir = DirIn
		}
		if _, err := tx.Exec(ctx, `INSERT INTO sync_field_maps
				(profile_id, foreign_column, pdh_field, direction, translate, fixed_value, position)
			VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7)`,
			profileID, m.ForeignColumn, m.PDHField, dir, encodeMap(m.Translate), m.FixedValue, m.Position); err != nil {
			return fmt.Errorf("abgleich: zuordnung speichern (%s): %w", m.PDHField, err)
		}
	}
	return nil
}

// ── Verknüpfungen ────────────────────────────────────────────────────────

const linkCols = `l.id::text, l.profile_id::text, l.foreign_key, l.ref_type, l.ref_id::text,
	l.seen_mark, l.seen_values, l.written_values, l.last_error, l.close_state`

func scanLink(row pgx.Row) (*Link, error) {
	var l Link
	var seen, written, closeState []byte
	if err := row.Scan(&l.ID, &l.ProfileID, &l.ForeignKey, &l.RefType, &l.RefID, &l.SeenMark, &seen, &written, &l.LastError, &closeState); err != nil {
		return nil, err
	}
	var err error
	if l.SeenValues, err = decodeMap(seen); err != nil {
		return nil, err
	}
	if l.WrittenValues, err = decodeMap(written); err != nil {
		return nil, err
	}
	if l.CloseState, err = parseCloseState(closeState); err != nil {
		return nil, err
	}
	return &l, nil
}

func (s *Store) queryLinks(ctx context.Context, what, sql string, args ...any) ([]Link, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("abgleich: %s: %w", what, err)
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("abgleich: %s: %w", what, err)
		}
		out = append(out, *l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: %s: %w", what, err)
	}
	return out, nil
}

// ReserveLink reserviert eine Verknüpfung für eine Fremdzeile (ref_id leer).
// Gleichzeitige Aufrufe sind sicher: genau einer erhält created=true, die
// übrigen die bestehende Verknüpfung.
func (s *Store) ReserveLink(ctx context.Context, profileID, foreignKey, refType string) (*Link, bool, error) {
	l, err := scanLink(s.db.QueryRow(ctx, `WITH ins AS (
			INSERT INTO sync_links (profile_id, foreign_key, ref_type) VALUES ($1, $2, $3)
			ON CONFLICT (profile_id, foreign_key) DO NOTHING RETURNING *)
		SELECT `+linkCols+` FROM ins l`, profileID, foreignKey, refType))
	if err == nil {
		return l, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, fmt.Errorf("abgleich: verknüpfung reservieren: %w", err)
	}
	l, err = scanLink(s.db.QueryRow(ctx, `SELECT `+linkCols+` FROM sync_links l
		WHERE l.profile_id = $1 AND l.foreign_key = $2`, profileID, foreignKey))
	if err != nil {
		return nil, false, notFound(err, "verknüpfung reservieren")
	}
	return l, false, nil
}

// AttachLink bindet eine reservierte Verknüpfung an den angelegten Datensatz.
func (s *Store) AttachLink(ctx context.Context, linkID, refID, seenMark string, seen map[string]string) error {
	return s.execLink(ctx, "verknüpfung anbinden", `UPDATE sync_links SET ref_id = $2, seen_mark = $3,
		seen_values = $4::jsonb, last_error = '', updated_at = now() WHERE id = $1`,
		linkID, refID, seenMark, encodeMap(seen))
}

// UpdateLinkSeen speichert Marke und zuletzt gesehene Fremdwerte.
func (s *Store) UpdateLinkSeen(ctx context.Context, linkID, seenMark string, seen map[string]string) error {
	return s.execLink(ctx, "verknüpfung aktualisieren", `UPDATE sync_links SET seen_mark = $2,
		seen_values = $3::jsonb, updated_at = now() WHERE id = $1`, linkID, seenMark, encodeMap(seen))
}

// UpdateLinkWritten setzt Ausgangswerte FELDWEISE (R23): written[k] = v für
// jedes Feld in written, auf dem aktuellen Stand der Zeile unter Zeilensperre.
// Andere Felder bleiben unverändert – auch solche, die ein gleichzeitiger
// hereinkommender Lauf eben gesetzt hat. seen_values, seen_mark und last_error
// bleiben unberührt (Vertrag Ausgang, siehe outbound.go).
func (s *Store) UpdateLinkWritten(ctx context.Context, linkID string, written map[string]string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: verknüpfung aktualisieren: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var cur []byte
	if err := tx.QueryRow(ctx, `SELECT written_values FROM sync_links WHERE id = $1 FOR UPDATE`, linkID).Scan(&cur); err != nil {
		return notFound(err, "verknüpfung aktualisieren")
	}
	m, err := decodeMap(cur)
	if err != nil {
		return fmt.Errorf("abgleich: verknüpfung aktualisieren: %w", err)
	}
	for k, v := range written {
		m[k] = v
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_links SET written_values = $2::jsonb, updated_at = now() WHERE id = $1`,
		linkID, encodeMap(m)); err != nil {
		return fmt.Errorf("abgleich: verknüpfung aktualisieren: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: verknüpfung aktualisieren: %w", err)
	}
	return nil
}

// MarkLinkForeignGone setzt den Endzustand LinkErrForeignGone, wenn das
// Hinausschreiben keine Zeile mehr trifft – die EINZIGE Stelle, an der der
// Ausgang last_error schreibt (Vertrag Ausgang, outbound.go). In EINER
// Transaktion: nur wenn die Marke noch nicht steht, wird sie gesetzt und note
// (falls nicht nil) in den Verlauf geschrieben; first sagt, ob das geschah. So
// steht die Meldung genau einmal im Verlauf. Der hereinkommende Lauf löscht die
// Marke, sobald er die Zeile wieder liest (wie bei seiner eigenen Marke).
func (s *Store) MarkLinkForeignGone(ctx context.Context, linkID string, note *HistoryNote) (first bool, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("abgleich: verknüpfung markieren: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE sync_links SET last_error = $2, updated_at = now() WHERE id = $1 AND last_error <> $2`,
		linkID, LinkErrForeignGone)
	if err != nil {
		return false, fmt.Errorf("abgleich: verknüpfung markieren: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil // schon markiert (oder Verknüpfung gelöscht)
	}
	if note != nil {
		if _, err := tx.Exec(ctx, noteSQL, note.RefType, note.RefID, note.Action, nilIfEmpty(note.Field),
			note.OldValue, note.NewValue, note.Message, nilIfEmpty(note.CreatedBy)); err != nil {
			return false, fmt.Errorf("abgleich: verlauf schreiben: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("abgleich: verknüpfung markieren: %w", err)
	}
	return true, nil
}

// SetLinkError speichert (oder löscht mit leerem Text) die letzte Fehlermeldung.
func (s *Store) SetLinkError(ctx context.Context, linkID, msg string) error {
	return s.execLink(ctx, "verknüpfungsfehler speichern", `UPDATE sync_links SET last_error = $2,
		updated_at = now() WHERE id = $1`, linkID, msg)
}

func (s *Store) execLink(ctx context.Context, what, sql string, args ...any) error {
	tag, err := connOf(ctx, s.db).Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("abgleich: %s: %w", what, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: %s: %w", what, ErrNotFound)
	}
	return nil
}

// LinkByRef sucht die (älteste) Verknüpfung eines PDH-Datensatzes samt Profil.
// Ein Datensatz kann von mehreren Profilen verknüpft sein: LinksByRef liefert alle.
func (s *Store) LinkByRef(ctx context.Context, refType, refID string) (*Link, *Profile, error) {
	l, err := scanLink(s.db.QueryRow(ctx, `SELECT `+linkCols+` FROM sync_links l
		WHERE l.ref_type = $1 AND l.ref_id = $2 ORDER BY l.created_at, l.id LIMIT 1`, refType, refID))
	if err != nil {
		return nil, nil, notFound(err, "verknüpfung laden")
	}
	p, err := s.GetProfile(ctx, l.ProfileID)
	if err != nil {
		return nil, nil, err
	}
	return l, p, nil
}

// LinksByRef liefert alle Verknüpfungen eines PDH-Datensatzes (älteste zuerst).
func (s *Store) LinksByRef(ctx context.Context, refType, refID string) ([]Link, error) {
	return s.queryLinks(ctx, "verknüpfungen laden", `SELECT `+linkCols+` FROM sync_links l
		WHERE l.ref_type = $1 AND l.ref_id = $2 ORDER BY l.created_at, l.id`, refType, refID)
}

// LinkByKey sucht die Verknüpfung einer Fremdzeile; fehlt sie, kommt ErrNotFound.
func (s *Store) LinkByKey(ctx context.Context, profileID, foreignKey string) (*Link, error) {
	l, err := scanLink(s.db.QueryRow(ctx, `SELECT `+linkCols+` FROM sync_links l
		WHERE l.profile_id = $1 AND l.foreign_key = $2`, profileID, foreignKey))
	if err != nil {
		return nil, notFound(err, "verknüpfung laden")
	}
	return l, nil
}

// LinkByID lädt eine Verknüpfung über ihre ID; fehlt sie, kommt ErrNotFound.
func (s *Store) LinkByID(ctx context.Context, id string) (*Link, error) {
	l, err := scanLink(connOf(ctx, s.db).QueryRow(ctx, `SELECT `+linkCols+` FROM sync_links l WHERE l.id = $1`, id))
	if err != nil {
		return nil, notFound(err, "verknüpfung laden")
	}
	return l, nil
}

// LinkedIDs liefert die Kennungen aller Verknüpfungen des Profils mit
// Datensatz (für das rückwirkende Anwenden: Fortschritt und „nicht mehr in der
// Quelle“).
func (s *Store) LinkedIDs(ctx context.Context, profileID string) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT id::text FROM sync_links WHERE profile_id = $1 AND ref_id IS NOT NULL`, profileID)
	if err != nil {
		return nil, fmt.Errorf("abgleich: verknüpfungen lesen: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("abgleich: verknüpfungen lesen: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: verknüpfungen lesen: %w", err)
	}
	return out, nil
}

// OrphanLinks liefert reservierte Verknüpfungen ohne angelegten Datensatz.
func (s *Store) OrphanLinks(ctx context.Context, profileID string) ([]Link, error) {
	return s.queryLinks(ctx, "reservierte verknüpfungen laden", `SELECT `+linkCols+` FROM sync_links l
		WHERE l.profile_id = $1 AND l.ref_id IS NULL ORDER BY l.created_at, l.id`, profileID)
}

// RetryLinks liefert Verknüpfungen eines Profils, die erneut zu versuchen sind:
// reserviert ohne Datensatz oder mit Fehler, außer Endzuständen (z. B. gelöschter
// PDH-Datensatz, LinkErrRecordGone) und wartenden rückwirkenden Meldungen
// (LinkErrBackfillWaiting, siehe BackfillLinks). Was auf eine Rückmeldung wartet
// (LinkErrFeedbackWaiting), kommt erst, wenn sie erledigt oder ausgeschaltet ist. Am
// längsten nicht angefasste zuerst; jeder Versuch setzt updated_at, so kommen alle
// reihum dran.
func (s *Store) RetryLinks(ctx context.Context, profileID string, limit int) ([]Link, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.queryLinks(ctx, "zu wiederholende verknüpfungen laden", `SELECT `+linkCols+` FROM sync_links l
		WHERE l.profile_id = $1 AND (l.ref_id IS NULL OR l.last_error <> '') AND NOT (l.last_error = ANY($2))
		  AND l.last_error <> $4
		  AND NOT (l.last_error = $5 AND EXISTS (SELECT 1 FROM sync_outbox o JOIN sync_profiles p ON p.id = l.profile_id AND p.feedback->>'close' = 'true'
			WHERE o.link_id = l.id AND o.done_at IS NULL AND o.kind IN ('close', 'reopen')))
		ORDER BY l.updated_at, l.id LIMIT $3`, profileID, terminalLinkErrors, limit, LinkErrBackfillWaiting, LinkErrFeedbackWaiting)
}

// BackfillLinks liefert reservierte rückwirkende Meldungen, die auf ihre
// Übernahme warten (LinkErrBackfillWaiting), älteste Reservierung zuerst.
func (s *Store) BackfillLinks(ctx context.Context, profileID string, limit int) ([]Link, error) {
	if limit <= 0 {
		return []Link{}, nil
	}
	return s.queryLinks(ctx, "wartende rückwirkende verknüpfungen laden", `SELECT `+linkCols+` FROM sync_links l
		WHERE l.profile_id = $1 AND l.ref_id IS NULL AND l.last_error = $2
		ORDER BY l.created_at, l.id LIMIT $3`, profileID, LinkErrBackfillWaiting, limit)
}

// ParkLink reserviert die Verknüpfung einer rückwirkenden Meldung, die erst ein
// späterer Lauf anlegt – in einem Befehl, reserviert samt Vormerkung oder gar
// nicht. Gibt es die Verknüpfung schon, bleibt sie unverändert (created = false).
func (s *Store) ParkLink(ctx context.Context, profileID, foreignKey, refType string) (bool, error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO sync_links (profile_id, foreign_key, ref_type, last_error)
		VALUES ($1, $2, $3, $4) ON CONFLICT (profile_id, foreign_key) DO NOTHING`,
		profileID, foreignKey, refType, LinkErrBackfillWaiting)
	if err != nil {
		return false, fmt.Errorf("abgleich: verknüpfung vormerken: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// terminalLinkErrors sind Endzustände: einmal gemeldet, nicht wiederholt.
var terminalLinkErrors = []string{LinkErrRecordGone, LinkErrForeignGone, LinkErrBadKey, LinkErrPurged}

// HistoryNote ist ein Verlaufseintrag (record_history).
type HistoryNote struct {
	RefType, RefID, Action, Field, OldValue, NewValue, Message, CreatedBy string
}

// InboundUpdate hält fest, was ein hereinkommender Abgleich an einer
// Verknüpfung speichert. nil bzw. leer = unverändert.
//
// written_values wird FELDWEISE geändert (R23), auf dem aktuellen Stand der
// Zeile unter Zeilensperre: andere Schreiber (Hinausschreiben) gehen nicht
// verloren. seen_values schreibt der hereinkommende Lauf (unter der Profilsperre),
// deshalb wird es ganz ersetzt; die Rückmeldung ändert dort nur ihre eigenen Felder
// (FinishClose, FinishReopen), nie gleichzeitig mit ihm (Schloss der Verbindung,
// Runner). last_error setzt das
// Hinausschreiben nur für den Endzustand LinkErrForeignGone (MarkLinkForeignGone);
// ein späteres LastError hier ("" nach erfolgreichem Lesen der Zeile) löst ihn.
type InboundUpdate struct {
	RefID      *string           // Datensatz anbinden
	RefType    string            // Art des Datensatzes; gehört immer zu RefID ("" = unverändert)
	SeenMark   *string           // Änderungsmarke
	Seen       map[string]string // zuletzt gesehene Fremdwerte (ganz ersetzt)
	WrittenSet map[string]string // Ausgangswert je Feld setzen
	WrittenDel map[string]string // Feld -> erwarteter Wert: nur löschen, wenn noch gleich
	LastError  *string           // Fehlertext ("" löscht)
	Notes      []HistoryNote     // Verlaufseinträge
	Outbox     map[string]string // Felder für einen Wartelisteneintrag "update"
	// Reopened: der Vorgang ist offen, der Stand der Rückmeldung (close_state) gilt nicht
	// mehr. Wartet schon wieder ein Beenden oder Wiederöffnen, bleibt er – es braucht ihn.
	Reopened bool
}

// SaveInbound schreibt Verknüpfung, Verlauf und Wartelisteneintrag in EINER
// Transaktion: scheitert etwas, bleibt alles beim alten und eine Wiederholung
// schreibt nichts doppelt. Beim rückwirkenden Anwenden ist es ein Sicherungspunkt in
// der Transaktion der Zeile (withRowTx).
func (s *Store) SaveInbound(ctx context.Context, linkID string, u InboundUpdate) error {
	tx, err := connOf(ctx, s.db).Begin(ctx)
	if err != nil {
		return fmt.Errorf("abgleich: verknüpfung speichern: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var seen any
	if u.Seen != nil {
		seen = encodeMap(u.Seen)
	}
	var curWritten []byte
	if err := tx.QueryRow(ctx, `SELECT written_values FROM sync_links WHERE id = $1 FOR UPDATE`, linkID).Scan(&curWritten); err != nil {
		return notFound(err, "verknüpfung speichern")
	}
	written, err := decodeMap(curWritten)
	if err != nil {
		return fmt.Errorf("abgleich: verknüpfung speichern: %w", err)
	}
	for k, want := range u.WrittenDel {
		if v, ok := written[k]; ok && v == want {
			delete(written, k)
		}
	}
	for k, v := range u.WrittenSet {
		written[k] = v
	}
	tag, err := tx.Exec(ctx, `UPDATE sync_links SET
			ref_id = COALESCE($2::uuid, ref_id),
			ref_type = COALESCE(NULLIF($7::text, ''), ref_type),
			seen_mark = COALESCE($3::text, seen_mark),
			seen_values = COALESCE($4::jsonb, seen_values),
			written_values = $5::jsonb,
			last_error = COALESCE($6::text, last_error),
			close_state = CASE WHEN $8::bool AND NOT EXISTS (SELECT 1 FROM sync_outbox o
				WHERE o.link_id = sync_links.id AND o.done_at IS NULL AND o.kind IN ('close', 'reopen')) THEN NULL ELSE close_state END,
			updated_at = now()
		WHERE id = $1`, linkID, u.RefID, u.SeenMark, seen, encodeMap(written), u.LastError, u.RefType, u.Reopened)
	if err != nil {
		return fmt.Errorf("abgleich: verknüpfung speichern: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: verknüpfung speichern: %w", ErrNotFound)
	}
	for _, n := range u.Notes {
		if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, n.RefType, n.RefID, n.Action, nilIfEmpty(n.Field),
			n.OldValue, n.NewValue, n.Message, nilIfEmpty(n.CreatedBy)); err != nil {
			return fmt.Errorf("abgleich: verlauf schreiben: %w", err)
		}
	}
	if len(u.Outbox) > 0 {
		b, _ := json.Marshal(map[string]any{"fields": u.Outbox})
		if _, err := tx.Exec(ctx, `INSERT INTO sync_outbox (link_id, kind, payload) VALUES ($1, $2, $3::jsonb)`,
			linkID, KindUpdate, b); err != nil {
			return fmt.Errorf("abgleich: eintrag einreihen: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("abgleich: verknüpfung speichern: %w", err)
	}
	return nil
}

// ── Warteliste ───────────────────────────────────────────────────────────

// Enqueue stellt einen Eintrag (update | comment) in die Warteliste.
func (s *Store) Enqueue(ctx context.Context, linkID, kind string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("abgleich: eintrag einreihen: %w", err)
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO sync_outbox (link_id, kind, payload) VALUES ($1, $2, $3::jsonb)`,
		linkID, kind, b); err != nil {
		return fmt.Errorf("abgleich: eintrag einreihen: %w", err)
	}
	return nil
}

// NextOutbox liefert fällige Einträge nach ID. Je Verknüpfung kommt nur der
// älteste offene Eintrag in Frage: ein späterer überholt nie einen früheren,
// der wartet oder fehlgeschlagen ist. Nur Profile im Zustand "scharf".
func (s *Store) NextOutbox(ctx context.Context, limit int) ([]OutboxItem, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(ctx, `SELECT o.id, o.link_id::text, o.kind, o.payload, o.attempts, o.last_error
		FROM sync_outbox o
		JOIN sync_links l ON l.id = o.link_id
		JOIN sync_profiles p ON p.id = l.profile_id
		WHERE o.done_at IS NULL AND o.next_try_at <= NOW() AND p.state = 'scharf'
		  AND o.id = (SELECT MIN(o2.id) FROM sync_outbox o2 WHERE o2.link_id = o.link_id AND o2.done_at IS NULL)
		ORDER BY o.id LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("abgleich: warteliste laden: %w", err)
	}
	defer rows.Close()
	out := []OutboxItem{}
	for rows.Next() {
		var it OutboxItem
		if err := rows.Scan(&it.ID, &it.LinkID, &it.Kind, &it.Payload, &it.Attempts, &it.LastError); err != nil {
			return nil, fmt.Errorf("abgleich: warteliste laden: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: warteliste laden: %w", err)
	}
	return out, nil
}

func (s *Store) execOutbox(ctx context.Context, what, sql string, args ...any) error {
	tag, err := s.db.Exec(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("abgleich: %s: %w", what, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: %s: %w", what, ErrNotFound)
	}
	return nil
}

// OutboxDone markiert einen Eintrag als erledigt.
func (s *Store) OutboxDone(ctx context.Context, id int64) error {
	return s.OutboxDoneNote(ctx, id, "")
}

// OutboxDoneNote markiert einen Eintrag als erledigt und behält note als Spur
// in last_error (z. B. "Meldung im Fremdsystem nicht mehr vorhanden" oder ein
// unlesbarer Eintrag); leer = erledigt ohne Besonderheit.
func (s *Store) OutboxDoneNote(ctx context.Context, id int64, note string) error {
	return s.execOutbox(ctx, "eintrag erledigen", `UPDATE sync_outbox SET done_at = now(), last_error = $2 WHERE id = $1`, id, note)
}

// OutboxFailed zählt einen Fehlversuch, merkt die Meldung und verschiebt den nächsten Versuch.
func (s *Store) OutboxFailed(ctx context.Context, id int64, msg string, retryIn time.Duration) error {
	return s.execOutbox(ctx, "fehlversuch speichern", `UPDATE sync_outbox SET attempts = attempts + 1, last_error = $2,
		next_try_at = NOW() + make_interval(secs => $3::double precision) WHERE id = $1`, id, msg, retryIn.Seconds())
}

// OutboxBeginSend merkt dauerhaft, dass ein Kommentar JETZT ins Fremdsystem
// eingefügt wird (sending_at), bevor der Befehl abgeht. Stand die Marke schon
// (ein früherer Versuch brach vielleicht nach dem Einfügen ab), bleibt sie und
// already = true: der Aufrufer fügt dann NICHT erneut ein (höchstens einmal).
func (s *Store) OutboxBeginSend(ctx context.Context, id int64) (already bool, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("abgleich: senden merken: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var at *time.Time
	if err := tx.QueryRow(ctx, `SELECT sending_at FROM sync_outbox WHERE id = $1 AND done_at IS NULL FOR UPDATE`, id).Scan(&at); err != nil {
		return false, notFound(err, "senden merken")
	}
	if at != nil {
		return true, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE sync_outbox SET sending_at = now() WHERE id = $1`, id); err != nil {
		return false, fmt.Errorf("abgleich: senden merken: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("abgleich: senden merken: %w", err)
	}
	return false, nil
}

// MarkOutboxStuck merkt, dass ein hängender Eintrag gemeldet ist, und schreibt
// note (falls nicht nil) in den Verlauf – in EINER Transaktion und nur beim
// ersten Mal (stuck_reported_at). first sagt, ob das geschah.
func (s *Store) MarkOutboxStuck(ctx context.Context, id int64, note *HistoryNote) (first bool, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("abgleich: hängenden eintrag melden: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	tag, err := tx.Exec(ctx, `UPDATE sync_outbox SET stuck_reported_at = now() WHERE id = $1 AND stuck_reported_at IS NULL`, id)
	if err != nil {
		return false, fmt.Errorf("abgleich: hängenden eintrag melden: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if note != nil {
		if _, err := tx.Exec(ctx, noteSQL, note.RefType, note.RefID, note.Action, nilIfEmpty(note.Field),
			note.OldValue, note.NewValue, note.Message, nilIfEmpty(note.CreatedBy)); err != nil {
			return false, fmt.Errorf("abgleich: verlauf schreiben: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("abgleich: hängenden eintrag melden: %w", err)
	}
	return true, nil
}

// OutboxClearSend löscht die Marke von OutboxBeginSend, wenn sicher ist, dass
// nichts eingefügt wurde (der Server hat den Befehl abgelehnt).
func (s *Store) OutboxClearSend(ctx context.Context, id int64) error {
	return s.execOutbox(ctx, "senden zurücksetzen", `UPDATE sync_outbox SET sending_at = NULL WHERE id = $1`, id)
}

// OutboxRetryNow macht einen Eintrag sofort wieder fällig.
func (s *Store) OutboxRetryNow(ctx context.Context, id int64) error {
	return s.execOutbox(ctx, "erneut versuchen", `UPDATE sync_outbox SET next_try_at = NOW() WHERE id = $1 AND done_at IS NULL`, id)
}

// OpenOutboxCount zählt die offenen Einträge eines Profils.
func (s *Store) OpenOutboxCount(ctx context.Context, profileID string) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id
		WHERE l.profile_id = $1 AND o.done_at IS NULL`, profileID).Scan(&n); err != nil {
		return 0, fmt.Errorf("abgleich: offene einträge zählen: %w", err)
	}
	return n, nil
}

// ── Läufe ────────────────────────────────────────────────────────────────

// StartRun legt einen Protokolleintrag an und liefert dessen ID.
func (s *Store) StartRun(ctx context.Context, profileID, direction string) (string, error) {
	var id string
	if err := s.db.QueryRow(ctx, `INSERT INTO sync_runs (profile_id, direction) VALUES ($1, $2) RETURNING id::text`,
		profileID, direction).Scan(&id); err != nil {
		return "", fmt.Errorf("abgleich: lauf starten: %w", err)
	}
	return id, nil
}

// FinishRun schließt den Lauf r.ID mit den Zählern ab.
func (s *Store) FinishRun(ctx context.Context, r *Run) error {
	errs := r.Errors
	if errs == nil {
		errs = []RunError{}
	}
	b, err := json.Marshal(errs)
	if err != nil {
		return fmt.Errorf("abgleich: lauf abschließen: %w", err)
	}
	tag, err := s.db.Exec(ctx, `UPDATE sync_runs SET finished_at = now(), n_new = $2, n_changed = $3, n_written = $4,
		n_failed = $5, skipped_reason = $6, errors = $7::jsonb, n_backfill = $8, n_archived = $9 WHERE id = $1`,
		r.ID, r.New, r.Changed, r.Written, r.Failed, r.SkippedReason, b, r.Backfilled, r.Archived)
	if err != nil {
		return fmt.Errorf("abgleich: lauf abschließen: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("abgleich: lauf abschließen: %w", ErrNotFound)
	}
	return nil
}

// ListRuns liefert die letzten Läufe eines Profils, neueste zuerst.
func (s *Store) ListRuns(ctx context.Context, profileID string, limit int) ([]Run, error) {
	return s.ListRunsSorted(ctx, profileID, limit, listsort.Newest)
}

// runsOrder: ORDER BY der Läufe aus festen Bausteinen je Sortierart (Liste „sync“: neueste,
// älteste, nach Richtung); alles andere gilt als „neueste zuerst“. Gleichstand: Kennung.
func runsOrder(m listsort.Mode) string {
	switch m {
	case listsort.Oldest:
		return "started_at ASC, id"
	case listsort.Kind:
		return "direction ASC, started_at DESC, id"
	}
	return "started_at DESC, id"
}

// ListRunsSorted liefert die Läufe eines Profils in der gewählten Sortierung; die Auswahl der
// letzten limit Läufe trifft die Datenbank (auch bei „älteste zuerst“).
func (s *Store) ListRunsSorted(ctx context.Context, profileID string, limit int, mode listsort.Mode) ([]Run, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `SELECT id::text, profile_id::text, direction, started_at, finished_at,
			n_new, n_changed, n_written, n_failed, n_backfill, n_archived, skipped_reason, errors
		FROM sync_runs WHERE profile_id = $1 ORDER BY `+runsOrder(mode)+` LIMIT $2`, profileID, limit)
	if err != nil {
		return nil, fmt.Errorf("abgleich: läufe laden: %w", err)
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		var errs []byte
		if err := rows.Scan(&r.ID, &r.ProfileID, &r.Direction, &r.StartedAt, &r.FinishedAt,
			&r.New, &r.Changed, &r.Written, &r.Failed, &r.Backfilled, &r.Archived, &r.SkippedReason, &errs); err != nil {
			return nil, fmt.Errorf("abgleich: läufe laden: %w", err)
		}
		if len(errs) > 0 {
			if err := json.Unmarshal(errs, &r.Errors); err != nil {
				return nil, fmt.Errorf("abgleich: läufe laden: %w", err)
			}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: läufe laden: %w", err)
	}
	return out, nil
}

// ── Läufe des Taktgebers ─────────────────────────────────────────────────

// NoteSkip hält einen übersprungenen Lauf fest (Weg nicht bereit, Datenbank
// nicht erreichbar, Warteposition). Steht derselbe Grund schon im letzten Lauf
// dieser Richtung, wird nur dessen Ende aktualisiert: gleiche Gründe
// hintereinander ergeben EINEN Eintrag (Beginn = erstes, Ende = letztes Mal).
func (s *Store) NoteSkip(ctx context.Context, profileID, direction, reason string) error {
	_, err := s.db.Exec(ctx, `WITH last AS (
			SELECT id, skipped_reason, n_new + n_changed + n_written + n_failed + n_backfill + n_archived AS n
			FROM sync_runs WHERE profile_id = $1::uuid AND direction = $2::text
			ORDER BY started_at DESC, id DESC LIMIT 1),
		upd AS (
			UPDATE sync_runs r SET finished_at = now() FROM last
			WHERE r.id = last.id AND last.skipped_reason = $3::text AND last.n = 0 RETURNING r.id)
		INSERT INTO sync_runs (profile_id, direction, finished_at, skipped_reason)
		SELECT $1::uuid, $2::text, now(), $3::text WHERE NOT EXISTS (SELECT 1 FROM upd)`,
		profileID, direction, reason)
	if err != nil {
		return fmt.Errorf("abgleich: übersprungenen lauf speichern: %w", err)
	}
	return nil
}

// LastInboundAttempt liefert, wann für das Profil zuletzt ein hereinkommender
// Lauf lief oder versucht wurde. Einträge der Warteposition (skipPrefix) zählen
// nicht. ok = false: noch nie.
func (s *Store) LastInboundAttempt(ctx context.Context, profileID, skipPrefix string) (at time.Time, ok bool, err error) {
	var t *time.Time
	if err := s.db.QueryRow(ctx, `SELECT max(COALESCE(finished_at, started_at)) FROM sync_runs
		WHERE profile_id = $1 AND direction = 'herein' AND left(skipped_reason, length($2::text)) <> $2::text`,
		profileID, skipPrefix).Scan(&t); err != nil {
		return time.Time{}, false, fmt.Errorf("abgleich: letzten lauf lesen: %w", err)
	}
	if t == nil {
		return time.Time{}, false, nil
	}
	return *t, true, nil
}

// outRunWindow: so lange sammelt ein Eintrag "hinaus" die Durchgänge der
// Warteliste eines Profils, damit die Liste der Läufe nicht vollläuft.
const outRunWindow = 5 * time.Minute

// outRunMaxErrors: so viele Fehler behält ein gesammelter Eintrag höchstens.
const outRunMaxErrors = 50

// AddOutboundRun zählt einen Durchgang der Warteliste (geschriebene und
// fehlgeschlagene Einträge) zum laufenden Eintrag "hinaus" des Profils; ist der
// älter als outRunWindow, entsteht ein neuer.
func (s *Store) AddOutboundRun(ctx context.Context, profileID string, written, failed int, errs []RunError) error {
	if errs == nil {
		errs = []RunError{}
	}
	b, err := json.Marshal(errs)
	if err != nil {
		return fmt.Errorf("abgleich: durchgang speichern: %w", err)
	}
	_, err = s.db.Exec(ctx, `WITH last AS (
			SELECT id FROM sync_runs
			WHERE profile_id = $1::uuid AND direction = 'hinaus' AND skipped_reason = ''
			  AND started_at > now() - make_interval(secs => $5::double precision)
			ORDER BY started_at DESC, id DESC LIMIT 1),
		upd AS (
			UPDATE sync_runs r SET finished_at = now(), n_written = r.n_written + $2::int, n_failed = r.n_failed + $3::int,
				errors = CASE WHEN jsonb_array_length(r.errors) >= $6::int THEN r.errors ELSE r.errors || $4::jsonb END
			FROM last WHERE r.id = last.id RETURNING r.id)
		INSERT INTO sync_runs (profile_id, direction, finished_at, n_written, n_failed, errors)
		SELECT $1::uuid, 'hinaus', now(), $2::int, $3::int, $4::jsonb WHERE NOT EXISTS (SELECT 1 FROM upd)`,
		profileID, written, failed, b, outRunWindow.Seconds(), outRunMaxErrors)
	if err != nil {
		return fmt.Errorf("abgleich: durchgang speichern: %w", err)
	}
	return nil
}

// ── Warteliste im Cockpit ────────────────────────────────────────────────

// OutboxEntry ist ein offener Eintrag der Warteliste zur Anzeige im Cockpit.
type OutboxEntry struct {
	ID         int64
	Kind       string
	Attempts   int
	LastError  string
	NextTryAt  time.Time
	CreatedAt  time.Time
	ForeignKey string
	RefID      *string
	RefType    string // Zielart der Verknüpfung (leer bei alten: Profilziel)
	Action     bool   // Kommentar aus einer Maßnahme (Rückmeldung, 0.82.109)
}

// OpenOutbox liefert die offenen Einträge eines Profils: zuerst die mit
// Fehlversuchen, dann nach Reihenfolge; höchstens limit (0 = 50).
func (s *Store) OpenOutbox(ctx context.Context, profileID string, limit int) ([]OutboxEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `SELECT o.id, o.kind, o.attempts, o.last_error, o.next_try_at, o.created_at, l.foreign_key, l.ref_id::text,
			COALESCE(l.ref_type, ''), COALESCE(o.payload->>'action', '') = 'true'
		FROM sync_outbox o JOIN sync_links l ON l.id = o.link_id
		WHERE l.profile_id = $1 AND o.done_at IS NULL
		ORDER BY (o.attempts > 0) DESC, o.id LIMIT $2`, profileID, limit)
	if err != nil {
		return nil, fmt.Errorf("abgleich: warteliste laden: %w", err)
	}
	defer rows.Close()
	out := []OutboxEntry{}
	for rows.Next() {
		var e OutboxEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Attempts, &e.LastError, &e.NextTryAt, &e.CreatedAt, &e.ForeignKey, &e.RefID, &e.RefType, &e.Action); err != nil {
			return nil, fmt.Errorf("abgleich: warteliste laden: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("abgleich: warteliste laden: %w", err)
	}
	return out, nil
}

// OutboxRetryNowIn macht einen offenen Eintrag sofort wieder fällig – nur, wenn
// er zum Profil gehört (sonst ErrNotFound).
func (s *Store) OutboxRetryNowIn(ctx context.Context, profileID string, id int64) error {
	return s.execOutbox(ctx, "erneut versuchen", `UPDATE sync_outbox o SET next_try_at = NOW()
		FROM sync_links l WHERE l.id = o.link_id AND l.profile_id = $1 AND o.id = $2 AND o.done_at IS NULL`, profileID, id)
}

// LinkOpenCount zählt die offenen Einträge einer Verknüpfung.
func (s *Store) LinkOpenCount(ctx context.Context, linkID string) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM sync_outbox WHERE link_id = $1 AND done_at IS NULL`, linkID).Scan(&n); err != nil {
		return 0, fmt.Errorf("abgleich: offene einträge zählen: %w", err)
	}
	return n, nil
}

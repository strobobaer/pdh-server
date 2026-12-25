package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Stände.
const (
	StateDraft    = "draft"
	StateReleased = "released"
	StateSent     = "sent"
)

var (
	ErrNotFound    = errors.New("protokoll nicht gefunden")
	ErrHasDraft    = errors.New("zu diesem Protokoll gibt es schon einen Entwurf")
	ErrNotDraft    = errors.New("das Protokoll ist kein Entwurf mehr")
	ErrSendRunning = errors.New("an diese Empfänger wird gerade verschickt")
	ErrSendBroken  = errors.New("ein früherer versand an diese empfänger wurde unterbrochen")
)

// Ergebnisse eines Versands. „unclear“: die Mail ist vielleicht angekommen.
const (
	SendSent    = "sent"
	SendError   = "error"
	SendUnclear = "unclear"
)

// sendBusy: so lange gilt ein Versand ohne Ergebnis als noch unterwegs.
const sendBusy = 10 * time.Minute

// Entry: eine Buchung eines Zeitprotokolls, für die Sichtprüfung.
type Entry struct {
	ID, UserID, InfraID, RefType, RefID string
}

// Record: ein Vorgang, der in einem Bericht (Wochenbericht, Planung) steckt, für
// die Sichtprüfung je Betrachter.
type Record struct {
	RefType, ID, InfraID string
}

// Protocol ist ein Eintrag. Kennungen sind leer, wenn nicht gesetzt.
type Protocol struct {
	ID, Number, State, Title                string
	Kind                                    Kind
	Version                                 int
	PeriodFrom, PeriodTo                    *time.Time
	TaskID, InfraID, SubjectType, SubjectID string
	Template                                Template
	Data                                    Data
	Partial                                 bool
	DeptGroups                              [][]string
	OwnWork, Persons                        []string
	Entries                                 []Entry  // Zeitprotokoll: die Buchungen, im selben Stand gelesen
	Records                                 []Record // Berichte: die enthaltenen Vorgänge
	Origin, RuleID                          string
	DocumentID                              string // Dokument, aus dessen freigegebener Revision die Vorlage stammt (leer = mitgelieferte Vorlage)
	DocumentRevision                        int
	DocumentBaseRevision                    int // Revision der Firmenvorlage, auf der eine abgeleitete Fassung beruhte (0 = keine)
	CreatedBy, CreatedByName                string
	CreatedAt, GeneratedAt                  time.Time
	ReleasedAt                              *time.Time
	ReleasedBy, ReleasedName, PDFName       string
	SelfReleased                            bool
	TaskAttachmentID, InfraAttachmentID     string
	NewerVersion                            int    // höchste spätere Fassung, sonst 0
	SendState                               string // letzter Versand: "", sending, sent, error
}

// Stamp dieses Protokolls für den Ausdruck eines Entwurfs.
func (p *Protocol) Stamp() Stamp {
	s := Stamp{Number: p.Number, Version: p.Version, Draft: p.State == StateDraft, Partial: p.Partial,
		ReleasedBy: p.ReleasedName, SelfReleased: p.SelfReleased}
	if p.ReleasedAt != nil {
		s.ReleasedAt = *p.ReleasedAt
	}
	return s
}

// Store: Zugriff auf die Tabellen der Protokollierung.
type Store struct{ DB *pgxpool.Pool }

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func nul(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

func strs(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Template liefert die Vorlage einer Art als Daten aus der Datenbank; die
// mitgelieferte wird dabei nachgezogen.
func (s Store) Template(ctx context.Context, kind Kind) (Template, error) {
	b := Builtin(kind)
	def, err := json.Marshal(b)
	if err != nil {
		return b, err
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO protocol_templates (key, kind, name, builtin, definition)
		VALUES ($1, $2, $3, true, $4::jsonb)
		ON CONFLICT (key) DO UPDATE SET definition = EXCLUDED.definition, name = EXCLUDED.name, updated_at = now()
		WHERE protocol_templates.definition IS DISTINCT FROM EXCLUDED.definition`, b.Key, string(kind), b.Name, string(def)); err != nil {
		return b, err
	}
	var raw []byte
	if err := s.DB.QueryRow(ctx, `SELECT definition FROM protocol_templates WHERE key = $1`, b.Key).Scan(&raw); err != nil {
		return b, err
	}
	var t Template
	if err := json.Unmarshal(raw, &t); err != nil {
		return b, err
	}
	return t, nil
}

// Create legt einen Entwurf an. Ohne p.Number gibt es eine neue Nummer des Jahres
// year, sonst die nächste Fassung dieser Nummer.
func (s Store) Create(ctx context.Context, tx pgx.Tx, p *Protocol, year int) error {
	p.State = StateDraft
	if p.Number == "" {
		var n int
		if err := tx.QueryRow(ctx, `INSERT INTO protocol_numbers (kind, year, last) VALUES ($1, $2, 1)
			ON CONFLICT (kind, year) DO UPDATE SET last = protocol_numbers.last + 1 RETURNING last`,
			string(p.Kind), year).Scan(&n); err != nil {
			return err
		}
		p.Number, p.Version = fmt.Sprintf("%s-%d-%04d", p.Kind.Prefix(), year, n), 1
	} else {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version), 0) + 1 FROM protocols WHERE number = $1`, p.Number).Scan(&p.Version); err != nil {
			return err
		}
	}
	tpl, data, groups, err := marshal(p)
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `INSERT INTO protocols (kind, number, version, title, period_from, period_to, task_id,
			infrastructure_id, subject_type, subject_id, template, data, partial, dept_groups, own_work, origin, rule_id, created_by, document_id, document_revision, document_base_revision)
		VALUES ($1, $2, $3, $4, $5::date, $6::date, $7::uuid, $8::uuid, $9, $10::uuid, $11::jsonb, $12::jsonb, $13, $14::jsonb, $15::uuid[], $16, $17::uuid, $18::uuid, $19::uuid, $20, $21)
		RETURNING id::text, created_at, generated_at`,
		string(p.Kind), p.Number, p.Version, p.Title, dateArg(p.PeriodFrom), dateArg(p.PeriodTo), nul(p.TaskID),
		nul(p.InfraID), p.SubjectType, nul(p.SubjectID), tpl, data, p.Partial, groups, strs(p.OwnWork), p.Origin, nul(p.RuleID), nul(p.CreatedBy), nul(p.DocumentID), nullInt(p.DocumentRevision), nullInt(p.DocumentBaseRevision)).
		Scan(&p.ID, &p.CreatedAt, &p.GeneratedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && strings.HasPrefix(pg.ConstraintName, "protocols_one") {
		return ErrHasDraft
	}
	if err != nil {
		return err
	}
	return writeLinks(ctx, tx, p)
}

func dateArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format("2006-01-02")
}

func marshal(p *Protocol) (tpl, data, groups string, err error) {
	a, err := json.Marshal(p.Template)
	if err != nil {
		return
	}
	b, err := json.Marshal(p.Data)
	if err != nil {
		return
	}
	g := p.DeptGroups
	if g == nil {
		g = [][]string{}
	}
	c, err := json.Marshal(g)
	// jsonb kennt kein Nullzeichen
	strip := func(x []byte) string { return strings.ReplaceAll(string(x), "\\u0000", "") }
	return strip(a), strip(b), string(c), err
}

func writeLinks(ctx context.Context, tx pgx.Tx, p *Protocol) error {
	if _, err := tx.Exec(ctx, `DELETE FROM protocol_entries WHERE protocol_id = $1::uuid`, p.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM protocol_persons WHERE protocol_id = $1::uuid`, p.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM protocol_records WHERE protocol_id = $1::uuid`, p.ID); err != nil {
		return err
	}
	for _, x := range p.Records {
		if _, err := tx.Exec(ctx, `INSERT INTO protocol_records (protocol_id, ref_type, ref_id, infrastructure_id)
			VALUES ($1::uuid, $2, $3::uuid, $4::uuid) ON CONFLICT DO NOTHING`, p.ID, x.RefType, x.ID, nul(x.InfraID)); err != nil {
			return err
		}
	}
	for _, e := range p.Entries {
		if _, err := tx.Exec(ctx, `INSERT INTO protocol_entries (protocol_id, entry_id, user_id, infrastructure_id, ref_type, ref_id)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6::uuid) ON CONFLICT DO NOTHING`,
			p.ID, e.ID, e.UserID, nul(e.InfraID), e.RefType, nul(e.RefID)); err != nil {
			return err
		}
	}
	if len(p.Persons) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO protocol_persons (protocol_id, user_id)
		SELECT $1::uuid, u FROM unnest($2::uuid[]) u ON CONFLICT DO NOTHING`, p.ID, p.Persons)
	return err
}

// UpdateDraft ersetzt den Stand eines Entwurfs (neu erzeugen), aber nur den, der
// mit generatedAt gelesen wurde – sonst ErrNotDraft.
func (s Store) UpdateDraft(ctx context.Context, tx pgx.Tx, p *Protocol, generatedAt time.Time) error {
	tpl, data, groups, err := marshal(p)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE protocols SET title = $2, period_from = $3::date, period_to = $4::date,
			infrastructure_id = $5::uuid, template = $6::jsonb, data = $7::jsonb, partial = $8, dept_groups = $9::jsonb,
			own_work = $10::uuid[], document_id = $12::uuid, document_revision = $13, document_base_revision = $14, generated_at = clock_timestamp(), updated_at = now()
		WHERE id = $1::uuid AND state = 'draft' AND generated_at = $11`, p.ID, p.Title, dateArg(p.PeriodFrom), dateArg(p.PeriodTo),
		nul(p.InfraID), tpl, data, p.Partial, groups, strs(p.OwnWork), generatedAt, nul(p.DocumentID), nullInt(p.DocumentRevision), nullInt(p.DocumentBaseRevision))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotDraft
	}
	return writeLinks(ctx, tx, p)
}

const columns = `p.id::text, p.kind, p.number, p.version, p.state, p.title, p.period_from, p.period_to,
	COALESCE(p.task_id::text, ''), COALESCE(p.infrastructure_id::text, ''), p.subject_type, COALESCE(p.subject_id::text, ''),
	p.partial, p.dept_groups, p.own_work::text[], p.origin, COALESCE(p.rule_id::text, ''), COALESCE(p.created_by::text, ''),
	COALESCE((SELECT TRIM(u.first_name || ' ' || u.last_name) FROM users u WHERE u.id = p.created_by), ''),
	p.created_at, p.generated_at, p.released_at, COALESCE(p.released_by::text, ''), p.released_name, p.pdf_name, p.self_released,
	COALESCE(p.task_attachment_id::text, ''), COALESCE(p.infra_attachment_id::text, ''),
	COALESCE((SELECT max(n.version) FROM protocols n WHERE n.number = p.number AND n.version > p.version), 0),
	COALESCE((SELECT s.state FROM protocol_sends s WHERE s.protocol_id = p.id ORDER BY s.created_at DESC, s.id DESC LIMIT 1), ''),
	ARRAY(SELECT pp.user_id::text FROM protocol_persons pp WHERE pp.protocol_id = p.id ORDER BY 1),
	COALESCE((SELECT jsonb_agg(jsonb_build_object('ID', pe.entry_id, 'UserID', pe.user_id, 'InfraID', pe.infrastructure_id,
		'RefType', pe.ref_type, 'RefID', pe.ref_id)) FROM protocol_entries pe WHERE pe.protocol_id = p.id), '[]'),
	COALESCE(p.document_id::text, ''), COALESCE(p.document_revision, 0), COALESCE(p.document_base_revision, 0),
	COALESCE((SELECT jsonb_agg(jsonb_build_object('RefType', pr.ref_type, 'ID', pr.ref_id, 'InfraID', pr.infrastructure_id))
		FROM protocol_records pr WHERE pr.protocol_id = p.id), '[]')`

func scan(row pgx.Row, extra ...any) (*Protocol, error) {
	p := &Protocol{}
	var kind string
	var groups, entries, records []byte
	dest := []any{&p.ID, &kind, &p.Number, &p.Version, &p.State, &p.Title, &p.PeriodFrom, &p.PeriodTo,
		&p.TaskID, &p.InfraID, &p.SubjectType, &p.SubjectID, &p.Partial, &groups, &p.OwnWork, &p.Origin, &p.RuleID, &p.CreatedBy,
		&p.CreatedByName, &p.CreatedAt, &p.GeneratedAt, &p.ReleasedAt, &p.ReleasedBy, &p.ReleasedName, &p.PDFName, &p.SelfReleased,
		&p.TaskAttachmentID, &p.InfraAttachmentID, &p.NewerVersion, &p.SendState, &p.Persons, &entries, &p.DocumentID, &p.DocumentRevision, &p.DocumentBaseRevision, &records}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	p.Kind = Kind(kind)
	if err := json.Unmarshal(groups, &p.DeptGroups); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(records, &p.Records); err != nil {
		return nil, err
	}
	return p, json.Unmarshal(entries, &p.Entries)
}

// Get liefert ein Protokoll samt Vorlage und Daten (ohne PDF). q: Pool oder
// Transaktion; lock sperrt die Zeile.
func (s Store) get(ctx context.Context, q querier, id string, lock bool) (*Protocol, error) {
	var tpl, data []byte
	sql := `SELECT ` + columns + `, p.template, p.data FROM protocols p WHERE p.id = $1::uuid`
	if lock {
		sql += ` FOR UPDATE OF p`
	}
	p, err := scan(q.QueryRow(ctx, sql, id), &tpl, &data)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(tpl, &p.Template); err != nil {
		return nil, err
	}
	return p, json.Unmarshal(data, &p.Data)
}

func (s Store) Get(ctx context.Context, id string) (*Protocol, error) {
	return s.get(ctx, s.DB, id, false)
}

// Lock liest in der Transaktion und sperrt die Zeile.
func (s Store) Lock(ctx context.Context, tx pgx.Tx, id string) (*Protocol, error) {
	return s.get(ctx, tx, id, true)
}

// PDF des freigegebenen Protokolls.
func (s Store) PDF(ctx context.Context, id string) (name string, data []byte, err error) {
	err = s.DB.QueryRow(ctx, `SELECT pdf_name, pdf FROM protocols WHERE id = $1::uuid AND pdf IS NOT NULL`, id).Scan(&name, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// Filter der Liste.
type Filter struct {
	Kind, State, InfraID, PersonID, TaskID, Number string
	From, To                                       *time.Time // Erzeugt bzw. Zeitraum überschneidet
	Limit, Offset                                  int
}

// List: neueste zuerst, ohne Vorlage und Daten.
func (s Store) List(ctx context.Context, f Filter) ([]*Protocol, error) {
	var where []string
	var args []any
	add := func(sql string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(sql, "?", fmt.Sprintf("$%d", len(args))))
	}
	if f.Kind != "" {
		add("p.kind = ?", f.Kind)
	}
	if f.State != "" {
		add("p.state = ?", f.State)
	}
	if f.Number != "" {
		add("p.number = ?", f.Number)
	}
	if f.TaskID != "" {
		add("p.task_id = ?::uuid", f.TaskID)
	}
	if f.InfraID != "" {
		add(`p.infrastructure_id IN (WITH RECURSIVE t AS (SELECT id FROM infrastructure WHERE id = ?::uuid
			UNION ALL SELECT i.id FROM infrastructure i JOIN t ON i.parent_id = t.id) SELECT id FROM t)`, f.InfraID)
	}
	if f.PersonID != "" {
		add("EXISTS (SELECT 1 FROM protocol_persons pp WHERE pp.protocol_id = p.id AND pp.user_id = ?::uuid)", f.PersonID)
	}
	if f.From != nil {
		add("COALESCE(p.period_to, p.created_at::date) >= ?::date", f.From.Format("2006-01-02"))
	}
	if f.To != nil {
		add("COALESCE(p.period_from, p.created_at::date) <= ?::date", f.To.Format("2006-01-02"))
	}
	sql := `SELECT ` + columns + ` FROM protocols p`
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	sql += " ORDER BY p.created_at DESC, p.id DESC"
	if f.Limit > 0 {
		sql += fmt.Sprintf(" LIMIT %d OFFSET %d", f.Limit, f.Offset)
	}
	rows, err := s.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Protocol
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Release friert den Entwurf ein. Gelingt nur, solange er noch Entwurf ist und
// seit generatedAt nicht neu erzeugt wurde – sonst ErrNotDraft.
func (s Store) Release(ctx context.Context, tx pgx.Tx, id string, generatedAt, at time.Time, by, name string, self bool, pdfName string, pdf []byte) error {
	tag, err := tx.Exec(ctx, `UPDATE protocols SET state = 'released', released_at = $3, released_by = $4::uuid,
			released_name = $5, self_released = $6, pdf_name = $7, pdf = $8, pdf_sha256 = encode(sha256($8::bytea), 'hex'), updated_at = now()
		WHERE id = $1::uuid AND state = 'draft' AND generated_at = $2`, id, generatedAt, at, nul(by), name, self, pdfName, pdf)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotDraft
	}
	return nil
}

// Delete entfernt den Entwurf, wie er mit generatedAt gelesen wurde, und liefert
// seine Anhänge am Auftrag und an der Anlage.
func (s Store) Delete(ctx context.Context, id string, generatedAt time.Time) (taskAttachment, infraAttachment string, err error) {
	err = s.DB.QueryRow(ctx, `DELETE FROM protocols WHERE id = $1::uuid AND state = 'draft' AND generated_at = $2
		RETURNING COALESCE(task_attachment_id::text, ''), COALESCE(infra_attachment_id::text, '')`, id, generatedAt).
		Scan(&taskAttachment, &infraAttachment)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotDraft
	}
	return
}

// Send: ein Eintrag im Versandverlauf.
type Send struct {
	ID, SentByName, Origin, State, Error string
	Recipients                           []string
	CreatedAt                            time.Time
}

func (s Store) Sends(ctx context.Context, id string) ([]Send, error) {
	rows, err := s.DB.Query(ctx, `SELECT id::text, sent_by_name, origin, state, error, recipients, created_at
		FROM protocol_sends WHERE protocol_id = $1::uuid ORDER BY created_at DESC, id DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Send
	for rows.Next() {
		var x Send
		if err := rows.Scan(&x.ID, &x.SentByName, &x.Origin, &x.State, &x.Error, &x.Recipients, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// StartSend hält den Versand fest, bevor die Mail rausgeht, und liefert die
// Empfänger, an die verschickt werden soll. Läuft an einen davon gerade ein Versand:
// ErrSendRunning. Ein Trigger lässt außerdem aus, wer die Mail schon hat oder
// haben könnte; bleibt niemand, ist die Kennung leer. Ein unterbrochener Versand
// wird als unklar vermerkt; von Hand geht es erst beim nächsten Auftrag weiter
// (ErrSendBroken), damit die Person vorher nachfragen kann.
func (s Store) StartSend(ctx context.Context, protocolID, by, name, origin string, to []string) (string, []string, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback(ctx)
	// die Zeile des Protokolls reiht gleichzeitige Aufträge auf
	if _, err := tx.Exec(ctx, `SELECT 1 FROM protocols WHERE id = $1::uuid FOR NO KEY UPDATE`, protocolID); err != nil {
		return "", nil, err
	}
	// Nur von Hand: ein Trigger überspringt solche Empfänger ohnehin, und der Hinweis
	// an die nächste Person darf dabei nicht verloren gehen.
	if origin != "trigger" {
		lower := make([]string, len(to))
		for i, a := range to {
			lower[i] = strings.ToLower(a)
		}
		broken, err := tx.Exec(ctx, `UPDATE protocol_sends SET state = 'unclear', error = 'Der Versand wurde unterbrochen.'
			WHERE protocol_id = $1::uuid AND state = 'sending' AND created_at <= now() - make_interval(secs => $2)
				AND EXISTS (SELECT 1 FROM unnest(recipients) r WHERE lower(r) = ANY($3))`, protocolID, sendBusy.Seconds(), lower)
		if err != nil {
			return "", nil, err
		}
		if broken.RowsAffected() > 0 {
			if err := tx.Commit(ctx); err != nil {
				return "", nil, err
			}
			return "", nil, ErrSendBroken
		}
	}
	rows, err := tx.Query(ctx, `SELECT lower(r), bool_or(state = 'sending' AND created_at > now() - make_interval(secs => $2))
		FROM protocol_sends, unnest(recipients) r WHERE protocol_id = $1::uuid AND state <> 'error' GROUP BY 1`,
		protocolID, sendBusy.Seconds())
	if err != nil {
		return "", nil, err
	}
	busy := map[string]bool{}
	var address string
	var running bool
	if _, err := pgx.ForEachRow(rows, []any{&address, &running}, func() error {
		busy[address] = running
		return nil
	}); err != nil {
		return "", nil, err
	}
	var claimed []string
	for _, a := range to {
		running, had := busy[strings.ToLower(a)]
		if running {
			return "", nil, ErrSendRunning
		}
		if had && origin == "trigger" {
			continue
		}
		claimed = append(claimed, a)
	}
	if len(claimed) == 0 {
		return "", nil, nil
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO protocol_sends (protocol_id, sent_by, sent_by_name, origin, recipients)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5) RETURNING id::text`, protocolID, nul(by), name, origin, claimed).Scan(&id); err != nil {
		return "", nil, err
	}
	return id, claimed, tx.Commit(ctx)
}

// CancelSend nimmt den Vermerk zurück, wenn der Transport gar nicht begonnen hat.
func (s Store) CancelSend(ctx context.Context, sendID string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM protocol_sends WHERE id = $1::uuid AND state = 'sending'`, sendID)
	return err
}

// FinishSend vermerkt das Ergebnis; bei Erfolg wird das Protokoll „versendet“.
func (s Store) FinishSend(ctx context.Context, sendID, state, sendErr string) error {
	_, err := s.DB.Exec(ctx, `WITH x AS (UPDATE protocol_sends SET state = $2, error = $3 WHERE id = $1::uuid RETURNING protocol_id)
		UPDATE protocols p SET state = 'sent', updated_at = now() FROM x
		WHERE p.id = x.protocol_id AND p.state = 'released' AND $2 = 'sent'`, sendID, state, sendErr)
	return err
}

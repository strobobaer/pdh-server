package document

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Stände einer Revision.
const (
	StateDraft      = "draft"
	StateReview     = "review"
	StateReleased   = "released"
	StateSuperseded = "superseded"
)

// Ebenen eines Dokuments.
const (
	ScopeBuiltin    = "builtin"
	ScopeCompany    = "company"
	ScopeDepartment = "department"
	ScopePersonal   = "personal"
)

var (
	ErrNotFound      = errors.New("dokument nicht gefunden")
	ErrOpenRevision  = errors.New("es gibt schon eine offene Revision")
	ErrNotDraft      = errors.New("die Revision ist kein Entwurf")
	ErrNotReview     = errors.New("die Revision ist nicht in Prüfung")
	ErrStale         = errors.New("der Entwurf wurde inzwischen geändert")
	ErrFirstRevision = errors.New("die erste Revision lässt sich nur mit dem ganzen Dokument löschen")
	ErrNoteNeeded    = errors.New("ein Änderungsvermerk ist nötig")
	ErrFingerprint   = errors.New("der Fingerabdruck der Revision stimmt nicht mehr")
	ErrNoRelease     = errors.New("das Dokument hat keine freigegebene Revision")
)

// Actor: wer handelt. Leere ID = das Programm („System“).
type Actor struct{ ID, Name string }

func (a Actor) id() any {
	if a.ID == "" {
		return nil
	}
	return a.ID
}

func (a Actor) name() string {
	if a.Name == "" {
		return "System"
	}
	return a.Name
}

// Revision einer Dokumentdefinition.
type Revision struct {
	ID, DocumentID                                       string
	Rev                                                  int
	State                                                string
	Def                                                  Definition
	Fingerprint, ChangeNote, ReturnNote                  string
	CreatedBy, CreatedName, EditedBy, EditedName         string
	Editors                                              []string // alle, die den Entwurf angelegt, bearbeitet oder eingereicht haben
	SubmittedBy, SubmittedName, ReviewedBy, ReviewedName string
	ReleasedBy, ReleasedName                             string
	CreatedAt                                            time.Time
	EditedAt, SubmittedAt, ReviewedAt, ReleasedAt        *time.Time
	SupersededAt                                         *time.Time
	ValidFrom                                            *time.Time
	SelfReleased                                         bool
	SupersededByRev                                      int
	Overlay                                              Overlay // nur bei einer Ableitung: ihre Abweichungen von der Basis
	Stamp                                                string  // nur beim Öffnen im Designer gesetzt: Stand für SubmitRelease (DraftStamp)
	BaseRev                                              int     // nur von EffectiveFor und beim Öffnen im Designer gesetzt: Revision der Firmenvorlage, aus der die wirksame Fassung kam
}

// Document ist ein Dokument mit Nummer. Current ist die freigegebene Revision (oder nil).
type Document struct {
	ID, Kind, Name, Number, Scope string
	DepartmentID, OwnerID         string
	DepartmentName                string
	IsDefault, Binding            bool
	BaseID, BaseNumber            string // Basis einer Ableitung (leer = keine Ableitung)
	AllowOverride, BaseReview     bool   // die Basis erlaubt Abweichungen; die Basis hat sich geändert, bitte prüfen
	BaseReviewNote                string
	Current                       *Revision
	CurrentRev                    int // 0 = keine freigegebene
	OpenRev                       int // Revision in Arbeit (Entwurf oder Prüfung), sonst 0
	OpenState                     string
	AsShipped                     bool // die freigegebene Fassung ist die unverändert mitgelieferte (EnsureShipped)
	CreatedAt, UpdatedAt          time.Time
}

// Store: Zugriff auf die Tabellen der Dokumente.
type Store struct {
	DB       *pgxpool.Pool
	ReadOnly bool // nur nachsehen (Druckvorschau): keine Prüfvermerke an Vorlagen setzen
}

// Q: Pool oder Transaktion.
type Q interface {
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

// NumberPattern aus den Einstellungen (Vorgabe FB-{0000}).
func NumberPattern(ctx context.Context, q Q) string {
	var v string
	if err := q.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = 'forms.number_pattern'`).Scan(&v); err != nil || !ValidPattern(v) {
		return DefaultNumberPattern
	}
	return v
}

// nextNumber vergibt die nächste Nummer in der Reihe des Musters.
func nextNumber(ctx context.Context, tx Q, pattern string) (string, error) {
	var n int
	if err := tx.QueryRow(ctx, `INSERT INTO doc_numbers (series, last) VALUES ($1, 1)
		ON CONFLICT (series) DO UPDATE SET last = doc_numbers.last + 1 RETURNING last`, Series(pattern)).Scan(&n); err != nil {
		return "", err
	}
	return FormatNumber(pattern, n)
}

func marshalDef(def Definition) (string, error) {
	b, err := Canonical(def)
	return string(b), err
}

// Create legt ein Dokument mit Revision 1 als Entwurf an (Nummer aus dem Nummernkreis).
func (s Store) Create(ctx context.Context, tx pgx.Tx, d *Document, def Definition, a Actor) error {
	if _, ok := Info(Kind(d.Kind)); !ok {
		return fmt.Errorf("unbekannte Dokumentart %q", d.Kind)
	}
	if IsSpecial(Kind(d.Kind)) && d.Scope != ScopeCompany {
		return ErrCompanyOnly // Schichtplan und Mails: keine Abteilungs- oder Personenfassung
	}
	raw, err := marshalDef(def)
	if err != nil {
		return err
	}
	if err := LockFonts(ctx, tx, def.Fonts()); err != nil {
		return err
	}
	num, err := nextNumber(ctx, tx, NumberPattern(ctx, tx))
	if err != nil {
		return err
	}
	d.Number = num
	if err := tx.QueryRow(ctx, `INSERT INTO documents (kind, name, doc_number, scope, department_id, owner_id, binding, is_default)
		VALUES ($1, $2, $3, $4, $5::uuid, $6::uuid, $7, $8) RETURNING id::text, created_at, updated_at`,
		d.Kind, d.Name, d.Number, d.Scope, nul(d.DepartmentID), nul(d.OwnerID), d.Binding, d.IsDefault).
		Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, created_by, created_name, editors)
		VALUES ($1::uuid, 1, 'draft', $2::jsonb, $3::uuid, $4, ARRAY[$3::uuid])`, d.ID, raw, a.id(), a.name())
	return err
}

const revCols = `r.id::text, r.document_id::text, r.rev, r.state, r.definition, COALESCE(r.fingerprint, ''), r.change_note,
	COALESCE(r.return_note, ''), COALESCE(r.created_by::text, ''), r.created_name, r.created_at,
	COALESCE(r.edited_by::text, ''), COALESCE(r.edited_name, ''), r.edited_at,
	COALESCE(r.submitted_by::text, ''), COALESCE(r.submitted_name, ''), r.submitted_at,
	COALESCE(r.reviewed_by::text, ''), COALESCE(r.reviewed_name, ''), r.reviewed_at,
	COALESCE(r.released_by::text, ''), COALESCE(r.released_name, ''), r.released_at, r.self_released, r.valid_from,
	r.superseded_at, COALESCE(r.superseded_by_rev, 0), ARRAY(SELECT x::text FROM unnest(r.editors) x), COALESCE(r.overlay, 'null'::jsonb)`

func scanRev(row pgx.Row) (*Revision, error) {
	r := &Revision{}
	var def, ov []byte
	var eds []*string // Systemvorgänge (Folien, Protokolle) haben keine Person: der Eintrag darf leer sein
	err := row.Scan(&r.ID, &r.DocumentID, &r.Rev, &r.State, &def, &r.Fingerprint, &r.ChangeNote, &r.ReturnNote,
		&r.CreatedBy, &r.CreatedName, &r.CreatedAt, &r.EditedBy, &r.EditedName, &r.EditedAt,
		&r.SubmittedBy, &r.SubmittedName, &r.SubmittedAt, &r.ReviewedBy, &r.ReviewedName, &r.ReviewedAt,
		&r.ReleasedBy, &r.ReleasedName, &r.ReleasedAt, &r.SelfReleased, &r.ValidFrom, &r.SupersededAt, &r.SupersededByRev, &eds, &ov)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	for _, e := range eds {
		if e != nil {
			r.Editors = append(r.Editors, *e)
		}
	}
	if r.Def, err = Decode(def); err != nil {
		return r, err
	}
	r.Overlay, err = DecodeOverlay(ov)
	return r, err
}

// Revision liest eine Revision nach Nummer.
func (s Store) Revision(ctx context.Context, q Q, docID string, rev int) (*Revision, error) {
	return scanRev(q.QueryRow(ctx, `SELECT `+revCols+` FROM document_revisions r WHERE r.document_id = $1::uuid AND r.rev = $2`, docID, rev))
}

// RevisionByID liest eine Revision nach Kennung.
func (s Store) RevisionByID(ctx context.Context, q Q, id string) (*Revision, error) {
	return scanRev(q.QueryRow(ctx, `SELECT `+revCols+` FROM document_revisions r WHERE r.id = $1::uuid`, id))
}

// Revisions: alle Revisionen eines Dokuments, neueste zuerst.
func (s Store) Revisions(ctx context.Context, q Q, docID string) ([]*Revision, error) {
	rows, err := q.Query(ctx, `SELECT `+revCols+` FROM document_revisions r WHERE r.document_id = $1::uuid ORDER BY r.rev DESC`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Revision
	for rows.Next() {
		r := &Revision{}
		var def, ov []byte
		var eds []*string
		if err := rows.Scan(&r.ID, &r.DocumentID, &r.Rev, &r.State, &def, &r.Fingerprint, &r.ChangeNote, &r.ReturnNote,
			&r.CreatedBy, &r.CreatedName, &r.CreatedAt, &r.EditedBy, &r.EditedName, &r.EditedAt,
			&r.SubmittedBy, &r.SubmittedName, &r.SubmittedAt, &r.ReviewedBy, &r.ReviewedName, &r.ReviewedAt,
			&r.ReleasedBy, &r.ReleasedName, &r.ReleasedAt, &r.SelfReleased, &r.ValidFrom, &r.SupersededAt, &r.SupersededByRev, &eds, &ov); err != nil {
			return nil, err
		}
		for _, e := range eds {
			if e != nil {
				r.Editors = append(r.Editors, *e)
			}
		}
		if r.Def, err = Decode(def); err != nil {
			return nil, err
		}
		if r.Overlay, err = DecodeOverlay(ov); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const docCols = `d.id::text, d.kind, d.name, d.doc_number, d.scope, COALESCE(d.department_id::text, ''), COALESCE(d.owner_id::text, ''),
	COALESCE((SELECT dp.name FROM departments dp WHERE dp.id = d.department_id), ''), d.is_default, d.binding,
	COALESCE(d.base_document_id::text, ''), COALESCE((SELECT b.doc_number FROM documents b WHERE b.id = d.base_document_id), ''),
	d.allow_override, d.base_review, d.base_review_note,
	COALESCE((SELECT r.rev FROM document_revisions r WHERE r.id = d.current_revision_id), 0),
	COALESCE((SELECT o.rev FROM document_revisions o WHERE o.document_id = d.id AND o.state IN ('draft', 'review')), 0),
	COALESCE((SELECT o.state FROM document_revisions o WHERE o.document_id = d.id AND o.state IN ('draft', 'review')), ''),
	COALESCE((SELECT s.rev = 1 AND s.released_by IS NULL AND s.change_note = '` + ShippedNote + `' FROM document_revisions s WHERE s.id = d.current_revision_id), false),
	d.created_at, d.updated_at`

func scanDoc(row pgx.Row) (*Document, error) {
	d := &Document{}
	if err := row.Scan(&d.ID, &d.Kind, &d.Name, &d.Number, &d.Scope, &d.DepartmentID, &d.OwnerID, &d.DepartmentName,
		&d.IsDefault, &d.Binding, &d.BaseID, &d.BaseNumber, &d.AllowOverride, &d.BaseReview, &d.BaseReviewNote, &d.CurrentRev, &d.OpenRev, &d.OpenState, &d.AsShipped, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return d, nil
}

// Get liest ein Dokument (ohne Definition; Current bleibt nil).
func (s Store) Get(ctx context.Context, q Q, id string) (*Document, error) {
	return scanDoc(q.QueryRow(ctx, `SELECT `+docCols+` FROM documents d WHERE d.id = $1::uuid`, id))
}

// Filter der Dokumentliste.
type Filter struct {
	Kind, State, Scope string
	Limit              int
	NoSlides           bool // Folien-Dokumente gar nicht erst abfragen (vor der Grenze)
}

// List: Dokumente nach Nummer. State: "released" (hat freigegebene), "open" (Revision in Arbeit).
func (s Store) List(ctx context.Context, q Q, f Filter) ([]*Document, error) {
	where, args := []string{"d.archived_at IS NULL"}, []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	if f.Kind != "" {
		add("d.kind = ?", f.Kind)
	}
	if f.Scope != "" {
		add("d.scope = ?", f.Scope)
	}
	if f.NoSlides {
		where = append(where, "d.kind <> 'slide'")
	}
	switch f.State {
	case "released":
		where = append(where, "d.current_revision_id IS NOT NULL")
	case "open":
		where = append(where, "EXISTS (SELECT 1 FROM document_revisions o WHERE o.document_id = d.id AND o.state IN ('draft', 'review'))")
	case "basecheck": // Ableitungen, deren Firmenvorlage sich geändert hat
		where = append(where, "d.base_review")
	}
	limit := f.Limit
	if limit <= 0 || limit > 2000 {
		limit = 2000
	}
	rows, err := q.Query(ctx, `SELECT `+docCols+` FROM documents d WHERE `+strings.Join(where, " AND ")+
		` ORDER BY d.doc_number LIMIT `+fmt.Sprint(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Document
	for rows.Next() {
		d := &Document{}
		if err := rows.Scan(&d.ID, &d.Kind, &d.Name, &d.Number, &d.Scope, &d.DepartmentID, &d.OwnerID, &d.DepartmentName,
			&d.IsDefault, &d.Binding, &d.BaseID, &d.BaseNumber, &d.AllowOverride, &d.BaseReview, &d.BaseReviewNote, &d.CurrentRev, &d.OpenRev, &d.OpenState, &d.AsShipped, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DeleteDocument löscht ein Dokument, das nur Entwürfe hat (der Auslöser lehnt sonst ab).
func (s Store) DeleteDocument(ctx context.Context, tx pgx.Tx, id string) error {
	// Erst sperren, dann löschen: Wer das Dokument gerade einreicht, freigibt oder um eine Revision ergänzt, ist danach fertig, und die
	// Prüfung der Datenbank (pdh_document_frozen) sieht dessen Stand. Ohne Sperre gälte der Stand vor dem Warten. Reihenfolge wie
	// beim Freigeben: Dokument, dann Revisionen.
	for _, q := range []string{`SELECT 1 FROM documents WHERE id = $1::uuid FOR UPDATE`, `SELECT 1 FROM document_revisions WHERE document_id = $1::uuid ORDER BY rev FOR UPDATE`} {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM documents WHERE id = $1::uuid`, id)
	return err
}

// Use: ein Verwendungsvermerk.
type Use struct {
	DocumentID string
	Revision   int
	Output     string
	By         Actor
	Count      int
	RefType    string
	RefID      string
}

// RecordUse schreibt einen Verwendungsvermerk.
func (s Store) RecordUse(ctx context.Context, q Q, u Use) error {
	if u.Count <= 0 {
		u.Count = 1
	}
	_, err := q.Exec(ctx, `INSERT INTO document_uses (document_id, revision, output, by_user, by_name, count, ref_type, ref_id)
		VALUES ($1::uuid, $2, $3, $4::uuid, $5, $6, $7, $8::uuid)`, u.DocumentID, u.Revision, u.Output, u.By.id(), u.By.Name, u.Count,
		nul(u.RefType), nul(u.RefID))
	return err
}

// Uses: die letzten Verwendungen.
func (s Store) Uses(ctx context.Context, q Q, docID string, limit int) ([]Use, []time.Time, error) {
	rows, err := q.Query(ctx, `SELECT revision, output, by_name, count, COALESCE(ref_type, ''), COALESCE(ref_id::text, ''), at
		FROM document_uses WHERE document_id = $1::uuid ORDER BY at DESC LIMIT $2`, docID, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []Use
	var at []time.Time
	for rows.Next() {
		u := Use{DocumentID: docID}
		var t time.Time
		if err := rows.Scan(&u.Revision, &u.Output, &u.By.Name, &u.Count, &u.RefType, &u.RefID, &t); err != nil {
			return nil, nil, err
		}
		out, at = append(out, u), append(at, t)
	}
	return out, at, rows.Err()
}

// Effective liefert das Firmenstandard-Dokument einer Art mit seiner freigegebenen Revision
// (die Vorlage, die gilt, wenn nichts anderes gewählt ist). ErrNoRelease, wenn es keines gibt.
func (s Store) Effective(ctx context.Context, q Q, kind Kind) (*Document, *Revision, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT d.id::text FROM documents d WHERE d.kind = $1 AND d.scope = 'company' AND d.is_default
		AND d.current_revision_id IS NOT NULL ORDER BY d.doc_number LIMIT 1`, string(kind)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNoRelease
	}
	if err != nil {
		return nil, nil, err
	}
	d, err := s.Get(ctx, q, id)
	if err != nil {
		return nil, nil, err
	}
	rev, err := s.Revision(ctx, q, id, d.CurrentRev)
	if err != nil {
		return nil, nil, err
	}
	return d, rev, nil
}

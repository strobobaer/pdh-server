package document

// Speicher der Vererbung (D3): Ableiten, Basis lesen, Ausnahmen, Vorrang beim Erzeugen und das Nachziehen der
// Ableitungen, wenn die Basis eine neue Revision bekommt.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrNotBase       = errors.New("nur eine Firmenvorlage mit freigegebener Revision kann Basis einer Ableitung sein")
	ErrBadScope      = errors.New("eine Ableitung gehört einer Abteilung oder einer Person")
	ErrCompanyOnly   = errors.New("Schichtplan-PDF und Mailtexte gibt es nur als Firmendokument")
	ErrBadException  = errors.New("ungültige Ausnahme")
	ErrExceptionOpen = errors.New("es liegen schon mehrere offene Anträge vor")
)

// SelfApprovedNote steht im Vermerk einer Ausnahme, die die antragstellende Person selbst genehmigt hat.
const SelfApprovedNote = "selbst genehmigt."

// baseInfo: die aktuelle Basis einer Ableitung.
type baseInfo struct {
	ID       string
	Number   string
	Override bool // „Abteilung darf abweichen“
	Rev      int
	Def      Definition
}

// baseFor liest die freigegebene Revision der Basis; nil, wenn das Dokument keine Ableitung ist.
func (s Store) baseFor(ctx context.Context, q Q, docID string) (*baseInfo, error) {
	var baseID *string
	if err := q.QueryRow(ctx, `SELECT base_document_id::text FROM documents WHERE id = $1::uuid`, docID).Scan(&baseID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if baseID == nil {
		return nil, nil
	}
	b := &baseInfo{ID: *baseID}
	var def []byte
	err := q.QueryRow(ctx, `SELECT b.doc_number, b.allow_override, r.rev, r.definition FROM documents b
		JOIN document_revisions r ON r.id = b.current_revision_id WHERE b.id = $1::uuid`, b.ID).Scan(&b.Number, &b.Override, &b.Rev, &def)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoRelease
	}
	if err != nil {
		return nil, err
	}
	if b.Def, err = Decode(def); err != nil {
		return nil, err
	}
	return b, nil
}

// openFor: die Teile, die für dieses Dokument gerade nicht gesperrt sind.
func (s Store) openFor(ctx context.Context, q Q, docID string, override bool) (Open, error) {
	if override {
		return OpenAll(), nil
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT unnest(tokens) FROM document_exceptions
		WHERE document_id = $1::uuid AND state = 'granted' AND valid_until >= current_date`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	open := Open{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		open[t] = true
	}
	return open, rows.Err()
}

// OpenTokens: für die Anzeige – die jetzt freien Teile (leer bei Nicht-Ableitungen ohne Ausnahme).
func (s Store) OpenTokens(ctx context.Context, q Q, docID string, override bool) ([]string, error) {
	o, err := s.openFor(ctx, q, docID, override)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range ExceptionTokens {
		if o[t] {
			out = append(out, t)
		}
	}
	return out, nil
}

// LockInfo: was an einer Ableitung gerade gesperrt ist (zum Anzeigen und damit der Editor Gesperrtes nicht anfasst).
type LockInfo struct {
	BaseID, BaseNumber string
	Locked             []string // jetzt gesperrte Teile (Sperrliste der Basis ohne Ausnahmen)
	Open               []string // jetzt freie Teile durch „Abteilung darf abweichen“ oder Ausnahmen
	ObjectsOpen        bool     // gesperrte Objekte sind freigegeben
}

// LockInfo liest den Sperrzustand einer Ableitung; nil bei einem Dokument ohne Basis.
func (s Store) LockInfo(ctx context.Context, q Q, docID string) (*LockInfo, error) {
	b, err := s.baseFor(ctx, q, docID)
	if err != nil || b == nil {
		return nil, err
	}
	open, err := s.openFor(ctx, q, docID, b.Override)
	if err != nil {
		return nil, err
	}
	li := &LockInfo{BaseID: b.ID, BaseNumber: b.Number, ObjectsOpen: open[ExceptionObjects]}
	for _, t := range LockTokens {
		switch {
		case IsLocked(b.Def, t, open):
			li.Locked = append(li.Locked, t)
		case open[t]:
			li.Open = append(li.Open, t)
		}
	}
	return li, nil
}

// Derive legt eine Ableitung der Firmenvorlage baseID an: Revision 1 als Entwurf mit dem Stand der Basis und
// leerem Overlay. d.Scope ist Abteilung oder Person, d.Kind kommt von der Basis.
func (s Store) Derive(ctx context.Context, tx pgx.Tx, baseID string, d *Document, a Actor) error {
	if d.Scope != ScopeDepartment && d.Scope != ScopePersonal {
		return ErrBadScope
	}
	var scope, kind string
	var cur *string
	if err := tx.QueryRow(ctx, `SELECT scope, kind, current_revision_id::text FROM documents WHERE id = $1::uuid FOR SHARE`, baseID).Scan(&scope, &kind, &cur); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if scope != ScopeCompany || cur == nil {
		return ErrNotBase
	}
	if Kind(kind) == KindSlide {
		return ErrSlideNoDerive // Folien des Infobildschirms gehören der Firma und werden nicht abgeleitet
	}
	if IsSpecial(Kind(kind)) {
		return ErrCompanyOnly // Schichtplan und Mails haben keine Abteilungs- oder Personenfassung
	}
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT definition FROM document_revisions WHERE id = $1::uuid`, *cur).Scan(&raw); err != nil {
		return err
	}
	def, err := Decode(raw)
	if err != nil {
		return err
	}
	if err := LockFonts(ctx, tx, def.Fonts()); err != nil {
		return err
	}
	d.Kind, d.Binding, d.BaseID = kind, false, baseID
	num, err := nextNumber(ctx, tx, NumberPattern(ctx, tx))
	if err != nil {
		return err
	}
	d.Number = num
	if err := tx.QueryRow(ctx, `INSERT INTO documents (kind, name, doc_number, scope, department_id, owner_id, base_document_id, binding, is_default)
		VALUES ($1, $2, $3, $4, $5::uuid, $6::uuid, $7::uuid, false, false) RETURNING id::text, created_at, updated_at`,
		d.Kind, d.Name, d.Number, d.Scope, nul(d.DepartmentID), nul(d.OwnerID), baseID).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return err
	}
	rawDef, err := marshalDef(def)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, overlay, created_by, created_name, editors)
		VALUES ($1::uuid, 1, 'draft', $2::jsonb, '{}'::jsonb, $3::uuid, $4, ARRAY[$3::uuid])`, d.ID, rawDef, a.id(), a.name())
	return err
}

// EffectiveDef: die wirksame Definition einer Revision. Bei einer Ableitung kommen gesperrte Teile immer aus der
// aktuellen Basis, freie aus dem Overlay der Revision.
func (s Store) EffectiveDef(ctx context.Context, q Q, doc *Document, rev *Revision) (Definition, error) {
	def, _, err := s.EffectiveDefRev(ctx, q, doc, rev)
	return def, err
}

// EffectiveDefRev ist EffectiveDef samt der Revision der Basis, aus der die Fassung zusammengesetzt ist (0 = keine Ableitung).
// Beides kommt aus einer Abfrage; eine Freigabe der Basis dazwischen kann es nicht trennen.
func (s Store) EffectiveDefRev(ctx context.Context, q Q, doc *Document, rev *Revision) (Definition, int, error) {
	if doc.BaseID == "" {
		return rev.Def, 0, nil
	}
	b, err := s.baseFor(ctx, q, doc.ID)
	if err != nil || b == nil {
		return rev.Def, 0, err
	}
	open, err := s.openFor(ctx, q, doc.ID, b.Override)
	if err != nil {
		return rev.Def, 0, err
	}
	return Resolve(b.Def, rev.Overlay, open), b.Rev, nil
}

// EffectiveDefAt ist EffectiveDef mit einer bestimmten, schon freigegebenen Revision der Basis – für die App, die einen
// Entwurf offline auf dem geladenen Stand ausfüllt. baseRev <= 0 oder keine Ableitung: wie EffectiveDef.
func (s Store) EffectiveDefAt(ctx context.Context, q Q, doc *Document, rev *Revision, baseRev int) (Definition, error) {
	if doc.BaseID == "" || baseRev <= 0 {
		return s.EffectiveDef(ctx, q, doc, rev)
	}
	base, err := s.Revision(ctx, q, doc.BaseID, baseRev)
	if err != nil {
		return rev.Def, err
	}
	if base.ReleasedAt == nil {
		return rev.Def, ErrNoRelease
	}
	b, err := s.baseFor(ctx, q, doc.ID)
	if err != nil || b == nil {
		return rev.Def, err
	}
	open, err := s.openFor(ctx, q, doc.ID, b.Override)
	if err != nil {
		return rev.Def, err
	}
	return Resolve(base.Def, rev.Overlay, open), nil
}

// LockBase hält die Firmenvorlage einer Ableitung bis zum Ende der Transaktion fest: Ihre Freigabe wartet so lange.
// Am Anfang des Speicherns rufen – dieselbe Reihenfolge wie bei der Freigabe (erst Basis, dann Ableitung).
func (s Store) LockBase(ctx context.Context, tx pgx.Tx, docID string) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM documents WHERE id = (SELECT base_document_id FROM documents WHERE id = $1::uuid) FOR SHARE`, docID)
	return err
}

// CurrentBaseRev: die Revision der Firmenvorlage, auf der eine Ableitung gerade aufbaut (0 = keine Ableitung).
func (s Store) CurrentBaseRev(ctx context.Context, q Q, docID string) (int, error) {
	b, err := s.baseFor(ctx, q, docID)
	if err != nil || b == nil {
		return 0, err
	}
	return b.Rev, nil
}

// checkDraft prüft eine zu speichernde Definition einer Ableitung gegen die Sperrliste der Basis und liefert das
// Overlay. Für Dokumente ohne Basis liefert sie nil.
func (s Store) checkDraft(ctx context.Context, tx pgx.Tx, docID string, def *Definition) (*string, error) {
	b, err := s.baseFor(ctx, tx, docID)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, s.checkStandalone(ctx, tx, docID, def)
	}
	open, err := s.openFor(ctx, tx, docID, b.Override)
	if err != nil {
		return nil, err
	}
	def.Locked = append([]string(nil), b.Def.Locked...)
	if p := CheckLocked(b.Def, *def, open); len(p) > 0 {
		return nil, LockedError{Problems: p}
	}
	raw, err := json.Marshal(Diff(b.Def, *def, open))
	if err != nil {
		return nil, err
	}
	str := string(raw)
	return &str, nil
}

// checkStandalone: ein eigenständiges Abteilungs- oder persönliches Dokument darf den Pflichtteil des Dokumentenkopfs
// einer verbindlichen Firmenvorlage nicht weglassen – auch nicht mit der Ausnahme „Eigenständiges Dokument“.
func (s Store) checkStandalone(ctx context.Context, q Q, docID string, def *Definition) error {
	var scope, kind string
	if err := q.QueryRow(ctx, `SELECT scope, kind FROM documents WHERE id = $1::uuid`, docID).Scan(&scope, &kind); err != nil {
		return err
	}
	if scope != ScopeDepartment && scope != ScopePersonal {
		return nil
	}
	bd, ok, err := s.mandatoryBase(ctx, q, Kind(kind))
	if err != nil || !ok || bd.Header.Style == HeaderOff {
		return err
	}
	if def.Header.Style == HeaderOff || def.Header.Style == "" || !hasMandatory(def.Header) {
		return LockedError{Problems: []Problem{{Path: "doc_header", Text: "Der Dokumentenkopf mit Nummer, Revision, Stand und Freigeber bleibt immer stehen."}}}
	}
	return nil
}

// mandatoryBase: die verbindliche Firmenvorlage der Art (ok = es gibt eine).
func (s Store) mandatoryBase(ctx context.Context, q Q, k Kind) (Definition, bool, error) {
	co, corev, err := s.Effective(ctx, q, k)
	if err != nil {
		if errors.Is(err, ErrNoRelease) || errors.Is(err, ErrNotFound) {
			return Definition{}, false, nil
		}
		return Definition{}, false, err
	}
	if !co.Binding {
		return Definition{}, false, nil
	}
	return corev.Def, true, nil
}

// checkCompatible prüft das gespeicherte Overlay einer Ableitung gegen die aktuelle Basis (beim Einreichen und Freigeben).
func (s Store) checkCompatible(ctx context.Context, q Q, kind Kind, r *Revision) error {
	b, err := s.baseFor(ctx, q, r.DocumentID)
	if err != nil || b == nil {
		return err
	}
	open, err := s.openFor(ctx, q, r.DocumentID, b.Override)
	if err != nil {
		return err
	}
	if p := Compatible(kind, b.Def, r.Overlay, open); len(p) > 0 {
		return LockedError{Problems: p}
	}
	return nil
}

// flagDerived prüft nach einer neuen Basis-Revision alle Ableitungen mit freigegebener Revision. Was nicht mehr
// passt, wird „Basis geändert – bitte prüfen“ und fällt auf die Basis zurück; was wieder passt, wird freigegeben.
func (s Store) flagDerived(ctx context.Context, tx pgx.Tx, baseDocID string) error {
	var def []byte
	var override bool
	if err := tx.QueryRow(ctx, `SELECT r.definition, b.allow_override FROM documents b JOIN document_revisions r ON r.id = b.current_revision_id
		WHERE b.id = $1::uuid`, baseDocID).Scan(&def, &override); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	base, err := Decode(def)
	if err != nil {
		return err
	}
	type item struct {
		id, kind string
		ov       []byte
	}
	rows, err := tx.Query(ctx, `SELECT d.id::text, d.kind, COALESCE(r.overlay, 'null'::jsonb) FROM documents d
		JOIN document_revisions r ON r.id = d.current_revision_id WHERE d.base_document_id = $1::uuid ORDER BY d.doc_number LIMIT 1000`, baseDocID)
	if err != nil {
		return err
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.kind, &it.ov); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		ov, err := DecodeOverlay(it.ov)
		if err != nil {
			return err
		}
		open, err := s.openFor(ctx, tx, it.id, override)
		if err != nil {
			return err
		}
		probs := Compatible(Kind(it.kind), base, ov, open)
		note := ""
		if len(probs) > 0 {
			note = probs[0].Error()
			if r := []rune(note); len(r) > 300 {
				note = string(r[:300])
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET base_review = $2, base_review_note = $3 WHERE id = $1::uuid`, it.id, len(probs) > 0, note); err != nil {
			return err
		}
	}
	return nil
}

// Recheck prüft eine Ableitung erneut gegen die aktuelle Basis (Knopf „Prüfen“) und setzt oder löscht den Hinweis.
// Mit freigegebener Revision gilt deren Overlay, sonst das des Entwurfs.
func (s Store) Recheck(ctx context.Context, tx pgx.Tx, docID string) ([]Problem, error) {
	kind, err := lockDoc(ctx, tx, docID)
	if err != nil {
		return nil, err
	}
	b, err := s.baseFor(ctx, tx, docID)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrNotBase
	}
	var ovRaw []byte
	if err := tx.QueryRow(ctx, `SELECT COALESCE(r.overlay, 'null'::jsonb) FROM document_revisions r WHERE r.document_id = $1::uuid
		ORDER BY (r.state = 'released') DESC, r.rev DESC LIMIT 1`, docID).Scan(&ovRaw); err != nil {
		return nil, err
	}
	ov, err := DecodeOverlay(ovRaw)
	if err != nil {
		return nil, err
	}
	open, err := s.openFor(ctx, tx, docID, b.Override)
	if err != nil {
		return nil, err
	}
	probs := Compatible(Kind(kind), b.Def, ov, open)
	note := ""
	if len(probs) > 0 {
		note = probs[0].Error()
	}
	_, err = tx.Exec(ctx, `UPDATE documents SET base_review = $2, base_review_note = $3 WHERE id = $1::uuid`, docID, len(probs) > 0, note)
	return probs, err
}

// Derived: die Ableitungen einer Firmenvorlage.
func (s Store) Derived(ctx context.Context, q Q, baseID string) ([]*Document, error) {
	rows, err := q.Query(ctx, `SELECT `+docCols+` FROM documents d WHERE d.base_document_id = $1::uuid ORDER BY d.doc_number LIMIT 1000`, baseID)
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

// Publish setzt an einer Firmenvorlage „verbindlich“, „Abteilung darf abweichen“ und „Standard der Art“.
// Standard braucht eine freigegebene Revision; ein anderer Standard der Art wird dabei abgelöst.
func (s Store) Publish(ctx context.Context, tx pgx.Tx, docID string, binding, override, isDefault bool) error {
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return err
	}
	var scope, kind string
	var cur *string
	if err := tx.QueryRow(ctx, `SELECT scope, kind, current_revision_id::text FROM documents WHERE id = $1::uuid`, docID).Scan(&scope, &kind, &cur); err != nil {
		return err
	}
	if scope != ScopeCompany {
		return ErrNotBase
	}
	if isDefault && cur == nil {
		return ErrNoRelease
	}
	if isDefault {
		if _, err := tx.Exec(ctx, `UPDATE documents SET is_default = false, binding = false WHERE kind = $1 AND scope = 'company' AND is_default AND id <> $2::uuid`, kind, docID); err != nil {
			return err
		}
	}
	if !isDefault && binding {
		binding = false // verbindlich gilt nur für die Standardvorlage der Art
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET binding = $2, allow_override = $3, is_default = $4, updated_at = now() WHERE id = $1::uuid`,
		docID, binding, override, isDefault); err != nil {
		return err
	}
	// Ändert sich „Abteilung darf abweichen“, passen Ableitungen nicht mehr unbedingt: nachprüfen.
	if cur != nil {
		return s.flagDerived(ctx, tx, docID)
	}
	return nil
}

// SetDefault macht eine Abteilungs- oder persönliche Vorlage zum Standard ihrer Art (oder nimmt es zurück).
// Es gilt nur, was mit dem Vorrang (EffectiveFor) zur verbindlichen Firmenvorlage passt.
func (s Store) SetDefault(ctx context.Context, tx pgx.Tx, docID string, on bool) error {
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return err
	}
	var scope, kind, dept, owner string
	var cur *string
	if err := tx.QueryRow(ctx, `SELECT scope, kind, COALESCE(department_id::text, ''), COALESCE(owner_id::text, ''), current_revision_id::text
		FROM documents WHERE id = $1::uuid`, docID).Scan(&scope, &kind, &dept, &owner, &cur); err != nil {
		return err
	}
	if scope != ScopeDepartment && scope != ScopePersonal {
		return ErrBadScope
	}
	if on && cur == nil {
		return ErrNoRelease
	}
	if on {
		rv, err := s.RevisionByID(ctx, tx, *cur)
		if err != nil {
			return err
		}
		d := rv.Def
		if err := s.checkStandalone(ctx, tx, docID, &d); err != nil {
			return err
		}
		if scope == ScopeDepartment {
			_, err := tx.Exec(ctx, `UPDATE documents SET is_default = false WHERE kind = $1 AND scope = 'department' AND department_id = $2::uuid AND is_default AND id <> $3::uuid`, kind, dept, docID)
			if err != nil {
				return err
			}
		} else {
			_, err := tx.Exec(ctx, `UPDATE documents SET is_default = false WHERE kind = $1 AND scope = 'personal' AND owner_id = $2::uuid AND is_default AND id <> $3::uuid`, kind, owner, docID)
			if err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(ctx, `UPDATE documents SET is_default = $2, updated_at = now() WHERE id = $1::uuid`, docID, on)
	return err
}

// ---- Ausnahmen ----

// Exception: ein Antrag auf eine befristete Ausnahme von der Sperre der Firmenvorlage.
type Exception struct {
	ID, DocumentID, State      string
	Tokens                     []string
	Reason, DecisionNote       string
	Days                       int
	RequestedBy, RequestedName string
	RequestedAt                time.Time
	DecidedName                string
	DecidedAt                  *time.Time
	ValidUntil                 *time.Time
	Active                     bool // genehmigt und noch nicht abgelaufen
}

const excCols = `e.id::text, e.document_id::text, e.state, e.tokens, e.reason, e.decision_note, e.requested_days,
	COALESCE(e.requested_by::text, ''), e.requested_name, e.requested_at, e.decided_name, e.decided_at, e.valid_until,
	(e.state = 'granted' AND e.valid_until >= current_date)`

func scanExc(row interface{ Scan(...any) error }) (Exception, error) {
	var e Exception
	err := row.Scan(&e.ID, &e.DocumentID, &e.State, &e.Tokens, &e.Reason, &e.DecisionNote, &e.Days,
		&e.RequestedBy, &e.RequestedName, &e.RequestedAt, &e.DecidedName, &e.DecidedAt, &e.ValidUntil, &e.Active)
	return e, err
}

// Exceptions: alle Anträge zu einem Dokument, neueste zuerst.
func (s Store) Exceptions(ctx context.Context, q Q, docID string) ([]Exception, error) {
	rows, err := q.Query(ctx, `SELECT `+excCols+` FROM document_exceptions e WHERE e.document_id = $1::uuid ORDER BY e.requested_at DESC LIMIT 100`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Exception
	for rows.Next() {
		e, err := scanExc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OpenExceptions: alle noch offenen Anträge (für die Meldung an die Verwaltung).
func (s Store) OpenExceptions(ctx context.Context, q Q) ([]Exception, error) {
	rows, err := q.Query(ctx, `SELECT `+excCols+` FROM document_exceptions e WHERE e.state = 'requested' ORDER BY e.requested_at LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Exception
	for rows.Next() {
		e, err := scanExc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetException liest einen Antrag.
func (s Store) GetException(ctx context.Context, q Q, id string) (Exception, error) {
	e, err := scanExc(q.QueryRow(ctx, `SELECT `+excCols+` FROM document_exceptions e WHERE e.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// RequestException beantragt eine befristete Ausnahme. Eine Ableitung kann Teile ihrer Basis freigeben lassen, ein
// eigenständiges Dokument nur „Eigenständiges Dokument“ trotz verbindlicher Firmenvorlage.
func (s Store) RequestException(ctx context.Context, tx pgx.Tx, docID string, tokens []string, reason string, days int, a Actor) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || len([]rune(reason)) > 500 {
		return "", fmt.Errorf("%w: bitte einen Grund eintragen (höchstens 500 Zeichen)", ErrBadException)
	}
	if days <= 0 {
		days = 30
	}
	if days > 365 {
		return "", fmt.Errorf("%w: höchstens 365 Tage", ErrBadException)
	}
	var uniq []string
	for _, t := range tokens {
		if !slices.Contains(ExceptionTokens, t) {
			return "", fmt.Errorf("%w: unbekannter Teil „%s“", ErrBadException, t)
		}
		if !slices.Contains(uniq, t) {
			uniq = append(uniq, t)
		}
	}
	if len(uniq) == 0 {
		return "", fmt.Errorf("%w: bitte mindestens einen Teil wählen", ErrBadException)
	}
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return "", err
	}
	var scope, baseID string
	if err := tx.QueryRow(ctx, `SELECT scope, COALESCE(base_document_id::text, '') FROM documents WHERE id = $1::uuid`, docID).Scan(&scope, &baseID); err != nil {
		return "", err
	}
	if scope != ScopeDepartment && scope != ScopePersonal {
		return "", ErrBadScope
	}
	for _, t := range uniq {
		if (t == ExceptionStandalone) != (baseID == "") {
			return "", fmt.Errorf("%w: „%s“ passt nicht zu diesem Dokument", ErrBadException, TokenLabel(t))
		}
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_exceptions WHERE document_id = $1::uuid AND state = 'requested'`, docID).Scan(&open); err != nil {
		return "", err
	}
	if open >= 3 {
		return "", ErrExceptionOpen
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO document_exceptions (document_id, tokens, reason, state, requested_days, requested_by, requested_name)
		VALUES ($1::uuid, $2, $3, 'requested', $4, $5::uuid, $6) RETURNING id::text`, docID, uniq, reason, days, a.id(), a.name()).Scan(&id)
	return id, err
}

// DecideException genehmigt (mit Frist in Tagen ab heute) oder lehnt ab. Nur ein offener Antrag.
func (s Store) DecideException(ctx context.Context, tx pgx.Tx, id string, grant bool, days int, note string, a Actor) (string, error) {
	var docID string
	if err := tx.QueryRow(ctx, `SELECT document_id::text FROM document_exceptions WHERE id = $1::uuid`, id).Scan(&docID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return "", err
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 500 {
		return "", fmt.Errorf("%w: der Vermerk ist zu lang", ErrBadException)
	}
	var state string
	var reqDays int
	if err := tx.QueryRow(ctx, `SELECT state, requested_days FROM document_exceptions WHERE id = $1::uuid FOR UPDATE`, id).Scan(&state, &reqDays); err != nil {
		return "", err
	}
	if state != "requested" {
		return "", fmt.Errorf("%w: der Antrag ist schon entschieden", ErrBadException)
	}
	if !grant {
		_, err := tx.Exec(ctx, `UPDATE document_exceptions SET state = 'denied', decided_by = $2::uuid, decided_name = $3, decided_at = now(), decision_note = $4 WHERE id = $1::uuid`,
			id, a.id(), a.name(), note)
		return docID, err
	}
	if days <= 0 {
		days = reqDays
	}
	if days > 365 {
		return "", fmt.Errorf("%w: höchstens 365 Tage", ErrBadException)
	}
	var requester string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(requested_by::text, '') FROM document_exceptions WHERE id = $1::uuid`, id).Scan(&requester); err != nil {
		return "", err
	}
	if requester != "" && requester == a.ID {
		note = strings.TrimSpace(SelfApprovedNote + " " + note) // wer selbst beantragt, vermerkt es offen
		if len([]rune(note)) > 500 {
			note = string([]rune(note)[:500])
		}
	}
	_, err := tx.Exec(ctx, `UPDATE document_exceptions SET state = 'granted', decided_by = $2::uuid, decided_name = $3, decided_at = now(), decision_note = $4,
		valid_until = current_date + $5::int WHERE id = $1::uuid`, id, a.id(), a.name(), note, days)
	if err != nil {
		return "", err
	}
	// Mit der Ausnahme kann eine Ableitung wieder zur Basis passen: „bitte prüfen“ neu bewerten.
	if _, err := s.Recheck(ctx, tx, docID); err != nil && !errors.Is(err, ErrNotBase) {
		return "", err
	}
	return docID, nil
}

// RevokeException nimmt eine genehmigte Ausnahme vorzeitig zurück.
func (s Store) RevokeException(ctx context.Context, tx pgx.Tx, id string, a Actor) (string, error) {
	var docID string
	if err := tx.QueryRow(ctx, `SELECT document_id::text FROM document_exceptions WHERE id = $1::uuid`, id).Scan(&docID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, `UPDATE document_exceptions SET state = 'revoked', decided_by = $2::uuid, decided_name = $3, decided_at = now()
		WHERE id = $1::uuid AND state = 'granted'`, id, a.id(), a.name())
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", fmt.Errorf("%w: die Ausnahme ist nicht (mehr) genehmigt", ErrBadException)
	}
	// Mit der Ausnahme fällt auch die Erlaubnis weg: passt die Ableitung noch zur Basis?
	if _, err := s.Recheck(ctx, tx, docID); err != nil && !errors.Is(err, ErrNotBase) {
		return "", err
	}
	return docID, nil
}

// ---- Vorrang ----

// Scope: für wen ein Dokument erzeugt wird (eigene Kopie, Abteilung samt Oberabteilungen).
type Scope struct {
	UserID  string
	DeptIDs []string
}

// deptChain: die Abteilungen und ihre Oberabteilungen, die engste zuerst.
func deptChain(ctx context.Context, q Q, depts []string) ([]string, error) {
	var ids []string
	for _, d := range depts {
		if d != "" {
			ids = append(ids, d)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `WITH RECURSIVE up(id, parent_id, lvl) AS (
			SELECT id, parent_id, 0 FROM departments WHERE id = ANY($1::uuid[])
			UNION ALL SELECT d.id, d.parent_id, up.lvl + 1 FROM departments d JOIN up ON d.id = up.parent_id WHERE up.lvl < 20)
		SELECT id::text FROM up GROUP BY id ORDER BY min(lvl), id::text`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// acceptable: verstößt dieses Dokument nicht gegen die verbindliche Firmenvorlage?
func (s Store) acceptable(ctx context.Context, q Q, company, cand *Document) (bool, error) {
	if cand.BaseReview {
		return false, nil // „Basis geändert – bitte prüfen“: bis dahin gilt die Basis
	}
	if !company.Binding {
		return true, nil
	}
	if cand.BaseID == company.ID {
		return true, nil
	}
	if company.AllowOverride {
		return true, nil
	}
	if cand.BaseID != "" {
		return false, nil
	}
	open, err := s.openFor(ctx, q, cand.ID, false)
	if err != nil {
		return false, err
	}
	return open[ExceptionStandalone], nil
}

// EffectiveFor liefert das Dokument, das beim Erzeugen gilt: die engste freigegebene Ebene, die nicht gegen eine
// verbindliche Firmenvorlage verstößt (eigene Kopie, Abteilung, Firma). Die Revision trägt die wirksame
// Definition (bei einer Ableitung aus der aktuellen Basis). ErrNoRelease, wenn es keine Firmenvorlage gibt.
func (s Store) EffectiveFor(ctx context.Context, q Q, kind Kind, sc Scope) (*Document, *Revision, error) {
	co, corev, err := s.Effective(ctx, q, kind)
	if err != nil {
		return nil, nil, err
	}
	var cands []string
	if sc.UserID != "" {
		var id string
		err := q.QueryRow(ctx, `SELECT id::text FROM documents WHERE kind = $1 AND scope = 'personal' AND owner_id = $2::uuid AND is_default
			AND current_revision_id IS NOT NULL`, string(kind), sc.UserID).Scan(&id)
		if err == nil {
			cands = append(cands, id)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, err
		}
	}
	chain, err := deptChain(ctx, q, sc.DeptIDs)
	if err != nil {
		return nil, nil, err
	}
	for _, dep := range chain {
		var id string
		err := q.QueryRow(ctx, `SELECT id::text FROM documents WHERE kind = $1 AND scope = 'department' AND department_id = $2::uuid AND is_default
			AND current_revision_id IS NOT NULL`, string(kind), dep).Scan(&id)
		if err == nil {
			cands = append(cands, id)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, err
		}
	}
	for _, id := range cands {
		d, rev, ok, err := s.usable(ctx, q, kind, co, id)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			return d, rev, nil
		}
	}
	return co, corev, nil
}

// usable: Dokument id samt wirksamer Definition, sofern es neben der Firmenvorlage co gelten darf (false = darf nicht).
func (s Store) usable(ctx context.Context, q Q, kind Kind, co *Document, id string) (*Document, *Revision, bool, error) {
	d, err := s.Get(ctx, q, id)
	if err != nil {
		return nil, nil, false, err
	}
	ok, err := s.acceptable(ctx, q, co, d)
	if err != nil {
		return nil, nil, false, err
	}
	if !ok {
		return nil, nil, false, nil
	}
	rev, err := s.Revision(ctx, q, d.ID, d.CurrentRev)
	if err != nil {
		return nil, nil, false, err
	}
	if d.BaseID == "" && (d.Scope == ScopeDepartment || d.Scope == ScopePersonal) {
		// Ein altes eigenständiges Dokument ohne Pflichtkopf wird nicht stillgelegt, sondern bekommt ihn.
		if bd, ok, err := s.mandatoryBase(ctx, q, kind); err != nil {
			return nil, nil, false, err
		} else if ok {
			def := rev.Def
			enforceMandatory(bd, &def)
			rev.Def = def
		}
	}
	resolved := false
	if d.BaseID != "" {
		// Eine Ableitung gilt nur, solange sie zur aktuellen Basis und zu den jetzigen Ausnahmen passt
		// (eine Ausnahme kann abgelaufen, „Abteilung darf abweichen“ abgewählt worden sein).
		b, err := s.baseFor(ctx, q, d.ID)
		if err != nil {
			return nil, nil, false, err
		}
		if b != nil {
			open, err := s.openFor(ctx, q, d.ID, b.Override)
			if err != nil {
				return nil, nil, false, err
			}
			if probs := Compatible(Kind(d.Kind), b.Def, rev.Overlay, open); len(probs) > 0 {
				if s.DB != nil && !s.ReadOnly {
					note := probs[0].Error()
					if r := []rune(note); len(r) > 300 {
						note = string(r[:300])
					}
					_, _ = s.DB.Exec(ctx, `UPDATE documents SET base_review = true, base_review_note = $2 WHERE id = $1::uuid AND NOT base_review`, d.ID, note)
				}
				return nil, nil, false, nil
			}
			rev.BaseRev = b.Rev
			rev.Def = Resolve(b.Def, rev.Overlay, open) // mit der einmal gelesenen Basis, kein zweites Lesen
			resolved = true
		}
	}
	if !resolved {
		def, err := s.EffectiveDef(ctx, q, d, rev)
		if err != nil {
			return nil, nil, false, err
		}
		rev.Def = def
	}
	return d, rev, true, nil
}

// Choices: die freigegebenen Dokumente der Art, die diese Person hier verwenden darf (Auswahl „Vorlage“ der
// Druckvorschau): Firmendokumente, die ihrer Abteilungen und die eigenen – nie an einer verbindlichen
// Firmenvorlage vorbei. Ohne Firmenvorlage gilt die des Programms; zur Wahl stehen dann nur die freigegebenen Firmendokumente
// (ab Werk Hoch- und Querformat).
func (s Store) Choices(ctx context.Context, q Q, kind Kind, sc Scope) ([]*Document, error) {
	co, _, err := s.Effective(ctx, q, kind)
	if err != nil && !errors.Is(err, ErrNoRelease) {
		return nil, err
	}
	chain, err := deptChain(ctx, q, sc.DeptIDs)
	if err != nil {
		return nil, err
	}
	list, err := s.List(ctx, q, Filter{Kind: string(kind), State: "released"})
	if err != nil {
		return nil, err
	}
	var out []*Document
	for _, d := range list {
		if co == nil {
			if d.Scope == ScopeCompany && !d.BaseReview {
				out = append(out, d)
			}
			continue
		}
		switch d.Scope {
		case ScopePersonal:
			if sc.UserID == "" || d.OwnerID != sc.UserID {
				continue
			}
		case ScopeDepartment:
			if !slices.Contains(chain, d.DepartmentID) {
				continue
			}
		}
		if d.ID != co.ID {
			if ok, err := s.acceptable(ctx, q, co, d); err != nil {
				return nil, err
			} else if !ok {
				continue
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// Chosen: ein Dokument aus Choices mit wirksamer Definition; ErrNotFound, wenn es nicht dabei ist oder nicht gelten darf.
func (s Store) Chosen(ctx context.Context, q Q, kind Kind, sc Scope, id string) (*Document, *Revision, error) {
	list, err := s.Choices(ctx, q, kind, sc)
	if err != nil {
		return nil, nil, err
	}
	if !slices.ContainsFunc(list, func(d *Document) bool { return d.ID == id }) {
		return nil, nil, ErrNotFound
	}
	co, corev, err := s.Effective(ctx, q, kind)
	if errors.Is(err, ErrNoRelease) {
		co = &Document{} // keine Firmenvorlage: nichts ist verbindlich
	} else if err != nil {
		return nil, nil, err
	}
	if co.ID == id {
		return co, corev, nil
	}
	d, rev, ok, err := s.usable(ctx, q, kind, co, id)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return d, rev, err
}

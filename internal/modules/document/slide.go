package document

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/protocol"
)

// Folien (Dokumentart „slide“): Der Infobildschirm führt je Folie ein Dokument. Eine Folie mit Live-Objekt
// trägt genau ein Live-Objekt über die ganze Fläche; eine frei gestaltete Folie trägt Text, Bild, Linie usw.

// SlideChangeNote: Änderungsvermerk der automatisch geführten Fassungen.
const (
	SlideImportNote  = "Aus dem Infobildschirm übernommen"
	SlideChangedNote = "Im Infobildschirm geändert"
)

var slideSystem = Actor{Name: "System"}

// SlideLiveDefinition: eine Folie 16:9 mit einem Live-Objekt über die ganze Fläche.
func SlideLiveDefinition(l protocol.Live) Definition {
	f := SlideFormat169
	live := l
	return Definition{
		Schema: 1, Format: f, Outputs: []string{"screen"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Margin: 0, Header: []protocol.Element{}, Footer: []protocol.Element{}}},
		Pages: []Page{{Master: standardMaster, Body: []protocol.Element{
			{Type: protocol.ElLive, X: 0, Y: 0, W: f.W, H: f.H, Live: &live},
		}}},
	}
}

// SlideFreeDefinition: eine leere, frei gestaltbare Folie 16:9 mit Titel.
func SlideFreeDefinition(title string) Definition {
	f := SlideFormat169
	body := []protocol.Element{}
	if title != "" {
		body = append(body, protocol.Element{Type: protocol.ElText, Text: title, X: 20, Y: 20, W: f.W - 40, H: 24,
			Style: protocol.Style{Size: 40, Bold: true}})
	}
	return Definition{
		Schema: 1, Format: f, Outputs: []string{"screen"}, Header: HeaderSpec{Style: HeaderOff},
		Masters: []Master{{Key: standardMaster, Margin: 0, Header: []protocol.Element{}, Footer: []protocol.Element{}}},
		Pages:   []Page{{Master: standardMaster, Body: body}},
	}
}

// CreateReleasedSlide legt ein Firmendokument der Art Folie mit sofort freigegebener Revision 1 an.
func (s Store) CreateReleasedSlide(ctx context.Context, tx pgx.Tx, name string, def Definition, note string) (string, error) {
	if p := Validate(KindSlide, def); len(p) > 0 {
		return "", errors.New(p[0].Text)
	}
	fp, err := Fingerprint(def)
	if err != nil {
		return "", err
	}
	raw, err := marshalDef(def)
	if err != nil {
		return "", err
	}
	if err := LockFonts(ctx, tx, def.Fonts()); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-numbers'))`); err != nil {
		return "", err
	}
	num, err := nextNumber(ctx, tx, NumberPattern(ctx, tx))
	if err != nil {
		return "", err
	}
	var docID, revID string
	if err := tx.QueryRow(ctx, `INSERT INTO documents (kind, name, doc_number, scope, is_default)
		VALUES ('slide', $1, $2, 'company', false) RETURNING id::text`, name, num).Scan(&docID); err != nil {
		return "", err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, fingerprint, change_note,
			created_name, released_name, released_at, valid_from)
		VALUES ($1::uuid, 1, 'released', $2::jsonb, $3, $4, 'System', 'System', now(), CURRENT_DATE) RETURNING id::text`,
		docID, raw, fp, note).Scan(&revID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET current_revision_id = $2::uuid WHERE id = $1::uuid`, docID, revID); err != nil {
		return "", err
	}
	return docID, nil
}

// ErrSlideNoDerive: Folien des Infobildschirms lassen sich nicht ableiten.
var ErrSlideNoDerive = errors.New("Folien des Infobildschirms lassen sich nicht ableiten")

// ErrSlideInReview: Die Folie hat eine Fassung in Prüfung; sie wird nicht überschrieben.
var ErrSlideInReview = errors.New("Das Dokument der Folie ist in Prüfung")

// PublishSlide gibt eine geänderte Definition als neue Revision frei (nichts, wenn sie gleich ist). Ein offener
// Entwurf ab Revision 2 wird dafür verworfen (die Folie im Infobildschirm hat Vorrang).
func (s Store) PublishSlide(ctx context.Context, tx pgx.Tx, docID, name string, def Definition, note string) (bool, error) {
	if p := Validate(KindSlide, def); len(p) > 0 {
		return false, errors.New(p[0].Text)
	}
	fp, err := Fingerprint(def)
	if err != nil {
		return false, err
	}
	if _, err := lockDoc(ctx, tx, docID); err != nil {
		return false, err
	}
	var curFP string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(r.fingerprint, '') FROM documents d JOIN document_revisions r ON r.id = d.current_revision_id
		WHERE d.id = $1::uuid`, docID).Scan(&curFP); err != nil {
		return false, err
	}
	if name != "" {
		if _, err := tx.Exec(ctx, `UPDATE documents SET name = $2 WHERE id = $1::uuid AND name <> $2`, docID, name); err != nil {
			return false, err
		}
	}
	if curFP == fp {
		return false, nil
	}
	var inReview int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_revisions WHERE document_id = $1::uuid AND state = 'review'`, docID).Scan(&inReview); err != nil {
		return false, err
	}
	if inReview > 0 {
		return false, ErrSlideInReview
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM document_revisions WHERE document_id = $1::uuid AND state = 'draft'`, docID)
	if err != nil {
		return false, err
	}
	var drafts []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		drafts = append(drafts, id)
	}
	rows.Close()
	for _, id := range drafts {
		if err := s.DeleteDraft(ctx, tx, id); err != nil {
			return false, err
		}
	}
	r, err := s.NewRevision(ctx, tx, docID, note, slideSystem)
	if err != nil {
		return false, err
	}
	if err := s.SaveDraft(ctx, tx, r.ID, def, note, r.EditedAt, slideSystem); err != nil {
		return false, err
	}
	if p, err := s.Submit(ctx, tx, r.ID, slideSystem); err != nil {
		return false, err
	} else if len(p) > 0 {
		return false, errors.New(p[0].Text)
	}
	if err := s.Release(ctx, tx, r.ID, slideSystem, true, time.Now()); err != nil {
		return false, err
	}
	return true, nil
}

// PurgeSlideDocument löscht das Dokument einer gelöschten Folie samt freigegebener Revisionen. Nur Folien,
// die Sperre der Datenbank nimmt Folien (Art slide) von der Löschsperre aus (Migration 415).
func (s Store) PurgeSlideDocument(ctx context.Context, tx pgx.Tx, docID string) error {
	var kind string
	if err := tx.QueryRow(ctx, `SELECT kind FROM documents WHERE id = $1::uuid`, docID).Scan(&kind); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if kind != string(KindSlide) {
		return errors.New("kein Folien-Dokument")
	}
	return s.DeleteDocument(ctx, tx, docID)
}

// ShowRule: Anzeigezeit einer Folie. Matches fragt, ob sie auf den Zeitpunkt now passt; es zählt die Zeitzone von now,
// im Betrieb die Ortszeit des Servers (Europe/Berlin). Wochentage 1 = Montag bis 7 = Sonntag; leere Liste = alle.
// Von/Bis ist ein Zeitfenster (über Mitternacht erlaubt, dann zählt der Wochentag und das Datum des Beginns).
type ShowRule struct {
	ValidFrom, ValidTo *time.Time
	Weekdays           []int
	From, To           string // HH:MM oder leer
}

func (r ShowRule) Matches(now time.Time) bool {
	cur := now.Format("15:04")
	// Ein Fenster über Mitternacht (Von > Bis) gehört zum Tag seines Beginns: nach Mitternacht zählt noch der Vortag.
	start := now
	if r.From != "" && r.To != "" && r.From > r.To && cur < r.To {
		start = now.AddDate(0, 0, -1)
	}
	day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, now.Location())
	if r.ValidFrom != nil && day.Before(time.Date(r.ValidFrom.Year(), r.ValidFrom.Month(), r.ValidFrom.Day(), 0, 0, 0, 0, now.Location())) {
		return false
	}
	if r.ValidTo != nil && day.After(time.Date(r.ValidTo.Year(), r.ValidTo.Month(), r.ValidTo.Day(), 0, 0, 0, 0, now.Location())) {
		return false
	}
	if len(r.Weekdays) > 0 {
		wd := int(start.Weekday())
		if wd == 0 {
			wd = 7
		}
		ok := false
		for _, d := range r.Weekdays {
			if d == wd {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if r.From != "" && r.To != "" {
		if r.From == r.To {
			return false // leeres Fenster (die Eingabe lehnt es ab)
		}
		if r.From < r.To {
			return cur >= r.From && cur < r.To
		}
		return cur >= r.From || cur < r.To
	}
	return true
}

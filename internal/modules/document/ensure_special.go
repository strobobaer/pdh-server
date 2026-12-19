package document

import (
	"context"
	"time"
)

// SpecialNote: Änderungsvermerk der mitgelieferten Revision 1 der Arten ab D7.
const SpecialNote = "Mitgeliefert (Stand vor dem Dokumenten-Designer)"

// DefaultDefinition: die mitgelieferte Definition einer Art ohne Protokoll-Vorlage (Schichtplan, Mail).
func DefaultDefinition(k Kind) (Definition, bool) {
	std := Master{Key: standardMaster, Margin: 15, Header: nz(nil), Footer: nz(nil)}
	mail := func(m MailSpec) Definition {
		return Definition{Schema: 1, Format: A4Portrait, Outputs: []string{"mail"}, Header: HeaderSpec{Style: HeaderOff},
			Masters: []Master{std}, Pages: []Page{{Master: standardMaster, Body: nz(nil)}}, Mail: &m}
	}
	switch k {
	case KindFormFill:
		return DefaultFillDefinition(), true
	case KindScheduleShift:
		return DefaultShiftDefinition(), true
	case KindMailProtocol:
		return mail(DefaultMailProtocol()), true
	case KindMailGeneral:
		return mail(DefaultMailGeneral()), true
	case KindMailNotify, KindMailReset, KindMailTest:
		return mail(DefaultMailSpec(k)), true
	}
	return Definition{}, false
}

// EnsureSpecialDocuments legt für Schichtplan und Mail-Vorlagen je ein Firmendokument mit Revision 1 „Mitgeliefert“ an, falls es
// noch keines gibt. Die Revision ist sofort freigegeben (Freigeber „System“) und zeichnet genau, was der Stand vor D7 zeichnete.
// Wiederholbar und gleichzeitig ausführbar.
func EnsureSpecialDocuments(ctx context.Context, s Store, today time.Time) error {
	for _, k := range kindOrder {
		info := kinds[k]
		if info.Class == ClassProtocol {
			continue
		}
		def, ok := DefaultDefinition(k)
		if !ok {
			continue
		}
		if err := func() error {
			tx, err := s.DB.Begin(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx)
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-ensure-special'))`); err != nil {
				return err
			}
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM documents WHERE kind = $1 AND scope = 'company' AND is_default`, string(k)).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return nil
			}
			fp, err := Fingerprint(def)
			if err != nil {
				return err
			}
			raw, err := marshalDef(def)
			if err != nil {
				return err
			}
			num, err := nextNumber(ctx, tx, NumberPattern(ctx, tx))
			if err != nil {
				return err
			}
			var docID, revID string
			if err := tx.QueryRow(ctx, `INSERT INTO documents (kind, name, doc_number, scope, is_default)
				VALUES ($1, $2, $3, 'company', true) RETURNING id::text`, string(k), info.Label, num).Scan(&docID); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, fingerprint, change_note,
					created_name, released_name, released_at, valid_from)
				VALUES ($1::uuid, 1, 'released', $2::jsonb, $3, $4, 'System', 'System', now(), $5::date) RETURNING id::text`,
				docID, raw, fp, SpecialNote, today.Format("2006-01-02")).Scan(&revID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE documents SET current_revision_id = $2::uuid WHERE id = $1::uuid`, docID, revID); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}(); err != nil {
			return err
		}
	}
	return nil
}

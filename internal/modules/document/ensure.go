package document

import (
	"context"
	"time"

	"pdh/internal/modules/protocol"
)

// ProtocolImportNote: Änderungsvermerk der übernommenen Revision 1.
const ProtocolImportNote = "Aus der Protokollierung übernommen"

// EnsureProtocolDocuments legt je Protokollart ein Firmendokument mit Revision 1 „Übernommen“ an,
// falls es noch keines gibt. Revision 1 ist sofort freigegeben (Freigeber „System“). Ohne Prüfung sind sonst nur die anderen
// mitgelieferten Fassungen freigegeben (Scheine, Schichtplan, Mails, EnsureShipped) und Etiketten, die keine Prüfung kennen
// (CreateReleased, ReviseReleased). Wiederholbar und gleichzeitig ausführbar.
func EnsureProtocolDocuments(ctx context.Context, s Store, today time.Time) error {
	ps := protocol.Store{DB: s.DB}
	for _, k := range kindOrder {
		info := kinds[k]
		if info.Class != ClassProtocol {
			continue
		}
		if err := ensureCompanyDoc(ctx, s, "document-ensure-protocols", k, info.Label, ProtocolImportNote, today,
			func() (Definition, error) {
				t, err := ps.Template(ctx, info.Protocol)
				return FromProtocolTemplate(t), err
			}); err != nil {
			return err
		}
	}
	return nil
}

// EnsureFormDocuments legt je Scheinart (Ausgabe-/Übergabeschein, Arbeitsschein, Prüfprotokoll) das
// Firmendokument mit der mitgelieferten Vorlage als Revision 1 an, falls es noch keines gibt.
// Wiederholbar und gleichzeitig ausführbar.
func EnsureFormDocuments(ctx context.Context, s Store, today time.Time) error {
	for _, k := range formKindOrder {
		info := kinds[k]
		if err := ensureCompanyDoc(ctx, s, "document-ensure-forms", k, info.Label, FormImportNote, today,
			func() (Definition, error) { return FromProtocolTemplate(info.Builtin()), nil }); err != nil {
			return err
		}
	}
	return nil
}

// ensureCompanyDoc: das Firmenstandard-Dokument einer Art mit Revision 1, falls es fehlt.
func ensureCompanyDoc(ctx context.Context, s Store, lock string, k Kind, label, note string, today time.Time, defFn func() (Definition, error)) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, lock); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM documents WHERE kind = $1 AND scope = 'company' AND is_default`, string(k)).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	def, err := defFn()
	if err != nil {
		return err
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
		VALUES ($1, $2, $3, 'company', true) RETURNING id::text`, string(k), label, num).Scan(&docID); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, fingerprint, change_note,
			created_name, released_name, released_at, valid_from)
		VALUES ($1::uuid, 1, 'released', $2::jsonb, $3, $4, 'System', 'System', now(), $5::date) RETURNING id::text`,
		docID, raw, fp, note, today.Format("2006-01-02")).Scan(&revID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET current_revision_id = $2::uuid WHERE id = $1::uuid`, docID, revID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ISOHeaderNote: Änderungsvermerk der einmal angelegten Revision 2 mit Dokumentenkopf.
const ISOHeaderNote = "ISO-Dokumentkopf mit Nummer, Revision und Freigabe"

// EnsureISOHeaderDrafts legt einmalig je Protokollart einen Entwurf „Revision 2“ mit ISO-Dokumentenkopf an,
// sofern das Standarddokument noch bei der übernommenen Revision 1 steht. Freigeben muss ein Mensch;
// der Merker in app_settings verhindert, dass ein gelöschter Entwurf wiederkommt.
func EnsureISOHeaderDrafts(ctx context.Context, s Store) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-ensure-iso'))`); err != nil {
		return err
	}
	var done int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app_settings WHERE key = 'forms.iso_rev2_done'`).Scan(&done); err != nil {
		return err
	}
	if done > 0 {
		return nil
	}
	for _, k := range kindOrder {
		if kinds[k].Class != ClassProtocol {
			continue
		}
		var docID, revID string
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT d.id::text, r.id::text, r.definition FROM documents d
			JOIN document_revisions r ON r.id = d.current_revision_id
			WHERE d.kind = $1 AND d.scope = 'company' AND d.is_default AND r.rev = 1 AND r.change_note = $2
			  AND (SELECT count(*) FROM document_revisions x WHERE x.document_id = d.id) = 1`, string(k), ProtocolImportNote).Scan(&docID, &revID, &raw)
		if err != nil {
			continue // kein Dokument oder schon weiter bearbeitet
		}
		def, err := Decode(raw)
		if err != nil {
			return err
		}
		def.Header.Style = HeaderISO
		out, err := marshalDef(def)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO document_revisions (document_id, rev, state, definition, change_note, created_name)
			VALUES ($1::uuid, 2, 'draft', $2::jsonb, $3, 'System')`, docID, out, ISOHeaderNote); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ('forms.iso_rev2_done', '1') ON CONFLICT (key) DO NOTHING`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

package document

import (
	"context"

	"pdh/internal/modules/protocol"
)

// StartDefinition: womit ein neues Dokument einer Art beginnt – wie DefaultDefinition, dazu Protokoll- und
// Scheinarten mit der mitgelieferten Vorlage. Ohne Seitengestaltung ließe sich die Vorlage nirgends bearbeiten.
func StartDefinition(k Kind) (Definition, bool) {
	if d, ok := DefaultDefinition(k); ok {
		return d, true
	}
	info := kinds[k]
	switch {
	case info.Protocol != "":
		return FromProtocolTemplate(protocol.Builtin(info.Protocol)), true
	case info.Builtin != nil:
		return FromProtocolTemplate(info.Builtin()), true
	}
	return Definition{}, false
}

// hasBody: steht auf irgendeiner Seite ein Objekt?
func hasBody(d Definition) bool {
	for _, p := range d.Pages {
		if len(p.Body) > 0 {
			return true
		}
	}
	return false
}

// RepairEmptyDrafts ergänzt Entwürfe ohne jede Seitengestaltung (bis 0.82.459 so angelegt) mit der Startfassung
// ihrer Art. Ableitungen, freigegebene Stände und alles mit Seitengestaltung bleiben unverändert. Wiederholbar.
func RepairEmptyDrafts(ctx context.Context, s Store) (int, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT r.id::text, d.kind, r.definition FROM document_revisions r
		JOIN documents d ON d.id = r.document_id
		WHERE r.state = 'draft' AND d.base_document_id IS NULL FOR UPDATE OF r`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	repair := map[string]string{} // Revision → neue Definition
	for rows.Next() {
		var id, kind string
		var raw []byte
		if err := rows.Scan(&id, &kind, &raw); err != nil {
			return 0, err
		}
		old, err := Decode(raw)
		if err != nil || len(old.Masters) > 0 || hasBody(old) {
			continue // Unlesbares und alles mit Inhalt bleibt liegen
		}
		def, ok := StartDefinition(Kind(kind))
		if !ok {
			continue
		}
		if repair[id], err = marshalDef(def); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	rows.Close()
	for id, raw := range repair {
		// Entwürfe haben keinen Fingerabdruck; er entsteht beim Einreichen.
		if _, err := tx.Exec(ctx, `UPDATE document_revisions SET definition = $2::jsonb WHERE id = $1::uuid`, id, raw); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(repair), nil
}

package web

// Etikettenvorlagen als Dokumente (Dokumenten-Designer D5). Die Arten label.part, label.asset, label.it und
// label.kanban liegen in „documents“ (Firmendokumente, immer sofort freigegeben); der Etiketten-Designer ist
// ihre Bearbeitungsfläche. ZPL, DYMO und PDF zeichnen weiter mit den vorhandenen Zeichnern (label_designer.go),
// die Dokumente liefern nur die Objekte (Text, Feld, QR, Logo). Mit dem Rückfall-Schalter
// „forms.fallback.labels“ gilt wieder die Tabelle label_templates.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	settingLabelsFallback = "forms.fallback.labels"
	settingLabelsMigrated = "forms.labels_migrated"
)

// labelsLegacy: true = Rückfall auf die alte Tabelle label_templates.
func (h *Handler) labelsLegacy(ctx context.Context) bool {
	return h.appSetting(ctx, settingLabelsFallback, "0") == "1"
}

func labelDocKind(kind string) document.Kind { return document.Kind("label." + kind) }

func labelKindOfDoc(docKind string) string { return strings.TrimPrefix(docKind, "label.") }

// labelDocDefinition: Definition eines Etiketts – eine Seite in der Größe des Etiketts, ein Master ohne Rand.
func labelDocDefinition(s labelSize, elements []labelElement) document.Definition {
	body := make([]protocol.Element, 0, len(elements))
	for _, e := range elements {
		body = append(body, labelElementToDoc(e))
	}
	return document.Definition{
		Schema:  1,
		Format:  document.Format{Size: s.Key, Orientation: "P", W: s.W, H: s.H},
		Outputs: []string{"pdf", "zpl", "dymo", "screen"},
		Header:  document.HeaderSpec{Style: document.HeaderOff},
		Masters: []document.Master{{Key: "standard"}},
		Pages:   []document.Page{{Master: "standard", Body: body}},
	}
}

func labelElementToDoc(e labelElement) protocol.Element {
	el := protocol.Element{
		X: e.X, Y: e.Y, W: e.W, H: e.H, Text: e.Text,
		Style:  protocol.Style{Size: e.Size, Bold: e.Bold, Mono: e.Mono, Align: e.Align, Underline: e.Line},
		Lines:  e.Lines, Max: e.Max, Prefix: e.Prefix, Hidden: !e.Visible, MinSize: e.Min,
	}
	el.ID, el.Name, el.Rot = e.ID, e.Name, e.Rot
	switch e.Key {
	case "qr":
		el.Type = protocol.ElQR
	case "logo":
		el.Type, el.Field = "image", "logo"
	case labelKeyXText:
		el.Type = protocol.ElText
	case labelKeyImage:
		el.Type, el.Asset, el.Fit = protocol.ElImage, e.Asset, e.Fit
	case labelKeyLine:
		el.Type, el.Style.BorderW = protocol.ElLine, e.Th
	case labelKeyBox:
		el.Type, el.Style.BorderW = protocol.ElBox, e.Th
	case labelKeyBarcode:
		el.Type, el.Field, el.Hri = protocol.ElBarcode, e.Src, e.Hri
	default:
		el.Type, el.Field = "field", e.Key
	}
	return el
}

func labelElementFromDoc(el protocol.Element) labelElement {
	key := el.Field
	switch el.Type {
	case protocol.ElImage:
		if el.Field == "" {
			key = labelKeyImage
		}
	case protocol.ElQR:
		key = "qr"
	case protocol.ElText:
		key = labelKeyXText
	case protocol.ElLine:
		key = labelKeyLine
	case protocol.ElBox:
		key = labelKeyBox
	case protocol.ElBarcode:
		key = labelKeyBarcode
	}
	e := labelElement{
		Key: key, X: el.X, Y: el.Y, W: el.W, H: el.H, Size: el.Style.Size, Bold: el.Style.Bold, Mono: el.Style.Mono,
		Align: el.Style.Align, Max: el.Max, Lines: el.Lines, Line: el.Style.Underline, Prefix: el.Prefix, Text: el.Text,
		Visible: !el.Hidden, Rot: el.Rot, Min: el.MinSize,
	}
	if isLabelExtraKey(key) {
		e.ID, e.Name = el.ID, el.Name
		switch key {
		case labelKeyLine, labelKeyBox:
			e.Th = el.Style.BorderW
		case labelKeyImage:
			e.Asset, e.Fit = el.Asset, el.Fit
		case labelKeyBarcode:
			e.Src, e.Hri = el.Field, el.Hri
		}
	}
	return e
}

// labelFromDefinition: Größe und Elemente aus einer Definition.
func labelFromDefinition(def document.Definition) (sizeKey string, w, h float64, els []labelElement) {
	sizeKey, w, h = def.Format.Size, def.Format.W, def.Format.H
	if len(def.Pages) > 0 {
		for _, e := range def.Pages[0].Body {
			els = append(els, labelElementFromDoc(e))
		}
	}
	return
}

const labelDocCols = `d.id::text, d.kind, d.name, d.size_key, d.is_default, d.size_default, d.updated_at, rv.rev,
	rv.definition::text, COALESCE(NULLIF(rv.released_name, ''), '')`

const labelDocFrom = ` FROM documents d JOIN document_revisions rv ON rv.id = d.current_revision_id
	WHERE d.kind LIKE 'label.%' AND d.archived_at IS NULL AND d.scope = 'company'`

func scanLabelDoc(row pgx.Row) (labelTemplate, error) {
	var t labelTemplate
	var kind, raw string
	if err := row.Scan(&t.ID, &kind, &t.Name, &t.SizeKey, &t.IsDefault, &t.SizeDefault, &t.UpdatedAt, &t.Rev, &raw, &t.UpdatedBy); err != nil {
		return t, err
	}
	t.Kind = labelKindOfDoc(kind)
	var def document.Definition
	if json.Unmarshal([]byte(raw), &def) == nil {
		key, w, h, els := labelFromDefinition(def)
		t.W, t.H, t.Elements = w, h, els
		if t.SizeKey == "" {
			t.SizeKey = key
		}
	}
	return t, nil
}

func (h *Handler) listLabelDocs(ctx context.Context, kind string) ([]labelTemplate, error) {
	rows, err := h.db.Query(ctx, `SELECT `+labelDocCols+labelDocFrom+` AND ($1 = '' OR d.kind = 'label.' || $1)
		ORDER BY d.kind, lower(d.name)`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []labelTemplate
	for rows.Next() {
		t, err := scanLabelDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (h *Handler) getLabelDoc(ctx context.Context, id string) (labelTemplate, error) {
	return getLabelDocQ(ctx, h.db, id)
}

func getLabelDocQ(ctx context.Context, q setupDB, id string) (labelTemplate, error) {
	if !bareUUIDRe.MatchString(id) {
		return labelTemplate{}, errLabelGone
	}
	t, err := scanLabelDoc(q.QueryRow(ctx, `SELECT `+labelDocCols+labelDocFrom+` AND d.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errLabelGone
	}
	return t, err
}

func labelDocError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "documents_name" {
		return errLabelNameTaken
	}
	if errors.Is(err, document.ErrLabelStale) {
		return errLabelStale
	}
	return err
}

// labelActor: Person hinter einer Änderung (leer = System).
func (h *Handler) labelActor(ctx context.Context, userID string) document.Actor {
	a := document.Actor{ID: userID, Name: "System"}
	if userID == "" {
		return a
	}
	var n string
	if h.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(TRIM(first_name || ' ' || last_name), ''), username) FROM users WHERE id = $1::uuid`, userID).Scan(&n) == nil && n != "" {
		a.Name = n
	}
	return a
}

func (h *Handler) createLabelDoc(ctx context.Context, kind, name string, s labelSize, elements []labelElement, userID string) (string, error) {
	return h.createLabelDocFrom(ctx, "", kind, name, s, elements, userID)
}

func (h *Handler) createLabelDocFrom(ctx context.Context, source, kind, name string, s labelSize, elements []labelElement, userID string) (string, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	id, err := h.createLabelDocFromTx(ctx, tx, source, kind, name, s, elements, userID)
	if err != nil {
		return "", err
	}
	return id, labelDocError(tx.Commit(ctx))
}

// createLabelDocTx: prüfen und anlegen in der Transaktion des Aufrufers (Seite und KI-Zugang).
func (h *Handler) createLabelDocTx(ctx context.Context, tx pgx.Tx, kind, name string, s labelSize, elements []labelElement, userID string) (string, error) {
	return h.createLabelDocFromTx(ctx, tx, "", kind, name, s, elements, userID)
}

// createLabelDocFromTx: source ist die Vorlage, aus der die Elemente stammen; ihre Bilder werden mitkopiert. Andere Bilder fallen weg.
func (h *Handler) createLabelDocFromTx(ctx context.Context, tx pgx.Tx, source, kind, name string, s labelSize, elements []labelElement, userID string) (string, error) {
	if labelKindLabel(kind) == "" {
		return "", errLabelKind
	}
	name, err := labelName(name)
	if err != nil {
		return "", err
	}
	if _, ok := labelSizeFor(s.Key, s.W, s.H); !ok {
		return "", errLabelSize
	}
	if elements == nil {
		elements = defaultKindLayout(kind, s).Elements
	}
	if elements, err = labelCleanElements(kind, s, elements); err != nil {
		return "", err
	}
	images := map[string]string{} // alt → neu
	for i := range elements {
		old := elements[i].Asset
		if old == "" {
			continue
		}
		if _, ok := images[old]; !ok {
			id := ""
			if source != "" {
				err := tx.QueryRow(ctx, `SELECT pdh_uuid_v7()::text FROM doc_assets WHERE id = $1::uuid AND document_id = $2::uuid`, old, source).Scan(&id)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return "", err
				}
			}
			images[old] = id
		}
		elements[i].Asset = images[old]
	}
	doc := &document.Document{Kind: string(labelDocKind(kind)), Name: name, Scope: document.ScopeCompany}
	if err := h.docStore().CreateReleased(ctx, tx, doc, labelDocDefinition(s, elements), document.LabelNewNote, h.labelActor(ctx, userID), time.Now()); err != nil {
		return "", labelDocError(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE documents SET size_key = $2 WHERE id = $1::uuid`, doc.ID, s.Key); err != nil {
		return "", err
	}
	for old, id := range images {
		if id == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO doc_assets (id, document_id, name, mime, size_bytes, sha256, data, created_by)
			SELECT $1::uuid, $2::uuid, name, mime, size_bytes, sha256, data, created_by FROM doc_assets WHERE id = $3::uuid`, id, doc.ID, old); err != nil {
			return "", err
		}
	}
	return doc.ID, nil
}

// labelCleanElements: begrenzte Elemente; mindestens eines muss sichtbar sein.
func labelCleanElements(kind string, s labelSize, elements []labelElement) ([]labelElement, error) {
	l := labelLayout{Elements: append([]labelElement(nil), elements...)}
	l.sanitizeFor(kind, s)
	for _, e := range l.Elements {
		if e.Visible {
			return l.Elements, nil
		}
	}
	return nil, errLabelEmpty
}

func (h *Handler) copyLabelDoc(ctx context.Context, kind, source, name string, s *labelSize, userID string) (string, error) {
	if source == "" {
		if s == nil {
			d := labelDefaultSize(kind)
			s = &d
		}
		return h.createLabelDoc(ctx, kind, name, *s, nil, userID)
	}
	t, err := h.getLabelDoc(ctx, source)
	if err != nil {
		return "", err
	}
	if s == nil {
		own := t.Size()
		s = &own
	}
	return h.createLabelDocFrom(ctx, t.ID, t.Kind, name, *s, t.LayoutFor(*s).Elements, userID)
}

func (h *Handler) renameLabelDoc(ctx context.Context, id, name, userID string) error {
	name, err := labelName(name)
	if err != nil {
		return err
	}
	if !bareUUIDRe.MatchString(id) {
		return errLabelGone
	}
	tag, err := h.db.Exec(ctx, `UPDATE documents SET name = $2, updated_at = clock_timestamp() WHERE id = $1::uuid
		AND kind LIKE 'label.%' AND archived_at IS NULL`, id, name)
	if err != nil {
		return labelDocError(err)
	}
	if tag.RowsAffected() == 0 {
		return errLabelGone
	}
	return nil
}

func (h *Handler) saveLabelDoc(ctx context.Context, id, name string, s labelSize, elements []labelElement, userID, version string) (string, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	saved, err := h.saveLabelDocTx(ctx, tx, id, name, s, elements, userID, version)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", labelDocError(err)
	}
	return saved, nil
}

func (h *Handler) saveLabelDocTx(ctx context.Context, tx pgx.Tx, id, name string, s labelSize, elements []labelElement, userID, version string) (string, error) {
	t, err := getLabelDocQ(ctx, tx, id)
	if err != nil {
		return "", err
	}
	if name, err = labelName(name); err != nil {
		return "", err
	}
	if _, ok := labelSizeFor(s.Key, s.W, s.H); !ok {
		return "", errLabelSize
	}
	if elements, err = labelCleanElements(t.Kind, s, elements); err != nil {
		return "", err
	}
	if version != "" && version != labelVersion(t.UpdatedAt) {
		return "", errLabelStale
	}
	def := labelDocDefinition(s, elements)
	if own, err := h.docStore().AssetsOwned(ctx, tx, id, def.AssetIDs()); err != nil {
		return "", err
	} else if !own {
		return "", errLabelImage
	}
	saved, err := h.docStore().ReviseReleased(ctx, tx, id, def, t.UpdatedAt, document.LabelSaveNote, h.labelActor(ctx, userID))
	if err != nil {
		return "", labelDocError(err)
	}
	// Name, Größe und die Vorgabe je Größe (entfällt bei geänderter Größe) stehen am Dokument selbst.
	if _, err := tx.Exec(ctx, `UPDATE documents SET name = $2, size_key = $3, size_default = size_default AND size_key = $3
		WHERE id = $1::uuid`, id, name, s.Key); err != nil {
		return "", labelDocError(err)
	}
	return labelVersion(saved), nil
}

func (h *Handler) setLabelDocDefault(ctx context.Context, id string, on bool) error {
	t, err := h.getLabelDoc(ctx, id)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh.label_default.' || $1))`, t.Kind); err != nil {
		return err
	}
	if on {
		if _, err = tx.Exec(ctx, `UPDATE documents SET is_default = FALSE WHERE kind = 'label.' || $1 AND is_default AND id <> $2::uuid`, t.Kind, id); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE documents SET is_default = $2 WHERE id = $1::uuid AND archived_at IS NULL`, id, on)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errLabelGone
	}
	return tx.Commit(ctx)
}

func (h *Handler) clearLabelDocSizeDefault(ctx context.Context, id string) error {
	if !bareUUIDRe.MatchString(id) {
		return errLabelGone
	}
	tag, err := h.db.Exec(ctx, `UPDATE documents SET size_default = FALSE WHERE id = $1::uuid AND kind LIKE 'label.%'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errLabelGone
	}
	return nil
}

func (h *Handler) deleteLabelDoc(ctx context.Context, id string) error {
	if !bareUUIDRe.MatchString(id) {
		return errLabelGone
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE id = $1::uuid AND kind LIKE 'label.%' AND archived_at IS NULL)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return errLabelGone
	}
	if _, err := h.docStore().LabelDelete(ctx, tx, id); err != nil {
		return labelDocError(err)
	}
	return labelDocError(tx.Commit(ctx))
}

// recordLabelUse hält fest, dass Etiketten nach einer Vorlage gedruckt wurden (ein Vermerk je Druckauftrag).
// Ohne Vorlage (mitgeliefert) oder im Rückfall wird nichts vermerkt. Ein Fehler hier bricht den Druck nicht ab.
func (h *Handler) recordLabelUse(ctx context.Context, t *labelTemplate, output string, count int, userID string) {
	if t == nil || t.Rev == 0 || count <= 0 || h.labelsLegacy(ctx) {
		return
	}
	err := h.docStore().RecordUse(ctx, h.db, document.Use{DocumentID: t.ID, Revision: t.Rev, Output: output,
		By: h.labelActor(ctx, userID), Count: count})
	if err != nil {
		componentLog("etiketten").Warn().Err(err).Msg("verwendungsvermerk")
	}
}

// EnsureLabelDocuments übernimmt die Zeilen aus label_templates einmal als Dokumente (Revision 1, freigegeben
// von „System“). Wiederholbar: schon übernommene (gleiche Art, Name) werden übersprungen.
func (h *Handler) EnsureLabelDocuments(ctx context.Context) error {
	if h.appSetting(ctx, settingLabelsMigrated, "0") == "1" {
		return nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('document-ensure-labels'))`); err != nil {
		return err
	}
	old, err := h.listLabelTemplatesLegacy(ctx, "")
	if err != nil {
		return err
	}
	store := h.docStore()
	sys := document.Actor{Name: "System"}
	for _, t := range old {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM documents WHERE kind = $1 AND lower(name) = lower($2) AND archived_at IS NULL`,
			string(labelDocKind(t.Kind)), t.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		s := t.Size()
		doc := &document.Document{Kind: string(labelDocKind(t.Kind)), Name: t.Name, Scope: document.ScopeCompany, IsDefault: t.IsDefault}
		if err := store.CreateReleased(ctx, tx, doc, labelDocDefinition(s, t.Layout().Elements), document.LabelImportNote, sys, time.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET size_key = $2, size_default = $3 WHERE id = $1::uuid`, doc.ID, t.SizeKey, t.SizeDefault); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value) VALUES ($1, '1') ON CONFLICT (key) DO UPDATE SET value = '1'`, settingLabelsMigrated); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// labelsPending: true, solange die Übernahme nicht lief und die alte Tabelle noch Vorlagen hält
// (nur im Dokumentenbetrieb; ein Lesefehler gilt als „nicht wartend“).
func (h *Handler) labelsPending(ctx context.Context) bool {
	if h.labelsLegacy(ctx) || h.appSetting(ctx, settingLabelsMigrated, "0") == "1" {
		return false
	}
	var n int
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM label_templates`).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// recordLabelJobUses: ein Verwendungsvermerk je benutzter Vorlage mit der Zahl der gedruckten Etiketten.
func (h *Handler) recordLabelJobUses(ctx context.Context, job labelJob, items []labelItem, copies int, output, userID string) {
	counts := map[string]int{}
	for _, it := range items {
		counts[it.labelKind()] += copies
	}
	for kind, t := range job.Used {
		h.recordLabelUse(ctx, t, output, counts[kind], userID)
	}
}
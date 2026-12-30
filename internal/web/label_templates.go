package web

// Speicher der Etiketten-Vorlagen (Tabelle label_templates) und die Auswahl beim Drucken.
// „Mitgeliefert“ ist keine Zeile: ohne Vorlage druckt der feste Code wie bisher.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// labelBuiltIn: Wert der Vorlagenwahl für die mitgelieferte Gestaltung.
const labelBuiltIn = "std"

const labelNameMax = 80

var (
	errLabelName      = errors.New("Bitte einen Namen angeben.")
	errLabelNameTaken = errors.New("Diesen Namen gibt es bei dieser Art schon.")
	errLabelKind      = errors.New("Unbekannte Etikettenart.")
	errLabelSize      = errors.New("Ungültige Etikettengröße (Breite 20–297 mm, Höhe 10–420 mm).")
	errLabelImage     = errors.New("Das Bild gehört nicht zu dieser Vorlage. Bitte im Designer neu auswählen.")
	errLabelGone      = errors.New("Die Vorlage gibt es nicht mehr.")
	errLabelEmpty     = errors.New("Mindestens ein Feld muss sichtbar sein.")
	errLabelStale     = errors.New("Die Vorlage wurde inzwischen geändert. Bitte die Seite neu laden.")
)

type labelTemplate struct {
	ID, Kind, Name, SizeKey string
	W, H                    float64
	Elements                []labelElement
	IsDefault               bool // Standardvorlage der Art
	SizeDefault             bool // Vorgabe der Art für diese Größe (aus der Übernahme)
	UpdatedAt               time.Time
	UpdatedBy               string
	Rev                     int // freigegebene Revision des Dokuments (0 = Rückfalltabelle)
}

func (t labelTemplate) Size() labelSize {
	if s, ok := labelSizeFor(t.SizeKey, t.W, t.H); ok {
		return s
	}
	return labelSizes[0]
}

// Layout in der Größe der Vorlage (begrenzt, fehlende Felder ergänzt).
func (t labelTemplate) Layout() labelLayout {
	l := labelLayout{Elements: append([]labelElement(nil), t.Elements...)}
	l.sanitizeFor(t.Kind, t.Size())
	return l
}

// LayoutFor: Layout für die Größe s, bei anderen Maßen maßstäblich umgerechnet.
func (t labelTemplate) LayoutFor(s labelSize) labelLayout {
	l, own := t.Layout(), t.Size()
	if own.W != s.W || own.H != s.H {
		return scaleLayout(l, own, s)
	}
	l.Size = s.Key
	return l
}

// resolveLabelChoice: die Vorlage für einen Druck (nil = mitgeliefert). Gewählt > „std“ >
// Standardvorlage der Art > Vorgabe der Größe.
func resolveLabelChoice(list []labelTemplate, kind, tpl, sizeKey string) *labelTemplate {
	if tpl == labelBuiltIn {
		return nil
	}
	var def, bySize *labelTemplate
	for i := range list {
		t := &list[i]
		if t.Kind != kind {
			continue
		}
		if tpl != "" && t.ID == tpl {
			return t
		}
		if t.IsDefault {
			def = t
		}
		if t.SizeDefault && sizeKey != "" && t.SizeKey == sizeKey {
			bySize = t
		}
	}
	if def != nil {
		return def
	}
	return bySize
}

const labelTemplateCols = `t.id::text, t.kind, t.name, t.size_key, t.width_mm::float8, t.height_mm::float8,
	t.elements::text, t.is_default, t.size_default, t.updated_at,
	COALESCE((SELECT NULLIF(TRIM(u.first_name || ' ' || u.last_name), '') FROM users u WHERE u.id = t.updated_by), '')`

func scanLabelTemplate(row pgx.Row) (labelTemplate, error) {
	var t labelTemplate
	var raw string
	err := row.Scan(&t.ID, &t.Kind, &t.Name, &t.SizeKey, &t.W, &t.H, &raw, &t.IsDefault, &t.SizeDefault, &t.UpdatedAt, &t.UpdatedBy)
	if err == nil && json.Unmarshal([]byte(raw), &t.Elements) != nil {
		t.Elements = nil // unlesbar: die fehlenden Felder kommen ausgeblendet dazu
	}
	return t, err
}

// listLabelTemplates: alle Vorlagen (kind leer) bzw. die einer Art, nach Name.
func (h *Handler) listLabelTemplatesLegacy(ctx context.Context, kind string) ([]labelTemplate, error) {
	rows, err := h.db.Query(ctx, `SELECT `+labelTemplateCols+` FROM label_templates t
		WHERE $1 = '' OR t.kind = $1 ORDER BY t.kind, lower(t.name)`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []labelTemplate
	for rows.Next() {
		t, err := scanLabelTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (h *Handler) getLabelTemplateLegacy(ctx context.Context, id string) (labelTemplate, error) {
	if !bareUUIDRe.MatchString(id) {
		return labelTemplate{}, errLabelGone
	}
	t, err := scanLabelTemplate(h.db.QueryRow(ctx, `SELECT `+labelTemplateCols+` FROM label_templates t WHERE t.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, errLabelGone
	}
	return t, err
}

func labelName(name string) (string, error) {
	name = strings.TrimSpace(printSafe(name))
	if name == "" {
		return "", errLabelName
	}
	if r := []rune(name); len(r) > labelNameMax {
		name = strings.TrimSpace(string(r[:labelNameMax]))
	}
	return name, nil
}

func labelDBError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "label_templates_name" {
		return errLabelNameTaken
	}
	return err
}

// labelElementsJSON: begrenzte Elemente; mindestens eines muss sichtbar sein.
func labelElementsJSON(kind string, s labelSize, elements []labelElement) (string, error) {
	l := labelLayout{Elements: append([]labelElement(nil), elements...)}
	l.sanitizeFor(kind, s)
	visible := false
	for _, e := range l.Elements {
		visible = visible || e.Visible
	}
	if !visible {
		return "", errLabelEmpty
	}
	raw, err := json.Marshal(l.Elements)
	return string(raw), err
}

// createLabelTemplate legt eine Vorlage an; elements nil = Ausgangslayout der Art.
func (h *Handler) createLabelTemplateLegacy(ctx context.Context, kind, name string, s labelSize, elements []labelElement, userID string) (string, error) {
	if labelKindLabel(kind) == "" {
		return "", errLabelKind
	}
	if kind == "tool" { // die alte Tabelle kennt diese Art nicht
		return "", errors.New("Etiketten für Werkzeuge gibt es nur im neuen Designer.")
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
	raw, err := labelElementsJSON(kind, s, elements)
	if err != nil {
		return "", err
	}
	var id string
	err = h.db.QueryRow(ctx, `INSERT INTO label_templates (kind, name, size_key, width_mm, height_mm, elements, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, NULLIF($7, '')::uuid) RETURNING id::text`,
		kind, name, s.Key, s.W, s.H, raw, userID).Scan(&id)
	return id, labelDBError(err)
}

// copyLabelTemplate: Kopie innerhalb der Art. source leer = Nachbildung der mitgelieferten
// Gestaltung; s nil = Größe der Quelle.
func (h *Handler) copyLabelTemplateLegacy(ctx context.Context, kind, source, name string, s *labelSize, userID string) (string, error) {
	if source == "" {
		if s == nil {
			d := labelDefaultSize(kind)
			s = &d
		}
		return h.createLabelTemplateLegacy(ctx, kind, name, *s, nil, userID)
	}
	t, err := h.getLabelTemplateLegacy(ctx, source)
	if err != nil {
		return "", err
	}
	if s == nil {
		own := t.Size()
		s = &own
	}
	return h.createLabelTemplateLegacy(ctx, t.Kind, name, *s, t.LayoutFor(*s).Elements, userID)
}

// labelDefaultSize: Größe einer neuen Vorlage, wenn keine gewählt wurde.
func labelDefaultSize(kind string) labelSize {
	if kind == "kanban" {
		s, _ := labelSizeFor("", 90, 128)
		return s
	}
	return labelSizes[0]
}

func (h *Handler) labelExec(ctx context.Context, q string, args ...any) error {
	tag, err := h.db.Exec(ctx, q, args...)
	if err != nil {
		return labelDBError(err)
	}
	if tag.RowsAffected() == 0 {
		return errLabelGone
	}
	return nil
}

func (h *Handler) renameLabelTemplateLegacy(ctx context.Context, id, name, userID string) error {
	name, err := labelName(name)
	if err != nil {
		return err
	}
	if !bareUUIDRe.MatchString(id) {
		return errLabelGone
	}
	return h.labelExec(ctx, `UPDATE label_templates SET name = $2, updated_at = now(), updated_by = NULLIF($3, '')::uuid
		WHERE id = $1::uuid`, id, name, userID)
}

// saveLabelTemplate speichert Name, Größe und Elemente. Eine Vorgabe je Größe entfällt, wenn
// sich die Größe ändert.
func (h *Handler) saveLabelTemplateLegacy(ctx context.Context, id, name string, s labelSize, elements []labelElement, userID, version string) (string, error) {
	t, err := h.getLabelTemplateLegacy(ctx, id)
	if err != nil {
		return "", err
	}
	if name, err = labelName(name); err != nil {
		return "", err
	}
	if _, ok := labelSizeFor(s.Key, s.W, s.H); !ok {
		return "", errLabelSize
	}
	raw, err := labelElementsJSON(t.Kind, s, elements)
	if err != nil {
		return "", err
	}
	// version: Stand beim Öffnen des Editors (leer = nicht prüfen)
	if version != "" && version != labelVersion(t.UpdatedAt) {
		return "", errLabelStale
	}
	// neuer Stand direkt aus dem UPDATE: ein späteres Nachlesen könnte schon eine fremde Änderung sehen
	var saved time.Time
	err = h.db.QueryRow(ctx, `UPDATE label_templates SET name = $2, size_key = $3, width_mm = $4, height_mm = $5,
		elements = $6::jsonb, size_default = size_default AND size_key = $3, updated_at = now(), updated_by = NULLIF($7, '')::uuid
		WHERE id = $1::uuid AND updated_at = $8 RETURNING updated_at`, id, name, s.Key, s.W, s.H, raw, userID, t.UpdatedAt).Scan(&saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errLabelStale
	}
	if err != nil {
		return "", labelDBError(err)
	}
	return labelVersion(saved), nil
}

// labelVersion: Stand einer Vorlage für die Prüfung beim Speichern.
func labelVersion(t time.Time) string { return strconv.FormatInt(t.UnixMicro(), 10) }

// setLabelDefault macht die Vorlage zum Standard ihrer Art (on=false: kein Standard mehr).
func (h *Handler) setLabelDefaultLegacy(ctx context.Context, id string, on bool) error {
	t, err := h.getLabelTemplateLegacy(ctx, id)
	if err != nil {
		return err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// gleichzeitiges Setzen zweier Standardvorlagen einer Art nacheinander ausführen
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh.label_default.' || $1))`, t.Kind); err != nil {
		return err
	}
	if on {
		if _, err = tx.Exec(ctx, `UPDATE label_templates SET is_default = FALSE WHERE kind = $1 AND is_default AND id <> $2::uuid`, t.Kind, id); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE label_templates SET is_default = $2 WHERE id = $1::uuid`, id, on)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errLabelGone
	}
	return tx.Commit(ctx)
}

// clearLabelSizeDefault: „Vorgabe aufheben“ – die Größe druckt wieder mitgeliefert.
func (h *Handler) clearLabelSizeDefaultLegacy(ctx context.Context, id string) error {
	if !bareUUIDRe.MatchString(id) {
		return errLabelGone
	}
	return h.labelExec(ctx, `UPDATE label_templates SET size_default = FALSE WHERE id = $1::uuid`, id)
}

func (h *Handler) deleteLabelTemplateLegacy(ctx context.Context, id string) error {
	if !bareUUIDRe.MatchString(id) {
		return errLabelGone
	}
	return h.labelExec(ctx, `DELETE FROM label_templates WHERE id = $1::uuid`, id)
}

// Die Zugriffe unten gehen an die Dokumente (label_docs.go) oder – mit dem Rückfall-Schalter
// „forms.fallback.labels“ – an die alte Tabelle.

func (h *Handler) listLabelTemplates(ctx context.Context, kind string) ([]labelTemplate, error) {
	if h.labelsLegacy(ctx) {
		return h.listLabelTemplatesLegacy(ctx, kind)
	}
	return h.listLabelDocs(ctx, kind)
}

func (h *Handler) getLabelTemplate(ctx context.Context, id string) (labelTemplate, error) {
	if h.labelsLegacy(ctx) {
		return h.getLabelTemplateLegacy(ctx, id)
	}
	return h.getLabelDoc(ctx, id)
}

func (h *Handler) createLabelTemplate(ctx context.Context, kind, name string, s labelSize, elements []labelElement, userID string) (string, error) {
	if h.labelsLegacy(ctx) {
		return h.createLabelTemplateLegacy(ctx, kind, name, s, elements, userID)
	}
	return h.createLabelDoc(ctx, kind, name, s, elements, userID)
}

func (h *Handler) copyLabelTemplate(ctx context.Context, kind, source, name string, s *labelSize, userID string) (string, error) {
	if h.labelsLegacy(ctx) {
		return h.copyLabelTemplateLegacy(ctx, kind, source, name, s, userID)
	}
	return h.copyLabelDoc(ctx, kind, source, name, s, userID)
}

func (h *Handler) renameLabelTemplate(ctx context.Context, id, name, userID string) error {
	if h.labelsLegacy(ctx) {
		return h.renameLabelTemplateLegacy(ctx, id, name, userID)
	}
	return h.renameLabelDoc(ctx, id, name, userID)
}

func (h *Handler) saveLabelTemplate(ctx context.Context, id, name string, s labelSize, elements []labelElement, userID, version string) (string, error) {
	if h.labelsLegacy(ctx) {
		return h.saveLabelTemplateLegacy(ctx, id, name, s, elements, userID, version)
	}
	return h.saveLabelDoc(ctx, id, name, s, elements, userID, version)
}

func (h *Handler) setLabelDefault(ctx context.Context, id string, on bool) error {
	if h.labelsLegacy(ctx) {
		return h.setLabelDefaultLegacy(ctx, id, on)
	}
	return h.setLabelDocDefault(ctx, id, on)
}

func (h *Handler) clearLabelSizeDefault(ctx context.Context, id string) error {
	if h.labelsLegacy(ctx) {
		return h.clearLabelSizeDefaultLegacy(ctx, id)
	}
	return h.clearLabelDocSizeDefault(ctx, id)
}

func (h *Handler) deleteLabelTemplate(ctx context.Context, id string) error {
	if h.labelsLegacy(ctx) {
		return h.deleteLabelTemplateLegacy(ctx, id)
	}
	return h.deleteLabelDoc(ctx, id)
}
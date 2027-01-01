package web

// Export nach Word und Excel (0.82.428, Entwurf docs/superpowers/specs/2026-12-25-firmenkopf-fuss-design.md): kein eigener Weg,
// sondern ?datei=word|excel an jeder PDF-Adresse aus einer Vorlage – so gelten dieselben Rechte und dieselbe Sicht wie beim
// PDF. Maßgeblich bleibt das PDF; der Export ist eine Kopie und ändert nichts am Datensatz.

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/office"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	officeParam = "datei"
	officeWord  = "word"
	officeExcel = "excel"
)

// officeChoices: die Tasten im Menüband.
var officeChoices = []struct{ Kind, Label, Icon string }{
	{officeWord, "Word", "ti-file-type-docx"},
	{officeExcel, "Excel", "ti-file-type-xls"},
}

// officeKind: "" = PDF. ok = false: unbekannte Angabe, die Antwort ist schon geschrieben.
func (h *Handler) officeKind(w http.ResponseWriter, r *http.Request) (string, bool) {
	switch kind := r.URL.Query().Get(officeParam); kind {
	case "", officeWord, officeExcel:
		return kind, true
	}
	http.Error(w, tr(h.requestLang(r), "Dieses Dateiformat gibt es nicht."), http.StatusBadRequest)
	return "", false
}

func (h *Handler) officeFail(w http.ResponseWriter, r *http.Request, err error) {
	componentLog("formulare").Warn().Err(err).Msg("export nach word/excel")
	http.Error(w, tr(h.requestLang(r), "Die Datei konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
}

// writeOffice schickt den Ausdruck als Datei; base ist der Dateiname ohne Endung.
func (h *Handler) writeOffice(w http.ResponseWriter, r *http.Request, doc *office.Doc, kind, base string) bool {
	build, ext, ctype := office.Docx, ".docx", office.MimeDocx
	if kind == officeExcel {
		build, ext, ctype = office.Xlsx, ".xlsx", office.MimeXlsx
	}
	data, err := build(doc)
	if err != nil {
		h.officeFail(w, r, err)
		return false
	}
	name := strings.Map(func(c rune) rune {
		if c < 0x20 || strings.ContainsRune(`\/:*?"<>|`, c) {
			return ' '
		}
		return c
	}, base)
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ext}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
	return true
}

// officeDoc: wie renderPrint – mit dem gültigen Firmenkopf.
func (h *Handler) officeDoc(ctx context.Context, q document.Q, tpl protocol.Template, d protocol.Data, st protocol.Stamp, userID string) (*office.Doc, error) {
	if tpl.HeadMode != protocol.FrameOwn || tpl.FootMode != protocol.FrameOwn {
		lh, _, err := h.letterheadFor(ctx, q, tpl.Landscape)
		if err != nil {
			return nil, err
		}
		d = h.frameData(ctx, d, userID, tpl.Name)
		tpl = tpl.WithLetterhead(lh)
	}
	return protocol.Office(tpl, d, st), nil
}

// officeDocFrozen: ein festgeschriebener Ausdruck – mit dem Firmenkopf, der beim Festschreiben (at) freigegeben war. Vor der
// Einführung des Firmenkopfs festgeschriebene Ausdrucke behalten Kopf und Fuß ihrer Vorlage.
func (h *Handler) officeDocFrozen(ctx context.Context, tpl protocol.Template, d protocol.Data, st protocol.Stamp, userID string, at time.Time) (*office.Doc, error) {
	st.AsOf = at // {today} ist der Tag des Festschreibens
	var since time.Time
	// 472 = Migration des Firmenkopfs; ihr Zeitpunkt ist der, ab dem an diesem Server damit gedruckt wurde.
	err := h.db.QueryRow(ctx, `SELECT applied_at FROM schema_migrations WHERE version = 472`).Scan(&since)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if at.Before(since) || tpl.HeadMode == protocol.FrameOwn && tpl.FootMode == protocol.FrameOwn {
		return protocol.Office(tpl, d, st), nil
	}
	lh, err := h.letterheadAt(ctx, tpl.Landscape, at)
	if err != nil {
		return nil, err
	}
	if _, ok := d.Fields["created_line"]; !ok { // „Erstellt am“ ist der Tag des Festschreibens, nicht der des Exports
		company := h.branding().AppName
		if cp := h.company(ctx); cp.Name != "" {
			company = cp.Name
		}
		fields := map[string]string{}
		for k, v := range d.Fields {
			fields[k] = v
		}
		fields["created_line"], _ = maintFooterLines(&maintProtocol{Company: company}, at.In(time.Local))
		d.Fields = fields
	}
	d = h.frameData(ctx, d, userID, tpl.Name)
	return protocol.Office(tpl.WithLetterhead(lh), d, st), nil
}

// letterheadAt: der Firmenkopf, der zum Zeitpunkt at freigegeben war.
func (h *Handler) letterheadAt(ctx context.Context, landscape bool, at time.Time) (protocol.Letterhead, error) {
	kind := document.KindLetterheadPortrait
	if landscape {
		kind = document.KindLetterheadLandscape
	}
	var id string
	var rev int
	err := h.db.QueryRow(ctx, `SELECT d.id::text, v.rev FROM documents d JOIN document_revisions v ON v.document_id = d.id
		WHERE d.kind = $1 AND d.scope = 'company' AND d.is_default AND v.released_at <= $2
		ORDER BY v.released_at DESC, v.rev DESC LIMIT 1`, string(kind), at).Scan(&id, &rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return document.DefaultLetterhead(kind).Letterhead(), nil
	}
	if err != nil {
		return protocol.Letterhead{}, err
	}
	v, err := h.docStore().Revision(ctx, h.db, id, rev)
	if err != nil {
		return protocol.Letterhead{}, err
	}
	return v.Def.Letterhead(), nil
}

// protoOffice: ein Protokoll (Entwurf oder freigegeben) als Word oder Excel – aus der gespeicherten Vorlage und den
// gespeicherten Daten.
func (h *Handler) protoOffice(w http.ResponseWriter, r *http.Request, p *protocol.Protocol, kind string) {
	ctx := r.Context()
	st, err := h.protoStamp(ctx, p)
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	viewer := r
	if p.State != protocol.StateDraft { // wie das freigegebene PDF, für alle gleich
		viewer = nil
	}
	tpl, view, err := h.protoForView(ctx, viewer, p)
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	name := strings.TrimSuffix(protoFileName(p), ".pdf")
	var doc *office.Doc
	switch {
	case p.State == protocol.StateDraft:
		name = "Entwurf " + name
		doc, err = h.officeDoc(ctx, h.db, tpl, view, st, p.CreatedBy)
	case p.ReleasedAt != nil:
		doc, err = h.officeDocFrozen(ctx, tpl, view, st, p.CreatedBy, *p.ReleasedAt)
	default:
		err = errors.New("freigegebenes protokoll ohne freigabezeit")
	}
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	h.writeOffice(w, r, doc, kind, name)
}

// formInstOffice: ein abgegebenes Formular als Word oder Excel – aus dem Schnappschuss, den Antworten, Fotos und
// Unterschriften, die in der Instanz liegen.
func (h *Handler) formInstOffice(w http.ResponseWriter, r *http.Request, fi *formInst, kind string) {
	ctx := r.Context()
	answers, err := formInstAnswers(ctx, h.db, fi.ID)
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	atts, err := formInstAtts(ctx, h.db, fi.ID)
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	signs, err := formInstSigns(ctx, h.db, fi.ID)
	if err != nil || fi.SubmittedAt == nil {
		h.officeFail(w, r, errors.Join(err, errors.New("abgabe unvollständig")))
		return
	}
	tpl, data, st, cleanup, err := h.formInstPrint(ctx, h.db, fi, answers, atts, signs, *fi.SubmittedAt, fi.SubmittedName)
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	defer cleanup() // die Bilder sind nach dem Aufbau im Dokument
	doc, err := h.officeDocFrozen(ctx, tpl, data, st, "", *fi.SubmittedAt)
	if err != nil {
		h.officeFail(w, r, err)
		return
	}
	if fi.State == fiVoid {
		markVoid(doc, fi.VoidAt)
	}
	h.writeOffice(w, r, doc, kind, strings.TrimSuffix(formFileName(fi), ".pdf"))
}

// markVoid: ein storniertes Formular trägt den Vermerk deutlich in Kopf und Inhalt, auch in jeder weiteren Seitenart.
func markVoid(doc *office.Doc, at *time.Time) {
	note := "STORNIERT"
	if at != nil {
		note += " am " + at.In(time.Local).Format("02.01.2006")
	}
	mark := office.P(office.Para{Text: note, Bold: true, Size: 16, Align: "C"})
	doc.Header = append([]office.Block{mark}, doc.Header...)
	for i := range doc.Body {
		if f := doc.Body[i].Frame; f != nil {
			doc.Body[i].Frame = &office.Frame{Header: append([]office.Block{mark}, f.Header...), Footer: f.Footer}
		}
	}
	doc.Body = append([]office.Block{mark}, doc.Body...)
}

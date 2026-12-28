package web

// Firmenweite Kopf- und Fußzeile (0.82.422, Entwurf docs/superpowers/specs/2026-12-25-firmenkopf-fuss-design.md). Jeder Ausdruck aus
// einer Vorlage läuft über renderPrint: dort kommt der freigegebene Firmenkopf dazu (sofern das Dokument nicht „eigener“ oder „ohne“
// verlangt). Festgeschriebene PDF (freigegebene Protokolle, abgegebene Formulare) liegen fertig in der Datenbank und bleiben.

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// msgLetterheadOnce: den Firmenkopf gibt es je Ausrichtung genau einmal.
const msgLetterheadOnce = "Den Firmenkopf gibt es je Format nur einmal für die ganze Firma; er wird nicht angelegt, abgeleitet oder veröffentlicht."

// letterheadFor: der freigegebene Firmenkopf (Hoch- oder Querformat). Ohne freigegebenes Dokument der Ausgangsstand. Ein Lesefehler
// ist ein Fehler: ein Protokoll darf nicht mit dem falschen Kopf festgeschrieben werden.
func (h *Handler) letterheadFor(ctx context.Context, q document.Q, landscape bool) (protocol.Letterhead, *document.Document, error) {
	kind := document.KindLetterheadPortrait
	if landscape {
		kind = document.KindLetterheadLandscape
	}
	d, rev, err := h.docStore().Effective(ctx, q, kind)
	if errors.Is(err, document.ErrNoRelease) || errors.Is(err, document.ErrNotFound) {
		return document.DefaultLetterhead(kind).Letterhead(), nil, nil
	}
	if err != nil {
		return protocol.Letterhead{}, nil, err
	}
	return rev.Def.Letterhead(), d, nil
}

// frameData: die Daten samt allem, was Kopf und Fuß an Platzhaltern brauchen. Vorhandene Werte bleiben; die Karten werden kopiert,
// damit die gespeicherten Daten eines Protokolls unberührt bleiben.
func (h *Handler) frameData(ctx context.Context, d protocol.Data, userID, title string) protocol.Data {
	fields, images := maps.Clone(d.Fields), maps.Clone(d.Images)
	if fields == nil {
		fields = map[string]string{}
	}
	if images == nil {
		images = map[string]string{}
	}
	day := fields["date"]
	if day == "" {
		day = formDate(time.Now())
	}
	lh := protocol.Data{Fields: map[string]string{}}
	h.protoLetterhead(ctx, &lh, userID, day)
	for _, k := range []string{"company_line", "company_address", "created_line", "legal_line"} {
		if _, ok := fields[k]; !ok {
			fields[k] = lh.Fields[k]
		}
	}
	if images["logo"] == "" && lh.Images["logo"] != "" {
		images["logo"] = lh.Images["logo"]
	}
	if fields["head_title"] == "" {
		fields["head_title"] = firstNonEmpty(fields["form_title"], title)
	}
	d.Fields, d.Images = fields, images
	return d
}

// renderPrint zeichnet einen Ausdruck aus einer Vorlage mit dem gültigen Firmenkopf.
func (h *Handler) renderPrint(ctx context.Context, q document.Q, tpl protocol.Template, d protocol.Data, st protocol.Stamp,
	o protocol.RenderOptions, userID string) ([]byte, error) {
	if tpl.HeadMode != protocol.FrameOwn || tpl.FootMode != protocol.FrameOwn {
		lh, _, err := h.letterheadFor(ctx, q, tpl.Landscape)
		if err != nil {
			return nil, err
		}
		d = h.frameData(ctx, d, userID, tpl.Name)
		tpl = tpl.WithLetterhead(lh)
	}
	return protocol.RenderWith(tpl, d, st, o)
}

// shiftFrame: Kopf und Fuß des Schichtplans nach dem Dokument „Schichtplan“.
type shiftFrame struct {
	HeadMode, FootMode string
	Letterhead         protocol.Letterhead // Querformat
	Data               protocol.Data       // Platzhalter (Firma, Anschrift, Pflichtangaben, Logo)
	Number             string              // Nummer des Dokuments „Schichtplan“
}

// shiftFrame lädt den Firmenkopf im Querformat für den Schichtplan. Ohne Dokument (Rückfall) gilt der Firmenkopf wie bei
// Protokollen und Scheinen.
func (h *Handler) shiftFrame(ctx context.Context, def *document.Definition, landscape bool, userID string) (*shiftFrame, error) {
	lh, _, err := h.letterheadFor(ctx, h.db, landscape)
	if err != nil {
		return nil, err
	}
	f := &shiftFrame{Letterhead: lh, Data: h.frameData(ctx, protocol.Data{}, userID, "")}
	if def == nil {
		return f, nil
	}
	f.HeadMode, f.FootMode = def.HeadMode, def.FootMode
	if d, _, err := h.docStore().Effective(ctx, h.db, document.KindScheduleShift); err == nil {
		f.Number = d.Number
	}
	return f, nil
}

// setFrameModes übernimmt die Wahl „Firmenkopf / eigener / ohne“ aus dem Designer; die eigenen Kopf- und Fußobjekte bleiben
// in jedem Fall in der Vorlage gespeichert.
func setFrameModes(def *document.Definition, in formSaveIn) error {
	for _, m := range []struct {
		in  *string
		out *string
	}{{in.HeadMode, &def.HeadMode}, {in.FootMode, &def.FootMode}} {
		if m.in == nil {
			continue
		}
		if *m.in != protocol.FrameCompany && *m.in != protocol.FrameOwn && *m.in != protocol.FrameNone {
			return errors.New("Unbekannte Wahl für Kopf oder Fuß.")
		}
		*m.out = *m.in
	}
	return nil
}

// letterheadBoot: Angaben der Zeichenfläche zum Firmenkopf – die Wahl des Dokuments und der freigegebene Firmenkopf (nur zum
// Ansehen). Beim Firmenkopf selbst nur das Kennzeichen.
func (h *Handler) letterheadBoot(ctx context.Context, boot map[string]any, doc *document.Document, def document.Definition) {
	if document.IsLetterhead(document.Kind(doc.Kind)) {
		boot["isLetterhead"] = true
		return
	}
	var both [2]protocol.Letterhead // hoch, quer: die Fläche wechselt beim Umstellen des Formats
	for i, landscape := range []bool{false, true} {
		lh, _, err := h.letterheadFor(ctx, h.db, landscape)
		if err != nil {
			componentLog("formulare").Warn().Err(err).Msg("firmenkopf für den designer nicht lesbar")
			return
		}
		both[i] = lh
	}
	lock := func(part string, els []protocol.Element) []protocol.Element {
		out := make([]protocol.Element, 0, len(els))
		for i, e := range els {
			e = formToKern(e, part+strconv.Itoa(i+1))
			e.Locked = true
			out = append(out, e)
		}
		return out
	}
	boot["headMode"], boot["footMode"] = def.HeadMode, def.FootMode
	view := func(lh protocol.Letterhead) map[string]any {
		return map[string]any{"header": lock("lhh", lh.Header), "footer": lock("lhf", lh.Footer),
			"headerH": lh.HeaderH, "footerH": lh.FooterH, "margin": lh.Margin, "width": lh.Width}
	}
	boot["letterheads"] = map[string]any{"P": view(both[0]), "L": view(both[1])}
	boot["letterhead"] = view(both[map[bool]int{true: 1}[def.Format.Orientation == "L"]])
}

// loadListLetterheadOwn: Startseiten-Widget „Dokumente mit eigenem Kopf oder Fuß“ – Vorlagen, die bewusst vom Firmenkopf
// abweichen. Nur mit dem firmenweiten Recht forms.letterhead; genannt wird nur, was die Person sehen darf. Maßgeblich ist der
// freigegebene Stand, ohne Freigabe der Entwurf.
func loadListLetterheadOwn(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, permFormsLetterhead)
	if err != nil || r == nil || !h.formsAll(r, permFormsLetterhead) {
		return nil, err
	}
	rows, err := h.db.Query(ctx, `SELECT d.id::text, COALESCE(x.definition->>'head_mode', ''), COALESCE(x.definition->>'foot_mode', '')
		FROM documents d
		JOIN LATERAL (SELECT definition FROM document_revisions v WHERE v.document_id = d.id
			ORDER BY (v.id = d.current_revision_id) IS TRUE DESC, v.rev DESC LIMIT 1) x ON TRUE
		WHERE d.archived_at IS NULL AND d.scope <> $1
		  AND (x.definition->>'head_mode' IN ('own', 'none') OR x.definition->>'foot_mode' IN ('own', 'none'))
		ORDER BY d.doc_number LIMIT 200`, document.ScopePersonal)
	if err != nil {
		return nil, err
	}
	type hit struct{ id, head, foot string }
	var hits []hit
	for rows.Next() {
		var x hit
		if err := rows.Scan(&x.id, &x.head, &x.foot); err != nil {
			rows.Close()
			return nil, err
		}
		hits = append(hits, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lang := ctxLang(ctx)
	words := map[string]string{protocol.FrameOwn: "eigener", protocol.FrameNone: "ohne"}
	var out []listItem
	for _, x := range hits {
		d, err := h.docStore().Get(ctx, h.db, x.id)
		if err != nil {
			return nil, err
		}
		if !h.formsHas(r, permFormsView, d) {
			continue
		}
		var sub []string
		if w := words[x.head]; w != "" {
			sub = append(sub, tr(lang, "Kopf")+": "+tr(lang, w))
		}
		if w := words[x.foot]; w != "" {
			sub = append(sub, tr(lang, "Fuß")+": "+tr(lang, w))
		}
		out = append(out, listItem{Icon: "ti-layout-navbar", Title: d.Number + " " + d.Name, URL: "/documents/" + d.ID, Sub: joinSub(sub...)})
		if len(out) == 8 {
			break
		}
	}
	return out, nil
}

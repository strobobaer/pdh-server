package web

// Ausfüllformulare D9b: das PDF einer abgegebenen Instanz und die Ablage am Bezug.
// Das PDF entsteht aus dem Schnappschuss der Definition, den Antworten, den Fotos und den frisch gezeichneten
// Unterschriften; es liegt in der Instanz (pdf_data) und – wenn der Bezug eine Anlage, ein Lagerort oder ein Vorgang
// ist – als Kopie unter „Dokumente“ des Bezugs (attachments). Netzlaufwerk und Mail laufen nur über die D4-Regeln.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// formInstPDF zeichnet das PDF. answers sind schon auf sichtbare Felder beschränkt.
func (h *Handler) formInstPDF(ctx context.Context, q document.Q, fi *formInst, answers map[string]any, atts []fiAtt, signs []fiSign, at time.Time, byName string) ([]byte, error) {
	tpl, data, st, cleanup, err := h.formInstPrint(ctx, q, fi, answers, atts, signs, at, byName)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return h.renderPrint(ctx, q, tpl, data, st, protocol.RenderOptions{CreationDate: at}, "")
}

// formInstPrint stellt Vorlage, Daten und Stempel aus dem gespeicherten Stand zusammen (PDF, Word, Excel). cleanup
// entfernt die Bilddateien, die dafür angelegt wurden.
func (h *Handler) formInstPrint(ctx context.Context, q document.Q, fi *formInst, answers map[string]any, atts []fiAtt, signs []fiSign,
	at time.Time, byName string) (tpl protocol.Template, data protocol.Data, st protocol.Stamp, cleanup func(), err error) {
	tmp, err := os.MkdirTemp("", "pdh-form-")
	if err != nil {
		return
	}
	cleanup = func() { os.RemoveAll(tmp) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	paths := map[string]string{}
	for _, a := range atts {
		var img []byte
		var ct string
		if err = q.QueryRow(ctx, `SELECT data, content_type FROM form_attachments WHERE id = $1::uuid AND instance_id = $2::uuid`, a.ID, fi.ID).Scan(&img, &ct); err != nil {
			return
		}
		ext := ".jpg"
		if ct == "image/png" {
			ext = ".png"
		}
		p := filepath.Join(tmp, a.ID+ext)
		if err = os.WriteFile(p, img, 0o600); err != nil {
			return
		}
		paths[a.ID] = p
	}
	schema := document.SchemaOf(fi.Def)
	out := map[string]protocol.Answer{}
	for _, in := range schema.Inputs {
		v := answers[in.Key]
		var a protocol.Answer
		switch in.Type {
		case protocol.ElInText, protocol.ElInDate, protocol.ElInRef:
			a.Text = document.AnswerString(v)
			if in.Type == protocol.ElInDate && a.Text != "" {
				if d, err := time.Parse("2006-01-02", a.Text); err == nil {
					a.Text = d.Format("02.01.2006")
				}
			}
		case protocol.ElInNumber:
			if f, ok := v.(float64); ok {
				a.Number = &f
				a.Text = strings.ReplaceAll(fmt.Sprintf("%g", f), ".", ",")
				if in.Unit != "" {
					a.Text += " " + in.Unit
				}
			}
		case protocol.ElInChoice:
			switch x := v.(type) {
			case string:
				a.Chosen = []string{x}
			case []any:
				for _, e := range x {
					a.Chosen = append(a.Chosen, document.AnswerString(e))
				}
			case []string:
				a.Chosen = x
			}
		case protocol.ElInCheck:
			a.Checked = v == true
		case protocol.ElInPhoto:
			for _, at := range atts {
				if at.Kind == "photo" && at.Key == in.Key {
					a.Photos = append(a.Photos, paths[at.ID])
				}
			}
		case protocol.ElInSign:
			for _, s := range signs {
				if s.Key == in.Key {
					a.SignImage, a.SignedBy, a.SignedAt = paths[s.AttID], s.Name, s.At.In(time.Local).Format("02.01.2006 15:04")
					if s.DeviceAt != nil { // offline in der App unterschrieben: die Serverzeit gilt, die Gerätezeit steht dabei
						a.SignedAt += " (laut Gerät: " + s.DeviceAt.In(time.Local).Format("02.01.2006 15:04") + ")"
					}
				}
			}
		}
		out[in.Key] = a
	}
	tpl, err = fi.Def.ProtocolTemplate("doc-"+fi.DocNumber, protocol.Kind(document.KindFormFill), fi.DocName)
	if err != nil {
		return
	}
	ds, err := h.docStampFor(ctx, fi.DocID, fi.Rev)
	if err != nil {
		return
	}
	st = protocol.Stamp{Number: fi.DocNumber, Version: fi.Rev, Doc: ds}
	if ds != nil {
		st.ReleasedBy, st.ReleasedAt = ds.ReleasedBy, ds.ReleasedAt
	}
	data = protocol.Data{Answers: out, Fields: map[string]string{
		"title": fi.DocName, "subject": fi.DocName, "date": at.In(time.Local).Format("02.01.2006"), "ref": fi.RefLabel, "person": byName,
	}, Tables: map[string]protocol.Table{}}
	return
}

// formInstFile legt die Kopie des PDFs unter „Dokumente“ des Bezugs ab (in der Transaktion). Gibt die Datei zurück,
// die bei einem Fehler wieder entfernt werden muss ("" = keine Ablage, Bezug ohne Dokumente-Reiter).
// mayFile = die Person darf am Bezug Dateien ablegen; sonst wird nichts abgelegt (skipped = true, die Abgabe gilt trotzdem).
func (h *Handler) formInstFile(ctx context.Context, q document.Q, fi *formInst, pdf []byte, userID string, at time.Time, mayFile bool) (attID, abs string, skipped bool, err error) {
	rt := formRefObjectType(formRef{Kind: fi.RefKind, Art: fi.RefArt})
	if rt == "" || rt == gaugeRef || fi.RefID == "" {
		return "", "", false, nil
	}
	if !mayFile {
		return "", "", true, nil
	}
	name := "Formular " + fi.DocNumber + " " + safeFileName(fi.DocName) + " " + at.In(time.Local).Format("2006-01-02") + ".pdf"
	rel := filepath.Join(rt, fi.RefID, "formular-"+strings.ToLower(fi.DocNumber)+"-"+at.In(time.Local).Format("2006-01-02")+"-"+randomHex(4)+".pdf")
	abs = filepath.Join("uploads", rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", "", false, err
	}
	if err := os.WriteFile(abs, pdf, 0o644); err != nil {
		return "", "", false, err
	}
	err = q.QueryRow(ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, created_by)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, $3, $4, 'application/pdf', $5, $6, NULLIF($7,'')::uuid) RETURNING id::text`,
		rt, fi.RefID, name, filepath.ToSlash(rel), len(pdf), "Ausgefülltes Formular "+fi.DocNumber, userID).Scan(&attID)
	if err == nil {
		err = attachments.CheckTarget(ctx, q, rt, fi.RefID) // Aufgabe inzwischen gelöscht: die Abgabe rollt zurück
	}
	if err != nil {
		_ = os.Remove(abs)
		return "", "", false, err
	}
	return attID, abs, false, nil
}

func removeFileQuiet(p string) {
	if p != "" {
		_ = os.Remove(p)
	}
}

package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"

	"pdh/internal/core/imaging"
)

// Vermerk „Kopie“ (Anwender 14.12.2026): Von Protokoll und Storno-Nachtrag ist nur der erste
// Ausdruck das Original, jeder spätere trägt den Vermerk auf jeder Seite. Unterschriebene Scans
// (Original ist das Papier) und das Protokoll einer Inventur von vor der Festschreibung (es gibt
// keines) kommen immer als Kopie, ebenso alles vom nur lesenden Spiegel. Gekennzeichnet wird erst
// bei der Ausgabe; die gespeicherte Datei und ihre Prüfsumme bleiben unverändert.

const (
	stCopyMark = "Kopie"
	// stocktakePrinted: Ereignis im Verlauf – das Original wurde ausgegeben (details.doc = Dokumentart).
	stocktakePrinted = "printed"
)

// stocktakeCopyMaxEdge: lange Seite eines Bild-Scans in Pixeln (A4 mit rund 300 dpi).
const stocktakeCopyMaxEdge = 3500

// takeStocktakeOriginal: ist das Original dieses Dokuments noch da? Dann merkt die zurückgegebene
// Transaktion vor, wer es zieht (tx == nil: es ist schon vergeben). Der Aufrufer schreibt sie erst
// fest, wenn die Datei ohne Fehler hinausging, sonst nimmt er sie zurück. Bis dahin hält die Sperre
// gleichzeitige Aufrufe auf: genau einer bekommt das Original.
func (h *Handler) takeStocktakeOriginal(ctx context.Context, sessionID, docKind, userID string) (pgx.Tx, error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	original, err := false, error(nil)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('stocktake_print:' || lower($1) || ':' || $2))`, sessionID, docKind); err == nil {
		var tag pgconn.CommandTag
		tag, err = tx.Exec(ctx, `INSERT INTO inventory_session_events (session_id, kind, user_id, created_at, details)
			SELECT $1::uuid, $3, $4::uuid, clock_timestamp(), jsonb_build_object('doc', $2::text)
			 WHERE NOT EXISTS (SELECT 1 FROM inventory_session_events
			                    WHERE session_id = $1::uuid AND kind = $3 AND details ->> 'doc' = $2::text)`,
			sessionID, docKind, stocktakePrinted, userID)
		original = err == nil && tag.RowsAffected() > 0
	}
	if err != nil || !original {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, err
	}
	return tx, nil
}

// stDelivers: eine Anfrage, bei der die Person das Dokument auch zu sehen bekommt (kein HEAD, kein
// Vorabladen des Browsers).
func stDelivers(r *http.Request) bool {
	purpose := r.Header.Get("Sec-Purpose") + r.Header.Get("Purpose") + r.Header.Get("X-Moz")
	return r.Method == http.MethodGet && r.Header.Get("Range") == "" && !strings.Contains(purpose, "prefetch")
}

// stampStocktakeCopy liefert die Datei (PDF, JPG oder PNG) als PDF mit dem Vermerk „Kopie“ auf jeder
// Seite. Geht das nicht, kommt ein Fehler – nie die unveränderte Datei.
func stampStocktakeCopy(ctx context.Context, data []byte, mimetype string, at time.Time) ([]byte, error) {
	switch mimetype {
	case "application/pdf":
		return stampPDF(ctx, data, stCopyMark)
	case "image/jpeg", "image/png":
		page, err := stImagePDF(data, at)
		if err != nil {
			return nil, err
		}
		return stampPDF(ctx, page, stCopyMark)
	}
	return nil, fmt.Errorf("dateiart %q lässt sich nicht kennzeichnen", mimetype)
}

// printDraftMark: Aufdruck auf Protokollen, die gedruckt oder gespeichert werden, bevor sie abgelegt sind.
const printDraftMark = "Entwurf"

// stampPDF legt den Vermerk auf jeder Seite über den Inhalt (ein Scan ist ein seitenfüllendes Bild – darunter
// wäre er unsichtbar).
func stampPDF(ctx context.Context, data []byte, mark string) (out []byte, err error) {
	defer func() {
		if p := recover(); p != nil { // beschädigte Dateien
			out, err = nil, fmt.Errorf("pdf nicht lesbar: %v", p)
		}
	}()
	// ohne Einstellungsordner: pdfcpu liest und schreibt nichts auf dem Server
	conf, err := api.LoadConfiguration(api.ConfigurationOptions{Mode: api.ConfigurationModeStateless})
	if err != nil {
		return nil, err
	}
	doc, err := api.ReadValidateAndOptimize(ctx, bytes.NewReader(data), conf, nil)
	if err != nil {
		return nil, err
	}
	if doc.Encrypt != nil || doc.E != nil {
		return nil, errors.New("pdf ist verschlüsselt")
	}
	wm, err := api.TextWatermark(ctx, mark,
		"font:Helvetica-Bold, scale:0.8 rel, rot:35, opacity:0.25, fillcolor:#781e1e", true, false, types.POINTS, conf)
	if err != nil {
		return nil, err
	}
	pages, err := api.PagesForSelection(doc.PageCount, nil, true)
	if err != nil {
		return nil, err
	}
	if len(pages) == 0 {
		return nil, errors.New("pdf ohne Seiten")
	}
	if err := pdfcpu.AddWatermarks(ctx, doc, pages, wm); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := api.Write(ctx, doc, &buf, conf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// stImagePDF setzt das Bild (aufrecht nach seinen EXIF-Daten) auf eine A4-Seite.
func stImagePDF(data []byte, at time.Time) ([]byte, error) {
	jpg, size, err := imaging.Upright(data, stocktakeCopyMaxEdge)
	if err != nil {
		return nil, err
	}
	orientation := "P"
	if size.X > size.Y {
		orientation = "L"
	}
	p := newSTPDF(orientation, at, 0)
	p.AddPage()
	pageW, pageH := p.GetPageSize()
	const edge = 8.0
	scale := min((pageW-2*edge)/float64(size.X), (pageH-2*edge)/float64(size.Y))
	w, h := float64(size.X)*scale, float64(size.Y)*scale
	opt := fpdf.ImageOptions{ImageType: "JPG"}
	p.RegisterImageOptionsReader("scan", opt, bytes.NewReader(jpg))
	p.ImageOptions("scan", (pageW-w)/2, (pageH-h)/2, w, h, false, opt, 0, "")
	return p.bytes()
}

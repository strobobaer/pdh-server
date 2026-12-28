package web

// Import im Design-Arbeitsplatz (Entwurf 2026-12-22, 0c und 5c; 0.82.479): Folien, Bausteine und Formatvorlagen als
// „PDH-Designpaket“ (internal/modules/designpack) und weitere Schriften als TrueType (internal/core/ttf). Hochgeladenes ist
// nicht vertrauenswürdig: Beide Pakete prüfen den Inhalt, gespeichert und ausgeliefert wird nur das geprüfte Ergebnis.
// Eine Folie entsteht immer ausgeschaltet. Schriften, Bausteine und Formatvorlagen gelten für alle (design.admin überall).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/internal/core/ttf"
	"pdh/internal/modules/designpack"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

const (
	designImportPage   = "design-import"
	designImportNote   = "Aus einem Designpaket übernommen"
	designFontsMax     = 30
	designLibraryMax   = 200 // je Art
	designFontFormSize = 2*ttf.MaxBytes + 64<<10
)

var errDesignImportFull = errors.New("Die Bibliothek ist voll. Bitte erst Einträge löschen, die niemand mehr braucht.")

// designFontRow: eine importierte Schrift in der Liste.
type designFontRow struct {
	ID, Key, Name, Copyright, License, LicenseURL string
	Bold, Active, Accepted                        bool
	KB                                            int
	Missing                                       []string // Sprachen, deren Buchstaben fehlen
}

// designLibRow: ein Baustein oder eine Formatvorlage.
type designLibRow struct{ ID, Name, Info string }

type designImportData struct {
	BaseData
	CanSlide, CanLib bool
	Err, Done        string
	Fonts            []designFontRow
	Blocks, Styles   []designLibRow
}

// designImportRights: Folien übernehmen: gestalten überall und Folien überall; Bibliothek: Design-Administrator überall.
func (h *Handler) designImportRights(r *http.Request) (slide, lib bool) {
	return h.designAll(r, permDesignEdit) && h.hasPermEverywhere(r, permTerminalSlides), h.designAll(r, permDesignAdmin)
}

// DesignImportPage: GET /design/import.
func (h *Handler) DesignImportPage(w http.ResponseWriter, r *http.Request) {
	h.designImportShow(w, r, http.StatusOK, "")
}

var designImportDone = map[string]string{
	"schrift":    "Die Schrift ist geprüft und gespeichert. Lies die Lizenz und schalte sie dann frei.",
	"frei":       "Die Schrift steht jetzt in der Schriftauswahl.",
	"aus":        "Die Schrift wird nicht mehr angeboten. Vorlagen, die sie schon nutzen, behalten sie.",
	"weg":        "Der Eintrag ist gelöscht.",
	"bibliothek": "Der Inhalt steht jetzt in der gemeinsamen Bibliothek des Designers.",
}

func (h *Handler) designImportShow(w http.ResponseWriter, r *http.Request, status int, msg string) {
	lang := h.requestLang(r)
	slide, lib := h.designImportRights(r)
	if !slide && !lib {
		http.Error(w, tr(lang, "Dir fehlt das Recht zum Importieren: „Design: gestalten und speichern“ und „Folien des Infobildschirms gestalten“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	d := designImportData{BaseData: h.baseData(r, designImportPage, "Design: Import", "Design"), CanSlide: slide, CanLib: lib, Err: msg}
	if t, ok := designImportDone[r.URL.Query().Get("n")]; ok && msg == "" {
		d.Done = tr(lang, t)
	}
	var err error
	if d.Fonts, err = h.designFontRows(r.Context(), lang); err == nil {
		if d.Blocks, err = h.designLibraryRows(r.Context(), "block", lang); err == nil {
			d.Styles, err = h.designLibraryRows(r.Context(), "style", lang)
		}
	}
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	h.attachDesignImportFrame(&d.BaseData)
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "design_import", d)
}

func (h *Handler) attachDesignImportFrame(b *BaseData) {
	if b == nil || !b.NewFrame {
		return
	}
	l := func(s string) string { return tr(b.Lang, s) }
	acts := pageActs{Std: defaultStd(b, tplEinst)}
	why := l("Hier wird mit den Knöpfen der Karten gespeichert.")
	acts.Std.Item[stdNew], acts.Std.Item[stdSave], acts.Std.Item[stdCancel] = stdItem{Why: why}, stdItem{Why: why}, stdItem{Why: why}
	acts.Band = []ribbonGroup{{Label: l("Design"), Items: []ribbonItem{{Key: "design-back", Label: l("Arbeitsplatz"), Icon: "ti-palette", Href: "/design"}}}}
	attachAreaFrame(b, &areaFrame{Key: designImportPage, Acts: acts})
}

// fontLanguages: Buchstabenproben der Sprachen des PDH.
var fontLanguages = []struct{ Name, Chars string }{
	{"Türkisch", "ğĞıİşŞçÇ"}, {"Rumänisch", "ăĂâÂîÎșȘțȚ"}, {"Mazedonisch", "абвгдѓежзѕијклљмнњопрстќуфхцчџшАБЃЅЈЉЊЌЏШ"},
}

// designFontMissing: Sprachen, die sich mit der Schrift nicht vollständig drucken lassen. Zählt auch der Fettschnitt: Er hat
// manchmal weniger Zeichen als der normale.
func designFontMissing(regular, bold []byte) []string {
	out := []string{}
	for _, l := range fontLanguages {
		if !ttf.Covers(regular, l.Chars) || (len(bold) > 0 && !ttf.Covers(bold, l.Chars)) {
			out = append(out, l.Name)
		}
	}
	return out
}

// designFontLabel: Anzeigename. Einen vorbehaltenen Namen trägt die umgebaute Schrift nicht selbst, sie nennt nur ihre Herkunft.
func designFontLabel(lang, name string, reserved bool) string {
	if !reserved {
		return name
	}
	return strings.ReplaceAll(tr(lang, "Eigene Schrift auf Basis von {name}"), "{name}", name)
}

func (h *Handler) designFontRows(ctx context.Context, lang string) ([]designFontRow, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, key, name, copyright, license, license_url, bold IS NOT NULL, active, accepted_at IS NOT NULL,
		(length(regular) + COALESCE(length(bold), 0) + 1023) / 1024, reserved, missing FROM design_fonts ORDER BY lower(name), created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []designFontRow
	for rows.Next() {
		var f designFontRow
		var reserved bool
		var missing []string
		if err := rows.Scan(&f.ID, &f.Key, &f.Name, &f.Copyright, &f.License, &f.LicenseURL, &f.Bold, &f.Active, &f.Accepted, &f.KB, &reserved, &missing); err != nil {
			return nil, err
		}
		f.Name = designFontLabel(lang, f.Name, reserved)
		for _, l := range missing {
			f.Missing = append(f.Missing, tr(lang, l))
		}
		if !strings.HasPrefix(f.LicenseURL, "https://") && !strings.HasPrefix(f.LicenseURL, "http://") {
			f.LicenseURL = ""
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (h *Handler) designLibraryRows(ctx context.Context, kind, lang string) ([]designLibRow, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, name, CASE WHEN kind = 'block' THEN jsonb_array_length(payload->'elements') ELSE 0 END
		FROM design_library WHERE kind = $1 ORDER BY lower(name)`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []designLibRow
	for rows.Next() {
		var l designLibRow
		var n int
		if err := rows.Scan(&l.ID, &l.Name, &n); err != nil {
			return nil, err
		}
		if kind == "block" {
			l.Info = strings.ReplaceAll(tr(lang, "{n} Objekte"), "{n}", fmt.Sprint(n))
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// designImportForm prüft Vertretung und Größe und liest das Formular. Danach räumt der Aufrufer die Hilfsdateien weg.
func (h *Handler) designImportForm(w http.ResponseWriter, r *http.Request, limit int64) bool {
	lang := h.requestLang(r)
	if h.protoStandIn(r) {
		http.Error(w, tr(lang, msgProtoStandIn), http.StatusForbidden)
		return false
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(3 * time.Minute)) // große Datei über langsame Leitung
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		h.designImportShow(w, r, http.StatusRequestEntityTooLarge, tr(lang, "Die Datei fehlt oder ist zu groß."))
		return false
	}
	return true
}

func formFileBytes(r *http.Request, field string, limit int64) ([]byte, error) {
	f, _, err := r.FormFile(field)
	if errors.Is(err, http.ErrMissingFile) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

// DesignImportPack: POST /design/import/pack (multipart „file“; slide, block, styles = was übernommen wird).
func (h *Handler) DesignImportPack(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	canSlide, canLib := h.designImportRights(r)
	if !canSlide && !canLib {
		h.designImportShow(w, r, http.StatusForbidden, "")
		return
	}
	if !h.designImportForm(w, r, designpack.MaxBytes+64<<10) {
		return
	}
	defer r.MultipartForm.RemoveAll() //nolint:errcheck // Hilfsdateien
	fail := func(msg string) { h.designImportShow(w, r, http.StatusUnprocessableEntity, msg) }
	raw, err := formFileBytes(r, "file", designpack.MaxBytes)
	if err != nil {
		fail(tr(lang, "Die Datei lässt sich nicht lesen."))
		return
	}
	p, err := designpack.Read(raw)
	if err != nil {
		fail(h.errText(r, err))
		return
	}
	wantSlide, wantBlock, wantStyles := r.FormValue("slide") != "", r.FormValue("block") != "", r.FormValue("styles") != ""
	if (wantBlock || wantStyles) && !canLib || wantSlide && !canSlide {
		http.Error(w, tr(lang, "Dir fehlt das Recht dafür."), http.StatusForbidden)
		return
	}
	def := p.Definition()
	wantSlide = wantSlide && def != nil
	var blocks []designpack.Block
	if wantBlock {
		blocks = p.Blocks
		if len(blocks) == 0 && def != nil {
			if b := designpack.BlockFromSlide(p.Name, *def); len(b.Elements) > 0 {
				blocks = []designpack.Block{b}
			}
		}
	}
	var styles []designpack.Style
	if wantStyles {
		styles = p.Styles
	}
	if !wantSlide && len(blocks) == 0 && len(styles) == 0 {
		fail(tr(lang, "Es ist nichts zum Übernehmen ausgewählt, oder die Datei enthält es nicht."))
		return
	}
	used := append(designpack.BlockFonts(blocks), designpack.StyleFonts(styles)...) // nur, was wirklich übernommen wird
	if wantSlide {
		used = append(used, def.Fonts()...)
	}
	slices.Sort(used)
	used = slices.Compact(used)
	if msg := h.designFontProblem(r, nil, used); msg != "" {
		fail(msg)
		return
	}
	if wantSlide {
		msg, err := h.designSlideCheckData(r, document.Definition{}, *def)
		if err != nil {
			msg = h.errText(r, err)
		}
		if msg != "" {
			fail(msg)
			return
		}
	}
	docID, err := h.designImportStore(r, p, wantSlide, blocks, styles, used)
	if err != nil {
		componentLog("design").Error().Err(err).Msg("designpaket übernehmen")
		fail(h.errText(r, err))
		return
	}
	if docID != "" {
		h.notifySlideTerminals()
		http.Redirect(w, r, designSlideRedirectURL(docID, "import"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/design/import?n=bibliothek", http.StatusSeeOther)
}

// designImportStore legt alles in einem Schritt an: entweder ist die ganze Auswahl übernommen oder nichts.
func (h *Handler) designImportStore(r *http.Request, p *designpack.Pack, slide bool, blocks []designpack.Block, styles []designpack.Style, fonts []string) (string, error) {
	ctx, uid := r.Context(), formsUserID(r)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	if err := document.LockFonts(ctx, tx, fonts); err != nil {
		return "", err
	}
	docID := ""
	if slide {
		s := terminalSlide{Kind: slideKindDokument, Title: p.Name, DurationSeconds: slideDefaultSeconds, Active: false}
		if err := h.saveTerminalSlideTx(ctx, tx, &s); err != nil {
			return "", err
		}
		docID = s.DocumentID
		def := *p.Definition()
		m, err := h.designSaveImages(ctx, tx, docID, p.Images, def.AssetIDs(), uid)
		if err != nil {
			return "", err
		}
		def.RemapAssets(m)
		if _, err := h.docStore().PublishSlide(ctx, tx, docID, "", def, designImportNote); err != nil {
			return "", err
		}
	}
	for _, b := range blocks {
		if err := designLibraryAdd(ctx, tx, "block", b.Name, b.WithImages(p.Images), uid); err != nil {
			return "", err
		}
	}
	for _, s := range styles {
		if err := designLibraryAdd(ctx, tx, "style", s.Name, s, uid); err != nil {
			return "", err
		}
	}
	return docID, tx.Commit(ctx)
}

// designSaveImages legt die benutzten Bilder am Dokument an und liefert alte → neue Kennung.
func (h *Handler) designSaveImages(ctx context.Context, q document.Q, docID string, list []designpack.Image, used []string, uid string) (map[string]string, error) {
	m := map[string]string{}
	for _, im := range list {
		if !slices.Contains(used, im.ID) {
			continue
		}
		a, err := h.docStore().SaveAsset(ctx, q, docID, im.Name, im.Data, uid)
		if err != nil {
			return nil, err
		}
		m[im.ID] = a.ID
	}
	return m, nil
}

// designLibraryAdd: neuer Eintrag; ist der Name vergeben, bekommt er eine Nummer (nie wird etwas überschrieben).
func designLibraryAdd(ctx context.Context, tx pgx.Tx, kind, name string, payload any, uid string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('design_library'))`); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT name FROM design_library WHERE kind = $1`, kind)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(names) >= designLibraryMax {
		return errDesignImportFull
	}
	free := name
	for i := 2; slices.Contains(names, free); i++ {
		free = fmt.Sprintf("%s (%d)", name, i)
	}
	_, err = tx.Exec(ctx, `INSERT INTO design_library (kind, name, payload, created_by) VALUES ($1, $2, $3::jsonb, NULLIF($4, '')::uuid)`, kind, free, string(raw), uid)
	return err
}

// DesignImportFont: POST /design/import/font (multipart „regular“, wahlweise „bold“). Die Schrift bleibt gesperrt, bis
// jemand ihre Lizenz gelesen und sie freigeschaltet hat.
func (h *Handler) DesignImportFont(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.designAll(r, permDesignAdmin) {
		http.Error(w, tr(lang, "Dir fehlt das Recht dafür."), http.StatusForbidden)
		return
	}
	if !h.designImportForm(w, r, designFontFormSize) {
		return
	}
	defer r.MultipartForm.RemoveAll() //nolint:errcheck // Hilfsdateien
	fail := func(msg string) { h.designImportShow(w, r, http.StatusUnprocessableEntity, msg) }
	var files [2]*ttf.Font
	for i, field := range []string{"regular", "bold"} {
		raw, err := formFileBytes(r, field, ttf.MaxBytes)
		if err != nil {
			fail(tr(lang, "Die Datei lässt sich nicht lesen."))
			return
		}
		if len(raw) == 0 && i == 1 {
			continue
		}
		if files[i], err = ttf.Rebuild(raw); err != nil {
			fail(h.errText(r, err))
			return
		}
	}
	reg := files[0]
	var bold []byte
	if b := files[1]; b != nil {
		if b.Family != reg.Family {
			fail(tr(lang, "Die beiden Dateien gehören nicht zur selben Schrift."))
			return
		}
		bold = b.Data
	}
	if err := protocol.ProbeFont(reg.Data, bold); err != nil {
		fail(tr(lang, "Die Schrift lässt sich in Ausdrucken nicht verwenden."))
		return
	}
	name := reg.Family
	if st := reg.Style; st != "" && !strings.EqualFold(st, "regular") && !strings.EqualFold(st, "standard") {
		name += " " + st
	}
	reserved := reg.Reserved || (files[1] != nil && files[1].Reserved)
	if err := h.designFontStore(r.Context(), reg, bold, name, reserved, formsUserID(r)); err != nil {
		fail(h.errText(r, err))
		return
	}
	http.Redirect(w, r, "/design/import?n=schrift", http.StatusSeeOther)
}

var errDesignFontExists = errors.New("Diese Schrift gibt es schon.")

// designFontStore zählt und speichert in einem Schritt; zwei gleichzeitige Importe kommen nicht über die Höchstzahl.
func (h *Handler) designFontStore(ctx context.Context, reg *ttf.Font, bold []byte, name string, reserved bool, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('design_fonts'))`); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM design_fonts`).Scan(&n); err != nil {
		return err
	}
	if n >= designFontsMax {
		return errDesignImportFull
	}
	tag, err := tx.Exec(ctx, `INSERT INTO design_fonts (key, name, copyright, license, license_url, regular, bold, reserved, missing, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid) ON CONFLICT (key) DO NOTHING`,
		designFontKey(reg.Data, bold), name, reg.Copyright, reg.License, reg.LicenseURL, reg.Data, bold, reserved, designFontMissing(reg.Data, bold), uid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errDesignFontExists
	}
	return tx.Commit(ctx)
}

// designFontKey: Schlüssel aus dem Inhalt. Dieselben Dateien ergeben in jedem PDH denselben Schlüssel.
func designFontKey(regular, bold []byte) string {
	s := sha256.New()
	s.Write(regular)
	s.Write(bold)
	return "f" + hex.EncodeToString(s.Sum(nil))[:12]
}

// DesignImportFontActive: POST /design/import/fonts/{id}/active (on=1: Lizenz bestätigt und angeboten; sonst nicht mehr anbieten).
func (h *Handler) DesignImportFontActive(w http.ResponseWriter, r *http.Request) {
	h.designImportChange(w, r, func(ctx context.Context, id string) (string, error) {
		if r.PostFormValue("on") == "1" {
			_, err := h.db.Exec(ctx, `UPDATE design_fonts SET active = true, accepted_by = COALESCE(accepted_by, NULLIF($2, '')::uuid),
				accepted_at = COALESCE(accepted_at, now()) WHERE id = $1::uuid`, id, formsUserID(r))
			return "frei", err
		}
		_, err := h.db.Exec(ctx, `UPDATE design_fonts SET active = false WHERE id = $1::uuid`, id)
		return "aus", err
	})
}

var errDesignFontUsed = errors.New("Diese Schrift wird in Vorlagen benutzt und bleibt deshalb erhalten. Du kannst sie ausschalten.")

// DesignImportFontDelete: POST /design/import/fonts/{id}/delete – nur, solange keine Revision und keine Bibliothek sie nutzt.
func (h *Handler) DesignImportFontDelete(w http.ResponseWriter, r *http.Request) {
	h.designImportChange(w, r, func(ctx context.Context, id string) (string, error) {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return "", err
		}
		defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
		// Erst sperren, dann nachsehen: Wer gerade mit dieser Schrift speichert (document.LockFonts), ist danach fertig und
		// zählt mit; wer später kommt, wartet und findet sie nicht mehr.
		var key string
		if err := tx.QueryRow(ctx, `SELECT key FROM design_fonts WHERE id = $1::uuid FOR UPDATE`, id).Scan(&key); errors.Is(err, pgx.ErrNoRows) {
			return "weg", nil
		} else if err != nil {
			return "", err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM design_fonts f WHERE id = $1::uuid
			AND NOT EXISTS (SELECT 1 FROM document_revisions WHERE definition::text LIKE '%"' || f.key || '"%' OR overlay::text LIKE '%"' || f.key || '"%')
			AND NOT EXISTS (SELECT 1 FROM design_library WHERE payload::text LIKE '%"' || f.key || '"%')`, id)
		if err != nil {
			return "", err
		}
		if tag.RowsAffected() == 0 {
			return "", errDesignFontUsed
		}
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		designFontCache.Delete(key)
		return "weg", nil
	})
}

// DesignImportLibraryDelete: POST /design/import/library/{id}/delete. Folien, in die der Baustein eingesetzt wurde, behalten ihre Objekte.
func (h *Handler) DesignImportLibraryDelete(w http.ResponseWriter, r *http.Request) {
	h.designImportChange(w, r, func(ctx context.Context, id string) (string, error) {
		_, err := h.db.Exec(ctx, `DELETE FROM design_library WHERE id = $1::uuid`, id)
		return "weg", err
	})
}

func (h *Handler) designImportChange(w http.ResponseWriter, r *http.Request, f func(ctx context.Context, id string) (string, error)) {
	lang := h.requestLang(r)
	id := chi.URLParam(r, "id")
	switch {
	case !h.designAll(r, permDesignAdmin):
		http.Error(w, tr(lang, "Dir fehlt das Recht dafür."), http.StatusForbidden)
		return
	case h.protoStandIn(r):
		http.Error(w, tr(lang, msgProtoStandIn), http.StatusForbidden)
		return
	case !isUUIDString(id):
		http.NotFound(w, r)
		return
	}
	n, err := f(r.Context(), id)
	if err != nil {
		h.designImportShow(w, r, http.StatusUnprocessableEntity, h.errText(r, err))
		return
	}
	http.Redirect(w, r, "/design/import?n="+n, http.StatusSeeOther)
}

var exportNameRe = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// DesignSlideExport: GET /design/d/{id}/export – die freigegebene Folie als Designpaket (samt Bildern und Formatvorlagen).
// Mit ?check=1 kommt nur die Zahl der Objekte, die im Designpaket fehlen werden.
func (h *Handler) DesignSlideExport(w http.ResponseWriter, r *http.Request) {
	doc, ok := h.designSlideDoc(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	lang := h.requestLang(r)
	slide, err := h.slideByDocument(ctx, doc.ID)
	if err != nil || slide.Kind != slideKindDokument {
		http.Error(w, tr(lang, "Nur eine eigene Folie lässt sich herunterladen."), http.StatusUnprocessableEntity)
		return
	}
	def, _, err := h.docStore().ReadDefinition(ctx, h.db, doc.ID)
	if err != nil {
		http.Error(w, tr(lang, "Die Folie lässt sich nicht lesen."), http.StatusInternalServerError)
		return
	}
	// Nur was die Person hier selbst sieht, verlässt das PDH: Verdecktes und Daten fremder Anlagen oder Projekte bleiben da.
	dropped, err := def.ForExport(func(o document.DataObject) (bool, error) {
		msg, err := h.slideDataProblem(r, o, nil)
		return msg == "", err
	})
	if err != nil {
		componentLog("design").Error().Err(err).Msg("designpaket: sicht auf die daten prüfen")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return
	}
	if r.URL.Query().Get("check") != "" { // Zeichenfläche: vor dem Herunterladen sagen, was fehlen wird
		slideJSON(w, http.StatusOK, map[string]any{"dropped": dropped})
		return
	}
	var images []designpack.Image
	size := 0
	for i, id := range def.AssetIDs() {
		a, err := h.docStore().GetAsset(ctx, h.db, id)
		if err != nil || a.DocumentID != doc.ID {
			http.Error(w, tr(lang, "Ein Bild der Folie fehlt."), http.StatusUnprocessableEntity)
			return
		}
		if size += len(a.Data); i >= designpack.MaxImages || size > designpack.MaxImageBytes {
			http.Error(w, tr(lang, "Die Folie hat zu viele oder zu große Bilder für ein Designpaket. Erlaubt sind 20 Bilder mit zusammen 12 MB."), http.StatusUnprocessableEntity)
			return
		}
		images = append(images, designpack.NewImage(a.ID, a.Name, a.Data))
	}
	raw, err := designpack.Build(slide.Title, &def, nil, designpack.StylesFromSlide(def), images)
	if err != nil {
		http.Error(w, h.errText(r, err), http.StatusUnprocessableEntity)
		return
	}
	name := strings.Trim(exportNameRe.ReplaceAllString(slide.Title, "-"), "-.")
	if name == "" {
		name = "folie"
	}
	hd := w.Header()
	hd.Set("Content-Type", "application/json; charset=utf-8")
	hd.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".pdhdesign.json"}))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

// DesignSlideBlock: POST /design/d/{id}/block (id = Eintrag der Bibliothek) – legt die Bilder des Bausteins an der Folie an und
// liefert seine Objekte. Gespeichert ist die Folie damit noch nicht.
func (h *Handler) DesignSlideBlock(w http.ResponseWriter, r *http.Request) {
	doc, ok := h.designSlideDoc(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	if h.protoStandIn(r) {
		slideJSON(w, http.StatusForbidden, map[string]any{"error": tr(lang, msgProtoStandIn)})
		return
	}
	id := r.PostFormValue("id")
	gone := func() {
		slideJSON(w, http.StatusNotFound, map[string]any{"error": tr(lang, "Diesen Baustein gibt es nicht mehr.")})
	}
	if !isUUIDString(id) {
		gone()
		return
	}
	ctx := r.Context()
	var raw []byte
	err := h.db.QueryRow(ctx, `SELECT payload FROM design_library WHERE id = $1::uuid AND kind = 'block'`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		gone()
		return
	}
	var b *designpack.Block
	if err == nil {
		b, err = designpack.ReadBlock(raw)
	}
	if err != nil {
		slideJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": h.errText(r, err)})
		return
	}
	var used []string
	for _, im := range b.Images {
		used = append(used, im.ID)
	}
	var m map[string]string
	tx, err := h.db.Begin(ctx) // alle Bilder oder keines, auch wenn die Verbindung abbricht
	if err == nil {
		defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
		if m, err = h.designSaveImages(ctx, tx, doc.ID, b.Images, used, formsUserID(r)); err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		slideJSON(w, http.StatusInternalServerError, map[string]any{"error": h.errText(r, err)})
		return
	}
	b.Remap(m)
	slideJSON(w, http.StatusOK, map[string]any{"elements": b.Elements})
}

// designLibraryBoot: Bausteine (Kennung und Name) und Formatvorlagen für die Zeichenfläche der Folie.
func (h *Handler) designLibraryBoot(ctx context.Context) (blocks, styles []map[string]any) {
	rows, err := h.db.Query(ctx, `SELECT id::text, kind, name, CASE WHEN kind = 'style' THEN payload->'style' END FROM design_library ORDER BY lower(name)`)
	if err != nil {
		componentLog("design").Error().Err(err).Msg("bibliothek lesen")
		return nil, nil
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind, name string
		var st []byte
		if rows.Scan(&id, &kind, &name, &st) != nil {
			continue
		}
		if kind == "block" {
			blocks = append(blocks, map[string]any{"id": id, "name": name})
		} else {
			styles = append(styles, map[string]any{"id": id, "name": name, "style": json.RawMessage(st)})
		}
	}
	return blocks, styles
}

// ── Schriften ───────────────────────────────────────────────────────────────

type designFont struct{ regular, bold []byte }

// designFontCache: Dateien je Schlüssel. Der Schlüssel kommt aus dem Inhalt, die Datei veraltet nie. Ob es die Schrift noch gibt
// und ihre Lizenz bestätigt ist, fragt loadDesignFont trotzdem jedes Mal (auch ein anderer Server kann sie gelöscht haben).
// Ausgeschaltet heißt nur: nicht mehr zur Auswahl. Vorlagen, die sie nutzen, behalten sie.
var designFontCache sync.Map

func loadDesignFont(ctx context.Context, db *pgxpool.Pool, key string) (designFont, bool) {
	if db == nil || !document.ImportFontRe.MatchString(key) {
		return designFont{}, false
	}
	if v, ok := designFontCache.Load(key); ok {
		var valid bool
		err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM design_fonts WHERE key = $1 AND accepted_at IS NOT NULL)`, key).Scan(&valid)
		if err != nil {
			componentLog("design").Error().Err(err).Str("schrift", key).Msg("importierte schrift prüfen")
			return designFont{}, false
		}
		if !valid {
			designFontCache.Delete(key)
			return designFont{}, false
		}
		return v.(designFont), true
	}
	var f designFont
	if err := db.QueryRow(ctx, `SELECT regular, bold FROM design_fonts WHERE key = $1 AND accepted_at IS NOT NULL`, key).Scan(&f.regular, &f.bold); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			componentLog("design").Error().Err(err).Str("schrift", key).Msg("importierte schrift lesen")
		}
		return designFont{}, false
	}
	designFontCache.Store(key, f)
	return f, true
}

// designFontSource: Quelle der importierten Schriften für die Ausdrucke (protocol.SetFontSource).
func designFontSource(db *pgxpool.Pool) protocol.FontSource {
	return func(key string) ([]byte, []byte, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		f, ok := loadDesignFont(ctx, db, key)
		return f.regular, f.bold, ok
	}
}

// designFontFile: Datei zu „<Schlüssel>“ oder „<Schlüssel>-b“ (fett; fehlt der Schnitt, gilt wie im PDF die normale Datei).
func (h *Handler) designFontFile(ctx context.Context, name string) (*document.Asset, bool) {
	key, bold := strings.CutSuffix(name, "-b")
	f, ok := loadDesignFont(ctx, h.db, key)
	if !ok {
		return nil, false
	}
	a := &document.Asset{Mime: "font/ttf", Data: f.regular}
	if bold && len(f.bold) > 0 {
		a.Data = f.bold
	}
	return a, true
}

// isDesignFontName: Adresse einer Schriftdatei statt eines Bildes?
func isDesignFontName(name string) bool {
	return document.ImportFontRe.MatchString(strings.TrimSuffix(name, "-b"))
}

// designFonts: die Schriften für die Auswahl: feste, importierte (freigeschaltet) und die im Dokument schon benutzten.
// „pick“ kennzeichnet Schriften, die auch im Ausdruck wirken.
func (h *Handler) designFonts(ctx context.Context, lang string, used []string) []map[string]any {
	var out []map[string]any
	for _, f := range slideTextFonts {
		out = append(out, map[string]any{"key": f.Key, "label": tr(lang, f.Label), "css": f.CSS, "pick": slices.Contains(protocol.BundledFonts, f.Key)})
	}
	if h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT key, name, reserved FROM design_fonts WHERE accepted_at IS NOT NULL AND (active OR key = ANY($1)) ORDER BY lower(name)`, append([]string{}, used...))
	if err != nil {
		componentLog("design").Error().Err(err).Msg("importierte schriften lesen")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, name string
		var reserved bool
		if rows.Scan(&key, &name, &reserved) == nil {
			out = append(out, map[string]any{"key": key, "label": designFontLabel(lang, name, reserved), "css": "", "pick": true})
		}
	}
	return out
}

// designFontProblem: gibt es alle importierten Schriften, die neu benutzt werden? before = schon vorher benutzte.
func (h *Handler) designFontProblem(r *http.Request, before, now []string) string {
	var need []string
	for _, k := range now {
		if document.ImportFontRe.MatchString(k) && !slices.Contains(before, k) {
			need = append(need, k)
		}
	}
	if len(need) == 0 {
		return ""
	}
	var n int
	if err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM design_fonts WHERE active AND accepted_at IS NOT NULL AND key = ANY($1)`, need).Scan(&n); err != nil {
		return h.errText(r, err)
	}
	if n < len(need) {
		return tr(h.requestLang(r), "Eine benutzte Schrift gibt es hier nicht oder sie ist ausgeschaltet. Bitte erst unter Design › Import die Schrift importieren und freischalten.")
	}
	return ""
}

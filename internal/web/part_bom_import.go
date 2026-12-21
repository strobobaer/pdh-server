package web

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"golang.org/x/text/encoding/charmap"

	"pdh/internal/modules/inventory"
)

// Stücklisten-Import aus Excel/CSV (0.82.317, Entwurf docs/superpowers/specs/2026-12-21-stuecklisten-ersatzteile-design.md, Abschnitt 2).
//
// Zwei Schritte ohne Zwischenspeicher auf dem Server:
//  1. POST /inventory/boms/import (Datei hochladen): die Datei wird gelesen und zeilenweise eingeordnet – „Teil gefunden“
//     (Teilenummer ist im Lager bekannt und für die Person sichtbar), „nicht im Lager“ (Freitext) oder „Fehler“. Es wird
//     nichts gespeichert. Die gelesenen Zeilen stehen als verstecktes Feld im Formular der Vorschau.
//  2. POST /inventory/boms/import/apply („Übernehmen“): die Zeilen werden NOCH EINMAL eingeordnet (nichts aus dem Formular
//     wird geglaubt) und die gültigen in einer Transaktion an die gewählte Stückliste angehängt (oder in einer neuen
//     Stückliste angelegt). Fehlerzeilen werden nie übernommen. Eine bestehende Stückliste wird nie still ersetzt.
//
// Recht: inventory.bom (gateRules, Abteilung der Stückliste wie bei den übrigen Schreibwegen).

const (
	bomImportMaxBytes = 2 << 20 // 2 MB je Datei
	bomImportMaxRows  = bomMaxItems
	bomImportQtyMax   = 40
	bomImportFileMax  = 120
)

// bomImportRow: eine gelesene Zeile der Datei (Rohtext; die Menge wird erst beim Einordnen geprüft).
type bomImportRow struct {
	Line   int    `json:"l"`
	Number string `json:"n"`
	Name   string `json:"b"`
	Qty    string `json:"m"`
	Unit   string `json:"e"`
	Note   string `json:"t"`
}

// Einordnung einer Zeile.
const (
	bomImpPart  = "part"  // Teil im Lager gefunden
	bomImpFree  = "free"  // Freitext, „nicht im Lager“
	bomImpError = "error" // nicht übernehmbar
)

// bomImportLine: eine eingeordnete Zeile (für Vorschau und Übernahme).
type bomImportLine struct {
	bomImportRow
	Status  string
	Reason  string // Grund bei Fehler
	PartID  string
	PartNum string // Nummer und Name des gefundenen Teils
	PartNam string
	QtyVal  float64
	UnitVal string
}

// bomImportPart: ein im Lager bekanntes, für die Person sichtbares Teil (Schlüssel: Teilenummer, klein geschrieben).
type bomImportPart struct{ ID, Number, Name, Unit string }

// bomImportView: Vorschau für die Seite.
type bomImportView struct {
	BomID, BomName string // bestehende Stückliste (BomID) oder Name der neuen
	New            bool
	DeptID         string
	FileName       string
	Lines          []bomImportLine
	Parts, Frees   int
	Errors, Total  int
	Rows           string // JSON der übernehmbaren Zeilen (verstecktes Feld)
	Limit          string // Hinweis, wenn die Stückliste zu voll würde
	CanApply       bool
}

// ── Einlesen ─────────────────────────────────────────────────────────────────────────────────────────────────

// bomImportHeader: Kopfname (nur Buchstaben und Ziffern, klein) → Spalte.
func bomImportHeader(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r == 'ä':
			b.WriteString("ae")
		case r == 'ö':
			b.WriteString("oe")
		case r == 'ü':
			b.WriteString("ue")
		case r == 'ß':
			b.WriteString("ss")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

var bomImportCols = map[string]string{
	"nummer": "number", "teilenummer": "number", "teilnummer": "number", "artikelnummer": "number", "artikelnr": "number",
	"artnr": "number", "nr": "number", "teilenr": "number", "materialnummer": "number", "matnr": "number", "partnumber": "number",
	"partno": "number", "number": "number", "sachnummer": "number",
	"bezeichnung": "name", "name": "name", "benennung": "name", "beschreibung": "name", "artikel": "name", "text": "name",
	"description": "name", "teil": "name", "teilebezeichnung": "name",
	"menge": "qty", "anzahl": "qty", "stueck": "qty", "stk": "qty", "qty": "qty", "quantity": "qty", "bedarf": "qty",
	"einheit": "unit", "me": "unit", "mengeneinheit": "unit", "unit": "unit",
	"bemerkung": "note", "notiz": "note", "kommentar": "note", "anmerkung": "note", "note": "note", "hinweis": "note",
}

// bomImportClean: Zelle bereinigen (gültiges UTF-8, ohne Steuerzeichen, Leerraum zusammengefasst) und kürzen.
func bomImportClean(s string, max int) string {
	s = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)), " ")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

// bomImportTable: Tabelle (erste Zeile = Kopf) in Zeilen umsetzen. Leere Zeilen werden übergangen.
func bomImportTable(table [][]string) ([]bomImportRow, error) {
	start := 0
	for start < len(table) && bomImportBlank(table[start]) {
		start++
	}
	if start >= len(table) {
		return nil, errors.New("Die Datei ist leer.")
	}
	col := map[string]int{}
	for i, c := range table[start] {
		if k, ok := bomImportCols[bomImportHeader(c)]; ok {
			if _, dup := col[k]; !dup {
				col[k] = i
			}
		}
	}
	_, hasNum := col["number"]
	_, hasName := col["name"]
	if !hasNum && !hasName {
		return nil, errors.New("In der ersten Zeile fehlt eine Spalte „Nummer“ oder „Bezeichnung“. Die erste Zeile muss die Spaltenüberschriften enthalten.")
	}
	if _, ok := col["qty"]; !ok {
		return nil, errors.New("In der ersten Zeile fehlt die Spalte „Menge“.")
	}
	cell := func(row []string, k string, max int) string {
		i, ok := col[k]
		if !ok || i >= len(row) {
			return ""
		}
		return bomImportClean(row[i], max)
	}
	var out []bomImportRow
	for i := start + 1; i < len(table); i++ {
		row := table[i]
		if bomImportBlank(row) {
			continue
		}
		if len(out) >= bomImportMaxRows {
			return nil, fmt.Errorf("Die Datei hat mehr als %d Zeilen. Bitte in mehrere Dateien aufteilen.", bomImportMaxRows)
		}
		out = append(out, bomImportRow{
			Line: i + 1, Number: cell(row, "number", bomNumberMax), Name: cell(row, "name", bomNameMax),
			Qty: cell(row, "qty", bomImportQtyMax), Unit: cell(row, "unit", bomUnitMax), Note: cell(row, "note", bomNoteMax),
		})
	}
	if len(out) == 0 {
		return nil, errors.New("Die Datei enthält keine Zeilen unter der Überschrift.")
	}
	return out, nil
}

func bomImportBlank(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return false
		}
	}
	return true
}

// bomImportCSV: CSV lesen (Trennzeichen ; , oder Tabulator, UTF-8 oder Windows-1252).
func bomImportCSV(data []byte) ([][]string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		if dec, err := charmap.Windows1252.NewDecoder().Bytes(data); err == nil {
			data = dec
		}
	}
	// Trennzeichen aus der ersten nicht leeren Zeile
	first := ""
	for _, ln := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(ln) != "" {
			first = ln
			break
		}
	}
	delim, best := ';', strings.Count(first, ";")
	for _, d := range []rune{',', '\t'} {
		if n := strings.Count(first, string(d)); n > best {
			delim, best = d, n
		}
	}
	cr := csv.NewReader(bytes.NewReader(data))
	cr.Comma = delim
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1
	var table [][]string
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("Die CSV-Datei konnte nicht gelesen werden.")
		}
		line, _ := cr.FieldPos(0)
		for len(table) < line-1 { // Leerzeilen überspringt der Leser: Zeilennummern bleiben die der Datei
			table = append(table, nil)
		}
		table = append(table, rec)
		if len(table) > bomImportMaxRows+1000 {
			return nil, fmt.Errorf("Die Datei hat mehr als %d Zeilen. Bitte in mehrere Dateien aufteilen.", bomImportMaxRows)
		}
	}
	return table, nil
}

// bomImportXLSX: erstes Tabellenblatt einer XLSX-Datei lesen.
func bomImportXLSX(data []byte) ([][]string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: 40 << 20, UnzipXMLSizeLimit: 20 << 20})
	if err != nil {
		return nil, errors.New("Die Excel-Datei konnte nicht gelesen werden. Bitte als XLSX oder CSV speichern.")
	}
	defer f.Close()
	list := f.GetSheetList()
	if len(list) == 0 {
		return nil, errors.New("Die Excel-Datei hat kein Tabellenblatt.")
	}
	rows, err := f.GetRows(list[0])
	if err != nil {
		return nil, errors.New("Das Tabellenblatt konnte nicht gelesen werden.")
	}
	return rows, nil
}

// bomImportParse liest eine hochgeladene Datei (XLSX oder CSV) in Zeilen.
func bomImportParse(filename string, data []byte) ([]bomImportRow, error) {
	if len(data) == 0 {
		return nil, errors.New("Die Datei ist leer.")
	}
	if len(data) > bomImportMaxBytes {
		return nil, errors.New("Die Datei ist zu groß (höchstens 2 MB).")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	var table [][]string
	var err error
	switch {
	case ext == ".xls":
		return nil, errors.New("Das alte Excel-Format (XLS) wird nicht gelesen. Bitte als XLSX oder CSV speichern.")
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) || ext == ".xlsx":
		table, err = bomImportXLSX(data)
	default:
		table, err = bomImportCSV(data)
	}
	if err != nil {
		return nil, err
	}
	return bomImportTable(table)
}

// ── Einordnen ────────────────────────────────────────────────────────────────────────────────────────────────

// bomImportQty liest eine Menge (Dezimalkomma oder -punkt, Tausenderpunkt/-leerzeichen); msg ≠ "" = ungültig.
func bomImportQty(s string) (float64, string) {
	s = strings.NewReplacer(" ", "", " ", "", "'", "").Replace(strings.TrimSpace(s))
	if s == "" {
		return 0, "Menge fehlt"
	}
	switch c, d := strings.LastIndex(s, ","), strings.LastIndex(s, "."); {
	case c >= 0 && d >= 0 && c > d:
		s = strings.ReplaceAll(strings.ReplaceAll(s, ".", ""), ",", ".")
	case c >= 0 && d >= 0:
		s = strings.ReplaceAll(s, ",", "")
	case c >= 0:
		s = strings.ReplaceAll(s, ",", ".")
	}
	q, err := strconv.ParseFloat(s, 64)
	switch {
	case err != nil || math.IsNaN(q) || math.IsInf(q, 0):
		return 0, "Menge ungültig"
	case q <= 0:
		return 0, "Menge muss größer als 0 sein"
	case q > inventory.MaxQty:
		return 0, "Menge zu groß"
	}
	q = math.Round(q*1000) / 1000
	if q <= 0 {
		return 0, "Menge zu klein (höchstens drei Nachkommastellen)"
	}
	return q, ""
}

// bomImportClassify ordnet die Zeilen ein. known: sichtbare Teile je Teilenummer (klein geschrieben). Reine Funktion.
func bomImportClassify(rows []bomImportRow, known map[string]bomImportPart) []bomImportLine {
	out := make([]bomImportLine, 0, len(rows))
	for _, r := range rows {
		r.Number, r.Name, r.Qty = bomImportClean(r.Number, bomNumberMax), bomImportClean(r.Name, bomNameMax), bomImportClean(r.Qty, bomImportQtyMax)
		r.Unit, r.Note = bomImportClean(r.Unit, bomUnitMax), strings.TrimSpace(bomImportClean(r.Note, bomNoteMax))
		ln := bomImportLine{bomImportRow: r, UnitVal: r.Unit}
		q, msg := bomImportQty(r.Qty)
		p, isPart := known[strings.ToLower(r.Number)]
		switch {
		case r.Number == "" && r.Name == "":
			ln.Status, ln.Reason = bomImpError, "Nummer und Bezeichnung fehlen"
		case msg != "":
			ln.Status, ln.Reason = bomImpError, msg
		case r.Number != "" && isPart:
			ln.Status, ln.QtyVal = bomImpPart, q
			ln.PartID, ln.PartNum, ln.PartNam = p.ID, p.Number, p.Name
			if ln.UnitVal == "" {
				ln.UnitVal = p.Unit
			}
		case r.Name == "":
			ln.Status, ln.Reason = bomImpError, "Bezeichnung fehlt (die Teilenummer ist im Lager nicht bekannt)"
		default:
			ln.Status, ln.QtyVal = bomImpFree, q
		}
		out = append(out, ln)
	}
	return out
}

// bomImportKnown liest die im Lager bekannten und für die Person sichtbaren Teile zu den Teilenummern der Zeilen. Es gilt
// dieselbe Regel wie bei einer einzelnen Position (bomResolvePart): das erste aktive Teil mit dieser Nummer; ist es nicht
// sichtbar, wird die Zeile ein Freitext.
func (h *Handler) bomImportKnown(r *http.Request, rows []bomImportRow) (map[string]bomImportPart, error) {
	seen := map[string]bool{}
	var nums []string
	for _, x := range rows {
		if k := strings.ToLower(bomImportClean(x.Number, bomNumberMax)); k != "" && !seen[k] {
			seen[k] = true
			nums = append(nums, k)
		}
	}
	known := map[string]bomImportPart{}
	if len(nums) == 0 {
		return known, nil
	}
	q, err := h.db.Query(r.Context(), `SELECT DISTINCT ON (lower(part_number)) id::text, part_number, name, COALESCE(unit, '')
		FROM spare_parts WHERE active AND lower(part_number) = ANY($1) ORDER BY lower(part_number), id`, nums)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	var all []bomImportPart
	for q.Next() {
		var p bomImportPart
		if err := q.Scan(&p.ID, &p.Number, &p.Name, &p.Unit); err != nil {
			return nil, err
		}
		all = append(all, p)
	}
	if err := q.Err(); err != nil {
		return nil, err
	}
	ids := make([]string, len(all))
	for i, p := range all {
		ids[i] = p.ID
	}
	var check func(id, perm string) bool
	if u := getUser(r); u != nil && len(ids) > 0 {
		if c, ok := h.recordPermBatch(r.Context(), u.ID, string(u.Role), "part", ids); ok {
			check = func(id, perm string) bool { return h.hasPerm(r, perm) && c(id, perm) }
		}
	}
	if check == nil {
		check = func(id, perm string) bool { return h.hasPermRec(r, perm, "part", id) }
	}
	for _, p := range all {
		if check(p.ID, "inventory.view") {
			known[strings.ToLower(p.Number)] = p
		}
	}
	return known, nil
}

// bomImportBack: zurück zur Seite mit Fehlertext (bei bestehender Stückliste mit gewählter Stückliste).
func bomImportBack(w http.ResponseWriter, r *http.Request, bom, msg string) {
	if bom == "" {
		bomBack(w, r, "", "", msg)
		return
	}
	bomBack(w, r, bom, "", msg)
}

// bomImportTarget liest und prüft das Ziel (bestehende Stückliste oder neuer Name samt Abteilung). msg ≠ "" = Fehlertext,
// code ≠ 0 = Antwort mit diesem Status (keine Berechtigung).
func (h *Handler) bomImportTarget(r *http.Request) (bomID, name, dept string, msg string, code int) {
	bomID = strings.ToLower(strings.TrimSpace(r.PostFormValue("bom")))
	if bomID != "" {
		if !bareUUIDRe.MatchString(bomID) || !h.hasPermRec(r, permPartBom, partBomRef, bomID) {
			return "", "", "", "", http.StatusForbidden
		}
		return bomID, "", "", "", 0
	}
	name = strings.Join(strings.Fields(r.PostFormValue("name")), " ")
	dept = strings.ToLower(strings.TrimSpace(r.PostFormValue("department_id")))
	switch {
	case name == "":
		return "", "", "", "Bitte einen Namen für die neue Stückliste eingeben.", 0
	case utf8.RuneCountInString(name) > bomNameMax:
		return "", "", "", "Der Name ist zu lang.", 0
	case dept != "" && !bareUUIDRe.MatchString(dept):
		return "", "", "", "Die Abteilung ist ungültig.", 0
	case !h.bomTargetOK(r, dept):
		return "", "", "", "Dafür fehlt dir das Recht in dieser Abteilung.", 0
	}
	return "", name, dept, "", 0
}

// PartBomImportWeb: POST /inventory/boms/import (multipart: file, bom ODER name + department_id) – Vorschau, speichert nichts.
func (h *Handler) PartBomImportWeb(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) || !h.hasPerm(r, permPartBom) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, bomImportMaxBytes+(256<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		bomImportBack(w, r, "", "Die Datei konnte nicht gelesen werden oder ist zu groß (höchstens 2 MB).")
		return
	}
	bomID, name, dept, msg, code := h.bomImportTarget(r)
	if code != 0 {
		http.Error(w, "Keine Berechtigung", code)
		return
	}
	if msg != "" {
		bomImportBack(w, r, bomID, msg)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		bomImportBack(w, r, bomID, "Bitte eine Datei (CSV oder XLSX) wählen.")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, bomImportMaxBytes+1))
	if err != nil {
		bomImportBack(w, r, bomID, "Die Datei konnte nicht gelesen werden.")
		return
	}
	rows, err := bomImportParse(hdr.Filename, data)
	if err != nil {
		bomImportBack(w, r, bomID, err.Error())
		return
	}
	known, err := h.bomImportKnown(r, rows)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste import: teile lesen")
		bomImportBack(w, r, bomID, plainErr(err))
		return
	}
	imp := &bomImportView{BomID: bomID, BomName: name, New: bomID == "", DeptID: dept, FileName: bomImportClean(filepath.Base(hdr.Filename), bomImportFileMax),
		Lines: bomImportClassify(rows, known)}
	var keep []bomImportRow
	for _, l := range imp.Lines {
		switch l.Status {
		case bomImpPart:
			imp.Parts++
		case bomImpFree:
			imp.Frees++
		default:
			imp.Errors++
			continue
		}
		keep = append(keep, l.bomImportRow)
	}
	if b, err := json.Marshal(keep); err == nil {
		imp.Rows = string(b)
	}
	if bomID != "" {
		var n int
		if err := h.db.QueryRow(r.Context(), `SELECT count(*) FROM part_bom_items WHERE bom_id = $1::uuid`, bomID).Scan(&n); err == nil && n+len(keep) > bomMaxItems {
			imp.Limit = fmt.Sprintf("Die Stückliste hat schon %d Positionen. Mit diesen %d wären es mehr als die erlaubten %d.", n, len(keep), bomMaxItems)
		}
	}
	imp.Total = len(keep)
	imp.CanApply = len(keep) > 0 && imp.Limit == ""
	h.partBomsRender(w, r, imp)
}

// PartBomImportApplyWeb: POST /inventory/boms/import/apply (Felder rows, file, bom ODER name + department_id) – übernimmt die
// gültigen Zeilen in einer Transaktion.
func (h *Handler) PartBomImportApplyWeb(w http.ResponseWriter, r *http.Request) {
	if foreignSite(r) || !h.hasPerm(r, permPartBom) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, bomImportMaxBytes)
	if err := r.ParseForm(); err != nil {
		bomImportBack(w, r, "", "Die Eingabe konnte nicht gelesen werden. Bitte die Datei noch einmal laden.")
		return
	}
	bomID, name, dept, msg, code := h.bomImportTarget(r)
	if code != 0 {
		http.Error(w, "Keine Berechtigung", code)
		return
	}
	if msg != "" {
		bomImportBack(w, r, bomID, msg)
		return
	}
	var rows []bomImportRow
	if err := json.Unmarshal([]byte(r.PostFormValue("rows")), &rows); err != nil || len(rows) == 0 || len(rows) > bomImportMaxRows {
		bomImportBack(w, r, bomID, "Es gibt nichts zu übernehmen. Bitte die Datei noch einmal laden.")
		return
	}
	known, err := h.bomImportKnown(r, rows)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste import: teile lesen")
		bomImportBack(w, r, bomID, plainErr(err))
		return
	}
	var ok []bomImportLine
	skipped, frees := 0, 0
	for _, l := range bomImportClassify(rows, known) {
		if l.Status == bomImpError {
			skipped++
			continue
		}
		if l.Status == bomImpFree {
			frees++
		}
		ok = append(ok, l)
	}
	if len(ok) == 0 {
		bomImportBack(w, r, bomID, "Es gibt keine gültige Zeile zu übernehmen.")
		return
	}
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		bomImportBack(w, r, bomID, plainErr(err))
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nach Commit wirkungslos
	uid := getUser(r).ID
	if bomID == "" {
		err = tx.QueryRow(ctx, `INSERT INTO part_boms (name, description, department_id, created_by, updated_by)
			VALUES ($1, '', NULLIF($2,'')::uuid, NULLIF($3,'')::uuid, NULLIF($3,'')::uuid) RETURNING id::text`, name, dept, uid).Scan(&bomID)
		switch {
		case bomIsUnique(err):
			bomImportBack(w, r, "", "Eine Stückliste mit diesem Namen gibt es in dieser Abteilung schon.")
			return
		case err != nil:
			componentLog("lager").Error().Err(err).Msg("stückliste import: anlegen")
			bomImportBack(w, r, "", plainErr(err))
			return
		}
	} else {
		switch h.bomLock(r, tx, bomID, permPartBom) {
		case http.StatusNotFound:
			http.NotFound(w, r)
			return
		case http.StatusForbidden:
			http.Error(w, "Keine Berechtigung", http.StatusForbidden)
			return
		case http.StatusInternalServerError:
			bomImportBack(w, r, bomID, "Die Stückliste konnte gerade nicht gespeichert werden.")
			return
		}
	}
	var base, n int
	if err = tx.QueryRow(ctx, `SELECT COALESCE(max(pos), 0), count(*) FROM part_bom_items WHERE bom_id = $1::uuid`, bomID).Scan(&base, &n); err != nil {
		bomImportBack(w, r, bomID, plainErr(err))
		return
	}
	if n+len(ok) > bomMaxItems {
		bomImportBack(w, r, bomID, fmt.Sprintf("Die Stückliste hat schon %d Positionen. Mit diesen %d wären es mehr als die erlaubten %d.", n, len(ok), bomMaxItems))
		return
	}
	for i, l := range ok {
		num, nam := l.Number, l.Name
		if l.Status == bomImpPart {
			num, nam = l.PartNum, l.PartNam
		}
		if _, err = tx.Exec(ctx, `INSERT INTO part_bom_items (bom_id, pos, part_id, free_number, free_name, qty, unit, note)
			VALUES ($1::uuid, $2, NULLIF($3,'')::uuid, $4, $5, $6, $7, $8)`,
			bomID, base+i+1, l.PartID, num, nam, l.QtyVal, l.UnitVal, l.Note); err != nil {
			break
		}
	}
	file := bomImportClean(r.PostFormValue("file"), bomImportFileMax)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE part_boms SET updated_at = NOW(), updated_by = NULLIF($2,'')::uuid WHERE id = $1::uuid`, bomID, uid)
	}
	if err == nil {
		err = historyTx(ctx, tx, partBomRef, bomID, "update", "Positionen", "", strconv.Itoa(len(ok)),
			fmt.Sprintf("Import aus Datei „%s“: %d Positionen übernommen, davon %d nicht im Lager", file, len(ok), frees), uid)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("stückliste import: übernehmen")
		bomImportBack(w, r, bomID, plainErr(err))
		return
	}
	http.Redirect(w, r, "/inventory/boms?bom="+url.QueryEscape(bomID)+"&ok=imported&imp="+strconv.Itoa(len(ok))+"&frei="+strconv.Itoa(frees)+"&skip="+strconv.Itoa(skipped), http.StatusSeeOther)
}

// bomImportNotice: Meldung nach der Übernahme (aus den Zahlen der Adresse).
func bomImportNotice(q url.Values) string {
	n, _ := strconv.Atoi(q.Get("imp"))
	f, _ := strconv.Atoi(q.Get("frei"))
	s, _ := strconv.Atoi(q.Get("skip"))
	if n <= 0 {
		return "Der Import ist übernommen."
	}
	m := fmt.Sprintf("Der Import ist übernommen: %d Positionen", n)
	if f > 0 {
		m += fmt.Sprintf(", davon %d nicht im Lager", f)
	}
	if s > 0 {
		m += fmt.Sprintf("; %d Zeilen wurden übersprungen", s)
	}
	return m + "."
}

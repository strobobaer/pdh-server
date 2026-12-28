package web

// Messwerte aus einer Datei (0.82.219): CSV oder Excel mit Anlage, Messgröße, Datum/Zeit, Wert und
// Vermerk. Ablauf: Vorlage laden, Datei hochladen, Vorschau (neu / schon vorhanden / fehlerhaft),
// Übernehmen. Gespeichert wird je Zeile in eigener Transaktion über readings.Write – mit denselben
// Regeln wie die Handeingabe (kleinerer Zählerstand, zu hoher Anstieg, falsche Eingabe: nicht
// gespeichert, mit Grund gemeldet). Die Anlage jeder Zeile wird nur über Pfad, Seriennummer, Kennzeichen
// oder Kennung gefunden – nie geraten; mehrdeutig ist fehlerhaft. Rechte gelten je Zeile und Anlage.

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/internal/core/readings"
)

const (
	readingsFileMaxBytes = 5 << 20
	readingsFileMaxRows  = 2000
	readingsFileShown    = 300
	fileChunk            = 100 // Zeilen je Transaktion beim Übernehmen
	readingsFileOrigin   = "readings:"    // Zuordnung des gehaltenen Tabellen-Eintrags
	readingsFileErrOwner = "readingserr:" // Fehlerliste zum Herunterladen

	fileNew = "new"
	fileDup = "dup"
	fileBad = "bad"
)

type fileRow struct {
	Line                                 int
	Anlage, Field, WhenText, Value, Note string
	When                                 string // Anzeige
	At                                   time.Time
	InfraID, FieldID, Path               string
	Status, Reason                       string
	cfg                                  readings.Config
	readingID                            string
}

type filePlan struct {
	Rows          []fileRow
	New, Dup, Bad int
}

// fileInfra: eine Anlage für die Zuordnung der Zeilen.
type fileInfra struct {
	ID, Name, Parent, Serial, Path string
	Plates                        []string
	Active                        bool
}

type fileIndex struct {
	inScope                   map[string]bool
	byPath, bySerial, byPlate map[string][]string
	byID                      map[string]fileInfra
}

func fileNorm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// filePathKey: „Halle 1 › Presse 3“, „Halle 1 > Presse 3“ und „Halle 1/Presse 3“ sind derselbe Pfad.
func filePathKey(s string) string {
	s = strings.NewReplacer("›", "\x00", ">", "\x00", "/", "\x00", "|", "\x00").Replace(s)
	var parts []string
	for _, p := range strings.Split(s, "\x00") {
		if p = fileNorm(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "›")
}

func (h *Handler) loadFileInfra(r *http.Request) ([]fileInfra, error) {
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text, i.name, COALESCE(i.parent_id::text, ''), COALESCE(i.serial_no, ''), i.active
		FROM infrastructure i`)
	if err != nil {
		return nil, err
	}
	var out []fileInfra
	at := map[string]int{}
	for rows.Next() {
		var x fileInfra
		if err := rows.Scan(&x.ID, &x.Name, &x.Parent, &x.Serial, &x.Active); err != nil {
			rows.Close()
			return nil, err
		}
		at[x.ID] = len(out)
		out = append(out, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Kennzeichen: jeder Wert zählt (ein Feld kann an mehreren Feldsätzen hängen), nicht nur einer.
	pr, err := h.db.Query(r.Context(), `SELECT v.record_id::text, v.value FROM record_field_values v JOIN field_defs d ON d.id = v.field_id
		WHERE v.module = 'infrastructure' AND lower(d.name) = 'kennzeichen' AND v.value <> ''`)
	if err != nil {
		return nil, err
	}
	defer pr.Close()
	for pr.Next() {
		var id, v string
		if err := pr.Scan(&id, &v); err != nil {
			return nil, err
		}
		if i, ok := at[id]; ok {
			out[i].Plates = append(out[i].Plates, v)
		}
	}
	return out, pr.Err()
}

// newFileIndex baut Pfade und Suchlisten; scope = Anlage samt Unteranlagen ("" = alle aktiven Anlagen).
func newFileIndex(all []fileInfra, scope string) *fileIndex {
	ix := &fileIndex{inScope: map[string]bool{}, byPath: map[string][]string{}, bySerial: map[string][]string{},
		byPlate: map[string][]string{}, byID: map[string]fileInfra{}}
	for i := range all {
		ix.byID[all[i].ID] = all[i]
	}
	for i := range all {
		var parts []string
		for id, depth := all[i].ID, 0; id != "" && depth < 60; depth++ {
			p, ok := ix.byID[id]
			if !ok {
				break
			}
			parts = append([]string{p.Name}, parts...)
			id = p.Parent
		}
		all[i].Path = strings.Join(parts, " › ")
		ix.byID[all[i].ID] = all[i]
	}
	children := map[string][]string{}
	for _, x := range all {
		if x.Parent != "" {
			children[x.Parent] = append(children[x.Parent], x.ID)
		}
	}
	var mark func(id string, depth int)
	mark = func(id string, depth int) {
		if ix.inScope[id] || depth > 60 {
			return
		}
		ix.inScope[id] = true
		for _, c := range children[id] {
			mark(c, depth+1)
		}
	}
	if scope != "" {
		mark(strings.ToLower(scope), 0)
	}
	for _, x := range all {
		if !x.Active || (scope != "" && !ix.inScope[x.ID]) {
			continue
		}
		ix.byPath[filePathKey(x.Path)] = append(ix.byPath[filePathKey(x.Path)], x.ID)
		if k := fileNorm(x.Serial); k != "" {
			ix.bySerial[k] = append(ix.bySerial[k], x.ID)
		}
		seen := map[string]bool{}
		for _, p := range x.Plates {
			if k := fileNorm(p); k != "" && !seen[k] {
				seen[k] = true
				ix.byPlate[k] = append(ix.byPlate[k], x.ID)
			}
		}
	}
	return ix
}

// find: alle Anlagen, auf die der Text passt (Pfad, Seriennummer, Kennzeichen, Kennung), ohne Doppelte.
func (ix *fileIndex) find(text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ids []string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(ix.byPath[filePathKey(text)])
	add(ix.bySerial[fileNorm(text)])
	add(ix.byPlate[fileNorm(text)])
	if bareUUIDRe.MatchString(strings.TrimSpace(text)) {
		id := strings.ToLower(strings.TrimSpace(text))
		if x, ok := ix.byID[id]; ok && x.Active && (ix.inScope[id] || len(ix.inScope) == 0) {
			add([]string{id})
		}
	}
	sort.Strings(out)
	return out
}

// buildFilePlan ordnet jede Zeile einer Anlage und Messgröße zu und bewertet sie. Rechte werden bei
// jedem Aufruf neu geprüft (Vorschau und Übernehmen).
func (h *Handler) buildFilePlan(r *http.Request, table [][]string, scope string) (*filePlan, *fileIndex, error) {
	ctx := r.Context()
	cols, err := readings.FileColumns(table[0], scope == "")
	if err != nil {
		return nil, nil, err
	}
	all, err := h.loadFileInfra(r)
	if err != nil {
		return nil, nil, err
	}
	ix := newFileIndex(all, scope)
	see, enter := map[string]bool{}, map[string]bool{}
	canSee := func(id string) bool {
		v, ok := see[id]
		if !ok {
			v = h.maySeeReadings(r, id)
			see[id] = v
		}
		return v
	}
	canEnter := func(id string) bool {
		v, ok := enter[id]
		if !ok {
			v = h.mayEnterReadings(r, id)
			enter[id] = v
		}
		return v
	}
	cfgs := map[string][]readings.Config{}
	now := time.Now()
	p := &filePlan{}
	for i, rec := range table[1:] {
		get := func(c int) string {
			if c < 0 || c >= len(rec) {
				return ""
			}
			s := strings.TrimSpace(rec[c])
			// csvSafe setzt vor „=“, „+“, „-“, „@“ ein ': beim Einlesen (etwa der Fehlerliste) wieder entfernen.
			if len(s) > 1 && s[0] == '\'' && strings.ContainsRune("=+-@", rune(s[1])) {
				s = s[1:]
			}
			return s
		}
		row := fileRow{Line: i + 2, Anlage: get(cols.Anlage), Field: get(cols.Field), WhenText: get(cols.When), Value: get(cols.Value), Note: get(cols.Note)}
		bad := func(format string, a ...any) {
			row.Status, row.Reason = fileBad, fmt.Sprintf(format, a...)
		}
		switch {
		case row.Field == "" && row.Value == "" && row.WhenText == "":
			bad("Die Zeile ist leer.")
		case row.Anlage == "" && scope == "":
			bad("Die Anlage fehlt.")
		default:
			id := scope
			if row.Anlage != "" {
				var vis []string
				found := ix.find(row.Anlage)
				for _, f := range found {
					if canSee(f) {
						vis = append(vis, f)
					}
				}
				switch {
				case len(vis) == 0:
					bad("Die Anlage „%s“ gibt es hier nicht (gesucht wird nach Pfad, Seriennummer oder Kennzeichen).", row.Anlage)
				case len(vis) > 1:
					bad("Die Anlage „%s“ ist nicht eindeutig (%d Treffer). Bitte den ganzen Pfad oder die Seriennummer angeben.", row.Anlage, len(vis))
				default:
					id = vis[0]
				}
			}
			if row.Status == "" && !canSee(id) {
				if row.Anlage == "" {
					bad("Diese Anlage gibt es nicht oder du darfst sie nicht sehen.")
				} else {
					bad("Die Anlage „%s“ gibt es hier nicht.", row.Anlage)
				}
			}
			if row.Status == "" && !ix.byID[id].Active {
				bad("Die Anlage „%s“ ist nicht mehr aktiv; dort werden keine Werte eingetragen.", ix.byID[id].Path)
			}
			if row.Status == "" && !canEnter(id) {
				bad("Keine Berechtigung, an dieser Anlage Messwerte einzutragen.")
			}
			if row.Status == "" {
				row.InfraID = id
				row.Path = ix.byID[id].Path
				cs, ok := cfgs[id]
				if !ok {
					if cs, err = readings.Configs(ctx, h.db, id, false); err != nil {
						return nil, nil, err
					}
					cfgs[id] = cs
				}
				c, n := readings.MatchField(cs, row.Field)
				switch {
				case row.Field == "":
					bad("Die Messgröße fehlt.")
				case n == 0:
					bad("Die Messgröße „%s“ gibt es an dieser Anlage nicht.", row.Field)
				case n > 1:
					bad("Die Messgröße „%s“ ist an dieser Anlage nicht eindeutig.", row.Field)
				default:
					row.cfg, row.FieldID = c, c.FieldID
				}
			}
		}
		if row.Status == "" {
			switch at, err := readings.ParseWhen(row.WhenText, workLocation); {
			case err != nil:
				bad("%s", err.Error())
			case at.After(now.Add(5 * time.Minute)):
				bad("Der Zeitpunkt %s liegt in der Zukunft.", at.In(workLocation).Format("02.01.2006 15:04"))
			default:
				row.At = at
				row.When = at.In(workLocation).Format("02.01.2006 15:04")
			}
		}
		if row.Status == "" {
			if row.Value == "" {
				bad("Der Wert fehlt.")
			} else if err := readings.CheckValue(row.cfg, row.Value); err != nil {
				bad("%s", err.Error())
			} else if len([]rune(row.Note)) > 500 {
				bad("Der Vermerk darf höchstens 500 Zeichen haben.")
			}
		}
		if row.Status == "" {
			row.Status = fileNew
		}
		p.Rows = append(p.Rows, row)
	}
	if err := h.markFileDuplicates(r, p); err != nil {
		return nil, nil, err
	}
	for _, x := range p.Rows {
		switch x.Status {
		case fileNew:
			p.New++
		case fileDup:
			p.Dup++
		default:
			p.Bad++
		}
	}
	return p, ix, nil
}

// markFileDuplicates: gleiche Anlage, Messgröße, Minute und gleicher Wert – schon gespeichert oder in der
// Datei doppelt – gelten als vorhanden und werden übersprungen.
func (h *Handler) markFileDuplicates(r *http.Request, p *filePlan) error {
	type span struct{ from, to time.Time }
	spans := map[string]*span{}
	for _, x := range p.Rows {
		if x.Status != fileNew {
			continue
		}
		k := x.InfraID + "|" + x.FieldID
		m := x.At.Truncate(time.Minute)
		if s, ok := spans[k]; !ok {
			spans[k] = &span{m, m}
		} else {
			if m.Before(s.from) {
				s.from = m
			}
			if m.After(s.to) {
				s.to = m
			}
		}
	}
	type stored struct {
		at   time.Time
		num  *float64
		text string
	}
	have := map[string][]stored{}
	for k, s := range spans {
		parts := strings.SplitN(k, "|", 2)
		rows, err := h.db.Query(r.Context(), `SELECT measured_at, value_num, value FROM asset_readings
			WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid AND voided_at IS NULL AND measured_at >= $3 AND measured_at < $4`,
			parts[0], parts[1], s.from, s.to.Add(time.Minute))
		if err != nil {
			return err
		}
		for rows.Next() {
			var x stored
			if err := rows.Scan(&x.at, &x.num, &x.text); err != nil {
				rows.Close()
				return err
			}
			have[k] = append(have[k], x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	inFile := map[string][]string{}
	for i := range p.Rows {
		x := &p.Rows[i]
		if x.Status != fileNew {
			continue
		}
		k := x.InfraID + "|" + x.FieldID
		m := x.At.Truncate(time.Minute)
		for _, s := range have[k] {
			if s.at.Truncate(time.Minute).Equal(m) && readings.SameValue(x.cfg, x.Value, s.num, s.text) {
				x.Status, x.Reason = fileDup, "Gibt es schon: gleicher Wert zur gleichen Zeit."
				break
			}
		}
		if x.Status != fileNew {
			continue
		}
		fk := fmt.Sprintf("%s|%d", k, m.Unix())
		for _, v := range inFile[fk] {
			if strings.EqualFold(v, x.Value) || sameNumberText(x.cfg, v, x.Value) {
				x.Status, x.Reason = fileDup, "Steht in der Datei doppelt (gleiche Anlage, Messgröße, Zeit und Wert)."
				break
			}
		}
		if x.Status == fileNew {
			inFile[fk] = append(inFile[fk], x.Value)
		}
	}
	return nil
}

func sameNumberText(c readings.Config, a, b string) bool {
	if !c.Numeric() {
		return false
	}
	x, ok1 := readings.ParseNumber(a)
	y, ok2 := readings.ParseNumber(b)
	return ok1 && ok2 && x == y
}

// writeReadingOnce speichert einen Wert wie writeReading, prüft aber unter der Sperre der Messgröße noch
// einmal, ob es ihn schon gibt (dann dup = true und nichts wird geschrieben). Ticket und Zählerpläne
// stößt der Aufrufer an.
func (h *Handler) writeReadingOnce(r *http.Request, e readings.Entry, c readings.Config) (id string, dup bool, err error) {
	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback(ctx)
	if id, dup, err = writeReadingIn(ctx, tx, e, c); err != nil || dup {
		return "", dup, err
	}
	return id, false, tx.Commit(ctx)
}

// writeReadingIn: eine Zeile in der Transaktion des Aufrufers. Fachliche Ablehnungen (kleinerer Zähler,
// zu hoher Anstieg, falsche Eingabe) kommen vor jedem Schreiben und lassen die Transaktion heil; bei
// einem Datenbankfehler ist sie unbrauchbar (fileDBError).
func writeReadingIn(ctx context.Context, tx pgx.Tx, e readings.Entry, c readings.Config) (id string, dup bool, err error) {
	if err := readings.Lock(ctx, tx, e.InfraID, e.FieldID); err != nil {
		return "", false, err
	}
	var num *float64
	if c.Numeric() {
		if n, ok := readings.ParseNumber(e.Value); ok {
			num = &n
		}
	}
	m := e.MeasuredAt.Truncate(time.Minute)
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM asset_readings WHERE infrastructure_id = $1::uuid AND field_id = $2::uuid
			AND voided_at IS NULL AND measured_at >= $3 AND measured_at < $3::timestamptz + interval '1 minute'
			AND CASE WHEN $4::float8 IS NOT NULL THEN value_num = $4::float8 ELSE lower(value) = lower($5::text) END)`,
		e.InfraID, e.FieldID, m, num, strings.TrimSpace(e.Value)).Scan(&dup); err != nil {
		return "", false, err
	}
	if dup {
		return "", true, nil
	}
	if id, err = readings.Write(ctx, tx, e); err != nil {
		return "", false, err
	}
	return id, false, nil
}

// fileDBError: ein Fehler der Datenbank (nicht die fachliche Ablehnung einer Zeile) – die Transaktion ist dann
// abgebrochen.
func fileDBError(err error) bool {
	var le *readings.LowerError
	var re *readings.RiseError
	var ie *readings.InputError
	return err != nil && !errors.As(err, &le) && !errors.As(err, &re) && !errors.As(err, &ie)
}

// fileErrText: Grund einer nicht gespeicherten Zeile.
func fileErrText(err error) string {
	var le *readings.LowerError
	var re *readings.RiseError
	switch {
	case errors.As(err, &le):
		return strings.TrimSuffix(le.Msg, " Zähler getauscht oder zurückgesetzt?") + " Ein Zählertausch wird nicht aus einer Datei eingetragen – bitte von Hand erfassen."
	case errors.As(err, &re):
		return strings.TrimSuffix(re.Msg, " Trotzdem speichern?") + " Nicht gespeichert – bitte von Hand eintragen und bestätigen."
	}
	return readingErrText(err)
}

// ── Seite ────────────────────────────────────────────────────

type readingsFileData struct {
	BaseData
	Scope, ScopePath, TableID, Hash string
	Error                           string
	Shown                           []fileRow
	More                            int
	Plan                            *filePlan
	Done                            bool
	ErrID                           string
	Written                         int
	Rows                            int
	Back                            string
}

func readingsFileScope(r *http.Request) string {
	s := strings.ToLower(strings.TrimSpace(r.FormValue("infra")))
	if s != "" && !bareUUIDRe.MatchString(s) {
		return "invalid"
	}
	return s
}

// readingsFileAllowed: die Seite sehen und benutzen. Je Zeile prüft der Plan die Anlage noch einmal.
func (h *Handler) readingsFileAllowed(r *http.Request, scope string) bool {
	if scope == "invalid" {
		return false
	}
	if scope != "" {
		return h.maySeeReadings(r, scope) && h.mayEnterReadings(r, scope)
	}
	return h.canViewInfra(r) && (h.hasPerm(r, permReadings) || h.hasPerm(r, "infrastructure.edit"))
}

func (h *Handler) readingsFileBase(r *http.Request, scope string) (readingsFileData, bool) {
	d := readingsFileData{BaseData: h.baseData(r, "readings-import", "Messwerte aus Datei", "Messwerte aus Datei"), Scope: scope}
	d.Back = "/infrastructure"
	if scope != "" {
		all, err := h.loadFileInfra(r)
		if err != nil {
			return d, false
		}
		ix := newFileIndex(all, scope)
		x, ok := ix.byID[scope]
		if !ok {
			return d, false
		}
		d.ScopePath = x.Path
		d.Back = "/infrastructure/" + scope + "?tab=readings"
	}
	return d, true
}

func (h *Handler) readingsFileRender(w http.ResponseWriter, d readingsFileData) {
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "readings_import", d)
}

// ReadingsFilePage: GET /readings/import[?infra=] – Vorlage laden und Datei hochladen.
func (h *Handler) ReadingsFilePage(w http.ResponseWriter, r *http.Request) {
	scope := readingsFileScope(r)
	if !h.readingsFileAllowed(r, scope) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d, ok := h.readingsFileBase(r, scope)
	if !ok {
		http.NotFound(w, r)
		return
	}
	h.readingsFileRender(w, d)
}

// ReadingsFileTemplate: GET /readings/import/template[?infra=] – CSV-Vorlage mit zwei Beispielzeilen.
func (h *Handler) ReadingsFileTemplate(w http.ResponseWriter, r *http.Request) {
	scope := readingsFileScope(r)
	if !h.readingsFileAllowed(r, scope) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	path, field := "Halle 1 › Presse 3", "Betriebsstunden"
	if scope != "" {
		d, ok := h.readingsFileBase(r, scope)
		if !ok {
			http.NotFound(w, r)
			return
		}
		path = d.ScopePath
		if cs, err := readings.Configs(r.Context(), h.db, scope, false); err == nil && len(cs) > 0 {
			field = cs[0].Name
		}
	}
	day := time.Now().AddDate(0, 0, -7)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape("Messwerte-Vorlage.csv"))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	defer cw.Flush()
	_ = cw.Write([]string{"Anlage", "Messgröße", "Datum/Zeit", "Wert", "Vermerk"})
	_ = cw.Write(csvSafe([]string{path, field, day.Format("02.01.2006") + " 08:00", "1234,5", "Beispiel – bitte ersetzen"}))
	_ = cw.Write(csvSafe([]string{path, field, day.AddDate(0, 0, 1).Format("02.01.2006") + " 08:00", "1250", ""}))
}

var xlsxNumRe = regexp.MustCompile(`^-?\d+\.\d+([eE][+-]?\d+)?$`)

// xlsxNumbers: Excel speichert Zahlenzellen mit Punkt („12.345“ = zwölf Komma drei vier fünf). Damit die Zahl
// nicht als Tausenderpunkt missverstanden wird, steht sie in der Wertespalte danach mit Komma.
func xlsxNumbers(table [][]string) {
	if len(table) < 2 {
		return
	}
	cols, err := readings.FileColumns(table[0], false)
	if err != nil || cols.Value < 0 {
		return
	}
	for _, row := range table[1:] {
		if cols.Value < len(row) && xlsxNumRe.MatchString(row[cols.Value]) {
			row[cols.Value] = strings.Replace(row[cols.Value], ".", ",", 1)
		}
	}
}

func tableHash(table [][]string) string {
	sum := sha256.New()
	for _, row := range table {
		for _, c := range row {
			_, _ = io.WriteString(sum, c)
			_, _ = sum.Write([]byte{0x1f})
		}
		_, _ = sum.Write([]byte{0x1e})
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// fileShown: fehlerhafte Zeilen zuerst, dann neue, dann vorhandene – höchstens readingsFileShown.
func fileShown(rows []fileRow) ([]fileRow, int) {
	rank := map[string]int{fileBad: 0, fileNew: 1, fileDup: 2}
	out := append([]fileRow(nil), rows...)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Status] < rank[out[j].Status] })
	if len(out) > readingsFileShown {
		return out[:readingsFileShown], len(out) - readingsFileShown
	}
	return out, 0
}

// ReadingsFilePreviewWeb: POST /readings/import/preview – Datei lesen und die Vorschau zeigen.
func (h *Handler) ReadingsFilePreviewWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, readingsFileMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(readingsFileMaxBytes); err != nil {
		h.readingsFileFail(w, r, "Die Datei konnte nicht gelesen werden (höchstens 5 MB).")
		return
	}
	if err := h.constructionGuardForm(r); err != nil { // Anlage im Bau (Projektmodus)
		gateDeny(w, r, msgConstructionLocked, msgConstructionLocked)
		return
	}
	scope := readingsFileScope(r)
	if !h.readingsFileAllowed(r, scope) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		h.readingsFileFail(w, r, "Bitte eine Datei auswählen.")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, readingsFileMaxBytes+1))
	if err != nil || len(data) > readingsFileMaxBytes {
		h.readingsFileFail(w, r, "Die Datei ist zu groß (höchstens 5 MB).")
		return
	}
	table, err := lab.ParseTable(hdr.Filename, data)
	if err != nil {
		h.readingsFileFail(w, r, err.Error())
		return
	}
	// Übernehmen läuft in einer Anfrage (nginx 60 s, Cloudflare 100 s); 5000 Zeilen brauchten unter Last
	// bis zu zwei Minuten. Mehr als readingsFileMaxRows Zeilen bitte in Teilen.
	if len(table)-1 > readingsFileMaxRows {
		h.readingsFileFail(w, r, fmt.Sprintf("Mehr als %d Zeilen – die Datei bitte teilen.", readingsFileMaxRows))
		return
	}
	if ext := strings.ToLower(hdr.Filename); strings.HasSuffix(ext, ".xlsx") || strings.HasSuffix(ext, ".xlsm") {
		xlsxNumbers(table)
	}
	plan, _, err := h.buildFilePlan(r, table, scope)
	if err != nil {
		var ie *readings.InputError
		if errors.As(err, &ie) || strings.HasPrefix(err.Error(), "In der Kopfzeile") {
			h.readingsFileFail(w, r, err.Error())
		} else {
			componentLog("anlagenwerte").Error().Err(err).Msg("datei-import vorschau")
			h.readingsFileFail(w, r, "Die Datei konnte nicht geprüft werden.")
		}
		return
	}
	d, ok := h.readingsFileBase(r, scope)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d.Plan, d.Rows = plan, len(plan.Rows)
	d.Shown, d.More = fileShown(plan.Rows)
	d.Hash = tableHash(table)
	d.TableID = labImports.put(time.Now(), getUser(r).ID, readingsFileOrigin+scope, table)
	h.readingsFileRender(w, d)
}

func (h *Handler) readingsFileFail(w http.ResponseWriter, r *http.Request, msg string) {
	scope := readingsFileScope(r)
	if !h.readingsFileAllowed(r, scope) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	d, ok := h.readingsFileBase(r, scope)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d.Error = msg
	h.readingsFileRender(w, d)
}

// ReadingsFileApplyWeb: POST /readings/import/apply – die Zeilen der Vorschau speichern.
func (h *Handler) ReadingsFileApplyWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		h.readingsFileFail(w, r, "Die Eingabe konnte nicht gelesen werden.")
		return
	}
	scope := readingsFileScope(r)
	if !h.readingsFileAllowed(r, scope) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	tableID := strings.TrimSpace(r.PostFormValue("table_id"))
	uid := getUser(r).ID
	table, entry, took := labImports.take(time.Now(), tableID, uid, readingsFileOrigin+scope)
	if took == labTakeUsed {
		h.readingsFileFail(w, r, "Diese Datei wurde schon übernommen.")
		return
	}
	if took != labTakeOK || len(table) < 2 {
		h.readingsFileFail(w, r, "Die Datei ist nicht mehr da (sie wird nur 30 Minuten gehalten). Bitte noch einmal hochladen.")
		return
	}
	if tableHash(table) != strings.TrimSpace(r.PostFormValue("hash")) {
		labImports.restore(tableID, entry)
		h.readingsFileFail(w, r, "Die Datei stimmt nicht mit der Vorschau überein. Bitte noch einmal hochladen.")
		return
	}
	plan, _, err := h.buildFilePlan(r, table, scope)
	if err != nil { // nichts geschrieben: die Tabelle bleibt für einen neuen Versuch
		labImports.restore(tableID, entry)
		componentLog("anlagenwerte").Error().Err(err).Msg("datei-import prüfen")
		h.readingsFileFail(w, r, "Die Datei konnte nicht geprüft werden.")
		return
	}
	// Älteste Werte zuerst, je Anlage und Messgröße – so gehen auch Nachträge zu einem Zähler.
	order := make([]int, 0, len(plan.Rows))
	for i := range plan.Rows {
		if plan.Rows[i].Status == fileNew {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := plan.Rows[order[a]], plan.Rows[order[b]]
		if x.InfraID != y.InfraID {
			return x.InfraID < y.InfraID
		}
		if x.FieldID != y.FieldID {
			return x.FieldID < y.FieldID
		}
		if !x.At.Equal(y.At) {
			return x.At.Before(y.At)
		}
		return x.Line < y.Line
	})
	last := map[string]string{} // Anlage|Messgröße → zuletzt gespeicherter Eintrag
	var lastKeys []string
	written := 0
	// Die Übernahme läuft auch zu Ende, wenn die Verbindung abbricht.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Minute)
	defer cancel()
	wr := r.WithContext(wctx)
	// Je Zeile ein eigener Sicherungspunkt, immer fileChunk Zeilen in einer Transaktion (sonst bremst das
	// Festschreiben: 5000 Zeilen würden über eine Minute dauern). Scheitert eine Zeile, bleiben die anderen.
	for from := 0; from < len(order); from += fileChunk {
		to := from + fileChunk
		if to > len(order) {
			to = len(order)
		}
		chunk := order[from:to]
		tx, err := h.db.Begin(wctx)
		if err != nil {
			for _, i := range chunk {
				plan.Rows[i].Status, plan.Rows[i].Reason = fileBad, "Nicht gespeichert: Die Datenbank war nicht erreichbar."
			}
			continue
		}
		var done []int
		broken := false
		for _, i := range chunk {
			x := &plan.Rows[i]
			e := readings.Entry{InfraID: x.InfraID, FieldID: x.FieldID, Value: x.Value, MeasuredAt: x.At, By: uid, Source: "import", Note: x.Note, Config: &x.cfg}
			id, dup, err := writeReadingIn(wctx, tx, e, x.cfg)
			if fileDBError(err) {
				broken = true
				break
			}
			switch {
			case err != nil:
				x.Status, x.Reason = fileBad, fileErrText(err)
			case dup:
				x.Status, x.Reason = fileDup, "Gibt es schon: gleicher Wert zur gleichen Zeit."
			default:
				x.readingID = id
				done = append(done, i)
			}
		}
		if broken {
			// Datenbankfehler mitten im Block: nichts davon festschreiben, die Zeilen einzeln noch einmal.
			_ = tx.Rollback(wctx)
			for _, i := range chunk {
				x := &plan.Rows[i]
				x.readingID, x.Status, x.Reason = "", fileNew, ""
			}
			for _, i := range chunk {
				x := &plan.Rows[i]
				e := readings.Entry{InfraID: x.InfraID, FieldID: x.FieldID, Value: x.Value, MeasuredAt: x.At, By: uid, Source: "import", Note: x.Note, Config: &x.cfg}
				id, dup, err := h.writeReadingOnce(wr, e, x.cfg)
				switch {
				case err != nil:
					x.Status, x.Reason = fileBad, fileErrText(err)
				case dup:
					x.Status, x.Reason = fileDup, "Gibt es schon: gleicher Wert zur gleichen Zeit."
				default:
					x.readingID = id
					written++
					k := x.InfraID + "|" + x.FieldID
					if _, ok := last[k]; !ok {
						lastKeys = append(lastKeys, k)
					}
					last[k] = id
				}
			}
			continue
		}
		if err := tx.Commit(wctx); err != nil {
			componentLog("anlagenwerte").Error().Err(err).Msg("datei-import festschreiben")
			_ = tx.Rollback(wctx)
			for _, i := range done {
				x := &plan.Rows[i]
				x.readingID, x.Status, x.Reason = "", fileBad, "Nicht gespeichert: Die Datenbank hat das Speichern abgelehnt."
			}
			continue
		}
		for _, i := range done {
			x := &plan.Rows[i]
			written++
			k := x.InfraID + "|" + x.FieldID
			if _, ok := last[k]; !ok {
				lastKeys = append(lastKeys, k)
			}
			last[k] = x.readingID
		}
	}
	// Ticket und Zählerpläne: einmal je Messgröße mit dem zuletzt gespeicherten Wert der Datei. Das Ticket
	// gibt es nur, wenn dieser Wert auch der jüngste Stand der Messgröße ist (ein später erfasster Wert geht
	// vor); ältere Werte lösen keines aus (siehe afterReadingTicketPart).
	for _, k := range lastKeys {
		h.afterFileReading(wr.Context(), last[k], uid)
	}
	plan.New, plan.Dup, plan.Bad = 0, 0, 0
	for _, x := range plan.Rows {
		switch {
		case x.readingID != "":
			plan.New++
		case x.Status == fileDup:
			plan.Dup++
		default:
			plan.Bad++
		}
	}
	d, ok := h.readingsFileBase(r, scope)
	if !ok {
		http.NotFound(w, r)
		return
	}
	d.Done, d.Plan, d.Written, d.Rows = true, plan, written, len(plan.Rows)
	var bad []fileRow
	for _, x := range plan.Rows {
		if x.Status == fileBad {
			bad = append(bad, x)
		}
	}
	d.Shown, d.More = fileShown(bad)
	if len(bad) > 0 {
		errTable := [][]string{{"Zeile", "Anlage", "Messgröße", "Datum/Zeit", "Wert", "Vermerk", "Grund"}}
		for _, x := range bad {
			cells := csvSafe([]string{x.Anlage, x.Field, x.WhenText, x.Value, x.Note, x.Reason})
			if _, ok := readings.ParseNumber(x.Value); ok {
				cells[3] = x.Value // Zahlen ohne Formelschutz
			}
			errTable = append(errTable, append([]string{fmt.Sprint(x.Line)}, cells...))
		}
		d.ErrID = labImports.put(time.Now(), uid, readingsErrOwner(scope), errTable)
	}
	h.readingsFileRender(w, d)
}

// afterFileReading: wie afterReading, das Ticket aber nur, wenn der Wert auch der jüngste gültige Stand
// der Messgröße ist (ein später erfasster Wert geht vor).
func (h *Handler) afterFileReading(ctx context.Context, readingID, actorID string) {
	x, c, ok := h.afterReadingLoad(ctx, readingID)
	if !ok {
		return
	}
	ticket := false
	if l, err := readings.Last(ctx, h.db, x.InfraID, x.FieldID, ""); err == nil && l != nil && l.ID == x.ID {
		ticket = true
	}
	h.afterReadingTicketPart(ctx, x, c, ticket)
	h.afterReadingPlans(ctx, x, c, actorID)
}

func readingsErrOwner(scope string) string { return readingsFileErrOwner + scope }

// ReadingsFileErrors: GET /readings/import/errors?id=[&infra=] – Fehlerliste der letzten Übernahme als CSV.
func (h *Handler) ReadingsFileErrors(w http.ResponseWriter, r *http.Request) {
	scope := readingsFileScope(r)
	if !h.readingsFileAllowed(r, scope) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	table, ok := labImports.get(time.Now(), strings.TrimSpace(r.URL.Query().Get("id")), getUser(r).ID, readingsErrOwner(scope))
	if !ok {
		http.Error(w, "Die Fehlerliste ist nicht mehr da.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape("Messwerte-Fehlerliste.csv"))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	defer cw.Flush()
	_ = cw.WriteAll(table)
}

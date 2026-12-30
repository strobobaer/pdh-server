package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: schnelle Reihenerfassung (/werkzeuge/reihe). Die vorhandene Liste gibt es nur auf Papier – ein
// gemeinsamer Kopf und je Werkzeug eine Zeile mit eingravierter Nummer, Anfangsstand und Zustand. Gespeichert wird
// alles oder nichts; danach steht die Seite mit demselben Kopf für die nächste Reihe bereit.

const toolingRowMax = 100

type toolingRow struct{ Engraved, Sharp, Run, State, Place, Since, Err string } // Run: bisherige Laufleistung

func (x toolingRow) empty() bool {
	return x.Engraved == "" && x.Place == "" && x.Since == "" && x.Run == "" && (x.Sharp == "" || x.Sharp == "0") && (x.State == "" || x.State == tooling.Stock)
}

type toolingRowData struct {
	toolingDetailData
	Lines      []toolingRow
	Count      string // Werkzeuge ohne eingravierte Nummer
	Duplicates bool   // „trotzdem anlegen“ anbieten
	Labels     string // Etiketten der eben angelegten Werkzeuge
}

// toolingRowKeep: Angaben des Kopfs, die nach dem Speichern stehen bleiben.
var toolingRowKeep = []string{"name", "kind_id", "manufacturer_id", "manufacturer_label", "supplier_id", "supplier_label", "model_text", "dims_text",
	"storage_node_id", "department_id", "purchased_on", "price", "max_sharpenings", "min_size", "notes", "build", "pieces"}

func (h *Handler) toolingRowRender(w http.ResponseWriter, r *http.Request, d toolingRowData, status int) {
	lang := h.requestLang(r)
	d.BaseData = h.baseData(r, "tooling", "Mehrere Werkzeuge anlegen", tr(lang, "Werkzeuge"))
	d.New, d.Once = true, newBookOnce()
	_, places, err := h.toolingSome(r)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeuge laden")
	}
	h.toolingFormOptions(r, &d.toolingDetailData, places)
	d.Places = h.toolingFreePlaces(r, places)
	for len(d.Lines) < 10 {
		d.Lines = append(d.Lines, toolingRow{})
	}
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplAktion, areaStd{None: true}, band)
	h.toolingRenderStatus(w, status, "tooling_row", d)
}

// ToolingRowPage: GET /werkzeuge/reihe.
func (h *Handler) ToolingRowPage(w http.ResponseWriter, r *http.Request) {
	if !h.toolingMay(r, permToolingEdit) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	d := toolingRowData{}
	d.F, d.Msg = url.Values{}, q.Get("msg")
	status := http.StatusOK
	if id := q.Get("neu"); bareUUIDRe.MatchString(id) {
		head, err := h.toolingRowHead(r, id)
		if err != nil {
			componentLog("werkzeuge").Error().Err(err).Msg("angelegte reihe laden")
			d.Err, status = tr(h.requestLang(r), "Die Angaben der letzten Reihe konnten gerade nicht geladen werden. Angelegt ist sie."), http.StatusInternalServerError
		} else if head != nil {
			d.F, d.Labels = head, toolingLabelsURL+"?reihe="+id
		}
	}
	h.toolingRowRender(w, r, d, status)
}

// toolingRowSame: Bedingung über i – alle Werkzeuge, die in einem Zug mit dem Werkzeug aus Platzhalter n angelegt wurden (eine
// Transaktion = derselbe Zeitpunkt und dieselbe Person). So reicht in Adressen eine Kennung statt hundert: Eine lange
// Weiterleitung nimmt ein vorgeschalteter Webserver nicht an.
func toolingRowSame(n int) string {
	return fmt.Sprintf(`(i.created_at, i.created_by) = (SELECT f.created_at, f.created_by FROM tooling_items f WHERE f.id = $%d::uuid)`, n)
}

// toolingRowHead: Angaben des Kopfs aus einem Werkzeug der eben angelegten Reihe. nil = nicht sichtbar oder nicht selbst angelegt.
func (h *Handler) toolingRowHead(r *http.Request, id string) (url.Values, error) {
	sight, err := h.toolingSight(r)
	if err != nil || sight.None() {
		return nil, err
	}
	v := make([]string, len(toolingRowKeep))
	to := make([]any, len(v))
	for i := range v {
		to[i] = &v[i]
	}
	// Reihenfolge wie toolingRowKeep
	err = h.db.QueryRow(r.Context(), `SELECT i.name, i.kind_id::text, COALESCE(i.manufacturer_id::text, ''), COALESCE(m.name, ''), COALESCE(i.supplier_id::text, ''), COALESCE(s.name, ''),
			i.model_text, i.dims_text, COALESCE(i.storage_node_id::text, ''), COALESCE(i.department_id::text, ''), COALESCE(i.purchased_on::text, ''),
			COALESCE(replace(i.price::text, '.', ','), ''), COALESCE(i.max_sharpenings::text, ''), COALESCE(replace(trim_scale(i.min_size)::text, '.', ','), ''), i.notes, i.build, COALESCE(i.pieces::text, '')
		FROM tooling_items i LEFT JOIN business_partners m ON m.id = i.manufacturer_id LEFT JOIN business_partners s ON s.id = i.supplier_id
		WHERE i.id = $2::uuid AND i.created_by = $3::uuid AND `+toolingVisibleSQL("i", 1), sight.Arg(), id, getUser(r).ID).Scan(to...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f := url.Values{}
	for i, k := range toolingRowKeep {
		if v[i] != "" {
			f.Set(k, v[i])
		}
	}
	return f, nil
}

func toolingRowLines(f url.Values) []toolingRow {
	at := func(k string, i int) string {
		if v := f[k]; i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	var out []toolingRow
	for i := range f["r_engraved"] {
		out = append(out, toolingRow{Engraved: at("r_engraved", i), Sharp: at("r_sharp", i), Run: at("r_run", i), State: at("r_state", i), Place: at("r_place", i), Since: at("r_since", i)})
	}
	return out
}

// toolingRowItems baut aus Kopf und Zeilen die Werkzeuge; Fehler stehen an der Zeile. at: Zeile je Werkzeug (-1 = ohne Nummer).
func toolingRowItems(head tooling.NewItem, lines []toolingRow, count int, lang string) (items []tooling.NewItem, at []int, ok bool) {
	ok = true
	engraved, places := map[string]bool{}, map[string]bool{}
	for i := range lines {
		x := &lines[i]
		if x.empty() {
			continue
		}
		n, key := head, strings.ToLower(x.Engraved)
		n.Engraved = x.Engraved
		sharp, err := toolingCount(x.Sharp, "Bisherige Schärfungen")
		if sharp != nil {
			n.StartSharpenings = *sharp
		}
		if err == nil {
			n.StartValue, err = toolingPosNum(x.Run, "Bisherige Laufleistung")
		}
		switch {
		case err != nil:
		case len([]rune(x.Engraved)) > 60:
			err = errors.New("Ein Text ist zu lang.")
		case key != "" && engraved[key]:
			err = errors.New("Diese Nummer steht zweimal in der Reihe.")
		default:
			if err = toolingStart(&n, x.State, x.Place, x.Since); err == nil && n.PlaceID != "" && places[n.PlaceID] {
				err = errors.New("Diese Einsatzstelle steht zweimal in der Reihe.")
			}
		}
		engraved[key], places[n.PlaceID] = true, true
		if err != nil {
			x.Err, ok = toolingErr(lang, err), false
			continue
		}
		items, at = append(items, n), append(at, i)
	}
	for range count {
		n := head
		n.Engraved, n.Status = "", tooling.Stock
		items, at = append(items, n), append(at, -1)
	}
	return items, at, ok
}

// ToolingRowWeb: POST /werkzeuge/reihe.
func (h *Handler) ToolingRowWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, uid := h.requestLang(r), r.Context(), getUser(r).ID
	if !h.toolingMay(r, permToolingEdit) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	d := toolingRowData{Lines: toolingRowLines(f), Count: strings.TrimSpace(f.Get("anzahl"))}
	d.F = f
	fail := func(err error) {
		d.Err, d.ErrField = toolingErr(lang, err), errField(err)
		h.toolingRowRender(w, r, d, http.StatusUnprocessableEntity)
	}
	head, err := toolingMaster(f)
	head.By = uid
	if err != nil {
		fail(err)
		return
	}
	count := 0
	if n, err := toolingCount(d.Count, "Anzahl"); err != nil {
		fail(inField("anzahl", err))
		return
	} else if n != nil {
		count = *n
	}
	tooMany := fmt.Errorf("Höchstens %d Werkzeuge auf einmal.", toolingRowMax)
	if count > toolingRowMax {
		fail(inField("anzahl", tooMany))
		return
	}
	items, at, ok := toolingRowItems(head, d.Lines, count, lang)
	if !ok {
		fail(errors.New("Es wurde nichts gespeichert. Bitte die markierten Zeilen prüfen."))
		return
	}
	if len(items) > toolingRowMax { // leere Zeilen zählen nicht
		fail(tooMany)
		return
	}
	if len(items) == 0 {
		fail(errors.New("Bitte mindestens eine Zeile ausfüllen oder eine Anzahl angeben."))
		return
	}
	basis := toolingBasis{nodes: []string{head.StorageID}}
	for _, n := range items {
		if n.PlaceID != "" {
			basis.places = append(basis.places, n.PlaceID)
		}
	}
	first, last, made := "", "", "" // made: Kennung des ersten Werkzeugs
	sight, err := h.toolingSight(r) // fragt über h.db, deshalb vor der Transaktion
	if err != nil {
		fail(err)
		return
	}
	allowed := func() error { return h.toolingRowCheck(r, items, at, &d) }
	err = h.toolingBook(ctx, toolingOnce(toolingRowOnce, toolingRowPath, uid, f.Get("once")), basis, allowed, func(tx pgx.Tx) error {
		if err := toolingRowTwice(ctx, tx, sight, items, &d, f.Get("doppelt") == "1", lang); err != nil {
			return err
		}
		for i, n := range items {
			id, err := tooling.Create(ctx, tx, n)
			if err != nil {
				if at[i] >= 0 {
					d.Lines[at[i]].Err = toolingErr(lang, err)
				}
				return err
			}
			if err := writeHistory(ctx, tx, toolingRef, id, "create", "", "", "", "Werkzeug angelegt", uid); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT number FROM tooling_items WHERE id = $1::uuid`, id).Scan(&last); err != nil {
				return err
			}
			if first == "" {
				first, made = last, id
			}
		}
		return toolingRowRemember(ctx, tx, uid, f.Get("once"), made)
	})
	if err != nil && !errors.Is(err, errBookDone) {
		fail(err)
		return
	}
	msg := fmt.Sprintf(tr(lang, "%s Werkzeuge angelegt: %s bis %s."), strconv.Itoa(len(items)), first, last)
	if len(items) == 1 {
		msg = fmt.Sprintf(tr(lang, "Werkzeug %s angelegt."), first)
	}
	if err != nil {
		msg = tr(lang, "Diese Reihe ist schon angelegt.")
		// Doppelklick: Der Browser folgt dieser Antwort – auch hier Kopf und „Etiketten drucken“ zeigen
		if made, err = h.toolingRowMade(ctx, uid, f.Get("once")); err != nil {
			componentLog("werkzeuge").Warn().Err(err).Msg("schon angelegte reihe suchen")
		}
	}
	keep := url.Values{"msg": {msg}} // kurz: Kopf und Etiketten holt die Seite über die Kennung
	if made != "" {
		keep.Set("neu", made)
	}
	http.Redirect(w, r, toolingURL+"/reihe?"+keep.Encode(), http.StatusSeeOther)
}

const (
	toolingRowOnce = "tooling-row"
	toolingRowPath = toolingURL + "/reihe"
)

// toolingRowRemember merkt sich das erste Werkzeug der Reihe bei der Einmal-Kennung des Formulars (Pfad in request_once), in derselben
// Transaktion. Der Name genügt nicht: Zwei Reihen heißen oft gleich, und falsche Etiketten kämen auf die Werkzeuge.
func toolingRowRemember(ctx context.Context, tx pgx.Tx, uid, once, made string) error {
	_, err := tx.Exec(ctx, `UPDATE request_once SET path = $2 WHERE token = $1::uuid`, pageOnceToken(toolingRowOnce, uid, once), toolingRowPath+"?neu="+made)
	return err
}

// toolingRowMade: das erste Werkzeug der Reihe, die mit dieser Einmal-Kennung angelegt wurde; "" = nicht vermerkt.
func (h *Handler) toolingRowMade(ctx context.Context, uid, once string) (string, error) {
	var path string
	err := h.db.QueryRow(ctx, `SELECT path FROM request_once WHERE token = $1::uuid`, pageOnceToken(toolingRowOnce, uid, once)).Scan(&path)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	_, id, _ := strings.Cut(path, "?neu=")
	return id, err
}

// toolingRowCheck: Rechte je Werkzeug.
func (h *Handler) toolingRowCheck(r *http.Request, items []tooling.NewItem, at []int, d *toolingRowData) error {
	lang := h.requestLang(r)
	var firstErr error
	checked := map[string]error{}
	for i, n := range items {
		err, known := checked[n.PlaceID] // übrige Angaben sind in jeder Zeile gleich
		if !known {
			err = h.toolingNewAllowed(r, n)
			checked[n.PlaceID] = err
		}
		if err != nil {
			if at[i] >= 0 {
				d.Lines[at[i]].Err = toolingErr(lang, err)
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// toolingEngravedLock: Eine eingravierte Nummer einer Art erfasst immer nur eine Buchung zur selben Zeit; sonst sähe die
// Prüfung auf doppelte Nummern die gleichzeitige Eingabe nicht. Letzte Sperre der Buchung, in fester Reihenfolge.
func toolingEngravedLock(ctx context.Context, tx pgx.Tx, kind string, numbers ...string) error {
	list := make([]string, 0, len(numbers))
	for _, n := range numbers {
		if n != "" {
			list = append(list, strings.ToLower(n))
		}
	}
	slices.Sort(list)
	for _, n := range slices.Compact(list) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('tooling_engraved:' || $1 || ':' || $2, 0))`, strings.ToLower(kind), n); err != nil {
			return err
		}
	}
	return nil
}

// toolingRowTwice sperrt die eingravierten Nummern und sucht schon vergebene derselben Art – nur unter den Werkzeugen, die die
// Person sieht (sight); fremde Nummern verrät die Prüfung nicht. allowTwice: „trotzdem anlegen“.
func toolingRowTwice(ctx context.Context, tx pgx.Tx, sight stockScope, items []tooling.NewItem, d *toolingRowData, allowTwice bool, lang string) error {
	numbers := []string{}
	for _, n := range items {
		if n.Engraved != "" {
			numbers = append(numbers, strings.ToLower(n.Engraved))
		}
	}
	if err := toolingEngravedLock(ctx, tx, items[0].KindID, numbers...); err != nil || allowTwice {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT lower(i.engraved_no) FROM tooling_items i WHERE i.kind_id = $2::uuid AND lower(i.engraved_no) = ANY($3)
		AND i.status <> 'retired' AND `+toolingVisibleSQL("i", 1), sight.Arg(), items[0].KindID, numbers)
	if err != nil {
		return err
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return nil
	}
	has := map[string]bool{}
	for _, s := range found {
		has[s] = true
	}
	for i := range d.Lines {
		if has[strings.ToLower(d.Lines[i].Engraved)] {
			d.Lines[i].Err = tr(lang, "Diese eingravierte Nummer gibt es bei dieser Art schon.")
		}
	}
	d.Duplicates = true
	return errors.New("Es wurde nichts gespeichert. Mindestens eine eingravierte Nummer gibt es schon.")
}

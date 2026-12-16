package extsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"pdh/internal/core/actionnote"
	"pdh/internal/core/feedtext"
)

// Rückmeldung ins Fremdsystem (0.82.109, Entwurf Teil A): Wer im PDH einen
// verknüpften Vorgang beendet, beendet ihn auch im Fremdsystem; Maßnahmen gehen
// als Kommentar hinaus. Hier stehen die Angaben des Schritts „Rückmeldung“ und
// ihre Prüfung. Die Einträge der Warteliste (KindClose, KindReopen und
// Maßnahmen als KindComment) entstehen allein durch die Auslöser der Migration 253.

// Feedback sind die Angaben des Schritts „Rückmeldung“ am Profil
// (sync_profiles.feedback). close und actions lesen auch die Auslöser.
type Feedback struct {
	Close      bool    `json:"close"`                 // Beenden zurückmelden
	DoneColumn string  `json:"done_column,omitempty"` // Erledigt; leer = nicht schreiben
	DoneValue  string  `json:"done_value,omitempty"`  // Wert für erledigt
	OpenValue  string  `json:"open_value,omitempty"`  // Wert für offen
	EndColumn  string  `json:"end_column,omitempty"`  // Beendet am; leer = nicht schreiben
	ByColumn   string  `json:"by_column,omitempty"`   // Beendet von; leer = nicht schreiben
	Only       RowRule `json:"only"`                  // Nur wenn … (leer = immer)
	Actions    bool    `json:"actions"`               // Maßnahmen als Kommentar übertragen
}

// CloseState hält an der Verknüpfung fest, was die Rückmeldung in die Fremdzeile
// geschrieben hat (sync_links.close_state, nil = nie zurückgemeldet).
type CloseState struct {
	Phase  string            `json:"phase"`   // "sending" (vor dem Befehl) | "written"
	Values map[string]string `json:"values"`  // Fremdspalte → geschriebener Wert in Textform
	EndOwn bool              `json:"end_own"` // „Beendet am“ hat das PDH geschrieben
	ItemID int64             `json:"item_id"` // Eintrag der Warteliste
	// Comment: nur im Stand „sending“ – der Lösungskommentar zu genau diesem Abschluss. Ist
	// der Vorgang inzwischen wieder geöffnet und neu beendet, beschreibt er trotzdem das, was
	// dieser Versuch vielleicht schon geschrieben hat.
	Comment *CommentPayload `json:"comment,omitempty"`
}

// Active sagt, ob die Rückmeldung eingeschaltet ist (Beenden oder Maßnahmen).
func (f *Feedback) Active() bool { return f != nil && (f.Close || f.Actions) }

// Columns liefert die Spalten der Fremdzeile, die das Beenden liest: Erledigt,
// Beendet am, Beendet von und die Spalten aus „Nur wenn …“, ohne doppelte.
func (f *Feedback) Columns() []string {
	if f == nil {
		return nil
	}
	var out []string
	for _, c := range append([]string{f.DoneColumn, f.EndColumn, f.ByColumn}, f.Only.Columns()...) {
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// normalized: die Angaben, wie sie gespeichert werden (Namen und Werte ohne
// Leerzeichen am Rand, Bedingung ohne leere Gruppen). nil bleibt nil.
func (f *Feedback) normalized() *Feedback {
	if f == nil {
		return nil
	}
	n := *f
	for _, s := range []*string{&n.DoneColumn, &n.DoneValue, &n.OpenValue, &n.EndColumn, &n.ByColumn} {
		*s = strings.TrimSpace(*s)
	}
	n.Only = f.Only.Normalize()
	return &n
}

// marshalFeedback liefert die Angaben für die Spalte feedback (nil = nie gespeichert).
func marshalFeedback(f *Feedback) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	return json.Marshal(f.normalized())
}

// parseFeedback liest die Spalte feedback. Unlesbares ist ein Fehler: als „nie
// gespeichert“ gelesen ginge es beim nächsten Speichern des Profils still verloren.
func parseFeedback(b []byte) (*Feedback, error) {
	if len(b) == 0 || string(b) == "null" {
		return nil, nil
	}
	var f Feedback
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("rückmeldung: %w", err)
	}
	return f.normalized(), nil
}

// parseCloseState liest die Spalte close_state (NULL = nie zurückgemeldet).
func parseCloseState(b []byte) (*CloseState, error) {
	if len(b) == 0 || string(b) == "null" {
		return nil, nil
	}
	var st CloseState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("rückmeldung der verknüpfung: %w", err)
	}
	return &st, nil
}

// KeepResolving übernimmt die Spalte für „Lösung“ aus den bisherigen Angaben old,
// solange es dieselbe Kommentartabelle ist – für Wege, die die Kommentartabelle neu
// aufbauen und diese Spalte nicht kennen.
func (ct *CommentTable) KeepResolving(old *CommentTable) {
	if ct != nil && old != nil && ct.ResolvingColumn == "" &&
		strings.EqualFold(ct.Schema, old.Schema) && strings.EqualFold(ct.Table, old.Table) {
		ct.ResolvingColumn = old.ResolvingColumn
	}
}

// SavedCommentTable liefert die Kommentartabelle, wie sie gespeichert wird: Die Spalte für
// „Lösung“ gehört zum Schritt „Rückmeldung“. Ist er nie gespeichert, fällt sie weg –
// gespeichert, im Fingerabdruck, in Vorlage und Prüfung bleibt dann alles wie vor 0.82.109.
// Ist er gespeichert, aber ausgeschaltet, bleibt sie für das Wiedereinschalten stehen.
// Liefert eine Kopie, wenn etwas wegfällt; nil bleibt nil.
func (p *Profile) SavedCommentTable() *CommentTable {
	if p.Feedback != nil {
		return p.CommentTable
	}
	return withoutResolving(p.CommentTable)
}

// EffectiveCommentTable liefert die Kommentartabelle, wie sie beim Schreiben ins
// Fremdsystem gilt – dieselbe wie gespeichert (SavedCommentTable): Schritt „Rückmeldung“
// nie gespeichert: ohne Spalte für „Lösung“, der Befehl wie vor 0.82.109. Gespeichert,
// auch ausgeschaltet: Gewöhnliche Kommentare schreiben weiter „nein“ in die Spalte –
// Ausschalten schaltet nur die Rückmeldung aus (Anwender 05.12.2026), Kommentare dürfen
// danach nicht an einer Pflichtspalte des Fremdsystems scheitern. Lösungskommentare
// („ja“) gehen bei ausgeschalteter Rückmeldung nie hinaus (Outbound.comment).
func (p *Profile) EffectiveCommentTable() *CommentTable {
	if p.CommentTable != nil && p.CommentTable.ReadOnly {
		return nil // nur zum Lesen: es geht nichts hinaus
	}
	return p.SavedCommentTable()
}

// withoutResolving: Kopie ohne Spalte für „Lösung“ (nil und ohne Spalte unverändert).
func withoutResolving(ct *CommentTable) *CommentTable {
	if ct == nil || ct.ResolvingColumn == "" {
		return ct
	}
	c := *ct
	c.ResolvingColumn = ""
	return &c
}

// feedbackOnlyOff: Die neuen Angaben schalten eine eingeschaltete Rückmeldung nur aus –
// alles andere ist gleich. Dann bleibt der Zustand des Profils (Anwender 05.12.2026:
// „rückmeldung ausschalten schaltet nur die rückmeldung aus“).
func FeedbackOnlyOff(old, cur *Feedback) bool { return feedbackOnlyOff(old, cur) }

func feedbackOnlyOff(old, cur *Feedback) bool {
	if !old.Active() || cur == nil || cur.Active() {
		return false
	}
	off := *old
	off.Close, off.Actions = false, false
	a, errA := marshalFeedback(&off)
	b, errB := marshalFeedback(cur)
	return errA == nil && errB == nil && string(a) == string(b)
}

// isBitColumn: Ja/Nein-Spalte.
func isBitColumn(c *Column) bool { return strings.EqualFold(c.Type, "bit") }

// isNumberColumn: Zahlenspalte (ohne rowversion und Ja/Nein).
func isNumberColumn(c *Column) bool {
	switch strings.ToLower(c.Type) {
	case "tinyint", "smallint", "int", "bigint", "decimal", "numeric", "float", "real", "money", "smallmoney":
		return !c.IsRowVersion
	}
	return false
}

// isClockColumn: Datums- oder Zeitspalte, mit oder ohne Zone. CheckFeedback kennt
// keinen Dialekt; maßgeblich sind die Typen, die auch als Zeitstempel taugen.
func isClockColumn(c *Column) bool {
	_, ok := tsCast(c.Type)
	return ok && !c.IsRowVersion
}

// bitValue liest einen Wert für eine Ja/Nein-Spalte: nur 1, 0, true und false.
func bitValue(s string) (val, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true":
		return true, true
	case "0", "false":
		return false, true
	}
	return false, false
}

// CheckFeedback prüft die Rückmeldung des Profils gegen den gelesenen Aufbau t der
// Meldungstabelle. Nie gespeichert oder ganz ausgeschaltet: keine Befunde – der
// Schritt lässt sich immer abschalten. Die Spalten zählen nur, wenn „Beenden
// zurückmelden“ eingeschaltet ist.
func CheckFeedback(t *TableInfo, p *Profile, maps []FieldMap, allowWrite bool) []RunError {
	return checkFeedback(t, p, maps, allowWrite, true)
}

// checkFeedback wie CheckFeedback; mit comments = false bleibt die Kommentartabelle
// außen vor (Maßnahmen ohne Kommentartabelle): Die richtet ihr eigener Reiter ein, und
// Zuordnungen sollen sich davor speichern lassen. Der Schreibversuch prüft sie mit.
func checkFeedback(t *TableInfo, p *Profile, maps []FieldMap, allowWrite, comments bool) []RunError {
	if p == nil || !p.Feedback.Active() {
		return nil
	}
	if t == nil {
		return []RunError{{Message: "Rückmeldung: Aufbau der Tabelle ist nicht gelesen"}}
	}
	if !allowWrite {
		return []RunError{{Message: "Rückmeldung: Schreiben ist an der Verbindung nicht erlaubt"}}
	}
	var errs []RunError
	bad := func(format string, args ...any) {
		errs = append(errs, RunError{Message: "Rückmeldung: " + fmt.Sprintf(format, args...)})
	}
	f := p.Feedback.normalized()
	if f.Close {
		checkFeedbackColumns(t, p, f, maps, bad)
	}
	if comments && f.Actions && (p.CommentTable == nil || p.CommentTable.Table == "") {
		bad("Maßnahmen brauchen eine Kommentartabelle")
	}
	if ct := p.CommentTable; ct != nil && ct.ReadOnly && (f.Actions || f.Close && ct.ResolvingColumn != "") {
		bad("Die Kommentartabelle ist nur zum Lesen gespeichert – bitte den Schritt „Kommentare“ neu speichern")
	}
	return errs
}

func checkFeedbackColumns(t *TableInfo, p *Profile, f *Feedback, maps []FieldMap, bad func(string, ...any)) {
	for _, col := range f.Columns() {
		if c, ok := findColumn(t, col); !ok {
			bad("Spalte ‚%s‘ gibt es in ‚%s.%s‘ nicht", col, t.Schema, t.Name)
		} else if !comparableColumn(c) {
			// Das bedingte Schreiben vergleicht jede dieser Spalten (auch die aus „Nur wenn …“).
			bad("Die Spalte „%s“ (Typ %s) lässt sich nicht vergleichen – bitte eine andere Spalte wählen", col, c.Type)
		}
	}
	// Die Spalten, die geschrieben werden (die der Bedingung werden nur gelesen).
	written := map[string]bool{}
	for _, col := range []string{f.DoneColumn, f.EndColumn, f.ByColumn} {
		if col == "" {
			continue
		}
		if written[col] {
			bad("Spalte ‚%s‘ ist doppelt gewählt", col)
			continue
		}
		written[col] = true
		if OutLockReason(t, p, col, true) != "" {
			bad("Spalte ‚%s‘ ist Schlüssel, berechnet oder Identität", col)
		}
		if slices.ContainsFunc(maps, func(m FieldMap) bool {
			return m.ForeignColumn == col && (m.Direction == DirOut || m.Direction == DirBoth)
		}) {
			bad("Spalte ‚%s‘ geht schon über die Zuordnungen hinaus", col)
		}
	}
	if len(written) == 0 {
		bad("wähle mindestens eine Spalte für Erledigt, Beendet am oder Beendet von")
	}
	if f.DoneColumn != "" {
		checkFeedbackValues(t, f, bad)
	}
	if c, ok := findColumn(t, f.EndColumn); ok && !isClockColumn(c) {
		bad("‚Beendet am‘ braucht eine Datums- oder Zeitspalte")
	}
	if c, ok := findColumn(t, f.ByColumn); ok && !isTextColumn(c) && OutLockReason(t, p, f.ByColumn, true) == "" {
		bad("‚Beendet von‘ braucht eine Textspalte")
	}
	if err := f.Only.Validate(nil, nil); err != nil {
		bad("‚Nur wenn …‘ – %v", err)
	}
}

// checkFeedbackValues: Werte für erledigt und offen. Eine Ja/Nein-Spalte braucht
// beide, eine Zahlenspalte zwei Zahlen („offen“ nur dann leer, wenn die Spalte NULL
// erlaubt), sonst darf „offen“ leer sein.
func checkFeedbackValues(t *TableInfo, f *Feedback, bad func(string, ...any)) {
	if f.DoneValue == "" {
		bad("Wert für erledigt fehlt")
		return
	}
	same := strings.EqualFold(f.DoneValue, f.OpenValue)
	if c, ok := findColumn(t, f.DoneColumn); ok {
		switch {
		case isBitColumn(c):
			done, ok1 := bitValue(f.DoneValue)
			open, ok2 := bitValue(f.OpenValue)
			if !ok1 || !ok2 {
				bad("Ja/Nein-Spalte ‚%s‘ nimmt nur 1, 0, true oder false", f.DoneColumn)
				return
			}
			same = done == open
		case isNumberColumn(c):
			done, ok1 := numberValue(f.DoneValue)
			open, ok2 := numberValue(f.OpenValue)
			if !ok1 {
				bad("Wert für erledigt ‚%s‘ ist keine Zahl – Spalte ‚%s‘ nimmt nur Zahlen", f.DoneValue, f.DoneColumn)
			}
			switch {
			case f.OpenValue == "" && !c.Nullable:
				bad("Wert für offen fehlt – Spalte ‚%s‘ erlaubt keinen leeren Wert", f.DoneColumn)
				return
			case f.OpenValue != "" && !ok2:
				bad("Wert für offen ‚%s‘ ist keine Zahl – Spalte ‚%s‘ nimmt nur Zahlen", f.OpenValue, f.DoneColumn)
			}
			if !ok1 || f.OpenValue != "" && !ok2 {
				return
			}
			same = f.OpenValue != "" && done == open
		}
	}
	if same {
		bad("Wert für erledigt und Wert für offen sind gleich")
	}
}

// numberValue liest eine Zahl für eine Zahlenspalte: Dezimalschreibweise, nie NaN, unendlich
// oder Hexadezimal (strconv nähme sie an, die Fremdspalte nicht).
func numberValue(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	x, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || strings.ContainsAny(s, "xX_") {
		return 0, false
	}
	return x, true
}

// isTextColumn: Spalte, die Text aufnimmt (auch lange Texte).
func isTextColumn(c *Column) bool {
	switch strings.ToLower(c.Type) {
	case "char", "varchar", "nchar", "nvarchar", "text", "ntext", "sysname":
		return true
	}
	return false
}

// FeedbackActor ist, wer den Vorgang beendet hat. Name leer: „PDH“.
type FeedbackActor struct{ UserID, Name string }

// FeedbackRecord sind die Angaben des PDH-Vorgangs für das Beenden.
type FeedbackRecord struct {
	Closed     bool
	Seen       time.Time // closed_seen_at: wann im PDH erledigt (Kennzeichen des Abschlusses)
	ClosedAt   time.Time // resolved_at bzw. ended_at
	Resolution string    // Ticket/Störung: resolution, Rüstzeit/Stillstand: note
	Actor      FeedbackActor
	System     bool // vom Systembenutzer des Abgleichs oder automatisch beendet
}

// ClosePlan sagt, was beim Beenden in die Fremdzeile geschrieben wird.
type ClosePlan struct {
	Skip   string            // Grund, wenn nichts zu schreiben ist: "condition" | "already" | ""
	Own    bool              // Fremdzeile trägt schon unsere Werte aus Phase "sending"
	Set    map[string]any    // für Dialect.UpdateRow
	Text   map[string]string // dieselben Werte in Textform für close_state
	EndOwn bool              // „Beendet am“ schreibt das PDH
}

// feedbackColumns liest die Spalten der Rückmeldung aus dem Aufbau; fehlt eine,
// ist es ein Fehler (nie eine Teiländerung).
func feedbackColumns(f *Feedback, t *TableInfo) (map[string]*Column, error) {
	out := map[string]*Column{}
	if t == nil {
		return nil, errors.New("Rückmeldung: Aufbau der Tabelle ist nicht gelesen")
	}
	for _, name := range []string{f.DoneColumn, f.EndColumn, f.ByColumn} {
		if name == "" {
			continue
		}
		c, ok := findColumn(t, name)
		if !ok {
			return nil, fmt.Errorf("Rückmeldung: Spalte ‚%s‘ gibt es in ‚%s.%s‘ nicht", name, t.Schema, t.Name)
		}
		out[name] = c
	}
	return out, nil
}

// wholeRow prüft, dass die gelesene Zeile alle Spalten der Rückmeldung trägt. Eine
// fehlende Spalte ist nie „leer“: sonst schriebe das PDH über fremde Angaben.
func wholeRow(f *Feedback, row map[string]any) error {
	for _, col := range f.Columns() {
		if _, ok := row[col]; !ok {
			return fmt.Errorf("Rückmeldung: Spalte ‚%s‘ fehlt in der gelesenen Zeile", col)
		}
	}
	return nil
}

// typedValue wandelt den Text eines Werts in den Typ der Spalte.
func typedValue(c *Column, s string) any {
	switch {
	case isBitColumn(c):
		if b, ok := bitValue(s); ok {
			return b
		}
	case isNumberColumn(c):
		if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return n
		}
		if x, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return x
		}
	}
	return s
}

// cellIs sagt, ob die Zelle den Wert in Textform trägt: Ja/Nein und Zahlen nach
// dem Wert, Zeiten nach dem Zeitpunkt, sonst Text ohne Groß/Klein.
func cellIs(c *Column, cell any, text string) bool {
	got := foreignText(cell)
	text = strings.TrimSpace(text)
	if strings.EqualFold(got, text) {
		return true
	}
	switch {
	case isBitColumn(c):
		a, ok1 := bitValue(got)
		b, ok2 := bitValue(text)
		return ok1 && ok2 && a == b
	case isNumberColumn(c):
		a, err1 := strconv.ParseFloat(got, 64)
		b, err2 := strconv.ParseFloat(text, 64)
		return err1 == nil && err2 == nil && a == b
	case isClockColumn(c):
		a, ok1 := parseTime(got)
		b, ok2 := parseTime(text)
		return ok1 && ok2 && a.Equal(b)
	}
	return false
}

// ownRow: Die Zeile trägt alle Werte, die der Stand st als geschrieben bzw. zu schreiben
// festhält (so, wie die Spalten sie ablegen). Ohne Werte nie.
func ownRow(t *TableInfo, row map[string]any, st *CloseState) bool {
	if st == nil || len(st.Values) == 0 {
		return false
	}
	for col, text := range st.Values {
		c, ok := findColumn(t, col)
		if !ok || !cellIs(c, row[col], text) {
			return false
		}
	}
	return true
}

// cellEmpty: die Zelle ist leer (NULL oder nur Leerraum).
func cellEmpty(cell any) bool { return foreignText(cell) == "" }

// PlanClose plant das Beenden einer Fremdzeile. row ist die gelesene Zeile
// (Fremdspalte → Wert), st der Stand der Verknüpfung (nil = nie zurückgemeldet).
// Ändert row und st nie. Fehlt eine Spalte im Aufbau oder in der Zeile, ist das ein
// Fehler – ebenso ein fehlender Zeitpunkt, wenn „Beendet am“ gewählt ist.
func PlanClose(f *Feedback, t *TableInfo, d Dialect, row map[string]any, rec FeedbackRecord, st *CloseState, loc *time.Location) (ClosePlan, error) {
	if f == nil {
		return ClosePlan{}, errors.New("Rückmeldung: nicht eingerichtet")
	}
	cols, err := feedbackColumns(f, t)
	if err != nil {
		return ClosePlan{}, err
	}
	if err := wholeRow(f, row); err != nil {
		return ClosePlan{}, err
	}
	// Stand „sending“: der Befehl ging vielleicht schon hinaus. Trägt die Zeile
	// alle Werte, die wir schreiben wollten, ist sie unser.
	if st != nil && st.Phase == closeSending && ownRow(t, row, st) {
		return ClosePlan{Own: true, EndOwn: st.EndOwn, Set: map[string]any{}, Text: map[string]string{}}, nil
	}
	if only := f.Only.Normalize(); len(only.Any) > 0 {
		if ok, _ := only.Match(row); !ok {
			return ClosePlan{Skip: "condition"}, nil
		}
	}
	switch {
	case f.DoneColumn != "":
		if cellIs(cols[f.DoneColumn], row[f.DoneColumn], f.DoneValue) {
			return ClosePlan{Skip: "already"}, nil
		}
	case f.EndColumn != "":
		if !cellEmpty(row[f.EndColumn]) {
			return ClosePlan{Skip: "already"}, nil
		}
	case f.ByColumn != "":
		if !cellEmpty(row[f.ByColumn]) {
			return ClosePlan{Skip: "already"}, nil
		}
	}
	if f.EndColumn != "" && rec.ClosedAt.IsZero() {
		return ClosePlan{}, errors.New("Rückmeldung: Zeitpunkt der Erledigung fehlt")
	}
	pl := ClosePlan{Set: map[string]any{}, Text: map[string]string{}}
	put := func(col string, v any) {
		pl.Set[col] = v
		pl.Text[col] = foreignText(v)
	}
	if f.DoneColumn != "" {
		put(f.DoneColumn, typedValue(cols[f.DoneColumn], f.DoneValue))
	}
	if f.ByColumn != "" {
		name := strings.TrimSpace(rec.Actor.Name)
		if name == "" {
			name = "PDH"
		}
		put(f.ByColumn, truncateFor(d, t, f.ByColumn, name))
	}
	if f.EndColumn != "" && cellEmpty(row[f.EndColumn]) {
		if loc == nil {
			loc = time.UTC
		}
		tm := rec.ClosedAt.Truncate(time.Second)
		if strings.EqualFold(cols[f.EndColumn].Type, "smalldatetime") {
			tm = rec.ClosedAt.Round(time.Minute)
		}
		put(f.EndColumn, foreignTime(t, f.EndColumn, d, tm, loc))
		pl.EndOwn = true
	}
	if len(pl.Set) == 0 {
		return ClosePlan{Skip: "already"}, nil
	}
	return pl, nil
}

// PlanReopen plant das Wiederöffnen: setzt zurück, was die Rückmeldung geschrieben
// hat. nil, wenn das PDH nie beendet hat oder in einer Spalte inzwischen etwas
// anderes steht (dann hat dort jemand weitergearbeitet – die Zeile bleibt
// unberührt). Ändert row und st nie.
//
// Hat das PDH eine Spalte geschrieben, die es nicht mehr gibt oder die inzwischen
// nicht mehr gewählt ist, ist das ein Fehler: Eine halbe Rücknahme ließe die
// Fremdzeile in einem Zustand zurück, den dort niemand gewollt hat.
func PlanReopen(f *Feedback, t *TableInfo, d Dialect, row map[string]any, st *CloseState) (set map[string]any, err error) {
	if f == nil {
		return nil, errors.New("Rückmeldung: nicht eingerichtet")
	}
	cols, err := feedbackColumns(f, t)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return nil, nil
	}
	if err := wholeRow(f, row); err != nil {
		return nil, err
	}
	for _, col := range slices.Sorted(maps.Keys(st.Values)) {
		if _, ok := findColumn(t, col); !ok {
			return nil, fmt.Errorf("Rückmeldung: Spalte ‚%s‘ gibt es in ‚%s.%s‘ nicht", col, t.Schema, t.Name)
		}
		if _, ok := cols[col]; !ok {
			return nil, fmt.Errorf("Rückmeldung: Spalte ‚%s‘ hat das PDH beim Beenden geschrieben, sie ist aber nicht mehr für Erledigt, Beendet am oder Beendet von gewählt", col)
		}
	}
	for col, text := range st.Values {
		if !cellIs(cols[col], row[col], text) {
			return nil, nil
		}
	}
	nothing := func(c *Column) any {
		if c.Nullable {
			return nil
		}
		return ""
	}
	set = map[string]any{}
	if _, ok := st.Values[f.DoneColumn]; ok && f.DoneColumn != "" {
		c := cols[f.DoneColumn]
		if f.OpenValue == "" && !isBitColumn(c) {
			set[f.DoneColumn] = nothing(c)
		} else {
			set[f.DoneColumn] = typedValue(c, f.OpenValue)
		}
	}
	if _, ok := st.Values[f.ByColumn]; ok && f.ByColumn != "" {
		set[f.ByColumn] = nothing(cols[f.ByColumn])
	}
	if _, ok := st.Values[f.EndColumn]; ok && f.EndColumn != "" && st.EndOwn {
		set[f.EndColumn] = nothing(cols[f.EndColumn])
	}
	if len(set) == 0 {
		return nil, nil
	}
	return set, nil
}

// foldsInto sagt, ob die Maßnahme schon in einem Eintrag der Lösung steckt (dann geht nur
// der Lösungskommentar hinaus): die Lösung beginnt mit der Maßnahme (nur an einer
// Wortgrenze – „Ok“ steckt nicht in „Okular getauscht“), oder die Maßnahme ist die
// Lösung, eine Leerzeile und nur das, was der Fertigstellen-Assistent anhängt (Hinweis vom
// Terminal, „Beteiligt: …“; actionnote). Leerraum und Zeilenumbrüche zählen sonst nicht.
// Jeder andere Zusatz ist eigene Arbeit und nicht gefaltet.
func foldsInto(action, resolution string) bool {
	norm := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	a, r := norm(action), norm(resolution)
	if a == "" || r == "" {
		return false
	}
	if rest, ok := strings.CutPrefix(r, a); ok && wordBoundary(a, rest) {
		return true
	}
	// An jeder Leerzeile: Ist alles davor die Lösung, muss der Rest der Zusatz sein.
	lines := strings.Split(strings.ReplaceAll(action, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if i > 0 && strings.TrimSpace(line) == "" && norm(strings.Join(lines[:i], " ")) == r {
			return actionnote.IsAddition(strings.Join(lines[i:], "\n"))
		}
	}
	return false
}

// foldsIntoClose sagt, ob die Maßnahme schon im Lösungskommentar resolution steckt. Er trägt
// den ganzen Lösungsverlauf; zu diesem Abschluss gehören davon der letzte Eintrag und jeder,
// den der vorige Lösungskommentar prev noch nicht enthielt ("" = es gab keinen). Ein früher
// gemeldeter Eintrag mit demselben Text schluckt eine neue Maßnahme nicht.
func foldsIntoClose(action, resolution, prev string) bool {
	old := map[string]bool{}
	for _, e := range feedtext.Entries(prev) {
		old[e] = true
	}
	entries := feedtext.Entries(resolution)
	for i, e := range entries {
		if (i == len(entries)-1 || !old[e]) && foldsInto(action, feedtext.Body(e)) {
			return true
		}
	}
	return false
}

// wordBoundary: zwischen before und after endet ein Wort (after leer zählt mit).
func wordBoundary(before, after string) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }
	last, _ := utf8.DecodeLastRuneInString(before)
	next, _ := utf8.DecodeRuneInString(after)
	return after == "" || !word(last) || !word(next)
}

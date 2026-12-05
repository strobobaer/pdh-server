package extsync

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Rückmeldung ins Fremdsystem (0.82.107, Entwurf Teil A): Wer im PDH einen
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
	if p == nil || !p.Feedback.Active() {
		return nil
	}
	if t == nil {
		return []RunError{{Message: "Aufbau der Tabelle ist nicht gelesen"}}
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
	if f.Actions && (p.CommentTable == nil || p.CommentTable.Table == "") {
		bad("Maßnahmen brauchen eine Kommentartabelle")
	}
	return errs
}

func checkFeedbackColumns(t *TableInfo, p *Profile, f *Feedback, maps []FieldMap, bad func(string, ...any)) {
	for _, col := range f.Columns() {
		if _, ok := findColumn(t, col); !ok {
			bad("Spalte ‚%s‘ gibt es in ‚%s.%s‘ nicht", col, t.Schema, t.Name)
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
	if err := f.Only.Validate(nil, nil); err != nil {
		bad("‚Nur wenn …‘ – %v", err)
	}
}

// checkFeedbackValues: Werte für erledigt und offen. Eine Ja/Nein-Spalte braucht
// beide, sonst darf „offen“ leer sein.
func checkFeedbackValues(t *TableInfo, f *Feedback, bad func(string, ...any)) {
	if f.DoneValue == "" {
		bad("Wert für erledigt fehlt")
		return
	}
	same := strings.EqualFold(f.DoneValue, f.OpenValue)
	if c, ok := findColumn(t, f.DoneColumn); ok && isBitColumn(c) {
		done, ok1 := bitValue(f.DoneValue)
		open, ok2 := bitValue(f.OpenValue)
		if !ok1 || !ok2 {
			bad("Ja/Nein-Spalte ‚%s‘ nimmt nur 1, 0, true oder false", f.DoneColumn)
			return
		}
		same = done == open
	}
	if same {
		bad("Wert für erledigt und Wert für offen sind gleich")
	}
}

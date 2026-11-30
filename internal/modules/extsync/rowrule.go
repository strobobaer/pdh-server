package extsync

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Störungsregel (Entwurf 3.2, Anwender 26.11.2026: „Störung oder Ticket wird
// anhand des Grundes und der True/False-Markierung erkannt, es sollen
// Mehrfachauswahlen möglich sein, als boolesche Verknüpfung.“)
//
// Eine Regel besteht aus Gruppen. Die Bedingungen EINER Gruppe gelten mit UND,
// die Gruppen untereinander mit ODER. Trifft eine Gruppe zu, wird die Zeile eine
// Störmeldung, sonst ein Ticket. Damit lässt sich jede boolesche Verknüpfung
// ohne Klammern eingeben (disjunktive Normalform).

// Prüfungen einer Bedingung.
const (
	RuleTrue     = "true"      // ist wahr (1, true, ja, wahr, x)
	RuleFalse    = "false"     // ist falsch (0, false, nein, falsch)
	RuleIn       = "in"        // ist eins von {…}
	RuleNotIn    = "not_in"    // ist keins von {…}
	RuleEmpty    = "empty"     // ist leer
	RuleNotEmpty = "not_empty" // ist nicht leer
)

// Grenzen der Regel (Eingabe in der Oberfläche, Größe in der Datenbank).
const (
	RuleMaxGroups = 5
	RuleMaxConds  = 5
	RuleMaxValues = 100
	RuleMaxValLen = 200
)

// RuleOps sind die Prüfungen in der Reihenfolge der Auswahl, mit Anzeigetext.
var RuleOps = []struct{ Value, Label string }{
	{RuleTrue, "ist wahr"},
	{RuleFalse, "ist falsch"},
	{RuleIn, "ist eins von"},
	{RuleNotIn, "ist keins von"},
	{RuleEmpty, "ist leer"},
	{RuleNotEmpty, "ist nicht leer"},
}

// RuleOpLabel liefert den Anzeigetext einer Prüfung.
func RuleOpLabel(op string) string {
	for _, o := range RuleOps {
		if o.Value == op {
			return o.Label
		}
	}
	return op
}

// RuleOpNeedsValues sagt, ob die Prüfung eine Werteliste braucht.
func RuleOpNeedsValues(op string) bool { return op == RuleIn || op == RuleNotIn }

// RuleCond ist eine Bedingung: Spalte der Quelle oder virtuelle Spalte einer
// Nachschlagetabelle (Lookup.FieldKey), Prüfung und – bei „eins von“ – Werte.
type RuleCond struct {
	Column string   `json:"col"`
	Op     string   `json:"op"`
	Values []string `json:"vals,omitempty"`
}

// RuleGroup: alle Bedingungen müssen zutreffen (UND).
type RuleGroup struct {
	All []RuleCond `json:"all"`
}

// RowRule: eine der Gruppen muss zutreffen (ODER). Leer = kein Ziel je Zeile.
type RowRule struct {
	Any []RuleGroup `json:"any"`
}

// Empty sagt, ob die Regel keine Bedingung hat.
func (r RowRule) Empty() bool {
	for _, g := range r.Any {
		if len(g.All) > 0 {
			return false
		}
	}
	return true
}

// Match prüft die Zeile. group ist die Nummer der ersten zutreffenden Gruppe
// (ab 1), 0 wenn keine zutrifft.
func (r RowRule) Match(row map[string]any) (ok bool, group int) {
	n := 0
	for _, g := range r.Any {
		if len(g.All) == 0 {
			continue
		}
		n++
		all := true
		for _, c := range g.All {
			if !c.match(row) {
				all = false
				break
			}
		}
		if all {
			return true, n
		}
	}
	return false, 0
}

func (c RuleCond) match(row map[string]any) bool {
	got := strings.ToLower(strings.TrimSpace(foreignText(row[c.Column])))
	switch c.Op {
	case RuleTrue:
		return containsStr(flagTrueWords, got)
	case RuleFalse:
		return containsStr(flagFalseWords, got)
	case RuleEmpty:
		return got == ""
	case RuleNotEmpty:
		return got != ""
	case RuleIn, RuleNotIn:
		// Reiner Textvergleich (ohne Groß/Klein, ohne Leerzeichen am Rand): wer
		// „x“ ankreuzt, meint nicht „ja“ oder „1“. Ja/Nein prüfen ist wahr/falsch.
		hit := false
		for _, v := range c.Values {
			if got == strings.ToLower(strings.TrimSpace(v)) {
				hit = true
				break
			}
		}
		if c.Op == RuleIn {
			return hit
		}
		// „keins von“ bei leerem Wert: trifft zu (leer ist keiner der Werte).
		return !hit
	}
	return false
}

// Columns liefert die verwendeten Spalten (ohne Doppelte, in Reihenfolge).
func (r RowRule) Columns() []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range r.Any {
		for _, c := range g.All {
			if !seen[c.Column] {
				seen[c.Column] = true
				out = append(out, c.Column)
			}
		}
	}
	return out
}

// Normalize entfernt leere Bedingungen und Gruppen, doppelte und leere Werte
// und die Werte bei Prüfungen ohne Werteliste.
func (r RowRule) Normalize() RowRule {
	var out RowRule
	for _, g := range r.Any {
		var ng RuleGroup
		for _, c := range g.All {
			c.Column = strings.TrimSpace(c.Column)
			c.Op = strings.TrimSpace(c.Op)
			if c.Column == "" || c.Op == "" {
				continue
			}
			if RuleOpNeedsValues(c.Op) {
				c.Values = cleanRuleValues(c.Values)
			} else {
				c.Values = nil
			}
			ng.All = append(ng.All, c)
		}
		if len(ng.All) > 0 {
			out.Any = append(out.Any, ng)
		}
	}
	return out
}

func cleanRuleValues(vals []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range vals {
		v = strings.TrimSpace(v)
		k := strings.ToLower(v)
		if v == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, v)
	}
	return out
}

// Validate prüft die (normalisierte) Regel. known sagt, ob eine Spalte in der
// Quelle oder als Nachschlagetabelle vorhanden ist (nil = nicht prüfen); name
// liefert den Anzeigenamen einer Spalte für die Meldung.
func (r RowRule) Validate(known func(col string) bool, name func(col string) string) error {
	if name == nil {
		name = func(c string) string { return c }
	}
	if len(r.Any) > RuleMaxGroups {
		return fmt.Errorf("Höchstens %d Gruppen in der Störungsregel", RuleMaxGroups)
	}
	for gi, g := range r.Any {
		if len(g.All) > RuleMaxConds {
			return fmt.Errorf("Gruppe %d: höchstens %d Bedingungen", gi+1, RuleMaxConds)
		}
		for _, c := range g.All {
			if RuleOpLabel(c.Op) == c.Op {
				return fmt.Errorf("Gruppe %d: Prüfung ‚%s‘ ist unbekannt", gi+1, c.Op)
			}
			if known != nil && !known(c.Column) {
				return fmt.Errorf("Gruppe %d: Spalte ‚%s‘ gibt es in der Quelle nicht", gi+1, name(c.Column))
			}
			if RuleOpNeedsValues(c.Op) {
				if len(c.Values) == 0 {
					return fmt.Errorf("Gruppe %d: Bei ‚%s %s‘ bitte mindestens einen Wert wählen", gi+1, name(c.Column), RuleOpLabel(c.Op))
				}
				if len(c.Values) > RuleMaxValues {
					return fmt.Errorf("Gruppe %d: höchstens %d Werte je Bedingung", gi+1, RuleMaxValues)
				}
				for _, v := range c.Values {
					if len([]rune(v)) > RuleMaxValLen {
						return fmt.Errorf("Gruppe %d: ein Wert ist länger als %d Zeichen", gi+1, RuleMaxValLen)
					}
				}
			}
		}
	}
	return nil
}

// Sentence beschreibt die Regel als Satz, z. B. „Störmeldung, wenn (IstStoerung
// ist wahr und Grund ist eins von „Ölmangel“, „Werkzeugbruch“) oder (Art ist
// eins von „elektrisch“); sonst Ticket.“
func (r RowRule) Sentence(name func(col string) string) string {
	if name == nil {
		name = func(c string) string { return c }
	}
	var groups []string
	for _, g := range r.Any {
		var conds []string
		for _, c := range g.All {
			s := name(c.Column) + " " + RuleOpLabel(c.Op)
			if RuleOpNeedsValues(c.Op) {
				q := make([]string, len(c.Values))
				for i, v := range c.Values {
					q[i] = "„" + v + "“"
				}
				s += " " + strings.Join(q, ", ")
			}
			conds = append(conds, s)
		}
		if len(conds) > 0 {
			groups = append(groups, strings.Join(conds, " und "))
		}
	}
	if len(groups) == 0 {
		return ""
	}
	if len(groups) == 1 {
		return "Störmeldung, wenn " + groups[0] + "; sonst Ticket."
	}
	return "Störmeldung, wenn (" + strings.Join(groups, ") oder (") + "); sonst Ticket."
}

// legacyRowRule bildet die Regel aus der früheren Einstellung „Ja/Nein-Spalte
// und Wert“ (0.82.74): ein Wahr-/Falsch-Wort wird zu „ist wahr“/„ist falsch“,
// jeder andere Wert zu „ist eins von {Wert}“. Ohne Wert gilt „true“.
func legacyRowRule(col, want string) RowRule {
	col = strings.TrimSpace(col)
	if col == "" {
		return RowRule{}
	}
	want = strings.TrimSpace(want)
	if want == "" {
		want = "true"
	}
	c := RuleCond{Column: col, Op: RuleIn, Values: []string{want}}
	switch lw := strings.ToLower(want); {
	case containsStr(flagTrueWords, lw):
		c = RuleCond{Column: col, Op: RuleTrue}
	case containsStr(flagFalseWords, lw):
		c = RuleCond{Column: col, Op: RuleFalse}
	}
	return RowRule{Any: []RuleGroup{{All: []RuleCond{c}}}}
}

// EffectiveRowRule liefert die geltende Störungsregel des Profils: die
// gespeicherte Regel oder – bei Profilen von 0.82.74 – die aus Ja/Nein-Spalte
// und Wert gebildete. Leer = kein Ziel je Zeile.
func (p *Profile) EffectiveRowRule() RowRule {
	if p == nil {
		return RowRule{}
	}
	if !p.RowRule.Empty() {
		return p.RowRule
	}
	return legacyRowRule(p.RowTargetColumn, p.RowTargetFaultValue)
}

// PerRowTarget sagt, ob je Zeile entschieden wird (Störung oder Ticket).
func (p *Profile) PerRowTarget() bool { return !p.EffectiveRowRule().Empty() }

// marshalRowRule liefert die Regel für die Spalte row_target_rule (nil = leer).
func marshalRowRule(r RowRule) ([]byte, error) {
	r = r.Normalize()
	if r.Empty() {
		return nil, nil
	}
	return json.Marshal(r)
}

// parseRowRule liest die Spalte row_target_rule; unlesbar gilt als leer.
func parseRowRule(b []byte) RowRule {
	if len(b) == 0 {
		return RowRule{}
	}
	var r RowRule
	if err := json.Unmarshal(b, &r); err != nil {
		return RowRule{}
	}
	return r.Normalize()
}

// refTypeLabel liefert den Anzeigenamen einer Zielart für Hinweise im Lauf.
func refTypeLabel(ref string) string {
	switch ref {
	case RefFault:
		return "Störmeldung"
	case RefTicket:
		return "Ticket"
	}
	return ref
}

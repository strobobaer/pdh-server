package extsync

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Regel-Liste je Zielart (0.82.101, Entwurf
// docs/superpowers/specs/2026-12-02-abgleich-zielart-design.md Abschnitt 1).
//
// Ein Profil im Regel-Modus hat eine geordnete Liste von Regeln, je Regel eine
// Zielart (Störmeldung, Ticket, Rüstzeit, Ordnung & Sauberkeit, Stillstand).
// Die erste Regel, die auf eine Zeile zutrifft, bestimmt ihre Art; trifft keine,
// gilt die Vorgabe-Art. Eine Regel selbst ist eine RowRule (Gruppen mit UND,
// untereinander ODER).
//
// Alte Profile (Ja/Nein-Spalte von 0.82.74, Störungsregel von 0.82.80) haben
// keine Liste: sie gelten als eine Regel „Störmeldung“ mit Vorgabe „Ticket“
// (EffectiveRules) und entscheiden damit wie vorher.

// Zielarten, die es nur im Regel-Modus gibt (Profile.TargetType bleibt ticket
// oder fault – das Grundziel für Vorgaben und Pflichtfelder).
const (
	RefSetup    = "setup"    // Rüstzeit
	RefClean    = "clean"    // Ordnung & Sauberkeit (Rüstzeit der Art clean)
	RefDowntime = "downtime" // Stillstand
)

// TargetKinds sind alle Zielarten in der Reihenfolge der Auswahl.
var TargetKinds = []string{RefFault, RefTicket, RefSetup, RefClean, RefDowntime}

// MaxTargetRules: so viele Regeln darf die Liste eines Profils haben.
const MaxTargetRules = 10

// TargetRule ist eine Regel der Liste: trifft Rule zu, wird die Zeile Kind.
type TargetRule struct {
	Kind string  `json:"kind"`
	Rule RowRule `json:"rule"`
}

// TargetKindLabel liefert den Anzeigenamen einer Zielart.
func TargetKindLabel(kind string) string {
	switch kind {
	case RefFault:
		return "Störmeldung"
	case RefTicket:
		return "Ticket"
	case RefSetup:
		return "Rüstzeit"
	case RefClean:
		return "Ordnung & Sauberkeit"
	case RefDowntime:
		return "Stillstand"
	}
	return kind
}

// IsTargetKind sagt, ob kind eine bekannte Zielart ist.
func IsTargetKind(kind string) bool { return containsStr(TargetKinds, kind) }

// EffectiveRules liefert die geltende Regel-Liste des Profils und die
// Vorgabe-Art: die gespeicherte Liste (RowRules/RowDefault) oder – bei alten
// Profilen – die Störungsregel bzw. Ja/Nein-Spalte als eine Regel „Störmeldung“
// mit Vorgabe „Ticket“. Ohne beides nil, "" (Regel-Modus aus, das Profilziel
// gilt für jede Zeile). Hat eine gespeicherte Liste keine Vorgabe-Art (nur bei
// unvollständigen Daten möglich, die Prüfung verlangt sie), gilt das Profilziel.
func (p *Profile) EffectiveRules() (rules []TargetRule, def string) {
	if p == nil {
		return nil, ""
	}
	if len(p.RowRules) > 0 || p.RowDefault != "" {
		def = p.RowDefault
		if def == "" {
			def = p.TargetType
		}
		return p.RowRules, def
	}
	if r := p.EffectiveRowRule(); !r.Empty() {
		return []TargetRule{{Kind: RefFault, Rule: r}}, RefTicket
	}
	return nil, ""
}

// PerRowTarget sagt, ob je Zeile über die Zielart entschieden wird (Regel-Modus).
func (p *Profile) PerRowTarget() bool {
	_, def := p.EffectiveRules()
	return def != ""
}

// MatchTarget wendet die Regel-Liste auf eine Zeile an: kind ist die Art der
// ersten zutreffenden Regel, rule deren Nummer (ab 1) und group die Nummer der
// zutreffenden Gruppe in ihr (ab 1). Trifft keine Regel: def, 0, 0. Eine Regel
// ohne Bedingung trifft nie.
func MatchTarget(rules []TargetRule, def string, row map[string]any) (kind string, rule, group int) {
	for i, tr := range rules {
		if ok, g := tr.Rule.Match(row); ok {
			return tr.Kind, i + 1, g
		}
	}
	return def, 0, 0
}

// NormalizeTargetRules räumt jede Regel auf (siehe RowRule.Normalize) und die
// Arten (Leerzeichen am Rand). Regeln ohne Bedingung bleiben stehen – die
// Prüfung meldet sie mit ihrer Nummer.
func NormalizeTargetRules(rules []TargetRule) []TargetRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]TargetRule, 0, len(rules))
	for _, tr := range rules {
		out = append(out, TargetRule{Kind: strings.TrimSpace(tr.Kind), Rule: tr.Rule.Normalize()})
	}
	return out
}

// ValidateTargetRules prüft die (normalisierte) Regel-Liste und die Vorgabe-Art.
// known und name wie bei RowRule.Validate (nil = Spalten nicht prüfen).
// def "" ohne Regeln heißt Regel-Modus aus und ist gültig.
func ValidateTargetRules(rules []TargetRule, def string, known func(string) bool, name func(string) string) error {
	if len(rules) > MaxTargetRules {
		return fmt.Errorf("Höchstens %d Regeln", MaxTargetRules)
	}
	if def == "" {
		if len(rules) > 0 {
			return fmt.Errorf("Bitte wählen, was entsteht, wenn keine Regel passt (Vorgabe-Art)")
		}
		return nil
	}
	if !IsTargetKind(def) {
		return fmt.Errorf("Vorgabe-Art ‚%s‘ ist unbekannt", def)
	}
	for i, tr := range rules {
		if !IsTargetKind(tr.Kind) {
			return fmt.Errorf("Regel %d: Zielart ‚%s‘ ist unbekannt", i+1, tr.Kind)
		}
		if tr.Rule.Empty() {
			return fmt.Errorf("Regel %d hat keine Bedingung", i+1)
		}
		if err := tr.Rule.Validate(known, name); err != nil {
			return fmt.Errorf("Regel %d: %v", i+1, err)
		}
	}
	return nil
}

// RuleKinds liefert die benutzten Zielarten: die Vorgabe-Art zuerst, dann die
// Arten der Regeln in ihrer Reihenfolge, ohne Doppelte und ohne leere.
func RuleKinds(rules []TargetRule, def string) []string {
	var out []string
	add := func(k string) {
		if k != "" && !containsStr(out, k) {
			out = append(out, k)
		}
	}
	add(def)
	for _, tr := range rules {
		add(tr.Kind)
	}
	return out
}

// marshalTargetRules liefert die Liste für die Spalte row_target_rules (nil = leer).
func marshalTargetRules(rules []TargetRule) ([]byte, error) {
	rules = NormalizeTargetRules(rules)
	if len(rules) == 0 {
		return nil, nil
	}
	return json.Marshal(rules)
}

// parseTargetRules liest die Spalte row_target_rules; unlesbar gilt als leer.
func parseTargetRules(b []byte) []TargetRule {
	if len(b) == 0 {
		return nil
	}
	var rules []TargetRule
	if err := json.Unmarshal(b, &rules); err != nil {
		return nil
	}
	return NormalizeTargetRules(rules)
}

// linkRefType liefert die Zielart des verknüpften Datensatzes: die der
// Verknüpfung, bei alten Verknüpfungen ohne Angabe das Profilziel.
func linkRefType(link *Link, p *Profile) string {
	if link != nil && link.RefType != "" {
		return link.RefType
	}
	if p == nil {
		return ""
	}
	return p.TargetType
}

// historyRef liefert den ref_type im Verlauf (record_history) zur Zielart:
// Ordnung & Sauberkeit steht wie die Rüstzeit in setup_times und hat ihren
// Verlauf unter „setup“ (ruesten, setupTarget); alle anderen Arten unter ihrem
// eigenen Namen (Stillstand: „downtime“ wie downtimeTarget).
func historyRef(kind string) string {
	if kind == RefClean {
		return setupRef
	}
	return kind
}

// linkHistoryRef: ref_type im Verlauf für den verknüpften Datensatz.
func linkHistoryRef(link *Link, p *Profile) string { return historyRef(linkRefType(link, p)) }

// outboundKind sagt, ob Feldänderungen an Datensätzen dieser Zielart ins
// Fremdsystem hinausgehen: nur Tickets und Störmeldungen, nie Rüstzeiten,
// Ordnung & Sauberkeit oder Stillstände. Kommentare und die Rückmeldung
// (Beenden, Wiederöffnen) gehen für alle Arten hinaus.
func outboundKind(kind string) bool { return kind == RefTicket || kind == RefFault }

package extsync

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Kommentare als Kommentar, Maßnahme oder Ursache (0.82.101, Entwurf Abschnitt 7,
// Festlegung 11).
//
// Eine Regel-Liste auf Spalten der Kommentartabelle (gleicher Baustein wie die
// Zielart: Gruppen mit UND, untereinander ODER, erste passende Regel gilt)
// bestimmt je Kommentarzeile das Ziel; passt keine, gilt „Kommentar“.
//
//   - Kommentar: Eintrag in den Kommentaren (wie seit 0.82.74).
//   - Maßnahme: Eintrag in den Maßnahmen (fault_actions/ticket_actions) mit der
//     Zeit aus dem Fremdsystem. Verfasser ist der Benutzer, den FindReporter zum
//     Namen findet, sonst der Systembenutzer mit Vorsatz „<Name>: “.
//   - Ursache: das Feld „Ursache“ wird aus dem Teil vor der Trennzeile
//     (CauseSeparator, von Hand geschrieben) und allen übernommenen Ursachen des
//     Vorgangs (zeitlich, je Zeile „<Verfasser>, <TT.MM.JJJJ HH:MM>: <Text>“) neu
//     zusammengesetzt. Die Zeit steht in der Ortszeit des PDH-Servers (wie
//     überall in der Oberfläche).
//
// Rüstzeit, Ordnung & Sauberkeit und Stillstand haben weder Maßnahmen noch
// Ursache: dort wird alles ein Verlaufseintrag (EffectiveCommentTarget).

// Ziele eines Kommentars.
const (
	CommentToComment = "comment"
	CommentToAction  = "action"
	CommentToCause   = "cause"
)

// CommentTargets in der Reihenfolge der Auswahl.
var CommentTargets = []string{CommentToComment, CommentToAction, CommentToCause}

// MaxCommentRules: so viele Regeln darf die Kommentar-Liste eines Profils haben.
const MaxCommentRules = 10

// CauseSeparator trennt im Feld „Ursache“ den von Hand geschriebenen Teil von den
// übernommenen Ursachen des Fremdsystems.
const CauseSeparator = "— Aus dem Fremdsystem —"

// CommentRule ist eine Regel der Kommentar-Liste: trifft Rule zu, geht die
// Kommentarzeile nach Target.
type CommentRule struct {
	Target string  `json:"target"` // comment | action | cause
	Rule   RowRule `json:"rule"`
}

// CommentTargetLabel liefert den Anzeigenamen eines Ziels.
func CommentTargetLabel(target string) string {
	switch target {
	case CommentToComment:
		return "Kommentar"
	case CommentToAction:
		return "Maßnahme"
	case CommentToCause:
		return "Ursache"
	}
	return target
}

// IsCommentTarget sagt, ob target ein bekanntes Ziel ist.
func IsCommentTarget(target string) bool { return containsStr(CommentTargets, target) }

// MatchComment wendet die Regel-Liste auf eine Kommentarzeile an: das Ziel der
// ersten zutreffenden Regel, sonst „Kommentar“. Eine Regel ohne Bedingung trifft nie.
func MatchComment(rules []CommentRule, row map[string]any) string {
	for _, cr := range rules {
		if ok, _ := cr.Rule.Match(row); ok && IsCommentTarget(cr.Target) {
			return cr.Target
		}
	}
	return CommentToComment
}

// EffectiveCommentTarget: das Ziel, das die Zielart kann. Nur Ticket und
// Störmeldung haben Maßnahmen und Ursache; bei allen anderen Arten wird jeder
// Kommentar ein Verlaufseintrag (Ziel „Kommentar“).
func EffectiveCommentTarget(refType, target string) string {
	if refType != RefTicket && refType != RefFault {
		return CommentToComment
	}
	if !IsCommentTarget(target) {
		return CommentToComment
	}
	return target
}

// NormalizeCommentRules räumt jede Regel auf (RowRule.Normalize, Ziel ohne
// Leerzeichen). Regeln ohne Bedingung bleiben stehen – die Prüfung meldet sie.
func NormalizeCommentRules(rules []CommentRule) []CommentRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]CommentRule, 0, len(rules))
	for _, cr := range rules {
		out = append(out, CommentRule{Target: strings.TrimSpace(cr.Target), Rule: cr.Rule.Normalize()})
	}
	return out
}

// ValidateCommentRules prüft die (normalisierte) Liste. known/name wie bei
// RowRule.Validate (nil = Spalten nicht prüfen). Spalten der Nachschlagetabellen
// gibt es an Kommentaren nicht.
func ValidateCommentRules(rules []CommentRule, known func(string) bool, name func(string) string) error {
	if len(rules) > MaxCommentRules {
		return fmt.Errorf("Höchstens %d Regeln", MaxCommentRules)
	}
	for i, cr := range rules {
		if !IsCommentTarget(cr.Target) {
			return fmt.Errorf("Regel %d: Ziel ‚%s‘ ist unbekannt", i+1, cr.Target)
		}
		if cr.Rule.Empty() {
			return fmt.Errorf("Regel %d hat keine Bedingung", i+1)
		}
		for _, col := range cr.Rule.Columns() {
			if strings.HasPrefix(col, LookupFieldPrefix) {
				return fmt.Errorf("Regel %d: Nachschlagetabellen gibt es bei Kommentaren nicht", i+1)
			}
		}
		if err := cr.Rule.Validate(known, name); err != nil {
			return fmt.Errorf("Regel %d: %v", i+1, err)
		}
	}
	return nil
}

// CommentRuleColumns: alle Spalten der Regeln (ohne Doppelte, in Reihenfolge) –
// sie liest SelectComments zusätzlich.
func CommentRuleColumns(rules []CommentRule) []string {
	var out []string
	for _, cr := range rules {
		for _, c := range cr.Rule.Columns() {
			if !containsStr(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

// marshalCommentRules liefert die Liste für die Spalte comment_rules (nil = leer).
func marshalCommentRules(rules []CommentRule) ([]byte, error) {
	rules = NormalizeCommentRules(rules)
	if len(rules) == 0 {
		return nil, nil
	}
	return json.Marshal(rules)
}

// parseCommentRules liest die Spalte comment_rules; unlesbar gilt als leer.
func parseCommentRules(b []byte) []CommentRule {
	if len(b) == 0 {
		return nil
	}
	var rules []CommentRule
	if err := json.Unmarshal(b, &rules); err != nil {
		return nil
	}
	return NormalizeCommentRules(rules)
}

// copyCommentRules: tiefe Kopie (Vorlagen).
func copyCommentRules(rules []CommentRule) []CommentRule {
	if len(rules) == 0 {
		return nil
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return nil
	}
	return parseCommentRules(b)
}

// ── Ursache zusammensetzen ───────────────────────────────────────────────

// CauseEntry ist eine übernommene Ursache (aus sync_comment_imports).
type CauseEntry struct {
	Author, Text string
	At           *time.Time
}

// SplitCause trennt das Feld „Ursache“ in den von Hand geschriebenen Teil (vor
// der Trennzeile) und den übernommenen Teil (danach, ohne Trennzeile). Die
// Trennzeile zählt nur als eigene Zeile (so, wie JoinCause sie schreibt) – steht
// der Text mitten in einem Satz von Hand, bleibt der Satz Handtext; bei mehreren
// gilt die letzte. Ohne Trennzeile ist alles von Hand (unverändert, wie
// gespeichert).
func SplitCause(v string) (hand, foreign string) {
	at, end := -1, -1
	for pos := 0; pos <= len(v); {
		next := strings.IndexByte(v[pos:], '\n')
		lineEnd := len(v)
		if next >= 0 {
			lineEnd = pos + next
		}
		if strings.TrimSpace(v[pos:lineEnd]) == CauseSeparator {
			at, end = pos, lineEnd
		}
		if next < 0 {
			break
		}
		pos = lineEnd + 1
	}
	if at < 0 {
		return v, ""
	}
	return strings.TrimSpace(v[:at]), strings.TrimSpace(v[end:])
}

// CauseLine: eine übernommene Ursache als Zeile „<Verfasser>, <TT.MM.JJJJ HH:MM>: <Text>“
// (Zeit in loc; fehlt Verfasser oder Zeit, entfällt der Teil).
func CauseLine(e CauseEntry, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var head []string
	if a := strings.TrimSpace(e.Author); a != "" {
		head = append(head, a)
	}
	if e.At != nil && !e.At.IsZero() {
		head = append(head, e.At.In(loc).Format("02.01.2006 15:04"))
	}
	// Die ganze Zeile maskieren (auch Verfasser): die einzige Trennzeile im
	// Feld ist die von ComposeCause.
	text := strings.TrimSpace(e.Text)
	if len(head) == 0 {
		return maskCauseSeparator(text)
	}
	return maskCauseSeparator(strings.Join(head, ", ") + ": " + text)
}

// causeSeparatorMasked: so steht eine Trennzeile, die ein übernommener Text
// selbst enthält (Halbgeviert- statt Geviertstrich) – sichtbar, aber keine
// Trennzeile für SplitCause.
const causeSeparatorMasked = "– Aus dem Fremdsystem –"

// maskCauseSeparator macht Zeilen, die genau der Trennzeile entsprechen,
// unkenntlich: die einzige Trennzeile im Feld ist die von ComposeCause.
func maskCauseSeparator(text string) string {
	if !strings.Contains(text, CauseSeparator) {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == CauseSeparator {
			lines[i] = strings.Replace(l, CauseSeparator, causeSeparatorMasked, 1)
		}
	}
	return strings.Join(lines, "\n")
}

// ComposeCause setzt das Feld „Ursache“ zusammen: von Hand, Leerzeile,
// Trennzeile, je übernommener Ursache eine Zeile (entries schon zeitlich
// sortiert). Ohne übernommene Ursachen bleibt nur der Teil von Hand.
func ComposeCause(hand string, entries []CauseEntry, loc *time.Location) string {
	hand = strings.TrimSpace(hand)
	if len(entries) == 0 {
		return hand
	}
	lines := make([]string, 0, len(entries)+1)
	lines = append(lines, CauseSeparator)
	for _, e := range entries {
		if l := CauseLine(e, loc); l != "" {
			lines = append(lines, l)
		}
	}
	tail := strings.Join(lines, "\n")
	if hand == "" {
		return tail
	}
	return hand + "\n\n" + tail
}

// JoinCause setzt einen neuen Teil von Hand vor die schon übernommenen
// Ursachen (foreign ohne Trennzeile, wie SplitCause sie liefert).
func JoinCause(hand, foreign string) string {
	hand, foreign = strings.TrimSpace(hand), strings.TrimSpace(foreign)
	if foreign == "" {
		return hand
	}
	tail := CauseSeparator + "\n" + foreign
	if hand == "" {
		return tail
	}
	return hand + "\n\n" + tail
}

// commentTextHash: Prüfwert des Inhalts eines Kommentars (Text, Verfasser,
// Zeit) – damit erkennt der Lauf geänderten Text (nur bei echtem Schlüssel).
func commentTextHash(c ImportedComment) string {
	at := ""
	if c.AtOK {
		at = c.At.UTC().Format(time.RFC3339Nano)
	}
	return hashText(c.Text + "\x1f" + c.Author + "\x1f" + at)
}

// commentHasRealKey: der Schlüssel kommt aus der Kommentartabelle (kein
// Prüfwert, der sich mit dem Text ändert).
func commentHasRealKey(c ImportedComment) bool { return !strings.HasPrefix(c.Key, commentCheckPrefix) }

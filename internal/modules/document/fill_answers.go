package document

// Antworten eines Ausfüllformulars (D9b): Auslesen aus dem Formular, Prüfung gegen das Eingabeschema der festen
// Revision, sichtbare Felder (show_if) und Fingerabdruck. Das Schema der Revision ist die einzige Wahrheit:
// Schlüssel, die es nicht kennt, werden verworfen; Pflicht und Grenzen prüft nur dieser Code (nie das Gerät).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"pdh/internal/modules/protocol"
)

// Grenzen der Antworten.
const (
	MaxAnswerText    = 10000
	MaxFormPhotos    = 10               // Fotos je Formular (alle Fotofelder zusammen)
	MaxPhotoBytes    = 20 << 20         // 20 MB je Foto
	MaxFormPhotoSize = 60 << 20         // alle Fotos eines Formulars zusammen
	MaxSignBytes     = 300 << 10        // Unterschriftsbild (PNG)
	FieldPrefix      = "f_"             // Name der Formularfelder: f_<Schlüssel>
	dateLayout       = "2006-01-02"     // Datum in den Antworten
	numberDecimals   = 10               // Nachkommastellen beim Festhalten einer Zahl
	maxChoiceValues  = maxInputOptions  // Mehrfachauswahl
)

// FillProblem: eine Beanstandung zu einem Eingabefeld ("" = das Formular als Ganzes).
type FillProblem struct {
	Key  string
	Text string
}

// Extra: was zu den Antworten gehört, aber nicht in ihnen steht – Anzahl Fotos und ob unterschrieben ist.
type Extra struct {
	Photos map[string]int
	Signed map[string]bool
}

// ParseForm liest die Antworten aus den Formularfeldern f_<Schlüssel>. Nur Schlüssel des Schemas zählen; Fotos und
// Unterschriften gibt es hier nicht (eigene Wege). Grobe Formfehler (keine Zahl, kein Datum, zu lang) kommen als
// Beanstandung, der Wert bleibt dann weg.
func ParseForm(s FillSchema, get func(name string) []string) (map[string]any, []FillProblem) {
	out := map[string]any{}
	var probs []FillProblem
	for _, in := range s.Inputs {
		vals := get(FieldPrefix + in.Key)
		switch in.Type {
		case protocol.ElInText:
			v := cleanText(first(vals), in.Multiline)
			if utf8.RuneCountInString(v) > MaxAnswerText {
				probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“ ist zu lang (höchstens %d Zeichen).", in.Label, MaxAnswerText)})
				continue
			}
			if v != "" {
				out[in.Key] = v
			}
		case protocol.ElInNumber:
			v := strings.TrimSpace(first(vals))
			if v == "" {
				continue
			}
			f, err := parseNumber(v)
			if err != nil {
				probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“: Bitte eine Zahl eingeben.", in.Label)})
				continue
			}
			out[in.Key] = f
		case protocol.ElInDate:
			v := strings.TrimSpace(first(vals))
			if v == "" {
				continue
			}
			if _, err := time.Parse(dateLayout, v); err != nil {
				probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“: Bitte ein Datum wählen.", in.Label)})
				continue
			}
			out[in.Key] = v
		case protocol.ElInChoice:
			var got []string
			for _, v := range vals {
				if v = strings.TrimSpace(v); v != "" && !slices.Contains(got, v) {
					got = append(got, v)
				}
			}
			if len(got) == 0 {
				continue
			}
			if len(got) > maxChoiceValues || (!in.Multi && len(got) > 1) {
				probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“: Bitte nur einen Eintrag wählen.", in.Label)})
				continue
			}
			bad := false
			for _, v := range got {
				if !slices.Contains(in.Options, v) {
					bad = true
				}
			}
			if bad {
				probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“: Diesen Eintrag gibt es nicht.", in.Label)})
				continue
			}
			if in.Multi {
				out[in.Key] = got
			} else {
				out[in.Key] = got[0]
			}
		case protocol.ElInCheck:
			if v := first(vals); v == "1" || v == "on" || v == "true" {
				out[in.Key] = true
			}
		case protocol.ElInRef:
			if v := strings.TrimSpace(first(vals)); v != "" {
				out[in.Key] = v // Kennung; die Ausfüllseite prüft sie und setzt den Namen
			}
		}
	}
	return out, probs
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// cleanText: ohne Steuerzeichen (außer Zeilenumbruch bei mehrzeiligen Feldern), Ränder gekürzt.
func cleanText(s string, multiline bool) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' && multiline:
			b.WriteRune(r)
		case r == '\t' || r == '\n':
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func parseNumber(s string) (float64, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	for _, c := range s { // keine Hex-Gleitkommazahlen, Unterstriche oder Wörter (Inf, NaN): nur Ziffern, Vorzeichen, Punkt, Exponent
		if !(c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.' || c == 'e' || c == 'E') {
			return 0, fmt.Errorf("keine Zahl")
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > 1e15 {
		return 0, fmt.Errorf("keine Zahl")
	}
	return math.Round(f*1e10) / 1e10, nil
}

// AnswerString: Wert für die Anzeige und den Vergleich der Bedingungen (leer = nicht beantwortet).
func AnswerString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case []string:
		return strings.Join(x, ", ")
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, AnswerString(e))
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		if l, _ := x["label"].(string); l != "" {
			return l
		}
		id, _ := x["id"].(string)
		return id
	case map[string]string:
		if x["label"] != "" {
			return x["label"]
		}
		return x["id"]
	}
	return fmt.Sprint(v)
}

// answerValues: die einzelnen Werte einer Antwort (für den Vergleich „ist gleich“ bei Mehrfachauswahl).
func answerValues(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, AnswerString(e))
		}
		return out
	case map[string]any:
		id, _ := x["id"].(string)
		return []string{id}
	case map[string]string:
		return []string{x["id"]}
	}
	if s := AnswerString(v); s != "" {
		return []string{s}
	}
	return nil
}

// Visible: welche Felder sind sichtbar? Ein Feld mit Bedingung ist sichtbar, wenn das frühere Feld passt und selbst
// sichtbar ist (ein verstecktes Feld zählt als unbeantwortet). Fotos und Unterschriften zählen über extra.
func Visible(s FillSchema, a map[string]any, extra Extra) map[string]bool {
	vis := map[string]bool{}
	for _, in := range s.Inputs {
		ok := true
		if c := in.ShowIf; c != nil {
			ok = vis[c.Key]
			if ok {
				var cur any
				if vis[c.Key] {
					cur = a[c.Key]
				}
				vals := answerValues(cur)
				set := len(vals) > 0
				switch c.Op {
				case "eq":
					ok = slices.Contains(vals, c.Value)
				case "ne":
					ok = !slices.Contains(vals, c.Value)
				case "set":
					ok = set
				case "unset":
					ok = !set
				default:
					ok = false
				}
			}
		}
		vis[in.Key] = ok
	}
	return vis
}

// CheckAnswers prüft die Antworten gegen das Schema. submit = Abgabe: sichtbare Pflichtfelder müssen beantwortet
// sein. Eine Zahl außerhalb von Min/Max ist immer eine Beanstandung.
func CheckAnswers(s FillSchema, a map[string]any, extra Extra, submit bool) []FillProblem {
	var probs []FillProblem
	vis := Visible(s, a, extra)
	for _, in := range s.Inputs {
		if !vis[in.Key] {
			continue
		}
		v, has := a[in.Key]
		empty := !has || AnswerString(v) == ""
		switch in.Type {
		case protocol.ElInNumber:
			if f, ok := v.(float64); ok {
				if in.Min != nil && f < *in.Min {
					probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“ darf nicht kleiner als %s sein.", in.Label, fmtNum(*in.Min))})
				}
				if in.Max != nil && f > *in.Max {
					probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“ darf nicht größer als %s sein.", in.Label, fmtNum(*in.Max))})
				}
			}
		case protocol.ElInCheck:
			empty = !(has && v == true)
		case protocol.ElInPhoto:
			empty = extra.Photos[in.Key] == 0
		case protocol.ElInSign:
			empty = !extra.Signed[in.Key]
		}
		if submit && in.Required && empty {
			probs = append(probs, FillProblem{in.Key, fmt.Sprintf("„%s“ fehlt noch.", in.Label)})
		}
	}
	return probs
}

func fmtNum(f float64) string { return strings.ReplaceAll(strconv.FormatFloat(f, 'f', -1, 64), ".", ",") }

// Progress: Zahl der sichtbaren Pflichtfelder und davon beantwortete („5 von 12 Pflichtfeldern“).
func Progress(s FillSchema, a map[string]any, extra Extra) (done, total int) {
	vis := Visible(s, a, extra)
	for _, in := range s.Inputs {
		if !in.Required || !vis[in.Key] {
			continue
		}
		total++
		v, has := a[in.Key]
		ok := has && AnswerString(v) != ""
		switch in.Type {
		case protocol.ElInCheck:
			ok = has && v == true
		case protocol.ElInPhoto:
			ok = extra.Photos[in.Key] > 0
		case protocol.ElInSign:
			ok = extra.Signed[in.Key]
		}
		if ok {
			done++
		}
	}
	return done, total
}

// VisibleOnly: nur die Antworten sichtbarer Felder (bei der Abgabe fallen die anderen weg).
func VisibleOnly(s FillSchema, a map[string]any, extra Extra) map[string]any {
	vis := Visible(s, a, extra)
	out := map[string]any{}
	for k, v := range a {
		if vis[k] {
			out[k] = v
		}
	}
	return out
}

// AttachmentRef: ein Anhang (Foto oder Unterschrift) im Fingerabdruck.
type AttachmentRef struct {
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	SHA256 string `json:"sha256"`
	Signer string `json:"signer,omitempty"`
}

// AnswersFingerprint: SHA-256 über Revisions-Fingerabdruck, Antworten, Fotos und Unterschriften der Abgabe
// (kanonisches JSON: Schlüssel sortiert, Anhänge nach Schlüssel und Prüfsumme).
func AnswersFingerprint(docFingerprint string, a map[string]any, atts []AttachmentRef) (string, error) {
	sorted := slices.Clone(atts)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Key != sorted[j].Key {
			return sorted[i].Key < sorted[j].Key
		}
		return sorted[i].SHA256 < sorted[j].SHA256
	})
	if sorted == nil {
		sorted = []AttachmentRef{}
	}
	b, err := json.Marshal(struct {
		Doc         string          `json:"doc"`
		Answers     map[string]any  `json:"answers"`
		Attachments []AttachmentRef `json:"attachments"`
	}{docFingerprint, a, sorted})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

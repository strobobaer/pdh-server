package mailin

// Regeln des Pakets E2: Art nach Schlüsselwort im Betreff, Sperrliste (Adresse oder ganze Domain), Antworttext ohne
// zitierten Verlauf. Reine Funktionen, ohne Datenbank und Netz.

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ── Schlüsselwörter ─────────────────────────────────────────

const (
	maxKeywords   = 20
	maxKeywordLen = 40
)

// SplitKeywords zerlegt eine Eingabe („Störung, Ausfall; Notfall“) in saubere Wörter: getrennt an Komma, Semikolon und
// Zeilenumbruch, ohne Leerraum am Rand, ohne Doppelte (Groß-/Kleinschreibung und Umlautschreibung zählen nicht), höchstens
// 20 Wörter zu je 40 Zeichen. Fehler, wenn mehr oder längere Wörter vorkommen.
func SplitKeywords(s string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
		p = strings.TrimSpace(CleanLine(p))
		if p == "" {
			continue
		}
		if utf8.RuneCountInString(p) > maxKeywordLen {
			return nil, errors.New("Ein Schlüsselwort ist länger als 40 Zeichen.")
		}
		k := FoldText(p)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	if len(out) > maxKeywords {
		return nil, errors.New("Es sind höchstens 20 Schlüsselwörter je Art möglich.")
	}
	return out, nil
}

// JoinKeywords: die Wörter als eine Zeile für die Speicherung („Störung, Ausfall“).
func JoinKeywords(w []string) string { return strings.Join(w, ", ") }

var foldRepl = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "Ä", "ae", "Ö", "oe", "Ü", "ue")

// FoldText: klein geschrieben, Umlaute als ae/oe/ue/ss, alles außer Buchstaben und Ziffern ein einzelnes Leerzeichen.
func FoldText(s string) string {
	s = foldRepl.Replace(s)
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

var pluralSuffix = []string{"", "e", "en", "n", "s"}

// HasKeyword: eines der Wörter kommt im Betreff vor – als ganzes Wort (oder ganze Wortfolge), auch mit einer gängigen
// Mehrzahlendung („Störung“ trifft „Störungen“, nicht aber „Betriebsstörungsmeldung“).
func HasKeyword(subject string, words []string) bool {
	hay := " " + FoldText(CleanLine(subject)) + " "
	for _, w := range words {
		k := FoldText(w)
		if k == "" {
			continue
		}
		for _, suf := range pluralSuffix {
			if strings.Contains(hay, " "+k+suf+" ") {
				return true
			}
		}
	}
	return false
}

// KindByKeyword: „fault“, wenn ein Störungswort im Betreff steht (hat Vorrang, damit keine Störung als Ticket
// untergeht), sonst „ticket“, wenn ein Ticketwort darin steht, sonst "".
func KindByKeyword(subject string, faultWords, ticketWords []string) string {
	switch {
	case HasKeyword(subject, faultWords):
		return "fault"
	case HasKeyword(subject, ticketWords):
		return "ticket"
	}
	return ""
}

// ── Sperrliste ──────────────────────────────────────────────

// Fehler von BlockKey (die Oberfläche zeigt sie übersetzt).
var (
	ErrBlockEmpty  = errors.New("Bitte eine Adresse oder eine Domain angeben.")
	ErrBlockDomain = errors.New("Das ist keine gültige Domain (z. B. firma.de).")
	ErrBlockAddr   = errors.New("Das ist keine gültige E-Mail-Adresse.")
)

var reDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// BlockKey macht aus einer Eingabe den Eintrag der Sperrliste: eine Adresse („max@firma.de“) oder eine ganze Domain
// („@firma.de“; eingegeben als „firma.de“, „@firma.de“ oder „*@firma.de“). Fehler bei allem anderen.
func BlockKey(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(CleanLine(s)))
	if s == "" {
		return "", ErrBlockEmpty
	}
	dom := ""
	switch {
	case strings.HasPrefix(s, "*@"):
		dom = s[2:]
	case strings.HasPrefix(s, "@"):
		dom = s[1:]
	case !strings.Contains(s, "@"):
		dom = s
	}
	if dom != "" || !strings.Contains(s, "@") {
		if len(dom) > 253 || !reDomain.MatchString(dom) {
			return "", ErrBlockDomain
		}
		return "@" + dom, nil
	}
	a := NormAddr(s)
	if a == "" || !reDomain.MatchString(DomainOf(a)) {
		return "", ErrBlockAddr
	}
	return a, nil
}

// IsDomainKey: Eintrag der Sperrliste gilt einer ganzen Domain.
func IsDomainKey(key string) bool { return strings.HasPrefix(key, "@") }

// BlockCandidates: die Einträge der Sperrliste, die eine Absenderadresse treffen (sie selbst und ihre Domain).
func BlockCandidates(addr string) []string {
	addr = strings.ToLower(strings.TrimSpace(addr))
	if addr == "" {
		return nil
	}
	out := []string{addr}
	if d := DomainOf(addr); d != "" {
		out = append(out, "@"+d)
	}
	return out
}

// ── Antworttext ─────────────────────────────────────────────

var (
	reQuoteOrig  = regexp.MustCompile(`(?i)^[-_ ]{2,}\s*(original message|originalnachricht|urspr\S+ nachricht|original-nachricht|weitergeleitete nachricht|forwarded message)\s*[-_ ]{2,}$`)
	reQuoteWrote = regexp.MustCompile(`(?i)^(am|on)\s.{3,200}\b(schrieb|wrote|hat geschrieben)\b.*:?\s*$`)
	reQuoteFrom  = regexp.MustCompile(`(?i)^(von|from)\s*:\s*\S`)
	reQuoteMeta  = regexp.MustCompile(`(?i)^(gesendet|sent|datum|date|an|to|betreff|subject|cc)\s*:`)
	reQuoteRule  = regexp.MustCompile(`^_{5,}$`)
)

// StripQuoted schneidet den zitierten Verlauf einer Antwort ab („Am … schrieb …:“, „-----Ursprüngliche Nachricht-----“,
// „Von: … Gesendet: …“) und lässt Zeilen mit „>“ weg. Bleibt nichts übrig, kommt der Text unverändert zurück.
func StripQuoted(body string) string {
	body = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n"))
	lines := strings.Split(body, "\n")
	cut := len(lines)
	for i, l := range lines {
		t := strings.TrimSpace(l)
		next := func(n int) string {
			if i+n < len(lines) {
				return strings.TrimSpace(lines[i+n])
			}
			return ""
		}
		switch {
		case reQuoteOrig.MatchString(t):
			cut = i
		case reQuoteWrote.MatchString(t) || ((strings.HasPrefix(strings.ToLower(t), "am ") || strings.HasPrefix(strings.ToLower(t), "on ")) &&
			reQuoteWrote.MatchString(t+" "+next(1))):
			cut = i
		case reQuoteRule.MatchString(t) && reQuoteFrom.MatchString(next(1)):
			cut = i
		case reQuoteFrom.MatchString(t) && (reQuoteMeta.MatchString(next(1)) || reQuoteMeta.MatchString(next(2)) || reQuoteMeta.MatchString(next(3))):
			cut = i
		}
		if cut == i {
			break
		}
	}
	var keep []string
	for _, l := range lines[:cut] {
		if strings.HasPrefix(strings.TrimSpace(l), ">") {
			continue
		}
		keep = append(keep, l)
	}
	out := strings.TrimSpace(strings.Join(keep, "\n"))
	if out == "" {
		return body
	}
	return out
}

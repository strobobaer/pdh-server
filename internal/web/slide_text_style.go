package web

import (
	"errors"
	"math"
	"strings"
)

// Aussehen der Textfolie (Migration 437): Hintergrund, Schriftfarbe und Schriftart.
// Die Farben der Folien sind Nutzdaten (vom Anwender gewählt), keine Farben der Oberfläche.
// Eingaben werden streng geprüft: Farbe nur #rgb/#rrggbb (gespeichert als #rrggbb in Kleinbuchstaben),
// Schriftart nur ein Schlüssel aus slideTextFonts. Nie freies CSS – der Player setzt die Werte nur über
// die Stil-Eigenschaften einzelner Elemente und schlägt die Schrift in seiner eigenen Liste nach.

const (
	slideTextDefaultBG = "#000000" // Standard: Schwarz
	slideTextDefaultFG = "#d0d0d0" // Standard: Hellgrau
	// slideTextMinContrast: darunter warnt der Editor (WCAG-Kontrastverhältnis).
	slideTextMinContrast = 3.0
)

// slideTextFont: eine wählbare Schriftart: Systemschriften und die mitgelieferten Inter und Roboto (OFL). Diese kommen
// vom PDH selbst (/vendor/<Version>/fonts/), nie aus dem Internet, und sehen auf jedem Gerät gleich aus.
type slideTextFont struct{ Key, Label, CSS string }

var slideTextFonts = []slideTextFont{
	{"system", "Systemschrift (Standard)", `system-ui, -apple-system, "Segoe UI", Roboto, Helvetica, Arial, sans-serif`},
	{"arial", "Arial / Helvetica", `Arial, Helvetica, "Liberation Sans", sans-serif`},
	{"verdana", "Verdana (breit, gut lesbar)", `Verdana, Geneva, "DejaVu Sans", sans-serif`},
	{"serif", "Serifenschrift (Georgia)", `Georgia, "Times New Roman", "Liberation Serif", serif`},
	{"mono", "Festbreitenschrift", `ui-monospace, Consolas, "Courier New", "Liberation Mono", monospace`},
	{"inter", "Inter (mitgeliefert)", `"PDH Inter", system-ui, sans-serif`},
	{"roboto", "Roboto (mitgeliefert)", `"PDH Roboto", system-ui, sans-serif`},
}

// slideTextColors: Schnellfarben im Editor (Name, Wert).
var slideTextColors = []struct{ Name, Hex string }{
	{"Schwarz", "#000000"}, {"Dunkelgrau", "#333333"}, {"Hellgrau", "#d0d0d0"}, {"Weiß", "#ffffff"},
	{"Blau", "#1f4fd8"}, {"Grün", "#1a7f37"}, {"Rot", "#c62828"}, {"Gelb", "#ffd600"}, {"Orange", "#ef6c00"},
}

func validSlideFont(key string) bool {
	for _, f := range slideTextFonts {
		if f.Key == key {
			return true
		}
	}
	return false
}

// normSlideColor prüft eine Farbe und liefert sie als #rrggbb (klein). "" bleibt "" (= Standard).
func normSlideColor(raw string) (string, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return "", true
	}
	if raw[0] != '#' {
		return "", false
	}
	h := raw[1:]
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) != 6 {
		return "", false
	}
	for i := 0; i < len(h); i++ {
		if c := h[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", false
		}
	}
	return "#" + h, true
}

var (
	errSlideColor = errors.New("Die Farbe ist ungültig (erlaubt: #RGB oder #RRGGBB, z. B. #000000)")
	errSlideFont  = errors.New("Die Schriftart ist ungültig")
)

// validateSlideTextStyle prüft und bereinigt das Aussehen. Nur die Textfolie trägt es; bei anderen Arten wird es geleert.
func validateSlideTextStyle(s *terminalSlide) error {
	if s.Kind != slideKindText {
		s.TextBG, s.TextFG, s.TextFont = "", "", ""
		return nil
	}
	var ok bool
	if s.TextBG, ok = normSlideColor(s.TextBG); !ok {
		return errSlideColor
	}
	if s.TextFG, ok = normSlideColor(s.TextFG); !ok {
		return errSlideColor
	}
	if s.TextFont = strings.TrimSpace(s.TextFont); s.TextFont != "" && !validSlideFont(s.TextFont) {
		return errSlideFont
	}
	return nil
}

// EffBG, EffFG, EffFont: die gültigen Werte – leer oder ungültig fällt auf den Standard zurück
// (so zeigen auch bestehende Textfolien ohne gesetzte Werte Schwarz auf Hellgrau).
func (s terminalSlide) EffBG() string {
	if c, ok := normSlideColor(s.TextBG); ok && c != "" {
		return c
	}
	return slideTextDefaultBG
}

func (s terminalSlide) EffFG() string {
	if c, ok := normSlideColor(s.TextFG); ok && c != "" {
		return c
	}
	return slideTextDefaultFG
}

func (s terminalSlide) EffFont() string {
	if validSlideFont(s.TextFont) && s.TextFont != "" {
		return s.TextFont
	}
	return "system"
}

// slideLuminance: relative Helligkeit nach WCAG 2.x (Farbe als #rrggbb).
func slideLuminance(hex string) float64 {
	c, ok := normSlideColor(hex)
	if !ok || c == "" {
		return 0
	}
	ch := func(i int) float64 {
		v := 0
		for _, b := range []byte(c[i : i+2]) {
			d := int(b - '0')
			if b >= 'a' {
				d = int(b-'a') + 10
			}
			v = v*16 + d
		}
		f := float64(v) / 255
		if f <= 0.03928 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(1) + 0.7152*ch(3) + 0.0722*ch(5)
}

// slideContrast: WCAG-Kontrastverhältnis zweier Farben (1 bis 21).
func slideContrast(a, b string) float64 {
	la, lb := slideLuminance(a), slideLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// slideStyleJSON: die wirksamen Werte für slides.json (nur Textfolien).
func slideStyleJSON(s terminalSlide) (bg, fg, font string) {
	if s.Kind != slideKindText {
		return "", "", ""
	}
	return s.EffBG(), s.EffFG(), s.EffFont()
}

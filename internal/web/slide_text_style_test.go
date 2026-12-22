package web

import (
	"strings"
	"testing"
)

func TestNormSlideColor(t *testing.T) {
	ok := map[string]string{"": "", "  ": "", "#000": "#000000", "#ABC": "#aabbcc", "#D0D0D0": "#d0d0d0", " #ffffff ": "#ffffff"}
	for in, want := range ok {
		got, valid := normSlideColor(in)
		if !valid || got != want {
			t.Errorf("normSlideColor(%q) = %q, %v; erwartet %q", in, got, valid, want)
		}
	}
	// Alles, was kein reines #rgb/#rrggbb ist, muss scheitern (Schutz gegen CSS-Einschleusung).
	for _, bad := range []string{"red", "000000", "#12", "#1234", "#12345", "#1234567", "#gggggg", "#fff;x", "#fff}", "url(x)", "#fff\nx", "rgb(0,0,0)", "#fff /*", "expression(1)", "#ffff", "ÿ#fff"} {
		if got, valid := normSlideColor(bad); valid && got != "" {
			t.Errorf("normSlideColor(%q) nahm %q an", bad, got)
		}
	}
}

func TestValidateSlideTextStyle(t *testing.T) {
	s := terminalSlide{Kind: slideKindText, TextBG: "#FFF", TextFG: "#102030", TextFont: "serif"}
	if err := validateSlideTextStyle(&s); err != nil || s.TextBG != "#ffffff" || s.TextFG != "#102030" || s.TextFont != "serif" {
		t.Fatalf("gültig: %+v, %v", s, err)
	}
	for _, c := range []terminalSlide{
		{Kind: slideKindText, TextBG: "javascript:1"},
		{Kind: slideKindText, TextFG: "#fff;background:url(x)"},
		{Kind: slideKindText, TextFont: "Comic Sans MS"},
		{Kind: slideKindText, TextFont: "serif; x"},
		{Kind: slideKindText, TextFont: "SERIF"},
	} {
		c := c
		if err := validateSlideTextStyle(&c); err == nil {
			t.Errorf("%+v hätte abgelehnt werden müssen", c)
		}
	}
	// andere Arten tragen kein Aussehen
	o := terminalSlide{Kind: slideKindImage, TextBG: "#fff", TextFG: "x", TextFont: "y"}
	if err := validateSlideTextStyle(&o); err != nil || o.TextBG != "" || o.TextFG != "" || o.TextFont != "" {
		t.Errorf("Bildfolie behält Aussehen: %+v, %v", o, err)
	}
	// über die volle Prüfung der Folie
	f := terminalSlide{Kind: slideKindText, Title: "Hallo", TextBG: "rot"}
	if err := validateTerminalSlide(&f); err == nil {
		t.Error("validateTerminalSlide muss eine ungültige Farbe ablehnen")
	}
}

// Rückfall: Textfolien ohne gesetzte Werte (auch alle bestehenden) zeigen Hellgrau auf Schwarz mit der Systemschrift.
func TestSlideTextStyleDefaults(t *testing.T) {
	s := terminalSlide{Kind: slideKindText, Title: "x"}
	if s.EffBG() != "#000000" || s.EffFG() != "#d0d0d0" || s.EffFont() != "system" {
		t.Errorf("Standard falsch: %s %s %s", s.EffBG(), s.EffFG(), s.EffFont())
	}
	bad := terminalSlide{TextBG: "kaputt", TextFG: "#zzz", TextFont: "nix"}
	if bad.EffBG() != slideTextDefaultBG || bad.EffFG() != slideTextDefaultFG || bad.EffFont() != "system" {
		t.Error("ungültige Werte müssen auf den Standard zurückfallen")
	}
	set := terminalSlide{TextBG: "#1f4fd8", TextFG: "#ffffff", TextFont: "mono"}
	if set.EffBG() != "#1f4fd8" || set.EffFG() != "#ffffff" || set.EffFont() != "mono" {
		t.Error("gesetzte Werte müssen bleiben")
	}
	bg, fg, font := slideStyleJSON(s)
	if bg != "#000000" || fg != "#d0d0d0" || font != "system" {
		t.Errorf("slides.json Textfolie: %q %q %q", bg, fg, font)
	}
	if bg, fg, font = slideStyleJSON(terminalSlide{Kind: slideKindImage, TextBG: "#fff"}); bg != "" || fg != "" || font != "" {
		t.Error("nur Textfolien tragen das Aussehen in slides.json")
	}
}

func TestSlideContrast(t *testing.T) {
	if c := slideContrast("#000000", "#ffffff"); c < 20.9 || c > 21.1 {
		t.Errorf("Schwarz/Weiß = %.2f, erwartet 21", c)
	}
	if c := slideContrast("#000000", slideTextDefaultFG); c < slideTextMinContrast {
		t.Errorf("Standard hat zu wenig Kontrast: %.2f", c)
	}
	if c := slideContrast("#777777", "#808080"); c >= slideTextMinContrast {
		t.Errorf("fast gleiche Grautöne müssen unter %.0f liegen: %.2f", slideTextMinContrast, c)
	}
}

// Die Schriftenliste des Players (pdh-slides.js) muss zu der des Servers passen, und der Player darf nur Schlüssel daraus anwenden.
func TestSlideTextFontsMatchPlayer(t *testing.T) {
	js := readStatic(t, "../../web/static/ui/pdh-slides.js")
	for _, f := range slideTextFonts {
		if !strings.Contains(js, f.Key+": '"+f.CSS+"'") {
			t.Errorf("pdh-slides.js: Schriftart %q fehlt oder weicht ab", f.Key)
		}
		if strings.ContainsAny(f.CSS, ";{}<>\\") {
			t.Errorf("Schriftart %q enthält Sonderzeichen", f.Key)
		}
	}
	for _, want := range []string{"hasOwnProperty.call(TEXT_FONTS, s.font)", `/^#[0-9a-fA-F]{6}$/.test(s.bg)`, `/^#[0-9a-fA-F]{6}$/.test(s.fg)`, "stage.style.background = ''"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-slides.js enthält %q nicht", want)
		}
	}
}

// Das Formular der Textfolie hat die drei Felder, die Schnellfarben und die Kontrastwarnung.
func TestSlideFormTextStyleFields(t *testing.T) {
	tpl := readStatic(t, "../../web/templates/terminal_slide_form.gohtml")
	for _, want := range []string{`name="text_bg"`, `name="text_fg"`, `name="text_font"`, `id="sf-contrast"`, `id="sf-tprev"`, `range .Colors`, `range .Fonts`} {
		if !strings.Contains(tpl, want) {
			t.Errorf("terminal_slide_form.gohtml enthält %q nicht", want)
		}
	}
	for _, name := range []string{"Schwarz", "Dunkelgrau", "Weiß", "Blau", "Grün", "Rot", "Gelb", "Orange"} {
		found := false
		for _, c := range slideTextColors {
			found = found || c.Name == name
		}
		if !found {
			t.Errorf("Schnellfarbe %s fehlt", name)
		}
	}
}

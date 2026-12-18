package web

import (
	"strings"
	"testing"
	"unicode/utf8"

	"pdh/internal/modules/docdelivery"
)

// Die Kurzform der Wochentage kürzt nach Zeichen, nicht nach Bytes – auch in Sprachen mit
// mehrbytigen Buchstaben bleibt der Text gültiges UTF-8.
func TestWindowSummaryKeepsValidUTF8(t *testing.T) {
	for _, lang := range []string{"de", "en", "ro", "tr", "mk"} {
		s := windowSummary(lang, protoRule{WDays: []int{1, 2, 3, 4, 5}})
		if !utf8.ValidString(s) || s == "" || strings.ContainsRune(s, utf8.RuneError) {
			t.Errorf("%s: %q", lang, s)
		}
	}
}

// Der Schlüssel eines Ziels ist kurz, stabil und enthält keine Adressen im Klartext.
func TestTargetKeyIsHash(t *testing.T) {
	a := docdelivery.Target{Kind: docdelivery.KindMail, Emails: []string{"Person@Firma.de"}}
	b := docdelivery.Target{Kind: docdelivery.KindMail, Emails: []string{"person@firma.de"}}
	if a.Key() != b.Key() {
		t.Error("Groß-/Kleinschreibung ändert den Schlüssel")
	}
	if strings.Contains(a.Key(), "irma") || len(a.Key()) > 64 {
		t.Errorf("Schlüssel %q", a.Key())
	}
	if (docdelivery.Target{Kind: docdelivery.KindAttachment}).Key() != "attachment" {
		t.Error("Anhang-Schlüssel")
	}
}

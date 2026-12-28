package attachments

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestNormPath(t *testing.T) {
	for in, want := range map[string]string{
		`ticket\1\a.jpg`: "ticket/1/a.jpg", "uploads/ticket/1/a.jpg": "ticket/1/a.jpg", "/uploads/ticket/1/a.jpg": "ticket/1/a.jpg",
		`\uploads\ticket\1\a.jpg`: "ticket/1/a.jpg", "/ticket//1/a.jpg": "ticket/1/a.jpg", "ticket/1/a.jpg": "ticket/1/a.jpg",
		"uploads2/a.jpg": "uploads2/a.jpg", "": "", "uploads/": "",
	} {
		if got := NormPath(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

// Das gesuchte Stück steht in jeder Schreibweise der Adresse.
func TestLinkNeedle(t *testing.T) {
	for _, name := range []string{"1735400000000000000.jpg", "foto alt.jpg", "Prüfplan Größe+Maß.pdf", "a&b <Halle> \"3\".docx",
		"Mu\u0308ller-Plan.pdf", "Grundriss-Fu\u0308r.pdf", "100% fertig.pdf"} {
		n := LinkNeedle(`uploads\ticket\1\` + name)
		if n == "" {
			t.Errorf("%q: nichts zum Suchen", name)
		}
		composed := strings.ReplaceAll(name, "u\u0308", "ü")
		for _, w := range []string{name, composed, url.PathEscape(name), url.QueryEscape(name), url.PathEscape(composed), html.EscapeString(name),
			strings.ReplaceAll(url.PathEscape(name), "%C3", "%c3"), strings.ReplaceAll(name, "&", `\u0026`)} {
			if !strings.Contains(strings.ToLower(w), n) {
				t.Errorf("%q: %q steht nicht in %q", name, n, w)
			}
		}
	}
	for _, n := range []string{"0197f3c2-0000-7000-8000-000000000001", "1735400000000000000.jpg", "lan.pdf", "a.b1", "x-173540000000000.png"} {
		if !regexp.MustCompile(needleShape(n)).MatchString("vor " + n + " nach") {
			t.Errorf("%q: Vorauswahl %q passt nicht", n, needleShape(n))
		}
	}
	if n := LinkNeedle("ticket/1/ü.c"); n != "" {
		t.Errorf("zu kurzes Stück: %q", n)
	}
}

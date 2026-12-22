package extsync

import (
	"errors"
	"strings"
	"testing"
)

func TestExpandAckTextPDHNumber(t *testing.T) {
	if got := ExpandAckTextFull("Danke, {pdh_nummer} (extern {nummer}): {titel}", "17", "Pumpe", "ST-0012"); got != "Danke, ST-0012 (extern 17): Pumpe" {
		t.Errorf("ExpandAckTextFull = %q", got)
	}
	// ohne bekannte PDH-Nummer entfällt der Platzhalter ersatzlos; ExpandAckText lässt ihn stehen
	if got := ExpandAckTextFull("{pdh_nummer}|{nummer}", "5", "T", ""); got != "|5" {
		t.Errorf("leere PDH-Nummer: %q", got)
	}
	if got := ExpandAckText("{pdh_nummer}", "5", "T"); got != "{pdh_nummer}" {
		t.Errorf("ExpandAckText ändert {pdh_nummer}: %q", got)
	}
	// Titel, der wie ein Platzhalter aussieht, wird nicht nochmals ersetzt
	if got := ExpandAckTextFull("{titel}", "1", "{pdh_nummer}", "ST-0001"); got != "{pdh_nummer}" {
		t.Errorf("Titel wurde ersetzt: %q", got)
	}
}

func TestExpandAckText(t *testing.T) {
	cases := []struct{ in, nr, title, want string }{
		{"Danke für {nummer}", "17", "Pumpe", "Danke für 17"},
		{"{titel}: {nummer} {nummer}", "5", "Band", "Band: 5 5"},
		{"Unbekannt {foo} bleibt", "1", "x", "Unbekannt {foo} bleibt"},
		// Ein Titel, der wie ein Platzhalter aussieht, wird nicht noch einmal ersetzt.
		{"{titel}", "9", "{nummer}", "{nummer}"},
		// Reiner Text: keine Auswertung von Markup.
		{"<b>{titel}</b>", "1", "<script>", "<b><script></b>"},
		{"", "1", "x", ""},
	}
	for _, c := range cases {
		if got := ExpandAckText(c.in, c.nr, c.title); got != c.want {
			t.Errorf("ExpandAckText(%q) = %q, erwartet %q", c.in, got, c.want)
		}
	}
}

func TestAckReplyValidate(t *testing.T) {
	long := strings.Repeat("ä", AckMaxLen)
	for _, c := range []struct {
		name string
		a    *AckReply
		want error
	}{
		{"nil", nil, nil},
		{"aus ohne Text", &AckReply{}, nil},
		{"aus mit Text", &AckReply{Text: "x"}, nil},
		{"an mit Text", &AckReply{Enabled: true, Text: "Danke"}, nil},
		{"an ohne Text", &AckReply{Enabled: true}, ErrAckNoText},
		{"an nur Leerraum", &AckReply{Enabled: true, Text: " \r\n\t "}, ErrAckNoText},
		{"Obergrenze", &AckReply{Enabled: true, Text: long}, nil},
		{"zu lang", &AckReply{Enabled: true, Text: long + "x"}, ErrAckTooLong},
		{"zu lang ausgeschaltet", &AckReply{Text: long + "x"}, ErrAckTooLong},
	} {
		if err := c.a.Validate(); !errors.Is(err, c.want) && err != c.want {
			t.Errorf("%s: %v, erwartet %v", c.name, err, c.want)
		}
	}
	if err := (&AckReply{Enabled: true, Text: "a\x00b"}).Validate(); err == nil {
		t.Error("NUL-Zeichen wurden akzeptiert")
	}
}

func TestAckReplyActiveAndNormalize(t *testing.T) {
	if (*AckReply)(nil).Active() || (&AckReply{Enabled: true}).Active() || (&AckReply{Text: "x"}).Active() {
		t.Error("Active ohne Haken oder Text")
	}
	a := &AckReply{Enabled: true, Text: "  Zeile 1\r\nZeile 2\r  "}
	if !a.Active() {
		t.Error("Active mit Haken und Text")
	}
	if got := a.Normalized().Text; got != "Zeile 1\nZeile 2" {
		t.Errorf("Normalized: %q", got)
	}
}

func TestAckReplyRoundTrip(t *testing.T) {
	b, err := marshalAckReply(&AckReply{Enabled: true, Text: " Hallo "})
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseAckReply(b)
	if err != nil || got == nil || !got.Enabled || got.Text != "Hallo" {
		t.Fatalf("%+v %v", got, err)
	}
	if b, _ := marshalAckReply(nil); b != nil {
		t.Errorf("nil gespeichert als %s", b)
	}
	if got, err := parseAckReply([]byte("null")); got != nil || err != nil {
		t.Errorf("null: %v %v", got, err)
	}
	if _, err := parseAckReply([]byte("{kaputt")); err == nil {
		t.Error("kaputtes JSON gelesen")
	}
}

// Das Profil ohne Eingangsbestätigung hat denselben Fingerabdruck wie vorher (omitempty).
func TestAckReplyFingerprint(t *testing.T) {
	p := &Profile{Name: "x", TargetType: RefTicket}
	base := ProfileFingerprint(p, nil, nil)
	p.AckReply = &AckReply{Enabled: true, Text: "Hallo"}
	if ProfileFingerprint(p, nil, nil) == base {
		t.Error("Fingerabdruck ignoriert die Eingangsbestätigung")
	}
	p.AckReply = nil
	if ProfileFingerprint(p, nil, nil) != base {
		t.Error("Fingerabdruck ohne Eingangsbestätigung geändert")
	}
}

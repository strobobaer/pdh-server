package messenger

import (
	"context"
	"strings"
	"testing"
)

func TestParseCommandStrict(t *testing.T) {
	for _, c := range []struct {
		in, name, arg string
		known         bool
	}{
		{"/melden", CmdReport, "", true},
		{"/Melden@PDH_Bot Presse 3", CmdReport, "Presse 3", true},
		{"/report Presse", CmdReport, "Presse", true},
		{"/status", CmdStatus, "", true},
		{"/STATUS@x_bot", CmdStatus, "", true},
		{"/stop", CmdStop, "", true},
		{"/cancel", CmdCancel, "", true},
		{"/abbrechen", CmdCancel, "", true},
		{"/start ABCD-EFGH", CmdStart, "ABCD-EFGH", true},
		{"/foo", "", "", false},        // unbekannter Befehl
		{"/melden2", "", "", false},    // kein Präfix-Treffer
		{"/ melden", "", "", false},    // Leerzeichen nach dem Schrägstrich
		{"melden", "", "", false},      // ohne Schrägstrich kein Befehl
		{"hallo /status", "", "", false}, // Befehl mitten im Text zählt nicht
		{"", "", "", false},
		{"/drop table", "", "", false},
	} {
		name, arg, known := ParseCommand(c.in)
		if name != c.name || arg != c.arg || known != c.known {
			t.Errorf("%q: %q %q %v, erwartet %q %q %v", c.in, name, arg, known, c.name, c.arg, c.known)
		}
	}
}

func TestStartLinkOnlyCarriesTheOneTimeCode(t *testing.T) {
	code, err := NewCode()
	if err != nil {
		t.Fatal(err)
	}
	l := StartLink("PDH_Werk_Bot", code)
	if l != "https://t.me/PDH_Werk_Bot?start="+code {
		t.Fatalf("Link: %q", l)
	}
	// Kleinschreibung und Trennstrich im Code werden vereinheitlicht
	if StartLink("PDH_Werk_Bot", strings.ToLower(FormatCode(code))) != l {
		t.Error("Code nicht vereinheitlicht")
	}
	// keine Erfindungen: ungültiger Code oder unplausibler Bot-Name ergibt keinen Link
	for _, bad := range [][2]string{
		{"PDH_Werk_Bot", "XYZ"}, {"PDH_Werk_Bot", ""}, {"", code}, {"a b", code}, {"bot/../x", code},
		{"bot?x=1", code}, {"123bot", code}, {"abcd", code}, {"x@y", code},
	} {
		if got := StartLink(bad[0], bad[1]); got != "" {
			t.Errorf("StartLink(%q, %q) = %q", bad[0], bad[1], got)
		}
	}
	// der Link enthält weder Token noch Doppelpunkt-Folge eines Tokens
	if strings.Contains(l, ":AAA") || strings.Count(l, "?") != 1 {
		t.Errorf("Link verdächtig: %q", l)
	}
}

func TestOneTimeCodesAreFreshAndNeverGuessable(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		c, err := NewCode()
		if err != nil || len(c) != 8 {
			t.Fatalf("Code %q %v", c, err)
		}
		if seen[c] {
			t.Fatal("Code wiederholt sich")
		}
		seen[c] = true
		// im Link nur Zeichen aus dem festen Alphabet (kein Erraten über Sonderzeichen)
		for _, r := range c {
			if !strings.ContainsRune(codeAlphabet, r) {
				t.Fatalf("Zeichen %q außerhalb des Alphabets", r)
			}
		}
	}
	// gespeichert wird nur der Hash, und er verrät den Code nicht
	c, _ := NewCode()
	if h := CodeHash(c); strings.Contains(h, c) || len(h) != 64 {
		t.Error("Hash")
	}
}

func TestQRSVG(t *testing.T) {
	link := StartLink("PDH_Werk_Bot", "ABCDEFGH")
	svg, err := QRSVG(link)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") || !strings.Contains(svg, "<path") {
		t.Fatalf("keine SVG-Grafik: %.80s", svg)
	}
	// nichts Aktives und nie der Text selbst in der Grafik
	for _, bad := range []string{"<script", "onload", "javascript:", "t.me", "ABCDEFGH", "href"} {
		if strings.Contains(svg, bad) {
			t.Errorf("SVG enthält %q", bad)
		}
	}
	// gleiches Eingabe, gleiche Grafik; anderer Code, andere Grafik
	again, _ := QRSVG(link)
	other, _ := QRSVG(StartLink("PDH_Werk_Bot", "ABCDEFGJ"))
	if again != svg || other == svg {
		t.Error("Grafik hängt nicht vom Text ab")
	}
}

func TestCleanInputAndClip(t *testing.T) {
	if got := CleanInput("  Pumpe\u0000 kaputt\t‮x\r\nzweite Zeile ", 100); got != "Pumpe  kaputt  x \nzweite Zeile" && got != "Pumpe  kaputt  x  \nzweite Zeile" {
		// Steuer- und Umkehrzeichen werden zu Leerzeichen, Zeilenumbruch bleibt
		if strings.ContainsAny(got, "\x00\t\r‮") || !strings.Contains(got, "\nzweite Zeile") {
			t.Errorf("CleanInput: %q", got)
		}
	}
	if got := CleanInput(strings.Repeat("ä", 50), 10); len([]rune(got)) != 10 {
		t.Errorf("gekürzt: %d", len([]rune(got)))
	}
	if got := Clip(strings.Repeat("ö", 5000), MaxTextLen); len([]rune(got)) != MaxTextLen {
		t.Errorf("Clip: %d", len([]rune(got)))
	}
	// HTML und Markdown bleiben reiner Text: es wird nichts umgeschrieben und nie parse_mode gesendet
	if got := CleanInput("<b>*x*</b> [a](http://x)", 100); got != "<b>*x*</b> [a](http://x)" {
		t.Errorf("Text verändert: %q", got)
	}
}

func TestTelegramSendHasNoParseModeAndClips(t *testing.T) {
	var sent map[string]any
	tg, _ := tgServer(t, func(m string, b map[string]any) (int, any) {
		if m == "sendMessage" {
			sent = b
		}
		return 200, map[string]any{"ok": true, "result": map[string]any{"message_id": 3}}
	})
	if _, err := tg.Send(context.Background(), "1", "<b>fett</b> "+strings.Repeat("x", 6000)); err != nil {
		t.Fatal(err)
	}
	if _, has := sent["parse_mode"]; has {
		t.Error("parse_mode darf nie gesetzt sein")
	}
	if s, _ := sent["text"].(string); len([]rune(s)) > MaxTextLen {
		t.Errorf("Text nicht gekürzt: %d", len([]rune(s)))
	}
}

func TestTelegramUpdatesReplyAndMedia(t *testing.T) {
	tg, _ := tgServer(t, func(m string, b map[string]any) (int, any) {
		return 200, map[string]any{"ok": true, "result": []any{
			map[string]any{"update_id": 1, "message": map[string]any{"text": "Danke", "chat": map[string]any{"id": 5, "type": "private"},
				"reply_to_message": map[string]any{"message_id": 77}}},
			map[string]any{"update_id": 2, "message": map[string]any{"caption": "Foto der Pumpe", "photo": []any{map[string]any{"file_id": "x"}},
				"chat": map[string]any{"id": 5, "type": "private"}}},
		}}
	})
	ups, err := tg.Updates(context.Background(), 0, 0)
	if err != nil || len(ups) != 2 {
		t.Fatalf("%+v %v", ups, err)
	}
	if ups[0].ReplyTo != "77" || ups[0].Media || ups[0].Text != "Danke" {
		t.Errorf("Antwort: %+v", ups[0])
	}
	if !ups[1].Media || ups[1].Text != "Foto der Pumpe" || ups[1].ReplyTo != "" {
		t.Errorf("Foto: %+v", ups[1])
	}
}

func TestCommandTextsComplete(t *testing.T) {
	keys := []string{"help", "noreport", "askasset", "assetnone", "assetpick", "askkind", "asktext", "textshort", "created", "createfail",
		"reportrate", "cancelled", "nodialog", "media", "statushead", "statushigh", "statusdue", "statusnone", "statusmore", "statusfail",
		"commentok", "commentno", "commentfail", "replyunknown", "slow", "via"}
	for _, k := range keys {
		for _, l := range langs {
			if botText[k][l] == "" {
				t.Errorf("Text %q fehlt in %s", k, l)
			}
		}
		if strings.Contains(botText[k]["de"], "Telegram") && k != "via" && k != "help" && k != "noreport" {
			continue
		}
	}
	for _, l := range langs {
		if h := Bot(l, "help"); strings.Contains(h, "noch nicht") || strings.Contains(h, "not available yet") {
			t.Errorf("Hilfetext %s ist veraltet: %q", l, h)
		}
		// die Hilfe nennt alle Befehle
		for _, c := range []string{"/melden", "/status", "/hilfe", "/stopp", "/abbrechen"} {
			if !strings.Contains(Bot(l, "help"), c) {
				t.Errorf("Hilfe %s ohne %s", l, c)
			}
		}
	}
	if got := Botf("de", "created", "{nr}", "ST-0012", "{link}", ""); !strings.Contains(got, "ST-0012") || strings.Contains(got, "{") {
		t.Errorf("Botf: %q", got)
	}
}

package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Jeder Text, den pdh-chat-archive.js über T(…) bzw. F(…) holt, steht im Datenblock pdh-boot
// und in allen vier Übersetzungsdateien.
func TestChatArchiveTextsInBootAndI18n(t *testing.T) {
	js := uiFile(t, "pdh-chat-archive.js")
	boot := readTemplate(t, "widgets/frame_shared.gohtml")
	re := regexp.MustCompile(`\b[TF]\('((?:[^'\\]|\\.)*)'`)
	found := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(js, -1) {
		found[strings.ReplaceAll(m[1], `\'`, "'")] = true
	}
	if len(found) < 15 {
		t.Fatalf("zu wenige Texte erkannt: %d", len(found))
	}
	tr := map[string]map[string]string{}
	for _, l := range []string{"en", "ro", "tr", "mk"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "web", "i18n", l+".json"))
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s.json: %v", l, err)
		}
		tr[l] = m
	}
	for k := range found {
		q, _ := json.Marshal(k)
		if !strings.Contains(boot, string(q)+" (t ") {
			t.Errorf("Text %q fehlt im Datenblock pdh-boot (frame_shared.gohtml)", k)
		}
		for l, m := range tr {
			if m[k] == "" {
				t.Errorf("Text %q fehlt in %s.json", k, l)
			}
			if strings.Count(m[k], "%s") != strings.Count(k, "%s") {
				t.Errorf("%s.json: %q – Zahl der %%s weicht ab", l, k)
			}
		}
	}
}

// Menüband, Skript und Seite hängen zusammen: Aktion bekannt, Skript im Rahmen, Seite bindet das Modul ein.
func TestChatArchiveWiring(t *testing.T) {
	known := false
	for _, a := range ribbonActions {
		known = known || a == "chat-arch"
	}
	if !known {
		t.Error("chat-arch fehlt in ribbonActions")
	}
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "'chat-arch'") {
		t.Error("pdh-frame.js kennt die Aktion chat-arch nicht")
	}
	page := readTemplate(t, "chat.gohtml")
	for _, s := range []string{`uiURL "pdh-chat-archive.js"`, `uiURL "pdh-chat-archive.css"`, "PdhChatArchive(", "case 'archive'", "S.archiveView"} {
		if !strings.Contains(page, s) {
			t.Errorf("chat.gohtml ohne %q", s)
		}
	}
	css := uiFile(t, "pdh-chat-archive.css")
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`).MatchString(css) {
		t.Error("pdh-chat-archive.css: feste Farbwerte, bitte Variablen aus tokens.css")
	}
}

func TestChatIsUUID(t *testing.T) {
	for s, want := range map[string]bool{
		"01a29c2d-68b3-74db-84b5-1564b19e2a91": true,
		"01A29C2D-68B3-74DB-84B5-1564B19E2A91": true,
		"":                                     false,
		"01a29c2d68b374db84b51564b19e2a91":     false,
		"01a29c2d-68b3-74db-84b5-1564b19e2a9g": false,
		"'; DROP TABLE x; --":                  false,
	} {
		if chatIsUUID(s) != want {
			t.Errorf("chatIsUUID(%q) = %v", s, !want)
		}
	}
}

// Jede Abfrage, die Nachrichten für die Person ausgibt, blendet Archiviertes aus.
func TestChatQueriesHideArchived(t *testing.T) {
	for _, f := range []string{"chat.go", "chat_actions.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "chat_message_hidden") && !strings.Contains(string(b), "chatNotHidden(") {
			t.Errorf("%s blendet Archiviertes nicht aus", f)
		}
	}
	if !strings.Contains(chatNotHidden("$9::uuid"), "xh.user_id = $9::uuid") {
		t.Error("chatNotHidden bindet die Person nicht")
	}
}

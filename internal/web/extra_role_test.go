package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var unlockDataRe = regexp.MustCompile(`(?s)<script type="application/json" id="pdh-unlock-data">(.*?)</script>`)

// Die Seite „Abteilung freigeben“ trägt die Popup-Daten als gültiges JSON (auch mit Anführungszeichen und Zeichen
// wie „<“ in den Feldern) – nur wenn das Popup gebraucht wird.
func TestExtraRolePopupPage(t *testing.T) {
	d := AdminHomeData{BaseData: BaseData{Title: "Abteilung freigeben", Page: "dept-unlock"}, Dept: "d1", DeptName: "Werk <A> \"1\"", Next: "/x?a=1&b=2"}
	if strings.Contains(renderFrameForTest(t, "abteilung_freigeben", d), "pdh-unlock-data") {
		t.Fatal("ohne Popup keine Popup-Daten")
	}
	d.Popup = &extraPopup{Dept: "d1", DeptName: d.DeptName, Title: "Abteilung freigeben", Text: "Text </script><b>", Submit: "Freigeben", Cancel: "Abbrechen",
		Next: "/x?a=1&b=2", Replay: &extraReplay{Action: "/y", Fields: [][2]string{{"a", "1"}, {"b", "<2>"}}}}
	page := renderFrameForTest(t, "abteilung_freigeben", d)
	m := unlockDataRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("Popup-Daten fehlen")
	}
	var got extraPopup
	if err := json.Unmarshal([]byte(m[1]), &got); err != nil {
		t.Fatalf("Popup-Daten kein JSON: %v\n%s", err, m[1])
	}
	if got.Dept != "d1" || got.Text != d.Popup.Text || got.Replay == nil || got.Replay.Fields[1][1] != "<2>" || got.Next != d.Popup.Next {
		t.Fatalf("Popup-Daten verändert: %+v", got)
	}
	if strings.Contains(m[1], "</script>") {
		t.Fatal("Skriptende im Datenblock")
	}
}

// Das Skript hat keine Vorlagen-Syntax, nimmt Texte vom Server und ist in beiden Rahmen eingebunden; das Stilblatt nutzt
// nur Gestaltungswerte aus tokens.css (keine festen Farben).
func TestExtraRoleScriptAndStyle(t *testing.T) {
	dir := filepath.Join("..", "..", "web", "static", "ui")
	js, err := os.ReadFile(filepath.Join(dir, "pdh-unlock.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "{{") {
		t.Error("pdh-unlock.js enthält Vorlagen-Syntax")
	}
	for _, want := range []string{"X-PDH-Unlock", "htmx:responseError", "pdh-unlock-data", "/abteilung/freigeben", "popup=1"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("pdh-unlock.js ohne %q", want)
		}
	}
	css, err := os.ReadFile(filepath.Join(dir, "pdh-unlock.css"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(|hsla?\(`).Match(css) {
		t.Error("pdh-unlock.css: feste Farbwerte – bitte Variablen aus tokens.css")
	}
	if uiTypes[".css"] == "" || uiTypes[".js"] == "" {
		t.Error("uiTypes ohne .css/.js")
	}
	for _, newFrame := range []bool{false, true} {
		if !strings.Contains(renderFrameForTest(t, "server_config", frameTestData(newFrame)), "pdh-unlock.js") {
			t.Errorf("neuer Rahmen %v: pdh-unlock.js nicht eingebunden", newFrame)
		}
	}
}

// Seitenaufruf und Hintergrundaufruf werden unterschieden.
func TestExtraWantsPage(t *testing.T) {
	r := httptest.NewRequest("GET", "/x", nil)
	r.Header.Set("Accept", "text/html,application/xhtml+xml")
	if !extraWantsPage(r) {
		t.Fatal("Browser-Navigation ist eine Seite")
	}
	r.Header.Set("HX-Request", "true")
	if extraWantsPage(r) {
		t.Fatal("htmx ist kein Seitenaufruf")
	}
	r2 := httptest.NewRequest("GET", "/x", nil)
	r2.Header.Set("Accept", "application/json")
	if extraWantsPage(r2) {
		t.Fatal("JSON ist kein Seitenaufruf")
	}
}

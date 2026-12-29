package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// „Später“ am Zwei-Faktor-Hinweis gilt bis zur nächsten Anmeldung.
func TestTwoFactorHintLater(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: twoFAHintCookie, Value: "u1"})
	if !twoFactorHintFor(r, "u1") {
		t.Fatal("Hinweis fehlt nach der Anmeldung")
	}
	r.AddCookie(&http.Cookie{Name: twoFALaterCookie, Value: "1"})
	if twoFactorHintFor(r, "u1") {
		t.Error("„Später“ wirkt nicht")
	}
	w := httptest.NewRecorder()
	markTwoFactorHint(w, "u1")
	reset := false
	for _, c := range w.Result().Cookies() {
		reset = reset || c.Name == twoFALaterCookie && c.MaxAge < 0
	}
	if !reset {
		t.Error("eine neue Anmeldung hebt „Später“ nicht auf")
	}
	b, err := os.ReadFile("../../web/templates/widgets/frame_new.gohtml")
	if err != nil || !strings.Contains(string(b), twoFALaterCookie+"=1") {
		t.Errorf("der Knopf „Später“ setzt %s nicht (%v)", twoFALaterCookie, err)
	}
}

// Dateien aus dem Menüband laden, ohne ein leeres Fenster zu öffnen.
func TestRibbonDownloadLink(t *testing.T) {
	var b strings.Builder
	if err := loadTestTemplates(t).ExecuteTemplate(&b, "frame-ribbon-item", ribbonItem{Label: "Word", Icon: "ti-file", Href: "/x?datei=word", Download: true}); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, " download ") || strings.Contains(out, "_blank") {
		t.Error(out)
	}
}

func TestSizesUseComma(t *testing.T) {
	for n, want := range map[int64]string{5 << 10: "5 KB", 4<<20 + 943718: "4,9 MB", 3 << 29: "1,5 GB"} {
		if got := humanSize(n); got != want {
			t.Errorf("%d: %q statt %q", n, got, want)
		}
	}
}

// Der Hinweis steht als eigene Zeile über dem Inhalt und verdeckt nie einen Knopf (z. B. „Anlegen“ unten rechts); er bleibt im Rahmen, nicht im Inhalt.
func TestTwoFactorHintInFlow(t *testing.T) {
	raw, err := os.ReadFile("../../web/templates/frame.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	page := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.Contains(page, "{{template \"frame-2fa-hint\" .}}\n    <main class=\"main\">") {
		t.Error("der Hinweis muss direkt vor dem Inhalt stehen")
	}
	css := uiFile(t, "frame.css")
	at := strings.Index(css, ".tfa-hint{")
	if at < 0 || strings.Contains(css, "tfa-hint{position:") || strings.Contains(css[at:at+strings.Index(css[at:], "}")], "position:") {
		t.Error("der Hinweis schwebt über dem Inhalt")
	}
}

func TestLegalRegisterNamesDateField(t *testing.T) {
	s := legalSource{InRegister: true, Grp: "gesetz", Citation: "§ 1", URL: "https://example.org", Edition: "x"}
	for field, set := range map[string]func(*legalSource){"valid_from": func(s *legalSource) { s.ValidFrom = "31.12.2026" }, "valid_to": func(s *legalSource) { s.ValidTo = "31.12.2026" }} {
		x := s
		set(&x)
		if err := checkLegalRegister(x); errField(err) != field {
			t.Errorf("%s: Feld %q (%v)", field, errField(err), err)
		}
	}
}

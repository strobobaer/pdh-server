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

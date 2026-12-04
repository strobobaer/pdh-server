package web

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Meldungen aus dem Lagerkern stehen auf den Lagerseiten mit großem Anfang; der Kern behält seine Texte
// (Schnittstelle und Protokoll kennen sie so).
func TestStockMessagesStartUpper(t *testing.T) {
	core := errors.New("position 2 (6205): nicht genug bestand am lagerplatz (vorhanden: 3)")
	const want = "Position 2 (6205): nicht genug bestand am lagerplatz (vorhanden: 3)"
	for name, show := range map[string]func(w *httptest.ResponseRecorder){
		"Material buchen, Umbuchen": func(w *httptest.ResponseRecorder) {
			bookBackTo(w, httptest.NewRequest("POST", "/", nil), "/inventory/book", url.Values{}, "", core)
		},
		"Ersatzteil": func(w *httptest.ResponseRecorder) {
			partRedirect(w, httptest.NewRequest("POST", "/", nil), "x", "stock", "", core)
		},
		"Lieferschein": func(w *httptest.ResponseRecorder) { scanBack(w, httptest.NewRequest("POST", "/", nil), "", "", core) },
		"Lagerort":     func(w *httptest.ResponseRecorder) { storageBack(w, httptest.NewRequest("POST", "/", nil), "", core) },
		"Sammelanlegen": func(w *httptest.ResponseRecorder) {
			storageBulkBack(w, httptest.NewRequest("POST", "/", nil), "", "", core)
		},
	} {
		w := httptest.NewRecorder()
		show(w)
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		got := u.Query().Get("err") + u.Query().Get("bulkerr")
		if got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := (&Handler{}).storageErrText(httptest.NewRequest("POST", "/", nil), errors.New("ganz oben stehen nur Lagerorte")); got != "Ganz oben stehen nur Lagerorte" {
		t.Errorf("Lagerort bearbeiten: %q", got)
	}
	// schon groß, Anführung oder Ziffer am Anfang: unverändert
	for _, s := range []string{"Diese Teilenummer ist bereits vergeben", "„Fach 1“ enthält Plätze", "3 Positionen fehlen", ""} {
		if got := upperFirst(s); got != s {
			t.Errorf("%q → %q", s, got)
		}
	}
	if got := friendlyPartError(errors.New("ähnliche nummer")); got != "Ähnliche nummer" {
		t.Errorf("Umlaut: %q", got)
	}
}

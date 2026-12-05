package web

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"pdh/pkg/database"
)

// Meldungen aus dem Lagerkern stehen auf den Lagerseiten mit großem Anfang; der Kern behält seine Texte
// (Schnittstelle und Protokoll kennen sie so).
func TestStockMessagesStartUpper(t *testing.T) {
	core := errors.New("position 2 (6205): nicht genug bestand am lagerplatz (vorhanden: 3)")
	const want = "Position 2 (6205): nicht genug bestand am lagerplatz (vorhanden: 3)"
	shows := map[string]func(w *httptest.ResponseRecorder, err error){
		"Material buchen, Umbuchen": func(w *httptest.ResponseRecorder, err error) {
			bookBackTo(w, httptest.NewRequest("POST", "/", nil), "/inventory/book", url.Values{}, "", err)
		},
		"Ersatzteil": func(w *httptest.ResponseRecorder, err error) {
			partRedirect(w, httptest.NewRequest("POST", "/", nil), "x", "stock", "", err)
		},
		"Lieferschein": func(w *httptest.ResponseRecorder, err error) {
			scanBack(w, httptest.NewRequest("POST", "/", nil), "", "", err)
		},
		"Lagerort": func(w *httptest.ResponseRecorder, err error) {
			storageBack(w, httptest.NewRequest("POST", "/", nil), "", err)
		},
		"Sammelanlegen": func(w *httptest.ResponseRecorder, err error) {
			storageBulkBack(w, httptest.NewRequest("POST", "/", nil), "", "", err)
		},
	}
	for name, show := range shows {
		w := httptest.NewRecorder()
		show(w, core)
		u, err := url.Parse(w.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		got := u.Query().Get("err") + u.Query().Get("bulkerr")
		if got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	// Datenbanktexte stehen auf keiner dieser Seiten, Ablehnungen aus Auslösern schon
	raw := &pgconn.PgError{Severity: "ERROR", Code: "42P01", Message: `relation "x" does not exist`}
	trigger := &pgconn.PgError{Severity: "ERROR", Code: "P0001", Message: "Am Lagerort „Fach 1“ läuft eine Inventur"}
	for name, show := range shows {
		for _, c := range []struct {
			err  error
			want string
		}{{raw, database.GeneralText}, {fmt.Errorf("position 2: %w", raw), database.GeneralText}, {trigger, trigger.Message}} {
			w := httptest.NewRecorder()
			show(w, c.err)
			u, _ := url.Parse(w.Header().Get("Location"))
			if got := u.Query().Get("err") + u.Query().Get("bulkerr"); got != c.want {
				t.Errorf("%s: %q, erwartet %q", name, got, c.want)
			}
		}
	}
	if got := friendlyPartError(errors.New(`ERROR: duplicate key value violates unique constraint "idx_spare_partno" (SQLSTATE 23505)`)); got != "Diese Teilenummer ist bereits vergeben" {
		t.Errorf("doppelte Nummer: %q", got)
	}
	// ein gesperrtes Bild aus dem Netz ist kein Fehler der Datenbank
	if _, _, _, err := downloadImage(context.Background(), "http://127.0.0.1:1/bild.png"); err == nil || !strings.HasPrefix(friendlyPartError(err), "Bild konnte nicht geladen werden: ") {
		t.Errorf("Bild: %v", err)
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

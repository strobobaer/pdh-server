package inventory

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/pkg/response"
)

// Ohne verdrahtete Prüffunktion darf niemand Material am Vorgang reservieren oder entfernen.
func TestPendingPartCheck(t *testing.T) {
	var none PendingPartCheck
	if code, msg := none.Reserve(nil, "v", "t", "o"); code != http.StatusServiceUnavailable || msg == "" {
		t.Errorf("reservieren ohne Prüfung: %d %q", code, msg)
	}
	if code, msg := none.Remove(nil, "v"); code != http.StatusServiceUnavailable || msg == "" {
		t.Errorf("entfernen ohne Prüfung: %d %q", code, msg)
	}
	var got []string
	check := PendingPartCheck(func(_ *http.Request, id, part, node string) (int, string) {
		got = append(got, id+"|"+part+"|"+node)
		return 0, ""
	})
	// Teil und Ort leer hieße für die Prüffunktion „entfernen“ – so weit darf ein Reservieren nie kommen
	for _, c := range [][2]string{{"", ""}, {" ", " "}, {"t", " "}, {"", "o"}} {
		if code, _ := check.Reserve(nil, "v", c[0], c[1]); code != http.StatusBadRequest {
			t.Errorf("reservieren mit %q: %d", c, code)
		}
	}
	if code, _ := check.Reserve(nil, "v", "t", "o"); code != 0 {
		t.Errorf("reservieren: %d", code)
	}
	if code, _ := check.Remove(nil, "v"); code != 0 {
		t.Errorf("entfernen: %d", code)
	}
	if want := "v|t|o v||"; strings.Join(got, " ") != want {
		t.Errorf("Prüffunktion gefragt mit %q, erwartet %q", got, want)
	}
}

// Die Ablehnungen bringen ihren HTTP-Code in die Antwort der Module mit.
func TestRecordErrorStatus(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
	}{{ErrRecordUnknown, 404}, {ErrRecordClosed, 409}, {ErrRecordArchived, 423}, {ErrPendingUnknown, 404},
		{fmt.Errorf("reservieren: %w", ErrRecordClosed), 409}, {errors.New("nicht genug Bestand"), 400}} {
		w := httptest.NewRecorder()
		response.Fail(w, http.StatusBadRequest, c.err)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.err.Error()) {
			t.Errorf("%v: %d %s, erwartet %d", c.err, w.Code, w.Body.String(), c.code)
		}
	}
}

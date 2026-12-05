package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
)

// Dateien an Einträgen: Kopfzeile des Abrufs, Sperren nach Status und die Schnittstelle.

func TestObligationDisposition(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"Bericht.pdf", `attachment; filename=Bericht.pdf; filename*=UTF-8''Bericht.pdf`},
		{"Prüfbericht Größe.pdf", `attachment; filename=Pr_fbericht_Gr__e.pdf; filename*=UTF-8''Pr%C3%BCfbericht%20Gr%C3%B6%C3%9Fe.pdf`},
		{"a\"b\r\nX-Evil: 1.pdf", `attachment; filename=a_b__X-Evil__1.pdf; filename*=UTF-8''a%22b%0D%0AX-Evil%3A%201.pdf`},
		{"x'y*(z).txt", `attachment; filename=x_y__z_.txt; filename*=UTF-8''x%27y%2A%28z%29.txt`},
		{"", `attachment; filename=datei; filename*=UTF-8''datei`},
	} {
		got := obligationDisposition(tc.name)
		if got != tc.want {
			t.Errorf("%q: %q, erwartet %q", tc.name, got, tc.want)
		}
		if strings.ContainsAny(got, "\r\n\"") {
			t.Errorf("%q: Steuerzeichen oder Anführungszeichen in %q", tc.name, got)
		}
	}
}

// Dieselbe Sperrregel wie beim Ändern des Eintrags (Aufgabe 3): ersetzt und freigegeben gesperrt.
func TestObligationLockErr(t *testing.T) {
	for _, tc := range []struct {
		kind, status string
		want         error
	}{
		{"specification", "draft", nil},
		{"specification", "released", errObligationLocked},
		{"specification", "accepted", errObligationLocked},
		{"specification", "superseded", errObligationSuperseded},
		{"inspection", "", nil},
		{"cybersecurity", "", nil},
	} {
		if got := obligationLockErr(tc.kind, tc.status); got != tc.want {
			t.Errorf("%s/%s: %v, erwartet %v", tc.kind, tc.status, got, tc.want)
		}
	}
	// Nachweise bleiben am freigegebenen Pflichtenheft möglich, am ersetzten nicht
	if err := obligationLogFileLockErr("specification", "released"); err != nil {
		t.Errorf("Nachweis-Datei am freigegebenen Pflichtenheft: %v", err)
	}
	if err := obligationLogFileLockErr("specification", "superseded"); err != errObligationSuperseded {
		t.Errorf("Nachweis-Datei am ersetzten Pflichtenheft: %v", err)
	}
}

// Die Arten der Anhänge, die nicht nach Nextcloud gespiegelt werden, und die gesperrten Ordner
// unter /uploads sind dieselben.
func TestObligationPrivateRefsConsistent(t *testing.T) {
	for _, ref := range []string{refObligation, refObligationLog} {
		if attachments.Mirrored(ref) {
			t.Errorf("%s: wird gespiegelt", ref)
		}
		if !uploadsHidden("/uploads/" + ref + "/x/1.pdf") {
			t.Errorf("%s: unter /uploads nicht gesperrt", ref)
		}
	}
	if !attachments.Mirrored("ticket") || !attachments.Mirrored("infrastructure") {
		t.Error("normale Anhänge werden nicht mehr gespiegelt")
	}
}

// Schnittstelle: Anhänge der Einträge sind über /api/v1/attachments weder lesbar noch anlegbar.
func TestAttachmentAPIRefusesObligation(t *testing.T) {
	h := &Handler{}
	const id = "01900000-0000-7000-8000-000000000001"
	for _, ref := range []string{refObligation, refObligationLog} {
		if code, _ := h.apiAttachmentList(httptest.NewRequest("GET", "/", nil), ref, id); code != http.StatusNotFound {
			t.Errorf("Liste %s: %d, erwartet 404", ref, code)
		}
		// auch andere Schreibweisen derselben Art (die Datenbank vergleicht genau, die Sperre nicht)
		if code, _ := h.apiAttachmentList(httptest.NewRequest("GET", "/", nil), strings.ToUpper(ref), id); code != http.StatusNotFound {
			t.Errorf("Liste %s (groß): %d, erwartet 404", ref, code)
		}
		req := obFileReqAs(httptest.NewRequest("POST", "/", nil))
		if code, _ := h.apiAttachmentWrite(req, ref, id); code != http.StatusBadRequest {
			t.Errorf("Anlegen %s: %d, erwartet 400", ref, code)
		}
	}
	for _, ref := range []string{"ticket", "fault", "infrastructure", "inventory"} {
		if code, _ := h.apiAttachmentList(httptest.NewRequest("GET", "/", nil), ref, id); code != 0 {
			t.Errorf("Liste %s: %d, erwartet frei (0)", ref, code)
		}
	}
}

func obFileReqAs(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "01900000-0000-7000-8000-000000000002", Role: users.Role("admin")}))
}
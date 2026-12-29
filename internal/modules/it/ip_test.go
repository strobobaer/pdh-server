package it

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Die Prüfung liegt im Dienst: Auch POST /api/v1/it nimmt nur eine Adresse ohne Zone an (ohne Datenbank: abgelehnt wird vorher).
func TestCreateRejectsBadIP(t *testing.T) {
	h := NewHandler(NewService(NewRepository(nil)))
	for _, bad := range []string{"999.1.1", "server01", "192.0.2.1/24", "fe80::1%eth0"} {
		w := httptest.NewRecorder()
		h.Create(w, httptest.NewRequest("POST", "/api/v1/it", strings.NewReader(`{"name":"x","type":"server","ip_address":"`+bad+`"}`)))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "keine gültige IP-Adresse") {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	var e *IPError
	if _, err := CheckIP("x", "y"); !errors.As(err, &e) {
		t.Errorf("anderer Wert: %v", err)
	}
	if s, err := CheckIP(" fe80::1%eth0 ", "fe80::1%eth0"); err != nil || s != "fe80::1%eth0" {
		t.Errorf("unveränderter Altwert: %q %v", s, err)
	}
}

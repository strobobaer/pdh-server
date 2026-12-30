package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Automatische Zustellung: Was der Drucker sicher nicht angenommen hat, ist ein Fehler (wird wiederholt); nur ein wirklich
// offener Ausgang heißt „unklar“ und wird nie von selbst wiederholt.
func TestDelivPrintErrorStates(t *testing.T) {
	printerAllowLoopback = true
	defer func() { printerAllowLoopback = false }()
	ipp := func(status uint16) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/ipp")
			w.Write([]byte{2, 0, byte(status >> 8), byte(status), 0, 0, 0, 1, 3})
		}
	}
	for name, c := range map[string]struct {
		h       http.HandlerFunc
		unclear bool
	}{
		"falscher Pfad":        {func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }, false},
		"Format abgelehnt":     {ipp(0x040A), false},
		"Serverfehler":         {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }, true},
		"Fehler beim Drucken":  {ipp(0x0500), true},
		"Antwort nicht lesbar": {func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) }, true},
	} {
		srv := httptest.NewServer(c.h)
		_, err := ippPrintPDF(context.Background(), ippTarget{HTTPURL: srv.URL, PrinterURI: "ipp://drucker/ipp/print"}, "Probe", []byte("%PDF-1.4"), 1)
		srv.Close()
		if err == nil {
			t.Fatalf("%s: kein Fehler", name)
		}
		if got := delivPrintError(err); isDelivUnclear(got) != c.unclear || !c.unclear && !strings.HasPrefix(got.Error(), "Nicht gedruckt: ") {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := delivPrintError(printerUnreached(context.DeadlineExceeded)); isDelivUnclear(got) || got.Error() != "Nicht gedruckt: "+msgPrinterSilent+"." {
		t.Errorf("nicht erreicht: %v", got)
	}
	if got := delivPrintError(printerFault{msg: msgPrinterBroken, sent: true}); !isDelivUnclear(got) {
		t.Errorf("abgebrochen: %v", got)
	}
}

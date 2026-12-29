package web

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
)

func TestPrintCount(t *testing.T) {
	for in, want := range map[string]int{"1": 1, " 7 ": 7, "50": 50, "0": -1, "-3": -1, "51": -1, "": -1, "2,5": -1, "2.5": -1, "99999999999999999999": -1} {
		n, err := printCount(url.Values{"copies": {in}}, "copies", "Anzahl", 1, 1, 50)
		if (err != nil) != (want < 0) || (err == nil && n != want) {
			t.Errorf("%q: %d %v", in, n, err)
		}
		if err != nil && (errField(err) != "copies" || !strings.Contains(err.Error(), "von 1 bis 50")) {
			t.Errorf("%q: %q am Feld %q", in, err, errField(err))
		}
	}
	if c, s, err := labelCounts(url.Values{}); c != 1 || s != 0 || err != nil {
		t.Errorf("ohne Angaben: %d %d %v", c, s, err)
	}
}

// Der Server selbst ist nie ein Drucker; „bitte nachsehen“ nur, wenn etwas gesendet worden sein kann.
func TestPrinterFaults(t *testing.T) {
	err := rawSend(context.Background(), "127.0.0.1", "9100", []byte("x"))
	if got := printerErrText("", err); got != msgPrinterAddr {
		t.Errorf("RAW an den Server selbst: %q", got)
	}
	if _, err := zebraQuery(context.Background(), "127.0.0.1", "9100", "~HI", 1); printerErrText("", err) != msgPrinterAddr {
		t.Errorf("Zebra an den Server selbst: %v", err)
	}
	printerAllowLoopback = true
	defer func() { printerAllowLoopback = false }()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	err = printerFailed("", "Halle", rawSend(context.Background(), "127.0.0.1", port, []byte("x")))
	var rej printReject
	if !errors.As(err, &rej) || !strings.Contains(rej.Msg, "keine Verbindung an. Es wurde nichts gedruckt.") || strings.Contains(rej.Msg, "dial") {
		t.Errorf("abgelehnte Verbindung: %v", err)
	}
	if err := printerFailed("", "Halle", printerFault{msg: msgPrinterBroken, sent: true}); errors.As(err, &rej) || strings.Contains(err.Error(), "nichts gedruckt") {
		t.Errorf("abgebrochen: %v", err)
	}
	if got := printerErrText("", errors.New("dial tcp 10.0.0.1:9100: refused")); strings.Contains(got, "dial") {
		t.Errorf("technischer Text: %q", got)
	}
}

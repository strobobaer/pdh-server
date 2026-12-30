package web

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"pdh/internal/hostnet"
	"strings"
	"testing"
	"time"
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
	if c, s := labelBad(url.Values{"copies": {"0"}, "start": {"41"}}); c != "0" || s != "41" {
		t.Errorf("zwei falsche Zahlen: Anzahl %q, Start %q müssen beide stehen bleiben", c, s)
	}
	if c, s := labelBad(url.Values{"copies": {"2"}}); c != "" || s != "" {
		t.Errorf("gültige Zahl gesperrt: %q %q", c, s)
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

// Im Verbund ist auch der andere Server kein Drucker (nach einem Rollentausch wäre er der Server selbst); der Zeuge zählt nicht.
func TestPrinterClusterPeerAddress(t *testing.T) {
	old := ifaceAddrs
	t.Cleanup(func() { ifaceAddrs = old; clusterPeers.Store(nil) })
	ifaceAddrs = func() ([]net.Addr, error) { return nil, nil }
	fail := false
	h := &Handler{mirrorPeerFetch: func(context.Context) (haStatus, error) {
		if fail {
			return haStatus{}, errors.New("weg")
		}
		return haStatus{Peers: []haNode{
			{ID: "zwei", Kind: "server", Paths: []haPath{{Addr: "10.77.0.6:8095"}, {Addr: "10.78.0.6:8095"}}},
			{ID: "zeuge", Kind: "witness", Paths: []haPath{{Addr: "10.77.0.7:8095"}}},
		}}, nil
	}}
	h.learnClusterPeers(context.Background())
	fail = true
	h.peerServersC.at = time.Time{} // Ausfallschutz antwortet gerade nicht: der letzte Stand gilt weiter
	h.learnClusterPeers(context.Background())
	for host, blocked := range map[string]bool{"10.77.0.6": true, "10.78.0.6": true, "::ffff:10.77.0.6": true, "10.77.0.7": false, "10.77.0.8": false} {
		for _, kind := range []string{"network", "zebra"} {
			err := validatePrinterConfig(kind, map[string]string{"host": host, "protocol": "ipp", "label_width_mm": "100", "label_height_mm": "50"})
			if (err != nil) != blocked {
				t.Errorf("%s %s: %v", kind, host, err)
			}
			if blocked && (err.Error() != msgPrinterAddr || errField(err) != kind+"_host") {
				t.Errorf("%s %s: %v Feld %q", kind, host, err, errField(err))
			}
		}
	}
	if err := outboundHostOK("10.77.0.6", outboundPolicy{AllowPrivate: true}); err != nil {
		t.Errorf("andere Verbindungen zum zweiten Server bleiben erlaubt: %v", err)
	}
}

// Der Partner steht im Ausfallschutz auch als Name, und er hat mehr Adressen als die gemeldeten Wege. War noch nie ein Stand
// da, bleibt jeder Drucker erlaubt – geprüft wird beim nächsten Drucken wieder.
func TestPrinterClusterPeerNames(t *testing.T) {
	oldIf, oldLook := ifaceAddrs, peerLookup
	t.Cleanup(func() { ifaceAddrs, peerLookup = oldIf, oldLook; clusterPeers.Store(nil) })
	ifaceAddrs = func() ([]net.Addr, error) { return nil, nil }
	names := map[string][]net.IPAddr{"zwei.werk": {{IP: net.ParseIP("10.77.0.6")}, {IP: net.ParseIP("fd12::6")}}}
	peerLookup = func(_ context.Context, name string) ([]net.IPAddr, error) {
		if a := names[name]; a != nil {
			return a, nil
		}
		return nil, errors.New("unbekannt")
	}
	fail := true
	h := &Handler{mirrorPeerFetch: func(context.Context) (haStatus, error) {
		if fail {
			return haStatus{}, errors.New("weg")
		}
		return haStatus{Peers: []haNode{{ID: "zwei", Kind: "server", Paths: []haPath{{Addr: "zwei.werk:8095"}},
			Net: &hostnet.Summary{Addr: "10.79.0.6/24", IPv6: []string{"fd13::6/64", "fd14::6"}}}}}, nil
	}}
	ctx := context.Background()
	learn := func() {
		h.peerServersC.at, h.peerAddrsC.at = time.Time{}, time.Time{}
		h.learnClusterPeers(ctx)
	}
	check := func(when string, want bool) {
		t.Helper()
		for _, host := range []string{"10.77.0.6", "fd12::6", "10.79.0.6", "fd13::6", "fd14::6"} {
			if blocked := printerHostOK(ctx, host) != nil; blocked != want {
				t.Errorf("%s: %s gesperrt = %v", when, host, blocked)
			}
		}
		if err := printerHostOK(ctx, "10.77.0.8"); err != nil {
			t.Errorf("%s: anderer Drucker: %v", when, err)
		}
	}
	learn()
	check("noch nie ein Stand", false)
	fail = false
	learn()
	check("Partner bekannt", true)
	names = nil // Namensdienst gerade weg: die zuletzt aufgelösten Adressen gelten weiter
	learn()
	check("Name gerade nicht auflösbar", true)
}

// Auch die eigenen Adressen des Servers im Netz sind nie ein Drucker: beim Speichern, Prüfen und Verbinden (RAW, Zebra, IPP).
func TestPrinterOwnAddress(t *testing.T) {
	old := ifaceAddrs
	defer func() { ifaceAddrs = old }()
	ifaceAddrs = func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("10.77.0.5"), Mask: net.CIDRMask(24, 32)}, &net.IPNet{IP: net.ParseIP("fd12::5"), Mask: net.CIDRMask(64, 128)}}, nil
	}
	ctx := context.Background()
	for _, host := range []string{"10.77.0.5", "::ffff:10.77.0.5", "64:ff9b::a4d:5", "fd12::5"} {
		for _, kind := range []string{"network", "zebra"} {
			if err := validatePrinterConfig(kind, map[string]string{"host": host, "protocol": "ipp"}); err == nil || err.Error() != msgPrinterAddr {
				t.Errorf("Speichern %s %s: %v", kind, host, err)
			}
		}
		if err := printerHostOK(ctx, host); err == nil {
			t.Errorf("Adresse %s angenommen", host)
		}
		if got := printerErrText("", rawSend(ctx, host, "9100", []byte("x"))); got != msgPrinterAddr {
			t.Errorf("RAW %s: %q", host, got)
		}
		if _, err := zebraQuery(ctx, host, "9100", "~HI", 1); printerErrText("", err) != msgPrinterAddr {
			t.Errorf("Zebra %s: %v", host, err)
		}
		if _, err := ippGetPrinter(ctx, ippTargetFrom(map[string]string{"host": host})); printerErrText("", err) != msgPrinterAddr {
			t.Errorf("IPP %s: %v", host, err)
		}
		pol := printerPolicy()
		if checkNetwork(ctx, &checkReport{}, host, "9100", false, &pol) {
			t.Errorf("Prüfung %s bestanden", host)
		}
	}
	for host, pol := range map[string]outboundPolicy{"10.77.0.6": printerPolicy(), "10.77.0.5": {AllowPrivate: true}} {
		if err := outboundHostOK(host, pol); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
}

// Nach dem Senden gilt nur eine eindeutige Ablehnung als „nichts gedruckt“; ignorierte Angaben werden gemeldet.
func TestIPPOutcome(t *testing.T) {
	printerAllowLoopback = true
	defer func() { printerAllowLoopback = false }()
	code, status := 200, uint16(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(code)
		b := []byte{2, 0, 0, 0, 0, 0, 0, 2, ippTagEnd}
		binary.BigEndian.PutUint16(b[2:], status)
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	cfg := map[string]string{"host": u.Hostname(), "port": u.Port(), "protocol": "ipp"}
	send := func(copies int) (bool, error) {
		return sendToNetworkPrinter(context.Background(), cfg, "Probe", []byte("%PDF-"), copies)
	}
	refused := func(err error) bool { // Ablehnung: Kennung wieder frei
		var rej printReject
		return errors.As(printerFailed("", "Halle", err), &rej)
	}
	for c, want := range map[int]bool{401: true, 403: true, 404: true, 405: true, 413: true, 426: true, 302: false, 400: false, 408: false, 409: false, 429: false, 500: false, 502: false, 504: false} {
		code = c
		if _, err := send(1); err == nil || refused(err) != want {
			t.Errorf("HTTP %d: nichts gedruckt = %v, erwartet %v (%v)", c, !want, want, err)
		}
	}
	code = 200
	for s, want := range map[uint16]bool{0x0400: true, 0x0403: true, 0x040A: true, 0x0300: false, 0x0500: false, 0x0502: false, 0x0501: true, 0x0503: true, 0x0506: true, 0x0507: false} {
		status = s
		if _, err := send(1); err == nil || refused(err) != want {
			t.Errorf("IPP 0x%04X: %v", s, err)
		}
	}
	for s, want := range map[uint16][2]bool{0: {false, false}, 1: {false, true}, 2: {false, true}} {
		status = s
		for i, copies := range []int{1, 5} {
			if check, err := send(copies); err != nil || check != want[i] {
				t.Errorf("Status %d, %d Exemplare: %v %v", s, copies, check, err)
			}
		}
	}
}

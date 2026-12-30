package web

// Verbindung zu einem Drucker im Netz (RAW 9100, Zebra, IPP): eine Regel für erlaubte Adressen, deutsche Texte je Ursache
// und die Auskunft, ob der Drucker etwas bekommen haben kann. Der technische Wortlaut steht nur im Protokoll.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"syscall"
	"time"
)

// printerAllowLoopback: nur Tests (Testserver auf 127.0.0.1) setzen es.
var printerAllowLoopback = false

// printerPolicy: Firmennetz ja; Loopback, die eigenen Adressen des Servers, link-local, Multicast und Metadaten-Adressen
// nie – die Adresse trägt ein Administrator ein, sie darf nicht den Server selbst treffen.
func printerPolicy() outboundPolicy {
	return outboundPolicy{AllowPrivate: true, allowLoopback: printerAllowLoopback, denyOwn: true}
}

// clusterPeers: Adressen der anderen Server im Verbund, wie der Ausfallschutz sie zuletzt gemeldet hat. Nach einem
// Rollentausch wäre ein Drucker mit dieser Adresse der Server selbst; sie gelten deshalb wie die eigenen (ipOwn).
var clusterPeers atomic.Pointer[[]net.IP]

const clusterPeersTTL = 30 * time.Second

// haPeerServers: die anderen Server im Verbund (ohne Zeugen); nil = kein Verbund oder nicht bekannt.
func (h *Handler) haPeerServers(ctx context.Context) []haNode {
	return h.peerServersC.get(clusterPeersTTL, 24*time.Hour, func() ([]haNode, bool) {
		fetch := h.mirrorPeerFetch
		if fetch == nil {
			if !haInstalled() {
				return nil, true
			}
			fetch = h.haStatusFetch
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mirrorPeerTimeout)
		defer cancel()
		st, err := fetch(ctx)
		if err != nil {
			return nil, false
		}
		var out []haNode
		for _, n := range st.Peers {
			if n.Kind != "witness" {
				out = append(out, n)
			}
		}
		return out, true
	})
}

func (h *Handler) learnClusterPeers(ctx context.Context) {
	list := []net.IP{}
	for _, n := range h.haPeerServers(ctx) {
		for _, p := range n.Paths {
			if ip := net.ParseIP(hostOnly(p.Addr)); ip != nil {
				list = append(list, ip)
			}
		}
	}
	clusterPeers.Store(&list)
}

// printerHostOK prüft die Adresse beim Speichern. Ein Name wird aufgelöst; ist er gerade nicht bekannt, darf er gespeichert
// werden, verbunden wird ohnehin nur nach erneuter Prüfung.
func printerHostOK(ctx context.Context, host string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := outboundResolve(ctx, host, printerPolicy()); errors.Is(err, errOutboundBlocked) {
		return errors.New(msgPrinterAddr)
	}
	return nil
}

const (
	msgPrinterAddr    = "Die Druckeradresse ist nicht erlaubt (Firmennetz ja; der Server selbst, der andere Server im Verbund, link-local und Metadaten-Adressen nie)"
	msgPrinterName    = "Der Name des Druckers ist im Netz nicht bekannt"
	msgPrinterRefused = "Der Drucker nimmt an dieser Adresse und diesem Port keine Verbindung an"
	msgPrinterSilent  = "Der Drucker antwortet nicht"
	msgPrinterCert    = "Das Zertifikat des Druckers wird nicht anerkannt"
	msgPrinterBroken  = "Die Übertragung zum Drucker ist abgebrochen"
	msgPrinterAnswer  = "Die Antwort des Druckers ist nicht lesbar"
)

// printerFault: Der Drucker hat nicht angenommen. sent = etwas kann bei ihm angekommen sein.
type printerFault struct {
	msg  string
	args []any
	sent bool
}

func (e printerFault) Error() string         { return tr("", e.msg, e.args...) }
func (e printerFault) in(lang string) string { return tr(lang, e.msg, e.args...) }

// netCause: Ursache einer gescheiterten Verbindung.
type netCause int

const (
	netSilent netCause = iota
	netBlocked
	netUnknownName
	netRefused
	netBadCert
)

func netCauseOf(err error) netCause {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var ci x509.CertificateInvalidError
	switch {
	case errors.Is(err, errOutboundBlocked):
		return netBlocked
	case errors.As(err, &dns) && !dns.IsTimeout:
		return netUnknownName
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.Errno(10061)): // 10061: Windows
		return netRefused
	case errors.As(err, &cert), errors.As(err, &ua), errors.As(err, &hn), errors.As(err, &ci):
		return netBadCert
	}
	return netSilent
}

// printerUnreached: keine Verbindung zustande gekommen, der Drucker hat sicher nichts bekommen.
func printerUnreached(err error) error {
	msg := map[netCause]string{netBlocked: msgPrinterAddr, netUnknownName: msgPrinterName, netRefused: msgPrinterRefused,
		netBadCert: msgPrinterCert, netSilent: msgPrinterSilent}[netCauseOf(err)]
	componentLog("druck").Info().Err(err).Msg("drucker nicht erreicht")
	return printerFault{msg: msg}
}

// printerDial verbindet mit einem Drucker, nur an geprüfte Adressen.
func printerDial(ctx context.Context, host, port string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := outboundDial(printerPolicy())(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, printerUnreached(err)
	}
	return conn, nil
}

// printerErrText: Grund für die Anzeige, ohne Punkt am Ende; nie der Wortlaut von Netz oder Datenbank.
func printerErrText(lang string, err error) string {
	var f printerFault
	if errors.As(err, &f) {
		return f.in(lang)
	}
	componentLog("druck").Error().Err(err).Msg("druck gescheitert")
	return tr(lang, msgPrinterBroken)
}

// printerFailed: Ergebnis eines gescheiterten Drucks. Hat der Drucker sicher nichts bekommen, ist es eine Ablehnung (die
// Kennung darf noch einmal); sonst bittet printOnce, am Drucker nachzusehen.
func printerFailed(lang, name string, err error) error {
	msg := tr(lang, "Druck auf „%s“ fehlgeschlagen: %s.", name, printerErrText(lang, err))
	var f printerFault
	if errors.As(err, &f) && !f.sent {
		return printReject{http.StatusBadGateway, msg + " " + tr(lang, "Es wurde nichts gedruckt."), ""}
	}
	return errors.New(msg)
}

// netErrText: Ursache auf Deutsch für die Prüfungen von Druckern und Verbindungen.
func netErrText(err error) string {
	switch netCauseOf(err) {
	case netBlocked:
		return "Adresse nicht erlaubt (der Server selbst, der andere Server im Verbund, link-local und Metadaten-Adressen)"
	case netUnknownName:
		return "Name nicht bekannt"
	case netRefused:
		return "Verbindung abgelehnt"
	case netBadCert:
		var hn x509.HostnameError
		var ci x509.CertificateInvalidError
		switch {
		case errors.As(err, &hn):
			return "das Zertifikat gilt für einen anderen Namen"
		case errors.As(err, &ci) && ci.Reason == x509.Expired:
			return "das Zertifikat ist abgelaufen oder noch nicht gültig"
		}
		return "das Zertifikat stammt von keiner bekannten Stelle"
	}
	return "keine Antwort"
}

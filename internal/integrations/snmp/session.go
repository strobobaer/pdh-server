package snmp

import (
	"context"
	"fmt"
	"net"
	"syscall"

	"github.com/gosnmp/gosnmp"
)

// session: die schmale Schnittstelle zur Bibliothek. Tests setzen eine nachgebaute Sitzung
// ein und laufen ohne Netz.
type session interface {
	Connect() error
	// Get liest einzelne Werte. Fehlende Werte kommen als NoSuchObject/NoSuchInstance zurück.
	Get(oids []string) ([]gosnmp.SnmpPDU, error)
	// BulkWalk läuft eine Spalte bzw. einen Teilbaum ab; ein Fehler von fn beendet den Lauf.
	BulkWalk(root string, fn func(gosnmp.SnmpPDU) error) error
	// RowLimit: höchstens so viele Tabellenzeilen je Spalte sind sinnvoll (v1: eine Anfrage je Zeile).
	RowLimit() int
	Close() error
}

func authProto(key string) gosnmp.SnmpV3AuthProtocol {
	switch key {
	case "sha1":
		return gosnmp.SHA
	case "sha224":
		return gosnmp.SHA224
	case "sha256":
		return gosnmp.SHA256
	case "sha384":
		return gosnmp.SHA384
	case "sha512":
		return gosnmp.SHA512
	case "md5":
		return gosnmp.MD5
	}
	return gosnmp.NoAuth // Validate lässt das nicht zu; gosnmp lehnt authPriv ohne Verfahren ab
}

// privProto: Für AES-192 und AES-256 kennt gosnmp zwei Arten, den Schlüssel zu verlängern.
// Genommen wird die Standardvariante nach Blumenthal (gosnmp.AES192/AES256, wie net-snmp
// und die meisten Geräte), nicht die „C“-Variante nach Reeder (AES192C/AES256C, Cisco).
func privProto(key string) gosnmp.SnmpV3PrivProtocol {
	switch key {
	case "aes128":
		return gosnmp.AES
	case "aes192":
		return gosnmp.AES192
	case "aes256":
		return gosnmp.AES256
	case "des":
		return gosnmp.DES
	}
	return gosnmp.NoPriv
}

// goSession: Sitzung über gosnmp (UDP; Version und Anmeldung nach der gewählten Art).
type goSession struct {
	g *gosnmp.GoSNMP
	// recv zählt angekommene Pakete, ok merkt sich die erste angemeldet beantwortete
	// Anfrage. Daraus wird bei v3 erkannt: Kennung beantwortet, angemeldete Anfrage nicht (errSilent).
	recv int
	ok   bool
}

// openGoSNMP baut die Sitzung zur bereits geprüften Adresse ip. Control prüft die
// Zieladresse unmittelbar vor dem Verbinden noch einmal – bei jeder Art.
//
// Der Socket bleibt mit der gefragten Adresse verbunden (UseUnconnectedUDPSocket bleibt aus):
// Das Betriebssystem nimmt nur Pakete dieser Adresse und dieses Ports an. Bei v1/v2c ist das
// der einzige Schutz gegen untergeschobene Antworten.
func openGoSNMP(ctx context.Context, ip net.IP, cfg Config) session {
	s := &goSession{}
	s.g = &gosnmp.GoSNMP{
		Target:         ip.String(),
		Port:           uint16(cfg.Port),
		Transport:      "udp",
		Context:        ctx,
		Timeout:        reqTimeout,
		Retries:        reqRetries,
		MaxRepetitions: maxRepetitions,
		Control: func(_, address string, _ syscall.RawConn) error {
			h, _, err := net.SplitHostPort(address)
			if err != nil || !houseIP(net.ParseIP(h)) {
				return ErrNotHouse
			}
			return nil
		},
		OnRecv: func(*gosnmp.GoSNMP) { s.recv++ },
	}
	m, _ := ModeOf(cfg.Mode) // Validate hat die Art geprüft
	switch m.Key {
	case ModeV1:
		s.g.Version, s.g.Community = gosnmp.Version1, cfg.Community
	case ModeV2c:
		s.g.Version, s.g.Community = gosnmp.Version2c, cfg.Community
	default:
		usm := &gosnmp.UsmSecurityParameters{UserName: cfg.User,
			AuthenticationProtocol: gosnmp.NoAuth, PrivacyProtocol: gosnmp.NoPriv}
		s.g.Version, s.g.SecurityModel, s.g.MsgFlags = gosnmp.Version3, gosnmp.UserSecurityModel, gosnmp.NoAuthNoPriv
		if m.Auth {
			s.g.MsgFlags = gosnmp.AuthNoPriv
			usm.AuthenticationProtocol, usm.AuthenticationPassphrase = authProto(cfg.AuthProto), cfg.AuthPass
		}
		if m.Priv {
			s.g.MsgFlags = gosnmp.AuthPriv
			usm.PrivacyProtocol, usm.PrivacyPassphrase = privProto(cfg.PrivProto), cfg.PrivPass
		}
		s.g.SecurityParameters = usm
	}
	return s
}

// v3: Sitzung mit Benutzer (sonst v1/v2c mit Community).
func (s *goSession) v3() bool { return s.g.Version == gosnmp.Version3 }

func (s *goSession) RowLimit() int {
	if s.g.Version == gosnmp.Version1 {
		return maxRowsV1
	}
	return max(maxIfRows, maxEntRows)
}

func (s *goSession) Connect() error { return s.g.Connect() }
func (s *goSession) Close() error   { return s.g.Close() }

// fail deutet einen Fehler der Bibliothek: Kam vor der ersten angemeldeten Antwort schon
// ein Paket an (die Antwort auf die Suche nach der Kennung) und danach nichts mehr, lebt
// das Gerät – es schweigt nur zur angemeldeten Anfrage. Das gilt nur für v3; v1/v2c kennen
// keine solche Suche. Dort heißt völliges Schweigen: Gerät aus oder Community falsch. Weist
// das Gerät den Port ab, liegt es nicht an der Community.
func (s *goSession) fail(err error) error {
	if s.ok || !isTimeout(err) {
		return err
	}
	if s.v3() {
		if s.recv > 0 {
			return errSilent
		}
		return err
	}
	if !isGone(err) {
		return fmt.Errorf("%w: %w", errMute, err)
	}
	return err
}

func (s *goSession) Get(oids []string) ([]gosnmp.SnmpPDU, error) {
	res, err := s.g.Get(oids)
	if err != nil {
		return nil, s.fail(err)
	}
	if res == nil {
		return nil, errReport
	}
	// Ein Report ist nie eine Antwort – auch nicht, wenn die Bibliothek ihn durchreicht
	// (z. B. zweimal „nicht im Zeitfenster“ hintereinander).
	if res.PDUType == gosnmp.Report {
		return nil, reportErr(res.Variables)
	}
	if res.Error == gosnmp.AuthorizationError {
		return nil, errNoAccess
	}
	// v1/v2c: Die Bibliothek prüft nur die Nummer der Anfrage, nicht die Art der Nachricht.
	if !s.v3() && (res.Version != s.g.Version || res.PDUType != gosnmp.GetResponse) {
		return nil, errOdd
	}
	s.ok = true
	if s.v3() {
		return res.Variables, nil
	}
	switch res.Error {
	case gosnmp.NoSuchName, gosnmp.TooBig, gosnmp.GenErr:
		return s.getEach(oids)
	}
	return res.Variables, nil
}

// getEach: v1 kennt keine Kennzeichnung einzelner fehlender Werte – fehlt einer, lehnt das
// Gerät die ganze Anfrage ab (noSuchName). Deshalb jeden Wert einzeln fragen; was auch
// einzeln abgelehnt wird, fehlt (wie noSuchInstance bei v2c/v3).
func (s *goSession) getEach(oids []string) ([]gosnmp.SnmpPDU, error) {
	if len(oids) == 1 {
		return []gosnmp.SnmpPDU{{Name: oids[0], Type: gosnmp.NoSuchInstance}}, nil
	}
	out := make([]gosnmp.SnmpPDU, 0, len(oids))
	for _, oid := range oids {
		vars, err := s.Get([]string{oid})
		if err != nil {
			return nil, err
		}
		out = append(out, vars...)
	}
	return out, nil
}

func (s *goSession) BulkWalk(root string, fn func(gosnmp.SnmpPDU) error) error {
	walk := s.g.BulkWalk
	if s.g.Version == gosnmp.Version1 {
		walk = s.g.Walk // GetNext; das Ende meldet v1 mit noSuchName, für die Bibliothek kein Fehler
	}
	if err := walk(root, fn); err != nil {
		return s.fail(err)
	}
	return nil
}

// reportErr deutet einen durchgereichten Report nach seiner Kennung (usmStats…, RFC 3414).
func reportErr(vars []gosnmp.SnmpPDU) error {
	if len(vars) == 1 {
		switch trimDot(vars[0].Name) {
		case "1.3.6.1.6.3.15.1.1.1.0":
			return gosnmp.ErrUnknownSecurityLevel
		case "1.3.6.1.6.3.15.1.1.2.0":
			return gosnmp.ErrNotInTimeWindow
		case "1.3.6.1.6.3.15.1.1.3.0":
			return gosnmp.ErrUnknownUsername
		case "1.3.6.1.6.3.15.1.1.4.0":
			return gosnmp.ErrUnknownEngineID
		case "1.3.6.1.6.3.15.1.1.5.0":
			return gosnmp.ErrWrongDigest
		case "1.3.6.1.6.3.15.1.1.6.0":
			return gosnmp.ErrDecryption
		}
	}
	return errReport
}

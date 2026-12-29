package snmp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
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

// prefetcher: Sitzungen, die mehrere Spalten auf einmal lesen können (goSession, nur v1).
type prefetcher interface {
	Prefetch(cols []string, stop func(p gosnmp.SnmpPDU) bool) bool
}

func prefetch(s session, cols []string, stop func(p gosnmp.SnmpPDU) bool) bool {
	p, ok := s.(prefetcher)
	return ok && p.Prefetch(cols, stop)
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
	// modeErr: unbekannte Art – es wird gar nicht erst verbunden.
	modeErr error
	// cache: mit Prefetch im Voraus gelesene Spalten (nur v1); BulkWalk gibt sie von dort aus.
	cache map[string]colRows
}

// colRows: die gelesenen Zeilen einer Spalte. err: Danach brach das Lesen ab.
type colRows struct {
	rows []gosnmp.SnmpPDU
	err  error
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
	m, ok := ModeOf(cfg.Mode)
	if !ok { // Validate lässt das nicht zu; nie auf eine unsichere Art ausweichen
		s.modeErr = errMode()
		return s
	}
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

func (s *goSession) Connect() error {
	if s.modeErr != nil {
		return s.modeErr
	}
	return s.g.Connect()
}
func (s *goSession) Close() error { return s.g.Close() }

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
	case gosnmp.TooBig:
		if len(oids) == 1 { // das Gerät hat den Wert, kann ihn aber nicht senden
			return []gosnmp.SnmpPDU{{Name: oids[0], Type: gosnmp.NoSuchInstance}}, errTooBig
		}
		return s.getEach(oids)
	case gosnmp.NoSuchName, gosnmp.GenErr:
		return s.getEach(oids)
	}
	return res.Variables, nil
}

// getEach: v1 kennt keine Kennzeichnung einzelner fehlender Werte – fehlt einer, lehnt das
// Gerät die ganze Anfrage ab (noSuchName). Deshalb jeden Wert einzeln fragen; was auch
// einzeln abgelehnt wird, fehlt (wie noSuchInstance bei v2c/v3). War ein Wert zu groß, kommen die
// übrigen zusammen mit errTooBig zurück; ebenso das bis zu einem Zeitablauf Gelesene.
func (s *goSession) getEach(oids []string) ([]gosnmp.SnmpPDU, error) {
	if len(oids) == 1 {
		return []gosnmp.SnmpPDU{{Name: oids[0], Type: gosnmp.NoSuchInstance}}, nil
	}
	out := make([]gosnmp.SnmpPDU, 0, len(oids))
	var big error
	for _, oid := range oids {
		vars, err := s.Get([]string{oid})
		if errors.Is(err, errTooBig) {
			big = err
		} else if isTimeout(err) {
			return out, err
		} else if err != nil {
			return nil, err
		}
		out = append(out, vars...)
	}
	return out, big
}

func (s *goSession) BulkWalk(root string, fn func(gosnmp.SnmpPDU) error) error {
	if c, ok := s.cache[root]; ok {
		for _, p := range c.rows {
			if err := fn(p); err != nil {
				return err
			}
		}
		return c.err
	}
	if s.g.Version == gosnmp.Version1 {
		return s.walkV1(root, fn)
	}
	if err := s.g.BulkWalk(root, fn); err != nil {
		return s.fail(err)
	}
	return nil
}

// walkV1 läuft einen Teilbaum mit GetNext ab. Nicht mit der Bibliothek: Die hielte tooBig für das
// Ende, und der Rest fehlte unbemerkt.
func (s *goSession) walkV1(root string, fn func(gosnmp.SnmpPDU) error) error {
	for last := root; ; {
		res, err := s.nextV1([]string{last})
		switch {
		case err != nil:
			return err
		case res.Error == gosnmp.TooBig:
			return errTooBig
		case res.Error != gosnmp.NoError || len(res.Variables) != 1: // Ende der MIB
			return nil
		}
		p := res.Variables[0]
		if !strings.HasPrefix("."+trimDot(p.Name), root+".") || !oidAfter(p.Name, last) {
			return nil
		}
		if err := fn(p); err != nil {
			return err
		}
		last = p.Name
	}
}

// Prefetch liest bei v1 mehrere Spalten gemeinsam: Jede Anfrage holt die nächste Zeile aller
// Spalten, statt jede Spalte einzeln abzulaufen – sonst dauert ein Gerät mit vielen
// Anschlüssen zu lange. Das Gelesene gibt BulkWalk danach ohne weitere Anfragen aus; brach
// das Lesen ab (Zeitablauf, oder ein einzelner Wert ist dem Gerät zu groß: errTooBig – dann nur in
// dieser Spalte), liefert er die vorhandenen Zeilen und dann den Fehler. stop beendet nach der
// Zeile, in der es wahr wird (nil = bis zum Ende). false: nichts im Voraus gelesen (v2c/v3 oder
// das Gerät antwortet unpassend), die Spalten werden einzeln gelesen.
func (s *goSession) Prefetch(cols []string, stop func(p gosnmp.SnmpPDU) bool) bool {
	if s.g.Version != gosnmp.Version1 {
		return false
	}
	type column struct {
		col, last string
		rows      []gosnmp.SnmpPDU
		err       error // Spalte unvollständig
	}
	all := make([]*column, len(cols))
	for i, col := range cols {
		all[i] = &column{col: col, last: col}
	}
	active := append([]*column(nil), all...)
	// So viele Spalten gehen in eine Anfrage. Ist sie dem Gerät zu groß, wird halbiert und dann bis
	// knapp unter die Größe erhöht, an der es scheiterte (tooMany).
	size, tooMany := len(cols), len(cols)+1
	genErrs := 0 // Sammelfragen mit genErr
	var late error
	// eine Zeile mehr als die Grenze: daran erkennt walkCol, dass abgeschnitten wurde
	for n := 0; n <= maxRowsV1 && len(active) > 0 && late == nil; n++ {
		got := make([]gosnmp.SnmpPDU, len(active)) // leer = Ende der Spalte
		// Bis zu dieser Stelle wird jede Spalte einzeln gefragt.
		each := 0
		for i := 0; i < len(active) && late == nil; {
			n := min(size, len(active)-i)
			if i < each {
				n = 1
			}
			oids := make([]string, n)
			for k := range oids {
				oids[k] = active[i+k].last
			}
			res, err := s.nextV1(oids)
			switch {
			case err != nil:
				late = err
			case res.Error == gosnmp.NoError && len(res.Variables) == n:
				copy(got[i:], res.Variables)
				i += n
				if n == size && size+1 < tooMany {
					size = (size + tooMany) / 2
				}
			case res.Error == gosnmp.NoError:
				return false
			case n == 1 && res.Error == gosnmp.TooBig:
				// Schon dieser eine Wert passt nicht in eine Antwort. Weiter geht es in der Spalte nicht: Die
				// nächste Kennung steht in der Antwort. Die übrigen Spalten passen vielleicht wieder zusammen.
				active[i].err = errTooBig
				size, tooMany = len(cols), len(cols)+1
				i++
			case n == 1: // einzeln abgelehnt: Ende der Spalte
				i++
			case res.Error == gosnmp.TooBig, res.Error == gosnmp.GenErr && genErrs > 0:
				size, tooMany = n/2, n
			default:
				// genErr heißt bei manchen Geräten „zu groß“, kann aber auch einmalig sein – erst beim
				// zweiten Mal kleiner fragen.
				if res.Error == gosnmp.GenErr {
					genErrs++
				}
				// Eine der Spalten ist am Ende der MIB. Welche, melden nicht alle Geräte richtig –
				// deshalb jede dieser Anfrage einzeln fragen.
				each = i + n
			}
		}
		halt := false
		next := active[:0:0]
		for i, c := range active {
			p := got[i]
			if _, ok := rowIndex(p.Name, c.col); ok && oidAfter(p.Name, c.last) {
				c.rows, c.last = append(c.rows, p), p.Name
				halt = halt || stop != nil && stop(p)
			} else if late == nil {
				continue // Ende der Spalte
			}
			next = append(next, c)
		}
		active = next
		if halt {
			break
		}
	}
	if s.cache == nil {
		s.cache = map[string]colRows{}
	}
	for _, c := range all {
		s.cache[c.col] = colRows{rows: c.rows, err: c.err}
	}
	if late != nil {
		for _, c := range active {
			s.cache[c.col] = colRows{rows: c.rows, err: late}
		}
	}
	return true
}

// nextV1: eine GetNext-Anfrage, geprüft wie Get.
func (s *goSession) nextV1(oids []string) (*gosnmp.SnmpPacket, error) {
	res, err := s.g.GetNext(oids)
	if err != nil {
		return nil, s.fail(err)
	}
	if res == nil || res.Version != s.g.Version || res.PDUType != gosnmp.GetResponse {
		return nil, errOdd
	}
	s.ok = true
	return res, nil
}

// oidAfter: a steht in der Reihenfolge der MIB nach b (Schutz vor Geräten, die im Kreis antworten).
func oidAfter(a, b string) bool {
	as, bs := strings.Split(trimDot(a), "."), strings.Split(trimDot(b), ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, _ := strconv.ParseUint(as[i], 10, 32)
		y, _ := strconv.ParseUint(bs[i], 10, 32)
		if x != y {
			return x > y
		}
	}
	return len(as) > len(bs)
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

package snmp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

// agent: nachgebautes Gerät auf 127.0.0.1 mit echten SNMP-Paketen. Es antwortet nur auf die
// Art und den Zugang aus want – so, wie Geräte es tun: v1/v2c schweigen bei falscher
// Community, v3 lehnt mit einem Report ab.
type agent struct {
	want Config
	vals map[string]gosnmp.SnmpPDU
	conn *net.UDPConn
	// from: Antworten kommen von einem anderen Socket (untergeschobene Antwort).
	from *net.UDPConn
	// asVersion: Antwort mit anderer Version als gefragt (nur v1/v2c).
	asVersion *gosnmp.SnmpVersion

	// silentAfter: nach so vielen Antworten schweigt das Gerät (0 = nie).
	silentAfter int
	// badIndex: Ablehnungen nennen immer die erste Kennung (Fehler mancher Geräte).
	badIndex bool
	// maxVars: mehr Werte je Anfrage beantwortet das Gerät mit tooBig (0 = keine Grenze).
	maxVars int
	// maxText: Sind die Texte einer Antwort zusammen länger, kommt tooBig (0 = keine Grenze).
	maxText int
	// genErrAt: Die wievielte Anfrage mit mehreren Kennungen einmalig genErr bekommt (0 = keine).
	genErrAt int

	mu   sync.Mutex
	pdus []gosnmp.PDUType // angekommene Anfragen
	many int              // Anfragen mit mehreren Kennungen
}

const agentEngine = "\x80\x00\x1f\x88\x04pdhtest"

func startAgent(t *testing.T, want Config, vals map[string]gosnmp.SnmpPDU) *agent {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	a := &agent{want: want, vals: vals, conn: conn, from: conn}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 65536)
		for {
			n, addr, err := conn.ReadFromUDP(buf)
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				continue // Windows meldet hier den zugegangenen Port eines früheren Empfängers
			}
			a.mu.Lock()
			silent := a.silentAfter > 0 && len(a.pdus) >= a.silentAfter
			a.mu.Unlock()
			if silent {
				continue
			}
			if out := a.answer(append([]byte(nil), buf[:n]...)); out != nil {
				_, _ = a.from.WriteToUDP(out, addr)
			}
		}
	}()
	t.Cleanup(func() { conn.Close(); <-done })
	return a
}

func (a *agent) cfg() Config {
	c := a.want
	c.Host, c.Port = "127.0.0.1", a.conn.LocalAddr().(*net.UDPAddr).Port
	return c
}

func (a *agent) seen(k gosnmp.PDUType) (n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.pdus {
		if p == k {
			n++
		}
	}
	return n
}

func (a *agent) usm(auth, priv bool) *gosnmp.UsmSecurityParameters {
	sp := &gosnmp.UsmSecurityParameters{UserName: a.want.User, AuthoritativeEngineID: agentEngine, AuthoritativeEngineBoots: 1,
		AuthoritativeEngineTime: 100, AuthenticationProtocol: gosnmp.NoAuth, PrivacyProtocol: gosnmp.NoPriv}
	if auth {
		sp.AuthenticationProtocol, sp.AuthenticationPassphrase = authProto(a.want.AuthProto), a.want.AuthPass
	}
	if priv {
		sp.PrivacyProtocol, sp.PrivacyPassphrase = privProto(a.want.PrivProto), a.want.PrivPass
		sp.PrivacyParameters = []byte{0, 0, 0, 1, 0, 0, 0, 7}
	}
	return sp
}

func (a *agent) answer(raw []byte) []byte {
	m, _ := ModeOf(a.want.Mode)
	if m.Community {
		v := gosnmp.Version2c
		if m.Key == ModeV1 {
			v = gosnmp.Version1
		}
		req, err := (&gosnmp.GoSNMP{Version: v}).SnmpDecodePacket(raw)
		if err != nil || req.Version != v || req.Community != a.want.Community {
			return nil
		}
		res := a.respond(req, v == gosnmp.Version1)
		res.Version, res.Community = v, req.Community
		if a.asVersion != nil {
			res.Version = *a.asVersion
		}
		out, _ := res.MarshalMsg()
		return out
	}

	flags := gosnmp.NoAuthNoPriv
	if m.Auth {
		flags = gosnmp.AuthNoPriv
	}
	if m.Priv {
		flags = gosnmp.AuthPriv
	}
	sp := a.usm(m.Auth, m.Priv)
	g := &gosnmp.GoSNMP{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: flags, SecurityParameters: sp}
	req, err := g.UnmarshalTrap(append([]byte(nil), raw...), true)
	report := ""
	if err != nil {
		// Kopf trotzdem lesen, um die Nummer der Nachricht für die Ablehnung zu haben
		plain := &gosnmp.GoSNMP{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, SecurityParameters: a.usm(false, false)}
		req, _ = plain.SnmpDecodePacket(append([]byte(nil), raw...))
		switch {
		case strings.Contains(err.Error(), "unknown user"):
			report = ".1.3.6.1.6.3.15.1.1.3.0"
		case req != nil && req.MsgFlags&gosnmp.AuthPriv < flags: // weniger Schutz als verlangt, geht vor der Prüfsumme
			report = ".1.3.6.1.6.3.15.1.1.1.0"
		case strings.Contains(err.Error(), "not authentic"):
			report = ".1.3.6.1.6.3.15.1.1.5.0"
		default:
			return nil // nicht zu entschlüsseln: schweigen wie net-snmp
		}
	} else if u, ok := req.SecurityParameters.(*gosnmp.UsmSecurityParameters); ok && u.AuthoritativeEngineID == "" {
		report = ".1.3.6.1.6.3.15.1.1.4.0" // Suche nach der Kennung
	} else if req.MsgFlags&gosnmp.AuthPriv != flags {
		report = ".1.3.6.1.6.3.15.1.1.1.0" // andere Stufe als erlaubt
	}
	var res *gosnmp.SnmpPacket
	if report != "" {
		res = &gosnmp.SnmpPacket{PDUType: gosnmp.Report, MsgFlags: gosnmp.NoAuthNoPriv, SecurityParameters: a.usm(false, false),
			RequestID: req.RequestID, Variables: []gosnmp.SnmpPDU{{Name: report, Type: gosnmp.Counter32, Value: uint32(1)}}}
	} else {
		res = a.respond(req, false)
		if err := sp.InitSecurityKeys(); err != nil {
			panic(err)
		}
		res.MsgFlags, res.SecurityParameters = flags, sp
	}
	res.Version, res.SecurityModel, res.MsgID, res.ContextEngineID = gosnmp.Version3, gosnmp.UserSecurityModel, req.MsgID, agentEngine
	out, err := res.MarshalMsg()
	if err != nil {
		panic(err)
	}
	return out
}

// respond beantwortet Get, GetNext und GetBulk aus vals. v1: Fehlt ein Wert, wird die ganze
// Anfrage mit noSuchName abgelehnt; GetBulk kennt v1 nicht.
func (a *agent) respond(req *gosnmp.SnmpPacket, v1 bool) *gosnmp.SnmpPacket {
	a.mu.Lock()
	a.pdus = append(a.pdus, req.PDUType)
	if len(req.Variables) > 1 {
		a.many++
	}
	genErr := a.genErrAt > 0 && len(req.Variables) > 1 && a.many == a.genErrAt
	a.mu.Unlock()
	res := &gosnmp.SnmpPacket{PDUType: gosnmp.GetResponse, RequestID: req.RequestID}
	refuse := func(i int) *gosnmp.SnmpPacket {
		res.Error, res.ErrorIndex, res.Variables = gosnmp.NoSuchName, uint8(i+1), nil
		if a.badIndex {
			res.ErrorIndex = 1
		}
		for _, v := range req.Variables {
			res.Variables = append(res.Variables, gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.Null})
		}
		return res
	}
	if a.maxVars > 0 && len(req.Variables) > a.maxVars {
		refuse(0)
		res.Error, res.ErrorIndex = gosnmp.TooBig, 0
		return res
	}
	if genErr {
		refuse(0)
		res.Error = gosnmp.GenErr
		return res
	}
	keys := make([]string, 0, len(a.vals))
	for k := range a.vals {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return oidLess(keys[i], keys[j]) })
	next := func(oid string) (gosnmp.SnmpPDU, bool) {
		i := sort.Search(len(keys), func(i int) bool { return oidLess(trimDot(oid), keys[i]) })
		if i == len(keys) {
			return gosnmp.SnmpPDU{Name: oid, Type: gosnmp.EndOfMibView}, false
		}
		return a.vals[keys[i]], true
	}
	for i, v := range req.Variables {
		switch req.PDUType {
		case gosnmp.GetRequest:
			p, ok := a.vals[trimDot(v.Name)]
			if !ok && v1 {
				return refuse(i)
			}
			if !ok {
				p = gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.NoSuchInstance}
			}
			res.Variables = append(res.Variables, p)
		case gosnmp.GetNextRequest:
			p, ok := next(v.Name)
			if !ok && v1 {
				return refuse(i)
			}
			res.Variables = append(res.Variables, p)
		case gosnmp.GetBulkRequest:
			oid := v.Name
			for n := uint32(0); n < req.MaxRepetitions; n++ {
				p, ok := next(oid)
				res.Variables = append(res.Variables, p)
				if oid = p.Name; !ok {
					break
				}
			}
		}
	}
	size := 0
	for _, p := range res.Variables {
		if b, ok := p.Value.([]byte); ok {
			size += len(b)
		}
	}
	if a.maxText > 0 && size > a.maxText {
		refuse(0)
		res.Error, res.ErrorIndex = gosnmp.TooBig, 0
	}
	return res
}

// agentVals: ein Switch mit 24 Anschlüssen (wie fakeSwitch) samt Laufzeit.
func agentVals() map[string]gosnmp.SnmpPDU {
	f := fakeSwitch()
	f.vals[trimDot(oidSysUpTime)] = gosnmp.SnmpPDU{Name: oidSysUpTime, Type: gosnmp.TimeTicks, Value: uint32(4711)}
	for k, p := range f.vals { // gosnmp schreibt Gauge32 nur als uint32
		if v, ok := p.Value.(uint); ok {
			p.Value = uint32(v)
			f.vals[k] = p
		}
	}
	return f.vals
}

var modeConfigs = []Config{
	{Mode: ModeV1, Community: "geheime-gemeinde"},
	{Mode: ModeV2c, Community: "geheime-gemeinde"},
	{Mode: ModeV3NoAuth, User: "pdh"},
	{Mode: ModeV3Auth, User: "pdh", AuthProto: "sha256", AuthPass: "anmelde-kennwort"},
	{Mode: ModeV3Auth, User: "pdh", AuthProto: "md5", AuthPass: "anmelde-kennwort"},
	{Mode: ModeV3Priv, User: "pdh", AuthProto: "sha256", AuthPass: "anmelde-kennwort", PrivProto: "aes128", PrivPass: "schluessel-kennwort"},
	{Mode: ModeV3Priv, User: "pdh", AuthProto: "sha512", AuthPass: "anmelde-kennwort", PrivProto: "aes256", PrivPass: "schluessel-kennwort"},
	{Mode: ModeV3Priv, User: "pdh", AuthProto: "md5", AuthPass: "anmelde-kennwort", PrivProto: "des", PrivPass: "schluessel-kennwort"},
	{Mode: "", User: "pdh", AuthProto: "sha1", AuthPass: "anmelde-kennwort", PrivProto: "des", PrivPass: "schluessel-kennwort"}, // ohne Angabe: authPriv
}

func loopback(t *testing.T) {
	allowLoopback = true
	t.Cleanup(func() { allowLoopback = false }) // läuft erst nach allen parallelen Teilprüfungen
}

// Jede Art liest dasselbe Gerät mit demselben Ergebnis; v1 ohne GetBulk.
func TestArtenAbfrage(t *testing.T) {
	loopback(t)
	for _, want := range modeConfigs {
		t.Run(want.Mode+"/"+want.AuthProto+"/"+want.PrivProto, func(t *testing.T) {
			t.Parallel()
			a := startAgent(t, want, agentVals())
			c := New(a.cfg())
			if err := c.Ping(context.Background()); err != nil {
				t.Fatalf("Ping: %v (Ursache %v)", err, errors.Unwrap(err))
			}
			d, err := c.Detail(context.Background())
			if err != nil {
				t.Fatalf("Detail: %v (Ursache %v)", err, errors.Unwrap(err))
			}
			if d.Name != "sw-halle-1" || d.Model != "XS-2400-24P" || d.Serial != "SN123456789" || d.MAC != "00:11:22:33:44:55" ||
				d.Kind != DeviceSwitch || len(d.Ports) != 24 || d.Ports[0] != (Port{Idx: 1, Name: "GE1/0/1", Up: true, SpeedMbps: 1000}) {
				t.Errorf("Detail = %+v", d)
			}
			bulk, next := a.seen(gosnmp.GetBulkRequest), a.seen(gosnmp.GetNextRequest)
			if want.Mode == ModeV1 && (bulk != 0 || next == 0) || want.Mode != ModeV1 && (bulk == 0 || next != 0) {
				t.Errorf("GetBulk %d, GetNext %d", bulk, next)
			}
			if n := a.seen(gosnmp.SetRequest); n != 0 {
				t.Errorf("%d schreibende Anfragen", n)
			}
		})
	}
}

// v1: Fehlt ein Wert, lehnt das Gerät die ganze Anfrage ab – die übrigen Werte kommen
// trotzdem an. Ein Drucker ohne Bridge-Adresse, ENTITY-MIB und ifXTable ist kein Fehler.
func TestV1FehlendeWerte(t *testing.T) {
	loopback(t)
	f := newFakeSession()
	f.str(oidSysName, "drucker-alt")
	f.str(oidSysDescr, "Beispiel LaserJet 4")
	f.num(row(colIfType, 2), ifTypeEthernet)
	f.str(row(colIfDescr, 2), "Ethernet")
	f.vals[trimDot(row(colIfSpeed, 2))] = gosnmp.SnmpPDU{Name: row(colIfSpeed, 2), Type: gosnmp.Gauge32, Value: uint32(100000000)}
	f.num(row(colIfOperStatus, 2), 1)
	f.str(row(colIfPhysAddr, 2), "\xa4\x5d\x36\x00\x00\x09")
	a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, f.vals)
	c := New(a.cfg())
	d, err := c.Detail(context.Background())
	if err != nil {
		t.Fatalf("%v (Ursache %v)", err, errors.Unwrap(err))
	}
	if d.Name != "drucker-alt" || d.Model != "Beispiel LaserJet 4" || d.MAC != "a4:5d:36:00:00:09" || d.Kind != DeviceOther ||
		len(d.Ports) != 1 || d.Ports[0] != (Port{Idx: 2, Name: "Ethernet", Up: true, SpeedMbps: 100}) {
		t.Errorf("Detail = %+v", d)
	}
	if a.many == 0 {
		t.Error("Sammelfrage erwartet, erst danach einzeln")
	}
	// Selbst wenn das Gerät die Laufzeit nicht kennt: Es hat geantwortet, also lebt es.
	if err := c.Ping(context.Background()); err != nil {
		t.Errorf("Ping ohne sysUpTime: %v", err)
	}
}

// v1: Ein Gerät mit sehr vielen Schnittstellen – die Grenze hält die Abfrage kurz.
func TestV1Zeilengrenze(t *testing.T) {
	loopback(t)
	f := newFakeSession()
	f.str(oidSysName, "router")
	for i := 1; i <= maxRowsV1+50; i++ {
		f.num(row(colIfType, i), 53)
	}
	a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, f.vals)
	d, err := New(a.cfg()).Detail(context.Background())
	if err != nil || !d.PortsCut {
		t.Fatalf("%+v %v", d, err)
	}
	if n := a.seen(gosnmp.GetNextRequest); n > maxRowsV1+10 {
		t.Errorf("%d Anfragen", n)
	}
}

// bigSwitch: n Anschlüsse; ohne Bridge-Adresse und ohne ENTITY-MIB.
func bigSwitch(n int) map[string]gosnmp.SnmpPDU {
	f := newFakeSession()
	f.str(oidSysName, "sw-gross")
	f.str(oidSysDescr, "Grosser Switch")
	for i := 1; i <= n; i++ {
		f.num(row(colIfType, i), ifTypeEthernet)
		f.num(row(colIfOperStatus, i), 1)
		f.str(row(colIfName, i), "ge"+strconv.Itoa(i))
		f.vals[trimDot(row(colIfHighSpeed, i))] = gosnmp.SnmpPDU{Name: row(colIfHighSpeed, i), Type: gosnmp.Gauge32, Value: uint32(1000)}
		f.str(row(colIfPhysAddr, i), string([]byte{0, 0x11, 0x22, 0x33, byte(i >> 8), byte(i)}))
	}
	return f.vals
}

// v1: Alle Spalten gehen gemeinsam in eine Anfrage – 200 Anschlüsse brauchen gut 200
// Anfragen statt 1000. Auch dann, wenn das Gerät bei Ablehnungen die falsche Kennung nennt.
func TestV1SpaltenGemeinsam(t *testing.T) {
	loopback(t)
	for _, bad := range []bool{false, true} {
		a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, bigSwitch(200))
		a.badIndex = bad
		d, err := New(a.cfg()).Detail(context.Background())
		if err != nil || d.Partial || d.PortsCut || len(d.Ports) != 200 || d.MAC != "00:11:22:33:00:01" ||
			d.Ports[199] != (Port{Idx: 200, Name: "ge200", Up: true, SpeedMbps: 1000}) {
			t.Fatalf("falscher Index %v: %d Anschlüsse, %v, %+v", bad, len(d.Ports), err, d.MAC)
		}
		if n := a.seen(gosnmp.GetNextRequest); n > 220 {
			t.Errorf("falscher Index %v: %d Anfragen", bad, n)
		}
	}
}

// v1: Ist dem Gerät die Anfrage zu groß (tooBig), fragt das PDH in kleineren Gruppen – so groß,
// wie das Gerät es schafft, nicht jede Spalte einzeln.
func TestV1ZuGrosseAnfrage(t *testing.T) {
	loopback(t)
	const ports, cols = 40, 5 // Spalten wie in readPorts
	for maxVars := 1; maxVars <= cols; maxVars++ {
		for _, bad := range []bool{false, true} {
			a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, bigSwitch(ports))
			a.maxVars, a.badIndex = maxVars, bad
			d, err := New(a.cfg()).Detail(context.Background())
			if err != nil || d.Partial || d.PortsCut || len(d.Ports) != ports || d.MAC != "00:11:22:33:00:01" ||
				d.Ports[ports-1] != (Port{Idx: ports, Name: "ge40", Up: true, SpeedMbps: 1000}) {
				t.Fatalf("höchstens %d Werte: %d Anschlüsse, %v, %q", maxVars, len(d.Ports), err, d.MAC)
			}
			// jede Spalte einzeln wären ports*cols
			perRow := (cols + maxVars - 1) / maxVars
			if n := a.seen(gosnmp.GetNextRequest); n > ports*perRow+30 {
				t.Errorf("höchstens %d Werte: %d Anfragen, erwartet etwa %d", maxVars, n, ports*perRow)
			}
		}
	}
}

// v1: Passt schon ein einzelner Wert nicht in eine Antwort, ist das nicht das Ende der Spalte: Das
// Ergebnis ist unvollständig, alles andere bleibt.
func TestV1EinzelwertZuGross(t *testing.T) {
	loopback(t)
	const ports = 40
	long := strings.Repeat("x", 300)
	for _, c := range []struct {
		name  string
		edit  func(f map[string]gosnmp.SnmpPDU)
		check func(d Detail) bool
	}{
		{"Anschlussname", func(f map[string]gosnmp.SnmpPDU) { setText(f, row(colIfName, 20), long) }, func(d Detail) bool {
			return d.Ports[18].Name == "ge19" && d.Ports[19].Name == "" && d.Ports[39].SpeedMbps == 1000 && d.Serial == "SN-1"
		}},
		{"erster Name", func(f map[string]gosnmp.SnmpPDU) { setText(f, row(colIfName, 1), long) }, func(d Detail) bool {
			return d.Ports[0].Name == "" && d.Ports[39].SpeedMbps == 1000 && d.Serial == "SN-1"
		}},
		{"Beschreibung", func(f map[string]gosnmp.SnmpPDU) { setText(f, oidSysDescr, long) }, func(d Detail) bool {
			return d.Ports[39].Name == "ge40" && d.Serial == "SN-1"
		}},
		{"Seriennummer", func(f map[string]gosnmp.SnmpPDU) { setText(f, row(colEntSerial, 1), long) }, func(d Detail) bool {
			return d.Ports[39].Name == "ge40" && d.Serial == "" && d.Model == "GS-40"
		}},
		// ifDescr wird ohne Sammelfrage gelesen, wenn nur der Name fehlt
		{"ifDescr allein", func(f map[string]gosnmp.SnmpPDU) {
			for i := 1; i <= ports; i++ {
				delete(f, trimDot(row(colIfName, i)))
				setText(f, row(colIfDescr, i), "eth"+strconv.Itoa(i))
			}
			setText(f, row(colIfDescr, 5), long)
		}, func(d Detail) bool {
			return d.Ports[3].Name == "eth4" && d.Ports[4].Name == "" && d.Serial == "SN-1"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			vals := bigSwitch(ports)
			vals[trimDot(row(colEntClass, 1))] = gosnmp.SnmpPDU{Name: row(colEntClass, 1), Type: gosnmp.Integer, Value: entClassChassis}
			setText(vals, row(colEntModel, 1), "GS-40")
			setText(vals, row(colEntSerial, 1), "SN-1")
			c.edit(vals)
			a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, vals)
			a.maxText = 200
			d, err := New(a.cfg()).Detail(context.Background())
			if err != nil || !d.Partial || !d.TooBig || d.Name != "sw-gross" || d.MAC != "00:11:22:33:00:01" || len(d.Ports) != ports {
				t.Fatalf("%v: %+v", err, d)
			}
			for _, p := range d.Ports {
				if !p.Up {
					t.Fatalf("Zustand fehlt: %+v", p)
				}
			}
			if !c.check(d) {
				t.Errorf("Gelesenes fehlt: %+v", d)
			}
			if n := a.seen(gosnmp.GetNextRequest); n > 2*ports+40 {
				t.Errorf("%d Anfragen", n)
			}
		})
	}
}

func setText(f map[string]gosnmp.SnmpPDU, oid, s string) {
	f[trimDot(oid)] = gosnmp.SnmpPDU{Name: oid, Type: gosnmp.OctetString, Value: []byte(s)}
}

// v1: Ein einmaliges genErr macht die Sammelfragen nicht dauerhaft kleiner.
func TestV1EinmaligGenErr(t *testing.T) {
	loopback(t)
	a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, bigSwitch(40))
	a.genErrAt = 5
	d, err := New(a.cfg()).Detail(context.Background())
	if err != nil || d.Partial || len(d.Ports) != 40 || d.Ports[39].Name != "ge40" {
		t.Fatalf("%v: %+v", err, d)
	}
	if n := a.seen(gosnmp.GetNextRequest); n > 60 {
		t.Errorf("%d Anfragen", n)
	}
}

// Zeitablauf nach der ersten Antwort: Das Gelesene kommt als unvollständig zurück, nie mit
// Anschlüssen, deren Zustand nicht gelesen ist. Ohne jede Antwort bleibt es ein Fehler.
func TestZeitablaufTeildaten(t *testing.T) {
	loopback(t)
	for _, c := range []struct {
		mode  string
		after int
		ports int // Anschlüsse mindestens
	}{{ModeV1, 60, 50}, {ModeV2c, 1, 0}, {ModeV2c, 10, 0}, {ModeV2c, 14, 50}} {
		t.Run(c.mode+"/"+strconv.Itoa(c.after), func(t *testing.T) {
			t.Parallel()
			a := startAgent(t, Config{Mode: c.mode, Community: "lesen"}, bigSwitch(200))
			a.silentAfter = c.after
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			d, err := New(a.cfg()).Detail(ctx)
			if err != nil || !d.Partial || d.Name != "sw-gross" || d.Model != "Grosser Switch" || d.Empty() {
				t.Fatalf("%+v %v", d, err)
			}
			if len(d.Ports) < c.ports || len(d.Ports) >= 200 && c.mode == ModeV1 {
				t.Errorf("%d Anschlüsse", len(d.Ports))
			}
			for _, p := range d.Ports {
				if !p.Up {
					t.Fatalf("Anschluss mit ungelesenem Zustand: %+v", p)
				}
			}
			if c.mode == ModeV1 && (d.MAC != "00:11:22:33:00:01" || !d.PortsCut || d.Ports[0].Name != "ge1") {
				t.Errorf("MAC %q, abgeschnitten %v, %+v", d.MAC, d.PortsCut, d.Ports[0])
			}
		})
	}
	a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, bigSwitch(1))
	cfg := a.cfg()
	cfg.Community = "falsch"
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if d, err := New(cfg).Detail(ctx); Classify(err) != KindTimeout || d.Partial {
		t.Errorf("ohne Antwort: %+v %v", d, err)
	}
}

// Beschreibung zu groß, der Name kommt einzeln, dann schweigt das Gerät: Der Name geht nicht verloren.
func TestV1ZeitablaufEinzelwerte(t *testing.T) {
	loopback(t)
	vals := bigSwitch(1)
	setText(vals, oidSysDescr, strings.Repeat("x", 300))
	a := startAgent(t, Config{Mode: ModeV1, Community: "lesen"}, vals)
	a.maxText, a.silentAfter = 200, 3
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if d, err := New(a.cfg()).Detail(ctx); err != nil || !d.Partial || d.TooBig || d.Name != "sw-gross" {
		t.Fatalf("%v: %+v", err, d)
	}
}

// Das Gerät antwortet, gibt aber keinen Wert heraus.
func TestAntwortOhneWerte(t *testing.T) {
	loopback(t)
	for _, mode := range []string{ModeV1, ModeV2c} {
		f := newFakeSession()
		f.str(".1.3.6.1.4.1.99999.1.0", "egal")
		d, err := New(startAgent(t, Config{Mode: mode, Community: "lesen"}, f.vals).cfg()).Detail(context.Background())
		if err != nil || !d.Empty() {
			t.Errorf("%s: %+v %v", mode, d, err)
		}
	}
	if (Detail{Name: "sw"}).Empty() || (Detail{Partial: true}).Empty() || (Detail{Ports: []Port{{Idx: 1}}}).Empty() {
		t.Error("Empty trotz Angaben")
	}
}

// Eine unbekannte Art fällt nie auf eine unsichere zurück.
func TestUnbekannteArtVerbindetNicht(t *testing.T) {
	s := openGoSNMP(context.Background(), net.ParseIP("10.0.0.1"), Config{Mode: "v9", Port: 161, User: "pdh"})
	defer s.Close()
	if err := s.Connect(); Classify(err) != KindConfig || Field(err) != "mode" {
		t.Errorf("Verbinden: %v", err)
	}
	if g := s.(*goSession).g; g.SecurityParameters != nil || g.Community != "" {
		t.Error("Zugang trotz unbekannter Art gesetzt")
	}
}

// Falscher Zugang je Art: v1/v2c schweigen (die Meldung nennt die Community), v3 lebt
// erkennbar und gilt nie als Ausfall. Kein Text enthält Geheimnisse.
func TestArtenFalscherZugang(t *testing.T) {
	loopback(t)
	priv := modeConfigs[5]
	for _, tc := range []struct {
		name string
		want Config // Gerät
		edit func(*Config)
		kind Kind
		text string
	}{
		{"v1 falsche Community", modeConfigs[0], func(c *Config) { c.Community = "daneben" }, KindTimeout, "Community falsch"},
		{"v2c falsche Community", modeConfigs[1], func(c *Config) { c.Community = "daneben" }, KindTimeout, "Community falsch"},
		{"v2c gefragt, Gerät kann nur v1", modeConfigs[0], func(c *Config) { c.Mode = ModeV2c }, KindTimeout, "Community falsch"},
		{"noAuth unbekannter Benutzer", modeConfigs[2], func(c *Config) { c.User = "fremd" }, KindAuth, "Benutzer am Gerät unbekannt"},
		{"noAuth, Gerät verlangt Anmeldung", modeConfigs[3], func(c *Config) { c.Mode = ModeV3NoAuth }, KindAuth, "verlangt für diesen Benutzer eine Anmeldung"},
		{"auth falsches Kennwort", modeConfigs[3], func(c *Config) { c.AuthPass = "ganz-falsch-1" }, KindAuth, "Anmelde-Kennwort"},
		{"auth falsches Verfahren", modeConfigs[3], func(c *Config) { c.AuthProto = "sha512" }, KindAuth, ""},
		{"auth, Gerät verlangt Verschlüsselung", priv, func(c *Config) { c.Mode = ModeV3Auth }, KindAuth, ""},
		{"priv falsches Verschlüsselungs-Kennwort", priv, func(c *Config) { c.PrivPass = "ganz-falsch-2" }, KindAuth, "Verschlüsselungs-Kennwort"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := startAgent(t, tc.want, agentVals())
			cfg := a.cfg()
			tc.edit(&cfg)
			err := New(cfg).Ping(context.Background())
			t.Logf("%v · Ursache: %v", err, errors.Unwrap(err))
			if Classify(err) != tc.kind || !strings.Contains(Message(err), tc.text) {
				t.Errorf("Art %v, Text %q – erwartet %v, %q", Classify(err), Message(err), tc.kind, tc.text)
			}
			out := fmt.Sprintf("%v %+v %#v %v", err, cfg, cfg, errors.Unwrap(err))
			for _, s := range []string{cfg.Community, cfg.AuthPass, cfg.PrivPass} {
				if s != "" && strings.Contains(out, s) {
					t.Errorf("Geheimnis in der Ausgabe: %s", out)
				}
			}
		})
	}
}

// v1/v2c: Eine Antwort von anderer Adresse oder anderem Port zählt nicht, auch wenn
// Community und Nummer stimmen. Eine Antwort mit falscher Version auch nicht.
func TestFremdeAntwortZaehltNicht(t *testing.T) {
	loopback(t)
	for _, want := range modeConfigs[:2] {
		for _, ip := range []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 2)} {
			t.Run(want.Mode+"/"+ip.String(), func(t *testing.T) {
				t.Parallel()
				other, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
				if err != nil {
					t.Skipf("zweite Adresse nicht verfügbar: %v", err)
				}
				defer other.Close()
				a := startAgent(t, want, agentVals())
				a.from = other
				if err := New(a.cfg()).Ping(context.Background()); Classify(err) != KindTimeout {
					t.Errorf("untergeschobene Antwort angenommen: %v", err)
				}
				if a.seen(gosnmp.GetRequest) == 0 {
					t.Error("das Gerät wurde gar nicht gefragt")
				}
			})
		}
	}
	a := startAgent(t, modeConfigs[1], agentVals())
	v1 := gosnmp.Version1
	a.asVersion = &v1
	if err := New(a.cfg()).Ping(context.Background()); Classify(err) != KindOther {
		t.Errorf("Antwort mit anderer Version: %v (%v)", err, Classify(err))
	}
}

// Port zu: Es liegt nicht an der Community, der Text sagt das auch nicht. Unter Windows
// verschweigt Go die Abweisung (SIO_UDP_CONNRESET) – dort sieht es aus wie Schweigen.
func TestPortZu(t *testing.T) {
	loopback(t)
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	conn.Close()
	err = New(Config{Host: "127.0.0.1", Port: port, Mode: ModeV2c, Community: "lesen"}).Ping(context.Background())
	if Classify(err) != KindTimeout || Message(err) != "Keine Antwort" && !(runtime.GOOS == "windows" && Message(err) == MsgMute) {
		t.Errorf("%v (%v), Ursache %v", err, Classify(err), errors.Unwrap(err))
	}
}

// Die Hausnetz-Regel gilt für jede Art – auch unmittelbar vor dem Verbinden.
func TestArtenNurHausnetz(t *testing.T) {
	for _, cfg := range modeConfigs {
		cfg.Host, cfg.Port = "8.8.8.8", DefaultPort
		if err := New(cfg).Ping(context.Background()); !errors.Is(err, ErrNotHouse) || Field(err) != "host" {
			t.Errorf("%s: %v (Feld %q)", cfg.Mode, err, Field(err))
		}
		s := openGoSNMP(context.Background(), net.ParseIP("8.8.8.8"), cfg)
		if err := s.Connect(); !errors.Is(err, ErrNotHouse) {
			t.Errorf("%s: Verbinden nach außen: %v", cfg.Mode, err)
		}
		_ = s.Close()
	}
}

func TestArtenListe(t *testing.T) {
	var keys []string
	for _, m := range Modes() {
		keys = append(keys, m.Key)
		if m.Name == "" || m.Short == "" || (m.Warn == "") != (m.Key == ModeV3Priv) || m.Priv && !m.Auth || m.Community == m.User() {
			t.Errorf("Art %+v", m)
		}
	}
	// Die Schlüssel stehen in der Datenbank – sie dürfen sich nicht ändern.
	if got := strings.Join(keys, ","); got != "v1,v2c,v3_noauth,v3_auth,v3_priv" {
		t.Errorf("Schlüssel = %s", got)
	}
	if m, ok := ModeOf(""); !ok || m.Key != ModeV3Priv {
		t.Errorf("ohne Angabe: %+v", m)
	}
	if _, ok := ModeOf("v3"); ok {
		t.Error("unbekannte Art angenommen")
	}
}

// Geprüft werden nur die Angaben der Art, und jede Ablehnung nennt ihr Feld.
func TestValidateJeArt(t *testing.T) {
	base := Config{Host: "192.168.1.5", Port: 161}
	for _, c := range modeConfigs {
		c.Host, c.Port = base.Host, base.Port
		if err := c.Validate(); err != nil {
			t.Errorf("%v abgelehnt: %v", c, err)
		}
	}
	for _, tc := range []struct {
		cfg   Config
		field string
	}{
		{Config{Mode: "v3"}, "mode"},
		{Config{Mode: ModeV1}, "community"},
		{Config{Mode: ModeV2c, Community: strings.Repeat("x", 128)}, "community"},
		{Config{Mode: ModeV2c, Community: "mit\nUmbruch"}, "community"},
		{Config{Mode: ModeV2c, Community: "leer "}, "community"},
		{Config{Mode: ModeV2c, User: "pdh"}, "community"},
		{Config{Mode: ModeV3NoAuth}, "username"},
		{Config{Mode: ModeV3Auth, User: "pdh", AuthPass: "12345678"}, "auth_proto"},
		{Config{Mode: ModeV3Auth, User: "pdh", AuthProto: "md5", AuthPass: "kurz"}, "auth_pass"},
		{Config{Mode: ModeV3Priv, User: "pdh", AuthProto: "md5", AuthPass: "12345678"}, "priv_proto"},
		{Config{Mode: ModeV3Priv, User: "pdh", AuthProto: "md5", AuthPass: "12345678", PrivProto: "des"}, "priv_pass"},
	} {
		tc.cfg.Host, tc.cfg.Port = base.Host, base.Port
		err := tc.cfg.Validate()
		if Classify(err) != KindConfig || Field(err) != tc.field {
			t.Errorf("%v: %v (Feld %q, erwartet %q)", tc.cfg, err, Field(err), tc.field)
		}
		if s := tc.cfg.Community; s != "" && strings.Contains(fmt.Sprint(err), s) {
			t.Errorf("Community im Fehlertext: %v", err)
		}
	}
	ok := base
	ok.Mode, ok.Community = ModeV1, strings.Repeat("x", 127)
	if err := ok.Validate(); err != nil {
		t.Errorf("127 Zeichen: %v", err)
	}
}

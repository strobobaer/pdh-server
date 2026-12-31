package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
	"pdh/internal/inet"
)

// inetServer: Attrappe eines Servers mit Update-Agent und Skript. Was angewendet ist, steht wie am Server in Dateien.
type inetServer struct {
	t       *testing.T
	root    string
	calls   []string
	applied *inet.NodeApply
	old     string // conf vor der Änderung, zum Zurücknehmen
	refuse  error  // der Agent lehnt ab
	soft    bool
	fail    string // das Skript nimmt nach dem Anwenden zurück
	stay    string // bleibt in dieser Phase
}

func (s *inetServer) put(p, text string) {
	s.t.Helper()
	f := filepath.Join(s.root, filepath.FromSlash(p))
	_ = os.MkdirAll(filepath.Dir(f), 0o700)
	if text == "" {
		_ = os.Remove(f)
		return
	}
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *inetServer) state(id, phase, msg string) {
	s.put("var/lib/pdh-internet/state", fmt.Sprintf("id=%s\nphase=%s\nmsg=%s\nstarted=%d\nchanged=%d\ndeadline=%d\n", id, phase, msg, time.Now().Unix(), time.Now().Unix(), time.Now().Add(5*time.Minute).Unix()))
}

func (s *inetServer) set(p *inet.Proxy) string {
	conf := ""
	if p != nil {
		conf = inet.ProxyRender{Proxy: *p, Mark: "#"}.Files()["conf"]
	}
	old, _ := os.ReadFile(filepath.Join(s.root, "etc/pdh-internet/conf"))
	s.put("etc/pdh-internet/conf", conf)
	s.put("etc/pdh-internet/login", "Streng-Geheim-1")
	s.spread(conf)
	return string(old)
}

// spread: hinterlegt und im System eingetragen.
func (s *inetServer) spread(text string) {
	s.put("etc/pdh-internet/apt", text)
	s.put("etc/apt/apt.conf.d/96pdh-internet", text)
	s.put("etc/pdh-internet/unit", text)
	s.put("etc/systemd/system/pdh-internet.service", text)
}

func (s *inetServer) call(_ context.Context, path string, in, out any) (bool, error) {
	s.calls = append(s.calls, strings.TrimPrefix(path, "/v1/internet/node/"))
	raw, _ := json.Marshal(in)
	switch path {
	case "/v1/internet/node/apply":
		if s.refuse != nil {
			return s.soft, s.refuse
		}
		a := &inet.NodeApply{}
		_ = json.Unmarshal(raw, a)
		s.applied = a
		s.old = s.set(a.Bundle.Proxy)
		switch {
		case s.stay != "":
			s.state(a.ID, s.stay, "")
		case s.fail != "":
			s.restore()
			s.state(a.ID, "restored", s.fail)
		default:
			s.state(a.ID, "wait", "")
		}
	case "/v1/internet/node/confirm":
		s.state(s.applied.ID, "confirmed", "")
	case "/v1/internet/node/revert":
		s.back("Die Änderung wurde von Hand zurückgenommen.")
	case "/v1/internet/node/probe":
		return false, json.Unmarshal([]byte(`{"results":[{"key":"github","state":"ok"}]}`), out)
	}
	return false, nil
}

func (s *inetServer) restore() {
	s.put("etc/pdh-internet/conf", s.old)
	s.spread(s.old)
}

func (s *inetServer) back(msg string) {
	s.restore()
	s.state(s.applied.ID, "restored", msg)
}

type inetPair struct {
	t   *testing.T
	d   map[string]*daemon
	s   map[string]*inetServer
	now time.Time
	off bool
	act string
	old bool // Partner mit älterer Version
	cut bool // Antwort geht verloren
	trm uint64
}

func newInetPair(t *testing.T) *inetPair {
	p := &inetPair{t: t, d: map[string]*daemon{}, s: map[string]*inetServer{}, now: time.Now()}
	for _, id := range []string{"a", "b"} {
		d := fakeDaemon(t, nodeConfig{ID: id, Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Passive, Term: 1, MaintSeq: 1}, newFakeNet())
		s := &inetServer{t: t, root: t.TempDir()}
		d.inetRoot, d.inetAgent, d.wall = s.root, s.call, func() time.Time { return p.now }
		p.d[id], p.s[id] = d, s
		self := id
		d.inetPeerFn = func(ctx context.Context, peer clusterNode, path string, in, out any) error {
			if p.off {
				return errors.New(peer.ID + " nicht erreichbar: aus")
			}
			if p.old {
				return &peerHTTPError{id: peer.ID, code: 404, text: "404 page not found"}
			}
			var req inetPeerReq
			b, _ := json.Marshal(in)
			_ = json.Unmarshal(b, &req)
			// Drüben bestätigt wird erst, was hier schon dauerhaft gilt. Deshalb darf eine Bestätigung auch noch nach einem
			// Rollentausch wirken: Sie macht die Server gleich, nie verschieden.
			if own := d.inetRead(); req.Op == "confirm" && !p.job(self).Sync && (!own.Now.Is(req.ID) || own.Now.Phase != "confirmed") {
				t.Errorf("%s bestätigt drüben, was hier nicht gilt: %+v", self, own.Now)
			}
			b, _ = json.Marshal(p.d[peer.ID].inetTake(ctx, self, req))
			if p.cut {
				p.cut = false
				return errors.New(peer.ID + " nicht erreichbar: abgebrochen")
			}
			return json.Unmarshal(b, out)
		}
	}
	p.roles("a", 1)
	return p
}

func (p *inetPair) roles(active string, term uint64) {
	p.act, p.trm = active, term
	p.beat()
}

// beat: Lebenszeichen in beide Richtungen.
func (p *inetPair) beat() {
	info := map[string]*inet.NodeInfo{}
	for id, d := range p.d {
		info[id] = d.inetRead()
	}
	for id, d := range p.d {
		other := map[string]string{"a": "b", "b": "a"}[id]
		role := map[bool]ha.Role{true: ha.Active, false: ha.Passive}
		d.mu.Lock()
		d.booting, d.unsaved = false, false
		d.p.Role, d.p.Term = role[id == p.act], p.trm
		v := seenView(message{Role: string(role[other == p.act]), Term: p.trm, Ver: "test", Inet: info[other]})
		if p.old {
			v.Last.Inet = nil
		}
		if p.off {
			v.Paths[0].Alive = false
		}
		d.views = map[string]peerView{other: v}
		d.mu.Unlock()
	}
}

// run: n Takte mit je step dazwischen.
func (p *inetPair) run(n int, step time.Duration) {
	for range n {
		p.beat()
		for _, d := range p.d {
			d.inetTick(context.Background())
			if d.p.Maint { // sonst übernähme der andere Server bei einem Ausfall nicht
				p.t.Fatal("Auftrag hat die Wartung eingeschaltet")
			}
		}
		p.now = p.now.Add(step)
	}
	p.beat()
}

func (p *inetPair) job(id string) inet.Job {
	p.t.Helper()
	b := p.d[id].inetSnapshot()
	if b.Job == nil {
		p.t.Fatal("kein Auftrag")
	}
	return b.Job.Job
}

const inetTestID = "0123456789abcdef0123456789abcdef"

func inetTestReq() inetJobReq {
	return inetJobReq{ID: inetTestID, Action: "proxy_set", By: "Ada",
		Bundle: inet.Bundle{Certs: []string{}, Proxy: &inet.Proxy{URL: "http://proxy.example:3128", User: "pdh", ID: inetTestID}, Pass: "Streng-Geheim-1"}}
}

func (p *inetPair) start() {
	p.t.Helper()
	if err := p.d["a"].inetStart(inetTestReq(), false, false, false); err != nil {
		p.t.Fatal(err)
	}
}

func (p *inetPair) keys() [2]string {
	return [2]string{p.d["a"].inetRead().Key, p.d["b"].inetRead().Key}
}

func TestInetJobBothServers(t *testing.T) {
	p := newInetPair(t)
	p.s["b"].stay = "applying"
	p.start()
	p.run(3, 2*time.Second)
	if len(p.s["a"].calls) > 0 || p.s["b"].applied == nil {
		t.Fatalf("a: %v b: %+v", p.s["a"].calls, p.s["b"].applied)
	}
	if a := p.s["b"].applied; a.Frist != inetPeerFrist || a.Bundle.Pass != "Streng-Geheim-1" {
		t.Fatalf("%+v", a)
	}
	// erst wenn der andere Server bestanden hat, ist dieser dran
	p.s["b"].state(inetTestID, "wait", "")
	p.run(3, 2*time.Second)
	if p.s["a"].applied == nil || p.s["a"].applied.Frist != inetSelfFrist {
		t.Fatalf("a: %v", p.s["a"].calls)
	}
	p.run(1, 2*time.Second)
	if j := p.job("a"); j.Phase != inet.JobWait {
		t.Fatalf("%+v", j)
	}
	p.run(20, 2*time.Second)
	if n := strings.Count(strings.Join(p.s["b"].calls, " "), "confirm"); n != 0 {
		t.Fatal("anderer Server vor der Person bestätigt")
	}
	p.s["a"].state(inetTestID, "confirmed", "")
	p.run(4, 2*time.Second)
	if j := p.job("a"); j.Phase != inet.JobDone || j.Msg != "" {
		t.Fatalf("%+v", j)
	}
	if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 {
		t.Fatalf("%v", k)
	}
	// Kennwort: nie in Ablage, Ansicht, Lebenszeichen oder Protokoll
	for id, d := range p.d {
		_ = filepath.WalkDir(d.st.state, func(f string, e os.DirEntry, _ error) error {
			if raw, _ := os.ReadFile(f); strings.Contains(string(raw), "Geheim") {
				t.Errorf("%s: Kennwort in %s", id, f)
			}
			return nil
		})
		v, _ := json.Marshal(d.inetView())
		n, _ := json.Marshal(d.freshInet())
		if strings.Contains(string(v)+string(n), "Geheim") || len(n) > 4<<10 {
			t.Errorf("%s: %s", id, v)
		}
		if d.inetSnapshot().bundle != nil {
			t.Error("Angaben nach dem Ende noch im Speicher")
		}
	}
}

func TestInetJobFailures(t *testing.T) {
	const no = "Die Verbindung zum Proxy startet auf diesem Server nicht."
	for name, c := range map[string]struct {
		prep func(*inetPair)
		then func(*inetPair)
		want string
		self bool // hier wurde angewendet
	}{
		"Partner lehnt ab":       {func(p *inetPair) { p.s["b"].refuse = errors.New(no) }, nil, inetMsgPeerNo + " " + no, false},
		"Partner nimmt zurück":   {func(p *inetPair) { p.s["b"].fail = no }, nil, inetMsgPeerNo + " " + no, false},
		"Partner bleibt hängen":  {func(p *inetPair) { p.s["b"].stay = "applying" }, func(p *inetPair) { p.run(5, 5*time.Minute); p.s["b"].back(inet.MsgTimeout) }, inetMsgPeerLate, false},
		"hier abgelehnt":         {func(p *inetPair) { p.s["a"].refuse = errors.New(no) }, nil, inetMsgSelfNo + " " + no, false},
		"hier zurückgenommen":    {func(p *inetPair) { p.s["a"].fail = no }, nil, inetMsgSelfNo + " " + no, true},
		"nicht bestätigt":        {nil, func(p *inetPair) { p.s["a"].back(inet.MsgTimeout) }, inet.MsgTimeout, true},
		"von Hand zurück":        {nil, func(p *inetPair) { p.s["a"].back("Die Änderung wurde von Hand zurückgenommen.") }, "von Hand", true},
		"abgebrochen am Partner": {func(p *inetPair) { p.s["b"].stay = "applying" }, func(p *inetPair) { _ = p.d["a"].inetCancel(inetTestID); p.s["b"].state(inetTestID, "wait", "") }, inetMsgCancel, false},
		"pdh-ha neu gestartet":   {func(p *inetPair) { p.s["b"].stay = "applying" }, func(p *inetPair) { p.d["a"].inet = newInetRun(); p.s["b"].state(inetTestID, "wait", "") }, inetMsgRestart, false},
		"Partner beim Anwenden weg": {func(p *inetPair) { p.s["b"].stay = "applying" }, func(p *inetPair) {
			p.off = true
			p.run(4, 2*time.Minute)
			p.off = false
			p.s["b"].back(inet.MsgTimeout)
		}, inetMsgPeerGone, false},
		"Partner nach dem Anwenden 0": {nil, func(p *inetPair) { p.s["a"].back(inet.MsgTimeout); p.s["b"].back(inet.MsgTimeout) }, inet.MsgTimeout, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newInetPair(t)
			if c.prep != nil {
				c.prep(p)
			}
			p.start()
			p.run(6, 2*time.Second)
			if c.then != nil {
				c.then(p)
			}
			p.run(40, 10*time.Second)
			j := p.job("a")
			if j.Phase != inet.JobFailed || !strings.Contains(j.Msg, c.want) {
				t.Fatalf("%+v", j)
			}
			if k := p.keys(); k[0] != inet.KeyEmpty || k[1] != inet.KeyEmpty {
				t.Errorf("Rest: %v", k)
			}
			if (p.s["a"].applied != nil) != c.self {
				t.Errorf("hier angewendet: %v", p.s["a"].applied)
			}
		})
	}
}

// Eine verlorene Antwort führt nichts doppelt aus.
func TestInetJobLostAnswer(t *testing.T) {
	p := newInetPair(t)
	p.cut = true
	p.start()
	p.run(12, 3*time.Second)
	if j := p.job("a"); j.Phase != inet.JobWait || strings.Count(strings.Join(p.s["b"].calls, " "), "apply") != 1 {
		t.Fatalf("%+v %v", j, p.s["b"].calls)
	}
}

// Bestätigen erreicht den anderen Server nicht: Sein Wecker nimmt zurück, danach wird einmal nachgeholt.
func TestInetCatchUpAfterMissedConfirm(t *testing.T) {
	p := newInetPair(t)
	p.start()
	p.run(6, 2*time.Second)
	p.off = true
	p.s["a"].state(inetTestID, "confirmed", "")
	p.run(4, 10*time.Minute)
	p.s["b"].back(inet.MsgTimeout)
	p.off = false
	p.run(12, 5*time.Second)
	if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 {
		t.Fatalf("%v, %+v", k, p.job("a"))
	}
	j := p.job("a")
	if !j.Auto || !j.Sync || j.Phase != inet.JobDone || strings.Count(strings.Join(p.s["a"].calls, " "), "apply") != 1 {
		t.Fatalf("%+v %v", j, p.s["a"].calls)
	}
	// von Hand am anderen Server entfernt: bleibt weg
	n := len(p.s["b"].calls)
	p.s["b"].set(nil)
	p.s["b"].state("ff", "off", "")
	p.run(20, time.Minute)
	if len(p.s["b"].calls) != n || p.d["a"].inetView().Self.Key == p.d["b"].inetView().Self.Key {
		t.Fatal("Handänderung rückgängig gemacht")
	}
	// „Angleichen“ holt sie auf Knopfdruck
	if err := p.d["a"].inetSync("Ada", true, "", false, false); err != nil {
		t.Fatal(err)
	}
	p.run(8, 5*time.Second)
	if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 || !p.s["b"].applied.Docker || p.job("a").Msg != inetMsgSynced {
		t.Fatalf("%v %+v", k, p.job("a"))
	}
	if err := p.d["a"].inetSync("Ada", false, "", false, false); err == nil || err.Error() != inetMsgSame {
		t.Fatal(err)
	}
}

// Rollentausch während der Frist: Der Auftrag endet, jeder Wecker bleibt für sich. Bestätigt die Person am neuen aktiven
// Server, bekommt der andere die Änderung nach.
func TestInetJobRoleChange(t *testing.T) {
	p := newInetPair(t)
	p.start()
	p.run(6, 2*time.Second)
	p.roles("b", 2)
	p.run(2, 2*time.Second)
	if j := p.job("a"); j.Phase != inet.JobFailed || j.Msg != inetMsgRole {
		t.Fatalf("%+v", j)
	}
	if v := p.d["b"].inetView(); !v.Active || v.Self.Now.Phase != "wait" || v.Job != nil || v.Compare() != inet.Same {
		t.Fatalf("%+v", v)
	}
	p.s["a"].back(inet.MsgTimeout)
	p.run(2, 2*time.Second)
	if v := p.d["b"].inetView(); v.Compare() != inet.Differs {
		t.Fatal(v.Compare())
	}
	p.s["b"].state(inetTestID, "confirmed", "")
	p.run(12, 5*time.Second)
	if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 {
		t.Fatalf("nicht nachgeholt: %v", k)
	}
	if !strings.Contains(strings.Join(p.s["b"].calls, " "), "nextcloud") {
		t.Fatal("Nextcloud nach der Übernahme nicht abgeglichen")
	}
}

func TestInetStartRefused(t *testing.T) {
	for name, c := range map[string]struct {
		prep func(*inetPair)
		want string
	}{
		"Partner weg":    {func(p *inetPair) { p.off = true }, inetMsgPeerGone},
		"Partner zu alt": {func(p *inetPair) { p.old = true }, inetMsgPeerOld},
		"nicht aktiv":    {func(p *inetPair) { p.act = "b" }, inetMsgNoCluster},
		"Partner offen":  {func(p *inetPair) { p.s["b"].state("ff", "wait", "") }, inetMsgBusy},
		"hier offen":     {func(p *inetPair) { p.s["a"].state("ff", "restore_failed", "") }, inetMsgBusy},
		"Update":         {func(p *inetPair) { p.d["a"].up.job = ha.UpdateJob{ID: "u1", Phase: ha.UpAsk} }, inetMsgUpdate},
	} {
		p := newInetPair(t)
		c.prep(p)
		p.beat()
		if err := p.d["a"].inetStart(inetTestReq(), false, false, false); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Während einer Änderung startet kein Update, und umgekehrt.
func TestInetBlocksUpdate(t *testing.T) {
	p := newInetPair(t)
	p.start()
	_, _, err := p.d["a"].startUpdate(updateStartReq{Commit: strings.Repeat("a", 40), Force: true})
	if err == nil || !strings.Contains(err.Error(), "Internetzugang") {
		t.Fatal(err)
	}
}

// Nur der aktive Server mit der richtigen Amtszeit darf dem anderen etwas auftragen.
func TestInetPeerOnlyFromActive(t *testing.T) {
	p := newInetPair(t)
	a := &inet.NodeApply{ID: inetTestID}
	for name, c := range map[string]struct {
		at, from string
		term     uint64
	}{"am aktiven": {"a", "b", 1}, "alte Amtszeit": {"b", "a", 0}, "künftige Amtszeit": {"b", "a", 7}, "Fremder": {"b", "w", 1}} {
		if r := p.d[c.at].inetTake(context.Background(), c.from, inetPeerReq{Term: c.term, Op: "apply", Apply: a}); r.Err == "" || p.s[c.at].applied != nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	w := httptest.NewRecorder()
	p.d["b"].inetPeerHTTP(w, httptest.NewRequest(http.MethodPost, inetPeerPath, strings.NewReader("{}")))
	if w.Code != http.StatusForbidden {
		t.Errorf("ohne Knotenzertifikat: %d", w.Code)
	}
}

func TestInetProbePeer(t *testing.T) {
	p := newInetPair(t)
	probe := func() inet.PeerProbe {
		w := httptest.NewRecorder()
		apiHandler(p.d["a"]).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/internet/probe", strings.NewReader(`{"keys":["github"]}`)))
		var r inet.PeerProbe
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		return r
	}
	if r := probe(); r.ID != "b" || len(r.Results) != 1 || r.Err != "" {
		t.Fatalf("%+v", r)
	}
	p.off = true
	p.beat()
	if r := probe(); r.Err != inetMsgPeerGone {
		t.Fatalf("%+v", r)
	}
}

// Verbundverkehr geht nie über einen Proxy, auch wenn einer in der Umgebung steht.
func TestPeerTrafficNeverViaProxy(t *testing.T) {
	src, err := os.ReadFile("vip_check.go")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(src), "tr := &http.Transport{TLSClientConfig")
	if i < 0 || strings.Contains(string(src)[i:i+400], "Proxy:") {
		t.Fatal("peerPostIn: der Transport darf keinen Proxy nennen")
	}
	script, err := os.ReadFile(filepath.Join("..", "update-agent", "internet_script.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(script), "\n") {
		if strings.Contains(l, "for u in ") && strings.Contains(l, "pdh-ha") {
			t.Errorf("pdh-ha bekommt eine Proxy-Umgebung: %s", l)
		}
	}
	unit, err := os.ReadFile(filepath.Join("..", "..", "scripts", "install-pdh-ha.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(unit); strings.Contains(s, "proxy.env") || strings.Contains(s, "pdh-internet/env") {
		t.Error("Einheit pdh-ha liest eine Proxy-Umgebung")
	}
}

// Fällt der aktive Server nach der Bestätigung aus, kennen beide dieselbe Änderung mit verschiedenem Ausgang.
func TestInetHealAfterCrash(t *testing.T) {
	setup := func(t *testing.T) *inetPair {
		p := newInetPair(t)
		p.start()
		p.run(6, 2*time.Second)
		p.s["a"].state(inetTestID, "confirmed", "") // hier bestätigt, drüben kommt nichts mehr an
		p.roles("b", 2)
		return p
	}
	t.Run("noch in der Frist", func(t *testing.T) {
		p := setup(t)
		p.run(8, 5*time.Second)
		if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 || p.d["b"].inetRead().Now.Phase != "confirmed" {
			t.Fatalf("%v %+v", k, p.d["b"].inetRead().Now)
		}
	})
	t.Run("schon zurückgenommen", func(t *testing.T) {
		p := setup(t)
		p.s["b"].back(inet.MsgTimeout)
		p.run(12, 5*time.Second)
		if k := p.keys(); k[0] != inet.KeyEmpty || k[1] != inet.KeyEmpty {
			t.Fatalf("%v", k)
		}
		if j := p.job("b"); !j.Lost || !j.Auto || j.Phase != inet.JobDone || j.Msg != inetMsgLost {
			t.Fatalf("%+v", j)
		}
		n := len(p.s["a"].calls)
		if p.run(20, time.Minute); len(p.s["a"].calls) != n {
			t.Fatal("mehr als einmal angeglichen")
		}
	})
	t.Run("alter aktiver Server wieder aktiv", func(t *testing.T) {
		p := setup(t)
		p.s["b"].back(inet.MsgTimeout)
		p.roles("a", 3)
		p.run(12, 5*time.Second)
		if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 {
			t.Fatalf("bestätigte Änderung nicht nachgeholt: %v", k)
		}
	})
	t.Run("von Hand zurückgenommen bleibt", func(t *testing.T) {
		p := setup(t)
		p.s["b"].back("Die Änderung wurde von Hand zurückgenommen.")
		n := len(p.s["a"].calls)
		p.run(12, 5*time.Second)
		if len(p.s["a"].calls) != n {
			t.Fatal(p.s["a"].calls)
		}
	})
}

// Ein Abbruch, der beim Übergang zum Warten ankommt, gilt.
func TestInetCancelWhileWaiting(t *testing.T) {
	p := newInetPair(t)
	p.start()
	p.run(6, 2*time.Second)
	if j := p.job("a"); j.Phase != inet.JobWait {
		t.Fatalf("%+v", j)
	}
	if err := p.d["a"].inetCancel(inetTestID); err != nil {
		t.Fatal(err)
	}
	p.run(12, 5*time.Second)
	if k := p.keys(); k[0] != inet.KeyEmpty || k[1] != inet.KeyEmpty || p.job("a").Msg != inetMsgCancel {
		t.Fatalf("%v %+v", k, p.job("a"))
	}
}

// Die Angaben werden zusammen mit dem Auftrag sichtbar, und ein zugleich laufender Takt verliert die Sperre nicht.
func TestInetStartPublishesTogether(t *testing.T) {
	p := newInetPair(t)
	d := p.d["a"]
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			if b := d.inetSnapshot(); b.Job.open() && b.bundle == nil {
				t.Error("Auftrag ohne Angaben sichtbar")
				return
			}
			d.inetBusy()
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	p.start()
	time.Sleep(20 * time.Millisecond)
	close(stop)
	<-done
	if !d.inet.busy.Load() {
		t.Error("Sperre gegen Updates verloren")
	}
}

// Auftrag und Update schließen sich auch dann aus, wenn das Update nach der ersten Prüfung beginnt.
func TestInetStartLosesToUpdate(t *testing.T) {
	p := newInetPair(t)
	d := p.d["a"]
	d.inet.mu.Lock() // hält inetStart zwischen Prüfung und Annahme an
	res := make(chan error, 1)
	go func() { res <- d.inetStart(inetTestReq(), false, false, false) }()
	time.Sleep(50 * time.Millisecond)
	d.mu.Lock()
	d.up.job = ha.UpdateJob{ID: "u1", Phase: ha.UpAsk}
	d.mu.Unlock()
	d.inet.mu.Unlock()
	if err := <-res; err == nil || err.Error() != inetMsgUpdate || d.inetSnapshot().Job != nil {
		t.Fatalf("%v %+v", err, d.inetSnapshot().Job)
	}
}

// Solange der Agent am anderen Server beauftragt wird, beginnt dort kein Update.
func TestInetTakeClaims(t *testing.T) {
	p := newInetPair(t)
	b := p.d["b"]
	call, held := b.inetAgent, false
	b.inetAgent = func(ctx context.Context, path string, in, out any) (bool, error) {
		b.mu.Lock()
		held = held || b.inetOpenLocked("a")
		b.mu.Unlock()
		return call(ctx, path, in, out)
	}
	p.start()
	p.run(2, 2*time.Second)
	if a := p.s["b"].applied; !held || a == nil || a.From != "a" || a.Term != 1 || a.Role != inet.RolePassive {
		t.Fatalf("%v %+v", held, a)
	}
	p.run(3, 2*time.Second)
	if a := p.s["a"].applied; a == nil || a.From != "a" || a.Role != inet.RoleActive || b.inet.claims.Load() != 0 {
		t.Fatalf("%+v", a)
	}
}

// Ein Takt mit älterem Stand gibt die Sperre nicht frei, die ein inzwischen angenommener Auftrag gesetzt hat.
func TestInetTickKeepsFreshBusy(t *testing.T) {
	p := newInetPair(t)
	b := p.d["b"]
	b.inetTick(context.Background())
	b.inet.mu.Lock()
	done := make(chan struct{})
	go func() { b.inetTick(context.Background()); close(done) }()
	time.Sleep(200 * time.Millisecond) // der Takt wartet jetzt an der Ablage
	p.s["b"].state(inetTestID, "applying", "")
	b.inet.busy.Store(true)
	b.inet.mu.Unlock()
	<-done
	if !b.inet.busy.Load() {
		t.Fatal("Update könnte trotz offener Änderung starten")
	}
}

// Zwischen der Annahme beim Agenten und dem ersten Eintrag des Skripts vergeht Zeit: Auch dann startet kein Update.
func TestInetTakenHoldsUntilVisible(t *testing.T) {
	for name, c := range map[string]struct {
		then func(*inetPair)
		open bool
	}{
		"noch nichts zu sehen": {func(*inetPair) {}, true},
		"läuft":                {func(p *inetPair) { p.s["b"].state(inetTestID, "applying", "") }, true},
		"zurückgenommen":       {func(p *inetPair) { p.s["b"].state(inetTestID, "restored", "") }, false},
		"vom Skript abgelehnt": {func(p *inetPair) {
			p.s["b"].put("var/lib/pdh-internet/hinweis", fmt.Sprintf("at=%d\nmsg=Nein\n", time.Now().Unix()))
		}, false},
		"nie begonnen": {func(p *inetPair) { p.now = p.now.Add(inetSoftMax + time.Second) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newInetPair(t)
			b := p.d["b"]
			b.inetAgent = func(context.Context, string, any, any) (bool, error) { return false, nil }
			if res := b.inetTake(context.Background(), "a", inetPeerReq{Term: 1, Op: "apply", Apply: &inet.NodeApply{ID: inetTestID}}); res.Err != "" {
				t.Fatal(res.Err)
			}
			c.then(p)
			b.inetTick(context.Background())
			b.mu.Lock()
			defer b.mu.Unlock()
			if got := b.inetOpenLocked("a"); got != c.open {
				t.Errorf("offen: %v", got)
			}
		})
	}
}

// Der Agent fragt unmittelbar vor dem Start, ob der Auftrag noch gilt.
func TestInetMay(t *testing.T) {
	p := newInetPair(t)
	may := func(at, from string, term uint64) int {
		w := httptest.NewRecorder()
		apiHandler(p.d[at]).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/internet/may", strings.NewReader(fmt.Sprintf(`{"from":%q,"term":%d}`, from, term))))
		return w.Code
	}
	if may("a", "a", 1) != 200 || may("b", "a", 1) != 200 || may("a", "a", 2) == 200 || may("b", "a", 2) == 200 || may("a", "b", 1) == 200 {
		t.Error("Amtszeit oder Rolle falsch beurteilt")
	}
	p.roles("b", 2)
	if may("a", "a", 1) == 200 || may("b", "a", 1) == 200 || may("b", "b", 2) != 200 {
		t.Error("nach dem Rollentausch falsch beurteilt")
	}
}

// Eine Rücknahme, die nicht gelingt, sperrt Updates nur so lange wie beim Agenten.
func TestInetStuckUndoReleasesUpdate(t *testing.T) {
	p := newInetPair(t)
	open := func() bool {
		p.run(1, time.Second)
		d := p.d["a"]
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.inetOpenLocked("b")
	}
	stuck := func(id string, ago time.Duration) {
		p.s[id].put("var/lib/pdh-internet/state", fmt.Sprintf("id=ff\nphase=restore_failed\nstarted=1\nundo_at=%d\nchanged=1\n", time.Now().Add(-ago).Unix()))
	}
	for _, id := range []string{"a", "b"} {
		if stuck(id, 10*time.Minute); !open() {
			t.Errorf("%s: frische Rücknahme sperrt nicht", id)
		}
		if stuck(id, 40*time.Minute); open() {
			t.Errorf("%s: sperrt ohne Wecker länger als eine halbe Stunde", id)
		}
		p.s[id].put("etc/systemd/system/pdh-internet-wecker.timer", "x")
		if !open() {
			t.Errorf("%s: mit Wecker zu früh frei", id)
		}
		if stuck(id, 25*time.Hour); open() {
			t.Errorf("%s: sperrt länger als 24 Stunden", id)
		}
		p.s[id].put("var/lib/pdh-internet/state", "")
	}
}

// Nimmt der andere Server einen gescheiterten Auftrag erst spät an, wird er gleich zurückgenommen.
func TestInetLateApplyIsUndone(t *testing.T) {
	p := newInetPair(t)
	p.s["b"].stay = "applying"
	p.start()
	p.run(2, 2*time.Second)
	ap := *p.s["b"].applied
	p.s["b"].back("weg")
	p.s["b"].put("var/lib/pdh-internet/state", "") // hat noch nichts begonnen
	_ = p.d["a"].inetCancel(inetTestID)
	p.run(10, 10*time.Second)
	if j := p.job("a"); j.Phase != inet.JobFailed {
		t.Fatalf("%+v", j)
	}
	p.s["b"].stay = ""
	_, _ = p.s["b"].call(context.Background(), "/v1/internet/node/apply", &ap, nil)
	p.run(4, 10*time.Second)
	if n := p.d["b"].inetRead(); n.Now.Phase != "restored" || n.Key != inet.KeyEmpty {
		t.Fatalf("%+v", n.Now)
	}
}

// Lässt sich der Auftrag nicht speichern, dreht die Schleife nicht durch.
func TestInetSaveErrorNoBusyLoop(t *testing.T) {
	p := newInetPair(t)
	p.start()
	d := p.d["a"]
	for len(d.inet.kick) > 0 {
		<-d.inet.kick
	}
	f := d.st.statePath(inetJobFile)
	_ = os.Remove(f)
	if err := os.MkdirAll(filepath.Join(f, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	d.inetStepTo(inetTestID, inet.JobBack, "x")
	if len(d.inet.kick) != 0 || p.job("a").Phase != inet.JobPeer {
		t.Fatalf("%d %+v", len(d.inet.kick), p.job("a"))
	}
}

// „Ältere Version“ sagt nur der HTTP-Status, nicht eine Zahl im Text.
func TestInetPeerOldByStatus(t *testing.T) {
	d := newInetPair(t).d["a"]
	for _, c := range []struct {
		err error
		old bool
	}{{errors.New("b nicht erreichbar: dial tcp 203.0.113.4:40404: refused"), false}, {&peerHTTPError{"b", 500, "404"}, false}, {fmt.Errorf("x: %w", &peerHTTPError{"b", 404, "nicht da"}), true}} {
		d.inetPeerFn = func(context.Context, clusterNode, string, any, any) error { return c.err }
		if _, err := d.inetPeerCall(context.Background(), clusterNode{ID: "b"}, inetPeerReq{}); errors.Is(err, errInetOld) != c.old {
			t.Errorf("%v: %v", c.err, err)
		}
	}
}

// Ein nicht lesbarer Verbund ist kein Einzelserver.
func TestInetViewUnreadable(t *testing.T) {
	d := newInetPair(t).d["a"]
	if v := d.inetView(); v.Err != "" || v.SelfID != "a" || v.PeerID != "b" {
		t.Fatalf("%+v", v)
	}
	d.loadErr = "kaputt"
	if v := d.inetView(); v.Err == "" {
		t.Error("Ladefehler nicht gemeldet")
	}
	d.loadErr, d.configured = "", false
	if v := d.inetView(); v.Err == "" {
		t.Error("nicht geladen, aber als Einzelserver gemeldet")
	}
}

// Hat nur der andere Server etwas eingetragen, bleibt nach der Übernahme sein Proxy in Nextcloud: auch dann abgleichen.
func TestInetNextcloudWithoutOwnChange(t *testing.T) {
	p := newInetPair(t)
	p.run(3, 2*time.Minute)
	if len(p.s["a"].calls) != 0 {
		t.Fatal(p.s["a"].calls)
	}
	p.s["a"].put("etc/pdh/internet-nextcloud/nc-proxy", "http://127.0.0.1:3129\n")
	p.run(3, 2*time.Minute)
	if c := p.s["a"].calls; len(c) != 1 || c[0] != "nextcloud" {
		t.Fatal(c)
	}
}

// Der Zwischenstand einer Rücknahme steht nicht in der Schlussmeldung.
func TestInetFinalMessage(t *testing.T) {
	p := newInetPair(t)
	p.start()
	p.run(6, 2*time.Second)
	p.s["a"].state(inetTestID, "restore_failed", inet.MsgTimeout+" Die Rücknahme läuft.")
	p.run(2, 2*time.Second)
	p.s["a"].back(inet.MsgTimeout)
	p.run(12, 5*time.Second)
	if j := p.job("a"); j.Phase != inet.JobFailed || j.Msg != inet.MsgTimeout {
		t.Fatalf("%+v", j)
	}
}

// Dateien allein sind kein Stand: Ein Server, bei dem nichts eingetragen ist, wird angeglichen, auch wenn die Kennung stimmt.
func TestInetSyncRepairsLooseNode(t *testing.T) {
	p := newInetPair(t)
	q := inetTestReq().Bundle.Proxy
	p.s["a"].set(q)
	p.s["b"].set(q)
	p.s["b"].put("etc/apt/apt.conf.d/96pdh-internet", "")
	p.beat()
	if v := p.d["a"].inetView(); v.Compare() != inet.Differs {
		t.Fatal(v.Compare())
	}
	if err := p.d["a"].inetSync("Ada", false, "", false, false); err != nil {
		t.Fatal(err)
	}
	p.run(8, 5*time.Second)
	if v := p.d["a"].inetView(); v.Compare() != inet.Same {
		t.Fatalf("%+v", p.job("a"))
	}
	p.s["a"].put("etc/apt/apt.conf.d/96pdh-internet", "")
	p.beat()
	if err := p.d["a"].inetSync("Ada", false, "", false, false); err == nil || err.Error() != inetMsgLoose {
		t.Fatal(err)
	}
}

func inetTestIdent(t *testing.T) (secret, fingerprint string) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "pdh"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := x509.MarshalPKCS8PrivateKey(k)
	id, err := inet.ParseIdent([][]byte{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})}, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return id.Secret, id.Fingerprint
}

// Eine ältere Fassung am anderen Server ließe das eigene Zertifikat still weg: Sie bekommt weder Auftrag noch Prüfung damit.
func TestInetIdentNeedsNewPeer(t *testing.T) {
	p := newInetPair(t)
	req := inetTestReq()
	key, fp := inetTestIdent(t)
	req.Bundle.Proxy.URL, req.Bundle.Proxy.Cert, req.Bundle.Ident = "https://proxy.example:3129", fp, key
	know := func(v bool) {
		p.beat()
		d := p.d["a"]
		d.mu.Lock()
		defer d.mu.Unlock()
		view := d.views["b"]
		n := *view.Last.Inet
		n.Ident = v
		view.Last.Inet = &n
		d.views["b"] = view
	}
	probe := func() string {
		w := httptest.NewRecorder()
		apiHandler(p.d["a"]).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/internet/probe", strings.NewReader(`{"keys":["github"],"ident":"x"}`)))
		var r inet.PeerProbe
		_ = json.Unmarshal(w.Body.Bytes(), &r)
		return r.Err
	}
	know(false)
	if err := p.d["a"].inetStart(req, false, false, false); err == nil || err.Error() != inetMsgPeerOld {
		t.Errorf("%v", err)
	}
	if e := probe(); e != inetMsgPeerOld {
		t.Errorf("Prüfung: %q", e)
	}
	know(true)
	if e := probe(); e != "" {
		t.Errorf("Prüfung: %q", e)
	}
	bad := req
	bad.Bundle.Ident = strings.Split(key, "-----BEGIN PRIVATE")[0]
	if err := p.d["a"].inetStart(bad, false, false, false); err == nil || err.Error() != inetMsgUnreadable {
		t.Errorf("unbrauchbares Zertifikat: %v", err)
	}
	if err := p.d["a"].inetStart(req, false, false, false); err != nil {
		t.Fatal(err)
	}
	p.run(3, 2*time.Second)
	if a := p.s["b"].applied; a == nil || a.Bundle.Ident != key {
		t.Fatalf("%+v", a)
	}
	// nichts davon in Ablage und Ereignissen
	_ = filepath.WalkDir(filepath.Dir(p.d["a"].st.statePath(inetJobFile)), func(f string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if raw, _ := os.ReadFile(f); strings.Contains(string(raw), "PRIVATE KEY") {
				t.Errorf("Schlüssel in %s", f)
			}
		}
		return nil
	})
}

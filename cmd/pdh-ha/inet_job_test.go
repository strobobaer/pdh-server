package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	return string(old)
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
			s.put("etc/pdh-internet/conf", s.old)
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

func (s *inetServer) back(msg string) {
	s.put("etc/pdh-internet/conf", s.old)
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
				return errors.New(peer.ID + ": 404 page not found")
			}
			var req inetPeerReq
			b, _ := json.Marshal(in)
			_ = json.Unmarshal(b, &req)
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
		}
		p.now = p.now.Add(step)
	}
	p.beat()
}

func (p *inetPair) job(id string) inet.Job {
	p.t.Helper()
	b, _ := p.d[id].inetSnapshot()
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
	if err := p.d["a"].inetStart(inetTestReq(), false, false); err != nil {
		p.t.Fatal(err)
	}
}

func (p *inetPair) keys() [2]string {
	return [2]string{p.d["a"].inetRead().Key, p.d["b"].inetRead().Key}
}

func (p *inetPair) maint() bool {
	p.d["a"].mu.Lock()
	defer p.d["a"].mu.Unlock()
	return p.d["a"].p.Maint
}

func TestInetJobBothServers(t *testing.T) {
	p := newInetPair(t)
	p.s["b"].stay = "applying"
	p.start()
	p.run(3, 2*time.Second)
	if len(p.s["a"].calls) > 0 || p.s["b"].applied == nil || p.maint() {
		t.Fatalf("a: %v b: %+v Wartung %v", p.s["a"].calls, p.s["b"].applied, p.maint())
	}
	if a := p.s["b"].applied; a.Frist != inetPeerFrist || a.Bundle.Pass != "Streng-Geheim-1" {
		t.Fatalf("%+v", a)
	}
	// erst wenn der andere Server bestanden hat, ist dieser dran – mit Wartung
	p.s["b"].state(inetTestID, "wait", "")
	p.run(3, 2*time.Second)
	if p.s["a"].applied == nil || p.s["a"].applied.Frist != inetSelfFrist || !p.maint() {
		t.Fatalf("a: %v Wartung %v", p.s["a"].calls, p.maint())
	}
	p.run(1, 2*time.Second)
	if j := p.job("a"); j.Phase != inet.JobWait {
		t.Fatalf("%+v", j)
	}
	p.run(20, 2*time.Second)
	if p.maint() {
		t.Fatal("eigene Wartung bleibt an")
	}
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
		if _, bundle := d.inetSnapshot(); bundle != nil {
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
			if p.maint() {
				t.Error("Wartung bleibt an")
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
	if err := p.d["a"].inetSync("Ada", true, "", false); err != nil {
		t.Fatal(err)
	}
	p.run(8, 5*time.Second)
	if k := p.keys(); k[0] != k[1] || len(k[0]) != 16 || !p.s["b"].applied.Docker || p.job("a").Msg != inetMsgSynced {
		t.Fatalf("%v %+v", k, p.job("a"))
	}
	if err := p.d["a"].inetSync("Ada", false, "", false); err == nil || err.Error() != inetMsgSame {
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
		if err := p.d["a"].inetStart(inetTestReq(), false, false); err == nil || !strings.Contains(err.Error(), c.want) {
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

// Eine fremde Wartung schaltet der Auftrag nie aus.
func TestInetForeignMaintenanceStays(t *testing.T) {
	p := newInetPair(t)
	if err := p.d["a"].setMaintenance(true); err != nil {
		t.Fatal(err)
	}
	p.start()
	p.run(6, 2*time.Second)
	p.s["a"].state(inetTestID, "confirmed", "")
	p.run(40, 5*time.Second)
	if !p.maint() {
		t.Fatal("fremde Wartung ausgeschaltet")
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

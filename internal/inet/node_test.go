package inet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func putFile(t *testing.T, root, p, body string) {
	t.Helper()
	p = rooted(root, p)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadBundleAndKey(t *testing.T) {
	root := t.TempDir()
	b, err := ReadBundle(root)
	if err != nil || b.Key() != KeyEmpty {
		t.Fatalf("%v %q", err, b.Key())
	}
	const secret = "Geh%eim\"$x"
	files := ProxyRender{Proxy: Proxy{URL: "http://proxy.example:3128", User: "ada", ID: "eins", Port: 3129}, Pass: secret, Fixed: FixedDirect("a", nil), Mark: "# x"}.Files()
	for n, body := range files {
		putFile(t, root, ProxyDir+"/"+n, body)
	}
	b, err = ReadBundle(root)
	if err != nil || b.Proxy == nil || b.Pass != secret || len(b.Key()) != 16 {
		t.Fatalf("%v %+v", err, b)
	}
	// Die Kennung ist öffentlich: Sie hängt nie am Kennwort, der Port gilt nur hier.
	c := b
	p := *b.Proxy
	c.Pass, c.Proxy, p.Port = "anders", &p, 1
	if c.Key() != b.Key() {
		t.Error("Kennung hängt an Kennwort oder Port")
	}
	p.ID = "zwei"
	if c.Key() == b.Key() {
		t.Error("neue Angaben, gleiche Kennung")
	}
	// Ein halber Stand geht nie weiter
	if err := os.Remove(rooted(root, ProxyDir+"/login")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadBundle(root); err == nil || ReadNode(root, time.Now()).Key != "" {
		t.Error("fehlendes Kennwort nicht bemerkt")
	}
}

// Eingetragen ist nur, was im System genauso steht wie hinterlegt.
func TestReadNodeLooseProxy(t *testing.T) {
	const apt, unit = "/etc/apt/apt.conf.d/96pdh-internet", "/etc/systemd/system/pdh-internet.service"
	render := func(url string) map[string]string {
		return ProxyRender{Proxy: Proxy{URL: url, User: "ada", ID: "eins", Port: 3129}, Pass: "x", Fixed: FixedDirect("a", nil), Mark: "# x"}.Files()
	}
	root, want := t.TempDir(), render("http://b.example:3128")
	for n, body := range want {
		putFile(t, root, ProxyDir+"/"+n, body)
	}
	loose := func() bool { return ReadNode(root, time.Now()).Loose }
	if !loose() {
		t.Error("nichts verteilt, aber als eingetragen gemeldet")
	}
	putFile(t, root, apt, want["apt"])
	if !loose() {
		t.Error("Vermittler fehlt, aber als eingetragen gemeldet")
	}
	putFile(t, root, unit, want["unit"])
	if loose() {
		t.Error("vollständig eingetragen, aber nicht so gemeldet")
	}
	putFile(t, root, apt, "# x\nAcquire::http::Proxy \"http://a.example:3128\";\n")
	if !loose() {
		t.Error("apt benutzt noch den alten Proxy, aber als eingetragen gemeldet")
	}
	// ohne Anmeldung gibt es keinen Vermittler
	root = t.TempDir()
	for n, body := range (ProxyRender{Proxy: Proxy{URL: "http://b.example:3128", ID: "eins"}, Mark: "# x"}).Files() {
		putFile(t, root, ProxyDir+"/"+n, body)
		if n == "apt" {
			putFile(t, root, apt, body)
		}
	}
	if loose() {
		t.Error("ohne Vermittler vollständig eingetragen, aber nicht so gemeldet")
	}
}

func TestReadNodeStaysSmall(t *testing.T) {
	root, long := t.TempDir(), strings.Repeat("ä", 5000)
	putFile(t, root, StateDir+"/state", "id="+long+"\nphase=wait\nby="+long+"\nmsg="+long+"\nwarn="+long+"\nstarted=100\ndeadline=400\n")
	putFile(t, root, StateDir+"/hinweis", "at=200\nmsg="+long+"\n")
	n := ReadNode(root, time.Now())
	raw, err := json.Marshal(n)
	if err != nil || len(raw) > 6000 || n.Now == nil || !n.Now.Open() || !n.Now.Deadline.Equal(time.Unix(400, 0)) {
		t.Errorf("%v, %d Byte", err, len(raw))
	}
}

func TestClusterCompare(t *testing.T) {
	node := func(k string) *NodeInfo { return &NodeInfo{Key: k} }
	for want, l := range map[string][]*ClusterView{
		Same:    {{PeerSeen: true, Self: node("a"), Peer: node("a")}},
		Differs: {{PeerSeen: true, Self: node("a"), Peer: node(KeyEmpty)}, {PeerSeen: true, Self: node("a"), Peer: node("")}},
		Unknown: {nil, {Self: node("a"), Peer: node("b")}, {PeerSeen: true, Self: node("a")}, {PeerSeen: true, Self: node(""), Peer: node("a")}},
	} {
		for i, v := range l {
			if got := v.Compare(); got != want {
				t.Errorf("%s %d: %s", want, i, got)
			}
		}
	}
	if v := (&ClusterView{PeerSeen: true, Self: node("a"), Peer: &NodeInfo{Key: "a", Loose: true}}); v.Compare() != Differs {
		t.Error("nur hinterlegt, aber als gleich gemeldet")
	}
	wait := &NodeInfo{Key: "b", Now: &Change{ID: "x", Phase: "wait"}}
	if v := (&ClusterView{PeerSeen: true, Self: node("a"), Peer: wait}); !v.Busy() {
		t.Error("offene Änderung am anderen Server übersehen")
	}
	if v := (&ClusterView{Self: node("a"), Peer: wait}); v.Busy() {
		t.Error("alter Stand eines nicht erreichbaren Servers zählt als offen")
	}
}

func TestProxyCheck(t *testing.T) {
	ok := Proxy{URL: "http://proxy.example:3128", User: "ada", Direct: []string{".haus.example", "203.0.113.0/24"}}
	if err := ok.Check("x", ""); err != nil {
		t.Error(err)
	}
	for _, p := range []Proxy{{URL: "proxy.example:3128"}, {URL: "http://x:1\nA=1"}, {URL: ok.URL, User: "a\nb"}, {URL: ok.URL, Direct: []string{"a b"}}} {
		if p.Check("x", "") == nil {
			t.Errorf("angenommen: %+v", p)
		}
	}
}

// pdh-ha erkennt am Satz, dass die Frist abgelaufen ist.
func TestMsgTimeoutInScript(t *testing.T) {
	s, err := os.ReadFile("../../cmd/update-agent/internet_script.sh")
	if err != nil || !strings.Contains(string(s), MsgTimeout) {
		t.Errorf("%v: Satz fehlt im Skript", err)
	}
}

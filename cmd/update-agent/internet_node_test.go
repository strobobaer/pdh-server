package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"pdh/internal/inet"
)

const inetTestID = "0123456789abcdef0123456789abcdef"

func (f *inetFixture) haDown() {
	f.a.inetHAFn = func(context.Context, string, string, any, any) (int, error) { return 0, errors.New("dial unix") }
}

type haCall struct{ path, body string }

// haFixture: Verbund mit einem pdh-ha, das jeden Auftrag annimmt.
func (f *inetFixture) haFixture(t *testing.T, view inet.ClusterView) *[]haCall {
	t.Helper()
	f.put(t, "etc/pdh/ha/node.json", "{}")
	if view.SelfID == "" && view.Err == "" {
		view.SelfID = "a"
	}
	calls := &[]haCall{}
	f.a.inetHAFn = func(_ context.Context, method, path string, body, out any) (int, error) {
		if method == http.MethodGet {
			raw, _ := json.Marshal(view)
			return 200, json.Unmarshal(raw, out)
		}
		raw, _ := json.Marshal(body)
		*calls = append(*calls, haCall{path, string(raw)})
		if path == "/v1/internet/probe" {
			return 200, json.Unmarshal([]byte(`{"id":"b","results":[{"key":"github","state":"ok"}]}`), out)
		}
		return 200, nil
	}
	return calls
}

// Im Verbund ändert der Agent der Seite nichts selbst: pdh-ha bekommt den ganzen gewünschten Stand.
func TestInetClusterApplyGoesToHA(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	ca, ca2 := inetTestCA(t, "Firewall"), inetTestCA(t, "Neu")
	f, _ := proxyFixture(t)
	f.put(t, "etc/pdh/internet/certs/pdh-internet-"+ca.Fingerprint+".crt", ca.PEM)
	calls := f.haFixture(t, inet.ClusterView{Active: true, SelfID: "a", PeerID: "b", PeerSeen: true})
	job := func(out map[string]any) (req struct {
		ID, Action, By string
		Docker         bool
		Bundle         inet.Bundle
	}) {
		t.Helper()
		if len(*calls) == 0 || (*calls)[len(*calls)-1].path != "/v1/internet/job" {
			t.Fatalf("%v %v", out, *calls)
		}
		if err := json.Unmarshal([]byte((*calls)[len(*calls)-1].body), &req); err != nil || req.ID != out["id"] || !netIDRe.MatchString(req.ID) {
			t.Fatalf("%v %+v %v", err, req, out)
		}
		return req
	}
	code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca2.PEM, "fingerprints": []string{ca2.Fingerprint}, "docker": true, "by": "Ada"})
	if r := job(out); code != 202 || r.Action != "add" || r.By != "Ada" || !r.Docker || len(r.Bundle.Certs) != 2 || r.Bundle.Proxy != nil {
		t.Errorf("%d %+v", code, r)
	}
	// Proxy: Beide Server haben geprüft, das Kennwort geht nur an pdh-ha
	code, out = f.do(t, "POST", "/v1/internet/proxy/check", proxyBody("proxy.example:3128", "ada", proxySecret, "*.haus.example"))
	d, _ := out["draft"].(map[string]any)
	if peer, _ := d["peer"].(map[string]any); code != 200 || peer["id"] != "b" || strings.Contains(marshal(out), "Geh%eim") {
		t.Fatalf("%d %v", code, out)
	}
	if c := (*calls)[len(*calls)-1]; c.path != "/v1/internet/probe" || !strings.Contains(c.body, `Geh%eim`) {
		t.Errorf("Prüfung am anderen Server: %+v", c)
	}
	n := len(*calls)
	draft := draftID(out)
	code, out = f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draft})
	if r := job(out); code != 202 || r.Bundle.Proxy == nil || r.Bundle.Proxy.ID != r.ID || r.Bundle.Pass != proxySecret || len(r.Bundle.Certs) != 1 || len(*calls) != n+1 {
		t.Errorf("%d %+v", code, r)
	}
	if code, out = f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_off"}); code != 400 {
		t.Errorf("Proxy entfernen ohne Proxy: %d %v", code, out)
	}
	if len(f.calls) > 0 || strings.Contains(logs.String(), "Geh%eim") {
		t.Errorf("hier etwas gestartet oder Kennwort im Protokoll: %v\n%s", f.calls, &logs)
	}
	// Ablehnung und Ausfall von pdh-ha
	fn := f.a.inetHAFn
	f.a.inetHAFn = func(ctx context.Context, m, p string, in, out any) (int, error) {
		if m == http.MethodGet {
			return fn(ctx, m, p, in, out)
		}
		return 409, json.Unmarshal([]byte(`{"error":"Der andere Server ist nicht erreichbar."}`), out)
	}
	if code, out = f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draft}); code != 409 || out["error"] != "Der andere Server ist nicht erreichbar." {
		t.Errorf("%d %v", code, out)
	}
	f.haDown()
	if code, out = f.do(t, "POST", "/v1/internet/sync", map[string]any{}); code != 409 || out["error"] != inetHAGoneMsg {
		t.Errorf("%d %v", code, out)
	}
	if _, out = f.do(t, "GET", "/v1/internet/status", nil); out["ha_err"] != inetHAGoneMsg || out["cluster"] != true {
		t.Errorf("%v", out)
	}
}

func marshal(v any) string { b, _ := json.Marshal(v); return string(b) }

// Ein eingerichteter Ausfallschutz mit nur einem Server arbeitet wie ein Einzelserver.
func TestInetClusterSingleMode(t *testing.T) {
	ca := inetTestCA(t, "Firewall")
	f := newInetFixture(t)
	calls := f.haFixture(t, inet.ClusterView{})
	code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}})
	job, _ := os.ReadFile(filepath.Join(f.root, "run/pdh-internet/auftrag"))
	if code != 202 || len(*calls) != 0 || len(f.calls) != 1 || !strings.Contains(string(job), "verbund=1\n") {
		t.Errorf("%d %v %v\n%s", code, out, *calls, job)
	}
	if _, out = f.do(t, "GET", "/v1/internet/status", nil); out["cluster"] == true {
		t.Errorf("%v", out)
	}
}

// Ein nicht lesbarer Verbund ist kein Einzelserver: Es wird nichts geändert.
func TestInetClusterUnreadable(t *testing.T) {
	ca := inetTestCA(t, "Firewall")
	for name, view := range map[string]string{"Fehler": `{"self_id":"a","err":"x"}`, "nicht eingerichtet": `{}`} {
		f := newInetFixture(t)
		f.put(t, "etc/pdh/ha/node.json", "{}")
		f.a.inetHAFn = func(_ context.Context, _, _ string, _, out any) (int, error) { return 200, json.Unmarshal([]byte(view), out) }
		code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}})
		if code != 409 || out["error"] != inetHABadMsg || len(f.calls) > 0 {
			t.Errorf("%s: %d %v %v", name, code, out, f.calls)
		}
		if _, out = f.do(t, "GET", "/v1/internet/status", nil); out["ha_err"] != inetHABadMsg {
			t.Errorf("%s: %v", name, out)
		}
	}
}

// Unmittelbar vor dem Start zählt noch einmal, ob Absender und Amtszeit gelten: Zwischen Annahme und Ausführung kann die
// Rolle gewechselt haben.
func TestInetNodeAsksBeforeStart(t *testing.T) {
	ca := inetTestCA(t, "Firewall")
	f := newInetFixture(t)
	f.haFixture(t, inet.ClusterView{PeerID: "b"})
	asked, ok := "", false
	f.a.inetHAFn = func(_ context.Context, _, path string, in, _ any) (int, error) {
		asked = path + marshal(in)
		return map[bool]int{true: 200, false: 409}[ok], nil
	}
	apply := inet.NodeApply{From: "b", Term: 3, Role: inet.RolePassive, ID: inetTestID, Action: "add", Frist: 1800, Bundle: inet.Bundle{Certs: []string{ca.PEM}}}
	peer := map[string]any{"id": inetTestID, "from": "b", "term": 3}
	f.put(t, "var/lib/pdh-internet/state", "id="+inetTestID+"\nphase=wait\n")
	for path, body := range map[string]any{"confirm": peer, "revert": peer} {
		if code, out := f.do(t, "POST", "/v1/internet/node/"+path, body); code != 409 || out["error"] != inetRoleMsg || asked != `/v1/internet/may{"from":"b","term":3}` {
			t.Errorf("%s: %d %v %s", path, code, out, asked)
		}
	}
	f.put(t, "var/lib/pdh-internet/state", "")
	if code, out := f.do(t, "POST", "/v1/internet/node/apply", apply); code != 409 || out["error"] != inetRoleMsg || len(f.calls) > 0 {
		t.Errorf("%d %v %v", code, out, f.calls)
	}
	if _, err := os.Stat(filepath.Join(f.root, "run/pdh-internet/neu")); err == nil {
		t.Error("Angaben bleiben liegen")
	}
	if ok = true; true {
		if code, out := f.do(t, "POST", "/v1/internet/node/apply", apply); code != 202 || len(f.calls) != 1 {
			t.Errorf("%d %v %v", code, out, f.calls)
		}
	}
}

// Zurücknehmen: Wartet die Änderung hier, macht es dieser Server; vorher bricht pdh-ha den Auftrag ab.
func TestInetClusterRevert(t *testing.T) {
	f := newInetFixture(t)
	calls := f.haFixture(t, inet.ClusterView{PeerID: "b"})
	if code, out := f.do(t, "POST", "/v1/internet/revert", map[string]any{"id": inetTestID}); code != 202 || len(*calls) != 1 || (*calls)[0].path != "/v1/internet/cancel" {
		t.Errorf("%d %v %v", code, out, *calls)
	}
	f.put(t, "var/lib/pdh-internet/state", "id="+inetTestID+"\nphase=wait\n")
	if code, _ := f.do(t, "POST", "/v1/internet/revert", map[string]any{"id": inetTestID}); code != 202 || len(*calls) != 1 || len(f.calls) != 1 {
		t.Errorf("%d %v %v", code, *calls, f.calls)
	}
	// pdh-ha selbst landet nie in einer Schleife
	f.put(t, "var/lib/pdh-internet/state", "id="+inetTestID+"\nphase=restored\n")
	if code, _ := f.do(t, "POST", "/v1/internet/node/revert", map[string]any{"id": inetTestID}); code != 409 || len(*calls) != 1 {
		t.Errorf("%d %v", code, *calls)
	}
}

func TestInetNodeApply(t *testing.T) {
	ca, ca2 := inetTestCA(t, "Firewall"), inetTestCA(t, "Neu")
	req := func(b inet.Bundle) inet.NodeApply {
		return inet.NodeApply{From: "b", Term: 3, Role: inet.RolePassive, ID: inetTestID, Action: "proxy_set", By: "Ada", Frist: 1800, Bundle: b}
	}
	p := &inet.Proxy{URL: "http://proxy.example:3128", User: "ada", Direct: []string{".haus.example"}, ID: inetTestID, Port: 9}
	full := inet.Bundle{Certs: []string{ca.PEM, ca2.PEM}, Proxy: p, Pass: proxySecret}

	f := newInetFixture(t)
	if code, out := f.do(t, "POST", "/v1/internet/node/apply", req(full)); code != 409 || !strings.Contains(out["error"].(string), "keinem Verbund") {
		t.Errorf("Einzelserver: %d %v", code, out)
	}
	f.haFixture(t, inet.ClusterView{PeerID: "b"})
	f.put(t, "etc/pdh/ha/cluster.json", `{"nodes":[{"id":"a","addrs":["203.0.113.5:7480"]},{"id":"zeuge","addrs":["198.51.100.9:7480"]}],"access":{"vip":"203.0.113.7/24"}}`)
	code, out := f.do(t, "POST", "/v1/internet/node/apply", req(full))
	files := f.proxyFiles(t)
	job, _ := os.ReadFile(filepath.Join(f.root, "run/pdh-internet/auftrag"))
	if code != 202 || files["conf"] == "" || files["login"] != proxySecret || !strings.Contains(string(job), "id="+inetTestID+"\n") || !strings.Contains(string(job), "frist=1800\n") || !strings.Contains(string(job), "verbund=1\n") || !strings.Contains(string(job), "rolle=passiv\n") {
		t.Fatalf("%d %v\n%s\n%v", code, out, job, files)
	}
	if strings.Contains(files["conf"], "port=9") {
		t.Error("Port des anderen Servers übernommen")
	}
	// der Verbundverkehr geht nie über den Proxy
	all := marshal(files)
	for _, a := range []string{"203.0.113.5", "198.51.100.9", "203.0.113.7", "zeuge"} {
		if !strings.Contains(all, a) {
			t.Errorf("Ausnahme %s fehlt", a)
		}
	}
	if l, _ := filepath.Glob(filepath.Join(f.root, "run/pdh-internet/neu/*.crt")); len(l) != 2 {
		t.Errorf("%v", l)
	}

	for name, c := range map[string]struct {
		mod  func(*inet.NodeApply)
		code int
	}{
		"Kennung":       {func(r *inet.NodeApply) { r.ID = "a\nb" }, 400},
		"Absender":      {func(r *inet.NodeApply) { r.From = "" }, 400},
		"Rolle":         {func(r *inet.NodeApply) { r.Role = "chef" }, 400},
		"Frist":         {func(r *inet.NodeApply) { r.Frist = 5 }, 400},
		"Aktion":        {func(r *inet.NodeApply) { r.Action = "rm" }, 400},
		"Zertifikat":    {func(r *inet.NodeApply) { r.Bundle.Certs = []string{"x"} }, 400},
		"zwei in einem": {func(r *inet.NodeApply) { r.Bundle.Certs = []string{ca.PEM + ca2.PEM} }, 400},
		"Adresse":       {func(r *inet.NodeApply) { q := *p; q.URL = "http://x/\nA=1"; r.Bundle.Proxy = &q }, 400},
		"Proxy-Kennung": {func(r *inet.NodeApply) { q := *p; q.ID = "a\nb"; r.Bundle.Proxy = &q }, 400},
		"Kennwort":      {func(r *inet.NodeApply) { r.Bundle.Pass = "a\nb" }, 400},
		"Ausnahme":      {func(r *inet.NodeApply) { q := *p; q.Direct = []string{"a b"}; r.Bundle.Proxy = &q }, 400},
	} {
		f := newInetFixture(t)
		f.haFixture(t, inet.ClusterView{PeerID: "b"})
		r := req(full)
		c.mod(&r)
		if code, out := f.do(t, "POST", "/v1/internet/node/apply", r); code != c.code || len(f.calls) > 0 {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	// derselbe Proxy: Dateien bleiben; „von Hand“ sperrt nur einen neuen
	f = newInetFixture(t)
	f.haFixture(t, inet.ClusterView{PeerID: "b"})
	files2, err := f.a.inetRender(*p, inetSecret{pass: proxySecret}, inet.Proxy{})
	if err != nil {
		t.Fatal(err)
	}
	for n, body := range files2 {
		f.put(t, "etc/pdh-internet/"+n, body)
	}
	b, err := inet.ReadBundle(f.root)
	if err != nil {
		t.Fatal(err)
	}
	b.Certs = []string{ca.PEM}
	if code, out := f.do(t, "POST", "/v1/internet/node/apply", req(b)); code != 202 || f.proxyFiles(t)["conf"] != files2["conf"] {
		t.Errorf("%d %v %v", code, out, f.proxyFiles(t))
	}
	f = newInetFixture(t)
	f.haFixture(t, inet.ClusterView{PeerID: "b"})
	f.put(t, "etc/pdh/proxy.env", "HTTPS_PROXY=http://alt.example:3128\n")
	if code, out := f.do(t, "POST", "/v1/internet/node/apply", req(full)); code != 400 || out["error"] != inetFoundMsg {
		t.Errorf("%d %v", code, out)
	}
}

// Der andere Server prüft seine eigenen Paketserver, auch wenn sie dort anders heißen.
func TestInetNodeProbe(t *testing.T) {
	f, probed := proxyFixture(t)
	f.put(t, "etc/apt/sources.list", "deb http://hier.example/ubuntu noble main\n")
	code, out := f.do(t, "POST", "/v1/internet/node/probe", inet.ProbeAsk{Keys: []string{"github", "apt:http:dort.example:80"}, Proxy: &inet.Proxy{URL: "http://proxy.example:3128", User: "ada"}, Pass: proxySecret})
	if code != 200 || out["ok"] != true || !slices.Equal(probed.Keys, []string{"github", "apt:http:hier.example:80"}) || probed.Proxy.Pass != proxySecret || strings.Contains(marshal(out), "Geh%") {
		t.Errorf("%d %v %+v", code, out, probed)
	}
	if code, _ = f.do(t, "POST", "/v1/internet/node/probe", inet.ProbeAsk{Keys: []string{"10.0.0.1"}}); code != 400 {
		t.Errorf("fremdes Ziel: %d", code)
	}
}

// Ein hängender Ausfallschutz hält die Prüfung an diesem Server nicht auf.
func TestInetPeerProbeGone(t *testing.T) {
	f, _ := proxyFixture(t)
	f.put(t, "etc/pdh/ha/node.json", "{}")
	f.haDown()
	start := time.Now()
	code, out := f.do(t, "POST", "/v1/internet/probe", map[string]any{"keys": []string{"github"}})
	if peer, _ := out["peer"].(map[string]any); code != 200 || peer["err"] != inetHAGoneMsg || time.Since(start) > 3*time.Second {
		t.Errorf("%d %v", code, out)
	}
}

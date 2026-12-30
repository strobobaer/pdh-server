package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/ha"
	"pdh/internal/inet"
)

const proxySecret = "Geh%eim\"$x"

// proxyFixture: jede Probe gelingt; probed hält fest, was der Prozess dafür bekam.
func proxyFixture(t *testing.T) (f *inetFixture, probed *inetProbeReq) {
	f, probed = newInetFixture(t), &inetProbeReq{}
	f.a.inetProbe = func(_ context.Context, r inetProbeReq) ([]inet.Result, error) {
		*probed = r
		return []inet.Result{{Key: "github", State: inet.StateOK}}, nil
	}
	return f, probed
}

func proxyBody(url, user, pass, direct string) map[string]any {
	return map[string]any{"url": url, "user": user, "password": pass, "direct": direct, "keys": []string{"github"}}
}

func draftID(out map[string]any) string {
	d, _ := out["draft"].(map[string]any)
	id, _ := d["id"].(string)
	return id
}

func (f *inetFixture) proxyFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	l, _ := filepath.Glob(filepath.Join(f.root, "run/pdh-internet/neu/proxy/*"))
	for _, p := range l {
		raw, _ := os.ReadFile(p)
		out[filepath.Base(p)] = string(raw)
	}
	return out
}

func TestInetProxyApply(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	f, probed := proxyFixture(t)
	code, out := f.do(t, "POST", "/v1/internet/proxy/check", proxyBody("proxy.example:3128", "ada", proxySecret, "*.haus.example, 203.0.113.0/24"))
	if code != 200 || out["ok"] != true || probed.Proxy == nil || probed.Proxy.Pass != proxySecret || probed.Proxy.URL != "http://proxy.example:3128" {
		t.Fatalf("%d %v %+v", code, out, probed.Proxy)
	}
	draft := draftID(out)
	_, before := f.do(t, "GET", "/v1/internet/status", nil)
	answers := fmt.Sprint(out, before)
	if draft == "" || draftID(before) != draft {
		t.Fatalf("Entwurf fehlt im Status: %v", before)
	}
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": "falsch"}); code != 400 || out["error"] != inetDraftMsg {
		t.Errorf("fremde Kennung: %d %v", code, out)
	}
	code, out = f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draft, "by": "Ada", "docker": true})
	if code != 202 || len(f.calls) != 1 {
		t.Fatalf("%d %v %v", code, out, f.calls)
	}
	files := f.proxyFiles(t)
	if files["login"] != proxySecret || !strings.Contains(files["conf"], "user=ada\n") || !strings.HasPrefix(files["unit"], inetMark+"\n") {
		t.Errorf("%v", files)
	}
	job, _ := os.ReadFile(filepath.Join(f.root, "run/pdh-internet/auftrag"))
	for n, s := range files {
		if n != "login" && strings.Contains(s, proxySecret) {
			t.Errorf("Kennwort in %s", n)
		}
	}
	// Status, sobald der Stand gilt
	for n, s := range files {
		f.put(t, inetProxyDir+"/"+n, s)
	}
	_, st := f.do(t, "GET", "/v1/internet/status", nil)
	view, _ := st["proxy"].(map[string]any)
	if view["url"] != "http://proxy.example:3128" || view["user"] != "ada" || view["relay"] != true || view["relay_up"] != false {
		t.Errorf("%v", view)
	}
	for where, s := range map[string]string{"Protokoll": logs.String(), "Auftrag": string(job), "Aufruf": fmt.Sprint(f.calls), "Antwort": answers + fmt.Sprint(out, st)} {
		if strings.Contains(s, "eim") && strings.Contains(s, "Geh%") {
			t.Errorf("Kennwort in %s: %s", where, s)
		}
	}
	if !strings.Contains(logs.String(), "proxy_set") || strings.Contains(logs.String(), "ada,") {
		t.Errorf("Protokoll: %s", logs.String())
	}
	if _, _, ok := f.a.inetDraft.take(draft, time.Now()); ok {
		t.Error("Der Entwurf samt Kennwort bleibt nach dem Anwenden im Speicher")
	}
}

func TestInetProxyDraftExpires(t *testing.T) {
	f, _ := proxyFixture(t)
	now := time.Unix(1_800_000_000, 0)
	f.a.clock = func() time.Time { return now }
	_, out := f.do(t, "POST", "/v1/internet/proxy/check", proxyBody("http://proxy.example:3128", "", "", ""))
	now = now.Add(inetDraftKeep + time.Second)
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draftID(out)}); code != 400 || len(f.calls) > 0 {
		t.Errorf("%d %v", code, out)
	}
}

// Das gespeicherte Kennwort geht nie an eine andere Adresse und nie für einen anderen Benutzer.
func TestInetProxyKeepsPasswordOnlyForSameProxy(t *testing.T) {
	stored := func(f *inetFixture) {
		for n, s := range (inet.ProxyRender{Proxy: inet.Proxy{URL: "http://proxy.example:3128", User: "ada", Port: 3131}, Pass: proxySecret, Mark: inetMark}).Files() {
			f.put(t, inetProxyDir+"/"+n, s)
		}
	}
	for name, c := range map[string]struct {
		body map[string]any
		code int
		want string
	}{
		"nur Ausnahmen geändert": {proxyBody("http://proxy.example:3128", "ada", "", ".haus.example"), 200, ""},
		"andere Adresse":         {proxyBody("http://boese.example:3128", "ada", "", ""), 400, "Bitte das Kennwort eintragen"},
		"anderer Port":           {proxyBody("http://proxy.example:3129", "ada", "", ""), 400, "Bitte das Kennwort eintragen"},
		"anderer Benutzer":       {proxyBody("http://proxy.example:3128", "bob", "", ""), 400, "Bitte das Kennwort eintragen"},
		"unverändert":            {proxyBody("http://proxy.example:3128", "ada", "", ""), 400, "schon eingetragen"},
		"eigener Vermittler":     {proxyBody("http://127.0.0.1:3131", "", "", ""), 400, "gehört dem PDH selbst"},
	} {
		f, probed := proxyFixture(t)
		stored(f)
		code, out := f.do(t, "POST", "/v1/internet/proxy/check", c.body)
		msg, _ := out["error"].(string)
		if code != c.code || !strings.Contains(msg, c.want) || (code == 200) != (probed.Proxy != nil) {
			t.Errorf("%s: %d %v", name, code, out)
		}
		if code == 200 && probed.Proxy.Pass != proxySecret {
			t.Errorf("%s: gespeichertes Kennwort fehlt", name)
		}
	}
}

func TestInetProxyRefused(t *testing.T) {
	for name, c := range map[string]struct {
		prep func(*inetFixture)
		want string
	}{
		"Verbund":     {func(f *inetFixture) { f.put(t, "etc/pdh/ha/node.json", "{}") }, "Verbund"},
		"Docker":      {func(f *inetFixture) { f.a.mode = "docker" }, "Docker"},
		"Einrichtung": {func(f *inetFixture) { f.put(t, "etc/pdh/proxy.env", "HTTPS_PROXY=\"http://u:p@alt.example:3128\"\n") }, "von Hand"},
		"apt": {func(f *inetFixture) {
			f.put(t, "etc/apt/apt.conf.d/80proxy", "Acquire::http::Proxy \"http://alt.example:3128\";\n")
		}, "von Hand"},
		"Dienst": {func(f *inetFixture) {
			f.put(t, "etc/systemd/system/pdh.service.d/x.conf", "[Service]\nEnvironment=\"HTTPS_PROXY=http://alt.example:3128\"\n")
		}, "von Hand"},
	} {
		f, probed := proxyFixture(t)
		c.prep(f)
		code, out := f.do(t, "POST", "/v1/internet/proxy/check", proxyBody("http://proxy.example:3128", "ada", "x", ""))
		if msg, _ := out["error"].(string); code != 409 || !strings.Contains(msg, c.want) || probed.Proxy != nil {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	// kam zwischen Prüfen und Anwenden dazu
	f, _ := proxyFixture(t)
	_, out := f.do(t, "POST", "/v1/internet/proxy/check", proxyBody("http://proxy.example:3128", "", "", ""))
	f.put(t, "etc/pdh/proxy.env", "HTTPS_PROXY=http://alt.example:3128\n")
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draftID(out)}); code != 400 || out["error"] != inetFoundMsg || len(f.calls) > 0 {
		t.Errorf("%d %v", code, out)
	}
}

func TestInetProxyFound(t *testing.T) {
	f, _ := proxyFixture(t)
	f.put(t, "etc/environment", "https_proxy=http://u:p@alt.example:3128\n")
	f.put(t, "etc/apt/apt.conf.d/96pdh-internet", inetMark+"\nAcquire::http::Proxy \"http://proxy.example:3128\";\n")
	l := f.a.inetFound()
	if len(l) != 1 || l[0].Where != "/etc/environment" || l[0].Addr != "alt.example:3128" || !l[0].Info || inetFoundBlocks(l) {
		t.Errorf("%+v", l)
	}
}

// Zertifikate ändern lässt den Proxy, Proxy ändern lässt die Zertifikate.
func TestInetProxyAndCertsKeepEachOther(t *testing.T) {
	ca, ca2 := inetTestCA(t, "Firewall"), inetTestCA(t, "Neu")
	both := func() *inetFixture {
		f, _ := proxyFixture(t)
		f.put(t, "etc/pdh/internet/certs/pdh-internet-"+ca.Fingerprint+".crt", ca.PEM)
		for n, s := range (inet.ProxyRender{Proxy: inet.Proxy{URL: "http://proxy.example:3128", User: "ada", Port: 3131}, Pass: proxySecret, Mark: inetMark}).Files() {
			f.put(t, inetProxyDir+"/"+n, s)
		}
		return f
	}
	f := both()
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca2.PEM, "fingerprints": []string{ca2.Fingerprint}}); code != 202 {
		t.Fatalf("%d %v", code, out)
	}
	if got := f.proxyFiles(t); len(got) != 6 || got["login"] != proxySecret {
		t.Errorf("%v", got)
	}
	f = both()
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_off"}); code != 202 {
		t.Fatalf("%d %v", code, out)
	}
	certs, _ := filepath.Glob(filepath.Join(f.root, "run/pdh-internet/neu/*.crt"))
	if got := f.proxyFiles(t); len(got) != 0 || len(certs) != 1 {
		t.Errorf("%v %v", got, certs)
	}
	f, _ = proxyFixture(t)
	if code, _ := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_off"}); code != 400 {
		t.Errorf("entfernen ohne Proxy: %d", code)
	}
}

// Über /probe lassen sich keine eigenen Proxy-Angaben einschleusen.
func TestInetProbeIgnoresProxy(t *testing.T) {
	f, probed := proxyFixture(t)
	f.do(t, "POST", "/v1/internet/probe", map[string]any{"keys": []string{"github"}, "proxy": map[string]any{"URL": "http://boese.example:1"}})
	if len(probed.Keys) != 1 || probed.Proxy != nil {
		t.Errorf("%+v", probed)
	}
}

func TestSvcProxy(t *testing.T) {
	for _, k := range inetProxyKeys {
		t.Setenv(k, "")
	}
	req := func(u string) *http.Request { r, _ := http.NewRequest("GET", u, nil); return r }
	if p, err := svcProxy(req("https://registry-1.docker.io/v2/")); p != nil || err != nil {
		t.Errorf("ohne Proxy: %v %v", p, err)
	}
	t.Setenv("HTTPS_PROXY", "http://10.1.2.3:3128")
	if p, err := svcProxy(req("https://8.8.8.8/v2/")); err != nil || p == nil || p.Host != "10.1.2.3:3128" {
		t.Errorf("öffentliches Ziel: %v %v", p, err)
	}
	for _, u := range []string{"https://192.168.1.1/v2/", "https://10.1.2.3:3128/"} {
		if p, err := svcProxy(req(u)); err == nil {
			t.Errorf("%s ginge über den Proxy: %v", u, p)
		}
	}
	if got := svcProxyAddr(); got != "10.1.2.3:3128" {
		t.Errorf("%q", got)
	}
}

// Der Proxy samt Kennwort liegt außerhalb von allem, was gesichert oder gespiegelt wird.
func TestInetProxyOutsideBackups(t *testing.T) {
	inside := func(what, dir string) {
		if dir == inetProxyDir || strings.HasPrefix(inetProxyDir+"/", strings.TrimSuffix(dir, "/")+"/") {
			t.Errorf("%s nimmt %s mit (%s)", what, inetProxyDir, dir)
		}
	}
	for _, s := range drFileSources("/opt/pdh", func(string) bool { return true }) {
		inside("Sicherung", s.Path)
	}
	for _, s := range ha.MirrorSources("/opt/pdh", ha.Settings{}) {
		inside("Spiegelung", s.Path)
	}
}

// Nach einem Update bekommt der Vermittler das neue Programm – nur wenn nichts anderes läuft.
func TestInetSync(t *testing.T) {
	proxy := func() *inetFixture {
		f, _ := proxyFixture(t)
		for n, s := range (inet.ProxyRender{Proxy: inet.Proxy{URL: "http://proxy.example:3128", User: "ada", Port: 3131}, Pass: proxySecret, Mark: inetMark}).Files() {
			f.put(t, inetProxyDir+"/"+n, s)
		}
		return f
	}
	f, _ := proxyFixture(t)
	if !f.a.inetSync(context.Background()) || len(f.calls) != 0 {
		t.Errorf("ohne Proxy: %v", f.calls)
	}
	f = proxy()
	if !f.a.inetSync(context.Background()) || len(f.calls) != 1 || !strings.Contains(fmt.Sprint(f.calls[0]), "abgleich.sh abgleich ") {
		t.Errorf("%v", f.calls)
	}
	if f.a.lockHolder() != "" {
		t.Error("Sperre bleibt")
	}
	f = proxy()
	release, _ := f.a.lockAcquire(lockPDH)
	if f.a.inetSync(context.Background()) || len(f.calls) != 0 {
		t.Errorf("neben einem Update: %v", f.calls)
	}
	release()
	f.put(t, "var/lib/pdh-internet/state", fmt.Sprintf("id=ab\nphase=wait\nstarted=%d\n", time.Now().Unix()))
	if f.a.inetSync(context.Background()) || len(f.calls) != 0 {
		t.Errorf("während einer offenen Änderung: %v", f.calls)
	}
}

// Kommt das Update wegen des Proxys nicht an seinen Zweig, steht das in der Meldung.
func TestUpdateTargetNamesProxy(t *testing.T) {
	for _, k := range inetProxyKeys {
		t.Setenv(k, "")
	}
	for state, want := range map[inet.State]string{
		inet.StateProxyDown: "Update-Zweig nicht erreichbar. Der Proxy proxy.example:3128 antwortet nicht.",
		inet.StateProxyAuth: "Update-Zweig nicht erreichbar. Der Proxy proxy.example:3128 nimmt die Anmeldung nicht an.",
		inet.StateDown:      "Update-Zweig nicht erreichbar. GitHub antwortet über den Proxy proxy.example:3128 nicht. Der Grund kann auch der Proxy selbst sein.",
		inet.StateOK:        "Update-Zweig nicht erreichbar",
	} {
		f, _ := proxyFixture(t)
		f.a.gitRun = jobFakeGit(true, "")
		f.a.inetProbe = func(context.Context, inetProbeReq) ([]inet.Result, error) {
			return []inet.Result{{Key: "github", State: state, Proxy: true}}, nil
		}
		f.put(t, inetProxyDir+"/conf", "url=http://proxy.example:3128\n")
		if _, _, err := f.a.updateTarget(context.Background()); err == nil || err.Error() != want {
			t.Errorf("%s: %v", state, err)
		}
	}
}

func TestInetRelaySaysWhatIsMissing(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	if err := inetRelay(); err == nil || !strings.Contains(err.Error(), "LXC") {
		t.Errorf("%v", err)
	}
}

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pdh/internal/inet"
)

const identProxy = "https://proxy.example:3129"

func inetTestIdent(t *testing.T, name string) inet.Ident {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := x509.MarshalPKCS8PrivateKey(k)
	id, err := inet.ParseIdent([][]byte{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})}, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// keyPart: ein Stück aus der Mitte des Schlüssels. Taucht es irgendwo auf, ist der Schlüssel dort.
func keyPart(id inet.Ident) string {
	_, k, _ := strings.Cut(id.Secret, "-----BEGIN PRIVATE KEY-----\n")
	return strings.Split(k, "\n")[1]
}

func identBody(url string, id string, none bool) map[string]any {
	b := proxyBody(url, "", "", "")
	b["ident"], b["no_ident"] = id, none
	return b
}

// confKey: der Ausweis, wie er in „conf“ steht.
func confKey(files map[string]string) string {
	_, s, _ := strings.Cut(files["conf"], "\nident=")
	return strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "|", "\n")
}

func (f *inetFixture) putProxy(t *testing.T, r inet.ProxyRender) {
	r.Mark = inetMark
	for n, s := range r.Files() {
		f.put(t, inetProxyDir+"/"+n, s)
	}
}

// Wächter: Der Schlüssel steht nur in „conf“ – nicht in Antwort, Status, Protokoll, Auftrag, Aufruf, Umgebung oder anderen Dateien.
func TestInetIdentStaysSecret(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	f, probed := proxyFixture(t)
	id := inetTestIdent(t, "pdh.firma.local")
	code, out := f.do(t, "POST", "/v1/internet/proxy/check", identBody(identProxy, id.Secret, false))
	if code != 200 || probed.Proxy == nil || probed.Proxy.Ident != id.Secret {
		t.Fatalf("%d %v", code, out)
	}
	_, before := f.do(t, "GET", "/v1/internet/status", nil)
	code, applied := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draftID(out), "by": "Ada"})
	if code != 202 {
		t.Fatalf("%d %v", code, applied)
	}
	files := f.proxyFiles(t)
	if confKey(files) != id.Secret || files["ident"] != "" || !strings.Contains(files["conf"], "cert="+id.Fingerprint+"\n") {
		t.Errorf("%v", files)
	}
	for n, s := range files {
		f.put(t, inetProxyDir+"/"+n, s)
	}
	_, st := f.do(t, "GET", "/v1/internet/status", nil)
	view, _ := st["proxy"].(map[string]any)
	if c, _ := view["cert"].(map[string]any); c["fingerprint"] != id.Fingerprint || c["name"] != "pdh.firma.local" || c["pem"] != "" {
		t.Errorf("Angaben für die Seite: %v", view)
	}
	job, _ := os.ReadFile(filepath.Join(f.root, "run/pdh-internet/auftrag"))
	where := map[string]string{"Protokoll": logs.String(), "Auftrag": string(job), "Aufruf": fmt.Sprint(f.calls), "Antwort": fmt.Sprint(out, before, applied, st), "Umgebung": strings.Join(os.Environ(), "\n")}
	for n, s := range files {
		if n != "conf" {
			where[n] = s
		}
	}
	for n, s := range where {
		if strings.Contains(s, keyPart(id)) || strings.Contains(s, "PRIVATE KEY") {
			t.Errorf("Schlüssel in %s", n)
		}
	}
	if !strings.Contains(logs.String(), id.Fingerprint) {
		t.Errorf("Protokoll nennt das Zertifikat nicht: %s", logs.String())
	}
	if _, _, ok := f.a.inetDraft.take(draftID(out), time.Now()); ok || f.a.inetDraft.sec != (inetSecret{}) {
		t.Error("Der Schlüssel bleibt nach dem Anwenden im Speicher")
	}
}

func TestInetIdentInput(t *testing.T) {
	id, neu := inetTestIdent(t, "pdh"), inetTestIdent(t, "neu")
	stored := inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, Ident: id.Secret}
	dir := func(b map[string]any) map[string]any { b["direct"] = ".haus.example"; return b }
	for name, c := range map[string]struct {
		body map[string]any
		want string // Ausweis der Probe oder Teil der Ablehnung
		code int
	}{
		"nur Ausnahmen geändert": {dir(identBody(identProxy, "", false)), id.Secret, 200},
		"neues Zertifikat":       {identBody(identProxy, neu.Secret, false), neu.Secret, 200},
		"dasselbe noch einmal":   {identBody(identProxy, id.Secret, false), "schon eingetragen", 400},
		"unverändert":            {identBody(identProxy, "", false), "schon eingetragen", 400},
		"entfernen":              {identBody(identProxy, "", true), "", 200},
		"andere Adresse":         {identBody("https://boese.example:3129", "", false), "gilt nur für die bisherige Adresse", 400},
		"http":                   {identBody("http://proxy.example:3128", neu.Secret, false), "https://", 400},
		"nur Zertifikat":         {identBody(identProxy, neu.PEM, false), "Schlüssel fehlt", 400},
	} {
		f, probed := proxyFixture(t)
		f.putProxy(t, stored)
		code, out := f.do(t, "POST", "/v1/internet/proxy/check", c.body)
		msg, _ := out["error"].(string)
		if code != c.code || code == 200 && probed.Proxy.Ident != c.want || code != 200 && !strings.Contains(msg, c.want) {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
}

// Zertifikate der Firewall ändern lässt das eigene Zertifikat unberührt; ein beschädigtes geht nicht still weiter.
func TestInetIdentKept(t *testing.T) {
	ca, id := inetTestCA(t, "Firewall"), inetTestIdent(t, "pdh")
	f, _ := proxyFixture(t)
	f.putProxy(t, inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, Ident: id.Secret})
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}}); code != 202 || confKey(f.proxyFiles(t)) != id.Secret {
		t.Errorf("%d %v", code, out)
	}
	f, _ = proxyFixture(t)
	f.putProxy(t, inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, Ident: id.PEM})
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}}); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "Datei noch einmal wählen") {
		t.Errorf("beschädigt: %d %v", code, out)
	}
}

func TestInetIdentCluster(t *testing.T) {
	id := inetTestIdent(t, "pdh")
	p := &inet.Proxy{URL: identProxy, ID: inetTestID, Cert: id.Fingerprint}
	apply := func(b inet.Bundle) (*inetFixture, int, map[string]any) {
		f := newInetFixture(t)
		f.haFixture(t, inet.ClusterView{PeerID: "b"})
		code, out := f.do(t, "POST", "/v1/internet/node/apply", inet.NodeApply{From: "b", Term: 3, Role: inet.RolePassive, ID: inetTestID, Action: "proxy_set", Frist: 1800, Bundle: b})
		return f, code, out
	}
	f, code, out := apply(inet.Bundle{Proxy: p, Ident: id.Secret})
	if files := f.proxyFiles(t); code != 202 || confKey(files) != id.Secret || !strings.Contains(files["conf"], "cert="+id.Fingerprint) {
		t.Errorf("%d %v %v", code, out, files)
	}
	if _, code, out := apply(inet.Bundle{Proxy: p}); code != 400 {
		t.Errorf("ohne Schlüssel: %d %v", code, out)
	}
	// Prüfung am anderen Server
	g, probed := proxyFixture(t)
	if code, out := g.do(t, "POST", "/v1/internet/node/probe", inet.ProbeAsk{Keys: []string{"github"}, Proxy: p, Ident: id.Secret}); code != 200 || probed.Proxy.Ident != id.Secret || strings.Contains(marshal(out), "PRIVATE") {
		t.Errorf("%d %v", code, out)
	}
	// von der Seite: der ganze Stand geht an pdh-ha, auch der Schlüssel
	h, _ := proxyFixture(t)
	calls := h.haFixture(t, inet.ClusterView{SelfID: "a", PeerID: "b"})
	_, out = h.do(t, "POST", "/v1/internet/proxy/check", identBody(identProxy, id.Secret, false))
	if code, out := h.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draftID(out)}); code != 202 || !strings.Contains((*calls)[len(*calls)-1].body, keyPart(id)) {
		t.Errorf("%d %v", code, out)
	}
}

// Ein beschädigtes Zertifikat lässt sich ersetzen und entfernen, auch mit derselben Datei; ebenso eine andere Kette zum selben Zertifikat.
func TestInetIdentRepair(t *testing.T) {
	id := inetTestIdent(t, "pdh")
	lost := "vor cert= abgeschnitten"
	broken := map[string]string{lost: id.Secret, "nur Zertifikat": id.PEM, "leer": "", "halb": id.Secret[:len(id.Secret)-50], "andere Kette": strings.Replace(id.Secret, id.PEM, id.PEM+id.PEM, 1)}
	for name, was := range broken {
		for _, cluster := range []bool{false, true} {
			start := func() (f *inetFixture, probed *inetProbeReq, calls *[]haCall) {
				f, probed = proxyFixture(t)
				f.putProxy(t, inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint, ID: inetTestID}, Ident: was})
				if name == lost {
					f.cutConf(t)
				}
				if cluster {
					calls = f.haFixture(t, inet.ClusterView{SelfID: "a", PeerID: "b"})
				}
				return f, probed, calls
			}
			f, probed, calls := start()
			code, out := f.do(t, "POST", "/v1/internet/proxy/check", identBody(identProxy, id.Secret, false))
			if code != 200 || probed.Proxy.Ident != id.Secret {
				t.Fatalf("%s: dieselbe Datei: %d %v", name, code, out)
			}
			if code, out = f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_set", "draft": draftID(out)}); code != 202 {
				t.Errorf("%s (Verbund %v): ersetzen: %d %v", name, cluster, code, out)
			}
			if cluster && !strings.Contains((*calls)[len(*calls)-1].body, keyPart(id)) {
				t.Errorf("%s: der neue Schlüssel geht nicht an pdh-ha", name)
			}
			f, _, _ = start()
			if code, out = f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "proxy_off"}); code != 202 {
				t.Errorf("%s (Verbund %v): entfernen: %d %v", name, cluster, code, out)
			}
		}
		// am anderen Server: gleiche Kennung, aber dort beschädigt – dann nicht „bleibt, wie es ist“
		g := newInetFixture(t)
		g.putProxy(t, inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint, ID: inetTestID}, Ident: was})
		if name == lost {
			g.cutConf(t)
		}
		_, files, err := g.a.inetNodeFiles(inet.NodeApply{Bundle: inet.Bundle{Proxy: &inet.Proxy{URL: identProxy, ID: inetTestID, Cert: id.Fingerprint}, Ident: id.Secret}})
		if err != nil || confKey(files) != id.Secret || !strings.Contains(files["conf"], "port=3131\n") {
			t.Errorf("%s: anderer Server: %v", name, err)
		}
	}
}

// cutConf schneidet „conf“ vor dem Zertifikat ab.
func (f *inetFixture) cutConf(t *testing.T) {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join(f.root, "etc/pdh-internet/conf"))
	head, _, ok := strings.Cut(string(raw), "cert=")
	if !ok {
		t.Fatal("kein Zertifikat in conf")
	}
	f.put(t, "/etc/pdh-internet/conf", head)
}

// Abgeschnittene Angaben gelten nie als „ohne Zertifikat“: nicht im Vermittler, nicht auf der Seite, nicht beim Ändern anderer Angaben.
func TestInetIdentLost(t *testing.T) {
	id := inetTestIdent(t, "pdh")
	f, _ := proxyFixture(t)
	f.putProxy(t, inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint, ID: inetTestID}, Ident: id.Secret})
	f.cutConf(t)
	if v := f.a.inetProxyStatus(context.Background()); v == nil || v.Cert == nil || !v.Cert.NotAfter.IsZero() {
		t.Errorf("Anzeige: %+v", v)
	}
	b := identBody(identProxy, "", false)
	b["direct"] = ".neu.example"
	if code, out := f.do(t, "POST", "/v1/internet/proxy/check", b); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "noch einmal wählen") {
		t.Errorf("nur Ausnahmen: %d %v", code, out)
	}
	ca := inetTestCA(t, "Firewall")
	if code, _ := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}}); code != 400 {
		t.Errorf("Stammzertifikat: %d", code)
	}
	dir := filepath.Join(f.root, "etc/pdh-internet")
	if _, code := inetCommand([]string{"internet-angaben", dir}); code == 0 {
		t.Error("Skript nähme es an")
	}
	// systemd gibt dem Vermittler nur conf und login
	cred := t.TempDir()
	raw, _ := os.ReadFile(filepath.Join(dir, "conf"))
	_ = os.WriteFile(filepath.Join(cred, "conf"), raw, 0o600)
	t.Setenv("CREDENTIALS_DIRECTORY", cred)
	was := inetArg0
	defer func() { inetArg0 = was }()
	inetArg0 = func() string { return inet.RelayExeIdent }
	if err := inetRelay(); err == nil || !strings.Contains(err.Error(), "eigene Zertifikat fehlt") {
		t.Errorf("Vermittler: %v", err)
	}
}

// Dieselbe Prüfung im Skript und beim Start des Vermittlers.
func TestInetIdentSameCheck(t *testing.T) {
	id, other := inetTestIdent(t, "pdh"), inetTestIdent(t, "anderer")
	_, key, _ := strings.Cut(other.Secret, "-----END CERTIFICATE-----\n")
	for name, c := range map[string]struct {
		p     inet.Proxy
		ident string
		ok    bool
	}{
		"vollständig":       {inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, id.Secret, true},
		"ohne Zertifikat":   {inet.Proxy{URL: identProxy, Port: 3131}, "", true},
		"fehlt":             {inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, "", false},
		"anderes":           {inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, other.Secret, false},
		"ohne Schlüssel":    {inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, id.PEM, false},
		"fremder Schlüssel": {inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, id.PEM + key, false},
		"ohne Port":         {inet.Proxy{URL: identProxy, Cert: id.Fingerprint}, id.Secret, false},
	} {
		dir := t.TempDir()
		for n, s := range (inet.ProxyRender{Proxy: c.p, Ident: c.ident, Mark: "#"}).Files() {
			_ = os.WriteFile(filepath.Join(dir, n), []byte(s), 0o600)
		}
		if _, code := inetCommand([]string{"internet-angaben", dir}); (code == 0) != c.ok {
			t.Errorf("%s: %d", name, code)
		}
		if !c.ok {
			t.Setenv("CREDENTIALS_DIRECTORY", dir)
			if err := inetRelay(); err == nil || strings.Contains(err.Error(), "PRIVATE") {
				t.Errorf("%s: Vermittler: %v", name, err)
			}
		}
	}
}

// Was ein abgebrochener Auftrag liegen ließ, räumt der nächste Start weg – nie während einer Änderung.
func TestInetTidy(t *testing.T) {
	for name, c := range map[string]struct {
		state string
		runs  bool
		left  bool
	}{"abgebrochen": {"", false, false}, "bestätigt": {"id=a\nphase=confirmed\n", false, false}, "offen": {"id=a\nphase=wait\n", false, true}, "läuft": {"", true, true}} {
		f := newInetFixture(t)
		f.active[inetApplyUnit] = c.runs
		f.put(t, "/var/lib/pdh-internet/state", c.state)
		for _, p := range []string{"/run/pdh-internet/neu/proxy/conf", "/run/pdh-internet/auftrag", "/var/lib/pdh-internet/alt.neu/proxy/conf"} {
			f.put(t, p, "K")
		}
		done := f.a.inetTidy(context.Background())
		l, _ := filepath.Glob(filepath.Join(f.root, "run/pdh-internet/*"))
		_, err := os.Stat(filepath.Join(f.root, "var/lib/pdh-internet/alt.neu"))
		if left := len(l) > 0 || err == nil; left != c.left || done == c.left {
			t.Errorf("%s: %v %v", name, l, done)
		}
	}
}

// Nach dem Bestätigen liegt kein alter Schlüssel mehr da.
func TestInetScriptForgetsKey(t *testing.T) {
	prep := `mkdir -p $VAR/alt/proxy $VAR/alt.neu/proxy
echo ident=K1 >$PROXY/conf; echo a >$VAR/alt/proxy/conf
zeig() { [[ -d $VAR/alt ]] && echo alt; [[ -d $VAR/alt/proxy ]] && echo proxy; [[ -d $VAR/alt.neu ]] && echo neu; echo .; }`
	for _, c := range []struct{ name, run, want string }{
		{"Schlüssel gewechselt", `echo ident=K0 >$VAR/alt/proxy/conf; cp $VAR/alt/proxy/conf $VAR/alt.neu/proxy; forget_login; zeig`, "."},
		{"erst jetzt ein Schlüssel", `forget_login; zeig`, "alt\nproxy\nneu\n."},
		{"entfernt", `cp $PROXY/conf $VAR/alt/proxy; echo a >$PROXY/conf; forget_login; zeig`, "neu\n."},
		{"unverändert", `cp $PROXY/conf $VAR/alt/proxy; forget_login; zeig`, "alt\nneu\n."},
		{"nur Kennwort gewechselt", `cp $PROXY/conf $VAR/alt/proxy; echo P1 >$PROXY/login; echo P0 >$VAR/alt/proxy/login; forget_login; zeig`, "neu\n."},
		{"wird mitkopiert", `copy_proxy $PROXY $R/ziel; cat $R/ziel/conf`, "ident=K1"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
	if !strings.Contains(string(inetScriptLF()), "\nPROXYFILES=\""+strings.Join(inet.ProxyFiles, " ")+"\"") {
		t.Error("PROXYFILES im Skript und inet.ProxyFiles stimmen nicht überein")
	}
}

// Das Skript lässt den Proxy vom Programm prüfen; ohne dessen Ja ändert es nichts.
func TestInetScriptChecksProxy(t *testing.T) {
	prep := `mkdir -p $JOB/neu/proxy; for n in conf env apt nc; do echo x >$JOB/neu/proxy/$n; done
printf '#!/bin/sh\n[ "$1" = internet-angaben ] && [ -f "$2/conf" ] && exit $RC\nexit 9\n' >$R/agent; chmod 755 $R/agent; J[agent]=$R/agent`
	for rc, want := range map[string]string{"0": "ok", "1": "nein"} {
		if got := inetShell(t, prep, "export RC="+rc+"; check_new && echo ok || echo nein"); got != want {
			t.Errorf("%s: %s", rc, got)
		}
	}
	if got := inetShell(t, prep, "J[agent]=$R/fehlt; check_new && echo ok || echo nein"); got != "nein" {
		t.Errorf("ohne Programm: %s", got)
	}
}

// Rücknahme, Bestätigen und Wecker lassen keinen Auftrag mit Schlüssel liegen.
func TestInetScriptDropsJob(t *testing.T) {
	prep := `mkdir -p $JOB/neu/proxy $VAR/alt.neu/proxy $VAR/alt; echo ident=K >$JOB/neu/proxy/conf; cp $JOB/neu/proxy/conf $VAR/alt.neu/proxy; echo id=ab >$JOB/auftrag
set_state() { :; }; sync_system() { :; }; wait_agent() { :; }; restart_services() { :; }; docker_run() { :; }; docker_later() { :; }; watch_on() { :; }; watch_off() { :; }; sync() { :; }
rest() { grep -rl K $JOB $VAR 2>/dev/null | wc -l; ls $JOB; }; c=wecker
printf 'id=ab\nphase=%s\nstarted=%s\ndeadline=%s\n' "$PH" "$(date +%s)" "$(($(date +%s) + 100))" >$VAR/state`
	for _, c := range []struct{ name, phase, run string }{
		{"Bestätigen", "wait", "(cmd_bestaetigen ab Ada) >/dev/null; rest"},
		{"von Hand zurück", "wait", "(cmd_zurueck) >/dev/null; rest"},
		{"Wecker nach einem Abbruch", "applying", "(cmd_wecker) >/dev/null; rest"},
	} {
		if got := inetShell(t, "PH="+c.phase+"\n"+prep, c.run); got != "0" {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// Mit eigenem Zertifikat läuft der Vermittler aus einer zweiten Programmkopie. Eine ältere Fassung ersetzt nur „vermittler“.
func TestInetScriptIdentProgram(t *testing.T) {
	prep := `put() { :; }; systemctl() { :; }
prog() { printf '#!/bin/sh\n%s\n' "$2" >"$1"; chmod 755 "$1"; }
relay_up() { local e; e=$(sed -n 's/^ExecStart=\([^ ]*\) .*/\1/p' $PROXY/unit); echo "Start $(tail -1 "$e")"; grep -q gut "$e"; }
unit() { echo "ExecStart=$LIB/$1 internet-vermittler" >$2/unit; touch $2/conf; }
prog $R/gut1 gut-1; prog $R/gut2 gut-2; prog $R/kaputt kaputt; unit ausweis $PROXY; J[agent]=$R/gut1
zeig() { for n in ausweis vermittler; do [[ ! -f $LIB/$n ]] || echo "$n $(tail -1 $LIB/$n)"; done; ls $LIB | grep -c '[.]'; }
sync_proxy >/dev/null`
	for _, c := range []struct{ name, run, want string }{
		{"eingetragen", `zeig`, "ausweis gut-1\nvermittler gut-1\n0"},
		{"ältere Fassung war da", `prog $LIB/vermittler alt; J=(); UNDO=1; sync_proxy && echo ok; zeig`, "Start gut-1\nok\nausweis gut-1\nvermittler alt\n0"},
		{"neues Programm", `(cmd_abgleich $R/gut2); zeig`, "Start gut-2\nVermittler abgeglichen.\nausweis gut-2\nvermittler gut-1\n0"},
		{"startet nicht", `(cmd_abgleich $R/kaputt) 2>&1; zeig`, "Start kaputt\nStart gut-1\nDer Vermittler startet mit dem neuen Programm nicht, der bisherige läuft weiter.\nausweis gut-1\nvermittler gut-1\n0"},
		{"ohne Zertifikat, noch offen", `mkdir -p $VAR/alt/proxy; unit ausweis $VAR/alt/proxy; unit vermittler $PROXY; sync_proxy; zeig`, "Start gut-1\nausweis gut-1\nvermittler gut-1\n0"},
		{"ohne Zertifikat, bestätigt", `mkdir -p $VAR/alt/proxy; unit ausweis $VAR/alt/proxy; echo ident=K >$VAR/alt/proxy/conf; unit vermittler $PROXY; forget_login; zeig`, "vermittler gut-1\n0"},
		{"Zertifikat bleibt", `mkdir -p $VAR/alt/proxy; unit ausweis $VAR/alt/proxy; forget_login; zeig`, "ausweis gut-1\nvermittler gut-1\n0"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
}

// Lief der Vermittler schon vorher nicht (beschädigtes Zertifikat), gelingt die Rücknahme trotzdem.
func TestInetScriptUndoBrokenRelay(t *testing.T) {
	prep := `put() { :; }; systemctl() { :; }; relay_start() { return 1; }; touch $PROXY/conf $PROXY/unit`
	for _, c := range []struct{ name, run, want string }{
		{"schon vorher", `UNDO=1 S[relay_down]=1; sync_proxy && echo "ok$WARN"`, "ok Die Verbindung zum Proxy läuft nicht, wie schon vor der Änderung."},
		{"vorher lief er", `UNDO=1 S[relay_down]=0; sync_proxy || echo nein`, "nein"},
		{"beim Anwenden", `UNDO=0 S[relay_down]=1; sync_proxy || echo nein`, "nein"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

func TestInetProbeRelayCommand(t *testing.T) {
	// ohne Netz: Ein unbrauchbarer Ausweis bricht ab, ohne seinen Inhalt zu nennen
	in := strings.NewReader(marshal(inetProbeReq{Keys: []string{"github"}, Proxy: &inetProbeProxy{URL: identProxy, Ident: "Geheimes"}}))
	err := inetProbeCommand(context.Background(), []string{"web"}, in, &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "Geheimes") {
		t.Errorf("%v", err)
	}
}

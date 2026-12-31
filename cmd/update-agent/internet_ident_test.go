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

func (f *inetFixture) putProxy(t *testing.T, r inet.ProxyRender) {
	r.Mark = inetMark
	for n, s := range r.Files() {
		f.put(t, inetProxyDir+"/"+n, s)
	}
}

// Wächter: Der Schlüssel steht nur in „ident“ – nicht in Antwort, Status, Protokoll, Auftrag, Aufruf, Umgebung oder anderen Dateien.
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
	if files["ident"] != id.Secret || !strings.Contains(files["conf"], "cert="+id.Fingerprint+"\n") {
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
		if n != "ident" {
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

// Zertifikate der Firewall ändern lässt das eigene Zertifikat unberührt; ein fehlendes „ident“ geht nicht still verloren.
func TestInetIdentKept(t *testing.T) {
	ca, id := inetTestCA(t, "Firewall"), inetTestIdent(t, "pdh")
	f, _ := proxyFixture(t)
	f.putProxy(t, inet.ProxyRender{Proxy: inet.Proxy{URL: identProxy, Port: 3131, Cert: id.Fingerprint}, Ident: id.Secret})
	if code, out := f.do(t, "POST", "/v1/internet/apply", map[string]any{"action": "add", "pem": ca.PEM, "fingerprints": []string{ca.Fingerprint}}); code != 202 || f.proxyFiles(t)["ident"] != id.Secret {
		t.Errorf("%d %v", code, out)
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
	if files := f.proxyFiles(t); code != 202 || files["ident"] != id.Secret || !strings.Contains(files["conf"], "cert="+id.Fingerprint) {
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

// Nach dem Bestätigen liegt kein alter Schlüssel mehr da.
func TestInetScriptForgetsKey(t *testing.T) {
	prep := `mkdir -p $VAR/alt/proxy $VAR/alt.neu/proxy
echo a >$PROXY/conf; echo K1 >$PROXY/ident; echo a >$VAR/alt/proxy/conf
zeig() { [[ -d $VAR/alt ]] && echo alt; [[ -d $VAR/alt/proxy ]] && echo proxy; [[ -d $VAR/alt.neu ]] && echo neu; echo .; }`
	for _, c := range []struct{ name, run, want string }{
		{"Schlüssel gewechselt", `echo K0 >$VAR/alt/proxy/ident; cp $VAR/alt/proxy/ident $VAR/alt.neu/proxy; forget_login; zeig`, "."},
		{"erst jetzt ein Schlüssel", `forget_login; zeig`, "alt\nproxy\nneu\n."},
		{"entfernt", `cp $PROXY/ident $VAR/alt/proxy; rm $PROXY/ident; forget_login; zeig`, "neu\n."},
		{"unverändert", `cp $PROXY/ident $VAR/alt/proxy; forget_login; zeig`, "alt\nneu\n."},
		{"nur Kennwort gewechselt", `cp $PROXY/ident $VAR/alt/proxy; echo P1 >$PROXY/login; echo P0 >$VAR/alt/proxy/login; forget_login; zeig`, "neu\n."},
		{"wird mitkopiert", `copy_proxy $PROXY $R/ziel; cat $R/ziel/ident`, "K1"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
	if !strings.Contains(string(inetScriptLF()), "\nPROXYFILES=\""+strings.Join(inet.ProxyFiles, " ")+"\"") {
		t.Error("PROXYFILES im Skript und inet.ProxyFiles stimmen nicht überein")
	}
}

// Das Skript nimmt ein eigenes Zertifikat nur vollständig an.
func TestInetScriptChecksIdent(t *testing.T) {
	id, other := inetTestIdent(t, "pdh"), inetTestIdent(t, "anderer")
	files := func(cert, ident string) string {
		s := "mkdir -p $JOB/neu/proxy; cd $JOB/neu/proxy; for n in env apt nc; do echo x >$n; done\nprintf 'url=" + identProxy + "\\n" + cert + "' >conf\n"
		if ident != "" {
			s += "cat >ident <<'ENDE'\n" + ident + "ENDE\n"
		}
		return s
	}
	for name, c := range map[string]struct{ prep, want string }{
		"vollständig":    {files("cert="+id.Fingerprint+"\\n", id.Secret), "ok"},
		"ohne":           {files("", ""), "ok"},
		"fehlt":          {files("cert="+id.Fingerprint+"\\n", ""), "nein"},
		"anderes":        {files("cert="+id.Fingerprint+"\\n", other.Secret), "nein"},
		"ohne Schlüssel": {files("cert="+id.Fingerprint+"\\n", id.PEM), "nein"},
		"nicht genannt":  {files("", id.Secret), "nein"},
	} {
		if got := inetShell(t, c.prep, "check_new && echo ok || echo nein"); got != c.want {
			t.Errorf("%s: %s", name, got)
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

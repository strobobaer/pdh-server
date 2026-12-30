package vaultdist

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/sigstore/sigstore-go/pkg/root"
)

const realDigest = "sha256:2a74f1a9c84a5c51a516e506628b0ceadc4b86d59612857a724f4a0f91aa9707"

func testTrust(t *testing.T) root.TrustedMaterial {
	t.Helper()
	tr, err := root.NewTrustedRootFromPath("testdata/trusted_root.json")
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// Der echte Nachweis von 1.38.0 (öffentlich) gilt – aber nur für diese Version und diesen Digest.
func TestVerifyRealAttestation(t *testing.T) {
	raw, err := os.ReadFile("testdata/nachweis-1.38.0.json")
	if err != nil {
		t.Fatal(err)
	}
	tr := testTrust(t)
	if err := VerifyAttestations(raw, "1.38.0", realDigest, tr); err != nil {
		t.Fatalf("echter Nachweis abgelehnt: %v", err)
	}
	bad := map[string][3]string{
		"andere Version":  {string(raw), "1.37.5", realDigest},
		"anderer Digest":  {string(raw), "1.38.0", "sha256:" + strings.Repeat("0", 64)},
		"kein Nachweis":   {`{"attestations":[]}`, "1.38.0", realDigest},
		"leerer Nachweis": {`{"attestations":[{"bundle":{}}]}`, "1.38.0", realDigest},
	}
	for name, c := range bad {
		if VerifyAttestations([]byte(c[0]), c[1], c[2], tr) == nil {
			t.Errorf("%s: angenommen", name)
		}
	}
	// Ein verändertes Zeichen in der Unterschrift
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	env := m["attestations"].([]any)[0].(map[string]any)["bundle"].(map[string]any)["dsseEnvelope"].(map[string]any)
	sig := env["signatures"].([]any)[0].(map[string]any)
	s := []byte(sig["sig"].(string))
	if s[20] == 'A' {
		s[20] = 'B'
	} else {
		s[20] = 'A'
	}
	sig["sig"] = string(s)
	b, _ := json.Marshal(m)
	if VerifyAttestations(b, "1.38.0", realDigest, tr) == nil {
		t.Error("veränderte Unterschrift angenommen")
	}
}

func TestVersions(t *testing.T) {
	for _, v := range []string{"1.38.0", "1.0.0", "1.100.12"} {
		if !ValidVersion(v) {
			t.Errorf("%s abgelehnt", v)
		}
	}
	for _, v := range []string{"", "2.0.0", "1.38", "1.38.0-alpine", "1.038.0", "1.38.0\n", "../1.38.0"} {
		if ValidVersion(v) {
			t.Errorf("%q angenommen", v)
		}
	}
	if Compare("1.38.0", "1.37.5") != 1 || Compare("1.9.0", "1.10.0") != -1 || Compare("1.1.1", "1.1.1") != 0 || Compare("", "1.0.0") != -1 {
		t.Error("Vergleich falsch")
	}
}

type entry struct {
	name string
	typ  byte
	body string
	link string
}

func layerOf(t *testing.T, es ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o777, Linkname: e.link}
		if e.typ == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(e.body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func unpackOne(t *testing.T, es ...entry) (string, error) {
	t.Helper()
	d := t.TempDir()
	f := filepath.Join(d, "l")
	if err := os.WriteFile(f, layerOf(t, es...), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(d, "o")
	_ = os.Mkdir(out, 0o755)
	return out, (&unpacker{dir: out}).layer(f)
}

func TestUnpackOnlyProgram(t *testing.T) {
	out, err := unpackOne(t,
		entry{name: "etc/passwd", typ: tar.TypeReg, body: "x"},
		entry{name: "bin/sh", typ: tar.TypeSymlink, link: "/bin/busybox"},
		entry{name: "vaultwarden", typ: tar.TypeReg, body: "\x7fELFx"},
		entry{name: "web-vault/", typ: tar.TypeDir},
		entry{name: "web-vault/app/index.html", typ: tar.TypeReg, body: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "etc")); err == nil {
		t.Error("fremde Datei entpackt")
	}
	for _, f := range []string{"vaultwarden", "web-vault/app/index.html"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Error(err)
		}
	}
}

func TestUnpackRefusesTricks(t *testing.T) {
	cases := map[string]entry{
		"Pfad nach oben":        {name: "web-vault/../../x", typ: tar.TypeReg, body: "x"},
		"Pfad nach oben, vorn":  {name: "../x", typ: tar.TypeReg, body: "x"},
		"Rückstrich":            {name: `web-vault\..\x`, typ: tar.TypeReg, body: "x"},
		"Link auf Ordner":       {name: "web-vault", typ: tar.TypeSymlink, link: "/etc"},
		"Link im Ordner":        {name: "web-vault/a", typ: tar.TypeSymlink, link: "/etc/shadow"},
		"harter Link":           {name: "vaultwarden", typ: tar.TypeLink, link: "bin/busybox"},
		"Löschmarke Programm":   {name: ".wh.vaultwarden", typ: tar.TypeReg},
		"Löschmarke Oberfläche": {name: "web-vault/.wh.x", typ: tar.TypeReg},
		"Programm als Ordner":   {name: "vaultwarden", typ: tar.TypeDir},
	}
	for n, e := range cases {
		if _, err := unpackOne(t, e); err == nil {
			t.Errorf("%s: angenommen", n)
		}
	}
	old := maxUnpacked
	maxUnpacked = 3
	defer func() { maxUnpacked = old }()
	if _, err := unpackOne(t, entry{name: "vaultwarden", typ: tar.TypeReg, body: "1234"}); err == nil {
		t.Error("zu groß: angenommen")
	}
}

// fakeHub stellt GitHub und Registry nach. mut verändert Antworten.
func fakeHub(t *testing.T, mut func(path string, body []byte) []byte) *Source {
	t.Helper()
	layer := layerOf(t, entry{name: "vaultwarden", typ: tar.TypeReg, body: "\x7fELFprogramm"},
		entry{name: "web-vault/index.html", typ: tar.TypeReg, body: "<html>"})
	man := fmt.Appendf(nil, `{"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":%q,"size":%d}]}`, digestOf(layer), len(layer))
	idx := fmt.Appendf(nil, `{"manifests":[{"digest":%q,"platform":{"os":"linux","architecture":"amd64"}},{"digest":%q,"platform":{"os":"unknown","architecture":"unknown"}}]}`, digestOf(man), digestOf(man))
	files := map[string][]byte{
		"/token": []byte(`{"token":"t"}`),
		"/v2/" + Repo + "/manifests/1.38.0-alpine":          idx,
		"/v2/" + Repo + "/manifests/" + digestOf(man):       man,
		"/v2/" + Repo + "/blobs/" + digestOf(layer):         layer,
		"/repos/" + Repo + "/attestations/" + digestOf(idx): []byte(`{"attestations":[{"bundle":{}}]}`),
		"/repos/" + Repo + "/releases/latest":               []byte(`{"tag_name":"1.38.0"}`),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if mut != nil {
			b = mut(r.URL.Path, b)
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return &Source{Client: srv.Client(), GitHub: srv.URL, Registry: srv.URL, Arch: "amd64"}
}

// Ohne gültigen Nachweis bleibt nichts liegen – auch wenn alle Prüfsummen stimmen.
func TestFetchStopsWithoutProof(t *testing.T) {
	s := fakeHub(t, nil)
	s.Trust = func(context.Context) (root.TrustedMaterial, error) { return testTrust(t), nil }
	dir := t.TempDir()
	if _, err := s.Fetch(context.Background(), "1.38.0", dir); err == nil || !strings.Contains(err.Error(), "Herkunftsnachweis") {
		t.Fatalf("Fehler = %v", err)
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("Reste: %v", es)
	}
	s.Trust = nil
	if _, err := s.Fetch(context.Background(), "1.38.0", dir); err == nil {
		t.Error("ohne Vertrauenswurzel angenommen")
	}
}

func TestLatest(t *testing.T) {
	if v, err := fakeHub(t, nil).Latest(context.Background()); err != nil || v != "1.38.0" {
		t.Fatalf("%q %v", v, err)
	}
	for _, body := range []string{`{"tag_name":"2.0.0"}`, `{"tag_name":"1.39.0","prerelease":true}`, `{}`} {
		s := fakeHub(t, func(string, []byte) []byte { return []byte(body) })
		if _, err := s.Latest(context.Background()); err == nil {
			t.Errorf("%s angenommen", body)
		}
	}
}

func TestBlobChecksum(t *testing.T) {
	s := fakeHub(t, func(p string, b []byte) []byte {
		if strings.Contains(p, "/blobs/") {
			b = append([]byte(nil), b...)
			b[len(b)/2] ^= 1
		}
		return b
	})
	layer := layerOf(t, entry{name: "vaultwarden", typ: tar.TypeReg, body: "\x7fELFprogramm"},
		entry{name: "web-vault/index.html", typ: tar.TypeReg, body: "<html>"})
	d := descriptor{Digest: digestOf(layer), Size: int64(len(layer))}
	err := s.blob(context.Background(), s.Registry+"/v2/"+Repo+"/blobs/"+d.Digest, nil, d, filepath.Join(t.TempDir(), "x"))
	if err == nil || !strings.Contains(err.Error(), "Prüfsumme") {
		t.Fatalf("Fehler = %v", err)
	}
}

func TestInstalledDetectsChange(t *testing.T) {
	root := t.TempDir()
	d := filepath.Join(root, "1.38.0")
	put := func(name, body string) {
		p := filepath.Join(d, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fresh := func() {
		_ = os.RemoveAll(d)
		put("vaultwarden", "a")
		put("web-vault/index.html", "x")
		put("web-vault/app/main.js", "y")
		sum, _ := fileSHA(filepath.Join(d, "vaultwarden"))
		tree, err := treeSHA(d)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(Origin{Version: "1.38.0", Digest: realDigest, Program: sum, Tree: tree})
		put(originFile, string(b))
	}
	fresh()
	if _, err := Installed(root, "1.38.0"); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(){
		"Programm":          func() { put("vaultwarden", "b") },
		"Weboberfläche":     func() { put("web-vault/app/main.js", "z") },
		"fehlende Datei":    func() { _ = os.Remove(filepath.Join(d, "web-vault", "index.html")) },
		"zusätzliche Datei": func() { put("web-vault/neu.js", "z") },
		"ohne Prüfwert": func() {
			sum, _ := fileSHA(filepath.Join(d, "vaultwarden"))
			b, _ := json.Marshal(Origin{Version: "1.38.0", Digest: realDigest, Program: sum})
			put(originFile, string(b))
		},
	} {
		fresh()
		f()
		if _, err := Installed(root, "1.38.0"); err == nil {
			t.Errorf("%s: Veränderung nicht bemerkt", name)
		}
	}
}

// Echter Abruf beim Hersteller, nur auf Wunsch: PDH_VAULT_ONLINE=1
func TestFetchOnline(t *testing.T) {
	if os.Getenv("PDH_VAULT_ONLINE") == "" {
		t.Skip("PDH_VAULT_ONLINE nicht gesetzt")
	}
	s := &Source{Client: http.DefaultClient, Arch: "amd64", Trust: SigstoreTrust(t.TempDir()), Log: t.Logf}
	v, err := s.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, ver := range []string{v, "1.37.5"} {
		o, err := s.Fetch(context.Background(), ver, t.TempDir())
		if err != nil {
			t.Fatal(ver, err)
		}
		t.Logf("%+v", o)
	}
}

// Auf Windows gibt es diese Rechte nicht; dort prüft der Test nur, dass der Ordner entsteht.
func TestOpenRootEnterable(t *testing.T) {
	d := filepath.Join(t.TempDir(), "tresor")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := openRoot(d); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(d)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o755 {
		t.Errorf("Rechte %o", st.Mode().Perm())
	}
}

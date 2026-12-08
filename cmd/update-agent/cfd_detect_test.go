package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCfdVersionNames(t *testing.T) {
	for v, ok := range map[string]bool{"2026.12.0": true, "2026.1.10": true, "2026.13.0": false, "2026.0.1": false,
		"1999.1.1": false, "2026.12.0-1": false, " 2026.12.0": false, "2026.12.1000": false} {
		if cfdValidVersion(v) != ok {
			t.Errorf("%q: %v", v, !ok)
		}
	}
	if got := cfdVersionIn("cloudflared version 2026.12.0 (built 2026-12-03-14:52 UTC)"); got != "2026.12.0" {
		t.Errorf("%q", got)
	}
	if cfdVersionIn("nichts") != "" {
		t.Error("keine Fundstelle")
	}
	if !cfdLessNumeric("2026.9.2", "2026.10.0") || cfdLessNumeric("2026.10.0", "2026.9.2") || cfdLessNumeric("2026.10.0", "2026.10.0") {
		t.Error("Vergleich nicht als Zahlen")
	}
}

func TestCfdParseStatus(t *testing.T) {
	for in, want := range map[string]cfdPkgStatus{
		"install ok installed":      {Installed: true},
		"hold ok installed":         {Installed: true, Held: true},
		"deinstall ok config-files": {},
		"install ok half-installed": {},
		"":                          {},
		"hold ok config-files":      {Held: true},
	} {
		if got := cfdParseStatus(in); got != want {
			t.Errorf("%q: %+v statt %+v", in, got, want)
		}
	}
}

func TestCfdPolicyRepo(t *testing.T) {
	repo := "cloudflared:\n  Installed: 2026.12.0\n  Candidate: 2026.12.0\n  Version table:\n *** 2026.12.0 500\n        500 https://pkg.cloudflare.com/cloudflared any/main amd64 Packages\n        100 /var/lib/dpkg/status\n"
	local := "cloudflared:\n  Installed: 2026.10.6\n  Candidate: 2026.10.6\n  Version table:\n *** 2026.10.6 100\n        100 /var/lib/dpkg/status\n"
	if !cfdPolicyRepo(repo) || cfdPolicyRepo(local) {
		t.Error("Paketquelle falsch erkannt")
	}
}

const cfdVerOut = "cloudflared version %s (built 2026-12-03-14:52 UTC)\n"

func cfdDetectAgent(t *testing.T, f *cfdFake) *updateAgent {
	t.Helper()
	a := &updateAgent{cfdCmd: f.run, cfdUsrBin: "/usr/bin/cloudflared", cfdBinDir: t.TempDir(), cfdGoArch: "amd64"}
	f.out["dpkg --print-architecture"] = "amd64\n"
	return a
}

func cfdVer(v string) string { return strings.Replace(cfdVerOut, "%s", v, 1) }

func TestCfdDetectArts(t *testing.T) {
	const dq = "dpkg-query -W -f=${Status}\t${Version} cloudflared"
	repoPol := "cloudflared:\n  Installed: 2026.12.0-1\n *** 2026.12.0-1 500\n        500 https://pkg.cloudflare.com/cloudflared any/main amd64 Packages\n"
	localPol := "cloudflared:\n  Installed: 2026.10.6\n *** 2026.10.6 100\n        100 /var/lib/dpkg/status\n"

	t.Run("paket", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.version = "2026.10.6"
		f.out["apt-cache policy cloudflared"] = localPol
		f.out["/usr/bin/cloudflared --version"] = cfdVer("2026.10.6")
		d := a.cfdDetect(t.Context())
		if d.Art != cfdArtPackage || d.Asset != "cloudflared-linux-amd64.deb" || d.Arch != "amd64" || d.Held || d.Version != "2026.10.6" || d.PkgVersion != "2026.10.6" || d.Err != "" {
			t.Errorf("%+v", d)
		}
	})
	t.Run("paket hold", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.status, f.version = "hold ok installed", "2026.10.6"
		f.out["apt-cache policy cloudflared"] = localPol
		f.out["/usr/bin/cloudflared --version"] = cfdVer("2026.10.6")
		if d := a.cfdDetect(t.Context()); d.Art != cfdArtPackage || !d.Held {
			t.Errorf("%+v", d)
		}
	})
	t.Run("paketquelle", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.version = "2026.12.0-1"
		f.out["apt-cache policy cloudflared"] = repoPol
		f.out["/usr/bin/cloudflared --version"] = cfdVer("2026.12.0")
		d := a.cfdDetect(t.Context())
		if d.Art != cfdArtRepo || d.PkgVersion != "2026.12.0-1" || d.Version != "2026.12.0" || d.Held {
			t.Errorf("%+v", d)
		}
	})
	t.Run("paketquelle hold", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.status, f.version = "hold ok installed", "2026.12.0-1"
		f.out["apt-cache policy cloudflared"] = repoPol
		f.out["/usr/bin/cloudflared --version"] = cfdVer("2026.12.0")
		if d := a.cfdDetect(t.Context()); d.Art != cfdArtRepo || !d.Held {
			t.Errorf("%+v", d)
		}
	})
	t.Run("config-files", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.status = "deinstall ok config-files"
		f.err["rpm -q cloudflared"] = errors.New("nicht installiert")
		if d := a.cfdDetect(t.Context()); d.Art != cfdArtMissing {
			t.Errorf("%+v", d)
		}
	})
	t.Run("ohne apt", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.version = "2026.10.6"
		f.err["apt-cache policy cloudflared"] = errors.New("nicht gefunden")
		f.out["/usr/bin/cloudflared --version"] = cfdVer("2026.10.6")
		if d := a.cfdDetect(t.Context()); d.Art != cfdArtNoApt {
			t.Errorf("%+v", d)
		}
	})
	t.Run("rpm", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.err[dq] = errors.New("kein dpkg")
		f.out["rpm -q cloudflared"] = "cloudflared-2026.10.6-1.x86_64\n"
		f.out["/usr/bin/cloudflared --version"] = cfdVer("2026.10.6")
		if d := a.cfdDetect(t.Context()); d.Art != cfdArtRPM || d.Version != "2026.10.6" {
			t.Errorf("%+v", d)
		}
	})
	t.Run("programm", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		a.cfdGoArch = "arm"
		f.err[dq] = errors.New("kein dpkg")
		f.err["rpm -q cloudflared"] = errors.New("kein rpm")
		bin := filepath.Join(a.cfdBinDir, "cloudflared")
		if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		f.out[bin+" --version"] = cfdVer("2026.9.1")
		d := a.cfdDetect(t.Context())
		if d.Art != cfdArtBinary || d.Asset != "cloudflared-linux-arm" || d.Binary != bin || d.Version != "2026.9.1" || d.Arch != "arm" {
			t.Errorf("%+v", d)
		}
	})
	t.Run("fehlt", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.err[dq] = errors.New("kein dpkg")
		f.err["rpm -q cloudflared"] = errors.New("kein rpm")
		if d := a.cfdDetect(t.Context()); d.Art != cfdArtMissing || d.Version != "" {
			t.Errorf("%+v", d)
		}
	})
	t.Run("Version nicht lesbar", func(t *testing.T) {
		f := newCfdFake()
		a := cfdDetectAgent(t, f)
		f.version = "2026.10.6"
		f.out["apt-cache policy cloudflared"] = localPol
		f.err["/usr/bin/cloudflared --version"] = errors.New("exit status 1")
		d := a.cfdDetect(t.Context())
		if d.Art != cfdArtPackage || d.Version != "" || d.Err != "Das Programm cloudflared startet nicht – Version nicht lesbar" {
			t.Errorf("%+v", d)
		}
	})
}

func TestCfdDebAndGoArch(t *testing.T) {
	for in, want := range map[string]string{"amd64": "amd64", "arm64": "arm64", "armhf": "armhf", "i386": "386"} {
		if got, ok := cfdDebAssetArch(in); !ok || got != want {
			t.Errorf("deb %s: %q %v", in, got, ok)
		}
	}
	if _, ok := cfdDebAssetArch("s390x"); ok {
		t.Error("s390x")
	}
	for in, want := range map[string]string{"amd64": "amd64", "arm64": "arm64", "arm": "arm", "386": "386"} {
		if got, ok := cfdGoAssetArch(in); !ok || got != want {
			t.Errorf("go %s: %q %v", in, got, ok)
		}
	}
	if _, ok := cfdGoAssetArch("riscv64"); ok {
		t.Error("riscv64")
	}
}

func TestCfdRedact(t *testing.T) {
	in := "Settings: map[token:eyJhIjoiYWJjZGVmZ2hpamtsbW5vcHFyc3R1dnd4eXoifQ no-autoupdate:true] --token abc.def TUNNEL_TOKEN=xyz"
	out := cfdRedact(in)
	for _, bad := range []string{"eyJ", "abc.def", "xyz"} {
		if strings.Contains(out, bad) {
			t.Errorf("nicht geschwärzt %q: %q", bad, out)
		}
	}
	if !strings.Contains(out, "no-autoupdate:true") {
		t.Error("zu viel geschwärzt")
	}
}

func TestCfdLessWithoutDpkg(t *testing.T) {
	f := newCfdFake()
	a := &updateAgent{cfdCmd: f.run}
	f.err["dpkg --compare-versions 2026.9.2 lt 2026.10.0"] = errors.New("kein dpkg")
	f.err["dpkg --compare-versions 2026.10.0 lt 2026.9.2"] = errors.New("kein dpkg")
	if !a.cfdLess(t.Context(), "2026.9.2", "2026.10.0") || a.cfdLess(t.Context(), "2026.10.0", "2026.9.2") {
		t.Error("Rückfall auf Zahlenvergleich")
	}
	f.out["dpkg --compare-versions 2026.1.0 lt 2026.2.0"] = ""
	if !a.cfdLess(t.Context(), "2026.1.0", "2026.2.0") {
		t.Error("dpkg ok = kleiner")
	}
}

func TestCfdRedactForms(t *testing.T) {
	for in, bad := range map[string]string{
		`{"token":"geheim123","a":1}`: "geheim123",
		`--token=geheim123 x`:         "geheim123",
		`--token geheim123 x`:         "geheim123",
		`TUNNEL_TOKEN=geheim123`:      "geheim123",
		`Token: geheim123`:            "geheim123",
		`map[token:geheim123 a:b]`:    "geheim123",
	} {
		if out := cfdRedact(in); strings.Contains(out, bad) || !strings.Contains(out, "***") {
			t.Errorf("%q -> %q", in, out)
		}
	}
	if got := cfdRedact("the token is valid, no-autoupdate:true"); got != "the token is valid, no-autoupdate:true" {
		t.Errorf("zu viel geschwärzt: %q", got)
	}
}

func TestCfdDetectKeepsFirstError(t *testing.T) {
	f := newCfdFake()
	a := cfdDetectAgent(t, f)
	f.version = "2026.10.6"
	f.out["apt-cache policy cloudflared"] = "cloudflared:\n *** 2026.10.6 100\n        100 /var/lib/dpkg/status\n"
	delete(f.out, "dpkg --print-architecture")
	f.err["dpkg --print-architecture"] = errors.New("kaputt")
	f.err["/usr/bin/cloudflared --version"] = errors.New("exit status 1")
	d := a.cfdDetect(t.Context())
	if d.Asset != "" || d.Err != "Die Prozessorart dieses Servers konnte nicht gelesen werden" {
		t.Errorf("%+v", d)
	}
}

// K1: JWT mit + / =, Wert in Anführungszeichen nach --token.
func TestCfdRedactQuotedAndBase64(t *testing.T) {
	for in, bad := range map[string]string{
		`x eyJhIjoiYWJjZGVm+Z2hpamts/bW5vcHFy=c3R1dnd4 y`: "Z2hpamts",
		`cloudflared --token "geheim 123abc" run`:         "123abc",
		`cloudflared --token 'geheim123' run`:             "geheim123",
		`--token="geheim123"`:                             "geheim123",
	} {
		if out := cfdRedact(in); strings.Contains(out, bad) || !strings.Contains(out, "***") {
			t.Errorf("%q -> %q", in, out)
		}
	}
}

func TestCfdCleanByRedacts(t *testing.T) {
	if got := cfdCleanBy("Anna --token geheim123"); strings.Contains(got, "geheim123") {
		t.Errorf("%q", got)
	}
	if got := cfdCleanBy("Anna"); got != "Anna" {
		t.Errorf("%q", got)
	}
}

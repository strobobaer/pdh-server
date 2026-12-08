package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnitArgvShapes(t *testing.T) {
	c := unitCall{Unit: "pdh-cfd-einspielen-1-1", OutFile: "/run/pdh-cfd/pdh-cfd-einspielen-1-1.out",
		Env: []string{"LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}, Argv: []string{"/bin/sh", "-c", "x", "pdh-cfd", "/f", "1", "0"}}
	got := strings.Join(unitArgv(c), " ")
	for _, want := range []string{"--wait", "--collect", "--unit=pdh-cfd-", "--setenv=LC_ALL=C", "--setenv=DEBIAN_FRONTEND=noninteractive",
		"-p StandardOutput=append:/run/pdh-cfd/", "-p StandardError=inherit"} {
		if !strings.Contains(got, want) {
			t.Errorf("fehlt %q in %s", want, got)
		}
	}
	if strings.Contains(got, "--pipe") || strings.Contains(got, " -P ") {
		t.Error("keine Pipe")
	}
	if !strings.HasSuffix(got, "/bin/sh -c x pdh-cfd /f 1 0") {
		t.Error("argv nicht unverändert am Ende")
	}
}

func TestCfdUnitArgv(t *testing.T) {
	a := &updateAgent{cfdOutDir: filepath.Join(t.TempDir(), "pdh-cfd")}
	var args []string
	var cmd *exec.Cmd
	a.osCmd = func(name string, ar ...string) *exec.Cmd {
		if name != "systemd-run" {
			t.Errorf("Programm %q", name)
		}
		args = ar
		cmd = exec.Command(os.Args[0], "-test.run=NONE")
		return cmd
	}
	unit := a.cfdNewUnit("einspielen")
	if !strings.HasPrefix(unit, "pdh-cfd-einspielen-") {
		t.Fatalf("Name %q", unit)
	}
	if u2 := a.cfdNewUnit("einspielen"); u2 == unit {
		t.Fatal("Namen müssen eindeutig sein")
	}
	_, _ = a.cfdExecUnit(context.Background(), unit, []string{"/usr/bin/apt-mark", "hold", "cloudflared"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"--setenv=LC_ALL=C", "--setenv=DEBIAN_FRONTEND=noninteractive", "--unit=" + unit, "--wait", "--collect"} {
		if !strings.Contains(joined, want) {
			t.Errorf("fehlt %q in %s", want, joined)
		}
	}
	out := osOutFileArg(t, args)
	if filepath.Dir(out) != a.cfdOutDir || filepath.Base(out) != unit+".out" {
		t.Errorf("Ausgabedatei %s", out)
	}
	if strings.Contains(joined, "--pipe") || cmd.Stdout != nil || cmd.Stderr != nil {
		t.Error("keine Pipe am Agenten")
	}
	if !strings.HasSuffix(joined, "/usr/bin/apt-mark hold cloudflared") {
		t.Errorf("argv am Ende: %s", joined)
	}
	if fi, err := os.Stat(a.cfdOutDir); err != nil || (os.PathSeparator == '/' && fi.Mode().Perm()&0o077 != 0) {
		t.Errorf("Ordner: %v %v", fi, err)
	}
}

func TestCfdUnitCallValues(t *testing.T) {
	a := &updateAgent{cfdOutDir: "/x/y"}
	c := a.cfdUnitCall("pdh-cfd-a-1-1", []string{"a"})
	if c.Label != "cloudflared" || c.Timeout != cfdInstallTimeout || c.Unit != "pdh-cfd-a-1-1" ||
		filepath.ToSlash(c.OutFile) != "/x/y/pdh-cfd-a-1-1.out" || strings.Join(c.Env, ",") != "LC_ALL=C,DEBIAN_FRONTEND=noninteractive" {
		t.Errorf("%+v", c)
	}
}

func TestCfdExecUnitSeam(t *testing.T) {
	a := &updateAgent{}
	var got unitCall
	a.cfdUnit = func(_ context.Context, c unitCall) ([]byte, error) { got = c; return []byte("ok"), nil }
	out, err := a.cfdExecUnit(context.Background(), "pdh-cfd-x-1-1", []string{"z"})
	if err != nil || string(out) != "ok" || got.Unit != "pdh-cfd-x-1-1" || got.Argv[0] != "z" {
		t.Errorf("%v %q %+v", err, out, got)
	}
}

func TestOSExecUnitStillWithoutEnv(t *testing.T) {
	a, _ := osTestAgent(t)
	a.osRun = nil
	var args []string
	a.osCmd = func(_ string, ar ...string) *exec.Cmd {
		args = ar
		return exec.Command(os.Args[0], "-test.run=NONE")
	}
	_, _ = a.osExec(context.Background(), "check")
	for _, x := range args {
		if strings.HasPrefix(x, "--setenv") {
			t.Fatalf("keine Umgebung beim Betriebssystem: %v", args)
		}
	}
	if args[len(args)-2] != osScriptPath || args[len(args)-1] != "check" {
		t.Fatalf("Ende: %v", args)
	}
}

func TestCleanOutDirPrefix(t *testing.T) {
	a := &updateAgent{}
	dir := t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	for _, n := range []string{"pdh-os-a.out", "pdh-cfd-b.out"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	a.cleanOutDir(dir, "pdh-cfd-")
	if _, err := os.Stat(filepath.Join(dir, "pdh-cfd-b.out")); err == nil {
		t.Error("pdh-cfd-b.out sollte weg sein")
	}
	if _, err := os.Stat(filepath.Join(dir, "pdh-os-a.out")); err != nil {
		t.Error("pdh-os-a.out muss bleiben")
	}
}

func TestWaitUnitReleasesAndRemoves(t *testing.T) {
	a := &updateAgent{sleep: func(time.Duration) {}}
	n := 0
	a.osUnitActive = func(context.Context, string) bool { n++; return n < 3 }
	f := filepath.Join(t.TempDir(), "u.out")
	_ = os.WriteFile(f, []byte("x"), 0o600)
	done := make(chan struct{})
	a.waitUnit("u", f, func() { close(done) })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Sperre nicht freigegeben")
	}
	if n != 3 {
		t.Errorf("Abfragen %d", n)
	}
}

func TestUnitPrefixNeverBroad(t *testing.T) {
	for _, u := range []string{"", "pdh", "pdh-os", "x"} {
		if p := unitPrefix(u); p != "" {
			t.Errorf("%q: %q", u, p)
		}
	}
	if unitPrefix("pdh-cfd-a-1-1") != "pdh-cfd-" {
		t.Error("Präfix")
	}
	a := &updateAgent{}
	dir := t.TempDir()
	p := filepath.Join(dir, "pdh-os-a.out")
	_ = os.WriteFile(p, []byte("x"), 0o600)
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(p, old, old)
	a.cleanOutDir(dir, "")
	if _, err := os.Stat(p); err != nil {
		t.Error("leerer Präfix darf nichts löschen")
	}
}

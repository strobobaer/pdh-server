package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testLock() startLock {
	return startLock{Old: startPair{sumOf("alt"), "101"}, New: startPair{sumOf("neu"), "100"}}
}

func lockBytes(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(startLockFile())
	if err != nil {
		return ""
	}
	return string(b)
}

// Freigabe nur bei einem der zwei Paare; sonst bleibt die Datei Byte für Byte.
func TestStartLockRelease(t *testing.T) {
	for _, prog := range []string{"alt", "neu", "anderes", ""} {
		for _, db := range []string{"101", "100", "999", "", "weg"} {
			a, rec, _, _ := jobTestAgent(t)
			if err := startLockSet(testLock()); err != nil {
				t.Fatal(err)
			}
			before := lockBytes(t)
			rec.stage.program(prog)
			if prog == "" {
				_ = os.Remove(rec.stage.bin)
			}
			rec.dbs = map[string]string{"pdh": db, "pdh_rueckweg": "101", "pdh_fehlgeschlagen_1": "100"}
			rec.down = db == "weg"
			want := map[string]string{"alt/101": pairOld, "neu/100": pairNew}[prog+"/"+db]
			released, state, err := a.startLockRelease(context.Background())
			if released != (want != "") || state != want || (err != nil) != (prog == "" || db == "weg") {
				t.Errorf("%s/%s: %v %q %v", prog, db, released, state, err)
			}
			if after := lockBytes(t); want == "" && after != before || want != "" && after != "" {
				t.Errorf("%s/%s: Datei danach %q", prog, db, after)
			}
		}
	}
}

func TestStartLockFile(t *testing.T) {
	a, rec, _, _ := jobTestAgent(t)
	if released, state, err := a.startLockRelease(context.Background()); !released || state != "" || err != nil {
		t.Fatalf("ohne Sperre: %v %q %v", released, state, err)
	}
	good := testLock()
	for name, l := range map[string]startLock{
		"leer": {}, "ohne Datenbank": {Old: startPair{sumOf("alt"), ""}, New: good.New}, "gleiche Paare": {Old: good.New, New: good.New},
		"gleiches Programm": {Old: startPair{sumOf("neu"), "101"}, New: good.New}, "gleiche Datenbank": {Old: startPair{sumOf("alt"), "100"}, New: good.New},
	} {
		if startLockSet(l) == nil || lockBytes(t) != "" {
			t.Errorf("%s: angenommen", name)
		}
	}
	if err := startLockSet(good); err != nil {
		t.Fatal(err)
	}
	if l, present, err := startLockGet(); err != nil || !present || l.Old != good.Old || l.New != good.New || !strings.Contains(l.Hinweis, "sudo rm ") || strings.Contains(lockBytes(t), "\\u00") {
		t.Fatalf("%+v %v %v", l, present, err)
	}
	// neue Kennung der zweiten Datenbank: in einem Zug ersetzt
	next := good
	next.Old.DB = "202"
	if err := startLockSet(next); err != nil {
		t.Fatal(err)
	}
	if l, _, err := startLockGet(); err != nil || l.Old.DB != "202" {
		t.Errorf("nicht ersetzt: %+v %v", l, err)
	}
	if err := os.WriteFile(startLockFile(), []byte(`{"wartung": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if startLockSet(good) == nil || lockBytes(t) != `{"wartung": true}` {
		t.Error("Sperre einer Wiederherstellung überschrieben")
	}
	// unlesbar: bleibt, auch wenn alles passen könnte
	for _, c := range []string{"", "kaputt", "{}", `{"old":{"program":"x","db":"1"}}`} {
		if err := os.WriteFile(startLockFile(), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
		rec.dbs = map[string]string{"pdh": "101"}
		released, _, err := a.startLockRelease(context.Background())
		if _, serr := os.Stat(startLockFile()); released || err == nil || serr != nil {
			t.Errorf("unlesbar %q: %v %v %v", c, released, err, serr)
		}
	}
}

func TestStartLockArmed(t *testing.T) {
	for name, tc := range map[string]struct {
		armed, works, addFails bool
		want                   string
		ok                     bool
	}{
		"vorhanden":               {armed: true, want: "armed", ok: true},
		"nachgezogen":             {works: true, want: "armed | arm | armed", ok: true},
		"spätere Datei hebt auf":  {want: "armed | arm | armed"},
		"Ordner nicht schreibbar": {addFails: true, want: "armed | arm"},
	} {
		a, rec, _, _ := jobTestAgent(t)
		rec.fail["armed"], rec.fail["arm"] = !tc.armed, tc.addFails
		rec.on["arm"] = func() { rec.mu.Lock(); rec.fail["armed"] = !tc.works; rec.mu.Unlock() }
		err := a.startLockArmed(context.Background())
		if (err == nil) != tc.ok || rec.all() != tc.want {
			t.Errorf("%s: %v %s", name, err, rec.all())
		}
		if got := rec.env["armed"]["PDH_UPD_LOCK"]; got != filepath.ToSlash(startLockFile()) {
			t.Errorf("%s: Pfad %q", name, got)
		}
		if tc.want != "armed" && rec.env["arm"]["PDH_UPD_UNIT_DIR"] != "/etc/systemd/system" {
			t.Errorf("%s: Ordner der Zusatzdatei %q", name, rec.env["arm"]["PDH_UPD_UNIT_DIR"])
		}
	}
}

// Die echten Skripte mit nachgestelltem systemctl und busctl (Ausgabe wörtlich von systemd 255 und 259).
func TestStartUnitScripts(t *testing.T) {
	bash := newFinishEnv(t).bash
	const lock = "/var/lib/pdh-dr/pdh-startsperre.json"
	for name, tc := range map[string]struct {
		asserts, reload string
		ok              bool
	}{
		"wirksam":         {`a(sbbsi) 1 "AssertPathExists" false true "` + lock + `" 0`, "no", true},
		"eine von zweien": {`a(sbbsi) 2 "AssertPathExists" false false "/etc" 1 "AssertPathExists" false true "` + lock + `" 1`, "no", true},
		"keine":           {`a(sbbsi) 0`, "no", false},
		"nur wahlweise":   {`a(sbbsi) 1 "AssertPathExists" true true "` + lock + `" 0`, "no", false},
		"nicht verneint":  {`a(sbbsi) 1 "AssertPathExists" false false "` + lock + `" 0`, "no", false},
		"anderer Pfad":    {`a(sbbsi) 1 "AssertPathExists" false true "` + lock + `.alt" 0`, "no", false},
		"nicht gelesen":   {`a(sbbsi) 1 "AssertPathExists" false true "` + lock + `" 0`, "yes", false},
		"keine Antwort":   {``, "no", false},
	} {
		dir := t.TempDir()
		for n, c := range map[string]string{
			"systemctl": "echo \"systemctl $*\" >> log\n[ \"$1\" != show ] || echo " + tc.reload,
			"sync":      "exit 0", // unter Windows nicht verlässlich
			"busctl":    "[ -n '" + tc.asserts + "' ] || exit 1\necho '" + tc.asserts + "'",
		} {
			if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/usr/bin/env bash\n"+c+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		run := func(script string) (string, error) {
			c := exec.Command(bash, "-c", `export PATH="$PWD:$PATH" PDH_UPD_LOCK=`+lock+` PDH_UPD_UNIT_DIR="$PWD/units"`+"\n"+script)
			c.Dir = dir
			c.Env = append(os.Environ(), "MSYS_NO_PATHCONV=1")
			b, err := c.CombinedOutput()
			return string(b), err
		}
		if out, err := run(startUnitCheckScript); (err == nil) != tc.ok {
			t.Errorf("%s: %v %s", name, err, out)
		}
		if out, err := run(startUnitAddScript); err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "units", "pdh.service.d", "50-pdh-startsperre.conf"))
		l, _ := os.ReadFile(filepath.Join(dir, "log"))
		if !strings.HasPrefix(string(b), "[Unit]\n") || !strings.Contains(string(b), "\nAssertPathExists=!"+lock+"\n") || !strings.HasSuffix(string(l), "systemctl daemon-reload\n") {
			t.Fatalf("%s: %q %q", name, b, l)
		}
	}
}

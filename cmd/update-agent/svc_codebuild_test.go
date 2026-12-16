package main

import (
	"context"
	"strings"
	"testing"
)

// Selbst gebauter code-server (Compose, eigenes Dockerfile): Version aus der package.json, Befehl baut neu statt zu laden.
func TestSvcCodeServerBuiltByCompose(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.addCompose("admin-code", "code-server", "meinname/code:1") // build: mit eigener image:-Zeile
	f.addCompose("admin-tool", "tool", "admin-tool")
	f.cs["admin-tool"].ImageID = svcTID("2")
	f.addCompose("mongo", "express", "admin-express") // geladenes Image, nur der Name sieht gebaut aus
	f.cs["mongo"].ImageID = svcTID("3")
	f.built = map[string][2]string{svcTID("1"): {"admin", "code-server"}, svcTID("2"): {"admin", "tool"}}
	f.pkgs = map[string]string{"admin-code": "4.149.1"}
	f.labels[svcTID("1")] = "99.0.0" // Versions-Label eines fremden Basis-Images darf nicht zählen
	svcs, err := a.svcDetect(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]svcService{}
	for _, s := range svcs {
		by[s.Key] = s
	}
	cs := by["admin-code"]
	if cs.Art != svcArtCompose || cs.Title != "code-server" || cs.Installed != "4.149.1" || cs.Ref.Repo != "codercom/code-server" || !svcCheckable(cs) {
		t.Fatalf("code-server: %+v", cs)
	}
	if o := by["admin-tool"]; o.Art != svcArtReportOn || o.Reason != svcBuiltReason || svcCheckable(o) {
		t.Fatalf("anderes gebautes Image: %+v", o)
	}
	if o := by["mongo"]; o.Art != svcArtCompose {
		t.Fatalf("geladenes Image: %+v", o)
	}
	steps, why := a.svcSteps(cs, "4.150.0")
	if why != "" || len(steps) != 3 || !steps[0].Manual || steps[0].Cmd != "" {
		t.Fatalf("Schritte: %v %q", steps, why)
	}
	if c := steps[1].Cmd; !strings.Contains(c, " build --pull -- 'code-server' && ") || !strings.Contains(c, " up -d --no-deps -- 'code-server'") || strings.Contains(c, " pull -- ") {
		t.Errorf("Bauen: %q", c)
	}
	if c := steps[2].Cmd; !strings.HasSuffix(c, " exec -T 'code-server' code-server --version") {
		t.Errorf("Prüfen: %q", c)
	}
	if _, why := a.svcSteps(cs, "latest; rm -rf /"); why == "" {
		t.Error("unsichere Zielversion angenommen")
	}
}

// Ein Abbruch der Anfrage wird nicht als „Version unbekannt“ gemerkt; die Version gilt je Container.
func TestSvcCodeServerVersionPerContainerAndAbort(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	c1 := svcContainer{Name: "eins", ImageID: svcTID("1"), StartedAt: "t0"}
	c2 := svcContainer{Name: "zwei", ImageID: svcTID("1"), StartedAt: "t0"}
	f.pkgs = map[string]string{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if v := a.svcCodeServerBuiltVersion(ctx, f, c1); v != "" {
		t.Fatalf("%q", v)
	}
	f.pkgs["eins"], f.pkgs["zwei"] = "4.1.0", "4.2.0"
	if v := a.svcCodeServerBuiltVersion(context.Background(), f, c1); v != "4.1.0" {
		t.Errorf("nach Abbruch: %q", v)
	}
	if v := a.svcCodeServerBuiltVersion(context.Background(), f, c2); v != "4.2.0" {
		t.Errorf("zweiter Container: %q", v)
	}
}

func TestSvcParseCodeServerPackage(t *testing.T) {
	for in, want := range map[string]string{
		`{"name":"code-server","version":"4.149.1"}`:       "4.149.1",
		`{"name":"anderes","version":"1.0.0"}`:             "",
		`{"name":"code-server","version":"1.0.0; reboot"}`: "",
		`{"name":"code-server"`:                            "",
		``:                                                 "",
	} {
		if got := svcParseCodeServerPackage(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

// Der PDH-eigene code-server ohne Versions-Label: Rückfall auf die package.json.
func TestSvcCodeServerPackageFallback(t *testing.T) {
	a, f, _, _ := newSvcAgent(t)
	f.cs["pdh-codeserver"] = &svcContainer{Name: "pdh-codeserver", Image: "pdh-codeserver:local", ImageID: svcTID("5"), Running: true, RestartPolicy: "always"}
	f.pkgs = map[string]string{"pdh-codeserver": "4.96.4"}
	svcs, err := a.svcDetect(context.Background(), true)
	if err != nil || len(svcs) != 1 || svcs[0].Installed != "4.96.4" || svcs[0].Art != svcArtScript {
		t.Fatalf("%v %+v", err, svcs)
	}
}

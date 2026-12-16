package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/ha"
)

// cfdGH: GitHub als Attrappe (Veröffentlichung je Tag, Dateien zum Herunterladen).
type cfdGH struct {
	mu         sync.Mutex
	debs       map[string][]byte // Version → Inhalt der .deb
	gone       map[string]bool   // Version → tags/<v> liefert 404
	noSum      bool              // Veröffentlichungen ohne Prüfsumme
	block      chan struct{}     // gesetzt: Herunterladen wartet, bis geschlossen oder abgebrochen
	started    chan struct{}     // wird beim ersten blockierten Herunterladen beschickt
	listStatus int               // != 0: /releases antwortet mit diesem Status (Aufgabe 7)
	listCalls  int               // Zahl der Abfragen von /releases
}

func (g *cfdGH) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := r.URL.Path
	switch {
	case p == "/api/releases":
		g.listCalls++
		if g.listStatus != 0 {
			w.WriteHeader(g.listStatus)
			return
		}
		var list []map[string]any
		for _, v := range []string{"2026.12.0", "2026.11.2"} {
			if data, ok := g.debs[v]; ok {
				list = append(list, cfdRel(v, false, false, "2026-12-03T10:00:00Z", "",
					cfdJA{Name: "cloudflared-linux-amd64.deb", Size: int64(len(data)), Digest: "sha256:" + cfdSHA(data)}))
			}
		}
		b, _ := json.Marshal(list)
		_, _ = w.Write(b)
	case strings.HasPrefix(p, "/api/releases/tags/"):
		v := strings.TrimPrefix(p, "/api/releases/tags/")
		data, ok := g.debs[v]
		if !ok || g.gone[v] {
			http.NotFound(w, r)
			return
		}
		a := cfdJA{Name: "cloudflared-linux-amd64.deb", Size: int64(len(data))}
		if !g.noSum {
			a.Digest = "sha256:" + cfdSHA(data)
		}
		b, _ := json.Marshal(cfdRel(v, false, false, "2026-12-03T10:00:00Z", "", a))
		_, _ = w.Write(b)
	case strings.HasPrefix(p, "/dl/"):
		parts := strings.Split(strings.TrimPrefix(p, "/dl/"), "/")
		data, ok := g.debs[parts[0]]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if g.block != nil {
			select {
			case g.started <- struct{}{}:
			default:
			}
			blk := g.block
			g.mu.Unlock()
			select {
			case <-blk:
			case <-r.Context().Done():
			}
			g.mu.Lock()
		}
		_, _ = w.Write(data)
	default:
		http.NotFound(w, r)
	}
}

const cfdJobDq = "dpkg-query -W -f=${Status}\t${Version} cloudflared"

// cfdJobAgent: Agent im Einzelserver-Betrieb, cloudflared 2026.11.2 als Paket (.deb) installiert, Dienst läuft,
// Tunnel mit 4 Verbindungen; GitHub kennt 2026.12.0 und 2026.11.2.
func cfdJobAgent(t *testing.T) (*updateAgent, *cfdFake, *cfdGH) {
	t.Helper()
	a, _, _, _ := jobTestAgent(t)
	gh := &cfdGH{debs: map[string][]byte{"2026.12.0": []byte("neu"), "2026.11.2": []byte("alt")}, gone: map[string]bool{}, started: make(chan struct{}, 4)}
	srv := httptest.NewTLSServer(http.HandlerFunc(gh.serve))
	t.Cleanup(srv.Close)
	a.cfdAPIBase, a.cfdDLBase, a.cfdHTTP = srv.URL+"/api", srv.URL+"/dl", srv.Client()
	a.cfdAllowHost = func(h string) bool { return h == "127.0.0.1" }
	a.cfdCacheDir = filepath.Join(t.TempDir(), "cache")
	a.cfdBinDir, a.cfdGoArch, a.cfdOutDir = t.TempDir(), "amd64", t.TempDir()
	a.netStateDir = t.TempDir()
	usr := filepath.Join(t.TempDir(), "cloudflared")
	if err := os.WriteFile(usr, []byte("programm"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.cfdUsrBin = usr
	f := newCfdFake()
	a.cfdCmd, a.cfdUnit = f.run, f.unit
	f.version = "2026.11.2"
	f.out["apt-cache policy cloudflared"] = "cloudflared:\n  Installed: 2026.11.2\n *** 2026.11.2 100\n        100 /var/lib/dpkg/status\n"
	f.out["dpkg --print-architecture"] = "amd64\n"
	f.out[usr+" --version"] = cfdVer("2026.11.2")
	f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer"] = "LoadState=not-found\nActiveState=inactive\nUnitFileState=\n"
	cfdSetSvc(f, "active")
	_, port := cfdTunnelServer(t, 200, "4", "2026.11.2")
	a.cfdPorts, a.cfdHost = []int{port}, "127.0.0.1"
	a.cfdPortsOf = func(int) ([]int, error) { return nil, errors.New("kein /proc") }
	a.cfdProcRoot = t.TempDir()
	a.cfdExeOf = func(int) string { return usr }
	return a, f, gh
}

func cfdSetSvc(f *cfdFake, state string) {
	pid := "812"
	if state == "inactive" {
		pid = "0"
	}
	f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"] =
		"LoadState=loaded\nActiveState=" + state + "\nUnitFileState=enabled\nMainPID=" + pid + "\nNRestarts=0\n"
}

// cfdFakeDeb: dpkg-deb meldet für die Datei der Version v im Zwischenspeicher ein gültiges Paket.
func cfdFakeDeb(a *updateAgent, f *cfdFake, v string) {
	p, _ := a.cfdCachePath(cfdCacheName(v, "amd64", "deb"))
	f.out["dpkg-deb -f "+p+" Package Version Architecture"] = "Package: cloudflared\nVersion: " + v + "\nArchitecture: amd64\n"
}

func cfdUpdateReq(v string) cfdStartReq {
	return cfdStartReq{Kind: cfdKindUpdate, Version: v, By: "admin", Source: srcButton}
}

func cfdNothingCreated(t *testing.T, a *updateAgent) {
	t.Helper()
	if j, _ := a.cfdSnapshot(); j.ID != "" || j.open() {
		t.Errorf("Auftrag angelegt: %+v", j)
	}
	if h := a.lockHolder(); h != "" {
		t.Errorf("Sperre gehalten von %q", h)
	}
	if es, _ := os.ReadDir(a.cfdCacheDir); len(es) != 0 {
		t.Errorf("Datei angelegt: %v", es)
	}
}

func TestCfdLockOwnerShort(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	if !lockShort(lockCloudflared) {
		t.Error("lockShort")
	}
	if m := lockBusyMsg(lockCloudflared); m != "Ein cloudflared-Update läuft – bitte danach erneut versuchen" {
		t.Errorf("%q", m)
	}
	release, busy := a.lockTryExclusive(lockCloudflared)
	if busy != "" {
		t.Fatal(busy)
	}
	defer release()
	var lb *lockBusyError
	if _, err := a.startOSJob(t.Context(), srcButton, false); !errors.As(err, &lb) || lb.Owner != lockCloudflared {
		t.Errorf("Betriebssystem: %v", err)
	}
	lb = nil
	if _, err := a.startSingleJob(t.Context(), srcButton, false); !errors.As(err, &lb) || lb.Owner != lockCloudflared {
		t.Errorf("PDH-Update: %v", err)
	}
	if _, busy := a.lockAcquire(lockESPHome); busy != lockCloudflared {
		t.Errorf("ESPHome: %q", busy)
	}
	if _, busy := a.lockAcquire(lockNet); busy != lockCloudflared {
		t.Errorf("Netz: %q", busy)
	}
	// cloudflared selbst weicht einem kurzen Besitzer: siehe TestCfdFetchStepLockTakenMeanwhile
}

func TestCfdStartRefusals(t *testing.T) {
	cases := []struct {
		name  string
		req   cfdStartReq
		setup func(t *testing.T, a *updateAgent, f *cfdFake, gh *cfdGH)
		want  string
	}{
		{"Docker", cfdUpdateReq("2026.12.0"), func(_ *testing.T, a *updateAgent, _ *cfdFake, _ *cfdGH) { a.mode = "docker" }, dockerNotAvailMsg},
		{"Verbund", cfdUpdateReq("2026.12.0"), func(t *testing.T, _ *updateAgent, _ *cfdFake, _ *cfdGH) {
			haInstalled(t)
			haFakeSocket(t, `{"ok":true,"configured":true,"mode":"duo","self":{"id":"a","role":"aktiv"}}`)
		}, cfdClusterMsg},
		{"pdh-ha antwortet nicht", cfdUpdateReq("2026.12.0"), func(t *testing.T, _ *updateAgent, _ *cfdFake, _ *cfdGH) {
			haInstalled(t)
			t.Setenv("PDH_HA_SOCKET", filepath.Join(t.TempDir(), "fehlt.sock"))
		}, "pdh-ha antwortet nicht"},
		{"RPM", cfdUpdateReq("2026.12.0"), func(_ *testing.T, _ *updateAgent, f *cfdFake, _ *cfdGH) {
			f.err[cfdJobDq] = errors.New("nicht installiert")
			f.out["rpm -q cloudflared"] = "cloudflared-2026.11.2"
		}, "RPM"},
		{"nicht installiert", cfdUpdateReq("2026.12.0"), func(_ *testing.T, _ *updateAgent, f *cfdFake, _ *cfdGH) {
			f.err[cfdJobDq] = errors.New("nicht installiert")
		}, "nicht installiert"},
		{"ohne apt", cfdUpdateReq("2026.12.0"), func(_ *testing.T, _ *updateAgent, f *cfdFake, _ *cfdGH) {
			f.err["apt-cache policy cloudflared"] = errors.New("apt fehlt")
		}, "apt"},
		{"offener Betriebssystem-Auftrag", cfdUpdateReq("2026.12.0"), func(_ *testing.T, a *updateAgent, _ *cfdFake, _ *cfdGH) {
			a.osj.job = osJob{Job: ha.UpdateJob{ID: "os-1", Phase: ha.UpPrepare}}
		}, "Update"},
		{"Netz-Änderung wartet", cfdUpdateReq("2026.12.0"), func(t *testing.T, a *updateAgent, _ *cfdFake, _ *cfdGH) {
			if err := os.WriteFile(filepath.Join(a.netStateDir, "state"), []byte("state=pending\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, osNetPendingMsg},
		{"Version ungültig", cfdUpdateReq("morgen"), nil, "Version"},
		{"Version gleich", cfdUpdateReq("2026.11.2"), nil, "schon"},
		{"Version älter", cfdUpdateReq("2026.10.0"), nil, "älter"},
		{"Version unbekannt", cfdUpdateReq("2026.12.5"), nil, errCfdNotFound.Error()},
		{"aktiver Zeitgeber (Programmdatei)", cfdUpdateReq("2026.12.0"), func(t *testing.T, a *updateAgent, f *cfdFake, _ *cfdGH) {
			f.err[cfdJobDq] = errors.New("kein Paket")
			if err := os.WriteFile(filepath.Join(a.cfdBinDir, "cloudflared"), []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.out[filepath.Join(a.cfdBinDir, "cloudflared")+" --version"] = cfdVer("2026.11.2")
			f.out["systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer"] = "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\n"
			a.cfdExeOf = func(int) string { return filepath.Join(a.cfdBinDir, "cloudflared") }
		}, "cloudflared-update.timer"},
		{"Zeitgeber nicht abfragbar", cfdUpdateReq("2026.12.0"), func(_ *testing.T, _ *updateAgent, f *cfdFake, _ *cfdGH) {
			f.err["systemctl show -p LoadState -p ActiveState -p UnitFileState cloudflared-update.timer"] = errors.New("Zeitlimit")
		}, "cloudflared-update.timer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, f, gh := cfdJobAgent(t)
			if c.setup != nil {
				c.setup(t, a, f, gh)
			}
			_, err := a.startCfdJob(t.Context(), c.req)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("erwartet %q, bekam %v", c.want, err)
			}
			var nc *cfdNeedConfirm
			if errors.As(err, &nc) {
				t.Errorf("Ablehnung darf keine Rückfrage sein: %v", err)
			}
			cfdNothingCreated(t, a)
		})
	}
}

func TestCfdStartNeedsConfirm(t *testing.T) {
	two := func(t *testing.T, a *updateAgent) {
		_, p1 := cfdTunnelServer(t, 200, "1", "2026.10.0")
		_, p2 := cfdTunnelServer(t, 200, "4", "2026.11.2")
		a.cfdPorts = []int{p1, p2}
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, a *updateAgent, f *cfdFake)
		want  string
	}{
		{"keine Verbindung", func(t *testing.T, a *updateAgent, _ *cfdFake) {
			_, p := cfdTunnelServer(t, 503, "0", "2026.11.2")
			a.cfdPorts = []int{p}
		}, "Der Tunnel hat jetzt keine Verbindung."},
		{"nicht lesbar", func(t *testing.T, a *updateAgent, _ *cfdFake) { a.cfdPorts = []int{cfdClosedPort(t)} }, "Der Tunnel-Stand ist nicht lesbar."},
		{"nicht eindeutig", func(t *testing.T, a *updateAgent, _ *cfdFake) { two(t, a) }, "nicht eindeutig (mehrere cloudflared auf diesem Server)."},
		{"startet gerade", func(_ *testing.T, _ *updateAgent, f *cfdFake) { cfdSetSvc(f, "activating") }, "startet gerade bzw. immer wieder neu."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, f, _ := cfdJobAgent(t)
			c.setup(t, a, f)
			_, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
			var nc *cfdNeedConfirm
			if !errors.As(err, &nc) || !strings.Contains(nc.Reason, c.want) || !strings.Contains(nc.Reason, "Trotzdem aktualisieren?") {
				t.Fatalf("Rückfrage erwartet (%q): %v", c.want, err)
			}
			cfdNothingCreated(t, a)
			req := cfdUpdateReq("2026.12.0")
			req.Force = true
			j, err := a.startCfdJob(t.Context(), req)
			if err != nil || !j.open() || !j.ServiceOnly || !j.WasRunning || j.Step != cfdStepFetch {
				t.Fatalf("mit Force: %v %+v", err, j)
			}
		})
	}

	t.Run("Dienst aus: keine Rückfrage", func(t *testing.T) {
		a, f, _ := cfdJobAgent(t)
		cfdSetSvc(f, "inactive")
		j, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
		if err != nil || j.WasRunning || j.ServiceOnly {
			t.Fatalf("%v %+v", err, j)
		}
	})
	t.Run("gesund: keine Rückfrage, Felder", func(t *testing.T) {
		a, _, _ := cfdJobAgent(t)
		j, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
		if err != nil || !j.WasRunning || j.ServiceOnly || j.ConnsBefore != 4 || j.From != "2026.11.2" || j.To != "2026.12.0" ||
			j.Arch != "amd64" || j.Art != cfdArtPackage || j.By != "admin" || j.Kind != cfdKindUpdate || j.BootID != a.osBootID() || !strings.HasPrefix(j.ID, "cfd-") {
			t.Fatalf("%v %+v", err, j)
		}
		if s, _ := a.cfdSnapshot(); s.ID != j.ID {
			t.Error("Auftrag nicht gemerkt")
		}
		if b, err := os.ReadFile(cfdJobFile()); err != nil || !strings.Contains(string(b), `"conns_before"`) {
			t.Errorf("Auftragsdatei: %v %s", err, b)
		}
	})
	t.Run("Version schon gescheitert", func(t *testing.T) {
		a, _, _ := cfdJobAgent(t)
		a.cfdMarkFailed("2026.12.0", "Tunnel ohne Verbindung")
		_, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "schon einmal gescheitert") || !strings.Contains(nc.Reason, "Tunnel ohne Verbindung") {
			t.Fatalf("%v", err)
		}
		req := cfdUpdateReq("2026.12.0")
		req.Force = true
		j, err := a.startCfdJob(t.Context(), req)
		if err != nil || j.ServiceOnly {
			t.Fatalf("mit Force und verbundenem Tunnel: %v %+v", err, j)
		}
	})
	t.Run("von Hand festgehalten", func(t *testing.T) {
		a, f, _ := cfdJobAgent(t)
		f.status = "hold ok installed"
		_, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || nc.Reason != "cloudflared ist von Hand festgehalten (apt-mark hold). Für das Update hebt das PDH das Festhalten auf. Trotzdem aktualisieren?" {
			t.Fatalf("%v", err)
		}
		req := cfdUpdateReq("2026.12.0")
		req.Force = true
		j, err := a.startCfdJob(t.Context(), req)
		if err != nil || !j.ManualHold || j.ServiceOnly {
			t.Fatalf("mit Force: %v %+v", err, j)
		}
	})
	t.Run("vom PDH festgehalten: keine Rückfrage", func(t *testing.T) {
		a, f, _ := cfdJobAgent(t)
		f.status = "hold ok installed"
		a.cfdStateUpdate(func(s *cfdState) { s.Held = true })
		j, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
		if err != nil || j.ManualHold {
			t.Fatalf("%v %+v", err, j)
		}
	})
	t.Run("mehrere Rückfragen in einem Satz", func(t *testing.T) {
		a, f, _ := cfdJobAgent(t)
		f.status = "hold ok installed"
		a.cfdPorts = []int{cfdClosedPort(t)}
		_, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
		var nc *cfdNeedConfirm
		if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "festgehalten") || !strings.Contains(nc.Reason, "nicht lesbar") || strings.Count(nc.Reason, "Trotzdem aktualisieren?") != 1 {
			t.Fatalf("%v", err)
		}
	})
}

func TestCfdStartForeignBinary(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	a.cfdExeOf = func(int) string { return "/opt/x/cloudflared" }
	_, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	if err == nil || !strings.Contains(err.Error(), "Der Dienst cloudflared nutzt ein anderes Programm als das installierte – bitte von Hand aktualisieren") {
		t.Fatalf("fremdes Programm: %v", err)
	}
	var nc *cfdNeedConfirm
	if errors.As(err, &nc) {
		t.Error("fremdes Programm ist keine Rückfrage")
	}
	cfdNothingCreated(t, a)

	a.cfdExeOf = func(int) string { return "" }
	_, err = a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "nicht eindeutig") {
		t.Fatalf("nicht lesbar: %v", err)
	}
	req := cfdUpdateReq("2026.12.0")
	req.Force = true
	if j, err := a.startCfdJob(t.Context(), req); err != nil || !j.ServiceOnly {
		t.Fatalf("mit Force: %v %+v", err, j)
	}
}

func TestCfdStartTwiceOnlyOne(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	const n = 20
	var wg sync.WaitGroup
	var ok atomic.Int32
	ids := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			j, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
			if err != nil {
				errs <- err
				return
			}
			ok.Add(1)
			ids <- j.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	if ok.Load() != 1 {
		t.Fatalf("%d Aufträge angelegt", ok.Load())
	}
	for err := range errs {
		if !strings.Contains(err.Error(), "Ein cloudflared-Auftrag läuft bereits") {
			t.Errorf("%v", err)
		}
	}
	j, _ := a.cfdSnapshot()
	if id := <-ids; id != j.ID {
		t.Errorf("%s != %s", id, j.ID)
	}
}

func TestCfdFetchStepDownloadsTargetAndFallback(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	if h := a.lockHolder(); h != "" {
		t.Fatalf("während „laden“ muss die Sperre frei sein: %q", h)
	}
	if done := a.cfdStep(t.Context()); done {
		t.Fatal("nicht beendet")
	}
	j, _ := a.cfdSnapshot()
	if j.Step != cfdStepInstall || !j.open() {
		t.Fatalf("%+v", j)
	}
	if h := a.lockHolder(); h != lockCloudflared {
		t.Errorf("Sperre %q", h)
	}
	if j.File.Version != "2026.12.0" || !j.File.ok() || j.File.Kind != "deb" {
		t.Errorf("Ziel %+v", j.File)
	}
	if j.Fallback.Version != "2026.11.2" || j.Fallback.Emergency || !j.Fallback.ok() {
		t.Errorf("Rückweg %+v", j.Fallback)
	}
	if cfdLockedStep(cfdStepFetch) || !cfdLockedStep(cfdStepInstall) || !cfdLockedStep(cfdStepRbCheck) {
		t.Error("cfdLockedStep")
	}
}

func TestCfdFetchStepUsesStateCurrentAsFallback(t *testing.T) {
	a, f, gh := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	// Rückweg liegt schon im Zwischenspeicher (Zustand) – GitHub kennt die alte Version nicht mehr
	cur := cfdFile{Version: "2026.11.2", Kind: "deb"}
	cur.Path, _ = a.cfdCachePath(cfdCacheName("2026.11.2", "amd64", "deb"))
	if _, err := a.cfdCache(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cur.Path, []byte("alt"), 0o600); err != nil {
		t.Fatal(err)
	}
	cur.SHA256 = cfdSHA([]byte("alt"))
	a.cfdStateUpdate(func(s *cfdState) { s.Current = cur })
	gh.gone["2026.11.2"] = true
	a.cfdStep(t.Context())
	j, _ := a.cfdSnapshot()
	if j.Step != cfdStepInstall || j.Fallback.Path != cur.Path || j.Fallback.Emergency {
		t.Fatalf("%+v", j)
	}
}

func TestCfdFetchStepEmergencyFallback(t *testing.T) {
	a, f, gh := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	gh.gone["2026.11.2"] = true
	if err := os.MkdirAll(filepath.Join(a.cfdProcRoot, "812"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.cfdProcRoot, "812", "exe"), []byte("laufendes Programm"), 0o755); err != nil {
		t.Fatal(err)
	}
	nf, _ := a.cfdCachePath(cfdCacheName("2026.11.2", "amd64", "notfall"))
	f.out[nf+" --version"] = cfdVer("2026.11.2")
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	a.cfdStep(t.Context())
	j, _ := a.cfdSnapshot()
	if j.Step != cfdStepInstall || !j.Fallback.Emergency || j.Fallback.Kind != "notfall" || !j.Fallback.ok() {
		t.Fatalf("Notfall über MainPID: %+v", j)
	}

	// Dienst aus: Kopie des Programms in /usr/bin
	b, f2, gh2 := cfdJobAgent(t)
	cfdFakeDeb(b, f2, "2026.12.0")
	gh2.gone["2026.11.2"] = true
	cfdSetSvc(f2, "inactive")
	nf2, _ := b.cfdCachePath(cfdCacheName("2026.11.2", "amd64", "notfall"))
	f2.out[nf2+" --version"] = cfdVer("2026.11.2")
	if _, err := b.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	b.cfdStep(t.Context())
	if j, _ := b.cfdSnapshot(); j.Step != cfdStepInstall || !j.Fallback.Emergency || !j.Fallback.ok() {
		t.Fatalf("Notfall ohne Dienst: %+v", j)
	}

	// beides scheitert
	c, f3, gh3 := cfdJobAgent(t)
	cfdFakeDeb(c, f3, "2026.12.0")
	gh3.gone["2026.11.2"] = true
	if _, err := c.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	c.cfdStep(t.Context())
	j, st := c.cfdSnapshot()
	if j.open() || j.Outcome != cfdOutFailed || j.Result != "Kein Rückweg – nichts eingespielt" || len(st.Failed) != 0 || c.lockHolder() != "" {
		t.Fatalf("%+v", j)
	}
}

func TestCfdFetchStepNoChecksumNothingInstalled(t *testing.T) {
	a, f, gh := cfdJobAgent(t)
	gh.noSum = true
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	a.cfdStep(t.Context())
	j, st := a.cfdSnapshot()
	if j.open() || j.Outcome != cfdOutFailed || !strings.Contains(j.Result, errCfdNoChecksum.Error()) || len(st.Failed) != 0 || a.lockHolder() != "" {
		t.Fatalf("%+v %+v", j, st)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "unit ") {
			t.Errorf("Einheit gestartet: %s", c)
		}
	}
	if st.LastRun == nil || st.LastRun.OK || st.LastRun.Outcome != cfdOutFailed {
		t.Errorf("letzter Lauf: %+v", st.LastRun)
	}
}

func TestCfdFetchStepNoSpace(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	a.freeSpace = func(string) (int64, bool) { return 1 << 20, true }
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	a.cfdStep(t.Context())
	j, st := a.cfdSnapshot()
	if j.open() || j.Outcome != cfdOutFailed || !strings.Contains(j.Result, errCfdSpace.Error()) || len(st.Failed) != 0 || a.lockHolder() != "" {
		t.Fatalf("%+v", j)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "unit ") {
			t.Errorf("Einheit gestartet: %s", c)
		}
	}
}

func TestCfdFetchStepLockTakenMeanwhile(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	rel, busy := a.lockTryExclusive(lockOS)
	if busy != "" {
		t.Fatal(busy)
	}
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err == nil {
		t.Fatal("Start bei gehaltener Sperre")
	}
	rel()
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	// nach dem Laden hält jetzt das Betriebssystem-Update die Sperre
	rel, _ = a.lockTryExclusive(lockOS)
	a.cfdStep(t.Context())
	rel()
	j, st := a.cfdSnapshot()
	if j.open() || j.Outcome != cfdOutFailed || !strings.Contains(j.Result, lockBusyMsg(lockOS)) || len(st.Failed) != 0 {
		t.Fatalf("%+v", j)
	}
	if h := a.lockHolder(); h != "" {
		t.Errorf("Sperre %q", h)
	}

	// kurzer Besitzer gibt nach zwei Versuchen frei
	b, f2, _ := cfdJobAgent(t)
	cfdFakeDeb(b, f2, "2026.12.0")
	cfdFakeDeb(b, f2, "2026.11.2")
	if _, err := b.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	rel, _ = b.lockTryExclusive(lockESPHome)
	var sleeps int
	b.sleep = func(time.Duration) {
		sleeps++
		if sleeps == 2 {
			rel()
		}
	}
	b.cfdStep(t.Context())
	if j, _ := b.cfdSnapshot(); j.Step != cfdStepInstall || sleeps != 2 || b.lockHolder() != lockCloudflared {
		t.Fatalf("%d Pausen, %+v", sleeps, j)
	}
}

func TestCfdAbortDuringFetch(t *testing.T) {
	a, f, gh := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	gh.block = make(chan struct{})
	t.Cleanup(func() { close(gh.block) })
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool)
	go func() { done <- a.cfdStep(t.Context()) }()
	select {
	case <-gh.started:
	case <-time.After(5 * time.Second):
		t.Fatal("Herunterladen hat nie begonnen")
	}
	if err := a.abortCfdJob("Anna"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Schritt endet nicht nach dem Abbruch")
	}
	j, st := a.cfdSnapshot()
	if j.open() || j.Outcome != cfdOutAborted || j.AbortedBy != "Anna" || !strings.Contains(j.Result, "Anna") || len(st.Failed) != 0 {
		t.Fatalf("%+v", j)
	}
	if h := a.lockHolder(); h != "" {
		t.Errorf("Sperre nie genommen, aber %q", h)
	}
	if err := a.abortCfdJob("Anna"); err == nil {
		t.Error("kein Auftrag offen")
	}

	// im Schritt „einspielen“ ist es zu spät
	b, f2, _ := cfdJobAgent(t)
	cfdFakeDeb(b, f2, "2026.12.0")
	cfdFakeDeb(b, f2, "2026.11.2")
	if _, err := b.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	b.cfdStep(t.Context())
	if err := b.abortCfdJob("Anna"); err == nil || err.Error() != "Das Einspielen läuft bereits – Abbruch nicht mehr möglich" {
		t.Errorf("%v", err)
	}
	if j, _ := b.cfdSnapshot(); j.AbortedBy != "" || j.Step != cfdStepInstall {
		t.Errorf("%+v", j)
	}
}

func TestCfdAbortRacesBeginInstall(t *testing.T) {
	for i := 0; i < 50; i++ {
		a, f, _ := cfdJobAgent(t)
		cfdFakeDeb(a, f, "2026.12.0")
		cfdFakeDeb(a, f, "2026.11.2")
		if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
			t.Fatal(err)
		}
		res := make(chan error, 1)
		i := i
		a.cfdBeforeInstall = func() {
			go func() { res <- a.abortCfdJob("Anna") }()
			time.Sleep(time.Duration(i%4) * 50 * time.Microsecond)
		}
		a.cfdStep(t.Context())
		var abortErr error
		select {
		case abortErr = <-res:
		case <-time.After(5 * time.Second):
			t.Fatal("Abbruch hängt")
		}
		j, _ := a.cfdSnapshot()
		switch {
		case abortErr == nil && (j.Step == cfdStepInstall || j.Outcome != cfdOutAborted || j.open()):
			t.Fatalf("Durchlauf %d: Abbruch ok, aber %+v", i, j)
		case abortErr != nil && (j.Step != cfdStepInstall || j.AbortedBy != "" || !j.open()):
			t.Fatalf("Durchlauf %d: Abbruch abgelehnt (%v), aber %+v", i, abortErr, j)
		}
		if j.Step == cfdStepInstall && a.lockHolder() != lockCloudflared || j.Outcome == cfdOutAborted && a.lockHolder() != "" {
			t.Fatalf("Durchlauf %d: Sperre %q bei %+v", i, a.lockHolder(), j)
		}
	}
}

func TestCfdSetStepClearsFields(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	j := cfdJob{ID: "x", Step: cfdStepInstall, Unit: "u", LockSince: time.Unix(5, 0), PollAt: time.Unix(6, 0), StepAt: time.Unix(1, 0)}
	called := 0
	if err := a.cfdSetStep(&j, cfdStepRestart, func() error { called++; return nil }); err != nil {
		t.Fatal(err)
	}
	if j.Step != cfdStepRestart || j.Unit != "" || !j.LockSince.IsZero() || !j.PollAt.IsZero() || !j.StepAt.Equal(a.now()) || called != 1 {
		t.Errorf("%+v", j)
	}
	boom := errors.New("nicht gespeichert")
	if err := a.cfdSetStep(&j, cfdStepCheck, func() error { return boom }); !errors.Is(err, boom) {
		t.Errorf("%v", err)
	}
}

func TestCfdPutNeverFetchToLocked(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	j, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	if err != nil {
		t.Fatal(err)
	}
	j.Step = cfdStepInstall
	if err := a.cfdPut(j); err == nil {
		t.Error("von „laden“ auf einen gesperrten Schritt nur über cfdBeginInstall")
	}
	if s, _ := a.cfdSnapshot(); s.Step != cfdStepFetch {
		t.Errorf("%+v", s)
	}
	j.Step = cfdStepFetch
	seq := j.Seq
	if err := a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.cfdSnapshot(); s.Seq <= seq {
		t.Errorf("Seq zählt nicht: %d", s.Seq)
	}
	// ein inzwischen gesetzter Abbruch bleibt erhalten
	if err := a.abortCfdJob("Anna"); err != nil {
		t.Fatal(err)
	}
	j.AbortedBy = ""
	if err := a.cfdPut(j); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.cfdSnapshot(); s.AbortedBy != "Anna" {
		t.Errorf("%+v", s)
	}
}

func cfdWriteJob(t *testing.T, a *updateAgent, j cfdJob) {
	t.Helper()
	if err := a.writeState(cfdJobFile(), j); err != nil {
		t.Fatal(err)
	}
}

func TestCfdLoadRetakesLock(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	now := a.now()
	cfdWriteJob(t, a, cfdJob{ID: "cfd-alt", Kind: cfdKindUpdate, Art: cfdArtPackage, Arch: "amd64", From: "2026.11.2", To: "2026.12.0", Step: cfdStepCheck, StepAt: now, StartedAt: now, WasRunning: true})
	a.cfdLoad()
	if h := a.lockHolder(); h != lockCloudflared {
		t.Fatalf("Sperre %q", h)
	}
	if j, _ := a.cfdSnapshot(); j.ID != "cfd-alt" || !j.open() {
		t.Errorf("%+v", j)
	}

	// „laden“ mit liegengebliebener .part: Sperre frei, Auftrag läuft bis „einspielen“ weiter
	b, f2, _ := cfdJobAgent(t)
	cfdFakeDeb(b, f2, "2026.12.0")
	cfdFakeDeb(b, f2, "2026.11.2")
	if _, err := b.cfdCache(); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(b.cfdCacheDir, "cloudflared-2026.12.0-amd64.deb.123.part")
	if err := os.WriteFile(part, []byte("halb"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfdWriteJob(t, b, cfdJob{ID: "cfd-laden", Kind: cfdKindUpdate, Art: cfdArtPackage, Arch: "amd64", From: "2026.11.2", To: "2026.12.0", Step: cfdStepFetch, StepAt: now, StartedAt: now, WasRunning: true})
	b.cfdLoad()
	if h := b.lockHolder(); h != "" {
		t.Fatalf("Sperre in „laden“: %q", h)
	}
	b.cfdStep(t.Context())
	if j, _ := b.cfdSnapshot(); j.Step != cfdStepInstall || b.lockHolder() != lockCloudflared {
		t.Fatalf("%+v", j)
	}
}

func TestCfdLoadEndedJobUnitStillRunningHoldsLock(t *testing.T) {
	a, _, _ := cfdJobAgent(t)
	var active atomic.Bool
	active.Store(true)
	a.osUnitActive = func(_ context.Context, u string) bool { return u == "pdh-cfd-einspielen-1" && active.Load() }
	now := a.now()
	cfdWriteJob(t, a, cfdJob{ID: "cfd-ende", Kind: cfdKindUpdate, Step: cfdStepInstall, Unit: "pdh-cfd-einspielen-1", Outcome: cfdOutUnclear, EndedAt: now, StartedAt: now})
	a.cfdLoad()
	if h := a.lockHolder(); h != lockCloudflared {
		t.Fatalf("Sperre muss gehalten werden: %q", h)
	}
	if j, _ := a.cfdSnapshot(); j.open() || j.Outcome != cfdOutUnclear {
		t.Errorf("beendeter Auftrag: %+v", j)
	}
	active.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for a.lockHolder() != "" {
		if time.Now().After(deadline) {
			t.Fatal("Sperre wird nicht frei")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// W1 (Prüfung Aufgabe 4): scheitert das Speichern beim Anlegen, steht der Auftrag nicht im Speicher.
func TestCfdPutWriteFailureRollsBack(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	var fail atomic.Bool
	fail.Store(true)
	a.stateWrite = func(path string, v any) error {
		if fail.Load() {
			return errors.New("Platte voll")
		}
		return writeStateJSON(path, v)
	}
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err == nil {
		t.Fatal("Start trotz Schreibfehler")
	}
	if j, _ := a.cfdSnapshot(); j.open() || j.ID != "" {
		t.Fatalf("Auftrag steht im Speicher: %+v", j)
	}
	fail.Store(false)
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatalf("zweiter Start: %v", err)
	}
}

// K (Prüfung Aufgabe 4): Abbruch während des Ladens der alten Version beendet den Auftrag genau einmal.
func TestCfdAbortDuringFallbackFetchFinishesOnce(t *testing.T) {
	a, f, gh := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	// kein Zustand „Current“: der Rückweg wird von GitHub geladen; das zweite Herunterladen blockiert
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	f.on["dpkg-deb -f "+func() string { p, _ := a.cfdCachePath(cfdCacheName("2026.11.2", "amd64", "deb")); return p }()+" Package Version Architecture"] = func() {
		calls.Add(1)
		_ = a.abortCfdJob("Anna")
	}
	_ = gh
	f.err["dpkg-deb -f "+func() string { p, _ := a.cfdCachePath(cfdCacheName("2026.11.2", "amd64", "deb")); return p }()+" Package Version Architecture"] = errors.New("kein Paket")
	var buf strings.Builder
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	a.cfdStep(t.Context())
	if n := strings.Count(buf.String(), "beendet: abgebrochen"); n != 1 {
		t.Errorf("Auftrag %d-mal beendet:\n%s", n, buf.String())
	}
	if j, _ := a.cfdSnapshot(); j.Outcome != cfdOutAborted {
		t.Errorf("%+v", j)
	}
}

// K (Prüfung Aufgabe 4): kann das Ende nicht gespeichert werden, gilt es im Speicher trotzdem und der Zustand vermerkt es.
func TestCfdFinishSaveFailureNoted(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	j0, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	if err != nil {
		t.Fatal(err)
	}
	a.stateWrite = func(path string, v any) error {
		if path == cfdJobFile() {
			return errors.New("Platte voll")
		}
		return writeStateJSON(path, v)
	}
	a.cfdFinish(&j0, cfdOutFailed, "irgendein Ende")
	j, st := a.cfdSnapshot()
	if j.open() || j.Outcome != cfdOutFailed {
		t.Fatalf("Ende nicht im Speicher: %+v", j)
	}
	if st.LastRun == nil || !strings.Contains(st.LastRun.Message, "nicht gespeichert") {
		t.Errorf("kein Vermerk: %+v", st.LastRun)
	}
}

// K (Prüfung Aufgabe 4): bei belegter Sperre nach dem Neustart des Agenten spielt der Auftrag nichts ein.
func TestCfdAdvanceWithoutLockNeverInstalls(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	hold, busy := a.lockTryExclusive(lockESPHome)
	if busy != "" {
		t.Fatal(busy)
	}
	defer hold()
	now := a.now()
	tf, _ := a.cfdCachePath(cfdCacheName("2026.12.0", "amd64", "deb"))
	_ = os.MkdirAll(filepath.Dir(tf), 0o700)
	_ = os.WriteFile(tf, []byte("neu"), 0o600)
	cfdWriteJob(t, a, cfdJob{ID: "cfd-x", Kind: cfdKindUpdate, Art: cfdArtPackage, Arch: "amd64", From: "2026.11.2", To: "2026.12.0",
		File: cfdFile{Version: "2026.12.0", Path: tf, SHA256: cfdSHA([]byte("neu")), Kind: "deb"}, Step: cfdStepInstall, StepAt: now, StartedAt: now, WasRunning: true})
	a.cfdLoad()
	a.cfdStep(t.Context())
	for _, c := range f.calls {
		if strings.HasPrefix(c, "unit ") {
			t.Fatalf("ohne Sperre eingespielt: %s", c)
		}
	}
}

// K4: scheitert das Speichern des Abbruchs, meldet abortCfdJob den Fehler und merkt den Abbruch nicht.
func TestCfdAbortSaveFailureReported(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	if _, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0")); err != nil {
		t.Fatal(err)
	}
	a.stateWrite = func(path string, v any) error {
		if path == cfdJobFile() {
			return errors.New("Platte voll")
		}
		return writeStateJSON(path, v)
	}
	err := a.abortCfdJob("Anna")
	if err == nil {
		t.Fatal("Fehler beim Speichern als Erfolg gemeldet")
	}
	if j, _ := a.cfdSnapshot(); j.AbortedBy != "" || !j.open() {
		t.Errorf("Abbruch gemerkt, obwohl nicht gespeichert: %+v", j)
	}
}

// K7: die gemeinsame Sperre wartet beim Ende des Auftrags nicht auf den Zwischenspeicher des Stands (statMu).
func TestCfdFinishReleasesLockBeforeStatMu(t *testing.T) {
	a, f, _ := cfdJobAgent(t)
	cfdFakeDeb(a, f, "2026.12.0")
	cfdFakeDeb(a, f, "2026.11.2")
	j0, err := a.startCfdJob(t.Context(), cfdUpdateReq("2026.12.0"))
	if err != nil {
		t.Fatal(err)
	}
	r, busy := a.lockTryExclusive(lockCloudflared)
	if busy != "" {
		t.Fatalf("Sperre belegt: %q", busy)
	}
	a.cfd.mu.Lock()
	a.cfd.release = r
	a.cfd.mu.Unlock()
	a.cfd.statMu.Lock() // eine langsame Statusabfrage hält den Zwischenspeicher
	done := make(chan struct{})
	go func() { a.cfdFinish(&j0, cfdOutFailed, "Ende"); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for a.lockHolder() != "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	held := a.lockHolder()
	a.cfd.statMu.Unlock()
	<-done
	if held != "" {
		t.Errorf("Sperre %q hängt hinter statMu", held)
	}
}

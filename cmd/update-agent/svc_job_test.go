package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	spath "path"
	"strings"
	"sync"
	"testing"
	"time"
)

// svcFakeX: Attrappe für svcExec – merkt sich jeden Aufruf, kann an einem Schritt scheitern und lässt die Attrappe der
// Container (svcFakeOps) so reagieren, wie Docker es täte.
type svcFakeX struct {
	mu      sync.Mutex
	runs    []svcRun
	files   map[string]string
	dirs    map[string]bool
	sizes   map[string]int64
	failOn  map[string]bool // Bezeichnung → scheitert
	onRun   func(label string, env, argv []string)
	staged  map[string]string
	pruned  []string
	listing map[string][]string
	links   map[string]bool // Pfade, die Symlink-Ordner sind
	failNth map[string]int  // Bezeichnung → der n-te Aufruf scheitert
	calls   map[string]int
	dbNames map[string]string // Datenbankname im Kopf eines Dumps (Standard „n8n“)
	// Läufe, die zum Zeitpunkt jedes Wartens auf die Einheiten schon gemacht waren
	idleWaits []int
}

type svcRun struct {
	Label string
	Env   []string
	Argv  []string
}

func newSvcFakeX() *svcFakeX {
	return &svcFakeX{files: map[string]string{}, dirs: map[string]bool{}, sizes: map[string]int64{}, failOn: map[string]bool{},
		staged: map[string]string{}, listing: map[string][]string{}, links: map[string]bool{}, failNth: map[string]int{}, calls: map[string]int{}, dbNames: map[string]string{}}
}

func (x *svcFakeX) Run(_ context.Context, label string, env []string, argv ...string) error {
	x.mu.Lock()
	x.runs = append(x.runs, svcRun{label, env, append([]string(nil), argv...)})
	if label == "tar" && !x.failOn[label] { // das Archiv entsteht wirklich (der Rückfall prüft, dass es da ist)
		for i, a := range argv {
			if a == "-cpf" && i+1 < len(argv) {
				x.files[argv[i+1]] = "tar"
			}
		}
	}
	if label == "db-sichern" && !x.failOn[label] && len(argv) > 0 { // die Sicherung der Datenbank entsteht wirklich
		x.files[argv[len(argv)-1]] = "dump"
	}
	x.calls[label]++
	fail := x.failOn[label] || (x.failNth[label] > 0 && x.calls[label] == x.failNth[label])
	hook := x.onRun
	x.mu.Unlock()
	if hook != nil {
		hook(label, env, argv)
	}
	if fail {
		return &svcOutErr{}
	}
	return nil
}

func (x *svcFakeX) NotReal(p string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.links[p]
}

func (x *svcFakeX) WaitIdle(context.Context) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.idleWaits = append(x.idleWaits, len(x.runs)) // wie viele Läufe bis dahin gemacht waren
}

func (x *svcFakeX) Stat(p string) (bool, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.dirs[p] {
		return true, true
	}
	if _, ok := x.files[p]; ok {
		return true, false
	}
	return false, false
}

func (x *svcFakeX) DirSize(_ context.Context, p string) (int64, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if n, ok := x.sizes[p]; ok {
		return n, nil
	}
	return 1 << 20, nil
}

func (x *svcFakeX) FileSHA256(_ context.Context, p string) (string, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	s, ok := x.files[p]
	if !ok {
		return "", errors.New("fehlt")
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(s))), nil
}

func (x *svcFakeX) DumpDBName(_ context.Context, p string) (string, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if n, ok := x.dbNames[p]; ok {
		return n, nil
	}
	if _, ok := x.files[p]; !ok {
		return "", errors.New("fehlt")
	}
	return "n8n", nil
}

func (x *svcFakeX) ReadFile(p string) ([]byte, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if s, ok := x.files[p]; ok {
		return []byte(s), nil
	}
	return nil, errors.New("fehlt")
}

func (x *svcFakeX) ReadDir(p string) ([]string, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.listing[p], nil
}

func (x *svcFakeX) Stage(name string, data []byte) (string, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	p := "/run/pdh-svc/" + name
	x.staged[p] = string(data)
	return p, nil
}

func (x *svcFakeX) has(label string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.runs {
		if r.Label == label {
			return true
		}
	}
	return false
}

func (x *svcFakeX) count(label string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	n := 0
	for _, r := range x.runs {
		if r.Label == label {
			n++
		}
	}
	return n
}

func (x *svcFakeX) find(label string) svcRun {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.runs {
		if r.Label == label {
			return r
		}
	}
	return svcRun{}
}

func (x *svcFakeX) labels() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var l []string
	for _, r := range x.runs {
		l = append(l, r.Label)
	}
	return strings.Join(l, ",")
}

const svcTestCompose = "services:\n  n8n:\n    image: n8nio/n8n:1.70.0\n    restart: always\n  other:\n    image: n8nio/n8n:1.70.0\n"

// svcJobEnv: Agent mit n8n (Compose, fester Tag 1.70.0), neuer Version 1.71.0 und Attrappen für Docker und Systemd.
func svcJobEnv(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeX, *svcFakeSrc) {
	t.Helper()
	t.Setenv("PDH_HA_ETC", t.TempDir()) // ohne node.json: Einzelserver
	a, f, src, _ := newSvcAgent(t)
	x := newSvcFakeX()
	a.svcX = x
	a.svcBackupDir = "/var/lib/pdh/svc-backup"
	a.jobManual = true // Aufträge laufen im Vordergrund
	a.freeSpace = func(string) (int64, bool) { return 100 << 30, true }
	f.addCompose("pdh-admin-n8n", "n8n", "n8nio/n8n:1.70.0")
	f.cs["pdh-admin-n8n"].Mounts = []svcMount{{Type: "volume", Name: "n8n_data", Source: "/var/lib/docker/volumes/n8n_data/_data", Dest: "/home/node/.n8n", RW: true}}
	x.files["/srv/admin/docker-compose.yml"] = svcTestCompose
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "1.71.0"}}
	f.httpBody["http://127.0.0.1:5678/healthz"] = `{"status":"ok"}`
	// Docker: nach „up“ läuft das neue Image
	x.onRun = func(label string, env, argv []string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		c := f.cs["pdh-admin-n8n"]
		switch label {
		case "up":
			if !x.failOn["up"] {
				c.Image, c.ImageID, c.StartedAt, c.Running = "n8nio/n8n:1.71.0", svcTID("2"), "t1", true
			}
		case "alt-start":
			c.Image, c.ImageID, c.StartedAt, c.Running = "n8nio/n8n:1.70.0", svcTID("1"), "t2", true
		case "stop":
			c.Running = false
		}
	}
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	return a, f, x, src
}

func svcN8N(t *testing.T, a *updateAgent) svcItemView {
	t.Helper()
	for _, it := range a.svcBuildStatus(context.Background(), false).Items {
		if it.Key == "pdh-admin-n8n" {
			return it
		}
	}
	t.Fatal("n8n nicht in der Liste")
	return svcItemView{}
}

func TestSvcUpdateComposeOK(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	it := svcN8N(t, a)
	if !it.Managed || !it.CanUpdate || it.Target != "1.71.0" || it.State != svcStNeu {
		t.Fatalf("Ansicht: %+v", it)
	}
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0", By: "tester"}); err != nil {
		t.Fatal(err)
	}
	j := a.svcJobSnapshot()
	if j.Phase != svcPhDone || !j.OK {
		t.Fatalf("Auftrag: %+v", j)
	}
	// feste Reihenfolge: Sicherung, Image, anhalten, tar, austauschen
	want := "mkdir,cp-orig,cp-neu,zwischen-weg,tag-alt,pull,stop,tar,tar-pruefen,up"
	if got := x.labels(); got != want {
		t.Errorf("Schritte:\n got %s\nwant %s", got, want)
	}
	// genau die Zeile des Dienstes wurde geändert, die des anderen Dienstes nicht
	var edited string
	for _, s := range x.staged {
		edited = s
	}
	if !strings.Contains(edited, "n8n:\n    image: n8nio/n8n:1.71.0\n") || strings.Count(edited, "1.70.0") != 1 {
		t.Errorf("Compose-Datei: %q", edited)
	}
	up := x.find("up")
	if strings.Join(up.Argv, " ") != "docker compose -p admin --project-directory /srv/admin -f /srv/admin/docker-compose.yml up -d --no-deps --force-recreate -- n8n" {
		t.Errorf("up: %v", up.Argv)
	}
	// Zielversion kommt aus der Erkennung; der Zustand merkt den Erfolg
	st := a.svcSnapshot().Services["pdh-admin-n8n"]
	if st.Last == nil || !st.Last.OK || st.Last.Target != "1.71.0" || st.Last.Source != svcSrcButton || len(st.Failed) != 0 {
		t.Errorf("Zustand: %+v", st.Last)
	}
	if !f.cs["pdh-admin-n8n"].Running {
		t.Error("n8n läuft nicht")
	}
}

func TestSvcUpdateRollbackOnFailedVerify(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	delete(f.httpBody, "http://127.0.0.1:5678/healthz") // das neue n8n antwortet nicht
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0", By: "tester"}); err != nil {
		t.Fatal(err)
	}
	j := a.svcJobSnapshot()
	if j.Phase != svcPhBack || j.OK {
		t.Fatalf("Auftrag: %+v", j)
	}
	// Rückfall: Datei zurück, anhalten, Daten zurück, altes Image unter der alten Angabe, neu anlegen ohne Laden
	l := x.labels()
	for _, w := range []string{"compose-zurueck", "neu-anhalten", "daten-leeren", "daten-zurueck", "tag-zurueck", "alt-start"} {
		if !strings.Contains(l, w) {
			t.Errorf("Rückfall ohne %s: %s", w, l)
		}
	}
	if r := x.find("alt-start"); !strings.Contains(strings.Join(r.Argv, " "), "--pull never") {
		t.Errorf("alt-start: %v", r.Argv)
	}
	if r := x.find("tag-zurueck"); strings.Join(r.Argv, " ") != "docker tag "+svcTID("1")+" n8nio/n8n:1.70.0" {
		t.Errorf("tag-zurueck: %v", r.Argv)
	}
	if r := x.find("daten-leeren"); strings.Join(r.Argv, " ") != "find /var/lib/docker/volumes/n8n_data/_data -xdev -mindepth 1 -delete" {
		t.Errorf("daten-leeren: %v", r.Argv)
	}
	if f.cs["pdh-admin-n8n"].ImageID != svcTID("1") {
		t.Error("das alte Image läuft nicht wieder")
	}
	// Version als gescheitert vermerkt; ein Lauf nach dem PDH-Update versucht sie nie erneut
	e := a.svcSnapshot().Services["pdh-admin-n8n"]
	if _, bad := e.Failed["1.71.0"]; !bad || e.Last == nil || e.Last.OK {
		t.Fatalf("Zustand: %+v", e)
	}
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Auto = true })
	f.httpBody["http://127.0.0.1:5678/healthz"] = `{}`
	before := x.count("up")
	a.svcAfterPDHUpdate()
	a.svcAutoRun()
	if x.count("up") != before {
		t.Error("eine gescheiterte Version wurde automatisch erneut versucht")
	}
	// und der Knopf verlangt dafür eine Bestätigung
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "gescheitert") {
		t.Fatalf("keine Rückfrage: %v", err)
	}
}

func TestSvcUpdateBackupFailsNothingSwapped(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	x.failOn["tar"] = true
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err != nil {
		t.Fatal(err)
	}
	if x.has("up") || x.has("daten-leeren") {
		t.Errorf("trotz fehlender Sicherung ausgetauscht oder Daten überschrieben: %s", x.labels())
	}
	if !x.has("compose-zurueck") || !x.has("alt-start") {
		t.Errorf("Rückfall unvollständig: %s", x.labels())
	}
	if a.svcJobSnapshot().Phase != svcPhBack || !f.cs["pdh-admin-n8n"].Running {
		t.Errorf("Zustand: %+v", a.svcJobSnapshot())
	}
}

func TestSvcUpdateTargetOnlyFromDetection(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	// die Anfrage nennt ein anderes Ziel als die Karte zeigt: abgewiesen, nichts läuft
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "9.9.9"})
	if err == nil || !strings.Contains(svcErrText(err), "andere Version") {
		t.Fatalf("Ziel aus der Anfrage: %v", err)
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
	// ohne neue Version gibt es nichts zu tun
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Check = svcCheckRes{} })
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n"}); err == nil {
		t.Fatal("ohne Ziel gestartet")
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
}

func TestSvcUpdateMajorNeedsConfirmAndNeverByHook(t *testing.T) {
	a, _, x, src := svcJobEnv(t)
	src.tags["n8nio/n8n"] = []svcTag{{Name: "1.70.0"}, {Name: "2.0.0"}}
	a.svc.checkAt = time.Time{} // die Uhr der Attrappe steht – sonst gilt „gerade erst geprüft“
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it := svcN8N(t, a)
	if it.State != svcStHaupt {
		t.Fatalf("Zustand: %s", it.State)
	}
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: it.Target})
	var nc *svcNeedConfirm
	if !errors.As(err, &nc) || !strings.Contains(nc.Reason, "Hauptversion") {
		t.Fatalf("keine Rückfrage: %v", err)
	}
	// der Haken berührt Hauptversionen nie
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Auto = true })
	a.svcAfterPDHUpdate()
	a.svcAutoRun()
	if len(x.runs) != 0 {
		t.Errorf("Haken hat eine Hauptversion angefasst: %s", x.labels())
	}
}

func TestSvcUpdateBusyLock(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	release, _ := a.lockTryExclusive(lockOS)
	defer release()
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"})
	var lb *lockBusyError
	if !errors.As(err, &lb) || lb.Owner != lockOS {
		t.Fatalf("Sperre: %v", err)
	}
	if len(x.runs) != 0 {
		t.Error("trotz belegter Sperre gelaufen")
	}
	// und umgekehrt hält ein Dienst-Update die Sperre für alle anderen
	release()
	if r, busy := a.lockTryExclusive(lockService); busy != "" {
		t.Fatal(busy)
	} else {
		if _, b2 := a.lockTryExclusive(lockPDH); b2 != lockService {
			t.Errorf("PDH-Update neben Dienst-Update: %q", b2)
		}
		r()
	}
}

func TestSvcUpdateClusterOnlyDisplay(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	haInstalled(t)
	haFakeSocket(t, `{"ok":true,"configured":true,"mode":"duo","self":{"id":"a","role":"aktiv"}}`)
	_, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"})
	if err == nil || !strings.Contains(svcErrText(err), "Verbund") {
		t.Fatalf("im Verbund gestartet: %v", err)
	}
	if err := a.svcAvailableForJob(context.Background()); err == nil {
		t.Error("svcAvailableForJob im Verbund")
	}
	if len(x.runs) != 0 {
		t.Error("im Verbund gelaufen")
	}
	if st := a.svcBuildStatus(context.Background(), false); !st.Cluster {
		t.Error("Status meldet den Verbund nicht")
	}
}

func TestSvcUpdateRefusesUnsafe(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	c := f.cs["pdh-admin-n8n"]
	// Ordner im Systembereich wird nie gesichert oder zurückgespielt
	c.Mounts = append(c.Mounts, svcMount{Type: "bind", Source: "/etc/ssl", Dest: "/x", RW: true})
	x.dirs["/etc/ssl"] = true
	a.svc.statAt = time.Time{}
	if it := svcN8N(t, a); it.Managed || it.CanUpdate {
		t.Errorf("Systemordner: %+v", it)
	}
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: "1.71.0"}); err == nil {
		t.Error("mit Systemordner gestartet")
	}
	c.Mounts = c.Mounts[:1]
	// Volume außerhalb des Standardordners
	c.Mounts[0].Source = "/mnt/x/_data"
	if it := svcN8N(t, a); it.Managed {
		t.Errorf("fremdes Volume: %+v", it)
	}
	c.Mounts[0].Source = "/var/lib/docker/volumes/n8n_data/_data"
	// Projektname beginnt mit „-“
	c.Project = "-evil"
	if it := svcN8N(t, a); it.Managed {
		t.Errorf("Projektname: %+v", it)
	}
	c.Project = "admin"
	// Compose-Datei außerhalb des Arbeitsordners
	c.ConfigFiles = []string{"/etc/passwd"}
	if it := svcN8N(t, a); it.Managed {
		t.Errorf("Datei außerhalb: %+v", it)
	}
	if len(x.runs) != 0 {
		t.Errorf("es lief etwas: %s", x.labels())
	}
}

func TestSvcUpdateImageVariableNotEdited(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	x.files["/srv/admin/docker-compose.yml"] = "services:\n  n8n:\n    image: ${N8N_IMAGE}\n"
	it := svcN8N(t, a)
	if !it.Managed || it.CanUpdate || !strings.Contains(it.NoUpdate, "nicht eindeutig") {
		t.Errorf("Variable: %+v", it)
	}
	if len(it.Steps) == 0 {
		t.Error("ohne Knopf fehlt die Anleitung von Hand")
	}
}

func TestSvcUpdateMovingTagNoFileChange(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].Image = "n8nio/n8n:latest"
	f.localDig = "sha256:" + strings.Repeat("b", 64)
	x.onRun = func(label string, env, argv []string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if label == "up" {
			c := f.cs["pdh-admin-n8n"]
			c.ImageID, c.StartedAt = svcTID("2"), "t1"
		}
	}
	a.svc.checkAt = time.Time{}
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	it := svcN8N(t, a)
	if !it.CanUpdate || !strings.HasPrefix(it.Target, "digest:") {
		t.Fatalf("Ansicht: %+v", it)
	}
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-admin-n8n", Expect: it.Target, Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if x.has("cp-neu") || len(x.staged) != 0 {
		t.Errorf("Compose-Datei geändert: %s", x.labels())
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhDone {
		t.Fatalf("Auftrag: %+v", j)
	}
}

// ── Skript-Dienste (Grafana) ──────────────────────────────────────────────

func svcGrafanaEnv(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeX) {
	t.Helper()
	t.Setenv("PDH_HA_ETC", t.TempDir())
	a, f, src, _ := newSvcAgent(t)
	x := newSvcFakeX()
	a.svcX, a.jobManual = x, true
	a.svcBackupDir = "/var/lib/pdh/svc-backup"
	a.freeSpace = func(string) (int64, bool) { return 100 << 30, true }
	f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.2.0", ImageID: svcTID("1"), Running: true, StartedAt: "t0",
		RestartPolicy: "unless-stopped", HostNet: true, EnvPort: 3000,
		Mounts: []svcMount{{Type: "volume", Name: "pdh_grafana", Source: "/var/lib/docker/volumes/pdh_grafana/_data", Dest: "/var/lib/grafana", RW: true},
			{Type: "bind", Source: "/home/pdh/pdh/grafana/provisioning", Dest: "/etc/grafana/provisioning", RW: false}}}
	x.files["/home/pdh/pdh/scripts/install-grafana.sh"] = "#!/bin/bash"
	src.tags["grafana/grafana-oss"] = []svcTag{{Name: "11.2.0"}, {Name: "11.3.0"}}
	f.httpBody["http://127.0.0.1:3000/grafana/api/health"] = `{"version":"11.3.0"}`
	x.onRun = func(label string, env, argv []string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch label {
		case "rename":
			if argv[2] == "pdh-grafana" {
				c := f.cs["pdh-grafana"]
				delete(f.cs, "pdh-grafana")
				c.Name, c.Running = "pdh-grafana-pdhold", false
				f.cs["pdh-grafana-pdhold"] = c
			} else {
				c := f.cs["pdh-grafana-pdhold"]
				delete(f.cs, "pdh-grafana-pdhold")
				c.Name = "pdh-grafana"
				f.cs["pdh-grafana"] = c
			}
		case "skript":
			if !x.failOn["skript"] {
				f.cs["pdh-grafana"] = &svcContainer{Name: "pdh-grafana", Image: "grafana/grafana-oss:11.3.0", ImageID: svcTID("2"), Running: true, StartedAt: "t1",
					HostNet: true, EnvPort: 3000, Mounts: f.cs["pdh-grafana-pdhold"].Mounts}
			}
		case "neu-entfernen":
			delete(f.cs, "pdh-grafana")
		case "alt-umbenennen":
			c := f.cs["pdh-grafana-pdhold"]
			delete(f.cs, "pdh-grafana-pdhold")
			c.Name = "pdh-grafana"
			f.cs["pdh-grafana"] = c
		case "alt-start":
			f.cs["pdh-grafana"].Running = true
		}
	}
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	return a, f, x
}

func TestSvcUpdateGrafanaOK(t *testing.T) {
	a, _, x := svcGrafanaEnv(t)
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-grafana", Expect: "11.3.0"}); err != nil {
		t.Fatal(err)
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhDone {
		t.Fatalf("Auftrag: %+v", j)
	}
	sk := x.find("skript")
	if len(sk.Env) != 1 || sk.Env[0] != "PDH_GRAFANA_IMAGE=grafana/grafana-oss:11.3.0" || strings.Join(sk.Argv, " ") != "/bin/bash /home/pdh/pdh/scripts/install-grafana.sh" {
		t.Errorf("Skript: %+v", sk)
	}
	// der Container wird nie mit einer frei gebauten Shell-Zeile angefasst
	for _, r := range x.runs {
		if r.Argv[0] == "sh" || r.Argv[0] == "bash" || r.Argv[0] == "/bin/sh" {
			t.Errorf("Shell-Aufruf: %v", r.Argv)
		}
	}
	// nur das Volume wird gesichert, nicht der schreibgeschützte Ordner
	if x.count("tar") != 1 {
		t.Errorf("tar: %d", x.count("tar"))
	}
}

func TestSvcUpdateGrafanaScriptFailsRollsBack(t *testing.T) {
	a, f, x := svcGrafanaEnv(t)
	x.failOn["skript"] = true
	if _, err := a.svcStart(context.Background(), svcUpdateReq{Service: "pdh-grafana", Expect: "11.3.0"}); err != nil {
		t.Fatal(err)
	}
	if j := a.svcJobSnapshot(); j.Phase != svcPhBack {
		t.Fatalf("Auftrag: %+v", j)
	}
	c := f.cs["pdh-grafana"]
	if c == nil || c.ImageID != svcTID("1") || !c.Running {
		t.Fatalf("alter Container nicht zurück: %+v", c)
	}
	if !x.has("daten-zurueck") || !x.has("pin-zurueck") {
		t.Errorf("Rückfall: %s", x.labels())
	}
	if _, bad := a.svcSnapshot().Services["pdh-grafana"].Failed["11.3.0"]; !bad {
		t.Error("Version nicht als gescheitert vermerkt")
	}
}

// Der Rückfall entfernt nie den alten Container, nur den neuen (an der Image-ID erkannt).
func TestSvcRollbackNeverRemovesOldContainer(t *testing.T) {
	a, f, x := svcGrafanaEnv(t)
	j := svcJob{ID: "x", Service: "pdh-grafana", Art: svcArtScript, Script: "grafana", OldImageID: svcTID("1"), OldImage: "grafana/grafana-oss:11.2.0",
		Held: "pdh-grafana-pdhold", Swapped: true, Phase: svcPhChanged, BackupDir: "/var/lib/pdh/svc-backup/pdh-grafana/20261220-010101"}
	// Umbenennen kam nicht zustande: „pdh-grafana“ ist noch der alte Container
	if err := a.svcRollback(context.Background(), &j); err != nil {
		t.Fatal(err)
	}
	if x.has("neu-entfernen") || x.has("alt-umbenennen") {
		t.Errorf("alter Container berührt: %s", x.labels())
	}
	if f.cs["pdh-grafana"] == nil {
		t.Error("alter Container weg")
	}
}

func TestSvcResumeRollsBackOpenJob(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	f.cs["pdh-admin-n8n"].Running = false
	j := svcJob{ID: "r1", Service: "pdh-admin-n8n", Held: "pdh-admin-n8n-pdhold", Art: svcArtCompose, OldImageID: svcTID("1"), OldImage: "n8nio/n8n:1.70.0", Project: "admin",
		ComposeSvc: "n8n", WorkDir: "/srv/admin", Files: []string{"/srv/admin/docker-compose.yml"}, Phase: svcPhChanged, Target: "1.71.0",
		BackupDir: "/var/lib/pdh/svc-backup/pdh-admin-n8n/20261220-010101", StartedAt: a.now()}
	a.svcResumeJob(j)
	if !x.has("alt-start") {
		t.Errorf("nicht zurückgestellt: %s", x.labels())
	}
	if got := a.svcJobSnapshot(); got.Phase != svcPhBack && got.ID != "" {
		t.Errorf("Phase: %+v", got)
	}
	if _, bad := a.svcSnapshot().Services["pdh-admin-n8n"].Failed["1.71.0"]; !bad {
		t.Error("nicht als gescheitert vermerkt")
	}
}

// ── Haken nach dem PDH-Update ─────────────────────────────────────────────

func TestSvcAutoRunAfterPDHUpdate(t *testing.T) {
	a, f, x, _ := svcJobEnv(t)
	// ohne Haken passiert nichts (Vorgabe: aus)
	a.svcAfterPDHUpdate()
	if a.svcSnapshot().AutoPending || len(x.runs) != 0 {
		t.Fatal("ohne Haken wurde etwas vorgemerkt")
	}
	a.svcStateUpdate(func(s *svcState) { a.svcEntryOf(s, "pdh-admin-n8n").Auto = true })
	a.svcAfterPDHUpdate()
	if !a.svcSnapshot().AutoPending {
		t.Fatal("nach dem PDH-Update nicht vorgemerkt")
	}
	a.svcAutoRun()
	e := a.svcSnapshot().Services["pdh-admin-n8n"]
	if e.Last == nil || !e.Last.OK || e.Last.Source != svcSrcAuto || a.svcSnapshot().AutoPending {
		t.Fatalf("Zustand: %+v pending=%v", e.Last, a.svcSnapshot().AutoPending)
	}
	if !f.cs["pdh-admin-n8n"].Running || !x.has("up") {
		t.Errorf("n8n nicht aktualisiert: %s", x.labels())
	}
}

func TestSvcAutoRunErrorOnlyRollsBackThatService(t *testing.T) {
	a, f, x, src := svcJobEnv(t)
	x.failOn["up"] = true
	// zweiter Dienst mit Haken: pgAdmin
	f.cs["pdh-admin-pgadmin"] = &svcContainer{Name: "pdh-admin-pgadmin", Image: "dpage/pgadmin4:8.0", ImageID: svcTID("3"), Running: true, StartedAt: "t0",
		RestartPolicy: "always", Project: "admin", Service: "pgadmin", WorkingDir: "/srv/admin", ConfigFiles: []string{"/srv/admin/docker-compose.yml"},
		Ports: map[int]int{80: 5050}}
	x.files["/srv/admin/docker-compose.yml"] = svcTestCompose + "  pgadmin:\n    image: dpage/pgadmin4:8.0\n"
	src.tags["dpage/pgadmin4"] = []svcTag{{Name: "8.0"}, {Name: "8.1"}}
	a.svcStateUpdate(func(s *svcState) {
		a.svcEntryOf(s, "pdh-admin-n8n").Auto = true
		a.svcEntryOf(s, "pdh-admin-pgadmin").Auto = true
	})
	a.svc.statAt, a.svc.checkAt = time.Time{}, time.Time{}
	if _, err := a.svcCheck(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	a.svc.checkAt = time.Time{}
	a.svcAfterPDHUpdate()
	a.svcAutoRun()
	st := a.svcSnapshot()
	if e := st.Services["pdh-admin-n8n"]; e.Last == nil || e.Last.OK || e.Failed["1.71.0"] == "" {
		t.Errorf("n8n: %+v", e)
	}
	if e := st.Services["pdh-admin-pgadmin"]; e.Last == nil {
		t.Errorf("pgAdmin wurde nach dem Fehler von n8n nicht mehr versucht: %+v", e)
	}
	if st.AutoPending {
		t.Error("Vormerkung bleibt stehen")
	}
}

func TestSvcLockBusyMessageAndShort(t *testing.T) {
	if !strings.Contains(lockBusyMsg(lockService), "Zusatzdienstes") || !lockShort(lockService) {
		t.Error("Sperre „Zusatzdienst-Update“ nicht eingetragen")
	}
}

// ── Compose-Datei ändern (rein) ───────────────────────────────────────────

func TestSvcComposeEdit(t *testing.T) {
	out, ok := svcComposeEdit(svcTestCompose, "n8n", "n8nio/n8n:1.70.0", "n8nio/n8n:1.71.0")
	if !ok || strings.Count(out, "1.71.0") != 1 || !strings.Contains(out, "  other:\n    image: n8nio/n8n:1.70.0\n") {
		t.Errorf("Ergebnis: %q", out)
	}
	cases := map[string]string{
		"Variable":       "services:\n  n8n:\n    image: ${IMG}\n",
		"zwei image":     "services:\n  n8n:\n    image: n8nio/n8n:1.70.0\n    image: n8nio/n8n:1.70.0\n",
		"anderer Dienst": "services:\n  x:\n    image: n8nio/n8n:1.70.0\n",
		"anderer Text":   "services:\n  n8n:\n    image: n8nio/n8n:1.69.0\n",
		"ohne services":  "n8n:\n  image: n8nio/n8n:1.70.0\n",
	}
	for name, c := range cases {
		if _, ok := svcComposeEdit(c, "n8n", "n8nio/n8n:1.70.0", "n8nio/n8n:1.71.0"); ok {
			t.Errorf("%s: wurde geändert", name)
		}
	}
	// Anführungszeichen, Kommentar und Windows-Zeilenenden bleiben erhalten
	in := "services:\r\n  n8n:\r\n    image: \"n8nio/n8n:1.70.0\"  # fest\r\n"
	if out, ok := svcComposeEdit(in, "n8n", "n8nio/n8n:1.70.0", "n8nio/n8n:1.71.0"); !ok || out != "services:\r\n  n8n:\r\n    image: \"n8nio/n8n:1.71.0\"  # fest\r\n" {
		t.Errorf("Anführungszeichen: %q %v", out, ok)
	}
	// ohne Tag angelegt
	if out, ok := svcComposeEdit("services:\n  n8n:\n    image: n8nio/n8n\n", "n8n", "n8nio/n8n", "n8nio/n8n:1.71.0"); !ok || !strings.Contains(out, "image: n8nio/n8n:1.71.0\n") {
		t.Errorf("ohne Tag: %q", out)
	}
}

func TestSvcPickMounts(t *testing.T) {
	dirs := map[string]bool{"/srv/admin/data": true, "/etc/x": true}
	stat := func(p string) (bool, bool) {
		if p == "/var/run/docker.sock" { // ein Socket: gibt es, ist aber kein Ordner
			return true, false
		}
		return dirs[p], dirs[p]
	}
	ms := []svcMount{
		{Type: "volume", Name: "v1", Source: "/var/lib/docker/volumes/v1/_data", RW: true},
		{Type: "bind", Source: "/srv/admin/data", RW: true},
		{Type: "bind", Source: "/srv/admin/ro", RW: false},
		{Type: "bind", Source: "/var/run/docker.sock", RW: true}, // Socket: keine Daten
		{Type: "bind", Source: "/home/pdh/pdh", RW: true},        // Arbeitskopie des PDH
	}
	got, why := svcPickMounts(ms, "/home/pdh/pdh", stat, nil)
	if why != "" || strings.Join(got, ",") != "/srv/admin/data,/var/lib/docker/volumes/v1/_data" {
		t.Errorf("Auswahl: %v %q", got, why)
	}
	if _, why := svcPickMounts([]svcMount{{Type: "bind", Source: "/etc/x", RW: true}}, "", stat, nil); why == "" {
		t.Error("/etc/x wurde nicht abgewiesen")
	}
	if _, why := svcPickMounts([]svcMount{{Type: "bind", Source: "/srv/../etc", RW: true}}, "", stat, nil); why == "" {
		t.Error("unsauberer Pfad nicht abgewiesen")
	}
	if !svcDataPathOK("/var/lib/docker/volumes/v1/_data", "") || svcDataPathOK("/srv", "") || svcDataPathOK("/", "") {
		t.Error("svcDataPathOK")
	}
}

func TestSvcPruneBackupsKeepsTwo(t *testing.T) {
	a, _, x, _ := svcJobEnv(t)
	dir := spath.Join(a.svcBackupBase(), "pdh-admin-n8n")
	x.listing[dir] = []string{"20261201-010101", "20261202-010101", "20261203-010101", "20261204-010101", "readme"}
	a.svcPruneBackups(&svcJob{Service: "pdh-admin-n8n", BackupDir: spath.Join(dir, "20261204-010101")})
	if x.count("sicherung-alt") != 2 {
		t.Errorf("gelöscht: %d (%s)", x.count("sicherung-alt"), x.labels())
	}
}

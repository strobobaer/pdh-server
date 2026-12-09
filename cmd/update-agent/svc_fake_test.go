package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// svcFakeOps: Attrappe für Docker, Systemd und Dateien (kein echtes Docker nötig).
type svcFakeOps struct {
	mu                             sync.Mutex
	cs                             map[string]*svcContainer
	files                          map[string][]byte
	calls                          []string
	failOn                         map[string]error // Schlüssel: Aufrufname, z. B. "Backup", "ComposeUp"
	badUps, ups                    int              // die ersten badUps ComposeUp-Aufrufe liefern einen kranken Dienst
	badImage                       string           // Container mit dieser Zeichenfolge im Image antworten mit 503
	ollamaBad                      bool             // Ollama mit dem neuen Programm ist krank (wird von OllamaInstall gesetzt)
	failInstall                    bool
	ollamaVer, installVer, origVer string
	swapped                        bool
	ollama                         svcOllama
	httpBody                       map[string]string
	localDig                       string
	ollamaUp                       bool
	exec                           map[string]string
	freeBytes                      int64
	restoredAt                     []string
	unsaved                        []string          // Einhängungen, die sich nicht sichern lassen
	untrusted                      string            // Grund, warum die Compose-Dateien nicht vertrauenswürdig sind
	deps                           []string          // Abhängigkeiten (Datenbanken, gemeinsame Volumes)
	cfgRest                        string            // „Rest“ der wirksamen Konfiguration
	ids                            map[string]string // Image-Name → ID
	labels                         map[string]string // Image-Name/ID → Hersteller-Label der Version
	wrongID                        string            // ComposeUp startet mit dieser (falschen) Image-ID
	cfgRest2                       string            // „Rest“ der Konfiguration nach dem Schreiben der Datei
	wrote                          bool
	unitActive                     bool
}

func newSvcFake() *svcFakeOps {
	return &svcFakeOps{cs: map[string]*svcContainer{}, files: map[string][]byte{}, failOn: map[string]error{}, httpBody: map[string]string{},
		exec: map[string]string{}, freeBytes: 100 << 30, ollamaUp: true, ids: map[string]string{}, labels: map[string]string{}}
}

func (f *svcFakeOps) rec(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	return f.failOn[strings.SplitN(name, " ", 2)[0]]
}

func (f *svcFakeOps) called(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *svcFakeOps) Containers(context.Context) ([]svcContainer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []svcContainer
	for _, c := range f.cs {
		out = append(out, *c)
	}
	return out, nil
}

func (f *svcFakeOps) Inspect(_ context.Context, name string) (svcContainer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.cs[name]
	if !ok {
		return svcContainer{}, errors.New("nicht gefunden")
	}
	return *c, nil
}
func (f *svcFakeOps) LocalDigest(context.Context, string) (string, error) { return f.localDig, nil }
func (f *svcFakeOps) Pull(_ context.Context, ref string) error            { return f.rec("Pull " + ref) }
func (f *svcFakeOps) TagImage(_ context.Context, id, ref string) error {
	if err := f.rec("TagImage " + id + " " + ref); err != nil {
		return err
	}
	src := id
	if !strings.HasPrefix(id, "sha256:") { // ein Name: die ID dahinter
		src = f.idOf(id)
	}
	f.mu.Lock()
	f.ids[ref] = src
	f.mu.Unlock()
	return nil
}
func (f *svcFakeOps) Stop(_ context.Context, n string) error {
	if err := f.rec("Stop " + n); err != nil {
		return err
	}
	f.mu.Lock()
	if c := f.cs[n]; c != nil {
		c.Running = false
	}
	f.mu.Unlock()
	return nil
}
func (f *svcFakeOps) Start(_ context.Context, n string) error {
	if err := f.rec("Start " + n); err != nil {
		return err
	}
	f.mu.Lock()
	if c := f.cs[n]; c != nil {
		c.Running = true
	}
	f.mu.Unlock()
	return nil
}
func (f *svcFakeOps) Exec(_ context.Context, n string, args ...string) (string, error) {
	return f.exec[n], f.rec("Exec " + n)
}
func (f *svcFakeOps) Unsaved(context.Context, []svcMount) ([]string, error) {
	return f.unsaved, f.rec("Unsaved")
}
func (f *svcFakeOps) Backup(_ context.Context, dir string, _ []svcMount) ([]string, error) {
	return f.unsaved, f.rec("Backup " + dir)
}
func (f *svcFakeOps) Untag(_ context.Context, ref string) error {
	if err := f.rec("Untag " + ref); err != nil {
		return err
	}
	f.mu.Lock()
	delete(f.ids, ref)
	f.mu.Unlock()
	return nil
}
func (f *svcFakeOps) ImageVersion(_ context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.labels[id], nil
}
func (f *svcFakeOps) Build(_ context.Context, _, version, digest, tag string) (string, error) {
	if err := f.rec("Build " + version + " " + digest + " " + tag); err != nil {
		return "", err
	}
	f.mu.Lock()
	f.ids[tag] = svcTID("3")
	f.mu.Unlock()
	return svcTID("3"), nil
}
func (f *svcFakeOps) UnitActive(_ context.Context, unit string) (bool, error) {
	_ = f.rec("UnitActive " + unit)
	return f.unitActive, nil
}
func (f *svcFakeOps) EnvSave(_ context.Context, dir, key string) error {
	return f.rec("EnvSave " + dir + " " + key)
}
func (f *svcFakeOps) EnvRestore(_ context.Context, dir, key string) error {
	return f.rec("EnvRestore " + dir + " " + key)
}
func (f *svcFakeOps) OllamaBackup(_ context.Context, dir, _ string) (string, error) {
	return strings.Repeat("b", 64), f.rec("OllamaBackup " + dir)
}
func (f *svcFakeOps) OllamaInstall(_ context.Context, a, _, sha string) error {
	if err := f.rec("OllamaInstall " + a + " " + sha); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(a, "ollama-prog") { // Rückfall
		f.ollamaBad, f.ollamaVer = false, f.origVer
	} else {
		f.ollamaBad, f.ollamaVer = f.failInstall, f.installVer
	}
	f.swapped = true
	return nil
}
func (f *svcFakeOps) idOf(ref string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.ids[ref]; ok {
		return id
	}
	if strings.Contains(ref, "@") {
		return svcTID("2")
	}
	return svcTID("1")
}
func (f *svcFakeOps) ImageID(_ context.Context, ref string) (string, error) {
	return f.idOf(ref), f.rec("ImageID " + ref)
}
func (f *svcFakeOps) ImageLabel(_ context.Context, ref, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.labels[ref], nil
}

func (f *svcFakeOps) RunScript(_ context.Context, _ string, env map[string]string) (string, error) {
	if env["PDH_SVC_SCRIPT"] == "" { // Anhalten der transienten Einheit
		_ = f.rec("UnitStop " + env["PDH_SVC_UNIT"])
		return "", nil
	}
	if err := f.rec("RunScript " + env["PDH_SVC_SCRIPT"] + " " + env["PDH_GRAFANA_IMAGE"] + env["PDH_CODESERVER_VERSION"]); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ups++
	for _, c := range f.cs {
		c.Running = true
		if w := env["PDH_SVC_WANT_ID"]; w != "" {
			c.ImageID = w
		}
		if env["PDH_GRAFANA_IMAGE"] != "" {
			c.Image = env["PDH_GRAFANA_IMAGE"]
			if id, ok := f.ids[c.Image]; ok {
				c.ImageID = id
			}
		}
	}
	f.swapped = true
	return "", nil
}
func (f *svcFakeOps) HTTPGet(_ context.Context, u string) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(u, "11434") {
		if !f.ollamaUp {
			return 0, "", errors.New("down")
		}
		return 200, `{"version":"` + f.ollamaVer + `"}`, nil
	}
	if f.badUps > 0 && f.ups <= f.badUps {
		return 503, "", nil
	}
	if f.badImage != "" {
		for _, c := range f.cs {
			if c.Running && strings.Contains(c.Image, f.badImage) {
				return 503, "", nil
			}
		}
	}
	if b, ok := f.httpBody[u]; ok {
		return 200, b, nil
	}
	return 200, "{}", nil
}
func (f *svcFakeOps) FreeSpace(string) (int64, bool) { return f.freeBytes, true }
func (f *svcFakeOps) Ollama(context.Context) (svcOllama, error) {
	return f.ollama, nil
}
func (f *svcFakeOps) Systemctl(_ context.Context, args ...string) (string, error) {
	if err := f.rec("Systemctl " + strings.Join(args, " ")); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch args[0] {
	case "stop":
		f.ollamaUp, f.ollama.Active = false, false
	case "start", "restart":
		f.ollamaUp, f.ollama.Active = true, true
		if f.ollamaBad {
			f.ollamaUp = false
		}
	case "is-active":
		if f.ollama.Active {
			return "active\n", nil
		}
		return "inactive\n", nil
	}
	return "", nil
}

// svcFakeSrc: Attrappe für Registry und GitHub.
type svcFakeSrc struct {
	mu       sync.Mutex
	tags     map[string][]svcTag
	digests  map[string]string
	releases []svcRelease
	err      error
	calls    int
	dlErr    error
}

func (s *svcFakeSrc) Tags(_ context.Context, ref svcImageRef) ([]svcTag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.tags[ref.Repo], nil
}
func (s *svcFakeSrc) ManifestDigest(_ context.Context, ref svcImageRef) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return "", s.err
	}
	if d, ok := s.digests[ref.Repo+":"+ref.Tag]; ok {
		return d, nil
	}
	return "sha256:" + strings.Repeat("a", 64), nil // fester Tag ohne eigene Angabe: ein beliebiger Digest
}
func (s *svcFakeSrc) OllamaReleases(context.Context, string) ([]svcRelease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.releases, s.err
}
func (s *svcFakeSrc) Download(_ context.Context, _, _, _ string) error { return s.dlErr }

// newSvcAgent: Agent im systemd-Betrieb mit Attrappen, Zustand im Testordner, Zeit von Hand.
func newSvcAgent(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeSrc, *time.Time) {
	t.Helper()
	t.Setenv("PDH_DR_STATE_DIR", t.TempDir())
	now := time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)
	f, src := newSvcFake(), &svcFakeSrc{tags: map[string][]svcTag{}, digests: map[string]string{}}
	a := &updateAgent{mode: "systemd", project: "pdh-server", repoDir: "/home/pdh/pdh", svcOps: f, svcSrc: src, svcSync: true,
		svcGoArch: "amd64", svcBackupDir: "/var/lib/pdh/svc-backup", svcCacheDir: "/var/cache/pdh-updater/svc"}
	a.clock = func() time.Time { return now }
	a.sleep = func(time.Duration) {}
	return a, f, src, &now
}

func (f *svcFakeOps) addCompose(name, service, image string) {
	f.cs[name] = &svcContainer{Name: name, Image: image, ImageID: svcTID("1"), Running: true, StartedAt: "t0", RestartPolicy: "always",
		Project: "admin", Service: service, WorkingDir: "/srv/admin", ConfigFiles: []string{"/srv/admin/docker-compose.yml"},
		Ports: map[int]int{5678: 5678}, Mounts: []svcMount{{Type: "volume", Name: "n8n_data", Source: "/var/lib/docker/volumes/n8n_data/_data", Dest: "/home/node/.n8n", RW: true}}}
}

// svcTID: eine gültige Image-Kennung (sha256 + 64 Hexzeichen) aus einem Zeichen.
func svcTID(c string) string { return "sha256:" + strings.Repeat(c, 64) }

package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// svcFakeOps: Attrappe für Docker und Systemd (kein echtes Docker nötig). Sie kann nur lesen – so wie der Agent.
type svcFakeOps struct {
	mu       sync.Mutex
	cs       map[string]*svcContainer
	calls    []string
	localDig string // Antwort von LocalDigest
	ollama   svcOllama
	ollamaV  string
	labels   map[string]string // Image-ID → Version (ImageVersion)
	httpBody map[string]string
	dlist    []string // Aufrufe von LocalDigest (Argumente)
	pkgs     map[string]string // Containername → Version aus der package.json
	built    map[string][2]string // Image-ID → Compose-Projekt, -Dienst
}

func (f *svcFakeOps) ImageBuiltBy(_ context.Context, id string) (string, string, error) {
	f.rec("ImageBuiltBy " + id)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.built[id][0], f.built[id][1], nil
}

func (f *svcFakeOps) CodeServerPackage(_ context.Context, name string) (string, error) {
	f.rec("CodeServerPackage " + name)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pkgs[name], nil
}

func newSvcFake() *svcFakeOps {
	return &svcFakeOps{cs: map[string]*svcContainer{}, labels: map[string]string{}, httpBody: map[string]string{}}
}

func (f *svcFakeOps) rec(name string) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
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

func (f *svcFakeOps) LocalDigest(_ context.Context, ref string, _ svcImageRef) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dlist = append(f.dlist, ref)
	return f.localDig, nil
}

func (f *svcFakeOps) ImageVersion(_ context.Context, id string) (string, error) {
	f.rec("ImageVersion " + id)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.labels[id], nil
}

func (f *svcFakeOps) HTTPGet(_ context.Context, u string) (int, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.httpBody[u]; ok {
		return 200, b, nil
	}
	if strings.Contains(u, "11434") && f.ollamaV != "" {
		return 200, `{"version":"` + f.ollamaV + `"}`, nil
	}
	return 0, "", errors.New("down")
}

func (f *svcFakeOps) Ollama(context.Context) (svcOllama, error) { return f.ollama, nil }

// svcFakeSrc: Attrappe für Registry und GitHub.
type svcFakeSrc struct {
	mu       sync.Mutex
	tags     map[string][]svcTag
	digests  map[string]string
	releases []svcRelease
	err      error
	calls    int
	partial  bool // Tags liefern „gekürzt“
}

func (s *svcFakeSrc) Tags(_ context.Context, ref svcImageRef) ([]svcTag, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, false, s.err
	}
	return s.tags[ref.Repo], !s.partial, nil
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
	return "sha256:" + strings.Repeat("a", 64), nil
}

func (s *svcFakeSrc) OllamaReleases(context.Context, string) ([]svcRelease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.releases, s.err
}

// newSvcAgent: Agent im systemd-Betrieb mit Attrappen, Zustand im Testordner, Zeit von Hand.
func newSvcAgent(t *testing.T) (*updateAgent, *svcFakeOps, *svcFakeSrc, *time.Time) {
	t.Helper()
	t.Setenv("PDH_DR_STATE_DIR", t.TempDir())
	now := time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)
	f, src := newSvcFake(), &svcFakeSrc{tags: map[string][]svcTag{}, digests: map[string]string{}}
	a := &updateAgent{mode: "systemd", project: "pdh-server", repoDir: "/home/pdh/pdh", svcOps: f, svcSrc: src, svcGoArch: "amd64"}
	a.svc.bgChecking.Store(true) // kein Hintergrundlauf in Tests: die Prüfung stößt der Test selbst an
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

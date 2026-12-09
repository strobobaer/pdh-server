package main

// Zusatzdienste: die echte Fassung von svcOps – nur Lesen. Jeder Befehl läuft im Host-Namensraum (a.hostCommandEnv),
// Namen und Pfade gehen nur über die Umgebung ins Skript (nie als Teil des Skripttextes). Ausgaben von „docker
// inspect“ werden nur auf die nötigen Felder reduziert; Umgebungsvariablen der Container (Kennwörter) werden nie
// gespeichert oder protokolliert.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type svcShell struct{ a *updateAgent }

func (s svcShell) cmd(ctx context.Context, script string, env map[string]string, stdin []byte) *exec.Cmd {
	cmd := s.a.hostCommandEnv(ctx, false, script, env)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	return cmd
}

// svcOutErr: ein Befehl auf dem Rechner ist gescheitert. Weder nach außen noch ins Journal geht die Rohausgabe – im
// Journal steht nur ein fester Text mit dem Exit-Code (svcErrText).
type svcOutErr struct{}

func (*svcOutErr) Error() string { return "Befehl fehlgeschlagen" }

var svcSecretRe = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|secret|token|key|pass)[A-Za-z0-9_.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)

// svcMask ersetzt Werte hinter Namen wie PASSWORD, SECRET, TOKEN, KEY, PASS durch ***.
func svcMask(s string) string { return svcSecretRe.ReplaceAllString(s, "${1}***") }

// out führt das Skript aus und liefert stdout. Bei einem Fehler kommt nur *svcOutErr zurück; ins Journal gehen ein
// fester Text und der Exit-Code – nie die Fehlerausgabe (sie kann Namen, Pfade oder Zugangsdaten enthalten).
func (s svcShell) out(ctx context.Context, script string, env map[string]string, stdin []byte) (string, error) {
	cmd := s.cmd(ctx, script, env, stdin)
	cmd.Stderr = io.Discard
	b, err := cmd.Output()
	if err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		log.Printf("zusatzdienste: Befehl auf dem Rechner fehlgeschlagen (Exit-Code %d)", code)
		return string(b), &svcOutErr{}
	}
	return string(b), nil
}

type svcRawInspect struct {
	Name  string `json:"Name"`
	Image string `json:"Image"`
	State struct {
		Running    bool   `json:"Running"`
		Restarting bool   `json:"Restarting"`
		StartedAt  string `json:"StartedAt"`
		Health     *struct {
			Status string `json:"Status"`
		} `json:"Health"`
	} `json:"State"`
	RestartCount int `json:"RestartCount"`
	Config       struct {
		Image  string            `json:"Image"`
		Env    []string          `json:"Env"`
		Cmd    []string          `json:"Cmd"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode   string `json:"NetworkMode"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
	} `json:"NetworkSettings"`
}

func svcFromRaw(r svcRawInspect) svcContainer {
	c := svcContainer{Name: strings.TrimPrefix(r.Name, "/"), Image: r.Config.Image, ImageID: r.Image,
		Running: r.State.Running, Restarting: r.State.Restarting, StartedAt: r.State.StartedAt, Restarts: r.RestartCount,
		RestartPolicy: r.HostConfig.RestartPolicy.Name, HostNet: r.HostConfig.NetworkMode == "host", Cmd: r.Config.Cmd,
		Ports: map[int]int{}}
	if r.State.Health != nil {
		c.Health = r.State.Health.Status
	}
	for _, e := range r.Config.Env { // nur der Port von Grafana, nie ein anderer Wert
		if v, ok := strings.CutPrefix(e, "GF_SERVER_HTTP_PORT="); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 && n < 65536 {
				c.EnvPort = n
			}
		}
	}
	l := r.Config.Labels
	c.Project, c.Service = l["com.docker.compose.project"], l["com.docker.compose.service"]
	c.WorkingDir = l["com.docker.compose.project.working_dir"]
	if cf := l["com.docker.compose.project.config_files"]; cf != "" {
		for _, f := range strings.Split(cf, ",") {
			if f = strings.TrimSpace(f); f != "" {
				c.ConfigFiles = append(c.ConfigFiles, f)
			}
		}
	}
	for _, m := range r.Mounts {
		c.Mounts = append(c.Mounts, svcMount{Type: m.Type, Name: m.Name, Source: m.Source, Dest: m.Destination, RW: m.RW})
	}
	for k, v := range r.NetworkSettings.Ports {
		cp, _, _ := strings.Cut(k, "/")
		cpn, err := strconv.Atoi(cp)
		if err != nil || len(v) == 0 {
			continue
		}
		if hp, err := strconv.Atoi(v[0].HostPort); err == nil && hp > 0 {
			c.Ports[cpn] = hp
		}
	}
	return c
}

func svcParseInspect(b []byte) ([]svcContainer, error) {
	var raw []svcRawInspect
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, svcFixed("Die Ausgabe von docker inspect ist nicht lesbar")
	}
	out := make([]svcContainer, 0, len(raw))
	for _, r := range raw {
		out = append(out, svcFromRaw(r))
	}
	return out, nil
}

func (s svcShell) Containers(ctx context.Context) ([]svcContainer, error) {
	out, err := s.out(ctx, `ids=$(docker ps -aq 2>/dev/null) || exit 1
if [ -z "$ids" ]; then echo "[]"; else docker inspect $ids; fi`, nil, nil)
	if err != nil {
		return nil, err
	}
	return svcParseInspect([]byte(out))
}

// LocalDigest: der Registry-Digest des lokalen Images – ref ist ein Name oder (bevorzugt) die ID des laufenden Images.
// Es zählt nur der Eintrag des Repositorys repo (ein Image kann mehrere RepoDigests aus verschiedenen Repositories haben).
func (s svcShell) LocalDigest(ctx context.Context, ref string, repo svcImageRef) (string, error) {
	out, err := s.out(ctx, `docker image inspect --format '{{json .RepoDigests}}' -- "$SVC_REF"`, map[string]string{"SVC_REF": ref}, nil)
	if err != nil {
		return "", err
	}
	var ds []string
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &ds) != nil {
		return "", nil
	}
	return svcDigestFor(ds, repo), nil
}

// svcDigestFor: der sha256-Digest des Eintrags „<repo>@sha256:…“ aus RepoDigests; "" = keiner für dieses Repository.
func svcDigestFor(repoDigests []string, want svcImageRef) string {
	for _, d := range repoDigests {
		name, dg, ok := strings.Cut(d, "@")
		if !ok || !strings.HasPrefix(dg, "sha256:") {
			continue
		}
		r, ok := svcParseImage(name + ":x")
		if ok && r.Registry == want.Registry && r.Repo == want.Repo {
			return dg
		}
	}
	return ""
}

var svcImageIDRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ImageVersion: die Version eines code-server-Images aus seinen Labels (org.opencontainers.image.version, sonst
// version) – nur „docker image inspect“; es wird kein Container gestartet und keiner befragt. "" = nicht angegeben.
func (s svcShell) ImageVersion(ctx context.Context, imageID string) (string, error) {
	if !svcImageIDRe.MatchString(imageID) {
		return "", svcFixed("Ungültige Image-Kennung")
	}
	out, err := s.out(ctx, `docker image inspect --format '{{json .Config.Labels}}' -- "$SVC_ID"`, map[string]string{"SVC_ID": imageID}, nil)
	if err != nil {
		return "", err
	}
	var l map[string]string
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &l) != nil {
		return "", nil
	}
	return svcFirstVersion(firstNonEmptyStr(l["org.opencontainers.image.version"], l["version"])), nil
}

func (s svcShell) HTTPGet(ctx context.Context, url string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", err
	}
	cl := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, string(b), nil
}

// Ollama liest, ob Ollama als Programm mit Systemd-Einheit vorhanden ist, ob es läuft und auf welchem Port (nur aus
// der Umgebung der Einheit). Das Programm selbst wird NIE gestartet – der Agent läuft als root, die Version fragt der
// Aufrufer bei der laufenden Instanz ab (GET /api/version).
func (s svcShell) Ollama(ctx context.Context) (svcOllama, error) {
	out, err := s.out(ctx, `LS=$(systemctl show ollama -p LoadState --value 2>/dev/null || true)
EX=$(systemctl show ollama -p ExecStart --value 2>/dev/null | sed -n 's/^{ path=\([^ ;]*\) .*/\1/p' | head -n 1)
case "$(basename -- "${EX:-x}")" in ollama) BIN="$EX" ;; *) BIN=$(command -v ollama 2>/dev/null || true) ;; esac
ACT=$(systemctl is-active ollama 2>/dev/null || true)
echo "$LS|$BIN|$ACT"
systemctl show ollama -p Environment --value 2>/dev/null | head -c 4096
exit 0`, nil, nil)
	if err != nil {
		return svcOllama{}, err
	}
	return svcParseOllama(out), nil
}

var svcOllamaHostRe = regexp.MustCompile(`(?:^|\s)OLLAMA_HOST=("[^"]*"|'[^']*'|\S+)`)

// svcOllamaPort: der Port aus OLLAMA_HOST in der Umgebung der Einheit („127.0.0.1:11500“, „:11500“, „11500“, „[::]:11500“,
// „http://host:11500“); 0 = nicht gesetzt oder nicht lesbar (dann gilt 11434).
func svcOllamaPort(env string) int {
	m := svcOllamaHostRe.FindStringSubmatch(env)
	if m == nil {
		return 0
	}
	h := strings.Trim(m[1], `"'`)
	h = strings.TrimPrefix(strings.TrimPrefix(h, "http://"), "https://")
	if i := strings.IndexAny(h, "/?"); i >= 0 {
		h = h[:i]
	}
	if j := strings.LastIndex(h, ":"); j >= 0 && !strings.HasSuffix(h, "]") {
		h = h[j+1:]
	}
	n, err := strconv.Atoi(h)
	if err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
}

// svcParseOllama wertet die Ausgabe von Ollama() aus. Die Version steht nie darin (siehe Ollama).
func svcParseOllama(out string) svcOllama {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) == 0 {
		return svcOllama{}
	}
	f := strings.Split(strings.TrimSpace(lines[0]), "|")
	if len(f) < 3 || f[0] != "loaded" || f[1] == "" || path.Base(f[1]) != "ollama" {
		return svcOllama{}
	}
	o := svcOllama{Present: true, Active: f[2] == "active"}
	o.Port = svcOllamaPort(strings.Join(lines[1:], " "))
	return o
}

var svcSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

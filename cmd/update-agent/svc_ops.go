package main

// Zusatzdienste: die echte Fassung von svcOps – nur Lesen. Jeder Befehl läuft im Host-Namensraum (a.hostCommandEnv),
// Namen und Pfade gehen nur über die Umgebung ins Skript (nie als Teil des Skripttextes). Ausgaben von „docker
// inspect“ werden nur auf die nötigen Felder reduziert; Umgebungsvariablen der Container (Kennwörter) werden nie
// gespeichert oder protokolliert.

import (
	"bytes"
	"context"
	"encoding/json"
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

// svcOutErr: ein Befehl auf dem Rechner ist gescheitert. Die Rohausgabe steht nur (maskiert) im Journal des Agenten;
// nach außen geht nie ihr Wortlaut (svcErrText).
type svcOutErr struct{}

func (*svcOutErr) Error() string { return "Befehl fehlgeschlagen" }

var svcSecretRe = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|secret|token|key|pass)[A-Za-z0-9_.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)

// svcMask ersetzt Werte hinter Namen wie PASSWORD, SECRET, TOKEN, KEY, PASS durch ***.
func svcMask(s string) string { return svcSecretRe.ReplaceAllString(s, "${1}***") }

// out führt das Skript aus und liefert stdout. Bei einem Fehler kommt nur *svcOutErr zurück; die letzten Zeilen der
// Fehlerausgabe gehen maskiert ins Journal.
func (s svcShell) out(ctx context.Context, script string, env map[string]string, stdin []byte) (string, error) {
	cmd := s.cmd(ctx, script, env, stdin)
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		msg := osLastLines(stderr.String(), 3)
		if msg == "" {
			msg = err.Error()
		}
		log.Printf("zusatzdienste: Befehl fehlgeschlagen: %s", svcMask(msg))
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
func (s svcShell) LocalDigest(ctx context.Context, ref string) (string, error) {
	out, err := s.out(ctx, `docker image inspect --format '{{json .RepoDigests}}' "$SVC_REF"`, map[string]string{"SVC_REF": ref}, nil)
	if err != nil {
		return "", err
	}
	var ds []string
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &ds) != nil {
		return "", nil
	}
	for _, d := range ds {
		if _, dg, ok := strings.Cut(d, "@"); ok && strings.HasPrefix(dg, "sha256:") {
			return dg, nil
		}
	}
	return "", nil
}

func (s svcShell) Exec(ctx context.Context, name string, args ...string) (string, error) {
	if !svcNameRe.MatchString(name) {
		return "", svcFixed("Ungültiger Containername")
	}
	return s.out(ctx, `mapfile -t a <<<"$SVC_ARGS"; docker exec "$SVC_NAME" "${a[@]}"`, map[string]string{"SVC_NAME": name, "SVC_ARGS": strings.Join(args, "\n")}, nil)
}

var svcImageIDRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ImageVersion: die Version, die ein code-server-Image meldet – auch wenn der Dienst gestoppt ist (kurzer Lauf ohne
// Netz, der Container wird sofort wieder entfernt). Nur für Image-IDs.
func (s svcShell) ImageVersion(ctx context.Context, imageID string) (string, error) {
	if !svcImageIDRe.MatchString(imageID) {
		return "", svcFixed("Ungültige Image-Kennung")
	}
	out, err := s.out(ctx, `timeout 120 docker run --rm --network none --entrypoint code-server "$SVC_ID" --version`, map[string]string{"SVC_ID": imageID}, nil)
	return strings.TrimSpace(out), err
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

// Ollama liest, ob Ollama als Programm mit Systemd-Einheit vorhanden ist. Das Programm kommt aus ExecStart der Einheit
// (das ist, was wirklich läuft); nur wenn dort nichts Brauchbares steht, gilt „command -v ollama“.
func (s svcShell) Ollama(ctx context.Context) (svcOllama, error) {
	out, err := s.out(ctx, `LS=$(systemctl show ollama -p LoadState --value 2>/dev/null || true)
EX=$(systemctl show ollama -p ExecStart --value 2>/dev/null | sed -n 's/^{ path=\([^ ;]*\) .*/\1/p' | head -n 1)
case "$(basename -- "${EX:-x}")" in ollama) BIN="$EX" ;; *) BIN=$(command -v ollama 2>/dev/null || true) ;; esac
ACT=$(systemctl is-active ollama 2>/dev/null || true)
echo "$LS|$BIN|$ACT"
if [ -n "$BIN" ]; then timeout 10 "$BIN" --version 2>&1 | head -n 3; fi
exit 0`, nil, nil)
	if err != nil {
		return svcOllama{}, err
	}
	return svcParseOllama(out), nil
}

// svcParseOllama wertet die Ausgabe von Ollama() aus.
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
	rest := strings.Join(lines[1:], "\n")
	if i := strings.Index(rest, "version is "); i >= 0 {
		o.Version = svcFirstVersion(rest[i:])
	} else {
		o.Version = svcFirstVersion(rest)
	}
	return o
}

var svcSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

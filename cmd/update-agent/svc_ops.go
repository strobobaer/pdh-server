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

var svcSecretRe = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|secret|token|key|pass|community)[A-Za-z0-9_.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)

// svcMask ersetzt Werte hinter Namen wie PASSWORD, SECRET, TOKEN, KEY, PASS durch ***.
func svcMask(s string) string { return svcSecretRe.ReplaceAllString(s, "${1}***") }

// out führt das Skript aus und liefert stdout. Bei einem Fehler kommt nur *svcOutErr zurück; ins Journal gehen ein
// fester Text und der Exit-Code – nie die Fehlerausgabe (sie kann Namen, Pfade oder Zugangsdaten enthalten).
func (s svcShell) out(ctx context.Context, script string, env map[string]string, stdin []byte) (string, error) {
	cmd := s.cmd(ctx, script, env, stdin)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 5 * time.Second // ein Kindprozess, der die Ausgabe offen hält, blockiert nicht endlos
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
	ID    string `json:"Id"`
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
		NetworkMode   string   `json:"NetworkMode"`
		ExtraHosts    []string `json:"ExtraHosts"`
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
	c := svcContainer{ID: r.ID, Name: strings.TrimPrefix(r.Name, "/"), Image: r.Config.Image, ImageID: r.Image,
		Running: r.State.Running, Restarting: r.State.Restarting, StartedAt: r.State.StartedAt, Restarts: r.RestartCount,
		RestartPolicy: r.HostConfig.RestartPolicy.Name, HostNet: r.HostConfig.NetworkMode == "host", Cmd: r.Config.Cmd,
		Ports: map[int]int{}}
	if r.State.Health != nil {
		c.Health = r.State.Health.Status
	}
	dbEnv := map[string]string{}
	for _, e := range r.Config.Env { // nur der Port von Grafana und ob eine externe Datenbank gemeint ist, nie ein Wert
		if v, ok := strings.CutPrefix(e, "GF_SERVER_HTTP_PORT="); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 && n < 65536 {
				c.EnvPort = n
			}
		}
		if svcEnvExtDB(e) {
			c.ExtDB = true
		}
		if k, v, ok := strings.Cut(e, "="); ok && strings.HasPrefix(k, "DB_") && k != "DB_POSTGRESDB_PASSWORD" {
			dbEnv[k] = v // nie das Kennwort
		}
	}
	if c.ExtDB && svcIsN8NImage(c.Image) {
		if db, user, port, ok := svcLocalPG(dbEnv, c.HostNet, r.HostConfig.ExtraHosts); ok {
			c.ExtDB, c.PgDB, c.PgUser, c.PgPort = false, db, user, port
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
// Nennt das Image mehrere verschiedene Digests desselben Repositorys, ist der Stand nicht eindeutig: "".
func svcDigestFor(repoDigests []string, want svcImageRef) string {
	found := ""
	for _, d := range repoDigests {
		name, dg, ok := strings.Cut(d, "@")
		if !ok || !strings.HasPrefix(dg, "sha256:") {
			continue
		}
		r, ok := svcParseImage(name + ":x")
		if ok && r.Registry == want.Registry && r.Repo == want.Repo {
			if found != "" && found != dg {
				return ""
			}
			found = dg
		}
	}
	return found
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

// CodeServerPackage liest /usr/lib/code-server/package.json aus dem Container, ohne etwas darin auszuführen. Die Datei
// stammt aus dem Container und gilt als fremd: Länge begrenzt, nur Name und Version werden ausgewertet.
func (s svcShell) CodeServerPackage(ctx context.Context, name string) (string, error) {
	if !svcNameRe.MatchString(name) {
		return "", svcFixed("Ungültiger Containername")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := s.out(cctx, `timeout -s KILL 12 docker cp "$SVC_C:/usr/lib/code-server/package.json" - 2>/dev/null | tar -xOf - 2>/dev/null | head -c 65536`, map[string]string{"SVC_C": name}, nil)
	if err != nil {
		return "", err
	}
	return svcParseCodeServerPackage(out), nil
}

// svcParseCodeServerPackage: Version nur, wenn die Datei wirklich die von code-server ist.
func svcParseCodeServerPackage(s string) string {
	var p struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(s)), &p) != nil || p.Name != "code-server" || !svcVerStrictRe.MatchString(p.Version) {
		return ""
	}
	return p.Version
}

// ImageBuiltBy: Compose-Projekt und -Dienst, mit denen das Image gebaut wurde – nur selbst gebaute Images tragen diese
// Labels am Image (geladene Images nicht).
func (s svcShell) ImageBuiltBy(ctx context.Context, imageID string) (string, string, error) {
	if !svcImageIDRe.MatchString(imageID) {
		return "", "", svcFixed("Ungültige Image-Kennung")
	}
	out, err := s.out(ctx, `docker image inspect --format '{{json .Config.Labels}}' -- "$SVC_ID"`, map[string]string{"SVC_ID": imageID}, nil)
	if err != nil {
		return "", "", err
	}
	var l map[string]string
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &l) != nil {
		return "", "", nil
	}
	return l["com.docker.compose.project"], l["com.docker.compose.service"], nil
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

// Ollama liest, ob Ollama als Programm mit Systemd-Einheit vorhanden ist, ob es läuft. Das Programm selbst wird NIE gestartet – der Agent läuft als root, die Version fragt der
// Aufrufer bei der laufenden Instanz ab (GET /api/version).
func (s svcShell) Ollama(ctx context.Context) (svcOllama, error) {
	out, err := s.out(ctx, `LS=$(systemctl show ollama -p LoadState --value 2>/dev/null || true)
EX=$(systemctl show ollama -p ExecStart --value 2>/dev/null | sed -n 's/^{ path=\([^ ;]*\) .*/\1/p' | head -n 1)
case "$(basename -- "${EX:-x}")" in ollama) BIN="$EX" ;; *) BIN=$(command -v ollama 2>/dev/null || true) ;; esac
ACT=$(systemctl is-active ollama 2>/dev/null || true)
echo "$LS|$BIN|$ACT"
exit 0`, nil, nil)
	if err != nil {
		return svcOllama{}, err
	}
	return svcParseOllama(out), nil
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
	return o
}

var svcSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

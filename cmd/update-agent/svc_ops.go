package main

// Updates der Zusatzdienste: die echte Fassung von svcOps. Jeder Befehl läuft im Host-Namensraum (a.hostCommandEnv),
// Namen und Pfade gehen nur über die Umgebung ins Skript (nie als Teil des Skripttextes). Ausgaben von „docker
// inspect“ werden nur auf die nötigen Felder reduziert; Umgebungsvariablen der Container (Kennwörter) werden nie
// gespeichert oder protokolliert.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path"
	"path/filepath"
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

// out führt das Skript aus und liefert stdout; bei Fehler die letzten Zeilen der Fehlerausgabe (ohne Umgebung).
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
		return string(b), errors.New(msg)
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
		return nil, errors.New("Die Ausgabe von docker inspect ist nicht lesbar")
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

func (s svcShell) Inspect(ctx context.Context, name string) (svcContainer, error) {
	if !svcNameRe.MatchString(name) {
		return svcContainer{}, errors.New("Ungültiger Containername")
	}
	out, err := s.out(ctx, `docker inspect "$SVC_NAME"`, map[string]string{"SVC_NAME": name}, nil)
	if err != nil {
		return svcContainer{}, err
	}
	cs, err := svcParseInspect([]byte(out))
	if err != nil || len(cs) == 0 {
		return svcContainer{}, errors.New("Container nicht gefunden")
	}
	return cs[0], nil
}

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

func (s svcShell) Pull(ctx context.Context, ref string) error {
	_, err := s.out(ctx, `docker pull -q "$SVC_REF" >/dev/null`, map[string]string{"SVC_REF": ref}, nil)
	return err
}

func (s svcShell) TagImage(ctx context.Context, imageID, ref string) error {
	_, err := s.out(ctx, `docker tag "$SVC_ID" "$SVC_REF"`, map[string]string{"SVC_ID": imageID, "SVC_REF": ref}, nil)
	return err
}

func (s svcShell) Stop(ctx context.Context, name string) error {
	_, err := s.out(ctx, `docker stop -t 30 "$SVC_NAME" >/dev/null`, map[string]string{"SVC_NAME": name}, nil)
	return err
}

func (s svcShell) Start(ctx context.Context, name string) error {
	_, err := s.out(ctx, `docker start "$SVC_NAME" >/dev/null`, map[string]string{"SVC_NAME": name}, nil)
	return err
}

func (s svcShell) Exec(ctx context.Context, name string, args ...string) (string, error) {
	return s.out(ctx, `mapfile -t a <<<"$SVC_ARGS"; docker exec "$SVC_NAME" "${a[@]}"`, map[string]string{"SVC_NAME": name, "SVC_ARGS": strings.Join(args, "\n")}, nil)
}

func (s svcShell) ReadFile(ctx context.Context, p string) ([]byte, error) {
	if !svcCleanAbs(p) {
		return nil, errors.New("Ungültiger Pfad")
	}
	out, err := s.out(ctx, `cat -- "$SVC_PATH"`, map[string]string{"SVC_PATH": p}, nil)
	return []byte(out), err
}

func (s svcShell) WriteFile(ctx context.Context, p string, data []byte) error {
	if !svcCleanAbs(p) {
		return errors.New("Ungültiger Pfad")
	}
	// Bewahrt Besitzer und Rechte: erst in eine Nebendatei, dann Inhalt über die vorhandene Datei schreiben.
	_, err := s.out(ctx, `set -e
cat > "$SVC_PATH.pdh-new"
cat "$SVC_PATH.pdh-new" > "$SVC_PATH"
rm -f "$SVC_PATH.pdh-new"`, map[string]string{"SVC_PATH": p}, data)
	return err
}

// svcMountDir: Sicherungsname einer Einhängung.
func svcTarName(i int) string { return fmt.Sprintf("mount-%d.tar", i) }

const svcBackupMax = 1 << 30 // größere Ordner werden nicht gesichert

// svcBackupable: was gesichert wird: Volumes und beschreibbare Ordner – nicht das Repository, nicht Wurzelordner.
func svcBackupable(m svcMount, repoDir string) (bool, string) {
	if !m.RW {
		return false, ""
	}
	if !svcCleanAbs(m.Source) || m.Source == "/" {
		return false, ""
	}
	switch m.Type {
	case "volume":
		return true, ""
	case "bind":
		for _, bad := range []string{"/etc", "/usr", "/var", "/home", "/root", "/run", "/proc", "/sys", "/dev", "/opt", "/boot", "/bin", "/lib"} {
			if m.Source == bad {
				return false, m.Dest + " (zu groß für eine Sicherung)"
			}
		}
		if repoDir != "" && (m.Source == repoDir || strings.HasPrefix(repoDir, m.Source+"/")) {
			return false, ""
		}
		if m.Dest == "/var/run/docker.sock" || strings.HasSuffix(m.Source, ".sock") {
			return false, ""
		}
		return true, ""
	}
	return false, ""
}

func (s svcShell) Backup(ctx context.Context, dir string, mounts []svcMount) (string, error) {
	if !svcCleanAbs(dir) {
		return "", errors.New("Ungültiger Sicherungsordner")
	}
	if _, err := s.out(ctx, `mkdir -p -m 700 "$SVC_DIR"`, map[string]string{"SVC_DIR": dir}, nil); err != nil {
		return "", err
	}
	var skipped []string
	var manifest []svcMount
	for i, m := range mounts {
		ok, note := svcBackupable(m, s.a.repoDir)
		if note != "" {
			skipped = append(skipped, note)
		}
		if !ok {
			continue
		}
		env := map[string]string{"SVC_DIR": dir, "SVC_SRC": m.Source, "SVC_TAR": svcTarName(i)}
		sz, err := s.out(ctx, `du -sb -- "$SVC_SRC" 2>/dev/null | cut -f1`, env, nil)
		if err != nil {
			return "", err
		}
		if n, _ := strconv.ParseInt(strings.TrimSpace(sz), 10, 64); n > svcBackupMax {
			skipped = append(skipped, m.Dest+" ("+svcFmtSize(n)+" – zu groß für eine Sicherung)")
			continue
		}
		if _, err := s.out(ctx, `set -e; tar -C / -cpf "$SVC_DIR/$SVC_TAR" -- "${SVC_SRC#/}"`, env, nil); err != nil {
			return "", fmt.Errorf("Sicherung von %s fehlgeschlagen: %w", m.Dest, err)
		}
		mm := m
		mm.Name = svcTarName(i)
		manifest = append(manifest, mm)
	}
	mb, _ := json.Marshal(manifest)
	if _, err := s.out(ctx, `cat > "$SVC_DIR/mounts.json"`, map[string]string{"SVC_DIR": dir}, mb); err != nil {
		return "", err
	}
	if len(skipped) > 0 {
		return "Nicht gesichert: " + strings.Join(skipped, ", "), nil
	}
	return "", nil
}

func (s svcShell) Restore(ctx context.Context, dir string, _ []svcMount) error {
	if !svcCleanAbs(dir) {
		return errors.New("Ungültiger Sicherungsordner")
	}
	mb, err := s.out(ctx, `cat -- "$SVC_DIR/mounts.json"`, map[string]string{"SVC_DIR": dir}, nil)
	if err != nil {
		return errors.New("Die Sicherung ist nicht lesbar")
	}
	var manifest []svcMount
	if json.Unmarshal([]byte(mb), &manifest) != nil {
		return errors.New("Die Sicherung ist nicht lesbar")
	}
	for _, m := range manifest {
		if !svcCleanAbs(m.Source) || m.Source == "/" || strings.Contains(m.Name, "/") {
			return errors.New("Die Sicherung enthält einen ungültigen Pfad")
		}
		env := map[string]string{"SVC_DIR": dir, "SVC_SRC": m.Source, "SVC_TAR": m.Name}
		if _, err := s.out(ctx, `set -e
find "$SVC_SRC" -mindepth 1 -delete 2>/dev/null || true
tar -C / -xpf "$SVC_DIR/$SVC_TAR"`, env, nil); err != nil {
			return fmt.Errorf("Zurückspielen von %s fehlgeschlagen: %w", m.Dest, err)
		}
	}
	return nil
}

func (s svcShell) ComposeUp(ctx context.Context, c svcContainer) error {
	files := c.ConfigFiles
	env := map[string]string{"SVC_FILES": strings.Join(files, "\n"), "SVC_PROJECT": c.Project, "SVC_SERVICE": c.Service, "SVC_DIR": c.WorkingDir}
	_, err := s.out(ctx, `set -e
mapfile -t files <<<"$SVC_FILES"
fargs=(); for f in "${files[@]}"; do fargs+=(-f "$f"); done
dargs=(); if [ -n "$SVC_DIR" ]; then dargs=(--project-directory "$SVC_DIR"); fi
if docker compose version >/dev/null 2>&1; then
  docker compose "${fargs[@]}" "${dargs[@]}" -p "$SVC_PROJECT" up -d --no-deps "$SVC_SERVICE" >/dev/null
else
  docker-compose "${fargs[@]}" "${dargs[@]}" -p "$SVC_PROJECT" up -d --no-deps "$SVC_SERVICE" >/dev/null
fi`, env, nil)
	return err
}

func (s svcShell) RunScript(ctx context.Context, script string, env map[string]string) (string, error) {
	cmd := s.a.hostCommandEnv(ctx, false, script, env)
	b, err := cmd.CombinedOutput()
	return string(b), err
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

func (s svcShell) FreeSpace(p string) (int64, bool) { return s.a.freeSpaceFn()(p) }

func (s svcShell) Ollama(ctx context.Context) (svcOllama, error) {
	out, err := s.out(ctx, `LS=$(systemctl show ollama -p LoadState --value 2>/dev/null || true)
BIN=$(command -v ollama 2>/dev/null || true)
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
	if len(f) < 3 || f[0] != "loaded" || f[1] == "" {
		return svcOllama{}
	}
	o := svcOllama{Present: true, Active: f[2] == "active"}
	switch path.Dir(path.Dir(f[1])) {
	case "/usr/local":
		o.Prefix = "/usr/local"
	case "/usr":
		o.Prefix = "/usr"
	}
	rest := strings.Join(lines[1:], "\n")
	if i := strings.Index(rest, "version is "); i >= 0 {
		o.Version = svcFirstVersion(rest[i:])
	} else {
		o.Version = svcFirstVersion(rest)
	}
	return o
}

func svcOllamaPrefixOK(p string) bool { return p == "/usr/local" || p == "/usr" }

func (s svcShell) OllamaBackup(ctx context.Context, dir, prefix string) error {
	if !svcCleanAbs(dir) || !svcOllamaPrefixOK(prefix) {
		return errors.New("Ungültige Angabe")
	}
	_, err := s.out(ctx, `set -e
mkdir -p -m 700 "$SVC_DIR"
cd "$SVC_PREFIX"
items=(bin/ollama); if [ -d lib/ollama ]; then items+=(lib/ollama); fi
tar -cpf "$SVC_DIR/ollama-prog.tar" -- "${items[@]}"`, map[string]string{"SVC_DIR": dir, "SVC_PREFIX": prefix}, nil)
	return err
}

func (s svcShell) OllamaInstall(ctx context.Context, archive, prefix string) error {
	if !svcCleanAbs(archive) || !svcOllamaPrefixOK(prefix) {
		return errors.New("Ungültige Angabe")
	}
	_, err := s.out(ctx, `set -e
case "$SVC_ARCHIVE" in
  *.tgz|*.tar.gz) tar -xzf "$SVC_ARCHIVE" -C "$SVC_PREFIX" ;;
  *.tar.zst) command -v zstd >/dev/null || { echo "zstd fehlt (apt install zstd)" >&2; exit 1; }; zstd -dc -- "$SVC_ARCHIVE" | tar -x -C "$SVC_PREFIX" ;;
  *) echo "unbekanntes Archiv" >&2; exit 1 ;;
esac`, map[string]string{"SVC_ARCHIVE": archive, "SVC_PREFIX": prefix}, nil)
	return err
}

func (s svcShell) OllamaRestore(ctx context.Context, dir, prefix string) error {
	if !svcCleanAbs(dir) || !svcOllamaPrefixOK(prefix) {
		return errors.New("Ungültige Angabe")
	}
	_, err := s.out(ctx, `set -e
rm -rf "$SVC_PREFIX/lib/ollama"
tar -C "$SVC_PREFIX" -xpf "$SVC_DIR/ollama-prog.tar"`, map[string]string{"SVC_DIR": dir, "SVC_PREFIX": prefix}, nil)
	return err
}

func (s svcShell) Systemctl(ctx context.Context, args ...string) (string, error) {
	if len(args) != 2 || args[1] != "ollama" {
		return "", errors.New("nicht erlaubt")
	}
	switch args[0] {
	case "stop", "start", "restart", "is-active":
	default:
		return "", errors.New("nicht erlaubt")
	}
	return s.out(ctx, `systemctl "$SVC_VERB" ollama`, map[string]string{"SVC_VERB": args[0]}, nil)
}

var _ = filepath.Join

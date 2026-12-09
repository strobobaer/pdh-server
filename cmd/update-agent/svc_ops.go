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
	"log"
	"net/http"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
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
	_, err := s.out(ctx, svcWriteScript, map[string]string{"SVC_PATH": p}, data)
	return err
}

// svcWriteScript: sicheres Schreiben. Das Ziel muss eine normale Datei sein (kein Verweis); geschrieben wird in eine
// neue Datei mit zufälligem Namen (0600) im selben Ordner, dann Besitzer und Modus des Originals, fsync, rename,
// fsync des Ordners. Ein Abbruch lässt das Original unverändert. (Der Agent läuft ggf. im Container und greift nur
// über den Host-Namensraum auf Dateien zu – deshalb als Skript und nicht mit os.* in Go.)
const svcWriteScript = `set -euo pipefail
p="$SVC_PATH"
if [ -L "$p" ] || [ ! -f "$p" ]; then echo "Ziel ist keine normale Datei" >&2; exit 1; fi
d=$(dirname -- "$p")
t=$(mktemp -p "$d" .pdh-new.XXXXXXXXXX)
trap 'rm -f -- "$t"' EXIT
cat > "$t"
chown --reference="$p" -- "$t"
chmod --reference="$p" -- "$t"
sync -- "$t" 2>/dev/null || sync
mv -T -- "$t" "$p"
trap - EXIT
sync -f -- "$d" 2>/dev/null || sync`

// svcTrustScript: gehört die Datei (und jeder Ordner bis „/“) root oder dem Benutzer der Einheit pdh, ist weder für
// Gruppe noch andere beschreibbar und kein Verweis? Ausgabe: leer = ja, sonst „nein“.
const svcTrustScript = `set -u
pu=$(systemctl show pdh -p User --value 2>/dev/null || true); [ -n "$pu" ] || pu=pdh
puid=$(id -u -- "$pu" 2>/dev/null || echo 0)
bad=0
chk() {
  [ -L "$1" ] && return 1
  local st u m
  st=$(stat -c '%u %a' -- "$1" 2>/dev/null) || return 1
  u=${st% *}; m=${st#* }
  [ "$u" = 0 ] || [ "$u" = "$puid" ] || return 1
  [ $(( 8#$m & 8#022 )) -eq 0 ] || return 1
  return 0
}
while IFS= read -r f; do
  [ -n "$f" ] || continue
  x="$f"
  while :; do
    chk "$x" || { bad=1; break; }
    [ "$x" = "/" ] && break
    x=$(dirname -- "$x")
  done
  [ "$bad" = 0 ] || break
done <<<"$SVC_FILES"
if [ "$bad" = 0 ]; then echo ok; else echo nein; fi`

func (s svcShell) Trusted(ctx context.Context, files []string) (string, error) {
	for _, f := range files {
		if !svcCleanAbs(f) {
			return "Der Pfad einer Compose-Datei ist nicht eindeutig", nil
		}
	}
	out, err := s.out(ctx, svcTrustScript, map[string]string{"SVC_FILES": strings.Join(files, "\n")}, nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "ok" {
		return "", nil
	}
	return svcUntrustedReason, nil
}

const svcUntrustedReason = "Eine Compose-Datei oder ein Ordner davor ist für andere beschreibbar, gehört einem fremden Benutzer oder ist ein Verweis – Update nur von Hand."

// svcParseComposeCfg: "docker compose config --format json" → Image des Dienstes und der Rest (kanonisch, ohne das Feld).
func svcParseComposeCfg(out, service string) (svcComposeCfg, error) {
	var root map[string]any
	if err := json.Unmarshal([]byte(out), &root); err != nil {
		return svcComposeCfg{}, errors.New("Die Compose-Konfiguration ist nicht lesbar")
	}
	svcs, _ := root["services"].(map[string]any)
	sv, _ := svcs[service].(map[string]any)
	img, _ := sv["image"].(string)
	if sv == nil || img == "" {
		return svcComposeCfg{}, errors.New("Der Dienst steht nicht in der Compose-Konfiguration")
	}
	deps := svcComposeDeps(svcs, service, sv)
	delete(sv, "image")
	rest, err := json.Marshal(root)
	if err != nil {
		return svcComposeCfg{}, errors.New("Die Compose-Konfiguration ist nicht lesbar")
	}
	return svcComposeCfg{Image: img, Rest: string(rest), Deps: deps}, nil
}

var svcDBImageRe = regexp.MustCompile(`(?i)(^|[/:_-])(postgres|postgresql|pgvector|mysql|mariadb|mongo|mongodb|redis|valkey)([/:_.-]|$)`)

// svcComposeDeps: Dienste, die der Dienst braucht und die Daten halten (Datenbank-Image in depends_on), und Dienste,
// die mit ihm ein benanntes Volume teilen – deren Daten sichert das Update nicht und ein Rückfall setzt sie nicht zurück.
func svcComposeDeps(all map[string]any, service string, sv map[string]any) []string {
	seen := map[string]bool{}
	var out []string
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	switch d := sv["depends_on"].(type) {
	case map[string]any:
		for n := range d {
			if o, _ := all[n].(map[string]any); o != nil {
				if img, _ := o["image"].(string); svcDBImageRe.MatchString(img) {
					add(n)
				}
			}
		}
	case []any:
		for _, x := range d {
			if n, _ := x.(string); n != "" {
				if o, _ := all[n].(map[string]any); o != nil {
					if img, _ := o["image"].(string); svcDBImageRe.MatchString(img) {
						add(n)
					}
				}
			}
		}
	}
	mine := map[string]bool{}
	vols := func(m map[string]any) []string {
		var r []string
		vs, _ := m["volumes"].([]any)
		for _, v := range vs {
			if vm, _ := v.(map[string]any); vm != nil {
				if t, _ := vm["type"].(string); t == "volume" {
					if src, _ := vm["source"].(string); src != "" {
						r = append(r, src)
					}
				}
			}
		}
		return r
	}
	for _, v := range vols(sv) {
		mine[v] = true
	}
	for n, o := range all {
		if n == service {
			continue
		}
		if om, _ := o.(map[string]any); om != nil {
			for _, v := range vols(om) {
				if mine[v] {
					add(n)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func (s svcShell) composeArgsEnv(c svcContainer) map[string]string {
	return map[string]string{"SVC_FILES": strings.Join(c.ConfigFiles, "\n"), "SVC_PROJECT": c.Project, "SVC_SERVICE": c.Service, "SVC_DIR": c.WorkingDir}
}

const svcComposePre = `set -e
mapfile -t files <<<"$SVC_FILES"
fargs=(); for f in "${files[@]}"; do fargs+=(-f "$f"); done
dargs=(); if [ -n "$SVC_DIR" ]; then dargs=(--project-directory "$SVC_DIR"); fi
`

func (s svcShell) ComposeConfig(ctx context.Context, c svcContainer) (svcComposeCfg, error) {
	if !svcNameRe.MatchString(c.Project) || !svcNameRe.MatchString(c.Service) {
		return svcComposeCfg{}, errors.New("Ungültiger Compose-Name")
	}
	out, err := s.out(ctx, svcComposePre+`docker compose "${fargs[@]}" "${dargs[@]}" -p "$SVC_PROJECT" config --format json`, s.composeArgsEnv(c), nil)
	if err != nil {
		return svcComposeCfg{}, err
	}
	return svcParseComposeCfg(out, c.Service)
}

func (s svcShell) ImageID(ctx context.Context, ref string) (string, error) {
	out, err := s.out(ctx, `docker image inspect --format '{{.Id}}' "$SVC_REF"`, map[string]string{"SVC_REF": ref}, nil)
	return strings.TrimSpace(out), err
}

var svcLabelRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)

func (s svcShell) ImageLabel(ctx context.Context, ref, label string) (string, error) {
	if !svcLabelRe.MatchString(label) {
		return "", errors.New("Ungültige Angabe")
	}
	out, err := s.out(ctx, `docker image inspect --format "{{index .Config.Labels \"$SVC_LABEL\"}}" "$SVC_REF"`, map[string]string{"SVC_REF": ref, "SVC_LABEL": label}, nil)
	return strings.TrimSpace(out), err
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

// svcPlan: welche Einhängungen sich sichern lassen (Index) und welche beschreibbaren nicht (Namen im Container).
// Gemessen wird mit du; der Platzbedarf der Sicherung kommt mit dazu.
func (s svcShell) plan(ctx context.Context, mounts []svcMount) (save []int, unsaved []string, need int64, err error) {
	for i, m := range mounts {
		ok, note := svcBackupable(m, s.a.repoDir)
		if note != "" {
			unsaved = append(unsaved, note)
		}
		if !ok {
			continue
		}
		sz, e := s.out(ctx, `du -sb -- "$SVC_SRC" 2>/dev/null | cut -f1`, map[string]string{"SVC_SRC": m.Source}, nil)
		if e != nil {
			return nil, nil, 0, e
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(sz), 10, 64)
		if n > svcBackupMax {
			unsaved = append(unsaved, m.Dest+" ("+svcFmtSize(n)+", zu groß für eine Sicherung)")
			continue
		}
		need += n
		save = append(save, i)
	}
	return save, unsaved, need, nil
}

// Unsaved nennt die beschreibbaren Einhängungen, die sich nicht sichern lassen, und prüft den freien Platz.
func (s svcShell) Unsaved(ctx context.Context, mounts []svcMount) ([]string, error) {
	_, unsaved, need, err := s.plan(ctx, mounts)
	if err != nil {
		return nil, err
	}
	if free, ok := s.FreeSpace(s.a.svcBackupBase()); ok && free < need+need/5+svcMinFree/4 {
		return nil, fmt.Errorf("Zu wenig freier Platz für die Sicherung (%s frei, %s nötig)", svcFmtSize(free), svcFmtSize(need+need/5))
	}
	return unsaved, nil
}

func (s svcShell) Backup(ctx context.Context, dir string, mounts []svcMount) ([]string, error) {
	if !svcCleanAbs(dir) {
		return nil, errors.New("Ungültiger Sicherungsordner")
	}
	if _, err := s.out(ctx, `mkdir -p -m 700 "$SVC_DIR"`, map[string]string{"SVC_DIR": dir}, nil); err != nil {
		return nil, err
	}
	save, unsaved, _, err := s.plan(ctx, mounts)
	if err != nil {
		return nil, err
	}
	var manifest []svcMount
	for _, i := range save {
		m := mounts[i]
		env := map[string]string{"SVC_DIR": dir, "SVC_SRC": m.Source, "SVC_TAR": svcTarName(i)}
		if _, err := s.out(ctx, `set -e; tar -C / -cpf "$SVC_DIR/$SVC_TAR" -- "${SVC_SRC#/}"`, env, nil); err != nil {
			return nil, errors.New("Sicherung von " + m.Dest + " fehlgeschlagen")
		}
		sum, err := s.out(ctx, `sha256sum -- "$SVC_DIR/$SVC_TAR" | cut -d' ' -f1`, env, nil)
		if err != nil || len(strings.TrimSpace(sum)) != 64 {
			return nil, errors.New("Die Prüfsumme der Sicherung von " + m.Dest + " fehlt")
		}
		mm := m
		mm.Name, mm.SHA = svcTarName(i), strings.TrimSpace(sum)
		manifest = append(manifest, mm)
	}
	mb, _ := json.Marshal(manifest)
	if _, err := s.out(ctx, `cat > "$SVC_DIR/mounts.json"`, map[string]string{"SVC_DIR": dir}, mb); err != nil {
		return nil, err
	}
	return unsaved, nil
}

func (s svcShell) manifest(ctx context.Context, dir string) ([]svcMount, error) {
	if !svcCleanAbs(dir) {
		return nil, errors.New("Ungültiger Sicherungsordner")
	}
	mb, err := s.out(ctx, `cat -- "$SVC_DIR/mounts.json"`, map[string]string{"SVC_DIR": dir}, nil)
	if err != nil {
		return nil, errors.New("Die Sicherung ist nicht lesbar")
	}
	var manifest []svcMount
	if json.Unmarshal([]byte(mb), &manifest) != nil {
		return nil, errors.New("Die Sicherung ist nicht lesbar")
	}
	for _, m := range manifest {
		if !svcCleanAbs(m.Source) || m.Source == "/" || !svcTarRe.MatchString(m.Name) {
			return nil, errors.New("Die Sicherung enthält einen ungültigen Pfad")
		}
	}
	return manifest, nil
}

var svcTarRe = regexp.MustCompile(`^mount-[0-9]+\.tar$`)

// Restore: zuerst alles prüfen (Archiv da, Prüfsumme, Einhängungen des gestoppten Containers wie im Manifest), dann
// jedes Archiv neben das Ziel entpacken (<ziel>.pdh-restore) und erst zum Schluss tauschen; das alte Verzeichnis
// bleibt als <ziel>.pdh-old, bis RestoreDone es nach einem erfolgreichen Start löscht. Vorher wird nichts gelöscht.
func (s svcShell) Restore(ctx context.Context, dir string, current []svcMount) error {
	manifest, err := s.manifest(ctx, dir)
	if err != nil {
		return err
	}
	for _, m := range manifest {
		found := false
		for _, c := range current {
			if c.Dest == m.Dest && c.Source == m.Source && c.RW {
				found = true
			}
		}
		if !found {
			return errors.New("Die Einhängungen des Dienstes stimmen nicht mehr mit der Sicherung überein – nichts wurde zurückgespielt")
		}
		env := map[string]string{"SVC_DIR": dir, "SVC_TAR": m.Name}
		sum, err := s.out(ctx, `sha256sum -- "$SVC_DIR/$SVC_TAR" | cut -d' ' -f1`, env, nil)
		if err != nil || len(m.SHA) != 64 || strings.TrimSpace(sum) != m.SHA {
			return errors.New("Ein Archiv der Sicherung fehlt oder ist beschädigt – nichts wurde zurückgespielt")
		}
	}
	var srcs []string
	for _, m := range manifest {
		srcs = append(srcs, m.Source)
		env := map[string]string{"SVC_DIR": dir, "SVC_TAR": m.Name, "SVC_SRC": m.Source}
		if _, err := s.out(ctx, `set -e
n=$(printf '%s' "${SVC_SRC#/}" | awk -F/ '{print NF}')
rm -rf -- "$SVC_SRC.pdh-restore"
mkdir -p -m 700 -- "$SVC_SRC.pdh-restore"
tar -C "$SVC_SRC.pdh-restore" -xpf "$SVC_DIR/$SVC_TAR" --strip-components="$n"`, env, nil); err != nil {
			s.dropRestore(ctx, srcs)
			return errors.New("Das Entpacken der Sicherung von " + m.Dest + " ist fehlgeschlagen – nichts wurde zurückgespielt")
		}
	}
	if _, err := s.out(ctx, `set -u
mapfile -t srcs <<<"$SVC_SRCS"
done=()
for s in "${srcs[@]}"; do
  rm -rf -- "$s.pdh-old"
  if mv -T -- "$s" "$s.pdh-old" && mv -T -- "$s.pdh-restore" "$s"; then
    done+=("$s")
  else
    if [ ! -e "$s" ] && [ -e "$s.pdh-old" ]; then mv -T -- "$s.pdh-old" "$s"; fi
    for d in ${done[@]+"${done[@]}"}; do mv -T -- "$d" "$d.pdh-restore"; mv -T -- "$d.pdh-old" "$d"; done
    exit 1
  fi
done`, map[string]string{"SVC_SRCS": strings.Join(srcs, "\n")}, nil); err != nil {
		s.dropRestore(ctx, srcs)
		return errors.New("Das Austauschen der Daten ist fehlgeschlagen – die alten Daten sind unverändert")
	}
	return nil
}

func (s svcShell) dropRestore(ctx context.Context, srcs []string) {
	_, _ = s.out(ctx, `mapfile -t srcs <<<"$SVC_SRCS"; for s in "${srcs[@]}"; do rm -rf -- "$s.pdh-restore"; done`, map[string]string{"SVC_SRCS": strings.Join(srcs, "\n")}, nil)
}

// RestoreDone löscht die alten Verzeichnisse (.pdh-old), nachdem der Dienst mit den zurückgespielten Daten läuft.
func (s svcShell) RestoreDone(ctx context.Context, dir string, _ []svcMount) error {
	manifest, err := s.manifest(ctx, dir)
	if err != nil {
		return err
	}
	var srcs []string
	for _, m := range manifest {
		srcs = append(srcs, m.Source)
	}
	_, err = s.out(ctx, `mapfile -t srcs <<<"$SVC_SRCS"; for s in "${srcs[@]}"; do rm -rf -- "$s.pdh-old"; done`, map[string]string{"SVC_SRCS": strings.Join(srcs, "\n")}, nil)
	return err
}

func (s svcShell) ComposeUp(ctx context.Context, c svcContainer) error {
	// --pull never: gestartet wird nur, was lokal liegt (das geprüfte Ziel bzw. das behaltene alte Image).
	_, err := s.out(ctx, svcComposePre+`docker compose "${fargs[@]}" "${dargs[@]}" -p "$SVC_PROJECT" up -d --no-deps --pull never "$SVC_SERVICE" >/dev/null`, s.composeArgsEnv(c), nil)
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
	if strings.HasSuffix(archive, ".tar.zst") {
		if _, err := s.out(ctx, `command -v zstd >/dev/null 2>&1`, nil, nil); err != nil {
			return errZstdMissing
		}
	}
	_, err := s.out(ctx, svcOllamaInstallScript, map[string]string{"SVC_ARCHIVE": archive, "SVC_PREFIX": prefix, "SVC_TMPBASE": filepath.ToSlash(s.a.svcCacheBase())}, nil)
	return err
}

var errZstdMissing = errors.New("zstd fehlt auf dem Server")

// svcOllamaInstallScript: Archiv in ein eigenes Zwischenverzeichnis (0700) entpacken, jeden Eintrag prüfen (nur
// relative Pfade unter bin/ und lib/ollama/, kein „..“, nur Dateien, Ordner und Links innerhalb des Baums) und erst
// dann genau diese Dateien einbauen. Exit 7 = zstd fehlt.
const svcOllamaInstallScript = `set -euo pipefail
case "$SVC_ARCHIVE" in
  *.tgz|*.tar.gz) lst() { tar -tzf "$SVC_ARCHIVE"; }; ext() { tar -xzf "$SVC_ARCHIVE" -C "$1"; } ;;
  *.tar.zst)
    command -v zstd >/dev/null 2>&1 || { echo "zstd fehlt" >&2; exit 7; }
    lst() { zstd -dc -- "$SVC_ARCHIVE" | tar -t; }; ext() { zstd -dc -- "$SVC_ARCHIVE" | tar -x -C "$1"; } ;;
  *) echo "unbekanntes Archiv" >&2; exit 1 ;;
esac
mkdir -p -- "$SVC_TMPBASE"
tmp=$(mktemp -d -p "$SVC_TMPBASE" ollama-x.XXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
chmod 700 "$tmp"
lst | awk '
  { p=$0; sub(/^\.\//, "", p) }
  p == "" || p == "." { next }
  p ~ /^\// || p ~ /(^|\/)\.\.(\/|$)/ { bad=1 }
  !(p ~ /^bin(\/|$)/ || p ~ /^lib\/?$/ || p ~ /^lib\/ollama(\/|$)/) { bad=1 }
  END { exit bad }'
ext "$tmp"
if find "$tmp" ! -type f ! -type d ! -type l -print -quit | grep -q .; then echo "unerlaubter Dateityp" >&2; exit 1; fi
while IFS= read -r l; do
  d=$(dirname -- "$l"); t=$(readlink -- "$l")
  r=$(realpath -m -- "$d/$t")
  case "$r" in "$tmp"/*) ;; *) echo "Verweis zeigt aus dem Archiv heraus" >&2; exit 1 ;; esac
done < <(find "$tmp" -type l)
[ -f "$tmp/bin/ollama" ] || { echo "bin/ollama fehlt" >&2; exit 1; }
install -m 0755 -- "$tmp/bin/ollama" "$SVC_PREFIX/bin/ollama.pdh-new"
if [ -d "$tmp/lib/ollama" ]; then
  rm -rf -- "$SVC_PREFIX/lib/ollama.pdh-new"
  cp -a -- "$tmp/lib/ollama" "$SVC_PREFIX/lib/ollama.pdh-new"
  rm -rf -- "$SVC_PREFIX/lib/ollama"
  mv -T -- "$SVC_PREFIX/lib/ollama.pdh-new" "$SVC_PREFIX/lib/ollama"
fi
mv -f -- "$SVC_PREFIX/bin/ollama.pdh-new" "$SVC_PREFIX/bin/ollama"`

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

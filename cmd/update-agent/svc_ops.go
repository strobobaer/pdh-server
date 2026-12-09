package main

// Updates der Zusatzdienste: die echte Fassung von svcOps. Jeder Befehl läuft im Host-Namensraum (a.hostCommandEnv),
// Namen und Pfade gehen nur über die Umgebung ins Skript (nie als Teil des Skripttextes). Ausgaben von „docker
// inspect“ werden nur auf die nötigen Felder reduziert; Umgebungsvariablen der Container (Kennwörter) werden nie
// gespeichert oder protokolliert.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"path"
	"path/filepath"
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

func (s svcShell) Inspect(ctx context.Context, name string) (svcContainer, error) {
	if !svcNameRe.MatchString(name) {
		return svcContainer{}, svcFixed("Ungültiger Containername")
	}
	out, err := s.out(ctx, `docker inspect "$SVC_NAME"`, map[string]string{"SVC_NAME": name}, nil)
	if err != nil {
		return svcContainer{}, err
	}
	cs, err := svcParseInspect([]byte(out))
	if err != nil || len(cs) == 0 {
		return svcContainer{}, svcFixed("Container nicht gefunden")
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

func (s svcShell) Untag(ctx context.Context, ref string) error {
	_, err := s.out(ctx, `docker rmi "$SVC_REF" >/dev/null`, map[string]string{"SVC_REF": ref}, nil)
	return err
}

func (s svcShell) ImageID(ctx context.Context, ref string) (string, error) {
	out, err := s.out(ctx, `docker image inspect --format '{{.Id}}' "$SVC_REF"`, map[string]string{"SVC_REF": ref}, nil)
	return strings.TrimSpace(out), err
}

var svcLabelRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)

func (s svcShell) ImageLabel(ctx context.Context, ref, label string) (string, error) {
	if !svcLabelRe.MatchString(label) {
		return "", svcFixed("Ungültige Angabe")
	}
	out, err := s.out(ctx, `docker image inspect --format "{{index .Config.Labels \"$SVC_LABEL\"}}" "$SVC_REF"`, map[string]string{"SVC_REF": ref, "SVC_LABEL": label}, nil)
	return strings.TrimSpace(out), err
}

var svcVersionArgRe = regexp.MustCompile(`^[0-9][0-9A-Za-z._-]{0,40}$`)
var svcImageIDRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ImageVersion: die Version, die ein code-server-Image meldet – auch wenn der Dienst gestoppt ist (kurzer Lauf ohne
// Netz). Nur für Image-IDs.
func (s svcShell) ImageVersion(ctx context.Context, imageID string) (string, error) {
	if !svcImageIDRe.MatchString(imageID) {
		return "", svcFixed("Ungültige Image-Kennung")
	}
	out, err := s.out(ctx, `timeout 120 docker run --rm --network none --entrypoint code-server "$SVC_ID" --version`, map[string]string{"SVC_ID": imageID}, nil)
	return strings.TrimSpace(out), err
}

// Build baut das Image von code-server (Stufe „codeserver“ des Dockerfiles). Die Basis ist über „@sha256:…“ an den
// geprüften Digest gebunden (der Agent hat sie vorher darüber geladen, es wird nichts nachgeladen); geliefert wird die
// Kennung des fertigen Images.
func (s svcShell) Build(ctx context.Context, repoDir, version, digest, tag string) (string, error) {
	if !svcCleanAbs(repoDir) || !svcVersionArgRe.MatchString(version) || !strings.HasPrefix(digest, "sha256:") || !svcSHARe.MatchString(strings.TrimPrefix(digest, "sha256:")) ||
		!svcNameRe.MatchString(strings.NewReplacer(":", "-", "/", "-").Replace(tag)) {
		return "", svcFixed("Ungültige Angabe für den Bau")
	}
	if _, err := s.out(ctx, `docker build -q --pull=false --target codeserver --build-arg "CODESERVER_VERSION=$SVC_VER" --build-arg "CODESERVER_DIGEST=@$SVC_DIGEST" -t "$SVC_TAG" "$SVC_REPO" >/dev/null`,
		map[string]string{"SVC_VER": version, "SVC_DIGEST": digest, "SVC_TAG": tag, "SVC_REPO": repoDir}, nil); err != nil {
		return "", err
	}
	return s.ImageID(ctx, tag)
}

var svcUnitRe = regexp.MustCompile(`^pdh-svc-update-[a-z0-9-]{1,80}$`)

// UnitActive: läuft die transiente Einheit eines Installationsskripts noch (active, activating, deactivating)?
func (s svcShell) UnitActive(ctx context.Context, unit string) (bool, error) {
	if !svcUnitRe.MatchString(unit) {
		return true, svcFixed("Ungültiger Name der Einheit")
	}
	out, err := s.out(ctx, `systemctl is-active -- "$SVC_UNIT" 2>/dev/null || true`, map[string]string{"SVC_UNIT": unit + ".service"}, nil)
	if err != nil {
		return true, err
	}
	switch strings.TrimSpace(out) {
	case "active", "activating", "deactivating", "reloading":
		return true, nil
	}
	return false, nil
}

const svcPDHEnv = "/etc/pdh/pdh.env"

// svcEnvKeys: die einzigen Schlüssel in pdh.env, die das Update berührt.
var svcEnvKeys = map[string]bool{"PDH_GRAFANA_IMAGE": true, "PDH_CODESERVER_VERSION": true}

// EnvSave merkt die Zeilen „key=…“ aus pdh.env wörtlich in <dir>/env-<key>.txt (0600). Eine leere Datei heißt: der
// Schlüssel fehlte.
func (s svcShell) EnvSave(ctx context.Context, dir, key string) error {
	if !svcCleanAbs(dir) || !svcEnvKeys[key] {
		return svcFixed("Ungültige Angabe")
	}
	_, err := s.out(ctx, `set -e
umask 077
mkdir -p -m 700 -- "$SVC_DIR"
out="$SVC_DIR/env-$SVC_KEY.txt"
: > "$out"
if [ -e "$SVC_ENVF" ]; then grep -E "^${SVC_KEY}=" -- "$SVC_ENVF" > "$out" || [ $? -eq 1 ]; fi
sync -- "$out" 2>/dev/null || sync`, map[string]string{"SVC_DIR": dir, "SVC_KEY": key, "SVC_ENVF": svcPDHEnv}, nil)
	return err
}

// EnvRestore setzt die gemerkten Zeilen wieder ein: pdh.env wird in einer neuen Datei zusammengesetzt (Besitzer und Modus
// wie das Original) und atomar ausgetauscht; fehlte der Schlüssel vorher, ist er danach auch nicht mehr da.
func (s svcShell) EnvRestore(ctx context.Context, dir, key string) error {
	if !svcCleanAbs(dir) || !svcEnvKeys[key] {
		return svcFixed("Ungültige Angabe")
	}
	_, err := s.out(ctx, `set -euo pipefail
f="$SVC_ENVF"; src="$SVC_DIR/env-$SVC_KEY.txt"
[ -f "$src" ] || { echo "gemerkte Zeile fehlt" >&2; exit 1; }
if [ ! -e "$f" ]; then
  [ -s "$src" ] || exit 0
  mkdir -p -- "$(dirname -- "$f")"; : > "$f"; chmod 600 "$f"
fi
[ -L "$f" ] && { echo "pdh.env ist ein Verweis" >&2; exit 1; }
d=$(dirname -- "$f")
t=$(mktemp -p "$d" .pdh-env.XXXXXXXXXX)
trap 'rm -f -- "$t"' EXIT
{ grep -vE "^${SVC_KEY}=" -- "$f" || [ $? -eq 1 ]; cat -- "$src"; } > "$t"
chown --reference="$f" -- "$t"
chmod --reference="$f" -- "$t"
sync -- "$t" 2>/dev/null || sync
mv -T -- "$t" "$f"
trap - EXIT
sync -f -- "$d" 2>/dev/null || sync`, map[string]string{"SVC_DIR": dir, "SVC_KEY": key, "SVC_ENVF": svcPDHEnv}, nil)
	return err
}

// svcBackupMax: größere Ordner werden nicht kopiert.
const svcBackupMax = 1 << 30

func svcTarName(i int) string { return fmt.Sprintf("mount-%d.tar", i) }

// svcBackupable: was kopiert wird: Volumes und beschreibbare Ordner – nicht das Repository, nicht Wurzelordner. Der
// zweite Wert nennt beschreibbare Einhängungen, die nicht kopiert werden (Hinweis für den Anwender).
func svcBackupable(m svcMount, repoDir string) (bool, string) {
	if !m.RW {
		return false, ""
	}
	if m.Source == "/" || !svcCleanAbs(m.Source) {
		return false, m.Dest + " (Pfad nicht eindeutig oder Wurzelordner)"
	}
	if m.Dest == "/var/run/docker.sock" || strings.HasSuffix(m.Source, ".sock") {
		return false, ""
	}
	switch m.Type {
	case "volume":
		return true, ""
	case "bind":
		for _, bad := range []string{"/etc", "/usr", "/var", "/home", "/root", "/run", "/proc", "/sys", "/dev", "/opt", "/boot", "/bin", "/lib"} {
			if m.Source == bad {
				return false, m.Dest + " (zu groß für eine Kopie)"
			}
		}
		if repoDir != "" && (m.Source == repoDir || strings.HasPrefix(repoDir, m.Source+"/")) {
			return false, ""
		}
		return true, ""
	}
	return false, m.Dest + " (unbekannte Art der Einhängung)"
}

// plan: welche Einhängungen sich kopieren lassen (Index) und welche beschreibbaren nicht (Namen im Container). Ein
// Fehler beim Messen macht aus der Einhängung „nicht kopiert“, nie „Größe 0“.
func (s svcShell) plan(ctx context.Context, mounts []svcMount) (save []int, unsaved []string, need int64, err error) {
	for i, m := range mounts {
		ok, note := svcBackupable(m, s.a.repoDir)
		if note != "" {
			unsaved = append(unsaved, note)
		}
		if !ok {
			continue
		}
		sz, e := s.out(ctx, `set -o pipefail; du -sb -- "$SVC_SRC" | cut -f1`, map[string]string{"SVC_SRC": m.Source}, nil)
		n, perr := strconv.ParseInt(strings.TrimSpace(sz), 10, 64)
		if e != nil || perr != nil {
			unsaved = append(unsaved, m.Dest+" (Größe nicht messbar)")
			continue
		}
		if n > svcBackupMax {
			unsaved = append(unsaved, m.Dest+" ("+svcFmtSize(n)+", zu groß für eine Kopie)")
			continue
		}
		need += n
		save = append(save, i)
	}
	return save, unsaved, need, nil
}

// Unsaved nennt die beschreibbaren Einhängungen, die sich nicht kopieren lassen, und prüft den freien Platz.
func (s svcShell) Unsaved(ctx context.Context, mounts []svcMount) ([]string, error) {
	_, unsaved, need, err := s.plan(ctx, mounts)
	if err != nil {
		return nil, err
	}
	if free, ok := s.FreeSpace(s.a.svcBackupBase()); ok && free < need+need/5+svcMinFree/4 {
		return nil, svcFixedf("Zu wenig freier Platz für die Kopie der Daten (%s frei, %s nötig)", svcFmtSize(free), svcFmtSize(need+need/5))
	}
	return unsaved, nil
}

// Backup kopiert die Daten (tar mit Prüfsumme). Die Kopie dient nur zur Ansicht und zum Notfall von Hand – das PDH
// spielt sie nie zurück.
func (s svcShell) Backup(ctx context.Context, dir string, mounts []svcMount) ([]string, error) {
	if !svcCleanAbs(dir) {
		return nil, svcFixed("Ungültiger Ordner für die Kopie")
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
			return nil, svcFixed("Die Kopie von " + m.Dest + " ist fehlgeschlagen")
		}
		sum, err := s.out(ctx, `sha256sum -- "$SVC_DIR/$SVC_TAR" | cut -d' ' -f1`, env, nil)
		if err != nil || len(strings.TrimSpace(sum)) != 64 {
			return nil, svcFixed("Die Prüfsumme der Kopie von " + m.Dest + " fehlt")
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

// svcTarCheck: prüft die Kopfzeilen eines tar-Archivs (Ausgabe von „tar --numeric-owner -tv“ auf stdin), bevor etwas
// entpackt wird. Erlaubt sind nur normale Dateien, Ordner und Verweise; Pfade relativ, ohne „..“, unter bin/ oder
// lib/ollama/, nur einfache Zeichen; keine Sonderrechte (setuid, setgid, sticky); Verweise nur relativ und so, dass
// ihr Ziel unter bin/ oder lib/ollama/ bleibt. Hartverweise, Geräte, Pipes und alles andere werden abgelehnt.
const svcTarCheck = `tar_check() {
  awk '
    function bad(m) { print "Archiv abgelehnt: " m > "/dev/stderr"; failed = 1 }
    function allowed(p) { return (p == "bin" || p == "lib" || p == "lib/ollama" || p ~ /^bin\// || p ~ /^lib\/ollama\//) }
    function norm(p,   n, a, i, out, k, st) {
      n = split(p, a, "/"); k = 0
      for (i = 1; i <= n; i++) {
        if (a[i] == "" || a[i] == ".") continue
        if (a[i] == "..") { if (k == 0) return ""; k--; continue }
        st[++k] = a[i]
      }
      out = ""
      for (i = 1; i <= k; i++) out = out (i > 1 ? "/" : "") st[i]
      return out
    }
    {
      t = substr($0, 1, 1)
      if (t != "-" && t != "d" && t != "l") { bad("Eintragsart " t); next }
      if (substr($0, 4, 1) ~ /[sS]/ || substr($0, 7, 1) ~ /[sS]/ || substr($0, 10, 1) ~ /[tT]/) { bad("Sonderrechte"); next }
      if (!match($0, /^[^ ]+ +[0-9]+\/[0-9]+ +[0-9]+ +[0-9-]+ +[0-9:]+ +/)) { bad("Kopfzeile nicht lesbar"); next }
      p = substr($0, RLENGTH + 1); tg = ""
      if (t == "l") { i = index(p, " -> "); if (i == 0) { bad("Verweis ohne Ziel"); next }; tg = substr(p, i + 4); p = substr(p, 1, i - 1) }
      sub(/^\.\//, "", p); sub(/\/+$/, "", p)
      if (p == "" || p == ".") next
      if (p !~ /^[A-Za-z0-9._+\/-]+$/ || p ~ /^\// || p ~ /(^|\/)\.\.(\/|$)/) { bad("Pfad"); next }
      if (!allowed(p)) { bad("Pfad außerhalb von bin/ und lib/ollama/"); next }
      if (t == "l") {
        if (tg == "" || tg ~ /^\// || tg !~ /^[A-Za-z0-9._+\/-]+$/) { bad("Ziel eines Verweises"); next }
        d = p; if (!sub(/\/[^\/]*$/, "", d)) d = ""
        r = norm(d "/" tg)
        if (r == "" || !allowed(r)) { bad("Verweis zeigt aus dem Programmbaum heraus"); next }
      }
    }
    END { exit failed }'
}
`

// OllamaBackup kopiert Programm und Bibliotheken von Ollama (tar), prüft die Kopfzeilen der Kopie schon jetzt (damit der
// Rückfall später nicht an ihr scheitert) und liefert die Prüfsumme.
func (s svcShell) OllamaBackup(ctx context.Context, dir, prefix string) (string, error) {
	if !svcCleanAbs(dir) || !svcOllamaPrefixOK(prefix) {
		return "", svcFixed("Ungültige Angabe")
	}
	out, err := s.out(ctx, svcTarCheck+`set -eo pipefail
umask 077
mkdir -p -m 700 "$SVC_DIR"
cd "$SVC_PREFIX"
items=(bin/ollama); if [ -d lib/ollama ]; then items+=(lib/ollama); fi
tar -cpf "$SVC_DIR/ollama-prog.tar" -- "${items[@]}"
tar --numeric-owner -tvf "$SVC_DIR/ollama-prog.tar" | tar_check
sha256sum -- "$SVC_DIR/ollama-prog.tar" | cut -d' ' -f1`, map[string]string{"SVC_DIR": dir, "SVC_PREFIX": prefix}, nil)
	if err != nil {
		return "", err
	}
	sum := strings.TrimSpace(out)
	if len(sum) != 64 {
		return "", svcFixed("Die Prüfsumme der Programmkopie fehlt")
	}
	return sum, nil
}

var errZstdMissing = svcFixed("zstd fehlt auf dem Server")

var svcSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// OllamaInstall: Prüfsumme der Datei prüfen (Pflicht), Kopfzeilen des Archivs prüfen, bevor etwas entpackt wird, neben
// dem Programm entpacken, den Baum prüfen (nur Dateien, Ordner, Verweise innerhalb), Besitzer root und feste Modi setzen
// und erst dann tauschen – das alte Programm bleibt bis zum erfolgreichen Austausch liegen und kommt bei einem Fehler
// zurück. Dasselbe Verfahren dient dem Rückfall (Archiv = Kopie vor dem Update).
func (s svcShell) OllamaInstall(ctx context.Context, archive, prefix, sha string) error {
	if !svcCleanAbs(archive) || !svcOllamaPrefixOK(prefix) || !svcSHARe.MatchString(sha) {
		return svcFixed("Ungültige Angabe")
	}
	if strings.HasSuffix(archive, ".tar.zst") {
		if _, err := s.out(ctx, `command -v zstd >/dev/null 2>&1`, nil, nil); err != nil {
			return errZstdMissing
		}
	}
	_, err := s.out(ctx, svcTarCheck+svcOllamaInstallScript, map[string]string{"SVC_ARCHIVE": archive, "SVC_PREFIX": prefix, "SVC_SHA": sha, "SVC_TMPBASE": filepath.ToSlash(s.a.svcCacheBase())}, nil)
	return err
}

// svcOllamaInstallScript (nach svcTarCheck). Exit 7 = zstd fehlt.
const svcOllamaInstallScript = `set -euo pipefail
got=$(sha256sum -- "$SVC_ARCHIVE" | cut -d' ' -f1)
[ "$got" = "$SVC_SHA" ] || { echo "Prüfsumme stimmt nicht" >&2; exit 1; }
case "$SVC_ARCHIVE" in
  *.tgz|*.tar.gz) lst() { tar --numeric-owner -tvzf "$SVC_ARCHIVE"; }; ext() { tar -xzf "$SVC_ARCHIVE" -C "$1" --no-same-owner --no-same-permissions; } ;;
  *.tar) lst() { tar --numeric-owner -tvf "$SVC_ARCHIVE"; }; ext() { tar -xf "$SVC_ARCHIVE" -C "$1" --no-same-owner --no-same-permissions; } ;;
  *.tar.zst)
    command -v zstd >/dev/null 2>&1 || { echo "zstd fehlt" >&2; exit 7; }
    lst() { zstd -dc -- "$SVC_ARCHIVE" | tar --numeric-owner -tv; }; ext() { zstd -dc -- "$SVC_ARCHIVE" | tar -x -C "$1" --no-same-owner --no-same-permissions; } ;;
  *) echo "unbekanntes Archiv" >&2; exit 1 ;;
esac
umask 077
mkdir -p -- "$SVC_TMPBASE"
tmp=$(mktemp -d -p "$SVC_TMPBASE" ollama-x.XXXXXXXX)
trap 'rm -rf -- "$tmp"' EXIT
chmod 700 "$tmp"
lst | tar_check
x="$tmp/x"; mkdir -m 700 "$x"
ext "$x"
if find "$x" ! -type f ! -type d ! -type l -print -quit | grep -q .; then echo "unerlaubter Dateityp" >&2; exit 1; fi
while IFS= read -r l; do
  t=$(readlink -- "$l")
  case "$t" in /*) echo "absoluter Verweis" >&2; exit 1 ;; esac
  r=$(realpath -m -- "$(dirname -- "$l")/$t")
  case "$r" in "$x"/bin|"$x"/bin/*|"$x"/lib/ollama|"$x"/lib/ollama/*) ;; *) echo "Verweis zeigt aus dem Programmbaum heraus" >&2; exit 1 ;; esac
done < <(find "$x" -type l)
[ -f "$x/bin/ollama" ] || { echo "bin/ollama fehlt" >&2; exit 1; }
chown -R -h root:root -- "$x"
find "$x" -type d -exec chmod 0755 {} +
find "$x" -type f -perm /111 -exec chmod 0755 {} +
find "$x" -type f ! -perm /111 -exec chmod 0644 {} +
P="$SVC_PREFIX"
rm -rf -- "$P/bin/ollama.pdh-new" "$P/lib/ollama.pdh-new" "$P/bin/ollama.pdh-old" "$P/lib/ollama.pdh-old"
cp -a -- "$x/bin/ollama" "$P/bin/ollama.pdh-new"
newlib=0
if [ -d "$x/lib/ollama" ]; then cp -a -- "$x/lib/ollama" "$P/lib/ollama.pdh-new"; newlib=1; fi
undo() {
  [ -e "$P/bin/ollama.pdh-old" ] && mv -fT -- "$P/bin/ollama.pdh-old" "$P/bin/ollama"
  if [ -e "$P/lib/ollama.pdh-old" ]; then rm -rf -- "$P/lib/ollama"; mv -T -- "$P/lib/ollama.pdh-old" "$P/lib/ollama"; fi
  rm -rf -- "$P/bin/ollama.pdh-new" "$P/lib/ollama.pdh-new"
}
mv -T -- "$P/bin/ollama" "$P/bin/ollama.pdh-old"
if ! mv -T -- "$P/bin/ollama.pdh-new" "$P/bin/ollama"; then undo; exit 1; fi
if [ "$newlib" = 1 ]; then
  if [ -e "$P/lib/ollama" ]; then
    if ! mv -T -- "$P/lib/ollama" "$P/lib/ollama.pdh-old"; then undo; exit 1; fi
  fi
  if ! mv -T -- "$P/lib/ollama.pdh-new" "$P/lib/ollama"; then undo; exit 1; fi
fi
rm -rf -- "$P/bin/ollama.pdh-old" "$P/lib/ollama.pdh-old"`

func (s svcShell) Systemctl(ctx context.Context, args ...string) (string, error) {
	if len(args) != 2 || args[1] != "ollama" {
		return "", svcFixed("nicht erlaubt")
	}
	switch args[0] {
	case "stop", "start", "restart", "is-active":
	default:
		return "", svcFixed("nicht erlaubt")
	}
	return s.out(ctx, `systemctl "$SVC_VERB" ollama`, map[string]string{"SVC_VERB": args[0]}, nil)
}

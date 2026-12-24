package grafanadb

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Erneutes Ausführen von install-grafana.sh darf die laufende Grafana-Version nie zurückstufen: Eine ältere Version kommt
// mit den Daten der neueren nicht zurecht. Der Abschnitt „image-wahl“ läuft hier echt in bash, docker ist nachgestellt.
func TestInstallScriptNeverDowngradesGrafana(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	b, err := os.ReadFile("../../../scripts/install-grafana.sh")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	_, rest, ok := strings.Cut(src, "# >>> image-wahl\n")
	block, _, ok2 := strings.Cut(rest, "# <<< image-wahl\n")
	if !ok || !ok2 {
		t.Fatal("Abschnitt image-wahl fehlt")
	}
	const running = "grafana/grafana-oss:13.0.1"
	for _, c := range []struct{ name, pin, env, running, want string }{
		{"neu", "", "", "", "grafana/grafana-oss:11.2.0 0"},
		{"läuft schon", "", "", running, running + " 1"},
		{"Festlegung", "grafana/grafana-oss:12.1.0", "", running, "grafana/grafana-oss:12.1.0 0"},
		{"Vorgabe", "grafana/grafana-oss:12.1.0", "grafana/grafana-oss:13.0.2", running, "grafana/grafana-oss:13.0.2 0"},
	} {
		dir := t.TempDir()
		if c.pin != "" {
			if err := os.WriteFile(dir+"/grafana.image", []byte(c.pin+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		script := "set -Eeuo pipefail\nname=pdh-grafana\npin_file=grafana.image\n" +
			"docker() { [[ -n \"$FAKE_RUNNING\" ]] || return 1; printf '%s\\n' \"$FAKE_RUNNING\"; }\n" +
			block + "printf '%s %s' \"$image\" \"$keep_image\"\n"
		cmd := exec.Command(bash, "-c", script)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PDH_GRAFANA_IMAGE="+c.env, "FAKE_RUNNING="+c.running)
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != c.want {
			t.Errorf("%s: %q (%v), erwartet %q", c.name, out, err, c.want)
		}
	}
}

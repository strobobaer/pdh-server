package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scripts/pdh-ip-wechsel.sh: Netze aus dem PDH, Firewall-Regeln, nginx und Nextcloud. Alle Systembefehle sind
// Attrappen, alle Dateien liegen unter PDH_IP_ROOT. Der Adresswechsel selbst gehört pdh-static-ip.sh (eigene Tests).
func TestIPWechselScript(t *testing.T) {
	bash := findBash(t)
	pyBin := ""
	for _, n := range []string{"python3", "python"} { // unter Windows kann python3 nur der Verweis auf den Store sein
		if p, err := exec.LookPath(n); err == nil && exec.Command(p, "-I", "-c", "import json").Run() == nil {
			pyBin = p
			break
		}
	}
	if pyBin == "" {
		t.Skip("python fehlt")
	}
	script, _ := filepath.Abs("../../scripts/pdh-ip-wechsel.sh")
	const stubs = `
source "$SKRIPT"
NC_DIR="$R/nc"
have() { case "$1" in flock) return 1 ;; ufw|nginx) return 0 ;; *) command -v "$1" >/dev/null 2>&1 ;; esac; }
ip() { case "$*" in
  "-4 route show default"*) echo "default via 10.90.90.1 dev eth0" ;;
  *addr*) echo "2: eth0    inet 10.90.90.21/24 scope global eth0" ;;
  "link show tailscale0") return 0 ;;
esac; }
ss() { echo "0 0 10.90.90.21:22 10.1.3.66:50000"; echo "0 0 10.90.90.21:22 10.90.90.7:50001"; }
sshd() { echo "port 22"; }
ufw() { if [[ "$*" == "show added" ]]; then cat "$R/regeln"; else echo "ufw $*" >>"$R/log"; fi; }
nginx() { return 0; }
systemctl() { echo "systemctl $*" >>"$R/log"; }
timeout() { shift; "$@"; }
runuser() { [[ "$*" == *net_segments* ]] && cat "$R/netze.json"; return 0; }
occ() { case "$*" in
  "config:system:get trusted_domains --output=json") cat "$R/td.json" ;;
  config:system:get*) ;;
  *) echo "occ $*" >>"$R/log" ;;
esac; }
pruefen() { :; }
`
	run := func(t *testing.T, args ...string) (dir, out string, err error) {
		t.Helper()
		dir = t.TempDir()
		write := func(name, s string) {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write("nc/occ", "")
		write("td.json", `["10.10.0.3","core.example","10.10.0.30"]`)
		write("log", "")
		write("regeln", "Added user rules:\nufw allow from 10.10.0.0/24 to any port 1898 proto tcp comment 'PDH 10.10.0.0/24'\n"+
			"ufw allow from 10.10.0.0/24 to any port 22 proto tcp comment 'PDH 10.10.0.0/24'\nufw allow 5000/tcp\n")
		write("netze.json", `[{"name":"Büro","purpose":"","vlan":10,"subnet":"10.10.10.1/24","extra":["10.10.11.0/24"]},
{"name":"Gäste","purpose":"","vlan":90,"subnet":"192.168.90.0/24","extra":[]},{"name":"Alles","purpose":"","vlan":2,"subnet":"0.0.0.0/0","extra":[]},
{"name":"Öffentlich","purpose":"","vlan":3,"subnet":"8.8.8.0/24","extra":[]},{"name":"Bad'; rm","purpose":"","vlan":4,"subnet":"10.4.0.0/24; reboot","extra":null}]`)
		write("etc/nginx/conf.d/nc.conf", "server {\n  server_name 10.10.0.3 localhost;\n  # server_name 10.10.0.3;\n  server_name 10.10.0.30;\n}\n")
		write("lauf.sh", stubs+"\nmain \"$@\"\n")
		cmd := exec.Command(bash, append([]string{filepath.ToSlash(filepath.Join(dir, "lauf.sh"))}, args...)...)
		cmd.Env = append(os.Environ(), "PDH_IP_ROOT="+filepath.ToSlash(dir), "SKRIPT="+filepath.ToSlash(script), "PDH_PYTHON="+filepath.ToSlash(pyBin))
		b, err := cmd.CombinedOutput()
		return dir, string(b), err
	}
	read := func(dir, name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		return string(b)
	}

	t.Run("Dienste nachziehen", func(t *testing.T) {
		dir, out, err := run(t, "--nur-dienste", "--alt", "10.10.0.3", "--netze", "172.24.10.5/24", "--ja")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		log := read(dir, "log")
		for _, n := range []string{"10.90.90.0/24", "10.10.10.0/24", "10.10.11.0/24", "172.24.10.0/24", "100.64.0.0/10"} {
			for _, p := range []string{"80", "443", "1898", "8090"} {
				if want := "ufw allow from " + n + " to any port " + p + " proto tcp comment PDH " + n + "\n"; !strings.Contains(log, want) {
					t.Errorf("fehlt: %s", want)
				}
			}
		}
		// SSH: eigenes Netz, Tailscale und die offene Verbindung von außerhalb – nicht die VLANs
		for n, want := range map[string]bool{"10.90.90.0/24": true, "100.64.0.0/10": true, "10.1.3.66": true, "10.90.90.7": false, "10.10.10.0/24": false} {
			if got := strings.Contains(log, "ufw allow from "+n+" to any port 22 "); got != want {
				t.Errorf("SSH aus %s: %v", n, got)
			}
		}
		for _, bad := range []string{"192.168.90", "0.0.0.0/0", "8.8.8", "10.4.0", "reboot", "ufw --force delete", "ufw enable", "5000"} {
			if strings.Contains(log, bad) {
				t.Errorf("%q darf nicht vorkommen:\n%s", bad, log)
			}
		}
		if !strings.Contains(out, "Gastnetz") {
			t.Errorf("Gastnetz nicht genannt:\n%s", out)
		}
		if got := read(dir, "etc/nginx/conf.d/nc.conf"); got != "server {\n  server_name 10.90.90.21 localhost;\n  # server_name 10.10.0.3;\n  server_name 10.10.0.30;\n}\n" {
			t.Errorf("nginx:\n%s", got)
		}
		if !strings.Contains(log, "occ config:system:set trusted_domains 0 --value=10.90.90.21\n") || strings.Contains(log, "trusted_domains 2") {
			t.Errorf("Nextcloud:\n%s", log)
		}
	})
	t.Run("Gäste und SSH nur auf Wunsch", func(t *testing.T) {
		dir, out, err := run(t, "--vlans", "--gaeste", "--ssh-vlans", "--ohne", "10.10.11.0/24", "--ja")
		log := read(dir, "log")
		if err != nil || !strings.Contains(log, "from 192.168.90.0/24 to any port 8090 ") || !strings.Contains(log, "from 10.10.10.0/24 to any port 22 ") ||
			strings.Contains(log, "10.10.11.0") || strings.Contains(log, "occ ") || strings.Contains(log, "systemctl") {
			t.Errorf("%v\n%s\n%s", err, out, log)
		}
	})
	t.Run("ohne Bestätigung passiert nichts", func(t *testing.T) {
		dir, out, err := run(t, "--nur-dienste")
		if err == nil || read(dir, "log") != "" || !strings.Contains(out, "nichts geändert") {
			t.Errorf("%v\n%s", err, out)
		}
	})
	t.Run("falsche Eingaben", func(t *testing.T) {
		for _, a := range [][]string{{"--neu", "10.0.0.5", "--gw", "10.0.0.1", "--ja"}, {"--neu", "10.0.0.5/24", "--gw", "10.1.0.1", "--ja"},
			{"--netze", "x", "--vlans", "--ja"}, {"--sekunden", "5", "--vlans", "--ja"}, {"--neu", "10.0.0.5/24", "--nur-dienste", "--ja"}} {
			if dir, out, err := run(t, a...); err == nil || read(dir, "log") != "" {
				t.Errorf("%v angenommen:\n%s", a, out)
			}
		}
	})
}

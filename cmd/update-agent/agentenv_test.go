package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAgentEnvTrusted(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "update-agent.env")
	if ok, _ := agentEnvTrusted(p); ok {
		t.Fatal("fehlende Datei gilt als vertrauenswürdig")
	}
	if err := os.WriteFile(p, []byte("PDH_UPDATE_AGENT_TOKEN=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		if ok, why := agentEnvTrusted(p); !ok {
			t.Fatalf("0600 root: %s", why)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
		if ok, why := agentEnvTrusted(p); ok || !strings.Contains(why, "0600") {
			t.Fatalf("0644 muss abgelehnt werden: %v %q", ok, why)
		}
		link := filepath.Join(dir, "link.env")
		if err := os.Symlink(p, link); err == nil {
			if ok, _ := agentEnvTrusted(link); ok {
				t.Fatal("symbolischer Link gilt als vertrauenswürdig")
			}
		}
	}
}

// Ohne eigene Datei (ältere Einrichtung) liest der Agent wie bisher die .env des PDH; mit ihr nur noch die drei geprüften Werte.
func TestPDHEnvReadsOnlyAllowedKeysWithOwnEnv(t *testing.T) {
	repo := t.TempDir()
	env := "PDH_DATABASE_PASSWORD=aus-der-env\nPDH_UPDATE_BRANCH=feature-x\nPDH_SERVER_PORT=8123\nLD_PRELOAD=/tmp/boese.so\n"
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PDH_DATABASE_PASSWORD", "aus-der-einheit")
	old := &updateAgent{repoDir: repo}
	if got := old.pdhEnv("PDH_DATABASE_PASSWORD"); got != "aus-der-env" {
		t.Errorf("alter Weg: %q", got)
	}
	own := &updateAgent{repoDir: repo, envOwn: true}
	if got := own.pdhEnv("PDH_DATABASE_PASSWORD"); got != "aus-der-einheit" {
		t.Errorf("eigene Datei: Passwort darf nicht aus der .env des PDH kommen, ist %q", got)
	}
	if got := own.pdhEnv("PDH_UPDATE_BRANCH"); got != "feature-x" {
		t.Errorf("Update-Zweig weiter aus der .env: %q", got)
	}
	if got := own.pdhEnv("PDH_SERVER_PORT"); got != "8123" {
		t.Errorf("Port weiter aus der .env: %q", got)
	}
	if got := own.pdhEnv("LD_PRELOAD"); got != "" {
		t.Errorf("nicht erlaubter Schlüssel aus der .env: %q", got)
	}
}

func TestSetupAgentEnvOnlyForRootSystemd(t *testing.T) {
	t.Setenv("PDH_UPDATE_AGENT_ENV", filepath.Join(t.TempDir(), "gibt-es-nicht"))
	if setupAgentEnv("docker") {
		t.Error("Docker-Betrieb darf die eigene Datei nicht verlangen")
	}
	if os.Geteuid() != 0 && setupAgentEnv("systemd") {
		t.Error("ohne root bleibt alles wie bisher")
	}
}

// Skripte: Syntax, Datei des Agenten, Bau nur aus git archive, nie root-Schreiben in den Checkout, Agent aus root-Ablage.
func TestInstallScriptsRootHardening(t *testing.T) {
	u := readRepoFile(t, "../../install-update-agent.sh")
	drBashSyntax(t, "install-update-agent", u)
	for _, want := range []string{
		"agent_env=/etc/pdh/update-agent.env", "EnvironmentFile=-$agent_env", "Environment=PDH_UPDATE_AGENT_ENV=$agent_env",
			`as_checkout_owner mv -f "$repo_dir/bin/$f.neu" "$repo_dir/bin/$f"`, `GOENV=off`, `trap 'rm -f "${new_env:-}"`,
		"chmod 0600 \"$new_env\"", "chown root:root \"$new_env\"", "git_owner archive --format=tar", "core.hooksPath=/dev/null", "GIT_NO_REPLACE_OBJECTS=1", "core.fsmonitor=false", "env_line()", "Abbruch, nichts geaendert:", "[[ -d /etc/pdh ]] || install -d",
		"as_checkout_owner", `install -m 0755 "$build_tmp/out/update-agent" /usr/local/bin/pdh-update-agent`,
		"set_env_value PDH_UPDATE_AGENT_TOKEN",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("install-update-agent.sh: %q fehlt", want)
		}
	}
	for _, bad := range []string{"EnvironmentFile=$env_file", `(cd "$repo_dir" && go build`, `> "$repo_dir/bin/pdh"`, "\n        sed -i \"s|^${key}"} {
		if strings.Contains(u, bad) {
			t.Errorf("install-update-agent.sh enthält noch %q", bad)
		}
	}
	// Die Werte der Einheit stehen nie in der Ausgabe.
	if strings.Contains(u, `echo "$token"`) || strings.Contains(u, `echo "$value"`) {
		t.Error("install-update-agent.sh gibt Werte aus")
	}

	s := readRepoFile(t, "../../install_update.sh")
	for _, want := range []string{
		`archive_target "$build_tmp/src"`, `reset_root_go_env`, `agent_unit_has_own_env`, `scripts_dir="$trust_dir/scripts"`, `Uebergang: Bau des alten Skripts`,
		`(cd "$build_tmp/src" && go build -buildvcs=false -trimpath -ldflags="-s -w -X main.buildCommit=$target" -o "$build_tmp/out/pdh" ./cmd/server)`,
		`install -m 0755 "$stage_dir/update-agent" "$agent_bin"`, "stage_dir=/var/lib/pdh-build/stage",
		`as_checkout_owner mkdir -p "$bin_dir"`, `as_checkout_owner mv -f "$bin_dir/pdh.neu" "$bin_dir/pdh"`,
		`printf '%s\n' "$target" > "$stage_dir/.built-commit"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("install_update.sh: %q fehlt", want)
		}
	}
	for _, bad := range []string{`(cd "$repo_dir" && go build`, `install -m 0755 "$repo_dir/bin/update-agent" "$agent_bin"`,
		`> "$bin_dir/.built-commit"` + "\n    fi", `>> "$repo_dir/.env" 2>/dev/null || true`} {
		if strings.Contains(s, bad) {
			t.Errorf("install_update.sh enthält noch %q", bad)
		}
	}
	// Der Bau steht nach der Zielprüfung und vor dem Austausch.
	if b, m := strings.Index(s, `"$build_tmp/out/update-agent" ./cmd/update-agent`), strings.Index(s, `as_checkout_owner mv -f "$bin_dir/pdh.neu"`); b < 0 || m < b {
		t.Errorf("Bau (%d) muss vor dem Austausch (%d) stehen", b, m)
	}

	h := readRepoFile(t, "../../scripts/install-pdh-ha.sh")
	drBashSyntax(t, "install-pdh-ha", h)
	for _, want := range []string{`prebuilt="$stage_dir/pdh-ha.neu"`, `archive --format=tar "$build_commit"`, "/var/lib/pdh-build/stage", "PDH_BUILD_COMMIT", "core.attributesFile=/dev/null", "GOENV=off", "core.hooksPath=/dev/null", `git_owner show "$build_commit:VERSION"`, `trap 'rm -rf "${src_tmp:-}"`} {
		if !strings.Contains(h, want) {
			t.Errorf("install-pdh-ha.sh: %q fehlt", want)
		}
	}
	if strings.Contains(h, `(cd "$repo_dir" && go build`) || strings.Contains(h, `prebuilt="$repo_dir/bin/pdh-ha.neu"`) {
		t.Error("install-pdh-ha.sh baut noch im Arbeitsordner bzw. legt die gebaute Datei dort ab")
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// inetShell führt die Funktionen des Skripts (alles vor der Auswahl des Befehls) mit nachgestellten Befehlen aus.
// $R ist die Wurzel; dort liegen LIB, PROXY, VAR und UNITS.
func inetShell(t *testing.T, prep, run string) string {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash fehlt")
	}
	root := filepath.ToSlash(t.TempDir())
	s, _, ok := strings.Cut(string(inetScriptLF()), "\n[[ $EUID == 0 ]]")
	if !ok {
		t.Fatal("Ende der Funktionen nicht gefunden")
	}
	if len(root) > 1 && root[1] == ':' { // Git Bash
		root = "/" + strings.ToLower(root[:1]) + root[2:]
	}
	for _, d := range []string{"/usr/local/lib/pdh-internet", "/etc/pdh-internet", "/var/lib/pdh-internet", "/usr/local/sbin/pdh-internet", "/run/pdh-internet", "/etc/pdh/ha", "/etc/pdh/internet"} {
		s = strings.ReplaceAll(s, d, root+d)
	}
	f := filepath.Join(t.TempDir(), "probe.sh")
	text := s + "\nR=" + root + "\nmkdir -p $LIB $PROXY $VAR $JOB ${SELF%/*}\nlock() { :; }\n" + prep + "\n" + run + "\n"
	if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := exec.Command(bash, filepath.ToSlash(f)).CombinedOutput()
	return strings.TrimSpace(string(out))
}

// Ein Wechsel des Vermittler-Programms behält die zuletzt gestartete Fassung, bis die neue wirklich läuft.
func TestInetScriptRelaySwitch(t *testing.T) {
	// relay_up startet nur Programme, in denen „gut“ steht
	prep := `relay_up() { echo "Start $(tail -1 $LIB/vermittler)" >>$R/starts; [[ $AUS != 1 ]] && grep -q gut $LIB/vermittler; }
systemctl() { :; }
AUS=0
prog() { printf '#!/bin/sh\n%s\n' "$2" >"$1"; chmod 755 "$1"; }
touch $PROXY/conf $PROXY/unit; prog $LIB/vermittler gut-1; prog $R/gut2 gut-2; prog $R/kaputt kaputt
zeig() { echo "$(tail -1 $LIB/vermittler) $(ls $LIB | grep -c 'vermittler\.')"; }`
	for _, c := range []struct{ name, run, want string }{
		{"neu startet", `(cmd_abgleich $R/gut2); zeig`, "Vermittler abgeglichen.\ngut-2 0"},
		{"neu startet nicht", `(cmd_abgleich $R/kaputt) 2>&1; zeig; tail -1 $R/starts`, "Der Vermittler startet mit dem neuen Programm nicht, der bisherige läuft weiter.\ngut-1 0\nStart gut-1"},
		{"auch der bisherige nicht", `AUS=1; (cmd_abgleich $R/kaputt) 2>&1; zeig`, "Der Vermittler startet weder mit dem neuen noch mit dem bisherigen Programm. Der Server versucht es weiter.\ngut-1 0"},
		{"zweimal unterbrochen", `relay_up() { exit 9; }; (cmd_abgleich $R/kaputt); (cmd_abgleich $R/kaputt)
relay_up() { grep -q gut $LIB/vermittler; }; (cmd_abgleich $R/kaputt) 2>&1; zeig`, "Der Vermittler startet mit dem neuen Programm nicht, der bisherige läuft weiter.\ngut-1 0"},
		{"unterbrochen, dann dasselbe Programm", `relay_up() { exit 9; }; (cmd_abgleich $R/gut2)
relay_up() { echo gestartet; }; (cmd_abgleich $R/gut2); zeig`, "gestartet\nVermittler abgeglichen.\ngut-2 0"},
		{"halbe Sicherung", `echo halb >$LIB/vermittler.alt.neu; (cmd_abgleich $R/kaputt) >/dev/null 2>&1; zeig`, "gut-1 0"},
		// eine Änderung am Proxy nach einem Update bringt auch das neue Programm mit
		{"Ändern mit unbrauchbarem Programm", `put() { :; }; J[agent]=$R/kaputt; sync_proxy && echo ok; zeig`, "ok\ngut-1 0"},
		{"erstes Eintragen", `put() { :; }; rm $LIB/vermittler; J[agent]=$R/kaputt; sync_proxy || echo "$WHY"`, "Die Verbindung zum Proxy startet auf diesem Server nicht (z. B. in einem LXC-Container)."},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
}

// Lässt sich Nextcloud gerade nicht lesen, schreibt das PDH dort nichts und holt es nach.
func TestInetScriptNextcloudReadError(t *testing.T) {
	// occ: Werte in $R/proxy und $R/proxyexclude, $KAPUTT = Schlüssel, der sich nicht lesen lässt
	prep := `KAPUTT="" ART=""
occ() {
  case $1 in
    config:system:get)
      if [[ $KAPUTT == "$2" ]]; then
        [[ $ART != text ]] || { echo "Nextcloud ist gerade nicht erreichbar"; return 0; }
        return 124
      fi
      if [[ -f $R/$2 ]]; then cat "$R/$2"; elif [[ ${3:-} == --default-value=* ]]; then echo "${3#*=}"; else return 1; fi ;;
    config:system:delete) echo "gelöscht $2" >>$R/geschrieben; rm -f "$R/$2" ;;
  esac
}
nc_list() { return 0; }
runuser() { :; }
timeout() { cat >>$R/geschrieben; echo proxy >>$R/geschrieben; printf '%s\n' 127.0.0.1:3129 >$R/proxy; printf '%s\n' "${neu[@]}" >$R/proxyexclude; }
d=$R u=www-data; neu=(von-hand.example .firma.example)
printf '%s\n' 127.0.0.1:3129 .firma.example >$PROXY/nc
echo von-hand.example >$R/proxyexclude
zeig() { echo "offen=$NC_OPEN $(cat $R/geschrieben 2>/dev/null | wc -l) $(tr '\n' ' ' <$R/proxyexclude)"; }`
	for _, c := range []struct{ name, run, want string }{
		{"lesbar", `nc_proxy; zeig`, "offen=0 1 von-hand.example .firma.example"},
		{"Ausnahmen nicht lesbar", `KAPUTT=proxyexclude; nc_proxy; zeig`, "offen=1 0 von-hand.example"},
		{"Ausnahmen: Meldung statt Wert", `KAPUTT=proxyexclude ART=text; nc_proxy; zeig`, "offen=1 0 von-hand.example"},
		{"Proxy nicht lesbar", `KAPUTT=proxy; nc_proxy; zeig`, "offen=1 0 von-hand.example"},
		{"Entfernen, Ausnahmen nicht lesbar", `rm $PROXY/nc; echo 127.0.0.1:3129 | tee $R/proxy >$VAR/nc-proxy; echo .firma.example >$VAR/nc-proxyexclude
KAPUTT=proxyexclude; nc_proxy; zeig; cat $R/proxy $VAR/nc-proxyexclude`, "offen=1 0 von-hand.example \n127.0.0.1:3129\n.firma.example"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%q\nerwartet:\n%q", c.name, got, c.want)
		}
	}
}

// Im Verbund startet das Skript das PDH nur neu, wenn es läuft: Am passiven Server käme sonst ein zweites PDH hoch.
func TestInetScriptClusterRestart(t *testing.T) {
	prep := `systemctl() { [[ $1 == show ]] && { [[ $4 == pdh.service || $5 == pdh.service ]] && echo "$PDH" || echo active; return; }; echo "$*"; }
relay_off() { :; }`
	const agent = "reset-failed pdh-update-agent.service\nrestart pdh-update-agent.service"
	for _, c := range []struct{ name, run, want string }{
		{"passiv", `mkdir -p ${NODE%/*}; echo {} >$NODE; PDH=inactive; restart_services`, agent},
		{"passiv, abgestürzt", `mkdir -p ${NODE%/*}; echo {} >$NODE; PDH=failed; restart_services`, agent},
		{"aktiv", `mkdir -p ${NODE%/*}; echo {} >$NODE; PDH=active; restart_services`, agent + "\ntry-restart pdh.service"},
		{"Einzelserver, abgestürzt", `PDH=failed; restart_services`, agent + "\nreset-failed pdh.service\nrestart pdh.service"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
}

// Nextcloud ändert nur der aktive Server; die Merker gehen mit dessen Dateien zum anderen.
func TestInetScriptClusterNextcloud(t *testing.T) {
	prep := `mkdir -p ${NODE%/*} $R/nc; echo {} >$NODE; touch $R/nc/occ; echo $R/nc >$VAR/nextcloud; S[action]=proxy_set
runuser() { echo "$ROLLE"; }
timeout() { shift; "$@"; }
stat() { echo root; }`
	for _, c := range []struct{ name, run, want string }{
		{"passiv", `ROLLE=t; NC_OPEN=1; sync_nextcloud; echo "$NC_OPEN$NC_WARN"`, "0"},
		{"unklar", `ROLLE=; sync_nextcloud; echo "$NC_OPEN$NC_WARN"`, "1 Nextcloud antwortet nicht: Dort ist die Änderung nicht eingetragen."},
		{"aktiv", `ROLLE=f; sync_nextcloud; echo "$NC_OPEN$NC_WARN"`, "0 Nextcloud: Das Verzeichnis gehört root oder ist eine Verknüpfung, dort ändert das PDH nichts."},
		{"Merker umziehen", `echo eins >$VAR/nc-proxy; echo zwei >$VAR/nc-proxyexclude; nc_place; ls $VAR; ls $ncv; rm $NODE; nc_place; ls $VAR; ls $R/etc/pdh/internet-nextcloud`,
			"nextcloud\nnc-proxy\nnc-proxyexclude\nnc-proxy\nnc-proxyexclude\nnextcloud"},
		{"Merker des anderen Servers gehen vor", `echo alt >$VAR/nc-proxy; mkdir -p $R/etc/pdh/internet-nextcloud; echo neu >$R/etc/pdh/internet-nextcloud/nc-proxy; nc_place; cat $ncv/nc-proxy; ls $VAR`, "neu\nnextcloud"},
		{"nach der Übernahme, hier nie etwas eingetragen", `ROLLE=f; load() { :; }; sync() { :; }; sync_nextcloud() { echo abgleichen; }; watch_on() { :; }; watch_off() { :; }
(cmd_nextcloud); echo; mkdir -p $R/etc/pdh/internet-nextcloud; echo x >$R/etc/pdh/internet-nextcloud/nc-proxy; (cmd_nextcloud); grep phase $VAR/state`, "abgleichen\nNextcloud abgeglichen."},
		{"nach der Übernahme, noch passiv", `ROLLE=t; S[phase]=confirmed; load() { :; }; (cmd_nextcloud) 2>&1`, "Dieser Server ist nicht der aktive."},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
}

// Eine wiederholte Rücknahme startet nichts ein zweites Mal neu.
func TestInetScriptRepeatedUndo(t *testing.T) {
	prep := `set_state() { :; }
sync_system() { ((OK)); }
retries() { :; }
wait_agent() { :; }
restart_services() { echo Dienste; }
restart_docker() { echo Docker; }
docker_later() { :; }
docker_run() { :; }
watch_on() { :; }
watch_done() { :; }
forget_login() { :; }
speichern=1
save() { while (($# > 1)); do S[$1]=$2; shift 2; done; ((speichern)) || [[ ${S[phase]} != restored && ${S[phase]} != off ]]; }
load() { :; }
S[id]=ab S[phase]=wait
c=zurueck OK=1`
	for _, c := range []struct{ name, run, want string }{
		{"einmal", `cmd_zurueck --id ab | grep -c Dienste`, "1"},
		{"Zustand nicht gespeichert, dann noch einmal", `speichern=0; cmd_zurueck --id ab 2>/dev/null; S[phase]=restore_failed; cmd_zurueck --id ab 2>/dev/null; speichern=1; cmd_zurueck --id ab >/dev/null; echo "${S[phase]}"`, "Dienste\nrestored"},
		{"Docker kommt dazu", `speichern=0; cmd_zurueck 2>/dev/null; S[phase]=restore_failed; cmd_zurueck --docker 2>/dev/null; cmd_zurueck --docker 2>/dev/null; echo Ende`, "Dienste\nDienste\nDocker\nEnde"},
		{"alles entfernen, zweimal", `speichern=0; SELF=$R/x; cmd_aus 2>/dev/null; S[phase]=restore_failed; cmd_aus 2>/dev/null; echo Ende`, "Dienste\nEnde"},
		{"neue Rücknahme", `echo "fertig ab" >$JOB/zurueck-fertig; S[phase]=confirmed; mkdir -p $VAR/alt; cmd_zurueck | grep -c Dienste`, "1"},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
}

// Hat der Server seit dem Auftrag die Rolle gewechselt, ändert das Skript nichts.
func TestInetScriptRoleGuard(t *testing.T) {
	prep := `mkdir -p ${NODE%/*} $JOB/neu/proxy; echo {} >$NODE; printf '#!/bin/sh\nexit 0\n' >$R/agent; chmod 755 $R/agent
command() { :; }
check_new() { :; }
db_role() { echo "$ROLLE"; }
watch_on() { echo Wecker; return 1; }
watch_done() { :; }
auftrag() { printf 'id=0123456789abcdef\nfrist=300\nverbund=1\nagent=%s\nrolle=%s\n' $R/agent "$1" >$JOB/auftrag; }`
	const no, on = "Die Rollen im Verbund haben gewechselt. Es wurde nichts geändert.", "Wecker\nDer Wecker für den Rückweg ließ sich nicht stellen. Es wurde nichts geändert."
	for _, c := range []struct{ name, run, want string }{
		{"inzwischen aktiv", `ROLLE=aktiv; auftrag passiv; (cmd_anwenden) 2>&1`, no},
		{"inzwischen passiv", `ROLLE=passiv; auftrag aktiv; (cmd_anwenden) 2>&1`, no},
		{"passend", `ROLLE=passiv; auftrag passiv; (cmd_anwenden) 2>&1`, on},
		{"unklar", `ROLLE=unklar; auftrag passiv; (cmd_anwenden) 2>&1`, on},
		{"Einzelserver", `ROLLE=aktiv; auftrag ""; (cmd_anwenden) 2>&1`, on},
	} {
		if got := inetShell(t, prep, c.run); got != c.want {
			t.Errorf("%s:\n%s\nerwartet:\n%s", c.name, got, c.want)
		}
	}
}

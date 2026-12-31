package main

// SSH-Zugang über Cloudflare: nur lesender Teil. Der Agent fragt den laufenden sshd (Port, Kennwortanmeldung,
// Root-Anmeldung) und ob der Dienst läuft. Er ändert weder sshd noch dessen Einstellungen noch cloudflared und
// liest nie Schlüssel oder Kennwörter (Entwurf 2026-12-16-ssh-cloudflare).

import (
	"context"
	"net/http"
	"strconv"
	"strings"
)

// sshStatus: Antwort von GET /v1/ssh/status. Zeiger = unbekannt (sshd -T ließ sich nicht lesen).
type sshStatus struct {
	Available    bool     `json:"available"`
	Reason       string   `json:"reason,omitempty"`
	Docker       bool     `json:"docker,omitempty"`
	Installed    bool     `json:"installed"`
	Active       bool     `json:"active"`
	Unit         string   `json:"unit,omitempty"`   // ssh | sshd
	Socket       bool     `json:"socket,omitempty"` // Start über ssh.socket
	Ports        []int    `json:"ports,omitempty"`
	PasswordAuth *bool    `json:"password_auth,omitempty"`
	KbdAuth      *bool    `json:"kbd_auth,omitempty"`
	PubkeyAuth   *bool    `json:"pubkey_auth,omitempty"`
	RootLogin    string   `json:"root_login,omitempty"`           // yes | no | prohibit-password | forced-commands-only
	KeyFiles     []string `json:"authorized_keys_file,omitempty"` // AuthorizedKeysFile aus sshd -T
}

const sshDockerMsg = "Im Docker-Betrieb gibt es hier keinen SSH-Dienst, den das PDH freischalten könnte."

// sshParseT liest die Ausgabe von „sshd -T“ (ein Schlüssel und Wert je Zeile, Schlüssel klein).
func sshParseT(out string, st *sshStatus) {
	boolOf := func(v string) *bool { b := v == "yes"; return &b }
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(strings.TrimSpace(line))
		if len(f) < 2 {
			continue
		}
		switch strings.ToLower(f[0]) {
		case "port":
			if p, err := strconv.Atoi(f[1]); err == nil && p > 0 && p < 65536 {
				st.Ports = append(st.Ports, p)
			}
		case "passwordauthentication":
			st.PasswordAuth = boolOf(f[1])
		case "kbdinteractiveauthentication", "challengeresponseauthentication":
			if st.KbdAuth == nil || f[1] == "yes" {
				st.KbdAuth = boolOf(f[1])
			}
		case "pubkeyauthentication":
			st.PubkeyAuth = boolOf(f[1])
		case "authorizedkeysfile":
			st.KeyFiles = append([]string(nil), f[1:]...)
		case "permitrootlogin":
			v := strings.ToLower(f[1])
			if v == "without-password" {
				v = "prohibit-password"
			}
			st.RootLogin = v
		}
	}
}

// sshBuildStatus stellt den Stand zusammen; Fehler einzelner Abfragen machen nur die betroffenen Felder unbekannt.
func (a *updateAgent) sshBuildStatus(ctx context.Context) sshStatus {
	if a.mode != "systemd" {
		return sshStatus{Docker: true, Reason: sshDockerMsg}
	}
	st := sshStatus{Available: true}
	for _, unit := range []string{"ssh", "sshd"} {
		out, err := a.cfdExec(ctx, "systemctl", "is-active", unit)
		if err == nil && strings.TrimSpace(string(out)) == "active" {
			st.Active, st.Unit = true, unit
			break
		}
	}
	if !st.Active { // neuere Ubuntu: nur der Socket läuft, der Dienst startet mit der ersten Verbindung
		for _, unit := range []string{"ssh", "sshd"} {
			out, err := a.cfdExec(ctx, "systemctl", "is-active", unit+".socket")
			if err == nil && strings.TrimSpace(string(out)) == "active" {
				st.Active, st.Socket, st.Unit = true, true, unit
				break
			}
		}
	}
	// „sshd -T“ wertet „Match“-Blöcke nicht aus – die Karte sagt das dazu.
	out, err := a.cfdExec(ctx, "sshd", "-T")
	if err != nil {
		out, err = a.cfdExec(ctx, "/usr/sbin/sshd", "-T")
	}
	if err == nil {
		st.Installed = true
		sshParseT(string(out), &st)
	} else if st.Active {
		st.Installed = true // läuft, aber die Einstellungen sind nicht lesbar – unbekannt statt „aus“
	}
	return st
}

// GET /v1/ssh/status
func (a *updateAgent) sshStatusHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	writeUpdateJSON(w, http.StatusOK, a.sshBuildStatus(ctx))
}

// sshRoutes trägt die Route ein (hinter a.authorized).
func (a *updateAgent) sshRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/ssh/status", a.authorized(http.HandlerFunc(a.sshStatusHandler)))
	mux.Handle("GET /v1/ssh/connector", a.authorized(http.HandlerFunc(a.sshConnectorHandler)))
	a.sshKeyRoutes(mux)
}

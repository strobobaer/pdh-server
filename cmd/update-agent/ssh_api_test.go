package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func sshAgent(mode string, outs map[string]string) *updateAgent {
	a := &updateAgent{mode: mode}
	a.cfdCmd = func(_ context.Context, name string, args ...string) ([]byte, error) {
		key := name + " " + strings.Join(args, " ")
		if v, ok := outs[key]; ok {
			return []byte(v), nil
		}
		return nil, errors.New("nicht da: " + key)
	}
	return a
}

func TestSSHStatusReadsSshd(t *testing.T) {
	a := sshAgent("systemd", map[string]string{
		"systemctl is-active ssh": "active\n",
		"sshd -T": "port 2222\nport 22\npasswordauthentication yes\nkbdinteractiveauthentication no\n" +
			"pubkeyauthentication yes\npermitrootlogin without-password\n",
	})
	st := a.sshBuildStatus(context.Background())
	if !st.Available || !st.Active || !st.Installed || st.Unit != "ssh" {
		t.Fatalf("Zustand: %+v", st)
	}
	if len(st.Ports) != 2 || st.Ports[0] != 2222 {
		t.Errorf("Ports: %v", st.Ports)
	}
	if st.PasswordAuth == nil || !*st.PasswordAuth || st.PubkeyAuth == nil || !*st.PubkeyAuth {
		t.Errorf("Anmeldearten: %+v", st)
	}
	if st.RootLogin != "prohibit-password" {
		t.Errorf("Root: %q", st.RootLogin)
	}
}

func TestSSHStatusNotInstalledAndDocker(t *testing.T) {
	st := sshAgent("systemd", nil).sshBuildStatus(context.Background())
	if st.Installed || st.Active || !st.Available {
		t.Errorf("ohne sshd: %+v", st)
	}
	st = sshAgent("docker", nil).sshBuildStatus(context.Background())
	if st.Available || !st.Docker || st.Reason == "" {
		t.Errorf("Docker: %+v", st)
	}
}

func TestSSHStatusActiveButUnreadable(t *testing.T) {
	st := sshAgent("systemd", map[string]string{"systemctl is-active sshd": "active"}).sshBuildStatus(context.Background())
	if !st.Active || !st.Installed || st.PasswordAuth != nil || st.Unit != "sshd" {
		t.Errorf("unlesbar: %+v", st)
	}
}

func TestSSHStatusSocketActivation(t *testing.T) {
	st := sshAgent("systemd", map[string]string{"systemctl is-active ssh.socket": "active\n"}).sshBuildStatus(context.Background())
	if !st.Active || !st.Socket || !st.Installed || st.Unit != "ssh" {
		t.Errorf("Socket-Start: %+v", st)
	}
}

package sshnode

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func pub(t *testing.T) string {
	t.Helper()
	p, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

func TestKnownHosts(t *testing.T) {
	line := pub(t)
	hk, ok := ParseHostKey([]byte(line + " root@pdh\n"))
	if !ok || hk.Line != line || hk.Type != "ssh-ed25519" {
		t.Fatalf("%+v %v", hk, ok)
	}
	got := KnownHosts([]string{"192.0.2.14", "192.0.2.15", "192.0.2.14"}, []string{"ssh.example.org"}, 22, []HostKey{hk})
	if len(got) != 1 || got[0] != "192.0.2.14,192.0.2.15,ssh.example.org "+line {
		t.Fatalf("%q", got)
	}
	got = KnownHosts([]string{"192.0.2.14", "fd00::1"}, []string{"ssh.example.org"}, 2222, []HostKey{hk})
	if len(got) != 1 || got[0] != "[192.0.2.14]:2222,[fd00::1]:2222,ssh.example.org "+line {
		t.Fatalf("%q", got)
	}
	// Namen mit Leerzeichen, Komma oder Umbruch und unlesbare Schlüssel ergeben keine Zeile
	if got := KnownHosts([]string{"a b", "a,b", "a\nb"}, nil, 22, []HostKey{hk}); got != nil {
		t.Fatalf("%q", got)
	}
	if got := KnownHosts([]string{"a"}, nil, 22, []HostKey{{Line: "ssh-ed25519 kaputt\n* boese"}}); got != nil {
		t.Fatalf("%q", got)
	}
	for _, bad := range []string{"", "x", line + "\n" + line, `command="x" ` + line} {
		if _, ok := ParseHostKey([]byte(bad)); ok {
			t.Fatalf("angenommen: %q", bad)
		}
	}
}

func TestPublicFP(t *testing.T) {
	line := pub(t)
	if l, fp, ok := PublicFP(line + " pdh-ssh-key Michael"); !ok || l != line || !FPRe.MatchString(fp) {
		t.Fatalf("%q %q %v", l, fp, ok)
	}
	for _, bad := range []string{"", line + "\n" + line, `from="*" ` + line, "ssh-ed25519 AAAA", line + "\r" + "x"} {
		if _, _, ok := PublicFP(bad); ok {
			t.Fatalf("angenommen: %q", bad)
		}
	}
}

func TestClipKeepsOwnKeys(t *testing.T) {
	var i Info
	for n := range 60 {
		i.Keys = append(i.Keys, Key{FP: fmt.Sprint(n), Managed: n == 59})
	}
	c := i.Clip()
	if len(c.Keys) != maxKeys || c.More != 20 || !c.Keys[0].Managed || c.Keys[0].FP != "59" {
		t.Fatalf("%d %d %+v", len(c.Keys), c.More, c.Keys[0])
	}
}

func TestCloseSign(t *testing.T) {
	now := time.Now()
	s := CloseSign("geheim", CloseGive, now)
	if strings.Contains(s, "geheim") || !CloseVerify("geheim", CloseGive, s, now.Add(time.Minute)) {
		t.Fatal(s)
	}
	for name, ok := range map[string]bool{
		"anderer Zweck":     CloseVerify("geheim", CloseTake, s, now),
		"anderes Geheimnis": CloseVerify("anders", CloseGive, s, now),
		"leeres Geheimnis":  CloseVerify("", CloseGive, CloseSign("", CloseGive, now), now),
		"zu alt":            CloseVerify("geheim", CloseGive, s, now.Add(6*time.Minute)),
		"unbekannt":         CloseVerify("geheim", "x", CloseSign("geheim", "x", now), now),
		"leer":              CloseVerify("geheim", CloseGive, "", now),
	} {
		if ok {
			t.Errorf("%s angenommen", name)
		}
	}
}

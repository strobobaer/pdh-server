package main

// SSH-Stand dieses Servers für Lebenszeichen und Status: Dienst, zugelassene Schlüssel (nur Fingerabdrücke)
// und öffentliche Host-Schlüssel. Gelesen wird über den Update-Agenten; hier läuft kein eigener Befehl.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"pdh/internal/core/sshnode"
)

var sshEvery = time.Minute

const (
	sshInfoMaxAge = 5 * time.Minute  // älter = unbekannt
	sshInfoMax    = 14 << 10         // mehr gehört nicht ins Lebenszeichen
	sshAgentWait  = 20 * time.Second // je Aufruf des Update-Agenten
)

// agentErr: Antwort des Update-Agenten mit Satz für die Anzeige.
type agentErr struct {
	Code   int
	Reason string
}

func (e *agentErr) Error() string { return e.Reason }

// sshAgentCall ruft den Update-Agenten dieses Servers (nur /v1/ssh/…).
func sshAgentCall(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, sshAgentWait)
	defer cancel()
	base := strings.TrimRight(pdhEnv("PDH_UPDATE_AGENT_URL"), "/")
	if base == "" {
		base = "http://127.0.0.1:8091"
	}
	token := pdhEnv("PDH_UPDATE_AGENT_TOKEN")
	if token == "" {
		return errors.New("Update-Agent ist nicht eingerichtet")
	}
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	code, b, err := (&httpAgent{}).do(ctx, method, base+path, token, body)
	if err != nil {
		return errors.New("Update-Agent nicht erreichbar")
	}
	if code != http.StatusOK {
		var e struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Reason == "" {
			e.Reason = fmt.Sprintf("Update-Agent antwortet mit HTTP %d", code)
		}
		return &agentErr{Code: code, Reason: e.Reason}
	}
	if out == nil {
		return nil
	}
	if json.Unmarshal(b, out) != nil {
		return errors.New("Antwort des Update-Agenten ist unlesbar")
	}
	return nil
}

type agentSSHKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	Managed     bool   `json:"managed"`
	Restricted  bool   `json:"restricted"`
}

type agentSSHKeys struct {
	Available bool          `json:"available"`
	Reason    string        `json:"reason"`
	Account   string        `json:"account"`
	Keys      []agentSSHKey `json:"keys"`
}

// sshHostKeys liest die öffentlichen Host-Schlüssel (*_key.pub), ed25519 zuerst. Private Dateien fasst es nie an.
func sshHostKeys(dir string) []sshnode.HostKey {
	files, _ := filepath.Glob(filepath.Join(dir, "ssh_host_*_key.pub"))
	var out []sshnode.HostKey
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(fh, 16<<10))
		fh.Close()
		if err != nil {
			continue
		}
		if k, ok := sshnode.ParseHostKey(b); ok && k.Type != "ssh-dss" {
			out = append(out, k)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Type == "ssh-ed25519" && out[j].Type != "ssh-ed25519" })
	return out
}

// sshCollect: aktueller Stand dieses Servers.
func (d *daemon) sshCollect(ctx context.Context) *sshnode.Info {
	i := sshnode.Info{At: time.Now()}
	var st struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
		Installed bool   `json:"installed"`
		Active    bool   `json:"active"`
		Ports     []int  `json:"ports"`
	}
	if err := d.sshAgent(ctx, http.MethodGet, "/v1/ssh/status", nil, &st); err != nil {
		i.Reason = err.Error()
	} else {
		i.Known, i.Reason, i.Installed, i.Active, i.Ports = st.Available, st.Reason, st.Installed, st.Active, st.Ports
	}
	var ks agentSSHKeys
	if err := d.sshAgent(ctx, http.MethodGet, "/v1/ssh/key", nil, &ks); err == nil && ks.Available {
		i.KeysOK, i.Account = true, ks.Account
		for _, k := range ks.Keys {
			i.Keys = append(i.Keys, sshnode.Key{FP: k.Fingerprint, Type: k.Type, Comment: k.Comment, Managed: k.Managed, Restricted: k.Restricted})
		}
	} else if err == nil && i.Reason == "" {
		i.Reason = ks.Reason
	}
	i.HostKeys = sshHostKeys(d.sshDir)
	d.lock()
	for _, a := range d.ownAddrsLocked() {
		i.Hosts = append(i.Hosts, sshnode.HostOnly(a))
	}
	d.unlock()
	i = i.Clip()
	if b, err := json.Marshal(i); err != nil || len(b) > sshInfoMax {
		i.More += len(i.Keys)
		i.Keys = nil
	}
	return &i
}

// sshRefresh liest neu; ein Absturz trifft nur diesen Wert.
func (d *daemon) sshRefresh(ctx context.Context) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("ssh: lesen abgebrochen: %v", p)
			d.ownSSH.Store(nil)
		}
	}()
	d.ownSSH.Store(d.sshCollect(ctx))
}

// freshSSH: eigener Stand mit Alter, nil = unbekannt.
func (d *daemon) freshSSH() *sshnode.Info {
	s := d.ownSSH.Load()
	if s == nil {
		return nil
	}
	age := time.Since(s.At)
	if age > sshInfoMaxAge {
		return nil
	}
	cp := *s
	cp.Age = max(age.Seconds(), 0)
	return &cp
}

// sshLoop misst im Minutentakt und stößt die Schlüsselaufträge an (ssh_orders.go).
func (d *daemon) sshLoop(ctx context.Context) {
	go d.sshOrderLoop(ctx)
	wait := min(sshEvery, 3*time.Second)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = sshEvery
		d.lock()
		ok := d.configured && d.node.Kind == "node"
		d.unlock()
		if !ok {
			d.ownSSH.Store(nil)
			continue
		}
		d.sshRefresh(ctx)
	}
}

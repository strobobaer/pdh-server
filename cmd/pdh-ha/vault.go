package main

// Kennwort-Tresor (Vaultwarden) je Rolle: Er läuft nur am aktiven Server. Was gewollt ist, steht in PostgreSQL
// (vaultnode.Query) und wandert mit der Replikation. pdh-ha startet ihn zuletzt und wartet nicht auf ihn, stoppt
// ihn neben den anderen Diensten und höchstens vaultStopWait lang; Fehler sind nur Alarme. Startet ihn jemand
// anderes, lehnt die Startprüfung der Einheit ab (cmd/update-agent/vault_script.go).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"

	"pdh/internal/core/vaultnode"
)

var (
	vaultStopWait  = 2 * time.Second // üblich sind Millisekunden
	vaultStartWait = 5 * time.Second
	// vaultUnitFile gibt es nur, wenn hier der Kennwort-Tresor des PDH eingerichtet oder bereitgestellt ist.
	vaultUnitFile = "/etc/systemd/system/pdh-tresor.service"
	// vaultReadyFile schreibt der Update-Agent (vaultnode.NodeInfo).
	vaultReadyFile = vaultnode.ReadyFile
)

// vaultService: want fragt die Datenbank, ob er laufen soll.
type vaultService struct {
	s    serviceCtl
	r    runner
	cmd  bool // Labor: Skript statt systemctl
	want func(ctx context.Context) bool
}

// newVaultCtl: Labor PDH_HA_VAULT_CMD (Skript wie bei PDH_HA_TUNNEL_CMD) oder, mit PDH_HA_SERVICE_CMD, nichts.
func newVaultCtl(r runner, pg *pgCtl) serviceCtl {
	want := func(ctx context.Context) bool {
		out, err := pg.query(ctx, vaultnode.Query)
		if err != nil {
			return false
		}
		d, err := vaultnode.ParseRow(out)
		return err == nil && !d.ReadOnly && d.Soll == vaultnode.On
	}
	if c := os.Getenv("PDH_HA_VAULT_CMD"); c != "" {
		return vaultService{s: cmdService{r: r, cmd: c}, r: r, cmd: true, want: want}
	}
	if os.Getenv("PDH_HA_SERVICE_CMD") != "" {
		return noService{}
	}
	return vaultService{s: systemdService{r: r, unit: vaultnode.Unit}, r: r, want: want}
}

func (v vaultService) here() bool {
	if v.cmd {
		return true
	}
	_, err := os.Lstat(vaultUnitFile)
	return err == nil
}

func (v vaultService) Start(ctx context.Context) error {
	if !v.here() || v.s.Active(ctx) || !v.want(ctx) {
		return nil
	}
	if v.cmd {
		return v.s.Start(ctx)
	}
	_, err := v.r.Run(ctx, []string{"systemctl", "start", "--no-block", vaultnode.Unit}, nil, nil)
	return err
}

func (v vaultService) Stop(ctx context.Context) error {
	if !v.here() {
		return nil
	}
	err := v.s.Stop(ctx)
	if err == nil || ctx.Err() == nil || v.cmd {
		return err
	}
	// Er hängt: hart beenden, damit er nicht neben dem neuen aktiven Server weiterläuft. Verloren geht nichts – was
	// die Datenbank bestätigt hat, ist dort sicher.
	kctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), vaultStopWait)
	defer cancel()
	if _, kerr := v.r.Run(kctx, []string{"systemctl", "kill", "--signal=SIGKILL", vaultnode.Unit}, nil, nil); kerr != nil {
		return errors.New("er reagiert nicht und ließ sich nicht beenden")
	}
	return nil
}

func (v vaultService) Restart(ctx context.Context) error { return v.Start(ctx) }

func (v vaultService) Active(ctx context.Context) bool { return v.here() && v.s.Active(ctx) }

func (v vaultService) AutostartOn(ctx context.Context) bool {
	ac, ok := v.s.(autostartChecker)
	return ok && v.here() && ac.AutostartOn(ctx)
}

// SetAutostart einschalten nur, wenn der Tresor laufen soll (Rückkehr zum Einzelbetrieb).
func (v vaultService) SetAutostart(ctx context.Context, on bool) error {
	if !v.here() || on && !v.want(ctx) {
		return nil
	}
	return v.s.SetAutostart(ctx, on)
}

// vaultStart kehrt zurück, ohne auf den Dienst zu warten.
func (a *pgActor) vaultStart(ctx context.Context) {
	if a.vault == nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, vaultStartWait)
	defer cancel()
	a.ncNote("tresor-start", "Kennwort-Tresor nicht gestartet: ", a.vault.Start(cctx))
}

// vaultStop beginnt mit dem Stoppen und liefert das Warten darauf. Bleibt der Dienst hängen, wird er
// beendet; an der Datenbank kann er nach dem Abschotten nichts mehr ändern, und der nächste Abgleich stoppt ihn erneut.
func (a *pgActor) vaultStop(ctx context.Context) (wait func()) {
	if a.vault == nil {
		return func() {}
	}
	cctx, cancel := context.WithTimeout(ctx, vaultStopWait)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		a.ncNote("tresor-stop", "Kennwort-Tresor nicht gestoppt: ", a.vault.Stop(cctx))
	}()
	return func() {
		select {
		case <-done:
		case <-cctx.Done():
		}
	}
}

// ── Meldung des Servers ───────────────────────────────────────────────────

// vaultInfoCache: letzte Meldung des Update-Agenten, gelesen außerhalb des Takts.
type vaultInfoCache struct {
	p atomic.Pointer[vaultnode.NodeInfo]
}

func readVaultInfo(file string) *vaultnode.NodeInfo {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 16<<10))
	var n vaultnode.NodeInfo
	if err != nil || json.Unmarshal(b, &n) != nil || n.At.IsZero() {
		return nil
	}
	n = n.Clip()
	return &n
}

func (c *vaultInfoCache) refresh() { c.p.Store(readVaultInfo(vaultReadyFile)) }

// fresh: nil, wenn der Agent sich länger nicht gemeldet hat.
func (c *vaultInfoCache) fresh(now time.Time) *vaultnode.NodeInfo {
	n := c.p.Load()
	if n == nil || now.Sub(n.At) > vaultnode.MaxAge {
		return nil
	}
	return n
}

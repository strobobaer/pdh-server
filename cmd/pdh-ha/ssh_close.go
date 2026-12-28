package main

// Rollentausch: das PDH an diesem Server den SSH-Zugang über Cloudflare schließen lassen – vor dem Abgeben und nach der
// Übernahme, möglichst bevor der Tunnel startet. Beides mit fester Frist und nur ein Versuch, dessen Scheitern nichts
// aufhält: Übernahme und Ausfallschutz haben Vorrang. Gelingt es nicht, wiederholt das PDH am neuen aktiven Server.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"pdh/internal/core/listenport"
	"pdh/internal/core/sshnode"
)

const (
	sshCloseGiveWait = 8 * time.Second
	sshCloseTakeWait = 10 * time.Second
)

// sshCloseHook: Haken des Ausführers. Ohne Tunnel an diesem Server wartet die Übernahme nicht auf das PDH (dessen eigener
// Lauf schließt trotzdem).
func (d *daemon) sshCloseHook(ctx context.Context, why string) error {
	if why == sshnode.CloseTake && d.tunnel.stored() == "" {
		return nil
	}
	limit := sshCloseGiveWait
	if why == sshnode.CloseTake {
		limit = sshCloseTakeWait
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := errors.New("PDH antwortet nicht")
	for {
		retry, e := d.sshCloseFn(ctx, why)
		if e == nil {
			return nil
		}
		// die Meldung des PDH geht vor „Frist abgelaufen“
		if ctx.Err() == nil || !retry {
			err = e
		}
		if !retry || sleepCtx(ctx, 300*time.Millisecond) != nil {
			return err
		}
	}
}

// sshClosePost ruft das PDH an diesem Server. retry: es ist noch nicht bereit (startet gerade).
func sshClosePost(ctx context.Context, why string) (retry bool, err error) {
	token := pdhEnv("PDH_UPDATE_AGENT_TOKEN")
	if token == "" {
		return false, errors.New("Update-Agent ist nicht eingerichtet")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	err = errors.New("PDH antwortet nicht")
	for _, port := range listenport.Candidates(pdhEnv("PDH_SERVER_PORT"), pdhRepo()) {
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+port+sshnode.ClosePath+"?why="+why, nil)
		if e != nil {
			return false, e
		}
		req.Header.Set(sshnode.CloseHeader, sshnode.CloseSign(token, why, time.Now()))
		resp, e := client.Do(req)
		if e != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK, http.StatusNoContent:
			return false, nil
		case http.StatusNotFound:
			err = errors.New("PDH kennt den Aufruf nicht (ältere Version)")
			continue
		case http.StatusServiceUnavailable, http.StatusBadGateway:
			return true, fmt.Errorf("PDH ist noch nicht bereit: %s", oneLine(string(b)))
		}
		return false, fmt.Errorf("PDH meldet HTTP %d: %s", resp.StatusCode, oneLine(string(b)))
	}
	return true, err
}

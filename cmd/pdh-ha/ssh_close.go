package main

// Rollentausch: das PDH an diesem Server den SSH-Zugang über Cloudflare schließen lassen – vor dem Abgeben und nach der
// Übernahme, möglichst bevor der Tunnel startet. Beides mit fester Frist und nur ein Versuch, dessen Scheitern nichts
// aufhält: Übernahme und Ausfallschutz haben Vorrang. Gelingt es nicht, wiederholt das PDH am neuen aktiven Server.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"pdh/internal/core/listenport"
	"pdh/internal/core/sshnode"
	"pdh/internal/ha"
)

var ( // Variablen für Tests
	sshCloseGiveWait = 8 * time.Second
	sshCloseTakeWait = 10 * time.Second
)

// sshCloseHook: Haken des Ausführers. Er kehrt spätestens nach der eigenen Frist zurück, auch wenn der Aufruf hängt, und
// verbraucht nichts vom Kontext der Aktion (Abschotten und Tunnelstart laufen danach mit voller Zeit). Beim Abgeben
// ist die Rolle schon passiv, solange die Übergabe läuft. Endet die Übergabe bzw. verliert der Server nach der Übernahme die
// Rolle, hört er sofort auf: dann geht das Abschotten vor. Ohne Tunnel an diesem Server wartet die Übernahme
// nicht auf das PDH (dessen eigener Lauf schließt trotzdem).
func (d *daemon) sshCloseHook(parent context.Context, why string) error {
	if why == sshnode.CloseTake && d.tunnel.stored() == "" {
		return nil
	}
	limit := sshCloseGiveWait
	if why == sshnode.CloseTake {
		limit = sshCloseTakeWait
	}
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- errors.New("Aufruf des PDH abgestürzt")
			}
		}()
		done <- d.sshCloseTry(ctx, why)
	}()
	role := time.NewTicker(250 * time.Millisecond)
	defer role.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-role.C:
			if !d.mu.TryLock() { // der Takt hält sie auch über Dateizugriffe: Die eigene Frist hängt nie daran
				continue
			}
			goOn := d.p.Role == ha.Active
			if why == sshnode.CloseGive {
				goOn = d.handingOverLocked()
			}
			d.mu.Unlock()
			if !goOn {
				return errors.New("abgebrochen, die Rolle hat sich inzwischen geändert")
			}
		case <-ctx.Done():
			select { // die Meldung des letzten Versuchs geht vor
			case err := <-done:
				return err
			case <-time.After(200 * time.Millisecond):
				return errors.New("PDH hat nicht rechtzeitig geantwortet")
			}
		}
	}
}

// sshCloseTry wiederholt innerhalb der Frist, solange das PDH noch nicht bereit ist.
func (d *daemon) sshCloseTry(ctx context.Context, why string) error {
	err := errors.New("PDH hat nicht rechtzeitig geantwortet")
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

// sshClosePorts: wo das PDH an diesem Server zu erreichen ist (Variable für Tests).
var sshClosePorts = func() []string { return listenport.Candidates(pdhEnv("PDH_SERVER_PORT"), pdhRepo()) }

// sshClosePost ruft das PDH an diesem Server. retry: es ist noch nicht bereit (startet gerade). Fehler nennen nur eigene
// Texte und den Statuscode: Was hinter dem Port antwortet, gehört nicht ins Ereignisprotokoll. Es zählt nur eine Antwort mit
// dem Kennzeichen des PDH; sonst ist der nächste Port dran.
func sshClosePost(ctx context.Context, why string) (retry bool, err error) {
	token := pdhEnv("PDH_UPDATE_AGENT_TOKEN")
	if token == "" {
		return false, errors.New("Update-Agent ist nicht eingerichtet")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	err = errors.New("PDH antwortet nicht")
	old, silent, other := false, false, false
	for _, port := range sshClosePorts() {
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+port+sshnode.ClosePath+"?why="+why, nil)
		if e != nil {
			continue
		}
		req.Header.Set(sshnode.CloseHeader, sshnode.CloseSign(token, why, time.Now()))
		resp, e := client.Do(req)
		if e != nil {
			silent = true
			continue
		}
		resp.Body.Close()
		if resp.Header.Get(sshnode.CloseReply) == "" {
			switch resp.StatusCode {
			case http.StatusNotFound:
				old = true
			case http.StatusBadGateway, http.StatusServiceUnavailable: // vielleicht startet das PDH dahinter noch
				silent = true
			default:
				other = true
			}
			continue
		}
		switch resp.StatusCode {
		case http.StatusOK, http.StatusNoContent:
			return false, nil
		case http.StatusServiceUnavailable:
			return true, errors.New("PDH ist noch nicht bereit (HTTP 503)")
		case http.StatusBadGateway:
			return true, errors.New("Cloudflare hat das Schließen nicht bestätigt (HTTP 502)")
		}
		return false, fmt.Errorf("PDH meldet HTTP %d", resp.StatusCode)
	}
	switch { // hat jeder Port geantwortet, hilft Warten nicht
	case silent:
		return true, err
	case old:
		return false, errors.New("PDH kennt den Aufruf nicht (ältere Version)")
	case other:
		return false, errors.New("Am Port des PDH antwortet etwas anderes")
	}
	return true, err
}

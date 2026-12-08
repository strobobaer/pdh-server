//go:build integration

// Gerätestatus meldet den Tailnet-Namen des antwortenden Servers (Term 3, Aufgabe P2).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestDeviceStatusTailnetURL ./internal/web/
package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDeviceStatusTailnetURL(t *testing.T) {
	terminalFailLimit = newFailLimiter(50, 5*time.Minute)
	e := newATEnv(t)
	term := e.user("tn", "viewer", true)
	h := &Handler{db: e.pool}
	key := keyTerminalTailnetPrefix + h.dataNetServerName()
	t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, key) })
	_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = $1`, key)

	code := e.pairCode(term)
	rec := pairReq(h, "198.51.100.61", `{"code":"`+code+`","name":"Pi Tailnet"}`)
	if rec.Code != 200 {
		t.Fatalf("Kopplung: %d %s", rec.Code, rec.Body.String())
	}
	var m map[string]string
	e.must(json.Unmarshal(rec.Body.Bytes(), &m))
	devID, secret := m["device_id"], m["secret"]
	status := func(sec string) (int, map[string]any) {
		rec := deviceReq(h, "198.51.100.62", sec)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// kein Name eingetragen: Feld fehlt
	if code, out := status(secret); code != 200 || out["tailnet_url"] != nil {
		t.Fatalf("ohne Name: %d %v", code, out)
	}
	// Name eingetragen: Feld da, kanonisch
	e.must(h.setUpdateSetting(e.ctx, key, "https://pdh.t-1.ts.net"))
	if code, out := status(secret); code != 200 || out["tailnet_url"] != "https://pdh.t-1.ts.net" {
		t.Fatalf("mit Name: %d %v", code, out)
	}
	// ungültiger gespeicherter Wert wird nie ausgeliefert
	e.must(h.setUpdateSetting(e.ctx, key, "http://1.2.3.4/x"))
	if code, out := status(secret); code != 200 || out["tailnet_url"] != nil {
		t.Fatalf("ungültiger Wert: %d %v", code, out)
	}
	e.must(h.setUpdateSetting(e.ctx, key, "https://pdh.t-1.ts.net"))
	// ohne und mit falschem Geheimnis: 401 ohne Feld
	for _, sec := range []string{"", "pdht_falsch"} {
		code, out := status(sec)
		if code != 401 || out["tailnet_url"] != nil {
			t.Errorf("Geheimnis %q: %d %v", sec, code, out)
		}
	}
	// /pair liefert den Namen nie
	if code := e.pairCode(term); true {
		rec := pairReq(h, "198.51.100.63", `{"code":"`+code+`","name":"Pi Zwei"}`)
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "tailnet") {
			t.Errorf("pair: %d %s", rec.Code, rec.Body.String())
		}
	}
	// gesperrtes Gerät: 401, kein Feld
	e.exec(`UPDATE terminal_devices SET revoked_at = NOW() WHERE id = $1::uuid`, devID)
	if code, out := status(secret); code != 401 || out["tailnet_url"] != nil {
		t.Errorf("gesperrt: %d %v", code, out)
	}
}

// Q2/Q3: Rollenwechsel und hängende pdh-ha-Abfrage über die echte Statusmeldung; genau eine Abfrage je Meldung.
func TestDeviceStatusTailnetTopology(t *testing.T) {
	terminalFailLimit = newFailLimiter(50, 5*time.Minute)
	e := newATEnv(t)
	term := e.user("tt", "viewer", true)
	h := &Handler{db: e.pool}
	keyA, keyB := keyTerminalTailnetPrefix+"pdh-a", keyTerminalTailnetPrefix+"pdh-b"
	cleanup := func() {
		_, _ = e.pool.Exec(e.ctx, `DELETE FROM app_settings WHERE key = ANY($1)`, []string{keyA, keyB})
	}
	cleanup()
	t.Cleanup(cleanup)
	e.must(h.setUpdateSetting(e.ctx, keyA, "https://a.t-1.ts.net"))
	e.must(h.setUpdateSetting(e.ctx, keyB, "https://b.t-1.ts.net"))

	var mu sync.Mutex
	calls, hang := 0, false
	release := make(chan struct{})
	t.Cleanup(func() { close(release) }) // gibt eine noch hängende Abfrage frei, auch nach t.Fatal
	callCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	role := map[string]string{"self": "aktiv", "peer": "passiv"}
	h.mirrorPeerFetch = func(c context.Context) (haStatus, error) {
		mu.Lock()
		calls++
		hg, sr, pr := hang, role["self"], role["peer"]
		mu.Unlock()
		if hg {
			select {
			case <-c.Done():
				return haStatus{}, c.Err()
			case <-release:
				return haStatus{}, errors.New("freigegeben")
			}
		}
		return haStatus{Configured: true, Self: haNode{ID: "pdh-a", Role: sr}, Peers: []haNode{{ID: "pdh-b", Kind: "node", Role: pr}}}, nil
	}
	rec := pairReq(h, "198.51.100.71", `{"code":"`+e.pairCode(term)+`","name":"Pi Topo"}`)
	if rec.Code != 200 {
		t.Fatalf("Kopplung: %d %s", rec.Code, rec.Body.String())
	}
	var m map[string]string
	e.must(json.Unmarshal(rec.Body.Bytes(), &m))
	secret := m["secret"]
	// Statusmeldung mit eigener Frist: die Anfrage trägt einen Kontext mit 5 s und bricht bei Ablauf ab;
	// zusätzlich wartet der Test mit select nur so lange.
	status := func() (map[string]any, time.Duration) {
		type res struct {
			out map[string]any
			d   time.Duration
		}
		ch := make(chan res, 1)
		rctx, rcancel := context.WithTimeout(e.ctx, 5*time.Second)
		reqDone := make(chan struct{})
		// Aufräumen: Anfrage abbrechen (das gibt einen hängenden Stub frei) und auf das Ende der Goroutine warten.
		t.Cleanup(func() {
			rcancel()
			<-reqDone
		})
		go func() {
			defer close(reqDone)
			s := time.Now()
			req := httptest.NewRequest("GET", "/api/terminal/v1/device", nil).WithContext(rctx)
			req.RemoteAddr = "198.51.100.72:4000"
			req.Header.Set("Authorization", "Bearer "+secret)
			w := httptest.NewRecorder()
			h.TerminalDeviceAPI(w, req)
			var out map[string]any
			_ = json.Unmarshal(w.Body.Bytes(), &out)
			ch <- res{out, time.Since(s)}
		}()
		select {
		case r := <-ch:
			return r.out, r.d
		case <-time.After(6 * time.Second):
			t.Fatal("Statusmeldung hängt über die Frist hinaus")
			return nil, 0
		}
	}
	if out, _ := status(); out["tailnet_url"] != "https://a.t-1.ts.net" || callCount() != 1 {
		t.Fatalf("aktiv: %v, Abfragen %d", out["tailnet_url"], callCount())
	}
	mu.Lock()
	role["self"], role["peer"] = "passiv", "aktiv"
	mu.Unlock()
	if out, _ := status(); out["tailnet_url"] != "https://b.t-1.ts.net" || callCount() != 2 {
		t.Errorf("nach Rollenwechsel: %v, Abfragen %d (genau eine je Meldung)", out["tailnet_url"], callCount())
	}
	// Namenszeitpunkt des aktiven Servers (S3): pdh-a und pdh-b haben verschiedene updated_at; nach dem
	// Rollenwechsel muss der Hinweis den von pdh-b nehmen (nicht den des lokalen Rechnernamens, nicht pdh-a).
	e.exec(`UPDATE app_settings SET updated_at = NOW() - interval '10 days' WHERE key = $1`, keyA)
	e.exec(`UPDATE app_settings SET updated_at = NOW() - interval '5 days' WHERE key = $1`, keyB)
	var wantB time.Time
	e.must(e.pool.QueryRow(e.ctx, `SELECT updated_at FROM app_settings WHERE key = $1`, keyB).Scan(&wantB))
	before := callCount()
	nameSet := h.terminalTailnetNameSetAt(e.ctx, h.tailnetTopologyOf(e.ctx))
	if nameSet == nil || !nameSet.Equal(wantB) {
		t.Errorf("Namenszeitpunkt: %v, erwartet der von pdh-b %v", nameSet, wantB)
	}
	if got := callCount() - before; got != 1 {
		t.Errorf("Namenszeitpunkt: %d Abfragen, erwartet 1", got)
	}
	// Liste der Kiosk-Terminals: ebenfalls genau eine Abfrage
	before = callCount()
	if _, err := h.loadPDHTerminals(e.ctx); err != nil || callCount()-before != 1 {
		t.Errorf("Liste: Fehler %v, Abfragen %d (erwartet 1)", err, callCount()-before)
	}
	mu.Lock()
	hang = true
	mu.Unlock()
	before = callCount()
	if out, d := status(); out["tailnet_url"] != nil || d > 2500*time.Millisecond || out["device_id"] == nil {
		t.Errorf("hängende Abfrage: %v nach %v", out, d)
	}
	if got := callCount() - before; got != 1 {
		t.Errorf("hängende Abfrage: %d Abfragen, erwartet 1", got)
	}
}

//go:build integration

// Gerätestatus meldet den Tailnet-Namen des antwortenden Servers (Term 3, Aufgabe P2).
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run TestDeviceStatusTailnetURL ./internal/web/
package web

import (
	"encoding/json"
	"strings"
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

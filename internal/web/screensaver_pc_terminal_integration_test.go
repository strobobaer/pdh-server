//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Review Focus 1: ein PC-Geheimnis (liegt beim Benutzer) gilt an keinem Terminal-Weg – sonst gäbe /terminal/geraet
// dafür ein 10-Jahres-Token aus.
func TestPCSecretNeverTerminal(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcTermAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Terminal "+e.sfx, e.dept("PCTerm"), admin)
	e.must(err)
	e.saverCleanup(p)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	secret, err := newDeviceSecret()
	e.must(err)
	dev := e.id(`INSERT INTO terminal_devices (user_id, name, secret_sha256, client_kind)
		VALUES ($1::uuid, 'PC Halle', $2, 'schoner-pc') RETURNING id::text`, p.SystemUserID, hashDeviceSecret(secret))
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM terminal_devices WHERE id = $1::uuid`, dev)
	})
	t.Cleanup(func() { terminalFailLimit = newFailLimiter(5, 5*time.Minute) })

	// Geräteanmeldung des Terminals: kein Token, keine Cookies
	r := httptest.NewRequest("POST", "/terminal/geraet", strings.NewReader("secret="+url.QueryEscape(secret)))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = "10.20.30.5:5000"
	w := httptest.NewRecorder()
	h.TerminalDeviceLogin(w, r)
	if w.Code != http.StatusForbidden || cookieOf(w, "pdh_token") != nil {
		t.Fatalf("/terminal/geraet mit PC-Geheimnis: %d", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute) // Fehlversuch nicht in andere Tests tragen
	// Bearer an der Terminal-Schnittstelle
	r = httptest.NewRequest("GET", "/api/terminal/v1/device", nil)
	r.Header.Set("Authorization", "Bearer "+secret)
	r.RemoteAddr = "10.20.30.5:5000"
	w = httptest.NewRecorder()
	h.TerminalDeviceAPI(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("Terminal-API mit PC-Geheimnis: %d, want 401", w.Code)
	}
	terminalFailLimit = newFailLimiter(5, 5*time.Minute)
	if _, active, err := h.deviceByID(e.ctx, dev); err != nil || active {
		t.Fatalf("deviceByID: aktiv=%v err=%v", active, err)
	}
	rows, err := h.loadTerminalDevices(e.ctx, p.SystemUserID)
	if err != nil || len(rows) != 0 {
		t.Fatalf("PC in der Terminal-Liste: %d %v", len(rows), err)
	}
	if yes, err := h.isTerminalUser(e.ctx, p.SystemUserID); err != nil || yes {
		t.Fatalf("Schoner-Benutzer mit PC gilt als Terminal: %v %v", yes, err)
	}
	// Umzug eines Terminals darf einen PC-Eintrag nie löschen (auch mit Kennung und Geheimnis)
	tx, err := e.pool.Begin(e.ctx)
	e.must(err)
	moved, err := movePreviousDevice(e.ctx, tx, []byte(`{"device_id":"`+dev+`","secret":"`+secret+`"}`))
	e.must(err)
	e.must(tx.Commit(e.ctx))
	if moved != nil || mustInt(e, `SELECT count(*) FROM terminal_devices WHERE id = $1::uuid`, dev) != 1 {
		t.Fatal("PC-Eintrag über den Terminal-Umzug gelöscht")
	}
}

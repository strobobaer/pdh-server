package main

// Kennwort-Tresor: der Eingang für den Cloudflare-Tunnel (Etappe 3b, Entwurf Abschnitt 4).
//
// Er ist ein eigener server-Block in der nginx-Seite des Tresors und lauscht nur auf 127.0.0.1. Nur er übernimmt den Absender aus
// CF-Connecting-IP, und nur er nimmt Anfragen über Cloudflare an. Geöffnet wird er allein auf Verlangen des PDH; was von
// selbst läuft, schließt nur. Er gilt für diesen Server und diese Amtszeit: Der Zustand steht deshalb nicht in der Datenbank,
// und nach einem Rollentausch ist er zu.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	vaultTunnelFrom = 8300
	vaultTunnelTo   = 8399
	vaultFailsEvery = 4 * time.Minute
)

// vaultTunnelConf: der Block für den Tunnel; "" = kein Eingang. Er ist auf seinem Anschluss der einzige und bekäme sonst jede
// Anfrage, deshalb prüft er den Namen selbst. Ohne brauchbaren Absender von Cloudflare bliebe $remote_addr 127.0.0.1: Dann
// liefen alle Personen in dieselbe Bremse, und im Protokoll stünde nichts Verwertbares.
func vaultTunnelConf(name string, tunnel int, locks, pages string) string {
	if tunnel == 0 {
		return ""
	}
	return `
# Eingang für den Cloudflare-Tunnel, nur auf diesem Server
server {
    listen 127.0.0.1:` + strconv.Itoa(tunnel) + `;
    server_name ` + name + `;

    set_real_ip_from 127.0.0.1;
    real_ip_header CF-Connecting-IP;

    access_log /var/log/nginx/access.log pdh_tresor;
    client_max_body_size 64m;

    if ($host != "` + name + `") { return 404; }
    if ($remote_addr = "127.0.0.1") { return 404; }
    if ($http_x_forwarded_proto = "http") { return 301 https://` + name + `$request_uri; }
` + locks + pages
}

var vaultTunnelRe = regexp.MustCompile(`(?m)^\s*listen 127\.0\.0\.1:(83\d\d);`)

// vaultTunnelPort: Anschluss des Eingangs, wie er in der eigenen nginx-Seite steht (0 = keiner). Maßgeblich ist die Seite, nicht
// der gemerkte Zustand.
func (a *updateAgent) vaultTunnelPort() int {
	for _, p := range a.vaultOwnSites() {
		if b, err := os.ReadFile(p); err == nil {
			if m := vaultTunnelRe.FindSubmatch(b); m != nil {
				n, _ := strconv.Atoi(string(m[1]))
				return n
			}
		}
	}
	return 0
}

func vaultTunnelFree() (int, error) {
	for p := vaultTunnelFrom; p <= vaultTunnelTo; p++ {
		if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			_ = l.Close()
			return p, nil
		}
	}
	return 0, errors.New("Zwischen 8300 und 8399 ist kein Anschluss frei")
}

func (a *updateAgent) vaultTunnelOpenHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.vaultNeed(w) {
		return
	}
	if st := a.vaultLoad(); !st.Live || st.GateOpen {
		vaultBad(w, http.StatusConflict, "Der Tresor ist nicht eingeschaltet")
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Eingang für Cloudflare öffnen", Kind: "tunnel"}, a.vaultTunnelOpen)
}

func (a *updateAgent) vaultTunnelCloseHandler(w http.ResponseWriter, _ *http.Request) {
	if !a.vaultInstalled() || a.vaultTunnelPort() == 0 { // nichts offen: ohne Auftrag, das geht auch neben einem laufenden
		writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "closed": true})
		return
	}
	a.vaultStart(w, vaultJobRec{What: "Eingang für Cloudflare schließen", Kind: "tunnel-zu"}, a.vaultTunnelShut)
}

// vaultTunnelOpen legt den Eingang an und prüft die Sperre an allen Eingängen. Bei jedem Fehler ist er danach wieder zu.
func (a *updateAgent) vaultTunnelOpen(ctx context.Context, out io.Writer) error {
	if err := a.vaultMay(ctx); err != nil {
		return err
	}
	_, hs := a.vaultRoleNow(ctx)
	st, port := a.vaultLoad(), a.vaultPort()
	if !st.Live || st.GateOpen || port == 0 {
		return errors.New("Der Tresor ist nicht eingeschaltet")
	}
	tp := a.vaultTunnelPort()
	if tp == 0 {
		var err error
		if tp, err = vaultTunnelFree(); err != nil {
			return err
		}
	}
	// Zuerst merken, dann öffnen: Bricht es hier ab, schließt der nächste Durchgang
	if err := a.vaultChange(func(s *vaultState) { s.Tunnel, s.TunnelTerm = tp, hs.Self.Term }); err != nil {
		_ = a.vaultChange(func(s *vaultState) { s.Tunnel, s.TunnelTerm = 0, 0 })
		return err
	}
	err := a.vaultWriteSite(ctx, st.Name, port, tp)
	if err == nil {
		fmt.Fprintf(out, "### Eingang für den Tunnel auf 127.0.0.1:%d angelegt\n", tp)
		if err = a.vaultGateCheck(ctx, out); err == nil {
			err = a.vaultMay(ctx) // inzwischen passiv?
		}
	}
	if err == nil {
		return nil
	}
	if a.vaultLoad().GateOpen {
		return err // vaultShut hat schon alles geschlossen
	}
	if serr := a.vaultTunnelShut(ctx, out); serr != nil {
		return fmt.Errorf("%w. %w", err, serr)
	}
	return err
}

// vaultTunnelShut nimmt nur den Eingang des Tunnels weg und sieht nach; Heimnetz und Tailnet laufen weiter. Erst danach wird
// gespeichert.
func (a *updateAgent) vaultTunnelShut(ctx context.Context, out io.Writer) error {
	st := a.vaultLoad()
	if tp := a.vaultTunnelPort(); tp != 0 {
		var err error
		if port := a.vaultPort(); st.Live && st.Name != "" && port != 0 {
			err = a.vaultWriteSite(ctx, st.Name, port, 0)
		} else {
			err = a.vaultRemoveSites(ctx)
		}
		if err != nil {
			return fmt.Errorf("Der Eingang für Cloudflare ließ sich nicht schließen: %w. Das PDH versucht es weiter", err)
		}
		if a.vaultTunnelUp(ctx, tp, st.Name) {
			return errors.New("Der Eingang für Cloudflare antwortet nach dem Schließen noch. Das PDH versucht es weiter")
		}
	}
	fmt.Fprintln(out, "### Der Eingang für den Cloudflare-Tunnel ist geschlossen")
	if st.Tunnel == 0 && st.TunnelTerm == 0 {
		return nil
	}
	return a.vaultChange(func(s *vaultState) { s.Tunnel, s.TunnelTerm = 0, 0 })
}

// vaultTunnelUp: Antwortet dort noch der Tresor? Alte Arbeitsprozesse von nginx laufen nach dem Neuladen kurz weiter.
func (a *updateAgent) vaultTunnelUp(ctx context.Context, port int, name string) bool {
	if a.vault.tunUp != nil {
		return a.vault.tunUp(ctx, port, name)
	}
	for i := range 4 {
		if i > 0 {
			select {
			case <-ctx.Done():
				return true
			case <-time.After(certSettle):
			}
		}
		code, body, err := vaultRawBody(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), name, http.MethodGet, "/alive", false, vaultTunnelHeads...)
		if err != nil && !errors.Is(err, context.DeadlineExceeded) || err == nil && (code != http.StatusOK || !vaultAliveRe.MatchString(body)) {
			return false
		}
	}
	return true
}

// vaultTunnelStale: Der Eingang ist da, gehört aber nicht mehr dorthin – abgebrochen, abgeschaltet oder aus einer früheren
// Amtszeit.
func (a *updateAgent) vaultTunnelStale(ctx context.Context, st vaultState) bool {
	tp := a.vaultTunnelPort()
	if tp == 0 {
		return st.Tunnel != 0
	}
	_, hs := a.vaultRoleNow(ctx)
	return !st.Live || st.Tunnel != tp || st.TunnelTerm != hs.Self.Term
}

// ── Sperrprüfung am Eingang ───────────────────────────────────────────────

// vaultTunnelHeads: wie eine Anfrage über Cloudflare (192.0.2.1 ist eine Beispieladresse).
var vaultTunnelHeads = []string{"CF-Connecting-IP: 192.0.2.1", "X-Forwarded-Proto: https"}

// vaultProbeTunnel prüft den Eingang wie vaultProbeEntrances, mit denselben Schreibweisen; eine Umleitung gilt hier nicht als
// gesperrt. Dazu: Ohne Absender von Cloudflare und unter einem anderen Namen antwortet er nicht.
func vaultProbeTunnel(ctx context.Context, addr, name string) vaultGate {
	code, err := vaultRawRequest(ctx, addr, name, http.MethodGet, "/alive", false, vaultTunnelHeads...)
	if err != nil {
		return vaultGate{Err: "Der Eingang für Cloudflare antwortet nicht"}
	}
	var mu sync.Mutex
	var g vaultGate
	note := func(open bool, msg string) {
		mu.Lock()
		defer mu.Unlock()
		if open && !g.Open || g.Err == "" {
			g.Open, g.Err = g.Open || open, msg
		}
	}
	if code != http.StatusOK {
		note(false, "Der Tresor antwortet am Eingang für Cloudflare nicht (HTTP "+strconv.Itoa(code)+")")
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	check := func(host, method, path, what string, heads ...string) {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			code, err := vaultRawRequest(ctx, addr, host, method, path, false, heads...)
			switch {
			case err != nil:
				note(false, "Die Sperre am Eingang für Cloudflare ließ sich nicht vollständig prüfen (keine Antwort)")
			case code != http.StatusNotFound && code != http.StatusBadRequest:
				note(true, what+" ("+method+" "+path+", HTTP "+strconv.Itoa(code)+")")
			}
		}()
	}
	for _, p := range vaultLockedPaths {
		for _, m := range []string{http.MethodGet, http.MethodPost} {
			check(name, m, p, "Eine gesperrte Adresse war am Eingang für Cloudflare erreichbar", vaultTunnelHeads...)
		}
	}
	check(name, http.MethodGet, "/alive", "Der Eingang für Cloudflare antwortet auch ohne Absender")
	check("x."+name, http.MethodGet, "/alive", "Der Eingang für Cloudflare antwortet auch unter einem anderen Namen", vaultTunnelHeads...)
	wg.Wait()
	return g
}

// ── Fehlanmeldungen ───────────────────────────────────────────────────────

type vaultFails struct {
	at time.Time
	n  int
}

// vaultFailsCount zählt die gescheiterten Anmeldungen der letzten Stunde aus dem Protokoll des Dienstes. Es bleibt bei der Zahl:
// Namen und Adressen gibt der Agent nicht weiter.
func (a *updateAgent) vaultFailsCount(ctx context.Context, now time.Time) {
	if old := a.vault.fails.Load(); old != nil && now.Sub(old.at) < vaultFailsEvery {
		return
	}
	out, err := a.certRun(ctx, "journalctl", "-u", "pdh-tresor.service", "--since", "-1h", "-o", "cat", "--no-pager", "-q")
	if err != nil {
		return
	}
	a.vault.fails.Store(&vaultFails{now, vaultFailLines(out)})
}

func vaultFailLines(s string) (n int) {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, "Username or password is incorrect") || strings.Contains(l, "Invalid TOTP code") || strings.Contains(l, "Too many login requests") {
			n++
		}
	}
	return n
}

func (a *updateAgent) vaultFailsNow() int {
	if f := a.vault.fails.Load(); f != nil && time.Since(f.at) < time.Hour {
		return f.n
	}
	return 0
}

package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"

	"github.com/google/uuid"
)

// Kennung des laufenden Cloudflare-Tunnels auf diesem Server. cloudflared würfelt sie bei jedem Start neu, nennt sie auf
// /ready seines Kennzahlen-Anschlusses („connectorId“, metrics/readiness.go) und meldet sich mit derselben Kennung bei
// Cloudflare an (client/config.go: ClientID = ConnectorID). Die Cloudflare-Schnittstelle führt sie als „client_id“ der
// Verbindung. Das PDH vergleicht beide: Nur so steht fest, dass am Tunnel dieser Rechner hängt und kein anderer.

// sshConnectorResp: Antwort von GET /v1/ssh/connector. Reason nur ohne Kennung: docker | dienst | unklar.
type sshConnectorResp struct {
	Connector string `json:"connector,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// sshConnector fragt nur Anschlüsse, die dem Hauptprozess des Dienstes gehören: Ein zweites cloudflared auf demselben
// Rechner darf nie für den Dienst antworten. Antwortet nicht genau einer, bleibt die Kennung unbekannt.
func (a *updateAgent) sshConnector(ctx context.Context) sshConnectorResp {
	if a.mode != "systemd" {
		return sshConnectorResp{Reason: "docker"}
	}
	svc, err := a.cfdServiceState(ctx)
	if err != nil || !svc.Active || svc.MainPID <= 0 {
		return sshConnectorResp{Reason: "dienst"}
	}
	ports, err := a.cfdPortsOfPID(svc.MainPID)
	if err != nil {
		return sshConnectorResp{Reason: "unklar"}
	}
	slices.Sort(ports)
	found, from := "", 0
	for _, p := range slices.Compact(ports) {
		id := a.sshConnectorAt(ctx, p)
		if id == "" {
			continue
		}
		if found != "" {
			return sshConnectorResp{Reason: "unklar"}
		}
		found, from = id, p
	}
	if found == "" {
		return sshConnectorResp{Reason: "unklar"}
	}
	// Endete der Dienst inzwischen, kann ein anderes cloudflared den Anschluss übernommen und geantwortet haben. Nur wenn
	// danach derselbe Prozess noch auf demselben Anschluss lauscht, stammt die Antwort von ihm.
	again, err := a.cfdServiceState(ctx)
	if err != nil || !again.Active || again.MainPID != svc.MainPID {
		return sshConnectorResp{Reason: "unklar"}
	}
	if ports, err = a.cfdPortsOfPID(svc.MainPID); err != nil || !slices.Contains(ports, from) {
		return sshConnectorResp{Reason: "unklar"}
	}
	return sshConnectorResp{Connector: found}
}

func (a *updateAgent) sshConnectorAt(ctx context.Context, port int) string {
	host := a.cfdHost
	if host == "" {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(ctx, cfdProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, strconv.Itoa(port))+"/ready", nil)
	if err != nil {
		return ""
	}
	cl := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable { // 503: noch nicht verbunden
		return ""
	}
	var body struct {
		ID string `json:"connectorId"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body) != nil {
		return ""
	}
	id, err := uuid.Parse(body.ID)
	if err != nil || id == uuid.Nil {
		return ""
	}
	return id.String()
}

// GET /v1/ssh/connector
func (a *updateAgent) sshConnectorHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := cfdHandlerCtxOf(w, r)
	defer cancel()
	writeUpdateJSON(w, http.StatusOK, a.sshConnector(ctx))
}

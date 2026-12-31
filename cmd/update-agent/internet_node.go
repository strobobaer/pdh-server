package main

// Internetzugang im Verbund. Die Wege der Seite gehen an pdh-ha, das beide Server nacheinander führt (cmd/pdh-ha/inet_job.go).
// /v1/internet/node/… führt an diesem Server aus, was pdh-ha hier oder am anderen Server beauftragt. Auch dann prüft der
// Agent alles selbst und erzeugt die Dateien für seinen Server: eigener Port, eigene Adressen, eigene Paketserver.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"pdh/internal/inet"
)

const (
	inetHAGoneMsg = "Der Ausfallschutz antwortet nicht. Bitte zuerst am Server nachsehen: systemctl status pdh-ha"
	inetHABadMsg  = "Die Einrichtung des Verbunds ist an diesem Server nicht lesbar."
	inetRoleMsg   = "Die Rollen im Verbund haben gewechselt. Es wurde nichts geändert."
	inetNextUnit  = "pdh-internet-nextcloud"
)

func (a *updateAgent) inetNodeRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/internet/sync", a.authorized(http.HandlerFunc(a.inetSyncHandler)))
	mux.Handle("POST /v1/internet/node/apply", a.authorized(http.HandlerFunc(a.inetNodeApplyHandler)))
	mux.Handle("POST /v1/internet/node/confirm", a.authorized(http.HandlerFunc(a.inetConfirmHandler)))
	mux.Handle("POST /v1/internet/node/revert", a.authorized(http.HandlerFunc(a.inetRevertHandler)))
	mux.Handle("POST /v1/internet/node/probe", a.authorized(http.HandlerFunc(a.inetNodeProbeHandler)))
	mux.Handle("POST /v1/internet/node/nextcloud", a.authorized(http.HandlerFunc(a.inetNodeNextcloudHandler)))
}

// inetHA: Sicht des Verbunds; nil = Einzelserver (auch ein eingerichteter Ausfallschutz mit nur einem Server).
func (a *updateAgent) inetHA(ctx context.Context) (*inet.ClusterView, error) {
	if !a.inetCluster() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var v inet.ClusterView
	if code, err := a.inetHADo(ctx, http.MethodGet, "/v1/internet", nil, &v); err != nil || code != http.StatusOK {
		return nil, errors.New(inetHAGoneMsg)
	}
	if v.Err != "" || v.SelfID == "" { // nicht lesbar ist nicht dasselbe wie „kein Verbund“
		return nil, errors.New(inetHABadMsg)
	}
	if v.PeerID == "" {
		return nil, nil
	}
	return &v, nil
}

// inetMay fragt pdh-ha unmittelbar vor dem Start, ob ein Auftrag des Verbunds noch gilt: gleiche Amtszeit, gleiche Rollen.
func (a *updateAgent) inetMay(ctx context.Context, from string, term uint64) error {
	if from == "" { // von der Seite dieses Servers
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var res struct {
		Error string `json:"error"`
	}
	code, err := a.inetHADo(ctx, http.MethodPost, "/v1/internet/may", map[string]any{"from": from, "term": term}, &res)
	switch {
	case err != nil:
		return errors.New(inetHAGoneMsg)
	case code != http.StatusOK:
		return errors.New(inetRoleMsg)
	}
	return nil
}

// inetHADo: Aufruf von pdh-ha am eigenen Socket. Wie haDo, aber die Frist kommt vom Aufrufer (eine Prüfung dauert).
func (a *updateAgent) inetHADo(ctx context.Context, method, path string, body, out any) (int, error) {
	if a.inetHAFn != nil {
		return a.inetHAFn(ctx, method, path, body, out)
	}
	sock := haSocketPath()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://pdh-ha"+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil && resp.StatusCode == http.StatusOK {
		return resp.StatusCode, err
	}
	return resp.StatusCode, nil
}

// inetForward gibt einen Auftrag der Seite an pdh-ha weiter und beantwortet die Anfrage.
func (a *updateAgent) inetForward(w http.ResponseWriter, r *http.Request, path string, body any) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	var res struct {
		Error string `json:"error"`
	}
	code, err := a.inetHADo(ctx, http.MethodPost, path, body, &res)
	switch {
	case err != nil:
		inetFail(w, http.StatusConflict, inetHAGoneMsg)
	case code != http.StatusOK:
		inetFail(w, http.StatusConflict, firstOf(res.Error, inetHAGoneMsg))
	default:
		return true
	}
	return false
}

// inetClusterApply: der ganze gewünschte Stand für beide Server. Geändert wird hier noch nichts.
func (a *updateAgent) inetClusterApply(w http.ResponseWriter, r *http.Request, req inetApplyReq) {
	set, err := inetNewSet(a.inetCerts(), req, a.now())
	if err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return
	}
	// Wird der Proxy ersetzt oder entfernt, zählt der bisherige nicht mehr: Auch ein beschädigter lässt sich so ablösen
	var b inet.Bundle
	if req.Action != "proxy_off" && req.Action != "proxy_set" {
		if b, err = inet.ReadBundle(a.inetRoot); err != nil {
			inetFail(w, http.StatusBadRequest, "Die Angaben zum Proxy sind am Server nicht lesbar.")
			return
		}
	}
	id := inetNewID()
	switch req.Action {
	case "proxy_off":
		if _, ok := a.inetProxyConf(); !ok {
			inetFail(w, http.StatusBadRequest, "Es ist kein Proxy eingetragen")
			return
		}
	case "proxy_set":
		if inetFoundBlocks(a.inetFound()) {
			inetFail(w, http.StatusBadRequest, inetFoundMsg)
			return
		}
		p, sec, ok := a.inetDraft.take(req.Draft, a.now())
		if !ok {
			inetFail(w, http.StatusBadRequest, inetDraftMsg)
			return
		}
		p.ID = id
		b.Proxy, b.Pass, b.Ident = &p, sec.pass, sec.ident
	}
	b.Certs = []string{}
	for _, c := range set {
		b.Certs = append(b.Certs, c.PEM)
	}
	if a.inetForward(w, r, "/v1/internet/job", map[string]any{"id": id, "action": req.Action, "by": inetBy(req.By), "docker": req.Docker, "nextcloud": req.Nextcloud, "bundle": b}) {
		log.Printf("internetzugang: %s im Verbund, %d Stammzertifikate danach, Proxy %v, Docker-Neustart %v, durch %s, Kennung %s", req.Action, len(set), b.Proxy != nil, req.Docker, inetBy(req.By), id)
		writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true, "id": id})
	}
}

// inetSyncHandler: „Angleichen“ – der andere Server bekommt den Stand von diesem.
func (a *updateAgent) inetSyncHandler(w http.ResponseWriter, r *http.Request) {
	var req inetApplyReq
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req) != nil {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	if req.Nextcloud != "" && !inetNCPathOK(req.Nextcloud) {
		inetFail(w, http.StatusBadRequest, "ungültiges Nextcloud-Verzeichnis")
		return
	}
	if a.inetForward(w, r, "/v1/internet/sync", map[string]any{"by": inetBy(req.By), "docker": req.Docker, "nextcloud": req.Nextcloud}) {
		log.Printf("internetzugang: Angleichen des anderen Servers, Docker-Neustart %v, durch %s", req.Docker, inetBy(req.By))
		writeMountJSON(w, http.StatusAccepted, map[string]any{"ok": true})
	}
}

// inetNodeApplyHandler wendet den gewünschten Stand an diesem Server an.
func (a *updateAgent) inetNodeApplyHandler(w http.ResponseWriter, r *http.Request) {
	var req inet.NodeApply
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, inet.MaxBundle)).Decode(&req) != nil || !netIDRe.MatchString(req.ID) || req.Frist < 60 || req.Frist > 3600 {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	switch {
	case a.mode != "systemd":
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	case !a.inetCluster():
		inetFail(w, http.StatusConflict, "Dieser Server gehört zu keinem Verbund.")
		return
	case !slices.Contains([]string{"add", "remove", "proxy_set", "proxy_off", "sync"}, req.Action):
		inetFail(w, http.StatusBadRequest, "unbekannte Aktion")
		return
	case req.Nextcloud != "" && !inetNCPathOK(req.Nextcloud):
		inetFail(w, http.StatusBadRequest, "ungültiges Nextcloud-Verzeichnis")
		return
	case req.From == "" || req.Role != inet.RoleActive && req.Role != inet.RolePassive:
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	a.inetRun(w, r, inetTask{role: req.Role, may: func(ctx context.Context) error { return a.inetMay(ctx, req.From, req.Term) }, id: req.ID, action: req.Action, by: req.By, docker: req.Docker, nextcloud: req.Nextcloud, frist: req.Frist, cluster: true,
		build: func() ([]inet.Cert, map[string]string, error) { return a.inetNodeFiles(req) }})
}

// inetNodeFiles: Zertifikate und Proxy-Dateien dieses Servers zum gewünschten Stand.
func (a *updateAgent) inetNodeFiles(req inet.NodeApply) (set []inet.Cert, files map[string]string, err error) {
	cur := a.inetCerts()
	if len(req.Bundle.Certs) > inet.MaxCerts {
		return nil, nil, errors.New("Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar.")
	}
	for _, text := range req.Bundle.Certs {
		c, err := inet.Installed([]byte(text))
		if err != nil {
			return nil, nil, errors.New("Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar.")
		}
		if !slices.ContainsFunc(cur, func(o inet.Cert) bool { return o.Fingerprint == c.Fingerprint }) {
			l, err := inet.ParseCerts([]byte(text), a.now()) // hier neu: alle Prüfungen, auch die Laufzeit
			if err != nil {
				return nil, nil, err
			}
			if len(l) != 1 {
				return nil, nil, errors.New("Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar.")
			}
			c = l[0]
		}
		set = append(set, c)
	}
	p := req.Bundle.Proxy
	if p == nil {
		return set, nil, nil
	}
	have, _ := inet.ReadProxyStand(a.inetRoot)
	if have.ID != "" && have.ID == p.ID && have.Whole() == nil && have.Pass == req.Bundle.Pass && have.Ident == req.Bundle.Ident { // derselbe Proxy: Dateien bleiben, wie sie sind
		return set, have.Files, nil
	}
	if inetFoundBlocks(a.inetFound()) {
		return nil, nil, errors.New(inetFoundMsg)
	}
	if err := p.Check(req.Bundle.Pass, req.Bundle.Ident); err != nil || !netIDRe.MatchString(p.ID) {
		return nil, nil, errors.New("Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar.")
	}
	files, err = a.inetRender(inet.Proxy{URL: p.URL, User: p.User, Direct: p.Direct, ID: p.ID, Cert: p.Cert}, inetSecret{req.Bundle.Pass, req.Bundle.Ident}, have.Proxy)
	return set, files, err
}

func inetNCPathOK(p string) bool { return ncDirRe.MatchString(p) && !strings.Contains(p, "..") }

// inetNodeProbeHandler: „Verbindung prüfen“ für den anderen Server. Paketserver heißen dort womöglich anders: Statt der
// genannten prüft dieser Server seine eigenen.
func (a *updateAgent) inetNodeProbeHandler(w http.ResponseWriter, r *http.Request) {
	var ask inet.ProbeAsk
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*inet.MaxCertFile)).Decode(&ask) != nil {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	req := inetProbeReq{PEM: ask.PEM}
	apt := false
	for _, k := range ask.Keys {
		if strings.HasPrefix(k, "apt:") {
			apt = true
		} else {
			req.Keys = append(req.Keys, k)
		}
	}
	if apt {
		for _, t := range inetAptTargets(a.inetFsRoot()) {
			req.Keys = append(req.Keys, t.Key)
		}
	}
	if _, err := inetSelect(inetAllTargets(a.inetFsRoot()), req.Keys); err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return
	}
	if p := ask.Proxy; p != nil {
		if inetFoundBlocks(a.inetFound()) {
			inetFail(w, http.StatusConflict, inetFoundMsg)
			return
		}
		if p.Check(ask.Pass, ask.Ident) != nil {
			inetFail(w, http.StatusBadRequest, "Ein Zertifikat oder eine Angabe zum Proxy ist unbrauchbar.")
			return
		}
		req.Proxy = &inetProbeProxy{URL: p.URL, User: p.User, Pass: ask.Pass, Ident: ask.Ident, Direct: p.Direct, Fixed: a.inetFixedDirect()}
	}
	a.inetProbeAnswer(w, r, req, nil)
}

// inetPeerProbe lässt den anderen Server dasselbe prüfen; nil = Einzelserver.
func (a *updateAgent) inetPeerProbe(ctx context.Context, ask inet.ProbeAsk) *inet.PeerProbe {
	v, err := a.inetHA(ctx)
	if v == nil && err == nil {
		return nil
	}
	res := &inet.PeerProbe{}
	if v != nil {
		res.ID = v.PeerID
	}
	if err == nil {
		var code int
		if code, err = a.inetHADo(ctx, http.MethodPost, "/v1/internet/probe", ask, res); err == nil && code == http.StatusOK {
			return res
		}
	}
	res.Err = inetHAGoneMsg
	return res
}

// inetNodeNextcloudHandler: nach einer Übernahme (Skript „nextcloud“).
func (a *updateAgent) inetNodeNextcloudHandler(w http.ResponseWriter, r *http.Request) {
	if a.mode != "systemd" {
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	}
	release, busy := a.lockTryExclusive(lockInternet)
	if busy != "" {
		inetFail(w, http.StatusLocked, lockBusyMsg(busy))
		return
	}
	defer release()
	script := a.inetPath("/run/pdh-internet/nextcloud.sh") // eigene Datei wie beim Abgleich
	err := os.MkdirAll(filepath.Dir(script), 0o700)
	if err == nil {
		err = os.WriteFile(script, inetScriptLF(), 0o700)
	}
	if err == nil {
		var out []byte
		out, err = a.execUnit(r.Context(), unitCall{Unit: inetNextUnit, OutFile: a.osOutFile(inetNextUnit), Label: "nextcloud", Timeout: 50 * time.Second, Argv: []string{"bash", script, "nextcloud"}})
		if s := netLastLine(string(out), nil); s != "" {
			log.Printf("internetzugang: %s", s)
		}
	}
	if err != nil {
		inetFail(w, http.StatusConflict, "Nextcloud ließ sich nicht abgleichen.")
		return
	}
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// inetClusterAddrs: Namen und Adressen aller Mitglieder und die gemeinsame Adresse. Sie gehen nie über den Proxy.
func (a *updateAgent) inetClusterAddrs() (out []string) {
	raw, err := os.ReadFile(a.inetPath("/etc/pdh/ha/cluster.json"))
	if err != nil {
		return nil
	}
	var c struct {
		Nodes []struct {
			ID    string   `json:"id"`
			Addrs []string `json:"addrs"`
		} `json:"nodes"`
		Access struct {
			VIP string `json:"vip"`
		} `json:"access"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return nil
	}
	for _, n := range c.Nodes {
		out = append(out, n.ID)
		for _, ad := range n.Addrs {
			if h, _, err := net.SplitHostPort(ad); err == nil {
				out = append(out, h)
			}
		}
	}
	vip, _, _ := strings.Cut(c.Access.VIP, "/")
	return append(out, vip)
}

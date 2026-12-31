package main

// Internetzugang, Proxy-Adresse und Anmeldung. Angewendet wird wie bei den Stammzertifikaten nur im Skript pdh-internet; hier
// entstehen die Dateien dafür (inet.ProxyRender). Kennwort und eigenes Zertifikat samt Schlüssel kommen einmal mit „Prüfen“ an,
// bleiben bis zum Anwenden im Speicher und gehen nie zurück: Status, Protokoll, Auftrag und Umgebung kennen sie nicht.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"pdh/internal/inet"
)

const (
	inetProxyDir  = inet.ProxyDir
	inetRelayUnit = "pdh-internet"
	inetDraftKeep = 10 * time.Minute

	inetFoundMsg = "Am Server ist schon ein Proxy von Hand eingetragen. Das PDH ändert daran nichts. Bitte die genannten Stellen am Server bereinigen, dann lässt er sich hier eintragen."
	inetDraftMsg = "Die geprüften Angaben gelten nicht mehr. Bitte noch einmal prüfen."
)

// inetMark: Kennzeichen eigener Dateien; es steht nur im Skript.
var inetMark = func() string {
	m := regexp.MustCompile(`(?m)^MARK="([^"]+)"`).FindSubmatch(inetScript)
	if m == nil {
		panic("internet_script.sh: MARK fehlt")
	}
	return string(m[1])
}()

type inetProxyView struct {
	URL     string   `json:"url"`
	User    string   `json:"user,omitempty"`
	Direct  []string `json:"direct"`
	Relay   bool     `json:"relay"`
	RelayUp bool     `json:"relay_up"`
	ID      string   `json:"id"`

	Cert *inet.Cert `json:"cert,omitempty"` // eigenes Zertifikat, nur öffentliche Angaben
}

// inetSecret: was nur im Speicher und in den Dateien „login“ und „ident“ steht.
type inetSecret struct{ pass, ident string }

type inetFoundProxy struct {
	inet.FoundProxy
	Info bool `json:"info"` // stört nicht: gilt nur für Anmeldungen am Server
}

// inetProbeProxy: Angaben für die Probe ohne Änderung; nur über die Standardeingabe an den eigenen Prozess.
type inetProbeProxy struct {
	URL, User, Pass string
	Ident           string
	Direct, Fixed   []string
}

type inetProxyCheckReq struct {
	URL      string   `json:"url"`
	User     string   `json:"user"`
	Password string   `json:"password"` // leer = das eingetragene behalten, nur bei gleicher Adresse und gleichem Benutzer
	Direct   string   `json:"direct"`
	Keys     []string `json:"keys"`
	Ident    string   `json:"ident"`    // eigenes Zertifikat samt Schlüssel (PEM); leer = das eingetragene behalten, nur bei gleicher Adresse
	NoIdent  bool     `json:"no_ident"` // ohne eigenes Zertifikat
}

type inetDraft struct {
	mu   sync.Mutex
	id   string
	conf inet.Proxy
	sec  inetSecret
	res  []inet.Result
	peer *inet.PeerProbe
	at   time.Time
}

// inetDraftView: die geprüften, noch nicht angewendeten Angaben für die Seite.
type inetDraftView struct {
	ID      string        `json:"id"`
	Proxy   inetProxyView `json:"proxy"`
	Results []inet.Result `json:"results"`

	Peer *inet.PeerProbe `json:"peer,omitempty"` // anderer Server im Verbund
}

func inetView(p inet.Proxy, ident string) inetProxyView {
	v := inetProxyView{URL: p.URL, User: p.User, Direct: append([]string{}, p.Direct...), Relay: p.NeedsRelay(), ID: p.ID}
	if p.Cert != "" {
		c, err := inet.IdentInfo([]byte(ident))
		if err != nil {
			c = inet.Cert{Fingerprint: p.Cert}
		}
		c.PEM = ""
		v.Cert = &c
	}
	return v
}

// inetIdent: das hinterlegte eigene Zertifikat samt Schlüssel; "" = keines oder nicht lesbar.
func (a *updateAgent) inetIdent() string {
	raw, _ := os.ReadFile(a.inetPath(inetProxyDir + "/ident"))
	return string(raw)
}

func (a *updateAgent) inetProxyConf() (inet.Proxy, bool) {
	raw, _ := os.ReadFile(a.inetPath(inetProxyDir + "/conf"))
	return inet.ReadProxyConf(raw)
}

func (a *updateAgent) inetProxyStatus(ctx context.Context) *inetProxyView {
	p, ok := a.inetProxyConf()
	if !ok {
		return nil
	}
	v := inetView(p, a.inetIdent())
	v.RelayUp = v.Relay && a.mode == "systemd" && a.osUnitIsActive(ctx, inetRelayUnit)
	return &v
}

// inetFound: Proxy-Angaben am Server, die nicht vom PDH stammen (von Hand oder von pdh-install.sh).
func (a *updateAgent) inetFound() []inetFoundProxy {
	out := []inetFoundProxy{}
	look := func(kind string, info bool, patterns ...string) {
		for _, p := range patterns {
			files, _ := filepath.Glob(p)
			for _, f := range files {
				fi, err := os.Stat(f)
				if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
					continue
				}
				raw, err := os.ReadFile(f)
				if err != nil || slices.Contains(strings.Split(strings.ReplaceAll(string(raw), "\r", ""), "\n"), inetMark) {
					continue
				}
				if addr, ok := inet.FindProxy(kind, raw); ok {
					where := filepath.ToSlash(f)
					if a.inetRoot != "" {
						where = strings.TrimPrefix(where, filepath.ToSlash(a.inetRoot))
					}
					out = append(out, inetFoundProxy{inet.FoundProxy{Where: where, Addr: addr}, info})
				}
			}
		}
	}
	env := []string{a.inetPath("/etc/pdh/proxy.env"), a.inetPath("/etc/pdh/pdh.env"), a.inetPath("/etc/pdh/update-agent.env"), filepath.Join(a.repoDir, ".env"),
		a.inetPath("/etc/default/docker"), a.inetPath("/etc/systemd/system.conf"), a.inetPath("/etc/systemd/system.conf.d/*.conf"), a.inetPath("/etc/systemd/system/service.d/*.conf")}
	for _, u := range []string{"pdh", "pdh-update-agent", "docker"} {
		for _, d := range []string{"/etc/systemd/system/", "/usr/lib/systemd/system/"} {
			env = append(env, a.inetPath(d+u+".service"), a.inetPath(d+u+".service.d/*.conf"))
		}
	}
	look("env", false, env...)
	look("apt", false, a.inetPath("/etc/apt/apt.conf"), a.inetPath("/etc/apt/apt.conf.d/*"))
	look("docker", false, a.inetPath("/etc/docker/daemon.json"))
	look("git", false, a.inetPath("/etc/gitconfig"), a.inetPath("/root/.gitconfig"))
	look("env", true, a.inetPath("/etc/environment"))
	return out
}

func inetFoundBlocks(l []inetFoundProxy) bool {
	return slices.ContainsFunc(l, func(f inetFoundProxy) bool { return !f.Info })
}

func (a *updateAgent) inetFixedDirect() []string {
	host, _ := os.Hostname()
	var own []string
	addrs, _ := net.InterfaceAddrs()
	for _, ad := range addrs {
		if n, ok := ad.(*net.IPNet); ok && n.IP.IsGlobalUnicast() && len(own) < 20 {
			own = append(own, n.IP.String())
		}
	}
	return inet.FixedDirect(host, append(own, a.inetClusterAddrs()...))
}

// inetProxyInput prüft die Angaben und ergänzt, was nicht neu eingegeben ist: Kennwort und eigenes Zertifikat.
func (a *updateAgent) inetProxyInput(req inetProxyCheckReq) (p inet.Proxy, sec inetSecret, err error) {
	if p.URL, err = inet.ParseProxyURL(req.URL); err != nil {
		return
	}
	p.User = strings.TrimSpace(req.User)
	if err = inet.CheckLogin(p.User, req.Password); err != nil {
		return
	}
	if p.Direct, err = inet.ParseExceptions(req.Direct); err != nil {
		return
	}
	sec.pass = req.Password
	cur, have := a.inetProxyConf()
	if have {
		h, port, _ := net.SplitHostPort(p.Host())
		if ip := net.ParseIP(h); port == strconv.Itoa(cur.Port) && (h == "localhost" || ip != nil && ip.IsLoopback()) {
			return p, sec, errors.New("Diese Adresse gehört dem PDH selbst. Bitte die Adresse des Proxys eintragen.")
		}
	}
	if p.User != "" && sec.pass == "" {
		// Nie an eine andere Adresse: Sonst ließe sich das gespeicherte Kennwort an einen fremden Rechner schicken.
		if !have || cur.URL != p.URL || cur.User != p.User {
			return p, sec, errors.New("Bitte das Kennwort eintragen. Das gespeicherte gilt nur für die bisherige Adresse und den bisherigen Benutzer.")
		}
		raw, err := os.ReadFile(a.inetPath(inetProxyDir + "/login"))
		if err != nil {
			return p, sec, errors.New("Das gespeicherte Kennwort ist nicht lesbar. Bitte neu eintragen.")
		}
		sec.pass = string(raw)
	}
	switch {
	case req.Ident != "":
		id, err := inet.ParseIdent([][]byte{[]byte(req.Ident)}, "", a.now())
		if err != nil {
			return p, sec, err
		}
		p.Cert, sec.ident = id.Fingerprint, id.Secret
	case !req.NoIdent && have && cur.Cert != "":
		// wie beim Kennwort: nur gegenüber dem bisherigen Proxy
		if cur.URL != p.URL {
			return p, sec, errors.New("Das eigene Zertifikat gilt nur für die bisherige Adresse. Bitte die Datei noch einmal wählen oder „Eigenes Zertifikat entfernen“ ankreuzen.")
		}
		if p.Cert, sec.ident = cur.Cert, a.inetIdent(); p.CheckIdent(sec.ident) != nil {
			return p, sec, errors.New("Das gespeicherte Zertifikat ist nicht lesbar. Bitte die Datei noch einmal wählen.")
		}
	}
	if p.Cert != "" {
		if err := p.IdentFits(); err != nil {
			return p, sec, err
		}
	}
	if have && req.Password == "" && cur.URL == p.URL && cur.User == p.User && slices.Equal(cur.Direct, p.Direct) && cur.Cert == p.Cert {
		return p, sec, errors.New("Diese Angaben sind schon eingetragen.")
	}
	return p, sec, nil
}

func (a *updateAgent) inetProxyCheckHandler(w http.ResponseWriter, r *http.Request) {
	var req inetProxyCheckReq
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*inet.MaxIdentFile)).Decode(&req) != nil {
		inetFail(w, http.StatusBadRequest, "ungültige Anfrage")
		return
	}
	switch {
	case a.mode != "systemd":
		inetFail(w, http.StatusConflict, inetDockerMsg)
		return
	case inetFoundBlocks(a.inetFound()):
		inetFail(w, http.StatusConflict, inetFoundMsg)
		return
	}
	p, sec, err := a.inetProxyInput(req)
	if err == nil {
		_, err = inetSelect(inetAllTargets(a.inetFsRoot()), req.Keys)
	}
	if err != nil {
		inetFail(w, http.StatusBadRequest, err.Error())
		return
	}
	res, peer, err := a.inetProbeBoth(r.Context(), inetProbeReq{Keys: req.Keys, Proxy: &inetProbeProxy{URL: p.URL, User: p.User, Pass: sec.pass, Ident: sec.ident, Direct: p.Direct, Fixed: a.inetFixedDirect()}},
		&inet.ProbeAsk{Keys: req.Keys, Proxy: &p, Pass: sec.pass, Ident: sec.ident})
	if err != nil {
		log.Printf("internetzugang: Prüfung gescheitert: %v", err)
		inetFail(w, http.StatusOK, "Die Prüfung ist am Server gescheitert – bitte noch einmal versuchen")
		return
	}
	d := &a.inetDraft
	d.mu.Lock()
	d.id, d.conf, d.sec, d.res, d.peer, d.at = inetNewID(), p, sec, res, peer, a.now()
	draft := d.id
	d.mu.Unlock()
	time.AfterFunc(inetDraftKeep, func() { d.drop(draft) })
	writeMountJSON(w, http.StatusOK, map[string]any{"ok": true, "draft": inetDraftView{draft, inetView(p, sec.ident), res, peer}})
}

func (d *inetDraft) view(now time.Time) *inetDraftView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.id == "" || now.Sub(d.at) > inetDraftKeep {
		return nil
	}
	return &inetDraftView{d.id, inetView(d.conf, d.sec.ident), d.res, d.peer}
}

func (d *inetDraft) drop(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.id == id {
		d.id, d.sec, d.conf, d.res, d.peer = "", inetSecret{}, inet.Proxy{}, nil, nil
	}
}

func (d *inetDraft) take(id string, now time.Time) (inet.Proxy, inetSecret, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if id == "" || d.id != id || now.Sub(d.at) > inetDraftKeep {
		return inet.Proxy{}, inetSecret{}, false
	}
	return d.conf, d.sec, true
}

// inetProxyFiles: der gewünschte Stand des Ordners „proxy“. Bei einer Änderung der Zertifikate bleibt er, wie er ist.
func (a *updateAgent) inetProxyFiles(req inetApplyReq, id string) (map[string]string, error) {
	cur, have := a.inetProxyConf()
	switch req.Action {
	case "proxy_off":
		if !have {
			return nil, errors.New("Es ist kein Proxy eingetragen")
		}
		return nil, nil
	case "proxy_set":
		if inetFoundBlocks(a.inetFound()) {
			return nil, errors.New(inetFoundMsg)
		}
		p, sec, ok := a.inetDraft.take(req.Draft, a.now())
		if !ok {
			return nil, errors.New(inetDraftMsg)
		}
		p.ID = id
		return a.inetRender(p, sec, cur)
	}
	if !have {
		return nil, nil
	}
	out := map[string]string{}
	for _, n := range inet.ProxyFiles {
		raw, err := os.ReadFile(a.inetPath(inetProxyDir + "/" + n))
		if errors.Is(err, os.ErrNotExist) && inet.ProxyFileOptional(n) {
			continue
		}
		if err != nil {
			return nil, errors.New("Die Angaben zum Proxy sind am Server nicht lesbar.")
		}
		out[n] = string(raw)
	}
	return out, nil
}

// inetRender: die Dateien dieses Servers zu geprüften Angaben.
func (a *updateAgent) inetRender(p inet.Proxy, sec inetSecret, cur inet.Proxy) (map[string]string, error) {
	if p.NeedsRelay() {
		if p.Port = inetRelayPort(cur); p.Port == 0 {
			return nil, errors.New("Für die Verbindung zum Proxy ist kein Port frei (3129 bis 3148).")
		}
	}
	var apt []string
	for _, t := range inetAptTargets(a.inetFsRoot()) {
		apt = append(apt, t.Host)
	}
	return inet.ProxyRender{Proxy: p, Pass: sec.pass, Ident: sec.ident, Fixed: a.inetFixedDirect(), Apt: apt, Mark: inetMark}.Files(), nil
}

// inetRelayPort: Der Vermittler behält seinen Port – Docker und offene Programme kennen ihn noch.
func inetRelayPort(cur inet.Proxy) int {
	if cur.Port >= inet.RelayPortFrom && cur.Port <= inet.RelayPortTo {
		return cur.Port
	}
	for p := inet.RelayPortFrom; p <= inet.RelayPortTo; p++ {
		if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			l.Close()
			return p
		}
	}
	return 0
}

// inetRelay: der Vermittler als eigener Dienst (pdh-internet.service). Adresse und Kennwort kommen von systemd als Dateien,
// die nur dieser Dienst lesen kann.
func inetRelay() error {
	dir := os.Getenv("CREDENTIALS_DIRECTORY")
	raw, err := os.ReadFile(filepath.Join(dir, "conf"))
	if dir == "" {
		return errors.New("internet-vermittler: Die Zugangsdateien von systemd fehlen. Das ist so, wenn er nicht als Dienst pdh-internet startet oder der Server sie nicht bereitstellen kann (z. B. in einem LXC-Container).")
	}
	if err != nil {
		return errors.New("internet-vermittler: Die Zugangsdatei „conf“ ist nicht lesbar.")
	}
	p, ok := inet.ReadProxyConf(raw)
	if !ok || p.Port == 0 {
		return errors.New("internet-vermittler: Angaben unvollständig")
	}
	var pass []byte
	if p.User != "" {
		if pass, err = os.ReadFile(filepath.Join(dir, "login")); err != nil {
			return errors.New("internet-vermittler: Kennwort fehlt")
		}
	}
	var ident []byte
	if p.Cert != "" {
		if ident, err = os.ReadFile(filepath.Join(dir, "ident")); err != nil || p.CheckIdent(string(ident)) != nil {
			return errors.New("internet-vermittler: Das eigene Zertifikat fehlt oder ist unbrauchbar")
		}
	}
	up, err := p.Upstream(string(pass))
	if err != nil {
		return errors.New("internet-vermittler: Adresse unbrauchbar")
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port)))
	if err != nil {
		return err
	}
	if s := os.Getenv("NOTIFY_SOCKET"); s != "" { // systemd: bereit
		if c, err := net.Dial("unixgram", s); err == nil {
			_, _ = c.Write([]byte("READY=1"))
			c.Close()
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	log.SetFlags(0)
	return (&inet.Relay{Upstream: up, Ident: string(ident), Log: func(s string) { log.Print(s) }}).Serve(ctx, l)
}

// inetProxyTrouble: Liegt es am Proxy, dass GitHub nicht antwortet? "" = kein Proxy oder er ist nicht schuld.
func (a *updateAgent) inetProxyTrouble(ctx context.Context) string {
	addr := ""
	if p, ok := a.inetProxyConf(); ok {
		addr = p.Host()
	} else if addr = svcProxyAddr(); addr == "" {
		return ""
	}
	run := a.inetProbe
	if run == nil {
		run = inetProbeProcess
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := run(ctx, inetProbeReq{Keys: []string{"github"}})
	if err != nil || len(res) != 1 {
		return ""
	}
	switch res[0].State {
	case inet.StateProxyDown:
		return "Der Proxy " + addr + " antwortet nicht."
	case inet.StateProxyAuth, inet.StateProxyKind:
		return "Der Proxy " + addr + " nimmt die Anmeldung nicht an."
	case inet.StateProxyNeed:
		return "Der Proxy " + addr + " verlangt ein eigenes Zertifikat."
	case inet.StateProxyCert:
		return "Der Proxy " + addr + " nimmt das eigene Zertifikat nicht an."
	case inet.StateProxyTrust:
		return "Der Proxy " + addr + " hat ein Zertifikat, dem dieser Server nicht vertraut."
	case inet.StateProxyDeny:
		return "Der Proxy " + addr + " lehnt github.com ab."
	case inet.StateDown:
		if res[0].Proxy {
			return "Der Proxy " + addr + " kann der Grund sein: GitHub antwortet über ihn nicht."
		}
	}
	return ""
}

const inetSyncUnit = "pdh-internet-abgleich"

// inetSync: Der Vermittler ist eine eigene Kopie dieses Programms. Nach einem Update bringt das Skript sie auf den neuen Stand,
// sobald nichts anderes läuft (es startet den Vermittler neu). done = nichts mehr zu tun.
func (a *updateAgent) inetSync(ctx context.Context) (done bool) {
	if a.mode != "systemd" {
		return true
	}
	if _, ok := a.inetProxyConf(); !ok {
		return true
	}
	release, busy := a.lockTryExclusive(lockInternet)
	if busy != "" {
		return false
	}
	defer release()
	if a.inetPending() || a.inetRunning(ctx) || a.inetOther() != "" {
		return false
	}
	// eigene Datei: „pdh-internet.sh“ daneben gehört einem Auftrag
	script := a.inetPath("/run/pdh-internet/abgleich.sh")
	err := os.MkdirAll(filepath.Dir(script), 0o700)
	if err == nil {
		err = os.WriteFile(script, inetScriptLF(), 0o700)
	}
	if err != nil {
		log.Printf("internetzugang: Abgleich des Vermittlers: %v", err)
		return true
	}
	out, err := a.execUnit(ctx, unitCall{Unit: inetSyncUnit, OutFile: a.osOutFile(inetSyncUnit), Label: "abgleich", Timeout: 3 * time.Minute,
		Argv: []string{"bash", script, "abgleich", inetExecutable()}})
	if err != nil {
		log.Printf("internetzugang: Abgleich des Vermittlers gescheitert: %v %s", err, netLastLine(string(out), nil))
	} else if s := strings.TrimSpace(string(out)); s != "" {
		log.Printf("internetzugang: %s", s)
	}
	return true
}

func (a *updateAgent) inetSyncLoop(ctx context.Context) {
	for !a.inetSync(ctx) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

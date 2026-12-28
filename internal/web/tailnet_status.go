package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"pdh/internal/core/listenport"
)

// Seite „Tailnet“ (0.82.127): Zustand dieses Servers im Tailnet – hier nur lesend
// (eingerichtet wird allein über den Update-Agenten, tailnet_setup.go).
// Das PDH selbst ruft ausschließlich `tailscale status --json` und `tailscale serve status --json` auf,
// ändert nichts und meldet nichts an. Die Ausgabe wird nie ganz gezeigt: nur Name, Anmeldung,
// Adressen, ob „tailscale serve“ https auf Port 443 bedient, wohin es zeigt und ob Funnel an ist.
// Der Prozess bekommt eine schlanke feste Umgebung (nie die des PDH mit ihren Geheimnissen).

const (
	tailnetMaxOutput = 8 << 20 // mehr lesen wir nie
	tailnetCacheFor  = 15 * time.Second
)

// tailnetCmdTimeout: gemeinsame Frist für alles, was zu einer Abfrage gehört (auch der Rückfall). In Tests kürzer.
var tailnetCmdTimeout = 4 * time.Second

// tailnetRunner führt `tailscale <args>` aus und liefert die Standardausgabe. In Tests austauschbar.
var tailnetRunner = runTailscale

var errTailscaleMissing = errors.New("tailscale nicht installiert")

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > l.max {
		return 0, errors.New("ausgabe zu groß")
	}
	return l.buf.Write(p)
}

// tailnetEnv: feste, schlanke Umgebung für den Aufruf.
func tailnetEnv() []string {
	path := "/usr/sbin:/usr/bin:/sbin:/bin"
	if p := os.Getenv("PATH"); p != "" {
		path = p
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = os.TempDir()
	}
	return []string{"PATH=" + path, "LC_ALL=C", "HOME=" + home}
}

func runTailscale(ctx context.Context, args ...string) ([]byte, error) {
	path, err := exec.LookPath("tailscale")
	if err != nil {
		return nil, errTailscaleMissing
	}
	ctx, cancel := context.WithTimeout(ctx, tailnetCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = tailnetEnv()
	cmd.WaitDelay = time.Second
	out := &limitedBuffer{max: tailnetMaxOutput}
	errb := &limitedBuffer{max: 4096}
	cmd.Stdout = out
	cmd.Stderr = errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("timeout")
		}
		return nil, errors.New(strings.TrimSpace(errb.buf.String()) + " | " + err.Error())
	}
	return out.buf.Bytes(), nil
}

// Grund, warum Tailscale nicht gelesen werden konnte.
type tailnetProblem int

const (
	tnOK      tailnetProblem = iota
	tnMissing                // nicht installiert
	tnDenied                 // Zugriff verweigert
	tnDown                   // Dienst antwortet nicht
	tnUnknown                // anderer Fehler oder unlesbare Ausgabe
)

func classifyTailnetErr(err error) tailnetProblem {
	if errors.Is(err, errTailscaleMissing) {
		return tnMissing
	}
	m := strings.ToLower(err.Error())
	switch {
	case strings.Contains(m, "permission denied"), strings.Contains(m, "access denied"), strings.Contains(m, "operator"):
		return tnDenied
	case strings.Contains(m, "timeout"), strings.Contains(m, "failed to connect"), strings.Contains(m, "is tailscaled running"),
		strings.Contains(m, "no such file"), strings.Contains(m, "connection refused"), strings.Contains(m, "tailscaled"):
		return tnDown
	}
	return tnUnknown
}

// tailnetLocal: das Wenige, das die Seite zeigt.
type tailnetLocal struct {
	Installed      bool           // tailscale gefunden
	Readable       bool           // Abfrage hat geantwortet
	Problem        tailnetProblem // wenn nicht lesbar
	LoggedIn       bool           // BackendState == Running
	State          string         // Zustand wie von Tailscale gemeldet (nur eine Auswahl wird gezeigt)
	Name           string         // Name im Tailnet ohne Punkt am Ende
	Addrs          []string       // Tailnet-Adressen
	ServeKnown     bool           // serve status gelesen
	ServeHTTPS     bool           // https auf Port 443 wird durch „tailscale serve“ bedient
	ServeProxy     string         // Ziel von „/“ auf Port 443 für den eigenen Namen (nur Schema, Host, Port)
	ServeNoEntry   bool           // kein Serve-Eintrag auf 443 für diesen Server
	ServeOthers    []string       // Namen anderer Hosts mit Eintrag auf 443
	FunnelPorts    []string       // Ports mit eingeschaltetem Funnel
	FunnelCmdPorts []string       // davon Ports, für die ein genauer Abschaltbefehl sicher passt (https, Wurzelpfad, Hintergrund)
	FunnelPDHPorts []string       // davon Ports, deren Freigabe auf das PDH zeigt (Hinweis zum Wiederherstellen)
	FunnelOther    bool          // mindestens ein Port ohne sicheren Befehl (TCP, eigener Pfad, Vordergrund-Sitzung)
	ServeToPDH     bool           // das Ziel ist das PDH selbst
	PDHPort        string         // Port, auf dem dieses PDH lauscht (für den Wiederherstellungsbefehl)
	Funnel         bool           // Funnel für Port 443 an: öffentlich im Internet
}

// FunnelToPDH: zeigt die Freigabe dieses Ports auf das PDH?
func (t tailnetLocal) FunnelToPDH(port string) bool {
	for _, p := range t.FunnelPDHPorts {
		if p == port {
			return true
		}
	}
	return false
}

// SuggestURL: der Name als Vorschlag für das Feld (https://name.ts.net), leer wenn unbrauchbar.
func (t tailnetLocal) SuggestURL() string {
	if t.Name == "" {
		return ""
	}
	v, err := validTailnetURL("https://" + t.Name)
	if err != nil {
		return ""
	}
	return v
}

// StateText: Zustand für die Anzeige; unbekannte Werte erscheinen nie ungeprüft.
func (t tailnetLocal) StateText(lang string) string {
	switch t.State {
	case "Running":
		return tr(lang, "angemeldet")
	case "NeedsLogin":
		return tr(lang, "nicht angemeldet")
	case "NeedsMachineAuth":
		return tr(lang, "wartet auf Freigabe in der Tailscale-Verwaltung")
	case "Stopped":
		return tr(lang, "gestoppt")
	case "Starting":
		return tr(lang, "startet")
	}
	return tr(lang, "unbekannt")
}

// ProblemText: warum nichts zu lesen ist.
func (t tailnetLocal) ProblemText(lang string) string {
	switch t.Problem {
	case tnMissing:
		return tr(lang, "Tailscale ist auf diesem Server nicht installiert. Ohne Tailscale erreichen die Terminals den Server nur über das Firmennetz.")
	case tnDenied:
		return tr(lang, "Der Zugriff auf Tailscale ist verweigert: der Dienstbenutzer des PDH darf Tailscale nicht abfragen.")
	case tnDown:
		return tr(lang, "Tailscale antwortet nicht (läuft der Dienst „tailscaled“?).")
	}
	return tr(lang, "Der Zustand von Tailscale ist gerade nicht lesbar.")
}

type tsStatusJSON struct {
	BackendState string   `json:"BackendState"`
	TailscaleIPs []string `json:"TailscaleIPs"`
	Self         struct {
		DNSName string `json:"DNSName"`
	} `json:"Self"`
}

// tsServeConfig: eine Serve-Konfiguration (hintergrund) oder eine Vordergrund-Sitzung (ipn/serve.go).
type tsServeConfig struct {
	TCP map[string]struct {
		HTTPS      bool   `json:"HTTPS"`
		TCPForward string `json:"TCPForward"`
	} `json:"TCP"`
	Web map[string]struct {
		Handlers map[string]struct {
			Proxy string `json:"Proxy"`
		} `json:"Handlers"`
	} `json:"Web"`
	AllowFunnel map[string]bool `json:"AllowFunnel"`
}

type tsServeJSON struct {
	tsServeConfig
	Foreground map[string]tsServeConfig `json:"Foreground"` // Sitzungs-ID → Konfiguration (ohne --bg)
}

// pdhServerPort: Port, auf dem dieses PDH lauscht (Vorgabe 8090).
func pdhServerPort() string {
	if p := pdhListenPort(); p != "" {
		return p
	}
	return "8090"
}

// pdhListenPort: der laufende Port (kann vom eingestellten abweichen: neu gespeichert oder beim
// Start ausgewichen), sonst der Wert der Umgebung ("" = keiner).
func pdhListenPort() string {
	if p := listenport.Active().Port; p != 0 {
		return strconv.Itoa(p)
	}
	return strings.TrimSpace(os.Getenv("PDH_SERVER_PORT"))
}

// serveTargetIsPDH: zeigt das Ziel auf localhost/127.0.0.1/::1 mit dem Port des PDH?
func serveTargetIsPDH(proxy, port string) bool {
	u, err := url.Parse(proxy)
	if err != nil || u.Host == "" {
		return false
	}
	h := u.Hostname()
	if h != "localhost" && h != "127.0.0.1" && h != "::1" {
		return false
	}
	p := u.Port()
	if p == "" {
		p = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return p == port
}

type serveCfgRef struct {
	c  tsServeConfig
	fg bool
}

// parseTailnetServe wertet `serve status --json` aus. Für denselben Host und Port gilt wie in Tailscale
// (ipn/serve.go FindWeb) zuerst die Vordergrund-Konfiguration (Sitzungen in fester Reihenfolge), dann der
// Hintergrund; „dieses PDH“ kommt aus dem tatsächlich wirksamen Handler.
func parseTailnetServe(raw []byte, pdhPort, selfName string, t *tailnetLocal) {
	var sv tsServeJSON
	if json.Unmarshal(raw, &sv) != nil {
		return
	}
	t.ServeKnown = true
	ids := make([]string, 0, len(sv.Foreground))
	for id := range sv.Foreground {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var cfgs []serveCfgRef
	for _, id := range ids {
		cfgs = append(cfgs, serveCfgRef{sv.Foreground[id], true})
	}
	cfgs = append(cfgs, serveCfgRef{sv.tsServeConfig, false})

	// wirksamer Eintrag je Host:Port = erste Konfiguration in dieser Reihenfolge, die ihn kennt
	effective := map[string]serveCfgRef{}
	var order []string
	tcp443Seen := false
	for _, r := range cfgs {
		for hostport := range r.c.Web {
			if _, ok := effective[hostport]; !ok {
				effective[hostport] = r
				order = append(order, hostport)
			}
		}
		// Der Tailnet-Name der Terminals hat keinen Port: gemeint ist https auf Port 443. Wirksam ist die
		// erste Konfiguration (Vordergrund vor Hintergrund), die Port 443 überhaupt kennt; eine reine
		// TCP-Weiterleitung dort schaltet https für diesen Port ab.
		if p, ok := r.c.TCP["443"]; ok && !tcp443Seen {
			tcp443Seen = true
			t.ServeHTTPS = p.HTTPS && p.TCPForward == ""
		}
	}
	sort.Strings(order)
	for _, hostport := range order {
		host, port, err := net.SplitHostPort(hostport)
		if err != nil || port != "443" {
			continue
		}
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if selfName == "" || host != selfName {
			if len(t.ServeOthers) < 5 && len(host) <= 80 {
				t.ServeOthers = append(t.ServeOthers, host)
			}
			continue
		}
		if tcp443Seen && !t.ServeHTTPS {
			continue // Port 443 ist eine TCP-Weiterleitung: der Web-Eintrag wird nicht bedient
		}
		if h, ok := effective[hostport].c.Web[hostport].Handlers["/"]; ok {
			t.ServeProxy = safeProxy(h.Proxy)
			t.ServeToPDH = serveTargetIsPDH(h.Proxy, pdhPort)
		}
	}
	t.ServeNoEntry = t.ServeProxy == ""

	pdhPorts := map[string]bool{} // Funnel-Port → der wirksame Handler dieses Ports zeigt auf das PDH
	ports := map[string]bool{}    // Funnel-Port → ein genauer Abschaltbefehl passt sicher
	for _, r := range cfgs {
		for hostport, on := range r.c.AllowFunnel { // Funnel auf irgendeinem Port macht den Server öffentlich
			if !on {
				continue
			}
			host, port, err := net.SplitHostPort(hostport)
			if err != nil || len(port) > 5 {
				continue
			}
			host = strings.ToLower(strings.TrimSuffix(host, "."))
			safe := !r.fg && selfName != "" && host == selfName // nur der aktuelle Name dieses Knotens
			if eff, ok := effective[hostport]; !ok || eff.fg {
				safe = false
			} else if tcp, ok := eff.c.TCP[port]; !ok || !tcp.HTTPS || tcp.TCPForward != "" {
				safe = false // TCP-Weiterleitung oder unbekannt
			} else if hs := eff.c.Web[hostport].Handlers; len(hs) == 0 {
				safe = false
			} else {
				for path := range hs {
					if path != "/" {
						safe = false // eigener Pfad: der Befehl müsste den Pfad nennen
					}
				}
			}
			toPDH := false
			if eff, ok := effective[hostport]; ok && safe {
				toPDH = serveTargetIsPDH(eff.c.Web[hostport].Handlers["/"].Proxy, pdhPort)
			}
			if prev, seen := ports[port]; seen {
				safe = safe && prev // irgendwo unsicher: insgesamt unsicher
				toPDH = toPDH && pdhPorts[port]
			}
			ports[port] = safe
			pdhPorts[port] = toPDH
		}
	}
	for port, safe := range ports {
		t.FunnelPorts = append(t.FunnelPorts, port)
		if safe {
			t.FunnelCmdPorts = append(t.FunnelCmdPorts, port)
			if pdhPorts[port] {
				t.FunnelPDHPorts = append(t.FunnelPDHPorts, port)
			}
		} else {
			t.FunnelOther = true
		}
	}
	sort.Strings(t.FunnelPorts)
	sort.Strings(t.FunnelCmdPorts)
	t.Funnel = len(t.FunnelPorts) > 0
}

// safeProxy: vom Proxy-Ziel nur Schema, Host und Port – nie Benutzerangaben, Pfad oder Query.
func safeProxy(proxy string) string {
	u, err := url.Parse(proxy)
	if err != nil || u.Host == "" || u.Scheme == "" {
		return "?"
	}
	out := u.Scheme + "://" + u.Host
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

// flagRejected: lehnt die Tailscale-Version nur das Flag --peers ab?
func flagRejected(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "flag provided but not defined") || strings.Contains(m, "unknown flag")
}

// readTailnetLocal fragt Tailscale dieses Servers ab (beide Aufrufe zugleich, Frist wenige Sekunden).
func readTailnetLocal(ctx context.Context) tailnetLocal {
	t := tailnetLocal{PDHPort: pdhServerPort()}
	var rawSt, rawSv []byte
	var errSt, errSv error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		sctx, cancel := context.WithTimeout(ctx, tailnetCmdTimeout) // eine Frist für beide Aufrufe
		defer cancel()
		rawSt, errSt = tailnetRunner(sctx, "status", "--json", "--peers=false")
		if errSt != nil && flagRejected(errSt) { // ältere Version ohne --peers
			rawSt, errSt = tailnetRunner(sctx, "status", "--json")
		}
	}()
	go func() {
		defer wg.Done()
		rawSv, errSv = tailnetRunner(ctx, "serve", "status", "--json")
	}()
	wg.Wait()
	serveOK := errSv == nil // die Serve-Auswertung hängt nicht am Status: Funnel-Warnung auch bei Statusfehler
	if errSt != nil {
		t.Problem = classifyTailnetErr(errSt)
		t.Installed = t.Problem != tnMissing
		if serveOK && t.Installed {
			parseTailnetServe(rawSv, pdhServerPort(), "", &t)
		}
		return t
	}
	t.Installed = true
	var st tsStatusJSON
	if json.Unmarshal(rawSt, &st) != nil {
		t.Problem = tnUnknown
		if serveOK {
			parseTailnetServe(rawSv, pdhServerPort(), "", &t)
		}
		return t
	}
	t.Readable = true
	t.State = st.BackendState
	t.LoggedIn = st.BackendState == "Running"
	t.Name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(st.Self.DNSName)), ".")
	for _, a := range st.TailscaleIPs {
		if len(t.Addrs) < 4 && len(a) <= 45 {
			t.Addrs = append(t.Addrs, a)
		}
	}
	if serveOK {
		parseTailnetServe(rawSv, pdhServerPort(), t.Name, &t)
	}
	return t
}

var (
	tnCacheMu  sync.Mutex
	tnCacheVal tailnetLocal
	tnCacheAt  time.Time
	tnFlight   singleflight.Group
)

// tailnetLocalCached: 15 s Zwischenspeicher; gleichzeitige Aufrufe teilen sich einen Abruf.
func tailnetLocalCached(ctx context.Context) tailnetLocal {
	tnCacheMu.Lock()
	if !tnCacheAt.IsZero() && time.Since(tnCacheAt) < tailnetCacheFor {
		v := tnCacheVal
		tnCacheMu.Unlock()
		return v
	}
	tnCacheMu.Unlock()
	v, _, _ := tnFlight.Do("tailnet", func() (any, error) {
		tnCacheMu.Lock()
		if !tnCacheAt.IsZero() && time.Since(tnCacheAt) < tailnetCacheFor {
			v := tnCacheVal
			tnCacheMu.Unlock()
			return v, nil
		}
		tnCacheMu.Unlock()
		// vom Aufruf unabhängig: bricht ein Besucher ab, bekommen die anderen trotzdem ein Ergebnis
		t := readTailnetLocal(context.WithoutCancel(ctx))
		tnCacheMu.Lock()
		tnCacheVal, tnCacheAt = t, time.Now()
		tnCacheMu.Unlock()
		return t, nil
	})
	return v.(tailnetLocal)
}

// resetTailnetCache: für Tests.
func resetTailnetCache() {
	tnCacheMu.Lock()
	tnCacheAt = time.Time{}
	tnCacheMu.Unlock()
}

package inet

// Proxy-Adresse, Ausnahmen und die daraus erzeugten Dateien. Eine Angabe im PDH, daraus je Programm die passende Fassung:
// Das Skript pdh-internet kopiert sie nur, damit Rücknahme und Notausgang ohne PDH und Agent gehen.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/http/httpproxy"
)

const (
	MaxExceptions = 50
	RelayPortFrom = 3129 // Vermittler: erster freier Port ab hier
	RelayPortTo   = 3148
)

// Proxy: die Angaben ohne Kennwort.
type Proxy struct {
	URL    string   // http://name:port oder https://name:port, nie mit Benutzer
	User   string   // leer = ohne Anmeldung
	Direct []string // eigene Ausnahmen
	Port   int      // Port des Vermittlers, 0 = keiner
	ID     string   // Kennung der Änderung
	Cert   string   `json:",omitempty"` // SHA-256 des eigenen Zertifikats (client.go), nur mit https://
}

// NeedsRelay: Mit Anmeldung bekommt kein Programm die echte Adresse, sonst stünde das Kennwort in Umgebung und
// Einstellungen. Auch einen https-Proxy versteht nicht jedes Programm.
func (p Proxy) NeedsRelay() bool { return p.User != "" || strings.HasPrefix(p.URL, "https://") }

// ClientURL: was die Programme eingetragen bekommen.
func (p Proxy) ClientURL() string {
	if p.NeedsRelay() {
		return "http://127.0.0.1:" + strconv.Itoa(p.Port)
	}
	return p.URL
}

// Host: Rechner und Port für die Anzeige.
func (p Proxy) Host() string {
	_, h, _ := strings.Cut(p.URL, "://")
	return h
}

var hostNameRe = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9])?)*$`)

func hostOK(h string) bool {
	if _, err := netip.ParseAddr(h); err == nil {
		return !strings.Contains(h, "%")
	}
	return len(h) <= 253 && hostNameRe.MatchString(h)
}

// ParseProxyURL prüft die eingegebene Adresse. Ohne „http://“ davor gilt http.
func ParseProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", textErr("Bitte die Proxy-Adresse eintragen, zum Beispiel http://proxy.firma.local:3128.")
	}
	if strings.Contains(raw, "@") {
		return "", textErr("Benutzer und Kennwort gehören in die eigenen Felder, nicht in die Adresse.")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	bad := textErr("Diese Proxy-Adresse ist unbrauchbar. Gebraucht werden Name oder IP-Adresse und Port, zum Beispiel http://proxy.firma.local:3128.")
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || len(raw) > 300 {
		return "", bad
	}
	if u.Scheme = strings.ToLower(u.Scheme); u.Scheme != "http" && u.Scheme != "https" {
		return "", textErr("Das PDH kann nur Proxys mit http:// oder https://. SOCKS geht nicht.")
	}
	host := strings.ToLower(u.Hostname())
	if !hostOK(host) {
		return "", bad
	}
	if u.Port() == "" {
		return "", textErr("In der Proxy-Adresse fehlt der Port, zum Beispiel :3128. Den nennt der Betreuer.")
	}
	if n, err := strconv.Atoi(u.Port()); err != nil || n < 1 || n > 65535 {
		return "", textErr("Der Port in der Proxy-Adresse ist ungültig. Erlaubt sind 1 bis 65535, zum Beispiel :3128.")
	}
	return u.Scheme + "://" + net.JoinHostPort(host, u.Port()), nil
}

// CheckLogin: Benutzer und Kennwort für „Basic“.
func CheckLogin(user, pass string) error {
	ctl := func(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }
	switch {
	case user == "" && pass != "":
		return textErr("Zum Kennwort fehlt der Benutzer.")
	case strings.Contains(user, ":"):
		return textErr("Der Benutzer darf keinen Doppelpunkt enthalten.")
	case len(user) > 200 || len(pass) > 500 || ctl(user) || ctl(pass):
		return textErr("Benutzer oder Kennwort sind zu lang oder enthalten unerlaubte Zeichen.")
	}
	return nil
}

// ParseExceptions: Rechnernamen, „.endung“, IP-Adressen und Netze, getrennt durch Leerraum, Komma oder Strichpunkt.
func ParseExceptions(raw string) ([]string, error) {
	var out []string
	for _, e := range strings.FieldsFunc(strings.ToLower(raw), func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) }) {
		shown := clean(e)
		if e = strings.TrimPrefix(e, "*"); e == "" {
			return nil, textErr("„*“ allein hieße: nie über den Proxy. Bitte einzelne Namen oder Netze eintragen.")
		}
		if p, err := netip.ParsePrefix(e); err == nil {
			if e = p.Masked().String(); p.Bits() == 0 {
				return nil, textErr("„%s“ umfasst alle Adressen. Bitte ein kleineres Netz eintragen.", shown)
			}
		} else if !hostOK(strings.TrimPrefix(e, ".")) {
			return nil, textErr("Die Ausnahme „%s“ ist unbrauchbar. Erlaubt sind Namen, Endungen wie .firma.local, IP-Adressen und Netze wie 10.0.0.0/8 – ohne http:// und ohne Port.", shown)
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	if len(out) > MaxExceptions {
		return nil, textErr("Höchstens %d Ausnahmen sind möglich. Bitte Netze oder Endungen zusammenfassen.", MaxExceptions)
	}
	return out, nil
}

// FixedDirect: geht nie über den Proxy – eigener Rechner, eigenes Netz, Partner und Zeuge (private Adressen), Tailscale.
func FixedDirect(hostname string, own []string) []string {
	out := []string{"localhost", "127.0.0.0/8", "127.0.0.1", "::1"}
	add := func(e string) {
		if e = strings.ToLower(strings.TrimSuffix(e, ".")); e != "" && hostOK(e) && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	add(hostname)
	for _, a := range own {
		add(a)
	}
	return append(out, "host.docker.internal", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "fc00::/7", "fe80::/10", ".local", ".ts.net")
}

// ProxyRender: was zum Erzeugen der Dateien nötig ist.
type ProxyRender struct {
	Proxy
	Pass  string
	Ident string   // eigenes Zertifikat samt Schlüssel
	Fixed []string // FixedDirect
	Apt   []string // Paketserver (Rechnernamen) des Betriebssystems
	Mark  string   // Kennzeichen des Skripts
}

// Pfade am Server. Der Ordner liegt neben /etc/pdh: Was dort liegt, wird gesichert und gespiegelt, das Kennwort des Proxys nie.
// Das Programm des Vermittlers ist eine eigene Kopie: Er läuft auch weiter, wenn das PDH auf eine ältere Fassung zurückgeht.
const (
	ProxyDir = "/etc/pdh-internet"
	RelayExe = "/usr/local/lib/pdh-internet/vermittler"
	// Mit eigenem Zertifikat eine zweite Kopie: Fassungen vor 0.82.532 ersetzen „vermittler“ durch ihr Programm, und das wiese sich nicht aus
	RelayExeIdent = "/usr/local/lib/pdh-internet/ausweis"
)

func (r ProxyRender) direct() []string {
	out := slices.Clone(r.Fixed)
	for _, e := range r.Direct {
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

// ProxyFiles: alle Dateien, die es dort geben kann. „login“ (nur das Kennwort) gibt es nur mit Anmeldung, „unit“ nur mit Vermittler.
// Ältere Fassungen kopieren nur diese: Etwas Neues, das nicht verloren gehen darf, gehört in „conf“ (stand.go).
var ProxyFiles = []string{"conf", "env", "apt", "nc", "login", "unit"}

// ProxyFileOptional: Fehlt diese Datei, ist der Stand trotzdem vollständig.
func ProxyFileOptional(name string) bool { return name == "login" || name == "unit" }

// Files: Name → Inhalt.
func (r ProxyRender) Files() map[string]string {
	client, list := r.ClientURL(), r.direct()
	no := strings.Join(list, ",")
	out := map[string]string{
		"conf": confProxy(r.Proxy, r.Ident),
		"env": fmt.Sprintf("%s\nHTTP_PROXY=%[2]s\nHTTPS_PROXY=%[2]s\nNO_PROXY=%[3]s\nhttp_proxy=%[2]s\nhttps_proxy=%[2]s\nno_proxy=%[3]s\n",
			r.Mark, client, no),
	}
	var apt strings.Builder
	fmt.Fprintf(&apt, "%s\nAcquire::http::Proxy \"%[2]s\";\nAcquire::https::Proxy \"%[2]s\";\n", r.Mark, client)
	for _, h := range r.aptDirect(client, no, list) {
		fmt.Fprintf(&apt, "Acquire::http::Proxy::%[1]s \"DIRECT\";\nAcquire::https::Proxy::%[1]s \"DIRECT\";\n", h)
	}
	out["apt"] = apt.String()
	// Nextcloud: Adresse ohne http://, Ausnahmen nur als Namen und einzelne Adressen
	nc := []string{strings.TrimPrefix(client, "http://")}
	for _, e := range list {
		if !strings.Contains(e, "/") {
			nc = append(nc, e)
		}
	}
	out["nc"] = strings.Join(nc, "\n") + "\n"
	if !r.NeedsRelay() {
		return out
	}
	login, exe := "", RelayExe
	if r.Cert != "" {
		exe = RelayExeIdent
	}
	if r.User != "" {
		out["login"] = r.Pass
		login = "LoadCredential=login:" + ProxyDir + "/login\n"
	}
	out["unit"] = r.Mark + `
[Unit]
Description=PDH: Verbindung zum Proxy (Internetzugang)
After=network.target
Before=pdh.service pdh-update-agent.service docker.service
StartLimitIntervalSec=0

[Service]
Type=notify
DynamicUser=yes
LoadCredential=conf:` + ProxyDir + `/conf
` + login + `ExecStart=` + exe + ` internet-vermittler
Restart=always
RestartSec=2
LimitCORE=0
LimitNOFILE=65536
NoNewPrivileges=yes
CapabilityBoundingSet=
ProtectSystem=strict
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
RestrictNamespaces=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native

[Install]
WantedBy=multi-user.target
`
	return out
}

// aptDirect: apt kennt keine Netze und Endungen. Einzelne Namen und Adressen gehen immer direkt, dazu jeder eingetragene
// Paketserver, den die Ausnahmen treffen.
func (r ProxyRender) aptDirect(client, no string, list []string) []string {
	var out []string
	add := func(h string) {
		if h != "" && !strings.Contains(h, ":") && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	for _, e := range list {
		if !strings.Contains(e, "/") && !strings.HasPrefix(e, ".") {
			add(e)
		}
	}
	via := (&httpproxy.Config{HTTPProxy: client, HTTPSProxy: client, NoProxy: no}).ProxyFunc()
	for _, h := range r.Apt {
		if p, err := via(&url.URL{Scheme: "https", Host: h}); hostOK(h) && err == nil && p == nil {
			add(h)
		}
	}
	return out
}

// ReadProxyConf liest „conf“ ohne die Geheimnisse; ok = es steht eine Adresse darin.
func ReadProxyConf(raw []byte) (p Proxy, ok bool) {
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "url":
			p.URL = v
		case "user":
			p.User = v
		case "direct":
			p.Direct = strings.Fields(v)
		case "port":
			p.Port, _ = strconv.Atoi(v)
		case "id":
			p.ID = v
		case "cert":
			p.Cert = v
		}
	}
	return p, p.URL != ""
}

// Upstream: Adresse samt Anmeldung – nur im Speicher von Vermittler und Probe.
func (p Proxy) Upstream(pass string) (*url.URL, error) {
	u, err := url.Parse(p.URL)
	if err == nil && p.User != "" {
		u.User = url.UserPassword(p.User, pass)
	}
	return u, err
}

// ProbeFunc: Weg der Probe mit diesen Angaben – wie später im Betrieb, samt Ausnahmen und der Regel des Vermittlers für Ziele.
func (p Proxy) ProbeFunc(pass string, fixed []string) (func(*http.Request) (*url.URL, error), error) {
	up, err := p.Upstream(pass)
	if err != nil {
		return nil, err
	}
	return p.probeFunc(up, fixed), nil
}

// ProbeVia: wie ProbeFunc. Bei einem https-Proxy geht die Probe durch einen eigenen Vermittler in diesem Prozess: Nur er trennt
// das Zertifikat für den Proxy von der Verbindung zum Ziel und erkennt, woran es liegt. asked = der Proxy hat danach gefragt.
func (p Proxy) ProbeVia(ctx context.Context, pass, ident string, fixed []string, roots *x509.CertPool) (via func(*http.Request) (*url.URL, error), asked func() bool, err error) {
	up, err := p.Upstream(pass)
	if err != nil || up.Scheme != "https" {
		via, err = p.ProbeFunc(pass, fixed)
		return via, func() bool { return false }, err
	}
	if _, err := identPair(ident); err != nil {
		return nil, nil, err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	r := &Relay{Upstream: up, Ident: ident, TLS: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, targets: outside{lookup: probeLookup}}
	go func() { _ = r.Serve(ctx, l) }()
	return p.probeFunc(&url.URL{Scheme: "http", Host: l.Addr().String()}, fixed), r.asked.Load, nil
}

var probeLookup func(context.Context, string) ([]netip.Addr, error) // nil = DNS des Servers; Tests

func (p Proxy) probeFunc(up *url.URL, fixed []string) func(*http.Request) (*url.URL, error) {
	no := strings.Join(ProxyRender{Proxy: p, Fixed: fixed}.direct(), ",")
	via := (&httpproxy.Config{HTTPProxy: "http://proxy", HTTPSProxy: "http://proxy", NoProxy: no}).ProxyFunc()
	targets := outside{lookup: probeLookup}
	return func(r *http.Request) (*url.URL, error) {
		if u, err := via(r.URL); err != nil || u == nil {
			return nil, err
		}
		if p.NeedsRelay() {
			port := r.URL.Port()
			if port == "" {
				port = map[string]string{"http": "80", "https": "443"}[r.URL.Scheme]
			}
			if why := targets.refuse(r.Context(), r.URL.Hostname(), port); why != "" {
				return nil, refusal(why, errProxyDeny)
			}
		}
		return up, nil
	}
}

// ── Vorhandene Angaben von Hand ───────────────────────────────

// FoundProxy: eine Proxy-Angabe, die nicht vom PDH stammt. Addr nie mit Benutzer oder Kennwort.
type FoundProxy struct {
	Where string `json:"where"`
	Addr  string `json:"addr"`
}

var (
	foundEnvRe  = regexp.MustCompile(`(?i)\b(?:https?|all)_proxy["']?\s*[=:]\s*["']?([^\s"';]+)`)
	foundAptRe  = regexp.MustCompile(`(?i)\bAcquire::https?::Proxy(?:-Auto-Detect|AutoDetect)?\s+"([^"]+)"`)
	foundAptBlk = regexp.MustCompile(`(?i)\bProxy(?:-Auto-Detect|AutoDetect)?\s+"([^"]+)"`) // Acquire { http { Proxy "…"; }; };
	foundDockRe = regexp.MustCompile(`(?i)"https?-?proxy"\s*:\s*"([^"]+)"`)
	foundGitRe  = regexp.MustCompile(`(?im)^\s*proxy\s*=\s*"?([^\s"]+)`)
	shownAddrRe = regexp.MustCompile(`^(?:[A-Za-z0-9._-]{1,255}|\[[0-9A-Fa-f:.]{2,45}\])(?::[0-9]{1,5})?$`)
)

// FindProxy sucht in einer Datei nach Proxy-Angaben; kind = env, apt, docker oder git. addr = "" heißt: nichts gefunden.
func FindProxy(kind string, raw []byte) (addr string, found bool) {
	res := map[string][]*regexp.Regexp{"env": {foundEnvRe}, "apt": {foundAptRe, foundAptBlk}, "docker": {foundDockRe}, "git": {foundGitRe}}[kind]
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		if t := strings.TrimSpace(l); !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "//") {
			lines = append(lines, l)
		}
	}
	text := strings.NewReplacer("\\\r\n", " ", "\\\n", " ").Replace(strings.Join(lines, "\n")) // Zeilen, die mit „\“ weitergehen
	for _, re := range res {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			v := text[m[2]:m[3]]
			if strings.EqualFold(v, "DIRECT") {
				continue
			}
			rest, _, _ := strings.Cut(text[m[3]:], "\n")
			if strings.Contains(rest, "@") {
				return "", true // Der Wert geht womöglich weiter, etwa mit einem Leerzeichen im Kennwort: lieber gar nichts zeigen
			}
			return ShowAddr(v), true
		}
	}
	return "", false
}

// ShowAddr: Rechner und Port einer Proxy-Angabe. Alles bis zum letzten @ fällt weg, Unlesbares wird nicht gezeigt.
func ShowAddr(v string) string {
	if i := strings.LastIndex(v, "@"); i >= 0 {
		v = v[i+1:]
	} else if _, rest, ok := strings.Cut(v, "://"); ok {
		v = rest
	}
	v, _, _ = strings.Cut(v, "/")
	if !shownAddrRe.MatchString(v) {
		return ""
	}
	return v
}

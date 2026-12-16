package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Netzschranke, Profilordner und Speicher-Vorprüfung der Anzeige (/s), plattformunabhängig und testbar.

// deadProxy: Proxy auf einer Loopback-Adresse, an der nichts lauscht. Alles, was nicht in der Ausnahmeliste steht,
// geht dorthin und scheitert – auch WebSocket, das der Anfragefilter von WebView2 nicht sieht.
const deadProxy = "127.0.0.1:9"

// browserArgs stellt die Schalter der WebView2-Umgebung zusammen: toter Proxy für alles außer dem eigenen Server
// (own, Ursprung) und den erlaubten Quellen (allow, Ursprünge); "<-loopback>" nimmt die stille Ausnahme für
// 127.0.0.1/localhost/[::1] zurück. Namensauflösung nur für diese Hosts (host-resolver-rules: keine Vorabauflösung
// fremder Namen), kein QUIC/WebTransport, keine neuen Fenster, kein SmartScreen. Der WebRTC-Schalter ("nur über den
// Proxy") wirkt in WebView2 158 laut Probe NICHT (STUN per UDP ging hinaus); WebRTC sperrt allein das Seitenskript
// (wakeScript, läuft in jedem Dokument samt Rahmen). Der Schalter bleibt als Versuch für andere Fassungen. Ein eigener Server mit unzulässigen Zeichen ist ein Fehler; eine solche Zusatzquelle wird
// weggelassen (sie bleibt gesperrt), nie eingefügt. own == "" ergibt eine Umgebung ohne erreichbares Ziel
// (Ersatzseite vor der ersten Anmeldung).
func browserArgs(own string, allow []string) ([]string, error) {
	bypass := []string{"<-loopback>"}
	rules := []string{"MAP * ~NOTFOUND"}
	add := func(raw string) error {
		host, port, err := proxyHost(raw)
		if err != nil {
			return err
		}
		bypass = append(bypass, net.JoinHostPort(host, port))
		// auch IP-Adressen: "MAP *" trifft im Laborbau belegt auch 127.0.0.1 (Fehler HOST_NAME_NOT_RESOLVED)
		rules = append(rules, "EXCLUDE "+host)
		return nil
	}
	if own != "" {
		if err := add(own); err != nil {
			return nil, err
		}
	}
	for _, raw := range allow {
		if err := add(raw); err != nil {
			logf("Zusatzquelle bleibt gesperrt (%v)", err)
		}
	}
	return []string{
		"--proxy-server=" + deadProxy,
		"--proxy-bypass-list=" + strings.Join(dedupe(bypass), ","),
		"--host-resolver-rules=" + strings.Join(dedupe(rules), ", "),
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-quic",
		"--dns-prefetch-disable",
		"--block-new-web-contents=true",
		"--disable-features=msSmartScreenProtection",
	}, nil
}

// proxyHost zerlegt einen Ursprung in Host und Port (Standardport des Schemas). Nur ein DNS-Name (dnsName: Buchstaben,
// Ziffern, "-", "_", Punkte nur zwischen Teilen) bzw. eine IP-Adresse – Trenner der Schalter ("," ";" Leerzeichen,
// Anführungszeichen, "*") und Suffix-Regeln (".firma.de") kommen nie hinein.
func proxyHost(raw string) (host, port string, err error) {
	u, perr := url.Parse(strings.TrimSpace(raw))
	if perr != nil || u.Host == "" || u.User != nil {
		return "", "", errors.New("Adresse nicht lesbar")
	}
	port = u.Port()
	switch strings.ToLower(u.Scheme) {
	case "https":
		if port == "" {
			port = "443"
		}
	case "http":
		if port == "" {
			port = "80"
		}
	default:
		return "", "", errors.New("Schema nicht erlaubt")
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return "", "", errors.New("Port nicht lesbar")
		}
	}
	host = strings.ToLower(u.Hostname())
	if host == "" {
		return "", "", errors.New("Host fehlt")
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), port, nil
	}
	if !dnsName(host) { // N2: nur echte DNS-Namen, kein führender Punkt (hieße „alle Unterdomänen“)
		return "", "", errors.New("unzulässiger Hostname")
	}
	return host, port, nil
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// joinArgs fügt die Schalter zu einer Befehlszeile zusammen; Schalter mit Leerzeichen in Anführungszeichen
// (Werte enthalten nach proxyHost nie selbst Anführungszeichen).
func joinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t") {
			a = `"` + a + `"`
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// origins liefert den eigenen Ursprung und die Ursprünge der Zusatzquellen (für die Netzschranke).
func (a *allowList) origins() (own string, extra []string) {
	if a == nil || a.base == nil {
		return "", nil
	}
	own = strings.ToLower(a.base.Scheme) + "://" + hostKey(a.base)
	for _, e := range a.extra {
		extra = append(extra, e.scheme+"://"+e.host)
	}
	return own, extra
}

// ownOnly: nur der eigene Server, ohne Zusatzquellen (M4: WebView2 ohne Filter für alle Quellen).
func (a *allowList) ownOnly() *allowList {
	if a == nil {
		return nil
	}
	return &allowList{base: a.base}
}

// Profilordner der WebView2-Umgebungen, alle direkt im Einstellungsordner (M10: Nachbarn, keine Unterordner des
// Folien-Profils – dessen Aufräumen beim Start von /s erreicht Ersatzseite und Dialog nicht). Die Folien behalten beim
// Start nur ihren Zwischenspeicher (cleanProfile); die Ersatzseite vor der ersten Anmeldung hat eine Schranke ohne
// Ziel und wird beim Start von /s ebenso bereinigt; der Dialog bereinigt seinen eigenen beim Öffnen. Entfernen löscht
// genau diese drei (uninstallWith).
const (
	slidesFolder = "WebView2"
	ersatzFolder = "WebView2-Ersatz"
	dialogFolder = "WebView2-Einstellungen"
)

var profileFolders = []string{slidesFolder, ersatzFolder, dialogFolder}

// profileKeep entscheidet je Eintrag des Profilordners (Pfad relativ, mit "/"), was beim Start bleibt: nur der
// Zwischenspeicher EBWebView/Default/Cache (Bilder und Dateien der Folien). Cookies, Local Storage, IndexedDB,
// Service Worker, Code-Zwischenspeicher, "Local State" und Unterordner früherer Stände (Ersatz, Einstellungen)
// werden gelöscht.
func profileKeep(rel string) (keep, descend bool) {
	l := strings.ToLower(strings.Trim(rel, "/"))
	switch {
	case l == "ebwebview/default/cache" || strings.HasPrefix(l, "ebwebview/default/cache/"):
		return true, false
	case l == "ebwebview" || l == "ebwebview/default":
		return false, true
	}
	return false, false
}

// cleanProfile löscht im Profilordner alles außer dem Zwischenspeicher – vor dem Anlegen der Umgebung, also auch
// nach einem harten Ende. Ein fehlender Ordner ist kein Fehler; der erste Fehler wird gemeldet, gelöscht wird weiter.
func cleanProfile(dir string) error {
	var first error
	var walk func(rel string)
	walk = func(rel string) {
		entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			if !os.IsNotExist(err) && first == nil {
				first = err
			}
			return
		}
		for _, e := range entries {
			r := e.Name()
			if rel != "" {
				r = rel + "/" + e.Name()
			}
			keep, descend := profileKeep(r)
			switch {
			case keep:
			case descend && e.IsDir():
				walk(r)
			default:
				if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(r))); err != nil && first == nil {
					first = err
				}
			}
		}
	}
	walk("")
	return first
}

// errSaveFailed: die Kopplung kann bzw. konnte nicht gespeichert werden.
var errSaveFailed = errors.New("Kopplung konnte nicht gespeichert werden")

// checkSavable prüft vor einer Kopplung, ob sie sich speichern ließe (Ordner anlegbar und beschreibbar, Schutz des
// Geheimnisses verfügbar) – sonst entstünde bei jedem Start eine neue Gerätezeile. Hinterlässt keine Datei.
func checkSavable(dir string, p protector) error {
	if dir == "" || p == nil {
		return errSaveFailed
	}
	if _, err := p.Protect([]byte("probe")); err != nil {
		return fmt.Errorf("%w: Schutz des Geheimnisses: %v", errSaveFailed, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: %v", errSaveFailed, err)
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return fmt.Errorf("%w: %v", errSaveFailed, err)
	}
	name := f.Name()
	_, werr := f.Write([]byte("x"))
	cerr := f.Close()
	rerr := os.Remove(name)
	if werr != nil || cerr != nil || rerr != nil {
		return fmt.Errorf("%w: Datei nicht schreibbar", errSaveFailed)
	}
	return nil
}

package inet

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Feature: wovon abhängt, ob ein Ziel gebraucht wird. Die Oberfläche entscheidet, was eingeschaltet ist.
type Feature string

const (
	Always     Feature = "" // braucht jeder Server
	Docker     Feature = "docker"
	Nextcloud  Feature = "nextcloud"
	ESPHome    Feature = "esphome"
	Microsoft  Feature = "microsoft"
	Claude     Feature = "claude"
	Telegram   Feature = "telegram"
	DeepL      Feature = "deepl"
	Cloudflare Feature = "cloudflare"
	Tunnel     Feature = "tunnel" // cloudflared
	Warp       Feature = "warp"   // Zugang für Cloudflare-Geräte
	ACME       Feature = "acme"
	Tailscale  Feature = "tailscale"
	Push       Feature = "push"
	MailSMTP   Feature = "smtp"
	MQTT       Feature = "mqtt"
	Vault      Feature = "vault"  // Kennwort-Tresor
	Laws       Feature = "laws"   // automatische Prüfung der Rechtsquellen
	Ollama     Feature = "ollama" // Copilot mit eigenem Modell
)

// Target: ein Ziel im Internet. Key ist die feste Kennung für den Update-Agenten – er nimmt nie einen Rechnernamen an.
type Target struct {
	Key     string
	Host    string // für das Blatt auch mit Platzhalter (*.example.org)
	Port    string // „443 TCP“ …
	Purpose string // deutscher Text, zugleich Schlüssel der Übersetzung
	Feature Feature
	Probe   string // geprüfte Adresse, "" = nur auf dem Blatt
	Must    bool   // Pflichtziel: Wird es nach dem Anwenden schlechter, geht alles zurück
	Direct  bool   // geht nie über einen HTTP-Proxy
}

const https = "443 TCP"

var targets = []Target{
	{Key: "github", Host: "github.com", Port: https, Purpose: "PDH-Updates", Probe: "https://github.com/", Must: true},
	{Key: "github-api", Host: "api.github.com", Port: https, Purpose: "PDH-Updates", Probe: "https://api.github.com/", Must: true},
	{Key: "github-files", Host: "*.githubusercontent.com", Port: https, Purpose: "PDH-Updates", Probe: "https://raw.githubusercontent.com/", Must: true},
	{Key: "go-proxy", Host: "proxy.golang.org", Port: https, Purpose: "PDH-Updates", Probe: "https://proxy.golang.org/", Must: true},
	{Key: "go-sum", Host: "sum.golang.org", Port: https, Purpose: "PDH-Updates", Probe: "https://sum.golang.org/", Must: true},
	{Key: "go-storage", Host: "storage.googleapis.com", Port: https, Purpose: "PDH-Updates", Probe: "https://storage.googleapis.com/", Must: true},

	{Key: "docker-registry", Host: "registry-1.docker.io", Port: https, Purpose: "Zusatzdienste (Docker)", Feature: Docker, Probe: "https://registry-1.docker.io/v2/", Must: true},
	{Key: "docker-auth", Host: "auth.docker.io", Port: https, Purpose: "Zusatzdienste (Docker)", Feature: Docker, Probe: "https://auth.docker.io/", Must: true},
	{Key: "docker-files", Host: "production.cloudflare.docker.com", Port: https, Purpose: "Zusatzdienste (Docker)", Feature: Docker, Probe: "https://production.cloudflare.docker.com/", Must: true},
	{Key: "docker-hub", Host: "hub.docker.com", Port: https, Purpose: "Zusatzdienste (Docker)", Feature: Docker, Probe: "https://hub.docker.com/"},
	{Key: "docker-n8n", Host: "docker.n8n.io", Port: https, Purpose: "Zusatzdienste (Docker)", Feature: Docker, Probe: "https://docker.n8n.io/v2/"},
	{Key: "ollama", Host: "ollama.com", Port: https, Purpose: "Copilot (Ollama)", Feature: Ollama, Probe: "https://ollama.com/"},

	// Kennwort-Tresor (core/vaultdist): Abbild von ghcr.io (Dateien über *.githubusercontent.com, oben), Herkunftsprüfung über Sigstore
	{Key: "vault-registry", Host: "ghcr.io", Port: https, Purpose: "Kennwort-Tresor", Feature: Vault, Probe: "https://ghcr.io/v2/"},
	{Key: "vault-origin", Host: "tuf-repo-cdn.sigstore.dev", Port: https, Purpose: "Kennwort-Tresor", Feature: Vault, Probe: "https://tuf-repo-cdn.sigstore.dev/"},
	// Zugang von außen: Adresse an der eigenen Namensauflösung vorbei, dann die Prüfung der Sperre (web/vault_cf_outside.go)
	{Key: "vault-dns", Host: "cloudflare-dns.com", Port: https, Purpose: "Kennwort-Tresor (Zugang von außen)", Feature: Vault, Probe: "https://cloudflare-dns.com/"},
	{Key: "vault-outside", Host: "eigene Adresse des Kennwort-Tresors", Port: https, Purpose: "Kennwort-Tresor (Zugang von außen)", Feature: Vault},
	{Key: "nc-download", Host: "download.nextcloud.com", Port: https, Purpose: "Nextcloud-Updates", Feature: Nextcloud, Probe: "https://download.nextcloud.com/"},
	{Key: "nc-apps", Host: "apps.nextcloud.com", Port: https, Purpose: "Nextcloud-Updates", Feature: Nextcloud, Probe: "https://apps.nextcloud.com/"},
	{Key: "pypi", Host: "pypi.org", Port: https, Purpose: "ESPHome (ESPPDH)", Feature: ESPHome, Probe: "https://pypi.org/simple/pip/"},
	{Key: "pypi-files", Host: "files.pythonhosted.org", Port: https, Purpose: "ESPHome (ESPPDH)", Feature: ESPHome, Probe: "https://files.pythonhosted.org/"},
	{Key: "platformio", Host: "*.platformio.org", Port: https, Purpose: "ESPHome (ESPPDH)", Feature: ESPHome, Probe: "https://api.registry.platformio.org/"},

	{Key: "ms-login", Host: "login.microsoftonline.com", Port: https, Purpose: "Microsoft 365", Feature: Microsoft, Probe: "https://login.microsoftonline.com/"},
	{Key: "ms-graph", Host: "graph.microsoft.com", Port: https, Purpose: "Microsoft 365", Feature: Microsoft, Probe: "https://graph.microsoft.com/"},
	{Key: "claude", Host: "api.anthropic.com", Port: https, Purpose: "Copilot (Claude)", Feature: Claude, Probe: "https://api.anthropic.com/"},
	{Key: "telegram", Host: "api.telegram.org", Port: https, Purpose: "Telegram", Feature: Telegram, Probe: "https://api.telegram.org/"},
	{Key: "deepl", Host: "api.deepl.com", Port: https, Purpose: "Übersetzung (DeepL)", Feature: DeepL, Probe: "https://api.deepl.com/"},
	{Key: "deepl-free", Host: "api-free.deepl.com", Port: https, Purpose: "Übersetzung (DeepL)", Feature: DeepL, Probe: "https://api-free.deepl.com/"},
	{Key: "cloudflare", Host: "api.cloudflare.com", Port: https, Purpose: "Cloudflare (Verwaltung)", Feature: Cloudflare, Probe: "https://api.cloudflare.com/"},
	{Key: "warp-access", Host: "*.cloudflareaccess.com", Port: https, Purpose: "Cloudflare-Geräte (Prüfung der Anmeldung)", Feature: Warp},
	{Key: "warp-dns", Host: "cloudflare-dns.com", Port: https, Purpose: "Cloudflare-Geräte (Probe von außen)", Feature: Warp, Probe: "https://cloudflare-dns.com/"},
	{Key: "acme", Host: "acme-v02.api.letsencrypt.org", Port: https, Purpose: "Zertifikate (Let's Encrypt)", Feature: ACME, Probe: "https://acme-v02.api.letsencrypt.org/directory"},
	{Key: "tailscale-api", Host: "api.tailscale.com", Port: https, Purpose: "Tailscale (Verwaltung)", Feature: Tailscale, Probe: "https://api.tailscale.com/"},

	{Key: "laws", Host: "www.gesetze-im-internet.de", Port: https, Purpose: "Prüfung der Rechtsquellen", Feature: Laws, Probe: "https://www.gesetze-im-internet.de/"},
	{Key: "parts-search", Host: "duckduckgo.com", Port: https, Purpose: "Bilder und Datenblätter zu Teilen", Probe: "https://duckduckgo.com/"},
	{Key: "parts-docs", Host: "html.duckduckgo.com", Port: https, Purpose: "Bilder und Datenblätter zu Teilen", Probe: "https://html.duckduckgo.com/"},
	{Key: "parts-images", Host: "api.openverse.org", Port: https, Purpose: "Bilder und Datenblätter zu Teilen", Probe: "https://api.openverse.org/"},

	{Key: "push-google", Host: "fcm.googleapis.com", Port: https, Purpose: "Push an Handys", Feature: Push, Probe: "https://fcm.googleapis.com/"},
	{Key: "push-apple", Host: "web.push.apple.com", Port: https, Purpose: "Push an Handys", Feature: Push, Probe: "https://web.push.apple.com/"},
	{Key: "push-mozilla", Host: "updates.push.services.mozilla.com", Port: https, Purpose: "Push an Handys", Feature: Push, Probe: "https://updates.push.services.mozilla.com/"},
	{Key: "push-windows", Host: "*.notify.windows.com", Port: https, Purpose: "Push an Handys", Feature: Push},

	{Key: "tunnel-1", Host: "region1.v2.argotunnel.com", Port: "7844 TCP + UDP", Purpose: "Cloudflare-Tunnel", Feature: Tunnel, Direct: true},
	{Key: "tunnel-2", Host: "region2.v2.argotunnel.com", Port: "7844 TCP + UDP", Purpose: "Cloudflare-Tunnel", Feature: Tunnel, Direct: true},
	{Key: "warp-app-api", Host: "api.devices.cloudflare.com", Port: https, Purpose: "Cloudflare-App auf Handys und PCs im Haus", Feature: Warp, Direct: true},
	{Key: "warp-app-4", Host: "162.159.197.0/24", Port: "443 UDP + TCP", Purpose: "Cloudflare-App auf Handys und PCs im Haus", Feature: Warp, Direct: true},
	{Key: "warp-app-6", Host: "2606:4700:102::/48", Port: "443 UDP + TCP", Purpose: "Cloudflare-App auf Handys und PCs im Haus", Feature: Warp, Direct: true},
	{Key: "tailscale", Host: "*.tailscale.com", Port: "443 TCP, 3478 UDP", Purpose: "Tailscale", Feature: Tailscale, Direct: true},
	{Key: "tailscale-peer", Host: "beliebig", Port: "41641 UDP", Purpose: "Tailscale (Direktverbindung, freiwillig)", Feature: Tailscale, Direct: true},
	{Key: "smtp", Host: "eigener Mailserver", Port: "587 oder 465 TCP", Purpose: "E-Mail-Versand (SMTP)", Feature: MailSMTP, Direct: true},
	{Key: "mqtt", Host: "eigener Broker", Port: "8883 TCP", Purpose: "MQTT zu einem Broker außer Haus", Feature: MQTT, Direct: true},
	{Key: "ntp", Host: "Zeitserver im Internet oder im Haus", Port: "123 UDP", Purpose: "Uhrzeit", Direct: true},
	{Key: "dns", Host: "DNS-Server, der Internetnamen auflöst", Port: "53 UDP + TCP", Purpose: "Namensauflösung", Direct: true},
}

// Targets: alle festen Ziele.
func Targets() []Target { return slices.Clone(targets) }

const aptPrefix = "apt:"

var aptSuiteRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)

var aptURLRe = regexp.MustCompile(`(https?)://([A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?)(?::([0-9]{1,5}))?(?:[/\s]|$)`)

// AptTargets: die Paketserver aus den Quellenlisten des Betriebssystems (*.list und *.sources). Nur der Update-Agent
// liest sie, von der Platte des Servers; ein Rechnername kommt nie aus einer Anfrage.
func AptTargets(lists ...string) []Target {
	var out []Target
	seen := map[string]bool{}
	for _, l := range lists {
		lines := strings.Split(l, "\n")
		for i, line := range lines {
			if line, _, _ = strings.Cut(line, "#"); strings.TrimSpace(line) == "" || aptOff(lines, i) {
				continue
			}
			for _, m := range aptURLRe.FindAllStringSubmatch(line, -1) {
				scheme, host, port := m[1], strings.ToLower(m[2]), m[3]
				if port == "" {
					port = map[string]string{"http": "80", "https": "443"}[scheme]
				}
				if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
					continue
				}
				key := aptPrefix + scheme + ":" + host + ":" + port
				if seen[key] || len(out) >= 20 {
					continue
				}
				seen[key] = true
				out = append(out, Target{Key: key, Host: host, Port: port + " TCP", Purpose: "Betriebssystem-Updates",
					Probe: scheme + "://" + host + ":" + port + aptProbePath(lines, i, m[0]), Must: true})
			}
		}
	}
	return out
}

// aptProbePath: die Datei, die apt zuerst holt. Auf „/“ antworten manche Paketserver mit 403, obwohl sie Pakete liefern.
func aptProbePath(lines []string, i int, url string) string {
	line, _, _ := strings.Cut(lines[i], "#")
	at := strings.Index(line, strings.TrimSpace(url))
	if at < 0 {
		return "/"
	}
	f := strings.Fields(line[at:])
	_, rest, _ := strings.Cut(f[0], "://")
	_, path, _ := strings.Cut(rest, "/")
	suite := ""
	if t := strings.Fields(line); t[0] == "deb" || t[0] == "deb-src" {
		if len(f) > 1 {
			suite = f[1]
		}
	} else { // *.sources: „Suites:“ steht im selben Absatz
		suite = aptField(lines, i, "suites:")
	}
	if path = strings.Trim(path, "/"); path != "" {
		path += "/"
	}
	if suite == "./" || suite == "/" { // Quelle ohne Ausgabe: direkt im Ordner
		if path == "" || aptSuiteRe.MatchString(path) && !strings.Contains(path, "..") {
			return "/" + path + "InRelease"
		}
		return "/"
	}
	if !aptSuiteRe.MatchString(suite) || (path != "" && !aptSuiteRe.MatchString(path)) || strings.Contains(path+suite, "..") {
		return "/"
	}
	if strings.HasSuffix(suite, "/") { // Quelle ohne „dists“
		return "/" + path + suite + "InRelease"
	}
	return "/" + path + "dists/" + suite + "/InRelease"
}

// aptField: erster Wert eines Feldes im Absatz (*.sources) um Zeile i.
func aptField(lines []string, i int, name string) string {
	for i > 0 && strings.TrimSpace(lines[i-1]) != "" {
		i--
	}
	for ; i < len(lines) && strings.TrimSpace(lines[i]) != ""; i++ {
		if f := strings.Fields(lines[i]); len(f) > 1 && strings.EqualFold(f[0], name) {
			return f[1]
		}
	}
	return ""
}

var aptOffRe = regexp.MustCompile(`(?i)^enabled:\s*(no|false|0|off|without|disable)\s*$`)

// aptOff: Zeile i gehört zu einem Absatz (*.sources) mit „Enabled: no“.
func aptOff(lines []string, i int) bool {
	blank := func(j int) bool { return j < 0 || j >= len(lines) || strings.TrimSpace(lines[j]) == "" }
	for i > 0 && !blank(i-1) {
		i--
	}
	for ; !blank(i); i++ {
		if aptOffRe.MatchString(strings.TrimSpace(lines[i])) {
			return true
		}
	}
	return false
}

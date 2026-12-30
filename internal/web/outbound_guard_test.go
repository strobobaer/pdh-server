package web

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestParseHostIPForms(t *testing.T) {
	for host, want := range map[string]string{
		"127.0.0.1": "127.0.0.1", "0x7f.1": "127.0.0.1", "0x7f000001": "127.0.0.1", "2130706433": "127.0.0.1",
		"0177.0.0.1": "127.0.0.1", "127.1": "127.0.0.1", "017700000001": "127.0.0.1", "169.254.169.254": "169.254.169.254",
		"[::1]": "::1", "::ffff:127.0.0.1": "127.0.0.1", "0": "0.0.0.0", "8.8.8.8": "8.8.8.8",
	} {
		ip, numeric := parseHostIP(host)
		if !numeric || ip == nil || !ip.Equal(net.ParseIP(want)) {
			t.Errorf("%s: %v numeric=%v, erwartet %s", host, ip, numeric, want)
		}
	}
	for _, host := range []string{"example.com", "fcm.googleapis.com", "3com.example", "face.de", "a.b.c.d.e"} {
		if _, numeric := parseHostIP(host); numeric {
			t.Errorf("%s ist ein Name", host)
		}
	}
	// Zahlenform, die sich nicht lesen lässt: als Zahl erkannt, ohne Adresse -> gesperrt
	for _, host := range []string{"0xzz", "999.1.1.1", "4294967296", "1.2.3.256", "0x", "08.1.1.1", "fe80::1%eth0"} {
		if ip, numeric := parseHostIP(host); ip != nil || !numeric {
			if host == "0xzz" || host == "fe80::1%eth0" { // "0xzz": keine Zahl -> Name; wird vom Auflösen abgelehnt
				continue
			}
			t.Errorf("%s: ip=%v numeric=%v", host, ip, numeric)
		}
	}
}

func TestOutboundIPPolicy(t *testing.T) {
	type c struct {
		ip              string
		public, private bool // erlaubt ohne / mit privaten Netzen
	}
	for _, tc := range []c{
		{"127.0.0.1", false, false}, {"::1", false, false}, {"::ffff:127.0.0.1", false, false},
		{"169.254.169.254", false, false}, {"fe80::1", false, false}, {"fd00:ec2::254", false, false},
		{"0.0.0.0", false, false}, {"0.1.2.3", false, false}, {"::", false, false}, {"255.255.255.255", false, false},
		{"224.0.0.1", false, false}, {"ff02::1", false, false}, {"240.0.0.1", false, false},
		{"64:ff9b::7f00:1", false, false}, {"64:ff9b::a9fe:a9fe", false, false}, {"2002:7f00:1::", false, false},
		{"::127.0.0.1", false, false}, {"2001::1", false, false},
		{"10.1.2.3", false, true}, {"172.16.5.5", false, true}, {"192.168.0.10", false, true}, {"100.64.1.1", false, true},
		{"fd12::1", false, true}, {"::ffff:10.0.0.1", false, true}, {"64:ff9b::a00:1", false, true},
		{"8.8.8.8", true, true}, {"2606:4700::1111", true, true}, {"::ffff:8.8.8.8", true, true},
	} {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("%s nicht lesbar", tc.ip)
		}
		if got := outboundIPAllowed(ip, outboundPolicy{}); got != tc.public {
			t.Errorf("%s öffentlich: %v, erwartet %v", tc.ip, got, tc.public)
		}
		if got := outboundIPAllowed(ip, outboundPolicy{AllowPrivate: true}); got != tc.private {
			t.Errorf("%s mit Firmennetz: %v, erwartet %v", tc.ip, got, tc.private)
		}
	}
	if outboundIPAllowed(nil, outboundPolicy{AllowPrivate: true}) {
		t.Error("nil erlaubt")
	}
}

func TestCheckOutboundURL(t *testing.T) {
	priv := outboundPolicy{AllowPrivate: true}
	bad := []string{
		"http://127.0.0.1/x", "http://localhost/x", "http://LOCALHOST./x", "http://a.localhost/x", "http://[::1]/x",
		"http://[::ffff:127.0.0.1]/x", "http://0x7f.1/x", "http://2130706433/x", "http://0177.0.0.1/x", "http://127.1/",
		"http://169.254.169.254/latest/meta-data", "http://[fd00:ec2::254]/", "http://0.0.0.0/", "http://[::]/",
		"http://255.255.255.255/", "http://[fe80::1%25eth0]/", "file:///etc/passwd", "gopher://x/", "ftp://example.com/", "//example.com/x", "http:///x",
	}
	for _, u := range bad {
		if _, err := checkOutboundURL(u, priv); err == nil {
			t.Errorf("%s: auch mit Firmennetz erlaubt", u)
		}
	}
	for _, u := range []string{"http://192.168.1.10/api", "https://10.1.2.3:8443/x"} {
		if _, err := checkOutboundURL(u, priv); err != nil {
			t.Errorf("%s: mit Firmennetz abgelehnt: %v", u, err)
		}
		if _, err := checkOutboundURL(u, outboundPublic); err == nil {
			t.Errorf("%s: öffentlich erlaubt", u)
		}
	}
	for _, u := range []string{"https://example.com/x", "http://fcm.googleapis.com/y", "https://8.8.8.8/"} {
		if _, err := checkOutboundURL(u, outboundPublic); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
}

func TestPushEndpointOKStrict(t *testing.T) {
	for ep, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc": true, "https://updates.push.services.mozilla.com/wpush/v2/x": true,
		"https://web.push.apple.com/QGx": true, "https://wns2-par02p.notify.windows.com/w/?token=x": true,
		"http://fcm.googleapis.com/x": false, "https://127.0.0.1/x": false, "https://0x7f.1/x": false, "https://2130706433/x": false,
		"https://[::1]/x": false, "https://[::ffff:127.0.0.1]/x": false, "https://8.8.8.8/x": false, "https://localhost/x": false,
		"https://a.localhost/x": false, "https://intern/x": false, "https://host.internal/x": false, "https://x.lan/x": false,
		"https://169.254.169.254/x": false, "https://user:pw@fcm.googleapis.com/x": false, "https://192.168.1.2/x": false,
	} {
		if pushEndpointOK(ep) != want {
			t.Errorf("%s: erwartet %v", ep, want)
		}
	}
}

// Der Client verbindet nie an Loopback – auch nicht über localhost, Zahlenschreibweisen oder Weiterleitungen.
func TestOutboundClientBlocksLoopback(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	cl := newOutboundClient(outboundPolicy{AllowPrivate: true}, 5*time.Second, 3, false)
	for _, host := range []string{"127.0.0.1", "localhost", "0x7f.1", "2130706433", "[::ffff:127.0.0.1]", "0177.0.0.1"} {
		resp, err := cl.Get("http://" + net.JoinHostPort(strings.Trim(host, "[]"), port) + "/")
		if err == nil {
			resp.Body.Close()
			t.Errorf("%s: verbunden", host)
		}
	}
	if hits != 0 {
		t.Fatalf("der Testserver wurde %d-mal erreicht", hits)
	}

	// Weiterleitung eines "öffentlichen" Ziels auf Loopback
	redir := newOutboundClient(outboundPolicy{AllowPrivate: true, allowLoopback: true}, 5*time.Second, 3, false)
	start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer start.Close()
	if resp, err := redir.Get(start.URL); err == nil {
		resp.Body.Close()
		t.Error("Weiterleitung auf die Metadaten-Adresse wurde verfolgt")
	}
	// ohne Weiterleitungen (Web-Push): die 3xx-Antwort kommt zurück, wird nicht verfolgt
	noRedir := newOutboundClient(outboundPolicy{allowLoopback: true}, 5*time.Second, 0, false)
	resp, err := noRedir.Get(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Errorf("Status %d, erwartet 302", resp.StatusCode)
	}
	// nur derselbe Rechner
	same := newOutboundClient(outboundPolicy{AllowPrivate: true, allowLoopback: true}, 5*time.Second, 3, true)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer other.Close()
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+strings.Split(other.Listener.Addr().String(), ":")[1]+"/", http.StatusFound)
	}))
	defer hop.Close()
	if resp, err := same.Get(hop.URL); err == nil {
		resp.Body.Close()
		t.Error("Weiterleitung auf einen anderen Rechnernamen wurde verfolgt")
	}
}

// Ein Name, der auf 127.0.0.1 zeigt (DNS-Rebinding/„nip.io“-Muster), wird nach dem Auflösen abgelehnt.
func TestOutboundDialRejectsResolvedLoopback(t *testing.T) {
	dial := outboundDial(outboundPolicy{AllowPrivate: true})
	// "localhost" zeigt auf 127.0.0.1/::1: schon der Name wird abgelehnt; für einen beliebigen Namen
	// prüft die Auflösung dieselbe Regel – hier über eine Literal-Adresse in Namensform nachgestellt.
	for _, addr := range []string{"localhost:80", "127.0.0.1:80", "[::1]:80", "0x7f.1:80", "169.254.169.254:80"} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		c, err := dial(ctx, "tcp", addr)
		cancel()
		if err == nil {
			c.Close()
			t.Errorf("%s: verbunden", addr)
		}
	}
	// Control als zweite Sperre
	if err := outboundControl(outboundPublic)("tcp", "127.0.0.1:80", nil); err == nil {
		t.Error("Control ließ Loopback zu")
	}
	if err := outboundControl(outboundPublic)("tcp", "[::ffff:10.0.0.1]:80", nil); err == nil {
		t.Error("Control ließ privates Netz zu")
	}
	if err := outboundControl(outboundPublic)("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("Control sperrte öffentliche Adresse: %v", err)
	}
}

func TestImportRequestRefusesInternalTargets(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8090/health", "http://169.254.169.254/latest/", "http://localhost/", "http://[::1]/", "file:///etc/passwd"} {
		if _, err := buildImportRequest("web", map[string]string{"url": u}); err == nil {
			t.Errorf("%s: erlaubt", u)
		}
		if _, err := buildImportRequest("rest_api", map[string]string{"base_url": u}); err == nil {
			t.Errorf("%s (REST): erlaubt", u)
		}
	}
	if _, err := buildImportRequest("rest_api", map[string]string{"base_url": "http://192.168.1.20/api"}); err != nil {
		t.Errorf("Firmennetz abgelehnt: %v", err)
	}
	t.Setenv("PDH_IMPORT_ALLOW_PRIVATE", "0")
	if _, err := buildImportRequest("rest_api", map[string]string{"base_url": "http://192.168.1.20/api"}); err == nil {
		t.Error("Firmennetz trotz PDH_IMPORT_ALLOW_PRIVATE=0 erlaubt")
	}
}

// Waechter: Jede Stelle im Programm, die selbst einen HTTP-Client baut oder eine Anfrage erzeugt,
// steht entweder hier mit Begruendung (Ziel fest oder nur vom Administrator eingerichtet) oder
// nutzt den gemeinsamen Schutz (outbound_guard.go). Neue Stellen mit nutzerbestimmtem Ziel:
// newOutboundClient nehmen; Stellen mit festem Ziel hier eintragen.
var outboundCallSites = map[string]string{
	"internal/web/mailin_graph.go":                   "festes Ziel Microsoft Graph (microsoftGraphBase), nie eine nutzerbestimmte Adresse",
	"internal/core/addins/addins.go":                 "Zusatzmodule: Adresse legt der Administrator fest; der Server setzt den geschützten Client (NewFirmennetzClient, siehe TestServerWiresGuardedClients)",
	"internal/core/messenger/telegram.go":            "festes Ziel api.telegram.org; der Server setzt den geschützten Client (msgrHTTP), nur Tests nutzen eine Attrappe",
	"internal/web/vault_cf_outside.go": "feste Ziele: cloudflare-dns.com und der eigene Name des Kennwort-Tresors, nur an eine öffentliche Adresse, ohne Umleitung",
	"internal/integrations/cloudflare/cloudflare.go": "festes Ziel api.cloudflare.com",
	"internal/integrations/nextcloud/deck.go":        "Nextcloud-Adresse vom Administrator",
	"internal/integrations/nextcloud/provision.go":   "Nextcloud-Adresse vom Administrator",
	"internal/integrations/nextcloud/serverinfo.go":  "Nextcloud-Adresse vom Administrator",
	"internal/integrations/nextcloud/users.go":       "Nextcloud-Adresse vom Administrator",
	"internal/integrations/nextcloud/webdav.go":      "Nextcloud-Adresse vom Administrator",
	"internal/inet/probe.go":                         "Verbindungsprüfung: nur feste Ziele aus inet.Targets und die Paketserver des Betriebssystems, nie eine Adresse aus einer Anfrage; nur HEAD, ohne Weiterleitungen",
	"internal/inet/relay.go":                         "Vermittler für den Internetzugang: lauscht nur am eigenen Rechner, spricht nur mit dem eingetragenen Proxy (CONNECT und http), nie mit Zielen im Haus, nur Port 80 und 443",
	"internal/core/vaultdist/dist.go":                "feste Hosts (GitHub, ghcr.io); der Update-Agent übergibt den geschützten Client (svcGuardedClient)",
	"internal/integrations/omada/omada.go":           "Controller-Adresse vom Administrator",
	"internal/integrations/unifi/unifi.go":           "Controller-Adresse vom Administrator",
	"internal/modules/faults/copilot.go":             "KI-Dienst: Ollama-Adresse aus der Konfiguration über den geschützten Client (TestServerWiresGuardedClients), Claude fest api.anthropic.com",
	"internal/core/cfaccess/cfaccess.go":            "feste Domain <team>.cloudflareaccess.com (Schlüssel zum Nachweis), Teamname aus dem eigenen Cloudflare-Konto",
	"internal/web/warp_outside.go":                   "eigene öffentliche Adresse des Zugangs, Verbindung nur zu öffentlichen Adressen; Namensauflösung fest über cloudflare-dns.com",
	"internal/web/cloudflare_tunnel.go":              "eigener Rechner (127.0.0.1) und eigene öffentliche Adresse",
	"internal/web/core_settings.go":                  "feste Ziele (GitHub) und Update-Agent auf 127.0.0.1",
	"internal/web/dashboard_areas.go":                "nur ein Platzhalter-Request ohne Netz",
	"internal/web/datanet_tsapi.go":                  "Tailscale-Schnittstelle (fester Host api.tailscale.com)",
	"internal/web/directory_alive.go":                "Geräte von domainctl: nutzt newOutboundClient (gemeinsamer Schutz), dazu Fingerabdruck des Zertifikats",
	"internal/web/drives.go":                         "Update-Agent auf 127.0.0.1",
	"internal/web/env_takeover.go":                   "feste Dienste (Microsoft, DeepL) und Nextcloud vom Administrator",
	"internal/web/esppdh_update.go":                  "fester Host (PyPI)",
	"internal/web/gauges_job.go":                     "nur ein Platzhalter-Request ohne Netz",
	"internal/web/grafana.go":                        "Grafana-Adresse vom Administrator",
	"internal/web/ha.go":                             "Verbund-Dienst pdh-ha (Unix-Socket)",
	"internal/web/kiosk_client.go":                   "Terminal-Gegenstelle, Adresse vom Administrator",
	"internal/web/kvp.go":                            "nur ein Platzhalter-Request ohne Netz",
	"internal/web/legal_updates.go":                  "fester Host gesetze-im-internet.de",
	"internal/web/leitstand_grafana.go":              "Grafana-Adresse vom Administrator",
	"internal/web/grafana_share.go":                  "nur der interne Grafana-Weg (PDH_GRAFANA_INTERNAL_URL): Datenquellen anlegen, Inhalte nachsehen, sperren; nie eine Adresse vom Benutzer",
	"internal/web/grafana_widget.go":                 "nur der interne Grafana-Weg (PDH_GRAFANA_INTERNAL_URL), nie eine Adresse aus der Widget-Einstellung",
	"internal/web/live_translate.go":                 "fester Host (DeepL)",
	"internal/web/m365_sharepoint.go":                "fester Host (Microsoft Graph)",
	"internal/web/mail_graph.go":                     "fester Host (Microsoft Graph)",
	"internal/web/microsoft_account.go":              "feste Hosts (Microsoft)",
	"internal/web/microsoft_calendar.go":             "feste Hosts (Microsoft)",
	"internal/web/microsoft_directory_sync.go":       "feste Hosts (Microsoft)",
	"internal/web/nextcloud_theming.go":              "Nextcloud-Adresse vom Administrator",
	"internal/web/nextcloud_updates.go":              "Update-Agent auf 127.0.0.1",
	"internal/web/server_log_sources.go":             "Update-Agent auf 127.0.0.1",
	"internal/web/part_documents.go":                 "nutzt externalHTTPClient (gemeinsamer Schutz)",
	"internal/web/part_images.go":                    "nutzt newOutboundClient (gemeinsamer Schutz)",
	"internal/web/printer_network.go":                "Drucker im Firmennetz, Adresse vom Administrator; NewFirmennetzClient (Loopback, link-local, Metadaten gesperrt)",
	"internal/web/protocol_jobs.go":                  "nur ein Platzhalter-Request ohne Netz",
	"internal/web/ssh_cloudflare_web.go":             "Adresse vom Administrator, keine Weiterleitung, nur der Status wird gelesen",
	"internal/web/sso_admin.go":                      "ssoClient (eigener Schutz, nutzt ipAlwaysBlocked)",
	"internal/web/sso_login.go":                      "ssoClient (eigener Schutz, nutzt ipAlwaysBlocked)",
	"internal/web/sso_only.go":                       "ssoClient (eigener Schutz, nutzt ipAlwaysBlocked)",
	"internal/web/sso_provider.go":                   "ssoClient (eigener Schutz, nutzt ipAlwaysBlocked)",
	"internal/web/stock_rights.go":                   "nur ein Platzhalter-Request ohne Netz",
	"internal/web/tooling_job.go":                    "nur ein Platzhalter-Request ohne Netz (Sicht der Zuständigen)",
	"internal/web/tooling_orders_delete.go":          "nur ein Platzhalter-Request ohne Netz (Rechte der löschenden Person)",
	"internal/web/version.go":                        "fester Host (GitHub)",
	"internal/web/web_preview.go":                    "Import: importClient()",
	"internal/web/webpush.go":                        "Web-Push: pushHTTP (newOutboundClient)",
	"internal/web/outbound_guard.go":                 "der gemeinsame Schutz selbst",
}

var outboundCallRe = regexp.MustCompile(`http\.(Client\{|Get\(|Post\(|PostForm\(|Head\(|NewRequest|DefaultClient|DefaultTransport|Transport\{)`)

func TestOutboundCallsGuarded(t *testing.T) {
	root := filepath.Join("..", "..", "internal")
	seen := map[string]bool{}
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		rel, _ := filepath.Rel(filepath.Join("..", ".."), p)
		rel = filepath.ToSlash(rel)
		if outboundCallRe.Match(b) {
			seen[rel] = true
			if _, ok := outboundCallSites[rel]; !ok {
				t.Errorf("%s ruft HTTP auf, steht aber nicht in outboundCallSites: Ziel nutzerbestimmt -> newOutboundClient nehmen, "+
					"sonst mit Begründung eintragen", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for rel := range outboundCallSites {
		if !seen[rel] {
			t.Errorf("%s steht in outboundCallSites, ruft aber kein HTTP mehr auf – Eintrag entfernen", rel)
		}
	}
}

// Der Server muss Webhooks und Ollama über den geschützten Client schicken, und der Client
// muss Loopback und Metadaten-Adressen wirklich abweisen, das Firmennetz aber zulassen.
func TestServerWiresGuardedClients(t *testing.T) {
	b, err := os.ReadFile("../../cmd/server/main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"addinsBus.SetHTTPClient(web.NewFirmennetzClient(", "copilot.SetOllamaClient(web.NewFirmennetzClient("} {
		if !strings.Contains(string(b), needle) {
			t.Errorf("cmd/server/main.go ruft %s nicht auf", needle)
		}
	}
	c := NewFirmennetzClient(2*time.Second, false)
	for _, u := range []string{"http://127.0.0.1:9/", "http://169.254.169.254/latest/meta-data/", "http://[::1]:9/", "http://localhost:9/"} {
		if _, err := c.Get(u); err == nil || !strings.Contains(err.Error(), "nicht erlaubt") {
			t.Errorf("%s müsste abgewiesen werden, Fehler: %v", u, err)
		}
	}
	// Ollama auf dem eigenen Rechner: Loopback ja, Metadaten weiter nein.
	o := NewFirmennetzClient(2*time.Second, true)
	if _, err := o.Get("http://169.254.169.254/"); err == nil || !strings.Contains(err.Error(), "nicht erlaubt") {
		t.Errorf("Metadaten-Adresse müsste auch für Ollama abgewiesen werden: %v", err)
	}
	if _, err := o.Get("http://127.0.0.1:9/"); err != nil && strings.Contains(err.Error(), "nicht erlaubt") {
		t.Errorf("Loopback müsste für Ollama erlaubt sein: %v", err)
	}
}

// Die Stellen mit nutzerbestimmtem Ziel müssen den gemeinsamen Schutz wirklich benutzen.
func TestUserTargetCallsUseGuard(t *testing.T) {
	for file, needle := range map[string]string{
		"webpush.go":            "newOutboundClient(",
		"web_preview.go":        "importClient()",
		"connection_queries.go": "importClient()",
		"part_images.go":        "newOutboundClient(",
		"printer_network.go":    "firmennetzClient(printerPolicy(), ",
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), needle) {
			t.Errorf("%s nutzt %s nicht", file, needle)
		}
		if file == "web_preview.go" || file == "connection_queries.go" {
			if strings.Contains(string(b), "&http.Client{") {
				t.Errorf("%s baut wieder einen eigenen http.Client", file)
			}
		}
	}
}

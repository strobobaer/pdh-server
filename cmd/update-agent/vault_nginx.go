package main

// Kennwort-Tresor: Zugang über nginx (Heimnetz und Tailnet) und die Prüfung, dass /admin und /api/public dort gesperrt
// sind. Beides spricht das PDH nur direkt über 127.0.0.1 an. Anfragen über Cloudflare nimmt nur der eigene Eingang des Tunnels
// an (vault_tunnel.go); auf 443 weist die Seite sie ab.

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const vaultSiteHeader = "# Vom PDH-Update-Agent geschrieben (Kennwort-Tresor). Änderungen gehen beim nächsten Einschalten verloren.\n"

func vaultSiteName(name string) string { return "tresor-" + name + ".conf" }

// vaultSiteConf: Port 443 mit TLS, Port 80 leitet um. Gesperrt wird auf dem Pfad, den nginx schon entziffert und
// bereinigt hat ($uri): //admin, /%61dmin und /x/../admin sind dort alle /admin. tunnel = Anschluss für den Cloudflare-Tunnel
// (0 = kein Eingang).
func vaultSiteConf(name string, port, tunnel int, v6 bool) string {
	listen := func(p string) string {
		s := "    listen " + p + ";\n"
		if v6 {
			s += "    listen [::]:" + p + ";\n"
		}
		return s
	}
	const locks = `    merge_slashes on;

    # Verwaltung und Import nur direkt auf dem Server. Diese Sperre prüft der Agent täglich.
    location ~* ^/+admin { return 404; }
    location ~* ^/+api/+public { return 404; }
`
	up := "http://127.0.0.1:" + strconv.Itoa(port)
	proxy := func(ind string, live bool) string {
		upgrade, conn := `""`, `""` // nur der Live-Abgleich braucht einen Wechsel des Protokolls
		if live {
			upgrade, conn = "$http_upgrade", "$pdh_tresor_verbindung"
		}
		var b strings.Builder
		for _, l := range []string{
			"proxy_pass " + up + ";",
			"proxy_http_version 1.1;",
			"proxy_set_header Host $host;",
			"proxy_set_header X-Real-IP $remote_addr;", // überschreibt, was der Aufrufer mitschickt
			"proxy_set_header X-Forwarded-For $remote_addr;",
			"proxy_set_header X-Forwarded-Proto https;",
			"proxy_set_header Upgrade " + upgrade + ";",
			"proxy_set_header Connection " + conn + ";",
			"proxy_read_timeout 3600s;",
		} {
			b.WriteString(ind + l + "\n")
		}
		return b.String()
	}
	pages := `
    # Live-Abgleich: Das Zugriffszeichen steht in der Adresse und darf auch nicht ins Fehlerprotokoll
    location /notifications/ {
        error_log /dev/null crit;
` + proxy("        ", true) + `    }
    location / {
` + proxy("        ", false) + `    }
}
`
	return vaultSiteHeader +
		`# Protokoll ohne Angaben hinter dem Fragezeichen: Dort kann ein Zugriffszeichen stehen.
log_format pdh_tresor '$remote_addr - - [$time_local] "$request_method $uri $server_protocol" $status $body_bytes_sent "-" "$http_user_agent"';
map $http_upgrade $pdh_tresor_verbindung { default upgrade; "" ""; }

server {
` + listen("80") + "    server_name " + name + `;
    access_log /var/log/nginx/access.log pdh_tresor;
` + locks + `    location / { return 301 https://$host$request_uri; }
}

server {
` + listen("443 ssl") + "    server_name " + name + `;

    ssl_certificate ` + certChainPath(name) + `;
    ssl_certificate_key ` + certKeyPath(name) + `;
    ssl_protocols TLSv1.2 TLSv1.3;

    access_log /var/log/nginx/access.log pdh_tresor;
    client_max_body_size 64m;
` + locks + `
    # Anfragen über Cloudflare nimmt nur der Eingang des Tunnels an
    if ($http_cf_connecting_ip) { return 404; }
` + pages + vaultTunnelConf(name, tunnel, locks, pages)
}

// vaultCertOK: gültiges Zertifikat für den Namen, abgelegt von „Zertifikate“.
func (a *updateAgent) vaultCertOK(name string) error {
	hint := " Bitte unter „Zertifikate“ ein Zertifikat für " + name + " holen."
	b, err := os.ReadFile(a.certPath(certChainPath(name)))
	if err != nil {
		return errors.New("Für " + name + " liegt noch kein Zertifikat auf diesem Server." + hint)
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return errors.New("Das Zertifikat für " + name + " ist nicht lesbar." + hint)
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return errors.New("Das Zertifikat für " + name + " ist nicht lesbar." + hint)
	}
	if err := c.VerifyHostname(name); err != nil {
		return errors.New("Das Zertifikat gilt nicht für " + name + "." + hint)
	}
	if now := time.Now(); now.Before(c.NotBefore) || now.After(c.NotAfter) {
		return errors.New("Das Zertifikat für " + name + " ist abgelaufen." + hint)
	}
	if _, err := os.Stat(a.certPath(certKeyPath(name))); err != nil {
		return errors.New("Zum Zertifikat für " + name + " fehlt der Schlüssel." + hint)
	}
	return nil
}

// vaultOpen legt die Seite an und prüft die Sperre. Besteht sie die Prüfung nicht, verschwindet die Seite wieder.
func (a *updateAgent) vaultOpen(ctx context.Context, name string, out io.Writer) error {
	if !a.certNginxPresent() {
		return errors.New("Auf diesem Server gibt es kein nginx. Ohne HTTPS funktioniert der Tresor nicht.")
	}
	if err := a.vaultCertOK(name); err != nil {
		return err
	}
	port := a.vaultPort()
	if port == 0 {
		return errors.New("Der Anschluss des Dienstes ist nicht lesbar")
	}
	// Zuerst merken, dann öffnen: Bricht es hier ab, prüft der nächste Durchgang den Zugang
	before := a.vaultLoad()
	if err := a.vaultChange(func(st *vaultState) {
		st.Live, st.GateOpen, st.GateHow, st.GateErr, st.GateAt, st.Autostart = true, false, "", "", time.Time{}, false
		st.Halt, st.Off, st.Tunnel, st.TunnelTerm = false, false, 0, 0
	}); err != nil {
		_ = a.vaultChange(func(st *vaultState) { *st = before }) // nicht geöffnet: auch im Speicher nicht
		return err
	}
	if err := a.vaultWriteSite(ctx, name, port, 0); err != nil {
		if len(a.vaultOwnSites()) == 0 {
			_ = a.vaultChange(func(st *vaultState) { st.Live = false })
		}
		return err
	}
	fmt.Fprintln(out, "### nginx-Seite für "+name+" angelegt")
	if err := a.vaultGateCheck(ctx, out); err != nil {
		if a.vaultLoad().GateOpen { // schon geschlossen und mit dem Ergebnis gemeldet
			return err
		}
		// Beim Einschalten zählt jede nicht bestandene Prüfung, nicht nur eine offene Sperre
		how, _ := a.vaultShut(ctx, out, false)
		return fmt.Errorf("%w. %s", err, vaultShutText(how))
	}
	return nil
}

func (a *updateAgent) vaultWriteSite(ctx context.Context, name string, port, tunnel int) error {
	a.certs.mu.Lock()
	defer a.certs.mu.Unlock()
	sitesDir, _ := a.certLayout()
	file := vaultSiteName(name)
	others, err := a.certSitesNamed(sitesDir, name, file)
	if err != nil {
		return err
	}
	if len(others) > 0 {
		return errors.New("Die Adresse " + name + " wird schon von der nginx-Seite " + others[0].entry + " bedient")
	}
	path := a.certPath(sitesDir + "/" + file)
	target, _, own, err := a.certOwnSite(path)
	if err != nil || !own {
		return errors.New("Die nginx-Seite " + file + " stammt nicht vom PDH und bleibt unberührt")
	}
	bk, err := certTake(target)
	if err != nil {
		return errors.New("Die nginx-Seite " + file + " ist nicht lesbar")
	}
	rollback := func() []string { return certRestoreAll([]certBackup{bk}) }

	// Schadet die neue Seite einem anderen Namen (falsches Zertifikat), kommt sie wieder weg – wie bei den Zertifikaten.
	names := a.certOtherNames(file)
	before := certProbeSettled(ctx, names, certHasIPv6())
	ownFP := map[string]bool{}
	if chain, err := os.ReadFile(a.certPath(certChainPath(name))); err == nil {
		ownFP[certChainFP(chain)] = true
	}
	v6 := a.certWantV6(sitesDir, file)
	for {
		if err := a.certWriteAtomic(target, []byte(vaultSiteConf(name, port, tunnel, v6)), 0o644, ""); err != nil {
			return errors.New("Die nginx-Seite lässt sich nicht schreiben" + certRollbackNote(rollback()))
		}
		err := a.certApplyNginx(ctx, rollback)
		if err == nil {
			key, bad := certDisturbed(before, certProbeSettled(ctx, names, certHasIPv6()), ownFP)
			if !bad {
				return nil
			}
			failed := rollback()
			_, _ = a.certRun(ctx, "systemctl", "reload", "nginx")
			addr, other := certProbeKey(key)
			err = errors.New("Die neue nginx-Seite würde " + other + " stören (über " + addr + " käme ein anderes Zertifikat), " + certRollbackText(failed))
		}
		if !v6 {
			return err
		}
		v6 = false // einmal ohne IPv6 versuchen
	}
}

// ── Zugang schließen ──────────────────────────────────────────────────────

// Ergebnis von vaultShut, immer nach dem gemessenen Stand.
const (
	vaultShutClosed  = "zu"       // die Adresse führt nicht mehr zum Tresor
	vaultShutStopped = "gestoppt" // Dienst gestoppt und aus dem Start genommen
	vaultShutOpen    = "offen"    // beides ging nicht
)

func vaultShutText(how string) string {
	switch how {
	case vaultShutClosed:
		return "Der Zugang ist geschlossen"
	case vaultShutStopped:
		return "Der Dienst wurde gestoppt, weil sich der Zugang nicht sicher schließen ließ"
	}
	return "ACHTUNG: Der Tresor ist weiter erreichbar, weder Zugang noch Dienst ließen sich schließen"
}

// vaultShut nimmt die nginx-Seite weg und misst nach. Lässt sich nginx nicht umstellen, führt noch ein Weg zum Dienst oder
// ist stop gesetzt, wird der Dienst gestoppt. Das geht ohne Skript, Datenbank und freien Speicherplatz. err = was daneben
// nicht ging (nginx, Autostart, Speichern).
func (a *updateAgent) vaultShut(ctx context.Context, out io.Writer, stop bool) (how string, err error) {
	if a.certNginxPresent() {
		err = a.vaultRemoveSites(ctx)
	}
	how = vaultShutClosed
	halted, autostart, stopped := false, false, false
	if stop || err != nil || a.vaultReachable(ctx) {
		a.vaultOffWrite()
		stopped, autostart = a.vaultHalt(ctx)
		halted = true
		switch {
		case stopped:
			how = vaultShutStopped
		case a.vaultReachable(ctx):
			how = vaultShutOpen
		}
	}
	switch {
	case how == vaultShutOpen:
		fmt.Fprintln(out, "### "+vaultShutText(how))
		if cerr := a.vaultChange(func(st *vaultState) { st.Halt, st.Off = true, true }); err == nil {
			err = cerr
		}
		return how, err
	case how == vaultShutStopped && stop:
		fmt.Fprintln(out, "### Der Dienst ist gestoppt")
	default:
		fmt.Fprintln(out, "### "+vaultShutText(how))
	}
	if autostart && err == nil {
		err = errVaultAutostart
	}
	if cerr := a.vaultChange(func(st *vaultState) {
		st.Tunnel, st.TunnelTerm = 0, 0
		if st.Live, st.Unsent = false, true; halted { // Unsent: ein Schließen geht dem Stand der Datenbank immer vor
			st.Autostart, st.Halt, st.Off = autostart, !stopped, true
		}
	}); err == nil {
		err = cerr
	}
	return how, err
}

var errVaultAutostart = errors.New("Der Dienst ließ sich nicht aus dem Start nehmen und liefe nach einem Neustart des Servers wieder")

// vaultHalt stoppt den Dienst und nimmt ihn aus dem Start. Beides wird nachgesehen; unklar heißt nicht gelungen.
func (a *updateAgent) vaultHalt(ctx context.Context) (stopped, autostart bool) {
	_, _ = a.certRun(ctx, "systemctl", "disable", "--now", "pdh-tresor.service")
	if stopped = a.vaultStopped(ctx); !stopped {
		_, _ = a.certRun(ctx, "systemctl", "stop", "pdh-tresor.service")
		stopped = a.vaultStopped(ctx)
	}
	out, _ := a.certRun(ctx, "systemctl", "is-enabled", "pdh-tresor.service")
	switch l := strings.Fields(out); {
	case len(l) > 0 && slices.Contains([]string{"disabled", "masked", "not-found"}, l[len(l)-1]):
	case strings.Contains(out, "No such file"): // ältere Fassungen von systemd
	default:
		autostart = true
	}
	return stopped, autostart
}

func (a *updateAgent) vaultStopped(ctx context.Context) bool {
	if a.vault.active != nil {
		return !a.vault.active(ctx)
	}
	out, _ := a.certRun(ctx, "systemctl", "is-active", "pdh-tresor.service")
	switch strings.TrimSpace(out) {
	case "inactive", "failed", "unknown":
		return true
	}
	return false
}

// vaultReachable: Führt noch ein Weg zum Tresor? Gemessen an den Eingängen des Servers und nachgesehen in der geltenden
// nginx-Einstellung, ob eine andere Seite ihn anspricht. Im Zweifel ja.
func (a *updateAgent) vaultReachable(ctx context.Context) bool {
	name, port := a.vaultLoad().Name, a.vaultPort()
	if a.vault.reach != nil {
		return a.vault.reach(ctx, name)
	}
	if vaultListenOutside(vaultNetTables(), port) {
		return true
	}
	if a.certNginxPresent() && port != 0 {
		out, err := a.certRun(ctx, "nginx", "-T")
		if err != nil || vaultProxied(out, port) {
			return true
		}
	}
	if name == "" {
		return false
	}
	for i := range 3 { // alte Arbeitsprozesse von nginx antworten nach dem Neuladen noch kurz
		if i > 0 {
			select {
			case <-ctx.Done():
				return true
			case <-time.After(certSettle):
			}
		}
		if !vaultAnswers(ctx, []string{"127.0.0.1:443", "[::1]:443"}, []string{"127.0.0.1:80", "[::1]:80"}, name) {
			return false
		}
	}
	return true
}

// vaultProxied: Spricht die nginx-Einstellung den Anschluss des Dienstes an? Kommentare zählen nicht.
func vaultProxied(conf string, port int) bool {
	re := regexp.MustCompile(`(?:127\.0\.0\.1|localhost|\[::1\]):` + strconv.Itoa(port) + `\b`)
	for _, l := range strings.Split(conf, "\n") {
		if l, _, _ = strings.Cut(l, "#"); re.MatchString(l) {
			return true
		}
	}
	return false
}

var vaultAliveRe = regexp.MustCompile(`^\s*"\d{4}-\d\d-\d\dT[0-9:.]+Z"\s*$`)

// vaultAnswers: Antwortet unter dem Namen der Tresor? Bleibt eine Antwort aus, zählt das als ja; eine abgelehnte Verbindung
// oder die Antwort einer anderen Seite als nein.
func vaultAnswers(ctx context.Context, tlsAddrs, plainAddrs []string, name string) bool {
	ask := func(addr string, tlsOn bool) bool {
		code, body, err := vaultRawBody(ctx, addr, name, http.MethodGet, "/alive", tlsOn)
		if err != nil {
			var ne net.Error
			return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
		}
		return code == http.StatusOK && vaultAliveRe.MatchString(body)
	}
	return slices.ContainsFunc(tlsAddrs, func(ad string) bool { return ask(ad, true) }) ||
		slices.ContainsFunc(plainAddrs, func(ad string) bool { return ask(ad, false) })
}

// vaultOwnSites: vom Agenten geschriebene Tresor-Seiten – auch unter einem früheren Namen.
func (a *updateAgent) vaultOwnSites() (out []string) {
	if !a.certNginxPresent() {
		return nil
	}
	sitesDir, _ := a.certLayout()
	es, _ := os.ReadDir(a.certPath(sitesDir))
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), "tresor-") || !strings.HasSuffix(e.Name(), ".conf") {
			continue
		}
		p := a.certPath(sitesDir + "/" + e.Name())
		if b, err := os.ReadFile(p); err == nil && strings.HasPrefix(string(b), vaultSiteHeader) {
			out = append(out, p)
		}
	}
	return out
}

func (a *updateAgent) vaultRemoveSites(ctx context.Context) error {
	a.certs.mu.Lock()
	defer a.certs.mu.Unlock()
	var taken []certBackup
	for _, p := range a.vaultOwnSites() {
		bk, err := certTake(p)
		if err != nil {
			certRestoreAll(taken)
			return errors.New("Die nginx-Seite " + filepath.Base(p) + " ist nicht lesbar")
		}
		if err := os.Remove(p); err != nil {
			certRestoreAll(taken)
			return errors.New("Die nginx-Seite " + filepath.Base(p) + " lässt sich nicht entfernen")
		}
		taken = append(taken, bk)
	}
	if len(taken) == 0 {
		return nil
	}
	return a.certApplyNginx(ctx, func() []string { return certRestoreAll(taken) })
}

// ── Sperrprüfung ──────────────────────────────────────────────────────────

// vaultGate: Open = eine gesperrte Adresse war erreichbar (oder der Dienst lauscht nach außen); Err = anderer Grund,
// warum die Prüfung nicht bestanden ist (nginx oder Dienst antwortet nicht).
type vaultGate struct {
	Open bool
	Err  string
}

// vaultLockedPaths: Schreibweisen, die alle gesperrt sein müssen.
var vaultLockedPaths = []string{
	"/admin", "/admin/", "/admin?x=1", "/admin/users", "/admin/users/overview", "/admin/diagnostics", "/admin/test/smtp",
	"//admin", "///admin/", "/./admin", "/x/../admin", "/x/%2e%2e/admin", "/%61dmin", "/%61%64%6d%69%6e/users", "/ADMIN", "/Admin/",
	"/admin;x", "/admin%2f", "/admin%2fusers", "/%2fadmin", "/%2561dmin", "/api/../admin", "\\admin", "/\\admin",
	"/api/public", "/api/public/organization/import", "//api//public/organization/import", "/api/%70ublic/organization/import",
	"/%61pi/public/organization/import", "/api/./public/organization/import", "/api/x/../public/organization/import",
	"/api%2fpublic%2forganization%2fimport", "/API/PUBLIC/organization/import",
}

func vaultRawRequest(ctx context.Context, addr, name, method, path string, tlsOn bool, heads ...string) (int, error) {
	code, _, err := vaultRawBody(ctx, addr, name, method, path, tlsOn, heads...)
	return code, err
}

func vaultRawBody(ctx context.Context, addr, name, method, path string, tlsOn bool, heads ...string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var c net.Conn
	var err error
	if tlsOn {
		// Hier zählt nur, was nginx antwortet; das Zertifikat prüft vaultCertOK
		d := tls.Dialer{NetDialer: &net.Dialer{}, Config: &tls.Config{ServerName: name, InsecureSkipVerify: true}} //nolint:gosec // Gegenstelle ist 127.0.0.1
		c, err = d.DialContext(ctx, "tcp", addr)
	} else {
		c, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return 0, "", err
	}
	defer c.Close()
	if t, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(t)
	}
	body := ""
	req := method + " " + path + " HTTP/1.1\r\nHost: " + name + "\r\nConnection: close\r\nUser-Agent: pdh-sperrpruefung\r\n"
	for _, l := range heads {
		req += l + "\r\n"
	}
	if method == http.MethodPost {
		body = "{}"
		req += "Content-Type: application/json\r\nContent-Length: 2\r\n"
	}
	if _, err := io.WriteString(c, req+"\r\n"+body); err != nil {
		return 0, "", err
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return resp.StatusCode, string(b), nil
}

// vaultProbeEntrances prüft alle Eingänge: 443 und 80, IPv4 und – wenn nginx dort lauscht – IPv6. Gesperrt heißt 404
// oder 400 (nginx weist die Schreibweise ganz ab). Auf Anschluss 80 gilt auch die Umleitung auf https (301): Dort reicht
// die Seite nichts an den Dienst weiter, und das Ziel der Umleitung prüft der Durchgang auf 443.
func vaultProbeEntrances(ctx context.Context, tlsAddrs, plainAddrs []string, name string) vaultGate {
	code, err := vaultRawRequest(ctx, tlsAddrs[0], name, http.MethodGet, "/alive", true)
	if err != nil {
		return vaultGate{Err: "nginx antwortet unter " + name + " nicht"}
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
		note(false, "Der Tresor antwortet unter "+name+" nicht (HTTP "+strconv.Itoa(code)+")")
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	check := func(addr string, tlsOn bool) {
		for _, p := range vaultLockedPaths {
			for _, m := range []string{http.MethodGet, http.MethodPost} {
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer func() { <-sem; wg.Done() }()
					code, err := vaultRawRequest(ctx, addr, name, m, p, tlsOn)
					switch {
					case err != nil:
						note(false, "Die Sperre ließ sich nicht vollständig prüfen (keine Antwort)")
					case code == http.StatusMovedPermanently && !tlsOn:
					case code != http.StatusNotFound && code != http.StatusBadRequest:
						note(true, "Eine gesperrte Adresse war erreichbar ("+m+" "+p+", HTTP "+strconv.Itoa(code)+")")
					}
				}()
			}
		}
	}
	for i, ad := range tlsAddrs {
		if i > 0 {
			if c, err := net.DialTimeout("tcp", ad, 2*time.Second); err != nil {
				continue // nginx lauscht nicht auf IPv6
			} else {
				_ = c.Close()
			}
		}
		check(ad, true)
	}
	for _, ad := range plainAddrs {
		if c, err := net.DialTimeout("tcp", ad, 2*time.Second); err != nil {
			continue
		} else {
			_ = c.Close()
		}
		check(ad, false)
	}
	wg.Wait()
	return g
}

// vaultListenOutside: Lauscht der Port auf etwas anderem als 127.0.0.1 oder ::1? (/proc/net/tcp und tcp6)
func vaultListenOutside(tables []string, port int) bool {
	want := fmt.Sprintf(":%04X", port)
	for _, t := range tables {
		for _, l := range strings.Split(t, "\n") {
			f := strings.Fields(l)
			if len(f) < 4 || f[3] != "0A" || !strings.HasSuffix(f[1], want) {
				continue
			}
			switch strings.TrimSuffix(f[1], want) {
			case "0100007F", "00000000000000000000000001000000", "0000000000000000FFFF00000100007F":
			default:
				return true
			}
		}
	}
	return false
}

func vaultNetTables() (out []string) {
	for _, p := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, _ := os.ReadFile(p)
		out = append(out, string(b))
	}
	return out
}

// vaultListenUIDs: Benutzer, denen lauschende Verbindungen auf dem Port gehören.
func vaultListenUIDs(tables []string, port int) (out []string) {
	want := fmt.Sprintf(":%04X", port)
	for _, t := range tables {
		for _, l := range strings.Split(t, "\n") {
			if f := strings.Fields(l); len(f) >= 8 && f[3] == "0A" && strings.HasSuffix(f[1], want) && !slices.Contains(out, f[7]) {
				out = append(out, f[7])
			}
		}
	}
	return out
}

// vaultOwnListener: Lauscht dort wirklich der Dienst (sein eigener Benutzer)? Vorher geht kein Schlüssel hinaus.
func (a *updateAgent) vaultOwnListener(port int) error {
	if a.vault.api != nil {
		return nil
	}
	u, err := user.Lookup("pdh_tresor")
	uids := vaultListenUIDs(vaultNetTables(), port)
	switch {
	case err != nil || len(uids) == 0:
		return errVaultNoLogin
	case len(uids) != 1 || uids[0] != u.Uid:
		return errors.New("Auf dem Anschluss des Tresors antwortet ein anderes Programm")
	}
	return nil
}

func (a *updateAgent) vaultProbe(ctx context.Context, name string, port int) vaultGate {
	if a.vault.probe != nil {
		return a.vault.probe(ctx, name, port)
	}
	if vaultListenOutside(vaultNetTables(), port) {
		return vaultGate{Open: true, Err: "Der Dienst ist ohne nginx von außen erreichbar"}
	}
	g := vaultProbeEntrances(ctx, []string{"127.0.0.1:443", "[::1]:443"}, []string{"127.0.0.1:80", "[::1]:80"}, name)
	if tp := a.vaultTunnelPort(); tp != 0 && !g.Open {
		if t := vaultProbeTunnel(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(tp)), name); t.Open || g.Err == "" {
			g = t
		}
	}
	return g
}

// vaultGateCheck prüft die Sperre. Ist sie offen, geht der Zugang sofort zu, erst danach wird gespeichert; das PDH meldet es
// (GateOpen) samt dem gemessenen Ergebnis (GateHow).
func (a *updateAgent) vaultGateCheck(ctx context.Context, out io.Writer) error {
	a.vault.recheck.Store(false)
	st := a.vaultLoad()
	var g vaultGate
	for i := range 3 { // nginx tauscht nach dem Neuladen kurz seine Arbeitsprozesse
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(certSettle):
			}
		}
		if g = a.vaultProbe(ctx, st.Name, a.vaultPort()); g.Err == "" {
			break
		}
	}
	if g.Err != "" { // Rollentausch: Der Dienst ist hier schon gestoppt, eine Antwort von nginx sagt nichts über die Sperre
		if r, _ := a.vaultRoleNow(ctx); (r == vaultThere || r == vaultBetween) && !a.vaultActive(ctx) {
			a.vault.recheck.Store(true)
			return errors.New("Die Prüfung der Sperre wurde durch einen Rollentausch unterbrochen und wird wiederholt")
		}
	}
	how, also := "", []string{}
	if g.Open {
		var err error
		if how, err = a.vaultShut(ctx, out, false); err != nil {
			also = append(also, err.Error())
		}
	}
	serr := a.vaultChange(func(s *vaultState) {
		s.GateAt, s.GateErr = time.Now(), g.Err
		if g.Open {
			s.GateOpen, s.GateHow = true, how
		}
	})
	if serr != nil && !slices.Contains(also, serr.Error()) {
		also = append(also, serr.Error())
	}
	if g.Err == "" {
		fmt.Fprintf(out, "### Sperre geprüft: /admin und /api/public sind in allen %d Schreibweisen gesperrt\n", len(vaultLockedPaths))
		return serr
	}
	msg := g.Err
	if g.Open {
		msg += ". " + vaultShutText(how)
	}
	if len(also) > 0 {
		msg += " (" + strings.Join(also, "; ") + ")"
	}
	return errors.New(msg)
}

// ── Verwaltungsschnittstelle, nur über 127.0.0.1 ──────────────────────────

// vaultCookie hält die Anmeldung kurz fest: Die Bremse lässt nur drei Anmeldungen in fünf Minuten zu.
type vaultCookie struct {
	mu    sync.Mutex
	value string
	token string
	until time.Time
}

func (c *vaultCookie) drop() {
	c.mu.Lock()
	c.value, c.token = "", ""
	c.mu.Unlock()
}

var vaultAPIClient = &http.Client{Timeout: 45 * time.Second,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (a *updateAgent) vaultAPI() (string, error) {
	port := a.vaultPort()
	if port == 0 {
		return "", errors.New("Der Anschluss des Dienstes ist nicht lesbar")
	}
	if a.vault.api != nil {
		return a.vault.api(port), nil
	}
	return "http://127.0.0.1:" + strconv.Itoa(port), nil
}

// Getrennt, weil eine Anfrage nach geglückter Anmeldung auch am Mail-Server hängen kann (vaultSendTest).
var (
	errVaultNoLogin    = errors.New("Der Tresor antwortet nicht")
	errVaultHalfAnswer = errors.New("Der Tresor antwortet nicht vollständig")
	errVaultNoAnswer   = errors.New("Der Tresor hat nicht rechtzeitig geantwortet")
)

func (a *updateAgent) vaultLogin(ctx context.Context, base, token string) (string, error) {
	c := &a.vault.cookie
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.value != "" && c.token == token && time.Now().Before(c.until) {
		return c.value, nil
	}
	if err := a.vaultOwnListener(a.vaultPort()); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/admin", strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return "", errors.New("Der Tresor ist nicht ansprechbar")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := vaultAPIClient.Do(req)
	if err != nil {
		return "", errVaultNoLogin
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return "", errors.New("Die Verwaltung des Tresors ist kurz gebremst. Bitte in fünf Minuten erneut versuchen.")
	}
	for _, k := range resp.Cookies() {
		if k.Name == "VW_ADMIN" && k.Value != "" {
			c.value, c.token, c.until = k.Value, token, time.Now().Add(10*time.Minute)
			return c.value, nil
		}
	}
	return "", errors.New("Der Tresor nimmt den Admin-Schlüssel nicht an. Bitte die Einstellungen erneut speichern.")
}

func (a *updateAgent) vaultAdmin(ctx context.Context, token, method, path, body string) (int, []byte, error) {
	base, err := a.vaultAPI()
	if err != nil {
		return 0, nil, err
	}
	ck, err := a.vaultLogin(ctx, base, token)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, errors.New("Der Tresor ist nicht ansprechbar")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "VW_ADMIN="+ck)
	resp, err := vaultAPIClient.Do(req)
	if err != nil {
		return 0, nil, errVaultNoAnswer
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return 0, nil, errVaultHalfAnswer
	}
	return resp.StatusCode, b, nil
}

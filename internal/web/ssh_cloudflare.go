package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"pdh/internal/integrations/cloudflare"

	"github.com/jackc/pgx/v5"
)

// SSH-Zugang über Cloudflare (Server-Einstellungen → Cloudflare-Tunnel, Karte „SSH-Zugang über Cloudflare“).
// Entwurf docs/superpowers/specs/2026-12-16-ssh-cloudflare-design.md, Paket 1 (nur Einzelserver).
// Diese Datei: gespeicherter Stand, Prüfregeln für Cloudflare Access und die Tunnel-Ziele. Ein- und
// Ausschalten samt Lauf im Hintergrund stehen in ssh_cloudflare_run.go.
//
// Grundsätze:
//   - Cloudflare Access ist Pflicht: der Zugang wird nur frei, wenn für den Namen eine Access-Anwendung mit
//     Richtlinien für einzelne E-Mail-Adressen besteht (Erlaubnisliste, alles andere wird abgelehnt).
//   - Reihenfolge beim Einschalten: Access-Anwendung, Ziel im Tunnel, DNS-Name; erst danach gilt „offen“.
//     Beim Ausschalten umgekehrt zum Schutz: Ziel im Tunnel, DNS-Name, zuletzt die Access-Anwendung.
//   - Was das PDH angelegt hat (Name, Domain, Konto, Tunnel, Anwendung), steht getrennt von den Eingaben
//     des Formulars und wird nur unter sshMu geschrieben. Aufgeräumt wird nur danach.
//   - Vor dem ersten Schreiben bei Cloudflare steht eine vorläufige Frist mit Merker in den Einstellungen.
//   - Das PDH ändert sshd nie und speichert keine Zugangsdaten.

const (
	permSSH = "system.ssh"

	// Eingaben des Formulars (nur zum Vorbelegen).
	sshKeyHost   = "ssh.cf.host"
	sshKeyEmails = "ssh.cf.emails"
	sshKeyOwnApp = "ssh.cf.own_app"
	// Zustand und das Angelegte.
	sshKeyUntil       = "ssh.cf.enabled_until" // RFC 3339 oder „unbegrenzt“; leer = zu
	sshKeyBy          = "ssh.cf.enabled_by"
	sshKeyAt          = "ssh.cf.enabled_at"
	sshKeyPending     = "ssh.cf.pending" // 1: Freischalten läuft oder ist abgebrochen
	sshKeyMadeHost    = "ssh.cf.made_host"
	sshKeyMadeZone    = "ssh.cf.made_zone"
	sshKeyMadeAccount = "ssh.cf.made_account"
	sshKeyMadeTunnel  = "ssh.cf.made_tunnel"
	sshKeyMadeOwnApp  = "ssh.cf.made_own_app"
	sshKeyMadeEmails  = "ssh.cf.made_emails"
	sshKeyAppID       = "ssh.cf.access_app_id"
	sshKeyAppMade     = "ssh.cf.access_created" // 1: die Anwendung hat das PDH angelegt (oder legt sie gerade an)
	sshKeyIngress     = "ssh.cf.ingress_added"  // 1: das Ziel im Tunnel hat das PDH angelegt
	sshKeyDNS         = "ssh.cf.dns_added"      // 1: der DNS-Name stammt vom PDH
	// Mit Kennwort bestätigte Freigabe (für „neue Adressen nur mit Kennwort“).
	sshKeyOKEmails = "ssh.cf.approved_emails"
	sshKeyOKOwnApp = "ssh.cf.approved_own_app"

	sshKeyLog      = "ssh.cf.log" // Verlauf (JSON, höchstens sshLogMax Einträge)
	sshUnlimited   = "unbegrenzt"
	sshDNSComment  = "PDH: SSH"
	sshAppPrefix   = "PDH: SSH "
	sshLogMax      = 20
	sshOwnTarget   = "ssh://127.0.0.1:" // so schreibt das PDH sein Ziel in den Tunnel; nur daran gilt eines als eigen
	sshWatchFirst  = 30 * time.Second
	sshWatchEvery  = 5 * time.Minute
	sshStepTimeout = 90 * time.Second
	sshPendingFor  = 10 * time.Minute // vorläufige Frist während des Freischaltens
	sshUnreadMax   = 3                // so viele Läufe ohne lesbares Access (Verbund: oder ohne sichere Zuordnung des Tunnels), dann wird geschlossen
	sshReportEvery = time.Hour        // derselbe Fehler wird höchstens so oft protokolliert und gemeldet
)

// sshDurations: Auswahl der Dauer (Schlüssel → Dauer); „unbegrenzt“ nur mit zweiter Bestätigung.
var sshDurations = []struct {
	Key string
	D   time.Duration
}{
	{"1h", time.Hour},
	{"8h", 8 * time.Hour},
	{"24h", 24 * time.Hour},
	{sshUnlimited, 0},
}

const sshDefaultDuration = "8h"

// sshDurLabel: Beschriftung einer Dauer in der Sprache.
func sshDurLabel(lang, key string) string {
	switch key {
	case "1h":
		return tr(lang, "1 Stunde")
	case "8h":
		return tr(lang, "8 Stunden")
	case "24h":
		return tr(lang, "24 Stunden")
	case sshUnlimited:
		return tr(lang, "bis ich ausschalte")
	}
	return key
}

// sshdState: Antwort des Update-Agenten (GET /v1/ssh/status) – nur lesend.
type sshdState struct {
	Available    bool     `json:"available"`
	Reason       string   `json:"reason"`
	Docker       bool     `json:"docker"`
	Installed    bool     `json:"installed"`
	Active       bool     `json:"active"`
	Unit         string   `json:"unit"`
	Socket       bool     `json:"socket"` // Start über ssh.socket (Dienst selbst ruht bis zur ersten Verbindung)
	Ports        []int    `json:"ports"`
	PasswordAuth *bool    `json:"password_auth"`
	KbdAuth      *bool    `json:"kbd_auth"`
	PubkeyAuth   *bool    `json:"pubkey_auth"`
	RootLogin    string   `json:"root_login"`
	KeyFiles     []string `json:"authorized_keys_file"` // AuthorizedKeysFile des sshd
}

// Port: der Port, auf dem der Tunnel den sshd erreicht (der erste gelesene, sonst 22).
func (s *sshdState) Port() int {
	if s != nil && len(s.Ports) > 0 {
		return s.Ports[0]
	}
	return 22
}

// sshSaved: gespeicherter Stand dieser Funktion (nie Zugangsdaten).
type sshSaved struct {
	Host, Emails, OwnApp string // Eingaben
	Until                string // RFC 3339, „unbegrenzt“ oder leer
	By, At               string
	Pending              bool

	MadeHost, MadeZone, MadeAccount, MadeTunnel string
	MadeOwnApp, MadeEmails                      string

	AppID                           string
	AppMade, IngressAdded, DNSAdded bool

	Node, Term string // Verbund: Server und Amtszeit der Freischaltung
	Closing    string // Verbund: Schließen steht seit … noch aus
	ClosingWhy string // … aus diesem Grund (sshWhy…)
	Swept      string // „Server:Amtszeit“, für die bei Cloudflare nachgesehen ist
	Rest       string // Namen mit Resten bei Cloudflare, die das PDH nicht eindeutig als eigene erkennt
}

// Open: der Zugang ist (oder war und konnte nicht ganz beendet werden) geöffnet.
func (s sshSaved) Open() bool { return s.Until != "" }

// Unlimited: ohne Frist.
func (s sshSaved) Unlimited() bool { return s.Until == sshUnlimited }

// UntilTime: Ablauf (Nullzeit bei „unbegrenzt“ oder zu).
func (s sshSaved) UntilTime() time.Time {
	t, err := time.Parse(time.RFC3339, s.Until)
	if err != nil {
		return time.Time{}
	}
	return t
}

// Expired: die Frist ist um.
func (s sshSaved) Expired(now time.Time) bool {
	if !s.Open() || s.Unlimited() {
		return false
	}
	t := s.UntilTime()
	return t.IsZero() || !now.Before(t) // eine nicht lesbare Frist gilt als abgelaufen (nie offen lassen)
}

// Dirty: es gibt Angelegtes (oder Begonnenes), das zurückgenommen werden muss.
func (s sshSaved) Dirty() bool { return s.AppMade || s.IngressAdded || s.DNSAdded }

// Active: es gibt etwas auszuschalten.
func (s sshSaved) Active() bool { return s.Open() || s.Dirty() || s.Pending }

// Leftover: ein abgebrochenes Freischalten oder Reste ohne Frist.
func (s sshSaved) Leftover() bool { return s.Pending || (!s.Open() && s.Dirty()) }

type sshLogEntry struct {
	At   string `json:"at"`
	By   string `json:"by"`
	What string `json:"what"`
}

// sshReport: zuletzt gemeldeter Fehler (Wiederholungen werden gedrosselt).
type sshReport struct {
	Text string
	At   time.Time
}

func (h *Handler) sshNow() time.Time {
	if h.sshClock != nil {
		return h.sshClock()
	}
	return time.Now()
}

func (h *Handler) sshGet(ctx context.Context, key string) string {
	return h.getUpdateSetting(ctx, key, "")
}

func (h *Handler) sshLoad(ctx context.Context) sshSaved {
	return sshLoadWith(func(key string) string { return h.sshGet(ctx, key) })
}

// sshLoadE wie sshLoad, aber ein Lesefehler wird gemeldet: beim Ausschalten darf ein nicht gelesener
// Merker nicht als „nicht angelegt“ gelten.
func (h *Handler) sshLoadE(ctx context.Context) (sshSaved, error) {
	var first error
	sv := sshLoadWith(func(key string) string {
		v, err := h.sshGetE(ctx, key)
		if err != nil && first == nil {
			first = err
		}
		return v
	})
	return sv, first
}

func (h *Handler) sshGetE(ctx context.Context, key string) (string, error) {
	if h.sshGetHook != nil {
		if err := h.sshGetHook(key); err != nil {
			return "", err
		}
	}
	if h.db == nil {
		return h.sshGet(ctx, key), nil
	}
	var v string
	err := h.db.QueryRow(ctx, `SELECT value FROM app_settings WHERE key=$1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func sshLoadWith(get func(key string) string) sshSaved {
	return sshSaved{
		Host: get(sshKeyHost), Emails: get(sshKeyEmails), OwnApp: get(sshKeyOwnApp),
		Until: get(sshKeyUntil), By: get(sshKeyBy), At: get(sshKeyAt),
		Pending:  get(sshKeyPending) == "1",
		MadeHost: get(sshKeyMadeHost), MadeZone: get(sshKeyMadeZone),
		MadeAccount: get(sshKeyMadeAccount), MadeTunnel: get(sshKeyMadeTunnel),
		MadeOwnApp: get(sshKeyMadeOwnApp), MadeEmails: get(sshKeyMadeEmails),
		AppID:   get(sshKeyAppID),
		AppMade: get(sshKeyAppMade) == "1", IngressAdded: get(sshKeyIngress) == "1", DNSAdded: get(sshKeyDNS) == "1",
		Node: get(sshKeyNode), Term: get(sshKeyTerm), Closing: get(sshKeyClosing), ClosingWhy: get(sshKeyClosingWhy), Rest: get(sshKeyRest), Swept: get(sshKeySwept),
	}
}

// sshSet speichert einen Wert. Am Spiegel lässt sich nichts speichern – dort wird nur bei Cloudflare
// aufgeräumt, den Stand bereinigt der aktive Server.
func (h *Handler) sshSet(ctx context.Context, key, val string) error {
	if h.Mirror().On {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.sshSetHook != nil {
		if err := h.sshSetHook(key); err != nil {
			return err
		}
	}
	return h.setUpdateSetting(ctx, key, val)
}

// sshSetAll speichert mehrere Werte; der erste Fehler bricht ab.
func (h *Handler) sshSetAll(ctx context.Context, kv ...string) error {
	for i := 0; i+1 < len(kv); i += 2 {
		if err := h.sshSet(ctx, kv[i], kv[i+1]); err != nil {
			return fmt.Errorf("%s: %w", kv[i], err)
		}
	}
	return nil
}

// sshClearState leert Zustand und Angelegtes (die Frist zuletzt: bis dahin gilt „offen“).
func (h *Handler) sshClearState(ctx context.Context) error {
	return h.sshSetAll(ctx, sshKeyAppID, "", sshKeyAppMade, "", sshKeyIngress, "", sshKeyDNS, "",
		sshKeyMadeHost, "", sshKeyMadeZone, "", sshKeyMadeAccount, "", sshKeyMadeTunnel, "", sshKeyMadeOwnApp, "", sshKeyMadeEmails, "",
		sshKeyNode, "", sshKeyTerm, "", sshKeyBy, "", sshKeyAt, "", sshKeyPending, "", sshKeyUntil, "")
}

// sshLog hängt einen Eintrag an den Verlauf (wer, wann, was) und schreibt ihn ins Server-Protokoll.
func (h *Handler) sshLog(ctx context.Context, byName, what string) {
	componentLog("ssh").Info().Str("von", byName).Msg(what)
	var list []sshLogEntry
	_ = json.Unmarshal([]byte(h.sshGet(ctx, sshKeyLog)), &list)
	list = append([]sshLogEntry{{At: h.sshNow().UTC().Format(time.RFC3339), By: byName, What: what}}, list...)
	if len(list) > sshLogMax {
		list = list[:sshLogMax]
	}
	raw, _ := json.Marshal(list)
	if err := h.sshSet(ctx, sshKeyLog, string(raw)); err != nil {
		componentLog("ssh").Warn().Err(err).Msg("ssh-verlauf nicht gespeichert")
	}
}

func (h *Handler) sshHistory(ctx context.Context) []sshLogEntry {
	var list []sshLogEntry
	_ = json.Unmarshal([]byte(h.sshGet(ctx, sshKeyLog)), &list)
	return list
}

// ── Prüfregeln (rein, ohne Netz) ────────────────────────────────────────────

// sshParseEmails: Liste der Adressen aus dem Eingabefeld (Komma, Semikolon, Leerzeichen, Zeilenumbruch),
// klein geschrieben, ohne Doppelte. Jede Adresse muss gültig sein.
func sshParseEmails(lang, in string) ([]string, error) {
	f := strings.FieldsFunc(in, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' })
	seen := map[string]bool{}
	var out []string
	for _, e := range f {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			continue
		}
		a, err := mail.ParseAddress(e)
		if err != nil || a.Address != e || !strings.Contains(e, "@") || strings.ContainsAny(e, "<>\"*") || len(e) > 254 {
			return nil, errors.New(tr(lang, "„%s“ ist keine gültige E-Mail-Adresse", e))
		}
		seen[e] = true
		out = append(out, e)
	}
	if len(out) > 50 {
		return nil, errors.New(tr(lang, "höchstens 50 E-Mail-Adressen"))
	}
	return out, nil
}

// sshPolicyCheck: Erlaubnisliste. Zulässig sind nur „deny“ und „allow“; jede Include-Regel einer
// Allow-Richtlinie muss genau eine E-Mail-Adresse nennen. „Require“ und „Exclude“ wiegen nie etwas auf.
func sshPolicyCheck(lang string, policies []cloudflare.AccessPolicy) (bool, string) {
	allow := 0
	for _, p := range policies {
		switch strings.ToLower(p.Decision) {
		case "deny":
		case "allow":
			if len(p.Include) == 0 {
				return false, tr(lang, "Die Richtlinie „%s“ nennt niemanden.", p.Name)
			}
			for _, r := range p.Include {
				if len(r) != 1 || strings.TrimSpace(r.EmailOf()) == "" {
					kinds := r.Kinds()
					sort.Strings(kinds)
					return false, tr(lang, "Die Richtlinie „%s“ erlaubt mehr als einzelne E-Mail-Adressen (%s). Erlaubt ist nur „Emails“.", p.Name, strings.Join(kinds, ", "))
				}
			}
			allow++
		default:
			return false, tr(lang, "Die Access-Anwendung hat eine Richtlinie „%s“ mit Entscheidung „%s“ – zulässig sind nur „Allow“ und „Block“.", p.Name, p.Decision)
		}
	}
	if allow == 0 {
		return false, tr(lang, "Die Access-Anwendung hat keine Richtlinie „Allow“ für bestimmte Personen.")
	}
	return true, ""
}

func sshAppTypeOK(t string) bool { return t == "self_hosted" || t == "ssh" }

// sshDomainSplit: „https://name/pfad“ → Namensmuster und Pfad (ohne Schrägstriche).
func sshDomainSplit(d string) (host, p string) {
	d = strings.ToLower(strings.TrimSpace(d))
	d = strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://")
	host, p, _ = strings.Cut(d, "/")
	return strings.TrimSuffix(host, "."), strings.Trim(p, "/")
}

// sshDomainMatches: gilt das Namensmuster (auch mit „*“) für den Namen?
func sshDomainMatches(pattern, host string) bool {
	if strings.Contains(pattern, "*") {
		ok, err := path.Match(pattern, host)
		return ok || err != nil // nicht lesbares Muster: lieber als Treffer werten
	}
	return pattern == host
}

// sshAccessCheck: schützt die Anwendung den Namen wirklich? Antwort: ok, sonst der Grund in einem Satz.
func sshAccessCheck(lang string, app *cloudflare.AccessApp, policies []cloudflare.AccessPolicy, host string) (bool, string) {
	if app == nil {
		return false, tr(lang, "Es gibt keine Access-Anwendung für diesen Namen.")
	}
	if h, p := sshDomainSplit(app.Domain); h != strings.ToLower(host) || p != "" {
		return false, tr(lang, "Die Access-Anwendung gehört zu „%s“, nicht zu „%s“.", app.Domain, host)
	}
	if !sshAppTypeOK(app.Type) {
		return false, tr(lang, "Die Access-Anwendung ist vom Typ „%s“ – zulässig ist nur „Self-hosted“.", app.Type)
	}
	return sshPolicyCheck(lang, policies)
}

// sshPolicyEmails: die Adressen, die die Allow-Richtlinien nennen (zur Anzeige).
func sshPolicyEmails(policies []cloudflare.AccessPolicy) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range policies {
		if strings.ToLower(p.Decision) != "allow" {
			continue
		}
		for _, r := range p.Include {
			if e := r.EmailOf(); e != "" && !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	sort.Strings(out)
	return out
}

// sshSessionFor: Sitzungsdauer der Access-Anmeldung – höchstens die Frist, höchstens 8 Stunden.
func sshSessionFor(d time.Duration) string {
	if d > 0 && d < 8*time.Hour {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return "8h"
}

// sshTokenRightsHint: was dem API-Token fehlt, wenn Cloudflare Access ablehnt.
func sshTokenRightsHint(lang string) string {
	return tr(lang, "Dem API-Token fehlen die Rechte für Cloudflare Access. Im Cloudflare-Dashboard unter „Mein Profil › API-Tokens“ (oder „Konto › Konto-API-Tokens“) den Token bearbeiten und ergänzen: Konto › Zero Trust › Zugriff: Apps und Richtlinien › Bearbeiten (Edit). Wer Access lieber selbst im Dashboard einrichtet, trägt den Namen dieser Anwendung unten ein – dann genügt „Lesen“.")
}

// sshCheckMissing: ein Satz, warum die zusätzliche Prüfung in cloudflared nicht eingerichtet werden kann.
// "" = nichts fehlt. app darf nil sein (die Anwendung gibt es noch nicht).
func sshCheckMissing(lang string, terr error, app *cloudflare.AccessApp) string {
	switch {
	case errors.Is(terr, cloudflare.ErrAuth):
		return tr(lang, "Die zusätzliche Prüfung am Server fehlt: Dem API-Token fehlt das Recht „Konto › Zugriff: Organisationen, Identitätsanbieter und Gruppen › Lesen“ (Access: Organizations, Identity Providers, and Groups Read); nach dem Ergänzen aus- und neu freischalten.")
	case terr != nil:
		return tr(lang, "Die zusätzliche Prüfung am Server fehlt: Der Team-Name ließ sich bei Cloudflare nicht lesen (%s).", terr.Error())
	case app != nil && app.AUD == "":
		return tr(lang, "Die zusätzliche Prüfung am Server fehlt: Cloudflare liefert für die Access-Anwendung keine Kennung (AUD).")
	}
	return ""
}

// sshCheckLine: Zustandszeile zur Prüfung in cloudflared. rule ist das Ziel des offenen Zugangs (nil = zu).
func sshCheckLine(lang, team string, terr error, app *cloudflare.AccessApp, rule *cloudflare.Ingress) sshLine {
	missing := sshCheckMissing(lang, terr, app)
	if rule == nil {
		if missing != "" {
			return sshLine{"warn", "ti-shield", missing}
		}
		return sshLine{"info", "ti-shield", tr(lang, "Beim Freischalten prüft auch cloudflared auf diesem Server die Access-Anmeldung.")}
	}
	got := rule.Access()
	if !got.Required || got.TeamName == "" || len(got.AudTag) == 0 {
		if missing == "" {
			missing = tr(lang, "Die zusätzliche Prüfung am Server fehlt bei diesem Zugang – aus- und neu freischalten richtet sie ein.")
		}
		return sshLine{"warn", "ti-shield", missing}
	}
	if (team != "" && got.TeamName != team) || (app != nil && app.AUD != "" && !slices.Contains(got.AudTag, app.AUD)) {
		return sshLine{"err", "ti-shield-x", tr(lang, "Die Prüfung am Server passt nicht mehr zur Access-Anwendung, Anmeldungen werden abgewiesen – bitte aus- und neu freischalten.")}
	}
	return sshLine{"ok", "ti-shield-check", tr(lang, "cloudflared auf diesem Server prüft die Access-Anmeldung zusätzlich selbst.")}
}

// sshCluster: gilt dieser Server für den SSH-Zugang als Verbund? Ein eingerichtetes pdh-ha in der Betriebsart
// „einzel“ ist ein Einzelserver. Gibt es node.json, aber keinen lesbaren Stand, gilt er vorsorglich als
// Verbund; unread nennt dann den Grund. Die Wartungssperre nutzt weiter maintCluster().
func (h *Handler) sshCluster(ctx context.Context) (cluster bool, unread string) {
	st := h.sshHAState(ctx)
	return st.Cluster, st.Unread
}

func sshClusterUnreadText(lang, why string) string {
	return tr(lang, "Der Stand des Ausfallschutzes (pdh-ha) ist nicht lesbar (%s); deshalb gilt dieser Server vorsorglich als Verbund, und der SSH-Zugang bleibt zu.", why)
}

// ── Tunnel-Ziele ────────────────────────────────────────────────────────────

// cfIsSSHService: führt das Ziel zum SSH-Dienst? „ssh://“ immer, „tcp://“, „rdp://“ und „smb://“ auf
// einem der sshd-Ports.
func cfIsSSHService(service string, ports map[int]bool) bool {
	s := strings.ToLower(strings.TrimSpace(service))
	if strings.HasPrefix(s, "ssh://") {
		return true
	}
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok || (scheme != "tcp" && scheme != "rdp" && scheme != "smb") {
		return false
	}
	rest = strings.TrimRight(rest, "/")
	i := strings.LastIndex(rest, ":")
	if i < 0 {
		return false
	}
	p, err := strconv.Atoi(rest[i+1:])
	return err == nil && ports[p]
}

// cfWildcardRule: eine Regel mit Platzhalter, die den Namen abfangen würde.
func cfWildcardRule(list []cloudflare.Ingress, host string) *cloudflare.Ingress {
	for i := range list {
		n := strings.ToLower(list[i].Hostname)
		if !strings.Contains(n, "*") {
			continue
		}
		if n == "*" || (strings.HasPrefix(n, "*.") && strings.HasSuffix(strings.ToLower(host), n[1:])) || sshDomainMatches(n, strings.ToLower(host)) {
			return &list[i]
		}
	}
	return nil
}

// cfRestoreKeepSSH: der gemerkte Stand (Full strict zurückstellen) ohne seine SSH- und Tresor-Ziele, dafür mit den
// jetzt vorhandenen. keepToo: weitere Ziele, für die dasselbe gilt (Zugang für Cloudflare-Geräte).
func cfRestoreKeepSSH(before, current []cloudflare.Ingress, keepToo ...func(cloudflare.Ingress) bool) []cloudflare.Ingress {
	ssh := func(x cloudflare.Ingress) bool {
		return cfIsSSHService(x.Service, map[int]bool{22: true}) || vaultCFService(x.Service) || slices.ContainsFunc(keepToo, func(f func(cloudflare.Ingress) bool) bool { return f(x) })
	}
	var keep, out []cloudflare.Ingress
	for _, x := range current {
		if ssh(x) {
			keep = append(keep, x)
		}
	}
	for _, x := range before {
		if ssh(x) {
			continue
		}
		if x.Hostname == "" {
			out, keep = append(out, keep...), nil
		}
		out = append(out, x)
	}
	return append(out, keep...)
}

// sshPorts: die Ports, auf denen der sshd lauscht (immer auch 22).
func (h *Handler) sshPorts(ctx context.Context) map[int]bool {
	ports := map[int]bool{22: true}
	if st, err := h.sshProbe(ctx); err == nil && st != nil {
		for _, p := range st.Ports {
			ports[p] = true
		}
	}
	return ports
}

// sshManagedHost: der Name, den der SSH-Zugang gerade belegt ("" = keiner).
func (h *Handler) sshManagedHost(ctx context.Context) string {
	if sv := h.sshLoad(ctx); sv.Active() {
		return sv.MadeHost
	}
	return ""
}

// sshGuardTunnelEdit: die allgemeine Pflege der Tunnel-Ziele darf weder ein SSH-Ziel anlegen noch das
// Ziel des SSH-Zugangs ändern, umbenennen oder entfernen. Dasselbe gilt für den Kennwort-Tresor (vault_cf.go).
func (h *Handler) sshGuardTunnelEdit(ctx context.Context, host, old, action, service string) error {
	if m := h.sshManagedHost(ctx); m != "" && (cfSameHost(host, m) || (old != "" && cfSameHost(old, m))) {
		return errors.New(tr(ctxLang(ctx), "%s gehört zum SSH-Zugang über Cloudflare und lässt sich nur dort ändern oder entfernen (Karte „SSH-Zugang über Cloudflare“, „Ausschalten“).", m))
	}
	if action != "delete" && cfIsSSHService(service, h.sshPorts(ctx)) {
		return errors.New(tr(ctxLang(ctx), "Ein Ziel zum SSH-Dienst lässt sich hier nicht anlegen. Nutze die Karte „SSH-Zugang über Cloudflare“ – dort ist Cloudflare Access Pflicht."))
	}
	if err := h.warpGuard(ctx, host, old); err != nil {
		return err
	}
	return h.vaultCFGuard(ctx, host, old, action, service)
}

// ── Cloudflare ──────────────────────────────────────────────────────────────

// sshAccess: Zugang zu Cloudflare (Token, Domain, Tunnel); die Naht h.sshCFHook ersetzt ihn in Tests.
func (h *Handler) sshAccess(ctx context.Context) (*cfAccess, error) {
	if h.sshCFHook != nil {
		return h.sshCFHook(ctx)
	}
	return h.cfAccess(ctx)
}

// sshProbe: sshd-Stand vom Update-Agenten (nur lesend).
func (h *Handler) sshProbe(ctx context.Context) (*sshdState, error) {
	if h.sshProbeHook != nil {
		return h.sshProbeHook(ctx)
	}
	code, body, err := h.agentRaw(ctx, "GET", "/v1/ssh/status", nil)
	if err != nil {
		return nil, err
	}
	if code == 404 {
		return nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent ist zu alt für diese Funktion – bitte das PDH aktualisieren."))
	}
	var st sshdState
	if code != 200 || json.Unmarshal(body, &st) != nil {
		return nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent hat keinen lesbaren sshd-Stand geliefert."))
	}
	return &st, nil
}

// sshAccessInfo: was über Access zu einem Namen gelesen wurde.
type sshAccessInfo struct {
	Readable bool   // Access ließ sich lesen
	AuthErr  bool   // dem Token fehlen die Rechte
	Err      string // anderer Fehler
	App      *cloudflare.AccessApp
	Policies []cloudflare.AccessPolicy
	Protects bool
	Reason   string
	Conflict string // eine weitere Anwendung zum selben Namen hebt den Schutz auf oder macht ihn unklar
	Emails   []string
}

// Unreadable: es lässt sich nicht sagen, ob der Name geschützt ist.
func (i sshAccessInfo) Unreadable() bool { return !i.Readable || i.AuthErr || i.Err != "" }

func (i *sshAccessInfo) fail(err error) {
	if errors.Is(err, cloudflare.ErrAuth) {
		i.AuthErr = true
	} else {
		i.Err = err.Error()
	}
}

func sshAppName(host string) string { return sshAppPrefix + host }

// sshOwnLeftover: eine Anwendung, die das PDH selbst für genau diesen Namen angelegt hat.
func sshOwnLeftover(x cloudflare.AccessApp, host string) bool {
	h, p := sshDomainSplit(x.Domain)
	return x.Name == sshAppName(host) && h == strings.ToLower(host) && p == ""
}

// sshConflict sucht weitere Anwendungen, die für den Namen gelten: jede für genau diesen Namen (auch nur
// für einen Pfad) und jede mit Platzhalter, die einen Pfad betrifft oder selbst nicht streng genug ist.
func (h *Handler) sshConflict(ctx context.Context, a *cfAccess, account string, apps []cloudflare.AccessApp, host, chosen string, replaced bool) (string, error) {
	lang := ctxLang(ctx)
	host = strings.ToLower(host)
	for _, x := range apps {
		if (chosen != "" && x.ID == chosen) || (replaced && sshOwnLeftover(x, host)) {
			continue
		}
		domains := append([]string{x.Domain}, x.SelfHostedDomains...)
		for _, d := range x.Destinations {
			domains = append(domains, d.URI)
		}
		for _, d := range domains {
			pat, p := sshDomainSplit(d)
			if pat == "" || !sshDomainMatches(pat, host) {
				continue
			}
			if !strings.Contains(pat, "*") || p != "" || !sshAppTypeOK(x.Type) {
				return tr(lang, "Die weitere Access-Anwendung „%s“ (%s) gilt auch für diesen Namen. Entferne sie in Cloudflare oder wähle einen anderen Namen.", x.Name, d), nil
			}
			ps, err := a.client.AccessAppPolicies(ctx, account, x.ID)
			if err != nil {
				return "", err
			}
			if ok, why := sshPolicyCheck(lang, ps); !ok {
				return tr(lang, "Die weitere Access-Anwendung „%s“ (%s) gilt auch für diesen Namen und ist nicht streng genug: %s", x.Name, d, why), nil
			}
			break
		}
	}
	return "", nil
}

// sshReadAccess liest die Anwendung zum Namen. own: Name oder Kennung einer selbst angelegten Anwendung.
func (h *Handler) sshReadAccess(ctx context.Context, a *cfAccess, host, own string) sshAccessInfo {
	var info sshAccessInfo
	lang := ctxLang(ctx)
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil {
		info.fail(err)
		return info
	}
	info.Readable = true
	own = strings.TrimSpace(own)
	var cand *cloudflare.AccessApp
	for i := range apps {
		x := &apps[i]
		if own != "" {
			if x.ID == own || strings.EqualFold(x.Name, own) {
				cand = x
				break
			}
			continue
		}
		if d, p := sshDomainSplit(x.Domain); d == strings.ToLower(host) && p == "" {
			if cand == nil || x.Name == sshAppName(host) {
				cand = x
			}
		}
	}
	chosen := ""
	if cand != nil {
		chosen = cand.ID
	}
	// Ohne eigene Anwendung würde das PDH seine alte gleichen Namens beim Freischalten ersetzen.
	conflict, err := h.sshConflict(ctx, a, a.account, apps, host, chosen, cand == nil && own == "")
	if err != nil {
		info.fail(err)
		return info
	}
	info.Conflict = conflict
	if cand == nil {
		info.Reason = tr(lang, "Es gibt keine Access-Anwendung für diesen Namen.")
		if own != "" {
			info.Reason = tr(lang, "Die Access-Anwendung „%s“ gibt es nicht.", own)
		}
		if conflict != "" {
			info.Reason = conflict
		}
		return info
	}
	info.App = cand
	ps, err := a.client.AccessAppPolicies(ctx, a.account, cand.ID)
	if err != nil {
		info.fail(err)
		return info
	}
	info.Policies = ps
	info.Protects, info.Reason = sshAccessCheck(lang, cand, ps, host)
	if conflict != "" {
		info.Protects, info.Reason = false, conflict
	}
	info.Emails = sshPolicyEmails(ps)
	return info
}

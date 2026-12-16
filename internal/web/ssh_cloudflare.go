package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// SSH-Zugang über Cloudflare (Server-Einstellungen → Cloudflare-Tunnel, Karte „SSH-Zugang über Cloudflare“).
// Entwurf docs/superpowers/specs/2026-12-16-ssh-cloudflare-design.md, Paket 1 (nur Einzelserver).
//
// Grundsätze:
//   - Cloudflare Access ist Pflicht: der Zugang wird nur frei, wenn für den Namen eine Access-Anwendung mit
//     einer einschränkenden Allow-Richtlinie besteht (das PDH legt sie an oder prüft eine selbst angelegte).
//   - Reihenfolge beim Einschalten: Access-Anwendung, Ziel im Tunnel, DNS-Name; erst danach gilt „offen“.
//     Beim Ausschalten umgekehrt zum Schutz: Ziel im Tunnel, DNS-Name, zuletzt die Access-Anwendung.
//   - Das PDH ändert sshd nie, speichert keine Zugangsdaten (nur Name, Adressen für die Richtlinie, Frist)
//     und fasst nur an, was es selbst angelegt hat (Merker je Schritt in den Einstellungen).
//   - Befristet (1 h, 8 h, 24 h oder auf Wunsch unbegrenzt); ein Lauf alle 5 Minuten beendet abgelaufene Zugänge.

const (
	permSSH = "system.ssh"

	sshKeyHost     = "ssh.cf.host"
	sshKeyEmails   = "ssh.cf.emails"
	sshKeyOwnApp   = "ssh.cf.own_app"
	sshKeyUntil    = "ssh.cf.enabled_until" // RFC 3339 oder „unbegrenzt“; leer = zu
	sshKeyBy       = "ssh.cf.enabled_by"
	sshKeyAt       = "ssh.cf.enabled_at"
	sshKeyAppID    = "ssh.cf.access_app_id"
	sshKeyAppMade  = "ssh.cf.access_created" // 1: die Anwendung hat das PDH angelegt
	sshKeyIngress  = "ssh.cf.ingress_added"  // 1: das Ziel im Tunnel hat das PDH angelegt
	sshKeyDNS      = "ssh.cf.dns_added"      // 1: der DNS-Name stammt vom PDH
	sshKeyLog      = "ssh.cf.log"            // Verlauf (JSON, höchstens sshLogMax Einträge)
	sshUnlimited   = "unbegrenzt"
	sshDNSComment  = "PDH: SSH"
	sshAppPrefix   = "PDH: SSH "
	sshLogMax      = 20
	sshWatchFirst  = 30 * time.Second
	sshWatchEvery  = 5 * time.Minute
	sshStepTimeout = 90 * time.Second
)

// sshDurations: Auswahl der Dauer (Schlüssel → Dauer); „unbegrenzt“ nur mit zweiter Bestätigung.
var sshDurations = []struct {
	Key, Label string
	D          time.Duration
}{
	{"1h", "1 Stunde", time.Hour},
	{"8h", "8 Stunden", 8 * time.Hour},
	{"24h", "24 Stunden", 24 * time.Hour},
	{sshUnlimited, "bis ich ausschalte", 0},
}

const sshDefaultDuration = "8h"

// sshdState: Antwort des Update-Agenten (GET /v1/ssh/status) – nur lesend.
type sshdState struct {
	Available    bool   `json:"available"`
	Reason       string `json:"reason"`
	Docker       bool   `json:"docker"`
	Installed    bool   `json:"installed"`
	Active       bool   `json:"active"`
	Unit         string `json:"unit"`
	Ports        []int  `json:"ports"`
	PasswordAuth *bool  `json:"password_auth"`
	KbdAuth      *bool  `json:"kbd_auth"`
	PubkeyAuth   *bool  `json:"pubkey_auth"`
	RootLogin    string `json:"root_login"`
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
	Host, Emails, OwnApp            string
	Until                           string // RFC 3339, „unbegrenzt“ oder leer
	By, At                          string
	AppID                           string
	AppMade, IngressAdded, DNSAdded bool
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

// Dirty: es gibt Reste von Schritten, die das PDH angelegt hat.
func (s sshSaved) Dirty() bool { return s.AppMade || s.IngressAdded || s.DNSAdded }

type sshLogEntry struct {
	At   string `json:"at"`
	By   string `json:"by"`
	What string `json:"what"`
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
	return sshSaved{
		Host: h.sshGet(ctx, sshKeyHost), Emails: h.sshGet(ctx, sshKeyEmails), OwnApp: h.sshGet(ctx, sshKeyOwnApp),
		Until: h.sshGet(ctx, sshKeyUntil), By: h.sshGet(ctx, sshKeyBy), At: h.sshGet(ctx, sshKeyAt),
		AppID:   h.sshGet(ctx, sshKeyAppID),
		AppMade: h.sshGet(ctx, sshKeyAppMade) == "1", IngressAdded: h.sshGet(ctx, sshKeyIngress) == "1", DNSAdded: h.sshGet(ctx, sshKeyDNS) == "1",
	}
}

func (h *Handler) sshSet(ctx context.Context, key, val string) error {
	return h.setUpdateSetting(ctx, key, val)
}

func sshFlag(b bool) string {
	if b {
		return "1"
	}
	return ""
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
func sshParseEmails(in string) ([]string, error) {
	f := strings.FieldsFunc(in, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' })
	seen := map[string]bool{}
	var out []string
	for _, e := range f {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" || seen[e] {
			continue
		}
		a, err := mail.ParseAddress(e)
		if err != nil || a.Address != e || !strings.Contains(e, "@") || strings.ContainsAny(e, "<>\"") || len(e) > 254 {
			return nil, fmt.Errorf("„%s“ ist keine gültige E-Mail-Adresse", e)
		}
		seen[e] = true
		out = append(out, e)
	}
	if len(out) > 50 {
		return nil, errors.New("höchstens 50 E-Mail-Adressen")
	}
	return out, nil
}

// sshAccessCheck: schützt die Anwendung den Namen wirklich? Verlangt: Anwendung gehört zu genau diesem Namen,
// mindestens eine Allow-Richtlinie, die nicht für alle gilt, und keine Richtlinie „Bypass“ oder „ohne Anmeldung“.
// Antwort: ok, sonst der Grund in einem Satz.
func sshAccessCheck(app *cloudflare.AccessApp, policies []cloudflare.AccessPolicy, host string) (bool, string) {
	if app == nil {
		return false, "Es gibt keine Access-Anwendung für diesen Namen."
	}
	dom := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(app.Domain), "/"))
	if dom != strings.ToLower(host) {
		return false, "Die Access-Anwendung gehört zu „" + app.Domain + "“, nicht zu „" + host + "“."
	}
	allow := 0
	for _, p := range policies {
		switch strings.ToLower(p.Decision) {
		case "bypass", "non_identity":
			return false, "Die Access-Anwendung hat eine Richtlinie „" + p.Name + "“ mit Entscheidung „" + p.Decision + "“ – das lässt Verbindungen ohne Anmeldung durch."
		case "allow":
			if !sshPolicyRestricts(p) {
				return false, "Die Richtlinie „" + p.Name + "“ erlaubt jedem – sie muss auf bestimmte Personen eingeschränkt sein."
			}
			allow++
		}
	}
	if allow == 0 {
		return false, "Die Access-Anwendung hat keine Richtlinie „Allow“ für bestimmte Personen."
	}
	return true, ""
}

// sshPolicyRestricts: schränkt die Allow-Richtlinie auf bestimmte Personen ein?
func sshPolicyRestricts(p cloudflare.AccessPolicy) bool {
	if len(p.Include) == 0 {
		return false
	}
	broad := func(rules []cloudflare.AccessRule) bool {
		for _, r := range rules {
			for _, k := range r.Kinds() {
				if k == "everyone" || k == "any_valid_service_token" || k == "certificate" {
					return true
				}
			}
		}
		return false
	}
	if broad(p.Include) && len(p.Require) == 0 {
		return false
	}
	return true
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
const sshTokenRightsHint = "Dem API-Token fehlen die Rechte für Cloudflare Access. Im Cloudflare-Dashboard unter " +
	"„Mein Profil › API-Tokens“ (oder „Konto › Konto-API-Tokens“) den Token bearbeiten und ergänzen: " +
	"Konto › Zero Trust › Zugriff: Apps und Richtlinien › Bearbeiten (Edit). Wer Access lieber selbst im Dashboard " +
	"einrichtet, trägt den Namen dieser Anwendung unten ein – dann genügt „Lesen“."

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
		return nil, errors.New("Der Update-Agent ist zu alt für diese Funktion – bitte das PDH aktualisieren.")
	}
	var st sshdState
	if code != 200 || json.Unmarshal(body, &st) != nil {
		return nil, errors.New("Der Update-Agent hat keinen lesbaren sshd-Stand geliefert.")
	}
	return &st, nil
}

// sshAccessFind sucht die Anwendung zum Namen: nach Kennung oder Name (own) bzw. nach dem Namen des PDH.
type sshAccessInfo struct {
	Readable bool   // Access ließ sich lesen
	AuthErr  bool   // dem Token fehlen die Rechte
	Err      string // anderer Fehler
	App      *cloudflare.AccessApp
	Policies []cloudflare.AccessPolicy
	Protects bool
	Reason   string
	Emails   []string
}

func sshAppName(host string) string { return sshAppPrefix + host }

// sshReadAccess liest die Anwendung zum Namen. own: Name oder Kennung einer selbst angelegten Anwendung.
func (h *Handler) sshReadAccess(ctx context.Context, a *cfAccess, host, own string) sshAccessInfo {
	var info sshAccessInfo
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil {
		if errors.Is(err, cloudflare.ErrAuth) {
			info.AuthErr = true
		} else {
			info.Err = err.Error()
		}
		return info
	}
	info.Readable = true
	own = strings.TrimSpace(own)
	var cand *cloudflare.AccessApp
	for i := range apps {
		x := &apps[i]
		switch {
		case own != "" && (x.ID == own || strings.EqualFold(x.Name, own)):
			cand = x
		case own == "" && strings.EqualFold(strings.TrimSuffix(x.Domain, "/"), host):
			if cand == nil || x.Name == sshAppName(host) {
				cand = x
			}
		}
		if own != "" && cand != nil {
			break
		}
	}
	if cand == nil {
		info.Reason = "Es gibt keine Access-Anwendung für diesen Namen."
		if own != "" {
			info.Reason = "Die Access-Anwendung „" + own + "“ gibt es nicht."
		}
		return info
	}
	info.App = cand
	ps, err := a.client.AccessAppPolicies(ctx, a.account, cand.ID)
	if err != nil {
		if errors.Is(err, cloudflare.ErrAuth) {
			info.AuthErr = true
		} else {
			info.Err = err.Error()
		}
		return info
	}
	info.Policies = ps
	info.Protects, info.Reason = sshAccessCheck(cand, ps, host)
	info.Emails = sshPolicyEmails(ps)
	return info
}

// ── Einschalten ─────────────────────────────────────────────────────────────

type sshEnableIn struct {
	Host, Emails, OwnApp, Duration string
	ConfirmUnlimited               bool
}

// sshErrf: Fehler, deren Text der Anwender sehen darf.
func sshErrf(format string, args ...any) error { return fmt.Errorf(format, args...) }

// sshMu: Einschalten, Ausschalten und der Lauf im Hintergrund laufen nie gleichzeitig.
var sshMu sync.Mutex

// sshEnable schaltet den Zugang frei. Bei einem Fehler macht es die schon erledigten Schritte rückgängig.
func (h *Handler) sshEnable(ctx context.Context, byID, byName string, in sshEnableIn) (string, error) {
	sshMu.Lock()
	defer sshMu.Unlock()
	if h.Mirror().On {
		return "", errors.New("Am Spiegel lässt sich nichts schalten – bitte am aktiven Server.")
	}
	if h.maintCluster() {
		return "", errors.New("Im Verbund kommt der SSH-Zugang mit einer späteren Version.")
	}
	if h.MaintLocked() {
		return "", errors.New("Während der Wartung lässt sich nichts schalten.")
	}
	sv := h.sshLoad(ctx)
	if sv.Open() {
		return "", errors.New("Der SSH-Zugang ist schon freigeschaltet. Erst ausschalten, dann neu einstellen.")
	}
	if sv.Dirty() { // Reste eines früheren Versuchs zuerst entfernen
		if errs := h.sshTeardown(ctx, &sv); len(errs) > 0 {
			return "", sshErrf("Reste eines früheren Versuchs ließen sich nicht entfernen: %s", sshJoin(errs))
		}
	}
	dur := strings.TrimSpace(in.Duration)
	if dur == "" {
		dur = sshDefaultDuration
	}
	var d time.Duration
	found := false
	for _, x := range sshDurations {
		if x.Key == dur {
			d, found = x.D, true
		}
	}
	if !found {
		return "", errors.New("Dauer: bitte 1, 8 oder 24 Stunden oder „bis ich ausschalte“ wählen.")
	}
	if dur == sshUnlimited && !in.ConfirmUnlimited {
		return "", errors.New("„Bis ich ausschalte“ braucht die zweite Bestätigung: Haken bei „Ich weiß, dass der Zugang offen bleibt …“ setzen.")
	}

	st, err := h.sshProbe(ctx)
	if err != nil {
		return "", sshErrf("sshd-Stand nicht lesbar: %v", err)
	}
	if !st.Available {
		return "", errors.New(firstNonEmpty(st.Reason, "Der SSH-Dienst lässt sich hier nicht prüfen."))
	}
	if !st.Installed || !st.Active {
		return "", errors.New("Auf diesem Server läuft kein SSH-Dienst (sshd). Installiere ihn selbst, zum Beispiel mit „sudo apt install openssh-server“ – das PDH installiert nichts.")
	}

	a, err := h.sshAccess(ctx)
	if err == nil && a.tunnel == "" {
		err = errors.New("Zuerst oben den Tunnel-Token eintragen und speichern")
	}
	var zone *cloudflare.Zone
	if err == nil {
		zone, err = a.client.ZoneByName(ctx, a.zone)
	}
	if err != nil {
		return "", err
	}
	host, err := sshHostIn(in.Host, zone.Name)
	if err != nil {
		return "", err
	}
	own := strings.TrimSpace(in.OwnApp)
	emails, err := sshParseEmails(in.Emails)
	if err != nil {
		return "", err
	}
	if own == "" && len(emails) == 0 {
		return "", errors.New("Bitte mindestens eine E-Mail-Adresse eintragen, die sich über Cloudflare Access anmelden darf – oder den Namen einer selbst angelegten Access-Anwendung.")
	}

	// Eingaben merken (Name, Adressen, eigene Anwendung); keine Zugangsdaten.
	_ = h.sshSet(ctx, sshKeyHost, host)
	_ = h.sshSet(ctx, sshKeyEmails, strings.Join(emails, ", "))
	_ = h.sshSet(ctx, sshKeyOwnApp, own)

	// Vorprüfung: ist der Name frei?
	cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
	if err != nil {
		return "", err
	}
	for _, x := range cfg.Ingress {
		if cfSameHost(x.Hostname, host) {
			return "", sshErrf("Im Tunnel gibt es für %s schon ein Ziel (%s). Bitte einen anderen Namen wählen oder das Ziel zuerst entfernen.", host, x.Service)
		}
	}
	records, err := a.client.Records(ctx, zone.ID)
	if err != nil {
		return "", err
	}
	var dns *cloudflare.Record
	for i := range records {
		if cfSameHost(records[i].Name, host) && (records[i].Type == "A" || records[i].Type == "AAAA" || records[i].Type == "CNAME") {
			dns = &records[i]
			break
		}
	}
	target := a.tunnel + cfTunnelSuffix
	if dns != nil && !(dns.Type == "CNAME" && cfSameHost(dns.Content, target) && dns.Comment == sshDNSComment) {
		return "", sshErrf("Für %s gibt es schon einen DNS-Eintrag (%s → %s). Bitte einen anderen Namen wählen.", host, dns.Type, dns.Content)
	}

	// Schritt 1: Access-Anwendung (vor allem anderen: nie ein offenes Ziel ohne Schutz).
	fail := func(step string, e error) (string, error) {
		errs := h.sshTeardown(ctx, &sv)
		msg := step + ": " + e.Error()
		if len(errs) > 0 {
			msg += " – beim Zurücknehmen blieb etwas stehen: " + sshJoin(errs) + " (Karte zeigt es, „Ausschalten“ räumt auf)"
			_ = h.sshSet(ctx, sshKeyUntil, h.sshNow().UTC().Format(time.RFC3339)) // gilt als offen, bis alles weg ist
			h.sshRefreshWarn(ctx)
		}
		h.sshLog(ctx, byName, "Freischalten gescheitert ("+step+")")
		return "", errors.New(msg)
	}
	sv.Host = host
	if own != "" {
		info := h.sshReadAccess(ctx, a, host, own)
		switch {
		case info.AuthErr:
			return "", errors.New(sshTokenRightsHint)
		case info.Err != "":
			return "", sshErrf("Access: %s", info.Err)
		case !info.Protects:
			return "", sshErrf("Die Access-Anwendung genügt nicht: %s", info.Reason)
		}
		sv.AppID = info.App.ID
		_ = h.sshSet(ctx, sshKeyAppID, sv.AppID)
		_ = h.sshSet(ctx, sshKeyAppMade, "")
	} else {
		if err := h.sshCreateAccess(ctx, a, &sv, host, emails, d); err != nil {
			return fail("Access-Anwendung", err)
		}
	}
	// Schritt 2: Ziel im Tunnel.
	in2 := cloudflare.Ingress{Hostname: host, Service: "ssh://127.0.0.1:" + strconv.Itoa(st.Port())}
	cfg.Ingress = cfSetIngress(cfg.Ingress, "", in2)
	sv.IngressAdded = true
	_ = h.sshSet(ctx, sshKeyIngress, "1") // vorher merken: ein Abbruch mitten im Schreiben lässt sich aufräumen
	if err := a.client.PutTunnelConfig(ctx, a.account, a.tunnel, cfg); err != nil {
		return fail("Ziel im Tunnel", err)
	}
	// Schritt 3: DNS-Name.
	want := cloudflare.Record{Type: "CNAME", Name: host, Content: target, Proxied: true, TTL: 1, Comment: sshDNSComment}
	sv.DNSAdded = true
	_ = h.sshSet(ctx, sshKeyDNS, "1")
	if dns == nil {
		if _, err := a.client.CreateRecord(ctx, zone.ID, want); err != nil {
			return fail("DNS-Name", err)
		}
	}
	// Schluss: Access noch einmal prüfen, erst dann gilt „offen“.
	info := h.sshReadAccess(ctx, a, host, own)
	if info.Err != "" || info.AuthErr || !info.Protects {
		why := firstNonEmpty(info.Err, info.Reason, "nicht lesbar")
		if info.AuthErr {
			why = "dem Token fehlen die Access-Rechte"
		}
		return fail("Schlussprüfung der Access-Anwendung", errors.New(why))
	}

	until := sshUnlimited
	if d > 0 {
		until = h.sshNow().Add(d).UTC().Format(time.RFC3339)
	}
	_ = h.sshSet(ctx, sshKeyBy, byID)
	_ = h.sshSet(ctx, sshKeyAt, h.sshNow().UTC().Format(time.RFC3339))
	if err := h.sshSet(ctx, sshKeyUntil, until); err != nil {
		return fail("Frist speichern", err)
	}
	h.sshRefreshWarn(ctx)
	text := "SSH-Zugang über Cloudflare freigeschaltet (" + host + ", " + sshDurLabel(dur) + ")"
	h.sshLog(ctx, byName, text)
	h.sshSend(ctx, "**SSH über Cloudflare freigeschaltet** von "+byName+": "+host+", "+sshDurLabel(dur)+". Solange er offen ist, steht eine Warnung in der Statusleiste. Ausschalten: Server-Einstellungen › Cloudflare-Tunnel.")
	return text, nil
}

func sshDurLabel(key string) string {
	for _, x := range sshDurations {
		if x.Key == key {
			if key == sshUnlimited {
				return "unbegrenzt, bis zum Ausschalten"
			}
			return x.Label
		}
	}
	return key
}

// sshHostIn: der Name aus dem Eingabefeld (leer = ssh.<Domain>) als voller Name in der Domain.
func sshHostIn(in, zone string) (string, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		in = "ssh." + zone
	}
	if strings.HasPrefix(in, "*") {
		return "", errors.New("Name: kein Platzhalter („*“) – bitte einen festen Namen wie ssh." + zone)
	}
	host, err := cfFullName(in, zone)
	if err != nil || !cfHostRe.MatchString(host) || host == zone {
		return "", errors.New("Name: bitte einen Namen in der Domain eingeben, z. B. ssh." + zone)
	}
	return host, nil
}

// sshCreateAccess legt die Access-Anwendung des PDH an (eine vorhandene gleichen Namens wird ersetzt) und prüft sie.
func (h *Handler) sshCreateAccess(ctx context.Context, a *cfAccess, sv *sshSaved, host string, emails []string, d time.Duration) error {
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil {
		if errors.Is(err, cloudflare.ErrAuth) {
			return errors.New(sshTokenRightsHint)
		}
		return err
	}
	for _, x := range apps {
		if strings.EqualFold(strings.TrimSuffix(x.Domain, "/"), host) {
			if x.Name != sshAppName(host) {
				return sshErrf("Für %s gibt es schon eine Access-Anwendung „%s“. Trage ihren Namen unten bei „Selbst angelegte Access-Anwendung“ ein oder wähle einen anderen Namen.", host, x.Name)
			}
			if err := a.client.DeleteAccessApp(ctx, a.account, x.ID); err != nil { // Rest eines früheren Laufs
				return err
			}
		}
	}
	app, err := a.client.CreateAccessApp(ctx, a.account, cloudflare.AccessApp{
		Name: sshAppName(host), Domain: host, Type: "self_hosted", SessionDuration: sshSessionFor(d)})
	if err != nil {
		if errors.Is(err, cloudflare.ErrAuth) {
			return errors.New(sshTokenRightsHint)
		}
		return err
	}
	sv.AppID, sv.AppMade = app.ID, true
	_ = h.sshSet(ctx, sshKeyAppID, app.ID)
	_ = h.sshSet(ctx, sshKeyAppMade, "1")
	var inc []cloudflare.AccessRule
	for _, e := range emails {
		inc = append(inc, cloudflare.EmailRule(e))
	}
	if _, err := a.client.CreateAccessPolicy(ctx, a.account, app.ID, cloudflare.AccessPolicy{Name: "PDH: SSH erlaubt", Decision: "allow", Include: inc}); err != nil {
		return err
	}
	ps, err := a.client.AccessAppPolicies(ctx, a.account, app.ID)
	if err != nil {
		return err
	}
	if ok, why := sshAccessCheck(app, ps, host); !ok {
		return errors.New(why)
	}
	return nil
}

func sshJoin(errs []error) string {
	var p []string
	for _, e := range errs {
		p = append(p, e.Error())
	}
	return strings.Join(p, "; ")
}

// ── Ausschalten ─────────────────────────────────────────────────────────────

// sshTeardown nimmt zurück, was das PDH angelegt hat: Ziel im Tunnel, DNS-Name, zuletzt die Access-Anwendung.
// Jeder gelungene Schritt löscht seinen Merker; bleiben Fehler, bleibt der Rest für den nächsten Versuch stehen.
func (h *Handler) sshTeardown(ctx context.Context, sv *sshSaved) []error {
	if !sv.Dirty() {
		return nil
	}
	a, err := h.sshAccess(ctx)
	if err != nil {
		return []error{err}
	}
	var errs []error
	host := sv.Host
	if sv.IngressAdded && a.tunnel != "" {
		cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
		if err == nil {
			var keep []cloudflare.Ingress
			for _, x := range cfg.Ingress {
				if cfSameHost(x.Hostname, host) && strings.HasPrefix(x.Service, "ssh://") {
					continue
				}
				keep = append(keep, x)
			}
			if len(keep) != len(cfg.Ingress) {
				cfg.Ingress = keep
				err = a.client.PutTunnelConfig(ctx, a.account, a.tunnel, cfg)
			}
		}
		if err != nil {
			errs = append(errs, sshErrf("Ziel im Tunnel: %v", err))
		} else {
			sv.IngressAdded = false
			_ = h.sshSet(ctx, sshKeyIngress, "")
		}
	}
	if sv.DNSAdded {
		zone, err := a.client.ZoneByName(ctx, a.zone)
		if err == nil {
			var recs []cloudflare.Record
			if recs, err = a.client.Records(ctx, zone.ID); err == nil {
				for _, r := range recs {
					if r.Type == "CNAME" && cfSameHost(r.Name, host) && r.Comment == sshDNSComment {
						if derr := a.client.DeleteRecord(ctx, zone.ID, r.ID); derr != nil && !errors.Is(derr, cloudflare.ErrNotFound) {
							err = derr
						}
					}
				}
			}
		}
		if err != nil {
			errs = append(errs, sshErrf("DNS-Name: %v", err))
		} else {
			sv.DNSAdded = false
			_ = h.sshSet(ctx, sshKeyDNS, "")
		}
	}
	if sv.AppMade && sv.AppID != "" {
		if len(errs) > 0 {
			// Erst wenn Ziel und Name weg sind, darf der Schutz fallen.
			errs = append(errs, errors.New("Access-Anwendung bleibt stehen, bis Ziel und DNS-Name entfernt sind"))
		} else if err := a.client.DeleteAccessApp(ctx, a.account, sv.AppID); err != nil && !errors.Is(err, cloudflare.ErrNotFound) {
			errs = append(errs, sshErrf("Access-Anwendung: %v", err))
		} else {
			sv.AppMade, sv.AppID = false, ""
			_ = h.sshSet(ctx, sshKeyAppMade, "")
			_ = h.sshSet(ctx, sshKeyAppID, "")
		}
	} else if !sv.AppMade && len(errs) == 0 {
		_ = h.sshSet(ctx, sshKeyAppID, "") // selbst angelegte Anwendung bleibt unangetastet
		sv.AppID = ""
	}
	return errs
}

// sshDisable schaltet den Zugang ab. auto: Frist abgelaufen (Lauf im Hintergrund).
func (h *Handler) sshDisable(ctx context.Context, byName string, auto bool) (string, error) {
	sshMu.Lock()
	defer sshMu.Unlock()
	sv := h.sshLoad(ctx)
	if auto && !sv.Expired(h.sshNow()) { // inzwischen von Hand beendet oder neu freigeschaltet
		return "", nil
	}
	if !sv.Open() && !sv.Dirty() {
		return "Der SSH-Zugang war nicht freigeschaltet.", nil
	}
	errs := h.sshTeardown(ctx, &sv)
	if len(errs) > 0 {
		h.sshLog(ctx, byName, "Ausschalten unvollständig: "+sshJoin(errs))
		h.sshRefreshWarn(ctx)
		if auto {
			h.sshSend(ctx, "**SSH über Cloudflare** ist abgelaufen, ließ sich aber nicht ganz beenden: "+sshJoin(errs)+". Bitte in den Server-Einstellungen › Cloudflare-Tunnel „Ausschalten“ drücken.")
		}
		return "", sshErrf("Der Zugang ließ sich nicht ganz beenden: %s", sshJoin(errs))
	}
	_ = h.sshSet(ctx, sshKeyUntil, "")
	_ = h.sshSet(ctx, sshKeyBy, "")
	_ = h.sshSet(ctx, sshKeyAt, "")
	h.sshRefreshWarn(ctx)
	what := "SSH-Zugang über Cloudflare ausgeschaltet"
	if auto {
		what = "SSH-Zugang über Cloudflare ist abgelaufen und wurde beendet"
	}
	h.sshLog(ctx, byName, what)
	h.sshSend(ctx, "**"+what+"** ("+byName+").")
	return what, nil
}

// ── Warnung, Lauf, Benachrichtigung ────────────────────────────────────────

// sshWarnText: Warnung für die Statusleiste, leer wenn der Zugang zu ist.
func sshWarnText(sv sshSaved, now time.Time) string {
	switch {
	case !sv.Open():
		return ""
	case sv.Unlimited():
		return "SSH über Cloudflare offen ohne Frist – Server-Einstellungen › Cloudflare-Tunnel"
	case sv.Expired(now):
		return "SSH über Cloudflare ist abgelaufen, aber noch nicht beendet – Server-Einstellungen › Cloudflare-Tunnel"
	}
	t := sv.UntilTime().Local()
	day := ""
	if t.YearDay() != now.Local().YearDay() || t.Year() != now.Local().Year() {
		day = t.Format("02.01. ")
	}
	return "SSH über Cloudflare offen bis " + day + t.Format("15:04") + " – Server-Einstellungen › Cloudflare-Tunnel"
}

func (h *Handler) sshWarnGet() string {
	s, _ := h.sshWarn.Load().(string)
	return s
}

// sshRefreshWarn setzt die Warnung aus dem gespeicherten Stand neu.
func (h *Handler) sshRefreshWarn(ctx context.Context) {
	h.sshWarn.Store(sshWarnText(h.sshLoad(ctx), h.sshNow()))
}

// sshRecipients: Administratoren und alle mit dem Recht „SSH-Zugang“ (überall), die die Karte öffnen können.
func (h *Handler) sshRecipients(ctx context.Context) []string {
	if h.sshIDsHook != nil {
		return h.sshIDsHook(ctx)
	}
	if h.db == nil || h.rbac == nil {
		return nil
	}
	ids := append(h.adminIDs(ctx), h.usersWithPerm(ctx, permSSH, "")...)
	var out []string
	for _, id := range uniqueStrings(ids) {
		u, err := h.userByID(ctx, id)
		if err != nil || u == nil {
			continue
		}
		if all, _ := h.rbac.Scope(u.ID, string(u.Role), permSSH); all && h.cfdMayOpenServerConfig(ctx, id) {
			out = append(out, id)
		}
	}
	return out
}

func (h *Handler) sshSend(ctx context.Context, body string) {
	ids := h.sshRecipients(ctx)
	if h.sshNotifyHook != nil {
		h.sshNotifyHook(ctx, ids, body)
		return
	}
	h.systemNotify(ctx, ids, body)
}

// StartSSHWatch: erster Lauf nach 30 s, dann alle 5 Minuten. Beendet abgelaufene Zugänge (auch wenn niemand
// angemeldet ist und nach einem Neustart des PDH) und hält die Warnung der Statusleiste aktuell.
func (h *Handler) StartSSHWatch(ctx context.Context) {
	go func() {
		timer := time.NewTimer(sshWatchFirst)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				h.sshWatchOnce(ctx)
				timer.Reset(sshWatchEvery)
			}
		}
	}()
}

// sshWatchOnce: ein Lauf. Am Spiegel und in der Wartung wird nichts beendet (nur die Warnung gesetzt).
func (h *Handler) sshWatchOnce(ctx context.Context) {
	h.sshRefreshWarn(ctx)
	if h.Mirror().On || h.MaintLocked() {
		return
	}
	sv := h.sshLoad(ctx)
	if !sv.Open() || !sv.Expired(h.sshNow()) {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, sshStepTimeout)
	defer cancel()
	if _, err := h.sshDisable(sctx, "automatisch", true); err != nil {
		componentLog("ssh").Warn().Err(err).Msg("abgelaufenen ssh-zugang nicht beendet")
	}
}

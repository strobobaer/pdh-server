package web

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"pdh/internal/integrations/cloudflare"
	"pdh/pkg/database"
)

// SSH-Zugang über Cloudflare: Ein- und Ausschalten, Lauf im Hintergrund, Warnung und Nachrichten.

// sshEnableTimeout: Frist fürs Anlegen bei Cloudflare (Variable für Tests).
var sshEnableTimeout = 3 * sshStepTimeout

// sshUndoTimeout: Frist fürs Zurücknehmen eines gescheiterten Freischaltens, zählt erst ab dann (Variable für Tests).
var sshUndoTimeout = 2 * sshStepTimeout

// sshMu: Einschalten, Ausschalten und der Lauf im Hintergrund laufen nie gleichzeitig.
// Reihenfolge der Sperren: sshMu vor cfTunnelMu.
var sshMu sync.Mutex

// cfTunnelMu: jedes Lesen-Ändern-Schreiben der Tunnel-Einstellungen (alle Wege im PDH).
var cfTunnelMu sync.Mutex

type sshEnableIn struct {
	Host, Emails, OwnApp, Duration string
	ConfirmUnlimited               bool
	ConfirmCluster                 bool // Verbund: „noch nicht erprobt“ gelesen
	// Verify prüft das erneut eingegebene Kennwort (nötig für neue Adressen und „ohne Frist“).
	Verify func() error
}

// sshNeedsPassword: neue Adressen, eine andere eigene Anwendung oder ein Zugang ohne Frist.
func (h *Handler) sshNeedsPassword(ctx context.Context, emails []string, own, dur string) bool {
	if dur == sshUnlimited || (own != "" && own != h.sshGet(ctx, sshKeyOKOwnApp)) {
		return true
	}
	ok := strings.Split(h.sshGet(ctx, sshKeyOKEmails), ",")
	for _, e := range emails {
		if own == "" && !slices.Contains(ok, e) {
			return true
		}
	}
	return false
}

// sshEnable schaltet den Zugang frei. Bei einem Fehler macht es die schon erledigten Schritte rückgängig.
func (h *Handler) sshEnable(ctx context.Context, byID, byName string, in sshEnableIn) (string, error) {
	sshMu.Lock()
	defer sshMu.Unlock()
	lang := ctxLang(ctx)
	fail := func(s string) (string, error) { return "", errors.New(s) }
	if h.Mirror().On {
		return fail(tr(lang, "Am Spiegel lässt sich nichts schalten – bitte am aktiven Server."))
	}
	st0 := h.sshHAState(ctx)
	sv, err := h.sshLoadE(ctx)
	if err != nil { // nicht lesbar heißt nicht „nichts offen“
		return fail(tr(lang, "Der gespeicherte Stand ließ sich nicht lesen, es wurde nichts freigeschaltet: %s", database.UserError(err).Error()))
	}
	if msg := h.sshEnableCluster(ctx, st0, sv, strings.TrimSpace(in.Duration)); msg != "" {
		return fail(msg)
	}
	if st0.Cluster && !in.ConfirmCluster {
		return fail(tr(lang, "Im Verbund bitte den Haken „Ich weiß, dass das noch nicht erprobt ist …“ setzen."))
	}
	if h.MaintLocked() {
		return fail(tr(lang, "Während der Wartung lässt sich nichts schalten."))
	}
	if sv.Open() && !sv.Pending {
		return fail(tr(lang, "Der SSH-Zugang ist schon freigeschaltet. Erst ausschalten, dann neu einstellen."))
	}
	if sv.Active() { // Reste eines früheren Versuchs zuerst entfernen
		errs := h.sshTeardown(context.WithoutCancel(ctx), &sv)
		if len(errs) == 0 {
			if err := h.sshClearState(context.WithoutCancel(ctx)); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) > 0 {
			return fail(tr(lang, "Reste eines früheren Versuchs ließen sich nicht entfernen: %s", sshJoin(errs)))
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
		return fail(tr(lang, "Dauer: bitte 1, 8 oder 24 Stunden oder „bis ich ausschalte“ wählen."))
	}
	if dur == sshUnlimited && !in.ConfirmUnlimited {
		return fail(tr(lang, "„Bis ich ausschalte“ braucht die zweite Bestätigung: Haken bei „Ja, der Zugang bleibt ohne Frist offen …“ setzen."))
	}

	st, err := h.sshProbe(ctx)
	if err != nil {
		return fail(tr(lang, "sshd-Stand nicht lesbar: %s", err.Error()))
	}
	if !st.Available {
		return fail(sshUnavailableText(lang, st))
	}
	if !st.Installed || !st.Active {
		return fail(tr(lang, "Auf diesem Server läuft kein SSH-Dienst (sshd). Installiere ihn selbst, zum Beispiel mit „sudo apt install openssh-server“ – das PDH installiert nichts."))
	}

	a, err := h.sshAccess(ctx)
	if err == nil && a.tunnel == "" {
		err = errors.New(tr(lang, "Zuerst oben den Tunnel-Token eintragen und speichern"))
	}
	var zone *cloudflare.Zone
	if err == nil {
		zone, err = a.client.ZoneByName(ctx, a.zone)
	}
	if err != nil {
		return "", err
	}
	host, err := sshHostIn(lang, in.Host, zone.Name)
	if err != nil {
		return "", err
	}
	// Ein Name gehört nur einem Zugang: nicht dem für Cloudflare-Geräte und nicht dem des Kennwort-Tresors.
	if err := h.cfGuardRecord(ctx, host, ""); err != nil {
		return "", err
	}
	own := strings.TrimSpace(in.OwnApp)
	if st0.Cluster {
		if msg := sshOwnAppBad(lang, own, host, nil); msg != "" {
			return fail(msg)
		}
	}
	giving := errors.New(tr(lang, "Der Server gibt gerade die Rolle ab, deshalb wird nichts freigeschaltet."))
	emails, err := sshParseEmails(lang, in.Emails)
	if err != nil {
		return "", err
	}
	if own == "" && len(emails) == 0 {
		return fail(tr(lang, "Bitte mindestens eine E-Mail-Adresse eintragen, die sich über Cloudflare Access anmelden darf – oder den Namen einer selbst angelegten Access-Anwendung."))
	}
	if st0.Cluster || h.sshNeedsPassword(ctx, emails, own, dur) { // im Verbund jedes Mal
		if in.Verify == nil {
			return fail(tr(lang, "Neue Adressen, ein Zugang ohne Frist und im Verbund jedes Freischalten brauchen dein Kennwort."))
		}
		if err := in.Verify(); err != nil {
			return "", err
		}
	}

	// Vorprüfung: ist der Name frei?
	cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
	if err != nil {
		return "", err
	}
	if st0.Cluster {
		if msg := sshTargetBad(lang, cfg.Ingress); msg != "" {
			h.sshSoon.Store(true)
			h.sshKick() // ein eigenes räumt der Lauf weg
			return fail(msg)
		}
	}
	if msg := sshIngressTaken(lang, cfg.Ingress, host); msg != "" {
		return fail(msg)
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
		return fail(tr(lang, "Für %s gibt es schon einen DNS-Eintrag (%s → %s). Bitte einen anderen Namen wählen.", host, dns.Type, dns.Content))
	}
	pre := h.sshReadAccess(ctx, a, host, own)
	switch {
	case pre.AuthErr:
		return fail(sshTokenRightsHint(lang))
	case pre.Err != "":
		return fail(tr(lang, "Access: %s", pre.Err))
	case pre.Conflict != "":
		return fail(pre.Conflict)
	case own != "" && !pre.Protects:
		return fail(tr(lang, "Die Access-Anwendung genügt nicht: %s", pre.Reason))
	}

	// Für die zusätzliche Prüfung in cloudflared. Fehlt das Recht, geht es ohne sie weiter (die Karte sagt es).
	team, terr := a.client.AccessTeamName(ctx, a.account)
	if terr != nil {
		componentLog("ssh").Warn().Err(terr).Msg("team-name nicht lesbar, ssh-ziel ohne zusätzliche prüfung")
	}

	if st0.Cluster {
		if msg := firstNonEmpty(sshOwnAppBad(lang, own, host, pre.App), sshOriginCheckBad(lang, terr, nil), h.sshConnectorsBad(ctx, a)); msg != "" {
			return fail(msg)
		}
	}

	if h.sshGiving() {
		return "", giving
	}
	// Ab hier wird geschrieben: vom Aufruf lösen (ein geschlossener Browser darf nichts halb stehen lassen).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sshEnableTimeout)
	defer cancel()
	now := h.sshNow().UTC()
	node, term := "", "" // Verbund: die Freischaltung gilt nur für diesen Server und diese Amtszeit
	if st0.Cluster {
		node, term = st0.Node, strconv.FormatUint(st0.Term, 10)
	}
	ownID := ""
	if own != "" {
		ownID = pre.App.ID
		emails = pre.Emails
	}
	if err := h.sshSetAll(ctx,
		sshKeyHost, host, sshKeyEmails, strings.Join(emails, ", "), sshKeyOwnApp, own,
		sshKeyMadeHost, host, sshKeyMadeZone, zone.Name, sshKeyMadeAccount, a.account, sshKeyMadeTunnel, a.tunnel,
		sshKeyMadeOwnApp, own, sshKeyMadeEmails, strings.Join(emails, ", "), sshKeyAppID, ownID,
		sshKeyBy, byID, sshKeyAt, now.Format(time.RFC3339), sshKeyNode, node, sshKeyTerm, term, sshKeyClosedAt, "",
		sshKeyPending, "1", sshKeyUntil, now.Add(sshPendingFor).Format(time.RFC3339),
	); err != nil {
		sctx, cancel := sshSaveCtx(ctx)
		defer cancel()
		if h.sshClearState(sctx) != nil {
			h.sshSoon.Store(true)
			h.sshKick()
		}
		h.sshRefreshWarn(sctx)
		return fail(tr(lang, "Die Einstellungen ließen sich nicht speichern, bei Cloudflare wurde nichts geändert: %s", err.Error()))
	}

	undo := func(step string, e error) (string, error) {
		// Eigene Frist: Oft ist gerade die des Freischaltens abgelaufen, und dann bliebe alles Angelegte stehen.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sshUndoTimeout)
		defer cancel()
		var errs []error
		sv, lerr := h.sshLoadE(ctx)
		if lerr != nil { // der Merker „abgebrochen“ bleibt: der Lauf räumt später auf
			errs = []error{lerr}
		} else {
			errs = h.sshTeardown(ctx, &sv)
		}
		msg := step + ": " + e.Error()
		if len(errs) == 0 {
			if err := h.sshClearState(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) > 0 { // der Merker „abgebrochen“ bleibt: der Lauf räumt weiter auf
			msg += " – " + tr(lang, "beim Zurücknehmen blieb etwas stehen: %s (die Karte zeigt es, „Ausschalten“ räumt auf)", sshJoin(errs))
		}
		h.sshRefreshWarn(ctx)
		if len(errs) > 0 {
			h.sshSoon.Store(true)
			h.sshKick()
		}
		h.sshLog(ctx, byName, "Freischalten gescheitert ("+step+")")
		return fail(msg)
	}

	// Schritt 1: Access-Anwendung (vor allem anderen: nie ein offenes Ziel ohne Schutz).
	aud := ""
	if own == "" {
		app, err := h.sshCreateAccess(ctx, a, host, emails, d)
		if err != nil {
			return undo(tr(lang, "Access-Anwendung"), err)
		}
		aud = app.AUD
		if st0.Cluster {
			if msg := sshOriginCheckBad(lang, nil, app); msg != "" {
				return undo(tr(lang, "Access-Anwendung"), errors.New(msg))
			}
		}
	} else {
		aud = pre.App.AUD
	}
	// Beginnt inzwischen ein Rollentausch, räumt die Freischaltung selbst auf (pdh-ha wartet nicht auf sie).
	swap := tr(lang, "Rolle im Verbund")
	if h.sshGiving() {
		return undo(swap, giving)
	}
	// Schritt 2: Ziel im Tunnel.
	rule := cloudflare.Ingress{Hostname: host, Service: sshOwnTarget + strconv.Itoa(st.Port()), OriginRequest: cloudflare.AccessOrigin(team, aud)}
	if err := h.sshAddIngress(ctx, a, rule); err != nil {
		return undo(tr(lang, "Ziel im Tunnel"), err)
	}
	if h.sshGiving() {
		return undo(swap, giving)
	}
	// Schritt 3: DNS-Name.
	want := cloudflare.Record{Type: "CNAME", Name: host, Content: target, Proxied: true, TTL: 1, Comment: sshDNSComment}
	if err := h.sshSet(ctx, sshKeyDNS, "1"); err != nil {
		return undo(tr(lang, "DNS-Name"), err)
	}
	if dns == nil {
		if _, err := a.client.CreateRecord(ctx, zone.ID, want); err != nil {
			return undo(tr(lang, "DNS-Name"), err)
		}
	}
	// Schluss: Access noch einmal prüfen, erst dann gilt „offen“.
	info := h.sshReadAccess(ctx, a, host, own)
	if info.Unreadable() || !info.Protects {
		why := firstNonEmpty(info.Err, info.Reason, tr(lang, "nicht lesbar"))
		if info.AuthErr {
			why = tr(lang, "dem Token fehlen die Access-Rechte")
		}
		return undo(tr(lang, "Schlussprüfung der Access-Anwendung"), errors.New(why))
	}

	if st := h.sshHAState(ctx); st.Cluster != st0.Cluster || (st.Cluster && (!st.Sure() || st.Key() != st0.Key())) {
		return undo(swap, errors.New(tr(lang, "der Server ist nicht mehr sicher der aktive")))
	} else if st.Cluster {
		if msg := firstNonEmpty(h.sshClusterBad(ctx, st.St), h.sshConnectorsBad(ctx, a)); msg != "" {
			return undo(swap, errors.New(msg))
		}
	}

	until := sshUnlimited
	if d > 0 {
		until = h.sshNow().Add(d).UTC().Format(time.RFC3339)
	}
	approved := []string{sshKeyOKOwnApp, own}
	if own == "" {
		approved = append(approved, sshKeyOKEmails, strings.Join(emails, ","))
	}
	if err := h.sshSetAll(ctx, append(approved, sshKeyUntil, until, sshKeyPending, "")...); err != nil {
		return undo(tr(lang, "Frist speichern"), err)
	}
	if h.sshGiving() { // zuletzt: Wer danach abgibt, findet „offen“ gespeichert und schließt selbst
		return undo(swap, giving)
	}
	h.sshUnread = 0
	h.sshRefreshWarn(ctx)
	swapNote, swapHint := "", ""
	if st0.Cluster {
		swapNote = " Er endet auch bei jedem Rollentausch."
		swapHint = " " + tr(lang, "Er endet auch bei jedem Rollentausch.")
	}
	h.sshKick() // der wartende Lauf richtet sich nach der neuen Frist
	h.sshLog(ctx, byName, "SSH-Zugang über Cloudflare freigeschaltet ("+host+", "+sshDurLabel(defaultLang, dur)+")")
	h.sshSend(ctx, "**SSH über Cloudflare freigeschaltet** von "+byName+": "+host+", "+sshDurLabel(defaultLang, dur)+"."+swapNote+" Solange er offen ist, steht eine Warnung in der Statusleiste. Ausschalten: Server-Einstellungen › Cloudflare-Tunnel.")
	return tr(lang, "SSH-Zugang über Cloudflare freigeschaltet (%s, %s)", host, sshDurLabel(lang, dur)) + swapHint, nil
}

// sshIngressTaken: Meldung, wenn der Name im Tunnel schon vergeben ist oder eine Platzhalter-Regel ihn abfängt.
func sshIngressTaken(lang string, list []cloudflare.Ingress, host string) string {
	for _, x := range list {
		if x.Hostname != "" && cfSameHost(x.Hostname, host) {
			return tr(lang, "Im Tunnel gibt es für %s schon ein Ziel (%s). Bitte einen anderen Namen wählen oder das Ziel zuerst entfernen.", host, x.Service)
		}
	}
	if x := cfWildcardRule(list, host); x != nil {
		return tr(lang, "Im Tunnel fängt die Regel „%s“ (%s) den Namen %s ab. Bitte zuerst entfernen oder einen anderen Namen wählen.", x.Hostname, x.Service, host)
	}
	return ""
}

func (h *Handler) sshAddIngress(ctx context.Context, a *cfAccess, rule cloudflare.Ingress) error {
	cfTunnelMu.Lock()
	defer cfTunnelMu.Unlock()
	cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
	if err != nil {
		return err
	}
	if msg := sshIngressTaken(ctxLang(ctx), cfg.Ingress, rule.Hostname); msg != "" {
		return errors.New(msg)
	}
	if err := h.sshSet(ctx, sshKeyIngress, "1"); err != nil { // vorher merken: auch ein Abbruch lässt sich aufräumen
		return err
	}
	cfg.Ingress = cfSetIngress(cfg.Ingress, "", rule)
	return a.client.PutTunnelConfig(ctx, a.account, a.tunnel, cfg)
}

// sshHostIn: der Name aus dem Eingabefeld (leer = ssh.<Domain>) als voller Name in der Domain.
func sshHostIn(lang, in, zone string) (string, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		in = "ssh." + zone
	}
	if strings.HasPrefix(in, "*") {
		return "", errors.New(tr(lang, "Name: kein Platzhalter („*“) – bitte einen festen Namen wie ssh.%s", zone))
	}
	host, err := cfFullName(in, zone)
	if err != nil || !cfHostRe.MatchString(host) || host == zone {
		return "", errors.New(tr(lang, "Name: bitte einen Namen in der Domain eingeben, z. B. ssh.%s", zone))
	}
	return host, nil
}

// sshCreateAccess legt die Access-Anwendung des PDH an (eine vorhandene gleichen Namens wird ersetzt) und prüft sie.
func (h *Handler) sshCreateAccess(ctx context.Context, a *cfAccess, host string, emails []string, d time.Duration) (*cloudflare.AccessApp, error) {
	lang := ctxLang(ctx)
	tokenErr := func(err error) error {
		if errors.Is(err, cloudflare.ErrAuth) {
			return errors.New(sshTokenRightsHint(lang))
		}
		return err
	}
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil {
		return nil, tokenErr(err)
	}
	for _, x := range apps {
		if dom, p := sshDomainSplit(x.Domain); dom == host && p == "" {
			if !sshOwnLeftover(x, host) {
				return nil, errors.New(tr(lang, "Für %s gibt es schon eine Access-Anwendung „%s“. Trage ihren Namen unten bei „Eigene Access-Anwendung“ ein oder wähle einen anderen Namen.", host, x.Name))
			}
			if err := a.client.DeleteAccessApp(ctx, a.account, x.ID); err != nil { // Rest eines früheren Laufs
				return nil, err
			}
		}
	}
	if err := h.sshSet(ctx, sshKeyAppMade, "1"); err != nil { // vorher: auch ein Abbruch findet sie am Namen
		return nil, err
	}
	app, err := a.client.CreateAccessApp(ctx, a.account, cloudflare.AccessApp{
		Name: sshAppName(host), Domain: host, Type: "self_hosted", SessionDuration: sshSessionFor(d)})
	if err != nil {
		return nil, tokenErr(err)
	}
	if err := h.sshSet(ctx, sshKeyAppID, app.ID); err != nil {
		return nil, err
	}
	var inc []cloudflare.AccessRule
	for _, e := range emails {
		inc = append(inc, cloudflare.EmailRule(e))
	}
	if _, err := a.client.CreateAccessPolicy(ctx, a.account, app.ID, cloudflare.AccessPolicy{Name: "PDH: SSH erlaubt", Decision: "allow", Include: inc}); err != nil {
		return nil, err
	}
	ps, err := a.client.AccessAppPolicies(ctx, a.account, app.ID)
	if err != nil {
		return nil, err
	}
	if ok, why := sshAccessCheck(lang, app, ps, host); !ok {
		return nil, errors.New(why)
	}
	return app, nil
}

func sshJoin(errs []error) string {
	var p []string
	for _, e := range errs {
		p = append(p, e.Error())
	}
	return strings.Join(p, "; ")
}

// ── Ausschalten ─────────────────────────────────────────────────────────────

// sshTeardown nimmt zurück, was das PDH angelegt hat: Ziel im Tunnel, DNS-Name, zuletzt die
// Access-Anwendung. Es arbeitet nur mit den beim Anlegen gemerkten Werten (nie mit den Eingaben).
// Jeder gelungene und nachgeprüfte Schritt löscht seinen Merker.
func (h *Handler) sshTeardown(ctx context.Context, sv *sshSaved) []error {
	if !sv.Dirty() {
		return nil
	}
	lang := ctxLang(ctx)
	a, err := h.sshAccess(ctx)
	if err != nil {
		return []error{err}
	}
	if sv.MadeHost == "" || sv.MadeAccount == "" {
		return []error{errors.New(tr(lang, "Es ist nicht mehr gespeichert, was angelegt wurde – bitte bei Cloudflare prüfen."))}
	}
	if a.account != sv.MadeAccount {
		return []error{errors.New(tr(lang, "Der Tunnel-Token gehört zu einem anderen Cloudflare-Konto als beim Freischalten. Bitte den früheren Token eintragen und „Ausschalten“."))}
	}
	var errs []error
	step := func(what string, err error) { errs = append(errs, errors.New(what+": "+err.Error())) }
	done := func(flag *bool, key string) {
		if err := h.sshSet(ctx, key, ""); err != nil {
			step(key, err)
			return
		}
		*flag = false
	}
	if sv.IngressAdded {
		if err := h.sshRemoveIngress(ctx, a, *sv); err != nil {
			step(tr(lang, "Ziel im Tunnel"), err)
		} else {
			done(&sv.IngressAdded, sshKeyIngress)
		}
	}
	if sv.DNSAdded {
		if err := h.sshRemoveDNS(ctx, a, *sv); err != nil {
			step(tr(lang, "DNS-Name"), err)
		} else {
			done(&sv.DNSAdded, sshKeyDNS)
		}
	}
	if !sv.AppMade {
		return errs // eine selbst angelegte Anwendung bleibt unangetastet
	}
	if sv.IngressAdded || sv.DNSAdded {
		// Erst wenn Ziel und Name wirklich weg sind, darf der Schutz fallen.
		return append(errs, errors.New(tr(lang, "Access-Anwendung bleibt stehen, bis Ziel und DNS-Name entfernt sind")))
	}
	if err := h.sshRemoveApp(ctx, a, *sv); err != nil {
		step(tr(lang, "Access-Anwendung"), err)
	} else {
		done(&sv.AppMade, sshKeyAppMade)
	}
	return errs
}

// sshOursRule: eine SSH-Regel unter dem Namen, den das PDH angelegt hat.
func sshOursRule(x cloudflare.Ingress, host string) bool {
	return cfSameHost(x.Hostname, host) && cfIsSSHService(x.Service, map[int]bool{22: true})
}

func (h *Handler) sshRemoveIngress(ctx context.Context, a *cfAccess, sv sshSaved) error {
	return cfDropIngress(ctx, a, sv.MadeTunnel, func(x cloudflare.Ingress) bool { return sshOursRule(x, sv.MadeHost) })
}

// cfDropIngress entfernt die eigenen Ziele aus dem Tunnel, in dem sie angelegt wurden, und sieht nach.
func cfDropIngress(ctx context.Context, a *cfAccess, tunnel string, ours func(cloudflare.Ingress) bool) error {
	lang := ctxLang(ctx)
	if a.tunnel != tunnel {
		// Ohne den passenden Tunnel-Token gilt das Ziel nur dann als weg, wenn es den Tunnel nicht mehr gibt.
		if _, err := a.client.TunnelConfig(ctx, a.account, tunnel); errors.Is(err, cloudflare.ErrNotFound) {
			return nil
		}
		if a.tunnel == "" {
			return errors.New(tr(lang, "Der Tunnel-Token fehlt. Bitte wieder eintragen und „Ausschalten“."))
		}
		return errors.New(tr(lang, "Der Tunnel-Token gehört zu einem anderen Tunnel als beim Freischalten. Bitte den früheren Token eintragen und „Ausschalten“."))
	}
	cfTunnelMu.Lock()
	defer cfTunnelMu.Unlock()
	cfg, err := a.client.TunnelConfig(ctx, a.account, tunnel)
	if err != nil {
		return err
	}
	var keep []cloudflare.Ingress
	for _, x := range cfg.Ingress {
		if !ours(x) {
			keep = append(keep, x)
		}
	}
	if len(keep) != len(cfg.Ingress) {
		cfg.Ingress = keep
		if err := a.client.PutTunnelConfig(ctx, a.account, tunnel, cfg); err != nil {
			return err
		}
	}
	after, err := a.client.TunnelConfig(ctx, a.account, tunnel)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(after.Ingress, ours) {
		return errors.New(tr(lang, "das Ziel steht nach dem Entfernen noch da"))
	}
	return nil
}

func (h *Handler) sshRemoveDNS(ctx context.Context, a *cfAccess, sv sshSaved) error {
	target := sv.MadeTunnel + cfTunnelSuffix
	return cfDropDNS(ctx, a, sv.MadeZone, func(r cloudflare.Record) bool {
		return r.Type == "CNAME" && cfSameHost(r.Name, sv.MadeHost) && (r.Comment == sshDNSComment || cfSameHost(r.Content, target))
	})
}

// cfDropDNS entfernt die eigenen DNS-Einträge und sieht nach.
func cfDropDNS(ctx context.Context, a *cfAccess, zoneName string, ours func(cloudflare.Record) bool) error {
	zone, err := a.client.ZoneByName(ctx, zoneName)
	if err != nil {
		return err
	}
	recs, err := a.client.Records(ctx, zone.ID)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if ours(r) {
			if err := a.client.DeleteRecord(ctx, zone.ID, r.ID); err != nil && !errors.Is(err, cloudflare.ErrNotFound) {
				return err
			}
		}
	}
	if recs, err = a.client.Records(ctx, zone.ID); err != nil {
		return err
	}
	if slices.ContainsFunc(recs, ours) {
		return errors.New(tr(ctxLang(ctx), "der Eintrag steht nach dem Entfernen noch da"))
	}
	return nil
}

func (h *Handler) sshRemoveApp(ctx context.Context, a *cfAccess, sv sshSaved) error {
	ids := []string{sv.AppID}
	if sv.AppID == "" { // Abbruch direkt nach dem Anlegen: am Namen suchen
		apps, err := a.client.AccessApps(ctx, sv.MadeAccount)
		if err != nil {
			return err
		}
		ids = nil
		for _, x := range apps {
			if sshOwnLeftover(x, sv.MadeHost) {
				ids = append(ids, x.ID)
			}
		}
	}
	for _, id := range ids {
		if err := a.client.DeleteAccessApp(ctx, sv.MadeAccount, id); err != nil && !errors.Is(err, cloudflare.ErrNotFound) {
			return err
		}
	}
	return nil
}

// sshDisable schaltet den Zugang ab (Knopf „Ausschalten“).
func (h *Handler) sshDisable(ctx context.Context, byName string) (string, error) {
	sshMu.Lock()
	defer sshMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*sshStepTimeout)
	defer cancel()
	if !h.Mirror().On {
		st := h.sshHAState(ctx)
		if sv := h.sshLoad(ctx); sv.Closing != "" && sshSwapDue(st, sv) { // Schließen nach einem Rollentausch jetzt wiederholen
			if err := h.sshCloseForSwap(ctx, st.Key()); err != nil {
				return "", errors.New(tr(ctxLang(ctx), "Der Zugang ließ sich nicht ganz beenden: %s", err.Error()))
			}
			return tr(ctxLang(ctx), "SSH-Zugang über Cloudflare ausgeschaltet."), nil
		}
	}
	return h.sshDisableLocked(ctx, byName, "")
}

// sshDisableLocked (unter sshMu): why ist leer beim Knopf, sonst der Grund des Laufs.
// Gelingt es nicht ganz, wiederholt der Lauf es jede Minute.
func (h *Handler) sshDisableLocked(ctx context.Context, byName, why string) (_ string, err error) {
	defer func() {
		if err != nil {
			h.sshSoon.Store(true)
			if why == "" { // der wartende Lauf stellt sich darauf ein
				h.sshKick()
			}
		}
	}()
	lang := ctxLang(ctx)
	sv, err := h.sshLoadE(ctx)
	if err != nil {
		return "", errors.New(tr(lang, "Der gespeicherte Stand ließ sich nicht lesen, es wurde nichts ausgeschaltet: %s", err.Error()))
	}
	if !sv.Active() {
		return tr(lang, "Der SSH-Zugang war nicht freigeschaltet."), nil
	}
	errs := h.sshTeardown(ctx, &sv)
	if len(errs) == 0 {
		if err := h.sshClearState(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		// Wer „Ausschalten“ gedrückt hat, will den Zugang zu: die Frist gilt als abgelaufen, der Lauf wiederholt.
		if why == "" && sv.Open() {
			if err := h.sshSet(ctx, sshKeyUntil, h.sshNow().UTC().Format(time.RFC3339)); err != nil {
				errs = append(errs, err)
			}
		}
		msg := sshJoin(errs)
		if why == "" {
			h.sshLog(ctx, byName, "Ausschalten unvollständig: "+msg)
		} else if h.sshReportDue("aus", msg) {
			h.sshLog(ctx, byName, "Automatisches Ausschalten ("+why+") unvollständig: "+msg)
			h.sshSend(ctx, "**SSH über Cloudflare** sollte beendet werden ("+why+"), das gelang nicht ganz: "+msg+". Bitte in den Server-Einstellungen › Cloudflare-Tunnel „Ausschalten“ drücken.")
		}
		h.sshRefreshWarn(ctx)
		return "", errors.New(tr(lang, "Der Zugang ließ sich nicht ganz beenden: %s", msg))
	}
	delete(h.sshRep, "aus")
	h.sshUnread = 0
	h.sshRefreshWarn(ctx)
	if h.Mirror().On {
		return tr(lang, "Bei Cloudflare entfernt. Am Spiegel lässt sich nichts speichern – der aktive Server bringt seinen Stand beim nächsten Lauf in Ordnung."), nil
	}
	what := "SSH-Zugang über Cloudflare ausgeschaltet"
	if why != "" {
		what = "SSH-Zugang über Cloudflare automatisch beendet (" + why + ")"
	}
	h.sshLog(ctx, byName, what)
	h.sshSend(ctx, "**"+what+"** ("+byName+").")
	return tr(lang, "SSH-Zugang über Cloudflare ausgeschaltet."), nil
}

// sshReportDue: nur bei geändertem Fehlertext oder höchstens stündlich protokollieren und melden.
func (h *Handler) sshReportDue(key, text string) bool {
	last, ok := h.sshRep[key]
	now := h.sshNow()
	if ok && last.Text == text && now.Sub(last.At) < sshReportEvery {
		return false
	}
	if h.sshRep == nil {
		h.sshRep = map[string]sshReport{}
	}
	h.sshRep[key] = sshReport{Text: text, At: now}
	return true
}

// ── Warnung, Lauf, Benachrichtigung ────────────────────────────────────────

// sshWarnText: Warnung für die Statusleiste, leer wenn nichts offen ist.
func sshWarnText(lang string, sv sshSaved, foreign []string, now time.Time) string {
	var out []string
	switch {
	case sv.Closing != "":
		out = append(out, tr(lang, "SSH über Cloudflare wird noch geschlossen (%s) – Server-Einstellungen › Cloudflare-Tunnel", sshWhyText(lang, sshCloseWhy(sv, false))))
	case sv.Leftover():
		out = append(out, tr(lang, "SSH über Cloudflare: Reste eines Freischaltens – Server-Einstellungen › Cloudflare-Tunnel"))
	case !sv.Open():
	case sv.Unlimited():
		out = append(out, tr(lang, "SSH über Cloudflare offen ohne Frist – Server-Einstellungen › Cloudflare-Tunnel"))
	case sv.Expired(now):
		out = append(out, tr(lang, "SSH über Cloudflare ist abgelaufen, aber noch nicht beendet – Server-Einstellungen › Cloudflare-Tunnel"))
	default:
		t := sv.UntilTime().Local()
		day := ""
		if t.YearDay() != now.Local().YearDay() || t.Year() != now.Local().Year() {
			day = t.Format("02.01. ")
		}
		out = append(out, tr(lang, "SSH über Cloudflare offen bis %s – Server-Einstellungen › Cloudflare-Tunnel", day+t.Format("15:04")))
	}
	if sv.Rest != "" {
		out = append(out, tr(lang, "SSH über Cloudflare: Unklares für %s – bitte im Cloudflare-Konto prüfen", sv.Rest))
	}
	if len(foreign) > 0 {
		out = append(out, tr(lang, "SSH-Ziel im Tunnel ohne Cloudflare Access: %s", strings.Join(foreign, ", ")))
	}
	return strings.Join(out, " · ")
}

func (h *Handler) sshForeignGet() []string {
	f, _ := h.sshForeign.Load().([]string)
	return f
}

// sshWarnIn: die Warnung in der Sprache.
func (h *Handler) sshWarnIn(lang string) string {
	sv, _ := h.sshWarn.Load().(sshSaved)
	return sshWarnText(lang, sv, h.sshForeignGet(), h.sshNow())
}

func (h *Handler) sshWarnGet() string { return h.sshWarnIn(defaultLang) }

// sshRefreshWarn setzt die Warnung aus dem gespeicherten Stand neu. Ist er nicht lesbar, bleibt der letzte bekannte stehen
// (sonst verschwänden Warnung und Frist), und der nächste Lauf kommt bald.
func (h *Handler) sshRefreshWarn(ctx context.Context) {
	if sv, err := h.sshLoadE(ctx); err == nil {
		h.sshWarn.Store(sv)
	} else {
		h.sshSoon.Store(true)
	}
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

func (h *Handler) sshKickChan() chan struct{} {
	h.sshKickOnce.Do(func() { h.sshKickCh = make(chan struct{}, 1) })
	return h.sshKickCh
}

// sshKick stößt den Lauf an, ohne auf ihn zu warten.
func (h *Handler) sshKick() {
	select {
	case h.sshKickChan() <- struct{}{}:
	default:
	}
}

// StartSSHWatch: erster Lauf nach 30 s (im Verbund sofort), dann alle 5 Minuten – solange nach einem Rollentausch noch
// etwas zu schließen oder im Verbund etwas unklar ist, jede Minute –, genau zum Ende der Frist und auf Anstoß. Beendet abgelaufene, ungeschützte
// und abgebrochene Zugänge (auch wenn niemand angemeldet ist und nach einem Neustart des PDH).
func (h *Handler) StartSSHWatch(ctx context.Context) {
	h.sshRefreshWarn(ctx)
	kick := h.sshKickChan()
	first := sshWatchFirst
	if h.maintCluster() {
		first = 0 // nach einer Übernahme startet das PDH neu: gleich schließen
	}
	go func() {
		timer := time.NewTimer(first)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			case <-kick:
			}
			h.sshWatchOnce(ctx)
			timer.Reset(h.sshWatchWait())
		}
	}()
}

// sshWatchOnce: ein Lauf. Am Spiegel wird nichts geändert (nur die Warnung gesetzt); Schließen ist auch in der
// Wartung erlaubt.
func (h *Handler) sshWatchOnce(ctx context.Context) {
	sshMu.Lock()
	defer sshMu.Unlock()
	sv, lerr := h.sshLoadE(ctx)
	if lerr == nil {
		h.sshWarn.Store(sv)
		h.sshLoadUnread = 0
	}
	if h.Mirror().On {
		h.sshSoon.Store(true) // nach einer Übernahme nicht erst nach fünf Minuten nachsehen
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*sshStepTimeout)
	defer cancel()
	if lerr != nil { // nicht lesbar heißt nicht „nichts offen“: letzten Stand behalten, bald wieder
		h.sshSoon.Store(true)
		h.sshLoadUnread++
		if h.sshReportDue("stand", lerr.Error()) {
			componentLog("ssh").Warn().Err(lerr).Msg("gespeicherter stand des ssh-zugangs nicht lesbar")
		}
		h.sshCloseBlind(ctx)
		return
	}
	why := ""
	st := h.sshHAState(ctx)
	cluster, unread := st.Cluster, st.Unread
	// Ein kurz nicht lesbarer Stand (pdh-ha startet neu, z. B. beim PDH-Update) beendet den Zugang nicht sofort.
	if unread == "" {
		h.sshHAUnread = 0
	} else {
		h.sshHAUnread++
	}
	// Verbund: solange die Rolle nicht sicher bekannt oder noch etwas zu schließen ist, bald wieder nachsehen.
	h.sshSoon.Store(cluster && !st.Sure())
	if sshSwapDue(st, sv) {
		err := h.sshCloseForSwap(ctx, st.Key())
		if err != nil {
			if h.sshReportDue("lauf", err.Error()) {
				componentLog("ssh").Warn().Err(err).Msg("ssh-zugang nach rollentausch nicht geschlossen")
			}
		} else {
			delete(h.sshRep, "lauf")
		}
		if err != nil {
			h.sshSoon.Store(true)
		}
		h.sshScanForeign(ctx)
		return
	}
	switch {
	case !sv.Active():
	case sv.Leftover():
		why = "abgebrochenes Freischalten"
	case h.sshBlindShut: // sshCloseBlind hat Ziel und Name schon entfernt: Rest und Vermerk nachziehen
		why = "gespeicherter Stand war nicht lesbar"
	case cluster && unread == "" && !st.Sure():
		why = "dieser Server ist nicht mehr sicher der aktive im Verbund"
	case cluster && unread == "" && sshRival(st.St):
		why = "auch der andere Server meldet sich als aktiv"
	case sv.Expired(h.sshNow()):
		why = "Frist abgelaufen"
	case cluster && sshOverLimit(sv, h.sshNow()):
		why = "im Verbund höchstens 24 Stunden"
	case h.sshHAUnread >= sshUnreadMax:
		why = "Stand des Ausfallschutzes wiederholt nicht lesbar"
	default:
		why = h.sshRecheck(ctx, sv)
	}
	if why != "" {
		if _, err := h.sshDisableLocked(ctx, "automatisch", why); err != nil {
			componentLog("ssh").Warn().Err(err).Msg("ssh-zugang nicht beendet")
		} else {
			h.sshBlindShut = false
		}
	} else {
		h.sshBlindShut = false
	}
	h.sshScanBad.Store("")
	h.sshRestRecheck(ctx, st)
	// Nur ein gelungener Blick in den Tunnel ohne SSH-Ziel erspart die Suche.
	if here, err := h.sshScanForeign(ctx); st.Sure() && (here || err != nil) {
		h.sshOrphans(ctx)
	}
}

// sshRecheck prüft bei offenem Zugang Access erneut. Antwort: Grund zum Schließen oder "".
func (h *Handler) sshRecheck(ctx context.Context, sv sshSaved) string {
	a, err := h.sshAccess(ctx)
	var info sshAccessInfo
	if err == nil {
		if a.account != sv.MadeAccount {
			err = errors.New("anderes Cloudflare-Konto")
		} else {
			info = h.sshReadAccess(ctx, a, sv.MadeHost, sv.MadeOwnApp)
		}
	}
	// Ein eindeutiger Befund schließt sofort, auch wenn sich der andere gerade nicht lesen lässt.
	if err == nil && !info.Unreadable() && !info.Protects {
		return "Cloudflare Access schützt nicht mehr: " + info.Reason
	}
	unclear := ""
	if err == nil && sv.Node != "" { // Verbund: Am Tunnel darf nur dieser Server hängen
		switch st, msg := h.sshConnectors(ctx, a, sv.MadeAccount, sv.MadeTunnel); st {
		case sshConnLost:
			return "am Tunnel hängt nicht nur dieser Server: " + msg
		case sshConnUnclear:
			unclear = msg
		}
	}
	if err != nil || info.Unreadable() || unclear != "" {
		h.sshUnread++
		msg := firstNonEmpty(info.Err, unclear)
		if err != nil {
			msg = err.Error()
		}
		if h.sshUnread >= sshUnreadMax {
			if err == nil && !info.Unreadable() {
				return "wiederholt nicht sicher, dass nur dieser Server am Tunnel hängt: " + msg
			}
			return "Cloudflare ist wiederholt nicht lesbar"
		}
		if sv.Node != "" {
			h.sshSoon.Store(true)
		}
		if h.sshReportDue("lesen", msg) {
			componentLog("ssh").Warn().Str("grund", msg).Msg("ssh-zugang bei cloudflare nicht sicher prüfbar")
		}
		return ""
	}
	h.sshUnread = 0
	return ""
}

// sshForeignRules: SSH-Ziele im Tunnel, die nicht zum offenen Zugang gehören und nicht durch Access geschützt sind.
func (h *Handler) sshForeignRules(ctx context.Context, a *cfAccess, list []cloudflare.Ingress) []string {
	ports := h.sshPorts(ctx)
	managed := h.sshManagedHost(ctx)
	var out []string
	for _, x := range list {
		if x.Hostname == "" || !cfIsSSHService(x.Service, ports) || (managed != "" && cfSameHost(x.Hostname, managed)) {
			continue
		}
		if info := h.sshReadAccess(ctx, a, strings.ToLower(x.Hostname), ""); info.Unreadable() || !info.Protects {
			out = append(out, x.Hostname)
		}
	}
	return out
}

// sshScanForeign (unter sshMu) merkt fremde, ungeschützte SSH-Ziele für die Statusleiste und meldet Änderungen.
// here: Im Tunnel steht ein Ziel zum SSH-Dienst dieses Rechners, wie das PDH es schreibt. Mit err ist das offen.
func (h *Handler) sshScanForeign(ctx context.Context) (here bool, err error) {
	a, err := h.sshAccess(ctx)
	var missing cfNotSetUp
	switch {
	case errors.As(err, &missing) || err == nil && a.tunnel == "":
		return false, h.cfSettingsErr(ctx) // nicht eingetragen – oder nur nicht lesbar?
	case err != nil:
		return false, err
	}
	cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
	if err != nil {
		return false, err
	}
	found := h.sshForeignRules(ctx, a, cfg.Ingress)
	old := h.sshForeignGet()
	h.sshForeign.Store(found)
	if len(found) > 0 && !slices.Equal(found, old) {
		msg := "Im Cloudflare-Tunnel gibt es SSH-Ziele ohne Cloudflare Access: " + strings.Join(found, ", ")
		componentLog("ssh").Warn().Msg(msg)
		h.sshSend(ctx, "**Achtung:** "+msg+". Bitte in den Server-Einstellungen › Cloudflare-Tunnel entfernen.")
	}
	return slices.ContainsFunc(cfg.Ingress, func(x cloudflare.Ingress) bool { return strings.HasPrefix(x.Service, sshOwnTarget) }), nil
}

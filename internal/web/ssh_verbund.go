package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/core/sshnode"
	"pdh/internal/ha"
	"pdh/internal/integrations/cloudflare"
)

// SSH im Verbund (Entwurf 2026-12-28-ssh-verbund-design.md, Etappe 3): Der SSH-Zugang über Cloudflare schließt bei jedem
// Rollentausch. Eine Freischaltung ist an Server und Amtszeit gebunden; nach jeder Übernahme sieht der neue aktive Server
// zusätzlich bei Cloudflare nach (die Datenbank kann beim Ausfall eine Freischaltung nicht mehr gekannt haben) und entfernt,
// was das PDH angelegt hat. Hintergrundläufe schließen nur, sie öffnen und legen nie etwas an.
// Antwortet Cloudflare nicht, gilt „wird noch geschlossen“ – nie „offen“ –, der Lauf wiederholt jede Minute, und bis zum
// Erfolg gibt es kein neues Freischalten. Der Rollentausch selbst wartet darauf höchstens die Frist von pdh-ha.

const (
	sshKeyNode       = "ssh.cf.node"          // Server der Freischaltung
	sshKeyTerm       = "ssh.cf.term"          // Amtszeit der Freischaltung
	sshKeyClosing    = "ssh.cf.closing_since" // RFC 3339: Schließen steht noch aus
	sshKeyClosingWhy = "ssh.cf.closing_why"   // … aus diesem Grund (sshWhy…)
	sshKeyClosedAt   = "ssh.cf.closed_at"     // RFC 3339: zuletzt vom PDH geschlossen
	sshKeyClosedWhy  = "ssh.cf.closed_why"    // … aus diesem Grund
	sshKeySwept      = "ssh.cf.swept"         // „Server:Amtszeit“, für die bei Cloudflare nachgesehen ist
	sshKeyRest       = "ssh.cf.rest"          // Namen mit unklaren Resten bei Cloudflare (nur gemeldet)
	sshWatchClosing  = time.Minute
	sshHookBudget    = 7 * time.Second // ein Aufruf von pdh-ha (dessen Frist: 8 bzw. 10 s)
	sshGiveBlock     = 2 * time.Minute // nach „gebe gleich ab“ so lange nicht freischalten

	// Gründe, so gespeichert; der Text dazu kommt aus sshWhyText.
	sshWhySwap    = "tausch"
	sshWhyBefore  = "vorher"    // vor dem Einrichten des Verbunds geöffnet
	sshWhyUnknown = "unbekannt" // bei Cloudflare gefunden, im PDH nicht als offen vermerkt
)

// sshWhyText: der Grund zum Lesen. Ältere Stände haben keinen gespeichert, damals gab es nur den Rollentausch.
func sshWhyText(lang, why string) string {
	switch why {
	case sshWhyBefore:
		return tr(lang, "vor dem Einrichten des Verbunds geöffnet")
	case sshWhyUnknown:
		return tr(lang, "im PDH nicht als offen vermerkt")
	}
	return tr(lang, "Rollentausch")
}

// sshCloseWhy: warum geschlossen wird. Ein schon gemerkter Grund bleibt über alle Wiederholungen. swap: Anlass ist die
// Übernahme dieses Servers.
func sshCloseWhy(sv sshSaved, swap bool) string {
	switch {
	case sv.Closing != "" && sv.ClosingWhy != "":
		return sv.ClosingWhy
	case sv.Active() && sv.Open() && sv.Binding() == "":
		return sshWhyBefore
	case swap || sv.Active() || sv.Closing != "":
		return sshWhySwap
	}
	return sshWhyUnknown
}

// sshClosedText: „geschlossen am … wegen …“ für Karte und Widget, "" solange etwas offen ist, noch geschlossen wird oder
// Unklares stehen blieb.
func (h *Handler) sshClosedText(ctx context.Context, lang string, sv sshSaved) string {
	at := sshShowTime(h.sshGet(ctx, sshKeyClosedAt), "02.01.2006 15:04")
	if at == "" || sv.Active() || sv.Closing != "" || sv.Rest != "" {
		return ""
	}
	if why := h.sshGet(ctx, sshKeyClosedWhy); why != "" && why != sshWhySwap {
		return tr(lang, "SSH-Zugang vom PDH geschlossen am %s (%s).", at, sshWhyText(lang, why))
	}
	return tr(lang, "SSH-Zugang geschlossen wegen Rollentausch am %s.", at)
}

// sshHA: Stand des Ausfallschutzes für den SSH-Zugang.
type sshHA struct {
	Cluster bool
	Unread  string // Verbund nur vorsorglich: warum der Stand nicht lesbar ist
	Node    string
	Term    uint64
	Role    ha.Role
	St      haStatus
}

// Key: Server und Amtszeit; "" = unbekannt.
func (s sshHA) Key() string {
	if s.Node == "" || s.Term == 0 {
		return ""
	}
	return s.Node + ":" + strconv.FormatUint(s.Term, 10)
}

// Sure: dieser Server ist sicher aktiv, Server und Amtszeit sind bekannt.
func (s sshHA) Sure() bool {
	return s.Cluster && s.Unread == "" && s.Role == ha.Active && s.Key() != ""
}

// Binding: Server und Amtszeit der Freischaltung.
func (s sshSaved) Binding() string {
	if s.Node == "" || s.Term == "" {
		return ""
	}
	return s.Node + ":" + s.Term
}

// sshHAState liest den Stand (siehe sshCluster).
func (h *Handler) sshHAState(ctx context.Context) sshHA {
	if !h.maintCluster() {
		return sshHA{}
	}
	lang := ctxLang(ctx)
	ctx, cancel := context.WithTimeout(ctx, haTimeout)
	defer cancel()
	st, err := h.netHAState(ctx)
	out := sshHA{Cluster: true, St: st, Node: st.Self.ID, Term: st.Self.Term, Role: ha.Role(st.Self.Role)}
	switch {
	case errors.Is(err, errNetNoHA):
		out.Unread = tr(lang, "der Dienst pdh-ha läuft nicht")
	case err != nil:
		out.Unread = err.Error()
	case st.Error != "":
		out.Unread = st.Error
	case st.Mode == "":
		out.Unread = tr(lang, "keine Betriebsart gemeldet")
	default:
		out.Cluster = st.Mode != string(ha.Single)
	}
	return out
}

// sshEnableCluster: Regeln fürs Freischalten im Verbund; "" = erlaubt (weitere stehen in ssh_cluster_open.go).
func (h *Handler) sshEnableCluster(ctx context.Context, st sshHA, sv sshSaved, dur string) string {
	lang := ctxLang(ctx)
	switch {
	case st.Unread != "":
		return sshClusterUnreadText(lang, st.Unread)
	case !st.Cluster && sv.Closing == "":
		return ""
	case !st.Cluster:
		return tr(lang, "Ein früherer SSH-Zugang wird noch geschlossen. Freischalten geht erst danach wieder.")
	case !st.Sure():
		return tr(lang, "Dieser Server ist nicht sicher der aktive im Verbund, deshalb wird nichts freigeschaltet.")
	case sv.Closing != "":
		return tr(lang, "Ein früherer SSH-Zugang wird noch geschlossen. Freischalten geht erst danach wieder.")
	case h.sshGet(ctx, sshKeySwept) != st.Key():
		return tr(lang, "Seit dem Rollentausch hat das PDH bei Cloudflare noch nicht nachgesehen. Freischalten geht erst danach wieder.")
	case h.sshGiving():
		return tr(lang, "Der Server gibt gerade die Rolle ab, deshalb wird nichts freigeschaltet.")
	case dur == sshUnlimited:
		return tr(lang, "Im Verbund bleibt der Zugang höchstens 24 Stunden offen.")
	}
	return h.sshClusterBad(ctx, st.St)
}

// sshGiving: pdh-ha gibt gerade ab. Ohne sshMu, damit auch eine laufende Freischaltung es sieht.
func (h *Handler) sshGiving() bool { return h.sshNow().UnixNano() < h.sshGiveUntil.Load() }

// ── Schließen ───────────────────────────────────────────────────────────────

// sshSwapDue (aktiver Server im Verbund): Für diese Amtszeit ist noch nicht geschlossen bzw. nachgesehen, oder die
// Freischaltung gehört zu einem anderen Server oder einer anderen Amtszeit.
func (h *Handler) sshSwapDue(ctx context.Context, st sshHA, sv sshSaved) bool {
	if !st.Cluster { // Verbund inzwischen aufgelöst: Ausstehendes trotzdem zu Ende bringen
		return sv.Closing != ""
	}
	return st.Sure() && (sv.Closing != "" || h.sshGet(ctx, sshKeySwept) != st.Key() || (sv.Active() && sv.Binding() != st.Key()))
}

// sshSaveWait: Frist je Speichern (Variable für Tests).
var sshSaveWait = 10 * time.Second

// sshSaveCtx: Kontext zum Speichern. Er zählt erst ab jetzt und gilt auch, wenn die Frist für Cloudflare schon um ist.
func sshSaveCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), sshSaveWait)
}

// sshCloseForSwap (unter sshMu) schließt den Zugang wegen eines Rollentauschs und sieht bei Cloudflare nach.
// key: „Server:Amtszeit“, für die danach nichts mehr offen ist; "" = vor dem Abgeben (der Nachfolger sieht selbst nach).
func (h *Handler) sshCloseForSwap(ctx context.Context, key string) error {
	sctx, cancel := sshSaveCtx(ctx)
	defer func() { cancel() }()
	sv, err := h.sshLoadE(sctx)
	if err != nil {
		return err
	}
	open, by := sv.Active(), sv.By
	code := sshCloseWhy(sv, key != "")
	why := sshWhyText(defaultLang, code)
	now := h.sshNow().UTC().Format(time.RFC3339)
	if open && sv.Closing == "" { // zuerst merken: ab jetzt heißt es „wird noch geschlossen“
		if err := h.sshSetAll(sctx, sshKeyClosingWhy, code, sshKeyClosing, now); err != nil {
			return err
		}
		h.sshRefreshWarn(sctx)
	}
	errs := h.sshTeardown(ctx, &sv)
	found, left := false, "" // left: Namen, von denen nur ein Teil belegt und entfernt ist
	if len(errs) == 0 {
		var serr error
		if found, left, serr = h.sshSweep(ctx, code); serr != nil {
			errs = append(errs, serr)
		}
	}
	cancel() // Cloudflare kann länger gebraucht haben als die Frist zum Speichern
	sctx, cancel = sshSaveCtx(ctx)
	if len(errs) == 0 {
		if open || found {
			err = h.sshClearState(sctx)
		}
		if err == nil {
			err = h.sshSetAll(sctx, sshKeyClosing, "", sshKeyClosingWhy, "", sshKeySwept, firstNonEmpty(key, h.sshGet(sctx, sshKeySwept)))
		}
		if err == nil && (open || found && left == "") {
			err = h.sshSetAll(sctx, sshKeyClosedWhy, code, sshKeyClosedAt, now)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		msg := sshJoin(errs)
		// Ohne bekannten Zugang nur dort warnen, wo der SSH-Zugang je benutzt wurde.
		if !open && sv.Closing == "" && sv.Host != "" {
			_ = h.sshSetAll(sctx, sshKeyClosingWhy, code, sshKeyClosing, now)
		}
		h.sshRefreshWarn(sctx)
		if (open || sv.Host != "") && h.sshReportDue("tausch", msg) {
			h.sshLog(sctx, "automatisch", "Schließen steht noch aus ("+why+"): "+msg)
			h.sshSendTo(sctx, by, "**SSH über Cloudflare wird noch geschlossen** ("+why+"): "+msg+". Das PDH versucht es jede Minute erneut; bis dahin lässt sich nichts freischalten. Von Hand geht es im Cloudflare-Konto: das SSH-Ziel im Tunnel und den DNS-Eintrag mit dem Vermerk „"+sshDNSComment+"“ löschen.")
		}
		return errors.New(msg)
	}
	delete(h.sshRep, "tausch")
	h.sshUnread = 0
	h.sshRefreshWarn(sctx)
	if open || found {
		what := "SSH-Zugang über Cloudflare automatisch beendet (" + why + ")"
		switch {
		case open && left != "":
			what += "; bei Cloudflare nur teilweise entfernt: " + left
		case open:
		case left != "":
			what = "SSH-Zugang über Cloudflare nur teilweise entfernt (" + left + ")"
		case code == sshWhyUnknown:
			what = "SSH-Zugang über Cloudflare bei Cloudflare gefunden und entfernt (im PDH war er nicht als offen vermerkt)"
		default:
			what = "SSH-Zugang über Cloudflare nach dem Rollentausch bei Cloudflare gefunden und entfernt"
		}
		h.sshLog(sctx, "automatisch", what)
		if left != "" {
			h.sshSendTo(sctx, by, "**"+what+"**: Entfernt ist nur, was sicher vom PDH stammt. Der Rest steht noch bei Cloudflare, und der Zugang kann darüber weiter offen sein"+sshWildHint+". Bitte sofort im Cloudflare-Konto prüfen und von Hand entfernen.")
			return nil
		}
		h.sshSendTo(sctx, by, "**"+what+"**. Wer ihn weiter braucht, schaltet ihn neu frei (Server-Einstellungen › Cloudflare-Tunnel).")
	}
	return nil
}

// sshSendTo: Nachricht an die Berechtigten und an die Person, die freigeschaltet hatte.
func (h *Handler) sshSendTo(ctx context.Context, by, body string) {
	ids := h.sshRecipients(ctx)
	if by != "" {
		ids = uniqueStrings(append(ids, by))
	}
	if h.sshNotifyHook != nil {
		h.sshNotifyHook(ctx, ids, body)
		return
	}
	h.systemNotify(ctx, ids, body)
}

// cfLookAround liest DNS-Einträge und Tunnel-Ziele, um nach Eigenem zu sehen. a = nil: Cloudflare ist nicht eingerichtet, es
// gibt nichts zu tun.
func (h *Handler) cfLookAround(ctx context.Context) (a *cfAccess, zone *cloudflare.Zone, recs []cloudflare.Record, cfg *cloudflare.TunnelConfig, err error) {
	a, err = h.sshAccess(ctx)
	var missing cfNotSetUp
	switch {
	case errors.As(err, &missing) || err == nil && a.tunnel == "":
		return nil, nil, nil, nil, h.cfSettingsErr(ctx) // nicht eingetragen – oder nur nicht lesbar?
	case err != nil:
		return nil, nil, nil, nil, err
	}
	if zone, err = a.client.ZoneByName(ctx, a.zone); err != nil {
		return nil, nil, nil, nil, err
	}
	if recs, err = a.client.Records(ctx, zone.ID); err != nil {
		return nil, nil, nil, nil, err
	}
	if cfg, err = a.client.TunnelConfig(ctx, a.account, a.tunnel); err != nil {
		return nil, nil, nil, nil, err
	}
	return a, zone, recs, cfg, nil
}

// sshScan sieht bei Cloudflare nach Zugängen des PDH in diesem Tunnel. own nennt je Name nur, was belegt vom PDH stammt:
// den DNS-Eintrag mit dem Vermerk „PDH: SSH“ auf diesen Tunnel (ohne weiteren Eintrag und ohne anderes Ziel zum Namen);
// das Ziel ssh://127.0.0.1 und die Access-Anwendung nur zusammen, wenn das Ziel die Kennung (AUD) der Anwendung „PDH: SSH
// <Name>“ trägt, wie das PDH es schreibt. rest: Namen, bei denen etwas nicht Belegtes übrig bleibt, auch ein bloßes
// SSH-Ziel an diesen Rechner; das wird nur gemeldet. Namen eines anderen Tunnels (zweites PDH derselben Domain) zählen
// nicht. Ohne eingerichtetes Cloudflare gibt es nichts zu tun.
func (h *Handler) sshScan(ctx context.Context) (own []sshSaved, rest []string, err error) {
	a, zone, recs, cfg, err := h.cfLookAround(ctx)
	if err != nil || a == nil {
		return nil, nil, err
	}
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil && !errors.Is(err, cloudflare.ErrAuth) {
		return nil, nil, err
	} // Ohne Access-Rechte zählen Ziel und DNS-Name: Sind sie weg, führt kein Weg mehr zum Server.
	target := a.tunnel + cfTunnelSuffix
	type seen struct {
		mark, bare, away, far bool
		apps                  []cloudflare.AccessApp
		rules                 []cloudflare.Ingress
	}
	hosts := map[string]*seen{}
	at := func(host string) *seen {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if hosts[host] == nil {
			hosts[host] = &seen{}
		}
		return hosts[host]
	}
	for _, r := range recs {
		if r.Type != "A" && r.Type != "AAAA" && r.Type != "CNAME" {
			continue
		}
		s := at(r.Name)
		switch {
		case r.Type != "CNAME" || !cfSameHost(r.Content, target):
			s.away = true
		case r.Comment == sshDNSComment:
			s.mark = true
		default:
			s.bare = true
		}
	}
	for _, x := range apps {
		// Zum Konto können weitere Domains gehören (mit einem eigenen PDH): Nur Namen dieser Domain zählen.
		if host, p := sshDomainSplit(x.Domain); p == "" && strings.HasSuffix(host, "."+strings.ToLower(zone.Name)) && sshOwnLeftover(x, host) {
			at(host).apps = append(at(host).apps, x)
		}
	}
	for _, x := range cfg.Ingress {
		if x.Hostname == "" {
			continue
		}
		if strings.HasPrefix(x.Service, "ssh://127.0.0.1:") {
			at(x.Hostname).rules = append(at(x.Hostname).rules, x)
		} else {
			at(x.Hostname).far = true
		}
	}
	for host, s := range hosts {
		if s.mark && !s.bare && !s.away && !s.far {
			sv := sshSaved{MadeHost: host, MadeZone: a.zone, MadeAccount: a.account, MadeTunnel: a.tunnel, DNSAdded: true}
			if len(s.rules) == 1 { // mehrere Ziele ließen sich nicht einzeln entfernen
				i := slices.IndexFunc(s.apps, func(x cloudflare.AccessApp) bool { return sshRuleOfApp(s.rules[0], x) })
				if i >= 0 {
					sv.IngressAdded, sv.AppMade, sv.AppID = true, true, s.apps[i].ID
					s.rules, s.apps = nil, slices.Delete(s.apps, i, i+1)
				}
			}
			own = append(own, sv)
			if len(s.rules)+len(s.apps) > 0 {
				rest = append(rest, host)
			}
			continue
		}
		if s.mark || len(s.rules) > 0 || len(s.apps) > 0 && (s.bare || !s.away) {
			rest = append(rest, host)
		}
	}
	slices.SortFunc(own, func(x, y sshSaved) int { return strings.Compare(x.MadeHost, y.MadeHost) })
	slices.Sort(rest)
	return own, rest, nil
}

// sshRuleOfApp: Das Ziel verlangt genau diese Access-Anwendung – so schreibt es nur das Freischalten des PDH.
func sshRuleOfApp(x cloudflare.Ingress, app cloudflare.AccessApp) bool {
	c := x.Access()
	return app.ID != "" && app.AUD != "" && x.Path == "" && c.Required && slices.Equal(c.AudTag, []string{app.AUD})
}

// sshSweep (unter sshMu, nach einem Rollentausch) entfernt bei Cloudflare, was sshScan als Zugang des PDH belegt,
// und merkt den Rest nur zur Anzeige. Vor dem Entfernen wird das Gefundene gespeichert wie eine eigene
// Freischaltung: Bricht es ab, macht der nächste Lauf an derselben Stelle weiter. Weil es nur einen solchen Merker gibt,
// endet der Lauf beim ersten Fehler; der nächste Name ist danach dran.
// left nennt Namen, von denen nur ein Teil belegt war und entfernt ist.
func (h *Handler) sshSweep(ctx context.Context, why string) (found bool, left string, err error) {
	own, rest, err := h.sshScan(ctx)
	if err != nil {
		return false, "", err
	}
	var half []string
	var errs []error
	flag := func(on bool) string {
		if on {
			return "1"
		}
		return ""
	}
	for _, sv := range own {
		found = true
		sctx, cancel := sshSaveCtx(ctx)
		err := h.sshSetAll(sctx, sshKeyClosingWhy, why, sshKeyClosing, h.sshNow().UTC().Format(time.RFC3339),
			sshKeyMadeHost, sv.MadeHost, sshKeyMadeZone, sv.MadeZone, sshKeyMadeAccount, sv.MadeAccount, sshKeyMadeTunnel, sv.MadeTunnel,
			sshKeyAppID, sv.AppID, sshKeyAppMade, flag(sv.AppMade), sshKeyIngress, flag(sv.IngressAdded), sshKeyDNS, flag(sv.DNSAdded))
		cancel()
		if err == nil {
			err = errors.Join(h.sshTeardown(ctx, &sv)...)
		}
		if err != nil {
			errs = append(errs, err)
			break
		}
		if slices.Contains(rest, sv.MadeHost) {
			half = append(half, sv.MadeHost)
		}
	}
	sctx, cancel := sshSaveCtx(ctx)
	defer cancel()
	if err := h.sshRestSet(sctx, rest); err != nil {
		errs = append(errs, err)
	}
	return found, strings.Join(half, ", "), errors.Join(errs...)
}

// sshRestSet merkt Namen mit unklaren Resten und meldet sie, wenn sie neu sind.
func (h *Handler) sshRestSet(ctx context.Context, rest []string) error {
	names := strings.Join(rest, ", ")
	if h.sshGet(ctx, sshKeyRest) == names {
		return nil
	}
	if err := h.sshSet(ctx, sshKeyRest, names); err != nil {
		return err
	}
	h.sshRefreshWarn(ctx)
	if names != "" {
		h.sshLog(ctx, "automatisch", "Bei Cloudflare nicht eindeutig zuzuordnen, bitte von Hand prüfen: "+names)
		h.sshSend(ctx, "**SSH über Cloudflare: bitte prüfen.** Für "+names+" steht bei Cloudflare noch etwas vom SSH-Zugang, das sich nicht eindeutig dem PDH zuordnen lässt. Das PDH löscht dort nur, was sicher von ihm stammt. Der Zugang kann darüber noch offen sein"+sshWildHint+". Bitte im Cloudflare-Konto prüfen und von Hand entfernen.")
	}
	return nil
}

// sshWildHint: Ein SSH-Ziel im Tunnel bleibt auch ohne eigenen DNS-Eintrag erreichbar.
const sshWildHint = " (ein DNS-Platzhalter wie *.firma.de führt auch ohne eigenen Eintrag zum Ziel im Tunnel)"

// sshRestRecheck (unter sshMu): gemeldete Reste bei jedem Lauf neu ansehen, damit die Meldung nach dem Aufräumen
// verschwindet. Ist etwas davon jetzt als Zugang des PDH belegt, wird es geschlossen; geht das gerade nicht (ein anderer
// Zugang ist offen oder die Rolle unsicher), bleibt es gemeldet.
func (h *Handler) sshRestRecheck(ctx context.Context, st sshHA) {
	sv, err := h.sshLoadE(ctx)
	if h.sshScanFailed(err) || sv.Rest == "" {
		return
	}
	own, rest, err := h.sshScan(ctx)
	if h.sshScanFailed(err) {
		return
	}
	open := sv.Active()
	mine := func(host string) bool { return open && cfSameHost(host, sv.MadeHost) }
	own = slices.DeleteFunc(own, func(x sshSaved) bool { return mine(x.MadeHost) })
	if len(own) > 0 && !open && (!st.Cluster || st.Sure()) {
		if err := h.sshCloseForSwap(ctx, ""); err != nil {
			h.sshSoon.Store(true)
		}
		return
	}
	for _, x := range own {
		rest = append(rest, x.MadeHost)
	}
	rest = slices.DeleteFunc(rest, mine)
	slices.Sort(rest)
	if h.sshRestSet(ctx, slices.Compact(rest)) != nil {
		h.sshSoon.Store(true)
	}
}

// sshWatchWait: bis zum nächsten Lauf (unter keiner Sperre).
func (h *Handler) sshWatchWait() time.Duration {
	wait := sshWatchEvery
	if h.sshSoon.Load() {
		wait = sshWatchClosing
	}
	sv, _ := h.sshWarn.Load().(sshSaved)
	switch now := h.sshNow(); {
	case sv.Expired(now) || sv.Closing != "" || sv.Active() && sv.Leftover(): // überfällig: nie auf den langen Takt zurückfallen
		wait = min(wait, sshWatchClosing)
	case sv.Open() && !sv.Unlimited(): // endet die Frist vorher, dann genau dort und nicht erst beim nächsten Lauf
		wait = min(wait, sv.UntilTime().Sub(now)+time.Second)
	}
	return wait
}

// ── Aufruf von pdh-ha ───────────────────────────────────────────────────────

// SSHCloseHA: POST /ha/ssh-close?why=abgeben|uebernahme – nur pdh-ha am selben Server (Loopback, ohne Weiterleitung,
// Nachweis mit dem gemeinsamen Geheimnis). Der Aufruf kann nur schließen. 503: noch nicht bereit, 502: Cloudflare.
func (h *Handler) SSHCloseHA(w http.ResponseWriter, r *http.Request) {
	why := r.URL.Query().Get("why")
	if _, via := originAddr(r); via != viaServer || !sshnode.CloseVerify(h.updateAgentToken, why, r.Header.Get(sshnode.CloseHeader), time.Now()) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set(sshnode.CloseReply, "1")
	if why == sshnode.CloseGive { // vor der Sperre: Eine laufende Freischaltung bricht dann ab und räumt selbst auf
		h.sshGiveUntil.Store(h.sshNow().Add(sshGiveBlock).UnixNano())
	}
	h.vaultCFSwap(why == sshnode.CloseGive) // nur anstoßen: Der Rollentausch wartet nie auf den Kennwort-Tresor
	ctx, cancel := context.WithTimeout(r.Context(), sshHookBudget)
	defer cancel()
	locked := false
	for !locked {
		if locked = sshMu.TryLock(); !locked {
			select {
			case <-ctx.Done():
				http.Error(w, "ein anderer Lauf ist noch nicht fertig", http.StatusServiceUnavailable)
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	defer sshMu.Unlock()
	if h.Mirror().On {
		http.Error(w, "das PDH läuft als Spiegel", http.StatusServiceUnavailable)
		return
	}
	sv, err := h.sshLoadE(ctx)
	if err != nil { // nicht lesbar heißt nicht „nichts offen“
		componentLog("ssh").Warn().Err(err).Str("anlass", why).Msg("ssh-zugang beim rollentausch: gespeicherter stand nicht lesbar")
		h.sshSoon.Store(true)
		h.sshKick()
		http.Error(w, "der gespeicherte Stand ist nicht lesbar", http.StatusServiceUnavailable)
		return
	}
	if why == sshnode.CloseGive {
		if sv.Active() || sv.Closing != "" {
			err = h.sshCloseForSwap(ctx, "")
		}
	} else {
		st := h.sshHAState(ctx)
		if !st.Sure() {
			http.Error(w, "dieser Server ist noch nicht als aktiv gemeldet", http.StatusServiceUnavailable)
			return
		}
		if h.sshSwapDue(ctx, st, sv) {
			err = h.sshCloseForSwap(ctx, st.Key())
		}
	}
	if err != nil {
		componentLog("ssh").Warn().Err(err).Str("anlass", why).Msg("ssh-zugang beim rollentausch nicht geschlossen")
		h.sshSoon.Store(true)
		h.sshKick() // der Lauf wiederholt
		http.Error(w, "Cloudflare hat das Schließen nicht bestätigt", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

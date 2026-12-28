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
	sshKeyNode      = "ssh.cf.node"          // Server der Freischaltung
	sshKeyTerm      = "ssh.cf.term"          // Amtszeit der Freischaltung
	sshKeyClosing   = "ssh.cf.closing_since" // RFC 3339: Schließen wegen Rollentausch steht noch aus
	sshKeyClosedAt  = "ssh.cf.closed_at"     // RFC 3339: zuletzt wegen Rollentausch geschlossen
	sshKeySwept     = "ssh.cf.swept"         // „Server:Amtszeit“, für die bei Cloudflare nachgesehen ist
	sshWatchClosing = time.Minute
	sshHookBudget   = 7 * time.Second // ein Aufruf von pdh-ha (dessen Frist: 8 bzw. 10 s)
	sshGiveBlock    = 2 * time.Minute // nach „gebe gleich ab“ so lange nicht freischalten
	sshSwapWhy      = "Rollentausch"
)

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

// sshEnableCluster: Regeln fürs Freischalten im Verbund; "" = erlaubt. Der Verbund bleibt gesperrt, bis das Schließen bei
// einem Rollentausch am echten System geprüft ist (Etappe 4) – nur Tests schalten sshClusterOpen um.
func (h *Handler) sshEnableCluster(ctx context.Context, st sshHA, sv sshSaved, dur string) string {
	lang := ctxLang(ctx)
	switch {
	case st.Unread != "":
		return sshClusterUnreadText(lang, st.Unread)
	case !st.Cluster && sv.Closing == "":
		return ""
	case !st.Cluster:
		return tr(lang, "Der frühere SSH-Zugang wird nach dem Rollentausch noch geschlossen. Freischalten geht erst danach wieder.")
	case !h.sshClusterOpen:
		return tr(lang, "Im Verbund kommt der SSH-Zugang mit einer späteren Version.")
	case !st.Sure():
		return tr(lang, "Dieser Server ist nicht sicher der aktive im Verbund, deshalb wird nichts freigeschaltet.")
	case sv.Closing != "" || h.sshGet(ctx, sshKeySwept) != st.Key():
		return tr(lang, "Der frühere SSH-Zugang wird nach dem Rollentausch noch geschlossen. Freischalten geht erst danach wieder.")
	case h.sshNow().Before(h.sshGiveUntil):
		return tr(lang, "Der Server gibt gerade die Rolle ab, deshalb wird nichts freigeschaltet.")
	case dur == sshUnlimited:
		return tr(lang, "Im Verbund bleibt der Zugang höchstens 24 Stunden offen.")
	}
	return ""
}

// ── Schließen ───────────────────────────────────────────────────────────────

// sshSwapDue (aktiver Server im Verbund): Für diese Amtszeit ist noch nicht geschlossen bzw. nachgesehen, oder die
// Freischaltung gehört zu einem anderen Server oder einer anderen Amtszeit.
func (h *Handler) sshSwapDue(ctx context.Context, st sshHA, sv sshSaved) bool {
	if !st.Cluster { // Verbund inzwischen aufgelöst: Ausstehendes trotzdem zu Ende bringen
		return sv.Closing != ""
	}
	return st.Sure() && (sv.Closing != "" || h.sshGet(ctx, sshKeySwept) != st.Key() || (sv.Active() && sv.Binding() != st.Key()))
}

// sshCloseForSwap (unter sshMu) schließt den Zugang wegen eines Rollentauschs und sieht bei Cloudflare nach.
// key: „Server:Amtszeit“, für die danach nichts mehr offen ist; "" = vor dem Abgeben (der Nachfolger sieht selbst nach).
func (h *Handler) sshCloseForSwap(ctx context.Context, key string) error {
	// Gespeichert wird auch noch, wenn die Frist für Cloudflare um ist.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	sv, err := h.sshLoadE(sctx)
	if err != nil {
		return err
	}
	open, by := sv.Active(), sv.By
	why := sshSwapWhy
	if open && sv.Binding() == "" {
		why = "im Verbund noch nicht vorgesehen"
	}
	now := h.sshNow().UTC().Format(time.RFC3339)
	if open && sv.Closing == "" { // zuerst merken: ab jetzt heißt es „wird noch geschlossen“
		if err := h.sshSet(sctx, sshKeyClosing, now); err != nil {
			return err
		}
		h.sshRefreshWarn(sctx)
	}
	errs := h.sshTeardown(ctx, &sv)
	found := false
	if len(errs) == 0 {
		var serr error
		if found, serr = h.sshSweep(ctx); serr != nil {
			errs = append(errs, serr)
		}
	}
	if len(errs) == 0 {
		if open {
			err = h.sshClearState(sctx)
		}
		if err == nil {
			err = h.sshSetAll(sctx, sshKeyClosing, "", sshKeySwept, firstNonEmpty(key, h.sshGet(sctx, sshKeySwept)))
		}
		if err == nil && (open || found) {
			err = h.sshSet(sctx, sshKeyClosedAt, now)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		msg := sshJoin(errs)
		// Ohne bekannten Zugang nur dort warnen, wo der SSH-Zugang je benutzt wurde.
		if !open && sv.Closing == "" && sv.Host != "" {
			_ = h.sshSet(sctx, sshKeyClosing, now)
		}
		h.sshRefreshWarn(sctx)
		if (open || sv.Host != "") && h.sshReportDue("tausch", msg) {
			h.sshLog(sctx, "automatisch", "Schließen nach dem Rollentausch steht noch aus: "+msg)
			h.sshSendTo(sctx, by, "**SSH über Cloudflare wird noch geschlossen** ("+why+"): "+msg+". Das PDH versucht es jede Minute erneut; bis dahin lässt sich nichts freischalten. Von Hand geht es im Cloudflare-Konto: das SSH-Ziel im Tunnel und den DNS-Eintrag mit dem Vermerk „"+sshDNSComment+"“ löschen.")
		}
		return errors.New(msg)
	}
	delete(h.sshRep, "tausch")
	h.sshUnread = 0
	h.sshRefreshWarn(sctx)
	if open || found {
		what := "SSH-Zugang über Cloudflare automatisch beendet (" + why + ")"
		if !open {
			what = "SSH-Zugang über Cloudflare nach dem Rollentausch bei Cloudflare gefunden und entfernt"
		}
		h.sshLog(sctx, "automatisch", what)
		msg := "**" + what + "**."
		if h.sshClusterOpen { // sonst ist das Freischalten im Verbund noch gesperrt
			msg += " Wer ihn weiter braucht, schaltet ihn neu frei (Server-Einstellungen › Cloudflare-Tunnel)."
		}
		h.sshSendTo(sctx, by, msg)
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

// sshSweep sucht bei Cloudflare nach Zugängen des PDH in diesem Tunnel und entfernt sie: DNS-Einträge mit dem Vermerk
// „PDH: SSH“ auf diesen Tunnel und Access-Anwendungen „PDH: SSH <Name>“. Fremde Ziele, Einträge anderer Tunnel und selbst
// angelegte Access-Anwendungen bleiben. Ohne eingerichtetes Cloudflare gibt es nichts zu tun.
func (h *Handler) sshSweep(ctx context.Context) (found bool, err error) {
	a, err := h.sshAccess(ctx)
	if err != nil || a.tunnel == "" {
		return false, nil // Token, Domain oder Tunnel nicht eingetragen (reiner Blick in die Einstellungen)
	}
	zone, err := a.client.ZoneByName(ctx, a.zone)
	if err != nil {
		return false, err
	}
	recs, err := a.client.Records(ctx, zone.ID)
	if err != nil {
		return false, err
	}
	cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
	if err != nil {
		return false, err
	}
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil && !errors.Is(err, cloudflare.ErrAuth) {
		return false, err
	} // Ohne Access-Rechte zählen Ziel und DNS-Name: Sind sie weg, führt kein Weg mehr zum Server.
	target := a.tunnel + cfTunnelSuffix
	type own struct {
		dns, rule, foreignDNS bool
		apps                  []string
	}
	hosts := map[string]*own{}
	at := func(host string) *own {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if hosts[host] == nil {
			hosts[host] = &own{}
		}
		return hosts[host]
	}
	for _, r := range recs {
		if r.Type == "CNAME" && r.Comment == sshDNSComment && cfSameHost(r.Content, target) {
			at(r.Name).dns = true
		}
	}
	for _, x := range apps {
		if host, p := sshDomainSplit(x.Domain); p == "" && host != "" && sshOwnLeftover(x, host) {
			o := at(host)
			o.apps = append(o.apps, x.ID)
		}
	}
	var errs []error
	for host, o := range hosts {
		o.rule = slices.ContainsFunc(cfg.Ingress, func(x cloudflare.Ingress) bool { return sshOursRule(x, host) })
		o.foreignDNS = slices.ContainsFunc(recs, func(r cloudflare.Record) bool {
			return cfSameHost(r.Name, host) && (r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME" && !cfSameHost(r.Content, target))
		})
		made := sshSaved{MadeHost: host, MadeZone: a.zone, MadeAccount: a.account, MadeTunnel: a.tunnel}
		if o.rule {
			found = true
			if err := h.sshRemoveIngress(ctx, a, made); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if o.dns {
			found = true
			if err := h.sshRemoveDNS(ctx, a, made); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if o.foreignDNS {
			continue // der Name gehört zu einem anderen Ziel (etwa einem zweiten PDH derselben Domain): Schutz stehen lassen
		}
		for _, id := range o.apps {
			found = true
			made.AppID = id
			if err := h.sshRemoveApp(ctx, a, made); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return found, errors.Join(errs...)
}

// sshWatchWait: bis zum nächsten Lauf (unter keiner Sperre).
func (h *Handler) sshWatchWait() time.Duration {
	if h.sshSoon.Load() {
		return sshWatchClosing
	}
	return sshWatchEvery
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
	var err error
	if why == sshnode.CloseGive {
		h.sshGiveUntil = h.sshNow().Add(sshGiveBlock)
		if sv := h.sshLoad(ctx); sv.Active() || sv.Closing != "" {
			err = h.sshCloseForSwap(ctx, "")
		}
	} else {
		st := h.sshHAState(ctx)
		if !st.Sure() {
			http.Error(w, "dieser Server ist noch nicht als aktiv gemeldet", http.StatusServiceUnavailable)
			return
		}
		if h.sshSwapDue(ctx, st, h.sshLoad(ctx)) {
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

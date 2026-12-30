package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Zugang für Cloudflare-Geräte: Einschalten, Ausschalten und der Lauf jede Minute (Grundsätze: warp.go).

const (
	warpTick      = time.Minute
	warpOpenMax   = 9 * time.Minute
	warpCloseMax  = 3 * time.Minute
	warpRuleEvery = 5 * time.Minute
	warpProbeAll  = 6 * time.Hour
	warpProbeBad  = 5 * time.Minute
	warpRestEvery = 24 * time.Hour
	warpListEvery = 6 * time.Hour
)

var errWarpBusy = errors.New("Am Zugang wird gerade gearbeitet. Bitte einen Moment warten.")

// warpErr: ein Fehler in der Sprache der Person.
func warpErr(ctx context.Context, format string, a ...any) error {
	return errors.New(tr(ctxLang(ctx), format, a...))
}

// ── Einschalten ───────────────────────────────────────────────────────────

// warpOpenStart prüft Voraussetzungen und Bestätigung und stößt das Einschalten an; den Verlauf zeigt die Seite.
func (h *Handler) warpOpenStart(ctx context.Context, by, hostIn string, passwordOK func() error) error {
	if !h.warpMu.TryLock() {
		return warpErr(ctx, errWarpBusy.Error())
	}
	started := false
	defer func() {
		if !started {
			h.warpMu.Unlock()
		}
	}()
	c, err := h.warpLoadE(ctx)
	if err != nil {
		return warpErr(ctx, "Der Stand des Zugangs ist gerade nicht lesbar.")
	}
	if c.Active() {
		return warpErr(ctx, "Der Zugang ist schon eingeschaltet oder wird gerade geschlossen.")
	}
	people, err := h.warpPeople(ctx)
	if err != nil {
		return warpErr(ctx, "Die zugelassenen Personen sind gerade nicht lesbar.")
	}
	if why := h.warpBlock(ctx, people); len(why) > 0 {
		return errors.New(strings.Join(why, "\n"))
	}
	a, err := h.warpAccess(ctx)
	if err != nil {
		return err
	}
	host, err := warpHostIn(ctxLang(ctx), hostIn, a.zone)
	if err != nil {
		return err
	}
	if h.warpHostTaken(ctx, host) {
		return warpErr(ctx, "Unter %s läuft schon etwas anderes. Bitte einen eigenen Namen nur für die Geräte wählen.", host)
	}
	if err := passwordOK(); err != nil { // zuletzt: Ein Fehlversuch zählt nur, wenn sonst alles stimmt
		return err
	}
	mark := make([]byte, 6)
	if _, err := rand.Read(mark); err != nil {
		return err
	}
	node := h.sshHAState(ctx)
	c = warpState{Phase: warpOpening, Host: host, Zone: a.zone, Account: a.account, Tunnel: a.tunnel, Mark: hex.EncodeToString(mark), By: by, At: time.Now(),
		Rev: c.Rev, Names: warpFormer(c, host), Step: "Prüfen", List: c.List, ListAt: c.ListAt, Seats: c.Seats, OldAUD: c.OldAUD, Look: c.Look}
	if node.Cluster {
		c.Binding = node.Key()
	}
	if err := h.warpSave(ctx, &c); err != nil {
		return err
	}
	started = true
	bg := context.WithoutCancel(ctx)
	go func() {
		defer h.warpMu.Unlock()
		h.warpOpenRun(bg, c, warpEmails(people))
	}()
	return nil
}

// warpFormer: die reservierten Namen außer host.
func warpFormer(c warpState, host string) []string {
	return slices.DeleteFunc(c.reserved(), func(n string) bool { return cfSameHost(n, host) })
}

// warpStopped: Das Einschalten bricht ab, sobald jemand ausschalten will oder der Server die Rolle abgibt.
func (h *Handler) warpStopped() error {
	switch {
	case h.warpStop.Load() > 0 || h.warpShut.Load() > 0:
		return errors.New("Das Einschalten wurde abgebrochen")
	case h.sshGiving():
		return errors.New("Der Server gibt gerade die Rolle ab")
	}
	return nil
}

// warpOpenRun (unter warpMu) schaltet Schritt für Schritt ein; bei jedem Fehler baut es alles wieder ab.
func (h *Handler) warpOpenRun(ctx context.Context, c warpState, emails []string) {
	lg := componentLog("warp")
	octx, cancel := context.WithTimeout(ctx, warpOpenMax)
	err := h.warpOpenSteps(octx, &c, emails)
	cancel()
	if err == nil {
		lg.Info().Str("name", c.Host).Msg("zugang für cloudflare-geräte eingeschaltet")
		h.warpWarnSet(c)
		h.warpSay(ctx, c, "📱 **Cloudflare-Geräte:** Zugelassene Personen erreichen das PDH jetzt mit der Cloudflare-App unter "+c.URL()+". Ausschalten: Netzwerk › Cloudflare-Geräte.")
		return
	}
	lg.Warn().Str("name", c.Host).Str("schritt", c.Step).Str("fehler", plainErr(err)).Msg("zugang für cloudflare-geräte nicht eingeschaltet")
	if merr := h.warpMine(ctx); merr != nil { // der andere Server räumt ab; hier wird bei Cloudflare nichts mehr geändert
		lg.Warn().Str("fehler", plainErr(merr)).Msg("aufräumen überlässt dieser server dem aktiven")
		return
	}
	c.Phase, c.Err = warpOpening, plainErr(err) // auch wenn „offen“ schon gespeichert war
	if cur, lerr := h.warpLoadE(ctx); lerr == nil {
		if cur.Mark != c.Mark || !cur.Active() { // schon abgeräumt
			return
		}
		if c.Rev = cur.Rev; cur.Phase == warpClosing { // jemand hat ausgeschaltet
			c.Phase, c.Why = warpClosing, cur.Why
		}
	}
	_ = h.warpClose(ctx, &c, "Das Einschalten ist nicht gelungen")
}

func warpRights(err error, right string) error {
	if errors.Is(err, cloudflare.ErrAuth) {
		return errors.New("Dem API-Token fehlt bei Cloudflare das Recht „" + right + "“")
	}
	return err
}

const (
	warpRightApps    = "Konto › Zugriff: Apps und Richtlinien › Bearbeiten"
	warpRightOrg     = "Konto › Zugriff: Organisationen, Identitätsanbieter und Gruppen › Lesen"
	warpRightDevices = "Konto › Zero Trust › Bearbeiten"
)

func (h *Handler) warpOpenSteps(ctx context.Context, c *warpState, emails []string) error {
	step := func(s string) error {
		if err := h.warpStopped(); err != nil {
			return err
		}
		if node := h.sshHAState(ctx); node.Cluster && (!node.Sure() || node.Key() != c.Binding) || !node.Cluster && c.Binding != "" {
			return errors.New("Der Server ist im Verbund nicht mehr sicher der aktive")
		}
		c.Step = s // Speichern gelingt nur, solange niemand sonst den Stand geändert hat
		return h.warpSave(ctx, c)
	}
	// Vorher nachsehen: Steht unter dem Namen schon etwas, wird gar nichts angelegt
	a, err := h.warpAccess(ctx)
	if err != nil {
		return err
	}
	if a.account != c.Account || a.tunnel != c.Tunnel {
		return errors.New("Die Angaben zu Cloudflare haben sich gerade geändert")
	}
	zone, err := a.client.ZoneByName(ctx, c.Zone)
	if err != nil {
		return err
	}
	recs, err := a.client.Records(ctx, zone.ID)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if cfSameHost(r.Name, c.Host) && (r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME") {
			return fmt.Errorf("Bei Cloudflare gibt es für %s schon einen DNS-Eintrag (%s). Bitte einen anderen Namen wählen oder ihn dort zuerst entfernen", c.Host, r.Type)
		}
	}
	cfg, err := a.client.TunnelConfig(ctx, c.Account, c.Tunnel)
	if err != nil {
		return err
	}
	if msg := sshIngressTaken(defaultLang, cfg.Ingress, c.Host); msg != "" {
		return errors.New(msg)
	}
	if left := warpPaths([]string{c.Host}, c.Zone, cfg.Ingress, recs, c.Tunnel); len(left) > 0 { // sonst ließe sich der Zugang nie ganz abbauen
		return fmt.Errorf("Bei Cloudflare führt %s schon zu diesem Tunnel (%s). Bitte einen anderen Namen wählen oder das dort zuerst ändern", c.Host, strings.Join(left, ", "))
	}
	if c.Team, err = a.client.AccessTeamName(ctx, c.Account); err != nil {
		return warpRights(err, warpRightOrg)
	}
	idps, err := a.client.IdentityProviders(ctx, c.Account)
	if err != nil {
		return warpRights(err, warpRightOrg)
	}
	i := slices.IndexFunc(idps, func(p cloudflare.IdentityProvider) bool { return p.Type == "onetimepin" })
	if i < 0 {
		return errors.New("Bei Cloudflare ist die Anmeldung mit Code per E-Mail nicht eingerichtet. Bitte dort unter Zero Trust › Einstellungen › Authentifizierung „One-time PIN“ hinzufügen")
	}
	idp := idps[i].ID
	apps, err := a.client.AccessApps(ctx, c.Account)
	if err != nil {
		return warpRights(err, warpRightApps)
	}
	if msg, err := h.sshConflict(ctx, a, c.Account, apps, c.Host, "", false); err != nil {
		return err
	} else if msg != "" {
		return errors.New(msg)
	}

	// Geräteprüfung: eine vorhandene derselben Art genügt
	rules, err := a.client.PostureRules(ctx, c.Account)
	if err != nil {
		return warpRights(err, warpRightDevices)
	}
	if i := slices.IndexFunc(rules, func(p cloudflare.PostureRule) bool { return p.Type == cloudflare.PostureGateway && p.ID != "" }); i >= 0 {
		c.PostureID = rules[i].ID
		if err := step("Geräteprüfung bei Cloudflare"); err != nil {
			return err
		}
	} else {
		c.Posture = true
		if err := step("Geräteprüfung bei Cloudflare"); err != nil {
			return err
		}
		p, err := a.client.CreatePostureRule(ctx, c.Account, cloudflare.PostureRule{Name: c.markName(), Type: cloudflare.PostureGateway, Description: "Gerät ist in dieser Organisation angemeldet"})
		if err != nil {
			return warpRights(err, warpRightDevices)
		}
		c.PostureID = p.ID
	}

	c.Policy, c.Emails = true, emails
	if err := step("Zugriffsregel bei Cloudflare"); err != nil {
		return err
	}
	pol, err := a.client.CreateReusablePolicy(ctx, c.Account, c.policy(emails))
	if err != nil {
		return warpRights(err, warpRightApps)
	}
	c.PolicyID = pol.ID

	c.App = true
	if err := step("Anwendung bei Cloudflare"); err != nil {
		return err
	}
	app, err := a.client.CreateAccessAppWith(ctx, c.Account, cloudflare.AccessApp{Name: c.appName(), Domain: c.Host, Type: "self_hosted", SessionDuration: "24h"}, c.PolicyID, idp)
	if err != nil {
		return warpRights(err, warpRightApps)
	}
	if c.AppID, c.AUD = app.ID, app.AUD; c.AppID == "" || c.AUD == "" {
		return errors.New("Cloudflare liefert für die Anwendung keine Kennung (AUD)")
	}
	if err := step("Zugriffsregel nachsehen"); err != nil { // so gelesen, wie sie wirklich dasteht
		return err
	}
	if g := h.warpReadRule(ctx, a, *c, false); g.err != nil {
		return g.err
	} else if g.bad != "" || g.note != "" {
		return errors.New("Die Zugriffsregel steht bei Cloudflare nicht so da wie angelegt: " + firstNonEmpty(g.bad, g.note))
	}

	c.DNS = true
	if err := step("DNS-Name"); err != nil {
		return err
	}
	if _, err := a.client.CreateRecord(ctx, zone.ID, cloudflare.Record{Type: "CNAME", Name: c.Host, Content: c.Tunnel + cfTunnelSuffix, Proxied: true, TTL: 1, Comment: c.markName()}); err != nil {
		return err
	}

	// Erste Probe: Noch gibt es kein Ziel, ein Fehler hier zeigt nichts vom PDH
	if err := step("Probe von außen"); err != nil {
		return err
	}
	if g, err := h.warpProbeWait(ctx, *c, warpTries, h.warpStopped); err != nil {
		return err
	} else if g.Err != "" {
		return errors.New("Probe von außen nicht bestanden: " + g.Err)
	}

	c.Ingress = true
	if err := step("Ziel im Tunnel"); err != nil {
		return err
	}
	if err := h.warpStill(ctx, *c); err != nil {
		return err
	}
	if err := h.warpAddIngress(ctx, a, *c); err != nil {
		return err
	}
	if err := step("Zweite Probe von außen"); err != nil {
		return err
	}
	if g, err := h.warpProbeWait(ctx, *c, 3, h.warpStopped); err != nil {
		return err
	} else if g.Err != "" {
		return errors.New("Zweite Probe von außen nicht bestanden: " + g.Err)
	}
	if g := h.warpReadRule(ctx, a, *c, true); g.err != nil {
		return g.err
	} else if g.bad != "" {
		return errors.New(g.bad)
	}

	if err := step("Zweite Probe von außen"); err != nil { // Rolle und Stand noch einmal
		return err
	}
	now := time.Now()
	c.Phase, c.Step, c.Err, c.CheckAt, c.RuleAt, c.RuleTry = warpOpen, "", "", now, now, now
	if err := h.warpSave(ctx, c); err != nil {
		return err
	}
	return h.warpStopped() // zuletzt: Wer danach ausschalten will, findet „offen“ gespeichert
}

func (h *Handler) warpAddIngress(ctx context.Context, a *cfAccess, c warpState) error {
	service := cfOriginDef
	if v, _ := h.nextStartValue(ctx, cfOriginKey); strings.TrimSpace(v) != "" {
		service = strings.TrimSpace(v)
	}
	return h.warpPutIngress(ctx, a, c, service)
}

func (h *Handler) warpPutIngress(ctx context.Context, a *cfAccess, c warpState, service string) error {
	origin := cloudflare.AccessOrigin(c.Team, c.AUD)
	if origin == nil {
		return errors.New("Die Prüfung am Tunnel lässt sich nicht einrichten")
	}
	cfTunnelMu.Lock()
	defer cfTunnelMu.Unlock()
	cfg, err := a.client.TunnelConfig(ctx, c.Account, c.Tunnel)
	if err != nil {
		return err
	}
	if msg := sshIngressTaken(defaultLang, cfg.Ingress, c.Host); msg != "" {
		return errors.New(msg)
	}
	if strings.HasPrefix(service, "https://") { // das Zertifikat am Server ist selbst ausgestellt, wie beim Ziel des PDH (cfWantedTargets)
		var o map[string]json.RawMessage
		if err := json.Unmarshal(origin, &o); err != nil {
			return err
		}
		o["noTLSVerify"] = json.RawMessage("true")
		if origin, err = json.Marshal(o); err != nil {
			return err
		}
	}
	cfg.Ingress = cfSetIngress(cfg.Ingress, "", cloudflare.Ingress{Hostname: c.Host, Service: service, OriginRequest: origin})
	return a.client.PutTunnelConfig(ctx, c.Account, c.Tunnel, cfg)
}

// ── Zugriffsregel nachsehen ───────────────────────────────────────────────

// warpRule: err = nicht lesbar; bad = gelockert oder weg, der Zugang wird geschlossen; note = nur die Personen weichen ab.
type warpRule struct {
	err       error
	bad, note string
}

// warpReadRule liest alles, wovon der Schutz bei Cloudflare abhängt. target: auch das Ziel im Tunnel.
func (h *Handler) warpReadRule(ctx context.Context, a *cfAccess, c warpState, target bool) warpRule {
	if a.account != c.Account || a.tunnel != c.Tunnel {
		return warpRule{err: errors.New("Der Tunnel-Token gehört nicht mehr zu dem Tunnel, in dem der Zugang eingerichtet ist")}
	}
	apps, err := a.client.AccessApps(ctx, c.Account)
	if err != nil {
		return warpRule{err: warpRights(err, warpRightApps)}
	}
	i := slices.IndexFunc(apps, func(x cloudflare.AccessApp) bool { return x.ID == c.AppID })
	if i < 0 {
		return warpRule{bad: "Die Anwendung ist bei Cloudflare nicht mehr da"}
	}
	if why := c.warpAppBad(apps[i]); why != "" {
		return warpRule{bad: why}
	}
	ps, err := a.client.AccessAppPolicies(ctx, c.Account, c.AppID)
	if err != nil {
		return warpRule{err: warpRights(err, warpRightApps)}
	}
	why, emails := warpPolicyBad(ps, c.PostureID)
	if why != "" {
		return warpRule{bad: why}
	}
	rules, err := a.client.PostureRules(ctx, c.Account)
	if err != nil {
		return warpRule{err: warpRights(err, warpRightDevices)}
	}
	if !slices.ContainsFunc(rules, func(p cloudflare.PostureRule) bool { return p.ID == c.PostureID && p.Type == cloudflare.PostureGateway }) {
		return warpRule{bad: "Die Geräteprüfung ist bei Cloudflare nicht mehr da"}
	}
	if msg, err := h.sshConflict(ctx, a, c.Account, apps, c.Host, c.AppID, false); err != nil {
		return warpRule{err: err}
	} else if msg != "" {
		return warpRule{bad: msg}
	}
	if target {
		cfg, err := a.client.TunnelConfig(ctx, c.Account, c.Tunnel)
		if err != nil {
			return warpRule{err: err}
		}
		own := 0
		for _, x := range cfg.Ingress {
			if !cfSameHost(x.Hostname, c.Host) || x.Hostname == "" {
				continue
			}
			if !c.ownIngress(x) || x.Access().TeamName != c.Team {
				return warpRule{bad: "Im Tunnel führt ein Ziel ohne die Prüfung von Cloudflare Access zu diesem Namen"}
			}
			own++
		}
		if own == 0 {
			return warpRule{bad: "Das Ziel im Tunnel ist nicht mehr da"}
		}
	}
	all, err := a.client.ReusablePolicies(ctx, c.Account)
	if err != nil {
		return warpRule{err: warpRights(err, warpRightApps)}
	}
	if c.warpShared(apps, all) {
		return warpRule{note: errWarpShared.Error()}
	}
	if !slices.Equal(emails, c.Emails) {
		return warpRule{note: "Die Personen in der Zugriffsregel wurden bei Cloudflare geändert"}
	}
	return warpRule{}
}

var errWarpShared = errors.New("Die Zugriffsregel wird bei Cloudflare auch von einer anderen Anwendung benutzt. Das PDH ändert sie deshalb nicht")

// warpShared: Hängt die eigene Regel an einer weiteren Anwendung?
func (c warpState) warpShared(apps []cloudflare.AccessApp, ps []cloudflare.ReusablePolicy) bool {
	return warpUsedElsewhere(apps, c, func(x cloudflare.AccessPolicy) bool { return x.ID == c.PolicyID }) ||
		slices.ContainsFunc(ps, func(p cloudflare.ReusablePolicy) bool { return p.ID == c.PolicyID && p.AppCount > 1 })
}

// warpWriteRule schreibt die Personenliste in die eigene Regel. Alles andere daran bleibt so, wie das PDH es anlegt.
func (h *Handler) warpWriteRule(ctx context.Context, a *cfAccess, c *warpState, emails []string) error {
	if len(emails) == 0 {
		return errors.New("Es ist niemand mehr zugelassen")
	}
	apps, err := a.client.AccessApps(ctx, c.Account)
	if err != nil {
		return warpRights(err, warpRightApps)
	}
	ps, err := a.client.ReusablePolicies(ctx, c.Account)
	if err != nil {
		return warpRights(err, warpRightApps)
	}
	i := slices.IndexFunc(ps, func(p cloudflare.ReusablePolicy) bool { return p.ID == c.PolicyID && c.ownPolicy(p) })
	switch {
	case i < 0 || !slices.ContainsFunc(apps, c.onlyOurs):
		return errors.New("Die Zugriffsregel des PDH ist bei Cloudflare nicht mehr eindeutig zu finden")
	case c.warpShared(apps, ps) || ps[i].AppCount != 1: // auch wenn Cloudflare nicht nennt, wo sie benutzt wird
		return errWarpShared
	}
	if err := h.warpStill(ctx, *c); err != nil {
		return err
	}
	if err := a.client.UpdateReusablePolicy(ctx, c.Account, c.PolicyID, c.policy(emails)); err != nil {
		return warpRights(err, warpRightApps)
	}
	c.Emails, c.RuleNote, c.RuleTold = emails, "", false
	return h.warpSave(ctx, c)
}

// ── Ausschalten ───────────────────────────────────────────────────────────

// warpClose (unter warpMu): zuerst der Eingang im PDH (mit dem Speichern von „wird geschlossen“), dann Ziel im Tunnel, DNS-Name,
// Anwendung, Regel, Geräteprüfung. Erst wenn alles nachgesehen ist, gilt der Zugang als aus; sonst wiederholt es der Lauf.
func (h *Handler) warpClose(ctx context.Context, c *warpState, why string) error {
	lg := componentLog("warp")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warpCloseMax)
	defer cancel()
	if err := h.warpMine(ctx); err != nil {
		return err
	}
	wasOpen := c.Phase == warpOpen
	if c.Phase != warpClosing {
		c.Phase, c.Why, c.Step = warpClosing, why, ""
		switch err := h.warpSave(ctx, c); {
		case errors.Is(err, errWarpMoved): // der andere Server oder ein zweiter Auftrag ist schon weiter
			return err
		case err != nil: // Der Eingang bleibt hier zu, bis es gespeichert ist; bei Cloudflare wird trotzdem geschlossen
			h.warpShut.CompareAndSwap(0, time.Now().UnixNano())
			h.warpGateForget()
			lg.Error().Str("fehler", plainErr(err)).Msg("„wird geschlossen“ merken")
		default:
			h.warpShut.Store(0)
		}
	}
	var errs, rest []string
	add := func(what string, err error) {
		if err != nil {
			errs = append(errs, what+": "+plainErr(err))
		}
	}
	if c.Ingress || c.DNS || c.App || c.Policy || c.Posture {
		a, err := h.warpAccess(ctx)
		if err == nil && a.account != c.Account {
			err = errors.New("Der Tunnel-Token gehört zu einem anderen Cloudflare-Konto als beim Einschalten")
		}
		if err != nil {
			add("Cloudflare", err)
		} else {
			rest = h.warpDrop(ctx, a, c, add)
		}
	}
	if len(errs) > 0 {
		msg, told := strings.Join(errs, "; "), c.CloseTold
		c.CloseErr, c.CloseTold = msg, true
		_ = h.warpSave(ctx, c)
		h.warpWarnSet(*c)
		lg.Warn().Str("grund", c.Why).Str("fehler", msg).Msg("zugang für cloudflare-geräte wird noch geschlossen")
		if !told {
			h.warpSay(ctx, *c, "⚠️ **Cloudflare-Geräte:** Der Zugang ist im PDH geschlossen, bei Cloudflare aber noch nicht ganz abgebaut. Offen ist: "+msg+". Das PDH versucht es jede Minute erneut.")
		}
		return errors.New(msg)
	}
	next := warpState{Rev: c.Rev, Host: c.Host, Names: c.Names, Err: c.Err, ClosedAt: time.Now(), ClosedWhy: c.Why, Rest: rest, List: c.List, ListAt: c.ListAt, Seats: c.Seats, SeatAt: c.SeatAt, OldAUD: c.OldAUD, Look: c.Look}
	if c.AUD != "" && !slices.Contains(next.OldAUD, c.AUD) {
		if next.OldAUD = append(slices.Clone(next.OldAUD), c.AUD); len(next.OldAUD) > 10 {
			next.OldAUD = next.OldAUD[1:]
		}
	}
	if err := h.warpSave(ctx, &next); err != nil {
		h.warpWarnSet(*c)
		return err
	}
	h.warpShut.Store(0)
	lg.Info().Str("grund", c.Why).Msg("zugang für cloudflare-geräte geschlossen")
	if (wasOpen || c.CloseTold) && c.Why != "" {
		h.warpSay(ctx, *c, "🔒 **Cloudflare-Geräte:** Der Zugang ist geschlossen. Grund: "+c.Why+". Im Haus und im Tailnet läuft das PDH weiter wie bisher. Wieder einschalten geht nur von Hand: Netzwerk › Cloudflare-Geräte.")
	}
	*c = next
	h.warpWarnSet(next)
	return nil
}

// warpDrop entfernt bei Cloudflare, was belegt vom PDH stammt. rest: was deshalb stehen bleibt.
func (h *Handler) warpDrop(ctx context.Context, a *cfAccess, c *warpState, add func(string, error)) (rest []string) {
	mine := func() bool { // zwischen den Schritten: Hat inzwischen der andere Server die Rolle?
		err := h.warpMine(ctx)
		if err != nil {
			add("Cloudflare", err)
		}
		return err == nil
	}
	if c.Ingress {
		err := cfDropIngress(ctx, a, c.Tunnel, c.ownIngress)
		if add("Ziel im Tunnel", err); err == nil {
			c.Ingress = false
		}
	}
	if c.DNS && mine() {
		err := cfDropDNS(ctx, a, c.Zone, c.ownRecord)
		if add("DNS-Name", err); err == nil {
			c.DNS = false
		}
	}
	if c.Ingress || c.DNS { // solange der Name noch irgendwohin führt, bleibt die Anmeldung davor stehen
		return nil
	}
	if c.App || c.Policy { // Das Eigene ist weg. Führt trotzdem noch etwas unter dem Namen hierher, bleibt die Anmeldung davor stehen
		left, err := c.warpLeadsHere(ctx, a)
		if err != nil {
			add("Cloudflare", err)
			return nil
		}
		if len(left) > 0 {
			add("Bitte bei Cloudflare von Hand entfernen", errors.New(strings.Join(left, ", ")))
			return left
		}
	}
	gone := func(err error) bool { return err == nil || errors.Is(err, cloudflare.ErrNotFound) }
	apps, err := a.client.AccessApps(ctx, c.Account)
	if err != nil {
		add("Anwendung", warpRights(err, warpRightApps))
		return nil
	}
	if !mine() {
		return nil
	}
	if c.App {
		ok := true
		for _, x := range apps {
			switch {
			case c.onlyOurs(x):
				if err := a.client.DeleteAccessApp(ctx, c.Account, x.ID); !gone(err) {
					add("Anwendung", warpRights(err, warpRightApps))
					ok = false
				}
			case c.ownApp(x) || c.AppID != "" && x.ID == c.AppID: // gilt auch für anderes oder ist nicht eindeutig: bleibt stehen
				rest = append(rest, "Anwendung „"+x.Name+"“")
			}
		}
		if !ok {
			return rest
		}
		c.App = false
	}
	if apps, err = a.client.AccessApps(ctx, c.Account); err != nil { // nach dem Löschen neu: Wer benutzt Regel und Geräteprüfung noch?
		add("Zugriffsregel", warpRights(err, warpRightApps))
		return rest
	}
	var ps []cloudflare.ReusablePolicy
	for n := range 3 { // die Zahl der Anwendungen kann bei Cloudflare kurz nachhinken
		if ps, err = a.client.ReusablePolicies(ctx, c.Account); err != nil {
			add("Zugriffsregel", warpRights(err, warpRightApps))
			return rest
		}
		if n == 2 || !slices.ContainsFunc(ps, func(p cloudflare.ReusablePolicy) bool { return c.ownPolicy(p) && p.AppCount > 0 }) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(warpEvery):
		}
	}
	if !mine() {
		return rest
	}
	if c.Policy {
		ok := true
		for _, p := range ps {
			switch own := c.ownPolicy(p); {
			case own && (p.AppCount > 0 || c.PolicyID != "" && p.ID != c.PolicyID || warpUsedElsewhere(apps, *c, func(x cloudflare.AccessPolicy) bool { return x.ID == p.ID })):
				rest = append(rest, "Zugriffsregel „"+p.Name+"“")
			case own:
				if err := a.client.DeleteReusablePolicy(ctx, c.Account, p.ID); !gone(err) {
					add("Zugriffsregel", warpRights(err, warpRightApps))
					ok = false
				}
			case c.PolicyID != "" && p.ID == c.PolicyID:
				rest = append(rest, "Zugriffsregel „"+p.Name+"“")
			}
		}
		if !ok {
			return rest
		}
		c.Policy = false
	}
	if c.Posture {
		rules, err := a.client.PostureRules(ctx, c.Account)
		if err != nil {
			add("Geräteprüfung", warpRights(err, warpRightDevices))
			return rest
		}
		for _, p := range rules {
			if !c.ownPosture(p) {
				if c.PostureID != "" && p.ID == c.PostureID {
					rest = append(rest, "Geräteprüfung „"+p.Name+"“")
				}
				continue
			}
			uses := func(x cloudflare.AccessPolicy) bool {
				return slices.ContainsFunc(slices.Concat(x.Include, x.Require, x.Exclude), func(r cloudflare.AccessRule) bool { return r.PostureOf() == p.ID })
			}
			if warpUsedElsewhere(apps, *c, uses) || slices.ContainsFunc(ps, func(x cloudflare.ReusablePolicy) bool { return !c.ownPolicy(x) && uses(x.AccessPolicy) }) {
				rest = append(rest, "Geräteprüfung „"+p.Name+"“")
				continue
			}
			if err := a.client.DeletePostureRule(ctx, c.Account, p.ID); !gone(err) {
				add("Geräteprüfung", warpRights(err, warpRightDevices))
				return rest
			}
		}
		c.Posture = false
	}
	return rest
}

// warpLeadsHere sucht am Namen, nicht am Kennzeichen: Ziele im Tunnel des Zugangs (und im jetzt eingetragenen) und DNS-Einträge auf ihn.
func (c warpState) warpLeadsHere(ctx context.Context, a *cfAccess) (out []string, err error) {
	zone, err := a.client.ZoneByName(ctx, c.Zone)
	if err != nil {
		return nil, err
	}
	recs, err := a.client.Records(ctx, zone.ID)
	if err != nil {
		return nil, err
	}
	for _, tunnel := range uniqueStrings([]string{c.Tunnel, a.tunnel}) {
		if tunnel == "" {
			continue
		}
		cfg, err := a.client.TunnelConfig(ctx, c.Account, tunnel)
		if errors.Is(err, cloudflare.ErrNotFound) { // den Tunnel gibt es nicht mehr
			cfg, err = &cloudflare.TunnelConfig{}, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, warpPaths([]string{c.Host}, c.Zone, cfg.Ingress, recs, tunnel)...)
	}
	return uniqueStrings(out), nil
}

// warpPaths nennt, was unter einem der Namen zu diesem Tunnel führt. Ein Ziel oder DNS-Eintrag genau für den Namen zählt für sich
// allein. Platzhalter („*.firma.de“), die letzte Regel für alles und Umwege über andere Namen zählen, sobald der ganze Weg offen ist:
// Der Name kommt am Tunnel an, und dort nimmt ihn eine Regel mit einem Dienst dahinter. Ein Umweg über eine fremde Domain ist von
// hier nicht zu verfolgen und gilt als offen.
func warpPaths(names []string, zone string, in []cloudflare.Ingress, recs []cloudflare.Record, tunnel string) (out []string) {
	for _, n := range names {
		reach := false // kommt der Name am Tunnel an?
		var exact, wide []string
		for _, r := range warpNameRecs(recs, n) {
			switch direct, far := warpToTunnel(recs, r, zone, tunnel, 0); {
			case direct && cfSameHost(r.Name, n):
				exact, reach = append(exact, "DNS-Eintrag „"+r.Name+"“"), true
			case direct || far:
				wide, reach = append(wide, "DNS-Eintrag „"+r.Name+"“"), true
			}
		}
		for _, x := range in {
			own := x.Hostname != "" && cfSameHost(x.Hostname, n)
			if !own && x.Hostname != "" && cfWildcardRule([]cloudflare.Ingress{x}, n) == nil {
				continue
			}
			if !strings.HasPrefix(x.Service, "http_status:") {
				if own || reach {
					exact = append(append(exact, "Ziel im Tunnel „"+firstNonEmpty(x.Hostname, "alle übrigen Namen")+x.Path+"“"), wide...)
				}
			}
			if x.Path == "" { // danach kommt für diesen Namen keine Regel mehr
				break
			}
		}
		out = append(out, exact...)
	}
	return uniqueStrings(out)
}

// warpNameRecs: die Einträge, die für einen Namen gelten: seine eigenen, sonst die des nächsten Platzhalters.
func warpNameRecs(recs []cloudflare.Record, name string) (out []cloudflare.Record) {
	for try := name; ; {
		for _, r := range recs {
			if cfSameHost(r.Name, try) && (r.Type == "CNAME" || r.Type == "A" || r.Type == "AAAA") {
				out = append(out, r)
			}
		}
		_, up, more := strings.Cut(strings.TrimPrefix(try, "*."), ".")
		if len(out) > 0 || !more {
			return out
		}
		try = "*." + up
	}
}

// warpToTunnel folgt einem Eintrag: direct = er endet an diesem Tunnel, far = er führt in eine fremde Domain oder nimmt kein Ende.
func warpToTunnel(recs []cloudflare.Record, r cloudflare.Record, zone, tunnel string, deep int) (direct, far bool) {
	to := strings.ToLower(strings.TrimSuffix(r.Content, "."))
	switch {
	case r.Type != "CNAME":
		return false, false
	case cfSameHost(to, tunnel+cfTunnelSuffix):
		return true, false
	case strings.HasSuffix(to, cfTunnelSuffix): // ein anderer Tunnel
		return false, false
	case deep > 10, !cfSameHost(to, zone) && !strings.HasSuffix(to, "."+strings.ToLower(zone)):
		return false, true
	}
	for _, x := range warpNameRecs(recs, to) {
		d, f := warpToTunnel(recs, x, zone, tunnel, deep+1)
		direct, far = direct || d, far || f
	}
	return direct, far
}

// warpUsedElsewhere: Nutzt eine andere Anwendung die Regel oder Geräteprüfung?
func warpUsedElsewhere(apps []cloudflare.AccessApp, c warpState, uses func(cloudflare.AccessPolicy) bool) bool {
	return slices.ContainsFunc(apps, func(x cloudflare.AccessApp) bool { return !c.onlyOurs(x) && slices.ContainsFunc(x.Policies, uses) })
}

// warpCloseStart schaltet aus. Der Eingang geht sofort zu, auch wenn gerade noch etwas anderes läuft, und bleibt es, bis „wird
// geschlossen“ gespeichert ist. Lässt es sich nicht speichern, kommt ein Fehler; der Lauf versucht es jede Minute erneut.
func (h *Handler) warpCloseStart(ctx context.Context, why string) error {
	h.warpShut.Store(time.Now().UnixNano())
	h.warpStop.Add(1)
	h.warpGateForget() // offene Verbindungen enden sofort
	ctx = context.WithoutCancel(ctx)
	if err := h.warpCloseWant(ctx, why); err != nil {
		h.warpStop.Add(-1)
		componentLog("warp").Error().Str("fehler", plainErr(err)).Msg("ausschalten nicht gespeichert")
		return warpErr(ctx, "Der Zugang ist auf diesem Server gesperrt, das Ausschalten ließ sich aber nicht speichern. Das PDH versucht es jede Minute erneut. Bis dahin das PDH nicht neu starten.")
	}
	h.warpShut.Store(0)
	go func() {
		h.warpMu.Lock()
		defer h.warpMu.Unlock()
		h.warpStop.Add(-1)
		c, err := h.warpLoadE(ctx)
		if err != nil {
			componentLog("warp").Error().Err(err).Msg("ausschalten: stand lesen")
			return
		}
		if c.Active() {
			_ = h.warpClose(ctx, &c, why)
		}
	}()
	return nil
}

// warpCloseWant speichert „wird geschlossen“, ohne auf ein laufendes Einschalten zu warten: Dessen nächster Schritt scheitert dann.
func (h *Handler) warpCloseWant(ctx context.Context, why string) (err error) {
	for range 5 {
		if err = h.warpMine(ctx); err != nil {
			return err
		}
		c, lerr := h.warpLoadE(ctx)
		if lerr != nil {
			return lerr
		}
		if !c.Active() || c.Phase == warpClosing {
			return nil
		}
		c.Phase, c.Why, c.Step = warpClosing, why, ""
		if err = h.warpSave(ctx, &c); !errors.Is(err, errWarpMoved) {
			return err
		}
	}
	return err
}

// ── Lauf ──────────────────────────────────────────────────────────────────

// StartWarp: jede Minute; ohne eingerichteten Zugang geschieht nichts.
func (h *Handler) StartWarp(ctx context.Context) {
	go func() {
		t := time.NewTicker(warpTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.warpOnce(ctx, time.Now())
			}
		}
	}()
}

// warpOnce hält den Zugang geschlossen, wo er geschlossen gehört, und verengt die Regel. Er öffnet und erweitert nie.
func (h *Handler) warpOnce(ctx context.Context, now time.Time) {
	if h.db == nil && h.warpStore == nil || h.Mirror().On || h.MaintLocked() {
		return
	}
	if !h.warpMu.TryLock() { // Ein- oder Ausschalten läuft
		return
	}
	defer h.warpMu.Unlock()
	c, err := h.warpLoadE(ctx)
	if err != nil {
		componentLog("warp").Warn().Err(err).Msg("stand lesen")
		return
	}
	defer func() { h.warpWarnSet(c) }()
	if !c.Active() && c.Host == "" && len(c.Rest) == 0 { // nie eingeschaltet
		h.warpShut.Store(0)
		return
	}
	if h.warpMine(ctx) != nil {
		return
	}
	if at := h.warpShut.Load(); at > 0 { // ein Ausschalten, das sich nicht speichern ließ
		switch {
		case !c.Active() || c.Phase == warpClosing || c.At.UnixNano() > at: // erledigt, oder danach am anderen Server neu eingeschaltet
			h.warpShut.CompareAndSwap(at, 0)
		default:
			_ = h.warpClose(ctx, &c, "")
			return
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	switch c.Phase {
	case warpOpening: // niemand arbeitet mehr daran
		c.Err = "Das Einschalten wurde unterbrochen (Neustart oder Serverwechsel)"
		_ = h.warpClose(ctx, &c, "Das Einschalten wurde unterbrochen")
		return
	case warpClosing:
		_ = h.warpClose(ctx, &c, c.Why)
		return
	case warpOpen:
		if now.Sub(c.RuleTry) >= warpRuleEvery || c.RuleErr != "" || !h.warpNarrow(ctx, c) {
			h.warpRuleCheck(ctx, &c, now)
			if !c.Open() {
				return
			}
		}
		every := warpProbeAll
		if c.CheckErr != "" {
			every = warpProbeBad
		}
		if now.Sub(c.CheckAt) >= every {
			h.warpProbeNote(ctx, &c, now)
			if !c.Open() {
				return
			}
		}
		if now.Sub(c.ListAt) >= warpListEvery {
			h.warpListNote(ctx, &c, now)
		}
	}
	if now.Sub(c.RestAt) >= warpRestEvery {
		h.warpRestNote(ctx, &c, now)
	}
}

// warpNarrow: Stehen in der Regel nur noch Personen, die auch zugelassen sind?
func (h *Handler) warpNarrow(ctx context.Context, c warpState) bool {
	ps, err := h.warpPeople(ctx)
	if err != nil {
		return true // beim nächsten Mal; der Eingang im PDH lässt ohne lesbare Liste niemanden herein
	}
	ok := warpEmails(ps)
	return !slices.ContainsFunc(c.Emails, func(e string) bool { return !slices.Contains(ok, e) })
}

// warpRuleCheck (unter warpMu) sieht die Zugriffsregel nach, nimmt nicht mehr Zugelassene heraus und schließt, wenn sie gelockert ist.
func (h *Handler) warpRuleCheck(ctx context.Context, c *warpState, now time.Time) {
	ps, err := h.warpPeople(ctx)
	if err != nil {
		return
	}
	ok := warpEmails(ps)
	if len(ok) == 0 {
		_ = h.warpClose(ctx, c, "Es ist niemand mehr zugelassen")
		return
	}
	c.RuleTry = now
	a, err := h.warpAccess(ctx)
	g := warpRule{err: err}
	if err == nil {
		g = h.warpReadRule(ctx, a, *c, true)
	}
	switch {
	case g.err != nil:
		c.RuleErr = plainErr(g.err)
	case g.bad != "":
		_ = h.warpClose(ctx, c, "Der Schutz bei Cloudflare ist verändert worden. "+g.bad)
		return
	default:
		c.RuleAt, c.RuleErr, c.RuleNote = now, "", g.note
		if g.note == "" {
			c.RuleTold = false
			less := slices.DeleteFunc(slices.Clone(c.Emails), func(e string) bool { return !slices.Contains(ok, e) })
			switch {
			case len(less) == 0:
				_ = h.warpClose(ctx, c, "In der Zugriffsregel steht niemand mehr, der zugelassen ist")
				return
			case len(less) < len(c.Emails):
				if err := h.warpWriteRule(ctx, a, c, less); err != nil {
					c.RuleErr = plainErr(err)
				}
			}
		}
	}
	tell := c.RuleNote != "" && !c.RuleTold
	c.RuleTold = c.RuleTold || tell
	if err := h.warpSave(ctx, c); err == nil && tell {
		h.warpSay(ctx, *c, "⚠️ **Cloudflare-Geräte:** "+c.RuleNote+". Ins PDH kommt weiter nur, wer hier zugelassen ist. Mit „Regel neu schreiben“ (Netzwerk › Cloudflare-Geräte) gilt wieder die Liste des PDH.")
	}
}

// warpProbeNote (unter warpMu) prüft von außen. Kam eine Antwort ohne Anmeldung, wird sofort geschlossen.
func (h *Handler) warpProbeNote(ctx context.Context, c *warpState, now time.Time) {
	g := h.warpProbe(ctx, *c)
	c.CheckAt, c.CheckErr = now, g.Err
	if g.Err == "" {
		c.CheckBad = 0
	} else {
		c.CheckBad++
	}
	if g.Open {
		_ = h.warpClose(ctx, c, g.Err)
		return
	}
	if err := h.warpSave(ctx, c); err == nil && c.CheckBad == warpProbeMax {
		h.warpSay(ctx, *c, "⚠️ **Cloudflare-Geräte:** Die Probe von außen gelingt nicht: "+g.Err+". Bis sie wieder gelingt, kommt über Cloudflare niemand herein. Bitte unter Netzwerk › Cloudflare-Geräte nachsehen.")
	}
}

// ── Reste ─────────────────────────────────────────────────────────────────

// warpRestNote (unter warpMu) sucht bei Cloudflare nach Teilen mit dem Kennzeichen des PDH, die nicht zum jetzigen Zugang gehören,
// etwa nach einem Ausfall mitten im Einschalten. Sie werden nur gemeldet.
func (h *Handler) warpRestNote(ctx context.Context, c *warpState, now time.Time) {
	a, zone, recs, cfg, err := h.cfLookAround(ctx)
	if err != nil || a == nil {
		return
	}
	var rest []string
	away := map[string]bool{} // Marken eines anderen PDH in derselben Domain (anderer Tunnel): gehen dieses nichts an
	mark := func(name string) string { return name[strings.LastIndex(name, " ")+1:] }
	for _, r := range recs {
		if strings.HasPrefix(r.Comment, warpMarkPrefix) && !cfSameHost(r.Content, a.tunnel+cfTunnelSuffix) {
			away[mark(r.Comment)] = true
		}
	}
	for _, r := range recs {
		if strings.HasPrefix(r.Comment, warpMarkPrefix) && cfSameHost(r.Content, a.tunnel+cfTunnelSuffix) && !(c.Active() && c.ownRecord(r)) {
			rest = append(rest, "DNS-Eintrag „"+r.Name+"“")
		}
	}
	auds := slices.DeleteFunc(append([]string{c.AUD}, c.OldAUD...), func(s string) bool { return s == "" })
	for _, x := range cfg.Ingress {
		if slices.ContainsFunc(x.Access().AudTag, func(s string) bool { return slices.Contains(auds, s) }) && !(c.Active() && c.ownIngress(x)) {
			rest = append(rest, "Ziel im Tunnel „"+x.Hostname+"“")
		}
	}
	named := c.reserved()
	if c.Active() { // das Eigene des laufenden Zugangs prüft warpReadRule
		named = warpFormer(*c, c.Host)
	}
	look := warpPaths(slices.DeleteFunc(slices.Clone(c.Look), func(n string) bool { return cfSameHost(n, c.Host) || h.warpHostTaken(ctx, n) }), zone.Name, cfg.Ingress, recs, a.tunnel)
	rest = append(append(rest, look...), warpPaths(named, zone.Name, cfg.Ingress, recs, a.tunnel)...) // ohne Kennzeichen, aber unter einem reservierten Namen
	apps, err := a.client.AccessApps(ctx, a.account)
	if err != nil {
		return
	}
	for _, x := range apps {
		if strings.HasPrefix(x.Name, warpNamePrefix) && !away[mark(x.Name)] && !(c.Active() && c.ownApp(x)) {
			rest = append(rest, "Anwendung „"+x.Name+"“")
		}
	}
	ps, err := a.client.ReusablePolicies(ctx, a.account)
	if err != nil {
		return
	}
	for _, p := range ps {
		if strings.HasPrefix(p.Name, warpNamePrefix) && !away[mark(p.Name)] && !(c.Active() && c.ownPolicy(p)) {
			rest = append(rest, "Zugriffsregel „"+p.Name+"“")
		}
	}
	rules, err := a.client.PostureRules(ctx, a.account)
	if err != nil {
		return
	}
	for _, p := range rules {
		if strings.HasPrefix(p.Name, warpMarkPrefix) && !away[mark(p.Name)] && !(c.Active() && (c.ownPosture(p) || p.ID == c.PostureID)) {
			rest = append(rest, "Geräteprüfung „"+p.Name+"“")
		}
	}
	slices.Sort(rest)
	rest = slices.Compact(rest)
	fresh := len(rest) > 0 && !slices.Equal(rest, c.Rest)
	if c.Rest, c.RestAt = rest, now; len(look) == 0 {
		c.Look = nil
	}
	if err := h.warpSave(ctx, c); err == nil && fresh {
		h.warpSay(ctx, *c, "⚠️ **Cloudflare-Geräte:** Bei Cloudflare steht noch etwas mit dem Kennzeichen oder unter einem reservierten Namen des PDH, das nicht zum jetzigen Zugang gehört: "+strings.Join(rest, ", ")+". Das PDH löscht es nicht. Bitte dort prüfen; gehört es zu keinem anderen PDH, von Hand entfernen.")
	}
}

// ── Meldungen ─────────────────────────────────────────────────────────────

// warpWarnSet hält die Warnung der Statusleiste aktuell.
func (h *Handler) warpWarnSet(c warpState) {
	w := ""
	switch {
	case c.Phase == warpClosing && c.CloseErr != "":
		w = "Cloudflare-Geräte: Der Zugang ist zu, bei Cloudflare aber noch nicht ganz abgebaut."
	case c.Resting(time.Now()):
		w = "Cloudflare-Geräte: Der Zugang ruht, der Schutz bei Cloudflare lässt sich nicht prüfen."
	case c.Open() && c.RuleNote != "":
		w = "Cloudflare-Geräte: Die Zugriffsregel wurde bei Cloudflare geändert."
	case c.Open() && c.CheckErr != "":
		w = "Cloudflare-Geräte: Die Probe von außen gelingt nicht."
	case len(c.Rest) > 0:
		w = "Cloudflare-Geräte: Bei Cloudflare steht noch ein unklarer Rest."
	}
	h.warpWarn.Store(w)
}

// warpWarnFor: die Warnung nur für Personen, die die Seite sehen dürfen.
func (h *Handler) warpWarnFor(r *http.Request) string {
	w, _ := h.warpWarn.Load().(string)
	if w == "" {
		return ""
	}
	u := h.cfdSessionUser(r)
	if u == nil || !h.warpMayView(r.WithContext(context.WithValue(r.Context(), "user", u))) {
		return ""
	}
	return tr(gateLang(r), w)
}

// warpSay: Nachricht an alle, die den Zugang schalten dürfen, und an die Person, die eingeschaltet hat.
func (h *Handler) warpSay(ctx context.Context, c warpState, body string) {
	if h.warpTell != nil {
		h.warpTell(ctx, body)
		return
	}
	if h.db == nil {
		return
	}
	ids := h.usersWithPerm(ctx, permWarp, "")
	if c.By != "" {
		ids = append(ids, c.By)
	}
	h.systemNotify(ctx, uniqueStrings(ids), body)
}

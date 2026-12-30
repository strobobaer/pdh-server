package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Zugang zum Kennwort-Tresor über Cloudflare: Öffnen, Schließen und der Lauf jede Minute (Grundsätze: vault_cf.go).

const (
	vaultCFTick      = time.Minute
	vaultCFOpenMax   = 6 * time.Minute
	vaultCFCloseMax  = 3 * time.Minute
	vaultCFCheckAll  = 6 * time.Hour
	vaultCFCheckBad  = 10 * time.Minute // nach einer nicht gelungenen Prüfung
	vaultCFLookEvery = 24 * time.Hour
	vaultCFGiveUp    = 24 * time.Hour // so lange ohne gelungene Prüfung bleibt der Zugang höchstens offen
	vaultCFSwapWhy   = "Serverwechsel im Ausfallschutz-Verbund"
)

// Variablen für Tests.
var (
	vaultCFAgentWait = time.Minute // so lange wartet das PDH auf den Eingang am Server
	vaultCFAgentStep = time.Second
)

var errVaultCFNotActive = errors.New("Dieser Server ist im Verbund nicht mehr sicher der aktive")

var errVaultCFBusy = errors.New("Am Zugang von außen wird gerade gearbeitet. Bitte einen Moment warten.")

// ── Eingang am Server ─────────────────────────────────────────────────────

// vaultCFGate öffnet oder schließt den Eingang am Server und wartet, bis der Agent es bestätigt. Beim Schließen wiederholt es
// den Auftrag, weil gerade ein anderer laufen kann.
func (h *Handler) vaultCFGate(ctx context.Context, open bool, stop func() error) (port int, err error) {
	ctx, cancel := context.WithTimeout(ctx, vaultCFAgentWait)
	defer cancel()
	path := "/v1/vault/tunnel/close"
	if open {
		path = "/v1/vault/tunnel/open"
		if err := h.agentJSON(ctx, http.MethodPost, path, map[string]any{}, nil); err != nil {
			return 0, err
		}
	}
	last := errors.New("Der Update-Agent hat nicht rechtzeitig geantwortet")
	for {
		if !open {
			if err := h.agentJSON(ctx, http.MethodPost, path, map[string]any{}, nil); err != nil && ctx.Err() == nil {
				last = err
			}
		}
		st, err := h.vaultStatusGet(ctx)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				last = err
			}
		case open && (st.Job.Running || st.Pending):
		case open && (st.Job.Error != "" || st.State.GateErr != "" || st.State.GateOpen || st.Tunnel == 0):
			// Zuerst der Auftrag, dann der Anschluss: Ein Eingang ohne bestandene Sperrprüfung zählt nicht
			return 0, errors.New(firstNonEmpty(st.Job.Error, st.State.GateErr, "Der Eingang am Server ließ sich nicht öffnen"))
		case open:
			return st.Tunnel, nil
		case !open && st.Tunnel == 0 && !st.Job.Running:
			return 0, nil
		case !open && !st.Job.Running && st.Job.Error != "":
			last = errors.New(st.Job.Error)
		}
		if open && stop != nil {
			if err := stop(); err != nil {
				return 0, err
			}
		}
		select {
		case <-ctx.Done():
			return 0, last
		case <-time.After(vaultCFAgentStep):
		}
	}
}

// ── Öffnen ────────────────────────────────────────────────────────────────

// vaultCFOpenStart prüft Rechte, Bestätigung und Voraussetzungen und stößt das Öffnen an; den Verlauf zeigt die Karte.
func (h *Handler) vaultCFOpenStart(r *http.Request) error {
	ctx, u := r.Context(), getUser(r)
	if !h.vaultCFMu.TryLock() {
		return errVaultCFBusy
	}
	started := false
	defer func() {
		if !started {
			h.vaultCFMu.Unlock()
		}
	}()
	c, err := h.vaultCFLoadE(ctx)
	if err != nil {
		return errors.New("Der Stand des Zugangs ist gerade nicht lesbar")
	}
	if c.Active() {
		return errors.New("Der Zugang von außen ist schon eingeschaltet oder wird gerade geschlossen")
	}
	st, err := h.vaultStatusGet(ctx)
	if err != nil {
		return err
	}
	node := h.sshHAState(ctx)
	if why := h.vaultCFBlock(ctx, st, node, c, h.vaultPeopleLoad(ctx), time.Now()); len(why) > 0 {
		return errors.New(strings.Join(why, "\n"))
	}
	if hint := h.vaultConfirm(r, u); hint != "" { // zuletzt: Ein Fehlversuch zählt nur, wenn sonst alles stimmt
		return errors.New(hint)
	}
	c = vaultCF{Phase: vaultCFOpening, Host: st.State.Name, By: u.ID, At: time.Now(), Swept: c.Swept, Left: c.Left, Step: "Eingang am Server"}
	if node.Cluster {
		c.Binding = node.Key()
	}
	if err := h.vaultCFSave(ctx, c); err != nil {
		return err
	}
	started = true
	bg := context.WithoutCancel(ctx)
	go func() {
		defer h.vaultCFMu.Unlock()
		h.vaultCFOpenRun(bg, c)
	}()
	return nil
}

// vaultCFStopped: Das Öffnen bricht ab, sobald jemand schließen will oder der Server die Rolle abgibt.
func (h *Handler) vaultCFStopped() error {
	switch {
	case h.vaultCFStop.Load() > 0:
		return errors.New("Das Einschalten wurde abgebrochen")
	case h.sshGiving():
		return errors.New("Der Server gibt gerade die Rolle ab")
	}
	return nil
}

// vaultCFOpenRun (unter vaultCFMu) öffnet Schritt für Schritt; bei jedem Fehler schließt es wieder alles.
func (h *Handler) vaultCFOpenRun(ctx context.Context, c vaultCF) {
	lg := componentLog("tresor")
	octx, cancel := context.WithTimeout(ctx, vaultCFOpenMax)
	err := h.vaultCFOpenSteps(octx, &c)
	cancel()
	if err == nil {
		lg.Info().Str("name", c.Host).Msg("zugang von außen eingeschaltet")
		h.vaultCFWarnSet(c)
		h.vaultCFSay(ctx, c, "🌐 **Kennwort-Tresor:** Der Tresor ist jetzt auch von unterwegs erreichbar ("+c.URL()+"). Ausschalten: Server-Einstellungen › Kennwort-Tresor, „Zugang von außen“.")
		return
	}
	lg.Warn().Str("name", c.Host).Str("fehler", plainErr(err)).Msg("zugang von außen nicht eingeschaltet")
	c.Phase, c.Err = vaultCFOpening, plainErr(err) // auch wenn „offen“ schon gespeichert war
	_ = h.vaultCFClose(ctx, &c, "Das Einschalten ist nicht gelungen")
}

// vaultCFActive: Handelt noch der Server, der bei Cloudflare handeln darf? bind = die Amtszeit, in der geöffnet wird („“ = egal).
func (h *Handler) vaultCFActive(ctx context.Context, bind string) error {
	if node := h.sshHAState(ctx); node.Cluster && (!node.Sure() || bind != "" && node.Key() != bind) || !node.Cluster && bind != "" {
		return errVaultCFNotActive
	}
	return nil
}

func (h *Handler) vaultCFOpenSteps(ctx context.Context, c *vaultCF) error {
	mine := func() error {
		if err := h.vaultCFStopped(); err != nil {
			return err
		}
		return h.vaultCFActive(ctx, c.Binding)
	}
	step := func(s string) error {
		if err := mine(); err != nil {
			return err
		}
		c.Step = s
		return h.vaultCFSave(ctx, *c)
	}
	// Vorher nachsehen: Steht unter dem Namen schon etwas Fremdes, wird gar nichts geöffnet
	a, err := h.sshAccess(ctx)
	if err != nil {
		return err
	}
	zone, err := a.client.ZoneByName(ctx, a.zone)
	if err != nil {
		return err
	}
	c.Zone, c.Account, c.Tunnel = zone.Name, a.account, a.tunnel
	recs, err := a.client.Records(ctx, zone.ID)
	if err != nil {
		return err
	}
	haveDNS := false
	for _, r := range recs {
		if !cfSameHost(r.Name, c.Host) || r.Type != "A" && r.Type != "AAAA" && r.Type != "CNAME" {
			continue
		}
		if !c.ownRecord(r) {
			return fmt.Errorf("Bei Cloudflare gibt es für %s schon einen Eintrag (%s auf %s). Bitte dort zuerst entfernen", c.Host, r.Type, r.Content)
		}
		haveDNS = true
	}
	st, err := h.vaultStatusGet(ctx)
	if err != nil {
		return err
	}
	ports := st.vaultPorts()
	free := func(list []cloudflare.Ingress) error { // auch ein Ziel, das wie ein eigenes aussieht: Bei „zu“ gehört dort keines hin
		if past := vaultCFForeign(list, vaultCF{}, ports); len(past) > 0 {
			c.Foreign = past
			return errors.New(vaultCFPast(past))
		}
		if msg := sshIngressTaken(ctxLang(ctx), list, c.Host); msg != "" {
			return errors.New(msg)
		}
		return nil
	}
	cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
	if err == nil {
		err = free(cfg.Ingress)
	}
	if err != nil {
		return err
	}

	if err := step("Eingang am Server"); err != nil {
		return err
	}
	if c.Port, err = h.vaultCFGate(ctx, true, h.vaultCFStopped); err != nil {
		return err
	}
	service := c.service()
	if ports = append(ports, c.Port); !vaultCFService(service) {
		return errors.New("Der Update-Agent hat einen unerwarteten Eingang gemeldet")
	}

	// Sperrregel bei Cloudflare: zweite Schranke. Fehlt sie, bleibt die Sperre am Server.
	c.Rule = true
	if err := step("Sperrregel bei Cloudflare"); err != nil {
		return err
	}
	if err := vaultCFAddRule(ctx, a, zone.ID, *c); err != nil {
		if errors.Is(err, cloudflare.ErrAuth) {
			c.Rule = false
			c.RuleNote = "Dem API-Token fehlt das Recht „Zone WAF: Bearbeiten“."
		} else {
			c.RuleNote = plainErr(err)
		}
	}

	c.Ingress = true
	if err := step("Ziel im Tunnel"); err != nil {
		return err
	}
	if err := func() error {
		cfTunnelMu.Lock()
		defer cfTunnelMu.Unlock()
		cfg, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
		if err == nil {
			err = free(cfg.Ingress)
		}
		if err != nil {
			return err
		}
		head, _ := json.Marshal(map[string]string{"httpHostHeader": c.Host})
		cfg.Ingress = cfSetIngress(cfg.Ingress, "", cloudflare.Ingress{Hostname: c.Host, Service: service, OriginRequest: head})
		if err := mine(); err != nil { // der Schreibzugriff ersetzt die ganze Liste
			return err
		}
		if err := a.client.PutTunnelConfig(ctx, a.account, a.tunnel, cfg); err != nil {
			return err
		}
		after, err := a.client.TunnelConfig(ctx, a.account, a.tunnel)
		if err == nil && !slices.ContainsFunc(after.Ingress, c.ownIngress) {
			err = errors.New("Das Ziel im Tunnel wurde gleichzeitig von anderer Stelle geändert. Bitte noch einmal versuchen")
		}
		return err
	}(); err != nil {
		return err
	}

	c.DNS = true
	if err := step("DNS-Name"); err != nil {
		return err
	}
	if !haveDNS {
		if _, err := a.client.CreateRecord(ctx, zone.ID, cloudflare.Record{Type: "CNAME", Name: c.Host, Content: a.tunnel + cfTunnelSuffix, Proxied: true, TTL: 1, Comment: vaultCFComment}); err != nil {
			return err
		}
	}

	if err := step("Prüfung von außen"); err != nil {
		return err
	}
	g, err := h.vaultCFOutsideWait(ctx, c.Host, h.vaultCFStopped)
	switch {
	case err != nil:
		return err
	case g.Err != "":
		return errors.New("Prüfung von außen nicht bestanden: " + g.Err)
	}

	// Ist dieser Server noch der aktive, in derselben Amtszeit?
	if err := h.vaultCFActive(ctx, c.Binding); err != nil {
		return err
	}
	c.Phase, c.Step, c.CheckAt, c.CheckErr, c.CheckBad, c.BadSince = vaultCFOpen, "", time.Now(), "", 0, time.Time{}
	if err := h.vaultCFSave(ctx, *c); err != nil {
		return err
	}
	return h.vaultCFStopped() // zuletzt: Wer danach schließen will, findet „offen“ gespeichert
}

func vaultCFAddRule(ctx context.Context, a *cfAccess, zoneID string, c vaultCF) error {
	set, rules, err := a.client.CustomRules(ctx, zoneID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(rules, func(x cloudflare.CustomRule) bool { return c.ownRule(x) && (x.Enabled == nil || *x.Enabled) }) {
		return nil
	}
	return a.client.AddCustomRule(ctx, zoneID, set, vaultCFBlockRule(c.Host))
}

func vaultCFDropRule(ctx context.Context, a *cfAccess, c vaultCF) error {
	zone, err := a.client.ZoneByName(ctx, c.Zone)
	if err != nil {
		return err
	}
	set, rules, err := a.client.CustomRules(ctx, zone.ID)
	if err != nil {
		return err
	}
	for _, x := range rules {
		if c.ownRule(x) && x.ID != "" {
			if err := a.client.DeleteCustomRule(ctx, zone.ID, set, x.ID); err != nil && !errors.Is(err, cloudflare.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// ── Schließen ─────────────────────────────────────────────────────────────

// vaultCFClose (unter vaultCFMu) schließt: Eingang am Server, Ziel im Tunnel, DNS-Name, Sperrregel. Erst wenn alles nachgesehen
// ist, gilt der Zugang als zu; sonst bleibt „wird geschlossen“, und der Lauf wiederholt es jede Minute. Ein Fehler an einer
// Stelle hält die anderen nicht auf: Jede davon trennt den Tresor schon vom Internet.
func (h *Handler) vaultCFClose(ctx context.Context, c *vaultCF, why string) error {
	lg := componentLog("tresor")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), vaultCFCloseMax)
	defer cancel()
	wasOpen, first := c.Phase == vaultCFOpen, c.Phase != vaultCFClosing
	if first {
		c.Phase, c.Why, c.Step = vaultCFClosing, why, ""
		if err := h.vaultCFSave(ctx, *c); err != nil { // trotzdem schließen; der Lauf findet „offen“ und holt es nach
			lg.Error().Str("fehler", plainErr(err)).Msg("„wird geschlossen“ merken")
		}
	}
	var errs []string
	away := false // die Rolle ist weg: Bei Cloudflare räumt der andere Server auf
	add := func(what string, err error) {
		away = away || errors.Is(err, errVaultCFNotActive)
		errs = append(errs, what+": "+plainErr(err))
	}
	if _, err := h.vaultCFGate(ctx, false, nil); err != nil {
		add("Eingang am Server", err)
	}
	if c.Ingress || c.DNS || c.Rule {
		var a *cfAccess
		err := h.vaultCFActive(ctx, "")
		if err == nil {
			a, err = h.sshAccess(ctx)
		}
		if err == nil && a.account != c.Account {
			err = errors.New("Der Tunnel-Token gehört zu einem anderen Cloudflare-Konto als beim Einschalten")
		}
		if err != nil {
			add("Cloudflare", err)
		} else {
			if c.Ingress {
				if err := cfDropIngress(ctx, a, c.Tunnel, c.ownIngress); err != nil {
					add("Ziel im Tunnel", err)
				} else {
					c.Ingress = false
				}
			}
			if c.DNS {
				err := h.vaultCFActive(ctx, "")
				if err == nil {
					err = cfDropDNS(ctx, a, c.Zone, c.ownRecord)
				}
				if err != nil {
					add("DNS-Name", err)
				} else {
					c.DNS = false
				}
			}
			// Die Sperrregel fällt zuletzt. Fehlt dem Token dafür das Recht, bleibt sie stehen und vorgemerkt: Sie sperrt nur.
			if c.Rule && !c.Ingress && !c.DNS {
				switch err := vaultCFDropRule(ctx, a, *c); {
				case errors.Is(err, cloudflare.ErrAuth):
					c.Rule, c.Left = false, c.leftRule()
				case err != nil:
					add("Sperrregel", err)
				default:
					c.Rule = false
					if c.Left != nil && cfSameHost(c.Left.Host, c.Host) {
						c.Left = nil
					}
				}
			}
		}
	}
	if len(errs) > 0 {
		msg := strings.Join(errs, "; ")
		told := c.CloseTold
		c.CloseErr, c.CloseTold = msg, told || !away
		_ = h.vaultCFSave(ctx, *c)
		h.vaultCFWarnSet(*c)
		lg.Warn().Str("grund", c.Why).Str("fehler", msg).Msg("zugang von außen wird noch geschlossen")
		if !told && !away {
			h.vaultCFSay(ctx, *c, "⚠️ **Kennwort-Tresor:** Der Zugang von außen wird noch geschlossen ("+c.Why+"). Offen ist: "+msg+". Das PDH versucht es jede Minute erneut. Von Hand geht es bei Cloudflare: das Ziel "+c.Host+" im Tunnel und den DNS-Eintrag mit dem Vermerk „"+vaultCFComment+"“ löschen.")
		}
		return errors.New(msg)
	}
	next := vaultCF{Host: c.Host, Err: c.Err, ClosedAt: time.Now(), ClosedWhy: c.Why, Swept: c.Swept, Rest: c.Rest, Foreign: c.Foreign, Left: c.Left}
	if err := h.vaultCFSave(ctx, next); err != nil {
		h.vaultCFWarnSet(*c)
		return err
	}
	lg.Info().Str("grund", c.Why).Msg("zugang von außen geschlossen")
	if (wasOpen || c.CloseTold) && c.Why != "" {
		h.vaultCFSay(ctx, *c, "🔒 **Kennwort-Tresor:** Der Zugang von außen ist geschlossen. Grund: "+c.Why+". Im Haus und im Tailnet läuft der Tresor weiter wie bisher. Wieder einschalten geht nur von Hand: Server-Einstellungen › Kennwort-Tresor.")
	}
	*c = next
	h.vaultCFWarnSet(next)
	return nil
}

func (c vaultCF) leftRule() *vaultCF { return &vaultCF{Host: c.Host, Zone: c.Zone, Account: c.Account} }

// vaultCFCloseStart stößt das Schließen an; ein laufendes Öffnen bricht dafür ab. why = "": von Hand. known = der zuletzt
// gelesene Stand (nil = keiner): Er gilt, wenn die Datenbank gerade nicht antwortet.
func (h *Handler) vaultCFCloseStart(ctx context.Context, why string, known *vaultCF) {
	h.vaultCFStop.Add(1)
	ctx = context.WithoutCancel(ctx)
	go func() {
		h.vaultCFMu.Lock()
		defer h.vaultCFMu.Unlock()
		h.vaultCFStop.Add(-1)
		c, err := h.vaultCFLoadE(ctx)
		if err != nil {
			componentLog("tresor").Error().Err(err).Msg("zugang von außen schließen: stand lesen")
			if known == nil { // wenigstens der Eingang am Server; den Rest holt der Lauf nach
				_, _ = h.vaultCFGate(ctx, false, nil)
				return
			}
			c = *known
		}
		if c.Active() {
			_ = h.vaultCFClose(ctx, &c, why)
		}
	}()
}

// vaultCFSwap: pdh-ha meldet einen Rollentausch. Hier wird nur angestoßen, gewartet wird nie.
func (h *Handler) vaultCFSwap(give bool) {
	if h.db == nil && h.vaultCFStore == nil {
		return
	}
	if give {
		h.vaultCFCloseStart(context.Background(), vaultCFSwapWhy, nil)
		return
	}
	go h.vaultCFOnce(context.Background(), time.Now())
}

// ── Lauf ──────────────────────────────────────────────────────────────────

// StartVaultCF: jede Minute; ohne eingerichteten Tresor geschieht nichts.
func (h *Handler) StartVaultCF(ctx context.Context) {
	go func() {
		t := time.NewTicker(vaultCFTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.vaultCFOnce(ctx, time.Now())
			}
		}
	}()
}

// vaultCFOnce hält den Zugang geschlossen, wo er geschlossen gehört. Er öffnet nie.
func (h *Handler) vaultCFOnce(ctx context.Context, now time.Time) {
	if h.db == nil && h.vaultCFStore == nil || h.Mirror().On {
		return
	}
	if !h.vaultCFMu.TryLock() { // Öffnen oder Schließen läuft
		return
	}
	defer h.vaultCFMu.Unlock()
	c, err := h.vaultCFLoadE(ctx)
	if err != nil {
		componentLog("tresor").Warn().Err(err).Msg("zugang von außen: stand lesen")
		return
	}
	rec := h.vaultCFRecord(ctx)
	if !rec.Setup && !c.Active() {
		h.vaultCFWarn.Store("")
		return
	}
	defer func() { h.vaultCFWarnSet(c) }()
	node := h.sshHAState(ctx)
	switch {
	case node.Cluster && !node.Sure(): // nicht sicher aktiv: Der Eingang am Server schließt von selbst
		return
	case c.Active() && node.Cluster && c.Binding != node.Key(), c.Active() && !node.Cluster && c.Binding != "":
		if h.vaultCFClose(ctx, &c, vaultCFSwapWhy) != nil {
			return
		}
	case c.Phase == vaultCFOpening: // niemand arbeitet mehr daran
		c.Err = "Das Einschalten wurde unterbrochen (Neustart des PDH)"
		if h.vaultCFClose(ctx, &c, "Das Einschalten wurde unterbrochen") != nil {
			return
		}
	case c.Phase == vaultCFClosing:
		if h.vaultCFClose(ctx, &c, c.Why) != nil {
			return
		}
	}
	if !rec.Setup && !c.Active() {
		return
	}
	st, err := h.vaultStatusGet(ctx)
	if err != nil { // Agent startet gerade neu
		return
	}
	if node.Cluster && c.Swept != node.Key() {
		h.vaultCFSweep(ctx, &c, node.Key(), st.vaultPorts())
		return
	}
	look := vaultCFLookEvery
	if c.Open() {
		look = vaultCFCheckAll
	}
	if now.Sub(h.vaultCFLooked) >= look || len(c.Rest)+len(c.Foreign) > 0 {
		h.vaultCFLook(ctx, &c, now, st.vaultPorts())
	}
	if !c.Open() {
		if st.Tunnel != 0 && !st.Job.Running && !st.Standby { // Eingang ohne Freigabe, z. B. nach dem Zurückspielen einer Datensicherung
			if _, err := h.vaultCFGate(ctx, false, nil); err != nil {
				componentLog("tresor").Warn().Str("fehler", plainErr(err)).Msg("eingang ohne freigabe schließen")
			}
		}
		return
	}
	if why := vaultCFMustClose(rec, st, h.vaultPeopleLoad(ctx), c, now); why != "" {
		_ = h.vaultCFClose(ctx, &c, why)
		return
	}
	every := vaultCFCheckAll
	if c.CheckErr != "" {
		every = vaultCFCheckBad
	}
	if !st.Job.Running && now.Sub(c.CheckAt) >= every {
		h.vaultCFCheck(ctx, &c, now)
	}
}

func (h *Handler) vaultCFRecord(ctx context.Context) vaultRecord {
	if h.db == nil { // nur Tests
		return vaultRecord{Setup: true}
	}
	return h.vaultRecordLoad(ctx)
}

// vaultCFMustClose: warum ein offener Zugang nicht offen bleiben darf; "" = er darf.
func vaultCFMustClose(rec vaultRecord, st vaultStatus, p vaultPeopleState, c vaultCF, now time.Time) string {
	switch {
	case st.State.GateOpen:
		return "Die Sperre der Verwaltungsseite war offen"
	case st.Job.Running: // z. B. Update oder Sicherung: danach wieder ansehen
		return ""
	case !rec.Setup || rec.Off || !st.Installed || !st.State.Live:
		return "Der Tresor ist abgeschaltet"
	case st.State.Name != c.Host:
		return "Der Tresor hat eine andere Adresse bekommen"
	case st.Tunnel != c.Port:
		return "Der Eingang am Server ist geschlossen"
	case st.State.GateErr != "":
		return "Die Sperrprüfung am Server ist nicht gelungen: " + st.State.GateErr
	case len(c.Foreign) > 0:
		return vaultCFPast(c.Foreign)
	case !p.OKAt.IsZero() && now.Sub(p.OKAt) >= vaultCFGiveUp: // Ausgeschiedene kämen sonst weiter hinein
		return "Der Abgleich der Personen gelingt seit 24 Stunden nicht"
	}
	return vaultCFPeopleBad(p)
}

// vaultCFCheck (unter vaultCFMu) prüft von außen und merkt das Ergebnis. Ist eine gesperrte Adresse offen, wird sofort
// geschlossen; gelingt die Prüfung nur nicht, nach 24 Stunden.
func (h *Handler) vaultCFCheck(ctx context.Context, c *vaultCF, now time.Time) {
	g := h.vaultCFOutside(ctx, c.Host)
	c.CheckAt, c.CheckErr = now, g.Err
	if g.Err == "" {
		c.CheckBad, c.BadSince = 0, time.Time{}
	} else if c.CheckBad++; c.BadSince.IsZero() {
		c.BadSince = now
	}
	if g.Open {
		_ = h.vaultCFClose(ctx, c, g.Err)
		return
	}
	if !c.BadSince.IsZero() && now.Sub(c.BadSince) >= vaultCFGiveUp {
		_ = h.vaultCFClose(ctx, c, "Die Prüfung von außen ist seit 24 Stunden nicht gelungen ("+g.Err+")")
		return
	}
	if err := h.vaultCFSave(ctx, *c); err != nil {
		componentLog("tresor").Warn().Str("fehler", plainErr(err)).Msg("prüfung von außen merken")
		return
	}
	if c.CheckBad == 2 {
		h.vaultCFSay(ctx, *c, "⚠️ **Kennwort-Tresor:** Die Prüfung von außen gelingt nicht: "+g.Err+". Bitte in den Server-Einstellungen nachsehen. Gelingt sie 24 Stunden lang nicht, schließt das PDH den Zugang.")
	}
}

// vaultCFSweep (unter vaultCFMu) sieht nach einem Rollentausch bei Cloudflare nach und entfernt, was belegt vom PDH stammt. Die
// Datenbank kann beim Ausfall eine Freigabe nicht mehr gekannt haben.
func (h *Handler) vaultCFSweep(ctx context.Context, c *vaultCF, key string, ports []int) {
	own, rest, foreign, err := h.vaultCFScan(ctx, *c, ports)
	if err != nil {
		componentLog("tresor").Warn().Str("fehler", plainErr(err)).Msg("nach dem serverwechsel bei cloudflare nachsehen")
		return
	}
	for _, x := range own {
		x.Swept, x.Rest, x.Foreign, x.Left, x.Phase = c.Swept, c.Rest, c.Foreign, c.Left, vaultCFOpen
		err := h.vaultCFClose(ctx, &x, vaultCFSwapWhy)
		*c = x
		if err != nil {
			return
		}
	}
	h.vaultCFSeen(ctx, c, rest, foreign, key)
}

// vaultCFLook sieht täglich nach (bei offenem Zugang alle sechs Stunden), ob bei Cloudflare etwas am Tresor vorbei führt. Fremdes
// wird nur gemeldet; der eigene Zugang schließt dann (vaultCFMustClose).
func (h *Handler) vaultCFLook(ctx context.Context, c *vaultCF, now time.Time, ports []int) {
	own, rest, foreign, err := h.vaultCFScan(ctx, *c, ports)
	if err != nil {
		return
	}
	h.vaultCFLooked = now
	if c.Left != nil && !c.Active() { // die Sperrregel, für die beim Schließen das Recht fehlte
		if a, err := h.sshAccess(ctx); err == nil && a.account == c.Left.Account && vaultCFDropRule(ctx, a, *c.Left) == nil {
			next := *c
			if next.Left = nil; h.vaultCFSave(ctx, next) == nil {
				*c = next
			}
		}
	}
	for _, x := range own { // außerhalb eines Rollentauschs kann es auch zu einem zweiten PDH gehören
		rest = append(rest, x.Host)
	}
	h.vaultCFSeen(ctx, c, rest, foreign, c.Swept)
}

func (h *Handler) vaultCFSeen(ctx context.Context, c *vaultCF, rest, foreign []string, key string) {
	slices.Sort(rest)
	if slices.Equal(rest, c.Rest) && slices.Equal(foreign, c.Foreign) && key == c.Swept {
		return
	}
	newRest, newForeign := !slices.Equal(rest, c.Rest) && len(rest) > 0, !slices.Equal(foreign, c.Foreign) && len(foreign) > 0
	next := *c
	next.Rest, next.Foreign, next.Swept = rest, foreign, key
	if err := h.vaultCFSave(ctx, next); err != nil {
		return
	}
	*c = next
	if newForeign {
		h.vaultCFSay(ctx, *c, "⚠️ **Kennwort-Tresor:** "+vaultCFPast(c.Foreign)+". Bitte sofort entfernen (Server-Einstellungen › Cloudflare-Tunnel).")
	}
	if newRest {
		h.vaultCFSay(ctx, *c, "⚠️ **Kennwort-Tresor:** Bei Cloudflare steht für "+c.RestText()+" noch etwas vom Zugang des Tresors, das sich nicht eindeutig diesem PDH zuordnen lässt. Bitte dort prüfen und von Hand entfernen.")
	}
}

// vaultCFWarnSet hält die Warnung der Statusleiste aktuell.
func (h *Handler) vaultCFWarnSet(c vaultCF) {
	w := ""
	switch {
	case len(c.Foreign) > 0:
		w = vaultCFPast(c.Foreign)
	case c.Stuck():
		w = "Der Zugang von außen wird noch geschlossen."
	case c.Open() && c.CheckBad >= 2:
		w = "Die Prüfung von außen gelingt nicht."
	case len(c.Rest) > 0:
		w = "Bei Cloudflare steht noch ein unklarer Rest: " + c.RestText()
	}
	h.vaultCFWarn.Store(w)
}

// vaultCFSay: Nachricht an die Bereichsadministratoren und an die Person, die eingeschaltet hat.
func (h *Handler) vaultCFSay(ctx context.Context, c vaultCF, body string) {
	if h.vaultCFTell != nil {
		h.vaultCFTell(ctx, body)
		return
	}
	ids := h.usersWithPerm(ctx, permVaultAdmin, "")
	if c.By != "" {
		ids = uniqueStrings(append(ids, c.By))
	}
	h.systemNotify(ctx, ids, body)
}

// ── Aktionen der Karte ────────────────────────────────────────────────────

func (h *Handler) vaultCFAction(r *http.Request, act string) (string, error) {
	switch act {
	case "cfopen":
		return "", h.vaultCFOpenStart(r)
	case "cfclose":
		c, err := h.vaultCFLoadE(r.Context())
		if err != nil {
			return "", errors.New("Der Stand des Zugangs ist gerade nicht lesbar")
		}
		if !c.Active() {
			return "Der Zugang von außen ist schon aus.", nil
		}
		h.vaultCFCloseStart(r.Context(), "", &c)
		return "Der Zugang von außen wird geschlossen.", nil
	case "cfdone":
		return h.vaultCFDone(r.Context())
	}
	// cfcheck
	if !h.vaultCFMu.TryLock() {
		return "", errVaultCFBusy
	}
	defer h.vaultCFMu.Unlock()
	c, err := h.vaultCFLoadE(r.Context())
	if err != nil || !c.Open() {
		return "", errors.New("Der Zugang von außen ist nicht eingeschaltet")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute) // auch wenn die Seite zugeht
	defer cancel()
	h.vaultCFCheck(ctx, &c, time.Now())
	h.vaultCFWarnSet(c)
	switch {
	case c.Active() && !c.Open():
		return "", errors.New("Die Prüfung ist nicht bestanden, und der Zugang ist noch nicht geschlossen: " + firstNonEmpty(c.CloseErr, "Der Stand ließ sich nicht speichern") +
			". Das PDH versucht es jede Minute erneut. Am schnellsten geht es bei Cloudflare von Hand: das Ziel " + c.Host + " im Tunnel und den DNS-Eintrag dazu löschen.")
	case !c.Open():
		return "", errors.New("Der Zugang von außen wurde geschlossen. Grund: " + c.ClosedWhy + ".")
	case c.CheckErr != "":
		return "", errors.New("Prüfung von außen nicht gelungen: " + c.CheckErr)
	}
	return "Prüfung von außen bestanden: Der Tresor antwortet, alle gesperrten Adressen sind zu.", nil
}

// vaultCFDone: Jemand hat bei Cloudflare von Hand aufgeräumt, weil das PDH dort nicht mehr hinkommt (Token weg, anderes Konto).
// Der Eingang am Server muss trotzdem nachweislich zu sein. Kommt das PDH später wieder heran, meldet es, was noch steht.
func (h *Handler) vaultCFDone(ctx context.Context) (string, error) {
	if !h.vaultCFMu.TryLock() {
		return "", errVaultCFBusy
	}
	defer h.vaultCFMu.Unlock()
	c, err := h.vaultCFLoadE(ctx)
	if err != nil {
		return "", errors.New("Der Stand des Zugangs ist gerade nicht lesbar")
	}
	if !c.Stuck() {
		return "", errors.New("Hier ist nichts mehr zu erledigen. Bitte die Seite neu laden")
	}
	if err := h.vaultCFActive(ctx, ""); err != nil {
		return "", err
	}
	if h.vaultCFClose(ctx, &c, c.Why) == nil { // inzwischen geht es doch
		return "Der Zugang von außen ist geschlossen.", nil
	}
	if c.Rule {
		c.Left = c.leftRule()
	}
	c.Ingress, c.DNS, c.Rule = false, false, false
	if err := h.vaultCFClose(ctx, &c, c.Why); err != nil {
		return "", errors.New("Noch nicht geschlossen: " + plainErr(err))
	}
	h.vaultCFLooked = time.Time{} // gleich nachsehen, sobald Cloudflare erreichbar ist
	return "Der Zugang von außen gilt als geschlossen. Das PDH sieht bei Cloudflare nach, sobald es dort wieder Zugang hat.", nil
}

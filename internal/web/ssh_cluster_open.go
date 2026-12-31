package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"time"

	"pdh/internal/ha"
	"pdh/internal/integrations/cloudflare"
	"pdh/pkg/database"
)

// SSH im Verbund, Etappe 4: Freischalten über Cloudflare am aktiven Server (Entwurf 2026-12-28-ssh-verbund-design.md, Plan
// 2026-12-31-ssh-verbund-etappe4.md). Mit einem echten Cloudflare-Konto ist das noch nicht erprobt. Deshalb gilt überall „im
// Zweifel zu“: Geöffnet wird nur von Hand und nur, wenn feststeht, dass der andere Server den Zugang nach einem
// Rollentausch auch schließen könnte. Hintergrundläufe schließen nur.

const sshClusterMax = 24 * time.Hour // längste Frist im Verbund

// sshClusterBlock: warum im Verbund nicht freigeschaltet wird, "" = nichts spricht dagegen. Reine Regel zum Stand von pdh-ha;
// st ist der sicher aktive Server (sshHA.Sure).
func sshClusterBlock(lang string, st haStatus) string {
	if st.Update.Active {
		return tr(lang, "Im Verbund läuft gerade ein Update, dabei wechselt die Rolle. Bitte danach freischalten.")
	}
	p := sshPeer(st)
	switch {
	case p == nil:
		return tr(lang, "Der Ausfallschutz meldet keinen zweiten Server, deshalb wird nichts freigeschaltet.")
	case !p.Seen:
		return tr(lang, "Der Server %s ist gerade nicht erreichbar. Ob er den Zugang nach einem Rollentausch schließen könnte, ist nicht sicher; deshalb wird nichts freigeschaltet.", p.ID)
	case ha.Role(p.Role) != ha.Passive || p.Term > st.Self.Term:
		return tr(lang, "Der Server %s meldet sich nicht eindeutig als passiv, deshalb wird nichts freigeschaltet.", p.ID)
	case st.Self.Version == "" || p.Version != st.Self.Version:
		return tr(lang, "Die beiden Server laufen nicht mit derselben Version (hier %s, %s: %s). Bitte zuerst das Update im Verbund abschließen.", firstNonEmpty(st.Self.Version, "?"), p.ID, firstNonEmpty(p.Version, "?"))
	case p.Commit != st.Self.Commit:
		return tr(lang, "Die beiden Server haben die gleiche Version (%s), aber einen anderen oder unbekannten Bau. Bitte zuerst das Update im Verbund abschließen.", st.Self.Version)
	case st.Self.KeyFP == "" || p.KeyFP != st.Self.KeyFP:
		return tr(lang, "Der Server %s hat nicht nachweislich denselben Datenschlüssel (PDH_SETTINGS_KEY). Er könnte die Zugangsdaten zu Cloudflare nicht lesen und den Zugang nach einem Rollentausch nicht schließen.", p.ID)
	case st.Access.Tunnel.Sum == "" || p.TunnelSum != st.Access.Tunnel.Sum:
		return tr(lang, "Der Tunnel-Token ist noch nicht an beiden Servern hinterlegt (Karte „Ausfallschutz“, Zeile „Tunnel“). Nur dann sorgt der Ausfallschutz dafür, dass der Tunnel allein am aktiven Server läuft.")
	case !st.Access.Tunnel.Running:
		return tr(lang, "Der Cloudflare-Tunnel läuft an diesem Server gerade nicht.")
	}
	return ""
}

// sshRival: Auch der andere Server hält sich für aktiv.
func sshRival(st haStatus) bool {
	p := sshPeer(st)
	return p != nil && p.Seen && ha.Role(p.Role) == ha.Active
}

// sshOverLimit: Die gespeicherte Frist ist länger, als der Verbund erlaubt (ohne Frist, Uhr zurückgestellt, Wert verändert).
func sshOverLimit(sv sshSaved, now time.Time) bool {
	if !sv.Open() {
		return false
	}
	if sv.Unlimited() || sv.UntilTime().Sub(now) > sshClusterMax+time.Minute {
		return true
	}
	at, err := time.Parse(time.RFC3339, sv.At) // Beginn des Freischaltens, das Anlegen selbst dauert Minuten
	return err != nil || sv.UntilTime().Sub(at) > sshClusterMax+sshPendingFor
}

// sshClusterBad: sshClusterBlock und dazu der im PDH gespeicherte Tunnel-Token. Er bestimmt, in welchem Tunnel das Ziel
// angelegt wird; läuft cloudflared noch mit einem anderen, ginge der Zugang an einem fremden oder ungesteuerten Tunnel auf.
func (h *Handler) sshClusterBad(ctx context.Context, st haStatus) string {
	lang := ctxLang(ctx)
	if msg := sshClusterBlock(lang, st); msg != "" {
		return msg
	}
	tok, ok := h.tunnelToken(ctx)
	switch {
	case !ok:
		return tr(lang, "Der gespeicherte Tunnel-Token ist gerade nicht lesbar, deshalb wird nichts freigeschaltet.")
	case tok == "" || tokenSum(tok) != st.Access.Tunnel.Sum:
		return tr(lang, "Der im PDH gespeicherte Tunnel-Token ist nicht der, mit dem die Server laufen. Bitte warten, bis er an beiden Servern übernommen ist (Karte „Ausfallschutz“, Zeile „Tunnel“).")
	}
	return ""
}

// sshLocalConnector: die Kennung, mit der sich cloudflared auf diesem Server bei Cloudflare anmeldet (Update-Agent,
// GET /v1/ssh/connector; Belege im Plan der Etappe 4).
func (h *Handler) sshLocalConnector(ctx context.Context) (string, error) {
	if h.sshConnectorHook != nil {
		return h.sshConnectorHook(ctx)
	}
	lang := ctxLang(ctx)
	code, body, err := h.agentRaw(ctx, "GET", "/v1/ssh/connector", nil)
	if err != nil {
		return "", err
	}
	if code == 404 {
		return "", errors.New(tr(lang, "Der Update-Agent ist zu alt für diese Funktion – bitte das PDH aktualisieren."))
	}
	var out struct {
		Connector string `json:"connector"`
		Reason    string `json:"reason"`
	}
	if code != 200 || json.Unmarshal(body, &out) != nil {
		return "", errors.New(tr(lang, "Der Update-Agent hat keine lesbare Antwort geliefert."))
	}
	switch {
	case out.Connector != "":
		return strings.ToLower(out.Connector), nil
	case out.Reason == "docker":
		return "", errors.New(tr(lang, "in Docker nicht verfügbar"))
	case out.Reason == "dienst":
		return "", errors.New(tr(lang, "der Dienst cloudflared läuft nicht"))
	}
	return "", errors.New(tr(lang, "cloudflared nennt sie nicht (ältere Fassung oder gerade im Start)"))
}

// sshConnState: Wer hängt am Tunnel?
type sshConnState int

const (
	sshConnMine    sshConnState = iota // genau dieser Server
	sshConnUnclear                     // nicht lesbar oder gerade niemand
	sshConnLost                        // ein anderer oder mehrere: Eine Verbindung könnte beim falschen Rechner landen
)

// sshConnectors: Cloudflare muss genau einen Rechner am Tunnel sehen, und dessen Kennung muss die des eigenen cloudflared
// sein. Zählen allein genügt nicht: Startet der eigene Dienst gerade erst, kann ein fremder mit demselben Token der einzige sein.
func (h *Handler) sshConnectors(ctx context.Context, a *cfAccess, account, tunnel string) (sshConnState, string) {
	lang := ctxLang(ctx)
	ids, err := a.client.TunnelConnectors(ctx, account, tunnel)
	known := len(ids)
	if slices.Contains(ids, "") {
		known--
	}
	switch {
	case errors.Is(err, cloudflare.ErrAuth):
		return sshConnUnclear, tr(lang, "Dem API-Token fehlt das Recht, die Verbindungen des Tunnels zu lesen (Konto › Cloudflare Tunnel › Lesen).")
	case err != nil:
		return sshConnUnclear, tr(lang, "Welche Rechner am Tunnel hängen, ließ sich bei Cloudflare nicht lesen: %s", err.Error())
	case len(ids) == 0:
		return sshConnUnclear, tr(lang, "Cloudflare sieht gerade keinen Rechner am Tunnel.")
	case known > 1:
		return sshConnLost, tr(lang, "Cloudflare sieht %d Rechner am selben Tunnel. Eine SSH-Verbindung könnte beim falschen Server landen. Nach einem Rollentausch verschwindet der alte Eintrag nach kurzer Zeit; sonst läuft cloudflared mit diesem Token noch auf einem anderen Rechner.", known)
	}
	local, err := h.sshLocalConnector(ctx)
	other := func(id string) bool { return id != "" && id != local }
	switch {
	case err != nil || local == "":
		why := "?"
		if err != nil {
			why = err.Error()
		}
		return sshConnUnclear, tr(lang, "Ob der Rechner am Tunnel dieser Server ist, ließ sich nicht prüfen. Die Kennung des eigenen Tunnels fehlt: %s", why)
	case slices.ContainsFunc(ids, other):
		return sshConnLost, tr(lang, "Am Tunnel hängt ein anderer Rechner als dieser Server. Eine SSH-Verbindung würde dort landen. Wurde cloudflared hier gerade neu gestartet, bitte kurz warten; sonst läuft es mit diesem Token auf einem anderen Rechner.")
	}
	if known != len(ids) { // auch neben dem eigenen
		return sshConnUnclear, tr(lang, "Cloudflare nennt zu einem Rechner am Tunnel keine Kennung. Ob es dieser Server ist, lässt sich nicht prüfen.")
	}
	return sshConnMine, ""
}

// sshConnectorsBad: "" = am Tunnel hängt nachweislich nur dieser Server.
func (h *Handler) sshConnectorsBad(ctx context.Context, a *cfAccess) string {
	_, msg := h.sshConnectors(ctx, a, a.account, a.tunnel)
	return msg
}

// sshOwnAppBad: Eine selbst angelegte Access-Anwendung geht im Verbund nicht. Kennt die Datenbank den Zugang nach einem
// Ausfall nicht mehr, ließe sich nicht belegen, dass sein Ziel im Tunnel vom PDH stammt; es bliebe ohne Frist stehen.
func sshOwnAppBad(lang, own, host string, app *cloudflare.AccessApp) string {
	if own == "" && (app == nil || sshOwnLeftover(*app, host)) {
		return ""
	}
	return tr(lang, "Im Verbund geht es nur mit der Access-Anwendung, die das PDH selbst anlegt. Bei einer selbst angelegten ließe sich nach einem Ausfall nicht sicher erkennen, dass das Ziel im Tunnel vom PDH stammt. Bitte einen Namen ohne eigene Access-Anwendung wählen.")
}

// sshOriginCheckBad: Im Verbund muss auch cloudflared die Access-Anmeldung prüfen; "" = das geht.
func sshOriginCheckBad(lang string, terr error, app *cloudflare.AccessApp) string {
	if m := sshCheckMissing(lang, terr, app); m != "" {
		return m + " " + tr(lang, "Im Verbund ist diese Prüfung Pflicht.")
	}
	return ""
}

// sshOrphans (unter sshMu, aktiver Server im Verbund): Bei Cloudflare steht ein Zugang des PDH, den die Datenbank nicht als
// offen kennt – etwa nach dem Zurückspielen einer Sicherung. Für ihn liefe keine Frist, deshalb wird er geschlossen.
// Unklares wird gemeldet.
func (h *Handler) sshOrphans(ctx context.Context) {
	sv, err := h.sshLoadE(ctx)
	if h.sshScanFailed(err) || sv.Active() || sv.Rest != "" { // Gemeldete Reste sieht sshRestRecheck an
		return
	}
	own, rest, err := h.sshScan(ctx)
	if h.sshScanFailed(err) {
		return
	}
	if len(own) == 0 {
		err = h.sshRestSet(ctx, rest)
	} else {
		err = h.sshCloseForSwap(ctx, "")
	}
	if err != nil {
		h.sshSoon.Store(true)
	}
}

// sshScanFailed merkt eine gescheiterte Suche für die Karte, protokolliert sie und lässt sie bald wiederholen.
func (h *Handler) sshScanFailed(err error) bool {
	if err == nil {
		return false
	}
	h.sshSoon.Store(true)
	h.sshScanBad.Store(database.UserError(err).Error()) // steht in der Karte: nie der Wortlaut der Datenbank
	if h.sshReportDue("suche", err.Error()) {
		componentLog("ssh").Warn().Err(err).Msg("suche nach unbekannten ssh-zugängen bei cloudflare gescheitert")
	}
	return true
}

// sshLocalTarget: Führt das Ziel über eine lokale Adresse zum SSH-Dienst dieses Rechners, egal wie geschrieben
// (127.0.0.1, localhost, [::1], mit oder ohne Port)? Nur zum Sperren und Melden: Was das PDH selbst angelegt hat und
// löschen darf, erkennt sshScan allein an der eigenen Schreibweise.
func sshLocalTarget(service string) bool {
	rest, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(service)), "ssh://")
	if !ok {
		return false
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	host := rest[strings.LastIndex(rest, "@")+1:]
	if net.ParseIP(host) == nil { // „::1“ ohne Klammern hat keinen Port
		if i := strings.LastIndex(host, ":"); i > strings.LastIndex(host, "]") {
			host = host[:i]
		}
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	ip := net.ParseIP(host)
	return host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// sshHereRules: Namen mit einem Ziel im Tunnel, das zum SSH-Dienst dieses Rechners führt ("*" = Auffangregel), samt Ziel.
func sshHereRules(list []cloudflare.Ingress) []string {
	var out []string
	for _, x := range list {
		if sshLocalTarget(x.Service) {
			out = append(out, firstNonEmpty(strings.ToLower(x.Hostname), "*")+" ("+strings.TrimSpace(x.Service)+")")
		}
	}
	return out
}

// sshTargetBad (vor dem Freischalten, nichts ist als offen vermerkt): Steht schon ein SSH-Ziel im Tunnel, eigenes oder
// unklares, bleibt es zu. Reste ohne Ziel (DNS-Name, Access-Anwendung) führen nirgends hin und sperren nicht.
func sshTargetBad(lang string, list []cloudflare.Ingress) string {
	names := sshHereRules(list)
	if len(names) == 0 {
		return ""
	}
	return tr(lang, "Im Tunnel steht für %s schon ein SSH-Ziel zu diesem Server, deshalb wird nichts freigeschaltet. Stammt es sicher vom PDH, entfernt das PDH es beim nächsten Lauf. Sonst bitte von Hand löschen: im Cloudflare-Konto unter Zero Trust › Networks › Tunnels beim Tunnel das genannte Ziel. Danach neu freischalten.", strings.Join(names, ", "))
}

// sshCloseBlind (unter sshMu): Die im Speicher bekannte Frist ist um, aber der gespeicherte Stand ist nicht lesbar. Der
// Speicher allein belegt kein Eigentum. Gelöscht wird nur, was sshScan bei Cloudflare als Zugang des PDH belegt und was
// zugleich dieselbe Access-Anwendung trägt wie die bekannte Freischaltung. Gespeicherte Merker, die sich nicht leeren
// lassen, bleiben stehen (und mit ihnen die Access-Anwendung als Schutz); der nächste Lauf mit lesbarem Stand schließt ab.
// Seit dem Start noch nie lesbar: Eine Frist ist nicht bekannt. Nach sshUnreadMax Läufen geht dann jeder Zugang zu, den
// sshScan samt Ziel und Access-Anwendung als eigen belegt. Das greift nur, solange die Zugangsdaten zu Cloudflare noch
// lesbar sind (vom Server vorgegeben oder nur einzelne Abfragen scheitern).
func (h *Handler) sshCloseBlind(ctx context.Context) {
	sv, _ := h.sshWarn.Load().(sshSaved)
	never := h.sshWarn.Load() == nil
	if never && h.sshLoadUnread < sshUnreadMax || !never && (!sv.Expired(h.sshNow()) || !sv.AppMade || sv.AppID == "") {
		return
	}
	own, _, err := h.sshScan(ctx)
	if h.sshScanFailed(err) {
		return
	}
	for _, x := range own {
		known := x.AppID == sv.AppID && cfSameHost(x.MadeHost, sv.MadeHost) && x.MadeAccount == sv.MadeAccount && x.MadeTunnel == sv.MadeTunnel
		if x.IngressAdded && (never || known) {
			errs := h.sshTeardown(ctx, &x)
			h.sshBlindShut = true
			componentLog("ssh").Warn().Str("name", x.MadeHost).Errs("offen", errs).Bool("frist_bekannt", !never).Msg("gespeicherter stand nicht lesbar: ssh-zugang bei cloudflare entfernt")
		}
	}
}

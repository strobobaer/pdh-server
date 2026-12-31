package web

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"pdh/internal/ha"
	"pdh/internal/integrations/cloudflare"
)

// SSH im Verbund, Etappe 4: Freischalten über Cloudflare am aktiven Server (Entwurf 2026-12-28-ssh-verbund-design.md, Plan
// 2026-12-31-ssh-verbund-etappe4.md). Mit einem echten Cloudflare-Konto ist das noch nicht erprobt. Deshalb gilt überall „im
// Zweifel zu“: Geöffnet wird nur von Hand und nur, wenn feststeht, dass der andere Server den Zugang nach einem
// Rollentausch auch schließen könnte. Hintergrundläufe schließen nur.

const (
	sshClusterMax = 24 * time.Hour // längste Frist im Verbund
	sshTwinMax    = 2              // so viele Läufe mit mehreren Rechnern am Tunnel, dann wird geschlossen
)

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
	case st.Self.Version == "" || p.Version != st.Self.Version || (st.Self.Commit != "" && p.Commit != "" && p.Commit != st.Self.Commit):
		return tr(lang, "Die beiden Server laufen nicht mit derselben Version (hier %s, %s: %s). Bitte zuerst das Update im Verbund abschließen.", firstNonEmpty(st.Self.Version, "?"), p.ID, firstNonEmpty(p.Version, "?"))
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

// sshConnectorsBad: Cloudflare muss genau einen Rechner am Tunnel sehen; "" = so ist es.
func (h *Handler) sshConnectorsBad(ctx context.Context, a *cfAccess) string {
	lang := ctxLang(ctx)
	switch n, err := a.client.TunnelConnectors(ctx, a.account, a.tunnel); {
	case errors.Is(err, cloudflare.ErrAuth):
		return tr(lang, "Dem API-Token fehlt das Recht, die Verbindungen des Tunnels zu lesen (Konto › Cloudflare Tunnel › Lesen).")
	case err != nil:
		return tr(lang, "Wie viele Rechner am Tunnel hängen, ließ sich bei Cloudflare nicht lesen: %s", err.Error())
	case n == 0:
		return tr(lang, "Cloudflare sieht gerade keinen Rechner am Tunnel.")
	case n > 1:
		return tr(lang, "Cloudflare sieht %d Rechner am selben Tunnel. Eine SSH-Verbindung könnte beim falschen Server landen. Nach einem Rollentausch verschwindet der alte Eintrag nach kurzer Zeit; sonst läuft cloudflared mit diesem Token noch auf einem anderen Rechner.", n)
	}
	return ""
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
func (h *Handler) sshOrphans(ctx context.Context) {
	sv, err := h.sshLoadE(ctx)
	if err != nil || sv.Active() || sv.Rest != "" { // Gemeldete Reste sieht sshRestRecheck an
		return
	}
	own, _, err := h.sshScan(ctx)
	if err != nil || len(own) == 0 {
		return
	}
	if err := h.sshCloseForSwap(ctx, ""); err != nil {
		h.sshSoon.Store(true)
	}
}

// sshHereRule: ein Ziel im Tunnel, das zum SSH-Dienst dieses Rechners führt.
func sshHereRule(list []cloudflare.Ingress) bool {
	return slices.ContainsFunc(list, func(x cloudflare.Ingress) bool { return strings.HasPrefix(x.Service, "ssh://127.0.0.1:") })
}

package web

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Prüfliste für Cloudflare-Geräte: Was im ganzen Cloudflare-Konto gilt, sieht das PDH nur nach und ändert es nie.

type warpCheck struct {
	Key   string `json:"k"`
	State string `json:"s"` // ok | warn | err | unknown
	Arg   string `json:"a,omitempty"`
}

// warpCheckTexts: Schlüssel und Zustand → Satz; „%s“ steht für Arg.
var warpCheckTexts = map[string]string{
	"code.ok":        "Anmeldung mit Code per E-Mail ist eingerichtet.",
	"code.err":       "Die Anmeldung mit Code per E-Mail fehlt. Bei Cloudflare unter Zero Trust › Einstellungen › Authentifizierung „One-time PIN“ hinzufügen.",
	"code.unknown":   "Ob die Anmeldung mit Code per E-Mail eingerichtet ist, ließ sich nicht lesen. Dem API-Token fehlt vermutlich „Organisationen, Identitätsanbieter und Gruppen › Lesen“.",
	"proxy.ok":       "Der Verkehr der Geräte läuft durch Cloudflare Gateway.",
	"proxy.err":      "Der Proxy von Cloudflare Gateway (TCP) ist aus. Ohne ihn besteht kein Gerät die Geräteprüfung. Einschalten unter Zero Trust › Einstellungen › Netzwerk › Firewall.",
	"proxy.unknown":  "Ob Cloudflare Gateway den Verkehr der Geräte prüft, ließ sich nicht lesen. Dem API-Token fehlt vermutlich „Zero Trust › Bearbeiten“.",
	"mode.ok":        "Die Cloudflare-App leitet den Verkehr der Geräte weiter.",
	"mode.err":       "Das Standardprofil der Cloudflare-App leitet keinen Verkehr weiter (Betriebsart „%s“). Nötig ist „Traffic and DNS“.",
	"mode.unknown":   "Das Standardprofil der Cloudflare-App ließ sich nicht lesen.",
	"split.ok":       "Der interne Name läuft durch die Cloudflare-App.",
	"split.err":      "Der interne Name ist im Standardprofil von der Cloudflare-App ausgenommen (Split Tunnels). So besteht kein Gerät die Geräteprüfung.",
	"split.warn":     "Im Standardprofil laufen nur eingetragene Ziele durch die Cloudflare-App (Split Tunnels, „Include“). Der interne Name und der Team-Name müssen dort stehen.",
	"tailnet.ok":     "Die Adressen von Tailscale sind von der Cloudflare-App ausgenommen.",
	"tailnet.warn":   "Die Adressen von Tailscale (100.64.0.0/10) laufen durch die Cloudflare-App. Auf PCs mit beiden Programmen kann das Tailnet dann ausfallen. Bei Cloudflare unter Split Tunnels ausnehmen.",
	"enroll.ok":      "Es ist festgelegt, wer Geräte anmelden darf.",
	"enroll.err":     "Es ist noch nicht festgelegt, wer Geräte anmelden darf. Bei Cloudflare unter Zero Trust › Einstellungen › WARP-Client › Geräteanmeldung eine Regel für die Personen anlegen.",
	"enroll.warn":    "Bei Cloudflare darf jeder ein Gerät anmelden. Ins PDH kommt damit niemand zusätzlich, es verbraucht aber Plätze. Bitte die Regel zur Geräteanmeldung auf die Personen beschränken.",
	"enroll.unknown": "Wer Geräte anmelden darf, ließ sich nicht lesen.",
	"seats.ok":       "Belegte Plätze: %s.",
	"seats.warn":     "Belegte Plätze: %s. Bald sind alle belegt; dann kann sich kein weiteres Gerät anmelden.",
	"seats.err":      "Belegte Plätze: %s. Es ist kein Platz mehr frei. Bei Cloudflare nicht mehr genutzte Personen entfernen.",
	"seats.unknown":  "Die belegten Plätze ließen sich nicht lesen.",
}

func (c warpCheck) Text(lang string) string {
	t := warpCheckTexts[c.Key+"."+c.State]
	if strings.Contains(t, "%s") {
		return tr(lang, t, c.Arg)
	}
	return tr(lang, t)
}

// warpSeatState: Warnung ab 80 Prozent.
func warpSeatState(used, max int) string {
	switch {
	case used < 0:
		return "unknown"
	case used >= max:
		return "err"
	case used*5 >= max*4:
		return "warn"
	}
	return "ok"
}

func (h *Handler) warpSeatMax(ctx context.Context) int {
	if h.db == nil {
		return warpSeatDef
	}
	n, err := strconv.Atoi(strings.TrimSpace(h.appSetting(ctx, warpSeats, "")))
	if err != nil || n < 1 {
		return warpSeatDef
	}
	return n
}

// warpProfileChecks beurteilt das Standardprofil der Geräte.
func warpProfileChecks(p *cloudflare.DeviceProfile, host string) (out []warpCheck) {
	switch m := p.Mode.Mode; m {
	case "", "warp", "warp_tunnel_only", "tunnel_only":
		out = append(out, warpCheck{Key: "mode", State: "ok"})
	default:
		out = append(out, warpCheck{Key: "mode", State: "err", Arg: m})
	}
	covers := func(list []cloudflare.SplitEntry) bool {
		for _, e := range list {
			if n := strings.ToLower(strings.TrimSuffix(e.Host, ".")); n != "" && (cfSameHost(n, host) || sshDomainMatches(n, host)) {
				return true
			}
		}
		return false
	}
	ts := func(list []cloudflare.SplitEntry) bool {
		for _, e := range list {
			if q, err := netip.ParsePrefix(e.Address); err == nil && prefixWithin(tailnetPrefixes[0], q) {
				return true
			}
		}
		return false
	}
	split, tail := "ok", "ok"
	if len(p.Include) > 0 {
		if !covers(p.Include) {
			split = "warn"
		}
		if ts(p.Include) {
			tail = "warn"
		}
	} else {
		if covers(p.Exclude) {
			split = "err"
		}
		if !ts(p.Exclude) {
			tail = "warn"
		}
	}
	return append(out, warpCheck{Key: "split", State: split}, warpCheck{Key: "tailnet", State: tail})
}

// warpEnrollCheck: Wer darf Geräte anmelden? Das regelt bei Cloudflare eine Anwendung der Art „warp“.
func warpEnrollCheck(apps []cloudflare.AccessApp, policies func(id string) ([]cloudflare.AccessPolicy, error)) warpCheck {
	for _, x := range apps {
		if x.Type != "warp" {
			continue
		}
		ps, err := policies(x.ID)
		if err != nil {
			return warpCheck{Key: "enroll", State: "unknown"}
		}
		state := "err"
		for _, p := range ps {
			if strings.EqualFold(p.Decision, "deny") {
				continue
			}
			if state == "err" {
				state = "ok"
			}
			for _, r := range p.Include {
				if _, all := r["everyone"]; all && len(p.Require) == 0 {
					state = "warn"
				}
			}
		}
		return warpCheck{Key: "enroll", State: state}
	}
	return warpCheck{Key: "enroll", State: "err"}
}

// warpListRead fragt alles ab; was sich nicht lesen lässt, heißt „unknown“.
func (h *Handler) warpListRead(ctx context.Context, a *cfAccess, host string) (out []warpCheck, seats int) {
	yes := func(ok bool) string {
		if ok {
			return "ok"
		}
		return "err"
	}
	state := "unknown"
	if idps, err := a.client.IdentityProviders(ctx, a.account); err == nil {
		state = "err"
		for _, p := range idps {
			if p.Type == "onetimepin" {
				state = "ok"
			}
		}
	}
	out = append(out, warpCheck{Key: "code", State: state})
	if apps, err := a.client.AccessApps(ctx, a.account); err != nil {
		out = append(out, warpCheck{Key: "enroll", State: "unknown"})
	} else {
		out = append(out, warpEnrollCheck(apps, func(id string) ([]cloudflare.AccessPolicy, error) {
			return a.client.AccessAppPolicies(ctx, a.account, id)
		}))
	}
	state = "unknown"
	if on, err := a.client.GatewayProxy(ctx, a.account); err == nil {
		state = yes(on)
	}
	out = append(out, warpCheck{Key: "proxy", State: state})
	if p, err := a.client.DeviceProfile(ctx, a.account); err == nil {
		out = append(out, warpProfileChecks(p, host)...)
	} else {
		out = append(out, warpCheck{Key: "mode", State: "unknown"})
	}
	max := h.warpSeatMax(ctx)
	seats, err := a.client.SeatsUsed(ctx, a.account)
	if err != nil {
		seats = -1
	}
	return append(out, warpCheck{Key: "seats", State: warpSeatState(seats, max), Arg: strconv.Itoa(seats) + " / " + strconv.Itoa(max)}), seats
}

// warpListNote (unter warpMu) liest die Prüfliste neu und meldet einmal, wenn die Plätze knapp werden.
func (h *warpLane) warpListNote(ctx context.Context, c *warpState, now time.Time) {
	a, err := h.warpAccess(ctx)
	if err != nil || a.account == "" {
		return
	}
	host := c.Host
	if host == "" {
		host = "intern." + a.zone
	}
	c.List, c.Seats = h.warpListRead(ctx, a, host)
	c.ListAt = now
	short := false
	arg := ""
	for _, x := range c.List {
		if x.Key == "seats" && (x.State == "warn" || x.State == "err") {
			short, arg = true, x.Arg
		}
	}
	tell := short && !c.SeatAt && c.Open()
	c.SeatAt = short && (c.SeatAt || tell)
	if err := h.warpSave(ctx, c); err == nil && tell {
		h.warpSay(ctx, *c, "⚠️ **Cloudflare-Geräte:** Bei Cloudflare sind "+arg+" Plätzen belegt. Sind alle belegt, kann sich kein weiteres Gerät anmelden. Bitte dort Personen entfernen, die den Zugang nicht mehr brauchen.")
	}
}

package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Karte „SSH-Zugang über Cloudflare“ im Reiter „Cloudflare-Tunnel“ (Vorlage widgets/ssh_card.gohtml, Skript
// pdh-ssh.js). Sehen: Server-Einstellungen und „Cloudflare verwalten“. Schalten: zusätzlich das Recht
// „SSH-Zugang über Cloudflare“ – beide überall, nie am Terminal. Freischalten nie am Spiegel, im Verbund
// nur am sicher aktiven Server (ssh_cluster_open.go); Ausschalten geht auch dort.

// sshMayView: wer die Karte sieht.
func (h *Handler) sshMayView(r *http.Request) bool {
	return coreOpen(r) && !h.terminalDeviceSession(r) && h.canServerConfig(r) && h.canCloudflare(r)
}

// sshMayAct: wer schalten darf – beide Rechte überall.
func (h *Handler) sshMayAct(r *http.Request) bool {
	return coreOpen(r) && !h.terminalDeviceSession(r) && h.canServerConfig(r) && h.osEverywhere(r, permCloudflare) && h.osEverywhere(r, permSSH)
}

// sshWarnFor: die Warnung der Statusleiste nur für Sitzungen, die die Karte sehen (wie cfdWarnFor).
func (h *Handler) sshWarnFor(r *http.Request) string {
	w := h.sshWarnIn(gateLang(r))
	if w == "" {
		return ""
	}
	u := h.cfdSessionUser(r)
	if u == nil {
		return ""
	}
	r = r.WithContext(context.WithValue(r.Context(), "user", u))
	if !h.sshMayView(r) {
		return ""
	}
	return w
}

// sshReach: Ergebnis der Erreichbarkeitsprüfung (nie eine SSH-Verbindung).
type sshReach struct {
	Resolves   bool   // der Name löst auf
	ResolveErr string //
	Login      bool   // Cloudflare Access antwortet mit der Anmeldeseite
	Status     int
	Err        string
}

// sshReachCheck: Namensauflösung und ein HTTPS-Aufruf ohne Weiterleitung – Access liefert dort die Anmeldeseite,
// bevor irgendetwas den sshd erreicht. Es wird nie eine SSH-Verbindung aufgebaut.
func (h *Handler) sshReachCheck(ctx context.Context, host string) sshReach {
	if h.sshReachHook != nil {
		return h.sshReachHook(ctx, host)
	}
	var out sshReach
	addrs, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil || len(addrs) == 0 {
		out.ResolveErr = tr(ctxLang(ctx), "der Name löst nicht auf (DNS braucht manchmal einige Minuten)")
		return out
	}
	out.Resolves = true
	cl := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/", nil)
	if err != nil {
		out.Err = err.Error()
		return out
	}
	resp, err := cl.Do(req)
	if err != nil {
		out.Err = tr(ctxLang(ctx), "Cloudflare antwortet nicht: %s", err.Error())
		return out
	}
	defer resp.Body.Close()
	out.Status = resp.StatusCode
	loc := resp.Header.Get("Location")
	out.Login = (resp.StatusCode >= 300 && resp.StatusCode < 400 && (strings.Contains(loc, "cloudflareaccess.com") || strings.Contains(loc, "/cdn-cgi/access"))) || resp.Header.Get("Cf-Access-Domain") != ""
	return out
}

type sshLine struct{ Kind, Icon, Text string } // Kind: ok | warn | err | info

type sshDurView struct {
	Key, Label string
	Selected   bool
}

type sshHistView struct{ At, By, What string }

// sshView: alles, was die Karte zeigt.
type sshView struct {
	Lang                        string
	CanView, CanAct, KeyWrite   bool // KeyWrite: Schlüssel ändern (zusätzlich services.terminal überall)
	Mirror, Cluster             bool
	HAUnread                    string // Verbund nur vorsorglich: warum der pdh-ha-Stand nicht lesbar ist
	Notice, NoticeKind          string
	State, StateText, StateKind string
	Locks                       []string
	Lines                       []sshLine // Zustandszeilen
	Checks                      []sshLine // Ergebnis von „Prüfen“
	Zone, Host, Emails, OwnApp  string
	Durations                   []sshDurView
	TokenHint                   bool
	// offen
	Open, Active, Leftover, Unlimited, Expired bool
	UntilText, RemainText                      string
	ByText, AtText                             string
	ConnCmd, ConfigLinux                       string
	ConfigWin, LoginCmd                        string
	Journal                                    string
	// sshd-Härtung (nur Hinweis)
	DisableCmd string
	History    []sshHistView
	Servers    []sshServerRow // Verbund: Stand je Server
	CanOpen    bool           // Formular zum Freischalten zeigen
	Closing    bool           // Schließen steht noch aus
	ClosingWhy string         // … aus diesem Grund (fertiger Text)
	ha         sshHA
	Key        *sshKeyView // Abschnitt „Schlüssel für den SSH-Zugang“
}

// Language: Sprache für die Vorlage.
func (v *sshView) Language() string { return v.Lang }

func sshUnavailableText(lang string, st *sshdState) string {
	if st.Docker {
		return tr(lang, "Im Docker-Betrieb gibt es hier keinen SSH-Dienst, den das PDH freischalten könnte.")
	}
	return firstNonEmpty(st.Reason, tr(lang, "Der SSH-Dienst lässt sich hier nicht prüfen."))
}

func sshShowTime(s, layout string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ""
	}
	return t.Local().Format(layout)
}

func sshRemain(lang string, until time.Time, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return tr(lang, "abgelaufen")
	}
	m := int((d + time.Minute - 1) / time.Minute)
	if m >= 60 {
		return tr(lang, "noch %d h %d min", m/60, m%60)
	}
	return tr(lang, "noch %d min", m)
}

// sshViewFor stellt die Karte zusammen (ändert nichts; eine fällige Frist stößt nur den Lauf an).
// check: zusätzlich Erreichbarkeit prüfen.
func (h *Handler) sshViewFor(ctx context.Context, r *http.Request, check bool) *sshView {
	lang := h.requestLang(r)
	ctx = context.WithValue(ctx, langCtxKey{}, lang)
	v := &sshView{Lang: lang, CanView: h.sshMayView(r), CanAct: h.sshMayAct(r), KeyWrite: h.sshKeyMayWrite(r), Mirror: h.Mirror().On}
	v.StateKind = "info"
	defer func() { v.StateText = sshStateText(v) }()
	if !v.CanView {
		return v
	}
	sv := h.sshLoad(ctx)
	now := h.sshNow()
	v.Open, v.Active, v.Leftover, v.Unlimited, v.Expired = sv.Open(), sv.Active(), sv.Leftover(), sv.Unlimited(), sv.Expired(now)
	v.ha = h.sshHAState(ctx)
	cluster, unread := v.ha.Cluster, v.ha.Unread
	v.HAUnread = unread
	v.Closing = !v.Mirror && (sv.Closing != "" || (v.Active && sshSwapDue(v.ha, sv)))
	if v.Closing {
		v.ClosingWhy = sshWhyText(lang, sshCloseWhy(sv, false))
	}
	if !v.Mirror && v.Active && (v.Leftover || v.Expired || (cluster && unread == "" && (!v.ha.Sure() || sv.Binding() != v.ha.Key()))) {
		h.sshKick()
	}
	v.Host, v.Emails, v.OwnApp = sv.Host, sv.Emails, sv.OwnApp
	if v.Active {
		v.Host, v.Emails, v.OwnApp = sv.MadeHost, sv.MadeEmails, sv.MadeOwnApp
	}
	if v.Open && !v.Leftover && !v.Closing { // „wird noch geschlossen“ heißt nie „offen bis“
		v.ByText = h.sshWhoName(ctx, sv.By)
		v.AtText = sshShowTime(sv.At, "02.01.2006 15:04")
		if v.Unlimited {
			v.UntilText = tr(lang, "ohne Frist – bis zum Ausschalten")
		} else if t := sv.UntilTime(); !t.IsZero() {
			v.UntilText, v.RemainText = t.Local().Format("02.01.2006 15:04"), sshRemain(lang, t, now)
		}
	}
	if sv.Rest != "" {
		v.Lines = append(v.Lines, sshLine{"err", "ti-alert-octagon", tr(lang, "Bei Cloudflare steht für %s noch etwas vom SSH-Zugang (Ziel, DNS-Name oder Access-Anwendung), das sich nicht eindeutig dem PDH zuordnen lässt. Das PDH löscht dort nur, was sicher von ihm stammt. Prüfe es im Cloudflare-Konto und entferne es dort von Hand.", sv.Rest) + " " + tr(lang, "Der Zugang kann darüber noch offen sein: Ein DNS-Platzhalter wie *.firma.de führt auch ohne eigenen Eintrag zum Ziel im Tunnel.")})
	}
	if cluster {
		v.Cluster, v.State = true, "verbund"
		if !v.Active { // gilt hier nicht (sshOwnAppBad)
			v.OwnApp = ""
		}
		v.History = h.sshHistoryView(ctx)
		if s := h.sshClosedText(ctx, lang, sv); s != "" && !v.Closing {
			v.Lines = append(v.Lines, sshLine{"info", "ti-lock", s})
		}
		if bad, _ := h.sshScanBad.Load().(string); bad != "" && !v.Active && !v.Mirror {
			v.Lines = append(v.Lines, sshLine{"warn", "ti-cloud-off", tr(lang, "Ob bei Cloudflare ein unbekannter SSH-Zugang offen ist, ließ sich zuletzt nicht prüfen: %s. Das PDH versucht es jede Minute.", strings.TrimSuffix(bad, "."))})
		}
		if !v.Mirror && !v.Closing && v.ha.Sure() && sv.Swept != v.ha.Key() {
			v.Lines = append(v.Lines, sshLine{"warn", "ti-clock", tr(lang, "Seit dem Rollentausch hat das PDH bei Cloudflare noch nicht nachgesehen, ob ein früherer SSH-Zugang offen ist. Es versucht es jede Minute.")})
		}
		if unread == "" {
			v.Servers = h.sshServerRows(ctx, lang, v.ha.St, h.sshGet(ctx, sshKPFP), v.Host, v.CanAct)
		}
		if v.Mirror || v.Closing || !v.ha.Sure() { // hier gibt es nichts freizuschalten
			v.Key = h.sshKeyViewFor(ctx, v, nil)
			return v
		}
		v.Lines = append(v.Lines, sshLine{"warn", "ti-flask", tr(lang, "Im Verbund ist dieser Zugang noch nicht mit einem echten Cloudflare-Konto erprobt. Sieh nach dem Ausschalten und nach jedem Rollentausch selbst im Cloudflare-Konto nach, ob das SSH-Ziel im Tunnel und der DNS-Eintrag weg sind.")})
	}
	v.CanOpen = !v.Mirror
	v.History = h.sshHistoryView(ctx)

	var locks []string
	lock := func(s string) { locks = append(locks, s) }
	if cluster && !v.Active {
		if msg := h.sshEnableCluster(ctx, v.ha, sv, ""); msg != "" {
			lock(msg)
		}
	}
	line := func(kind, icon, text string) { v.Lines = append(v.Lines, sshLine{kind, icon, text}) }

	// Cloudflare: Token, Domain, Tunnel – ohne diese Angaben gibt es nichts zu schalten.
	a, aerr := h.sshAccess(ctx)
	if aerr == nil && a.tunnel == "" {
		aerr = sshErrText(tr(lang, "Kein Tunnel-Token eingetragen – der Zugang braucht einen Tunnel, den das PDH verwaltet."))
	}
	if aerr == nil {
		v.Zone = a.zone
		if v.Host == "" {
			v.Host = "ssh." + a.zone
		}
	}
	// sshd – nur lesend vom Update-Agenten.
	st, perr := h.sshProbe(ctx)
	switch {
	case perr != nil:
		line("err", "ti-server-off", tr(lang, "sshd-Stand nicht lesbar: %s", perr.Error()))
		lock(tr(lang, "Der sshd-Stand ist nicht lesbar."))
	case !st.Available:
		line("info", "ti-info-circle", sshUnavailableText(lang, st))
		lock(sshUnavailableText(lang, st))
	case !st.Installed || !st.Active:
		line("err", "ti-server-off", tr(lang, "sshd läuft nicht. Installiere ihn selbst, zum Beispiel mit „sudo apt install openssh-server“ – das PDH installiert nichts."))
		lock(tr(lang, "sshd läuft nicht."))
	default:
		unit := firstNonEmpty(st.Unit, "ssh")
		line("ok", "ti-circle-check", tr(lang, "sshd läuft (Dienst %s, Port %d).", unit, st.Port()))
		if st.Socket {
			line("info", "ti-info-circle", tr(lang, "Der sshd startet erst bei der ersten Verbindung (ssh.socket)."))
		}
		v.Journal = "sudo journalctl -u " + unit + " --since \"-1 day\" --no-pager | grep -E \"Accepted|Failed\""
		switch {
		case st.PasswordAuth == nil:
			line("info", "ti-help-circle", tr(lang, "Ob der sshd Kennwörter annimmt, ließ sich nicht lesen."))
		case *st.PasswordAuth:
			line("warn", "ti-alert-triangle", tr(lang, "Der sshd nimmt Kennwörter an. Mit Cloudflare Access davor ist das vertretbar, besser sind Schlüssel – übernimm zuerst einen Schlüssel (Abschnitt „Schlüssel für den SSH-Zugang“ unten), sonst sperrst du dich aus, und schalte dann die Kennwortanmeldung ab. Das PDH ändert den sshd nie."))
			v.DisableCmd = "echo 'PasswordAuthentication no' | sudo tee /etc/ssh/sshd_config.d/10-pdh-nur-schluessel.conf && sudo sshd -t && sudo systemctl try-reload-or-restart " + unit
		default:
			line("ok", "ti-key", tr(lang, "Der sshd nimmt nur Schlüssel an (keine Kennwörter)."))
		}
		if st.RootLogin == "yes" {
			line("warn", "ti-alert-triangle", tr(lang, "Der sshd erlaubt die Anmeldung als root mit Kennwort (PermitRootLogin yes). Besser „prohibit-password“ oder „no“."))
		}
		line("info", "ti-shield-lock", tr(lang, "Über den Tunnel sieht der sshd jede Verbindung von 127.0.0.1: fail2ban nützt hier nichts (oder sperrt den Tunnel als Ganzes), das Protokoll zeigt keine echte Herkunft, und „Match“-Regeln für 127.0.0.1 gälten für alle aus dem Internet. Wer sich angemeldet hat, zeigt Cloudflare unter Zero Trust › Logs › Access. Regeln in „Match“-Blöcken des sshd wertet diese Prüfung nicht aus."))
	}
	// Access
	var info sshAccessInfo
	if aerr != nil {
		line("err", "ti-cloud-off", tr(lang, "Cloudflare: %s", aerr.Error()))
		lock(tr(lang, "Cloudflare ist nicht eingerichtet: %s", aerr.Error()))
	} else {
		cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		info = h.sshReadAccess(cctx, a, v.Host, v.OwnApp)
		switch {
		case info.AuthErr:
			v.TokenHint = true
			line("err", "ti-key-off", sshTokenRightsHint(lang))
			lock(tr(lang, "Dem API-Token fehlen die Rechte für Cloudflare Access."))
		case info.Err != "":
			line("err", "ti-cloud-off", tr(lang, "Access nicht lesbar: %s", info.Err))
			lock(tr(lang, "Cloudflare Access ließ sich nicht lesen."))
		case info.App != nil && info.Protects:
			t := tr(lang, "Access-Anwendung „%s“ schützt %s.", info.App.Name, v.Host)
			if len(info.Emails) > 0 {
				t += " " + tr(lang, "Erlaubt: %s", strings.Join(info.Emails, ", "))
			}
			line("ok", "ti-shield-check", t)
		case info.App != nil:
			line("err", "ti-shield-x", tr(lang, "Access-Anwendung „%s“ genügt nicht: %s", info.App.Name, info.Reason))
			lock(tr(lang, "Die Access-Anwendung genügt nicht."))
		case info.Conflict != "":
			line("err", "ti-shield-x", info.Conflict)
			lock(tr(lang, "Die Access-Anwendung genügt nicht."))
		case v.OwnApp != "":
			line("err", "ti-shield-x", info.Reason)
			lock(tr(lang, "Die selbst angelegte Access-Anwendung wurde nicht gefunden."))
		default:
			line("info", "ti-shield", tr(lang, "Noch keine Access-Anwendung für %s – das PDH legt sie beim Freischalten an (nur für die eingetragenen E-Mail-Adressen).", v.Host))
		}
		cfg, cerr := a.client.TunnelConfig(cctx, a.account, a.tunnel)
		// Zusätzliche Prüfung in cloudflared: was steht wirklich im Tunnel, und ginge es überhaupt?
		if !info.Unreadable() {
			var rule *cloudflare.Ingress
			if v.Open && !v.Leftover && cerr == nil {
				for i := range cfg.Ingress {
					if sshOursRule(cfg.Ingress[i], v.Host) {
						rule = &cfg.Ingress[i]
					}
				}
			}
			if !v.Active || rule != nil {
				team, terr := a.client.AccessTeamName(cctx, a.account)
				v.Lines = append(v.Lines, sshCheckLine(lang, team, terr, info.App, rule))
				if cluster && !v.Active {
					if msg := firstNonEmpty(sshOwnAppBad(lang, "", v.Host, info.App), sshOriginCheckBad(lang, terr, info.App)); msg != "" {
						lock(msg)
					}
				}
			}
		}
		if cluster && !v.Active && cerr == nil {
			if msg := sshTargetBad(lang, cfg.Ingress); msg != "" {
				lock(msg)
			}
		}
		if cluster {
			if msg := h.sshConnectorsBad(cctx, a); msg != "" {
				line("err", "ti-server-2", msg)
				if !v.Active {
					lock(msg)
				}
			}
		}
		// SSH-Ziele, die nicht über diese Karte laufen
		if cerr == nil {
			for _, x := range h.sshForeignRules(cctx, a, cfg.Ingress) {
				line("err", "ti-alert-octagon", tr(lang, "Im Tunnel gibt es ein SSH-Ziel für %s ohne Cloudflare Access. Bitte unter „DNS, Proxy und Tunnel-Ziele“ entfernen.", x))
			}
		}
	}
	if v.Open && !v.Closing && !info.Unreadable() && (info.App == nil || !info.Protects) {
		line("err", "ti-alert-octagon", tr(lang, "Achtung: Der Zugang ist offen, aber die Access-Anwendung fehlt oder schützt nicht mehr. Bitte sofort ausschalten."))
		h.sshKick()
	}
	if v.Open && !v.Leftover && !v.Closing {
		host := v.Host
		v.ConnCmd = "ssh <benutzer>@" + host
		v.ConfigLinux = "Host " + host + "\n  ProxyCommand cloudflared access ssh --hostname %h"
		v.ConfigWin = "Host " + host + "\n  ProxyCommand \"C:\\Program Files (x86)\\cloudflared\\cloudflared.exe\" access ssh --hostname %h"
		v.LoginCmd = "cloudflared access login https://" + host
		if cluster {
			line("warn", "ti-arrows-exchange", tr(lang, "Endet bei jedem Rollentausch, spätestens um %s. Danach ist neu freizuschalten.", v.UntilText))
		}
		line("info", "ti-plug-connected", tr(lang, "Nach der Frist und nach „Ausschalten“ kommt niemand neu herein. Eine SSH-Sitzung, die dann schon läuft, kann weiterlaufen – beende sie auf dem Server (Handbuch: „Laufende Sitzungen beenden“)."))
	}
	if check && aerr == nil {
		v.Checks = h.sshChecks(ctx, a, v.Host)
	}

	v.Key = h.sshKeyViewFor(ctx, v, st)

	// Zustand
	switch {
	case v.Closing:
		v.State = "schliesst"
	case v.Mirror:
		v.State = "spiegel"
	case v.Leftover:
		v.State = "reste"
	case v.Open && v.Expired:
		v.State = "abgelaufen"
	case v.Open:
		v.State = "offen"
	case v.Active:
		v.State = "reste"
	case len(locks) > 0:
		v.State = "gesperrt"
		v.Locks = locks
	default:
		v.State = "bereit"
	}
	for _, d := range sshDurations {
		if cluster && d.Key == sshUnlimited {
			continue
		}
		v.Durations = append(v.Durations, sshDurView{Key: d.Key, Label: sshDurLabel(lang, d.Key), Selected: d.Key == sshDefaultDuration})
	}
	return v
}

type sshErrText string

func (e sshErrText) Error() string { return string(e) }

func sshStateText(v *sshView) string {
	if v.Closing {
		v.StateKind = "err"
		return tr(v.Lang, "Der SSH-Zugang wird noch geschlossen (%s). Das PDH versucht es jede Minute, „Ausschalten“ sofort. Gelingt es nicht, lösche im Cloudflare-Konto das SSH-Ziel im Tunnel und den DNS-Eintrag mit dem Vermerk „%s“.", v.ClosingWhy, sshDNSComment)
	}
	switch v.State {
	case "verbund":
		if v.HAUnread != "" {
			v.StateKind = "info"
			if v.Active {
				v.StateKind = "warn"
				return tr(v.Lang, "Der SSH-Zugang ist noch offen. Der Stand des Ausfallschutzes (pdh-ha) ist nicht lesbar (%s); bleibt das so, wird er automatisch beendet – oder jetzt „Ausschalten“.", v.HAUnread)
			}
			return sshClusterUnreadText(v.Lang, v.HAUnread)
		}
		if v.Active {
			v.StateKind = "warn"
			return tr(v.Lang, "Der SSH-Zugang ist noch offen, aber dieser Server ist nicht sicher der aktive im Verbund. Er wird automatisch beendet – oder jetzt „Ausschalten“.")
		}
		v.StateKind = "info"
		return tr(v.Lang, "Dieser Server ist nicht sicher der aktive im Verbund, deshalb wird nichts freigeschaltet.")
	case "spiegel":
		if v.Active {
			v.StateKind = "warn"
			return tr(v.Lang, "Der SSH-Zugang ist offen. Am Spiegel lässt er sich nur ausschalten; freigeschaltet wird am aktiven Server.")
		}
		v.StateKind = "info"
		return tr(v.Lang, "Am Spiegel lässt sich nichts schalten – bitte am aktiven Server.")
	case "reste":
		v.StateKind = "err"
		return tr(v.Lang, "Ein Freischalten wurde nicht zu Ende geführt oder nicht ganz zurückgenommen. „Ausschalten“ räumt auf.")
	case "abgelaufen":
		v.StateKind = "err"
		return tr(v.Lang, "Die Frist ist abgelaufen, der Zugang ist noch nicht ganz beendet. „Ausschalten“ räumt auf.")
	case "offen":
		v.StateKind = "warn"
		if v.Unlimited {
			return tr(v.Lang, "SSH-Zugang ist OFFEN – ohne Frist.")
		}
		return tr(v.Lang, "SSH-Zugang ist OFFEN bis %s (%s).", v.UntilText, v.RemainText)
	case "gesperrt":
		v.StateKind = "info"
		return tr(v.Lang, "Gesperrt: %s", strings.Join(v.Locks, " "))
	case "bereit":
		v.StateKind = "ok"
		return tr(v.Lang, "Bereit – der SSH-Zugang ist ausgeschaltet.")
	}
	return ""
}

// sshChecks: „Prüfen“ – Ziel im Tunnel, DNS-Name, Namensauflösung, Anmeldeseite von Access.
func (h *Handler) sshChecks(ctx context.Context, a *cfAccess, host string) []sshLine {
	var out []sshLine
	lang := ctxLang(ctx)
	add := func(kind, icon, text string) { out = append(out, sshLine{kind, icon, text}) }
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if cfg, err := a.client.TunnelConfig(cctx, a.account, a.tunnel); err != nil {
		add("err", "ti-route", tr(lang, "Ziel im Tunnel nicht lesbar: %s", err.Error()))
	} else {
		found := false
		for _, in := range cfg.Ingress {
			if cfSameHost(in.Hostname, host) {
				found = true
				add("ok", "ti-route", tr(lang, "Ziel im Tunnel: %s → %s", host, in.Service))
			}
		}
		if !found {
			add("info", "ti-route", tr(lang, "Im Tunnel gibt es noch kein Ziel für %s (der Zugang ist aus).", host))
		}
	}
	if zone, err := a.client.ZoneByName(cctx, a.zone); err == nil {
		if recs, err := a.client.Records(cctx, zone.ID); err == nil {
			found := false
			for _, r := range recs {
				if cfSameHost(r.Name, host) && r.Type == "CNAME" {
					found = true
					if r.Proxied {
						add("ok", "ti-world", tr(lang, "DNS: %s → %s (über Cloudflare)", host, r.Content))
					} else {
						add("warn", "ti-world", tr(lang, "DNS: %s → %s (OHNE Proxy)", host, r.Content))
					}
				}
			}
			if !found {
				add("info", "ti-world", tr(lang, "Kein DNS-Eintrag für %s (der Zugang ist aus).", host))
			}
		}
	}
	rc := h.sshReachCheck(cctx, host)
	switch {
	case !rc.Resolves:
		add("info", "ti-search", tr(lang, "Namensauflösung: %s", firstNonEmpty(rc.ResolveErr, tr(lang, "keine Antwort"))))
	case rc.Login:
		add("ok", "ti-login", tr(lang, "Cloudflare Access antwortet mit der Anmeldeseite – der Name ist geschützt."))
	case rc.Err != "":
		add("warn", "ti-search", rc.Err)
	default:
		add("warn", "ti-search", tr(lang, "Der Name löst auf, aber Access antwortet nicht mit der Anmeldeseite (HTTP %d).", rc.Status))
	}
	return out
}

func (h *Handler) sshWhoName(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	if h.db == nil {
		return id
	}
	return h.chatUserName(ctx, id)
}

func (h *Handler) sshHistoryView(ctx context.Context) []sshHistView {
	var out []sshHistView
	for _, e := range h.sshHistory(ctx) {
		out = append(out, sshHistView{At: sshShowTime(e.At, "02.01.2006 15:04"), By: e.By, What: e.What})
	}
	return out
}

// ── Routen ────────────────────────────────────────────────────────────────

func (h *Handler) sshForbidden(w http.ResponseWriter, r *http.Request) {
	http.Error(w, tr(h.requestLang(r), "Keine Berechtigung"), http.StatusForbidden)
}

func (h *Handler) sshRender(w http.ResponseWriter, r *http.Request, notice, kind string, check bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	v := h.sshViewFor(ctx, r, check)
	v.Notice, v.NoticeKind = notice, kind
	h.renderFragment(w, "ssh-card", v)
}

// SSHCardWeb: GET /admin/server-config/ssh/card
func (h *Handler) SSHCardWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshMayView(r) {
		h.sshForbidden(w, r)
		return
	}
	h.sshRender(w, r, "", "", false)
}

// sshMayWrite: Schreibwege der Karte. Sie kommen nur aus der Karte selbst (htmx, gleiche Herkunft) – das
// Sitzungs-Cookie allein (SameSite=Lax) schützt nicht vor Seiten unter derselben Domain.
func (h *Handler) sshMayWrite(w http.ResponseWriter, r *http.Request) bool {
	sfs := r.Header.Get("Sec-Fetch-Site")
	if !h.sshMayAct(r) || (sfs != "" && sfs != "same-origin") || r.Header.Get("HX-Request") != "true" {
		h.sshForbidden(w, r)
		return false
	}
	return true
}

func (h *Handler) sshAtMirror(w http.ResponseWriter, r *http.Request) bool {
	if !h.Mirror().On {
		return false
	}
	h.sshRender(w, r, tr(h.requestLang(r), "Am Spiegel lässt sich nichts schalten – bitte am aktiven Server."), "error", false)
	return true
}

// SSHCheckWeb: POST /admin/server-config/ssh/check (host, emails, own_app) – merkt die Eingaben und prüft.
func (h *Handler) SSHCheckWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshMayWrite(w, r) || h.sshAtMirror(w, r) {
		return
	}
	_ = r.ParseForm()
	h.sshSaveInputs(r.Context(), r.FormValue("host"), r.FormValue("emails"), r.FormValue("own_app"))
	h.sshRender(w, r, tr(h.requestLang(r), "Geprüft."), "ok", true)
}

// sshSaveInputs merkt die Eingaben – nur solange nichts offen oder halb offen ist.
func (h *Handler) sshSaveInputs(ctx context.Context, host, emails, own string) {
	sshMu.Lock()
	defer sshMu.Unlock()
	if st := h.sshHAState(ctx); st.Cluster && !st.Sure() || h.sshLoad(ctx).Active() {
		return
	}
	if host = strings.TrimSpace(host); host != "" {
		if a, err := h.sshAccess(ctx); err == nil {
			if hn, err := sshHostIn(defaultLang, host, a.zone); err == nil {
				_ = h.sshSet(ctx, sshKeyHost, hn)
			}
		}
	}
	if em, err := sshParseEmails(defaultLang, emails); err == nil {
		_ = h.sshSet(ctx, sshKeyEmails, strings.Join(em, ", "))
	}
	_ = h.sshSet(ctx, sshKeyOwnApp, strings.TrimSpace(own))
}

// sshPasswordCheck: das Kennwort der angemeldeten Person erneut (zentrale Prüfung mit Bremse).
func (h *Handler) sshPasswordCheck(r *http.Request) error {
	lang := h.requestLang(r)
	cur, err := h.userByID(r.Context(), getUser(r).ID)
	if err != nil || cur == nil || cur.PasswordHash == "" {
		return errors.New(tr(lang, "Für dein Konto ist kein Kennwort hinterlegt – neue Adressen, ein Zugang ohne Frist und im Verbund jedes Freischalten brauchen eines."))
	}
	pw := r.PostFormValue("password")
	if pw == "" {
		return errors.New(tr(lang, "Bitte gib zur Bestätigung dein Kennwort ein (nötig für neue Adressen, „bis ich ausschalte“ und im Verbund immer)."))
	}
	if out := h.checkCurrentPassword(r, cur, pw); !out.OK {
		return errors.New(out.Text(lang))
	}
	return nil
}

// SSHEnableWeb: POST /admin/server-config/ssh/enable
func (h *Handler) SSHEnableWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshMayWrite(w, r) || h.sshAtMirror(w, r) {
		return
	}
	_ = r.ParseForm()
	lang := h.requestLang(r)
	if r.FormValue("enable") != "on" {
		h.sshRender(w, r, tr(lang, "Bitte den Haken „SSH-Zugang freischalten“ setzen."), "error", false)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), langCtxKey{}, lang), sshStepTimeout*3)
	defer cancel()
	u := getUser(r)
	msg, err := h.sshEnable(ctx, u.ID, cfdByName(r), sshEnableIn{
		Host: r.FormValue("host"), Emails: r.FormValue("emails"), OwnApp: r.FormValue("own_app"),
		Duration: r.FormValue("duration"), ConfirmUnlimited: r.FormValue("confirm_unlimited") == "on",
		ConfirmCluster: r.FormValue("confirm_cluster") == "on",
		Verify:         func() error { return h.sshPasswordCheck(r) }})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	h.sshRender(w, r, msg, "warn", false)
}

// SSHDisableWeb: POST /admin/server-config/ssh/disable
func (h *Handler) SSHDisableWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshMayWrite(w, r) {
		return
	}
	ctx := context.WithValue(r.Context(), langCtxKey{}, h.requestLang(r))
	msg, err := h.sshDisable(ctx, cfdByName(r))
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	h.sshRender(w, r, msg, "ok", false)
}

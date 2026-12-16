package web

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Karte „SSH-Zugang über Cloudflare“ im Reiter „Cloudflare-Tunnel“ (Vorlage widgets/ssh_card.gohtml, Skript
// pdh-ssh.js). Sehen: Server-Einstellungen und „Cloudflare verwalten“. Schalten: zusätzlich das Recht
// „SSH-Zugang über Cloudflare“ – beide überall, nie am Terminal, nie am Spiegel, nie im Verbund (Paket 1).
// Texte nur deutsch wie der übrige Reiter.

// sshMayView: wer die Karte sieht.
func (h *Handler) sshMayView(r *http.Request) bool {
	return coreOpen(r) && h.canServerConfig(r) && h.canCloudflare(r)
}

// sshMayAct: wer schalten darf – beide Rechte überall.
func (h *Handler) sshMayAct(r *http.Request) bool {
	return coreOpen(r) && h.canServerConfig(r) && h.osEverywhere(r, permCloudflare) && h.osEverywhere(r, permSSH)
}

// sshWarnFor: die Warnung der Statusleiste nur für Sitzungen, die die Karte sehen (wie cfdWarnFor).
func (h *Handler) sshWarnFor(r *http.Request) string {
	w := h.sshWarnGet()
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
		out.ResolveErr = "der Name löst nicht auf (DNS braucht manchmal einige Minuten)"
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
		out.Err = "Cloudflare antwortet nicht: " + err.Error()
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
	CanView, CanAct             bool
	Mirror, Cluster             bool
	Notice, NoticeKind          string
	State, StateText, StateKind string
	Locks                       []string
	Lines                       []sshLine // Zustandszeilen
	Checks                      []sshLine // Ergebnis von „Prüfen“
	Zone, Host, Emails, OwnApp  string
	Durations                   []sshDurView
	TokenHint                   bool
	// offen
	Open, Unlimited, Expired bool
	UntilText, RemainText    string
	ByText, AtText           string
	ConnCmd, ConfigLinux     string
	ConfigWin, LoginCmd      string
	Journal                  string
	// sshd-Härtung (nur Hinweis)
	DisableCmd string
	History    []sshHistView
}

func sshShowTime(s, layout string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ""
	}
	return t.Local().Format(layout)
}

func sshRemain(until time.Time, now time.Time) string {
	d := until.Sub(now)
	if d <= 0 {
		return "abgelaufen"
	}
	m := int((d + time.Minute - 1) / time.Minute)
	if m >= 60 {
		return "noch " + strconv.Itoa(m/60) + " h " + strconv.Itoa(m%60) + " min"
	}
	return "noch " + strconv.Itoa(m) + " min"
}

// sshViewFor stellt die Karte zusammen. check: zusätzlich Erreichbarkeit prüfen.
func (h *Handler) sshViewFor(ctx context.Context, r *http.Request, check bool) *sshView {
	v := &sshView{CanView: h.sshMayView(r), CanAct: h.sshMayAct(r), Mirror: h.Mirror().On}
	v.StateKind = "info"
	defer func() { v.StateText = sshStateText(v) }()
	if !v.CanView {
		return v
	}
	if h.maintCluster() {
		v.Cluster, v.State = true, "verbund"
		return v
	}
	if v.CanAct && !v.Mirror {
		h.sshWatchOnce(ctx) // eine abgelaufene Frist wird schon beim Öffnen der Karte beendet
	}
	sv := h.sshLoad(ctx)
	now := h.sshNow()
	v.History = h.sshHistoryView(ctx)
	v.Host, v.Emails, v.OwnApp = sv.Host, sv.Emails, sv.OwnApp
	v.Open, v.Unlimited, v.Expired = sv.Open(), sv.Unlimited(), sv.Expired(now)
	if v.Open {
		v.ByText = h.sshWhoName(ctx, sv.By)
		v.AtText = sshShowTime(sv.At, "02.01.2006 15:04")
		if v.Unlimited {
			v.UntilText, v.RemainText = "ohne Frist – bis zum Ausschalten", ""
		} else if t := sv.UntilTime(); !t.IsZero() {
			v.UntilText, v.RemainText = t.Local().Format("02.01.2006 15:04"), sshRemain(t, now)
		}
	}

	var locks []string
	lock := func(s string) { locks = append(locks, s) }

	// Cloudflare: Token, Domain, Tunnel – ohne diese Angaben gibt es nichts zu schalten.
	a, aerr := h.sshAccess(ctx)
	if aerr == nil && a.tunnel == "" {
		aerr = sshErrText("Kein Tunnel-Token eingetragen – der Zugang braucht einen Tunnel, den das PDH verwaltet.")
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
		v.Lines = append(v.Lines, sshLine{"err", "ti-server-off", "sshd-Stand nicht lesbar: " + perr.Error()})
		lock("Der sshd-Stand ist nicht lesbar.")
	case !st.Available:
		v.Lines = append(v.Lines, sshLine{"info", "ti-info-circle", firstNonEmpty(st.Reason, "Der SSH-Dienst lässt sich hier nicht prüfen.")})
		lock(firstNonEmpty(st.Reason, "Der SSH-Dienst lässt sich hier nicht prüfen."))
	case !st.Installed || !st.Active:
		v.Lines = append(v.Lines, sshLine{"err", "ti-server-off", "sshd läuft nicht. Installiere ihn selbst, zum Beispiel mit „sudo apt install openssh-server“ – das PDH installiert nichts."})
		lock("sshd läuft nicht.")
	default:
		v.Lines = append(v.Lines, sshLine{"ok", "ti-circle-check", "sshd läuft (Dienst " + firstNonEmpty(st.Unit, "ssh") + ", Port " + strconv.Itoa(st.Port()) + ")."})
		unit := firstNonEmpty(st.Unit, "ssh")
		v.Journal = "sudo journalctl -u " + unit + " --since \"-1 day\" --no-pager | grep -E \"Accepted|Failed\""
		switch {
		case st.PasswordAuth == nil:
			v.Lines = append(v.Lines, sshLine{"info", "ti-help-circle", "Ob der sshd Kennwörter annimmt, ließ sich nicht lesen."})
		case *st.PasswordAuth:
			v.Lines = append(v.Lines, sshLine{"warn", "ti-alert-triangle", "Der sshd nimmt Kennwörter an. Mit Cloudflare Access davor ist das vertretbar, besser sind Schlüssel – lege zuerst einen Schlüssel für dein Konto an (ssh-copy-id), sonst sperrst du dich aus, und schalte dann die Kennwortanmeldung ab. Das PDH ändert den sshd nie."})
			v.DisableCmd = "echo 'PasswordAuthentication no' | sudo tee /etc/ssh/sshd_config.d/10-pdh-nur-schluessel.conf && sudo sshd -t && sudo systemctl reload " + unit
		default:
			v.Lines = append(v.Lines, sshLine{"ok", "ti-key", "Der sshd nimmt nur Schlüssel an (keine Kennwörter)."})
		}
		if st.RootLogin == "yes" {
			v.Lines = append(v.Lines, sshLine{"warn", "ti-alert-triangle", "Der sshd erlaubt die Anmeldung als root mit Kennwort (PermitRootLogin yes). Besser „prohibit-password“ oder „no“."})
		}
		v.Lines = append(v.Lines, sshLine{"info", "ti-shield-lock", "Wer sich bei Fehlversuchen sperren lassen will, richtet zusätzlich fail2ban ein – das PDH installiert es nicht."})
	}
	// Access
	var info sshAccessInfo
	if aerr != nil {
		v.Lines = append(v.Lines, sshLine{"err", "ti-cloud-off", "Cloudflare: " + aerr.Error()})
		lock("Cloudflare ist nicht eingerichtet: " + aerr.Error())
	} else {
		cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		info = h.sshReadAccess(cctx, a, v.Host, sv.OwnApp)
		cancel()
		switch {
		case info.AuthErr:
			v.TokenHint = true
			v.Lines = append(v.Lines, sshLine{"err", "ti-key-off", sshTokenRightsHint})
			lock("Dem API-Token fehlen die Rechte für Cloudflare Access.")
		case info.Err != "":
			v.Lines = append(v.Lines, sshLine{"err", "ti-cloud-off", "Access nicht lesbar: " + info.Err})
			lock("Cloudflare Access ließ sich nicht lesen.")
		case info.App != nil && info.Protects:
			t := "Access-Anwendung „" + info.App.Name + "“ schützt " + v.Host
			if len(info.Emails) > 0 {
				t += " (erlaubt: " + strings.Join(info.Emails, ", ") + ")"
			}
			v.Lines = append(v.Lines, sshLine{"ok", "ti-shield-check", t + "."})
		case info.App != nil:
			v.Lines = append(v.Lines, sshLine{"err", "ti-shield-x", "Access-Anwendung „" + info.App.Name + "“ genügt nicht: " + info.Reason})
			lock("Die Access-Anwendung genügt nicht.")
		case sv.OwnApp != "":
			v.Lines = append(v.Lines, sshLine{"err", "ti-shield-x", info.Reason})
			lock("Die selbst angelegte Access-Anwendung wurde nicht gefunden.")
		default:
			v.Lines = append(v.Lines, sshLine{"info", "ti-shield", "Noch keine Access-Anwendung für " + v.Host + " – das PDH legt sie beim Freischalten an (nur für die eingetragenen E-Mail-Adressen)."})
		}
	}
	if v.Open && info.Readable && (info.App == nil || !info.Protects) {
		v.Lines = append(v.Lines, sshLine{"err", "ti-alert-octagon", "Achtung: Der Zugang ist offen, aber die Access-Anwendung fehlt oder schützt nicht mehr. Bitte sofort ausschalten."})
	}
	if v.Open {
		host := v.Host
		v.ConnCmd = "ssh <benutzer>@" + host
		v.ConfigLinux = "Host " + host + "\n  ProxyCommand cloudflared access ssh --hostname %h"
		v.ConfigWin = "Host " + host + "\n  ProxyCommand \"C:\\Program Files (x86)\\cloudflared\\cloudflared.exe\" access ssh --hostname %h"
		v.LoginCmd = "cloudflared access login https://" + host
	}
	if check && aerr == nil {
		v.Checks = h.sshChecks(ctx, a, v.Host)
	}

	// Zustand
	switch {
	case v.Mirror:
		v.State = "spiegel"
	case v.Open && v.Expired:
		v.State = "abgelaufen"
	case v.Open:
		v.State = "offen"
	case len(locks) > 0:
		v.State = "gesperrt"
		v.Locks = locks
	default:
		v.State = "bereit"
	}
	if v.Open {
		v.Locks = nil
	}
	sel := sshDefaultDuration
	for _, d := range sshDurations {
		v.Durations = append(v.Durations, sshDurView{Key: d.Key, Label: d.Label, Selected: d.Key == sel})
	}
	return v
}

type sshErrText string

func (e sshErrText) Error() string { return string(e) }

func sshStateText(v *sshView) string {
	switch v.State {
	case "verbund":
		v.StateKind = "info"
		return "Im Verbund kommt der SSH-Zugang mit einer späteren Version."
	case "spiegel":
		v.StateKind = "info"
		if v.Open {
			return "Der SSH-Zugang ist offen. Am Spiegel lässt sich nur lesen – geschaltet wird am aktiven Server."
		}
		return "Am Spiegel lässt sich nichts schalten – bitte am aktiven Server."
	case "abgelaufen":
		v.StateKind = "err"
		return "Die Frist ist abgelaufen, der Zugang ist noch nicht ganz beendet. „Ausschalten“ räumt auf."
	case "offen":
		v.StateKind = "warn"
		if v.Unlimited {
			return "SSH-Zugang ist OFFEN – ohne Frist."
		}
		return "SSH-Zugang ist OFFEN bis " + v.UntilText + " (" + v.RemainText + ")."
	case "gesperrt":
		v.StateKind = "info"
		return "Gesperrt: " + strings.Join(v.Locks, " ")
	case "bereit":
		v.StateKind = "ok"
		return "Bereit – der SSH-Zugang ist ausgeschaltet."
	}
	return ""
}

// sshChecks: „Prüfen“ – Ziel im Tunnel, DNS-Name, Namensauflösung, Anmeldeseite von Access.
func (h *Handler) sshChecks(ctx context.Context, a *cfAccess, host string) []sshLine {
	var out []sshLine
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if cfg, err := a.client.TunnelConfig(cctx, a.account, a.tunnel); err != nil {
		out = append(out, sshLine{"err", "ti-route", "Ziel im Tunnel nicht lesbar: " + err.Error()})
	} else {
		found := false
		for _, in := range cfg.Ingress {
			if cfSameHost(in.Hostname, host) {
				found = true
				out = append(out, sshLine{"ok", "ti-route", "Ziel im Tunnel: " + host + " → " + in.Service})
			}
		}
		if !found {
			out = append(out, sshLine{"info", "ti-route", "Im Tunnel gibt es noch kein Ziel für " + host + " (der Zugang ist aus)."})
		}
	}
	if zone, err := a.client.ZoneByName(cctx, a.zone); err == nil {
		if recs, err := a.client.Records(cctx, zone.ID); err == nil {
			found := false
			for _, r := range recs {
				if cfSameHost(r.Name, host) && r.Type == "CNAME" {
					found = true
					out = append(out, sshLine{"ok", "ti-world", "DNS: " + host + " → " + r.Content + map[bool]string{true: " (über Cloudflare)", false: " (OHNE Proxy)"}[r.Proxied]})
				}
			}
			if !found {
				out = append(out, sshLine{"info", "ti-world", "Kein DNS-Eintrag für " + host + " (der Zugang ist aus)."})
			}
		}
	}
	rc := h.sshReachCheck(cctx, host)
	switch {
	case !rc.Resolves:
		out = append(out, sshLine{"info", "ti-search", "Namensauflösung: " + firstNonEmpty(rc.ResolveErr, "keine Antwort")})
	case rc.Login:
		out = append(out, sshLine{"ok", "ti-login", "Cloudflare Access antwortet mit der Anmeldeseite – der Name ist geschützt."})
	case rc.Err != "":
		out = append(out, sshLine{"warn", "ti-search", rc.Err})
	default:
		out = append(out, sshLine{"warn", "ti-search", "Der Name löst auf, aber Access antwortet nicht mit der Anmeldeseite (HTTP " + strconv.Itoa(rc.Status) + ")."})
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

// sshMayWrite: schalten und prüfen mit gespeicherten Eingaben – nie am Spiegel.
func (h *Handler) sshMayWrite(w http.ResponseWriter, r *http.Request) bool {
	if !h.sshMayAct(r) {
		h.sshForbidden(w, r)
		return false
	}
	if h.Mirror().On {
		h.sshRender(w, r, "Am Spiegel lässt sich nichts schalten – bitte am aktiven Server.", "error", false)
		return false
	}
	return true
}

// SSHCheckWeb: POST /admin/server-config/ssh/check (host, emails, own_app) – speichert die Eingaben und prüft.
func (h *Handler) SSHCheckWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshMayWrite(w, r) {
		return
	}
	_ = r.ParseForm()
	ctx := r.Context()
	if sv := h.sshLoad(ctx); !sv.Open() && !h.maintCluster() { // bei offenem Zugang bleiben die Eingaben, wie sie sind
		if host := strings.TrimSpace(r.FormValue("host")); host != "" {
			if a, err := h.sshAccess(ctx); err == nil {
				if hn, err := sshHostIn(host, a.zone); err == nil {
					_ = h.sshSet(ctx, sshKeyHost, hn)
				}
			}
		}
		if em, err := sshParseEmails(r.FormValue("emails")); err == nil {
			_ = h.sshSet(ctx, sshKeyEmails, strings.Join(em, ", "))
		}
		_ = h.sshSet(ctx, sshKeyOwnApp, strings.TrimSpace(r.FormValue("own_app")))
	}
	h.sshRender(w, r, "Geprüft.", "ok", true)
}

// SSHEnableWeb: POST /admin/server-config/ssh/enable
func (h *Handler) SSHEnableWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshMayWrite(w, r) {
		return
	}
	_ = r.ParseForm()
	if r.FormValue("enable") != "on" {
		h.sshRender(w, r, "Bitte den Haken „SSH-Zugang freischalten“ setzen.", "error", false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), sshStepTimeout*3)
	defer cancel()
	u := getUser(r)
	msg, err := h.sshEnable(ctx, u.ID, cfdByName(r), sshEnableIn{
		Host: r.FormValue("host"), Emails: r.FormValue("emails"), OwnApp: r.FormValue("own_app"),
		Duration: r.FormValue("duration"), ConfirmUnlimited: r.FormValue("confirm_unlimited") == "on"})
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
	ctx, cancel := context.WithTimeout(r.Context(), sshStepTimeout*3)
	defer cancel()
	msg, err := h.sshDisable(ctx, cfdByName(r), false)
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	h.sshRender(w, r, msg+".", "ok", false)
}

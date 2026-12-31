package web

// Internetzugang, Karte „Proxy“ (eigenes Zertifikat: internet_ident.go). Das Kennwort geht mit „Prüfen“ genau einmal an den Update-Agenten; der hebt die geprüften
// Angaben zehn Minuten auf. „Anwenden“ schickt nur noch deren Kennung – die Seite bekommt das Kennwort nie zurück, und im
// PDH und seiner Datenbank steht es nirgends.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"pdh/internal/inet"
)

type inetProxyState struct {
	URL     string   `json:"url"`
	User    string   `json:"user"`
	Direct  []string `json:"direct"`
	Relay   bool     `json:"relay"`
	RelayUp bool     `json:"relay_up"`
	ID      string   `json:"id"`

	Cert *inet.Cert   `json:"cert"` // eigenes Zertifikat, nur öffentliche Angaben
	Own  *inetCertRow `json:"-"`    // dasselbe für die Anzeige
}

type inetFoundProxy struct {
	Where string `json:"where"`
	Addr  string `json:"addr"`
	Info  bool   `json:"info"` // stört nicht
}

type inetProxyDraft struct {
	ID      string         `json:"id"`
	Proxy   inetProxyState `json:"proxy"`
	Results []inet.Result  `json:"results"`

	Peer *inet.PeerProbe `json:"peer"` // Prüfung am anderen Server
}

type inetProxyCard struct {
	Now                *inetProxyState
	Found, Notes       []inetFoundProxy
	URL, User, Direct  string // Eingaben
	Open               bool   // Formular aufgeklappt zeigen
	Missing            []string
	Draft              *inetProxyDraft
	Trial              []inetRow
	NoneOK, PlainLogin bool   // kein Ziel erreichbar; Anmeldung ginge unverschlüsselt zum Proxy
	CertOpen, Again    bool   // Abschnitt „Eigenes Zertifikat“ aufgeklappt; die Datei ist noch einmal zu wählen
	Unasked            string // der Proxy hat nicht nach dem Zertifikat gefragt: all | self | peer
}

func inetProxyKey(st inetAgentStatus) string {
	if st.Proxy == nil {
		return ""
	}
	return st.Proxy.ID
}

func inetProxyCardFor(lang string, st inetAgentStatus) (c inetProxyCard) {
	c.Now = st.Proxy
	if c.Now != nil {
		c.Now.Own = c.Now.own(lang, time.Now())
		c.CertOpen = c.Now.Own != nil
	}
	for _, f := range st.Found {
		if f.Info {
			c.Notes = append(c.Notes, f)
		} else {
			c.Found = append(c.Found, f)
		}
	}
	if st.Proxy != nil {
		c.URL, c.User, c.Direct = st.Proxy.URL, st.Proxy.User, strings.Join(st.Proxy.Direct, "\n")
	}
	return c
}

func (p *inetPanel) proxyDraft(d *inetProxyDraft, targets []inet.Target) {
	d.Proxy.Own = d.Proxy.own(p.Lang, time.Now())
	p.Proxy.Draft, p.Proxy.Unasked = d, inetUnasked(d.Results, d.Peer)
	p.Proxy.Trial = inetRows(p.Lang, targets, d.Results)
	p.Proxy.NoneOK = len(p.Proxy.Trial) > 0 && !slices.ContainsFunc(p.Proxy.Trial, func(r inetRow) bool { return r.Kind != "err" })
	p.HA.trial(p.Lang, targets, d.Peer)
	p.Proxy.PlainLogin = d.Proxy.User != "" && strings.HasPrefix(d.Proxy.URL, "http://")
}

// inetProxyLines: Zeilen des Widgets.
func inetProxyLines(lang string, st inetAgentStatus) (out []sshLine) {
	c := inetProxyCardFor(lang, st)
	switch p := c.Now; {
	case p != nil && p.Relay && !p.RelayUp:
		out = append(out, sshLine{"err", "ti-plug-off", tr(lang, "Die Verbindung zum Proxy läuft nicht")})
	case p != nil:
		out = append(out, sshLine{"ok", "ti-route", tr(lang, "Proxy: %s", p.URL)})
	case len(c.Found) > 0:
		out = append(out, sshLine{"info", "ti-route", tr(lang, "Proxy am Server von Hand eingetragen")})
	}
	if c.Now != nil && c.Now.Own != nil {
		own := c.Now.Own
		text := tr(lang, "gültig bis %s", own.Until)
		if own.Note != "" {
			text = own.Note
		}
		out = append(out, sshLine{own.Kind, "ti-id-badge-2", tr(lang, "Eigenes Zertifikat für den Proxy") + ": " + text})
	}
	return out
}

// ── Vorschlag für die Ausnahmen ─────────────────────────────

var inetURLHostRe = regexp.MustCompile(`(?i)\bhttps?://(?:[^\s/"'@]*@)?([a-z0-9][a-z0-9.-]*)`)

// inetInsideNames: Rechnernamen aus den Einstellungen, die ins eigene Netz zeigen. Über einen Proxy gerufen, wären sie nicht
// erreichbar – und nur an der Adresse erkennt kein Programm, dass ein Name im Haus steht.
func (h *Handler) inetInsideNames(ctx context.Context) []string {
	var names []string
	add := func(text string) {
		for _, m := range inetURLHostRe.FindAllStringSubmatch(text, -1) {
			n := strings.ToLower(strings.Trim(m[1], "."))
			if _, err := netip.ParseAddr(n); err != nil && n != "" && n != "localhost" && !slices.Contains(names, n) && len(names) < 40 {
				names = append(names, n)
			}
		}
	}
	for _, kv := range os.Environ() {
		if k, v, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "PDH_") {
			if u, err := url.Parse(v); err == nil && u.Host != "" {
				add(v)
			}
		}
	}
	if h.db != nil {
		if rows, err := h.db.Query(ctx, `SELECT config::text FROM import_export_connections WHERE enabled LIMIT 200`); err == nil {
			for rows.Next() {
				var s string
				if rows.Scan(&s) == nil {
					add(s)
				}
			}
			rows.Close()
		}
	}
	return inetPrivateNames(ctx, names, net.DefaultResolver.LookupNetIP)
}

func inetPrivateNames(ctx context.Context, names []string, lookup func(context.Context, string, string) ([]netip.Addr, error)) []string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	in := make([]bool, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ips, _ := lookup(ctx, "ip", n)
			in[i] = slices.ContainsFunc(ips, func(ip netip.Addr) bool { ip = ip.Unmap(); return ip.IsPrivate() || ip.IsLoopback() })
		}()
	}
	wg.Wait()
	var out []string
	for i, n := range names {
		if in[i] {
			out = append(out, n)
		}
	}
	return out
}

// inetNotDirect: welche dieser Namen noch über den Proxy gingen.
func inetNotDirect(names, direct []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return slices.ContainsFunc(direct, func(e string) bool {
			e = strings.TrimPrefix(e, ".")
			return n == e || strings.HasSuffix(n, "."+e)
		})
	})
}

// inetProxySuggest ergänzt den Vorschlag; nicht bei den Nachfragen der Karte, denn das kostet Zeit.
func (h *Handler) inetProxySuggest(ctx context.Context, p *inetPanel) {
	if p.WhyNot != "" || p.Polling || len(p.Proxy.Found) > 0 {
		return
	}
	direct := slices.Clone(p.St.Fixed)
	if d := p.Proxy.Draft; d != nil {
		direct = append(direct, d.Proxy.Direct...)
	} else if p.Proxy.Now != nil {
		direct = append(direct, p.Proxy.Now.Direct...)
	}
	p.Proxy.Missing = inetNotDirect(h.inetInsideNames(ctx), direct)
	if p.Proxy.Now == nil && p.Proxy.Draft == nil && !p.Proxy.Open {
		p.Proxy.Direct, p.Proxy.Missing = strings.Join(p.Proxy.Missing, "\n"), nil // gleich ins Feld
	}
}

// ── Routen ──────────────────────────────────────────────────

func (p *inetPanel) proxyBlocked() error {
	switch {
	case p.WhyNot != "":
		return errors.New(p.WhyNot)
	case p.Polling:
		return trErrorf("Weitere Änderungen gehen erst, wenn diese abgeschlossen ist.")
	case len(p.Proxy.Found) > 0:
		return trErrorf("Am Server ist schon ein Proxy von Hand eingetragen. Das PDH ändert daran nichts.")
	}
	return nil
}

// InternetProxyCheckWeb: POST /proxy-check – Angaben prüfen und am Server ausprobieren, ohne etwas zu ändern.
func (h *Handler) InternetProxyCheckWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	ctx := r.Context()
	ident, identErr := inetIdentForm(w, r)
	p := h.inetPanelFor(ctx, r)
	in := struct{ url, user, pass, direct string }{r.FormValue("proxy_url"), strings.TrimSpace(r.FormValue("proxy_user")), r.FormValue("proxy_pass"), r.FormValue("proxy_direct")}
	p.Proxy.URL, p.Proxy.User, p.Proxy.Direct, p.Proxy.Open = in.url, in.user, in.direct, true
	p.Proxy.CertOpen = p.Proxy.CertOpen || ident.given || ident.off || identErr != nil
	err := p.proxyBlocked()
	if err == nil {
		if identErr != nil && in.url == "" { // zu groß: Auch die anderen Felder kamen nicht an
			err = identErr
		} else if addr, e := inet.ParseProxyURL(in.url); e != nil {
			err = inField("proxy_url", inetTextErr(e))
		} else if e := inet.CheckLogin(in.user, in.pass); e != nil {
			err = inField("proxy_user", inetTextErr(e))
		} else if _, e := inet.ParseExceptions(in.direct); e != nil {
			err = inField("proxy_direct", inetTextErr(e))
		} else if identErr != nil {
			err = identErr
		} else if e := (inet.Proxy{URL: addr}).IdentFits(); e != nil && ident.given {
			err = inField("proxy_url", inetTextErr(e))
		}
	}
	targets := h.inetTargets(ctx, p.St, true)
	if err == nil {
		keys := []string{}
		for _, t := range h.inetTargets(ctx, p.St, false) {
			if t.Probe != "" {
				keys = append(keys, t.Key)
			}
		}
		var res struct {
			Draft *inetProxyDraft `json:"draft"`
		}
		err = h.netAgentCall(ctx, 55*time.Second, http.MethodPost, "/v1/internet/proxy/check",
			map[string]any{"url": in.url, "user": in.user, "password": in.pass, "direct": in.direct, "keys": keys, "ident": ident.secret, "no_ident": ident.off}, &res)
		if err != nil && inetPassMissing.MatchString(err.Error()) {
			err = inField("proxy_pass", err)
		} else if err != nil && inetIdentMissing.MatchString(err.Error()) {
			err = inField("proxy_cert", err)
		}
		if err == nil && res.Draft != nil {
			p.proxyDraft(res.Draft, targets)
		}
	}
	p.Proxy.Again = err != nil && ident.given
	h.inetProxySuggest(ctx, p)
	h.inetRender(w, p, err)
}

// inetIdentMissing: Meldungen des Agenten zum eigenen Zertifikat.
var inetIdentMissing = regexp.MustCompile(`^(Das eigene Zertifikat gilt nur|Das gespeicherte Zertifikat ist nicht lesbar\.|Ein eigenes Zertifikat geht nur)`)

// inetPassMissing: Meldungen des Agenten, die zum Kennwortfeld gehören.
var inetPassMissing = regexp.MustCompile(`^(Bitte das Kennwort eintragen\.|Das gespeicherte Kennwort ist nicht lesbar\.)`)

// updateProxyTrouble: Scheitert die Suche nach Updates und geht der Server über einen Proxy, sagt sie, ob es an ihm liegt.
func (h *Handler) updateProxyTrouble(ctx context.Context, lang string) string {
	st, err := h.inetAgent(ctx)
	if err != nil {
		return ""
	}
	addr := ""
	if st.Proxy != nil {
		addr = strings.TrimPrefix(strings.TrimPrefix(st.Proxy.URL, "http://"), "https://")
	} else if c := inetProxyCardFor(lang, st); len(c.Found) > 0 {
		addr = c.Found[0].Addr
	} else {
		return ""
	}
	var res struct {
		Results []inet.Result `json:"results"`
	}
	if err := h.netAgentCall(ctx, 15*time.Second, http.MethodPost, "/v1/internet/probe", map[string]any{"keys": []string{"github"}}, &res); err != nil || len(res.Results) == 0 {
		return ""
	}
	r := res.Results[0]
	if !r.Proxy || r.State.Good() {
		return ""
	}
	_, _, text, next := inetExplain(lang, r)
	if r.State == inet.StateDown {
		text, next = tr(lang, "GitHub antwortet über den Proxy nicht"), tr(lang, "Der Grund kann auch der Proxy selbst sein.")
	}
	if addr != "" {
		text += " (" + addr + ")"
	}
	return text + ". " + next
}

// InternetProxyApplyWeb: POST /proxy-apply – draft = Kennung der geprüften Angaben, reauth_password.
func (h *Handler) InternetProxyApplyWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	p := h.inetPanelFor(r.Context(), r)
	err := p.proxyBlocked()
	d := p.St.Draft
	if err == nil {
		if d == nil || d.ID != r.FormValue("draft") {
			p.Proxy.Open = true
			err = trErrorf("Die geprüften Angaben gelten nicht mehr. Bitte noch einmal prüfen.")
		} else {
			p.proxyDraft(d, h.inetTargets(r.Context(), p.St, true))
			if !h.netReauth(r, getUser(r)) {
				err = inField("reauth_password", trErrorf("Bitte gib zur Bestätigung dein richtiges Kennwort ein."))
			}
		}
	}
	if err != nil {
		h.inetRender(w, p, err)
		return
	}
	how := "ohne Anmeldung"
	if d.Proxy.User != "" {
		how = "mit Anmeldung"
	}
	if d.Proxy.Cert != nil {
		how += ", mit eigenem Zertifikat"
	}
	h.inetChange(w, r, p, map[string]any{"action": "proxy_set", "draft": d.ID},
		"Internetzugang: "+ssoActorName(getUser(r))+" trägt am Server den Proxy "+d.Proxy.URL+" ein ("+how+"). Darüber läuft dann der Internetverkehr des Servers.")
}

// InternetProxyRemoveWeb: POST /proxy-remove.
func (h *Handler) InternetProxyRemoveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	p := h.inetPanelFor(r.Context(), r)
	switch {
	case p.WhyNot != "":
		h.inetRender(w, p, errors.New(p.WhyNot))
	case p.Proxy.Now == nil:
		h.inetRender(w, p, trErrorf("Es ist kein Proxy eingetragen"))
	case !h.netReauth(r, getUser(r)):
		h.inetRender(w, p, inField("reauth_password", trErrorf("Bitte gib zur Bestätigung dein richtiges Kennwort ein.")))
	default:
		h.inetChange(w, r, p, map[string]any{"action": "proxy_off"},
			"Internetzugang: "+ssoActorName(getUser(r))+" entfernt den Proxy "+p.Proxy.Now.URL+" vom Server.")
	}
}

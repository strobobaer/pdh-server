package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/hostnet"
)

// „Adresse bearbeiten“ auf der Karte „Dieser Server“ (Seite Netzwerk): andere IPv4-Adresse, Gateway,
// DNS-Server und Suchdomäne einstellen oder zurück auf DHCP. Drei Schritte in demselben Fragment:
//
//	GET  /admin/network/server?edit=1    Formular (Werte der Karte vorbelegt)
//	POST /admin/network/server/edit      step=form: zurück zum Formular (Werte bleiben)
//	                                     step=check: Eingaben prüfen, Vorschau vorher/nachher mit Warnungen
//	                                     step=apply: Kennwort bzw. frische Anmeldung, dann an den Update-Agenten
//
// Nur mit canServerConfig. Web und Agent prüfen unabhängig voneinander (hostnet.CheckChange); der
// Agent entscheidet. Ob die neue Adresse im Netz schon belegt ist und das Gateway antwortet, prüft
// das Skript auf dem Server beim Anwenden (arping/ping) – scheitert es dort, wurde nichts geändert.
// Im Verbund: nur am Spiegel; am aktiven Server erst nach einem Rollentausch (Entwurf 2026-12-19).

const (
	netEditModeStatic = "static"
	netEditModeDHCP   = "dhcp"

	netSrvMsgEditAlreadyDHCP = "Die Adresse ist schon automatisch (DHCP)."
	netSrvMsgEditNeedPass    = "Bitte gib zur Bestätigung dein Kennwort ein."
	netSrvMsgEditBadPass     = "Das Kennwort stimmt nicht – es wurde nichts geändert."
	netSrvMsgEditNeedAck     = "Bitte bestätige, dass der Server danach unter der alten Adresse nicht mehr erreichbar ist."
	netSrvMsgEditNoChange    = "Es gibt nichts zu ändern – die Eingaben entsprechen der jetzigen Einstellung."
)

// NetEditRow: eine Zeile der Vorschau.
type NetEditRow struct {
	Label, Old, New string
	Changed         bool
}

// NetEditView: Formular bzw. Vorschau „Adresse bearbeiten“.
type NetEditView struct {
	Mode                                    string // netEditModeStatic oder netEditModeDHCP
	Addr, Gateway, DNS1, DNS2, DNS3, Search string
	Preview                                 bool // Vorschau statt Formular
	Rows                                    []NetEditRow
	Warn                                    []string
	NewSubnet, Ack, NeedPass                bool
	Minutes                                 int // Frist bis zum Rückfall in Minuten

	changed bool
	check   hostnet.Checked
	newAddr string // neue Adresse ohne Präfix ("" bei DHCP)
}

// IsDHCP: Wunsch „zurück auf DHCP“.
func (e NetEditView) IsDHCP() bool { return e.Mode == netEditModeDHCP }

// netEditInit: Formular mit den Werten der Karte.
func netEditInit(v NetServerView) *NetEditView {
	e := &NetEditView{Mode: netEditModeStatic}
	if n := v.Cards[0].Net; n != nil {
		e.Addr, e.Gateway = n.Addr, n.Gateway
		d := n.DNS4()
		for i, p := range []*string{&e.DNS1, &e.DNS2, &e.DNS3} {
			if i < len(d) {
				*p = d[i]
			}
		}
	}
	return e
}

// netEditFrom liest das Formular (Leerzeichen am Rand fallen weg).
func netEditFrom(f url.Values) *NetEditView {
	g := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	e := &NetEditView{Mode: netEditModeStatic, Addr: g("ip"), Gateway: g("gw"), DNS1: g("dns1"), DNS2: g("dns2"), DNS3: g("dns3"),
		Search: g("search"), Ack: f.Get("ack_subnet") == "1"}
	if f.Get("mode") == netEditModeDHCP {
		e.Mode = netEditModeDHCP
	}
	return e
}

func (e *NetEditView) change() hostnet.Change {
	return hostnet.Change{Addr: e.Addr, Gateway: e.Gateway, DNS: []string{e.DNS1, e.DNS2, e.DNS3}, Search: []string{e.Search}}
}

// netEditValidate prüft die Eingaben gegen den Zustand der Karte und die Regeln des Verbunds und
// füllt Vorschau (Zeilen, Warnungen) – ohne Rückwirkung auf den Server. Ergebnis: Fehlertext oder "".
func (h *Handler) netEditValidate(ctx context.Context, v NetServerView, e *NetEditView) string {
	cur := v.Cards[0].Net
	if cur == nil {
		return netSrvMsgNoAddr
	}
	e.Rows, e.Warn, e.NewSubnet, e.newAddr, e.Minutes = nil, nil, false, "", hostnet.RollbackSameNet/60
	row := func(label, old, nw string) {
		e.Rows = append(e.Rows, NetEditRow{Label: label, Old: old, New: nw, Changed: old != nw})
		if old != nw {
			e.changed = true
		}
	}
	e.changed = false
	oldMode := netModeText(cur)
	oldSearch := "–" // die jetzigen Suchdomänen liest die Karte nicht
	if e.IsDHCP() {
		if cur.Mode != hostnet.ModeStatic {
			return netSrvMsgEditAlreadyDHCP
		}
		if v.ActiveInCluster {
			return netSrvMsgActiveAddr
		}
		row("Art", oldMode, "automatisch (DHCP)")
		row("Adresse", firstNonEmpty(cur.Addr, "–"), "vom Router (DHCP)")
		row("Gateway", firstNonEmpty(cur.Gateway, "–"), "vom Router (DHCP)")
		row("DNS", firstNonEmpty(strings.Join(cur.DNS, ", "), "–"), "vom Router (DHCP)")
		e.Warn = append(e.Warn,
			"Die feste Einstellung von PDH wird entfernt; der Router vergibt danach eine Adresse. Sie kann von der bisherigen abweichen.",
			"Danach den Server unter der vom Router vergebenen Adresse öffnen – sie steht im Router bzw. an der Konsole des Servers.")
		e.Minutes = hostnet.RollbackSameNet / 60
		e.warnCluster(v)
		return ""
	}
	chk, err := hostnet.CheckChange(e.change(), *cur, v.exclude)
	if err != nil {
		return err.Error()
	}
	if v.ActiveInCluster && chk.NewAddr {
		return netSrvMsgActiveAddr
	}
	if err := h.netProbeAll(ctx, chk.DNS); err != nil {
		return err.Error()
	}
	e.check, e.newAddr, e.NewSubnet = chk, chk.Prefix.Addr().String(), chk.NewSubnet
	e.Minutes = chk.Rollback() / 60
	// Eingaben vereinheitlichen (z. B. doppelte DNS-Server fallen weg)
	e.Addr, e.Gateway = chk.Addr, chk.Gateway
	e.DNS1, e.DNS2, e.DNS3 = "", "", ""
	for i, p := range []*string{&e.DNS1, &e.DNS2, &e.DNS3} {
		if i < len(chk.DNS) {
			*p = chk.DNS[i]
		}
	}
	e.Search = strings.Join(chk.Search, ", ")
	row("Art", oldMode, "fest")
	row("Adresse", firstNonEmpty(cur.Addr, "–"), chk.Addr)
	row("Gateway", firstNonEmpty(cur.Gateway, "–"), chk.Gateway)
	row("DNS", firstNonEmpty(strings.Join(cur.DNS4(), ", "), "–"), strings.Join(chk.DNS, ", "))
	row("Suchdomäne", oldSearch, firstNonEmpty(strings.Join(chk.Search, ", "), "–"))
	if cur.Mode == hostnet.ModeStatic && !e.changed {
		return netSrvMsgEditNoChange
	}
	if chk.NewSubnet {
		e.Warn = append(e.Warn, fmt.Sprintf("Die neue Adresse liegt in einem anderen Netz. Der Server ist danach unter der alten Adresse nicht mehr erreichbar. "+
			"Öffne die neue Adresse von einem Rechner, der dieses Netz erreicht; dafür hast du %d Minuten.", e.Minutes))
	} else if chk.NewAddr {
		e.Warn = append(e.Warn, "Der Server ist danach unter der neuen Adresse erreichbar; deine offene Seite und SSH-Sitzungen reißen ab. Die Karte bietet den Link auf die neue Adresse an.")
	}
	if chk.NewAddr {
		e.Warn = append(e.Warn,
			"Vor dem Anwenden prüft der Server, ob die neue Adresse im Netz schon belegt ist und das Gateway antwortet – sonst wird nichts geändert.",
			"Die Adresse im Router aus dem DHCP-Bereich nehmen oder reservieren, und den DNS-Namen im Router bzw. UniFi nachziehen.",
			"Geräte, die diesen Server über die feste Adresse suchen (Terminals, Bildschirmschoner-PCs), melden sich danach neu.")
		e.warnCluster(v)
	}
	if v.ActiveInCluster {
		e.Warn = append(e.Warn, "Die gemeinsame Adresse ist dabei einige Sekunden weg. Bis zum Bestätigen bzw. zum Rückfall ist die Wartung des Ausfallschutzes an.")
	}
	return ""
}

// warnCluster: Hinweise, wenn der Server zu einem Verbund gehört.
func (e *NetEditView) warnCluster(v NetServerView) {
	if !v.InCluster {
		return
	}
	e.Warn = append(e.Warn,
		"Dieser Server gehört zu einem Verbund: Partner und Zeuge kennen die alte Adresse. Den Verbund danach anpassen – bis dahin sieht der Partner diesen Server nicht.")
}

// NetworkServerEditWeb: POST /admin/network/server/edit (step, mode, ip, gw, dns1–3, search, ack_subnet,
// reauth_password).
func (h *Handler) NetworkServerEditWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	ctx := r.Context()
	u := getUser(r)
	lg := componentLog("netzwerk")
	e := netEditFrom(r.PostForm)
	step := r.PostForm.Get("step")
	v := h.netServerView(r)
	fail := func(msg string, preview bool) {
		e.Preview = preview
		v.Edit = e
		v.Err = msg
		h.netServerRender(w, v)
	}
	if step == "form" {
		if !v.CanAct {
			h.netServerRender(w, v)
			return
		}
		v.Edit = e
		h.netServerRender(w, v)
		return
	}
	why := netSrvRefusal(v, "edit")
	if why != "" {
		lg.Info().Str("benutzer", u.ID).Str("aktion", "edit").Str("grund", why).Msg("server-adresse: nicht gestartet")
		if why != v.Blocked && why != v.Cards[0].Note && v.Err == "" {
			v.Err = why
		}
		h.netServerRender(w, v)
		return
	}
	if msg := h.netEditValidate(ctx, v, e); msg != "" {
		fail(msg, false)
		return
	}
	switch step {
	case "check":
		e.NeedPass = !h.netFresh(r, u)
		e.Preview = true
		v.Edit = e
		h.netServerRender(w, v)
		return
	case "apply":
	default:
		fail("Unbekannter Schritt.", false)
		return
	}
	// Anwenden: Kennwort bzw. frische Anmeldung, bei anderem Netz ausdrückliche Bestätigung
	e.NeedPass = !h.netFresh(r, u)
	if e.NewSubnet && !e.Ack {
		fail(netSrvMsgEditNeedAck, true)
		return
	}
	if e.NeedPass && r.PostForm.Get("reauth_password") == "" {
		fail(netSrvMsgEditNeedPass, true)
		return
	}
	if !h.netReauth(r, u) {
		lg.Warn().Str("benutzer", u.ID).Str("aktion", "edit").Msg("server-adresse: kennwort-bestätigung abgelehnt")
		fail(netSrvMsgEditBadPass, true)
		return
	}
	body := netApplyBody{By: netUserName(u), HAMaint: v.ActiveInCluster}
	if e.IsDHCP() {
		body.Action = "dhcp"
	} else {
		body.Action = "set"
		body.IP, body.GW, body.DNS, body.Search = e.check.Addr, e.check.Gateway, e.check.DNS, e.check.Search
	}
	cur := v.Cards[0].Net
	err := h.netAgentCall(ctx, netSrvApplyTimeout, http.MethodPost, "/v1/net/apply", body, nil)
	alt, neu := cur.Addr+" via "+cur.Gateway, body.IP+" via "+body.GW
	if err != nil {
		lg.Warn().Str("benutzer", u.ID).Str("name", body.By).Str("aktion", body.Action).Str("alt", alt).Str("neu", neu).
			Str("fehler", err.Error()).Msg("server-adresse: änderung abgelehnt")
	} else {
		lg.Info().Str("benutzer", u.ID).Str("name", body.By).Str("aktion", body.Action).Str("alt", alt).Str("neu", neu).
			Strs("dns", body.DNS).Strs("suche", body.Search).Bool("wartung", body.HAMaint).Msg("server-adresse: änderung gestartet")
	}
	var wait netSrvWait
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		wait = netSrvWait{Run: true, DL: time.Now().Add(netSrvRunWindow), To: netSrvToFrom(e.newAddr)}
	}
	v = h.netServerViewWait(r, wait)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		v.Err = netSrvMsgAgentSlow
	case err != nil:
		v.Err = err.Error()
		v.Edit = e // Eingaben bleiben, damit sie sich korrigieren lassen
		e.Preview = true
	default:
		v.Msg = fmt.Sprintf("Die Änderung wird angewendet. Danach bitte innerhalb von %d Minuten bestätigen – bei einer neuen Adresse über den Link auf die neue Adresse.", e.Minutes)
	}
	h.netServerRender(w, v)
}

// netFresh: frische Anmeldung (höchstens 10 Minuten, mit Kennwort oder SSO) – dann ohne Kennwortabfrage.
func (h *Handler) netFresh(r *http.Request, u *users.User) bool {
	if h.netFreshHook != nil {
		return h.netFreshHook(r, u)
	}
	return h.freshLogin(r, u)
}

// netReauth: frische Anmeldung oder richtiges Kennwort (Feld reauth_password), wie bei den SSO-Änderungen.
func (h *Handler) netReauth(r *http.Request, u *users.User) bool {
	if h.netReauthHook != nil {
		return h.netReauthHook(r, u)
	}
	return h.ssoReauth(r, u)
}

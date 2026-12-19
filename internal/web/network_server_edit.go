package web

import (
	"context"
	"errors"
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
	netSrvMsgEditDHCPCluster = "Im Verbund (Ausfallschutz) ist „Zurück auf DHCP“ gesperrt – der Router könnte dem Server eine Adresse des Verbunds geben. Stelle eine feste Adresse ein. Es wurde nichts geändert."
	netSrvMsgEditNeedPass    = "Bitte gib zur Bestätigung dein Kennwort ein."
	netSrvMsgEditBadPass     = "Das Kennwort stimmt nicht – es wurde nichts geändert."
	netSrvMsgEditNeedAck     = "Bitte bestätige, dass der Server danach unter der alten Adresse nicht mehr erreichbar ist."
	netSrvMsgEditDone        = "Die Änderung wird angewendet. Danach bitte innerhalb von %d Minuten bestätigen – bei einer neuen Adresse über den Link auf die neue Adresse."
	netSrvMsgEditNewAddr     = "Die neue Adresse lautet %s."
	netSrvMsgEditDup         = "Dieser Auftrag wurde schon gestartet – die Karte zeigt den aktuellen Stand."
	netSrvMsgEditStale       ="Die Vorschau gilt nicht mehr (abgelaufen, schon verwendet oder der Zustand hat sich geändert) – bitte die Eingaben erneut prüfen. Es wurde nichts geändert."
	netSrvMsgEditNoChange    ="Es gibt nichts zu ändern – die Eingaben entsprechen der jetzigen Einstellung."
	netSrvMsgSearchUnknown   = "Die jetzigen Suchdomänen ließen sich nicht lesen. Bitte trage sie ein oder setze das Häkchen „Keine Suchdomäne“, wenn keine gelten sollen."
	netSrvMsgNoSession       = "Die Sitzung ist nicht eindeutig – bitte neu anmelden. Es wurde nichts geändert."
	// Text des Agenten bei abweichendem Stand (cmd/update-agent/net.go netMsgStale) – wörtlich gleich
	netSrvMsgAgentStale = "Der Zustand hat sich seit der Vorschau geändert – bitte erneut prüfen. Es wurde nichts geändert."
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
	// SearchUnknown: die jetzigen Suchdomänen ließen sich nicht lesen – das Feld bleibt leer, und ein leeres Feld
	// gilt nur mit ausdrücklichem Häkchen (SearchClear) als „keine Suchdomäne“.
	SearchUnknown, SearchClear bool
	Minutes                                 int // Frist bis zum Rückfall in Minuten
	Token                                   string // Marke der Vorschau (network_server_preview.go), nur in der Vorschau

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
		e.Search = strings.Join(n.Search, ", ")
		e.SearchUnknown = !n.SearchOK // „unbekannt“ ist nicht „leer“: nichts vorbelegen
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
		Search: g("search"), Ack: f.Get("ack_subnet") == "1", SearchClear: f.Get("search_clear") == "1"}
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
	L := v.Lang
	if cur == nil {
		return netTx(L, netSrvMsgNoAddr)
	}
	e.Rows, e.Warn, e.NewSubnet, e.newAddr, e.Minutes = nil, nil, false, "", hostnet.RollbackSameNet/60
	row := func(label, old, nw string) {
		e.Rows = append(e.Rows, NetEditRow{Label: label, Old: old, New: nw, Changed: old != nw})
		if old != nw {
			e.changed = true
		}
	}
	e.changed = false
	oldMode := netTx(L, netModeText(cur))
	e.SearchUnknown = !cur.SearchOK
	oldSearch := firstNonEmpty(strings.Join(cur.Search, ", "), "–")
	if e.SearchUnknown {
		oldSearch = netTx(L, "unbekannt")
	}
	if e.IsDHCP() {
		if cur.Mode != hostnet.ModeStatic {
			return netTx(L, netSrvMsgEditAlreadyDHCP)
		}
		// Im Verbund ist „Zurück auf DHCP“ ganz gesperrt (der Router könnte eine Adresse des Verbunds vergeben).
		if v.InCluster {
			return netTx(L, netSrvMsgEditDHCPCluster)
		}
		fromRouter := netTx(L, "vom Router (DHCP)")
		row(netTx(L, "Art"), oldMode, netTx(L, "automatisch (DHCP)"))
		row(netTx(L, "Adresse"), firstNonEmpty(cur.Addr, "–"), fromRouter)
		row(netTx(L, "Gateway"), firstNonEmpty(cur.Gateway, "–"), fromRouter)
		row(netTx(L, "DNS"), firstNonEmpty(strings.Join(cur.DNS, ", "), "–"), fromRouter)
		e.Warn = append(e.Warn,
			netTx(L, "Die feste Einstellung von PDH wird entfernt; der Router vergibt danach eine Adresse. Sie kann von der bisherigen abweichen."),
			netTx(L, "Danach den Server unter der vom Router vergebenen Adresse öffnen – sie steht im Router bzw. an der Konsole des Servers."),
			netTx(L, "Der Server prüft nach dem Umstellen, ob er vom Router eine Adresse und ein Gateway bekommen hat und ob die Adresse nicht zum Verbund gehört – sonst stellt er die feste Einstellung sofort wieder her."))
		e.Minutes = hostnet.RollbackSameNet / 60
		e.warnCluster(v)
		e.warnWindow(v)
		return ""
	}
	chk, err := hostnet.CheckChange(e.change(), *cur, v.exclude)
	if err != nil {
		return err.Error()
	}
	// Im Verbund zählt auch ein anderer Präfix wie eine neue Adresse – und nur der passive Server darf sie ändern.
	if v.InCluster && !v.PassiveInCluster && chk.AddrChange {
		return netTx(L, netSrvMsgActiveAddr)
	}
	// Suchdomänen unbekannt: ein leeres Feld ist nicht „keine“, sondern muss ausdrücklich so gewollt sein.
	if e.SearchUnknown && e.Search == "" && !e.SearchClear {
		return netTx(L, netSrvMsgSearchUnknown)
	}
	// DNS-Server vorab erreichbar? Nur im selben Netz. In einem anderen Netz sind sie von hier aus womöglich
	// nicht zu erreichen: vorab nur die Schreibweise (CheckChange), die Erreichbarkeit prüft der Agent mit
	// der neuen Einstellung innerhalb der Frist und meldet sie auf der Karte (Hinweis, keine Sperre).
	if !chk.NewSubnet {
		if err := h.netProbeAll(ctx, chk.DNS); err != nil {
			return err.Error()
		}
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
	row(netTx(L, "Art"), oldMode, netTx(L, "fest"))
	row(netTx(L, "Adresse"), firstNonEmpty(cur.Addr, "–"), chk.Addr)
	row(netTx(L, "Gateway"), firstNonEmpty(cur.Gateway, "–"), chk.Gateway)
	row(netTx(L, "DNS"), firstNonEmpty(strings.Join(cur.DNS4(), ", "), "–"), strings.Join(chk.DNS, ", "))
	row(netTx(L, "Suchdomäne"), oldSearch, firstNonEmpty(strings.Join(chk.Search, ", "), "–"))
	if cur.Mode == hostnet.ModeStatic && !e.changed {
		return netTx(L, netSrvMsgEditNoChange)
	}
	if chk.NewSubnet {
		e.Warn = append(e.Warn, netTx(L, "Die neue Adresse liegt in einem anderen Netz. Der Server ist danach unter der alten Adresse nicht mehr erreichbar. Öffne die neue Adresse von einem Rechner, der dieses Netz erreicht; dafür hast du %d Minuten.", e.Minutes),
			netTx(L, "Die DNS-Server lassen sich von hier aus nicht sicher prüfen. Der Server prüft sie nach dem Umstellen; bestätigen geht erst danach, und antworten sie nicht, nur über „Trotzdem bestätigen“."))
	} else if chk.NewAddr {
		e.Warn = append(e.Warn, netTx(L, "Der Server ist danach unter der neuen Adresse erreichbar; deine offene Seite und SSH-Sitzungen reißen ab. Die Karte bietet den Link auf die neue Adresse an."))
	}
	if chk.NewAddr {
		e.Warn = append(e.Warn,
			netTx(L, "Vor dem Anwenden prüft der Server per ARP (arping aus iputils-arping), ob die neue Adresse im Netz schon belegt ist – ohne gelungene Prüfung wird nichts geändert."))
		if chk.NewSubnet {
			e.Warn = append(e.Warn, netTx(L, "Das Gateway im anderen Netz lässt sich von hier aus nicht vorab prüfen. Der Server prüft nach dem Anwenden, ob Adresse, Standardroute und DNS-Server wirklich wirken – sonst stellt er die vorige Einstellung sofort wieder her."))
		} else {
			e.Warn = append(e.Warn, netTx(L, "Das Gateway muss antworten (ARP oder Ping), sonst wird nichts geändert. Nach dem Anwenden prüft der Server, ob Adresse, Standardroute und DNS-Server wirklich wirken – sonst stellt er die vorige Einstellung sofort wieder her."))
		}
		e.Warn = append(e.Warn,
			netTx(L, "Die Adresse im Router aus dem DHCP-Bereich nehmen oder reservieren, und den DNS-Namen im Router bzw. UniFi nachziehen."),
			netTx(L, "Geräte, die diesen Server über die feste Adresse suchen (Terminals, Bildschirmschoner-PCs), melden sich danach neu."))
		e.warnCluster(v)
	}
	if v.ActiveInCluster {
		e.Warn = append(e.Warn, netTx(L, "Die gemeinsame Adresse ist dabei einige Sekunden weg. Bis zum Bestätigen bzw. zum Rückfall ist die Wartung des Ausfallschutzes an."))
	} else if chk.AddrChange {
		e.warnWindow(v)
	}
	return ""
}

// warnWindow: im Verbund läuft die Änderung am Spiegel unter Wartung des Ausfallschutzes. Der Partner sieht den
// Server währenddessen nicht unter der bisherigen Adresse – Hinweis auf das Zeitfenster bis zum Bestätigen.
func (e *NetEditView) warnWindow(v NetServerView) {
	if !v.InCluster {
		return
	}
	e.Warn = append(e.Warn, netTx(v.Lang, "Im Verbund läuft die Änderung am Spiegel unter Wartung des Ausfallschutzes: Bis zum Bestätigen bzw. zum Rückfall übernimmt kein Server selbst. Währenddessen (höchstens %d Minuten) sieht der Partner diesen Server womöglich nicht.", e.Minutes))
}

// netTx: Text in der Sprache der Anfrage (Schlüssel ist der deutsche Text; der i18n-Test sammelt die
// Aufrufe mit wörtlichem Text und die Konstanten aus netEditTexts).
func netTx(lang, s string, args ...any) string { return tr(lang, s, args...) }

// netEditTexts: übersetzte Texte, die als Konstanten oder Werte (nicht als Literal im Aufruf) stehen.
var netEditTexts = []string{
	netSrvMsgNoAddr, netSrvMsgEditAlreadyDHCP, netSrvMsgEditDHCPCluster, netSrvMsgActiveAddr, netSrvMsgEditNoChange, netSrvMsgEditNeedPass,
	netSrvMsgEditBadPass, netSrvMsgEditNeedAck, netSrvMsgEditStale, netSrvMsgAgentDown, netSrvMsgAgentNone,
	netSrvMsgAgentOld, netSrvMsgAgentSlow, netSrvMsgPeerPending, netSrvMsgMaint, netSrvMsgSwap, netSrvMsgUpdate,
	netSrvMsgPeerGone, netSrvMsgHAUnreach, netSrvMsgPending, netSrvMsgNoAgent, netSrvMsgEditDone, netSrvMsgEditDup, netSrvMsgEditNewAddr,
	netSrvMsgSearchUnknown, netSrvMsgNoSession, netSrvMsgAgentStale,
	"fest", "unbekannt", "automatisch (DHCP)",
}

// warnCluster: Hinweise, wenn der Server zu einem Verbund gehört.
func (e *NetEditView) warnCluster(v NetServerView) {
	if !v.InCluster {
		return
	}
	e.Warn = append(e.Warn,
		netTx(v.Lang, "Dieser Server gehört zu einem Verbund: Partner und Zeuge kennen die alte Adresse. Den Verbund danach anpassen – bis dahin sieht der Partner diesen Server nicht."))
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
	sess := netSessionKey(r)
	tok := strings.TrimSpace(r.PostForm.Get("preview"))
	e.Token = tok // bleibt bei Rückfragen (Kennwort, Bestätigung) in der Vorschau erhalten
	v := h.netServerView(r)
	if n := v.Cards[0].Net; n != nil {
		e.SearchUnknown = !n.SearchOK
	}
	// Derselbe Auftrag noch einmal (Doppelklick, Neuladen): nichts erneut starten, den Stand zeigen.
	if step == "apply" && h.netPrev.usedBy(tok, u.ID, sess) {
		v.Msg = netTx(v.Lang, netSrvMsgEditDup)
		h.netServerRender(w, v)
		return
	}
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
	// Ohne eindeutige Sitzung gibt es keine Vorschau-Marke (sie wäre an keine Sitzung gebunden).
	if sess == "" {
		fail(netTx(v.Lang, netSrvMsgNoSession), false)
		return
	}
	why := netSrvRefusal(v, "edit")
	if why != "" {
		lg.Info().Str("benutzer", u.ID).Str("aktion", "edit").Str("grund", why).Msg("server-adresse: nicht gestartet")
		if why != v.Blocked && why != v.Cards[0].Note && v.Err == "" {
			v.Err = netTx(v.Lang, why)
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
		e.Token = h.netPrev.issue(u.ID, sess, netEditFingerprint(v, e))
		v.Edit = e
		h.netServerRender(w, v)
		return
	case "apply":
	default:
		fail(netTx(v.Lang, "Unbekannter Schritt."), false)
		return
	}
	// Anwenden: Kennwort bzw. frische Anmeldung, bei anderem Netz ausdrückliche Bestätigung
	e.NeedPass = !h.netFresh(r, u)
	if e.NewSubnet && !e.Ack {
		fail(netTx(v.Lang, netSrvMsgEditNeedAck), true)
		return
	}
	if e.NeedPass && r.PostForm.Get("reauth_password") == "" {
		fail(netTx(v.Lang, netSrvMsgEditNeedPass), true)
		return
	}
	if !h.netReauth(r, u) {
		lg.Warn().Str("benutzer", u.ID).Str("aktion", "edit").Msg("server-adresse: kennwort-bestätigung abgelehnt")
		fail(netTx(v.Lang, netSrvMsgEditBadPass), true)
		return
	}
	// Die Vorschau bindet den Auftrag: gültige, noch unbenutzte Marke zu genau diesen Werten und diesem
	// Ausgangszustand, sonst nichts senden (kein Anwenden ohne Vorschau, keine geänderten Werte danach).
	switch h.netPrev.consume(tok, u.ID, sess, netEditFingerprint(v, e)) {
	case netPreviewUsed:
		v.Msg = netTx(v.Lang, netSrvMsgEditDup)
		h.netServerRender(w, v)
		return
	case netPreviewBad:
		lg.Info().Str("benutzer", u.ID).Str("aktion", "edit").Msg("server-adresse: vorschau ungültig oder abgelaufen")
		fail(netTx(v.Lang, netSrvMsgEditStale), false)
		return
	}
	// Stand und Vorgang: Der Agent vergleicht den Stand unter seiner Sperre (ändert sich etwas zwischen Vorschau und
	// Start, ändert er nichts) und startet dieselbe Marke nie zweimal.
	body := netApplyBody{By: netUserName(u), HAMaint: v.ActiveInCluster, Expect: netExpect(v), Token: tok}
	if e.IsDHCP() {
		body.Action = "dhcp"
		body.HAMaint = body.HAMaint || v.InCluster
	} else {
		body.Action = "set"
		body.IP, body.GW, body.DNS, body.Search = e.check.Addr, e.check.Gateway, e.check.DNS, e.check.Search
		body.HAMaint = body.HAMaint || v.InCluster && e.check.AddrChange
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
	// Brach die Verbindung ab, nachdem der Agent den Auftrag womöglich angenommen hat, ist der Ausgang unbekannt
	// (nicht „abgelehnt“): die Marke bleibt verbraucht, die Karte fragt den Stand ab.
	unknown := errors.Is(err, context.DeadlineExceeded) || netAgentOutcomeUnknown(err)
	if err == nil || unknown {
		wait = netSrvWait{Run: true, DL: time.Now().Add(netSrvRunWindow)}
	}
	v = h.netServerViewWait(r, wait)
	switch {
	case unknown:
		v.Err = netTx(v.Lang, netSrvMsgAgentSlow)
	case err != nil:
		// Der Agent hat abgelehnt (nichts geändert): die Marke verfällt, die Eingaben bleiben zum Korrigieren.
		// Feste Texte des PDH werden übersetzt; Ablehnungen des Agenten stehen so da, wie er sie schreibt.
		h.netPrev.drop(tok)
		v.Err = netTx(v.Lang, err.Error())
		v.Edit = e
		e.Preview = false
	default:
		v.Msg = netTx(v.Lang, netSrvMsgEditDone, e.Minutes)
		if !e.IsDHCP() && e.check.NewAddr {
			v.Msg += " " + netTx(v.Lang, netSrvMsgEditNewAddr, e.newAddr)
		}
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

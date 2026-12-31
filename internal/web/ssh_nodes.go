package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/sshnode"
	"pdh/internal/core/users"
	"pdh/internal/ha"
)

// SSH im Verbund, Etappen 1 und 2: Stand beider Server (Dienst, Schlüssel, Host-Schlüssel) aus dem Status von pdh-ha
// und Schlüsselaufträge an den anderen Server. Der Auftrag liegt bei pdh-ha, nicht in der Datenbank (cmd/pdh-ha/ssh_orders.go).

const sshOrderWait = 20 * time.Second // pdh-ha versucht es bis zu 12 s sofort

// sshServerRow: ein Server des Verbunds in der Karte.
type sshServerRow struct {
	ID, RoleText string
	Self         bool
	Lines        []sshLine
	Known        string // fertige Zeilen für known_hosts
}

type sshOrderReq struct {
	Want        string `json:"want"`
	Public      string `json:"public,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Label       string `json:"label,omitempty"`
	Direct      bool   `json:"direct,omitempty"`
	By          string `json:"by,omitempty"`
}

// sshOrder legt einen Auftrag bei pdh-ha an und liefert seinen Stand.
func (h *Handler) sshOrder(ctx context.Context, req sshOrderReq) (sshnode.OrderView, error) {
	var out struct {
		Order sshnode.OrderView `json:"order"`
	}
	if h.sshOrderHook != nil {
		return h.sshOrderHook(ctx, req)
	}
	err := h.haDoT(ctx, sshOrderWait, http.MethodPost, "/v1/ssh/keys", req, &out)
	return out.Order, err
}

// sshOrders: offene und erledigte Aufträge (nil = nicht lesbar, z. B. ältere pdh-ha).
func (h *Handler) sshOrders(ctx context.Context) []sshnode.OrderView {
	if h.sshOrdersHook != nil {
		return h.sshOrdersHook(ctx)
	}
	var out struct {
		Orders []sshnode.OrderView `json:"orders"`
	}
	if h.haDoT(ctx, haTimeout, http.MethodGet, "/v1/ssh/keys", nil, &out) != nil {
		return nil
	}
	return out.Orders
}

// sshPeer: der andere Server des Verbunds (nil = keiner).
func sshPeer(st haStatus) *haNode {
	for i := range st.Peers {
		if st.Peers[i].Kind == "node" {
			return &st.Peers[i]
		}
	}
	return nil
}

// sshPubSplit: gemerkte Zeile „<Art> <Schlüssel> pdh-ssh-key [<Beschriftung>]“ in Schlüssel und Beschriftung.
func sshPubSplit(line string) (pub, label string) {
	f := strings.Fields(line)
	if len(f) < 2 {
		return "", ""
	}
	if len(f) > 3 {
		label = f[3]
	}
	return f[0] + " " + f[1], label
}

func sshRoleText(lang, role string) string {
	switch ha.Role(role) {
	case ha.Active:
		return tr(lang, "aktiv")
	case ha.Passive:
		return tr(lang, "passiv")
	}
	return tr(lang, "Rolle unklar")
}

// sshRemoveCmd: Befehl, der genau den Schlüssel mit diesem Fingerabdruck von Hand aus authorized_keys entfernt. Verglichen
// wird nur das Feld mit dem Fingerabdruck (nicht der Kommentar). Geschrieben wird in eine neue Datei mit denselben Rechten
// und demselben Eigentümer, die die alte in einem Schritt ersetzt; ist authorized_keys ein Verweis oder hat sich die Datei seit der Kopie geändert,
// geschieht nichts. Die Kopie bekommt jedes Mal einen neuen Namen.
func sshRemoveCmd(fp string) string {
	if !sshnode.FPRe.MatchString(fp) {
		return ""
	}
	return "( cd ~/.ssh && if [ -L authorized_keys ]; then echo 'authorized_keys ist ein Verweis - bitte die Zieldatei von Hand bearbeiten'; exit 1; fi" +
		" && v=$(mktemp ./authorized_keys.vorher.XXXXXX) && cp -p authorized_keys \"$v\" && n=$(mktemp ./authorized_keys.neu.XXXXXX) && cp -p authorized_keys \"$n\"" +
		" && while IFS= read -r z || [ -n \"$z\" ]; do if [ \"$(printf '%s\\n' \"$z\" | ssh-keygen -lf - 2>/dev/null | cut -d' ' -f2)\" != '" + fp +
		"' ]; then printf '%s\\n' \"$z\" || exit 1; fi; done < \"$v\" > \"$n\"" +
		" && if cmp -s authorized_keys \"$v\"; then mv -f \"$n\" authorized_keys && echo \"Sicherung: ~/.ssh/${v#./}\"" +
		"; else rm -f \"$n\"; echo 'authorized_keys wurde inzwischen geändert - nichts entfernt, bitte noch einmal ausführen'; exit 1; fi )"
}

// sshServerRows: je Server eine Zeile mit Rolle, SSH-Dienst, Schlüssel und Host-Fingerabdruck. rec: gemerkter Schlüssel.
func (h *Handler) sshServerRows(ctx context.Context, lang string, st haStatus, rec, cfHost string, admin bool) []sshServerRow {
	nodes := []haNode{st.Self}
	if p := sshPeer(st); p != nil {
		nodes = append(nodes, *p)
	}
	vip := ""
	if st.Access.VIPOn {
		vip, _, _ = strings.Cut(st.Access.VIP, "/")
	}
	var out []sshServerRow
	for i, n := range nodes {
		if n.ID == "" {
			continue
		}
		row := sshServerRow{ID: n.ID, Self: i == 0, RoleText: sshRoleText(lang, n.Role)}
		add := func(kind, icon, text string) { row.Lines = append(row.Lines, sshLine{kind, icon, text}) }
		s := n.SSH
		if s == nil || (i > 0 && !n.Seen) {
			why := tr(lang, "SSH-Stand unbekannt – der Server ist nicht erreichbar oder läuft noch mit einer älteren Version.")
			if i == 0 {
				why = tr(lang, "SSH-Stand noch unbekannt – er wird jede Minute gelesen.")
			}
			add("info", "ti-help-circle", why)
			out = append(out, row)
			continue
		}
		port := 22
		if len(s.Ports) > 0 {
			port = s.Ports[0]
		}
		switch {
		case !s.Known:
			add("info", "ti-help-circle", tr(lang, "SSH-Dienst nicht lesbar."))
		case s.Installed && s.Active:
			add("ok", "ti-circle-check", tr(lang, "SSH-Dienst läuft (Port %d).", port))
		default:
			add("warn", "ti-server-off", tr(lang, "SSH-Dienst läuft nicht."))
		}
		if admin {
			switch k, here := s.Find(rec); {
			case !s.KeysOK:
				add("info", "ti-help-circle", tr(lang, "Schlüssel nicht lesbar."))
			case rec == "":
				add("info", "ti-key", tr(lang, "Kein Schlüssel gemerkt."))
			case here && k.Managed && k.Restricted:
				add("ok", "ti-key", tr(lang, "Schlüssel eingetragen (nur über den Tunnel)."))
			case here && k.Managed:
				add("ok", "ti-key", tr(lang, "Schlüssel eingetragen (auch direkt im Firmennetz)."))
			case here:
				add("warn", "ti-key", tr(lang, "Der Schlüssel steht dort, aber nicht vom PDH eingetragen."))
			default:
				add("warn", "ti-key-off", tr(lang, "Schlüssel hier noch nicht eingetragen."))
			}
		}
		for _, k := range s.HostKeys {
			if hk, ok := sshnode.ParseHostKey([]byte(k.Line)); ok {
				add("info", "ti-fingerprint", tr(lang, "Host-Schlüssel %s: %s", hk.Type, hk.FP))
			}
		}
		// Die gemeinsame Adresse und der Cloudflare-Name führen immer zum aktiven Server: beide Zeilen gelten nebeneinander.
		names := append([]string(nil), s.Hosts...)
		if vip != "" {
			names = append(names, vip)
		}
		var plain []string
		if cfHost != "" {
			plain = []string{cfHost}
		}
		row.Known = strings.Join(sshnode.KnownHosts(names, plain, port, s.HostKeys), "\n")
		out = append(out, row)
	}
	return out
}

// sshCmd: Befehl von Hand samt Server und Konto, für die er gilt.
type sshCmd struct{ Where, Text string }

// sshRemoveCmdAt: der Befehl für den Schlüssel fp auf dem Server n (nil = der andere, unbekannt).
func sshRemoveCmdAt(lang, fp string, n *haNode) sshCmd {
	c := sshCmd{Where: tr(lang, "Mit dem Konto ausführen, unter dem das PDH dort läuft:"), Text: sshRemoveCmd(fp)}
	if n != nil && n.SSH != nil && n.SSH.Account != "" {
		c.Where = tr(lang, "Auf dem Server %s als Konto „%s“ ausführen:", n.ID, n.SSH.Account)
	}
	return c
}

// sshOrderLines: was am anderen Server noch aussteht. Ein entfernter Schlüssel, der dort noch steht, ist eine Warnung.
func sshOrderLines(lang string, orders []sshnode.OrderView, self haNode, peer *haNode) (lines []sshLine, cmds []sshCmd) {
	name := tr(lang, "am anderen Server")
	if peer != nil {
		name = tr(lang, "am Server %s", peer.ID)
	}
	for _, o := range orders {
		if o.PeerDone && (o.SelfDone || o.Want != sshnode.Absent) {
			continue
		}
		why := firstNonEmpty(o.PeerErr, tr(lang, "noch nicht bestätigt"))
		switch {
		case o.Want == sshnode.Absent && !o.SelfDone:
			lines = append(lines, sshLine{"err", "ti-alert-octagon", tr(lang, "Der entfernte Schlüssel %s steht an diesem Server vielleicht noch (%s).", o.FP, firstNonEmpty(o.SelfErr, tr(lang, "noch nicht bestätigt")))})
			cmds = append(cmds, sshRemoveCmdAt(lang, o.FP, &self))
		case o.Want == sshnode.Absent:
			lines = append(lines, sshLine{"err", "ti-alert-octagon", tr(lang, "Achtung: Der entfernte Schlüssel %s gilt %s vielleicht noch (%s). Das PDH holt das Entfernen nach, sobald der Server erreichbar ist. Eilt es, entferne ihn dort von Hand:", o.FP, name, why)})
			cmds = append(cmds, sshRemoveCmdAt(lang, o.FP, peer))
		case o.Expired:
			lines = append(lines, sshLine{"warn", "ti-key-off", tr(lang, "Der Schlüssel %s wurde %s vor dem Rollentausch nicht mehr eingetragen. Bitte noch einmal eintragen.", o.FP, name)})
		default:
			lines = append(lines, sshLine{"warn", "ti-clock", tr(lang, "Der Schlüssel %s ist %s noch nicht eingetragen (%s). Das PDH holt es nach.", o.FP, name, why)})
		}
	}
	return lines, cmds
}

// sshOrderNotice: Satz zum Ergebnis am anderen Server.
func sshOrderNotice(lang string, o sshnode.OrderView, err error) (text string, ok bool) {
	switch {
	case err != nil:
		return tr(lang, "Am anderen Server wurde nichts geändert: %s", err.Error()), false
	case o.PeerDone && o.Want == sshnode.Absent:
		return tr(lang, "Auch am anderen Server entfernt."), true
	case o.PeerDone:
		return tr(lang, "Auch am anderen Server eingetragen."), true
	case o.Want == sshnode.Absent:
		return tr(lang, "Am anderen Server noch nicht entfernt (%s) – dort gilt er vielleicht noch. Das PDH holt es nach.", firstNonEmpty(o.PeerErr, tr(lang, "noch nicht bestätigt"))), false
	}
	return tr(lang, "Am anderen Server noch nicht eingetragen (%s) – das PDH holt es nach.", firstNonEmpty(o.PeerErr, tr(lang, "noch nicht bestätigt"))), false
}

// sshKeyToPeer gibt einen gerade hier eingetragenen Schlüssel an den anderen Server weiter; "" außerhalb des Verbunds.
func (h *Handler) sshKeyToPeer(ctx context.Context, lang, by string, res *sshAgentKeyRes) (note string, ok bool) {
	st := h.sshHAState(ctx)
	switch {
	case !st.Cluster:
		return "", true
	case !st.Sure() || sshPeer(st.St) == nil:
		return tr(lang, "Er gilt vorerst nur für diesen Server: Der Stand des Verbunds ist nicht sicher bekannt."), false
	}
	pub, label := sshPubSplit(res.Public)
	o, err := h.sshOrder(ctx, sshOrderReq{Want: sshnode.Present, Public: pub, Label: label, Direct: !res.Restricted, By: by})
	return sshOrderNotice(lang, o, err)
}

// sshKeyWhat: Eintrag für Verlauf und Nachricht samt Ergebnis am anderen Server.
func sshKeyWhat(what, note string) string {
	if note == "" {
		return what
	}
	return what + ". " + strings.TrimSuffix(note, ".")
}

// sshKeyDirect: gilt der Schlüssel dort, wo er schon steht, auch direkt im Firmennetz? Sonst die engere Fassung.
func (h *Handler) sshKeyDirect(ctx context.Context, fp string) bool {
	if st, err := h.sshKeyState(ctx); err == nil && fp != "" {
		for _, k := range st.Keys {
			if k.Fingerprint == fp {
				return k.Managed && !k.Restricted
			}
		}
	}
	if p := sshPeer(h.sshHAState(ctx).St); p != nil {
		k, ok := p.SSH.Find(fp)
		return ok && k.Managed && !k.Restricted
	}
	return false
}

// sshKeyRemoveBoth entfernt einen Schlüssel an beiden Servern (unter sshKeyWebMu). Der Auftrag kommt zuerst: Er steht dann
// auch fest, wenn dieser Server gleich danach ausfällt. Steht der Schlüssel am anderen Server vielleicht noch, sagt es die
// Karte samt Befehl von Hand.
func (h *Handler) sshKeyRemoveBoth(ctx context.Context, w http.ResponseWriter, r *http.Request, st sshHA, fp string) {
	lang := h.requestLang(r)
	o := sshnode.OrderView{Want: sshnode.Absent}
	oerr := errors.New(tr(lang, "Der Stand des Verbunds ist nicht sicher bekannt."))
	if st.Sure() && sshPeer(st.St) != nil {
		o, oerr = h.sshOrder(ctx, sshOrderReq{Want: sshnode.Absent, Fingerprint: fp, By: cfdByName(r)})
	}
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/remove", map[string]string{"fingerprint": fp})
	if res == nil {
		res = &sshAgentKeyRes{}
	}
	hereGone := err == nil || (oerr == nil && o.SelfDone)
	notice, kind := tr(lang, "Schlüssel hier entfernt."), "ok"
	switch {
	case !hereGone:
		notice, kind = tr(lang, "Hier nicht entfernt: %s", err.Error()), "error"
	case !res.Removed && !o.SelfDone:
		notice = tr(lang, "Hier steht der Schlüssel nicht (mehr) als vom PDH gekennzeichnet.")
	}
	note, ok := sshOrderNotice(lang, o, oerr)
	if !ok && kind == "ok" {
		kind = "warn"
	}
	if hereGone {
		h.sshKeyForget(ctx, fp)
	}
	res.Fingerprint, res.Account = fp, firstNonEmpty(res.Account, "–")
	h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), sshKeyWhat("Schlüssel entfernen: "+strings.TrimSuffix(notice, "."), note), res)
	h.sshKeyRender(w, r, notice+" "+note, kind, "", false, func(kv *sshKeyView) {
		if oerr != nil { // kein Auftrag gemerkt: nur diese Antwort nennt den Weg von Hand
			kv.Orders = append(kv.Orders, sshLine{"err", "ti-alert-octagon", tr(lang, "Der Schlüssel %s gilt am anderen Server vielleicht noch, und das PDH holt das Entfernen nicht nach. Entferne ihn dort von Hand:", fp)})
			kv.Cmds = append(kv.Cmds, sshRemoveCmdAt(lang, fp, sshPeer(st.St)))
		}
	})
}

// ── Hinweis vor Rollentausch und Verbund-Update ─────────────────────────────

func hostTermCount() int {
	hostTermActive.mu.Lock()
	defer hostTermActive.mu.Unlock()
	return len(hostTermActive.ids)
}

// sshSwapNote: was ein Rollentausch mit offenen Zugängen macht (nur im Verbund, sonst "").
func (h *Handler) sshSwapNote(r *http.Request) string {
	lang := h.requestLang(r)
	ctx := r.Context()
	out := tr(lang, "Beim Rollentausch schließt das PDH den SSH-Zugang über Cloudflare; danach muss er neu freigeschaltet werden.")
	if h.sshLoad(ctx).Open() {
		out = tr(lang, "Der SSH-Zugang über Cloudflare ist gerade offen: Beim Rollentausch schließt ihn das PDH, danach muss er neu freigeschaltet werden.")
	}
	if n := hostTermCount(); n == 1 {
		out += " " + tr(lang, "Gerade ist ein Terminal im Browser offen; es bricht dabei ab.")
	} else if n > 1 {
		out += " " + tr(lang, "Gerade sind %d Terminals im Browser offen; sie brechen dabei ab.", n)
	}
	// Wer dort sitzt, sieht nur, wer die Sitzungen auch auf der Terminalseite sieht.
	if hostTermCount() > 0 && h.db != nil && h.hasPermEverywhere(r, permHostTerminal) {
		var who []string
		for _, t := range h.hostTermRecent(ctx) {
			if t.Ended == nil && t.Server == hostTermServer() {
				who = append(who, t.Who)
			}
		}
		if who = uniqueStrings(who); len(who) > 0 {
			out += " " + tr(lang, "Offen von: %s", strings.Join(who, ", "))
		}
	}
	return out
}

// ── Widget „Server-Zugänge“ ─────────────────────────────────────────────────

type serverAccessData struct {
	Lines []sshLine
	URL   string
}

// KnownHosts: die Zeilen beider Server zusammen.
func (v *sshView) KnownHosts() string {
	var out []string
	for _, s := range v.Servers {
		if s.Known != "" {
			out = append(out, s.Known)
		}
	}
	return strings.Join(out, "\n")
}

const sshCardURL = "/admin/server-config?tab=cloudflare"

// loadServerAccessWidget: SSH-Zugang, Schlüssel je Server und offene Browser-Terminals – nur für Personen, die die Karte sehen.
func loadServerAccessWidget(h *Handler, ctx context.Context, uid string, _ WidgetInstance, can func(string) bool) (any, error) {
	u, ok := ctx.Value("user").(*users.User)
	r := (&http.Request{}).WithContext(ctx)
	if !ok || u == nil || u.ID != uid || (can != nil && !can(permCloudflare)) || !h.sshMayView(r) {
		return serverAccessData{}, nil
	}
	lang := ctxLang(ctx)
	d := serverAccessData{URL: sshCardURL}
	add := func(kind, icon, text string) { d.Lines = append(d.Lines, sshLine{kind, icon, text}) }
	if w := sshWarnText(lang, h.sshLoad(ctx), h.sshForeignGet(), h.sshNow()); w != "" {
		add("warn", "ti-lock-open", strings.ReplaceAll(w, " – "+tr(lang, "Server-Einstellungen › Cloudflare-Tunnel"), ""))
	} else {
		add("ok", "ti-lock", tr(lang, "SSH über Cloudflare ist zu."))
	}
	admin := h.sshMayAct(r)
	st := h.sshHAState(ctx)
	if at := sshShowTime(h.sshGet(ctx, sshKeyClosedAt), "02.01.2006 15:04"); at != "" && st.Cluster && !h.sshLoad(ctx).Active() {
		add("info", "ti-lock", tr(lang, "SSH-Zugang geschlossen wegen Rollentausch am %s.", at))
	}
	if st.Cluster && st.Unread == "" {
		rec := h.sshGet(ctx, sshKPFP)
		for _, row := range h.sshServerRows(ctx, lang, st.St, rec, "", admin) {
			for i, l := range row.Lines {
				if i < 2 && l.Icon != "ti-fingerprint" {
					add(l.Kind, l.Icon, row.ID+" ("+row.RoleText+"): "+l.Text)
				}
			}
		}
		if admin {
			lines, _ := sshOrderLines(lang, h.sshOrders(ctx), st.St.Self, sshPeer(st.St))
			d.Lines = append(d.Lines, lines...)
		}
	}
	if n := hostTermCount(); n > 0 {
		add("warn", "ti-terminal-2", tr(lang, "Offene Terminals im Browser: %d", n))
	} else {
		add("ok", "ti-terminal-2", tr(lang, "Kein Terminal im Browser offen."))
	}
	return d, nil
}

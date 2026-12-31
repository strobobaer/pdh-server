package web

// Internetzugang im Verbund: Karte „Server im Verbund“, Prüfergebnisse des anderen Servers und „Angleichen“. Aufträge führt
// pdh-ha (cmd/pdh-ha/inet_job.go): erst der andere Server, dann dieser. Die Seite zeigt nur, was die Server selbst melden.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"pdh/internal/inet"
)

// inetNodeRow: Stand eines Servers.
type inetNodeRow struct {
	Name, Role, Text string
	Kind             string // leer | warn
}

type inetHACard struct {
	Nodes            []inetNodeRow
	Kind, Icon, Text string // Vergleich
	Step             string // laufender Schritt
	NoRestart        bool   // dabei startet hier nichts neu
	JobID            string // abbrechbarer Auftrag
	PeerNote         string // letzte Meldung des anderen Servers
	CanSync          bool
	Witness          string

	Peer        string
	Rows, Trial []inetRow // „Verbindung prüfen“ und Vorschau am anderen Server
	RowsErr     string
	TrialErr    string
	TrialNoneOK bool
	RowsBad     int
}

func inetPeerKey(st inetAgentStatus) string {
	if st.HA == nil || st.HA.Peer == nil {
		return ""
	}
	return st.HA.Peer.Key
}

// inetClusterWhyNot: warum sich im Verbund gerade nichts eintragen lässt; leer = beide Server sind bereit.
func inetClusterWhyNot(lang string, st inetAgentStatus) string {
	msg := ""
	switch v := st.HA; {
	case st.HAErr != "" || v == nil:
		return inetAgentText(lang, st.HAErr)
	case !v.Active:
		msg = tr(lang, "Dieser Server ist gerade nicht der aktive im Verbund.")
	case !v.PeerSeen:
		msg = tr(lang, "Der andere Server im Verbund ist nicht erreichbar. Eintragen geht erst, wenn beide Server da sind, sonst hätten sie verschiedene Einstellungen.")
	case v.Peer == nil:
		msg = tr(lang, "Der andere Server hat noch eine ältere Version des PDH. Bitte zuerst dort das Update einspielen.")
	default:
		return ""
	}
	return msg + " " + tr(lang, "„Verbindung prüfen“ und die Freigabeliste gehen.")
}

func inetNodeText(lang string, n *inet.NodeInfo) string {
	switch {
	case n == nil:
		return tr(lang, "nicht bekannt")
	case n.Key == "":
		return tr(lang, "nicht lesbar")
	}
	certs := tr(lang, "%d Stammzertifikate", n.Certs)
	if n.Certs == 0 {
		certs = tr(lang, "kein Stammzertifikat")
	} else if n.Certs == 1 {
		certs = tr(lang, "1 Stammzertifikat")
	}
	proxy := tr(lang, "kein Proxy")
	if n.Proxy != "" {
		proxy = tr(lang, "Proxy: %s", n.Proxy)
	}
	if n.Loose {
		proxy += " – " + tr(lang, "im System nicht vollständig eingetragen")
	}
	return certs + ", " + proxy
}

// inetCompare: Vergleich in Worten, für Seite und Widget.
func inetCompare(lang string, v *inet.ClusterView) (kind, icon, text string) {
	switch {
	case v.Busy():
		return "info", "ti-loader-2", tr(lang, "Eine Änderung läuft, der Vergleich folgt danach")
	case !v.PeerSeen:
		return "warn", "ti-plug-off", tr(lang, "Der andere Server ist nicht erreichbar")
	}
	switch v.Compare() {
	case inet.Same:
		return "ok", "ti-equal", tr(lang, "Beide Server haben denselben Stand")
	case inet.Differs:
		return "warn", "ti-file-diff", tr(lang, "Partner abweichend: Die Server haben verschiedene Einstellungen")
	}
	return "warn", "ti-help", tr(lang, "Der Stand des anderen Servers ist nicht bekannt")
}

// cluster ergänzt die Karte um den anderen Server und den laufenden Auftrag.
func (p *inetPanel) cluster() {
	v, lang := p.St.HA, p.Lang
	if v == nil {
		return
	}
	c := &inetHACard{Peer: v.PeerID, Witness: v.Witness}
	p.HA = c
	role := map[bool]string{true: tr(lang, "aktiv"), false: tr(lang, "passiv")}
	c.Nodes = []inetNodeRow{{Name: v.SelfID, Role: role[v.Active], Text: inetNodeText(lang, v.Self)}, {Name: v.PeerID, Role: role[!v.Active], Text: inetNodeText(lang, v.Peer)}}
	if !v.PeerSeen {
		c.Nodes[1].Text, c.Nodes[1].Kind = tr(lang, "nicht erreichbar"), "warn"
	}
	c.Kind, c.Icon, c.Text = inetCompare(lang, v)
	busy := v.Busy()
	c.CanSync = p.WhyNot == "" && !busy && !p.Polling && v.Compare() == inet.Differs && !v.Self.Loose
	if n := v.Peer; v.PeerSeen && n != nil && n.Now != nil && !busy {
		switch s := n.Now; {
		case s.Phase == "restored":
			c.PeerNote = s.Changed.Local().Format("02.01.2006 15:04") + ": " + inetAgentText(lang, s.Msg)
		case s.Warn != "":
			c.PeerNote = inetAgentText(lang, s.Warn)
		}
	}
	j := v.Job
	if j != nil && !j.Open() && j.Msg != "" {
		own := p.St.State
		if own == nil || !own.Changed.After(j.Changed) { // die neuere Meldung zählt
			p.LastKind, p.LastMsg = "warn", j.Changed.Local().Format("02.01.2006 15:04")+": "+inetAgentText(lang, j.Msg)
			if j.Phase == inet.JobDone && j.Sync && !j.Lost {
				p.LastKind = "ok"
			}
			if own == nil || !own.NoteAt.After(j.Changed) {
				p.Note = ""
			}
			c.PeerNote = ""
		}
	}
	if !busy || p.Wait || p.Failed {
		return
	}
	// Hier wartet nichts auf eine Entscheidung: Die Karte zeigt den Schritt und fragt nach.
	p.Applying, p.Polling, p.LastMsg, p.Note = true, true, "", ""
	c.NoRestart = !j.Open() && (v.Self == nil || !v.Self.Now.Open()) || j.Open() && (j.Sync || j.Phase == inet.JobConfirm)
	switch {
	case !j.Open() && (v.Self == nil || !v.Self.Now.Open()):
		c.Step = tr(lang, "Am anderen Server ist noch eine Änderung offen. Ohne Bestätigung nimmt er sie von selbst zurück.")
	case !j.Open():
	case j.Phase == inet.JobPeer:
		c.Step, c.JobID = tr(lang, "Schritt 1 von 2: Der andere Server prüft und übernimmt die Änderung."), j.ID
		if j.Sync {
			c.Step = tr(lang, "Der andere Server wird angeglichen.")
		}
	case j.Phase == inet.JobSelf:
		c.Step = tr(lang, "Schritt 2 von 2: Dieser Server übernimmt die Änderung.")
	case j.Phase == inet.JobConfirm:
		c.Step = tr(lang, "Hier ist die Änderung bestätigt, der andere Server zieht nach.")
		if j.Sync {
			c.Step = tr(lang, "Der andere Server wird angeglichen.")
		}
	case j.Phase == inet.JobBack:
		c.Step = strings.TrimSpace(tr(lang, "Die Änderung wird an beiden Servern zurückgenommen.") + " " + inetAgentText(lang, j.Msg))
	}
}

// started: Der Auftrag ist angenommen; bis zur nächsten Nachfrage gilt er als laufend.
func (p *inetPanel) started() {
	p.Applying, p.Polling, p.Wait, p.Failed, p.LastMsg, p.Note = true, true, false, false, "", ""
}

// inetPeerRows: Ergebnisse des anderen Servers. Seine Paketserver können anders heißen als hier.
func inetPeerRows(lang string, targets []inet.Target, res []inet.Result) []inetRow {
	list := slices.Clone(targets)
	for _, r := range res {
		if f := strings.Split(r.Key, ":"); len(f) >= 4 && f[0] == "apt" && !slices.ContainsFunc(list, func(t inet.Target) bool { return t.Key == r.Key }) {
			list = append(list, inet.Target{Key: r.Key, Host: strings.Join(f[2:len(f)-1], ":"), Purpose: "Betriebssystem-Updates"})
		}
	}
	return inetRows(lang, list, res)
}

func (c *inetHACard) probe(lang string, targets []inet.Target, p *inet.PeerProbe) {
	if c == nil || p == nil {
		return
	}
	c.Rows, c.RowsErr = inetPeerRows(lang, targets, p.Results), inetAgentText(lang, p.Err)
	c.RowsBad = 0
	for _, r := range c.Rows {
		if r.Kind == "err" {
			c.RowsBad++
		}
	}
}

func (c *inetHACard) trial(lang string, targets []inet.Target, p *inet.PeerProbe) {
	if c == nil || p == nil {
		return
	}
	c.Trial, c.TrialErr = inetPeerRows(lang, targets, p.Results), inetAgentText(lang, p.Err)
	c.TrialNoneOK = len(c.Trial) > 0 && !slices.ContainsFunc(c.Trial, func(r inetRow) bool { return r.Kind != "err" })
}

// inetClusterLines: Zeilen des Widgets.
func inetClusterLines(lang string, st inetAgentStatus) (out []sshLine) {
	switch {
	case st.HAErr != "":
		return []sshLine{{"warn", "ti-plug-off", inetAgentText(lang, st.HAErr)}}
	case st.HA == nil:
		return nil
	}
	kind, icon, text := inetCompare(lang, st.HA)
	return []sshLine{{kind, icon, text}}
}

// inetPeerProbeLine: letzte Prüfung am anderen Server, wenn dort etwas fehlt.
func inetPeerProbeLine(lang string, st inetAgentStatus, targets []inet.Target, last inetLastProbe) (out []sshLine) {
	if st.HA == nil || last.PeerAt != inetPeerKey(st) {
		return nil
	}
	c := &inetHACard{}
	if c.probe(lang, targets, last.Peer); c.RowsBad > 0 {
		out = append(out, sshLine{"err", "ti-world-x", tr(lang, "Anderer Server: %d von %d Zielen nicht erreichbar", c.RowsBad, len(c.Rows))})
	}
	return out
}

// InternetSyncWeb: POST /sync – „Angleichen“ (docker, reauth_password).
func (h *Handler) InternetSyncWeb(w http.ResponseWriter, r *http.Request) {
	if !h.inetAllowed(w, r) {
		return
	}
	p := h.inetPanelFor(r.Context(), r)
	switch {
	case p.WhyNot != "":
		h.inetRender(w, p, errors.New(p.WhyNot))
		return
	case p.HA == nil || !p.HA.CanSync:
		h.inetRender(w, p, trErrorf("Der andere Server lässt sich gerade nicht angleichen. Bitte den Stand auf der Karte ansehen."))
		return
	case !h.netReauth(r, getUser(r)):
		h.inetRender(w, p, inField("reauth_password", trErrorf("Bitte gib zur Bestätigung dein richtiges Kennwort ein.")))
		return
	}
	u := getUser(r)
	by := ssoActorName(u)
	h.inetTell(r.Context(), "Internetzugang: "+by+" gleicht den anderen Server im Verbund ("+p.HA.Peer+") an. Er bekommt die Stammzertifikate und den Proxy dieses Servers. Weißt du davon nichts, bitte gleich nachfragen.")
	body := map[string]any{"by": by, "docker": r.FormValue("docker") == "1", "nextcloud": h.ncDir(r.Context())}
	if err := h.netAgentCall(context.WithoutCancel(r.Context()), 40*time.Second, http.MethodPost, "/v1/internet/sync", body, nil); err != nil {
		if netAgentOutcomeUnknown(err) || errors.Is(err, context.DeadlineExceeded) {
			err = trErrorf("Der Server hat nicht geantwortet. Bitte gleich die Seite neu laden und den Stand ansehen, bevor du es noch einmal versuchst.")
		} else {
			h.inetTell(r.Context(), "Internetzugang: Der Auftrag von "+by+" wurde nicht ausgeführt. Es wurde nichts geändert.")
		}
		h.inetRender(w, p, err)
		return
	}
	componentLog("internetzugang").Info().Str("von", u.ID).Str("server", p.HA.Peer).Msg("angleichen gestartet")
	q := h.inetPanelFor(r.Context(), r)
	q.started()
	h.inetRender(w, q, nil)
}

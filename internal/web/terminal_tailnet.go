package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Tailnet-Name je Server (Term 3): Kiosk-Terminals verbinden sich bevorzugt über den
// Tailnet-Namen des aktiven Servers (https), das Firmennetz ist der Rückfall.
// Der Wert liegt je Server in app_settings (Schlüssel keyTerminalTailnetPrefix + Servername);
// im Verbund hat jeder Server sein eigenes Feld, das Terminal bekommt den Namen des
// antwortenden (aktiven) Servers.
const keyTerminalTailnetPrefix = "terminal.tailnet_url."

var (
	errTailnetURL = errors.New("Der Tailnet-Name muss die Form https://name.tailnet.ts.net haben (nur https, Name auf .ts.net, ohne Pfad, Port und IP-Adresse)")
	// errTailnetSave: Text für die Anzeige, die Ursache steht im Protokoll.
	errTailnetSave = errors.New("Tailnet-Name konnte nicht gespeichert werden")
	// errTailnetUnknown: Feld ohne bekannten Server (Name nur im Fehlertext, nie als Schlüssel).
	errTailnetUnknown = "Unbekannter Server: "

	tailnetServerNameRe = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
)

// validTailnetURL prüft einen Tailnet-Namen und liefert die kanonische Form
// ("https://host", klein). Leer ist erlaubt und heißt „löschen“.
func validTailnetURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.ForceQuery ||
		(u.Path != "" && u.Path != "/") {
		return "", errTailnetURL
	}
	if strings.HasSuffix(u.Host, ":") { // Doppelpunkt ohne Port
		return "", errTailnetURL
	}
	if p := u.Port(); p != "" && p != "443" {
		return "", errTailnetURL
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || net.ParseIP(host) != nil || !strings.HasSuffix(host, ".ts.net") ||
		len(host) <= len(".ts.net") || len(host) > 253 {
		return "", errTailnetURL
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, ".ts.net"), ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errTailnetURL
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", errTailnetURL
			}
		}
	}
	return "https://" + host, nil
}

// tailnetServerKey: Einstellungsschlüssel für einen Servernamen ("" = ungültiger Name).
func tailnetServerKey(name string) string {
	if !tailnetServerNameRe.MatchString(name) {
		return ""
	}
	return keyTerminalTailnetPrefix + name
}

// terminalTailnetURLOf liefert den gespeicherten (und erneut geprüften) Namen eines Servers.
func (h *Handler) terminalTailnetURLOf(ctx context.Context, server string) string {
	key := tailnetServerKey(server)
	if key == "" {
		return ""
	}
	u, err := validTailnetURL(h.getUpdateSetting(ctx, key, ""))
	if err != nil {
		return ""
	}
	return u
}

// tailnetTopology: die Server des Verbunds unter einer Kennung. Eigener Server und Partner heißen
// so, wie pdh-ha sie meldet (Self.ID/Peers[].ID, klein, nur [a-z0-9-]); ohne pdh-ha der Rechnername.
// Active ist der Server, der gerade bedient (und nicht nur spiegelt): dieser Server, wenn er nicht
// Spiegel ist, sonst der aktive Partner; "" = unbekannt. Unknown: pdh-ha ist eingerichtet, aber der
// Zustand nicht lesbar – dann gibt es weder einen Namen für die Terminals noch darf gespeichert werden.
type tailnetTopology struct {
	Self    string
	Servers []string // eigener zuerst, ohne Zeugen
	Active  string
	Unknown bool
	// Contradiction: Spiegelschalter an, aber pdh-ha meldet keinen Verbund (Unknown ist dann auch wahr).
	Contradiction bool
}

// tailnetTopoTimeout: Frist für die lokale pdh-ha-Abfrage je Aufruf (kein Zwischenspeicher, kein Wettlauf).
const tailnetTopoTimeout = 2 * time.Second

// errTailnetUnknownState: Text für das Formular, wenn der Verbundzustand nicht lesbar ist.
var errTailnetUnknownState = errors.New("Verbundstatus nicht lesbar – bitte später erneut")

// errTailnetContradiction: derselbe Hinweis wie auf der Karte (Spiegel, aber kein Verbund eingerichtet).
var errTailnetContradiction = errors.New("Der Server meldet sich als Spiegel, ist aber nicht im Verbund eingerichtet – bitte pdh-ha prüfen.")

// tailnetNorm bringt eine pdh-ha-Kennung in die Form der Servernamen ("" = unbrauchbar).
func tailnetNorm(id string) string {
	n := strings.Trim(dataNetNameRe.ReplaceAllString(strings.ToLower(id), "-"), "-")
	if !tailnetServerNameRe.MatchString(n) {
		return ""
	}
	return n
}

// tailnetTopologyOf: Lage des Verbunds, bei jedem Aufruf frisch aus pdh-ha (lokale Abfrage über den Socket,
// mit dem Kontext der eigenen Anfrage und kurzer Frist). Fehler oder Frist ergeben Unknown.
func (h *Handler) tailnetTopologyOf(ctx context.Context) tailnetTopology {
	c, cancel := context.WithTimeout(ctx, tailnetTopoTimeout)
	defer cancel()
	return h.tailnetTopologyFetch(c)
}
func (h *Handler) tailnetTopologyFetch(ctx context.Context) tailnetTopology {
	self := h.dataNetServerName()
	t := tailnetTopology{Self: self, Servers: []string{self}}
	mirror := h.Mirror().On
	fetch := h.mirrorPeerFetch
	if fetch == nil && haInstalled() {
		fetch = h.haStatusFetch
	}
	if fetch == nil { // pdh-ha nicht eingerichtet: Einzelserver (mit Spiegelschalter ist das widersprüchlich)
		if mirror {
			t.Unknown, t.Contradiction = true, true
		} else {
			t.Active = self
		}
		return t
	}
	st, err := fetch(ctx)
	if err != nil {
		t.Unknown = true
		return t
	}
	if !st.Configured { // pdh-ha da, aber kein Verbund eingerichtet: Einzelserver
		if mirror {
			t.Unknown, t.Contradiction = true, true
		} else {
			t.Active = self
		}
		return t
	}
	n := tailnetNorm(st.Self.ID)
	if n == "" || st.Self.Role == "" {
		t.Unknown = true
		return t
	}
	t.Self, t.Servers = n, []string{n}
	notActive := mirror || st.Self.Role != "aktiv"
	for _, p := range st.Peers {
		if p.Kind == "witness" {
			continue
		}
		pn := tailnetNorm(p.ID)
		if pn == "" || pn == t.Self {
			continue
		}
		t.Servers = append(t.Servers, pn)
		if notActive && p.Role == "aktiv" && t.Active == "" {
			t.Active = pn
		}
	}
	if !notActive {
		t.Active = t.Self
	}
	if t.Active == "" { // Verbund eingerichtet, aber kein aktiver Server ermittelt
		t.Unknown = true
	}
	return t
}

// terminalTailnetURL: Tailnet-Name, den ein Terminal jetzt bekommt, "" wenn keiner eingetragen oder
// der aktive Server unbekannt ist (dann fehlt das Feld im Gerätestatus).
func (h *Handler) terminalTailnetURL(ctx context.Context) string {
	return h.terminalTailnetURLFrom(ctx, h.tailnetTopologyOf(ctx))
}

// terminalTailnetURLFrom wie terminalTailnetURL, aber mit schon abgefragter Topologie (eine Abfrage je Anfrage).
func (h *Handler) terminalTailnetURLFrom(ctx context.Context, t tailnetTopology) string {
	if t.Unknown || t.Active == "" {
		return ""
	}
	return h.terminalTailnetURLOf(ctx, t.Active)
}

// tailnetServerView: eine Zeile des Formulars (Core-Einstellungen → Terminal).
type tailnetServerView struct {
	Name  string
	Self  bool
	Value string
}

// tailnetHint: Grund, warum die Karte keine Felder zeigt.
type tailnetHint int

const (
	tailnetHintNone          tailnetHint = iota
	tailnetHintUnreadable                // Verbundstatus nicht lesbar
	tailnetHintContradiction             // Spiegel, aber kein Verbund eingerichtet
)

// IsContradiction: für die Vorlage.
func (k tailnetHint) IsContradiction() bool { return k == tailnetHintContradiction }

// tailnetCard: Formularzeilen und Hinweis aus einer einzigen Abfrage.
func (h *Handler) tailnetCard(ctx context.Context) ([]tailnetServerView, tailnetHint) {
	t := h.tailnetTopologyOf(ctx)
	switch {
	case t.Contradiction:
		return nil, tailnetHintContradiction
	case t.Unknown:
		return nil, tailnetHintUnreadable
	}
	return h.tailnetViewsOf(ctx, t), tailnetHintNone
}

func (h *Handler) tailnetViewsOf(ctx context.Context, t tailnetTopology) []tailnetServerView {
	var out []tailnetServerView
	for _, n := range t.Servers {
		out = append(out, tailnetServerView{Name: n, Self: n == t.Self, Value: h.terminalTailnetURLOf(ctx, n)})
	}
	return out
}

// saveTailnetValues prüft alle Felder "tailnet.<Servername>" und schreibt sie erst, wenn alle gültig
// und alle Server bekannt sind – dann in einer Transaktion, und nur geänderte Werte (updated_at
// bleibt sonst stehen; der Hinweis der Kiosk-Liste rechnet damit). Leer löscht den Eintrag.
func (h *Handler) saveTailnetValues(ctx context.Context, form url.Values, topo tailnetTopology) error {
	if topo.Contradiction {
		return errTailnetContradiction
	}
	if topo.Unknown {
		return errTailnetUnknownState
	}
	isKnown := map[string]bool{}
	for _, n := range topo.Servers {
		isKnown[n] = true
	}
	type item struct{ key, val string }
	var items []item
	var names []string
	for k := range form {
		if strings.HasPrefix(k, "tailnet.") {
			names = append(names, strings.TrimPrefix(k, "tailnet."))
		}
	}
	sort.Strings(names)
	for _, n := range names {
		key := tailnetServerKey(n)
		if key == "" || !isKnown[n] {
			return errors.New(errTailnetUnknown + n)
		}
		v, err := validTailnetURL(form.Get("tailnet." + n))
		if err != nil {
			return err
		}
		items = append(items, item{key, v})
	}
	fail := func(err error) error {
		componentLog("terminal").Error().Err(err).Msg("tailnet-name speichern")
		return errTailnetSave
	}
	if h.db == nil { // nur Tests ohne Datenbank
		for _, it := range items {
			if h.getUpdateSetting(ctx, it.key, "") != it.val {
				if err := h.setUpdateSetting(ctx, it.key, it.val); err != nil {
					return fail(err)
				}
			}
		}
		return nil
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, it := range items {
		if it.val == "" {
			_, err = tx.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, it.key)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, NOW())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
				WHERE app_settings.value IS DISTINCT FROM EXCLUDED.value`, it.key, it.val)
		}
		if err != nil {
			return fail(err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fail(err)
	}
	return nil
}

// TerminalTailnetWeb: POST /core/settings/terminal/tailnet – Tailnet-Name je Server.
// Wie die Schwesterroute hinter Spiegel- und Wartungssperre; zusätzlich nur von der eigenen Seite.
func (h *Handler) TerminalTailnetWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permManageUsers) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !kioskSameOrigin(r) {
		http.Error(w, "fremde Seite", http.StatusForbidden)
		return
	}
	back := func(msg string) {
		http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=terminal&notice="+url.QueryEscape(msg)), http.StatusSeeOther)
	}
	parseErr := r.ParseForm() // einmal lesen; ein Fehler schreibt nie (PostFormValue würde ihn verschlucken)
	fromTailnet := r.PostForm.Get("back") == tailnetBackValue // Formular der Seite Tailnet: Rückleitung dorthin
	if parseErr != nil {
		if fromTailnet {
			http.Redirect(w, r, tailnetBackURL("", "input", r.PostForm), http.StatusSeeOther)
			return
		}
		back("Eingabe unlesbar")
		return
	}
	if err := h.saveTailnetValues(r.Context(), r.PostForm, h.tailnetTopologyOf(r.Context())); err != nil {
		if fromTailnet {
			http.Redirect(w, r, tailnetBackURL("", tailnetErrKey(err), r.PostForm), http.StatusSeeOther)
			return
		}
		back(err.Error())
		return
	}
	h.eventHub().publish("", "settings")
	if fromTailnet {
		http.Redirect(w, r, tailnetBackURL("names", ""), http.StatusSeeOther)
		return
	}
	back("Tailnet-Name gespeichert")
}

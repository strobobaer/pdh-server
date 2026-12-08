package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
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

// terminalTailnetURL: Tailnet-Name dieses (antwortenden) Servers, "" wenn keiner eingetragen ist.
func (h *Handler) terminalTailnetURL(ctx context.Context) string {
	return h.terminalTailnetURLOf(ctx, h.dataNetServerName())
}

// tailnetServerView: eine Zeile des Formulars (Core-Einstellungen → Terminal).
type tailnetServerView struct {
	Name  string
	Self  bool
	Value string
}

// tailnetKnownServers: Servernamen des Verbunds (eigener zuerst); ohne pdh-ha nur der eigene.
func (h *Handler) tailnetKnownServers(ctx context.Context) []string {
	self := h.dataNetServerName()
	names := []string{self}
	if !haInstalled() {
		return names
	}
	ctx, cancel := context.WithTimeout(ctx, haTimeout)
	defer cancel()
	var st haStatus
	if err := h.haDo(ctx, http.MethodGet, "/v1/status", nil, &st); err != nil {
		return names
	}
	for _, p := range st.Peers {
		if p.Kind == "witness" {
			continue
		}
		n := strings.Trim(dataNetNameRe.ReplaceAllString(strings.ToLower(p.ID), "-"), "-")
		if tailnetServerNameRe.MatchString(n) && n != self {
			names = append(names, n)
		}
	}
	return names
}

// tailnetServerViews: Formularzeilen mit den gespeicherten Werten.
func (h *Handler) tailnetServerViews(ctx context.Context) []tailnetServerView {
	self := h.dataNetServerName()
	var out []tailnetServerView
	for _, n := range h.tailnetKnownServers(ctx) {
		out = append(out, tailnetServerView{Name: n, Self: n == self, Value: h.terminalTailnetURLOf(ctx, n)})
	}
	return out
}

// saveTailnetValues prüft alle Felder "tailnet.<Servername>" der bekannten Server und
// speichert sie erst, wenn alle gültig sind. Leer löscht den Eintrag.
func (h *Handler) saveTailnetValues(ctx context.Context, form url.Values, known []string) error {
	type item struct{ key, val string }
	var items []item
	for _, n := range known {
		raw, ok := form["tailnet."+n]
		if !ok || len(raw) == 0 {
			continue
		}
		key := tailnetServerKey(n)
		if key == "" {
			continue
		}
		v, err := validTailnetURL(raw[0])
		if err != nil {
			return err
		}
		items = append(items, item{key, v})
	}
	for _, it := range items {
		if err := h.setUpdateSetting(ctx, it.key, it.val); err != nil {
			componentLog("terminal").Error().Err(err).Str("schluessel", it.key).Msg("tailnet-name speichern")
			return errTailnetSave
		}
	}
	return nil
}

// TerminalTailnetWeb: POST /core/settings/terminal/tailnet – Tailnet-Name je Server.
func (h *Handler) TerminalTailnetWeb(w http.ResponseWriter, r *http.Request) {
	if !h.coreMay(r, permManageUsers) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	back := func(msg string) {
		http.Redirect(w, r, coreSettingsBack(r, "/core/settings?abschnitt=terminal&notice="+url.QueryEscape(msg)), http.StatusSeeOther)
	}
	if err := r.ParseForm(); err != nil {
		back("Eingabe unlesbar")
		return
	}
	if err := h.saveTailnetValues(r.Context(), r.PostForm, h.tailnetKnownServers(r.Context())); err != nil {
		back(err.Error())
		return
	}
	h.eventHub().publish("", "settings")
	back("Tailnet-Name gespeichert")
}

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Knopf „Tailnet-Zugang einrichten“ der Seite Tailnet: Der Update-Agent führt am Server
// „tailscale serve“ für https (Port 443 → Port des PDH) aus, das PDH übernimmt den Tailnet-Namen.
// Recht wie beim Kartenschalter derselben Seite: Administrator mit „Server-Einstellungen“.

const tailnetSetupPath = tailnetPath + "/einrichten"

// tailnetSetupAsk: Rückfrage vor dem Einrichten (Karte und Menüband).
const tailnetSetupAsk = "Jetzt „tailscale serve“ für https auf diesem Server einrichten? Das PDH ist danach im Tailnet unter https erreichbar."

// tailnetSetupView: Karte „Tailnet-Zugang“ der Seite.
type tailnetSetupView struct {
	Can       bool     // Knopf drückbar
	Why       string   // sonst der Grund
	Done      bool     // serve zeigt auf dieses PDH und der Name ist eingetragen
	Current   []string // fremde Einstellung, die erst nach Bestätigung ersetzt wird
	Token     string
	EnableURL string // Freischalt-Seite von Tailscale
	Err       string
}

// tailnetSetupViewFor: was die Karte und das Menüband anbieten. d.Local und d.Servers sind gelesen.
func (h *Handler) tailnetSetupViewFor(r *http.Request, d *tailnetPageData) *tailnetSetupView {
	lang := d.Lang
	v := &tailnetSetupView{}
	named := false
	for _, s := range d.Servers {
		named = named || (s.Self && s.Value != "")
	}
	l := d.Local
	v.Done = l.Readable && l.LoggedIn && l.ServeHTTPS && l.ServeToPDH && !l.Funnel && named
	switch {
	case !h.canServerConfig(r):
		v.Why = tr(lang, "Einrichten darf nur ein Administrator mit dem Recht „Server-Einstellungen“.")
	case d.Mirror != nil || h.Mirror().On:
		v.Why = tr(lang, "Am Spiegelserver nur zum Lesen: Am aktiven Server ändern.")
	case !h.driveAgentConfigured():
		v.Why = tr(lang, "Dafür braucht es den Update-Agenten – er ist auf diesem Server nicht eingerichtet.")
	case !l.Readable || !l.LoggedIn:
		v.Why = tr(lang, "Zuerst muss Tailscale auf diesem Server installiert und angemeldet sein.")
	case v.Done:
		v.Why = tr(lang, "Der Tailnet-Zugang ist eingerichtet.")
	default:
		v.Can = true
	}
	return v
}

// tailnetSetupReply: Antwort des Agenten (POST /v1/tailscale/serve).
type tailnetSetupReply struct {
	State   string   `json:"state"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Token   string   `json:"token"`
	URL     string   `json:"url"`
	Current []string `json:"current"`
}

// TailnetSetupWeb: POST /admin/network/tailnet/einrichten.
func (h *Handler) TailnetSetupWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canServerConfig(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if !kioskSameOrigin(r) {
		http.Error(w, "fremde Seite", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Eingabe unlesbar", http.StatusBadRequest)
		return
	}
	port, err := strconv.Atoi(pdhServerPort())
	if err != nil {
		h.tailnetPageRender(w, r, &tailnetSetupView{Err: "PDH_SERVER_PORT: " + certSafeText(os.Getenv("PDH_SERVER_PORT"))})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	var res tailnetSetupReply
	err = h.agentJSON(ctx, "POST", "/v1/tailscale/serve", map[string]any{"port": port, "confirm": r.PostForm.Get("confirm")}, &res)
	resetTailnetCache()
	lg := componentLog("netzwerk")
	if err != nil {
		var ae *agentError
		refused := errors.As(err, &ae) && ae.Kind == agentErrRefused
		switch {
		case refused && ae.Reason == "confirm" && res.Token != "":
			h.tailnetPageRender(w, r, &tailnetSetupView{Current: res.Current, Token: res.Token})
		case refused && ae.Reason == "enable":
			v := &tailnetSetupView{Err: certSafeText(err.Error())}
			if u, perr := url.Parse(res.URL); perr == nil && u.Scheme == "https" && u.Host == "login.tailscale.com" && u.User == nil {
				v.EnableURL = res.URL
			}
			h.tailnetPageRender(w, r, v)
		default:
			lg.Warn().Str("benutzer", getUser(r).ID).Str("fehler", certSafeText(err.Error())).Msg("tailnet-zugang nicht eingerichtet")
			h.tailnetPageRender(w, r, &tailnetSetupView{Err: certSafeText(err.Error())})
		}
		return
	}
	notice := h.adoptTailnetName(r, res.Name)
	if notice == "setup" && res.State == "already" {
		notice = "setup-already"
	}
	lg.Info().Str("benutzer", getUser(r).ID).Str("name", certSafeText(res.Name)).Int("port", port).
		Str("stand", certSafeText(res.State)).Bool("ersetzt", r.PostForm.Get("confirm") != "").Msg("tailnet-zugang eingerichtet")
	http.Redirect(w, r, tailnetPath+"?n="+notice, http.StatusSeeOther)
}

// adoptTailnetName trägt den Namen aus Tailscale für diesen Server ein, wenn noch keiner steht. Ein von
// Hand eingetragener Name bleibt. Liefert den Schlüssel der Meldung.
func (h *Handler) adoptTailnetName(r *http.Request, name string) string {
	v, err := validTailnetURL("https://" + strings.TrimSuffix(name, "."))
	if name == "" || err != nil {
		return "setup-noname"
	}
	topo := h.tailnetTopologyOf(r.Context())
	if topo.Unknown || topo.Contradiction {
		return "setup-noname"
	}
	switch h.terminalTailnetURLOf(r.Context(), topo.Self) {
	case v:
		return "setup"
	case "":
	default:
		return "setup-kept"
	}
	if !h.coreMay(r, permManageUsers) {
		return "setup-noname"
	}
	if err := h.saveTailnetValues(r.Context(), url.Values{"tailnet." + topo.Self: {v}}, topo); err != nil {
		return "setup-noname"
	}
	if h.db != nil {
		h.eventHub().publish("", "settings")
	}
	return "setup"
}

// loadStatTailnet: Widget „Tailnet-Zugang“ – derselbe Stand wie auf der Seite (Recht „Netzwerk“).
func loadStatTailnet(_ *Handler, ctx context.Context, _ string, _ WidgetInstance, _ func(string) bool) (any, error) {
	return tailnetStat(ctxLang(ctx), tailnetLocalCached(ctx)), nil
}

func tailnetStat(lang string, l tailnetLocal) statData {
	d := statData{URL: tailnetPath, Color: "green", Sub: l.Name}
	text, alert := "nicht eingerichtet", false
	switch {
	case l.Funnel:
		text, alert = "Funnel an", true
		d.Sub = tr(lang, "öffentlich im Internet erreichbar")
	case !l.Installed && l.Problem == tnMissing:
		text = "nicht installiert"
	case !l.Readable:
		text, alert = "nicht lesbar", true
	case !l.LoggedIn:
		text, alert = "nicht angemeldet", true
	case l.ServeHTTPS && l.ServeToPDH:
		text = "eingerichtet"
	}
	d.Value, d.Alert = tr(lang, text), alert
	return d
}

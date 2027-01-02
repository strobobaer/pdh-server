package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Grafana unter /grafana/ durch das PDH: gleiche Adresse und gleiches HTTPS
// wie das PDH (auch über den Cloudflare-Tunnel), kein eigener Port nach außen.
// Anmeldung per Auth-Proxy: das PDH meldet den Benutzer an Grafana weiter
// (X-WEBAUTH-*); Administratoren werden Grafana-Admin, wer Kostenstellen
// verwaltet Editor, alle anderen Viewer. Grafana muss dafür mit
// GF_AUTH_PROXY_ENABLED und GF_SERVER_SERVE_FROM_SUB_PATH laufen (compose.yaml).

const grafanaProxyPath = "/grafana"

// grafanaInternalURL: wo das PDH Grafana erreicht (Docker: http://grafana:3000).
func grafanaInternalURL() string {
	return strings.TrimRight(strings.TrimSpace(os.Getenv("PDH_GRAFANA_INTERNAL_URL")), "/")
}

// grafanaProxyEnabled: Grafana läuft hinter dem PDH (Docker-Installation).
func grafanaProxyEnabled() bool { return grafanaInternalURL() != "" }

// grafanaRole: Rolle in Grafana nach PDH-Rechten. Bearbeiten (Editor) nur mit statistics.edit überall.
func (h *Handler) grafanaRole(r *http.Request) string {
	switch {
	case h.coreMay(r, permManageRoles):
		return "Admin"
	case h.canStatistics(r) && h.hasPermEverywhere(r, permStatEdit):
		return "Editor"
	}
	return "Viewer"
}

// grafanaProxyHeaders: Anmeldung weiterreichen, PDH-Geheimnisse nicht.
var grafanaAuthHeaders = []string{"X-Webauth-User", "X-Webauth-Name", "X-Webauth-Email", "X-Webauth-Role", "Authorization"}

// GrafanaProxy: /grafana und /grafana/* → Grafana.
func (h *Handler) GrafanaProxy(w http.ResponseWriter, r *http.Request) {
	if !grafanaProxyEnabled() {
		http.Error(w, "Grafana läuft nicht hinter dem PDH (PDH_GRAFANA_INTERNAL_URL fehlt) – Adresse unter Core → Grafana eintragen", http.StatusNotFound)
		return
	}
	// Grafana kennt keine Abteilungen: der Zugang gilt nur mit dem Recht „überall“, nicht mit einem Recht in einer
	// Abteilung. Wandbildschirme (Recht statistics.wall, ohne Statistik) sehen nur freigegebene Dashboards;
	// personenbezogene Dashboards und Datenquelle brauchen statistics.persons (grafana_stat.go).
	acc := h.grafanaAccessFor(r)
	if !acc.View && !acc.Wall {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	var body []byte
	read := grafanaBodyReader(r, acc)
	release := func() {}
	if read != nil {
		size := r.ContentLength
		if !acc.Edit {
			size = 0 // höchstens 1 MB (grafanaViewerMax): belegt keinen Platz
		}
		var free bool
		release, free = grafanaBigSlot(r.Context(), size)
		if !free {
			grafanaRefuse(w, http.StatusServiceUnavailable, grafanaBusy)
			return
		}
		defer release()
		var ok bool
		if body, ok = read(r); !ok {
			grafanaRefuse(w, http.StatusRequestEntityTooLarge, grafanaTooBig(r, acc))
			return
		}
	}
	var wall map[string]bool
	if acc.Wall {
		wall = h.statisticsWallUIDs(r.Context())
	}
	ok, why := grafanaGuard(r.Method, r.URL.Path, body, acc, wall)
	if ok {
		if why = grafanaHeaderDenied(r, acc); why == "" {
			why = grafanaUploadDenied(r, body, acc)
		}
		ok = why == ""
	}
	if !ok {
		componentLog("grafana").Warn().Str("path", r.URL.Path).Str("grund", why).Msg("grafana: aufruf abgelehnt")
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	deny := func(w http.ResponseWriter, why string) {
		componentLog("grafana").Warn().Str("path", r.URL.Path).Str("grund", why).Msg("grafana: aufruf abgelehnt")
		grafanaRefuse(w, http.StatusForbidden, "keine berechtigung – "+why)
	}
	cctx, cancel := grafanaCheckCtx(r.Context())
	nb, why := grafanaContentCheck(cctx, r.Method, r.URL.Path, body, acc)
	if why == "" && grafanaIsRender(r.URL.Path) {
		why = grafanaRenderDenied(cctx, r.URL, acc)
	}
	cancel()
	release() // geprüft: die Weiterleitung belegt keinen Platz
	if why != "" {
		deny(w, why)
		return
	}
	if !bytes.Equal(nb, body) {
		grafanaSetBody(r, nb)
	}
	answer := grafanaAnswerCheck(r.Method, r.URL.Path, acc)
	if answer != nil && r.URL.Query().Has("watch") {
		deny(w, "laufende Beobachtung aller Dashboards samt Inhalt")
		return
	}
	target, err := url.Parse(grafanaInternalURL())
	if err != nil {
		http.Error(w, "Grafana-Adresse ungültig", http.StatusInternalServerError)
		return
	}
	u := getUser(r)
	if acc.Load {
		h.grafanaLoadSource(r.Context(), grafanaNeedsLoad(r.URL.Path, body))
	}
	if acc.View {
		h.grafanaAreaPlaceholders(r.Context(), r.URL.Path)
	}
	sources := map[string]string{} // Datenquellen, die das PDH in der Abfrage ersetzt
	if acc.Restricted && grafanaIsDsQuery(r) && grafanaUsesStat(body) {
		// Betrachter fragen über die Datenquelle ihrer Abteilung
		ds, err := h.grafanaDeptSource(r.Context(), u.ID)
		if err != nil {
			msg := "Die Statistik deiner Abteilung ist noch nicht eingerichtet"
			if errors.Is(err, errGrafanaNoDept) {
				msg = errGrafanaNoDept.Error()
			} else {
				componentLog("grafana").Warn().Err(err).Msg("grafana: datenquelle der abteilung nicht eingerichtet")
			}
			http.Error(w, msg, http.StatusForbidden)
			return
		}
		sources[grafanaStatDS] = ds
	}
	if p, _ := grafanaPathOf(r.URL.Path); grafanaQueryPath(r.Method, p) {
		refs, _ := grafanaDsRefs(body)
		for i, on := range refs.area {
			if !on {
				continue
			}
			ds, err := h.grafanaAreaSource(r.Context(), acc, i)
			if err != nil {
				msg := "Die Zahlen dieses Fachbereichs sind noch nicht eingerichtet"
				if errors.Is(err, errGrafanaNoDept) || errors.Is(err, errGrafanaNoArea) {
					msg = err.Error()
				} else {
					componentLog("grafana").Warn().Err(err).Msg("grafana: datenquelle des fachbereichs nicht eingerichtet")
				}
				http.Error(w, msg, http.StatusForbidden)
				return
			}
			sources[grafanaAreas[i].ds] = ds
		}
		if refs.raw {
			// Scheitert die Einrichtung, bleibt es bei „PDH“ ohne Fachbereiche: übrige Abfragen laufen weiter
			ds, err := h.grafanaRawSource(r.Context(), acc)
			if errors.Is(err, errGrafanaPause) {
				ds = "" // schon gemeldet
			} else if err != nil {
				ds = ""
				componentLog("grafana").Warn().Err(err).Msg("grafana: „PDH“ mit Fachbereichen nicht eingerichtet")
			}
			if ds != "" {
				sources[grafanaRawDS] = ds
			}
		}
	}
	if len(sources) > 0 {
		nb, ok := grafanaRewriteDs(body, sources)
		if !ok {
			http.Error(w, "Abfrage nicht lesbar", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(nb))
		r.ContentLength = int64(len(nb))
		r.Header.Del("X-Datasource-Uid")
	}
	role := h.grafanaRole(r)
	if acc.Wall {
		role = "Viewer" // ein Wandbildschirm bearbeitet nie
	}
	proxy := newGrafanaProxy(target, u.Username, strings.TrimSpace(u.FirstName+" "+u.LastName), u.Email, role)
	if answer != nil {
		// Antwort als ganzes, ungepacktes JSON holen und vor dem Weitergeben prüfen
		for _, k := range []string{"Accept-Encoding", "If-None-Match", "If-Modified-Since", "Range"} {
			r.Header.Del(k)
		}
		r.Header.Set("Accept", "application/json")
		pass := proxy.ModifyResponse
		proxy.ModifyResponse = func(resp *http.Response) error {
			if err := pass(resp); err != nil {
				return err
			}
			return grafanaCheckAnswer(resp, answer)
		}
	}
	proxy.ServeHTTP(w, r)
}

const grafanaBusy = "Gerade werden zu viele große Inhalte geprüft – bitte gleich noch einmal versuchen"

// grafanaCheckAnswer prüft eine erfolgreiche Antwort und ersetzt sie durch die Ablehnung oder den geprüften Inhalt.
func grafanaCheckAnswer(resp *http.Response, answer func(context.Context, []byte) ([]byte, string)) error {
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	release, free := grafanaBigSlot(resp.Request.Context(), resp.ContentLength)
	defer release()
	var b []byte
	why := grafanaBusy
	if free {
		var err error
		if b, err = io.ReadAll(io.LimitReader(resp.Body, 2*grafanaWriteMax+1)); err != nil {
			return err
		}
		if why = "Antwort zu groß zum Prüfen"; len(b) <= 2*grafanaWriteMax {
			ctx, cancel := grafanaCheckCtx(resp.Request.Context())
			b, why = answer(ctx, b)
			cancel()
		}
	}
	_ = resp.Body.Close()
	if why != "" {
		componentLog("grafana").Warn().Str("path", resp.Request.URL.Path).Str("grund", why).Msg("grafana: antwort zurückgehalten")
		code, msg := http.StatusForbidden, "keine berechtigung – "+why
		if !free {
			code, msg = http.StatusServiceUnavailable, why
		}
		b, _ = json.Marshal(map[string]string{"message": msg})
		resp.StatusCode, resp.Status = code, ""
		resp.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for _, k := range []string{"ETag", "Content-Encoding", "Last-Modified"} {
		resp.Header.Del(k)
	}
	resp.Header.Set("Cache-Control", "no-store")
	resp.Header.Set("Content-Length", strconv.Itoa(len(b)))
	resp.ContentLength = int64(len(b))
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return nil
}

// newGrafanaProxy: Weiterleitung mit Auth-Proxy-Anmeldung (ohne PDH-Cookies).
func newGrafanaProxy(target *url.URL, login, name, email, role string) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host // Grafana prüft Origin gegen den Host (CSRF)
			pr.SetXForwarded()
			for _, k := range grafanaAuthHeaders {
				pr.Out.Header.Del(k) // nie vom Browser übernehmen
			}
			pr.Out.Header.Set("X-WEBAUTH-USER", login)
			pr.Out.Header.Set("X-WEBAUTH-NAME", name)
			if email != "" {
				pr.Out.Header.Set("X-WEBAUTH-EMAIL", email)
			}
			pr.Out.Header.Set("X-WEBAUTH-ROLE", role)
			// PDH-Sitzung nicht an Grafana geben – nur Grafanas eigene Cookies
			var keep []string
			for _, c := range pr.In.Cookies() {
				if strings.HasPrefix(c.Name, "grafana_") {
					keep = append(keep, c.Name+"="+c.Value)
				}
			}
			pr.Out.Header.Del("Cookie")
			if len(keep) > 0 {
				pr.Out.Header.Set("Cookie", strings.Join(keep, "; "))
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// Weiterleitungen auf die interne Adresse (root_url localhost) relativ machen
			if loc := resp.Header.Get("Location"); loc != "" {
				if lu, err := url.Parse(loc); err == nil && lu.IsAbs() && (lu.Host == target.Host || strings.HasPrefix(lu.Hostname(), "localhost")) {
					lu.Scheme, lu.Host = "", ""
					resp.Header.Set("Location", lu.String())
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			componentLog("grafana").Warn().Err(err).Str("path", r.URL.Path).Msg("grafana nicht erreichbar")
			http.Error(w, "Grafana ist nicht erreichbar – läuft der Dienst? (docker compose ps grafana)", http.StatusBadGateway)
		},
	}
}

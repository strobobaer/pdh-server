package web

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/maintenance"
)

// Dienste im Mittelrahmen (0.82.90, Entwurf 5.5/10.5): Zusatzdienste (Grafana,
// Nextcloud, Intranet …) erscheinen im Bereich „Dienste“ im mittleren Feld – Kopfzeile,
// Bereichsleiste, Menüband und Statusleiste bleiben vom PDH. Das PDH lädt die Adresse
// nur im Browser (iframe), der Server ruft nie fremde Adressen ab. Verweigert ein
// Dienst das Einbetten, bleibt „In neuem Fenster öffnen“. Ohne Dienst gibt es den
// Eintrag „Dienste“ nicht.

const (
	permServicesView  = "services.view"
	permServicesAdmin = "services.admin"
	maxServices       = 40
)

// uiService: ein Dienst.
type uiService struct {
	ID, Name, URL, Icon string
	Embed               bool
	Roles               []string
	Sort                int
}

// serviceSelfPaths: eigene Pfade, die als Dienst erlaubt sind. Sie laufen in derselben
// Origin wie das PDH (mit seiner Anmeldung) – deshalb nur Dienste, die das PDH selbst
// hinter seiner Anmeldung bereitstellt (Grafana, Entwurf 10.5), keine beliebigen Pfade.
var serviceSelfPaths = []string{"/grafana", "/pgadmin", "/code", "/n8n"}

// serviceURL: https- oder http-Adressen fremder Server (ohne Zugangsdaten) oder einer der
// eigenen Pfade aus serviceSelfPaths. Leer- und Steuerzeichen sind nie erlaubt (ein Tab
// zwischen Schrägstrichen ließe den Browser die Adresse als fremdes Ziel lesen).
func serviceURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2000 {
		return "", false
	}
	for _, c := range raw {
		if unicode.IsSpace(c) || unicode.IsControl(c) || c == '\\' || c == 0xfeff {
			return "", false
		}
	}
	if strings.HasPrefix(raw, "/") {
		// Keine Pfadteile, die der Browser auflöst (/grafana/../admin), auch nicht kodiert.
		path := raw
		if i := strings.IndexAny(path, "?#"); i >= 0 {
			path = path[:i]
		}
		low := strings.ToLower(path)
		if strings.Contains(path, "/.") || strings.Contains(low, "%2e") || strings.Contains(low, "%2f") || strings.Contains(low, "%5c") {
			return "", false
		}
		for _, p := range serviceSelfPaths {
			if raw == p || strings.HasPrefix(raw, p+"/") || strings.HasPrefix(raw, p+"?") {
				return raw, true
			}
		}
		return "", false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || !serviceHostOK(u.Hostname()) {
		return "", false
	}
	return u.String(), true
}

// serviceHostOK: nur Namen, die der Browser nicht umschreibt – eine gültige IP-Adresse
// oder ein ASCII-Name (Punycode als xn--…) mit nicht rein numerischem letztem Teil.
// So ist der Vergleich mit dem eigenen Host eindeutig (kein Unicode, keine 0x0a.1-Formen).
func serviceHostOK(host string) bool {
	// Erst ASCII prüfen, dann klein schreiben: ToLower machte sonst z. B. aus dem
	// Kelvin-Zeichen ein „k“, das der Browser anders auflöst.
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == ':') {
			return false
		}
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.Contains(l, ":") {
			return false
		}
	}
	// Endet der Name auf eine Zahl (auch 0x…), liest der Browser ihn als IPv4-Adresse.
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") == "" {
		return false
	}
	if strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
		return false
	}
	return true
}

// sameHost: zeigt die Adresse auf den Server, über den die Seite gerade läuft?
func sameHost(serviceURL, reqHost string) bool {
	u, err := url.Parse(serviceURL)
	if err != nil || u.Host == "" {
		return false
	}
	norm := func(h string) string {
		h = strings.TrimSuffix(strings.Trim(strings.ToLower(h), "[]"), ".")
		if ip := net.ParseIP(h); ip != nil {
			return ip.String() // eine Schreibweise je Adresse (IPv6 ausgeschrieben oder kurz)
		}
		return h
	}
	return norm(u.Hostname()) == norm(hostOnly(reqHost))
}

// Self: läuft der Dienst unter einem eigenen Pfad (gleiche Origin)?
func (s uiService) Self() bool { return strings.HasPrefix(s.URL, "/") }

func serviceVisible(s uiService, role string) bool {
	if len(s.Roles) == 0 {
		return true
	}
	for _, r := range s.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// listServices: alle Dienste (sort, Name).
func (h *Handler) listServices(ctx context.Context) ([]uiService, error) {
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT id::text, name, url, icon, embed, roles, sort FROM ui_services ORDER BY sort, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uiService
	for rows.Next() {
		var s uiService
		if err := rows.Scan(&s.ID, &s.Name, &s.URL, &s.Icon, &s.Embed, &s.Roles, &s.Sort); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// visibleServices: Dienste, die die Person sieht (Recht services.view und Rolle);
// ok=false, wenn sie nicht lesbar waren.
func (h *Handler) visibleServices(r *http.Request) (out []uiService, ok bool) {
	if !h.hasPerm(r, permServicesView) {
		return nil, true
	}
	all, err := h.listServices(r.Context())
	if err != nil {
		componentLog("dienste").Error().Err(err).Msg("dienste lesen")
		return nil, false
	}
	role := string(getUser(r).Role)
	for _, s := range all {
		if serviceVisible(s, role) {
			out = append(out, s)
		}
	}
	return out, true
}

// hasVisibleServices: für den Menüeintrag „Dienste“ (eine kurze Abfrage je Seite).
func (h *Handler) hasVisibleServices(ctx context.Context, role string) bool {
	if h.db == nil {
		return false
	}
	var ok bool
	_ = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ui_services WHERE cardinality(roles) = 0 OR $1 = ANY(roles))`, role).Scan(&ok)
	return ok
}

// ServicesData: Übersicht, ein Dienst oder die Verwaltung.
type ServicesData struct {
	BaseData
	Services []uiService
	Service  *uiService
	CanAdmin bool
	Roles    []roleDashRow // Auswahl „wer sieht“ (Key, Label)
	Edit     *uiService
	Msg      string
	ReadErr  bool // Dienste oder Rollen nicht lesbar
}

// ServicesPage: GET /dienste – Übersicht der Dienste als Kacheln.
func (h *Handler) ServicesPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permServicesView) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d := ServicesData{BaseData: h.baseData(r, "services", "Dienste", "Dienste"), CanAdmin: h.hasPerm(r, permServicesAdmin)}
	var ok bool
	d.Services, ok = h.visibleServices(r)
	d.ReadErr = !ok
	// Nextcloud aus den Server-Einstellungen gehört immer in die Übersicht, auch wenn
	// noch kein Dienst eingetragen ist (kein zweiter Eintrag, wenn dieselbe Adresse
	// schon als Dienst steht).
	if nc := nextcloudLink(); nc != "" && ok {
		have := false
		for _, s := range d.Services {
			if s.URL == nc {
				have = true
			}
		}
		if !have {
			d.Services = append([]uiService{{Name: "Nextcloud", URL: nc, Icon: "ti-cloud"}}, d.Services...)
		}
	}
	h.render(w, "services", d)
}

// serviceHref: im PDH-Rahmen, sonst die Adresse des Dienstes.
func serviceHref(s uiService, host string) string {
	if s.Embed && !sameHost(s.URL, host) {
		return "/dienste/" + s.ID
	}
	return s.URL
}

type serviceLink struct {
	Name string `json:"name"`
	Href string `json:"href"`
}

// serviceLinksFor: Verweise der Punkte auf sichtbare Dienste. direct: ohne Sitzung
// (Karte am Leitstand oder Terminal) führt der PDH-Rahmen nur zur Anmeldung,
// dann die Adresse des Dienstes selbst.
func serviceLinksFor(list []uiService, steps []*maintenance.TaskStep, host string, direct bool) map[string]serviceLink {
	want := map[string]bool{}
	for _, st := range steps {
		if st != nil && st.ServiceID != "" {
			want[st.ServiceID] = true
		}
	}
	out := map[string]serviceLink{}
	for _, s := range list {
		if !want[s.ID] {
			continue
		}
		href := serviceHref(s, host)
		if direct {
			href = s.URL
		}
		out[s.ID] = serviceLink{Name: s.Name, Href: href}
	}
	return out
}

// stepServiceLinks: wie serviceLinksFor mit den Diensten, die die Person sieht
// (auch die Person der Karte).
func (h *Handler) stepServiceLinks(r *http.Request, steps []*maintenance.TaskStep) map[string]serviceLink {
	has := false
	for _, st := range steps {
		has = has || (st != nil && st.ServiceID != "")
	}
	if !has {
		return nil
	}
	list, _ := h.visibleServices(r)
	return serviceLinksFor(list, steps, r.Host, boardCompleteFrom(r.Context()))
}

// ServicesListJSON: GET /dienste/liste – die Dienste, die die Person sieht (Recht und Rolle),
// für Verweise in Checklisten. href: im PDH-Rahmen, sonst die Adresse des Dienstes.
func (h *Handler) ServicesListJSON(w http.ResponseWriter, r *http.Request) {
	list, ok := h.visibleServices(r)
	if !ok {
		http.Error(w, "Dienste sind gerade nicht lesbar", http.StatusServiceUnavailable)
		return
	}
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Icon string `json:"icon"`
		Href string `json:"href"`
	}
	out := []item{}
	for _, s := range list {
		out = append(out, item{ID: s.ID, Name: s.Name, Icon: s.Icon, Href: serviceHref(s, r.Host)})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"services": out, "can_admin": h.hasPerm(r, permServicesAdmin)})
}

// ServicePage: GET /dienste/{id} – ein Dienst im Mittelrahmen.
func (h *Handler) ServicePage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var svc *uiService
	list, ok := h.visibleServices(r)
	if !ok {
		http.Error(w, "Dienste sind gerade nicht lesbar – bitte später noch einmal öffnen", http.StatusServiceUnavailable)
		return
	}
	for _, s := range list {
		if strings.EqualFold(s.ID, id) {
			s := s
			svc = &s
		}
	}
	if svc == nil {
		http.NotFound(w, r)
		return
	}
	// Eine volle Adresse auf diesen Server wäre dieselbe Origin wie das PDH – nie
	// einbetten (die sandbox schützt dann nicht), nur in neuem Fenster.
	if sameHost(svc.URL, r.Host) {
		svc.Embed = false
	}
	b := h.baseData(r, "service", svc.Name, svc.Name)
	d := ServicesData{BaseData: b, Service: svc, CanAdmin: h.hasPerm(r, permServicesAdmin)}
	h.render(w, "services", d)
}

// ServicesAdminPage: GET /admin/dienste – Dienste verwalten (services.admin).
func (h *Handler) ServicesAdminPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permServicesAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	all, err := h.listServices(r.Context())
	d := ServicesData{BaseData: h.baseData(r, "services-admin", "Dienste verwalten", "Dienste verwalten"), Services: all, CanAdmin: true, Msg: r.URL.Query().Get("msg")}
	if err != nil {
		d.Msg, d.ReadErr = "Dienste nicht lesbar", true
	}
	var rolesOK bool
	d.Roles, rolesOK = h.roleDashRows(r.Context())
	if !rolesOK {
		d.Msg, d.ReadErr = "Rollen nicht lesbar – bitte später noch einmal öffnen", true
	}
	if id := r.URL.Query().Get("edit"); id != "" {
		for _, s := range all {
			if s.ID == id {
				s := s
				d.Edit = &s
			}
		}
	}
	h.render(w, "services_admin", d)
}

// ServicesSaveWeb: POST /admin/dienste – anlegen (ohne id) oder ändern.
func (h *Handler) ServicesSaveWeb(w http.ResponseWriter, r *http.Request) {
	back := func(msg string) { http.Redirect(w, r, "/admin/dienste?msg="+url.QueryEscape(msg), http.StatusSeeOther) }
	if !h.hasPerm(r, permServicesAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len([]rune(name)) > 80 {
		back("Bitte einen Namen angeben (höchstens 80 Zeichen)")
		return
	}
	u, ok := serviceURL(r.FormValue("url"))
	if !ok {
		back("Die Adresse muss mit https:// (oder http://) beginnen oder ein eigener Pfad wie /grafana sein")
		return
	}
	icon := strings.TrimSpace(r.FormValue("icon"))
	if icon == "" || len(icon) > 60 || strings.Trim(icon, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || !strings.HasPrefix(icon, "ti-") {
		icon = "ti-apps"
	}
	// Die Rollenauswahl gilt nur, wenn das Formular sie angezeigt hat (roles_shown);
	// sonst bleibt eine gespeicherte Einschränkung erhalten (nie still „für alle“).
	rolesShown := r.FormValue("roles_shown") == "1"
	var roles []string
	for _, rk := range r.Form["roles"] {
		if roleKeyRe.MatchString(rk) {
			roles = append(roles, rk)
		}
	}
	if roles == nil {
		roles = []string{}
	}
	offered := map[string]bool{}
	for _, rk := range r.Form["roles_offered"] {
		offered[rk] = true
	}
	sort, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("sort")))
	embed := r.FormValue("embed") == "1"
	ctx := r.Context()
	id := strings.TrimSpace(r.FormValue("id"))
	var err error
	if id == "" {
		if !rolesShown {
			back("Rollen nicht lesbar – bitte die Seite neu laden")
			return
		}
		var n int
		if err = h.db.QueryRow(ctx, `SELECT count(*) FROM ui_services`).Scan(&n); err != nil {
			back("Nicht gespeichert")
			return
		}
		if n >= maxServices {
			back("Höchstens " + strconv.Itoa(maxServices) + " Dienste")
			return
		}
		_, err = h.db.Exec(ctx, `INSERT INTO ui_services (name, url, icon, embed, roles, sort) VALUES ($1, $2, $3, $4, $5, $6)`,
			name, u, icon, embed, roles, sort)
	} else {
		if !uuidInPathRe.MatchString(id) {
			back("Unbekannter Dienst")
			return
		}
		// Gespeicherte Rollen, die das Formular nicht angeboten hat (z. B. gerade nicht
		// lesbar), bleiben erhalten – sonst würde der Dienst still für mehr Rollen sichtbar.
		// In einer Anweisung zusammengeführt, damit gleichzeitiges Speichern nichts verliert.
		offeredList := make([]string, 0, len(offered))
		for rk := range offered {
			offeredList = append(offeredList, rk)
		}
		var tag interface{ RowsAffected() int64 }
		tag, err = h.db.Exec(ctx, `UPDATE ui_services SET name=$2, url=$3, icon=$4, embed=$5,
			roles = CASE WHEN $8 THEN ARRAY(SELECT DISTINCT x FROM unnest($6::text[] ||
				ARRAY(SELECT o FROM unnest(roles) o WHERE NOT (o = ANY($9::text[])))) x ORDER BY x)
				ELSE roles END, sort=$7, updated_at=now() WHERE id=$1::uuid`,
			id, name, u, icon, embed, roles, sort, rolesShown, offeredList)
		if err == nil && tag.RowsAffected() == 0 {
			err = pgx.ErrNoRows
		}
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			back("Unbekannter Dienst")
			return
		}
		componentLog("dienste").Error().Err(err).Msg("dienst speichern")
		back("Nicht gespeichert")
		return
	}
	componentLog("dienste").Info().Str("name", name).Str("user", getUser(r).ID).Msg("dienst gespeichert")
	back("Gespeichert")
}

// ServicesDeleteWeb: POST /admin/dienste/{id}/delete – endgültig löschen (services.admin).
func (h *Handler) ServicesDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permServicesAdmin) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if _, err := h.db.Exec(r.Context(), `DELETE FROM ui_services WHERE id = $1::uuid`, id); err != nil {
		componentLog("dienste").Error().Err(err).Msg("dienst löschen")
		http.Redirect(w, r, "/admin/dienste?msg="+url.QueryEscape("Nicht gelöscht"), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/admin/dienste?msg="+url.QueryEscape("Gelöscht"), http.StatusSeeOther)
}

// RolesSelected: ist die Rolle für den bearbeiteten Dienst gewählt? (Vorlage)
func (d ServicesData) RoleOn(key string) bool {
	if d.Edit == nil {
		return false
	}
	for _, r := range d.Edit.Roles {
		if r == key {
			return true
		}
	}
	return false
}

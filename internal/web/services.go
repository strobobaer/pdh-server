package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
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

// serviceURL: nur https-Adressen (http nur für eigene Netze) oder eigene Pfade „/…“.
func serviceURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2000 {
		return "", false
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.ContainsAny(raw, "\\\r\n") {
		return raw, true
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", false
	}
	return u.String(), true
}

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

// visibleServices: Dienste, die die Person sieht (Recht services.view und Rolle).
func (h *Handler) visibleServices(r *http.Request) []uiService {
	if !h.hasPerm(r, permServicesView) {
		return nil
	}
	all, err := h.listServices(r.Context())
	if err != nil {
		componentLog("dienste").Error().Err(err).Msg("dienste lesen")
		return nil
	}
	role := string(getUser(r).Role)
	var out []uiService
	for _, s := range all {
		if serviceVisible(s, role) {
			out = append(out, s)
		}
	}
	return out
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
}

// ServicesPage: GET /dienste – Übersicht der Dienste als Kacheln.
func (h *Handler) ServicesPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permServicesView) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	d := ServicesData{BaseData: h.baseData(r, "services", "Dienste", "Dienste"), Services: h.visibleServices(r), CanAdmin: h.hasPerm(r, permServicesAdmin)}
	h.render(w, "services", d)
}

// ServicePage: GET /dienste/{id} – ein Dienst im Mittelrahmen.
func (h *Handler) ServicePage(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var svc *uiService
	for _, s := range h.visibleServices(r) {
		if strings.EqualFold(s.ID, id) {
			s := s
			svc = &s
		}
	}
	if svc == nil {
		http.NotFound(w, r)
		return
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
		d.Msg = "Dienste nicht lesbar"
	}
	d.Roles, _ = h.roleDashRows(r.Context())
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
	var roles []string
	for _, rk := range r.Form["roles"] {
		if roleKeyRe.MatchString(rk) {
			roles = append(roles, rk)
		}
	}
	if roles == nil {
		roles = []string{}
	}
	sort, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("sort")))
	embed := r.FormValue("embed") == "1"
	ctx := r.Context()
	id := strings.TrimSpace(r.FormValue("id"))
	var err error
	if id == "" {
		var n int
		if err = h.db.QueryRow(ctx, `SELECT count(*) FROM ui_services`).Scan(&n); err == nil && n >= maxServices {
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
		var tag interface{ RowsAffected() int64 }
		tag, err = h.db.Exec(ctx, `UPDATE ui_services SET name=$2, url=$3, icon=$4, embed=$5, roles=$6, sort=$7, updated_at=now() WHERE id=$1::uuid`,
			id, name, u, icon, embed, roles, sort)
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

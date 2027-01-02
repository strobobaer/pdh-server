package web

import (
	"net/http"
	"slices"
	"time"
)

// Der Startbildschirm der App im Browser: gleiche Kacheln, gleiche Zusammenstellung (app_cockpit.go).
//
//	GET /cockpit           die Seite, an jedem Gerät
//	GET /cockpit/kacheln   nur die Kacheln und neuen Störungen (lädt pdh-start.js jede Minute)
//	GET /cockpit/meine     meine offenen Vorgänge
//
// An Handy und Tablet steht er auf der Startseite über den Widgets (dashboard.gohtml).

const startURL = "/cockpit"

// startTileURL: wohin eine Kachel im Browser führt.
var startTileURL = map[string]string{
	"fault": "/faults?tab=items&chip=open", "ticket": "/tickets?tab=items&chip=open", "task": "/tasks?tab=items&chip=open",
	"maintenance": "/maintenance?tab=items&chip=open", "assign": "/assignments", "mine": startURL + "/meine", "tooling": toolingURL,
	"equipment": equipmentURL, "stock": "/inventory", "time": "/time", "forms": "/forms", "shifts": "/planner", "chat": "/chat",
	"library": "/infrastructure",
}

type startTile struct {
	appTile
	appTileValue
	URL string
	Red bool // solange eine Störung offen ist
}

type startFault struct{ ID, Title, Info string }

type startView struct {
	BaseData
	Tiles  []startTile
	Faults []startFault
	Mine   []listItem
	List   bool // Seite „Meine Vorgänge“
}

// startTiles: die Kacheln der Person mit Zahlen und die neuen Störungen.
func (h *Handler) startTiles(r *http.Request) (d startView, err error) {
	d.Lang = h.requestLang(r)
	keys, _, err := h.appCockpitKeys(r.Context(), getUser(r).ID)
	if err != nil {
		return d, err
	}
	all := func(string) bool { return true }
	for _, k := range keys {
		t, _ := appTileByKey(k)
		x := startTile{appTile: t, URL: startTileURL[k]}
		switch may := h.appTileMay(r, k, all); {
		case k == "forms": // am PC gilt das Recht der Seite
			if !h.hasPerm(r, permFormsView) && !h.hasPerm(r, permFormsCreate) {
				continue
			}
		case !may:
			continue
		case k == "library" && !h.canViewInfra(r):
			x.URL = "/ms"
		}
		if x.appTileValue, err = h.appTileLoad(r, k); err != nil {
			componentLog("startseite").Error().Err(err).Str("kachel", k).Msg("zahl laden")
			x.appTileValue, err = appTileValue{}, nil
		}
		x.Red = k == "fault" && x.Value != "" && x.Value != "0"
		d.Tiles = append(d.Tiles, x)
	}
	if h.appSees(r, "fault") {
		list, err := h.appNewFaults(r)
		if err != nil { // die Kacheln gehen vor
			componentLog("startseite").Error().Err(err).Msg("neue störungen laden")
		}
		for _, f := range list {
			d.Faults = append(d.Faults, startFault{f.ID, f.Title, joinSub(f.Asset, tr(d.Lang, priorityWord(f.Priority)), f.At.In(time.Local).Format("02.01. 15:04"))})
		}
	}
	return d, nil
}

// StartPage: GET /cockpit und /cockpit/meine.
func (h *Handler) StartPage(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.appIsPerson(r) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d := &startView{BaseData: h.baseData(r, "cockpit_start", "Cockpit", ""), List: r.URL.Path == startTileURL["mine"]}
	if d.List {
		d.Title = tr(lang, "Meine Vorgänge")
		kinds := slices.DeleteFunc(slices.Clone(appWorkKinds), func(k string) bool { return !h.appSees(r, k) })
		rows, err := h.myOpenWork(r.Context(), getUser(r).ID, kinds, appWorkLimit)
		if err != nil {
			componentLog("startseite").Error().Err(err).Msg("meine vorgänge laden")
			http.Error(w, tr(lang, "Die Daten konnten nicht geladen werden."), http.StatusInternalServerError)
			return
		}
		for _, x := range rows {
			it := listItem{Icon: recordIcon(x.Type), Title: x.Title, URL: startRecordURL(x.Type, x.ID)}
			due := ""
			if x.Due != nil {
				due = x.Due.Format("02.01.2006")
			}
			it.Sub = joinSub(x.Number, x.AssetName, tr(lang, statusLabel(x.Status)), due)
			if x.Priority != "" {
				it.Badge, it.BadgeClass = tr(lang, priorityWord(x.Priority)), priorityBadgeClass(x.Priority)
			}
			d.Mine = append(d.Mine, it)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "cockpit_start", d)
}

func startRecordURL(kind, id string) string {
	return map[string]string{"fault": "/faults/", "ticket": "/tickets/", "task": "/tasks/", "maintenance": "/maintenance/"}[kind] + id
}

// StartTilesWeb: GET /cockpit/kacheln.
func (h *Handler) StartTilesWeb(w http.ResponseWriter, r *http.Request) {
	if !h.appIsPerson(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d, err := h.startTiles(r)
	if err != nil {
		componentLog("startseite").Error().Err(err).Msg("kacheln laden")
		http.Error(w, tr(d.Lang, "Die Daten konnten nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "start-tiles", &d)
}

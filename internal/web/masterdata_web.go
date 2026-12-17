package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/masterdata"
	"pdh/pkg/database"
)

// Stammdaten zusammenführen (0.90.0, Teil „Stammdaten“; Anwender 24.11.2026: „Lieferant und Hersteller
// nur einmal, Kostenstelle nur einmal“). Seite Verwaltung → Stammdaten zusammenführen: Vorschläge für
// Dubletten, Auswahl von Hand, Vorschau, Bestätigung mit Grund, Protokoll. Dazu der Weg zum Anlegen aus
// Auswahlfeldern und dem Menüband (pdh-masterdata.js), der vorhandene Einträge findet statt Dubletten
// anzulegen. Rechte: Hersteller & Lieferanten zusammenführen mit directory.admin überall, Kostenstellen
// mit costcenters.manage (ersatzweise Rollen verwalten) überall – die Einträge haben keine Abteilung.

const permDirectoryAdmin = "directory.admin"

// masterKindOf: Art aus dem Pfad bzw. Formular (partner | kostenstelle).
func masterKindOf(s string) (masterdata.Kind, bool) {
	switch s {
	case "partner":
		return masterdata.Partner, true
	case "kostenstelle":
		return masterdata.CostCenter, true
	}
	return "", false
}

func masterKindPath(k masterdata.Kind) string {
	if k == masterdata.CostCenter {
		return "kostenstelle"
	}
	return "partner"
}

// mayMergeMaster: darf die Person Einträge dieser Art zusammenführen? Nur mit Recht überall.
func (h *Handler) mayMergeMaster(r *http.Request, k masterdata.Kind) bool {
	if k == masterdata.CostCenter {
		return h.hasPermEverywhere(r, permCostCenters) || h.hasPermEverywhere(r, "system.manage_roles")
	}
	return h.hasPermEverywhere(r, permDirectoryAdmin)
}

// mayAddMaster: darf die Person Einträge dieser Art anlegen (Auswahlfeld, Menüband)?
func (h *Handler) mayAddMaster(r *http.Request, k masterdata.Kind) bool {
	if k == masterdata.CostCenter {
		return h.canManageCostCenters(r)
	}
	return h.hasPerm(r, "directory.edit")
}

// MasterDataPageData: Seite Stammdaten zusammenführen.
type MasterDataPageData struct {
	BaseData
	Art           string // partner | kostenstelle
	Kinds         []masterKindTab
	Groups        []masterdata.Group
	Entries       []masterdata.Entry
	From, To      string
	Preview       *masterdata.Preview
	PreviewErr    string
	FillLabels    []string // ergänzte Felder des behaltenen Eintrags (Anzeigenamen)
	Log           []masterdata.LogEntry
	Message, Fail string
}

type masterKindTab struct {
	Key, Label, Href string
	On               bool
}

// MasterDataPage: GET /admin/stammdaten?art=partner|kostenstelle&von=&nach=
func (h *Handler) MasterDataPage(w http.ResponseWriter, r *http.Request) {
	h.masterDataPage(w, r, r.URL.Query(), "")
}

// masterDataPage zeichnet die Seite; fail (schon übersetzt) ersetzt das Kennzeichen „fehler“ –
// nach einem gescheiterten Zusammenführen steht so der echte Grund da.
func (h *Handler) masterDataPage(w http.ResponseWriter, r *http.Request, q url.Values, fail string) {
	var tabs []masterKindTab
	for _, k := range []masterdata.Kind{masterdata.Partner, masterdata.CostCenter} {
		if !h.mayMergeMaster(r, k) {
			continue
		}
		label := "Hersteller & Lieferanten"
		if k == masterdata.CostCenter {
			label = "Kostenstellen"
		}
		tabs = append(tabs, masterKindTab{Key: masterKindPath(k), Label: label, Href: "/admin/stammdaten?art=" + masterKindPath(k)})
	}
	if len(tabs) == 0 {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	art := tabs[0].Key
	for _, t := range tabs {
		if t.Key == q.Get("art") {
			art = t.Key
		}
	}
	for i := range tabs {
		tabs[i].On = tabs[i].Key == art
	}
	kind, _ := masterKindOf(art)
	ctx := r.Context()
	d := MasterDataPageData{BaseData: h.baseData(r, "masterdata", "Stammdaten zusammenführen", "Systemverwaltung"),
		Art: art, Kinds: tabs, From: uuidOrEmpty(q.Get("von")), To: uuidOrEmpty(q.Get("nach")),
		Message: masterNote(q.Get("ok")), Fail: masterNote(q.Get("fehler"))}
	if fail != "" {
		d.Fail = fail
	}
	var err error
	if d.Groups, err = masterdata.Suggestions(ctx, h.db, kind, 50); err != nil {
		log.Error().Err(err).Msg("Stammdaten: Vorschläge")
		d.Fail = tr(d.Lang, "Die Vorschläge ließen sich nicht laden.")
	}
	if d.Entries, err = masterdata.Entries(ctx, h.db, kind); err != nil {
		log.Error().Err(err).Msg("Stammdaten: Einträge")
	}
	if d.From != "" && d.To != "" {
		if d.Preview, err = masterdata.PreviewPool(ctx, h.db, kind, d.From, d.To); err != nil {
			d.PreviewErr = masterErrText(r, err)
		} else {
			for _, f := range d.Preview.Fill {
				d.FillLabels = append(d.FillLabels, tr(d.Lang, masterdata.FieldLabel(f)))
			}
		}
	}
	if logs, err := masterdata.Log(ctx, h.db, 100); err == nil {
		for _, l := range logs {
			if l.Kind == string(kind) {
				d.Log = append(d.Log, l)
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	h.render(w, "masterdata", d)
}

// masterNote: nur feste Kennzeichen aus der Adresse – nie freier Text.
func masterNote(s string) string {
	switch s {
	case "merged":
		return "Zusammengeführt. Alle Verweise zeigen jetzt auf den behaltenen Eintrag."
	case "confirm":
		return "Bitte die Vorschau bestätigen und einen Grund eintragen."
	case "failed":
		return "Nicht zusammengeführt."
	}
	return ""
}

func uuidOrEmpty(s string) string {
	u, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return u.String()
}

// masterErrText: verständlicher Text zu einem Fehler des Kerns (Datenbanktexte nie im Wortlaut).
func masterErrText(r *http.Request, err error) string {
	for _, known := range []error{masterdata.ErrSame, masterdata.ErrNotFound, masterdata.ErrMerged, masterdata.ErrNameMissing,
		masterdata.ErrNumberMissing, masterdata.ErrTooLong, masterdata.ErrInactive, masterdata.ErrPlaceholder} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if errors.Is(err, masterdata.ErrBlocked) {
		return err.Error() // trägt die Gründe aus der Vorschau
	}
	return database.UserError(err).Error()
}

// MasterDataMerge: POST /admin/stammdaten/{art}/zusammenfuehren (von, nach, grund, bestaetigt).
func (h *Handler) MasterDataMerge(w http.ResponseWriter, r *http.Request) {
	kind, ok := masterKindOf(chi.URLParam(r, "art"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !h.mayMergeMaster(r, kind) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	from, to := uuidOrEmpty(r.FormValue("von")), uuidOrEmpty(r.FormValue("nach"))
	reason := strings.TrimSpace(r.FormValue("grund"))
	back := url.Values{"art": {masterKindPath(kind)}}
	if from != "" && to != "" {
		back.Set("von", from)
		back.Set("nach", to)
	}
	if reason == "" || r.FormValue("bestaetigt") != "1" || len([]rune(reason)) > 500 {
		back.Set("fehler", "confirm")
		http.Redirect(w, r, "/admin/stammdaten?"+back.Encode(), http.StatusSeeOther)
		return
	}
	u := getUser(r)
	if _, err := masterdata.Merge(r.Context(), h.db, kind, from, to, reason, u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName)); err != nil {
		if !errors.Is(err, masterdata.ErrBlocked) && !errors.Is(err, masterdata.ErrMerged) && !errors.Is(err, masterdata.ErrSame) &&
			!errors.Is(err, masterdata.ErrNotFound) {
			log.Error().Err(err).Msg("Stammdaten zusammenführen")
		}
		// Seite direkt mit dem Grund zeigen (freier Text gehört nicht in die Adresse)
		h.masterDataPage(w, r, back, tr(h.requestLang(r), "Nicht zusammengeführt:")+" "+tr(h.requestLang(r), masterErrText(r, err)))
		return
	}
	http.Redirect(w, r, "/admin/stammdaten?"+url.Values{"art": {masterKindPath(kind)}, "ok": {"merged"}}.Encode(), http.StatusSeeOther)
}

// MasterDataAdd: POST /stammdaten/neu/{art} – aus Auswahlfeld oder Menüband (pdh-masterdata.js).
// Antwort JSON {id, label, kind, existing}; Fehler als Text mit Status (pdhErrText).
func (h *Handler) MasterDataAdd(w http.ResponseWriter, r *http.Request) {
	kind, ok := masterKindOf(chi.URLParam(r, "art"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !h.mayAddMaster(r, kind) {
		http.Error(w, tr(h.requestLang(r), "Dafür fehlt das Recht."), http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	u := getUser(r)
	var (
		res *masterdata.Added
		err error
	)
	if kind == masterdata.CostCenter {
		res, err = masterdata.AddCostCenter(r.Context(), h.db, r.FormValue("number"), r.FormValue("name"), u.ID)
	} else {
		res, err = masterdata.AddPartner(r.Context(), h.db, r.FormValue("name"), r.FormValue("kind"), u.ID)
	}
	if err != nil {
		status := http.StatusBadRequest
		if !isMasterInputErr(err) {
			log.Error().Err(err).Msg("Stammdaten anlegen")
			status = http.StatusConflict
		}
		http.Error(w, tr(h.requestLang(r), masterErrText(r, err)), status)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func isMasterInputErr(err error) bool {
	for _, e := range []error{masterdata.ErrNameMissing, masterdata.ErrNumberMissing, masterdata.ErrTooLong, masterdata.ErrInactive,
		masterdata.ErrPlaceholder} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

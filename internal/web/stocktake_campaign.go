package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/inventory"
)

// Gesamtinventur (0.82.196): eine Klammer um mehrere Inventuren – ein Teil je Abteilung.
//
//	GET  /inventory/campaigns                         Übersicht und „Neue Gesamtinventur“
//	POST /inventory/campaigns                         anlegen (inventory.review überall)
//	GET  /inventory/campaigns/{id}                    Seite der Gesamtinventur mit ihren Teilen
//	GET  /inventory/campaigns/{id}/print              Gesamtprotokoll (festgeschrieben, mit Prüfsumme)
//	POST /inventory/campaigns/{id}/settings           Wertgrenze und Anteil (nur vor der Ziehung)
//	POST /inventory/campaigns/{id}/finish             beenden mit nächstem Termin
//	POST /inventory/campaigns/part/{pid}/start        Teil starten (Zählen wie bisher: inventory.book an den Orten)
//	POST /inventory/campaigns/part/{pid}/submit       abgeben (zieht die Stichprobe)
//	POST /inventory/campaigns/part/{pid}/skip         mit Begründung auslassen
//	POST /inventory/campaigns/part/{pid}/reopen       Ausgelassenes wieder aufnehmen
//	POST /inventory/campaigns/part/{pid}/return       an die Abteilung zurückgeben
//	GET  /inventory/campaigns/part/{pid}/review       Prüfseite (blind)
//	POST /inventory/campaigns/part/{pid}/review       Prüfmenge speichern
//	POST /inventory/campaigns/part/{pid}/sample       Position von Hand zur Stichprobe nehmen
//
// Regeln stehen im Kern (inventory/campaign*.go); hier nur Rechte und Anzeige. Anlegen, Einstellen
// und Beenden verlangen inventory.review überall, Prüfen, Auslassen und Zurückgeben in der Abteilung
// des Teils. Zählen, Starten und Abgeben verlangen inventory.book an den Orten des Teils.

const permReview = "inventory.review"

// campaignPartView: ein Teil mit dem, was die Person damit darf.
type campaignPartView struct {
	*inventory.CampaignPart
	StatusLabel                             string
	Started, Submitted                      string
	CanStart, CanSubmit, CanSkip, CanReopen bool
	CanReview, CanReturn                    bool
	SampleText                              string
	DeptShown                               string
}

type campaignEventView struct {
	Label, User, Reason, At string
}

// CampaignPageData: eine Seite der Gesamtinventur (Modus list | detail | review).
type CampaignPageData struct {
	BaseData
	Mode           string
	Message, Error string
	Campaigns      []*inventory.Campaign
	Campaign       *inventory.Campaign
	Parts          []campaignPartView
	Events         []campaignEventView
	CanManage      bool // anlegen, einstellen, beenden
	Editable       bool // Einstellungen noch änderbar (nichts gezogen)
	CanFinish      bool
	StichtagText   string
	NextDueText    string
	Part           *campaignPartView
	Rows           []inventory.ReviewRow
	Candidates     []inventory.ReviewCandidate
	Search         string
	NewSince       int // Positionen, die seit der Ziehung dazukamen
	Today          string
	DefaultNext    string
}

func (d CampaignPageData) Language() string { return d.Lang }

// CampaignPrintData: das Gesamtprotokoll.
type CampaignPrintData struct {
	Print   printView
	Lang    string
	C       *inventory.Campaign
	R       *inventory.CampaignReport
	SHA     string
	Valid   bool
	Printed string
}

func (d CampaignPrintData) Language() string { return d.Lang }

var campaignPartLabels = map[string]string{
	inventory.PartPlanned: "Geplant", inventory.PartCounting: "Wird gezählt", inventory.PartSubmitted: "Abgegeben, wird geprüft",
	inventory.PartBooked: "Gebucht", inventory.PartSkipped: "Ausgelassen",
}

var campaignEventLabels = map[string]string{
	"created": "Angelegt", "settings": "Einstellungen geändert", "part_started": "Teil gestartet", "part_skipped": "Teil ausgelassen",
	"part_reopened": "Teil wieder aufgenommen", "submit": "Abgegeben", "submit_unconfirmed": "Abgegeben ohne alle Bestätigungen",
	"sample_drawn": "Stichprobe gezogen", "sample_added": "Position zur Stichprobe genommen", "review_saved": "Prüfmenge erfasst",
	"review_applied": "Prüfmenge beim Buchen übernommen", "part_returned": "An die Abteilung zurückgegeben", "part_booked": "Teil gebucht",
	"part_cancelled": "Inventur abgebrochen", "part_reversed": "Inventur storniert", "finished": "Beendet", "reminded": "Erinnerung gesendet",
	"after_finish": "Nachtrag nach dem Beenden",
}

// campaignViewOK: Einsicht – wer zählt, prüft oder auditiert, kein Terminal.
func (h *Handler) campaignViewOK(w http.ResponseWriter, r *http.Request) bool {
	if h.hasPerm(r, permReview) {
		return !getUser(r).IsSystemUser || h.deny(w, r)
	}
	return h.stocktakeViewOK(w, r)
}

func (h *Handler) deny(w http.ResponseWriter, r *http.Request) bool {
	http.Error(w, tr(h.requestLang(r), "Eine Inventur gibt es am Terminal nicht."), http.StatusForbidden)
	return false
}

func (h *Handler) campaignManage(r *http.Request) bool {
	return !getUser(r).IsSystemUser && h.hasPermEverywhere(r, permReview)
}

// campaignReviewIn: darf die Person in der Abteilung des Teils prüfen? Teil ohne Abteilung: nur mit Recht überall.
func (h *Handler) campaignReviewIn(r *http.Request, p *inventory.CampaignPart) bool {
	if getUser(r).IsSystemUser || !h.hasPerm(r, permReview) {
		return false
	}
	if p.DepartmentID == nil {
		return h.hasPermEverywhere(r, permReview)
	}
	return h.hasPermIn(r, permReview, []string{*p.DepartmentID})
}

// campaignCountAllowed: Zählen, Starten und Abgeben wie bei der Inventur: inventory.book an allen Orten.
func (h *Handler) campaignCountAllowed(r *http.Request, p *inventory.CampaignPart) bool {
	ids, err := h.inv.Campaigns().PartNodeIDs(r.Context(), p.ID)
	if err != nil {
		return false
	}
	code, _ := h.InventoryStocktakeAllowed(r, ids)
	return code == 0
}

func (h *Handler) campaignText(r *http.Request, err error) string {
	var se *inventory.StocktakeError
	if errors.As(err, &se) {
		return h.stocktakeText(r, se.Msg)
	}
	if t := triggerError(err); t != err {
		return upperFirst(t.Error())
	}
	componentLog("lager").Error().Err(err).Msg("gesamtinventur")
	return tr(h.requestLang(r), "Das hat nicht geklappt. Bitte erneut versuchen.")
}

func (h *Handler) campaignBack(w http.ResponseWriter, r *http.Request, to, ok string, err error) {
	v := url.Values{}
	if err != nil {
		v.Set("err", h.campaignText(r, err))
	} else if ok != "" {
		v.Set("msg", tr(h.requestLang(r), ok))
	}
	sep := "?"
	if strings.Contains(to, "?") {
		sep = "&"
	}
	if len(v) > 0 {
		to += sep + v.Encode()
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func campaignDay(t time.Time) string { return t.Format("02.01.2006") }

// CampaignListPage: GET /inventory/campaigns
func (h *Handler) CampaignListPage(w http.ResponseWriter, r *http.Request) {
	if !h.campaignViewOK(w, r) {
		return
	}
	list, err := h.inv.Campaigns().ListCampaigns(r.Context())
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("gesamtinventuren laden")
		http.Error(w, tr(h.requestLang(r), "Die Gesamtinventuren konnten nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	d := CampaignPageData{BaseData: h.baseData(r, "inventory-stocktake", "Gesamtinventur", "Material"), Mode: "list",
		Message: q.Get("msg"), Error: q.Get("err"), Campaigns: list, CanManage: h.campaignManage(r)}
	d.Today = time.Now().In(workLocation).Format("2006-01-02")
	h.render(w, "inventory_campaign", d)
}

// CampaignCreateWeb: POST /inventory/campaigns
func (h *Handler) CampaignCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.campaignManage(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung für die Gesamtinventur."), http.StatusForbidden)
		return
	}
	day, derr := time.ParseInLocation("2006-01-02", r.FormValue("stichtag"), workLocation)
	threshold, e1 := parseDecimal(r.FormValue("threshold"))
	pct, e2 := parseDecimal(r.FormValue("pct"))
	if derr != nil || e1 != nil || e2 != nil {
		h.campaignBack(w, r, "/inventory/campaigns", "", campaignBad("Bitte Stichtag, Wertgrenze und Anteil ausfüllen."))
		return
	}
	c, err := h.inv.Campaigns().CreateCampaign(r.Context(), r.FormValue("title"), day, threshold, pct, getUser(r).ID)
	if err != nil {
		h.campaignBack(w, r, "/inventory/campaigns", "", err)
		return
	}
	http.Redirect(w, r, "/inventory/campaigns/"+c.ID, http.StatusSeeOther)
}

// parseDecimal: Zahl mit Komma oder Punkt; leer = 0.
func parseDecimal(s string) (float64, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	if s == "" {
		return 0, nil
	}
	return strconv.ParseFloat(s, 64)
}

func (h *Handler) campaignPartViews(r *http.Request, c *inventory.Campaign, parts []*inventory.CampaignPart) []campaignPartView {
	lang := h.requestLang(r)
	open := c.Status == "open"
	out := make([]campaignPartView, 0, len(parts))
	for _, p := range parts {
		v := campaignPartView{CampaignPart: p, StatusLabel: tr(lang, campaignPartLabels[p.Status])}
		v.DeptShown = p.DeptName
		if p.DepartmentID == nil {
			v.DeptShown = tr(lang, "Ohne Abteilung")
		}
		if p.SubmittedAt != nil {
			v.Submitted = p.SubmittedAt.In(workLocation).Format(stocktakeTime)
		}
		if p.Drawn && h.campaignPartVisible(r, p.ID) {
			v.SampleText = tr(lang, "%d von %d Positionen geprüft", p.SampleDone, p.DrawN)
		}
		if open {
			count := h.campaignCountAllowed(r, p)
			rev := h.campaignReviewIn(r, p)
			v.CanStart = p.Status == inventory.PartPlanned && count
			v.CanSubmit = p.Status == inventory.PartCounting && count
			v.CanSkip = p.Status == inventory.PartPlanned && rev
			v.CanReopen = p.Status == inventory.PartSkipped && rev
			v.CanReview = p.Status == inventory.PartSubmitted && rev
			v.CanReturn = p.Status == inventory.PartSubmitted && rev
		}
		out = append(out, v)
	}
	return out
}

// CampaignPage: GET /inventory/campaigns/{id}
func (h *Handler) CampaignPage(w http.ResponseWriter, r *http.Request) {
	if !h.campaignViewOK(w, r) {
		return
	}
	ctx, id := r.Context(), strings.ToLower(chi.URLParam(r, "id"))
	repo := h.inv.Campaigns()
	c, err := repo.GetCampaign(ctx, id)
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Die Gesamtinventur gibt es nicht."), http.StatusNotFound)
		return
	}
	parts, err := repo.CampaignParts(ctx, id)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("gesamtinventur laden")
		http.Error(w, tr(h.requestLang(r), "Die Gesamtinventur konnte nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	d := CampaignPageData{BaseData: h.baseData(r, "inventory-stocktake", "Gesamtinventur "+c.Number, "Material"), Mode: "detail",
		Message: q.Get("msg"), Error: q.Get("err"), Campaign: c, CanManage: h.campaignManage(r) && c.Status == "open"}
	d.Parts = h.campaignPartViews(r, c, parts)
	d.Editable = true
	for _, p := range parts {
		if p.Drawn || p.Status == inventory.PartSubmitted || p.Status == inventory.PartBooked {
			d.Editable = false
		}
	}
	d.Editable = d.Editable && c.Status == "open"
	d.CanFinish = d.CanManage
	d.StichtagText = campaignDay(c.Stichtag)
	if c.NextDue != nil {
		d.NextDueText = campaignDay(*c.NextDue)
	}
	d.DefaultNext = c.Stichtag.AddDate(1, 0, 0).Format("2006-01-02")
	if evs, err := repo.CampaignEvents(ctx, id); err == nil {
		lang := d.Lang
		for _, e := range evs {
			label := campaignEventLabels[e.Kind]
			if label == "" {
				label = e.Kind
			}
			d.Events = append(d.Events, campaignEventView{Label: tr(lang, label), User: e.UserName, Reason: e.Reason, At: e.At.In(workLocation).Format(stocktakeTime)})
		}
	}
	h.render(w, "inventory_campaign", d)
}

// CampaignSettingsWeb: POST /inventory/campaigns/{id}/settings
func (h *Handler) CampaignSettingsWeb(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	back := "/inventory/campaigns/" + id
	if !h.campaignManage(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung für die Gesamtinventur."), http.StatusForbidden)
		return
	}
	threshold, e1 := parseDecimal(r.FormValue("threshold"))
	pct, e2 := parseDecimal(r.FormValue("pct"))
	if e1 != nil || e2 != nil {
		h.campaignBack(w, r, back, "", campaignBad("Bitte Wertgrenze und Anteil als Zahl eingeben."))
		return
	}
	err := h.inv.Campaigns().UpdateCampaignSettings(r.Context(), id, threshold, pct, getUser(r).ID)
	h.campaignBack(w, r, back, "Einstellungen gespeichert.", err)
}

// CampaignFinishWeb: POST /inventory/campaigns/{id}/finish
func (h *Handler) CampaignFinishWeb(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(chi.URLParam(r, "id"))
	back := "/inventory/campaigns/" + id
	if !h.campaignManage(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung für die Gesamtinventur."), http.StatusForbidden)
		return
	}
	next, err := time.ParseInLocation("2006-01-02", r.FormValue("next_due"), workLocation)
	if err != nil {
		h.campaignBack(w, r, back, "", campaignBad("Bitte den nächsten Termin angeben."))
		return
	}
	days, err := strconv.Atoi(strings.TrimSpace(r.FormValue("remind_days")))
	if err != nil {
		days = 30
	}
	_, err = h.inv.Campaigns().FinishCampaign(r.Context(), id, getUser(r).ID, next, days)
	if err == nil {
		http.Redirect(w, r, "/inventory/campaigns/"+id+"/print", http.StatusSeeOther)
		return
	}
	h.campaignBack(w, r, back, "", err)
}

// partFor: Teil laden, Antwort 404 bei Fehler.
func (h *Handler) campaignPartFor(w http.ResponseWriter, r *http.Request) (*inventory.CampaignPart, bool) {
	p, err := h.inv.Campaigns().GetCampaignPart(r.Context(), strings.ToLower(chi.URLParam(r, "pid")))
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Den Teil der Gesamtinventur gibt es nicht."), http.StatusNotFound)
		return nil, false
	}
	return p, true
}

func campaignPartBack(p *inventory.CampaignPart) string {
	return "/inventory/campaigns/" + p.CampaignID
}

// CampaignPartStartWeb: POST …/part/{pid}/start – Zählliste des Teils anlegen.
func (h *Handler) CampaignPartStartWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.campaignPartFor(w, r)
	if !ok {
		return
	}
	if getUser(r).IsSystemUser {
		h.deny(w, r)
		return
	}
	check := func(nodes []string, _ *string) error {
		return inventory.StocktakeDenied(h.InventoryStocktakeAllowed(r, nodes))
	}
	sid, err := h.inv.Campaigns().StartCampaignPart(r.Context(), p.ID, getUser(r).ID, strings.TrimSpace(r.FormValue("reason")), check)
	if err != nil {
		h.campaignBack(w, r, campaignPartBack(p), "", err)
		return
	}
	http.Redirect(w, r, "/inventory/stocktake/"+sid, http.StatusSeeOther)
}

// CampaignPartSubmitWeb: POST …/part/{pid}/submit
func (h *Handler) CampaignPartSubmitWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.campaignPartFor(w, r)
	if !ok {
		return
	}
	if getUser(r).IsSystemUser || !h.campaignCountAllowed(r, p) {
		http.Error(w, tr(h.requestLang(r), stocktakeNoBookText), http.StatusForbidden)
		return
	}
	err := h.inv.Campaigns().SubmitCampaignPart(r.Context(), p.ID, getUser(r).ID, strings.TrimSpace(r.FormValue("reason")))
	h.campaignBack(w, r, campaignPartBack(p), "Der Teil ist abgegeben. Jetzt prüft ein anderer die Stichprobe.", err)
}

const stocktakeNoBookText = "Dir fehlt das Recht zum Buchen an den Lagerorten dieses Teils."

// campaignReviewAct: gemeinsame Rechteprüfung für Auslassen, Wiederaufnehmen und Zurückgeben.
func (h *Handler) campaignReviewAct(w http.ResponseWriter, r *http.Request, do func(ctx context.Context, p *inventory.CampaignPart, user, reason string) error, ok string) {
	p, found := h.campaignPartFor(w, r)
	if !found {
		return
	}
	if !h.campaignReviewIn(r, p) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht zum Prüfen in dieser Abteilung."), http.StatusForbidden)
		return
	}
	err := do(r.Context(), p, getUser(r).ID, strings.TrimSpace(r.FormValue("reason")))
	h.campaignBack(w, r, campaignPartBack(p), ok, err)
}

func (h *Handler) CampaignPartSkipWeb(w http.ResponseWriter, r *http.Request) {
	h.campaignReviewAct(w, r, func(ctx context.Context, p *inventory.CampaignPart, u, reason string) error {
		return h.inv.Campaigns().SkipCampaignPart(ctx, p.ID, u, reason)
	}, "Der Teil ist ausgelassen.")
}

func (h *Handler) CampaignPartReopenWeb(w http.ResponseWriter, r *http.Request) {
	h.campaignReviewAct(w, r, func(ctx context.Context, p *inventory.CampaignPart, u, _ string) error {
		return h.inv.Campaigns().ReopenCampaignPart(ctx, p.ID, u)
	}, "Der Teil ist wieder aufgenommen.")
}

func (h *Handler) CampaignPartReturnWeb(w http.ResponseWriter, r *http.Request) {
	h.campaignReviewAct(w, r, func(ctx context.Context, p *inventory.CampaignPart, u, reason string) error {
		return h.inv.Campaigns().ReturnCampaignPart(ctx, p.ID, u, reason)
	}, "Der Teil ist an die Abteilung zurückgegeben.")
}

// CampaignReviewPage: GET …/part/{pid}/review – blind: weder Soll noch die gezählte Menge.
func (h *Handler) CampaignReviewPage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.campaignPartFor(w, r)
	if !ok {
		return
	}
	if !h.campaignReviewIn(r, p) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht zum Prüfen in dieser Abteilung."), http.StatusForbidden)
		return
	}
	ctx, repo := r.Context(), h.inv.Campaigns()
	c, err := repo.GetCampaign(ctx, p.CampaignID)
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Die Gesamtinventur gibt es nicht."), http.StatusNotFound)
		return
	}
	rows, err := repo.ReviewList(ctx, p.ID, getUser(r).ID)
	if err != nil {
		h.campaignBack(w, r, campaignPartBack(p), "", err)
		return
	}
	q := r.URL.Query()
	d := CampaignPageData{BaseData: h.baseData(r, "inventory-stocktake", "Stichprobe prüfen", "Material"), Mode: "review",
		Message: q.Get("msg"), Error: q.Get("err"), Campaign: c, Rows: rows, Search: strings.TrimSpace(q.Get("suche"))}
	pv := h.campaignPartViews(r, c, []*inventory.CampaignPart{p})
	d.Part = &pv[0]
	d.NewSince, _ = repo.NewSinceDraw(ctx, p.ID)
	if d.Search != "" {
		d.Candidates, _ = repo.ReviewCandidates(ctx, p.ID, d.Search)
	}
	h.render(w, "inventory_campaign", d)
}

// CampaignReviewSaveWeb: POST …/part/{pid}/review – eine Prüfmenge speichern.
func (h *Handler) CampaignReviewSaveWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.campaignPartFor(w, r)
	if !ok {
		return
	}
	if !h.campaignReviewIn(r, p) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht zum Prüfen in dieser Abteilung."), http.StatusForbidden)
		return
	}
	back := "/inventory/campaigns/part/" + p.ID + "/review"
	sid := strings.ToLower(strings.TrimSpace(r.FormValue("sample")))
	qty, err := parseDecimal(r.FormValue("qty"))
	if err != nil || strings.TrimSpace(r.FormValue("qty")) == "" || !isUUIDString(sid) {
		h.campaignBack(w, r, back, "", campaignBad("Bitte die gezählte Menge eingeben."))
		return
	}
	// die Position muss zu diesem Teil gehören
	var own bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM inventory_campaign_samples WHERE id = $1::uuid AND part_id = $2::uuid)`, sid, p.ID).Scan(&own); err != nil || !own {
		http.Error(w, tr(h.requestLang(r), "Die Position gehört nicht zu diesem Teil."), http.StatusNotFound)
		return
	}
	err = h.inv.Campaigns().SaveReview(r.Context(), sid, qty, getUser(r).ID)
	h.campaignBack(w, r, back, "Gespeichert.", err)
}

// CampaignSampleAddWeb: POST …/part/{pid}/sample – eine Position von Hand zur Stichprobe nehmen.
func (h *Handler) CampaignSampleAddWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.campaignPartFor(w, r)
	if !ok {
		return
	}
	if !h.campaignReviewIn(r, p) {
		http.Error(w, tr(h.requestLang(r), "Dir fehlt das Recht zum Prüfen in dieser Abteilung."), http.StatusForbidden)
		return
	}
	back := "/inventory/campaigns/part/" + p.ID + "/review"
	item := strings.ToLower(strings.TrimSpace(r.FormValue("item")))
	if !isUUIDString(item) {
		h.campaignBack(w, r, back, "", campaignBad("Bitte eine Position wählen."))
		return
	}
	err := h.inv.Campaigns().AddManualSample(r.Context(), p.ID, item, getUser(r).ID)
	h.campaignBack(w, r, back, "Die Position ist in der Stichprobe.", err)
}

// CampaignPrintPage: GET /inventory/campaigns/{id}/print – das festgeschriebene Gesamtprotokoll.
func (h *Handler) CampaignPrintPage(w http.ResponseWriter, r *http.Request) {
	if !h.campaignViewOK(w, r) {
		return
	}
	id := strings.ToLower(chi.URLParam(r, "id"))
	repo := h.inv.Campaigns()
	c, err := repo.GetCampaign(r.Context(), id)
	if err != nil {
		http.Error(w, tr(h.requestLang(r), "Die Gesamtinventur gibt es nicht."), http.StatusNotFound)
		return
	}
	if c.Status != "finished" {
		http.Error(w, tr(h.requestLang(r), "Das Gesamtprotokoll gibt es erst, wenn die Gesamtinventur beendet ist."), http.StatusConflict)
		return
	}
	rep, sha, valid, err := repo.StoredCampaignReport(r.Context(), id)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("gesamtprotokoll laden")
		http.Error(w, tr(h.requestLang(r), "Das Gesamtprotokoll konnte nicht geladen werden. Bitte erneut versuchen."), http.StatusInternalServerError)
		return
	}
	for i := range rep.Parts {
		if !h.campaignPartVisible(r, rep.Parts[i].PartID) {
			hideReportPart(&rep.Parts[i])
		}
	}
	d := CampaignPrintData{Print: h.orientedPrintView(r), Lang: h.requestLang(r), C: c, R: rep, SHA: sha, Valid: valid, Printed: time.Now().In(workLocation).Format(stocktakeTime)}
	h.renderPlain(w, "inventory_campaign_print", "campaign-print", d)
}

// StartCampaignReminders: täglich prüfen, ob eine Gesamtinventur fällig wird (Erinnerung genau einmal). Nur am aktiven
// Server, ruht in der Wartung.
func (h *Handler) StartCampaignReminders(ctx context.Context) {
	if h.db == nil || h.inv == nil {
		return
	}
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		if !h.maintSkip("gesamtinventur-erinnerung") { // gleich beim Start einmal, nicht erst nach 6 Stunden
			run, cancel := context.WithTimeout(context.Background(), time.Minute)
			h.campaignRemind(run)
			cancel()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if h.maintSkip("gesamtinventur-erinnerung") {
					continue
				}
				run, cancel := context.WithTimeout(context.Background(), time.Minute)
				h.campaignRemind(run)
				cancel()
			}
		}
	}()
}

// campaignRemind: fällige Erinnerungen an alle mit inventory.review senden und als erledigt vermerken.
func (h *Handler) campaignRemind(ctx context.Context) {
	repo := h.inv.Campaigns()
	due, err := repo.DueCampaignReminders(ctx)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("gesamtinventur: erinnerungen")
		return
	}
	for _, c := range due {
		first, err := repo.MarkCampaignReminded(ctx, c.ID)
		if err != nil || !first {
			continue
		}
		when := ""
		if c.NextDue != nil {
			when = campaignDay(*c.NextDue)
		}
		if h.campaignNotify(ctx, fmt.Sprintf("Die nächste Gesamtinventur ist am %s fällig (letzte: %s). Lege sie unter Material › Inventur › Gesamtinventur an.", when, c.Number)) == 0 { // niemand erreicht: später noch einmal versuchen
			_ = repo.UnmarkCampaignReminded(ctx, c.ID)
		}
	}
}

// campaignBad: Eingabefehler mit Text für die Person (400).
func campaignBad(msg string) error {
	return &inventory.StocktakeError{Status: http.StatusBadRequest, Msg: msg}
}

// stocktakeBlind: ist die Zählliste für diese Person blind? Solange der Teil einer Gesamtinventur abgegeben ist,
// sieht niemand, der nicht selbst gezählt hat und in der Abteilung des Teils prüfen darf, Soll, Ist und Differenz
// (die Prüfung zählt blind). Ein Lesefehler gilt als blind (im Zweifel nichts zeigen).
func (h *Handler) stocktakeBlind(r *http.Request, sessionID string) bool {
	if h.inv == nil {
		return false
	}
	p, err := h.inv.Campaigns().BlindPartOf(r.Context(), sessionID, getUser(r).ID)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("gesamtinventur: blindheit prüfen")
		return true
	}
	return p != nil && h.campaignReviewIn(r, p)
}

// blindStocktakeView nimmt aus der Zählliste alles, was die Prüfung verraten würde.
func blindStocktakeView(v *stocktakeView) {
	v.Open, v.Counted, v.Diffs, v.Value = false, 0, 0, ""
	for gi := range v.Groups {
		g := &v.Groups[gi]
		g.Sum = ""
		for ri := range g.Rows {
			x := &g.Rows[ri]
			x.Expected, x.Counted, x.Reserved, x.Diff, x.DiffClass, x.Meta, x.Value, x.History, x.NoPart = "", "", "", "", "", "", "", nil, false
		}
	}
}

// campaignPartVisible: darf die Person die Orte des Teils (und damit Positionen, Mengen und Preise) sehen? An jedem Ort
// reicht Buchen, Einsehen der Lager-Nachweise oder Prüfen in dessen Abteilung.
func (h *Handler) campaignPartVisible(r *http.Request, partID string) bool {
	ids, err := h.inv.Campaigns().PartNodeIDs(r.Context(), partID)
	if err != nil {
		return false
	}
	depts, ok := h.recordDepartmentsBatch(r.Context(), "storage", ids)
	if !ok {
		return false
	}
	for _, id := range ids {
		d := depts[strings.ToLower(id)]
		if !h.hasPermIn(r, "inventory.book", d) && !h.hasPermIn(r, "inventory.audit", d) && !h.hasPermIn(r, permReview, d) {
			return false
		}
	}
	return true
}

// hideReportPart lässt von einem Teil nur Kopfzeile und Stand übrig.
func hideReportPart(p *inventory.ReportPart) {
	p.Hidden = true
	p.Samples, p.Items, p.Uncounted, p.NewNodes = nil, nil, nil, nil
	p.Positions, p.Diffs, p.DiffValue, p.StichtagValue, p.NoProof, p.OldDraws = 0, 0, 0, 0, 0, 0
}

// campaignNotify schickt die Nachricht an alle mit dem Recht „Gesamtinventur“ in allen Abteilungen (Administratoren
// eingeschlossen) und liefert, wie viele sie erreicht hat.
func (h *Handler) campaignNotify(ctx context.Context, body string) int {
	cands := h.usersWithPerm(ctx, permReview, "")
	roles := map[string]string{}
	if rows, err := h.db.Query(ctx, `SELECT id::text, role FROM users WHERE id = ANY($1::uuid[])`, cands); err == nil {
		for rows.Next() {
			var id, role string
			if rows.Scan(&id, &role) == nil {
				roles[id] = role
			}
		}
		rows.Close()
	}
	var to []string
	for _, id := range cands {
		if h.rbac != nil {
			if all, _ := h.rbac.Scope(id, roles[id], permReview); !all && roles[id] != "admin" {
				continue
			}
		}
		to = append(to, id)
	}
	sent := 0
	for _, uid := range uniqueStrings(to) {
		conv, err := h.chatEnsureDirect(ctx, pdhSystemUserID, uid)
		if err == nil {
			err = h.chatPost(ctx, conv, pdhSystemUserID, body)
		}
		if err != nil {
			componentLog("benachrichtigung").Error().Err(err).Str("user", uid).Msg("gesamtinventur: erinnerung nicht zugestellt")
			continue
		}
		sent++
	}
	if sent > 0 {
		h.mailSystemNotify(ctx, to, body)
	}
	return sent
}

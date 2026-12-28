package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	recorigin "pdh/internal/core/origin"
)

// Angemeldet scannen (Entwurf 2026-12-21-anlagen-scan-design, Teil C, 0.82.309).
//
//	Widget „Scannen“ (GET /scan?code=) → /a/<anlage>?scan=1 → über den Befund der Anlage legt sich die Auswahl:
//	  offene Störungen und Tickets (samt Unteranlagen), je Vorgang „Kommentar“ und „Fertigmelden“, dazu „Neu“.
//
// Gehandelt wird immer über die Sitzung der Person, nie über den Code: ?scan=1 steuert nur die Anzeige.
//   - Kommentar: die vorhandene Route POST /work/{art}/{id}/feed (art=comment) – Recht und Sicht prüft sie selbst.
//   - Fertigmelden: der Abschluss-Assistent (pdhComplete) mit derselben strengeren Regel wie nach dem QR-Sprung
//     (scanMayFinish): nur Instandhaltung und Anlagenverantwortliche mit dem Recht zum Abschließen.
//   - Neu: der normale Neu-anlegen-Assistent mit vorbelegter Anlage (Knöpfe der Seite) oder die kurzen Easy-Schritte
//     im eigenen Namen (POST /a/<anlage>/report; Ersteller ist die Person).

// scanOpenMax: offene Vorgänge in der Auswahl.
const scanOpenMax = 20

// scanOpenItem: ein offener Vorgang in der Auswahl.
type scanOpenItem struct {
	Kind, ID, Title, TypeLabel, StatusLabel, StatusClass, Where string
	CanComment, CanFinish                                       bool
}

// scanView: Auswahl „Angemeldet scannen“ an der Anlagenseite.
type scanView struct {
	On           bool
	AssetID      string
	Items        []scanOpenItem
	NewFaultURL  string // Neu-anlegen-Assistent mit vorbelegter Anlage ("" = nicht anbietbar)
	NewTicketURL string
	ReportFault  bool // kurze Meldung im eigenen Namen möglich
	ReportTicket bool
}

// scanViewFor baut die Auswahl aus den (schon nach Recht und Abteilung gefilterten) Gruppen der Anlagenseite.
func (h *Handler) scanViewFor(r *http.Request, assetID string, groups []assetOpenGroup) scanView {
	if r.URL.Query().Get("scan") != "1" {
		return scanView{}
	}
	v := scanView{On: true, AssetID: assetID}
	for _, g := range groups {
		if g.Key != "fault" && g.Key != "ticket" {
			continue
		}
		if g.NewURL != "" {
			if g.Key == "fault" {
				v.NewFaultURL = g.NewURL
			} else {
				v.NewTicketURL = g.NewURL
			}
		}
		wk := workKinds[g.Key]
		cm := commentModules[wk.Module]
		for _, it := range g.Items {
			if len(v.Items) >= scanOpenMax {
				break
			}
			v.Items = append(v.Items, scanOpenItem{
				Kind: g.Key, ID: it.ID, Title: it.Title, TypeLabel: g.NewLabel, StatusLabel: it.StatusLabel, StatusClass: it.StatusClass, Where: it.Where,
				CanComment: cm.Add != nil && (cm.Write == nil || cm.Write(h, r, it.ID)),
				CanFinish:  h.scanMayFinish(r, completionKinds[g.Key], it.ID),
			})
		}
	}
	v.ReportFault, v.ReportTicket = h.scanMayReport(r, "fault", assetID), h.scanMayReport(r, "ticket", assetID)
	return v
}

// scanMayReport: darf die Person an dieser Anlage im eigenen Namen eine Störung (fault) oder ein Ticket melden?
// Wie der Neu-Knopf der Seite: Ansichts- oder Bearbeiten-Recht der Art, die Anlage liegt in der Abteilungssicht der
// Person und nicht im Bau; Betrachter und Systembenutzer melden so nicht.
func (h *Handler) scanMayReport(r *http.Request, kind, assetID string) bool {
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || u.IsSystemUser || u.Role.Base() == "viewer" {
		return false
	}
	ck, ok := copilotKindByKey(kind)
	if !ok || (kind != "fault" && kind != "ticket") {
		return false
	}
	ctx := r.Context()
	if ck.Perm != "" && !h.hasPermRec(r, ck.Perm, "infrastructure", assetID) &&
		!h.hasPermRec(r, strings.Replace(ck.Perm, ".view", ".edit", 1), "infrastructure", assetID) {
		return false
	}
	if s := h.requestScope(r); s != nil && !h.recordInScope(ctx, s, "infrastructure", assetID) {
		return false
	}
	return !h.recordLocked(ctx, u.ID, string(u.Role), "infrastructure", assetID)
}

// scanReportIn: Eingaben der kurzen Meldung im eigenen Namen (wie im Easy-Modus, ohne Name).
type scanReportIn struct {
	Type  string `json:"type"`  // fault | ticket
	Text  string `json:"text"`  // was ist zu melden
	Kind  string `json:"kind"`  // electrical | mechanical
	State string `json:"state"` // running | stopped
}

// AssetReportWeb: POST /a/{id}/report (JSON, hinter der Anmeldung) – legt Störung oder Ticket an der Anlage an.
// Ersteller ist die angemeldete Person; Recht, Abteilung und Bau-Sperre wie scanMayReport.
func (h *Handler) AssetReportWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	asset := strings.ToLower(chi.URLParam(r, "id"))
	fail := func(code int, msg string) { writeJSON(w, code, map[string]any{"success": false, "error": msg}) }
	u := getUser(r)
	if u == nil || u.ID == "" || !uuidInPathRe.MatchString(asset) || len(asset) != 36 || h.db == nil || h.faults == nil || h.tickets == nil {
		fail(http.StatusNotFound, "not available")
		return
	}
	if h.MaintLocked() {
		fail(http.StatusServiceUnavailable, "maintenance")
		return
	}
	var in scanReportIn
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
		fail(http.StatusBadRequest, "bad request")
		return
	}
	e := easyReportIn{Type: in.Type, Text: in.Text, Kind: in.Kind, State: in.State}
	if err := easyValidate(&e); err != nil || utf8.RuneCountInString(e.Text) < easyCommentMinLen {
		fail(http.StatusBadRequest, "text")
		return
	}
	if h.assetKindOf(ctx, asset) != "infra" || !h.scanMayReport(r, e.Type, asset) {
		fail(http.StatusForbidden, "forbidden")
		return
	}
	if !easyLimit.allow("scanrep:"+u.ID, 20, 10*time.Minute, time.Now()) {
		fail(http.StatusTooManyRequests, "too many")
		return
	}
	lang := h.requestLang(r)
	langName := "Deutsch"
	for _, l := range supportedLangs {
		if l.Code == lang {
			langName = l.Name
		}
	}
	german, translated := e.Text, false
	if h.faults != nil && lang != "de" { // deutscher Text braucht keine Übersetzung
		if de, terr := h.scanTranslate(ctx, e.Text); terr == nil && de != "" {
			german, translated = de, true
		}
	}
	title, desc := easyComposeFrom(e, german, langName, translated || lang == "de", "Gemeldet per QR-Code (angemeldet)")
	tags := []string{easyKindDE[e.Kind], easyStateDE[e.State]}
	recID, err := h.reportCreate(ctx, e.Type, e.State, title, desc, tags, asset, u.ID, recorigin.Web, "")
	if err != nil {
		componentLog("scan").Error().Err(err).Str("art", e.Type).Msg("meldung anlegen")
		fail(http.StatusInternalServerError, "save")
		return
	}
	componentLog("scan").Info().Str("art", e.Type).Str("id", recID).Str("anlage", asset).Msg("meldung im eigenen namen")
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "title": title, "id": recID})
}

// scanTranslate: Text ins Deutsche übersetzen (höchstens 25 s), wie die Easy-Meldung.
func (h *Handler) scanTranslate(ctx context.Context, text string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return h.faults.Translate(tctx, text)
}

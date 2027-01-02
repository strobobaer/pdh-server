package web

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/stockscope"
	"pdh/internal/core/storage"
	"pdh/pkg/database"
	"pdh/pkg/response"
)

// Lagerverwaltung → Bearbeiten (Name, Art, Lage im Baum) und Löschen eines
// Knotens (storage/structure.go). Antworten für htmx: Erfolg = 204 bzw. 200 mit
// Meldung (die Seite lädt neu), Fehler = 4xx mit Text für das Formular.

// setErrHead: der Satz einer Ablehnung in der Kopfzeile X-PDH-Error – für die Statusleiste, wenn die
// Antwort selbst ein HTML-Baustein ist (pdhErrText in pdh-app.js).
func setErrHead(w http.ResponseWriter, msg string) {
	w.Header().Set("X-PDH-Error", url.PathEscape(truncateRunes(msg, 300)))
}

// writePanel: einen htmx-Bereich erst in einen Puffer zeichnen. Scheitert die Vorlage, steht X-PDH-Error
// im Kopf, bevor etwas geschrieben ist (der Kopf geht mit dem ersten Byte hinaus), und statt des halben
// Bereichs kommt nur fallback(err). Sonst geht der Puffer unverändert hinaus.
func writePanel(w http.ResponseWriter, render func(io.Writer) error, fallback func(error) string) {
	var buf bytes.Buffer
	if err := render(&buf); err != nil {
		setErrHead(w, "Die Anzeige ist fehlgeschlagen.") // 200 mit Fehlertext im Bereich: die Seite erkennt es an der Kopfzeile
		_, _ = io.WriteString(w, fallback(err))
		return
	}
	_, _ = buf.WriteTo(w)
}

// refuseText: Ablehnung ohne htmx – Klartext, für fetch mit Accept: application/json als JSON.
func refuseText(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if strings.Contains(r.Header.Get("Accept"), "json") {
		response.Error(w, status, msg)
		return
	}
	http.Error(w, msg, status)
}

// storageFormError: Ablehnung an einem Lagerort. htmx bekommt den Baustein für das Meldungsfeld, alles
// andere (Taste „Löschen“ im Menüband) den Satz als Text.
func storageFormError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if r.Header.Get("HX-Request") != "true" {
		refuseText(w, r, status, msg)
		return
	}
	setErrHead(w, msg)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<span style="color:var(--red)"><i class="ti ti-alert-circle"></i> %s</span>`, esc(msg))
}

// storageErrText: Fehler aus dem Lager für die Anzeige – ohne den Namen eines Orts, den die Person
// nicht sieht (laufende Inventur), und ohne das Innenleben der Datenbank.
func (h *Handler) storageErrText(r *http.Request, err error) string {
	var open *storage.StocktakeOpenError
	if errors.As(err, &open) {
		return h.storage.HideStocktakeNode(r.Context(), open, h.storageSight(r)).Error()
	}
	return h.errText(r, err)
}

// errText: Fehler für die Anzeige – großer Anfang, nie der Wortlaut der Datenbank (database.UserError).
func (h *Handler) errText(r *http.Request, err error) string {
	return upperFirst(tr(h.requestLang(r), database.UserError(err).Error()))
}

// storageSight: was die Person im Lager sieht; nicht lesbar = nichts (dann stehen neutrale Texte da).
func (h *Handler) storageSight(r *http.Request) stockscope.Sight {
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen im lager laden")
		return stockscope.Sight{}
	}
	return sc
}

// storageStockText: „Nicht gelöscht – hier liegt noch Bestand: …“. Teile und Orte einer anderen Abteilung
// stehen neutral da, mehrere Teile am selben Ort mit ihrer Anzahl.
func storageStockText(lang string, stock []storage.StockItem) string {
	const most = 4
	var list []string
	for i := 0; i < len(stock); {
		it, n := stock[i], 1
		for it.Part == "" && i+n < len(stock) && stock[i+n].Part == "" && stock[i+n].NodeID == it.NodeID {
			n++
		}
		i += n
		what := it.Part
		switch {
		case what != "":
		case n > 1 && it.Node == "":
			what = tr(lang, "%d Ersatzteile", n)
		case n > 1:
			what = tr(lang, "%d Ersatzteile einer anderen Abteilung", n)
		case it.Node == "":
			what = tr(lang, "ein Ersatzteil")
		default:
			what = tr(lang, "ein Ersatzteil einer anderen Abteilung")
		}
		if n == 1 {
			what += " (" + it.Qty + ")"
		}
		if it.Node == "" {
			what = tr(lang, "%s an einem Lagerort einer anderen Abteilung", what)
		} else {
			what = tr(lang, "%s an „%s“", what, it.Node)
		}
		list = append(list, what)
	}
	if len(list) > most {
		list = append(list[:most], tr(lang, "%d weitere", len(list)-most))
	}
	return tr(lang, "Nicht gelöscht – hier liegt noch Bestand: %s. Zuerst umlagern oder ausbuchen.", strings.Join(list, ", "))
}

// StorageEditWeb: POST /storage/{id}/edit-web (name, description, capacity, location, type,
// parent_id, department_id). inventory.edit in der Abteilung des Orts; Abteilung und Lage
// prüft storageDeptChangeOK (unter treeMoveMu, wie das Verschieben). Ohne Feld department_id
// bleibt die Abteilung unverändert, leer = keine eigene (erbt vom Elternknoten).
func (h *Handler) StorageEditWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	_ = r.ParseForm()
	treeMoveMu.Lock() // nicht zugleich mit einer Verschiebung im Baum (tree_move.go)
	defer treeMoveMu.Unlock()
	if !h.hasPermRec(r, "inventory.edit", "storage", id) { // unter der Sperre: Abteilung wie beim Speichern
		storageFormError(w, r, http.StatusForbidden, tr(h.requestLang(r), "Keine Berechtigung (Lager bearbeiten)"))
		return
	}
	old, err := h.storage.GetSubtree(ctx, id)
	if err != nil || old == nil {
		storageFormError(w, r, http.StatusNotFound, "Knoten nicht gefunden")
		return
	}
	oldOwn, oldEff, err := h.storageDeptOf(ctx, id)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilung des lagerorts laden")
		storageFormError(w, r, http.StatusInternalServerError, tr(h.requestLang(r), "Die Abteilung des Lagerorts konnte nicht gelesen werden."))
		return
	}
	in := storage.StructureInput{
		Name: r.FormValue("name"), Description: strings.TrimSpace(r.FormValue("description")),
		Location: strings.TrimSpace(r.FormValue("location")), Capacity: strings.TrimSpace(r.FormValue("capacity")),
		Type: storage.NodeType(r.FormValue("type")), Sight: h.storageSight(r),
	}
	if in.Type == "" {
		in.Type = old.Type
	}
	if _, sent := r.Form["parent_id"]; !sent {
		in.ParentID = old.ParentID // Formular ohne „Liegt in“: Lage unverändert
	} else if p := r.FormValue("parent_id"); p != "" {
		in.ParentID = &p
	}
	newOwn := oldOwn
	if _, sent := r.Form["department_id"]; sent {
		newOwn = strings.TrimSpace(r.FormValue("department_id"))
		if newOwn != "" && newOwn != oldOwn && (!bareUUIDRe.MatchString(newOwn) || !h.departmentExists(r, newOwn)) {
			storageFormError(w, r, http.StatusBadRequest, tr(h.requestLang(r), "Abteilung nicht gefunden."))
			return
		}
		in.DepartmentID = &newOwn
	}
	newParent := ""
	if in.ParentID != nil {
		newParent = *in.ParentID
	}
	keeper, keeperSent := strings.TrimSpace(r.FormValue("keeper_id")), r.Form.Has("keeper_id") // verantwortliche Person (storage_keeper.go)
	if keeperSent && keeper != "" {
		if why, err := h.storageKeeperCheck(ctx, id, keeper); err != nil {
			componentLog("lager").Error().Err(err).Msg("lagerverantwortliche person prüfen")
			storageFormError(w, r, http.StatusInternalServerError, tr(h.requestLang(r), "Die Daten konnten nicht geladen werden."))
			return
		} else if why != "" {
			storageFormError(w, r, http.StatusBadRequest, tr(h.requestLang(r), why))
			return
		}
	}
	if ok, why := h.storageDeptChange(r, oldEff, oldOwn, newOwn, newParent); !ok {
		storageFormError(w, r, http.StatusForbidden, why)
		return
	}
	if err := h.storage.ChangeStructure(ctx, id, in); err != nil {
		storageFormError(w, r, http.StatusBadRequest, h.storageErrText(r, err))
		return
	}
	var notes []string
	if keeperSent {
		changed, err := h.storageKeeperSet(ctx, id, keeper)
		if err != nil {
			storageFormError(w, r, http.StatusInternalServerError, h.storageErrText(r, err))
			return
		}
		if changed {
			notes = append(notes, "verantwortliche Person geändert")
		}
	}
	if newOwn != oldOwn {
		notes = append(notes, fmt.Sprintf("Abteilung: %s → %s", h.deptNameOf(ctx, oldOwn), h.deptNameOf(ctx, newOwn)))
	}
	if in.Type != old.Type {
		notes = append(notes, fmt.Sprintf("Art: %s → %s", storageTypeLabels[old.Type], storageTypeLabels[in.Type]))
	}
	oldParent, newParent := "", ""
	if old.ParentID != nil {
		oldParent = *old.ParentID
	}
	if in.ParentID != nil {
		newParent = *in.ParentID
	}
	if oldParent != newParent {
		where := "ganz oben"
		if n, err := h.storage.GetSubtree(ctx, newParent); err == nil && n != nil {
			where = "in „" + n.Name + "“"
		}
		notes = append(notes, "verschoben "+where)
	}
	if strings.TrimSpace(in.Name) != old.Name {
		notes = append(notes, fmt.Sprintf("umbenannt: %s → %s", old.Name, strings.TrimSpace(in.Name)))
	}
	msg := "bearbeitet"
	if len(notes) > 0 {
		msg = strings.Join(notes, ", ")
	}
	h.addHistory(ctx, "storage", id, "update", "", "", "", msg, getUser(r).ID)
	w.WriteHeader(http.StatusNoContent)
}

// StorageDeleteWeb: POST /storage/{id}/delete-web – löschen (ohne Bestand) bzw.
// ausblenden, wenn Buchungen darauf verweisen.
func (h *Handler) StorageDeleteWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !h.hasPermRec(r, "inventory.edit", "storage", id) {
		storageFormError(w, r, http.StatusForbidden, tr(h.requestLang(r), "Keine Berechtigung (Lager bearbeiten)"))
		return
	}
	res, stock, err := h.storage.DeleteNode(ctx, id, h.storageSight(r))
	if len(stock) > 0 {
		storageFormError(w, r, http.StatusConflict, storageStockText(h.requestLang(r), stock))
		return
	}
	if err != nil {
		code := http.StatusBadRequest
		var open *storage.StocktakeOpenError
		if errors.As(err, &open) {
			code = http.StatusConflict
		}
		storageFormError(w, r, code, h.storageErrText(r, err))
		return
	}
	what := fmt.Sprintf("„%s“ gelöscht", res.Name)
	if res.Nodes > 1 {
		what = fmt.Sprintf("„%s“ mit %d Unterknoten gelöscht", res.Name, res.Nodes-1)
	}
	if !res.Deleted {
		what = fmt.Sprintf("„%s“ ausgeblendet – alte Buchungen verweisen noch darauf", res.Name)
	}
	h.addHistory(ctx, "storage", id, "delete", "", "", "", what, getUser(r).ID)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<span style="color:var(--green)"><i class="ti ti-check"></i> %s</span>`, esc(what))
}

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"pdh/internal/modules/document"
)

// Mitgelieferte Vorlagen wiederherstellen (Design-Arbeitsplatz): Eine gelöschte mitgelieferte Vorlage kommt beim Start nicht
// wieder (Merker in document/shipped.go). Hier holt sie eine Person mit „Design: gestalten“ überall zurück; Etiketten brauchen
// dazu „Etiketten gestalten“. Vorhandene Vorlagen bleiben unverändert.

type designRestoreRow struct {
	Key, Kind, Name string
	Unsure          bool // vielleicht nie angelegt: nicht vorangekreuzt
}

// designShippedList: die mitgelieferten Vorlagen, die diese Person wiederherstellen darf.
func (h *Handler) designShippedList(r *http.Request) []document.Shipped {
	if !h.designAll(r, permDesignEdit) {
		return nil
	}
	list := document.ShippedTemplates()
	if h.canLabelDesign(r) {
		list = append(list, h.shippedLabels(r.Context())...)
	}
	return list
}

func (h *Handler) designRestoreRows(r *http.Request, lang string) ([]designRestoreRow, error) {
	missing, err := document.MissingShipped(r.Context(), h.docStore(), h.designShippedList(r))
	if err != nil {
		return nil, err
	}
	var out []designRestoreRow
	for _, x := range missing {
		info, _ := document.Info(x.Kind)
		out = append(out, designRestoreRow{Key: x.Key(), Kind: tr(lang, info.Label), Name: x.Name, Unsure: x.Unsure})
	}
	return out, nil
}

// DesignRestoreShipped: POST /design/restore-shipped (vorlage = Kennungen aus der Karte).
func (h *Handler) DesignRestoreShipped(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.designAll(r, permDesignEdit) {
		http.Error(w, tr(lang, "Dir fehlt das Recht dafür."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	back := func(k, msg string) {
		http.Redirect(w, r, "/design?"+url.Values{"wiederherstellen": {"1"}, k: {msg}}.Encode(), http.StatusSeeOther)
	}
	var list []document.Shipped
	for _, x := range h.designShippedList(r) {
		if slices.Contains(r.PostForm["vorlage"], x.Key()) {
			list = append(list, x)
		}
	}
	if len(list) == 0 {
		back("err", tr(lang, "Bitte mindestens eine Vorlage ankreuzen."))
		return
	}
	n, err := document.RestoreShipped(r.Context(), h.docStore(), list, time.Now())
	if err != nil {
		componentLog("design").Error().Err(err).Msg("mitgelieferte vorlagen wiederherstellen")
		back("err", tr(lang, "Nicht alle Vorlagen ließen sich wiederherstellen. Bitte später noch einmal versuchen."))
		return
	}
	componentLog("design").Info().Int("anzahl", n).Str("von", getUser(r).ID).Msg("mitgelieferte vorlagen wiederhergestellt")
	back("msg", tr(lang, "Wiederhergestellt: %s", strconv.Itoa(n)))
}

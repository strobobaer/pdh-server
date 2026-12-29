package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/tooling"
	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// ToolingDeliveryNote: GET /werkzeuge/auftraege/{id}/lieferschein – Lieferschein zu einer Sendung an einen Schärfdienst. Er geht aus dem
// Haus: Deshalb nur, wenn die Person alle Werkzeuge der Sendung sieht (sonst fehlten Zeilen), und nie mit Kosten, Anlagen oder
// Lagerorten. Zurückgenommene Werkzeuge waren nicht dabei und stehen nicht darauf.
func (h *Handler) ToolingDeliveryNote(w http.ResponseWriter, r *http.Request) {
	if !h.formMayPrint(w, r) {
		return
	}
	lang, ctx := h.requestLang(r), r.Context()
	fail := func(err error) {
		componentLog("werkzeuge").Error().Err(err).Msg("lieferschein lesen")
		http.Error(w, tr(lang, "Der Schein konnte gerade nicht gelesen werden."), http.StatusInternalServerError)
	}
	o, _, err := h.toolingOrderFor(r, chi.URLParam(r, "id"))
	if err != nil {
		fail(err)
		return
	}
	if o == nil || !o.External || o.Cancelled || o.Total() == 0 {
		http.NotFound(w, r)
		return
	}
	if o.Others > 0 {
		http.Error(w, tr(lang, "Nicht alle Werkzeuge dieser Sendung sind für dich sichtbar."), http.StatusForbidden)
		return
	}
	var ids []string
	for _, x := range o.Items {
		if x.Result == tooling.ResUndone {
			continue
		}
		if !h.hasPermRec(r, permFormsPrint, toolingRef, x.ID) {
			http.Error(w, tr(lang, "Dir fehlt das Recht „Formulare drucken“."), http.StatusForbidden)
			return
		}
		ids = append(ids, x.ID)
	}
	type extra struct{ ID, Engraved, Serial, Dims string }
	rows, err := h.db.Query(ctx, `SELECT id::text, engraved_no, serial_no, dims_text FROM tooling_items WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		fail(err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[extra])
	if err != nil {
		fail(err)
		return
	}
	more := map[string]extra{}
	for _, e := range list {
		more[e.ID] = e
	}
	var address, customer string
	if o.PartnerID != "" {
		if err := h.db.QueryRow(ctx, `SELECT CASE WHEN street <> '' OR city <> '' THEN concat_ws(', ', NULLIF(street, ''), NULLIF(TRIM(postal_code || ' ' || city), ''), NULLIF(country, ''))
			ELSE address END, customer_no FROM business_partners WHERE id = $1::uuid`, o.PartnerID).Scan(&address, &customer); err != nil {
			fail(err)
			return
		}
	}
	table := protocol.Table{Empty: "Keine Positionen."}
	for _, x := range o.Items {
		if x.Result == tooling.ResUndone {
			continue
		}
		e := more[x.ID]
		number := x.Number
		for _, s := range []string{e.Engraved, e.Serial} {
			if s = strings.TrimSpace(s); s != "" {
				number += " · " + s
			}
		}
		table.Rows = append(table.Rows, protocol.Row{Cells: map[string]string{"nr": fmt.Sprint(len(table.Rows) + 1), "name": x.Name, "kind": x.Kind,
			"number": number, "dims": e.Dims, "qty": "1"}})
	}
	subject := "Lieferschein " + o.Number
	d := protocol.Data{Fields: map[string]string{
		"form_title": "Lieferschein", "subject": subject, "title": subject, "number": o.Number, "partner": o.Partner, "partner_address": address,
		"customer_no": customer, "at": formDate(o.SentAt), "date": formDate(o.SentAt), "expected": o.Expected(), "tracking": o.Tracking,
		"count": fmt.Sprint(len(table.Rows)), "issuer": o.By, "note": strings.TrimSpace(o.Note),
	}, Tables: map[string]protocol.Table{"items": table}}
	h.protoLetterhead(ctx, &d, getUser(r).ID, d.Fields["date"])
	h.formServe(w, r, document.KindFormDelivery, d, "tooling_order", o.ID, safeFileName(subject), toolingRef, ids[0])
}

package web

// Abschnitte im Wartungsprotokoll (Schalter der Vorlage, document/sessions.go). Gespeichert werden nur Person, Zeitraum, Station und
// Notiz. Die gebuchte Zeit kommt erst beim Ansehen dazu, mit dem Recht der ansehenden Person wie in der Karte „Abschnitte“; was für
// alle abgelegt wird (Anhang, freigegebenes PDF), trägt sie nie.

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// Zellen mit Kennungen; keine Spalte druckt sie.
const (
	sessionEntryCell = "_entry"
	sessionInfraCell = "_infra"
)

// maintSessionsTable: Abschnitte des Auftrags für die gespeicherten Daten, der früheste zuerst.
func (h *Handler) maintSessionsTable(ctx context.Context, taskID string) (protocol.Table, error) {
	var t protocol.Table
	if h.maint == nil {
		return t, nil
	}
	list, err := h.maint.Repo().Sessions(ctx, taskID)
	if err != nil {
		return t, err
	}
	slices.Reverse(list)
	for _, s := range list {
		span := s.StartedAt.In(time.Local).Format("02.01. 15:04") + " – "
		if s.EndedAt == nil {
			span += "offen"
		} else {
			span += clockOrDay(*s.EndedAt, s.StartedAt)
			if k := maintSessionKinds[s.EndKind]; k != "" {
				span += "\n" + k
			}
		}
		t.Rows = append(t.Rows, protocol.Row{Cells: map[string]string{"who": s.UserName, "time": span, "station": s.StationName, "note": s.Note,
			sessionEntryCell: s.TimeEntryID, sessionInfraCell: s.StationInfraID}})
	}
	return t, nil
}

// protoForView: Vorlage und Daten von p für die Person hinter r. Ohne r (Ablage, Freigabe) entfällt die Spalte der gebuchten Zeit, und
// jede Station im Bau bleibt ohne Namen. p selbst bleibt unverändert.
func (h *Handler) protoForView(ctx context.Context, r *http.Request, p *protocol.Protocol) (protocol.Template, protocol.Data, error) {
	tab, ok := p.Data.Tables[document.SessionsSource]
	if !ok || len(tab.Rows) == 0 || !document.PrintsSessions(p.Template) {
		return p.Template, p.Data, nil
	}
	tpl, data := p.Template, p.Data
	booked := map[string]string{}
	var sight constructionSight
	if r == nil {
		tpl, sight = document.WithoutBooked(tpl), h.constructionSightFor(ctx, "", "")
	} else {
		var ids []string
		for _, row := range tab.Rows {
			if id := row.Cells[sessionEntryCell]; id != "" {
				ids = append(ids, id)
			}
		}
		var err error
		if booked, err = h.maintSessionTimes(r, ids); err != nil {
			return tpl, data, err
		}
		sight = h.constructionSight(r)
	}
	rows := slices.Clone(tab.Rows)
	for i, row := range rows {
		cells := maps.Clone(row.Cells)
		cells[document.SessionsBooked] = booked[cells[sessionEntryCell]]
		if sight.Locked(cells[sessionInfraCell]) {
			cells["station"] = constructionNeutralName
		}
		delete(cells, sessionEntryCell)
		delete(cells, sessionInfraCell)
		rows[i].Cells = cells
	}
	tab.Rows = rows
	data.Tables = maps.Clone(data.Tables)
	data.Tables[document.SessionsSource] = tab
	return tpl, data, nil
}

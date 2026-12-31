package web

import (
	"net/http"
	"strconv"
	"strings"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// ToolingStatsPrint: GET /werkzeuge/auswertung/druck – die Auswertung als Druckblatt (PDF, ?datei=word|excel) mit denselben Filtern und
// derselben Sicht wie die Seite. Die Vorlage gehört zur Dokumentart „Werkzeugauswertung“. Vorlagen sind deutsch, die Inhalte auch.
func (h *Handler) ToolingStatsPrint(w http.ResponseWriter, r *http.Request) {
	if !h.formMayPrint(w, r) {
		return
	}
	lang := h.requestLang(r)
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	d, err := h.toolingStatsLoad(r, "de", true)
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("werkzeugauswertung drucken")
		http.Error(w, tr(lang, "Die Auswertung konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	if toolingStatsRefuse(w, d, lang) {
		return
	}
	period := d.F.Period.From.Format("02.01.2006") + " – " + d.F.Period.To.Format("02.01.2006")
	data := protocol.Data{Fields: map[string]string{"form_title": "Werkzeugauswertung", "subject": "Werkzeugauswertung " + period, "title": "Werkzeugauswertung " + period,
		"period": period, "group": d.GroupLabel(), "filter": strings.Join(d.Filter, " · "), "date": listToday().Format("02.01.2006"),
		"note": strings.Join(toolingStatNotes(d.Report, "de"), " ")},
		Tables: map[string]protocol.Table{"figures": toolingStatFigures(d), "reasons": toolingStatReasons(d.Report.Reasons), "retired": toolingStatReasons(d.Report.Retired)}}
	h.protoLetterhead(r.Context(), &data, getUser(r).ID, data.Fields["date"])
	h.formServe(w, r, document.KindFormTooling, data, "", "", safeFileName("Werkzeugauswertung "+d.F.Period.From.Format("02.01.2006")+" bis "+d.F.Period.To.Format("02.01.2006")))
}

// toolingStatNotes: was nicht mitzählt.
func toolingStatNotes(p toolingStatReport, lang string) (out []string) {
	if len(p.Dropped) > 0 {
		out = append(out, toolingStatDropped(p.Dropped, lang))
	}
	if p.Hidden {
		out = append(out, tr(lang, "Einsätze, Schärfungen und Ausmusterungen an Anlagen, die du nicht siehst, zählen im Zeitraum nicht mit."))
	}
	if p.NoPlant > 0 {
		out = append(out, countText(lang, p.NoPlant, "Ergebnis gehört zu keiner Anlage und fehlt hier.", "Ergebnisse gehören zu keiner Anlage und fehlen hier.")+" "+tr(lang, "Das betrifft vor allem Schärfungen von Kleinteilen und ihre Kosten."))
	}
	if p.NoCosts {
		out = append(out, tr(lang, "Kosten stehen nur bei Werkzeugen, die du schärfen oder pflegen darfst."))
	}
	if p.NoLabor {
		out = append(out, tr(lang, "Arbeitszeit nicht bewertet: Euro für Arbeitszeit, die Summe der Schärfkosten und die Kosten je Einheit brauchen ein eigenes Recht."))
	}
	return out
}

// toolingStatFigures: je Gruppe und Art eine Zwischenüberschrift, darunter ihre Kennzahlen.
func toolingStatFigures(d toolingStatsData) protocol.Table {
	t := protocol.Table{RepeatGroup: true, Empty: "Im Zeitraum gibt es keine Einsätze, Schärfungen oder Ausmusterungen."}
	for _, v := range d.Report.Rows {
		head := joinSub(v.Group, v.Name())
		if d.ByKind() {
			head = v.Name()
		}
		t.Rows = append(t.Rows, protocol.Row{Group: head})
		for _, x := range v.Lines {
			few := ""
			if x.Few {
				few = "wenige Daten"
			}
			t.Rows = append(t.Rows, protocol.Row{Cells: map[string]string{"label": x.Label, "value": x.Text(), "base": x.Base, "note": joinSub(x.Lacks, x.Note, few)}})
		}
	}
	return t
}

func toolingStatReasons(list []toolingStatReason) protocol.Table {
	t := protocol.Table{Empty: "Nichts im Zeitraum."}
	for _, x := range list {
		t.Rows = append(t.Rows, protocol.Row{Cells: map[string]string{"place": strconv.Itoa(x.Place), "reason": x.Name, "count": strconv.Itoa(x.N), "share": strconv.Itoa(x.Percent) + " %",
			"in": strconv.Itoa(x.In), "out": strconv.Itoa(x.Out)}})
	}
	return t
}

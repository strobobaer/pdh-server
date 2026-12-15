package web

import (
	"net/http"
	"strings"
	"time"
)

// Rüstzeit-Liste im neuen Rahmen: dieselbe Zeile wie die Störungsliste (wa-row), ergänzt um
// Beginn, Ende bzw. laufende Dauer, abweichenden Grund, Bediener und Notiz. Der klassische
// Rahmen bleibt unverändert.

// setupRowNoteMax: so viel von der Notiz steht in der Zeile (alles in der Kurzansicht).
const setupRowNoteMax = 80

type setupRowFacts struct {
	Start                          time.Time
	End                            *time.Time
	Reason, Button, Operator, Note string
}

func setupRowText(lang string, f setupRowFacts, now time.Time) string {
	l := func(s string) string { return tr(lang, s) }
	at := func(t time.Time) string { return t.In(workLocation).Format("02.01.2006 15:04") }
	parts := []string{l("Beginn") + " " + at(f.Start)}
	if f.End != nil {
		parts = append(parts, l("Ende")+" "+at(*f.End), l("Dauer")+" "+setupDuration(f.Start, *f.End))
	} else {
		parts = append(parts, l("läuft seit")+" "+setupDuration(f.Start, now))
	}
	// Der Titel nennt den Tastennamen; der Grund nur, wenn er davon abweicht
	if f.Button != "" && f.Reason != "" && f.Reason != f.Button {
		parts = append(parts, l("Grund")+": "+f.Reason)
	}
	if f.Operator != "" {
		parts = append(parts, l("Bediener")+": "+f.Operator)
	}
	if note := []rune(strings.Join(strings.Fields(f.Note), " ")); len(note) > setupRowNoteMax {
		parts = append(parts, string(note[:setupRowNoteMax])+"…")
	} else if len(note) > 0 {
		parts = append(parts, string(note))
	}
	return strings.Join(parts, " · ")
}

// setupRowFactsFor: Angaben zu den Rüstzeiten ids; die Sichtregel gilt auch hier.
func (h *Handler) setupRowFactsFor(r *http.Request, ids []string) map[string]setupRowFacts {
	out := map[string]setupRowFacts{}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	sight, args := sightSQL(h.requestScope(r), setupRef, "s", 1)
	rows, err := h.db.Query(r.Context(), `SELECT s.id::text, s.started_at, s.ended_at, COALESCE(sr.name, ''), s.button_name, s.operator_name, s.note
		FROM setup_times s LEFT JOIN setup_reasons sr ON sr.id = s.reason_id WHERE s.id = ANY($1::uuid[])`+sight, append([]any{ids}, args...)...)
	if err != nil {
		componentLog("ruestzeit").Warn().Err(err).Msg("angaben der liste")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var f setupRowFacts
		if rows.Scan(&id, &f.Start, &f.End, &f.Reason, &f.Button, &f.Operator, &f.Note) == nil {
			out[id] = f
		}
	}
	return out
}

// setupRowInfo ergänzt die Zeilen: offene im Zeitfeld (CreatedAgo), abgeschlossene hinter dem
// Abschlussdatum (Closed).
func (h *Handler) setupRowInfo(r *http.Request, lang string, a *workArea) {
	var ids []string
	for _, c := range a.Items {
		ids = append(ids, c.ID)
	}
	for _, x := range a.Archive.Rows {
		ids = append(ids, x.ID)
	}
	facts, now := h.setupRowFactsFor(r, ids), time.Now()
	card := func(c *workCard) {
		if f, ok := facts[c.ID]; ok {
			c.CreatedAgo = setupRowText(lang, f, now)
		}
	}
	for i := range a.Items {
		card(&a.Items[i])
	}
	for gi := range a.Groups { // Gruppen halten eigene Kopien der Karten
		for i := range a.Groups[gi].Items {
			card(&a.Groups[gi].Items[i])
		}
	}
	for i := range a.Archive.Rows {
		if f, ok := facts[a.Archive.Rows[i].ID]; ok {
			a.Archive.Rows[i].Closed = setupRowText(lang, f, now)
		}
	}
}

// setupBoardPage: wie WorkBoardPage für Rüstzeiten, mit den Zeilenangaben.
func (h *Handler) setupBoardPage(w http.ResponseWriter, r *http.Request) {
	k := workKinds[setupRef]
	d := WorkBoardData{BaseData: h.baseData(r, k.Page, k.Title, k.Context)}
	d.Area = h.buildWorkAreaFrame(r, k, "", d.BaseData.NewFrame)
	d.NoNew = !h.setupCan(r, permSetupEdit, "")
	if d.BaseData.NewFrame {
		if workExportWanted(r, &d.Area) {
			writeWorkCSV(w, k, d.Area.Items)
			return
		}
		h.setupRowInfo(r, d.Lang, &d.Area)
	}
	h.attachWorkTree(r, &d.BaseData, k.Key, workSel{}, &d.Area)
	h.render(w, "work_board", d)
}

package web

// Rundgänge am Anlagenterminal (Entwurf 2026-12-05-rundgang-pausieren-design.md, Teil 3): Ein Terminal zeigt auch
// Wartungen, deren Bereich woanders liegt, wenn eine ihrer Stationen zu seiner Anlage gehört. Dazu „Unterbrechen“
// statt „Warten“ bei Wartungen mit Checkliste – dasselbe Fenster wie im PDH (maint_pause.go).

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pdh/internal/modules/maintenance"
)

// terminalTokenPause: Wert der Angabe „only“ eines Tokens, das nur das Fenster „Unterbrechen“ öffnet.
const terminalTokenPause = "pause"

// terminalRound: Stationen eines Rundgangs, die an diesem Terminal liegen.
type terminalRound struct {
	Here []string // Anlagen dieser Stationen in der Reihenfolge des Rundgangs
	Text string   // „Station 3 von 5 hier“; bei Only ohne Nummern und Gesamtzahl
	Only bool     // nur über „Freier Terminal-Benutzer“ sichtbar: nichts vom Auftrag zeigen, nur die Punkte hier
}

// terminalRounds: offene Rundgänge mit einer Station im Anlagenbaum. Liegt der Bereich des Auftrags in einer Anlage
// im Bau, die die Person nicht sieht, oder fehlt das Ansichtsrecht für den Auftrag (tree.Round), fehlt er: Titel und
// Zuständige einer fremden Abteilung stehen sonst am Bildschirm.
func (h *Handler) terminalRounds(ctx context.Context, tree terminalPlantTree) (map[string]terminalRound, error) {
	if h.db == nil {
		return nil, nil
	}
	ids := make([]string, 0, len(tree.Nodes))
	for id := range tree.Nodes {
		ids = append(ids, id)
	}
	rounds, err := maintenance.NewRepository(h.db).StationRounds(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := map[string]terminalRound{}
	for id, r := range rounds {
		if tree.Sight.Locked(r.InfraID) {
			continue
		}
		var t terminalRound
		if tree.Round == nil || !tree.Round(r.InfraID, id) {
			if !tree.FreeRound {
				continue
			}
			t.Only = true
		}
		var nos []string
		for i, s := range r.Stations {
			if tree.ok(s) {
				t.Here, nos = append(t.Here, s), append(nos, fmt.Sprint(i+1))
			}
		}
		if t.Only { // wie viele Stationen der Rundgang sonst noch hat, geht hier niemanden etwas an
			t.Text = "Station hier"
			if len(t.Here) > 1 {
				var names []string
				for _, s := range t.Here {
					names = append(names, tree.Nodes[s].Name)
				}
				t.Text = "Stationen hier: " + strings.Join(names, ", ")
			}
			out[id] = t
			continue
		}
		word := "Station"
		if len(nos) > 1 {
			word = "Stationen"
		}
		t.Text = fmt.Sprintf("%s %s von %d hier", word, strings.Join(nos, ", "), len(r.Stations))
		out[id] = t
	}
	return out, nil
}

// roundSight: Sieht die Karte oder der Terminal-Benutzer Wartungen in der Abteilung des Auftrags? Bei Aufträgen in
// der eigenen Anlage gilt die Sicht der Vorgangsart (vorgKindVisible, terminalLeisteFill), hier liegt der Bereich woanders.
// Der „Freie Terminal-Benutzer“ gibt hier keine Sicht auf den Auftrag, nur die Punkte der eigenen Stationen (FreeRound).
func (h *Handler) roundSight(r *http.Request, act vorgActor) func(infraID, taskID string) bool {
	return func(infraID, taskID string) bool {
		if act.Card != nil && h.cardPersonCan(r.Context(), act.Card, vorgMaintKind.ViewPerm, "maintenance_task", taskID) {
			return true
		}
		return infraID != "" && h.terminalRoleCan(r, act.TermUID, vorgMaintKind.ViewPerm, infraID)
	}
}

// roundIDs: Kennungen der Aufträge für eine Abfrage.
func roundIDs(m map[string]terminalRound) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	return out
}

// atStation: Auftrag, dessen Bereich nicht zu diesem Terminal gehört, an seiner Station zeigen.
func (it *vorgItem) atStation(tree terminalPlantTree, r terminalRound) {
	it.Stations, it.Here, it.Path, it.Only = r.Here, r.Text, terminalPlantLabel(tree, r.Here[0]), r.Only
}

// vorgFillMaint: Unterbrechung und Checkliste der Wartungen. Ein Lesefehler lässt nur die Angaben weg.
func (h *Handler) vorgFillMaint(ctx context.Context, items []vorgItem) {
	var waiting, working []string
	for _, it := range items {
		switch it.Group {
		case "wait":
			waiting = append(waiting, it.ID)
		case "work":
			working = append(working, it.ID)
		}
	}
	paused, lang := h.maintPaused(ctx, waiting), ctxLang(ctx)
	var marks map[string]*time.Time
	if len(paused) > 0 {
		marks = h.waitMarks(ctx, waiting)
	}
	check, err := maintenance.NewRepository(h.db).WithChecklist(ctx, working)
	if err != nil {
		componentLog("terminal").Warn().Err(err).Msg("checklisten der wartungen lesen")
	}
	for i := range items {
		it := &items[i]
		it.Check = check[it.ID]
		if p, ok := paused[it.ID]; ok {
			it.Wait = pauseWaitText(maintPauseText(lang, p), it.Wait, marks[it.ID])
		}
	}
}

// vorgWorkPerms: eines dieser Rechte genügt zum Arbeiten an einem Vorgang. Eine Wartung darf auch weiterführen, wer
// sie abschließen darf (wie im PDH, completionKind).
func vorgWorkPerms(k vorgKind) []string {
	if k.Type == vorgMaintKind.Type {
		return []string{k.EditPerm, completionKinds[k.Type].DonePerm}
	}
	return []string{k.EditPerm}
}

func vorgDonePerms(k vorgKind) []string { return []string{completionKinds[k.Type].DonePerm} }

// vorgCanAny: hat die handelnde Person eines der Rechte?
func (h *Handler) vorgCanAny(r *http.Request, a vorgActor, perms []string, it vorgItem) bool {
	for _, p := range perms {
		if h.vorgCan(r, a, p, it) {
			return true
		}
	}
	return false
}

// TerminalVorgaengeUnterbrechen: POST /terminal/vorgaenge/unterbrechen (type, id, who) – nur Wartungen mit Checkliste.
// Antwortet wie „beenden“ mit einem Token; es öffnet nur das Fenster „Unterbrechen“ dieses Auftrags.
func (h *Handler) TerminalVorgaengeUnterbrechen(w http.ResponseWriter, r *http.Request) {
	h.vorgJSON(w, r, func(*http.Request) bool { return false }, h.terminalVorgUnterbrechenCore)
}

func (h *Handler) terminalVorgUnterbrechenCore(w http.ResponseWriter, r *http.Request) {
	c, ok := h.vorgGate(w, r, vorgWorkPerms)
	if !ok {
		return
	}
	switch {
	case c.Item.Type != vorgMaintKind.Type || c.Item.Started() && !c.Item.Check:
		vorgFail(w, r, http.StatusBadRequest, "Unterbrechen geht nur bei Wartungen mit Checkliste.")
		return
	case !c.Item.Started():
		vorgFail(w, r, http.StatusConflict, "Der Vorgang läuft nicht (mehr).")
		return
	}
	actor, code, err := h.vorgBarActor(r.Context(), c, r.FormValue("who"))
	if err != nil {
		vorgFail(w, r, code, err.Error())
		return
	}
	h.vorgTokenReply(w, r, c, actor, terminalTokenPause)
}

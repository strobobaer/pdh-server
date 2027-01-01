package web

// Rundgang am freien Terminal (Anwender 01.01.2027): Liegt der Auftrag eines Rundgangs außerhalb der Anlage des Terminals,
// erlaubt der Schalter „Freier Terminal-Benutzer“ ohne Karte nur eines: die Punkte der Stationen im eigenen Anlagenbaum
// ansehen und ausfüllen. Dafür gibt es einen eigenen, engen Weg statt des Abschluss-Assistenten (kein Token):
//
//	GET  /terminal/info?sel=maintenance:<id>   Fenster mit genau diesen Punkten
//	POST /terminal/vorgaenge/punkte            id, who, je Punkt v:<id> (Wert), o:<id> (gezeigter Wert), n:<id> (Stand)
//
// Vom Auftrag selbst zeigt das Terminal nichts (roundMask). Gespeichert wird ohne Herkunft (StepSave.Via leer): kein
// Abschnitt, keine Zeit, kein Statuswechsel. Starten, Warten, Ergänzen, Unterbrechen und Abschließen bleiben zu (vorgCan).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"pdh/internal/modules/maintenance"
)

// roundPoints: Darf die handelnde Person an diesem Rundgang die Punkte hier ausfüllen? Nur ohne Karte am freien Terminal;
// mit Karte zählen deren eigene Rechte.
func (a vorgActor) roundPoints(it vorgItem) bool {
	return a.Free && a.Card == nil && a.Modus == vorgModusOhneKarte && it.Type == vorgMaintKind.Type && it.Here != ""
}

// roundPointHere: Punkt einer Station im Anlagenbaum; sein Messwert darf an keiner anderen Anlage landen.
func (t terminalPlantTree) roundPointHere(station, measure string) bool {
	return station != "" && t.ok(station) && (measure == "" || t.ok(measure))
}

// roundPoints: die Punkte der Stationen hier, ohne Vorwerte und ohne Namen.
func (h *Handler) roundPoints(ctx context.Context, tree terminalPlantTree, taskID string) ([]*maintenance.TaskStep, error) {
	if h.maint == nil {
		return nil, errors.New("wartung nicht verfügbar")
	}
	steps, err := h.maint.Steps(maintenance.WithPrevHidden(ctx, func(string, bool) bool { return true }), taskID)
	if err != nil {
		return nil, err
	}
	var out []*maintenance.TaskStep
	for _, s := range steps {
		if s != nil && tree.roundPointHere(s.StationInfraID, s.MeasureInfraID) {
			s.CheckedBy, s.UpdatedBy, s.PrevBy, s.PrevValue, s.PrevAt = "", "", "", "", nil
			if s.Value != "" && len(s.Options) > 0 && !slices.Contains(s.Options, s.Value) {
				s.Options = append([]string{s.Value}, s.Options...) // nicht mehr in der Liste: bleibt gewählt, sonst leert das Speichern ihn
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// roundMask: Rundgänge, die nur über das freie Terminal sichtbar sind, verlieren alles vom Auftrag – statt des Titels
// stehen die Checklisten der Punkte hier.
func (h *Handler) roundMask(ctx context.Context, tree terminalPlantTree, items []vorgItem) {
	for i := range items {
		it := &items[i]
		if !it.Only {
			continue
		}
		it.Title, it.Infra, it.Desc, it.Wait, it.WaitDue, it.People, it.Mine = "Rundgang", "", "", "", false, nil, false
		it.Group, it.Due, it.Overdue = "", "", false
		points, err := h.roundPoints(ctx, tree, it.ID)
		if err != nil {
			componentLog("terminal").Error().Err(err).Msg("punkte des rundgangs lesen")
			continue
		}
		var names []string
		seen := map[string]bool{"": true}
		for _, p := range points {
			if !seen[p.ChecklistName] {
				seen[p.ChecklistName] = true
				names = append(names, p.ChecklistName)
			}
		}
		if len(names) > 0 {
			it.Title += ": " + strings.Join(names, ", ")
		}
	}
}

// roundsLast: Rundgänge, von denen nur die Punkte hier zu sehen sind, stehen hinter den übrigen Wartungen, geordnet
// nach ihrer Station. Ihr Platz in der Liste verriete sonst, ob am Auftrag gearbeitet wird.
func roundsLast(items []vorgItem) {
	slices.SortStableFunc(items, func(a, b vorgItem) int {
		switch {
		case a.Only != b.Only && b.Only:
			return -1
		case a.Only != b.Only:
			return 1
		case a.Only:
			return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Title, b.Title), cmp.Compare(a.ID, b.ID))
		}
		return 0
	})
}

// roundText: Text zum Vergleichen und Speichern. Der Browser sendet Zeilenumbrüche als \r\n, gespeichert sind sie
// auch als \n.
func roundText(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s))
}

// TerminalVorgaengePunkte: POST /terminal/vorgaenge/punkte – siehe oben. Mit Karte, in „Nur mit Karte“ und ohne den
// Schalter: 403. Kennungen anderer Stationen im Formular bewirken nichts.
func (h *Handler) TerminalVorgaengePunkte(w http.ResponseWriter, r *http.Request) {
	if terminalForeignPost(w, r) {
		return
	}
	p, uid, ok := h.terminalSetupGate(w, r, "vorgaenge")
	if !ok {
		return
	}
	if !h.terminalScreen(r) {
		vorgFail(w, r, http.StatusForbidden, "Vorgänge bearbeitet nur das Terminal selbst.")
		return
	}
	fail := func(err error, what string) {
		componentLog("terminal").Error().Err(err).Msg(what)
		vorgFail(w, r, http.StatusInternalServerError, "Daten nicht verfügbar")
	}
	act, err := h.vorgActorFor(r, uid)
	if err != nil {
		fail(err, "kartensitzung lesen")
		return
	}
	if !act.canWrite(true) || !act.Free || act.Card != nil {
		vorgFail(w, r, http.StatusForbidden, "Keine Berechtigung für diesen Vorgang.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		vorgFail(w, r, http.StatusBadRequest, "Ungültige Anfrage")
		return
	}
	tree := h.terminalPlantTree(r, p.InfraID, p.Name)
	tree.Round, tree.FreeRound = h.roundSight(r, act), true
	it, found, err := h.vorgLoadOne(r.Context(), tree, vorgMaintKind.Type, r.PostForm.Get("id"))
	if err != nil {
		fail(err, "vorgang lesen")
		return
	}
	if !found {
		vorgFail(w, r, http.StatusNotFound, "Vorgang nicht gefunden oder nicht in der Anlage dieses Terminals")
		return
	}
	if !act.roundPoints(it) {
		vorgFail(w, r, http.StatusForbidden, "Keine Berechtigung für diesen Vorgang.")
		return
	}
	c := &vorgCtx{P: p, Act: act, Tree: tree, Item: it}
	actor, code, err := h.vorgBarActor(r.Context(), c, r.PostForm.Get("who"))
	if err != nil {
		vorgFail(w, r, code, err.Error())
		return
	}
	points, err := h.roundPoints(r.Context(), tree, it.ID)
	if err != nil {
		fail(err, "punkte des rundgangs lesen")
		return
	}
	var saved, cleared []string
	failed, gone := false, false
	for _, s := range points { // nur erlaubte Punkte, nie Kennungen aus der Anfrage
		version, err := strconv.Atoi(r.PostForm.Get("n:" + s.ID))
		if err != nil {
			continue // nicht gezeigt
		}
		value := roundText(r.PostForm.Get("v:" + s.ID))
		if value == roundText(r.PostForm.Get("o:"+s.ID)) {
			continue // nicht geändert
		}
		now, err := h.maint.SaveStepWith(r.Context(), maintenance.StepSave{TaskID: it.ID, StepRef: s.ID, Value: value, Done: value != "",
			UserID: actor.ID, Version: &version, Strict: true, Allow: tree.roundPointHere, OnlyOpen: true})
		if errors.Is(err, maintenance.ErrTaskClosed) || errors.Is(err, maintenance.ErrTaskArchived) {
			gone = true
			break
		}
		if err != nil {
			failed = true
			componentLog("terminal").Info().Err(err).Str("auftrag", it.ID).Msg("punkt am freien terminal nicht gespeichert")
			continue
		}
		switch {
		case now != nil && now.Unchanged: // schon gespeichert, z. B. zweimal abgesendet
		case value == "":
			cleared = append(cleared, s.Label)
		default:
			saved = append(saved, s.Label)
		}
	}
	if len(saved)+len(cleared) > 0 {
		var first, last, uname string
		_ = h.db.QueryRow(r.Context(), `SELECT first_name, last_name, username FROM users WHERE id = $1::uuid`, uid).Scan(&first, &last, &uname)
		c.TermName = displayUserName(first, last, uname)
		who := c.note(strings.TrimSpace(actor.FirstName + " " + actor.LastName))
		note := func(labels []string, text string, old bool) {
			if len(labels) == 0 {
				return
			}
			from, to := "", strings.Join(labels, ", ")
			if old {
				from, to = to, ""
			}
			h.vorgHistory(r.Context(), historyRef(it.Type), it.ID, "update", "Checkliste", from, to,
				fmt.Sprintf("%s (%d Punkte): %s", text, len(labels), who), c.actorID(), act.via(), c.TermName, []string{actor.ID})
		}
		note(saved, "Am Terminal erfasst", false)
		note(cleared, "Am Terminal zurückgesetzt", true)
	}
	if gone {
		vorgBack(w, r, "gone")
		return
	}
	if failed {
		vorgBack(w, r, "teil")
		return
	}
	vorgBack(w, r, "punkte")
}

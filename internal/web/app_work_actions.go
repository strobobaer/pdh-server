package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
	"pdh/internal/modules/tickets"
)

// Schreibende App-Wege an einem Vorgang (alle POST, hinter AppAuth und AppWrite):
//
//	/api/app/v1/work/{type}/{id}/start             annehmen/beginnen (unzugewiesen: an sich nehmen)
//	/api/app/v1/work/{type}/{id}/actions           {"text"}                          Maßnahme
//	/api/app/v1/work/{type}/{id}/comments          {"text"}                          Kommentar (nur Ticket)
//	/api/app/v1/work/{type}/{id}/steps/{stepID}    {"value","done"}                  Checklistenpunkt (nur Wartung)
//	/api/app/v1/work/{type}/{id}/finish            {"text","no_parts","root_cause"}  abschließen
//	/api/app/v1/work/{type}/{id}/join              sich selbst zusätzlich zuständig machen
//	/api/app/v1/work/{type}/{id}/leave             sich selbst aus den Zuständigen nehmen
//
// Jeder Weg prüft sein can-Flag aus appWorkCan (Benutzer ∩ Gerät, wie das Web) und
// schreibt über dieselben Dienste wie das Web. Antwort ist immer die aktuelle
// Einzelansicht (wie GET). Bei einer bekannten Once (appIsReplay) wird nichts
// geschrieben, nur der Stand geliefert.

const (
	appTextMax = 4000     // Zeichen je Maßnahme, Kommentar, Abschlusstext
	appBodyMax = 32 << 10 // Bytes je Anfrage
)

// appInputErr: Eingabefehler mit Meldung für den Anwender (→ 422 app_invalid_input).
type appInputErr struct{ msg string }

func (e appInputErr) Error() string { return e.msg }

// appForbiddenErr: fehlendes Recht für eine Angabe (z. B. Stillstandszeit) mit Meldung (→ 403 app_no_permission).
type appForbiddenErr struct{ msg string }

func (e appForbiddenErr) Error() string { return e.msg }

// appOthersErr: An der Wartung arbeiten noch andere (→ 409 app_conflict mit others_open).
type appOthersErr struct{ names []string }

func (appOthersErr) Error() string { return msgOthersWorking }

// appNoteKey: Zeiger auf einen Hinweis, den ein schreibender Weg für die Antwort hinterlässt (Feld "hint").
type appNoteKey struct{}

func appSetNote(ctx context.Context, note string) {
	if p, ok := ctx.Value(appNoteKey{}).(*string); ok {
		*p = note
	}
}

// appNotFoundErr: Teil des Vorgangs (z. B. Checklistenpunkt) gibt es nicht (→ 404 app_not_found).
type appNotFoundErr struct{}

func (appNotFoundErr) Error() string { return "app_not_found" }

// plainErrType: Typ von errors.New / fmt.Errorf ohne %w – so melden die Module
// Störung, Ticket und Aufgabe ihre Prüfungen („bitte mindestens eine … maßnahme …“).
var plainErrType = reflect.TypeOf(errors.New(""))

// appModuleInput: ist err eine Eingabe-/Regelprüfung des Moduls? Dann mit Meldung.
// Datenbank- und Verbindungsfehler sind getypt (pgconn, net) oder bekannte
// Wächter (pgx.ErrNoRows, context.*) und gelten als vorübergehend.
func appModuleInput(err error) (string, bool) {
	var ie appInputErr
	switch {
	case errors.As(err, &ie):
		return ie.msg, true
	case maintenance.IsInputError(err):
		return maintenance.InputMessage(err), true
	case errors.Is(err, tickets.ErrRootCauseRequired):
		return err.Error(), true
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, errNoService):
		return "", false
	case reflect.TypeOf(err) == plainErrType:
		return err.Error(), true
	}
	return "", false
}

// appText: Text prüfen (getrimmt, höchstens appTextMax Zeichen; leer nur mit empty != "").
func appText(s, empty, tooLong string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" && empty != "" {
		return "", appInputErr{empty}
	}
	if len([]rune(s)) > appTextMax {
		return "", appInputErr{fmt.Sprintf(tooLong, appTextMax)}
	}
	return s, nil
}

// appWorkWrite ist der gemeinsame Rahmen: Art (only), Kennung (Alias der App),
// Sichtbarkeit, Replay, Zusammenführen (base, app_work_merge.go), can-Flag,
// Eingabe, Schreiben, neuer Stand.
// op: appOpStart … appOpFinish; bei appOpFinish auf einem abgeschlossenen Vorgang
// 409 app_conflict statt 403.
func (h *Handler) appWorkWrite(w http.ResponseWriter, r *http.Request, only, op string, allowed func(appWorkPerms) bool,
	run func(ctx context.Context, k completionKind, id, uid string, body []byte) error) {
	kind, id := chi.URLParam(r, "type"), chi.URLParam(r, "id")
	if only != "" && kind != only {
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
		return
	}
	ctx := r.Context()
	id, err := h.appResolveID(ctx, kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "app: kennung auflösen")
		return
	}
	p, err := h.appWorkCan(r, kind, id)
	if err != nil {
		appUnavailable(w, err, kind, id, "vorgang prüfen")
		return
	}
	if op == appOpLeave && !p.See() && appIsReplay(r) { // beim ersten Mal ausgetragen, seither nicht mehr sichtbar
		appWorkLeft(w, kind, id)
		return
	}
	if appWorkDenied(w, p) {
		return
	}
	// Körper schon hier lesen (für base); seine Fehler gelten erst an der Stelle wie in Paket 2.
	body, bodyErr := io.ReadAll(io.LimitReader(r.Body, appBodyMax+1))
	var base *appBase
	if bodyErr == nil && len(body) <= appBodyMax {
		base = appParseBase(body)
	}
	if appIsReplay(r) { // schon ausgeführt: nur den Stand liefern (mit base: derselbe Hinweis)
		hint := ""
		if base != nil {
			hint = h.appReplayHint(r, op, kind, id)
		}
		h.appWorkRespondHint(w, r, kind, id, p, hint)
		return
	}
	if base != nil && h.appWorkMerge(w, r, op, kind, id, p, base, body) {
		return
	}
	if p.Closed && (op == appOpFinish || op == appOpJoin || op == appOpLeave) {
		appJSONErr(w, http.StatusConflict, "app_conflict", "Der Vorgang ist bereits abgeschlossen.")
		return
	}
	if !allowed(p) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "app_no_permission")
		return
	}
	if bodyErr != nil {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", "ungültige Daten")
		return
	}
	if len(body) > appBodyMax {
		appJSONErr(w, http.StatusRequestEntityTooLarge, "app_too_large", "app_too_large")
		return
	}
	note := ""
	if err := run(context.WithValue(ctx, appNoteKey{}, &note), completionKinds[kind], id, getUser(r).ID, body); err != nil {
		h.appWorkRunErr(w, err, kind, id)
		return
	}
	appKeepOnce(r) // geschrieben: ein erneuter Versuch ist ab jetzt ein Replay
	h.crewNote(ctx, historyRef(kind), id, crewOpText[op])
	if p, err = h.appWorkCan(r, kind, id); err != nil {
		appUnavailable(w, err, kind, id, "vorgang prüfen")
		return
	}
	if op == appOpLeave && !p.See() {
		appWorkLeft(w, kind, id)
		return
	}
	if appWorkDenied(w, p) {
		return
	}
	h.appWorkRespondHint(w, r, kind, id, p, note)
}

// appWorkRunErr beantwortet einen Fehler beim Schreiben: 404 (Teil fehlt), 409 (Konflikt), 423 (Auftrag
// inzwischen archiviert), 422 mit der Meldung des Moduls, sonst 503 (vorübergehend).
func (h *Handler) appWorkRunErr(w http.ResponseWriter, err error, kind, id string) {
	if errors.As(err, new(appNotFoundErr)) {
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
		return
	}
	var fe appForbiddenErr
	if errors.As(err, &fe) {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", fe.msg)
		return
	}
	var oe appOthersErr // andere arbeiten noch daran: nachfragen, dann mit close_others
	if errors.As(err, &oe) {
		terminalJSON(w, http.StatusConflict, map[string]any{"error": msgOthersWorking, "code": "app_conflict", "others_open": oe.names})
		return
	}
	var ce appConflictErr // inzwischen abgeschlossen oder geändert
	if errors.As(err, &ce) {
		appJSONErr(w, http.StatusConflict, "app_conflict", ce.msg)
		return
	}
	if errors.Is(err, maintenance.ErrStepGone) { // Checkliste geändert: neu laden
		appJSONErr(w, http.StatusConflict, "app_conflict", maintenance.ErrStepGone.Error())
		return
	}
	// Punkt inzwischen mit anderem Wert gespeichert (Satz mit Name und Uhrzeit) bzw. Auftrag inzwischen
	// archiviert (sonst sperrt appWorkCan schon vorher) – vor appModuleInput, das einfache Fehler als Eingabe
	// (422) liest
	var conflict *maintenance.StepConflict
	if errors.As(err, &conflict) {
		appJSONErr(w, http.StatusConflict, "app_conflict", conflict.Error())
		return
	}
	if errors.Is(err, maintenance.ErrTaskArchived) { // wie der Archivschutz der übrigen Wege: 423
		appJSONErr(w, http.StatusLocked, "app_archived", maintenance.ErrTaskArchived.Error())
		return
	}
	if msg, ok := appModuleInput(err); ok {
		appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", msg)
		return
	}
	appUnavailable(w, err, kind, id, "app: vorgang schreiben")
}

// appDecode liest JSON; ein leerer Körper ist erlaubt (alle Felder leer).
func appDecode(body []byte, v any) error {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return appInputErr{"ungültige Daten"}
	}
	return nil
}

// AppWorkStartAPI: POST …/start – Vorgang annehmen: ist niemand zugewiesen (keine
// Person, keine Gruppe), nimmt der Benutzer ihn an sich (wie „übernehmen“ in
// completionInvolved); Status „in Bearbeitung“ und Historie „work“ wie der Assistent.
func (h *Handler) AppWorkStartAPI(w http.ResponseWriter, r *http.Request) {
	h.appWorkWrite(w, r, "", appOpStart, func(p appWorkPerms) bool { return p.Start },
		func(ctx context.Context, k completionKind, id, uid string, _ []byte) error {
			// annehmen und beginnen in einem Schritt, auf dem geprüften Stand (record_recheck.go)
			var change assignees.Change
			free, begun := false, false
			ref := historyRef(k.Type)
			err := h.recheckedTx(ctx, ref, k.Table, id, uid, h.appMayWork(func() (appWorkPerms, error) { return h.appWorkCan(r, k.Type, id) }), nil,
				func(tx pgx.Tx) (err error) {
					if change, free, err = assignFreeTx(ctx, tx, ref, k.Table, id, uid, uid, false); err != nil { // samt Verlauf
						return err
					}
					begun, err = completionInProgressOn(ctx, tx, k, id)
					return err
				})
			if err != nil {
				return err
			}
			if free {
				assignees.Notify(ctx, ref, id, change, uid)
			}
			if c := crewOf(ctx); c != nil {
				if err := h.crewJoin(ctx, c, ref, k.Table, id, true, true, h.appMayWork(func() (appWorkPerms, error) { return h.appWorkCan(r, k.Type, id) })); err != nil {
					return err
				}
			}
			if !begun { // Historie „work“ nur, wenn der Vorgang dadurch begonnen wurde (nicht bei jedem Tippen)
				return nil
			}
			h.addHistory(ctx, historyRef(k.Type), id, "work", "", "", "", "Arbeit in der App begonnen", uid)
			return nil
		})
}

// AppWorkJoinAPI: POST …/join – die Person nimmt sich zusätzlich als zuständig dazu; alle bisherigen
// bleiben, die Hauptperson auch. Recht wie im Web (Bearbeiten oder beteiligt). Schon zuständig: nichts.
func (h *Handler) AppWorkJoinAPI(w http.ResponseWriter, r *http.Request) { h.appWorkJoin(w, r, true) }

// AppWorkLeaveAPI: POST …/leave – die Person nimmt sich heraus; war sie hauptzuständig, rückt die
// nächste nach. Sieht sie den Vorgang danach nicht mehr, antwortet appWorkLeft.
func (h *Handler) AppWorkLeaveAPI(w http.ResponseWriter, r *http.Request) {
	h.appWorkJoin(w, r, false)
}

func (h *Handler) appWorkJoin(w http.ResponseWriter, r *http.Request, join bool) {
	op := appOpLeave
	if join {
		op = appOpJoin
	}
	h.appWorkWrite(w, r, "", op, func(p appWorkPerms) bool { return p.Start },
		func(ctx context.Context, k completionKind, id, uid string, _ []byte) error {
			may := h.appMayWork(func() (appWorkPerms, error) { return h.appWorkCan(r, k.Type, id) })
			if c := crewOf(ctx); c != nil {
				return h.crewJoin(ctx, c, historyRef(k.Type), k.Table, id, join, false, may)
			}
			return h.joinRecord(ctx, historyRef(k.Type), k.Table, id, uid, uid, join, may)
		})
}

// appWorkLeft: ausgetragen, aber ohne Sicht auf den Vorgang – die App nimmt ihn aus ihrer Liste.
func appWorkLeft(w http.ResponseWriter, kind, id string) {
	terminalJSON(w, http.StatusOK, map[string]any{"type": kind, "id": id, "left": true})
}

// AppWorkActionAPI: POST …/actions {"text"} – Maßnahme über den Dienst des Moduls.
func (h *Handler) AppWorkActionAPI(w http.ResponseWriter, r *http.Request) {
	h.appWorkWrite(w, r, "", appOpAction, func(p appWorkPerms) bool { return p.Action },
		func(ctx context.Context, k completionKind, id, uid string, body []byte) error {
			var in struct {
				Text string `json:"text"`
			}
			if err := appDecode(body, &in); err != nil {
				return err
			}
			text, err := appText(in.Text, "Bitte eine Maßnahme eingeben.", "Die Maßnahme darf höchstens %d Zeichen haben.")
			if err != nil {
				return err
			}
			am, ok := actionModules[historyRef(k.Type)]
			if !ok || am.Add == nil {
				return errNoService
			}
			return am.Add(h, ctx, id, crewText(ctx, text), uid)
		})
}

// AppWorkCommentAPI: POST …/comments {"text"} – Kommentar (nur Ticket).
func (h *Handler) AppWorkCommentAPI(w http.ResponseWriter, r *http.Request) {
	h.appWorkWrite(w, r, "ticket", appOpComment, func(p appWorkPerms) bool { return p.Comment },
		func(ctx context.Context, _ completionKind, id, uid string, body []byte) error {
			var in struct {
				Text string `json:"text"`
			}
			if err := appDecode(body, &in); err != nil {
				return err
			}
			text, err := appText(in.Text, "Bitte einen Kommentar eingeben.", "Der Kommentar darf höchstens %d Zeichen haben.")
			if err != nil {
				return err
			}
			return commentModules["ticket"].Add(h, ctx, id, uid, crewText(ctx, text))
		})
}

// AppWorkStepAPI: POST …/steps/{stepID} {"value","done"} – Checklistenpunkt einer
// Wartung (Prüfungen des Moduls: Zahl, Länge; Abhaken bei „checkbox“). stepID ist eine
// gespeicherte Kennung oder die Vorschau-Kennung aus der Einzelansicht (StepRef); der Dienst
// löst sie auf: unbekannt/fremd → 404, Punkt inzwischen entfallen → 409 (neu laden).
func (h *Handler) AppWorkStepAPI(w http.ResponseWriter, r *http.Request) {
	stepID := chi.URLParam(r, "stepID")
	if !maintenance.IsPreviewRef(stepID) && !bareUUIDRe.MatchString(stepID) {
		appJSONErr(w, http.StatusNotFound, "app_not_found", "app_not_found")
		return
	}
	h.appWorkWrite(w, r, "maintenance", appOpStep, func(p appWorkPerms) bool { return p.Step },
		func(ctx context.Context, _ completionKind, id, uid string, body []byte) error {
			var in struct {
				Value   string `json:"value"`
				Done    bool   `json:"done"`
				Version *int   `json:"version"` // Stand, auf dem die Eingabe beruht (fehlt bei älteren Apps)
				Reset   bool   `json:"reset"`   // Anlagenwerte: Zähler getauscht/zurückgesetzt, Grund in note
				Note    string `json:"note"`
				Confirm bool   `json:"confirm"` // ungewöhnlicher Anstieg bestätigt
			}
			if err := appDecode(body, &in); err != nil {
				return err
			}
			if h.maint == nil {
				return errNoService
			}
			if h.constructionStepLocked(ctx, h.constructionSight(r), id, stepID) {
				return appForbiddenErr{msgConstructionLocked}
			}
			_, err := h.maint.SaveStepWith(maintenance.WithPrevHidden(ctx, h.prevHidden(r)), maintenance.StepSave{TaskID: id, StepRef: stepID, Value: in.Value, Done: in.Done,
				UserID: uid, Version: in.Version, Via: "app", MeterReset: in.Reset, Note: in.Note, ConfirmRise: in.Confirm,
				PlausMarkOnly: true, // die App kann die Rückfrage „Wert stimmt“ noch nicht: nur kennzeichnen
				MayReset:      h.mayResetMeter(r)})
			if errors.Is(err, maintenance.ErrStepNotFound) {
				return appNotFoundErr{}
			}
			var lower *readings.LowerError
			var rise *readings.RiseError
			switch {
			case errors.Is(err, maintenance.ErrMeterReset):
				return appInputErr{err.Error()}
			case errors.As(err, &lower):
				return appInputErr{lower.Msg}
			case errors.As(err, &rise):
				return appInputErr{rise.Msg}
			}
			return err
		})
}

// AppWorkFinishAPI: POST …/finish {"text","no_parts","root_cause"} – abschließen wie
// der Abschluss-Assistent: ein nicht leerer Text wird zuerst als Maßnahme eingetragen
// (completionAddAction), dann completionFinish (ohne Zeitbuchung). Die Prüfungen des
// Moduls (Maßnahme, Material, Ursache, Pflichtpunkte) kommen als 422 mit ihrer Meldung.
// Scheitert der Abschluss, bleibt die Maßnahme stehen (wie im Assistenten; nicht, wenn
// an der Wartung noch jemand arbeitet – dort steht sie erst mit dem Abschluss) und die
// Once wird freigegeben; ein erneuter Versuch trägt denselben Text nicht noch einmal
// ein (appSameActionRecent).
func (h *Handler) AppWorkFinishAPI(w http.ResponseWriter, r *http.Request) {
	h.appWorkWrite(w, r, "", appOpFinish, func(p appWorkPerms) bool { return p.Finish },
		func(ctx context.Context, k completionKind, id, uid string, body []byte) error {
			var in struct {
				Text      string `json:"text"`
				NoParts   bool   `json:"no_parts"`
				RootCause string `json:"root_cause"`
				// Stillstandszeit einer Störung (Minuten, leer/0 = keine) und optional der Grund (resolve_downtime.go)
				DowntimeMinutes  int    `json:"downtime_minutes"`
				DowntimeReasonID string `json:"downtime_reason_id"`
				// Wartung: abschließen, obwohl andere noch daran arbeiten (wie …/complete)
				CloseOthers bool `json:"close_others"`
			}
			if err := appDecode(body, &in); err != nil {
				return err
			}
			text, err := appText(in.Text, "", "Der Text darf höchstens %d Zeichen haben.")
			if err != nil {
				return err
			}
			cause, err := appText(in.RootCause, "", "Die Ursache darf höchstens %d Zeichen haben.")
			if err != nil {
				return err
			}
			if !h.completionService(k.Type) {
				return errNoService
			}
			// Stillstandszeit vor dem ersten Schreiben prüfen: Fehler = Abbruch, die Störung bleibt offen
			var dtPlan *completionDowntimePlan
			if k.Type == "fault" {
				var code int
				var perr error
				if dtPlan, code, perr = h.faultDowntimeCheck(r, id, in.DowntimeMinutes, in.DowntimeReasonID); perr != nil {
					msg := h.downtimeFailText(r, code, perr)
					if code == http.StatusForbidden {
						return appForbiddenErr{msg}
					}
					if code == http.StatusInternalServerError {
						return perr
					}
					return appInputErr{msg}
				}
			}
			othersOpen := func() error {
				if k.Type != "maintenance" || in.CloseOthers {
					return nil
				}
				others, err := h.maintOthersWorking(r, id, uid)
				if err != nil || len(others) == 0 {
					return err
				}
				return appOthersErr{others}
			}
			if err := othersOpen(); err != nil { // vor dem ersten Schreiben
				return err
			}
			text = crewText(ctx, text)
			done := &completionRequest{Comment: text, NoParts: in.NoParts, RootCause: cause, CloseOthers: in.CloseOthers}
			if text != "" {
				dup, err := h.appSameActionRecent(ctx, k, id, uid, text)
				if err != nil {
					return err
				}
				switch {
				case dup:
				case k.Type == "maintenance":
					done.action = text // in der Transaktion des Abschlusses
				default:
					if err := h.completionAddAction(ctx, k, id, text, uid); err != nil {
						return err
					}
				}
			}
			if err := h.completionFinish(ctx, k, id, done, uid, 0); err != nil {
				if errors.Is(err, maintenance.ErrOthersWorking) { // kam zwischen Prüfung und Abschluss dazu
					if oerr := othersOpen(); oerr != nil {
						return oerr
					}
					return errRecordChanged
				}
				if done.action != "" && maintenance.IsInputError(err) { // Angabe fehlt: Der Text bleibt wie bei den anderen Arten
					if aerr := h.completionAddAction(ctx, k, id, done.action, uid); aerr != nil {
						return aerr
					}
				}
				return err
			}
			if k.Type == "maintenance" { // die App erfasst beim Abschließen keine Zeit: Abschnitte kommen als Zeitvorschlag
				title, _, _ := h.completionRecord(ctx, k, id)
				if note := h.maintFinishSessions(ctx, k, id, title, maintOwnTime{}, getUser(r)); note != "" {
					appSetNote(ctx, note)
				}
			}
			// Ende = jetzt; scheitert das Anlegen, bleibt der Abschluss gültig (Hinweis "hint" der Antwort)
			if _, note := h.completionDowntimeCreate(context.WithoutCancel(ctx), h.requestLang(r), dtPlan, id, uid, time.Now()); note != "" {
				appSetNote(ctx, note)
			}
			return nil
		})
}

// completionService: ist der Dienst der Vorgangsart da (completionFinish braucht ihn)?
func (h *Handler) completionService(kind string) bool {
	switch kind {
	case "ticket":
		return h.tickets != nil
	case "fault":
		return h.faults != nil
	case "task":
		return h.tasks != nil
	case "maintenance":
		return h.maint != nil
	}
	return false
}

// appSameActionRecent: hat uid an diesem Vorgang in den letzten 10 Minuten schon eine
// Maßnahme mit genau diesem Text eingetragen? (Wiederholung eines gescheiterten
// Abschlusses aus der App – derselbe Text soll nicht zweimal stehen.)
func (h *Handler) appSameActionRecent(ctx context.Context, k completionKind, id, uid, text string) (bool, error) {
	am, ok := actionModules[historyRef(k.Type)]
	if !ok {
		return false, errNoService
	}
	var yes bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+am.ActionsTable+` WHERE `+am.FK+` = $1::uuid
		AND created_by = $2::uuid AND description = $3 AND created_at > NOW() - INTERVAL '10 minutes')`, id, uid, text).Scan(&yes)
	return yes, err
}

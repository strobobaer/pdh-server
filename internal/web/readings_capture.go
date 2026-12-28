package web

// Gemeinsamer Schreibweg für Messwerte von Hand (0.82.469): Einzelwert, Tankung und Ungültigsetzen. Ihn benutzen
// der Reiter „Messwerte“ der Anlage (readings_web.go, fuel_web.go), die Seiten „Erfassen“ und „Erfasste Werte“
// (equipment_capture.go, equipment_readings.go) und das Terminal (terminal_erfassen.go). Die Regeln stehen nur in
// readings.Write; hier werden Eingaben gelesen und Rückfragen gebaut. Rechte prüft der Aufrufer.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/readings"
	"pdh/internal/modules/maintenance"
)

// captureClaim läuft als Erstes in der Transaktion (Einmal-Kennung, pageOnceClaimTx); nil = ohne.
type captureClaim func(ctx context.Context, tx pgx.Tx) error

func captureErr(msg string) error { return &readings.InputError{Msg: msg} }

// captureNow: Vorbelegung des Felds „Zeitpunkt“.
func captureNow() string { return time.Now().In(workLocation).Format("2006-01-02T15:04") }

// captureAtInput: der Zeitpunkt des Formulars. at0 ist die Vorbelegung beim Laden der Seite: unverändert heißt
// „jetzt“ ("") – auch wenn die Seite lange offen war.
func captureAtInput(r *http.Request) string {
	at := r.FormValue("at")
	if at == r.FormValue("at0") {
		return ""
	}
	return at
}

// captureAt: Zeitpunkt aus dem Eingabefeld. Leer und die laufende Minute sind „jetzt“ (Nullzeit): „jetzt“ wird
// überall mit Sekunden gespeichert, sonst läge eine Tankung vor dem Zählerstand, der kurz davor eingetragen wurde.
func captureAt(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.ParseInLocation("2006-01-02T15:04", s, workLocation)
	if err != nil || t.After(time.Now().Add(5*time.Minute)) {
		return time.Time{}, captureErr("Der Zeitpunkt ist ungültig oder liegt in der Zukunft.")
	}
	if time.Since(t) <= time.Minute {
		return time.Time{}, nil
	}
	return t, nil
}

// readingInput: Formular „Wert eintragen“.
type readingInput struct {
	Field, Value, At, Note           string
	Reset, Confirm, ConfirmPlausible bool
}

func readingInputOf(r *http.Request) readingInput {
	confirm := r.FormValue("confirm") == "1"
	return readingInput{Field: r.FormValue("field"), Value: strings.TrimSpace(r.FormValue("value")), At: captureAtInput(r),
		Note: strings.TrimSpace(r.FormValue("note")), Reset: r.FormValue("reset") == "1", Confirm: confirm,
		ConfirmPlausible: confirm || r.FormValue("confirm_plausible") == "1"}
}

// saveReading trägt einen Wert ein. ask != nil: Rückfrage, es ist nichts gespeichert.
func (h *Handler) saveReading(ctx context.Context, infraID, by string, in readingInput, claim captureClaim) (ask *readingConfirm, err error) {
	if !bareUUIDRe.MatchString(in.Field) || in.Value == "" {
		return nil, captureErr("Bitte einen Wert eintragen.")
	}
	at, err := captureAt(in.At)
	if err != nil {
		return nil, err
	}
	if len([]rune(in.Note)) > 500 {
		return nil, captureErr("Der Vermerk darf höchstens 500 Zeichen haben.")
	}
	err = h.writeReading(ctx, readings.Entry{InfraID: infraID, FieldID: in.Field, Value: in.Value, MeasuredAt: at, By: by, Source: "manual",
		Typed: true, Note: in.Note, Reset: in.Reset, ConfirmRise: in.Confirm, ConfirmPlausible: in.ConfirmPlausible}, claim)
	var le *readings.LowerError
	var re *readings.RiseError
	if errors.As(err, &le) || errors.As(err, &re) {
		return &readingConfirm{FieldID: in.Field, Value: in.Value, At: in.At, Note: in.Note, Text: err.Error(), Lower: le != nil,
			Implausible: re != nil && re.Implausible}, nil
	}
	return nil, err
}

// fuelInput: Formular „Tanken“ samt Antworten auf Rückfragen (je Zähler getrennt).
type fuelInput struct {
	fuelDraft
	ConfirmKm, ConfirmHours bool
	ResetKm, ResetHours     bool
	NoteKm, NoteHours       string // Grund des Zählertauschs
}

func fuelInputOf(r *http.Request) fuelInput {
	v := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	on := func(k string) bool { return r.FormValue(k) == "1" }
	return fuelInput{fuelDraft: fuelDraft{Liters: v("liters"), Km: v("km"), Hours: v("hours"), At: captureAtInput(r), Note: v("note")},
		ConfirmKm: on("confirm_km"), ConfirmHours: on("confirm_hours"), ResetKm: on("reset_km"), ResetHours: on("reset_hours"),
		NoteKm: v("reset_note_km"), NoteHours: v("reset_note_hours")}
}

// saveFuel trägt eine Tankung ein: Zählerstände und Liter in einer Transaktion. ask != nil: Rückfrage zu einem
// Zählerstand, es ist nichts gespeichert.
func (h *Handler) saveFuel(ctx context.Context, infraID, by string, in fuelInput, claim captureClaim) (liters float64, ask *fuelConfirm, err error) {
	cfgs, err := readings.Configs(ctx, h.db, infraID, false)
	if err != nil {
		return 0, nil, err
	}
	fs := readings.FuelOf(cfgs)
	if !fs.Tankable() {
		return 0, nil, captureErr("Diese Anlage hat keine Messgröße „" + readings.FuelFieldTank + "“.")
	}
	liters, ok := readings.ParseNumber(in.Liters)
	if in.Liters == "" || !ok || liters <= 0 {
		return 0, nil, captureErr("Bitte die getankten Liter eintragen (größer als 0).")
	}
	if len([]rune(in.Note)) > 500 {
		return 0, nil, captureErr("Der Vermerk darf höchstens 500 Zeichen haben.")
	}
	at, err := captureAt(in.At)
	if err != nil {
		return 0, nil, err
	}
	if at.IsZero() {
		at = time.Now() // ein Zeitpunkt für alle Werte der Tankung
	}
	if len([]rune(in.NoteKm)) > 500 || len([]rune(in.NoteHours)) > 500 {
		return 0, nil, captureErr("Der Grund darf höchstens 500 Zeichen haben.")
	}

	type part struct {
		cfg            *readings.Config
		value, which   string
		reset, confirm bool
		note           string // Vermerk: beim getauschten Zähler dessen Grund, sonst der Vermerk der Tankung
	}
	var parts []part
	for _, p := range []struct {
		part
		absent string
	}{{part{fs.Km, in.Km, "km", in.ResetKm, in.ConfirmKm, in.NoteKm}, readings.FuelFieldKm},
		{part{fs.Hours, in.Hours, "hours", in.ResetHours, in.ConfirmHours, in.NoteHours}, readings.FuelFieldHours}} {
		if p.value == "" {
			continue
		}
		if p.cfg == nil {
			return 0, nil, captureErr("Diese Anlage hat keine Messgröße „" + p.absent + "“.")
		}
		if !p.reset || p.note == "" {
			p.note = in.Note
		}
		parts = append(parts, p.part)
	}
	parts = append(parts, part{cfg: fs.Tank, value: in.Liters, which: "km", note: in.Note})

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	if claim != nil {
		if err := claim(ctx, tx); err != nil {
			return 0, nil, err
		}
	}
	var ids []string
	for _, p := range parts {
		cfg := *p.cfg
		rid, err := readings.Write(ctx, tx, readings.Entry{InfraID: infraID, FieldID: cfg.FieldID, Value: p.value, MeasuredAt: at, By: by,
			Source: "manual", Typed: true, Note: p.note, Reset: p.reset, ConfirmRise: p.confirm, PlausMarkOnly: true, Config: &cfg})
		var le *readings.LowerError
		var re *readings.RiseError
		if errors.As(err, &le) || errors.As(err, &re) {
			// alles verwerfen (Transaktion wird zurückgerollt) und nachfragen
			return 0, &fuelConfirm{Liters: in.Liters, Km: in.Km, Hours: in.Hours, At: in.At, Note: in.Note, Text: err.Error(), Lower: le != nil,
				ResetKm: in.ResetKm, ResetHours: in.ResetHours, ConfirmKm: in.ConfirmKm, ConfirmHours: in.ConfirmHours,
				ResetNoteKm: in.NoteKm, ResetNoteHours: in.NoteHours, Which: p.which}, nil
		}
		if err != nil {
			return 0, nil, err
		}
		if rid != "" {
			ids = append(ids, rid)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	bg := context.WithoutCancel(ctx)
	for _, rid := range ids {
		h.afterReading(bg, rid, by)
	}
	return liters, nil, nil
}

// fuelFormOf: das leere Formular „Tanken“ (nil = keine Tankmenge).
func fuelFormOf(fs readings.FuelSet, at string) *fuelForm {
	if !fs.Tankable() {
		return nil
	}
	f := &fuelForm{HasKm: fs.Km != nil, HasHours: fs.Hours != nil, KmUnit: "km", HoursUnit: "h", At: at}
	if fs.Km != nil && fs.Km.Unit != "" {
		f.KmUnit = fs.Km.Unit
	}
	if fs.Hours != nil && fs.Hours.Unit != "" {
		f.HoursUnit = fs.Hours.Unit
	}
	return f
}

// fill: Eingaben nach einem Fehler wieder zeigen.
func (f *fuelForm) fill(d fuelDraft) {
	if f != nil {
		f.Liters, f.Km, f.Hours, f.Note, f.Open = d.Liters, d.Km, d.Hours, d.Note, true
		if d.At != "" { // sonst gilt weiter „jetzt“
			f.At = d.At
		}
	}
}

// writeReading speichert einen Wert in eigener Transaktion und stößt Ticket und Zählerpläne an. claim läuft als
// Erstes in der Transaktion (nil = ohne).
func (h *Handler) writeReading(ctx context.Context, e readings.Entry, claim captureClaim) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if claim != nil {
		if err := claim(ctx, tx); err != nil {
			return err
		}
	}
	id, err := readings.Write(ctx, tx, e)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.afterReading(context.WithoutCancel(ctx), id, e.By)
	return nil
}

// errVoidForeign: fremde Werte setzt nur ungültig, wer die Anlage bearbeiten darf.
var errVoidForeign = errors.New("Fremde Werte darf nur setzen, wer die Anlage bearbeiten darf.")

// mayVoidReading: eigene Werte, wer an der Anlage eintragen darf; fremde nur mit „Anlagen bearbeiten“.
func (h *Handler) mayVoidReading(r *http.Request, x readings.Reading) error {
	if x.By != getUser(r).ID && !h.hasPermRec(r, "infrastructure.edit", "infrastructure", x.InfraID) {
		return errVoidForeign
	}
	return nil
}

// voidReading setzt einen Eintrag ungültig, leert den zugehörigen Punkt eines offenen Auftrags und hält Wert, Grund
// und Person im Verlauf der Anlage fest – alles in einer Transaktion.
func (h *Handler) voidReading(ctx context.Context, x readings.Reading, uid, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" || len([]rune(reason)) > 300 {
		return captureErr("Bitte einen Grund angeben (höchstens 300 Zeichen).")
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	clear := x.TaskID != "" && x.StepID != ""
	if clear {
		if err := maintenance.LockTask(ctx, tx, x.TaskID); err != nil {
			return err
		}
	}
	if err := readings.Void(ctx, tx, x.ID, uid, reason); err != nil {
		return err
	}
	if clear {
		if err := maintenance.ClearVoidedStepTx(ctx, tx, x.TaskID, x.StepID, uid); err != nil {
			return err
		}
	}
	var name string
	if err := tx.QueryRow(ctx, `SELECT name FROM field_defs WHERE id = $1::uuid`, x.FieldID).Scan(&name); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('infrastructure', $1::uuid, 'update', $2, $3, '', $4, $5)`, x.InfraID, name, readingValue(x),
		"Messwert vom "+x.MeasuredAt.In(workLocation).Format("02.01.2006 15:04")+" ungültig gesetzt: "+reason, nullID(uid)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	h.afterReading(context.WithoutCancel(ctx), x.ID, uid)
	return nil
}

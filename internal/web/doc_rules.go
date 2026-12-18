package web

// Hilfen der Regelseiten des gemeinsamen Auslöser-Moduls: Zeitfenster und Ziele.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/docdelivery"
)

func dayText(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func intsOf(in []int32) []int {
	var out []int
	for _, v := range in {
		out = append(out, int(v))
	}
	return out
}

// int32s: nie nil, damit die Datenbank ein leeres Feld statt NULL bekommt.
func int32s(in []int) []int32 {
	out := make([]int32, 0, len(in))
	for _, v := range in {
		out = append(out, int32(v))
	}
	return out
}

// parseWDays: Wochentage 1–7 aus dem Formular, ohne Doppelte, sortiert.
func parseWDays(in []string) []int {
	var out []int
	for _, s := range in {
		if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= 7 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func checkWindow(x protoRule) error {
	var from, to time.Time
	var err error
	if x.ValidFrom != "" {
		if from, err = time.Parse("2006-01-02", x.ValidFrom); err != nil {
			return protoRefusal("Bitte „gültig ab“ als Datum angeben.")
		}
	}
	if x.ValidTo != "" {
		if to, err = time.Parse("2006-01-02", x.ValidTo); err != nil {
			return protoRefusal("Bitte „gültig bis“ als Datum angeben.")
		}
	}
	if x.ValidFrom != "" && x.ValidTo != "" && to.Before(from) {
		return protoRefusal("„Gültig bis“ liegt vor „gültig ab“.")
	}
	return nil
}

func windowOptions(lang string, sel []int) []protoOption {
	var out []protoOption
	for i, name := range protoWeekdayNames {
		out = append(out, protoOption{ID: strconv.Itoa(i + 1), Name: tr(lang, name), Selected: slices.Contains(sel, i+1)})
	}
	return out
}

// windowSummary: Zeitfenster als Anhang der Regelzeile (leer, wenn die Regel immer gilt).
func windowSummary(lang string, x protoRule) string {
	var parts []string
	switch {
	case x.ValidFrom != "" && x.ValidTo != "":
		parts = append(parts, x.ValidFrom+" – "+x.ValidTo)
	case x.ValidFrom != "":
		parts = append(parts, tr(lang, "ab")+" "+x.ValidFrom)
	case x.ValidTo != "":
		parts = append(parts, tr(lang, "bis")+" "+x.ValidTo)
	}
	if len(x.WDays) > 0 && len(x.WDays) < 7 {
		var names []string
		for _, d := range x.WDays {
			names = append(names, tr(lang, protoWeekdayNames[d-1])[:2])
		}
		parts = append(parts, strings.Join(names, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return " · " + tr(lang, "Fenster") + " " + strings.Join(parts, " ")
}

// fillTargetFields überträgt die gespeicherten Ziele in die Formularfelder.
func fillTargetFields(x *protoRule, raw string) {
	for _, t := range decodeTargets(raw) {
		switch t.Kind {
		case docdelivery.KindAttachment:
			x.TAttach = true
		case docdelivery.KindDrive:
			x.TDrive, x.TPattern = t.Drive, t.Pattern
		case docdelivery.KindPrint:
			x.TPrinter, x.TCopies = t.Printer, t.Copies
		}
	}
	if x.TCopies == 0 {
		x.TCopies = 1
	}
	if x.TPattern == "" {
		x.TPattern = "{Art}/{Jahr}/{Anlage}/{Nummer}.pdf"
	}
}

func targetSummary(lang string, x protoRule) []string {
	var out []string
	if x.TAttach {
		out = append(out, tr(lang, "Anhang an der Anlage"))
	}
	if x.TDrive != "" {
		out = append(out, tr(lang, "Netzlaufwerk")+" "+x.TPattern)
	}
	if x.TPrinter != "" {
		out = append(out, tr(lang, "Druck")+" ×"+strconv.Itoa(x.TCopies))
	}
	return out
}

// buildTargets prüft die Ziele einer Regel mit den Rechten der speichernden Person. Ohne
// Ziele außer den Empfängern bleibt es bei der Mail-Regel (nil).
func (h *Handler) buildTargets(r *http.Request, x protoRule) ([]docdelivery.Target, error) {
	ctx := r.Context()
	var extra []docdelivery.Target
	if x.TAttach {
		extra = append(extra, docdelivery.Target{Kind: docdelivery.KindAttachment})
	}
	if x.TDrive != "" {
		if !isUUIDString(x.TDrive) {
			return nil, protoRefusal("Bitte ein Netzlaufwerk wählen.")
		}
		if _, err := h.loadDrive(ctx, x.TDrive); err != nil {
			return nil, protoRefusal("Das Netzlaufwerk gibt es nicht.")
		}
		extra = append(extra, docdelivery.Target{Kind: docdelivery.KindDrive, Drive: x.TDrive, Pattern: x.TPattern})
	}
	if x.TPrinter != "" {
		if !h.hasPerm(r, permFormsPrint) {
			return nil, protoRefusal("Für Druck fehlt dir das Recht „Formulare drucken“.")
		}
		if !isUUIDString(x.TPrinter) {
			return nil, protoRefusal("Druck nur mit festem Drucker.")
		}
		if p, err := h.loadPrinter(ctx, x.TPrinter); err != nil || !p.Enabled || p.Kind != "network" {
			return nil, protoRefusal("Gedruckt wird nur auf eingerichteten Netzwerkdruckern.")
		}
		extra = append(extra, docdelivery.Target{Kind: docdelivery.KindPrint, Printer: x.TPrinter, Copies: x.TCopies})
	}
	if len(extra) == 0 {
		return nil, nil
	}
	out := extra
	if len(x.Users) > 0 || len(x.Emails) > 0 {
		out = append([]docdelivery.Target{{Kind: docdelivery.KindMail, Users: x.Users, Emails: x.Emails}}, extra...)
	}
	if err := docdelivery.ValidateAll(out); err != nil {
		return nil, protoRefusal(err.Error())
	}
	return out, nil
}

// docTargetOptions: Auswahllisten für Netzlaufwerke und Netzwerkdrucker.
func (h *Handler) docTargetOptions(ctx context.Context, x protoRule) (drives, printers []protoOption) {
	for _, d := range h.loadDrives(ctx) {
		drives = append(drives, protoOption{ID: d.ID, Name: d.Name, Selected: d.ID == x.TDrive})
	}
	if list, err := h.loadPrinters(ctx, true); err == nil {
		for _, p := range list {
			if p.Kind == "network" {
				printers = append(printers, protoOption{ID: p.ID, Name: p.Name, Selected: p.ID == x.TPrinter})
			}
		}
	}
	return drives, printers
}

var _ = json.Marshal

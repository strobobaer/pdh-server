package web

// Hilfen der Regelseiten des gemeinsamen Auslöser-Moduls: Zeitfenster und Ziele.

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"pdh/internal/modules/docdelivery"
	"pdh/internal/modules/protocol"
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
			// nach Zeichen kürzen, nicht nach Bytes (Umlaute und andere Sprachen)
			n := []rune(tr(lang, protoWeekdayNames[d-1]))
			names = append(names, string(n[:min(2, len(n))]))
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
		if x.Kind != string(protocol.KindMaintenance) {
			return nil, protoRefusal("Der Anhang an der Anlage gilt nur für Wartungsprotokolle – bitte die Art „Wartungsprotokoll“ wählen.")
		}
		extra = append(extra, docdelivery.Target{Kind: docdelivery.KindAttachment})
	}
	curDrive, curPattern := h.docRuleDrive(ctx, x.ID)
	// wie bei den Laborplänen: ein eingetragenes Laufwerk entfernt, ein neues festlegt und den Pfad am
	// Laufwerk ändert nur, wer Netzlaufwerke verwalten darf
	if x.TDrive == "" && curDrive != "" && !h.canManageRoles(r) {
		return nil, protoRefusal("Das Netzlaufwerk dieser Regel entfernen nur Personen, die Netzlaufwerke verwalten dürfen.")
	}
	if x.TDrive != "" {
		if !isUUIDString(x.TDrive) {
			return nil, protoRefusal("Bitte ein Netzlaufwerk wählen.")
		}
		d, err := h.loadDrive(ctx, x.TDrive)
		if err != nil {
			return nil, protoRefusal("Das Netzlaufwerk gibt es nicht.")
		}
		if x.TDrive != curDrive && !h.canManageRoles(r) {
			return nil, protoRefusal("Ein neues Netzlaufwerk darf nur festlegen, wer Netzlaufwerke verwalten darf.")
		}
		if x.TDrive == curDrive && x.TPattern != curPattern && !h.canManageRoles(r) {
			return nil, protoRefusal("Das Pfadmuster am Netzlaufwerk ändern nur Personen, die Netzlaufwerke verwalten dürfen.")
		}
		if !docDriveUsable(*d) {
			if x.TDrive == curDrive {
				return nil, protoRefusal("Das Netzlaufwerk dieser Regel ist nicht mehr für Import & Export freigegeben oder nur lesend. Bitte ein anderes Laufwerk oder „Nicht verwenden“ wählen – das Ziel wird nicht stillschweigend entfernt.")
			}
			return nil, protoRefusal("Das Netzlaufwerk ist nicht für Import & Export freigegeben oder nur lesend.")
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

// deliveryProblems: je Regel ein Satz über Zustellungen, die nicht in Ordnung sind (leer = nichts).
func (h *Handler) deliveryProblems(ctx context.Context, lang string) map[string]string {
	out := map[string]string{}
	rows, err := h.db.Query(ctx, `SELECT rule_id::text, state, count(*) FROM report_deliveries
		WHERE state IN ('error', 'unclear', 'skipped') GROUP BY rule_id, state ORDER BY rule_id, state`)
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("zustellungen nicht zählbar")
		return out
	}
	defer rows.Close()
	parts := map[string][]string{}
	for rows.Next() {
		var id, state string
		var n int
		if rows.Scan(&id, &state, &n) != nil {
			continue
		}
		label := map[string]string{"error": "Fehler", "unclear": "unklar", "skipped": "abgelehnt"}[state]
		parts[id] = append(parts[id], strconv.Itoa(n)+" "+tr(lang, label))
	}
	for id, p := range parts {
		out[id] = tr(lang, "Zustellungen") + ": " + strings.Join(p, ", ")
	}
	return out
}

// docRuleDrive: Laufwerk und Pfadmuster, die die gespeicherte Regel schon eingetragen hat ("" = keins).
func (h *Handler) docRuleDrive(ctx context.Context, ruleID string) (drive, pattern string) {
	if !isUUIDString(ruleID) {
		return "", ""
	}
	var raw string
	if err := h.db.QueryRow(ctx, `SELECT targets::text FROM doc_triggers WHERE id = $1::uuid`, ruleID).Scan(&raw); err != nil {
		return "", ""
	}
	for _, t := range decodeTargets(raw) {
		if t.Kind == docdelivery.KindDrive {
			return t.Drive, t.Pattern
		}
	}
	return "", ""
}

// docTargetOptions: Auswahllisten für Netzlaufwerke und Netzwerkdrucker. Laufwerke nur, wenn sie für
// Import & Export freigegeben und schreibbar sind; ein neues darf nur wählen, wer Netzlaufwerke verwaltet.
func (h *Handler) docTargetOptions(r *http.Request, lang string, x protoRule) (drives, printers []protoOption) {
	ctx := r.Context()
	current, _ := h.docRuleDrive(ctx, x.ID)
	for _, d := range h.loadDrives(ctx) {
		switch {
		case docDriveUsable(d) && (d.ID == current || h.canManageRoles(r)):
			drives = append(drives, protoOption{ID: d.ID, Name: d.Name, Selected: d.ID == x.TDrive})
		case d.ID == current:
			// eingetragen, aber nicht mehr freigegeben: sichtbar lassen, damit das Ziel nicht still entfällt
			drives = append(drives, protoOption{ID: d.ID, Name: d.Name + " (" + tr(lang, "nicht mehr freigegeben") + ")", Selected: d.ID == x.TDrive})
		}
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

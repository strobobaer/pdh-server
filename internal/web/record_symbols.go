package web

import "net/http"

// Eine Quelle für Symbole und Töne vor Einträgen in Bäumen und Listen: Vorgangsart,
// Priorität, Status-Ton und Ebene eines Knotens. Die Symbole stehen im Register
// (icons.go, /admin/icons) und sind änderbar; der Ton trägt Bedeutung und ist fest.

// recordKindDef: eine Vorgangsart. Module wie recordIcon/workKinds, IconKey im Register.
type recordKindDef struct {
	Module, Label, Plural, IconKey string
	HasPrio                        bool // Rüstzeit, Stillstand: false
}

var recordKindDefs = []recordKindDef{
	{"fault", "Störung", "Störungen", "record.fault", true},
	{"ticket", "Ticket", "Tickets", "record.ticket", true},
	{"task", "Aufgabe", "Aufgaben", "record.task", true},
	{"maintenance_task", "Wartung", "Wartung", "record.maintenance_task", true},
	{"setup", "Rüstzeit", "Rüstzeiten", "record.setup", false},
	{"downtime", "Stillstand", "Stillstände", "record.downtime", false},
	{"project", "Projekt", "Projekte", "record.project", true},
	{"kvp", "KVP-Vorschlag", "KVP", "record.kvp", false},
}

// recordKindDefOf: Eintrag zu einem Modul ("maintenance" gilt wie "maintenance_task").
func recordKindDefOf(module string) (recordKindDef, bool) {
	if module == "maintenance" {
		module = "maintenance_task"
	}
	for _, d := range recordKindDefs {
		if d.Module == module {
			return d, true
		}
	}
	return recordKindDef{}, false
}

// prioLevels: eine Stufe – Symbol im Register (Gruppe "priority"), Ton fest.
var prioLevels = map[string]struct{ IconKey, Tone, Label string }{
	"critical": {"priority.critical", "err", "Kritisch"},
	"high":     {"priority.high", "err", "Hoch"},
	"medium":   {"priority.medium", "warn", "Mittel"},
	"low":      {"priority.low", "muted", "Niedrig"},
}

// symbol: Symbol vor einem Eintrag – Klasse, Ton, Text für Bildschirmleser.
type symbol struct{ Icon, Tone, Label string }

// prioritySymbol: Symbol der Priorität; "" und unbekannte Werte ergeben ein leeres Symbol.
func prioritySymbol(lang, prio string) symbol {
	p, ok := prioLevels[prio]
	if !ok {
		return symbol{}
	}
	return symbol{Icon: iconClass(p.IconKey), Tone: p.Tone, Label: tr(lang, "Priorität") + ": " + tr(lang, p.Label)}
}

// kindSymbol: Symbol der Art in gemischten Listen. Der Ton der Priorität gilt nur für
// offene Vorgänge einer Art mit Priorität (F5); sonst bleibt das Symbol gedämpft.
func kindSymbol(lang, module, prio string, open bool) symbol {
	icon := recordIcon(module)
	def, known := recordKindDefOf(module)
	label := ""
	if known {
		label = tr(lang, def.Label)
	}
	s := symbol{Icon: icon, Tone: "muted", Label: label}
	if !known || !def.HasPrio || !open {
		return s
	}
	if p, ok := prioLevels[prio]; ok {
		s.Tone = p.Tone
		s.Label = label + ", " + tr(lang, "Priorität") + ": " + tr(lang, p.Label)
	}
	return s
}

// singleKindSymbol: Baum mit nur einer Art (F4) – das Prioritätssymbol; Arten ohne
// Priorität (und Einträge ohne gültige Stufe) zeigen das Art-Symbol gedämpft.
func singleKindSymbol(lang, module, prio string) symbol {
	if def, ok := recordKindDefOf(module); ok && def.HasPrio {
		if s := prioritySymbol(lang, prio); s.Icon != "" {
			return s
		}
	}
	return kindSymbol(lang, module, "", false)
}

// statusTone: Ton der Status-Pille (F10): "" = neutral, "accent", "warn", "err", "ok".
func statusTone(status string) string {
	switch status {
	case "in_progress", "analyzing", "running":
		return "accent"
	case "pending":
		return "warn"
	case "fault":
		return "err"
	case "resolved", "closed", "done", "completed":
		return "ok"
	}
	return ""
}

// nodeTier: Ebene eines Knotens für die Schriftstärke (F11): 1 = fett, 2 = halbfett, 0 = normal.
// group: "infra" (Anlagentyp) oder "storage" (Lagertyp).
func nodeTier(group, typ string) int {
	switch group + "." + typ {
	case "infra.building", "infra.line", "infra.group", "infra.building_part", "storage.lagerort":
		return 1
	case "infra.plant", "infra.drying_chamber", "infra.vehicle", "infra.trailer", "infra.pressure_device", "infra.hydraulic_unit", "infra.building_system", "storage.regal":
		return 2
	}
	return 0
}

// kindsBoot: Symbol und Bezeichnung je Vorgangsart für den Datenblock pdh-boot
// (PDH_BOOT.kinds, z. B. „Geöffnet“ im Menüband). Schlüssel ist das Modul der Art;
// die Bezeichnung steht deutsch da und wird im Skript über pdhT übersetzt.
func kindsBoot() map[string]map[string]string {
	out := make(map[string]map[string]string, len(recordKindDefs))
	for _, d := range recordKindDefs {
		out[d.Module] = map[string]string{"icon": recordIcon(d.Module), "label": d.Label}
	}
	return out
}

// timeKindModule: Art des Vorgangs hinter einer Zeitbuchung (Modul wie recordKindDefs);
// leer bei Zielen ohne Vorgang (Anlage, IT-Asset, Sonstiges) und bei „Produktion“.
func timeKindModule(refType, targetKind string) string {
	if targetKind != "" {
		return ""
	}
	switch refType {
	case "fault", "ticket", "task", "project":
		return refType
	case "maintenance":
		return "maintenance_task"
	}
	return ""
}

// frameOf: zeigt diese Anfrage den neuen Rahmen? Wie baseData (Wahl der Person vor der
// Firmenvorgabe, Systembenutzer immer die Firmenvorgabe), ohne die ganze BaseData zu bauen.
func (h *Handler) frameOf(r *http.Request) bool {
	u := getUser(r)
	if u.IsSystemUser {
		return h.frameFor(r.Context(), "")
	}
	return h.frameFor(r.Context(), h.userUIFrame(r.Context(), u.ID))
}

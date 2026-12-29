package web

import (
	"net/http"
	"strings"
)

// Taste „Status“ im Menüband des neuen Rahmens (0.82.327, Anwender 22.12.2026: „Dieser Button soll
// überall im Menüband sein“). Bisher stand das Menü „Status“ (Sperren, Deaktivieren, Zum Löschen
// vormerken, Endgültig löschen) nur in der Kopfleiste der Detailseite (widgets/record_meta.gohtml).
// Im neuen Rahmen steht es jetzt im Band; dort zeigt die Kopfleiste nur noch das Kennzeichen des
// Zustands. Der klassische Rahmen behält den Knopf in der Leiste.
//
// Die Aktion ist dieselbe wie immer: POST /records/state/{Modul}/{id} (RecordStateWeb) mit denselben
// Rechten (hasPermRec am Datensatz, endgültig Löschen nur der Bereichsadministrator). Das Band
// zeigt nur, was die Person darf – der Server prüft bei jedem Aufruf neu.
//
// Stammdaten mit Status: Ersatzteile (part), Lagerorte (storage), Anlagen (infrastructure),
// Hersteller & Lieferanten (business_partner) – dieselben wie masterModules.

const recStateGroupLabel = "Datensatz"

// recStateRibbon: was das Band für die Taste „Status“ braucht (ohne Datenbank).
type recStateRibbon struct {
	Module, ID         string // ID "" = nichts gewählt (Liste ohne Auswahl)
	CanEdit, CanDelete bool
	Name               string // für die Rückfrage beim Löschen
	State              recordState
	InBuild            bool   // Anlage im Bau (Hinweisseite): Taste grau
}

// recStateFor: Rechte und Zustand des gewählten Stammdatensatzes. nil = die Art hat keinen Status.
// Ohne Recht bleibt der Zustand leer (kein Hinweis auf fremde, nicht sichtbare Datensätze).
func (h *Handler) recStateFor(r *http.Request, module, id string) *recStateRibbon {
	if !masterModules[module] {
		return nil
	}
	rs := &recStateRibbon{Module: module, ID: id}
	m, ok := fieldModuleByKey(module)
	if id == "" || !ok || h.db == nil {
		rs.ID = ""
		return rs
	}
	rs.CanEdit = h.hasPermRec(r, masterEditPerm(m), module, id)
	rs.CanDelete = h.isAreaAdmin(r, module, id)
	if rs.CanEdit || rs.CanDelete {
		st, err := h.loadRecordState(r.Context(), module, id)
		if err != nil {
			rs.ID = ""
			return rs
		}
		rs.State, rs.Name = st, h.recordTitle(r.Context(), module, id)
	}
	return rs
}

// infraRecState: Status-Taste der Anlagenseiten – die gewählte Anlage (Liste und Detailseite).
func (h *Handler) infraRecState(r *http.Request, f *infraFrame) *recStateRibbon {
	if f.Locked {
		return &recStateRibbon{Module: "infrastructure", InBuild: true}
	}
	return h.recStateFor(r, "infrastructure", f.ID)
}

// stockRecState: Status-Taste der Lagerseiten – Ersatzteil bzw. Lagerort der Auswahl.
func (h *Handler) stockRecState(r *http.Request, f *stockFrame) *recStateRibbon {
	switch f.Page {
	case "parts", "part":
		return h.recStateFor(r, "part", stockPartRef(f.Sel))
	case "storage", "storage-node":
		return h.recStateFor(r, "storage", stockNodeRef(f.Sel))
	}
	return nil
}

// recStateLabel: der Zustand in Worten (Tooltip und erste Zeile des Menüs).
func recStateLabel(lang string, s recordState) (string, bool) {
	var parts []string
	if s.Locked {
		parts = append(parts, tr(lang, "Gesperrt"))
	}
	switch {
	case s.Hidden:
		parts = append(parts, tr(lang, "Ausgeblendet (noch verwendet)"))
	case s.Marked:
		parts = append(parts, tr(lang, "Zum Löschen vorgemerkt"))
	case !s.Active:
		parts = append(parts, tr(lang, "Deaktiviert"))
	}
	if len(parts) == 0 {
		return tr(lang, "Aktiv"), false
	}
	return strings.Join(parts, " · "), true
}

// recStateGroup: Gruppe „Datensatz“ mit der Taste „Status“ – nur im neuen Rahmen und nur auf
// Seiten, die einen Stammdatensatz (oder dessen Liste) zeigen. Ohne Auswahl und ohne Recht ist
// die Taste grau mit Grund, nie weg.
func recStateGroup(b *BaseData) (ribbonGroup, bool) {
	rs := b.RecState
	if !b.NewFrame || rs == nil {
		return ribbonGroup{}, false
	}
	l := func(s string) string { return tr(b.Lang, s) }
	it := ribbonItem{Key: "rec-state", Label: l("Status"), Icon: "ti-adjustments",
		Tip: l("Sperren, deaktivieren oder zum Löschen vormerken")}
	switch {
	case rs.InBuild:
		it.Why = l("Diese Anlage ist im Bau.")
	case rs.ID == "":
		it.Why = l("Erst einen Eintrag wählen – in der Liste oder im Baum.")
	case !rs.CanEdit && !rs.CanDelete:
		it.Why = l("Dafür fehlt das Recht.")
	default:
		now, odd := recStateLabel(b.Lang, rs.State)
		it.On = odd
		it.Tip = l("Status") + ": " + now
		noRight := l("Dafür fehlt das Recht.")
		entry := func(key, label, icon, action string, ok bool, why string) ribbonItem {
			e := ribbonItem{Key: "rs-" + key, Label: l(label), Icon: icon, Action: "rec-state", Arg: rs.Module + ":" + rs.ID + ":" + action}
			if !ok {
				e.Action, e.Arg, e.Why = "", "", why
			}
			return e
		}
		s := rs.State
		menu := []ribbonItem{{Key: "rs-now", Label: l("Zustand") + ": " + now, Icon: "ti-info-circle", Action: "noop", Disabled: true}}
		if s.Locked {
			menu = append(menu, entry("unlock", "Sperre aufheben", "ti-lock-open", "unlock", rs.CanEdit, noRight))
		} else {
			menu = append(menu, entry("lock", "Sperren – keine Änderungen mehr", "ti-lock", "lock", rs.CanEdit, noRight))
		}
		if s.Active && !s.Marked {
			menu = append(menu, entry("deactivate", "Deaktivieren – aus Listen ausblenden", "ti-circle-off", "deactivate", rs.CanEdit, noRight))
		} else if !s.Marked {
			menu = append(menu, entry("activate", "Wieder aktivieren", "ti-circle-check", "activate", rs.CanEdit, noRight))
		}
		if s.Marked {
			menu = append(menu, entry("unmark", "Löschvormerkung aufheben", "ti-arrow-back-up", "unmark", rs.CanEdit, noRight))
		} else if !s.Hidden {
			mk := entry("mark", "Zum Löschen vormerken", "ti-trash-x", "mark", rs.CanEdit, noRight)
			mk.Confirm = askNamed(l("Datensatz zum Löschen vormerken? Er wird sofort deaktiviert; der Bereinigungslauf löscht ihn oder blendet ihn aus, falls er noch verwendet wird."), rs.Name)
			menu = append(menu, mk)
		}
		del := entry("delete", "Endgültig löschen", "ti-trash", "delete_now", rs.CanDelete, l("Nur für Bereichsadministratoren."))
		del.Confirm = askNamed(l("Datensatz jetzt endgültig löschen? Das lässt sich nicht rückgängig machen. Wird er noch verwendet, wird er stattdessen ausgeblendet."), rs.Name)
		menu = append(menu, del)
		it.Menu = menu
	}
	return ribbonGroup{Label: l(recStateGroupLabel), Items: []ribbonItem{it}}, true
}

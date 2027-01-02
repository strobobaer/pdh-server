package rbac

import (
	"log/slog"
	"sort"
	"strings"
)

// Rechte-Hierarchie (Entwurf docs/superpowers/specs/2026-12-19-rechte-hierarchie-design.md):
// Lesen ist die unterste Stufe eines Bereichs. Jedes Tätigkeitsrecht schließt das Lesen desselben
// Bereichs in derselben Abteilung ein, der Bereichsadministrator (<bereich>.admin, siehe scope.go)
// schließt jedes Recht seines Bereichs ein, ein ausdrückliches Verbot an der Person geht immer vor.
//
// Diese Tabelle ist die einzige Stelle, an der festgelegt wird, was was einschließt. Jedes neue
// Recht wird hier eingeordnet: als Glied einer Kette (permImplies), als Spitze (<bereich>.admin)
// oder als eigenständiges Recht mit Begründung (permStandalone). TestPermHierarchyCoversAllPermissions
// schlägt sonst fehl.

// HierarchyMode: Rückfallschalter rights.hierarchy (app_settings).
type HierarchyMode int

const (
	// HierarchyReport: Prüfungen liefern das alte Ergebnis; wo die Hierarchie ein anderes
	// Ergebnis brächte, steht einmal je Prozess eine Zeile im Server-Protokoll (Vorgabe).
	HierarchyReport HierarchyMode = iota
	// HierarchyOn: die Hierarchie gilt.
	HierarchyOn
	// HierarchyOff: wie früher, keine Berechnung.
	HierarchyOff
)

// HierarchySetting: Schlüssel in app_settings.
const HierarchySetting = "rights.hierarchy"

// ParseHierarchyMode: "on" | "report" | "off"; alles andere (auch leer) gilt als „nur melden“.
func ParseHierarchyMode(v string) HierarchyMode {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "an", "1", "true":
		return HierarchyOn
	case "off", "aus", "0", "false":
		return HierarchyOff
	}
	return HierarchyReport
}

func (m HierarchyMode) String() string {
	switch m {
	case HierarchyOn:
		return "on"
	case HierarchyOff:
		return "off"
	}
	return "report"
}

// permImplies: Tätigkeitsrecht -> Rechte, die es direkt einschließt. Nur Glieder desselben Bereichs.
// Der Bereichsadministrator steht nicht hier (er folgt dem Präfix, AreaAdminKey).
var permImplies = map[string][]string{
	// Vorgänge
	"statistics.persons": {"statistics.view"}, // personenbezogene Auswertungen setzen die Statistik voraus
	"statistics.edit":    {"statistics.view"}, // wer Dashboards bearbeitet, sieht sie auch
	"faults.edit":        {"faults.view"}, "faults.resolve": {"faults.view"}, "faults.reopen": {"faults.view"},
	"tickets.edit": {"tickets.view"}, "tickets.resolve": {"tickets.view"}, "tickets.reopen": {"tickets.view"},
	"tasks.edit": {"tasks.view"}, "tasks.reopen": {"tasks.view"},
	// Kennzeichen „geplant in produktionsfreier Zeit“ (Migration 463)
	"faults.planned": {"faults.view"}, "tickets.planned": {"tickets.view"}, "tasks.planned": {"tasks.view"},
	"projects.edit":    {"projects.view"},
	// Projektbudget (Migration 483)
	"projects.budget_view": {"projects.view"}, "projects.budget_edit": {"projects.budget_view"},
	"maintenance.edit": {"maintenance.view"}, "maintenance.complete": {"maintenance.view"}, "maintenance.reopen": {"maintenance.view"},
	"setup.edit": {"setup.view"}, "setup.reopen": {"setup.view"},
	"downtime.edit": {"downtime.view"}, "downtime.reopen": {"downtime.view"},
	"kvp.manage": {"kvp.view"},
	// Formulare (forms.slides bleibt eigenständig)
	"forms.create": {"forms.view"}, "forms.print": {"forms.view"}, "forms.release": {"forms.view"}, "forms.labels": {"forms.view"},
	"forms.letterhead": {"forms.view"},
	// Design (Gemeinsamer Designer): design.view ist die Wurzel; design.admin folgt dem Präfix
	"design.edit": {"design.view"}, "design.release": {"design.view"}, "design.delete": {"design.edit"},
	"design.dashboards_global": {"design.view"},
	// Anlagen, IT, Lager, Beschaffung, Stammdaten
	"infrastructure.edit": {"infrastructure.view"}, "infrastructure.obligations": {"infrastructure.view"},
	"infrastructure.readings": {"infrastructure.view"}, "infrastructure.cyber": {"infrastructure.view"},
	"equipment.admin": {"equipment.view"}, // Betriebsmittel (Migration 531)
	"infrastructure.watch": {"infrastructure.view"}, "infrastructure.statistics": {"infrastructure.view"},
	"it.edit":              {"it.view"}, "it.categories": {"it.view"}, "it.netsync": {"it.view"},
	"it.messages": {"it.view"}, // Geräte-Meldungen (Syslog, Migration 486)
	"inventory.create": {"inventory.view"}, "inventory.edit": {"inventory.view"}, "inventory.book": {"inventory.view"},
	"inventory.correct": {"inventory.view"}, "inventory.storno": {"inventory.view"}, "inventory.audit": {"inventory.view"},
	"inventory.review":      {"inventory.view"},
	"inventory.bom":         {"inventory.view"}, // Stücklisten pflegen (part_boms.go)
	"procurement.contracts": {"procurement.view"}, "procurement.kanban": {"procurement.view"}, "procurement.order": {"procurement.view"},
	"procurement.purchase": {"procurement.view"}, "procurement.receive": {"procurement.view"}, "procurement.invoice": {"procurement.view"},
	"directory.edit": {"directory.view"}, "directory.credentials": {"directory.view"},
	"gauges.edit": {"gauges.view"}, "gauges.issue": {"gauges.view"}, "gauges.calibrate": {"gauges.view"},
	"tooling.change": {"tooling.view"}, "tooling.sharpen": {"tooling.view"}, "tooling.retire": {"tooling.view"}, "tooling.edit": {"tooling.view"},
	"lab.edit": {"lab.view"}, "lab.test": {"lab.view"}, "lab.release": {"lab.view"},
	"legal.edit": {"legal.view"},
	"ms.edit":    {"ms.view"}, "ms.manage": {"ms.view"}, "ms.approve": {"ms.view"},
	"energy.edit": {"energy.view"}, "energy.thresholds": {"energy.view"},
	"esppdh.edit": {"esppdh.view"}, "esppdh.ota": {"esppdh.view"}, "esppdh.templates": {"esppdh.view"},
	"sync.edit": {"sync.view"}, "sync.run": {"sync.view"},
	"datanet.edit": {"datanet.view"},
	"shifts.edit":  {"shifts.view"}, "shifts.duties": {"shifts.view"},
	"attendance.edit":     {"attendance.view"},
	"people.cards.delete": {"people.cards.view"}, // Karten löschen schließt die Seite „Karten“ ein (user_cards.go)
	"people.cards.add":    {"people.cards.view"}, // Karten anlernen (Benutzerseite) ebenso
	"hmi.manage":          {"hmi.view"}, "hmi.control": {"hmi.view"},
	"import.write": {"import.read"}, "import.execute": {"import.read"}, "import.tia": {"import.read"},
	"export.write": {"export.read"}, "export.execute": {"export.read"},
	"printers.manage": {"printers.use"},
	// Unter-Administratoren der Verwaltung schließen ihr Grundrecht ein
	"system.network_admin": {"system.network"}, "system.certs_admin": {"system.certs"},
	"system.snmp_admin": {"system.snmp"}, "system.file_mirror_admin": {"system.file_mirror"},
	"system.nextcloud_drives_write": {"system.nextcloud_drives"},
	"system.service_update_run":     {"system.service_update"}, // Zusatzdienste aktualisieren schließt das Sehen der Updates ein
	"system.warp":                   {"system.network"},        // Zugang für Cloudflare-Geräte schalten schließt die Seite ein
	"system.load_manage":            {"system.load_view"},      // Warnungen einstellen schließt das Ansehen der Auslastung ein
	// Messenger: Einrichten und Sperren schließen das Ansehen der Kopplungen ein (messenger.use ist eigenständig)
	"vault.manage":    {"vault.view"}, // Zugänge verwalten schließt das Ansehen des Zustands ein
	"messenger.setup": {"messenger.view"}, "messenger.block": {"messenger.view"},
	// per Chat melden und kommentieren setzt die eigene Kopplung voraus (am Datensatz zählt zusätzlich das Recht des Vorgangs)
	"messenger.report": {"messenger.use"},
}

// permStandalone: Rechte ohne Kette – mit Begründung (Entwurf 3.3 und Bereiche ohne Leserecht).
var permStandalone = map[string]string{
	"users.extra_role_admin":      "Zusatzrolle Administrator vergeben: Außenwirkung, nur überall und nur für die Rolle admin ohne Stammabteilung",
	"users.extra_role_keyuser":    "Zusatzrolle Keyuser vergeben: eigenständig (die Vorgesetzten der Abteilung dürfen es auch ohne dieses Recht)",
	"system.tree_order":           "Verwaltungsbaum ordnen: gilt für alle, nur überall; verschiebt nur Einträge und gibt keine Sicht",
	"system.pgadmin_sso":          "pgAdmin-Anmeldung über das PDH: öffnet die Datenbank-Verwaltung ohne zweite Anmeldung, nur überall und nur ausdrücklich",
	"forms.slides":                "Öffentliche Anzeige ohne Anmeldung: nur ausdrücklich, nur überall",
	"services.view":               "Dienste: nur Lesestufe, es gibt kein Tätigkeitsrecht darüber",
	"services.terminal":           "Shell auf dem Linux-Host: nur einzeln, nur überall",
	"tooling.view":                "Bereich Werkzeuge: eigene Lesestufe des Werkzeugarchivs (Migration 549)",
	"tooling.cost_view":           "Arbeitszeit in Euro: lässt den Stundensatz erkennen, nur ausdrücklich; wirkt nur zusammen mit tooling.view und gibt selbst keine Sicht auf Werkzeuge",
	"equipment.view":              "Bereich Betriebsmittel: eigene Lesestufe seiner Seiten; am einzelnen Gerät gelten weiter infrastructure.* und das Recht für Messwerte",
	"lab.request":                 "Antrag stellen: schließt nicht ein, alle Prüfaufträge der Abteilung zu sehen",
	"messenger.use":               "eigene Kanäle koppeln („Meine Kanäle“): betrifft nur die eigene Person, geht an alle Rollen und schließt kein Ansehen fremder Kopplungen ein",
	"profile.start_choice":        "Startseite und Rücksprung nach Leerlauf selbst wählen (Mein Konto): betrifft nur die eigene Person, geht an alle Rollen und schließt kein Ansehen fremder Daten ein",
	"profile.saver_choice":        "Bildschirmschoner für sich selbst ein- oder ausschalten: betrifft nur die eigene Person, geht an alle Rollen und schließt kein Ansehen fremder Daten ein",
	"app.use":                     "Zugang eines Telefons",
	"app.create":                  "App: keine Lesestufe, eigener Zugang",
	"app.cockpit":                 "App: eigene Funktion",
	"app.desktop":                 "App: unter der Adresse der Web-App das volle PDH öffnen; gibt selbst keine Sicht auf Daten",
	"app.sensors.view":            "App: eigene Sensorsicht",
	"app.forms":                   "App: eigener Zugang; Sicht und Ausfüllen verlangen zusätzlich forms.view",
	"mcp.use":                     "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.write":                   "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.connect":                 "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.work":                    "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.maintenance":             "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.stock":                   "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.time":                    "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.setup":                   "KI-Zugang: Außenwirkung, bewusst vergeben",
	"mcp.read_external":           "KI-Zugang: Daten gehen an den KI-Anbieter, nur ausdrücklich",
	"vault.use":                   "eigener Zugang zum Kennwort-Tresor: betrifft nur die eigene Person, bewusst vergeben, schließt kein Ansehen fremder Zugänge ein",
	"vpn.use":                     "Eigene Zugänge ins Maschinennetz: bewusst vergeben",
	"vpn.manage":                  "Eigene Zugänge ins Maschinennetz: bewusst vergeben",
	"hmi.kiosk":                   "Kennzeichen von Geräten, keine Lesestufe",
	"terminal.selectable":         "Kennzeichen von Geräten, keine Lesestufe",
	"terminal.test":               "Prüfzugang am Terminal",
	"printers.pages":              "PDF-Unterlagen und Kanban-Karten an Netzwerkdrucker senden: gilt für sich, schließt Etiketten (printers.use) bewusst nicht ein",
	"terminal.slides.edit":        "abgelöst durch forms.slides (Migration 416), nirgends mehr geprüft",
	"esppdh.values":               "Eigenes Leserecht für Sensorwerte am Terminal",
	"attendance.correct_own":      "betrifft nur die eigene Person",
	"absences.request":            "betrifft nur die eigene Person",
	"absences.approve":            "Abwesenheit: Bereich ohne Leserecht",
	"absences.view_all":           "Lesestufe für fremde Daten, nichts schließt sie ein",
	"timetracking.view_all":       "Lesestufe für fremde Daten, nichts schließt sie ein",
	"bm.issue":                    "Betriebsmittelausgabe: Bereich ohne Leserecht",
	"bm.order":                    "Betriebsmittelausgabe: Bereich ohne Leserecht",
	"bm.approve":                  "Betriebsmittelausgabe: Bereich ohne Leserecht",
	"leitstand.manage":            "Leitstand: Bereich ohne Leserecht",
	"leitstand.upload":            "Leitstand: Bereich ohne Leserecht",
	"infrastructure.construction": "Sonderrecht des Projektmodus, wirkt nur zusammen mit einem Fachrecht",
	"infrastructure.invest":       "Sonderrecht des Projektmodus, wirkt nur zusammen mit einem Fachrecht",
	"screensaver.assign":          "Bildschirmschoner: Bereich ohne Leserecht",
	"screensaver.release":         "Bildschirmschoner: Bereich ohne Leserecht",
	"screensaver.windows":         "Bildschirmschoner: Bereich ohne Leserecht",
	"devices.admin":               "Geräteidentitäten: nur Administratoren",
	"mailin.review":               "E-Mail-Eingang: Prüfliste ansehen und entscheiden – ein einziges Tätigkeitsrecht, es gibt keine Lesestufe darunter (der Bereichsadministrator mailin.admin schließt es ein)",
	"branding.sounds":             "Klänge hochladen (Verwaltung → Gestaltung): eigenes Recht, nur überall; das Lesen der Gestaltung (system.ui_defaults) liegt in der Gruppe system und lässt sich nicht verketten",
	"calendar.view":               "Einzelrecht ohne Bereich",
	"statistics.view":             "Einzelrecht ohne Bereich",
	"statistics.wall":             "Wandbildschirm: eigenes Recht des Terminal-Benutzers, sieht nur freigegebene Dashboards und braucht kein Leserecht",
	"categories.manage":           "Einzelrecht ohne Bereich",
	"chat.use":                    "Einzelrecht ohne Bereich",
	"company.edit":                "Einzelrecht ohne Bereich",
	"costcenters.manage":          "Einzelrecht ohne Bereich",
	"fieldsets.manage":            "Einzelrecht ohne Bereich",
	"fieldsets.options":           "Einzelrecht ohne Bereich",
	"m365.templates.manage":       "Einzelrecht ohne Bereich",
	"pki.manage":                  "Einzelrecht ohne Bereich",
	"support.manage":              "Einzelrecht ohne Bereich",
	"trainings.manage":            "Einzelrecht ohne Bereich",
	"users.private_data":          "Einzelrecht ohne Bereich",
	"users.system":                "Einzelrecht ohne Bereich",
	"work.board_move":             "Einzelrecht ohne Bereich",
	"due.view":                    "Verschobene Fälligkeiten: eigenes Leserecht; die Liste zeigt ohnehin nur sichtbare Vorgänge",
	"labels.design":               "abgelöst durch forms.labels, nirgends mehr geprüft",
	"protocols.admin":             "abgelöst durch forms.*, nirgends mehr geprüft",
	"protocols.create":            "abgelöst durch forms.*, nirgends mehr geprüft",
	"protocols.release":           "abgelöst durch forms.*, nirgends mehr geprüft",
	"protocols.send":              "abgelöst durch forms.*, nirgends mehr geprüft",
	"protocols.view":              "abgelöst durch forms.*, nirgends mehr geprüft",
}

// standaloneByPrefix: ganze Gruppen ohne Kette (Verwaltung und Bereichs-Anzeige).
var standaloneByPrefix = map[string]string{
	"system":  "Verwaltung: keine gemeinsame Lesestufe, kein Sammelrecht system.admin",
	"bereich": "blendet nur Bereiche der Seitenleiste aus, nie Teil einer Kette",
}

// impliedBy: Recht -> alle Rechte, die es direkt oder über mehrere Stufen einschließen
// (ohne den Bereichsadministrator, der folgt dem Präfix).
var impliedBy = func() map[string][]string {
	closure := map[string]map[string]bool{}
	var walk func(from, cur string, seen map[string]bool)
	walk = func(from, cur string, seen map[string]bool) {
		for _, nxt := range permImplies[cur] {
			if seen[nxt] {
				continue
			}
			seen[nxt] = true
			if closure[nxt] == nil {
				closure[nxt] = map[string]bool{}
			}
			closure[nxt][from] = true
			walk(from, nxt, seen)
		}
	}
	for from := range permImplies {
		walk(from, from, map[string]bool{from: true})
	}
	out := map[string][]string{}
	for perm, set := range closure {
		for k := range set {
			out[perm] = append(out[perm], k)
		}
		sort.Strings(out[perm])
	}
	return out
}()

// Impliers: alle Rechte, aus denen sich perm ergibt (perm selbst, die Tätigkeitsrechte, die es
// einschließen, und der Bereichsadministrator) – z. B. für `p.key = ANY($1)` in Empfängerlisten.
func Impliers(perm string) []string {
	out := []string{perm}
	out = append(out, impliedBy[perm]...)
	if admin := AreaAdminKey(perm); admin != "" {
		out = append(out, admin)
	}
	return out
}

// HierarchyMode: aktueller Schalter (aus der Datenbank geladen).
func (s *Service) HierarchyMode() HierarchyMode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hierMode
}

// SetHierarchyMode setzt den Schalter im Zwischenspeicher (Tests; sonst RefreshCache).
func (s *Service) SetHierarchyMode(m HierarchyMode) {
	s.mu.Lock()
	s.hierMode = m
	s.mu.Unlock()
}

// EffectiveImpliers: wie Impliers, aber nur, wenn die Hierarchie wirkt; sonst nur perm selbst
// (so verhalten sich die Empfängerlisten wie vorher, solange sie „nur melden“ oder aus ist).
func (s *Service) EffectiveImpliers(perm string) []string {
	if s.HierarchyMode() == HierarchyOn {
		return Impliers(perm)
	}
	return []string{perm}
}

// ImpliedVia: hat die Person perm selbst (direct) und über welche Rechte zusätzlich (via, nur bei
// wirkender Hierarchie). Für die Anzeige „durch ‚…‘“. userID "" prüft nur die Rolle.
func (s *Service) ImpliedVia(userID, roleKey, perm string) (direct bool, via []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	direct = s.hasDirect(userID, roleKey, perm)
	if s.hierMode != HierarchyOn || s.deniedLocked(userID, perm) {
		return direct, nil
	}
	cands := append([]string(nil), impliedBy[perm]...)
	if admin := AreaAdminKey(perm); admin != "" {
		cands = append(cands, admin)
	}
	for _, k := range cands {
		if s.hasDirect(userID, roleKey, k) {
			via = append(via, k)
		}
	}
	return direct, via
}

// hasDirect: hat die Person das Recht ausdrücklich (Einzelrecht vor Rolle), ohne Ableitung.
func (s *Service) hasDirect(userID, roleKey, key string) bool {
	if o, ok := s.userOverrides[userID][key]; ok && userID != "" {
		return o.Granted
	}
	_, ok := s.permCache[roleKey][key]
	return ok
}

func (s *Service) deniedLocked(userID, key string) bool {
	o, ok := s.userOverrides[userID][key]
	return ok && userID != "" && !o.Granted
}

// reportWiden schreibt einmal je Prozess, Person und Recht eine Zeile, wenn die Hierarchie ein
// Ergebnis ändern würde (Modus „nur melden“).
func (s *Service) reportWiden(userID, roleKey, perm string) {
	key := userID + "|" + roleKey + "|" + perm
	s.repMu.Lock()
	if s.reported == nil {
		s.reported = map[string]bool{}
	}
	if s.reported[key] || len(s.reported) > 20000 {
		s.repMu.Unlock()
		return
	}
	s.reported[key] = true
	s.repMu.Unlock()
	slog.Info("Rechte-Hierarchie: würde neu erlauben", "person", userID, "rolle", roleKey, "recht", perm)
}

// widens: erlaubt das neue Ergebnis mehr als das alte?
func widens(oldAll bool, oldDepts []string, newAll bool, newDepts []string) bool {
	if oldAll {
		return false
	}
	if newAll {
		return true
	}
	have := map[string]bool{}
	for _, d := range oldDepts {
		have[d] = true
	}
	for _, d := range newDepts {
		if !have[d] {
			return true
		}
	}
	return false
}

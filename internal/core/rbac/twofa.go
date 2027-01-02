package rbac

import "strings"

// Ohne zweiten Faktor wirken nur die Rechte in der eigenen Stammabteilung (Entwurf Zwei-Faktor, 0.82.469).
//
// Eine so beschränkte Sitzung trägt eine markierte Rolle: Limit(rolle, stammabteilung). Alle Rechteprüfungen laufen
// über Scope und sind damit ohne weiteres Zutun beschränkt; Vergleiche „Rolle == admin“ greifen nicht (streng),
// Rang 0 (verwaltet niemanden). Die Marke wird nie gespeichert (BaseRole beim Schreiben).

const limitMark = "|1f|"

// Limit markiert die Rolle als beschränkt auf die Stammabteilung home ("" = keine).
func Limit(roleKey, home string) string {
	if IsLimited(roleKey) {
		return roleKey
	}
	return roleKey + limitMark + home
}

// IsLimited: trägt die Rolle die Marke?
func IsLimited(roleKey string) bool { return strings.Contains(roleKey, limitMark) }

// BaseRole: die Rolle ohne Marken (auch die des Team-Geräts, crew.go).
func BaseRole(roleKey string) string {
	base, _, _ := strings.Cut(roleKey, crewMark)
	base, _, _ = strings.Cut(base, limitMark)
	return base
}

// Jedes Recht steht in genau einer der beiden Listen (TestTwoFactorCoversAllPermissions liest die Migrationen). Was in
// keiner steht – ein neues, noch nicht eingeordnetes Recht –, wirkt ohne zweiten Faktor nicht.

// limitedAllowed: Rechte an Datensätzen mit Abteilung und Eigenes; dazu die Schnellanmeldung (system.override).
var limitedAllowed = map[string]bool{
	"absences.admin": true, "absences.approve": true, "absences.request": true, "absences.view_all": true,
	"app.cockpit": true, "app.create": true, "app.desktop": true, "app.forms": true, "app.sensors.view": true, "app.use": true,
	"attendance.correct_own": true, "attendance.edit": true, "attendance.view": true, "bereich.anlagen": true,
	"bereich.betriebsmittel": true, "bereich.daten": true, "bereich.design": true, "bereich.dienste": true,
	"bereich.labor": true, "bereich.material": true, "bereich.messmittel": true, "bereich.planung": true,
	"bereich.verwaltung": true, "bereich.vorgaenge": true, "bereich.werkzeuge": true, "bereich.wissen": true, "bm.admin": true, "bm.approve": true,
	"bm.issue": true, "bm.order": true, "calendar.view": true, "chat.use": true, "design.admin": true,
	"design.dashboards_global": true, "design.delete": true, "design.edit": true, "design.release": true,
	"design.view": true, "downtime.admin": true, "downtime.edit": true, "downtime.reopen": true, "downtime.view": true,
	"due.view": true, "energy.admin": true, "energy.edit": true, "energy.thresholds": true, "energy.view": true,
	"equipment.admin": true, "equipment.view": true, "esppdh.admin": true, "esppdh.edit": true, "esppdh.ota": true, "esppdh.templates": true,
	"esppdh.values": true, "esppdh.view": true, "export.execute": true, "export.read": true, "export.write": true,
	"faults.admin": true, "faults.edit": true, "faults.planned": true, "faults.reopen": true, "faults.resolve": true,
	"faults.view": true, "forms.admin": true, "forms.create": true, "forms.labels": true, "forms.letterhead": true,
	"forms.print": true, "forms.release": true, "forms.slides": true, "forms.view": true, "gauges.admin": true,
	"gauges.calibrate": true, "gauges.edit": true, "gauges.issue": true, "gauges.view": true,
	"hmi.control": true, "hmi.kiosk": true, "hmi.manage": true, "hmi.view": true, "infrastructure.admin": true,
	"infrastructure.construction": true, "infrastructure.cyber": true, "infrastructure.edit": true,
	"infrastructure.invest": true, "infrastructure.obligations": true, "infrastructure.readings": true,
	"infrastructure.statistics": true, "infrastructure.view": true, "infrastructure.watch": true,
	"inventory.admin": true, "inventory.audit": true, "inventory.bom": true, "inventory.book": true,
	"inventory.correct": true, "inventory.create": true, "inventory.edit": true, "inventory.review": true,
	"inventory.storno": true, "inventory.view": true, "it.admin": true, "it.categories": true, "it.edit": true,
	"it.messages": true, "it.netsync": true, "it.view": true, "kvp.admin": true, "kvp.manage": true, "kvp.view": true,
	"lab.admin": true, "lab.edit": true, "lab.release": true, "lab.request": true, "lab.test": true, "lab.view": true,
	"legal.admin": true, "legal.edit": true, "legal.view": true, "leitstand.admin": true, "leitstand.manage": true,
	"leitstand.upload": true, "maintenance.admin": true, "maintenance.complete": true, "maintenance.edit": true,
	"maintenance.reopen": true, "maintenance.view": true, "mcp.connect": true, "mcp.use": true, "mcp.work": true,
	"mcp.maintenance": true, "mcp.stock": true, "mcp.time": true,
	"mcp.write": true, "messenger.report": true, "messenger.use": true, "messenger.view": true,
	"ms.admin": true, "ms.approve": true, "ms.edit": true, "ms.manage": true, "ms.view": true,
	"printers.manage": true, "printers.pages": true, "printers.use": true, "procurement.admin": true, "procurement.contracts": true,
	"procurement.invoice": true, "procurement.kanban": true, "procurement.order": true, "procurement.purchase": true,
	"procurement.receive": true, "procurement.view": true, "profile.saver_choice": true, "profile.start_choice": true,
	"projects.admin": true, "projects.budget_edit": true, "projects.budget_view": true, "projects.edit": true,
	"projects.view": true, "protocols.admin": true, "protocols.create": true, "protocols.release": true,
	"protocols.send": true, "protocols.view": true, "screensaver.assign": true, "screensaver.release": true,
	"screensaver.windows": true, "setup.admin": true, "setup.edit": true, "setup.reopen": true, "setup.view": true,
	"shifts.admin": true, "shifts.duties": true, "shifts.edit": true, "shifts.view": true, "statistics.edit": true,
	"statistics.persons": true, "statistics.view": true, "statistics.wall": true, "system.override": true,
	"tasks.admin": true, "tasks.edit": true, "tasks.planned": true, "tasks.reopen": true, "tasks.view": true,
	"tooling.admin": true, "tooling.change": true, "tooling.cost_view": true, "tooling.edit": true, "tooling.retire": true, "tooling.sharpen": true, "tooling.view": true,
	"terminal.selectable": true, "terminal.slides.edit": true, "terminal.test": true, "tickets.admin": true,
	"tickets.edit": true, "tickets.planned": true, "tickets.reopen": true, "tickets.resolve": true,
	"tickets.view": true, "timetracking.admin": true, "timetracking.view_all": true, "trainings.manage": true,
	"work.board_move": true,
}

// limitedDenied: Verwaltungsrechte und Rechte ohne Abteilungsbezug – ohne zweiten Faktor gesperrt.
var limitedDenied = map[string]bool{
	"app.admin": true, "branding.sounds": true, "categories.manage": true, "company.edit": true,
	"costcenters.manage": true, "datanet.admin": true, "datanet.edit": true, "datanet.view": true,
	"devices.admin": true, "directory.admin": true, "directory.credentials": true, "directory.edit": true,
	"directory.view": true, "fieldsets.manage": true, "fieldsets.options": true, "import.execute": true,
	"import.read": true, "import.tia": true, "import.write": true, "labels.design": true, "m365.templates.manage": true,
	"mailin.admin": true, "mailin.review": true, "mcp.admin": true, "mcp.read_external": true, "mcp.setup": true,
	"messenger.admin": true, "messenger.block": true, "messenger.setup": true, "people.admin": true,
	"people.cards.add": true, "people.cards.delete": true, "people.cards.view": true, "pki.manage": true,
	"services.admin": true, "services.terminal": true, "services.view": true, "support.manage": true,
	"sync.admin": true, "sync.edit": true, "sync.run": true, "sync.view": true, "system.admin_home_switch": true, "system.attachments_cleanup": true,
	"system.backup": true, "system.certs": true, "system.certs_admin": true, "system.cleanup": true,
	"system.cloudflare": true, "system.defaults": true, "system.directory_sync": true, "system.file_mirror": true,
	"system.file_mirror_admin": true, "system.load_manage": true, "system.load_view": true, "system.logs": true,
	"system.maintenance_abort": true, "system.maintenance_window": true, "system.manage_roles": true,
	"system.manage_users": true, "system.network": true, "system.network_admin": true, "system.nextcloud_drives": true,
	"system.nextcloud_drives_write": true, "system.nextcloud_sync": true, "system.omada": true,
	"system.os_update": true, "system.pgadmin_sso": true, "system.security": true, "system.server_config": true,
	"system.service_update": true, "system.service_update_run": true, "system.snmp": true, "system.snmp_admin": true,
	"system.ssh": true, "system.sso": true, "system.tree_order": true, "system.ui_defaults": true, "system.unifi": true,
	"system.warp": true,
	"users.extra_role_admin": true, "users.extra_role_keyuser": true, "users.private_data": true, "users.system": true,
	"vault.admin": true, "vault.manage": true, "vault.use": true, "vault.view": true,
	"vpn.manage": true, "vpn.use": true,
}

// limitedOwn: gelten auch ohne Stammabteilung – Eigenes und was ohne Abteilung für jeden gilt.
var limitedOwn = map[string]bool{"chat.use": true, "app.use": true, "absences.request": true, "messenger.use": true}

func limitedMay(perm string) bool { return limitedAllowed[perm] && !limitedDenied[perm] }

func ownPerm(perm string) bool {
	return limitedOwn[perm] || strings.HasPrefix(perm, "bereich.") || strings.HasPrefix(perm, "profile.")
}

// restrict (unter s.mu): das berechnete Recht auf die Stammabteilung schneiden.
func (s *Service) restrictLocked(perm, home string, all bool, depts []string) (bool, []string) {
	if !limitedMay(perm) || (!all && len(depts) == 0) {
		return false, nil
	}
	if home == "" {
		if ownPerm(perm) {
			return false, []string{noDepartment}
		}
		return false, nil
	}
	if all {
		return false, []string{home}
	}
	var out []string
	for _, d := range depts {
		switch {
		case s.belowLocked(d, home):
			out = append(out, d)
		case s.belowLocked(home, d):
			out = append(out, home)
		}
	}
	return false, out
}

// noDepartment: Kennung, die keine Abteilung ist – „Recht vorhanden, aber nirgends in einer Abteilung“.
const noDepartment = "00000000-0000-0000-0000-000000000000"

// belowLocked: liegt dept in root (oder ist es root)?
func (s *Service) belowLocked(dept, root string) bool {
	seen := map[string]bool{}
	for d := dept; d != "" && !seen[d]; d = s.deptParent[d] {
		seen[d] = true
		if d == root {
			return true
		}
	}
	return false
}

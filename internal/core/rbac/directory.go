package rbac

import "strings"

// Schnittstelle domainctl ↔ PDH: Geschützt ist, wer Benutzer, Rollen, Anmeldung, Server, Sicherung oder
// Core-Einstellungen verwalten darf (auch über Einzel- und Abteilungsrechte). Solche Konten und Rollen kann
// die Schnittstelle weder ändern, sperren, verknüpfen noch vergeben. Maßgeblich ist die Positivliste
// directorySafeKeys: Was nicht darin steht – auch jedes neue Recht –, schützt.

// DirectorySafe: Das Recht gehört zur täglichen Arbeit und macht ein Konto nicht geschützt.
func DirectorySafe(perm string) bool { return directorySafeKeys[perm] }

func directoryKeySet(list string) map[string]bool {
	m := map[string]bool{}
	for _, k := range strings.Fields(list) {
		m[k] = true
	}
	return m
}

// Rechte der täglichen Arbeit.
var directorySafeKeys = directoryKeySet(`
	absences.approve absences.request absences.view_all
	app.cockpit app.create app.desktop app.forms app.sensors.view app.use
	attendance.correct_own attendance.edit attendance.view
	bereich.anlagen bereich.betriebsmittel bereich.daten bereich.design bereich.dienste bereich.labor bereich.material bereich.messmittel bereich.planung bereich.verwaltung bereich.vorgaenge bereich.werkzeuge bereich.wissen
	bm.approve bm.issue bm.order
	calendar.view
	categories.manage
	chat.use
	costcenters.manage
	datanet.view
	design.dashboards_global design.delete design.edit design.release design.view
	directory.credentials directory.edit directory.view
	downtime.edit downtime.reopen downtime.view
	due.view
	energy.edit energy.thresholds energy.view
	equipment.view
	esppdh.edit esppdh.ota esppdh.templates esppdh.values esppdh.view
	export.execute export.read export.write
	faults.edit faults.planned faults.reopen faults.resolve faults.view
	fieldsets.manage fieldsets.options
	forms.create forms.labels forms.letterhead forms.print forms.release forms.slides forms.view
	gauges.calibrate gauges.edit gauges.issue gauges.view
	hmi.control hmi.kiosk hmi.manage hmi.view
	import.execute import.read import.tia import.write
	infrastructure.construction infrastructure.cyber infrastructure.edit infrastructure.invest infrastructure.obligations infrastructure.readings infrastructure.statistics infrastructure.view infrastructure.watch
	inventory.audit inventory.bom inventory.book inventory.correct inventory.create inventory.edit inventory.review inventory.storno inventory.view
	it.categories it.edit it.messages it.netsync it.view
	kvp.manage kvp.view
	lab.edit lab.release lab.request lab.test lab.view
	labels.design
	legal.edit legal.view
	leitstand.manage leitstand.upload
	m365.templates.manage
	mailin.review
	maintenance.complete maintenance.edit maintenance.reopen maintenance.view
	mcp.connect mcp.maintenance mcp.read_external mcp.stock mcp.time mcp.use mcp.work mcp.write
	messenger.report messenger.use messenger.view
	ms.approve ms.edit ms.manage ms.view
	printers.pages printers.use
	procurement.contracts procurement.invoice procurement.kanban procurement.order procurement.purchase procurement.receive procurement.view
	profile.saver_choice profile.start_choice
	projects.budget_edit projects.budget_view projects.edit projects.view
	protocols.create protocols.release protocols.send protocols.view
	screensaver.assign screensaver.release
	services.view
	setup.edit setup.reopen setup.view
	shifts.duties shifts.edit shifts.view
	statistics.edit statistics.persons statistics.view statistics.wall
	support.manage
	sync.view
	tasks.edit tasks.planned tasks.reopen tasks.view
	terminal.selectable terminal.slides.edit terminal.test
	tickets.edit tickets.planned tickets.reopen tickets.resolve tickets.view
	timetracking.view_all
	tooling.change tooling.cost_view tooling.edit tooling.retire tooling.sharpen tooling.view
	trainings.manage
	vpn.use
	work.board_move
`)

// Ausdrücklich geschützt (nur zur Vollständigkeitsprüfung; geschützt ist ohnehin alles außerhalb der Positivliste).
var directoryProtectedKeys = directoryKeySet(`
	absences.admin
	app.admin
	bm.admin
	branding.sounds
	company.edit
	datanet.admin datanet.edit
	design.admin
	devices.admin
	directory.admin
	downtime.admin
	energy.admin
	equipment.admin
	esppdh.admin
	faults.admin
	forms.admin
	gauges.admin
	tooling.admin
	infrastructure.admin
	inventory.admin
	it.admin
	kvp.admin
	lab.admin
	legal.admin
	leitstand.admin
	mailin.admin
	maintenance.admin
	mcp.admin mcp.setup
	messenger.admin messenger.block messenger.setup
	ms.admin
	people.admin people.cards.add people.cards.delete people.cards.view
	pki.manage
	printers.manage
	procurement.admin
	projects.admin
	protocols.admin
	screensaver.windows
	services.admin services.terminal
	setup.admin
	shifts.admin
	sync.admin sync.edit sync.run
	system.admin_home_switch system.attachments_cleanup system.backup system.certs system.certs_admin system.cleanup system.cloudflare system.defaults system.directory_sync system.file_mirror system.file_mirror_admin system.load_manage system.load_view system.logs system.maintenance_abort system.maintenance_window system.manage_roles system.manage_users system.network system.network_admin system.nextcloud_drives system.nextcloud_drives_write system.nextcloud_sync system.omada system.os_update system.override system.pgadmin_sso system.security system.server_config system.service_update system.service_update_run system.snmp system.snmp_admin system.ssh system.sso system.tree_order system.ui_defaults system.unifi system.warp
	tasks.admin
	tickets.admin
	timetracking.admin
	users.extra_role_admin users.extra_role_keyuser users.private_data users.system
	vault.admin vault.manage vault.use vault.view
	vpn.manage
`)

package web

import (
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
)

// Menüband der Personenseiten im neuen Rahmen (Baum und Detail – Paket 3b, Aufgabe 17).
// pageActionsByPage ruft peoplePageActs, sobald BaseData.People (Art "people") gesetzt ist.
// Gruppen: Person | Abteilung | Reiter (nur an der Person). Jede Taste ist immer da; was die
// Person nicht darf oder was ohne Auswahl nicht geht, steht grau mit Grund (ribbonItem.Why).
// Die Rechte rechnet peopleActsFor genau wie die Schreibwege (Rang über dem Ziel, Recht).

// peopleActs: was die angemeldete Person an der gewählten Person darf.
type peopleActs struct {
	NewUser, Edit, Perms, Role, Deactivate, Password workAct
	// Org / Chart: „Abteilungen & Gruppen“ und Organigramm – Rechte wie die Seiten und die festen Blätter
	// des Baums (canManageUsers bzw. canManageRoles), unabhängig davon, ob ein Baum da ist (B4).
	Org, Chart workAct
	// Sicht auf Reiter der Personenseite (wie user_detail.gohtml)
	Private, Fields, Self bool
}

// peopleActsFor: Rechte an der Person target ("" = keine gewählt: nur „Neu“ wird gerechnet).
// Dieselben Regeln wie UserSaveWeb, UserRoleWeb, UserDeactivateWeb, UserPermissionSetWeb und
// UserRequirePasswordChangeWeb – das Band zeigt nie mehr, als der Server erlaubt.
func (h *Handler) peopleActsFor(r *http.Request, target string) peopleActs {
	lang := h.requestLang(r)
	no := func(why string) workAct { return workAct{Why: tr(lang, why)} }
	var a peopleActs
	a.NewUser = no("Dafür fehlt das Recht „Benutzer verwalten“.")
	if h.canManageUsers(r) {
		a.NewUser = workAct{OK: true}
	}
	a.Org, a.Chart = no("Dafür fehlt das Recht „Benutzer verwalten“."), no("Dafür fehlt das Recht „Rollen verwalten“.")
	if h.canManageUsers(r) {
		a.Org = workAct{OK: true}
	}
	if h.canManageRoles(r) {
		a.Chart = workAct{OK: true}
	}
	none := no("Erst eine Person wählen.")
	a.Edit, a.Perms, a.Role, a.Deactivate, a.Password = none, none, none, none, none
	if target == "" || h.users == nil || h.db == nil {
		return a
	}
	u, err := h.loadAccount(r.Context(), target)
	if err != nil || u == nil {
		return a
	}
	view, editMaster, manage, self := h.userAccess(r, target, string(u.Role))
	if !view {
		return a // nicht sichtbar = unbekannt: dieselbe Antwort, kein Hinweis auf das Konto (N2)
	}
	rank := no("Dafür ist ein höherer Rang nötig.")
	mu := h.canManageUsers(r)
	set := func(dst *workAct, ok bool, why workAct) {
		if ok {
			*dst = workAct{OK: true}
		} else {
			*dst = why
		}
	}
	set(&a.Edit, editMaster, no("Dafür fehlt das Recht oder der Rang."))
	set(&a.Perms, !self && h.canEditUserPermissions(r, u), no("Einzelrechte darfst du bei dieser Person nicht ändern."))
	roleWhy := rank
	if !mu {
		roleWhy = no("Dafür fehlt das Recht „Benutzer verwalten“.")
	}
	set(&a.Role, mu && h.outranksRole(r, string(u.Role)), roleWhy)
	deact := roleWhy
	if self {
		deact = no("Das eigene Konto lässt sich nicht deaktivieren.")
	} else if !u.Active {
		deact = no("Diese Person ist schon deaktiviert.")
	}
	set(&a.Deactivate, !self && u.Active && mu && h.outranksRole(r, string(u.Role)), deact)
	set(&a.Password, mu && (self || h.outranksRole(r, string(u.Role))), roleWhy)
	_ = manage
	a.Self, a.Private, a.Fields = self, h.canPrivateData(r, target) && !u.IsExternal, h.userFieldsViewable(r, target)
	return a
}

// userDetailTabs: die Reiter der Personenseite (user_detail.gohtml, .rec-tabs) in ihrer
// Reihenfolge; die Bedingungen sind die der Vorlage (TestUserDetailTabsMatchTemplate).
func userDetailTabs(editMaster, private, perms, self, fields bool) []workTab {
	tabs := []workTab{{"overview", "Übersicht", "ti-layout-dashboard"}}
	if editMaster {
		tabs = append(tabs, workTab{"master", "Stammdaten", "ti-edit"})
	}
	if private {
		tabs = append(tabs, workTab{"private", "Privat", "ti-lock"})
	}
	tabs = append(tabs, workTab{"quals", "Nachweise", "ti-certificate"}, workTab{"trainings", "Schulungen", "ti-school"},
		workTab{"work", "Zuständigkeiten", "ti-briefcase"})
	if perms {
		tabs = append(tabs, workTab{"perms", "Einzelrechte", "ti-shield-lock"})
	}
	if self {
		tabs = append(tabs, workTab{"account", "Konto & Dienste", "ti-plug-connected"})
	}
	if fields {
		tabs = append(tabs, workTab{"fields", "Feldsätze", "ti-forms"})
	}
	return append(tabs, workTab{"history", "Historie", "ti-history"})
}

func peopleGate(lang string, it ribbonItem, a workAct) ribbonItem {
	if !a.OK {
		it.Href, it.Action, it.Arg, it.Post = "", "", "", ""
		it.Why = a.Why
		if it.Why == "" {
			it.Why = tr(lang, "Dafür fehlt das Recht.")
		}
	}
	return it
}

// peopleBandGroups: die Gruppen „Person“ und „Abteilung“ (die Kurzansicht tauscht sie aus).
func peopleBandGroups(b *BaseData) []ribbonGroup {
	f := b.People
	l := func(s string) string { return tr(b.Lang, s) }
	gate := func(it ribbonItem, a workAct) ribbonItem { return peopleGate(b.Lang, it, a) }
	person := f.Person
	onUser := f.Page == "user"
	detail := func(tab string) string {
		u := "/users/" + url.PathEscape(person)
		if tab != "" {
			u += "?tab=" + url.QueryEscape(tab)
		}
		return u
	}
	pick := func(it ribbonItem, tab string, a workAct) ribbonItem {
		if person == "" {
			return gate(it, workAct{Why: l("Erst eine Person wählen.")})
		}
		if onUser {
			it.Action, it.Arg = "rec-tab", tab
		} else {
			it.Href = detail(tab)
		}
		return gate(it, a)
	}
	acts := f.Acts
	nu := ribbonItem{Key: "person-new", Label: l("Neu"), Icon: "ti-user-plus", Primary: true, Href: "/users?neu=1"}
	edit := pick(ribbonItem{Key: "person-edit", Label: l("Bearbeiten"), Icon: "ti-edit"}, "master", acts.Edit)
	perms := pick(ribbonItem{Key: "person-perms", Label: l("Einzelrechte"), Icon: "ti-shield-lock"}, "perms", acts.Perms)
	role := pick(ribbonItem{Key: "person-role", Label: l("Rolle ändern"), Icon: "ti-user-cog",
		Tip: l("Auf der Detailseite im Reiter Stammdaten")}, "master", acts.Role)
	deact := pick(ribbonItem{Key: "person-deactivate", Label: l("Deaktivieren"), Icon: "ti-user-off",
		Tip: l("Auf der Detailseite oben rechts")}, "overview", acts.Deactivate)
	pw := pick(ribbonItem{Key: "person-password", Label: l("Passwortwechsel …"), Icon: "ti-key",
		Tip: l("Öffnet den Reiter Stammdaten. Verlangt wird der Wechsel dort mit „Passwortwechsel verlangen“.")}, "master", acts.Password)
	open := ribbonItem{Key: "person-open", Label: l("Öffnen"), Icon: "ti-arrow-right", Tip: l("Volle Detailseite öffnen (Doppelklick auf die Zeile)")}
	nx := ribbonItem{Key: "person-new-external", Label: l("Zeitarbeitskraft"), Icon: "ti-user-check",
		Tip: l("Schlanker Stamm ohne E-Mail für Kräfte aus einer Zeitarbeitsfirma"), Href: "/users?neu=extern"}
	items := []ribbonItem{gate(nu, acts.NewUser), gate(nx, acts.NewUser)}
	if !onUser {
		if person == "" {
			open = gate(open, workAct{Why: l("Erst eine Person wählen.")})
		} else {
			open.Href = detail("")
		}
		items = append(items, open)
	}
	// Speichern: sendet das Formular des offenen Reiters (nur an der Personenseite); Kopieren: neue Person
	// mit Rolle, Abteilung, Vorgesetzten und Schichtkennzeichen dieser Person vorbelegt (users.gohtml).
	save := ribbonItem{Key: "person-save", Label: l("Speichern"), Icon: "ti-device-floppy", Primary: true,
		Tip: l("Änderungen im offenen Reiter speichern")}
	if onUser && person != "" {
		save.Action = "person-save"
		save = gate(save, acts.Edit)
	} else {
		save = gate(save, workAct{Why: l("Zum Speichern erst die Person öffnen.")})
	}
	cp := ribbonItem{Key: "person-copy", Label: l("Kopieren"), Icon: "ti-copy",
		Tip: l("Neue Person anlegen, mit Rolle, Abteilung und Vorgesetztem dieser Person vorbelegt")}
	if person == "" {
		cp = gate(cp, workAct{Why: l("Erst eine Person wählen.")})
	} else {
		cp.Href = "/users?kopie=" + url.QueryEscape(person)
		cp = gate(cp, acts.NewUser)
	}
	items = append(items, edit, save, cp, perms, role, deact, pw)
	groups := []ribbonGroup{{Label: l("Person"), Items: items}}
	org := ribbonItem{Key: "dept-list", Label: l("Abteilungen & Gruppen"), Icon: "ti-sitemap", Href: "/admin/org-units", On: f.Page == "org"}
	groups = append(groups, ribbonGroup{Label: l("Abteilung"), Items: []ribbonItem{gate(org, orgAct(f, "org"))}})
	return append(groups, peopleViewGroup(b))
}

// peopleViewGroup: „Ansichten“ – Liste | Organigramm (Aufgabe 18). Die gewählte Abteilung
// bleibt beim Wechsel erhalten; das Organigramm gibt es nur mit Recht (wie sein Blatt im Baum).
func peopleViewGroup(b *BaseData) ribbonGroup {
	f := b.People
	l := func(s string) string { return tr(b.Lang, s) }
	q := ""
	if f.Dept != "" {
		q = "?abteilung=" + url.QueryEscape(f.Dept)
	}
	list := ribbonItem{Key: "view-people", Label: l("Liste"), Icon: "ti-list", Href: "/users" + q, On: f.Page == "users" || f.Page == "user"}
	chart := ribbonItem{Key: "view-chart", Label: l("Organigramm"), Icon: "ti-hierarchy", Href: "/admin/orgchart" + q, On: f.Page == "chart"}
	return ribbonGroup{Label: l("Ansichten"), Items: []ribbonItem{list, peopleGate(b.Lang, chart, orgAct(f, "chart"))}}
}

// orgAct: „Abteilungen & Gruppen“ und Organigramm gibt es nur mit dem Recht der Seite – immer aus
// den Rechten gerechnet (peopleActsFor), nie pauschal und nie aus dem Baum erraten (B4).
func orgAct(f *peopleFrame, leaf string) workAct {
	if leaf == "chart" {
		return f.Acts.Chart
	}
	return f.Acts.Org
}

func peoplePageActs(b *BaseData) pageActs {
	f := b.People
	if f.Page == "overview" && b.Overview != nil { // Widget-Raster: Band der Übersicht und die Ansichten
		a := overviewPageActs(b)
		a.Band = append(a.Band, peopleViewGroup(b))
		return a
	}
	a := pageActs{Band: peopleBandGroups(b)}
	if f.Page == "user" && f.Person != "" {
		var tabs []ribbonItem
		for _, t := range userDetailTabs(f.Acts.Edit.OK, f.Acts.Private, f.Acts.Perms.OK, f.Acts.Self, f.Acts.Fields) {
			tabs = append(tabs, ribbonItem{Key: "rtab-" + t.Key, Label: tr(b.Lang, t.Label), Icon: t.Icon, Action: "rec-tab", Arg: t.Key})
		}
		a.Band = append(a.Band, ribbonGroup{Label: tr(b.Lang, "Reiter"), Items: tabs})
	}
	return a
}

// userBriefData: Kurzansicht einer Person (widgets/user_brief.gohtml).
type userBriefData struct {
	ID, Name, Username, Role, RoleClass, Dept, Email, Phone, Manager string
	Active                                                          bool
	Lang                                                            string
	Groups                                                          []ribbonGroup
}

func (d userBriefData) Language() string { return d.Lang }

// UserBriefWeb: GET /users/{id}/brief – Kurzansicht unter der Zeile der Personenliste. Sichtbar
// wie die Detailseite (userAccess: Benutzer verwalten, Vorgesetzte, die Person selbst), sonst 404.
func (h *Handler) UserBriefWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.users == nil || h.db == nil {
		http.NotFound(w, r)
		return
	}
	u, err := h.loadAccount(r.Context(), id)
	if err != nil || u == nil {
		http.NotFound(w, r)
		return
	}
	if view, _, _, _ := h.userAccess(r, id, string(u.Role)); !view {
		http.NotFound(w, r)
		return
	}
	lang := h.requestLang(r)
	names := map[string]string{}
	for _, o := range h.userOptions(r.Context()) {
		names[o.ID] = o.Name
	}
	uv := h.userView(r, u, h.roleLabelMap(r.Context()), names, map[string]bool{})
	d := userBriefData{ID: uv.ID, Name: uv.FullName, Username: uv.Username, Role: uv.RoleLabel, RoleClass: uv.RoleClass,
		Dept: uv.Department, Email: uv.Email, Phone: uv.Phone, Manager: uv.ManagerName, Active: uv.Active, Lang: lang}
	b := h.baseData(r, "users", uv.FullName, "Team")
	if b.People == nil { // Band auch dann rechnen, wenn der Baum nicht angehängt wurde
		b.People = &peopleFrame{Kind: "people", Page: "users", Person: id}
	}
	b.People.Page, b.People.Person = "users", id
	b.People.Acts = h.peopleActsFor(r, id)
	d.Groups = peopleBandGroups(&b)[:2] // Person und Abteilung – „Ansichten“ gehört der Seite, nicht der Zeile
	w.Header().Set("Cache-Control", "no-store")
	h.renderFragment(w, "user-brief", d)
}

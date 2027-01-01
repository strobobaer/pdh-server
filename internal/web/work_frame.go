package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Baum und Detail – Anbindung an die Vorgangsseiten (Entwurf
// docs/superpowers/specs/2026-12-01-seitenaufbau-baum-detail-design.md): Im neuen
// Rahmen öffnen Störungen, Tickets, Aufgaben, Wartung und Rüstzeiten mit der Liste,
// links steht der Baum (work_tree.go), und das Menüband (work_ribbon.go) bekommt
// über BaseData.Work, was die Person am gewählten Vorgang darf. Der klassische
// Rahmen bleibt, wie er ist: attachWorkTree tut dort nichts, workRoute bleibt.

// workRouteFrame: Reiter und Chip wie workRoute; im neuen Rahmen öffnet die Seite
// ohne gewählten Reiter mit der Liste (Chip „Alle offenen“) – das Dashboard gibt es
// dort nur über ?tab=dashboard (Menüband *Ansichten*).
func workRouteFrame(q url.Values, newFrame bool) (tab, chip string) {
	tab, chip = workRoute(q)
	if newFrame && tab == "dashboard" && q.Get("tab") != "dashboard" {
		tab = "items"
	}
	if tab == "items" && chip == "" {
		chip = "open"
	}
	return tab, chip
}

// workNewRights: Rechte der Tasten der Gruppe *Neu* je Art (Anlegen: Recht irgendwo,
// "" = jeder Angemeldete wie paletteActions), Arg = Art für den Neu-anlegen-Assistenten
// bzw. Adresse. Reihenfolge wie workNewDefs (work_ribbon.go): workFrame.News[i] gehört
// zu workNewDefs[Art][i] (Querschnittstest in A7: gleiche Länge, gleiche Rechte).
var workNewRights = map[string][]struct{ Perm, Arg string }{
	"fault":  {{"", "fault"}},
	"ticket": {{"", "ticket"}},
	"task":   {{"tasks.edit", "task"}},
	"maintenance": {
		{"maintenance.edit", "maintenance"},                    // Einzelauftrag
		{"maintenance.edit", "/maintenance/plans/new"},         // Neuer Plan
		{"maintenance.edit", "/maintenance/plans/new?round=1"}, // Neuer Rundgang
	},
	setupRef: {{permSetupEdit, "/setup/new"}},
}

// workExtraLinks: weitere Ansichten je Art (Menüband *Ansichten*; Wartung auch als
// Reiter im Inhalt). Rüstzeiten: die Auswertung – nur im Menüband, im klassischen
// Rahmen steht sie als Knopf im Seitenkopf.
func workExtraLinks(kind string) []workLink {
	switch kind {
	case "task":
		return []workLink{{"projects", "/projects", recordIcon("project"), "Projekte"}}
	case "maintenance":
		return []workLink{
			{"year", "/maintenance?view=year", "ti-calendar-month", "Jahresplan"},
			{"plans", "/maintenance?view=plans", "ti-repeat", "Pläne"},
			{"rounds", "/maintenance?view=rounds", "ti-route", "Rundgänge"},
			{"checklists", "/maintenance?view=checklists", "ti-list-check", "Checklisten"},
		}
	case setupRef:
		return []workLink{{"report", "/setup/report", "ti-chart-pie", "Auswertung"}}
	}
	return nil
}

// workEditPerm: Bearbeiten-Recht je Art.
func workEditPerm(k workKind) string {
	if k.Key == setupRef {
		return permSetupEdit
	}
	return recordPerms[k.Module][0]
}

// attachWorkTree: Daten der Vorgangsseite für den neuen Rahmen (BaseData.Work) und
// das Menüband neu bauen. Liste: a gesetzt, sel leer; Detail: a == nil, sel = Vorgang.
// Den Baum gibt es nur auf Liste und Detail, nicht eingebettet (?embed=1).
func (h *Handler) attachWorkTree(r *http.Request, b *BaseData, kindKey string, sel workSel, a *workArea) {
	if b == nil || !b.NewFrame {
		return
	}
	k, ok := workKinds[kindKey]
	if !ok {
		return
	}
	k.Icon = recordIcon(k.Module)
	q := r.URL.Query()
	f := &workFrame{Kind: k}
	if a != nil {
		f.Tab, f.Chip, f.Extra, f.ExtraActive = a.Tab, a.Chip, a.Extra, a.ExtraActive
		if len(f.Extra) == 0 {
			f.Extra = workExtraLinks(k.Key)
		}
	} else {
		f.Tab, f.Chip, f.Extra = "items", q.Get("chip"), workExtraLinks(k.Key)
		if f.Chip == "" {
			f.Chip = "open"
		}
	}
	_, anywhere := h.workPermFuncs(r, nil) // Anlegen: Recht irgendwo
	lbl := h.workPermLabels(r)
	for _, d := range workNewRights[k.Key] {
		if d.Perm == "" || anywhere(d.Perm) {
			f.News = append(f.News, workAct{OK: true, Arg: d.Arg})
		} else {
			f.News = append(f.News, workAct{Why: permWhy(b.Lang, lbl(d.Perm), false, nil), Arg: d.Arg})
		}
	}
	// ?open=<id>: in der Liste aufgeklappte Zeile (0.82.99). Nur ein Vorgang, der in der
	// gezeigten Liste steht – also sichtbar ist. Der Server markiert nur das Blatt; das
	// Aufklappen und das Menüband für die Zeile holt pdh-tree.js (/work/{art}/{id}/brief),
	// damit Zuklappen zum Band „nichts gewählt“ zurückkehrt.
	var open workSel
	if sel.ID == "" && a != nil && a.Tab == "items" && !workClosedChip(a.Chip) {
		open = workOpenSel(k, a.Items, q.Get("open"))
	}
	if q.Get("embed") != "1" && (sel.ID != "" || (a != nil && a.Tab == "items")) {
		f.Tree = h.workTreeFor(r, b, k, sel, open, a)
	}
	if sel.ID != "" {
		f.Rec = h.workRecActs(r, b, k, sel)
		if f.Rec != nil {
			f.Rec.Name = sel.Name
		}
		f.Tabs = workDetailTabs[k.Key]
	}
	b.Work = f
	b.Settings = nil        // nie zwei Bäume (settings_frame.go)
	b.Ribbon = ribbonFor(b) // baseData hat das Band schon ohne Work gebaut
}

// workTreeFor: der Baum links. Liste: Karten und Anlagenbaum aus buildWorkArea
// (kein zweiter Datenbankzugriff); Detail: neu geladen, Filter aus der Adresse.
func (h *Handler) workTreeFor(r *http.Request, b *BaseData, k workKind, sel, open workSel, a *workArea) *workTreeView {
	q := r.URL.Query()
	var openCards []workCard
	var nodes []InfraNodeView
	if a != nil {
		openCards, nodes = a.open, a.nodes
		a.TreeMode = true
	} else {
		a = &workArea{Kind: k, Tab: "items", Q: strings.TrimSpace(q.Get("q")), Prio: q.Get("prio"), Project: q.Get("project"), Chip: q.Get("chip")}
		if a.Chip == "" {
			a.Chip = "open"
		}
		a.Sort = parseWorkSort(q.Get("sort"), k, workClosedChip(a.Chip))
		if h.db != nil {
			openCards = h.workOpenCards(r, k)
			nodes = h.infraTreeFor(r)
		}
		a.countOpen(openCards)
		h.workCountClosed(r, a)
		a.buildChips(openCards)
	}
	treeChip := a.Chip
	if treeChip == "" {
		treeChip = "open"
	}
	// Erledigt und Archiv (0.82.102, Entscheidung 7): der Baum zeigt die abgeschlossenen
	// Vorgänge dieses Chips unter ihrer Anlage statt der offenen; ein Knoten filtert die
	// Liste, ein Blatt öffnet die Detailseite (archiviert: nur lesen).
	closed := workClosedChip(treeChip)
	var cards []workCard
	if closed {
		closedCards := h.workArchivedCards(r, k)
		if treeChip == "done" {
			closedCards = h.workClosedCards(r, k, false)
		}
		cards = workTreeCards(a, closedCards, "open") // Suche, Priorität, Projekt wie die Liste
	} else {
		cards = workTreeCards(a, openCards, treeChip)
		if showsSolved(treeChip) && h.db != nil {
			cards = append(cards, workTreeCards(a, h.workSolved(r, a), treeChip)...)
		}
	}
	leafURL := workLeafURL(*a, treeChip, cards)
	if closed {
		leafURL = workClosedLeafURL(k, treeChip)
	}
	infra := a.Infra
	if sel.ID != "" {
		infra = ""
	}
	treeSel := sel
	if treeSel.ID == "" {
		treeSel = open // aufgeklappte Zeile: Blatt markiert, Ansicht bleibt die Liste
	}
	v := buildWorkTree(workTreeInput{
		Cards: cards, Nodes: nodes, Mode: h.workTreeMode(r), Sel: treeSel, Infra: infra,
		NodeURL: a.infraURL,
		LeafURL: leafURL,
		Lang:    b.Lang,
		Kind:    k.Module,
	})
	if sel.ID == "" {
		v.Selected = "" // aufgeklappte Zeile ist keine Detailseite (Menüband: workSelID)
	}
	v.Kind, v.Base, v.Plural, v.Chip, v.Q = k.Key, k.Base, k.Plural, a.Chip, a.Q
	v.Chips = a.Chips
	if p := a.Sort.Param(); p != "" { // die Suche im Baum behält die Sortierung
		v.Hidden = []treeParam{{"tab", "items"}, {"chip", a.Chip}, {"infra", a.Infra}, {"sort", p}}
	}
	v.ListURL = a.infraURL("")
	v.BackURL = v.ListURL
	if v.NoInfra != nil && v.NoInfra.More > 0 && v.NoInfra.MoreURL == "" {
		v.NoInfra.MoreURL = v.ListURL // „weitere N“ ohne Anlage: die ganze Liste (es gibt keinen Filter „ohne Anlage“)
	}
	switch {
	case sel.ID != "":
		v.View = "detail"
	case a.Infra != "", open.ID != "": // am Handy: mit aufgeklappter Zeile die Liste zeigen
		v.View = "list"
	default:
		v.View = "tree"
	}
	switch {
	case closed:
		n := len(cards)
		if a.closedCounted {
			n = a.doneN
			if treeChip == "archive" {
				n = a.archivedN
			}
		}
		if treeChip == "archive" {
			v.Summary = fmt.Sprintf(tr(b.Lang, "%d archiviert"), n)
		} else {
			v.Summary = fmt.Sprintf(tr(b.Lang, "%d erledigt, noch nicht archiviert"), n)
		}
	case k.NoDue:
		v.Summary = fmt.Sprintf(tr(b.Lang, "%d offen"), a.OpenCount)
	default:
		v.Summary = fmt.Sprintf(tr(b.Lang, "%d offen · %d überfällig"), a.OpenCount, a.OverdueCount)
	}
	return &v
}

// workOpenSel: die per ?open= aufgeklappte Zeile – nur, wenn sie in der gezeigten Liste
// steht (also sichtbar ist); sonst leer.
func workOpenSel(k workKind, items []workCard, id string) workSel {
	if !bareUUIDRe.MatchString(id) {
		return workSel{}
	}
	for _, c := range items {
		if c.ID == id {
			return workSel{ID: c.ID, InfraID: c.InfraID, Open: workStatusOpen(k, c.Status)}
		}
	}
	return workSel{}
}

// workStatusOpen: Vorgang nicht abgeschlossen (Status unter OpenStatuses der Art).
func workStatusOpen(k workKind, status string) bool {
	for _, s := range k.OpenStatuses {
		if s == status {
			return true
		}
	}
	return false
}

// workLeafURL: ein Blatt im Baum öffnet die Liste mit aufgeklappter Zeile (0.82.99,
// Anwender: „Die Detailansicht soll immer unter dem Listeneintrag aufklappen“). Die
// Filter der Liste bleiben; der Chip ist der des Baums (Erledigt/Archiv: workClosedLeafURL), die
// Anlage bleibt nur, wenn der Vorgang in ihr liegt – sonst stünde er nicht in der Liste.
func workLeafURL(a workArea, treeChip string, cards []workCard) func(id string) string {
	infraOf := make(map[string]string, len(cards))
	for _, c := range cards {
		infraOf[c.ID] = c.InfraID
	}
	a.Chip = treeChip
	return func(id string) string {
		infra := ""
		if a.Infra != "" && a.InfraSet != nil && a.InfraSet[infraOf[id]] {
			infra = a.Infra
		}
		return a.infraURL(infra) + "&" + url.Values{"open": {id}}.Encode()
	}
}

// workClosedLeafURL: ein abgeschlossener Vorgang (Chip „Erledigt“ bzw. „Archiv“) steht
// nicht in der Liste zum Aufklappen – sein Blatt öffnet die Detailseite; der Chip bleibt,
// damit der Baum dort dieselbe Ansicht zeigt.
func workClosedLeafURL(k workKind, chip string) func(id string) string {
	return func(id string) string {
		return k.Detail + id + "?" + url.Values{"chip": {chip}}.Encode()
	}
}

// workTreeCards: Karten für den Baum – gefiltert wie die Liste (Chip, Suche,
// Priorität, Projekt), aber nicht nach Anlage: die markiert nur den Knoten.
func workTreeCards(a *workArea, open []workCard, chip string) []workCard {
	c := *a
	c.Chip, c.InfraSet = chip, nil
	return c.filterItems(open)
}

// workTreeMode: Ansicht › Baum der Person – nur „plant“ gilt, sonst vollständig;
// am Terminal immer vollständig (dort gilt die Vorgabe).
func (h *Handler) workTreeMode(r *http.Request) string {
	u := getUser(r)
	if u == nil || u.ID == "" || u.IsSystemUser {
		return workTreeModeFull
	}
	if h.ownAreaPrefs(r.Context(), u.ID).Tree == workTreeModePlant {
		return workTreeModePlant
	}
	return workTreeModeFull
}

// workPermFuncs: can = Recht für einen Datensatz dieser Abteilungen (wie hasPermRec,
// nur ohne zweite Abfrage der Abteilungen), anywhere = Recht irgendwo. In Tests mit
// hasPermHook gilt der Hook; ohne Rechtedienst ist nichts erlaubt (fail-closed).
func (h *Handler) workPermFuncs(r *http.Request, depts []string) (can, anywhere func(string) bool) {
	switch {
	case h.hasPermHook != nil:
		can = func(p string) bool { return h.hasPermHook(r, p) }
		return can, can
	case h.rbac == nil:
		no := func(string) bool { return false }
		return no, no
	}
	anywhere = func(p string) bool { return h.hasPerm(r, p) }
	can = func(p string) bool { return h.hasPerm(r, p) && h.hasPermIn(r, p, depts) }
	return can, anywhere
}

// workRecPermFuncs: wie workPermFuncs, nur für einen bestimmten Datensatz – can entscheidet über
// recordPermCheck (Abteilung und Bau-Sperre, dieselbe Regel wie Gate und hasPermRec), damit
// Menüband und Server übereinstimmen. depts: Abteilungen des Datensatzes für den Grund-Text
// (nil, wenn nicht lesbar). In Tests mit hasPermHook gilt der Hook (der Grund nennt dann keine
// Abteilung); ohne Rechtedienst oder Person ist nichts erlaubt.
func (h *Handler) workRecPermFuncs(r *http.Request, refType, id string) (can, anywhere func(string) bool, depts []string) {
	if h.hasPermHook != nil {
		can, anywhere = h.workPermFuncs(r, nil)
		return can, anywhere, nil
	}
	u := getUser(r)
	if h.rbac == nil || u == nil || u.ID == "" {
		no := func(string) bool { return false }
		return no, no, nil
	}
	check, depts, _ := h.recordPermCheck(r.Context(), u.ID, string(u.Role), refType, id)
	anywhere = func(p string) bool { return h.hasPerm(r, p) }
	can = func(p string) bool { return h.hasPerm(r, p) && check(p) }
	return can, anywhere, depts
}

// workPermLabels: Bezeichnung eines Rechts (einmal geladen); ohne Rechtedienst der Schlüssel.
func (h *Handler) workPermLabels(r *http.Request) func(string) string {
	var labels map[string]string
	return func(key string) string {
		if h.rbac == nil {
			return key
		}
		if labels == nil {
			labels = map[string]string{}
			if perms, err := h.rbac.ListPermissions(r.Context()); err == nil {
				for _, p := range perms {
					labels[p.Key] = p.Label
				}
			}
		}
		if l := labels[key]; l != "" {
			return l
		}
		return key
	}
}

// permWhy: Grund für eine ausgegraute Taste. elsewhere = das Recht gibt es, nur
// nicht in der Abteilung des Vorgangs (depts = deren Namen).
func permWhy(lang, label string, elsewhere bool, depts []string) string {
	if elsewhere && len(depts) > 0 {
		return fmt.Sprintf(tr(lang, "Dafür fehlt das Recht ‚%s‘ in Abteilung %s."), label, strings.Join(depts, ", "))
	}
	return fmt.Sprintf(tr(lang, "Dafür fehlt das Recht ‚%s‘."), label)
}

// workRecInput: alles, was buildWorkRecActs braucht – ohne Datenbank.
type workRecInput struct {
	Kind        workKind
	ID          string
	Open        bool // nicht abgeschlossen
	Archived    bool // archiviert: alles grau mit dem Sperrtext (außer Drucken)
	Lang        string
	TimeRunning bool // es läuft schon eine Zeit
	BookOK      bool // systemBookOK: am Terminal Buchen freigegeben (sonst immer true)
	// Can: Recht am Vorgang (Abteilung zählt); Anywhere: Recht irgendwo (Grund-Text)
	Can, Anywhere func(perm string) bool
	Label         func(perm string) string // Bezeichnung eines Rechts
	Depts         []string                 // Namen der Abteilungen des Vorgangs
	// InvolvedGate: beteiligt laut Rechte-Regel (recordInvolved – auch Ersteller);
	// InvolvedDone: beteiligt laut Abschluss-Assistent (completionInvolved).
	InvolvedGate, InvolvedDone bool
	ProtocolURL                string // Wartung: Protokoll-PDF (abgeschlossen)
	// ReopenURL: Fenster „Aus dem Archiv zurückholen“, wenn die Person den archivierten
	// Vorgang zurückholen darf (reopenURLFor); "" = darf nicht.
	ReopenURL string
	// HasChecklist: Wartung mit Prüfpunkten; OwnSession: die Person hat daran einen offenen Abschnitt („Unterbrechen“).
	HasChecklist, OwnSession bool
	// FormPrintOK: „Formulare drucken“ – dann gibt es die Taste „Arbeitsschein“.
	FormPrintOK bool
}

// buildWorkRecActs: was die Person am Vorgang darf – dieselben Regeln wie der Server
// (perm_gate.go, completion.go). Eine Funktion, die es bei der Art nicht gibt, bleibt
// leer (OK false, Why ""): das Menüband zeigt sie dann nicht.
func buildWorkRecActs(in workRecInput) workRecActs {
	k, id, lang := in.Kind, in.ID, in.Lang
	can := func(p string) bool { return in.Can != nil && in.Can(p) }
	anywhere := func(p string) bool { return in.Anywhere != nil && in.Anywhere(p) }
	label := func(p string) string {
		if in.Label != nil {
			if s := in.Label(p); s != "" {
				return s
			}
		}
		return p
	}
	why := func(p string) string { return permWhy(lang, label(p), anywhere(p), in.Depts) }
	act := func(ok bool, whyText, arg string) workAct {
		if ok {
			return workAct{OK: true, Arg: arg}
		}
		return workAct{Why: whyText, Arg: arg}
	}
	closed := tr(lang, "Der Vorgang ist abgeschlossen.")
	onlyOpen := func(ok bool, whyText, arg string) workAct {
		if !in.Open {
			return workAct{Why: closed, Arg: arg}
		}
		return act(ok, whyText, arg)
	}

	out := workRecActs{Ref: k.Module + ":" + id, DoneLabel: k.DoLabel, DoneIcon: k.DoIcon}
	edit := workEditPerm(k)
	editOK := can(edit) || (k.Key != setupRef && in.InvolvedGate) // Beteiligte wie gateRule.involved

	out.Edit = act(editOK, why(edit), "edit")
	if k.Key == setupRef { // Anhänge an Rüstzeiten: wie apiAttachmentWrite (permSetupEdit); sonst reicht die Sicht auf den Vorgang
		out.Attach = act(can(permSetupEdit), why(permSetupEdit), k.Module+":"+id)
	} else {
		out.Attach = workAct{OK: true, Arg: k.Module + ":" + id}
	}
	out.Print = workAct{OK: true, Arg: in.ProtocolURL} // Arg leer = Seite drucken (list-print)
	if k.Key != setupRef {
		out.PrintForm = act(in.FormPrintOK, tr(lang, "Dir fehlt das Recht „Formulare drucken“."), "/forms/arbeitsschein/"+k.Key+"/"+url.PathEscape(id))
	}

	if ck, ok := completionKinds[k.Key]; ok { // Fertigstellen: öffnen wie completionKind
		out.Complete = onlyOpen(can(ck.EditPerm) || k.Key == "maintenance" && can(ck.DonePerm) || in.InvolvedDone, why(ck.EditPerm), ck.Type+":"+id)
	}
	if k.DoPath != "" { // Rüstzeit: Beenden per POST, nur laufend
		out.Finish = onlyOpen(can(edit), why(edit), k.DoURL(id))
	}
	if k.Key == setupRef { // Feld im Reiter „Bearbeiten“, auch nach dem Ende (nachtragen)
		out.Assign = act(editOK, why(edit), "assign")
	} else {
		out.Assign = onlyOpen(editOK, why(edit), "assign")
	}
	if waitKinds[k.Key] {
		out.Wait = onlyOpen(editOK, why(edit), k.Key+":"+id)
	}
	if k.Key == "maintenance" && in.Open && in.HasChecklist {
		switch arg := k.Key + ":" + id; {
		case !out.Complete.OK:
			out.Pause = workAct{Why: out.Complete.Why, Arg: arg}
		default:
			out.Pause = act(in.OwnSession, tr(lang, "Du hast an diesem Auftrag noch nichts erfasst."), arg)
		}
	}
	switch k.Key {
	case "ticket":
		out.Status = onlyOpen(editOK, why(edit), "status")
	case "fault", "task":
		out.Status = workAct{Why: tr(lang, "Den Status ändert hier der Fertigstellen-Assistent oder das Board.")}
		if !in.Open && editOK { // nur wer wieder öffnen darf (dieselbe Regel wie OpenAgain unten)
			out.Status.Why = tr(lang, "Der Vorgang ist erledigt – zuerst „Wieder öffnen“.")
		}
	}
	switch k.Key {
	case "fault", "ticket", "task": // Wartung erfasst Zeit im Assistenten, Rüstzeiten gar nicht
		switch arg := k.Key + ":" + id; {
		case !in.Open:
			out.Time = workAct{Why: closed, Arg: arg}
		case in.TimeRunning:
			out.Time = workAct{Why: tr(lang, "Es läuft schon eine Zeit – erst stoppen."), Arg: arg}
		default:
			out.Time = workAct{OK: true, Arg: arg}
		}
	}
	if k.Key != setupRef { // Rüstzeiten haben keinen Bezug für Material
		arg := "/inventory/book?" + url.Values{"ref": {k.Module + ":" + id}}.Encode()
		switch {
		case !can("inventory.book"):
			out.Material = workAct{Why: why("inventory.book"), Arg: arg}
		case !in.BookOK:
			out.Material = workAct{Why: tr(lang, "Am Terminal ist Buchen nicht freigegeben."), Arg: arg}
		default:
			out.Material = workAct{OK: true, Arg: arg}
		}
	}
	switch k.Key { // Löschen nur dort, wo es im Web einen Weg gibt (Bereichsadministrator)
	case "task":
		out.Delete = act(can("tasks.admin"), why("tasks.admin"), "/tasks/"+id+"/delete-web")
	case "maintenance":
		out.Delete = act(can("maintenance.admin"), why("maintenance.admin"), "/maintenance/tasks/"+id+"/delete-web")
	case setupRef:
		out.Delete = act(can(permSetupAdmin), why(permSetupAdmin), "/setup/"+id+"/delete-web")
	}
	if openAgainKinds[k.Key] && !in.Open && !in.Archived {
		out.OpenAgain = act(editOK, why(edit), openAgainURL(k.Key, id))
	}
	if in.Archived {
		greyArchived(&out, tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen."))
		if in.ReopenURL != "" { // die einzige Funktion an einem archivierten Vorgang (record_reopen.go)
			out.Reopen = workAct{OK: true, Arg: in.ReopenURL}
		}
	}
	return out
}

// greyArchived: an einem archivierten Vorgang ist jede Funktion grau mit dem Sperrtext –
// außer Drucken (nur lesen). Funktionen, die es bei der Art nicht gibt, bleiben leer.
func greyArchived(out *workRecActs, why string) {
	for _, a := range []*workAct{&out.Complete, &out.Finish, &out.Assign, &out.Status, &out.Wait, &out.Pause, &out.Time, &out.Material, &out.Delete, &out.Edit, &out.Attach} {
		if a.OK || a.Why != "" {
			*a = workAct{Why: why, Arg: a.Arg}
		}
	}
}

// workPlannedAct: Taste „Geplant (produktionsfrei)“ – Zustand, Recht am Vorgang, Sperre im Archiv.
func (h *Handler) workPlannedAct(r *http.Request, lang string, k workKind, id string, archived bool, acts *workRecActs) {
	pk, ok := plannedKinds[k.Key]
	if !ok {
		return
	}
	p := h.plannedFor(r, k.Key, id, archived)
	if p == nil {
		acts.Planned = workAct{Why: tr(lang, "Nicht gespeichert – bitte später erneut versuchen.")}
		return
	}
	acts.PlannedOn, acts.PlannedURL = p.On, p.URL
	switch {
	case p.May:
		acts.Planned = workAct{OK: true}
	case archived:
		acts.Planned = workAct{Why: tr(lang, "Archiviert – zuerst aus dem Archiv zurückholen.")}
	default:
		_, _, depts := h.workRecPermFuncs(r, k.Module, id)
		acts.Planned = workAct{Why: permWhy(lang, h.workPermLabels(r)(pk.Perm), h.hasPerm(r, pk.Perm), h.departmentNamesOf(r.Context(), depts))}
	}
}

// workRecActs: Eingaben für buildWorkRecActs aus der Datenbank – Abteilungen und
// „beteiligt“ je einmal.
func (h *Handler) workRecActs(r *http.Request, b *BaseData, k workKind, sel workSel) *workRecActs {
	ctx := r.Context()
	u := getUser(r)
	can, anywhere, depts := h.workRecPermFuncs(r, k.Module, sel.ID)
	in := workRecInput{Kind: k, ID: sel.ID, Open: sel.Open, Archived: sel.Archived || h.recordArchived(ctx, k.Module, sel.ID),
		Lang: b.Lang, TimeRunning: b.TimeRunning != nil,
		Can: can, Anywhere: anywhere, Label: h.workPermLabels(r), Depts: h.departmentNamesOf(ctx, depts)}
	if u != nil && u.ID != "" {
		in.InvolvedGate = h.recordInvolved(ctx, u.ID, k.Module, sel.ID) // k.Module: maintenance_task
	}
	if ck, ok := completionKinds[k.Key]; ok {
		in.InvolvedDone = h.completionInvolved(r, ck, sel.ID)
	}
	if k.Key == "maintenance" && sel.Open && u != nil {
		in.OwnSession, in.HasChecklist = h.maintOwnSession(ctx, sel.ID, u.ID)
	}
	in.BookOK = h.systemBookOK(r)
	in.FormPrintOK = h.db != nil && h.hasPermRec(r, permFormsPrint, k.Module, sel.ID)
	if k.Key == "maintenance" && !sel.Open && h.db != nil {
		in.ProtocolURL = h.maintProtocolURLs(r, []string{sel.ID})[sel.ID]
	}
	if in.Archived { // Detailseite hat es schon gerechnet (BaseData.RecReopen)
		if in.ReopenURL = b.RecReopen; in.ReopenURL == "" && !b.RecArchived {
			in.ReopenURL = h.reopenURLFor(r, k.Module, sel.ID)
		}
	}
	acts := buildWorkRecActs(in)
	h.workPlannedAct(r, b.Lang, k, sel.ID, in.Archived, &acts)
	return &acts
}

// departmentNamesOf: Namen der Abteilungen (für den Grund-Text), nach Name sortiert.
func (h *Handler) departmentNamesOf(ctx context.Context, ids []string) []string {
	if h.db == nil || len(ids) == 0 {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT name FROM departments WHERE id::text = ANY($1::text[]) ORDER BY lower(name)`, ids)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil && n != "" {
			out = append(out, n)
		}
	}
	return out
}

// workExportWanted: ?export=csv auf der Liste (Reiter items, nicht unter Erledigt und Archiv).
func workExportWanted(r *http.Request, a *workArea) bool {
	return r.URL.Query().Get("export") == "csv" && a.Tab == "items" && !workClosedChip(a.Chip)
}

// writeWorkCSV: die gefilterte Liste (Abteilung, Kategorie, Anlage, Chip, Suche) als
// CSV – dieselben Spalten wie die Tabelle, die Anlage mit Pfad.
func writeWorkCSV(w http.ResponseWriter, k workKind, items []workCard) {
	head := []string{"Nummer", k.Label, "Anlage", "Zuständig", "Status"}
	if !k.NoPrio {
		if k.Key == "fault" {
			head = append(head, "Schweregrad")
		} else {
			head = append(head, "Priorität")
		}
	}
	if !k.NoDue {
		head = append(head, "Termin")
	}
	rows := make([][]string, 0, len(items))
	for _, c := range items {
		infra := c.InfraPath
		if infra == "" {
			infra = c.InfraName
		}
		// „ST-0012 · Titel“ in Nummer und Titel trennen (Rüstzeiten: RZ-…)
		nr, title := "", c.Title
		if m := setupNumberRe.FindStringSubmatch(c.Title); m != nil {
			nr, title = m[1], m[2]
		}
		rec := []string{nr, title, infra, c.Who, c.StatusLabel}
		if !k.NoPrio {
			rec = append(rec, c.PriorityLabel)
		}
		if !k.NoDue {
			rec = append(rec, c.Due)
		}
		rows = append(rows, rec)
	}
	name := strings.TrimPrefix(k.Base, "/")
	writeListCSV(w, name+"_"+listToday().Format("2006-01-02")+".csv", head, rows)
}

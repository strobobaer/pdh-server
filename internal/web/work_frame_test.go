package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Anbindung von Baum und Menüband an die Vorgangsseiten (work_frame.go) – ohne Datenbank.

func TestWorkRouteFrame(t *testing.T) {
	cases := map[string][2]string{
		"":                        {"items", "open"}, // neuer Rahmen: Liste ist Standard
		"tab=dashboard":           {"dashboard", ""},
		"tab=dashboard&year=2025": {"dashboard", ""},
		"tab=board":               {"board", ""},
		"tab=rules":               {"rules", ""},
		"tab=unbekannt":           {"items", "open"},
		"view=archive":            {"items", "archive"},
		"status=pending":          {"items", "s:pending"},
		"mine=1":                  {"items", "mine"},
		"tab=items&chip=overdue":  {"items", "overdue"},
	}
	for raw, want := range cases {
		q, _ := url.ParseQuery(raw)
		if tab, chip := workRouteFrame(q, true); tab != want[0] || chip != want[1] {
			t.Errorf("neu %q: %s/%s, will %s/%s", raw, tab, chip, want[0], want[1])
		}
	}
	// klassischer Rahmen: genau wie workRoute (alte Adressen aus TestWorkRoute)
	for _, raw := range []string{"", "tab=board", "tab=rules", "tab=items", "view=due", "view=list", "view=archive", "view=done",
		"status=pending", "unassigned=1", "unassigned=true", "mine=1", "view=due&project=x", "tag=abc",
		"tab=items&chip=overdue", "tab=dashboard&year=2025", "tab=board&status=detected", "tab=unbekannt"} {
		q, _ := url.ParseQuery(raw)
		t1, c1 := workRoute(q)
		t2, c2 := workRouteFrame(q, false)
		if t1 != t2 || c1 != c2 {
			t.Errorf("klassisch %q: %s/%s statt %s/%s", raw, t2, c2, t1, c1)
		}
	}
	if tab, _ := workRouteFrame(url.Values{}, false); tab != "dashboard" {
		t.Errorf("klassisch ohne Reiter: %s, will dashboard", tab)
	}
}

func TestWorkTreeModePerUser(t *testing.T) {
	ctx := context.Background()
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	req := withTestUser(httptest.NewRequest("GET", "/faults", nil))
	if m := h.workTreeMode(req); m != workTreeModeFull {
		t.Fatalf("Vorgabe: %q, will full", m)
	}
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"tree":"plant"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("speichern: HTTP %d %s", rec.Code, rec.Body.String())
	}
	if p := h.ownAreaPrefs(ctx, "u1"); p.Tree != workTreeModePlant {
		t.Errorf("gespeichert: %+v", p)
	}
	if m := h.workTreeMode(req); m != workTreeModePlant {
		t.Errorf("gelesen: %q, will plant", m)
	}
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"tree":"bunt"}`, true); rec.Code != http.StatusBadRequest {
		t.Errorf("ungültig: HTTP %d, will 400", rec.Code)
	}
	// Favorit und Reihenfolge speichern behält den Baum
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"fav":"tickets"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("Favorit: HTTP %d", rec.Code)
	}
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"order":["material"]}`, true); rec.Code != http.StatusOK {
		t.Fatalf("Reihenfolge: HTTP %d", rec.Code)
	}
	if p := h.ownAreaPrefs(ctx, "u1"); p.Tree != workTreeModePlant || len(p.Favorites) != 1 || len(p.Order) != 1 {
		t.Errorf("nach Favorit/Reihenfolge: %+v", p)
	}
	// am Terminal gilt immer die Vorgabe – und speichern geht dort nicht
	sys := req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u1", Role: "terminal", IsSystemUser: true})) //nolint:staticcheck // Schlüssel wie getUser
	if m := h.workTreeMode(sys); m != workTreeModeFull {
		t.Errorf("Terminal: %q, will full", m)
	}
	rec := httptest.NewRecorder()
	sysPost := httptest.NewRequest("POST", "/account/ui-areas", strings.NewReader(`{"tree":"plant"}`))
	h.UIAreasSaveWeb(rec, sysPost.WithContext(sys.Context()))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Terminal speichern: HTTP %d, will 403", rec.Code)
	}
	// zurück auf vollständig, dann „alles Eigene löschen“
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"tree":"full"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("vollständig: HTTP %d", rec.Code)
	}
	if m := h.workTreeMode(req); m != workTreeModeFull {
		t.Errorf("nach full: %q", m)
	}
	_ = jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"tree":"plant"}`, true)
	if rec := jsonPost(t, h.UIAreasSaveWeb, "/account/ui-areas", `{"reset":true}`, true); rec.Code != http.StatusOK {
		t.Fatalf("zurücksetzen: HTTP %d", rec.Code)
	}
	if p := h.ownAreaPrefs(ctx, "u1"); p.Tree != "" || len(p.Favorites) != 0 {
		t.Errorf("nach reset: %+v", p)
	}
}

// wfArea: Liste der Störungen mit drei offenen Vorgängen (Anlagenbaum aus work_tree_test.go).
func wfArea() *workArea {
	open := []workCard{wtCard("a", "P1"), wtCard("b", "P5"), wtCard("c", "")}
	return &workArea{Kind: workKinds["fault"], Tab: "items", Chip: "open", open: open, nodes: workTreeTestNodes(),
		Items: open, OpenCount: 3}
}

func TestAttachWorkTreeClassicNoop(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	req := withTestUser(httptest.NewRequest("GET", "/faults", nil))
	b := &BaseData{Lang: "de"}
	a := wfArea()
	h.attachWorkTree(req, b, "fault", workSel{}, a)
	h.attachWorkTree(req, b, "fault", workSel{ID: "a", Open: true}, nil)
	if b.Work != nil || b.Ribbon != nil || a.TreeMode {
		t.Errorf("klassischer Rahmen verändert: Work=%v Ribbon=%v TreeMode=%v", b.Work, b.Ribbon, a.TreeMode)
	}
}

func TestAttachWorkTreeEmbedNoTree(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return true }}
	// Liste: Baum mit den Karten aus buildWorkArea, Liste im Baum-Modus
	req := withTestUser(httptest.NewRequest("GET", "/faults", nil))
	b := &BaseData{NewFrame: true, Lang: "de"}
	a := wfArea()
	h.attachWorkTree(req, b, "fault", workSel{}, a)
	if b.Work == nil || b.Work.Tree == nil {
		t.Fatalf("Liste ohne Baum: %+v", b.Work)
	}
	if !a.TreeMode || b.Work.Tree.View != "tree" || b.Work.Tree.Total != 3 || b.Work.Tree.NoInfra == nil {
		t.Errorf("Baum der Liste: TreeMode=%v %+v", a.TreeMode, b.Work.Tree)
	}
	if b.Work.Rec != nil || len(b.Work.News) != 1 || !b.Work.News[0].OK || b.Work.News[0].Arg != "fault" {
		t.Errorf("Liste: Rec=%v News=%+v", b.Work.Rec, b.Work.News)
	}
	if len(b.Ribbon) == 0 {
		t.Error("Menüband nicht neu gebaut")
	}
	// eingebettet: Menüband-Daten ja, Baum nein
	emb := withTestUser(httptest.NewRequest("GET", "/faults?embed=1", nil))
	b = &BaseData{NewFrame: true, Lang: "de"}
	a = wfArea()
	h.attachWorkTree(emb, b, "fault", workSel{}, a)
	if b.Work == nil || b.Work.Tree != nil || a.TreeMode {
		t.Errorf("eingebettet: %+v TreeMode=%v", b.Work, a.TreeMode)
	}
	// Detail eingebettet: Rechte ja, Baum nein
	emb = withTestUser(httptest.NewRequest("GET", "/faults/a?embed=1", nil))
	b = &BaseData{NewFrame: true, Lang: "de"}
	h.attachWorkTree(emb, b, "fault", workSel{ID: "a", InfraID: "P1", Open: true}, nil)
	if b.Work == nil || b.Work.Tree != nil || b.Work.Rec == nil || len(b.Work.Tabs) == 0 {
		t.Errorf("Detail eingebettet: %+v", b.Work)
	}
	// Detail: Baum mit Ansicht „detail“, Zurück zur Liste mit dem Chip
	det := withTestUser(httptest.NewRequest("GET", "/faults/a?chip=mine&q=x%26y", nil))
	b = &BaseData{NewFrame: true, Lang: "de"}
	h.attachWorkTree(det, b, "fault", workSel{ID: "a", InfraID: "P1", Open: true}, nil)
	if b.Work == nil || b.Work.Tree == nil || b.Work.Tree.View != "detail" || b.Work.Chip != "mine" || b.Work.Tab != "items" {
		t.Fatalf("Detail: %+v", b.Work)
	}
	if bu := b.Work.Tree.BackURL; !strings.Contains(bu, "chip=mine") || !strings.Contains(bu, "q=x%26y") {
		t.Errorf("Zurück zur Liste: %q", bu)
	}
}

func TestAttachWorkTreeViewsAndExtras(t *testing.T) {
	h := &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	req := withTestUser(httptest.NewRequest("GET", "/maintenance?view=year", nil))
	b := &BaseData{NewFrame: true, Lang: "de"}
	a := &workArea{Kind: workKinds["maintenance"], Tab: "extra", ExtraActive: "year", Extra: workExtraLinks("maintenance")}
	h.attachWorkTree(req, b, "maintenance", workSel{}, a)
	if b.Work == nil || b.Work.Tree != nil || b.Work.ExtraActive != "year" || len(b.Work.Extra) != 4 {
		t.Fatalf("Jahresplan: %+v", b.Work)
	}
	if len(b.Work.News) != 3 {
		t.Fatalf("Neu bei Wartung: %+v", b.Work.News)
	}
	for _, n := range b.Work.News {
		if n.OK || !strings.Contains(n.Why, "maintenance.edit") {
			t.Errorf("Neu ohne Recht: %+v", n)
		}
	}
	// Rüstzeiten: Auswertung unter Ansichten (im klassischen Inhalt nicht)
	b = &BaseData{NewFrame: true, Lang: "de"}
	h.attachWorkTree(withTestUser(httptest.NewRequest("GET", "/setup?tab=board", nil)), b, setupRef, workSel{},
		&workArea{Kind: workKinds[setupRef], Tab: "board"})
	if b.Work == nil || len(b.Work.Extra) != 1 || b.Work.Extra[0].Href != "/setup/report" || b.Work.Tree != nil {
		t.Errorf("Rüstzeiten-Board: %+v", b.Work)
	}
}

func TestBuildWorkRecActs(t *testing.T) {
	labels := map[string]string{"faults.edit": "Störungen bearbeiten", "tickets.edit": "Tickets bearbeiten", "inventory.book": "Material buchen"}
	base := func(kind string, rights ...string) workRecInput {
		set := map[string]bool{}
		for _, p := range rights {
			set[p] = true
		}
		return workRecInput{Kind: workKinds[kind], ID: "id1", Open: true, Lang: "de", BookOK: true,
			Can: func(p string) bool { return set[p] }, Anywhere: func(p string) bool { return set[p] },
			Label: func(p string) string { return labels[p] }}
	}

	// ohne Recht: Grund mit dem Namen des Rechts
	a := buildWorkRecActs(base("fault"))
	if a.Complete.OK || a.Complete.Why != "Dafür fehlt das Recht ‚Störungen bearbeiten‘." || a.Complete.Arg != "fault:id1" {
		t.Errorf("Störung ohne Recht: %+v", a.Complete)
	}
	if a.Assign.OK || a.Edit.OK || !strings.Contains(a.Material.Why, "Material buchen") {
		t.Errorf("Störung ohne Recht: Assign=%+v Edit=%+v Material=%+v", a.Assign, a.Edit, a.Material)
	}
	if !a.Time.OK || a.Time.Arg != "fault:id1" || !a.Print.OK {
		t.Errorf("Zeit und Drucken ohne Recht am Vorgang: %+v %+v", a.Time, a.Print)
	}
	if a.Status.OK || !strings.Contains(a.Status.Why, "Fertigstellen-Assistent") || a.Delete != (workAct{}) || a.Finish != (workAct{}) {
		t.Errorf("Störung: Status=%+v Delete=%+v Finish=%+v", a.Status, a.Delete, a.Finish)
	}
	if a.Ref != "fault:id1" || a.DoneLabel != "Beheben" {
		t.Errorf("Bezug/Beschriftung: %q %q", a.Ref, a.DoneLabel)
	}

	// Recht nur in einer anderen Abteilung: Abteilungen des Vorgangs im Grund
	in := base("fault")
	in.Anywhere = func(p string) bool { return p == "faults.edit" }
	in.Depts = []string{"Presswerk", "Lager"}
	if a := buildWorkRecActs(in); a.Complete.Why != "Dafür fehlt das Recht ‚Störungen bearbeiten‘ in Abteilung Presswerk, Lager." {
		t.Errorf("andere Abteilung: %q", a.Complete.Why)
	}

	// alles erlaubt
	a = buildWorkRecActs(base("fault", "faults.edit", "inventory.book"))
	for name, x := range map[string]workAct{"Complete": a.Complete, "Assign": a.Assign, "Edit": a.Edit, "Time": a.Time, "Material": a.Material} {
		if !x.OK || x.Why != "" {
			t.Errorf("mit Recht %s: %+v", name, x)
		}
	}
	if a.Material.Arg != "/inventory/book?ref=fault%3Aid1" {
		t.Errorf("Material-Adresse: %q", a.Material.Arg)
	}

	// abgeschlossen
	in = base("ticket", "tickets.edit", "inventory.book")
	in.Open = false
	a = buildWorkRecActs(in)
	for name, x := range map[string]workAct{"Complete": a.Complete, "Assign": a.Assign, "Status": a.Status, "Time": a.Time} {
		if x.OK || x.Why != "Der Vorgang ist abgeschlossen." {
			t.Errorf("abgeschlossen %s: %+v", name, x)
		}
	}
	if !a.Material.OK || !a.Edit.OK {
		t.Errorf("abgeschlossen: Material=%+v Edit=%+v", a.Material, a.Edit)
	}

	// erledigte Störung oder Aufgabe: „Status“ nennt den Weg zurück, archiviert den aus dem Archiv
	for _, kind := range []string{"fault", "task"} {
		in = base(kind, kind+"s.edit")
		in.Open = false
		if a := buildWorkRecActs(in); a.Status.OK || a.Status.Why != "Der Vorgang ist erledigt – zuerst „Wieder öffnen“." {
			t.Errorf("%s erledigt: Status %+v", kind, a.Status)
		}
		in.Archived = true
		if a := buildWorkRecActs(in); a.Status.Why != "Archiviert – zuerst aus dem Archiv zurückholen." {
			t.Errorf("%s archiviert: Status %+v", kind, a.Status)
		}
		// ohne Recht zum Wieder-Öffnen (nicht bearbeiten, nicht beteiligt): der bisherige Satz
		in = base(kind)
		in.Open = false
		if a := buildWorkRecActs(in); a.Status.Why != "Den Status ändert hier der Fertigstellen-Assistent oder das Board." {
			t.Errorf("%s erledigt ohne Recht: Status %+v", kind, a.Status)
		}
		in.InvolvedGate = true // beteiligt: darf wieder öffnen
		if a := buildWorkRecActs(in); a.Status.Why != "Der Vorgang ist erledigt – zuerst „Wieder öffnen“." {
			t.Errorf("%s erledigt, beteiligt: Status %+v", kind, a.Status)
		}
	}

	// laufende Zeit
	in = base("task")
	in.TimeRunning = true
	if a := buildWorkRecActs(in); a.Time.OK || a.Time.Why != "Es läuft schon eine Zeit – erst stoppen." {
		t.Errorf("laufende Zeit: %+v", a.Time)
	}

	// Status nur am Ticket
	if a := buildWorkRecActs(base("ticket", "tickets.edit")); !a.Status.OK || a.Status.Arg != "status" {
		t.Errorf("Ticket-Status: %+v", a.Status)
	}
	if a := buildWorkRecActs(base("maintenance", "maintenance.edit")); a.Status != (workAct{}) || a.Time != (workAct{}) {
		t.Errorf("Wartung ohne Status und Zeit: %+v %+v", a.Status, a.Time)
	}

	// Wartung: Material auf den Auftrag, Fertigstellen über „maintenance“, Löschen als Bereichsadministrator
	in = base("maintenance", "maintenance.edit", "inventory.book")
	in.ProtocolURL = "/uploads/p.pdf"
	a = buildWorkRecActs(in)
	if a.Material.Arg != "/inventory/book?ref=maintenance_task%3Aid1" || a.Complete.Arg != "maintenance:id1" || !a.Complete.OK {
		t.Errorf("Wartung: Material=%+v Complete=%+v", a.Material, a.Complete)
	}
	if a.Delete.OK || a.Delete.Arg != "/maintenance/tasks/id1/delete-web" || !strings.Contains(a.Delete.Why, "maintenance.admin") {
		t.Errorf("Wartung löschen ohne Admin: %+v", a.Delete)
	}
	if a.Print.Arg != "/uploads/p.pdf" || a.Ref != "maintenance_task:id1" {
		t.Errorf("Wartung: Print=%+v Ref=%q", a.Print, a.Ref)
	}
	if a := buildWorkRecActs(base("maintenance", "maintenance.admin")); !a.Delete.OK {
		t.Errorf("Wartung löschen als Admin: %+v", a.Delete)
	}

	// Rüstzeit: Beenden statt Fertigstellen, Zuweisen (seit 0.82.478), keine Zeit, kein Material
	a = buildWorkRecActs(base(setupRef, permSetupEdit))
	if a.Complete != (workAct{}) || !a.Finish.OK || a.Finish.Arg != "/setup/id1/finish-web" {
		t.Errorf("Rüstzeit Beenden: Complete=%+v Finish=%+v", a.Complete, a.Finish)
	}
	if !a.Assign.OK || a.Assign.Arg != "assign" || a.Time != (workAct{}) || a.Material != (workAct{}) || a.Status != (workAct{}) {
		t.Errorf("Rüstzeit: Assign=%+v Time=%+v Material=%+v Status=%+v", a.Assign, a.Time, a.Material, a.Status)
	}
	if a := buildWorkRecActs(base(setupRef, "setup.view")); a.Assign.OK {
		t.Errorf("Rüstzeit zuweisen ohne setup.edit: %+v", a.Assign)
	}
	if a.Delete.OK || a.Delete.Arg != "/setup/id1/delete-web" {
		t.Errorf("Rüstzeit löschen ohne Admin: %+v", a.Delete)
	}
	in = base(setupRef, permSetupEdit)
	in.Open = false
	if a := buildWorkRecActs(in); a.Finish.OK || a.Finish.Why != "Der Vorgang ist abgeschlossen." {
		t.Errorf("beendete Rüstzeit: %+v", a.Finish)
	}
	in = base(setupRef)
	in.InvolvedGate = true // Beteiligte bearbeiten Rüstzeiten nicht ohne Recht
	if a := buildWorkRecActs(in); a.Edit.OK || a.Finish.OK {
		t.Errorf("Rüstzeit beteiligt ohne Recht: Edit=%+v Finish=%+v", a.Edit, a.Finish)
	}

	// beteiligt: Rechte-Regel (Zuweisen, Status) und Assistent (Fertigstellen) getrennt
	in = base("ticket")
	in.InvolvedGate = true
	if a := buildWorkRecActs(in); !a.Assign.OK || !a.Status.OK || !a.Edit.OK || a.Complete.OK {
		t.Errorf("Gate-beteiligt: Assign=%+v Status=%+v Complete=%+v", a.Assign, a.Status, a.Complete)
	}
	in = base("ticket")
	in.InvolvedDone = true
	if a := buildWorkRecActs(in); !a.Complete.OK || a.Assign.OK {
		t.Errorf("Assistent-beteiligt: Complete=%+v Assign=%+v", a.Complete, a.Assign)
	}

	// Terminal ohne Buchen-Schalter
	in = base("fault", "inventory.book")
	in.BookOK = false
	if a := buildWorkRecActs(in); a.Material.OK || a.Material.Why != "Am Terminal ist Buchen nicht freigegeben." {
		t.Errorf("Terminal ohne Schalter: %+v", a.Material)
	}
}

func TestWorkRecActsNoRBACNoPanic(t *testing.T) {
	req := withTestUser(httptest.NewRequest("GET", "/faults/x", nil))
	// mit Rechte-Hook, ohne Rechtedienst: Bezeichnung = Schlüssel
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == "faults.edit" }}
	b := &BaseData{NewFrame: true, Lang: "de"}
	h.attachWorkTree(req, b, "fault", workSel{ID: "x", Open: true}, nil)
	if b.Work == nil || b.Work.Rec == nil {
		t.Fatalf("ohne Rechtedienst: %+v", b.Work)
	}
	if rec := b.Work.Rec; !rec.Complete.OK || rec.Material.Why != "Dafür fehlt das Recht ‚inventory.book‘." {
		t.Errorf("Hook: Complete=%+v Material=%+v", rec.Complete, rec.Material)
	}
	// weder Hook noch Rechtedienst: nichts erlaubt, keine Panik
	h = &Handler{}
	b = &BaseData{NewFrame: true, Lang: "de"}
	h.attachWorkTree(req, b, "task", workSel{ID: "x", Open: true}, nil)
	if b.Work == nil || b.Work.Rec == nil || b.Work.Rec.Complete.OK || len(b.Work.News) != 1 || b.Work.News[0].OK {
		t.Errorf("ohne Rechte: %+v", b.Work)
	}
}

func TestWorkExportCSV(t *testing.T) {
	items := []workCard{
		{Title: "ST-0007 · =SUMME(A1)", InfraName: "Presse", InfraPath: "Halle 1 › Presse", Who: "Anna", StatusLabel: "Erkannt", PriorityLabel: "kritisch", Due: "01.12.2026"},
		{Title: "Lager", InfraName: "Regal", Who: "", StatusLabel: "In Bearbeitung", PriorityLabel: "mittel"},
	}
	rec := httptest.NewRecorder()
	writeWorkCSV(rec, workKinds["fault"], items)
	body := strings.TrimPrefix(rec.Body.String(), "\xEF\xBB\xBF")
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")), "\n")
	if len(lines) != 3 || lines[0] != "Nummer;Störung;Anlage;Zuständig;Status;Schweregrad;Termin" {
		t.Fatalf("Kopf/Zeilen: %q", lines)
	}
	if lines[1] != "ST-0007;'=SUMME(A1);Halle 1 › Presse;Anna;Erkannt;kritisch;01.12.2026" {
		t.Errorf("Formelschutz und Pfad: %q", lines[1])
	}
	if lines[2] != ";Lager;Regal;;In Bearbeitung;mittel;" {
		t.Errorf("ohne Pfad: %q", lines[2])
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Errorf("Typ: %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `filename="faults_`) {
		t.Errorf("Dateiname: %q", cd)
	}
	// Rüstzeiten: ohne Priorität und Termin
	rec = httptest.NewRecorder()
	writeWorkCSV(rec, workKinds[setupRef], items[:1])
	if head := strings.SplitN(strings.TrimPrefix(rec.Body.String(), "\xEF\xBB\xBF"), "\n", 2)[0]; head != "Nummer;Rüstzeit;Anlage;Zuständig;Status" {
		t.Errorf("Rüstzeiten-Kopf: %q", head)
	}
	// nur die Liste exportiert, nie das Archiv
	for raw, want := range map[string]bool{"export=csv": true, "export=pdf": false, "": false} {
		r := httptest.NewRequest("GET", "/faults?"+raw, nil)
		if got := workExportWanted(r, &workArea{Tab: "items", Chip: "open"}); got != want {
			t.Errorf("%q: %v, will %v", raw, got, want)
		}
	}
	r := httptest.NewRequest("GET", "/faults?export=csv", nil)
	if workExportWanted(r, &workArea{Tab: "items", Chip: "archive"}) || workExportWanted(r, &workArea{Tab: "dashboard"}) {
		t.Error("Export im Archiv bzw. auf dem Dashboard")
	}
}

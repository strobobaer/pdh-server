package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/core/users"
)

// Board per Ziehen (Entwurf 2026-11-30-board-ziehen): wer welche Karte ziehen darf.
func TestWorkBoardMoveFlags(t *testing.T) {
	board := func() workArea {
		return workArea{Kind: workKinds["ticket"], Board: []workCol{{workStatus: workKinds["ticket"].Flow[0],
			Cards: []workCard{{ID: "mine", Mine: true}, {ID: "fremd"}}}}}
	}
	req := httptest.NewRequest(http.MethodGet, "/tickets?tab=board", nil)
	req = req.WithContext(context.WithValue(req.Context(), "user", &users.User{ID: "u1", Role: "technician"}))

	// work.board_move ohne Bearbeiten-Recht der Art: nicht ohne Abfrage (wie der Server)
	h := &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == permWorkBoardMove }}
	a := board()
	h.workBoardMoveFlags(req, &a)
	if a.CanMoveAll || a.Board[0].Cards[0].MoveDirect || a.Board[0].Cards[1].Movable {
		t.Fatalf("ohne Bearbeiten-Recht: CanMoveAll=%v Karten %+v", a.CanMoveAll, a.Board[0].Cards)
	}

	// mit Recht und Bearbeiten (ohne rbac in Tests: überall): alle Karten sofort, Kästchen
	h = &Handler{hasPermHook: func(_ *http.Request, p string) bool { return p == permWorkBoardMove || p == "tickets.edit" }}
	a = board()
	h.workBoardMoveFlags(req, &a)
	if !a.MoveOK || !a.CanMoveAll || a.MoveLimited {
		t.Fatalf("mit Recht: MoveOK=%v CanMoveAll=%v", a.MoveOK, a.CanMoveAll)
	}
	for _, c := range a.Board[0].Cards {
		if !c.Movable || !c.MoveDirect {
			t.Errorf("mit Recht: Karte %s Movable=%v MoveDirect=%v", c.ID, c.Movable, c.MoveDirect)
		}
	}

	// ohne Recht: nur eigene, über den Assistenten; fremde nicht ziehbar
	h = &Handler{hasPermHook: func(*http.Request, string) bool { return false }}
	a = board()
	h.workBoardMoveFlags(req, &a)
	if !a.MoveOK || a.CanMoveAll {
		t.Fatalf("ohne Recht: MoveOK=%v CanMoveAll=%v", a.MoveOK, a.CanMoveAll)
	}
	if c := a.Board[0].Cards[0]; !c.Movable || c.MoveDirect {
		t.Errorf("eigene Karte: Movable=%v MoveDirect=%v", c.Movable, c.MoveDirect)
	}
	if c := a.Board[0].Cards[1]; c.Movable || c.MoveDirect {
		t.Errorf("fremde Karte ziehbar: %+v", c)
	}

	// Rüstzeiten und Gäste: nie
	a = workArea{Kind: workKinds["setup"], Board: []workCol{{Cards: []workCard{{ID: "rz", Mine: true}}}}}
	(&Handler{hasPermHook: func(*http.Request, string) bool { return true }}).workBoardMoveFlags(req, &a)
	if a.MoveOK || a.Board[0].Cards[0].Movable {
		t.Error("Rüstzeiten lassen sich verschieben")
	}
	a = board()
	guest := httptest.NewRequest(http.MethodGet, "/tickets?tab=board", nil)
	(&Handler{hasPermHook: func(*http.Request, string) bool { return true }}).workBoardMoveFlags(guest, &a)
	if a.MoveOK || a.CanMoveAll {
		t.Error("Gast darf verschieben")
	}
}

func TestWorkBoardMoveMarkup(t *testing.T) {
	tmpl := loadTestTemplates(t)
	k := workKinds["fault"]
	cards := []workCard{
		{ID: "f1", Title: "Presse steht", Status: "detected", Movable: true, MoveDirect: true},
		{ID: "f2", Title: "Band quietscht", Status: "detected", Movable: true, Mine: true},
		{ID: "f3", Title: "Fremde Störung", Status: "detected"},
	}
	page := renderPage(t, tmpl, "work_board", WorkBoardData{Area: workArea{Kind: k, Tab: "board", MoveOK: true, CanMoveAll: true,
		Board: []workCol{{workStatus: k.Flow[0], Cards: cards}, {workStatus: k.Flow[1]}}}})
	for _, want := range []string{
		`data-wa-board="fault"`, `data-sortable="/vendor/`, `sortablejs/Sortable.min.js"`,
		`data-col="detected"`, `data-col="analyzing"`, `data-col="done"`,
		`data-id="f1" data-kind="fault" data-status="detected" data-move="direct"`,
		`data-id="f2" data-kind="fault" data-status="detected" data-move="wizard"`,
		`data-id="f3" data-kind="fault" data-status="detected" title="Nicht in deiner Abteilung – verschieben nur, wenn es dein Vorgang ist"`,
		`aria-label="Auswählen: Presse steht"`, `data-wa-bulk`, `<option value="done">Erledigt</option>`,
		`<option value="analyzing">Analysiert</option>`, "Auswahl aufheben",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("Board enthält %q nicht", want)
		}
	}
	// Kästchen nur an Karten, die ohne Abfrage verschoben werden dürfen
	if n := strings.Count(page, `class="wa-sel-box"`); n != 1 {
		t.Errorf("%d Kästchen, will 1", n)
	}
	// Fertigstellen-Knopf bleibt (Assistent darf nicht fehlen)
	if !strings.Contains(page, `pdhComplete('fault','f3')`) {
		t.Error("Knopf „Beheben“ fehlt an der fremden Karte")
	}

	// ohne Recht: kein Kästchen, keine Leiste, Skript trotzdem (eigene Karten)
	page = renderPage(t, tmpl, "work_board", WorkBoardData{Area: workArea{Kind: k, Tab: "board", MoveOK: true,
		Board: []workCol{{workStatus: k.Flow[0], Cards: cards[1:]}}}})
	if strings.Contains(page, "wa-sel-box") || strings.Contains(page, "data-wa-bulk") {
		t.Error("ohne Recht Kästchen oder Auswahl-Leiste sichtbar")
	}
	if !strings.Contains(page, `data-wa-board="fault"`) || !strings.Contains(page, "der Assistent fragt Zeit und Text ab") {
		t.Error("ohne Recht fehlt Board-Markierung oder Hinweis")
	}
	if !strings.Contains(page, `data-id="f3" data-kind="fault" data-status="detected" title="Nur eigene Vorgänge – dir oder deiner Gruppe zugewiesen oder von dir verantwortet"`) {
		t.Error("ohne Recht: Hinweis an fremder Karte fehlt")
	}
	// Recht nur in einzelnen Abteilungen: Hinweis über dem Board
	page = renderPage(t, tmpl, "work_board", WorkBoardData{Area: workArea{Kind: k, Tab: "board", MoveOK: true, CanMoveAll: true, MoveLimited: true,
		Board: []workCol{{workStatus: k.Flow[0], Cards: cards}}}})
	if !strings.Contains(page, "Das gilt nur in deinen Abteilungen") {
		t.Error("Hinweis auf die Abteilungen fehlt")
	}
	// anstehende Wartung: eigener Hinweis
	mk := workKinds["maintenance"]
	page = renderPage(t, tmpl, "work_board", WorkBoardData{Area: workArea{Kind: mk, Tab: "board", MoveOK: true, CanMoveAll: true,
		Board: []workCol{{workStatus: mk.Flow[0], Cards: []workCard{{ID: "m1", Title: "Später", Status: "open", Upcoming: true}}}}}})
	if !strings.Contains(page, `title="Anstehende Wartungen lassen sich nicht verschieben."`) {
		t.Error("Hinweis an anstehender Wartung fehlt")
	}

	// Rüstzeiten: kein Ziehen
	page = renderPage(t, tmpl, "work_board", WorkBoardData{Area: workArea{Kind: workKinds["setup"], Tab: "board",
		Board: []workCol{{workStatus: workKinds["setup"].Flow[0], Cards: []workCard{{ID: "r1", Title: "RZ-0001", Status: "running"}}}}}})
	if strings.Contains(page, "data-wa-board") || strings.Contains(page, `data-move="`) {
		t.Error("Rüstzeiten-Board mit Ziehen")
	}
}

func TestPdhBoardScript(t *testing.T) {
	js := uiFile(t, "pdh-board.js")
	for _, want := range []string{"Sortable.create", "delayOnTouchOnly", "filter:", "'/move'", "needWizard", "pdhComplete(kind, id, status === 'done'",
		"onCancel", "onDone", "ids: ids", "results", "data-wa-board", "pdhT", "pdhLoadSortable", "setGlobalStatus", "putBack"} {
		if !strings.Contains(js, want) {
			t.Errorf("pdh-board.js ohne %q", want)
		}
	}
	// Der Lader für Sortable steht einmal in pdh-app.js (nicht in den Seitenskripten).
	app := uiFile(t, "pdh-app.js")
	for _, want := range []string{"window.pdhLoadSortable", "sortableURL", "data-pdh-sortable"} {
		if !strings.Contains(app, want) {
			t.Errorf("pdh-app.js ohne %q", want)
		}
	}
	if strings.Contains(js, "data-pdh-sortable") {
		t.Error("pdh-board.js hat einen eigenen Sortable-Lader")
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "frame_shared.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	shared := string(b)
	// Das Skript kommt mit dem Rahmen (beide Rahmen), nicht mit dem Board – sonst doppelt
	if !strings.Contains(shared, `<script src="{{uiURL "pdh-board.js"}}"></script>`) {
		t.Error("frame_shared.gohtml bindet pdh-board.js nicht ein")
	}
	board, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "widgets", "work_board.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(board), `uiURL "pdh-board.js"`) {
		t.Error("work_board.gohtml bindet pdh-board.js selbst ein (doppelt)")
	}
	// Texte, die pdh-board.js über pdhT holt, stehen im Datenblock pdh-boot
	for _, k := range []string{"Verschiebe …", "Verschoben.", "ausgewählt", "Bitte ein Ziel wählen.", "Keine Verbindung – nicht verschoben.",
		"Der Assistent ist nicht geladen – bitte die Seite neu laden.", "Nicht verschoben"} {
		if !strings.Contains(js, "T('"+k+"')") {
			t.Errorf("pdh-board.js nutzt %q nicht über T()", k)
		}
		if !strings.Contains(shared, `"`+k+`" (t "`+k+`")`) {
			t.Errorf("pdh-boot ohne Text %q", k)
		}
	}
}

package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/assignees"
	"pdh/internal/modules/timetracking"
	"pdh/pkg/database"
	"pdh/pkg/response"
)

// Ein roter Satz mit Status 200 ist eine Ablehnung, kein „Gespeichert.“
func TestSaveRedSentenceIsRefusal(t *testing.T) {
	runNode(t, `
global.window = { addEventListener() {} };
global.document = { addEventListener() {}, querySelectorAll: () => [] };
`+uiFile(t, "pdh-save.js")+`
const say = (body, want) => { const got = window.pdhSave.problem({ successful: true, xhr: { responseText: body, getResponseHeader: () => null } }); if (got !== want) console.log(body + ' => ' + got); };
say('<span style="color:var(--red)">Titel fehlt</span>', 'Titel fehlt');
say('<span style="color:var(--green)">Gespeichert</span>', '');
say('<div><p style="color:var(--red)">Hinweis</p><p>Liste</p></div>', '');
say('<div style="color:var(--red)">Überfällig</div><div>Gespeichert</div>', '');
`)
}

// Kurze Buchungen zählen als 1 Minute, heißen in der Liste aber „unter 1 min“.
func TestEntryDurationShort(t *testing.T) {
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		sec, min int
		want     string
	}{{4, 1, "unter 1 min"}, {0, 0, "unter 1 min"}, {59, 1, "unter 1 min"}, {60, 1, "1min"}, {119, 1, "1min"}, {3900, 65, "1h 05min"}} {
		end := at.Add(time.Duration(c.sec) * time.Second)
		if got := entryDuration(&timetracking.TimeEntry{StartedAt: at, EndedAt: &end, DurationMin: &c.min}); got != c.want {
			t.Errorf("%d s: %q, erwartet %q", c.sec, got, c.want)
		}
	}
	if got := entryDuration(&timetracking.TimeEntry{StartedAt: at}); got != "" {
		t.Errorf("laufend: %q", got)
	}
}

// 1 Minute auf zwei Werkzeuge: keines bekommt eine ganze Minute; zwei solche Aufträge ergeben zusammen eine.
func TestToolingShareBelowMinute(t *testing.T) {
	one := func(id string, min int) toolingBooking {
		o := toolingOrderRow{Minutes: min, ids: []string{"a", "b"}}
		return toolingBooking{toolingOrderRow: o, Share: o.share(id)}
	}
	for _, id := range []string{"a", "b"} {
		if got := one(id, 1).ShareText(); got != "unter 1 min" {
			t.Errorf("Anteil %s: %q", id, got)
		}
		if got := toolingShareSum([]toolingBooking{one(id, 1)}); got != "unter 1 min" {
			t.Errorf("Summe %s: %q", id, got)
		}
		if got := toolingShareSum([]toolingBooking{one(id, 1), one(id, 1), one(id, 10)}); got != "6min" {
			t.Errorf("Summe über drei Aufträge %s: %q", id, got)
		}
	}
	if got := toolingShareSum([]toolingBooking{one("a", 0)}); got != "" {
		t.Errorf("ohne Zeit: %q", got)
	}
}

// Die Rückfrage vor dem Löschen nennt den Eintrag und bleibt als Frage erkennbar (pdh-dialog.js trennt am „? “).
func TestAskNamed(t *testing.T) {
	for _, c := range [][3]string{{"Projekt endgültig löschen? Die Aufgaben bleiben.", "Halle 3", "Projekt endgültig löschen? „Halle 3“. Die Aufgaben bleiben."},
		{"Vorgang endgültig löschen?", "Warum? Test", "Vorgang endgültig löschen? „Warum? Test“"}, {"Vorgang endgültig löschen?", " ", "Vorgang endgültig löschen?"}} {
		if got := askNamed(c[0], c[1]); got != c[2] {
			t.Errorf("%q", got)
		}
	}
	b := &BaseData{Lang: "de"}
	b.Work = &workFrame{Kind: workKinds["task"], Rec: &workRecActs{Ref: "task:" + wrTestID, Name: "Ventil tauschen", Delete: workAct{OK: true}}}
	var found bool
	for _, g := range workPageActs(b).Band {
		for _, it := range g.Items {
			if it.Key == "rec-delete" {
				found = strings.Contains(it.Confirm, "„Ventil tauschen“")
			}
		}
	}
	if !found {
		t.Error("Aufgabe löschen: Rückfrage ohne Namen")
	}
}

// Handy: Tabellen des Werkzeugarchivs stehen als Karten, jede Zelle trägt ihr Schild – auch ohne pdh-tooling.js (Partner, Lagerort, Anlage).
func TestToolingTablesAreCards(t *testing.T) {
	for _, f := range []string{"widgets/tooling_parts.gohtml", "tooling_detail.gohtml", "tooling.gohtml", "tooling_places.gohtml"} {
		src := readTemplate(t, f)
		if strings.Contains(src, `class="lb-table">`) || strings.Contains(src, `class="lb-table tl-list">`) {
			t.Errorf("%s: Tabelle ohne Karten am Handy (tl-row)", f)
		}
	}
	h := toolingTabData{Rows: make([]toolingItem, 2), Orders: make([]toolingOrderRow, 1)}
	if h.Count() != 3 {
		t.Errorf("Zahl am Reiter: %d", h.Count())
	}
}

// Ablehnungen eines Formulars sind nie ein Serverfehler; der Kern nennt das Maß, die Sammelmaske das Feld je Werkzeug.
func TestRefuseFormStatus(t *testing.T) {
	size := atToolItem("7", &database.Refusal{Msg: "Das Maß muss größer als 0 sein.", Field: "size"}, "size", "cost")
	for _, c := range []struct {
		err   error
		code  int
		field string
	}{
		{&database.Refusal{Msg: "Vergeben."}, http.StatusConflict, ""},
		{assignees.ErrTooMany, http.StatusBadRequest, ""},
		{fmt.Errorf("x: %w", assignees.ErrUnknownUser), http.StatusBadRequest, ""},
		{response.Need("title", " ", "Bitte einen Titel angeben"), http.StatusBadRequest, "title"},
		{errors.New("kaputt"), http.StatusInternalServerError, ""},
		{size, http.StatusConflict, "size_7"},
	} {
		w := httptest.NewRecorder()
		(&Handler{}).refuseForm(w, httptest.NewRequest(http.MethodPost, "/", nil), c.err)
		if w.Code != c.code || w.Header().Get("X-PDH-Field") != c.field {
			t.Errorf("%v: %d, Feld %q", c.err, w.Code, w.Header().Get("X-PDH-Field"))
		}
	}
}

//go:build integration

// Rechtskataster: Grundlage, „+“, Widget, Druck und Datei, nicht mehr aktive Person.
package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"pdh/internal/core/infrastructure"
)

// Bewusst geleert bleibt leer; nur beim Verknüpfen kommt der Paragraf dazu.
func TestLegalRegisterBasisStaysEmpty(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR Grundlage", "inspection", "")
	basis := func() string { return e.str(`SELECT basis FROM infra_obligations WHERE id = $1::uuid`, ob) }
	e.form(ob, "title", "LR Grundlage", "legal_duty_id", duty)
	if got := basis(); got != "§ 1 Abs. 2" {
		t.Errorf("beim Verknüpfen: %q", got)
	}
	e.form(ob, "title", "LR Grundlage", "legal_duty_id", duty, "basis", "")
	if got := basis(); got != "" {
		t.Errorf("geleerte Grundlage kommt zurück: %q", got)
	}
}

// Das „+“ führt zum Anlegen einer Pflicht: nur mit legal.edit überall.
func TestLegalRegisterPlusNeedsEverywhere(t *testing.T) {
	e := newLegalRegEnv(t)
	const ob, view = "infrastructure.obligations", "infrastructure.view"
	e.h.infra = infrastructure.NewService(infrastructure.NewRepository(e.pool))
	local := e.newFrameUser("lrpl", "legal.view", "legal.edit@"+e.dA, ob, view)
	e.warm()
	e.duty("inspection") // ohne Pflicht und ohne „+“ zeigt das Formular keine Auswahl
	for uid, want := range map[string]bool{e.editor: true, local: false} {
		w := e.serve("/infrastructure/{id}", e.h.InfraDetail, e.req("GET", "/infrastructure/"+e.pA, uid, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "data-lg-duty") {
			t.Fatalf("Anlage: HTTP %d, Auswahl fehlt", w.Code)
		}
		if got := strings.Contains(w.Body.String(), "/rechtsquellen?pflicht=neu"); got != want {
			t.Errorf("„+“ sichtbar %v statt %v", got, want)
		}
	}
}

func TestLegalRegisterWidgetDueFirst(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	ob := e.obligation(e.pA, "LR fällig", "inspection", duty)
	e.exec(`UPDATE legal_sources SET edition = 'Stand B' WHERE id = $1::uuid`, e.src)
	today := listToday().Format("2006-01-02")
	for due, class := range map[string]string{today: "b-amber", listToday().AddDate(0, 0, -1).Format("2006-01-02"): "b-red"} {
		e.exec(`UPDATE infra_obligations SET next_due = $2::date, remind_days = 0 WHERE id = $1::uuid`, ob, due)
		got, err := loadListLegal(e.h, e.req("GET", "/", e.reader, nil).Context(), e.reader, WidgetInstance{}, nil)
		e.must(err)
		dueAt, changedAt := -1, -1
		for i, it := range got.([]listItem) {
			if strings.Contains(it.URL, e.pA) {
				dueAt = i
				if it.BadgeClass != class {
					t.Errorf("%s: %s statt %s", due, it.BadgeClass, class)
				}
			} else if strings.Contains(it.URL, e.src) {
				changedAt = i
			}
		}
		if dueAt < 0 || changedAt < 0 || dueAt > changedAt {
			t.Errorf("%s: Fälliges an Stelle %d, Änderung an %d", due, dueAt, changedAt)
		}
	}
}

func TestLegalRegisterPrintAndCSVComplete(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	who := e.user("lrzu", "technician", false)
	e.exec(`UPDATE users SET first_name = 'Lena', last_name = 'Zuständig' WHERE id = $1::uuid`, who)
	e.exec(`UPDATE legal_duties SET description = 'LR-Beschreibung', responsible_id = $2::uuid WHERE id = $1::uuid`, duty, who)
	ob := e.obligation(e.pA, "LR Druck", "inspection", duty)
	e.exec(`UPDATE infra_obligations SET responsible_to = $2::uuid WHERE id = $1::uuid`, ob, who)
	for _, path := range []string{"/rechtsquellen/druck", "/rechtsquellen?export=csv"} {
		_, _, body := e.call("GET", e.editor, path, nil)
		for _, want := range []string{"LR-Beschreibung", "Lena Zuständig"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: %q fehlt", path, want)
			}
		}
	}
}

// Eine Person, die es nicht mehr gibt oder die nicht mehr aktiv ist, bekommt keine Erinnerung: ablehnen statt still speichern.
func TestLegalRegisterApplyInvalidPerson(t *testing.T) {
	e := newLegalRegEnv(t)
	duty := e.duty("inspection")
	gone := e.user("lrwe", "technician", false)
	e.exec(`UPDATE users SET active = FALSE WHERE id = $1::uuid`, gone)
	e.exec(`UPDATE legal_duties SET responsible_id = $2::uuid WHERE id = $1::uuid`, duty, gone)
	const hint = "nicht mehr aktiv"
	path := "/rechtsquellen/pflicht/" + duty + "/anwenden"
	if _, _, body := e.call("GET", e.editor, "/rechtsquellen?id="+e.src, nil); !strings.Contains(body, hint) {
		t.Error("Pflicht zeigt nicht, dass die Person nicht mehr aktiv ist")
	}
	for _, person := range []string{gone, legalTestID} {
		for _, step := range []string{"vorschau", "anlegen"} {
			f := url.Values{"schritt": {step}, "anlage": {e.pA}, "wahl_" + e.pA: {"neu"}, "interval_months": {"12"}, "remind_days": {"30"}, "responsible_to": {person}}
			code, _, body := e.call("POST", e.editor, path, f)
			if code < 400 || code >= 500 || !strings.Contains(body, "verantwortliche Person ist "+hint) {
				t.Errorf("%s: HTTP %d, Hinweis %v", step, code, strings.Contains(body, hint))
			}
		}
	}
	if n := e.n(`SELECT count(*) FROM infra_obligations WHERE infrastructure_id = $1::uuid`, e.pA); n != 0 {
		t.Errorf("%d Prüfpflichten mit ungültiger Person", n)
	}
}

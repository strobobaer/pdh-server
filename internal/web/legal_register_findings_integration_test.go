//go:build integration

// Rechtskataster: Grundlage, „+“, Widget, Druck und Datei, nicht mehr aktive Person.
package web

import (
	"net/http"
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

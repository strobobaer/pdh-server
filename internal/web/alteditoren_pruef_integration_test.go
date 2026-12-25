//go:build integration

// Belege zur Prüfliste „alte Editoren“ (docs/superpowers/notes/2026-12-25-alte-editoren-pruefliste.md).
// Die Tests halten das heutige Verhalten fest, auch dort, wo es eine Lücke ist. Wird die Lücke geschlossen,
// ist der jeweilige Test anzupassen.
//
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run AltEditoren ./internal/web/
package web

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Lücke: Vorlagen, die nach der Übernahme im Rückfall (alte Tabelle) entstehen, kommen nie mehr in die
// Dokumente, und nirgends wird das gemeldet. Vor dem Entfernen der Tabelle muss man sie von Hand vergleichen.
func TestAltEditorenRueckfallVorlageBleibtZurueck(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() {
		cleanLabelTemplates(e.pool, e.sfx)
		e.exec(`DELETE FROM app_settings WHERE key = $1`, settingLabelsFallback)
	})
	e.setting(settingLabelsMigrated, "1")
	e.setting(settingLabelsFallback, "1")
	name := "Nachzügler " + e.sfx
	_, err := h.createLabelTemplate(e.ctx, "part", name, labelSizeByKey("62x29"), nil, "")
	e.must(err)
	e.setting(settingLabelsFallback, "0")
	e.must(h.EnsureLabelDocuments(e.ctx))
	if h.labelsPending(e.ctx) {
		t.Error("Lücke geschlossen? wartende Vorlagen werden jetzt gemeldet")
	}
	if n := e.labelCount(`SELECT count(*) FROM documents WHERE kind = 'label.part' AND name = $1`, name); n != 0 {
		t.Errorf("Lücke geschlossen? die Vorlage wurde übernommen (%d)", n)
	}
	if n := e.labelCount(`SELECT count(*) FROM label_templates WHERE name = $1`, name); n != 1 {
		t.Errorf("Vorlage fehlt in der alten Tabelle (%d)", n)
	}
}

// Übernahme je Art: Größe (auch A4-Bogen und eigene), Standard, Vorgabe je Größe, Name und Zusatzelemente
// (Barcode, Linie) bleiben erhalten.
func TestAltEditorenUebernahmeJeArt(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	custom, ok := labelSizeFor("", 70.5, 40)
	if !ok {
		t.Fatal("eigene Größe")
	}
	cases := []struct {
		kind string
		size labelSize
	}{{"part", labelSizeByKey("a4-70x37")}, {"asset", custom}, {"it", labelSizeByKey("89x36")}, {"kanban", kanbanLabelSize()}}
	want := map[string]labelTemplate{}
	for _, c := range cases {
		els := defaultKindLayout(c.kind, c.size).Elements
		els = append(els,
			labelElement{Key: labelKeyBarcode, ID: "b1", Text: "PJJ123", X: 1, Y: 1, W: 30, H: 8, Visible: true},
			labelElement{Key: labelKeyLine, ID: "l1", X: 1, Y: 10, W: 30, H: 0.3, Th: 0.5, Visible: true})
		id, err := h.createLabelTemplateLegacy(e.ctx, c.kind, "Art "+c.kind+" "+e.sfx, c.size, els, "")
		e.must(err)
		e.exec(`UPDATE label_templates SET size_default = TRUE WHERE id = $1::uuid`, id)
		old, err := h.getLabelTemplateLegacy(e.ctx, id)
		e.must(err)
		want[c.kind] = old
	}
	e.exec(`DELETE FROM app_settings WHERE key = $1`, settingLabelsMigrated)
	e.must(h.EnsureLabelDocuments(e.ctx))
	for _, c := range cases {
		list, err := h.listLabelTemplates(e.ctx, c.kind)
		e.must(err)
		old, found := want[c.kind], false
		for _, got := range list {
			if got.Name != old.Name {
				continue
			}
			found = true
			if got.Size() != old.Size() || got.SizeDefault != old.SizeDefault || got.IsDefault != old.IsDefault {
				t.Errorf("%s: Größe/Vorgabe anders: %+v gegen %+v", c.kind, got.Size(), old.Size())
			}
			if !reflect.DeepEqual(got.Layout(), old.Layout()) {
				t.Errorf("%s: Layout anders", c.kind)
			}
		}
		if !found {
			t.Errorf("%s: Vorlage nicht übernommen", c.kind)
		}
	}
}

// Lücke: Die Zeichenfläche bietet die A4-Bögen nicht zur Wahl an; die Vorlagenliste beim Anlegen schon.
// Eine vorhandene A4-Vorlage behält ihre Größe.
func TestAltEditorenA4BogenFehltAufZeichenflaeche(t *testing.T) {
	e := newATEnv(t)
	u := e.user("alt-a4", "viewer", false)
	for _, p := range []string{"forms.labels", permDesignEdit, permDesignView} {
		e.grant(u, p, "", true)
	}
	e.warm()
	t.Cleanup(func() { cleanLabelTemplates(e.pool, e.sfx) })
	h := &Handler{db: e.pool, rbac: e.rb, jwtSecret: "test-geheim", tmpl: loadTestTemplates(t)}
	t.Chdir("../..")
	id, err := h.createLabelTemplate(e.ctx, "part", "Bogen "+e.sfx, labelSizeByKey("a4-70x37"), nil, "")
	e.must(err)
	rt := chi.NewRouter()
	rt.Get("/design/d/{id}/edit", h.DesignEdit)
	req := httptest.NewRequest("GET", "/design/d/"+id+"/edit", nil)
	w := httptest.NewRecorder()
	rt.ServeHTTP(w, withUser(req, &users.User{ID: u, Role: users.Role("viewer")}))
	body := w.Body.String()
	start := strings.Index(body, `id="dl-boot"`)
	if w.Code != 200 || start < 0 {
		t.Fatalf("Zeichenfläche: %d", w.Code)
	}
	boot := body[start:]
	boot = boot[:strings.Index(boot, "</script>")]
	if strings.Contains(boot, "A4-Bogen") {
		t.Error("Lücke geschlossen? A4-Bögen stehen zur Wahl")
	}
	if !strings.Contains(boot, "a4-70x37") {
		t.Error("Größe der A4-Vorlage ging verloren")
	}
}

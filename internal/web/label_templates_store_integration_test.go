//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run LabelTemplate ./internal/web/
package web

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLabelTemplateStore(t *testing.T) {
	e := newATEnv(t)
	h := &Handler{db: e.pool}
	name := func(n string) string { return n + " " + e.sfx }
	t.Cleanup(func() {
		_, _ = e.pool.Exec(context.Background(), `DELETE FROM label_templates WHERE name LIKE '%' || $1`, e.sfx)
	})
	s := labelSizeByKey("89x36")

	a, err := h.createLabelTemplate(e.ctx, "part", name("Regal"), s, nil, "")
	e.must(err)
	if _, err := h.createLabelTemplate(e.ctx, "part", name("REGAL"), s, nil, ""); !errors.Is(err, errLabelNameTaken) {
		t.Errorf("doppelter Name: %v", err)
	}
	// derselbe Name bei anderer Art ist erlaubt
	other, err := h.createLabelTemplate(e.ctx, "asset", name("Regal"), s, nil, "")
	e.must(err)
	for _, c := range []struct {
		kind, name string
		s          labelSize
		want       error
	}{{"x", name("a"), s, errLabelKind}, {"part", "  \x00 ", s, errLabelName}, {"part", name("b"), labelSize{W: 5, H: 5}, errLabelSize}} {
		if _, err := h.createLabelTemplate(e.ctx, c.kind, c.name, c.s, nil, ""); !errors.Is(err, c.want) {
			t.Errorf("%q: %v, erwartet %v", c.name, err, c.want)
		}
	}
	if _, err := h.saveLabelTemplate(e.ctx, a, name("Regal"), s, []labelElement{}, "", ""); !errors.Is(err, errLabelEmpty) {
		t.Errorf("ohne sichtbares Feld: %v", err)
	}

	// Kopie in anderer Größe wird umgerechnet, innerhalb der Art
	big := labelSizeByKey("100x50")
	b, err := h.copyLabelTemplate(e.ctx, "asset", a, name("Kopie"), &big, "")
	e.must(err)
	tb, err := h.getLabelTemplate(e.ctx, b)
	e.must(err)
	if tb.Kind != "part" || tb.SizeKey != "100x50" || tb.IsDefault || tb.SizeDefault {
		t.Errorf("Kopie: %+v", tb)
	}
	// Nachbildung der mitgelieferten Karte
	k, err := h.copyLabelTemplate(e.ctx, "kanban", "", name("Karte"), nil, "")
	e.must(err)
	tk, err := h.getLabelTemplate(e.ctx, k)
	e.must(err)
	if tk.W != 90 || tk.H != 128 || tk.SizeKey != "" {
		t.Errorf("Karte: %+v", tk)
	}

	// höchstens eine Standardvorlage je Art
	e.must(h.setLabelDefault(e.ctx, a, true))
	e.must(h.setLabelDefault(e.ctx, b, true))
	e.must(h.setLabelDefault(e.ctx, other, true))
	list, err := h.listLabelTemplates(e.ctx, "")
	e.must(err)
	for _, x := range list {
		if (x.ID == a && x.IsDefault) || ((x.ID == b || x.ID == other) && !x.IsDefault) {
			t.Errorf("Standard: %+v", x)
		}
	}
	e.must(h.setLabelDefault(e.ctx, b, false))

	// Vorgabe je Größe entfällt mit der Größe und auf Wunsch
	e.exec(`UPDATE label_templates SET size_default = TRUE WHERE id = $1::uuid`, a)
	ta, err := h.getLabelTemplate(e.ctx, a)
	e.must(err)
	e.must(second(h.saveLabelTemplate(e.ctx, a, ta.Name, s, ta.Elements, "", "")))
	if ta, _ = h.getLabelTemplate(e.ctx, a); !ta.SizeDefault {
		t.Error("Vorgabe bei gleicher Größe verloren")
	}
	// Wurde die Vorlage seit dem Öffnen geändert, überschreibt Speichern sie nicht.
	if _, err := h.saveLabelTemplate(e.ctx, a, ta.Name, s, ta.Elements, "", labelVersion(ta.UpdatedAt.Add(-time.Second))); !errors.Is(err, errLabelStale) {
		t.Errorf("veralteter Stand: %v", err)
	}
	e.must(second(h.saveLabelTemplate(e.ctx, a, ta.Name, s, ta.Elements, "", labelVersion(ta.UpdatedAt))))
	e.must(second(h.saveLabelTemplate(e.ctx, a, ta.Name, big, ta.Elements, "", "")))
	if ta, _ = h.getLabelTemplate(e.ctx, a); ta.SizeDefault || ta.SizeKey != "100x50" {
		t.Errorf("nach Größenwechsel: %+v", ta)
	}

	if err := h.renameLabelTemplate(e.ctx, b, name("regal"), ""); !errors.Is(err, errLabelNameTaken) {
		t.Errorf("umbenennen: %v", err)
	}
	e.must(h.renameLabelTemplate(e.ctx, b, name("Neu"), ""))
	e.must(h.deleteLabelTemplate(e.ctx, b))
	for _, err := range []error{h.deleteLabelTemplate(e.ctx, b), h.renameLabelTemplate(e.ctx, b, name("x"), ""),
		h.setLabelDefault(e.ctx, b, true), h.clearLabelSizeDefault(e.ctx, "kein-uuid")} {
		if !errors.Is(err, errLabelGone) {
			t.Errorf("gelöscht: %v", err)
		}
	}
}

// second: nur der Fehler eines Aufrufs mit zwei Rückgaben.
func second(_ string, err error) error { return err }

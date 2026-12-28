//go:build integration

// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run DesignFormat ./internal/web/
package web

import (
	"testing"

	"pdh/internal/modules/document"
)

// Hoch- und Querformat über die Zeichenfläche: Auswahl im Datenblock, Speichern, Sperren der Firmenvorlage.
func TestDesignFormatSave(t *testing.T) {
	e := newD3Env(t)
	for _, c := range []struct {
		kind document.Kind
		def  document.Definition
	}{
		{document.KindProtocolMaintenance, d3BaseDef()},
		{document.KindFormFill, document.DefaultFillDefinition()},
	} {
		doc := e.create("Format "+string(c.kind), c.def, c.kind)
		boot := e.boot(e.admin, doc.ID)
		if l := d3Els(boot, "formats"); boot["formatKey"] != "a4p" || len(l) != 2 {
			t.Fatalf("%s: Auswahl %v %v", c.kind, boot["formatKey"], l)
		}
		ids := func(d document.Definition) string {
			s := ""
			for _, pg := range d.Pages {
				for _, el := range pg.Body {
					s += el.ID + ","
				}
				s += "|"
			}
			return s
		}
		// die Zeichenfläche rechnet um; hier rechnet Go, die Gleichheit beider prüft testdata/reformat.json
		if code, res := e.save(e.admin, doc.ID, d3Body(boot)); code != 200 {
			t.Fatalf("%s: unverändert speichern: %d %v", c.kind, code, res)
		}
		before := e.stored(doc.ID, 1).Def
		boot = e.boot(e.admin, doc.ID)
		body := d3Body(boot)
		body["format"] = "a4l"
		want := document.Reformat(before, document.FormatA4Landscape)
		sent := "" // Kennungen der Zeichenfläche; ein unverändertes Objekt ohne Kennung bekommt seine erst hier
		for i, p := range body["pages"].([]any) {
			for j, o := range d3Obj(p)["body"].([]any) {
				sent += d3Obj(o)["id"].(string) + ","
				d3Obj(o)["x"], d3Obj(o)["w"] = want.Pages[i].Body[j].X, want.Pages[i].Body[j].W
			}
			sent += "|"
		}
		if code, res := e.save(e.admin, doc.ID, body); code != 200 {
			t.Fatalf("%s: quer speichern: %d %v", c.kind, code, res)
		}
		got := e.stored(doc.ID, 1).Def
		if got.Format != document.FormatA4Landscape || ids(got) != sent {
			t.Errorf("%s: Format %+v, Kennungen %s statt %s", c.kind, got.Format, ids(got), sent)
		}
		for i, pg := range got.Pages {
			for j, el := range pg.Body {
				if w := want.Pages[i].Body[j]; el.X != w.X || el.W != w.W || el.Y != w.Y || el.H != w.H || el.Type != w.Type || el.Lock != w.Lock {
					t.Errorf("%s: Objekt %d/%d: %+v statt %+v", c.kind, i, j, el, w)
				}
			}
		}
		if boot = e.boot(e.admin, doc.ID); boot["formatKey"] != "a4l" {
			t.Errorf("%s: nach dem Speichern %v", c.kind, boot["formatKey"])
		}
		body = d3Body(boot)
		body["format"] = "a5"
		if code, _ := e.save(e.admin, doc.ID, body); code == 200 {
			t.Errorf("%s: unbekanntes Format gespeichert", c.kind)
		}
	}
}

func TestDesignFormatLocked(t *testing.T) {
	e := newD3Env(t)
	def := d3BaseDef()
	def.Locked = []string{document.LockFormat}
	base := e.create("Format gesperrt", def, document.KindProtocolMaintenance)
	e.release(base.ID, 1)
	dv := e.derive(base.ID)
	boot := e.boot(e.editor, dv.ID)
	if d3Obj(boot["derived"])["format"] != true {
		t.Fatalf("Sperre fehlt im Datenblock: %v", boot["derived"])
	}
	before := d3Canon(t, e.effective(dv, 1))
	body := d3Body(boot)
	body["format"] = "a4l"
	if code, _ := e.save(e.editor, dv.ID, body); code == 200 {
		t.Error("gesperrtes Format umgestellt")
	}
	if d3Canon(t, e.effective(dv, 1)) != before {
		t.Error("die abgelehnte Anfrage hat etwas geändert")
	}
	if code, res := e.save(e.editor, dv.ID, d3Body(e.boot(e.editor, dv.ID))); code != 200 {
		t.Errorf("ohne Formatwechsel: %d %v", code, res)
	}
}

// Frei: die Ableitung stellt um, die Firmenvorlage bleibt.
func TestDesignFormatDerivedFree(t *testing.T) {
	e := newD3Env(t)
	def := d3BaseDef()
	def.Locked = nil
	free := e.create("Format frei", def, document.KindProtocolMaintenance)
	e.release(free.ID, 1)
	fd := e.derive(free.ID)
	body := d3Body(e.boot(e.editor, fd.ID))
	body["format"] = "a4l"
	if code, res := e.save(e.editor, fd.ID, body); code != 200 {
		t.Fatalf("Ableitung quer: %d %v", code, res)
	}
	if f := e.effective(fd, 1).Format; f != document.FormatA4Landscape {
		t.Errorf("Ableitung: %+v", f)
	}
	if f := e.stored(free.ID, 1).Def.Format; document.FormatKey(f) != "a4p" {
		t.Errorf("Firmenvorlage verändert: %+v", f)
	}
}

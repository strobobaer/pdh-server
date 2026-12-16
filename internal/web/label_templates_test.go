package web

import "testing"

func TestResolveLabelChoice(t *testing.T) {
	list := []labelTemplate{
		{ID: "sz", Kind: "part", Name: "Eigene 89", SizeKey: "89x36", W: 89, H: 36, SizeDefault: true},
		{ID: "a", Kind: "part", Name: "Regal", W: 80, H: 40},
		{ID: "x", Kind: "asset", Name: "Anlage groß", W: 100, H: 50, IsDefault: true},
	}
	id := func(t *labelTemplate) string {
		if t == nil {
			return ""
		}
		return t.ID
	}
	check := func(name, kind, tpl, size, want string) {
		t.Helper()
		if got := id(resolveLabelChoice(list, kind, tpl, size)); got != want {
			t.Errorf("%s: %q, erwartet %q", name, got, want)
		}
	}
	check("ohne alles", "part", "", "62x29", "")
	check("Vorgabe je Größe", "part", "", "89x36", "sz")
	check("mitgeliefert ausdrücklich", "part", "std", "89x36", "")
	check("gewählt", "part", "a", "89x36", "a")
	check("gelöschte Vorlage fällt auf die Vorgabe", "part", "weg", "89x36", "sz")
	check("Vorlage anderer Art zählt nicht", "part", "x", "62x29", "")
	check("Standard der Art", "asset", "", "62x29", "x")

	// Standard der Art geht über die Vorgabe der Größe
	list[1].IsDefault = true
	check("Standard über Größe", "part", "", "89x36", "a")
}

func TestLabelTemplateLayoutFor(t *testing.T) {
	tp := labelTemplate{Kind: "kanban", W: 90, H: 128, Elements: []labelElement{{Key: "no", X: 10, Y: 20, W: 40, H: 10, Size: 20, Visible: true}}}
	if s := tp.Size(); s.Key != "" || s.W != 90 || s.H != 128 {
		t.Errorf("Größe: %+v", s)
	}
	half, _ := labelSizeFor("", 45, 64)
	e, _ := elementByKey(tp.LayoutFor(half), "no")
	if e.X != 5 || e.Y != 10 || e.W != 20 || e.Size != 10 {
		t.Errorf("umgerechnet: %+v", e)
	}
	if e, _ := elementByKey(tp.LayoutFor(tp.Size()), "no"); e.X != 10 || e.Size != 20 {
		t.Errorf("gleiche Größe verändert: %+v", e)
	}
	fixed := labelTemplate{Kind: "part", SizeKey: "89x36", W: 89, H: 36}
	if s := fixed.Size(); s.Key != "89x36" || s.Label != labelSizeByKey("89x36").Label {
		t.Errorf("festes Format: %+v", s)
	}
}

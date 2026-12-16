package web

import (
	"net/url"
	"testing"
)

func TestBuildLabelJob(t *testing.T) {
	el := []labelElement{{Key: "pn", X: 2, Y: 2, W: 40, H: 6, Size: 10, Visible: true}}
	part := []labelTemplate{
		{ID: "groesse", Kind: "part", SizeKey: "89x36", W: 89, H: 36, SizeDefault: true, Elements: el},
		{ID: "std-art", Kind: "part", SizeKey: "100x50", W: 100, H: 50, Elements: el},
	}
	q := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i+1 < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}

	// ohne Vorlagen: wie bisher
	j := buildLabelJob([]string{"part"}, nil, q())
	if j.Size.Key != "62x29" || j.SizeSel != "62x29" || len(j.Layouts) != 0 || len(j.Choices) != 0 || j.Template != "" {
		t.Errorf("ohne Vorlagen: %+v", j)
	}
	j = buildLabelJob([]string{"part"}, nil, q("size", "57x32"))
	if j.Size.Key != "57x32" || j.SizeSel != "57x32" || len(j.Layouts) != 0 {
		t.Errorf("ohne Vorlagen mit Größe: %+v", j)
	}

	templates := map[string][]labelTemplate{"part": part}
	// Vorgabe der Größe (übernommenes Layout) gilt nur bei dieser Größe
	j = buildLabelJob([]string{"part"}, templates, q("size", "89x36"))
	if j.Template != "groesse" || j.Layouts["part"] == nil || j.Size.Key != "89x36" {
		t.Errorf("Vorgabe je Größe: %+v", j)
	}
	j = buildLabelJob([]string{"part"}, templates, q())
	if j.Template != "" || j.Layouts["part"] != nil || j.SizeSel != "62x29" || len(j.Choices) != 1 {
		t.Errorf("andere Größe: %+v", j)
	}
	// gewählte Vorlage bringt ihre Größe mit, „std“ schaltet ab
	j = buildLabelJob([]string{"part"}, templates, q("tpl", "std-art"))
	if j.Size.Key != "100x50" || j.SizeSel != "" || j.Layouts["part"] == nil {
		t.Errorf("gewählt: %+v", j)
	}
	j = buildLabelJob([]string{"part"}, templates, q("tpl", "std", "size", "89x36"))
	if j.Layouts["part"] != nil || j.Size.Key != "89x36" {
		t.Errorf("mitgeliefert: %+v", j)
	}
	// Standardvorlage der Art, in anderer Größe umgerechnet
	part[1].IsDefault = true
	j = buildLabelJob([]string{"part"}, templates, q("size", "62x50"))
	if j.Template != "std-art" || j.Size.Key != "62x50" {
		t.Fatalf("Standard: %+v", j)
	}
	if e, _ := elementByKey(*j.Layouts["part"], "pn"); e.W >= 40 {
		t.Errorf("nicht umgerechnet: %v", e.W)
	}

	// Anlagen und IT gemeinsam: je Art eine Wahl, die Anlagen-Vorlage bestimmt die Größe
	templates = map[string][]labelTemplate{
		"asset": {{ID: "a", Kind: "asset", SizeKey: "89x36", W: 89, H: 36, Elements: el}},
		"it":    {{ID: "i", Kind: "it", SizeKey: "100x50", W: 100, H: 50, Elements: el}},
	}
	j = buildLabelJob([]string{"asset", "it"}, templates, q("tpl_asset", "a", "tpl_it", "i"))
	if j.Size.Key != "89x36" || j.Layouts["asset"] == nil || j.Layouts["it"] == nil || len(j.Choices) != 2 {
		t.Errorf("gemischt: %+v", j)
	}
	items := []labelItem{{Asset: true, Kind: "it"}, {Asset: true}, {}}
	if j.Layouts.of(items[0]) != j.Layouts["it"] || j.Layouts.of(items[1]) != j.Layouts["asset"] || j.Layouts.of(items[2]) != nil {
		t.Error("Zuordnung je Etikett")
	}
	if got := labelKindsOf(items); len(got) != 3 || got[0] != "part" || got[2] != "it" {
		t.Errorf("Arten: %v", got)
	}
}

func TestAssetLabelValues(t *testing.T) {
	it := assetLabel("it", labelItem{LocationLeaf: "SPS", Name: "S7", Category: "Halle › Linie", PartNumber: "7", NumKey: "Host", RightKey: "Problem?", Right: "QR scannen"}, "10.0.0.1")
	for key, want := range map[string]string{"name": "SPS", "type": "S7", "path": "Halle-Linie", "num": "7", "numkey": "Host", "ip": "10.0.0.1", "hint": "QR scannen"} {
		if got := (labelElement{Key: key}).text(it); got != want {
			t.Errorf("%s: %q, erwartet %q", key, got, want)
		}
	}
	if (labelElement{Key: "numkey"}).text(assetLabel("asset", labelItem{NumKey: "Serien-Nr."}, "")) != "" {
		t.Error("Beschriftung ohne Nummer")
	}
}

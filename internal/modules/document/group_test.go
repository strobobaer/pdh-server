package document

import (
	"slices"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

func groupDef() Definition {
	text := func(s string) protocol.Element { return protocol.Element{Type: protocol.ElText, Text: s, W: 80, H: 5} }
	return Definition{Schema: 1, Format: A4Portrait, Header: HeaderSpec{Style: HeaderOff}, AllPages: true,
		Masters: []Master{{Key: "standard", Margin: 15}},
		Pages: []Page{
			{Master: "standard", Body: []protocol.Element{{Type: protocol.ElTable, Source: "times", W: 180, H: 10, GroupBy: "infra", GroupSum: "duration",
				Columns: []protocol.Column{{Key: "infra", W: 100}, {Key: "duration", W: 40}}}}},
			{Master: "standard", When: "unconfirmed_note", Body: []protocol.Element{text("zwei")}},
		}}
}

func probs(k Kind, d Definition) string {
	var out []string
	for _, p := range Validate(k, d) {
		out = append(out, p.Path+": "+p.Text)
	}
	return strings.Join(out, "\n")
}

func TestValidateGroupAndPageCondition(t *testing.T) {
	if got := probs(KindProtocolTime, groupDef()); got != "" {
		t.Fatalf("gültige Definition: %s", got)
	}
	for name, c := range map[string]struct {
		change func(*Definition)
		path   string
	}{
		"Spalte unbekannt":         {func(d *Definition) { d.Pages[0].Body[0].GroupBy = "gibtsnicht" }, "pages[0].body[0].group_by"},
		"nicht summierbar":         {func(d *Definition) { d.Pages[0].Body[0].GroupSum = "infra" }, "pages[0].body[0].group_sum"},
		"Summe ohne Gruppe":        {func(d *Definition) { d.Pages[0].Body[0].GroupBy = "" }, "pages[0].body[0].group_sum"},
		"Summenspalte fehlt":       {func(d *Definition) { d.Pages[0].Body[0].Columns = d.Pages[0].Body[0].Columns[:1] }, "pages[0].body[0].group_sum"},
		"Bedingung unbekannt":      {func(d *Definition) { d.Pages[1].When = "gibtsnicht" }, "pages[1].when"},
		"Bedingung auf erster":     {func(d *Definition) { d.Pages[0].When = "times" }, "pages[0].when"},
	} {
		d := groupDef()
		c.change(&d)
		if got := probs(KindProtocolTime, d); !strings.Contains(got, c.path+": ") {
			t.Errorf("%s: %q erwartet, bekam %q", name, c.path, got)
		}
	}
	// Wiederholbereich: die Summenspalte muss nicht in Columns stehen.
	d := groupDef()
	d.Pages[0].Body[0] = protocol.Element{Type: protocol.ElRepeat, Source: "times", W: 80, H: 10, GroupBy: "infra", GroupSum: "duration"}
	if got := probs(KindProtocolTime, d); got != "" {
		t.Fatalf("Wiederholbereich: %s", got)
	}
	if !slices.Equal(SummableColumns("parts"), []string{"qty"}) || SummableColumns("checklist") != nil {
		t.Fatal("summierbare Spalten")
	}
}

func TestPageConditionOnlyWhereAllPagesPrint(t *testing.T) {
	d := groupDef()
	if got := probs(KindFormFill, d); !strings.Contains(got, "pages[1].when: ") {
		t.Fatalf("Ausfüllformular nimmt eine Seitenbedingung an: %s", got)
	}
	tpl, err := d.ProtocolTemplate("k", protocol.KindTime, "n")
	if err != nil || len(tpl.More) != 1 || tpl.More[0].When != "unconfirmed_note" {
		t.Fatalf("Bedingung fehlt in der Vorlage: %v %+v", err, tpl.More)
	}
	tpl, err = d.ProtocolTemplate("k", protocol.Kind(KindFormFill), "n")
	if err != nil || len(tpl.More) != 1 || tpl.More[0].When != "" {
		t.Fatalf("Ausfüllformulare drucken immer alle Seiten: %v %+v", err, tpl.More)
	}
}

func TestOverlayKeepsPageCondition(t *testing.T) {
	base := groupDef()
	// frei geänderte Seite ohne eigene Bedingung: die der Firmenvorlage gilt, auch wenn sie erst später dazukommt
	old := base
	old.Pages = slices.Clone(base.Pages)
	old.Pages[1].When = ""
	def := old
	def.Pages = slices.Clone(old.Pages)
	def.Pages[1].Body = []protocol.Element{{Type: protocol.ElText, Text: "eigen", W: 80, H: 5}}
	ov := Diff(old, def, nil)
	if got := Resolve(base, ov, nil).Pages[1].When; got != "unconfirmed_note" {
		t.Fatalf("Bedingung der Firmenvorlage verloren: %q", got)
	}
	// eigene Bedingung bleibt, auch „keine“
	def = base
	def.Pages = slices.Clone(base.Pages)
	def.Pages[1].When = ""
	if got := Resolve(base, Diff(base, def, nil), nil).Pages[1].When; got != "" {
		t.Fatalf("eigene Wahl verloren: %q", got)
	}
	// gesperrter Seitenaufbau: die Bedingung kommt aus der Firmenvorlage
	locked := base
	locked.Locked = []string{LockPages}
	if got := Resolve(locked, Diff(base, def, nil), nil).Pages[1].When; got != "unconfirmed_note" {
		t.Fatalf("Sperre greift nicht: %q", got)
	}
	if len(CheckLocked(locked, def, nil)) == 0 {
		t.Fatal("geänderte Bedingung trotz Sperre erlaubt")
	}
}

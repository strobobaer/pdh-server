package protocol

import (
	"strings"
	"testing"
	"time"
)

func docTemplate(style Style, extra ...Element) Template {
	body := append([]Element{{Type: ElDocHeader, X: 0, Y: 0, W: 180, H: 24, Style: style}}, extra...)
	return Template{Key: "t", Kind: KindMaintenance, Name: "T", Margin: 15, HeaderH: 0, FooterH: 12,
		Body:   body,
		Footer: []Element{{Type: ElPageNumber, X: 0, Y: 0, W: 180, H: 5, Style: Style{Align: "right"}}}}
}

func docStamp() *DocStamp {
	t := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	h := []HistoryRow{{Rev: 1, At: t, Author: "A", Note: "Erste Fassung"}, {Rev: 2, At: t, Author: "B", Note: "ISO-Kopf"}}
	return &DocStamp{Number: "FB-0007", Name: "Wartung", Revision: 2, ValidFrom: t, ReleasedBy: "B", ReleasedAt: t, History: h}
}

func TestRenderDocElements(t *testing.T) {
	for _, st := range []Style{{}, {Align: "compact"}} {
		tpl := docTemplate(st, Element{Type: ElHistory, X: 0, Y: 30, W: 180, H: 30}, Element{Type: ElDate, X: 0, Y: 70, W: 60, H: 6})
		out, err := Render(tpl, Data{}, Stamp{Doc: docStamp()})
		if err != nil || !strings.HasPrefix(string(out), "%PDF") {
			t.Fatalf("Render (%q): %v", st.Align, err)
		}
	}
	if _, err := Render(docTemplate(Style{}), Data{}, Stamp{Draft: true}); err != nil {
		t.Fatalf("ohne DocStamp: %v", err)
	}
}

func TestRenderWithCreationDate(t *testing.T) {
	d := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	out, err := RenderWith(docTemplate(Style{}), Data{}, Stamp{Doc: docStamp()}, RenderOptions{CreationDate: d})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "20260102030405") {
		t.Fatalf("Erzeugungszeit fehlt im PDF")
	}
}

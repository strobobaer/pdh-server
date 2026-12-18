package web

// Gleichheitsnachweis der Mailtexte (D7): mit der mitgelieferten Mail-Definition entsteht genau der Text,
// den der Versand vor D7 fest eingebaut hatte.

import (
	"testing"
	"time"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func TestProtocolMailDefaultEqualsLegacy(t *testing.T) {
	rel := time.Date(2026, 12, 18, 9, 30, 0, 0, time.Local)
	cases := []*protocol.Protocol{
		{Kind: protocol.KindMaintenance, Number: "WP-0007", Title: "Pressen & „Linie“ <1>", ReleasedName: "Jürgen Öz", ReleasedAt: &rel},
		{Kind: protocol.KindTime, Number: "ZP-0001", Title: "Zeiten Dezember"},
		{Kind: protocol.KindMaintenance, Number: "WP-0008", Title: "x{Titel}{Art}"},
	}
	for _, p := range cases {
		wantS, wantT := legacyProtocolMail(p)
		gotS, gotT := document.RenderMail(document.DefaultMailProtocol(), protocolMailVars(p, "Muster GmbH"))
		if gotS != wantS || gotT != wantT {
			t.Errorf("%s: Betreff/Text weichen ab\nalt: %q | %q\nneu: %q | %q", p.Number, wantS, wantT, gotS, gotT)
		}
	}
}

func TestMailSpecDefaultsWithoutDatabase(t *testing.T) {
	h := &Handler{}
	if got := h.mailSpecFor(t.Context(), document.KindMailProtocol); got.Subject != document.DefaultMailProtocol().Subject || !got.Footer || !got.Sender {
		t.Errorf("Protokoll-Mail ohne Datenbank: %+v", got)
	}
	if got := h.mailSpecFor(t.Context(), document.KindMailGeneral); !got.Footer || !got.Sender {
		t.Errorf("allgemeine Mail ohne Datenbank: %+v", got)
	}
	if tpl, a3 := h.shiftTemplateFor(t.Context()); tpl != shiftDocTemplateDefault || a3 {
		t.Errorf("Schichtplan ohne Datenbank: %+v %v", tpl, a3)
	}
}

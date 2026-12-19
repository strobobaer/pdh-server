package web

// Gleichheitsnachweis der Mailtexte (D7): mit der mitgelieferten Mail-Definition entsteht genau der Text,
// den der Versand vor D7 fest eingebaut hatte.

import (
	"strings"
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

func TestNotifyMailDefaultIsLegacy(t *testing.T) {
	h := &Handler{}
	body := "📌 Neu für dich: Störung **Presse <3>** – & mehr\n/faults/abc\nzweite Zeile **fett**"
	wantS, wantH := systemMailContent(body, h.passwordResetBaseURL(), h.branding().AppName)
	gotS, gotH, _, custom := h.notifyMail(t.Context(), body)
	if custom || gotS != wantS || gotH != wantH {
		t.Fatalf("ohne Anpassung muss der bisherige Text entstehen: custom=%v\n%q\n%q", custom, gotS, gotH)
	}
	if wantS != "PDH – 📌 Neu für dich: Störung Presse <3> – & mehr" {
		t.Errorf("Betreff: %q", wantS)
	}
	if !strings.Contains(wantH, "Im PDH öffnen") || !strings.Contains(wantH, "Presse &lt;3&gt;") || !strings.Contains(wantH, document.NotifyHint) {
		t.Errorf("Text: %q", wantH)
	}
}

func TestNotifyMailCustomRendering(t *testing.T) {
	h := &Handler{}
	body := "Fällig: **Wartung** <b>\n/maintenance/tasks/7"
	spec := document.MailSpec{Subject: "[{App}] {Betreff}", Paragraphs: []string{"Hinweis:", "{Meldung}", "Direkt: {Link}"}, Footer: true}
	s, text, _, custom := h.notifyMailWith(t.Context(), spec, body, "https://pdh.example", "PDH")
	if !custom || s != "[PDH] Fällig: Wartung <b>" {
		t.Fatalf("Betreff: %q", s)
	}
	for _, want := range []string{"<p>Hinweis:</p>", "<b>Wartung</b> &lt;b&gt;<br>", `<a href="https://pdh.example/maintenance/tasks/7"`,
		"<p>Direkt: https://pdh.example/maintenance/tasks/7</p>"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q fehlt in %q", want, text)
		}
	}
	if strings.Contains(text, "<b>Wartung</b> <b>") {
		t.Error("Wert nicht maskiert")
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

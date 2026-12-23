package web

import (
	"html/template"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/messenger"
)

func TestLikeEscape(t *testing.T) {
	if got := likeEscape(`50%_x\y`); got != `50\%\_x\\y` {
		t.Errorf("likeEscape: %q", got)
	}
}

// Die Reihenfolge von /status ist die zentrale Dringlichkeit: hoch zuerst, dann Fälligkeit, ohne Fälligkeit zuletzt;
// derselbe Vorgang (zugewiesen und selbst gemeldet) steht nur einmal da.
func TestMergeWorkUrgencyOrderAndDedupe(t *testing.T) {
	d := func(day int) *time.Time { x := time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC); return &x }
	assigned := []myWorkRow{
		{Type: "ticket", ID: "5", Number: "TK-0005", Priority: "low"},
		{Type: "fault", ID: "1", Number: "ST-0001", Priority: "medium", Due: d(30)},
		{Type: "fault", ID: "2", Number: "ST-0002", Priority: "high", Due: d(31)},
	}
	mine := []myWorkRow{
		{Type: "fault", ID: "2", Number: "ST-0002", Priority: "high", Due: d(31)}, // doppelt
		{Type: "fault", ID: "3", Number: "ST-0003", Priority: "critical", Due: d(28)},
		{Type: "ticket", ID: "4", Number: "TK-0004", Priority: "medium", Due: d(24)},
	}
	got := mergeWork(assigned, mine)
	var order []string
	for _, w := range got {
		order = append(order, w.Number)
	}
	want := "ST-0003,ST-0002,TK-0004,ST-0001,TK-0005"
	if strings.Join(order, ",") != want {
		t.Errorf("Reihenfolge %v, erwartet %s", order, want)
	}
}

func TestStatusFormatTenAndMore(t *testing.T) {
	h := &Handler{}
	var list []myWorkRow
	for i := 1; i <= 13; i++ {
		prio := "medium"
		if i == 1 {
			prio = "high"
		}
		list = append(list, myWorkRow{Type: "fault", ID: "id", Number: "ST-" + strings.Repeat("0", 3) + string(rune('0'+i%10)), Priority: prio, Title: "Geheimer Titel <b>x</b>"})
	}
	s := msgrSession{lang: "de", row: msgrChannelRow{ShowTitles: false}}
	out := h.msgrStatusFormat(nil, s, list)
	if n := strings.Count(out, "\n• "); n != msgrStatusMax {
		t.Errorf("%d Zeilen, erwartet %d", n, msgrStatusMax)
	}
	if !strings.Contains(out, "… und 3 weitere") || !strings.Contains(out, "(13)") {
		t.Errorf("Rest fehlt: %q", out)
	}
	if strings.Contains(out, "Geheimer Titel") {
		t.Error("Titel ohne den Schalter des Betriebs")
	}
	if !strings.Contains(strings.SplitN(out, "\n", 3)[1], "hoch") {
		t.Errorf("erste Zeile ohne Dringlichkeit: %q", out)
	}
	s.row.ShowTitles = true
	if out := h.msgrStatusFormat(nil, s, list[:1]); !strings.Contains(out, "Geheimer Titel <b>x</b>") {
		t.Errorf("Titel mit Schalter fehlt: %q", out) // reiner Text: nichts wird umgeschrieben
	}
	if h.msgrStatusFormat(nil, s, nil) != messenger.Bot("de", "statusnone") {
		t.Error("leere Liste")
	}
	if len([]rune(out)) > messenger.MaxTextLen {
		t.Error("Antwort länger als erlaubt")
	}
}

// „Meine Kanäle“ zeigt den QR-Code zusammen mit Link, Hinweis und „Code erneuern“.
// qrMarker: Anfang der selbst erzeugten SVG-Grafik (das Wort <svg allein steht auch in Symbolen des Rahmens).
const qrMarker = "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox="

func TestAccountChannelsPageShowsQR(t *testing.T) {
	tmpl := loadTestTemplates(t)
	link := messenger.StartLink("PDH_Werk_Bot", "ABCDEFGH")
	svg, err := messenger.QRSVG(link)
	if err != nil {
		t.Fatal(err)
	}
	d := AccountChannelsData{Available: true, Bot: "PDH_Werk_Bot", CodeShown: "ABCD-EFGH", CodeUntil: "12:00", CodeLink: link, CodeQR: template.HTML(svg), CodeAssigned: true}
	out := renderPage(t, tmpl, "account_channels", d)
	for _, want := range []string{qrMarker, "Mit dem Handy scannen", "Code erneuern", link, `name="assigned" value="1"`, "/account/channels/telegram/code"} {
		if !strings.Contains(out, want) {
			t.Errorf("Seite enthält %q nicht", want)
		}
	}
	// ohne Link (unplausibler Bot-Name): kein QR, nur der Hinweis und der Code als Text
	d.CodeLink, d.CodeQR = "", ""
	out = renderPage(t, tmpl, "account_channels", d)
	if strings.Contains(out, qrMarker) || !strings.Contains(out, "/start ABCD-EFGH") {
		t.Error("ohne Link darf es keinen QR geben, der Code bleibt als Text")
	}
	// ohne Code (Anfangszustand) steht kein QR da
	out = renderPage(t, tmpl, "account_channels", AccountChannelsData{Available: true, Bot: "PDH_Werk_Bot"})
	if strings.Contains(out, qrMarker) || strings.Contains(out, "ABCD") {
		t.Error("QR oder Code ohne erzeugten Code")
	}
}

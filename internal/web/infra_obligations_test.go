package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestObligationDueAndState(t *testing.T) {
	done := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	if n := obligationNextDue(done, 12); n == nil || n.Format("2006-01-02") != "2027-01-31" {
		t.Errorf("12 Monate: %v", n)
	}
	if obligationNextDue(done, 0) != nil {
		t.Error("einmalig: keine neue Fälligkeit")
	}
	today := time.Date(2026, 10, 8, 15, 0, 0, 0, time.Local)
	at := func(s string) *time.Time { d, _ := time.Parse("2006-01-02", s); return &d }
	for _, c := range []struct {
		next  *time.Time
		state string
		days  int
	}{
		{at("2026-10-07"), "overdue", -1},
		{at("2026-10-08"), "soon", 0},
		{at("2026-11-07"), "soon", 30},
		{at("2026-11-08"), "ok", 31},
		{nil, "none", 0},
	} {
		if s, d := obligationState(c.next, 30, today); s != c.state || d != c.days {
			t.Errorf("%v: %s/%d, erwartet %s/%d", c.next, s, d, c.state, c.days)
		}
	}
	if l, cls := obligationStateLabel("overdue", -3); l != "seit 3 Tagen überfällig" || cls != "b-red" {
		t.Errorf("Label überfällig: %s %s", l, cls)
	}
}

func TestObligationReminderText(t *testing.T) {
	o := obligationView{InfraID: "i1", InfraName: "Presse 3", KindLabel: "Prüfpflicht", Title: "DGUV V3", Basis: "BetrSichV",
		Inspector: "Elektro Maier", NextDue: "07.11.2026", State: "soon", DaysLeft: 30}
	txt := obligationReminderText(o, "https://pdh")
	for _, want := range []string{"Prüfpflicht „DGUV V3“ an Presse 3", "in 30 Tagen fällig", "BetrSichV", "Elektro Maier", "https://pdh/infrastructure/i1?tab=checks"} {
		if !strings.Contains(txt, want) {
			t.Errorf("Erinnerung ohne %q:\n%s", want, txt)
		}
	}
	o.State, o.DaysLeft = "overdue", -2
	if !strings.Contains(obligationReminderText(o, ""), "seit 07.11.2026 überfällig") {
		t.Error("Überfällig-Text fehlt")
	}
}

func TestObligationPagesRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	ob := obligationView{ID: "o1", InfraID: "n1", Kind: "inspection", KindLabel: "Prüfpflicht", Title: "DGUV V3", Basis: "BetrSichV",
		IntervalMonths: 12, RemindDays: 30, NextDue: "07.11.2026", NextDueISO: "2026-11-07", LastDone: "07.11.2025", LastDoneISO: "2025-11-07",
		ResponsibleID: "u1", State: "soon", StateLabel: "in 30 Tagen fällig", StateClass: "b-amber",
		Log: []obligationLog{{DoneOn: "07.11.2025", Result: "defects", Defects: true, Note: "Kabel getauscht"}}}
	gbu := obligationView{ID: "o2", InfraID: "n1", Kind: "risk_assessment", KindLabel: "Gefährdungsbeurteilung", Title: "GBU Presse", State: "none", StateLabel: "ohne Termin"}
	d := InfraDetailData{Node: InfraNodeView{ID: "n1", Name: "Presse 3"}, Types: infraTypes, Obligations: []obligationView{ob, gbu}, ObligationDue: 1,
		Users: []UserOption{{ID: "u1", Name: "Eva Maier"}}, Today: "2026-10-08"}
	// nur Prüfpflichten-Recht (infrastructure.obligations), Stammdaten nicht
	d.CanInfraObligations = true
	out := renderPage(t, tmpl, "infra_detail", d)
	if strings.Contains(out, `data-tab="master"`) {
		t.Error("Prüfpflichten-Recht darf die Stammdaten nicht öffnen")
	}
	checkScripts(t, "infra_detail", out)
	for _, want := range []string{`data-tab="checks"`, `data-pane="checks"`, "Prüfpflichten", "Gefährdungsbeurteilungen", "DGUV V3", "GBU Presse",
		`action="/infrastructure/n1/obligations/o1/done"`, `action="/infrastructure/n1/obligations/o1"`, `action="/infrastructure/n1/obligations"`,
		`<option value="u1" selected>Eva Maier</option>`, `value="2026-11-07"`, "Kabel getauscht", "mit Mängeln", `id="ob-new-risk_assessment"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Anlage ohne %q", want)
		}
	}
	// ohne Recht: lesen ja, Formulare nein
	d.CanInfraObligations = false
	out = renderPage(t, tmpl, "infra_detail", d)
	if strings.Contains(out, "/obligations/o1/done") || strings.Contains(out, `id="ob-new-inspection"`) || !strings.Contains(out, "DGUV V3") {
		t.Error("ohne Recht: Liste sichtbar, Formulare nicht")
	}
	// Überblick auf der Infrastruktur-Seite
	list := renderPage(t, tmpl, "infrastructure", InfraPageData{DueObligations: []obligationView{ob}})
	if !strings.Contains(list, "Fällige Prüfungen &amp; GBU") || !strings.Contains(list, `data-rx-edit="/infrastructure/n1?tab=checks"`) {
		t.Error("Überblick fälliger Prüfungen fehlt")
	}
}

func obligationReq(t *testing.T, kind string, kv ...string) *http.Request {
	t.Helper()
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = r.ParseForm()
	return r
}

func TestObligationKindDefs(t *testing.T) {
	want := []string{"inspection", "risk_assessment", "cybersecurity", "specification"}
	if len(obligationKindDefs) != len(want) {
		t.Fatalf("Arten: %d", len(obligationKindDefs))
	}
	for i, k := range want {
		if obligationKindDefs[i].Key != k {
			t.Errorf("Platz %d: %s, erwartet %s", i, obligationKindDefs[i].Key, k)
		}
		if d, ok := obligationKindDefOf(k); !ok || d.Key != k || d.Label == "" || d.Plural == "" || d.Icon == "" || d.Empty == "" {
			t.Errorf("obligationKindDefOf(%s): %+v %v", k, d, ok)
		}
	}
	if _, ok := obligationKindDefOf("acceptance"); ok {
		t.Error("acceptance gehört nicht dazu")
	}
	if obligationKinds["specification"] != "Pflichtenheft" || obligationKinds["cybersecurity"] != "Cybersecurity" {
		t.Errorf("Bezeichnungen: %v", obligationKinds)
	}
	for _, d := range obligationKindDefs {
		if d.Cyber != (d.Key == "cybersecurity") || d.HasStatus != (d.Key == "specification") {
			t.Errorf("%s: Cyber=%v HasStatus=%v", d.Key, d.Cyber, d.HasStatus)
		}
	}
	if permInfraCyber != "infrastructure.cyber" || obligationStatusLabels["accepted"] != "Abgenommen" || len(obligationStatusLabels) != 4 {
		t.Error("Recht oder Statusbezeichnungen")
	}
}

func TestReadObligationDetails(t *testing.T) {
	m, err := readObligationDetails("cybersecurity", obligationReq(t, "", "protection", "high", "remote", "vpn", "network", " VLAN 30 "))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"protection": "high", "remote": "vpn", "remote_note": "", "network": "VLAN 30", "firmware": ""}
	if len(m) != len(want) {
		t.Fatalf("Map: %v", m)
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, erwartet %q", k, m[k], v)
		}
	}
	if _, err := readObligationDetails("cybersecurity", obligationReq(t, "", "protection", "geheim")); err == nil || err.Error() != "Schutzbedarf: bitte aus der Liste wählen" {
		t.Errorf("Schutzbedarf: %v", err)
	}
	if _, err := readObligationDetails("cybersecurity", obligationReq(t, "", "remote", "x")); err == nil || err.Error() != "Fernzugang: bitte aus der Liste wählen" {
		t.Errorf("Fernzugang: %v", err)
	}
	if _, err := readObligationDetails("cybersecurity", obligationReq(t, "", "firmware", strings.Repeat("a", 201))); err == nil {
		t.Error("201 Zeichen müssen abgelehnt werden")
	}
	if _, err := readObligationDetails("cybersecurity", obligationReq(t, "", "firmware", strings.Repeat("ä", 200))); err != nil {
		t.Errorf("200 Zeichen sind erlaubt: %v", err)
	}
	if _, err := readObligationDetails("specification", obligationReq(t, "")); err == nil || err.Error() != "Bitte Lastenheft oder Pflichtenheft wählen" {
		t.Errorf("Pflichtenheft ohne Typ: %v", err)
	}
	if m, err := readObligationDetails("specification", obligationReq(t, "", "doc_type", "lastenheft")); err != nil || m["doc_type"] != "lastenheft" {
		t.Errorf("Pflichtenheft: %v %v", m, err)
	}
	if m, err := readObligationDetails("inspection", obligationReq(t, "", "protection", "high")); err != nil || len(m) != 0 {
		t.Errorf("Prüfpflicht: %v %v", m, err)
	}
}

func TestReadObligationFormVersion(t *testing.T) {
	base := []string{"kind", "inspection", "title", "T", "interval_months", "12", "remind_days", "30"}
	if _, err := readObligationForm(obligationReq(t, "", base...)); err != nil {
		t.Fatalf("Grundfall: %v", err)
	}
	if _, err := readObligationForm(obligationReq(t, "", append(base, "version", strings.Repeat("v", 41))...)); err == nil || err.Error() != "Fassung: höchstens 40 Zeichen" {
		t.Errorf("Fassung: %v", err)
	}
	if _, err := readObligationForm(obligationReq(t, "", append(base, "partner_id", "kein-uuid")...)); err == nil || err.Error() != "Ungültiger Lieferant" {
		t.Errorf("Lieferant: %v", err)
	}
	in, err := readObligationForm(obligationReq(t, "", append(base, "version", " 1.2 ", "partner_id", "0191a2b3-c4d5-7e6f-8a9b-0c1d2e3f4a5b")...))
	if err != nil || in.version != "1.2" || in.partnerID != "0191a2b3-c4d5-7e6f-8a9b-0c1d2e3f4a5b" || len(in.details) != 0 {
		t.Errorf("gültig: %+v %v", in, err)
	}
	if _, err := readObligationForm(obligationReq(t, "", "kind", "acceptance", "title", "T", "interval_months", "0", "remind_days", "0")); err == nil || err.Error() != "Bitte die Art wählen" {
		t.Errorf("acceptance: %v", err)
	}
	if _, err := readObligationForm(obligationReq(t, "", "kind", "specification", "title", "T", "interval_months", "0", "remind_days", "0")); err == nil {
		t.Error("Pflichtenheft ohne Typ muss scheitern")
	}
}

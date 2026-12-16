package web

import (
	"regexp"
	"strings"
	"testing"
)

// obligationForms: die Formulare (Anlegen und Ändern) der Seite.
func obligationForms(out string) []string {
	return regexp.MustCompile(`(?s)<form class="rec-form ob-form".*?</form>`).FindAllString(out, -1)
}

func TestObligationPagesRender(t *testing.T) {
	tmpl := loadTestTemplates(t)
	ob := obligationView{ID: "o1", InfraID: "n1", Kind: "inspection", KindLabel: "Prüfpflicht", Title: "DGUV V3", Basis: "BetrSichV",
		IntervalMonths: 12, RemindDays: 30, NextDue: "07.11.2026", NextDueISO: "2026-11-07", LastDone: "07.11.2025", LastDoneISO: "2025-11-07",
		ResponsibleID: "u1", State: "soon", StateLabel: "in 30 Tagen fällig", StateClass: "b-amber",
		Log: []obligationLog{{DoneOn: "07.11.2025", Result: "defects", Defects: true, Note: "Kabel getauscht"}}}
	gbu := obligationView{ID: "o2", InfraID: "n1", Kind: "risk_assessment", KindLabel: "Gefährdungsbeurteilung", Title: "GBU Presse", State: "none", StateLabel: "ohne Termin"}
	spec := obligationView{ID: "o3", InfraID: "n1", Kind: "specification", KindLabel: "Pflichtenheft", Title: "Pflichtenheft Presse", State: "none", StateLabel: "ohne Termin", StateClass: "b-gray",
		Status: "draft", StatusLabel: "Entwurf", Version: "1.0", PartnerID: "p1", PartnerName: "Müller Maschinenbau",
		Details: map[string]string{"doc_type": "pflichtenheft"}}
	cyber := obligationView{ID: "o4", InfraID: "n1", Kind: "cybersecurity", KindLabel: "Cybersecurity", Title: "Bewertung Steuerung 62443", State: "soon", StateLabel: "in 10 Tagen fällig", StateClass: "b-amber",
		Details: map[string]string{"protection": "high", "remote": "vpn", "network": "VLAN 30"}}
	all := func(string) obligationRights {
		return obligationRights{View: true, Edit: true, Release: true, Delete: true}
	}
	mk := func(rt func(string) obligationRights, items ...obligationView) InfraDetailData {
		kinds := buildObligationKinds(items, rt)
		due, n, hasLog := obligationSummary(kinds)
		return InfraDetailData{Node: InfraNodeView{ID: "n1", Name: "Presse 3"}, Types: infraTypes, ObKinds: kinds, ObEditKinds: obligationEditKinds(kinds),
			ObligationDue: due, ObligationCount: n, ObligationHasLog: hasLog,
			Partners: []partnerOption{{Value: "p1", Label: "Müller Maschinenbau"}, {Value: "p2", Label: "Schmidt Steuerungen"}},
			Users:    []UserOption{{ID: "u1", Name: "Eva Maier"}}, Today: "2026-10-08"}
	}

	// alle Rechte, alle vier Arten
	d := mk(all, ob, gbu, cyber, spec)
	out := renderPage(t, tmpl, "infra_detail", d)
	if strings.Contains(out, `data-tab="master"`) {
		t.Error("Prüfpflichten-Recht darf die Stammdaten nicht öffnen")
	}
	checkScripts(t, "infra_detail", out)
	for _, want := range []string{`data-tab="checks"`, `data-pane="checks"`, "Prüfungen &amp; Nachweise", "DGUV V3", "GBU Presse",
		`action="/infrastructure/n1/obligations/o1/done"`, `action="/infrastructure/n1/obligations/o1"`, `action="/infrastructure/n1/obligations"`,
		`<option value="u1" selected>Eva Maier</option>`, `value="2026-11-07"`, "Kabel getauscht", "mit Mängeln", `id="ob-new-risk_assessment"`,
		`id="ob-new-cybersecurity"`, `id="ob-new-specification"`,
		"Schutzbedarf: hoch", "Fernzugang: VPN", "Netz: VLAN 30", "Fassung 1.0", "Müller Maschinenbau", `<span class="badge b-gray">Entwurf</span>`,
		`action="/infrastructure/n1/obligations/o3/status"`, `action="/infrastructure/n1/obligations/o3/new-version"`,
		`action="/infrastructure/n1/obligations/o3/delete"`, `action="/infrastructure/n1/obligations/o4/done"`,
		"Cybersecurity sehen nur Personen mit dem Recht dafür."} {
		if !strings.Contains(out, want) {
			t.Errorf("Anlage ohne %q", want)
		}
	}
	// Reihenfolge der Karten
	last := -1
	for _, k := range []string{"inspection", "risk_assessment", "cybersecurity", "specification"} {
		i := strings.Index(out, `data-ob-kind="`+k+`"`)
		if i < 0 || i < last {
			t.Errorf("Karte %s fehlt oder steht an falscher Stelle (%d nach %d)", k, i, last)
		}
		last = i
	}
	// Entwurf: Freigeben und Abgenommen, nicht „Zurück auf Entwurf“
	if !strings.Contains(out, `name="status" value="released"`) || !strings.Contains(out, `name="status" value="accepted"`) || strings.Contains(out, `name="status" value="draft"`) {
		t.Error("Entwurf: Freigeben und Abgenommen, kein Zurück auf Entwurf")
	}
	// Formulare: Felder je Art, nie ein Status
	forms := obligationForms(out)
	if len(forms) < 5 { // vier zum Anlegen, mindestens einer zum Ändern
		t.Fatalf("Formulare: %d", len(forms))
	}
	for _, f := range forms {
		if strings.Contains(f, `name="status"`) {
			t.Error("Formular mit Feld status")
		}
		for _, name := range []string{"protection", "remote", "remote_note", "network", "firmware"} {
			if i := strings.Index(f, `name="`+name+`"`); i >= 0 && !strings.Contains(f[:i], `data-ob-kinds="cybersecurity"`) {
				t.Errorf("%s steht nicht im Block der Art Cybersecurity", name)
			}
		}
		for _, name := range []string{"doc_type", "version", "partner_id"} {
			if i := strings.Index(f, `name="`+name+`"`); i >= 0 && !strings.Contains(f[:i], `data-ob-kinds="specification"`) {
				t.Errorf("%s steht nicht im Block der Art Pflichtenheft", name)
			}
		}
		for _, k := range []string{"inspection", "risk_assessment", "cybersecurity", "specification"} {
			if !strings.Contains(f, `<option value="`+k+`"`) {
				t.Errorf("Art-Auswahl ohne %s", k)
			}
		}
	}
	// Ändern-Formular des Cybersecurity-Eintrags: Werte vorbelegt
	if !strings.Contains(out, `<option value="high" selected>hoch</option>`) || !strings.Contains(out, `<option value="vpn" selected>VPN</option>`) || !strings.Contains(out, `value="VLAN 30"`) {
		t.Error("Cybersecurity-Angaben nicht im Formular")
	}
	if !strings.Contains(out, `<option value="p1" selected>Müller Maschinenbau</option>`) {
		t.Error("Lieferant nicht vorbelegt")
	}
	if d.ObligationDue != 2 || d.ObligationCount != 4 {
		t.Errorf("Zähler: fällig %d, gesamt %d", d.ObligationDue, d.ObligationCount)
	}

	// ohne Sicht auf Cybersecurity: nirgends im HTML, auch nicht im Zähler und in der Art-Auswahl
	noCyber := func(kind string) obligationRights {
		if kind == "cybersecurity" {
			return obligationRights{}
		}
		return all(kind)
	}
	d = mk(noCyber, ob, gbu, cyber, spec)
	if d.ObligationDue != 1 || d.ObligationCount != 3 {
		t.Errorf("Zähler ohne Cybersecurity: fällig %d, gesamt %d", d.ObligationDue, d.ObligationCount)
	}
	out = renderPage(t, tmpl, "infra_detail", d)
	for _, bad := range []string{"Cybersecurity", "cybersecurity", "Bewertung Steuerung", "Schutzbedarf", "Fernzugang", "VLAN 30", "protection", "obligations/o4", "ob-new-cyber"} {
		if strings.Contains(out, bad) {
			t.Errorf("ohne Sicht auf Cybersecurity steht %q im HTML", bad)
		}
	}
	if !strings.Contains(out, "Pflichtenheft Presse") {
		t.Error("die übrigen Arten fehlen")
	}

	// Bearbeiten ohne Freigabe: ändern und neue Fassung, aber weder freigeben noch löschen
	editOnly := func(string) obligationRights { return obligationRights{View: true, Edit: true} }
	out = renderPage(t, tmpl, "infra_detail", mk(editOnly, ob, spec))
	if strings.Contains(out, "/obligations/o3/status") || strings.Contains(out, "/obligations/o3/delete") || strings.Contains(out, "/obligations/o1/delete") {
		t.Error("ohne Freigabe-/Löschrecht kein Status- und Löschformular")
	}
	if !strings.Contains(out, "/obligations/o3/new-version") || !strings.Contains(out, `action="/infrastructure/n1/obligations/o3"`) {
		t.Error("mit Bearbeiten-Recht: neue Fassung und Ändern")
	}
	// nur Freigabe (kein Bearbeiten): Status ja, neue Fassung, Ändern und Anlegen nein
	releaseOnly := func(string) obligationRights { return obligationRights{View: true, Release: true} }
	out = renderPage(t, tmpl, "infra_detail", mk(releaseOnly, spec))
	if !strings.Contains(out, "/obligations/o3/status") || strings.Contains(out, "/new-version") || strings.Contains(out, `action="/infrastructure/n1/obligations/o3"`) ||
		strings.Contains(out, `id="ob-new-specification"`) {
		t.Error("nur Freigabe: Status ja, Fassung/Ändern/Anlegen nein")
	}
	// ohne Recht: lesen ja, Formulare nein
	readOnly := func(string) obligationRights { return obligationRights{View: true} }
	out = renderPage(t, tmpl, "infra_detail", mk(readOnly, ob, spec))
	if strings.Contains(out, "/obligations/o1/done") || strings.Contains(out, `id="ob-new-inspection"`) || strings.Contains(out, `<form class="rec-form ob-form"`) ||
		strings.Contains(out, "/obligations/o3/status") || !strings.Contains(out, "DGUV V3") {
		t.Error("ohne Recht: Liste sichtbar, Formulare nicht")
	}

	// freigegeben und abgenommen: kein Ändern, Erledigen und neue Fassung ja, Zurück auf Entwurf mit Freigabe-Recht
	for _, st := range []string{"released", "accepted"} {
		s := spec
		s.Status, s.StatusLabel, s.ReleasedBy, s.ReleasedOn = st, obligationStatusLabels[st], "Eva Maier", "05.12.2026"
		out = renderPage(t, tmpl, "infra_detail", mk(all, s))
		if strings.Contains(out, `action="/infrastructure/n1/obligations/o3"`) || strings.Contains(out, `onclick="obToggle(this,'.ob-edit')"`) {
			t.Errorf("%s: Pflichtenheft darf nicht änderbar sein", st)
		}
		for _, want := range []string{"/obligations/o3/done", "/obligations/o3/new-version", `name="status" value="draft"`, "05.12.2026", `<span class="badge b-green">` + obligationStatusLabels[st] + `</span>`} {
			if !strings.Contains(out, want) {
				t.Errorf("%s ohne %q", st, want)
			}
		}
	}
	// ersetzt: eingeklappt unter „Frühere Fassungen“, nur Löschen mit Recht
	old := spec
	old.ID, old.Status, old.StatusLabel, old.Version = "o5", "superseded", "Ersetzt", "0.9"
	cur := spec
	cur.Version = "1.0"
	out = renderPage(t, tmpl, "infra_detail", mk(all, cur, old))
	i := strings.Index(out, `<details class="ob-older">`)
	if i < 0 || !strings.Contains(out[i:], "Frühere Fassungen") || !strings.Contains(out[i:], "Fassung 0.9") || strings.Contains(out[:i], "Fassung 0.9") {
		t.Error("ersetzte Fassung gehört unter „Frühere Fassungen“")
	}
	for _, bad := range []string{"/obligations/o5/done", `action="/infrastructure/n1/obligations/o5"`, "/obligations/o5/status", "/obligations/o5/new-version"} {
		if strings.Contains(out, bad) {
			t.Errorf("ersetzte Fassung bietet %q an", bad)
		}
	}
	if !strings.Contains(out, "/obligations/o5/delete") {
		t.Error("ersetzte Fassung: Löschen mit Recht fehlt")
	}
	if strings.Contains(renderPage(t, tmpl, "infra_detail", mk(editOnly, cur, old)), "/obligations/o5/delete") {
		t.Error("ersetzte Fassung: Löschen ohne Recht")
	}
	// leere Karte: Text der Art
	out = renderPage(t, tmpl, "infra_detail", mk(all))
	for _, def := range obligationKindDefs {
		if !strings.Contains(out, def.Empty) {
			t.Errorf("leere Karte %s ohne Text", def.Key)
		}
	}
	// Überblick auf der Infrastruktur-Seite
	list := renderPage(t, tmpl, "infrastructure", InfraPageData{DueObligations: []obligationView{ob}})
	if !strings.Contains(list, "Fällige Prüfungen &amp; Nachweise") || !strings.Contains(list, `data-rx-edit="/infrastructure/n1?tab=checks"`) {
		t.Error("Überblick fälliger Prüfungen fehlt")
	}
}

// Anzeige der Angaben: Zuordnung an einer Stelle, leere Angaben fehlen, die Werte stimmen mit der Prüfung überein.
func TestObligationDetailItems(t *testing.T) {
	o := obligationView{Kind: "cybersecurity", Details: map[string]string{"protection": "very_high", "remote": "vendor", "remote_note": "Portal", "network": "", "firmware": "V2.3"}}
	got := o.DetailItems()
	want := []obligationDetailItem{{"Schutzbedarf", "sehr hoch", false}, {"Fernzugang", "Hersteller", false}, {"Hinweis zum Fernzugang", "Portal", true}, {"Firmware-/Patchstand", "V2.3", true}}
	if len(got) != len(want) {
		t.Fatalf("Angaben: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Angabe %d: %+v, erwartet %+v", i, got[i], want[i])
		}
	}
	if (obligationView{Kind: "inspection", Details: map[string]string{"protection": "high"}}).DetailItems() != nil {
		t.Error("nur Cybersecurity zeigt Angaben")
	}
	if (obligationView{Kind: "specification", Details: map[string]string{"doc_type": "lastenheft"}}).DocType() != "Lastenheft" {
		t.Error("Dokumentart")
	}
	// jeder Wert der Auswahl wird vom Server angenommen
	for _, c := range []struct {
		kind, field string
		opts        []obligationOption
	}{{"cybersecurity", "protection", obligationProtectionOptions}, {"cybersecurity", "remote", obligationRemoteOptions}, {"specification", "doc_type", obligationDocTypeOptions}} {
		for _, op := range c.opts {
			if _, err := readObligationDetails(c.kind, obligationReq(t, "", c.field, op.Value, "doc_type", "lastenheft")); err != nil {
				t.Errorf("%s=%s: %v", c.field, op.Value, err)
			}
		}
	}
}

// buildObligationKinds: Arten ohne Sicht fehlen samt Einträgen; der Zähler zählt nur Sichtbares ohne ersetzte Fassungen.
func TestBuildObligationKinds(t *testing.T) {
	list := []obligationView{
		{ID: "a", Kind: "inspection", State: "overdue"},
		{ID: "b", Kind: "cybersecurity", State: "overdue", Log: []obligationLog{{Note: "x"}}},
		{ID: "c", Kind: "specification", State: "soon", Status: "superseded"},
		{ID: "d", Kind: "specification", State: "ok", Status: "draft"},
	}
	kinds := buildObligationKinds(list, func(k string) obligationRights {
		return obligationRights{View: k != "cybersecurity", Edit: k == "inspection"}
	})
	if len(kinds) != 4 || kinds[0].Def.Key != "inspection" || kinds[1].Def.Key != "replacement" || kinds[2].Def.Key != "risk_assessment" || kinds[3].Def.Key != "specification" || len(kinds[3].Items) != 2 {
		t.Fatalf("Arten: %+v", kinds)
	}
	if due, n, hasLog := obligationSummary(kinds); due != 1 || n != 2 || hasLog {
		t.Errorf("Zähler: %d %d %v", due, n, hasLog)
	}
	if e := obligationEditKinds(kinds); len(e) != 1 || e[0].Key != "inspection" {
		t.Errorf("Arten zum Ändern: %+v", e)
	}
}

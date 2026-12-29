package web

import (
	"net/url"
	"strings"
	"testing"
)

const legalTestID = "11111111-1111-4111-8111-111111111111"

func TestLegalDutyCatalogBelongsToSources(t *testing.T) {
	sources := map[string]legalShipped{}
	for _, s := range legalCatalog {
		sources[s.Key] = s
	}
	seen := map[string]bool{}
	for _, d := range legalDutyCatalog {
		if seen[d.Key] {
			t.Errorf("%s doppelt", d.Key)
		}
		seen[d.Key] = true
		s, ok := sources[d.Source]
		if !ok {
			t.Errorf("%s: Vorschrift %s fehlt im Katalog", d.Key, d.Source)
			continue
		}
		if s.Mark == "U" {
			t.Errorf("%s: Quelle ist als unsicher gekennzeichnet", d.Key)
		}
		// Gesetz, Paragraf, Link und Stand gehören an jeden Vorschlag
		if d.Title == "" || d.Paragraph == "" || !strings.HasPrefix(d.Link, "https://") || s.Edition == "" || d.Description == "" {
			t.Errorf("%s: Angabe fehlt", d.Key)
		}
		kinds := legalDutyKinds
		if d.Company { // betriebliche Pflichten haben eigene Arten
			kinds = legalCompanyKinds
		}
		if legalLabel(legalBindings, d.Binding) == "" || legalLabel(kinds, d.Kind) == "" || d.Months < legalOpenTerm || d.Months > 240 {
			t.Errorf("%s: %q %q %d", d.Key, d.Binding, d.Kind, d.Months)
		}
		if len([]rune(d.Title)) > 200 || len([]rune(d.Paragraph)) > 200 || len([]rune(d.Inspector)) > 200 || len([]rune(d.Proof)) > 300 || len([]rune(d.Description)) > 2000 {
			t.Errorf("%s: Text zu lang", d.Key)
		}
	}
	if len(seen) < 40 {
		t.Errorf("nur %d Vorschläge", len(seen))
	}
}

func TestLegalGroups(t *testing.T) {
	for key, want := range map[string]string{"bm-betrsichv": "verordnung", "bm-dguv-v3": "dguv", "bm-asr-a2-2": "regel", "bm-masch-vo": "eu"} {
		if got := legalGroupFor(key, "gesetz"); got != want {
			t.Errorf("%s: %q statt %q", key, got, want)
		}
	}
	for _, s := range legalCatalog {
		if legalGroupLabel(legalGroupFor(s.Key, s.Kind)) == "" {
			t.Errorf("%s ohne Gruppe", s.Key)
		}
	}
	for _, g := range legalGroups { // die Art der alten Liste folgt der Gruppe
		if legalLabel(legalKinds, legalKindFor(g.Key)) == "" {
			t.Errorf("Gruppe %s: Art %q", g.Key, legalKindFor(g.Key))
		}
	}
}

func TestParseLegalRegister(t *testing.T) {
	good := url.Values{"title": {"BetrSichV"}, "grp": {"verordnung"}, "citation": {"§ 14"}, "url": {"https://example.org/a"}, "edition": {"Stand A"},
		"mark": {"G"}, "valid_from": {"2026-01-01"}}
	with := func(k, v string) url.Values {
		f := url.Values{}
		for a, b := range good {
			f[a] = b
		}
		f.Set(k, v)
		return f
	}
	s, err := parseLegalForm(good, "2026-12-28")
	if err != nil || s.Grp != "verordnung" || !s.InRegister || s.Kind != legalKindFor("verordnung") {
		t.Fatalf("gültig: %+v %v", s, err)
	}
	own := with("url", "")
	own.Set("grp", "eigen")
	if _, err := parseLegalForm(own, "2026-12-28"); err != nil {
		t.Errorf("eigene Auflage ohne Link: %v", err)
	}
	for name, f := range map[string]url.Values{"ohne Fundstelle": with("citation", " "), "ohne Link": with("url", ""), "ohne Stand": with("edition", ""),
		"unbekannte Gruppe": with("grp", "x"), "Gruppe leer": with("grp", ""), "bis vor von": with("valid_to", "2025-01-01"), "falsches Datum": with("valid_from", "gestern"),
		"lange Kurzfassung": with("summary", strings.Repeat("ä", 4001))} {
		if _, err := parseLegalForm(f, "2026-12-28"); err == nil {
			t.Errorf("%s angenommen", name)
		}
	}
}

func TestParseLegalDuty(t *testing.T) {
	form := func(k, v string) url.Values {
		f := url.Values{"source_id": {legalTestID}, "title": {"Regale prüfen"}, "paragraph": {"§ 14"}, "binding": {legalRequired}, "kind": {"inspection"},
			"interval_months": {"12"}, "remind_days": {"30"}}
		if k != "" {
			f.Set(k, v)
		}
		return f
	}
	if d, err := parseLegalDuty(form("", "")); err != nil || d.Months != 12 || d.monthsArg() != 12 {
		t.Errorf("gültig: %+v %v", d, err)
	}
	if d, err := parseLegalDuty(form("interval_months", "")); err != nil || d.Months != legalOpenTerm || d.monthsArg() != nil || d.MonthsText() != "" {
		t.Errorf("Frist offen: %+v %v", d, err)
	}
	if d, err := parseLegalDuty(form("interval_months", "0")); err != nil || d.TermText("de") != "einmalig" {
		t.Errorf("einmalig: %+v %v", d, err)
	}
	for k, v := range map[string]string{"title": "", "paragraph": "", "source_id": "x", "binding": "muss", "kind": "cybersecurity", "interval_months": "241",
		"remind_days": "-1", "link": "javascript:alert(1)", "responsible_id": "' OR 1=1", "description": strings.Repeat("x", 2001)} {
		if _, err := parseLegalDuty(form(k, v)); err == nil {
			t.Errorf("%s = %.20q angenommen", k, v)
		}
	}
}

func TestParseLegalApply(t *testing.T) {
	form := func(kv ...string) url.Values {
		f := url.Values{"interval_months": {"12"}, "remind_days": {"30"}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	insp := legalDuty{Kind: "inspection"}
	f, err := parseLegalApply(form("last_done", "2026-01-15", "month_end", "1"), insp)
	if err != nil || f.next == nil || f.next.Format("2006-01-02") != "2027-01-31" {
		t.Errorf("gerechnet zum Monatsende: %v %v", f.next, err)
	}
	if f, err = parseLegalApply(form("next_due", "2027-02-10", "month_end", "1"), insp); err != nil || f.next.Format("2006-01-02") != "2027-02-28" {
		t.Errorf("von Hand zum Monatsende: %v %v", f.next, err)
	}
	if f, err = parseLegalApply(form(), insp); err != nil || f.next != nil {
		t.Errorf("ohne Datum: %v %v", f.next, err)
	}
	if f, err = parseLegalApply(form("month_end", "1", "create_task", "1"), legalDuty{Kind: "risk_assessment"}); err != nil || f.MonthEnd || f.CreateTask {
		t.Errorf("Gefährdungsbeurteilung mit Auftrag: %+v %v", f, err)
	}
	for _, bad := range [][]string{{"interval_months", ""}, {"interval_months", "-1"}, {"remind_days", "400"}, {"last_done", "2999-01-01"}, {"next_due", "x"},
		{"responsible_to", "x"}, {"inspector", strings.Repeat("x", 201)}} {
		if _, err := parseLegalApply(form(bad...), insp); err == nil {
			t.Errorf("%v angenommen", bad)
		}
	}
}

func TestLegalRegisterGate(t *testing.T) {
	for path, want := range map[string]string{
		"/rechtsquellen/" + legalTestID + "/gilt":                permLegalEdit,
		"/rechtsquellen/pflicht":                                 permLegalEdit,
		"/rechtsquellen/pflicht/" + legalTestID:                  permLegalEdit,
		"/rechtsquellen/pflicht/" + legalTestID + "/bestaetigen": permLegalEdit,
		"/rechtsquellen/pflicht/" + legalTestID + "/delete":      permLegalAdmin,
		"/rechtsquellen/pflichtvorschlag/uebernehmen":            permLegalEdit,
		"/rechtsquellen/pflichtvorschlag/verwerfen":              permLegalEdit,
	} {
		_, perm, ref, _, hit := matchGate("POST", path)
		if !hit || perm != want || ref != gateEverywhere {
			t.Errorf("%s: Treffer %v Recht %q Typ %q", path, hit, perm, ref)
		}
	}
}

func TestLegalTree(t *testing.T) {
	rows := []legalSource{{ID: "a", Title: "Offen", Grp: "gesetz", Applies: "open"}, {ID: "b", Title: "Geändert", Grp: "gesetz", Applies: "yes", DutiesChanged: 1},
		{ID: "c", Title: "Fremd", Grp: "eigen", Applies: "no"}}
	if got := legalFilterRows(rows, "gesetz", "", ""); len(got) != 2 {
		t.Errorf("Gruppe: %d", len(got))
	}
	if got := legalFilterRows(rows, "", "open", ""); len(got) != 1 || got[0].ID != "a" {
		t.Errorf("unbewertet: %v", got)
	}
	if got := legalFilterRows(rows, "", "", "geaendert"); len(got) != 1 || got[0].ID != "b" {
		t.Errorf("geändert: %v", got)
	}
}

func TestLegalWidgetInCatalog(t *testing.T) {
	d, ok := widgetDef("list_legal")
	if !ok || d.Perm != permLegalView+"|"+permLegalEdit || d.Refresh == 0 || d.Empty == "" {
		t.Errorf("Widget: %v %+v", ok, d)
	}
}

// Eine Frist vor dem letzten Erledigen ist immer ein Tippfehler.
func TestLegalApplyDueBeforeDone(t *testing.T) {
	f := url.Values{"interval_months": {"12"}, "remind_days": {"30"}, "last_done": {"2026-06-15"}, "next_due": {"2026-06-14"}}
	if _, err := parseLegalApply(f, legalDuty{Kind: "inspection"}); err == nil {
		t.Error("Frist vor „zuletzt erledigt“ angenommen")
	}
	f.Set("next_due", "2026-06-15")
	if _, err := parseLegalApply(f, legalDuty{Kind: "inspection"}); err != nil {
		t.Errorf("gleicher Tag abgelehnt: %v", err)
	}
	// zählt die Frist am Monatsende, gilt das Monatsende
	f.Set("next_due", "2026-06-01")
	f.Set("month_end", "1")
	if _, err := parseLegalApply(f, legalDuty{Kind: "inspection"}); err != nil {
		t.Errorf("Monatsende nach „zuletzt erledigt“ abgelehnt: %v", err)
	}
}

// Nach einem Fehler steht alles wieder im Formular, auch was hinter dem Fehler kommt.
func TestLegalFormsKeepInput(t *testing.T) {
	d, err := parseLegalDuty(url.Values{"source_id": {legalTestID}, "title": {""}, "paragraph": {"§ 1"}, "binding": {legalRequired}, "kind": {"inspection"},
		"interval_months": {"7"}, "remind_days": {"12"}})
	if err == nil || d.MonthsText() != "7" || d.Remind != 12 {
		t.Errorf("Pflicht: Turnus %q, Erinnerung %d, %v", d.MonthsText(), d.Remind, err)
	}
	// bewusst geleert bleibt leer, die Vorgabe gilt erst beim Speichern
	if d, _ = parseLegalDuty(url.Values{"interval_months": {""}, "remind_days": {""}}); d.RemindText() != "" || d.MonthsText() != "" {
		t.Errorf("Pflicht, geleert: Turnus %q, Erinnerung %q", d.MonthsText(), d.RemindText())
	}
	empty, _ := parseLegalForm(url.Values{"title": {"x"}, "interval_months": {""}}, "2026-12-28")
	if empty.ID = legalTestID; empty.MonthsText() != "" {
		t.Errorf("Vorschrift, geleert: Abstand %q", empty.MonthsText())
	}
	if (legalDuty{Remind: 30}).RemindText() != "30" || (legalSource{ID: legalTestID, Months: 12}).MonthsText() != "12" {
		t.Error("ohne Eingabe fehlt der gespeicherte Wert")
	}
	s, err := parseLegalForm(url.Values{"title": {"x"}, "grp": {"gesetz"}, "citation": {"§ 1"}, "url": {"ftp://x"}, "edition": {"Stand A"}, "mark": {"G"},
		"summary": {"kurz"}, "valid_from": {"2026-01-01"}, "interval_months": {"7"}, "check_url": {"https://example.org"}, "check_mode": {"manual"}}, "2026-12-28")
	if err == nil || s.Months != 7 || s.Edition != "Stand A" || s.Grp != "gesetz" || s.Summary != "kurz" || s.ValidFrom != "2026-01-01" || s.CheckURL == "" {
		t.Errorf("Vorschrift: %+v %v", s, err)
	}
}

// Katalog: Ausnahmen, Fundstellen und Höchstfristen wie in den Verordnungen (gelesen am 29.12.2026).
func TestLegalDutyCatalogDetails(t *testing.T) {
	at := map[string]legalDutyShipped{}
	for _, d := range legalDutyCatalog {
		at[d.Key] = d
		// Anhang 3 Abschnitt 1 Nr. 3.3 und Abschnitt 2 Nr. 4.2
		if d.Source == "bm-betrsichv-krane" && !strings.Contains(d.Proof, "gesamte Verwendungsdauer") {
			t.Errorf("%s: Aufbewahrung fehlt: %s", d.Key, d.Proof)
		}
		// DGUV und ASR darf das PDH nicht abrufen: Das steht an jedem solchen Vorschlag
		if official := strings.HasPrefix(d.Link, legalGII); official == strings.Contains(d.Description, "nicht am amtlichen Original gelesen") {
			t.Errorf("%s: Hinweis zur Quelle passt nicht: %s", d.Key, d.Description)
		}
		term := legalDutySuggestion{legalDutyShipped: d}.TermText("de")
		latest := strings.HasPrefix(term, "spätestens alle ")
		fixed := d.Source == "bm-awsv" || d.Source == "bm-stvzo-29" || d.Binding == legalGuide || d.Months < 1
		if latest == fixed {
			t.Errorf("%s: %q", d.Key, term)
		}
	}
	outside := at["bm-betrsichv/behaelter-aussen"].Description
	for _, s := range []string{"feuer", "abgas", "elektrisch beheizt", "Nr. 5.6", "Tabelle 12"} {
		if !strings.Contains(outside, s) {
			t.Errorf("äußere Prüfung: %q fehlt: %s", s, outside)
		}
	}
	if s := at["bm-stvzo-29/sp"].Description; !strings.Contains(s, "(Nr. 2.4)") || strings.Contains(s, "2.3") {
		t.Errorf("Sicherheitsprüfung: %s", s)
	}
	if s := at["bm-stvzo-29/hu-lkw"].Description; !strings.Contains(s, "(Nr. 2.3)") {
		t.Errorf("Hauptuntersuchung: %s", s)
	}
}

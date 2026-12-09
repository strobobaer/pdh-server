package web

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Kiosk-Ansicht der Betriebsmittelausgabe (0.82.141): Seite in beiden Rahmen ohne Datenbank gerendert,
// Kacheln und Knöpfe mindestens 64 px, Skript ohne Vorlagen-Syntax.

func bmKioskTestData(newFrame bool, step, mode string) BMData {
	d := BMData{CanIssue: true, CanOrder: true, Tab: "start", Once: "o1", Stelle: "11111111-1111-4111-8111-111111111111", StelleLabel: "Zentrallager"}
	d.Lang, d.Page, d.NewFrame = "de", "bm", newFrame
	d.Look = d.Brand.DefaultLook()
	d.Tabs = bmTabsFor(true, true, true, nil)
	d.Stellen = []partnerOption{{Value: d.Stelle, Label: d.StelleLabel}}
	d.Person, d.PersonName = "22222222-2222-4222-8222-222222222222", "Anna Beispiel"
	d.CostCenters = []partnerOption{{Value: "33333333-3333-4333-8333-333333333333", Label: "100 · Fertigung"}}
	d.Anlagen = []partnerOption{{Value: "44444444-4444-4444-8444-444444444444", Label: "Halle A › Presse 1"}}
	k := &bmKiosk{Step: step, Mode: mode, ModeLabel: bmModes[mode], CanIssue: true, CanOrder: true, ShowPrice: true, BackHref: "/bm?tab=start", ExpireDays: 7}
	k.Top = []bmKTile{{Key: "q_a", ID: "a", Number: "H-1", Name: "Handschuh", Unit: "Paar", QtyText: "10", Price: "1,00", Qty: 10, Freq: 5}}
	k.All = []bmKTile{{Key: "q_b", ID: "b", Number: "S-1", Name: "Schürze", Unit: "Stk", QtyText: "0", Price: "2,50", Out: true, Returnable: true}}
	k.Lines = []bmKLine{{Name: "H-1 · Handschuh", Qty: "2", Unit: "Paar"}}
	k.Hidden = []bmKHidden{{"q_a", "2"}}
	k.CostID, k.CostName, k.CostFromInfra, k.Anlage = "33333333-3333-4333-8333-333333333333", "100 · Fertigung", true, "44444444-4444-4444-8444-444444444444"
	k.Pickup, k.PickupMin, k.PickupMax = "2026-12-10", "2026-12-09", "2027-03-09"
	k.OpenReservations = []bmKRes{{ID: "r1", Person: "Anna Beispiel", Part: "H-1 · Handschuh", Qty: "2", Unit: "Paar", Pickup: "10.12.2026", CanCancel: true}}
	d.K = k
	return d
}

// Ausgabestelle = Lagerort mit Unterorten: bei Bestand an mehreren Orten erscheint die Ortsauswahl im Korb.
func TestBMKioskPlaceSelect(t *testing.T) {
	d := bmKioskTestData(true, "2", "ausgabe")
	d.K.Top[0].Places = []bmKPlace{{ID: "p1", Label: "Regal 1 › Fach 2", Qty: "5", Sel: true}, {ID: "p2", Label: "Regal 3", Qty: "2"}}
	out := renderFrameForTest(t, "bm", d)
	for _, w := range []string{`name="n_a"`, `Regal 1 › Fach 2 (5)`, `value="p1" selected`, `value="p2"`} {
		if !strings.Contains(out, w) {
			t.Errorf("Ortsauswahl ohne %q", w)
		}
	}
	d.K.Top[0].Places, d.K.Top[0].Auto = []bmKPlace{{ID: "p1", Label: "Fach", Qty: "1"}, {ID: "p2", Label: "Regal", Qty: "2"}}, true
	if out := renderFrameForTest(t, "bm", d); !strings.Contains(out, `<option value="">automatisch`) {
		t.Error("Rückgabe ohne Wahl „automatisch“")
	}
}

func TestBMKioskRendersInBothFrames(t *testing.T) {
	for _, nf := range []bool{false, true} {
		for _, c := range []struct{ step, mode string }{{"1", ""}, {"2", "ausgabe"}, {"2", "reservierung"}, {"2", "rueckgabe"}, {"3", "ausgabe"}, {"3", "reservierung"}, {"3", "rueckgabe"}, {"done", "ausgabe"}} {
			d := bmKioskTestData(nf, c.step, c.mode)
			if c.step == "done" {
				d.Message = "1 Position(en) ausgegeben"
			}
			out := renderFrameForTest(t, "bm", d)
			for _, want := range []string{`id="bmk"`, `data-bmk-step="` + c.step + `"`, uiURL("pdh-bm.css"), uiURL("pdh-bm.js")} {
				if !strings.Contains(out, want) {
					t.Errorf("neu=%v %s/%s: ohne %q", nf, c.step, c.mode, want)
				}
			}
			switch c.step {
			case "1":
				for _, w := range []string{`mode=ausgabe`, `mode=rueckgabe`, `mode=reservierung`, "Stornieren"} {
					if !strings.Contains(out, w) {
						t.Errorf("Schritt 1 ohne %q", w)
					}
				}
			case "2":
				if c.mode != "rueckgabe" {
					for _, w := range []string{"Häufig genutzt", `name="q_a"`, "nicht vorrätig", `data-bmk-search`} {
						if !strings.Contains(out, w) {
							t.Errorf("Schritt 2 %s ohne %q", c.mode, w)
						}
					}
				}
			case "3":
				if c.mode == "ausgabe" && !strings.Contains(out, "von der Anlage übernommen") {
					t.Error("Schritt 3: übernommene Kostenstelle wird nicht angezeigt")
				}
				if c.mode == "reservierung" && !strings.Contains(out, `name="abholung"`) {
					t.Error("Schritt 3 Reservierung ohne Abholtag")
				}
				if !strings.Contains(out, `name="once"`) {
					t.Error("Schritt 3 ohne Einmal-Kennung")
				}
			}
		}
	}
}

// Ohne Anlage UND ohne Kostenstelle steht eine echte Fehlermeldung (role=alert) da und „Buchen“ ist gesperrt;
// eine Anlage ohne Kostenstelle ist nur ein Hinweis, „Buchen“ bleibt frei.
func TestBMKioskNoCostCenterIsAlert(t *testing.T) {
	d := bmKioskTestData(true, "3", "ausgabe")
	d.K.CostID, d.K.CostFromInfra, d.K.NoCost, d.K.TargetChecked, d.K.Anlage = "", false, true, true, ""
	out := renderFrameForTest(t, "bm", d)
	if !strings.Contains(out, `class="alert alert-error" role="alert">Bitte eine Kostenstelle oder eine Anlage wählen.`) {
		t.Error("Fehlermeldung als alert fehlt")
	}
	if !regexp.MustCompile(`class="btn btn-primary bmk-btn bmk-go" type="submit" disabled`).MatchString(out) {
		t.Error("Buchen nicht gesperrt")
	}
	d.K.NoCost, d.K.Anlage = false, "44444444-4444-4444-8444-444444444444"
	out = renderFrameForTest(t, "bm", d)
	if strings.Contains(out, "alert-error") || !strings.Contains(out, "Du kannst optional eine Kostenstelle wählen") {
		t.Error("Anlage ohne Kostenstelle: Hinweis statt Fehler erwartet")
	}
	if regexp.MustCompile(`bmk-go" type="submit" disabled`).MatchString(out) {
		t.Error("Buchen bei Anlage ohne Kostenstelle gesperrt")
	}
}
// Kacheln, Knöpfe und Eingaben sind mindestens 64 px hoch (Finger, kein Hover).
func TestBMKioskTouchTargets(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-bm.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, sel := range []string{".bmk-in{", ".bmk-btn{", ".bmk-tile{", ".bmk-tile-main{", ".bmk-step{", ".bmk-mode{"} {
		i := strings.Index(css, sel)
		if i < 0 {
			t.Fatalf("pdh-bm.css ohne %s", sel)
		}
		rule := css[i : i+strings.Index(css[i:], "}")]
		m := regexp.MustCompile(`min-height:(\d+)px`).FindStringSubmatch(rule)
		if m == nil || m[1] < "64" && len(m[1]) < 3 {
			t.Errorf("%s: min-height unter 64 px (%v)", sel, m)
		}
	}
	js, err := os.ReadFile(filepath.Join("..", "..", "web", "static", "ui", "pdh-bm.js"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "{{") || strings.Contains(css, "{{") {
		t.Error("Vorlagen-Syntax in web/static/ui")
	}
}

// Korb und Auswahl gehen als Adresse mit; die Kartennummer nie.
func TestBMKioskURLKeepsBasket(t *testing.T) {
	v := url.Values{"tab": {"start"}, "mode": {"ausgabe"}, "stelle": {"s"}, "q_a": {"2"}, "r_x|y|z": {"1"}, "karte": {"123456"}, "q_bad": {"0"}}
	u := bmKioskURL(v, map[string]string{"step": "3"})
	for _, w := range []string{"mode=ausgabe", "q_a=2", "step=3"} {
		if !strings.Contains(u, w) {
			t.Errorf("%q ohne %s", u, w)
		}
	}
	if strings.Contains(u, "karte") || strings.Contains(u, "123456") || strings.Contains(u, "q_bad") {
		t.Errorf("Adresse enthält Unerwünschtes: %s", u)
	}
}

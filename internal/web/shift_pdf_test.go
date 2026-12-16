package web

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// shiftPDFPages: Text je Seite (pdftotext); ohne das Programm wird der Test übersprungen.
func shiftPDFPages(t *testing.T, data []byte) []string {
	t.Helper()
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext nicht vorhanden")
	}
	f := filepath.Join(t.TempDir(), "plan.pdf")
	if err := os.WriteFile(f, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "-enc", "UTF-8", "-layout", f, "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	pages := strings.Split(strings.TrimRight(string(out), "\f"), "\f")
	n, err := api.PageCount(context.Background(), bytes.NewReader(data), model.NewDefaultConfiguration())
	if err != nil || n != len(pages) {
		t.Fatalf("Seitenzahl: pdfcpu %d, pdftotext %d, %v", n, len(pages), err)
	}
	return pages
}

// shiftPDFSample: Beispieldaten mit rumänischen, türkischen und mazedonischen Namen.
func shiftPDFSample(persons, days int, a3 bool) *shiftPDFDoc {
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.Local) // Montag, mit Weihnachten
	d := &shiftPDFDoc{Lang: "de", A3: a3, Model: "3-Schicht", Stamp: start,
		Company: "Muster Werke GmbH", Address: "Industriestraße 5 · 86150 Augsburg", Legal: "Muster Werke GmbH · HRB 1", By: "Jürgen Öz",
		Shifts: []shiftPDFLegend{{"F", "Frühschicht 06:00–14:00", "#3B82F6"}, {"S", "Spätschicht 14:00–22:00", "#F59E0B"}, {"N", "Nachtschicht 22:00–06:00", "#8B5CF6"}},
		Duties: []shiftPDFLegend{{"RB", "Rufbereitschaft", "#EF4444"}}, Absences: []shiftPDFLegend{{Code: "Url", Text: "Urlaub"}, {Code: "abw", Text: "abwesend"}},
		Phones: []shiftPDFPhone{{"Rufbereitschaft", "Ștefan Țurcanu", "+49 170 1234567"}}, HasDraft: true, HasPending: true}
	for i := 0; i < days; i++ {
		day := shiftPDFDay{Date: start.AddDate(0, 0, i)}
		if day.Date.Month() == 12 && day.Date.Day() == 25 {
			day.Holiday = "1. Weihnachtstag"
		}
		d.Days = append(d.Days, day)
	}
	names := []string{"Ștefan Țurcanu", "Gül Şahin-Yıldız", "Ѓорѓи Ќосевски", "Jürgen Weißmüller", "Maximiliane Alexandra Freifrau von und zu Hohenstein-Lichtenberg"}
	shifts := []struct{ c, t, col string }{{"F", "06–14", "#3B82F6"}, {"S", "14–22", "#F59E0B"}, {"N", "22–06", "#8B5CF6"}}
	for g := 0; g < 2; g++ {
		group := shiftPDFGroup{Title: []string{"Instandhaltung", "Producție Üretim"}[g]}
		for i := g; i < persons; i += 2 {
			row := shiftPDFRow{Name: fmt.Sprintf("P%03d %s", i, names[i%len(names)]), Cells: map[string][]shiftPDFEntry{}}
			for j, day := range d.Days {
				k := day.Date.Format(dayISO)
				if wd := day.Date.Weekday(); wd == time.Saturday || wd == time.Sunday {
					continue
				}
				s := shifts[(i+j/7)%3]
				row.Cells[k] = []shiftPDFEntry{{Kind: shiftPDFShift, Code: s.c, Time: s.t, Color: s.col, Draft: j > 9}}
				if i%7 == 0 && j < 7 {
					row.Cells[k] = append(row.Cells[k], shiftPDFEntry{Kind: shiftPDFDuty, Code: "RB", Color: "#EF4444"})
				}
				if i%9 == 3 && j >= 2 && j <= 4 {
					row.Cells[k] = []shiftPDFEntry{{Kind: shiftPDFAbsence, Code: "Url", Pending: i%2 == 0}}
				}
			}
			group.Rows = append(group.Rows, row)
		}
		d.Groups = append(d.Groups, group)
	}
	return d
}

func TestShiftPDFPagination(t *testing.T) {
	for _, c := range []struct {
		name          string
		persons, days int
		a3            bool
	}{{"woche-a4", 12, 7, false}, {"vier-wochen-a4", 90, 28, false}, {"monat-a3", 90, 31, true}, {"acht-wochen-a4", 40, 56, false}, {"zwei-wochen-a4", 30, 14, false}, {"acht-wochen-a3", 40, 56, true}} {
		t.Run(c.name, func(t *testing.T) {
			data, err := renderShiftPDF(shiftPDFSample(c.persons, c.days, c.a3))
			if err != nil {
				t.Fatal(err)
			}
			if dir := os.Getenv("PDH_PDF_SAMPLE_DIR"); dir != "" {
				if err := os.WriteFile(filepath.Join(dir, "schichtplan-"+c.name+".pdf"), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			pages := shiftPDFPages(t, data)
			blocks := 1
			if !c.a3 && c.days > sfMaxDaysA4 {
				blocks = 2
			}
			seen := map[string]int{}
			for i, p := range pages {
				for _, want := range []string{"Schichtplan", "Muster Werke GmbH", "Stand: 21.12.2026", "F = Frühschicht", "Url = Urlaub", fmt.Sprintf("Seite %d von %d", i+1, len(pages))} {
					if !strings.Contains(p, want) {
						t.Errorf("Seite %d: %q fehlt", i+1, want)
					}
				}
				if strings.Contains(p, "P0") && !strings.Contains(p, "Mitarbeiter") {
					t.Errorf("Seite %d: Tabellenkopf fehlt", i+1)
				}
				for n := 0; n < c.persons; n++ {
					key := fmt.Sprintf("P%03d", n)
					if k := strings.Count(p, key); k > 1 {
						t.Errorf("Seite %d: %s %d-mal", i+1, key, k)
					} else if k == 1 {
						seen[key]++
					}
				}
			}
			for n := 0; n < c.persons; n++ {
				if key := fmt.Sprintf("P%03d", n); seen[key] != blocks {
					t.Errorf("%s auf %d Seiten, erwartet %d", key, seen[key], blocks)
				}
			}
			all := strings.Join(pages, "")
			for _, want := range []string{"Ștefan", "Şahin-Yıldız", "Ќосевски", "Weißmüller", "Lichtenberg", "Producție Üretim", "1. Weihnachtstag", "+49 170 1234567"} {
				if !strings.Contains(all, want) {
					t.Errorf("%q fehlt im Text", want)
				}
			}
			if c.persons > 60 && (len(pages) < 3 || !strings.Contains(all, "(Fortsetzung)")) {
				t.Errorf("Umbruch erwartet, %d Seiten", len(pages))
			}
		})
	}
}

func TestShiftPDFEmptyAndRange(t *testing.T) {
	d := shiftPDFSample(0, 7, false)
	d.Groups, d.Phones = nil, nil
	data, err := renderShiftPDF(d)
	if err != nil {
		t.Fatal(err)
	}
	if pages := shiftPDFPages(t, data); len(pages) != 1 || !strings.Contains(pages[0], "Keine Einteilungen in diesem Zeitraum.") {
		t.Fatalf("leerer Plan: %d Seiten", len(pages))
	}
	wed := time.Date(2026, 12, 16, 0, 0, 0, 0, time.Local)
	for span, want := range map[string]string{"": "2026-12-14 2026-12-20", "2": "2026-12-14 2026-12-27", "8": "2026-12-14 2027-02-07", "month": "2026-12-01 2026-12-31", "0": "", "9": "", "x": ""} {
		from, to, ok := shiftPDFRange(wed, span)
		got := ""
		if ok {
			got = from.Format(dayISO) + " " + to.Format(dayISO)
		}
		if got != want {
			t.Errorf("span %q: %q, erwartet %q", span, got, want)
		}
	}
}

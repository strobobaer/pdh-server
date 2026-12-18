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

// shiftPDFSample: Beispielwochen wie im Planer – 3 Schichten, 5 Dienste, Abwesende und externe
// Einträge; Namen auch rumänisch, türkisch und mazedonisch.
func shiftPDFSample(persons, weeks int, a3 bool) *shiftPDFDoc {
	// Montag, mit Weihnachten; feste Zone (MEZ), damit die Ausgabe nicht von der Zeitzone des Rechners abhängt.
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.FixedZone("MEZ", 3600))
	d := &shiftPDFDoc{Lang: "de", A3: a3, Title: []string{"Instandhaltung", "Producție Üretim"}, Stamp: start,
		Company: "Muster Werke GmbH", Address: "Industriestraße 5 · 86150 Augsburg", Legal: "Muster Werke GmbH · HRB 1", By: "Jürgen Öz",
		Responsible: []string{"Gül Şahin-Yıldız", "Elektro Huber GmbH"}, HasDraft: true, HasPending: true, HasExternal: true}
	first := []string{"Ștefan", "Gül", "Ѓорѓи", "Jürgen", "Maximiliane"}
	last := []string{"Țurcanu", "Şahin-Yıldız", "Ќосевски", "Weißmüller", "Lichtenberg"}
	name := func(i int) string { return fmt.Sprintf("%s P%03d %s", first[i%5], i, last[i%5]) }
	for w := 0; w < weeks; w++ {
		var week shiftPDFWeek
		for i := range week.Days {
			day := shiftPDFDay{Date: start.AddDate(0, 0, 7*w+i)}
			if day.Date.Month() == 12 && day.Date.Day() == 25 {
				day.Holiday = "1. Weihnachtstag"
			}
			week.Days[i] = day
		}
		shifts := []shiftPDFRow{
			{Title: "Frühschicht", Sub: "F · 06:00–14:00 · min. 3", Color: "#3B82F6", MinStaff: 3},
			{Title: "Spätschicht", Sub: "S · 14:00–22:00 · min. 3", Color: "#F59E0B", MinStaff: 3},
			{Title: "Nachtschicht", Sub: "N · 22:00–06:00 · min. 1", Color: "#8B5CF6", MinStaff: 1},
		}
		for p := 0; p < persons; p++ {
			for i := 0; i < 5; i++ {
				c := &shifts[(p+w)%3].Cells[i]
				c.People = append(c.People, shiftPDFChip{Name: name(p), Draft: w > 0 && p%11 == 0})
			}
		}
		for i := 0; i < 5; i++ {
			shifts[0].Cells[i].People = append(shifts[0].Cells[i].People, shiftPDFChip{Name: "Montage Kovač", Mobile: "0171 55510", Landline: "0821 55510", External: true})
		}
		shifts[2].Cells[6].Under = true
		week.Shifts = shifts
		for n, t := range []string{"Rufbereitschaft", "Winterdienst", "Brandschutz", "Ersthelfer", "Rundgang"} {
			row := shiftPDFRow{Title: t, Sub: []string{"Bereitschaft", "Besondere Tätigkeit", "Zusatzaufgabe"}[n%3], Color: "#EF4444", Standby: n == 0}
			for i := range row.Cells {
				if n == 0 || i < 5 && (i+n)%3 == 0 {
					row.Cells[i].People = []shiftPDFChip{{Name: name((n + i) % persons)}}
					if n == 0 {
						row.Cells[i].People[0] = shiftPDFChip{Name: name((n + i) % persons), Mobile: "0170 1234567", Landline: "+49 821 90 55 123-45", Wrap: true}
					}
				}
			}
			week.Duties = append(week.Duties, row)
		}
		away := &shiftPDFRow{Title: "Abwesend", Sub: "auch ohne Einteilung", Color: shiftPDFAbsenceColor["other"]}
		away.Cells[0].People = []shiftPDFChip{{Name: name(persons), Note: "Urlaub", Color: shiftPDFAbsenceColor["vacation"], Hatch: true}}
		away.Cells[1].People = []shiftPDFChip{{Name: name(persons + 1), Note: "abwesend", Color: shiftPDFAbsenceColor["other"], Pending: true}}
		week.Away = away
		d.Weeks = append(d.Weeks, week)
	}
	return d
}

func shiftPDFRender(t *testing.T, name string, d *shiftPDFDoc) (data []byte, pages int) {
	t.Helper()
	data, err := renderShiftPDF(d)
	if err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("PDH_PDF_SAMPLE_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "schichtplan-"+name+".pdf"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pages, err = api.PageCount(context.Background(), bytes.NewReader(data), model.NewDefaultConfiguration())
	if err != nil {
		t.Fatal(err)
	}
	return data, pages
}

// Eine Woche ist eine Seite; nur wenn sie auch verkleinert nicht passt, gibt es Folgeseiten.
func TestShiftPDFPagination(t *testing.T) {
	for _, c := range []struct {
		name           string
		persons, weeks int
		a3             bool
		pages          int // 0 = Folgeseiten erwartet
	}{{"woche", 9, 1, false, 1}, {"woche-40-personen", 40, 1, false, 1}, {"vier-wochen", 9, 4, false, 4}, {"acht-wochen-a3", 40, 8, true, 8}, {"sehr-viele", 150, 1, false, 0}} {
		t.Run(c.name, func(t *testing.T) {
			data, pages := shiftPDFRender(t, c.name, shiftPDFSample(c.persons, c.weeks, c.a3))
			if c.pages > 0 && pages != c.pages || c.pages == 0 && pages < 2 {
				t.Fatalf("%d Seiten, erwartet %d", pages, c.pages)
			}
			text := strings.Join(shiftPDFPages(t, data), "")
			for _, want := range []string{"Schichtplan – Instandhaltung", "Muster Werke GmbH", "Verantwortlich: Gül", "Elektro Huber GmbH", "Frühschicht",
				"Rufbereitschaft", "Abwesend", "extern = ohne Benutzerkonto", "Mobil 0170 1234567", "Festnetz +49 821 90 55 123-45", "Stand: 21.12.2026"} {
				if !strings.Contains(text, want) {
					t.Errorf("%q fehlt im Text", want)
				}
			}
			for n := 0; n < c.persons; n++ {
				if !strings.Contains(text, fmt.Sprintf("P%03d", n)) {
					t.Fatalf("P%03d fehlt", n)
				}
			}
		})
	}
}

func TestShiftPDFEmptyAndRange(t *testing.T) {
	d := shiftPDFSample(1, 1, false)
	d.Weeks[0].Shifts, d.Weeks[0].Duties, d.Weeks[0].Away = nil, nil, nil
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

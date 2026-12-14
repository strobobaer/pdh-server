package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stSample: Beispieldaten mit Deutsch, Rumänisch, Türkisch und Mazedonisch.
func stSample(status string) *stDocument {
	at := time.Date(2026, 12, 10, 7, 30, 0, 0, time.UTC)
	closed := at.Add(26 * time.Hour)
	q := func(v float64) *float64 { return &v }
	entry := func(v float64, by string, h int) stDocEntry {
		return stDocEntry{Qty: v, By: by, At: at.Add(time.Duration(h) * time.Hour)}
	}
	d := &stDocument{
		Number: "INV-2026-0007", FiscalYear: "2026", Place: "Zentrallager › Halle 2", Status: status,
		CreatedBy: "Jürgen Müßig", CreatedAt: at, ConfirmVersion: "1",
		Counters: []stDocCounter{{Name: "Ștefan Țurcanu", Confirmed: true, ConfirmedAt: &closed}, {Name: "Gülşah Yıldırım"}},
		Unnamed:  true,
		Company:  companyPrint{Name: "Muster Maschinenbau GmbH", Address: "Werkstraße 1 · 86150 Augsburg"},
		Legal:    "Muster Maschinenbau GmbH · Registergericht: Augsburg HRB 1 · USt-IdNr.: DE000000000",
	}
	names := []struct{ number, name, unit string }{
		{"LAG-6204", "Rillenkugellager 6204-2RS, Ø 20 ✓ ⌀ 47", "Stk"},
		{"ȘUR-010", "Șurub cu cap înecat – țeavă încălzită, îndoită", "buc"},
		{"TR-77", "Iğne yataklı şanzıman dişlisi, soğutma ızgarası İĞÜŞÖÇ", "Adet"},
		{"МК-12", "Лежиште за вратило со заптивка ѓ ќ ѕ џ љ њ", "парчиња"},
	}
	for i := 0; i < 34; i++ {
		n := names[i%len(names)]
		path := "Zentrallager › Halle 2 › Regal A"
		if i >= 17 {
			path = "Zentrallager › Halle 2 › Regal B › Fach 3 mit einem sehr langen Namen, der in der Gruppenzeile umbricht und noch weitergeht"
		}
		r := stDocRow{Path: path, Number: n.number, Name: n.name, Unit: n.unit, HasPart: true, Expected: float64(10 + i)}
		if status != "open" || i < 5 {
			r.Counted = q(float64(10 + i))
			r.Entries = []stDocEntry{entry(float64(10+i), "Ștefan Țurcanu", 1)}
		}
		switch i {
		case 1:
			r.Counted, r.Entries = q(9), []stDocEntry{entry(12, "Gülşah Yıldırım", 1), entry(9, "Ștefan Țurcanu", 25)}
		case 2:
			r.Counted = q(15.5)
		case 3:
			r.Reserved = 2
		}
		if i != 6 && status == "booked" {
			r.Price, r.PriceKnown = q(12.3456), true
		}
		if i == 6 {
			r.PriceKnown = true
		}
		d.Rows = append(d.Rows, r)
	}
	d.Rows = append(d.Rows, stDocRow{Path: "Zentrallager › Halle 2 › Regal C"})
	switch status {
	case "booked":
		d.ClosedAt, d.ClosedBy = &closed, "Jürgen Müßig"
		d.ExceptionBy, d.ExceptionMissing = "Jürgen Müßig", []string{"Gülşah Yıldırım"}
		d.ExceptionReason = "Frau Yıldırım ist bis Jahresende krank, Zählung wurde geprüft."
	case "cancelled":
		d.ClosedAt, d.ClosedBy, d.CancelReason = &closed, "Jürgen Müßig", "Falscher Lagerort gewählt, wird neu angelegt."
	}
	return d
}

func stSampleReversal() *stDocument {
	d := stSample("booked")
	at := d.ClosedAt.Add(48 * time.Hour)
	price, value := 12.3456, 24.69
	d.ReversedAt, d.ReversedBy, d.ReversedReason = &at, "Jürgen Müßig", "Regal A wurde doppelt gezählt – Inventur wird wiederholt."
	d.Original = "Inventurprotokoll INV-2026-0007.pdf, SHA-256 " + strings.Repeat("ab", 32)
	d.Storno = []stDocStorno{
		{Path: "Zentrallager › Halle 2 › Regal A", Number: "ȘUR-010", Name: "Șurub cu cap înecat", Unit: "buc", Qty: 2, Price: &price, Value: &value},
		{Path: "Zentrallager › Halle 2 › Regal A", Number: "МК-12", Name: "Лежиште за вратило", Unit: "парчиња", Qty: -3.5},
	}
	return d
}

func TestStocktakePDFSamples(t *testing.T) {
	logo := ""
	samples := map[string]func() ([]byte, error){
		"zaehlliste":           func() ([]byte, error) { d := stSample("open"); d.Logo = logo; return renderStocktakeCountList(d, true) },
		"zaehlliste-ohne-soll": func() ([]byte, error) { return renderStocktakeCountList(stSample("open"), false) },
		"protokoll-entwurf":    func() ([]byte, error) { return renderStocktakeProtocol(stSample("open")) },
		"protokoll":            func() ([]byte, error) { return renderStocktakeProtocol(stSample("booked")) },
		"protokoll-abbruch":    func() ([]byte, error) { return renderStocktakeProtocol(stSample("cancelled")) },
		"storno-nachtrag":      func() ([]byte, error) { return renderStocktakeReversal(stSampleReversal()) },
	}
	dir := os.Getenv("PDH_PDF_SAMPLE_DIR")
	for name, render := range samples {
		data, err := render()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !bytes.HasPrefix(data, []byte("%PDF-")) || len(data) < 5000 {
			t.Errorf("%s: kein PDF (%d Byte)", name, len(data))
		}
		// reproduzierbar: dieselben Daten ergeben dieselbe Datei
		if again, err := render(); err != nil || !bytes.Equal(data, again) {
			t.Errorf("%s: nicht reproduzierbar (%v)", name, err)
		}
		if dir != "" {
			if err := os.WriteFile(filepath.Join(dir, name+".pdf"), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestStocktakePDFText(t *testing.T) {
	for in, want := range map[string]string{
		"Șurub țeavă İĞşı":  "Șurub țeavă İĞşı",
		"Лежиште ѓќѕџљњ":    "Лежиште ѓќѕџљњ",
		"⌀ 20 ✓\tok\nneu":   "Ø 20 x ok neu",
		"Lager 😀 中":         "Lager ? ?",
		"„Zitat“ – 12 € ›…": "„Zitat“ – 12 € ›…",
	} {
		if got := stPDFText(in); got != want {
			t.Errorf("%q: %q, erwartet %q", in, got, want)
		}
	}
}

func TestStocktakeDocumentHash(t *testing.T) {
	a, b := stSample("booked"), stSample("booked")
	b.Company.Name, b.Logo = "Neuer Name", "x.png" // Firmenkopf gehört nicht zu den Daten
	if a.hash() != b.hash() || len(a.hash()) != 64 {
		t.Errorf("Prüfsumme hängt am Firmenkopf oder fehlt: %s / %s", a.hash(), b.hash())
	}
	b.Rows[0].Expected++
	if a.hash() == b.hash() {
		t.Error("Prüfsumme ändert sich nicht mit den Daten")
	}
}

func TestStocktakeTotals(t *testing.T) {
	q := func(v float64) *float64 { return &v }
	var sum stTotals
	sum.add(stDocRow{HasPart: true, Expected: 10, Counted: q(8), Price: q(2.5)})
	sum.add(stDocRow{HasPart: true, Expected: 1, Counted: q(1)}) // ohne Preis
	sum.add(stDocRow{HasPart: false, Expected: 0, Counted: q(0)})
	want := "Summe: 2 Position(en), 1 mit Differenz · Wert Ist 20,00 € · Wert der Differenzen −5,00 € · 1 ohne Preis (nicht in den Werten)"
	got := sum.text("Summe")
	if got != want {
		t.Errorf("%q\nerwartet %q", got, want)
	}
}

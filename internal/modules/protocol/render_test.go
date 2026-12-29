package protocol

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func sampleData(kind Kind, rows int) Data {
	d := Data{Fields: map[string]string{"title": "Presse 1", "date": "01.02.2027", "infra": "Halle › Presse", "executor": "Tim Technik"},
		Tables: map[string]Table{}}
	src := "checklist"
	if kind == KindTime {
		src = "times"
	}
	t := Table{Empty: "Nichts erfasst."}
	for i := 0; i < rows; i++ {
		t.Rows = append(t.Rows, Row{Cells: map[string]string{"nr": "1", "label": "Ölstand prüfen", "result": "erledigt", "rating": "i. O.", "date": "01.02.", "ref": "Wartung"}, Tone: "ok"})
	}
	d.Tables[src] = t
	return d
}

func pages(pdf []byte) int {
	return bytes.Count(pdf, []byte("/Type /Page\n"))
}

func TestBuiltinTemplatesValid(t *testing.T) {
	for _, k := range []Kind{KindMaintenance, KindTime} {
		tpl := Builtin(k)
		if tpl.Kind != k || len(tpl.Body) == 0 || len(tpl.Header) == 0 {
			t.Fatalf("%s: unvollständige Vorlage", k)
		}
		raw, err := json.Marshal(tpl)
		if err != nil {
			t.Fatal(err)
		}
		var back Template
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(tpl, back) {
			t.Fatalf("%s: JSON-Rundlauf ändert die Vorlage", k)
		}
		width := 210 - 2*tpl.Margin
		for _, list := range [][]Element{tpl.Header, tpl.Body, tpl.Footer} {
			for _, e := range list {
				if e.X < 0 || e.X+e.W > width+0.01 {
					t.Errorf("%s: Element %q/%q ragt aus dem Blatt", k, e.Type, e.Text)
				}
				sum := 0.0
				for _, c := range e.Columns {
					sum += c.W
				}
				if sum > e.W+0.01 {
					t.Errorf("%s: Spalten von %q breiter als die Tabelle", k, e.Source)
				}
			}
		}
	}
}

func TestRenderDraftAndRelease(t *testing.T) {
	for _, k := range []Kind{KindMaintenance, KindTime} {
		d := sampleData(k, 3)
		for _, s := range []Stamp{
			{Draft: true, Number: "WP-2027-0001", Version: 1},
			{Number: "WP-2027-0001", Version: 2, ReleasedBy: "Vera", ReleasedAt: time.Now(), SelfReleased: true, Partial: true},
		} {
			out, err := Render(Builtin(k), d, s)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(out, []byte("%PDF")) || len(out) < 1000 {
				t.Fatalf("%s: kein PDF", k)
			}
		}
		if d.Fields["number_line"] != "" {
			t.Fatal("Render darf die übergebenen Daten nicht ändern")
		}
	}
}

func TestStampLines(t *testing.T) {
	n, r := stampLines(Stamp{Number: "ZP-2027-0003", Version: 2, Draft: true})
	if n != "ZP-2027-0003 · Fassung 2" || r != "Entwurf – noch nicht freigegeben" {
		t.Fatalf("%q / %q", n, r)
	}
	at := time.Date(2027, 2, 1, 14, 5, 0, 0, time.Local)
	n, r = stampLines(Stamp{Number: "ZP-2027-0003", Version: 1, ReleasedBy: "Vera V", ReleasedAt: at, SelfReleased: true, Partial: true})
	if n != "ZP-2027-0003 · Auszug" || r != "Freigegeben von Vera V am 01.02.2027, 14:05 Uhr · selbst freigegeben" {
		t.Fatalf("%q / %q", n, r)
	}
	// mitgelieferte Vorlage: keine Person, also keine Zeile
	for _, by := range []string{"", "System"} {
		if _, r = stampLines(Stamp{ReleasedBy: by, ReleasedAt: at}); r != "" {
			t.Errorf("Freigeber %q: %q", by, r)
		}
	}
}

func TestRenderPaginatesLongTable(t *testing.T) {
	out, err := Render(Builtin(KindTime), sampleData(KindTime, 200), Stamp{Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := pages(out); n < 4 {
		t.Fatalf("200 Zeilen auf %d Seiten", n)
	}
}

// Eine Zelle, die höher als eine Seite ist, läuft auf den nächsten weiter – nichts fehlt.
func TestRenderSplitsTallRow(t *testing.T) {
	d := sampleData(KindMaintenance, 1)
	row := d.Tables["checklist"].Rows[0]
	row.Cells["label"] = strings.Repeat("Zeile\n", 600)
	d.Tables["checklist"] = Table{Rows: []Row{row}}
	out, err := Render(Builtin(KindMaintenance), d, Stamp{Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := pages(out); n < 8 || n > 20 {
		t.Fatalf("600 Zeilen in einer Zelle auf %d Seiten", n)
	}
	// ein Untertext, der höher als eine Seite ist, läuft ebenfalls weiter
	// (wie bei den Maßnahmen: eine Spalte über die ganze Breite)
	d.Tables["checklist"] = Table{}
	d.Tables["actions"] = Table{Rows: []Row{{Cells: map[string]string{"text": "• kurz"}, Sub: strings.Repeat("Unterzeile\n", 600)}}}
	if out, err = Render(Builtin(KindMaintenance), d, Stamp{Draft: true}); err != nil {
		t.Fatal(err)
	}
	if n := pages(out); n < 8 || n > 20 {
		t.Fatalf("600 Zeilen Untertext auf %d Seiten", n)
	}
}

func TestRenderHostileInput(t *testing.T) {
	d := sampleData(KindMaintenance, 1)
	d.Fields["title"] = "😀 Prüfung ✓ ⌀ 中文 " + strings.Repeat("W", 10000)
	d.Fields["notes"] = strings.Repeat("Zeile\n", 400)
	row := d.Tables["checklist"].Rows[0]
	row.Photos = []string{"gibt/es/nicht.jpg", ""}
	row.Cells["label"] = strings.Repeat("x", 3000)
	d.Tables["checklist"] = Table{Rows: []Row{row}}
	d.Tables["actions"] = Table{}
	d.Images = map[string]string{"logo": "fehlt.png"}
	out, err := Render(Builtin(KindMaintenance), d, Stamp{Draft: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := pages(out); n < 2 || n > 30 {
		t.Fatalf("Seiten: %d", n)
	}
	if _, err := Render(Builtin(KindTime), Data{}, Stamp{Draft: true}); err != nil {
		t.Fatal(err)
	}
}

package docdelivery

import (
	"strings"
	"testing"
	"time"
)

func TestValidatePattern(t *testing.T) {
	good := []string{"{Art}/{Jahr}/{Anlage}/{Nummer}.pdf", "Berichte/{Nummer}.PDF", `{Art}\{Nummer}.pdf`}
	bad := []string{"", "/etc/{Nummer}.pdf", `\\srv\x\{Nummer}.pdf`, "C:/x/{Nummer}.pdf", "../{Nummer}.pdf", "a/../b/{Nummer}.pdf",
		"{Pfad}/{Nummer}.pdf", "{Art/{Nummer}.pdf", "{Art}/{Nummer}", "{Art}/.pdf", "a/{Nummer}.pdf\x00", "~/x/{Nummer}.pdf", "a|b/{Nummer}.pdf",
		"{Art}/..{Nummer}.pdf"}
	for _, p := range good {
		if err := ValidatePattern(p); err != nil {
			t.Errorf("%q abgelehnt: %v", p, err)
		}
	}
	for _, p := range bad {
		if ValidatePattern(p) == nil {
			t.Errorf("%q angenommen", p)
		}
	}
}

func TestExpandKeepsInside(t *testing.T) {
	safe := func(s string) string {
		return strings.NewReplacer("/", "_", `\`, "_", "..", "_").Replace(strings.TrimSpace(s))
	}
	dir, name, err := Expand("{Art}/{Jahr}/{Anlage}/{Nummer}.pdf", map[string]string{
		"Art": "Wartung", "Jahr": "2026", "Anlage": "../../etc/Presse 1", "Nummer": "WP-2026-0001"}, safe)
	if err != nil || dir != "Wartung/2026/____etc_Presse 1" || name != "WP-2026-0001.pdf" {
		t.Fatalf("dir=%q name=%q err=%v", dir, name, err)
	}
	// leerer Wert
	dir, _, err = Expand("{Anlage}/{Nummer}.pdf", map[string]string{"Nummer": "1"}, safe)
	if err != nil || dir != "_" {
		t.Fatalf("dir=%q err=%v", dir, err)
	}
	if _, _, err := Expand("../x.pdf", nil, safe); err == nil {
		t.Fatal("Ausbruch angenommen")
	}
}

func TestPrintCap(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	id2 := "22222222-2222-2222-2222-222222222222"
	if ValidateAll([]Target{{Kind: KindPrint, Printer: id, Copies: 200}}) != nil {
		t.Fatal("200 abgelehnt")
	}
	if ValidateAll([]Target{{Kind: KindPrint, Printer: id, Copies: 201}}) == nil {
		t.Fatal("201 angenommen")
	}
	if ValidateAll([]Target{{Kind: KindPrint, Printer: id, Copies: 150}, {Kind: KindPrint, Printer: id2, Copies: 100}}) == nil {
		t.Fatal("Summe 250 angenommen")
	}
	if ValidateAll([]Target{{Kind: KindPrint, Copies: 1}}) == nil {
		t.Fatal("Druck ohne Drucker angenommen")
	}
	if ValidateAll([]Target{{Kind: KindAttachment}, {Kind: KindAttachment}}) == nil {
		t.Fatal("doppeltes Ziel angenommen")
	}
}

func TestWindow(t *testing.T) {
	from := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	w := Window{From: &from, To: &to, Weekdays: []int{1, 7}}
	mon := time.Date(2026, 12, 21, 23, 59, 0, 0, time.Local)
	if !w.Allows(mon) {
		t.Fatal("Montag im Fenster")
	}
	if w.Allows(time.Date(2026, 12, 22, 8, 0, 0, 0, time.Local)) {
		t.Fatal("Dienstag nicht erlaubt")
	}
	if w.Allows(time.Date(2026, 12, 14, 8, 0, 0, 0, time.Local)) {
		t.Fatal("vor dem Fenster")
	}
	if !(Window{}).Allows(time.Now()) {
		t.Fatal("leeres Fenster gilt immer")
	}
}

func TestBackoff(t *testing.T) {
	now := time.Now()
	want := []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour}
	for i, d := range want {
		at, ok := NextTry(i+1, now)
		if !ok || at.Sub(now) != d {
			t.Fatalf("Versuch %d: %v %v", i+1, at.Sub(now), ok)
		}
	}
	if _, ok := NextTry(5, now); ok {
		t.Fatal("nach dem fünften Versuch ist Schluss")
	}
}

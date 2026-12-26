package web

import (
	"os"
	"regexp"
	"testing"
)

// Serverauslastung: Zahlen mit Komma („98,8 %“, „42,7 MB“).
func TestLoadNumbersGerman(t *testing.T) {
	if got := loadSize(44774195); got != "42,7 MB" {
		t.Errorf("loadSize: %q", got)
	}
	if got := loadDec("%.1f %%", 98.76); got != "98,8 %" {
		t.Errorf("loadDec: %q", got)
	}
	bad := regexp.MustCompile(`humanSize\(|fmt\.Sprintf\("%\.1f (%%|ms)"`)
	for _, f := range []string{"serverload_page.go", "serverload_db.go", "serverload_alerts.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range bad.FindAllString(string(src), -1) {
			if f == "serverload_page.go" && m == "humanSize(" {
				n := len(regexp.MustCompile(`humanSize\(`).FindAllString(string(src), -1))
				if n == 1 { // nur in loadSize
					continue
				}
			}
			t.Errorf("%s: %s – bitte loadSize/loadDec (Komma)", f, m)
		}
	}
}

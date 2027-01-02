package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Die Fußleiste am Handy drückt vorhandene Knöpfe: Jede Taste, die sie im Menüband sucht, muss es dort geben, und jeder Text
// muss übersetzt auf der Seite stehen.
func TestPhoneBarKeysAndTexts(t *testing.T) {
	js, err := os.ReadFile("../../web/static/ui/pdh-phonebar.js")
	if err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if n := f.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			b, err := os.ReadFile(n)
			if err != nil {
				t.Fatal(err)
			}
			src.Write(b)
		}
	}
	for _, m := range regexp.MustCompile(`\[data-rk(\^?)="([^"]+)"\]`).FindAllStringSubmatch(string(js), -1) {
		want := `"` + m[2] + `"`
		if m[1] != "" {
			want = `"` + m[2]
		}
		if !strings.Contains(src.String(), want) {
			t.Errorf("Taste %q gibt es in keinem Menüband", m[2])
		}
	}
	shared, err := os.ReadFile("../../web/templates/widgets/frame_shared.gohtml")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`\{t: '([a-z]+)'`).FindAllStringSubmatch(string(js), -1) {
		if !strings.Contains(string(shared), `data-t-`+m[1]+`="`) {
			t.Errorf("Text %q fehlt an der Fußleiste", m[1])
		}
	}
}

// Im klassischen Rahmen gibt es „Neues Werkzeug“ und „Neues Gerät“ nur über die Fußleiste, und nur mit Recht.
func TestPhoneLinksRights(t *testing.T) {
	yes, no := func(string) bool { return true }, func(string) bool { return false }
	for _, c := range []struct {
		name string
		b    BaseData
		want string
	}{
		{"Werkzeuge mit Recht", BaseData{Page: "tooling", navCan: yes}, "/werkzeuge/neu"},
		{"Werkzeuge ohne Recht", BaseData{Page: "tooling", navCan: no}, ""},
		{"Betriebsmittel mit Recht", BaseData{Page: "equipment", navCan: no, CanEditInfra: true}, equipmentNewURL},
		{"Betriebsmittel ohne Recht", BaseData{Page: "equipment", navCan: yes}, ""},
		{"neuer Rahmen", BaseData{Page: "tooling", navCan: yes, NewFrame: true}, ""},
	} {
		got := ""
		if l := c.b.PhoneLinks(); len(l) > 0 {
			got = l[0].Href
		}
		if got != c.want {
			t.Errorf("%s: %q statt %q", c.name, got, c.want)
		}
	}
}

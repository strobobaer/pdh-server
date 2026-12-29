package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/modules/protocol"
)

// „Löschen“ im Menüband: Aufgabe und Projekt haben die Taste, nur der Bereichsadministrator darf sie nutzen.
func TestDeleteButtonsTaskAndProject(t *testing.T) {
	for _, admin := range []bool{true, false} {
		act := workAct{OK: admin}
		b := &BaseData{Lang: "de", PrjFrame: &projectFrame{Page: "detail", ID: wrTestID, Acts: projectActs{Open: workAct{OK: true}, Delete: act}}}
		var del *ribbonItem
		for _, g := range projectRecordGroups(b) {
			for i := range g.Items {
				if g.Items[i].Key == "prj-delete" {
					del = &g.Items[i]
				}
			}
		}
		if del == nil {
			t.Fatal("Projekt ohne Taste „Löschen“")
		}
		if (del.Why == "") != admin {
			t.Errorf("Recht %v: Grund %q", admin, del.Why)
		}
		if admin && (del.Action != "rec-post" || del.Arg != "/projects/"+wrTestID+"/delete-web") {
			t.Errorf("Ziel: %+v", *del)
		}
		for _, w := range []string{"Meilensteine", "Budget", "Anhänge", "Aufgaben bleiben"} {
			if !strings.Contains(del.Confirm, w) {
				t.Errorf("Rückfrage nennt %q nicht: %s", w, del.Confirm)
			}
		}
	}
	if !strings.Contains(uiFile(t, "pdh-frame.js"), "u.searchParams.get('msg')) || T('Gelöscht.')") {
		t.Error("archiviert statt gelöscht: die Meldung des Servers muss „Gelöscht.“ ersetzen")
	}
}

// Das Formular bietet je Protokollart genau die Zeiträume an, die der Server annimmt.
func TestScheduleFormMatchesServer(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "protocol_rules.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	periods := []string{protocol.PeriodDay, protocol.PeriodWeek, protocol.PeriodMonth, protocol.PeriodNextWeek, protocol.PeriodNext2Weeks, protocol.PeriodNextMonth}
	for _, k := range []protocol.Kind{protocol.KindTime, protocol.KindWeek, protocol.KindPlanning, protocol.KindProject} {
		m := regexp.MustCompile(string(k) + `: \['[^']*', '([^']*)'\]`).FindSubmatch(raw)
		if m == nil {
			t.Fatalf("%s fehlt im Formular", k)
		}
		var want []string
		for _, p := range periods {
			if schedulePeriodOK(k, p) {
				want = append(want, p)
			}
		}
		if got := string(m[1]); got != strings.Join(want, " ") {
			t.Errorf("%s: Formular %q, Server %q", k, got, strings.Join(want, " "))
		}
	}
}

// Chat in der Seitenleiste: **fett** erscheint fett, in Vorschauen ohne Sternchen; HTML bleibt maskiert.
func TestChatSidebarMarkup(t *testing.T) {
	js := uiFile(t, "pdh-chat-sidebar.js")
	cut := func(from, to string) string {
		i := strings.Index(js, from)
		if i < 0 {
			t.Fatalf("%q fehlt", from)
		}
		j := strings.Index(js[i:], to)
		return js[i : i+j]
	}
	runNode(t, `const assert=require('assert'); const location={origin:'http://pdh'}; const userName=()=>'';
`+cut("const esc = ", "\n")+"\n"+cut("function plain(", "async function api(")+`
assert.strictEqual(renderBody({body:'**Pumpe** läuft *wieder* <b>x</b>'}), '<b>Pumpe</b> läuft <i>wieder</i> &lt;b&gt;x&lt;/b&gt;');
assert.strictEqual(plain('**Pumpe** und `+"`P1`"+`'), 'Pumpe und P1');
assert.strictEqual(plain('3 * 4 * 5'), '3 * 4 * 5');`)
}

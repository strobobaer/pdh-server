package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"pdh/internal/modules/projects"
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
`+cut("const esc = ", "\n")+"\n"+cut("function format(", "async function api(")+`
assert.strictEqual(renderBody({body:'**Pumpe** läuft *wieder* <b>x</b>'}), '<b>Pumpe</b> läuft <i>wieder</i> &lt;b&gt;x&lt;/b&gt;');
assert.strictEqual(plain('**Pumpe** und `+"`P1`"+`'), 'Pumpe und P1');
assert.strictEqual(plain('3 * 4 * 5'), '3 * 4 * 5');`+chatLinkCases("renderBody", "plain"))
	raw, err := os.ReadFile(filepath.Join("..", "..", "web", "templates", "chat.gohtml"))
	if err != nil {
		t.Fatal(err)
	}
	js = strings.ReplaceAll(string(raw), "\r\n", "\n")
	runNode(t, `const assert=require('assert'); const location={origin:'http://pdh'}; const userName=()=>'Eva', ME='';
const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
`+cut("function format(", "// ── Laden")+chatLinkCases("renderBody", "plainBody"))
}

// chatLinkCases: Sternchen in Adressen bleiben, in beiden Chat-Ansichten gleich.
func chatLinkCases(body, plain string) string {
	return `
const a = u => '<a href="'+u+'" target="_blank" rel="noopener noreferrer">'+u+'</a>', T = String.fromCharCode(96);
assert.strictEqual(` + body + `({body:'https://x.de/a**b**c und **fett**'}), a('https://x.de/a**b**c')+' und <b>fett</b>');
assert.strictEqual(` + body + `({body:'**https://x.de/a**, dann'}), '<b>'+a('https://x.de/a')+'</b>, dann');
assert.strictEqual(` + body + `({body:'siehe https://x.de/?a=1&b=2.'}), 'siehe '+a('https://x.de/?a=1&amp;b=2')+'.');
assert.strictEqual(` + body + `({body:T+'a**b**c'+T}), '<code>a**b**c</code>');
assert.strictEqual(` + plain + `('https://x.de/a**b**c **fett**'), 'https://x.de/a**b**c fett');
`
}

// „Status“ im Menüband: alle vorhandenen Status, der jetzige markiert; ohne Recht grau mit Grund. Die Route prüft dasselbe Recht.
func TestProjectStatusRibbon(t *testing.T) {
	find := func(act workAct) ribbonItem {
		b := &BaseData{Lang: "de", PrjFrame: &projectFrame{Page: "detail", ID: wrTestID, Acts: projectActs{Open: workAct{OK: true}, Status: act, StatusNow: "active"}}}
		for _, g := range projectRecordGroups(b) {
			for _, it := range g.Items {
				if it.Key == "prj-status" {
					return it
				}
			}
		}
		t.Fatal("keine Taste „Status“")
		return ribbonItem{}
	}
	if it := find(workAct{Why: "kein Recht"}); it.Why == "" || len(it.Menu) > 0 {
		t.Errorf("ohne Recht: %+v", it)
	}
	it := find(workAct{OK: true})
	if len(it.Menu) != len(projects.Statuses) {
		t.Fatalf("%d Status im Menü", len(it.Menu))
	}
	for i, m := range it.Menu {
		s := string(projects.Statuses[i])
		if s == "active" {
			if !m.On || m.Action == "prj-status" {
				t.Errorf("der jetzige Status ist wählbar: %+v", m)
			}
		} else if m.Action != "prj-status" || m.Arg != wrTestID+":active:"+s {
			t.Errorf("%s: %+v", s, m)
		}
	}
	if _, perm, ref, id, ok := matchGate("POST", "/projects/"+wrTestID+"/status"); !ok || perm != "projects.edit" || ref != "project" || id != wrTestID {
		t.Errorf("Regel: %v %s %s %s", ok, perm, ref, id)
	}
}

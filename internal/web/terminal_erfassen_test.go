package web

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Terminal „Erfassen“: Anmelden, Abmelden und Kartenwechsel laden die Seite neu; Name und Geräte verschwinden sofort.
func TestTerminalErfassenCardChange(t *testing.T) {
	src, err := os.ReadFile("../../web/static/terminal.js")
	if err != nil {
		t.Fatal(err)
	}
	runNode(t, extractJSFuncs(t, src, "erfCardWatch")+`
const out = [];
const run = (card, steps, want, what) => {
  const log = [];
  const w = erfCardWatch(card, () => log.push('weg'), (login) => log.push('neu:' + login));
  steps.forEach((s) => w[s[0]](s[1], s[2]));
  if (log.join(',') !== want) out.push(what + ': ' + log.join(',') + ' statt ' + want);
};
run('', [['login', '', false]], '', 'ohne Karte, Nachfrage ohne Karte');
run('Anna A', [['login', 'Anna A', false]], '', 'gleiche Person');
run('', [['login', 'Anna A', false]], 'weg,neu:true', 'Anmelden');
run('Anna A', [['login', 'Bert B', false]], 'weg,neu:true', 'Kartenwechsel');
run('Anna A', [['login', '', false]], 'weg,neu:false', 'Sitzung abgelaufen');
run('Anna A', [['login', '', true]], 'weg', 'Abmelden wartet auf den Server');
run('Anna A', [['login', '', true], ['out']], 'weg,neu:false', 'Abmelden');
run('Anna A', [['login', '', true], ['login', 'Bert B', true], ['out']], 'weg,weg,neu:true', 'neue Karte beim Abmelden');
run('Anna A', [['login', '', true], ['login', 'Anna A', true], ['out']], 'weg,neu:true', 'dieselbe Karte beim Abmelden');
run(undefined, [['login', 'Anna A', false], ['out']], '', 'Anmeldung unbekannt: keine Schleife');
if (out.length) console.log(out.join('\n'));
`)
}

func TestTerminalErfassenPageMarks(t *testing.T) {
	h, _ := terminalTestHandler(t)
	page := func(e terminalErfPage) string {
		rec := httptest.NewRecorder()
		h.renderTerminal(rec, terminalPage{Mode: "erfassen", CardEvents: true, InfraID: "33333333-3333-3333-3333-333333333333", Name: "Halle", Erf: e})
		return rec.Body.String()
	}
	in := page(terminalErfPage{Person: "Anna A", PersonID: "44444444-4444-4444-4444-444444444444"})
	for _, want := range []string{`data-card-in="1"`} {
		if !strings.Contains(in, want) {
			t.Errorf("mit Karte: %s fehlt", want)
		}
	}
	if strings.Contains(page(terminalErfPage{}), `data-card-in`) {
		t.Error("ohne Karte als angemeldet gekennzeichnet")
	}
}

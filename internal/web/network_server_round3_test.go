package web

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/core/users"
)

// Dritte Runde „Adresse bearbeiten“: erwarteter Zustand und Marke beim Agenten, gleichzeitige Aufträge,
// unbekannte Suchdomänen, DNS-Prüfung des Servers, fehlende Sitzung.

func (f *netSrvFix) applyBodies() []string {
	var out []string
	for _, c := range f.ag.log() {
		if strings.HasPrefix(c, "POST /v1/net/apply ") {
			out = append(out, c)
		}
	}
	return out
}

func netRound3Fresh(f *netSrvFix) {
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
}

// Der Auftrag trägt den erwarteten Zustand und die Marke der Vorschau (der Agent vergleicht sie unter Sperre).
func TestNetEditApplyCarriesExpectAndToken(t *testing.T) {
	f := netSrvEnv(t)
	netRound3Fresh(f)
	form := netEditForm()
	tok := f.tok(t, form)
	form.Set("step", "apply")
	form.Set("preview", tok)
	f.edit(users.RoleAdmin, form)
	posted := f.applyBodies()
	if len(posted) != 1 {
		t.Fatalf("%d Aufträge: %v", len(posted), posted)
	}
	if !strings.Contains(posted[0], `"token":"`+tok+`"`) || !strings.Contains(posted[0], `"expect":"`) || strings.Contains(posted[0], `"expect":""`) {
		t.Errorf("Auftrag ohne Marke oder erwarteten Zustand: %s", posted[0])
	}
	// anderer Stand des Servers (andere Adresse) = anderer erwarteter Zustand
	f2 := netSrvEnv(t)
	netRound3Fresh(f2)
	f2.ag.set(strings.Replace(netSrvStatus("dhcp", "", false), "192.0.2.17/24", "192.0.2.18/24", 1))
	form2 := netEditForm()
	form2.Set("step", "apply")
	form2.Set("preview", f2.tok(t, form2))
	f2.edit(users.RoleAdmin, form2)
	p2 := f2.applyBodies()
	if len(p2) != 1 {
		t.Fatalf("zweiter Server: %d Aufträge", len(p2))
	}
	exp := func(s string) string {
		i := strings.Index(s, `"expect":"`)
		if i < 0 {
			return ""
		}
		s = s[i+len(`"expect":"`):]
		return s[:strings.Index(s, `"`)]
	}
	if exp(posted[0]) == "" || exp(posted[0]) == exp(p2[0]) {
		t.Errorf("erwarteter Zustand unterscheidet die Server nicht: %q %q", exp(posted[0]), exp(p2[0]))
	}
}

// Meldet der Agent „Zustand geändert“ (kind stale), steht der feste Text da, die Marke ist verbraucht und
// die Eingaben bleiben; erneutes Anwenden mit derselben Marke geht nicht.
func TestNetEditAgentStaleAnswer(t *testing.T) {
	f := netSrvEnv(t)
	netRound3Fresh(f)
	f.ag.with(func(a *netSrvAgent) {
		a.apply = `{"ok":false,"kind":"stale","error":"Der Zustand hat sich seit der Vorschau geändert – bitte erneut prüfen. Es wurde nichts geändert."}`
	})
	form := netEditForm()
	tok := f.tok(t, form)
	form.Set("step", "apply")
	form.Set("preview", tok)
	_, b := f.edit(users.RoleAdmin, form)
	if !strings.Contains(b, "Der Zustand hat sich seit der Vorschau geändert") || !strings.Contains(b, `value="192.0.2.50/24"`) {
		t.Errorf("Antwort bei abweichendem Stand:\n%s", b)
	}
	_, b = f.edit(users.RoleAdmin, form)
	if !strings.Contains(b, "Die Vorschau gilt nicht mehr") || len(f.applyBodies()) != 1 {
		t.Errorf("Marke nach Ablehnung noch gültig (%d Aufträge):\n%s", len(f.applyBodies()), b)
	}
}

// Zwei gleichzeitige Aufträge mit derselben Marke: nur einer erreicht den Agenten.
func TestNetEditConcurrentSameToken(t *testing.T) {
	f := netSrvEnv(t)
	netRound3Fresh(f)
	f.ag.with(func(a *netSrvAgent) { a.delay = map[string]time.Duration{"POST /v1/net/apply": 400 * time.Millisecond} })
	form := netEditForm()
	tok := f.tok(t, form)
	form.Set("step", "apply")
	form.Set("preview", tok)
	var wg sync.WaitGroup
	bodies := make([]string, 4)
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, bodies[i] = f.edit(users.RoleAdmin, form)
		}(i)
	}
	wg.Wait()
	if n := len(f.applyBodies()); n != 1 {
		t.Fatalf("%d Aufträge beim Agenten, erwartet 1", n)
	}
	dup := 0
	for _, b := range bodies {
		if strings.Contains(b, "schon gestartet") {
			dup++
		}
	}
	if dup != len(bodies)-1 {
		t.Errorf("%d von %d Antworten „schon gestartet“, erwartet %d", dup, len(bodies), len(bodies)-1)
	}
}

// Ließen sich die Suchdomänen nicht lesen, ist ein leeres Feld nicht „keine“.
func TestNetEditSearchUnknown(t *testing.T) {
	f := netSrvEnv(t)
	netRound3Fresh(f)
	f.ag.set(strings.Replace(netSrvStatus("static", "", false), `,"search_ok":true`, "", 1))
	b := f.get(t, "/admin/network/server?edit=1")
	if !strings.Contains(b, "Keine Suchdomäne") || !strings.Contains(b, "ließen sich nicht lesen") {
		t.Errorf("Formular ohne Hinweis auf unbekannte Suchdomänen:\n%s", b)
	}
	chk := netEditForm("step", "check", "ip", "192.0.2.17/24", "dns1", "192.0.2.1", "dns2", "1.1.1.1")
	if _, b = f.edit(users.RoleAdmin, chk); !strings.Contains(b, "ließen sich nicht lesen") || strings.Contains(b, "So sieht es danach aus") {
		t.Errorf("leeres Feld ohne Häkchen angenommen:\n%s", b)
	}
	chk.Set("search_clear", "1")
	if _, b = f.edit(users.RoleAdmin, chk); !strings.Contains(b, "So sieht es danach aus") || !strings.Contains(b, "unbekannt") {
		t.Errorf("mit Häkchen nicht angenommen oder alter Stand nicht „unbekannt“:\n%s", b)
	}
	chk.Del("search_clear")
	chk.Set("search", "firma.example")
	if _, b = f.edit(users.RoleAdmin, chk); !strings.Contains(b, "So sieht es danach aus") {
		t.Errorf("ausdrücklich eingetragene Suchdomäne abgelehnt:\n%s", b)
	}
}

// DNS-Prüfung des Servers: Bis das Ergebnis da ist, gibt es keinen Bestätigen-Knopf; bei Warnung nur
// „Trotzdem bestätigen“, und das Bestätigen trägt dns_override.
func TestNetServerDNSCheckCard(t *testing.T) {
	f := netSrvEnv(t)
	now := time.Now()
	dl := now.Add(2 * time.Minute)
	pend := func(check, extra string) string {
		e := `"action":"set","dns_check":"` + check + `"`
		if extra != "" {
			e += "," + extra
		}
		return netSrvStatus("static", netSrvPend("2612191200-8", "pending", true, now, dl, e), false)
	}
	f.ag.set(pend("pending", ""))
	b := f.card(t)
	if strings.Contains(b, "Seite erreichbar – Einstellung behalten") || strings.Contains(b, "Trotzdem bestätigen") || !strings.Contains(b, "werden mit der neuen Einstellung geprüft") {
		t.Errorf("DNS-Prüfung läuft, aber Knopf oder Hinweis falsch:\n%s", b)
	}
	f.ag.set(strings.Replace(pend("warn", ""), `{"ok":true,`, `{"ok":true,"dns_warn":"Der DNS-Server 198.51.100.1 antwortet nicht.",`, 1))
	b = f.card(t)
	if !strings.Contains(b, "Trotzdem bestätigen") || !strings.Contains(b, `name="dns_override"`) || !strings.Contains(b, "antwortet nicht") ||
		strings.Contains(b, "Seite erreichbar – Einstellung behalten") {
		t.Errorf("Warnung: Knopf oder Hinweis falsch:\n%s", b)
	}
	f.do(f.h.NetworkServerConfirmWeb, http.MethodPost, users.RoleAdmin, url.Values{"id": {"2612191200-8"}, "dns_override": {"1"}})
	if f.ag.count(`POST /v1/net/confirm {"id":"2612191200-8","by":"Ada Admin","dns_override":true}`) != 1 {
		t.Errorf("Bestätigen ohne dns_override: %v", f.ag.log())
	}
	f.ag.set(pend("ok", ""))
	if b = f.card(t); !strings.Contains(b, "Seite erreichbar – Einstellung behalten") || strings.Contains(b, "Trotzdem bestätigen") {
		t.Errorf("DNS-Prüfung ok, aber Knopf fehlt:\n%s", b)
	}
}

// Ohne eindeutige Sitzung (kein Cookie) gibt es weder Vorschau-Marke noch Anwenden.
func TestNetEditNoSessionNothing(t *testing.T) {
	f := netSrvEnv(t)
	netRound3Fresh(f)
	f.cookie = ""
	for _, step := range []string{"check", "apply"} {
		_, b := f.edit(users.RoleAdmin, netEditForm("step", step, "preview", "00112233445566778899aabbccddeeff"))
		if !strings.Contains(b, "Die Sitzung ist nicht eindeutig") || strings.Contains(b, `name="preview"`) {
			t.Errorf("%s ohne Sitzung:\n%s", step, b)
		}
	}
	if len(f.applyBodies()) != 0 {
		t.Error("ohne Sitzung angewendet")
	}
}

// Vorschau nennt im Verbund das Zeitfenster und die Wartung; die Zurück-auf-DHCP-Vorschau kennt kein cloud-init.
func TestNetEditPreviewTexts(t *testing.T) {
	f := netSrvEnv(t)
	f.setHA(netSrvCluster("passiv", "aktiv", "pdh"), nil)
	_, b := f.edit(users.RoleAdmin, netEditForm("step", "check"))
	if !strings.Contains(b, "Wartung des Ausfallschutzes") || !strings.Contains(b, "Minuten") {
		t.Errorf("Vorschau ohne Wartung und Zeitfenster:\n%s", b)
	}
	if !strings.Contains(b, "iputils-arping") {
		t.Errorf("Vorschau ohne ARP-Hinweis:\n%s", b)
	}
	f2 := netSrvEnv(t)
	f2.ag.set(netSrvStatus("static", "", false))
	_, b = f2.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}})
	if strings.Contains(strings.ToLower(b), "cloud-init") {
		t.Errorf("DHCP-Vorschau nennt cloud-init:\n%s", b)
	}
	// andere Netze: ehrlicher Text zum Gateway
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "check", "ip", "198.51.100.20/24", "gw", "198.51.100.1", "dns1", "198.51.100.1", "dns2", ""))
	if !strings.Contains(b, "lässt sich von hier aus nicht vorab prüfen") {
		t.Errorf("Gateway im anderen Netz nicht ehrlich beschrieben:\n%s", b)
	}
}

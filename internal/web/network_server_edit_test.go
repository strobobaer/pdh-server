package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/users"
	"pdh/internal/hostnet"
)

// „Adresse bearbeiten“ (network_server_edit.go): Formular, Prüfen, Anwenden mit Kennwort, Regeln des
// Verbunds. Update-Agent, Ausfallschutz, DNS-Probe und Kennwortprüfung sind Attrappen.

func netEditForm(extra ...string) url.Values {
	v := url.Values{"mode": {"static"}, "ip": {"192.0.2.50/24"}, "gw": {"192.0.2.1"}, "dns1": {"192.0.2.1"}, "dns2": {"9.9.9.9"}}
	for i := 0; i+1 < len(extra); i += 2 {
		v.Set(extra[i], extra[i+1])
	}
	return v
}

func (f *netSrvFix) edit(role users.Role, form url.Values) (int, string) {
	w := f.do(f.h.NetworkServerEditWeb, http.MethodPost, role, form)
	return w.Code, w.Body.String()
}

func TestNetEditFormPrefilled(t *testing.T) {
	f := netSrvEnv(t)
	// die Karte bietet „Adresse bearbeiten“ an, ohne das Formular zu öffnen
	if b := f.card(t); !strings.Contains(b, `hx-get="/admin/network/server?edit=1"`) || !strings.Contains(b, "Adresse bearbeiten") || strings.Contains(b, `name="ip"`) {
		t.Errorf("Karte ohne Knopf oder mit offenem Formular:\n%s", b)
	}
	b := f.get(t, "/admin/network/server?edit=1")
	for _, want := range []string{`hx-post="/admin/network/server/edit"`, `name="ip"`, `value="192.0.2.17/24"`, `name="gw"`, `value="192.0.2.1"`,
		`name="dns1"`, `value="1.1.1.1"`, `name="search"`, `name="mode"`, `value="dhcp"`, "Prüfen", "Abbrechen", "„Prüfen“ ändert nichts"} {
		if !strings.Contains(b, want) {
			t.Errorf("Formular ohne %q", want)
		}
	}
	// ohne Recht kein Formular
	f.perms["system.server_config"] = false
	if b := f.get(t, "/admin/network/server?edit=1"); strings.Contains(b, `name="ip"`) {
		t.Error("Formular ohne Recht")
	}
	f.perms["system.server_config"] = true
	// während einer laufenden Änderung ebenfalls nicht
	f.ag.set(netSrvStatus("dhcp", "", true))
	if b := f.get(t, "/admin/network/server?edit=1"); strings.Contains(b, `name="ip"`) {
		t.Error("Formular während einer Änderung")
	}
	// Docker: gar nichts
	old := esppdhDockerHook
	t.Cleanup(func() { esppdhDockerHook = old })
	esppdhDockerHook = func() bool { return true }
	if b := f.get(t, "/admin/network/server?edit=1"); strings.Contains(b, `name="ip"`) || strings.Contains(b, "Adresse bearbeiten") {
		t.Error("Formular im Docker-Testsystem")
	}
}

func TestNetEditCheckPreview(t *testing.T) {
	f := netSrvEnv(t)
	code, b := f.edit(users.RoleAdmin, netEditForm("step", "check", "search", "Firma.Example"))
	if code != http.StatusOK {
		t.Fatalf("Status %d", code)
	}
	for _, want := range []string{"So sieht es danach aus", "192.0.2.17/24", "192.0.2.50/24", "firma.example", "Bisher", "Danach",
		`hx-vals='{"step":"apply"}'`, `name="reauth_password"`, "Anwenden", "Zurück",
		"Danach 2 Minuten Zeit zum Bestätigen", "IPv6 und weitere Netzwerkkarten bleiben unverändert",
		"Vor dem Anwenden prüft der Server per ARP (arping aus iputils-arping), ob die neue Adresse im Netz schon belegt ist",
		"Das Gateway muss antworten (ARP oder Ping)", "Nach dem Anwenden prüft der Server, ob Adresse, Standardroute und DNS-Server wirklich wirken", `name="preview"`} {
		if !strings.Contains(b, want) {
			t.Errorf("Vorschau ohne %q", want)
		}
	}
	if strings.Contains(b, "ack_subnet") {
		t.Error("Bestätigung für anderes Netz im selben Netz")
	}
	if n := f.ag.count("POST"); n != 0 {
		t.Errorf("Prüfen hat %d Aufträge gestartet", n)
	}
	// die DNS-Server wurden angefragt
	f.mu.Lock()
	probes := strings.Join(f.probes, ",")
	f.mu.Unlock()
	if probes != "192.0.2.1,9.9.9.9" && probes != "9.9.9.9,192.0.2.1" {
		t.Errorf("DNS-Probe: %q", probes)
	}
	// frische Anmeldung: keine Kennwortabfrage
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	if _, b := f.edit(users.RoleAdmin, netEditForm("step", "check")); strings.Contains(b, `name="reauth_password"`) || !strings.Contains(b, "ein Kennwort ist nicht nötig") {
		t.Error("Kennwortfeld trotz frischer Anmeldung")
	}
	// anderes Netz: 5 Minuten und ausdrückliche Bestätigung; die DNS-Server werden vorab nur auf ihre
	// Schreibweise geprüft (von hier aus womöglich nicht erreichbar), der Agent prüft sie danach
	f.mu.Lock()
	f.probes = nil
	f.mu.Unlock()
	f.probeBad["198.51.100.1"] = true
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "check", "ip", "198.51.100.20/24", "gw", "198.51.100.1", "dns1", "198.51.100.1", "dns2", ""))
	for _, want := range []string{"anderen Netz", "nicht mehr erreichbar", `name="ack_subnet"`, "Danach 5 Minuten Zeit zum Bestätigen",
		"lassen sich von hier aus nicht sicher prüfen"} {
		if !strings.Contains(b, want) {
			t.Errorf("anderes Netz ohne %q", want)
		}
	}
	f.mu.Lock()
	n := len(f.probes)
	f.mu.Unlock()
	if n != 0 || strings.Contains(b, "antwortet nicht") {
		t.Errorf("anderes Netz: DNS vorab geprüft (%d Proben) oder abgelehnt:\n%s", n, b)
	}
	// ungültige Schreibweise bleibt auch im anderen Netz abgelehnt
	if _, b = f.edit(users.RoleAdmin, netEditForm("step", "check", "ip", "198.51.100.20/24", "gw", "198.51.100.1", "dns1", "kein-dns")); !strings.Contains(b, "Ungültiger DNS-Server") {
		t.Errorf("Schreibweise im anderen Netz nicht geprüft:\n%s", b)
	}
}

// netTok: Marke der Vorschau (step=check) für die Werte von form.
func (f *netSrvFix) tok(t *testing.T, form url.Values) string {
	t.Helper()
	c := url.Values{}
	for k, v := range form {
		c[k] = v
	}
	c.Set("step", "check")
	c.Del("preview")
	_, b := f.edit(users.RoleAdmin, c)
	m := regexp.MustCompile(`name="preview" value="([0-9a-f]+)"`).FindStringSubmatch(b)
	if m == nil {
		t.Fatalf("keine Marke in der Vorschau:\n%s", b)
	}
	return m[1]
}

// apply: erst Vorschau holen, dann mit deren Marke anwenden.
func (f *netSrvFix) apply(t *testing.T, form url.Values) (int, string) {
	t.Helper()
	form.Set("step", "apply")
	form.Set("preview", f.tok(t, form))
	return f.edit(users.RoleAdmin, form)
}

func TestNetEditCheckRejectsBadInput(t *testing.T) {
	f := netSrvEnv(t)
	f.setHA(netSrvCluster("passiv", "aktiv", "pdh"), nil)
	for name, c := range map[string]struct {
		form url.Values
		want string
	}{
		"ohne Präfix":         {netEditForm("step", "check", "ip", "192.0.2.50"), "Adresse bitte mit Präfix"},
		"Präfix 31":           {netEditForm("step", "check", "ip", "192.0.2.50/31"), "zwischen 8 und 30"},
		"Netzadresse":         {netEditForm("step", "check", "ip", "192.0.2.0/24"), "Netz- oder Broadcast"},
		"Gateway fremd":       {netEditForm("step", "check", "gw", "198.51.100.1"), "liegt nicht im Netz"},
		"DNS ungültig":        {netEditForm("step", "check", "dns1", "abc"), "Ungültiger DNS-Server"},
		"ohne DNS":            {netEditForm("step", "check", "dns1", "", "dns2", ""), "ein bis drei DNS-Server"},
		"Suchdomäne":          {netEditForm("step", "check", "search", "-x-"), "Ungültige Suchdomäne"},
		"gemeinsame":          {netEditForm("step", "check", "ip", "192.0.2.15/24"), "gehört schon zum Verbund"},
		"Partner":             {netEditForm("step", "check", "ip", "192.0.2.14/24"), "gehört schon zum Verbund"},
		"Zeuge":               {netEditForm("step", "check", "ip", "192.0.2.231/24"), "gehört schon zum Verbund"},
		"unbekannter Schritt": {netEditForm("step", "boese"), "Unbekannter Schritt"},
	} {
		code, b := f.edit(users.RoleAdmin, c.form)
		if code != http.StatusOK || !strings.Contains(b, c.want) || !strings.Contains(b, `name="ip"`) {
			t.Errorf("%s: Status %d, ohne %q oder ohne Formular", name, code, c.want)
		}
		if strings.Contains(b, "So sieht es danach aus") {
			t.Errorf("%s: Vorschau trotz Fehler", name)
		}
	}
	// ein DNS-Server antwortet nicht
	f.probeBad["9.9.9.9"] = true
	if _, b := f.edit(users.RoleAdmin, netEditForm("step", "check")); !strings.Contains(b, "Der DNS-Server 9.9.9.9 antwortet nicht") {
		t.Errorf("DNS-Server tot nicht gemeldet:\n%s", b)
	}
	if f.ag.count("POST") != 0 {
		t.Error("Auftrag trotz Fehler")
	}
	// nichts zu ändern (feste Adresse, gleiche Werte)
	f.probeBad = map[string]bool{}
	f.ag.set(netSrvStatus("static", "", false))
	if _, b := f.edit(users.RoleAdmin, netEditForm("step", "check", "ip", "192.0.2.17/24", "gw", "192.0.2.1", "dns1", "192.0.2.1", "dns2", "1.1.1.1")); !strings.Contains(b, "nichts zu ändern") {
		t.Errorf("unveränderte Eingabe nicht erkannt:\n%s", b)
	}
}

func TestNetEditApply(t *testing.T) {
	f := netSrvEnv(t)
	f.h.netReauthHook = func(r *http.Request, _ *users.User) bool { return r.FormValue("reauth_password") == "richtig" }
	// ohne Kennwort: nichts
	_, b := f.apply(t, netEditForm())
	if !strings.Contains(b, "Bitte gib zur Bestätigung dein Kennwort ein.") || f.ag.count("POST") != 0 {
		t.Errorf("ohne Kennwort:\n%s", b)
	}
	// falsches Kennwort: nichts
	_, b = f.apply(t, netEditForm("reauth_password", "falsch"))
	if !strings.Contains(b, "Das Kennwort stimmt nicht") || f.ag.count("POST") != 0 || !strings.Contains(b, "So sieht es danach aus") {
		t.Errorf("falsches Kennwort:\n%s", b)
	}
	// anderes Netz ohne Haken: nichts
	other := netEditForm("ip", "198.51.100.20/24", "gw", "198.51.100.1", "dns1", "198.51.100.1", "dns2", "", "reauth_password", "richtig")
	if _, b = f.apply(t, other); !strings.Contains(b, "unter der alten Adresse nicht mehr erreichbar ist.") || f.ag.count("POST") != 0 {
		t.Errorf("anderes Netz ohne Haken:\n%s", b)
	}
	// richtiges Kennwort: Auftrag an den Agenten mit geprüften Werten (danach ist der Stand nicht
	// lesbar, wie kurz nach netplan apply – die Karte wartet mit Kennung und Frist weiter)
	f.ag.with(func(a *netSrvAgent) { a.failAfterApply = true })
	_, b = f.apply(t, netEditForm("reauth_password", "richtig", "search", "firma.example"))
	calls := f.ag.log()
	var posted string
	for _, c := range calls {
		if strings.HasPrefix(c, "POST /v1/net/apply ") {
			posted = c
		}
	}
	for _, want := range []string{`"action":"set"`, `"ip":"192.0.2.50/24"`, `"gw":"192.0.2.1"`, `"dns":["192.0.2.1","9.9.9.9"]`, `"search":["firma.example"]`, `"by":"Ada Admin"`} {
		if !strings.Contains(posted, want) {
			t.Errorf("Auftrag ohne %q: %s", want, posted)
		}
	}
	if strings.Contains(posted, "reauth") || strings.Contains(posted, "richtig") {
		t.Errorf("Kennwort im Auftrag: %s", posted)
	}
	if !strings.Contains(b, "Die Änderung wird angewendet.") || !strings.Contains(b, "Die neue Adresse lautet 192.0.2.50.") {
		t.Errorf("Antwort ohne Hinweis oder neue Adresse:\n%s", b)
	}
	// Der Link auf die neue Adresse kommt nie aus der Adresszeile oder dem Auftrag der Seite, nur aus dem
	// Auftrag, den der Agent gespeichert hat (siehe TestNetEditNewLinkOnlyFromAgent).
	if strings.Contains(b, "to=") || strings.Contains(b, "Neue Adresse des Servers") {
		t.Errorf("Link oder to-Parameter ohne gespeicherten Auftrag:\n%s", b)
	}
	// anderes Netz mit Haken: wird gestartet
	f2 := netSrvEnv(t)
	f2.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f2.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	other.Set("ack_subnet", "1")
	other.Del("reauth_password")
	if _, b = f2.apply(t, other); f2.ag.count("POST /v1/net/apply") != 1 || !strings.Contains(b, "innerhalb von 5 Minuten") {
		t.Errorf("anderes Netz mit Haken:\n%s", b)
	}
	// der Agent lehnt ab: Fehler sichtbar, Eingaben bleiben (die Vorschau verfällt, neu prüfen)
	f3 := netSrvEnv(t)
	f3.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f3.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	f3.ag.set(netSrvStatus("dhcp", "", false))
	f3.ag.with(func(a *netSrvAgent) {
		a.apply = `{"ok":false,"error":"Die Adresse 192.0.2.50 ist im Netz schon belegt."}`
	})
	if _, b = f3.apply(t, netEditForm()); !strings.Contains(b, "schon belegt") || !strings.Contains(b, `value="192.0.2.50/24"`) {
		t.Errorf("Ablehnung des Agenten:\n%s", b)
	}
}

// Die Vorschau bindet den Auftrag: ohne gültige, unbenutzte Marke zu genau diesen Werten, dieser Sitzung und
// diesem Ausgangszustand wird nichts angewendet; derselbe Auftrag zweimal startet nichts zweimal.
func TestNetEditPreviewBinding(t *testing.T) {
	f := netSrvEnv(t)
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	stale := func(name, b string) {
		t.Helper()
		if !strings.Contains(b, "Die Vorschau gilt nicht mehr") || f.ag.count("POST /v1/net/apply") != 0 {
			t.Errorf("%s: angewendet oder ohne Hinweis (%d Aufträge):\n%s", name, f.ag.count("POST /v1/net/apply"), b)
		}
	}
	// ohne Marke
	_, b := f.edit(users.RoleAdmin, netEditForm("step", "apply"))
	stale("ohne Marke", b)
	// erfundene Marke
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", "00112233445566778899aabbccddeeff"))
	stale("erfundene Marke", b)
	// Marke zu anderen Werten (Adresse danach geändert)
	tok := f.tok(t, netEditForm())
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tok, "ip", "192.0.2.51/24"))
	stale("geänderte Werte", b)
	// ... und die Marke ist dadurch nicht verbraucht: mit den echten Werten geht sie noch
	// andere Sitzung
	f.cookie = "sitzung-a"
	tokA := f.tok(t, netEditForm())
	f.cookie = "sitzung-b"
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tokA))
	stale("fremde Sitzung", b)
	f.cookie = "sitzung-a"
	// abgelaufen
	f.h.netPrev.mu.Lock()
	f.h.netPrev.m[tokA].exp = time.Now().Add(-time.Second)
	f.h.netPrev.mu.Unlock()
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tokA))
	stale("abgelaufen", b)
	// Ausgangszustand geändert (jetzt feste Adresse statt DHCP)
	tokS := f.tok(t, netEditForm())
	f.ag.set(netSrvStatus("static", "", false))
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tokS))
	stale("anderer Ausgangszustand", b)
	f.ag.set(netSrvStatus("dhcp", "", false))

	// gültig: genau einmal
	tokOK := f.tok(t, netEditForm())
	if _, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tokOK)); f.ag.count("POST /v1/net/apply") != 1 {
		t.Fatalf("gültige Marke nicht angewendet:\n%s", b)
	}
	// Wiederholung (Doppelklick): kein zweiter Auftrag, die Karte zeigt den Stand
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tokOK))
	if f.ag.count("POST /v1/net/apply") != 1 || !strings.Contains(b, "schon gestartet") {
		t.Errorf("Wiederholung: %d Aufträge:\n%s", f.ag.count("POST /v1/net/apply"), b)
	}
	// dieselbe Wiederholung aus anderer Sitzung gilt nicht als „schon gestartet“, sondern als ungültig
	f.cookie = "sitzung-b"
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "preview", tokOK))
	if f.ag.count("POST /v1/net/apply") != 1 || strings.Contains(b, "schon gestartet") {
		t.Errorf("Wiederholung aus fremder Sitzung:\n%s", b)
	}
}

// Link auf die neue Adresse: nur aus dem wartenden Auftrag „Adresse bearbeiten“ des Agenten (Kennung stimmt);
// ein Parameter „to“ in der Adresse wirkt nicht.
func TestNetEditNewLinkOnlyFromAgent(t *testing.T) {
	f := netSrvEnv(t)
	now := time.Now()
	pend := func(action, newIP string) string {
		extra := ""
		if newIP != "" {
			extra = `"new_ip":"` + newIP + `"`
		}
		p := strings.Replace(netSrvPend("2612191200-7", "pending", true, now, now.Add(2*time.Minute), extra), `"action":"dns"`, `"action":"`+action+`"`, 1)
		return netSrvStatus("static", p, false)
	}
	const link = `href="http://192.0.2.50:8090/admin/network"`
	f.ag.set(pend("set", "192.0.2.50"))
	if b := f.card(t); !strings.Contains(b, link) || !strings.Contains(b, "Neue Adresse des Servers") {
		t.Errorf("Link aus dem Auftrag des Agenten fehlt:\n%s", b)
	}
	// „to“ in der Adresse ändert nichts: weder neuer Link noch Weitergabe im Nachfragen
	b := f.get(t, "/admin/network/server?wait=2612191200-7&dl="+strconv.FormatInt(now.Add(2*time.Minute).Unix(), 10)+"&to=203.0.113.9")
	if strings.Contains(b, "203.0.113.9") || strings.Contains(b, "to=") || !strings.Contains(b, link) {
		t.Errorf("to aus der Adresszeile wirkt:\n%s", b)
	}
	// andere Aktion oder keine gespeicherte Adresse: kein Link, auch wenn „to“ gesetzt ist
	for name, st := range map[string]string{"dns": pend("dns", "192.0.2.50"), "ohne Adresse": pend("set", ""), "ungültig": pend("set", "kein-ip")} {
		f.ag.set(st)
		if b := f.get(t, "/admin/network/server?to=192.0.2.50"); strings.Contains(b, "Neue Adresse des Servers") {
			t.Errorf("%s: Link trotzdem:\n%s", name, b)
		}
	}
	// Seite läuft schon über die neue Adresse: kein Link
	f.ag.set(pend("set", "192.0.2.17"))
	if b := f.card(t); strings.Contains(b, "Neue Adresse des Servers") {
		t.Error("Link auf die eigene Adresse")
	}
}

// Suchdomänen: die jetzigen stehen im Formular, und die Vorschau vergleicht damit.
func TestNetEditSearchDomains(t *testing.T) {
	f := netSrvEnv(t)
	f.ag.set(strings.Replace(netSrvStatus("static", "", false), `"np":true`, `"np":true,"search":["firma.example","lan.example"]`, 1))
	if b := f.get(t, "/admin/network/server?edit=1"); !strings.Contains(b, `value="firma.example, lan.example"`) {
		t.Errorf("Suchdomänen nicht vorbelegt:\n%s", b)
	}
	// unverändert (auch Schreibweise): nichts zu ändern
	same := netEditForm("step", "check", "ip", "192.0.2.17/24", "dns1", "192.0.2.1", "dns2", "1.1.1.1", "search", "Firma.Example lan.example")
	if _, b := f.edit(users.RoleAdmin, same); !strings.Contains(b, "nichts zu ändern") {
		t.Errorf("unveränderte Suchdomänen als Änderung:\n%s", b)
	}
	// geändert: Zeile zeigt bisher und danach
	chg := netEditForm("step", "check", "ip", "192.0.2.17/24", "dns1", "192.0.2.1", "dns2", "1.1.1.1", "search", "neu.example")
	if _, b := f.edit(users.RoleAdmin, chg); !strings.Contains(b, "firma.example, lan.example") || !strings.Contains(b, "neu.example") || strings.Contains(b, "nichts zu ändern") {
		t.Errorf("geänderte Suchdomänen:\n%s", b)
	}
}

// Technische Fehler beim Update-Agenten stehen nur im Protokoll; auf der Karte steht ein fester Text.
func TestNetEditAgentTechErrorsFixedText(t *testing.T) {
	f := netSrvEnv(t)
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	f.h.updateAgentURL = "http://127.0.0.1:1" // niemand hört zu
	b := f.get(t, "/admin/network/server")
	if !strings.Contains(b, netSrvMsgAgentDown) || strings.Contains(b, "127.0.0.1") || strings.Contains(b, "connection") || strings.Contains(b, "refused") {
		t.Errorf("technischer Fehler auf der Karte:\n%s", b)
	}
	// nach der Art des Fehlers, nicht nach dem Wortlaut: gleicher Text als Ablehnung des Agenten bleibt unverändert
	for _, c := range []struct {
		err  error
		want string
	}{
		{&agentError{Kind: agentErrDown, msg: "Update-Agent nicht erreichbar: Get \"http://10.0.0.5:9000/v1\": dial tcp 10.0.0.5:9000: connect: refused"}, netSrvMsgAgentDown},
		{&agentError{Kind: agentErrReply, msg: "Update-Agent antwortet mit 502 Bad Gateway"}, netSrvMsgAgentDown},
		{&agentError{Kind: agentErrNone, msg: "Der Update-Agent ist nicht eingerichtet"}, netSrvMsgAgentNone},
		{&agentError{Kind: agentErrOld, msg: "Der Update-Agent ist zu alt – zuerst das PDH aktualisieren"}, netSrvMsgAgentOld},
		{&agentError{Kind: agentErrRefused, msg: "Die Adresse 192.0.2.50 ist im Netz schon belegt."}, "Die Adresse 192.0.2.50 ist im Netz schon belegt."}, // Ablehnung des Agenten: unverändert
		{&agentError{Kind: agentErrRefused, msg: "Update-Agent nicht erreichbar: von Anwendern so geschrieben"}, "Update-Agent nicht erreichbar: von Anwendern so geschrieben"},
		{errors.New("Update-Agent nicht erreichbar: ohne Art"), "Update-Agent nicht erreichbar: ohne Art"},
	} {
		if got := netAgentTechErr("/v1/net/apply", c.err).Error(); got != c.want {
			t.Errorf("%q → %q, erwartet %q", c.err, got, c.want)
		}
	}
}

// Bricht die Verbindung nach der Annahme ab, ist das Ergebnis unbekannt – keine Ablehnung (Marke bleibt verbraucht).
func TestNetAgentOutcomeUnknown(t *testing.T) {
	for err, want := range map[error]bool{
		&agentError{Kind: agentErrDown, msg: "x"}:    true,
		&agentError{Kind: agentErrReply, msg: "x"}:   true,
		&agentError{Kind: agentErrRefused, msg: "x"}: false,
		&agentError{Kind: agentErrOld, msg: "x"}:     false,
		errors.New("x"):                              false,
	} {
		if got := netAgentOutcomeUnknown(err); got != want {
			t.Errorf("%v: %v, erwartet %v", err, got, want)
		}
	}
}

func TestNetEditDHCPBack(t *testing.T) {
	f := netSrvEnv(t)
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	// schon DHCP: abgelehnt
	if _, b := f.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}}); !strings.Contains(b, "schon automatisch") {
		t.Errorf("DHCP bei DHCP:\n%s", b)
	}
	f.ag.set(netSrvStatus("static", "", false))
	_, b := f.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}})
	for _, want := range []string{"vom Router (DHCP)", "feste Einstellung von PDH wird entfernt", "Danach 2 Minuten"} {
		if !strings.Contains(b, want) {
			t.Errorf("Vorschau DHCP ohne %q", want)
		}
	}
	if _, b = f.apply(t, url.Values{"mode": {"dhcp"}}); f.ag.count(`POST /v1/net/apply {"action":"dhcp"`) != 1 {
		t.Errorf("Auftrag dhcp: %v\n%s", f.ag.log(), b)
	}
}

func TestNetEditRights(t *testing.T) {
	f := netSrvEnv(t)
	for name, c := range map[string]struct {
		perm bool
		role users.Role
	}{"ohne Recht": {false, users.RoleAdmin}, "kein Administrator": {true, users.RoleManager}} {
		f.perms["system.server_config"] = c.perm
		if code, _ := f.edit(c.role, netEditForm("step", "apply", "reauth_password", "x")); code != http.StatusForbidden {
			t.Errorf("%s: Status %d", name, code)
		}
	}
	if f.ag.count("POST") != 0 {
		t.Error("Auftrag ohne Recht")
	}
	// Gate und Spiegel
	if _, perm, _, _, ok := matchGate("POST", "/admin/network/server/edit"); !ok || perm != "system.server_config" {
		t.Errorf("gateRules: %v %q", ok, perm)
	}
	if !mirrorAllowedWrite("/admin/network/server/edit") {
		t.Error("Spiegel erlaubt „Adresse bearbeiten“ nicht")
	}
}

// Verbund (Teil B): nur der Spiegel ändert die Adresse; wartende Änderung am Partner sperrt.
func TestNetEditCluster(t *testing.T) {
	f := netSrvEnv(t)
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return true }

	f.setHA(netSrvCluster("aktiv", "passiv", "pdh-server"), nil)
	if _, b := f.edit(users.RoleAdmin, netEditForm("step", "check")); !strings.Contains(b, "erst nach einem Rollentausch geändert") {
		t.Errorf("aktiver Server:\n%s", b)
	}
	// aktiver Server: Gateway und DNS ohne neue Adresse gehen
	same := netEditForm("step", "check", "ip", "192.0.2.17/24", "dns1", "9.9.9.9", "dns2", "")
	if _, b := f.edit(users.RoleAdmin, same); !strings.Contains(b, "So sieht es danach aus") || !strings.Contains(b, "Wartung des Ausfallschutzes an") {
		t.Errorf("aktiver Server ohne neue Adresse:\n%s", b)
	}
	if b := f.get(t, "/admin/network/server?edit=1"); !strings.Contains(b, "aktive Server des Verbunds") {
		t.Error("Hinweis am aktiven Server fehlt")
	}
	// aktiver Server: eine andere Präfixlänge gilt wie eine neue Adresse und ist gesperrt
	prefix := netEditForm("step", "check", "ip", "192.0.2.17/25", "dns1", "192.0.2.1", "dns2", "9.9.9.9")
	if _, b := f.edit(users.RoleAdmin, prefix); !strings.Contains(b, "erst nach einem Rollentausch geändert") || strings.Contains(b, "So sieht es danach aus") {
		t.Errorf("Präfixänderung am aktiven Server:\n%s", b)
	}
	// Spiegel: erlaubt, mit Hinweis auf den Verbund
	f.setHA(netSrvCluster("passiv", "aktiv", "pdh"), nil)
	_, b := f.edit(users.RoleAdmin, netEditForm("step", "check"))
	if !strings.Contains(b, "So sieht es danach aus") || !strings.Contains(b, "Partner und Zeuge kennen die alte Adresse") {
		t.Errorf("Spiegel:\n%s", b)
	}
	if b := f.get(t, "/admin/network/server?edit=1"); !strings.Contains(b, "Dieser Server ist der Spiegel") {
		t.Error("Hinweis am Spiegel fehlt")
	}
	// im Verbund ist „Zurück auf DHCP“ ganz gesperrt – auch am Spiegel
	f.ag.set(netSrvStatus("static", "", false))
	if _, b := f.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}}); !strings.Contains(b, "„Zurück auf DHCP“ gesperrt") || strings.Contains(b, "vom Router (DHCP)") {
		t.Errorf("DHCP am Spiegel:\n%s", b)
	}
	// aktiver Server: ebenfalls gesperrt
	f.setHA(netSrvCluster("aktiv", "passiv", "pdh-server"), nil)
	if _, b := f.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}}); !strings.Contains(b, "„Zurück auf DHCP“ gesperrt") {
		t.Errorf("DHCP am aktiven Server:\n%s", b)
	}

	// Änderung am Partner wartet: alles gesperrt, kein Formular
	st := netSrvCluster("passiv", "aktiv", "pdh")
	st.Peers[0].Net.Pending = true
	f.setHA(st, nil)
	card := f.card(t)
	if !strings.Contains(card, netSrvMsgPeerPending) || strings.Contains(card, "Adresse bearbeiten") || strings.Contains(card, netSrvFixBtn) {
		t.Errorf("Karte bei wartender Änderung am Partner:\n%s", card)
	}
	before := f.ag.count("POST")
	if _, b := f.edit(users.RoleAdmin, netEditForm("step", "apply")); !strings.Contains(b, netSrvMsgPeerPending) || f.ag.count("POST") != before {
		t.Errorf("Auftrag trotz wartender Änderung am Partner:\n%s", b)
	}
	for _, fn := range []http.HandlerFunc{f.h.NetworkServerFixWeb, f.h.NetworkServerDNSWeb} {
		f.do(fn, http.MethodPost, users.RoleAdmin, url.Values{"dns1": {"192.0.2.1"}})
	}
	if f.ag.count("POST") != before {
		t.Error("fix oder dns trotz wartender Änderung am Partner")
	}
}

// Warnung „Namensauflösung nach der Änderung nicht erreichbar“ steht in der wartenden Änderung, nicht als Sperre.
func TestNetEditDNSWarnShown(t *testing.T) {
	f := netSrvEnv(t)
	now := time.Now()
	p := netSrvPend("2612191200-8", "pending", true, now, now.Add(2*time.Minute), "")
	st := strings.Replace(netSrvStatus("static", p, false), `{"ok":true,`, `{"ok":true,"dns_warn":"Der DNS-Server 198.51.100.1 antwortet nicht.",`, 1)
	f.ag.set(st)
	b := f.card(t)
	if !strings.Contains(b, "Der DNS-Server 198.51.100.1 antwortet nicht.") || !strings.Contains(b, "Seite erreichbar") {
		t.Errorf("DNS-Warnung fehlt oder Bestätigen gesperrt:\n%s", b)
	}
}

// Die neuen Texte des Formulars und der Vorschau erscheinen in der Sprache der Anfrage.
func TestNetEditEnglish(t *testing.T) {
	i18nDir = filepath.Join("..", "..", "web", "i18n") // Sprachkatalog auch im Einzellauf
	f := netSrvEnv(t)
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	r := httptest.NewRequest(http.MethodPost, "/admin/network/server/edit", strings.NewReader(netEditForm("step", "check").Encode()))
	r.Host = f.host
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Language", "en")
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: f.cookie})
	r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u-netsrv", FirstName: "Ada", LastName: "Admin", Role: users.RoleAdmin}))
	w := httptest.NewRecorder()
	f.h.NetworkServerEditWeb(w, r)
	b := w.Body.String()
	if !strings.Contains(b, "This is how it looks afterwards") || strings.Contains(b, "So sieht es danach aus") {
		t.Errorf("Vorschau nicht übersetzt:\n%s", b)
	}
}

// Fremde Seite (CSRF): Der Weg läuft hinter der Sicherheitsstufe. Eine Anfrage mit Sitzungs-Cookie von einer
// fremden Herkunft wird abgewiesen – auch mit frischer Anmeldung und einer gültigen Vorschau-Marke; die
// Anfrage derselben Herkunft geht durch.
func TestNetEditCSRFThroughRouter(t *testing.T) {
	f := netSrvEnv(t)
	f.h.netFreshHook = func(*http.Request, *users.User) bool { return true } // frisch angemeldet
	f.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	f.cookie = "sitzung-a"
	tok := f.tok(t, netEditForm())
	hnd := f.h.SecurityMiddleware(http.HandlerFunc(f.h.NetworkServerEditWeb))
	send := func(hdr map[string]string) int {
		form := netEditForm("step", "apply", "preview", tok)
		r := httptest.NewRequest(http.MethodPost, "/admin/network/server/edit", strings.NewReader(form.Encode()))
		r.Host = f.host
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: f.cookie})
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		r = r.WithContext(context.WithValue(r.Context(), "user", &users.User{ID: "u-netsrv", FirstName: "Ada", LastName: "Admin", Role: users.RoleAdmin}))
		w := httptest.NewRecorder()
		hnd.ServeHTTP(w, r)
		return w.Code
	}
	for name, hdr := range map[string]map[string]string{
		"Sec-Fetch-Site cross-site": {"Sec-Fetch-Site": "cross-site"},
		"Sec-Fetch-Site same-site":  {"Sec-Fetch-Site": "same-site"},
		"fremde Origin":             {"Origin": "https://boese.example.net"},
		"fremder Referer":           {"Referer": "https://boese.example.net/form"},
	} {
		if code := send(hdr); code != http.StatusForbidden {
			t.Errorf("%s: Status %d, erwartet 403", name, code)
		}
	}
	if n := f.ag.count("POST"); n != 0 {
		t.Fatalf("fremde Anfrage hat %d Auftrag/Aufträge ausgelöst", n)
	}
	// dieselbe Herkunft: durchgelassen und angewendet
	if code := send(map[string]string{"Sec-Fetch-Site": "same-origin"}); code != http.StatusOK || f.ag.count("POST /v1/net/apply") != 1 {
		t.Errorf("eigene Herkunft: Status %d, %d Aufträge", code, f.ag.count("POST /v1/net/apply"))
	}
}

// Wartende Änderung am Partner im Lebenszeichen: Summary.Pending reist mit (Teil B).
func TestNetPeerPendingFlag(t *testing.T) {
	st := netSrvCluster("passiv", "aktiv", "pdh")
	if netPeerPending(st) {
		t.Error("ohne Merkmal")
	}
	st.Peers[0].Net = &hostnet.Summary{Pending: true}
	if !netPeerPending(st) {
		t.Error("Merkmal nicht erkannt")
	}
	st.Peers[0].Kind = "witness" // ein Zeuge hat keine Netzänderung
	if netPeerPending(st) {
		t.Error("Zeuge zählt")
	}
}

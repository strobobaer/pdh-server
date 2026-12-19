package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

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
		"Vor dem Anwenden prüft der Server, ob die neue Adresse im Netz schon belegt ist"} {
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
	// anderes Netz: 5 Minuten und ausdrückliche Bestätigung
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "check", "ip", "198.51.100.20/24", "gw", "198.51.100.1", "dns1", "198.51.100.1", "dns2", ""))
	for _, want := range []string{"anderen Netz", "nicht mehr erreichbar", `name="ack_subnet"`, "Danach 5 Minuten Zeit zum Bestätigen"} {
		if !strings.Contains(b, want) {
			t.Errorf("anderes Netz ohne %q", want)
		}
	}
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
	_, b := f.edit(users.RoleAdmin, netEditForm("step", "apply"))
	if !strings.Contains(b, "Bitte gib zur Bestätigung dein Kennwort ein.") || f.ag.count("POST") != 0 {
		t.Errorf("ohne Kennwort:\n%s", b)
	}
	// falsches Kennwort: nichts
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "reauth_password", "falsch"))
	if !strings.Contains(b, "Das Kennwort stimmt nicht") || f.ag.count("POST") != 0 || !strings.Contains(b, "So sieht es danach aus") {
		t.Errorf("falsches Kennwort:\n%s", b)
	}
	// anderes Netz ohne Haken: nichts
	other := netEditForm("step", "apply", "ip", "198.51.100.20/24", "gw", "198.51.100.1", "dns1", "198.51.100.1", "dns2", "", "reauth_password", "richtig")
	if _, b = f.edit(users.RoleAdmin, other); !strings.Contains(b, "unter der alten Adresse nicht mehr erreichbar ist.") || f.ag.count("POST") != 0 {
		t.Errorf("anderes Netz ohne Haken:\n%s", b)
	}
	// richtiges Kennwort: Auftrag an den Agenten mit geprüften Werten (danach ist der Stand nicht
	// lesbar, wie kurz nach netplan apply – die Karte wartet mit Kennung und Zieladresse weiter)
	f.ag.with(func(a *netSrvAgent) { a.failAfterApply = true })
	_, b = f.edit(users.RoleAdmin, netEditForm("step", "apply", "reauth_password", "richtig", "search", "firma.example"))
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
	if !strings.Contains(b, "Die Änderung wird angewendet.") || !strings.Contains(b, "&amp;to=192.0.2.50") || !strings.Contains(b, "Neue Adresse des Servers") {
		t.Errorf("Antwort ohne Hinweis, Poll mit Zieladresse oder Link:\n%s", b)
	}
	if !strings.Contains(b, `href="http://192.0.2.50:8090/admin/network"`) {
		t.Errorf("Link auf die neue Adresse fehlt:\n%s", b)
	}
	// anderes Netz mit Haken: wird gestartet
	f2 := netSrvEnv(t)
	f2.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f2.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	other.Set("ack_subnet", "1")
	other.Del("reauth_password")
	if _, b = f2.edit(users.RoleAdmin, other); f2.ag.count("POST /v1/net/apply") != 1 || !strings.Contains(b, "innerhalb von 5 Minuten") {
		t.Errorf("anderes Netz mit Haken:\n%s", b)
	}
	// der Agent lehnt ab: Fehler sichtbar, Eingaben bleiben
	f3 := netSrvEnv(t)
	f3.h.netFreshHook = func(*http.Request, *users.User) bool { return true }
	f3.h.netReauthHook = func(*http.Request, *users.User) bool { return true }
	f3.ag.set(netSrvStatus("dhcp", "", false))
	f3.ag.with(func(a *netSrvAgent) {
		a.apply = `{"ok":false,"error":"Die Adresse 192.0.2.50 ist im Netz schon belegt."}`
	})
	if _, b = f3.edit(users.RoleAdmin, netEditForm("step", "apply")); !strings.Contains(b, "schon belegt") || !strings.Contains(b, `value="192.0.2.50/24"`) {
		t.Errorf("Ablehnung des Agenten:\n%s", b)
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
	if _, b = f.edit(users.RoleAdmin, url.Values{"step": {"apply"}, "mode": {"dhcp"}}); f.ag.count(`POST /v1/net/apply {"action":"dhcp"`) != 1 {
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
	// Spiegel: erlaubt, mit Hinweis auf den Verbund
	f.setHA(netSrvCluster("passiv", "aktiv", "pdh"), nil)
	_, b := f.edit(users.RoleAdmin, netEditForm("step", "check"))
	if !strings.Contains(b, "So sieht es danach aus") || !strings.Contains(b, "Partner und Zeuge kennen die alte Adresse") {
		t.Errorf("Spiegel:\n%s", b)
	}
	if b := f.get(t, "/admin/network/server?edit=1"); !strings.Contains(b, "Dieser Server ist der Spiegel") {
		t.Error("Hinweis am Spiegel fehlt")
	}
	// am Spiegel: DHCP-Rückkehr erlaubt (Adresse darf sich dort ändern)
	f.ag.set(netSrvStatus("static", "", false))
	if _, b := f.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}}); !strings.Contains(b, "vom Router (DHCP)") {
		t.Errorf("DHCP am Spiegel:\n%s", b)
	}
	// aktiver Server: DHCP gesperrt
	f.setHA(netSrvCluster("aktiv", "passiv", "pdh-server"), nil)
	if _, b := f.edit(users.RoleAdmin, url.Values{"step": {"check"}, "mode": {"dhcp"}}); !strings.Contains(b, "erst nach einem Rollentausch geändert") {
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

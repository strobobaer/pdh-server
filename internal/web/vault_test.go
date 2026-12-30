package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// Karte „Kennwort-Tresor“ (vault.go): Rechte, Spiegel, Zustände, Prüfung der Angaben, Meldungen. Ohne Datenbank.

const vaultIdle = `{"ok":true,"installed":false,"job":{"running":false}}`

func vaultHandler(t *testing.T, agentURL string, perms ...string) *Handler {
	h := &Handler{tmpl: loadTestTemplates(t), updateAgentURL: agentURL, updateAgentToken: "tok"}
	h.hasPermHook = func(_ *http.Request, p string) bool {
		for _, x := range perms {
			if x == p {
				return true
			}
		}
		return false
	}
	return h
}

func vaultPost(h *Handler, act string, role users.Role, form url.Values) *httptest.ResponseRecorder {
	r := esppdhReq(http.MethodPost, "/admin/server-config/vault/"+act, role, form)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("aktion", act)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	w := httptest.NewRecorder()
	h.VaultActionWeb(w, r)
	return w
}

func TestVaultRights(t *testing.T) {
	esppdhTestEnv(t, false)
	srv, ag := esppdhFakeAgent(t, vaultIdle, vaultIdle)
	const sc = "system.server_config"
	for _, c := range []struct {
		name  string
		role  users.Role
		perms []string
		see   bool
		act   bool
	}{
		{"nichts", users.RoleAdmin, nil, false, false},
		{"nur Server-Einstellungen", users.RoleAdmin, []string{sc}, false, false},
		{"nur Tresor", users.RoleAdmin, []string{permVaultView, permVaultAdmin}, false, false},
		{"kein Administrator", users.RoleManager, []string{sc, permVaultView, permVaultAdmin}, false, false},
		{"ansehen", users.RoleAdmin, []string{sc, permVaultView}, true, false},
		{"Bereichsadministrator", users.RoleAdmin, []string{sc, permVaultView, permVaultAdmin}, true, true},
	} {
		h := vaultHandler(t, srv.URL, c.perms...)
		w := httptest.NewRecorder()
		h.VaultPanelWeb(w, esppdhReq(http.MethodGet, "/admin/server-config/vault", c.role, nil))
		if (w.Code == http.StatusOK) != c.see {
			t.Errorf("%s: Karte %d", c.name, w.Code)
		}
		for _, a := range vaultActions {
			may := c.act && a != "update" && a != "cert" && !strings.HasPrefix(a, "cf") // die brauchen ein Recht mehr
			if w := vaultPost(h, a, c.role, nil); (w.Code != http.StatusForbidden) != may {
				t.Errorf("%s: %s %d", c.name, a, w.Code)
			}
		}
	}
	for _, call := range ag.log() {
		if !strings.HasPrefix(call, "GET ") { // ohne Datenbank gibt es keinen Auftrag
			t.Errorf("Auftrag ohne Datenbank: %s", call)
		}
	}
	h := vaultHandler(t, srv.URL, sc, permVaultView, permVaultAdmin, permServiceUpdateRun, permCerts)
	for _, a := range []string{"update", "cert"} {
		if w := vaultPost(h, a, users.RoleAdmin, nil); w.Code == http.StatusForbidden {
			t.Errorf("%s mit beiden Rechten abgelehnt", a)
		}
	}
	if w := vaultPost(h, "unsinn", users.RoleAdmin, nil); w.Code != http.StatusNotFound {
		t.Errorf("unbekannte Aktion: %d", w.Code)
	}
	h.SetMirror(MirrorInfo{On: true})
	if w := vaultPost(h, "setup", users.RoleAdmin, nil); w.Code != http.StatusConflict {
		t.Errorf("Spiegel: %d", w.Code)
	}
	if mirrorAllowedWrite("/admin/server-config/vault/setup") {
		t.Error("am Spiegel erlaubt")
	}
	for _, a := range vaultActions {
		perm, refType, ok := vaultGateRule(a)
		if !ok || perm != permVaultAdmin || refType != gateEverywhere {
			t.Errorf("%s: Regel %q %q %v", a, perm, refType, ok)
		}
	}
}

// vaultGateRule: die Regel der Schreibsperre für eine Aktion der Karte.
func vaultGateRule(act string) (perm, refType string, ok bool) {
	for _, g := range gateRules {
		if strings.Contains(g.methods, "POST") && g.re.MatchString("/admin/server-config/vault/"+act) {
			return g.perm, g.refType, true
		}
	}
	return "", "", false
}

func vaultBasePanel() vaultPanel {
	p := vaultPanel{Can: true, CanAct: true, CanUpdate: true, CanCert: true, AgentReady: true}
	p.Rec = vaultRecord{Name: "tresor.example.org", Host: "smtp.example.org", Port: 465, Security: "force_tls", User: "u", From: "t@example.org"}
	p.HasPassword = true
	return p
}

func TestVaultPanelStates(t *testing.T) {
	has := func(name string, p vaultPanel, want, not []string) {
		t.Helper()
		out := renderSNMPTemplate(t, "vault-panel", p)
		for _, x := range want {
			if !strings.Contains(out, x) {
				t.Errorf("%s: %q fehlt", name, x)
			}
		}
		for _, x := range not {
			if strings.Contains(out, x) {
				t.Errorf("%s: %q zu viel", name, x)
			}
		}
	}
	has("Docker", vaultPanel{Can: true, CanAct: true, Docker: true, AgentReady: true}, []string{"Docker-Betrieb"}, []string{"hx-post"})
	has("ohne Agent", vaultPanel{Can: true, CanAct: true}, []string{"Update-Agent ist nicht eingerichtet"}, []string{"hx-post"})
	p := vaultBasePanel()
	has("neu", p, []string{"nicht eingerichtet", "Tresor einrichten", "gespeichert – leer = unverändert", `type="password" name="password" value=""`, "AGPL-3.0", "gehört nicht zu Bitwarden"},
		[]string{"Einschalten</button>", "every 2s", "vault/remove"})
	empty := p
	empty.Rec, empty.HasPassword = vaultRecord{}, false
	has("ohne Angaben", empty, []string{"disabled title=\"Zuerst Adresse und Postfach speichern\"", `value="587"`}, nil)
	see := p
	see.CanAct = false
	has("nur ansehen", see, []string{"Bereichsadministrator des Kennwort-Tresors"}, []string{"hx-post"})
	mir := p
	mir.Mirror = true
	has("Spiegel", mir, []string{"Spiegelserver"}, []string{"hx-post"})

	p.St.Installed, p.St.Running, p.St.Version = true, true, "1.37.5"
	has("eingerichtet", p, []string{"noch nicht erreichbar", "Zuerst muss eine Testmail gelingen", "Angaben übernehmen", "vault/remove"}, []string{"vault/disable", "vault/update"})
	p.St.MailOK = true
	has("Testmail", p, []string{"vault/enable"}, []string{"Zuerst muss eine Testmail gelingen"})
	p.St.State.Live, p.St.State.Name, p.St.State.Latest, p.St.Newer = true, "tresor.example.org", "1.38.0", true
	p.St.Backups = []vaultBackupRow{{ID: "20261229-020000-taeglich", At: time.Now(), Version: "1.37.5", Kind: "taeglich", Size: 1 << 20},
		{ID: "20261228-020000-taeglich", At: time.Now(), Version: "1.37.5", Kind: "taeglich", Size: 1 << 20, Missing: 3}}
	has("läuft", p, []string{"Zustand: läuft", "https://tresor.example.org", "vault/disable", "vault/update", `name="version" value="1.38.0"`, "täglich · Version 1.37.5 · 1,0 MB<", "1,0 MB · unvollständig, 3 Dateien fehlen"}, []string{"vault/enable"})
	// „Speichern“ im Menüband sendet nur die Angaben, nie „Zurückspielen“ oder „Entfernen“
	out := renderSNMPTemplate(t, "vault-panel", p)
	if a, b := strings.Count(out, "<form"), strings.Count(out, "<form data-band-action"); a != b+1 {
		t.Errorf("%d Formulare, %d davon als Aktion gekennzeichnet", a, b)
	}
	noUp := p
	noUp.CanUpdate, noUp.CanCert = false, false
	has("ohne Update-Recht", noUp, []string{"wer Zusatzdienste aktualisieren darf", "Zertifikate verwalten"}, []string{"vault/update", "vault/cert"})
	has("Sicherungen", p, []string{"liegen nur auf diesem Server", "gehören nicht zur Datensicherung des PDH", "nicht verschlüsselt"}, nil)
	open := p
	open.St.State.GateOpen, open.St.State.GateHow, open.St.State.Live = true, "zu", false
	has("Sperre offen, zu", open, []string{"war von außen erreichbar", "Zustand: Zugang geschlossen", "Zugang ist deshalb geschlossen"}, []string{"ACHTUNG"})
	open.St.State.GateHow = "gestoppt"
	has("Sperre offen, gestoppt", open, []string{"Zustand: Dienst gestoppt"}, []string{"Zugang geschlossen", "Zugang ist deshalb geschlossen"})
	open.St.State.GateHow, open.St.State.Live = "offen", true
	has("Sperre offen, nicht zu", open, []string{"Zustand: Zugang offen", "weiter erreichbar", "vault/disable"}, []string{"Zugang geschlossen", "Zugang ist deshalb geschlossen"})
	note := p
	note.St.State.Note = "Zustand war beschädigt"
	has("Hinweis", note, []string{"Zustand war beschädigt"}, nil)
	cl := p
	cl.St.Cluster, cl.St.Partner = true, &vaultPartner{Name: "server-b", Seen: true, Known: true, Ready: true}
	has("Verbund, bereit", cl, []string{"zieht beim Wechsel mit um", "server-b", "ist bereit", "vault/disable", "vault/setup"}, []string{"nicht übernehmen"})
	cl.St.Partner = &vaultPartner{Name: "server-b", Seen: true, Known: true, Problem: "Schlüssel fehlt"}
	has("Verbund, nicht bereit", cl, []string{"nicht übernehmen", "Schlüssel fehlt."}, []string{"ist bereit"})
	cl.St.Partner = nil
	cl.St.ClusterUnknown = true
	has("Verbund, unklar", cl, []string{"nicht feststellen", "vault/disable"}, []string{"vault/setup", "vault/enable"})
	cl.St.ClusterUnknown, cl.St.Standby, cl.Mirror = false, true, true
	has("Verbund, passiv", cl, []string{"läuft auf dem anderen", "noch nicht bereit"}, []string{"hx-post", "gestört"})
	run := p
	run.St.Job.Running, run.St.Job.Log = true, "### Sichern"
	has("Auftrag", run, []string{"every 2s", "### Sichern"}, []string{"hx-post"})
	fail := p
	fail.St.Job = vaultJob{Done: true, Error: "Der Mail-Server weist die Anmeldung ab"}
	has("Fehler", fail, []string{"weist die Anmeldung ab"}, []string{"every 2s"})
}

func TestVaultForm(t *testing.T) {
	good := map[string]string{"name": " Tresor.Example.org ", "host": "smtp.example.org", "port": "587", "security": "starttls", "user": "u", "from": "tresor@example.org"}
	v, err := vaultForm(func(k string) string { return good[k] })
	if err != nil || v.Name != "tresor.example.org" || v.Port != 587 {
		t.Fatalf("%+v %v", v, err)
	}
	for k, bad := range map[string][]string{"name": {"", "example.org", "10.0.0.1", "a b.example.org", "x.example.org;", "-a.example.org"},
		"host": {"", "localhost", "127.0.0.1", "a/b.de"}, "port": {"", "0", "70000", "x"}, "security": {"", "off"},
		"user": {"", "a\nb"}, "from": {"", "Name <a@b.de>", "a@b.de\r\nBcc: x@y.de"}, "from_name": {"a\nb", strings.Repeat("x", 81)}} {
		for _, b := range bad {
			if _, err := vaultForm(func(f string) string {
				if f == k {
					return b
				}
				return good[f]
			}); err == nil {
				t.Errorf("%s=%q angenommen", k, b)
			}
		}
	}
	if vaultBind("SMTP.example.org", "u") != vaultBind("smtp.example.org", "u") || vaultBind("a.de", "u") == vaultBind("b.de", "u") {
		t.Error("Bindung des Kennworts")
	}
	if a := v; a.fingerprint("x") == v.fingerprint("y") {
		t.Error("neues Kennwort ändert den Prüfwert nicht")
	}
	a := v
	a.Setup, a.Off = true, true
	if a.fingerprint("x") != v.fingerprint("x") {
		t.Error("Merker gehören nicht in den Prüfwert")
	}
}

func TestVaultMessages(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	st := vaultStatus{Installed: true, Running: true, Version: "1.37.5", Newer: true}
	st.State.Latest, st.State.NewSince = "1.38.0", now
	var n vaultNotified
	step := func(at time.Time, want int) {
		t.Helper()
		var m []string
		if m, n = vaultMessages(st, n, at); len(m) != want {
			t.Errorf("%s: %d Meldungen statt %d: %v", at.Format("02. 15:04"), len(m), want, m)
		}
	}
	step(now, 1)
	step(now.Add(48*time.Hour), 0) // zwei Tage Ruhe
	step(now.Add(73*time.Hour), 1) // danach täglich
	step(now.Add(80*time.Hour), 0)
	step(now.Add(98*time.Hour), 1)
	st.Newer = false
	st.State.GateOpen = true
	step(now.Add(99*time.Hour), 1)
	step(now.Add(100*time.Hour), 0)
	step(now.Add(124*time.Hour), 1)
	st.State.GateOpen = false
	step(now.Add(125*time.Hour), 0)
	st.State.GateOpen = true
	step(now.Add(126*time.Hour), 1) // wieder aufgetreten: sofort

	for how, want := range map[string]string{"zu": "geschlossen", "gestoppt": "gestoppt", "offen": "weiter erreichbar", "": "weiter erreichbar"} {
		st.State.GateHow = how
		if a := vaultAlarm(st, now); !strings.Contains(a, want) || how != "zu" && strings.Contains(a, "deshalb geschlossen") {
			t.Errorf("%q: %s", how, a)
		}
	}
	st = vaultStatus{Installed: true, Running: true}
	if a := vaultAlarm(st, now); a != "" {
		t.Errorf("gesund, aber: %s", a)
	}
	for name, f := range map[string]func(*vaultStatus){
		"steht": func(s *vaultStatus) { s.Running, s.State.Live = false, true },
		"Partner": func(s *vaultStatus) {
			s.Cluster, s.Partner = true, &vaultPartner{Seen: true, Known: true, Problem: "x"}
		},
		"nicht bereit":  func(s *vaultStatus) { s.Installed, s.Wanted = false, true },
		"Einstellungen": func(s *vaultStatus) { s.EnvStale = true },
		"Anhänge":       func(s *vaultStatus) { s.State.Missing, s.State.MovedAt = 2, now },
		"hängt":         func(s *vaultStatus) { s.Job.Running, s.JobMin = true, 80 },
		"unterbrochen":  func(s *vaultStatus) { s.Pending = true },
		"Sicherung":     func(s *vaultStatus) { s.State.BackupErr = "Platte voll" },
		"Zustand":       func(s *vaultStatus) { s.State.Note = "beschädigt" },
		"alte Kopie":    func(s *vaultStatus) { s.State.Live, s.State.BackupAt = true, now.Add(-60*time.Hour) },
		"Sperrprüfung":  func(s *vaultStatus) { s.State.Live, s.State.GateErr = true, "keine Antwort" },
	} {
		s := st
		f(&s)
		if vaultAlarm(s, now) == "" {
			t.Errorf("%s: keine Meldung", name)
		}
	}
	for name, f := range map[string]func(*vaultStatus){
		"Verbund, bereit":   func(s *vaultStatus) { s.Cluster, s.Partner = true, &vaultPartner{Seen: true, Known: true, Ready: true} },
		"Partner weg":       func(s *vaultStatus) { s.Cluster, s.Partner = true, &vaultPartner{} },
		"passiv":            func(s *vaultStatus) { s.Running, s.State.Live, s.Standby = false, true, true },
		"Auftrag":           func(s *vaultStatus) { s.Job.Running, s.JobMin = true, 30 },
		"Anhänge, gemeldet": func(s *vaultStatus) { s.State.Missing, s.State.MovedAt = 2, now.Add(-25*time.Hour) },
	} {
		s := st
		f(&s)
		if a := vaultAlarm(s, now); a != "" {
			t.Errorf("%s: %s", name, a)
		}
	}
	// Abgeschaltet: weder Störung noch Erinnerung an neue Versionen
	off := vaultStatus{Installed: true, Newer: true, Version: "1.37.5"}
	off.State.Latest, off.State.BackupErr = "1.38.0", "Platte voll"
	if m, _ := vaultMessages(off, vaultNotified{}, now); len(m) != 0 {
		t.Errorf("abgeschaltet gemeldet: %v", m)
	}
	if off.Pending = true; vaultAlarm(off, now) == "" {
		t.Error("abgeschaltet und unterbrochen: keine Meldung")
	}
	if w := (vaultPanel{St: vaultStatus{Installed: true}}).StateWord(); !strings.Contains(w, "abgeschaltet") {
		t.Errorf("Zustand %q", w)
	}
	if vaultAlarm(vaultStatus{}, now) != "" {
		t.Error("ohne Tresor gemeldet")
	}
}

// Ohne eingerichteten Tresor taucht er nirgends auf und fragt niemand den Agenten.
func TestVaultInvisibleWhenOff(t *testing.T) {
	srv, ag := esppdhFakeAgent(t, vaultIdle, vaultIdle)
	h := vaultHandler(t, srv.URL)
	for _, s := range h.logSourceViews([]string{"pdh"}) {
		if s.ID == vaultLogSource {
			t.Error("Protokollquelle ohne Tresor sichtbar")
		}
	}
	h.vaultWatchOnce(context.Background(), time.Now())
	if w := h.vaultWarnFor(httptest.NewRequest(http.MethodGet, "/", nil)); w != "" {
		t.Errorf("Warnung: %s", w)
	}
	if c := ag.log(); len(c) != 0 {
		t.Errorf("Agent gefragt: %v", c)
	}
}

// Kein Geheimnis in Protokollzeilen: Der Quelltext schreibt weder Kennwort noch Admin-Schlüssel ins Protokoll.
func TestVaultNoSecretsInLog(t *testing.T) {
	b, err := os.ReadFile("vault.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, ".Msg(") && (strings.Contains(l, "token)") || strings.Contains(l, "pw)") || strings.Contains(l, "body")) {
			t.Errorf("Zeile %d: %s", i+1, l)
		}
	}
}

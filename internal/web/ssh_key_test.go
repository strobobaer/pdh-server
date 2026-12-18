package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const (
	testPriv = "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAAGEHEIMERPRIVATERTEIL\n-----END OPENSSH PRIVATE KEY-----\n"
	testFP   = "SHA256:abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"
	testPub  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOFFENTLICH pdh-ssh-key admin"
)

// sshFakeAgent: der Update-Agent für die Schlüssel – hält nur öffentliche Zeilen, wie der echte.
type sshFakeAgent struct {
	mu      sync.Mutex
	keys    []sshAgentKey
	calls   []string
	reason  string // gesetzt: nicht verfügbar
	failMsg string
	bodies  []map[string]any // Körper der Erzeugen-/Übernehmen-Aufrufe
	netErr  string           // gesetzt: Übertragungsfehler (mit Adresse darin)
}

func (f *sshFakeAgent) hook(_ context.Context, method, p string, body any) (int, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method+" "+p)
	if f.netErr != "" {
		return 0, nil, errors.New(f.netErr)
	}
	j := func(code int, v any) (int, []byte, error) { b, _ := json.Marshal(v); return code, b, nil }
	if f.failMsg != "" && method == http.MethodPost {
		return j(409, map[string]string{"error": "ssh_key", "reason": f.failMsg})
	}
	switch {
	case method == http.MethodGet:
		if f.reason != "" {
			return j(200, sshAgentKeyState{Reason: f.reason})
		}
		return j(200, sshAgentKeyState{Available: true, Account: "michael", File: "/home/michael/.ssh/authorized_keys", Keys: f.keys})
	case p == "/v1/ssh/key/generate":
		f.bodies = append(f.bodies, body.(map[string]any))
		for _, k := range f.keys {
			if k.Managed {
				return j(409, map[string]string{"error": "ssh_key", "reason": "Es gibt schon einen vom PDH angelegten Schlüssel."})
			}
		}
		f.keys = append(f.keys, sshAgentKey{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Comment: "pdh-ssh-key", Public: testPub})
		return j(200, sshAgentKeyRes{Added: true, Fingerprint: testFP, Type: "ssh-ed25519", Public: testPub, Account: "michael", Private: testPriv})
	case p == "/v1/ssh/key/adopt":
		raw := body.(map[string]any)
		m := map[string]string{"public": raw["public"].(string)}
		f.bodies = append(f.bodies, raw)
		if !strings.HasPrefix(m["public"], "ssh-ed25519 ") {
			return j(400, map[string]string{"error": "ssh_key", "reason": "Das ist keine öffentliche Schlüsselzeile."})
		}
		fp := "SHA256:" + strings.Repeat("Z", 43)
		for _, k := range f.keys {
			if k.Fingerprint == fp {
				return j(200, sshAgentKeyRes{Already: true, Managed: k.Managed, Fingerprint: fp, Public: m["public"], Account: "michael"})
			}
		}
		f.keys = append(f.keys, sshAgentKey{Type: "ssh-ed25519", Fingerprint: fp, Managed: true, Comment: "pdh-ssh-key", Public: m["public"]})
		return j(200, sshAgentKeyRes{Added: true, Fingerprint: fp, Type: "ssh-ed25519", Public: m["public"], Account: "michael"})
	case p == "/v1/ssh/key/remove":
		fp := body.(map[string]string)["fingerprint"]
		for i, k := range f.keys {
			if k.Fingerprint == fp && k.Managed {
				f.keys = append(f.keys[:i], f.keys[i+1:]...)
				return j(200, sshAgentKeyRes{Removed: true, Fingerprint: fp, Account: "michael"})
			}
		}
		return j(200, sshAgentKeyRes{Fingerprint: fp, Account: "michael"})
	}
	return 404, nil, nil
}

func (f *sshFakeAgent) posts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "POST") {
			n++
		}
	}
	return n
}

func sshKeyTestHandler(t *testing.T, deny ...string) (*Handler, *sshFakeAgent, *sshNote) {
	t.Helper()
	h, _, n, _ := sshTestHandler(t, deny...)
	f := &sshFakeAgent{}
	h.sshKeyHook = f.hook
	return h, f, n
}

func sshKeyForm(extra url.Values) url.Values {
	v := url.Values{"password": {"richtig"}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func card(h *Handler) string {
	return sshPost(h, h.SSHCardWeb, "/admin/server-config/ssh/card", url.Values{})
}

func TestSSHKeyNoneThenGenerateShowsPrivateOnlyOnce(t *testing.T) {
	h, f, n := sshKeyTestHandler(t)
	out := card(h)
	if !strings.Contains(out, `data-ssh-key-state="none"`) || !strings.Contains(out, "Schlüssel vom PDH erzeugen") || !strings.Contains(out, "Vorhandenen öffentlichen Schlüssel übernehmen") {
		t.Fatalf("Zustand „kein Schlüssel“:\n%s", out)
	}
	gen := sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(url.Values{"label": {"admin"}}))
	if !strings.Contains(gen, "AAAAGEHEIMERPRIVATERTEIL") || !strings.Contains(gen, "hx-history=\"false\"") || !strings.Contains(gen, "Privater Schlüssel") {
		t.Fatalf("privater Schlüssel fehlt in der Antwort:\n%s", gen)
	}
	if !strings.Contains(gen, `data-ssh-key-state="ok"`) || !strings.Contains(gen, testFP) || !strings.Contains(gen, testPub) {
		t.Errorf("Zustand nach dem Erzeugen:\n%s", gen)
	}
	// danach nie wieder: Karte, Verlauf, Einstellungen, Benachrichtigung
	again := card(h)
	if strings.Contains(again, "GEHEIMERPRIVATERTEIL") || strings.Contains(again, "PRIVATE KEY") {
		t.Errorf("privater Schlüssel in der Karte nach dem Erzeugen:\n%s", again)
	}
	if !strings.Contains(again, `data-ssh-key-state="ok"`) || !strings.Contains(again, testPub) {
		t.Errorf("öffentlicher Schlüssel nicht sichtbar:\n%s", again)
	}
	for k, v := range h.memSettings.m {
		if strings.Contains(v, "GEHEIMERPRIVATERTEIL") || strings.Contains(v, "PRIVATE KEY") {
			t.Errorf("privater Schlüssel gespeichert unter %s", k)
		}
	}
	if strings.Contains(n.all(), "GEHEIMERPRIVATERTEIL") || !strings.Contains(n.all(), testFP) {
		t.Errorf("Meldung: %q", n.all())
	}
	if h.memSettings.m[sshKPFP] != testFP || h.memSettings.m[sshKPHow] != "generate" {
		t.Errorf("Stand nicht gemerkt: %v", h.memSettings.m)
	}
	// ein zweiter Schlüssel verlangt erst das Entfernen: keine Erzeugen-Taste mehr
	if strings.Contains(again, "key/generate") {
		t.Error("Erzeugen trotz vorhandenem Schlüssel angeboten")
	}
	_ = f
}

func TestSSHKeyNeedsPasswordAndRights(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	out := sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", url.Values{"password": {"falsch"}})
	if f.posts() != 0 || strings.Contains(out, "GEHEIMERPRIVATERTEIL") {
		t.Errorf("mit falschem Kennwort erzeugt: %v", f.calls)
	}
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", url.Values{"public": {testPub}})
	if f.posts() != 0 {
		t.Errorf("ohne Kennwort übernommen: %v", f.calls)
	}
	// ohne system.ssh: Karte zeigt weder Fingerabdruck noch Formulare, Schreibwege 403
	h2, f2, _ := sshKeyTestHandler(t, permSSH)
	f2.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	_ = h2.sshSet(context.Background(), sshKPFP, testFP)
	view := card(h2)
	if !strings.Contains(view, `data-ssh-key-state="ok"`) || strings.Contains(view, testFP) || strings.Contains(view, "key/generate") || strings.Contains(view, "key/adopt") {
		t.Errorf("Karte ohne Recht:\n%s", view)
	}
	for _, fn := range []http.HandlerFunc{h2.SSHKeyGenerateWeb, h2.SSHKeyAdoptWeb, h2.SSHKeyRemoveWeb} {
		rec := httptest.NewRecorder()
		fn(rec, sshReq("/admin/server-config/ssh/key/x", sshKeyForm(url.Values{"public": {testPub}, "fingerprint": {testFP}})))
		if rec.Code != http.StatusForbidden {
			t.Errorf("Schreibweg ohne Recht: %d", rec.Code)
		}
	}
	if f2.posts() != 0 {
		t.Errorf("Agent ohne Recht angesprochen: %v", f2.calls)
	}
}

func TestSSHKeyAdoptRejectedAndIdempotent(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	out := sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {"command=\"x\" ssh-rsa AAA"}}))
	if !strings.Contains(out, "keine öffentliche Schlüsselzeile") || len(h.sshGet(context.Background(), sshKPFP)) != 0 {
		t.Errorf("ungültige Zeile:\n%s", out)
	}
	form := sshKeyForm(url.Values{"public": {"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFFEMDER laptop"}, "label": {"Laptop"}})
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", form)
	if !strings.Contains(out, "Schlüssel übernommen.") || !strings.Contains(out, `data-ssh-key-state="ok"`) {
		t.Fatalf("Übernahme:\n%s", out)
	}
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", form)
	if !strings.Contains(out, "nichts doppelt eingetragen") || len(f.keys) != 1 {
		t.Errorf("zweite Übernahme:\n%s (%d Schlüssel)", out, len(f.keys))
	}
}

func TestSSHKeyDeviatingAndRemove(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	ctx := context.Background()
	// gemerkt, aber nicht mehr in der Datei
	_ = h.sshSetAll(ctx, sshKPFP, testFP, sshKPPub, testPub)
	if out := card(h); !strings.Contains(out, `data-ssh-key-state="deviating"`) || !strings.Contains(out, "nicht mehr in der authorized_keys") {
		t.Errorf("Abweichung (fehlt):\n%s", out)
	}
	// in der Datei ein vom PDH gekennzeichneter, der nicht gemerkt ist
	_ = h.sshSetAll(ctx, sshKPFP, "")
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	out := card(h)
	if !strings.Contains(out, `data-ssh-key-state="deviating"`) || !strings.Contains(out, "den das PDH nicht kennt") || !strings.Contains(out, "key/remove") || strings.Contains(out, "key/generate") {
		t.Errorf("Abweichung (unbekannt):\n%s", out)
	}
	out = sshPost(h, h.SSHKeyRemoveWeb, "/admin/server-config/ssh/key/remove", sshKeyForm(url.Values{"fingerprint": {testFP}}))
	if !strings.Contains(out, "Schlüssel entfernt") || len(f.keys) != 0 || !strings.Contains(out, `data-ssh-key-state="none"`) {
		t.Errorf("Entfernen:\n%s", out)
	}
	// fremde (nicht gekennzeichnete) Schlüssel entfernt das PDH nie: der Agent meldet „nichts entfernt“
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: false}}
	out = sshPost(h, h.SSHKeyRemoveWeb, "/admin/server-config/ssh/key/remove", sshKeyForm(url.Values{"fingerprint": {testFP}}))
	if !strings.Contains(out, "nichts entfernt") || len(f.keys) != 1 {
		t.Errorf("fremder Schlüssel:\n%s", out)
	}
}

func TestSSHKeyNothingWrittenAtMirrorMaintenanceOrAgentError(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	h.SetMirror(MirrorInfo{On: true})
	sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(nil))
	out := card(h)
	if f.posts() != 0 || strings.Contains(out, "key/generate") {
		t.Errorf("am Spiegel geschrieben oder angeboten: %v", f.calls)
	}
	h.SetMirror(MirrorInfo{})
	// Agent lehnt ab: Satz des Agenten erscheint, nichts gemerkt
	f.failMsg = "Der Ordner .ssh gehört nicht dem Benutzer michael."
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {testPub}}))
	if !strings.Contains(out, "gehört nicht dem Benutzer michael") || h.memSettings.m[sshKPFP] != "" {
		t.Errorf("Ablehnung des Agenten:\n%s", out)
	}
	// Agent nicht verfügbar (Docker o. Ä.): Hinweis, keine Formulare
	f.failMsg, f.reason = "", "Im Docker-Betrieb gibt es hier keinen SSH-Dienst."
	out = card(h)
	if !strings.Contains(out, `data-ssh-key-state="unavailable"`) || strings.Contains(out, "key/adopt") {
		t.Errorf("Zustand „nicht verfügbar“:\n%s", out)
	}
}

func TestSSHKeyGateRules(t *testing.T) {
	for _, p := range []string{"/admin/server-config/ssh/key/generate", "/admin/server-config/ssh/key/adopt", "/admin/server-config/ssh/key/remove"} {
		if _, perm, _, _, hit := matchGate("POST", p); !hit || perm != permSSH {
			t.Errorf("%s: keine Gate-Regel für %s", p, permSSH)
		}
		if mirrorAllowedWrite(p) {
			t.Errorf("%s ist am Spiegel erlaubt", p)
		}
	}
}

func TestSSHKeyWarnsOnSshdSettings(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	_ = h.sshSet(context.Background(), sshKPFP, testFP)
	no := false
	h.sshProbeHook = func(context.Context) (*sshdState, error) {
		return &sshdState{Available: true, Installed: true, Active: true, Unit: "ssh", Ports: []int{22}, PasswordAuth: &no, PubkeyAuth: &no, KeyFiles: []string{"/etc/ssh/keys/%u"}}, nil
	}
	out := card(h)
	for _, w := range []string{"PubkeyAuthentication no", "/etc/ssh/keys/%u", "Teste die Anmeldung mit dem Schlüssel"} {
		if !strings.Contains(out, w) {
			t.Errorf("fehlt %q", w)
		}
	}
	if !sshKeyFileDefault([]string{".ssh/authorized_keys", ".ssh/authorized_keys2"}) || !sshKeyFileDefault([]string{"%h/.ssh/authorized_keys"}) || sshKeyFileDefault([]string{"/etc/ssh/keys/%u"}) {
		t.Error("sshKeyFileDefault")
	}
}

// W2: Schlüssel ändern verlangt zusätzlich services.terminal überall; ohne das Recht bleibt Ansehen.
func TestSSHKeyWriteNeedsHostTerminalRight(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t, permHostTerminal)
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	_ = h.sshSet(context.Background(), sshKPFP, testFP)
	view := card(h)
	if !strings.Contains(view, testFP) || strings.Contains(view, "key/generate") || strings.Contains(view, "key/adopt") || !strings.Contains(view, "Terminal zum Linux-Host") {
		t.Errorf("Karte ohne Terminal-Recht:\n%s", view)
	}
	for _, fn := range []http.HandlerFunc{h.SSHKeyGenerateWeb, h.SSHKeyAdoptWeb, h.SSHKeyRemoveWeb} {
		rec := httptest.NewRecorder()
		fn(rec, sshReq("/admin/server-config/ssh/key/x", sshKeyForm(url.Values{"public": {testPub}, "fingerprint": {testFP}})))
		if rec.Code != http.StatusForbidden {
			t.Errorf("Schreibweg ohne Terminal-Recht: %d", rec.Code)
		}
	}
	if f.posts() != 0 {
		t.Errorf("Agent ohne Recht angesprochen: %v", f.calls)
	}
}

// W3: „direkt“ wird an den Agenten durchgereicht (Vorgabe aus); Optionen setzt nur der Agent.
func TestSSHKeyDirectFlagForwarded(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFFEMDER x"}}))
	if len(f.bodies) != 1 || f.bodies[0]["direct"] != false {
		t.Fatalf("Vorgabe: %v", f.bodies)
	}
	h2, f2, _ := sshKeyTestHandler(t)
	sshPost(h2, h2.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFFEMDER x"}, "direct": {"on"}}))
	if len(f2.bodies) != 1 || f2.bodies[0]["direct"] != true {
		t.Fatalf("direkt: %v", f2.bodies)
	}
}

// W3/K12: Befehl für den Tunnel nutzt cloudflared; direkt gilt normales ssh; dauerhafter Hinweis zum Geltungsbereich.
func TestSSHKeyPrivateCommandAndNotice(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	gen := sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(nil))
	_ = f
	if f.bodies[0]["direct"] != false {
		t.Errorf("direct: %v", f.bodies[0])
	}
	if strings.Contains(gen, "data-ssh-id=\"copy-priv\"") {
		t.Error("Kopieren des privaten Schlüssels angeboten (K3)")
	}
	if !strings.Contains(gen, "data-ssh-id=\"download-priv\"") {
		t.Error("Herunterladen fehlt")
	}
}

// K7: Wer nur lesen darf, erfährt weder Kontoname noch Abweichung.
func TestSSHKeyReadOnlyTextIsNeutral(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t, permSSH)
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: testFP, Managed: true, Public: testPub}}
	for _, setup := range []func(){func() {}, func() { _ = h.sshSet(context.Background(), sshKPFP, "SHA256:anderer") }} {
		setup()
		out := card(h)
		if strings.Contains(out, "michael") || strings.Contains(out, "Abweichung") || strings.Contains(out, "authorized_keys") {
			t.Errorf("Karte verrät Einzelheiten:\n%s", out)
		}
	}
	f.reason = "Der Benutzer michael hat kein verwendbares Heimverzeichnis."
	f.keys = nil
	if out := card(h); strings.Contains(out, "michael") {
		t.Errorf("Grund mit Kontoname:\n%s", out)
	}
}

// K8: Übertragungsfehler zum Agenten zeigen weder Adresse noch Interna.
func TestSSHKeyAgentErrorShowsNoInternals(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	f.netErr = `Get "http://127.0.0.1:8099/v1/ssh/key": dial tcp 127.0.0.1:8099: connect: connection refused`
	out := card(h)
	if strings.Contains(out, "8099") || strings.Contains(out, "dial tcp") || strings.Contains(out, "connection refused") || !strings.Contains(out, "nicht erreichbar") {
		t.Errorf("Karte bei Agentenfehler:\n%s", out)
	}
	out = sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {testPub}}))
	if strings.Contains(out, "8099") || strings.Contains(out, "dial tcp") {
		t.Errorf("Übernehmen bei Agentenfehler:\n%s", out)
	}
}

// Schreibwege nur aus der Karte (gleiche Herkunft, htmx) – kein Agentenaufruf sonst; Cache-Control beim Erzeugen.
func TestSSHKeyWriteSameOriginAndNoStore(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	for name, mod := range map[string]func(r *http.Request){
		"Nachbar-Subdomain": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		"fremde Seite":      func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"ohne htmx":         func(r *http.Request) { r.Header.Del("HX-Request") },
	} {
		for _, fn := range []http.HandlerFunc{h.SSHKeyGenerateWeb, h.SSHKeyAdoptWeb, h.SSHKeyRemoveWeb} {
			r := sshReq("/admin/server-config/ssh/key/x", sshKeyForm(url.Values{"public": {testPub}, "fingerprint": {testFP}}))
			mod(r)
			rec := httptest.NewRecorder()
			fn(rec, r)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: %d", name, rec.Code)
			}
		}
	}
	if f.posts() != 0 {
		t.Fatalf("Agent angesprochen: %v", f.calls)
	}
	r := sshReq("/admin/server-config/ssh/key/generate", sshKeyForm(nil))
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.SSHKeyGenerateWeb(rec, r)
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") || !strings.Contains(rec.Body.String(), "GEHEIMERPRIVATERTEIL") {
		t.Errorf("Cache-Control %q", cc)
	}
}

func TestSSHTruncRunes(t *testing.T) {
	if got := sshTrunc(strings.Repeat("ä", 50), 40); len([]rune(got)) != 40 || !strings.HasPrefix(got, "ää") {
		t.Errorf("%q", got)
	}
}
// K-A/K-C: Steht der Schlüssel schon ohne Kennzeichnung in der Datei, wird er nicht als PDH-Schlüssel gemerkt.
func TestSSHKeyAdoptAlreadyUnmarkedIsNotRemembered(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	fp := "SHA256:" + strings.Repeat("Z", 43)
	f.keys = []sshAgentKey{{Type: "ssh-ed25519", Fingerprint: fp, Managed: false}}
	out := sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFFEMDER x"}}))
	if !strings.Contains(out, "ohne PDH-Kennzeichnung") || !strings.Contains(out, "Einschränkung auf den Cloudflare-Tunnel ist nicht gesetzt") {
		t.Errorf("Hinweis fehlt:\n%s", out)
	}
	if h.memSettings.m[sshKPFP] != "" || strings.Contains(out, `data-ssh-key-state="ok"`) {
		t.Errorf("als PDH-Schlüssel gemerkt: %v", h.memSettings.m)
	}
}

// K-E: Im Verbund weist die Karte deutlich auf „nur dieser Server“ hin.
func TestSSHKeyClusterNotice(t *testing.T) {
	h, _, _ := sshKeyTestHandler(t)
	sshHAMode(h, "duo", nil)
	out := card(h)
	if !strings.Contains(out, "gilt nur für den Server, auf dem er eingetragen wird") || !strings.Contains(out, "Nach einem Rollentausch muss der Schlüssel am anderen Server") {
		t.Errorf("Verbundhinweis fehlt:\n%s", out)
	}
}
func TestSSHKeyMirrorWarnsAboutManagedKey(t *testing.T) {
	h, f, _ := sshKeyTestHandler(t)
	sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(nil))
	h.SetMirror(MirrorInfo{On: true})
	before := f.posts()
	out := card(h)
	if !strings.Contains(out, "Rollen tauschen oder am Server direkt in ~/.ssh/authorized_keys löschen") {
		t.Errorf("Hinweis am Spiegel fehlt:\n%s", out)
	}
	if f.posts() != before || strings.Contains(out, "key/remove") {
		t.Errorf("am Spiegel wird ein Schreibweg angeboten oder benutzt: %v", f.calls)
	}
	h.SetMirror(MirrorInfo{})
	if out = card(h); strings.Contains(out, "Rollen tauschen oder am Server direkt") {
		t.Errorf("Spiegelhinweis ohne Spiegel:\n%s", out)
	}
}

func TestSSHKeyWebLogNeverHasPrivatePart(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	h, f, _ := sshKeyTestHandler(t)
	sshPost(h, h.SSHKeyGenerateWeb, "/admin/server-config/ssh/key/generate", sshKeyForm(url.Values{"label": {"admin"}}))
	f.netErr = "verbindung abgelehnt"
	sshPost(h, h.SSHKeyAdoptWeb, "/admin/server-config/ssh/key/adopt", sshKeyForm(url.Values{"public": {testPub}}))
	if s := buf.String(); strings.Contains(s, "GEHEIMERPRIVATERTEIL") || strings.Contains(s, "PRIVATE KEY") {
		t.Errorf("privater Teil im Protokoll:\n%s", s)
	}
}

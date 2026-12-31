package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pdh/internal/core/sshnode"
	"pdh/internal/integrations/cloudflare"
)

// SSH im Verbund, Etappe 4: Freischalten mit nachgestelltem Verbund und Cloudflare.

func sshClusterIn() sshEnableIn {
	return sshEnableIn{Host: "ssh.firma.de", Emails: "admin@firma.de", Duration: "24h", ConfirmCluster: true, Verify: func() error { return nil }}
}

// sshPeerMod ändert den Stand, den pdh-ha meldet.
func sshPeerMod(h *Handler, mod func(st *haStatus, p *haNode)) (undo func()) {
	old := h.netHAHook
	h.netHAHook = func(ctx context.Context) (haStatus, error) {
		st, err := old(ctx)
		mod(&st, sshPeer(st))
		return st, err
	}
	return func() { h.netHAHook = old }
}

// Jede unklare Voraussetzung hält den Zugang zu, und bei Cloudflare geschieht nichts.
func TestSSHClusterOpenNeedsCertainty(t *testing.T) {
	for name, mod := range map[string]func(st *haStatus, p *haNode){
		"Update läuft":              func(st *haStatus, _ *haNode) { st.Update.Active = true },
		"kein zweiter Server":       func(st *haStatus, _ *haNode) { st.Peers = nil },
		"anderer nicht erreichbar":  func(_ *haStatus, p *haNode) { p.Seen = false },
		"anderer auch aktiv":        func(_ *haStatus, p *haNode) { p.Role = "aktiv" },
		"anderer ohne Rolle":        func(_ *haStatus, p *haNode) { p.Role = "" },
		"anderer mit neuerem Stand": func(_ *haStatus, p *haNode) { p.Term++ },
		"andere Version":            func(_ *haStatus, p *haNode) { p.Version = "0.9.0" },
		"Version unbekannt":         func(st *haStatus, p *haNode) { st.Self.Version, p.Version = "", "" },
		"anderer Commit":            func(_ *haStatus, p *haNode) { p.Commit = "c2" },
		"Commit nur hier":           func(_ *haStatus, p *haNode) { p.Commit = "" },
		"Commit nur drüben":         func(st *haStatus, _ *haNode) { st.Self.Commit = "" },
		"anderer Token im PDH":      func(st *haStatus, p *haNode) { st.Access.Tunnel.Sum, p.TunnelSum = "t2", "t2" },
		"anderer Datenschlüssel":    func(_ *haStatus, p *haNode) { p.KeyFP = "k2" },
		"Datenschlüssel unbekannt":  func(st *haStatus, p *haNode) { st.Self.KeyFP, p.KeyFP = "", "" },
		"Tunnel nicht verwaltet":    func(st *haStatus, p *haNode) { st.Access.Tunnel.Sum, p.TunnelSum = "", "" },
		"Token fehlt am anderen":    func(_ *haStatus, p *haNode) { p.TunnelSum = "" },
		"Tunnel steht":              func(st *haStatus, _ *haNode) { st.Access.Tunnel.Running = false },
	} {
		t.Run(name, func(t *testing.T) {
			h, f, _, _, _ := sshDuo(t)
			undo := sshPeerMod(h, mod)
			if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil {
				t.Fatal("freigeschaltet")
			}
			if n := f.count("P"); n != 0 {
				t.Fatalf("bei Cloudflare geschrieben: %v", f.calls)
			}
			if out := sshCard(h); !strings.Contains(out, `data-ssh-state="gesperrt"`) || !strings.Contains(out, "data-ssh-on disabled") {
				t.Fatalf("Karte bietet es an:\n%s", out)
			}
			undo()
			if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err != nil {
				t.Fatalf("danach: %v", err)
			}
		})
	}
}

// Was Cloudflare melden muss: genau ein Rechner am Tunnel und die zusätzliche Prüfung in cloudflared.
func TestSSHClusterOpenNeedsCloudflare(t *testing.T) {
	for name, c := range map[string]struct {
		mod  func(f *sshFakeCF)
		want string
	}{
		"unbekannter Zugang":       {func(f *sshFakeCF) { sshPlant(f, "alt.firma.de") }, "schon ein SSH-Ziel"},
		"Eintrag ohne Kennung":     {func(f *sshFakeCF) { f.anon = true }, "keine Kennung"},
		"nur Eintrag ohne Kennung": {func(f *sshFakeCF) { f.anon, f.noConn = true, true }, "keine Kennung"},
		"zwei Rechner":             {func(f *sshFakeCF) { f.twins = 1 }, "2 Rechner"},
		"kein Rechner":             {func(f *sshFakeCF) { f.noConn = true }, "keinen Rechner"},
		"nicht lesbar":             {func(f *sshFakeCF) { f.fail["GET conns"] = true }, "ließ sich bei Cloudflare nicht lesen"},
		"Team-Name fehlt":          {func(f *sshFakeCF) { f.authOrg = true }, "Pflicht"},
		"Anwendung ohne Kennung":   {func(f *sshFakeCF) { f.noAUD = true }, "Pflicht"},
	} {
		t.Run(name, func(t *testing.T) {
			h, f, _, _, _ := sshDuo(t)
			c.mod(f)
			if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v", err)
			}
			if h.sshLoad(context.Background()).Active() || f.count("PUT tunnel") != 0 {
				t.Fatal("Ziel im Tunnel angelegt")
			}
			if name == "unbekannter Zugang" { // der angestoßene Lauf räumt ihn weg, danach geht es
				h.sshWatchOnce(context.Background())
				if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err != nil {
					t.Fatal(err)
				}
				return
			}
			sshWantGone(t, f, name)
		})
	}
	// Am Einzelserver bleibt alles wie bisher.
	h, f, _, _ := sshTestHandler(t)
	f.twins, f.authOrg = 1, true
	sshOn(t, h, url.Values{"confirm_cluster": {""}})
}

// Kennwort und Haken braucht im Verbund jedes Öffnen, auch mit schon bestätigten Adressen; nie länger als 24 Stunden.
func TestSSHClusterOpenByHandOnly(t *testing.T) {
	h, f, _, now, _ := sshDuo(t)
	sshOn(t, h, nil)
	sshOff(h)
	posts := f.count("POST")
	for name, x := range map[string]url.Values{
		"ohne Kennwort":      {"password": {""}},
		"falsches Kennwort":  {"password": {"falsch"}},
		"ohne Haken":         {"confirm_cluster": {""}},
		"ohne Frist":         {"duration": {sshUnlimited}, "confirm_unlimited": {"on"}},
		"andere Dauer":       {"duration": {"48h"}},
		"ohne Freigabehaken": {"enable": {""}},
	} {
		out := sshPost(h, h.SSHEnableWeb, "/admin/server-config/ssh/enable", sshEnableForm(x))
		if strings.Contains(out, `data-ssh-state="offen"`) || f.count("POST") != posts {
			t.Fatalf("%s: freigeschaltet", name)
		}
	}
	out := sshCard(h)
	wantIn(t, out, `data-ssh-state="bereit"`, "data-ssh-form", "data-ssh-cl", "nicht mit einem echten Cloudflare-Konto erprobt", "endet bei jedem Rollentausch")
	if strings.Contains(out, `value="unbegrenzt"`) || strings.Contains(out, "data-ssh-unl") {
		t.Fatal("ohne Frist angeboten")
	}
	sshOn(t, h, url.Values{"duration": {"24h"}})
	sv := h.sshLoad(context.Background())
	if d := sv.UntilTime().Sub(*now); d > 24*time.Hour {
		t.Fatalf("offen für %v", d)
	}
	wantIn(t, sshCard(h), "Endet bei jedem Rollentausch, spätestens um", "kann weiterlaufen", "nicht mit einem echten Cloudflare-Konto erprobt")
	*now = now.Add(24*time.Hour - 90*time.Second)
	if d := h.sshWatchWait(); d > 91*time.Second {
		t.Fatalf("nächster Lauf erst nach %v", d)
	}
	*now = now.Add(90 * time.Second)
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "nach 24 Stunden")
}

// Eine zu lange gespeicherte Frist schließt der Lauf.
func TestSSHClusterOverLimit(t *testing.T) {
	for name, mod := range map[string]func(h *Handler, now *time.Time){
		"ohne Frist": func(h *Handler, _ *time.Time) { _ = h.sshSet(context.Background(), sshKeyUntil, sshUnlimited) },
		"Frist verlängert": func(h *Handler, now *time.Time) {
			_ = h.sshSet(context.Background(), sshKeyUntil, now.Add(48*time.Hour).Format(time.RFC3339))
		},
		"Uhr zurückgestellt": func(_ *Handler, now *time.Time) { *now = now.Add(-26 * time.Hour) },
		"Beginn verstellt":   func(h *Handler, _ *time.Time) { _ = h.sshSet(context.Background(), sshKeyAt, "") },
	} {
		h, f, n, now, _ := sshDuo(t)
		sshOn(t, h, nil)
		mod(h, now)
		h.sshWatchOnce(context.Background())
		sshWantGone(t, f, name)
		if !strings.Contains(n.all(), "höchstens 24 Stunden") {
			t.Fatalf("%s: %s", name, n.all())
		}
	}
}

// Offener Zugang: zwei Aktive, zwei Rechner oder ein fremder am Tunnel schließen sofort; ein ausgefallener Partner nicht.
func TestSSHClusterOpenWatch(t *testing.T) {
	ctx := context.Background()
	h, f, _, _, _ := sshDuo(t)
	sshOn(t, h, nil)
	undo := sshPeerMod(h, func(_ *haStatus, p *haNode) { p.Seen = false })
	h.sshWatchOnce(ctx)
	if undo(); !h.sshLoad(ctx).Open() {
		t.Fatal("Partner aus: geschlossen")
	}
	sshPeerMod(h, func(_ *haStatus, p *haNode) { p.Role = "aktiv" })
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "zwei Aktive")

	h, f, _, _, _ = sshDuo(t)
	sshOn(t, h, nil)
	f.twins = 1
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "zwei Rechner")

	// Erst niemand, dann nur ein fremder: niemals gesund.
	h, f, _, _, _ = sshDuo(t)
	sshOn(t, h, nil)
	f.noConn = true
	h.sshWatchOnce(ctx)
	if !h.sshLoad(ctx).Open() || h.sshUnread != 1 || h.sshWatchWait() != time.Minute {
		t.Fatal("niemand am Tunnel: bald wieder nachsehen, nicht als gesund zählen")
	}
	f.noConn = false
	h.sshConnectorHook = func(context.Context) (string, error) { return "eigener", nil }
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "fremder Rechner")

	// Unklares wird wenige Läufe geduldet, jede Minute einer.
	for name, mod := range map[string]func(h *Handler, f *sshFakeCF){
		"Verbindungen nicht lesbar": func(_ *Handler, f *sshFakeCF) { f.fail["GET conns"] = true },
		"Eintrag ohne Kennung":      func(_ *Handler, f *sshFakeCF) { f.anon = true },
		"niemand am Tunnel":         func(_ *Handler, f *sshFakeCF) { f.noConn = true },
		"eigene Kennung fehlt": func(h *Handler, _ *sshFakeCF) {
			h.sshConnectorHook = func(context.Context) (string, error) { return "", errors.New("Agent weg") }
		},
	} {
		h, f, _, _, _ = sshDuo(t)
		sshOn(t, h, nil)
		mod(h, f)
		for range sshUnreadMax - 1 {
			h.sshWatchOnce(ctx)
			if !h.sshLoad(ctx).Open() || h.sshWatchWait() != time.Minute {
				t.Fatalf("%s: Wartezeit %v", name, h.sshWatchWait())
			}
		}
		h.sshWatchOnce(ctx)
		sshWantGone(t, f, name)
	}

	// Access schützt nachweislich nicht mehr: sofort zu, auch wenn die Verbindungen nicht lesbar sind.
	h, f, _, _, _ = sshDuo(t)
	sshOn(t, h, nil)
	f.fail["GET conns"] = true
	f.mu.Lock()
	f.apps = nil
	f.mu.Unlock()
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "Access weg")
}

// Am Tunnel zählt die Kennung, nicht die Zahl: Der eigene Dienst startet gerade erst, ein fremder ist der einzige.
func TestSSHClusterConnectorIdentity(t *testing.T) {
	for name, c := range map[string]struct {
		id   string
		err  error
		want string
	}{
		"fremder allein":       {"eigener", nil, "ein anderer Rechner als dieser Server"},
		"Kennung unbekannt":    {"", nil, "ließ sich nicht prüfen"},
		"Agent nicht lesbar":   {"", errors.New("Agent weg"), "Agent weg"},
		"wechselt beim Öffnen": {"c0", nil, "ein anderer Rechner als dieser Server"},
	} {
		h, f, _, _, _ := sshDuo(t)
		h.sshConnectorHook = func(context.Context) (string, error) { return c.id, c.err }
		late := name == "wechselt beim Öffnen"
		if late { // erst die Schlussprüfung sieht es
			f.hook = func(k string) {
				if k == "POST dns" {
					h.sshConnectorHook = func(context.Context) (string, error) { return "neu", nil }
				}
			}
		} else if out := sshCard(h); !strings.Contains(out, `data-ssh-state="gesperrt"`) {
			t.Fatalf("%s: Karte bietet es an", name)
		}
		if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v", name, err)
		}
		if !late && f.count("P") != 0 {
			t.Fatalf("%s: geschrieben", name)
		}
		sshWantGone(t, f, name)
	}
}

// Antwort des Update-Agenten: nur eine Kennung zählt.
func TestSSHLocalConnector(t *testing.T) {
	code, body := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/ssh/connector" {
			t.Errorf("%s", r.URL.Path)
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	h := mwHandler()
	h.updateAgentURL, h.updateAgentToken = srv.URL, "x"
	for _, c := range []struct {
		code       int
		body, want string
	}{{200, `{"connector":"AB-1"}`, "ab-1"}, {200, `{"reason":"dienst"}`, ""}, {200, `{"reason":"unklar"}`, ""}, {200, `{}`, ""}, {200, `kaputt`, ""}, {404, ``, ""}, {500, `{"connector":"ab-1"}`, ""}} {
		code, body = c.code, c.body
		if got, err := h.sshLocalConnector(t.Context()); got != c.want || (err == nil) != (c.want != "") {
			t.Errorf("%d %s: %q %v", c.code, c.body, got, err)
		}
	}
}

// Der gespeicherte Token muss der sein, mit dem die Server laufen.
func TestSSHClusterTokenMatches(t *testing.T) {
	for name, fn := range map[string]func(context.Context) (string, bool){
		"anderer":      func(context.Context) (string, bool) { return "tok-2", true },
		"leer":         func(context.Context) (string, bool) { return "", true },
		"nicht lesbar": func(context.Context) (string, bool) { return "tok-1", false },
	} {
		h, f, _, _, _ := sshDuo(t)
		good := h.tunnelTokenFn
		h.tunnelTokenFn = fn
		if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil || f.count("P") != 0 {
			t.Fatalf("%s: freigeschaltet (%v)", name, err)
		}
		h.tunnelTokenFn = good
		f.hook = func(k string) {
			if k == "POST dns" {
				h.tunnelTokenFn = fn
			}
		}
		if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil {
			t.Fatalf("%s: in der Schlussprüfung übersehen", name)
		}
		sshWantGone(t, f, name)
	}
}

// Selbst angelegte Access-Anwendungen gehen im Verbund nicht: Ihr Ziel ließe sich später nicht als eigenes belegen.
func TestSSHClusterNoOwnApp(t *testing.T) {
	h, f, _, _, _ := sshDuo(t)
	in := sshClusterIn()
	in.OwnApp = "Meine"
	if _, err := h.sshEnable(context.Background(), "a1", "x", in); err == nil || !strings.Contains(err.Error(), "die das PDH selbst anlegt") || f.count("P") != 0 {
		t.Fatal(err)
	}
	if strings.Contains(sshCard(h), `name="own_app"`) {
		t.Fatal("Feld angeboten")
	}
	h, _, _, _ = sshTestHandler(t)
	if !strings.Contains(sshCard(h), `name="own_app"`) {
		t.Fatal("Einzelserver: Feld fehlt")
	}
}

// Frist um, Cloudflare lehnt das Entfernen ab: jede Minute wieder, nie erst nach fünf.
func TestSSHExpiredRetriesSoon(t *testing.T) {
	ctx := context.Background()
	for _, cluster := range []bool{true, false} {
		h, f, _, now := sshTestHandler(t)
		if cluster {
			h, f, _, now, _ = sshDuo(t)
		}
		sshOn(t, h, url.Values{"duration": {"1h"}})
		*now = now.Add(time.Hour)
		if d := h.sshWatchWait(); d > time.Minute {
			t.Fatalf("überfällig, nächster Lauf erst nach %v", d)
		}
		f.fail["PUT tunnel"] = true
		h.sshWatchOnce(ctx)
		if h.sshWatchWait() != time.Minute || !h.sshSoon.Load() || h.sshWarnGet() == "" {
			t.Fatalf("nächster Lauf nach %v", h.sshWatchWait())
		}
		h.sshWatchOnce(ctx)
		if h.sshWatchWait() != time.Minute {
			t.Fatal("beim zweiten Fehler auf den langen Takt gefallen")
		}
		delete(f.fail, "PUT tunnel")
		h.sshWatchOnce(ctx)
		sshWantGone(t, f, "Wiederholung")
		if h.sshWatchWait() != sshWatchEvery {
			t.Fatal(h.sshWatchWait())
		}
	}
}

// Datenbank nicht lesbar: Warnung und Frist bleiben bekannt, der nächste Lauf kommt bald.
func TestSSHWatchReadError(t *testing.T) {
	ctx := context.Background()
	h, f, _, now := sshTestHandler(t)
	sshOn(t, h, url.Values{"duration": {"1h"}})
	*now = now.Add(time.Hour)
	h.memSettings.mu.Lock()
	keep := h.memSettings.m
	h.memSettings.m = map[string]string{}
	h.memSettings.mu.Unlock()
	h.sshGetHook = func(string) error { return errors.New("Datenbank antwortet nicht") }
	h.sshWatchOnce(ctx)
	if h.sshWatchWait() != time.Minute || h.sshWarnGet() == "" || h.sshRep["stand"].Text == "" {
		t.Fatalf("%v %q", h.sshWatchWait(), h.sshWarnGet())
	}
	if _, err := h.sshEnable(ctx, "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), "nichts freigeschaltet") {
		t.Fatal(err)
	}
	h.sshGetHook = nil
	h.memSettings.mu.Lock()
	h.memSettings.m = keep
	h.memSettings.mu.Unlock()
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "wieder lesbar")
}

// Das Freischalten scheitert, weil seine Zeit um ist: Zurückgenommen wird mit eigener Frist. Bleibt etwas, folgt sofort ein Lauf.
func TestSSHEnableUndoOwnDeadline(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	f.fail["POST dns"] = true
	f.fail["DELETE app"] = true
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil {
		t.Fatal("offen")
	}
	select {
	case <-h.sshKickChan():
	default:
		t.Fatal("kein Anstoß trotz Resten")
	}
	if h.sshWatchWait() != time.Minute || h.sshWarnGet() == "" {
		t.Fatal(h.sshWatchWait())
	}
	delete(f.fail, "DELETE app")
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "Rest")

	h, f, _, _ = sshTestHandler(t)
	old := sshEnableTimeout
	sshEnableTimeout = 400 * time.Millisecond
	defer func() { sshEnableTimeout = old }()
	f.hook = func(k string) {
		if k == "POST dns" {
			time.Sleep(600 * time.Millisecond)
		}
	}
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil {
		t.Fatal("offen")
	}
	f.mu.Lock()
	f.hook = nil
	f.mu.Unlock()
	sshWantGone(t, f, "Zeit um")
	if h.sshLoad(context.Background()).Active() {
		t.Fatal("Stand bleibt")
	}
}

// Ein unklares SSH-Ziel sperrt, bis es von Hand gelöscht ist; Reste ohne Ziel sperren nicht.
func TestSSHClusterUnclearTargetBlocks(t *testing.T) {
	ctx := context.Background()
	h, f, _, _, _ := sshDuo(t)
	f.mu.Lock()
	f.ingress = append([]cloudflare.Ingress{{Hostname: "hand.firma.de", Service: "ssh://127.0.0.1:22"}}, f.ingress...)
	f.mu.Unlock()
	for range 2 {
		wantIn(t, sshCard(h), `data-ssh-state="gesperrt"`, "hand.firma.de", "von Hand löschen")
		if _, err := h.sshEnable(ctx, "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), "hand.firma.de") || !strings.Contains(err.Error(), "von Hand löschen") || f.count("P") != 0 {
			t.Fatal(err)
		}
		h.sshWatchOnce(ctx) // löscht Fremdes nie
	}
	f.mu.Lock()
	f.ingress = f.ingress[1:]
	f.records = append(f.records, cloudflare.Record{ID: "r9", Type: "CNAME", Name: "hand.firma.de", Content: "tun1.cfargotunnel.com"})
	f.apps = append(f.apps, cloudflare.AccessApp{ID: "x9", AUD: "a9", Name: sshAppName("hand.firma.de"), Domain: "hand.firma.de", Type: "self_hosted"})
	f.mu.Unlock()
	if _, err := h.sshEnable(ctx, "a1", "x", sshClusterIn()); err != nil {
		t.Fatalf("Reste ohne Ziel sperren: %v", err)
	}
}

// Jede Schreibweise eines lokalen SSH-Ziels sperrt und steht in der Meldung; gelöscht wird sie nie, auch nicht mit AUD.
func TestSSHLocalTargetSpellings(t *testing.T) {
	ctx := context.Background()
	for _, s := range []string{"ssh://127.0.0.1:22", "ssh://127.0.0.1", "ssh://localhost", "ssh://localhost:2222", "SSH://LocalHost.:22/", "ssh://[::1]", "ssh://[::1]:22", "ssh://::1", "ssh://127.0.1.1:22", "ssh://x@localhost:22", "ssh://0.0.0.0:22", "ssh://:22"} {
		if !sshLocalTarget(s) {
			t.Errorf("%s nicht erkannt", s)
		}
	}
	for _, s := range []string{"ssh://10.0.0.5:22", "ssh://nas:22", "ssh://localhost.firma.de", "ssh://[fd00::1]:22", "http://localhost:8090", "http_status:404", ""} {
		if sshLocalTarget(s) {
			t.Errorf("%s fälschlich erkannt", s)
		}
	}
	for _, s := range []string{"ssh://localhost", "ssh://[::1]:22"} {
		h, f, _, _, _ := sshDuo(t)
		sshPlant(f, "hand.firma.de")
		f.mu.Lock()
		f.ingress[0].Service = s
		f.mu.Unlock()
		h.sshWatchOnce(ctx)
		if _, err := h.sshEnable(ctx, "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), "hand.firma.de ("+s+")") || f.count("P") != 0 {
			t.Fatal(s, err)
		}
		wantIn(t, sshCard(h), `data-ssh-state="gesperrt"`, s)
		h.sshWatchOnce(ctx)
		if f.count("DELETE") != 0 || f.count("P") != 0 {
			t.Fatalf("%s: bei Cloudflare geändert", s)
		}
	}
}

// Neustart, der gespeicherte Stand war noch nie lesbar: Beim dritten Lauf geht zu, was sicher vom PDH stammt – sonst nichts.
func TestSSHNeverReadableSinceStart(t *testing.T) {
	ctx := context.Background()
	for name, own := range map[string]bool{"belegt": true, "Ziel von Hand": false} {
		h, f, _, _ := sshTestHandler(t)
		sshOn(t, h, url.Values{"duration": {"8h"}})
		if !own {
			f.ingress[0].OriginRequest = nil
		}
		h.sshWarn = atomic.Value{} // frisch gestartet
		down := func(string) error { return errors.New("Datenbank weg") }
		h.sshGetHook, h.sshSetHook = down, down
		h.sshWatchOnce(ctx)
		h.sshWatchOnce(ctx)
		if f.count("DELETE") != 0 {
			t.Fatalf("%s: zu früh gelöscht", name)
		}
		h.sshWatchOnce(ctx)
		a, r, i := f.state()
		if !own {
			if a == 0 || r == 0 || i == 0 || f.count("DELETE") != 0 {
				t.Fatalf("%s: gelöscht (%d %d %d)", name, a, r, i)
			}
			continue
		}
		if a != 1 || r+i != 0 || h.sshWatchWait() != time.Minute {
			t.Fatalf("Access %d, DNS %d, Tunnel %d", a, r, i)
		}
		h.sshGetHook, h.sshSetHook = nil, nil
		h.sshWatchOnce(ctx)
		if h.sshLoad(ctx).Open() || h.sshLoadUnread != 0 {
			t.Fatal("Stand meldet weiter offen")
		}
		sshWantGone(t, f, "wieder lesbar")
	}
}

// Frist um, Datenbank nicht lesbar: Ziel und Name gehen weg, wenn Cloudflare das Eigentum belegt – sonst nichts.
func TestSSHExpiredWithoutDatabase(t *testing.T) {
	ctx := context.Background()
	for name, mod := range map[string]func(h *Handler, f *sshFakeCF, now *time.Time){
		"belegt":           func(*Handler, *sshFakeCF, *time.Time) {},
		"Frist läuft noch": func(_ *Handler, _ *sshFakeCF, now *time.Time) { *now = now.Add(-30 * time.Minute) },
		"andere Anwendung": func(_ *Handler, f *sshFakeCF, _ *time.Time) {
			f.records, f.apps, f.ingress = nil, nil, nil
			sshPlant(f, "ssh.firma.de")
		},
		"Ziel von Hand": func(_ *Handler, f *sshFakeCF, _ *time.Time) {
			f.ingress[0].OriginRequest = nil
		},
	} {
		h, f, _, now := sshTestHandler(t)
		sshOn(t, h, url.Values{"duration": {"1h"}})
		*now = now.Add(time.Hour)
		mod(h, f, now)
		down := func(string) error { return errors.New("Datenbank weg") }
		h.sshGetHook, h.sshSetHook = down, down
		h.sshWatchOnce(ctx)
		a, r, i := f.state()
		if name != "belegt" {
			if a == 0 || r == 0 || i == 0 || f.count("DELETE") != 0 {
				t.Fatalf("%s: gelöscht (%d %d %d)", name, a, r, i)
			}
			continue
		}
		if a != 1 || r+i != 0 || h.sshWatchWait() != time.Minute {
			t.Fatalf("Access %d, DNS %d, Tunnel %d", a, r, i)
		}
		h.sshGetHook, h.sshSetHook = nil, nil
		h.sshWatchOnce(ctx)
		sshWantGone(t, f, "wieder lesbar")
		if h.sshLoad(ctx).Active() {
			t.Fatal("Stand bleibt")
		}
	}
}

// Nur der Merker „nachgesehen“ ist nicht lesbar: kein Befund, der Zugang bleibt offen.
func TestSSHSweptReadError(t *testing.T) {
	ctx := context.Background()
	h, f, _, _, _ := sshDuo(t)
	sshOn(t, h, nil)
	h.sshGetHook = func(key string) error {
		if key == sshKeySwept {
			return errors.New("Zeitüberschreitung")
		}
		return nil
	}
	h.sshWatchOnce(ctx)
	if f.count("DELETE") != 0 || !h.sshLoad(ctx).Open() || h.sshWatchWait() != time.Minute {
		t.Fatal("Lesefehler als Rollentausch gewertet")
	}
}

// Nach gelungenem Schließen ist die gescheiterte Suche erledigt.
func TestSSHScanBadClearedByClose(t *testing.T) {
	h, _, _, _, at := sshDuo(t)
	h.sshScanBad.Store("Zeitüberschreitung")
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	h.sshWatchOnce(context.Background())
	if s, _ := h.sshScanBad.Load().(string); s != "" {
		t.Fatal(s)
	}
}

// Gleiche Version, anderer Bau: Die Meldung sagt es.
func TestSSHClusterCommitText(t *testing.T) {
	for _, commit := range []string{"c2", ""} {
		h, _, _, _, _ := sshDuo(t)
		sshPeerMod(h, func(_ *haStatus, p *haNode) { p.Commit = commit })
		if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), "anderen oder unbekannten Bau") {
			t.Fatal(err)
		}
	}
}

// Die Suche nach unbekannten Zugängen: Unklares wird gemeldet, ein Fehler ist sichtbar und wird bald wiederholt, und ein
// gescheiterter Blick in den Tunnel hält sie nicht auf.
func TestSSHClusterOrphanUnclear(t *testing.T) {
	ctx := context.Background()
	hand := cloudflare.Ingress{Hostname: "hand.firma.de", Service: "ssh://127.0.0.1:22"}
	h, f, n, _, _ := sshDuo(t)
	f.mu.Lock()
	f.ingress = append([]cloudflare.Ingress{hand}, f.ingress...)
	f.mu.Unlock()
	h.sshWatchOnce(ctx)
	if h.sshLoad(ctx).Rest != "hand.firma.de" || !strings.Contains(n.all(), "DNS-Platzhalter") {
		t.Fatalf("Unklares verworfen: %+v %s", h.sshLoad(ctx), n.all())
	}
	wantIn(t, sshCard(h), "nicht eindeutig dem PDH zuordnen", "DNS-Platzhalter")

	h, f, _, _, _ = sshDuo(t)
	sshPlant(f, "ssh.firma.de")
	real, calls := h.sshCFHook, 0
	h.sshCFHook = func(ctx context.Context) (*cfAccess, error) { // nur der erste Abruf des Laufs scheitert
		if calls++; calls == 1 {
			return nil, errors.New("Zeitüberschreitung")
		}
		return real(ctx)
	}
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "trotz gescheitertem ersten Abruf")

	h, f, _, _, _ = sshDuo(t)
	sshPlant(f, "ssh.firma.de")
	f.fail["GET apps"] = true
	real = h.sshCFHook
	h.sshCFHook = func(context.Context) (*cfAccess, error) { return nil, errors.New("Zeitüberschreitung") }
	h.sshWatchOnce(ctx)
	if h.sshWatchWait() != time.Minute || h.sshRep["suche"].Text == "" {
		t.Fatal("Fehler der Suche verschluckt")
	}
	h.sshCFHook = real
	delete(f.fail, "GET apps")
	wantIn(t, sshCard(h), "ließ sich zuletzt nicht prüfen", "Zeitüberschreitung")
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "danach")
	if strings.Contains(sshCard(h), "ließ sich zuletzt nicht prüfen") {
		t.Fatal("Hinweis bleibt stehen")
	}
}

// Nur der DNS-Name ist belegt, das Ziel bleibt stehen: nie „gefunden und entfernt“ und nie „geschlossen“.
func TestSSHClusterOrphanPartial(t *testing.T) {
	ctx := context.Background()
	h, f, n, _, _ := sshDuo(t)
	sshPlant(f, "ssh.firma.de")
	f.mu.Lock()
	f.apps[0].Name = "Meine"
	f.mu.Unlock()
	h.sshWatchOnce(ctx)
	if s := n.all(); strings.Contains(s, "gefunden und entfernt") || !strings.Contains(s, "nur teilweise entfernt (ssh.firma.de)") || !strings.Contains(s, "DNS-Platzhalter") {
		t.Fatal(s)
	}
	out := sshCard(h)
	if strings.Contains(out, "vom PDH geschlossen") || h.sshGet(ctx, sshKeyClosedAt) != "" {
		t.Fatal("als geschlossen gezeigt")
	}
	wantIn(t, out, "nicht eindeutig dem PDH zuordnen")
}

// Der Grund steht überall richtig: Statusleiste, Karte, Verlauf, Nachricht und danach.
func TestSSHClusterCloseReason(t *testing.T) {
	ctx := context.Background()
	h, f, n, _, _ := sshDuo(t)
	sshPlant(f, "ssh.firma.de")
	f.fail["PUT tunnel"] = true
	h.sshWatchOnce(ctx)
	h.sshWatchOnce(ctx) // auch bei der Wiederholung
	check := func(where, s string) {
		if !strings.Contains(s, "im PDH nicht als offen vermerkt") || strings.Contains(s, "Rollentausch)") || strings.Contains(s, "wegen Rollentausch am") {
			t.Fatalf("%s: %s", where, s)
		}
	}
	check("Statusleiste", h.sshWarnGet())
	check("Karte", sshCard(h))
	check("Nachricht", n.all())
	delete(f.fail, "PUT tunnel")
	h.sshWatchOnce(ctx)
	check("danach", sshCard(h))
	check("Verlauf", h.sshGet(ctx, sshKeyLog))

	h, _, n, _ = sshTestHandler(t)
	sshOn(t, h, nil)
	sshDuoOn(h, &haAt{node: "a", term: 5, role: "aktiv"})
	h.sshWatchOnce(ctx)
	wantIn(t, sshCard(h), "SSH-Zugang vom PDH geschlossen am", "vor dem Einrichten des Verbunds geöffnet")
}

// Eine Voraussetzung fällt während des Anlegens weg: alles zurück.
func TestSSHClusterOpenChangesMeanwhile(t *testing.T) {
	h, f, _, _, _ := sshDuo(t)
	f.hook = func(k string) {
		if k == "POST dns" {
			sshPeerMod(h, func(st *haStatus, _ *haNode) { st.Update.Active = true })
		}
	}
	if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil {
		t.Fatal("trotz Update offen")
	}
	sshWantGone(t, f, "Update begonnen")
}

// Ältere Sicherung zurückgespielt: Die Datenbank kennt den offenen Zugang nicht, für ihn liefe keine Frist.
func TestSSHClusterOrphan(t *testing.T) {
	ctx := context.Background()
	h, f, n, _, _ := sshDuo(t)
	h.memSettings.mu.Lock()
	before := cpMap(h.memSettings.m)
	h.memSettings.mu.Unlock()
	sshOn(t, h, nil)
	h.memSettings.mu.Lock()
	h.memSettings.m = before
	h.memSettings.mu.Unlock()
	f.fail["PUT tunnel"] = true
	h.sshWatchOnce(ctx)
	if h.sshWatchWait() != time.Minute || strings.Contains(sshCard(h), `data-ssh-state="bereit"`) {
		t.Fatal("Fehler nicht gemeldet")
	}
	delete(f.fail, "PUT tunnel")
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "unbekannter Zugang")
	if !strings.Contains(n.all(), "beendet") && !strings.Contains(n.all(), "gefunden und entfernt") {
		t.Fatal(n.all())
	}
	// gleich beim ersten Mal: kein „wegen Rollentausch“
	h, f, n, _, _ = sshDuo(t)
	sshPlant(f, "ssh.firma.de")
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "gefunden")
	if !strings.Contains(n.all(), "nicht als offen vermerkt") || strings.Contains(sshCard(h), "wegen Rollentausch am") {
		t.Fatalf("%s", n.all())
	}
}

// Vor dem Verbund geöffnet (auch ohne Frist): Der Beitritt des zweiten Servers schließt.
func TestSSHClusterClosesOlderAccess(t *testing.T) {
	h, f, _, _ := sshTestHandler(t)
	sshOn(t, h, url.Values{"duration": {sshUnlimited}, "confirm_unlimited": {"on"}})
	sshDuoOn(h, &haAt{node: "a", term: 5, role: "aktiv"})
	h.sshWatchOnce(context.Background())
	sshWantGone(t, f, "vor dem Verbund geöffnet")
}

// Der ganze Weg: öffnen, geplant tauschen, am neuen Server neu öffnen, der fällt hart aus, zurück – jedes Mal zu.
func TestSSHClusterOpenRoundTrip(t *testing.T) {
	ctx := context.Background()
	h, f, _, now, at := sshDuo(t)
	sshOn(t, h, nil)
	if w := sshHook(h, sshnode.CloseGive, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	sshWantGone(t, f, "Abgabe")
	*at = haAt{node: "b", term: 6, role: "aktiv"}
	if _, err := h.sshEnable(ctx, "a1", "x", sshClusterIn()); err == nil {
		t.Fatal("vor dem Nachsehen geöffnet")
	}
	if w := sshHook(h, sshnode.CloseTake, nil); w.Code != 204 {
		t.Fatal(w.Code)
	}
	*now = now.Add(sshGiveBlock)
	sshOn(t, h, nil)
	if sv := h.sshLoad(ctx); sv.Binding() != "b:6" {
		t.Fatal(sv.Binding())
	}
	*at = haAt{node: "a", term: 7, role: "aktiv"}
	if out := sshCard(h); strings.Contains(out, `data-ssh-state="offen"`) || strings.Contains(out, "OFFEN") {
		t.Fatal("am neuen Server als offen gezeigt")
	}
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "harter Ausfall")
	*at = haAt{err: errors.New("weg")}
	if _, err := h.sshEnable(ctx, "a1", "x", sshClusterIn()); err == nil {
		t.Fatal("ohne lesbaren Stand geöffnet")
	}
}

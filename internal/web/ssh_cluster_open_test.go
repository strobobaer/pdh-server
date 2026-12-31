package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/sshnode"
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
		"zwei Rechner":           {func(f *sshFakeCF) { f.twins = 1 }, "2 Rechner"},
		"kein Rechner":           {func(f *sshFakeCF) { f.noConn = true }, "keinen Rechner"},
		"nicht lesbar":           {func(f *sshFakeCF) { f.fail["GET conns"] = true }, "ließ sich bei Cloudflare nicht lesen"},
		"Team-Name fehlt":        {func(f *sshFakeCF) { f.authOrg = true }, "Pflicht"},
		"Anwendung ohne Kennung": {func(f *sshFakeCF) { f.noAUD = true }, "Pflicht"},
	} {
		t.Run(name, func(t *testing.T) {
			h, f, _, _, _ := sshDuo(t)
			c.mod(f)
			if _, err := h.sshEnable(context.Background(), "a1", "x", sshClusterIn()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v", err)
			}
			sshWantGone(t, f, name)
			if h.sshLoad(context.Background()).Active() || f.count("PUT tunnel") != 0 {
				t.Fatal("Ziel im Tunnel angelegt")
			}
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

// Offener Zugang: zwei Aktive oder dauerhaft zwei Rechner am Tunnel schließen; ein ausgefallener Partner nicht.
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
	if !h.sshLoad(ctx).Open() || h.sshWatchWait() != time.Minute {
		t.Fatal("beim ersten Mal nur bald wieder nachsehen")
	}
	f.twins = 0
	h.sshWatchOnce(ctx)
	f.twins = 1
	h.sshWatchOnce(ctx)
	if !h.sshLoad(ctx).Open() {
		t.Fatal("nicht nacheinander, trotzdem geschlossen")
	}
	h.sshWatchOnce(ctx)
	sshWantGone(t, f, "zwei Rechner")

	h, f, _, _, _ = sshDuo(t)
	sshOn(t, h, nil)
	f.fail["GET conns"] = true
	for range sshUnreadMax {
		h.sshWatchOnce(ctx)
	}
	sshWantGone(t, f, "Verbindungen nicht lesbar")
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

package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pdh/internal/core/sshnode"
	"pdh/internal/ha"
)

func promoteRunner() *fakeRunner {
	return (&fakeRunner{}).
		on("runuser", "(SELECT timeline_id FROM pg_control_checkpoint())", stStandby, nil).
		on("runuser", "SELECT pg_promote", "t", nil).
		on("runuser", "SELECT pg_is_in_recovery()", "f", nil)
}

// Der Zugang schließt vor dem Abgeben (Tunnel und PDH laufen noch) und vor dem Tunnelstart; ein Fehler hält nichts auf.
func TestActorClosesSSH(t *testing.T) {
	for _, fail := range []error{nil, errors.New("Cloudflare antwortet nicht")} {
		r := (&fakeRunner{}).
			on("runuser", "pg_is_in_recovery", stPrimary, nil).
			on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
		a, _ := testActor(t, r)
		hook := func(r *fakeRunner) func(context.Context, string) error {
			return func(_ context.Context, why string) error {
				_, _ = r.Run(context.Background(), []string{"ssh", why}, nil, nil)
				return fail
			}
		}
		a.sshClose = hook(r)
		if err := a.Do(context.Background(), ha.Action{Kind: ha.ActDemote, Term: 3, Manual: true}); err != nil {
			t.Fatal(err)
		}
		seq(t, r.list(), "ssh abgeben", "tun stop", "svc stop", "pg_ctlcluster 18 main start")

		r = promoteRunner()
		a, _ = testActor(t, r)
		a.sshClose = hook(r)
		if err := a.Do(context.Background(), ha.Action{Kind: ha.ActPromote, Term: 4}); err != nil {
			t.Fatal(err)
		}
		seq(t, r.list(), "svc restart", "ssh uebernahme", "tun start")

		r = (&fakeRunner{}).
			on("runuser", "pg_is_in_recovery", stPrimary, nil).
			on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
		a, _ = testActor(t, r)
		a.sshClose = hook(r)
		_ = a.Do(context.Background(), ha.Action{Kind: ha.ActDemoteFreeze, Term: 3})
		seq(t, r.list(), "ssh abgeben", "tun stop", "svc stop")
	}
}

func TestSSHCloseHookLimits(t *testing.T) {
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 1}, newFakeNet())
	calls := 0
	d.sshCloseFn = func(context.Context, string) (bool, error) { calls++; return true, errors.New("noch nicht bereit") }
	// ohne Tunnel wartet die Übernahme nicht
	d.tunnel.envFile = filepath.Join(t.TempDir(), "tunnel.env")
	if err := d.sshCloseHook(context.Background(), sshnode.CloseTake); err != nil || calls != 0 {
		t.Fatal(err, calls)
	}
	// mit Tunnel: wiederholt, solange das PDH startet, und endet mit der Frist
	os.WriteFile(d.tunnel.envFile, []byte("TUNNEL_TOKEN=abc\n"), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := d.sshCloseHook(ctx, sshnode.CloseTake); err == nil || err.Error() != "noch nicht bereit" || calls < 2 || time.Since(start) > 3*time.Second {
		t.Fatal(err, calls)
	}
	if sshCloseGiveWait > 10*time.Second || sshCloseTakeWait > 10*time.Second {
		t.Fatal("Frist zu lang für einen Rollentausch")
	}
}

func TestSSHClosePost(t *testing.T) {
	var code int
	var got *http.Request
	marked := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		if marked {
			w.Header().Set(sshnode.CloseReply, "1")
		}
		w.WriteHeader(code)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	t.Setenv("PDH_SERVER_PORT", u.Port())
	t.Setenv("PDH_UPDATE_AGENT_TOKEN", "geheimes-token")
	code = 200
	if retry, err := sshClosePost(context.Background(), sshnode.CloseGive); err != nil || retry {
		t.Fatal(retry, err)
	}
	sign := got.Header.Get(sshnode.CloseHeader)
	if got.Method != "POST" || got.URL.Path != sshnode.ClosePath || strings.Contains(sign, "geheim") || got.Header.Get("Authorization") != "" ||
		!sshnode.CloseVerify("geheimes-token", sshnode.CloseGive, sign, time.Now()) {
		t.Fatalf("%v %q", got.URL, sign)
	}
	marked = false // etwas anderes antwortet auf dem Port
	for _, code = range []int{200, 204} {
		if retry, err := sshClosePost(context.Background(), sshnode.CloseGive); err == nil || retry || strings.Contains(err.Error(), "ältere Version") {
			t.Fatalf("fremde Antwort %d gilt als geschlossen: %v %v", code, retry, err)
		}
	}
	code = 503 // z. B. eine Wartungsseite, solange das PDH startet
	if retry, err := sshClosePost(context.Background(), sshnode.CloseTake); err == nil || !retry {
		t.Fatal(retry, err)
	}
	marked = true
	code = 503
	if retry, err := sshClosePost(context.Background(), sshnode.CloseTake); err == nil || !retry {
		t.Fatal(retry, err)
	}
	code = 502
	if retry, _ := sshClosePost(context.Background(), sshnode.CloseTake); !retry {
		t.Fatal("502 = Cloudflare antwortet nicht: innerhalb der Frist wiederholen")
	}
	code, marked = 404, false
	start := time.Now()
	if retry, err := sshClosePost(context.Background(), sshnode.CloseTake); err == nil || retry || time.Since(start) > time.Second {
		t.Fatal("ältere Version des PDH: sofort aufgeben", retry, err)
	} else if !strings.Contains(err.Error(), "ältere Version") {
		t.Fatal(err)
	}
	marked = true
	code = 303
	if retry, err := sshClosePost(context.Background(), sshnode.CloseGive); err == nil || retry {
		t.Fatal(retry, err)
	}
}

// Ein hängender Aufruf (DNS, TLS, Antworttext, sogar ohne Rücksicht auf den Kontext) endet mit der eigenen Frist;
// Abschotten bzw. Tunnelstart bekommen danach einen unverbrauchten Kontext.
func TestSSHCloseHangingLeavesContext(t *testing.T) {
	give, take := sshCloseGiveWait, sshCloseTakeWait
	sshCloseGiveWait, sshCloseTakeWait = 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { sshCloseGiveWait, sshCloseTakeWait = give, take })
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	for _, kind := range []ha.ActionKind{ha.ActDemote, ha.ActPromote} {
		d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 3}, newFakeNet())
		d.tunnel.envFile = filepath.Join(t.TempDir(), "tunnel.env")
		os.WriteFile(d.tunnel.envFile, []byte("TUNNEL_TOKEN=abc\n"), 0o600)
		d.sshCloseFn = func(context.Context, string) (bool, error) { <-block; return false, nil }
		r := promoteRunner()
		if kind == ha.ActDemote {
			r = (&fakeRunner{}).
				on("runuser", "pg_is_in_recovery", stPrimary, nil).
				on("runuser", "pg_stat_replication", "pdh_ha_b|streaming|0/100|0/100|sync", nil)
		}
		a, _ := testActor(t, r)
		if kind == ha.ActDemote {
			d.p.Role, d.carry.HandoverPending = ha.Passive, 4 // so steht es, wenn die Abgabe läuft
		}
		a.sshClose = d.sshCloseHook
		tun := &ctxService{serviceCtl: a.tun}
		a.tun = tun
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		start := time.Now()
		err := a.Do(ctx, ha.Action{Kind: kind, Term: 3, Manual: true})
		cancel()
		if err != nil || time.Since(start) > 5*time.Second {
			t.Fatalf("%s: %v nach %v", kind, err, time.Since(start))
		}
		if tun.err != nil || tun.left < 15*time.Second {
			t.Fatalf("%s: Tunnel bekam einen verbrauchten Kontext (%v, Rest %v)", kind, tun.err, tun.left)
		}
	}
}

// ctxService merkt den Kontext, den der Tunnel beim Starten bzw. Stoppen bekommt.
type ctxService struct {
	serviceCtl
	err  error
	left time.Duration
}

func (s *ctxService) note(ctx context.Context) {
	s.err = ctx.Err()
	if dl, ok := ctx.Deadline(); ok {
		s.left = time.Until(dl)
	}
}
func (s *ctxService) Start(ctx context.Context) error { s.note(ctx); return s.serviceCtl.Start(ctx) }
func (s *ctxService) Stop(ctx context.Context) error  { s.note(ctx); return s.serviceCtl.Stop(ctx) }

// Abgabe zurückgenommen bzw. abgeschottet (beim Abgeben) oder Rolle verloren (nach der Übernahme): Das Abschotten wartet
// nicht auf Cloudflare.
func TestSSHCloseStopsWithRole(t *testing.T) {
	for name, c := range map[string]struct {
		why  string
		from ha.Role
		hand uint64
		to   ha.Role
	}{
		"Abgabe, dann abgeschottet":        {sshnode.CloseGive, ha.Passive, 4, ha.Fenced},
		"Abgabe, Übergabe beendet":         {sshnode.CloseGive, ha.Passive, 4, ha.Passive},
		"Übernahme, dann abgeschottet":     {sshnode.CloseTake, ha.Active, 0, ha.Fenced},
		"Übernahme, dann wieder abgegeben": {sshnode.CloseTake, ha.Active, 0, ha.Passive},
	} {
		d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: c.from, Term: 3}, newFakeNet())
		d.carry.HandoverPending = c.hand
		d.tunnel.envFile = filepath.Join(t.TempDir(), "tunnel.env")
		os.WriteFile(d.tunnel.envFile, []byte("TUNNEL_TOKEN=abc\n"), 0o600)
		d.sshCloseFn = func(ctx context.Context, _ string) (bool, error) { <-ctx.Done(); return false, ctx.Err() }
		go func() {
			time.Sleep(600 * time.Millisecond)
			d.mu.Lock()
			d.p.Role, d.carry.HandoverPending = c.to, 0
			d.mu.Unlock()
		}()
		start := time.Now()
		err := d.sshCloseHook(context.Background(), c.why)
		if took := time.Since(start); err == nil || took > 3*time.Second || took < 550*time.Millisecond {
			t.Errorf("%s: %v nach %v", name, err, took)
		}
	}
}

// closeActor führt nur das Schließen der Abgabe aus.
type closeActor struct {
	d    *daemon
	done chan error
}

func (c *closeActor) Do(ctx context.Context, a ha.Action) error {
	if a.Kind == ha.ActDemote {
		c.done <- c.d.sshCloseHook(ctx, sshnode.CloseGive)
	}
	return nil
}

// Echter Rollentausch über den Takt: Der Kern setzt die Rolle schon vor der Abgabe auf passiv. Das Schließen darf
// trotzdem zu Ende laufen.
func TestSSHCloseInRealSwap(t *testing.T) {
	ctx := context.Background()
	fn := newFakeNet()
	fn.setView("b", seenView(message{Role: "passiv", Term: 2, Ver: "test", Sees: []string{"a"}}))
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Active, Term: 2, PartnerVersion: "test"}, fn)
	a := &closeActor{d: d, done: make(chan error, 1)}
	d.act = a
	d.sshCloseFn = func(c context.Context, _ string) (bool, error) {
		select {
		case <-c.Done():
			return false, c.Err()
		case <-time.After(time.Second):
			return false, nil
		}
	}
	d.tick(ctx)
	d.lock()
	d.cmd = ha.CmdSwap
	d.unlock()
	d.tick(ctx)
	select {
	case err := <-a.done:
		if err != nil {
			t.Fatalf("Schließen vor dem Abgeben abgebrochen: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("keine Abgabe")
	}
}

// Antworten hinter dem Port gelangen nie ins Ereignisprotokoll: nur eigene Texte und der Statuscode. Ein hängender
// Antworttext hält nichts auf.
func TestSSHClosePostOwnTexts(t *testing.T) {
	var code int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(sshnode.CloseReply, "1")
		w.WriteHeader(code)
		_, _ = w.Write([]byte("fremder text Bearer abc123"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	t.Setenv("PDH_SERVER_PORT", u.Port())
	t.Setenv("PDH_UPDATE_AGENT_TOKEN", "geheimes-token")
	for _, code = range []int{400, 500, 502, 503} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		start := time.Now()
		_, err := sshClosePost(ctx, sshnode.CloseGive)
		cancel()
		if err == nil || strings.Contains(err.Error(), "fremder") || strings.Contains(err.Error(), "abc123") ||
			!strings.Contains(err.Error(), strconv.Itoa(code)) || time.Since(start) > 2*time.Second {
			t.Errorf("HTTP %d: %v nach %v", code, err, time.Since(start))
		}
	}
}

// Ein Port sagt „unbekannt“, am anderen hört niemand: Das ist keine ältere Version, das PDH startet wohl noch.
// Antwortet am ersten Port etwas Fremdes, zählt die Antwort des PDH am zweiten.
func TestSSHClosePostTwoPorts(t *testing.T) {
	foreign := httptest.NewServer(http.NotFoundHandler())
	defer foreign.Close()
	pdh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(sshnode.CloseReply, "1")
		w.WriteHeader(http.StatusNoContent)
	}))
	port := func(s *httptest.Server) string { u, _ := url.Parse(s.URL); return u.Port() }
	old := sshClosePorts
	t.Cleanup(func() { sshClosePorts = old })
	sshClosePorts = func() []string { return []string{port(foreign), port(pdh)} }
	t.Setenv("PDH_UPDATE_AGENT_TOKEN", "geheimes-token")
	if retry, err := sshClosePost(context.Background(), sshnode.CloseGive); err != nil || retry {
		t.Fatal(retry, err)
	}
	pdh.Close()
	if retry, err := sshClosePost(context.Background(), sshnode.CloseGive); err == nil || !retry || strings.Contains(err.Error(), "ältere Version") {
		t.Fatal(retry, err)
	}
}

// d.mu wird im Takt auch über kleine Dateizugriffe gehalten. Die Frist des Schließens darf davon nicht abhängen.
func TestSSHCloseHookIgnoresHeldLock(t *testing.T) {
	give := sshCloseGiveWait
	sshCloseGiveWait = 600 * time.Millisecond
	t.Cleanup(func() { sshCloseGiveWait = give })
	d := fakeDaemon(t, nodeConfig{ID: "a", Kind: "node"}, duoCluster(), ha.Persisted{Role: ha.Passive, Term: 3}, newFakeNet())
	d.carry.HandoverPending = 4
	d.sshCloseFn = func(ctx context.Context, _ string) (bool, error) { <-ctx.Done(); return false, ctx.Err() }
	d.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- d.sshCloseHook(context.Background(), sshnode.CloseGive) }()
	select {
	case <-done:
		d.mu.Unlock()
	case <-time.After(3 * time.Second):
		d.mu.Unlock()
		t.Fatal("Schließen wartet auf d.mu")
	}
}

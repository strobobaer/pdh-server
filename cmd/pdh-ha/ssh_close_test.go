package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r; w.WriteHeader(code) }))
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
	code = 503
	if retry, err := sshClosePost(context.Background(), sshnode.CloseTake); err == nil || !retry {
		t.Fatal(retry, err)
	}
	code = 502
	if retry, _ := sshClosePost(context.Background(), sshnode.CloseTake); !retry {
		t.Fatal("502 = Cloudflare antwortet nicht: innerhalb der Frist wiederholen")
	}
	code = 303
	if retry, err := sshClosePost(context.Background(), sshnode.CloseGive); err == nil || retry {
		t.Fatal(retry, err)
	}
}

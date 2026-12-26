package main

// Einspielschutz (internal/ha/guard.go): install_update.sh fragt vor jedem
// Tausch der Programmdateien und vor jedem Neustart den eigenen pdh-ha
// („pdh-ha update guard“), ob Auftrag und Amtszeit noch gelten.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"pdh/internal/ha"
)

// guardWait: so lange wartet „update guard“, wenn nur der Partner gerade nicht
// (passend) zu sehen ist. Variablen für Tests.
var (
	guardWait  = 30 * time.Second
	guardRetry = 2 * time.Second
)

// guardExitRefused: Rückgabewert von „update guard“ bei Ablehnung.
const guardExitRefused = 3

// opGuard: Angaben, mit denen der Lauf beim Agenten nachfragen lässt.
type opGuard struct {
	Job  string
	Term uint64
	Op   string
}

type opGuardKey struct{}

func withGuard(ctx context.Context, g opGuard) context.Context {
	return context.WithValue(ctx, opGuardKey{}, g)
}

func guardFrom(ctx context.Context) (opGuard, bool) {
	g, ok := ctx.Value(opGuardKey{}).(opGuard)
	return g, ok
}

// installGuard: Entscheidung aus dem Stand von jetzt (nicht vom letzten Takt).
func (d *daemon) installGuard(job string, term uint64, op string) (ok, retry bool, reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.configured || d.removed || d.net == nil {
		return false, false, "Ausfallschutz nicht (mehr) eingerichtet"
	}
	if d.unsaved {
		return false, false, "der Zustand dieses Servers ist nicht gespeichert"
	}
	partner, _ := d.peerIDsLocked()
	pv := d.net.peers(d.settingsLocked().Tick)[partner]
	return ha.InstallAllowed(ha.GuardObs{
		Job: d.up.job, JobID: job, Op: op, Term: term,
		Self: d.node.ID, SelfRole: d.p.Role, SelfTerm: d.p.Term,
		Partner:     ha.PeerObs{ID: partner, Seen: pv.seen(), Role: ha.Role(pv.Last.Role), Term: pv.Last.Term},
		PartnerLead: pv.Last.UpLead,
	})
}

type guardReply struct {
	Allowed bool   `json:"allowed"`
	Retry   bool   `json:"retry"`
	Reason  string `json:"reason"`
}

func registerGuardRoute(mux *http.ServeMux, d *daemon) {
	mux.HandleFunc("GET /v1/update/guard", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		term, err := strconv.ParseUint(q.Get("term"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusOK, guardReply{Reason: "Amtszeit fehlt"})
			return
		}
		ok, retry, reason := d.installGuard(q.Get("job"), term, q.Get("op"))
		writeJSON(w, http.StatusOK, guardReply{Allowed: ok, Retry: retry, Reason: reason})
	})
}

// cmdGuard: „pdh-ha update guard --job J --term N --op install“. 0 = darf,
// guardExitRefused = nicht einspielen (auch wenn der Dienst nicht antwortet).
func cmdGuard(args []string, sock string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pdh-ha update guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	job := fs.String("job", "", "Kennung des Auftrags")
	term := fs.String("term", "", "Amtszeit beim Beginn des Laufs")
	op := fs.String("op", "", "Schritt des Laufs")
	if fs.Parse(args) != nil {
		return 2
	}
	path := "/v1/update/guard?" + url.Values{"job": {*job}, "term": {*term}, "op": {*op}}.Encode()
	deadline := time.Now().Add(guardWait)
	for {
		var res guardReply
		err := apiDoT(sock, 10*time.Second, http.MethodGet, path, nil, &res)
		switch {
		case err != nil:
			res = guardReply{Retry: true, Reason: "pdh-ha antwortet nicht: " + err.Error()}
		case res.Allowed:
			return 0
		}
		if !res.Retry || !time.Now().Before(deadline) {
			fmt.Fprintln(stdout, res.Reason)
			return guardExitRefused
		}
		time.Sleep(guardRetry)
	}
}

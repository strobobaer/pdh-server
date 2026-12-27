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

// restartHoldMax: So lange übernimmt dieser Server nach der Freigabe eines
// Neustarts höchstens nicht; das Skript löst die Sperre nach dem Neustart.
const restartHoldMax = 60 * time.Second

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
	return d.installGuardLocked(job, term, op)
}

// restartGuard: wie installGuard, unmittelbar vor einem Neustart. Die Freigabe
// und die Sperre gegen eine Übernahme fallen unter derselben Sperre wie der Takt.
func (d *daemon) restartGuard(job string, term uint64, op string) (ok, retry bool, reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ok, retry, reason = d.installGuardLocked(job, term, op)
	if !ok || d.p.Role != ha.Passive {
		return ok, retry, reason
	}
	// Eine offene Stimmbitte zählt nicht: Sie bleibt nach kurzer Abwesenheit des Partners stehen, und solange
	// er aktiv zu sehen ist (oben geprüft), führt sie zu keiner Übernahme.
	if d.carry.HandoverPending != 0 {
		return false, true, "ein Rollenwechsel läuft"
	}
	d.restartHold = d.mono() + restartHoldMax
	return true, false, ""
}

func (d *daemon) restartRelease() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.restartHold = 0
}

func (d *daemon) installGuardLocked(job string, term uint64, op string) (ok, retry bool, reason string) {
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
		if q.Get("release") != "" {
			d.restartRelease()
			writeJSON(w, http.StatusOK, guardReply{Allowed: true})
			return
		}
		term, err := strconv.ParseUint(q.Get("term"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusOK, guardReply{Reason: "Amtszeit fehlt"})
			return
		}
		check := d.installGuard
		if q.Get("restart") != "" {
			check = d.restartGuard
		}
		ok, retry, reason := check(q.Get("job"), term, q.Get("op"))
		writeJSON(w, http.StatusOK, guardReply{Allowed: ok, Retry: retry, Reason: reason})
	})
}

// cmdGuard: „pdh-ha update guard --job J --term N --op install [--restart]“ bzw.
// „--release“ nach dem Neustart. 0 = darf,
// guardExitRefused = nicht einspielen (auch wenn der Dienst nicht antwortet).
func cmdGuard(args []string, sock string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pdh-ha update guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	job := fs.String("job", "", "Kennung des Auftrags")
	term := fs.String("term", "", "Amtszeit beim Beginn des Laufs")
	op := fs.String("op", "", "Schritt des Laufs")
	restart := fs.Bool("restart", false, "Freigabe eines Neustarts: hält die Übernahme kurz an")
	release := fs.Bool("release", false, "Neustart ist durch")
	if fs.Parse(args) != nil {
		return 2
	}
	if *release {
		// Ohne Antwort läuft die Sperre von selbst ab.
		_ = apiDoT(sock, 10*time.Second, http.MethodGet, "/v1/update/guard?release=1", nil, &guardReply{})
		return 0
	}
	q := url.Values{"job": {*job}, "term": {*term}, "op": {*op}}
	if *restart {
		q.Set("restart", "1")
	}
	path := "/v1/update/guard?" + q.Encode()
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

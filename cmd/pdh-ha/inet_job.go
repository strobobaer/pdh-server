package main

// Internetzugang im Verbund (Stammzertifikate und Proxy; Entwurf 2026-12-29-proxy-zertifikat, Abschnitt 6).
//
// pdh-ha am aktiven Server führt den Auftrag, denn PDH und Update-Agent starten dabei neu. Reihenfolge: erst der passive
// Server, dann dieser; bestätigt wird erst hier, dann dort. Geändert wird an jedem Server nur im Skript pdh-internet, das
// selbst prüft und einen eigenen Wecker hat. Fällt hier etwas aus, nimmt jeder Server Unbestätigtes selbst zurück.
//
// Der gewünschte Stand samt Kennwort liegt nur im Speicher. internet.json nennt Auftrag und Schritt, nie Angaben.
// Nichts davon hält eine Übernahme oder einen Rollentausch auf: Verliert dieser Server die Rolle, endet der Auftrag.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pdh/internal/ha"
	"pdh/internal/inet"
)

const (
	inetJobFile  = "internet.json"
	inetPeerPath = "/v1/internet/peer"

	inetPeerFrist = 1800 // Sekunden: Der andere Server wartet, bis hier angewendet und bestätigt ist
	inetSelfFrist = 300

	inetStepMax   = 20 * time.Minute // Anwenden an einem Server (das Skript endet nach 15 Minuten)
	inetSoftMax   = 3 * time.Minute  // so lange wird ein belegter Agent noch einmal gefragt
	inetGoneMax   = 3 * time.Minute  // anderer Server während des Anwendens nicht gesehen
	inetLateMax   = 40 * time.Minute // Bestätigen und Zurücknehmen nachholen; danach hat der Wecker drüben entschieden
	inetMaintMax  = 20 * time.Minute
	inetMaintRest = 30 * time.Second
	inetInfoMax   = 2 * time.Minute // älter = unbekannt
	inetCallLimit = 60 * time.Second
)

// Meldungen des Auftrags; die Seite übersetzt sie (internal/web/internet_texts.go).
const (
	inetMsgPeerNo      = "Am anderen Server nicht angewendet:"
	inetMsgSelfNo      = "An diesem Server nicht angewendet:"
	inetMsgBoth        = "Beide Server behalten den vorigen Stand."
	inetMsgPeerOld     = "Der andere Server hat noch eine ältere Version des PDH. Bitte zuerst dort das Update einspielen."
	inetMsgPeerGone    = "Der andere Server ist nicht erreichbar."
	inetMsgPeerLate    = "Der andere Server ist nicht rechtzeitig fertig geworden."
	inetMsgSelfLate    = "Dieser Server ist nicht rechtzeitig fertig geworden."
	inetMsgRestart     = "Der Ausfallschutz wurde neu gestartet."
	inetMsgCancel      = "Die Änderung wurde von Hand zurückgenommen."
	inetMsgRole        = "Die Rollen im Verbund haben gewechselt. Jeder Server nimmt eine unbestätigte Änderung von selbst zurück."
	inetMsgLater       = "An diesem Server gilt die Änderung. Am anderen Server fehlt sie noch und wird nachgeholt."
	inetMsgPeerBack    = "An diesem Server gilt die Änderung. Der andere Server hat sie zurückgenommen:"
	inetMsgSynced      = "Der andere Server hat jetzt denselben Stand."
	inetMsgNoCluster   = "Der Verbund ist gerade nicht bereit:"
	inetMsgBusy        = "Eine Änderung am Internetzugang läuft gerade – bitte kurz warten"
	inetMsgUpdate      = "Ein PDH-Update läuft – bitte danach erneut versuchen"
	inetMsgUnreadable  = "Die Angaben zum Internetzugang sind am Server nicht lesbar."
	inetMsgNotSaved    = "Der Auftrag ließ sich nicht speichern."
	inetMsgSame        = "Beide Server haben schon denselben Stand."
	inetMsgAgentGone   = "Der Update-Agent antwortet nicht."
	inetMsgNothingOpen = "Es wartet keine Änderung auf Bestätigung"
)

type inetJob struct {
	inet.Job
	Term      uint64    `json:"term"`
	Docker    bool      `json:"docker"`
	Nextcloud string    `json:"nextcloud,omitempty"`
	StepAt    time.Time `json:"step_at"`              // Beginn des Schritts
	Sent      bool      `json:"sent,omitempty"`       // Auftrag des Schritts ist angenommen
	Cancel    bool      `json:"cancel,omitempty"`     // von Hand abgebrochen
	PeerNote  time.Time `json:"peer_note,omitzero"`   // letzte Ablehnung vor dem Auftrag, je Server nach dessen Uhr
	SelfNote  time.Time `json:"self_note,omitzero"`   //
	PeerGone  time.Time `json:"peer_gone,omitzero"`   // seit wann nicht gesehen
	RetryAt   time.Time `json:"retry_at,omitzero"`    // nächster Aufruf
	PeerKnown bool      `json:"peer_known,omitempty"` // der andere Server hat den Auftrag gemeldet
}

// inetWatch: eine hier offene Änderung. Wird sie bestätigt und fehlt sie drüben, wird sie einmal nachgeholt.
type inetWatch struct {
	ID        string `json:"id"`
	Term      uint64 `json:"term"`
	By        string `json:"by,omitempty"`
	Docker    bool   `json:"docker,omitempty"`
	Nextcloud string `json:"nextcloud,omitempty"`
}

type inetBook struct {
	Job    *inetJob   `json:"job,omitempty"`
	Watch  *inetWatch `json:"watch,omitempty"`
	Maint  uint64     `json:"maint,omitempty"`   // Stand der Wartung, die der Auftrag eingeschaltet hat
	NCTerm uint64     `json:"nc_term,omitempty"` // Amtszeit, in der Nextcloud hier abgeglichen wurde
}

type inetRun struct {
	mu     sync.Mutex // schützt book und bundle, nie während eines Aufrufs gehalten
	book   *inetBook
	bundle *inet.Bundle // zum offenen Auftrag
	kick   chan struct{}
	own    atomic.Pointer[inet.NodeInfo]
	busy   atomic.Bool // Auftrag oder Änderung hier offen (für das Update, ohne mu)

	// nur in der Schleife
	restAt  time.Time
	ncAt    time.Time
	crashAt time.Time
}

func newInetRun() *inetRun { return &inetRun{kick: make(chan struct{}, 1)} }

func (r *inetRun) poke() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

func (d *daemon) inetBookLocked() (*inetBook, error) {
	if d.inet.book != nil {
		return d.inet.book, nil
	}
	b := &inetBook{}
	if err := d.st.readJSON(d.st.statePath(inetJobFile), b); err != nil && !errors.Is(err, os.ErrNotExist) {
		// Unlesbar: Den Stand kennt das Skript an jedem Server selbst; der Auftrag gilt als verloren
		d.event("warn", "Internetzugang: Der Auftrag im Verbund ist nicht lesbar und wird verworfen")
		b = &inetBook{}
	}
	d.inet.book = b
	return b, nil
}

// inetEdit ändert die Ablage; scheitert das Speichern, gilt die Änderung nicht.
func (d *daemon) inetEdit(fn func(*inetBook) error) error {
	d.inet.mu.Lock()
	defer d.inet.mu.Unlock()
	b, err := d.inetBookLocked()
	if err != nil {
		return err
	}
	cp := *b
	if b.Job != nil {
		j := *b.Job
		cp.Job = &j
	}
	if err := fn(&cp); err != nil {
		return err
	}
	raw, err := json.Marshal(cp)
	if err == nil {
		err = writeFileAtomic(d.st.statePath(inetJobFile), raw, 0o600)
	}
	if err != nil {
		return errors.New(inetMsgNotSaved)
	}
	d.inet.book = &cp
	if !cp.Job.open() {
		d.inet.bundle = nil // samt Kennwort
	}
	return nil
}

func (j *inetJob) open() bool { return j != nil && j.Job.Open() }

func (d *daemon) inetSnapshot() (inetBook, *inet.Bundle) {
	d.inet.mu.Lock()
	defer d.inet.mu.Unlock()
	b, _ := d.inetBookLocked()
	cp := *b
	if b.Job != nil {
		j := *b.Job
		cp.Job = &j
	}
	return cp, d.inet.bundle
}

// inetStepTo: Schritt wechseln, nur wenn der Auftrag noch derselbe ist.
func (d *daemon) inetStepTo(id, phase, msg string, more ...func(*inetBook)) {
	ended := false
	var j inetJob
	err := d.inetEdit(func(b *inetBook) error {
		if !b.Job.open() || b.Job.ID != id {
			return nil
		}
		now := d.wall()
		b.Job.Phase, b.Job.StepAt, b.Job.Changed = phase, now, now
		b.Job.Sent, b.Job.RetryAt = false, time.Time{}
		if msg != "" {
			b.Job.Msg = cutRunes(oneLine(msg), 700)
		}
		for _, f := range more {
			f(b)
		}
		ended, j = !b.Job.open(), *b.Job
		return nil
	})
	if err != nil {
		log.Printf("internetzugang: Auftrag %s: %v", id, err)
	}
	if ended {
		kind := "info"
		if j.Phase == inet.JobFailed {
			kind = "warn"
		}
		d.event(kind, "Internetzugang im Verbund: "+firstText(j.Msg, "an beiden Servern übernommen")+byText(j.By))
	}
	d.inet.poke()
}

func firstText(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func (d *daemon) inetJobEdit(id string, fn func(*inetJob)) {
	_ = d.inetEdit(func(b *inetBook) error {
		if b.Job.open() && b.Job.ID == id {
			fn(b.Job)
		}
		return nil
	})
}

// ── Stand der Server ────────────────────────────────────────

func (d *daemon) freshInet() *inet.NodeInfo {
	n := d.inet.own.Load()
	if n == nil || time.Since(n.At) > inetInfoMax {
		return nil
	}
	cp := *n
	cp.Age = max(time.Since(n.At).Seconds(), 0)
	return &cp
}

func (d *daemon) inetPeer(id string) *inet.NodeInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	v := d.views[id]
	if !v.seen() || v.Last.T != "hb" {
		return nil
	}
	return v.Last.Inet
}

// inetOpenLocked: Eine Änderung am Internetzugang ist offen, hier oder am anderen Server. Solange startet kein Update:
// Beide starten dieselben Dienste neu.
func (d *daemon) inetOpenLocked(partner string) bool {
	if d.inet.busy.Load() {
		return true
	}
	v := d.views[partner]
	return v.seen() && v.Last.Inet != nil && v.Last.Inet.Now.Open()
}

// ── Aufträge annehmen ───────────────────────────────────────

type inetJobReq struct {
	ID        string      `json:"id"`
	Action    string      `json:"action"`
	By        string      `json:"by"`
	Docker    bool        `json:"docker"`
	Nextcloud string      `json:"nextcloud"`
	Bundle    inet.Bundle `json:"bundle"`
}

// inetReady: Darf jetzt ein Auftrag beginnen? Ohne den anderen Server nie: Sonst liefen beide auseinander.
func (d *daemon) inetReady() (term uint64, peer clusterNode, info *inet.NodeInfo, err error) {
	term, peer, seen, err := d.sshActive()
	if err != nil {
		return 0, peer, nil, fmt.Errorf("%s %w", inetMsgNoCluster, err)
	}
	if !seen {
		return 0, peer, nil, errors.New(inetMsgPeerGone)
	}
	if d.updateOpen() {
		return 0, peer, nil, errors.New(inetMsgUpdate)
	}
	if info = d.inetPeer(peer.ID); info == nil {
		return 0, peer, nil, errors.New(inetMsgPeerOld)
	}
	own := d.inetRead()
	if info.Now.Open() || own.Now.Open() {
		return 0, peer, nil, errors.New(inetMsgBusy)
	}
	return term, peer, info, nil
}

func (d *daemon) inetRead() *inet.NodeInfo {
	n := inet.ReadNode(d.inetRoot, time.Now())
	d.inet.own.Store(n)
	return n
}

func (d *daemon) inetStart(req inetJobReq, sync, auto bool) error {
	term, _, info, err := d.inetReady()
	if err != nil {
		return err
	}
	now := d.wall()
	j := &inetJob{Term: term, Docker: req.Docker, Nextcloud: req.Nextcloud, StepAt: now}
	j.Job = inet.Job{ID: req.ID, By: cutRunes(oneLine(req.By), 80), Action: req.Action, Sync: sync, Auto: auto, Phase: inet.JobPeer, Started: now, Changed: now}
	if info.Now != nil {
		j.PeerNote = info.Now.NoteAt
	}
	if own := d.inet.own.Load(); own != nil && own.Now != nil {
		j.SelfNote = own.Now.NoteAt
	}
	bundle := req.Bundle
	err = d.inetEdit(func(b *inetBook) error {
		if b.Job.open() {
			return errors.New(inetMsgBusy)
		}
		b.Job, b.Watch = j, nil
		return nil
	})
	if err != nil {
		return err
	}
	d.inet.mu.Lock()
	if d.inet.book.Job.ID == j.ID {
		d.inet.bundle = &bundle
	}
	d.inet.mu.Unlock()
	d.inet.busy.Store(true)
	text := "Internetzugang: Änderung im Verbund begonnen, zuerst am anderen Server"
	if sync {
		text = "Internetzugang: Der andere Server wird angeglichen"
	}
	d.event("info", text+byText(j.By))
	d.inet.poke()
	return nil
}

func inetNewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// inetSync: „Angleichen“ – der andere Server bekommt den Stand von diesem.
func (d *daemon) inetSync(by string, docker bool, nextcloud string, auto bool) error {
	b, err := inet.ReadBundle(d.inetRoot)
	if err != nil {
		return errors.New(inetMsgUnreadable)
	}
	_, _, info, err := d.inetReady()
	if err != nil {
		return err
	}
	if info.Key == b.Key() {
		return errors.New(inetMsgSame)
	}
	return d.inetStart(inetJobReq{ID: inetNewID(), Action: "sync", By: by, Docker: docker, Nextcloud: nextcloud, Bundle: b}, true, auto)
}

// inetCancel: vor dem Anwenden an diesem Server abbrechen. Danach nimmt der Agent zurück, und der Auftrag folgt ihm.
func (d *daemon) inetCancel(id string) error {
	err := d.inetEdit(func(b *inetBook) error {
		if !b.Job.open() || b.Job.ID != id || b.Job.Phase == inet.JobConfirm {
			return errors.New(inetMsgNothingOpen)
		}
		b.Job.Cancel = true
		return nil
	})
	d.inet.poke()
	return err
}

// ── Ablauf ──────────────────────────────────────────────────

func (d *daemon) inetLoop(ctx context.Context) {
	for {
		wait := 5 * time.Second
		if d.inet.busy.Load() {
			wait = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-d.inet.kick:
		case <-time.After(wait):
		}
		d.inetTickSafe(ctx)
	}
}

func (d *daemon) inetTickSafe(ctx context.Context) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("internetzugang: abgebrochen: %v", p)
			if time.Since(d.inet.crashAt) > time.Hour {
				d.inet.crashAt = time.Now()
				d.event("alarm", "Internetzugang im Verbund unerwartet abgebrochen, das PDH versucht es wieder (Einzelheiten im Dienstprotokoll)")
			}
		}
	}()
	d.inetTick(ctx)
}

func (d *daemon) inetTick(ctx context.Context) {
	d.mu.Lock()
	node := d.configured && d.node.Kind == "node"
	d.mu.Unlock()
	if !node {
		d.inet.own.Store(nil)
		d.inet.busy.Store(false)
		return
	}
	own := d.inetRead()
	b, bundle := d.inetSnapshot()
	d.inet.busy.Store(b.Job.open() || own.Now.Open())
	term, peer, seen, err := d.sshActive()
	d.inetMaint(own, b, err == nil)
	if err != nil || b.Job.open() && b.Job.Term != term {
		if b.Job.open() {
			d.mu.Lock()
			unsure := d.booting // nach einem Neustart steht die Rolle erst mit dem ersten Takt fest
			d.mu.Unlock()
			if !unsure {
				d.inetStepTo(b.Job.ID, inet.JobFailed, inetMsgRole)
			}
		}
		return
	}
	var pi *inet.NodeInfo
	if seen {
		pi = d.inetPeer(peer.ID)
	}
	if b.Job.open() {
		d.inetStep(ctx, *b.Job, bundle, peer, own, pi)
		return
	}
	d.inetNextcloud(ctx, own, b, term)
	d.inetCatchUp(own, pi, b, term)
}

// inetStep: ein Schritt des Auftrags. own und pi sind die gemeldeten Stände; pi = nil: der andere Server ist nicht zu sehen.
func (d *daemon) inetStep(ctx context.Context, j inetJob, bundle *inet.Bundle, peer clusterNode, own, pi *inet.NodeInfo) {
	now := d.wall()
	took := now.Sub(j.StepAt)
	if pi == nil && j.PeerGone.IsZero() {
		d.inetJobEdit(j.ID, func(j *inetJob) { j.PeerGone = now })
	} else if pi != nil && !j.PeerGone.IsZero() {
		d.inetJobEdit(j.ID, func(j *inetJob) { j.PeerGone = time.Time{} })
	}
	gone := time.Duration(0)
	if pi == nil && !j.PeerGone.IsZero() {
		gone = now.Sub(j.PeerGone)
	}
	theirs := pi != nil && pi.Now.Is(j.ID)
	if theirs && !j.PeerKnown {
		d.inetJobEdit(j.ID, func(j *inetJob) { j.PeerKnown = true })
	}
	back := func(msg string) { d.inetStepTo(j.ID, inet.JobBack, msg) }
	switch j.Phase {
	case inet.JobPeer:
		switch {
		case j.Cancel:
			back(inetMsgCancel)
		case bundle == nil && !j.Sent:
			back(inetMsgRestart + " " + inetMsgBoth)
		case !j.Sent:
			if now.Before(j.RetryAt) {
				return
			}
			res, err := d.inetPeerCall(ctx, peer, inetPeerReq{Term: j.Term, Op: "apply", Apply: d.inetApplyReq(j, *bundle, inetPeerFrist)})
			switch {
			case err != nil && errors.Is(err, errInetOld):
				d.inetStepTo(j.ID, inet.JobFailed, inetMsgPeerOld)
			case (err != nil || res.Soft) && took < inetSoftMax:
				d.inetJobEdit(j.ID, func(j *inetJob) { j.RetryAt = now.Add(10 * time.Second) })
			case err != nil:
				back(inetMsgPeerGone + " " + inetMsgBoth) // vielleicht kam der Auftrag doch an
			case res.Err != "":
				d.inetStepTo(j.ID, inet.JobFailed, inetMsgPeerNo+" "+res.Err)
			default:
				d.inetJobEdit(j.ID, func(j *inetJob) { j.Sent = true })
			}
		case theirs && pi.Now.Phase == "wait":
			if j.Sync {
				d.inetStepTo(j.ID, inet.JobConfirm, "")
			} else {
				d.inetStepTo(j.ID, inet.JobSelf, "")
			}
		case theirs && pi.Now.Phase == "restored":
			d.inetStepTo(j.ID, inet.JobFailed, inetPeerFail(j, pi.Now.Msg))
		case theirs && pi.Now.Phase == "restore_failed":
			back(inetPeerFail(j, pi.Now.Msg))
		case !theirs && pi != nil && pi.Now != nil && pi.Now.Note != "" && !pi.Now.NoteAt.Equal(j.PeerNote):
			d.inetStepTo(j.ID, inet.JobFailed, inetPeerFail(j, pi.Now.Note))
		case gone > inetGoneMax:
			back(inetMsgPeerGone + " " + inetMsgBoth)
		case took > inetStepMax:
			back(inetMsgPeerLate + " " + inetMsgBoth)
		}
	case inet.JobSelf:
		mine := own.Now.Is(j.ID)
		switch {
		case mine && own.Now.Phase == "wait" && j.Cancel:
			back(inetMsgCancel)
		case mine && own.Now.Phase == "wait":
			d.inetStepTo(j.ID, inet.JobWait, "")
		case mine && own.Now.Phase == "confirmed":
			d.inetStepTo(j.ID, inet.JobConfirm, "")
		case mine && (own.Now.Phase == "restored" || own.Now.Phase == "restore_failed"):
			back(inetMsgSelfNo + " " + own.Now.Msg)
		case mine: // applying
			if took > inetStepMax {
				back(inetMsgSelfLate)
			}
		case own.Now != nil && own.Now.Note != "" && !own.Now.NoteAt.Equal(j.SelfNote):
			back(inetMsgSelfNo + " " + own.Now.Note)
		case j.Sent:
			if took > inetSoftMax { // angenommen, aber das Skript hat nie begonnen
				back(inetMsgSelfLate)
			}
		case j.Cancel:
			back(inetMsgCancel)
		case bundle == nil:
			back(inetMsgRestart + " " + inetMsgBoth)
		case !theirs || pi.Now.Phase != "wait":
			if took > 30*time.Second || theirs {
				back(inetMsgPeerGone + " " + inetMsgBoth)
			}
		case now.Before(j.RetryAt):
		default:
			soft, err := d.inetAgent(ctx, "/v1/internet/node/apply", d.inetApplyReq(j, *bundle, inetSelfFrist), nil)
			switch {
			case err == nil:
				d.inetJobEdit(j.ID, func(j *inetJob) { j.Sent = true })
			case soft && took < inetSoftMax:
				d.inetJobEdit(j.ID, func(j *inetJob) { j.RetryAt = now.Add(10 * time.Second) })
			default:
				back(inetMsgSelfNo + " " + err.Error())
			}
		}
	case inet.JobWait:
		switch {
		case own.Now.Is(j.ID) && own.Now.Phase == "wait":
		case own.Now.Is(j.ID) && own.Now.Phase == "confirmed":
			d.inetStepTo(j.ID, inet.JobConfirm, "")
		case own.Now.Is(j.ID) && own.Now.Msg != "":
			back(own.Now.Msg)
		default:
			back(inetMsgCancel)
		}
	case inet.JobConfirm:
		later := func() {
			if j.Sync {
				d.inetStepTo(j.ID, inet.JobFailed, inetMsgPeerGone)
				return
			}
			d.inetStepTo(j.ID, inet.JobDone, inetMsgLater, func(b *inetBook) {
				b.Watch = &inetWatch{ID: j.ID, Term: j.Term, By: j.By, Docker: j.Docker, Nextcloud: j.Nextcloud}
			})
		}
		switch {
		case theirs && pi.Now.Phase == "confirmed":
			msg := ""
			if j.Sync {
				msg = inetMsgSynced
			}
			d.inetStepTo(j.ID, inet.JobDone, msg)
		case theirs && pi.Now.Phase == "restored" && strings.HasPrefix(pi.Now.Msg, inet.MsgTimeout):
			later()
		case theirs && pi.Now.Phase == "restored":
			d.inetStepTo(j.ID, inet.JobFailed, firstText(map[bool]string{true: inetMsgPeerNo}[j.Sync], inetMsgPeerBack)+" "+pi.Now.Msg)
		case theirs && pi.Now.Phase == "wait" && !now.Before(j.RetryAt):
			d.inetJobEdit(j.ID, func(j *inetJob) { j.RetryAt = now.Add(10 * time.Second) })
			if _, err := d.inetPeerCall(ctx, peer, inetPeerReq{Term: j.Term, Op: "confirm", ID: j.ID, By: j.By}); err != nil {
				log.Printf("internetzugang: Bestätigen am anderen Server: %v", err)
			}
		case pi != nil && !theirs && took > time.Minute: // dort steht inzwischen etwas anderes
			later()
		case took > inetLateMax:
			later()
		}
	case inet.JobBack:
		switch {
		case own.Now.Is(j.ID) && own.Now.Open(): // das Skript hier ist noch dabei
			if j.Cancel && own.Now.Phase == "wait" && !now.Before(j.RetryAt) {
				d.inetJobEdit(j.ID, func(j *inetJob) { j.RetryAt = now.Add(20 * time.Second) })
				_, _ = d.inetAgent(ctx, "/v1/internet/node/revert", map[string]string{"id": j.ID, "by": j.By}, nil)
			}
		case theirs && (pi.Now.Phase == "wait" || pi.Now.Phase == "restore_failed"):
			if !now.Before(j.RetryAt) {
				d.inetJobEdit(j.ID, func(j *inetJob) { j.RetryAt = now.Add(20 * time.Second) })
				if _, err := d.inetPeerCall(ctx, peer, inetPeerReq{Term: j.Term, Op: "revert", ID: j.ID, By: j.By}); err != nil {
					log.Printf("internetzugang: Zurücknehmen am anderen Server: %v", err)
				}
			}
		case theirs && pi.Now.Open(): // applying
		case pi != nil && (theirs || took > 30*time.Second && !j.PeerKnown || took > 2*time.Minute):
			d.inetStepTo(j.ID, inet.JobFailed, "")
		}
		if took > inetLateMax {
			d.inetStepTo(j.ID, inet.JobFailed, "")
		}
	}
}

func inetPeerFail(j inetJob, msg string) string {
	s := inetMsgPeerNo + " " + msg
	if !j.Sync {
		s += " " + inetMsgBoth
	}
	return s
}

func (d *daemon) inetApplyReq(j inetJob, b inet.Bundle, frist int) *inet.NodeApply {
	return &inet.NodeApply{ID: j.ID, Action: j.Action, By: j.By, Docker: j.Docker, Nextcloud: j.Nextcloud, Frist: frist, Bundle: b}
}

// inetCatchUp: Eine hier offene Änderung merken; ist sie bestätigt und fehlt sie drüben, genau einmal nachholen. Alles andere
// zeigt nur die Seite: Was jemand am Server von Hand entfernt hat, kommt nicht von selbst zurück.
func (d *daemon) inetCatchUp(own, pi *inet.NodeInfo, b inetBook, term uint64) {
	w := b.Watch
	switch {
	case own.Now.Open():
		if w == nil || w.ID != own.Now.ID || w.Term != term {
			_ = d.inetEdit(func(b *inetBook) error {
				b.Watch = &inetWatch{ID: own.Now.ID, Term: term, By: own.Now.By, Docker: own.Now.Docker}
				return nil
			})
		}
	case w == nil:
	case w.Term != term || !own.Now.Is(w.ID) || own.Now.Phase != "confirmed" || own.Key == "":
		_ = d.inetEdit(func(b *inetBook) error { b.Watch = nil; return nil })
	case pi == nil || pi.Now.Open() || pi.Key == "": // warten, bis der andere Server wieder da und fertig ist
	case pi.Key == own.Key:
		_ = d.inetEdit(func(b *inetBook) error { b.Watch = nil; return nil })
	case d.updateOpen():
	default:
		err := d.inetSync(w.By, w.Docker, w.Nextcloud, true)
		_ = d.inetEdit(func(b *inetBook) error { b.Watch = nil; return nil })
		if err != nil {
			d.event("warn", "Internetzugang: Am anderen Server nicht nachgeholt: "+err.Error())
		}
	}
}

// inetNextcloud: Nach einer Übernahme gilt hier die gespiegelte Einstellung des anderen Servers. Das Skript gleicht sie
// einmal je Amtszeit ab.
func (d *daemon) inetNextcloud(ctx context.Context, own *inet.NodeInfo, b inetBook, term uint64) {
	now := d.wall()
	if b.NCTerm == term || own.Now == nil || own.Now.Phase == "" || own.Now.Open() || now.Before(d.inet.ncAt) {
		return
	}
	d.inet.ncAt = now.Add(time.Minute)
	if _, err := d.inetAgent(ctx, "/v1/internet/node/nextcloud", struct{}{}, nil); err != nil {
		return
	}
	_ = d.inetEdit(func(b *inetBook) error { b.NCTerm = term; return nil })
}

// inetMaint: Wartung, solange das PDH am aktiven Server deswegen neu startet; sonst löste der Neustart eine Übernahme aus.
// Ausgeschaltet wird nur die eigene, auch nach einem Rollentausch. Eine schon eingeschaltete bleibt, wie sie ist.
func (d *daemon) inetMaint(own *inet.NodeInfo, b inetBook, active bool) {
	now, need := d.wall(), false
	if active {
		since := time.Time{}
		if c := own.Now; c != nil {
			since = c.Started
			if !c.UndoAt.IsZero() {
				since = c.UndoAt
			}
			need = c.Phase == "applying" || c.Phase == "restore_failed"
			if c.Phase == "wait" {
				need, since = !c.Deadline.IsZero() && c.Deadline.Sub(now) < 20*time.Second, now
			}
		}
		if b.Job.open() && b.Job.Phase == inet.JobSelf {
			need, since = true, b.Job.StepAt
		}
		need = need && now.Sub(since) < inetMaintMax
	}
	if need {
		d.inet.restAt = time.Time{}
		if b.Maint != 0 {
			return
		}
		d.mu.Lock()
		on := d.p.Maint
		d.mu.Unlock()
		if on || d.setMaintenance(true) != nil {
			return
		}
		d.mu.Lock()
		seq := d.p.MaintSeq
		d.mu.Unlock()
		d.event("info", "Wartung nur für die Änderung am Internetzugang, sie endet von selbst")
		_ = d.inetEdit(func(b *inetBook) error { b.Maint = seq; return nil })
		return
	}
	if b.Maint == 0 {
		return
	}
	if d.inet.restAt.IsZero() { // das PDH braucht nach dem Neustart noch etwas
		d.inet.restAt = now
	}
	if now.Sub(d.inet.restAt) < inetMaintRest {
		return
	}
	d.mu.Lock()
	mine := d.p.Maint && d.p.MaintSeq == b.Maint
	d.mu.Unlock()
	if mine {
		if err := d.setMaintenance(false); err != nil {
			return
		}
	}
	_ = d.inetEdit(func(b *inetBook) error { b.Maint = 0; return nil })
}

// ── Aufrufe ─────────────────────────────────────────────────

// inetAgentCall ruft den Update-Agenten dieses Servers. soft: Er ist gerade belegt, später noch einmal.
func inetAgentCall(ctx context.Context, path string, in, out any) (soft bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, inetCallLimit-5*time.Second)
	defer cancel()
	base := strings.TrimRight(firstText(pdhEnv("PDH_UPDATE_AGENT_URL"), "http://127.0.0.1:8091"), "/")
	token := pdhEnv("PDH_UPDATE_AGENT_TOKEN")
	body, err := json.Marshal(in)
	if err != nil || token == "" {
		return false, errors.New(inetMsgAgentGone)
	}
	code, b, err := (&httpAgent{client: &http.Client{Timeout: inetCallLimit}}).do(ctx, http.MethodPost, base+path, token, body)
	if err != nil {
		return true, errors.New(inetMsgAgentGone)
	}
	var e struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(b, &e)
	if code/100 != 2 || !e.OK {
		if e.Error == "" {
			e.Error = fmt.Sprintf("%s (HTTP %d)", inetMsgAgentGone, code)
		}
		return code == http.StatusLocked || code >= 502, errors.New(cutRunes(oneLine(e.Error), 400))
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return false, errors.New(inetMsgAgentGone)
	}
	return false, nil
}

type inetPeerReq struct {
	Term  uint64          `json:"term"`
	Op    string          `json:"op"` // apply, confirm, revert oder probe
	ID    string          `json:"id,omitempty"`
	By    string          `json:"by,omitempty"`
	Apply *inet.NodeApply `json:"apply,omitempty"`
	Ask   *inet.ProbeAsk  `json:"ask,omitempty"`
}

type inetPeerResp struct {
	Err     string        `json:"err,omitempty"`
	Soft    bool          `json:"soft,omitempty"`
	Results []inet.Result `json:"results,omitempty"`
}

var errInetOld = errors.New(inetMsgPeerOld)

func (d *daemon) inetPeerCall(ctx context.Context, peer clusterNode, req inetPeerReq) (res inetPeerResp, err error) {
	ctx, cancel := context.WithTimeout(ctx, inetCallLimit)
	defer cancel()
	if err = d.inetPeerFn(ctx, peer, inetPeerPath, req, &res); err != nil && strings.Contains(err.Error(), "404") {
		err = errInetOld
	}
	return res, err
}

// inetPeerHTTP: POST /v1/internet/peer – nur vom aktiven Server des Verbunds, nur am passiven.
func (d *daemon) inetPeerHTTP(w http.ResponseWriter, r *http.Request) {
	id, err := d.probeCaller(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	var req inetPeerReq
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, inet.MaxBundle)).Decode(&req) != nil {
		http.Error(w, "Ungültige Anfrage", http.StatusBadRequest)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(inetCallLimit + 5*time.Second)) // eine Prüfung dauert bis 45 s
	writeJSON(w, http.StatusOK, d.inetTake(context.WithoutCancel(r.Context()), id, req))
}

func (d *daemon) inetTake(ctx context.Context, from string, req inetPeerReq) (res inetPeerResp) {
	if err := d.sshMayTake(from, req.Term); err != nil {
		return inetPeerResp{Err: err.Error(), Soft: true}
	}
	fail := func(soft bool, err error) inetPeerResp {
		if err != nil {
			return inetPeerResp{Err: err.Error(), Soft: soft}
		}
		return inetPeerResp{}
	}
	defer d.inet.poke()
	switch {
	case req.Op == "apply" && req.Apply != nil:
		if d.updateOpen() {
			return inetPeerResp{Err: inetMsgUpdate, Soft: true}
		}
		if own := d.inetRead(); own.Now.Is(req.Apply.ID) {
			return inetPeerResp{} // schon angenommen, die Antwort ging verloren
		}
		return fail(d.inetAgent(ctx, "/v1/internet/node/apply", req.Apply, nil))
	case req.Op == "confirm" || req.Op == "revert":
		return fail(d.inetAgent(ctx, "/v1/internet/node/"+req.Op, map[string]string{"id": req.ID, "by": req.By}, nil))
	case req.Op == "probe" && req.Ask != nil:
		var out struct {
			Results []inet.Result `json:"results"`
		}
		res = fail(d.inetAgent(ctx, "/v1/internet/node/probe", req.Ask, &out))
		res.Results = out.Results
		return res
	}
	return inetPeerResp{Err: "Ungültige Anfrage"}
}

// ── Socket ──────────────────────────────────────────────────

func (d *daemon) inetView() inet.ClusterView {
	b, _ := d.inetSnapshot()
	v := inet.ClusterView{Self: d.freshInet()}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.configured || d.modeLocked() == ha.Single {
		return v
	}
	v.SelfID, v.PeerID, v.Active = d.node.ID, d.partnerLocked(), d.p.Role == ha.Active && !d.booting && !d.unsaved
	_, v.Witness = d.peerIDsLocked()
	if pv := d.views[v.PeerID]; pv.seen() && pv.Last.T == "hb" {
		v.PeerSeen, v.Peer = true, pv.Last.Inet
	}
	if b.Job != nil && v.Active {
		j := b.Job.Job
		v.Job = &j
	}
	return v
}

func registerInetRoutes(mux *http.ServeMux, d *daemon) {
	big := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, inet.MaxBundle)).Decode(v) != nil {
			apiFail(w, errors.New("Anfrage ist unlesbar"))
			return false
		}
		return true
	}
	done := func(w http.ResponseWriter, err error) {
		if err != nil {
			writeJSON(w, http.StatusConflict, apiErr{Error: err.Error()})
			return
		}
		apiOK(w)
	}
	mux.HandleFunc("GET /v1/internet", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, d.inetView()) })
	mux.HandleFunc("POST /v1/internet/job", func(w http.ResponseWriter, r *http.Request) {
		var req inetJobReq
		if !big(w, r, &req) {
			return
		}
		if len(req.ID) != 32 || req.Action == "" {
			apiFail(w, errors.New("Anfrage ist unlesbar"))
			return
		}
		done(w, d.inetStart(req, false, false))
	})
	mux.HandleFunc("POST /v1/internet/sync", func(w http.ResponseWriter, r *http.Request) {
		var req inetJobReq
		if big(w, r, &req) {
			done(w, d.inetSync(req.By, req.Docker, req.Nextcloud, false))
		}
	})
	mux.HandleFunc("POST /v1/internet/cancel", func(w http.ResponseWriter, r *http.Request) {
		var req inetJobReq
		if big(w, r, &req) {
			done(w, d.inetCancel(req.ID))
		}
	})
	mux.HandleFunc("POST /v1/internet/probe", func(w http.ResponseWriter, r *http.Request) {
		var ask inet.ProbeAsk
		if !big(w, r, &ask) {
			return
		}
		term, peer, seen, err := d.sshActive()
		p := inet.PeerProbe{ID: peer.ID}
		switch {
		case err != nil:
			p.Err = inetMsgNoCluster + " " + err.Error()
		case !seen:
			p.Err = inetMsgPeerGone
		default:
			res, err := d.inetPeerCall(r.Context(), peer, inetPeerReq{Term: term, Op: "probe", Ask: &ask})
			p.Results, p.Err = res.Results, res.Err
			if errors.Is(err, errInetOld) {
				p.Err = inetMsgPeerOld
			} else if err != nil {
				p.Err = inetMsgPeerGone
			}
		}
		writeJSON(w, http.StatusOK, p)
	})
}

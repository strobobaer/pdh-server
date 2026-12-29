package main

// Schlüsselaufträge für den Partner (SSH im Verbund, Entwurf 2026-12-28, Abschnitt 5).
//
// Das PDH trägt am eigenen Server ein; pdh-ha merkt sich den Auftrag, überträgt ihn verschlüsselt an den Partner und
// holt Versäumtes nach. Die Liste liegt bewusst NICHT in der Datenbank: Wer die Datenbank ändern kann, dürfte sonst
// Schlüssel verteilen. Je Fingerabdruck gilt nur der neueste Auftrag (Amtszeit, dann laufende Nummer). „Entfernt“ bleibt
// als Merkzeichen stehen, damit ein nachgeholtes Eintragen ein späteres Entfernen nie rückgängig macht.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/sshnode"
	"pdh/internal/ha"
)

const (
	sshOrdersFile = "ssh_keys.json"
	sshOrdersMax  = 200
	sshSyncPath   = "/v1/ssh/keys/sync"
	sshSyncBody   = 512 << 10
	sshRetryOpen  = 30 * time.Second
	sshRetryIdle  = 10 * time.Minute
)

type sshOrder struct {
	FP     string    `json:"fp"`
	Want   string    `json:"want"`
	Public string    `json:"public,omitempty"` // nur zum Eintragen
	Label  string    `json:"label,omitempty"`
	Direct bool      `json:"direct,omitempty"`
	Term   uint64    `json:"term"`
	N      uint64    `json:"n"`
	By     string    `json:"by,omitempty"`
	At     time.Time `json:"at"`

	SelfDone bool      `json:"self_done,omitempty"`
	SelfErr  string    `json:"self_err,omitempty"`
	PeerDone bool      `json:"peer_done,omitempty"`
	PeerErr  string    `json:"peer_err,omitempty"`
	PeerHard bool      `json:"peer_hard,omitempty"` // der Partner hat geantwortet und abgelehnt: seltener wiederholen
	PeerAt   time.Time `json:"peer_at,omitzero"`
	PeerFree bool      `json:"peer_free,omitempty"` // verfallenes Eintragen: der Partner kennt kein offenes Entfernen dazu
}

// newer: a gilt vor b.
func (a sshOrder) newer(term, n uint64) bool { return a.Term > term || a.Term == term && a.N > n }
func (a sshOrder) same(b sshOrder) bool      { return a.FP == b.FP && a.Term == b.Term && a.N == b.N }

// sshBook: Inhalt von ssh_keys.json.
type sshBook struct {
	Cluster   string     `json:"cluster"`
	N         uint64     `json:"n"`
	FloorTerm uint64     `json:"floor_term,omitempty"` // bis hierher wurden Merkzeichen gelöscht:
	FloorN    uint64     `json:"floor_n,omitempty"`    // ältere Aufträge zum Eintragen gelten nicht mehr
	Orders    []sshOrder `json:"orders"`
}

func (b *sshBook) find(fp string) *sshOrder {
	for i := range b.Orders {
		if b.Orders[i].FP == fp {
			return &b.Orders[i]
		}
	}
	return nil
}

// errSSHFull: Die Liste ist voll mit Offenem.
var errSSHFull = errors.New("Die Liste der Schlüsselaufträge ist voll mit offenen Aufträgen – bitte zuerst den anderen Server wieder erreichbar machen")

// settled: an beiden Servern erledigt, oder ein Eintragen aus einer früheren Amtszeit (wird nie nachgeholt), zu dem der
// Partner kein älteres Entfernen mehr offen hat – sonst käme dieses nach dem Verdrängen wieder herein und nähme den Schlüssel weg.
func (a sshOrder) settled(term uint64) bool {
	return a.SelfDone && a.PeerDone || a.Want == sshnode.Present && a.Term < term && a.PeerFree
}

// put nimmt o auf. Ist die Liste voll, weicht der älteste erledigte Auftrag; Offenes wird nie verdrängt (ein vergessenes
// Entfernen ließe den Schlüssel gelten): Dann bleibt alles, wie es ist, und put meldet false.
func (b *sshBook) put(o sshOrder) bool {
	if c := b.find(o.FP); c != nil {
		*c = o
	} else {
		if len(b.Orders) >= sshOrdersMax {
			i := slices.IndexFunc(b.Orders, func(x sshOrder) bool { return x.settled(o.Term) })
			if i < 0 {
				return false
			}
			if old := b.Orders[i]; old.newer(b.FloorTerm, b.FloorN) {
				b.FloorTerm, b.FloorN = old.Term, old.N
			}
			b.Orders = slices.Delete(b.Orders, i, i+1)
		}
		b.Orders = append(b.Orders, o)
	}
	sort.SliceStable(b.Orders, func(i, j int) bool { return b.Orders[j].newer(b.Orders[i].Term, b.Orders[i].N) })
	return true
}

// sshOrders: Liste samt Ablage. mu schützt die Daten (nie während eines Aufrufs gehalten), run macht Läufe nacheinander.
type sshOrders struct {
	mu   sync.Mutex
	run  chan struct{} // Größe 1: Sperre mit Frist
	kick chan struct{}
	book *sshBook // nil = noch nicht gelesen

	crashAt time.Time // letzter gemeldeter Absturz (nur im Lauf)
}

func newSSHOrders() *sshOrders {
	return &sshOrders{run: make(chan struct{}, 1), kick: make(chan struct{}, 1)}
}

func (o *sshOrders) poke() {
	select {
	case o.kick <- struct{}{}:
	default:
	}
}

func (o *sshOrders) acquire(ctx context.Context) error {
	select {
	case o.run <- struct{}{}:
		return nil
	case <-ctx.Done():
		return errors.New("Ein anderer Schlüsselauftrag läuft noch")
	}
}
func (o *sshOrders) release() { <-o.run }

// sshBookLocked liest die Liste beim ersten Zugriff. Unlesbar = Fehler (nie mit leerer Liste weiterarbeiten: sonst
// fehlten die Merkzeichen für Entferntes).
func (d *daemon) sshBookLocked() (*sshBook, error) {
	cid := d.sshCluster()
	if b := d.ssh.book; b != nil && b.Cluster == cid {
		return b, nil
	}
	b := &sshBook{}
	if err := d.st.readJSON(d.st.statePath(sshOrdersFile), b); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("Die Liste der Schlüsselaufträge ist nicht lesbar")
	}
	if b.Cluster != cid {
		b = &sshBook{Cluster: cid}
	}
	d.ssh.book = b
	return b, nil
}

func (d *daemon) sshCluster() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cl.ClusterID
}

func (d *daemon) sshSaveLocked(b *sshBook) error {
	raw, err := json.Marshal(b)
	if err == nil {
		err = writeFileAtomic(d.st.statePath(sshOrdersFile), raw, 0o600)
	}
	if err != nil {
		return errors.New("Die Liste der Schlüsselaufträge konnte nicht gespeichert werden")
	}
	return nil
}

// sshEdit ändert die Liste und speichert; scheitert das Speichern, gilt die Änderung nicht.
func (d *daemon) sshEdit(fn func(*sshBook) error) error {
	d.ssh.mu.Lock()
	defer d.ssh.mu.Unlock()
	b, err := d.sshBookLocked()
	if err != nil {
		return err
	}
	cp := *b
	cp.Orders = slices.Clone(b.Orders)
	if err := fn(&cp); err != nil {
		return err
	}
	if err := d.sshSaveLocked(&cp); err != nil {
		return err
	}
	d.ssh.book = &cp
	return nil
}

func (d *daemon) sshSnapshot() (sshBook, error) {
	d.ssh.mu.Lock()
	defer d.ssh.mu.Unlock()
	b, err := d.sshBookLocked()
	if err != nil {
		return sshBook{}, err
	}
	cp := *b
	cp.Orders = slices.Clone(b.Orders)
	return cp, nil
}

// sshActive: dieser Server ist sicher aktiv; Amtszeit und Partner.
func (d *daemon) sshActive() (term uint64, peer clusterNode, seen bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.configured || d.node.Kind != "node" || d.modeLocked() == ha.Single {
		return 0, clusterNode{}, false, errors.New("Dieser Server gehört zu keinem Verbund")
	}
	if d.p.Role != ha.Active || d.booting || d.unsaved {
		return 0, clusterNode{}, false, errors.New("Nicht der aktive Server")
	}
	id := d.partnerLocked()
	peer, ok := d.clusterNodeLocked(id)
	if !ok {
		return 0, clusterNode{}, false, errors.New("Kein zweiter Server im Verbund")
	}
	v := d.views[id]
	return d.p.Term, peer, v.seen() && v.Last.T == "hb", nil
}

var sshLabelRe = regexp.MustCompile(`[^A-Za-z0-9@._-]`)

type sshOrderReq struct {
	Want        string `json:"want"`
	Public      string `json:"public"`
	Fingerprint string `json:"fingerprint"`
	Label       string `json:"label"`
	Direct      bool   `json:"direct"`
	By          string `json:"by"`
}

// sshOrderAdd legt einen Auftrag an (nur am aktiven Server; am eigenen Server trägt das PDH selbst ein). Ein Eintragen
// wartet auf einen laufenden Auftrag: Hatte der denselben Schlüssel gerade noch entfernt, steht er danach wieder da.
func (d *daemon) sshOrderAdd(ctx context.Context, req sshOrderReq) (sshOrder, error) {
	term, _, _, err := d.sshActive()
	if err != nil {
		return sshOrder{}, err
	}
	o := sshOrder{Want: req.Want, FP: req.Fingerprint, Direct: req.Direct, Term: term, At: d.wall(),
		Label: cutRunes(sshLabelRe.ReplaceAllString(strings.TrimSpace(req.Label), ""), 40), By: cutRunes(oneLine(req.By), 80)}
	switch req.Want {
	case sshnode.Present:
		line, fp, ok := sshnode.PublicFP(req.Public)
		if !ok {
			return o, errors.New("Das ist keine einzelne öffentliche Schlüsselzeile ohne Optionen")
		}
		o.Public, o.FP, o.SelfDone = line, fp, true
	case sshnode.Absent:
		if !sshnode.FPRe.MatchString(o.FP) {
			return o, errors.New("Ungültiger Fingerabdruck")
		}
		o.Direct = false
	default:
		return o, errors.New("Unbekannter Auftrag")
	}
	if o.Want == sshnode.Present {
		if err := d.ssh.acquire(ctx); err != nil {
			return o, err
		}
		defer d.ssh.release()
		if now, _, _, err := d.sshActive(); err != nil { // das Warten kann einen Rollentausch überdauern
			return o, err
		} else if now != term {
			return o, errors.New("Die Rolle im Verbund hat gerade gewechselt – bitte noch einmal eintragen")
		}
	}
	removed := false
	err = d.sshEdit(func(b *sshBook) error {
		c := b.find(o.FP)
		removed = c != nil && c.Want == sshnode.Absent
		b.N++
		o.N = b.N
		if !b.put(o) {
			return errSSHFull
		}
		return nil
	})
	if err == nil && removed && o.Want == sshnode.Present {
		if d.sshApply(ctx, o) != nil {
			err = errors.New("Der Schlüssel ist an diesem Server nicht bestätigt – bitte noch einmal eintragen")
		}
	}
	if err == nil {
		text := "SSH-Schlüssel wird am anderen Server eingetragen: "
		if o.Want == sshnode.Absent {
			text = "SSH-Schlüssel wird an beiden Servern entfernt: "
		}
		d.event("info", text+o.FP+byText(o.By))
	}
	return o, err
}

func byText(by string) string {
	if by == "" {
		return ""
	}
	return " (" + by + ")"
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s))
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ── Ausführen am eigenen Server ─────────────────────────────────────────────

// sshApply führt einen Auftrag über den Update-Agenten dieses Servers aus. Der Agent prüft die Zeile erneut und fasst
// nur Zeilen mit der PDH-Kennzeichnung an.
func (d *daemon) sshApply(ctx context.Context, o sshOrder) error {
	if o.Want == sshnode.Present {
		line, fp, ok := sshnode.PublicFP(o.Public)
		if !ok || fp != o.FP {
			return errors.New("Schlüssel und Fingerabdruck passen nicht zusammen")
		}
		var res struct {
			Already     bool   `json:"already"`
			Managed     bool   `json:"managed"`
			Restricted  bool   `json:"restricted"`
			Fingerprint string `json:"fingerprint"`
		}
		in := map[string]any{"public": line, "label": o.Label, "direct": o.Direct}
		if err := d.sshAgent(ctx, http.MethodPost, "/v1/ssh/key/adopt", in, &res); err != nil {
			return err
		}
		switch {
		case res.Fingerprint != o.FP:
			return errors.New("Der Update-Agent hat einen anderen Schlüssel bestätigt")
		case res.Already && !res.Managed:
			return errors.New("Der Schlüssel steht dort schon, aber nicht vom PDH eingetragen")
		case res.Already && res.Restricted == o.Direct:
			return errors.New("Der Schlüssel steht dort schon mit einer anderen Einschränkung")
		}
		return nil
	}
	if err := d.sshAgent(ctx, http.MethodPost, "/v1/ssh/key/remove", map[string]string{"fingerprint": o.FP}, nil); err != nil {
		return err
	}
	// Nachsehen: Eine Zeile ohne PDH-Kennzeichnung lässt der Agent stehen.
	var st agentSSHKeys
	if err := d.sshAgent(ctx, http.MethodGet, "/v1/ssh/key", nil, &st); err != nil {
		return err
	}
	if !st.Available {
		return errors.New("Schlüsselliste nicht lesbar: " + st.Reason)
	}
	for _, k := range st.Keys {
		if k.Fingerprint == o.FP {
			return errors.New("Der Schlüssel steht noch dort (nicht vom PDH eingetragen, bitte von Hand entfernen)")
		}
	}
	return nil
}

// sshRunSelf führt o hier aus und merkt das Ergebnis, falls o noch der neueste Auftrag ist.
func (d *daemon) sshRunSelf(ctx context.Context, o sshOrder) error {
	err := d.sshApply(ctx, o)
	serr := d.sshEdit(func(b *sshBook) error {
		if c := b.find(o.FP); c != nil && c.same(o) {
			c.SelfDone, c.SelfErr = err == nil, ""
			if err != nil {
				c.SelfErr = cutRunes(err.Error(), 200)
			}
		}
		return nil
	})
	if err == nil {
		text := "SSH-Schlüssel hier eingetragen: "
		if o.Want == sshnode.Absent {
			text = "SSH-Schlüssel hier entfernt (oder schon weg): "
		}
		d.event("info", text+o.FP+byText(o.By))
	}
	return errors.Join(err, serr)
}

// ── Übertragen an den Partner ───────────────────────────────────────────────

type sshSyncReq struct {
	Term   uint64     `json:"term"`
	Orders []sshOrder `json:"orders"`
}

type sshSyncResult struct {
	FP   string `json:"fp"`
	Term uint64 `json:"term"`
	N    uint64 `json:"n"`
	Done bool   `json:"done"`
	Err  string `json:"err,omitempty"`
}

type sshSyncResp struct {
	Results []sshSyncResult `json:"results"`
	Absent  []sshOrder      `json:"absent"` // Merkzeichen „entfernt“ des Partners
}

func sshClean(o sshOrder) sshOrder {
	o.PeerDone, o.PeerErr, o.PeerHard, o.PeerAt, o.PeerFree, o.SelfErr = false, "", false, time.Time{}, false, ""
	return o
}

// sshSyncHTTP: POST /v1/ssh/keys/sync – nur vom aktiven Server des Verbunds, nur am passiven.
func (d *daemon) sshSyncHTTP(w http.ResponseWriter, r *http.Request) {
	id, err := d.probeCaller(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	var req sshSyncReq
	if err := json.NewDecoder(io.LimitReader(r.Body, sshSyncBody)).Decode(&req); err != nil || len(req.Orders) > sshOrdersMax {
		http.Error(w, "Ungültige Anfrage", http.StatusBadRequest)
		return
	}
	resp, err := d.sshSyncTake(r.Context(), id, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// sshMayTake: Aufträge nur annehmen, solange dieser Server passiv ist und der Absender mit genau dieser Amtszeit als
// aktiv gesehen wird.
func (d *daemon) sshMayTake(from string, term uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	pv := d.views[from]
	switch {
	case d.p.Role != ha.Passive || d.booting || d.unsaved:
		return errors.New("Dieser Server ist nicht passiv")
	case !pv.seen() || pv.Last.T != "hb" || ha.Role(pv.Last.Role) != ha.Active:
		return errors.New("Der Absender ist nicht als aktiv gesehen")
	case term < d.p.Term || term != pv.Last.Term:
		return errors.New("Die Amtszeit stimmt nicht")
	}
	return nil
}

func (d *daemon) sshSyncTake(ctx context.Context, from string, req sshSyncReq) (sshSyncResp, error) {
	resp := sshSyncResp{Results: []sshSyncResult{}, Absent: []sshOrder{}}
	if err := d.ssh.acquire(ctx); err != nil {
		return resp, err
	}
	defer d.ssh.release()
	changed := false
	for _, o := range req.Orders {
		if err := d.sshMayTake(from, req.Term); err != nil { // vor jedem Auftrag: die Rolle kann wechseln
			return resp, err
		}
		res := sshSyncResult{FP: o.FP, Term: o.Term, N: o.N}
		done, ran, err := d.sshTakeOne(ctx, req.Term, o)
		changed = changed || ran
		res.Done = done && err == nil
		if err != nil {
			res.Err = cutRunes(err.Error(), 200)
		}
		resp.Results = append(resp.Results, res)
	}
	if err := d.sshMayTake(from, req.Term); err != nil {
		return resp, err
	}
	b, err := d.sshSnapshot()
	if err != nil {
		return resp, err
	}
	for _, o := range b.Orders {
		if o.Want == sshnode.Absent {
			x := sshClean(o)
			x.PeerDone = o.PeerDone // der Anfragende hat es selbst schon ausgeführt
			resp.Absent = append(resp.Absent, x)
		}
	}
	if changed {
		d.sshRefresh(ctx)
	}
	return resp, nil
}

// sshTakeOne: einen Auftrag des Partners prüfen, merken und ausführen. ran: der Agent wurde gerufen.
func (d *daemon) sshTakeOne(ctx context.Context, term uint64, o sshOrder) (done, ran bool, err error) {
	if !sshnode.FPRe.MatchString(o.FP) || o.Term > term || o.N == 0 {
		return false, false, errors.New("Ungültiger Auftrag")
	}
	switch o.Want {
	case sshnode.Absent:
		o.Public = ""
	case sshnode.Present:
		line, fp, ok := sshnode.PublicFP(o.Public)
		if !ok || fp != o.FP {
			return false, false, errors.New("Schlüssel und Fingerabdruck passen nicht zusammen")
		}
		if o.Term != term {
			return false, false, errors.New("Auftrag aus einer früheren Amtszeit")
		}
		o.Public = line
	default:
		return false, false, errors.New("Unbekannter Auftrag")
	}
	peerDone := o.SelfDone
	o = sshClean(o)
	o.SelfDone, o.PeerDone = false, peerDone
	o.Label, o.By = cutRunes(sshLabelRe.ReplaceAllString(o.Label, ""), 40), cutRunes(oneLine(o.By), 80)
	fresh := true
	err = d.sshEdit(func(b *sshBook) error {
		if o.Want == sshnode.Present && !o.newer(b.FloorTerm, b.FloorN) {
			return errors.New("Auftrag ist überholt")
		}
		if c := b.find(o.FP); c != nil {
			if c.newer(o.Term, o.N) {
				return errors.New("Auftrag ist überholt")
			}
			if c.same(o) {
				if c.Want != o.Want {
					return errors.New("Ungültiger Auftrag")
				}
				fresh = !c.SelfDone
				c.PeerDone = peerDone
				return nil
			}
		}
		if !b.put(o) {
			return errSSHFull
		}
		return nil
	})
	if err != nil {
		return false, false, err
	}
	if !fresh {
		return true, false, nil // schon erledigt: nie ein zweites Mal ausführen
	}
	return true, true, d.sshRunSelf(ctx, o)
}

// sshSync (aktiver Server): eigene offene Entfernungen ausführen, offene Aufträge an den Partner geben und dessen
// Merkzeichen übernehmen. Holt nur Entfernungen nach, die der Partner kennt – nie ein Eintragen.
func (d *daemon) sshSync(ctx context.Context) error {
	if err := d.ssh.acquire(ctx); err != nil {
		return err
	}
	defer d.ssh.release()
	term, peer, seen, err := d.sshActive()
	if err != nil {
		return err
	}
	b, err := d.sshSnapshot()
	if err != nil {
		return err
	}
	ran := d.sshRunAbsent(ctx, b)
	if !seen {
		d.sshPeerFail(b, term, "Der andere Server ist nicht erreichbar", false)
		if ran {
			d.sshRefresh(ctx)
		}
		return errors.New("Der andere Server ist nicht erreichbar")
	}
	if b, err = d.sshSnapshot(); err != nil {
		return err
	}
	req := sshSyncReq{Term: term, Orders: []sshOrder{}}
	for _, o := range b.Orders {
		if !o.PeerDone && (o.Want == sshnode.Absent || o.Term == term) {
			req.Orders = append(req.Orders, sshClean(o))
		}
	}
	var resp sshSyncResp
	if err := d.peerPostFn(ctx, peer, sshSyncPath, req, &resp); err != nil {
		msg := "Der andere Server hat den Auftrag nicht angenommen (vielleicht läuft dort noch eine ältere Version)"
		if strings.Contains(err.Error(), "nicht erreichbar") {
			msg = "Der andere Server ist nicht erreichbar"
		}
		d.sshPeerFail(b, term, msg, false)
		return errors.New(msg)
	}
	var take []sshOrder
	full := false
	err = d.sshEdit(func(b *sshBook) error {
		for _, r := range resp.Results {
			c := b.find(r.FP)
			if c == nil || c.Term != r.Term || c.N != r.N {
				continue
			}
			c.PeerDone, c.PeerErr, c.PeerHard, c.PeerAt = r.Done, cutRunes(oneLine(r.Err), 200), !r.Done, d.wall()
		}
		for i := range b.Orders {
			if c := &b.Orders[i]; c.Want == sshnode.Present && c.Term < term {
				c.PeerFree = !slices.ContainsFunc(resp.Absent, func(o sshOrder) bool { return o.FP == c.FP && !o.PeerDone })
			}
		}
		for _, o := range resp.Absent {
			if o.Want != sshnode.Absent || !sshnode.FPRe.MatchString(o.FP) || o.Term > term {
				continue
			}
			if o.PeerDone && !o.newer(b.FloorTerm, b.FloorN) { // hier erledigt und schon vergessen
				continue
			}
			if c := b.find(o.FP); c != nil && !o.newer(c.Term, c.N) {
				continue
			}
			o.PeerDone, o.SelfDone, o.Public = o.SelfDone, false, ""
			o.Label, o.By = cutRunes(sshLabelRe.ReplaceAllString(o.Label, ""), 40), cutRunes(oneLine(o.By), 80)
			b.N = max(b.N, o.N)
			if !b.put(o) {
				full = true // der Partner behält das Merkzeichen, der nächste Lauf versucht es wieder
				continue
			}
			take = append(take, o)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(take) > 0 {
		if b, err := d.sshSnapshot(); err == nil {
			ran = d.sshRunAbsent(ctx, b) || ran
		}
	}
	if ran {
		d.sshRefresh(ctx)
	}
	if full {
		return errSSHFull
	}
	return nil
}

// sshRunAbsent (unter d.ssh.run) führt offene Entfernungen aus b hier aus. Vor jeder wird nachgesehen, ob sie noch der
// neueste Auftrag zum Schlüssel ist: Ein Eintragen von inzwischen geht vor (es bucht unter derselben Sperre).
func (d *daemon) sshRunAbsent(ctx context.Context, b sshBook) (ran bool) {
	for _, o := range b.Orders {
		if o.Want != sshnode.Absent || o.SelfDone {
			continue
		}
		now, err := d.sshSnapshot()
		if err != nil {
			return ran
		}
		if c := now.find(o.FP); c != nil && c.same(o) && c.Want == sshnode.Absent && !c.SelfDone {
			ran = true
			_ = d.sshRunSelf(ctx, o)
		}
	}
	return ran
}

func (d *daemon) sshPeerFail(snap sshBook, term uint64, msg string, hard bool) {
	open := slices.ContainsFunc(snap.Orders, func(o sshOrder) bool { return !o.PeerDone && o.PeerErr != msg })
	if !open {
		return
	}
	_ = d.sshEdit(func(b *sshBook) error {
		for i := range b.Orders {
			if c := &b.Orders[i]; !c.PeerDone {
				c.PeerErr, c.PeerHard, c.PeerAt = msg, hard, d.wall()
			}
		}
		return nil
	})
}

// sshOpen: gibt es am aktiven Server noch Offenes, das bald wiederholt werden soll?
func sshOpen(b sshBook, term uint64) bool {
	return slices.ContainsFunc(b.Orders, func(o sshOrder) bool {
		if o.Want == sshnode.Absent && !o.SelfDone {
			return true
		}
		return !o.PeerDone && !o.PeerHard && (o.Want == sshnode.Absent || o.Term == term)
	})
}

// sshSyncSafe: ein Lauf; ein Absturz wird gemeldet und beendet weder den Dienst noch die Wiederholung.
func (d *daemon) sshSyncSafe(ctx context.Context) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("ssh: Schlüsselaufträge abgebrochen: %v", p)
			if time.Since(d.ssh.crashAt) < time.Hour {
				return
			}
			d.ssh.crashAt = time.Now()
			d.event("alarm", "Schlüsselaufträge für SSH unerwartet abgebrochen, das PDH versucht es wieder (Einzelheiten im Dienstprotokoll)")
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_ = d.sshSync(ctx)
}

// sshOrderLoop: Anstoß, Rollenwechsel, Rückkehr des Partners; sonst alle 30 s bei Offenem bzw. alle 10 Minuten.
func (d *daemon) sshOrderLoop(ctx context.Context) {
	type state struct {
		term uint64
		seen bool
	}
	var last state
	var next time.Time
	for {
		kicked := false
		select {
		case <-ctx.Done():
			return
		case <-d.ssh.kick:
			kicked = true
		case <-time.After(5 * time.Second):
		}
		term, _, seen, err := d.sshActive()
		if err != nil {
			last, next = state{}, time.Time{}
			continue
		}
		now := state{term, seen}
		if !kicked && now == last && time.Now().Before(next) {
			continue
		}
		last = now
		d.sshSyncSafe(ctx)
		next = time.Now().Add(sshRetryIdle)
		if b, err := d.sshSnapshot(); err == nil && sshOpen(b, term) {
			next = time.Now().Add(sshRetryOpen)
		}
	}
}

// ── Anzeige und Socket ──────────────────────────────────────────────────────

func (d *daemon) sshView(b sshBook, term uint64) []sshnode.OrderView {
	out := []sshnode.OrderView{}
	for _, o := range b.Orders {
		out = append(out, o.view(term))
	}
	return out
}

func (o sshOrder) view(term uint64) sshnode.OrderView {
	return sshnode.OrderView{FP: o.FP, Want: o.Want, Label: o.Label, Direct: o.Direct, By: o.By, At: o.At, SelfDone: o.SelfDone,
		SelfErr: o.SelfErr, PeerDone: o.PeerDone, PeerErr: o.PeerErr, PeerAt: o.PeerAt,
		Expired: o.Want == sshnode.Present && !o.PeerDone && o.Term != term}
}

func registerSSHRoutes(mux *http.ServeMux, d *daemon) {
	// Aufträge dieses Servers (nur Anzeige; ohne Schlüsselzeilen)
	mux.HandleFunc("GET /v1/ssh/keys", func(w http.ResponseWriter, r *http.Request) {
		b, err := d.sshSnapshot()
		if err != nil {
			apiFail(w, err)
			return
		}
		d.mu.Lock()
		term := d.p.Term
		d.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "orders": d.sshView(b, term)})
	})
	// Auftrag anlegen und gleich versuchen; was in der Frist nicht gelingt, holt der Lauf nach
	mux.HandleFunc("POST /v1/ssh/keys", func(w http.ResponseWriter, r *http.Request) {
		var req sshOrderReq
		if !decodeBody(w, r, &req) {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), d.sshWait)
		defer cancel()
		o, err := d.sshOrderAdd(ctx, req)
		if err != nil {
			apiFail(w, err)
			return
		}
		if err := d.sshSync(ctx); err != nil {
			d.ssh.poke()
		}
		b, err := d.sshSnapshot()
		if err != nil {
			apiFail(w, err)
			return
		}
		if c := b.find(o.FP); c != nil {
			o = *c
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": o.view(o.Term)})
	})
}

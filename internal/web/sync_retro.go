package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"pdh/internal/modules/extsync"
)

// „Auf alle bisherigen Importe anwenden“ (0.82.101, Entwurf Abschnitt 3,
// Festlegungen 7, 12, 13; automatisch Archiviertes zählt mit seit 0.82.104):
// Vorschau, dann Ausführung – beides als Auftrag im Hintergrund am aktiven
// Server (nicht am Spiegel, nicht in der Wartungssperre), je Profil höchstens
// einer. Fortschritt über
// GET /sync/{id}/retro-status (Karte, alle 2 s) und die Statusleiste
// (pdh-sync-rules.js); das Ergebnis der Ausführung steht im Protokoll des
// Profils (sync_runs, Richtung „umstellen“).

// syncRetroTimeout: so lange darf ein Auftrag höchstens laufen.
const syncRetroTimeout = 2 * time.Hour

// syncRetroJob: Auftrag eines Profils (Vorschau oder Ausführung).
type syncRetroJob struct {
	Dry         bool
	Done, Total int
	Result      *extsync.Run
	Err         string
	Started     time.Time
	Finished    bool
	// Fingerprint: Einrichtung des Profils beim Start (ausgeführt wird nur,
	// wenn sie noch der Vorschau entspricht).
	Fingerprint string
}

// syncRetroJobs: Aufträge je Profil (im Speicher dieses Servers).
type syncRetroJobs struct {
	mu sync.Mutex
	m  map[string]*syncRetroJob
}

// get liefert eine Kopie des letzten Auftrags des Profils.
func (j *syncRetroJobs) get(id string) (syncRetroJob, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if job := j.m[id]; job != nil {
		return *job, true
	}
	return syncRetroJob{}, false
}

// start legt den Auftrag an; false, wenn für das Profil schon einer läuft.
func (j *syncRetroJobs) start(id string, job *syncRetroJob) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if cur := j.m[id]; cur != nil && !cur.Finished {
		return false
	}
	if j.m == nil {
		j.m = map[string]*syncRetroJob{}
	}
	j.m[id] = job
	return true
}

func (j *syncRetroJobs) update(id string, fn func(*syncRetroJob)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if job := j.m[id]; job != nil {
		fn(job)
	}
}

// ── Ansicht ──────────────────────────────────────────────────────────────

type syncRetroKindRow struct {
	Kind string
	N    int
}

// Same: nicht wegen einer anderen Art gesperrt – der Vorgang bleibt insgesamt, wie er ist.
type syncRetroBlockedRow struct {
	Key, Kind, Reason string
	Same              bool
}

// SyncRetroView: Karte „Auf alle bisherigen Importe anwenden“ (Baustein „sync-retro“).
type SyncRetroView struct {
	ProfileID, Tab string
	CanRun         bool // Tasten nur mit sync.run
	Mirror         bool // Spiegel: kein Auftrag möglich
	Has            bool // es gibt einen Auftrag
	Running, Dry   bool
	Pct            int
	Done, Total    int
	Err            string
	Stale          bool // Vorschau passt nicht mehr zur Einrichtung
	Draft          bool // Profil im Entwurf: erst testen, dann anwenden
	CanApply       bool // „Jetzt anwenden“ erst nach einer passenden Vorschau und nicht im Entwurf
	Applied        bool // fertig ausgeführt
	To             []syncRetroKindRow
	Kept, Closed   int
	Reopened       int
	Reassigned     int
	FromArchive    int // automatisch archivierte Vorgänge, die sich ändern
	Unarchived     int // davon wieder offen, also nicht mehr im Archiv
	NotInSource    int
	CommentsMoved  int // schon übernommene Kommentare, die neu eingeordnet werden
	Failed         int
	Blocked        []syncRetroBlockedRow
	BlockedMore    int // gesperrte Zeilen über die gezeigten hinaus
	BlockedTotal   int
}

func syncRetroTab(tab string) string {
	if tab == "maps" || tab == "comments" {
		return tab
	}
	return "target"
}

// syncRetroView baut die Karte aus dem letzten Auftrag des Profils.
func (h *Handler) syncRetroView(ctx context.Context, p *extsync.Profile, tab string) *SyncRetroView {
	v := &SyncRetroView{ProfileID: p.ID, Tab: syncRetroTab(tab), Mirror: h.syncRunner == nil}
	job, ok := h.syncRetro.get(p.ID)
	if !ok {
		return v
	}
	v.Has, v.Dry, v.Running, v.Done, v.Total, v.Err = true, job.Dry, !job.Finished, job.Done, job.Total, job.Err
	if v.Total > 0 {
		v.Pct = v.Done * 100 / v.Total
	}
	if v.Running && v.Pct > 99 {
		v.Pct = 99
	}
	if !job.Finished {
		return v
	}
	v.Pct = 100
	if job.Err == "" && job.Result != nil && job.Result.Retro != nil {
		s := job.Result.Retro
		for _, k := range extsync.TargetKinds {
			if n := s.To[k]; n > 0 {
				v.To = append(v.To, syncRetroKindRow{Kind: k, N: n})
			}
		}
		v.Kept, v.Closed, v.Reopened, v.Reassigned, v.NotInSource = s.Kept, s.Closed, s.Reopened, s.Reassigned, s.NotInSource
		v.CommentsMoved = s.CommentsMoved
		v.FromArchive, v.Unarchived = s.FromArchive, s.Unarchived
		v.Failed = job.Result.Failed
		for _, b := range s.Blocked {
			if len(v.Blocked) >= extsync.MaxRetroBlocked {
				break
			}
			v.Blocked = append(v.Blocked, syncRetroBlockedRow{Key: syncKeyText(b.ForeignKey), Kind: extsync.TargetKindLabel(b.Kind), Reason: b.Reason, Same: b.Same})
		}
		v.BlockedTotal = s.BlockedTotal()
		v.BlockedMore = v.BlockedTotal - len(v.Blocked)
	}
	v.Applied = !job.Dry && job.Err == ""
	if job.Dry && job.Err == "" && !v.Mirror {
		fp, err := h.syncRetroFingerprint(ctx, p)
		v.Stale = err != nil || fp != job.Fingerprint
		v.Draft = p.State == extsync.StateDraft
		v.CanApply = !v.Stale && !v.Draft
	}
	return v
}

// syncRetroFingerprint: Einrichtung des Profils (Quelle, Regeln, Zuordnungen,
// Nachschlagetabellen, Zuordnungslisten) – ändert sie sich nach der Vorschau, gilt diese
// nicht mehr.
func (h *Handler) syncRetroFingerprint(ctx context.Context, p *extsync.Profile) (string, error) {
	store := h.syncStore()
	maps, err := store.ListMaps(ctx, p.ID)
	if err != nil {
		return "", err
	}
	lookups, err := store.Lookups(ctx, p.ID)
	if err != nil {
		return "", err
	}
	targets, err := store.MapTargets(ctx, p.ID)
	if err != nil {
		return "", err
	}
	return extsync.RetroFingerprint(p, lookups, maps, targets), nil
}

// ── Aktionen ─────────────────────────────────────────────────────────────

// SyncRetroPreviewWeb: POST /sync/{id}/retro-preview-web – Vorschau starten (sync.run).
func (h *Handler) SyncRetroPreviewWeb(w http.ResponseWriter, r *http.Request) {
	h.syncRetroStartWeb(w, r, true)
}

// SyncRetroWeb: POST /sync/{id}/retro-web – nach der Vorschau ausführen (sync.run).
func (h *Handler) SyncRetroWeb(w http.ResponseWriter, r *http.Request) {
	h.syncRetroStartWeb(w, r, false)
}

func (h *Handler) syncRetroStartWeb(w http.ResponseWriter, r *http.Request, dry bool) {
	p, ok := h.syncProfile(w, r, permSyncRun)
	if !ok {
		return
	}
	_ = r.ParseForm()
	tab := syncRetroTab(r.FormValue("tab"))
	fail := func(msg string) { http.Redirect(w, r, syncBack(p.ID, tab, "", msg), http.StatusSeeOther) }
	if h.syncRunner == nil {
		fail("Auf diesem Server läuft der Abgleich nicht (Spiegel)")
		return
	}
	if h.MaintLocked() {
		fail(extsync.ErrMaintenance.Error())
		return
	}
	ctx := r.Context()
	fp, err := h.syncRetroFingerprint(ctx, p)
	if err != nil {
		fail("Einrichtung des Profils konnte nicht gelesen werden")
		return
	}
	if !dry {
		last, has := h.syncRetro.get(p.ID)
		switch {
		case p.State == extsync.StateDraft:
			fail("Das Profil hat ungetestete Änderungen – bitte zuerst im Schritt Test prüfen")
			return
		case !has || !last.Dry || !last.Finished || last.Err != "":
			fail("Bitte zuerst die Vorschau erstellen")
			return
		case last.Fingerprint != fp:
			fail("Die Einrichtung hat sich seit der Vorschau geändert – bitte die Vorschau neu erstellen")
			return
		}
	}
	if !h.syncRetro.start(p.ID, &syncRetroJob{Dry: dry, Started: time.Now(), Fingerprint: fp}) {
		fail("Für dieses Profil läuft schon ein Auftrag – bitte warten, bis er fertig ist")
		return
	}
	user := getUser(r)
	go h.syncRetroRun(p.ID, dry, user.ID)
	notice := "Vorschau wird erstellt"
	if !dry {
		notice = "Wird auf alle bisherigen Importe angewendet – der Fortschritt steht in der Statusleiste"
	}
	http.Redirect(w, r, syncBack(p.ID, tab, notice, ""), http.StatusSeeOther)
}

// errSyncRetroChanged: die Einrichtung beim tatsächlichen Start passt nicht
// mehr zur Vorschau.
var errSyncRetroChanged = errors.New("Einrichtung geändert – bitte Vorschau neu starten")

// syncRetroRun fährt den Auftrag (Goroutine) und hält Fortschritt und Ergebnis
// fest. Vorschau und Ausführung laufen über Runner.Exclusive (Verbindung
// belegt, Wartungssperre beim tatsächlichen Start). Profil, Zuordnungen und
// Nachschlagetabellen werden erst dann geladen und genau so an den Lauf
// übergeben (RetroWithLookups); die Vorschau merkt sich
// deren Fingerabdruck, die Ausführung bricht ab, wenn er nicht mehr dem der
// Vorschau entspricht (Fingerprint des Auftrags, beim Start gesetzt).
func (h *Handler) syncRetroRun(profileID string, dry bool, userID string) {
	ctx, cancel := context.WithTimeout(context.Background(), syncRetroTimeout)
	defer cancel()
	progress := func(done, total int) {
		h.syncRetro.update(profileID, func(j *syncRetroJob) { j.Done, j.Total = done, total })
	}
	var want string
	if job, ok := h.syncRetro.get(profileID); ok {
		want = job.Fingerprint
	}
	var res *extsync.Run
	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("interner Fehler: %v", rec)
			}
		}()
		if h.syncRunner == nil {
			return errors.New("Auf diesem Server läuft der Abgleich nicht (Spiegel)")
		}
		store := h.syncStore()
		first, err := store.GetProfile(ctx, profileID)
		if err != nil {
			return err
		}
		return h.syncRunner.Exclusive(ctx, first.ConnectionID, func(ctx context.Context) error {
			p, err := store.GetProfile(ctx, profileID)
			if err != nil {
				return err
			}
			if p.ConnectionID != first.ConnectionID {
				return errSyncRetroChanged // inzwischen eine andere Verbindung
			}
			maps, err := store.ListMaps(ctx, p.ID)
			if err != nil {
				return errors.New("Zuordnungen konnten nicht geladen werden")
			}
			lookups, err := store.Lookups(ctx, p.ID)
			if err != nil {
				return errors.New("Einrichtung des Profils konnte nicht gelesen werden")
			}
			targets, err := store.MapTargets(ctx, p.ID)
			if err != nil {
				return errors.New("Zuordnungslisten konnten nicht geladen werden")
			}
			fp := extsync.RetroFingerprint(p, lookups, maps, targets)
			if dry {
				h.syncRetro.update(profileID, func(j *syncRetroJob) { j.Fingerprint = fp })
			} else {
				if p.State == extsync.StateDraft {
					return errors.New("Das Profil hat ungetestete Änderungen – bitte zuerst im Schritt Test prüfen")
				}
				if fp != want {
					return errSyncRetroChanged
				}
			}
			f, d, _, _, closeFn, err := h.syncOpenForeign(ctx, p.ConnectionID)
			defer closeFn()
			if err != nil {
				return err
			}
			res, err = h.syncInbound().RetroWithLookups(ctx, p, maps, lookups, f, d, dry, progress)
			return err
		})
	}()
	h.syncRetro.update(profileID, func(j *syncRetroJob) {
		j.Finished, j.Result = true, res
		switch {
		case err != nil:
			j.Err = err.Error()
		case res != nil && res.SkippedReason != "":
			j.Err = res.SkippedReason
		}
	})
	ev := componentLog("abgleich").Info()
	if err != nil {
		ev = componentLog("abgleich").Error().Err(err)
	}
	ev.Str("profil", profileID).Str("benutzer", userID).Bool("vorschau", dry).Msg("auf alle bisherigen importe anwenden")
}

// SyncRetroStatusFragment: GET /sync/{id}/retro-status – Karte mit Fortschritt
// bzw. Ergebnis (htmx, alle 2 s, solange der Auftrag läuft; sync.view).
func (h *Handler) SyncRetroStatusFragment(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncView)
	if !ok {
		return
	}
	v := h.syncRetroView(r.Context(), p, r.URL.Query().Get("tab"))
	v.CanRun = h.syncCan(r, permSyncRun, p.ID)
	h.syncFragment(w, "sync-retro", v)
}

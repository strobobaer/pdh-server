package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/extsync"
)

// „Importe verwalten“ (0.82.195): importierte Vorgänge eines Profils – auch eines gelöschten –
// zurücknehmen. Vorschau und Ausführung laufen als Auftrag im Hintergrund am aktiven Server
// (nicht am Spiegel, nicht in der Wartungssperre), höchstens einer zugleich. Vor dem Löschen
// steht immer eine Sicherung; schlägt sie fehl, wird nichts gelöscht.

// syncPurgeTimeout: so lange darf ein Auftrag höchstens laufen.
const syncPurgeTimeout = 2 * time.Hour

// Meldungen, die der Anwender liest.
const (
	purgeErrMirror   = "Auf diesem Server läuft der Abgleich nicht (Spiegel)"
	purgeErrChanged  = "Einrichtung oder Auswahl seit der Vorschau geändert – bitte die Vorschau neu erstellen"
	purgeErrRunning  = "Es läuft schon ein Auftrag zum Löschen von Importen – bitte warten, bis er fertig ist"
	purgeErrReason   = "Bitte einen Grund eintragen"
	purgeErrNoPreset = "Bitte zuerst die Vorschau erstellen"
)

// purgeRequest beschreibt einen Auftrag.
type purgeRequest struct {
	ProfileID   string
	Gone        bool // das Profil gibt es nicht mehr
	Filter      extsync.PurgeFilter
	OnlyMissing bool            // nur Vorgänge, die die Quelle nicht mehr liefert
	Ticked      map[string]bool // angekreuzte bearbeitete Vorgänge
	Refetch     bool            // neu einlesen (true) oder gesperrt lassen (false)
	Dry         bool
	Reason      string
	Fingerprint string // der Vorschau, beim Ausführen verlangt
	Actor       purgeActor
}

// purgeJob ist der Zustand eines Auftrags.
type purgeJob struct {
	ProfileID   string
	Dry         bool
	Done, Total int
	Result      *extsync.PurgeResult
	Items       []extsync.PurgeItem
	PurgeID     string
	Fingerprint string
	Err         string
	Started     time.Time
	Finished    bool
}

type purgeJobStore struct {
	mu   sync.Mutex
	last map[string]*purgeJob // je Profil der letzte Auftrag
	cur  *purgeJob            // der laufende Auftrag (höchstens einer)
}

func (s *purgeJobStore) get(profileID string) (purgeJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.last[profileID]; j != nil {
		return *j, true
	}
	return purgeJob{}, false
}

func (s *purgeJobStore) start(j *purgeJob) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil && !s.cur.Finished {
		return false
	}
	if s.last == nil {
		s.last = map[string]*purgeJob{}
	}
	s.cur = j
	s.last[j.ProfileID] = j
	return true
}

func (s *purgeJobStore) update(j *purgeJob, fn func(*purgeJob)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(j)
}

// running: läuft irgendwo ein Auftrag?
func (s *purgeJobStore) running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur != nil && !s.cur.Finished
}

// purgeStart prüft und startet einen Auftrag im Hintergrund.
func (h *Handler) purgeStart(req purgeRequest) error {
	if h.syncRunner == nil {
		return errors.New(purgeErrMirror)
	}
	if h.MaintLocked() {
		return extsync.ErrMaintenance
	}
	if !req.Dry {
		if strings.TrimSpace(req.Reason) == "" {
			return errors.New(purgeErrReason)
		}
		if req.Fingerprint == "" {
			return errors.New(purgeErrNoPreset)
		}
	}
	job := &purgeJob{ProfileID: req.ProfileID, Dry: req.Dry, Started: time.Now()}
	if !h.purgeJobs.start(job) {
		return errors.New(purgeErrRunning)
	}
	go h.purgeRun(req, job)
	return nil
}

// purgeFingerprint: Einrichtung des Profils (soweit es das gibt) und genau die Menge, die die
// Vorschau gezeigt hat – ändert sich eines davon, gilt die Vorschau nicht mehr.
func (h *Handler) purgeFingerprint(ctx context.Context, p *extsync.Profile, items []extsync.PurgeItem, ticked map[string]bool, refetch bool) (string, error) {
	sum := sha256.New()
	if p != nil {
		fp, err := h.syncRetroFingerprint(ctx, p)
		if err != nil {
			return "", err
		}
		sum.Write([]byte(fp))
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.Kind+":"+it.ID)
	}
	sort.Strings(ids)
	sum.Write([]byte("|" + strings.Join(ids, ",")))
	tk := make([]string, 0, len(ticked))
	for id, on := range ticked {
		if on {
			tk = append(tk, id)
		}
	}
	sort.Strings(tk)
	sum.Write([]byte(fmt.Sprintf("|%s|%t", strings.Join(tk, ","), refetch)))
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// purgeSelect bestimmt die Menge des Auftrags. Mit OnlyMissing: nur Vorgänge, deren Schlüssel
// die Quelle nicht mehr liefert (nur wenn die Liste der Quelle vollständig gelesen wurde).
func (h *Handler) purgeSelect(ctx context.Context, req purgeRequest, p *extsync.Profile, progress func(int)) ([]extsync.PurgeItem, error) {
	f := req.Filter
	f.ProfileID = req.ProfileID
	if req.OnlyMissing {
		if p == nil {
			return nil, errors.New("Ohne das Profil lässt sich nicht prüfen, was die Quelle noch liefert")
		}
		all, err := extsync.SelectImports(ctx, h.db, f)
		if err != nil {
			return nil, err
		}
		fo, d, _, _, closeFn, err := h.syncOpenForeign(ctx, p.ConnectionID)
		defer closeFn()
		if err != nil {
			return nil, err
		}
		keys, err := extsync.SourceKeys(ctx, p, fo, d, progress)
		if err != nil {
			return nil, err
		}
		linked := make([]string, 0, len(all))
		for _, it := range all {
			linked = append(linked, it.ForeignKey)
		}
		missing := map[string]bool{}
		for _, k := range extsync.MissingKeys(linked, keys) {
			missing[k] = true
		}
		f.Missing = missing
	}
	return extsync.SelectImports(ctx, h.db, f)
}

// purgeRun fährt den Auftrag (Goroutine).
func (h *Handler) purgeRun(req purgeRequest, job *purgeJob) {
	ctx, cancel := context.WithTimeout(context.Background(), syncPurgeTimeout)
	defer cancel()
	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("interner Fehler: %v", rec)
			}
		}()
		store := h.syncStore()
		var p *extsync.Profile
		if !req.Gone {
			p, err = store.GetProfile(ctx, req.ProfileID)
			if err != nil {
				return err
			}
		}
		if p == nil {
			return h.purgeBody(ctx, req, job, nil)
		}
		return h.syncRunner.Exclusive(ctx, p.ConnectionID, func(ctx context.Context) error {
			return h.purgeBody(ctx, req, job, p)
		})
	}()
	h.purgeJobs.update(job, func(j *purgeJob) {
		j.Finished = true
		if err != nil {
			j.Err = err.Error()
		}
	})
	ev := componentLog("abgleich").Info()
	if err != nil {
		ev = componentLog("abgleich").Error().Err(err)
	}
	ev.Str("profil", req.ProfileID).Str("benutzer", req.Actor.UserID).Bool("vorschau", req.Dry).Msg("importe löschen")
}

func (h *Handler) purgeBody(ctx context.Context, req purgeRequest, job *purgeJob, p *extsync.Profile) error {
	store := h.syncStore()
	items, err := h.purgeSelect(ctx, req, p, nil)
	if err != nil {
		return err
	}
	fp, err := h.purgeFingerprint(ctx, p, items, req.Ticked, req.Refetch)
	if err != nil {
		return errors.New("Einrichtung des Profils konnte nicht gelesen werden")
	}
	h.purgeJobs.update(job, func(j *purgeJob) { j.Items, j.Total, j.Fingerprint = items, len(items), fp })
	opts := extsync.PurgeOptions{
		Dry: req.Dry, Ticked: req.Ticked, Refetch: req.Refetch,
		Allowed: h.purgeAllowed(req.Actor, req.ProfileID, req.Gone),
		Stop: func() error {
			if h.MaintLocked() {
				return extsync.ErrMaintenance
			}
			return nil
		},
		Progress: func(done, total int) {
			h.purgeJobs.update(job, func(j *purgeJob) { j.Done, j.Total = done, total })
		},
	}
	if req.Dry {
		res, err := store.PurgeImports(ctx, req.ProfileID, items, opts)
		h.purgeJobs.update(job, func(j *purgeJob) { j.Result = res })
		return err
	}
	if fp != req.Fingerprint {
		return errors.New(purgeErrChanged)
	}
	name := ""
	if p != nil {
		name = p.Name
	}
	sel := purgeSelectionJSON(req)
	purgeID, err := store.StartPurge(ctx, extsync.Purge{
		ProfileID: req.ProfileID, ProfileName: name, UserID: req.Actor.UserID, UserName: req.Actor.Name,
		Reason: req.Reason, Selection: sel, Refetch: req.Refetch,
	})
	if err != nil {
		return errors.New(purgeErrRunning)
	}
	h.purgeJobs.update(job, func(j *purgeJob) { j.PurgeID = purgeID })
	// Erst die Sicherung – ohne sie wird nichts gelöscht, das Profil bleibt, wie es ist.
	withUploads, err := h.purgeHasAttachments(ctx, items, req.Ticked)
	if err != nil {
		_ = store.FinishPurge(ctx, purgeID, "fehlgeschlagen", "Sicherung nicht möglich: "+err.Error(), nil, nil)
		return err
	}
	backupName, err := h.purgeBackup(ctx, req.Actor.UserID, withUploads)
	if err != nil {
		msg := "Sicherung fehlgeschlagen – es wurde nichts gelöscht: " + err.Error()
		_ = store.FinishPurge(ctx, purgeID, "fehlgeschlagen", msg, nil, nil)
		return errors.New(msg)
	}
	_ = store.SetPurgeBackup(ctx, purgeID, backupName)
	var runID string
	if p != nil {
		if err := store.HaltForPurge(ctx, p.ID, "angehalten: Importe werden gelöscht", req.Refetch); err != nil {
			_ = store.FinishPurge(ctx, purgeID, "fehlgeschlagen", err.Error(), nil, nil)
			return err
		}
		runID, _ = store.StartRun(ctx, p.ID, extsync.DirPurge)
	}
	res, perr := store.PurgeImports(ctx, req.ProfileID, items, opts)
	h.purgeJobs.update(job, func(j *purgeJob) { j.Result = res })
	state, msg := "fertig", ""
	if perr != nil {
		state, msg = "fehlgeschlagen", perr.Error()
	} else if res.Stopped != nil {
		state = "abgebrochen"
		done := 0
		for range res.Outcomes {
			done++
		}
		msg = fmt.Sprintf("abgebrochen nach %d von %d: %v", done, len(items), res.Stopped)
	}
	var del, kept map[string]int
	if res != nil {
		del, kept = res.Deleted, res.Kept
		for _, f := range res.Files {
			if f == "" {
				continue
			}
			if rerr := os.Remove(filepath.Join(attachments.UploadDir, f)); rerr != nil && !os.IsNotExist(rerr) {
				componentLog("abgleich").Warn().Err(rerr).Str("datei", f).Msg("importe löschen: anhang nicht entfernt")
			}
		}
		rows := make([]extsync.PurgeItemRow, 0, len(res.Outcomes))
		for _, o := range res.Outcomes {
			rows = append(rows, extsync.PurgeItemRow{Kind: o.Item.Kind, RefID: o.Item.ID, ForeignKey: o.Item.ForeignKey,
				Title: o.Item.Title, Asset: o.Item.Asset, Result: o.Result, Reason: o.Reason})
		}
		if aerr := store.AddPurgeItems(ctx, purgeID, rows); aerr != nil {
			componentLog("abgleich").Error().Err(aerr).Msg("importe löschen: protokoll der vorgänge")
		}
	}
	if ferr := store.FinishPurge(ctx, purgeID, state, msg, del, kept); ferr != nil {
		componentLog("abgleich").Error().Err(ferr).Msg("importe löschen: protokoll abschließen")
	}
	if runID != "" {
		run := &extsync.Run{ID: runID, Changed: sumInts(del), SkippedReason: msg}
		if state != "fertig" {
			run.Failed = 1
			run.Errors = []extsync.RunError{{Message: msg}}
		}
		_ = store.FinishRun(ctx, run)
	}
	componentLog("abgleich").Info().Str("profil", req.ProfileID).Str("benutzer", req.Actor.UserID).
		Str("grund", req.Reason).Str("sicherung", backupName).Interface("geloescht", del).Interface("bleibt", kept).Msg("importe gelöscht")
	if perr != nil {
		return perr
	}
	if res.Stopped != nil {
		return errors.New(msg)
	}
	return nil
}

func sumInts(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// purgeSelectionJSON hält die Auswahl im Protokoll fest.
func purgeSelectionJSON(req purgeRequest) string {
	f := req.Filter
	var from, to string
	if !f.From.IsZero() {
		from = f.From.Format("2006-01-02")
	}
	if !f.To.IsZero() {
		to = f.To.Format("2006-01-02")
	}
	b, _ := json.Marshal(map[string]any{"arten": f.Kinds, "von": from, "bis": to, "zustaende": f.States,
		"nurFehlende": req.OnlyMissing, "angekreuzt": len(req.Ticked)})
	return string(b)
}

// purgeHasAttachments: hat einer der zu löschenden Vorgänge Anhänge (dann gehört der Ordner
// uploads in die Sicherung)? Geprüft wird für alle Vorgänge, die gelöscht werden könnten.
func (h *Handler) purgeHasAttachments(ctx context.Context, items []extsync.PurgeItem, ticked map[string]bool) (bool, error) {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		if ticked[it.ID] {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	var any bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE ref_id = ANY($1::uuid[]))`, ids).Scan(&any)
	return any, err
}

// purgeBackup legt die Pflichtsicherung an: Datenbank, mit Anhängen nur wenn nötig.
func (h *Handler) purgeBackup(ctx context.Context, userID string, withUploads bool) (string, error) {
	if h.purgeBackupHook != nil {
		_, name, err := h.purgeBackupHook(ctx, userID, withUploads)
		return name, err
	}
	comps := []string{backupCompDatabase}
	if withUploads {
		comps = append(comps, backupCompUploads)
	}
	backupMu.Lock()
	defer backupMu.Unlock()
	_, name, err := h.createBackup(ctx, comps, "imports", "", userID)
	return name, err
}

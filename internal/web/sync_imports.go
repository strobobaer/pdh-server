package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/extsync"
)

// Seite „Importe verwalten“ (0.82.195): Übersicht der importierten Vorgänge je Profil – auch
// gelöschter Profile –, Auswahl, Vorschau, Nachfrage, Fortschritt und Protokoll. Das
// Löschen selbst macht der Auftrag in sync_purge.go.

// purgeShownMax: so viele Zeilen je Liste zeigt die Vorschau; der Rest steht im Protokoll.
const purgeShownMax = 200

// ── Übersicht ────────────────────────────────────────────────────────────

type syncImportsKind struct {
	Kind, Label           string
	Open, Done, Archived  int
}

type syncImportsRow struct {
	ProfileID, Name string
	Gone, CanManage bool
	Kinds           []syncImportsKind
	Total           int
}

type syncPurgeRow struct {
	ID, ProfileID, ProfileName, UserName, Reason, BackupName, State, Message string
	When                                                                     string
	Deleted, Kept                                                            int
	Gone                                                                     bool
	DeletedText, KeptText                                                    string
}

// SyncImportsPageData: Seite /sync/imports.
type SyncImportsPageData struct {
	BaseData
	Rows        []syncImportsRow
	Purges      []syncPurgeRow
	Notice, Err string
}

// profileImportCount zählt die Vorgänge, die ein Profil importiert hat (Fehler = 0, die Karte entfällt dann).
func (h *Handler) profileImportCount(ctx context.Context, profileID string) int {
	counts, err := extsync.ImportCounts(ctx, h.db)
	if err != nil {
		return 0
	}
	n := 0
	for _, c := range counts {
		if c.ProfileID == profileID {
			n += c.Open + c.Done + c.Archived
		}
	}
	return n
}

func purgeCountsText(m map[string]int) string {
	var parts []string
	for _, k := range extsync.PurgeKinds {
		if n := m[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, extsync.TargetKindLabel(k)))
		}
	}
	return strings.Join(parts, ", ")
}

// syncImportsEverywhere: darf die Person Importe gelöschter Profile verwalten (sync.admin überall)?
func (h *Handler) syncImportsEverywhere(r *http.Request) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, permSyncAdmin)
	}
	return h.permEverywhere(h.purgeActorOf(r), permSyncAdmin)
}

func (h *Handler) purgeActorOf(r *http.Request) purgeActor {
	u := getUser(r)
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if name == "" {
		name = u.Username
	}
	return purgeActor{UserID: u.ID, Role: string(u.Role), Name: name}
}

// syncImportsOverview baut die Übersicht (ohne Rahmen, damit sie sich prüfen lässt).
func (h *Handler) syncImportsOverview(r *http.Request) (rows []syncImportsRow, purges []syncPurgeRow, err error) {
	ctx := r.Context()
	counts, err := extsync.ImportCounts(ctx, h.db)
	if err != nil {
		return nil, nil, err
	}
	everywhere := h.syncImportsEverywhere(r)
	idx := map[string]int{}
	for _, c := range counts {
		if c.ProfileGone {
			if !everywhere {
				continue
			}
		} else if !h.syncCan(r, permSyncView, c.ProfileID) {
			continue
		}
		i, ok := idx[c.ProfileID]
		if !ok {
			name := c.ProfileName
			if name == "" {
				name = "–"
			}
			rows = append(rows, syncImportsRow{ProfileID: c.ProfileID, Name: name, Gone: c.ProfileGone,
				CanManage: c.ProfileGone && everywhere || !c.ProfileGone && h.syncCan(r, permSyncAdmin, c.ProfileID)})
			i = len(rows) - 1
			idx[c.ProfileID] = i
		}
		rows[i].Kinds = append(rows[i].Kinds, syncImportsKind{Kind: c.Kind, Label: extsync.TargetKindLabel(c.Kind), Open: c.Open, Done: c.Done, Archived: c.Archived})
		rows[i].Total += c.Open + c.Done + c.Archived
	}
	sort.SliceStable(rows, func(a, b int) bool { return strings.ToLower(rows[a].Name) < strings.ToLower(rows[b].Name) })
	list, err := h.syncStore().Purges(ctx, "", 30)
	if err != nil {
		return rows, nil, err
	}
	for _, p := range list {
		gone := true
		if _, perr := h.syncStore().GetProfile(ctx, p.ProfileID); perr == nil {
			gone = false
		}
		if gone {
			if !everywhere {
				continue
			}
		} else if !h.syncCan(r, permSyncAdmin, p.ProfileID) {
			continue // Protokolle nennen Vorgänge: nur mit sync.admin
		}
		row := syncPurgeRow{ID: p.ID, ProfileID: p.ProfileID, ProfileName: p.ProfileName, UserName: p.UserName, Reason: p.Reason,
			BackupName: p.BackupName, State: p.State, Message: p.Message, Gone: gone,
			When: p.StartedAt.Local().Format("02.01.2006 15:04"), DeletedText: purgeCountsText(p.Deleted), KeptText: purgeCountsText(p.Kept)}
		for _, n := range p.Deleted {
			row.Deleted += n
		}
		for _, n := range p.Kept {
			row.Kept += n
		}
		purges = append(purges, row)
	}
	return rows, purges, nil
}

// SyncImportsPage: GET /sync/imports (sync.view).
func (h *Handler) SyncImportsPage(w http.ResponseWriter, r *http.Request) {
	if !h.syncCan(r, permSyncView, "") {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	d := SyncImportsPageData{
		BaseData: h.baseData(r, "sync-imports", "Importe verwalten", "Importe verwalten"),
		Notice:   r.URL.Query().Get("notice"), Err: r.URL.Query().Get("err"),
	}
	var err error
	if d.Rows, d.Purges, err = h.syncImportsOverview(r); err != nil {
		d.Err = "Die Importe konnten nicht gezählt werden"
	}
	h.render(w, "sync_imports", d)
}

// ── Profil: Auswahl, Vorschau, Nachfrage ─────────────────────────────────

type syncImportsOption struct {
	Value, Label string
	Checked      bool
}

// SyncImportsProfileData: Seite /sync/imports/{id} und /sync/imports/orphan/{id}.
type SyncImportsProfileData struct {
	BaseData
	ProfileID, Name, Base string
	Gone, Mirror          bool
	Kinds, States         []syncImportsOption
	From, To              string
	Missing               bool
	Status                *SyncPurgeView
	Notice, Err           string
}

func purgeBase(profileID string, gone bool) string {
	if gone {
		return "/sync/imports/orphan/" + profileID
	}
	return "/sync/imports/" + profileID
}

var purgeStateLabels = []syncImportsOption{
	{Value: extsync.PurgeStateOpen, Label: "offen"}, {Value: extsync.PurgeStateDone, Label: "erledigt"}, {Value: extsync.PurgeStateArchived, Label: "archiviert"},
}

// syncImportsAccess prüft Pfad und Recht; gone = Route für gelöschte Profile. ok=false: schon geantwortet.
func (h *Handler) syncImportsAccess(w http.ResponseWriter, r *http.Request, gone bool) (id string, p *extsync.Profile, ok bool) {
	id = chi.URLParam(r, "id")
	if !uuidInPathRe.MatchString(id) {
		http.NotFound(w, r)
		return "", nil, false
	}
	prof, err := h.syncStore().GetProfile(r.Context(), id)
	exists := err == nil
	if err != nil && !errors.Is(err, extsync.ErrNotFound) {
		http.Error(w, "Profil konnte nicht geladen werden", http.StatusInternalServerError)
		return "", nil, false
	}
	switch {
	case exists && gone: // das Profil gibt es – dann gilt die normale Seite
		http.Redirect(w, r, purgeBase(id, false), http.StatusSeeOther)
		return "", nil, false
	case !exists && !gone:
		http.Redirect(w, r, purgeBase(id, true), http.StatusSeeOther)
		return "", nil, false
	}
	if gone {
		if !h.syncImportsEverywhere(r) {
			if r.Method == http.MethodGet && r.Header.Get("HX-Request") == "" {
				http.Redirect(w, r, "/", http.StatusFound)
			} else {
				http.Error(w, "keine berechtigung", http.StatusForbidden)
			}
			return "", nil, false
		}
		return id, nil, true
	}
	if !h.syncCan(r, permSyncAdmin, id) {
		if r.Method == http.MethodGet && r.Header.Get("HX-Request") == "" {
			http.Redirect(w, r, "/", http.StatusFound)
		} else {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
		}
		return "", nil, false
	}
	return id, prof, true
}

func (h *Handler) syncImportsProfilePage(w http.ResponseWriter, r *http.Request, gone bool) {
	id, p, ok := h.syncImportsAccess(w, r, gone)
	if !ok {
		return
	}
	d := SyncImportsProfileData{
		BaseData:  h.baseData(r, "sync-imports", "Importe verwalten", "Importe verwalten"),
		ProfileID: id, Base: purgeBase(id, gone), Gone: gone, Mirror: h.syncRunner == nil,
		Notice: r.URL.Query().Get("notice"), Err: r.URL.Query().Get("err"),
	}
	if p != nil {
		d.Name = p.Name
	} else if list, err := h.syncStore().Purges(r.Context(), id, 1); err == nil && len(list) > 0 {
		d.Name = list[0].ProfileName
	}
	h.fillPurgeSelection(&d, h.purgeLastRequest(id))
	d.Status = h.purgeView(r, id, gone, p)
	h.render(w, "sync_imports_profile", d)
}

// SyncImportsProfilePage: GET /sync/imports/{id}.
func (h *Handler) SyncImportsProfilePage(w http.ResponseWriter, r *http.Request) {
	h.syncImportsProfilePage(w, r, false)
}

// SyncImportsOrphanPage: GET /sync/imports/orphan/{id}.
func (h *Handler) SyncImportsOrphanPage(w http.ResponseWriter, r *http.Request) {
	h.syncImportsProfilePage(w, r, true)
}

func (h *Handler) purgeLastRequest(id string) purgeRequest {
	if j, ok := h.purgeJobs.get(id); ok {
		return j.Req
	}
	return purgeRequest{}
}

func (h *Handler) fillPurgeSelection(d *SyncImportsProfileData, req purgeRequest) {
	want := map[string]bool{}
	for _, k := range req.Filter.Kinds {
		want[k] = true
	}
	for _, k := range extsync.PurgeKinds {
		d.Kinds = append(d.Kinds, syncImportsOption{Value: k, Label: extsync.TargetKindLabel(k), Checked: len(want) == 0 || want[k]})
	}
	st := map[string]bool{}
	for _, s := range req.Filter.States {
		st[s] = true
	}
	for _, o := range purgeStateLabels {
		o.Checked = len(st) == 0 || st[o.Value]
		d.States = append(d.States, o)
	}
	if !req.Filter.From.IsZero() {
		d.From = req.Filter.From.Format("2006-01-02")
	}
	if !req.Filter.To.IsZero() {
		d.To = req.Filter.To.Format("2006-01-02")
	}
	d.Missing = req.OnlyMissing
}

// parsePurgeFilter liest die Auswahl aus dem Formular.
func parsePurgeFilter(r *http.Request) (f extsync.PurgeFilter, onlyMissing bool, err error) {
	_ = r.ParseForm()
	valid := map[string]bool{}
	for _, k := range extsync.PurgeKinds {
		valid[k] = true
	}
	for _, k := range r.Form["kind"] {
		if !valid[k] {
			return f, false, errors.New("Unbekannte Art")
		}
		f.Kinds = append(f.Kinds, k)
	}
	if len(f.Kinds) == len(extsync.PurgeKinds) {
		f.Kinds = nil
	}
	states := map[string]bool{extsync.PurgeStateOpen: true, extsync.PurgeStateDone: true, extsync.PurgeStateArchived: true}
	for _, s := range r.Form["state"] {
		if !states[s] {
			return f, false, errors.New("Unbekannter Zustand")
		}
		f.States = append(f.States, s)
	}
	if len(f.States) == len(states) {
		f.States = nil
	}
	parse := func(name string) (time.Time, error) {
		v := strings.TrimSpace(r.FormValue(name))
		if v == "" {
			return time.Time{}, nil
		}
		t, err := time.ParseInLocation("2006-01-02", v, workLocation)
		if err != nil {
			return t, errors.New("Das Datum ist ungültig")
		}
		return t, nil
	}
	if f.From, err = parse("from"); err != nil {
		return f, false, err
	}
	if f.To, err = parse("to"); err != nil {
		return f, false, err
	}
	if !f.To.IsZero() {
		f.To = f.To.Add(24*time.Hour - time.Second) // „bis“ gilt bis Tagesende
	}
	return f, r.FormValue("missing") == "1", nil
}

// purgeFail: Fehler eines Formulars als Text mit Grund in der Kopfzeile (Statusleiste).
func purgeFail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("X-PDH-Error", msg)
	http.Error(w, msg, code)
}

func (h *Handler) syncImportsPreview(w http.ResponseWriter, r *http.Request, gone bool) {
	id, _, ok := h.syncImportsAccess(w, r, gone)
	if !ok {
		return
	}
	f, missing, err := parsePurgeFilter(r)
	if err != nil {
		purgeFail(w, http.StatusBadRequest, err.Error())
		return
	}
	if missing && gone {
		purgeFail(w, http.StatusBadRequest, "Ohne das Profil lässt sich nicht prüfen, was die Quelle noch liefert")
		return
	}
	req := purgeRequest{ProfileID: id, Gone: gone, Filter: f, OnlyMissing: missing, Dry: true, Refetch: true, Actor: h.purgeActorOf(r)}
	if err := h.purgeStart(req); err != nil {
		purgeFail(w, http.StatusConflict, err.Error())
		return
	}
	h.purgeStatusFragment(w, r, id, gone)
}

// SyncImportsPreviewWeb: POST /sync/imports/{id}/preview.
func (h *Handler) SyncImportsPreviewWeb(w http.ResponseWriter, r *http.Request) {
	h.syncImportsPreview(w, r, false)
}

// SyncImportsOrphanPreviewWeb: POST /sync/imports/orphan/{id}/preview.
func (h *Handler) SyncImportsOrphanPreviewWeb(w http.ResponseWriter, r *http.Request) {
	h.syncImportsPreview(w, r, true)
}

func (h *Handler) syncImportsRun(w http.ResponseWriter, r *http.Request, gone bool) {
	id, _, ok := h.syncImportsAccess(w, r, gone)
	if !ok {
		return
	}
	_ = r.ParseForm()
	job, has := h.purgeJobs.get(id)
	if !has || !job.Dry || !job.Finished || job.Err != "" || job.Result == nil {
		purgeFail(w, http.StatusConflict, purgeErrNoPreset)
		return
	}
	if r.FormValue("fp") != job.Fingerprint {
		purgeFail(w, http.StatusConflict, purgeErrChanged)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	if reason == "" {
		purgeFail(w, http.StatusBadRequest, "Grund fehlt")
		return
	}
	actor := h.purgeActorOf(r)
	if job.Req.Actor.UserID != actor.UserID {
		purgeFail(w, http.StatusConflict, purgeErrOtherUsr)
		return
	}
	if utf8.RuneCountInString(reason) > purgeReasonMax {
		purgeFail(w, http.StatusBadRequest, purgeErrLong)
		return
	}
	var edited []extsync.PurgeItem
	for _, o := range job.Result.Outcomes {
		if o.Result != extsync.PurgeDeleted && len(o.Edited) > 0 {
			edited = append(edited, o.Item)
		}
	}
	ticked, expected := purgeTicks(job.Result, r.Form["tick"], h.purgeVisible(r.Context(), actor, edited))
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("confirm")))
	if err != nil || n != expected {
		purgeFail(w, http.StatusBadRequest, "Zahl stimmt nicht")
		return
	}
	if expected == 0 {
		purgeFail(w, http.StatusBadRequest, "Es gibt nichts zu löschen")
		return
	}
	req := job.Req
	req.Dry, req.Ticked, req.Refetch, req.Reason, req.Fingerprint = false, ticked, r.FormValue("refetch") != "0", reason, job.Fingerprint
	req.Actor = actor
	if err := h.purgeStart(req); err != nil {
		purgeFail(w, http.StatusConflict, err.Error())
		return
	}
	h.purgeStatusFragment(w, r, id, gone)
}

// SyncImportsRunWeb: POST /sync/imports/{id}/run.
func (h *Handler) SyncImportsRunWeb(w http.ResponseWriter, r *http.Request) {
	h.syncImportsRun(w, r, false)
}

// SyncImportsOrphanRunWeb: POST /sync/imports/orphan/{id}/run.
func (h *Handler) SyncImportsOrphanRunWeb(w http.ResponseWriter, r *http.Request) {
	h.syncImportsRun(w, r, true)
}

// purgeTicks: nur Vorgänge, die die Vorschau als „von Hand bearbeitet“ gezeigt hat, lassen sich
// ankreuzen. Die Zahl zum Eintippen ist die Zahl der Vorgänge, die gelöscht werden.
func purgeTicks(res *extsync.PurgeResult, ticks []string, visible map[string]bool) (ticked map[string]bool, expected int) {
	editable := map[string]bool{}
	for _, o := range res.Outcomes {
		if o.Result == extsync.PurgeDeleted {
			expected++
		} else if len(o.Edited) > 0 && (visible == nil || visible[o.Item.ID]) {
			editable[o.Item.ID] = true // ankreuzen kann man nur, was man auch sieht
		}
	}
	ticked = map[string]bool{}
	for _, id := range ticks {
		if editable[id] && !ticked[id] {
			ticked[id] = true
			expected++
		}
	}
	return ticked, expected
}

// ── Fortschritt und Ergebnis (Baustein „sync-purge“) ────────────────────

type syncPurgeKindRow struct {
	Label        string
	Delete, Keep int
}

type syncPurgeItemRow struct {
	ID, Kind, Key, Title, Asset, Reason string
	Tickable                            bool
}

// SyncPurgeView: Fortschritt, Vorschau und Ergebnis (Baustein „sync-purge“).
type SyncPurgeView struct {
	Base, ProfileID    string
	Gone, Mirror       bool
	Has, Running, Dry  bool
	Pct, Done, Total   int
	Err                string
	Fingerprint        string
	ByKind             []syncPurgeKindRow
	DeleteTotal        int
	Edited             []syncPurgeItemRow // bearbeitet: ankreuzbar
	Kept               []syncPurgeItemRow // bleiben immer: Grund
	EditedMore, KeptMore int
	Hidden               int // bleiben bzw. bearbeitet, aber für diese Person nicht sichtbar: nur die Zahl
	Derived            int // mitgelöschte abgeleitete Stillstände
	Refetch            bool
	Finished           bool
	Backup, Message    string
	Stopped            bool
	FromProtocol       bool
}

func (h *Handler) purgeView(r *http.Request, id string, gone bool, p *extsync.Profile) *SyncPurgeView {
	v := &SyncPurgeView{Base: purgeBase(id, gone), ProfileID: id, Gone: gone, Mirror: h.syncRunner == nil}
	job, ok := h.purgeJobs.get(id)
	if !ok {
		return v
	}
	v.Has, v.Dry, v.Running, v.Done, v.Total, v.Err, v.Finished = true, job.Dry, !job.Finished, job.Done, job.Total, job.Err, job.Finished
	v.Refetch = job.Req.Refetch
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
	v.Fingerprint = job.Fingerprint
	if job.Result != nil {
		for _, k := range extsync.PurgeKinds {
			del, keep := job.Result.Deleted[k], job.Result.Kept[k]
			if del == 0 && keep == 0 {
				continue
			}
			v.ByKind = append(v.ByKind, syncPurgeKindRow{Label: extsync.TargetKindLabel(k), Delete: del, Keep: keep})
		}
		var shown []extsync.PurgeItem
		for _, o := range job.Result.Outcomes {
			if o.Result != extsync.PurgeDeleted {
				shown = append(shown, o.Item)
			}
		}
		visible := h.purgeVisible(r.Context(), h.purgeActorOf(r), shown)
		for _, o := range job.Result.Outcomes {
			if o.Result == extsync.PurgeDeleted {
				v.DeleteTotal++
				v.Derived += o.Extra["downtime"]
				continue
			}
			if !visible[o.Item.ID] {
				v.Hidden++ // ohne Sicht: nur gezählt, kein Titel, keine Anlage, kein Fremdschlüssel
				continue
			}
			row := syncPurgeItemRow{ID: o.Item.ID, Kind: extsync.TargetKindLabel(o.Item.Kind), Key: syncKeyText(o.Item.ForeignKey),
				Title: o.Item.Title, Asset: o.Item.Asset, Reason: o.Reason}
			if len(o.Edited) > 0 && job.Dry {
				row.Tickable = true
				if len(v.Edited) < purgeShownMax {
					v.Edited = append(v.Edited, row)
				} else {
					v.EditedMore++
				}
				continue
			}
			if len(v.Kept) < purgeShownMax {
				v.Kept = append(v.Kept, row)
			} else {
				v.KeptMore++
			}
		}
		v.Stopped = job.Result.Stopped != nil
	}
	if !job.Dry {
		if list, err := h.syncStore().Purges(r.Context(), id, 1); err == nil && len(list) > 0 {
			v.Backup, v.Message = list[0].BackupName, list[0].Message
		}
	}
	return v
}

func (h *Handler) purgeStatusFragment(w http.ResponseWriter, r *http.Request, id string, gone bool) {
	var p *extsync.Profile
	if !gone {
		p, _ = h.syncStore().GetProfile(r.Context(), id)
	}
	h.syncFragment(w, "sync-purge", h.purgeView(r, id, gone, p))
}

func (h *Handler) syncImportsStatus(w http.ResponseWriter, r *http.Request, gone bool) {
	id, _, ok := h.syncImportsAccess(w, r, gone)
	if !ok {
		return
	}
	h.purgeStatusFragment(w, r, id, gone)
}

// SyncImportsStatusFragment: GET /sync/imports/{id}/status (htmx, alle 2 s, solange ein Auftrag läuft).
func (h *Handler) SyncImportsStatusFragment(w http.ResponseWriter, r *http.Request) {
	h.syncImportsStatus(w, r, false)
}

// SyncImportsOrphanStatusFragment: GET /sync/imports/orphan/{id}/status.
func (h *Handler) SyncImportsOrphanStatusFragment(w http.ResponseWriter, r *http.Request) {
	h.syncImportsStatus(w, r, true)
}

// ── Protokoll als CSV ────────────────────────────────────────────────────

// purgeProtocolForViewer macht aus den Zeilen eines Protokolls die, die diese Person sehen darf: Zeilen
// von Vorgängen ohne Sicht verlieren Titel, Anlage und Fremdschlüssel. Noch vorhandene Vorgänge prüft das
// Ansichtsrecht der Art in der Abteilung des Vorgangs, gelöschte (keine Abteilung mehr) das Ansichtsrecht der
// Art irgendwo.
func (h *Handler) purgeProtocolForViewer(ctx context.Context, a purgeActor, rows []extsync.PurgeItemRow) []extsync.PurgeItemRow {
	var kept []extsync.PurgeItem
	for _, it := range rows {
		if it.Result != extsync.PurgeDeleted {
			kept = append(kept, extsync.PurgeItem{Kind: it.Kind, ID: it.RefID})
		}
	}
	visible := h.purgeVisible(ctx, a, kept)
	out := make([]extsync.PurgeItemRow, len(rows))
	for i, it := range rows {
		ok := false
		if it.Result == extsync.PurgeDeleted {
			ok = h.purgeSeesKind(a, it.Kind) || (h.purgeVisibleHook != nil && h.purgeVisibleHook(a, extsync.PurgeItem{Kind: it.Kind, ID: it.RefID}))
		} else {
			ok = visible[it.RefID]
		}
		if !ok {
			it.ForeignKey, it.Title, it.Asset = "", "", ""
		}
		out[i] = it
	}
	return out
}

// SyncImportsProtocolCSV: GET /sync/imports/protocol/{pid}/csv – jeder Vorgang des Löschens mit Ergebnis und Grund.
func (h *Handler) SyncImportsProtocolCSV(w http.ResponseWriter, r *http.Request) {
	pid := chi.URLParam(r, "pid")
	if !uuidInPathRe.MatchString(pid) {
		http.NotFound(w, r)
		return
	}
	store := h.syncStore()
	pr, err := store.PurgeByID(r.Context(), pid)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, perr := store.GetProfile(r.Context(), pr.ProfileID); perr == nil {
		if !h.syncCan(r, permSyncAdmin, pr.ProfileID) {
			http.Error(w, "keine berechtigung", http.StatusForbidden)
			return
		}
	} else if !h.syncImportsEverywhere(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	items, err := store.PurgeItems(r.Context(), pid)
	if err != nil {
		http.Error(w, "Das Protokoll konnte nicht geladen werden", http.StatusInternalServerError)
		return
	}
	items = h.purgeProtocolForViewer(r.Context(), h.purgeActorOf(r), items)
	rows := make([][]string, 0, len(items))
	for _, it := range items {
		result := "bleibt"
		if it.Result == extsync.PurgeDeleted {
			result = "gelöscht"
		}
		key := ""
		if it.ForeignKey != "" {
			key = syncKeyText(it.ForeignKey)
		}
		rows = append(rows, []string{extsync.TargetKindLabel(it.Kind), it.RefID, key, it.Title, it.Asset, result, it.Reason})
	}
	writeListCSV(w, "importe-loeschen-"+pr.StartedAt.Local().Format("20060102-1504")+".csv",
		[]string{"Art", "Kennung", "Fremdschlüssel", "Titel", "Anlage", "Ergebnis", "Grund"}, rows)
}

package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/infrastructure"
	"pdh/internal/modules/extsync"
)

// Seite „KI-Vorschlag“ für Unteranlagen und Zuordnungsliste (Vorschlag: mcp_syncmap.go).
// Angezeigt und geprüft wird immer der jetzige Stand mit den Rechten der Person vor dem
// Bildschirm (syncMapPlanFor); beim Übernehmen unter Zeilensperren noch einmal. Anlagen und
// Liste ändern sich in einer Transaktion – alles oder nichts, genau einmal.

// Gründe, warum eine Zeile nicht wählbar ist (die Vorlage übersetzt sie mit t).
const (
	syncWhyOld         = "Die bisherige Anlage darfst du nicht bearbeiten – die Zuordnung bleibt, wie sie ist."
	syncWhyTarget      = "Diese Anlage gibt es nicht mehr oder du darfst sie nicht bearbeiten."
	syncWhyCatalog     = "Diesen Eintrag gibt es im PDH nicht mehr."
	syncWhyParentGone  = "Das übergeordnete Element gibt es nicht mehr."
	syncWhyParentPerm  = "Dafür brauchst du „Infrastruktur bearbeiten“ am übergeordneten Element."
	syncWhyTwice       = "Eine Anlage mit diesem Namen gibt es hier mehrfach – bitte von Hand zuordnen."
	syncWhyNewBlocked  = "Die neue Anlage dafür lässt sich nicht anlegen."
	syncPropForeign    = "Anlage einer anderen Abteilung"
	syncPropForeignNew = "Neue Anlage in einer anderen Abteilung"
)

// syncPlanAsset: eine neue Anlage des Vorschlags nach jetzigem Stand.
type syncPlanAsset struct {
	Idx       int    // Platz im Vorschlag, ab 0
	Path      string // "" = die Person darf den Ort nicht sehen
	Label     string // Pfad oder neutraler Hinweis
	TypeLabel string
	ParentNew int    // Elternknoten ist selbst neu (Platz, ab 1)
	ParentID  string // vorhandener Elternknoten ("" = noch nicht angelegt)
	ExistsID  string // gibt es inzwischen
	OtherType string // … aber mit diesem anderen Typ: nur verwenden, wenn bewusst angehakt
	Stand     string // Fingerabdruck dazu, "" ohne OtherType
	Why       string // nicht wählbar
	Checked   bool
}

// syncPlanEntry: eine Nummer des Vorschlags nach jetzigem Stand.
type syncPlanEntry struct {
	Idx        int
	Kind       string
	KindLabel  string
	ForeignKey string
	Old        string // jetziges Ziel
	OldLabel   string // "" = nicht zugeordnet
	Target     string // vorhandenes Ziel ("" = neue Anlage, noch nicht angelegt)
	NewLabel   string
	Asset      int    // braucht diese neue Anlage (Platz, ab 1)
	Stand      string // Fingerabdruck des jetzigen Ziels
	Changed    bool   // seit dem Vorschlag geändert
	Done       bool   // steht schon so in der Liste
	Why        string
	Checked    bool
}

type syncMapPlan struct {
	Assets  []syncPlanAsset
	Entries []syncPlanEntry
	Changed int
}

// Open: gibt es noch etwas zu übernehmen?
func (pl *syncMapPlan) Open() bool {
	for _, e := range pl.Entries {
		if !e.Done && e.Why == "" {
			return true
		}
	}
	for _, a := range pl.Assets {
		if a.ExistsID == "" && a.Why == "" {
			return true
		}
	}
	return false
}

// syncStand: Fingerabdruck des Ziels einer Nummer, den das Formular mitschickt. So merkt
// das PDH, dass sich die Nummer seit dem Ansehen geändert hat, ohne eine fremde Kennung in
// die Seite zu schreiben.
func syncStand(proposalID string, idx int, target string) string {
	sum := sha256.Sum256([]byte(proposalID + "|" + strconv.Itoa(idx) + "|" + target))
	return hex.EncodeToString(sum[:8])
}

// syncMapPlanFor stellt den Vorschlag dem jetzigen Stand gegenüber: Was gibt es schon, was
// hat sich geändert, was darf die Person? Je Zeile gelten die Regeln des Speicherns der
// Liste (syncMayChangeAssetEntry: bisherige und neue Anlage bearbeiten) und für neue
// Anlagen infraParentAllowed (bearbeiten am Elternknoten).
func (h *Handler) syncMapPlanFor(ctx context.Context, q syncMapReader, r *http.Request, id string, prop *syncMapProposal, entries []extsync.MapEntry) (*syncMapPlan, error) {
	tree, err := h.syncLoadAssets(ctx, q, r)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	all, err := syncLoadOptions(ctx, q, syncCatalogNames)
	if err != nil {
		return nil, err
	}
	for _, o := range all {
		names[o.Value] = o.Label
	}
	open := map[[2]string]bool{}
	for kind, sql := range syncCatalogSQL {
		list, err := syncLoadOptions(ctx, q, sql)
		if err != nil {
			return nil, err
		}
		for _, o := range list {
			open[[2]string{kind, o.Value}] = true
		}
	}
	stored := map[[2]string]string{}
	for _, e := range entries {
		if e.Mapped() {
			stored[[2]string{e.Kind, e.ForeignKey}] = *e.TargetID
		}
	}

	pl := &syncMapPlan{}
	for i, a := range prop.Assets {
		t, _ := infraTypeOf(a.Type)
		pa := syncPlanAsset{Idx: i, TypeLabel: t.Label, ParentNew: a.ParentNew, ParentID: a.Parent, Label: syncPropForeignNew}
		if a.ParentNew > i {
			return nil, errors.New("vorschlag beschädigt: elternknoten nach der unteranlage")
		}
		var up *syncPlanAsset
		if a.ParentNew > 0 {
			up = &pl.Assets[a.ParentNew-1]
			pa.ParentID = up.ExistsID
		}
		if pa.ParentID == "" {
			if up == nil {
				return nil, errors.New("vorschlag beschädigt: neue anlage ohne elternknoten")
			}
			if up.Path != "" {
				pa.Path = up.Path + " › " + a.Name
			}
			if up.Why != "" {
				pa.Why = syncWhyNewBlocked
			}
		} else {
			parent := tree.nodes[pa.ParentID]
			var hits []*syncAssetNode
			if parent != nil {
				if parent.View {
					pa.Path = parent.Path + " › " + a.Name
				}
				hits = tree.child(parent.ID, a.Name)
			}
			switch {
			case parent == nil || !parent.Live:
				pa.Why = syncWhyParentGone
			case len(hits) > 1:
				pa.Why = syncWhyTwice
			case len(hits) == 1:
				pa.ExistsID = hits[0].ID
				if hits[0].Type != a.Type && hits[0].View { // Typ nur nennen, wenn die Person die Anlage sieht
					ot, _ := infraTypeOf(hits[0].Type)
					pa.OtherType, pa.Stand = ot.Label, syncStand(id, i, "a|"+hits[0].ID+"|"+hits[0].Type)
				}
				if !hits[0].Edit {
					pa.Why = syncWhyTarget
				}
			case !parent.Edit:
				pa.Why = syncWhyParentPerm
			}
		}
		if pa.Path != "" {
			pa.Label = pa.Path
		}
		pl.Assets = append(pl.Assets, pa)
	}

	assetLabel := func(id string) string {
		switch n := tree.nodes[id]; {
		case n == nil:
			return syncMapUnknownLabel
		case !n.View:
			return syncPropForeign
		default:
			return n.Path
		}
	}
	for i, e := range prop.Entries {
		if e.Asset > len(prop.Assets) || e.Asset == 0 && e.Target == "" {
			return nil, errors.New("vorschlag beschädigt: nummer ohne ziel")
		}
		pe := syncPlanEntry{Idx: i, Kind: e.Kind, KindLabel: extsync.MapKindLabel(e.Kind), ForeignKey: e.ForeignKey,
			Old: stored[[2]string{e.Kind, e.ForeignKey}], Target: e.Target, Asset: e.Asset}
		pe.Stand = syncStand(id, i, pe.Old)
		pe.Changed = pe.Old != e.Old
		if !syncMapIsAsset(e.Kind) {
			if pe.Old != "" {
				if pe.OldLabel = names[pe.Old]; pe.OldLabel == "" {
					pe.OldLabel = syncMapUnknownLabel
				}
			}
			if pe.NewLabel = names[e.Target]; pe.NewLabel == "" {
				pe.NewLabel = syncMapUnknownLabel
			}
			if !open[[2]string{e.Kind, e.Target}] {
				pe.Why = syncWhyCatalog
			}
		} else {
			if pe.Old != "" {
				pe.OldLabel = assetLabel(pe.Old)
			}
			if e.Asset > 0 {
				na := pl.Assets[e.Asset-1]
				pe.Target, pe.NewLabel = na.ExistsID, na.Label
				if na.Why != "" {
					pe.Why = syncWhyNewBlocked
					if na.ExistsID != "" {
						pe.Why = na.Why
					}
				}
			} else {
				pe.NewLabel = assetLabel(e.Target)
				if n := tree.nodes[e.Target]; n == nil || !n.Live || !n.Edit {
					pe.Why = syncWhyTarget
				}
			}
			if n := tree.nodes[pe.Old]; pe.Old != "" && (n != nil && !n.Edit || n == nil && !tree.editGone) {
				pe.Why = syncWhyOld
			}
		}
		if pe.Target != "" && pe.Target == pe.Old {
			pe.Done, pe.Changed, pe.Why = true, false, ""
		}
		if pe.Changed {
			pl.Changed++
		}
		pl.Entries = append(pl.Entries, pe)
	}
	return pl, nil
}

// ── Auswahl ─────────────────────────────────────────────────

// withoutCurrent: nur der Vorschlag selbst (Nummer, neues Ziel) – für Personen ohne Recht am
// Profil. Nichts von dem, was jetzt in der Liste steht oder sich seitdem geändert hat.
func (pl *syncMapPlan) withoutCurrent() {
	pl.Changed = 0
	for i, a := range pl.Assets {
		pl.Assets[i] = syncPlanAsset{Idx: a.Idx, Path: a.Path, Label: a.Label, TypeLabel: a.TypeLabel}
	}
	for i, e := range pl.Entries {
		pl.Entries[i] = syncPlanEntry{Idx: e.Idx, Kind: e.Kind, KindLabel: e.KindLabel, ForeignKey: e.ForeignKey, NewLabel: e.NewLabel}
	}
}

// syncMapSel: was die Person angehakt hat (Plätze im Vorschlag, ab 0) und welchen Stand
// sie dabei gesehen hat.
type syncMapSel struct {
	Assets, Entries   map[int]bool
	Stand, AssetStand map[int]string
}

// syncMapSelection liest das Formular: a = neue Anlage, e = Nummer, s_<n> und t_<n> = gesehener
// Stand der Nummer bzw. der vorhandenen Anlage mit anderem Typ.
func syncMapSelection(r *http.Request) *syncMapSel {
	sel := &syncMapSel{Assets: map[int]bool{}, Entries: map[int]bool{}, Stand: map[int]string{}, AssetStand: map[int]string{}}
	read := func(name string, into map[int]bool) {
		for _, v := range r.Form[name] {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				into[n] = true
			}
		}
	}
	read("a", sel.Assets)
	read("e", sel.Entries)
	for n := range sel.Entries {
		sel.Stand[n] = r.Form.Get("s_" + strconv.Itoa(n))
	}
	for n := range sel.Assets {
		sel.AssetStand[n] = r.Form.Get("t_" + strconv.Itoa(n))
	}
	return sel
}

// check setzt die Häkchen: ohne Auswahl alles Wählbare außer Nummern, die jemand seit dem
// Vorschlag geändert hat; mit Auswahl (nach einer Meldung) die der Person, ohne Nummern mit
// neuem Stand. Neue Anlagen, die dann keine Nummer mehr braucht, bleiben ohne Auswahl weg.
// Was an einer vorhandenen Anlage mit anderem Typ hängt, ist erst nach deren Häkchen gewählt.
func (pl *syncMapPlan) check(sel *syncMapSel) {
	need := map[int]bool{}
	doubt := make([]bool, len(pl.Assets)) // anderer Typ, nicht bewusst angehakt – oder darunter neu
	for i, a := range pl.Assets {
		switch {
		case a.OtherType != "":
			doubt[i] = sel == nil || !sel.Assets[i] || sel.AssetStand[i] != a.Stand
		case a.ExistsID == "" && a.ParentNew > 0:
			doubt[i] = doubt[a.ParentNew-1]
		}
	}
	for i := range pl.Entries {
		e := &pl.Entries[i]
		if e.Done || e.Why != "" {
			continue
		}
		if sel == nil {
			e.Checked = !e.Changed
		} else {
			e.Checked = sel.Entries[i] && sel.Stand[i] == e.Stand
		}
		if e.Asset > 0 && doubt[e.Asset-1] {
			e.Checked = false
		}
		for a := e.Asset; e.Checked && a > 0; a = pl.Assets[a-1].ParentNew {
			need[a] = true
		}
	}
	for i := range pl.Assets {
		a := &pl.Assets[i]
		switch {
		case a.Why != "" || doubt[i]:
		case a.OtherType != "":
			a.Checked = true // bewusst angehakt (doubt)
		default:
			a.Checked = a.ExistsID != "" || sel == nil && need[i+1] || sel != nil && sel.Assets[i]
		}
	}
}

var (
	errSyncMapForbidden = errors.New("Nichts gespeichert – mindestens eine angehakte Zeile darfst du nicht (mehr) ändern. Die Seite zeigt den jetzigen Stand.")
	errSyncMapConflict  = errors.New("Nichts gespeichert – inzwischen hat jemand Nummern geändert. Sie sind nicht mehr angehakt und zeigen den jetzigen Stand; bei Bedarf wieder anhaken und noch einmal übernehmen.")
	errSyncMapType      = errors.New("Nichts gespeichert – eine der neuen Anlagen gibt es inzwischen mit einem anderen Typ. Sie und ihre Nummern sind nicht mehr angehakt; soll die vorhandene Anlage verwendet werden, bewusst anhaken und noch einmal übernehmen.")
	errSyncMapNothing   = errors.New("Nichts gespeichert – es ist nichts angehakt, das sich übernehmen lässt.")
	errSyncMapProfile   = errors.New("Das Abgleich-Profil gibt es nicht mehr.")
	errSyncMapRight     = errors.New("Keine Berechtigung: dafür brauchst du das Recht „Abgleich einrichten“ am Profil")
	errSyncMapSource    = errors.New("Nichts gespeichert – das Profil hat noch keine Quelle.")
)

// choose prüft die Auswahl gegen den Stand: welche Anlagen angelegt oder verwendet (use) und
// welche Nummern geschrieben werden. Abgewählte neue Anlagen nehmen ihre Unteranlagen und
// Nummern mit (dropped). Eine nicht erlaubte Zeile lehnt alles ab.
func (pl *syncMapPlan) choose(sel *syncMapSel) (use []bool, todo []int, dropped int, err error) {
	for i := range sel.Assets {
		if i >= len(pl.Assets) {
			return nil, nil, 0, errSyncMapForbidden
		}
	}
	for i := range sel.Entries {
		if i >= len(pl.Entries) {
			return nil, nil, 0, errSyncMapForbidden
		}
	}
	use = make([]bool, len(pl.Assets))
	work, otherType := false, false
	for i, a := range pl.Assets {
		// den Elternknoten braucht nur, was wirklich neu entsteht
		if !sel.Assets[i] || a.ExistsID == "" && a.ParentNew > 0 && !use[a.ParentNew-1] {
			continue
		}
		if a.Why != "" {
			if a.ExistsID != "" {
				continue // gibt es schon: nichts anzulegen, die Nummern prüfen sich selbst
			}
			return nil, nil, 0, errSyncMapForbidden
		}
		use[i] = true
		work = work || a.ExistsID == ""
		otherType = otherType || sel.AssetStand[i] != a.Stand
	}
	conflict := false
	for i, e := range pl.Entries {
		if !sel.Entries[i] || e.Done {
			continue
		}
		if e.Why != "" {
			return nil, nil, 0, errSyncMapForbidden
		}
		if e.Asset > 0 && !use[e.Asset-1] {
			dropped++
			continue
		}
		conflict = conflict || sel.Stand[i] != e.Stand
		todo = append(todo, i)
	}
	switch {
	case otherType:
		return nil, nil, 0, errSyncMapType
	case conflict:
		return nil, nil, 0, errSyncMapConflict
	case !work && len(todo) == 0:
		return nil, nil, 0, errSyncMapNothing
	}
	return use, todo, dropped, nil
}

// ── Übernehmen ──────────────────────────────────────────────

// applySyncMap übernimmt den Vorschlag (applySyncMapOnce). Trifft die Transaktion auf eine
// Verklemmung, bricht PostgreSQL sie ganz ab (40P01) – dann genau ein zweiter Versuch.
func (h *Handler) applySyncMap(r *http.Request, p *mcpProposalRow, sel *syncMapSel) (*syncMapPropResult, error) {
	res, err := h.applySyncMapOnce(r, p, sel)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "40P01" {
		componentLog("mcp").Warn().Str("vorschlag", p.ID).Msg("mcp: verklemmung beim übernehmen – zweiter versuch")
		return h.applySyncMapOnce(r, p, sel)
	}
	return res, err
}

// applySyncMapOnce legt die angehakten Anlagen an und ändert die angehakten Nummern – in einer
// Transaktion und nur einmal (auch bei zwei gleichzeitigen Klicks). Erst wird gesperrt, dann
// geprüft: der Vorschlag, das Profil, seine Listen und alle betroffenen Anlagen. Eine
// gesperrte Anlage kann niemand ausblenden oder verschieben, und niemand legt darunter eine
// gleichnamige an. Aufruf unter withTreeLock wie beim Verschieben.
func (h *Handler) applySyncMapOnce(r *http.Request, p *mcpProposalRow, sel *syncMapSel) (*syncMapPropResult, error) {
	ctx := r.Context()
	userID := nullID(getUser(r).ID)
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `UPDATE mcp_proposals SET applied_at = now(), applied_by = $2
		WHERE id = $1::uuid AND kind = $3 AND applied_at IS NULL AND expires_at > now()`, p.ID, userID, mcpProposalSyncMap)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, errMCPProposalGone
	}
	prop := *p.Map
	prof, err := extsync.LockProfileTx(ctx, tx, prop.ProfileID)
	switch {
	case errors.Is(err, extsync.ErrNotFound):
		return nil, errSyncMapProfile
	case err != nil:
		return nil, err
	case !h.syncCanDept(r, permSyncEdit, mcpSyncDeptOf(prof)):
		return nil, errSyncMapRight
	case prof.SourceTable == "":
		return nil, errSyncMapSource
	}
	entries, err := extsync.LockMapEntriesTx(ctx, tx, prof.ID)
	if err != nil {
		return nil, err
	}
	plan, err := h.syncMapPlanLocked(ctx, tx, r, p.ID, &prop, entries)
	if err != nil {
		return nil, err
	}
	use, todo, dropped, err := plan.choose(sel)
	if err != nil {
		return nil, err
	}

	res := &syncMapPropResult{Dropped: dropped}
	ids := make([]string, len(plan.Assets))
	madeUnder := map[string][]string{}
	var parents []string
	history := func(id, action, name, msg string) error {
		_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
			VALUES ('infrastructure', $1::uuid, $2, '', '', $3, $4, $5)`, id, action, name, msg, userID)
		return err
	}
	for i, a := range plan.Assets {
		if !use[i] {
			continue
		}
		if a.ExistsID != "" {
			ids[i] = a.ExistsID
			continue
		}
		parent := a.ParentID
		if parent == "" {
			parent = ids[a.ParentNew-1]
		}
		na := prop.Assets[i]
		if ids[i], err = infrastructure.CreateChildTx(ctx, tx, &parent, na.Name, infrastructure.InfraType(na.Type)); err != nil {
			return nil, fmt.Errorf("anlage anlegen: %w", err)
		}
		if err := history(ids[i], "create", na.Name, a.TypeLabel+" angelegt (KI-Vorschlag)"); err != nil {
			return nil, err
		}
		if len(madeUnder[parent]) == 0 {
			parents = append(parents, parent)
		}
		madeUnder[parent] = append(madeUnder[parent], "„"+na.Name+"“")
		res.Assets = append(res.Assets, syncPropDoneAsset{ID: ids[i], Type: na.Type})
	}
	for _, id := range parents {
		if err := history(id, "update", "", "KI-Vorschlag: "+strings.Join(madeUnder[id], ", ")+" angelegt"); err != nil {
			return nil, err
		}
	}
	var writes []extsync.MapTargetWrite
	for _, i := range todo {
		e := plan.Entries[i]
		target := e.Target
		if e.Asset > 0 {
			target = ids[e.Asset-1]
		}
		writes = append(writes, extsync.MapTargetWrite{Kind: e.Kind, ForeignKey: e.ForeignKey, TargetID: target})
		res.Entries = append(res.Entries, syncPropDoneEntry{Kind: e.Kind, ForeignKey: e.ForeignKey, Old: e.Old, Target: target})
	}
	if err := extsync.SetMapTargetsTx(ctx, tx, prof.ID, writes); err != nil {
		return nil, err
	}
	prop.Result = res
	payload, err := json.Marshal(prop)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE mcp_proposals SET payload = $2 WHERE id = $1::uuid`, p.ID, payload); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

// syncMapPlanLocked: syncMapPlanFor unter Zeilensperren. Gesperrt werden die Elternknoten
// neuer Anlagen, die verwendeten Anlagen und die Katalogeinträge; kommt dabei eine weitere
// Anlage ans Licht (eine neue gibt es inzwischen), wird auch sie gesperrt und neu geprüft.
func (h *Handler) syncMapPlanLocked(ctx context.Context, tx pgx.Tx, r *http.Request, id string, prop *syncMapProposal, entries []extsync.MapEntry) (*syncMapPlan, error) {
	catalog := []string{}
	for _, e := range prop.Entries {
		if !syncMapIsAsset(e.Kind) {
			catalog = append(catalog, e.Target)
		}
	}
	for _, table := range []string{"categories", "downtime_reasons", "setup_reasons"} {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM `+table+` WHERE id = ANY($1::uuid[]) ORDER BY id FOR SHARE`, catalog); err != nil {
			return nil, err
		}
	}
	locked := map[string]bool{}
	for {
		plan, err := h.syncMapPlanFor(ctx, tx, r, id, prop, entries)
		if err != nil {
			return nil, err
		}
		var add []string
		need := func(id string) {
			if id != "" && !locked[id] {
				locked[id] = true
				add = append(add, id)
			}
		}
		for _, a := range plan.Assets {
			need(a.ParentID)
			need(a.ExistsID)
		}
		for _, e := range plan.Entries {
			if syncMapIsAsset(e.Kind) {
				need(e.Target)
			}
		}
		if len(add) == 0 {
			return plan, nil
		}
		sort.Strings(add)
		if _, err := tx.Exec(ctx, `SELECT 1 FROM infrastructure WHERE id = ANY($1::uuid[]) ORDER BY id FOR UPDATE`, add); err != nil {
			return nil, err
		}
	}
}

// ── Seite ───────────────────────────────────────────────────

// MCPSyncMapData: Seite „KI-Vorschlag“ für Unteranlagen und Zuordnungsliste
// (mcp_syncmap.gohtml).
type MCPSyncMapData struct {
	BaseData
	P          *mcpProposalRow
	V          *syncMapProposal
	Profile    *extsync.Profile // nil = gelöscht
	StateLabel string
	Running    bool // scharf: hält nach dem Übernehmen an
	Plan       *syncMapPlan
	Assets     []syncPlanAsset // nach dem Übernehmen: angelegt
	Entries    []syncPlanEntry // nach dem Übernehmen: geändert
	Pending    bool
	Expired    bool
	CanEdit    bool // „Abgleich einrichten“ am Profil
	CanApply   bool
	CanView    bool // Knopf „Zum Abgleich“
	CanList    bool // Verweis auf die Liste „KI-Vorschläge“
	Error      string
}

func (h *Handler) renderSyncMapProposal(w http.ResponseWriter, r *http.Request, p *mcpProposalRow, status int, sel *syncMapSel, errText string) {
	ctx := r.Context()
	d := MCPSyncMapData{BaseData: h.baseData(r, "mcp-proposals", "KI-Vorschlag", "KI-Zugang (MCP)"), CanList: h.canOpenMCPProposals(r), P: p, V: p.Map, Profile: p.Profile, Error: errText,
		Pending: p.AppliedAt == nil}
	d.Expired = d.Pending && time.Now().After(p.Expires)
	if p.Profile != nil {
		d.CanEdit = h.syncCanDept(r, permSyncEdit, mcpSyncDeptOf(p.Profile))
		d.CanView = h.syncCanDept(r, permSyncView, mcpSyncDeptOf(p.Profile))
		if d.CanEdit {
			d.StateLabel, _ = syncStateLabel(p.Profile.State)
			d.Running = p.Profile.State == extsync.StateArmed
		}
	}
	fail := func(err error) {
		componentLog("mcp").Error().Err(err).Str("vorschlag", p.ID).Msg("mcp: zuordnungs-vorschlag anzeigen")
		http.Error(w, "Der Vorschlag konnte nicht gelesen werden", http.StatusInternalServerError)
	}
	if d.Pending || !d.CanEdit {
		var entries []extsync.MapEntry
		if d.CanEdit { // sonst nur der Vorschlag – die jetzige Liste wird gar nicht gelesen
			var err error
			if entries, err = h.syncStore().ListMapEntries(ctx, p.Profile.ID, ""); err != nil {
				fail(err)
				return
			}
		}
		plan, err := h.syncMapPlanFor(ctx, h.db, r, p.ID, p.Map, entries)
		if err != nil {
			fail(err)
			return
		}
		if d.CanEdit {
			plan.check(sel)
			d.CanApply = !d.Expired && plan.Open()
		} else {
			plan.withoutCurrent()
		}
		d.Plan = plan
	} else if err := h.syncMapDone(ctx, r, &d); err != nil {
		fail(err)
		return
	}
	d.translateLabels()
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "mcp_syncmap", d)
}

// translateLabels übersetzt die neutralen Hinweise unter den Zielen. Namen von Anlagen und
// Katalogeinträgen bleiben, auch wenn sie zufällig ein Wort der Oberfläche sind.
func (d *MCPSyncMapData) translateLabels() {
	fix := func(s *string) {
		switch *s {
		case syncPropForeign, syncPropForeignNew, syncMapUnknownLabel:
			*s = tr(d.Lang, *s)
		}
	}
	for _, list := range [][]syncPlanAsset{d.Plan.assets(), d.Assets} {
		for i := range list {
			fix(&list[i].Label)
		}
	}
	for _, list := range [][]syncPlanEntry{d.Plan.entries(), d.Entries} {
		for i := range list {
			fix(&list[i].OldLabel)
			fix(&list[i].NewLabel)
		}
	}
}

func (pl *syncMapPlan) assets() []syncPlanAsset {
	if pl == nil {
		return nil
	}
	return pl.Assets
}

func (pl *syncMapPlan) entries() []syncPlanEntry {
	if pl == nil {
		return nil
	}
	return pl.Entries
}

// syncMapDone: was beim Übernehmen geschehen ist, mit den Rechten der Person.
func (h *Handler) syncMapDone(ctx context.Context, r *http.Request, d *MCPSyncMapData) error {
	if d.V.Result == nil {
		return nil
	}
	tree, err := h.syncLoadAssets(ctx, h.db, r)
	if err != nil {
		return err
	}
	all, err := syncLoadOptions(ctx, h.db, syncCatalogNames)
	if err != nil {
		return err
	}
	names := map[string]string{"": ""}
	for _, o := range all {
		names[o.Value] = o.Label
	}
	label := func(kind, id string) string {
		if n := tree.nodes[id]; syncMapIsAsset(kind) && n != nil {
			if !n.View {
				return syncPropForeign
			}
			return n.Path
		}
		if l, ok := names[id]; ok {
			return l
		}
		return syncMapUnknownLabel
	}
	for _, a := range d.V.Result.Assets {
		t, _ := infraTypeOf(a.Type)
		d.Assets = append(d.Assets, syncPlanAsset{Label: label(extsync.KindAsset, a.ID), TypeLabel: t.Label})
	}
	for _, e := range d.V.Result.Entries {
		d.Entries = append(d.Entries, syncPlanEntry{Kind: e.Kind, KindLabel: extsync.MapKindLabel(e.Kind), ForeignKey: e.ForeignKey,
			OldLabel: label(e.Kind, e.Old), NewLabel: label(e.Kind, e.Target)})
	}
	return nil
}

// MCPSyncMapApplyWeb: POST /ki-vorschlag/{id}/uebernehmen – „Abgleich einrichten“ am Profil
// (auch in gateRules), je Zeile die Rechte an den Anlagen.
func (h *Handler) MCPSyncMapApplyWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.mcpProposalFromRequest(w, r)
	if !ok {
		return
	}
	if p.Kind != mcpProposalSyncMap {
		http.Error(w, "Vorschlag nicht gefunden", http.StatusNotFound)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	sel := syncMapSelection(r)
	switch {
	case p.AppliedAt != nil:
		h.renderSyncMapProposal(w, r, p, http.StatusConflict, nil, "Der Vorschlag ist bereits übernommen.")
		return
	case time.Now().After(p.Expires):
		h.renderSyncMapProposal(w, r, p, http.StatusGone, sel, "Der Vorschlag ist abgelaufen – bitte die KI einen neuen machen lassen.")
		return
	case h.Mirror().On:
		h.renderSyncMapProposal(w, r, p, http.StatusServiceUnavailable, sel, "Dieser Server ist der Spiegel und nimmt keine Änderungen an – bitte die gemeinsame Adresse des PDH nutzen.")
		return
	case h.MaintLocked():
		h.renderSyncMapProposal(w, r, p, http.StatusServiceUnavailable, sel, "Wartung läuft – bitte nach der Wartung übernehmen.")
		return
	}
	res, err := withTreeLock(func() (*syncMapPropResult, error) { return h.applySyncMap(r, p, sel) })
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, errSyncMapForbidden), errors.Is(err, errSyncMapRight):
			status = http.StatusForbidden
		case errors.Is(err, errSyncMapConflict), errors.Is(err, errSyncMapType), errors.Is(err, errSyncMapProfile), errors.Is(err, errSyncMapSource):
			status = http.StatusConflict
		case errors.Is(err, errSyncMapNothing):
			status = http.StatusBadRequest
		case errors.Is(err, errMCPProposalGone):
			status, err = http.StatusConflict, errors.New("Der Vorschlag ist inzwischen übernommen, verworfen oder abgelaufen.")
		default:
			componentLog("mcp").Error().Err(err).Str("vorschlag", p.ID).Msg("mcp: zuordnungs-vorschlag übernehmen")
			err = errors.New("Nichts gespeichert – beim Übernehmen ist ein Fehler aufgetreten. Bitte noch einmal versuchen.")
		}
		// neu lesen: die Seite zeigt den jetzigen Stand (übernommen, Profil weg, Zustand)
		if now, lerr := h.loadMCPProposal(r.Context(), p.ID); lerr == nil {
			p = now
		}
		h.renderSyncMapProposal(w, r, p, status, sel, err.Error())
		return
	}
	componentLog("abgleich").Info().Str("profil", p.Map.ProfileID).Str("benutzer", getUser(r).ID).Str("vorschlag", p.ID).
		Int("anlagen", len(res.Assets)).Int("nummern", len(res.Entries)).Msg("ki-vorschlag für zuordnungsliste übernommen")
	if !h.syncCan(r, permSyncView, p.Map.ProfileID) {
		http.Redirect(w, r, "/ki-vorschlag/"+p.ID, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, syncBack(p.Map.ProfileID, "maps", syncMapAppliedText(res), "")+"&ki=1", http.StatusSeeOther)
}

// syncMapAppliedText: Ergebnis als Satz für die Seite des Profils.
func syncMapAppliedText(res *syncMapPropResult) string {
	var parts []string
	if n := len(res.Assets); n > 0 {
		parts = append(parts, syncCountAssets(n)+" angelegt")
	}
	if n := len(res.Entries); n > 0 {
		parts = append(parts, syncCountNumbers(n)+" zugeordnet")
	}
	msg := "KI-Vorschlag übernommen: " + strings.Join(parts, ", ") + "."
	switch {
	case res.Dropped == 1:
		msg += " 1 Nummer entfiel, weil ihre neue Anlage abgewählt war."
	case res.Dropped > 1:
		msg += fmt.Sprintf(" %d Nummern entfielen, weil ihre neue Anlage abgewählt war.", res.Dropped)
	}
	if len(res.Entries) > 0 {
		msg += " Das Profil steht jetzt auf Entwurf – bitte neu testen und wieder scharf schalten."
	}
	return msg
}

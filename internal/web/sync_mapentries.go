package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/extsync"
)

// Abgleich mit Fremdsystemen – Zuordnungslisten (Entwurf 3.3–3.5). Je Art gibt
// es eine Liste von der Nummer des Fremdsystems auf einen PDH-Eintrag: Anlage,
// Anlagenteil, Kategorie, Stillstandsgrund. Modell, Speicher und das Auflösen im
// Lauf stehen in internal/modules/extsync (mapentries.go); hier nur Anzeige und
// das Formular im Schritt „Zuordnungen“.

// syncMapEntrySlots: so viele leere Zeilen zeigt jede Liste zum Nachtragen.
const syncMapEntrySlots = 3

// syncMapMaxRows: Obergrenze beim Einlesen des Formulars (Schutz vor Rieseneingaben).
const syncMapMaxRows = 500

// syncMapEntryRow ist eine Zeile einer Zuordnungsliste.
type syncMapEntryRow struct {
	Foreign string // Nummer oder Text im Fremdsystem
	Target  string // PDH-Kennung; leer = nicht zugeordnet
	SeenAt  string // „zuletzt gesehen am …“, leer wenn nie gesehen
	New     bool   // leere Zeile zum Nachtragen
	// Current: der Wert, den das Formular ohne Eingriff zurückschickt (die
	// gespeicherte Zuordnung oder der Vorschlag); CurrentLabel sein Anzeigename.
	Current      string
	CurrentLabel string
	// TargetMissing: die gespeicherte Zuordnung steht nicht in der Auswahl (z. B.
	// ausgeblendete Anlage, Anlage einer fremden Abteilung, inaktive Kategorie).
	// Sie wird trotzdem als gewählt angezeigt und beim Speichern nicht verworfen.
	TargetMissing bool
	// TargetForeign: die gespeicherte Anlage liegt in einer Abteilung, in der die
	// Person die Infrastruktur nicht sehen darf. Gezeigt wird dann nur ein
	// neutraler Hinweis statt des Pfades; die Kennung bleibt erhalten.
	TargetForeign bool
	// Suggested: Vorschlag nach dem Namen (Entwurf 3.3/3.4). Nur gesetzt, wenn
	// die Zeile noch nicht zugeordnet ist und genau ein Eintrag passt.
	Suggested        string
	SuggestedLabel   string
	SuggestedIsExact bool // Name stimmt genau (sonst nur ähnlich)
	// Assign: Zuständigkeit des Eintrags (nur Liste „Kategorie“, Migration 245):
	// überschreibt beim Anlegen die Vorgabe der Kategorie.
	Assign []assignPick
}

// syncMapAssignNames: Feldnamen der Zuständigkeit einer Zeile der Liste „Kategorie“.
func syncMapAssignNames(kind string, i int) [3]string {
	at := "_" + kind + "_" + strconv.Itoa(i)
	return [3]string{"m_ag" + at, "m_au" + at, "m_ar" + at}
}

// syncMapAssign: gespeicherte Zuständigkeit eines Eintrags.
func syncMapAssign(e extsync.MapEntry) assignValues {
	return assignValues{Group: derefStr(e.GroupID), User: derefStr(e.UserID), Responsible: derefStr(e.ResponsibleID)}
}

// syncMapKindView ist eine Zuordnungsliste samt Auswahl der PDH-Einträge.
type syncMapKindView struct {
	Kind    string
	Label   string
	Rows    []syncMapEntryRow
	Targets []syncOption
	// Count: so viele Zeilen stehen im Formular (gespeicherte und freie). Er
	// reist als verstecktes Feld mit, damit das Einlesen ohne Raten auskommt.
	Count    int
	Unmapped int // Nummern ohne Zuordnung (nur gesehen)
	// CanCreate: in dieser Liste darf ein fehlender Eintrag gleich angelegt
	// werden (nur Kategorie, Recht „Kategorien verwalten“).
	CanCreate bool
	// Tree: Auswahl über den Infrastruktur-Baum (Anlage, Anlagenteil) statt
	// über eine flache Liste.
	Tree bool
	// Assign: die Zeilen tragen eine Zuständigkeit (Liste „Kategorie“).
	// AssignGroups/AssignUsers: die Auswahllisten EINMAL je Seite (nur mit
	// Bearbeiten-Recht); die Zeilen setzen sie beim Aufklappen ein.
	Assign                    bool
	AssignGroups, AssignUsers []syncOption
}

// syncMapIsAsset: Arten, deren Ziel eine Anlage im Infrastruktur-Baum ist.
func syncMapIsAsset(kind string) bool {
	return kind == extsync.KindAsset || kind == extsync.KindAssetPart
}

// syncMapKindUsed: Die Liste „Rüstgrund“ erscheint nur, wenn das Profil Rüstzeiten
// anlegen kann (Regel-Liste) oder schon Einträge hat; die übrigen Listen immer.
func syncMapKindUsed(p *extsync.Profile, kind string, entries []extsync.MapEntry) bool {
	if kind != extsync.KindSetupReason {
		return true
	}
	rules, def := p.EffectiveRules()
	for _, k := range extsync.RuleKinds(rules, def) {
		if k == extsync.RefSetup {
			return true
		}
	}
	for _, e := range entries {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

// syncMapKinds baut die Zuordnungslisten des Profils (Rüstgrund nur bei Bedarf). Ohne Datenbank (Tests)
// bleibt die Liste leer. canEdit: die Person darf das Profil einrichten – nur dann
// werden die Auswahllisten der Zuständigkeit geladen.
func (h *Handler) syncMapKinds(ctx context.Context, r *http.Request, p *extsync.Profile, canEdit bool) []syncMapKindView {
	if h.db == nil || p == nil {
		return nil
	}
	entries, err := h.syncStore().ListMapEntries(ctx, p.ID, "")
	if err != nil {
		componentLog("abgleich").Error().Err(err).Str("profil", p.ID).Msg("zuordnungslisten laden")
		return nil
	}
	targets := h.syncMapTargets(ctx, r)
	canCreateCategory := h.hasPermHook != nil || h.rbac != nil
	if canCreateCategory {
		canCreateCategory = h.canManageCategories(r)
	}
	// Pfade der zugeordneten Anlagen, die nicht in der Auswahl stehen – aber nur
	// solcher, die die Person sehen darf. Pfade fremder Abteilungen werden gar
	// nicht erst gelesen; die Zeile zeigt dann einen neutralen Hinweis.
	inAssetList := map[string]bool{}
	for _, o := range targets[extsync.KindAsset] {
		inAssetList[o.Value] = true
	}
	foreign := map[string]bool{}
	var assetIDs []string
	for _, e := range entries {
		if !syncMapIsAsset(e.Kind) || !e.Mapped() {
			continue
		}
		id := *e.TargetID
		if inAssetList[id] || foreign[id] {
			continue
		}
		if !h.syncMayViewAsset(r, id) {
			foreign[id] = true
			continue
		}
		assetIDs = append(assetIDs, id)
	}
	assetLabels := h.syncMapAssetLabels(ctx, assetIDs)
	// Personen und Gruppen für die Zuständigkeit der Liste „Kategorie“: die
	// Listen nur mit Bearbeiten-Recht, die Namen gespeicherter Werte außerhalb
	// davon in einer Abfrage.
	var assignSet assignOptionSet
	if canEdit {
		assignSet = h.assignOptionSetFor(r)
	}
	var stored []assignValues
	for _, e := range entries {
		if e.Kind == extsync.KindCategory {
			stored = append(stored, syncMapAssign(e))
		}
	}
	assignNames := h.assignLabels(ctx, assignMissingIDs(assignSet, stored...))
	out := make([]syncMapKindView, 0, len(extsync.MapKinds))
	for _, kind := range extsync.MapKinds {
		if !syncMapKindUsed(p, kind, entries) {
			continue
		}
		v := syncMapKindView{Kind: kind, Label: extsync.MapKindLabel(kind), Targets: targets[kind],
			CanCreate: kind == extsync.KindCategory && canCreateCategory, Tree: syncMapIsAsset(kind),
			Assign: kind == extsync.KindCategory}
		if v.Assign {
			v.AssignGroups, v.AssignUsers = assignSet.Groups, assignSet.Users
		}
		for _, e := range entries {
			if e.Kind != kind {
				continue
			}
			row := syncMapEntryRow{Foreign: e.ForeignKey}
			if e.Mapped() {
				row.Target = *e.TargetID
				row.Current = row.Target
				label, inList := syncOptionFind(v.Targets, row.Target)
				if !inList && v.Tree {
					if foreign[row.Target] {
						label, row.TargetForeign = syncMapForeignLabel, true
					} else {
						label = assetLabels[row.Target]
					}
				}
				if label == "" {
					label = syncMapUnknownLabel
				}
				row.CurrentLabel, row.TargetMissing = label, !inList
			} else {
				v.Unmapped++
				row.Suggested, row.SuggestedLabel, row.SuggestedIsExact = syncMapSuggest(e.ForeignKey, v.Targets)
				row.Current, row.CurrentLabel = row.Suggested, row.SuggestedLabel
			}
			if e.SeenAt != nil {
				row.SeenAt = e.SeenAt.Local().Format("02.01.2006 15:04")
			}
			if v.Assign {
				row.Assign = assignPicks(syncMapAssignNames(kind, len(v.Rows)), syncMapAssign(e), assignSet, assignNames, true)
			}
			v.Rows = append(v.Rows, row)
		}
		for i := 0; i < syncMapEntrySlots; i++ {
			row := syncMapEntryRow{New: true}
			if v.Assign {
				row.Assign = assignPicks(syncMapAssignNames(kind, len(v.Rows)), assignValues{}, assignSet, nil, true)
			}
			v.Rows = append(v.Rows, row)
		}
		v.Count = len(v.Rows)
		out = append(out, v)
	}
	return out
}

// syncMapUnknownLabel: Anzeige einer Zuordnung, deren Ziel es nicht mehr gibt.
const syncMapUnknownLabel = "unbekannter Eintrag"

// syncMapForeignLabel: Anzeige einer Zuordnung auf eine Anlage, die die Person
// nicht sehen darf (Abteilung). Die Vorlage übersetzt den Text mit {{t}}.
const syncMapForeignLabel = "Anlage einer anderen Abteilung – bleibt erhalten"

// syncMayViewAsset: darf die Person die Anlage sehen („Infrastruktur ansehen“
// oder „bearbeiten“ in der Abteilung der Anlage)? Sonst bleibt ihr Pfad verborgen.
func (h *Handler) syncMayViewAsset(r *http.Request, id string) bool {
	switch {
	case h.assetGuardHook != nil: // nur Tests: Prüfung je Anlage
		return h.assetGuardHook(r, "infrastructure.view", id) || h.assetGuardHook(r, "infrastructure.edit", id)
	case h.hasPermHook != nil: // nur Tests
		return h.hasPermHook(r, "infrastructure.view") || h.hasPermHook(r, "infrastructure.edit")
	case h.rbac != nil:
		return h.hasPermRec(r, "infrastructure.view", "infrastructure", id) ||
			h.hasPermRec(r, "infrastructure.edit", "infrastructure", id)
	}
	return true
}

// syncOptionFind: Anzeigename der Kennung und ob sie in der Auswahl steht.
func syncOptionFind(opts []syncOption, value string) (string, bool) {
	for _, o := range opts {
		if o.Value == value {
			return o.Label, true
		}
	}
	return "", false
}

// syncMapAssetLabels liest die Pfade der angegebenen Anlagen (auch ausgeblendeter).
func (h *Handler) syncMapAssetLabels(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	if h.db == nil || len(ids) == 0 {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT i.id::text, `+assetPathExpr("i.id")+`
		FROM infrastructure i WHERE i.id = ANY($1::uuid[])`, ids)
	if err != nil {
		componentLog("abgleich").Error().Err(err).Msg("zuordnungsziele (Anlagenpfade) laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, label string
		if rows.Scan(&id, &label) == nil {
			out[id] = label
		}
	}
	return out
}

// syncMapSuggest schlägt zu einer Nummer oder einem Namen den passenden
// PDH-Eintrag vor (Entwurf 3.3: „das PDH schlägt nach dem Namen vor“). Nur wenn
// der Fremdwert ein Name ist, kann das gelingen – bei einer reinen Nummer bleibt
// der Vorschlag leer. Passen mehrere Einträge genau, wird nichts vorgeschlagen
// (kein Raten).
func syncMapSuggest(foreign string, targets []syncOption) (value, label string, exact bool) {
	needle := syncMapNorm(foreign)
	if needle == "" {
		return "", "", false
	}
	var strong, weak []syncOption
	for _, t := range targets {
		norm := syncMapNorm(t.Label)
		leaf := syncMapNorm(syncMapLeaf(t.Label))
		switch {
		case norm == needle || leaf == needle:
			strong = append(strong, t)
		case leaf != "" && (strings.HasPrefix(leaf, needle) || strings.Contains(leaf, needle)):
			weak = append(weak, t)
		}
	}
	if len(strong) == 1 {
		return strong[0].Value, strong[0].Label, true
	}
	if len(strong) == 0 && len(weak) == 1 {
		return weak[0].Value, weak[0].Label, false
	}
	return "", "", false
}

// syncMapLeaf: der letzte Abschnitt eines Pfades („Halle 1 › Presse“ → „Presse“).
func syncMapLeaf(label string) string {
	if i := strings.LastIndex(label, "›"); i >= 0 {
		return strings.TrimSpace(label[i+len("›"):])
	}
	return label
}

// syncMapNorm: Vergleichsform eines Namens (Kleinschreibung, einfache Leerzeichen).
func syncMapNorm(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

// syncMapTargets liest die PDH-Einträge, auf die eine Nummer zeigen darf. Bei
// Anlagen nur solche, die die Person bearbeiten darf (Entwurf 3.3).
func (h *Handler) syncMapTargets(ctx context.Context, r *http.Request) map[string][]syncOption {
	out := map[string][]syncOption{}
	if h.db == nil {
		return out
	}
	assets := h.syncMapAssets(ctx, r)
	out[extsync.KindAsset] = assets
	out[extsync.KindAssetPart] = assets
	out[extsync.KindCategory] = h.syncMapQuery(ctx, `SELECT id::text, name FROM categories
		WHERE active ORDER BY sort_order, lower(name) LIMIT 2000`)
	out[extsync.KindDowntimeReason] = h.syncMapQuery(ctx, `SELECT id::text, name FROM downtime_reasons
		WHERE active ORDER BY sort, lower(name) LIMIT 500`)
	// Rüstgrund: nur Gründe der Rüstzeit (Ordnung & Sauberkeit hat ihren eigenen Grund).
	out[extsync.KindSetupReason] = h.syncMapQuery(ctx, `SELECT id::text, name FROM setup_reasons
		WHERE active AND grp = 'setup' ORDER BY sort, lower(name) LIMIT 500`)
	return out
}

// syncMapAssets liest die Anlagen mit Pfad und lässt nur solche übrig, die die
// Person bearbeiten darf (Entwurf 3.3: „als Ziel kommen nur Anlagen in Frage, die
// diese Person bearbeiten darf“). Die Entscheidung wird je Abteilungssatz einmal
// getroffen, nicht je Anlage.
func (h *Handler) syncMapAssets(ctx context.Context, r *http.Request) []syncOption {
	rows, err := h.db.Query(ctx, `SELECT i.id::text, `+assetPathExpr("i.id")+`,
		COALESCE((SELECT string_agg(d.department_id::text, ',') FROM infrastructure_department d
			WHERE d.infrastructure_id = i.id), '')
		FROM infrastructure i WHERE i.hidden_at IS NULL ORDER BY 2 LIMIT 2000`)
	if err != nil {
		componentLog("abgleich").Error().Err(err).Msg("zuordnungsziele (Anlagen) laden")
		return nil
	}
	defer rows.Close()
	// Ohne Rechtedienst (nur in Tests) gibt es nichts zu prüfen.
	check := h.hasPermHook != nil || h.rbac != nil
	allowed := map[string]bool{}
	var out []syncOption
	for rows.Next() {
		var id, label, depts string
		if rows.Scan(&id, &label, &depts) != nil {
			continue
		}
		ok, seen := allowed[depts]
		if !seen {
			switch {
			case !check:
				ok = true
			case h.hasPermHook != nil: // nur Tests: kein Rechtedienst für Abteilungen
				ok = h.hasPermHook(r, "infrastructure.edit")
			case depts == "":
				ok = h.hasPerm(r, "infrastructure.edit")
			default:
				ok = h.hasPermIn(r, "infrastructure.edit", strings.Split(depts, ","))
			}
			allowed[depts] = ok
		}
		if ok {
			out = append(out, syncOption{Value: id, Label: label})
		}
	}
	return out
}

// syncMapQuery liest Kennung und Anzeigename für eine Auswahlliste. Fehler
// ergeben eine leere Liste – die Seite bleibt bedienbar.
func (h *Handler) syncMapQuery(ctx context.Context, query string) []syncOption {
	rows, err := h.db.Query(ctx, query)
	if err != nil {
		componentLog("abgleich").Error().Err(err).Msg("zuordnungsziele laden")
		return nil
	}
	defer rows.Close()
	var out []syncOption
	for rows.Next() {
		var id, label string
		if rows.Scan(&id, &label) != nil {
			continue
		}
		out = append(out, syncOption{Value: id, Label: label})
	}
	return out
}

// syncMapChange ist eine Änderung aus dem Formular: Nummer, gewählter PDH-Eintrag,
// ein dort neu anzulegender Name und ob die Zeile entfernt werden soll.
type syncMapChange struct {
	Kind      string
	Key       string
	Target    string
	NewTarget string
	Delete    bool
	// Old: der beim Aufbau des Formulars gespeicherte Wert (verstecktes Feld
	// m_old_…); HasOld, wenn das Feld mitkam. Gleich Target = unverändert.
	Old    string
	HasOld bool
	// Row: Zeile im Formular (für die Felder der Zuständigkeit, nur Kategorie).
	Row int
}

// Unchanged: der Anwender hat an der Zeile nichts geändert.
func (c syncMapChange) Unchanged() bool {
	return !c.Delete && c.NewTarget == "" && c.HasOld && c.Old == c.Target
}

// syncMapChangesFromForm liest die Zuordnungslisten aus dem Formular. Leere
// Zeilen entfallen, ein PDH-Eintrag, der keine Kennung ist, wird übergangen (die
// Auswahl kommt aus der Liste; alles andere wäre ein Angriff). „Neu anlegen“ gilt
// nur für die Kategorie; alles andere wird verworfen.
func syncMapChangesFromForm(r *http.Request) []syncMapChange {
	var out []syncMapChange
	for _, kind := range extsync.MapKinds {
		n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("m_n_" + kind)))
		if err != nil || n <= 0 {
			continue
		}
		for i := 0; i < n && i < syncMapMaxRows; i++ {
			at := "_" + kind + "_" + strconv.Itoa(i)
			key := strings.TrimSpace(r.FormValue("m_key" + at))
			if key == "" {
				continue // leere Zeile
			}
			// m_tgt_… kommt aus der Auswahl; beim Baum nur, wenn er geöffnet
			// wurde – sonst gilt m_cur_… (der angezeigte Wert).
			target := strings.TrimSpace(r.FormValue("m_cur" + at))
			if _, ok := r.Form["m_tgt"+at]; ok {
				target = strings.TrimSpace(r.FormValue("m_tgt" + at))
			}
			if target != "" && !bareUUIDRe.MatchString(target) {
				continue
			}
			_, hasOld := r.Form["m_old"+at]
			old := strings.TrimSpace(r.FormValue("m_old" + at))
			newTarget := ""
			if kind == extsync.KindCategory {
				newTarget = strings.TrimSpace(r.FormValue("m_new" + at))
			}
			out = append(out, syncMapChange{Kind: kind, Key: key, Target: target,
				NewTarget: newTarget, Delete: r.FormValue("m_del"+at) != "", Old: old, HasOld: hasOld, Row: i})
		}
	}
	return out
}

// syncApplyMapEntries speichert die Zuordnungslisten aus dem Formular: je Art und
// Zeile die Nummer, der gewählte PDH-Eintrag und – wenn angekreuzt – „entfernen“.
// Eine Nummer ohne PDH-Eintrag bleibt als „nicht zugeordnet“ stehen. Nur Zeilen,
// die der Anwender geändert hat, werden geschrieben – eine Zuordnung, deren Ziel
// nicht in seiner Auswahl steht, bleibt so unangetastet. Bei Anlage und
// Anlagenteil muss die Person sowohl die neu gewählte als auch die bisherige
// Anlage bearbeiten dürfen (Abteilung der Anlage): wer nur das Profil bearbeiten
// darf, kann eine Zuordnung auf eine fremde Anlage weder entfernen noch leeren
// noch umhängen. Alle Zeilen werden vor dem ersten Schreiben geprüft, damit eine
// abgelehnte Zeile nichts halb gespeichert zurücklässt; geschrieben wird in einer
// Transaktion und nur, solange jede Zeile noch dem geprüften Stand entspricht
// (syncWriteMapEntries).
func (h *Handler) syncApplyMapEntries(ctx context.Context, profileID string, r *http.Request) error {
	store := h.syncStore()
	entries, err := store.ListMapEntries(ctx, profileID, "")
	if err != nil {
		return err
	}
	stored := map[[2]string]string{}
	storedAssign := map[[2]string]assignValues{}
	for _, e := range entries {
		t := ""
		if e.Mapped() {
			t = *e.TargetID
		}
		stored[[2]string{e.Kind, e.ForeignKey}] = t
		storedAssign[[2]string{e.Kind, e.ForeignKey}] = syncMapAssign(e)
	}
	var todo []syncMapPending
	for _, c := range syncMapChangesFromForm(r) {
		k := [2]string{c.Kind, c.Key}
		cur, exists := stored[k]
		p := syncMapPending{c: c, cur: cur, exists: exists, skipTarget: !syncMapNeedsWrite(c, cur, exists)}
		if c.Kind == extsync.KindCategory && !c.Delete {
			p.assignCur = storedAssign[k]
			p.assignNext = assignFromForm(r, syncMapAssignNames(c.Kind, c.Row), p.assignCur)
			p.assign = p.assignNext != p.assignCur
		}
		if p.skipTarget && !p.assign {
			continue
		}
		if !p.skipTarget {
			if err := h.syncMayChangeAssetEntry(ctx, r, c, cur); err != nil {
				return err
			}
		}
		if p.assign && !h.mayChangeAssign(ctx, nil, r, p.assignCur, p.assignNext) {
			return fmt.Errorf("Nummer „%s“: %w", c.Key, errSyncMapAssign)
		}
		todo = append(todo, p)
	}
	return h.syncWriteMapEntries(ctx, r, profileID, todo)
}

// syncMapPending: eine geprüfte Zeile samt dem Stand, gegen den sie geprüft wurde.
type syncMapPending struct {
	c      syncMapChange
	cur    string // geprüfte bisherige Zuordnung („“ = nicht zugeordnet)
	exists bool   // die Nummer stand schon in der Liste
	// skipTarget: die Zuordnung selbst bleibt, nur die Zuständigkeit ändert sich.
	skipTarget bool
	// assign: die Zuständigkeit (Liste „Kategorie“) ändert sich von assignCur
	// (geprüfter Stand) auf assignNext.
	assign                bool
	assignCur, assignNext assignValues
}

// errSyncMapAssign: Gruppe oder Person einer Abteilung ohne Bearbeiten-Recht.
var errSyncMapAssign = errors.New("diese Gruppe oder Person darfst du nicht zuweisen (Abteilung ohne „Tickets bearbeiten“ bzw. „Störungen bearbeiten“) – die Zuständigkeit bleibt, wie sie ist")

// errSyncMapChanged: eine Zeile wurde zwischen Prüfen und Schreiben von jemand
// anderem geändert (z. B. auf eine Anlage einer fremden Abteilung umgehängt).
// Der Text nennt nur die Zuordnungslisten: Profil und Feldzuordnungen speichert
// SyncMapsWeb schon vorher (außerhalb dieser Transaktion) – „nichts gespeichert“
// wäre falsch.
var errSyncMapChanged = errors.New("Inzwischen geändert – bitte neu laden. Die Zuordnungslisten wurden nicht gespeichert, die übrigen Angaben schon")

// syncMapQuerier: was syncMapNewCategory braucht (Pool oder Transaktion).
type syncMapQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// syncWriteMapEntries schreibt die geprüften Zeilen in einer Transaktion. Jede
// Zeile wird nur geschrieben, wenn ihre Zuordnung noch der geprüften entspricht
// (… AND target_id IS NOT DISTINCT FROM <geprüft>). Hat sich eine Zeile
// inzwischen geändert, wird keine Zeile der Listen gespeichert (errSyncMapChanged) – sonst könnte
// eine Zuordnung überschrieben oder gelöscht werden, die die Person in ihrem
// neuen Stand gar nicht ändern dürfte.
func (h *Handler) syncWriteMapEntries(ctx context.Context, r *http.Request, profileID string, todo []syncMapPending) error {
	if len(todo) == 0 {
		return nil
	}
	if h.db == nil {
		return errors.New("keine Datenbank")
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, p := range todo {
		c := p.c
		var old any
		if p.cur != "" {
			old = p.cur
		}
		var n int64 = 1
		switch {
		case p.skipTarget:
			// nur die Zuständigkeit ändert sich (unten)
		case c.Delete:
			tag, err := tx.Exec(ctx, `DELETE FROM sync_map_entries
				WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3
				AND target_id IS NOT DISTINCT FROM $4::uuid`, profileID, c.Kind, c.Key, old)
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
		default:
			target := c.Target
			if c.NewTarget != "" {
				id, err := h.syncMapNewCategory(ctx, tx, r, c.NewTarget)
				if err != nil {
					return err
				}
				if id == "" {
					return errors.New("Kategorie „" + c.NewTarget + "“ ließ sich nicht anlegen")
				}
				target = id
			}
			var tgt any
			if target != "" {
				tgt = target
			}
			if p.exists {
				tag, err := tx.Exec(ctx, `UPDATE sync_map_entries
					SET target_id = $4::uuid, seen_at = now(), updated_at = now()
					WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3
					AND target_id IS NOT DISTINCT FROM $5::uuid`, profileID, c.Kind, c.Key, tgt, old)
				if err != nil {
					return err
				}
				n = tag.RowsAffected()
			} else {
				// Neue Nummer: legt ein Lauf sie inzwischen als „gesehen“ an (ohne
				// Zuordnung), gilt das noch als derselbe Stand.
				tag, err := tx.Exec(ctx, `INSERT INTO sync_map_entries (profile_id, kind, foreign_key, target_id, seen_at)
					VALUES ($1::uuid, $2, $3, $4::uuid, now())
					ON CONFLICT (profile_id, kind, foreign_key) DO UPDATE
					SET target_id = EXCLUDED.target_id, seen_at = now(), updated_at = now()
					WHERE sync_map_entries.target_id IS NULL`, profileID, c.Kind, c.Key, tgt)
				if err != nil {
					return err
				}
				n = tag.RowsAffected()
			}
		}
		if n == 0 {
			return fmt.Errorf("Nummer „%s“: %w", c.Key, errSyncMapChanged)
		}
		if p.assign {
			// Nur, solange die Zuständigkeit noch dem geprüften Stand entspricht.
			a, b := p.assignCur, p.assignNext
			tag, err := tx.Exec(ctx, `UPDATE sync_map_entries
				SET assign_group_id = NULLIF($4, '')::uuid, assign_user_id = NULLIF($5, '')::uuid,
					responsible_user_id = NULLIF($6, '')::uuid, updated_at = now()
				WHERE profile_id = $1::uuid AND kind = $2 AND foreign_key = $3
				AND assign_group_id IS NOT DISTINCT FROM NULLIF($7, '')::uuid
				AND assign_user_id IS NOT DISTINCT FROM NULLIF($8, '')::uuid
				AND responsible_user_id IS NOT DISTINCT FROM NULLIF($9, '')::uuid`,
				profileID, c.Kind, c.Key, b.Group, b.User, b.Responsible, a.Group, a.User, a.Responsible)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return fmt.Errorf("Nummer „%s“: %w", c.Key, errSyncMapChanged)
			}
		}
	}
	return tx.Commit(ctx)
}

// syncMayChangeAssetEntry prüft eine geänderte Zeile der Listen Anlage und
// Anlagenteil, bevor sie geschrieben wird: die bisherige Anlage (cur, sofern
// gesetzt und nicht gleich dem neuen Ziel) braucht „Infrastruktur bearbeiten“ in
// ihrer Abteilung – das gilt auch für Entfernen und Leeren –, die neu gewählte
// Anlage zusätzlich vorhanden und nicht ausgeblendet (syncMayMapAsset). Andere
// Arten (Kategorie, Stillstandsgrund) sind nicht an eine Abteilung gebunden.
func (h *Handler) syncMayChangeAssetEntry(ctx context.Context, r *http.Request, c syncMapChange, cur string) error {
	if !syncMapIsAsset(c.Kind) {
		return nil
	}
	target := c.Target
	if c.Delete {
		target = ""
	}
	if target == cur {
		return nil
	}
	if cur != "" && !h.syncMayEditAsset(r, cur) {
		return errSyncMapAssetOld
	}
	if target != "" {
		return h.syncMayMapAsset(ctx, r, target)
	}
	return nil
}

// syncMapNeedsWrite: muss die Zeile geschrieben werden? Nein, wenn der Anwender
// nichts geändert hat oder der Wert schon so gespeichert ist. So setzt ein
// Speichern nie eine Zuordnung auf „nicht zugeordnet“, nur weil ihr Ziel nicht in
// der Auswahl stand.
func syncMapNeedsWrite(c syncMapChange, cur string, exists bool) bool {
	if c.Delete {
		return exists
	}
	if c.NewTarget != "" {
		return true
	}
	if c.Unchanged() {
		return false
	}
	return !exists || cur != c.Target
}

// errSyncMapAsset: Meldung, wenn eine Anlage nicht als Ziel taugt.
var errSyncMapAsset = errors.New("die gewählte Anlage gibt es nicht, sie ist ausgeblendet oder du darfst sie nicht bearbeiten")

// errSyncMapAssetOld: Meldung, wenn die bisher zugeordnete Anlage in einer
// Abteilung liegt, in der die Person nicht bearbeiten darf.
var errSyncMapAssetOld = errors.New("die bisher zugeordnete Anlage darfst du nicht bearbeiten – die Zuordnung bleibt, wie sie ist")

// syncMayMapAsset prüft eine neu gewählte Anlage: vorhanden, nicht ausgeblendet
// und mit „Infrastruktur bearbeiten“ in ihrer Abteilung (Entwurf 3.3). Der Baum
// zeigt alle Anlagen, deshalb entscheidet der Server.
func (h *Handler) syncMayMapAsset(ctx context.Context, r *http.Request, id string) error {
	if h.db != nil {
		var ok bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM infrastructure
			WHERE id = $1::uuid AND hidden_at IS NULL)`, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errSyncMapAsset
		}
	}
	if !h.syncMayEditAsset(r, id) {
		return errSyncMapAsset
	}
	return nil
}

// syncMayEditAsset: darf die Person die Anlage bearbeiten („Infrastruktur
// bearbeiten“ in der Abteilung der Anlage)? Eine Anlage, die es nicht mehr gibt,
// hat keine Abteilung – dann reicht das Recht in irgendeiner Abteilung, damit
// verwaiste Zuordnungen aufgeräumt werden können.
func (h *Handler) syncMayEditAsset(r *http.Request, id string) bool {
	switch {
	case h.assetGuardHook != nil: // nur Tests: Prüfung je Anlage
		return h.assetGuardHook(r, "infrastructure.edit", id)
	case h.hasPermHook != nil: // nur Tests
		return h.hasPermHook(r, "infrastructure.edit")
	case h.rbac != nil:
		return h.hasPermRec(r, "infrastructure.edit", "infrastructure", id)
	}
	return true
}

// syncMapNewCategory legt eine Kategorie aus der Zuordnungsliste an (Entwurf 3.4:
// „fehlt eine Kategorie, kann sie dort gleich angelegt werden“). Gibt es sie
// schon, wird sie verwendet statt einen Fehler zu melden. Ohne das Recht
// „Kategorien verwalten“ bleibt es beim Fehler.
func (h *Handler) syncMapNewCategory(ctx context.Context, q syncMapQuerier, r *http.Request, name string) (string, error) {
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "#"))
	if name == "" || len([]rune(name)) > 60 {
		return "", errors.New("Name der Kategorie: 1 bis 60 Zeichen")
	}
	var id string
	err := q.QueryRow(ctx, `SELECT id::text FROM categories WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !h.canManageCategories(r) {
		return "", errors.New("Für „Kategorie anlegen“ fehlt das Recht „Kategorien verwalten“")
	}
	err = q.QueryRow(ctx, `INSERT INTO categories (name, color, icon, sort_order) VALUES ($1, '#6366f1', 'ti-hash', 100) RETURNING id::text`,
		name).Scan(&id)
	if err != nil {
		return "", err
	}
	componentLog("abgleich").Info().Str("kategorie", name).Str("benutzer", getUser(r).ID).Msg("kategorie aus zuordnungsliste angelegt")
	return id, nil
}

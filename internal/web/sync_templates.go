package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"pdh/internal/modules/extsync"
)

// Abgleich mit Fremdsystemen – übertragbare Vorlagen (0.82.94, Tabelle
// sync_templates, Format in internal/modules/extsync/template_payload.go).
// Eine Vorlage beschreibt ein Profil ohne Kennungen; angewendet wird sie mit
// denselben Prüfungen wie die Formulare (CheckSource, ValidateFilter,
// CheckRowTarget, CheckMaps, MissingRequired). Die Oberfläche („Als Vorlage
// speichern“, „Aus Vorlage“) und der KI-Zugang (mcp_sync.go) nutzen dieselben
// Funktionen.

// syncTemplatePrefix leitet im Formular „Neues Profil“ eine gespeicherte Vorlage ein.
const syncTemplatePrefix = "tpl:"

// syncTemplate ist eine gespeicherte Vorlage.
type syncTemplate struct {
	ID, Name, Description string
	DepartmentID          *string
	Department            string
	Version               int
	Source                string // ui | mcp
	UpdatedAt             time.Time
	Payload               *extsync.TemplatePayload
}

// syncCanDept: Recht in einer Abteilung ("" = Datensatz ohne Abteilung).
func (h *Handler) syncCanDept(r *http.Request, perm, dept string) bool {
	if h.hasPermHook != nil {
		return h.hasPermHook(r, perm)
	}
	if !h.hasPerm(r, perm) {
		return false
	}
	if dept == "" || h.rbac == nil {
		return true
	}
	return h.hasPermIn(r, perm, []string{dept})
}

// syncTemplateVisible: Vorlagen ohne Abteilung sieht jeder mit sync.view, sonst
// nur, wer sync.view in der Abteilung hat.
func (h *Handler) syncTemplateVisible(r *http.Request, dept *string) bool {
	d := ""
	if dept != nil {
		d = *dept
	}
	return h.syncCanDept(r, permSyncView, d)
}

const syncTemplateCols = `t.id::text, t.name, t.description, t.department_id::text, COALESCE(d.name, ''), t.version, t.source, t.updated_at, t.payload`

// scanSyncTemplateRaw liest eine Zeile, ohne den Inhalt zu prüfen: erst wird die
// Sichtbarkeit geprüft (syncTemplateVisible), dann parseSyncTemplate.
func scanSyncTemplateRaw(row interface{ Scan(...any) error }) (*syncTemplate, []byte, error) {
	var t syncTemplate
	var raw []byte
	if err := row.Scan(&t.ID, &t.Name, &t.Description, &t.DepartmentID, &t.Department, &t.Version, &t.Source, &t.UpdatedAt, &raw); err != nil {
		return nil, nil, err
	}
	return &t, raw, nil
}

// errSyncTemplateBroken: der gespeicherte Inhalt einer Vorlage lässt sich nicht
// lesen. Bewusst ohne Name und Werte (die Einzelheiten stehen im Server-Protokoll).
var errSyncTemplateBroken = errors.New("Die Vorlage ist beschädigt und lässt sich nicht lesen – bitte im PDH neu als Vorlage speichern")

// parseSyncTemplate prüft den Inhalt einer schon als sichtbar geprüften Vorlage.
// Fehler gehen nur ins Server-Protokoll, nach außen errSyncTemplateBroken.
func parseSyncTemplate(t *syncTemplate, raw []byte) error {
	p, err := extsync.ParseTemplate(raw)
	if err != nil {
		componentLog("abgleich").Warn().Err(err).Str("vorlage", t.ID).Msg("vorlage beschädigt")
		return errSyncTemplateBroken
	}
	t.Payload = p
	return nil
}

// syncTemplates: die Vorlagen, die die Person sehen darf (nach Name).
func (h *Handler) syncTemplates(ctx context.Context, r *http.Request) ([]syncTemplate, error) {
	if h.db == nil {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT `+syncTemplateCols+` FROM sync_templates t
		LEFT JOIN departments d ON d.id = t.department_id ORDER BY lower(t.name), t.created_at LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []syncTemplate
	for rows.Next() {
		t, raw, err := scanSyncTemplateRaw(rows)
		if err != nil {
			return nil, err
		}
		if !h.syncTemplateVisible(r, t.DepartmentID) {
			continue
		}
		if parseSyncTemplate(t, raw) != nil {
			continue // steht im Server-Protokoll
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// errSyncTemplateNotFound: Vorlage fehlt oder ist für die Person nicht sichtbar.
var errSyncTemplateNotFound = errors.New("Vorlage nicht gefunden")

// syncTemplateByID lädt eine Vorlage, die die Person sehen darf.
func (h *Handler) syncTemplateByID(ctx context.Context, r *http.Request, id string) (*syncTemplate, error) {
	if h.db == nil || !bareUUIDRe.MatchString(id) {
		return nil, errSyncTemplateNotFound
	}
	t, raw, err := scanSyncTemplateRaw(h.db.QueryRow(ctx, `SELECT `+syncTemplateCols+` FROM sync_templates t
		LEFT JOIN departments d ON d.id = t.department_id WHERE t.id = $1::uuid`, id))
	if err != nil {
		if isNoRows(err) {
			return nil, errSyncTemplateNotFound
		}
		return nil, errors.New("Vorlage konnte nicht geladen werden")
	}
	// Erst die Sichtbarkeit, dann der Inhalt: eine fremde Vorlage verrät so weder
	// Name noch Werte – auch nicht über eine Fehlermeldung beim Lesen.
	if !h.syncTemplateVisible(r, t.DepartmentID) {
		return nil, errSyncTemplateNotFound
	}
	if err := parseSyncTemplate(t, raw); err != nil {
		return nil, err
	}
	return t, nil
}

// errSyncTemplateTooBig: die Vorlage überschreitet die Lesegrenze.
var errSyncTemplateTooBig = fmt.Errorf("Vorlage ist zu groß (höchstens %d KB) – bitte weniger Übersetzungen oder Einträge der Zuordnungslisten aufnehmen", extsync.TemplateMaxBytes>>10)

// syncTemplateSaveIn: was gespeichert wird. ID leer = neu.
type syncTemplateSaveIn struct {
	ID, Name, Description string
	Department            string // "" = alle Abteilungen
	Payload               *extsync.TemplatePayload
	Source                string // ui | mcp
	// ReplaceSameName: eine Vorlage gleichen Namens in derselben Abteilung wird
	// ersetzt (Oberfläche); sonst ist der gleiche Name ein Fehler (KI-Zugang).
	ReplaceSameName bool
}

// syncTemplateSave legt eine Vorlage an oder ändert sie (neue Fassung). Recht:
// sync.edit in der Abteilung der Vorlage – bei einer Änderung in der bisherigen
// und in der neuen. Liefert Kennung und Fassung.
func (h *Handler) syncTemplateSave(ctx context.Context, r *http.Request, in syncTemplateSaveIn) (id string, version int, err error) {
	if h.db == nil {
		return "", 0, errors.New("keine Datenbank")
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if l := len([]rune(in.Name)); l < 2 || l > 120 {
		return "", 0, errors.New("Name der Vorlage: 2 bis 120 Zeichen")
	}
	if len([]rune(in.Description)) > 2000 {
		return "", 0, errors.New("Beschreibung der Vorlage: höchstens 2000 Zeichen")
	}
	if in.Payload == nil {
		return "", 0, errors.New("Inhalt der Vorlage fehlt")
	}
	if err := in.Payload.Validate(); err != nil {
		return "", 0, err
	}
	if in.Department != "" && !bareUUIDRe.MatchString(in.Department) {
		return "", 0, errors.New("Abteilung ist ungültig")
	}
	if !h.syncDeptAllowed(r, in.Department) {
		return "", 0, errors.New("Für diese Abteilung fehlt dir das Recht „Abgleich einrichten“")
	}
	raw, err := json.Marshal(in.Payload)
	if err != nil {
		return "", 0, err
	}
	if len(raw) > extsync.TemplateMaxBytes {
		return "", 0, errSyncTemplateTooBig
	}
	var dept any
	if in.Department != "" {
		dept = in.Department
	}
	if in.Source != "mcp" {
		in.Source = "ui"
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var stored int
	if in.ID == "" {
		var same string
		qerr := tx.QueryRow(ctx, `SELECT id::text FROM sync_templates WHERE lower(name) = lower($1)
			AND department_id IS NOT DISTINCT FROM $2::uuid ORDER BY created_at LIMIT 1 FOR UPDATE`, in.Name, dept).Scan(&same)
		switch {
		case qerr == nil && in.ReplaceSameName:
			in.ID = same
		case qerr == nil:
			return "", 0, fmt.Errorf("Eine Vorlage „%s“ gibt es in dieser Abteilung schon (Kennung %s) – zum Ändern ihre Kennung angeben", in.Name, same)
		case !isNoRows(qerr):
			return "", 0, qerr
		}
	}
	if in.ID == "" {
		if err := tx.QueryRow(ctx, `INSERT INTO sync_templates (name, description, department_id, created_by, payload, source)
			VALUES ($1, $2, $3::uuid, NULLIF($4, '')::uuid, $5::jsonb, $6) RETURNING id::text, version, octet_length(payload::text)`,
			in.Name, in.Description, dept, getUser(r).ID, string(raw), in.Source).Scan(&id, &version, &stored); err != nil {
			return "", 0, err
		}
	} else {
		if !bareUUIDRe.MatchString(in.ID) {
			return "", 0, errSyncTemplateNotFound
		}
		var old *string
		if err := tx.QueryRow(ctx, `SELECT department_id::text FROM sync_templates WHERE id = $1::uuid FOR UPDATE`, in.ID).Scan(&old); err != nil {
			if isNoRows(err) {
				return "", 0, errSyncTemplateNotFound
			}
			return "", 0, err
		}
		oldDept := ""
		if old != nil {
			oldDept = *old
		}
		if !h.syncTemplateVisible(r, old) {
			return "", 0, errSyncTemplateNotFound
		}
		if !h.syncDeptAllowed(r, oldDept) {
			return "", 0, errors.New("Diese Vorlage darfst du nicht ändern (Recht „Abgleich einrichten“ in ihrer Abteilung fehlt)")
		}
		if err := tx.QueryRow(ctx, `UPDATE sync_templates SET name = $2, description = $3, department_id = $4::uuid,
			payload = $5::jsonb, source = $6, version = version + 1, updated_at = now() WHERE id = $1::uuid
			RETURNING id::text, version, octet_length(payload::text)`, in.ID, in.Name, in.Description, dept, string(raw), in.Source).Scan(&id, &version, &stored); err != nil {
			return "", 0, err
		}
	}
	// Gelesen wird die Vorlage so, wie die Datenbank sie ausgibt (jsonb mit
	// Leerzeichen) – auch das muss unter der Lesegrenze bleiben, sonst ließe sie sich
	// nie wieder öffnen.
	if stored > extsync.TemplateMaxBytes {
		return "", 0, errSyncTemplateTooBig
	}
	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return id, version, nil
}

// syncEditEverywhere: hat die Person „Abgleich einrichten“ in allen Abteilungen?
func (h *Handler) syncEditEverywhere(r *http.Request) bool {
	if h.hasPermHook != nil || h.rbac == nil { // nur Tests
		return h.hasPerm(r, permSyncEdit)
	}
	if h.actorIsAdmin(r) {
		return len(h.adminHomeLimit(r)) == 0 // mit Stammabteilung nicht „in allen Abteilungen“
	}
	u := getUser(r)
	all, _ := h.rbac.Scope(u.ID, string(u.Role), permSyncEdit)
	return all
}

// syncTemplateDeptFromProfile: darf eine Vorlage aus dem Profil p in der Abteilung
// dept ("" = alle Abteilungen) liegen? Eine Vorlage gibt Übersetzungen, Regelwerte
// und Nummern des Profils weiter – deshalb nur in genau die Abteilung des Profils
// (nicht darunter: dort dürfen Personen das Profil selbst evtl. nicht sehen);
// abteilungsübergreifend oder für alle nur mit dem Recht überall. (Das
// Recht „Abgleich einrichten“ am Profil prüft der Aufrufer.)
func (h *Handler) syncTemplateDeptFromProfile(ctx context.Context, r *http.Request, p *extsync.Profile, dept string) error {
	if h.syncEditEverywhere(r) {
		return nil
	}
	if dept == "" {
		return errors.New("Eine Vorlage für alle Abteilungen geht nur mit dem Recht „Abgleich einrichten“ in allen Abteilungen")
	}
	if p.DepartmentID == nil || dept == *p.DepartmentID {
		return nil
	}
	return errors.New("Eine Vorlage aus diesem Profil gehört in die Abteilung des Profils – in andere Abteilungen nur mit dem Recht „Abgleich einrichten“ in allen Abteilungen")
}

// syncTemplateDeptForProfile: darf die Vorlage t in ein Profil der Abteilung dept
// ("" = alle Abteilungen) angewendet werden? Eine Vorlage für alle Abteilungen geht
// überall, wo die Person „Abgleich einrichten“ hat (prüft der Aufrufer über
// syncDeptAllowed). Eine Vorlage einer Abteilung gibt deren Übersetzungen,
// Regelwerte und Nummern weiter – deshalb nur in Profile genau dieser Abteilung;
// in andere Abteilungen oder in ein Profil für alle nur mit dem Recht überall.
func (h *Handler) syncTemplateDeptForProfile(r *http.Request, t *syncTemplate, dept string) error {
	if t == nil || t.DepartmentID == nil || *t.DepartmentID == "" {
		return nil
	}
	if dept != "" && dept == *t.DepartmentID {
		return nil
	}
	if h.syncEditEverywhere(r) {
		return nil
	}
	return errors.New("Diese Vorlage gehört einer Abteilung und lässt sich nur in Profile genau dieser Abteilung übernehmen – in andere Abteilungen oder für alle Abteilungen nur mit dem Recht „Abgleich einrichten“ in allen Abteilungen")
}

// syncTemplateFromProfile bildet die Vorlage eines Profils samt Zuordnungslisten:
// Anlagen als Pfad (nur solche, die die Person sehen darf), Kategorien und
// Stillstandsgründe als Name.
func (h *Handler) syncTemplateFromProfile(ctx context.Context, r *http.Request, p *extsync.Profile) (*extsync.TemplatePayload, error) {
	store := h.syncStore()
	if store == nil {
		return nil, errors.New("keine Datenbank")
	}
	if p.SourceTable == "" {
		return nil, errors.New("Das Profil hat noch keine Quelle – erst im Schritt Quelle eine Tabelle wählen")
	}
	lookups, err := store.Lookups(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	maps, err := store.ListMaps(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	tpl := extsync.TemplateFromProfile(p, lookups, maps)
	entries, err := store.ListMapEntries(ctx, p.ID, "")
	if err != nil {
		return nil, err
	}
	var assetIDs []string
	for _, e := range entries {
		if e.Mapped() && syncMapIsAsset(e.Kind) && h.syncMayViewAsset(r, *e.TargetID) {
			assetIDs = append(assetIDs, *e.TargetID)
		}
	}
	paths := h.syncMapAssetLabels(ctx, assetIDs)
	names := map[string]map[string]string{
		extsync.KindCategory:       h.syncNameMap(ctx, `SELECT id::text, name FROM categories`),
		extsync.KindDowntimeReason: h.syncNameMap(ctx, `SELECT id::text, name FROM downtime_reasons`),
		extsync.KindSetupReason:    h.syncNameMap(ctx, `SELECT id::text, name FROM setup_reasons WHERE grp = 'setup'`),
	}
	for _, e := range entries {
		if !e.Mapped() || len(tpl.MapEntries) >= extsync.TemplateMaxMapEntries {
			continue // nur zugeordnete Nummern – gesehene ohne Ziel bringt der erste Lauf wieder
		}
		target := ""
		if syncMapIsAsset(e.Kind) {
			target = paths[*e.TargetID]
		} else {
			target = names[e.Kind][*e.TargetID]
		}
		if target == "" {
			continue // Anlage einer fremden Abteilung oder Ziel gelöscht
		}
		me := extsync.TemplateMapEntry{Kind: e.Kind, ForeignKey: e.ForeignKey, Target: target}
		if e.Kind == extsync.KindCategory {
			me.GroupID, me.UserID, me.ResponsibleID = derefStr(e.GroupID), derefStr(e.UserID), derefStr(e.ResponsibleID)
		}
		tpl.MapEntries = append(tpl.MapEntries, me)
	}
	if err := tpl.Validate(); err != nil {
		return nil, err
	}
	return &tpl, nil
}

func (h *Handler) syncNameMap(ctx context.Context, q string) map[string]string {
	out := map[string]string{}
	for _, o := range h.syncMapQuery(ctx, q) {
		out[o.Value] = o.Label
	}
	return out
}

// syncApplyResult: was das Anwenden einer Vorlage ergeben hat.
type syncApplyResult struct {
	ProfileID string
	// Missing: Pflichtfelder ohne Zuordnung und ohne Vorgabe (der Trockenlauf scheitert).
	Missing []string
	// Entries: übernommene Einträge der Zuordnungslisten; Unresolved: Einträge,
	// deren Ziel es hier nicht (eindeutig) gibt oder die die Person nicht
	// bearbeiten darf – sie bleiben offen und erscheinen nach dem ersten Lauf.
	Entries    int
	Unresolved []string
	Kept       int // schon zugeordnete Nummern, die unverändert blieben
	// Notes: Teile der Vorlage, die bewusst nicht übernommen wurden (z. B. die
	// Rückmeldung an einer Verbindung ohne „Schreiben erlaubt“).
	Notes []string
}

// syncApplyOpts: Bedingungen beim Anwenden einer Vorlage.
type syncApplyOpts struct {
	// DenyStates: steht das vorhandene Profil beim Schreiben (unter Zeilensperre) in
	// einem dieser Zustände, wird nichts gespeichert (extsync.ErrStateConflict).
	DenyStates []string
	// DraftNote: Hinweis am Profil, das danach Entwurf ist ("" = ohne).
	DraftNote string
	// ExpectDept: Abteilung des vorhandenen Profils, für die die Rechte geprüft wurden
	// ("" = keine Abteilung). Liegt das Profil beim Schreiben (unter Zeilensperre) in
	// einer anderen, wird nichts gespeichert (extsync.ErrDeptConflict). nil = die
	// Abteilung, die in p steht.
	ExpectDept *string
	// ExpectFingerprint: Stand des vorhandenen Profils beim Lesen
	// (extsync.ProfileFingerprint). Weicht der Stand unter der Zeilensperre ab, wird
	// nichts gespeichert (extsync.ErrMapsChanged). "" = der Stand zu Beginn des
	// Anwendens (vor der Prüfung gegen die Fremddatenbank); bei neuen Profilen ohne
	// Bedeutung.
	ExpectFingerprint string
}

// syncApplyTemplate wendet eine Vorlage auf das Profil p an (p.ID leer = neues
// Profil anlegen; Name, Verbindung und Abteilung stehen schon in p). Erst wird
// alles gegen die Fremddatenbank geprüft – erst dann in einer Transaktion
// geschrieben (alles oder nichts).
func (h *Handler) syncApplyTemplate(ctx context.Context, r *http.Request, p *extsync.Profile, tpl *extsync.TemplatePayload) (*syncApplyResult, error) {
	return h.syncApplyTemplateWith(ctx, r, p, tpl, syncApplyOpts{})
}

// syncApplyError: Fehler beim Schreiben einer Vorlage als Satz für Anwender.
func syncApplyError(err error) error {
	switch {
	case errors.Is(err, extsync.ErrStateConflict), errors.Is(err, extsync.ErrEntryChanged),
		errors.Is(err, extsync.ErrDeptConflict), errors.Is(err, extsync.ErrMapsChanged):
		return err
	case strings.Contains(err.Error(), "sync_profiles_name") || strings.Contains(err.Error(), "duplicate key"):
		return errors.New("Ein Profil mit diesem Namen gibt es schon")
	}
	return errors.New(syncUserMessage(err))
}

// syncApplyTemplateWith: syncApplyTemplate mit Bedingungen (KI-Zugang).
func (h *Handler) syncApplyTemplateWith(ctx context.Context, r *http.Request, p *extsync.Profile, tpl *extsync.TemplatePayload, opts syncApplyOpts) (*syncApplyResult, error) {
	store := h.syncStore()
	if store == nil {
		return nil, errors.New("keine Datenbank")
	}
	if err := tpl.Validate(); err != nil {
		return nil, err
	}
	isNew := p.ID == ""
	expectDept := ""
	if opts.ExpectDept != nil {
		expectDept = *opts.ExpectDept
	} else if p.DepartmentID != nil {
		expectDept = *p.DepartmentID
	}
	expectFP := opts.ExpectFingerprint
	if !isNew && expectFP == "" {
		// Ohne Stand vom Aufrufer: den gespeicherten Stand jetzt lesen – die Prüfung
		// gegen die Fremddatenbank dauert, eine Änderung in der Zeit wird erkannt.
		fp, err := syncStoredFingerprint(ctx, store, p.ID)
		if err != nil {
			return nil, err
		}
		expectFP = fp
	}
	locked := !isNew && h.syncLocked(ctx, p.ID)
	if locked {
		probe := &extsync.Profile{TargetType: tpl.TargetType, RowRules: tpl.RowRules, RowDefault: tpl.RowDefault}
		if tpl.RowRule != nil {
			probe.RowRule = *tpl.RowRule
		}
		if probe.TargetType != p.TargetType || probe.PerRowTarget() != p.PerRowTarget() {
			return nil, errors.New("Das Ziel kann nicht mehr geändert werden, weil bereits Meldungen verknüpft sind – bitte ein neues Profil anlegen")
		}
	}

	rd, d, cfg, closeFn, err := h.syncOpenReader(ctx, p.ConnectionID)
	defer closeFn()
	if err != nil {
		return nil, err
	}
	allowWrite := syncAllowWrite(cfg)
	tables, err := rd.Tables(ctx)
	if err != nil {
		return nil, errors.New("Tabellen nicht lesbar: " + err.Error())
	}
	describe := func(schema, table, what string) (*extsync.TableInfo, error) {
		ti, err := extsync.FindTable(tables, schema, table)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		t, err := rd.Describe(ctx, ti.Schema, ti.Name)
		if err != nil {
			return nil, fmt.Errorf("%s: Tabelle ‚%s‘ nicht lesbar: %v", what, syncTableKey(ti.Schema, ti.Name), err)
		}
		return t, nil
	}
	src, err := describe(tpl.Source.Schema, tpl.Source.Table, "Quelle")
	if err != nil {
		return nil, err
	}
	tpl.ApplyToProfile(p, src)
	if err := extsync.CheckSource(d, src, p); err != nil {
		return nil, err
	}

	var lookups []extsync.Lookup
	for i, tl := range tpl.Lookups {
		col, ok := extsync.ColumnName(src, tl.ForeignColumn)
		if !ok {
			return nil, fmt.Errorf("Nachschlagen: Spalte ‚%s‘ gibt es in der Quelle nicht", tl.ForeignColumn)
		}
		lt, err := describe(tl.Schema, tl.Table, fmt.Sprintf("Nachschlagen %d", i+1))
		if err != nil {
			return nil, err
		}
		key, ok := extsync.ColumnName(lt, tl.KeyColumn)
		if !ok {
			return nil, fmt.Errorf("Nachschlagen: Nummernspalte ‚%s‘ gibt es in ‚%s‘ nicht", tl.KeyColumn, syncTableKey(lt.Schema, lt.Name))
		}
		text, ok := extsync.ColumnName(lt, tl.TextColumn)
		if !ok {
			return nil, fmt.Errorf("Nachschlagen: Textspalte ‚%s‘ gibt es in ‚%s‘ nicht", tl.TextColumn, syncTableKey(lt.Schema, lt.Name))
		}
		lookups = append(lookups, extsync.Lookup{Position: i, Label: tl.Label, ForeignColumn: col,
			Schema: lt.Schema, Table: lt.Name, KeyColumn: key, TextColumn: text})
	}
	if err := extsync.CheckRowTarget(src, p, lookups...); err != nil {
		return nil, err
	}

	var comments *extsync.TableInfo
	old := p.CommentTable
	p.CommentTable = nil
	if ct := tpl.CommentTable; ct != nil {
		if comments, err = describe(ct.Schema, ct.Table, "Kommentare"); err != nil {
			return nil, err
		}
		fix := func(c string) string {
			if n, ok := extsync.ColumnName(comments, c); ok {
				return n
			}
			return c
		}
		p.CommentTable = &extsync.CommentTable{Schema: comments.Schema, Table: comments.Name, FKColumn: fix(ct.FKColumn),
			TextColumn: fix(ct.TextColumn), AuthorColumn: fix(ct.AuthorColumn), TimeColumn: fix(ct.TimeColumn)}
		if ct.ResolvingColumn != nil {
			p.CommentTable.ResolvingColumn = fix(*ct.ResolvingColumn) // leer genannt = keine Spalte
		} else {
			p.CommentTable.KeepResolving(old) // ältere Vorlagen nennen die Spalte für „Lösung“ nicht
		}
		// Kommentar-Regeln: Spalten in der Schreibweise der Kommentartabelle.
		p.CommentRules = nil
		for _, cr := range tpl.CommentRules {
			rule := extsync.RowRule{}
			for _, g := range cr.Rule.Any {
				var ng extsync.RuleGroup
				for _, c := range g.All {
					c.Column = fix(c.Column)
					c.Values = append([]string(nil), c.Values...)
					ng.All = append(ng.All, c)
				}
				rule.Any = append(rule.Any, ng)
			}
			p.CommentRules = append(p.CommentRules, extsync.CommentRule{Target: cr.Target, Rule: rule})
		}
	} else {
		p.CommentRules = nil
	}
	if p.CommentTable != nil {
		p.CommentTable.ReadOnly = !allowWrite // ohne Schreiberlaubnis: nur lesen
	}

	// Rückmeldung (0.82.109): nur, wenn die Vorlage sie nennt – ältere Vorlagen lassen
	// sie, wie sie ist. Ohne „Schreiben erlaubt“ wird sie ausgeschaltet übernommen
	// (auch eine, die am Profil schon eingeschaltet war).
	if tpl.AckReply != nil {
		p.AckReply = tpl.AckReply.Copy()
	}
	var notes []string
	kept := tpl.Feedback == nil // Rückmeldung des Profils bleibt (ältere Vorlage, Entwurf ohne feedback)
	if fb := tpl.FeedbackFor(src); fb != nil {
		p.Feedback = fb
	}
	if p.Feedback.Active() && !allowWrite {
		fb := p.Feedback.Copy()
		fb.Close, fb.Actions = false, false
		p.Feedback = fb
		notes = append(notes, "Rückmeldung ausgeschaltet übernommen: Schreiben ist an der Verbindung nicht erlaubt")
	}

	maps := tpl.FieldMaps(src)
	keys := map[string]bool{}
	for _, l := range lookups {
		keys[l.FieldKey()] = true
	}
	for _, m := range maps {
		if strings.HasPrefix(m.ForeignColumn, extsync.LookupFieldPrefix) && !keys[m.ForeignColumn] {
			return nil, fmt.Errorf("Feld ‚%s‘: Nachschlagetabelle für ‚%s‘ fehlt", m.PDHField, strings.TrimPrefix(m.ForeignColumn, extsync.LookupFieldPrefix))
		}
	}
	if errs := extsync.CheckMaps(d, src, comments, p, maps, allowWrite); len(errs) > 0 {
		// CheckMaps prüft über CheckCommentTable auch die Kommentar-Regeln.
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, e.Message)
		}
		return nil, errors.New(strings.Join(msgs, " · "))
	}
	// Volle Prüfung der Rückmeldung mit Kommentartabelle (Maßnahmen brauchen eine) –
	// immer, sobald sie eingeschaltet ist: Auch eine Vorlage ohne feedback kann Quelle
	// oder Kommentartabelle ändern, die die Rückmeldung des Profils braucht.
	if errs := extsync.CheckFeedback(src, p, maps, allowWrite); len(errs) > 0 {
		msgs := make([]string, 0, len(errs))
		for _, e := range errs {
			msgs = append(msgs, e.Message)
		}
		msg := strings.Join(msgs, " · ")
		if kept {
			msg = "Die Vorlage passt nicht zur eingeschalteten Rückmeldung des Profils – " + msg +
				". Nimm die Kommentartabelle in die Vorlage auf oder schalte im Schritt „Rückmeldung“ zuerst aus, was nicht mehr passt."
		}
		return nil, errors.New(msg)
	}

	// Zuordnungslisten: Ziele nach Pfad bzw. Name – nur eindeutige Treffer und nur
	// Anlagen, die die Person bearbeiten darf (syncMapTargets).
	res := &syncApplyResult{Notes: notes}
	stored := map[[2]string]string{}
	exists := map[[2]string]bool{}
	if !isNew {
		entries, err := store.ListMapEntries(ctx, p.ID, "")
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			k := [2]string{e.Kind, e.ForeignKey}
			exists[k] = true
			if e.Mapped() {
				stored[k] = *e.TargetID
			}
		}
	}
	var todo []syncMapPending
	if len(tpl.MapEntries) > 0 {
		targets := h.syncMapTargets(ctx, r)
		for _, e := range tpl.MapEntries {
			k := [2]string{e.Kind, e.ForeignKey}
			if stored[k] != "" {
				res.Kept++
				continue // eine vorhandene Zuordnung ändert die Vorlage nie
			}
			if e.Target == "" {
				continue
			}
			value, _, exact := syncMapSuggest(e.Target, targets[e.Kind])
			if value == "" || !exact {
				res.Unresolved = append(res.Unresolved, extsync.MapKindLabel(e.Kind)+" "+e.ForeignKey+" → "+e.Target)
				continue
			}
			c := syncMapChange{Kind: e.Kind, Key: e.ForeignKey, Target: value}
			if err := h.syncMayChangeAssetEntry(ctx, r, c, ""); err != nil {
				res.Unresolved = append(res.Unresolved, extsync.MapKindLabel(e.Kind)+" "+e.ForeignKey+" → "+e.Target)
				continue
			}
			pe := syncMapPending{c: c, exists: exists[k]}
			if e.Kind == extsync.KindCategory {
				// Zuständigkeit nur mit Kennungen, die es hier gibt und die die
				// Person wählen darf (sonst entfällt sie still).
				allowed := h.assignDeptAllowed(r)
				keep := func(kind assignKind, id string) string {
					if h.mayAssign(ctx, nil, r, kind, id, false, allowed) {
						return id
					}
					return ""
				}
				pe.assignNext = assignValues{Group: keep(assignGroup, e.GroupID), User: keep(assignUser, e.UserID),
					Responsible: keep(assignUser, e.ResponsibleID)}
			}
			todo = append(todo, pe)
		}
	}

	// Vorgabewerte mit Kennungen (Stillstandsgrund, Kategorie …): eine Nummer darf auch erst
	// mit dieser Vorlage in die Liste kommen. Was es hier nicht gibt, entfällt und steht im
	// Ergebnis – auch beim KI-Zugang; ein Fehler beim Prüfen bricht ab, statt zu löschen.
	listed := map[[2]string]bool{}
	for _, t := range todo {
		listed[[2]string{t.c.Kind, t.c.Key}] = true
	}
	for _, f := range extsync.CheckFields(p) {
		v := strings.TrimSpace(p.Defaults[f.Key])
		if v == "" || listed[[2]string{f.RefKind, v}] {
			continue
		}
		switch err := store.CheckRefDefault(ctx, p.ID, f, v); {
		case errors.Is(err, extsync.ErrRefDefault):
			delete(p.Defaults, f.Key)
			res.Unresolved = append(res.Unresolved, "Vorgabewert "+f.Label+" → "+v)
		case err != nil:
			componentLog("abgleich").Error().Err(err).Msg("vorlage: vorgabewert prüfen")
			return nil, fmt.Errorf("Vorgabewert für %s konnte nicht geprüft werden – nichts gespeichert, bitte noch einmal versuchen", f.Label)
		}
	}

	// Schreiben: Profil, Nachschlagetabellen, Feldzuordnung und Listeneinträge in
	// einer Transaktion – alles oder nichts; der Zustand wird unter Zeilensperre
	// geprüft (opts.DenyStates).
	entries := make([]extsync.EntryWrite, 0, len(todo))
	for _, t := range todo {
		entries = append(entries, extsync.EntryWrite{Kind: t.c.Kind, ForeignKey: t.c.Key, TargetID: t.c.Target, Exists: t.exists,
			GroupID: t.assignNext.Group, UserID: t.assignNext.User, ResponsibleID: t.assignNext.Responsible})
	}
	if err := store.WriteProfile(ctx, extsync.ProfileWrite{Profile: p, UserID: getUser(r).ID,
		SetLookups: true, Lookups: lookups, SetMaps: true, Maps: maps, Entries: entries,
		DenyStates: opts.DenyStates, DraftNote: opts.DraftNote,
		CheckDept: !isNew, ExpectDept: expectDept, ExpectFingerprint: expectFP}); err != nil {
		return nil, syncApplyError(err)
	}
	res.ProfileID = p.ID
	res.Entries = len(todo)
	for _, f := range extsync.MissingRequired(p, maps) {
		res.Missing = append(res.Missing, f.Label)
	}
	sort.Strings(res.Unresolved)
	return res, nil
}

// syncStoredFingerprint: extsync.ProfileFingerprint des gespeicherten Profils.
func syncStoredFingerprint(ctx context.Context, store *extsync.Store, id string) (string, error) {
	p, err := store.GetProfile(ctx, id)
	if err != nil {
		return "", errors.New("Profil konnte nicht geladen werden")
	}
	maps, err := store.ListMaps(ctx, id)
	if err != nil {
		return "", errors.New("Zuordnungen konnten nicht geladen werden")
	}
	lookups, err := store.Lookups(ctx, id)
	if err != nil {
		return "", errors.New("Nachschlagetabellen konnten nicht geladen werden")
	}
	return extsync.ProfileFingerprint(p, lookups, maps), nil
}

// syncApplyNotice: Satz für die Oberfläche nach dem Anwenden einer Vorlage.
func syncApplyNotice(res *syncApplyResult) string {
	var parts []string
	if res.Entries > 0 {
		parts = append(parts, fmt.Sprintf("%d Einträge der Zuordnungslisten übernommen", res.Entries))
	}
	if n := len(res.Unresolved); n > 0 {
		parts = append(parts, fmt.Sprintf("%d Einträge ohne passendes Ziel – bitte im Schritt Zuordnungen nachtragen", n))
	}
	if len(res.Missing) > 0 {
		parts = append(parts, "es fehlt noch ein Pflichtfeld: "+res.Missing[0])
	}
	parts = append(parts, res.Notes...)
	return strings.Join(parts, " · ")
}

// SyncTemplateSaveWeb: POST /sync/{id}/template-web – „Als Vorlage speichern“.
// Die Vorlage liegt in der Abteilung des Profils; eine gleichnamige Vorlage
// dort wird ersetzt (neue Fassung).
func (h *Handler) SyncTemplateSaveWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.syncProfile(w, r, permSyncEdit)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Formular konnte nicht gelesen werden", http.StatusBadRequest)
		return
	}
	fail := func(msg string) {
		http.Redirect(w, r, syncBack(p.ID, r.FormValue("tab"), "", msg), http.StatusSeeOther)
	}
	tpl, err := h.syncTemplateFromProfile(r.Context(), r, p)
	if err != nil {
		fail("Vorlage: " + err.Error())
		return
	}
	name := strings.TrimSpace(r.FormValue("template_name"))
	if name == "" {
		name = p.Name
	}
	dept := ""
	if p.DepartmentID != nil {
		dept = *p.DepartmentID
	}
	if err := h.syncTemplateDeptFromProfile(r.Context(), r, p, dept); err != nil {
		fail("Vorlage: " + err.Error())
		return
	}
	_, version, err := h.syncTemplateSave(r.Context(), r, syncTemplateSaveIn{Name: name, Description: r.FormValue("template_description"),
		Department: dept, Payload: tpl, Source: "ui", ReplaceSameName: true})
	if err != nil {
		fail("Vorlage: " + err.Error())
		return
	}
	msg := "Vorlage „" + name + "“ gespeichert"
	if version > 1 {
		msg += fmt.Sprintf(" (Fassung %d)", version)
	}
	componentLog("abgleich").Info().Str("profil", p.Name).Str("vorlage", name).Str("benutzer", getUser(r).ID).Msg("als vorlage gespeichert")
	http.Redirect(w, r, syncBack(p.ID, r.FormValue("tab"), msg, ""), http.StatusSeeOther)
}

// syncTemplateOptions: wählbare Vorlagen beim Anlegen (eingebaute zuerst).
func (h *Handler) syncTemplateOptions(ctx context.Context, r *http.Request) []syncOption {
	out := []syncOption{{Value: syncTemplateFault, Label: syncTemplateLabels[syncTemplateFault]}}
	list, err := h.syncTemplates(ctx, r)
	if err != nil {
		componentLog("abgleich").Error().Err(err).Msg("vorlagen laden")
	}
	for _, t := range list {
		label := t.Name
		if t.Department != "" {
			label += " (" + t.Department + ")"
		}
		out = append(out, syncOption{Value: syncTemplatePrefix + t.ID, Label: label})
	}
	return out
}

// ── Freigabe-Anfragen zum Scharfschalten (vom KI-Zugang, mcp_sync.go) ──────

// syncArmRequest: eine offene Anfrage, das Profil scharf zu schalten.
type syncArmRequest struct {
	At, By string
}

// syncArmRequests: Freigabe-Anfragen der letzten 7 Tage (neueste zuerst), solange
// das Profil auf „Getestet“ steht (nie bei angehaltenen Profilen – deren Wiederanlauf
// entscheidet eine Person). Quelle ist das Protokoll des KI-Zugangs.
func (h *Handler) syncArmRequests(ctx context.Context, p *extsync.Profile) []syncArmRequest {
	if h.db == nil || p == nil || p.State != extsync.StateTested {
		return nil
	}
	rows, err := h.db.Query(ctx, `SELECT c.created_at, COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), ''), u.username, '')
		FROM mcp_calls c LEFT JOIN users u ON u.id = c.user_id
		WHERE c.tool = $1 AND c.ok AND c.created_at > now() - interval '7 days'
		  AND (',' || c.result_ref || ',') LIKE '%,' || $2 || ',%'
		ORDER BY c.created_at DESC LIMIT 5`, mcpToolSyncRequestArm, syncRef+":"+p.ID)
	if err != nil {
		componentLog("abgleich").Warn().Err(err).Msg("freigabe-anfragen lesen")
		return nil
	}
	defer rows.Close()
	var out []syncArmRequest
	for rows.Next() {
		var at time.Time
		var by string
		if rows.Scan(&at, &by) == nil {
			out = append(out, syncArmRequest{At: at.Local().Format("02.01.2006 15:04"), By: by})
		}
	}
	return out
}

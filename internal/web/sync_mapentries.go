package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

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
	// Suggested: Vorschlag nach dem Namen (Entwurf 3.3/3.4). Nur gesetzt, wenn
	// die Zeile noch nicht zugeordnet ist und genau ein Eintrag passt.
	Suggested        string
	SuggestedLabel   string
	SuggestedIsExact bool // Name stimmt genau (sonst nur ähnlich)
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
}

// syncMapKinds baut die vier Zuordnungslisten des Profils. Ohne Datenbank (Tests)
// bleibt die Liste leer.
func (h *Handler) syncMapKinds(ctx context.Context, r *http.Request, p *extsync.Profile) []syncMapKindView {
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
	out := make([]syncMapKindView, 0, len(extsync.MapKinds))
	for _, kind := range extsync.MapKinds {
		v := syncMapKindView{Kind: kind, Label: extsync.MapKindLabel(kind), Targets: targets[kind],
			CanCreate: kind == extsync.KindCategory && canCreateCategory}
		for _, e := range entries {
			if e.Kind != kind {
				continue
			}
			row := syncMapEntryRow{Foreign: e.ForeignKey}
			if e.Mapped() {
				row.Target = *e.TargetID
			} else {
				v.Unmapped++
				row.Suggested, row.SuggestedLabel, row.SuggestedIsExact = syncMapSuggest(e.ForeignKey, v.Targets)
			}
			if e.SeenAt != nil {
				row.SeenAt = e.SeenAt.Local().Format("02.01.2006 15:04")
			}
			v.Rows = append(v.Rows, row)
		}
		for i := 0; i < syncMapEntrySlots; i++ {
			v.Rows = append(v.Rows, syncMapEntryRow{New: true})
		}
		v.Count = len(v.Rows)
		out = append(out, v)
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
			target := strings.TrimSpace(r.FormValue("m_tgt" + at))
			if target != "" && !bareUUIDRe.MatchString(target) {
				continue
			}
			newTarget := ""
			if kind == extsync.KindCategory {
				newTarget = strings.TrimSpace(r.FormValue("m_new" + at))
			}
			out = append(out, syncMapChange{Kind: kind, Key: key, Target: target,
				NewTarget: newTarget, Delete: r.FormValue("m_del"+at) != ""})
		}
	}
	return out
}

// syncApplyMapEntries speichert die Zuordnungslisten aus dem Formular: je Art und
// Zeile die Nummer, der gewählte PDH-Eintrag und – wenn angekreuzt – „entfernen“.
// Eine Nummer ohne PDH-Eintrag bleibt als „nicht zugeordnet“ stehen.
func (h *Handler) syncApplyMapEntries(ctx context.Context, profileID string, r *http.Request) error {
	store := h.syncStore()
	for _, c := range syncMapChangesFromForm(r) {
		if c.Delete {
			if err := store.DeleteMapEntry(ctx, profileID, c.Kind, c.Key); err != nil {
				return err
			}
			continue
		}
		target := c.Target
		if c.NewTarget != "" {
			id, err := h.syncMapNewCategory(ctx, r, c.NewTarget)
			if err != nil {
				return err
			}
			if id == "" {
				return errors.New("Kategorie „" + c.NewTarget + "“ ließ sich nicht anlegen")
			}
			target = id
		}
		if err := store.SetMapEntry(ctx, profileID, c.Kind, c.Key, target); err != nil {
			return err
		}
	}
	return nil
}

// syncMapNewCategory legt eine Kategorie aus der Zuordnungsliste an (Entwurf 3.4:
// „fehlt eine Kategorie, kann sie dort gleich angelegt werden“). Gibt es sie
// schon, wird sie verwendet statt einen Fehler zu melden. Ohne das Recht
// „Kategorien verwalten“ bleibt es beim Fehler.
func (h *Handler) syncMapNewCategory(ctx context.Context, r *http.Request, name string) (string, error) {
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "#"))
	if name == "" || len([]rune(name)) > 60 {
		return "", errors.New("Name der Kategorie: 1 bis 60 Zeichen")
	}
	var id string
	err := h.db.QueryRow(ctx, `SELECT id::text FROM categories WHERE lower(name) = lower($1) LIMIT 1`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !h.canManageCategories(r) {
		return "", errors.New("Für „Kategorie anlegen“ fehlt das Recht „Kategorien verwalten“")
	}
	err = h.db.QueryRow(ctx, `INSERT INTO categories (name, color, icon, sort_order) VALUES ($1, '#6366f1', 'ti-hash', 100) RETURNING id::text`,
		name).Scan(&id)
	if err != nil {
		return "", err
	}
	componentLog("abgleich").Info().Str("kategorie", name).Str("benutzer", getUser(r).ID).Msg("kategorie aus zuordnungsliste angelegt")
	return id, nil
}

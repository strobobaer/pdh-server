package web

// Verknüpfungen zwischen Geräten (Betriebsmittel Teil 1, Entwurf 5.2):
// Standort, „Gehört zu“ und „Versorgt“ zwischen Anlagen (Tabelle asset_links).
// Dieses Paket lädt die Verknüpfungen (mit Sicht je Ende) und speichert sie
// mit allen Regeln: Recht am Gerät, Sicht auf das Ziel, Abteilung, Kreisprüfung,
// gleichzeitige Bearbeitung und Historie an beiden Enden.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	assetKindInfra       = "infrastructure"
	roleLocatedAt        = "located_at"
	rolePartOf           = "part_of"
	roleSupplies         = "supplies"
	roleUsesPart         = "uses_part"
	assetKindPart        = "spare_part"
	assetLinkForeign     = movesForeign        // „Anlage einer anderen Abteilung“
	assetLinkForeignKept = syncMapForeignLabel // „… – bleibt erhalten“
	assetLinkForeignPart = "Ersatzteil einer anderen Abteilung"

	assetLinkPositionMax = 200
)

// assetLinkEnd: das andere Ende einer Verknüpfung. Ohne Sicht bleibt nur die Kennung.
type assetLinkEnd struct {
	ID, Name, Path, Type, TypeLabel, TypeIcon, Group string
	Visible                                          bool
	Inactive                                         bool   // nur beim Standort: Ziel nicht mehr aktiv oder ausgeblendet
	NextDue                                          string // nächste Fälligkeit (TT.MM.JJJJ) Prüfung/Gefährdungsbeurteilung
	// nur bei „braucht Teil“ (Ende = Ersatzteil, nur mit Lagersicht gefüllt)
	Number, Unit, Stock, Min string
	Low                      bool // Bestand unter dem Mindestbestand
}

type assetLink struct {
	ID, Role, Position, Note string
	Qty                      string       // nur „braucht Teil“ (Menge, mit Dezimalkomma bzw. -punkt je Sprache)
	Other                    assetLinkEnd // das jeweils andere Ende
}

type assetLinkSet struct {
	LocatedAt *assetLink
	PartOf    []assetLink
	Supplies  []assetLink
	Uses      []assetLink // „braucht Teil“: Ersatzteile am Gerät
	Incoming  []assetLink // Gegenrichtung: Verknüpfungen mit to_id = diese Anlage (Other = das Gerät)
}

// Count: Zahl aller Verknüpfungen (für die Zahl am Reiter).
func (s assetLinkSet) Count() int {
	n := len(s.PartOf) + len(s.Supplies) + len(s.Incoming) + len(s.Uses)
	if s.LocatedAt != nil {
		n++
	}
	return n
}

// assetLinkError: Fehler mit HTTP-Status; Msg ist der deutsche Text (zugleich Übersetzungsschlüssel).
type assetLinkError struct {
	Status int
	Msg    string
	Arg    string // angehängter Name (nicht übersetzt), z. B. der Anlagenname hinter „Keine Berechtigung für die Anlage:“
}

func (e *assetLinkError) Error() string { return e.Msg + e.Arg }

func newAssetLinkError(status int, err error) error {
	return &assetLinkError{Status: status, Msg: err.Error()}
}

// assetLinkInput: die Felder des Formulars „Standort und Zugehörigkeit“.
type assetLinkInput struct {
	LocatedAt, LocatedAtFrom    string
	PartOfShown, PartOfKeep     []string          // Link-Kennungen
	PartOfPos                   map[string]string // Link-Kennung → Position
	PartOfPosOrig               map[string]string // Position beim Öffnen des Formulars (Vergleich gegen Veraltetes)
	PartOfAdd, PartOfAddPos     string
	SuppliesShown, SuppliesKeep []string
	SuppliesAdd                 string
	// Ersatzteile am Gerät („braucht Teil“): Menge und Einbauort je Zeile, jeweils mit dem Stand
	// beim Öffnen des Formulars; UsesAdd = Kennung des neuen Teils.
	UsesShown, UsesKeep             []string
	UsesQty, UsesQtyOrig            map[string]string
	UsesPos, UsesPosOrig            map[string]string
	UsesAdd, UsesAddQty, UsesAddPos string
}

// assetLinkStale: Text, wenn die Verknüpfungen inzwischen anderswo geändert wurden.
const assetLinkStale = "Inzwischen geändert – jemand hat die Verknüpfungen schon geändert. Bitte die Seite neu laden."

// normLinkPos: Position bzw. Einbauort wie gespeichert (ohne Rand-Leerzeichen, höchstens 200 Zeichen).
func normLinkPos(s string) string {
	return clipRunes(strings.TrimSpace(s), assetLinkPositionMax)
}

var linkQtyRe = regexp.MustCompile(`^\d{1,10}([.,]\d{1,3})?$`)

// assetLinkQtyBad: Hinweis zur Menge (freiwillig; wenn angegeben, größer 0).
const assetLinkQtyBad = "Die Menge muss eine Zahl größer 0 sein – oder leer bleiben (höchstens drei Nachkommastellen)."

// parseLinkQty: Menge aus dem Formular (Komma oder Punkt, höchstens drei Stellen, größer 0) in der
// Schreibweise für PostgreSQL. Eine leere Menge ist erlaubt (die Stückzahl ist freiwillig) und kommt
// als "" zurück – die Abfragen machen daraus NULL. Sonst ein Fehler mit Status 400.
func parseLinkQty(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if !linkQtyRe.MatchString(s) {
		return "", newAssetLinkError(http.StatusBadRequest, uiError(assetLinkQtyBad))
	}
	s = strings.Replace(s, ",", ".", 1)
	if f, err := strconv.ParseFloat(s, 64); err != nil || f <= 0 {
		return "", newAssetLinkError(http.StatusBadRequest, uiError(assetLinkQtyBad))
	}
	return s, nil
}

// fmtLinkQty: gespeicherte Menge ohne überflüssige Nullen, in der Sprache der Oberfläche.
func fmtLinkQty(s, lang string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if lang != "en" {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func formList(r *http.Request, key string) []string {
	var out []string
	for _, v := range r.PostForm[key] {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parseAssetLinkForm liest das Formular (Felder wie in Task 6 beschrieben).
func parseAssetLinkForm(r *http.Request) assetLinkInput {
	_ = r.ParseForm()
	in := assetLinkInput{
		LocatedAt:     strings.TrimSpace(r.PostFormValue("located_at")),
		LocatedAtFrom: strings.TrimSpace(r.PostFormValue("located_at_from")),
		PartOfShown:   formList(r, "part_of_shown"),
		PartOfKeep:    formList(r, "part_of_keep"),
		PartOfPos:     map[string]string{},
		PartOfPosOrig: map[string]string{},
		PartOfAdd:     strings.TrimSpace(r.PostFormValue("part_of_add")),
		PartOfAddPos:  clipRunes(strings.TrimSpace(r.PostFormValue("part_of_add_pos")), assetLinkPositionMax),
		SuppliesShown: formList(r, "supplies_shown"),
		SuppliesKeep:  formList(r, "supplies_keep"),
		SuppliesAdd:   strings.TrimSpace(r.PostFormValue("supplies_add")),
		UsesShown:     formList(r, "uses_shown"),
		UsesKeep:      formList(r, "uses_keep"),
		UsesQty:       map[string]string{},
		UsesQtyOrig:   map[string]string{},
		UsesPos:       map[string]string{},
		UsesPosOrig:   map[string]string{},
		UsesAdd:       strings.TrimSpace(r.PostFormValue("uses_add")),
		UsesAddQty:    strings.TrimSpace(r.PostFormValue("uses_add_qty")),
		UsesAddPos:    normLinkPos(r.PostFormValue("uses_add_pos")),
	}
	field := func(dst map[string]string, key, id string) {
		if v, ok := r.PostForm[key+id]; ok && len(v) > 0 {
			dst[id] = normLinkPos(v[0])
		}
	}
	for _, id := range in.PartOfShown {
		field(in.PartOfPos, "part_of_pos_", id)
		field(in.PartOfPosOrig, "part_of_pos_orig_", id)
	}
	for _, id := range in.UsesShown {
		field(in.UsesQty, "uses_qty_", id)
		field(in.UsesQtyOrig, "uses_qty_orig_", id)
		field(in.UsesPos, "uses_pos_", id)
		field(in.UsesPosOrig, "uses_pos_orig_", id)
	}
	return in
}

// ── Laden ──

// loadAssetLinks lädt die Verknüpfungen einer Anlage in beide Richtungen.
// part_of, supplies und Incoming zeigen nur aktive, nicht ausgeblendete andere
// Enden; der Standort wird immer geladen (sonst sperrte „Inzwischen geändert“
// das Gerät dauerhaft). Je anderem Ende wird die Sicht einmal geprüft.
func (h *Handler) loadAssetLinks(r *http.Request, infraID string) (assetLinkSet, error) {
	var set assetLinkSet
	ctx := r.Context()
	type rowT struct {
		link   assetLink
		active bool
		name   string
		typ    string
		path   string
	}
	read := func(q string) ([]rowT, error) {
		rs, err := h.db.Query(ctx, q, infraID)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		var out []rowT
		for rs.Next() {
			var x rowT
			if err := rs.Scan(&x.link.ID, &x.link.Role, &x.link.Position, &x.link.Note, &x.link.Other.ID, &x.name, &x.typ, &x.active, &x.path); err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, rs.Err()
	}
	const sel = `SELECT l.id::text, l.role, l.position, l.note, `
	outgoing, err := read(sel + `l.to_id::text, i.name, i.type::text, (i.active AND i.hidden_at IS NULL), ` + assetPathExpr("i.id") + `
		FROM asset_links l JOIN infrastructure i ON i.id = l.to_id
		WHERE l.from_kind = 'infrastructure' AND l.from_id = $1::uuid AND l.to_kind = 'infrastructure'
		  AND l.role IN ('located_at', 'part_of', 'supplies')
		  AND (l.role = 'located_at' OR (i.active AND i.hidden_at IS NULL))
		ORDER BY l.role, lower(i.name), l.id`)
	if err != nil {
		return set, err
	}
	incoming, err := read(sel + `l.from_id::text, i.name, i.type::text, (i.active AND i.hidden_at IS NULL), ` + assetPathExpr("i.id") + `
		FROM asset_links l JOIN infrastructure i ON i.id = l.from_id
		WHERE l.to_kind = 'infrastructure' AND l.to_id = $1::uuid AND l.from_kind = 'infrastructure'
		  AND l.role IN ('located_at', 'part_of', 'supplies')
		  AND i.active AND i.hidden_at IS NULL
		ORDER BY l.role, lower(i.name), l.id`)
	if err != nil {
		return set, err
	}

	seen := map[string]bool{}
	visible := func(id string) bool {
		v, ok := seen[id]
		if !ok {
			v = h.syncMayViewAsset(r, id)
			seen[id] = v
		}
		return v
	}
	var dueIDs []string
	fill := func(x rowT) assetLink {
		l := x.link
		if !visible(l.Other.ID) {
			l.Other = assetLinkEnd{ID: l.Other.ID}
			return l
		}
		l.Other.Visible = true
		l.Other.Name = x.name
		l.Other.Path = x.path
		l.Other.Type = x.typ
		l.Other.TypeLabel = infraTypeLabel(x.typ)
		l.Other.TypeIcon = infraTypeIcon(x.typ)
		l.Other.Group = infraTypeGroupLabel(infraTypeGroup(x.typ))
		if !x.active {
			l.Other.Inactive = true // nur beim Standort möglich
		} else {
			dueIDs = append(dueIDs, l.Other.ID)
		}
		return l
	}
	for _, x := range outgoing {
		l := fill(x)
		switch x.link.Role {
		case roleLocatedAt:
			c := l
			set.LocatedAt = &c
		case rolePartOf:
			set.PartOf = append(set.PartOf, l)
		case roleSupplies:
			set.Supplies = append(set.Supplies, l)
		}
	}
	for _, x := range incoming {
		set.Incoming = append(set.Incoming, fill(x))
	}

	// nächste Fälligkeit: eine Abfrage für alle sichtbaren, aktiven Enden
	if len(dueIDs) > 0 {
		due := map[string]string{}
		rs, err := h.db.Query(ctx, `SELECT infrastructure_id::text, to_char(min(next_due), 'DD.MM.YYYY')
			FROM infra_obligations
			WHERE infrastructure_id = ANY($1::uuid[]) AND kind IN ('inspection', 'risk_assessment', 'replacement', 'acceptance')
			  AND `+obligationNotSuperseded("infra_obligations")+` AND next_due IS NOT NULL
			GROUP BY infrastructure_id`, dueIDs)
		if err == nil {
			for rs.Next() {
				var id, d string
				if rs.Scan(&id, &d) == nil {
					due[id] = d
				}
			}
			rs.Close()
		}
		apply := func(l *assetLink) {
			if l.Other.Visible && !l.Other.Inactive {
				l.Other.NextDue = due[l.Other.ID]
			}
		}
		if set.LocatedAt != nil {
			apply(set.LocatedAt)
		}
		for i := range set.PartOf {
			apply(&set.PartOf[i])
		}
		for i := range set.Supplies {
			apply(&set.Supplies[i])
		}
		for i := range set.Incoming {
			apply(&set.Incoming[i])
		}
	}
	set.Uses, err = h.loadAssetUses(r, infraID)
	if err != nil {
		return set, err
	}
	return set, nil
}

// loadAssetUses lädt die Ersatzteile am Gerät („braucht Teil“). Ohne Lagersicht auf ein Teil bleiben
// nur Menge und Einbauort stehen – weder Name noch Nummer noch Bestand. Ausgeblendete Teile fehlen.
func (h *Handler) loadAssetUses(r *http.Request, infraID string) ([]assetLink, error) {
	sc, err := h.stockScopeFor(r)
	if err != nil {
		componentLog("lager").Error().Err(err).Msg("abteilungen für ersatzteile am gerät")
		sc = stockScope{} // nichts sichtbar
	}
	lang := h.requestLang(r)
	rs, err := h.db.Query(r.Context(), `WITH `+stockPartDeptCTE+`
		SELECT l.id::text, l.position, l.note, COALESCE(l.qty::text, ''), sp.id::text, sp.part_number, sp.name, sp.unit,
		       sp.stock_qty::text, sp.min_qty::text, (sp.min_qty > 0 AND sp.stock_qty <= sp.min_qty),
		       `+stockPartVisibleSQL("sp", 2)+`
		FROM asset_links l JOIN spare_parts sp ON sp.id = l.to_id
		WHERE l.from_kind = 'infrastructure' AND l.from_id = $1::uuid AND l.to_kind = 'spare_part'
		  AND l.role = 'uses_part' AND sp.hidden_at IS NULL
		ORDER BY lower(sp.name), l.id`, infraID, sc.Arg())
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []assetLink
	for rs.Next() {
		var l assetLink
		var qty, stock, minq string
		var visible bool
		l.Role = roleUsesPart
		if err := rs.Scan(&l.ID, &l.Position, &l.Note, &qty, &l.Other.ID, &l.Other.Number, &l.Other.Name, &l.Other.Unit,
			&stock, &minq, &l.Other.Low, &visible); err != nil {
			return nil, err
		}
		l.Qty = fmtLinkQty(qty, lang)
		if !visible {
			l.Other = assetLinkEnd{} // weder Name noch Nummer noch Bestand
		} else {
			l.Other.Visible = true
			l.Other.Stock, l.Other.Min = fmtLinkQty(stock, lang), fmtLinkQty(minq, lang)
		}
		out = append(out, l)
	}
	return out, rs.Err()
}

// ── Historie ──

// assetLinkHistoryTx schreibt eine Historienzeile an der Anlage refID (nur Kennungen bzw. Texte, nie Namen).
func assetLinkHistoryTx(ctx context.Context, tx pgx.Tx, field, refID, oldID, newID, userID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, old_value, new_value, message, created_by)
		VALUES ('infrastructure', $1::uuid, 'update', $2, $3, $4, '', NULLIF($5, '')::uuid)`,
		refID, field, oldID, newID, userID)
	return err
}

// ── Speichern ──

func inList(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func diffList(shown, keep []string) []string {
	var out []string
	for _, id := range shown {
		if !inList(keep, id) {
			out = append(out, id)
		}
	}
	return out
}

// saveAssetLinks speichert das Formular „Standort und Zugehörigkeit“ nach den Regeln 1–12 des Plans.
func (h *Handler) saveAssetLinks(r *http.Request, infraID string, in assetLinkInput) (string, error) {
	ctx := r.Context()
	if !isUUIDString(infraID) {
		return "", newAssetLinkError(http.StatusNotFound, uiError("Anlage nicht gefunden"))
	}
	if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", infraID) {
		return "", newAssetLinkError(http.StatusForbidden, uiError("Keine Berechtigung, diese Anlage zu bearbeiten"))
	}
	userID := ""
	if u := getUser(r); u != nil {
		userID = u.ID
	}
	// Anlagen im Bau: gesperrt sind das Gerät und jedes Ziel – auch das bisherige, das hier aus der
	// Datenbank kommt (das Formular nennt es beim Leeren oder Entfernen nicht; das Schreibnetz sieht
	// dann keine Anlage).
	locked := h.assetLinkLockCheck(r)
	if err := locked(infraID); err != nil {
		return "", err
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	// Kreisprüfung: alle Zugänge über „Gehört zu“ serialisieren. Die Sperre kommt vor den
	// Zeilensperren, damit zwei Speichervorgänge sich nicht gegenseitig festhalten.
	if in.PartOfAdd != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('pdh_asset_links_part_of'))`); err != nil {
			return "", err
		}
	}
	// FOR NO KEY UPDATE sperrt das Gerät gegen Löschen und gleichzeitiges Speichern; Ziele werden mit
	// FOR KEY SHARE gehalten (gegen Löschen), das verträgt sich mit dieser Sperre – zwei Geräte, die
	// einander als Ziel nennen, verklemmen sich so nicht.
	var devType string
	if err := tx.QueryRow(ctx, `SELECT type::text FROM infrastructure WHERE id = $1::uuid FOR NO KEY UPDATE`, infraID).Scan(&devType); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", newAssetLinkError(http.StatusNotFound, uiError("Anlage nicht gefunden"))
		}
		return "", err
	}

	// aktueller Standort – ungefiltert gelesen
	var curLinkID, curTo string
	err = tx.QueryRow(ctx, `SELECT id::text, to_id::text FROM asset_links
		WHERE from_kind = 'infrastructure' AND from_id = $1::uuid AND role = 'located_at' FOR UPDATE`, infraID).Scan(&curLinkID, &curTo)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if curTo != in.LocatedAtFrom {
		return "", newAssetLinkError(http.StatusConflict, uiError(assetLinkStale))
	}

	changed := false
	var notes []string

	// neues Ziel prüfen (Regel 5) und halten: ohne die Sperre könnte ein gleichzeitiges Löschen des
	// Ziels eine Verknüpfung ohne Ziel hinterlassen (der Löschauslöser sähe sie noch nicht).
	checkTarget := func(id string) error {
		if !isUUIDString(id) {
			return newAssetLinkError(http.StatusBadRequest, uiError("Ziel nicht gefunden oder nicht aktiv"))
		}
		if id == infraID {
			return newAssetLinkError(http.StatusBadRequest, uiError("Eine Anlage kann nicht mit sich selbst verknüpft werden."))
		}
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM infrastructure WHERE id = $1::uuid AND active AND hidden_at IS NULL FOR KEY SHARE`, id).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return newAssetLinkError(http.StatusBadRequest, uiError("Ziel nicht gefunden oder nicht aktiv"))
		}
		if err != nil {
			return err
		}
		if !h.syncMayViewAsset(r, id) {
			return newAssetLinkError(http.StatusForbidden, uiError("Keine Berechtigung für das Ziel"))
		}
		return locked(id)
	}

	// Standort (Regeln 4, 4a)
	if in.LocatedAt != in.LocatedAtFrom {
		if curTo != "" && !h.syncMayViewAsset(r, curTo) {
			return "", newAssetLinkError(http.StatusForbidden, uiError("Der Standort liegt in einer anderen Abteilung und bleibt erhalten."))
		}
		if err := locked(curTo); err != nil { // das bisherige Ziel
			return "", err
		}
		if in.LocatedAt != "" {
			if err := checkTarget(in.LocatedAt); err != nil {
				return "", err
			}
		}
		if curLinkID != "" {
			if _, err := tx.Exec(ctx, `DELETE FROM asset_links WHERE id = $1::uuid`, curLinkID); err != nil {
				return "", err
			}
		}
		if in.LocatedAt != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, created_by, updated_by)
				VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, 'located_at', NULLIF($3, '')::uuid, NULLIF($3, '')::uuid)`,
				infraID, in.LocatedAt, userID); err != nil {
				if assetLinkIsUnique(err) {
					return "", newAssetLinkError(http.StatusConflict, uiError(assetLinkStale))
				}
				return "", err
			}
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_located_at", infraID, curTo, in.LocatedAt, userID); err != nil {
			return "", err
		}
		if curTo != "" {
			if err := assetLinkHistoryTx(ctx, tx, "linked_located_at", curTo, infraID, "", userID); err != nil {
				return "", err
			}
		}
		if in.LocatedAt != "" {
			if err := assetLinkHistoryTx(ctx, tx, "linked_located_at", in.LocatedAt, "", infraID, userID); err != nil {
				return "", err
			}
		}
		changed = true
	}

	// Neu: „Gehört zu“ und „Versorgt“ (Regeln 5–7, 10)
	add := func(role, target, pos string) error {
		if err := checkTarget(target); err != nil {
			return err
		}
		if role == roleSupplies && !assetLinkSuppliesAllowed(devType) {
			return newAssetLinkError(http.StatusBadRequest, uiError("„Versorgt“ gibt es nur bei Druckgeräten und Hydraulikaggregaten."))
		}
		if role == rolePartOf {
			// Alle Anlagen, zu denen das Ziel (über „Gehört zu“) gehört – ohne Grenze der Tiefe. UNION
			// (nicht UNION ALL) wirft schon besuchte Anlagen weg, so endet die Abfrage auch bei einem
			// Kreis, der durch Altdaten schon besteht; sie wächst nur mit der Zahl der Anlagen.
			var cycle bool
			if err := tx.QueryRow(ctx, `WITH RECURSIVE up(id) AS (
					SELECT $2::uuid
					UNION
					SELECT l.to_id FROM asset_links l JOIN up ON l.from_id = up.id
					WHERE l.from_kind = 'infrastructure' AND l.to_kind = 'infrastructure' AND l.role = 'part_of'
				) SELECT EXISTS (SELECT 1 FROM up WHERE id = $1::uuid)`, infraID, target).Scan(&cycle); err != nil {
				return err
			}
			if cycle {
				return newAssetLinkError(http.StatusBadRequest, uiError("„Gehört zu“ würde einen Kreis bilden."))
			}
		}
		var newID string
		err := tx.QueryRow(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, position, created_by, updated_by)
			VALUES ('infrastructure', $1::uuid, 'infrastructure', $2::uuid, $3, $4, NULLIF($5, '')::uuid, NULLIF($5, '')::uuid)
			ON CONFLICT (from_kind, from_id, role, to_kind, to_id) DO NOTHING RETURNING id::text`,
			infraID, target, role, pos, userID).Scan(&newID)
		if errors.Is(err, pgx.ErrNoRows) {
			notes = append(notes, uiError("Die Anlage ist schon verknüpft").Error())
			return nil
		}
		if err != nil {
			return err
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_"+role, infraID, "", target, userID); err != nil {
			return err
		}
		if err := assetLinkHistoryTx(ctx, tx, "linked_"+role, target, "", infraID, userID); err != nil {
			return err
		}
		changed = true
		return nil
	}
	if in.PartOfAdd != "" {
		if err := add(rolePartOf, in.PartOfAdd, clipRunes(in.PartOfAddPos, assetLinkPositionMax)); err != nil {
			return "", err
		}
	}
	if in.SuppliesAdd != "" {
		if err := add(roleSupplies, in.SuppliesAdd, ""); err != nil {
			return "", err
		}
	}

	// Entfernen (Regel 8): nur angezeigte, nicht behaltene, sichtbare Zeilen dieses Geräts
	remove := func(role string, ids []string) error {
		for _, id := range ids {
			if !isUUIDString(id) {
				continue
			}
			var to string
			err := tx.QueryRow(ctx, `SELECT to_id::text FROM asset_links
				WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $2::uuid AND role = $3 FOR UPDATE`,
				id, infraID, role).Scan(&to)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if !h.syncMayViewAsset(r, to) {
				continue
			}
			if err := locked(to); err != nil { // bisheriges Ziel im Bau
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM asset_links WHERE id = $1::uuid`, id); err != nil {
				return err
			}
			if err := assetLinkHistoryTx(ctx, tx, "link_"+role, infraID, to, "", userID); err != nil {
				return err
			}
			if err := assetLinkHistoryTx(ctx, tx, "linked_"+role, to, infraID, "", userID); err != nil {
				return err
			}
			changed = true
		}
		return nil
	}
	removedPart := diffList(in.PartOfShown, in.PartOfKeep)
	if err := remove(rolePartOf, removedPart); err != nil {
		return "", err
	}
	if err := remove(roleSupplies, diffList(in.SuppliesShown, in.SuppliesKeep)); err != nil {
		return "", err
	}

	// Positionen (Regel 9): nur angezeigte und behaltene Zeilen mit sichtbarem Ziel
	keepIDs := make([]string, 0, len(in.PartOfShown))
	for _, id := range in.PartOfShown {
		if inList(in.PartOfKeep, id) && isUUIDString(id) {
			keepIDs = append(keepIDs, id)
		}
	}
	sort.Strings(keepIDs)
	for _, id := range keepIDs {
		pos, ok := in.PartOfPos[id]
		if !ok {
			continue
		}
		pos = normLinkPos(pos)
		// Geändert wird nur, was sich gegenüber dem Stand beim Öffnen des Formulars ändert; ein
		// veraltetes Formular überschreibt so nichts, was inzwischen anderswo geändert wurde.
		orig, hasOrig := in.PartOfPosOrig[id]
		if hasOrig && pos == normLinkPos(orig) {
			continue
		}
		var to, old string
		err := tx.QueryRow(ctx, `SELECT to_id::text, position FROM asset_links
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $2::uuid AND role = 'part_of' FOR UPDATE`,
			id, infraID).Scan(&to, &old)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !hasOrig || normLinkPos(old) != normLinkPos(orig) { // ohne Stand beim Öffnen wird nichts überschrieben
			return "", newAssetLinkError(http.StatusConflict, uiError(assetLinkStale))
		}
		if old == pos || !h.syncMayViewAsset(r, to) {
			continue
		}
		if err := locked(to); err != nil { // Ziel im Bau
			return "", err
		}
		if _, err := tx.Exec(ctx, `UPDATE asset_links SET position = $2, updated_by = NULLIF($3, '')::uuid, updated_at = NOW()
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $4::uuid AND role = 'part_of'`,
			id, pos, userID, infraID); err != nil {
			return "", err
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_position", infraID, old, pos, userID); err != nil {
			return "", err
		}
		changed = true
	}

	// Ersatzteile am Gerät („braucht Teil“)
	usesChanged, usesNotes, err := h.saveAssetUses(r, tx, infraID, userID, in)
	if err != nil {
		return "", err
	}
	changed = changed || usesChanged
	notes = append(notes, usesNotes...)

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	if !changed {
		if len(notes) > 0 {
			return strings.Join(notes, " "), nil
		}
		return uiError("Keine Änderung").Error(), nil
	}
	return uiError("Standort und Zugehörigkeit gespeichert").Error(), nil
}

// assetLinkLockCheck: prüft, ob eine Anlage für die Person im Bau gesperrt ist (403). Der Stand
// wird erst bei der ersten Anlage geladen; ein nicht ladbarer Stand sperrt alles.
func (h *Handler) assetLinkLockCheck(r *http.Request) func(id string) error {
	var sight *constructionSight
	return func(id string) error {
		if id == "" {
			return nil
		}
		if sight == nil {
			s := h.constructionSight(r)
			sight = &s
		}
		if sight.Locked(id) {
			return newAssetLinkError(http.StatusForbidden, errors.New(msgConstructionLocked))
		}
		return nil
	}
}

// saveAssetUses speichert die Ersatzteile am Gerät („braucht Teil“) in der Transaktion des Formulars.
// Recht am Gerät (infrastructure.edit) hat saveAssetLinks schon geprüft; hier kommt die Lagersicht
// auf das Teil dazu. Zeilen mit einem Teil, das die Person nicht sehen darf, bleiben unberührt.
func (h *Handler) saveAssetUses(r *http.Request, tx pgx.Tx, infraID, userID string, in assetLinkInput) (changed bool, notes []string, err error) {
	ctx := r.Context()
	bad := func(status int, msg string) error { return newAssetLinkError(status, uiError(msg)) }
	partSeen := map[string]bool{}
	mayPart := func(id string) bool {
		v, ok := partSeen[id]
		if !ok {
			v = h.canSeePart(r, id)
			partSeen[id] = v
		}
		return v
	}

	// neu
	if in.UsesAdd != "" {
		if !isUUIDString(in.UsesAdd) {
			return false, nil, bad(http.StatusBadRequest, "Ersatzteil nicht gefunden")
		}
		qty, err := parseLinkQty(in.UsesAddQty)
		if err != nil {
			return false, nil, err
		}
		// Teil halten (gegen gleichzeitiges Löschen), dann Sicht prüfen
		var one int
		err = tx.QueryRow(ctx, `SELECT 1 FROM spare_parts WHERE id = $1::uuid AND active AND hidden_at IS NULL FOR KEY SHARE`, in.UsesAdd).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil, bad(http.StatusBadRequest, "Ersatzteil nicht gefunden")
		}
		if err != nil {
			return false, nil, err
		}
		if !mayPart(in.UsesAdd) {
			return false, nil, bad(http.StatusForbidden, "Keine Berechtigung für das Ersatzteil")
		}
		var newID string
		err = tx.QueryRow(ctx, `INSERT INTO asset_links (from_kind, from_id, to_kind, to_id, role, position, qty, created_by, updated_by)
			VALUES ('infrastructure', $1::uuid, 'spare_part', $2::uuid, 'uses_part', $3, NULLIF($4, '')::numeric, NULLIF($5, '')::uuid, NULLIF($5, '')::uuid)
			ON CONFLICT (from_kind, from_id, role, to_kind, to_id) DO NOTHING RETURNING id::text`,
			infraID, in.UsesAdd, normLinkPos(in.UsesAddPos), qty, userID).Scan(&newID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			notes = append(notes, uiError("Das Ersatzteil ist schon eingetragen").Error())
		case err != nil:
			return false, nil, err
		default:
			if err := assetLinkHistoryTx(ctx, tx, "link_uses_part", infraID, "", in.UsesAdd, userID); err != nil {
				return false, nil, err
			}
			changed = true
		}
	}

	// entfernen: nur angezeigte, nicht behaltene Zeilen dieses Geräts mit sichtbarem Teil
	for _, id := range diffList(in.UsesShown, in.UsesKeep) {
		if !isUUIDString(id) {
			continue
		}
		var to string
		err := tx.QueryRow(ctx, `SELECT to_id::text FROM asset_links
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $2::uuid AND role = 'uses_part' FOR UPDATE`,
			id, infraID).Scan(&to)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, nil, err
		}
		if !mayPart(to) {
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM asset_links WHERE id = $1::uuid`, id); err != nil {
			return false, nil, err
		}
		if err := assetLinkHistoryTx(ctx, tx, "link_uses_part", infraID, to, "", userID); err != nil {
			return false, nil, err
		}
		changed = true
	}

	// Menge und Einbauort geänderter, behaltener Zeilen
	keep := make([]string, 0, len(in.UsesShown))
	for _, id := range in.UsesShown {
		if inList(in.UsesKeep, id) && isUUIDString(id) {
			keep = append(keep, id)
		}
	}
	sort.Strings(keep)
	for _, id := range keep {
		newQty, qtyGiven := in.UsesQty[id]
		newPos, posGiven := in.UsesPos[id]
		origQty, hasQtyOrig := in.UsesQtyOrig[id]
		origPos, hasPosOrig := in.UsesPosOrig[id]
		qtyChange := qtyGiven && !(hasQtyOrig && newQty == strings.TrimSpace(origQty))
		posChange := posGiven && !(hasPosOrig && newPos == normLinkPos(origPos))
		if !qtyChange && !posChange {
			continue
		}
		var to, oldQty, oldPos string
		err := tx.QueryRow(ctx, `SELECT to_id::text, COALESCE(qty::text, ''), position FROM asset_links
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $2::uuid AND role = 'uses_part' FOR UPDATE`,
			id, infraID).Scan(&to, &oldQty, &oldPos)
		if errors.Is(err, pgx.ErrNoRows) { // fremde oder inzwischen entfernte Zeile
			return false, nil, bad(http.StatusConflict, assetLinkStale)
		}
		if err != nil {
			return false, nil, err
		}
		if !mayPart(to) {
			continue
		}
		// Stand beim Öffnen gegen die Datenbank: wurde die Zeile inzwischen geändert, nichts überschreiben
		if (qtyChange && !hasQtyOrig) || (posChange && !hasPosOrig) { // ohne Stand beim Öffnen wird nichts überschrieben
			return false, nil, bad(http.StatusConflict, assetLinkStale)
		}
		if qtyChange && hasQtyOrig {
			if oq, err := parseLinkQty(origQty); err != nil || !sameNumber(oq, oldQty) {
				return false, nil, bad(http.StatusConflict, assetLinkStale)
			}
		}
		if posChange && hasPosOrig && normLinkPos(oldPos) != normLinkPos(origPos) {
			return false, nil, bad(http.StatusConflict, assetLinkStale)
		}
		setQty, setPos := oldQty, oldPos
		if qtyChange {
			q, err := parseLinkQty(newQty)
			if err != nil {
				return false, nil, err
			}
			setQty = q
		}
		if posChange {
			setPos = newPos
		}
		qtyDiff := qtyChange && !sameNumber(setQty, oldQty)
		posDiff := posChange && setPos != oldPos
		if !qtyDiff && !posDiff {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE asset_links SET qty = NULLIF($2, '')::numeric, position = $3, updated_by = NULLIF($4, '')::uuid, updated_at = NOW()
			WHERE id = $1::uuid AND from_kind = 'infrastructure' AND from_id = $5::uuid AND role = 'uses_part'`,
			id, setQty, setPos, userID, infraID); err != nil {
			return false, nil, err
		}
		if qtyDiff {
			if err := assetLinkHistoryTx(ctx, tx, "link_uses_qty", infraID, oldQty, setQty, userID); err != nil {
				return false, nil, err
			}
		}
		if posDiff {
			if err := assetLinkHistoryTx(ctx, tx, "link_uses_position", infraID, oldPos, setPos, userID); err != nil {
				return false, nil, err
			}
		}
		changed = true
	}
	return changed, notes, nil
}

// sameNumber: gleiche Zahl, unabhängig von der Schreibweise („2“, „2.000“, „2,0“). Leer (keine Menge)
// ist nur mit leer gleich, nie mit einer Zahl.
func sameNumber(a, b string) bool {
	if a, b = strings.TrimSpace(a), strings.TrimSpace(b); a == "" || b == "" {
		return a == b
	}
	fa, ea := strconv.ParseFloat(strings.Replace(strings.TrimSpace(a), ",", ".", 1), 64)
	fb, eb := strconv.ParseFloat(strings.Replace(strings.TrimSpace(b), ",", ".", 1), 64)
	return ea == nil && eb == nil && fa == fb
}

// assetLinkIsUnique: Verletzung einer Eindeutigkeit (gleichzeitiger zweiter Standort).
func assetLinkIsUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

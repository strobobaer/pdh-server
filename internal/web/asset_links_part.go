package web

// Teileseite, Reiter „Verwendung“: Anlagen wählen, an denen das Teil gebraucht wird (Betriebsmittel,
// 0.82.133). Route POST /inventory/{id}/used-in. Die Zeilen sind dieselben wie am Gerät
// (asset_links, Rolle uses_part); gespeichert wird mit saveAssetUses, damit beide Seiten dieselben
// Regeln, dieselbe Historie und dieselbe Prüfung auf veraltete Stände haben.

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// partUsesMax: höchstens so viele Zeilen je Speichern (Schutz vor Missbrauch, weit über dem Üblichen).
const partUsesMax = 300

// partUsesAdd: eine neue Anlage, an der das Teil gebraucht wird (Menge und Einbauort freiwillig).
type partUsesAdd struct{ Infra, Qty, Pos string }

// partUsesInput: das Formular „Verwendet in“ der Teileseite. Die Zeilen stehen über die Kennung der
// Verknüpfung (Gerät und Teil werden aus der Datenbank gelesen, nie aus dem Formular).
type partUsesInput struct {
	Shown, Keep                []string
	Qty, QtyOrig, Pos, PosOrig map[string]string
	Adds                       []partUsesAdd
}

func parsePartUsesForm(r *http.Request) partUsesInput {
	_ = r.ParseForm()
	in := partUsesInput{
		Shown: formList(r, "used_shown"), Keep: formList(r, "used_keep"),
		Qty: map[string]string{}, QtyOrig: map[string]string{}, Pos: map[string]string{}, PosOrig: map[string]string{},
	}
	field := func(dst map[string]string, key, id string) {
		if v, ok := r.PostForm[key+id]; ok && len(v) > 0 {
			dst[id] = normLinkPos(v[0])
		}
	}
	for _, id := range in.Shown {
		field(in.Qty, "used_qty_", id)
		field(in.QtyOrig, "used_qty_orig_", id)
		field(in.Pos, "used_pos_", id)
		field(in.PosOrig, "used_pos_orig_", id)
	}
	infra, qty, pos := r.PostForm["add_infra"], r.PostForm["add_qty"], r.PostForm["add_pos"]
	for i, v := range infra {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		a := partUsesAdd{Infra: v}
		if i < len(qty) {
			a.Qty = strings.TrimSpace(qty[i])
		}
		if i < len(pos) {
			a.Pos = normLinkPos(pos[i])
		}
		in.Adds = append(in.Adds, a)
	}
	return in
}

// savePartUses speichert das Formular „Verwendet in“ in einer Transaktion. Rechte und Sperren:
//   - je beteiligter Anlage (neu, geändert oder entfernt) infrastructure.edit am Gerät (hasPermRec) und
//     keine Bau-Sperre; fehlt eines, wird nichts gespeichert (403 mit dem Namen der Anlage);
//   - Sicht auf das Teil (Lager, Abteilung);
//   - Zeilen von Anlagen, die die Person nicht sehen darf, bleiben unberührt.
//
// Sperrreihenfolge wie am Gerät: erst die Geräte (nach Kennung sortiert, FOR NO KEY UPDATE), dann das
// Teil (FOR KEY SHARE) – so verklemmen sich die Anlagenseite und die Teileseite nicht.
func (h *Handler) savePartUses(r *http.Request, partID string, in partUsesInput) (changed bool, notes []string, err error) {
	ctx := r.Context()
	bad := func(status int, msg string) error { return newAssetLinkError(status, uiError(msg)) }
	if !isUUIDString(partID) || !h.canSeePart(r, partID) {
		return false, nil, bad(http.StatusNotFound, "Ersatzteil nicht gefunden")
	}
	if len(in.Shown) > partUsesMax || len(in.Adds) > partUsesMax {
		return false, nil, bad(http.StatusBadRequest, "Zu viele Anlagen auf einmal.")
	}
	userID := ""
	if u := getUser(r); u != nil {
		userID = u.ID
	}
	locked := h.assetLinkLockCheck(r)
	nameOf := func(id string) string {
		var n string
		_ = h.db.QueryRow(ctx, `SELECT name FROM infrastructure WHERE id = $1::uuid`, id).Scan(&n)
		return n
	}
	mayEdit := func(dev string) error {
		if !h.hasPermRec(r, "infrastructure.edit", "infrastructure", dev) {
			return &assetLinkError{Status: http.StatusForbidden, Msg: "Keine Berechtigung für die Anlage:", Arg: " " + nameOf(dev)}
		}
		return locked(dev)
	}

	// bestehende Zeilen: Kennung → Gerät, aus der Datenbank
	var ids []string
	for _, id := range in.Shown {
		if isUUIDString(id) {
			ids = append(ids, id)
		}
	}
	devOf := map[string]string{}
	if len(ids) > 0 {
		rs, err := h.db.Query(ctx, `SELECT id::text, from_id::text FROM asset_links
			WHERE id = ANY($1::uuid[]) AND from_kind = 'infrastructure' AND to_kind = 'spare_part'
			  AND to_id = $2::uuid AND role = 'uses_part'`, ids, partID)
		if err != nil {
			return false, nil, err
		}
		for rs.Next() {
			var id, dev string
			if err := rs.Scan(&id, &dev); err != nil {
				rs.Close()
				return false, nil, err
			}
			devOf[id] = dev
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return false, nil, err
		}
	}

	// angefasste Zeilen je Gerät: entfernte und geänderte (unveränderte brauchen weder Recht noch Sperre)
	touched := map[string][]string{}
	seenRow := map[string]bool{}
	for _, id := range in.Shown {
		if seenRow[id] {
			continue
		}
		seenRow[id] = true
		keep := inList(in.Keep, id)
		newQ, qg := in.Qty[id]
		origQ, qo := in.QtyOrig[id]
		newP, pg := in.Pos[id]
		origP, po := in.PosOrig[id]
		qtyChange := qg && !(qo && newQ == strings.TrimSpace(origQ))
		posChange := pg && !(po && newP == normLinkPos(origP))
		dev, ok := devOf[id]
		if !ok { // inzwischen anderswo entfernt (oder fremd): Entfernen ist erledigt, Ändern gilt als veraltet
			if keep && (qtyChange || posChange) {
				return false, nil, bad(http.StatusConflict, assetLinkStale)
			}
			continue
		}
		if keep && !qtyChange && !posChange {
			continue
		}
		if !h.syncMayViewAsset(r, dev) { // Anlage einer anderen Abteilung: bleibt unberührt
			continue
		}
		touched[dev] = append(touched[dev], id)
	}

	// neue Anlagen
	adds := map[string]partUsesAdd{}
	for _, a := range in.Adds {
		if isUUIDString(a.Infra) { // Anlage im Bau: Bau-Hinweis statt „nicht gefunden“
			if err := locked(a.Infra); err != nil {
				return false, nil, err
			}
		}
		if !isUUIDString(a.Infra) || !h.syncMayViewAsset(r, a.Infra) {
			return false, nil, bad(http.StatusNotFound, "Anlage nicht gefunden")
		}
		if _, dup := adds[a.Infra]; dup {
			continue
		}
		if _, err := parseLinkQty(a.Qty); err != nil {
			return false, nil, err
		}
		adds[a.Infra] = a
	}
	if len(adds) < len(in.Adds) {
		notes = append(notes, uiError("Diese Anlage ist schon eingetragen.").Error())
	}

	devSet := map[string]bool{}
	for dev := range touched {
		devSet[dev] = true
	}
	for dev := range adds {
		devSet[dev] = true
	}
	devs := make([]string, 0, len(devSet))
	for dev := range devSet {
		if err := mayEdit(dev); err != nil {
			return false, nil, err
		}
		devs = append(devs, dev)
	}
	if len(devs) == 0 {
		return false, notes, nil
	}
	sort.Strings(devs)

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return false, nil, err
	}
	defer tx.Rollback(ctx)
	for _, dev := range devs {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM infrastructure WHERE id = $1::uuid AND active AND hidden_at IS NULL FOR NO KEY UPDATE`, dev).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil, bad(http.StatusNotFound, "Anlage nicht gefunden")
		}
		if err != nil {
			return false, nil, err
		}
	}
	var one int
	err = tx.QueryRow(ctx, `SELECT 1 FROM spare_parts WHERE id = $1::uuid AND active AND hidden_at IS NULL FOR KEY SHARE`, partID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, bad(http.StatusNotFound, "Ersatzteil nicht gefunden")
	}
	if err != nil {
		return false, nil, err
	}

	// schon eingetragene Anlagen nicht noch einmal aufnehmen (Hinweis statt Fehler)
	var addIDs []string
	for dev := range adds {
		addIDs = append(addIDs, dev)
	}
	if len(addIDs) > 0 {
		rs, err := tx.Query(ctx, `SELECT from_id::text FROM asset_links
			WHERE role = 'uses_part' AND from_kind = 'infrastructure' AND to_kind = 'spare_part'
			  AND to_id = $1::uuid AND from_id = ANY($2::uuid[])`, partID, addIDs)
		if err != nil {
			return false, nil, err
		}
		dupe := false
		for rs.Next() {
			var dev string
			if err := rs.Scan(&dev); err != nil {
				rs.Close()
				return false, nil, err
			}
			delete(adds, dev)
			dupe = true
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return false, nil, err
		}
		if dupe {
			notes = append(notes, uiError("Diese Anlage ist schon eingetragen.").Error())
		}
	}

	for _, dev := range devs {
		li := assetLinkInput{
			UsesQty: map[string]string{}, UsesQtyOrig: map[string]string{},
			UsesPos: map[string]string{}, UsesPosOrig: map[string]string{},
		}
		for _, id := range touched[dev] {
			li.UsesShown = append(li.UsesShown, id)
			if inList(in.Keep, id) {
				li.UsesKeep = append(li.UsesKeep, id)
			}
			if v, ok := in.Qty[id]; ok {
				li.UsesQty[id] = v
			}
			if v, ok := in.QtyOrig[id]; ok {
				li.UsesQtyOrig[id] = v
			}
			if v, ok := in.Pos[id]; ok {
				li.UsesPos[id] = v
			}
			if v, ok := in.PosOrig[id]; ok {
				li.UsesPosOrig[id] = v
			}
		}
		if a, ok := adds[dev]; ok {
			li.UsesAdd, li.UsesAddQty, li.UsesAddPos = partID, a.Qty, a.Pos
		}
		c, n, err := h.saveAssetUses(r, tx, dev, userID, li)
		if err != nil {
			return false, nil, err
		}
		changed = changed || c
		notes = append(notes, n...)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, nil, err
	}
	return changed, notes, nil
}

// PartUsedInSaveWeb: POST /inventory/{id}/used-in – Anlagen am Ersatzteil eintragen, Menge und Einbauort
// ändern, Anlagen entfernen. Das Recht prüft die Rechte-Regel (infrastructure.edit irgendwo) und
// savePartUses je Anlage; dieselbe Prozess-Sperre wie beim Verschieben und Bearbeiten der Anlagen.
func (h *Handler) PartUsedInSaveWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	lang := h.requestLang(r)
	in := parsePartUsesForm(r)
	type result struct {
		changed bool
		notes   []string
	}
	res, err := withTreeLock(func() (result, error) {
		c, n, e := h.savePartUses(r, id, in)
		return result{c, n}, e
	})
	if err != nil {
		var le *assetLinkError
		if errors.As(err, &le) {
			err = errors.New(tr(lang, le.Msg) + le.Arg)
		}
		partRedirect(w, r, id, "usage", "", err)
		return
	}
	var parts []string
	if res.changed {
		parts = append(parts, tr(lang, "Verwendung gespeichert"))
	}
	seen := map[string]bool{}
	for _, n := range res.notes {
		if t := tr(lang, n); !seen[t] {
			seen[t] = true
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, tr(lang, "Keine Änderung"))
	}
	partRedirect(w, r, id, "usage", strings.Join(parts, " "), nil)
}

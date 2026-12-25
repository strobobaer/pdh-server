package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"pdh/internal/modules/inventory"
)

// Erweiterte Korrektur einer Zeile der Betriebsmittelausgabe (Reiter „Auswertung“): Person,
// Kostenstelle und Anlage berichtigen. Recht inventory.correct am Lagerort der Buchung (nicht das
// Sonderrecht Stornieren); die Regeln stehen in inventory.BMCorrect.

// bmFix: die gewählte Zeile mit den Auswahllisten.
type bmFix struct {
	ID, Label             string
	Person, Kst, Anlage   string
	Persons               []UserOption
	CostCenters, Anlagen  []partnerOption
	From, To, Stelle      string
	FPerson, FKst, Cancel string // Filter der Liste, zu dem es zurückgeht
}

const bmCorrectNoPerm = "Für diese Buchung fehlt am Lagerort das Recht zum Korrigieren."

// bmMayCorrect: darf die Person Zeilen an diesem Lagerort berichtigen? Terminals nie.
func (h *Handler) bmMayCorrect(r *http.Request, part, node string) bool {
	u := getUser(r)
	return u != nil && !u.IsSystemUser && h.bookAllowedAt(r, "inventory.correct", part, node)
}

// bmFixLoad: Formular zur Zeile ?fix= – nur für eine gültige Zeile aus den sichtbaren Stellen.
func (h *Handler) bmFixLoad(r *http.Request, stellen []string, id string) (*bmFix, error) {
	ctx, q := r.Context(), r.URL.Query()
	f := &bmFix{ID: id, From: q.Get("von"), To: q.Get("bis"), Stelle: q.Get("stelle"), FPerson: q.Get("person"), FKst: q.Get("kst"),
		Cancel: listURL("/bm", q, map[string]string{"fix": "", "msg": "", "err": "", "ok": ""})}
	var part, node, name, partName, kstName string
	err := h.db.QueryRow(ctx, `SELECT b.part_id::text, m.storage_node_id::text, b.person_id::text, TRIM(u.first_name || ' ' || u.last_name),
			sp.part_number || ' · ' || sp.name, COALESCE(b.cost_center_id::text, ''), COALESCE(cc.number || ' · ' || cc.name, ''),
			COALESCE(b.infrastructure_id::text, '')
		FROM bm_issues_valid b JOIN stock_movements m ON m.id = b.movement_id JOIN users u ON u.id = b.person_id
		JOIN spare_parts sp ON sp.id = b.part_id LEFT JOIN cost_centers cc ON cc.id = b.cost_center_id
		WHERE b.id = $1::uuid AND b.storage_node_id = ANY($2::uuid[])`, id, stellen).
		Scan(&part, &node, &f.Person, &name, &partName, &f.Kst, &kstName, &f.Anlage)
	if err != nil {
		return nil, err
	}
	if !h.bmMayCorrect(r, part, node) {
		return nil, errors.New(bmCorrectNoPerm)
	}
	if h.constructionSight(r).Locked(f.Anlage) {
		return nil, errors.New(msgConstructionLocked)
	}
	f.Label = partName + " – " + name
	// die jetzige Person kommt eigens dazu: sonst fiele sie bei voller Liste aus dem Formular
	rows, err := h.db.Query(ctx, `SELECT x.id::text, TRIM(x.last_name || ', ' || x.first_name) FROM (
			(SELECT id, first_name, last_name FROM users WHERE active AND NOT is_system_user ORDER BY last_name, first_name LIMIT 2000)
			UNION SELECT id, first_name, last_name FROM users WHERE id = $1::uuid) x
		ORDER BY x.last_name, x.first_name`, f.Person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u UserOption
		if err := rows.Scan(&u.ID, &u.Name); err != nil {
			return nil, err
		}
		f.Persons = append(f.Persons, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	f.CostCenters, f.Anlagen = h.bmCostCenters(ctx), h.bmAnlagen(r)
	// die jetzige Wahl muss in der Liste stehen, sonst ginge sie beim Speichern verloren
	if f.Kst != "" && !bmHasOption(f.CostCenters, f.Kst) {
		f.CostCenters = append(f.CostCenters, partnerOption{Value: f.Kst, Label: kstName})
	}
	if f.Anlage != "" && !bmHasOption(f.Anlagen, f.Anlage) {
		f.Anlagen = append(f.Anlagen, partnerOption{Value: f.Anlage, Label: tr(h.requestLang(r), "Anlage einer anderen Abteilung")})
	}
	return f, nil
}

func bmHasOption(list []partnerOption, v string) bool {
	for _, o := range list {
		if o.Value == v {
			return true
		}
	}
	return false
}

// BMCorrectWeb: POST /bm/correct – Felder id, neu_person, neu_kst, neu_anlage, reason; die übrigen
// sind der Filter der Liste.
func (h *Handler) BMCorrectWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	field := func(k string) string { return strings.ToLower(strings.TrimSpace(r.PostFormValue(k))) }
	keep := url.Values{"tab": {"auswertung"}}
	for _, k := range []string{"von", "bis", "stelle", "person", "kst"} {
		if v := field(k); v != "" {
			keep.Set(k, v)
		}
	}
	id := field("id")
	fail := func(err error) {
		if isUUIDString(id) && !errors.Is(err, inventory.ErrBMCorrectGone) {
			keep.Set("fix", id) // Formular offen lassen
		}
		bookBackTo(w, r, "/bm", keep, "", err)
	}
	user := getUser(r)
	if user == nil || h.inv == nil || h.rbac == nil || h.db == nil {
		http.Error(w, "Bitte neu anmelden.", http.StatusUnauthorized)
		return
	}
	if user.IsSystemUser {
		http.Error(w, bmCorrectNoPerm, http.StatusForbidden)
		return
	}
	c := inventory.BMCorrection{PersonID: field("neu_person"), CostCenterID: field("neu_kst"), InfraID: field("neu_anlage"),
		Reason: truncateRunes(strings.TrimSpace(r.PostFormValue("reason")), 200)}
	if !isUUIDString(id) || !isUUIDString(c.PersonID) || (c.CostCenterID != "" && !isUUIDString(c.CostCenterID)) || (c.InfraID != "" && !isUUIDString(c.InfraID)) {
		fail(errors.New("Bitte Person, Kostenstelle und Anlage aus den Listen wählen."))
		return
	}
	var oldKst, oldInfra string
	if err := h.db.QueryRow(r.Context(), `SELECT COALESCE(cost_center_id::text, ''), COALESCE(infrastructure_id::text, '')
		FROM bm_issues_valid WHERE id = $1::uuid`, id).Scan(&oldKst, &oldInfra); err != nil {
		fail(inventory.ErrBMCorrectGone)
		return
	}
	if cs := h.constructionSight(r); cs.Locked(oldInfra) || cs.Locked(c.InfraID) {
		fail(errors.New(msgConstructionLocked))
		return
	}
	// Neu gewählt wird nur, was die Person sehen darf; Unverändertes bleibt, wie es ist.
	if c.InfraID != "" && c.InfraID != oldInfra && !bmHasOption(h.bmAnlagen(r), c.InfraID) {
		fail(errors.New("Die gewählte Anlage steht Ihnen nicht zur Verfügung."))
		return
	}
	if c.CostCenterID != "" && c.CostCenterID != oldKst && !bmHasOption(h.bmCostCenters(r.Context()), c.CostCenterID) {
		fail(errors.New("Die gewählte Kostenstelle gibt es nicht oder sie ist nicht aktiv."))
		return
	}
	check := func(part, node string) error {
		ctx, cancel := context.WithTimeout(r.Context(), stocktakeCheckTimeout)
		defer cancel()
		if !h.bmMayCorrect(r.WithContext(ctx), part, node) {
			return errors.New(bmCorrectNoPerm)
		}
		return nil
	}
	if err := h.inv.BMCorrect(r.Context(), id, c, user.ID, check); err != nil {
		fail(err)
		return
	}
	componentLog("bm").Info().Str("zeile", id).Str("von", user.ID).Msg("ausgabe berichtigt")
	bookBackTo(w, r, "/bm", keep, "Buchung berichtigt.", nil)
}

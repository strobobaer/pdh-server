package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/modules/inventory"
)

// Rückgabedatum bei Betriebsmitteln (0.82.413, Entwurf 2026-12-25-rueckgabedatum): Übersicht
// „Geliehen“, Verlängern, Bruch oder Schwund und die Erinnerungen.
//
//	POST /bm/loan/extend    {movement, due}                neues Rückgabedatum
//	POST /bm/loan/loss      {movement, qty, charge, note}  Bruch/Schwund, mit oder ohne Verrechnung
//	POST /bm/loan/revoke    {id, reason}                   Ausbuchung aufheben
//	POST /bm/responsible    {node, person}                 verantwortliche Person der Ausgabestelle (bm.admin)
//
// Entscheiden dürfen: „Betriebsmittel freigeben“ (bm.approve) an der Ausgabestelle sowie die beiden
// Benachrichtigten – die verantwortliche Person der Gruppe bzw. Abteilung der leihenden Person und die
// der Ausgabestelle (sonst die Betriebsmittel-Administratoren). Über eigene Leihen entscheidet man nur
// mit bm.approve. Nie an einem Terminal.

const (
	bmKindLoan       = "loan"
	bmKindAid        = "aid"
	bmKindConsumable = "consumable"
	bmOverdueEvery   = 7 // Tage zwischen zwei Überfällig-Meldungen
)

func bmKindOf(returnable, consumable bool) string {
	switch {
	case returnable:
		return bmKindLoan
	case consumable:
		return bmKindConsumable
	}
	return bmKindAid
}

// bmKindValues prüft Art und Leihdauer aus einem Formular (returnable, consumable, loan_days; 0 = leer).
func bmKindValues(kind, days string) (returnable, consumable bool, loanDays int, err error) {
	switch kind {
	case bmKindLoan:
		returnable = true
	case bmKindConsumable:
		consumable = true
	case bmKindAid:
	default:
		return false, false, 0, errors.New("Unbekannte Art")
	}
	if days = strings.TrimSpace(days); days != "" && returnable {
		n := 0
		if _, e := fmt.Sscanf(days, "%d", &n); e != nil || fmt.Sprint(n) != days || n < 1 || n > inventory.MaxLoanDays {
			return false, false, 0, fmt.Errorf("Die Leihdauer ist eine Zahl von 1 bis %d Tagen.", inventory.MaxLoanDays)
		}
		loanDays = n
	}
	return returnable, consumable, loanDays, nil
}

// bmLoanRow: eine offene Leihe in der Übersicht.
type bmLoanRow struct {
	Movement, PersonID, Person, PartID, Number, Name, Unit, Qty, Since, Due, DueISO, Stelle, Place string
	Overdue, CanDecide                                                                             bool
}

// userIDList: erste Spalte der Abfrage als Liste von Personen-IDs.
func (h *Handler) userIDList(ctx context.Context, sql string, args ...any) ([]string, error) {
	rows, err := h.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// superiorsOf: Gruppenleitungen der Person, sonst die nächste Abteilungsleitung (ohne die Person selbst).
func (h *Handler) superiorsOf(ctx context.Context, person string) ([]string, error) {
	const active = `u.active AND NOT u.is_system_user AND NOT u.is_bot AND u.id <> $1::uuid`
	own, err := h.userIDList(ctx, `SELECT DISTINCT u.id::text FROM user_group_members m JOIN user_groups g ON g.id = m.group_id AND g.active
		JOIN users u ON u.id = g.lead_id WHERE m.user_id = $1::uuid AND `+active, person)
	if err != nil || len(own) > 0 {
		return own, err
	}
	return h.userIDList(ctx, `WITH RECURSIVE up AS (
			SELECT d.id, d.parent_id, d.manager_id, 0 AS n FROM departments d JOIN users p ON p.department_id = d.id WHERE p.id = $1::uuid
			UNION ALL
			SELECT d.id, d.parent_id, d.manager_id, up.n + 1 FROM departments d JOIN up ON d.id = up.parent_id WHERE up.n < 30)
		SELECT u.id::text FROM up JOIN users u ON u.id = up.manager_id WHERE `+active+` ORDER BY up.n LIMIT 1`, person)
}

// bmResponsibles: die verantwortlichen Personen der leihenden Person (Leitung ihrer Gruppen, sonst die
// Abteilungsleitung, notfalls der übergeordneten Abteilung) und der Ausgabestelle (eingetragene Person,
// sonst die Betriebsmittel-Administratoren). Die leihende Person selbst zählt nicht.
func (h *Handler) bmResponsibles(ctx context.Context, borrower, node string) ([]string, error) {
	const active = `u.active AND NOT u.is_system_user AND NOT u.is_bot AND u.id <> $1::uuid`
	list := func(sql string, args ...any) ([]string, error) { return h.userIDList(ctx, sql, args...) }
	own, err := h.superiorsOf(ctx, borrower)
	if err != nil {
		return nil, err
	}
	station, err := list(`SELECT u.id::text FROM storage_nodes n JOIN users u ON u.id = n.bm_responsible_id
		WHERE n.id = $2::uuid AND `+active, borrower, node)
	if err != nil {
		return nil, err
	}
	if len(station) == 0 {
		for _, id := range h.usersWithPerm(ctx, "bm.admin", borrower) {
			var role string
			if err := h.db.QueryRow(ctx, `SELECT role FROM users WHERE id = $1::uuid`, id).Scan(&role); err != nil {
				return nil, err
			}
			check, _, err := h.recordPermCheck(ctx, id, role, "storage", node)
			if err != nil {
				return nil, err
			}
			if check("bm.admin") {
				station = append(station, id)
			}
		}
	}
	return uniqueStrings(append(own, station...)), nil
}

// bmDecider merkt sich je Anfrage, wer für welche Leihen entscheiden darf.
type bmDecider struct {
	h     *Handler
	r     *http.Request
	cache map[string]bool
}

func (h *Handler) bmDecider(r *http.Request) *bmDecider {
	return &bmDecider{h: h, r: r, cache: map[string]bool{}}
}

// may: darf die angemeldete Person über eine Leihe von borrower an der Stelle node entscheiden?
func (d *bmDecider) may(borrower, node string) (bool, error) {
	u := getUser(d.r)
	if u == nil || u.ID == "" || u.IsSystemUser || d.h.bmIsTerminal(d.r) {
		return false, nil
	}
	key := borrower + "|" + node
	if v, ok := d.cache[key]; ok {
		return v, nil
	}
	ok := d.h.hasPermRec(d.r, "bm.approve", "storage", node)
	if !ok && u.ID != borrower && !d.h.adminHomeRecordBlocked(d.r.Context(), u.ID, string(u.Role), "storage", node) {
		list, err := d.h.bmResponsibles(d.r.Context(), borrower, node)
		if err != nil {
			return false, err
		}
		ok = slices.Contains(list, u.ID)
	}
	d.cache[key] = ok
	return ok, nil
}

// bmLoanRows: die offenen Leihen, die die angemeldete Person sehen darf: die eigenen, die an
// Ausgabestellen mit Recht zum Ausgeben oder Verwalten und die, über die sie entscheiden darf.
func (h *Handler) bmLoanRows(r *http.Request, f inventory.BMLoanFilter) ([]bmLoanRow, error) {
	ctx := r.Context()
	u := getUser(r)
	if u == nil || h.inv == nil {
		return nil, nil
	}
	lots, err := h.inv.BMOpenLoans(ctx, f)
	if err != nil || len(lots) == 0 {
		return nil, err
	}
	dec := h.bmDecider(r)
	see := map[string]bool{}
	seeNode := func(node string) bool {
		v, ok := see[node]
		if !ok {
			v = h.hasPermRec(r, "bm.issue", "storage", node) || h.hasPermRec(r, "bm.admin", "storage", node)
			see[node] = v
		}
		return v
	}
	var show []inventory.BMLot
	var decide []bool
	var persons, parts, nodes []string
	for _, l := range lots {
		may, err := dec.may(l.PersonID, l.NodeID)
		if err != nil {
			return nil, err
		}
		if !may && l.PersonID != u.ID && !seeNode(l.NodeID) {
			continue
		}
		show, decide = append(show, l), append(decide, may)
		persons, parts, nodes = append(persons, l.PersonID), append(parts, l.PartID), append(nodes, l.NodeID)
	}
	if len(show) == 0 {
		return nil, nil
	}
	names := map[string][3]string{}
	rows, err := h.db.Query(ctx, `SELECT id::text, TRIM(first_name || ' ' || last_name), '', '' FROM users WHERE id = ANY($1::uuid[])
		UNION ALL SELECT id::text, part_number, name, COALESCE(unit, '') FROM spare_parts WHERE id = ANY($2::uuid[])
		UNION ALL SELECT id::text, name, '', '' FROM storage_nodes WHERE id = ANY($3::uuid[])`, persons, parts, nodes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, a, b, c string
		if err := rows.Scan(&id, &a, &b, &c); err != nil {
			return nil, err
		}
		names[id] = [3]string{a, b, c}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	today := listToday().Format("2006-01-02")
	out := make([]bmLoanRow, 0, len(show))
	for i, l := range show {
		p := names[l.PartID]
		x := bmLoanRow{Movement: l.MovementID, PersonID: l.PersonID, Person: names[l.PersonID][0], PartID: l.PartID,
			Number: p[0], Name: p[1], Unit: p[2], Qty: formatQty(l.Open), Since: l.At.In(workLocation).Format("02.01.2006"),
			Stelle: names[l.NodeID][0], CanDecide: decide[i]}
		if l.DueOn != nil {
			x.Due, x.DueISO = l.DueOn.Format("02.01.2006"), l.DueOn.Format("2006-01-02")
			x.Overdue = x.DueISO < today
		}
		out = append(out, x)
	}
	return out, nil
}

// bmLossRow: eine Ausbuchung, die sich aufheben lässt.
type bmLossRow struct {
	ID, At, Person, Part, Qty, Unit, Cost, Note string
	Charged                                     bool
}

// bmLossRows: Ausbuchungen der letzten 90 Tage, über die die Person entscheiden darf.
func (h *Handler) bmLossRows(r *http.Request) ([]bmLossRow, error) {
	rows, err := h.db.Query(r.Context(), `SELECT b.id::text, b.created_at, b.person_id::text, b.storage_node_id::text,
			TRIM(u.first_name || ' ' || u.last_name), sp.part_number || ' · ' || sp.name, b.qty::float8, COALESCE(sp.unit, ''),
			b.cost::float8, COALESCE(b.loss_note, ''), b.loss_charged
		FROM bm_issues b JOIN users u ON u.id = b.person_id JOIN spare_parts sp ON sp.id = b.part_id
		WHERE b.kind = 'loss' AND b.superseded_at IS NULL AND b.created_at > NOW() - interval '90 days'
		ORDER BY b.created_at DESC LIMIT 300`)
	if err != nil {
		return nil, err
	}
	type raw struct {
		row          bmLossRow
		person, node string
	}
	var all []raw
	for rows.Next() {
		var x raw
		var at time.Time
		var qty, cost float64
		if err := rows.Scan(&x.row.ID, &at, &x.person, &x.node, &x.row.Person, &x.row.Part, &qty, &x.row.Unit, &cost, &x.row.Note, &x.row.Charged); err != nil {
			rows.Close()
			return nil, err
		}
		x.row.At, x.row.Qty, x.row.Cost = at.In(workLocation).Format("02.01.2006"), formatQty(qty), formatMoney(cost)
		all = append(all, x)
	}
	rows.Close() // die Rechte prüfen erst danach (die Abfrage belegt noch eine Verbindung)
	if err := rows.Err(); err != nil {
		return nil, err
	}
	dec := h.bmDecider(r)
	var out []bmLossRow
	for _, x := range all {
		ok, err := dec.may(x.person, x.node)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, x.row)
		}
	}
	return out, nil
}

// ── Schreibende Wege ──────────────────────────────────────────────────────────────────────────

const bmNoDecide = "Darüber dürfen nur die Verantwortlichen oder wer „Betriebsmittel freigeben“ hat entscheiden."

var errBMNoDecide = errors.New(bmNoDecide)

// bmLoanPrep: Formular lesen und die Zuständigkeit an der Zeile prüfen (query liefert Person und Stelle).
func (h *Handler) bmLoanPrep(w http.ResponseWriter, r *http.Request, query, field string) (id string, keep url.Values, ok bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	id = strings.ToLower(strings.TrimSpace(r.FormValue(field)))
	var person, node string
	may := false
	if isUUIDString(id) && h.db.QueryRow(r.Context(), query, id).Scan(&person, &node) == nil {
		var err error
		if may, err = h.bmDecider(r).may(person, node); err != nil {
			componentLog("bm").Error().Err(err).Msg("zuständigkeit der leihe prüfen")
			may = false
		}
	}
	if !may {
		http.Error(w, bmNoDecide, http.StatusForbidden)
		return
	}
	return id, url.Values{"tab": {"geliehen"}}, true
}

const bmLoanOwnerSQL = `SELECT person_id::text, storage_node_id::text FROM bm_issues WHERE movement_id = $1::uuid AND kind = 'issue' AND superseded_at IS NULL`

// BMLoanExtendWeb: POST /bm/loan/extend
func (h *Handler) BMLoanExtendWeb(w http.ResponseWriter, r *http.Request) {
	id, keep, ok := h.bmLoanPrep(w, r, bmLoanOwnerSQL, "movement")
	if !ok {
		return
	}
	lang := h.requestLang(r)
	due, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.FormValue("due")), workLocation)
	if err != nil {
		bmBack(w, r, keep, "", errors.New(tr(lang, "Bitte ein gültiges Datum wählen.")))
		return
	}
	// freier Tag: Rückfrage (die Zuständigkeit ist mit bmLoanPrep geprüft)
	// (ein Tag in der Vergangenheit wird unten ohne Rückfrage abgelehnt)
	var check duedate.HandResult
	if due.Format(dayISO) >= listToday().Format(dayISO) {
		if check, ok = h.askDay(w, r, duedate.HandInput{RefType: duedate.Loan, ID: id, Day: due}); !ok {
			return
		}
		due = check.Day
	}
	uid := getUser(r).ID
	if err := h.inv.BMExtend(r.Context(), id, due, uid, listToday(), func(ctx context.Context, tx pgx.Tx) error {
		return duedate.Remember(ctx, tx, duedate.Loan, id, check, uid)
	}); err != nil {
		bmBack(w, r, keep, "", err)
		return
	}
	componentLog("bm").Info().Str("leihe", id).Str("von", getUser(r).ID).Str("bis", due.Format("2006-01-02")).Msg("leihe verlängert")
	bmBack(w, r, keep, tr(lang, "Verlängert bis %s.", due.Format("02.01.2006")), nil)
}

// BMLoanLossWeb: POST /bm/loan/loss
func (h *Handler) BMLoanLossWeb(w http.ResponseWriter, r *http.Request) {
	id, keep, ok := h.bmLoanPrep(w, r, bmLoanOwnerSQL, "movement")
	if !ok {
		return
	}
	lang := h.requestLang(r)
	fail := func(err error) { bmBack(w, r, keep, "", err) }
	once, err := bmOnce(r)
	if err != nil {
		fail(err)
		return
	}
	qty, err := parseQty(r.FormValue("qty"))
	if err != nil || !(qty > 0) {
		fail(errors.New(tr(lang, "Bitte gültige Mengen eingeben")))
		return
	}
	charge := r.FormValue("charge")
	if charge != "0" && charge != "1" { // nie stillschweigend verrechnen oder erlassen
		fail(errors.New(tr(lang, "Bitte wählen, ob die Kosten verrechnet werden.")))
		return
	}
	cost, err := h.inv.BMLoss(r.Context(), id, qty, charge == "1", truncateRunes(r.FormValue("note"), 500), getUser(r).ID,
		pageOnceClaimTx("bm", "/bm", getUser(r).ID, once), nil)
	if err != nil {
		fail(err)
		return
	}
	componentLog("bm").Info().Str("leihe", id).Str("von", getUser(r).ID).Msg("bruch oder schwund ausgebucht")
	bmBack(w, r, keep, tr(lang, "Ausgebucht, Kosten %s €", formatMoney(cost)), nil)
}

// BMLoanRevokeWeb: POST /bm/loan/revoke – eine Ausbuchung aufheben.
func (h *Handler) BMLoanRevokeWeb(w http.ResponseWriter, r *http.Request) {
	id, keep, ok := h.bmLoanPrep(w, r, `SELECT person_id::text, storage_node_id::text FROM bm_issues WHERE id = $1::uuid AND kind = 'loss'`, "id")
	if !ok {
		return
	}
	if err := h.inv.BMLossRevoke(r.Context(), id, truncateRunes(r.FormValue("reason"), 200), getUser(r).ID, nil); err != nil {
		bmBack(w, r, keep, "", err)
		return
	}
	componentLog("bm").Info().Str("zeile", id).Str("von", getUser(r).ID).Msg("ausbuchung aufgehoben")
	bmBack(w, r, keep, tr(h.requestLang(r), "Ausbuchung aufgehoben."), nil)
}

// BMResponsibleWeb: POST /bm/responsible – verantwortliche Person einer Ausgabestelle (leer = entfernen).
func (h *Handler) BMResponsibleWeb(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe.", http.StatusBadRequest)
		return
	}
	node := strings.ToLower(strings.TrimSpace(r.FormValue("node")))
	if !isUUIDString(node) || h.bmIsTerminal(r) || !h.hasPermRec(r, "bm.admin", "storage", node) {
		http.Error(w, "Keine Berechtigung.", http.StatusForbidden)
		return
	}
	lang := h.requestLang(r)
	keep := url.Values{"tab": {"stellen"}}
	person := strings.ToLower(strings.TrimSpace(r.FormValue("person")))
	if person != "" && !isUUIDString(person) {
		bmBack(w, r, keep, "", errors.New(tr(lang, "Person nicht gefunden")))
		return
	}
	tag, err := h.db.Exec(r.Context(), `UPDATE storage_nodes SET bm_responsible_id = NULLIF($2, '')::uuid
		WHERE id = $1::uuid AND issue_point AND ($2 = '' OR EXISTS (SELECT 1 FROM users u WHERE u.id = NULLIF($2, '')::uuid AND u.active AND NOT u.is_system_user))`, node, person)
	if err == nil && tag.RowsAffected() == 0 {
		err = errors.New(tr(lang, "Person nicht gefunden"))
	}
	if err != nil {
		bmBack(w, r, keep, "", err)
		return
	}
	bmBack(w, r, keep, tr(lang, "Gespeichert."), nil)
}

// ── Erinnerungen ──────────────────────────────────────────────────────────────────────────────

// bmNotice: eine Nachricht an eine Person.
type bmNotice struct{ To, Body string }

// bmLoanNotices merkt die am Tag today fälligen Meldungen vor und liefert sie, je Person gebündelt:
// am Tag vor dem Termin an die leihende Person; überfällig ab dem ersten Tag, danach wöchentlich, an
// die Verantwortlichen.
func (h *Handler) bmLoanNotices(ctx context.Context, today time.Time) ([]bmNotice, error) {
	lots, err := h.inv.BMOpenLoans(ctx, inventory.BMLoanFilter{})
	if err != nil {
		return nil, err
	}
	t := today.Format("2006-01-02")
	tomorrow := today.AddDate(0, 0, 1).Format("2006-01-02")
	weekAgo := today.AddDate(0, 0, -bmOverdueEvery).Format("2006-01-02")
	remind, overdue := map[string][]string{}, map[string][]string{}
	var order []string
	seen := map[string]bool{}
	note := func(m map[string][]string, to, line string) {
		if !seen[to] {
			seen[to] = true
			order = append(order, to)
		}
		m[to] = append(m[to], line)
	}
	var first error
	for _, l := range lots {
		if l.DueOn == nil {
			continue
		}
		due := l.DueOn.Format("2006-01-02")
		before := due == tomorrow || (due == t && l.At.In(workLocation).Format("2006-01-02") < t)
		late := due < t && (l.OverdueOn == nil || l.OverdueOn.Format("2006-01-02") <= weekAgo)
		if !late && !(before && (l.RemindedFor == nil || !l.RemindedFor.Equal(*l.DueOn))) {
			continue
		}
		var person, part, unit string
		if err := h.db.QueryRow(ctx, `SELECT (SELECT TRIM(first_name || ' ' || last_name) FROM users WHERE id = $1::uuid),
			part_number || ' · ' || name, COALESCE(unit, '') FROM spare_parts WHERE id = $2::uuid`, l.PersonID, l.PartID).Scan(&person, &part, &unit); err != nil {
			return nil, err
		}
		line := fmt.Sprintf("%s %s %s, bis %s\n/bm?tab=geliehen&lot=%s", formatQty(l.Open), unit, part, l.DueOn.Format("02.01.2006"), l.MovementID)
		var to []string
		if late {
			if to, err = h.bmResponsibles(ctx, l.PersonID, l.NodeID); err != nil {
				if first == nil {
					first = err
				}
				continue // nächster Lauf
			}
		}
		// erst vormerken (nur ein Lauf gewinnt), dann senden
		claim := `UPDATE bm_loans SET reminded_for = due_on WHERE movement_id = $1::uuid AND due_on = $2::date AND reminded_for IS DISTINCT FROM due_on`
		args := []any{l.MovementID, due}
		if late {
			claim = `UPDATE bm_loans SET overdue_on = $3::date WHERE movement_id = $1::uuid AND due_on = $2::date AND (overdue_on IS NULL OR overdue_on <= $4::date)`
			args = append(args, t, weekAgo)
		}
		tag, err := h.db.Exec(ctx, claim, args...)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		if late {
			for _, id := range to {
				note(overdue, id, person+": "+line)
			}
		} else {
			note(remind, l.PersonID, line)
		}
	}
	var out []bmNotice
	for _, to := range order {
		if x := remind[to]; len(x) > 0 {
			out = append(out, bmNotice{to, "⌛ Bitte zurückgeben (Leihe läuft ab):\n" + strings.Join(x, "\n")})
		}
		if x := overdue[to]; len(x) > 0 {
			out = append(out, bmNotice{to, "⚠️ Überfällige Leihen – bitte verlängern oder als Bruch/Schwund ausbuchen:\n" + strings.Join(x, "\n")})
		}
	}
	return out, first
}

// runBMLoanNotices: ein Lauf; am Spiegel und in der Wartung ausgelassen (Aufrufer).
func (h *Handler) runBMLoanNotices(ctx context.Context) {
	n, err := h.bmLoanNotices(ctx, listToday())
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("erinnerungen an leihen")
	}
	for _, x := range n {
		h.systemNotify(ctx, []string{x.To}, x.Body)
	}
}

func bmKindLabel(kind string) string {
	switch kind {
	case bmKindLoan:
		return "Rückgabeartikel"
	case bmKindConsumable:
		return "Hilfsstoff"
	}
	return "Hilfsmittel"
}

// bmLoanCard: „Geliehen“ im Stamm (Teil, Person). Die Summe sehen alle, die den Datensatz sehen
// ("" = nichts offen); die Zeilen nur nach den Regeln von bmLoanRows.
func (h *Handler) bmLoanCard(r *http.Request, f inventory.BMLoanFilter) (string, []bmLoanRow) {
	if h.inv == nil {
		return "", nil
	}
	lots, err := h.inv.BMOpenLoans(r.Context(), f)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("offene leihen summieren")
		return "", nil
	}
	if len(lots) == 0 {
		return "", nil
	}
	var sum float64
	for _, l := range lots {
		sum += l.Open
	}
	rows, err := h.bmLoanRows(r, f)
	if err != nil {
		componentLog("bm").Error().Err(err).Msg("offene leihen laden")
	}
	return formatQty(sum), rows
}

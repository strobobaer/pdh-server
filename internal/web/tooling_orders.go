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

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/pkg/appsettings"
	"pdh/internal/core/assignees"
	"pdh/internal/core/duedate"
	"pdh/internal/core/tooling"
)

// Werkzeugarchiv: Schärfaufträge (intern, mit Aufgabe) und Sendungen (extern), Migration 551. Gebucht wird nur über
// internal/core/tooling. Sicht: Ein Auftrag ist sichtbar, wenn mindestens eines seiner Werkzeuge sichtbar ist; die anderen stehen
// nur als Anzahl da. Ergebnisse bucht man je Werkzeug mit tooling.sharpen; ausmustern ohne tooling.retire wird ein Vorschlag.
// Kosten zeigt das PDH nur, wer am Werkzeug schärfen oder pflegen darf (toolingCostIDs).

const toolingOrdersURL = "/werkzeuge/auftraege"

var toolingResults = map[string]string{tooling.ResOpen: "offen", tooling.ResSharpened: "Geschärft", tooling.ResBlunt: "Ungeschärft zurück",
	tooling.ResRetired: "Ausgemustert", tooling.ResUndone: "Zurückgenommen", tooling.ResCancelled: "Auftrag gelöscht"}

// toolingOrderItem: ein sichtbares Werkzeug eines Auftrags.
type toolingOrderItem struct {
	ID, Number, Name, Kind, StorageID, StoragePath string
	Result, At, By, Size, Cost, Reason, Note       string
	Last                                           string // letzter Schritt (für das Formular)
	Can, Retire                                    bool   // Ergebnis buchen, ausmustern
	Event, CostSeen                                string // gebuchtes Ergebnis und letzter Nachtrag seiner Kosten
	cost                                           float64
}

func (x toolingOrderItem) URL() string   { return toolingURL + "/" + x.ID }
func (x toolingOrderItem) Label() string { return toolingResults[x.Result] }
func (x toolingOrderItem) Open() bool    { return x.Result == tooling.ResOpen }

type toolingOrderRow struct {
	ID, Number, TaskID, TaskDue, PartnerID, Partner string
	Tracking, Note, ByID, By, Stand                 string
	External, Auto, Cancelled, TaskClosed, TaskLink bool
	SentAt                                          time.Time
	ExpectedOn                                      *time.Time
	Items                                           []toolingOrderItem // sichtbare
	Others, OthersOpen                              int                // nicht sichtbare
	People                                          string
	Minutes                                         int // gebuchte Zeit der Aufgabe
	ids                                             []string // alle Werkzeuge ohne zurückgenommene, auch nicht sichtbare
}

func (o toolingOrderRow) URL() string  { return toolingOrdersURL + "/" + o.ID }
func (o toolingOrderRow) Sent() string { return toolingAt(&o.SentAt) }

// Total: Werkzeuge ohne zurückgenommene.
func (o toolingOrderRow) Total() int {
	n := o.Others
	for _, x := range o.Items {
		if x.Result != tooling.ResUndone {
			n++
		}
	}
	return n
}

func (o toolingOrderRow) Open() int {
	n := o.OthersOpen
	for _, x := range o.Items {
		if x.Open() {
			n++
		}
	}
	return n
}

func (o toolingOrderRow) Expected() string { return deDay(o.ExpectedOn) }

// Overdue: noch außer Haus, obwohl die erwartete Rückkehr vorbei ist.
func (o toolingOrderRow) Overdue() bool {
	return o.External && !o.Cancelled && o.ExpectedOn != nil && o.Open() > 0 && o.ExpectedOn.Format(dayISO) < listToday().Format(dayISO)
}

// Missing: Die Aufgabe ist geschlossen, aber nicht jedes Werkzeug hat ein Ergebnis.
func (o toolingOrderRow) Missing() bool {
	return !o.External && !o.Cancelled && o.TaskClosed && o.Open() > 0
}

// Kinds: „3 × Sägeband, 2 × Fräser“ aus den sichtbaren Werkzeugen.
func (o toolingOrderRow) Kinds() string {
	var list []string
	for _, x := range o.Items {
		if x.Result != tooling.ResUndone {
			list = append(list, x.Kind)
		}
	}
	return toolingKindCount(list)
}

func (o toolingOrderRow) Cost() string {
	sum, any := 0.0, false
	for _, x := range o.Items {
		sum, any = sum+x.cost, any || x.Cost != ""
	}
	if !any {
		return ""
	}
	return toolingMoney(sum)
}

func toolingMoney(v float64) string { return strings.ReplaceAll(fmt.Sprintf("%.2f", v), ".", ",") }

func deDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("02.01.2006")
}

func toolingKindCount(kinds []string) string {
	var names []string
	n := map[string]int{}
	for _, k := range kinds {
		if n[k]++; n[k] == 1 {
			names = append(names, k)
		}
	}
	for i, k := range names {
		names[i] = fmt.Sprintf("%d × %s", n[k], k)
	}
	return strings.Join(names, ", ")
}

// toolingCostSQL: Bedingung über i – Werkzeuge, deren Kosten die Person sehen darf ("" = keine). Ein eigenes Kostenrecht gibt es nicht:
// Es zählen Schärfen und Bearbeiten, zusammen mit der Sicht auf das Werkzeug.
func (h *Handler) toolingCostSQL(r *http.Request, args []any) (string, []any, error) {
	var cond []string
	sight, err := h.toolingSight(r)
	if err != nil || sight.None() {
		return "", args, err
	}
	for _, perm := range []string{permToolingSharpen, permToolingEdit} {
		s, err := h.stockScopeFor(r, perm)
		if err != nil {
			return "", args, err
		}
		if !s.None() {
			args = append(args, s.Arg())
			cond = append(cond, toolingVisibleSQL("i", len(args)))
		}
	}
	if len(cond) == 0 {
		return "", args, nil
	}
	args = append(args, sight.Arg())
	return `(` + strings.Join(cond, " OR ") + `) AND ` + toolingVisibleSQL("i", len(args)), args, nil
}

// toolingCostIDs: die Werkzeuge unter ids, deren Kosten die Person sehen darf.
func (h *Handler) toolingCostIDs(r *http.Request, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 || h.db == nil {
		return out, nil
	}
	cond, args, err := h.toolingCostSQL(r, []any{ids})
	if err != nil || cond == "" {
		return out, err
	}
	rows, err := h.db.Query(r.Context(), `SELECT i.id::text FROM tooling_items i WHERE i.id = ANY($1::uuid[]) AND `+cond, args...)
	if err != nil {
		return out, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, id := range list {
		out[id] = true
	}
	return out, err
}

// toolingOrders: sichtbare Aufträge, die neuesten zuerst; cond über o mit Platzhaltern ab $2. limit 0 = alle.
func (h *Handler) toolingOrders(r *http.Request, sight stockScope, places toolingPlaces, limit int, cond string, args ...any) ([]toolingOrderRow, error) {
	if h.db == nil || sight.None() {
		return nil, nil
	}
	lim := ""
	if limit > 0 {
		lim = fmt.Sprintf(" LIMIT %d", limit)
	}
	see := toolingVisibleSQL("i", 1)
	rows, err := h.db.Query(r.Context(), `SELECT o.id::text, o.number, COALESCE(o.task_id::text, ''), COALESCE(to_char(t.due_date, 'DD.MM.YYYY'), ''),
			COALESCE(o.partner_id::text, ''), COALESCE(bp.name, ''), o.tracking_no, o.note, COALESCE(o.created_by::text, ''), COALESCE(TRIM(cu.first_name || ' ' || cu.last_name), ''),
			to_char(o.updated_at AT TIME ZONE 'UTC', 'YYYYMMDDHH24MISSUS'), o.external, o.auto, o.cancelled_at IS NOT NULL,
			COALESCE(t.status::text IN ('resolved', 'closed') OR t.archived_at IS NOT NULL, false), o.sent_at, o.expected_on,
			`+see+`, i.id::text, i.number, i.name, k.name, COALESCE(i.storage_node_id::text, ''), x.result, e.happened_at,
			COALESCE(TRIM(eu.first_name || ' ' || eu.last_name), ''), e.size::float8, e.cost::float8, COALESCE(rs.name, ''), COALESCE(e.note, ''),
			COALESCE(e.id::text, ''), COALESCE((SELECT c.id::text FROM tooling_events c WHERE c.cost_for = e.id ORDER BY c.seq DESC LIMIT 1), '')
		FROM tooling_orders o JOIN tooling_order_items x ON x.order_id = o.id JOIN tooling_items i ON i.id = x.item_id JOIN tooling_kinds k ON k.id = i.kind_id
		LEFT JOIN tasks t ON t.id = o.task_id LEFT JOIN business_partners bp ON bp.id = o.partner_id LEFT JOIN users cu ON cu.id = o.created_by
		LEFT JOIN tooling_events e ON e.id = x.end_event_id LEFT JOIN users eu ON eu.id = e.recorded_by LEFT JOIN tooling_reasons rs ON rs.id = e.reason_id
		WHERE o.id IN (SELECT o.id FROM tooling_orders o WHERE (`+cond+`) AND EXISTS (SELECT 1 FROM tooling_order_items ox JOIN tooling_items i ON i.id = ox.item_id
			WHERE ox.order_id = o.id AND `+see+`) ORDER BY o.created_at DESC, o.id DESC`+lim+`)
		ORDER BY o.created_at DESC, o.id DESC, k.sort, lower(i.name), i.number`, append([]any{sight.Arg()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []toolingOrderRow
	var ids []string
	for rows.Next() {
		var o toolingOrderRow
		var x toolingOrderItem
		var seen bool
		var at *time.Time
		var size, cost *float64
		if err := rows.Scan(&o.ID, &o.Number, &o.TaskID, &o.TaskDue, &o.PartnerID, &o.Partner, &o.Tracking, &o.Note, &o.ByID, &o.By, &o.Stand,
			&o.External, &o.Auto, &o.Cancelled, &o.TaskClosed, &o.SentAt, &o.ExpectedOn, &seen, &x.ID, &x.Number, &x.Name, &x.Kind, &x.StorageID, &x.Result, &at,
			&x.By, &size, &cost, &x.Reason, &x.Note, &x.Event, &x.CostSeen); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != o.ID {
			out = append(out, o)
		}
		last := &out[len(out)-1]
		if x.Result != tooling.ResUndone {
			last.ids = append(last.ids, x.ID)
		}
		if !seen {
			if x.Result != tooling.ResUndone {
				last.Others++
			}
			if x.Open() {
				last.OthersOpen++
			}
			continue
		}
		x.At, x.Size = toolingAt(at), toolingNum(size)
		if cost != nil {
			x.cost, x.Cost = *cost, toolingMoney(*cost)
		}
		x.StoragePath = stockNodePath(places.lang, x.StorageID, places.storagePath, places.storageHidden)
		last.Items = append(last.Items, x)
		ids = append(ids, x.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	costs, err := h.toolingCostIDs(r, ids)
	for i := range out {
		for j := range out[i].Items {
			if x := &out[i].Items[j]; !costs[x.ID] {
				x.Cost, x.cost = "", 0
			}
		}
	}
	return out, err
}

// toolingOrderTasks ergänzt Verweis, Zuständige und gebuchte Zeit der Aufgaben. Die Summe sieht jeder, der den Auftrag sieht; Personen
// und Verweis nur, wer die Aufgabe sehen darf.
func (h *Handler) toolingOrderTasks(r *http.Request, list []toolingOrderRow) error {
	var all, mine []string
	for i := range list {
		if o := &list[i]; o.TaskID != "" {
			all = append(all, o.TaskID)
			if o.TaskLink = h.canViewRec(r, "task", o.TaskID); o.TaskLink {
				mine = append(mine, o.TaskID)
			} else {
				o.TaskDue = ""
			}
		}
	}
	if len(all) == 0 {
		return nil
	}
	people, err := assignees.Load(r.Context(), h.db, assignees.Task, mine)
	if err != nil {
		return err
	}
	rows, err := h.db.Query(r.Context(), `SELECT ref_id::text, SUM(duration_min)::int FROM time_entries
		WHERE ref_type::text = 'task' AND ref_id = ANY($1::uuid[]) AND ended_at IS NOT NULL AND NOT pending GROUP BY ref_id`, all)
	if err != nil {
		return err
	}
	defer rows.Close()
	minutes := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		minutes[id] = n
	}
	for i := range list {
		list[i].People, list[i].Minutes = assigneeNames(people[list[i].TaskID]), minutes[list[i].TaskID]
	}
	return rows.Err()
}

// toolingReturnItems: Zeilen für /faelligkeiten.
func (h *Handler) toolingReturnItems(r *http.Request, ids []string) (map[string]dueItem, error) {
	out := map[string]dueItem{}
	if !h.hasPerm(r, permToolingView) {
		return out, nil
	}
	sight, err := h.toolingSight(r)
	if err != nil {
		return out, err
	}
	list, err := h.toolingOrders(r, sight, toolingPlaces{lang: h.requestLang(r)}, 0, `o.id = ANY($2::uuid[])`, ids)
	for _, o := range list {
		out[o.ID] = dueItem{Title: joinSub(o.Number, o.Partner), URL: o.URL(), CanEdit: h.toolingOrderAll(r, o)}
	}
	return out, err
}

// toolingOrderAll: Darf die Person an jedem Werkzeug des Auftrags schärfen?
func (h *Handler) toolingOrderAll(r *http.Request, o toolingOrderRow) bool {
	return o.Others == 0 && !slices.ContainsFunc(o.Items, func(x toolingOrderItem) bool {
		return x.Result != tooling.ResUndone && !h.toolingCan(r, permToolingSharpen, x.ID)
	})
}

// toolingTabShipments: Sendungen an diesen Schärfdienst (Reiter „Werkzeuge“ am Partner).
func (h *Handler) toolingTabShipments(r *http.Request, d *toolingTabData, partner string) {
	if !d.Show {
		return
	}
	sight, err := h.toolingSight(r)
	if err == nil {
		d.Orders, err = h.toolingOrders(r, sight, toolingPlaces{lang: h.requestLang(r)}, toolingOrdersDone, `o.partner_id = $2::uuid`, partner)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("sendungen zum partner laden")
		d.Err = tr(h.requestLang(r), "Die Aufträge konnten gerade nicht geladen werden.")
	}
}

// share: Anteil eines Werkzeugs an der Zeit der Aufgabe. Übrige Minuten bekommen die ersten nach Kennung – so ergeben die Anteile
// zusammen immer die ganze Zeit, gleich wer sie ansieht.
func (o toolingOrderRow) share(id string) int {
	ids := slices.Sorted(slices.Values(o.ids))
	i := slices.Index(ids, id)
	if i < 0 {
		return 0
	}
	n := o.Minutes / len(ids)
	if i < o.Minutes%len(ids) {
		n++
	}
	return n
}

// toolingBooking: ein Auftrag aus der Sicht eines Werkzeugs (Reiter „Buchungen“). Die Zeit der Aufgabe zählt zu gleichen Teilen.
type toolingBooking struct {
	toolingOrderRow
	Item  toolingOrderItem
	Share int // Minuten
}

// ShareText: Bekommt nicht jedes Werkzeug eine ganze Minute, steht bei allen „unter 1 min“ – sonst hätte eines alles und das andere nichts.
func (b toolingBooking) ShareText() string {
	if b.small() {
		return entryDurationText(0)
	}
	return minutesOrNone(b.Share)
}

func (b toolingBooking) small() bool { return b.Minutes > 0 && b.Minutes < len(b.ids) }

// toolingShareSum: Anteil eines Werkzeugs an allen seinen Aufträgen. Anteile unter einer Minute zählen genau, das Ergebnis wird abgerundet.
func toolingShareSum(list []toolingBooking) string {
	whole, rest := 0, 0.0
	for _, b := range list {
		if b.small() {
			rest += float64(b.Minutes) / float64(len(b.ids))
		} else {
			whole += b.Share
		}
	}
	if whole += int(rest + 1e-9); whole == 0 && rest > 0 {
		return entryDurationText(0)
	}
	return minutesOrNone(whole)
}

func (o toolingOrderRow) Time() string { return minutesOrNone(o.Minutes) }

func minutesOrNone(n int) string {
	if n == 0 {
		return ""
	}
	return durationText(n)
}

// toolingBookings: Aufträge und Sendungen eines Werkzeugs, das Neueste zuerst.
func (h *Handler) toolingBookings(r *http.Request, places toolingPlaces, id string) ([]toolingBooking, error) {
	sight, err := h.toolingSight(r)
	if err != nil {
		return nil, err
	}
	list, err := h.toolingOrders(r, sight, places, 0, `o.id IN (SELECT order_id FROM tooling_order_items WHERE item_id = $2::uuid AND result <> 'undone')`, id)
	if err == nil {
		err = h.toolingOrderTasks(r, list)
	}
	var out []toolingBooking
	for _, o := range list {
		b := toolingBooking{toolingOrderRow: o}
		for _, x := range o.Items {
			if x.ID == id {
				b.Item = x
			}
		}
		b.Share = o.share(id)
		out = append(out, b)
	}
	return out, err
}

// ── Anlegen: Schärfauftrag und Versand ──

// toolingServices: wählbare Schärfdienste.
func (h *Handler) toolingServices(ctx context.Context) []partnerOption {
	return h.simpleOptions(ctx, `SELECT id::text, name || CASE WHEN approval_status = 'blocked' THEN ' (gesperrt)' ELSE '' END
		FROM business_partners WHERE is_sharpening_service AND active ORDER BY lower(name), id`)
}

// toolingTask: die Aufgabe eines Schärfauftrags.
type toolingTask struct {
	Number, OrderID, Kinds string
	Infra, Group           string
	People                 []string
	Due                    string // JJJJ-MM-TT
	Hand                   *duedate.HandResult
	By                     string
}

// toolingOrderTask legt die Aufgabe an. Titel und Text nennen weder Werkzeug noch Anlage: Eine Aufgabe sehen auch andere.
func toolingOrderTask(ctx context.Context, tx pgx.Tx, t toolingTask) (id string, change assignees.Change, err error) {
	title := []rune("Schärfauftrag " + t.Number)
	if t.Kinds != "" {
		title = append(title, []rune(": "+t.Kinds)...)
	}
	text := "Die Werkzeuge stehen im Schärfauftrag " + t.Number + " (Werkzeuge → Schärfen).\nBeim Abschließen fragt das PDH je Werkzeug nach dem Ergebnis."
	if err = tx.QueryRow(ctx, `INSERT INTO tasks (title, description, priority, status, assigned_group_id, due_date, infrastructure_id, created_by)
		VALUES ($1, $2, 'medium', 'open', NULLIF($3, '')::uuid, NULLIF($4, '')::date, NULLIF($5, '')::uuid, $6::uuid) RETURNING id::text`,
		string(title[:min(len(title), 200)]), text, t.Group, t.Due, t.Infra, t.By).Scan(&id); err != nil {
		return "", change, err
	}
	if change, err = assignees.Set(ctx, tx, assignees.Task, id, t.People, t.By); err != nil {
		return "", change, err
	}
	if t.Hand != nil {
		if err = duedate.Remember(ctx, tx, duedate.Task, id, *t.Hand, t.By); err != nil {
			return "", change, err
		}
	} else {
		duedate.Apply(ctx, tx, duedate.Task, id, true)
	}
	return id, change, tooling.SetOrderTask(ctx, tx, t.OrderID, id)
}

func (h *Handler) toolingDefaultDue(ctx context.Context, now time.Time) string {
	days := appsettings.GetInt(ctx, h.db, appsettings.KeyDefaultDueDaysTask, appsettings.DefaultDueDaysFallback)
	return now.In(workLocation).AddDate(0, 0, days).Format(dayISO)
}

// toolingCommonInfra: der gemeinsame letzte Einsatzort der Werkzeuge – nur wenn alle gleich sind und die Person ihn sieht. Anlagen im Bau
// bleiben weg: Dort dürfte die Aufgabe nicht jedem zugewiesen werden.
func (h *Handler) toolingCommonInfra(r *http.Request, ids []string) (string, error) {
	var infra string
	err := h.db.QueryRow(r.Context(), `SELECT CASE WHEN COUNT(DISTINCT COALESCE(last_infrastructure_id::text, '')) = 1 THEN COALESCE(MIN(last_infrastructure_id::text), '') ELSE '' END
		FROM tooling_items WHERE id = ANY($1::uuid[])`, ids).Scan(&infra)
	if err != nil || infra == "" || !h.toolingAtInfra(r, permToolingView, infra) {
		return "", err
	}
	snap, err := h.constructionSnap(r.Context())
	if err != nil {
		return "", err
	}
	if snap != nil {
		if _, building := snap.Infra[strings.ToLower(infra)]; building {
			return "", nil
		}
	}
	return infra, nil
}

// toolingOrderWeb: Schärfauftrag (aktion=auftrag) oder Versand (aktion=versand) für die angekreuzten Werkzeuge. Aufruf nur aus
// ToolingSharpenWeb; list, at und note sind geprüft.
func (h *Handler) toolingOrderWeb(w http.ResponseWriter, r *http.Request, items []tooling.OrderItem, at time.Time, note string) {
	lang, ctx, uid, f := h.requestLang(r), r.Context(), getUser(r).ID, r.PostForm
	in := tooling.OrderInput{Items: items, External: f.Get("aktion") == "versand", At: at, Note: note, By: uid}
	ids := make([]string, len(items))
	for i, x := range items {
		ids[i] = x.ID
	}
	fail := func(err error) { h.toolingSharpenFail(w, r, err) }
	allowed := func() error { return h.toolingSharpenAllowed(r, ids) }
	if err := allowed(); err != nil {
		fail(err)
		return
	}
	var task toolingTask
	var hand duedate.HandResult
	if in.External {
		in.PartnerID, in.Tracking = strings.TrimSpace(f.Get("service_id")), strings.TrimSpace(f.Get("tracking_no"))
		switch {
		case !bareUUIDRe.MatchString(in.PartnerID):
			fail(inField("service_id", errors.New("Bitte den Schärfdienst wählen.")))
			return
		case len([]rune(in.Tracking)) > 120:
			fail(inField("tracking_no", errors.New("Ein Text ist zu lang.")))
			return
		}
		if v := strings.TrimSpace(f.Get("expected_on")); v != "" {
			day, res, ok := h.askISO(w, r, duedate.HandInput{RefType: duedate.ToolingReturn, People: []string{uid}}, v)
			if !ok {
				return
			}
			t, err := parseISODate(day)
			if err != nil {
				fail(inField("expected_on", errors.New("Das Datum der erwarteten Rückkehr ist ungültig.")))
				return
			}
			in.ExpectedOn, hand = t, res
		}
	} else {
		var err error
		if task.People, err = assignees.Check(ctx, h.db, f["assignees"]); err != nil {
			fail(err)
			return
		}
		if task.Group = strings.TrimSpace(f.Get("assigned_group_id")); task.Group != "" && !bareUUIDRe.MatchString(task.Group) {
			fail(errors.New("Ungültige Auswahl."))
			return
		}
		if task.Infra, err = h.toolingCommonInfra(r, ids); err != nil {
			fail(err)
			return
		}
		task.By, task.Due = uid, strings.TrimSpace(f.Get("due_date"))
		if task.Due == "" {
			task.Due = h.toolingDefaultDue(ctx, time.Now())
		} else {
			if _, err := parseISODate(task.Due); err != nil {
				fail(inField("due_date", errors.New("Das Fälligkeitsdatum ist ungültig.")))
				return
			}
			day, res, ok := h.askISO(w, r, duedate.HandInput{RefType: duedate.Task, People: task.People}, task.Due)
			if !ok {
				return
			}
			task.Due, task.Hand = day, &res
		}
	}
	var order, number, taskID string
	var change assignees.Change
	basis := toolingBasis{items: ids}
	if task.Infra != "" {
		basis.infras = []string{task.Infra}
	}
	err := h.toolingBook(ctx, toolingOnce("tooling-order", toolingSharpenURL, uid, f.Get("once")), basis, allowed, func(tx pgx.Tx) error {
		if in.External {
			var ok bool
			if err := tx.QueryRow(ctx, `SELECT is_sharpening_service AND active FROM business_partners WHERE id = $1::uuid FOR SHARE`, in.PartnerID).Scan(&ok); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if !ok {
				return inField("service_id", errors.New("Diese Firma ist nicht als Schärfdienst gekennzeichnet."))
			}
		}
		var err error
		if order, number, err = tooling.CreateOrder(ctx, tx, in); err != nil {
			return err
		}
		if in.External {
			if in.ExpectedOn != nil {
				return duedate.Remember(ctx, tx, duedate.ToolingReturn, order, hand, uid)
			}
			return nil
		}
		task.OrderID, task.Number = order, number
		if task.Kinds, err = toolingKindsOf(ctx, tx, ids); err != nil {
			return err
		}
		taskID, change, err = toolingOrderTask(ctx, tx, task)
		return err
	})
	if errors.Is(err, errBookDone) {
		http.Redirect(w, r, toolingSharpenURL+"?tab="+map[bool]string{false: "intern", true: "extern"}[in.External]+"&msg="+url.QueryEscape(toolingErr(lang, err)), http.StatusSeeOther)
		return
	}
	if err != nil {
		fail(err)
		return
	}
	msg := "Schärfauftrag angelegt."
	if in.External {
		msg = "Versand gebucht. Die Werkzeuge sind außer Haus."
	} else {
		assignees.Notify(ctx, assignees.Task, taskID, change, uid)
	}
	msg = tr(lang, msg)
	if h.toolingSomeBlind(ctx, task.People, ids) {
		msg += " " + tr(lang, "Hinweis: Mindestens eine zuständige Person sieht nicht alle Werkzeuge dieses Auftrags.")
	}
	http.Redirect(w, r, toolingOrdersURL+"/"+order+"?msg="+url.QueryEscape(msg), http.StatusSeeOther)
}

// toolingSomeBlind: Sieht eine dieser Personen nicht alle Werkzeuge? Nur für den Hinweis; ein Fehler steht im Protokoll.
func (h *Handler) toolingSomeBlind(ctx context.Context, people, ids []string) bool {
	for _, uid := range people {
		r, ok := h.toolingAsUser(ctx, uid)
		if !ok {
			continue
		}
		sight, err := h.toolingSight(r)
		n := 0
		if err == nil && !sight.None() {
			err = h.db.QueryRow(ctx, `SELECT COUNT(*) FROM tooling_items i WHERE i.id = ANY($2::uuid[]) AND `+toolingVisibleSQL("i", 1), sight.Arg(), ids).Scan(&n)
		}
		if err != nil {
			componentLog("werkzeuge").Warn().Err(err).Msg("sicht der zuständigen prüfen")
			continue
		}
		if n < len(ids) {
			return true
		}
	}
	return false
}

// toolingKindsOf: „3 × Sägeband, 2 × Fräser“ für den Titel der Aufgabe. Leer, wenn die Werkzeuge zu verschiedenen Abteilungen gehören:
// Den Titel lesen auch Leute, die nur einen Teil davon sehen dürfen.
func toolingKindsOf(ctx context.Context, q tooling.Querier, ids []string) (string, error) {
	var depts int
	if err := q.QueryRow(ctx, `SELECT COUNT(DISTINCT COALESCE((SELECT string_agg(d.department_id::text, ',' ORDER BY d.department_id) FROM tooling_department d WHERE d.item_id = i.id), ''))
		FROM tooling_items i WHERE i.id = ANY($1::uuid[])`, ids).Scan(&depts); err != nil || depts > 1 {
		return "", err
	}
	rows, err := q.Query(ctx, `SELECT k.name FROM tooling_items i JOIN tooling_kinds k ON k.id = i.kind_id WHERE i.id = ANY($1::uuid[]) ORDER BY k.sort, lower(k.name), k.id`, ids)
	if err != nil {
		return "", err
	}
	list, err := pgx.CollectRows(rows, pgx.RowTo[string])
	return toolingKindCount(list), err
}

// ── Auftrag: ansehen, Ergebnis, Angaben ändern ──

type toolingOrderData struct {
	BaseData
	O             toolingOrderRow
	F             url.Values // Ergebnis buchen: Eingaben nach einem Fehler
	E             url.Values // Angaben der Sendung: gespeicherte Werte oder die Eingaben nach einem Fehler
	EditOpen      bool
	CanBook       bool // mindestens ein offenes Werkzeug mit Recht
	CanEdit       bool // Angaben der Sendung ändern
	CanPrint      bool
	CanDirectory  bool
	Reasons       []partnerOption
	CanAddReason  bool
	Storages      []partnerOption
	Now, Once     string
	CostStamp     string // Kostenstand beim Anzeigen, siehe tooling.CostStamp
	CanSeeCosts   bool
	CostsPartial  bool // nicht alle Werkzeuge sichtbar oder nicht von allen die Kosten
	Costs         *toolingCostForm // Kosten nachtragen
	Msg, Err      string
}

// toolingOrderFor: der Auftrag, wie ihn die Person sieht; nil = nicht sichtbar oder nicht da.
func (h *Handler) toolingOrderFor(r *http.Request, id string) (*toolingOrderRow, toolingPlaces, error) {
	places := toolingPlaces{lang: h.requestLang(r)}
	if h.db == nil || !bareUUIDRe.MatchString(id) || !h.hasPerm(r, permToolingView) {
		return nil, places, nil
	}
	sight, err := h.toolingSight(r)
	if err != nil {
		return nil, places, err
	}
	places.storages, places.storagePath, places.storageHidden = h.stockVisiblePaths(r.Context(), sight)
	list, err := h.toolingOrders(r, sight, places, 1, `o.id = $2::uuid`, id)
	if err != nil || len(list) == 0 {
		return nil, places, err
	}
	return &list[0], places, nil
}

// toolingTaskOrder: der Schärfauftrag zu einer Aufgabe, falls die Person ihn sehen darf – für den Verweis auf der Aufgabenseite.
func (h *Handler) toolingTaskOrder(r *http.Request, task string) *toolingOrderRow {
	if h.db == nil || !h.hasPerm(r, permToolingView) {
		return nil
	}
	var id string
	if err := h.db.QueryRow(r.Context(), `SELECT id::text FROM tooling_orders WHERE task_id = $1::uuid`, task).Scan(&id); err != nil {
		return nil // die meisten Aufgaben haben keinen; der Verweis ist nur eine Abkürzung
	}
	o, _, err := h.toolingOrderFor(r, id)
	if err != nil {
		return nil
	}
	return o
}

// ToolingOrderPage: GET /werkzeuge/auftraege/{id}.
func (h *Handler) ToolingOrderPage(w http.ResponseWriter, r *http.Request) {
	if !h.hasPerm(r, permToolingView) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	h.toolingOrderRender(w, r, nil, nil, nil, http.StatusOK)
}

// toolingOrderRender: form = Eingaben „Ergebnis buchen“, edit = „Angaben der Sendung“ nach einem Fehler.
func (h *Handler) toolingOrderRender(w http.ResponseWriter, r *http.Request, form, edit url.Values, bad error, status int) {
	lang, ctx, id := h.requestLang(r), r.Context(), chi.URLParam(r, "id")
	stamp := form.Get("kostenstand")
	var stampErr error
	if stamp == "" && h.db != nil && bareUUIDRe.MatchString(id) { // vor den Beträgen lesen: Der Stand ist nie neuer als der Hinweis
		stamp, stampErr = tooling.CostStamp(ctx, h.db, id)
	}
	o, places, err := h.toolingOrderFor(r, id)
	if err == nil && o == nil {
		http.Error(w, tr(lang, "Diesen Auftrag gibt es nicht."), http.StatusNotFound)
		return
	}
	if err == nil {
		err = stampErr
	}
	if err == nil {
		one := []toolingOrderRow{*o}
		err = h.toolingOrderTasks(r, one)
		o = &one[0]
	}
	var open []toolingItem
	if err == nil {
		for _, x := range o.Items {
			open = append(open, toolingItem{ID: x.ID})
		}
	}
	last := map[string]string{}
	if err == nil {
		last, err = h.toolingLastSteps(ctx, open)
	}
	if err != nil {
		componentLog("werkzeuge").Error().Err(err).Msg("schärfauftrag laden")
		http.Error(w, tr(lang, "Der Auftrag konnte gerade nicht geladen werden."), http.StatusInternalServerError)
		return
	}
	title := tr(lang, "Schärfauftrag")
	if o.External {
		title = tr(lang, "Sendung")
	}
	q := r.URL.Query()
	d := toolingOrderData{BaseData: h.baseData(r, "tooling-sharpen", title+" "+o.Number, tr(lang, "Werkzeuge")), O: *o, F: form, Msg: q.Get("msg"),
		Now: toolingNow(), Once: newBookOnce(), CostStamp: stamp, Storages: h.toolingSharpenStorages(r, places.storages), CanAddReason: h.toolingKindEverywhere(r)}
	if d.F == nil {
		d.F = url.Values{}
	}
	if d.Err = q.Get("fehler"); bad != nil {
		d.Err, d.ErrField = toolingErr(lang, bad), errField(bad)
	}
	for i := range d.O.Items {
		x := &d.O.Items[i]
		if x.Last = last[x.ID]; x.Open() && !o.Cancelled {
			if x.Can = h.toolingCan(r, permToolingSharpen, x.ID); x.Can {
				d.CanBook, x.Retire = true, h.toolingCan(r, permToolingRetire, x.ID)
			}
		}
	}
	if costs, err := h.toolingCostIDs(r, toolingOrderIDs(*o)); err == nil {
		d.CanSeeCosts, d.CostsPartial = len(costs) > 0, len(costs) < o.Total()
	}
	if d.Costs = toolingCostFormFor(r, o.URL()+"/kosten", true, h.toolingOrderCostRows(r, *o)); d.Costs != nil {
		d.Costs.Whole, d.Costs.Away = h.toolingCostWhole(r, *o), o.Open()
	}
	d.CanEdit = o.External && !o.Cancelled && h.toolingOrderAll(r, *o)
	d.CanPrint = o.External && !o.Cancelled && o.Others == 0 && o.Total() > 0 && h.formsAny(r, permFormsPrint)
	d.CanDirectory = h.canViewPartners(r)
	if d.E, d.EditOpen = edit, edit != nil; edit == nil {
		d.E = url.Values{"stand": {o.Stand}, "expected_on": {dayText(o.ExpectedOn)}, "tracking_no": {o.Tracking}, "note": {o.Note}}
	}
	d.Reasons = toolingReasonOptions(h, ctx, "retire")
	band, _ := h.toolingBand(r, &d.BaseData)
	attachAreaBand(&d.BaseData, "tooling", tplDetail, areaStd{None: true}, append(h.toolingOrderBand(&d), band)...)
	h.toolingRenderStatus(w, status, "tooling_order", d)
}

// toolingOrderBand: Tasten zu diesem Auftrag.
func (h *Handler) toolingOrderBand(d *toolingOrderData) []ribbonGroup {
	l := func(s string) string { return tr(d.Lang, s) }
	var items []ribbonItem
	if d.O.TaskLink {
		items = append(items, ribbonItem{Key: "tl-task", Label: l("Aufgabe öffnen"), Icon: recordIcon("task"), Href: "/tasks/" + d.O.TaskID, Primary: true})
	}
	if d.O.External {
		it := ribbonItem{Key: "tl-note", Label: l("Lieferschein"), Icon: "ti-file-text", Href: d.O.URL() + "/lieferschein"}
		switch {
		case d.CanPrint:
		case d.O.Others > 0:
			it = areaGate(d.Lang, it, workAct{Why: l("Nicht alle Werkzeuge dieser Sendung sind für dich sichtbar.")})
		default:
			it = areaGate(d.Lang, it, workAct{Why: l("Dir fehlt das Recht „Formulare drucken“.")})
		}
		items = append(items, it)
	}
	if d.Costs != nil {
		items = append(items, ribbonItem{Key: "tl-cost", Label: l("Kosten nachtragen"), Icon: "ti-receipt", Href: d.O.URL() + "?kosten#kosten"})
	}
	if len(items) == 0 {
		return nil
	}
	return []ribbonGroup{{Label: l("Auftrag"), Items: items}}
}

// toolingOrderIDs: die sichtbaren Werkzeuge des Auftrags; zurückgenommene gehören nicht mehr dazu.
func toolingOrderIDs(o toolingOrderRow) []string {
	ids := make([]string, 0, len(o.Items))
	for _, x := range o.Items {
		if x.Result != tooling.ResUndone {
			ids = append(ids, x.ID)
		}
	}
	return ids
}

// toolingResultForm liest die Ergebnisse je Werkzeug (erg_<Kennung>). Ohne Auswahl bleibt ein Werkzeug offen.
func toolingResultForm(o toolingOrderRow, f url.Values) ([]tooling.ResultInput, error) {
	node := strings.TrimSpace(f.Get("storage_node_id"))
	at, err := toolingWhen(f.Get("at"), f.Get("at0"))
	if err != nil {
		return nil, err
	}
	if node != "" && !bareUUIDRe.MatchString(node) {
		return nil, errors.New("Ungültige Auswahl.")
	}
	total, err := toolingEuro(f.Get("gesamt"), "Kosten dieser Rückkehr")
	if err != nil {
		return nil, inField("gesamt", err)
	}
	var out []tooling.ResultInput
	first := "" // erstes Werkzeug ohne Ergebnis
	for _, x := range o.Items {
		get := func(k string) string { return strings.TrimSpace(f.Get(k + "_" + x.ID)) }
		res := get("erg")
		if res == "" {
			if first == "" && x.Open() {
				first = "erg_" + x.ID
			}
			continue
		}
		in := tooling.ResultInput{OrderID: o.ID, ItemID: x.ID, Expect: get("letzter"), Result: res, ReasonID: get("grund"), Note: get("note"), StorageID: node, At: at}
		if in.Note == "" {
			in.Note = strings.TrimSpace(f.Get("note"))
		}
		switch {
		case len([]rune(in.Note)) > 2000:
			return nil, inField("note_"+x.ID, errors.New("Ein Text ist zu lang."))
		case in.ReasonID != "" && !bareUUIDRe.MatchString(in.ReasonID):
			return nil, errors.New("Ungültige Auswahl.")
		case res == tooling.ResRetired && in.ReasonID == "":
			return nil, inField("grund_"+x.ID, trErrorf("%s: Bitte den Grund für das Ausmustern wählen.", x.Number))
		case res == tooling.ResBlunt && in.Note == "":
			return nil, inField("note_"+x.ID, trErrorf("%s: Bitte angeben, warum das Werkzeug ungeschärft zurückkommt.", x.Number))
		}
		if in.Size, err = toolingPosNum(get("size"), "Maß nach dem Schärfen"); err != nil {
			return nil, inField("size_"+x.ID, fmt.Errorf("%s: %w", x.Number, err))
		}
		if in.Cost, err = toolingEuro(get("cost"), "Kosten"); err != nil {
			return nil, inField("cost_"+x.ID, fmt.Errorf("%s: %w", x.Number, err))
		}
		if in.Cost != nil && total != nil {
			return nil, inField("gesamt", errors.New("Bitte die Kosten entweder je Werkzeug oder als Gesamtbetrag eintragen."))
		}
		out = append(out, in)
	}
	if len(out) == 0 {
		return nil, inField(first, errors.New("Bitte für mindestens ein Werkzeug ein Ergebnis wählen."))
	}
	if total != nil {
		if c := toolingCents(*total); c > 0 && c < int64(len(out)) {
			return nil, inField("gesamt", errors.New(toolingCostTooSmall))
		}
		for i, c := range tooling.Split(*total, len(out)) {
			out[i].Cost = &c
		}
	}
	return out, nil
}

// errToolingDry beendet einen Probelauf: Alles ging, nichts wird festgeschrieben.
var errToolingDry = errors.New("werkzeuge: probelauf")

// toolingTryResults: Ginge die Buchung jetzt durch? Läuft wie die echte, samt Rechten und Sperren, und wird immer zurückgerollt.
func (h *Handler) toolingTryResults(r *http.Request, list []tooling.ResultInput) error {
	if err := h.toolingResults(r, nil, slices.Clone(list), nil, true); !errors.Is(err, errToolingDry) {
		return err
	}
	return nil
}

// toolingBookResults bucht die Ergebnisse: alle oder keines. costs = gesehener Kostenstand des Auftrags, wenn ein Gesamtbetrag dabei ist.
func (h *Handler) toolingBookResults(r *http.Request, once func(context.Context, pgx.Tx) error, list []tooling.ResultInput, costs *string) error {
	return h.toolingResults(r, once, list, costs, false)
}

func (h *Handler) toolingResults(r *http.Request, once func(context.Context, pgx.Tx) error, list []tooling.ResultInput, costs *string, dry bool) error {
	ctx := r.Context()
	basis := toolingBasis{}
	for i := range list {
		list[i].By = getUser(r).ID
		basis.items = append(basis.items, list[i].ItemID)
		if n := list[i].StorageID; n != "" && !slices.Contains(basis.nodes, n) {
			basis.nodes = append(basis.nodes, n)
		}
	}
	allowed := func() error {
		if err := h.toolingSharpenAllowed(r, basis.items); err != nil {
			return err
		}
		for _, n := range basis.nodes {
			if err := h.toolingNodeAllowed(r, permToolingSharpen, n); err != nil {
				return err
			}
		}
		for i := range list {
			list[i].Propose = list[i].Result == tooling.ResRetired && !h.toolingCan(r, permToolingRetire, list[i].ItemID)
		}
		return nil
	}
	sorted := slices.Clone(list)
	slices.SortFunc(sorted, func(a, b tooling.ResultInput) int { return strings.Compare(a.ItemID, b.ItemID) })
	propose := func(id string) bool {
		return slices.ContainsFunc(list, func(x tooling.ResultInput) bool { return x.ItemID == id && x.Propose })
	}
	return h.toolingBook(ctx, once, basis, allowed, func(tx pgx.Tx) error {
		if costs != nil {
			if err := tooling.CheckCosts(ctx, tx, list[0].OrderID, *costs); err != nil {
				return inField("gesamt", err)
			}
		}
		for _, in := range sorted {
			in.Propose = propose(in.ItemID)
			if err := tooling.Result(ctx, tx, in); err != nil {
				return atToolItem(in.ItemID, err, "size", "cost", "note")
			}
		}
		if dry {
			return errToolingDry
		}
		return nil
	})
}

// ToolingResultWeb: POST /werkzeuge/auftraege/{id}/ergebnis.
func (h *Handler) ToolingResultWeb(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	o, _, err := h.toolingOrderFor(r, chi.URLParam(r, "id"))
	if err == nil && o == nil {
		http.Error(w, tr(lang, "Diesen Auftrag gibt es nicht."), http.StatusNotFound)
		return
	}
	var list []tooling.ResultInput
	if err == nil {
		list, err = toolingResultForm(*o, r.PostForm)
	}
	if err == nil {
		var costs *string // ohne Gesamtbetrag stört eine fremde Kostenänderung nicht
		if seen := r.PostForm.Get("kostenstand"); strings.TrimSpace(r.PostForm.Get("gesamt")) != "" {
			costs = &seen
		}
		err = h.toolingBookResults(r, toolingOnce("tooling-result", toolingOrdersURL, getUser(r).ID, r.PostForm.Get("once")), list, costs)
	}
	if err != nil && !errors.Is(err, errBookDone) {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, tooling.ErrCostsMoved) {
			status = http.StatusConflict
			r.PostForm.Del("kostenstand") // die Antwort zeigt den neuen Hinweis samt Stand; nach jedem anderen Fehler gilt der alte weiter
		}
		toolingFieldHead(w, lang, err)
		h.toolingOrderRender(w, r, r.PostForm, nil, err, status)
		return
	}
	http.Redirect(w, r, o.URL()+"?msg="+url.QueryEscape(tr(lang, "Ergebnis gebucht.")), http.StatusSeeOther)
}

// ToolingOrderEditWeb: POST /werkzeuge/auftraege/{id}/edit – erwartete Rückkehr, Sendungsnummer, Bemerkung.
func (h *Handler) ToolingOrderEditWeb(w http.ResponseWriter, r *http.Request) {
	lang, ctx, uid := h.requestLang(r), r.Context(), getUser(r).ID
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Die Eingabe konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	f := r.PostForm
	o, _, err := h.toolingOrderFor(r, chi.URLParam(r, "id"))
	if err == nil && o == nil {
		http.Error(w, tr(lang, "Diesen Auftrag gibt es nicht."), http.StatusNotFound)
		return
	}
	fail := func(err error) {
		toolingFieldHead(w, lang, err)
		h.toolingOrderRender(w, r, nil, f, err, http.StatusUnprocessableEntity)
	}
	if err != nil {
		fail(err)
		return
	}
	if !o.External || !h.toolingOrderAll(r, *o) {
		http.Error(w, tr(lang, "Keine Berechtigung."), http.StatusForbidden)
		return
	}
	in := tooling.OrderEdit{ID: o.ID, Stand: f.Get("stand"), Tracking: strings.TrimSpace(f.Get("tracking_no")), Note: strings.TrimSpace(f.Get("note"))}
	for name, tooLong := range map[string]bool{"tracking_no": len([]rune(in.Tracking)) > 120, "note": len([]rune(in.Note)) > 2000} {
		if tooLong {
			fail(inField(name, errors.New("Ein Text ist zu lang.")))
			return
		}
	}
	var hand duedate.HandResult
	if v := strings.TrimSpace(f.Get("expected_on")); v != "" {
		day, res, ok := h.askISO(w, r, duedate.HandInput{RefType: duedate.ToolingReturn, ID: o.ID}, v)
		if !ok {
			return
		}
		if in.ExpectedOn, err = parseISODate(day); err != nil {
			fail(inField("expected_on", errors.New("Das Datum der erwarteten Rückkehr ist ungültig.")))
			return
		}
		hand = res
	}
	ids := toolingOrderIDs(*o)
	slices.Sort(ids)
	err = h.toolingBook(ctx, nil, toolingBasis{items: ids}, func() error { return h.toolingSharpenAllowed(r, ids) }, func(tx pgx.Tx) error {
		if err := tooling.EditOrder(ctx, tx, in); err != nil {
			return err
		}
		if in.ExpectedOn == nil {
			return duedate.Forget(ctx, tx, duedate.ToolingReturn, o.ID)
		}
		return duedate.Remember(ctx, tx, duedate.ToolingReturn, o.ID, hand, uid)
	})
	if err != nil {
		fail(err)
		return
	}
	http.Redirect(w, r, o.URL()+"?msg="+url.QueryEscape(tr(lang, "Gespeichert.")), http.StatusSeeOther)
}

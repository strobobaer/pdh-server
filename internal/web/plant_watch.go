package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Anlagen-Schnellübersicht (migrations/135): Übersichten mit Anlagen, auf die
// ein besonderes Augenmerk gelegt wird – einzeln gewählt oder „alle Anlagen
// eines Typs“ (z. B. alle Trockenkammern). Je Anlage eine Karte mit Ampel
// (rot: kritische Störung oder NOK-Bauteil; gelb: offene Störung, überfällige
// Wartung oder Prüfung), bei Trockenkammern den Bauteil-Kacheln und sonst den
// Unteranlagen mit eigener Ampel. Die Karten laden sich jede Minute neu.
//
// Sichtbar: angelegt von mir, mir oder einer meiner Gruppen freigegeben.
// infrastructure.watch: für andere einrichten, freigeben, alle bearbeiten.

const (
	watchPerm        = "infrastructure.watch"
	watchMaxChildren = 30
)

type watchBoard struct {
	ID, Name, Icon, Description, Owner, OwnerName string
	Items, Types, Users, Groups                   map[string]bool
	Shares                                        int
	CanEdit                                       bool
}

// watchStats: Kennzahlen einer Anlage samt Unteranlagen.
type watchStats struct {
	Faults, Critical, MaintOverdue, ObligOverdue, NOK int
	HandshakeDown                                     int // Handshakes der Anlage, die stehen (watchHandshakes)
	Tickets, CriticalTickets, Tasks, Setups, Reported int // offene Vorgänge; Reported = nOK-Meldungen an der Anlage
	LabNOK                                            int // Warnhinweise aus dem Labor (labWarnSQL)
	Planned                                          int // offen und „geplant in produktionsfreier Zeit“: zählt oben nicht mit, färbt nicht
}

func (s watchStats) State() string {
	switch {
	case s.Critical > 0 || s.CriticalTickets > 0 || s.NOK > 0 || s.Reported > 0:
		return "red"
	case s.Faults > 0 || s.Tickets > 0 || s.Tasks > 0 || s.Setups > 0 || s.MaintOverdue > 0 || s.ObligOverdue > 0 || s.HandshakeDown > 0 || s.LabNOK > 0:
		return "amber"
	}
	return "green"
}

type watchChild struct {
	ID, Name, TypeIcon, TypeLabel string
	CanToggle                     bool // wie watchCard.CanToggle
	watchStats
}

// watchEnergy: zugeordneter Energiewert (Import-Zuordnung, migrations/059) mit letztem Messwert.
type watchEnergy struct {
	Name, Value, Infra, Age string
	Stale                   bool // älter als ein Tag
}

type watchCard struct {
	ID, Name, Path, Type, TypeLabel, TypeIcon, Location string
	SetupState                                          string // Kennzeichen "running" / "fault" (setup_easy.go)
	watchStats
	Energy       []watchEnergy
	Chamber      []chamberGroup
	Children     []watchChild
	MoreChildren int
	Handshakes   []handshakeView // Lebenszeichen der Anlage samt Unteranlagen (watchHandshakes)
	hsCounts     map[string]string
	CanToggle    bool // „nOK melden“ und Bauteile OK/NOK schalten (watchRights; nicht im Widget)
	Resp         watchResp // „Zuständig“ der Anlage (plant_watch_responsible.go)
	CanAssign    bool      // Zuständig wählen (watchRights)
}

// watchCards: Karten einer Übersicht plus Zähler je Ampelfarbe.
type watchCards struct {
	BoardID           string
	Cards             []watchCard
	Only              bool   // nur Auffälliges
	Node              string // Anlagenbaum (neuer Rahmen): nur Karten unter dieser Anlage
	Total, Red, Amber int
	Lang              string
}

func (c watchCards) Language() string { return c.Lang }

type PlantWatchData struct {
	BaseData
	Boards    []watchBoard
	Board     *watchBoard
	Body      watchCards
	CanManage bool
	Edit      *watchBoard // Formular (neu: ID "")
	Nodes     []InfraNodeView
	TypeOpts  []infraTypeOption
	Users     []UserOption
	Assignees []UserOption // Auswahl „Zuständig“ (nur mit infrastructure.edit)
	Groups    []groupView
	Message   string
	Error     string
}

func (h *Handler) canManageWatch(r *http.Request) bool { return h.hasPerm(r, watchPerm) }

// watchBoards: alle Übersichten, die der Benutzer sieht (Verwalter: alle).
func (h *Handler) watchBoards(ctx context.Context, uid string, manage bool) []watchBoard {
	var out []watchBoard
	if h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `SELECT b.id::text, b.name, b.icon, b.description, COALESCE(b.created_by::text, ''),
			COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
			(SELECT COUNT(*) FROM plant_watch_access a WHERE a.board_id = b.id)
		FROM plant_watch_boards b LEFT JOIN users u ON u.id = b.created_by
		WHERE $2 OR b.created_by = $1::uuid OR EXISTS (SELECT 1 FROM plant_watch_access a WHERE a.board_id = b.id
			AND (a.user_id = $1::uuid OR a.group_id IN `+myGroupIDs+`))
		ORDER BY lower(b.name), b.id`, nullID(uid), manage)
	if err != nil {
		componentLog("schnelluebersicht").Warn().Err(err).Msg("uebersichten laden")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var b watchBoard
		if rows.Scan(&b.ID, &b.Name, &b.Icon, &b.Description, &b.Owner, &b.OwnerName, &b.Shares) == nil {
			b.CanEdit = manage || (uid != "" && b.Owner == uid)
			out = append(out, b)
		}
	}
	return out
}

// loadWatchContent: Inhalt und Freigaben einer Übersicht.
func (h *Handler) loadWatchContent(ctx context.Context, b *watchBoard) {
	b.Items, b.Types, b.Users, b.Groups = map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	if rows, err := h.db.Query(ctx, `SELECT COALESCE(infrastructure_id::text, ''), COALESCE(infra_type, '') FROM plant_watch_items WHERE board_id = $1::uuid`, b.ID); err == nil {
		for rows.Next() {
			var id, typ string
			if rows.Scan(&id, &typ) == nil {
				if id != "" {
					b.Items[id] = true
				} else {
					b.Types[typ] = true
				}
			}
		}
		rows.Close()
	}
	if rows, err := h.db.Query(ctx, `SELECT COALESCE(user_id::text, ''), COALESCE(group_id::text, '') FROM plant_watch_access WHERE board_id = $1::uuid`, b.ID); err == nil {
		for rows.Next() {
			var u, g string
			if rows.Scan(&u, &g) == nil {
				if u != "" {
					b.Users[u] = true
				} else {
					b.Groups[g] = true
				}
			}
		}
		rows.Close()
	}
}

// walkInfra: alle Elemente des Baums in Baumreihenfolge mit Pfad.
func walkInfra(nodes []InfraNodeView, prefix string, fn func(n InfraNodeView, path string)) {
	for _, n := range nodes {
		path := n.Name
		if prefix != "" {
			path = prefix + " › " + n.Name
		}
		fn(n, path)
		walkInfra(n.Children, path, fn)
	}
}

// watchStatsFor: Kennzahlen je Anlage über ihren ganzen Ast – ohne die Unteranlagen im Bau, die die
// Person nicht sehen darf (cs): sie zählen weder mit noch färben sie die Karte.
func (h *Handler) watchStatsFor(ctx context.Context, ids []string, cs constructionSight) map[string]watchStats {
	out := map[string]watchStats{}
	if len(ids) == 0 || h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, watchStatsSQL(`WITH RECURSIVE sub AS (
			SELECT id AS root, id FROM infrastructure WHERE id = ANY($1::text[]::uuid[])
			UNION ALL
			SELECT s.root, i.id FROM sub s JOIN infrastructure i ON i.parent_id = s.id WHERE i.active AND i.id <> ALL($2::uuid[])
		)`, watchStatsCond{}), ids, cs.blockedIDs())
	if err != nil {
		componentLog("schnelluebersicht").Warn().Err(err).Msg("kennzahlen")
		return out
	}
	scanWatchStats(rows, out)
	return out
}

// watchStatsCond: Zusatzbedingungen (" AND …") je Quelle der Kennzahlen – z. B. die Sicht einer Person
// (Übersicht Anlagen, plant_overview.go). Aliase: Störungen wf, Wartung wm, Prüfungen wo, Tickets wt,
// Aufgaben wa, Rüstzeiten ws, Tickets der nOK-Meldungen an der Anlage y, Prüfaufträge im Labor wl.
type watchStatsCond struct{ Fault, Maint, Oblig, Ticket, Task, Setup, Nok, Lab string }

// watchStatsSQL: die eine Abfrage der Ampelzahlen. sub liefert die CTE sub(root, id); je root summiert.
func watchStatsSQL(sub string, c watchStatsCond) string {
	return sub + `
		SELECT s.root::text, COALESCE(SUM(f.n), 0), COALESCE(SUM(f.crit), 0), COALESCE(SUM(m.n), 0), COALESCE(SUM(o.n), 0), COALESCE(SUM(c.n), 0),
			COALESCE(SUM(t.n), 0), COALESCE(SUM(t.crit), 0), COALESCE(SUM(a.n), 0), COALESCE(SUM(r.n), 0), COALESCE(SUM(k.n), 0),
			COALESCE(SUM(f.p), 0) + COALESCE(SUM(t.p), 0) + COALESCE(SUM(a.p), 0), COALESCE(SUM(l.n), 0)
		FROM sub s
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) FILTER (WHERE NOT planned_offhours) n,
			COUNT(*) FILTER (WHERE severity = 'critical' AND NOT planned_offhours) crit, COUNT(*) FILTER (WHERE planned_offhours) p FROM faults wf
			WHERE status IN ('detected','analyzing','in_progress','pending') AND archived_at IS NULL` + c.Fault + ` GROUP BY 1) f ON f.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) n FROM maintenance_tasks wm
			WHERE (status::text IN ('open','in_progress') OR ` + sqlMaintLate("wm") + `) AND archived_at IS NULL AND due_date < ` + sqlDayStart(0) + c.Maint + ` GROUP BY 1) m ON m.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) n FROM infra_obligations wo WHERE next_due < ` + sqlLocalToday() + ` AND kind <> 'cybersecurity' AND status <> 'superseded'` + c.Oblig + ` GROUP BY 1) o ON o.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) n FROM infra_components WHERE nok GROUP BY 1) c ON c.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) FILTER (WHERE NOT planned_offhours) n,
			COUNT(*) FILTER (WHERE priority::text = 'critical' AND NOT planned_offhours) crit, COUNT(*) FILTER (WHERE planned_offhours) p FROM tickets wt
			WHERE status::text IN ('open','in_progress','pending') AND archived_at IS NULL` + c.Ticket + ` GROUP BY 1) t ON t.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) FILTER (WHERE NOT planned_offhours) n, COUNT(*) FILTER (WHERE planned_offhours) p FROM tasks wa
			WHERE status::text IN ('open','in_progress','pending') AND archived_at IS NULL` + c.Task + ` GROUP BY 1) a ON a.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) n FROM setup_times ws
			WHERE status = 'running' AND archived_at IS NULL` + c.Setup + ` GROUP BY 1) r ON r.infrastructure_id = s.id
		LEFT JOIN (SELECT x.infrastructure_id, COUNT(*) n FROM infra_nok_tickets x JOIN tickets y ON y.id = x.ticket_id
			WHERE x.kind = '' AND y.status::text IN ('open','in_progress','pending') AND y.archived_at IS NULL` + c.Nok + ` GROUP BY 1) k ON k.infrastructure_id = s.id
		LEFT JOIN (SELECT infrastructure_id, COUNT(*) n FROM lab_orders wl WHERE ` + labWarnSQL("wl") + c.Lab + ` GROUP BY 1) l ON l.infrastructure_id = s.id
		GROUP BY s.root`
}

// scanWatchStats liest das Ergebnis von watchStatsSQL und schließt die Zeilen.
func scanWatchStats(rows pgx.Rows, out map[string]watchStats) {
	defer rows.Close()
	for rows.Next() {
		var id string
		var s watchStats
		if rows.Scan(&id, &s.Faults, &s.Critical, &s.MaintOverdue, &s.ObligOverdue, &s.NOK,
			&s.Tickets, &s.CriticalTickets, &s.Tasks, &s.Setups, &s.Reported, &s.Planned, &s.LabNOK) == nil {
			out[id] = s
		}
	}
}

// watchEnergyRe: Bezeichnungen von Import-Zuordnungen, die als Energiewerte gelten.
const watchEnergyRe = `energ|kwh|mwh|leistung|strom|verbrauch|gas|w(ä|ae)rme|power|druckluft|spannung|\mkw\M|\mwh\M|\mampere`

const watchMaxEnergy = 8

// watchEnergyFor: Energiewerte je Anlage (samt Unteranlagen ohne die im Bau, die die Person nicht
// sehen darf), neueste Messung zuerst.
func (h *Handler) watchEnergyFor(ctx context.Context, ids []string, cs constructionSight) map[string][]watchEnergy {
	out := map[string][]watchEnergy{}
	if len(ids) == 0 || h.db == nil {
		return out
	}
	rows, err := h.db.Query(ctx, `WITH RECURSIVE sub AS (
			SELECT id AS root, id FROM infrastructure WHERE id = ANY($1::text[]::uuid[])
			UNION ALL
			SELECT s.root, i.id FROM sub s JOIN infrastructure i ON i.parent_id = s.id WHERE i.active AND i.id <> ALL($3::uuid[])
		)
		SELECT s.root::text, m.name, COALESCE(m.last_value, ''), CASE WHEN m.infrastructure_id = s.root THEN '' ELSE i.name END, m.last_received_at
		FROM sub s JOIN import_mappings m ON m.infrastructure_id = s.id JOIN infrastructure i ON i.id = m.infrastructure_id
		WHERE m.last_value IS NOT NULL AND m.last_value <> '' AND (m.name ~* $2 OR m.note ~* $2)
		ORDER BY s.root, m.last_received_at DESC NULLS LAST, lower(m.name)`, ids, watchEnergyRe, cs.blockedIDs())
	if err != nil {
		componentLog("schnelluebersicht").Warn().Err(err).Msg("energiewerte")
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var root string
		var e watchEnergy
		var at *time.Time
		if rows.Scan(&root, &e.Name, &e.Value, &e.Infra, &at) != nil || len(out[root]) >= watchMaxEnergy {
			continue
		}
		if rs := []rune(e.Value); len(rs) > 24 {
			e.Value = string(rs[:24]) + "…"
		}
		if at != nil {
			e.Age, e.Stale = timeAgo(*at), time.Since(*at) > 24*time.Hour
		}
		out[root] = append(out[root], e)
	}
	return out
}

// watchBody: Karten einer Übersicht (Baumreihenfolge; only = nur rot/gelb).
// cs: Bau-Sicht der Person – Anlagen im Bau, die sie nicht sehen darf, fehlen samt Unteranlagen.
func (h *Handler) watchBody(ctx context.Context, b *watchBoard, only bool, lang string, cs constructionSight) watchCards {
	return h.watchBodyUnder(ctx, b, only, lang, cs, "")
}

// watchBodyUnder: wie watchBody, mit node nur die Karten der Anlage node samt Unteranlagen.
func (h *Handler) watchBodyUnder(ctx context.Context, b *watchBoard, only bool, lang string, cs constructionSight, node string) watchCards {
	body := watchCards{BoardID: b.ID, Only: only, Lang: lang, Node: node}
	var cards []watchCard
	var ids []string
	tree := h.infraTreeRaw(ctx)
	under := infraSubtreeIDs(tree, node)
	walkInfra(tree, "", func(n InfraNodeView, path string) {
		if cs.Locked(n.ID) || (!b.Items[n.ID] && !b.Types[n.Type]) || (node != "" && !under[n.ID]) {
			return
		}
		c := watchCard{ID: n.ID, Name: n.Name, Path: path, Type: n.Type, TypeLabel: n.TypeLabel, TypeIcon: n.TypeIcon, Location: n.Location}
		ids = append(ids, n.ID)
		kids := make([]InfraNodeView, 0, len(n.Children))
		for _, ch := range n.Children {
			if !cs.Locked(ch.ID) {
				kids = append(kids, ch)
			}
		}
		n.Children = kids
		for i, ch := range n.Children {
			if i >= watchMaxChildren {
				c.MoreChildren = len(n.Children) - watchMaxChildren
				break
			}
			c.Children = append(c.Children, watchChild{ID: ch.ID, Name: ch.Name, TypeIcon: ch.TypeIcon, TypeLabel: ch.TypeLabel})
			ids = append(ids, ch.ID)
		}
		cards = append(cards, c)
	})
	stats := h.watchStatsFor(ctx, ids, cs)
	cardIDs := make([]string, 0, len(cards))
	for _, c := range cards {
		cardIDs = append(cardIDs, c.ID)
	}
	energy := h.watchEnergyFor(ctx, cardIDs, cs)
	setupStates := h.setupPlantStates(ctx, cardIDs)
	handshakes := h.watchHandshakesFor(ctx, cardIDs, cs) // gebündelt für alle Karten (plant_watch_handshake.go)
	resp := h.watchRespFor(ctx, cardIDs)
	for _, c := range cards {
		c.Resp = resp[c.ID]
		c.watchStats = stats[c.ID]
		c.Energy = energy[c.ID]
		c.SetupState = setupStates[c.ID]
		c.Handshakes, c.hsCounts = handshakes[c.ID].list, handshakes[c.ID].counts
		for _, hs := range c.Handshakes {
			if hs.Stopped { // „noch kein Lebenszeichen“ färbt die Karte nicht
				c.HandshakeDown++
			}
		}
		for i := range c.Children {
			c.Children[i].watchStats = stats[c.Children[i].ID]
		}
		if c.Type == chamberType {
			c.Chamber, _ = h.chamberGroups(ctx, c.ID)
		}
		body.Total++
		switch c.State() {
		case "red":
			body.Red++
		case "amber":
			body.Amber++
		case "green":
			if only {
				continue
			}
		}
		body.Cards = append(body.Cards, c)
	}
	return body
}

func watchBack(id, msg string, err error) string {
	u := "/plant-watch"
	q := url.Values{}
	if id != "" {
		q.Set("b", id)
	}
	if err != nil {
		q.Set("err", err.Error())
	} else if msg != "" {
		q.Set("msg", msg)
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// watchNode: die im Anlagenbaum gewählte Anlage (?anlage=). Beim Nachladen und Schalten
// der Karten steht sie in der Adresse der Seite, die htmx mitschickt.
func watchNode(r *http.Request) string {
	v := r.URL.Query().Get("anlage")
	if v == "" {
		if u, err := url.Parse(r.Header.Get("HX-Current-URL")); err == nil {
			v = u.Query().Get("anlage")
		}
	}
	if !bareUUIDRe.MatchString(v) {
		return ""
	}
	return v
}

// watchNodeFor: watchNode nur im neuen Rahmen – der klassische hat keinen Baum.
func (h *Handler) watchNodeFor(r *http.Request) string {
	if n := watchNode(r); n != "" && h.newFrameFor(r) {
		return n
	}
	return ""
}

// PlantWatchWeb: GET /plant-watch (?b=Übersicht, ?only=1, ?edit=new|ID).
func (h *Handler) PlantWatchWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	ctx := r.Context()
	uid := getUser(r).ID
	q := r.URL.Query()
	data := PlantWatchData{
		BaseData:  h.baseData(r, "plant-watch", "Anlagen-Schnellübersicht", "Übersichten"),
		CanManage: h.canManageWatch(r),
		Message:   q.Get("msg"), Error: q.Get("err"),
	}
	data.Boards = h.watchBoards(ctx, uid, data.CanManage)
	sel := q.Get("b")
	for i := range data.Boards {
		if data.Boards[i].ID == sel || (sel == "" && i == 0) {
			data.Board = &data.Boards[i]
		}
	}
	if edit := q.Get("edit"); edit != "" {
		if edit == "new" {
			data.Edit = &watchBoard{Icon: "ti-eye", CanEdit: true}
			data.Edit.Items, data.Edit.Types, data.Edit.Users, data.Edit.Groups = map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
		} else if data.Board != nil && data.Board.ID == edit && data.Board.CanEdit {
			h.loadWatchContent(ctx, data.Board)
			data.Edit = data.Board
		}
		if data.Edit != nil {
			cs := h.constructionSight(r)
			walkInfra(h.infraTreeRaw(ctx), "", func(n InfraNodeView, path string) {
				if cs.Locked(n.ID) {
					return
				}
				n.Path, n.Children = path, nil
				data.Nodes = append(data.Nodes, n)
			})
			for _, t := range infraTypes {
				t.Icon = infraTypeIcon(t.Key)
				data.TypeOpts = append(data.TypeOpts, t)
			}
			if data.CanManage {
				data.Users = h.userOptions(ctx)
				data.Groups = h.loadGroups(ctx)
			}
		}
	}
	if data.Board != nil && data.Edit == nil {
		h.loadWatchContent(ctx, data.Board)
		node := ""
		if data.NewFrame {
			node = watchNode(r)
		}
		data.Body = h.watchBodyUnder(ctx, data.Board, q.Get("only") == "1", data.Lang, h.constructionSight(r), node)
		h.watchRights(r, &data.Body)
		h.watchUnmask(r, &data.Body)
		if h.users != nil && h.hasPerm(r, "infrastructure.edit") {
			data.Assignees = h.assigneeOptions(ctx)
		}
	}
	if data.NewFrame {
		h.attachWatchFrame(r, &data, watchNode(r), q.Get("only") == "1")
	}
	t, _ := h.tmpl.Clone()
	t = bindLang(t, data.Lang)
	parsePages(t, "plant_watch.gohtml")
	t.ExecuteTemplate(w, frameTemplateName(data), data) // klassisch oder neuer Rahmen
}

// PlantWatchCardsWeb: GET /plant-watch/{id}/cards – Karten zum Nachladen (htmx).
func (h *Handler) PlantWatchCardsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	ctx := r.Context()
	id, lang := chi.URLParam(r, "id"), h.requestLang(r)
	for _, b := range h.watchBoards(ctx, getUser(r).ID, h.canManageWatch(r)) {
		if b.ID == id {
			h.loadWatchContent(ctx, &b)
			body := h.watchBodyUnder(ctx, &b, r.URL.Query().Get("only") == "1", lang, h.constructionSight(r), h.watchNodeFor(r))
			h.watchRights(r, &body)
			h.watchUnmask(r, &body)
			h.renderFragment(w, "pw-cards", body)
			return
		}
	}
	http.Error(w, tr(lang, "Übersicht nicht gefunden oder nicht freigegeben"), http.StatusNotFound)
}

// PlantWatchSaveWeb: POST /plant-watch (neu) bzw. /plant-watch/{id}.
// Formular: name, icon, description, infra (mehrfach), type (mehrfach) und –
// nur mit infrastructure.watch – user, group (mehrfach).
func (h *Handler) PlantWatchSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canViewInfra(r) {
		infraForbidden(w)
		return
	}
	ctx := r.Context()
	uid := getUser(r).ID
	manage := h.canManageWatch(r)
	id := chi.URLParam(r, "id")
	if id != "" && !h.canEditWatch(ctx, id, uid, manage) {
		http.Error(w, "keine berechtigung (Übersicht bearbeiten)", http.StatusForbidden)
		return
	}
	r.ParseForm()
	name := strings.TrimSpace(r.FormValue("name"))
	if rs := []rune(name); len(rs) > 80 {
		name = string(rs[:80])
	}
	desc := strings.TrimSpace(r.FormValue("description"))
	if rs := []rune(desc); len(rs) > 500 {
		desc = string(rs[:500])
	}
	icon := strings.TrimSpace(r.FormValue("icon"))
	if !strings.HasPrefix(icon, "ti-") || len(icon) > 40 || strings.ContainsAny(icon, " \"'<>") {
		icon = "ti-eye"
	}
	back := id
	if back == "" {
		back = "new"
	}
	fail := func(err error) {
		http.Redirect(w, r, "/plant-watch?edit="+url.QueryEscape(back)+"&b="+url.QueryEscape(id)+"&err="+url.QueryEscape(err.Error()), http.StatusSeeOther)
	}
	if name == "" {
		fail(errors.New("Bitte einen Namen eingeben"))
		return
	}
	var types []string
	for _, t := range r.Form["type"] {
		if _, ok := infraTypeOf(t); ok {
			types = append(types, t)
		}
	}
	infra := r.Form["infra"]
	if len(types) == 0 && len(infra) == 0 {
		fail(errors.New("Bitte mindestens eine Anlage oder einen Anlagentyp wählen"))
		return
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		fail(errors.New(friendlyDBError(err)))
		return
	}
	defer tx.Rollback(ctx)
	if id == "" {
		err = tx.QueryRow(ctx, `INSERT INTO plant_watch_boards (name, icon, description, created_by) VALUES ($1, $2, $3, $4::uuid) RETURNING id::text`,
			name, icon, desc, nullID(uid)).Scan(&id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE plant_watch_boards SET name = $2, icon = $3, description = $4, updated_at = NOW() WHERE id = $1::uuid`, id, name, icon, desc)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `DELETE FROM plant_watch_items WHERE board_id = $1::uuid`, id)
	}
	if err == nil && len(infra) > 0 {
		_, err = tx.Exec(ctx, `INSERT INTO plant_watch_items (board_id, infrastructure_id)
			SELECT $1::uuid, i.id FROM infrastructure i WHERE i.id::text = ANY($2) ON CONFLICT DO NOTHING`, id, infra)
	}
	if err == nil && len(types) > 0 {
		_, err = tx.Exec(ctx, `INSERT INTO plant_watch_items (board_id, infra_type) SELECT $1::uuid, unnest($2::text[]) ON CONFLICT DO NOTHING`, id, types)
	}
	if err == nil && manage { // Freigaben ändern nur Verwalter
		_, err = tx.Exec(ctx, `DELETE FROM plant_watch_access WHERE board_id = $1::uuid`, id)
		if err == nil && len(r.Form["user"]) > 0 {
			_, err = tx.Exec(ctx, `INSERT INTO plant_watch_access (board_id, user_id)
				SELECT $1::uuid, u.id FROM users u WHERE u.id::text = ANY($2) ON CONFLICT DO NOTHING`, id, r.Form["user"])
		}
		if err == nil && len(r.Form["group"]) > 0 {
			_, err = tx.Exec(ctx, `INSERT INTO plant_watch_access (board_id, group_id)
				SELECT $1::uuid, g.id FROM user_groups g WHERE g.id::text = ANY($2) ON CONFLICT DO NOTHING`, id, r.Form["group"])
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		componentLog("schnelluebersicht").Error().Err(err).Msg("speichern")
		fail(errors.New(friendlyDBError(err)))
		return
	}
	h.iconChoicesChanged() // gewähltes Symbol sofort in die Symbol-Stildatei einbetten
	w.Header().Set(stayCreatedHeader, id) // neu angelegt: im Bearbeiten bleiben (stay_edit.go)
	http.Redirect(w, r, watchBack(id, "Übersicht „"+name+"“ gespeichert", nil), http.StatusSeeOther)
}

// PlantWatchDeleteWeb: POST /plant-watch/{id}/delete
func (h *Handler) PlantWatchDeleteWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !h.canViewInfra(r) || !h.canEditWatch(ctx, id, getUser(r).ID, h.canManageWatch(r)) {
		http.Error(w, "keine berechtigung (Übersicht löschen)", http.StatusForbidden)
		return
	}
	if _, err := h.db.Exec(ctx, `DELETE FROM plant_watch_boards WHERE id = $1::uuid`, id); err != nil {
		http.Redirect(w, r, watchBack(id, "", errors.New(friendlyDBError(err))), http.StatusSeeOther)
		return
	}
	h.iconChoicesChanged()
	http.Redirect(w, r, watchBack("", "Übersicht gelöscht", nil), http.StatusSeeOther)
}

// canEditWatch: Verwalter oder wer die Übersicht angelegt hat.
func (h *Handler) canEditWatch(ctx context.Context, id, uid string, manage bool) bool {
	var owner string
	if h.db.QueryRow(ctx, `SELECT COALESCE(created_by::text, '') FROM plant_watch_boards WHERE id = $1::uuid`, id).Scan(&owner) != nil {
		return false
	}
	return manage || (uid != "" && owner == uid)
}

// watchWidget: Daten des Dashboard-Widgets „Anlagen-Schnellübersicht“.
type watchWidget struct {
	Board watchBoard
	watchCards
}

// loadPlantWatch: gewählte Übersicht (config board, sonst die erste), config only=1 nur Auffälliges.
func loadPlantWatch(h *Handler, ctx context.Context, uid string, inst WidgetInstance, can func(string) bool) (any, error) {
	boards := h.watchBoards(ctx, uid, can(watchPerm))
	if len(boards) == 0 {
		return nil, nil
	}
	b := boards[0]
	for _, x := range boards {
		if x.ID == inst.Config["board"] {
			b = x
		}
	}
	h.loadWatchContent(ctx, &b)
	body := h.watchBody(ctx, &b, inst.Config["only"] == "1", ctxLang(ctx), h.constructionSightForUID(ctx, uid))
	role := ""
	if h.db != nil && can("tickets.view") {
		role, _ = h.roleOf(ctx, uid)
	}
	if role == "" {
		uid = ""
	}
	h.chamberTicketSightFor(ctx, uid, role, watchChambers(body)...)
	return watchWidget{Board: b, watchCards: body}, nil
}

// constructionSightForUID: Bau-Sicht einer Person nach Benutzerkennung (Rolle aus der Datenbank,
// z. B. für Startseiten-Widgets). Ist die Rolle nicht lesbar, gilt die leere Person (alles im
// Bau gesperrt).
func (h *Handler) constructionSightForUID(ctx context.Context, uid string) constructionSight {
	role := ""
	if uid != "" && h.db != nil {
		var err error
		if role, err = h.roleOf(ctx, uid); err != nil {
			return h.constructionSightFor(ctx, "", "")
		}
	}
	return h.constructionSightFor(ctx, uid, role)
}

// PlantWatchToggleWeb: POST /plant-watch/{id}/toggle (infra, kind, pos, only) –
// schalten darf, wer die Infrastruktur ansehen darf (an der Anlage, mayReportNOK).
// ein Bauteil einer Trockenkammer per Klick zwischen OK (grün) und NOK (rot)
// umschalten; liefert die Karten der Übersicht neu. ok=1: nur bestätigen
// („Ticket erledigt, bitte bestätigen“), schaltet nie auf nOK.
func (h *Handler) PlantWatchToggleWeb(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	lang := h.requestLang(r)
	if !h.canViewInfra(r) || getUser(r).ID == "" {
		infraForbidden(w)
		return
	}
	r.ParseForm()
	infraID, kind := r.FormValue("infra"), r.FormValue("kind")
	pos, err := strconv.Atoi(r.FormValue("pos"))
	k, ok := chamberKindOf(kind)
	var b *watchBoard
	for _, x := range h.watchBoards(ctx, getUser(r).ID, h.canManageWatch(r)) {
		if x.ID == chi.URLParam(r, "id") {
			x := x
			b = &x
		}
	}
	if err != nil || !ok || b == nil {
		http.Error(w, tr(lang, "Übersicht nicht gefunden oder nicht freigegeben"), http.StatusNotFound)
		return
	}
	shown := *b
	h.loadWatchContent(ctx, &shown)
	if watchShownName(h.watchBody(ctx, &shown, false, lang, h.constructionSight(r)), infraID) == "" {
		http.Error(w, tr(lang, "Anlage ist nicht Teil dieser Übersicht"), http.StatusBadRequest)
		return
	}
	if !h.mayReportNOK(r, infraID) {
		infraForbidden(w)
		return
	}
	uid := getUser(r).ID
	if r.FormValue("ok") == "1" {
		ticketID := r.FormValue("ticket")
		if ticketID != "" && !h.hasPermRec(r, "tickets.view", "ticket", ticketID) {
			infraForbidden(w)
			return
		}
		_, err = h.nokConfirm(ctx, infraID, k, pos, ticketID, uid)
	} else {
		err = h.watchToggle(ctx, infraID, k, pos, uid)
	}
	if errors.Is(err, errNokStale) {
		http.Error(w, tr(lang, err.Error()), http.StatusConflict)
		return
	}
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "Bauteil nicht gefunden", http.StatusBadRequest)
		return
	}
	if err != nil {
		componentLog("schnelluebersicht").Error().Err(err).Msg("bauteil umschalten")
		http.Error(w, friendlyDBError(err), http.StatusInternalServerError)
		return
	}
	h.loadWatchContent(ctx, b)
	body := h.watchBodyUnder(ctx, b, r.FormValue("only") == "1", lang, h.constructionSight(r), h.watchNodeFor(r))
	h.watchRights(r, &body)
	h.watchUnmask(r, &body)
	h.renderFragment(w, "pw-cards", body)
}

// watchToggle: Bauteil von Hand umschalten; pgx.ErrNoRows = gibt es nicht.
func (h *Handler) watchToggle(ctx context.Context, infraID string, k chamberKind, pos int, uid string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := nokLockPlaceTx(ctx, tx, infraID, k.Key, pos); err != nil {
		return err
	}
	var nok bool
	if err := tx.QueryRow(ctx, `UPDATE infra_components c SET nok = NOT c.nok, updated_by = $4::uuid, updated_at = NOW()
		FROM infrastructure i WHERE i.id = c.infrastructure_id AND i.type::text = $5
		  AND c.infrastructure_id = $1::uuid AND c.kind = $2 AND c.position = $3 RETURNING c.nok`,
		infraID, k.Key, pos, nullID(uid), chamberType).Scan(&nok); err != nil {
		return err
	}
	created, err := h.nokComponentTx(ctx, tx, infraID, k, pos, nok, "", uid)
	if err != nil {
		return err
	}
	if err := nokMarkTx(ctx, tx, infraID, k.Key, pos, nok, false, uid); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if created != nil {
		h.tickets.AfterCreate(created)
	}
	note := k.One + " " + strconv.Itoa(pos) + ": "
	if nok {
		note += "NOK"
	} else {
		note += "wieder OK"
	}
	h.addHistory(ctx, "infrastructure", infraID, "update", k.Label, "", note, note+" (Schnellübersicht)", uid)
	return nil
}

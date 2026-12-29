package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/actionnote"
	"pdh/internal/core/assignees"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
)

// Team-Gerät (docs/app-team-api.md): Ein Telefon gehört einem Team (user_groups). In der App wird gewählt, wer dabei
// ist; bis zum Ablauf gilt jede Aktion für alle Gewählten.
//
//	POST /api/app/v1/crew {"members":[…]}   Auswahl anlegen → {"id","members","expires_at"}
//
// Jede weitere Anfrage nennt die Auswahl (X-PDH-Crew) und auf Wunsch, wer gerade handelt (X-PDH-Actor, sonst die zuerst
// gewählte Person). Es gilt nur, was ALLE Gewählten dürfen: Die Rolle der handelnden Person trägt die übrigen (rbac.
// WithCrew), die Sicht auf Vorgänge ist die gemeinsame (crewScope), und am einzelnen Vorgang wird jede Person geprüft.
// Persönlich bleiben die Unterschrift und der Absender im Chat.
//
// Was ohne Netz erfasst wurde, trägt seine damalige Auswahl und den Zeitpunkt (X-PDH-Crew-At) und wird auch nach dem
// Ablauf noch angenommen, wenn es in deren Zeit fiel.

const (
	keyAppTeam    = "app.team" // „1“ = Team-Geräte erlaubt; ab Werk aus
	appCrewHours  = 12 * time.Hour
	appCrewMax    = assignees.Max // mehr Personen nimmt ein Vorgang nicht auf
	appStepCrew   = "crew"
	appCrewOrigin = "team_geraet"

	msgCrewRequired = "Bitte wählen, wer heute dabei ist."
	msgCrewOff      = "Team-Geräte sind im PDH ausgeschaltet."
	msgCrewNoGroup  = "Dieses Telefon hat kein Team oder keine verantwortliche Person mehr. Bitte im PDH neu freigeben."
)

// appCrew: die Auswahl einer Anfrage.
type appCrew struct {
	ID, Team string
	Members  []*users.User // je mit der eigenen wirksamen Rolle, in der Reihenfolge der Auswahl
	ActorID  string
	Expires  time.Time
}

type appCrewKey struct{}

// crewOf: die Auswahl der Anfrage (nil = persönliches Gerät oder keine App).
func crewOf(ctx context.Context) *appCrew {
	c, _ := ctx.Value(appCrewKey{}).(*appCrew)
	return c
}

func crewName(u *users.User) string { return displayUserName(u.FirstName, u.LastName, u.Username) }

// others: alle außer der handelnden Person.
func (c *appCrew) others() []*users.User {
	if c == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(c.Members), func(u *users.User) bool { return u.ID == c.ActorID })
}

func (c *appCrew) has(uid string) bool { return c.member(uid) != nil }

func (c *appCrew) member(uid string) *users.User {
	if c != nil {
		for _, u := range c.Members {
			if u.ID == uid {
				return u
			}
		}
	}
	return nil
}

func crewIDs(list []*users.User) []string {
	out := make([]string, len(list))
	for i, u := range list {
		out[i] = u.ID
	}
	return out
}

func crewNames(list []*users.User) []string {
	out := make([]string, len(list))
	for i, u := range list {
		out[i] = crewName(u)
	}
	return out
}

// crewRole: die Rolle der handelnden Person samt den übrigen Gewählten – für jede Stelle, die eine Rolle aus Datenbank
// oder Token nimmt (limitRole). Andere Personen behalten ihre Rolle.
func crewRole(ctx context.Context, uid, role string) string {
	c := crewOf(ctx)
	if c == nil || role == "" || uid != c.ActorID {
		return role
	}
	var rest []rbac.CrewMember
	for _, u := range c.others() {
		rest = append(rest, rbac.CrewMember{UserID: u.ID, Role: string(u.Role)})
	}
	return rbac.WithCrew(role, rest)
}

// asMember: dieselbe Anfrage, wie sie eine der gewählten Personen allein stellen würde.
func asMember(r *http.Request, u *users.User) *http.Request {
	ctx := context.WithValue(r.Context(), appCrewKey{}, (*appCrew)(nil))
	ctx = context.WithValue(ctx, "user", u)
	return r.WithContext(withAdminActorWay(ctx, u.ID, "", adminWayApp, r.URL.Path))
}

// crewAll: gilt check für jede gewählte Person? Ohne Team: für die Person der Anfrage.
func crewAll(r *http.Request, check func(*http.Request) bool) bool {
	c := crewOf(r.Context())
	if c == nil {
		return check(r)
	}
	for _, u := range c.Members {
		if !check(asMember(r, u)) {
			return false
		}
	}
	return true
}

// ── Sicht ───────────────────────────────────────────────────────────────────

// crewScope: die gemeinsame Sicht. And enthält die Sicht jeder Person (sightCond verlangt alle); die Felder außen sind
// der gemeinsame Teil für Stellen, die sie einzeln lesen.
func (h *Handler) crewScope(ctx context.Context, uid, own string, others []rbac.CrewMember,
	build func(context.Context, string, string) (*deptScope, error)) (*deptScope, error) {
	out := &deptScope{UserID: uid, All: true}
	blocked := map[string]bool{}
	var firstErr error
	for _, m := range append([]rbac.CrewMember{{UserID: uid, Role: own}}, others...) {
		mctx := ctx
		if act, ok := adminActorOf(ctx); ok && act.uid == uid && m.UserID != uid {
			mctx = withAdminActorWay(ctx, m.UserID, "", act.way, act.path)
		}
		s, err := build(mctx, m.UserID, m.Role)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if s == nil {
			continue
		}
		out.And = append(out.And, s)
		out.Locked = out.Locked || s.Locked
		out.Broken = out.Broken || s.Broken
		for _, id := range s.Blocked {
			blocked[id] = true
		}
		switch {
		case s.All:
		case out.All:
			out.All, out.Departments = false, append([]string{}, s.Departments...)
		default:
			out.Departments = slices.DeleteFunc(out.Departments, func(d string) bool { return !slices.Contains(s.Departments, d) })
		}
	}
	out.Blocked = idList(blocked)
	if len(out.And) == 0 {
		return nil, firstErr
	}
	return out, firstErr
}

// eachScope: verbindet die Bedingung jeder Person der gemeinsamen Sicht mit AND (Platzhalter fortlaufend ab $n+1).
func eachScope(s *deptScope, n int, one func(*deptScope, int) (string, []any)) (string, []any) {
	var parts []string
	var args []any
	for _, m := range s.And {
		if c, a := one(m, n+len(args)); c != "" {
			parts, args = append(parts, "("+c+")"), append(args, a...)
		}
	}
	return strings.Join(parts, " AND "), args
}

// crewSight: Anlagen im Bau – gesperrt, was für eine Person gesperrt ist; Mitglied nur, wo es alle sind.
func crewSight(list []constructionSight) constructionSight {
	out := list[0]
	out.Blocked = map[string]bool{}
	for _, s := range list {
		out.Broken = out.Broken || s.Broken
		for id, on := range s.Blocked {
			if on {
				out.Blocked[id] = true
			}
		}
	}
	all := func(get func(constructionSight) map[string]bool) map[string]bool {
		m := map[string]bool{}
		for id := range get(list[0]) {
			if !slices.ContainsFunc(list, func(s constructionSight) bool { return !get(s)[id] }) {
				m[id] = true
			}
		}
		return m
	}
	out.Member = all(func(s constructionSight) map[string]bool { return s.Member })
	out.Open = all(func(s constructionSight) map[string]bool { return s.Open })
	return out
}

// ── Anmeldung ───────────────────────────────────────────────────────────────

func (h *Handler) appTeamOn(ctx context.Context) bool {
	return h.appSetting(ctx, keyAppTeam, "0") == "1"
}

// appCrewless: Wege, die ein Team-Gerät ohne Auswahl aufrufen darf.
func appCrewless(r *http.Request) bool {
	return r.URL.Path == "/api/app/v1/me" || r.URL.Path == "/api/app/v1/crew"
}

type crewError struct {
	status    int
	code, msg string
}

func (e crewError) Error() string { return e.msg }

func (h *Handler) crewRequired(msg string) error {
	return crewError{http.StatusPreconditionRequired, "app_crew_required", msg}
}

// appCrewIn: der Kontext einer Anfrage vom Team-Gerät – mit der gewählten Mannschaft oder, wo das genügt, ohne Person.
func (h *Handler) appCrewIn(ctx context.Context, r *http.Request, d *appDeviceCtx, mfa bool) (context.Context, error) {
	if !h.appTeamOn(ctx) {
		return nil, crewError{http.StatusForbidden, "app_team_off", msgCrewOff}
	}
	if d.GroupID == "" || !d.LeadActive {
		return nil, crewError{http.StatusForbidden, "app_team_off", msgCrewNoGroup}
	}
	c, err := h.appCrewLoad(ctx, r, d, mfa)
	if err != nil {
		if errors.As(err, new(crewError)) && appCrewless(r) {
			return context.WithValue(context.WithValue(ctx, "user", &users.User{}), appDeviceKey{}, d), nil
		}
		return nil, err
	}
	ctx = context.WithValue(ctx, appCrewKey{}, c)
	u := *c.member(c.ActorID)
	u.Role = users.Role(crewRole(ctx, u.ID, string(u.Role)))
	ctx = context.WithValue(context.WithValue(ctx, "user", &u), appDeviceKey{}, d)
	return withAdminActorWay(ctx, u.ID, "", adminWayApp, r.URL.Path), nil
}

func (h *Handler) appCrewLoad(ctx context.Context, r *http.Request, d *appDeviceCtx, mfa bool) (*appCrew, error) {
	id := strings.ToLower(strings.TrimSpace(r.Header.Get("X-PDH-Crew")))
	if !bareUUIDRe.MatchString(id) {
		return nil, h.crewRequired(msgCrewRequired)
	}
	c := &appCrew{ID: id, Team: d.Team}
	var created time.Time
	var ids []string
	var gone bool // gewählte Person nicht mehr im Team
	err := h.db.QueryRow(ctx, `SELECT c.created_at, c.expires_at, array_agg(m.user_id::text ORDER BY m.pos),
			bool_or(NOT EXISTS (SELECT 1 FROM user_group_members g WHERE g.group_id = $3::uuid AND g.user_id = m.user_id))
		FROM app_crews c JOIN app_crew_members m ON m.crew_id = c.id
		WHERE c.id = $1::uuid AND c.device_id = $2::uuid GROUP BY c.id`, id, d.ID, d.GroupID).Scan(&created, &c.Expires, &ids, &gone)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, h.crewRequired(msgCrewRequired)
	}
	if err != nil {
		return nil, err
	}
	switch now := time.Now(); {
	case crewWasActive(r, created, c.Expires, now):
	case now.After(c.Expires):
		return nil, h.crewRequired("Die Auswahl ist abgelaufen. " + msgCrewRequired)
	case gone:
		return nil, h.crewRequired("Jemand gehört nicht mehr zum Team. " + msgCrewRequired)
	}
	if err := h.crewTFA(ctx, ids, mfa); err != nil {
		return nil, err
	}
	for _, uid := range ids {
		u, err := h.userByID(ctx, uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, h.crewRequired("Eine gewählte Person ist nicht mehr aktiv. " + msgCrewRequired)
		}
		if err != nil {
			return nil, err
		}
		if !h.crewRankOK(d, string(u.Role)) {
			return nil, h.crewRequired(crewName(u) + " kann an diesem Telefon nicht mehr gewählt werden. " + msgCrewRequired)
		}
		c.Members = append(c.Members, u)
	}
	c.ActorID = ids[0]
	if a := strings.ToLower(strings.TrimSpace(r.Header.Get("X-PDH-Actor"))); a != "" {
		if !c.has(a) {
			return nil, h.crewRequired("Diese Person ist nicht ausgewählt. " + msgCrewRequired)
		}
		c.ActorID = a
	}
	return c, nil
}

// crewWasActive: ein Schreibweg, der ohne Netz in der Zeit der Auswahl erfasst wurde.
func crewWasActive(r *http.Request, from, to, now time.Time) bool {
	if r.Method == http.MethodGet || now.Sub(from) > appStepsKeepDays*24*time.Hour {
		return false
	}
	at, err := time.Parse(time.RFC3339, r.Header.Get("X-PDH-Crew-At"))
	const slack = 5 * time.Minute // Uhr des Telefons
	return err == nil && !at.Before(from.Add(-slack)) && !at.After(to.Add(slack))
}

// crewTFA: mit zweitem Faktor handelt nur, wer ihn selbst hat – und nur auf einem damit freigegebenen Gerät.
func (h *Handler) crewTFA(ctx context.Context, ids []string, mfa bool) error {
	if !h.twoFactorOn(ctx) {
		return nil
	}
	full := map[string]bool{}
	if mfa {
		list, err := h.queryStrings(ctx, `SELECT user_id::text FROM user_totp WHERE user_id = ANY($1::uuid[]) AND confirmed_at IS NOT NULL`, ids)
		if err != nil {
			return err
		}
		for _, id := range list {
			full[id] = true
		}
	}
	for _, id := range ids {
		if full[id] {
			tfaFull(ctx, id)
		} else {
			tfaLimit(ctx, id)
		}
	}
	return nil
}

// crewRankOK: am Team-Gerät ist nur wählbar, wessen Rolle nicht höher ist als die der verantwortlichen Person. Sonst
// käme an fremde Rechte, wer eine Person bloß in die Gruppe des Teams aufnimmt.
func (h *Handler) crewRankOK(d *appDeviceCtx, role string) bool {
	return h.rbac.RoleLevel(rbac.BaseRole(role)) <= h.rbac.RoleLevel(d.LeadRole)
}

// crewPerson: eine Person des Teams in der Auswahl; OK = darf die App nutzen.
type crewPerson struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	OK   bool   `json:"ok"`
}

// crewPeople: die Personen des Teams, nach Name. Wer die App nicht nutzen darf, steht mit OK=false dabei.
func (h *Handler) crewPeople(ctx context.Context, d *appDeviceCtx) ([]crewPerson, error) {
	rows, err := h.db.Query(ctx, `SELECT u.id::text, u.first_name, u.last_name, u.username, u.role::text
		FROM user_group_members g JOIN users u ON u.id = g.user_id
		WHERE g.group_id = $1::uuid AND u.active AND NOT u.is_system_user AND NOT u.is_bot
		ORDER BY lower(u.last_name), lower(u.first_name), u.username`, d.GroupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []crewPerson{}
	for rows.Next() {
		var p crewPerson
		var first, last, username, role string
		if err := rows.Scan(&p.ID, &first, &last, &username, &role); err != nil {
			return nil, err
		}
		p.Name = displayUserName(first, last, username)
		p.OK = h.crewRankOK(d, role) && h.rbac.HasPermissionForUser(p.ID, role, permAppUse)
		out = append(out, p)
	}
	return out, rows.Err()
}

// appTeamMe: „team“ in GET /me – Name, wählbare Personen und die gültige Auswahl (nil bei persönlichen Geräten).
func (h *Handler) appTeamMe(r *http.Request) (map[string]any, error) {
	d := appDevice(r)
	if d == nil || d.Team == "" {
		return nil, nil
	}
	people, err := h.crewPeople(r.Context(), d)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"name": d.Team, "people": people, "max": appCrewMax, "crew": nil}
	if c := crewOf(r.Context()); c != nil {
		out["crew"] = crewJSON(c.ID, crewIDs(c.Members), c.Expires)
	}
	return out, nil
}

func crewJSON(id string, members []string, expires time.Time) map[string]any {
	return map[string]any{"id": id, "members": members, "expires_at": appTime(expires)}
}

// AppCrewAPI: POST /api/app/v1/crew.
func (h *Handler) AppCrewAPI(w http.ResponseWriter, r *http.Request) {
	d, ctx := appDevice(r), r.Context()
	if d == nil || d.Team == "" {
		appJSONErr(w, http.StatusForbidden, "app_no_permission", "Dieses Telefon ist kein Team-Gerät.")
		return
	}
	bad := func(msg string) { appJSONErr(w, http.StatusUnprocessableEntity, "app_invalid_input", msg) }
	if typ, id := appStepResult(r); typ == appStepCrew { // Antwort ging verloren
		var expires time.Time
		var ids []string
		if err := h.db.QueryRow(ctx, `SELECT c.expires_at, array_agg(m.user_id::text ORDER BY m.pos) FROM app_crews c
			JOIN app_crew_members m ON m.crew_id = c.id WHERE c.id = $1::uuid AND c.device_id = $2::uuid GROUP BY c.id`, id, d.ID).Scan(&expires, &ids); err != nil {
			appUnavailable(w, err, "crew", id, "app: auswahl lesen")
			return
		}
		terminalJSON(w, http.StatusOK, crewJSON(id, ids, expires))
		return
	}
	var in struct{ Members []string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, appBodyMax)).Decode(&in) != nil {
		bad("ungültige Daten")
		return
	}
	people, err := h.crewPeople(ctx, d)
	if err != nil {
		appUnavailable(w, err, "crew", "", "app: team lesen")
		return
	}
	may := map[string]bool{}
	for _, p := range people {
		may[p.ID] = p.OK
	}
	var ids []string
	for _, id := range in.Members {
		id = strings.ToLower(strings.TrimSpace(id))
		if !may[id] {
			bad("Eine gewählte Person gehört nicht zum Team oder darf die App nicht nutzen. Bitte neu wählen.")
			return
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > appCrewMax {
		bad(fmt.Sprintf("Bitte 1 bis %d Personen wählen.", appCrewMax))
		return
	}
	var id string
	var expires time.Time
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO app_crews (device_id, expires_at) VALUES ($1::uuid, now() + make_interval(secs => $2))
			RETURNING id::text, expires_at`, d.ID, appCrewHours.Seconds()).Scan(&id, &expires); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO app_crew_members (crew_id, user_id, pos)
			SELECT $1::uuid, x.id::uuid, x.pos FROM unnest($2::text[]) WITH ORDINALITY x(id, pos)`, id, ids)
		return err
	})
	if err != nil {
		appUnavailable(w, err, "crew", "", "app: auswahl speichern")
		return
	}
	appKeepOnce(r)
	appSetResult(r, appStepCrew, id)
	componentLog("app").Info().Str("device", d.ID).Str("team", d.Team).Strs("personen", ids).Msg("app: team-auswahl")
	terminalJSON(w, http.StatusOK, crewJSON(id, ids, expires))
}

// ── Vorgänge ────────────────────────────────────────────────────────────────

// crewWorkCan: am Vorgang gilt, was jede gewählte Person darf; dazukommen und herausnehmen, sobald es eine betrifft.
func (h *Handler) crewWorkCan(r *http.Request, c *appCrew, kind, id string) (appWorkPerms, error) {
	out := appWorkPerms{Access: appWorkOK, Start: true, Action: true, Comment: true, Step: true, Finish: true}
	for _, u := range c.Members {
		p, err := h.workCan(asMember(r, u), kind, id)
		if err != nil || !p.See() {
			return p, err
		}
		out.Closed = p.Closed
		out.Start, out.Action, out.Comment = out.Start && p.Start, out.Action && p.Action, out.Comment && p.Comment
		out.Step, out.Finish = out.Step && p.Step, out.Finish && p.Finish
		out.Join, out.Leave = out.Join || p.Join, out.Leave || p.Leave
	}
	out.Join, out.Leave = out.Join && out.Start, out.Leave && out.Start
	return out, nil
}

// crewJoin nimmt die gewählten Personen als zuständig auf (join) oder heraus. onlyWith: nur, wenn schon eine von ihnen
// zuständig ist (Beginnen eines Vorgangs, der anderen gehört, macht niemanden zuständig).
func (h *Handler) crewJoin(ctx context.Context, c *appCrew, ref, table, id string, join, onlyWith bool, may func(context.Context) error) error {
	now, err := assignees.List(ctx, h.db, ref, id)
	if err != nil {
		return err
	}
	if onlyWith && !slices.ContainsFunc(now, func(p string) bool { return c.has(p) }) {
		return nil
	}
	for _, u := range c.Members {
		if slices.Contains(now, u.ID) == join {
			continue
		}
		if err := h.joinRecord(ctx, ref, table, id, u.ID, c.ActorID, join, may); err != nil {
			return err
		}
	}
	return nil
}

// crewText: Maßnahme oder Kommentar samt den übrigen Beteiligten.
func crewText(ctx context.Context, text string) string {
	if c := crewOf(ctx); c != nil && text != "" {
		return actionnote.Append(text, "", crewNames(c.others()))
	}
	return text
}

// crewNote schreibt in den Verlauf, was vom Team-Gerät kam und für wen. Dieselbe Zeile steht höchstens alle 15 Minuten
// da (Checklisten bestehen aus vielen einzelnen Schritten).
func (h *Handler) crewNote(ctx context.Context, ref, id, what string) {
	c := crewOf(ctx)
	if c == nil || h.db == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	msg := fmt.Sprintf("Team-Gerät „%s“: %s – %s", c.Team, what, strings.Join(crewNames(c.Members), ", "))
	var again bool
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid AND origin_via = $3
		AND message = $4 AND created_at > now() - interval '15 minutes')`, ref, id, appCrewOrigin, msg).Scan(&again); err == nil && again {
		return
	}
	h.vorgHistory(ctx, ref, id, "work", "", "", "", msg, c.ActorID, appCrewOrigin, c.Team, crewIDs(c.Members))
}

var crewOpText = map[string]string{appOpStart: "Arbeit begonnen", appOpAction: "Maßnahme eingetragen", appOpComment: "Kommentar geschrieben",
	appOpStep: "Checkliste bearbeitet", appOpFinish: "abgeschlossen", appOpJoin: "als zuständig dazugekommen", appOpLeave: "nicht mehr zuständig"}

// ── Chat ────────────────────────────────────────────────────────────────────

// crewConvs: Unterhaltungen, die ein Team-Gerät zeigt – keine persönlichen, und nur wo alle Gewählten Mitglied sind.
func (h *Handler) crewConvs(ctx context.Context, c *appCrew) (map[string]bool, error) {
	list, err := h.queryStrings(ctx, `SELECT c.id::text FROM chat_conversations c JOIN chat_members m ON m.conversation_id = c.id
		WHERE c.kind <> 'direct' AND m.left_at IS NULL AND m.user_id = ANY($1::uuid[])
		GROUP BY c.id HAVING count(DISTINCT m.user_id) = $2`, crewIDs(c.Members), len(c.Members))
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, id := range list {
		out[id] = true
	}
	return out, nil
}

package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/vaultpeople"
	"pdh/internal/modules/tasks"
)

// Kennwort-Tresor, Etappe 3: Abgleich der Personen und Abteilungen (Entwurf 2026-12-29-kennwort-tresor-design.md,
// Abschnitt 7). Ein Durchgang liest Personen aus dem PDH und den Stand aus dem Tresor, lässt vaultpeople.Make planen, führt
// aus und misst nach. Gesperrt und entzogen wird nur an Konten, die in vault_people einer Person zugeordnet sind; gelöscht
// wird hier nie. Kennwörter kommen an keiner Stelle vor.

const (
	permVaultUse    = "vault.use"
	permVaultManage = "vault.manage"

	vaultSetPeople = "vault.people"  // Stand des Abgleichs (vaultPeopleState)
	vaultSetOrgKey = "vault.org_key" // Schlüssel der Organisation, versiegelt

	// vaultConsentRev: Fassung des Aufklärungstexts (vaultConsentText). Wer den Text ändert, vergibt eine neue; dann bestätigen
	// neue Personen die neue. Wer schon ein Konto hat, wird nicht ausgesperrt.
	vaultConsentRev  = "2026-12-29"
	vaultConsentText = "Die Hauptverwalter können dein Konto zurücksetzen und damit auch deinen persönlichen Tresor öffnen. Du bekommst dann eine E-Mail. Lege private Kennwörter besser woanders ab."

	vaultPeopleTick    = 20 * time.Second
	vaultPeopleEvery   = 15 * time.Minute
	vaultPeopleRetry   = time.Minute
	vaultPeopleTimeout = 100 * time.Second // je Anfrage an den Agenten
	vaultInviteMax     = 20                // Einladungen je Durchgang
	vaultLockAlarm     = 15 * time.Minute

	vaultLockHand  = "von Hand gesperrt" // Gründe, die nicht vom Abgleich kommen
	vaultLockThere = "im Tresor gesperrt"
)

// vaultOwner: Hauptverwalter, wie er beim Einrichten galt.
type vaultOwner struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

// vaultPeopleState: app_settings vault.people.
type vaultPeopleState struct {
	Org      string    `json:"org,omitempty"`
	OrgName  string    `json:"org_name,omitempty"`
	Checked  string    `json:"checked,omitempty"` // Version, deren Aufbau mit der Schnittstelle verglichen ist
	OKAt     time.Time `json:"ok_at,omitzero"`
	Err      string    `json:"err,omitempty"`
	ErrSince time.Time `json:"err_since,omitzero"`
	Halt     []string  `json:"halt,omitempty"`
	HeldLock int       `json:"held_lock,omitempty"` // so viele verlören auf einmal den Zugang …
	Held     []string  `json:"held,omitempty"`      // … diese Konten
	LocksOK  []string  `json:"locks_for,omitempty"` // für diese Konten bestätigt
	// Lost: wann das PDH einem Konto zuletzt ohne Rückfrage den Zugang genommen hat, gleich ob durch Sperren, Entziehen oder die
	// Gruppe; gemerkt vor dem Ausführen, 24 Stunden lang.
	Lost       map[string]time.Time        `json:"lost,omitempty"`
	Cands      map[string]vaultpeople.Cand `json:"cands,omitempty"` // je Person das Konto, um das es beim Zuordnen geht
	Stray      []vaultpeople.Stray         `json:"stray,omitempty"` // Mitglieder mit einer Kennung des PDH, aber ohne Person
	GroupBad   []string                    `json:"group_bad,omitempty"`
	NoShare    []string                    `json:"no_share,omitempty"`    // Gruppen ohne Sammlung
	Owners     int                         `json:"owners,omitempty"`      // „Owner“ in der Organisation
	OwnersOpen int                         `json:"owners_open,omitempty"` // … ohne zweiten Faktor
	Kept       int                         `json:"kept,omitempty"`        // … ausgeschieden, aber der letzte und deshalb nicht gesperrt (Plan.Keep)
	Orgs       int                         `json:"orgs,omitempty"`
	PolMiss    []string                    `json:"pol_miss,omitempty"` // Richtlinien, die im Tresor nicht wirken
	Told       map[string]time.Time        `json:"told,omitempty"`
}

func (h *Handler) vaultPeopleLoad(ctx context.Context) (s vaultPeopleState) {
	if h.db == nil {
		return s
	}
	_ = json.Unmarshal([]byte(h.appSetting(ctx, vaultSetPeople, "")), &s)
	return s
}

func (h *Handler) vaultPeopleSave(ctx context.Context, s vaultPeopleState) error {
	b, _ := json.Marshal(s)
	return h.setAppSetting(ctx, vaultSetPeople, string(b))
}

// vaultPerson: eine Zeile aus vault_people samt Person; auch Personen mit Recht, aber noch ohne Zeile.
type vaultPerson struct {
	RowID, Person, User, Name   string
	Email                       string // im PDH
	EmailTwice                  bool
	DeptID, Dept                string
	Gone                        string
	May                         bool
	ConsentAt                   *time.Time
	Account, Origin, VaultEmail string
	InvitedAt                   *time.Time
	MemberSeen                  bool
	Revoked                     string
	LockSince, LockedAt         *time.Time
	LockReason                  string
	TaskOpen                    bool
	RemindedAt                  *time.Time
	OldDeptID, OldDept          string
	Notes                       []string
	Err                         string
	Enabled, Registered, TwoFA  bool
	Recovery, App               bool
	Status, Role                *int
	LastActive, SeenAt          *time.Time
	LastOwner                   bool             // der letzte „Besitzer“ mit Zugang (nur auf der Seite der Person)
	Cand                        vaultpeople.Cand // Konto zum Zuordnen oder Übernehmen (ebenso)
}

// LockPending: Das Konto ist zu sperren, der Tresor zeigt es aber noch als offen.
func (p vaultPerson) LockPending() bool {
	return p.LockSince != nil && p.LockedAt == nil && !slices.Contains(p.Notes, string(vaultpeople.NoteMissing))
}

// vaultGoneSQL: warum eine Person ihr Konto nicht mehr haben soll (u = users, vp = vault_people); leer = aktiv. Abgelaufen wie
// users.Expired: vor heute (Ortstag, $1).
const vaultGoneSQL = `CASE WHEN u.id IS NULL THEN 'im PDH gelöscht' WHEN NOT u.active THEN 'im PDH deaktiviert'
	WHEN u.valid_until IS NOT NULL AND u.valid_until < $1::date THEN 'Zugang im PDH abgelaufen'
	WHEN u.is_bot OR u.is_system_user THEN 'kein persönliches Konto' ELSE '' END`

// vaultPersons liest die Personen des Tresors. where grenzt ein (Alias p), args ab $4.
func (h *Handler) vaultPersons(ctx context.Context, where string, args ...any) ([]vaultPerson, error) {
	q := `WITH p AS (SELECT COALESCE(vp.id::text, '') AS row_id, COALESCE(vp.person_id, u.id)::text AS person, COALESCE(u.id::text, '') AS user_id,
			COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username, vp.name, '') AS name,
			COALESCE(u.email, '') AS email,
			EXISTS (SELECT 1 FROM users o WHERE o.id <> u.id AND u.email <> '' AND lower(trim(o.email)) = lower(trim(u.email))) AS twice,
			COALESCE(u.department_id::text, '') AS dept_id, COALESCE(d.name, '') AS dept, ` + vaultGoneSQL + ` AS gone,
			(u.id IS NOT NULL AND NOT u.is_external AND u.role::text <> 'terminal' AND ` + permRecipientSQL("$2", "$3") + "\n" + `) AS may,
			vp.consent_at, COALESCE(vp.account_id, '') AS account, COALESCE(vp.origin, '') AS origin, COALESCE(vp.email, '') AS vault_email, vp.invited_at,
			COALESCE(vp.member_seen, false) AS member_seen, COALESCE(vp.revoked, '') AS revoked, vp.lock_since, vp.locked_at, COALESCE(vp.lock_reason, '') AS lock_reason,
			COALESCE(vp.task_open, false) AS task_open, vp.reminded_at, COALESCE(vp.dept_id::text, '') AS old_dept_id, COALESCE(vp.dept_name, '') AS old_dept,
			COALESCE(vp.notes, '{}') AS notes, COALESCE(vp.error, '') AS error, COALESCE(vp.enabled, false) AS enabled, COALESCE(vp.registered, false) AS registered,
			COALESCE(vp.twofa, false) AS twofa, COALESCE(vp.recovery, false) AS recovery, COALESCE(vp.app, false) AS app, vp.status, vp.role, vp.last_active, vp.seen_at
		FROM vault_people vp FULL OUTER JOIN users u ON u.id = vp.user_id LEFT JOIN departments d ON d.id = u.department_id)
		SELECT * FROM p WHERE (row_id <> '' OR (may AND gone = ''))` + where + ` ORDER BY lower(name), person`
	rows, err := h.db.Query(ctx, q, append([]any{listToday().Format(dayISO), h.permImpliers(permVaultUse), permVaultUse}, args...)...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (x vaultPerson, err error) {
		return x, row.Scan(&x.RowID, &x.Person, &x.User, &x.Name, &x.Email, &x.EmailTwice, &x.DeptID, &x.Dept, &x.Gone, &x.May, &x.ConsentAt, &x.Account, &x.Origin,
			&x.VaultEmail, &x.InvitedAt, &x.MemberSeen, &x.Revoked, &x.LockSince, &x.LockedAt, &x.LockReason, &x.TaskOpen, &x.RemindedAt, &x.OldDeptID, &x.OldDept,
			&x.Notes, &x.Err, &x.Enabled, &x.Registered, &x.TwoFA, &x.Recovery, &x.App, &x.Status, &x.Role, &x.LastActive, &x.SeenAt)
	})
}

func (h *Handler) vaultDepts(ctx context.Context) ([]vaultpeople.Dept, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM departments ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (d vaultpeople.Dept, err error) { return d, row.Scan(&d.ID, &d.Name) })
}

// vaultPeopleSum: Fingerabdruck von allem, was das PDH zum Abgleich beiträgt. Ändert er sich, läuft gleich ein Durchgang – so
// zählt jeder Weg, auf dem ein Konto deaktiviert, eine Abteilung gewechselt oder ein Recht entzogen wird. Er kommt immer aus
// dem Stand, mit dem zuletzt geplant wurde; was der Abgleich selbst schreibt, gehört nicht hinein.
func vaultPeopleSum(ps []vaultPerson, ds []vaultpeople.Dept, st vaultPeopleState, owners []vaultOwner) string {
	s := sha256.New()
	for _, p := range ps {
		if p.RowID != "" {
			fmt.Fprintln(s, p.Person, p.Email, p.EmailTwice, p.DeptID, p.Gone, p.May, p.ConsentAt != nil)
		}
	}
	fmt.Fprintln(s, ds, st.Org, owners)
	return hex.EncodeToString(s.Sum(nil))
}

func vaultPlanPeople(ps []vaultPerson, owners []vaultOwner) []vaultpeople.Person {
	var out []vaultpeople.Person
	for _, p := range ps {
		if p.RowID == "" {
			continue
		}
		out = append(out, vaultpeople.Person{User: p.Person, Email: vaultpeople.Email(p.Email), EmailTwice: p.EmailTwice, Dept: p.DeptID, Gone: p.Gone, May: p.May,
			Consent: p.ConsentAt != nil, Owner: slices.ContainsFunc(owners, func(o vaultOwner) bool { return o.ID == p.User }), Account: p.Account,
			Mail: vaultpeople.Email(p.VaultEmail), MemberSeen: p.MemberSeen, Revoked: p.Revoked, SeenOpen: p.Status != nil && *p.Status >= 0 && p.Registered && !p.TwoFA})
	}
	return out
}

var errVaultPeopleBusy = errors.New("Gerade läuft der Abgleich mit dem Tresor. Bitte gleich noch einmal versuchen.")

// vaultPeopleLock: immer nur ein Durchgang oder eine Handlung; wartet bis zu 20 Sekunden.
func (h *Handler) vaultPeopleLock(ctx context.Context) (func(), error) {
	for range 100 {
		if h.vaultPeopleMu.TryLock() {
			return h.vaultPeopleMu.Unlock, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return nil, errVaultPeopleBusy
}

func (h *Handler) vaultAgent(ctx context.Context, path string, body map[string]any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, vaultPeopleTimeout)
	defer cancel()
	return h.agentJSON(ctx, http.MethodPost, "/v1/vault/people"+path, body, out)
}

var errVaultNoAdmin = errors.New("Der Admin-Schlüssel des Tresors ist nicht lesbar. Bitte auf der Karte „Angaben übernehmen“ drücken.")

// vaultAccountDo: eine Handlung an einem Konto; der Agent misst nach.
func (h *Handler) vaultAccountDo(ctx context.Context, account, action string) error {
	token := h.vaultSecret(ctx, vaultSetAdmin)
	if token == "" {
		return errVaultNoAdmin
	}
	body := map[string]any{"admin_token": token, "account": account, "action": action}
	if action == "besitzer" { // die Rolle gilt in der Organisation, nicht am Konto
		body["org"] = h.vaultPeopleLoad(ctx).Org
	}
	return h.vaultAgent(ctx, "/account", body, nil)
}

// vaultStand liest den Stand und vergleicht ihn einmal je Version mit der Verwaltungsschnittstelle.
func (h *Handler) vaultStand(ctx context.Context, st *vaultPeopleState) (vaultpeople.Snapshot, error) {
	var out struct {
		Stand   vaultpeople.Snapshot `json:"stand"`
		Checked bool                 `json:"checked"`
	}
	err := h.vaultAgent(ctx, "", map[string]any{"org": st.Org}, &out)
	if err == nil && (st.Checked == "" || st.Checked != out.Stand.Version) {
		token := h.vaultSecret(ctx, vaultSetAdmin)
		if token == "" {
			return out.Stand, errVaultNoAdmin
		}
		err = h.vaultAgent(ctx, "", map[string]any{"org": st.Org, "admin_token": token}, &out)
		if err == nil && !out.Checked {
			err = errors.New("Der Stand des Tresors ließ sich nicht prüfen")
		}
		if err == nil {
			st.Checked = out.Stand.Version
		}
	}
	return out.Stand, err
}

// StartVaultPeople: der Abgleich im Hintergrund. Ohne eingerichteten Tresor geschieht nichts.
func (h *Handler) StartVaultPeople(ctx context.Context) {
	go func() {
		t := time.NewTicker(vaultPeopleTick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.vaultPeopleStep(ctx, time.Now())
			}
		}
	}()
}

// vaultPeopleReady: Der Tresor ist an, und dieser Server darf handeln.
func (h *Handler) vaultPeopleReady(ctx context.Context) bool {
	return h.db != nil && !h.Mirror().On && !h.MaintLocked() && h.driveAgentConfigured() && !inDocker() && h.vaultShown(ctx)
}

// vaultPeopleStep entscheidet, ob jetzt ein Durchgang dran ist: Es hat sich im PDH etwas geändert, eine Sperre steht aus, oder
// der letzte ist eine Viertelstunde her.
func (h *Handler) vaultPeopleStep(ctx context.Context, now time.Time) {
	if !h.vaultPeopleReady(ctx) {
		h.vaultPeopleWarn.Store("")
		return
	}
	ps, err := h.vaultPersons(ctx, "")
	ds, derr := h.vaultDepts(ctx)
	if err != nil || derr != nil {
		componentLog("tresor").Warn().Err(errors.Join(err, derr)).Msg("personen lesen")
		return
	}
	st := h.vaultPeopleLoad(ctx)
	sum := vaultPeopleSum(ps, ds, st, h.vaultRecordLoad(ctx).Owners)
	open := slices.ContainsFunc(ps, func(p vaultPerson) bool {
		return p.LockPending() || p.TaskOpen || p.Gone != "" && p.Account != "" && p.LockedAt == nil && p.LockSince == nil
	})
	h.vaultPeopleMu.Lock()
	last, lastSum := h.vaultPeopleAt, h.vaultPeopleHash
	open = open || h.vaultPeopleRest
	h.vaultPeopleMu.Unlock()
	if since := now.Sub(last); !h.vaultPeopleAgain.Load() && sum == lastSum && since < vaultPeopleEvery && (!open && st.Err == "" || since < vaultPeopleRetry) {
		return
	}
	if err := h.vaultPeopleRun(ctx, now); err != nil {
		componentLog("tresor").Warn().Str("fehler", plainErr(err)).Msg("abgleich der personen")
	}
}

// vaultPeopleRun: ein Durchgang mit Merken und Melden.
func (h *Handler) vaultPeopleRun(ctx context.Context, now time.Time) error {
	unlock, err := h.vaultPeopleLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	h.vaultPeopleAgain.Store(false) // was ab jetzt geschieht, braucht wieder einen eigenen Durchgang
	st := h.vaultPeopleLoad(ctx)
	h.vaultPeopleAt = now
	err = h.vaultPeopleRounds(ctx, &st, now)
	if err != nil {
		if st.Err == "" {
			st.ErrSince = now
		}
		st.Err = plainErr(err)
	} else {
		st.Err, st.ErrSince, st.OKAt = "", time.Time{}, now
	}
	ps, perr := h.vaultPersons(ctx, "")
	if perr == nil {
		h.vaultTasks(ctx, ps)
		h.vaultPeopleTell(ctx, &st, ps, now)
	}
	if serr := h.vaultPeopleSave(ctx, st); serr != nil {
		componentLog("tresor").Error().Err(serr).Msg("stand des abgleichs merken")
	}
	return err
}

// vaultPeopleRounds: planen, ausführen, nachmessen – höchstens viermal, danach noch einmal nur messen. Was nach dem Ausführen
// immer noch ansteht, hat nicht gewirkt und wird gemeldet statt wiederholt.
func (h *Handler) vaultPeopleRounds(ctx context.Context, st *vaultPeopleState, now time.Time) error {
	maps.DeleteFunc(st.Lost, func(_ string, at time.Time) bool { return now.Sub(at) >= 24*time.Hour })
	key := h.vaultSecret(ctx, vaultSetOrgKey)
	owners := h.vaultRecordLoad(ctx).Owners
	run := &vaultRunState{tried: map[string]bool{}}
	var fails []error
	h.vaultPeopleRest = false
	for round := 0; ; round++ {
		ps, err := h.vaultPersons(ctx, "")
		if err != nil {
			return err
		}
		ds, err := h.vaultDepts(ctx)
		if err != nil {
			return err
		}
		h.vaultPeopleHash = vaultPeopleSum(ps, ds, *st, owners)
		if err := h.vaultMarkGone(ctx, ps, now); err != nil {
			return err
		}
		snap, err := h.vaultStand(ctx, st)
		if err != nil {
			return errors.Join(append(fails, err)...)
		}
		if added, err := h.vaultAdopt(ctx, ps, snap); err != nil {
			return err
		} else if added {
			if ps, err = h.vaultPersons(ctx, ""); err != nil {
				return err
			}
		}
		plan := vaultpeople.Make(vaultpeople.Input{Snap: snap, Org: st.Org, Key: key != "", People: vaultPlanPeople(ps, owners), Depts: ds, LocksOK: st.LocksOK,
			Recent: slices.Collect(maps.Keys(st.Lost))})
		if len(plan.OKLeft) < len(st.LocksOK) {
			st.LocksOK = plan.OKLeft
		}
		if err := h.vaultMeasured(ctx, st, ps, snap, plan, now); err != nil {
			return err
		}
		if round == 4 {
			h.vaultPeopleRest = len(plan.Steps)+len(plan.Groups) > 0 // gleich weiter, nicht erst in einer Viertelstunde
			break
		}
		if len(plan.Lose) > 0 { // erst merken: Bricht der Durchgang ab, zählt es trotzdem
			if st.Lost == nil {
				st.Lost = map[string]time.Time{}
			}
			for _, id := range plan.Lose {
				st.Lost[id] = now
			}
			if err := h.vaultPeopleSave(ctx, *st); err != nil {
				return errors.Join(append(fails, err)...)
			}
		}
		did, errs := h.vaultExecute(ctx, st, key, ps, plan, run, now)
		fails = append(fails, errs...)
		if !did {
			break
		}
	}
	if len(fails) > 0 {
		return fails[0]
	}
	return nil
}

// vaultAdopt legt die Zeile einer Person wieder an, deren Kennung der Tresor kennt (z. B. nach einer zurückgespielten Sicherung des PDH).
func (h *Handler) vaultAdopt(ctx context.Context, ps []vaultPerson, snap vaultpeople.Snapshot) (bool, error) {
	row, taken := map[string]bool{}, map[string]bool{}
	for _, p := range ps {
		if p.RowID != "" {
			row[p.Person], taken[p.Account] = true, true
		}
	}
	var ids []string
	for _, m := range snap.Members {
		if vaultpeople.ValidID(m.External) && !row[m.External] && !taken[m.Account] {
			ids = append(ids, m.External)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	tag, err := h.db.Exec(ctx, `INSERT INTO vault_people (person_id, user_id, name) SELECT u.id, u.id, COALESCE(NULLIF(trim(u.first_name || ' ' || u.last_name), ''), u.username)
		FROM users u WHERE u.id = ANY($1::uuid[]) ON CONFLICT DO NOTHING`, ids)
	return err == nil && tag.RowsAffected() > 0, err
}

// vaultMarkGone merkt vor allem anderen, wessen Konto zu sperren ist: Auch wenn der Tresor gerade nicht antwortet, weiß der
// Alarm dann, seit wann.
func (h *Handler) vaultMarkGone(ctx context.Context, ps []vaultPerson, now time.Time) error {
	for _, p := range ps {
		if p.Account == "" || p.Gone == "" || p.LockSince != nil {
			continue
		}
		if _, err := h.db.Exec(ctx, `UPDATE vault_people SET lock_since = $2, lock_reason = $3, name = $4, updated_at = NOW() WHERE id = $1::uuid AND lock_since IS NULL`,
			p.RowID, now, p.Gone, p.Name); err != nil {
			return err
		}
	}
	return nil
}

// vaultMeasured schreibt den gemessenen Stand und was die Planung daraus schließt.
func (h *Handler) vaultMeasured(ctx context.Context, st *vaultPeopleState, ps []vaultPerson, snap vaultpeople.Snapshot, plan vaultpeople.Plan, now time.Time) error {
	acc, mem := map[string]vaultpeople.Account{}, map[string]vaultpeople.Member{}
	for _, a := range snap.Accounts {
		acc[a.ID] = a
	}
	st.Owners, st.OwnersOpen, st.Kept, st.Orgs = 0, 0, len(plan.Keep), len(snap.Orgs)
	for _, m := range snap.Members {
		mem[m.Account] = m
		if m.Role == vaultpeople.RoleOwner && m.Status == vaultpeople.StatusConfirmed && acc[m.Account].Enabled { // ein gesperrter hilft niemandem
			st.Owners++
			if !acc[m.Account].TwoFA {
				st.OwnersOpen++
			}
		}
	}
	st.PolMiss = vaultpeople.MissingPolicies(snap.Policies)
	st.Halt, st.HeldLock, st.Held, st.Stray, st.GroupBad, st.NoShare = plan.Halt, len(plan.Held), plan.Held, plan.Strays, plan.GroupBad, nil
	st.Cands = plan.Cands
	for _, o := range snap.Orgs {
		if o.ID == st.Org {
			st.OrgName = o.Name
		}
	}
	for _, g := range snap.OrgGroup {
		if len(g.Accounts) > 0 && g.Collections == 0 {
			st.NoShare = append(st.NoShare, g.Name)
		}
	}
	synced := plan.OrgHalt == "" && snap.Groups
	b := &pgx.Batch{}
	var moved []vaultPerson
	for _, p := range ps {
		if p.RowID == "" {
			continue
		}
		revoked, ok := plan.Revoked[p.Person]
		if !ok {
			revoked = p.Revoked
		}
		notes := []string{}
		for _, n := range plan.Notes[p.Person] {
			notes = append(notes, string(n))
		}
		a, has := acc[p.Account]
		if p.Account == "" || !has {
			b.Queue(`UPDATE vault_people SET notes = $2, name = $3, status = NULL, role = NULL, seen_at = $4 WHERE id = $1::uuid`, p.RowID, notes, p.Name, now)
			continue
		}
		m, is := mem[p.Account]
		var status, role *int
		if is {
			status, role = &m.Status, &m.Role
		}
		var active *time.Time
		if !a.LastSeen.IsZero() {
			active = &a.LastSeen
		}
		// Gesperrt ist, was der Tresor gesperrt zeigt. „task_open“ einmal je Ausscheiden und nur, wenn die Person die gemeinsamen
		// Kennwörter hatte – gleich, wer das Konto wann gesperrt hat.
		b.Queue(`UPDATE vault_people SET notes = $2, name = $3, enabled = $4, registered = $5, twofa = $6, recovery = $7, app = $8, status = $9, role = $10,
				last_active = $11, seen_at = $12, email = $13, member_seen = member_seen OR $14, revoked = $15,
				task_open = task_open OR ($16 AND NOT $4 AND NOT leave_noted AND (had_access OR $17)), had_access = had_access OR $17,
				leave_noted = $16 AND (leave_noted OR NOT $4),
				locked_at = CASE WHEN $4 THEN NULL ELSE COALESCE(locked_at, $12) END,
				lock_since = CASE WHEN $4 AND NOT $16 THEN NULL WHEN NOT $4 THEN COALESCE(lock_since, $12) ELSE lock_since END,
				lock_reason = CASE WHEN $4 AND NOT $16 THEN '' WHEN NOT $4 AND lock_reason = '' THEN '`+vaultLockThere+`' ELSE lock_reason END,
				reminded_at = CASE WHEN $4 THEN NULL ELSE reminded_at END
			WHERE id = $1::uuid`, p.RowID, notes, p.Name, a.Enabled, a.Registered, a.TwoFA, is && m.Recovery, a.App, status, role, active, now, a.Email, is, revoked, p.Gone != "",
			is && (m.Status == vaultpeople.StatusConfirmed || m.Status == vaultpeople.StatusConfirmed-128))
		if synced && !plan.Busy[p.DeptID] && !plan.Busy[p.OldDeptID] && p.Gone == "" && p.DeptID != p.OldDeptID {
			b.Queue(`UPDATE vault_people SET dept_id = NULLIF($2, '')::uuid, dept_name = $3 WHERE id = $1::uuid`, p.RowID, p.DeptID, p.Dept)
			if p.OldDeptID != "" && is && m.Status == vaultpeople.StatusConfirmed {
				moved = append(moved, p)
			}
		}
	}
	if err := h.db.SendBatch(ctx, b).Close(); err != nil {
		return err
	}
	for _, p := range moved {
		h.vaultTellMove(ctx, p, snap, ps)
	}
	return nil
}

// vaultRunState: was in diesem Durchgang schon versucht ist.
type vaultRunState struct {
	tried   map[string]bool
	invites int
	broken  bool // eine Einladung ging nicht hinaus: das Postfach ist gestört
}

// vaultExecute führt den Plan aus. did = es hat sich etwas getan, ein weiterer Blick lohnt.
func (h *Handler) vaultExecute(ctx context.Context, st *vaultPeopleState, key string, ps []vaultPerson, plan vaultpeople.Plan, run *vaultRunState, now time.Time) (did bool, errs []error) {
	row := map[string]vaultPerson{}
	for _, p := range ps {
		row[p.Person] = p
	}
	lg := componentLog("tresor")
	exec := func(sql string, args ...any) error {
		tag, err := h.db.Exec(ctx, sql, args...)
		if err == nil && tag.RowsAffected() == 0 {
			err = pgx.ErrNoRows
		}
		return err
	}
	note := func(s vaultpeople.Step, err error) {
		text := ""
		if err != nil {
			text = plainErr(err)
			errs = append(errs, err)
			lg.Warn().Str("person", s.User).Str("schritt", string(s.Kind)).Str("fehler", text).Msg("kennwort-tresor: abgleich")
		} else {
			did = true
			lg.Info().Str("person", s.User).Str("schritt", string(s.Kind)).Msg("kennwort-tresor: abgleich")
		}
		if _, e := h.db.Exec(ctx, `UPDATE vault_people SET error = $2 WHERE id = $1::uuid`, row[s.User].RowID, text); e != nil {
			errs = append(errs, e)
		}
	}
	send := func(steps []vaultpeople.Step, revoke bool) {
		if len(steps) == 0 {
			return
		}
		var ms []vaultpeople.ImportMember
		for _, s := range steps {
			ms = append(ms, vaultpeople.ImportMember{Email: s.Email, External: s.User, Revoke: revoke})
		}
		err := h.vaultAgent(ctx, "/import", map[string]any{"org": st.Org, "org_key": key, "members": ms}, nil)
		for _, s := range steps {
			note(s, err)
		}
	}
	var revoke, restore []vaultpeople.Step
	for _, s := range plan.Steps {
		if s.Kind == vaultpeople.StepInvite && (run.broken || run.invites >= vaultInviteMax) { // der Rest kommt beim nächsten Mal
			continue
		}
		k := string(s.Kind) + s.User
		if run.tried[k] {
			errs = append(errs, errors.New("Der Tresor hat eine Änderung angenommen, sie wirkt aber nicht"))
			continue
		}
		run.tried[k] = true
		p := row[s.User]
		switch s.Kind {
		case vaultpeople.StepLock:
			note(s, h.vaultAccountDo(ctx, s.Account, "sperren"))
		case vaultpeople.StepLink:
			note(s, exec(`UPDATE vault_people SET account_id = $2, origin = 'eingeladen', email = $3, updated_at = NOW() WHERE id = $1::uuid AND account_id IS NULL`, p.RowID, s.Account, s.Email))
		case vaultpeople.StepFirst:
			if err := exec(`UPDATE vault_people SET invited_at = $2, email = $3 WHERE id = $1::uuid AND account_id IS NULL AND consent_at IS NOT NULL`, p.RowID, now, s.Email); err != nil {
				note(s, err)
				continue
			}
			token := h.vaultSecret(ctx, vaultSetAdmin)
			var out struct {
				Account string `json:"account"`
			}
			err := h.vaultAgent(ctx, "/first", map[string]any{"admin_token": token, "email": s.Email}, &out)
			if err == nil {
				err = exec(`UPDATE vault_people SET account_id = $2, origin = 'eingeladen', updated_at = NOW() WHERE id = $1::uuid AND account_id IS NULL`, p.RowID, out.Account)
			}
			note(s, err)
		case vaultpeople.StepInvite:
			run.invites++
			err := exec(`UPDATE vault_people vp SET invited_at = $2, email = $3 FROM users u WHERE vp.id = $1::uuid AND u.id = vp.user_id AND u.active AND vp.consent_at IS NOT NULL`, p.RowID, now, s.Email)
			if err == nil {
				err = h.vaultAgent(ctx, "/import", map[string]any{"org": st.Org, "org_key": key,
					"members": []vaultpeople.ImportMember{{Email: s.Email, External: s.User}}}, nil)
				run.broken = err != nil
			}
			note(s, err)
		case vaultpeople.StepRevoke: // Grund vorher merken: Nach einem Abbruch sähe es sonst wie von Hand entzogen aus
			if err := exec(`UPDATE vault_people SET revoked = 'pdh', revoked_at = $2 WHERE id = $1::uuid`, p.RowID, now); err != nil {
				note(s, err)
				continue
			}
			revoke = append(revoke, s)
		case vaultpeople.StepRestore, vaultpeople.StepTag:
			restore = append(restore, s)
		}
	}
	for c := range slices.Chunk(revoke, 200) {
		send(c, true)
	}
	for c := range slices.Chunk(restore, 200) {
		send(c, false)
	}
	if len(plan.Groups) > 0 {
		var gs []vaultpeople.ImportGroup
		for _, g := range plan.Groups {
			if k := "gruppe" + g.External + strings.Join(g.Members, ","); !run.tried[k] {
				run.tried[k] = true
				gs = append(gs, g)
			}
		}
		if len(gs) < len(plan.Groups) {
			errs = append(errs, errors.New("Der Tresor übernimmt die Gruppen nicht wie erwartet"))
		}
		for c := range slices.Chunk(gs, 200) {
			if err := h.vaultAgent(ctx, "/import", map[string]any{"org": st.Org, "org_key": key, "groups": c}, nil); err != nil {
				errs = append(errs, err)
			} else {
				did = true
				lg.Info().Int("gruppen", len(c)).Msg("kennwort-tresor: abgleich")
			}
		}
	}
	return did, errs
}

// ── Aufgabe beim Ausscheiden ──────────────────────────────────────────────

// vaultTasks legt je Abteilung eine Aufgabe an, sobald ein Konto gesperrt ist: Ein Gerät ohne Netz behält seine Kopie der
// gemeinsamen Kennwörter. Sie nennt keine Namen.
func (h *Handler) vaultTasks(ctx context.Context, ps []vaultPerson) {
	if h.tasks == nil {
		return
	}
	depts := map[string][]vaultPerson{}
	for _, p := range ps {
		if p.TaskOpen && p.LockedAt != nil {
			depts[p.OldDeptID] = append(depts[p.OldDeptID], p)
		}
	}
	for dept, list := range depts {
		who := h.vaultDeptManagers(ctx, dept)
		title := "Gemeinsame Kennwörter ändern"
		if n := list[0].OldDept; n != "" {
			title = "Gemeinsame Kennwörter der Abteilung " + n + " ändern"
		}
		if _, err := h.tasks.Create(ctx, &tasks.CreateTaskInput{Title: title, Priority: tasks.PrioHigh, Assignees: who,
			Description: "Jemand mit Zugang zu den gemeinsamen Kennwörtern im Kennwort-Tresor ist ausgeschieden. Das Konto ist gesperrt. Ein Gerät ohne Netz behält aber seine Kopie. Bitte die gemeinsamen Kennwörter ändern und im Tresor eintragen."}, pdhSystemUserID); err != nil {
			componentLog("tresor").Error().Err(err).Msg("aufgabe zum ändern der kennwörter")
			continue
		}
		for _, p := range list {
			if _, err := h.db.Exec(ctx, `UPDATE vault_people SET task_open = false WHERE id = $1::uuid`, p.RowID); err != nil {
				componentLog("tresor").Error().Err(err).Msg("aufgabe merken")
			}
		}
	}
}

// vaultDeptManagers: wer sich um den Tresor einer Abteilung kümmert – vault.manage dort, sonst überall, höchstens fünf.
func (h *Handler) vaultDeptManagers(ctx context.Context, dept string) []string {
	ids := h.usersWithPerm(ctx, permVaultManage, "")
	var near, far []string
	for _, id := range ids {
		role, err := h.roleOf(ctx, id)
		if err != nil {
			continue
		}
		all, deps := h.rbac.Scope(id, role, permVaultManage)
		if all {
			far = append(far, id)
		} else if dept != "" && len(deps) > 0 && h.rbac.HasPermissionInDepartment(id, role, permVaultManage, []string{dept}) {
			near = append(near, id)
		}
	}
	if len(near) == 0 {
		near = far
	}
	return near[:min(len(near), 5)]
}

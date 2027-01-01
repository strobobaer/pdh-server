package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
	"pdh/internal/core/vaultpeople"
)

// Kennwort-Tresor: Seite „Kennwörter“ (eigener Zugang, vault.use) und „Tresor verwalten“ (vault.view, je Abteilung). Beide gibt
// es nur im neuen Rahmen und nur, solange der Tresor eingeschaltet ist (vaultOn).

const (
	vaultOwnURL   = "/kennwoerter"
	vaultAdminURL = "/kennwoerter/verwalten"
	vaultMethod   = "tresor-konto" // Verfahren der Kennwort-Bestätigung (ssoPasswordRules)
)

type vaultOnCache struct {
	at time.Time
	on bool
}

// vaultOn: vaultShown, eine halbe Minute gemerkt (fragt jede Seite für Menü und Kachel).
func (h *Handler) vaultOn(ctx context.Context) bool {
	if h.db == nil {
		return false
	}
	if c, ok := h.vaultOnAt.Load().(vaultOnCache); ok && time.Since(c.at) < 30*time.Second {
		return c.on
	}
	on := h.vaultShown(ctx)
	h.vaultOnAt.Store(vaultOnCache{time.Now(), on})
	return on
}

// vaultNoteText: Hinweise der Planung in Anwendersprache.
var vaultNoteText = map[vaultpeople.Note]string{
	vaultpeople.NoteNoEmail:   "Im PDH fehlt eine brauchbare E-Mail-Adresse.",
	vaultpeople.NoteTwice:     "Diese E-Mail-Adresse haben im PDH mehrere Personen.",
	vaultpeople.NoteForeign:   "Zu dieser Adresse gibt es im Tresor schon ein Konto, das das PDH nicht sicher zuordnen kann. Bitte prüfen und zuordnen.",
	vaultpeople.NoteMissing:   "Das zugeordnete Konto gibt es im Tresor nicht mehr.",
	vaultpeople.NoteLeft:      "Die Person hat die Organisation im Tresor verlassen oder wurde dort entfernt.",
	vaultpeople.NoteTwoFA:     "Der zweite Faktor fehlt. Ohne ihn gibt es keinen Zugang zu den gemeinsamen Kennwörtern.",
	vaultpeople.NoteHand:      "Der Zugang zu den gemeinsamen Kennwörtern wurde im Tresor von Hand entzogen.",
	vaultpeople.NoteStaysHigh: "Das Recht im PDH fehlt, im Tresor ist die Person aber Hauptverwalter. Bitte dort ändern.",
	vaultpeople.NoteLocked:    "Das Konto im Tresor ist gesperrt, die Person ist im PDH aktiv.",
	vaultpeople.NoteNoReset:   "Die Kontowiederherstellung ist nicht eingerichtet. Im Tresor bei der Organisation „Für Kontowiederherstellung registrieren“ wählen.",
	vaultpeople.NoteExtTwice:  "Im Tresor tragen mehrere Mitglieder die Kennung dieser Person. Bitte dort das falsche aus der Organisation entfernen. So lange bleibt die Gruppe der Abteilung, wie sie ist.",
	vaultpeople.NoteLoose:     "Ausgeschieden, das Konto im Tresor ist aber nicht zugeordnet und deshalb noch offen. Bitte prüfen und zuordnen, dann sperrt das PDH es.",
	vaultpeople.NoteOld:       "Zu dieser Adresse gibt es im Tresor das Konto einer ausgeschiedenen Person.",
	vaultpeople.NoteOther:     "Das Konto dieser Adresse gehört im Tresor einer anderen Person. Bitte die Adressen im PDH und im Tresor prüfen.",
	vaultpeople.NoteLastOwner: "Ausgeschieden, aber der letzte Hauptverwalter mit der Rolle „Besitzer“, der noch Zugang hat. Das PDH sperrt dieses Konto nicht von selbst. Mach zuerst jemand anderen zum Besitzer: auf der Seite dieser Person mit „Zum Besitzer machen“. Danach sperrt das PDH dieses Konto. Geht das nicht, das Konto hier sperren: Dann kann niemand mehr Personen bestätigen oder Konten wiederherstellen.",
	vaultpeople.NoteMail:      "Im PDH und im Tresor stehen verschiedene E-Mail-Adressen. Einladen und Zurückgeben warten, bis sie gleich sind.",
}

// NoteTexts: Hinweise zu einer Person.
func (p vaultPerson) NoteTexts() (out []string) {
	for _, n := range p.Notes {
		if t := vaultNoteText[vaultpeople.Note(n)]; t != "" {
			out = append(out, t)
		}
	}
	if p.Err != "" {
		out = append(out, p.Err)
	}
	return out
}

func (p vaultPerson) has(n vaultpeople.Note) bool { return slices.Contains(p.Notes, string(n)) }

// State: Stand in einem Wort und Farbe des Schilds.
func (p vaultPerson) State() (label, class string) {
	switch {
	case p.has(vaultpeople.NoteMissing):
		return "Konto fehlt", "b-red"
	case p.LockPending() && p.has(vaultpeople.NoteLastOwner):
		return "wartet auf Entscheidung", "b-red"
	case p.LockPending():
		return "wird gesperrt", "b-red"
	case p.LockedAt != nil:
		return "gesperrt", "b-gray"
	case p.Account == "" && p.Gone != "":
		return "ausgeschieden", "b-gray"
	case p.Account == "" && p.ConsentAt == nil:
		return "nicht begonnen", "b-gray"
	case p.Account == "":
		return "wartet auf Einladung", "b-amber"
	case !p.Registered:
		return "eingeladen", "b-amber"
	case p.Status == nil:
		return "nur eigenes Konto", "b-amber"
	case *p.Status < 0:
		return "Zugang entzogen", "b-red"
	case *p.Status == vaultpeople.StatusInvited:
		return "Einladung annehmen", "b-amber"
	case *p.Status == vaultpeople.StatusAccepted:
		return "wartet auf Bestätigung", "b-amber"
	}
	return "eingerichtet", "b-green"
}

func (p vaultPerson) StateLabel() string { l, _ := p.State(); return l }
func (p vaultPerson) StateClass() string { _, c := p.State(); return c }

// Confirmed: Die Person hat Zugang zu den gemeinsamen Kennwörtern.
func (p vaultPerson) Confirmed() bool {
	return p.Enabled && p.Status != nil && *p.Status == vaultpeople.StatusConfirmed
}

func (p vaultPerson) RoleLabel() string {
	switch {
	case p.Role == nil:
		return ""
	case *p.Role == vaultpeople.RoleOwner:
		return "Hauptverwalter (Besitzer)"
	case *p.Role == vaultpeople.RoleAdmin:
		return "Hauptverwalter (Administrator)"
	}
	return "Mitglied"
}

// Open: Hier ist etwas zu tun.
func (p vaultPerson) Open() bool {
	return len(p.Notes) > 0 || p.Err != "" || p.LockPending() || p.LockedAt == nil && (p.Account == "" && p.ConsentAt != nil && p.Gone == "" || p.Status != nil && *p.Status == vaultpeople.StatusAccepted)
}

func (p vaultPerson) dept() string {
	if p.DeptID != "" {
		return p.DeptID
	}
	return p.OldDeptID
}

func (p vaultPerson) DeptName() string {
	if p.Dept != "" {
		return p.Dept
	}
	return p.OldDept
}

func vaultDay(t *time.Time) string {
	if t == nil {
		return "–"
	}
	return t.Local().Format("02.01.2006 15:04")
}

func (p vaultPerson) ConsentText() string { return vaultDay(p.ConsentAt) }
func (p vaultPerson) InvitedText() string { return vaultDay(p.InvitedAt) }
func (p vaultPerson) LockedText() string  { return vaultDay(p.LockedAt) }
func (p vaultPerson) ActiveText() string  { return vaultDay(p.LastActive) }
func (p vaultPerson) SeenText() string    { return vaultDay(p.SeenAt) }

// ── Eigener Zugang ────────────────────────────────────────────────────────

type vaultStep struct {
	Title, Text string
	Done        bool
	Now         bool // hier geht es weiter
}

type VaultOwnData struct {
	BaseData
	Off                 bool // Tresor nicht eingerichtet: nur der Hinweis
	Me                  vaultPerson
	Steps               []vaultStep
	Consent, ConsentRev string
	URL                 string
	QR                  template.HTML
	Outside             bool // auch von unterwegs erreichbar (vault_cf.go)
	Halt                bool // Einladungen ruhen gerade
	Mirror              bool
	Msg, Err            string
}

func vaultSteps(p vaultPerson) []vaultStep {
	st := []vaultStep{
		{Title: "Aufklärung lesen und bestätigen", Text: "Erst danach verschickt das PDH die Einladung.", Done: p.ConsentAt != nil},
		{Title: "Einladung erhalten", Text: "Sie kommt per E-Mail vom Kennwort-Tresor, meist innerhalb einer Minute. Bitte auch im Spam-Ordner nachsehen.", Done: p.Account != ""},
		{Title: "Konto anlegen und zweiten Faktor einrichten", Text: "Dem Link in der E-Mail folgen, ein Master-Kennwort mit mindestens 14 Zeichen wählen und die Einladung annehmen. Als zweiten Faktor schickt der Tresor zuerst Codes per E-Mail. Besser ist eine App: im Tresor unter Einstellungen › Sicherheit › Zwei-Faktor-Authentifizierung.",
			Done: p.Registered && p.TwoFA && p.Status != nil && (*p.Status > 0 || *p.Status == -126 || *p.Status == -127)},
		{Title: "Bestätigung durch einen Hauptverwalter", Text: "Er vergleicht mit dir den Fingerabdruck deines Kontos (Einstellungen › Mein Konto). Erst dann siehst du die gemeinsamen Kennwörter.", Done: p.Confirmed()},
		{Title: "App oder Browser-Erweiterung verbinden", Text: "Dort zuerst „Selbst gehostet“ wählen und die Adresse des Tresors eintragen, dann anmelden.", Done: p.App},
	}
	for i := range st {
		if !st[i].Done {
			st[i].Now = true
			break
		}
	}
	return st
}

func (h *Handler) vaultOwnMay(w http.ResponseWriter, r *http.Request, perm string) bool {
	if !h.vaultOn(r.Context()) {
		http.NotFound(w, r)
		return false
	}
	return h.vaultPageMay(w, r, perm)
}

func (h *Handler) vaultPageMay(w http.ResponseWriter, r *http.Request, perm string) bool {
	if !h.hasPerm(r, perm) {
		refuseText(w, r, http.StatusForbidden, tr(h.requestLang(r), "Dir fehlt das Recht für diese Seite."))
		return false
	}
	return true
}

// vaultPageOff: Ohne eingerichteten Tresor kommt statt der Seite ein verständlicher Hinweis im Rahmen (weiter mit 404). Das Recht zählt
// zuerst: Wer die Seite nicht öffnen dürfte, erfährt nicht, ob es einen Tresor gibt.
func (h *Handler) vaultPageOff(w http.ResponseWriter, r *http.Request, perm, tpl, page string, b *BaseData, data any) bool {
	if h.vaultOn(r.Context()) || !h.hasPerm(r, perm) {
		return false
	}
	attachAreaFrame(b, &areaFrame{Key: page, Acts: pageActs{Std: defaultStd(b, tplListe)}})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	h.render(w, tpl, data)
	return true
}

// VaultOwnPage: GET /kennwoerter.
func (h *Handler) VaultOwnPage(w http.ResponseWriter, r *http.Request) {
	off := VaultOwnData{BaseData: h.baseData(r, "vault", "Kennwörter", "Kennwörter"), Off: true}
	if h.vaultPageOff(w, r, permVaultUse, "vault_own", "vault", &off.BaseData, &off) || !h.vaultPageMay(w, r, permVaultUse) {
		return
	}
	ctx := r.Context()
	d := VaultOwnData{BaseData: h.baseData(r, "vault", "Kennwörter", "Kennwörter"), Consent: vaultConsentText, ConsentRev: vaultConsentRev, Mirror: h.Mirror().On,
		Msg: r.URL.Query().Get("msg"), Err: r.URL.Query().Get("err")}
	ps, err := h.vaultPersons(ctx, " AND user_id = $4", getUser(r).ID)
	if err != nil {
		componentLog("tresor").Error().Err(err).Msg("eigener zugang")
		d.Err = h.errText(r, err)
	} else if len(ps) == 1 {
		d.Me = ps[0]
	}
	d.Steps = vaultSteps(d.Me)
	st := h.vaultPeopleLoad(ctx)
	rec := h.vaultRecordLoad(ctx)
	first := st.Org == "" && slices.ContainsFunc(rec.Owners, func(o vaultOwner) bool { return o.ID == d.Me.User }) // Hauptverwalter kommen vor der Organisation
	d.Halt = d.Me.ConsentAt != nil && d.Me.Account == "" && len(st.Halt) > 0 && !first
	d.URL, d.Outside = "https://"+rec.Name, h.vaultOutsideOn(ctx)
	if svg, err := qrSVG(d.URL); err == nil {
		d.QR = template.HTML(svg) //nolint:gosec // eigener Zeichner
	}
	h.vaultFrame(r, &d.BaseData, "vault", []ribbonItem{{Key: "vault-open", Label: tr(d.Lang, "Tresor öffnen"), Icon: "ti-external-link", Href: d.URL, Blank: true, Primary: true,
		Tip: tr(d.Lang, "Öffnet den Kennwort-Tresor in einem neuen Fenster")}})
	h.render(w, "vault_own", d)
}

// VaultConsentWeb: POST /kennwoerter/aufklaerung – die Person bestätigt die Aufklärung; danach lädt der Abgleich sie ein.
func (h *Handler) VaultConsentWeb(w http.ResponseWriter, r *http.Request) {
	if !h.vaultOwnMay(w, r, permVaultUse) {
		return
	}
	u := getUser(r)
	back := func(key, msg string) {
		http.Redirect(w, r, vaultOwnURL+"?"+url.Values{key: {tr(h.requestLang(r), msg)}}.Encode(), http.StatusSeeOther)
	}
	switch {
	case h.Mirror().On:
		back("err", mirrorReadOnlyMsg)
		return
	case r.PostFormValue("gelesen") != "1" || r.PostFormValue("fassung") != vaultConsentRev:
		back("err", "Bitte den Hinweis lesen und das Häkchen setzen.")
		return
	}
	name := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if _, err := h.db.Exec(r.Context(), `INSERT INTO vault_people (person_id, user_id, name, consent_at, consent_rev) VALUES ($1::uuid, $1::uuid, $2, NOW(), $3)
		ON CONFLICT (person_id) DO UPDATE SET consent_at = COALESCE(vault_people.consent_at, NOW()),
			consent_rev = CASE WHEN vault_people.consent_at IS NULL THEN EXCLUDED.consent_rev ELSE vault_people.consent_rev END, updated_at = NOW()`, u.ID, name, vaultConsentRev); err != nil {
		componentLog("tresor").Error().Err(err).Msg("aufklärung merken")
		back("err", h.errText(r, err))
		return
	}
	componentLog("tresor").Info().Str("person", u.ID).Str("fassung", vaultConsentRev).Msg("kennwort-tresor: aufklärung bestätigt")
	h.vaultKick()
	back("msg", "Danke. Die Einladung ist unterwegs, sobald der Tresor bereit ist.")
}

// vaultKick stößt einen Durchgang an; die Seite wartet nicht darauf.
func (h *Handler) vaultKick() {
	h.vaultPeopleAgain.Store(true) // läuft gerade einer, folgt danach noch einer
	if h.vaultKickHook != nil {
		h.vaultKickHook()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if h.vaultPeopleReady(ctx) {
			if err := h.vaultPeopleRun(ctx, time.Now()); err != nil {
				componentLog("tresor").Warn().Str("fehler", plainErr(err)).Msg("abgleich der personen")
			}
		}
	}()
}

// ── Verwalten ─────────────────────────────────────────────────────────────

type VaultPeopleData struct {
	BaseData
	Off                   bool // Tresor nicht eingerichtet: nur der Hinweis
	Rows                  []vaultPerson
	Total, Ready, Waiting int
	Locked, OpenCount     int
	Only                  bool // nur offene
	St                    vaultPeopleState
	Alarm                 string
	OKText                string
	Rec                   vaultRecord
	CanAct, CanAdmin      bool
	CanManage             bool
	All                   bool          // sieht alle Abteilungen: auch Meldungen zum ganzen Tresor
	Candidates            []vaultPerson // mögliche Hauptverwalter
	Held                  []vaultPerson // verlören auf einmal den Zugang
	HeldSum               string        // … genau diese
	Mirror                bool
	Msg, Err              string
}

// IsOwner: als Hauptverwalter gewählt.
func (d VaultPeopleData) IsOwner(id string) bool {
	return slices.ContainsFunc(d.Rec.Owners, func(o vaultOwner) bool { return o.ID == id })
}

type VaultPersonData struct {
	BaseData
	P            vaultPerson
	Role         string
	Acts         []vaultAct
	NeedPassword bool
	LoginHint    string
	Mirror       bool
	Msg, Err     string
}

// vaultScope: die Personen, die jemand auf „Tresor verwalten“ sieht.
func (h *Handler) vaultScope(r *http.Request) (all bool, deps []string, err error) {
	all, deps, ok, err := h.permScopeOf(r.Context(), getUser(r), permVaultView)
	if err != nil || !ok {
		return false, nil, err
	}
	return all, deps, nil
}

func (h *Handler) vaultVisible(r *http.Request) ([]vaultPerson, bool, error) {
	all, deps, err := h.vaultScope(r)
	if err != nil {
		return nil, false, err
	}
	ps, err := h.vaultPersons(r.Context(), "")
	if err != nil || all {
		return ps, all, err
	}
	return slices.DeleteFunc(ps, func(p vaultPerson) bool { return !slices.Contains(deps, p.dept()) }), false, nil
}

// vaultMayAll: Recht in allen Abteilungen. Die Stammabteilung eines Administrators ist auch hier eine Grenze.
func (h *Handler) vaultMayAll(r *http.Request, perm string) bool {
	if !h.hasPermEverywhere(r, perm) {
		return false
	}
	all, _, ok, err := h.permScopeOf(r.Context(), getUser(r), perm)
	return err == nil && ok && all
}

// vaultMayPerson: Recht an einer Person; ohne Abteilung nur, wer es überall hat – wie in der Liste.
func (h *Handler) vaultMayPerson(r *http.Request, perm string, p vaultPerson) bool {
	if p.dept() == "" {
		return h.vaultMayAll(r, perm)
	}
	return h.hasPermIn(r, perm, []string{p.dept()})
}

// VaultPeoplePage: GET /kennwoerter/verwalten.
func (h *Handler) VaultPeoplePage(w http.ResponseWriter, r *http.Request) {
	off := VaultPeopleData{BaseData: h.baseData(r, "vault-admin", "Tresor verwalten", "Tresor verwalten"), Off: true}
	if h.vaultPageOff(w, r, permVaultView, "vault_people", "vault-admin", &off.BaseData, &off) || !h.vaultPageMay(w, r, permVaultView) {
		return
	}
	ctx := r.Context()
	d := VaultPeopleData{BaseData: h.baseData(r, "vault-admin", "Tresor verwalten", "Tresor verwalten"), Mirror: h.Mirror().On, Only: r.URL.Query().Get("offen") == "1",
		Msg: r.URL.Query().Get("msg"), Err: r.URL.Query().Get("err"), CanAct: h.vaultMayAct(r), CanAdmin: h.vaultMayAll(r, permVaultAdmin), CanManage: h.hasPerm(r, permVaultManage),
		St: h.vaultPeopleLoad(ctx), Rec: h.vaultRecordLoad(ctx)}
	ps, all, err := h.vaultVisible(r)
	if err != nil {
		componentLog("tresor").Error().Err(err).Msg("personen anzeigen")
		d.Err = h.errText(r, err)
	}
	d.All = all
	for _, p := range ps {
		d.Total++
		switch {
		case p.LockedAt != nil:
			d.Locked++
		case p.Confirmed():
			d.Ready++
		case p.Status != nil && *p.Status == vaultpeople.StatusAccepted:
			d.Waiting++
		}
		if p.Open() {
			d.OpenCount++
		}
		if !d.Only || p.Open() {
			d.Rows = append(d.Rows, p)
		}
		if slices.Contains(d.St.Held, p.Account) {
			d.Held = append(d.Held, p)
		}
		if d.CanAct && p.May && p.Gone == "" && vaultpeople.Email(p.Email) != "" && !p.EmailTwice {
			d.Candidates = append(d.Candidates, p)
		}
	}
	if all {
		d.Alarm = vaultPeopleAlarm(d.St, ps, time.Now())
	}
	d.OKText, d.HeldSum = vaultTime(d.St.OKAt), vaultHeldSum(d.St)
	l := func(s string) string { return tr(d.Lang, s) }
	run := ribbonItem{Key: "vault-run", Label: l("Abgleich jetzt"), Icon: "ti-refresh", Post: vaultAdminURL + "/aktion/abgleich", Tip: l("Personen und Abteilungen mit dem Tresor abgleichen")}
	if !d.CanManage {
		run.Post, run.Why = "", l("Dafür fehlt dir das Recht „Zugänge der Personen verwalten“.")
	}
	only := ribbonItem{Key: "vault-open-only", Label: l("Nur offene Punkte"), Icon: "ti-filter", Href: vaultAdminURL + "?offen=1", On: d.Only}
	if d.Only {
		only.Href = vaultAdminURL
	}
	h.vaultFrame(r, &d.BaseData, "vault-admin", []ribbonItem{run, only})
	h.render(w, "vault_people", d)
}

// vaultHeldSum: Prüfsumme der angehaltenen Konten. Bestätigt wird, was die Seite gezeigt hat.
func vaultHeldSum(st vaultPeopleState) string {
	if len(st.Held) == 0 {
		return ""
	}
	s := sha256.Sum256([]byte(strings.Join(st.Held, "\n")))
	return hex.EncodeToString(s[:16])
}

// vaultFrame: Menüband der beiden Seiten.
func (h *Handler) vaultFrame(r *http.Request, b *BaseData, page string, items []ribbonItem) {
	l := func(s string) string { return tr(b.Lang, s) }
	pages := ribbonGroup{Label: l("Kennwörter")}
	if h.hasPerm(r, permVaultUse) {
		pages.Items = append(pages.Items, ribbonItem{Key: "vault", Label: l("Mein Zugang"), Icon: "ti-lock-password", Href: vaultOwnURL, On: page == "vault"})
	}
	if h.hasPerm(r, permVaultView) {
		pages.Items = append(pages.Items, ribbonItem{Key: "vault-admin", Label: l("Tresor verwalten"), Icon: "ti-users", Href: vaultAdminURL, On: page == "vault-admin"})
	}
	attachAreaFrame(b, &areaFrame{Key: page, Acts: pageActs{Std: defaultStd(b, tplListe), Band: []ribbonGroup{{Label: l("Tresor"), Items: items}, pages}}})
}

// vaultAct: eine Handlung an einer Person.
type vaultAct struct {
	Key, Label, Icon, Text string
	Confirm                string
	Konto                  string // das Konto, dem die Handlung gilt; der Server führt sie nur an genau diesem aus
	Mail                   string // … und seine Adresse, wenn es noch nicht zugeordnet ist
	Why                    string // ausgegraut mit Grund
	Password               bool
	Danger                 bool
}

// vaultActsFor: vaultActs mit den Rechten der angemeldeten Person. Einen Besitzer ernennt nur, wer den Tresor ohne
// Abteilungsgrenze verwaltet, und nie sich selbst: Besitzer sehen alle gemeinsamen Kennwörter und können Konten zurücksetzen.
func (h *Handler) vaultActsFor(r *http.Request, p vaultPerson) []vaultAct {
	owner := ""
	switch {
	case !h.vaultMayAll(r, permVaultAdmin):
		owner = "Dafür brauchst du das Recht „Kennwort-Tresor: Bereichsadministrator“ ohne Abteilungsgrenze."
	case getUser(r).ID == p.User:
		owner = "Dich selbst kannst du nicht zum Besitzer machen. Das macht ein anderer Bereichsadministrator."
	}
	return vaultActs(p, h.vaultMayPerson(r, permVaultManage, p), h.vaultMayPerson(r, permVaultAdmin, p), owner)
}

// vaultActs: was an dieser Person gerade geht. Dieselbe Liste prüft der Server beim Ausführen. owner: warum die angemeldete
// Person keinen Besitzer ernennen darf; "" = sie darf.
func vaultActs(p vaultPerson, manage, admin bool, owner string) (out []vaultAct) {
	need := func(ok bool) string {
		if ok {
			return ""
		}
		return "Dafür fehlt dir das Recht."
	}
	m, a := need(manage), need(admin)
	if p.Role != nil && *p.Role <= vaultpeople.RoleAdmin { // Hauptverwalter fasst nur der Bereichsadministrator an
		m = a
	}
	alive := p.Account != "" && !p.has(vaultpeople.NoteMissing)
	open := alive && p.LockedAt == nil
	defer func() {
		for i := range out {
			if out[i].Konto == "" {
				out[i].Konto = p.Account
			}
		}
	}()
	if p.Gone == "" && p.Cand.Account != "" && p.May && p.has(vaultpeople.NoteForeign) {
		out = append(out, vaultAct{Key: "zuordnen", Label: "Konto zuordnen", Icon: "ti-link", Why: m, Konto: p.Cand.Account, Mail: p.Cand.Email,
			Text:    "Im Tresor gibt es schon ein Konto, das vermutlich dieser Person gehört. Bitte mit ihr klären, dass es ihres ist.",
			Confirm: "Gehört das Konto im Tresor wirklich dieser Person? Danach sperrt das PDH es, wenn sie ausscheidet."})
	}
	if p.Gone != "" && p.Cand.Account != "" && p.has(vaultpeople.NoteLoose) {
		out = append(out, vaultAct{Key: "zuordnen", Label: "Konto zuordnen", Icon: "ti-link", Why: m, Konto: p.Cand.Account, Mail: p.Cand.Email,
			Text:    "Im Tresor ist ein Konto noch offen, das vermutlich dieser ausgeschiedenen Person gehört. Nach dem Zuordnen sperrt das PDH es.",
			Confirm: "Gehört das Konto im Tresor wirklich dieser Person? Das PDH sperrt es dann gleich."})
	}
	if p.Gone == "" && p.May && p.Cand.Account != "" && p.has(vaultpeople.NoteOld) {
		out = append(out, vaultAct{Key: "uebernehmen", Label: "Früheres Konto übernehmen", Icon: "ti-link", Why: a, Password: true, Konto: p.Cand.Account, Mail: p.Cand.Email,
			Text:    "Für jemanden, der wieder da ist und im PDH ein neues Konto hat: Das alte Konto im Tresor wird entsperrt und gehört dann dieser Person, samt persönlichem Tresor. Was jemand von Hand gesperrt oder entzogen hat, bleibt so. Bitte sicher klären, dass es derselbe Mensch ist.",
			Confirm: "Ist es wirklich derselbe Mensch?"})
	}
	if p.Gone == "" && p.May && (p.has(vaultpeople.NoteMissing) || p.has(vaultpeople.NoteLeft) || open && !p.Registered && p.Origin == "eingeladen") {
		again := vaultAct{Key: "erneut", Label: "Erneut einladen", Icon: "ti-mail-forward", Why: m, Text: "Verschickt die Einladung noch einmal."}
		if open && !p.Registered && p.Status != nil && !p.has(vaultpeople.NoteLeft) { // die Einladung in die Organisation kann nur der Tresor erneuern
			again.Text, again.Why = "", "Das geht nur im Tresor: Ein Hauptverwalter wählt dort bei der Organisation unter Mitglieder „Einladung erneut senden“."
		}
		out = append(out, again)
	}
	if open && p.Gone == "" && p.Revoked == vaultpeople.RevokedHand && p.has(vaultpeople.NoteHand) {
		out = append(out, vaultAct{Key: "zurueck", Label: "Zugang zurückgeben", Icon: "ti-user-check", Why: m, Text: "Gibt den Zugang zu den gemeinsamen Kennwörtern zurück."})
	}
	if open && p.Gone == "" && p.May && p.Registered && p.Confirmed() && p.Role != nil && *p.Role != vaultpeople.RoleOwner {
		if owner == "" && !p.TwoFA {
			owner = "Zuerst muss die Person im Tresor einen zweiten Faktor einrichten."
		}
		out = append(out, vaultAct{Key: "besitzer", Label: "Zum Besitzer machen", Icon: "ti-crown", Why: owner, Password: true,
			Text:    "Gibt dieser Person im Tresor die Rolle „Besitzer“. Sie sieht dann alle gemeinsamen Kennwörter, bestätigt Personen und kann Konten zurücksetzen, also auch persönliche Tresore öffnen. Zurücknehmen kann das nur ein Besitzer im Tresor.",
			Confirm: "Diese Person wirklich zum Besitzer des Tresors machen?"})
	}
	if open && p.Registered {
		out = append(out, vaultAct{Key: "abmelden", Label: "Überall abmelden", Icon: "ti-logout", Why: m, Text: "Beendet alle Sitzungen, z. B. bei einem verlorenen Gerät. Die Person meldet sich danach neu an.",
			Confirm: "Alle Geräte dieser Person vom Tresor abmelden?"})
	}
	if open {
		ask := "Das Konto dieser Person im Tresor sperren?"
		if p.LastOwner {
			ask = "Das ist der letzte Hauptverwalter mit der Rolle „Besitzer“. Danach kann niemand mehr Personen bestätigen oder Konten wiederherstellen. Trotzdem sperren?"
		}
		out = append(out, vaultAct{Key: "sperren", Label: "Konto sperren", Icon: "ti-lock", Why: m, Text: "Sperrt das ganze Konto samt persönlichem Tresor. Entsperren kann nur der Bereichsadministrator.",
			Confirm: ask})
	}
	if alive && p.LockedAt != nil && p.Gone == "" {
		out = append(out, vaultAct{Key: "entsperren", Label: "Konto entsperren", Icon: "ti-lock-open", Why: a, Text: "Danach gibt der Abgleich auch den Zugang zu den gemeinsamen Kennwörtern zurück."})
	}
	if open && p.TwoFA {
		out = append(out, vaultAct{Key: "zweiter-faktor", Label: "Zweiten Faktor zurücksetzen", Icon: "ti-shield-off", Why: a, Password: true,
			Text: "Nur wenn die Person ihren zweiten Faktor verloren hat. Bis sie einen neuen eingerichtet hat, sieht sie die gemeinsamen Kennwörter nicht."})
	}
	if alive && p.LockedAt != nil {
		if p.RemindedAt != nil || time.Since(*p.LockedAt) >= vaultpeople.KeepLocked {
			out = append(out, vaultAct{Key: "behalten", Label: "Weiter behalten", Icon: "ti-clock-pause", Why: a, Text: "Das PDH erinnert in 30 Tagen wieder."})
		}
		out = append(out, vaultAct{Key: "loeschen", Label: "Konto löschen", Icon: "ti-trash", Why: a, Password: true, Danger: true, Confirm: "Dieses Konto samt persönlichem Tresor endgültig löschen?",
			Text: "Löscht das Konto und den ganzen persönlichen Tresor der Person. Das lässt sich nicht zurücknehmen. Gemeinsame Kennwörter bleiben."})
	}
	return out
}

func (h *Handler) vaultPersonFor(w http.ResponseWriter, r *http.Request) (p vaultPerson, ok bool) {
	id := chi.URLParam(r, "id")
	if !h.vaultOwnMay(w, r, permVaultView) {
		return p, false
	}
	if !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return p, false
	}
	ps, err := h.vaultPersons(r.Context(), " AND person = $4", strings.ToLower(id))
	if err != nil {
		componentLog("tresor").Error().Err(err).Msg("person anzeigen")
		http.Error(w, h.errText(r, err), http.StatusInternalServerError)
		return p, false
	}
	if len(ps) != 1 || !h.vaultMayPerson(r, permVaultView, ps[0]) { // fremde Abteilung: so, als gäbe es sie nicht
		http.NotFound(w, r)
		return p, false
	}
	ps[0].Cand = h.vaultPeopleLoad(r.Context()).Cands[ps[0].Person]
	return ps[0], true
}

// VaultPersonPage: GET /kennwoerter/verwalten/{id}.
func (h *Handler) VaultPersonPage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.vaultPersonFor(w, r)
	if !ok {
		return
	}
	h.vaultPersonShow(w, r, p, r.URL.Query().Get("msg"), r.URL.Query().Get("err"), 0)
}

func (h *Handler) vaultPersonShow(w http.ResponseWriter, r *http.Request, p vaultPerson, msg, errMsg string, status int) {
	d := VaultPersonData{BaseData: h.baseData(r, "vault-person", p.Name, "Tresor verwalten"), P: p, Mirror: h.Mirror().On, Msg: msg, Err: errMsg}
	p.LastOwner = p.Role != nil && *p.Role == vaultpeople.RoleOwner && p.Confirmed() && h.vaultPeopleLoad(r.Context()).Owners <= 1
	d.Acts = h.vaultActsFor(r, p)
	if slices.ContainsFunc(d.Acts, func(a vaultAct) bool { return a.Password && a.Why == "" }) {
		d.NeedPassword, d.LoginHint = h.itDelConfirmWay(r, getUser(r))
	}
	d.LoginHint = tr(d.Lang, d.LoginHint)
	l := func(s string) string { return tr(d.Lang, s) }
	items := []ribbonItem{{Key: "vault-back", Label: l("Alle Personen"), Icon: "ti-arrow-left", Href: vaultAdminURL}}
	for _, a := range d.Acts {
		if a.Password { // braucht das Kennwortfeld auf der Seite
			continue
		}
		it := ribbonItem{Key: "vault-" + a.Key, Label: l(a.Label), Icon: a.Icon, Post: vaultAdminURL + "/" + p.Person + "/" + a.Key + "?konto=" + a.Konto, Tip: l(a.Text), Confirm: l(a.Confirm)}
		if a.Why != "" {
			it.Post, it.Why = "", l(a.Why)
		} else if d.Mirror {
			it.Post, it.Why = "", l(mirrorReadOnlyMsg)
		}
		items = append(items, it)
	}
	h.vaultFrame(r, &d.BaseData, "vault-admin", items)
	if status != 0 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "vault_person", d)
}

// VaultPersonActionWeb: POST /kennwoerter/verwalten/{id}/{aktion}.
func (h *Handler) VaultPersonActionWeb(w http.ResponseWriter, r *http.Request) {
	p, ok := h.vaultPersonFor(w, r)
	if !ok {
		return
	}
	lang := h.requestLang(r)
	bad := func(status int, msg string) { h.vaultPersonShow(w, r, p, "", tr(lang, msg), status) }
	if foreignOrigin(r, h.mailConfig().PublicURL) {
		bad(http.StatusForbidden, "Anfrage von fremder Seite abgewiesen")
		return
	}
	if h.Mirror().On {
		bad(http.StatusConflict, mirrorReadOnlyMsg)
		return
	}
	key := chi.URLParam(r, "aktion")
	acts := h.vaultActsFor(r, p)
	i := slices.IndexFunc(acts, func(a vaultAct) bool { return a.Key == key })
	switch {
	case i < 0:
		bad(http.StatusConflict, "Das geht bei dieser Person gerade nicht. Die Seite zeigt den jetzigen Stand.")
		return
	case acts[i].Why != "":
		bad(http.StatusForbidden, acts[i].Why)
		return
	case !r.URL.Query().Has("konto") || r.URL.Query().Get("konto") != acts[i].Konto: // die Seite zeigte ein anderes Konto
		bad(http.StatusConflict, errVaultPersonMoved.Error())
		return
	}
	konto := acts[i].Konto
	u := getUser(r)
	if acts[i].Password {
		if msg := h.vaultConfirm(r, u); msg != "" {
			bad(http.StatusUnprocessableEntity, msg)
			return
		}
	}
	unlock, err := h.vaultPeopleLock(r.Context())
	if err == nil {
		// Das Warten kann dauern: Person, Recht und Handlung gelten so, wie sie jetzt sind
		var now []vaultPerson
		now, err = h.vaultPersons(r.Context(), " AND person = $4", p.Person)
		if len(now) == 1 {
			now[0].Cand = h.vaultPeopleLoad(r.Context()).Cands[p.Person]
		}
		switch {
		case err != nil:
		case len(now) != 1 || now[0].Account != p.Account || now[0].dept() != p.dept() ||
			!slices.ContainsFunc(h.vaultActsFor(r, now[0]),
				func(a vaultAct) bool { return a.Key == key && a.Why == "" && a.Konto == konto }):
			err = errVaultPersonMoved
		default:
			err = h.vaultPersonDo(r.Context(), now[0], key, konto, func(x vaultPerson, high bool) bool { // high: Hauptverwalter im Tresor
				return h.vaultMayPerson(r, permVaultAdmin, x) && (!high || x.Person == now[0].Person || h.vaultMayAll(r, permVaultAdmin))
			})
		}
		unlock()
	}
	lg := componentLog("tresor")
	if err != nil {
		lg.Warn().Str("von", u.ID).Str("person", p.Person).Str("aktion", key).Str("fehler", plainErr(err)).Msg("kennwort-tresor: person")
		bad(http.StatusConflict, plainErr(err))
		return
	}
	lg.Info().Str("von", u.ID).Str("person", p.Person).Str("aktion", key).Msg("kennwort-tresor: person")
	h.vaultKick()
	to := vaultAdminURL + "/" + p.Person
	if key == "loeschen" && p.User == "" { // die Zeile ist mit weg
		to = vaultAdminURL
	}
	http.Redirect(w, r, to+"?"+url.Values{"msg": {tr(lang, "Erledigt. Der Abgleich läuft, die Anzeige folgt in wenigen Sekunden.")}}.Encode(), http.StatusSeeOther)
}

// vaultConfirm: eigenes Kennwort oder frische Anmeldung; "" = bestätigt.
func (h *Handler) vaultConfirm(r *http.Request, u *users.User) string {
	password, hint := h.itDelConfirmWay(r, u)
	if hint != "" {
		return hint
	}
	if password {
		if out := h.checkPersonPassword(r, u, r.PostFormValue("password"), "tresor-konto", nil); !out.OK { // = vaultMethod (Wächter liest die Zeichenkette)
			if out.Kind == authWait || out.Kind == authDown {
				return out.Text(h.requestLang(r))
			}
			return "Das Kennwort stimmt nicht."
		}
	}
	return ""
}

var errVaultPersonMoved = errors.New("Der Stand hat sich gerade geändert. Bitte noch einmal ansehen.")

var errVaultOldPerson = errors.New("Das Konto gehörte einer Person, für die dir das Recht fehlt. Bitte jemanden fragen, der den Tresor auch für ihre Abteilung verwaltet.")

// vaultPersonDo führt eine Handlung aus; p ist unter der Sperre gelesen, konto hat die Seite gezeigt. admin prüft das Recht an
// einer anderen Person oder an einem Konto, das im Tresor Hauptverwalter ist.
func (h *Handler) vaultPersonDo(ctx context.Context, p vaultPerson, key, konto string, admin func(x vaultPerson, high bool) bool) error {
	set := func(sql string, args ...any) error {
		tag, err := h.db.Exec(ctx, `UPDATE vault_people SET updated_at = NOW(), `+sql+` WHERE id = $1::uuid AND COALESCE(account_id, '') = $2`, append([]any{p.RowID, p.Account}, args...)...)
		if err == nil && tag.RowsAffected() == 0 {
			err = errVaultPersonMoved
		}
		return err
	}
	const lost = `account_id = NULL, origin = '', invited_at = NULL, member_seen = false, revoked = '', lock_since = NULL, locked_at = NULL, lock_reason = '',
		reminded_at = NULL, notes = '{}', error = '', enabled = NULL, registered = NULL, twofa = NULL, recovery = NULL, app = NULL, status = NULL, role = NULL, last_active = NULL,
		task_open = false, had_access = false, leave_noted = false, revoked_at = NULL`
	const fresh = lost + `, email = ''` // das Konto ist weg, die Adresse führt zu keinem mehr
	switch key {
	case "zuordnen":
		st := h.vaultPeopleLoad(ctx)
		snap, err := h.vaultStand(ctx, &st)
		if err != nil {
			return err
		}
		ps, err := h.vaultPersons(ctx, " AND account <> ''")
		if err != nil {
			return err
		}
		i := slices.IndexFunc(snap.Accounts, func(a vaultpeople.Account) bool { return a.ID == konto && a.Email == p.Cand.Email })
		if i < 0 || slices.ContainsFunc(ps, func(x vaultPerson) bool { return x.Account == konto }) {
			return errors.New("Dieses Konto gibt es im Tresor nicht mehr, oder es ist inzwischen vergeben.")
		}
		if vaultHigh(snap, konto) && !admin(p, true) {
			return errVaultNoRight
		}
		return set(`account_id = $3, origin = 'zugeordnet', email = $4, notes = '{}'`, konto, snap.Accounts[i].Email)
	case "uebernehmen":
		return h.vaultTakeOver(ctx, p, lost, konto, admin)
	case "erneut":
		if p.has(vaultpeople.NoteLeft) {
			return set(`member_seen = false, revoked = '', notes = '{}'`)
		}
		if p.has(vaultpeople.NoteMissing) {
			return set(fresh)
		}
		if err := h.vaultAccountDo(ctx, p.Account, "erneut"); err != nil { // gelöscht wird dafür nichts
			return err
		}
		return set(`invited_at = NOW()`)
	case "zurueck":
		return set(`revoked = 'pdh', notes = '{}'`)
	case "abmelden":
		return h.vaultAccountDo(ctx, p.Account, "abmelden")
	case "sperren":
		if err := h.vaultAccountDo(ctx, p.Account, "sperren"); err != nil {
			return err
		}
		return set(`enabled = false, locked_at = NOW(), lock_since = NOW(), lock_reason = '` + vaultLockHand + `'`)
	case "entsperren":
		if err := h.vaultAccountDo(ctx, p.Account, "entsperren"); err != nil {
			return err
		}
		return set(`enabled = true, locked_at = NULL, lock_since = NULL, lock_reason = '', reminded_at = NULL, notes = '{}'`)
	case "zweiter-faktor":
		if err := h.vaultAccountDo(ctx, p.Account, "zweiter-faktor"); err != nil {
			return err
		}
		return set(`twofa = false`)
	case "besitzer":
		// Ein geschlossenes Fenster bricht weder die Änderung noch die Nachricht an die Verwalter ab.
		ctx = context.WithoutCancel(ctx)
		err := h.vaultAccountDo(ctx, p.Account, "besitzer")
		switch {
		case err == nil:
			err = set(fmt.Sprintf(`role = %d`, vaultpeople.RoleOwner))
			h.vaultTellOwner(ctx, "")
		case vaultOutcomeUnsure(err) != "":
			h.vaultTellOwner(ctx, vaultOutcomeUnsure(err))
			h.vaultKick() // der Abgleich liest den wirklichen Stand
		}
		return err
	case "behalten":
		return set(`reminded_at = NOW()`)
	case "loeschen":
		h.vaultTasks(ctx, []vaultPerson{p}) // was beim Ausscheiden noch offen war, geht nicht verloren
		if err := h.vaultAccountDo(ctx, p.Account, "loeschen"); err != nil {
			return err
		}
		if p.User == "" {
			_, err := h.db.Exec(ctx, `DELETE FROM vault_people WHERE id = $1::uuid AND account_id = $2`, p.RowID, p.Account)
			return err
		}
		return set(fresh + `, consent_at = NULL, consent_rev = ''`)
	}
	return errors.New("Diese Handlung gibt es nicht.")
}

// Zustände nach „Zum Besitzer machen“, wie der Agent sie nennt ("kind"); keine Texte für die Anzeige.
const (
	vaultUnclear = "ungewiss"
	vaultLook    = "nachsehen"
)

// vaultOutcomeUnsure: „ungewiss“ = der Agent hat nicht oder nicht eindeutig geantwortet, die Handlung kann trotzdem gelungen sein;
// „nachsehen“ = der Stand ist bekannt, aber ein Mensch muss handeln; "" = klar abgelehnt.
func vaultOutcomeUnsure(err error) string {
	var ae *agentError
	switch {
	case !errors.As(err, &ae):
	case ae.Kind == agentErrDown || ae.Kind == agentErrReply:
		return vaultUnclear
	case ae.Kind == agentErrRefused && (ae.Reason == vaultUnclear || ae.Reason == vaultLook):
		return ae.Reason
	}
	return ""
}

// vaultHigh: Das Konto ist im Tresor „Owner“ oder „Admin“ der Organisation.
func vaultHigh(s vaultpeople.Snapshot, account string) bool {
	return slices.ContainsFunc(s.Members, func(m vaultpeople.Member) bool { return m.Account == account && m.Role <= vaultpeople.RoleAdmin })
}

// vaultTakeOver gibt das Konto einer ausgeschiedenen Person derselben Person mit neuem PDH-Konto. Kennung und Zugang setzt danach
// der Abgleich. Zurück kommt nur, was das PDH beim Ausscheiden genommen hat: Von Hand oder aus unbekanntem Grund Gesperrtes und
// Entzogenes bleibt so und braucht „Konto entsperren“ bzw. „Zugang zurückgeben“.
func (h *Handler) vaultTakeOver(ctx context.Context, p vaultPerson, lost, konto string, admin func(vaultPerson, bool) bool) error {
	st := h.vaultPeopleLoad(ctx)
	snap, err := h.vaultStand(ctx, &st)
	if err != nil {
		return err
	}
	mail := vaultpeople.Email(p.Email)
	i := slices.IndexFunc(snap.Accounts, func(a vaultpeople.Account) bool {
		return a.ID == konto && mail != "" && strings.EqualFold(a.Email, mail)
	})
	if i < 0 {
		return errVaultPersonMoved
	}
	a := snap.Accounts[i]
	ps, err := h.vaultPersons(ctx, " AND account = $4", a.ID)
	if err != nil {
		return err
	}
	if len(ps) != 1 || ps[0].Gone == "" || ps[0].Person == p.Person {
		return errVaultPersonMoved
	}
	old := ps[0]
	if !admin(old, vaultHigh(snap, a.ID)) {
		return errVaultOldPerson
	}
	hand := !a.Enabled && (old.LockReason == vaultLockHand || old.LockReason == vaultLockThere || old.LockReason == "")
	h.vaultTasks(ctx, ps) // was beim Ausscheiden noch offen war, geht nicht verloren
	member, revoked := false, ""
	for _, m := range snap.Members {
		if m.Account == a.ID {
			member = true
			if m.Revoked() {
				if revoked = old.Revoked; revoked == "" {
					revoked = vaultpeople.RevokedHand
				}
			}
		}
	}
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	drop := `DELETE FROM vault_people WHERE id = $1::uuid AND account_id = $2`
	if old.User != "" {
		drop = `UPDATE vault_people SET updated_at = NOW(), ` + lost + `, email = '' WHERE id = $1::uuid AND account_id = $2`
	}
	if tag, err := tx.Exec(ctx, drop, old.RowID, a.ID); err != nil {
		return err
	} else if tag.RowsAffected() != 1 {
		return errVaultPersonMoved
	}
	if tag, err := tx.Exec(ctx, `UPDATE vault_people SET updated_at = NOW(), account_id = $2, origin = 'zugeordnet', email = $3, member_seen = $4, revoked = $5, notes = '{}', error = '',
				lock_since = CASE WHEN $6 THEN $7::timestamptz END, locked_at = CASE WHEN $6 THEN $8::timestamptz END, lock_reason = CASE WHEN $6 THEN $9::text ELSE '' END
			WHERE id = $1::uuid AND account_id IS NULL`, p.RowID, a.ID, a.Email, member, revoked, hand, old.LockSince, old.LockedAt, old.LockReason); err != nil {
		return err
	} else if tag.RowsAffected() != 1 {
		return errVaultPersonMoved
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if a.Enabled || hand {
		return nil
	}
	return h.vaultAccountDo(ctx, a.ID, "entsperren") // scheitert es, bietet die Seite „Konto entsperren“ an
}

// VaultPeopleActionWeb: POST /kennwoerter/verwalten/aktion/{aktion} – was den ganzen Tresor betrifft.
func (h *Handler) VaultPeopleActionWeb(w http.ResponseWriter, r *http.Request) {
	if !h.vaultOwnMay(w, r, permVaultView) {
		return
	}
	act := chi.URLParam(r, "aktion")
	may := map[string]func() bool{
		"abgleich":         func() bool { return h.hasPerm(r, permVaultManage) },
		"massensperre":     func() bool { return h.vaultMayAll(r, permVaultAdmin) },
		"verwaist":         func() bool { return h.vaultMayAll(r, permVaultAdmin) },
		"hauptverwalter":   func() bool { return h.vaultMayAct(r) },
		"organisation":     func() bool { return h.vaultMayAct(r) },
		"organisation-weg": func() bool { return h.vaultMayAct(r) },
	}[act]
	lang := h.requestLang(r)
	back := func(key, msg string) {
		http.Redirect(w, r, vaultAdminURL+"?"+url.Values{key: {tr(lang, msg)}}.Encode(), http.StatusSeeOther)
	}
	switch {
	case may == nil:
		http.NotFound(w, r)
		return
	case !may():
		refuseText(w, r, http.StatusForbidden, tr(lang, "Dafür fehlt dir das Recht."))
		return
	case foreignOrigin(r, h.mailConfig().PublicURL):
		refuseText(w, r, http.StatusForbidden, tr(lang, "Anfrage von fremder Seite abgewiesen"))
		return
	case h.Mirror().On:
		back("err", mirrorReadOnlyMsg)
		return
	}
	var msg string
	var err error
	switch act {
	case "abgleich":
		h.vaultKick()
		msg = "Der Abgleich läuft. Die Anzeige folgt in wenigen Sekunden."
	case "hauptverwalter":
		msg, err = h.vaultOwnersSave(r)
	default:
		var unlock func()
		if unlock, err = h.vaultPeopleLock(r.Context()); err == nil {
			if err = errVaultNoRight; may() { // nach dem Warten noch einmal
				msg, err = h.vaultPeopleSetting(r, act)
			}
			unlock()
		}
		if err == nil {
			h.vaultKick()
		}
	}
	lg := componentLog("tresor")
	if err != nil {
		lg.Warn().Str("von", getUser(r).ID).Str("aktion", act).Str("fehler", plainErr(err)).Msg("kennwort-tresor: verwalten")
		back("err", plainErr(err))
		return
	}
	lg.Info().Str("von", getUser(r).ID).Str("aktion", act).Msg("kennwort-tresor: verwalten")
	back("msg", msg)
}

var errVaultNoRight = errors.New("Dafür fehlt dir das Recht.")

// vaultOwnersSave merkt die Hauptverwalter und übernimmt sie gleich in den Tresor: Nur sie dürfen dort die Organisation anlegen.
func (h *Handler) vaultOwnersSave(r *http.Request) (string, error) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		return "", errors.New("Die Angaben sind nicht lesbar.")
	}
	ids := uniqueStrings(r.PostForm["person"])
	if len(ids) < 1 || len(ids) > 5 {
		return "", errors.New("Bitte ein bis fünf Personen wählen, am besten zwei oder drei.")
	}
	ps, err := h.vaultPersons(ctx, "")
	if err != nil {
		return "", err
	}
	var owners []vaultOwner
	for _, p := range ps {
		if mail := vaultpeople.Email(p.Email); slices.Contains(ids, p.User) && p.May && p.Gone == "" && mail != "" && !p.EmailTwice {
			owners = append(owners, vaultOwner{p.User, mail})
		}
	}
	if len(owners) != len(ids) {
		return "", errors.New("Eine gewählte Person darf den Tresor nicht nutzen oder hat keine eigene E-Mail-Adresse.")
	}
	if err := h.vaultSaveOwners(ctx, owners); err != nil {
		return "", err
	}
	if _, err := h.vaultOrder(r, "setup"); err != nil {
		return "", errors.New("Gespeichert, aber noch nicht im Tresor: " + plainErr(err) + " Bitte auf der Karte „Angaben übernehmen“ drücken.")
	}
	return "Gespeichert. Der Tresor übernimmt es gerade und startet dabei kurz neu.", nil
}

// vaultPeopleSetting: Organisation verbinden oder lösen, viele Sperren bestätigen.
func (h *Handler) vaultPeopleSetting(r *http.Request, act string) (string, error) {
	ctx := r.Context()
	st := h.vaultPeopleLoad(ctx)
	switch act {
	case "massensperre":
		if len(st.Held) == 0 || r.PostFormValue("stand") != vaultHeldSum(st) {
			return "", errVaultPersonMoved
		}
		st.LocksOK = uniqueStrings(append(st.LocksOK, st.Held...))
		return "Bestätigt. Das PDH nimmt diesen Personen jetzt den Zugang.", h.vaultPeopleSave(ctx, st)
	case "verwaist":
		return h.vaultStrayTake(ctx, st, r.PostFormValue("konto"))
	case "organisation-weg":
		st.Org, st.OrgName, st.Halt = "", "", nil
		if err := h.vaultPeopleSave(ctx, st); err != nil {
			return "", err
		}
		return "Die Verbindung ist gelöst. Im Tresor ändert sich nichts.", h.setAppSetting(ctx, vaultSetOrgKey, "")
	}
	org := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(r.PostFormValue("client_id")), "organization."))
	key := strings.TrimSpace(r.PostFormValue("client_secret"))
	if !vaultpeople.ValidID(org) {
		return "", errors.New("Die „client_id“ beginnt mit „organization.“ und enthält eine lange Kennung. Bitte vollständig kopieren.")
	}
	if key == "" || len(key) > 128 {
		return "", errors.New("Bitte auch das „client_secret“ eintragen.")
	}
	if err := h.vaultAgent(ctx, "/import", map[string]any{"org": org, "org_key": key}, nil); err != nil {
		return "", err
	}
	enc, err := encryptSecret(h.vaultKey(), key)
	if err != nil {
		return "", errVaultSave
	}
	if err := h.setAppSetting(ctx, vaultSetOrgKey, enc); err != nil {
		return "", errVaultSave
	}
	st.Org, st.OrgName = org, ""
	return "Die Organisation ist verbunden.", h.vaultPeopleSave(ctx, st)
}

// vaultStrayTake: Ein Mitglied trägt eine Kennung des PDH, die Person gibt es aber nicht mehr. Erst nach dieser Bestätigung gilt es
// als ausgeschieden und wird gesperrt.
func (h *Handler) vaultStrayTake(ctx context.Context, st vaultPeopleState, konto string) (string, error) {
	snap, err := h.vaultStand(ctx, &st)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(st.Stray, func(s vaultpeople.Stray) bool { return s.Account == konto })
	if i < 0 || !slices.ContainsFunc(snap.Members, func(m vaultpeople.Member) bool { return m.Account == konto && m.External == st.Stray[i].User }) {
		return "", errVaultPersonMoved
	}
	s := st.Stray[i]
	tag, err := h.db.Exec(ctx, `INSERT INTO vault_people (person_id, name, account_id, origin, email, member_seen)
		SELECT $1::uuid, $2::text, $3::text, 'zugeordnet', $2::text, true WHERE NOT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid) ON CONFLICT DO NOTHING`, s.User, s.Email, s.Account)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errVaultPersonMoved
	}
	return "Zugeordnet. Das PDH sperrt das Konto jetzt.", nil
}

// ── Widget ────────────────────────────────────────────────────────────────

// loadListVault: eigener Stand; mit „Zustand ansehen“ zusätzlich, was offen ist – dieselben Personen wie auf der Seite.
func loadListVault(h *Handler, ctx context.Context, uid string, _ WidgetInstance, _ func(string) bool) (any, error) {
	r, err := h.areaRequest(ctx, uid, "")
	if r == nil || err != nil || !h.vaultOn(ctx) {
		return []listItem(nil), err
	}
	lang := ctxLang(ctx)
	var out []listItem
	if h.hasPerm(r, permVaultUse) {
		ps, err := h.vaultPersons(ctx, " AND user_id = $4", uid)
		if err != nil {
			return nil, err
		}
		var me vaultPerson
		if len(ps) == 1 {
			me = ps[0]
		}
		it := listItem{Icon: "ti-lock-password", Title: tr(lang, "Mein Zugang"), URL: vaultOwnURL, Badge: tr(lang, me.StateLabel()), BadgeClass: me.StateClass()}
		for _, s := range vaultSteps(me) {
			if s.Now && me.LockedAt == nil {
				it.Sub = tr(lang, "Nächster Schritt: %s", tr(lang, s.Title))
			}
		}
		out = append(out, it)
	}
	if h.hasPerm(r, permVaultView) {
		ps, all, err := h.vaultVisible(r)
		if err != nil {
			return nil, err
		}
		wait, open := 0, 0
		for _, p := range ps {
			if p.LockedAt == nil && p.Status != nil && *p.Status == vaultpeople.StatusAccepted {
				wait++
			} else if p.Open() {
				open++
			}
		}
		if all {
			if a := vaultPeopleAlarm(h.vaultPeopleLoad(ctx), ps, time.Now()); a != "" {
				out = append(out, listItem{Icon: "ti-shield-exclamation", Title: tr(lang, "Kennwort-Tresor"), Sub: a, URL: vaultAdminURL, Badge: tr(lang, "prüfen"), BadgeClass: "b-red"})
			}
		}
		if all {
			it := listItem{Icon: "ti-world", Title: tr(lang, "Zugang von unterwegs"), URL: "/admin/server-config?tab=vault", Badge: tr(lang, "aus"), BadgeClass: "b-gray"}
			if !h.vaultMaySee(r) {
				it.URL = vaultAdminURL
			}
			switch c := h.vaultCFLoad(ctx); {
			case c.Open() && c.CheckErr != "":
				it.Badge, it.BadgeClass = tr(lang, "prüfen"), "b-amber"
			case c.Open():
				it.Badge, it.BadgeClass = tr(lang, "an"), "b-green"
			case c.Active():
				it.Badge, it.BadgeClass = tr(lang, "wird umgestellt"), "b-amber"
			}
			out = append(out, it)
		}
		if wait > 0 {
			out = append(out, listItem{Icon: "ti-user-check", Title: tr(lang, "Warten auf Bestätigung"), URL: vaultAdminURL + "?offen=1", Badge: itoa(wait), BadgeClass: "b-amber"})
		}
		if open > 0 {
			out = append(out, listItem{Icon: "ti-checks", Title: tr(lang, "Weitere offene Punkte"), URL: vaultAdminURL + "?offen=1", Badge: itoa(open), BadgeClass: "b-amber"})
		}
	}
	return out, nil
}
